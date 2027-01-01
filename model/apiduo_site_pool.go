package model

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Pool kinds for credit-site ("积分 + 订阅制") entitlements.
// A site user holds THREE independent pool types per site_key, each at most ONE row:
//   - "subscription" (monthly pool): 1-month cycle, renews merge into this pool and carry over unused credits.
//   - "yearly" (annual pool): 1-year cycle (10 months price for 12 months credits), renews merge & carry over.
//   - "topup" (top-up credit pack pool): 1-year rolling validity, recharge merges into this pool.
//
// The three pools coexist and are deducted by pool-type priority (subscription -> yearly -> topup),
// NOT purely by end_time, so topping up never preempts an active subscription pool and renewing a
// subscription never causes its later end_time to push it behind top-up credits.
const (
	CreditPoolKindSubscription = "subscription" // monthly subscription pool (1-month cycle, renews carry over)
	CreditPoolKindYearly       = "yearly"       // annual subscription pool (1-year cycle, 10 months price for 12 months credits)
	CreditPoolKindTopup        = "topup"        // 1-year top-up credit pack pool (independent type, coexists with subscription)
)

// IsValidCreditPoolKind reports whether kind is one of the three explicit pool kinds.
func IsValidCreditPoolKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case CreditPoolKindSubscription, CreditPoolKindYearly, CreditPoolKindTopup:
		return true
	default:
		return false
	}
}

// NormalizeCreditPoolKind returns kind when valid, otherwise CreditPoolKindTopup (lenient read fallback).
// Callers validating user/API input MUST use ValidateCreditPoolKind instead so typos are rejected explicitly.
func NormalizeCreditPoolKind(kind string) string {
	kind = strings.TrimSpace(kind)
	if IsValidCreditPoolKind(kind) {
		return kind
	}
	return CreditPoolKindTopup
}

// ValidateCreditPoolKind rejects non-empty invalid pool_kind values with a stable error.
// Empty input is allowed and resolved by ResolveSitePlanPoolKind.
func ValidateCreditPoolKind(kind string) error {
	kind = strings.TrimSpace(kind)
	if kind == "" || IsValidCreditPoolKind(kind) {
		return nil
	}
	return fmt.Errorf("invalid pool_kind %q: must be subscription, yearly or topup", kind)
}

// CreditPoolKindPriority orders pool kinds for charging: lower number is deducted first.
// subscription (monthly) -> yearly (annual) -> topup (credit pack pool).
func CreditPoolKindPriority(kind string) int {
	switch kind {
	case CreditPoolKindSubscription:
		return 0
	case CreditPoolKindYearly:
		return 1
	default:
		return 2
	}
}

// sitePoolDeductionOrderLess compares two active pools for charging priority:
// first by pool-kind priority (subscription -> yearly -> topup), then by earliest end_time (FEFO within kind).
func sitePoolDeductionOrderLess(ka string, ea int64, kb string, eb int64) bool {
	pa, pb := CreditPoolKindPriority(ka), CreditPoolKindPriority(kb)
	if pa != pb {
		return pa < pb
	}
	return ea < eb
}

// poolKindFromDuration infers pool kind from a plan's duration unit when metadata is missing.
func poolKindFromDuration(durationUnit string) string {
	switch strings.TrimSpace(durationUnit) {
	case SubscriptionDurationMonth:
		return CreditPoolKindSubscription
	case SubscriptionDurationYear:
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
	UserSubscriptionId  int    `json:"user_subscription_id" gorm:"primaryKey;autoIncrement:false"`
	SiteKey             string `json:"site_key" gorm:"type:varchar(64);not null;index:idx_ss_pool_site_kind,priority:1"`
	PoolKind            string `json:"pool_kind" gorm:"type:varchar(16);not null;index:idx_ss_pool_site_kind,priority:2"`
	ExpiryRemindStage   int    `json:"expiry_remind_stage" gorm:"not null;default:0"`      // bitmask: 1=7-day sent, 2=1-day sent
	ExpiryRemindEndTime int64  `json:"expiry_remind_end_time" gorm:"not null;default:0"`   // end_time when reminder was sent
	LowBalanceReminded  bool   `json:"low_balance_reminded" gorm:"not null;default:false"` // latch until balance recovers above threshold
	UpdatedAt           int64  `json:"updated_at"`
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
	if err := DB.AutoMigrate(&SitePlanPoolMeta{}, &SiteSubscriptionPoolMeta{}, &SitePoolGrant{}); err != nil {
		return err
	}
	_ = ensurePoolMetaRemindColumns()
	if err := ensureSitePoolMainSchema(); err != nil {
		return err
	}
	sitePoolTablesReadyFor = any(DB)
	return nil
}

// PoolKindOfPlan resolves the pool kind for a plan from its metadata row.
// Rows without metadata fall back to the plan's duration_unit so legacy monthly plans never become topup.
func PoolKindOfPlan(planId int) string {
	if planId <= 0 {
		return CreditPoolKindTopup
	}
	_ = ensureSitePoolTables()
	var p SubscriptionPlan
	if err := DB.Select("id", "duration_unit", "pool_kind", "site_key").Where("id = ?", planId).First(&p).Error; err == nil {
		if strings.TrimSpace(p.SiteKey) != "" {
			if k := strings.TrimSpace(p.PoolKind); IsValidCreditPoolKind(k) {
				return k
			}
			var m SitePlanPoolMeta
			if err := DB.Where("plan_id = ?", planId).First(&m).Error; err == nil && IsValidCreditPoolKind(m.PoolKind) {
				return NormalizeCreditPoolKind(m.PoolKind)
			}
		}
		return poolKindFromDuration(p.DurationUnit)
	}
	return CreditPoolKindTopup
}

// PoolKindOfSubscription resolves the pool kind for an existing UserSubscription row.
// Rows missing metadata fall back to their plan's pool kind (read-only, never writes on read paths).
func PoolKindOfSubscription(userSubscriptionId int) string {
	if userSubscriptionId <= 0 {
		return CreditPoolKindTopup
	}
	_ = ensureSitePoolTables()
	var sub UserSubscription
	if err := DB.Select("id", "plan_id", "site_key", "pool_kind").Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return CreditPoolKindTopup
	}
	if strings.TrimSpace(sub.SiteKey) == "" {
		return CreditPoolKindTopup
	}
	if k := strings.TrimSpace(sub.PoolKind); IsValidCreditPoolKind(k) {
		return k
	}
	var m SiteSubscriptionPoolMeta
	if err := DB.Where("user_subscription_id = ?", userSubscriptionId).First(&m).Error; err == nil {
		return NormalizeCreditPoolKind(m.PoolKind)
	}
	kindMap := PoolKindsForUserSubscriptions([]UserSubscription{sub})
	return NormalizeCreditPoolKind(kindMap[userSubscriptionId])
}

