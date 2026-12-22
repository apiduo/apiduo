package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	// APIDUO:ws-lifecycle:BEGIN
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	// APIDUO:ws-lifecycle:END
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	/* APIDUO:async:BEGIN */
	apiduotrace "github.com/QuantumNous/new-api/pkg/apiduo/trace"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin" // APIDUO:trace:BEGIN
	// APIDUO:trace:END
	/* APIDUO:async:END */
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	case relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		err = relay.DeepSeekToolsHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	/* APIDUO:async:BEGIN */
	// APIDUO:trace:BEGIN
	apiduotrace.Begin(c)
	// APIDUO:trace:END
	/* APIDUO:async:END */
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
		// APIDUO:ws-lifecycle:BEGIN
		finishSocket := service.TrackWebSocket(c, ws, wsmanager.KindRealtime)
		if finishSocket == nil {
			return
		}
		defer finishSocket()
		// APIDUO:ws-lifecycle:END
	}

	var relayInfo *relaycommon.RelayInfo
	var ingressRecord []relaycommon.RequestPluginRecord
	/* APIDUO:remap-hardening:BEGIN */
	// Last defer: Finalize runs after the error path rendered into it. Realtime
	// is excluded because its frames bypass the writer.
	if relayFormat != types.RelayFormatOpenAIRealtime {
		hardening := helper.NewRemapHardeningWriter(c.Writer, func() (string, bool) {
			return relayInfo.GetOriginModelName(), helper.RemapResponseRewrite(c, relayInfo)
		})
		c.Writer = hardening
		defer hardening.Finalize()
	}
	// Registered first so that it runs last: the request plugins' report
	// hooks receive the request once the client has the whole response and
	// the request has settled.
	defer func() {
		requestplugin.Report(c, relayFormat, relayInfo, ingressRecord, newAPIError)
	}()

	defer func() {
		if newAPIError != nil {
			service.RecordRequestPolicyTermination(c, newAPIError)
			upstreamURLs := common.UpstreamAddresses(c)
			logger.LogError(c, common.LogText("relay error: %s", common.LocalLogPreview(newAPIError.MaskSensitiveError(upstreamURLs...))))
			// APIDUO:settlement-proof:BEGIN
			if errors.Is(newAPIError, service.ErrSettlementPending) && helper.MarkBillingPending(c) {
				return
			}
			// APIDUO:settlement-proof:END
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			// The catalog message carries its own request id, so order is free.
			// Gemini image channels opt in unconditionally: their errors are
			// rendered as the Gemini envelope, whose message must not carry the
			// upstream's own text (it names models/…). Text channels keep the
			// hardening switch so their existing diagnostics do not change.
			imageProtocolGemini := relayFormat == types.RelayFormatGemini &&
				helper.ImageProtocolEnabled(c, relayInfo)
			// Coding Plan 闸门错误码（coding_*）是网关自有的稳定客户端契约，不含上游身份，
			// 不能被 remap-hardening 改写成通用目录码（否则 403/429 语义与 Retry-After 分支失真）。
			if (helper.RemapHardeningEnabled(c, relayInfo) || imageProtocolGemini) && !keepStableCodingPlanErrorCode(newAPIError) {
				if imageProtocolGemini {
					// The Gemini image envelope freezes the message outright: its
					// upstream text names models and vendor error codes.
					newAPIError.SetClientFacing(requestId)
				} else {
					// Text endpoints standardise the identity fields either way, but
					// only a remapped model has an upstream name to substitute, so
					// request-shaped errors keep their explanation.
					upstreamModel, publicModel := helper.RemapModelIdentity(relayInfo)
					newAPIError.SetClientFacingActionable(requestId, upstreamModel, publicModel)
				}
				// Backoff hint survives the rewrite: it names no upstream.
				if retryAfter := helper.RetryAfterHint(newAPIError); retryAfter != "" {
					c.Header("Retry-After", retryAfter)
				}
			}
			// Write the status in place so both render calls stay upstream.
			if catalogStatus, ok := newAPIError.ClientErrorStatus(); ok {
				newAPIError.StatusCode = catalogStatus
			}
			/* APIDUO:remap-hardening:END */
			/* APIDUO:coding-plan-retry-after:BEGIN */
			applyCodingPlanRetryAfterHeader(c, newAPIError)
			/* APIDUO:coding-plan-retry-after:END */
			if relayFormat != types.RelayFormatOpenAIRealtime && c.Writer.Written() &&
				strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
				writeRelayStreamError(c, relayFormat, newAPIError)
				return
			}
			if relayFormat != types.RelayFormatOpenAIRealtime {
				c.Header("Content-Type", "application/json; charset=utf-8")
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError(upstreamURLs...))
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(upstreamURLs...),
				})
			// APIDUO:gemini-image-error:BEGIN
			case types.RelayFormatGemini:
				// 只有图片渠道用 Gemini 信封：它的 message 被冻结成码表文本，
				// 厂商错误码（code:"1302"）不进信封。普通 Gemini 渠道沿用上游的
				// OpenAI 形状，客户端要靠厂商码定位问题。
				if imageProtocolGemini {
					c.JSON(newAPIError.StatusCode, newAPIError.ToGeminiError())
				} else {
					c.JSON(newAPIError.StatusCode, gin.H{"error": newAPIError.ToOpenAIError(upstreamURLs...)})
				}
			// APIDUO:gemini-image-error:END
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(upstreamURLs...),
				})
			}
		}
	}()

	// Ingress takes the request plugin plan and may patch the stored body
	// before it is parsed. A Realtime session runs its instances on its
	// events instead.
	var ingressSteps []relaycommon.RequestPluginStep
	if relayFormat == types.RelayFormatOpenAIRealtime {
		requestplugin.StartRealtime(c)
	} else if ingressSteps, ingressRecord, newAPIError = requestplugin.Ingress(c, relayFormat); newAPIError != nil {
		// The request reached no channel; its error log shows what the
		// plugins did.
		ingress := &relaycommon.RelayInfo{}
		ingress.SetRequestPluginIngress(ingressSteps, ingressRecord)
		service.RecordRelayErrorLog(c, 0, newAPIError, ingress)
		return
	}

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}
	relayInfo.SetRequestPluginIngress(ingressSteps, ingressRecord)

	defer func() {
		recovered := recover()
		resultErr := newAPIError
		if recovered != nil {
			resultErr = types.NewError(fmt.Errorf("relay panic: %v", recovered), types.ErrorCodeBadResponse)
		}
		if relayFormat != types.RelayFormatOpenAIRealtime {
			perfmetrics.RecordRelayResult(c.Request.Context(), relayInfo, resultErr)
		}
		/* APIDUO:async:BEGIN */
		// APIDUO:trace:BEGIN
		apiduoTraceFinalize(c, relayInfo, resultErr, relayFormat)
		// APIDUO:trace:END
		/* APIDUO:async:END */
		if recovered != nil {
			panic(recovered)
		}
	}()

	generalSettings := operation_setting.GetGeneralSetting()
	if relayFormat == types.RelayFormatClaude && relayInfo.IsStream && generalSettings.PingIntervalEnabled {
		stopKeepAlive := helper.StartStreamKeepAlive(c, time.Duration(generalSettings.PingIntervalSeconds)*time.Second)
		defer stopKeepAlive()
	}

	if newAPIError = relay.PrepareRequestBilling(c, relayInfo); newAPIError != nil {
		return
	}
	defer func() {
		newAPIError = relay.RefundFailedRequestBilling(c, relayInfo, newAPIError)
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.StreamStatus = nil
		relayInfo.PerformanceBusinessRejection = false
		relayInfo.PerformanceOutputTokens = 0
		relayInfo.RetryIndex = retryParam.GetRetry()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		service.AppendUsedChannel(c, channel.Id)
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		// The request plugins' reply checks read the answer this attempt
		// writes; without a reply instance nothing changes.
		finishReply := requestplugin.Reply(c, relayFormat, relayInfo)
		/* APIDUO:remap-hardening:BEGIN */
		finishReply = helper.GuardRemapSettlement(c, relayInfo, finishReply)
		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}
		finishReply()
		newAPIError = helper.PreflightRemapHardening(c, relayInfo, newAPIError)
		/* APIDUO:remap-hardening:END */

		if newAPIError == nil {
			service.MarkRequestPolicySuccess(c, relayInfo.StreamStatus)
			relayInfo.LastError = nil
			return
		}

		// APIDUO:settlement-proof:BEGIN
		if errors.Is(newAPIError, service.ErrSettlementPending) {
			return
		}
		// APIDUO:settlement-proof:END
		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		decision := service.DecideRelayRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry())
		service.RecordPolicyFailure(c, channel.Id, newAPIError, decision)
		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError, relayInfo)

		if decision.Action != "retry" {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := common.LogText("retry: %s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
}

func writeRelayStreamError(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	// 心跳提交响应头后，最终错误继续通过同一个流返回。
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	if status == nil {
		status = relaycommon.NewStreamStatus()
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	}
	status.MarkFailed(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
	upstreamURLs := common.UpstreamAddresses(c)
	if format == types.RelayFormatClaude {
		_ = helper.ClaudeData(c, dto.ClaudeResponse{Type: "error", Error: apiError.ToClaudeError(upstreamURLs...)})
		return
	}
	// APIDUO:gemini-image-error:BEGIN
	if format == types.RelayFormatGemini && helper.ImageProtocolEnabled(c, nil) {
		// Gemini 没有 [DONE] 约定：写完这一帧流就结束。
		_ = helper.ObjectData(c, apiError.ToGeminiError())
		return
	}
	// APIDUO:gemini-image-error:END
	_ = helper.ObjectData(c, gin.H{"error": apiError.ToOpenAIError(upstreamURLs...)})
	helper.Done(c)
}

// CountClaudeTokens implements Anthropic's token-counting utility endpoint.
// It deliberately skips upstream generation and billing; callers use this
// endpoint to size prompts before creating a Message.
func CountClaudeTokens(c *gin.Context) {
	request, err := helper.GetAndValidateClaudeRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	info := relaycommon.GenRelayInfoClaude(c, request)
	inputTokens, err := service.CountRequestToken(c, request.GetTokenCountMeta(), info)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "api_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{"input_tokens": inputTokens})
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime", "responses"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		channel := &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}
		service.RequestPolicy(c).BeginAttempt(channel, info.UsingGroup)
		return channel, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelayRetryGetChannelFailed, map[string]any{"Group": selectGroup, "Model": info.OriginModelName, "Error": err.Error()})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelayRetryNoAvailableChannel, map[string]any{"Group": selectGroup, "Model": info.OriginModelName})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	service.RequestPolicy(c).BeginAttempt(channel, selectGroup)
	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	service.ProcessChannelError(c, channelError, err, relayInfo)
}

