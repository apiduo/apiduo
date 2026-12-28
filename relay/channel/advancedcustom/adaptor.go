package advancedcustom

import (
	// APIDUO:image-edits-fold:BEGIN
	"bytes"
	// APIDUO:image-edits-fold:END
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

const ChannelName = "advanced_custom"

const advancedCustomModelPlaceholder = "{model}"

type Adaptor struct {
	openaiAdaptor openai.Adaptor
	claudeAdaptor claude.Adaptor
	geminiAdaptor gemini.Adaptor

	resolved  bool
	converted bool
	route     dto.AdvancedCustomRoute
	converter string
	// APIDUO:image-protocol:BEGIN
	imageProtocolHandled bool
	imageClientModel     string
	imageUpstreamPath    string
	imageRequestCount    int
	imageStream          bool
	// imageWantURL is the client's response_format, resolved to a boolean at
	// request time: canonical has already normalised it to url|b64_json.
	imageWantURL bool
	// imageTargetSize is the normalised size the client asked for, read from
	// canonical rather than the entry's request body: Gemini carries it in
	// imageConfig, and chat / responses have no size field at all.
	imageTargetSize string
	// APIDUO:image-protocol:END
	// upstreamPath is the path a provider plugin chose for the request, in
	// place of the route's upstream_path, and upstreamURL the whole address
	// it chose instead.
	upstreamPath string
	upstreamURL  string
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	a.openaiAdaptor.Init(info)
	a.claudeAdaptor.Init(info)
	a.geminiAdaptor.Init(info)
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}
	if converter == relayconvert.ConverterNone {
		return a.convertOpenAICompatibleRequest(c, info, request)
	}

	switch converter {
	case relayconvert.ConverterOpenAIChatToClaudeMessages,
		relayconvert.ConverterOpenAIChatToOpenAIResponses,
		relayconvert.ConverterOpenAIChatToGeminiContent:
		result, err := service.ConvertRequestByID(c, info, converter, request)
		if err != nil {
			return nil, err
		}
		return result.Value, nil
	default:
		return nil, fmt.Errorf("converter %q does not support OpenAI chat completions requests", converter)
	}
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}

	switch converter {
	case relayconvert.ConverterNone:
		return a.claudeAdaptor.ConvertClaudeRequest(c, info, request)
	case relayconvert.ConverterClaudeMessagesToOpenAIChat:
		return a.convertCrossProtocolChatRequest(c, info, converter, request)
	case relayconvert.ConverterClaudeMessagesToOpenAIResponses:
		return convertCrossProtocolResponsesRequest(c, info, converter, request)
	// APIDUO:messages-gemini-converters:BEGIN
	case relayconvert.ConverterClaudeMessagesToGeminiContent:
		result, err := service.ConvertRequestByID(c, info, converter, request)
		if err != nil {
			return nil, err
		}
		geminiRequest, ok := result.Value.(*dto.GeminiChatRequest)
		if !ok {
			return nil, fmt.Errorf("expected Gemini generateContent request, got %T", result.Value)
		}
		return geminiRequest, nil
		// APIDUO:messages-gemini-converters:END
	default:
		return nil, fmt.Errorf("converter %q does not support Anthropic Messages requests", converter)
	}
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}

	switch converter {
	case relayconvert.ConverterNone:
		return a.geminiAdaptor.ConvertGeminiRequest(c, info, request)
	case relayconvert.ConverterGeminiContentToOpenAIChat:
		return a.convertCrossProtocolChatRequest(c, info, converter, request)
	case relayconvert.ConverterGeminiContentToOpenAIResponses:
		return convertCrossProtocolResponsesRequest(c, info, converter, request)
	// APIDUO:messages-gemini-converters:BEGIN
	case relayconvert.ConverterGeminiContentToClaudeMessages:
		result, err := service.ConvertRequestByID(c, info, converter, request)
		if err != nil {
			return nil, err
		}
		claudeRequest, ok := result.Value.(*dto.ClaudeRequest)
		if !ok {
			return nil, fmt.Errorf("expected Anthropic Messages request, got %T", result.Value)
		}
		return claudeRequest, nil
		// APIDUO:messages-gemini-converters:END
	default:
		return nil, fmt.Errorf("converter %q does not support Gemini generateContent requests", converter)
	}
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}
	switch converter {
	case relayconvert.ConverterNone:
		return a.convertOpenAICompatibleResponsesRequest(c, info, request)
	case relayconvert.ConverterOpenAIResponsesToOpenAIChat:
		return a.convertCrossProtocolChatRequest(c, info, converter, request)
	case relayconvert.ConverterOpenAIResponsesToGemini:
		result, err := service.ConvertRequestByID(c, info, converter, request)
		if err != nil {
			return nil, err
		}
		geminiRequest, ok := result.Value.(*dto.GeminiChatRequest)
		if !ok {
			return nil, fmt.Errorf("expected Gemini generateContent request, got %T", result.Value)
		}
		return geminiRequest, nil
	case relayconvert.ConverterOpenAIResponsesToClaudeMessages:
		result, err := service.ConvertRequestByID(c, info, converter, request)
		if err != nil {
			return nil, err
		}
		claudeRequest, ok := result.Value.(*dto.ClaudeRequest)
		if !ok {
			return nil, fmt.Errorf("expected Anthropic Messages request, got %T", result.Value)
		}
		return claudeRequest, nil
	default:
		return nil, fmt.Errorf("converter %q does not support OpenAI Responses requests", converter)
	}
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}
	if converter != relayconvert.ConverterNone {
		return nil, fmt.Errorf("converter %q does not support embedding requests", converter)
	}
	return a.convertOpenAICompatibleEmbeddingRequest(c, info, request)
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}
	if converter != relayconvert.ConverterNone {
		return nil, fmt.Errorf("converter %q does not support audio requests", converter)
	}
	return a.convertOpenAICompatibleAudioRequest(c, info, request)
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	converter, err := a.resolveForConversion(c, info)
	if err != nil {
		return nil, err
	}
	if converter != relayconvert.ConverterNone {
		return nil, fmt.Errorf("converter %q does not support image requests", converter)
	}
	// APIDUO:image-edits-files-only:BEGIN
	if err := guardFileStreamEdits(c, info); err != nil {
		return nil, err
	}
	// APIDUO:image-edits-files-only:END
	return a.convertOpenAICompatibleImageRequest(c, info, request)
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	a.converted = true
	return a.openaiAdaptor.ConvertRerankRequest(c, relayMode, request)
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if err := a.resolve(nil, info); err != nil {
		return "", err
	}
	// APIDUO:image-protocol:BEGIN
	if target, ok, err := a.imageProtocolURL(info); ok {
		if err != nil {
			return "", err
		}
		return target, nil
	}
	// APIDUO:image-protocol:END
	if shouldUseGeminiStreamURL(a.converter, info) && info.RelayMode == relayconstant.RelayModeGemini {
		info.DisablePing = true
	}
	return a.routeURL(info)
}

