package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"sort"
	"strings"
	"time"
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

	isTokenMetered := true
	if relayInfo.TaskRelayInfo != nil || relayInfo.PriceData.UsePrice {
		isTokenMetered = false
	}
	if relayInfo.Request != nil {
		if _, isImg := relayInfo.Request.(*dto.ImageRequest); isImg {
			isTokenMetered = false
		}
	}

	mult, err := operation_setting.InputPreConsumeMultiplier()
	if err != nil || mult <= 0 {
		mult = 1.0
	}

	// Snapshot builder on a specific pool for the current model (using that pool's OWN frozen rates).
	snapForPool := func(pool *model.UserSubscription) *billingexpr.BillingSnapshot {
		if pool == nil || strings.TrimSpace(pool.CodingModelRates) == "" || len(pool.SubscriptionRates()) == 0 {
			return nil
		}
		modelName := relayInfo.GetBillingModelName()
		snap, bErr := model.BuildSiteCreditBillingSnapshot(pool, modelName, relayInfo.GetEstimatePromptTokens(), mult)
		if (bErr != nil || snap == nil) && relayInfo.OriginModelName != "" && relayInfo.OriginModelName != modelName {
			snap, bErr = model.BuildSiteCreditBillingSnapshot(pool, relayInfo.OriginModelName, relayInfo.GetEstimatePromptTokens(), mult)
		}
		if bErr != nil || snap == nil || snap.EstimatedBillingUnit == billingexpr.BillingUnitRequest {
			return nil
		}
		return snap
	}

	// Seat-bound or team subscriptions never hop pools: keep bound pool, but still validate its own rates.
	isSeatBound := sub.CodingTeamSeats > 0 || c.GetInt(model.CodingPlanSeatContextKey) > 0
	var tok model.CodingPlanToken
	if !isSeatBound && tokenId > 0 {
		tok.Id = tokenId
		err := model.DB.Select("id", "seat_id").Where("id = ? AND user_id = ?", tokenId, relayInfo.UserId).First(&tok).Error
		if err == nil && tok.SeatId > 0 {
			isSeatBound = true
		}
	}

	if !isTokenMetered {
		// Per-call / per-image / async requests keep catalog pricing; only choose which pool pays.
		chosen := sub
		if !isSeatBound && relayInfo.Billing == nil {
			pools, ok := loadActivePersonalPools(relayInfo.UserId, sub.SiteKey)
			if ok && len(pools) > 0 {
				chosen = selectPoolByBalance(pools, 0, nil)
			}
		}
		applyChosenPoolContext(c, relayInfo, chosen, nil)
		return preConsumedQuota
	}

	// Token-metered: if an existing BillingSession is already bound (channel retry), price with bound pool only.
	if relayInfo.Billing != nil || isSeatBound {
		chosen := sub
		// Never trust a blended context object for pricing: load the real pool row by Id.
		var realRow model.UserSubscription
		err := model.DB.Where("id = ?", chosen.Id).First(&realRow).Error
		if err != nil {
			return -1
		}
		chosen = &realRow
		snap := snapForPool(chosen)
		if snap == nil {
			return -1
		}
		applyChosenPoolContext(c, relayInfo, chosen, snap)
		return snap.EstimatedQuotaAfterGroup
	}

	pools, ok := loadActivePersonalPools(relayInfo.UserId, sub.SiteKey)
	if !ok {
		// Never fall back to a potentially blended context pool when DB lookup failed.
		return -1
	}
	ordered := orderPoolsByPriorityForPricing(pools)

	type candidate struct {
		pool *model.UserSubscription
		snap *billingexpr.BillingSnapshot
	}
	var withCredit []candidate
	for i := range ordered {
		p := &ordered[i]
		rem := p.AmountTotal - p.AmountUsed
		if rem <= 0 {
			continue
		}
		snap := snapForPool(p)
		if snap == nil {
			continue
		}
		withCredit = append(withCredit, candidate{pool: p, snap: snap})
	}

	var chosen *model.UserSubscription
	var chosenSnap *billingexpr.BillingSnapshot
	// Pass 1: highest-priority pool that can cover its own estimated cost AND allows the model.
	for _, cand := range withCredit {
		rem := cand.pool.AmountTotal - cand.pool.AmountUsed
		if rem >= int64(cand.snap.EstimatedQuotaAfterGroup) && model.SitePoolAllowsModelPublic(cand.pool, relayInfo.OriginModelName) {
			chosen, chosenSnap = cand.pool, cand.snap
			break
		}
	}
	// Pass 2: if none fully covers, pick the highest-priority pool with positive balance that has a valid rate
	// for this model (partial consumption from higher-priority pool first, consistent with prior rule).
	if chosen == nil {
		for _, cand := range withCredit {
			if model.SitePoolAllowsModelPublic(cand.pool, relayInfo.OriginModelName) {
				chosen, chosenSnap = cand.pool, cand.snap
				break
			}
		}
	}
	if chosen == nil {
		// No pool has a valid rate for this model: fail closed (400 ModelPriceError via preConsumedQuota < 0).
		return -1
	}
	applyChosenPoolContext(c, relayInfo, chosen, chosenSnap)
	return chosenSnap.EstimatedQuotaAfterGroup
}

