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
