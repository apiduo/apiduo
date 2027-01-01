package service

import (
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func TestLoadActivePersonalPoolsReusesRequestScopedCache(t *testing.T) {
	now := time.Now().Unix()
	uid := 989001
	sk := "wb-cache-reuse"
	p1 := model.UserSubscription{
		Id: 9001, UserId: uid, SiteKey: sk, CodingEnabled: true, Status: "active",
		StartTime: now - 10, EndTime: now + 3600, AmountTotal: 500_000, AmountUsed: 0, CodingTeamSeats: 0,
		PoolKind: model.CreditPoolKindTopup, WindowMode: model.WindowModeExempt,
	}
	p2 := model.UserSubscription{
		Id: 9002, UserId: uid, SiteKey: sk, CodingEnabled: true, Status: "active",
		StartTime: now - 10, EndTime: now + 7200, AmountTotal: 500_000, AmountUsed: 0, CodingTeamSeats: 0,
		PoolKind: model.CreditPoolKindSubscription, WindowMode: model.WindowModeExempt,
	}
	sub := &model.UserSubscription{
		Id: 9001, UserId: uid, SiteKey: sk, CodingEnabled: true, Status: "active", EndTime: now + 3600,
		PoolKind: model.CreditPoolKindTopup, CachedSitePools: []model.UserSubscription{p1, p2},
	}

	// Without DB available loadActivePersonalPoolsForRequest should still succeed from cache.
	prevDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = prevDB })

	got, err := loadActivePersonalPoolsForRequest(sub)
	require.NoError(t, err)
	require.Len(t, got, 2)

	// Different site_key in cached pools or expired entries are filtered out
	sub.CachedSitePools = append(sub.CachedSitePools, model.UserSubscription{Id: 9003, SiteKey: "other-site", Status: "active", EndTime: now + 100}, model.UserSubscription{Id: 9004, SiteKey: sk, Status: "active", EndTime: now - 5})
	got2, err := loadActivePersonalPoolsForRequest(sub)
	require.NoError(t, err)
	assert.Len(t, got2, 2)
}

func TestApplySiteCreditBillingUsesPoolKindWithoutMetaQueries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SiteSubscriptionPoolMeta{}))
	db := model.DB
	require.NoError(t, model.EnsureSiteProfileSchema())
	common.QuotaPerUnit = 500000
	now := time.Now().Unix()
	sk := "wb-price-mainpool"
	defer func() {
		db.Where("site_key = ?", sk).Delete(&model.UserSubscription{})
		db.Where("site_key = ?", sk).Delete(&model.SubscriptionPlan{})
		db.Where("site_key = ?", sk).Delete(&model.SiteSubscriptionPoolMeta{})
	}()
	plan := model.SubscriptionPlan{
		Title: "订阅月卡", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true,
		DurationUnit: "month", DurationValue: 1, PoolKind: model.CreditPoolKindSubscription, WindowMode: model.WindowModeExempt,
	}
	require.NoError(t, db.Create(&plan).Error)
	rates := []model.SubscriptionModelRate{{TargetID: "m1", PinCredits: 20, POutCredits: 40, AliasIDs: []string{"m1-alias"}}}
	rawRates, _ := common.Marshal(rates)

	// topup pool has smaller ID (would win by id) but topup priority rank is lower than subscription
	topPool := model.UserSubscription{
		UserId: 889991, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 30*86400, AmountTotal: 10_000_000,
		CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
		PoolKind: model.CreditPoolKindTopup, WindowMode: model.WindowModeExempt, CodingModelPrefixes: `["m1"]`, CodingModelRates: string(rawRates),
	}
	subPool := model.UserSubscription{
		UserId: 889991, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 20*86400, AmountTotal: 10_000_000,
		CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
		PoolKind: model.CreditPoolKindSubscription, WindowMode: model.WindowModeExempt, CodingModelPrefixes: `["m1"]`, CodingModelRates: string(rawRates),
	}
	require.NoError(t, db.Create(&topPool).Error)
	require.NoError(t, db.Create(&subPool).Error)
	// Put wrong kind in meta: main table must win
	require.NoError(t, db.Create(&model.SiteSubscriptionPoolMeta{UserSubscriptionId: subPool.Id, SiteKey: sk, PoolKind: model.CreditPoolKindTopup}).Error)

	metaSelects := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count_meta_reads_p1", func(tx *gorm.DB) {
		if strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "site_subscription_pool_meta") {
			metaSelects++
		}
	}))
	defer func() { _ = db.Callback().Query().Remove("count_meta_reads_p1") }()

	c, _ := gin.CreateTestContext(nil)
	c.Set(model.CodingPlanSubscriptionContextKey, &subPool)
	info := &relaycommon.RelayInfo{UserId: 889991, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info.SetEstimatePromptTokens(1000)
	got := ApplySiteCreditBillingForRequest(c, info, 50000)
	assert.Equal(t, 20*50_000*1000/1_000_000, got)
	v, _ := c.Get(model.CodingPlanSubscriptionContextKey)
	assert.Equal(t, subPool.Id, v.(*model.UserSubscription).Id, "subscription pool selected over topup via main table pool_kind")
	assert.Equal(t, 0, metaSelects)
}
