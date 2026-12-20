package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodingPlanTeamGuardsMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			personal := seedCodingPlanMatrixAdmission(t, db).sub
			ordinary := personal
			ordinary.Id, ordinary.CodingEnabled, ordinary.AmountUsed = 0, false, 41
			ordinary.EndTime--
			require.NoError(t, db.Create(&ordinary).Error)
			team := personal
			team.Id = 0
			team.CodingWindowGeneration = 3
			team.CodingTeamSeats, team.CodingSeatTokenLimit, team.CodingSeatConcurrencyLimit = 2, 2, 1
			require.NoError(t, db.Create(&team).Error)
			seat, req := codingGateSeat(t, team, "team", 0)
			_, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation(req.RequestId, 1))
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(personal, "personal", 7))
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("personal", 0))
			_, err = AdminDeleteUserSubscription(team.Id)
			require.EqualError(t, err, "Coding Plan subscriptions cannot be deleted. Cancel the subscription instead")
			_, err = AdminResetUserSubscriptionsByPlan(team.UserId, team.PlanId, true)
			require.EqualError(t, err, "Coding Plan subscription usage cannot be reset")
			_, err = AdminResetPlanSubscriptions(team.PlanId, false)
			require.EqualError(t, err, "Coding Plan subscription usage cannot be reset")
			assert.EqualValues(t, 41, getSubscriptionResetSub(t, ordinary.Id).AmountUsed)
			assert.EqualValues(t, 7, getSubscriptionResetSub(t, personal.Id).AmountUsed)
			stored := getSubscriptionResetSub(t, team.Id)
			assert.EqualValues(t, 6, stored.AmountUsed)
			assert.Equal(t, team.NextResetTime, stored.NextResetTime)
			assert.Equal(t, team.CodingWindowGeneration, stored.CodingWindowGeneration)
			for _, tc := range []struct {
				table any
				count int64
			}{
				{&CodingPlanSeat{}, 1}, {&CodingPlanToken{}, 1}, {&CodingPlanReservation{}, 1}, {&CodingPlanUsageEvent{}, 2}, {&CodingPlanSeatUsage{}, 1},
			} {
				var count int64
				require.NoError(t, db.Model(tc.table).Where("user_subscription_id = ?", team.Id).Count(&count).Error)
				assert.Equal(t, tc.count, count)
			}
			report, err := BuildCodingPlanLedgerReport(team.Id)
			require.NoError(t, err)
			require.True(t, report.Ok)
			require.Len(t, report.Seats, 1)
			assert.Equal(t, seat.Name, report.Seats[0].SeatName)
			assert.EqualValues(t, 6, report.Seats[0].ProjectionSettled)
			assert.EqualValues(t, 1, report.SettledReservations)
			assert.EqualValues(t, 6, report.SettledReservationQuota)
			require.NoError(t, db.Model(&team).Updates(map[string]any{"coding_team_seats": 0, "coding_enabled": false}).Error)
			require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Update("status", CodingSeatArchived).Error)
			_, err = AdminDeleteUserSubscription(team.Id)
			require.ErrorContains(t, err, "cannot be deleted")
			_, err = AdminResetPlanSubscriptions(team.PlanId, true)
			require.ErrorContains(t, err, "cannot be reset")
			require.NoError(t, db.Model(&team).Update("status", "cancelled").Error)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(personal, "in-flight", 80))
			require.NoError(t, err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(personal, "aborted", 10))
			require.NoError(t, err)
			_, err = AdminResetPlanSubscriptions(personal.PlanId, true)
			require.EqualError(t, err, "Coding Plan subscription usage cannot be reset")
			_, err = AdminResetUserSubscriptionsByPlan(personal.UserId, personal.PlanId, false)
			require.EqualError(t, err, "Coding Plan subscription usage cannot be reset")
			_, err = AdminDeleteUserSubscription(personal.Id)
			require.EqualError(t, err, "Coding Plan subscriptions cannot be deleted. Cancel the subscription instead")
			assert.EqualValues(t, 97, getSubscriptionResetSub(t, personal.Id).AmountUsed)
			_, err = AdminInvalidateUserSubscription(personal.Id)
			require.NoError(t, err)
			require.NoError(t, RefundCodingPlanSubscription("aborted"))
			assert.EqualValues(t, 87, getSubscriptionResetSub(t, personal.Id).AmountUsed)
			require.NoError(t, SettleCodingPlanReservation("in-flight", -50))
			stored = getSubscriptionResetSub(t, personal.Id)
			assert.Equal(t, "cancelled", stored.Status)
			assert.EqualValues(t, 37, stored.AmountUsed)
			assertCodingPlanGateUsage(t, personal.Id, 37, 37, 0)
			report, err = BuildCodingPlanLedgerReport(personal.Id)
			require.NoError(t, err)
			assert.True(t, report.Ok)
			assert.EqualValues(t, 6, report.EventCount)
			assert.EqualValues(t, 37, report.EventBalance)
			_, err = AdminResetPlanSubscriptions(personal.PlanId, true)
			require.NoError(t, err)
			assert.Zero(t, getSubscriptionResetSub(t, ordinary.Id).AmountUsed)
			_, err = AdminDeleteUserSubscription(ordinary.Id)
			require.NoError(t, err)
			require.ErrorIs(t, db.First(&UserSubscription{}, ordinary.Id).Error, gorm.ErrRecordNotFound)
		})
	}
}

