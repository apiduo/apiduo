package model

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// P1-3 consume log visibility:
//
// ClickHouse ingestion already batches through logWriter with a local write-ahead spool,
// so crash durability is covered. The 3–5s delay users saw after a 200 response came
// from logWriter only flushing on a fixed ticker (LOG_WRITER_INTERVAL_MS: 2s in prod,
// 5s default) — enqueueLog never woke the writer. Flushing per row instead would turn
// traffic into 1-row ClickHouse inserts ("Too many parts").
//
// Two small mechanisms close the window without touching billing or retry/spool logic:
//  1. Micro-batch wake: consume/refund enqueues nudge a dedicated non-forced wake signal.
//     run() coalesces arrivals for a short window (default 120ms, LOG_CONSUME_COALESCE_MS),
//     flushes full batches immediately, and drains any remaining tail after each batch
//     rather than parking until the next long ticker tick. Non-forced flushes always
//     respect retryAt backoff and spool backpressure, and the stop path always runs first.
//  2. Bounded read drain: before /api/log/self and /api/log query ClickHouse, if the writer
//     still has unconfirmed rows it nudges the non-forced wake and waits up to a small budget
//     (default 120ms, LOG_CONSUME_READ_WAIT_MS) for the queue, pending list and in-flight
//     flush to clear. "Durable" is defined by logWriter itself: flush() holds flushMu across
//     collect -> spool append -> ClickHouse INSERT -> confirm, so the flush lock being free
//     with empty queues/pending means every enqueued row has reached the log database.
//     On timeout, backoff or shutdown it simply queries whatever is already in ClickHouse.

const (
	consumeVisibilityDefaultCoalesce = 120 * time.Millisecond
	consumeVisibilityDefaultReadWait = 120 * time.Millisecond
)

func isConsumeOrRefundLog(log *Log) bool {
	return log != nil && (log.Type == LogTypeConsume || log.Type == LogTypeRefund)
}

func consumeVisibilityCoalesceWindow() time.Duration {
	ms, err := strconv.Atoi(os.Getenv("LOG_CONSUME_COALESCE_MS"))
	if err != nil || ms < 0 || ms > 2000 {
		return consumeVisibilityDefaultCoalesce
	}
	return time.Duration(ms) * time.Millisecond
}

func consumeVisibilityReadBudget() time.Duration {
	ms, err := strconv.Atoi(os.Getenv("LOG_CONSUME_READ_WAIT_MS"))
	if err != nil || ms < 0 || ms > 2000 {
		return consumeVisibilityDefaultReadWait
	}
	return time.Duration(ms) * time.Millisecond
}

// ConsumeVisibilityReadBudget returns the bounded wait budget for log page reads.
func ConsumeVisibilityReadBudget() time.Duration {
	return consumeVisibilityReadBudget()
}

func (w *logWriter) signalConsumeWake() {
	if w == nil || w.fastWake == nil {
		return
	}
	select {
	case w.fastWake <- struct{}{}:
	default:
	}
}

func (w *logWriter) consumeWakeChan() <-chan struct{} {
	if w == nil {
		return nil
	}
	return w.fastWake
}

func (w *logWriter) flushNudgeChan() <-chan struct{} {
	if w == nil {
		return nil
	}
	return w.flushNudge
}

// nudgeConsumeFlush asks the writer to run one immediate non-forced flush without jumping retryAt.
func (w *logWriter) nudgeConsumeFlush() {
	if w == nil || w.flushNudge == nil {
		return
	}
	select {
	case w.flushNudge <- struct{}{}:
	default:
	}
}

// FlushConsumeLogsForRead waits briefly for already-enqueued logs to reach the log
// database so /api/log/self reflects recent settled usage. It never forces an insert
// during ClickHouse backoff, never blocks past budget, and ignores non-ClickHouse stores.
func FlushConsumeLogsForRead(ctx context.Context, budget time.Duration) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) || budget <= 0 || ctx.Err() != nil {
		return
	}
	apiduoLogWriterMu.Lock()
	w := apiduoLogWriter
	apiduoLogWriterMu.Unlock()
	if w == nil || w.fastWake == nil {
		return
	}
	if !w.pendingWork() {
		return
	}
	w.nudgeConsumeFlush()

	ticker := time.NewTicker(8 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-ticker.C:
			if !w.pendingWork() {
				return
			}
		}
	}
}
