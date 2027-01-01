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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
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

// ErrBillingSessionRefunded rejects Settle after the session has entered the
// refunded terminal state, preventing a second token-hold release.
var ErrBillingSessionRefunded = errors.New("billing session already refunded")

func isTokenOutputReserveRequest(info *relaycommon.RelayInfo) bool {
	if info == nil || info.TokenUnlimited || info.IsPlayground || info.TokenId <= 0 {
		return false
	}
	if info.PriceData.UsePrice || info.PriceData.FreeModel || info.ForcePreConsume || info.ImageRequestCount > 0 {
		return false
	}
	switch info.Request.(type) {
	case *dto.GeneralOpenAIRequest, *dto.ClaudeRequest, *dto.OpenAIResponsesRequest, *dto.GeminiChatRequest, *dto.OpenAIResponsesCompactionRequest:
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
		if req.MaxTokensToSample != nil && *req.MaxTokensToSample > 0 {
			maxTokens = max(maxTokens, min(uint64(*req.MaxTokensToSample), uint64(limitedTokenMaxOutputTokensCap)))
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
		res, cErr := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{
			P: float64(prompt), C: outTokens, Len: float64(prompt),
		}, input)
		if cErr != nil {
			return fundingQuota, nil
		}
		// Reserve the full evaluated cost at C=outTokens (covers higher output price,
		// tier switches driven by C, and token->fixed branch switches priced higher
		// than input). If output at max_tokens resolves to a fixed price cheaper than
		// or equal to fundingQuota, keep fundingQuota as the token pre-consume target.
		if res.BillingUnit != billingexpr.BillingUnitToken && res.ActualQuotaAfterGroup <= fundingQuota {
			return fundingQuota, nil
		}
		fullEst := res.ActualQuotaAfterGroup
		// Non-monotonic tiered expressions can switch to a more expensive fixed branch at an
		// intermediate completion count (e.g. c<=1000 -> fixed(20), c>1000 -> fixed(1)).
		// Bound fixed leaves from above so intermediate tiers cannot exceed the token hold.
		if fixedUpper, ok := fixedBranchQuotaUpperBound(snap.ExprString, mult); ok && fixedUpper > fullEst {
			fullEst = fixedUpper
		}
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
	if extraQuota > common.MaxQuota || fundingQuota > common.MaxQuota-extraQuota {
		return common.MaxQuota, nil
	}
	return fundingQuota + extraQuota, nil
}

// tokenOutputHoldNeeded reports whether the token leg must reserve output quota
// even when the funding pre-consume is 0 (BUG-1 zero-input bypass, or wallet-only
// trust bypass). TrustQuotaUSD exempts only the wallet leg: a limited API token
// with balance above the trust threshold must still hold worst-case output so
// concurrent requests cannot overdraw remain_quota (P0-2).
func (s *BillingSession) tokenOutputHoldNeeded() bool {
	if s.relayInfo == nil || s.relayInfo.IsPlayground {
		return false
	}
	return isTokenOutputReserveRequest(s.relayInfo)
}

// tokenLegBaseQuota returns the base pre-consume amount for the token leg.
// When the wallet leg is trusted (funding pre-consume skipped, effectiveQuota=0),
// the token leg still bases its hold on the original input estimate quota.
func (s *BillingSession) tokenLegBaseQuota(quota, effectiveQuota int) int {
	if s.trusted && s.tokenOutputHoldNeeded() {
		return quota
	}
	return effectiveQuota
}

// reserveTokenHoldSupplement handles reserve() for sessions whose token leg holds an
// output guarantee (tokenConsumed != preConsumedQuota, or tokenOutputHoldNeeded()).
// It recomputes the full token target against the current GroupRatioInfo/snapshot so
// cross-group repricing raises the token hold, while keeping wallet pre-consume rules
// (and the trusted wallet exemption) unchanged.
func (s *BillingSession) reserveTokenHoldSupplement(c *gin.Context, targetQuota int, requireAvailableQuota bool) error {
	if s.reserveUnresolved {
		return model.ErrQuotaCommitUnknown
	}
	if s.settled || s.refunded {
		return nil
	}
	if s.relayInfo != nil {
		_, imageRequest := s.relayInfo.Request.(*dto.ImageRequest)
		requireAvailableQuota = requireAvailableQuota || imageRequest || s.relayInfo.ImageRequestCount > 0
	}
	if targetQuota < s.preConsumedQuota {
		targetQuota = s.preConsumedQuota
	}
	walletExempt := s.trusted && !requireAvailableQuota
	fundingDelta := 0
	if !walletExempt {
		fundingDelta = targetQuota - s.preConsumedQuota
	}
	tokenTarget, err := limitedTokenPreConsumeTarget(c, s.relayInfo, targetQuota)
	if err != nil {
		return err
	}
	tokenDelta := tokenTarget - s.tokenConsumed
	if tokenDelta < 0 {
		tokenDelta = 0
	}
	if fundingDelta <= 0 && tokenDelta <= 0 {
		return nil
	}

	heldWallet, heldToken := s.preConsumedQuota, s.tokenConsumed
	record := func(fundingState, tokenState, compensation string, uncertain bool) {
		s.reserveUnresolved = uncertain
		if s.socket == nil {
			if uncertain {
				evidence := s.billingEvidence("supplement", targetQuota, fundingDelta)
				evidence.SetSupplement(fundingDelta, heldWallet, heldToken, fundingState, tokenState, compensation, true)
				if tokenState != "not_attempted" {
					evidence.TokenAttempt = tokenDelta
					evidence.TokenConfirmed = heldToken
					if tokenState == "confirmed" {
						evidence.TokenConfirmed = heldToken + tokenDelta
					}
				}
				model.RecordBillingGap(evidence)
			}
			return
		}
		s.socket.Reserved(s.socketRequest, s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.SubscriptionId, heldWallet, s.funding.Source())
		s.socket.SupplementDual(s.socketRequest, fundingDelta, tokenDelta, heldWallet, heldToken, fundingState, tokenState, compensation, uncertain)
	}
	record("pending", "not_attempted", "none", false)

	if fundingDelta > 0 {
		if err := s.reserveFunding(fundingDelta, requireAvailableQuota); err != nil {
			if model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest) {
				record("not_attempted", "not_attempted", "none", false)
				return err
			}
			if errors.Is(err, model.ErrQuotaCommitUnknown) {
				record("unknown", "not_attempted", "none", true)
				return model.ErrQuotaCommitUnknown
			}
			record("rejected", "not_attempted", "none", false)
			return err
		}
	}

	if tokenDelta > 0 {
		if err := s.reserveToken(tokenDelta); err != nil {
			prior := model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest)
			tokenState := "rejected"
			if prior {
				tokenState = "not_attempted"
			} else if errors.Is(err, model.ErrQuotaCommitUnknown) {
				tokenState = "unknown"
			}
			if fundingDelta == 0 {
				// Wallet leg was not touched: nothing to roll back, only token leg state remains unresolved/untouched.
				record("not_attempted", tokenState, "none", tokenState == "unknown" && !prior)
				if tokenState == "unknown" && !prior {
					return errors.Join(ErrSettlementPending, model.ErrQuotaCommitUnknown)
				}
				if prior {
					return err
				}
				return err
			}
			// Funding was supplemented above and token failed: roll back funding supplement.
			if rbErr := s.rollbackFundingReserve(fundingDelta); rbErr != nil {
				compStatus := "failed"
				if errors.Is(rbErr, model.ErrQuotaCommitUnknown) {
					compStatus = "unknown"
				}
				record("confirmed", tokenState, compStatus, true)
				return errors.Join(model.ErrQuotaCommitUnknown, rbErr)
			}
			record("confirmed", tokenState, "confirmed", tokenState == "unknown" && !prior)
			if tokenState == "unknown" && !prior {
				return model.ErrQuotaCommitUnknown
			}
			return err
		}
	}

	s.preConsumedQuota += fundingDelta
	s.tokenConsumed += tokenDelta
	s.extraReserved += fundingDelta
	if requireAvailableQuota {
		s.trusted = false
	}
	s.syncRelayInfo()
	return nil
}

