package model

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Window mode values on subscription_plans / user_subscriptions (main-table scalar columns).
// Empty string means "not a site credit pool" (legacy main-site plans/subscriptions stay ”).
const (
	WindowModeExempt  = "exempt"  // pure credit balance pool: no 5h/7d rolling window throttle (uses CreditPackWindowQuotaSentinel)
	WindowModeRolling = "rolling" // reserved for future rolling-window credit pools (reads CodingWindow*Quota fields)
)

// EffectiveWindowLimits translates window_mode into the (shortQuota, longQuota) pair consumed by the
// existing admission / Gate Lua scripts. Lua stays untouched: exempt pools always emit the sentinel
// for BOTH limits (short < long would enable short-window checks in Lua; short == long == sentinel
// disables both windows without changing Gate admission into 0-quota 503s).
func EffectiveWindowLimits(sub *UserSubscription) (int64, int64) {
	if sub == nil {
		return 0, 0
	}
	if sub.WindowMode == WindowModeExempt {
		return CreditPackWindowQuotaSentinel, CreditPackWindowQuotaSentinel
	}
	return sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota
}

// SitePoolGrant records one immutable grant/merge/adjust event that lands credits onto a pool row.
// Unlike user_subscriptions (whose temporary row is deleted during MergeSiteEntitlementPoolTx),
// these rows are never merged or deleted by pool consolidation, preserving the exact order -> pool
// provenance and frozen purchase snapshot.
type SitePoolGrant struct {
	Id                  int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserSubscriptionId  int    `json:"user_subscription_id" gorm:"not null;index:idx_sp_grant_pool_time,priority:1"`
	UserId              int    `json:"user_id" gorm:"not null;index"`
	SiteKey             string `json:"site_key" gorm:"type:varchar(64);not null;default:''"`
	PoolKind            string `json:"pool_kind" gorm:"type:varchar(32);not null;default:''"`
	OrderId             int    `json:"order_id" gorm:"not null;default:0;index"`
	TradeNo             string `json:"trade_no" gorm:"type:varchar(255);not null;default:''"`
	PlanId              int    `json:"plan_id" gorm:"not null;default:0"`
	EventKind           string `json:"event_kind" gorm:"type:varchar(24);not null;default:''"` // 'purchase' | 'merge' | 'admin_adjust'
	EventKey            string `json:"event_key" gorm:"type:varchar(128);not null;uniqueIndex:uq_sp_grant_event"`
	RequestedDeltaQuota int64  `json:"requested_delta_quota" gorm:"not null;default:0"`
	DeltaQuota          int64  `json:"delta_quota" gorm:"not null;default:0"` // actual new_amount_total - prev_amount_total
	PrevAmountTotal     int64  `json:"prev_amount_total" gorm:"not null;default:0"`
	NewAmountTotal      int64  `json:"new_amount_total" gorm:"not null;default:0"`
	PrevEndTime         int64  `json:"prev_end_time" gorm:"not null;default:0"`
	NewEndTime          int64  `json:"new_end_time" gorm:"not null;default:0"`
	SnapshotJson        string `json:"snapshot_json" gorm:"type:text"`
	CreatedAt           int64  `json:"created_at" gorm:"not null;index:idx_sp_grant_pool_time,priority:2"`
}

func (SitePoolGrant) TableName() string { return "apiduo_site_pool_grants" }

var sitePoolMainSchemaMu sync.Mutex
var sitePoolMainSchemaReadyFor any

// ensureSitePoolMainSchema idempotently migrates the main-table pool_kind / window_mode columns,
// backfills them from pool_meta side tables (only rows still ”), creates the composite index
// and ensures apiduo_site_pool_grants exists. Safe to run at every startup.
func ensureSitePoolMainSchema() error {
	if DB == nil {
		return nil
	}
	sitePoolMainSchemaMu.Lock()
	defer sitePoolMainSchemaMu.Unlock()
	if sitePoolMainSchemaReadyFor == any(DB) {
		return nil
	}
	if err := ensureSitePoolMainSchemaOnce(); err != nil {
		return err
	}
	sitePoolMainSchemaReadyFor = any(DB)
	return nil
}

func ensureSitePoolMainSchemaOnce() error {
	m := DB.Migrator()
	if m.HasTable(&SubscriptionPlan{}) {
		for _, col := range []struct{ name, field string }{{"pool_kind", "PoolKind"}, {"window_mode", "WindowMode"}} {
			if !m.HasColumn(&SubscriptionPlan{}, col.name) {
				if err := m.AddColumn(&SubscriptionPlan{}, col.field); err != nil && !m.HasColumn(&SubscriptionPlan{}, col.name) {
					return err
				}
			}
		}
	}
	if m.HasTable(&UserSubscription{}) {
		for _, col := range []struct{ name, field string }{{"pool_kind", "PoolKind"}, {"window_mode", "WindowMode"}} {
			if !m.HasColumn(&UserSubscription{}, col.name) {
				if err := m.AddColumn(&UserSubscription{}, col.field); err != nil && !m.HasColumn(&UserSubscription{}, col.name) {
					return err
				}
			}
		}
	}
	if err := m.AutoMigrate(&SitePoolGrant{}); err != nil {
		return err
	}
	if err := backfillMainTablePoolKinds(); err != nil {
		return err
	}
	if m.HasTable(&UserSubscription{}) && m.HasColumn(&UserSubscription{}, "pool_kind") {
		name := "idx_us_site_pool_active"
		if !m.HasIndex(&UserSubscription{}, name) {
			table := clause.Table{Name: DB.NamingStrategy.TableName("UserSubscription")}
			if err := DB.Exec("CREATE INDEX "+name+" ON ? (user_id, site_key, pool_kind, status, end_time)", table).Error; err != nil && !m.HasIndex(&UserSubscription{}, name) {
				return err
			}
		}
	}
	return nil
}

