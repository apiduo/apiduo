package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	// APIDUO:image-step-support:BEGIN
	channelconstraints "github.com/QuantumNous/new-api/dto"
	// APIDUO:image-step-support:END

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// imageStepMaxResponseBytes 与图片主路径同一个上限：编排不会有更大的产物。
const imageStepMaxResponseBytes = 64 << 20

func init() {
	// 依赖方向：relay → channel/advancedcustom。adaptor 不能反向 import relay，
	// 所以由这里把实现注入进去。
	advancedcustom.SetImageStepRunner(runImageStep)
}

// runImageStep 执行编排里的一次模型调用，返回这一步产物的引用。
//
// 它是一条**自我约束的单步路径**：不预扣、不写消费日志、不跑请求插件、不读
// enhance 配置。最后一条是递归的边界 —— 内部调用永远不知道编排这回事。
func runImageStep(ctx context.Context, parent *relaycommon.RelayInfo, call advancedcustom.ImageStepCall) (string, error) {
	if parent == nil {
		return "", errors.New("image enhance step: missing relay info")
	}
	modelName := strings.TrimSpace(call.Model)
	if modelName == "" {
		return "", errors.New("image enhance step: model is empty")
	}
	reference := strings.TrimSpace(call.Reference)
	if reference == "" {
		return "", errors.New("image enhance step: missing input reference")
	}

	// 分组默认跟随调用方，步骤声明了就按声明的走：编排是渠道内部实现，
	// 不该要求运营把内部模型也暴露到客户的分组里。
	group := strings.TrimSpace(call.Group)
	if group == "" {
		group = parent.UsingGroup
	}
	// APIDUO:image-step-support:BEGIN
	// Filter before sampling: a mixed pool used to be sampled first and
	// validated second, so a higher-priority channel that cannot run a step
	// could win after the base image had already been generated and billed.
	//
	// 这里不再在选路之后复检：选路用的就是 ImageStepChannelSupport 的同一条
	// 判据，缓存与数据库两条路径都先过滤再按优先级抽样。复检只会把「同一判据
	// 得出不可执行」变成一次硬失败，而那种情形下正确行为是继续降级到这条组里
	// 其余合格渠道 —— 选路本身已经这么做了。
	channel, err := model.GetRandomSatisfiedChannel(group, modelName, 0, []channelconstraints.ChannelFilter{
		{Kind: channelconstraints.FilterImageStepSupport},
	})
	// APIDUO:image-step-support:END
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	if channel == nil {
		// 没有可路由渠道时选路返回 (nil, nil)，不是错误。不判空就会在
		// GetNextEnabledKey 上解引用 panic（2026-12-02 apiduo.cn 事故：
		// 步骤模型挂在 default，调用方令牌是 vip）。
		return "", &advancedcustom.ImageStepConfigError{Model: modelName, Group: group}
	}
	key, keyIndex, keyErr := channel.GetNextEnabledKey()
	if keyErr != nil {
		return "", fmt.Errorf("image enhance step %q: %s", modelName, keyErr.Error())
	}
	// 任务渠道没有同步 adaptor 可用；它走驱动层的提交 + 轮询，跳过下面的
	// 同步请求构造。判据在上面刚查过，到这里的 8001 一定有内置驱动。
	if channel.Type == constant.ChannelTypeAdvancedAsync {
		return runTaskChannelImageStep(ctx, channel, key, call)
	}

	// 内部调用原样带一份 canonical 请求体：图片协议渠道的 prepareImageProtocol
	// 会重新读原始 body 建 canonical，没有 body 会直接 panic（实测）。
	rawRequest, err := json.Marshal(struct {
		Model  string   `json:"model"`
		Prompt string   `json:"prompt"`
		Image  []string `json:"image"`
		Size   string   `json:"size,omitempty"`
	}{modelName, call.Prompt, []string{reference}, call.Size})
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := newImageStepContext(stepCtx, channel, key, keyIndex, modelName, rawRequest)
	// 内部上下文不走公网的 body_cleanup 中间件：图片协议 adaptor 会在它上面
	// 建 BodyStorage（磁盘缓存开启且输入是大 data URI 时落临时文件）。不在这里
	// 释放，连续大图步骤会留下文件和未归零的缓存计数。
	defer common.CleanupBodyStorage(c)

	request := &dto.ImageRequest{
		Model:  modelName,
		Prompt: call.Prompt,
		Size:   call.Size,
	}
	images, err := json.Marshal([]string{reference})
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	request.Images = images

	info := &relaycommon.RelayInfo{
		UsingGroup:      parent.UsingGroup,
		OriginModelName: modelName,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		Request:         request,
	}
	info.InitChannelMeta(c)
	// 模型映射：渠道可以把公开名映射成上游接入点，与主链路同一套 helper。
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return "", fmt.Errorf("image enhance step %q: unsupported channel type %d", modelName, info.ChannelType)
	}
	adaptor.Init(info)
	converted, err := adaptor.ConvertImageRequest(c, info, *request)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	body, err := imageStepBody(converted)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}

	resp, err := adaptor.DoRequest(c, info, body)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	httpResp, ok := resp.(*http.Response)
	if !ok || httpResp == nil {
		return "", fmt.Errorf("image enhance step %q: unexpected response type %T", modelName, resp)
	}
	defer func() {
		if httpResp.Body != nil {
			_ = httpResp.Body.Close()
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, imageStepMaxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	if len(raw) > imageStepMaxResponseBytes {
		return "", fmt.Errorf("image enhance step %q: response is too large", modelName)
	}
	if httpResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf(
			"image enhance step %q: upstream returned %d: %s",
			modelName, httpResp.StatusCode, imageStepErrorPreview(raw),
		)
	}

	upstream := ""
	if info.ChannelOtherSettings.ImageProtocol != nil {
		upstream = info.ChannelOtherSettings.ImageProtocol.Upstream
	}
	refs, err := advancedcustom.DecodeImageReferences(raw, upstream)
	if err != nil {
		// 异步渠道回 {task_id} 而不是 data[]：编排不支持它，因为拿不到图就没法
		// 交给下一步。这句话要写清楚，否则运维只会看到「no image」。
		if bytes.Contains(raw, []byte(`"task_id"`)) {
			return "", fmt.Errorf(
				"image enhance step %q: the model is asynchronous and returns a task_id; enhance requires a synchronous image model",
				modelName,
			)
		}
		return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
	}
	return refs[0], nil
}

