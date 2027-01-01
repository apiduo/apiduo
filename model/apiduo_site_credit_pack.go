package model

import (
	"strings"
	"time"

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

// applySiteCreditPackMergeAndInviteTx merges a newly purchased site product into the matching pool
// (subscription pool for monthly subscriptions, topup pool for 1-year credit packs) before applying
// held invite quota rewards, so both land on the canonical pool of the same kind.
func applySiteCreditPackMergeAndInviteTx(tx *gorm.DB, userId int, sub *UserSubscription, plan *SubscriptionPlan) (InviteClaimResult, error) {
	// Use the caller's frozen plan snapshot instead of re-reading the plan row: order callbacks must
	// still deliver when the plan row was deleted after checkout (0.0.453 regression).
	p := SubscriptionPlan{}
	if plan != nil {
		p = *plan
	} else if sub != nil {
		p = SubscriptionPlan{Id: sub.PlanId, SiteKey: sub.SiteKey, CodingEnabled: sub.CodingEnabled, EntitlementVersion: sub.EntitlementVersion}
	}
	if err := MergeSiteEntitlementPoolTx(tx, userId, &p, sub); err != nil {
		return InviteClaimResult{}, err
	}
	return inviteApplyHeldQuotaCreditsTx(tx, userId, sub)
}
