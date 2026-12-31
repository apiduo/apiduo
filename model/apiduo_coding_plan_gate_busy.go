package model

import (
	"math/rand/v2"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
)

// Coding Plan admission congestion handling (BUG-3):
// Positive-settlement intents normally commit within a few milliseconds, but the
// legacy admission loop retried only ~100ms before failing closed with 503
// coding_gate_unavailable. Under burst load that turned ordinary settlement
// overlap into 5xx storms. Intent waits now get a bounded 2s budget with jitter,
// window flushes are coalesced per subscription, and window confirmation timeouts
// return HTTP 429 coding_gate_busy (Retry-After: 1). Redis outages stay 503.

const codingAdmissionIntentBudget = 2 * time.Second

func newCodingPlanGateBusyError(message string) *CodingPlanGateError {
	semantics, _ := codingplan.ErrorSemanticsOf(codingplan.CodeGateBusy)
	return &CodingPlanGateError{
		Code:       codingplan.CodeGateBusy,
		Message:    message,
		Status:     semantics.Status,
		Retryable:  semantics.Retryable,
		RetryAfter: semantics.RetryAfterSeconds,
	}
}

func codingAdmissionRetryDelay(attempt int) time.Duration {
	base := time.Millisecond << min(attempt, 4)
	jitter := time.Duration(rand.Int64N(int64(base/2)+1)) - base/4
	d := base + jitter
	if d < time.Millisecond {
		return time.Millisecond
	}
	return d
}

type codingWindowSyncFlight struct {
	mu sync.Mutex
}

var codingWindowSyncFlights sync.Map // sid -> *codingWindowSyncFlight

// syncPendingCodingWindowsCoalesced deduplicates window flushes per subscription in
// this process so many concurrent waiters do not all CAS-claim the same events.
func syncPendingCodingWindowsCoalesced(sid int) error {
	raw, _ := codingWindowSyncFlights.LoadOrStore(sid, &codingWindowSyncFlight{})
	f := raw.(*codingWindowSyncFlight)
	f.mu.Lock()
	defer f.mu.Unlock()
	return syncPendingCodingWindows(sid)
}