// UseUpstreamPath sends the request to path, a path a provider plugin chose,
// in place of the route's upstream_path. The caller has checked that it
// starts with a single /.
func (a *Adaptor) UseUpstreamPath(path string) {
	a.upstreamPath, a.upstreamURL = path, ""
}

// UseUpstreamURL sends the request to target, an absolute http(s) address a
// provider plugin chose, in place of the route's; the route auth query still
// applies. An empty target keeps the route's address.
func (a *Adaptor) UseUpstreamURL(target string) {
	a.upstreamPath, a.upstreamURL = "", target
}

func (a *Adaptor) BuildModelListRequest(info *relaycommon.RelayInfo) (string, http.Header, error) {
	return a.buildManagementRequest(info, dto.AdvancedCustomModelListPath)
}

func (a *Adaptor) BuildBalanceRequest(info *relaycommon.RelayInfo) (string, http.Header, error) {
	return a.buildManagementRequest(info, dto.AdvancedCustomBalancePath)
}

func (a *Adaptor) buildManagementRequest(info *relaycommon.RelayInfo, managementPath string) (string, http.Header, error) {
	if info == nil {
		return "", nil, errors.New("missing relay info")
	}
	config := info.ChannelOtherSettings.AdvancedCustom
	if config == nil {
		return "", nil, errors.New("advanced_custom is required")
	}
	if err := config.Validate(); err != nil {
		return "", nil, err
	}
	var route dto.AdvancedCustomRoute
	var ok bool
	switch managementPath {
	case dto.AdvancedCustomModelListPath:
		route, ok = config.ModelListRoute()
	case dto.AdvancedCustomBalancePath:
		route, ok = config.BalanceRoute()
	default:
		return "", nil, fmt.Errorf("unsupported advanced custom management path: %s", managementPath)
	}
	if !ok {
		return "", nil, fmt.Errorf("advanced custom channel does not configure a %s route", managementPath)
	}
	converter := strings.TrimSpace(route.Converter)
	if converter == "" {
		converter = relayconvert.ConverterNone
	}
	if converter != relayconvert.ConverterNone {
		return "", nil, fmt.Errorf("converter %q does not support %s requests", converter, managementPath)
	}

	requestURL, err := buildRouteURL(route, converter, info, a.upstreamPath, a.upstreamURL)
	if err != nil {
		return "", nil, err
	}

	header := http.Header{}
	auth := route.Auth
	if auth == nil {
		header.Set("Authorization", "Bearer "+info.ApiKey)
		return requestURL, header, nil
	}

	switch strings.TrimSpace(auth.Type) {
	case dto.AdvancedCustomAuthTypeNone, dto.AdvancedCustomAuthTypeQuery:
	case dto.AdvancedCustomAuthTypeHeader:
		header.Set(strings.TrimSpace(auth.Name), applyAuthTemplate(auth.Value, info.ApiKey))
	default:
		return "", nil, fmt.Errorf("invalid advanced custom auth type: %s", auth.Type)
	}
	return requestURL, header, nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	if err := a.resolve(c, info); err != nil {
		return err
	}

	channel.SetupApiRequestHeader(info, c, header)
	auth := a.route.Auth
	if auth == nil {
		header.Set("Authorization", "Bearer "+info.ApiKey)
	} else {
		switch strings.TrimSpace(auth.Type) {
		case dto.AdvancedCustomAuthTypeNone:
		case dto.AdvancedCustomAuthTypeHeader:
			header.Set(strings.TrimSpace(auth.Name), applyAuthTemplate(auth.Value, info.ApiKey))
		case dto.AdvancedCustomAuthTypeQuery:
		default:
			return fmt.Errorf("invalid advanced custom auth type: %s", auth.Type)
		}
	}

	if shouldApplyClaudeHeaders(a.converter, info) {
		applyClaudeHeaders(c, header, info)
	}

	return nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return a.DoRequestWith(a, c, info, requestBody)
}

