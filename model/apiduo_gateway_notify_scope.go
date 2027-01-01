package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TokenPlanNotifySiteKey is a notification-only site_key for static Token Plan facade subscriptions
// (user_subscriptions.site_key = ”, coding_enabled = true). It never claims plans, never changes
// user_subscriptions.site_key, and never converts window-based subscriptions into credit pools.
const TokenPlanNotifySiteKey = "tokenplan"

func IsTokenPlanNotifyScope(siteKey string) bool {
	return strings.EqualFold(strings.TrimSpace(siteKey), TokenPlanNotifySiteKey)
}

// NormalizeNotifyScopeSiteKey canonicalizes gateway-surface notification scope keys so that
// DB reads/writes for site notify configs, user remind preferences and reminder claims never split
// across casing variants (e.g. "TokenPlan" vs "tokenplan") on case-sensitive collations.
func NormalizeNotifyScopeSiteKey(siteKey string) string {
	scope := strings.TrimSpace(siteKey)
	if IsTokenPlanNotifyScope(scope) {
		return TokenPlanNotifySiteKey
	}
	return scope
}

// ErrTokenPlanNotifyOnly is returned when a caller attempts to create, draft, publish or bind
// plans on the reserved Token Plan notification-only scope key.
var ErrTokenPlanNotifyOnly = errors.New("Token Plan gateway surface only supports notification configuration (notify-config / remind endpoints); plans and billing mode cannot be bound by a site profile")

// defaultGatewaySurfaceNotifyConfig disables scheduled reminders by default for the static Token Plan
// facade so an upgrade never silently starts messaging existing subscribers. Operators enable it
// explicitly in Site Matrix -> Notification Config.
func defaultGatewaySurfaceNotifyConfig(siteKey string) *SiteNotifyConfig {
	cfg := defaultSiteNotifyConfig(siteKey)
	cfg.Enabled = false
	return cfg
}

// notifyScopeSiteFilter restricts UserSubscription queries to the subscriptions belonging to a notify scope.
// Real sites match site_key = scope; Token Plan facade scope matches site_key = ” AND coding_enabled = true
// AND status = active (expiry/limit filters are appended by callers).
func notifyScopeSiteFilter(siteKey string) func(*gorm.DB) *gorm.DB {
	scope := strings.TrimSpace(siteKey)
	return func(db *gorm.DB) *gorm.DB {
		if IsTokenPlanNotifyScope(scope) {
			return db.Where("site_key = ? AND coding_enabled = ?", "", true)
		}
		return db.Where("site_key = ?", scope)
	}
}

// notifyScopeMetaSiteKey returns the value stored in apiduo_site_subscription_pool_meta.site_key.
// For Token Plan facade scope, store the logical scope key ("tokenplan") instead of the empty column value
// so meta rows are self-describing and isolated from real credit-site meta.
func notifyScopeMetaSiteKey(siteKey string) string {
	if IsTokenPlanNotifyScope(siteKey) {
		return TokenPlanNotifySiteKey
	}
	return siteKey
}

// normalizeScopePoolKind resolves a display/bucket pool kind without collapsing non-pool subscriptions to "topup".
func normalizeScopePoolKind(s UserSubscription, resolved string) string {
	if strings.TrimSpace(resolved) != "" {
		return resolved
	}
	// Legacy window subscription (site_key='' or entitlement_version=0): label as subscription cycle.
	return CreditPoolKindSubscription
}

// ListNotifySiteSummaries returns read-only gateway-surface notification entries to append to the
// Site Matrix admin list. They do NOT exist in apiduo_site_profiles and cannot be drafted/published.
func ListNotifySiteSummaries() []map[string]any {
	now := common.GetTimestamp()
	return []map[string]any{
		{
			"id":               0,
			"site_key":         TokenPlanNotifySiteKey,
			"enabled":          true,
			"kind":             "gateway_surface",
			"notify_only":      true,
			"lock_revision":    0,
			"live_version":     0,
			"live_revision_id": 0,
			"draft": SiteProfileDoc{
				SiteKey:     TokenPlanNotifySiteKey,
				Ecosystem:   EcosystemGenericOpenAI,
				TemplateKey: SiteTemplateCodingClassic,
				Surface:     common.SurfaceCoding,
				Brand: SiteBrandConfig{
					SiteName:   "Token Plan",
					BrandShort: "TP",
				},
				Hosts:     tokenPlanFacadeHosts(),
				Unit:      SiteUnitConfig{Kind: "currency", UnitLabel: "额度"},
				Auth:      SiteAuthConfig{AuthMethods: []string{"password"}},
				PlanIDs:   []int{},
				Models:    []SiteModelRate{},
				UpdatedAt: now,
			},
			"published_doc": nil,
			"updated_at":    now,
			"created_at":    now,
		},
	}
}

func tokenPlanFacadeHosts() []string {
	hosts, err := common.ApiduoCodingHosts()
	if err != nil || len(hosts) == 0 {
		return []string{"tokenplan.apiduo.cn"}
	}
	out := make([]string, 0, len(hosts))
	for h := range hosts {
		if h != "" {
			out = append(out, h)
		}
	}
	return out
}

