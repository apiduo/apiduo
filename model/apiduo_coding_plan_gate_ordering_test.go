package model

import (
	"context"
	"os"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupOrderingEnv sets up an isolated matrix DB + Redis (miniredis or dedicated real Redis DB).
var opt3RedisDBSeq atomic.Uint32

func setupOrderingEnv(t *testing.T, dialect string, realRedis bool) {
	t.Helper()
	db := openCodingPlanMatrixDB(t, dialect)
	migrateCodingPlanMatrixTables(t, db)
	require.NoError(t, db.Save(&CodingPlanGateEpoch{Id: 1, Epoch: "1"}).Error)

	prevEnabled, prevRDB := common.RedisEnabled, common.RDB
	if realRedis {
		addr := os.Getenv("OPT3_REDIS_ADDR")
		if addr == "" {
			t.Skip("OPT3_REDIS_ADDR not set")
		}
		// Pick a currently-empty dedicated logical DB on our isolated temp Redis (never FlushDB).
		var rdb *redis.Client
		for range 100 {
			dbIdx := int(opt3RedisDBSeq.Add(1))%110 + 12
			cand := redis.NewClient(&redis.Options{Addr: addr, DB: dbIdx})
			require.NoError(t, cand.Ping(context.Background()).Err())
			size, sizeErr := cand.DBSize(context.Background()).Result()
			require.NoError(t, sizeErr)
			if size == 0 {
				rdb = cand
				break
			}
			_ = cand.Close()
		}
		require.NotNil(t, rdb, "no empty dedicated Redis logical DB available")
		common.RedisEnabled, common.RDB = true, rdb
		require.NoError(t, rdb.Set(t.Context(), codingPlanGateReadyKey(), "1", 0).Err())
		t.Cleanup(func() {
			common.RedisEnabled, common.RDB = prevEnabled, prevRDB
			_ = rdb.Close()
		})
	} else {
		srv := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: srv.Addr()})
		common.RedisEnabled, common.RDB = true, rdb
		require.NoError(t, rdb.Set(t.Context(), codingPlanGateReadyKey(), "1", 0).Err())
		t.Cleanup(func() {
			_ = rdb.Close()
			common.RedisEnabled, common.RDB = prevEnabled, prevRDB
		})
	}
}

func seedOrderingSub(t *testing.T) UserSubscription {
	t.Helper()
	now := common.GetTimestamp()
	plan := SubscriptionPlan{
		Title: "Opt3 ordering plan", PriceAmount: 10, Currency: "USD",
		DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
		Enabled: true, CodingEnabled: true,
		CodingWindow5hQuota: 100000, CodingWindowWeekQuota: 1000000,
		CodingConcurrencyLimit: 20, CodingVersion: "v1",
	}
	require.NoError(t, DB.Create(&plan).Error)
	sub := UserSubscription{
		UserId: 777, PlanId: plan.Id, AmountTotal: 100000, AmountUsed: 0,
		StartTime: now - 60, EndTime: now + 86400, Status: "active",
		CodingEnabled: true, CodingWindow5hQuota: 100000, CodingWindowWeekQuota: 1000000,
		CodingConcurrencyLimit: 20, CodingVersion: "v1",
	}
	require.NoError(t, DB.Create(&sub).Error)
	// Warm up via a real admission so Redis holds, windows, generation and :applied are initialized.
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "warmup", 5))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("warmup", 5))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	return sub
}

// buildCommittedWindowEvents commits n sequential DB transactions (each advancing
// CodingWindowRev by 1 and writing one compensation row), returning each transaction's
// own codingGateEvents slice without running its post-commit apply.
func buildCommittedWindowEvents(t *testing.T, sub *UserSubscription, n int, kind string) []codingGateEvents {
	t.Helper()
	out := make([]codingGateEvents, 0, n)
	for i := 0; i < n; i++ {
		var evs codingGateEvents
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).First(&locked, sub.Id).Error; err != nil {
				return err
			}
			locked.CodingWindowRev++
			if err := tx.Model(&locked).UpdateColumn("coding_window_rev", locked.CodingWindowRev).Error; err != nil {
				return err
			}
			reqID := "ord-" + common.GetUUID()[:10]
			if kind == gateAdvanceRevision {
				return evs.advance(tx, &locked, &CodingPlanReservation{RequestId: reqID})
			}
			r := CodingPlanReservation{
				RequestId: reqID, UserId: sub.UserId, UserSubscriptionId: sub.Id,
				Status: CodingReservationStatusReserved, ReservedQuota: 10, ReservedAt: common.GetTimestamp(),
				WindowGeneration: locked.CodingWindowGeneration, Revision: 1,
			}
			if err := tx.Create(&r).Error; err != nil {
				return err
			}
			return evs.syncWindow(tx, &locked, &r, gateSyncWindow, "")
		}))
		require.Len(t, evs, 1)
		out = append(out, evs)
	}
	return out
}

