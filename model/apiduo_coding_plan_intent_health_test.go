package model

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanPositiveIntentStuckReturns503AndHealthyPipelineReturns429(t *testing.T) {
	// SQLite in-process matrix (plus dialect subtests via env DSNs for the matrix runner)
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { _ = db.Migrator().DropTable(&Channel{}) })

			now := GetDBTimestamp()
			plan := SubscriptionPlan{
				Title: "intent-health", PriceAmount: 99, Currency: "USD", DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
				TotalAmount: 1_000_000_000_000, Enabled: true, CodingEnabled: true, CodingConcurrencyLimit: 64,
				CodingWindow5hQuota: 1_000_000_000, CodingWindowWeekQuota: 4_000_000_000, CodingVersion: "v1",
			}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{
				UserId: 98001, PlanId: plan.Id, AmountTotal: 1_000_000_000_000, StartTime: now - 10, EndTime: now + 86400, Status: "active",
				CodingEnabled: true, CodingWindow5hQuota: 1_000_000_000, CodingWindowWeekQuota: 4_000_000_000,
				CodingConcurrencyLimit: 64, CodingTokenLimit: 64, CodingVersion: "v1",
			}
			// Ensure plan has model prefixes compatible with admission
			plan.CodingModelPrefixes = `["gpt-test"]`
			require.NoError(t, db.Model(&plan).Update("coding_model_prefixes", plan.CodingModelPrefixes).Error)
			require.NoError(t, db.Create(&sub).Error)
			PurgeSubscriptionPlanCache()

			_ = useCodingAdmissionMiniRedis(t)
			_, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)

			// Warmup one real admitted reservation so windows exist and gate is ready
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-warm", 10))
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("ih-warm", 0))
			require.NoError(t, db.Model(&sub).Update("coding_concurrency_limit", 64).Error)
			require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_total", 1_000_000_000_000).Error)

			t.Run("stuck_old_intent_503_fail_closed_and_separate_metric", func(t *testing.T) {
				// Reset all counters to known zero baseline
				TakeCodingPlanGateCounters()
				TakeCodingPlanIntentFailClosedCounter()

				oldTime := now - 120
				stuckRow := CodingPlanReservation{
					RequestId: "ih-stuck-old", UserId: sub.UserId, UserSubscriptionId: sub.Id,
					ReservedQuota: 20, Window5hReserved: 20, WindowWeekReserved: 20,
					Status: CodingReservationStatusReserved, ReservedAt: oldTime, UpdatedAt: oldTime,
					SettlementPending: true, SettlementDelta: 50, IntentAt: oldTime,
				}
				require.NoError(t, db.Create(&stuckRow).Error)
				t.Cleanup(func() { _ = db.Where("request_id = ?", "ih-stuck-old").Delete(&CodingPlanReservation{}).Error })

				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-during-stuck", 10))
				require.Error(t, err)
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)

				unavail, _ := TakeCodingPlanGateCounters()
				intentClosed := TakeCodingPlanIntentFailClosedCounter()
				assert.GreaterOrEqual(t, intentClosed, uint64(1), "stuck-intent 503 must increment intent_fail_closed counter")
				assert.Zero(t, unavail, "stuck-intent fail-closed 503 must NOT pollute infrastructure coding_gate_unavailable metric")

				// Remove stuck intent -> admission immediately succeeds
				require.NoError(t, db.Where("request_id = ?", "ih-stuck-old").Delete(&CodingPlanReservation{}).Error)
				res, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-after-stuck-clear", 10))
				require.NoError(t, err)
				require.NotNil(t, res)
				require.NoError(t, RefundCodingPlanSubscription("ih-after-stuck-clear"))
			})

			t.Run("continuously_young_pipeline_intents_429_busy_then_recovers", func(t *testing.T) {
				// First clean up any reservations created above that might still hold concurrency slots.
				require.NoError(t, db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND status = ?", sub.Id, CodingReservationStatusReserved).
					Updates(map[string]any{"status": CodingReservationStatusRefunded}).Error)

				TakeCodingPlanGateCounters()
				TakeCodingPlanIntentFailClosedCounter()

				// Simulate a healthy, non-stop pipeline: continuously insert a fresh young intent
				// (published < 50ms ago) and delete the previous one, so admission always sees
				// a young in-flight intent during the whole 3.5s budget window.
				stopFeed := make(chan struct{})
				var feedWG sync.WaitGroup
				var seq atomic.Int64
				feedWG.Add(1)
				go func() {
					defer feedWG.Done()
					for {
						select {
						case <-stopFeed:
							return
						default:
						}
						id := seq.Add(1)
						reqID := "ih-feed-" + strconv.Itoa(int(id))
						ts := GetDBTimestamp()
						// Clean older feed rows before inserting new (freshness guaranteed)
						_ = db.Where("user_subscription_id = ? AND request_id LIKE ?", sub.Id, "ih-feed-%").Delete(&CodingPlanReservation{}).Error
						row := CodingPlanReservation{
							RequestId: reqID, UserId: sub.UserId, UserSubscriptionId: sub.Id,
							ReservedQuota: 10, Window5hReserved: 10, WindowWeekReserved: 10,
							Status: CodingReservationStatusReserved, ReservedAt: ts, UpdatedAt: ts,
							SettlementPending: true, SettlementDelta: 15, IntentAt: ts,
						}
						_ = db.Create(&row).Error
						time.Sleep(30 * time.Millisecond)
					}
				}()

				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-during-pipeline", 10))
				close(stopFeed)
				feedWG.Wait()

				require.Error(t, err, "while healthy pipeline continuously has in-flight positive intents, admission must still refuse (not over-admit)")
				assertCodingGateError(t, err, codingplan.CodeGateBusy, 429)
				var ge *CodingPlanGateError
				require.ErrorAs(t, err, &ge)
				assert.Positive(t, ge.RetryAfter, "429 coding_gate_busy must carry Retry-After")

				unavail, _ := TakeCodingPlanGateCounters()
				intentClosed := TakeCodingPlanIntentFailClosedCounter()
				assert.Zero(t, unavail, "healthy pipeline 429 busy must not count as unavailable 503")
				assert.Zero(t, intentClosed, "healthy pipeline 429 busy must not count as intent fail-closed")

				// Pipeline drained -> admission recovers immediately
				require.NoError(t, db.Where("user_subscription_id = ? AND request_id LIKE ?", sub.Id, "ih-feed-%").Delete(&CodingPlanReservation{}).Error)
				res, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-after-pipeline-drain", 10))
				require.NoError(t, err)
				require.NotNil(t, res)
				require.NoError(t, RefundCodingPlanSubscription("ih-after-pipeline-drain"))
			})

			t.Run("pending_task_positive_settlement_is_stuck_503", func(t *testing.T) {
				nowSec := GetDBTimestamp()
				task := Task{
					TaskID: "ih-task-pending-" + strconv.Itoa(int(nowSec)), UserId: sub.UserId, ChannelId: 0, Platform: "mj",
					Quota: 10, Status: TaskStatusInProgress,
					BillingPendingSubscriptionId: sub.Id, BillingPendingTarget: 50, BillingSettlePending: true,
					PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: sub.Id},
				}
				require.NoError(t, db.Create(&task).Error)
				t.Cleanup(func() { _ = db.Where("id = ?", task.ID).Delete(&Task{}).Error })

				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-during-task-pending", 10))
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			})
		})
	}
}