// PoolKindsForUserSubscriptions batch-loads pool kinds (returns map[subId]poolKind).
// Rows missing a metadata row resolve in batch from their plan's pool_kind (or duration_unit).
func PoolKindsForUserSubscriptions(subs []UserSubscription) map[int]string {
	out := map[int]string{}
	if len(subs) == 0 {
		return out
	}
	_ = ensureSitePoolTables()
	ids := make([]int, 0, len(subs))
	for _, s := range subs {
		ids = append(ids, s.Id)
	}
	known := map[int]string{}
	needMetaIds := make([]int, 0)
	for _, s := range subs {
		if strings.TrimSpace(s.SiteKey) == "" {
			continue
		}
		if k := strings.TrimSpace(s.PoolKind); IsValidCreditPoolKind(k) {
			known[s.Id] = k
		} else {
			needMetaIds = append(needMetaIds, s.Id)
		}
	}
	if len(needMetaIds) > 0 {
		var rows []SiteSubscriptionPoolMeta
		if err := DB.Where("user_subscription_id IN ?", needMetaIds).Find(&rows).Error; err == nil {
			for _, r := range rows {
				known[r.UserSubscriptionId] = NormalizeCreditPoolKind(r.PoolKind)
			}
		}
	}
	// Batch-fetch plans for any missing metadata rows so backfill costs O(1) queries, not N.
	planIds := []int{}
	for _, s := range subs {
		if strings.TrimSpace(s.SiteKey) == "" {
			// Non-site (main platform) subscriptions do not participate in site pool typing.
			out[s.Id] = ""
			continue
		}
		if k, ok := known[s.Id]; ok {
			out[s.Id] = k
			continue
		}
		if s.PlanId > 0 {
			planIds = append(planIds, s.PlanId)
		}
	}
	planIds = compactUniqueInts(planIds)
	planKinds := map[int]string{}
	if len(planIds) > 0 {
		var plans []SubscriptionPlan
		if err := DB.Select("id", "duration_unit", "pool_kind").Where("id IN ?", planIds).Find(&plans).Error; err == nil {
			for _, p := range plans {
				if IsValidCreditPoolKind(p.PoolKind) {
					planKinds[p.Id] = p.PoolKind
				} else {
					planKinds[p.Id] = poolKindFromDuration(p.DurationUnit)
				}
			}
		}
		// Explicit plan meta still wins over duration fallback when main pool_kind was empty.
		var pmetas []SitePlanPoolMeta
		if err := DB.Where("plan_id IN ?", planIds).Find(&pmetas).Error; err == nil {
			for _, pm := range pmetas {
				planKinds[pm.PlanId] = NormalizeCreditPoolKind(pm.PoolKind)
			}
		}
	}
	for _, s := range subs {
		if _, exists := out[s.Id]; exists {
			continue
		}
		kind := planKinds[s.PlanId]
		if kind == "" {
			kind = CreditPoolKindTopup
		}
		out[s.Id] = kind
	}
	return out
}

