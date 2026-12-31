package model

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

// STALE_GATE version-catchup (self-review 0.0.436):
//
// Every transaction that advances user_subscriptions.coding_window_rev inserts
// exactly one compensation row in the same transaction, in ascending
// window_rev order. After commit, each goroutine replays only its own in-memory
// event slice (events.apply()), so concurrent commits can apply window_rev N+1
// to Redis before window_rev N.
//
// The window-sync and release-concurrency Lua scripts intentionally refuse to
// advance :applied across a version gap (continuity proof), but still return OK
// after updating buckets/leases, which marks the skipped N+1 row resolved. Once
// N lands, Redis :applied is stuck at N while DB coding_window_rev is N+1 and no
// unresolved compensation row exists for N+1. The next admission then receives
// STALE_GATE from gateStatus and used to fall straight into a full gate rebuild
// (acquiring the exclusive `hold` lock and failing concurrent requests with 503).
//
// catchUpStaleCodingPlanAppliedRev repairs the contiguous prefix directly from
// durable compensation rows in window_rev order without holding `hold` and
// without mutating compensation row state (resolved_at/attempts). Lua scripts
// remain idempotent. Only when continuity cannot be established (genuinely
// missing rows, lost window counters, or legacy rows) does it return false so
// the caller falls back to authoritative rebuild.

const (
	staleRevCatchUpMaxWindow  = 5000
	staleRevCatchUpRounds     = 3
	staleRevCatchUpBatchSize  = 500
	staleRevCatchUpMaxBatches = 64
	staleRevCatchUpBusyBudget = 600 * time.Millisecond
	staleRevCatchUpBusySleep  = 15 * time.Millisecond
)

// errCodingPlanWindowStaleSentinel identifies STALE_GATE specifically while
// remaining wrapped inside errCodingPlanWindowMemberMissing so all non-admission
// callers keep their existing recovery-required behavior.
var errCodingPlanWindowStaleSentinel = errors.New("STALE_GATE")

func parseCodingGateAppliedRev(raw string) (int64, bool) {
	if raw == "" || raw == "lost" {
		return 0, false
	}
	revStr, _, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, false
	}
	rev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || rev < 0 {
		return 0, false
	}
	return rev, true
}

