package model

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Pool expiry reminder thresholds (days before end_time).
const (
	SitePoolExpiryRemind7Days = 7
	SitePoolExpiryRemind1Day  = 1
	// SitePoolExpiringSoonWindowSeconds marks credits expiring within 7 days as "expiring soon" in balance summaries.
	SitePoolExpiringSoonWindowSeconds = 7 * 86400
	// SitePoolStatsWindowDays is the rolling consumption window used to estimate burn pace for pools
	// whose AmountUsed reflects cumulative merges rather than a fresh billing cycle (topup / yearly).
	SitePoolStatsWindowDays = 14
)

// SitePoolBalanceItem is one pool's balance, expiry and burn-pace statistics.
type SitePoolBalanceItem struct {
	SubscriptionId     int     `json:"subscription_id"`
	PlanId             int     `json:"plan_id"`
	PlanTitle          string  `json:"plan_title"`
	PoolKind           string  `json:"pool_kind"`
	QuotaPerCredit     int64   `json:"quota_per_credit"`
	AmountTotal        int64   `json:"amount_total"`
	AmountUsed         int64   `json:"amount_used"`
	Remaining          int64   `json:"remaining"`
	PercentUsed        float64 `json:"percent_used"`
	StartTime          int64   `json:"start_time"`
	EndTime            int64   `json:"end_time"`
	DaysRemaining      int64   `json:"days_remaining"`
	ExpiringSoon       bool    `json:"expiring_soon"`
	ExpiringSoonQuota  int64   `json:"expiring_soon_quota"` // remaining quota in this pool that expires within 7 days
	RecentConsumed     int64   `json:"recent_consumed"`     // net quota consumed from THIS pool in last SitePoolStatsWindowDays
	RecentWindowDays   int     `json:"recent_window_days"`
	DailyAvg           int64   `json:"daily_avg"`          // avg daily consumption (quota)
	EstimatedDaysLeft  int64   `json:"estimated_days_left"` // remaining / daily_avg (0 if no usage yet)
	PriorityRank       int     `json:"priority_rank"`       // 1 = monthly first, 2 = yearly, 3 = topup
}

// SitePoolBalanceReport aggregates all pools of one site for a user (or all sites if siteKey == "").
type SitePoolBalanceReport struct {
	SiteKey                 string                 `json:"site_key"`
	QuotaPerCredit          int64                  `json:"quota_per_credit"`
	TotalAmount             int64                  `json:"total_amount"`
	TotalUsed               int64                  `json:"total_used"`
	TotalRemaining          int64                  `json:"total_remaining"`
	SubscriptionRemaining   int64                  `json:"subscription_remaining"` // monthly pool remaining
	YearlyRemaining         int64                  `json:"yearly_remaining"`       // annual pool remaining
	TopupRemaining          int64                  `json:"topup_remaining"`        // top-up credit pack pool remaining
	ExpiringSoonQuota       int64                  `json:"expiring_soon_quota"`    // quota expiring within 7 days across pools
	ExpiringSoonDays        int64                  `json:"expiring_soon_days"`     // nearest expiry in days among pools with expiring_soon_quota > 0
	NextExpiryAt            int64                  `json:"next_expiry_at"`         // earliest end_time of any non-exhausted pool
	RecentDailyAvg          int64                  `json:"recent_daily_avg"`       // sum of per-pool daily_avg (quota/day)
	Pools                   []SitePoolBalanceItem  `json:"pools"`
}

// ensurePoolMetaRemindColumns idempotently adds expiry reminder tracking columns to apiduo_site_subscription_pool_meta.
func ensurePoolMetaRemindColumns() error {
	if DB == nil || !DB.Migrator().HasTable("apiduo_site_subscription_pool_meta") {
		return nil
	}
	if err := DB.AutoMigrate(&SiteSubscriptionPoolMeta{}); err != nil {
		return err
	}
	return nil
}

// EnsureSitePoolStatsSchema migrates reminder columns on apiduo_site_subscription_pool_meta.
func EnsureSitePoolStatsSchema() error {
	if err := ensureSitePoolTables(); err != nil {
		return err
	}
	return ensurePoolMetaRemindColumns()
}