// ImageStepChannelSupport 判断这个渠道能不能当编排的一步。
//
// 同步渠道总能当一步。任务渠道（8001）只有在声明了内置上游驱动时才行：
// 那种渠道的提交与轮询可以复用 asyncdriver（提交报文、签名、结果解析都是
// 驱动的事实），编排直接驱动它、不建任务行也不计费；没配驱动的 8001 只剩
// 路由层的同步桥，而内部调用不经过路由层，只能拒绝。
//
// 注意 ChannelType2APIType(8001) 没有映射、返回的零值恰好等于 APITypeOpenAI：
// 不单独判类型，就会拿 OpenAI 报文去打任务上游。
func ImageStepChannelSupport(modelName string, channel *model.Channel) error {
	if channel == nil {
		return fmt.Errorf("image enhance step %q: channel is missing", modelName)
	}
	if channel.Type != constant.ChannelTypeAdvancedAsync {
		// APIDUO:image-step-support:BEGIN
		// 与选路同一条判据。此前这里只排除 8001，保存期与运行期却是两套口径：
		// Ali 这类同步 adaptor 明确拒绝图片请求、图片能力另经任务插件提供的渠道，
		// 会在基座出图并计费之后才被 adaptor 拒绝。8001 的缺驱动说明更具体，
		// 留在下面单独给出，所以这条只覆盖同步类型。
		if capable, kind := model.ChannelSatisfiesFilters(channel, modelName, []channelconstraints.ChannelFilter{
			{Kind: channelconstraints.FilterImageStepSupport},
		}); !capable && kind == channelconstraints.FilterImageStepSupport {
			return fmt.Errorf(
				"image enhance step %q: channel #%d (type %d) cannot run a step; its image capability is only reachable through a task plugin or an asynchronous entry",
				modelName, channel.Id, channel.Type,
			)
		}
		// APIDUO:image-step-support:END
		return nil
	}
	if config := channel.GetOtherSettings().AdvancedAsync; config != nil && strings.TrimSpace(config.Upstream) != "" {
		return nil
	}
	return fmt.Errorf(
		"image enhance step %q: channel #%d is a task channel with no built-in upstream driver; without one the synchronous answer only exists on the HTTP entry, which a step cannot use",
		modelName, channel.Id,
	)
}

// newImageStepContext 造一个只服务这次内部调用的 gin 上下文。
//
// 不复用客户端那个：`InitChannelMeta` 会按 c 上的渠道键重建 ChannelMeta，
// 临时改写再恢复一旦漏掉一步，外层请求就会用错渠道收尾。新造一个的成本是
// 几行赋值，换来的是「不存在需要恢复的东西」。
// discardResponseWriter 吞掉任何写入：内部调用不产生客户端响应，
// 但 gin.Context 需要一个 writer 才能构造。
type discardResponseWriter struct{ header http.Header }

func (w *discardResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}
func (w *discardResponseWriter) Write(body []byte) (int, error) { return len(body), nil }
func (w *discardResponseWriter) WriteHeader(int)                {}

func newImageStepContext(
	ctx context.Context,
	channel *model.Channel,
	key string,
	keyIndex int,
	modelName string,
	body []byte,
) *gin.Context {
	c, _ := gin.CreateTestContext(&discardResponseWriter{})
	request := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Path: "/v1/images/generations"},
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	c.Request = request.WithContext(ctx)

	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, channel.ChannelInfo.IsMultiKey)
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, keyIndex)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channel.GetOtherSettings())
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, channel.GetHeaderOverride())
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	return c
}

// imageStepBody 把 ConvertImageRequest 的结果变成请求体。
//
// 与 ImageHelper 的 default 分支同一口径：能直接当 Reader 用的就用（图片协议
// 渠道返回 *bytes.Buffer），其余先 marshal。区别在于这里**不跑 request plugin**：
// 插件是给客户端请求用的，内部调用套一遍等于把客户的改写规则再施加一次。
func imageStepBody(converted any) (io.Reader, error) {
	if reader, ok := converted.(io.Reader); ok {
		return reader, nil
	}
	raw, err := common.Marshal(converted)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(raw), nil
}

// imageStepErrorPreview 给错误消息留一小段上游原文，够定位即可。
func imageStepErrorPreview(raw []byte) string {
	const limit = 200
	text := strings.TrimSpace(string(raw))
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return common.MaskSensitiveInfo(text)
}
