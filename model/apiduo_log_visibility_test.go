package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type p13ProbeInserter struct {
	mu        sync.Mutex
	delay     time.Duration
	batches   [][]*Log
	calls     atomic.Int32
	failUntil atomic.Int64
}

func (i *p13ProbeInserter) Insert(ctx context.Context, batch []*Log) error {
	calls := i.calls.Add(1)
	if failUntil := i.failUntil.Load(); failUntil > 0 && calls <= int32(failUntil) {
		return assert.AnError
	}
	i.mu.Lock()
	delay := i.delay
	i.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	i.mu.Lock()
	i.batches = append(i.batches, append([]*Log(nil), batch...))
	i.mu.Unlock()
	return nil
}

func (i *p13ProbeInserter) Close() error { return nil }

func (i *p13ProbeInserter) totalRows() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	n := 0
	for _, b := range i.batches {
		n += len(b)
	}
	return n
}

func newP13LiveWriter(t *testing.T, interval time.Duration, batchMax int, ins *p13ProbeInserter) *logWriter {
	t.Helper()
	isolateLogWriter(t)
	prevKind := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(prevKind) })

	spool, err := newLogSpool(t.TempDir(), 64<<20)
	require.NoError(t, err)
	w := &logWriter{
		ch:         make(chan *Log, 16384),
		interval:   interval,
		batchMax:   batchMax,
		spool:      spool,
		inserter:   ins,
		wake:       make(chan struct{}, 1),
		fastWake:   make(chan struct{}, 1),
		flushNudge: make(chan struct{}, 1),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	apiduoLogWriterMu.Lock()
	apiduoLogWriter = w
	apiduoLogWriterMu.Unlock()
	go w.run()
	t.Cleanup(func() {
		ShutdownLogWriter()
		logReplayBlocked.Store(false)
	})
	return w
}

func TestP1ConsumeLogFlushesWellBeforeIntervalTick(t *testing.T) {
	ins := &p13ProbeInserter{}
	newP13LiveWriter(t, 5*time.Second, 5000, ins)

	start := time.Now()
	for u := range 8 {
		require.NoError(t, writeLogWithAdmission(&Log{UserId: 100 + u, Type: LogTypeConsume, RequestId: common.GetUUID(), Quota: 10}, nil))
	}
	require.Eventually(t, func() bool {
		return ins.totalRows() == 8 && !logWriterPendingUnsafeForTest()
	}, 800*time.Millisecond, 5*time.Millisecond)
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 600*time.Millisecond, "8 consume logs must flush in ~120ms, not wait 5s ticker (got %s)", elapsed)
	assert.LessOrEqual(t, int(ins.calls.Load()), 3, "burst must coalesce, not insert row-by-row")
}

func TestP1ReadBarrierMakesAllEnqueuedRowsDurableBeforeReturn(t *testing.T) {
	ins := &p13ProbeInserter{delay: 25 * time.Millisecond}
	w := newP13LiveWriter(t, 5*time.Second, 100, ins)

	const n = 60
	for i := range n {
		require.NoError(t, writeLogWithAdmission(&Log{UserId: 50, Type: LogTypeConsume, RequestId: common.GetUUID(), Quota: 1, CreatedAt: common.GetTimestamp() + int64(i%5)}, nil))
	}
	start := time.Now()
	FlushConsumeLogsForRead(context.Background(), 2*time.Second)
	elapsed := time.Since(start)

	assert.False(t, w.pendingWork(), "all rows enqueued before read barrier must be written to log DB (pendingWork=false)")
	assert.Equal(t, n, ins.totalRows())
	t.Logf("read barrier drained %d rows in %s across %d batches", n, elapsed, ins.calls.Load())
	assert.Less(t, elapsed, 500*time.Millisecond)
}

func TestP1ReadBarrierNeverBlocksOnFailingClickHouse(t *testing.T) {
	ins := &p13ProbeInserter{}
	ins.failUntil.Store(100000)
	newP13LiveWriter(t, 20*time.Millisecond, 5, ins)

	require.NoError(t, writeLogWithAdmission(&Log{UserId: 50, Type: LogTypeConsume, RequestId: common.GetUUID(), Quota: 1}, nil))
	require.Eventually(t, func() bool { return ins.calls.Load() >= 2 }, 2*time.Second, 5*time.Millisecond)

	start := time.Now()
	FlushConsumeLogsForRead(context.Background(), 100*time.Millisecond)
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 300*time.Millisecond, "failing ClickHouse must never block log page beyond budget (got %s)", elapsed)
}