func RelayMidjourney(c *gin.Context) {
	policy := service.RequestPolicy(c)
	defer func() {
		if policy.Attempts > 0 && !policy.Successful {
			service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("Midjourney submission failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway, types.ErrOptionWithSkipRetry()))
		}
	}()
	var relayInfo *relaycommon.RelayInfo
	var reportErr *types.NewAPIError
	// Registered first so that it runs last: the request plugins' report
	// hooks receive a submission once the client has the response.
	defer func() {
		requestplugin.Report(c, types.RelayFormatMjProxy, relayInfo, nil, reportErr)
	}()
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	default:
		if reportErr = midjourneyRequestPlugins(c, relayInfo); reportErr != nil {
			code := constant.MjRequestError
			if reportErr.StatusCode >= http.StatusInternalServerError {
				code = constant.MjErrorUnknown
			}
			c.JSON(reportErr.StatusCode, gin.H{
				"description": common.MessageWithRequestId(reportErr.Error(), c.GetString(common.RequestIdKey)),
				"type":        string(reportErr.GetErrorCode()),
				"code":        code,
			})
			return
		}
		if relayInfo.RelayMode == relayconstant.RelayModeSwapFace {
			mjErr = relay.RelaySwapFace(c, relayInfo)
		} else {
			mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
		}
	}
	//err = relayMidjourneySubmit(c, relayMode)
	if mjErr != nil {
		// APIDUO:single-line-log:BEGIN
		logger.LogError(c, fmt.Sprint(mjErr))
		// APIDUO:single-line-log:END
		policy.Successful = false
		statusCode := http.StatusBadRequest
		// APIDUO:billing-recovery:BEGIN
		if mjErr.Description == "task_billing_pending" && c.Writer.Header().Get("X-Billing-Status") == "pending" {
			reportErr = types.NewErrorWithStatusCode(service.ErrSettlementPending, types.ErrorCodeUpdateDataError, http.StatusAccepted, types.ErrOptionWithSkipRetry())
			c.JSON(http.StatusAccepted, mjErr)
			return
		}
		// APIDUO:billing-recovery:END
		if mjErr.Code == 30 {
			mjErr.Result = i18n.T(c, i18n.MsgRelayGroupSaturated)
			statusCode = http.StatusTooManyRequests
		}
		reportErr = types.NewErrorWithStatusCode(fmt.Errorf("%s %s", mjErr.Description, mjErr.Result), types.ErrorCodeBadResponseStatusCode, statusCode)
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, common.LogText("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

// midjourneyRequestPlugins runs the request plugins of a Midjourney
// submission on its client body before the body is read: the request's
// ingress, then the late ingress of its channel. A Midjourney submission
// has one attempt, so the late record stays with the request's. A stop is
// written to the error log.
func midjourneyRequestPlugins(c *gin.Context, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	_, steps, record, apiErr := requestplugin.SubmitIngress(c, types.RelayFormatMjProxy, common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	relayInfo.SetRequestPluginIngress(steps, record)
	channelID := 0
	if apiErr == nil {
		relayInfo.InitChannelMeta(c)
		channelID = relayInfo.ChannelId
		_, apiErr = requestplugin.TaskAttempt(c, relayInfo)
		relayInfo.SetRequestPluginIngress(relayInfo.RequestPluginSteps, relayInfo.RequestPluginRecord)
	}
	if apiErr != nil {
		service.RecordRelayErrorLog(c, channelID, apiErr, relayInfo)
	}
	return apiErr
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	// The web fallback may already have applied static-asset cache headers.
	// A missing API or asset can appear after an upgrade; never cache its 404.
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, private, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

// RelayTaskPluginEndpoint keeps unclaimed shared-endpoint traffic on its
// existing handler while claimed requests enter the generation-pinned
// host-owned protocol bridge.
func RelayTaskPluginEndpoint(c *gin.Context, fallback gin.HandlerFunc) {
	/* APIDUO:sync-bridge:BEGIN */
	// A channel that enabled the sync bridge answers the synchronous Images
	// entry through the task pipeline. The claim matches one exact path, so
	// edits and the other plugin protocols are never diverted, and a pinned
	// plugin endpoint cannot reach here: its channel type is not the bridge's.
	if ApiduoSyncBridgeServe(c) {
		return
	}
	/* APIDUO:sync-bridge:END */
	pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint)
	if !exists {
		fallback(c)
		return
	}
	pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint)
	if !ok || pinned.Plugin == nil || pinned.Generation == nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": "Task protocol request failed",
				"type":    "new_api_error",
				"code":    "task_protocol_error",
			},
		})
		return
	}
	switch pinned.Protocol {
	case "openai_responses":
		serveTaskPluginProtocol(c, pinned, defaultPluginProtocolBridgeDeps())
	case pluginruntime.ProtocolOpenAIImage:
		serveTaskPluginImageProtocol(c, pinned, defaultPluginProtocolBridgeDeps())
	default:
		fallback(c)
	}
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

