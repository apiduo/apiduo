package model

import (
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