// GetSitePoolBalanceReport builds balance + expiry + burn-pace stats for pools on siteKey.
// siteKey == "" aggregates every site_key != "" pool the user owns; pass explicit siteKey for single-site console.
// It always includes active non-expired pools (plus pools that expired within the last 7 days only if excludeExpired=false
// is not needed; standard view shows active non-expired pools).
func GetSitePoolBalanceReport(ctx context.Context, userId int, siteKey string) (SitePoolBalanceReport, error) {
	rep := SitePoolBalanceReport{
		SiteKey: siteKey, Pools: []SitePoolBalanceItem{},
	}
	if userId <= 0 || DB == nil {
		return rep, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return rep, err
	}
	now := GetDBTimestamp()
	q := DB.WithContext(ctx).Where("user_id = ? AND coding_enabled = ? AND status = ? AND end_time > ?", userId, true, "active", now)
	if strings.TrimSpace(siteKey) != "" {
		q = q.Where("site_key = ?", siteKey)
	} else {
		q = q.Where("site_key <> ''")
	}
	var subs []UserSubscription
	if err := q.Order("end_time asc, id asc").Find(&subs).Error; err != nil {
		return rep, err
	}
	if len(subs) == 0 {
		if sk := strings.TrimSpace(siteKey); sk != "" {
			rep.QuotaPerCredit = siteQuotaPerCreditForPlan(sk)
		}
		return rep, nil
	}
	// Filter to personal non-team pools (team seats have their own budget accounting)
	personal := make([]UserSubscription, 0, len(subs))
	for _, s := range subs {
		if s.CodingTeamSeats == 0 {
			personal = append(personal, s)
		}
	}
	if len(personal) == 0 {
		return rep, nil
	}
	kinds := PoolKindsForUserSubscriptions(personal)

	// Plan titles in one batch query
	planIds := make([]int, 0, len(personal))
	for _, s := range personal {
		if s.PlanId > 0 {
			planIds = append(planIds, s.PlanId)
		}
	}
	titles := map[int]string{}
	if len(planIds) > 0 {
		var plans []SubscriptionPlan
		if err := DB.WithContext(ctx).Select("id", "title").Where("id IN ?", compactUniqueInts(planIds)).Find(&plans).Error; err == nil {
			for _, p := range plans {
				titles[p.Id] = p.Title
			}
		}
	}

	// Recent per-pool consumption over last SitePoolStatsWindowDays from consume/refund logs (respects cross-pool routing
	// since logs record coding_subscription_id = actual pool charged).
	recentBySub := map[int]int64{}
	recentBySub = queryPoolRecentConsumed(ctx, personal, now, SitePoolStatsWindowDays)

	items := make([]SitePoolBalanceItem, 0, len(personal))
	rep.QuotaPerCredit = siteQuotaPerCreditForPlan(siteKey)
	for _, s := range personal {
		kind := kinds[s.Id]
		if kind == "" {
			kind = CreditPoolKindTopup
		}
		qCredit := s.QuotaPerCredit
		if qCredit <= 0 {
			qCredit = siteQuotaPerCreditForPlan(s.SiteKey)
		}
		if rep.QuotaPerCredit <= 0 && s.SiteKey == siteKey {
			rep.QuotaPerCredit = qCredit
		}
		rem := max(s.AmountTotal-s.AmountUsed, 0)
		pct := float64(0)
		if s.AmountTotal > 0 {
			pct = float64(s.AmountUsed) * 100 / float64(s.AmountTotal)
			if pct > 100 {
				pct = 100
			}
		}
		remSec := s.EndTime - now
		daysRem := int64(0)
		if remSec > 0 {
			daysRem = (remSec + 86399) / 86400
		}
		expiringSoon := s.EndTime <= now+SitePoolExpiringSoonWindowSeconds
		expSoonQuota := int64(0)
		if expiringSoon && rem > 0 {
			expSoonQuota = rem
		}
		recentConsumed := max(recentBySub[s.Id], 0)
		// Estimate daily average over recent window, capped to the pool's elapsed days so brand-new pools
		// with heavy day-1 usage don't get a near-zero runway estimate.
		windowDays := SitePoolStatsWindowDays
		elapsedDays := max((now-s.StartTime+86399)/86400, 1)
		denom := int64(windowDays)
		if elapsedDays < denom {
			denom = elapsedDays
		}
		dailyAvg := int64(0)
		if denom > 0 && recentConsumed > 0 {
			dailyAvg = (recentConsumed + denom - 1) / denom
		}
		estDaysLeft := int64(0)
		if dailyAvg > 0 {
			estDaysLeft = rem / dailyAvg
		}
		items = append(items, SitePoolBalanceItem{
			SubscriptionId:    s.Id,
			PlanId:            s.PlanId,
			PlanTitle:         titles[s.PlanId],
			PoolKind:          kind,
			QuotaPerCredit:    qCredit,
			AmountTotal:       s.AmountTotal,
			AmountUsed:        s.AmountUsed,
			Remaining:         rem,
			PercentUsed:       pct,
			StartTime:         s.StartTime,
			EndTime:           s.EndTime,
			DaysRemaining:     daysRem,
			ExpiringSoon:      expiringSoon && rem > 0,
			ExpiringSoonQuota: expSoonQuota,
			RecentConsumed:    recentConsumed,
			RecentWindowDays:  int(min(denom, int64(windowDays))),
			DailyAvg:          dailyAvg,
			EstimatedDaysLeft: estDaysLeft,
			PriorityRank:      CreditPoolKindPriority(kind) + 1,
		})
	}
	// Sort by deduction order: monthly -> yearly -> topup, then earliest expiry
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].PriorityRank != items[j].PriorityRank {
			return items[i].PriorityRank < items[j].PriorityRank
		}
		return items[i].EndTime < items[j].EndTime
	})
	for _, it := range items {
		rep.TotalAmount += it.AmountTotal
		rep.TotalUsed += it.AmountUsed
		rep.TotalRemaining += it.Remaining
		switch it.PoolKind {
		case CreditPoolKindSubscription:
			rep.SubscriptionRemaining += it.Remaining
		case CreditPoolKindYearly:
			rep.YearlyRemaining += it.Remaining
		default:
			rep.TopupRemaining += it.Remaining
		}
		rep.ExpiringSoonQuota += it.ExpiringSoonQuota
		rep.RecentDailyAvg += it.DailyAvg
		if it.Remaining > 0 && (rep.NextExpiryAt == 0 || it.EndTime < rep.NextExpiryAt) {
			rep.NextExpiryAt = it.EndTime
		}
		if it.ExpiringSoon && it.ExpiringSoonQuota > 0 {
			d := (it.EndTime - now + 86399) / 86400
			if rep.ExpiringSoonDays == 0 || d < rep.ExpiringSoonDays {
				rep.ExpiringSoonDays = max(d, 1)
			}
		}
	}
	rep.Pools = items
	return rep, nil
}