// ScopeClaimSitePoolExpiryAlerts wraps ClaimSitePoolExpiryAlertsForSite for real sites and dispatches the
// Token Plan notification scope to a query over site_key = ” window subscriptions.
func ScopeClaimSitePoolExpiryAlerts(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]SitePoolExpiryAlert, error) {
	if IsTokenPlanNotifyScope(siteKey) {
		return claimScopeExpiryAlerts(ctx, TokenPlanNotifySiteKey, cfg, limit)
	}
	return ClaimSitePoolExpiryAlertsForSite(ctx, siteKey, cfg, limit)
}

func claimScopeExpiryAlerts(ctx context.Context, scope string, cfg *SiteNotifyConfig, limit int) ([]SitePoolExpiryAlert, error) {
	out := []SitePoolExpiryAlert{}
	if cfg == nil || !cfg.Enabled || scope == "" || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	thresholds := ParseExpiryDaysList(cfg.ExpiryDaysJSON)
	if len(thresholds) == 0 {
		return out, nil
	}
	maxDays := thresholds[0]
	now := GetDBTimestamp()
	cutoff := now + int64(maxDays)*86400
	var pools []UserSubscription
	if err := DB.WithContext(ctx).
		Scopes(notifyScopeSiteFilter(scope)).
		Where("status = ? AND end_time > ? AND end_time <= ? AND amount_total > amount_used AND coding_team_seats = 0", "active", now, cutoff).
		Order("end_time asc, id asc").Limit(limit * 2).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	ids := make([]int, 0, len(pools))
	for _, s := range pools {
		ids = append(ids, s.Id)
	}
	var metas []SiteSubscriptionPoolMeta
	_ = DB.WithContext(ctx).Where("user_subscription_id IN ?", ids).Find(&metas).Error
	metaMap := map[int]SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}
	disabledUsers := UserRemindDisabledSet(scope, userIDsOfSubs(pools))

	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] {
			continue
		}
		kind := normalizeScopePoolKind(s, kinds[s.Id])
		m := metaMap[s.Id]
		mask := sitePoolEffectiveRemindMask(m, s.EndTime)
		pickDays, bestBit := pickSitePoolExpiryThreshold(thresholds, s.EndTime, now, mask)
		if pickDays <= 0 || bestBit == 0 {
			continue
		}
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			lNow := time.Now().Unix()
			if locked.EndTime <= lNow || locked.AmountTotal <= locked.AmountUsed {
				return nil
			}
			lMask := 0
			var mRow SiteSubscriptionPoolMeta
			err := tx.Where("user_subscription_id = ?", s.Id).First(&mRow).Error
			if err == nil {
				lMask = sitePoolEffectiveRemindMask(mRow, locked.EndTime)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			chosenDays, chosenBit := pickSitePoolExpiryThreshold(thresholds, locked.EndTime, lNow, lMask)
			if chosenBit == 0 {
				return nil
			}
			newMask := lMask | chosenBit
			nowUnix := common.GetTimestamp()
			if mRow.UserSubscriptionId == 0 {
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId:  locked.Id,
					SiteKey:             notifyScopeMetaSiteKey(scope),
					PoolKind:            normalizeMetaPoolKind(mRow, kind),
					ExpiryRemindStage:   newMask,
					ExpiryRemindEndTime: locked.EndTime,
					UpdatedAt:           nowUnix,
				})
				if cr.Error != nil || cr.RowsAffected == 0 {
					return cr.Error
				}
			} else {
				if uErr := tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", s.Id).
					Updates(map[string]any{
						"expiry_remind_stage":    newMask,
						"expiry_remind_end_time": locked.EndTime,
						"updated_at":             nowUnix,
					}).Error; uErr != nil {
					return uErr
				}
			}
			pickDays = chosenDays
			s = locked
			claimed = true
			return nil
		})
		if err == nil && claimed {
			out = append(out, SitePoolExpiryAlert{Sub: s, PoolKind: kind, Days: pickDays, RemQuota: max(s.AmountTotal-s.AmountUsed, 0)})
		}
	}
	return out, nil
}

func normalizeMetaPoolKind(m SiteSubscriptionPoolMeta, fallback string) string {
	if strings.TrimSpace(m.PoolKind) != "" {
		return m.PoolKind
	}
	return fallback
}

