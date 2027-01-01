package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/wsmanager"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The asynchronous log writer decouples request handling from log persistence.
//
// Every log row used to be inserted synchronously on the request path. With a
// ClickHouse log database that insert waits for the server side async-insert
// buffer to flush, so a slow or busy log database directly stalls API requests.
// The writer moves that wait onto one background goroutine and keeps a local
// write-ahead copy of each batch, so a restart replays unfinished batches
// instead of losing rows that reconciliation depends on.
//
// The writer inserts through the native ClickHouse batch API rather than
// GORM: the GORM ClickHouse driver expands a batch into one prepared statement
// and executes it row by row, which costs one round trip per row and re-enters
// the async-insert buffer for every row. A native batch sends the whole batch
// as one request.
//
// Ordering guarantees: rows reach the log database in enqueue order, possibly
// late by one batch interval. Delivery is at-least-once - a crash between the
// insert and the marker write replays that batch, so reconciliation queries
// must de-duplicate on request_id.

const (
	logWriterDefaultInterval = 5 * time.Second
	logWriterDefaultBatch    = 2000
	logWriterDefaultQueue    = 100000
	logWriterMaxBatch        = 50000
	logWriterMaxInterval     = 60 * time.Second
	// How long a caller waits for queue space before falling back to the
	// synchronous insert path.
	logWriterDefaultEnqueueWait = 1000 // milliseconds

	// APIDUO:coding-log-attribution:BEGIN
	clickHouseLogInsertStatement = "INSERT INTO logs (" + clickHouseLogColumnList + ")"
	clickHouseLogColumnList      = "id, user_id, created_at, type, content, username, token_name, model_name, " +
		"quota, prompt_tokens, completion_tokens, use_time, use_time_ms, is_stream, channel_id, token_id, " +
		"`group`, ip, request_id, upstream_request_id, other, " +
		"coding_subscription_id, coding_seat_id, coding_token_id, coding_origin_request_id, coding_event_kind"
	// APIDUO:coding-log-attribution:END
)

// These are variables rather than constants so the stall and heartbeat paths can
// be exercised in seconds instead of minutes.
var (
	// logWriterFlushTimeout bounds one insert handoff. A batch that is not
	// acknowledged inside this budget is abandoned to the spool and retried,
	// instead of holding the flush loop.
	logWriterFlushTimeout = 60 * time.Second
	// logWriterStallRounds is how many consecutive rounds must fail before the
	// connection is treated as dead and rebuilt. At the default two second
	// interval this is single-digit seconds: long enough to ride out one slow
	// insert, short enough that a wedged connection never parks the queue.
	logWriterStallRounds = 3
	// logWriterHeartbeatInterval is how often the writer prints its counters.
	// A quiet site still needs proof that the writer is alive: without it,
	// "nothing to log" and "writer stopped" look identical from outside.
	logWriterHeartbeatInterval = 5 * time.Minute
)

// logInserter stores a batch of rows. It exists so the writer can be exercised
// against a test database while production uses the native ClickHouse batch.
type logInserter interface {
	Insert(ctx context.Context, rows []*Log) error
	Close() error
}

type logWriter struct {
	acceptMu sync.RWMutex
	ch       chan *Log
	interval time.Duration
	batchMax int
	spool    *logSpool
	dial     func() (logInserter, error)

	// inserterMu guards inserter: the flush loop reads it while a stall
	// recovery may swap in a new connection.
	inserterMu   sync.Mutex
	inserter     logInserter
	closing      bool
	reconnecting bool

	// busy is the "one insert in flight" token. Insert can block for a long
	// time on a half-open connection, so a blocking wait here would wedge the
	// flush loop instead of just the current batch. Losing the race means this
	// round is skipped and its rows stay in pending; it never means starting a
	// second insert goroutine.
	busy atomic.Bool
	// gen invalidates an insert that was already in flight when the connection
	// was rebuilt: it must not clear the token its successor now holds.
	gen uint64

	// stalled counts consecutive rounds that could not hand a batch over.
	stalled int

	lastBeat time.Time

	stop         chan struct{}
	done         chan struct{}
	deliveryDone <-chan struct{} // 在 close(stop) 后可读，预留最后一段预算给本地落盘。
	unspooled    atomic.Int64

	// pending holds a batch whose insert failed. It is retried with the next
	// flush so a transient log-database error does not lose the rows.
	pending    []*Log
	flushMu    sync.Mutex
	wake       chan struct{}
	pendingEnd logSpoolMarker
	failures   int
	retryAt    time.Time

	// spoolDirty records that the last disk append failed. Those rows then live
	// only in pending, so the next flush has to write the whole batch again —
	// otherwise a restart loses whatever never reached the spool.
	spoolDirty bool
	// fastWake requests a coalesced micro-batch flush (producers); flushNudge requests an immediate
	// non-forced flush (bounded read barrier). Separate channels keep read barriers from shattering batches.
	fastWake   chan struct{}
	flushNudge chan struct{}
	// 一旦内存重试队列截断，本进程不能再确认后续批次，否则会跳过磁盘上未投递的记录。
	spoolGap bool

	written  atomic.Int64
	replayed atomic.Int64
	failed   atomic.Int64
	// dropped counts rows handed back to the synchronous path because the queue
	// stayed full for the whole wait. They are stored, not lost.
	dropped atomic.Int64
}

