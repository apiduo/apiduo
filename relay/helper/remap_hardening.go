package helper

import (
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// RemapHardeningEnabled reports whether the serving channel opted into hiding
// its mapping result. It deliberately does not require a matched mapping: an
// exhausted balance is rejected before the mapping helper runs, and that error
// must still leave through the gateway error catalog.
//
// ChannelMeta is embedded as a pointer and is only built by InitChannelMeta,
// which handlers call after the quota check. When it is still nil the channel
// settings the distributor wrote to the context are the only source.
func RemapHardeningEnabled(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info != nil && info.ChannelMeta != nil {
		return info.ChannelMeta.ChannelOtherSettings.RemapHardening
	}
	if c == nil {
		return false
	}
	settings, ok := common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	if !ok {
		return false
	}
	return settings.RemapHardening
}

// RemapResponseRewrite reports whether the response body still carries the
// executed model name. A channel without a matching mapping keeps its body
// untouched, which is why this is narrower than RemapHardeningEnabled.
func RemapResponseRewrite(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || !info.IsModelMapped {
		return false
	}
	return info.ChannelMeta.ChannelOtherSettings.RemapHardening
}

// Handlers settle before they return to Relay. Finish any buffered plugin
// output once, before the session becomes non-refundable.
type remapSettlement struct {
	relaycommon.BillingSettler
	info        *relaycommon.RelayInfo
	writer      *RemapHardeningWriter
	finishReply func()
}

// SettlementCommitted forwards the underlying settlement state so callers can
// tell a guard failure (still refundable) from a funding source that was
// already charged before a token-quota adjustment failed.
func (s *remapSettlement) SettlementCommitted() bool {
	reporter, ok := s.BillingSettler.(interface{ SettlementCommitted() bool })
	return ok && reporter.SettlementCommitted()
}

func (s *remapSettlement) Settle(quota int) error {
	if RemapResponseRewrite(nil, s.info) {
		s.finishReply()
		if err := s.writer.prepare(); err != nil {
			if s.writer.sse {
				markRemapStreamFailure(s.info)
			}
			// APIDUO:billing-recovery:BEGIN
			return types.NewErrorWithStatusCode(err, types.ErrorCodeResponseTooLarge, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	return s.BillingSettler.Settle(quota)
	// APIDUO:billing-recovery:END
}

// GuardRemapSettlement scopes the check to one attempt. ChannelMeta is still
// from the previous attempt here, so use the selected channel's context flag.
func GuardRemapSettlement(c *gin.Context, info *relaycommon.RelayInfo, finishReply func()) func() {
	if info.Billing == nil || !RemapHardeningEnabled(c, nil) {
		return finishReply
	}
	w := remapHardeningWriter(c)
	if w == nil {
		return finishReply
	}
	guard := &remapSettlement{BillingSettler: info.Billing, info: info, writer: w, finishReply: sync.OnceFunc(finishReply)}
	info.Billing = guard
	return func() {
		info.Billing = guard.BillingSettler
		guard.finishReply()
	}
}

func markRemapStreamFailure(info *relaycommon.RelayInfo) {
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.MarkFailed(string(types.ErrorCodeResponseTooLarge), string(types.ErrorTypeNewAPIError), http.StatusBadGateway)
}

// PreflightRemapHardening consumes failures even when a renderer ignored Write
// or the handler logged a settlement error and returned success.
func PreflightRemapHardening(c *gin.Context, info *relaycommon.RelayInfo, handlerErr *types.NewAPIError) *types.NewAPIError {
	w := remapHardeningWriter(c)
	if w == nil {
		return handlerErr
	}
	// An early handler error can leave the request keep-alive running across retries.
	if keepAlive := keepAliveWriter(c); keepAlive != nil {
		keepAlive.mutex.Lock()
		defer keepAlive.mutex.Unlock()
	}
	if !w.active || handlerErr != nil && !w.sse && w.failure == nil {
		return handlerErr
	}
	err := w.prepare()
	if err == nil {
		return handlerErr
	}
	w.resetForError()
	if w.sse {
		markRemapStreamFailure(info)
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	}
	if handlerErr != nil {
		return handlerErr
	}
	return types.NewErrorWithStatusCode(err, types.ErrorCodeResponseTooLarge, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

// PrepareClientFacingError applies the channel's client-facing error identity
// rules to apiError before it is rendered. Relay's error handler calls it for
// failures that reach the controller; stream-ending handlers that write their
// own error frame after partial output (Claude/Bedrock Stream.Finish) call it
// so both exits use the same catalog and Retry-After behavior.
func PrepareClientFacingError(c *gin.Context, info *relaycommon.RelayInfo, relayFormat types.RelayFormat, requestId string, apiError *types.NewAPIError) {
	if apiError == nil {
		return
	}
	// Coding Plan 闸门错误码（coding_*）是网关自有的稳定客户端契约，不含上游身份，
	// 不能被 remap-hardening 改写成通用目录码（否则 403/429 语义与 Retry-After 分支失真）。
	if strings.HasPrefix(string(apiError.GetErrorCode()), "coding_") {
		return
	}
	imageProtocolGemini := relayFormat == types.RelayFormatGemini && ImageProtocolEnabled(c, info)
	if !RemapHardeningEnabled(c, info) && !imageProtocolGemini {
		return
	}
	if imageProtocolGemini {
		// Gemini 图片信封直接冻结文案：上游文本会泄露模型名与厂商错误码。
		apiError.SetClientFacing(requestId)
	} else {
		// 文本端点标准化身份字段；只有重映射过的模型才有上游模型名要替换，
		// 因此请求形状的错误保留可操作说明。
		upstreamModel, publicModel := RemapModelIdentity(info)
		apiError.SetClientFacingActionable(requestId, upstreamModel, publicModel)
	}
	// Backoff hint survives the rewrite: it names no upstream.
	if c != nil {
		if retryAfter := RetryAfterHint(apiError); retryAfter != "" {
			c.Header("Retry-After", retryAfter)
		}
	}
	// Write the status in place so both render calls stay upstream.
	if catalogStatus, ok := apiError.ClientErrorStatus(); ok {
		apiError.StatusCode = catalogStatus
	}
}

// RemapModelIdentity returns the executed model name and the name the client
// asked for, in that order. Both are empty when this request was not remapped,
// which is the signal that an upstream message needs no substitution.
//
// ChannelMeta is embedded as a pointer and is nil until InitChannelMeta runs, so
// it must be checked before IsModelMapped: an error raised before the handler
// reaches the channel (an unpriced model, an exhausted balance) never builds it.
func RemapModelIdentity(info *relaycommon.RelayInfo) (upstream, public string) {
	if info == nil || info.ChannelMeta == nil || !info.IsModelMapped {
		return "", ""
	}
	return info.UpstreamModelName, info.OriginModelName
}

// ImageProtocolEnabled reports whether the serving channel has the image protocol
// on. It reads the same two sources as RemapHardeningEnabled: the relay info once
// InitChannelMeta has run, and the distributor's context settings before that.
func ImageProtocolEnabled(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info != nil && info.ChannelMeta != nil {
		protocol := info.ChannelMeta.ChannelOtherSettings.ImageProtocol
		return protocol != nil && protocol.Enabled
	}
	if c == nil {
		return false
	}
	settings, ok := common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	if !ok {
		return false
	}
	return settings.ImageProtocol != nil && settings.ImageProtocol.Enabled
}

// RetryAfterHint returns the upstream Retry-After value retained on the error,
// or an empty string when the upstream did not send one.
func RetryAfterHint(err *types.NewAPIError) string {
	if err == nil || len(err.Metadata) == 0 {
		return ""
	}
	var metadata struct {
		RetryAfter string `json:"retry_after"`
	}
	if common.Unmarshal(err.Metadata, &metadata) != nil {
		return ""
	}
	return metadata.RetryAfter
}
