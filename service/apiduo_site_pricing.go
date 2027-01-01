package service

import (
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ApplySiteCreditBillingForRequest overrides the request's pricing snapshot with the frozen
// per-model credit unit prices of the site subscription (entitlement_version >= 1).
//
// Only token-metered text/reasoning requests are rewritten; image-per-call and async task billing
// continue on catalog quota (still displayed in credits via Q in the UI).
// Returns the (possibly adjusted) pre-consume quota so pre-consume, reserve and settlement all
// share the exact same frozen BillingSnapshot.
func ApplySiteCreditBillingForRequest(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) int {
	if c == nil || relayInfo == nil {
		return preConsumedQuota
	}
	raw, ok := c.Get(model.CodingPlanSubscriptionContextKey)
	if !ok {
		return preConsumedQuota
	}
	sub, ok := raw.(*model.UserSubscription)
	if !ok || !sub.IsSiteCreditSubscription() {
		return preConsumedQuota
	}
	// Skip async task & per-image fixed billing from token credit expression override
	if relayInfo.TaskRelayInfo != nil {
		return preConsumedQuota
	}
	if relayInfo.Request != nil {
		switch relayInfo.Request.(type) {
		case *dto.ImageRequest:
			return preConsumedQuota
		}
	}

	mult, err := operation_setting.InputPreConsumeMultiplier()
	if err != nil || mult <= 0 {
		mult = 1.0
	}
	snap, err := model.BuildSiteCreditBillingSnapshot(sub, relayInfo.GetBillingModelName(), relayInfo.GetEstimatePromptTokens(), mult)
	if err != nil || snap == nil {
		return preConsumedQuota
	}

	// FEFO pool routing for personal site pool keys (订阅积分先扣 -> 加量包积分后扣).
	// Pick pool BEFORE NewBillingSession so boundSubscriptionId, whitelist and pricing all use the chosen pool's Id.
	if tokenId := c.GetInt(model.CodingPlanTokenContextKey); tokenId > 0 && sub.CodingTeamSeats == 0 {
		tok := model.CodingPlanToken{Id: tokenId, UserId: relayInfo.UserId, UserSubscriptionId: sub.Id}
		// Prefer fresh token binding row so CAS rebind is accurate
		var fresh model.CodingPlanToken
		if err := model.DB.Select("id", "user_id", "user_subscription_id", "seat_id").Where("id = ? AND user_id = ?", tokenId, relayInfo.UserId).First(&fresh).Error; err == nil {
			tok = fresh
		}
		chosen := model.ResolveSiteCreditPoolForToken(&tok, sub, relayInfo.GetBillingModelName(), snap.EstimatedQuotaAfterGroup)
		if chosen != nil && chosen.Id != sub.Id {
			// Switch pricing snapshot to the chosen pool's own frozen credit rates (Q is same site-wide).
			if chosenSnap, serr := model.BuildSiteCreditBillingSnapshot(chosen, relayInfo.GetBillingModelName(), relayInfo.GetEstimatePromptTokens(), mult); serr == nil && chosenSnap != nil {
				snap = chosenSnap
			}
		}
		if chosen != nil {
			c.Set(model.CodingPlanSubscriptionContextKey, chosen)
		}
	}

	// Freeze into relayInfo so settlement (TryTieredSettle), retries (refreshTieredBillingGroup)
	// and logs read the exact same expression.
	relayInfo.TieredBillingSnapshot = snap
	relayInfo.PriceData.FreeModel = false
	relayInfo.PriceData.UsePrice = false
	// Keep GroupRatio == snap.GroupRatio (1.0) so refreshTieredBillingGroup is a no-op on retries
	// and tool call surcharges are not scaled by credit factors.
	relayInfo.PriceData.GroupRatioInfo = types.GroupRatioInfo{GroupRatio: 1.0, GroupSpecialRatio: -1}
	return snap.EstimatedQuotaAfterGroup
}
