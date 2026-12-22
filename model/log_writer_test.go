package model

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// gormLogInserter stores batches through GORM so the writer can be tested
// without a ClickHouse instance. Production uses clickHouseLogInserter.
type gormLogInserter struct {
	db *gorm.DB
}

func (i gormLogInserter) Insert(_ context.Context, rows []*Log) error {
	if len(rows) == 0 {
		return nil
	}
	return i.db.CreateInBatches(rows, len(rows)).Error
}

func (i gormLogInserter) Close() error { return nil }

func isolateLogWriter(t *testing.T) {
	t.Helper()
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	before := logReplayBlocked.Load()
	fallbackMu.Lock()
	previousStopped := fallbackStopped
	fallbackStopped = false
	fallbackMu.Unlock()
	t.Cleanup(func() {
		ShutdownLogWriter()
		assert.Nil(t, apiduoLogWriter)
		assert.Nil(t, fallbackWriter)
		assert.False(t, fallbackCorruption.Load())
		logReplayBlocked.Store(before)
		fallbackMu.Lock()
		fallbackStopped = previousStopped
		fallbackMu.Unlock()
	})
}

func setupLogWriterTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Log{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	previous := LOG_DB
	LOG_DB = db
	t.Cleanup(func() {
		LOG_DB = previous
		assert.NoError(t, sqlDB.Close())
	})
}

func countStoredLogs(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Count(&count).Error)
	return count
}

