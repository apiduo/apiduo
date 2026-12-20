package model

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodingPlanLedgerLifecycle(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats = 2
	})
	sub := fx.sub
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "seat", Kind: "project"})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "key", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "ledger", 10)
	req.TokenId = token.Id
	req.ModelName = "demo"
	check := func(r, s int64) {
		t.Helper()
		require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
		var usage CodingPlanSeatUsage
		require.NoError(t, DB.Where("seat_id = ?", seat.Id).First(&usage).Error)
		assert.Equal(t, r, usage.ReservedQuota)
		assert.Equal(t, s, usage.SettledQuota)
		list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
		require.NoError(t, err)
		require.Len(t, list.Seats, 1)
		view := list.Seats[0]
		assert.True(t, view.UsageAvailable)
		assert.Equal(t, s, view.UsedQuota)
		assert.Equal(t, r, view.ReservedQuota)
		assert.Equal(t, r+s, view.OccupiedQuota)
		require.NoError(t, DB.First(&sub, sub.Id).Error)
		assert.Equal(t, r+s, sub.AmountUsed)
	}
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	check(10, 0)
	require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, 5))
	check(15, 0)
	require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, -2))
	check(13, 0)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { assert.NoError(t, SettleCodingPlanReservation(req.RequestId, 3)) })
	}
	wg.Wait()
	check(0, 16)
	task := &Task{TaskID: "test-task", UserId: sub.UserId, Quota: 16, Group: "coding", PrivateData: TaskPrivateData{SubscriptionId: sub.Id, BillingSource: "subscription", Execution: &TaskExecutionSnapshot{RequestID: req.RequestId}}}
	insertTask(t, task)
	delta, err := task.SettleQuota(t.Context(), 18)
	require.NoError(t, err)
	assert.Equal(t, 2, delta)
	check(0, 18)
	require.NoError(t, task.RefundFunding(t.Context()))
	check(0, 0)
	req.RequestId = "orphan"
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", req.RequestId).Update("updated_at", GetDBTimestamp()-10000).Error)
	n, err := SweepStaleCodingPlanReservations(0, 0)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	check(0, 0)
	for range 2 {
		require.NoError(t, SettleCodingPlanReservation(req.RequestId, -2))
	}
	check(0, 8)
	var events []CodingPlanUsageEvent
	require.NoError(t, DB.Order("id").Find(&events).Error)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.EventType)
		if e.SeatId > 0 {
			assert.Equal(t, "demo", e.ModelName)
			assert.Equal(t, token.Id, e.CodingTokenId)
		}
	}
	assert.Equal(t, []string{"reserve", "reserve_adjust", "reserve_adjust", "settle", "task_adjust", "task_refund", "reserve", "refund", "late_settle"}, kinds)
}

func TestCodingPlanEnforcedBudgetMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).Updates(map[string]any{"coding_team_seats": 3, "coding_rpm_limit": 10}).Error)
			seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "limited", Kind: "project", BudgetMode: "enforced", BudgetQuota: 10})
			require.NoError(t, err)
			token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "tool", 0, nil)
			require.NoError(t, err)
			req := admissionRequest(sub, "over", 11)
			req.TokenId = token.Id
			_, err = PreConsumeCodingPlanSubscription(req)
			assertCodingGateError(t, err, "coding_seat_budget_exhausted", 403)
			assertCodingAdmissionRejected(t, sub)
			var count int64
			require.NoError(t, db.Model(&CodingPlanUsageEvent{}).Count(&count).Error)
			assert.Zero(t, count)
			req.Amount = 10
			var wg sync.WaitGroup
			results := make(chan string, 2)
			for _, id := range []string{"one", "two"} {
				wg.Go(func() {
					r := req
					r.RequestId = id
					_, err := PreConsumeCodingPlanSubscription(r)
					if err == nil {
						results <- id
						return
					}
					var g *CodingPlanGateError
					if assert.ErrorAs(t, err, &g) {
						assert.Equal(t, "coding_seat_budget_exhausted", g.Code)
					}
				})
			}
			wg.Wait()
			close(results)
			require.Len(t, results, 1)
			require.NoError(t, RefundCodingPlanSubscription(<-results))
			req.RequestId = "exact"
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation(req.RequestId, 3))
			req.RequestId = "next"
			req.Amount = 1
			_, err = PreConsumeCodingPlanSubscription(req)
			assertCodingGateError(t, err, "coding_seat_budget_exhausted", 403)
			for _, mode := range []string{"soft", "shared"} {
				s, err := UpdateCodingPlanSeat(sub.UserId, sub.Id, seat.Id, CodingPlanSeatPatch{BudgetMode: &mode})
				require.NoError(t, err)
				assert.Equal(t, mode, s.BudgetMode)
				req.RequestId = mode
				_, err = PreConsumeCodingPlanSubscription(req)
				require.NoError(t, err)
				require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, 10))
				require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, -10))
			}
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 15, sub.AmountUsed)
			require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
		})
	}
}