func loadActivePersonalPools(userId int, siteKey string) ([]model.UserSubscription, bool) {
	if model.DB == nil || userId <= 0 || strings.TrimSpace(siteKey) == "" {
		return nil, false
	}
	now := time.Now().Unix()
	var pools []model.UserSubscription
	if err := model.DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0",
		userId, siteKey, true, "active", now).
		Order("end_time asc, id asc").Find(&pools).Error; err != nil {
		return nil, false
	}
	return pools, true
}

func poolPriorityRank(kind string) int {
	switch kind {
	case model.CreditPoolKindSubscription:
		return 0
	case model.CreditPoolKindYearly:
		return 1
	case model.CreditPoolKindTopup:
		return 2
	default:
		return 3
	}
}

func orderPoolsByPriorityForPricing(pools []model.UserSubscription) []model.UserSubscription {
	sorted := append([]model.UserSubscription(nil), pools...)
	kinds := model.PoolKindsForUserSubscriptions(sorted)
	sort.SliceStable(sorted, func(i, j int) bool {
		ri, rj := poolPriorityRank(kinds[sorted[i].Id]), poolPriorityRank(kinds[sorted[j].Id])
		if ri != rj {
			return ri < rj
		}
		if sorted[i].EndTime != sorted[j].EndTime {
			return sorted[i].EndTime < sorted[j].EndTime
		}
		return sorted[i].Id < sorted[j].Id
	})
	return sorted
}

func selectPoolByBalance(pools []model.UserSubscription, estQuota int, allowFn func(*model.UserSubscription) bool) *model.UserSubscription {
	ordered := orderPoolsByPriorityForPricing(pools)
	for i := range ordered {
		p := &ordered[i]
		rem := p.AmountTotal - p.AmountUsed
		if rem <= 0 {
			continue
		}
		if allowFn != nil && !allowFn(p) {
			continue
		}
		if estQuota > 0 && rem < int64(estQuota) {
			continue
		}
		return p
	}
	return nil
}

func applyChosenPoolContext(c *gin.Context, relayInfo *relaycommon.RelayInfo, chosen *model.UserSubscription, snap *billingexpr.BillingSnapshot) {
	c.Set(model.CodingPlanSubscriptionContextKey, chosen)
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
	if snap != nil {
		relayInfo.TieredBillingSnapshot = snap
		relayInfo.PriceData.FreeModel = false
		relayInfo.PriceData.UsePrice = false
		relayInfo.PriceData.GroupRatioInfo = types.GroupRatioInfo{GroupRatio: 1.0, GroupSpecialRatio: -1}
	}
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
