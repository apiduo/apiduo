package service

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// Limited-token output reservation (BUG-1):
// Input-only pre-consume lets concurrent requests on a limited API token pass the
// atomic balance check with tiny deposits and then settle real output costs by
// driving remain_quota negative. The token leg reserves worst-case output while
// wallet/subscription pre-consume and final settlement remain unchanged.
const (
	limitedTokenDefaultMaxOutputTokens = 8192
	// Align with request validators (relay/helper/valid_request.go maxTokensLimit = math.MaxInt32/2)
	// so a validated max_tokens is never silently truncated below the allowed value.
	limitedTokenMaxOutputTokensCap = math.MaxInt32 / 2
)

func isTokenOutputReserveRequest(info *relaycommon.RelayInfo) bool {
	if info == nil || info.TokenUnlimited || info.IsPlayground || info.TokenId <= 0 {
		return false
	}
	if info.PriceData.UsePrice || info.PriceData.FreeModel || info.ForcePreConsume || info.ImageRequestCount > 0 {
		return false
	}
	switch info.Request.(type) {
	case *dto.GeneralOpenAIRequest, *dto.ClaudeRequest, *dto.OpenAIResponsesRequest, *dto.GeminiChatRequest:
		return true
	}
	if info.Request == nil {
		switch info.RelayMode {
		case relayconstant.RelayModeChatCompletions,
			relayconstant.RelayModeCompletions,
			relayconstant.RelayModeResponses,
			relayconstant.RelayModeGemini,
			relayconstant.RelayModeResponsesCompact:
			return true
		}
	}
	return false
}

func uint64FromPositiveFloat(v any) uint64 {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	return uint64(min(f, float64(limitedTokenMaxOutputTokensCap)))
}

func uint64FromUintPtr(p *uint) uint64 {
	if p == nil || *p == 0 {
		return 0
	}
	return min(uint64(*p), uint64(limitedTokenMaxOutputTokensCap))
}

func limitedTokenOutputTokens(c *gin.Context, info *relaycommon.RelayInfo) uint64 {
	var maxTokens, maxCompletionTokens, maxOutputTokens uint64
	switch req := info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxTokens = uint64FromUintPtr(req.MaxTokens)
		maxCompletionTokens = uint64FromUintPtr(req.MaxCompletionTokens)
	case *dto.ClaudeRequest:
		if req.MaxTokens != nil && *req.MaxTokens > 0 {
			maxTokens = min(uint64(*req.MaxTokens), uint64(limitedTokenMaxOutputTokensCap))
		}
	case *dto.OpenAIResponsesRequest:
		maxOutputTokens = uint64FromUintPtr(req.MaxOutputTokens)
	case *dto.GeminiChatRequest:
		maxOutputTokens = uint64FromUintPtr(req.GenerationConfig.MaxOutputTokens)
	default:
		body, err := limitedTokenRequestBody(c, info)
		if err == nil && len(body) > 0 && len(body) <= 4<<20 {
			var fields map[string]any
			if common.Unmarshal(body, &fields) == nil {
				maxTokens = uint64FromPositiveFloat(fields["max_tokens"])
				maxCompletionTokens = uint64FromPositiveFloat(fields["max_completion_tokens"])
				maxOutputTokens = uint64FromPositiveFloat(fields["max_output_tokens"])
				if cfg, ok := fields["generationConfig"].(map[string]any); ok {
					maxOutputTokens = max(maxOutputTokens, uint64FromPositiveFloat(cfg["maxOutputTokens"]))
				}
			}
		}
	}
	limit := max(maxTokens, maxCompletionTokens, maxOutputTokens)
	if limit == 0 {
		limit = uint64(model_setting.GetClaudeSettings().GetDefaultMaxTokens(info.GetBillingModelName()))
		if limit == 0 {
			limit = limitedTokenDefaultMaxOutputTokens
		}
	}
	return min(limit, uint64(limitedTokenMaxOutputTokensCap))
}

func limitedTokenRequestBody(c *gin.Context, info *relaycommon.RelayInfo) ([]byte, error) {
	if info.BillingRequestInput != nil && len(info.BillingRequestInput.Body) > 0 {
		return info.BillingRequestInput.Body, nil
	}
	if c == nil || c.Request == nil {
		return nil, nil
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Request.Header.Get("Content-Type"))), "application/json") {
		return nil, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return nil, err
	}
	return storage.Bytes()
}