// queryPoolRecentConsumed sums net consumed quota per pool (coding_subscription_id) over the last `days` days
// from the log database. Uses a single grouped query and caps by sub.AmountUsed so stale pre-merge logs don't overcount.
func queryPoolRecentConsumed(ctx context.Context, subs []UserSubscription, now int64, days int) map[int]int64 {
	out := map[int]int64{}
	if len(subs) == 0 || LOG_DB == nil {
		return out
	}
	ids := make([]int, 0, len(subs))
	for _, s := range subs {
		ids = append(ids, s.Id)
	}
	since := now - int64(days)*86400
	type row struct {
		SubId    int   `gorm:"column:sid"`
		Consumed int64 `gorm:"column:consumed"`
	}
	var rows []row
	err := LOG_DB.WithContext(ctx).Table(logQueryTable()).
		Select("coding_subscription_id AS sid, (COALESCE(sum(CASE WHEN type = ? THEN quota ELSE 0 END), 0) - COALESCE(sum(CASE WHEN type = ? THEN quota ELSE 0 END), 0)) AS consumed", LogTypeConsume, LogTypeRefund).
		Where("user_id = ? AND type IN ? AND coding_subscription_id IN ? AND created_at >= ? AND created_at < ?",
			subs[0].UserId, []int{LogTypeConsume, LogTypeRefund}, ids, since, now).
		Group("coding_subscription_id").Scan(&rows).Error
	if err != nil {
		return out
	}
	capById := map[int]int64{}
	for _, s := range subs {
		capById[s.Id] = max(s.AmountUsed, 0)
	}
	for _, r := range rows {
		c := max(r.Consumed, 0)
		if cap, ok := capById[r.SubId]; ok && c > cap {
			c = cap
		}
		out[r.SubId] = c
	}
	return out
}

// SitePoolExpiryCandidate is a pool due for an expiry reminder notification.
type SitePoolExpiryCandidate struct {
	Sub        UserSubscription
	PoolKind   string
	Stage      int   // days-remaining tier: 7 or 1
	RemQuota   int64 // remaining quota of this pool
}

// PoolLowBalanceItem is a site pool crossing (or already below) its low-balance threshold.
type PoolLowBalanceItem struct {
	Sub       UserSubscription
	PoolKind  string
	RemQuota  int64
}