// ScopeClaimSitePoolLowBalanceAlerts wraps ClaimSitePoolLowBalanceAlertsForSite for real sites and evaluates
// low-balance reminders for the Token Plan window-subscription scope.
func ScopeClaimSitePoolLowBalanceAlerts(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]PoolLowBalanceItem, error) {
	if !IsTokenPlanNotifyScope(siteKey) {
		return ClaimSitePoolLowBalanceAlertsForSite(ctx, siteKey, cfg, limit)
	}
	scope := TokenPlanNotifySiteKey
	out := []PoolLowBalanceItem{}
	if cfg == nil || !cfg.Enabled || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	ratio := siteNotifyLowBalanceRatio(cfg)
	now := GetDBTimestamp()
	// Rearm reminder latch once balance recovers above threshold
	_ = DB.WithContext(ctx).Exec(`
		UPDATE apiduo_site_subscription_pool_meta SET low_balance_reminded = 0, updated_at = ?
		WHERE user_subscription_id IN (
			SELECT id FROM (SELECT us.id FROM user_subscriptions us
				JOIN apiduo_site_subscription_pool_meta m ON m.user_subscription_id = us.id
				WHERE us.site_key = '' AND us.coding_enabled = 1 AND us.status = 'active' AND us.end_time > ? AND us.amount_total > 0
				AND us.amount_total - us.amount_used >= ? * us.amount_total AND m.low_balance_reminded = 1 LIMIT ?) t
		)`, common.GetTimestamp(), now, ratio, limit).Error

	var pools []UserSubscription
	if err := DB.WithContext(ctx).
		Scopes(notifyScopeSiteFilter(scope)).
		Where("status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0", "active", now).
		Where("amount_total - amount_used < ? * amount_total", ratio).
		Order("end_time asc").Limit(limit).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	disabledUsers := UserRemindDisabledSet(scope, userIDsOfSubs(pools))
	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] {
			continue
		}
		kind := normalizeScopePoolKind(s, kinds[s.Id])
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			if locked.AmountTotal <= 0 || float64(locked.AmountTotal-locked.AmountUsed) >= ratio*float64(locked.AmountTotal) {
				return nil
			}
			var mRow SiteSubscriptionPoolMeta
			qErr := tx.Where("user_subscription_id = ?", s.Id).First(&mRow).Error
			nowU := common.GetTimestamp()
			if qErr == gorm.ErrRecordNotFound {
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId: locked.Id, SiteKey: notifyScopeMetaSiteKey(scope), PoolKind: kind,
					LowBalanceReminded: true, UpdatedAt: nowU,
				})
				if cr.Error != nil || cr.RowsAffected == 0 {
					return cr.Error
				}
			} else if qErr != nil {
				return qErr
			} else if !mRow.LowBalanceReminded {
				if uErr := tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", s.Id).
					Updates(map[string]any{"low_balance_reminded": true, "updated_at": nowU}).Error; uErr != nil {
					return uErr
				}
			} else {
				return nil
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

// ScopePreviewSitePoolReminders evaluates reminder rules without mutating latches.
func ScopePreviewSitePoolReminders(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]SitePoolRemindPreviewItem, error) {
	if !IsTokenPlanNotifyScope(siteKey) {
		return PreviewSitePoolRemindersForSite(ctx, siteKey, cfg, limit)
	}
	scope := TokenPlanNotifySiteKey
	out := []SitePoolRemindPreviewItem{}
	if cfg == nil || !cfg.Enabled || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	now := GetDBTimestamp()
	thresholds := ParseExpiryDaysList(cfg.ExpiryDaysJSON)
	maxDays := 0
	if len(thresholds) > 0 {
		maxDays = thresholds[0]
	}
	ratio := siteNotifyLowBalanceRatio(cfg)

	query := DB.WithContext(ctx).
		Scopes(notifyScopeSiteFilter(scope)).
		Where("status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0", "active", now)
	if maxDays > 0 {
		query = query.Where("end_time <= ? OR amount_total - amount_used < ? * amount_total", now+int64(maxDays)*86400, ratio)
	} else {
		query = query.Where("amount_total - amount_used < ? * amount_total", ratio)
	}
	var pools []UserSubscription
	if err := query.Order("end_time asc, id asc").Limit(limit * 4).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	ids := make([]int, 0, len(pools))
	for _, s := range pools {
		ids = append(ids, s.Id)
	}
	var metas []SiteSubscriptionPoolMeta
	if err := DB.WithContext(ctx).Where("user_subscription_id IN ?", ids).Find(&metas).Error; err != nil {
		return out, err
	}
	metaMap := map[int]SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}
	disabledUsers := UserRemindDisabledSet(scope, userIDsOfSubs(pools))

	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] || s.AmountTotal <= s.AmountUsed {
			continue
		}
		kind := normalizeScopePoolKind(s, kinds[s.Id])
		m := metaMap[s.Id]
		rem := max(s.AmountTotal-s.AmountUsed, 0)
		if len(thresholds) > 0 {
			mask := sitePoolEffectiveRemindMask(m, s.EndTime)
			if days, bit := pickSitePoolExpiryThreshold(thresholds, s.EndTime, now, mask); days > 0 && bit > 0 {
				out = append(out, SitePoolRemindPreviewItem{
					Sub: s, PoolKind: kind, Kind: "expiry",
					Stage: fmt.Sprintf("expiry_%dd", days), Days: days, Bit: bit, RemQuota: rem,
				})
			}
		}
		if len(out) >= limit {
			break
		}
		if !m.LowBalanceReminded && float64(rem) < ratio*float64(s.AmountTotal) {
			out = append(out, SitePoolRemindPreviewItem{
				Sub: s, PoolKind: kind, Kind: "low_balance", Stage: "low_balance", RemQuota: rem,
			})
		}
	}
	return out, nil
}