func limitedTokenPreConsumeTarget(c *gin.Context, info *relaycommon.RelayInfo, fundingQuota int) (int, error) {
	if !isTokenOutputReserveRequest(info) {
		return fundingQuota, nil
	}
	prompt := info.GetEstimatePromptTokens()
	if prompt < 0 {
		prompt = 0
	}
	outTokens := float64(limitedTokenOutputTokens(c, info))
	mult := info.PriceData.GroupRatioInfo.ModelMultiplier()
	var extra float64

	// Use the frozen TieredBillingSnapshot when present so pricing changes or
	// re-reads mid-request cannot diverge from what settlement will charge.
	if snap := info.TieredBillingSnapshot; snap != nil && !snap.TaskUsageBilling && snap.ExprString != "" {
		var input billingexpr.RequestInput
		if info.BillingRequestInput != nil {
			input = *info.BillingRequestInput
		}
		_, trace, err := billingexpr.RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, billingexpr.TokenParams{
			P: float64(prompt), C: outTokens, Len: float64(prompt),
		}, input)
		if err != nil {
			return fundingQuota, nil
		}
		// Fixed per-request branch selected by this input has no output token charge.
		if trace.BillingUnit != billingexpr.BillingUnitToken {
			return fundingQuota, nil
		}
		res, cErr := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{
			P: float64(prompt), C: outTokens, Len: float64(prompt),
		}, input)
		if cErr != nil || res.BillingUnit != billingexpr.BillingUnitToken {
			return fundingQuota, nil
		}
		// Reserve the larger of the funding hold and the full cost estimated at outTokens.
		fullEst := res.ActualQuotaAfterGroup
		if fullEst <= fundingQuota {
			return fundingQuota, nil
		}
		extra = float64(fullEst - fundingQuota)
	} else if billing_setting.GetBillingMode(info.GetBillingModelName()) == billing_setting.BillingModeTieredExpr {
		// Fallback only when ModelPriceHelper tiered ran outside PreConsumeBilling (tests).
		exprStr, ok := billing_setting.GetBillingExpr(info.GetBillingModelName())
		if !ok || strings.TrimSpace(exprStr) == "" {
			return fundingQuota, nil
		}
		exprHash := billingexpr.ExprHashString(exprStr)
		var input billingexpr.RequestInput
		if info.BillingRequestInput != nil {
			input = *info.BillingRequestInput
		}
		baseCost, _, baseErr := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, billingexpr.TokenParams{
			P: float64(prompt), Len: float64(prompt),
		}, input)
		withCost, trace, outErr := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, billingexpr.TokenParams{
			P: float64(prompt), C: outTokens, Len: float64(prompt),
		}, input)
		if baseErr != nil || outErr != nil || trace.BillingUnit != billingexpr.BillingUnitToken || withCost <= baseCost {
			return fundingQuota, nil
		}
		extra = (withCost - baseCost) / 1_000_000 * common.QuotaPerUnit * mult
	} else {
		perToken := float64(info.PriceData.ModelRatio * info.PriceData.CompletionRatio)
		extra = outTokens * perToken * mult * float64(info.PriceData.OtherRatioMultiplier())
	}

	extraQuota, err := common.QuotaFromFloatStrict(extra)
	if err != nil {
		return common.MaxQuota, nil
	}
	maxExtra := max(common.MaxQuota/16, fundingQuota*256)
	if extraQuota > maxExtra {
		extraQuota = maxExtra
	}
	if fundingQuota > common.MaxQuota-extraQuota {
		return common.MaxQuota, nil
	}
	return fundingQuota + extraQuota, nil
}

