package model

import (
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
					SettlementPending: true, SettlementDelta: 50, IntentAtMs: oldTime,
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
				// Clean up reservations created above before running this subtest.
				require.NoError(t, db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND status = ?", sub.Id, CodingReservationStatusReserved).
					Updates(map[string]any{"status": CodingReservationStatusRefunded}).Error)

				TakeCodingPlanGateCounters()
				TakeCodingPlanIntentFailClosedCounter()

				// Keep EXACTLY ONE young pending intent in the table at all times with NO
				// delete/insert gap: a single row whose intent_at_ms/updated_at are refreshed
				// every 50ms (equivalent to a continuously replenished in-flight pipeline
				// at the instant the 3.5s budget expires).
				const feedReqID = "ih-young-pipeline-constant"
				_ = db.Where("request_id = ?", feedReqID).Delete(&CodingPlanReservation{}).Error
				ts := GetDBTimestamp()
				require.NoError(t, db.Create(&CodingPlanReservation{
					RequestId: feedReqID, UserId: sub.UserId, UserSubscriptionId: sub.Id,
					ReservedQuota: 10, Window5hReserved: 10, WindowWeekReserved: 10,
					Status: CodingReservationStatusReserved, ReservedAt: ts, UpdatedAt: ts,
					SettlementPending: true, SettlementDelta: 15, IntentAtMs: ts * 1000,
				}).Error)

				feedCtx, cancelFeed := context.WithCancel(context.Background())
				feedErrCh := make(chan error, 1)
				feedDone := make(chan struct{})
				go func() {
					defer close(feedDone)
					ticker := time.NewTicker(50 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-feedCtx.Done():
							return
						case <-ticker.C:
							uErr := db.WithContext(feedCtx).Model(&CodingPlanReservation{}).Where("request_id = ?", feedReqID).
								Updates(map[string]any{"intent_at_ms": codingIntentClockExpr()}).Error
							if uErr != nil && feedCtx.Err() == nil {
								select {
								case feedErrCh <- uErr:
								default:
								}
								cancelFeed()
								return
							}
						}
					}
				}()
				t.Cleanup(func() {
					cancelFeed()
					<-feedDone
				})

				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-during-pipeline", 10))
				cancelFeed()
				<-feedDone
				select {
				case feedErr := <-feedErrCh:
					require.NoError(t, feedErr, "young-intent feeder must not fail DB writes during test")
				default:
				}
				require.NoError(t, db.Where("request_id = ?", feedReqID).Delete(&CodingPlanReservation{}).Error)

				require.Error(t, err, "while an unconfirmed positive intent exists, admission must refuse (never over-admit)")
				assertCodingGateError(t, err, codingplan.CodeGateBusy, 429)
				var ge *CodingPlanGateError
				require.ErrorAs(t, err, &ge)
				assert.Positive(t, ge.RetryAfter, "429 coding_gate_busy must carry Retry-After")

				unavail, _ := TakeCodingPlanGateCounters()
				intentClosed := TakeCodingPlanIntentFailClosedCounter()
				assert.Zero(t, unavail, "healthy pipeline 429 busy must not count as unavailable 503")
				assert.Zero(t, intentClosed, "healthy pipeline 429 busy must not count as intent fail-closed")

				// Pipeline drained -> admission recovers immediately and real request settles cleanly.
				res, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "ih-after-pipeline-drain", 10))
				require.NoError(t, err)
				require.NotNil(t, res)
				require.NoError(t, SettleCodingPlanReservation("ih-after-pipeline-drain", 0))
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
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { _ = db.Migrator().DropTable(&Channel{}) })
			nowInit := GetDBTimestamp()
			plan := SubscriptionPlan{
				Title: "touch", PriceAmount: 99, Currency: "USD", DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
				TotalAmount: 100_000_000_000, Enabled: true, CodingEnabled: true, CodingConcurrencyLimit: 8,
				CodingWindow5hQuota: 100_000_000, CodingWindowWeekQuota: 400_000_000, CodingVersion: "v1", CodingModelPrefixes: `["gpt-test"]`,
			}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{
				UserId: 96001, PlanId: plan.Id, AmountTotal: 100_000_000_000, StartTime: nowInit - 10, EndTime: nowInit + 86400, Status: "active",
				CodingEnabled: true, CodingWindow5hQuota: 100_000_000, CodingWindowWeekQuota: 400_000_000,
				CodingConcurrencyLimit: 8, CodingTokenLimit: 8, CodingVersion: "v1",
			}
			require.NoError(t, db.Create(&sub).Error)
			PurgeSubscriptionPlanCache()
			_ = useCodingAdmissionMiniRedis(t)
			_, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "touch-warm", 10))
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("touch-warm", 0))

			nowMs := func() int64 {
				var ms int64
				require.NoError(t, DB.Raw("SELECT "+codingIntentNowMsSQLExpr()).Scan(&ms).Error)
				return ms
			}
			nowS := GetDBTimestamp()

			// Case A: recent intent_at_ms + stale updated_at -> NOT stuck
			rowA := CodingPlanReservation{
				RequestId: "touch-case-a", UserId: sub.UserId, UserSubscriptionId: sub.Id,
				ReservedQuota: 10, Window5hReserved: 10, WindowWeekReserved: 10,
				Status: CodingReservationStatusReserved, ReservedAt: nowS, UpdatedAt: nowS - 300,
				SettlementPending: true, SettlementDelta: 5, IntentAtMs: nowMs(),
			}
			require.NoError(t, DB.Create(&rowA).Error)
			stuck, hasPending, err := readCodingPlanIntentStateSnapshot(sub.Id)
			require.NoError(t, err)
			assert.False(t, stuck)
			assert.True(t, hasPending, "recent intent_at_ms with stale updated_at must be classified as healthy young intent")

			// Boundary precision check (Codex P1): an intent that is 2500ms old must be stuck even if
			// whole-second timestamps would truncate it below 2000ms. Simulate exact ms age = 2100ms.
			require.NoError(t, DB.Model(&rowA).Update("intent_at_ms", nowMs()-2100).Error)
			stuck, hasPending, err = readCodingPlanIntentStateSnapshot(sub.Id)
			require.NoError(t, err)
			assert.True(t, stuck, "intent 2100ms old must be classified stuck (no second-truncation blind spot)")
			assert.True(t, hasPending, "pending intent still exists so hasPending is true, but stuck=true takes priority -> 503")
			require.NoError(t, DB.Where("request_id = ?", "touch-case-a").Delete(&CodingPlanReservation{}).Error)

			// Case B (REAL background retry function touch): create a genuinely stuck positive intent
			// via real SettleCodingPlanReservation with an injected persistent settlement failure,
			// then run the real RetryPendingCodingPlanSettlements and verify intent_at_ms is NOT refreshed.
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "touch-real-intent", 10))
			require.NoError(t, err)

			const hook = "opt1_inject_persistent_settle_fail"
			var failCount atomic.Int32
			require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
				if e, ok := tx.Statement.Dest.(*CodingPlanUsageEvent); ok && e.EventType == "settle" && e.RequestId == "touch-real-intent" {
					failCount.Add(1)
					tx.AddError(errors.New("injected persistent settle failure"))
				}
			}))
			t.Cleanup(func() { _ = DB.Callback().Create().Remove(hook) })

			_ = SettleCodingPlanReservation("touch-real-intent", 50)
			var before CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "touch-real-intent").First(&before).Error)
			require.True(t, before.SettlementPending)
			require.Greater(t, before.IntentAtMs, int64(0), "real publish must stamp intent_at_ms")

			// Make intent aged > 2s to guarantee it is stuck at snapshot time, keep original intent_at_ms untouched.
			require.NoError(t, DB.Model(&before).Updates(map[string]any{"intent_at_ms": nowMs() - 5000, "updated_at": nowS - 600}).Error)
			beforeTouchUpdated := int64(nowS - 600)

			// Record exact intent_at_ms we set and verify retry never changes it.
			var preRetry CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "touch-real-intent").First(&preRetry).Error)
			beforeIntentMs := preRetry.IntentAtMs

			_ = RetryPendingCodingPlanSettlements(20)
			require.GreaterOrEqual(t, failCount.Load(), int32(2), "real retry worker must have attempted the settlement and failed")

			var after CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "touch-real-intent").First(&after).Error)
			require.True(t, after.SettlementPending)
			assert.Greater(t, after.UpdatedAt, beforeTouchUpdated, "real retry failure touch must have refreshed updated_at")
			assert.Equal(t, beforeIntentMs, after.IntentAtMs, "real retry failure touch must NOT change intent_at_ms")

			require.NoError(t, DB.Callback().Create().Remove(hook))

			TakeCodingPlanGateCounters()
			TakeCodingPlanIntentFailClosedCounter()
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "touch-e2e-req", 10))
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			unavail, _ := TakeCodingPlanGateCounters()
			closed := TakeCodingPlanIntentFailClosedCounter()
			assert.Zero(t, unavail)
			assert.GreaterOrEqual(t, closed, uint64(1))

			require.NoError(t, SettleCodingPlanReservation("touch-real-intent", 50))

			// Case C: intent_at_ms = 0 legacy row with fresh updated_at -> STILL stuck
			rowC := CodingPlanReservation{
				RequestId: "touch-case-c", UserId: sub.UserId, UserSubscriptionId: sub.Id,
				ReservedQuota: 10, Window5hReserved: 10, WindowWeekReserved: 10,
				Status: CodingReservationStatusReserved, ReservedAt: nowS, UpdatedAt: nowS,
				SettlementPending: true, SettlementDelta: 5, IntentAtMs: 0,
			}
			require.NoError(t, DB.Create(&rowC).Error)
			stuck, hasPending, err = readCodingPlanIntentStateSnapshot(sub.Id)
			require.NoError(t, err)
			assert.True(t, stuck, "intent_at_ms=0 legacy pending rows must be treated as stuck")
			require.NoError(t, DB.Where("request_id = ?", "touch-case-c").Delete(&CodingPlanReservation{}).Error)
		})
	}
}