func readCodingGateAppliedRev(ctx context.Context, sid int) (int64, bool, error) {
	val, err := common.RDB.Get(ctx, codingGateAppliedKey(sid)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	rev, ok := parseCodingGateAppliedRev(val)
	if !ok {
		// Corrupted value such as literal "lost": requires authoritative rebuild.
		return 0, false, errCodingGateRebuilding
	}
	return rev, true, nil
}

func isWindowSyncCompensationKind(kind string) bool {
	switch kind {
	case gateSyncWindow, gateReleaseAll, gateReleaseConcurrency, gateAdvanceRevision:
		return true
	default:
		return false
	}
}

// applyCodingPlanRevisionEvent applies one durable compensation event to Redis
// without touching its DB resolution/claim bookkeeping.
func applyCodingPlanRevisionEvent(ctx context.Context, ev *CodingPlanGateCompensation) error {
	switch ev.Kind {
	case gateSyncWindow, gateReleaseAll:
		_, err := ev.syncRedisContext(ctx, nil)
		return err
	case gateReleaseConcurrency, gateAdvanceRevision:
		keys := []string{codingPlanGateHoldKey(ev.UserSubscriptionId), codingGateAppliedKey(ev.UserSubscriptionId)}
		if ev.Kind == gateReleaseConcurrency {
			keys = append(keys, codingPlanConcurrencyKeys(ev.UserSubscriptionId, ev.SeatId)...)
		}
		result, err := codingPlanReleaseConcurrencyScript.Run(ctx, common.RDB, keys,
			codingGateMember(ev.RequestId), ev.WindowRev-1, ev.WindowRev).Text()
		if err != nil {
			return err
		}
		return codingGateCompensationResult(result, nil)
	default:
		return errors.New("non-advancing compensation kind cannot prove revision")
	}
}

// catchUpStaleCodingPlanAppliedRev returns (caughtUp, forceRebuild, err).
// forceRebuild=true means the divergence is structural (missing window keys,
// holes in compensation history, lost generation) and must go straight to
// authoritative rebuild rather than busy-retrying catch-up.
func catchUpStaleCodingPlanAppliedRev(sid int) (caughtUp bool, forceRebuild bool, err error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return false, false, err
	}
	ctx := context.Background()
	for round := 0; round < staleRevCatchUpRounds; round++ {
		var target UserSubscription
		if q := DB.WithContext(ctx).Select("coding_window_rev", "coding_window_generation").Where("id = ?", sid).First(&target); q.Error != nil {
			return false, false, q.Error
		}
		appliedRev, exists, rErr := readCodingGateAppliedRev(ctx, sid)
		if rErr != nil {
			return false, false, rErr
		}
		if !exists {
			// :applied never initialized (fresh subscription or generation mismatch)
			// or lost — let authoritative rebuild initialize generation/applied.
			return false, true, nil
		}
		if appliedRev >= target.CodingWindowRev {
			// :applied already >= DB rev yet STALE_GATE fired: generation mismatch
			// or stale generation flag, not a simple lagging prefix.
			return false, true, nil
		}
		if target.CodingWindowRev-appliedRev > staleRevCatchUpMaxWindow {
			return false, true, nil
		}

		cursor := appliedRev
		batches := 0
		for cursor < target.CodingWindowRev && batches < staleRevCatchUpMaxBatches {
			batches++
			var rows []CodingPlanGateCompensation
			q := DB.WithContext(ctx).
				Where("user_subscription_id = ? AND window_rev > ? AND window_rev <= ? AND "+codingGateTrustedPayload(), sid, cursor, target.CodingWindowRev).
				Order("window_rev ASC").Limit(staleRevCatchUpBatchSize).Find(&rows)
			if q.Error != nil {
				return false, false, q.Error
			}
			if len(rows) == 0 {
				return false, true, nil
			}
			madeProgress := false
			for i := range rows {
				ev := &rows[i]
				if ev.WindowRev != cursor+1 || !isWindowSyncCompensationKind(ev.Kind) {
					return false, true, nil
				}
				applyErr := applyCodingPlanRevisionEvent(ctx, ev)
				if applyErr != nil {
					if codingPlanWindowRecoveryRequired(applyErr) {
						return false, true, nil
					}
					if errors.Is(applyErr, errCodingGateRebuilding) || strings.Contains(applyErr.Error(), "REBUILDING") {
						if !waitCodingGateAppliedAtLeast(ctx, sid, ev.WindowRev, staleRevCatchUpBusyBudget) {
							return false, false, newCodingPlanGateBusyError("Coding Plan window catch-up busy, retry shortly")
						}
						break
					}
					return false, false, applyErr
				}
				newApplied, present, checkErr := readCodingGateAppliedRev(ctx, sid)
				if checkErr != nil {
					return false, false, checkErr
				}
				if !present || newApplied < ev.WindowRev {
					if holdBusy, _ := common.RDB.Exists(ctx, codingPlanGateHoldKey(sid)).Result(); holdBusy > 0 &&
						waitCodingGateAppliedAtLeast(ctx, sid, ev.WindowRev, staleRevCatchUpBusyBudget) {
						break
					}
					return false, true, nil
				}
				cursor = ev.WindowRev
				madeProgress = true
			}
			if !madeProgress {
				// A concurrent actor advanced :applied or is rebuilding; re-read cursor before continuing.
				curApplied, presentNow, err := readCodingGateAppliedRev(ctx, sid)
				if err != nil {
					return false, false, err
				}
				if !presentNow {
					return false, true, nil
				}
				if curApplied <= cursor {
					return false, false, nil
				}
				cursor = curApplied
			}
		}

		var latestRev struct{ Rev int64 }
		if err := DB.WithContext(ctx).Model(&UserSubscription{}).Select("coding_window_rev AS rev").Where("id = ?", sid).Take(&latestRev).Error; err != nil {
			return false, false, err
		}
		appliedNow, presentNow, rErr := readCodingGateAppliedRev(ctx, sid)
		if rErr != nil {
			return false, false, rErr
		}
		if presentNow && appliedNow >= latestRev.Rev {
			return true, false, nil
		}
	}
	// Exhausted catch-up rounds without confirming applied >= DB rev: do not loop,
	// let caller fall back to authoritative rebuild or 429.
	appliedNow, presentNow, rErr := readCodingGateAppliedRev(ctx, sid)
	if rErr != nil {
		return false, false, rErr
	}
	if !presentNow {
		return false, true, nil
	}
	var latestRev struct{ Rev int64 }
	if err := DB.WithContext(ctx).Model(&UserSubscription{}).Select("coding_window_rev AS rev").Where("id = ?", sid).Take(&latestRev).Error; err != nil {
		return false, false, err
	}
	if appliedNow >= latestRev.Rev {
		return true, false, nil
	}
	return false, false, nil
}

func waitCodingGateAppliedAtLeast(ctx context.Context, sid int, minRev int64, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for {
		applied, present, err := readCodingGateAppliedRev(ctx, sid)
		if err == nil && present && applied >= minRev {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(staleRevCatchUpBusySleep)
	}
}
