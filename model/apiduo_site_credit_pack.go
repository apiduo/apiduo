package model

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Pure credit packs (WorkBuddy credits site and future credits sites):
//   - Sold as pure credits: no 5h/weekly window cap, 1-year validity (extendable on top-up), no monthly reset.
//   - Repeat purchases merge into the user's single active/expired credit pool for the same site_key so that
//     existing sk-coding-* tokens and imported WorkBuddy configs keep working without re-import.
const (
	// CreditPackDefaultValidityDays is 1 year (365 days) for pure credit packs.
	CreditPackDefaultValidityDays = 365
	// CreditPackWindowQuotaSentinel is a huge window cap so rolling-window checks never throttle
	// pure credit spending (the SQL balance check AmountTotal - AmountUsed is the sole quota limit).
	// Lua window script exempts the short window whenever shortLimit >= longLimit (or shortLimit <= 0
	// is disallowed by config, so we set shortLimit == longLimit == sentinel).
	CreditPackWindowQuotaSentinel int64 = 1 << 40 // ~1.1e12 quota (>20M credits at Q=50,000)
)

// IsSiteCreditPackPlan reports whether a plan is a site-dedicated pure credit pack
// (site-owned Coding plan with entitlement_version >= 1). Main-site tokenduo/tokenplan plans
// (site_key == "") are never treated as pure credit packs.
func IsSiteCreditPackPlan(plan *SubscriptionPlan) bool {
	return plan != nil && plan.CodingEnabled && strings.TrimSpace(plan.SiteKey) != "" && plan.EntitlementVersion >= 1
}

// CreditPackValiditySeconds returns the configured validity duration in seconds for a credit pack plan.
func CreditPackValiditySeconds(plan *SubscriptionPlan) int64 {
	if plan == nil {
		return CreditPackDefaultValidityDays * 86400
	}
	end, err := calcPlanEndTime(time.Unix(0, 0), plan)
	if err == nil && end > 0 {
		return end
	}
	return CreditPackDefaultValidityDays * 86400
}

// ApplyPureCreditPackWindowDefaults fills window fields on a site plan so rolling windows do not throttle
// pure credits. Window seconds stay within codingplan validation bounds.
func ApplyPureCreditPackWindowDefaults(out *SubscriptionPlan) {
	if out == nil {
		return
	}
	out.CodingWindow5hQuota = CreditPackWindowQuotaSentinel
	out.CodingWindowWeekQuota = CreditPackWindowQuotaSentinel
	out.CodingWindowShortSeconds = 5 * 3600
	out.CodingWindowLongSeconds = 7 * 86400
	out.QuotaResetPeriod = SubscriptionResetNever
}

// siteCreditPackConcurrentMax returns the concurrency cap for the user's merged pool (max of existing and new).
func siteCreditPackConcurrentMax(cur, next int) int {
	if next > cur {
		return next
	}
	if cur > 0 {
		return cur
	}
	return 5
}