type taskSubmissionOutcome struct {
	Result    *relay.TaskSubmitResult
	Task      *model.Task
	RelayInfo *relaycommon.RelayInfo
}

func RelayTask(c *gin.Context) {
	var relayInfo *relaycommon.RelayInfo
	var taskErr *taskdto.TaskError
	// Registered first so that it runs last: the request plugins' report
	// hooks receive the submission once the client has the response.
	defer func() {
		requestplugin.Report(c, types.RelayFormatTask, relayInfo, nil, taskReportError(taskErr))
	}()
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		respondTaskSubmissionError(c, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if action := c.GetString("task_action"); action != "" {
		relayInfo.Action = action
	}

	if taskErr = relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	if taskErr = relay.ApplyOriginTaskAffinity(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}

	var outcome *taskSubmissionOutcome
	outcome, taskErr = executeTaskSubmission(c, relayInfo)
	if taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	presentTaskSubmission(c, outcome)
}

// taskReportError is the error a task submission's client received, as the
// request plugins' report record shows it; nil when it succeeded.
func taskReportError(taskErr *taskdto.TaskError) *types.NewAPIError {
	if taskErr == nil {
		return nil
	}
	err := taskErr.Error
	if err == nil {
		err = errors.New(taskErr.Message)
	}
	// APIDUO:billing-recovery:BEGIN
	if taskErr.NoRetry || errors.Is(err, model.ErrQuotaCommitUnknown) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(taskErr.Code), taskErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	// APIDUO:billing-recovery:END
	return types.NewErrorWithStatusCode(err, types.ErrorCode(taskErr.Code), taskErr.StatusCode)
}

// executeTaskSubmission owns the retry, billing, and persistence lifecycle.
// It deliberately performs no client response writes so JSON and protocol
// presenters share the same durable task barrier. Its cancellation semantics
// come from c.Request.Context: native task endpoints use the client context,
// while the Responses bridge supplies an independently bounded context.
func executeTaskSubmission(c *gin.Context, relayInfo *relaycommon.RelayInfo) (*taskSubmissionOutcome, *taskdto.TaskError) {
	/* APIDUO:async:BEGIN */
	return executeTaskSubmissionWith(c, relayInfo, apiduoTaskSubmit)
	/* APIDUO:async:END */
}

type taskSubmitAttempt func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError)

