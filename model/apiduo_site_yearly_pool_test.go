package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestYearlyPoolCycleAndRenewalCarryOver(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })
	require.NoError(t, EnsureSiteProfileSchema())
	siteDraftMu.Lock()
	siteSnapshotPtr.Store(emptySiteSnapshot())
	siteDraftMu.Unlock()
	t.Cleanup(func() {
		siteDraftMu.Lock()
		siteSnapshotPtr.Store(emptySiteSnapshot())
		siteDraftMu.Unlock()
	})

	ctx := context.Background()
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-yr", EcosystemWorkBuddy, "wb-yr.example.com", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-v4.1-flash", TargetID: "deepseek-v4.1-flash-1214", Enabled: true, PinCredits: 22, POutCredits: 88, PCrCredits: 0.4},
	}

	// Monthly plan (separate pool) vs Yearly plan (10 months price = ¥290, 240,000 credits) vs Topup
	monthPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-yr", SitePlanUpsertInput{
		Title: "轻享月付", SalePriceCNY: 29, SalePriceFen: 2900, TotalQuota: 20_000 * 50_000,
		Concurrency: 4, TokenLimit: 5, Enabled: true, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, PoolKind: CreditPoolKindSubscription,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214"},
	})
	require.NoError(t, err)
	yearPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-yr", SitePlanUpsertInput{
		Title: "轻享年付", SalePriceCNY: 290, SalePriceFen: 29000, TotalQuota: 240_000 * 50_000,
		Concurrency: 4, TokenLimit: 5, Enabled: true, DurationUnit: SubscriptionDurationYear, DurationValue: 1, PoolKind: CreditPoolKindYearly,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214"},
	})
	require.NoError(t, err)
	assert.Equal(t, "year", yearPlan.DurationUnit, "yearly plan row must have duration_unit=year")
	assert.Equal(t, CreditPoolKindYearly, PoolKindOfPlan(yearPlan.Id))

	doc.PlanIDs = []int{monthPlan.Id, yearPlan.Id}
	doc.Settlement.Methods = []string{"alipay", "wechat"}
	fresh, err := GetSiteProfileByKey(ctx, "wb-yr")
	require.NoError(t, err)
	_, norm, err := SaveSiteProfileDraft(ctx, "wb-yr", fresh.LockRevision, doc)
	require.NoError(t, err)
	fresh2, err := GetSiteProfileByKey(ctx, "wb-yr")
	require.NoError(t, err)
	pfItems, _, err := PreflightSiteDoc(ctx, norm, true)
	require.NoError(t, err)
	for _, it := range pfItems {
		assert.NotEqual(t, "plan_price_inverted", it.Code, it.Text)
	}
	_, _, err = PublishSiteProfile(ctx, "wb-yr", fresh2.LockRevision, &norm, "yr", "tester")
	require.NoError(t, err)

	user := User{Username: "yr-buyer", Password: "x", Role: 1, Status: 1}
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
	require.NotEqual(t, ms.Id, ys.Id, "monthly subscription pool and yearly pool must be separate rows")
	assert.Equal(t, CreditPoolKindYearly, PoolKindOfSubscription(ys.Id))
	assert.EqualValues(t, 240_000*50_000, ys.AmountTotal)

	daysYr := float64(ys.EndTime-ys.StartTime) / 86400
	assert.InDelta(t, 365, daysYr, 2, "yearly plan must grant full 12 months (1 year) validity")

	// Renew yearly -> merges into SAME yearly pool, extends 1 year from current end, carries unused quota over
	ys2 := buy(yearPlan)
	assert.Equal(t, ys.Id, ys2.Id)
	assert.EqualValues(t, 480_000*50_000, ys2.AmountTotal, "renewal accumulates into yearly pool without touching monthly pool")
	daysYr2 := float64(ys2.EndTime-time.Now().Unix()) / 86400
	assert.InDelta(t, 730, daysYr2, 3, "extension from current end adds 1 year on top of remaining 1 year (~2 years total)")

	// Monthly pool untouched
	var msReload UserSubscription
	require.NoError(t, db.First(&msReload, ms.Id).Error)
	assert.EqualValues(t, 20_000*50_000, msReload.AmountTotal)
}
