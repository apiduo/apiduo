package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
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
	if relayInfo.TieredBillingSnapshot != nil && relayInfo.TieredBillingSnapshot.EstimatedBillingUnit == billingexpr.BillingUnitRequest {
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
	resolveTargetForPool := func(pool *model.UserSubscription) string {
		if pool == nil {
			return ""
		}
		rates := pool.SubscriptionRates()
		names := []string{relayInfo.GetBillingModelName(), relayInfo.OriginModelName}
		for _, name := range names {
			if name == "" {
				continue
			}
			// Exact TargetID match has highest precedence (same as BuildSiteCreditBillingSnapshot map lookup).
			if r, ok := rates[name]; ok && r.TargetID != "" {
				return r.TargetID
			}
		}
		for _, name := range names {
			if name == "" {
				continue
			}
			for _, r := range rates {
				if r.TargetID != "" && codingplan.MatchModel([]string{r.TargetID}, name) {
					return r.TargetID
				}
				for _, alias := range r.AliasIDs {
					if alias != "" && (alias == name || codingplan.MatchModel([]string{alias}, name)) {
						return r.TargetID
					}
				}
			}
		}
		return ""
	}

	snapForTarget := func(pool *model.UserSubscription, target string) *billingexpr.BillingSnapshot {
		if pool == nil || target == "" || strings.TrimSpace(pool.CodingModelRates) == "" || len(pool.SubscriptionRates()) == 0 {
			return nil
		}
		snap, bErr := model.BuildSiteCreditBillingSnapshot(pool, target, relayInfo.GetEstimatePromptTokens(), mult)
		if bErr != nil || snap == nil || snap.EstimatedBillingUnit != billingexpr.BillingUnitToken {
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
		// Per-call / per-image / async / fixed-price requests keep catalog pricing; pick the pool that can cover preConsumedQuota.
		chosen := sub
		if !isSeatBound && relayInfo.Billing == nil {
			pools, qErr := loadActivePersonalPoolsForRequest(sub)
			if qErr != nil {
				return -1
			}
			if len(pools) > 0 {
				// Per-call / image / async models are billed by catalog price, not restricted by text model prefixes
				// (existing contract: image requests preferentially draw from the monthly subscription pool first).
				allowModel := func(pool *model.UserSubscription) bool { return true }
				if p := selectPoolByBalance(pools, preConsumedQuota, allowModel); p != nil {
					chosen = p
				} else if p2 := selectPoolByBalance(pools, 0, allowModel); p2 != nil {
					chosen = p2
				} else {
					// Only pick a fallback pool that actually allows the model (Gate then reports quota exhausted on it).
					ordered := orderPoolsByPriorityForPricing(pools)
					pickedFallback := false
					for i := range ordered {
						if allowModel(&ordered[i]) {
							chosen = &ordered[i]
							pickedFallback = true
							break
						}
					}
					if !pickedFallback {
						chosen = sub
					}
				}
			}
		}
		if chosen == nil {
			// Keep the original subscription row pointer (never a nil context value).
			chosen = sub
		}
		applyChosenPoolContext(c, relayInfo, chosen, nil)
		return preConsumedQuota
	}

	// Token-metered: if an existing BillingSession is already bound (channel retry) or seat-bound, price with bound pool only.
	if relayInfo.Billing != nil || isSeatBound {
		var realRow model.UserSubscription
		if err := model.DB.Where("id = ?", sub.Id).First(&realRow).Error; err != nil {
			return -1
		}
		target := resolveTargetForPool(&realRow)
		snap := snapForTarget(&realRow, target)
		if snap == nil {
			return -1
		}
		applyChosenPoolContext(c, relayInfo, &realRow, snap)
		relayInfo.OriginModelName = target
		relayInfo.BillingModelName = target
		return snap.EstimatedQuotaAfterGroup
	}

	pools, qErr := loadActivePersonalPoolsForRequest(sub)
	if qErr != nil {
		// Never fall back to a potentially blended context pool when DB lookup failed.
		return -1
	}
	ordered := orderPoolsByPriorityForPricing(pools)

	type candidate struct {
		pool   *model.UserSubscription
		target string
		snap   *billingexpr.BillingSnapshot
	}
	var viable []candidate
	for i := range ordered {
		p := &ordered[i]
		target := resolveTargetForPool(p)
		snap := snapForTarget(p, target)
		if snap == nil {
			continue
		}
		// Check pool allowlist on resolved target as well as original name.
		allows := model.SitePoolAllowsModelPublic(p, relayInfo.OriginModelName) || model.SitePoolAllowsModelPublic(p, target)
		if !allows {
			continue
		}
		viable = append(viable, candidate{pool: p, target: target, snap: snap})
	}

	var chosen *model.UserSubscription
	var chosenSnap *billingexpr.BillingSnapshot
	var chosenTarget string
	// Pass 1: highest-priority pool with positive balance that covers its OWN estimated cost.
	for _, cand := range viable {
		rem := cand.pool.AmountTotal - cand.pool.AmountUsed
		if rem > 0 && rem >= int64(cand.snap.EstimatedQuotaAfterGroup) {
			chosen, chosenSnap, chosenTarget = cand.pool, cand.snap, cand.target
			break
		}
	}
	// Pass 2: partial balance consumption from highest-priority viable pool (same as previous semantics).
	if chosen == nil {
		for _, cand := range viable {
			if cand.pool.AmountTotal-cand.pool.AmountUsed > 0 {
				chosen, chosenSnap, chosenTarget = cand.pool, cand.snap, cand.target
				break
			}
		}
	}
	if chosen == nil {
		// Distinguish "model price missing" from "all pools exhausted":
		// If this model's token rate exists on at least one active pool, keep a real pool row so Gate returns
		// its native monthly/window quota-exhausted error code rather than ModelPriceError.
		for i := range ordered {
			p := &ordered[i]
			target := resolveTargetForPool(p)
			if snap := snapForTarget(p, target); snap != nil {
				chosen, chosenTarget, chosenSnap = p, target, snap
				break
			}
		}
		if chosen == nil {
			// No pool has a frozen rate for this model: fail closed with ModelPriceError (-1 -> 400).
			return -1
		}
	}

	applyChosenPoolContext(c, relayInfo, chosen, chosenSnap)
	// Pin billing model identity to the exact resolved target so upstream & billing expression match 1:1.
	if chosenTarget != "" {
		relayInfo.OriginModelName = chosenTarget
		relayInfo.BillingModelName = chosenTarget
	}
	if chosenSnap != nil {
		return chosenSnap.EstimatedQuotaAfterGroup
	}
	return preConsumedQuota
}

func loadActivePersonalPoolsForRequest(sub *model.UserSubscription) ([]model.UserSubscription, error) {
	if sub == nil {
		return nil, errors.New("missing context subscription for pool lookup")
	}
	if len(sub.CachedSitePools) > 0 {
		now := time.Now().Unix()
		out := make([]model.UserSubscription, 0, len(sub.CachedSitePools))
		for _, p := range sub.CachedSitePools {
			if p.SiteKey == sub.SiteKey && p.Status == "active" && p.EndTime > now && p.CodingTeamSeats == 0 {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return loadActivePersonalPools(sub)
}

func loadActivePersonalPools(sub *model.UserSubscription) ([]model.UserSubscription, error) {
	if sub == nil || model.DB == nil || sub.UserId <= 0 || strings.TrimSpace(sub.SiteKey) == "" {
		return nil, errors.New("invalid site pool query parameters")
	}
	userId, siteKey := sub.UserId, sub.SiteKey
	now := time.Now().Unix()
	var pools []model.UserSubscription
	if err := model.DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0",
		userId, siteKey, true, "active", now).
		Order("end_time asc, id asc").Find(&pools).Error; err != nil {
		return nil, err
	}
	return pools, nil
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