// reserveLimitedTokenOutputHold runs after funding pre-consume succeeds. It tops up
// the token leg with worst-case output cost for limited API tokens. If the extra
// hold cannot be reserved (insufficient token balance), the funding pre-consume is
// refunded synchronously before returning 403. If the extra hold's commit state is
// unknown (ErrQuotaCommitUnknown), the session enters reconciliation state instead
// of refunding funding blindly while an unknown token debit may already exist.
func (s *BillingSession) reserveLimitedTokenOutputHold(c *gin.Context) *types.NewAPIError {
	if s.trusted || s.settled || s.refunded || s.relayInfo == nil {
		return nil
	}
	target, err := limitedTokenPreConsumeTarget(c, s.relayInfo, s.preConsumedQuota)
	if err != nil {
		s.refund(c, true, nil)
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	extra := target - s.tokenConsumed
	if extra <= 0 {
		return nil
	}
	if err := PreConsumeTokenQuota(s.relayInfo, extra); err != nil {
		if errors.Is(err, model.ErrQuotaCommitUnknown) {
			// Extra token hold may have landed: never refund funding here or treat
			// this as a clean rejection. Leave to reconciliation.
			s.reserveUnresolved = true
			s.relayInfo.Billing = s
			evidence := s.billingEvidence("reservation", target, extra)
			evidence.Prepaid = s.tokenConsumed
			evidence.Token = "unknown"
			evidence.Funding = "confirmed"
			evidence.TokenAttempt = extra
			model.RecordBillingGap(evidence)
			return types.NewError(model.ErrQuotaCommitUnknown, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		refundErr := s.refund(c, true, nil)
		if refundErr != nil {
			common.SysError(common.LogText("failed to roll back funding pre-consume after limited token hold rejection (userId=%d, tokenId=%d): %s", s.relayInfo.UserId, s.relayInfo.TokenId, refundErr.Error()))
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	s.tokenConsumed += extra
	return nil
}

// settleWithTokenHold settles a session whose token pre-consume includes an extra
// output hold (s.tokenConsumed > s.preConsumedQuota). Caller holds s.mu.
// Funding leg runs exactly like BillingSession.Settle (including Coding zero-delta
// reservation finalization), then token delta releases the unused hold. If only the
// token adjustment fails after funding committed, fundingSettled stays true so a
// retry only replays the token adjustment without touching funding again.
func (s *BillingSession) settleWithTokenHold(actualQuota int) error {
	if s.settled {
		return nil
	}
	if s.reserveUnresolved {
		return model.ErrQuotaCommitUnknown
	}
	delta := actualQuota - s.preConsumedQuota
	tokenDelta := s.tokenConsumed - actualQuota // positive refunds token, negative charges token more

	// 1) Funding leg (or Coding zero-delta finalization)
	if !s.fundingSettled {
		if delta != 0 {
			if err := s.funding.Settle(delta); err != nil {
				s.failedSettlement(actualQuota, false, err)
				if s.reserveUnresolved {
					return errors.Join(ErrSettlementPending, err)
				}
				return err
			}
			s.fundingSettled = true
		} else if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.coding {
			if err := sub.finalizeCodingPlanAdmission(); err != nil {
				common.SysLog(common.LogText("error finalizing coding plan admission with token hold for request %s: %s", sub.requestId, err.Error()))
				return err
			}
			s.fundingSettled = true
		} else {
			// Non-coding funding with zero delta needs no SQL change and is confirmed.
			s.fundingSettled = true
		}
	}

	// 2) Token leg (release surplus hold or charge excess)
	if tokenDelta != 0 && !s.relayInfo.IsPlayground {
		if tokenErr := model.SettleTokenDelta(s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenDelta); tokenErr != nil {
			common.SysLog(common.LogText("error adjusting token hold settlement (userId=%d, tokenId=%d, tokenDelta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, tokenDelta, tokenErr.Error()))
			// Keep s.fundingSettled=true and s.settled=false so a caller retry of Settle
			// replays ONLY the token leg (funding is never charged/refunded twice).
			if s.socket == nil {
				evidence := s.billingEvidence("settlement", actualQuota, -tokenDelta)
				evidence.Prepaid = s.tokenConsumed
				out, _ := confirmCharge(s.relayInfo, true, false, tokenErr)
				evidence.SetOutcome(out)
				model.RecordBillingGap(evidence)
			}
			return errors.Join(ErrSettlementPending, tokenErr)
		}
	}

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		s.relayInfo.SubscriptionPostDelta += sub.settledDelta
		s.relayInfo.SubscriptionSettledUncovered += sub.settledUncovered
		if !sub.coding {
			if used, ok := model.SubscriptionAmountUsedSnapshot(sub.subscriptionId); ok {
				s.relayInfo.SubscriptionSettledUsed, s.relayInfo.SubscriptionSettledUsedKnown = used, true
			}
		}
	}
	s.settled = true
	return nil
}
