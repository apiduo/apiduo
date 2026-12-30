package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListUserCodingSummariesWithLiveGateWindowUsage(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		// Short window strictly smaller than long window -> independent short window.
		s.CodingWindow5hQuota = 30
		s.CodingWindowWeekQuota = 100
		s.AmountTotal = 120
		s.CodingTokenLimit = 4
	})

	// Create a token and run two real pre-consumptions so Gate Lua writes window usage.
	tok := &CodingPlanToken{
		UserId: fx.sub.UserId, UserSubscriptionId: fx.sub.Id,
		Name: "e2e-key", TokenHash: "hash-uc-1", TokenPrefix: "sk-cod",
		Status: CodingPlanTokenStatusActive,
	}
	require.NoError(t, DB.Create(tok).Error)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "uc-sum-req-1", 12))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "uc-sum-req-2", 7))
	require.NoError(t, err)

	// Also seed an expired subscription for the same user to verify split accounting.
	expSub := UserSubscription{
		UserId: fx.sub.UserId, PlanId: fx.sub.PlanId,
		StartTime: fx.sub.StartTime - 86400*40, EndTime: fx.sub.StartTime - 86400*10,
		Status: "expired", AmountTotal: 120, AmountUsed: 80,
		CodingEnabled: true, CodingWindow5hQuota: 30, CodingWindowWeekQuota: 100,
	}
	require.NoError(t, DB.Create(&expSub).Error)

	m := ListUserCodingSummaries(context.Background(), []int{fx.sub.UserId})
	s := m[fx.sub.UserId]
	require.NotNil(t, s)
	assert.Equal(t, 1, s.ActiveCount)
	assert.Equal(t, 2, s.TotalCount)
	assert.True(t, s.HasAnySub)
	assert.True(t, s.WindowAvailable, "live miniredis gate usage should be readable")
	assert.EqualValues(t, 19, s.ShortWindowUsed)
	assert.EqualValues(t, 19, s.LongWindowUsed)
	// 19/30 (63%) > 19/120 (15%)，峰值窗口应选中短窗。
	assert.Equal(t, "short", s.PeakWindowKind)
	assert.EqualValues(t, 19, s.PeakWindowUsed)
	assert.EqualValues(t, 30, s.PeakWindowQuota)
	assert.EqualValues(t, 120, s.AmountTotal)
	assert.EqualValues(t, 19, s.AmountUsed)
	assert.EqualValues(t, 99, s.AllTimeUsedQuota) // 19 active + 80 expired
	assert.Equal(t, 1, s.TokenActive)
	assert.Equal(t, 4, s.TokenLimit)
	assert.Equal(t, int(19*100/30), s.ShortWindowPct)
}

func TestListUserCodingSummariesDoesNotAverageMultiSubscriptionWindows(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingWindow5hQuota = 100
		s.CodingWindowWeekQuota = 1000
		s.AmountTotal = 1000
	})
	// Second active subscription for the same user: huge unused Max window.
	sub2 := fx.sub
	sub2.Id = 0
	plan2 := fx.plan
	plan2.Id = 0
	plan2.Title = "Max"
	require.NoError(t, DB.Create(&plan2).Error)
	sub2.PlanId = plan2.Id
	sub2.CodingWindow5hQuota = 10000
	sub2.CodingWindowWeekQuota = 10000
	sub2.AmountTotal = 10000
	require.NoError(t, DB.Create(&sub2).Error)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "peak-req-1", 90))
	require.NoError(t, err)

	m := ListUserCodingSummaries(context.Background(), []int{fx.sub.UserId})
	s := m[fx.sub.UserId]
	require.NotNil(t, s)
	assert.Equal(t, 2, s.ActiveCount)
	assert.True(t, s.WindowAvailable)
	assert.Equal(t, "short", s.PeakWindowKind)
	assert.Equal(t, "Pro", s.PeakPlanTitle)
	assert.Equal(t, 90, s.PeakWindowPct)
}