var (
	writerLifecycle       sync.Mutex
	logWriterShuttingDown atomic.Bool
	apiduoLogWriter       *logWriter
	apiduoLogWriterMu     sync.Mutex

	// logWriterEnqueueWait bounds the queue-full wait. Zero or negative values
	// fall back to the default so a typo cannot reintroduce the unbounded block.
	logWriterEnqueueWait = func() time.Duration {
		ms := common.GetEnvOrDefault("LOG_WRITER_ENQUEUE_WAIT_MS", logWriterDefaultEnqueueWait)
		if ms <= 0 {
			ms = logWriterDefaultEnqueueWait
		}
		return time.Duration(ms) * time.Millisecond
	}()
)

// ClickHouse 始终重放同步补偿目录。主队列仅在开启异步写入时启动。
func StartLogWriter() error { return startLogWriter(verifiedLogInserter) }

func startLogWriter(open func(string) (*clickHouseLogInserter, error)) (startErr error) {
	writerLifecycle.Lock()
	defer writerLifecycle.Unlock()
	logReplayBlocked.Store(true)
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) || os.Getenv("LOG_SQL_DSN") == "" && !common.GetEnvOrDefaultBool("LOG_WRITER_ASYNC", false) {
		return restoreLogGaps()
	}
	var probeFailure error
	defer func() {
		if startErr == nil {
			startErr = restoreLogGaps()
			if probeFailure != nil && startErr == nil {
				taskLogProducers.Lock()
				blocked := hasTaskCheckpointsLocked() || logReplayBlocked.Load() || fallbackCorruption.Load()
				taskLogProducers.Unlock()
				if blocked {
					logReplayBlocked.Store(true)
					startErr = fmt.Errorf("%w; unresolved log gaps block synchronous downgrade", probeFailure)
				} else {
					common.SysError(common.LogText("log writer degraded to synchronous delivery: %s", probeFailure.Error()))
				}
			}
		}
	}()
	if os.Getenv("LOG_SQL_DSN") != "" {
		if err := startLogFallback(); err != nil {
			return fmt.Errorf("start log fallback: %w", err)
		}
	}
	if !common.GetEnvOrDefaultBool("LOG_WRITER_ASYNC", false) {
		// 关闭异步写入并不会消除上次退出留下的未确认批次。
		if os.Getenv("LOG_SQL_DSN") != "" {
			spool, err := newLogSpool(common.GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", "data/log_spool"), 0)
			if err != nil {
				return err
			}
			_, _, err = spool.ForEachPending(func([]byte) error { return fmt.Errorf("log spool requires replay with LOG_WRITER_ASYNC enabled") })
			return err
		}
		return nil
	}

	dsn := os.Getenv("LOG_SQL_DSN")
	inserter, err := open(dsn)
	if errors.Is(err, errLogTargetProbe) {
		probeFailure = err
	} else if err != nil {
		return err
	}

	dir := common.GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", "data/log_spool")
	spool, err := newLogSpool(dir, int64(common.GetEnvOrDefault("LOG_WRITER_SPOOL_MAX_MB", 64))<<20)
	if err != nil {
		if inserter != nil {
			_ = inserter.Close()
		}
		return err
	}
	if probeFailure != nil {
		if err := spool.requireConfirmed(); err != nil {
			return fmt.Errorf("%w; refusing synchronous downgrade: %w", probeFailure, err)
		}
		return nil
	}

	intervalMs := common.GetEnvOrDefault("LOG_WRITER_INTERVAL_MS", int(logWriterDefaultInterval/time.Millisecond))
	if intervalMs <= 0 || time.Duration(intervalMs)*time.Millisecond > logWriterMaxInterval {
		intervalMs = int(logWriterDefaultInterval / time.Millisecond)
	}
	batchMax := common.GetEnvOrDefault("LOG_WRITER_BATCH_SIZE", logWriterDefaultBatch)
	if batchMax <= 0 || batchMax > logWriterMaxBatch {
		batchMax = logWriterDefaultBatch
	}
	queueSize := common.GetEnvOrDefault("LOG_WRITER_QUEUE_SIZE", logWriterDefaultQueue)
	if queueSize <= 0 {
		queueSize = logWriterDefaultQueue
	}

	writer := &logWriter{
		ch:       make(chan *Log, queueSize),
		interval: time.Duration(intervalMs) * time.Millisecond,
		batchMax: batchMax,
		spool:    spool,
		dial:     func() (logInserter, error) { return open(dsn) },
		inserter: inserter,
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	writer.fastWake = make(chan struct{}, 1)
	writer.flushNudge = make(chan struct{}, 1)

	replayed, err := writer.replay()
	if err != nil {
		// 新批次的 Confirm 会越过未重放的旧文件。保留现场，由调用方记录错误并走同步写入。
		_ = spool.Close()
		_ = inserter.Close()
		return fmt.Errorf("log writer replay failed: %w", err)
	}

	apiduoLogWriterMu.Lock()
	apiduoLogWriter = writer
	apiduoLogWriterMu.Unlock()

	go writer.run()

	common.SysLog(common.LogText("log writer enabled: dir=%s interval=%s batch=%d queue=%d enqueue_wait=%s replayed=%d",
		dir, writer.interval, batchMax, queueSize, logWriterEnqueueWait, replayed))
	return nil
}

var logProducerWait = 15 * time.Second
var logProducerGrace = 55 * time.Second

// 首次超时只报告在途身份。最终期限后撤销仍未交接的生产者，保留逐事件缺口。
func closeLogAdmission() {
	taskLogProducers.Lock()
	logWriterShuttingDown.Store(true)
	taskLogProducers.Unlock()
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return
	}
	for _, deadline := range []time.Duration{logProducerWait, logProducerGrace} {
		err := WaitTaskBillingLogProducersIdle(context.Background(), 0, 1<<63-1, deadline)
		if err == nil {
			return
		}
		taskLogProducers.Lock()
		for p := range taskLogProducers.active {
			p.waiting = true
			common.SysError(common.LogText("Waiting for log handoff (request_id=%q user_id=%d created_at=%d)", p.row.RequestId, p.row.UserId, p.row.CreatedAt))
		}
		taskLogProducers.Unlock()
	}
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	for p := range taskLogProducers.active {
		p.expired.Store(true)
		if !p.preflight {
			recordLogGap(&p.row, "unresolved handoff at final shutdown deadline")
		}
		p.removeLocked()
	}
	for _, r := range taskLogProducers.unresolved {
		if !r.persistLocked() {
			recordLogGap(&Log{RequestId: r.key, UserId: r.userID, CreatedAt: r.at}, "unresolved task outbox commit at shutdown")
		}
	}
}