func TestCodingPlanIntentRetryTouchCannotMaskStuckIntent(t *testing.T) {
	// Unit-level regression for the fail-closed boundary: even if background retry
	// touches refresh updated_at on a stuck intent, admission's 503 fail-closed must hold.
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, plan *SubscriptionPlan) {
		sub.CodingConcurrencyLimit = 8
		sub.CodingWindow5hQuota = 100_000_000
		sub.CodingWindowWeekQuota = 400_000_000
		sub.AmountTotal = 100_000_000_000
		plan.CodingConcurrencyLimit = 8
		plan.CodingWindow5hQuota = sub.CodingWindow5hQuota
		plan.CodingWindowWeekQuota = sub.CodingWindowWeekQuota
	})
	_, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "touch-warm", 10))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("touch-warm", 0))

	now := GetDBTimestamp()
	// Case A: recent intent_at (young in-flight) + stale updated_at -> NOT stuck
	rowA := CodingPlanReservation{
		RequestId: "touch-case-a", UserId: fx.sub.UserId, UserSubscriptionId: fx.sub.Id,
		ReservedQuota: 10, Window5hReserved: 10, WindowWeekReserved: 10,
		Status: CodingReservationStatusReserved, ReservedAt: now, UpdatedAt: now - 300,
		SettlementPending: true, SettlementDelta: 5, IntentAt: now,
	}
	require.NoError(t, DB.Create(&rowA).Error)
	stuck, err := hasStuckCodingPlanIntentNow(fx.sub.Id)
	require.NoError(t, err)
	assert.False(t, stuck, "recent intent_at with stale updated_at (e.g. long query) must be treated as healthy young intent")

	// Case B: simulate retry touching updated_at on an old intent (old intent_at, fresh updated_at) -> STILL stuck
	require.NoError(t, DB.Model(&rowA).Updates(map[string]any{"intent_at": now - 60, "updated_at": now}).Error)
	stuck, err = hasStuckCodingPlanIntentNow(fx.sub.Id)
	require.NoError(t, err)
	assert.True(t, stuck, "old intent_at must stay stuck even after updated_at is refreshed by retry touch")

	// Case C: legacy row with intent_at=0 and freshly touched updated_at -> STILL stuck
	require.NoError(t, DB.Model(&rowA).Updates(map[string]any{"intent_at": 0, "updated_at": now}).Error)
	stuck, err = hasStuckCodingPlanIntentNow(fx.sub.Id)
	require.NoError(t, err)
	assert.True(t, stuck, "intent_at=0 legacy pending rows must be treated as stuck regardless of updated_at touches")

	// End-to-end: Case B must cause admission 503 and increment ONLY intent_fail_closed metric
	TakeCodingPlanGateCounters()
	TakeCodingPlanIntentFailClosedCounter()
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "touch-e2e-req", 10))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	unavail, _ := TakeCodingPlanGateCounters()
	closed := TakeCodingPlanIntentFailClosedCounter()
	assert.Zero(t, unavail)
	assert.GreaterOrEqual(t, closed, uint64(1))

	// Case D: same young healthy intent should NOT settle OR modify state when admitted around — verify no settlement_pending clear on admission
	var checkRow CodingPlanReservation
	require.NoError(t, DB.First(&checkRow, rowA.Id).Error)
	assert.True(t, checkRow.SettlementPending, "admission must never clear or mutate another request's settlement intent")
}