// DoRequestWith is DoRequest with the request URL and headers built by
// transport, which may add to the route's own: a provider plugin channel
// passes its adaptor to send the plugin credential.
func (a *Adaptor) DoRequestWith(transport channel.Adaptor, c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	if err := a.resolve(c, info); err != nil {
		return nil, err
	}
	if !a.converted && !a.route.SupportsPassThroughBody() {
		return nil, errors.New("advanced custom converter routes cannot be used with pass-through request body")
	}

	// APIDUO:image-edits-passthrough-guard:BEGIN
	// 透传模式（渠道或全局 PassThroughBodyEnabled）根本不走 ConvertImageRequest，
	// 那一道载体闸门就失效了：实测高级路由 + 透传的 edits 入口，文本引用会被原样
	// 转发给上游（bfl 回 422），与「只收文件流」的口径不一致。这里补一道，
	// multipart 已在转换阶段解析过时直接复用 c.Request.MultipartForm，不重复读盘。
	if err := guardFileStreamEdits(c, info); err != nil {
		return nil, err
	}
	// APIDUO:image-edits-passthrough-guard:END

	// APIDUO:image-protocol:BEGIN
	if resp, handled, err := a.doImageProtocolRequest(c, info); handled {
		return resp, err
	}
	// APIDUO:image-protocol:END

	if UsesFormRequest(c, info) {
		// APIDUO:image-edits-fold:BEGIN
		// 下游调 edits（multipart）、上游只有 generations（收 JSON）时，
		// 把表单折成 canonical JSON 再发；上游仍是 edits 端点时保持原样转发。
		if info.RelayMode == relayconstant.RelayModeImagesEdits {
			if body, handled, err := foldEditsRequestForJSONUpstream(c, a.route.UpstreamPath); handled {
				if err != nil {
					// 折叠失败一律是客户端的问题（不是图片、太大、表单解析不了）：
					// 必须回 4xx。包成普通 error 会被上层记成 500 do_request_failed，
					// 客户端看到一个可重试的服务端错误，就会一直重试同一个坏请求。
					return nil, types.NewOpenAIError(
						err,
						types.ErrorCodeInvalidRequest,
						http.StatusBadRequest,
						types.ErrOptionWithSkipRetry(),
					)
				}
				// 折叠后是 JSON，得让 SetupApiRequestHeader 带上 json 的 Content-Type
				// （否则会把客户端的 multipart boundary 一起发上去）。发完立刻还原：
				// 重试会用同一个 gin.Context 再走一遍 DoRequest，留着 JSON 头会让
				// 重试把原始 multipart body 当 JSON 发出去。
				originalContentType := c.Request.Header.Get("Content-Type")
				c.Request.Header.Set("Content-Type", "application/json")
				resp, requestErr := channel.DoApiRequest(a, c, info, bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", originalContentType)
				return resp, requestErr
			}
		}
		// APIDUO:image-edits-fold:END
		return channel.DoFormRequest(transport, c, info, requestBody)
	}
	if info.RelayMode == relayconstant.RelayModeRealtime {
		return channel.DoWssRequest(transport, c, info, requestBody)
	}
	return channel.DoApiRequest(transport, c, info, requestBody)
}

// UsesFormRequest reports a request whose body is multipart form data.
func UsesFormRequest(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return info.RelayMode == relayconstant.RelayModeAudioTranscription ||
		info.RelayMode == relayconstant.RelayModeAudioTranslation ||
		(info.RelayMode == relayconstant.RelayModeImagesEdits && !isJSONRequest(c))
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if err := a.resolve(c, info); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	// APIDUO:image-protocol:BEGIN
	if usage, apiErr, handled := a.doImageProtocolResponse(c, resp, info); handled {
		return usage, apiErr
	}
	// APIDUO:image-protocol:END

	switch a.converter {
	case dto.AdvancedCustomConverterSGLangRerank:
		return a.doSGLangRerankResponse(c, resp, info)
	case relayconvert.ConverterNone:
		return a.doNativeResponse(c, resp, info)
	case relayconvert.ConverterClaudeMessagesToOpenAIChat,
		relayconvert.ConverterGeminiContentToOpenAIChat:
		return a.openaiAdaptor.DoResponse(c, resp, info)
	case relayconvert.ConverterOpenAIChatToClaudeMessages,
		relayconvert.ConverterOpenAIResponsesToClaudeMessages:
		return a.claudeAdaptor.DoResponse(c, resp, info)
	// APIDUO:messages-gemini-converters:BEGIN
	case relayconvert.ConverterGeminiContentToClaudeMessages:
		return a.claudeAdaptor.DoResponse(c, resp, info)
	// APIDUO:messages-gemini-converters:END
	case relayconvert.ConverterOpenAIChatToGeminiContent:
		return a.geminiAdaptor.DoResponse(c, resp, info)
	case relayconvert.ConverterOpenAIResponsesToGemini:
		return a.geminiAdaptor.DoResponse(c, resp, info)
	// APIDUO:messages-gemini-converters:BEGIN
	case relayconvert.ConverterClaudeMessagesToGeminiContent:
		return a.geminiAdaptor.DoResponse(c, resp, info)
		// APIDUO:messages-gemini-converters:END
	case relayconvert.ConverterOpenAIChatToOpenAIResponses,
		relayconvert.ConverterClaudeMessagesToOpenAIResponses,
		relayconvert.ConverterGeminiContentToOpenAIResponses:
		// These handlers convert the Responses upstream into info.RelayFormat.
		if info.IsStream {
			return openai.OaiResponsesToChatStreamHandler(c, info, resp)
		}
		return openai.OaiResponsesToChatHandler(c, info, resp)
	case relayconvert.ConverterOpenAIResponsesToOpenAIChat:
		if info.IsStream {
			return openai.OaiChatToResponsesStreamHandler(c, info, resp)
		}
		return openai.OaiChatToResponsesHandler(c, info, resp)
	default:
		return nil, types.NewOpenAIError(fmt.Errorf("unsupported advanced custom converter: %s", a.converter), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
}

func (a *Adaptor) GetModelList() []string {
	models := make([]string, 0, len(openai.ModelList)+len(claude.ModelList)+len(gemini.ModelList))
	models = append(models, openai.ModelList...)
	models = append(models, claude.ModelList...)
	models = append(models, gemini.ModelList...)
	return lo.Uniq(models)
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}

func (a *Adaptor) doNativeResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		return a.claudeAdaptor.DoResponse(c, resp, info)
	case types.RelayFormatGemini:
		return a.geminiAdaptor.DoResponse(c, resp, info)
	default:
		return a.openaiAdaptor.DoResponse(c, resp, info)
	}
}

func (a *Adaptor) resolveForConversion(c *gin.Context, info *relaycommon.RelayInfo) (string, error) {
	if err := a.resolve(c, info); err != nil {
		return "", err
	}
	a.converted = true
	return a.converter, nil
}

func (a *Adaptor) resolve(c *gin.Context, info *relaycommon.RelayInfo) error {
	if a.resolved {
		return nil
	}
	if info == nil {
		return errors.New("missing relay info")
	}
	config := info.ChannelOtherSettings.AdvancedCustom
	if config == nil {
		return errors.New("advanced_custom is required")
	}
	// APIDUO:primary-endpoint:BEGIN
	// 空 upstream_path 在校验阶段是「跟随主端点」，不是缺配置：先按 primary 补齐副本，
	// 校验与匹配都基于补齐后的视图，存储里的空值不必改写。
	config = config.WithPrimaryFallback(info.ChannelOtherSettings.PrimaryEndpoint)
	// APIDUO:primary-endpoint:END
	// APIDUO:image-channel:BEGIN
	// 图片渠道的五个入口默认接管，路由表可以为空，校验按图片渠道的规则走；
	// 其它自定义渠道仍然要求至少一条路由。
	validate := config.Validate
	if protocol := info.ChannelOtherSettings.ImageProtocol; protocol != nil && protocol.Enabled {
		validate = config.ValidateForImageChannel
	}
	if err := validate(); err != nil {
		// APIDUO:image-channel:END
		return err
	}

	incomingPath := incomingRequestPath(c, info)
	route, ok := config.MatchPathForModel(incomingPath, info.OriginModelName)
	if ok {
		route.Converter = strings.TrimSpace(route.Converter)
		if route.Converter == "" {
			route.Converter = relayconvert.ConverterNone
		}
		a.route = route
		a.converter = route.Converter
		// APIDUO:primary-endpoint:BEGIN
		// 路由没写上游路径时跟随渠道主端点（primary_endpoint）。写了的保持原样，
		// 这就是「主端点 + 派生 + 显式覆盖」三层里的最后一层。
		if strings.TrimSpace(a.route.UpstreamPath) == "" {
			primary := info.ChannelOtherSettings.ResolveRouteUpstream("")
			if primary == "" {
				return fmt.Errorf(
					"advanced custom route for %s has no upstream path and the channel declares no primary_endpoint",
					incomingPath,
				)
			}
			a.route.UpstreamPath = primary
		}
		// APIDUO:primary-endpoint:END
		a.resolved = true
		return nil
	}
	// APIDUO:primary-endpoint:BEGIN
	// 图片协议的五个入口全部默认接管，不依赖路由表。这里必须放行——选择器放行之后，
	// GetRequestURL 会在 DoRequest 之前再解析一次路由，解析不出来就是 500，协议根本
	// 没机会跑。真实 URL 由 prepareImageProtocol 的 plan 决定，这里给的只是预检用的落点。
	if protocol := info.ChannelOtherSettings.ImageProtocol; protocol.ServesPath(incomingPath) {
		primary := protocol.WithChannelPrimary(info.ChannelOtherSettings.PrimaryEndpoint).Primary()
		if strings.TrimSpace(primary) != "" {
			a.route = dto.AdvancedCustomRoute{
				IncomingPath: incomingPath,
				UpstreamPath: primary,
				Converter:    relayconvert.ConverterNone,
			}
			a.converter = relayconvert.ConverterNone
			a.resolved = true
			return nil
		}
	}
	// APIDUO:primary-endpoint:END
	return fmt.Errorf("advanced custom channel does not support request path %s for model %s", incomingPath, info.OriginModelName)
}

func incomingRequestPath(c *gin.Context, info *relaycommon.RelayInfo) string {
	if c != nil && c.Request != nil && c.Request.URL != nil {
		return common.NormalizeRelayPath(c.Request.URL.Path)
	}
	if info == nil {
		return ""
	}
	path, _, _ := strings.Cut(info.RequestURLPath, "?")
	return common.NormalizeRelayPath(path)
}

func (a *Adaptor) routeURL(info *relaycommon.RelayInfo) (string, error) {
	return buildRouteURL(a.route, a.converter, info, a.upstreamPath, a.upstreamURL)
}

// buildRouteURL builds the URL of a request on route. A non-empty
// upstreamPath takes the place of the route's upstream_path: it joins the
// channel base URL, or the origin of an upstream_path that is a full URL, and
// {model} is not replaced in it. A non-empty upstreamURL takes the place of
// the whole address.
func buildRouteURL(route dto.AdvancedCustomRoute, converter string, info *relaycommon.RelayInfo, upstreamPath, upstreamURL string) (string, error) {
	routePath := applyUpstreamPathTemplate(strings.TrimSpace(route.UpstreamPath), info)
	if upstreamURL != "" {
		routePath = upstreamURL
	}
	parsedURL, err := resolveUpstreamTargetURL(routePath, info)
	if err != nil {
		return "", err
	}
	if upstreamPath != "" {
		baseURL := info.ChannelBaseUrl
		if !strings.HasPrefix(routePath, "/") {
			baseURL = (&url.URL{Scheme: parsedURL.Scheme, User: parsedURL.User, Host: parsedURL.Host}).String()
		}
		if parsedURL, err = joinBaseURLAndUpstreamPath(baseURL, upstreamPath); err != nil {
			return "", err
		}
	}
	if shouldUseGeminiStreamURL(converter, info) {
		useGeminiStreamGenerateContentURL(parsedURL)
	}
	if info != nil && info.RelayMode == relayconstant.RelayModeRealtime {
		switch parsedURL.Scheme {
		case "https":
			parsedURL.Scheme = "wss"
		case "http":
			parsedURL.Scheme = "ws"
		}
	}
	if route.Auth != nil && strings.TrimSpace(route.Auth.Type) == dto.AdvancedCustomAuthTypeQuery {
		query := parsedURL.Query()
		query.Set(strings.TrimSpace(route.Auth.Name), applyAuthTemplate(route.Auth.Value, info.ApiKey))
		parsedURL.RawQuery = query.Encode()
	}
	return parsedURL.String(), nil
}

func resolveUpstreamTargetURL(upstreamPath string, info *relaycommon.RelayInfo) (*url.URL, error) {
	if strings.HasPrefix(upstreamPath, "/") {
		if strings.HasPrefix(upstreamPath, "//") {
			return nil, errors.New("advanced custom upstream path must be a full URL or a path starting with /")
		}
		if info == nil || strings.TrimSpace(info.ChannelBaseUrl) == "" {
			return nil, errors.New("channel base URL is required when advanced custom upstream path is relative")
		}
		return joinBaseURLAndUpstreamPath(info.ChannelBaseUrl, upstreamPath)
	}

	parsedURL, err := url.Parse(upstreamPath)
	if err != nil {
		return nil, err
	}
	if parsedURL.Scheme == "" || parsedURL.Host == "" {
		return nil, errors.New("advanced custom upstream path must be a full URL or a path starting with /")
	}
	if !strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https") {
		return nil, errors.New("advanced custom upstream path must use http or https")
	}
	return parsedURL, nil
}