func RecordWebSocketGap(info wsmanager.SessionInfo) { RecordBillingGap(info) }

func RecordBillingGap(info wsmanager.SessionInfo) {
	kind := LogTypeConsume
	if info.Phase == "refund" || info.Phase == "midjourney_refund" {
		kind = LogTypeRefund
	}
	recordLogGap(&Log{Type: kind, RequestId: info.RequestID, CreatedAt: info.Started, UserId: info.UserID, Quota: info.Charged}, fmt.Sprintf("unconfirmed billing kind=%s channel=%d node=%q source=%q token_id=%d subscription_id=%d expected=%d prepaid=%d input=%d output=%d funding=%s token=%s log=%s phase=%s attempted=%d funding_attempt=%d token_attempt=%d funding_confirmed=%d token_confirmed=%d compensation=%s funding_flush=%s token_flush=%s", info.Kind, info.ChannelID, common.NodeName, info.Source, info.TokenID, info.SubscriptionID, info.Expected, info.Prepaid, info.InputTokens, info.OutputTokens, info.Funding, info.Token, info.LogState, info.Phase, info.Attempted, info.FundingAttempt, info.TokenAttempt, info.FundingConfirmed, info.TokenConfirmed, info.Compensation, info.FundingFlush, info.TokenFlush))
}

// HTTP 强制退出可能发生在资金结算与日志登记之间，按本次进程关停标识保留核对依据。
func RecordForcedLogShutdown() {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		recordLogGap(&Log{RequestId: "http-shutdown-" + common.GetUUID(), CreatedAt: common.GetTimestamp()}, fmt.Sprintf("HTTP shutdown interrupted; reconcile in-flight settlements on node %q pid %d", common.NodeName, os.Getpid()))
	}
}

// ShutdownLogWriter flushes everything still queued or pending and closes the
// spool. Call it after the HTTP server stopped accepting requests so no new
// rows are enqueued while it runs.
func ShutdownLogWriter() {
	writerLifecycle.Lock()
	closeLogAdmission()
	fallbackMu.Lock()
	fallbackStopped = true
	fallbackMu.Unlock()
	apiduoLogWriterMu.Lock()
	writer := apiduoLogWriter
	apiduoLogWriterMu.Unlock()
	// 切断入队后先持久留证，不能等 Append 卡住且预算耗尽后才写。
	var guard []string
	if writer != nil {
		writer.acceptMu.Lock()
		if len(writer.ch) > 0 || writer.unspooled.Load() > 0 {
			note := fmt.Sprintf("log writer shutdown in progress node=%q pid=%d detected=%d\n", common.NodeName, os.Getpid(), common.GetTimestamp())
			guard = writePendingLogGap("log-gap-shutdown-"+common.GetUUID()+".pending", note)
			if len(guard) == 0 {
				logReplayBlocked.Store(true)
			}
		}
	}
	ms := common.GetEnvOrDefault("LOG_WRITER_SHUTDOWN_BUDGET_MS", 60000)
	if ms <= 0 || ms > 600000 {
		ms = 60000
	}
	budget := time.Duration(ms) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	delivery, stopDelivery := context.WithTimeout(ctx, budget*4/5)
	defer stopDelivery()
	if writer != nil {
		writer.deliveryDone = delivery.Done()
		close(writer.stop)
		writer.acceptMu.Unlock()
	}
	done := make(chan bool, 1)
	go func() { done <- finishLogWriter(writer) }()
	select {
	case clean := <-done:
		defer writerLifecycle.Unlock()
		if len(guard) > 0 && clean && ctx.Err() == nil {
			resolveShutdownGaps(guard)
		} else if len(guard) > 0 {
			logReplayBlocked.Store(true)
		}
	case <-ctx.Done():
		// 后台即使随后完成也不再有权核销本次凭证。
		go func() { <-done; writerLifecycle.Unlock() }()
		logReplayBlocked.Store(true)
		apiduoLogWriterMu.Lock()
		var unpersisted int64
		if w := apiduoLogWriter; w != nil {
			unpersisted = int64(len(w.ch)) + w.unspooled.Load()
		}
		apiduoLogWriterMu.Unlock()
		common.SysError(common.LogText("log writer shutdown budget exhausted: %d queued or unpersisted rows, delivery or close incomplete", unpersisted))
	}
}

