package model

import (
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func codingBudgetRequest(t *testing.T, mode string) (UserSubscription, *CodingPlanSeatView, CodingPlanAdmissionRequest) {
	t.Helper()
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats = 2
		s.AmountTotal, s.CodingWindow5hQuota, s.CodingWindowWeekQuota = 5000, 5000, 5000
	}).sub
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "dev", Kind: "project", BudgetMode: mode, BudgetQuota: 1000})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "dev", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "dev", 799)
	req.TokenId = token.Id
	return sub, seat, req
}

func TestCodingPlanBudgetThresholds(t *testing.T) {
	for _, mode := range []string{"soft", "enforced"} {
		t.Run(mode, func(t *testing.T) {
			sub, seat, req := codingBudgetRequest(t, mode)
			_, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			for _, tc := range []struct {
				delta      int64
				thresholds []int
			}{{0, []int{}}, {1, []int{80}}, {149, []int{80}}, {1, []int{80, 95}}, {50, []int{80, 95, 100}}} {
				if tc.delta > 0 {
					require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, tc.delta))
				}
				var got []int
				require.NoError(t, DB.Model(&CodingPlanSeatBudgetAlert{}).Order("threshold").Pluck("threshold", &got).Error)
				assert.Equal(t, tc.thresholds, got)
			}
			require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
			var alerts []CodingPlanSeatBudgetAlert
			require.NoError(t, DB.Order("threshold").Find(&alerts).Error)
			require.Len(t, alerts, 3)
			for _, a := range alerts {
				assert.Equal(t, sub.StartTime, a.CycleStart)
				assert.Equal(t, seat.Id, a.SeatId)
				assert.Equal(t, "pending", a.Status)
				assert.Equal(t, a.Threshold, a.Percent)
				assert.EqualValues(t, a.Threshold*10, a.UsedQuota)
				assert.EqualValues(t, 1000, a.BudgetQuota)
			}
		})
	}
}

func TestCodingPlanBudgetRetraction(t *testing.T) {
	sub, _, req := codingBudgetRequest(t, "soft")
	req.Amount = 100
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
	for i, amount := range []int64{750, 720, 720, 1100} {
		req.RequestId, req.Amount = []string{"first", "second", "again", "new"}[i], amount
		if i == 3 {
			require.NoError(t, DB.Model(&sub).Update("start_time", sub.StartTime-1).Error)
		}
		_, err = PreConsumeCodingPlanSubscription(req)
		require.NoError(t, err)
		var rows []CodingPlanSeatBudgetAlert
		require.NoError(t, DB.Order("id").Find(&rows).Error)
		if i == 3 {
			require.Len(t, rows, 4)
			assert.Equal(t, "sent", rows[0].Status)
			assert.NotEqual(t, rows[0].CycleStart, rows[1].CycleStart)
			assert.Equal(t, 120, rows[3].Percent)
			break
		}
		require.Len(t, rows, 1)
		if i == 1 {
			require.NoError(t, DB.Model(&rows[0]).Update("status", "sent").Error)
		}
		if i == 2 {
			assert.Equal(t, "sent", rows[0].Status)
		}
		require.NoError(t, RefundCodingPlanSubscription(req.RequestId))
		var n int64
		require.NoError(t, DB.Model(&CodingPlanSeatBudgetAlert{}).Where("status = ?", "pending").Count(&n).Error)
		assert.Zero(t, n)
	}
}

func TestCodingPlanBudgetIneligibleAndLargeAmounts(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	for i, s := range []CodingPlanSeat{
		{Kind: "legacy", BudgetMode: "soft", BudgetQuota: 10},
		{Status: "archived", BudgetMode: "soft", BudgetQuota: 10},
		{BudgetMode: "shared", BudgetQuota: 10},
		{BudgetMode: "enforced"},
		{BudgetMode: "soft", BudgetQuota: math.MaxInt64 / 5},
	} {
		s.UserSubscriptionId = sub.Id
		require.NoError(t, DB.Create(&s).Error)
		e := codingEvent(&sub, &CodingPlanReservation{SeatId: s.Id}, "correction", "")
		e.SettledDelta = 20
		if i == 4 {
			e.SettledDelta = s.BudgetQuota - 1
		}
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return postCodingUsage(tx, &sub, e) }))
	}
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return correctCodingUsage(tx, &sub, 1) }))
	var rows []CodingPlanSeatBudgetAlert
	require.NoError(t, DB.Order("threshold").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, 80, rows[0].Threshold)
	assert.Equal(t, 95, rows[1].Threshold)
	assert.Equal(t, 99, rows[1].Percent)
}

func TestCodingPlanBudgetAlertWriteFailure(t *testing.T) {
	sub, _, req := codingBudgetRequest(t, "soft")
	req.Amount = 1200
	const hook = "coding_budget_write_error"
	require.NoError(t, DB.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "coding_plan_seat_budget_alerts" {
			tx.AddError(errors.New("alert failure"))
		}
	}))
	defer func() { assert.NoError(t, DB.Callback().Create().Remove(hook)) }()
	_, err := PreConsumeCodingPlanSubscription(req)
	require.ErrorContains(t, err, "alert failure")
	for _, table := range []any{&CodingPlanSeatBudgetAlert{}, &CodingPlanUsageEvent{}, &CodingPlanReservation{}, &CodingPlanSeatUsage{}} {
		var n int64
		require.NoError(t, DB.Model(table).Count(&n).Error)
		assert.Zero(t, n)
	}
	assert.Zero(t, getSubscriptionResetSub(t, sub.Id).AmountUsed)
}
