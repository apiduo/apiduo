package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolKindOfSubscriptionAndAdjustAuditSafety(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })
	sitePoolTablesMu.Lock()
	sitePoolTablesReadyFor = nil
	sitePoolTablesMu.Unlock()
	t.Cleanup(func() {
		sitePoolTablesMu.Lock()
		sitePoolTablesReadyFor = nil
		sitePoolTablesMu.Unlock()
	})
	require.NoError(t, DB.AutoMigrate(&SubscriptionPlan{}, &UserSubscription{}, &SiteSubscriptionPoolMeta{}, &SitePlanPoolMeta{}, &CodingPlanReservation{}))
	require.NoError(t, EnsureSitePoolQuotaAdjustmentTable())
	_ = ensureSitePoolTables()

	sk := "wb-pool-safety"
	defer func() {
		DB.Where("site_key = ?", sk).Delete(&UserSubscription{})
		DB.Where("site_key = ?", sk).Delete(&SubscriptionPlan{})
		DB.Where("site_key = ?", sk).Delete(&SiteSubscriptionPoolMeta{})
		DB.Where("site_key = ?", sk).Delete(&SitePlanPoolMeta{})
		DB.Where("site_key = ?", sk).Delete(&SitePoolQuotaAdjustment{})
	}()

	now := time.Now().Unix()
	// Monthly subscription plan with duration_unit='month' and NO meta row in plan_pool_meta or subscription_pool_meta:
	// previously PoolKindOfSubscription fell back to '' (SiteKey empty fake struct) and then got normalized to 'topup'!
	plan := SubscriptionPlan{
		Title: "缺meta月付", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true,
		DurationUnit: "month", DurationValue: 1, PriceAmount: 29, Currency: "CNY",
	}
	require.NoError(t, DB.Create(&plan).Error)
	sub := UserSubscription{
		UserId: 987656, PlanId: plan.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 30*86400, AmountTotal: 100, AmountUsed: 0,
		CodingEnabled: true, CodingWindow5hQuota: CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: CreditPackWindowQuotaSentinel,
	}
	require.NoError(t, DB.Create(&sub).Error)
	// Explicitly ensure NO meta rows exist for this subscription or plan
	DB.Where("user_subscription_id = ?", sub.Id).Delete(&SiteSubscriptionPoolMeta{})
	DB.Where("plan_id = ?", plan.Id).Delete(&SitePlanPoolMeta{})

	gotKind := PoolKindOfSubscription(sub.Id)
	assert.Equal(t, CreditPoolKindSubscription, gotKind, "monthly plan missing meta must fall back to subscription via real SiteKey+PlanId, not topup")

	// AdjustSitePoolQuota requires non-empty idempotency_key
	_, _, err := AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductQuota: 10, IdempotencyKey: "   ",
	})
	require.Error(t, err, "empty idempotency_key must be rejected")

	// Normal deduction records exact negative delta (-30)
	_, rec, err := AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductQuota: 30, IdempotencyKey: "adj-safe-1",
	})
	require.NoError(t, err)
	assert.EqualValues(t, -30, rec.DeltaQuota)
	assert.EqualValues(t, 70, rec.NewAmountTotal)

	// Idempotent replay with same key does not deduct again
	_, rec2, err := AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductQuota: 30, IdempotencyKey: "adj-safe-1",
	})
	require.NoError(t, err)
	assert.Equal(t, rec.ID, rec2.ID)
	var cur UserSubscription
	require.NoError(t, DB.Where("id = ?", sub.Id).First(&cur).Error)
	assert.EqualValues(t, 70, cur.AmountTotal)

	// Boundary: pool with AmountTotal=2, AmountUsed=0 -> MaxDeductible=2; deducting 2 lands at min(2,...) then clamps to >=1 -> newTotal=1, actual delta=-1 (not -2).
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{"amount_total": 2, "amount_used": 0}).Error)
	_, rec3, err := AdjustSitePoolQuota(context.Background(), SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductQuota: 2, IdempotencyKey: "adj-safe-full-1",
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rec3.NewAmountTotal)
	assert.EqualValues(t, -1, rec3.DeltaQuota, "audit delta_quota must reflect actual applied change (-1 when clamped to 1), not requested (-2)")
}