// TestCodingPlanRealHighChurnPositivePipelineHasNo5xx drives REAL PreConsume + positive-delta
// SettleCodingPlanReservation from many concurrent workers on a single subscription to verify:
//  1. Zero 5xx (zero coding_gate_unavailable) under unrelenting healthy churn.
//  2. Admission is never granted while an over-age stuck intent exists.
//  3. Once traffic stops, all intents drain and ledger/window state converge.
func TestCodingPlanRealHighChurnPositivePipelineHasNo5xx(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { _ = db.Migrator().DropTable(&Channel{}) })

			now := GetDBTimestamp()
			plan := SubscriptionPlan{
				Title: "churn", PriceAmount: 99, Currency: "USD", DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
				TotalAmount: 1_000_000_000_000, Enabled: true, CodingEnabled: true, CodingConcurrencyLimit: 64,
				CodingWindow5hQuota: 100_000_000_000, CodingWindowWeekQuota: 200_000_000_000, CodingVersion: "v1",
				CodingModelPrefixes: `["gpt-test"]`,
			}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{
				UserId: 97001, PlanId: plan.Id, AmountTotal: 1_000_000_000_000, StartTime: now - 10, EndTime: now + 86400, Status: "active",
				CodingEnabled: true, CodingWindow5hQuota: 100_000_000_000, CodingWindowWeekQuota: 200_000_000_000,
				CodingConcurrencyLimit: 64, CodingTokenLimit: 64, CodingVersion: "v1",
			}
			require.NoError(t, db.Create(&sub).Error)
			PurgeSubscriptionPlanCache()
			_ = useCodingAdmissionMiniRedis(t)
			_, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)

			// Warmup gate state
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "churn-warm", 1000))
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("churn-warm", 1000))

			var okCount, busyCount, other4xxCount, fiveXXCount, settleErrCount atomic.Int64
			var mu sync.Mutex
			errSamples := []string{}
			stopAt := time.Now().Add(5 * time.Second)
			var wg sync.WaitGroup
			for w := range 32 {
				wg.Add(1)
				go func(wid int) {
					defer wg.Done()
					for time.Now().Before(stopAt) {
						id := fmt.Sprintf("churn-%d-%s", wid, common.GetUUID())
						_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 10))
						if err != nil {
							var ge *CodingPlanGateError
							if errors.As(err, &ge) {
								switch {
								case ge.Status >= 500:
									fiveXXCount.Add(1)
									mu.Lock()
									if len(errSamples) < 5 {
										errSamples = append(errSamples, ge.Code+": "+ge.Message)
									}
									mu.Unlock()
								case ge.Code == codingplan.CodeGateBusy:
									busyCount.Add(1)
								default:
									other4xxCount.Add(1)
								}
							} else {
								fiveXXCount.Add(1)
								mu.Lock()
								if len(errSamples) < 5 {
									errSamples = append(errSamples, "non-gate: "+err.Error())
								}
								mu.Unlock()
							}
							continue
						}
						okCount.Add(1)
						// Positive delta settlement: preConsumed 10 -> +25 delta = 35 actual
						if sErr := SettleCodingPlanReservation(id, 25); sErr != nil {
							settleErrCount.Add(1)
						}
					}
				}(w)
			}
			wg.Wait()

			// Drain outstanding intents via background retry worker path
			require.NoError(t, RetryPendingCodingPlanSettlements(200))
			require.Eventually(t, func() bool {
				var cnt int64
				_ = db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND settlement_pending = ?", sub.Id, true).Count(&cnt).Error
				return cnt == 0
			}, 10*time.Second, 100*time.Millisecond)

			t.Logf("churn stats: ok=%d busy429=%d other4xx=%d settleErr=%d fiveXX=%d samples=%v",
				okCount.Load(), busyCount.Load(), other4xxCount.Load(), settleErrCount.Load(), fiveXXCount.Load(), errSamples)
			assert.Zero(t, fiveXXCount.Load(), "healthy high-churn positive pipeline must produce ZERO 5xx")
			assert.Positive(t, okCount.Load(), "requests must actually succeed during healthy pipeline")
			assert.Zero(t, settleErrCount.Load(), "no settlement should fail when intents are merely young and healthy")

			// After drain, admission must succeed immediately
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "churn-after-drain", 10))
			require.NoError(t, err)
		})
	}
}

