package model

import (
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

// Pool kinds for credit-site ("积分 + 订阅制") entitlements.
// A site user can hold at most ONE subscription pool and ONE top-up credit pack pool per site_key:
//   - Subscription pool ("subscription"): monthly plan credits, fixed validity per purchase cycle, expires on schedule.
//     Repeat purchase of the same subscription plan renews it: remaining credits carry over and end_time extends.
//   - Top-up credit pool ("topup"): pure credit packs, 1-year rolling validity (extends from max(now, end_time)),
//     unlimited windows. Same pool_kind top-ups merge into one row so credit balances accumulate cleanly.
const (
	CreditPoolKindSubscription = "subscription" // monthly subscription pool (1-month cycle, renews carry over)
	CreditPoolKindYearly       = "yearly"       // annual subscription pool (1-year cycle, 10 months price for 12 months credits)
	CreditPoolKindTopup        = "topup"        // 1-year top-up credit pack pool
)

// NormalizeCreditPoolKind maps valid pool kinds and falls back to topup.
func NormalizeCreditPoolKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case CreditPoolKindSubscription:
		return CreditPoolKindSubscription
	case CreditPoolKindYearly:
		return CreditPoolKindYearly
	default:
		return CreditPoolKindTopup
	}
}

// SitePlanPoolMeta records whether a site product sells monthly subscription credits or 1-year top-up credit packs.
type SitePlanPoolMeta struct {
	PlanId    int    `json:"plan_id" gorm:"primaryKey;autoIncrement:false"`
	SiteKey   string `json:"site_key" gorm:"type:varchar(64);not null;index:idx_sp_pool_site_kind,priority:1"`
	PoolKind  string `json:"pool_kind" gorm:"type:varchar(16);not null;index:idx_sp_pool_site_kind,priority:2"`
	UpdatedAt int64  `json:"updated_at"`
}

func (SitePlanPoolMeta) TableName() string { return "apiduo_site_plan_pool_meta" }