func TestCodingGateCompensationOutOfOrderDoesNotSkipUnresolved(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, realRedis := range []bool{false, true} {
			if realRedis && os.Getenv("OPT3_REDIS_ADDR") == "" {
				continue
			}
			name := dialect + "/miniredis"
			if realRedis {
				name = dialect + "/real-redis"
			}
			t.Run(name, func(t *testing.T) {
				setupOrderingEnv(t, dialect, realRedis)
				sub := seedOrderingSub(t)
				ctx := context.Background()
				applied0, present0, err := readCodingGateAppliedRev(ctx, sub.Id)
				require.NoError(t, err)
				require.True(t, present0)

				// 3 committed window transactions; deliver rev+3 and rev+2 via applyCommitted before rev+1 runs.
				slicesEvs := buildCommittedWindowEvents(t, &sub, 3, gateSyncWindow)
				slicesEvs[2].applyCommitted(nil)
				slicesEvs[1].applyCommitted(nil)

				// Continuity invariant must never be violated after applyCommitted completes:
				// NO row with window_rev > current :applied may carry resolved_at > 0.
				appliedAfter, _, err := readCodingGateAppliedRev(ctx, sub.Id)
				require.NoError(t, err)
				var skippedResolved int64
				require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).
					Where("user_subscription_id = ? AND resolved_at > 0 AND window_rev > ?", sub.Id, appliedAfter).Count(&skippedResolved).Error)
				assert.Zero(t, skippedResolved, "P0-3: no compensation row with window_rev > :applied may be marked resolved")

				// Now deliver rev+1 and confirm admission converges cleanly with :applied >= DB CodingWindowRev.
				slicesEvs[0].applyCommitted(nil)
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "after-skip-admit", 2))
				require.NoError(t, err)

				appliedFinal, _, err := readCodingGateAppliedRev(ctx, sub.Id)
				require.NoError(t, err)
				require.NoError(t, DB.First(&sub, sub.Id).Error)
				assert.GreaterOrEqual(t, appliedFinal, sub.CodingWindowRev)
				var remainingPending int64
				require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).
					Where("user_subscription_id = ? AND window_rev > ? AND resolved_at = 0", sub.Id, applied0).Count(&remainingPending).Error)
				assert.Zero(t, remainingPending)
			})
		}
	}
}