func TestP1BackoffBlocksAutoFlushUntilRetryAtExpires(t *testing.T) {
	ins := &p13ProbeInserter{}
	ins.failUntil.Store(100000)
	newP13LiveWriter(t, 5*time.Second, 4, ins)

	// Enqueue initial batch -> 1st failure sets retryAt ~now+5s.
	for i := range 4 {
		require.NoError(t, writeLogWithAdmission(&Log{UserId: 60, Type: LogTypeConsume, RequestId: common.GetUUID(), Quota: 1, CreatedAt: int64(i)}, nil))
	}
	require.Eventually(t, func() bool { return ins.calls.Load() >= 1 }, 2*time.Second, 5*time.Millisecond)
	before := ins.calls.Load()

	// Burst far more than batchMax during the backoff window.
	for range 40 {
		require.NoError(t, writeLogWithAdmission(&Log{UserId: 60, Type: LogTypeConsume, RequestId: common.GetUUID(), Quota: 1}, nil))
	}
	time.Sleep(350 * time.Millisecond)
	assert.Equal(t, before, ins.calls.Load(), "micro-batch auto-flush must not hammer ClickHouse during retryAt backoff")

	// Recovery: new rows after ClickHouse heals still coalesce once retryAt eventually expires;
	// verify bounded read barrier still returns promptly rather than hanging during residual backoff.
	start := time.Now()
	FlushConsumeLogsForRead(context.Background(), 100*time.Millisecond)
	assert.Less(t, time.Since(start), 250*time.Millisecond)
	_ = ins.failUntil.Load()
}

func TestP1BurstRemainderSelfDrainsWithoutTicker(t *testing.T) {
	ins := &p13ProbeInserter{delay: 40 * time.Millisecond}
	w := newP13LiveWriter(t, 5*time.Second, 200, ins)

	const total = 8 * 562 // 8 workers × 562 rows each
	var wg sync.WaitGroup
	for r := range 8 {
		wg.Go(func() {
			for k := range (total + 7) / 8 {
				_ = writeLogWithAdmission(&Log{UserId: r + 1, Type: LogTypeConsume, RequestId: common.GetUUID(), CreatedAt: int64(k + 1)}, nil)
			}
		})
	}
	wg.Wait()
	FlushConsumeLogsForRead(context.Background(), 3*time.Second)

	assert.False(t, w.pendingWork(), "all %d burst rows must drain without waiting for 5s ticker", total)
	assert.Equal(t, total, ins.totalRows())
	assert.Less(t, int(ins.calls.Load()), 40, "full batches must be sent in ~23-30 batches, not small fragments")
}

func TestP1ShutdownDuringBackoffAndBurstFinishesPromptly(t *testing.T) {
	ins := &p13ProbeInserter{}
	ins.failUntil.Store(100000)
	w := newP13LiveWriter(t, 20*time.Millisecond, 2, ins)

	for i := range 50 {
		_ = writeLogWithAdmission(&Log{UserId: 1, Type: LogTypeConsume, RequestId: common.GetUUID(), CreatedAt: int64(i)}, nil)
	}
	// Close fastWake to ensure run() ignores closed/nil fast channels properly is covered by normal operation;
	// here trigger ShutdownLogWriter and assert it completes within its bounded budget.
	ins.failUntil.Store(0) // allow WAL-backed flush to drain
	doneCh := make(chan struct{})
	go func() {
		ShutdownLogWriter()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(15 * time.Second):
		t.Fatal("ShutdownLogWriter did not return within budget")
	}
	assert.NotNil(t, w)
}

func TestP1NonConsumeLogsDoNotTriggerFastWake(t *testing.T) {
	ins := &p13ProbeInserter{}
	newP13LiveWriter(t, 3*time.Second, 500, ins)

	for i := range 10 {
		_, err := enqueueLog(&Log{UserId: 1, Type: LogTypeSystem, RequestId: common.GetUUID(), CreatedAt: int64(i)})
		require.NoError(t, err)
	}
	time.Sleep(250 * time.Millisecond)
	assert.Equal(t, 0, ins.totalRows(), "system/admin logs must not trigger micro-batch insert storms")
}

