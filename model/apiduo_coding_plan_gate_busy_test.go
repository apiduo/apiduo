package model

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression for BUG-3: a subscription with concurrency limit 8 under 64 concurrent
// callers must reject excess concurrency with 429 (concurrency_exhausted / gate_busy),
// never produce 5xx coding_gate_unavailable bursts when Redis is healthy.
func TestCodingPlanAdmissionStormHasNo5xxUnderHealthyRedis(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, plan *SubscriptionPlan) {
		sub.CodingConcurrencyLimit = 8
		sub.AmountTotal = 1_000_000_000
		sub.CodingWindow5hQuota = 100_000_000
		sub.CodingWindowWeekQuota = 100_000_000
		plan.CodingConcurrencyLimit = 8
		plan.CodingWindow5hQuota = sub.CodingWindow5hQuota
		plan.CodingWindowWeekQuota = sub.CodingWindowWeekQuota
	})
	require.NoError(t, DB.Model(&fx.sub).Update("amount_total", 1_000_000_000).Error)
	require.NoError(t, DB.Model(&fx.plan).Updates(map[string]any{
		"coding_concurrency_limit": 8, "coding_window_5h_quota": 100_000_000, "coding_window_week_quota": 100_000_000,
	}).Error)
	_, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "warmup-gate-busy", 1000))
	require.NoError(t, err)

	stop := time.Now().Add(2 * time.Second)
	var mu sync.Mutex
	var fiveXX, okCount, conc429, busy429, otherErr int
	var maxObservedActive atomic.Int32

	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				id := "storm-" + common.GetUUID() + "-" + time.Now().Format("150405.000000")
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, id, 1000))
				if err == nil {
					// Track peak active leases in Redis for this subscription.
					active := int32(common.RDB.ZCard(t.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Val())
					for {
						prev := maxObservedActive.Load()
						if active <= prev || maxObservedActive.CompareAndSwap(prev, active) {
							break
						}
					}
					time.Sleep(10 * time.Millisecond)
					mu.Lock()
					okCount++
					mu.Unlock()
					if settleErr := SettleCodingPlanReservation(id, 1000); settleErr != nil {
						mu.Lock()
						otherErr++
						mu.Unlock()
					}
					continue
				}
				mu.Lock()
				ge, isGate := err.(*CodingPlanGateError)
				switch {
				case isGate && ge.Status >= 500:
					fiveXX++
				case isGate && ge.Code == codingplan.CodeConcurrencyExhausted && ge.Status == 429:
					conc429++
				case isGate && ge.Code == codingplan.CodeGateBusy && ge.Status == 429 && ge.RetryAfter == 1 && ge.Retryable:
					busy429++
				default:
					otherErr++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	assert.Zero(t, fiveXX, "healthy Redis burst must never return 5xx")
	assert.Zero(t, otherErr, "unexpected non-gate errors")
	assert.Positive(t, okCount)
	assert.LessOrEqual(t, int(maxObservedActive.Load()), 8, "active lease count must never exceed subscription concurrency limit 8")
	t.Logf("storm result: ok=%d concurrency429=%d busy429=%d max_active_observed=%d", okCount, conc429, busy429, maxObservedActive.Load())
}

func TestCodingPlanGateBusySemanticsAndRedisFailureMapping(t *testing.T) {
	sem, ok := codingplan.ErrorSemanticsOf(codingplan.CodeGateBusy)
	require.True(t, ok)
	assert.Equal(t, 429, sem.Status)
	assert.True(t, sem.Retryable)
	assert.Equal(t, 1, sem.RetryAfterSeconds)

	// Redis disabled still fails closed with 503 coding_gate_unavailable (not 429).
	fx := seedCodingAdmissionFixture(t, nil)
	prevEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevEnabled })
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "no-redis-still-503", 10))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
}