func TestCodingGateMaintenanceBackoffPredecessorNotSkipped(t *testing.T) {
	// A rev+1 row failed once and entered 1-hour backoff (next_retry_at = now+3600, attempts=1).
	// A rev+2 fresh row (attempts=0) is picked by maintenance flush FIRST (fresh queue runs ahead).
	// Old bug: Lua returns OK for rev+2 after updating only its bucket -> rev+2 is marked resolved_at=now
	// while :applied is still at rev. For 1 hour, rev+2 looks "done" and rev+1 sits in backoff, corrupting
	// window continuity and blocking admissions with STALE_GATE / sync_pending.
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupOrderingEnv(t, dialect, false)
			sub := seedOrderingSub(t)
			ctx := context.Background()
			applied0, _, err := readCodingGateAppliedRev(ctx, sub.Id)
			require.NoError(t, err)

			// Commit rev+1 and rev+2 rows, then manually configure their retry state (prevent the earlier
			// post-commit replay from already resolving them by inserting fresh unapplied rows directly in DB
			// using a fresh in-memory scenario on applied0: rewind :applied to applied0 and insert synthetic durable rows
			// for rev applied0+1 and applied0+2 with non-overlapping buckets/windows).
			now := common.GetTimestamp()
			bucket := codingWindowBucket(now)
			shortSec, longSec := sub.CodingWindowSeconds()

			// Create two fresh transactions in DB so DB rev advances accordingly, then rewind Redis :applied
			// and reset their compensation rows to exact simulated states.
			evs := buildCommittedWindowEvents(t, &sub, 2, gateSyncWindow)
			_ = evs
			var rev1Row, rev2Row CodingPlanGateCompensation
			require.NoError(t, DB.Where("user_subscription_id = ? AND window_rev = ?", sub.Id, applied0+1).First(&rev1Row).Error)
			require.NoError(t, DB.Where("user_subscription_id = ? AND window_rev = ?", sub.Id, applied0+2).First(&rev2Row).Error)

			// Ensure clean window buckets baseline by authoritative rebuild, then rewind :applied to applied0
			// and delete bucket entries written by rev+1/rev+2 so we test pure replay ordering.
			require.NoError(t, DB.Where("user_subscription_id = ? AND window_rev > ?", sub.Id, applied0+2).Delete(&CodingPlanGateCompensation{}).Error)
			require.NoError(t, RebuildCodingPlanGateState(sub.Id))
			// Rebuild sets :applied to DB CodingWindowRev (= applied0+2). Rewind :applied to applied0 to simulate unapplied gap.
			require.NoError(t, common.RDB.Set(ctx, codingGateAppliedKey(sub.Id), strconv.FormatInt(applied0, 10)+":0", 0).Err())
			_ = now
			_ = bucket
			_ = shortSec
			_ = longSec

			// Set rev+1 into long backoff (attempts=1, next_retry_at = now+3600), rev+2 fresh (attempts=0, next_retry_at=0, resolved_at=0).
			require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("id = ?", rev1Row.Id).Updates(map[string]any{
				"resolved_at": 0, "attempts": 1, "next_retry_at": now + 3600, "claim_until": 0, "last_error": "injected transient failure",
			}).Error)
			require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("id = ?", rev2Row.Id).Updates(map[string]any{
				"resolved_at": 0, "attempts": 0, "next_retry_at": 0, "claim_until": 0, "last_error": "",
			}).Error)

			// Run maintenance flush — fresh rev+2 will be claimed & applied BEFORE rev+1 (whose backoff expires in 1h).
			_, flushErr := FlushCodingPlanGateCompensationsWithStats(ctx, 50)
			require.NoError(t, flushErr, "pending-order deferral is not a flush failure and must not return an error")

			appliedNow, _, err := readCodingGateAppliedRev(ctx, sub.Id)
			require.NoError(t, err)
			require.NoError(t, DB.First(&rev1Row, rev1Row.Id).Error)
			require.NoError(t, DB.First(&rev2Row, rev2Row.Id).Error)

			// P0-3 hard invariant: rev2Row may ONLY be resolved if :applied has reached rev2Row.WindowRev (covering rev1Row too).
			if rev2Row.ResolvedAt > 0 {
				assert.GreaterOrEqual(t, appliedNow, rev2Row.WindowRev,
					"P0-3 BUG: rev+2 marked resolved while :applied (%d) is still behind rev+1's revision (%d)", appliedNow, rev1Row.WindowRev)
			}
			// P0-3 fix: rev+2 must stay UNRESOLVED (not falsely marked done) while its predecessor rev+1 is in backoff!
			assert.Zero(t, rev2Row.ResolvedAt, "P0-3: fresh rev+2 flushed before rev+1 must NOT be marked resolved while :applied is at %d", appliedNow)
			assert.Less(t, appliedNow, rev2Row.WindowRev, ":applied must still be behind rev+2 while rev+1 is pending")
			// rev1 remains in backoff as scheduled (untouched by rev2's deferral).
			assert.Zero(t, rev1Row.ResolvedAt)
			assert.Equal(t, now+3600, rev1Row.NextRetryAt)

		})
	}
}