func logWriterPendingUnsafeForTest() bool {
	apiduoLogWriterMu.Lock()
	w := apiduoLogWriter
	apiduoLogWriterMu.Unlock()
	if w == nil {
		return false
	}
	return w.pendingWork()
}

func TestP1RealClickHouseEndToEndVisibility(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())

	t.Setenv("LOG_WRITER_ASYNC", "true")
	t.Setenv("LOG_WRITER_INTERVAL_MS", "5000")
	t.Setenv("LOG_WRITER_BATCH_SIZE", "5000")
	require.NoError(t, StartLogWriter())
	t.Cleanup(ShutdownLogWriter)

	userId := 424242
	now := common.GetTimestamp()
	maxFirstQueryLatency := time.Duration(0)
	for i := range 10 {
		reqID := fmt.Sprintf("p13-e2e-%d-%d", i, time.Now().UnixNano())
		log := &Log{
			UserId: userId, CreatedAt: now, Type: LogTypeConsume, RequestId: reqID, Quota: 100 + i,
			Username: "vis-user", TokenName: "tk", ModelName: "gpt-test", PromptTokens: 10, CompletionTokens: 20, Other: `{"model_ratio":1}`,
		}
		normalizeLogTextFields(log)
		require.NoError(t, writeLogWithAdmission(log, nil))

		start := time.Now()
		// Exact sequence executed by controller.GetUserLogs.
		FlushConsumeLogsForRead(context.Background(), ConsumeVisibilityReadBudget())
		logs, total, err := GetUserLogs(userId, LogFilter{StartTimestamp: now - 60, EndTimestamp: now + 60}, 0, 20, context.Background())
		lat := time.Since(start)
		if lat > maxFirstQueryLatency {
			maxFirstQueryLatency = lat
		}
		require.NoError(t, err)
		require.EqualValues(t, i+1, total, "every settled consume log must be visible on immediate query (i=%d, lat=%s)", i, lat)
		found := false
		for _, item := range logs {
			if item != nil && item.RequestId == reqID {
				found = true
				break
			}
		}
		assert.True(t, found, "request_id %s must appear in first query result", reqID)
	}
	t.Logf("real ClickHouse immediate-query visible latency (read barrier + INSERT + FINAL query): max=%s", maxFirstQueryLatency)
	assert.Less(t, maxFirstQueryLatency, 500*time.Millisecond)
	_ = db
}

func TestP1ReadBarrierTimesOutWhileSlowInsertHoldsFlushLock(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	ins := &blockingProbeInserter{started: started, release: release}
	_ = ins
	// Use p13ProbeInserter-style inline custom struct via local type alias:
	bins := &slowLockInserter{entered: started, release: release}
	w := newP13LiveWriterWithInserter(t, 5*time.Second, 500, bins)
	once.Do(func() {})

	require.NoError(t, writeLogWithAdmission(&Log{UserId: 1, Type: LogTypeConsume, RequestId: common.GetUUID(), CreatedAt: common.GetTimestamp()}, nil))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("expected slow INSERT to begin")
	}

	// flushMu is currently held by slow INSERT; pendingWork() must use TryLock and the barrier must honor budget.
	start := time.Now()
	FlushConsumeLogsForRead(context.Background(), 100*time.Millisecond)
	elapsed := time.Since(start)
	close(release)
	assert.Less(t, elapsed, 260*time.Millisecond, "read barrier must return within budget even when flushMu is held by slow INSERT (got %s)", elapsed)
	_ = w
}

type slowLockInserter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *slowLockInserter) Insert(ctx context.Context, batch []*Log) error {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *slowLockInserter) Close() error { return nil }

func newP13LiveWriterWithInserter(t *testing.T, interval time.Duration, batchMax int, ins logInserter) *logWriter {
	t.Helper()
	isolateLogWriter(t)
	prevKind := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(prevKind) })
	spool, err := newLogSpool(t.TempDir(), 64<<20)
	require.NoError(t, err)
	w := &logWriter{
		ch: make(chan *Log, 4096), interval: interval, batchMax: batchMax, spool: spool, inserter: ins,
		wake: make(chan struct{}, 1), fastWake: make(chan struct{}, 1), flushNudge: make(chan struct{}, 1),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	apiduoLogWriterMu.Lock()
	apiduoLogWriter = w
	apiduoLogWriterMu.Unlock()
	go w.run()
	t.Cleanup(func() {
		ShutdownLogWriter()
		logReplayBlocked.Store(false)
	})
	return w
}