/* APIDUO:task-lifecycle:BEGIN */
func taskResponsesBackground(request pluginruntime.ProtocolRequestContext) bool {
	body, ok := request.Body.(map[string]any)
	if !ok || body["kind"] != string(pluginruntime.BodyJSON) {
		return false
	}
	value, _ := body["value"].(map[string]any)
	background, _ := value["background"].(bool)
	return background
}

func executeTaskSubmissionWith(
	c *gin.Context,
	relayInfo *relaycommon.RelayInfo,
	submit taskSubmitAttempt,
) (*taskSubmissionOutcome, *taskdto.TaskError) {
	policy := service.RequestPolicy(c)
	diagnostics := newTaskPluginSubmitDiagnostics(c)
	diagnostics.start(relayInfo)
	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	durable := false
	stage := "start"
	defer func() {
		// The client of a relayed event stream already holds the vendor's
		// work, so the submission is billed instead of refunded.
		if !durable && relayInfo.Billing != nil && !c.Writer.Written() {
			diagnostics.refund(stage)
			relayInfo.Billing.Refund(c)
		}
	}()
	stage = "before_attempt"
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_attempt", 0)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	// The request plugins' ingress runs once, on the client body, before the
	// submission is validated, priced or reserved; a changed body is decoded
	// again.
	stage = "request_plugins"
	var format types.RelayFormat = types.RelayFormatTask
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && (pinned.Protocol == string(types.RelayFormatOpenAIResponses) || pinned.Protocol == pluginruntime.ProtocolOpenAIImage) {
			format = types.RelayFormat(pinned.Protocol)
		}
	}
	ingressModel := relayInfo.OriginModelName
	if ingressModel == "" {
		ingressModel = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	}
	changed, ingressSteps, ingressRecord, ingressErr := requestplugin.SubmitIngress(c, format, ingressModel)
	relayInfo.SetRequestPluginIngress(ingressSteps, ingressRecord)
	if ingressErr != nil {
		// The submission reached no channel and reserved nothing; its error
		// log shows what the plugins did.
		service.RecordRelayErrorLog(c, 0, ingressErr, relayInfo)
		taskErr = requestplugin.TaskError(ingressErr)
		diagnostics.failed(stage, "request_plugin", taskErr, false)
		return nil, taskErr
	}
	if changed {
		if taskErr = middleware.RefreshTaskPluginRequest(c); taskErr != nil {
			diagnostics.failed(stage, "request_decode", taskErr, false)
			return nil, taskErr
		}
	}

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		relayInfo.RuntimeHeadersOverride = nil
		relayInfo.UseRuntimeHeadersOverride = false

		stage = "select_channel"
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("before_attempt", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			policy.BeginAttempt(channel, relayInfo.UsingGroup)
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", channelErr.StatusCode)
				break
			}
		}
		diagnostics.attempt(retryParam.GetRetry()+1, channel, relayInfo.LockedChannel != nil)

		service.AppendUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			stage = "read_body"
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		stage = "submit"
		result, taskErr = submit(c, relayInfo)
		if taskErr == nil {
			if result != nil {
				// The upstream accepted the work. A client disconnect after this
				// point must not cancel persistence or settlement: the native task
				// path shares the same durable barrier as the protocol bridges.
				restorePersistenceContext := detachTaskPersistenceContext(c)
				defer restorePersistenceContext()
				diagnostics.attemptSucceeded(retryParam.GetRetry()+1, result)
			}
			break
		}
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("after_submit", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}

		taskAPIError := taskSubmissionAPIError(taskErr)
		relayInfo.LastError = taskAPIError
		decision := decideTaskRetry(c, taskErr, common.RetryTimes-retryParam.GetRetry())
		service.RecordPolicyFailure(c, channel.Id, taskAPIError, decision)
		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				taskAPIError,
				relayInfo)
		} else if requestplugin.Stopped(taskErr) {
			// A request plugin stopped the attempt; its error log shows what
			// the plugins did.
			service.RecordRelayErrorLog(c, channel.Id, taskReportError(taskErr), relayInfo)
		}

		willRetry := decision.Action == "retry"
		diagnostics.attemptFailed(retryParam.GetRetry()+1, channel, taskErr, willRetry)
		if !willRetry {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := common.LogText("retry: %s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	if taskErr != nil {
		diagnostics.failed(stage, "task_error", taskErr, false)
		return nil, taskErr
	}
	if result == nil {
		taskErr = service.TaskErrorWrapperLocal(errors.New("task submission returned no result"), "task_submit_failed", http.StatusInternalServerError)
		diagnostics.failed("submit", "missing_result", taskErr, false)
		return nil, taskErr
	}
	// Reserve any submit-time upward billing adjustment before persistence.
	// This keeps insertion failures fully refundable while ensuring settlement
	// after the barrier normally has a zero positive delta. A relayed event
	// stream is billed even when this reserve fails: settlement then charges
	// past the available quota, as it does for any usage above its reservation.
	if relayInfo.Billing != nil {
		stage = "reserve"
		diagnostics.reserve("reserve_start", result.Quota)
		if reserveErr := relayInfo.Billing.Reserve(result.Quota); reserveErr != nil {
			// APIDUO:task-reserve:BEGIN
			if errors.Is(reserveErr, model.ErrQuotaCommitUnknown) && !model.IsPriorQuotaGap(reserveErr) {
				durable = true
				return nil, service.TaskErrorWrapperLocal(service.ErrSettlementPending, "task_billing_pending", http.StatusServiceUnavailable)
			}
			// APIDUO:task-reserve:END
			common.SysError(common.LogText("reserve adjusted task billing error: %s", reserveErr.Error()))
			// 可告警的风险标记：上游已受理（result 已返回）后追加预扣失败，非流式路径会退款，存在「上游已执行未计费」窗口。
			common.SysError(common.LogText("task_submission_orphan_risk stage=reserve_adjust request_id=%s task_id=%s platform=%s quota=%d streaming=%t error=%s", relayInfo.RequestId, relayInfo.PublicTaskID, result.Platform, result.Quota, c.Writer.Written(), reserveErr.Error()))
			if !c.Writer.Written() {
				taskErr = service.TaskErrorWrapperLocal(errors.New("insufficient quota for adjusted task cost"), string(types.ErrorCodeInsufficientUserQuota), http.StatusForbidden)
				// APIDUO:coding-plan-admission:BEGIN
				var apiErr *types.NewAPIError
				if service.IsCodingPlanRequest(c) && errors.As(reserveErr, &apiErr) {
					taskErr = service.TaskErrorFromAPIError(apiErr)
					taskErr.LocalError = true
				}
				// APIDUO:coding-plan-admission:END
				diagnostics.failed("reserve", "insufficient_quota", taskErr, false)
				return nil, taskErr
			}
		} else {
			diagnostics.reserve("reserve_complete", result.Quota)
		}
	}
	stage = "insert"
	task := model.InitTask(result.Platform, relayInfo)
	if raw, ok := c.Get(pluginruntime.ContextKeyProtocolRequest); ok {
		if request, ok := raw.(pluginruntime.ProtocolRequestContext); ok && request.Protocol == "openai_responses" {
			task.PrivateData.ResponsesBackground = taskResponsesBackground(request)
		}
	}
	task.PrivateData.Execution = service.TaskExecutionSnapshotFromContext(c)
	// APIDUO:coding-plan-scope:BEGIN
	if tokenID := c.GetInt(model.CodingPlanTokenContextKey); tokenID > 0 {
		task.PrivateData.CodingSeatId = c.GetInt(model.CodingPlanSeatContextKey)
		task.PrivateData.CodingTokenId = tokenID
		if relayInfo.RequestId != "" {
			if task.PrivateData.Execution == nil {
				task.PrivateData.Execution = &model.TaskExecutionSnapshot{}
			}
			task.PrivateData.Execution.RequestID = relayInfo.RequestId
		}
	}
	// APIDUO:coding-plan-scope:END
	/* APIDUO:async:BEGIN */
	// APIDUO:local-image-async:BEGIN
	// A task the gateway executes itself is marked here and nowhere else: this
	// is the only write of a task row, so the poller can trust the column and
	// skip it instead of asking a vendor about an id the vendor never issued.
	if result.Platform == apiduoLocalImageAsyncPlatform {
		task.ExecutionMode = model.TaskExecutionModeLocal
		if raw, ok := c.Get(apiduoLocalImageAsyncPlanKey); ok {
			if plan, ok := raw.(*apiduoLocalImageAsyncPlan); ok && plan != nil && len(plan.Origin) > 0 {
				if task.PrivateData.Execution == nil {
					task.PrivateData.Execution = &model.TaskExecutionSnapshot{}
				}
				// Only the untouched client body is stored. The prepared one is
				// derivable from it plus the channel's mapping, and keeping both
				// doubles the row while inviting them to disagree after a
				// failover.
				task.PrivateData.Execution.OriginRequest = plan.Origin
				task.PrivateData.Execution.UpstreamURL = plan.URL
			}
		}
	}
	// APIDUO:local-image-async:END
	// APIDUO:multi-key-task-binding:BEGIN
	// Async upstream APIs scope a task to the credential that created it. Record
	// which key this submission used; every later status poll or retry reads it
	// back instead of rotating to a key that cannot see the task (404, not 401).
	// Read from the context rather than relayInfo: the context is rewritten by
	// SetupContextForSelectedChannel on every attempt, so it names the key that
	// actually submitted this task, not the one from the first attempt.
	// The index is only a lookup hint — the fingerprint is the identity, because
	// editing the key list renumbers everything after the edit.
	task.PrivateData.MultiKeyIndex = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	if common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		// Only multi-key channels need the copy: a single-key channel's key is
		// still in channels.key, and extra copies of secrets are pure exposure.
		task.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint(common.GetContextKeyString(c, constant.ContextKeyChannelKey))
		task.PrivateData.UpstreamKey = common.GetContextKeyString(c, constant.ContextKeyChannelKey)
		task.PrivateData.UpstreamKeyAt = common.GetTimestamp()
	}
	// APIDUO:multi-key-task-binding:END
	/* APIDUO:async:END */
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	task.PrivateData.BillingSource = relayInfo.BillingSource
	task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
	task.PrivateData.TokenId = relayInfo.TokenId
	// APIDUO:billing-close:BEGIN
	if relayInfo.TokenId > 0 {
		task.PrivateData.BillingTokenRef = model.AccessTokenFingerprint(relayInfo.TokenKey)
	}
	// APIDUO:billing-close:END
	task.PrivateData.NodeName = common.NodeName
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		ModelPrice:        relayInfo.PriceData.ModelPrice,
		GroupRatio:        new(relayInfo.PriceData.GroupRatioInfo.GroupRatio),
		GroupSpecialRatio: relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio,
		HasSpecialRatio:   relayInfo.PriceData.GroupRatioInfo.HasSpecialRatio,
		ModelRatio:        new(relayInfo.PriceData.ModelRatio),
		OtherRatios:       relayInfo.PriceData.OtherRatios(),
		OriginModelName:   relayInfo.OriginModelName,
		PerCallBilling:    common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		TieredSnapshot:    relayInfo.TieredBillingSnapshot,
	}
	task.Quota = result.Quota
	task.Data = result.TaskData
	if len(result.PluginState) > 0 {
		task.PrivateData.PluginState = result.PluginState
	}
	// A request plugin instance that may report the task gets it once, at
	// its final state.
	task.PrivateData.RequestPlugins = requestplugin.TaskReport(c, relayInfo)
	task.Action = relayInfo.Action
	if immediate := result.Immediate; immediate != nil {
		task.Status = model.TaskStatus(immediate.Status)
		task.Progress = immediate.Progress
		if immediate.Status == model.TaskStatusSuccess || immediate.Status == model.TaskStatusFailure {
			task.FinishTime = time.Now().Unix()
		}
		if immediate.Status == model.TaskStatusFailure {
			task.FailReason = immediate.Reason
		}
		if immediate.Url != "" {
			task.PrivateData.ResultURL = immediate.Url
		} else if immediate.Status == model.TaskStatusSuccess {
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
	}
	// A native submit route may declare retainResult: false. It applies only
	// to immediate terminal results: the client receives the complete response
	// once, the upstream snapshot is never persisted, and the task is not
	// retrievable afterwards. An asynchronous result on such a route keeps its
	// snapshot because polling and retrieval need it. The OpenAI Images
	// protocol delivers its images inline in the same HTTP response, so its
	// immediate results follow the same rule; an asynchronous image task is
	// expected there and is polled inside the request.
	var insertOmits []string
	immediateTerminal := result.Immediate != nil && (result.Immediate.Status == model.TaskStatusSuccess || result.Immediate.Status == model.TaskStatusFailure)
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		pinned, ok := pinnedValue.(pluginruntime.PinnedRoute)
		if ok && pinned.Route.RetainResult != nil && !*pinned.Route.RetainResult {
			if immediateTerminal {
				task.PrivateData.ResultDiscarded = true
				insertOmits = append(insertOmits, "data")
			} else {
				logger.LogWarn(c, common.LogText("task plugin route %s %s declares retainResult: false but returned an asynchronous result; retaining task %s", pinned.Route.Method, pinned.Route.Path, task.TaskID))
			}
		}
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists && immediateTerminal {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == pluginruntime.ProtocolOpenAIImage {
			task.PrivateData.ResultDiscarded = true
			insertOmits = append(insertOmits, "data")
		}
	}
	diagnostics.insertStart(task)
	// APIDUO:task-log:BEGIN
	submissionCtx := service.TaskSubmissionContext(c, relayInfo, task)
	submissionCtx, decision := model.TrackSubmissionDecision(submissionCtx, relayInfo.RequestId, c.Writer.Written())
	defer decision.Close()
	prepaid := relayInfo.FinalPreConsumedQuota
	if relayInfo.Billing != nil {
		prepaid = relayInfo.Billing.GetPreConsumedQuota()
	}
	tokenPrepaid := prepaid
	if session, ok := relayInfo.Billing.(*service.BillingSession); ok {
		prepaid, tokenPrepaid = session.SubmissionReservation()
	}
	if relayInfo.TokenId <= 0 || relayInfo.IsPlayground {
		tokenPrepaid = 0
	}
	decision.SetReservation(prepaid, tokenPrepaid)
	insertErr := task.InsertWithContext(submissionCtx, insertOmits...)
	if insertErr != nil {
		durable = true
	}
	state := decision.Resolve(task, insertErr)
	if state == model.TaskCommitPending || state == model.TaskCommitConflict {
		return nil, service.TaskErrorWrapperLocal(errors.New("task submission requires reconciliation"), "task_commit_pending", http.StatusServiceUnavailable)
	}
	if state == model.TaskRolledBack {
		decision.Checkpoint("rolled_back")
		durable = false
		if decision.Pending() && !c.Writer.Written() {
			durable = true
			if session, ok := relayInfo.Billing.(*service.BillingSession); ok {
				if err := session.RefundAndWait(c, decision); err == nil {
					decision.Complete()
				}
			} else if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			} else {
				decision.Complete()
			}
		}
		// APIDUO:task-log:END
		common.SysError(common.LogText("insert task error: %s", insertErr.Error()))
		// 可告警的风险标记：上游已受理但任务行落库失败；非流式路径退出时会退款。
		if !c.Writer.Written() {
			common.SysError(common.LogText("task_submission_orphan_risk stage=insert request_id=%s task_id=%s platform=%s quota=%d refund_on_exit=true error=%s", relayInfo.RequestId, task.TaskID, result.Platform, result.Quota, insertErr.Error()))
		}
		taskErr = service.TaskErrorWrapperLocal(errors.New("failed to persist task"), "task_insert_failed", http.StatusInternalServerError)
		diagnostics.failed("insert", "database_error", taskErr, false)
		// The client of a relayed event stream already holds the vendor's
		// work, so it is settled and logged without a task row.
		if c.Writer.Written() {
			if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
				common.SysError(common.LogText("settle task billing error: %s", settleErr.Error()))
				return nil, taskErr
			}
			// APIDUO:task-decision:BEGIN
			if decision.Pending() {
				decision.Checkpoint("stream_settled")
				if logErr := model.RecordStreamedRollback(submissionCtx, task); logErr != nil {
					common.SysError(common.LogText("Streamed task handoff failed (task=%s): %s", task.TaskID, logErr.Error()))
					return nil, taskErr
				}
				decision.Checkpoint("stream_recorded")
			} else {
				service.LogTaskConsumption(c, relayInfo, task)
			}
			decision.Complete()
			// APIDUO:task-decision:END
		}
		return nil, taskErr
	}
	durable = true
	// APIDUO:task-decision:BEGIN
	decision.Checkpoint("task_committed")
	// APIDUO:task-decision:END
	/* APIDUO:async:BEGIN */
	// APIDUO:local-image-async:BEGIN
	// A local task exists only on paper until a worker is told about it. The
	// periodic pass is the safety net for rows a crash left behind; a live
	// submission says so directly, so the upstream starts now instead of on the
	// next scheduler tick.
	if task.ExecutionMode == model.TaskExecutionModeLocal {
		service.KickLocalImageAsyncWorker()
	}
	// APIDUO:local-image-async:END
	/* APIDUO:async:END */
	requestplugin.TaskCreated(c)
	if immediateTerminal {
		// Reported once settled, whatever the settlement did.
		defer requestplugin.ReportTask(task)
	}
	stage = "settle"
	diagnostics.durable(task)
	diagnostics.settleStart(task, result.Quota)

	if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
		common.SysError(common.LogText("settle task billing error: %s", settleErr.Error()))
		if !service.IsCodingPlanRequest(c) {
			// 可告警的风险标记：上游已受理、任务行已落库，但结算失败且返回 500（客户端可能重试）。
			common.SysError(common.LogText("task_submission_orphan_risk stage=settle request_id=%s task_id=%s platform=%s quota=%d task_durable=true http_status=500 error=%s", relayInfo.RequestId, task.TaskID, result.Platform, result.Quota, settleErr.Error()))
			taskErr = service.TaskErrorWrapperLocal(errors.New("failed to settle task billing"), "task_billing_settlement_failed", http.StatusInternalServerError)
			diagnostics.failed("settle", "billing_error", taskErr, true)
			return nil, taskErr
		}
		// The task row is durable and the upstream accepted the work. Coding Plan
		// settlement has persisted its intent (or is retried in the background),
		// so present the task instead of a 500: a client retry would only submit
		// a duplicate upstream task.
		diagnostics.failed("settle", "billing_error_deferred", service.TaskErrorWrapperLocal(settleErr, "task_billing_settlement_failed", http.StatusInternalServerError), true)
	}
	perfmetrics.RecordImmediateTaskResult(relayInfo, result.Immediate)
	if task.Status != model.TaskStatusFailure {
		service.MarkRequestPolicySuccess(c, nil)
	} else {
		policy.AddEvent(service.PolicyEvent{Decision: service.PolicyDecision{Action: "stop", Reason: "task_failed", Source: "upstream"}})
	}
	// APIDUO:task-log:BEGIN
	task.DeliverSubmissionLog(submissionCtx)
	decision.Complete()
	// APIDUO:task-log:END
	// APIDUO:task-usage-audit:BEGIN
	// A result that settled at submit never reaches the poller, so the fallback
	// audit has to be written here, once the task row exists. The call is a
	// no-op unless the frozen snapshot settled without the token count.
	if immediateTerminal && task.Status == model.TaskStatusSuccess {
		service.RecordTaskUsageFallbackAudit(c.Request.Context(), task, result.ReservedQuota, result.Quota)
	}
	// APIDUO:task-usage-audit:END
	diagnostics.complete(task, result.Quota)
	/* APIDUO:task-image-artifact:BEGIN */
	// 提交即终态的图片任务不经过轮询，这里补同一次转存尝试。调用点在
	// durable、结算与用量审计之后：存储不可用只影响交付地址，不影响任务。
	if immediateTerminal {
		service.PersistImageTaskResultURL(c.Request.Context(), task)
	}
	/* APIDUO:task-image-artifact:END */

	return &taskSubmissionOutcome{Result: result, Task: task, RelayInfo: relayInfo}, nil
}