func TestCodingPlanTeamAutomaticReset(t *testing.T) {
	for _, team := range []bool{false, true} {
		fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
			if team {
				s.CodingTeamSeats, p.CodingTeamSeats = 2, 2
			}
		})
		sub := fx.sub
		req := admissionRequest(sub, "cycle", 5)
		if team {
			_, req = codingGateSeat(t, sub, "team-reset", 0)
		}
		_, err := PreConsumeCodingPlanSubscription(req)
		require.NoError(t, err)
		require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
		require.NoError(t, DB.First(&sub, sub.Id).Error)
		now := GetDBTimestamp()
		sub.StartTime = now - 7200
		sub.NextResetTime = now - 3600
		require.NoError(t, DB.Save(&sub).Error)
		fx.plan.QuotaResetPeriod, fx.plan.QuotaResetCustomSeconds = SubscriptionResetCustom, 3600
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return maybeResetUserSubscriptionWithPlanTx(tx, &sub, &fx.plan, now) }))
		report, err := BuildCodingPlanLedgerReport(sub.Id)
		require.NoError(t, err)
		require.True(t, report.Ok, report.Issues)
		assert.EqualValues(t, 5, report.AmountUsed)
		assert.EqualValues(t, 2, report.EventCount)
		assert.Equal(t, now-3600, getSubscriptionResetSub(t, sub.Id).NextResetTime)
		if team {
			require.Len(t, report.Seats, 1)
			assert.EqualValues(t, 5, report.Seats[0].ProjectionSettled)
		} else {
			require.Len(t, report.Seats, 1)
			assert.Zero(t, report.Seats[0].SeatId)
			assert.EqualValues(t, 5, report.Seats[0].EventSettled)
			assert.Zero(t, report.Seats[0].ProjectionSettled)
		}
	}
}