// SitePoolLowBalanceRatio returns the fraction of AmountTotal below which a pool is considered low balance (default 10%).
func SitePoolLowBalanceRatio() float64 { return 0.10 }

// SweepSitePoolLowBalanceLatches claims pools whose remaining ratio dropped below ratio and returns those newly
// crossing (latch flips false -> true). Also clears latches for pools whose remaining recovered >= ratio (recharge).
func SweepSitePoolLowBalanceLatches(ctx context.Context, ratio float64, limit int) ([]PoolLowBalanceItem, error) {
	if ratio <= 0 || limit <= 0 || DB == nil {
		return nil, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return nil, err
	}
	now := GetDBTimestamp()
	// Release latch for pools that recovered above threshold (via top-up merge, refund or admin adjustment).
	_ = DB.WithContext(ctx).Exec(`
		UPDATE apiduo_site_subscription_pool_meta SET low_balance_reminded = 0, updated_at = ?
		WHERE user_subscription_id IN (
			SELECT id FROM (SELECT us.id FROM user_subscriptions us
				JOIN apiduo_site_subscription_pool_meta m ON m.user_subscription_id = us.id
				WHERE us.status = 'active' AND us.end_time > ? AND us.amount_total > 0
				AND us.amount_total - us.amount_used >= ? * us.amount_total AND m.low_balance_reminded = 1 LIMIT ?) t
		)`, common.GetTimestamp(), now, ratio, limit).Error

	var candidates []UserSubscription
	if err := DB.WithContext(ctx).
		Where("site_key <> '' AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0",
			true, "active", now).
		Where("amount_total - amount_used < ? * amount_total", ratio).
		Order("end_time asc").Limit(limit).Find(&candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	kinds := PoolKindsForUserSubscriptions(candidates)
	out := []PoolLowBalanceItem{}
	for _, s := range candidates {
		if ctx.Err() != nil {
			break
		}
		kind := kinds[s.Id]
		if kind != CreditPoolKindSubscription && kind != CreditPoolKindYearly && kind != CreditPoolKindTopup {
			continue
		}
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			if locked.AmountTotal <= 0 || float64(locked.AmountTotal-locked.AmountUsed) >= ratio*float64(locked.AmountTotal) {
				return nil
			}
			// Atomically flip latch false -> true so only ONE instance gets to notify.
			res := tx.Model(&SiteSubscriptionPoolMeta{}).
				Where("user_subscription_id = ? AND low_balance_reminded = ?", s.Id, false).
				Updates(map[string]any{"low_balance_reminded": true, "updated_at": common.GetTimestamp()})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				// No meta row yet -> create with latch=true
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId: s.Id, SiteKey: s.SiteKey, PoolKind: kind,
					LowBalanceReminded: true, UpdatedAt: common.GetTimestamp(),
				})
				if cr.Error != nil {
					return cr.Error
				}
				if cr.RowsAffected == 0 {
					return nil
				}
			}
			s = locked
			claimed = true
			return nil
		})
		if err == nil && claimed {
			out = append(out, PoolLowBalanceItem{Sub: s, PoolKind: kind, RemQuota: max(s.AmountTotal-s.AmountUsed, 0)})
		}
	}
	return out, nil
}