// reserveRatioGroupChange handles cross-group retry for ratio-mode (non-tiered) billing.
// It runs only for existing sessions whose token leg uses the output hold and whose
// group ratio changed, keeping trusted wallets exempt and topping up token hold delta.
func reserveRatioGroupChange(c *gin.Context, info *relaycommon.RelayInfo) error {
	if info == nil || info.Billing == nil {
		return nil
	}
	s, ok := info.Billing.(*BillingSession)
	if !ok || s == nil {
		return nil
	}
	if !isTokenOutputReserveRequest(info) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded || s.reserveUnresolved {
		return nil
	}
	curRatio := info.PriceData.GroupRatioInfo.ModelMultiplier()
	if curRatio == 0 {
		curRatio = 1
	}
	lastRatio := s.lastGroupRatio
	if lastRatio <= 0 {
		lastRatio = curRatio
	}
	if lastRatio == curRatio {
		return nil
	}
	// Recompute wallet input pre-consume target under new group ratio using the same formula as ModelPriceHelper:
	// inputPre = prompt * PreConsumeMultiplier * ModelRatio * groupRatio.
	newInputPre := s.preConsumedQuota
	if prompt := info.GetEstimatePromptTokens(); prompt >= 0 {
		mult := 1.0
		if m, mErr := operation_setting.InputPreConsumeMultiplier(); mErr == nil && m > 0 {
			mult = m
		}
		f := float64(prompt) * mult * info.PriceData.ModelRatio * curRatio
		if q, qErr := common.QuotaFromFloatStrict(f); qErr == nil {
			newInputPre = q
		}
	}
	info.TieredBillingSnapshot = nil
	// Ensure token leg base uses full input estimate at new group ratio:
	// limitedTokenPreConsumeTarget adds prompt*modelRatio*mult plus outputExtra at new mult; since tokenTarget
	// for non-tiered is fundingQuota + outTokens*ModelRatio*CompletionRatio*mult, pass newInputPre as base.
	err := s.reserveTokenHoldSupplement(c, newInputPre, false)
	if err == nil {
		s.lastGroupRatio = curRatio
	}
	return err
}