func finishLogWriter(writer *logWriter) (clean bool) {
	defer func() {
		if stopLogFallback() || syncLogActive.Load() != 0 {
			logReplayBlocked.Store(true)
		}
		apiduoLogWriterMu.Lock()
		apiduoLogWriter = nil
		apiduoLogWriterMu.Unlock()
		taskLogProducers.Lock()
		clean = !hasTaskCheckpointsLocked() && !logReplayBlocked.Load() && !fallbackCorruption.Load()
		logWriterShuttingDown.Store(false)
		taskLogProducers.Unlock()
	}()
	if writer == nil {
		return
	}
	<-writer.done
	if (writer.spoolDirty || len(writer.ch) > 0) && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		logReplayBlocked.Store(true)
		if writer.spoolDirty {
			for _, row := range writer.pending {
				recordLogGap(row, "pending batch not persisted during shutdown")
			}
		}
		for len(writer.ch) > 0 {
			recordLogGap(<-writer.ch, "queued event not persisted during shutdown")
		}
	}
	if writer.spoolDirty || writer.spoolGap || len(writer.pending) > 0 || len(writer.ch) > 0 || writer.pendingEnd.File != "" || writer.busy.Load() {
		logReplayBlocked.Store(true)
		common.SysError(common.LogText("log writer shutdown incomplete: unpersisted=%d queued=%d pending=%d spool_gap=%t, verify replay before billing", writer.unspooled.Load(), len(writer.ch), len(writer.pending), writer.spoolGap))
	}
	writer.inserterMu.Lock()
	writer.closing = true
	inserter := writer.inserter
	writer.inserter = nil
	writer.inserterMu.Unlock()

	stats := writer.stats()
	common.SysLog(common.LogText("log writer stopped: written=%d replayed=%d failed=%d fallback=%d",
		stats.Written, stats.Replayed, stats.Failed, stats.Dropped))
	if err := writer.spool.Close(); err != nil {
		logReplayBlocked.Store(true)
		common.SysError(common.LogText("log spool close failed: %s", err.Error()))
	}
	if inserter != nil {
		if err := inserter.Close(); err != nil {
			logReplayBlocked.Store(true)
			common.SysError(common.LogText("log inserter close failed: %s", err.Error()))
		}
	}
	return
}

// enqueueLog hands a row to the background writer. It reports whether the
// writer took ownership; a false result means the caller must insert directly,
// which keeps the synchronous upstream path in charge when the writer is off.
func enqueueLog(log *Log) (bool, error) {
	apiduoLogWriterMu.Lock()
	writer := apiduoLogWriter
	apiduoLogWriterMu.Unlock()
	if writer == nil {
		return false, nil
	}

	writer.acceptMu.RLock()
	defer writer.acceptMu.RUnlock()
	// Shutdown wins over a free slot. After stop the writer goroutine is gone,
	// and reporting "handled" here dropped the row on the floor; handing it back
	// lets the caller fall through to the synchronous insert.
	select {
	case <-writer.stop:
		return false, nil
	default:
	}

	notify := isConsumeOrRefundLog(log)
	select {
	case writer.ch <- log:
		if notify {
			writer.signalConsumeWake()
		}
		return true, nil
	default:
	}

	// A full queue means the log database has not accepted a batch for a while.
	// Wait a bounded amount of time, then hand the row back for a synchronous
	// insert: blocking without a bound turned a slow log database into a
	// request outage, and nothing in the writer may lose the row.
	timer := time.NewTimer(logWriterEnqueueWait)
	defer timer.Stop()
	select {
	case writer.ch <- log:
		if notify {
			writer.signalConsumeWake()
		}
		return true, nil
	case <-writer.stop:
		return false, nil
	case <-timer.C:
		dropped := writer.dropped.Add(1)
		if dropped&63 == 1 {
			common.SysError(common.LogText(
				"log writer queue full for %s; %d row(s) fell back to the synchronous path",
				logWriterEnqueueWait, dropped))
		}
		return false, nil
	}
}

type logWriterStats struct {
	Written  int64
	Replayed int64
	Failed   int64
	Dropped  int64
}

func (w *logWriter) stats() logWriterStats {
	return logWriterStats{
		Written:  w.written.Load(),
		Replayed: w.replayed.Load(),
		Failed:   w.failed.Load(),
		Dropped:  w.dropped.Load(),
	}
}

