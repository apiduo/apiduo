package model

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetSitePoolMainSchemaCacheForTest() {
	sitePoolMainSchemaMu.Lock()
	sitePoolMainSchemaReadyFor = nil
	sitePoolMainSchemaMu.Unlock()
	sitePoolTablesMu.Lock()
	sitePoolTablesReadyFor = nil
	sitePoolTablesMu.Unlock()
}

func setupMainPoolTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dialect := "sqlite"
	if d := strings.TrimSpace(os.Getenv("P1POOL_TEST_DIALECT")); d != "" {
		dialect = d
	}
	db := openCodingPlanMatrixDB(t, dialect)
	prevDB := DB
	DB = db
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	resetSitePoolMainSchemaCacheForTest()
	t.Cleanup(func() {
		resetSitePoolMainSchemaCacheForTest()
		DB = prevDB
		common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	})
	migrateCodingPlanMatrixTables(t, db)
	require.NoError(t, db.AutoMigrate(&SitePoolGrant{}))
	require.NoError(t, EnsureSitePoolQuotaAdjustmentTable())
	require.NoError(t, EnsureSiteProfileSchema())
	siteDraftMu.Lock()
	siteSnapshotPtr.Store(emptySiteSnapshot())
	siteDraftMu.Unlock()
	t.Cleanup(func() {
		siteDraftMu.Lock()
		siteSnapshotPtr.Store(emptySiteSnapshot())
		siteDraftMu.Unlock()
	})
	require.NoError(t, ensureSitePoolMainSchema())
	// SitePlanPoolMeta/SiteSubscriptionPoolMeta use unprefixed fixed table names; clean prior rows for isolation.
	db.Exec("DELETE FROM apiduo_site_subscription_pool_meta")
	db.Exec("DELETE FROM apiduo_site_plan_pool_meta")
	db.Exec("DELETE FROM apiduo_site_pool_grants")
	db.Exec("DELETE FROM apiduo_site_pool_quota_adjustments")
	db.Where("1 = 1").Delete(&SiteProfile{})
	db.Where("1 = 1").Delete(&SiteProfileRevision{})
	return db
}

func TestMainTablePoolSchemaMigrationAndBackfill(t *testing.T) {
	db := setupMainPoolTestDB(t)
	now := time.Now().Unix()
	sk := "wb-main-mig"

	// Insert a legacy plan + subscription without pool_kind on main table, but WITH meta rows.
	plan := SubscriptionPlan{Title: "历史年付", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "year", DurationValue: 1, PriceAmount: 99, Currency: "CNY"}
	require.NoError(t, db.Create(&plan).Error)
	require.NoError(t, db.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(map[string]any{"pool_kind": "", "window_mode": ""}).Error)
	require.NoError(t, db.Create(&SitePlanPoolMeta{PlanId: plan.Id, SiteKey: sk, PoolKind: CreditPoolKindYearly, UpdatedAt: now}).Error)

	sub := UserSubscription{UserId: 777001, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000, Status: "active", StartTime: now, EndTime: now + 86400, AmountTotal: 1000, CodingEnabled: true}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{"pool_kind": "", "window_mode": ""}).Error)
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: sub.Id, SiteKey: sk, PoolKind: CreditPoolKindYearly, UpdatedAt: now}).Error)

	// Non-site main platform row must keep pool_kind='' and window_mode='' after backfill.
	mainPlan := SubscriptionPlan{Title: "主站套餐", SiteKey: "", CodingEnabled: true, Enabled: true, DurationUnit: "month", DurationValue: 1, PriceAmount: 50, Currency: "CNY"}
	require.NoError(t, db.Create(&mainPlan).Error)
	mainSub := UserSubscription{UserId: 777002, PlanId: mainPlan.Id, SiteKey: "", Status: "active", StartTime: now, EndTime: now + 86400, AmountTotal: 500, CodingEnabled: true}
	require.NoError(t, db.Create(&mainSub).Error)

	// Run migration twice to prove idempotency
	resetSitePoolMainSchemaCacheForTest()
	require.NoError(t, ensureSitePoolMainSchema())
	resetSitePoolMainSchemaCacheForTest()
	require.NoError(t, ensureSitePoolMainSchema())

	var gotPlan SubscriptionPlan
	require.NoError(t, db.First(&gotPlan, plan.Id).Error)
	assert.Equal(t, CreditPoolKindYearly, gotPlan.PoolKind)
	assert.Equal(t, WindowModeExempt, gotPlan.WindowMode)

	var gotSub UserSubscription
	require.NoError(t, db.First(&gotSub, sub.Id).Error)
	assert.Equal(t, CreditPoolKindYearly, gotSub.PoolKind)
	assert.Equal(t, WindowModeExempt, gotSub.WindowMode)

	var gotMainSub UserSubscription
	require.NoError(t, db.First(&gotMainSub, mainSub.Id).Error)
	assert.Equal(t, "", gotMainSub.PoolKind, "non-site legacy rows keep pool_kind=''")
	assert.Equal(t, "", gotMainSub.WindowMode, "non-site legacy rows keep window_mode=''")

	assert.True(t, db.Migrator().HasIndex(&UserSubscription{}, "idx_us_site_pool_active"))
	assert.True(t, db.Migrator().HasTable(&SitePoolGrant{}))
}