func joinBaseURLAndUpstreamPath(baseURL string, upstreamPath string) (*url.URL, error) {
	parsedBaseURL, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, err
	}
	if parsedBaseURL.Scheme == "" || parsedBaseURL.Host == "" {
		return nil, errors.New("channel base URL must be a full URL when advanced custom upstream path is relative")
	}
	if !strings.EqualFold(parsedBaseURL.Scheme, "http") && !strings.EqualFold(parsedBaseURL.Scheme, "https") {
		return nil, errors.New("channel base URL must use http or https when advanced custom upstream path is relative")
	}

	parsedPath, err := url.Parse(upstreamPath)
	if err != nil {
		return nil, err
	}
	parsedBaseURL.Path = strings.TrimRight(parsedBaseURL.Path, "/") + "/" + strings.TrimLeft(parsedPath.Path, "/")
	parsedBaseURL.RawPath = ""
	parsedBaseURL.RawQuery = parsedPath.RawQuery
	parsedBaseURL.Fragment = parsedPath.Fragment
	return parsedBaseURL, nil
}

func applyUpstreamPathTemplate(upstreamPath string, info *relaycommon.RelayInfo) string {
	if info == nil {
		return upstreamPath
	}
	return strings.ReplaceAll(upstreamPath, advancedCustomModelPlaceholder, info.UpstreamModelName)
}