func TestAdjustCodingPlanWindowUsageSeatBudgetMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).Update("coding_team_seats", 2).Error)
			seat, req := codingGateSeat(t, sub, "prior", 2)
			require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Updates(map[string]any{"budget_mode": CodingSeatBudgetEnforced, "budget_quota": 40}).Error)
			req.Amount = 10
			_, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("prior", 0))
			req.RequestId = "current"
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			var before CodingPlanSeatUsage
			require.NoError(t, db.First(&before).Error)
			require.EqualValues(t, 10, before.ReservedQuota)
			require.EqualValues(t, 10, before.SettledQuota)
			err = AdjustCodingPlanWindowUsage("current", 30)
			assertCodingGateError(t, err, "coding_seat_budget_exhausted", 403)
			var after CodingPlanSeatUsage
			require.NoError(t, db.First(&after).Error)
			assert.Equal(t, before, after)
			var reservation CodingPlanReservation
			require.NoError(t, db.Where("request_id = ?", "current").First(&reservation).Error)
			assert.EqualValues(t, 10, reservation.ReservedQuota)
			assert.Equal(t, 1, reservation.Revision)
			var record SubscriptionPreConsumeRecord
			require.NoError(t, db.Where("request_id = ?", "current").First(&record).Error)
			assert.EqualValues(t, 10, record.PreConsumed)
			report, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, report.Ok)
			assert.EqualValues(t, 20, report.AmountUsed)
			assert.EqualValues(t, 3, report.EventCount)
			assertCodingGateWindows(t, sub.Id, map[string]string{"prior": "10", "current": "10"})
			assertCodingPlanGateUsage(t, sub.Id, 20, 20, 1)
			require.NoError(t, AdjustCodingPlanWindowUsage("current", 10))
			assertCodingPlanGateUsage(t, sub.Id, 30, 30, 1)

			req.RequestId = "competitor"
			var reserveErr, admitErr error
			var wg sync.WaitGroup
			wg.Go(func() { reserveErr = AdjustCodingPlanWindowUsage("current", 10) })
			wg.Go(func() { _, admitErr = PreConsumeCodingPlanSubscription(req) })
			wg.Wait()
			if admitErr == nil {
				assertCodingGateError(t, reserveErr, "coding_seat_budget_exhausted", 403)
				require.NoError(t, SettleCodingPlanReservation("competitor", 0))
			} else {
				require.NoError(t, reserveErr)
				assertCodingGateError(t, admitErr, "coding_seat_budget_exhausted", 403)
			}
			assertCodingPlanGateUsage(t, sub.Id, 40, 40, 1)
			require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Update("status", CodingSeatArchived).Error)
			assertCodingGateError(t, AdjustCodingPlanWindowUsage("current", 1), "coding_seat_budget_exhausted", 403)
			require.NoError(t, db.Delete(&CodingPlanSeat{}, seat.Id).Error)
			assertCodingGateError(t, AdjustCodingPlanWindowUsage("current", 1), "coding_seat_disabled", 403)
			require.NoError(t, SettleCodingPlanReservation("current", 15))
			assertCodingPlanGateUsage(t, sub.Id, 55, 55, 0)
			require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
			require.NoError(t, db.First(&after).Error)
			assert.EqualValues(t, 55, after.SettledQuota)
			assert.Zero(t, after.ReservedQuota)
		})
	}
}

func TestCodingPlanLedgerCorrections(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats = 2
	})
	sub := fx.sub
	_, req := codingGateSeat(t, sub, "before", 0)
	req.Amount = 10
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("before", 3))
	require.NoError(t, PostConsumeUserSubscriptionDelta(sub.Id, -4))
	require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
	var usage CodingPlanSeatUsage
	require.NoError(t, DB.First(&usage).Error)
	assert.Zero(t, usage.ReservedQuota)
	assert.EqualValues(t, 13, usage.SettledQuota)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 9, sub.AmountUsed)
	require.NoError(t, DB.Model(&usage).Update("settled_quota", 12).Error)
	require.ErrorContains(t, ReconcileCodingPlanLedger(sub.Id), "balance mismatch")
}

