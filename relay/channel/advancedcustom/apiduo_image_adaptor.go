package advancedcustom

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/imageusage"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

/*
 * 图像协议在 advancedcustom adaptor 里的唯一入口。
 *
 * 三个下游入口都在这里折叠成 canonical，再由脚本决定上游端点与载体。
 * 不改 TextHelper：调研确认响应形状完全由 adaptor.DoResponse 掌控，
 * 所以 chat 入口也能在 adaptor 内闭环，无需动上游 relay 分发。
 *
 * 默认关闭：没有 image_protocol 配置时这个函数一律返回 handled=false，
 * 原有链路一个字节都不变。
 */

// 图片协议按实际写出的载体决定能否发心跳，入口 DTO 的 IsStream 也可能指 JSON 数组。
func imageDownstreamSSE(c *gin.Context, mode int, stream bool) bool {
	switch mode {
	case relayconstant.RelayModeGemini:
		return geminiStreamRequest(c) && strings.EqualFold(strings.TrimSpace(c.Query("alt")), "sse")
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeResponses:
		return stream
	default:
		return false
	}
}

// prepareImageProtocol 返回 (plan, 是否接管, error)。
func (a *Adaptor) prepareImageProtocol(
	c *gin.Context,
	info *relaycommon.RelayInfo,
) (*imagePlan, bool, error) {
	if info == nil || c == nil {
		return nil, false, nil
	}
	cfg := info.ChannelOtherSettings.ImageProtocol
	if cfg == nil || !cfg.Enabled {
		return nil, false, nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, true, err
	}
	// APIDUO:primary-endpoint:BEGIN
	// 渠道主端点是收敛契约：是图片路径就以它为准，primary_path 只在它缺席时兜底。
	cfg = cfg.WithChannelPrimary(info.ChannelOtherSettings.PrimaryEndpoint)
	// APIDUO:primary-endpoint:END

	var canonical *imageCanonical
	var err error

	switch info.RelayMode {
	case relayconstant.RelayModeChatCompletions:
		request, ok := info.Request.(*dto.GeneralOpenAIRequest)
		if !ok {
			return nil, true, errors.New("chat image protocol requires a chat completions request")
		}
		// stream 是入口层的传输开关，不是「上游不支持」。上游同步返回
		// 完整图片，回包时按入口拼成 chat.completion.chunk 的 SSE 即可。
		a.imageStream = request.Stream != nil && *request.Stream
		canonical, err = canonicalFromChat(request)

	case relayconstant.RelayModeImagesEdits:
		// edits 只接受文件流：JSON 载体没有文件本体（image 只能是 URL / data URI /
		// base64 文本），接受它等于把「文件编辑」降级成「网关代取图」。直接 400，
		// 让客户端改成 multipart 上传，或改走 generations / chat 入口。
		err = requireFileStreamEdits(c)
		if err == nil {
			var form = c.Request.MultipartForm
			if form == nil {
				form, err = common.ParseMultipartFormReusable(c)
			}
			if err == nil {
				canonical, err = canonicalFromForm(form)
			}
		}

	case relayconstant.RelayModeImagesGenerations:
		var raw []byte
		raw, err = readOriginalBody(c)
		if err == nil {
			canonical, err = canonicalFromJSON(raw)
		}

	case relayconstant.RelayModeResponses:
		// 直接折成 canonical，不经过 chat：绕一层会把 input_image 的 data URI
		// 全量复制一遍，也会带上与图片无关的工具调用语义。
		request, ok := info.Request.(*dto.OpenAIResponsesRequest)
		if !ok {
			return nil, true, errors.New("responses image protocol requires a responses request")
		}
		a.imageStream = request.Stream != nil && *request.Stream
		canonical, err = canonicalFromResponses(request, info.UpstreamModelName)

	case relayconstant.RelayModeGemini:
		// 判据只有一条：渠道开着图片协议（ServesPath 已经把这条路径算作它的入口，
		// 不再需要 advanced_routes 声明）。开了就是图片渠道，与 chat 入口同一套语义，
		// 不看 body，也不查全局模型名单——名单是 chat 转换决定 responseModalities 用的，
		// 不是渠道能力判据，放这里会让「渠道配好、名单漏加」变成静默不出图。
		request, ok := info.Request.(*dto.GeminiChatRequest)
		if !ok {
			return nil, true, errors.New("gemini image protocol requires a generateContent request")
		}
		canonical, err = canonicalFromGemini(request, info.UpstreamModelName)

	default:
		// 其它入口（embeddings / rerank / audio …）不受图像协议影响。
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	// 图片解码器只读完整 JSON，images / edits 不能要求上游返回流。
	if request, ok := info.Request.(*dto.ImageRequest); ok && request.IsStream(c.Request) {
		canonical.drop("stream")
	}
	// 编排声明了对外上限与基座上限时，尺寸走同一条推导：入站按 MaxOutput 放行，
	// 发基座前截到 BaseMaxSize，倍率 = 步骤 target ÷ 基座实际产物（不配置）。
	if enhance := cfg.Enhance; enhance != nil && enhance.Enabled && len(enhance.Steps) > 0 {
		canonical.outputLimit = enhance.MaxOutput
		canonical.outputPixels = enhance.MaxOutputPixels
		canonical.baseLimit = enhance.BaseMaxSize
	}
	if err := canonical.normalize(); err != nil {
		return nil, true, err
	}
	// 编排的 target 是**客户端请求的尺寸**（截断前）：发给基座的 size 才是
	// 截到 base_max_size 之后的值。取晚了 target 会跟着降档，8K 请求变成
	// 「input 已达标」而直出 —— 实测 Gemini 16:9 4K 第一次就是这样。
	a.imageTargetSize = canonical.sizeString()
	canonical.clampToBase()

	// 请求 ctx：客户端断开时，正在下载的垫图不再继续跑满整批预算。
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	plan, err := planImageRequestWithModel(requestCtx, canonical, cfg, info.UpstreamModelName, info.IsModelMapped)
	if err != nil {
		return nil, true, err
	}
	if strings.TrimSpace(plan.UpstreamPath) == "" {
		return nil, true, errors.New("image protocol resolved an empty upstream path")
	}

	a.imageProtocolHandled = true
	if !imageDownstreamSSE(c, info.RelayMode, a.imageStream) {
		info.DisablePing = true
	}
	// 回包里的 model 必须是客户端认识的那个名字。canonical.model() 在 chat
	// 入口读到的是 model_mapping 改写后的值（request.Model 已被替换），直接
	// 回显就把上游身份漏出去了；OriginModelName 是 mapping 之前的原名。
	// responses 入口一直用 OriginModelName，这里对齐同一条口径。
	a.imageClientModel = canonical.model()
	if info != nil {
		if origin := strings.TrimSpace(info.OriginModelName); origin != "" {
			a.imageClientModel = origin
		}
	}
	// 归一化之后只剩两个值，所以这里等价于「客户端要的不是 b64」。
	a.imageWantURL = canonical.fields["response_format"] != "b64_json"
	// Gemini 入口只认 inlineData：这个入口的载体不能换成链接。
	if info.RelayMode == relayconstant.RelayModeGemini {
		a.imageWantURL = false
	}
	a.imageUpstreamPath = plan.UpstreamPath
	// 计费张数只读客户端的 n（2026-11-25 用户确认：按 n 收，不改原有口径）。
	// 上游一次只产出一张，n 不是扇出指令（planImageRequestWithModel 把它改写成 1）；
	// chat / responses / Gemini 原生三个入口的折叠函数刻意不搬 n，所以那里恒为 1。
	a.imageRequestCount = requestedImageCount(canonical)

	// APIDUO:image-usage-estimate:BEGIN
	// 五个入口在这里收敛。images 入口的估算在 relay/image_handler.go 里算，
	// 其余四个入口不经过那段代码 —— 不在这里补，ark / gemini 上游不返 usage
	// 时就落 {1,0,1}：实测同一模型 gemini 入口扣 38 quota、images 入口扣 170063
	// （差 4475 倍，客户走 gemini 入口几乎免费）。普通渠道只在缺席时补；
	// 编排必须按落实政策后的目标刷新，不能用原始 8K token 的 1K 回落，
	// 也不能按超过 max_output 的原始尺寸或截断后的基座尺寸估算。
	pipeline := enhanceConfigOf(info) != nil
	if info.EstimatedImageUsage == nil || pipeline {
		estimateModel := strings.TrimSpace(info.UpstreamModelName)
		if !imageusage.Supported(estimateModel) {
			estimateModel = strings.TrimSpace(info.OriginModelName)
		}
		prompt, _ := canonical.fields["prompt"].(string)
		size := canonical.sizeString()
		if pipeline {
			size = a.imageTargetSize
		}
		quality, _ := canonical.fields["quality"].(string)
		if estimate, ok := imageusage.ForRequest(
			estimateModel, prompt, size, quality,
			a.imageRequestCount, len(canonical.imageRefs()),
		); ok {
			info.EstimatedImageUsage = estimate.Usage()
			info.EstimatedImageCount = a.imageRequestCount
		}
	}
	// APIDUO:image-usage-estimate:END
	return plan, true, nil
}

// requestedImageCount 是客户端声明的计费张数，不是扇出指令。
// canonical 的字段来自 JSON 解码，number 一律是 float64；只有直接读表单的
// 路径才会是 int。chat / responses / Gemini 原生三个入口的折叠函数刻意不搬 n
// （对话参数不该混进图像请求），所以它们的计费张数恒为 1。
func requestedImageCount(c *imageCanonical) int {
	if c == nil {
		return 1
	}
	switch n := c.fields["n"].(type) {
	case int:
		if n >= 1 {
			return n
		}
	case float64:
		if n >= 1 {
			return int(n)
		}
	}
	return 1
}

// requireFileStreamEdits 守住 edits 这扇门：OpenAI 的 /v1/images/edits 只接受
// multipart/form-data 的文件流。JSON 请求体里没有文件本体，只有文本引用，
// 走这条路会让「编辑这张图」退化成「网关替客户端下载 URL」，所以一律 400。
func requireFileStreamEdits(c *gin.Context) error {
	if c == nil || c.Request == nil {
		return errors.New("/v1/images/edits requires a multipart/form-data body")
	}
	contentType := strings.TrimSpace(c.Request.Header.Get("Content-Type"))
	if strings.HasPrefix(strings.ToLower(contentType), "multipart/form-data") {
		return nil
	}
	return fmt.Errorf(
		"/v1/images/edits accepts multipart/form-data file uploads only, got %q; "+
			"upload the image as a file part, or use /v1/images/generations for URL / base64 references",
		contentType,
	)
}

// rejectTextImageFields 扫表单里的 image / mask：非空文本值一律拒绝。
// 空值不算（HTML 未选文件会提交一个空 part）。
func rejectTextImageFields(form *multipart.Form) error {
	if form == nil {
		return nil
	}
	for key, values := range form.Value {
		field, _ := imageFieldName(key)
		if field != "image" && field != "mask" {
			continue
		}
		for _, value := range values {
			if strings.TrimSpace(value) == "" {
				continue
			}
			return fmt.Errorf(
				"%s must be uploaded as a file part; /v1/images/edits does not accept text references (URL / data URI / base64)",
				field,
			)
		}
	}
	return nil
}

// guardFileStreamEdits 是 ConvertImageRequest 阶段的前置校验。
//
// 必须早于 openai 的转换器：它遇到「multipart 里没有文件」会先报 image is required
// （100% 会被记成可重试的 500），混传文件 + 文本 image 时还会把文本原样写回上游表单。
//
// 覆盖所有 advancedcustom 渠道，不只是启用 image_protocol 的：实测未启用时，
// multipart 文本引用 → 500 image is required，urlencoded 文本引用 → 200 并把 URL 原样
// 转发给上游。同一个入口三种载体三种结果，比直接 400 更难查。
func guardFileStreamEdits(c *gin.Context, info *relaycommon.RelayInfo) error {
	if c == nil || info == nil || info.RelayMode != relayconstant.RelayModeImagesEdits {
		return nil
	}
	if err := requireFileStreamEdits(c); err != nil {
		return editsFileStreamError(err)
	}

	form := c.Request.MultipartForm
	if form == nil {
		parsed, err := common.ParseMultipartFormReusable(c)
		if err != nil {
			return editsFileStreamError(fmt.Errorf("parse images/edits form: %w", err))
		}
		// 存回去让后面的转换器复用，20 MiB 的图不用解析两遍。
		c.Request.MultipartForm = parsed
		c.Request.PostForm = url.Values(parsed.Value)
		form = parsed
	}
	if err := rejectTextImageFields(form); err != nil {
		return editsFileStreamError(err)
	}
	return nil
}

// editsFileStreamError 把载体拒绝标成 400 且不重试：客户端换个载体就能过，
// 重试同一个坏请求只会一直 400。
func editsFileStreamError(err error) error {
	return types.NewOpenAIError(
		err,
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

func readOriginalBody(c *gin.Context) ([]byte, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	raw, err := storage.Bytes()
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("image request body is empty")
	}
	return raw, nil
}

// doImageProtocolRequest 是 DoRequest 挂接块的全部实现。
// 挂接块里只留一次调用，业务逻辑一行都不留在上游文件里。
func (a *Adaptor) doImageProtocolRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
) (any, bool, error) {
	plan, handled, err := a.prepareImageProtocol(c, info)
	if !handled {
		return nil, false, nil
	}
	if err != nil {
		// 垫图下载失败是网关到图片源之间的问题，不是客户端把请求写错了：
		// 回 502 且不跳过重试，换个时间重发通常就能过。
		var fetchErr *imageReferenceFetchError
		if errors.As(err, &fetchErr) {
			return nil, true, types.NewOpenAIError(
				err,
				types.ErrorCodeBadResponse,
				http.StatusBadGateway,
			)
		}
		return nil, true, types.NewOpenAIError(
			err,
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	// 脚本可能把 multipart 换成 JSON（或反过来）。发完立刻还原：
	// 重试会用同一个 gin.Context 再走一遍 DoRequest。
	originalHeader, originalStream := c.Request.Header, info.IsStream
	defer func() {
		c.Request.Header, info.IsStream = originalHeader, originalStream
	}()
	c.Request.Header = originalHeader.Clone()
	c.Request.Header.Set("Content-Type", plan.ContentType)
	c.Request.Header.Set("Accept", "application/json")
	info.IsStream = imageDownstreamSSE(c, info.RelayMode, a.imageStream)
	resp, requestErr := channel.DoApiRequest(a, c, info, bytes.NewReader(plan.Body))
	return resp, true, requestErr
}

// imageProtocolURL 返回脚本选定的端点；没接管时第二个返回值为 false。
//
// 接管了但地址构建不出来时返回 error，而不是退回路由表的地址：那会让「配置写错了」
// 表现成「请求成功但发去了另一个端点」，比直接失败更难查。
func (a *Adaptor) imageProtocolURL(info *relaycommon.RelayInfo) (string, bool, error) {
	if a.imageUpstreamPath == "" {
		return "", false, nil
	}
	route := a.route
	route.UpstreamPath = a.imageUpstreamPath
	target, err := buildRouteURL(route, a.converter, info, "", "")
	if err != nil {
		return "", true, err
	}
	return target, true, nil
}

// doImageProtocolResponse 是 DoResponse 挂接块的全部实现。
func (a *Adaptor) doImageProtocolResponse(
	c *gin.Context,
	resp *http.Response,
	info *relaycommon.RelayInfo,
) (any, *types.NewAPIError, bool) {
	// 入口只负责「按入口回包」，不替业务判定成败。上游 200 + 空 data[]
	// 时 chat 仍回一个 content 齐备的 chat.completion，images 入口原样透传。
	if !a.imageProtocolHandled {
		return nil, nil, false
	}
	if info.RelayMode == relayconstant.RelayModeChatCompletions {
		usage, apiErr := finishImageChatResponse(
			c, resp, info, a.imageClientModel, a.imageRequestCount, a.imageStream, a.imageWantURL, a.imageTargetSize,
		)
		return usage, apiErr, true
	}
	if info.RelayMode == relayconstant.RelayModeGemini {
		usage, apiErr := finishImageGeminiResponse(c, resp, info, a)
		return usage, apiErr, true
	}
	if info.RelayMode == relayconstant.RelayModeResponses {
		usage, apiErr := finishImageResponsesResponse(c, resp, info, a)
		return usage, apiErr, true
	}
	// 不再因「没配存储」放行上游原样透传：那会把上游附加字段与错误页直接
	// 交给客户端。没有存储时把 b64 原样重建回去，仍然经过白名单。
	// 体积上限在读取处按 64 MiB 截断：Content-Length 可能是 -1（chunked），
	// 用长度预判会把合法响应判成失败。
	usage, apiErr := finishImageNativeResponse(c, resp, info, a)
	return usage, apiErr, true
}