/* APIDUO:task-lifecycle:END */

func presentTaskSubmission(c *gin.Context, outcome *taskSubmissionOutcome) {
	diagnostics := newTaskPluginSubmitDiagnostics(c)
	// A native route that relayed the vendor's event stream has answered.
	if c.Writer.Written() {
		diagnostics.present(outcome.Task, "native_stream")
		return
	}
	otherRatios := outcome.RelayInfo.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	if ratiosJSON, err := common.Marshal(otherRatios); err == nil {
		c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedRoute); ok && pinned.Plugin != nil && pinned.Route.Render != "" {
			view, err := service.BuildTaskPluginView(outcome.Task)
			requestValue, _ := c.Get(pluginruntime.ContextKeyRouteRequest)
			requestContext, _ := requestValue.(pluginruntime.RouteRequestContext)
			if err == nil {
				viewValue, valueErr := taskPluginProtocolJSONValue(view)
				if valueErr == nil {
					if body, callErr := pinned.Plugin.Engine.CallPath(c.Request.Context(), "native", []string{pinned.Route.Render}, requestContext.JSValue(), viewValue); callErr == nil {
						if replyErr := middleware.WriteNativeReply(c, http.StatusOK, body); replyErr == nil {
							diagnostics.present(outcome.Task, "native_presenter")
							return
						} else {
							logger.LogError(c, common.LogText("task plugin native submit presenter failed: %s", replyErr.Error()))
						}
					} else {
						logger.LogError(c, common.LogText("task plugin native submit presenter failed: %s", callErr.Error()))
					}
				} else {
					logger.LogError(c, common.LogText("encode task plugin native submit view failed: %s", valueErr.Error()))
				}
			} else {
				logger.LogError(c, common.LogText("build task plugin native submit view failed: %s", err.Error()))
			}
		}
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == "openai_video" && pinned.Operation.Name == "create" {
			diagnostics.present(outcome.Task, "openai_video_create")
			c.JSON(http.StatusOK, outcome.Task.ToOpenAIVideo())
			return
		}
	}
	/* APIDUO:async:BEGIN */
	// A sync-bridge request answers from the task it created: the client asked
	// the synchronous entry and cannot poll, so the wait happened just above
	// this presenter, before the response was written.
	if c.GetBool(string(constant.ApiduoSyncBridgeKey)) {
		diagnostics.present(outcome.Task, "sync_bridge")
		apiduoSyncBridgePresent(c, outcome)
		return
	}
	// APIDUO:image-async:BEGIN
	// 图像异步（protocol=images）的客户端只要一个任务号：这类上游受理就是
	// 202 + {task_id}，网关再塞 status/model/created_at 只是把自己的任务形状
	// 漏给客户端 —— 那些字段客户端既不用也不该依赖。
	// ChannelMeta 是嵌入的指针，没走 InitChannelMeta 的调用方（测试、
	// 或插件直调）在这里是 nil，判空后再读渠道配置。
	// The endpoint decides the shape, not the channel: a synchronous channel the
	// gateway executes itself has no advanced_async block to read a protocol
	// from, yet it serves the same contract. Every images entry — built-in or
	// channel-declared — has already been rewritten onto this path by the
	// dispatcher, so the path is the answer. A caller with no request at all
	// (a unit test of this function) has no endpoint either.
	if c.Request != nil && c.Request.URL != nil {
		if spec, ok := endpoint.LookupAsync(c.Request.URL.Path); ok && spec.Protocol == constant.ApiduoAsyncProtocolImages {
			diagnostics.present(outcome.Task, "image_async_create")
			// 202: the vendor accepted the work and the client should poll. The
			// upstreams that speak this shape answer 202 here, and a client that
			// treats 200 as "the image is ready" would read an accepted task as an
			// empty result.
			c.JSON(http.StatusAccepted, map[string]any{"task_id": outcome.Task.TaskID})
			return
		}
	}
	// APIDUO:image-async:END
	/* APIDUO:async:END */
	createdAt := outcome.Task.CreatedAt
	if createdAt == 0 {
		createdAt = outcome.Task.SubmitTime
	}
	diagnostics.present(outcome.Task, "host_fallback")
	c.JSON(http.StatusOK, map[string]any{
		"id":         outcome.Task.TaskID,
		"task_id":    outcome.Task.TaskID,
		"status":     "queued",
		"model":      outcome.RelayInfo.OriginModelName,
		"created_at": createdAt,
	})
}