func shouldUseGeminiStreamURL(converter string, info *relaycommon.RelayInfo) bool {
	// APIDUO:messages-gemini-converters:BEGIN
	if info != nil && info.IsStream && converter == relayconvert.ConverterClaudeMessagesToGeminiContent {
		return true
	}
	// APIDUO:messages-gemini-converters:END
	return info != nil &&
		info.IsStream &&
		(converter == relayconvert.ConverterOpenAIChatToGeminiContent ||
			converter == relayconvert.ConverterOpenAIResponsesToGemini ||
			(converter == relayconvert.ConverterNone && info.RelayFormat == types.RelayFormatGemini))
}

func useGeminiStreamGenerateContentURL(parsedURL *url.URL) {
	if strings.Contains(parsedURL.Path, ":generateContent") {
		parsedURL.Path = strings.Replace(parsedURL.Path, ":generateContent", ":streamGenerateContent", 1)
	}
	if strings.Contains(parsedURL.Path, ":streamGenerateContent") {
		query := parsedURL.Query()
		query.Set("alt", "sse")
		parsedURL.RawQuery = query.Encode()
	}
}

func shouldApplyClaudeHeaders(converter string, info *relaycommon.RelayInfo) bool {
	// APIDUO:messages-gemini-converters:BEGIN
	if converter == relayconvert.ConverterGeminiContentToClaudeMessages {
		return true
	}
	// APIDUO:messages-gemini-converters:END
	return converter == relayconvert.ConverterOpenAIChatToClaudeMessages ||
		converter == relayconvert.ConverterOpenAIResponsesToClaudeMessages ||
		(converter == relayconvert.ConverterNone && info != nil && info.RelayFormat == types.RelayFormatClaude)
}