func TestMainTablePoolKindReadAvoidsMetaQueries(t *testing.T) {
	db := setupMainPoolTestDB(t)
	now := time.Now().Unix()
	sk := "wb-main-nometa"

	plan := SubscriptionPlan{Title: "月付", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "month", DurationValue: 1, PoolKind: CreditPoolKindSubscription, WindowMode: WindowModeExempt}
	require.NoError(t, db.Create(&plan).Error)
	sub1 := UserSubscription{UserId: 778001, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000, Status: "active", StartTime: now, EndTime: now + 30*86400, AmountTotal: 1000, CodingEnabled: true, PoolKind: CreditPoolKindSubscription, WindowMode: WindowModeExempt}
	sub2 := UserSubscription{UserId: 778001, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000, Status: "active", StartTime: now, EndTime: now + 10*86400, AmountTotal: 1000, CodingEnabled: true, PoolKind: CreditPoolKindTopup, WindowMode: WindowModeExempt}
	require.NoError(t, db.Create(&sub1).Error)
	require.NoError(t, db.Create(&sub2).Error)

	// Put a WRONG pool_kind into meta to prove main-table PoolKind is authoritative and meta is not read.
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: sub1.Id, SiteKey: sk, PoolKind: CreditPoolKindTopup}).Error)

	metaHits := 0
	cbName := "test_count_pool_meta_reads"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "site_subscription_pool_meta") {
			metaHits++
		}
	}))
	defer func() { _ = db.Callback().Query().Remove(cbName) }()

	kinds := PoolKindsForUserSubscriptions([]UserSubscription{sub1, sub2})
	assert.Equal(t, CreditPoolKindSubscription, kinds[sub1.Id])
	assert.Equal(t, CreditPoolKindTopup, kinds[sub2.Id])
	assert.Equal(t, CreditPoolKindSubscription, PoolKindOfSubscription(sub1.Id))
	assert.Equal(t, CreditPoolKindSubscription, poolKindOfPlanTx(db, &plan))
	assert.Equal(t, 0, metaHits, "no meta SELECT queries should run when main-table pool_kind is populated")
}