func newTestLogWriter(t *testing.T, dir string, batchMax int) *logWriter {
	t.Helper()
	spool, err := newLogSpool(dir, 1<<20)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, spool.Close()) })
	return &logWriter{
		ch:       make(chan *Log, 256),
		interval: time.Hour,
		batchMax: batchMax,
		spool:    spool,
		inserter: gormLogInserter{db: LOG_DB},
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

func TestLogSpoolReplaysUnconfirmedRecordsOnly(t *testing.T) {
	spool, err := newLogSpool(t.TempDir(), 1<<20)
	require.NoError(t, err)

	name, offset, err := spool.Append([]byte("first\nsecond\n"))
	require.NoError(t, err)
	require.NotEmpty(t, name)
	require.Equal(t, int64(len("first\nsecond\n")), offset)

	var lines []string
	lastFile, lastOffset, err := spool.ForEachPending(func(line []byte) error {
		lines = append(lines, string(line))
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second"}, lines)
	require.Equal(t, name, lastFile)
	require.Equal(t, offset, lastOffset)

	require.NoError(t, spool.Confirm(lastFile, lastOffset))

	lines = nil
	_, _, err = spool.ForEachPending(func(line []byte) error {
		lines = append(lines, string(line))
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, lines, "confirmed records must not be replayed")
}

func TestLogSpoolDropsConfirmedFilesAfterRotation(t *testing.T) {
	dir := t.TempDir()
	spool, err := newLogSpool(dir, 8)
	require.NoError(t, err)

	firstName, _, err := spool.Append([]byte("aaaa\n"))
	require.NoError(t, err)
	secondName, secondOffset, err := spool.Append([]byte("bbbb\n"))
	require.NoError(t, err)
	_, _, err = spool.Append([]byte("cccc\n"))
	require.NoError(t, err)

	require.NotEqual(t, firstName, secondName)
	require.Greater(t, secondName, firstName, "file names must sort in creation order")

	require.NoError(t, spool.Confirm(secondName, secondOffset))

	files, err := spool.listFilesLocked()
	require.NoError(t, err)
	assert.NotContains(t, files, firstName, "fully confirmed files must be removed")
	assert.Contains(t, files, secondName)
}

func TestLogWriterFlushStoresQueuedRows(t *testing.T) {
	setupLogWriterTestDB(t)
	writer := newTestLogWriter(t, t.TempDir(), 50)

	for i := range 25 {
		writer.ch <- &Log{UserId: i + 1, CreatedAt: int64(i), Type: LogTypeConsume}
	}
	writer.flush(false)

	assert.EqualValues(t, 25, countStoredLogs(t))
	assert.EqualValues(t, 25, writer.stats().Written)
	assert.Empty(t, writer.pending)
}

func TestLogWriterFlushKeepsFailedBatchForRetry(t *testing.T) {
	setupLogWriterTestDB(t)
	writer := newTestLogWriter(t, t.TempDir(), 50)
	require.NoError(t, LOG_DB.Migrator().DropTable(&Log{}))

	writer.ch <- &Log{UserId: 1, CreatedAt: 1, Type: LogTypeConsume}
	writer.flush(false)

	assert.EqualValues(t, 1, writer.stats().Failed)
	require.Len(t, writer.pending, 1, "a failed batch must stay for the next flush")
	assert.NotEmpty(t, writer.pending)
}

func TestLogWriterDrainsQueueOnShutdown(t *testing.T) {
	setupLogWriterTestDB(t)
	writer := newTestLogWriter(t, t.TempDir(), 7)

	go writer.run()
	for i := range 30 {
		writer.ch <- &Log{UserId: i + 1, CreatedAt: int64(i), Type: LogTypeConsume}
	}
	close(writer.stop)
	<-writer.done

	assert.EqualValues(t, 30, countStoredLogs(t), "shutdown must not drop queued rows")
}

func TestLogWriterReplaysSpoolLeftByPreviousProcess(t *testing.T) {
	setupLogWriterTestDB(t)
	dir := t.TempDir()

	previous, err := newLogSpool(dir, 1<<20)
	require.NoError(t, err)
	payload, err := encodeLogBatch([]*Log{
		{UserId: 7, CreatedAt: 100, Type: LogTypeConsume, RequestId: "r-1"},
		{UserId: 8, CreatedAt: 200, Type: LogTypeConsume, RequestId: "r-2"},
	})
	require.NoError(t, err)
	_, _, err = previous.Append(payload)
	require.NoError(t, err)
	require.NoError(t, previous.Close())

	writer := newTestLogWriter(t, dir, 10)
	replayed, err := writer.replay()
	require.NoError(t, err)
	assert.EqualValues(t, 2, replayed)
	assert.EqualValues(t, 2, countStoredLogs(t))

	// A second replay must not duplicate: the position was confirmed.
	replayed, err = writer.replay()
	require.NoError(t, err)
	assert.Zero(t, replayed)
	assert.EqualValues(t, 2, countStoredLogs(t))
}

func TestEnqueueLogFallsBackWhenWriterInactive(t *testing.T) {
	setupLogWriterTestDB(t)
	previous := apiduoLogWriter
	apiduoLogWriter = nil
	t.Cleanup(func() { apiduoLogWriter = previous })

	handled, err := enqueueLog(&Log{UserId: 1, CreatedAt: 1, Type: LogTypeConsume})
	assert.False(t, handled, "caller must insert synchronously when the writer is off")
	assert.NoError(t, err)
}

func TestEncodeLogBatchRoundTrip(t *testing.T) {
	payload, err := encodeLogBatch([]*Log{
		{UserId: 3, CreatedAt: 9, Type: LogTypeConsume, Other: `{"cache_tokens":12}`},
	})
	require.NoError(t, err)
	require.Equal(t, byte('\n'), payload[len(payload)-1])

	var decoded Log
	require.NoError(t, common.Unmarshal(payload[:len(payload)-1], &decoded))
	assert.Equal(t, 3, decoded.UserId)
	assert.Equal(t, `{"cache_tokens":12}`, decoded.Other)
}

func TestLogWriterRetriesPendingWithoutNewLogs(t *testing.T) {
	for _, mode := range []string{"idle", "rotate", "dirty", "shutdown", "confirm", "prefix"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "spool")
			w := newTestLogWriter(t, dir, 2)
			w.spool.maxSize = 1
			ins := &adversarialInserter{insertErr: errors.New("offline")}
			w.inserter = ins
			w.ch <- &Log{RequestId: "first"}
			w.flush(false)
			require.Len(t, w.pending, 1)
			require.Empty(t, w.spool.marker)
			first := w.pendingEnd
			require.NotEmpty(t, first.File)
			reopened, err := newLogSpool(dir, 1)
			require.NoError(t, err)
			var count int
			_, _, err = reopened.ForEachPending(func([]byte) error { count++; return nil })
			require.NoError(t, err)
			require.Equal(t, 1, count)
			ins.insertErr = nil
			w.flush(false)
			require.Equal(t, 1, ins.calls)
			want := 1
			switch mode {
			case "rotate":
				w.ch <- &Log{RequestId: "second"}
				want = 2
			case "dirty", "prefix":
				require.NoError(t, os.Rename(dir, dir+".old"))
				w.ch <- &Log{RequestId: "second"}
				want = 2
				if mode == "dirty" {
					ins.insertErr = errors.New("offline")
				}
				w.flush(false)
				if mode == "dirty" {
					require.True(t, w.spoolDirty)
					require.Len(t, w.pending, 2)
				}
				require.NoError(t, os.Rename(dir+".old", dir))
				ins.insertErr = nil
			case "confirm":
				require.NoError(t, os.Mkdir(filepath.Join(dir, logSpoolMarkerName+".tmp"), 0700))
			}
			if mode != "shutdown" {
				w.retryAt = time.Time{}
			}
			w.flush(mode == "shutdown")
			if mode == "confirm" {
				require.Empty(t, w.spool.marker)
				require.NoError(t, os.Rename(filepath.Join(dir, logSpoolMarkerName+".tmp"), filepath.Join(dir, "offline")))
				w.flush(false)
			}
			require.Empty(t, w.pending)
			require.False(t, w.spoolDirty)
			require.Empty(t, w.pendingEnd)
			require.Len(t, ins.rows, 1)
			require.Len(t, ins.rows[0], want)
			assert.Equal(t, "first", ins.rows[0][0].RequestId)
			if want == 2 {
				assert.Equal(t, "second", ins.rows[0][1].RequestId)
			}
			restarted, err := newLogSpool(dir, 1)
			require.NoError(t, err)
			if mode == "rotate" || mode == "dirty" {
				require.NotEqual(t, first.File, restarted.marker.File)
				_, statErr := os.Stat(filepath.Join(dir, first.File))
				require.ErrorIs(t, statErr, os.ErrNotExist)
			} else {
				assert.Equal(t, first, restarted.marker)
			}
			_, _, err = restarted.ForEachPending(func([]byte) error { return errors.New("unexpected replay") })
			require.NoError(t, err)
		})
	}
}

func TestLogWriterDrainBarrier(t *testing.T) {
	require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
	setupLogWriterTestDB(t)
	w := newTestLogWriter(t, t.TempDir(), 1)
	withAdversarialWriter(t, w, func() {
		w.ch <- &Log{RequestId: "queued"}
		require.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
		w.pending = []*Log{{RequestId: "pending"}}
		w.spoolGap = true
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
		w.spoolGap = false
		w.spoolDirty = true
		require.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
		go w.run()
		defer ShutdownLogWriter()
		require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
		assert.EqualValues(t, 2, countStoredLogs(t))
	})
}

func TestLogWriterLateSuccessDoesNotAcknowledgeTimeout(t *testing.T) {
	previous := logWriterFlushTimeout
	logWriterFlushTimeout = 50 * time.Millisecond
	t.Cleanup(func() { logWriterFlushTimeout = previous })
	late := newBlockedInserter()
	w := newStallTestWriter(t, late)
	w.ch <- &Log{RequestId: "late"}
	w.flush(false)
	close(late.release)
	require.Eventually(t, func() bool { return !w.busy.Load() }, time.Second, time.Millisecond)
	require.Len(t, w.pending, 1)
	require.Empty(t, w.spool.marker)
	end := w.pendingEnd
	require.NotEmpty(t, end.File)
	w.retryAt = time.Time{}
	w.flush(false)
	require.Empty(t, w.pending)
	assert.Equal(t, end, w.spool.marker)
	assert.EqualValues(t, 1, w.stats().Written)
}

func TestLogWriterShutdownIsNotDrained(t *testing.T) {
	isolateLogWriter(t)
	t.Setenv("LOG_SQL_DSN", "")
	slow := newBlockedInserter()
	w := newStallTestWriter(t, slow)
	withAdversarialWriter(t, w, func() {
		w.ch <- &Log{RequestId: "closing"}
		go w.run()
		done := make(chan struct{})
		go func() { ShutdownLogWriter(); close(done) }()
		select {
		case <-slow.entered:
		case <-time.After(3 * time.Second):
			close(slow.release)
			t.Fatal("shutdown did not flush")
		}
		_, _, busy, _, _ := LogWriterBacklog()
		assert.True(t, busy)
		assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
		close(slow.release)
		<-done
		require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
		assert.Nil(t, apiduoLogWriter)
	})
}

func TestLogWriterShutdownKeepsGap(t *testing.T) {
	isolateLogWriter(t)
	w := newTestLogWriter(t, t.TempDir(), 2)
	w.inserter = &adversarialInserter{insertErr: errors.New("offline")}
	withAdversarialWriter(t, w, func() {
		w.ch <- &Log{RequestId: "pending"}
		go w.run()
		ShutdownLogWriter()
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
		ShutdownLogWriter()
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	})
}

func TestLogWriterShutdownSpoolsBlockedBatches(t *testing.T) {
	isolateLogWriter(t)
	t.Setenv("LOG_WRITER_SHUTDOWN_BUDGET_MS", "500")
	slow := newBlockedInserter()
	defer close(slow.release)
	w := newStallTestWriter(t, slow)
	w.batchMax = 1
	withAdversarialWriter(t, w, func() {
		for range 4 {
			w.ch <- &Log{RequestId: common.NewRequestId()}
		}
		go w.run()
		ShutdownLogWriter()
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
		require.Len(t, slow.entered, 1)
		require.Empty(t, w.ch)
		count := 0
		_, _, err := w.spool.ForEachPending(func([]byte) error { count++; return nil })
		require.NoError(t, err)
		require.Equal(t, 4, count)
	})
}

func TestLogWriterInt32Boundary(t *testing.T) {
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	isolateLogWriter(t)
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	defer common.SetLogDatabaseType(previous)
	w := newTestLogWriter(t, t.TempDir(), 4)
	ins := &adversarialInserter{}
	w.inserter = ins
	withAdversarialWriter(t, w, func() {
		for _, v := range []int{math.MaxInt32, math.MaxInt32 + 1, math.MinInt32} {
			require.NoError(t, EnqueueLog(&Log{Type: LogTypeSystem, PromptTokens: v}))
		}
		w.flush(true)
		require.Len(t, ins.rows, 1)
		require.Len(t, ins.rows[0], 2)
		require.Equal(t, math.MaxInt32, ins.rows[0][0].PromptTokens)
		require.Equal(t, math.MinInt32, ins.rows[0][1].PromptTokens)
		files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_SYNC_FALLBACK_SPOOL_DIR"), "fallback-corrupt-*.bin"))
		require.NoError(t, err)
		require.Len(t, files, 1)
		data, err := os.ReadFile(files[0])
		require.NoError(t, err)
		require.Contains(t, string(data), "2147483648")
		require.True(t, fallbackCorruption.Load())
	})
}

func TestLogWriterShutdownDurableHandoff(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		t.Run(map[bool]string{true: "append-timeout", false: "complete"}[blocked], func(t *testing.T) {
			isolateLogWriter(t)
			logReplayBlocked.Store(false)
			dir := os.Getenv("LOG_WRITER_SPOOL_DIR")
			w := newTestLogWriter(t, dir, 2)
			w.inserter = &adversarialInserter{}
			withAdversarialWriter(t, w, func() {
				w.ch <- &Log{Type: LogTypeConsume, Quota: 42, RequestId: "in-flight"}
				go w.run()
				if blocked {
					t.Setenv("LOG_WRITER_SHUTDOWN_BUDGET_MS", "100")
					// 让 writer 先取走唯一事件，再把它卡在 Append 的本地锁。
					w.spool.mu.Lock()
					w.wake <- struct{}{}
					ok := assert.Eventually(t, func() bool { return len(w.ch) == 0 && w.unspooled.Load() == 1 }, time.Second, time.Millisecond)
					if !ok {
						w.spool.mu.Unlock()
						ShutdownLogWriter()
						return
					}
					ShutdownLogWriter()
					files := pendingGapFiles(t)
					assert.Len(t, files, 1)
					assert.True(t, logReplayBlocked.Load())
					w.spool.mu.Unlock()
					writerLifecycle.Lock()
					writerLifecycle.Unlock()
					require.Len(t, files, 1)
					raw, err := os.ReadFile(files[0])
					require.NoError(t, err)
					require.Contains(t, string(raw), "log writer shutdown in progress")
					require.Contains(t, string(raw), "pid=")
				} else {
					ShutdownLogWriter()
					require.Empty(t, pendingGapFiles(t))
					resolved, err := filepath.Glob(filepath.Join(dir, "log-gap-shutdown-*.pending.resolved"))
					require.NoError(t, err)
					require.Len(t, resolved, 1)
				}
				logReplayBlocked.Store(false)
				require.NoError(t, restoreLogGaps())
				_, _, _, _, gap := LogWriterBacklog()
				require.Equal(t, blocked, gap)
				if blocked {
					require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
				} else {
					require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
				}
			})
		})
	}
}

