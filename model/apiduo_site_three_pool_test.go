package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestThreePoolKindsCoexistAndPoolTypePriority(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })
	sitePoolTablesMu.Lock()
	sitePoolTablesReadyFor = nil
	sitePoolTablesMu.Unlock()
	require.NoError(t, EnsureSiteProfileSchema())
	siteDraftMu.Lock()
	siteSnapshotPtr.Store(emptySiteSnapshot())
	siteDraftMu.Unlock()
	t.Cleanup(func() {
		siteDraftMu.Lock()
		siteSnapshotPtr.Store(emptySiteSnapshot())
		siteDraftMu.Unlock()
		sitePoolTablesMu.Lock()
		sitePoolTablesReadyFor = nil
		sitePoolTablesMu.Unlock()
	})

	ctx := context.Background()
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-tri", EcosystemWorkBuddy, "wb-tri.example.com", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-public", TargetID: "deepseek-target", Enabled: true, PinCredits: 22, POutCredits: 88, PCrCredits: 0.4},
		{PublicID: "kimi-only-topup", TargetID: "kimi-topup-target", Enabled: true, PinCredits: 324, POutCredits: 1620, PCrCredits: 32.4},
	}

	// Explicit pool_kind conflicting with duration_unit is rejected (no silent override of caller mistake)
	_, conflictErr := UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "冲突月付", SalePriceCNY: 69, SalePriceFen: 6900, TotalQuota: 52_000 * 50_000,
		PoolKind: CreditPoolKindSubscription, DurationUnit: SubscriptionDurationDay, DurationValue: 365,
	})
	require.Error(t, conflictErr)

	monthPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "月付订阅", SalePriceCNY: 69, SalePriceFen: 6900, TotalQuota: 52_000 * 50_000,
		Concurrency: 4, TokenLimit: 5, Enabled: true, PoolKind: CreditPoolKindSubscription,
		// DurationUnit omitted -> pinned to month/1 by pool_kind
		TargetPrefixes: []string{"deepseek-target"},
	})
	require.NoError(t, err)
	assert.Equal(t, SubscriptionDurationMonth, monthPlan.DurationUnit)
	assert.Equal(t, 1, monthPlan.DurationValue)

	yearPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "年付订阅", SalePriceCNY: 690, SalePriceFen: 69000, TotalQuota: 624_000 * 50_000,
		Concurrency: 4, TokenLimit: 5, Enabled: true, PoolKind: CreditPoolKindYearly,
		TargetPrefixes: []string{"deepseek-target"},
	})
	require.NoError(t, err)
	assert.Equal(t, SubscriptionDurationYear, yearPlan.DurationUnit)
	assert.Equal(t, 1, yearPlan.DurationValue)

	topPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "积分加量包", SalePriceCNY: 19.9, SalePriceFen: 1990, TotalQuota: 6_000 * 50_000,
		Concurrency: 3, TokenLimit: 5, Enabled: true, PoolKind: CreditPoolKindTopup,
		TargetPrefixes: []string{"kimi-topup-target", "deepseek-target"},
	})
	require.NoError(t, err)
	assert.Equal(t, SubscriptionDurationDay, topPlan.DurationUnit)
	assert.Equal(t, CreditPackDefaultValidityDays, topPlan.DurationValue)

	fresh, err := GetSiteProfileByKey(ctx, "wb-tri")
	require.NoError(t, err)
	doc.PlanIDs = []int{monthPlan.Id, yearPlan.Id, topPlan.Id}
	doc.Settlement.Methods = []string{"alipay"}
	_, norm, err := SaveSiteProfileDraft(ctx, "wb-tri", fresh.LockRevision, doc)
	require.NoError(t, err)
	fresh2, err := GetSiteProfileByKey(ctx, "wb-tri")
	require.NoError(t, err)
	_, _, err = PublishSiteProfile(ctx, "wb-tri", fresh2.LockRevision, &norm, "tri", "tester")
	require.NoError(t, err)

	// Invalid pool_kind rejected explicitly
	_, err = UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "坏池类型", SalePriceCNY: 10, TotalQuota: 100000, PoolKind: "unknown_pool",
	})
	require.Error(t, err)
	_, err = UpsertSiteCodingPlanTx(ctx, "wb-tri", SitePlanUpsertInput{
		Title: "topup带month", SalePriceCNY: 10, TotalQuota: 100000, PoolKind: CreditPoolKindTopup, DurationUnit: SubscriptionDurationMonth,
	})
	require.Error(t, err)

	// Optimistic locking
	_, lockRev, err := UpsertSiteCodingPlanWithLock(ctx, "wb-tri", SitePlanUpsertInput{
		PlanID: topPlan.Id, Title: topPlan.Title, SalePriceCNY: 19.9, SalePriceFen: 1990, TotalQuota: 6_000 * 50_000,
		Concurrency: 3, TokenLimit: 5, Enabled: true, PoolKind: CreditPoolKindTopup,
		TargetPrefixes: []string{"deepseek-target", "kimi-topup-target"},
	}, 999999)
	require.ErrorIs(t, err, ErrSiteProfileVersionConflict)
	require.Positive(t, lockRev)

	// Buy all 3 pools + topup again
	user := User{Username: "tri-buyer", Password: "x", Role: 1, Status: 1}
	require.NoError(t, db.Create(&user).Error)
	buy := func(p *SubscriptionPlan) *UserSubscription {
		var s *UserSubscription
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var e error
			s, e = CreateUserSubscriptionFromPlanTx(tx, user.Id, p, "order")
			return e
		}))
		return s
	}
	ms := buy(monthPlan)
	ys := buy(yearPlan)
	ts := buy(topPlan)
	ts2 := buy(topPlan)
	require.Equal(t, ts.Id, ts2.Id, "topup merges into topup pool")
	require.NotEqual(t, ms.Id, ts.Id)
	require.NotEqual(t, ys.Id, ts.Id)
	require.NotEqual(t, ms.Id, ys.Id)
	assert.Equal(t, CreditPoolKindSubscription, PoolKindOfSubscription(ms.Id))
	assert.Equal(t, CreditPoolKindYearly, PoolKindOfSubscription(ys.Id))
	assert.Equal(t, CreditPoolKindTopup, PoolKindOfSubscription(ts.Id))

	// Monthly end_time ~30 days, topup end_time ~365 days. Even though topup expires later, subscription comes first.
	// Make TOPUP expire EARLIER than subscription to prove pool-type priority beats end_time!
	soon := time.Now().Add(24 * time.Hour).Unix()
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", ts.Id).Update("end_time", soon).Error)

	pools := ActiveSitePoolsForUser(user.Id, "wb-tri")
	require.Len(t, pools, 3)
	assert.Equal(t, ms.Id, pools[0].Id)
	assert.Equal(t, ys.Id, pools[1].Id)
	assert.Equal(t, ts.Id, pools[2].Id)

	// 1) deepseek is covered by all three -> subscription pool wins regardless of expiry times
	tok := &CodingPlanToken{UserId: user.Id, UserSubscriptionId: ts.Id} // token initially bound to TOPUP pool
	chosen := ResolveSiteCreditPoolForToken(tok, ts, "deepseek-target", 1000)
	require.NotNil(t, chosen)
	assert.Equal(t, ms.Id, chosen.Id, "subscription pool always charged before topup even if token is bound to topup")

	// 2) kimi-only-topup is ONLY in topup pool allowlist -> topup pool chosen (whitelist-aware)
	chosenKimi := ResolveSiteCreditPoolForToken(tok, ms, "kimi-topup-target", 1000)
	require.NotNil(t, chosenKimi)
	assert.Equal(t, ts.Id, chosenKimi.Id, "pool not covering model is skipped for one that covers it")

	// 3) subscription pool exhausted -> yearly pool (NOT topup!) charged next
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", ms.Id).Update("amount_used", ms.AmountTotal).Error)
	chosenAfterMs := ResolveSiteCreditPoolForToken(tok, ms, "deepseek-target", 1000)
	require.NotNil(t, chosenAfterMs)
	assert.Equal(t, ys.Id, chosenAfterMs.Id, "after monthly pool exhausted, yearly pool is next before topup pool")

	// 4) yearly also exhausted -> topup pool takes over
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", ys.Id).Update("amount_used", ys.AmountTotal).Error)
	chosenAfterYs := ResolveSiteCreditPoolForToken(tok, ms, "deepseek-target", 1000)
	require.NotNil(t, chosenAfterYs)
	assert.Equal(t, ts.Id, chosenAfterYs.Id, "after subscription pools exhausted, topup pool takes over")
	// Returned pool must carry ONLY its own whitelist (not blended with subscription rates)
	assert.False(t, sitePoolAllowsModel(chosenAfterYs, "nonexistent-model"))

	// 5) Renew monthly pool -> end_time extends ~60 days, still subscription pool id (same row), topup untouched
	tsBeforeRenew, _ := getUserSubByID(t, db, ts.Id)
	msRenew := buy(monthPlan)
	assert.Equal(t, ms.Id, msRenew.Id)
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", ms.Id).Update("amount_used", 0).Error)
	tsAfterRenew, _ := getUserSubByID(t, db, ts.Id)
	assert.Equal(t, tsBeforeRenew.AmountTotal, tsAfterRenew.AmountTotal)
	assert.Equal(t, tsBeforeRenew.EndTime, tsAfterRenew.EndTime)
}