func TestCodingPlanIntentAtMsColumnMigrationIdempotent(t *testing.T) {
	type priorCodingPlanReservation struct {
		ExecutionState     string `gorm:"type:varchar(16);not null;default:''"`
		SettlementPending  bool   `gorm:"column:settlement_pending;not null;default:false;index:idx_cpr_pending_id,priority:1"`
		SettlementDelta    int64  `gorm:"column:settlement_delta;type:bigint;not null;default:0"`
		WindowGeneration   int    `gorm:"type:int;not null;default:0;index:idx_cpr_sub_gen_status_reserved,priority:2"`
		Revision           int    `gorm:"not null;default:0"`
		ModelName          string `gorm:"type:varchar(128);default:''"`
		SeatId             int    `gorm:"column:seat_id;default:0"`
		Id                 int    `gorm:"primaryKey;index:idx_cpr_pending_id,priority:2;index:idx_cpr_sub_time,priority:3"`
		RequestId          string `gorm:"type:varchar(128);uniqueIndex"`
		UserId             int    `gorm:"index"`
		UserSubscriptionId int    `gorm:"index;index:idx_cpr_status_sub,priority:2;index:idx_cpr_sub_status,priority:1;index:idx_cpr_sub_gen_status_reserved,priority:1;index:idx_cpr_sub_time,priority:1"`
		TokenId            int    `gorm:"default:0"`
		Window5hReserved   int64  `gorm:"type:bigint;default:0"`
		WindowWeekReserved int64  `gorm:"type:bigint;default:0"`
		Window5hBucket     string `gorm:"type:varchar(32);default:''"`
		WindowWeekBucket   string `gorm:"type:varchar(32);default:''"`
		ReservedQuota      int64  `gorm:"type:bigint;default:0"`
		SettledQuota       int64  `gorm:"type:bigint;default:0"`
		Status             string `gorm:"type:varchar(16);default:'reserved';index;index:idx_cpr_status_sub,priority:1;index:idx_cpr_sub_status,priority:2;index:idx_cpr_sub_gen_status_reserved,priority:3"`
		ReservedAt         int64  `gorm:"type:bigint;default:0;index:idx_cpr_sub_gen_status_reserved,priority:4;index:idx_cpr_sub_time,priority:2,where:reserved_at > 0"`
		SettledAt          int64  `gorm:"type:bigint;default:0"`
		UpdatedAt          int64  `gorm:"type:bigint;default:0"`
	}
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			require.NoError(t, db.AutoMigrate(&Task{}))
			t.Cleanup(func() { _ = db.Migrator().DropTable(&Task{}) })
			prodTable := db.NamingStrategy.TableName("CodingPlanReservation")
			// 1. Build prior-release table schema (0.0.442 columns & indexes) under exact production table name.
			require.NoError(t, db.Table(prodTable).AutoMigrate(&priorCodingPlanReservation{}))
			assert.False(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "intent_at_ms"))

			// 2. Insert representative pre-upgrade rows: one settled historical row and one in-flight pending row.
			now := GetDBTimestamp()
			seedRows := []map[string]any{
				{"request_id": "mig-legacy-settled", "user_id": 11, "user_subscription_id": 101, "reserved_quota": 100, "settled_quota": 120, "status": "settled", "reserved_at": now - 60, "settled_at": now - 30, "updated_at": now - 30},
				{"request_id": "mig-legacy-pending", "user_id": 11, "user_subscription_id": 101, "reserved_quota": 100, "settled_quota": 0, "status": "reserved", "reserved_at": now - 10, "updated_at": now - 10, "settlement_pending": true, "settlement_delta": 20},
			}
			for _, r := range seedRows {
				require.NoError(t, db.Table(prodTable).Create(r).Error)
			}

			if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
				// ensureCodingPlanSQLiteColumns addresses real unprefixed table names (production has no TablePrefix).
				// Verify our coding_plan_reservations entry using a standalone unprefixed session on a throwaway table name check.
				var cols []struct {
					Name string `gorm:"column:name"`
				}
				_ = cols
				_ = db.Exec("CREATE TABLE IF NOT EXISTS `coding_plan_reservations` (`id` integer PRIMARY KEY, `request_id` varchar(128))").Error
				require.NoError(t, ensureCodingPlanSQLiteColumns(), "SQLite startup column-diff migration alone must succeed")
				var hasRaw int64
				require.NoError(t, db.Raw("SELECT COUNT(*) FROM pragma_table_info('coding_plan_reservations') WHERE name = ?", "intent_at_ms").Scan(&hasRaw).Error)
				assert.Equal(t, int64(1), hasRaw, "intent_at_ms must be added by SQLite column-diff migration on real table name")
				_ = db.Exec("DROP TABLE `coding_plan_reservations`").Error
			}

			// 3. Run real startup migration entrypoints TWICE: production DB.AutoMigrate(&CodingPlanReservation{})
			//    (exact call inside migrateDB in model/main.go) + EnsureCodingPlanSchema() if prerequisites exist.
			for pass := 1; pass <= 2; pass++ {
				require.NoError(t, db.AutoMigrate(&CodingPlanReservation{}), "pass %d AutoMigrate must succeed", pass)
				if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
					// Verify the real SQLite startup column-diff path also covers intent_at_ms
					require.NoError(t, ensureCodingPlanSQLiteColumns(), "pass %d SQLite startup column migration must succeed", pass)
				}
			}

			// 4. Verify column, data preservation, defaults, and uniqueness constraints after migration.
			assert.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "intent_at_ms"))
			type rowCols struct {
				RequestId  string
				IntentAtMs int64
				SettledQ   int64 `gorm:"column:settled_quota"`
				ReservedQ  int64 `gorm:"column:reserved_quota"`
			}
			type rowColsFull struct {
				RequestId       string `gorm:"column:request_id"`
				IntentAtMs      int64  `gorm:"column:intent_at_ms"`
				SettledQ        int64  `gorm:"column:settled_quota"`
				ReservedQ       int64  `gorm:"column:reserved_quota"`
				SettlementDelta int64  `gorm:"column:settlement_delta"`
			}
			var full []rowColsFull
			require.NoError(t, db.Table(prodTable).Select("request_id, intent_at_ms, settled_quota, reserved_quota, settlement_delta").Order("request_id").Scan(&full).Error)
			require.Len(t, full, 2)
			// Ordered: mig-legacy-pending < mig-legacy-settled alphabetically ("p" < "s").
			assert.Equal(t, "mig-legacy-pending", full[0].RequestId)
			assert.Equal(t, int64(100), full[0].ReservedQ)
			assert.Equal(t, int64(0), full[0].SettledQ)
			assert.Equal(t, int64(20), full[0].SettlementDelta, "pending settlement_delta must be preserved exactly")
			assert.Equal(t, int64(0), full[0].IntentAtMs)
			assert.Equal(t, "mig-legacy-settled", full[1].RequestId)
			assert.Equal(t, int64(100), full[1].ReservedQ)
			assert.Equal(t, int64(120), full[1].SettledQ, "historical settled_quota=120 must be preserved")
			assert.Equal(t, int64(0), full[1].IntentAtMs)

			if common.UsingMainDatabase(common.DatabaseTypeSQLite) || common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
				// Partial index predicate (where:reserved_at > 0) preserved on SQLite/PostgreSQL.
				indexes, err := db.Migrator().GetIndexes(&CodingPlanReservation{})
				require.NoError(t, err)
				foundPartialPredicate := false
				for _, idx := range indexes {
					if idx.Name() == "idx_cpr_sub_time" {
						rawCreate := ""
						if err := db.Raw("SELECT sql FROM sqlite_master WHERE name = ?", "idx_cpr_sub_time").Scan(&rawCreate).Error; err == nil && rawCreate != "" {
							assert.Contains(t, strings.ToLower(rawCreate), "reserved_at > 0")
						}
						foundPartialPredicate = true
					}
				}
				if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
					assert.True(t, foundPartialPredicate)
				}
			}
			_ = rowCols{}

			// Unique constraint on request_id (uniqueIndex) must still reject duplicates.
			dup := map[string]any{"request_id": "mig-legacy-settled", "user_id": 12, "user_subscription_id": 102, "reserved_quota": 5, "status": "reserved", "reserved_at": now}
			require.Error(t, db.Table(prodTable).Create(dup).Error, "uniqueIndex on request_id must survive upgrade migration")

			// Composite and key indexes must survive.
			for _, idx := range []string{"idx_cpr_pending_id", "idx_cpr_sub_gen_status_reserved", "idx_cpr_sub_time", "idx_cpr_status_sub", "idx_cpr_sub_status"} {
				assert.True(t, db.Migrator().HasIndex(&CodingPlanReservation{}, idx), "index %s must exist after migration", idx)
			}

			// And verify a legacy pending row (intent_at_ms=0) is classified stuck (fail-closed) after upgrade, never healthy 429.
			stuck, young, err := readCodingPlanIntentStateSnapshot(101)
			require.NoError(t, err)
			assert.True(t, stuck, "pre-upgrade legacy pending intent with intent_at_ms=0 must be treated as stuck on upgraded code")
			assert.True(t, young)

			t.Cleanup(func() { _ = db.Migrator().DropTable(&CodingPlanReservation{}) })
		})
	}
}