func TestLogWriterTargetProbe(t *testing.T) {
	calls := 0
	require.NoError(t, probeLogTarget(t.Context(), func(context.Context) (string, string, error) {
		calls++
		if calls == 1 {
			return "", "", context.DeadlineExceeded
		}
		return "logs", "logs", nil
	}))
	require.Equal(t, 2, calls)
	calls = 0
	err := probeLogTarget(t.Context(), func(context.Context) (string, string, error) {
		calls++
		return "left", "right", nil
	})
	require.ErrorContains(t, err, "log database split")
	require.NotErrorIs(t, err, errLogTargetProbe)
	require.Equal(t, 1, calls)
	for _, mode := range []string{"empty", "pending", "gap", "split"} {
		t.Run(mode, func(t *testing.T) {
			isolateLogWriter(t)
			prev := common.LogDatabaseType()
			t.Cleanup(func() { common.SetLogDatabaseType(prev) })
			common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
			t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
			t.Setenv("LOG_WRITER_ASYNC", "true")
			dir := os.Getenv("LOG_WRITER_SPOOL_DIR")
			if mode == "pending" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "logspool-001.jsonl"), []byte("{}\n"), 0600))
			}
			if mode == "gap" {
				recordLogGap(nil, "unresolved")
			}
			err := startLogWriter(func(string) (*clickHouseLogInserter, error) {
				if mode == "split" {
					return nil, verifyLogTarget("left", "right")
				}
				return nil, probeLogTarget(t.Context(), func(context.Context) (string, string, error) { return "", "", context.DeadlineExceeded })
			})
			require.Nil(t, apiduoLogWriter)
			if mode == "empty" {
				require.NoError(t, err)
				require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
			} else {
				require.Error(t, err)
				require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
			}
		})
	}
}