// SiteSubscriptionPoolMeta records which pool_kind a UserSubscription row belongs to.
type SiteSubscriptionPoolMeta struct {
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"primaryKey;autoIncrement:false"`
	SiteKey            string `json:"site_key" gorm:"type:varchar(64);not null;index:idx_ss_pool_site_kind,priority:1"`
	PoolKind           string `json:"pool_kind" gorm:"type:varchar(16);not null;index:idx_ss_pool_site_kind,priority:2"`
	UpdatedAt          int64  `json:"updated_at"`
}

func (SiteSubscriptionPoolMeta) TableName() string { return "apiduo_site_subscription_pool_meta" }

var sitePoolTablesMu sync.Mutex
var sitePoolTablesReadyFor any

func ensureSitePoolTables() error {
	if DB == nil {
		return nil
	}
	sitePoolTablesMu.Lock()
	defer sitePoolTablesMu.Unlock()
	if sitePoolTablesReadyFor == any(DB) {
		return nil
	}
	if err := DB.AutoMigrate(&SitePlanPoolMeta{}, &SiteSubscriptionPoolMeta{}); err != nil {
		return err
	}
	sitePoolTablesReadyFor = any(DB)
	return nil
}

// PoolKindOfPlan resolves the pool kind for a plan from its metadata row (defaults to topup for legacy site plans).
func PoolKindOfPlan(planId int) string {
	if planId <= 0 {
		return CreditPoolKindTopup
	}
	_ = ensureSitePoolTables()
	var m SitePlanPoolMeta
	if err := DB.Where("plan_id = ?", planId).First(&m).Error; err == nil {
		return NormalizeCreditPoolKind(m.PoolKind)
	}
	return CreditPoolKindTopup
}

// PoolKindOfSubscription resolves the pool kind for an existing UserSubscription row.
func PoolKindOfSubscription(userSubscriptionId int) string {
	if userSubscriptionId <= 0 {
		return CreditPoolKindTopup
	}
	_ = ensureSitePoolTables()
	var m SiteSubscriptionPoolMeta
	if err := DB.Where("user_subscription_id = ?", userSubscriptionId).First(&m).Error; err == nil {
		return NormalizeCreditPoolKind(m.PoolKind)
	}
	return CreditPoolKindTopup
}

// PoolKindsForUserSubscriptions batch-loads pool kinds (returns map[subId]poolKind).
func PoolKindsForUserSubscriptions(subs []UserSubscription) map[int]string {
	out := map[int]string{}
	if len(subs) == 0 {
		return out
	}
	_ = ensureSitePoolTables()
	ids := make([]int, 0, len(subs))
	for _, s := range subs {
		ids = append(ids, s.Id)
		out[s.Id] = CreditPoolKindTopup
	}
	var rows []SiteSubscriptionPoolMeta
	if err := DB.Where("user_subscription_id IN ?", ids).Find(&rows).Error; err == nil {
		for _, r := range rows {
			out[r.UserSubscriptionId] = NormalizeCreditPoolKind(r.PoolKind)
		}
	}
	return out
}

// PoolKindsForPlans batch-loads pool kinds for a plan slice.
func PoolKindsForPlans(plans []SubscriptionPlan) map[int]string {
	out := map[int]string{}
	if len(plans) == 0 {
		return out
	}
	_ = ensureSitePoolTables()
	ids := make([]int, 0, len(plans))
	for _, p := range plans {
		ids = append(ids, p.Id)
		out[p.Id] = CreditPoolKindTopup
	}
	var rows []SitePlanPoolMeta
	if err := DB.Where("plan_id IN ?", ids).Find(&rows).Error; err == nil {
		for _, r := range rows {
			out[r.PlanId] = NormalizeCreditPoolKind(r.PoolKind)
		}
	}
	return out
}

// SetSitePlanPoolKindTx upserts pool kind inside a plan-save transaction.
func SetSitePlanPoolKindTx(tx *gorm.DB, planId int, siteKey, poolKind string) error {
	if tx == nil || planId <= 0 {
		return nil
	}
	poolKind = NormalizeCreditPoolKind(poolKind)
	m := SitePlanPoolMeta{PlanId: planId, SiteKey: siteKey, PoolKind: poolKind, UpdatedAt: common.GetTimestamp()}
	return tx.Save(&m).Error
}

// setSubscriptionPoolKindTx records pool kind for a subscription row inside tx.
func setSubscriptionPoolKindTx(tx *gorm.DB, userSubscriptionId int, siteKey, poolKind string) error {
	if tx == nil || userSubscriptionId <= 0 {
		return nil
	}
	poolKind = NormalizeCreditPoolKind(poolKind)
	return tx.Save(&SiteSubscriptionPoolMeta{
		UserSubscriptionId: userSubscriptionId, SiteKey: siteKey, PoolKind: poolKind, UpdatedAt: common.GetTimestamp(),
	}).Error
}

// mergePoolKindForPlan resolves pool_kind from the plan's metadata row using tx.
func poolKindOfPlanTx(tx *gorm.DB, plan *SubscriptionPlan) string {
	if plan == nil || strings.TrimSpace(plan.SiteKey) == "" || plan.EntitlementVersion < 1 || !plan.CodingEnabled {
		return ""
	}
	var m SitePlanPoolMeta
	if err := tx.Where("plan_id = ?", plan.Id).First(&m).Error; err == nil {
		return NormalizeCreditPoolKind(m.PoolKind)
	}
	return CreditPoolKindTopup
}

// MergeSiteEntitlementPoolTx runs inside CreateUserSubscriptionFromPlanTx right after tx.Create(sub).
// Behavior for site credits plans:
//   - Top-up pack pool: merges into the user's existing topup pool for this site (validity extends by pack days
//     from max(now, target.EndTime)); keeps sk-coding keys bound to the pool working.
//   - Monthly subscription pool: merges into the user's existing subscription pool of the same pool_kind
//     (same pool kind, NOT cross-kind). Remaining unused credits from the current month are preserved and
//     added to the new cycle's quota; end_time extends from max(now, target.EndTime) by the new plan's cycle.
//     If no existing subscription pool exists for this site, normalizes the new row as a subscription pool.
func MergeSiteEntitlementPoolTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, sub *UserSubscription) error {
	if tx == nil || sub == nil || sub.Id == 0 {
		return nil
	}
	poolKind := poolKindOfPlanTx(tx, plan)
	if poolKind == "" {
		return nil
	}
	_ = ensureSitePoolTables()

	// Lock user row to serialize pool purchases.
	var userRow User
	if err := lockForUpdate(tx).Select("id").Where("id = ?", userId).First(&userRow).Error; err != nil {
		return err
	}

	// Find candidate pools of the SAME site and SAME pool kind (exclude the just-created row).
	var candidates []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND id <> ? AND status IN ?",
			userId, sub.SiteKey, true, sub.Id, []string{"active", "expired"}).
		Order("end_time desc, id desc").
		Find(&candidates).Error; err != nil {
		return err
	}

	// Filter candidates by pool kind metadata.
	var candidateIDs []int
	idSet := map[int]bool{}
	for _, c := range candidates {
		candidateIDs = append(candidateIDs, c.Id)
		idSet[c.Id] = true
	}
	kindByID := map[int]string{}
	if len(candidateIDs) > 0 {
		var metas []SiteSubscriptionPoolMeta
		if err := tx.Where("user_subscription_id IN ?", candidateIDs).Find(&metas).Error; err == nil {
			for _, m := range metas {
				kindByID[m.UserSubscriptionId] = m.PoolKind
			}
		}
	}
	var matching []UserSubscription
	for _, c := range candidates {
		ck := kindByID[c.Id]
		if ck == "" {
			// Legacy rows without pool metadata default to topup
			ck = CreditPoolKindTopup
		}
		if ck == poolKind {
			matching = append(matching, c)
		}
	}

	now := GetDBTimestamp()
	if len(matching) == 0 {
		// First pool of this kind: stamp pool kind metadata and normalize windows.
		if err := setSubscriptionPoolKindTx(tx, sub.Id, sub.SiteKey, poolKind); err != nil {
			return err
		}
		updates := map[string]any{}
		// All site pool types (monthly subscription, yearly subscription, top-up packs) have no rolling-window caps.
		updates["coding_window_5h_quota"] = CreditPackWindowQuotaSentinel
		updates["coding_window_week_quota"] = CreditPackWindowQuotaSentinel
		updates["coding_window_short_seconds"] = int64(5 * 3600)
		updates["coding_window_long_seconds"] = int64(7 * 86400)
		sub.CodingWindow5hQuota = CreditPackWindowQuotaSentinel
		sub.CodingWindowWeekQuota = CreditPackWindowQuotaSentinel
		sub.CodingWindowShortSeconds = 5 * 3600
		sub.CodingWindowLongSeconds = 7 * 86400
		if sub.QuotaPerCredit <= 0 {
			sub.QuotaPerCredit = siteQuotaPerCreditForPlan(sub.SiteKey)
			updates["quota_per_credit"] = sub.QuotaPerCredit
		}
		if strings.TrimSpace(sub.CodingModelRates) == "" && plan != nil {
			sub.CodingModelRates = snapshotModelRatesForPlanJSON(plan)
			if sub.CodingModelRates != "" {
				updates["coding_model_rates"] = sub.CodingModelRates
			}
		}
		// Never-reset semantics for pool rows (monthly expiry is enforced by end_time, not reset period).
		updates["next_reset_time"] = int64(0)
		updates["last_reset_time"] = int64(0)
		updates["updated_at"] = common.GetTimestamp()
		if len(updates) > 0 {
			if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	}

	// Merge into the matching pool row.
	target := matching[0]
	if sub.AmountTotal > 0 && target.AmountTotal > math.MaxInt64-sub.AmountTotal {
		return errors.New("credit pool quota overflow")
	}
	newTotal := target.AmountTotal + sub.AmountTotal

	baseTime := time.Unix(max(now, target.EndTime), 0)
	planForDuration := &SubscriptionPlan{DurationUnit: SubscriptionDurationDay, DurationValue: 365}
	if poolKind == CreditPoolKindSubscription {
		planForDuration = &SubscriptionPlan{DurationUnit: SubscriptionDurationMonth, DurationValue: 1}
	}
	if plan != nil && plan.DurationUnit != "" && (plan.DurationValue > 0 || plan.DurationUnit == SubscriptionDurationCustom) {
		planForDuration = plan
	}
	newEnd, err := calcPlanEndTime(baseTime, planForDuration)
	if err != nil || newEnd <= max(now, target.EndTime) {
		fallbackDays := 365
		if poolKind == CreditPoolKindSubscription {
			fallbackDays = 30
		}
		newEnd = baseTime.AddDate(0, 0, fallbackDays).Unix()
	}

	q := target.QuotaPerCredit
	if q <= 0 {
		q = siteQuotaPerCreditForPlan(sub.SiteKey)
	}
	updates := map[string]any{
		"status":                   "active",
		"end_time":                 newEnd,
		"amount_total":             newTotal,
		"quota_per_credit":         q,
		"entitlement_version":      max(target.EntitlementVersion, sub.EntitlementVersion),
		"coding_concurrency_limit": max(target.CodingConcurrencyLimit, sub.CodingConcurrencyLimit),
		"coding_token_limit":       max(target.CodingTokenLimit, sub.CodingTokenLimit),
		"next_reset_time":          int64(0),
		"last_reset_time":          int64(0),
		"updated_at":               common.GetTimestamp(),
	}
	// Exempt rolling windows on merged pool too
	updates["coding_window_5h_quota"] = CreditPackWindowQuotaSentinel
	updates["coding_window_week_quota"] = CreditPackWindowQuotaSentinel
	updates["coding_window_short_seconds"] = int64(5 * 3600)
	updates["coding_window_long_seconds"] = int64(7 * 86400)
	// Refresh model catalog/rates snapshot from latest purchased product so pool reflects newest published site models.
	if strings.TrimSpace(sub.CodingModelPrefixes) != "" {
		updates["coding_model_prefixes"] = sub.CodingModelPrefixes
	}
	if strings.TrimSpace(sub.CodingModelRates) != "" {
		updates["coding_model_rates"] = sub.CodingModelRates
	}

	if err := tx.Model(&UserSubscription{}).Where("id = ?", target.Id).Updates(updates).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ?", sub.Id).Delete(&UserSubscription{}).Error; err != nil {
		return err
	}
	var merged UserSubscription
	if err := tx.Where("id = ?", target.Id).First(&merged).Error; err != nil {
		return err
	}
	*sub = merged
	return nil
}

// ResolveSiteCreditPoolForToken picks the best pool to charge for a user on a site given estimated cost.
// Selection rule (FEFO — First-Expired, First-Out):
//  1. Active pools of this user on this site whose models allow `modelName`, with remaining quota >= estimated cost.
//     Ordered by earliest end_time first (so monthly subscription credits are spent before 1-year topup credits).
//  2. Fallback: any active pool on this site with remaining quota > 0 (still FEFO).
//  3. If none has positive remaining quota, returns the non-expired pool with earliest end_time (to raise exhaustion).
//
// If selected pool differs from token's current bound pool, rebinds `token.UserSubscriptionId` to it (without touching
// Gate state of the previous pool — outstanding reservations on the previous pool still settle by request_id).
func ResolveSiteCreditPoolForToken(token *CodingPlanToken, bound *UserSubscription, modelName string, estQuota int) *UserSubscription {
	if token == nil || token.UserId <= 0 || bound == nil || strings.TrimSpace(bound.SiteKey) == "" || bound.EntitlementVersion < 1 {
		return bound
	}
	now := GetDBTimestamp()
	var pools []UserSubscription
	if err := DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ?",
		token.UserId, bound.SiteKey, true, "active", now).
		Order("end_time asc, id asc").Find(&pools).Error; err != nil || len(pools) == 0 {
		return bound
	}
	// Non-team only (seat-bound tokens stay on their own pool).
	if bound.CodingTeamSeats > 0 || token.SeatId > 0 {
		return bound
	}

	type scoredPool struct {
		sub       UserSubscription
		remaining int64
		modelOK   bool
		fits      bool
	}
	list := make([]scoredPool, 0, len(pools))
	for _, p := range pools {
		rem := p.AmountTotal - p.AmountUsed
		modelOK := sitePoolAllowsModel(&p, modelName)
		fits := rem > 0 && (int64(estQuota) <= 0 || rem >= int64(estQuota))
		list = append(list, scoredPool{sub: p, remaining: rem, modelOK: modelOK, fits: fits})
	}
	// Already sorted by end_time asc from SQL; choose best fit tier.
	pick := func(wantModelOK, wantFits bool) *UserSubscription {
		for i := range list {
			if list[i].modelOK == wantModelOK && list[i].fits == wantFits {
				return &list[i].sub
			}
		}
		return nil
	}
	chosen := pick(true, true)
	if chosen == nil {
		chosen = pick(false, true)
	}
	if chosen == nil {
		// Exhausted everywhere (or model not covered): if model is allowed by at least one pool, pick earliest-expiring
		// pool that allows it so error message comes from that pool's Gate check.
		for i := range list {
			if list[i].modelOK {
				chosen = &list[i].sub
				break
			}
		}
	}
	if chosen == nil {
		chosen = &list[0].sub
	}

	merged := *chosen
	mergeSitePoolModelLists(&merged, pools)
	return &merged
}

func sitePoolAllowsModel(sub *UserSubscription, modelName string) bool {
	if sub == nil {
		return false
	}
	prefixes := EffectiveSubscriptionModelPrefixesForSub(sub)
	if len(prefixes) == 0 {
		return false
	}
	return codingplan.MatchModel(prefixes, modelName)
}

// mergeSitePoolModelLists unions model prefixes and credit rates across the user's pools on the same site,
// so the context subscription object passed to model whitelist + site pricing sees every model the user has bought.
func mergeSitePoolModelLists(target *UserSubscription, pools []UserSubscription) {
	if target == nil {
		return
	}
	prefixSet := map[string]bool{}
	ratesByTarget := map[string]SubscriptionModelRate{}
	order := []string{}
	for _, p := range pools {
		for _, pre := range EffectiveSubscriptionModelPrefixesForSub(&p) {
			if !prefixSet[pre] {
				prefixSet[pre] = true
				order = append(order, pre)
			}
		}
		for tid, r := range p.SubscriptionRates() {
			ratesByTarget[tid] = r
		}
	}
	target.CodingModelPrefixes = EncodeCodingStringList(codingplan.NormalizePrefixes(order))
	if len(ratesByTarget) > 0 {
		list := make([]SubscriptionModelRate, 0, len(ratesByTarget))
		keys := make([]string, 0, len(ratesByTarget))
		for k := range ratesByTarget {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			list = append(list, ratesByTarget[k])
		}
		if raw, err := common.Marshal(list); err == nil {
			target.CodingModelRates = string(raw)
		}
	}
}

// PoolBalanceSummary is a public-facing summary of one pool (for site context / UI aggregation).
type PoolBalanceSummary struct {
	SubscriptionId int    `json:"subscription_id"`
	PoolKind       string `json:"pool_kind"`
	AmountTotal    int64  `json:"amount_total"`
	AmountUsed     int64  `json:"amount_used"`
	Remaining      int64  `json:"remaining"`
	StartTime      int64  `json:"start_time"`
	EndTime        int64  `json:"end_time"`
	QuotaPerCredit int64  `json:"quota_per_credit"`
}

// UserSitePoolSummaries returns active pool summaries for a user on a site, ordered subscription-first.
func UserSitePoolSummaries(userId int, siteKey string) []PoolBalanceSummary {
	out := []PoolBalanceSummary{}
	if userId <= 0 || strings.TrimSpace(siteKey) == "" {
		return out
	}
	now := common.GetTimestamp()
	var pools []UserSubscription
	if err := DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ?",
		userId, siteKey, true, "active", now).Find(&pools).Error; err != nil {
		return out
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	for _, p := range pools {
		kind := kinds[p.Id]
		if kind == "" {
			kind = CreditPoolKindTopup
		}
		out = append(out, PoolBalanceSummary{
			SubscriptionId: p.Id,
			PoolKind:       kind,
			AmountTotal:    p.AmountTotal,
			AmountUsed:     p.AmountUsed,
			Remaining:      max(p.AmountTotal-p.AmountUsed, 0),
			StartTime:      p.StartTime,
			EndTime:        p.EndTime,
			QuotaPerCredit: p.QuotaPerCredit,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PoolKind != out[j].PoolKind {
			return out[i].PoolKind == CreditPoolKindSubscription
		}
		return out[i].EndTime < out[j].EndTime
	})
	return out
}

func poolKindsOfPlansTx(tx *gorm.DB, planIds []int) map[int]string {
	out := map[int]string{}
	if len(planIds) == 0 {
		return out
	}
	for _, id := range planIds {
		out[id] = CreditPoolKindTopup
	}
	var rows []SitePlanPoolMeta
	if err := tx.Where("plan_id IN ?", planIds).Find(&rows).Error; err == nil {
		for _, r := range rows {
			out[r.PlanId] = NormalizeCreditPoolKind(r.PoolKind)
		}
	}
	return out
}

func ensureSitePoolTablesTx(tx *gorm.DB) {
	if tx == nil || !tx.Migrator().HasTable("apiduo_site_plan_pool_meta") {
		_ = ensureSitePoolTables()
	}
}

// ResolveSitePlanPoolKind normalizes pool_kind input with duration fallback so all validation/upsert paths agree.
func ResolveSitePlanPoolKind(poolKindInput, durationUnit string) string {
	switch strings.TrimSpace(poolKindInput) {
	case CreditPoolKindSubscription:
		return CreditPoolKindSubscription
	case CreditPoolKindYearly:
		return CreditPoolKindYearly
	case CreditPoolKindTopup:
		return CreditPoolKindTopup
	}
	switch durationUnit {
	case SubscriptionDurationMonth:
		return CreditPoolKindSubscription
	case SubscriptionDurationYear:
		return CreditPoolKindYearly
	default:
		return CreditPoolKindTopup
	}
}