func TestCodingPlanStaleAppliedRevCatchesUpWithoutRebuild(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, plan *SubscriptionPlan) {
		sub.CodingConcurrencyLimit = 8
		sub.AmountTotal = 1_000_000_000
		sub.CodingWindow5hQuota = 100_000_000
		sub.CodingWindowWeekQuota = 100_000_000
		plan.CodingConcurrencyLimit = 8
		plan.CodingWindow5hQuota = sub.CodingWindow5hQuota
		plan.CodingWindowWeekQuota = sub.CodingWindowWeekQuota
	})
	_, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "stale-base", 1000))
	require.NoError(t, err)

	for _, id := range []string{"stale-a", "stale-b", "stale-c"} {
		_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, id, 500))
		require.NoError(t, err)
		require.NoError(t, SettleCodingPlanReservation(id, 0), "zero-delta settle")
	}
	var subNow UserSubscription
	require.NoError(t, DB.First(&subNow, fx.sub.Id).Error)
	expectedRev := subNow.CodingWindowRev
	require.GreaterOrEqual(t, expectedRev, int64(5))

	// Natural out-of-order application: replay rows in REVERSE revision order and mark
	// them resolved (exactly what racing goroutines' events.apply() does when each row
	// returns OK from Lua despite not advancing the contiguous :applied pointer).
	var allRows []CodingPlanGateCompensation
	require.NoError(t, DB.Where("user_subscription_id = ? AND window_rev > ? AND window_rev <= ?", fx.sub.Id, 1, expectedRev).Order("window_rev ASC").Find(&allRows).Error)
	require.Greater(t, len(allRows), 2)
	// Rewind :applied to the pre-batch revision to represent 6 just-committed transactions
	// whose post-commit events.apply() goroutines are about to race.
	_ = common.RDB.Set(t.Context(), codingGateAppliedKey(fx.sub.Id), "1:0", 0).Err()
	appliedRev0, present0, err := readCodingGateAppliedRev(t.Context(), fx.sub.Id)
	require.NoError(t, err)
	require.True(t, present0)
	require.Equal(t, int64(1), appliedRev0)

	for i := len(allRows) - 1; i >= 0; i-- {
		require.NoError(t, allRows[i].apply())
		require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("id = ?", allRows[i].Id).Updates(map[string]any{"resolved_at": common.GetTimestamp(), "claim_until": 0}).Error)
	}
	appliedStuck, presentStuck, err := readCodingGateAppliedRev(t.Context(), fx.sub.Id)
	require.NoError(t, err)
	require.True(t, presentStuck)
	require.Less(t, appliedStuck, expectedRev, "reverse-order apply must leave :applied stuck below DB rev (continuity skip)")
	var pendingComp int64
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("user_subscription_id = ? AND resolved_at = 0", fx.sub.Id).Count(&pendingComp).Error)
	require.Zero(t, pendingComp, "all rows marked resolved -> admission sees Pending=0 and hits STALE_GATE")

	// Next admission must self-heal via ordered catch-up without 503 or full rebuild floor write.
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "stale-next-after-gap", 200))
	require.NoError(t, err, "STALE_GATE with complete compensation history must self-heal by ordered catch-up, not 503")

	appliedAfter, presentAfter, err := readCodingGateAppliedRev(t.Context(), fx.sub.Id)
	require.NoError(t, err)
	require.True(t, presentAfter)
	require.GreaterOrEqual(t, appliedAfter, expectedRev, ":applied must catch up past pre-request DB rev")
	assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowFloorKey(fx.sub.Id)).Val(), "catch-up must not write rebuild floor key")

	// Structural hole (missing intermediate compensation row) falls back to authoritative rebuild and succeeds.
	var midRow CodingPlanGateCompensation
	require.NoError(t, DB.Where("user_subscription_id = ? AND window_rev > 2", fx.sub.Id).Order("window_rev ASC").First(&midRow).Error)
	require.NoError(t, DB.Delete(&midRow).Error)
	holeBase := midRow.WindowRev - 1
	_ = common.RDB.Set(t.Context(), codingGateAppliedKey(fx.sub.Id), strconv.FormatInt(holeBase, 10)+":100", 0).Err()
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "stale-after-hole", 100))
	require.NoError(t, err, "genuine history hole must fall back to authoritative rebuild and admit cleanly")
}

func TestCodingPlanFreshNonZeroGenerationWithMissingAppliedRebuilds(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindowGeneration = 3
		sub.CodingWindowRev = 0
	})
	_, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	// Fresh subscription with rev=0 and generation=3 has no Redis :generation or :applied key yet.
	// gateStatus returns STALE_GATE ("gen" != '3' && rev == '0'), which MUST fall back to authoritative
	// rebuild exactly once and admit, never spin forever in catch-up.
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "fresh-gen3", 10))
	require.NoError(t, err)
	applied, present, err := readCodingGateAppliedRev(t.Context(), fx.sub.Id)
	require.NoError(t, err)
	require.True(t, present)
	assert.Equal(t, int64(1), applied)
}