// preConsumeTokenLegWithHold reserves the token leg inside preConsume BEFORE
// funding.PreConsume runs. Keeping token reservation first preserves the original
// rollback invariant: if funding pre-consume fails (or is rejected), the existing
// compensation path refunds s.tokenConsumed (which equals target here) in full.
// This session's preConsumeTarget caches target for the caller's tokenConsumed assignment.
func (s *BillingSession) preConsumeTokenLegWithHold(c *gin.Context, effectiveQuota int) error {
	target, err := limitedTokenPreConsumeTarget(c, s.relayInfo, effectiveQuota)
	if err != nil {
		return err
	}
	s.preConsumeTarget = target
	if target > 0 {
		if err := PreConsumeTokenQuota(s.relayInfo, target); err != nil {
			return err
		}
	}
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
	// Mirror upstream Settle: on token leg failure still populate subscription
	// post-delta snapshots below before returning, so log/notify values stay exact.
	var tokenSettleErr error
	if tokenDelta != 0 && !s.relayInfo.IsPlayground {
		if err := model.SettleTokenDelta(s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenDelta); err != nil {
			s.failedSettlement(actualQuota, true, err)
			tokenSettleErr = err
			common.SysLog(common.LogText("error settling limited-token hold adjustment (userId=%d, tokenId=%d, tokenDelta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, tokenDelta, err.Error()))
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
	if tokenSettleErr != nil {
		if s.reserveUnresolved {
			return errors.Join(ErrSettlementPending, tokenSettleErr)
		}
		return tokenSettleErr
	}
	return nil
}

// fixedBranchQuotaUpperBound scans tier(fixed(x)) leaves in a tiered expression and
// converts the largest fixed price (including literal multipliers up to 100x) to quota.
// Returns ok=false when the expression contains no fixed leaves.
func fixedBranchQuotaUpperBound(exprStr string, groupMult float64) (int, bool) {
	_, body := billingexpr.ParseExprVersion(exprStr)
	tree, err := parser.Parse(body)
	if err != nil || tree == nil || tree.Node == nil {
		return 0, false
	}
	var maxAmt float64
	found := false
	walkASTFixed(tree.Node, 1, &maxAmt, &found)
	if !found || maxAmt <= 0 {
		return 0, false
	}
	if groupMult <= 0 || math.IsNaN(groupMult) || math.IsInf(groupMult, 0) {
		groupMult = 1
	}
	f := maxAmt * float64(common.QuotaPerUnit) * groupMult
	if f <= 0 || f >= float64(common.MaxQuota) {
		return common.MaxQuota, true
	}
	q, qErr := common.QuotaFromFloatStrict(math.Ceil(f))
	if qErr != nil {
		return common.MaxQuota, true
	}
	return q, true
}

func walkASTFixed(node ast.Node, multFactor float64, maxAmt *float64, found *bool) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.CallNode:
		if id, ok := n.Callee.(*ast.IdentifierNode); ok && id.Value == "fixed" && len(n.Arguments) == 1 {
			if v, ok := constNumber(n.Arguments[0]); ok && v >= 0 {
				amt := v * multFactor
				if amt > *maxAmt {
					*maxAmt = amt
				}
				*found = true
			}
			return
		}
		for _, arg := range n.Arguments {
			walkASTFixed(arg, multFactor, maxAmt, found)
		}
	case *ast.BinaryNode:
		if n.Operator == "*" {
			// If multiplying a pricing branch by a literal factor, apply it; otherwise keep factor
			// conservative only for literal factors and walk both sides.
			if v, ok := constNumber(n.Right); ok && v > 0 && v <= 1000 {
				walkASTFixed(n.Left, multFactor*v, maxAmt, found)
				return
			}
			if v, ok := constNumber(n.Left); ok && v > 0 && v <= 1000 {
				walkASTFixed(n.Right, multFactor*v, maxAmt, found)
				return
			}
		}
		walkASTFixed(n.Left, multFactor, maxAmt, found)
		walkASTFixed(n.Right, multFactor, maxAmt, found)
	case *ast.ConditionalNode:
		walkASTFixed(n.Exp1, multFactor, maxAmt, found)
		walkASTFixed(n.Exp2, multFactor, maxAmt, found)
	}
}

func constNumber(n ast.Node) (float64, bool) {
	switch v := n.(type) {
	case *ast.IntegerNode:
		return float64(v.Value), true
	case *ast.FloatNode:
		return v.Value, true
	}
	return 0, false
}

func reserveRatioGroupChangeAPI(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if err := reserveRatioGroupChange(c, info); err != nil {
		if apiErr, ok := err.(*types.NewAPIError); ok {
			return apiErr
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return nil
}

func sHasTokenHold(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	bs, ok := info.Billing.(*BillingSession)
	return ok && bs != nil && bs.tokenConsumed > bs.preConsumedQuota
}