func TestCodingPlanLedgerFailureRollsBack(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingTeamSeats = 2; s.CodingRPMLimit = 5 })
	sub := fx.sub
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "project", Kind: "project", BudgetMode: "enforced", BudgetQuota: 20})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "test", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "atomic-event", 10)
	req.TokenId = token.Id
	require.NoError(t, DB.Exec("CREATE TRIGGER fail_usage BEFORE INSERT ON coding_plan_seat_usage BEGIN SELECT RAISE(ABORT,'usage unavailable'); END").Error)
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, DB.Exec("DROP TRIGGER fail_usage").Error)
	require.ErrorContains(t, err, "usage unavailable")
	assertCodingAdmissionRejected(t, sub)
	var n int64
	require.NoError(t, DB.Model(&CodingPlanUsageEvent{}).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, DB.Model(&CodingPlanSeatUsage{}).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, DB.Delete(&fx.plan).Error)
	InvalidateSubscriptionPlanCache(fx.plan.Id)
	const hook = "count_team_admission"
	reads := map[string]int{}
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		reads[tx.Statement.Table]++
	}))
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, DB.Callback().Query().Remove(hook))
	require.NoError(t, err)
	assert.Equal(t, 0, reads["subscription_plans"])
	assert.Equal(t, 1, reads["coding_plan_seat_usage"])
	assert.Equal(t, 1, reads["t"])
	assert.Equal(t, 1, reads["coding_plan_tokens"])
	assert.Equal(t, 1, reads["coding_plan_seats"])
	for range 2 {
		require.NoError(t, SettleCodingPlanReservation(req.RequestId, 2))
	}
	require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 12, sub.AmountUsed)
}

func TestCodingPlanUsageEventReplay(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	r := CodingPlanReservation{RequestId: "replay", Revision: 1, SeatId: 7}
	post := func(amount int64) error {
		return DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).First(&locked, sub.Id).Error; err != nil {
				return err
			}
			e := codingEvent(&locked, &r, "reserve", "")
			e.ReservedDelta = amount
			return postCodingUsage(tx, &locked, e)
		})
	}
	require.NoError(t, post(9))
	require.NoError(t, post(9))
	require.Error(t, post(11))
	require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 9, sub.AmountUsed)
}

func TestCodingPlanLedgerReport(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingTeamSeats = 2 }).sub
	seat, req := codingGateSeat(t, sub, "ledger-report", 0)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	r, err := BuildCodingPlanLedgerReport(sub.Id)
	require.NoError(t, err)
	require.True(t, r.Ok)
	assert.Equal(t, []string{}, r.Issues)
	require.Len(t, r.Seats, 1)
	assert.Equal(t, seat.Id, r.Seats[0].SeatId)
	assert.True(t, r.Seats[0].Ok)
	assert.Zero(t, r.EventTotal)
	assert.EqualValues(t, 5, r.EventReserved)
	assert.EqualValues(t, 5, r.EventBalance)
	assert.EqualValues(t, 1, r.EventCount)
	assert.Positive(t, r.LastEventAt)
	assert.EqualValues(t, 1, r.ReservedReservations)
	assert.EqualValues(t, 5, r.ReservedReservationQuota)
	require.NoError(t, DB.Where("seat_id = ?", seat.Id).Delete(&CodingPlanSeatUsage{}).Error)
	require.NoError(t, DB.Create(&CodingPlanSeatUsage{UserSubscriptionId: sub.Id, SeatId: seat.Id + 100, SettledQuota: 1}).Error)
	r, err = BuildCodingPlanLedgerReport(sub.Id)
	require.NoError(t, err)
	assert.False(t, r.Ok)
	require.Len(t, r.Issues, 2)
	require.Len(t, r.Seats, 2)
	assert.False(t, r.Seats[0].Ok)
	assert.False(t, r.Seats[1].Ok)
	assert.Empty(t, r.Seats[1].SeatName)
	_, err = BuildCodingPlanLedgerReport(sub.Id + 100)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
