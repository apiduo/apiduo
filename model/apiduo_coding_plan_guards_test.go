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
			require.EqualError(t, err, "Team subscriptions cannot be deleted; cancel the subscription instead")
			_, err = AdminResetUserSubscriptionsByPlan(team.UserId, team.PlanId, true)
			require.EqualError(t, err, "Team subscription usage cannot be reset")
			_, err = AdminResetPlanSubscriptions(team.PlanId, false)
			require.EqualError(t, err, "Team subscription usage cannot be reset")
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
			require.NoError(t, db.Model(&team).Update("coding_team_seats", 0).Error)
			require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Update("status", CodingSeatArchived).Error)
			_, err = AdminDeleteUserSubscription(team.Id)
			require.ErrorContains(t, err, "cannot be deleted")
			_, err = AdminResetPlanSubscriptions(team.PlanId, true)
			require.ErrorContains(t, err, "cannot be reset")
			require.NoError(t, db.Model(&team).Update("status", "cancelled").Error)
			_, err = AdminResetPlanSubscriptions(personal.PlanId, true)
			require.NoError(t, err)
			assert.Zero(t, getSubscriptionResetSub(t, personal.Id).AmountUsed)
			var correction CodingPlanUsageEvent
			require.NoError(t, db.Where("user_subscription_id = ? AND event_type = ?", personal.Id, "correction").First(&correction).Error)
			assert.EqualValues(t, -7, correction.TotalDelta)
			require.NoError(t, ReconcileCodingPlanLedger(personal.Id))
			_, err = AdminDeleteUserSubscription(personal.Id)
			require.NoError(t, err)
			assert.ErrorIs(t, db.First(&UserSubscription{}, personal.Id).Error, gorm.ErrRecordNotFound)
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
		if team {
			assert.EqualValues(t, 5, report.AmountUsed)
			assert.EqualValues(t, 2, report.EventCount)
			require.Len(t, report.Seats, 1)
			assert.EqualValues(t, 5, report.Seats[0].ProjectionSettled)
			assert.Equal(t, now-3600, getSubscriptionResetSub(t, sub.Id).NextResetTime)
		} else {
			assert.Zero(t, report.AmountUsed)
			assert.EqualValues(t, 3, report.EventCount)
			assert.Equal(t, now+3600, getSubscriptionResetSub(t, sub.Id).NextResetTime)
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
			require.EqualError(t, err, "Team plans cannot use automatic quota reset")
		}
	}
	var subs []UserSubscription
	require.NoError(t, db.Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.Equal(t, p.Id, subs[0].PlanId)
	assert.Equal(t, 2, subs[0].CodingTeamSeats)
}