func (w *logWriter) run() {
	defer close(w.done)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	beat := time.NewTicker(logWriterHeartbeatInterval)
	defer beat.Stop()

	// coalesceTimer / coalesceC: owned exclusively by this goroutine.
	// Armed when new rows arrive while idle; fires flush(false) once the window elapses.
	// Full batches (len(w.ch) >= batchMax) bypass the wait via the pre-select check below.
	var coalesceTimer *time.Timer
	var coalesceC <-chan time.Time
	stopCoalesce := func() {
		if coalesceTimer != nil {
			coalesceTimer.Stop()
		}
		coalesceC = nil
	}
	armCoalesce := func() {
		d := consumeVisibilityCoalesceWindow()
		if coalesceTimer == nil {
			coalesceTimer = time.NewTimer(d)
		} else {
			if !coalesceTimer.Stop() {
				select {
				case <-coalesceTimer.C:
				default:
				}
			}
			coalesceTimer.Reset(d)
		}
		coalesceC = coalesceTimer.C
	}
	defer stopCoalesce()

	// drainStep performs at most one non-forced flush step and schedules any follow-up for remaining rows.
	// Returns false when no further immediate/short-window step should run (idle, backoff or shutdown).
	readDrainMode := false
	drainStep := func(readNudge bool) {
		w.flush(false)
		if len(w.ch) == 0 {
			readDrainMode = false
			stopCoalesce()
			return
		}
		if time.Until(w.currentRetryAt()) > 0 || w.spoolBackpressured() {
			readDrainMode = false
			stopCoalesce()
			return
		}
		if readNudge || readDrainMode || len(w.ch) >= w.batchMax {
			setDelayImmediate(&coalesceTimer, &coalesceC)
		} else {
			armCoalesce()
		}
	}

	for {
		select {
		case <-w.stop:
			for len(w.ch) > 0 {
				blocked := w.spoolBackpressured()
				w.flush(true)
				if blocked && w.spoolBackpressured() {
					common.SysError(common.LogText("log writer disabled during shutdown: %d unpersisted pending rows and %d queued rows", len(w.pending), len(w.ch)))
					return
				}
			}
			w.flush(true)
			if w.spoolDirty {
				common.SysError(common.LogText("log writer disabled during shutdown: %d pending rows not fully persisted", len(w.pending)))
			}
			return
		case <-w.wake:
			w.flush(true)
			readDrainMode = false
			// Continue draining a remaining tail only for production writers (fastWake initialized).
			if w.fastWake != nil && len(w.ch) > 0 && time.Until(w.currentRetryAt()) <= 0 && !w.spoolBackpressured() {
				if len(w.ch) >= w.batchMax {
					setDelayImmediate(&coalesceTimer, &coalesceC)
				} else {
					armCoalesce()
				}
			}
		case <-w.consumeWakeChan():
			// Producer wake: flush full batches immediately; otherwise coalesce into a short window.
			if w.fastWake != nil && len(w.ch) >= w.batchMax && time.Until(w.currentRetryAt()) <= 0 && !w.spoolBackpressured() {
				drainStep(false)
			} else if coalesceC == nil && len(w.ch) > 0 {
				armCoalesce()
			}
		case <-w.flushNudgeChan():
			// Read barrier nudge: flush queued and tail rows promptly (strictly respecting retryAt).
			if time.Until(w.currentRetryAt()) <= 0 && !w.spoolBackpressured() {
				readDrainMode = true
				drainStep(true)
			}
		case <-coalesceC:
			stopCoalesce()
			if time.Until(w.currentRetryAt()) <= 0 && !w.spoolBackpressured() {
				drainStep(false)
			}
		case <-ticker.C:
			w.flush(false)
			if w.fastWake != nil {
				readDrainMode = false
			}
			if w.fastWake != nil && len(w.ch) > 0 && time.Until(w.currentRetryAt()) <= 0 && !w.spoolBackpressured() {
				if len(w.ch) >= w.batchMax {
					setDelayImmediate(&coalesceTimer, &coalesceC)
				} else {
					armCoalesce()
				}
			}
		case <-beat.C:
			w.heartbeat()
		}
	}
}

func setDelayImmediate(timer **time.Timer, ch *<-chan time.Time) {
	if *timer == nil {
		*timer = time.NewTimer(0)
	} else {
		if !(*timer).Stop() {
			select {
			case <-(*timer).C:
			default:
			}
		}
		(*timer).Reset(0)
	}
	*ch = (*timer).C
}

// pendingWork reports whether a flush is in flight or unconfirmed rows remain.
// Uses TryLock so log page readers never block behind a slow ClickHouse INSERT.
func (w *logWriter) pendingWork() bool {
	if !w.flushMu.TryLock() {
		return true
	}
	defer w.flushMu.Unlock()
	return len(w.ch) > 0 || len(w.pending) > 0
}

func (w *logWriter) currentRetryAt() time.Time {
	if !w.flushMu.TryLock() {
		// A flush is already in flight; never start a second one from the auto path.
		return time.Now().Add(time.Millisecond)
	}
	defer w.flushMu.Unlock()
	return w.retryAt
}

// collect takes up to batchMax rows without blocking, so a partially filled
// batch never waits for the next tick.
func (w *logWriter) collect() []*Log {
	n := min(w.batchMax, len(w.ch))
	// 只有 writer 读取队列。先登记本批，关停不会在出队到 Append 之间漏计。
	w.unspooled.Add(int64(n))
	batch := make([]*Log, 0, n)
	for range n {
		batch = append(batch, <-w.ch)
	}
	return batch
}

func (w *logWriter) spoolBackpressured() bool {
	return w.spoolDirty && len(w.pending) > w.batchMax*10
}

// LogWriterBacklog 在收集队列到确认落盘之间始终报告 busy，避免截取到假空窗。
func LogWriterBacklog() (queued, pending int, busy, dirty, gap bool) {
	apiduoLogWriterMu.Lock()
	w := apiduoLogWriter
	apiduoLogWriterMu.Unlock()
	if logWriterShuttingDown.Load() {
		return 0, 0, true, false, false
	}
	busy = syncLogActive.Load() != 0
	if !taskLogProducers.TryLock() {
		return 0, 0, true, false, logReplayBlocked.Load() || fallbackCorruption.Load()
	}
	gap = hasTaskCheckpointsLocked()
	taskLogProducers.Unlock()
	if !fallbackMu.TryLock() {
		return 0, 0, true, false, gap || logReplayBlocked.Load() || fallbackCorruption.Load()
	}
	if f := fallbackWriter; f != nil {
		busy = busy || f.pending.Load()
	}
	// 先读取 pending，再核对隔离标记，不能在损坏记录确认的瞬间误判排空。
	gap = gap || logReplayBlocked.Load() || fallbackCorruption.Load()
	fallbackMu.Unlock()
	if logWriterShuttingDown.Load() {
		return 0, 0, true, false, false
	}
	if w == nil {
		return
	}
	if !w.flushMu.TryLock() {
		return len(w.ch), 0, true, false, gap
	}
	defer w.flushMu.Unlock()
	return len(w.ch), len(w.pending), busy || w.busy.Load() || w.pendingEnd.File != "", w.spoolDirty, gap || w.spoolGap
}