func TestDualWriteSetSitePlanPoolKindAndSetSubscriptionPoolKind(t *testing.T) {
	db := setupMainPoolTestDB(t)
	sk := "wb-dual-write"
	plan := SubscriptionPlan{Title: "月付套餐", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "month", DurationValue: 1}
	require.NoError(t, db.Create(&plan).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return SetSitePlanPoolKindTx(tx, plan.Id, sk, CreditPoolKindTopup)
	}))
	var p SubscriptionPlan
	require.NoError(t, db.First(&p, plan.Id).Error)
	assert.Equal(t, CreditPoolKindTopup, p.PoolKind)
	var pm SitePlanPoolMeta
	require.NoError(t, db.Where("plan_id = ?", plan.Id).First(&pm).Error)
	assert.Equal(t, CreditPoolKindTopup, pm.PoolKind)

	now := time.Now().Unix()
	sub := UserSubscription{UserId: 779001, PlanId: plan.Id, SiteKey: sk, Status: "active", StartTime: now, EndTime: now + 86400, AmountTotal: 100, CodingEnabled: true}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return setSubscriptionPoolKindTx(tx, sub.Id, sk, CreditPoolKindSubscription)
	}))
	var got UserSubscription
	require.NoError(t, db.First(&got, sub.Id).Error)
	assert.Equal(t, CreditPoolKindSubscription, got.PoolKind)
	assert.Equal(t, WindowModeExempt, got.WindowMode)
}