// ClaimDueSitePoolExpiryReminders atomically claims pools whose end_time is within `days` days and have
// remaining balance > 0, deduplicating per (pool, end_time, stage). Claiming writes the reminder stage in the
// same transaction, so concurrent instances never double-send. Renewals/recharges that extend end_time reset
// expiry_remind_end_time automatically (mismatch with meta.expiry_remind_end_time allows a fresh reminder cycle).
func ClaimDueSitePoolExpiryReminders(ctx context.Context, days int, limit int) ([]SitePoolExpiryCandidate, error) {
	if days <= 0 || limit <= 0 || DB == nil {
		return nil, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return nil, err
	}
	now := GetDBTimestamp()
	cutoff := now + int64(days)*86400
	lowerBound := now
	if days > 1 {
		// 7-day tier only applies while more than 24h remains; inside 24h only the 1-day urgent reminder fires.
		lowerBound = now + 86400
	}
	var candidates []UserSubscription
	if err := DB.WithContext(ctx).
		Where("site_key <> '' AND coding_enabled = ? AND status = ? AND end_time > ? AND end_time <= ? AND amount_total > amount_used AND coding_team_seats = 0",
			true, "active", lowerBound, cutoff).
		Order("end_time asc, id asc").Limit(limit).Find(&candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	// Scope to credit-type pools (subscription / yearly / topup all have credit packs behavior; non-credit currency
	// sites still use pool_kind meta if set — we only notify pools with entitlement_version >= 1 or meta kind).
	kinds := PoolKindsForUserSubscriptions(candidates)
	subIds := make([]int, 0, len(candidates))
	for _, s := range candidates {
		subIds = append(subIds, s.Id)
	}
	var metas []SiteSubscriptionPoolMeta
	_ = DB.WithContext(ctx).Where("user_subscription_id IN ?", subIds).Find(&metas).Error
	metaMap := map[int]SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}

	out := []SitePoolExpiryCandidate{}
	for _, s := range candidates {
		if ctx.Err() != nil {
			break
		}
		kind := kinds[s.Id]
		// Only site pool types participate in pool expiry reminders.
		if kind != CreditPoolKindSubscription && kind != CreditPoolKindYearly && kind != CreditPoolKindTopup {
			continue
		}
		m := metaMap[s.Id]
		// expiry_remind_stage stores bitmask: bit0 = 7-day sent, bit1 = 1-day sent for expiry_remind_end_time.
		mask := m.ExpiryRemindStage
		if m.ExpiryRemindEndTime != s.EndTime {
			mask = 0
		}
		needStageMask := 0
		if days <= 1 {
			needStageMask = 2 // bit1 = 1-day reminder
		} else {
			needStageMask = 1 // bit0 = 7-day reminder
		}
		if mask&needStageMask != 0 {
			continue
		}
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			lockedNow := time.Now().Unix()
			if locked.EndTime <= lockedNow || locked.AmountTotal <= locked.AmountUsed {
				return nil
			}
			if days <= 1 && locked.EndTime > lockedNow+86400 {
				return nil
			}
			if days > 1 && (locked.EndTime > lockedNow+int64(days)*86400 || locked.EndTime <= lockedNow+86400) {
				return nil
			}
			var mRow SiteSubscriptionPoolMeta
			err := tx.Where("user_subscription_id = ?", s.Id).First(&mRow).Error
			if err != nil {
				// No meta row yet: insert with the needed bit set (idempotent).
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId:  s.Id,
					SiteKey:             s.SiteKey,
					PoolKind:            kind,
					ExpiryRemindStage:   needStageMask,
					ExpiryRemindEndTime: locked.EndTime,
					UpdatedAt:           common.GetTimestamp(),
				})
				if cr.Error != nil {
					return cr.Error
				}
				if cr.RowsAffected == 0 {
					return nil
				}
			} else {
				curMask := mRow.ExpiryRemindStage
				if mRow.ExpiryRemindEndTime != locked.EndTime {
					curMask = 0
				}
				if curMask&needStageMask != 0 {
					return nil
				}
				curMask |= needStageMask
				if err := tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", s.Id).
					Updates(map[string]any{
						"expiry_remind_stage":    curMask,
						"expiry_remind_end_time": locked.EndTime,
						"updated_at":            common.GetTimestamp(),
					}).Error; err != nil {
					return err
				}
			}
			s = locked
			claimed = true
			return nil
		})
		if err == nil && claimed {
			out = append(out, SitePoolExpiryCandidate{Sub: s, PoolKind: kind, Stage: days, RemQuota: max(s.AmountTotal-s.AmountUsed, 0)})
		}
	}
	return out, nil
}

// ResetPoolExpiryReminderOnTopupTx resets expiry reminder bitmask when a pool's end_time is extended or its
// balance is replenished (called from MergeSiteEntitlementPoolTx on merge so a fresh end_time can remind anew).
func ResetPoolExpiryReminderOnTopupTx(tx *gorm.DB, subId int) {
	if tx == nil || subId <= 0 {
		return
	}
	if tx.Migrator().HasColumn("apiduo_site_subscription_pool_meta", "expiry_remind_stage") {
		_ = tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", subId).
			Updates(map[string]any{"expiry_remind_stage": 0, "expiry_remind_end_time": 0, "low_balance_reminded": false}).Error
	}
}

// SetCodingLogGroupColForTest syncs logGroupCol for isolated SQLite test databases (mirrors model/main.go).
func SetCodingLogGroupColForTest() error {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		logGroupCol = `"group"`
	default:
		logGroupCol = "`group`"
	}
	return nil
}
