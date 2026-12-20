package model

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanConcurrencyValidation(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&UserSubscription{}))
	now := GetDBTimestamp()
	sub := UserSubscription{UserId: 21, PlanId: 11, CodingEnabled: true, Status: "active", EndTime: now + 600, CodingConcurrencyLimit: 3}
	require.NoError(t, db.Create(&sub).Error)
	for _, tc := range []struct {
		id, expected, limit int
		code                string
	}{
		{0, 3, 2, "invalid_subscription_id"},
		{sub.Id, 3, 0, "coding_concurrency_limit_invalid"},
		{sub.Id, 3, -1, "coding_concurrency_limit_invalid"},
		{sub.Id, 3, 1001, "coding_concurrency_limit_invalid"},
		{sub.Id, -1, 2, "coding_concurrency_expected_required"},
		{sub.Id + 1, 3, 2, "coding_subscription_missing"},
		{sub.Id, 1, 3, "coding_concurrency_conflict"},
	} {
		change, err := UpdateCodingPlanConcurrency(tc.id, tc.expected, tc.limit)
		var gate *CodingPlanGateError
		require.ErrorAs(t, err, &gate)
		assert.Equal(t, tc.code, gate.Code)
		if tc.code == "coding_concurrency_conflict" {
			assert.Equal(t, 3, change.CodingConcurrencyLimit)
		}
	}
	var after UserSubscription
	require.NoError(t, db.First(&after, sub.Id).Error)
	assert.Equal(t, sub, after)
	for _, tc := range []struct {
		enabled bool
		status  string
		end     int64
		code    string
	}{
		{false, "active", now + 60, "coding_subscription_missing"},
		{true, "active", now, "coding_subscription_expired"},
		{true, "cancelled", now + 60, "coding_subscription_expired"},
		{true, "expired", now + 60, "coding_subscription_expired"},
	} {
		row := UserSubscription{CodingEnabled: tc.enabled, Status: tc.status, EndTime: tc.end, CodingConcurrencyLimit: 3}
		require.NoError(t, db.Create(&row).Error)
		_, err := UpdateCodingPlanConcurrency(row.Id, 3, 2)
		var gate *CodingPlanGateError
		require.ErrorAs(t, err, &gate)
		assert.Equal(t, tc.code, gate.Code)
		var stored UserSubscription
		require.NoError(t, db.First(&stored, row.Id).Error)
		assert.Equal(t, row, stored)
	}
}

func TestCodingPlanConcurrencyDatabaseMatrix(t *testing.T) {
	t.Setenv("TEST_REDIS_ADDR", "")
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			fx := seedCodingPlanMatrixAdmission(t, db)
			sub := fx.sub
			sub.CodingResetTotal, sub.CodingResetUsed, sub.CodingRPMLimit = 5, 2, 60
			sub.CodingConcurrencyLimit = 0
			require.NoError(t, db.Save(&sub).Error)
			sibling := fx.sub
			sibling.Id = 0
			require.NoError(t, db.Create(&sibling).Error)
			for _, limit := range []int{1000, 1, 1} {
				require.NoError(t, db.Model(&sub).UpdateColumn("updated_at", 1).Error)
				var before, after UserSubscription
				require.NoError(t, db.First(&before, sub.Id).Error)
				change, err := UpdateCodingPlanConcurrency(sub.Id, before.CodingConcurrencyLimit, limit)
				require.NoError(t, err)
				changed := before.CodingConcurrencyLimit != limit
				assert.Equal(t, CodingPlanConcurrencyChange{
					UserSubscriptionID: sub.Id, UserID: sub.UserId, PlanID: sub.PlanId,
					PreviousConcurrencyLimit: before.CodingConcurrencyLimit,
					CodingConcurrencyLimit:   limit, Changed: changed,
				}, change)
				require.NoError(t, db.First(&after, sub.Id).Error)
				if changed {
					assert.Greater(t, after.UpdatedAt, before.UpdatedAt)
					before.UpdatedAt = after.UpdatedAt
					before.CodingConcurrencyLimit = limit
				}
				assert.Equal(t, before, after)
			}

			// Two editors saw 1. Exactly one wins, and the concurrent reservation must survive either order.
			var group sync.WaitGroup
			var edits [2]CodingPlanConcurrencyChange
			var errs [2]error
			var reserveErr error
			start := make(chan struct{})
			for i, limit := range []int{3, 4} {
				group.Go(func() {
					<-start
					edits[i], errs[i] = UpdateCodingPlanConcurrency(sub.Id, 1, limit)
				})
			}
			group.Go(func() {
				<-start
				_, reserveErr = PreConsumeCodingPlanSubscription(admissionRequest(sub, "concurrent-edit", 10))
			})
			close(start)
			group.Wait()
			require.NoError(t, reserveErr)
			winner := 0
			if errs[0] != nil {
				winner = 1
			}
			require.NoError(t, errs[winner])
			var conflict *CodingPlanGateError
			require.ErrorAs(t, errs[1-winner], &conflict)
			assert.Equal(t, "coding_concurrency_conflict", conflict.Code)
			assert.Equal(t, 3+winner, edits[1-winner].CodingConcurrencyLimit)
			var stored UserSubscription
			require.NoError(t, db.First(&stored, sub.Id).Error)
			sub.AmountUsed = 10
			sub.CodingWindowRev = 1
			sub.CodingConcurrencyLimit = 3 + winner
			sub.UpdatedAt = stored.UpdatedAt
			assert.Equal(t, sub, stored)

			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "second-slot", 5))
			require.NoError(t, err)
			_, err = UpdateCodingPlanConcurrency(sub.Id, sub.CodingConcurrencyLimit, 1)
			require.NoError(t, err)
			assertCodingPlanGateUsage(t, sub.Id, 15, 15, 2)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "over-limit", 1))
			assertCodingGateError(t, err, "coding_concurrency_exhausted", 429)
			require.NoError(t, SettleCodingPlanReservation("second-slot", 0))
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "at-limit", 1))
			assertCodingGateError(t, err, "coding_concurrency_exhausted", 429)
			require.NoError(t, SettleCodingPlanReservation("concurrent-edit", 0))
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "available", 1))
			require.NoError(t, err)
			var other UserSubscription
			require.NoError(t, db.First(&other, sibling.Id).Error)
			assert.Equal(t, sibling, other)
			var plan SubscriptionPlan
			require.NoError(t, db.First(&plan, fx.plan.Id).Error)
			assert.Equal(t, fx.plan.CodingConcurrencyLimit, plan.CodingConcurrencyLimit)
		})
	}
}