func TestLogWriterHeartbeatBlocked(t *testing.T) {
	var output strings.Builder
	common.LogWriterMu.Lock()
	old := gin.DefaultWriter
	gin.DefaultWriter = &output
	common.LogWriterMu.Unlock()
	defer func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = old
		common.LogWriterMu.Unlock()
	}()
	defer logReplayBlocked.Store(logReplayBlocked.Swap(false))
	defer fallbackCorruption.Store(fallbackCorruption.Swap(false))
	w := newTestLogWriter(t, t.TempDir(), 1)
	check := func(want string) {
		t.Helper()
		output.Reset()
		w.heartbeat()
		assert.Contains(t, output.String(), "blocked="+want)
	}
	check("false")
	logReplayBlocked.Store(true)
	check("true")
	logReplayBlocked.Store(false)
	fallbackCorruption.Store(true)
	check("true")
	fallbackCorruption.Store(false)
	taskLogProducers.Lock()
	check("true")
	taskLogProducers.unresolved["heartbeat-test"] = taskBillingReceipt{marker: "pending"}
	taskLogProducers.Unlock()
	check("true")
	taskLogProducers.Lock()
	taskLogProducers.unresolved["heartbeat-test"] = taskBillingReceipt{}
	taskLogProducers.Unlock()
	check("true")
	taskLogProducers.Lock()
	delete(taskLogProducers.unresolved, "heartbeat-test")
	taskLogProducers.Unlock()
	check("false")
}

