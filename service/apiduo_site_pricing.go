package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ApplySiteCreditBillingForRequest runs BEFORE NewBillingSession / Gate pre-consume for every
// site-pool request (including image-per-call and async tasks), and:
//  1. Picks the pool to charge using pool-type priority (monthly subscription -> yearly -> topup
//     credit pack pool, FEFO within kind), skipping pools that cannot cover `estQuota`.
//  2. Writes the chosen pool into CodingPlanSubscriptionContextKey so boundSubscriptionId in
//     NewBillingSession, Gate pre-consume, settlement and refund all land on the SAME pool.
//  3. For token-metered text/reasoning requests, freezes the chosen pool's OWN model credit rates
//     into relayInfo.TieredBillingSnapshot (never another pool's unit price). Image / async tasks
//     keep their catalog quota pricing (displayed in credits via Q) but still draw from the pool
//     chosen here (e.g. subscription first, then topup pool after subscription runs out).
func ApplySiteCreditBillingForRequest(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) int {
	if c == nil || relayInfo == nil {
		return preConsumedQuota
	}
	raw, ok := c.Get(model.CodingPlanSubscriptionContextKey)
	if !ok {
		return preConsumedQuota
	}
	sub, ok := raw.(*model.UserSubscription)
	if !ok || sub == nil || !sub.IsSiteCreditSubscription() {
		return preConsumedQuota
	}
	tokenId := c.GetInt(model.CodingPlanTokenContextKey)
	if tokenId <= 0 || sub.CodingTeamSeats > 0 || c.GetInt(model.CodingPlanSeatContextKey) > 0 {
		return preConsumedQuota
	}

	// Image-per-call / async task detection: only token-metered text requests get credit expression override.
	isTokenMetered := true
	if relayInfo.TaskRelayInfo != nil {
		isTokenMetered = false
	}
	if relayInfo.Request != nil {
		switch relayInfo.Request.(type) {
		case *dto.ImageRequest:
			isTokenMetered = false
		}
	}

	mult, err := operation_setting.InputPreConsumeMultiplier()
	if err != nil || mult <= 0 {
		mult = 1.0
	}

	// Build snapshot on the current context pool first to get estimate for pool fitting.
	modelName := relayInfo.GetBillingModelName()
	siteSnap, serr := model.BuildSiteCreditBillingSnapshot(sub, modelName, relayInfo.GetEstimatePromptTokens(), mult)
	estQuota := preConsumedQuota
	if isTokenMetered && serr == nil && siteSnap != nil {
		estQuota = siteSnap.EstimatedQuotaAfterGroup
	} else if estQuota <= 0 {
		// For image / task requests where preConsumedQuota may not yet reflect the final estimate,
		// pass 0 so pool selection picks the highest-priority pool with positive remaining balance.
		estQuota = 0
	}

	// FEFO-by-pool-type routing across the user's personal site pools (subscription -> yearly -> topup).
	// When a BillingSession already exists (channel retry), stay on its pool so incremental reserves settle on it.
	var chosen *model.UserSubscription
	if relayInfo.Billing != nil {
		chosen = sub
	} else {
		tok := model.CodingPlanToken{Id: tokenId, UserId: relayInfo.UserId, UserSubscriptionId: sub.Id}
		if err := model.DB.Select("id", "user_id", "user_subscription_id", "seat_id").Where("id = ? AND user_id = ?", tokenId, relayInfo.UserId).First(&tok).Error; err == nil {
			if tok.SeatId > 0 {
				return preConsumedQuota
			}
		}
		chosen = model.ResolveSiteCreditPoolForToken(&tok, sub, modelName, estQuota)
		if chosen == nil {
			chosen = sub
		}
	}
	c.Set(model.CodingPlanSubscriptionContextKey, chosen)
	// Keep context mapping aligned with the chosen pool's model whitelist + frozen rates.
	model.ApplySiteSubscriptionModelMapping(c, chosen)
	if relayInfo.OriginModelName != "" {
		if target, ok := mappedTargetForModel(c, relayInfo.OriginModelName, chosen); ok {
			common.SetContextKey(c, constant.ContextKeyOriginalModel, target)
			if c.GetString("request_model") == "" {
				c.Set("request_model", relayInfo.OriginModelName)
			}
			relayInfo.OriginModelName = target
			if relayInfo.BillingModelName != "" && relayInfo.BillingModelName != target {
				relayInfo.BillingModelName = target
			}
		}
	}

	if !isTokenMetered {
		return preConsumedQuota
	}
	// Credit pools have no model-rate snapshot (or malformed snapshot): refuse to silently
	// fall back to catalog USD pricing, which would drain credit quota (Q=50,000) at USD units.
	if serr != nil || len(chosen.SubscriptionRates()) == 0 {
		return -1
	}
	// Always price against the CHOSEN pool's OWN frozen rates (never another pool's rates,
	// and never catalog USD prices). Model mapping for the chosen pool was applied above.
	chosenSnap, cErr := model.BuildSiteCreditBillingSnapshot(chosen, relayInfo.GetBillingModelName(), relayInfo.GetEstimatePromptTokens(), mult)
	if cErr != nil || chosenSnap == nil {
		// Try original client-facing name in case mapping already rewrote BillingModelName.
		chosenSnap, cErr = model.BuildSiteCreditBillingSnapshot(chosen, modelName, relayInfo.GetEstimatePromptTokens(), mult)
	}
	if cErr != nil || chosenSnap == nil {
		return -1
	}
	snap := chosenSnap

	// Freeze into relayInfo so settlement (TryTieredSettle), retries (refreshTieredBillingGroup)
	// and logs read the exact same expression.
	relayInfo.TieredBillingSnapshot = snap
	relayInfo.PriceData.FreeModel = false
	relayInfo.PriceData.UsePrice = false
	relayInfo.PriceData.GroupRatioInfo = types.GroupRatioInfo{GroupRatio: 1.0, GroupSpecialRatio: -1}
	return snap.EstimatedQuotaAfterGroup
}

func mappedTargetForModel(c *gin.Context, modelName string, sub *model.UserSubscription) (string, bool) {
	if raw, ok := c.Get("token_model_mapping"); ok {
		if table, ok := raw.(map[string]string); ok {
			if target, hit := table[modelName]; hit && target != "" {
				return target, true
			}
		}
	}
	// Already a TargetID in chosen pool's rates?
	for tid := range sub.SubscriptionRates() {
		if tid == modelName {
			return tid, true
		}
	}
	return "", false
}