// backfillMainTablePoolKinds copies pool_kind from side metadata tables onto main rows whose pool_kind
// is still ”. Only site rows (site_key <> ”) are backfilled; legacy main-site rows keep pool_kind=”
// and window_mode=” so all main-site logic is 100% unchanged.
func backfillMainTablePoolKinds() error {
	if DB.Migrator().HasTable(&SiteSubscriptionPoolMeta{}) && DB.Migrator().HasColumn(&UserSubscription{}, "pool_kind") {
		var after int
		for {
			var rows []SiteSubscriptionPoolMeta
			if err := DB.Select("user_subscription_id", "pool_kind").Where("user_subscription_id > ? AND pool_kind IN ?", after, []string{CreditPoolKindSubscription, CreditPoolKindYearly, CreditPoolKindTopup}).Order("user_subscription_id").Limit(500).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			byKind := map[string][]int{}
			for _, r := range rows {
				byKind[r.PoolKind] = append(byKind[r.PoolKind], r.UserSubscriptionId)
			}
			for kind, ids := range byKind {
				// Only update rows with site_key <> '' and pool_kind = '' so a concurrent writer's newer value is never overwritten.
				if err := DB.Model(&UserSubscription{}).Where("id IN ? AND site_key <> ? AND (pool_kind = '' OR pool_kind IS NULL)", ids, "").Updates(map[string]any{"pool_kind": kind, "window_mode": WindowModeExempt}).Error; err != nil {
					return err
				}
			}
			after = rows[len(rows)-1].UserSubscriptionId
			if len(rows) < 500 {
				break
			}
		}
	}
	if DB.Migrator().HasTable(&SitePlanPoolMeta{}) && DB.Migrator().HasColumn(&SubscriptionPlan{}, "pool_kind") {
		var after int
		for {
			var rows []SitePlanPoolMeta
			if err := DB.Select("plan_id", "pool_kind").Where("plan_id > ? AND pool_kind IN ?", after, []string{CreditPoolKindSubscription, CreditPoolKindYearly, CreditPoolKindTopup}).Order("plan_id").Limit(500).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			byKind := map[string][]int{}
			for _, r := range rows {
				byKind[r.PoolKind] = append(byKind[r.PoolKind], r.PlanId)
			}
			for kind, ids := range byKind {
				if err := DB.Model(&SubscriptionPlan{}).Where("id IN ? AND site_key <> ? AND (pool_kind = '' OR pool_kind IS NULL)", ids, "").Updates(map[string]any{"pool_kind": kind, "window_mode": WindowModeExempt}).Error; err != nil {
					return err
				}
			}
			after = rows[len(rows)-1].PlanId
			if len(rows) < 500 {
				break
			}
		}
	}
	return nil
}

func contextWithSitePoolOrder(tx *gorm.DB, orderId int, tradeNo string) *gorm.DB {
	if tx == nil || tx.Statement == nil || tx.Statement.Context == nil || orderId <= 0 {
		return tx
	}
	return tx.WithContext(context.WithValue(tx.Statement.Context, sitePoolOrderContextKey{}, struct {
		OrderId int
		TradeNo string
	}{OrderId: orderId, TradeNo: tradeNo}))
}

type sitePoolOrderContextKey struct{}

func sitePoolOrderFromTx(tx *gorm.DB) (int, string) {
	if tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
		return 0, ""
	}
	v, ok := tx.Statement.Context.Value(sitePoolOrderContextKey{}).(struct {
		OrderId int
		TradeNo string
	})
	if !ok {
		return 0, ""
	}
	return v.OrderId, v.TradeNo
}

func buildSitePoolGrantSnapshotJSON(sub *UserSubscription, poolKind string) string {
	if sub == nil {
		return "{}"
	}
	payload := map[string]any{
		"pool_kind":        poolKind,
		"window_mode":      WindowModeExempt,
		"quota_per_credit": sub.QuotaPerCredit,
		"model_rates":      json.RawMessage(nonEmptyJSONArrayOrObject(sub.CodingModelRates)),
		"frozen_at":        time.Now().Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func nonEmptyJSONArrayOrObject(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !json.Valid([]byte(s)) {
		return "[]"
	}
	return s
}

func insertSitePoolGrantTx(tx *gorm.DB, row *SitePoolGrant) error {
	if tx == nil || row == nil || row.EventKey == "" {
		return nil
	}
	if !tx.Migrator().HasTable(&SitePoolGrant{}) {
		return nil
	}
	if row.PoolKind != "" && !IsValidCreditPoolKind(row.PoolKind) {
		return nil
	}
	if row.PoolKind == "" {
		row.PoolKind = CreditPoolKindTopup
	}
	if row.CreatedAt == 0 {
		row.CreatedAt = time.Now().Unix()
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_key"}},
		DoNothing: true,
	}).Create(row).Error
}
