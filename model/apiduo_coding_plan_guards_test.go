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
			require.NoError(t, db.Create(&team).Error)
			_, err := EnableCodingPlanTeamTx(team.Id, 2, 2, 0, 1)
			require.NoError(t, err)
			seat, req := codingGateSeat(t, team, "team", 0)
			_, err = PreConsumeCodingPlanSubscription(req)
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
				{&CodingPlanSeat{}, 2}, {&CodingPlanToken{}, 1}, {&CodingPlanReservation{}, 1}, {&CodingPlanUsageEvent{}, 2}, {&CodingPlanSeatUsage{}, 1},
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
