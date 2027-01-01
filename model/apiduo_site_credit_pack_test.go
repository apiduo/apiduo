package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPureCreditPackMergeAndValidityExtension(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })
	truncateTables(t)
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
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-pack", EcosystemWorkBuddy, "wb-pack.example.com", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-v4.1-flash", TargetID: "deepseek-v4.1-flash-1214", Enabled: true, PinCredits: 22, POutCredits: 88, PCrCredits: 0.4},
	}

	packA, err := UpsertSiteCodingPlanTx(ctx, "wb-pack", SitePlanUpsertInput{
		Title: "积分包 10,000", SalePriceCNY: 19.9, SalePriceFen: 1990, TotalQuota: 500_000_000,
		Concurrency: 3, TokenLimit: 5, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 365, PoolKind: CreditPoolKindTopup,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214"},
	})
	require.NoError(t, err)
	assert.Equal(t, CreditPackWindowQuotaSentinel, packA.CodingWindow5hQuota)
	assert.Equal(t, CreditPackWindowQuotaSentinel, packA.CodingWindowWeekQuota)

	packB, err := UpsertSiteCodingPlanTx(ctx, "wb-pack", SitePlanUpsertInput{
		Title: "积分包 40,000", SalePriceCNY: 69, SalePriceFen: 6900, TotalQuota: 2_000_000_000,
		Concurrency: 10, TokenLimit: 10, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 365, PoolKind: CreditPoolKindTopup,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214"},
	})
	require.NoError(t, err)

	doc.PlanIDs = []int{packA.Id, packB.Id}
	doc.Settlement.Methods = []string{"alipay", "wechat"}
	latestFresh, err := GetSiteProfileByKey(ctx, "wb-pack")
	require.NoError(t, err)
	newLock, norm, err := SaveSiteProfileDraft(ctx, "wb-pack", latestFresh.LockRevision, doc)
	require.NoError(t, err)
	_, _, err = PublishSiteProfile(ctx, "wb-pack", newLock, &norm, "sync packs", "tester")
	require.NoError(t, err)

	// Create user directly in DB (no password needed)
	user := User{Username: "pack-buyer", Password: "x", Role: 1, Status: 1}
	require.NoError(t, db.Create(&user).Error)

	// 1) Buy pack A (first purchase)
	var subA *UserSubscription
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		subA, err = CreateUserSubscriptionFromPlanTx(tx, user.Id, packA, "order")
		return err
	}))
	require.NotNil(t, subA)
	assert.EqualValues(t, 500_000_000, subA.AmountTotal)
	assert.EqualValues(t, CreditPackWindowQuotaSentinel, subA.CodingWindow5hQuota)
	assert.EqualValues(t, CreditPackWindowQuotaSentinel, subA.CodingWindowWeekQuota)
	now := time.Now().Unix()
	daysValid := float64(subA.EndTime-now) / 86400.0
	assert.InDelta(t, 365, daysValid, 1.0, "first credit pack validity should be ~365 days")

	// Bind an sk-coding token to subA
	tok := &CodingPlanToken{UserId: user.Id, UserSubscriptionId: subA.Id, TokenHash: "hash-pack1234567890", TokenPrefix: "sk-codin", Name: "wb-key", Status: "active"}
	require.NoError(t, db.Create(tok).Error)

	// Advance time by 10 days to verify extension from current end_time
	targetNewEndBefore := time.Now().Add(10 * 24 * time.Hour).Unix()
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", subA.Id).Update("end_time", targetNewEndBefore).Error)

	// Simulate partial usage: 200,000,000 quota used
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", subA.Id).Update("amount_used", int64(200_000_000)).Error)

	// 2) Buy pack B (cross-plan repeat purchase): must merge into subA's pool ID
	var subAfter *UserSubscription
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		subAfter, err = CreateUserSubscriptionFromPlanTx(tx, user.Id, packB, "order")
		return err
	}))
	require.NotNil(t, subAfter)
	assert.Equal(t, subA.Id, subAfter.Id, "repeat credit pack purchase must merge into existing pool ID so old sk-coding tokens keep working")
	assert.EqualValues(t, 2_500_000_000, subAfter.AmountTotal, "credit pool total = 500M + 2B = 2.5B")
	assert.EqualValues(t, 200_000_000, subAfter.AmountUsed, "used credits remain deducted from pool")
	// Validity extended from old EndTime (now+10d) + 365d ≈ now+375d
	daysAfter := float64(subAfter.EndTime-now) / 86400.0
	assert.InDelta(t, 375, daysAfter, 2.0, "validity extends from prior end time plus 365 days")

	// Only 1 user_subscription row exists for this site
	var cnt int64
	require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ? AND site_key = ?", user.Id, "wb-pack").Count(&cnt).Error)
	assert.EqualValues(t, 1, cnt)

	// Old token still authenticates against the merged subscription
	loadedTok := tok
	loadedSub, err := GetCodingPlanSubscriptionForToken(loadedTok, time.Now().Unix())
	require.NoError(t, err)
	assert.Equal(t, subA.Id, loadedSub.Id)
	assert.EqualValues(t, 2_500_000_000, loadedSub.AmountTotal)
	assert.Equal(t, 10, loadedSub.CodingConcurrencyLimit, "concurrency cap upgrades to max of packs")

	// 3) Main-site plan (site_key="") must NOT be merged or window-exempted
	mainPlan := &SubscriptionPlan{
		Title: "Main coding plan", PriceAmount: 49, Enabled: true, CodingEnabled: true,
		DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1_000_000,
		CodingWindow5hQuota: 100_000, CodingWindowWeekQuota: 500_000, CodingWindowShortSeconds: 18000, CodingWindowLongSeconds: 604800,
		CodingConcurrencyLimit: 2, CodingTokenLimit: 3, CodingModelPrefixes: EncodeCodingStringList([]string{"kimi-*"}),
		QuotaResetPeriod: SubscriptionResetNever,
	}
	require.NoError(t, db.Create(mainPlan).Error)
	var mainSub *UserSubscription
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		mainSub, err = CreateUserSubscriptionFromPlanTx(tx, user.Id, mainPlan, "order")
		return err
	}))
	assert.NotEqual(t, subA.Id, mainSub.Id)
	assert.EqualValues(t, 100_000, mainSub.CodingWindow5hQuota)
}
