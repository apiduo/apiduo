package model

import (
	// APIDUO:subscription-refund:BEGIN
	"math"
	// APIDUO:subscription-refund:END
	// APIDUO:wallet-sync:BEGIN
	"context"
	// APIDUO:wallet-sync:END
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/samber/hot"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Subscription duration units
const (
	SubscriptionDurationYear   = "year"
	SubscriptionDurationMonth  = "month"
	SubscriptionDurationDay    = "day"
	SubscriptionDurationHour   = "hour"
	SubscriptionDurationCustom = "custom"
)

// Subscription quota reset period
const (
	SubscriptionResetNever   = "never"
	SubscriptionResetDaily   = "daily"
	SubscriptionResetWeekly  = "weekly"
	SubscriptionResetMonthly = "monthly"
	SubscriptionResetCustom  = "custom"
)

var (
	ErrSubscriptionOrderNotFound      = errors.New("subscription order not found")
	ErrSubscriptionOrderStatusInvalid = errors.New("subscription order status invalid")
)

const (
	subscriptionPlanCacheNamespace     = "new-api:subscription_plan:v1"
	subscriptionPlanInfoCacheNamespace = "new-api:subscription_plan_info:v1"
)

var (
	subscriptionPlanCacheOnce     sync.Once
	subscriptionPlanInfoCacheOnce sync.Once

	subscriptionPlanCache     *cachex.HybridCache[SubscriptionPlan]
	subscriptionPlanInfoCache *cachex.HybridCache[SubscriptionPlanInfo]
)

func subscriptionPlanCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_TTL", 300)
	if ttlSeconds <= 0 {
		ttlSeconds = 300
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanInfoCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_TTL", 120)
	if ttlSeconds <= 0 {
		ttlSeconds = 120
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_CAP", 5000)
	if capacity <= 0 {
		capacity = 5000
	}
	return capacity
}

func subscriptionPlanInfoCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_CAP", 10000)
	if capacity <= 0 {
		capacity = 10000
	}
	return capacity
}

func getSubscriptionPlanCache() *cachex.HybridCache[SubscriptionPlan] {
	subscriptionPlanCacheOnce.Do(func() {
		ttl := subscriptionPlanCacheTTL()
		subscriptionPlanCache = cachex.NewHybridCache[SubscriptionPlan](cachex.HybridCacheConfig[SubscriptionPlan]{
			Namespace: cachex.Namespace(subscriptionPlanCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlan]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlan] {
				return hot.NewHotCache[string, SubscriptionPlan](hot.LRU, subscriptionPlanCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanCache
}

func getSubscriptionPlanInfoCache() *cachex.HybridCache[SubscriptionPlanInfo] {
	subscriptionPlanInfoCacheOnce.Do(func() {
		ttl := subscriptionPlanInfoCacheTTL()
		subscriptionPlanInfoCache = cachex.NewHybridCache[SubscriptionPlanInfo](cachex.HybridCacheConfig[SubscriptionPlanInfo]{
			Namespace: cachex.Namespace(subscriptionPlanInfoCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlanInfo]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlanInfo] {
				return hot.NewHotCache[string, SubscriptionPlanInfo](hot.LRU, subscriptionPlanInfoCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanInfoCache
}

func subscriptionPlanCacheKey(id int) string {
	if id <= 0 {
		return ""
	}
	return strconv.Itoa(id)
}

// InvalidateSubscriptionPlanCache drops a plan written on this node from the
// cache and tells the other nodes to drop their copies.
func InvalidateSubscriptionPlanCache(planId int) {
	if planId <= 0 {
		return
	}
	cache := getSubscriptionPlanCache()
	_, _ = cache.DeleteMany([]string{subscriptionPlanCacheKey(planId)})
	infoCache := getSubscriptionPlanInfoCache()
	_ = infoCache.Purge()
	BumpSyncTopic(SyncTopicSubscriptionPlans)
}

// PurgeSubscriptionPlanCache drops every cached plan, so the next reads load
// them from the database.
func PurgeSubscriptionPlanCache() error {
	if err := getSubscriptionPlanCache().Purge(); err != nil {
		return err
	}
	return getSubscriptionPlanInfoCache().Purge()
}

// Subscription plan
type SubscriptionPlan struct {
	Id int `json:"id"`

	Title    string `json:"title" gorm:"type:varchar(128);not null"`
	Subtitle string `json:"subtitle" gorm:"type:varchar(255);default:''"`

	// Display money amount (follow existing code style: float64 for money)
	PriceAmount float64 `json:"price_amount" gorm:"type:decimal(10,6);not null;default:0"`
	Currency    string  `json:"currency" gorm:"type:varchar(8);not null;default:'USD'"`

	DurationUnit  string `json:"duration_unit" gorm:"type:varchar(16);not null;default:'month'"`
	DurationValue int    `json:"duration_value" gorm:"type:int;not null;default:1"`
	CustomSeconds int64  `json:"custom_seconds" gorm:"type:bigint;not null;default:0"`

	Enabled   bool `json:"enabled" gorm:"default:true"`
	SortOrder int  `json:"sort_order" gorm:"type:int;default:0"`

	AllowBalancePay *bool `json:"allow_balance_pay"`

	// Allow falling back to wallet balance after subscription quota is exhausted (empty = true)
	AllowWalletOverflow *bool `json:"allow_wallet_overflow"`

	StripePriceId         string `json:"stripe_price_id" gorm:"type:varchar(128);default:''"`
	CreemProductId        string `json:"creem_product_id" gorm:"type:varchar(128);default:''"`
	WaffoPancakeProductId string `json:"waffo_pancake_product_id" gorm:"type:varchar(128);default:''"`

	// Max purchases per user (0 = unlimited)
	MaxPurchasePerUser int `json:"max_purchase_per_user" gorm:"type:int;default:0"`

	// Upgrade user group after purchase (empty = no change)
	UpgradeGroup string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`

	// Downgrade user group on expiry (empty = revert to the group held before purchase)
	DowngradeGroup string `json:"downgrade_group" gorm:"type:varchar(64);default:''"`

	// Total quota (amount in quota units, 0 = unlimited)
	TotalAmount int64 `json:"total_amount" gorm:"type:bigint;not null;default:0"`

	// Quota reset period for plan
	QuotaResetPeriod        string `json:"quota_reset_period" gorm:"type:varchar(16);default:'never'"`
	QuotaResetCustomSeconds int64  `json:"quota_reset_custom_seconds" gorm:"type:bigint;default:0"`

	// APIDUO:coding-plan:BEGIN
	// Coding Plan 配置。CodingEnabled=false 时以下字段全部保持零值，
	// 预扣与展示与普通订阅完全一致（关闭态兼容）。列表列存 JSON 文本。
	CodingEnabled              bool   `json:"coding_enabled" gorm:"default:false"`
	CodingProtocols            string `json:"coding_protocols" gorm:"type:text"`
	CodingModelPrefixes        string `json:"coding_model_prefixes" gorm:"type:text"`
	CodingWindow5hQuota        int64  `json:"coding_window_5h_quota" gorm:"column:coding_window_5h_quota;type:bigint;not null;default:0"`
	CodingWindowWeekQuota      int64  `json:"coding_window_week_quota" gorm:"type:bigint;not null;default:0"`
	CodingConcurrencyLimit     int    `json:"coding_concurrency_limit" gorm:"type:int;not null;default:0"`
	CodingTokenLimit           int    `json:"coding_token_limit" gorm:"type:int;not null;default:0"`
	CodingTeamSeats            int    `json:"coding_team_seats" gorm:"type:int;not null;default:0"`
	CodingSeatTokenLimit       int    `json:"coding_seat_token_limit" gorm:"type:int;not null;default:0"`
	CodingSeatConcurrencyLimit int    `json:"coding_seat_concurrency_limit" gorm:"type:int;not null;default:0"`
	// 每分钟请求上限（滑动 60 秒窗口），0 表示不限制。
	CodingRPMLimit int `json:"coding_rpm_limit" gorm:"column:coding_rpm_limit;type:int;not null;default:0"`
	// 两个滚动窗口的时长（秒）；0 表示默认 5h / 7d。配额列名沿用历史 5h/week，指短窗与长窗两个槽位。
	CodingWindowShortSeconds int64 `json:"coding_window_short_seconds" gorm:"type:bigint;not null;default:0"`
	CodingWindowLongSeconds  int64 `json:"coding_window_long_seconds" gorm:"type:bigint;not null;default:0"`
	// 每次购买随订阅附带的窗口用量重置次数。
	CodingResetLimit int `json:"coding_reset_limit" gorm:"type:int;not null;default:0"`
	// P2 收尾余量预留：P0 不参与任何准入判断。
	CodingAllowClosingBuffer bool   `json:"coding_allow_closing_buffer" gorm:"default:false"`
	CodingClosingBufferQuota int64  `json:"coding_closing_buffer_quota" gorm:"type:bigint;not null;default:0"`
	CodingVersion            string `json:"coding_version" gorm:"type:varchar(32);default:''"`
	// FirstPurchaseOnly 为 true 时仅限账号首次购买本计划：历史上从未购买过该计划
	// （同一 plan_id）的账号才能买，且终身仅一次（不因订阅过期/取消恢复资格），用于首开优惠档。
	FirstPurchaseOnly bool `json:"first_purchase_only" gorm:"default:false"`
	// 独立站归属与权益版本：site_key 空且 entitlement_version=0 保持存量行为；sale_price_fen>0 为人民币售价（分）。
	SiteKey            string `json:"site_key" gorm:"type:varchar(64);default:''"`
	EntitlementVersion int    `json:"entitlement_version" gorm:"not null;default:0"`
	SalePriceFen       int64  `json:"sale_price_fen" gorm:"not null;default:0"`
	// Site credit pool typing on main table ("" = non-site main plan; otherwise subscription/yearly/topup).
	PoolKind   string `json:"pool_kind" gorm:"type:varchar(32);not null;default:''"`
	WindowMode string `json:"window_mode" gorm:"type:varchar(24);not null;default:''"`
	// APIDUO:coding-plan:END

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (p *SubscriptionPlan) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	p.CreatedAt = now
	p.UpdatedAt = now
	return nil
}

func (p *SubscriptionPlan) BeforeUpdate(tx *gorm.DB) error {
	p.UpdatedAt = common.GetTimestamp()
	return nil
}

func (p *SubscriptionPlan) NormalizeDefaults() {
	if p.AllowBalancePay == nil {
		p.AllowBalancePay = common.GetPointer(true)
	}
	if p.AllowWalletOverflow == nil {
		p.AllowWalletOverflow = common.GetPointer(true)
	}
}

// Subscription order (payment -> webhook -> create UserSubscription)
type SubscriptionOrder struct {
	Id     int     `json:"id"`
	UserId int     `json:"user_id" gorm:"index"`
	PlanId int     `json:"plan_id" gorm:"index"`
	Money  float64 `json:"money"`

	TradeNo         string `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	Status          string `json:"status"`
	CreateTime      int64  `json:"create_time"`
	CompleteTime    int64  `json:"complete_time"`

	ProviderPayload string `json:"provider_payload" gorm:"type:text"`

	/* APIDUO:order-plan-snapshot:BEGIN */
	// PlanSnapshot 是下单时冻结的权益快照（SubscriptionPlan JSON）。回调按快照交付，计划后续修改或删除不影响在途订单。
	PlanSnapshot string `json:"plan_snapshot,omitempty" gorm:"type:text"`
	/* APIDUO:order-plan-snapshot:END */
}

func (o *SubscriptionOrder) Insert() error {
	if o.CreateTime == 0 {
		o.CreateTime = common.GetTimestamp()
	}
	return DB.Create(o).Error
}

func (o *SubscriptionOrder) Update() error {
	return DB.Save(o).Error
}

func GetSubscriptionOrderByTradeNo(tradeNo string) *SubscriptionOrder {
	if tradeNo == "" {
		return nil
	}
	var order SubscriptionOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
		return nil
	}
	return &order
}

// User subscription instance
type UserSubscription struct {
	Id     int `json:"id"`
	UserId int `json:"user_id" gorm:"index;index:idx_user_sub_active,priority:1"`
	PlanId int `json:"plan_id" gorm:"index"`

	AmountTotal int64 `json:"amount_total" gorm:"type:bigint;not null;default:0"`
	AmountUsed  int64 `json:"amount_used" gorm:"type:bigint;not null;default:0"`

	StartTime int64  `json:"start_time" gorm:"bigint"`
	EndTime   int64  `json:"end_time" gorm:"bigint;index;index:idx_user_sub_active,priority:3"`
	Status    string `json:"status" gorm:"type:varchar(32);index;index:idx_user_sub_active,priority:2"` // active/expired/cancelled

	Source string `json:"source" gorm:"type:varchar(32);default:'order'"` // order/admin

	LastResetTime int64 `json:"last_reset_time" gorm:"type:bigint;default:0"`
	NextResetTime int64 `json:"next_reset_time" gorm:"type:bigint;default:0;index"`

	UpgradeGroup  string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`
	PrevUserGroup string `json:"prev_user_group" gorm:"type:varchar(64);default:''"`

	// Downgrade target group on expiry (snapshot from plan; empty = revert to PrevUserGroup)
	DowngradeGroup string `json:"downgrade_group" gorm:"type:varchar(64);default:''"`

	// Whether wallet fallback is allowed after this subscription's quota is exhausted (snapshot from plan)
	AllowWalletOverflow bool `json:"allow_wallet_overflow"`

	// APIDUO:coding-plan:BEGIN
	// Coding Plan 购买时快照：计划之后再改也不影响已购订阅。
	CodingEnabled              bool   `json:"coding_enabled" gorm:"default:false"`
	CodingProtocols            string `json:"coding_protocols" gorm:"type:text"`
	CodingModelPrefixes        string `json:"coding_model_prefixes" gorm:"type:text"`
	CodingWindow5hQuota        int64  `json:"coding_window_5h_quota" gorm:"column:coding_window_5h_quota;type:bigint;not null;default:0"`
	CodingWindowWeekQuota      int64  `json:"coding_window_week_quota" gorm:"type:bigint;not null;default:0"`
	CodingConcurrencyLimit     int    `json:"coding_concurrency_limit" gorm:"type:int;not null;default:0"`
	CodingTokenLimit           int    `json:"coding_token_limit" gorm:"type:int;not null;default:0"`
	CodingTeamSeats            int    `json:"coding_team_seats" gorm:"type:int;not null;default:0"`
	CodingSeatTokenLimit       int    `json:"coding_seat_token_limit" gorm:"type:int;not null;default:0"`
	CodingSeatConcurrencyLimit int    `json:"coding_seat_concurrency_limit" gorm:"type:int;not null;default:0"`
	// 每分钟请求上限（滑动 60 秒窗口），0 表示不限制。
	CodingRPMLimit int `json:"coding_rpm_limit" gorm:"column:coding_rpm_limit;type:int;not null;default:0"`
	// 两个滚动窗口的时长（秒）；0 表示默认 5h / 7d。配额列名沿用历史 5h/week，指短窗与长窗两个槽位。
	CodingWindowShortSeconds int64 `json:"coding_window_short_seconds" gorm:"type:bigint;not null;default:0"`
	CodingWindowLongSeconds  int64 `json:"coding_window_long_seconds" gorm:"type:bigint;not null;default:0"`
	CodingResetTotal         int   `json:"coding_reset_total" gorm:"type:int;not null;default:0"` // 已授予的清窗次数，含购买附带与活动赠送
	CodingWindowRev          int64 `json:"-" gorm:"column:coding_window_rev;type:bigint;not null;default:0"`
	CodingWindowGeneration   int   `json:"coding_window_generation" gorm:"type:int;not null;default:0"`
	CodingResetUsed          int   `json:"coding_reset_used" gorm:"type:int;not null;default:0"`
	CodingResetPending       bool  `json:"coding_reset_pending" gorm:"column:coding_reset_pending;not null;default:false"`
	CodingGateRecovery       bool  `json:"coding_gate_recovery" gorm:"column:coding_gate_recovery;not null;default:false"`
	CodingLastResetAt        int64 `json:"coding_last_reset_at" gorm:"type:bigint;not null;default:0"`
	// P2 收尾余量预留：P0 不参与任何准入判断。
	CodingAllowClosingBuffer bool   `json:"coding_allow_closing_buffer" gorm:"default:false"`
	CodingClosingBufferQuota int64  `json:"coding_closing_buffer_quota" gorm:"type:bigint;not null;default:0"`
	CodingVersion            string `json:"coding_version" gorm:"type:varchar(32);default:''"`
	// 站点归属与积分单位快照：购买时冻结，退款/结算/展示按同一单位口径。
	SiteKey            string `json:"site_key" gorm:"type:varchar(64);default:''"`
	EntitlementVersion int    `json:"entitlement_version" gorm:"not null;default:0"`
	QuotaPerCredit     int64  `json:"quota_per_credit" gorm:"not null;default:0"`
	CodingModelRates   string `json:"coding_model_rates" gorm:"type:text"` // 购买时冻结的模型积分单价快照 JSON
	// Site credit pool typing on main table ("" = non-site; otherwise subscription/yearly/topup).
	PoolKind   string `json:"pool_kind" gorm:"type:varchar(32);not null;default:''"`
	WindowMode string `json:"window_mode" gorm:"type:varchar(24);not null;default:''"`
	// Request-scoped cache of active pools for the same site (never persisted, never cross-request cached).
	CachedSitePools []UserSubscription `json:"-" gorm:"-"`
	// APIDUO:coding-plan:END

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (s *UserSubscription) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	s.CreatedAt = now
	s.UpdatedAt = now
	return nil
}

func (s *UserSubscription) BeforeUpdate(tx *gorm.DB) error {
	s.UpdatedAt = common.GetTimestamp()
	return nil
}

type SubscriptionSummary struct {
	Subscription *UserSubscription `json:"subscription"`
}

type SubscriptionResetResult struct {
	PlanId           int    `json:"plan_id"`
	MatchedCount     int    `json:"matched_count"`
	ResetCount       int    `json:"reset_count"`
	UserCount        int    `json:"user_count"`
	AdvanceResetTime bool   `json:"advance_reset_time"`
	PlanTitle        string `json:"-"`
	AffectedUserIds  []int  `json:"-"`
}

func calcPlanEndTime(start time.Time, plan *SubscriptionPlan) (int64, error) {
	if plan == nil {
		return 0, errors.New("plan is nil")
	}
	if plan.DurationValue <= 0 && plan.DurationUnit != SubscriptionDurationCustom {
		return 0, errors.New("duration_value must be > 0")
	}
	switch plan.DurationUnit {
	case SubscriptionDurationYear:
		return start.AddDate(plan.DurationValue, 0, 0).Unix(), nil
	case SubscriptionDurationMonth:
		return start.AddDate(0, plan.DurationValue, 0).Unix(), nil
	case SubscriptionDurationDay:
		return start.Add(time.Duration(plan.DurationValue) * 24 * time.Hour).Unix(), nil
	case SubscriptionDurationHour:
		return start.Add(time.Duration(plan.DurationValue) * time.Hour).Unix(), nil
	case SubscriptionDurationCustom:
		if plan.CustomSeconds <= 0 {
			return 0, errors.New("custom_seconds must be > 0")
		}
		return start.Add(time.Duration(plan.CustomSeconds) * time.Second).Unix(), nil
	default:
		return 0, fmt.Errorf("invalid duration_unit: %s", plan.DurationUnit)
	}
}

func NormalizeResetPeriod(period string) string {
	switch strings.TrimSpace(period) {
	case SubscriptionResetDaily, SubscriptionResetWeekly, SubscriptionResetMonthly, SubscriptionResetCustom:
		return strings.TrimSpace(period)
	default:
		return SubscriptionResetNever
	}
}

func calcNextResetTime(base time.Time, plan *SubscriptionPlan, endUnix int64) int64 {
	if plan == nil {
		return 0
	}
	period := NormalizeResetPeriod(plan.QuotaResetPeriod)
	if period == SubscriptionResetNever {
		return 0
	}
	var next time.Time
	switch period {
	case SubscriptionResetDaily:
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, 1)
	case SubscriptionResetWeekly:
		// Align to next Monday 00:00
		weekday := int(base.Weekday()) // Sunday=0
		// Convert to Monday=1..Sunday=7
		if weekday == 0 {
			weekday = 7
		}
		daysUntil := 8 - weekday
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, daysUntil)
	case SubscriptionResetMonthly:
		// Align to first day of next month 00:00
		next = time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, base.Location()).
			AddDate(0, 1, 0)
	case SubscriptionResetCustom:
		if plan.QuotaResetCustomSeconds <= 0 {
			return 0
		}
		next = base.Add(time.Duration(plan.QuotaResetCustomSeconds) * time.Second)
	default:
		return 0
	}
	if endUnix > 0 && next.Unix() > endUnix {
		return 0
	}
	return next.Unix()
}

func GetSubscriptionPlanById(id int) (*SubscriptionPlan, error) {
	return getSubscriptionPlanByIdTx(nil, id)
}

func getSubscriptionPlanByIdTx(tx *gorm.DB, id int) (*SubscriptionPlan, error) {
	if id <= 0 {
		return nil, errors.New("invalid plan id")
	}
	key := subscriptionPlanCacheKey(id)
	if key != "" {
		if cached, found, err := getSubscriptionPlanCache().Get(key); err == nil && found {
			cached.NormalizeDefaults()
			return &cached, nil
		}
	}
	var plan SubscriptionPlan
	query := DB
	if tx != nil {
		query = tx
	}
	if err := query.Where("id = ?", id).First(&plan).Error; err != nil {
		return nil, err
	}
	plan.NormalizeDefaults()
	_ = getSubscriptionPlanCache().SetWithTTL(key, plan, subscriptionPlanCacheTTL())
	return &plan, nil
}

func CountUserSubscriptionsByPlan(userId int, planId int) (int64, error) {
	if userId <= 0 || planId <= 0 {
		return 0, errors.New("invalid userId or planId")
	}
	var count int64
	/* APIDUO:coding-plan-purchase:BEGIN */
	// 普通订阅退场后的购买限购口径：只统计当前生效且未过期的订阅，
	// 已过期/已取消的历史记录不能永久阻止再次购买。
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?", userId, planId, "active", GetDBTimestamp()).
		Count(&count).Error; err != nil {
		return 0, err
	}
	/* APIDUO:coding-plan-purchase:END */
	return count, nil
}

func getUserGroupByIdTx(tx *gorm.DB, userId int) (string, error) {
	if userId <= 0 {
		return "", errors.New("invalid userId")
	}
	if tx == nil {
		tx = DB
	}
	var group string
	if err := lockForUpdate(tx).Model(&User{}).Where("id = ?", userId).Select(commonGroupCol).Find(&group).Error; err != nil {
		return "", err
	}
	return group, nil
}

func downgradeUserGroupForSubscriptionTx(tx *gorm.DB, sub *UserSubscription, now int64) (string, error) {
	if tx == nil || sub == nil {
		return "", errors.New("invalid downgrade args")
	}
	downgradeGroup := strings.TrimSpace(sub.DowngradeGroup)
	upgradeGroup := strings.TrimSpace(sub.UpgradeGroup)
	// Nothing to do if neither an explicit downgrade target nor an upgrade snapshot exists.
	if downgradeGroup == "" && upgradeGroup == "" {
		return "", nil
	}
	currentGroup, err := getUserGroupByIdTx(tx, sub.UserId)
	if err != nil {
		return "", err
	}
	// If another active upgraded subscription exists, keep the current group.
	var activeSub UserSubscription
	activeQuery := tx.Where("user_id = ? AND status = ? AND end_time > ? AND id <> ? AND upgrade_group <> ''",
		sub.UserId, "active", now, sub.Id).
		Order("end_time desc, id desc").
		Limit(1).
		Find(&activeSub)
	if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
		return "", nil
	}
	// Determine the downgrade target: an explicit downgrade group takes precedence,
	// otherwise revert to the group held before purchase (legacy behavior).
	target := downgradeGroup
	if target == "" {
		// Legacy behavior: only revert when the subscription actually elevated the user.
		if currentGroup != upgradeGroup {
			return "", nil
		}
		target = strings.TrimSpace(sub.PrevUserGroup)
	}
	if target == "" || target == currentGroup {
		return "", nil
	}
	if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
		Update("group", target).Error; err != nil {
		return "", err
	}
	return target, nil
}

func CreateUserSubscriptionFromPlanTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, source string) (*UserSubscription, error) {
	if tx == nil {
		return nil, errors.New("tx is nil")
	}
	if plan == nil || plan.Id == 0 {
		return nil, errors.New("invalid plan")
	}
	if userId <= 0 {
		return nil, errors.New("invalid user id")
	}
	// APIDUO:coding-plan-team-guard:BEGIN
	// Coding 订阅禁止自动周期重置：订单回调、余额购买与管理员绑定都从这里创建订阅。
	if err := ValidateCodingPlanReset(plan); err != nil {
		return nil, err
	}
	// APIDUO:coding-plan-team-guard:END
	// APIDUO:coding-plan-first-purchase:BEGIN
	// 首开计划只允许从未购买过本计划（同一 plan_id）的账号购买（终身 1 次）：订单回调、
	// 余额购买与管理员绑定都要经过这里；购买其它档位不影响本档首开资格。
	if plan.FirstPurchaseOnly {
		used, err := hasPriorPlanPurchaseTx(tx, userId, plan.Id)
		if err != nil {
			return nil, err
		}
		if used {
			return nil, common.NewMessage("Purchase limit for this plan has been reached")
		}
	}
	// APIDUO:coding-plan-first-purchase:END
	if plan.MaxPurchasePerUser > 0 {
		var count int64
		/* APIDUO:coding-plan-purchase:BEGIN */
		// 与 CountUserSubscriptionsByPlan 同口径：限购只数生效且未过期的订阅。
		if err := tx.Model(&UserSubscription{}).
			Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?", userId, plan.Id, "active", GetDBTimestamp()).
			Count(&count).Error; err != nil {
			return nil, err
		}
		/* APIDUO:coding-plan-purchase:END */
		if count >= int64(plan.MaxPurchasePerUser) {
			return nil, common.NewMessage("Purchase limit for this plan has been reached")
		}
	}
	nowUnix := GetDBTimestamp()
	now := time.Unix(nowUnix, 0)
	endUnix, err := calcPlanEndTime(now, plan)
	if err != nil {
		return nil, err
	}
	resetBase := now
	nextReset := calcNextResetTime(resetBase, plan, endUnix)
	lastReset := int64(0)
	if nextReset > 0 {
		lastReset = now.Unix()
	}
	/* APIDUO:coding-plan-retire:BEGIN */
	// 普通订阅退场后 Coding 计划是唯一在售订阅：Coding 计划不使用 UpgradeGroup/DowngradeGroup 修改用户全局分组。
	upgradeGroup := ""
	if plan.CodingEnabled {
		snapshotPlan := *plan
		snapshotPlan.DowngradeGroup = ""
		plan = &snapshotPlan
	} else {
		upgradeGroup = strings.TrimSpace(plan.UpgradeGroup)
	}
	/* APIDUO:coding-plan-retire:END */
	prevGroup := ""
	if upgradeGroup != "" {
		currentGroup, err := getUserGroupByIdTx(tx, userId)
		if err != nil {
			return nil, err
		}
		if currentGroup != upgradeGroup {
			prevGroup = currentGroup
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", upgradeGroup).Error; err != nil {
				return nil, err
			}
		}
	}
	allowWalletOverflow := true
	if plan.AllowWalletOverflow != nil {
		allowWalletOverflow = *plan.AllowWalletOverflow
	}
	// APIDUO:coding-plan:BEGIN
	// Coding Plan 额度用尽即停，不回退钱包：不信任计划行上的历史值，实例层面钉死。
	if plan.CodingEnabled {
		allowWalletOverflow = false
	}
	// APIDUO:coding-plan:END
	sub := &UserSubscription{
		UserId:              userId,
		PlanId:              plan.Id,
		AmountTotal:         plan.TotalAmount,
		AmountUsed:          0,
		StartTime:           now.Unix(),
		EndTime:             endUnix,
		Status:              "active",
		Source:              source,
		LastResetTime:       lastReset,
		NextResetTime:       nextReset,
		UpgradeGroup:        upgradeGroup,
		PrevUserGroup:       prevGroup,
		DowngradeGroup:      strings.TrimSpace(plan.DowngradeGroup),
		AllowWalletOverflow: allowWalletOverflow,
		CreatedAt:           common.GetTimestamp(),
		UpdatedAt:           common.GetTimestamp(),
		// APIDUO:coding-plan:BEGIN
		// Coding Plan 购买时快照：与计划行解耦，之后改计划不影响已购订阅。
		CodingEnabled:              plan.CodingEnabled,
		CodingProtocols:            plan.CodingProtocols,
		CodingModelPrefixes:        EncodeCodingStringList(snapshotModelPrefixesForPlan(plan)),
		CodingWindow5hQuota:        plan.CodingWindow5hQuota,
		CodingWindowWeekQuota:      plan.CodingWindowWeekQuota,
		CodingConcurrencyLimit:     plan.CodingConcurrencyLimit,
		CodingTokenLimit:           plan.CodingTokenLimit,
		CodingTeamSeats:            plan.CodingTeamSeats,
		CodingSeatTokenLimit:       plan.CodingSeatTokenLimit,
		CodingSeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
		CodingRPMLimit:             plan.CodingRPMLimit,
		CodingWindowShortSeconds:   plan.CodingWindowShortSeconds,
		CodingWindowLongSeconds:    plan.CodingWindowLongSeconds,
		CodingResetTotal:           plan.CodingResetLimit,
		CodingAllowClosingBuffer:   plan.CodingAllowClosingBuffer,
		CodingClosingBufferQuota:   plan.CodingClosingBufferQuota,
		CodingVersion:              plan.CodingVersion,
		SiteKey:                    plan.SiteKey,
		EntitlementVersion:         plan.EntitlementVersion,
		QuotaPerCredit:             siteQuotaPerCreditForPlan(plan.SiteKey),
		CodingModelRates:           snapshotModelRatesForPlanJSON(plan),
		PoolKind:                   poolKindForNewSubscription(plan),
		WindowMode:                 windowModeForNewSubscription(plan),
		// APIDUO:coding-plan:END
	}
	if err := tx.Create(sub).Error; err != nil {
		return nil, err
	}
	/* APIDUO:coding-plan-invite:BEGIN */
	if _, err := applySiteCreditPackMergeAndInviteTx(tx, userId, sub, plan); err != nil {
		return nil, err
	}
	/* APIDUO:coding-plan-invite:END */
	return sub, nil
}

func refreshSubscriptionUserGroupCache(userId int, operation string) {
	if err := RefreshUserGroupCache(userId); err != nil {
		common.SysError(common.LogText("failed to refresh user group cache after %s for user %d: %v", operation, userId, err))
	}
}

// Complete a subscription order (idempotent). Creates a UserSubscription snapshot from the plan.
// expectedPaymentProvider guards against cross-gateway callback attacks (empty skips the check).
// actualPaymentMethod updates the order's PaymentMethod to reflect the real payment type used (empty skips update).
/* APIDUO:order-plan-snapshot:BEGIN */
func CompleteSubscriptionOrder(tradeNo string, providerPayload string, expectedPaymentProvider string, actualPaymentMethod string, paidMoney ...decimal.Decimal) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}
	var logUserId int
	var logPlanTitle string
	var logMoney float64
	var logPaymentMethod string
	var upgradeGroup string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			return ErrSubscriptionOrderNotFound
		}
		if expectedPaymentProvider != "" && order.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if order.Status == common.TopUpStatusSuccess {
			return nil
		}
		if order.Status != common.TopUpStatusPending {
			return ErrSubscriptionOrderStatusInvalid
		}
		if err := verifyOrderPaidMoney(order.Money, paidMoney); err != nil {
			return err
		}

		// 交付依据是下单时冻结的权益快照；历史订单没有快照时回退读取当前计划。
		plan, err := orderCompletionPlan(&order)
		if err != nil {
			return err
		}
		if !plan.Enabled {
			// still allow completion for already purchased orders
		}
		// 将订单 ID/流水号写入上下文，供积分池发放事件表记录精确来源。
		tx = contextWithSitePoolOrder(tx, order.Id, order.TradeNo)
		/* APIDUO:order-plan-snapshot:END */
		// 锁定用户行：并发完成同一用户的不同订单（包括多实例部署下）时，
		// 使 CreateUserSubscriptionFromPlanTx 的 MaxPurchasePerUser 检查按用户串行。
		var userRow User
		if err := lockForUpdate(tx).Select("id").Where("id = ?", order.UserId).First(&userRow).Error; err != nil {
			return err
		}
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, order.UserId, plan, "order")
		if err != nil {
			return err
		}
		if subscription.PrevUserGroup != "" {
			upgradeGroup = strings.TrimSpace(subscription.UpgradeGroup)
		}
		if err := upsertSubscriptionTopUpTx(tx, &order); err != nil {
			return err
		}
		order.Status = common.TopUpStatusSuccess
		order.CompleteTime = common.GetTimestamp()
		if providerPayload != "" {
			order.ProviderPayload = providerPayload
		}
		if actualPaymentMethod != "" && order.PaymentMethod != actualPaymentMethod {
			order.PaymentMethod = actualPaymentMethod
		}
		if err := tx.Save(&order).Error; err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:BEGIN */
		if err := inviteOnOrderSuccessTx(tx, &order, plan, subscription); err != nil {
			return err
		}
		logUserId = order.UserId
		logPlanTitle = plan.Title
		logMoney = order.Money
		logPaymentMethod = order.PaymentMethod
		return nil
	}, inviteOrderTxOptions())
	/* APIDUO:coding-plan-invite:END */
	if err != nil {
		return err
	}
	if upgradeGroup != "" && logUserId > 0 {
		refreshSubscriptionUserGroupCache(logUserId, common.LogText("subscription payment completion"))
	}
	if logUserId > 0 {
		RecordLog(logUserId, LogTypeTopup, common.NewMessage("Subscription purchased, plan: {{plan}}, payment amount: {{amount}}, payment method: {{method}}", map[string]any{
			"plan":   logPlanTitle,
			"amount": fmt.Sprintf("%.2f", logMoney),
			"method": logPaymentMethod,
		}))
	}
	return nil
}

func upsertSubscriptionTopUpTx(tx *gorm.DB, order *SubscriptionOrder) error {
	if tx == nil || order == nil {
		return errors.New("invalid subscription order")
	}
	now := common.GetTimestamp()
	var topup TopUp
	if err := tx.Where("trade_no = ?", order.TradeNo).First(&topup).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			topup = TopUp{
				UserId:        order.UserId,
				Amount:        0,
				Money:         order.Money,
				TradeNo:       order.TradeNo,
				PaymentMethod: order.PaymentMethod,
				CreateTime:    order.CreateTime,
				CompleteTime:  now,
				Status:        common.TopUpStatusSuccess,
			}
			return tx.Create(&topup).Error
		}
		return err
	}
	topup.Money = order.Money
	if topup.PaymentMethod == "" {
		topup.PaymentMethod = order.PaymentMethod
	} else if topup.PaymentMethod != order.PaymentMethod {
		return ErrPaymentMethodMismatch
	}
	if topup.CreateTime == 0 {
		topup.CreateTime = order.CreateTime
	}
	topup.CompleteTime = now
	topup.Status = common.TopUpStatusSuccess
	return tx.Save(&topup).Error
}

func ExpireSubscriptionOrder(tradeNo string, expectedPaymentProvider string) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			return ErrSubscriptionOrderNotFound
		}
		if expectedPaymentProvider != "" && order.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if order.Status != common.TopUpStatusPending {
			return nil
		}
		order.Status = common.TopUpStatusExpired
		order.CompleteTime = common.GetTimestamp()
		/* APIDUO:coding-plan-invite:BEGIN */
		if err := tx.Save(&order).Error; err != nil {
			return err
		}
		return inviteReleaseCouponForOrderTx(tx, &order)
		/* APIDUO:coding-plan-invite:END */
	})
}

// Admin bind (no payment). Creates a UserSubscription from a plan.
func AdminBindSubscription(userId int, planId int, sourceNote string) (*common.Message, error) {
	if userId <= 0 || planId <= 0 {
		return nil, errors.New("invalid userId or planId")
	}
	plan, err := GetSubscriptionPlanById(planId)
	if err != nil {
		return nil, err
	}
	groupChanged := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 与 CompleteSubscriptionOrder 一致：先锁用户行，再做购买次数检查。
		var userRow User
		if err := lockForUpdate(tx).Select("id").Where("id = ?", userId).First(&userRow).Error; err != nil {
			return err
		}
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, userId, plan, "admin")
		if err == nil {
			groupChanged = subscription.PrevUserGroup != ""
			/* APIDUO:coding-plan-invite:BEGIN */
			err = inviteOnAdminSubscriptionTx(tx, userId, subscription)
			/* APIDUO:coding-plan-invite:END */
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if groupChanged {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription creation"))
		return common.NewMessage("User group will be upgraded to {{group}}", map[string]any{"group": plan.UpgradeGroup}), nil
	}
	return nil, nil
}

func calcSubscriptionBalanceQuota(priceAmount float64) (int, error) {
	if priceAmount <= 0 {
		return 0, nil
	}
	if common.QuotaPerUnit <= 0 {
		return 0, common.NewMessage("Quota unit is misconfigured")
	}
	quota := decimal.NewFromFloat(priceAmount).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit)).
		Ceil()
	return common.WalletQuotaFromDecimalStrict(quota)
}

// PurchaseSubscriptionWithBalance creates a subscription by deducting the user's wallet quota.
func PurchaseSubscriptionWithBalance(userId int, planId int) error {
	/* APIDUO:balance-price-snapshot:BEGIN */
	return purchaseSubscriptionWithBalance(userId, planId, nil)
}

// PurchaseSubscriptionWithBalanceChecked 在余额购买前校验用户确认时的价格快照。
// 管理员在购买弹窗打开期间调整套餐价格后，旧弹窗的确认不能按新价直接扣款，
// 必须报错让用户看到最新价格后重新确认。
func PurchaseSubscriptionWithBalanceChecked(userId int, planId int, expectedPrice float64) error {
	return purchaseSubscriptionWithBalance(userId, planId, &expectedPrice)
}

func purchaseSubscriptionWithBalance(userId int, planId int, expectedPrice *float64) error {
	/* APIDUO:balance-price-snapshot:END */
	if userId <= 0 || planId <= 0 {
		return errors.New("invalid userId or planId")
	}
	/* APIDUO:coding-plan-retire:BEGIN */
	// 全局开关关闭时不再接受新购；已创建的在途订单回调（CompleteSubscriptionOrder）不受此限。
	if !IsCodingPlanEnabled() {
		return common.NewMessage("Coding Plan is not on sale right now.")
	}
	/* APIDUO:coding-plan-retire:END */

	var logPlanTitle string
	var logMoney float64
	// APIDUO:wallet-sync:BEGIN
	guard := walletLock(userId)
	guard.Lock()
	unlock := sync.OnceFunc(guard.Unlock)
	defer unlock()
	if err := flushWalletLocked(context.Background(), userId, 0, 0); err != nil {
		return err
	}
	var wroteWallet bool
	// APIDUO:wallet-sync:END
	var chargedQuota int
	var upgradeGroup string
	err := DB.Transaction(func(tx *gorm.DB) error {
		/* APIDUO:order-plan-snapshot:BEGIN */
		// 余额购买在事务内对计划行加锁读取：与删除计划串行，也不使用可能陈旧的计划缓存。
		var planRow SubscriptionPlan
		if err := lockForUpdate(tx).Where("id = ?", planId).First(&planRow).Error; err != nil {
			return err
		}
		planRow.NormalizeDefaults()
		plan := &planRow
		/* APIDUO:order-plan-snapshot:END */
		if !plan.Enabled {
			return common.NewMessage("Subscription plan is not enabled")
		}
		if plan.PriceAmount < 0 {
			return common.NewMessage("Price cannot be negative")
		}
		/* APIDUO:balance-price-snapshot:BEGIN */
		if expectedPrice != nil {
			delta := decimal.NewFromFloat(*expectedPrice).Sub(decimal.NewFromFloat(plan.PriceAmount)).Abs()
			if delta.GreaterThan(decimal.NewFromFloat(0.000001)) {
				return common.NewMessage("Subscription plan price has changed. Please review the latest price and try again.")
			}
		}
		/* APIDUO:balance-price-snapshot:END */
		/* APIDUO:coding-plan-retire:BEGIN */
		// 普通订阅退场：余额购买只接受 Coding 计划，且 Coding 计划不允许 0 元购。
		if !plan.CodingEnabled {
			return common.NewMessage("Only Coding Plan plans can be purchased")
		}
		if plan.PriceAmount <= 0 {
			return common.NewMessage("Coding Plan price must be greater than 0")
		}
		if err := ValidateCodingPlanConfig(plan); err != nil {
			return err
		}
		/* APIDUO:coding-plan-retire:END */
		if plan.AllowBalancePay != nil && !*plan.AllowBalancePay {
			return common.NewMessage("This plan does not allow balance redemption")
		}

		requiredQuota, err := calcSubscriptionBalanceQuota(plan.PriceAmount)
		if err != nil {
			return err
		}

		var user User
		if err := lockForUpdate(tx).Where("id = ?", userId).First(&user).Error; err != nil {
			return err
		}
		if requiredQuota > 0 && user.Quota < requiredQuota {
			return common.NewMessage("Insufficient balance")
		}
		if requiredQuota > 0 {
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("quota", gorm.Expr("quota - ?", requiredQuota)).Error; err != nil {
				return err
			}
		}

		// APIDUO:wallet-sync:BEGIN
		wroteWallet = requiredQuota > 0
		// APIDUO:wallet-sync:END
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, userId, plan, PaymentMethodBalance)
		if err != nil {
			return err
		}

		now := common.GetTimestamp()
		tradeNo := fmt.Sprintf("SUBBALUSR%dNO%s%d", userId, common.GetRandomString(6), time.Now().UnixNano())
		order := &SubscriptionOrder{
			UserId:          userId,
			PlanId:          plan.Id,
			Money:           plan.PriceAmount,
			TradeNo:         tradeNo,
			PaymentMethod:   PaymentMethodBalance,
			PaymentProvider: PaymentProviderBalance,
			Status:          common.TopUpStatusSuccess,
			CreateTime:      now,
			CompleteTime:    now,
			ProviderPayload: fmt.Sprintf("charged_quota=%d", requiredQuota),
		}
		/* APIDUO:order-plan-snapshot:BEGIN */
		order.PlanSnapshot = EncodeSubscriptionPlanSnapshot(plan)
		/* APIDUO:order-plan-snapshot:END */
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:BEGIN */
		if err := inviteOnBalanceOrderTx(tx, order, plan, subscription); err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:END */

		logPlanTitle = plan.Title
		logMoney = plan.PriceAmount
		chargedQuota = requiredQuota
		if subscription.PrevUserGroup != "" {
			upgradeGroup = strings.TrimSpace(subscription.UpgradeGroup)
		}
		return nil
	})
	// APIDUO:wallet-sync:BEGIN
	if wroteWallet && err != nil && common.RedisEnabled {
		walletRebuild.Store(userId, walletNeedsVerification)
	}
	if err == nil {
		syncWalletDeltaLocked(userId, -int64(chargedQuota))
	}
	unlock()
	// APIDUO:wallet-sync:END
	if err != nil {
		return err
	}

	if upgradeGroup != "" {
		refreshSubscriptionUserGroupCache(userId, common.LogText("subscription balance purchase"))
	}
	RecordLog(userId, LogTypeTopup, common.NewMessage("Subscription purchased with balance, plan: {{plan}}, payment amount: {{amount}}, quota deducted: {{quota}}", map[string]any{
		"plan":   logPlanTitle,
		"amount": fmt.Sprintf("%.2f", logMoney),
		"quota":  chargedQuota,
	}))
	return nil
}

// GetAllActiveUserSubscriptions returns all active subscriptions for a user.
func GetAllActiveUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var subs []UserSubscription
	err := DB.Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

// HasActiveUserSubscription returns whether the user has any active subscription.
// This is a lightweight existence check to avoid heavy pre-consume transactions.
func HasActiveUserSubscription(userId int) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var count int64
	if err := DB.Model(&UserSubscription{}).
		/* APIDUO:coding-plan-subscription-scope:BEGIN */
		// Coding Plan 订阅只能由绑定它的 Coding 令牌经 PreConsumeCodingPlanSubscription 扣费。
		// 普通计费路径如果把它算作活跃订阅，会绕过 5h/周窗口、并发租约与 RPM 闸门直接扣月额度。
		Where("user_id = ? AND status = ? AND end_time > ? AND coding_enabled = ?", userId, "active", now, false).
		/* APIDUO:coding-plan-subscription-scope:END */
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// UserActiveSubscriptionsAllowWalletOverflow returns whether wallet balance may be used
// after the user's subscription quota is exhausted. A single active subscription that
// disallows wallet overflow (allow_wallet_overflow = false) blocks the fallback.
func UserActiveSubscriptionsAllowWalletOverflow(userId int) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var strictCount int64
	if err := DB.Model(&UserSubscription{}).
		/* APIDUO:coding-plan-subscription-scope:BEGIN */
		// 只统计普通订阅的 allow_wallet_overflow：Coding 订阅的快照由 Coding 闸门独立判定。
		Where("user_id = ? AND status = ? AND end_time > ? AND allow_wallet_overflow = ? AND coding_enabled = ?",
			userId, "active", now, false, false).
		/* APIDUO:coding-plan-subscription-scope:END */
		Count(&strictCount).Error; err != nil {
		return false, err
	}
	return strictCount == 0, nil
}

// GetAllUserSubscriptions returns all subscriptions (active and expired) for a user.
func GetAllUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	var subs []UserSubscription
	err := DB.Where("user_id = ?", userId).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

func buildSubscriptionSummaries(subs []UserSubscription) []SubscriptionSummary {
	if len(subs) == 0 {
		return []SubscriptionSummary{}
	}
	result := make([]SubscriptionSummary, 0, len(subs))
	for _, sub := range subs {
		subCopy := sub
		result = append(result, SubscriptionSummary{
			Subscription: &subCopy,
		})
	}
	return result
}

// AdminInvalidateUserSubscription marks a user subscription as cancelled and ends it immediately.
func AdminInvalidateUserSubscription(userSubscriptionId int) (*common.Message, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		userId = sub.UserId
		if err := tx.Model(&sub).Updates(map[string]any{
			"status":     "cancelled",
			"end_time":   now,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:BEGIN */
		if err := inviteOnSubscriptionCancelledTx(tx, &sub); err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:END */
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription update"))
	}
	if downgradeGroup != "" {
		return common.NewMessage("User group will be reverted to {{group}}", map[string]any{"group": downgradeGroup}), nil
	}
	return nil, nil
}

// AdminDeleteUserSubscription hard-deletes a user subscription.
func AdminDeleteUserSubscription(userSubscriptionId int) (*common.Message, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		// APIDUO:coding-plan-team-guard:BEGIN
		if err := guardCodingSubscription(tx, &sub, codingDeleteBlocked); err != nil {
			return err
		}
		// APIDUO:coding-plan-team-guard:END
		userId = sub.UserId
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		if err := tx.Where("id = ?", userSubscriptionId).Delete(&UserSubscription{}).Error; err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:BEGIN */
		if err := inviteOnSubscriptionCancelledTx(tx, &sub); err != nil {
			return err
		}
		/* APIDUO:coding-plan-invite:END */
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription deletion"))
	}
	if downgradeGroup != "" {
		return common.NewMessage("User group will be reverted to {{group}}", map[string]any{"group": downgradeGroup}), nil
	}
	return nil, nil
}

func resetUserSubscriptionTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64, advanceResetTime bool) error {
	if tx == nil || sub == nil || plan == nil {
		return errors.New("invalid reset args")
	}
	// APIDUO:coding-plan-team-guard:BEGIN
	if err := guardCodingSubscription(tx, sub, codingResetBlocked); err != nil {
		return err
	}
	// APIDUO:coding-plan-team-guard:END
	sub.AmountUsed = 0
	if advanceResetTime {
		nextReset := calcNextResetTime(time.Unix(now, 0), plan, sub.EndTime)
		sub.NextResetTime = nextReset
		if nextReset > 0 {
			sub.LastResetTime = now
		} else {
			sub.LastResetTime = 0
		}
	}
	return tx.Save(sub).Error
}

func buildSubscriptionResetResult(plan *SubscriptionPlan, subs []UserSubscription, advanceResetTime bool) *SubscriptionResetResult {
	userIds := make([]int, 0, len(subs))
	seenUsers := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		if _, ok := seenUsers[sub.UserId]; ok {
			continue
		}
		seenUsers[sub.UserId] = struct{}{}
		userIds = append(userIds, sub.UserId)
	}
	return &SubscriptionResetResult{
		PlanId:           plan.Id,
		MatchedCount:     len(subs),
		ResetCount:       len(subs),
		UserCount:        len(userIds),
		AdvanceResetTime: advanceResetTime,
		PlanTitle:        plan.Title,
		AffectedUserIds:  userIds,
	}
}

func adminResetUserSubscriptionsByPlanTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, now int64, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if tx == nil || plan == nil {
		return nil, errors.New("invalid reset args")
	}
	var subs []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?", userId, plan.Id, "active", now).
		Order("end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return nil, err
	}
	if len(subs) == 0 {
		return nil, common.NewMessage("This user has no active subscription to this plan")
	}
	for i := range subs {
		if err := resetUserSubscriptionTx(tx, &subs[i], plan, now, advanceResetTime); err != nil {
			return nil, err
		}
	}
	return buildSubscriptionResetResult(plan, subs, advanceResetTime), nil
}

func adminResetPlanSubscriptionsTx(tx *gorm.DB, plan *SubscriptionPlan, now int64, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if tx == nil || plan == nil {
		return nil, errors.New("invalid reset args")
	}
	var subs []UserSubscription
	if err := lockForUpdate(tx).
		Where("plan_id = ? AND status = ? AND end_time > ?", plan.Id, "active", now).
		Order("user_id asc, end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return nil, err
	}
	for i := range subs {
		if err := resetUserSubscriptionTx(tx, &subs[i], plan, now, advanceResetTime); err != nil {
			return nil, err
		}
	}
	return buildSubscriptionResetResult(plan, subs, advanceResetTime), nil
}

func AdminResetUserSubscriptionsByPlan(userId int, planId int, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if userId <= 0 || planId <= 0 {
		return nil, errors.New("invalid userId or planId")
	}
	var result *SubscriptionResetResult
	now := GetDBTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := getSubscriptionPlanByIdTx(tx, planId)
		if err != nil {
			return err
		}
		result, err = adminResetUserSubscriptionsByPlanTx(tx, userId, plan, now, advanceResetTime)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func AdminResetPlanSubscriptions(planId int, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if planId <= 0 {
		return nil, errors.New("invalid planId")
	}
	var result *SubscriptionResetResult
	now := GetDBTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := getSubscriptionPlanByIdTx(tx, planId)
		if err != nil {
			return err
		}
		result, err = adminResetPlanSubscriptionsTx(tx, plan, now, advanceResetTime)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type SubscriptionPreConsumeResult struct {
	// APIDUO:coding-plan-admission:BEGIN
	CodingSeatId int
	// CodingSeatConcurrencyLease reports whether the reservation holds a seat concurrency lease.
	CodingSeatConcurrencyLease bool `json:"-"`
	// APIDUO:coding-plan-admission:END
	UserSubscriptionId int
	PreConsumed        int64
	AmountTotal        int64
	AmountUsedBefore   int64
	AmountUsedAfter    int64
}

// ExpireDueSubscriptions marks expired subscriptions and handles group downgrade.
func ExpireDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("status = ? AND end_time > 0 AND end_time <= ?", "active", now).
		Order("end_time asc, id asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	if len(subs) == 0 {
		return 0, nil
	}
	expiredCount := 0
	userIds := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		if sub.UserId > 0 {
			userIds[sub.UserId] = struct{}{}
		}
	}
	for userId := range userIds {
		cacheGroup := ""
		err := DB.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&UserSubscription{}).
				Where("user_id = ? AND status = ? AND end_time > 0 AND end_time <= ?", userId, "active", now).
				Updates(map[string]any{
					"status":     "expired",
					"updated_at": common.GetTimestamp(),
				})
			if res.Error != nil {
				return res.Error
			}
			expiredCount += int(res.RowsAffected)

			// If there's an active upgraded subscription, keep current group.
			var activeSub UserSubscription
			activeQuery := tx.Where("user_id = ? AND status = ? AND end_time > ? AND upgrade_group <> ''",
				userId, "active", now).
				Order("end_time desc, id desc").
				Limit(1).
				Find(&activeSub)
			if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
				return nil
			}

			// Find the most recently expired subscription that defines a group transition
			// (an explicit downgrade target or an upgrade snapshot to revert).
			var lastExpired UserSubscription
			expiredQuery := tx.Where("user_id = ? AND status = ? AND (downgrade_group <> '' OR upgrade_group <> '')",
				userId, "expired").
				Order("end_time desc, id desc").
				Limit(1).
				Find(&lastExpired)
			if expiredQuery.Error != nil || expiredQuery.RowsAffected == 0 {
				return nil
			}
			currentGroup, err := getUserGroupByIdTx(tx, userId)
			if err != nil {
				return err
			}
			// An explicit downgrade group takes precedence; otherwise revert to the
			// group held before purchase (legacy behavior, only when the subscription
			// actually elevated the user).
			target := strings.TrimSpace(lastExpired.DowngradeGroup)
			if target == "" {
				upgradeGroup := strings.TrimSpace(lastExpired.UpgradeGroup)
				prevGroup := strings.TrimSpace(lastExpired.PrevUserGroup)
				if upgradeGroup == "" || prevGroup == "" {
					return nil
				}
				if currentGroup != upgradeGroup {
					return nil
				}
				target = prevGroup
			}
			if target == "" || target == currentGroup {
				return nil
			}
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", target).Error; err != nil {
				return err
			}
			cacheGroup = target
			return nil
		})
		if err != nil {
			return expiredCount, err
		}
		if cacheGroup != "" {
			refreshSubscriptionUserGroupCache(userId, common.LogText("subscription expiration"))
		}
	}
	return expiredCount, nil
}

// SubscriptionPreConsumeRecord stores idempotent pre-consume operations per request.
type SubscriptionPreConsumeRecord struct {
	Id                 int    `json:"id"`
	RequestId          string `json:"request_id" gorm:"type:varchar(64);uniqueIndex"`
	UserId             int    `json:"user_id" gorm:"index"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index"`
	PreConsumed        int64  `json:"pre_consumed" gorm:"type:bigint;not null;default:0"`
	Status             string `json:"status" gorm:"type:varchar(32);index"` // consumed/refunded
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint;index"`
}

func (r *SubscriptionPreConsumeRecord) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	r.CreatedAt = now
	r.UpdatedAt = now
	return nil
}

func (r *SubscriptionPreConsumeRecord) BeforeUpdate(tx *gorm.DB) error {
	r.UpdatedAt = common.GetTimestamp()
	return nil
}

func maybeResetUserSubscriptionWithPlanTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64) error {
	if tx == nil || sub == nil || plan == nil {
		return errors.New("invalid reset args")
	}
	// APIDUO:coding-team:BEGIN
	if sub.CodingEnabled || sub.CodingTeamSeats > 0 {
		return nil
	}
	// APIDUO:coding-team:END
	if sub.NextResetTime > 0 && sub.NextResetTime > now {
		return nil
	}
	if NormalizeResetPeriod(plan.QuotaResetPeriod) == SubscriptionResetNever {
		return nil
	}
	baseUnix := sub.LastResetTime
	if baseUnix <= 0 {
		baseUnix = sub.StartTime
	}
	base := time.Unix(baseUnix, 0)
	next := calcNextResetTime(base, plan, sub.EndTime)
	advanced := false
	for next > 0 && next <= now {
		advanced = true
		base = time.Unix(next, 0)
		next = calcNextResetTime(base, plan, sub.EndTime)
	}
	if !advanced {
		if sub.NextResetTime == 0 && next > 0 {
			sub.NextResetTime = next
			sub.LastResetTime = base.Unix()
			return tx.Save(sub).Error
		}
		return nil
	}
	sub.AmountUsed = 0
	sub.LastResetTime = base.Unix()
	sub.NextResetTime = next
	return tx.Save(sub).Error
}

// PreConsumeUserSubscription pre-consumes from any active subscription total quota.
func PreConsumeUserSubscription(requestId string, userId int, modelName string, quotaType int, amount int64) (*SubscriptionPreConsumeResult, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	if strings.TrimSpace(requestId) == "" {
		return nil, errors.New("requestId is empty")
	}
	if amount <= 0 {
		return nil, errors.New("amount must be > 0")
	}
	now := GetDBTimestamp()

	returnValue := &SubscriptionPreConsumeResult{}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing SubscriptionPreConsumeRecord
		query := tx.Where("request_id = ?", requestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			if existing.Status == "refunded" {
				return errors.New("subscription pre-consume already refunded")
			}
			var sub UserSubscription
			if err := tx.Where("id = ?", existing.UserSubscriptionId).First(&sub).Error; err != nil {
				return err
			}
			returnValue.UserSubscriptionId = sub.Id
			returnValue.PreConsumed = existing.PreConsumed
			returnValue.AmountTotal = sub.AmountTotal
			returnValue.AmountUsedBefore = sub.AmountUsed
			returnValue.AmountUsedAfter = sub.AmountUsed
			return nil
		}

		var subs []UserSubscription
		if err := lockForUpdate(tx).
			/* APIDUO:coding-plan-subscription-scope:BEGIN */
			// 普通订阅预扣只能落到非 Coding 订阅；Coding 令牌有自己的绑定订阅预扣入口。
			Where("user_id = ? AND status = ? AND end_time > ? AND coding_enabled = ?", userId, "active", now, false).
			/* APIDUO:coding-plan-subscription-scope:END */
			Order("end_time asc, id asc").
			Find(&subs).Error; err != nil {
			return errors.New("no active subscription")
		}
		if len(subs) == 0 {
			return errors.New("no active subscription")
		}
		for _, candidate := range subs {
			sub := candidate
			plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
			if err != nil {
				return err
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
				return err
			}
			usedBefore := sub.AmountUsed
			if sub.AmountTotal > 0 {
				remain := sub.AmountTotal - usedBefore
				if remain < amount {
					continue
				}
			}
			// APIDUO:subscription-overflow:BEGIN
			// 无限额订阅（AmountTotal==0）跳过余额检查；已用额度到达 MaxInt64 时再加
			// 会回绕成负数，与上游封顶结算的饱和保护冲突，按不可用跳过。
			if usedBefore > math.MaxInt64-int64(amount) {
				continue
			}
			// APIDUO:subscription-overflow:END
			record := &SubscriptionPreConsumeRecord{
				RequestId:          requestId,
				UserId:             userId,
				UserSubscriptionId: sub.Id,
				PreConsumed:        amount,
				Status:             "consumed",
			}
			if err := tx.Create(record).Error; err != nil {
				var dup SubscriptionPreConsumeRecord
				if err2 := tx.Where("request_id = ?", requestId).First(&dup).Error; err2 == nil {
					if dup.Status == "refunded" {
						return errors.New("subscription pre-consume already refunded")
					}
					returnValue.UserSubscriptionId = sub.Id
					returnValue.PreConsumed = dup.PreConsumed
					returnValue.AmountTotal = sub.AmountTotal
					returnValue.AmountUsedBefore = sub.AmountUsed
					returnValue.AmountUsedAfter = sub.AmountUsed
					return nil
				}
				return err
			}
			sub.AmountUsed += amount
			if err := tx.Save(&sub).Error; err != nil {
				return err
			}
			returnValue.UserSubscriptionId = sub.Id
			returnValue.PreConsumed = amount
			returnValue.AmountTotal = sub.AmountTotal
			returnValue.AmountUsedBefore = usedBefore
			returnValue.AmountUsedAfter = sub.AmountUsed
			return nil
		}
		return fmt.Errorf("subscription quota insufficient, need=%d", amount)
	})
	if err != nil {
		// APIDUO:ws-reserve:BEGIN
		if returnValue.PreConsumed > 0 {
			return nil, errors.Join(ErrQuotaCommitUnknown, err)
		}
		// APIDUO:ws-reserve:END
		return nil, err
	}
	return returnValue, nil
}

// RefundSubscriptionPreConsume is idempotent and refunds pre-consumed subscription quota by requestId.
func RefundSubscriptionPreConsume(requestId string) error {
	if strings.TrimSpace(requestId) == "" {
		return errors.New("requestId is empty")
	}
	// APIDUO:subscription-refund:BEGIN
	return RefundSubscriptionReservation(requestId, 0)
	// APIDUO:subscription-refund:END
}

// ResetDueSubscriptions resets subscriptions whose next_reset_time has passed.
func ResetDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	// APIDUO:coding-plan-team-guard:BEGIN
	// Coding 订阅禁止原地自动周期清零：候选查询直接排除，避免异常记录反复占据重置批次。
	if err := DB.Where("next_reset_time > 0 AND next_reset_time <= ? AND status = ? AND coding_enabled = ? AND coding_team_seats = ?", now, "active", false, 0).
		Order("next_reset_time asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	// APIDUO:coding-plan-team-guard:END
	if len(subs) == 0 {
		return 0, nil
	}
	resetCount := 0
	for _, sub := range subs {
		subCopy := sub
		plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
		if err != nil || plan == nil {
			continue
		}
		err = DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).
				Where("id = ? AND next_reset_time > 0 AND next_reset_time <= ?", subCopy.Id, now).
				First(&locked).Error; err != nil {
				return nil
			}
			// APIDUO:coding-plan-team-guard:BEGIN
			if locked.CodingEnabled || locked.CodingTeamSeats > 0 {
				return nil
			}
			// APIDUO:coding-plan-team-guard:END
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &locked, plan, now); err != nil {
				return err
			}
			resetCount++
			return nil
		})
		if err != nil {
			return resetCount, err
		}
	}
	return resetCount, nil
}

// CleanupSubscriptionPreConsumeRecords removes old idempotency records to keep table small.
func CleanupSubscriptionPreConsumeRecords(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	// APIDUO:coding-plan-retention:BEGIN
	res, _ := preConsumeCleanup.prune(DB, &SubscriptionPreConsumeRecord{}, "updated_at", olderThanSeconds, SubscriptionPreConsumeBatch, cutoff)
	// APIDUO:coding-plan-retention:END
	return res.RowsAffected, res.Error
}

type SubscriptionPlanInfo struct {
	PlanId    int
	PlanTitle string
}

func GetSubscriptionPlanInfoByUserSubscriptionId(userSubscriptionId int) (*SubscriptionPlanInfo, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	cacheKey := fmt.Sprintf("sub:%d", userSubscriptionId)
	if cached, found, err := getSubscriptionPlanInfoCache().Get(cacheKey); err == nil && found {
		return &cached, nil
	}
	var sub UserSubscription
	if err := DB.Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
	if err != nil {
		return nil, err
	}
	info := &SubscriptionPlanInfo{
		PlanId:    sub.PlanId,
		PlanTitle: plan.Title,
	}
	_ = getSubscriptionPlanInfoCache().SetWithTTL(cacheKey, *info, subscriptionPlanInfoCacheTTL())
	return info, nil
}

// Update subscription used amount by delta (positive consume more, negative refund).
func PostConsumeUserSubscriptionDelta(userSubscriptionId int, delta int64) error {
	if userSubscriptionId <= 0 {
		return errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return nil
	}
	// APIDUO:ws-supplement:BEGIN
	prepared := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := postSubscriptionDeltaTx(tx, userSubscriptionId, 0, delta); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	if prepared && err != nil {
		return errors.Join(ErrQuotaCommitUnknown, err)
	}
	return err
}

func postSubscriptionDeltaTx(tx *gorm.DB, userSubscriptionId, owner int, delta int64) error {
	// APIDUO:ws-supplement:END
	// APIDUO:subscription-refund:BEGIN
	var sub UserSubscription
	if err := lockForUpdate(tx).
		Where("id = ?", userSubscriptionId).
		First(&sub).Error; err != nil {
		return err
	}
	if owner > 0 && sub.UserId != owner {
		return errors.New("subscription owner mismatch")
	}
	if delta > 0 && sub.AmountUsed > math.MaxInt64-delta {
		return errors.New("subscription usage overflow")
	}
	newUsed := max(sub.AmountUsed+delta, 0)
	// APIDUO:coding-plan-ledger:BEGIN
	if delta > 0 && sub.AmountTotal > 0 && newUsed > sub.AmountTotal {
		// APIDUO:coding-plan-ledger:END
		return fmt.Errorf("subscription used exceeds total, used=%d total=%d", newUsed, sub.AmountTotal)
	}
	// APIDUO:coding-plan-ledger:BEGIN
	if sub.CodingEnabled {
		return correctCodingUsage(tx, &sub, delta)
	}
	// APIDUO:coding-plan-ledger:END
	sub.AmountUsed = newUsed
	// APIDUO:ws-supplement:BEGIN
	return tx.Save(&sub).Error
	// APIDUO:ws-supplement:END
	// APIDUO:subscription-refund:END
}

// SettleUserSubscriptionDelta applies a post-request settlement delta and
// returns the amount actually applied to AmountUsed. Unlike
// PostConsumeUserSubscriptionDelta, which refuses overruns during reservation,
// a positive delta that exceeds the remaining allowance fills the subscription
// to AmountTotal and logs the uncovered part so subsequent requests do not keep
// passing small pre-consumes on an unexhausted plan.
func SettleUserSubscriptionDelta(userSubscriptionId int, delta int64) (applied int64, err error) {
	if userSubscriptionId <= 0 {
		return 0, errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return 0, nil
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).
			First(&sub).Error; err != nil {
			return err
		}
		charge := delta
		if charge > 0 {
			limit := int64(math.MaxInt64)
			if sub.AmountTotal > 0 {
				limit = sub.AmountTotal
			}
			charge = min(charge, max(limit-max(sub.AmountUsed, 0), 0))
		}
		newUsed := max(sub.AmountUsed+charge, 0)
		applied = newUsed - sub.AmountUsed
		sub.AmountUsed = newUsed
		return tx.Save(&sub).Error
	})
	if err != nil {
		return 0, err
	}
	if delta > 0 && applied < delta {
		common.SysLog(common.LogText("subscription %d exhausted at settlement, %d quota of the final delta uncovered", userSubscriptionId, delta-applied))
	}
	return applied, nil
}
