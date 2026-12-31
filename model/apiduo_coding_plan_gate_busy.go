package model

import (
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
)

// Coding Plan admission congestion handling (BUG-3):
// Positive-settlement intents normally commit within a few milliseconds, but the
// legacy admission loop retried only ~100ms before failing closed with 503
// coding_gate_unavailable. Intent waits now get a bounded budget with jitter,
// window flushes use true singleflight (followers share the leader's result and
// outcome and do not re-run the flush themselves), and window confirmation timeouts
// return HTTP 429 coding_gate_busy (Retry-After: 1). Redis outages stay 503.

const (
	codingAdmissionIntentBudget   = 3500 * time.Millisecond
	codingAdmissionWindowBudget   = 1200 * time.Millisecond
	codingAdmissionWindowPollBase = 20 * time.Millisecond
)

var codingGateBusyCount atomic.Uint64

func newCodingPlanGateBusyError(message string) *CodingPlanGateError {
	codingGateBusyCount.Add(1)
	semantics, _ := codingplan.ErrorSemanticsOf(codingplan.CodeGateBusy)
	return &CodingPlanGateError{
		Code:       codingplan.CodeGateBusy,
		Message:    message,
		Status:     semantics.Status,
		Retryable:  semantics.Retryable,
		RetryAfter: semantics.RetryAfterSeconds,
	}
}

// TakeCodingPlanGateBusyCounters returns and resets the number of coding_gate_busy
// rejections emitted since the last call (used by maintenance progress reporting).
func TakeCodingPlanGateBusyCounters() uint64 {
	return codingGateBusyCount.Swap(0)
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

type codingWindowFlight struct {
	done chan struct{}
	err  error
}

// Window flights are stored in two sharded fixed-size maps keyed by sid%1024 so
// entries are removed on completion and never accumulate historical subscription IDs.
const codingWindowFlightShardCount = 1024

var (
	codingWindowFlightLocks [codingWindowFlightShardCount]sync.Mutex
	codingWindowFlightMaps  [codingWindowFlightShardCount]map[int]*codingWindowFlight
)

// runCodingWindowSingleFlight executes syncPendingCodingWindows once per concurrent
// burst per subscription. Followers block only until the in-flight flush finishes
// (or until deadline), then read its error result without re-claiming events.
func runCodingWindowSingleFlight(sid int, deadline time.Time) error {
	idx := ((sid % codingWindowFlightShardCount) + codingWindowFlightShardCount) % codingWindowFlightShardCount
	mu := &codingWindowFlightLocks[idx]

	mu.Lock()
	m := codingWindowFlightMaps[idx]
	if m == nil {
		m = make(map[int]*codingWindowFlight, 4)
		codingWindowFlightMaps[idx] = m
	}
	if f, ok := m[sid]; ok {
		mu.Unlock()
		// Follower: wait for the leader's result, bounded by deadline.
		rem := time.Until(deadline)
		if rem <= 0 {
			return errCodingWindowFlightWaitExpired
		}
		timer := time.NewTimer(rem)
		defer timer.Stop()
		select {
		case <-f.done:
			return f.err
		case <-timer.C:
			return errCodingWindowFlightWaitExpired
		}
	}

	f := &codingWindowFlight{done: make(chan struct{})}
	m[sid] = f
	mu.Unlock()

	f.err = syncPendingCodingWindows(sid)
	close(f.done)

	mu.Lock()
	if cur, ok := m[sid]; ok && cur == f {
		delete(m, sid)
	}
	mu.Unlock()
	return f.err
}

var errCodingWindowFlightWaitExpired = errors.New("coding window flight wait expired")