func TestCodingPlanTeamResetPurchase(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	require.NoError(t, SetCodingPlanEnabled(true))
	p := codingPlanMatrixPlan("Team", 0)
	p.CodingTeamSeats, p.QuotaResetCustomSeconds = 2, 3600
	cost, err := calcSubscriptionBalanceQuota(p.PriceAmount)
	require.NoError(t, err)
	user := createCodingPlanMatrixUser(t, "auto-reset", cost)
	for _, period := range []string{SubscriptionResetDaily, SubscriptionResetWeekly, SubscriptionResetCustom, SubscriptionResetNever} {
		p.Id, p.QuotaResetPeriod = 0, period
		require.NoError(t, db.Create(p).Error)
		err := PurchaseSubscriptionWithBalance(user.Id, p.Id)
		if period == SubscriptionResetNever {
			require.NoError(t, err)
		} else {
			require.EqualError(t, err, "Coding Plan plans cannot use automatic quota reset")
		}
	}
	var subs []UserSubscription
	require.NoError(t, db.Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.Equal(t, p.Id, subs[0].PlanId)
	assert.Equal(t, 2, subs[0].CodingTeamSeats)
}

func TestResetDueSubscriptionsExcludesTeamSubscriptions(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9701,
		Title:            "Team",
		PriceAmount:      20,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      2000,
		CodingEnabled:    true,
		CodingTeamSeats:  2,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	personalPlan := &SubscriptionPlan{
		Id:               9704,
		Title:            "Personal",
		PriceAmount:      10,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      2000,
		CodingEnabled:    true,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	seedSubscriptionResetPlan(t, plan)
	seedSubscriptionResetPlan(t, personalPlan)
	ordinary := *personalPlan
	ordinary.Id, ordinary.CodingEnabled = 9705, false
	seedSubscriptionResetPlan(t, &ordinary)
	// Both Coding rows precede the ordinary subscription and must not occupy the batch.
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9706, UserId: 501, PlanId: ordinary.Id, AmountTotal: 2000, AmountUsed: 700, StartTime: now - 2*86400, EndTime: now + 30*24*3600, Status: "active", LastResetTime: now - 2*86400, NextResetTime: now - 1})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9702, UserId: 501, PlanId: plan.Id, AmountTotal: 2000, AmountUsed: 900, StartTime: now - 2*86400, EndTime: now + 30*24*3600, Status: "active", CodingEnabled: true, CodingTeamSeats: 2, LastResetTime: now - 2*86400, NextResetTime: now - 100})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9703, UserId: 501, PlanId: personalPlan.Id, AmountTotal: 2000, AmountUsed: 700, StartTime: now - 2*86400, EndTime: now + 30*24*3600, Status: "active", CodingEnabled: true, CodingTeamSeats: 0, LastResetTime: now - 2*86400, NextResetTime: now - 10})

	reset, err := ResetDueSubscriptions(1)
	require.NoError(t, err)
	assert.Equal(t, 1, reset)

	team := getSubscriptionResetSub(t, 9702)
	assert.EqualValues(t, 900, team.AmountUsed)
	assert.Equal(t, now-100, team.NextResetTime)

	personal := getSubscriptionResetSub(t, 9703)
	assert.EqualValues(t, 700, personal.AmountUsed)
	assert.Equal(t, now-10, personal.NextResetTime)
	resetSub := getSubscriptionResetSub(t, 9706)
	assert.Zero(t, resetSub.AmountUsed)
	assert.Greater(t, resetSub.NextResetTime, now)

	// 下一批没有任何可执行的到期记录：Team 记录不再占用批次。
	reset, err = ResetDueSubscriptions(1)
	require.NoError(t, err)
	assert.Zero(t, reset)
	assert.EqualValues(t, 900, getSubscriptionResetSub(t, 9702).AmountUsed)
	assert.Equal(t, now-100, getSubscriptionResetSub(t, 9702).NextResetTime)
}

func TestCreateUserSubscriptionFromPlanRejectsTeamAutoReset(t *testing.T) {
	truncateTables(t)

	plan := &SubscriptionPlan{
		Title:            "Team",
		PriceAmount:      20,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      2000,
		CodingEnabled:    true,
		CodingTeamSeats:  2,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	seedSubscriptionResetPlan(t, plan)

	_, err := CreateUserSubscriptionFromPlanTx(DB, 601, plan, "order")
	require.EqualError(t, err, "Coding Plan plans cannot use automatic quota reset")
	var count int64
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", 601).Count(&count).Error)
	assert.Zero(t, count)

	plan.CodingTeamSeats = 0
	_, err = CreateUserSubscriptionFromPlanTx(DB, 601, plan, "order")
	require.EqualError(t, err, "Coding Plan plans cannot use automatic quota reset")
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", 601).Count(&count).Error)
	assert.Zero(t, count)

	plan.CodingTeamSeats = 2
	plan.QuotaResetPeriod = SubscriptionResetNever
	sub, err := CreateUserSubscriptionFromPlanTx(DB, 601, plan, "order")
	require.NoError(t, err)
	assert.Zero(t, sub.NextResetTime)
	assert.Zero(t, sub.LastResetTime)
}