// mergeOrNormalizeSiteCreditPackTx runs inside CreateUserSubscriptionFromPlanTx's transaction right after
// tx.Create(sub). For site credit-pack subscriptions, if the user already has another mergeable credit pool
// for the same site_key, it folds the newly created quota into that pool, removes the temporary row, and
// overwrites *sub with the merged pool so all callers (order completion, invite rewards) see the canonical pool.
func mergeOrNormalizeSiteCreditPackTx(tx *gorm.DB, userId int, sub *UserSubscription) error {
	if tx == nil || sub == nil || sub.Id == 0 || strings.TrimSpace(sub.SiteKey) == "" || sub.EntitlementVersion < 1 {
		return nil
	}
	// Serialize credit-pack top-ups per user (user row lock is also held by all callers).
	var userRow User
	if err := lockForUpdate(tx).Select("id").Where("id = ?", userId).First(&userRow).Error; err != nil {
		return err
	}

	var candidates []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND id <> ? AND status IN ?",
			userId, sub.SiteKey, true, sub.Id, []string{"active", "expired"}).
		Order("end_time desc, id desc").
		Find(&candidates).Error; err != nil {
		return err
	}

	now := GetDBTimestamp()
	if len(candidates) == 0 {
		// First pool for this site: ensure windows are exempt and EntitlementVersion/Q are set.
		updates := map[string]any{}
		if sub.CodingWindow5hQuota != CreditPackWindowQuotaSentinel || sub.CodingWindowWeekQuota != CreditPackWindowQuotaSentinel {
			updates["coding_window_5h_quota"] = CreditPackWindowQuotaSentinel
			updates["coding_window_week_quota"] = CreditPackWindowQuotaSentinel
			updates["coding_window_short_seconds"] = int64(5 * 3600)
			updates["coding_window_long_seconds"] = int64(7 * 86400)
			sub.CodingWindow5hQuota = CreditPackWindowQuotaSentinel
			sub.CodingWindowWeekQuota = CreditPackWindowQuotaSentinel
			sub.CodingWindowShortSeconds = 5 * 3600
			sub.CodingWindowLongSeconds = 7 * 86400
		}
		if sub.QuotaPerCredit <= 0 {
			sub.QuotaPerCredit = siteQuotaPerCreditForPlan(sub.SiteKey)
			updates["quota_per_credit"] = sub.QuotaPerCredit
		}
		if strings.TrimSpace(sub.CodingModelRates) == "" {
			sub.CodingModelRates = snapshotModelRatesForPlanID(sub.PlanId)
			if sub.CodingModelRates != "" {
				updates["coding_model_rates"] = sub.CodingModelRates
			}
		}
		if len(updates) > 0 {
			updates["updated_at"] = common.GetTimestamp()
			return tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(updates).Error
		}
		return nil
	}

	target := candidates[0]
	// Compute merged totals and validity extension from max(now, target.EndTime).
	addQuota := sub.AmountTotal
	if addQuota > 0 && target.AmountTotal > math.MaxInt64-addQuota {
		return errors.New("credit pool quota overflow")
	}
	newTotal := target.AmountTotal + addQuota

	// Extend validity by this pack's configured duration from max(now, current expiry).
	planForDuration := &SubscriptionPlan{DurationUnit: SubscriptionDurationDay, DurationValue: CreditPackDefaultValidityDays}
	var pRow SubscriptionPlan
	if err := tx.Select("duration_unit, duration_value, custom_seconds").Where("id = ?", sub.PlanId).First(&pRow).Error; err == nil {
		planForDuration = &pRow
	}
	baseTime := time.Unix(max(now, target.EndTime), 0)
	newEnd, err := calcPlanEndTime(baseTime, planForDuration)
	if err != nil || newEnd <= target.EndTime {
		newEnd = time.Unix(max(now, target.EndTime), 0).Add(time.Duration(CreditPackValiditySeconds(planForDuration)) * time.Second).Unix()
	}

	// Refresh model catalog & frozen rates on recharge so newly added site models are usable immediately.
	// QuotaPerCredit (Q) never changes on an existing pool.
	q := target.QuotaPerCredit
	if q <= 0 {
		q = siteQuotaPerCreditForPlan(sub.SiteKey)
	}
	newPrefixes := sub.CodingModelPrefixes
	newRates := sub.CodingModelRates
	if strings.TrimSpace(newRates) == "" {
		newRates = snapshotModelRatesForPlanID(sub.PlanId)
	}

	updates := map[string]any{
		"status":                      "active",
		"end_time":                    newEnd,
		"amount_total":                newTotal,
		"coding_window_5h_quota":      CreditPackWindowQuotaSentinel,
		"coding_window_week_quota":    CreditPackWindowQuotaSentinel,
		"coding_window_short_seconds": int64(5 * 3600),
		"coding_window_long_seconds":  int64(7 * 86400),
		"coding_concurrency_limit":    siteCreditPackConcurrentMax(target.CodingConcurrencyLimit, sub.CodingConcurrencyLimit),
		"coding_token_limit":          max(target.CodingTokenLimit, sub.CodingTokenLimit),
		"quota_per_credit":            q,
		"entitlement_version":         max(target.EntitlementVersion, sub.EntitlementVersion),
		"updated_at":                  common.GetTimestamp(),
	}
	if strings.TrimSpace(newPrefixes) != "" {
		updates["coding_model_prefixes"] = newPrefixes
	}
	if strings.TrimSpace(newRates) != "" {
		updates["coding_model_rates"] = newRates
	}
	// NextResetTime on subscription row must stay 0 for never-reset credit pools.
	updates["next_reset_time"] = int64(0)
	updates["last_reset_time"] = int64(0)

	if err := tx.Model(&UserSubscription{}).Where("id = ?", target.Id).Updates(updates).Error; err != nil {
		return err
	}
	// Remove the temporary standalone subscription row created for this pack.
	if err := tx.Where("id = ?", sub.Id).Delete(&UserSubscription{}).Error; err != nil {
		return err
	}

	// Reload merged row and overwrite caller's struct pointer so downstream order/invite logic references target.Id.
	var merged UserSubscription
	if err := tx.Where("id = ?", target.Id).First(&merged).Error; err != nil {
		return err
	}
	*sub = merged
	return nil
}

func snapshotModelRatesForPlanID(planId int) string {
	var p SubscriptionPlan
	if err := DB.Select("site_key, coding_model_prefixes, entitlement_version").Where("id = ?", planId).First(&p).Error; err != nil {
		return ""
	}
	return snapshotModelRatesForPlanJSON(&p)
}

// applySiteCreditPackMergeAndInviteTx merges a newly purchased pure credit pack into the user's
// existing site credit pool before applying held invite quota rewards, so both land on the canonical pool.
func applySiteCreditPackMergeAndInviteTx(tx *gorm.DB, userId int, sub *UserSubscription) (InviteClaimResult, error) {
	if err := mergeOrNormalizeSiteCreditPackTx(tx, userId, sub); err != nil {
		return InviteClaimResult{}, err
	}
	return inviteApplyHeldQuotaCreditsTx(tx, userId, sub)
}