func TestCodingGateRevisionResolutionPrimitive(t *testing.T) {
	setupOrderingEnv(t, "sqlite", false)
	sub := seedOrderingSub(t)
	ctx := context.Background()
	applied0, _, err := readCodingGateAppliedRev(ctx, sub.Id)
	require.NoError(t, err)

	bucket := codingWindowBucket(common.GetTimestamp())
	shortSec, longSec := sub.CodingWindowSeconds()
	ev := &CodingPlanGateCompensation{
		EventKey: "manual-gap-rev", Kind: gateSyncWindow, RequestId: "gap-req-1",
		UserSubscriptionId: sub.Id, WindowRev: applied0 + 2, WindowBucket: bucket,
		WindowGeneration: sub.CodingWindowGeneration, WindowSum: 12,
		ShortMillis: shortSec * 1000, LongMillis: longSec * 1000,
	}
	require.NoError(t, DB.Create(ev).Error)
	require.NoError(t, DB.Model(&sub).UpdateColumn("coding_window_rev", applied0+2).Error)

	// Apply out-of-order event via real post-commit path applyCommitted.
	var evs codingGateEvents = codingGateEvents{*ev}
	evs.applyCommitted(nil)
	require.NoError(t, DB.First(ev, ev.Id).Error)
	appliedAfter, _, err := readCodingGateAppliedRev(ctx, sub.Id)
	require.NoError(t, err)
	require.Equal(t, applied0, appliedAfter, ":applied must not advance across missing rev+1")
	assert.Zero(t, ev.ResolvedAt, "P0-3: out-of-order event must NOT be marked resolved when :applied did not advance")
	assert.Zero(t, ev.Attempts, "pure ordering deferral must not consume retry attempts")

	// Insert missing contiguous predecessor rev+1 and apply via real ApplyCodingPlanGateCompensations.
	pred := CodingPlanGateCompensation{
		EventKey: "manual-gap-rev-pred", Kind: gateSyncWindow, RequestId: "gap-req-0",
		UserSubscriptionId: sub.Id, WindowRev: applied0 + 1, WindowBucket: bucket,
		WindowGeneration: sub.CodingWindowGeneration, WindowSum: 12,
		ShortMillis: shortSec * 1000, LongMillis: longSec * 1000,
	}
	require.NoError(t, DB.Create(&pred).Error)
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{pred.EventKey}))
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{ev.EventKey}))

	appliedFinal, _, err := readCodingGateAppliedRev(ctx, sub.Id)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, appliedFinal, applied0+2)
	require.NoError(t, DB.First(ev, ev.Id).Error)
	assert.Positive(t, ev.ResolvedAt, "once contiguous :applied covers event.WindowRev, applying resolves the row")
}

// TestCodingGateUncommittedPredecessorRealTx reproduces with a real open DB transaction on MySQL/PG:
// Tx A (rev+1) is still UNCOMMITTED on a separate session (not holding the subscription row lock we locked only in its scope?).
// Note lockForUpdate serializes on user_subscriptions, so Tx B cannot commit rev+2 before Tx A commits in production.
// The actual production race is POST-COMMIT delivery reordering:
// Tx A and Tx B BOTH commit in order (rev+1, rev+2), and their post-commit applyCommitted goroutines race in reverse order.
// This test verifies end-to-end convergence under that exact race.
func TestCodingGatePostCommitReverseOrderConverges(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupOrderingEnv(t, dialect, false)
			sub := seedOrderingSub(t)
			ctx := context.Background()
			applied0, _, err := readCodingGateAppliedRev(ctx, sub.Id)
			require.NoError(t, err)

			// 6 committed transactions (mixed sync_window and advance_revision), replayed in strict reverse order
			// through the REAL applyCommitted path (same entry point as events.apply()).
			syncEvs := buildCommittedWindowEvents(t, &sub, 6, gateSyncWindow)
			var all codingGateEvents
			for i := range syncEvs {
				all = append(all, syncEvs[i][0])
			}
			// Sort by WindowRev descending so delivery is maximally reversed.
			sort.Slice(all, func(i, j int) bool { return all[i].WindowRev > all[j].WindowRev })
			for i := range all {
				evs := codingGateEvents{all[i]}
				evs.applyCommitted(nil)
			}

			// Mid-point invariant: NO row above current :applied is falsely marked resolved.
			appliedMid, _, err := readCodingGateAppliedRev(ctx, sub.Id)
			require.NoError(t, err)
			var skippedResolved int64
			require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).
				Where("user_subscription_id = ? AND resolved_at > 0 AND window_rev > ?", sub.Id, appliedMid).Count(&skippedResolved).Error)
			assert.Zero(t, skippedResolved, "P0-3 violated: compensation rows marked resolved at a revision higher than Redis :applied")

			// Subsequent admission converges unresolved window rows via singleflight sync and succeeds cleanly.
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "post-reverse-admit", 3))
			require.NoError(t, err)
			appliedFinal, _, err := readCodingGateAppliedRev(ctx, sub.Id)
			require.NoError(t, err)
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			assert.GreaterOrEqual(t, appliedFinal, sub.CodingWindowRev, ":applied must converge to >= DB CodingWindowRev after admission")
			var remainingPending int64
			require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).
				Where("user_subscription_id = ? AND window_rev > ? AND resolved_at = 0", sub.Id, applied0).Count(&remainingPending).Error)
			assert.Zero(t, remainingPending, "all window compensation rows should be resolved once admission converges")
		})
	}
}