func respondTaskSubmissionError(c *gin.Context, taskErr *taskdto.TaskError) {
	service.RecordRequestPolicyTermination(c, taskSubmissionAPIError(taskErr))
	newTaskPluginSubmitDiagnostics(c).presentError(taskErr)
	// The client of a relayed event stream already has the vendor's events,
	// including any error event; nothing can follow them.
	if c.Writer.Written() {
		return
	}
	if middleware.RespondTaskPluginError(c, taskErr) {
		return
	}
	respondTaskError(c, taskErr)
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	/* APIDUO:async:BEGIN */
	// APIDUO:local-image-async:BEGIN
	// 改写说的是「上游容量不足」，只对上游的 429 成立。本地拒绝（排队已满、
	// 参数非法）没有上游，套上这句话会让客户端去查一个不存在的上游问题。
	if taskErr.StatusCode == http.StatusTooManyRequests && !taskErr.LocalError {
		taskErr.Message = i18n.T(c, i18n.MsgRelayGroupUpstreamSaturated)
	}
	// APIDUO:local-image-async:END
	/* APIDUO:async:END */
	// APIDUO:coding-plan-task-error:BEGIN
	if taskErr.RetryAfter != "" {
		c.Header("Retry-After", taskErr.RetryAfter)
	}
	// APIDUO:coding-plan-task-error:END
	c.JSON(taskErr.StatusCode, taskErr)
}