func applyClaudeHeaders(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) {
	anthropicVersion := ""
	if c != nil && c.Request != nil {
		anthropicVersion = c.Request.Header.Get("anthropic-version")
	}
	if anthropicVersion == "" {
		anthropicVersion = "2023-06-01"
	}
	header.Set("anthropic-version", anthropicVersion)
	if c != nil {
		claude.CommonClaudeHeadersOperation(c, header, info)
	}
}

func applyAuthTemplate(template string, apiKey string) string {
	return strings.ReplaceAll(template, "{api_key}", apiKey)
}

func isJSONRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return strings.Contains(strings.ToLower(c.Request.Header.Get("Content-Type")), "application/json")
}

// convertCrossProtocolChatRequest converts a Claude, Gemini, or Responses request into an
// OpenAI chat completions request for an OpenAI-compatible upstream. Streaming requests
// always ask the upstream for usage, because the downstream protocol reports usage in its
// own format and never carries stream_options itself.
func (a *Adaptor) convertCrossProtocolChatRequest(c *gin.Context, info *relaycommon.RelayInfo, converter string, request any) (any, error) {
	result, err := service.ConvertRequestByID(c, info, converter, request)
	if err != nil {
		return nil, err
	}
	chatRequest, ok := result.Value.(*dto.GeneralOpenAIRequest)
	if !ok {
		return nil, fmt.Errorf("expected OpenAI chat completions request, got %T", result.Value)
	}
	if info.SupportStreamOptions && info.IsStream {
		chatRequest.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
	return a.convertOpenAICompatibleRequest(c, info, chatRequest)
}

// convertCrossProtocolResponsesRequest converts a Claude or Gemini client
// request for an OpenAI Responses upstream.
func convertCrossProtocolResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, converter string, request any) (any, error) {
	result, err := service.ConvertRequestByID(c, info, converter, request)
	if err != nil {
		return nil, err
	}
	responsesRequest, ok := result.Value.(*dto.OpenAIResponsesRequest)
	if !ok {
		return nil, fmt.Errorf("expected OpenAI Responses request, got %T", result.Value)
	}
	return responsesRequest, nil
}