func WaitLogWriterDrained(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	force := true
	for {
		queued, pending, busy, dirty, gap := LogWriterBacklog()
		if gap {
			return fmt.Errorf("log spool gap requires replay")
		}
		if queued == 0 && pending == 0 && !busy && !dirty {
			return nil
		}
		if force || queued > 0 {
			apiduoLogWriterMu.Lock()
			if w := apiduoLogWriter; w != nil {
				select {
				case w.wake <- struct{}{}:
				default:
				}
			}
			apiduoLogWriterMu.Unlock()
			force = false
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("log writer not drained: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

func (w *logWriter) confirmPending() {
	if w.spoolGap {
		w.pendingEnd = logSpoolMarker{}
		return
	}
	if end := w.pendingEnd; end.File != "" {
		if err := w.spool.Confirm(end.File, end.Offset); err != nil {
			common.SysError(common.LogText("log spool confirm failed: %s", err.Error()))
			return
		}
		w.pendingEnd = logSpoolMarker{}
	}
}

func (w *logWriter) flush(final bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	if !final && len(w.ch) == 0 && time.Now().Before(w.retryAt) {
		return
	}
	var batch []*Log
	if !w.spoolBackpressured() {
		batch = w.collect()
	}
	rows := batch
	if len(w.pending) > 0 {
		rows = append(w.pending, batch...)
	}
	if len(rows) == 0 {
		w.confirmPending()
		return
	}

	// Write the batch to local disk before the insert. If the process dies
	// between here and the marker write, the next start replays it.
	// Normally only the new batch goes to disk: pending is already there from
	// the run that failed to insert it. After a failed append that is no longer
	// true — pending never reached the disk — so the whole set has to be
	// written or a restart would drop those rows for good.
	spoolRows := batch
	if w.spoolDirty {
		spoolRows = rows
	}
	if len(spoolRows) > 0 {
		w.unspooled.Store(int64(len(spoolRows)))
		payload, err := encodeLogBatch(spoolRows)
		if err != nil {
			common.SysError(common.LogText("log writer encode failed: %s", err.Error()))
			w.spoolDirty = true
		} else {
			spoolName, spoolOffset, spoolErr := w.spool.Append(payload)
			if spoolErr != nil {
				common.SysError(common.LogText("log spool append failed: %s", spoolErr.Error()))
			}
			w.spoolDirty = spoolErr != nil
			if spoolErr == nil {
				w.unspooled.Store(0)
				w.pendingEnd = logSpoolMarker{File: spoolName, Offset: spoolOffset}
			}
		}
	}

	select {
	case <-w.stop:
		select {
		case <-w.deliveryDone:
			w.pending = rows
			if !w.spoolDirty {
				w.spoolGap = true
				w.pending = nil
			}
			return
		default:
		}
	default:
	}

	// The insert runs on its own goroutine behind a hard deadline. Insert
	// accepts a context, but the native batch only honours it around
	// PrepareBatch, so a wedged connection used to block this loop forever. The
	// visible symptom was not a crash: the queue filled up, every later row fell
	// back to a synchronous insert, and the log page went quiet for the rows
	// that only the writer would have stored.
	w.inserterMu.Lock()
	inserter, gen := w.inserter, w.gen
	available := inserter != nil && w.busy.CompareAndSwap(false, true)
	w.inserterMu.Unlock()
	if !available {
		// The previous batch has still not come back. Hold these rows and retry
		// next round rather than starting a second insert.
		w.failed.Add(1)
		w.pending = rows
		w.stalled++
		if w.stalled >= logWriterStallRounds {
			common.SysError(common.LogText("log writer insert stalled for %d rounds; rebuilding the log database connection", w.stalled))
			w.resetInserter()
		}
		w.trimPending()
		return
	}
	w.stalled = 0

	ctx, cancel := context.WithTimeout(context.Background(), logWriterFlushTimeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		err := inserter.Insert(ctx, rows)
		w.inserterMu.Lock()
		if w.gen == gen {
			w.busy.Store(false)
		}
		w.inserterMu.Unlock()
		done <- err
	}()

	var insertErr error
	select {
	case insertErr = <-done:
	case <-w.stop:
		select {
		case insertErr = <-done:
		case <-w.deliveryDone:
			w.pending = rows
			w.spoolGap = true
			common.SysError(common.LogText("log writer shutdown delivery deadline: leaving unconfirmed rows for replay"))
			return
		case <-ctx.Done():
			insertErr = ctx.Err()
		}
	case <-ctx.Done():
		insertErr = ctx.Err()
	}
	if insertErr != nil {
		if ctx.Err() == nil {
			w.failed.Add(1)
			w.pending = rows
			w.trimPending()
			return
		}
		// Stop waiting. The batch is already in the spool, so a restart replays
		// it; what matters here is that the flush loop keeps draining the queue.
		w.failed.Add(1)
		w.pending = rows
		w.stalled++
		if w.stalled >= logWriterStallRounds {
			common.SysError(common.LogText("log writer insert timed out %d times; rebuilding the log database connection", w.stalled))
			w.resetInserter()
		}
		w.trimPending()
		return
	}

	w.pending = nil
	w.spoolDirty = false
	w.unspooled.Store(0)
	w.written.Add(int64(len(rows)))
	w.failures = 0
	w.retryAt = time.Time{}
	w.confirmPending()
}

// replay pushes rows left in the spool by a previous process into the log
// database and confirms them. It runs before the writer goroutine starts, so
// it never races with a flush.
func (w *logWriter) replay() (int64, error) {
	var (
		batch    []*Log
		replayed int64
	)

	push := func() error {
		if len(batch) == 0 {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), logWriterFlushTimeout)
		defer cancel()
		if err := w.currentInserter().Insert(ctx, batch); err != nil {
			return err
		}
		replayed += int64(len(batch))
		batch = batch[:0]
		return nil
	}

	checkLegacy := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	lastFile, lastOffset, err := w.spool.ForEachPending(func(line []byte) error {
		var log *Log
		if common.Unmarshal(line, &log) != nil || log == nil {
			return fmt.Errorf("corrupt log spool record, refusing automatic replay and retaining spool")
		}
		if !log.fitsClickHouse() {
			return quarantineOverflow(log, line)
		}
		if checkLegacy {
			if err := verifyClickHouseLogSessionFilters(); err != nil {
				return fmt.Errorf("cannot verify ClickHouse log visibility, refusing automatic replay and retaining spool: %w", err)
			}
			// 以 ASCII 分隔各列，避免相邻字段的残缺字节拼成合法 UTF-8。
			const invalid = " WHERE NOT isValidUTF8(concat(ifNull(username, ''), '|', ifNull(token_name, ''), " +
				"'|', ifNull(model_name, ''), '|', ifNull(`group`, ''), '|', ifNull(ip, ''), '|', ifNull(request_id, ''), " +
				"'|', ifNull(upstream_request_id, ''), '|', ifNull(other, ''), '|', ifNull(content, ''), '|', ifNull(coding_origin_request_id, '')))"
			var count uint64
			if err := LOG_DB.Raw("SELECT count() FROM " + logQueryTable() + invalid + clickHouseLogDecisionSettings).Row().Scan(&count); err != nil {
				return fmt.Errorf("cannot check ClickHouse UTF-8, refusing automatic replay and retaining spool: %w", err)
			}
			if count > 0 {
				return fmt.Errorf("%d ClickHouse log rows contain invalid UTF-8, refusing automatic replay and retaining spool", count)
			}
			checkLegacy = false
		}
		batch = append(batch, log)
		if len(batch) >= w.batchMax {
			return push()
		}
		return nil
	})
	if err != nil {
		return replayed, err
	}
	if err := push(); err != nil {
		return replayed, err
	}
	w.replayed.Add(replayed)
	if !w.spoolGap && lastFile != "" {
		if err := w.spool.Confirm(lastFile, lastOffset); err != nil {
			return replayed, err
		}
	}
	return replayed, nil
}

func encodeLogBatch(batch []*Log) ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(len(batch) * 512)
	for _, log := range batch {
		data, err := common.Marshal(log)
		if err != nil {
			return nil, err
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// 只有整批已落盘时才能截断内存重试队列。追加失败时先背压，保留唯一副本。
func (w *logWriter) trimPending() {
	w.failures = min(w.failures+1, 16)
	w.retryAt = time.Now().Add(min(30*time.Second, w.interval<<(w.failures-1)))
	if w.spoolDirty || len(w.pending) <= w.batchMax*10 {
		return
	}
	if !w.spoolGap {
		w.spoolGap = true
		common.SysError(common.LogText("log writer spool gap: trimmed %d buffered rows, suspending confirmations until restart and replay", len(w.pending)))
	}
	w.pending = nil
	w.pendingEnd = logSpoolMarker{}
	w.failures = 0
	w.retryAt = time.Time{}
}

func (w *logWriter) currentInserter() logInserter {
	w.inserterMu.Lock()
	defer w.inserterMu.Unlock()
	return w.inserter
}

// resetInserter abandons the current connection and opens a new one.
//
// Closing a wedged connection can itself take time, so the work runs off the
// flush goroutine: the whole point of the reset is that the flush loop keeps
// moving. gen is bumped first so the insert still parked on the old connection
// cannot clear the token the next round takes.
func (w *logWriter) resetInserter() {
	w.stalled = 0
	w.inserterMu.Lock()
	if w.closing || w.reconnecting {
		w.inserterMu.Unlock()
		return
	}
	// 旧连接只交给这次重连关闭，关停和后续批次都不能再取得它。
	w.reconnecting = true
	w.gen++
	old := w.inserter
	w.inserter = nil
	w.busy.Store(false)
	w.inserterMu.Unlock()

	go func() {
		if old != nil {
			_ = old.Close()
		}
		w.inserterMu.Lock()
		if w.closing || w.dial == nil {
			w.reconnecting = false
			w.inserterMu.Unlock()
			return
		}
		w.inserterMu.Unlock()
		next, err := w.dial()
		w.inserterMu.Lock()
		w.reconnecting = false
		if err != nil {
			w.inserterMu.Unlock()
			common.SysError(common.LogText("log writer reconnect failed: %s", err.Error()))
			return
		}
		if w.closing {
			w.inserterMu.Unlock()
			_ = next.Close()
			return
		}
		w.inserter = next
		w.inserterMu.Unlock()
		common.SysLog(common.LogText("log writer reconnected to the log database"))
	}()
}

// heartbeat prints the writer counters on a fixed cadence even when nothing is
// flowing, so "idle" and "broken" stop looking the same in the container log.
func (w *logWriter) heartbeat() {
	stats := w.stats()
	blocked := true
	if taskLogProducers.TryLock() {
		blocked = w.spoolGap || logReplayBlocked.Load() || fallbackCorruption.Load() || len(taskLogProducers.unresolved) > 0
		taskLogProducers.Unlock()
	}
	common.SysLog(common.LogText(
		"log writer alive: queued=%d pending=%d written=%d replayed=%d failed=%d fallback=%d blocked=%t",
		len(w.ch), len(w.pending), stats.Written, stats.Replayed, stats.Failed, stats.Dropped, blocked))
}

// clickHouseLogInserter writes a batch with the native ClickHouse protocol.
// async_insert is turned off for these writes: the application already sends
// whole batches, and letting the server buffer them again would add a second
// wait whose length is set by the DSN.
type clickHouseLogInserter struct {
	conn     clickhouse.Conn
	database string
}

func verifyLogTarget(writer, reader string) error {
	if writer != "" && reader != "" && writer != reader {
		return fmt.Errorf("log database split: writer inserts into %q but queries read %q, refusing native log writes", writer, reader)
	}
	return nil
}

var errLogTargetProbe = errors.New("cannot verify log database target")

func probeLogTarget(ctx context.Context, probe func(context.Context) (string, string, error)) error {
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("%w: %w", errLogTargetProbe, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var writer, reader string
		writer, reader, err = probe(attemptCtx)
		cancel()
		if err == nil && writer != "" && reader != "" {
			if err := verifyLogTarget(writer, reader); err != nil {
				return err
			}
			common.SysLog(common.LogText("log database verified: writer and queries both use %q", reader))
			return nil
		}
		if err == nil {
			err = errors.New("empty log database name")
		}
	}
	return fmt.Errorf("%w: %w", errLogTargetProbe, err)
}

func verifiedLogInserter(dsn string) (*clickHouseLogInserter, error) {
	i, err := newClickHouseLogInserter(dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = probeLogTarget(ctx, func(ctx context.Context) (string, string, error) {
		var writer, reader string
		if err := i.conn.QueryRow(ctx, "SELECT currentDatabase()").Scan(&writer); err != nil {
			return "", "", err
		}
		err := LOG_DB.WithContext(strictLogContext(ctx, nil)).Raw("SELECT currentDatabase()").Row().Scan(&reader)
		return writer, reader, err
	})
	if err != nil {
		_ = i.Close()
		return nil, err
	}
	return i, nil
}

func (l *Log) fitsClickHouse() bool {
	for _, v := range [...]int{l.UserId, l.Type, l.Quota, l.PromptTokens, l.CompletionTokens, l.UseTime, l.UseTimeMs, l.ChannelId, l.TokenId, l.CodingEventKind} {
		if v < math.MinInt32 || v > math.MaxInt32 {
			return false
		}
	}
	return true
}

func newClickHouseLogInserter(dsn string) (*clickHouseLogInserter, error) {
	opts, err := clickhouse.ParseDSN(normalizeClickHouseDSN(dsn))
	if err != nil {
		return nil, err
	}
	opts.MaxOpenConns = 2
	opts.MaxIdleConns = 2
	opts.ConnMaxLifetime = 30 * time.Minute
	// ReadTimeout defaults to five minutes. A batch that cannot be acknowledged
	// inside the flush budget is better abandoned - the spool still holds it -
	// than held open, because the writer cannot tell "slow" from "wedged".
	opts.ReadTimeout = logWriterFlushTimeout
	opts.DialTimeout = 10 * time.Second
	if opts.Settings == nil {
		opts.Settings = clickhouse.Settings{}
	}
	opts.Settings["async_insert"] = 0

	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, err
	}
	common.SysLog(common.LogText("log writer target: %s database=%s table=logs", opts.Addr, opts.Auth.Database))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Ping(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &clickHouseLogInserter{conn: conn, database: opts.Auth.Database}, nil
}

func (i *clickHouseLogInserter) Insert(ctx context.Context, rows []*Log) error {
	if len(rows) == 0 {
		return nil
	}
	batch, err := i.conn.PrepareBatch(ctx, clickHouseLogInsertStatement)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !row.fitsClickHouse() {
			_ = batch.Abort()
			return fmt.Errorf("log exceeds Int32 range (request_id=%q)", row.RequestId)
		}
		if err := batch.Append(
			int64(row.Id),
			int32(row.UserId),
			row.CreatedAt,
			int32(row.Type),
			// APIDUO:log-final:BEGIN
			RedactLogSecrets(row.Content),
			// APIDUO:log-final:END
			row.Username,
			row.TokenName,
			row.ModelName,
			int32(row.Quota),
			int32(row.PromptTokens),
			int32(row.CompletionTokens),
			int32(row.UseTime),
			int32(row.UseTimeMs),
			boolToUInt8(row.IsStream),
			int32(row.ChannelId),
			int32(row.TokenId),
			row.Group,
			row.Ip,
			row.RequestId,
			row.UpstreamRequestId,
			RedactLogOtherSecrets(row.Other),
			// APIDUO:coding-log-attribution:BEGIN
			int64(row.CodingSubscriptionId),
			int64(row.CodingSeatId),
			int64(row.CodingTokenId),
			row.CodingOriginRequestId,
			int32(row.CodingEventKind),
			// APIDUO:coding-log-attribution:END
		); err != nil {
			_ = batch.Abort()
			return err
		}
	}
	return batch.Send()
}

func (i *clickHouseLogInserter) Close() error {
	return i.conn.Close()
}

func boolToUInt8(value bool) uint8 {
	if value {
		return 1
	}
	return 0
}

func RecordSettlementGap(userID, tokenID int, requestID string, delta int, phase string) {
	kind := LogTypeConsume
	if delta > 0 {
		kind = LogTypeRefund
	} else {
		delta = -delta
	}
	recordLogGap(&Log{UserId: userID, RequestId: requestID, Quota: delta, CreatedAt: common.GetTimestamp(), Type: kind}, fmt.Sprintf("settlement requires reconciliation phase=%s token_id=%d", phase, tokenID))
}