func TestPoolGrantEventsOnPurchaseMergeAndOrderProvenance(t *testing.T) {
	db := setupMainPoolTestDB(t)
	prevDB := DB
	DB = db
	resetSitePoolMainSchemaCacheForTest()
	t.Cleanup(func() { DB = prevDB })

	u := User{Username: "grant_trace_u", Password: "pass123456", Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&u).Error)

	// Create a site profile with enabled model so snapshotModelRatesForPlanJSON freezes rates
	sk := "wb-grant-trace"
	profRow, doc, err := CreateSiteProfileDraft(context.Background(), sk, EcosystemWorkBuddy, sk+".apiduo.cn", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{{PublicID: "m-alias", TargetID: "m-real", Enabled: true, PinCredits: 10, POutCredits: 30}}
	_, _, err = SaveSiteProfileDraft(context.Background(), sk, profRow.LockRevision, doc)
	require.NoError(t, err)

	// Topup plan
	topPlan := SubscriptionPlan{
		Title: "加量包A", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true,
		DurationUnit: "day", DurationValue: 365, TotalAmount: 50_000_000, PriceAmount: 100, Currency: "CNY", PoolKind: CreditPoolKindTopup, WindowMode: WindowModeExempt,
	}
	require.NoError(t, db.Create(&topPlan).Error)
	require.NoError(t, SetSitePlanPoolKindTx(db, topPlan.Id, sk, CreditPoolKindTopup))
	require.NoError(t, db.Model(&SubscriptionPlan{}).Where("id = ?", topPlan.Id).Updates(map[string]any{"pool_kind": CreditPoolKindTopup, "window_mode": WindowModeExempt}).Error)

	// 1) First purchase via CompleteSubscriptionOrder (order context propagated)
	order1 := SubscriptionOrder{UserId: u.Id, PlanId: topPlan.Id, Money: 100, TradeNo: "GRANT_ORDER_001", PaymentProvider: "epay", Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order1).Error)
	_, err = CreateUserSubscriptionFromPlanTx(contextWithSitePoolOrder(db, order1.Id, order1.TradeNo), u.Id, &topPlan, "order")
	require.NoError(t, err)
	// Epay isn't in expectedPaymentProvider check when expectedPaymentProvider=="" so it completes.
	var pool1 UserSubscription
	require.NoError(t, db.Where("user_id = ? AND site_key = ?", u.Id, sk).First(&pool1).Error)
	assert.Equal(t, CreditPoolKindTopup, pool1.PoolKind)
	assert.Equal(t, WindowModeExempt, pool1.WindowMode)
	s5, l5 := EffectiveWindowLimits(&pool1)
	assert.Equal(t, CreditPackWindowQuotaSentinel, s5)
	assert.Equal(t, CreditPackWindowQuotaSentinel, l5)

	var grants []SitePoolGrant
	require.NoError(t, db.Where("user_id = ?", u.Id).Order("id asc").Find(&grants).Error)
	require.Len(t, grants, 1, "first purchase produces 1 purchase grant event")
	assert.Equal(t, "purchase", grants[0].EventKind)
	assert.Equal(t, order1.Id, grants[0].OrderId)
	assert.Equal(t, "GRANT_ORDER_001", grants[0].TradeNo)
	assert.Equal(t, pool1.Id, grants[0].UserSubscriptionId)
	assert.EqualValues(t, 50_000_000, grants[0].DeltaQuota)
	assert.Contains(t, grants[0].SnapshotJson, `"pool_kind":"topup"`)
	assert.Contains(t, grants[0].SnapshotJson, `"quota_per_credit":50000`)

	// 2) Second purchase merges into the same topup pool (temporary row deleted), but grant event persists on target pool
	topPlan2 := topPlan
	topPlan2.Id = 0
	topPlan2.Title = "加量包B"
	require.NoError(t, db.Create(&topPlan2).Error)
	order2 := SubscriptionOrder{UserId: u.Id, PlanId: topPlan2.Id, Money: 100, TradeNo: "GRANT_ORDER_002", Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order2).Error)
	_, err = CreateUserSubscriptionFromPlanTx(contextWithSitePoolOrder(db, order2.Id, order2.TradeNo), u.Id, &topPlan2, "order")
	require.NoError(t, err)

	var subCount int64
	require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ? AND site_key = ?", u.Id, sk).Count(&subCount).Error)
	assert.EqualValues(t, 1, subCount, "both purchases merged into one pool row")

	var poolAfter UserSubscription
	require.NoError(t, db.First(&poolAfter, pool1.Id).Error)
	assert.EqualValues(t, 100_000_000, poolAfter.AmountTotal)

	require.NoError(t, db.Where("user_id = ?", u.Id).Order("id asc").Find(&grants).Error)
	require.Len(t, grants, 2, "merge purchase keeps immutable grant event on surviving pool")
	assert.Equal(t, "merge", grants[1].EventKind)
	assert.Equal(t, pool1.Id, grants[1].UserSubscriptionId, "merge event points to surviving target pool")
	assert.Equal(t, order2.Id, grants[1].OrderId)
	assert.Equal(t, "GRANT_ORDER_002", grants[1].TradeNo)
	assert.EqualValues(t, 50_000_000, grants[1].PrevAmountTotal)
	assert.EqualValues(t, 100_000_000, grants[1].NewAmountTotal)
	assert.EqualValues(t, 50_000_000, grants[1].DeltaQuota)

	// 3) Admin quota adjustment records admin_adjust event with requested vs actual delta
	_, _, err = AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: poolAfter.Id, DeductQuota: 999_999_999, IdempotencyKey: "adj-grant-ev-1-" + fmt.Sprintf("%d", time.Now().UnixNano()),
	})
	// Likely insufficient if max deductible < 999M, so do bounded deduction instead:
	if err == nil {
		t.Fatal("deducting more than pool balance must fail")
	}
	_, _, err = AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: poolAfter.Id, DeductQuota: 1000, IdempotencyKey: "adj-grant-ev-ok-" + fmt.Sprintf("%d", time.Now().UnixNano()),
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("user_id = ? AND event_kind = ?", u.Id, "admin_adjust").Find(&grants).Error)
	require.Len(t, grants, 1)
	assert.EqualValues(t, -1000, grants[0].DeltaQuota)
	assert.EqualValues(t, -1000, grants[0].RequestedDeltaQuota)
}

func TestEffectiveWindowLimitsModes(t *testing.T) {
	s := &UserSubscription{WindowMode: WindowModeExempt, CodingWindow5hQuota: 100, CodingWindowWeekQuota: 500}
	a, b := EffectiveWindowLimits(s)
	assert.Equal(t, CreditPackWindowQuotaSentinel, a)
	assert.Equal(t, CreditPackWindowQuotaSentinel, b)

	s.WindowMode = WindowModeRolling
	a, b = EffectiveWindowLimits(s)
	assert.EqualValues(t, 100, a)
	assert.EqualValues(t, 500, b)

	s.WindowMode = ""
	a, b = EffectiveWindowLimits(s)
	assert.EqualValues(t, 100, a)
	assert.EqualValues(t, 500, b)
}