func (a *Adaptor) convertOpenAICompatibleRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	old := info.ChannelType
	info.ChannelType = constant.ChannelTypeOpenAI
	converted, err := a.openaiAdaptor.ConvertOpenAIRequest(c, info, request)
	info.ChannelType = old
	return converted, err
}

func (a *Adaptor) convertOpenAICompatibleResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	old := info.ChannelType
	info.ChannelType = constant.ChannelTypeOpenAI
	converted, err := a.openaiAdaptor.ConvertOpenAIResponsesRequest(c, info, request)
	info.ChannelType = old
	return converted, err
}

func (a *Adaptor) convertOpenAICompatibleEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	old := info.ChannelType
	info.ChannelType = constant.ChannelTypeOpenAI
	converted, err := a.openaiAdaptor.ConvertEmbeddingRequest(c, info, request)
	info.ChannelType = old
	return converted, err
}

func (a *Adaptor) convertOpenAICompatibleAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	old := info.ChannelType
	info.ChannelType = constant.ChannelTypeOpenAI
	converted, err := a.openaiAdaptor.ConvertAudioRequest(c, info, request)
	info.ChannelType = old
	return converted, err
}

func (a *Adaptor) convertOpenAICompatibleImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	old := info.ChannelType
	info.ChannelType = constant.ChannelTypeOpenAI
	converted, err := a.openaiAdaptor.ConvertImageRequest(c, info, request)
	info.ChannelType = old
	return converted, err
}