func compactUniqueInts(in []int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, v := range in {
		if v > 0 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// PoolKindsForSubscriptions resolves pool kinds for subscriptions using their IDs (batch, N+1 safe).
func PoolKindsForSubscriptionIDs(userId int, subIds []int) map[int]string {
	if len(subIds) == 0 || userId <= 0 {
		return map[int]string{}
	}
	var subs []UserSubscription
	if err := DB.Select("id", "plan_id", "site_key").Where("user_id = ? AND id IN ?", userId, subIds).Find(&subs).Error; err != nil {
		return map[int]string{}
	}
	return PoolKindsForUserSubscriptions(subs)
}

// PoolKindsForPlans batch-loads pool kinds for a plan slice.
func PoolKindsForPlans(plans []SubscriptionPlan) map[int]string {
	out := map[int]string{}
	if len(plans) == 0 {
		return out
	}
	_ = ensureSitePoolTables()
	ids := make([]int, 0, len(plans))
	known := map[int]bool{}
	siteSet := map[int]bool{}
	for _, p := range plans {
		if strings.TrimSpace(p.SiteKey) == "" {
			// Main platform plans (site_key='') have no pool_kind.
			out[p.Id] = ""
			continue
		}
		if IsValidCreditPoolKind(p.PoolKind) {
			out[p.Id] = p.PoolKind
			known[p.Id] = true
			continue
		}
		ids = append(ids, p.Id)
		siteSet[p.Id] = true
	}
	if len(ids) > 0 {
		var rows []SitePlanPoolMeta
		if err := DB.Where("plan_id IN ?", ids).Find(&rows).Error; err == nil {
			for _, r := range rows {
				out[r.PlanId] = NormalizeCreditPoolKind(r.PoolKind)
				known[r.PlanId] = true
			}
		}
	}
	for _, p := range plans {
		if siteSet[p.Id] && !known[p.Id] {
			out[p.Id] = poolKindFromDuration(p.DurationUnit)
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
	now := common.GetTimestamp()
	m := SitePlanPoolMeta{PlanId: planId, SiteKey: siteKey, PoolKind: poolKind, UpdatedAt: now}
	if err := tx.Save(&m).Error; err != nil {
		return err
	}
	if tx.Migrator().HasColumn(&SubscriptionPlan{}, "pool_kind") {
		if err := tx.Model(&SubscriptionPlan{}).Where("id = ?", planId).Updates(map[string]any{
			"pool_kind": poolKind, "window_mode": WindowModeExempt, "updated_at": now,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// setSubscriptionPoolKindTx records pool kind for a subscription row inside tx.
func setSubscriptionPoolKindTx(tx *gorm.DB, userSubscriptionId int, siteKey, poolKind string) error {
	if tx == nil || userSubscriptionId <= 0 {
		return nil
	}
	poolKind = NormalizeCreditPoolKind(poolKind)
	now := common.GetTimestamp()
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_subscription_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"site_key", "pool_kind", "updated_at"}),
	}).Create(&SiteSubscriptionPoolMeta{
		UserSubscriptionId: userSubscriptionId, SiteKey: siteKey, PoolKind: poolKind, UpdatedAt: now,
	}).Error; err != nil {
		return err
	}
	if tx.Migrator().HasColumn(&UserSubscription{}, "pool_kind") {
		if err := tx.Model(&UserSubscription{}).Where("id = ?", userSubscriptionId).Updates(map[string]any{
			"pool_kind": poolKind, "window_mode": WindowModeExempt, "updated_at": now,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// poolKindOfPlanTx resolves pool_kind from the plan's metadata row using tx, falling back to duration_unit.
func poolKindOfPlanTx(tx *gorm.DB, plan *SubscriptionPlan) string {
	if plan == nil || strings.TrimSpace(plan.SiteKey) == "" || plan.EntitlementVersion < 1 || !plan.CodingEnabled {
		return ""
	}
	if IsValidCreditPoolKind(plan.PoolKind) {
		return plan.PoolKind
	}
	if tx.Migrator().HasTable("apiduo_site_plan_pool_meta") {
		var m SitePlanPoolMeta
		if err := tx.Where("plan_id = ?", plan.Id).First(&m).Error; err == nil {
			return NormalizeCreditPoolKind(m.PoolKind)
		}
	}
	return poolKindFromDuration(plan.DurationUnit)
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

	// Filter candidates by pool kind metadata; rows missing metadata fall back to their plan's kind (never blindly topup).
	var candidateIDs []int
	for _, c := range candidates {
		candidateIDs = append(candidateIDs, c.Id)
	}
	kindByID := map[int]string{}
	missingKindIDs := make([]int, 0)
	for _, c := range candidates {
		if IsValidCreditPoolKind(c.PoolKind) {
			kindByID[c.Id] = c.PoolKind
		} else {
			missingKindIDs = append(missingKindIDs, c.Id)
		}
	}
	if len(missingKindIDs) > 0 && tx.Migrator().HasTable("apiduo_site_subscription_pool_meta") {
		var metas []SiteSubscriptionPoolMeta
		if err := tx.Where("user_subscription_id IN ?", missingKindIDs).Find(&metas).Error; err == nil {
			for _, m := range metas {
				kindByID[m.UserSubscriptionId] = NormalizeCreditPoolKind(m.PoolKind)
			}
		}
	}
	planIDsToLookup := []int{}
	for _, c := range candidates {
		if kindByID[c.Id] == "" && c.PlanId > 0 {
			planIDsToLookup = append(planIDsToLookup, c.PlanId)
		}
	}
	candPlanKind := map[int]string{}
	if len(planIDsToLookup) > 0 {
		var candPlans []SubscriptionPlan
		if err := tx.Select("id", "duration_unit", "pool_kind").Where("id IN ?", compactUniqueInts(planIDsToLookup)).Find(&candPlans).Error; err == nil {
			for _, cp := range candPlans {
				if IsValidCreditPoolKind(cp.PoolKind) {
					candPlanKind[cp.Id] = cp.PoolKind
				} else {
					candPlanKind[cp.Id] = poolKindFromDuration(cp.DurationUnit)
				}
			}
		}
	}
	var matching []UserSubscription
	for _, c := range candidates {
		ck := kindByID[c.Id]
		if ck == "" {
			ck = candPlanKind[c.PlanId]
		}
		if ck == "" {
			ck = CreditPoolKindTopup
		}
		if ck == poolKind {
			matching = append(matching, c)
		}
	}

	now := time.Now().Unix()
	if len(matching) == 0 {
		// First pool of this kind: stamp pool kind metadata and normalize windows.
		if err := setSubscriptionPoolKindTx(tx, sub.Id, sub.SiteKey, poolKind); err != nil {
			return err
		}
		updates := map[string]any{}
		// All site pool types (monthly subscription, yearly subscription, top-up packs) have no rolling-window caps.
		updates["pool_kind"] = poolKind
		updates["window_mode"] = WindowModeExempt
		updates["coding_window_5h_quota"] = CreditPackWindowQuotaSentinel
		updates["coding_window_week_quota"] = CreditPackWindowQuotaSentinel
		updates["coding_window_short_seconds"] = int64(5 * 3600)
		updates["coding_window_long_seconds"] = int64(7 * 86400)
		sub.PoolKind = poolKind
		sub.WindowMode = WindowModeExempt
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
		// Fresh pool purchase resets expiry reminder state.
		if tx.Migrator().HasColumn("apiduo_site_subscription_pool_meta", "expiry_remind_stage") {
			_ = tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", sub.Id).
				Updates(map[string]any{"expiry_remind_stage": 0, "expiry_remind_end_time": 0, "low_balance_reminded": false}).Error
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
		orderId, tradeNo := sitePoolOrderFromTx(tx)
		return insertSitePoolGrantTx(tx, &SitePoolGrant{
			UserSubscriptionId: sub.Id, UserId: userId, SiteKey: sub.SiteKey, PoolKind: poolKind,
			OrderId: orderId, TradeNo: tradeNo, PlanId: sub.PlanId,
			EventKind: "purchase", EventKey: fmt.Sprintf("purchase:sub:%d", sub.Id),
			RequestedDeltaQuota: sub.AmountTotal, DeltaQuota: sub.AmountTotal,
			PrevAmountTotal: 0, NewAmountTotal: sub.AmountTotal,
			PrevEndTime: 0, NewEndTime: sub.EndTime,
			SnapshotJson: buildSitePoolGrantSnapshotJSON(sub, poolKind), CreatedAt: now,
		})
	}

	// Merge into the matching pool row of the SAME pool_kind (other kinds are never touched).
	target := matching[0]
	incomingIDSaved := sub.Id
	incomingAmtSaved := sub.AmountTotal
	if sub.AmountTotal > 0 && target.AmountTotal > math.MaxInt64-sub.AmountTotal {
		return errors.New("credit pool quota overflow")
	}
	newTotal := target.AmountTotal + sub.AmountTotal

	baseTime := time.Unix(max(now, target.EndTime), 0)
	planForDuration := &SubscriptionPlan{DurationUnit: SubscriptionDurationDay, DurationValue: CreditPackDefaultValidityDays}
	switch poolKind {
	case CreditPoolKindSubscription:
		planForDuration = &SubscriptionPlan{DurationUnit: SubscriptionDurationMonth, DurationValue: 1}
	case CreditPoolKindYearly:
		planForDuration = &SubscriptionPlan{DurationUnit: SubscriptionDurationYear, DurationValue: 1}
	}
	if poolKind == CreditPoolKindTopup && plan != nil && plan.DurationUnit != "" && (plan.DurationValue > 0 || plan.DurationUnit == SubscriptionDurationCustom) {
		planForDuration = plan
	}
	newEnd, err := calcPlanEndTime(baseTime, planForDuration)
	if err != nil || newEnd <= max(now, target.EndTime) {
		fallbackDays := CreditPackDefaultValidityDays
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
		"pool_kind":                poolKind,
		"window_mode":              WindowModeExempt,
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
	// Recharge / renewal extends end_time and adds balance -> reset expiry reminder stage so new expiry is reminded.
	ResetPoolExpiryReminderOnTopupTx(tx, target.Id)
	// Track the latest purchased plan in this pool for display, and UNION model prefixes/rates so renewing or
	// upgrading within the same pool_kind never drops models the user already bought.
	mergedPrefixes := unionPoolModelPrefixes(&target, sub)
	if len(mergedPrefixes) > 0 {
		updates["coding_model_prefixes"] = EncodeCodingStringList(mergedPrefixes)
	}
	if mergedRates := unionPoolModelRatesJSON(&target, sub); mergedRates != "" {
		updates["coding_model_rates"] = mergedRates
	}
	if plan != nil && plan.Id > 0 {
		updates["plan_id"] = plan.Id
		sub.PlanId = plan.Id
	}
	if err := tx.Model(&UserSubscription{}).Where("id = ?", target.Id).Updates(updates).Error; err != nil {
		return err
	}
	orderId, tradeNo := sitePoolOrderFromTx(tx)
	// Permanent grant event onto the surviving pool row: written BEFORE deleting the temporary sub.Id row.
	// event_key uses the temporary row's auto-increment ID so each real purchase merges at most once.
	if err := insertSitePoolGrantTx(tx, &SitePoolGrant{
		UserSubscriptionId: target.Id, UserId: userId, SiteKey: target.SiteKey, PoolKind: poolKind,
		OrderId: orderId, TradeNo: tradeNo, PlanId: sub.PlanId,
		EventKind: "merge", EventKey: fmt.Sprintf("merge:target:%d:src:%d", target.Id, incomingIDSaved),
		RequestedDeltaQuota: incomingAmtSaved, DeltaQuota: newTotal - target.AmountTotal,
		PrevAmountTotal: target.AmountTotal, NewAmountTotal: newTotal,
		PrevEndTime: target.EndTime, NewEndTime: newEnd,
		SnapshotJson: buildSitePoolGrantSnapshotJSON(buildMergedGrantSnapshotView(sub, target, mergedPrefixes), poolKind), CreatedAt: now,
	}); err != nil {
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

// ResolveSiteCreditPoolForToken picks the pool to charge for a user on a site given estimated cost.
// Selection rule (pool-type priority + FEFO within the same pool kind):
//  1. Prefer pools whose own allowlist covers `modelName` AND whose remaining balance >= estimated cost.
//     Among them pick by pool-type priority (monthly subscription -> yearly -> topup credit pack pool),
//     then earliest end_time first. Crucially, a pool that does NOT cover modelName is never chosen ahead
//     of one that does, and topup never precedes subscription/yearly merely due to an earlier end_time.
//  2. Fallback when no pool can cover the full estimated cost: any active pool covering `modelName`
//     with positive remaining balance (partial consumption still comes from subscription first).
//  3. Fallback when none has positive remaining: earliest priority pool covering modelName so the Gate
//     raises that pool's quota-exhausted error.
//
// The returned UserSubscription is a context-only copy: its Id is the pool that Gate pre-consumes against,
// and it carries ONLY that pool's own model whitelist + frozen credit rates (never blended with other pools'
// rates, so charging a pool never uses another pool's unit price).
// If `allow` is nil or false, model coverage is not used to reorder pool-type priority (used for image/async
// requests that skip token rate overrides).
func ResolveSiteCreditPoolForToken(token *CodingPlanToken, bound *UserSubscription, modelName string, estQuota int) *UserSubscription {
	if token == nil || token.UserId <= 0 || bound == nil || strings.TrimSpace(bound.SiteKey) == "" || bound.EntitlementVersion < 1 {
		return bound
	}
	// Non-team only (seat-bound tokens stay on their own pool).
	if bound.CodingTeamSeats > 0 || token.SeatId > 0 {
		return bound
	}
	pools := activeSitePoolsForUser(token.UserId, bound.SiteKey)
	if len(pools) == 0 {
		return bound
	}
	chosen, _ := SelectSitePoolFromCandidates(pools, modelName, estQuota, true)
	out := chosen
	return &out
}

// ActiveSitePoolsForUser returns active, non-expired personal pools on siteKey sorted by pool-type
// priority (subscription -> yearly -> topup) then earliest end_time.
func ActiveSitePoolsForUser(userId int, siteKey string) []UserSubscription {
	pools := activeSitePoolsForUser(userId, siteKey)
	return orderSitePoolsByPriority(pools)
}

func activeSitePoolsForUser(userId int, siteKey string) []UserSubscription {
	if userId <= 0 || strings.TrimSpace(siteKey) == "" {
		return nil
	}
	now := GetDBTimestamp()
	var pools []UserSubscription
	if err := DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0",
		userId, siteKey, true, "active", now).
		Order("end_time asc, id asc").Find(&pools).Error; err != nil {
		return nil
	}
	return pools
}

// orderSitePoolsByPriority sorts a copy of pools by pool-type priority then earliest end_time.
// Batch-resolves pool_kind metadata in one query and self-heals missing rows.
func orderSitePoolsByPriority(pools []UserSubscription) []UserSubscription {
	if len(pools) == 0 {
		return nil
	}
	sorted := append([]UserSubscription(nil), pools...)
	// Avoid self-healing writes during pure read ordering when DB is inside an open transaction:
	// PoolKindsForUserSubscriptions reads meta and fills missing in-memory.
	kinds := poolKindsForCandidates(sorted)
	sort.SliceStable(sorted, func(i, j int) bool {
		ki, kj := kinds[sorted[i].Id], kinds[sorted[j].Id]
		if CreditPoolKindPriority(ki) != CreditPoolKindPriority(kj) {
			return CreditPoolKindPriority(ki) < CreditPoolKindPriority(kj)
		}
		if sorted[i].EndTime != sorted[j].EndTime {
			return sorted[i].EndTime < sorted[j].EndTime
		}
		return sorted[i].Id < sorted[j].Id
	})
	return sorted
}

// SelectSitePoolFromCandidates picks the pool to charge from already-loaded active pools.
// Priority:
//  1. Pool-type priority order (subscription -> yearly -> topup, FEFO within kind) filtered to pools that
//     cover modelName (when allowModels) and have remaining balance >= estQuota.
//  2. Same pool-type order with positive remaining balance covering modelName.
//  3. Same pool-type order ignoring model coverage (positive balance first, else first pool).
//
// Returns (chosen pool, whether chosen pool's own model allowlist covers modelName).
func SelectSitePoolFromCandidates(pools []UserSubscription, modelName string, estQuota int, allowModels bool) (UserSubscription, bool) {
	if len(pools) == 0 {
		return UserSubscription{}, false
	}
	sorted := orderSitePoolsByPriority(pools)

	modelMatches := func(s *UserSubscription) bool {
		if !allowModels || strings.TrimSpace(modelName) == "" {
			return true
		}
		return sitePoolAllowsModel(s, modelName)
	}
	pick := func(requireModel, requireFit bool) *UserSubscription {
		for i := range sorted {
			s := &sorted[i]
			rem := s.AmountTotal - s.AmountUsed
			if rem <= 0 {
				continue
			}
			if requireModel && !modelMatches(s) {
				continue
			}
			if requireFit && estQuota > 0 && rem < int64(estQuota) {
				continue
			}
			return s
		}
		return nil
	}

	chosen := pick(true, true)
	if chosen == nil {
		// Partial balance on subscription still preferred over jumping to topup when model is covered.
		chosen = pick(true, false)
	}
	if chosen == nil {
		chosen = pick(false, false)
	}
	if chosen == nil {
		chosen = &sorted[0]
	}
	return *chosen, sitePoolAllowsModel(chosen, modelName)
}

// poolKindsForCandidates resolves pool kinds for candidate rows (batch query).
func poolKindsForCandidates(pools []UserSubscription) map[int]string {
	return PoolKindsForUserSubscriptions(pools)
}

// unionPoolModelPrefixes unions EffectiveSubscriptionModelPrefixesForSub across target + add (deduped, stable).
func unionPoolModelPrefixes(a, b *UserSubscription) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range []*UserSubscription{a, b} {
		if s == nil {
			continue
		}
		for _, pre := range EffectiveSubscriptionModelPrefixesForSub(s) {
			if pre != "" && !seen[pre] {
				seen[pre] = true
				out = append(out, pre)
			}
		}
	}
	return out
}

// unionPoolModelRatesJSON merges model rates of a + b (b overrides same target_id with newer rates).
func unionPoolModelRatesJSON(a, b *UserSubscription) string {
	byTarget := map[string]SubscriptionModelRate{}
	for _, s := range []*UserSubscription{a, b} {
		if s == nil {
			continue
		}
		for tid, r := range s.SubscriptionRates() {
			byTarget[tid] = r
		}
	}
	if len(byTarget) == 0 {
		return ""
	}
	keys := make([]string, 0, len(byTarget))
	for k := range byTarget {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := make([]SubscriptionModelRate, 0, len(keys))
	for _, k := range keys {
		list = append(list, byTarget[k])
	}
	raw, err := common.Marshal(list)
	if err != nil {
		return ""
	}
	return string(raw)
}

func sitePoolAllowsModel(sub *UserSubscription, modelName string) bool {
	if sub == nil || strings.TrimSpace(modelName) == "" {
		return false
	}
	prefixes := EffectiveSubscriptionModelPrefixesForSub(sub)
	if len(prefixes) > 0 && codingplan.MatchModel(prefixes, modelName) {
		return true
	}
	// Also accept client-facing aliases (public_id / alias_ids) that map to a frozen target rate.
	for _, r := range sub.SubscriptionRates() {
		if codingplan.MatchModel([]string{r.TargetID}, modelName) {
			return true
		}
		for _, alias := range r.AliasIDs {
			if alias != "" && codingplan.MatchModel([]string{alias}, modelName) {
				return true
			}
		}
	}
	return false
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
			return CreditPoolKindPriority(out[i].PoolKind) < CreditPoolKindPriority(out[j].PoolKind)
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
	var plans []SubscriptionPlan
	_ = tx.Select("id", "duration_unit", "pool_kind").Where("id IN ?", planIds).Find(&plans).Error
	known := map[int]bool{}
	missingMain := make([]int, 0)
	for _, p := range plans {
		if IsValidCreditPoolKind(p.PoolKind) {
			out[p.Id] = p.PoolKind
			known[p.Id] = true
		} else {
			out[p.Id] = poolKindFromDuration(p.DurationUnit)
			missingMain = append(missingMain, p.Id)
		}
	}
	if len(missingMain) > 0 && tx.Migrator().HasTable("apiduo_site_plan_pool_meta") {
		var rows []SitePlanPoolMeta
		if err := tx.Where("plan_id IN ?", missingMain).Find(&rows).Error; err == nil {
			for _, r := range rows {
				out[r.PlanId] = NormalizeCreditPoolKind(r.PoolKind)
			}
		}
	}
	for _, id := range planIds {
		if !known[id] {
			if _, ok := out[id]; !ok {
				out[id] = CreditPoolKindTopup
			}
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
// Valid explicit pool_kind always wins; empty falls back by duration_unit (month->subscription, year->yearly, else topup).
// For explicit invalid input callers must call ValidateCreditPoolKind first.
func ResolveSitePlanPoolKind(poolKindInput, durationUnit string) string {
	if kind := strings.TrimSpace(poolKindInput); IsValidCreditPoolKind(kind) {
		return kind
	}
	return poolKindFromDuration(durationUnit)
}

// ValidateSitePlanPoolKindInput validates pool_kind and checks duration consistency for explicit pool kinds.
// monthly subscription must have duration_unit in ("", "month"); yearly must be ("", "year"); topup must not be "month".
func ValidateSitePlanPoolKindInput(poolKindInput, durationUnit string, durationValue int) error {
	if err := ValidateCreditPoolKind(poolKindInput); err != nil {
		return err
	}
	kind := ResolveSitePlanPoolKind(poolKindInput, durationUnit)
	unit := strings.TrimSpace(durationUnit)
	switch kind {
	case CreditPoolKindSubscription:
		if unit != "" && unit != SubscriptionDurationMonth {
			return errors.New("subscription pool_kind requires duration_unit=month")
		}
		if durationValue < 0 || (durationValue != 0 && durationValue != 1) {
			return errors.New("subscription pool_kind requires duration_value=1")
		}
	case CreditPoolKindYearly:
		if unit != "" && unit != SubscriptionDurationYear {
			return errors.New("yearly pool_kind requires duration_unit=year")
		}
		if durationValue < 0 || (durationValue != 0 && durationValue != 1) {
			return errors.New("yearly pool_kind requires duration_value=1")
		}
	case CreditPoolKindTopup:
		if unit == SubscriptionDurationMonth || unit == SubscriptionDurationYear {
			return errors.New("topup pool_kind requires duration_unit=day (validity_days)")
		}
	}
	return nil
}

// SitePoolHealthItem describes pool_kind metadata consistency findings for a site (used by health API).
type SitePoolHealthItem struct {
	SiteKey string `json:"site_key"`
	Level   string `json:"level"` // pass | warn | fail
	Code    string `json:"code"`
	Text    string `json:"text"`
}

// CheckSitePoolConsistency checks published plans and user pools for pool_kind / duration consistency.
func CheckSitePoolConsistency(siteKey string, planIds []int) []SitePoolHealthItem {
	out := []SitePoolHealthItem{}
	if strings.TrimSpace(siteKey) == "" {
		return out
	}
	var plans []SubscriptionPlan
	if len(planIds) > 0 {
		if err := DB.Select("id", "title", "duration_unit", "duration_value", "site_key", "coding_enabled").Where("site_key = ? AND id IN ?", siteKey, planIds).Find(&plans).Error; err != nil {
			return append(out, SitePoolHealthItem{SiteKey: siteKey, Level: "fail", Code: "pool_plan_query_failed", Text: err.Error()})
		}
	}
	kinds := PoolKindsForPlans(plans)
	seenKind := map[string]int{}
	for _, p := range plans {
		kind := kinds[p.Id]
		seenKind[kind]++
		if p.SiteKey != siteKey {
			out = append(out, SitePoolHealthItem{SiteKey: siteKey, Level: "fail", Code: "pool_plan_site_mismatch", Text: p.Title + " site_key mismatch"})
		}
		if err := ValidateSitePlanPoolKindInput(kind, p.DurationUnit, p.DurationValue); err != nil {
			out = append(out, SitePoolHealthItem{SiteKey: siteKey, Level: "fail", Code: "pool_kind_duration_mismatch", Text: p.Title + ": " + err.Error()})
		}
		if !p.CodingEnabled {
			out = append(out, SitePoolHealthItem{SiteKey: siteKey, Level: "warn", Code: "pool_plan_coding_disabled", Text: p.Title + " is not coding_enabled"})
		}
	}
	for _, k := range []string{CreditPoolKindSubscription, CreditPoolKindYearly, CreditPoolKindTopup} {
		out = append(out, SitePoolHealthItem{
			SiteKey: siteKey, Level: "pass", Code: "pool_type_" + k,
			Text: fmt.Sprintf("pool_kind=%s bound to %d published plan(s)", k, seenKind[k]),
		})
	}
	// Check existing user pool rows: flag any pool row whose pool_kind meta disagrees with its plan duration.
	var subs []UserSubscription
	if err := DB.Select("id", "plan_id", "site_key").Where("site_key = ? AND coding_enabled = ?", siteKey, true).Find(&subs).Error; err == nil && len(subs) > 0 {
		subKinds := PoolKindsForUserSubscriptions(subs)
		var activeIds []int
		for _, s := range subs {
			activeIds = append(activeIds, s.PlanId)
		}
		var subPlans []SubscriptionPlan
		_ = DB.Select("id", "duration_unit").Where("id IN ?", compactUniqueInts(activeIds)).Find(&subPlans).Error
		durByPlan := map[int]string{}
		for _, p := range subPlans {
			durByPlan[p.Id] = p.DurationUnit
		}
		mismatch := 0
		for _, s := range subs {
			k := subKinds[s.Id]
			du := durByPlan[s.PlanId]
			if (k == CreditPoolKindSubscription && du != SubscriptionDurationMonth) ||
				(k == CreditPoolKindYearly && du != SubscriptionDurationYear) ||
				(k == CreditPoolKindTopup && (du == SubscriptionDurationMonth || du == SubscriptionDurationYear)) {
				mismatch++
			}
		}
		if mismatch > 0 {
			out = append(out, SitePoolHealthItem{SiteKey: siteKey, Level: "warn", Code: "pool_meta_duration_drift", Text: fmt.Sprintf("%d user pool row(s) have pool_kind meta differing from current plan duration_unit (historical snapshot)", mismatch)})
		}
	}
	return out
}

// SitePoolAllowsModelPublic exposes the pool model allowlist check for the pre-billing pool selector.
func SitePoolAllowsModelPublic(sub *UserSubscription, modelName string) bool {
	return sitePoolAllowsModel(sub, modelName)
}

// poolKindOfSubscriptionTx resolves pool kind using the caller's transaction connection (no extra DB pool checkout).
func poolKindOfSubscriptionTx(tx *gorm.DB, sub *UserSubscription) string {
	if sub == nil || sub.Id <= 0 {
		return CreditPoolKindTopup
	}
	if IsValidCreditPoolKind(sub.PoolKind) {
		return sub.PoolKind
	}
	if strings.TrimSpace(sub.SiteKey) == "" {
		return CreditPoolKindTopup
	}
	if !tx.Migrator().HasTable("apiduo_site_subscription_pool_meta") {
		return poolKindFromPlanTxFallback(tx, sub)
	}
	var m SiteSubscriptionPoolMeta
	if err := tx.Where("user_subscription_id = ?", sub.Id).First(&m).Error; err == nil {
		return NormalizeCreditPoolKind(m.PoolKind)
	}
	if strings.TrimSpace(sub.SiteKey) == "" {
		return CreditPoolKindTopup
	}
	if sub.PlanId > 0 {
		var pm SitePlanPoolMeta
		if err := tx.Where("plan_id = ?", sub.PlanId).First(&pm).Error; err == nil {
			return NormalizeCreditPoolKind(pm.PoolKind)
		}
		var plan SubscriptionPlan
		if err := tx.Select("id", "duration_unit").Where("id = ?", sub.PlanId).First(&plan).Error; err == nil {
			return NormalizeCreditPoolKind(poolKindFromDuration(plan.DurationUnit))
		}
	}
	return CreditPoolKindTopup
}

func poolKindFromPlanTxFallback(tx *gorm.DB, sub *UserSubscription) string {
	if sub.PlanId > 0 && tx.Migrator().HasTable("subscription_plans") {
		var p SubscriptionPlan
		if err := tx.Select("duration_unit", "pool_kind").Where("id = ?", sub.PlanId).First(&p).Error; err == nil {
			if IsValidCreditPoolKind(p.PoolKind) {
				return p.PoolKind
			}
			return poolKindFromDuration(p.DurationUnit)
		}
	}
	return CreditPoolKindTopup
}

func poolKindForNewSubscription(plan *SubscriptionPlan) string {
	if plan == nil || strings.TrimSpace(plan.SiteKey) == "" || plan.EntitlementVersion < 1 || !plan.CodingEnabled {
		return ""
	}
	return ResolveSitePlanPoolKind(plan.PoolKind, plan.DurationUnit)
}

func windowModeForNewSubscription(plan *SubscriptionPlan) string {
	if poolKindForNewSubscription(plan) != "" {
		return WindowModeExempt
	}
	return ""
}

func mergedRatesForEvent(sub *UserSubscription, target UserSubscription) string {
	r := unionPoolModelRatesJSON(&target, sub)
	if r == "" {
		return target.CodingModelRates
	}
	return r
}

func buildMergedGrantSnapshotView(sub *UserSubscription, target UserSubscription, prefixes []string) *UserSubscription {
	cp := *sub
	if rates := mergedRatesForEvent(sub, target); rates != "" {
		cp.CodingModelRates = rates
	}
	cp.CodingModelPrefixes = EncodeCodingStringList(prefixes)
	return &cp
}