func TestLogWriterShutdownGapCopies(t *testing.T) {
	isolateLogWriter(t)
	dirs := logGapDirectories()
	const name = "log-gap-shutdown-test.pending"
	primary, secondary := filepath.Join(dirs[0], name), filepath.Join(dirs[1], name)
	other := filepath.Join(dirs[0], "log-gap-other.pending")
	require.NoError(t, os.WriteFile(other, []byte("unrelated"), 0600))
	// 模拟主目录留下部分写入的副本，O_EXCL 让同名凭证改写到备用目录。
	require.NoError(t, os.WriteFile(primary, []byte("partial"), 0600))
	paths := writePendingLogGap(name, "shutdown")
	require.ElementsMatch(t, []string{primary, secondary}, paths)
	resolveShutdownGaps(paths)
	for _, path := range paths {
		require.NoFileExists(t, path)
		require.FileExists(t, path+".resolved")
	}
	require.FileExists(t, other)
	logReplayBlocked.Store(false)
	require.NoError(t, os.Rename(primary+".resolved", primary))
	require.NoError(t, os.Rename(secondary+".resolved", secondary))
	require.NoError(t, os.Mkdir(primary+".resolved", 0700))
	resolveShutdownGaps(paths)
	require.True(t, logReplayBlocked.Load())
	require.FileExists(t, primary)
	require.FileExists(t, secondary+".resolved")
}