// taskSubmissionAPIError adapts a task error for the shared relay error paths.
// TaskError.Error is nil for many local rejections, so fall back to the message.
func taskSubmissionAPIError(taskErr *taskdto.TaskError) *types.NewAPIError {
	err := taskErr.Error
	if err == nil {
		err = errors.New(taskErr.Message)
	}
	// APIDUO:billing-recovery:BEGIN
	if taskErr.NoRetry || errors.Is(err, model.ErrQuotaCommitUnknown) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(taskErr.Code), taskErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	// APIDUO:billing-recovery:END
	return types.NewOpenAIError(err, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
}

// decideTaskRetry is the single retry decision for task submissions. The
// reason is recorded in the request policy decision events of the log details.
func decideTaskRetry(c *gin.Context, taskErr *taskdto.TaskError, retryTimes int) service.PolicyDecision {
	stop := service.PolicyDecision{Action: "stop", Source: "system"}
	retry := service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "system"}
	switch {
	case taskErr == nil:
		stop.Reason = "request_completed"
		// APIDUO:billing-recovery:BEGIN
	case errors.Is(taskErr.Error, model.ErrQuotaCommitUnknown):
		stop.Reason = "local_rejection"
	// APIDUO:billing-recovery:END
	case taskErr.NoRetry:
		stop.Reason = "task_accepted"
	case requestplugin.Stopped(taskErr):
		stop.Reason, stop.Source = "local_rejection", "plugin"
	case service.ShouldSkipRetryAfterChannelAffinityFailure(c):
		stop.Reason, stop.Source = "strict_session", "session_rule"
		if source := service.RequestPolicy(c).SessionModeSource; source != "" {
			stop.Source = source
		}
	case retryTimes <= 0:
		stop.Reason, stop.Source = "attempt_budget_exhausted", "global"
	case service.GetChannelConstraints(c).SuppressesRetry():
		stop.Reason, stop.Source = "pinned_channel", "channel_constraint"
	// APIDUO:coding-plan-task-error:BEGIN
	// Coding Plan gate rejections are local admission errors (no channel can fix
	// them) and must not enter the 429/5xx channel retry loop.
	case strings.HasPrefix(taskErr.Code, "coding_"):
		stop.Reason, stop.Source = "local_rejection", "coding_plan"
	// APIDUO:coding-plan-task-error:END
	case taskErr.StatusCode == http.StatusTooManyRequests, taskErr.StatusCode == 307:
		return retry
	case taskErr.StatusCode/100 == 5:
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			stop.Reason = "system_retry_exclusion"
			break
		}
		return retry
	case taskErr.StatusCode == http.StatusBadRequest, taskErr.StatusCode == 408:
		// azure处理超时不重试
		stop.Reason = "status_not_retryable"
	case taskErr.LocalError:
		stop.Reason = "local_rejection"
	case taskErr.StatusCode/100 == 2:
		stop.Reason = "system_retry_exclusion"
	default:
		return retry
	}
	return stop
}
