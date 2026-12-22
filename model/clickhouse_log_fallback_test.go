package model

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAuditClickHousePersistentDelivery(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, DB.AutoMigrate(&AuditOutbox{}))
	require.NoError(t, MigrateAuditLogs())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.Request = httptest.NewRequestWithContext(ctx, "GET", "/api/test?key=private-query", nil)
	c.Request.Header.Set("Authorization", "Bearer private-auth")
	c.Request.Header.Set("Cookie", "session=private-session")
	c.Set(common.RequestIdKey, "traceable")
	entry := AuditLog{UserId: 1, Username: "owner", EventId: "first", ActorRole: common.RoleAdminUser, CreatedAt: 1700000000, Other: AuditOther{Op: &AuditOperation{Action: "test", Params: AuditFields{"large": uint64(9007199254740993)}}}}
	RecordAuditLog(c, entry)
	RecordAuditLog(c, entry)
	var row AuditOutbox
	require.NoError(t, DB.First(&row).Error)
	assert.Equal(t, entry.CreatedAt, row.CreatedAt)
	assert.Contains(t, row.Payload, "traceable")
	assert.NotContains(t, row.Payload, "private-")
	var count int64
	require.NoError(t, db.Model(&AuditLog{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Exec("RENAME TABLE audit_logs TO audit_offline").Error)
	require.Error(t, FlushAuditOutbox())
	require.NoError(t, DB.First(&row, row.Id).Error)
	require.Zero(t, row.DeliveredAt)
	assert.NotEmpty(t, row.LastError)
	assert.Greater(t, row.ClaimUntil, common.GetTimestamp())
	require.NoError(t, db.Exec("RENAME TABLE audit_offline TO audit_logs").Error)
	require.NoError(t, FlushAuditOutbox())
	require.NoError(t, db.Model(&AuditLog{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&row).Update("claim_until", 0).Error)
	for i := range auditDeliveryBatch + 1 {
		entry.EventId = fmt.Sprintf("event-%d", i)
		RecordAuditLog(nil, entry)
	}
	require.NoError(t, FlushAuditOutbox())
	require.NoError(t, DB.Model(&AuditOutbox{}).Where("delivered_at > 0 AND last_error = '' AND claim_until = 0").Count(&count).Error)
	assert.EqualValues(t, auditDeliveryBatch+2, count)
	require.NoError(t, DB.Model(&row).Update("delivered_at", 0).Error)
	require.NoError(t, FlushAuditOutbox())
	require.NoError(t, db.Model(&AuditLog{}).Count(&count).Error)
	assert.EqualValues(t, auditDeliveryBatch+2, count)
	entries, _, err := GetAuditLogs(AuditLogFilter{RequestId: "traceable"}, 0, 5, common.RoleRootUser)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	data, err := common.Marshal(entries[0].Other)
	require.NoError(t, err)
	assert.Contains(t, string(data), "9007199254740993")
	require.NoError(t, DB.Create(&AuditOutbox{EventId: "malformed", Payload: "{"}).Error)
	entry.EventId = "partial-success"
	RecordAuditLog(nil, entry)
	require.ErrorContains(t, FlushAuditOutbox(), "invalid audit event")
	require.NoError(t, DB.Model(&AuditOutbox{}).Where("event_id = ? AND delivered_at > 0", entry.EventId).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, DB.Model(&AuditOutbox{}).Where("event_id = ? AND delivered_at = 0 AND last_error <> ''", "malformed").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	StartAuditOutbox()
	StartAuditOutbox()
	t.Cleanup(StopAuditOutbox)
	entry.EventId = "background"
	RecordAuditLog(nil, entry)
	require.Eventually(t, func() bool {
		var ack int64
		return DB.Model(&AuditOutbox{}).Where("event_id = ? AND delivered_at > 0", entry.EventId).Count(&ack).Error == nil && ack == 1
	}, 3*time.Second, 10*time.Millisecond)
	StopAuditOutbox()
	require.NoError(t, DB.Exec("CREATE TRIGGER reject_outbox BEFORE INSERT ON audit_outbox BEGIN SELECT RAISE(ABORT, 'unavailable'); END").Error)
	entry.EventId = "direct"
	RecordAuditLog(nil, entry)
	RecordAuditLog(nil, entry)
	require.NoError(t, DB.Exec("DROP TRIGGER reject_outbox").Error)
	RecordAuditLog(nil, entry)
	require.NoError(t, FlushAuditOutbox())
	require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", entry.EventId).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestLogFallbackClickHouseRestart(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	dir := t.TempDir()
	t.Setenv("LOG_WRITER_SPOOL_DIR", dir)
	t.Setenv("LOG_WRITER_ASYNC", "false")
	t.Cleanup(ShutdownLogWriter)
	require.NoError(t, db.Exec("RENAME TABLE logs TO logs_offline").Error)
	row := Log{CreatedAt: time.Now().Unix(), Type: LogTypeRefund, UserId: 17, Quota: 113, RequestId: "fallback", Other: `{"large":9007199254740993}`, Content: "whole row"}
	require.NoError(t, createLog(&row))
	require.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
	stopLogFallback()
	require.NoError(t, db.Exec("RENAME TABLE logs_offline TO logs").Error)
	// 同一事件先写成功，模拟服务器提交后响应丢失。
	require.NoError(t, db.Exec("SYSTEM STOP MERGES logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES logs").Error) })
	require.NoError(t, createLog(&row))
	var direct uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs WHERE request_id=?", row.RequestId).Row().Scan(&direct))
	require.EqualValues(t, 1, direct)
	require.NoError(t, StartLogWriter())
	require.Nil(t, apiduoLogWriter)
	require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
	var count uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs SETTINGS final=0").Row().Scan(&count))
	require.EqualValues(t, 2, count)
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id=? AND quota=? AND other=? AND content=?", row.RequestId, row.Quota, row.Other, row.Content).Row().Scan(&count))
	assert.EqualValues(t, 1, count)
	f, err := getLogFallback()
	require.NoError(t, err)
	require.NotEmpty(t, f.spool.marker.File)
	_, _, err = f.spool.ForEachPending(func([]byte) error { return fmt.Errorf("unexpected replay") })
	require.NoError(t, err)
}

func TestLogFallbackGateAndRecovery(t *testing.T) {
	isolateLogWriter(t)
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "logs.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Log{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	oldDB := LOG_DB
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = oldDB; require.NoError(t, sqlDB.Close()) })
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	oldSlots, oldWait := syncWriteSlots, logWriterEnqueueWait
	syncWriteSlots = make(chan struct{}, 2)
	logWriterEnqueueWait = time.Millisecond
	t.Cleanup(func() {
		stopLogFallback()
		common.SetLogDatabaseType(previous)
		syncWriteSlots, logWriterEnqueueWait = oldSlots, oldWait
	})
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_WRITE_TIMEOUT_MS", "50")
	release := make(chan struct{})
	var entered atomic.Int32
	require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register("offline", func(tx *gorm.DB) {
		entered.Add(1)
		<-release
		tx.AddError(context.DeadlineExceeded)
	}))
	var wg sync.WaitGroup
	results := make(chan error, 10)
	for i := range 8 {
		wg.Go(func() { results <- createLog(&Log{RequestId: fmt.Sprint(i), Type: LogTypeConsume, Quota: 5}) })
	}
	w := newTestLogWriter(t, t.TempDir(), 1)
	w.ch = make(chan *Log, 1)
	w.ch <- &Log{}
	wg.Wait()
	withAdversarialWriter(t, w, func() {
		results <- createLog(&Log{RequestId: "full"})
		close(w.stop)
		results <- createLog(&Log{RequestId: "stopped"})
	})
	close(release)
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool { return len(syncWriteSlots) == 0 }, time.Second, time.Millisecond)
	assert.EqualValues(t, 2, entered.Load())
	require.NoError(t, LOG_DB.Callback().Create().Remove("offline"))
	f, err := getLogFallback()
	require.NoError(t, err)
	require.Equal(t, os.Getenv("LOG_SYNC_FALLBACK_SPOOL_DIR"), f.spool.dir)
	f.inserter = gormLogInserter{db: LOG_DB}
	require.NoError(t, f.drain(t.Context()))
	require.NoError(t, f.drain(t.Context()))
	assert.EqualValues(t, 10, countStoredLogs(t))
}

func TestLogFallbackQuarantine(t *testing.T) {
	for _, suffix := range []string{"broken", "broken\n", "\n"} {
		t.Run(fmt.Sprintf("%q", suffix), func(t *testing.T) {
			isolateLogWriter(t)
			previous := common.LogDatabaseType()
			common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
			t.Cleanup(func() { common.SetLogDatabaseType(previous) })
			t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
			f, err := getLogFallback()
			require.NoError(t, err)
			ins := &adversarialInserter{}
			f.inserter = ins
			old := logSpoolNow
			t.Cleanup(func() { logSpoolNow = old })
			now := time.Now()
			logSpoolNow = func() time.Time { return now }
			require.NoError(t, f.append([]byte("{\"user_id\":1}\n"+suffix)))
			first := f.spool.name
			now = now.Add(-time.Hour)
			if suffix == "broken" {
				f.spool.maxSize = 1
			}
			require.NoError(t, f.append([]byte("{\"user_id\":2}\n")))
			if suffix == "broken" {
				require.Greater(t, f.spool.name, first)
			}
			require.NoError(t, f.drain(t.Context()))
			f.spool.maxSize = 1
			require.NoError(t, f.append([]byte("{\"user_id\":3}\n")))
			require.NoError(t, f.drain(t.Context()))
			var ids []int
			for _, batch := range ins.rows {
				for _, row := range batch {
					ids = append(ids, row.UserId)
				}
			}
			assert.Equal(t, []int{1, 2, 3}, ids)
			if suffix != "\n" {
				require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
				files, err := filepath.Glob(filepath.Join(f.spool.dir, "fallback-corrupt-*.bin"))
				require.NoError(t, err)
				require.Len(t, files, 1)
				data, err := os.ReadFile(files[0])
				require.NoError(t, err)
				assert.Contains(t, string(data), first)
				assert.Contains(t, string(data), "sha256=")
				assert.True(t, strings.HasSuffix(string(data), suffix))
			} else {
				require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
			}
			ShutdownLogWriter()
			t.Setenv("LOG_WRITER_ASYNC", "false")
			require.NoError(t, StartLogWriter())
			if suffix != "\n" {
				require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
				files, err := filepath.Glob(filepath.Join(f.spool.dir, "fallback-corrupt-*.bin"))
				require.NoError(t, err)
				require.Len(t, files, 1)
				ShutdownLogWriter()
				require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
				require.NoError(t, StartLogWriter())
			}
			require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

func TestLogFallbackAsyncRestartAndReconnect(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	f, err := getLogFallback()
	require.NoError(t, err)
	slow := newBlockedInserter()
	f.inserter = slow
	require.NoError(t, f.append([]byte("{\"request_id\":\"slow\"}\n")))
	started := make(chan error, 1)
	go func() { started <- StartLogWriter() }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		close(slow.release)
		t.Fatal("startup waited for replay")
	}
	<-slow.entered
	assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
	close(slow.release)
	require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
	ShutdownLogWriter()
	f, err = getLogFallback()
	require.NoError(t, err)
	f.inserter = &adversarialInserter{insertErr: context.DeadlineExceeded}
	require.NoError(t, f.append([]byte("{\"request_id\":\"after-reconnect\",\"created_at\":1700000000}\n")))
	require.Error(t, f.drain(t.Context()))
	require.Nil(t, f.inserter)
	require.NoError(t, f.drain(t.Context()))
	var n uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id='after-reconnect'").Row().Scan(&n))
	assert.EqualValues(t, 1, n)
}

func TestAuditClickHouseUnknownCommit(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, DB.AutoMigrate(&AuditOutbox{}))
	require.NoError(t, MigrateAuditLogs())
	const hook = "audit_unknown"
	require.NoError(t, DB.Callback().Create().After("gorm:commit_or_rollback_transaction").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_outbox" {
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	entry := AuditLog{Username: "owner", UserId: 1, ActorRole: common.RoleAdminUser, EventId: "committed"}
	RecordAuditLog(nil, entry)
	require.NoError(t, DB.Callback().Create().Remove(hook))
	var count int64
	require.NoError(t, DB.Model(&AuditOutbox{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&AuditLog{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, FlushAuditOutbox())
	RecordAuditLog(nil, entry)
	require.NoError(t, FlushAuditOutbox())
	require.NoError(t, db.Model(&AuditLog{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAuditPruneSeveralBatches(t *testing.T) {
	db := newLogStatsTestDB(t)
	require.NoError(t, db.AutoMigrate(&AuditOutbox{}))
	now := time.Now().Unix()
	for i, at := range []int64{now - 500, now - 500, now - 500, now - 500, now - 500, now, 0} {
		require.NoError(t, db.Create(&AuditOutbox{EventId: fmt.Sprint(i), Payload: "{}", DeliveredAt: at}).Error)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := PruneAuditOutboxBatches(ctx, 100, 2, 10)
	require.ErrorIs(t, err, context.Canceled)
	n, err := PruneAuditOutboxBatches(t.Context(), 100, 2, 2)
	require.NoError(t, err)
	require.EqualValues(t, 4, n)
	n, err = PruneAuditOutboxBatches(t.Context(), 100, 2, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var remaining []int64
	require.NoError(t, db.Model(&AuditOutbox{}).Order("id").Pluck("delivered_at", &remaining).Error)
	assert.Equal(t, []int64{now, 0}, remaining)
}

func TestLogFallbackQuarantineWriteFailure(t *testing.T) {
	isolateLogWriter(t)
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	f, err := getLogFallback()
	require.NoError(t, err)
	f.inserter = &adversarialInserter{}
	s, dir := f.spool, f.spool.dir
	require.NoError(t, f.append([]byte("broken\n")))
	// 隔离目标被同名目录占用，原子替换必然失败。
	require.NoError(t, f.quarantine(logSpoolMarker{File: s.name}, []byte("broken\n")))
	files, err := filepath.Glob(filepath.Join(dir, "fallback-corrupt-*.bin"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.Rename(files[0], files[0]+".saved"))
	require.NoError(t, os.Mkdir(files[0], 0700))
	require.Error(t, f.drain(t.Context()))
	require.Empty(t, s.marker)
	require.True(t, f.pending.Load())
	require.NoError(t, os.Rename(files[0], files[0]+".dir"))
	require.NoError(t, f.drain(t.Context()))
	require.EqualValues(t, 7, s.marker.Offset)
}

func TestAuditClickHouseDoubleFailure(t *testing.T) {
	isolateLogWriter(t)
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	previous := common.LogDatabaseType()
	main, logs := DB, LOG_DB
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	DB, LOG_DB = nil, nil
	var out strings.Builder
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &out
	common.LogWriterMu.Unlock()
	defer func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
		common.SetLogDatabaseType(previous)
		DB, LOG_DB = main, logs
	}()
	RecordAuditLog(nil, AuditLog{ActorRole: common.RoleAdminUser, RequestId: "audit-request", EventId: "audit-event", Content: "private-details"})
	assert.Contains(t, out.String(), "audit-request")
	assert.Contains(t, out.String(), "audit-event")
	assert.Contains(t, out.String(), "may be lost")
	assert.NotContains(t, out.String(), "private-details")
}

func TestLogFallbackShutdownWaitsForAppend(t *testing.T) {
	isolateLogWriter(t)
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	f, err := getLogFallback()
	require.NoError(t, err)
	require.NoError(t, f.drain(t.Context()))
	f.mu.Lock()
	result := make(chan error, 1)
	go func() { result <- appendLogFallback([]byte("{\"user_id\":41}\n")) }()
	acquired := assert.Eventually(t, func() bool {
		if !fallbackMu.TryLock() {
			return true
		}
		fallbackMu.Unlock()
		return false
	}, time.Second, time.Millisecond)
	if !acquired {
		f.mu.Unlock()
		<-result
		return
	}
	done := make(chan struct{})
	go func() { ShutdownLogWriter(); close(done) }()
	assert.Eventually(t, logWriterShuttingDown.Load, time.Second, time.Millisecond)
	assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
	f.mu.Unlock()
	require.NoError(t, <-result)
	<-done
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.Error(t, appendLogFallback([]byte("{}\n")))
	require.Error(t, f.append([]byte("{}\n")))
	reopened, err := newLogSpool(f.spool.dir, 1)
	require.NoError(t, err)
	var rows []string
	_, _, err = reopened.ForEachPending(func(data []byte) error { rows = append(rows, string(data)); return nil })
	require.NoError(t, err)
	assert.Equal(t, []string{`{"user_id":41}`}, rows)
}

func TestLogFallbackShutdownDuringSyncWrite(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	t.Setenv("LOG_SYNC_WRITE_TIMEOUT_MS", "5000")
	started, resume := make(chan struct{}), make(chan struct{})
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("stop_sync", func(tx *gorm.DB) {
		close(started)
		<-resume
		tx.AddError(context.DeadlineExceeded)
	}))
	result := make(chan error, 1)
	go func() {
		result <- createLog(&Log{Type: LogTypeConsume, UserId: 7, Quota: 19, CreatedAt: time.Now().Unix(), RequestId: "shutdown-pending"})
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("sync write did not start")
	}
	stopped := make(chan struct{})
	go func() { ShutdownLogWriter(); close(stopped) }()
	assert.Eventually(t, logWriterShuttingDown.Load, time.Second, time.Millisecond)
	assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
	assert.Error(t, createLog(&Log{RequestId: "after-shutdown"}))
	close(resume)
	require.NoError(t, <-result)
	<-stopped
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.NoError(t, db.Callback().Create().Remove("stop_sync"))
	s, err := newLogSpool(os.Getenv("LOG_SYNC_FALLBACK_SPOOL_DIR"), 1)
	require.NoError(t, err)
	var rows []string
	_, _, err = s.ForEachPending(func(line []byte) error { rows = append(rows, string(line)); return nil })
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0], "shutdown-pending")
	require.NoError(t, StartLogWriter())
	require.NoError(t, WaitLogWriterDrained(t.Context(), 3*time.Second))
	var n uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id='shutdown-pending' AND quota=19").Row().Scan(&n))
	require.EqualValues(t, 1, n)
}

func TestLogFallbackShutdownDuringQueueWait(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	slow := newBlockedInserter()
	w := newStallTestWriter(t, slow)
	w.ch = make(chan *Log, 1)
	w.wake = make(chan struct{}, 1)
	oldWait := logWriterEnqueueWait
	logWriterEnqueueWait = 250 * time.Millisecond
	defer func() { logWriterEnqueueWait = oldWait }()
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("fail_full_queue", func(tx *gorm.DB) { tx.AddError(context.DeadlineExceeded) }))
	withAdversarialWriter(t, w, func() {
		w.ch <- &Log{RequestId: "first"}
		go w.run()
		w.wake <- struct{}{}
		<-slow.entered
		w.ch <- &Log{RequestId: "second"}
		result := make(chan error, 1)
		go func() {
			result <- createLog(&Log{UserId: 7, Type: LogTypeConsume, RequestId: "queued-shutdown", CreatedAt: time.Now().Unix(), Quota: 23})
		}()
		assert.Eventually(t, func() bool {
			if w.acceptMu.TryLock() {
				w.acceptMu.Unlock()
				return false
			}
			return true
		}, time.Second, time.Millisecond)
		stopped := make(chan struct{})
		go func() { ShutdownLogWriter(); close(stopped) }()
		assert.Eventually(t, logWriterShuttingDown.Load, time.Second, time.Millisecond)
		assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
		assert.NoError(t, <-result)
		assert.EqualValues(t, 1, w.dropped.Load())
		// 保持第二行在队列中，直到关停凭证写入，避免与主队列排空竞速。
		select {
		case <-w.stop:
		case <-time.After(3 * time.Second):
			t.Error("writer did not stop accepting logs")
		}
		close(slow.release)
		<-stopped
	})
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.NoError(t, db.Callback().Create().Remove("fail_full_queue"))
	files := pendingGapFiles(t)
	require.Len(t, files, 1)
	require.Contains(t, filepath.Base(files[0]), "log-gap-shutdown-")
	require.NoError(t, StartLogWriter())
	f, err := getLogFallback()
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !f.pending.Load() }, 3*time.Second, 10*time.Millisecond)
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	ShutdownLogWriter()
	require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
	require.NoError(t, StartLogWriter())
	require.NoError(t, WaitLogWriterDrained(t.Context(), 3*time.Second))
	var n uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id='queued-shutdown' AND quota=23").Row().Scan(&n))
	require.EqualValues(t, 1, n)
}

func TestAuditClickHouseFilteredLostAck(t *testing.T) {
	db, name, dsn := setupIsolatedClickHouseLogs(t)
	require.NoError(t, DB.AutoMigrate(&AuditOutbox{}))
	require.NoError(t, MigrateAuditLogs())
	entry := AuditLog{UserId: 22, Username: "filtered", ActorRole: common.RoleAdminUser, EventId: "hidden-ack", CreatedAt: time.Now().Unix()}
	RecordAuditLog(nil, entry)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("reject_ack", func(tx *gorm.DB) {
		if values, ok := tx.Statement.Dest.(map[string]any); ok && values["delivered_at"] != nil {
			tx.AddError(fmt.Errorf("ack failed"))
		}
	}))
	require.ErrorContains(t, FlushAuditOutbox(), "ack failed")
	require.NoError(t, DB.Callback().Update().Remove("reject_ack"))
	count := func(db *gorm.DB) int64 {
		var n int64
		require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", entry.EventId).Count(&n).Error)
		return n
	}
	require.EqualValues(t, 1, count(db))
	for _, table := range []string{"audit_logs", name + ".audit_logs", strings.ToUpper(name) + ".AUDIT_LOGS"} {
		t.Run(table, func(t *testing.T) {
			useClickHouseLogTestSettings(t, dsn, name, map[string]string{"additional_table_filters": "{'" + table + "':'user_id=1'}"})
			if table == "audit_logs" {
				require.Zero(t, count(LOG_DB))
			}
			require.ErrorContains(t, MigrateAuditLogs(), "additional_table_filters")
			require.NoError(t, DB.Model(&AuditOutbox{}).Where("event_id = ?", entry.EventId).Update("claim_until", 0).Error)
			require.ErrorContains(t, FlushAuditOutbox(), "additional_table_filters")
			require.False(t, deliverAuditFallback(t.Context(), entry))
			var pending AuditOutbox
			require.NoError(t, DB.Where("event_id = ?", entry.EventId).Take(&pending).Error)
			require.Zero(t, pending.DeliveredAt)
			require.EqualValues(t, 1, count(db))
		})
	}
	require.NoError(t, DB.Model(&AuditOutbox{}).Where("event_id = ?", entry.EventId).Update("claim_until", 0).Error)
	require.NoError(t, FlushAuditOutbox())
	var row AuditOutbox
	require.NoError(t, DB.Where("event_id = ?", entry.EventId).Take(&row).Error)
	require.Positive(t, row.DeliveredAt)
	require.EqualValues(t, 1, count(db))
}

func TestLogFallbackShutdownDuringConstruction(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	old, export := common.LogConsumeEnabled, common.DataExportEnabled
	common.LogConsumeEnabled, common.DataExportEnabled = true, false
	defer func() { common.LogConsumeEnabled, common.DataExportEnabled = old, export }()
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("reject_consume", func(tx *gorm.DB) { tx.AddError(context.DeadlineExceeded) }))
	pause := &pauseBillingMetadata{ready: make(chan struct{}), resume: make(chan struct{})}
	other := NewLogOther()
	other.SetPublic("pause", pause)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/test", nil)
	c.Set(common.RequestIdKey, "building-shutdown")
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); RecordConsumeLog(c, 11, RecordConsumeLogParams{Quota: 77, Other: other}) }()
	<-pause.ready
	go func() { ShutdownLogWriter(); close(stopped) }()
	assert.Eventually(t, logWriterShuttingDown.Load, time.Second, time.Millisecond)
	assert.ErrorIs(t, WaitLogWriterDrained(t.Context(), time.Millisecond), context.DeadlineExceeded)
	close(pause.resume)
	<-done
	<-stopped
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.NoError(t, db.Callback().Create().Remove("reject_consume"))
	// 已关闭后新到的已结算行无法投递，必须跨重启留下缺口。
	require.Error(t, EnqueueLog(&Log{RequestId: "unaccepted", Type: LogTypeRefund, UserId: 11, Quota: 8}))
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	note, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(note), "unaccepted")
	logReplayBlocked.Store(false)
	require.NoError(t, StartLogWriter())
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.Eventually(t, func() bool {
		var n uint64
		return db.Raw("SELECT count() FROM logs FINAL WHERE request_id='building-shutdown' AND quota=77").Row().Scan(&n) == nil && n == 1
	}, 3*time.Second, 10*time.Millisecond)
	ShutdownLogWriter()
	require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
	require.NoError(t, StartLogWriter())
	require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
}

func TestLogFallbackPersistenceFailureGap(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	fallback := os.Getenv("LOG_SYNC_FALLBACK_SPOOL_DIR")
	bad := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(bad, []byte("unavailable"), 0600))
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", bad)
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("offline_insert", func(tx *gorm.DB) { tx.AddError(context.DeadlineExceeded) }))
	require.Error(t, EnqueueLog(&Log{RequestId: "no-copy", UserId: 7, Type: LogTypeConsume, Quota: 47}))
	require.NoError(t, db.Callback().Create().Remove("offline_insert"))
	ShutdownLogWriter()
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", fallback)
	logReplayBlocked.Store(false)
	require.NoError(t, StartLogWriter())
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	note, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(note), "no-copy")
	require.Contains(t, string(note), "quota=47")
}

func TokenAuditClickHouseForTest(t *testing.T) {
	t.Helper()
	setupIsolatedClickHouseLogs(t)
	require.NoError(t, DB.AutoMigrate(&Token{}, &AuditOutbox{}))
	require.NoError(t, MigrateAuditLogs())
}

func pendingGapFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	return files
}

func pauseConsumeProducer(t *testing.T, id string) (chan struct{}, chan struct{}) {
	t.Helper()
	pause := &pauseBillingMetadata{ready: make(chan struct{}), resume: make(chan struct{})}
	other := NewLogOther()
	other.SetPublic("pause", pause)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/test", nil)
	c.Set(common.RequestIdKey, id)
	done := make(chan struct{})
	go func() { defer close(done); RecordConsumeLog(c, 11, RecordConsumeLogParams{Quota: 47, Other: other}) }()
	select {
	case <-pause.ready:
	case <-time.After(3 * time.Second):
		close(pause.resume)
		t.Fatal("producer did not reach construction")
	}
	return pause.resume, done
}

func TestLogWriterShutdownPendingFallback(t *testing.T) {
	isolateLogWriter(t)
	logReplayBlocked.Store(false)
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
	require.NoError(t, appendLogFallback([]byte("{\"user_id\":41}\n")))
	w := newTestLogWriter(t, t.TempDir(), 1)
	w.inserter = &adversarialInserter{}
	withAdversarialWriter(t, w, func() {
		w.ch <- &Log{RequestId: "main"}
		w.acceptMu.Lock()
		go w.run()
		stopped := make(chan struct{})
		go func() { ShutdownLogWriter(); close(stopped) }()
		assert.Eventually(t, func() bool {
			fallbackMu.Lock()
			defer fallbackMu.Unlock()
			return fallbackStopped
		}, time.Second, time.Millisecond)
		w.acceptMu.Unlock()
		<-stopped
		require.EqualValues(t, 1, w.written.Load())
		files := pendingGapFiles(t)
		require.Len(t, files, 1)
		require.Contains(t, filepath.Base(files[0]), "log-gap-shutdown-")
		logReplayBlocked.Store(false)
		require.NoError(t, restoreLogGaps())
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
	})
}

func TestLogWriterLateProducerAfterDrain(t *testing.T) {
	_, _, _ = setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "false")
	old, export := common.LogConsumeEnabled, common.DataExportEnabled
	common.LogConsumeEnabled, common.DataExportEnabled = true, false
	defer func() { common.LogConsumeEnabled, common.DataExportEnabled = old, export }()
	w := newTestLogWriter(t, t.TempDir(), 1)
	withAdversarialWriter(t, w, func() {
		w.acceptMu.Lock()
		go w.run()
		stopped := make(chan struct{})
		go func() { ShutdownLogWriter(); close(stopped) }()
		assert.Eventually(t, func() bool {
			fallbackMu.Lock()
			defer fallbackMu.Unlock()
			return fallbackStopped
		}, time.Second, time.Millisecond)
		resume, done := pauseConsumeProducer(t, "after-zero-check")
		files := pendingGapFiles(t)
		assert.Len(t, files, 1)
		w.acceptMu.Unlock()
		<-stopped
		require.NoError(t, StartLogWriter())
		require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
		close(resume)
		<-done
		require.Len(t, pendingGapFiles(t), 1)
		note, err := os.ReadFile(files[0])
		require.NoError(t, err)
		require.Contains(t, string(note), "after-zero-check")
		require.Contains(t, string(note), "user_id=11")
		require.Contains(t, string(note), "quota=47")
		ShutdownLogWriter()
		require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
		require.NoError(t, StartLogWriter())
		require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
	})
}

func TestLogWriterProducerShutdownDeadlines(t *testing.T) {
	for _, mode := range []string{"success", "fallback", "rollback", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			db, _, _ := setupIsolatedClickHouseLogs(t)
			require.NoError(t, migrateClickHouseLogDB())
			t.Setenv("LOG_WRITER_ASYNC", "false")
			t.Setenv("LOG_SYNC_WRITE_TIMEOUT_MS", "5000")
			soft, grace := logProducerWait, logProducerGrace
			logProducerWait, logProducerGrace = 5*time.Millisecond, 3*time.Second
			old, export := common.LogConsumeEnabled, common.DataExportEnabled
			common.LogConsumeEnabled, common.DataExportEnabled = true, false
			defer func() {
				logProducerWait, logProducerGrace = soft, grace
				common.LogConsumeEnabled, common.DataExportEnabled = old, export
			}()
			resume, done, ready := make(chan struct{}), make(chan struct{}), make(chan struct{})
			outcome := make(chan error, 1)
			switch mode {
			case "blocked":
				logProducerGrace = 25 * time.Millisecond
				resume, done = pauseConsumeProducer(t, "still-building")
			case "rollback":
				require.NoError(t, DB.AutoMigrate(&Task{}, &Channel{}, &TaskBillingLogOutbox{}))
				user := User{Username: "rollback", Quota: 300}
				require.NoError(t, DB.Create(&user).Error)
				require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("rollback_at_intent", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*TaskBillingLogOutbox); ok {
						close(ready)
						<-resume
						tx.AddError(fmt.Errorf("rollback task"))
					}
				}))
				task := Task{UserId: user.Id, TaskID: "rollback-event", Quota: 22}
				go func() { defer close(done); outcome <- task.Insert() }()
			default:
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("delay_handoff", func(tx *gorm.DB) {
					close(ready)
					<-resume
					if mode == "fallback" {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				go func() {
					defer close(done)
					outcome <- EnqueueLog(&Log{UserId: 7, RequestId: "slow-event", Quota: 34, Type: LogTypeConsume})
				}()
			}
			if mode != "blocked" {
				select {
				case <-ready:
				case <-time.After(3 * time.Second):
					close(resume)
					t.Fatal("write did not reach transaction")
				}
			}
			stopped := make(chan struct{})
			go func() { ShutdownLogWriter(); close(stopped) }()
			if mode == "blocked" {
				select {
				case <-stopped:
				case <-time.After(2 * time.Second):
					close(resume)
					t.Fatal("final shutdown deadline did not bound wait")
				}
				files := pendingGapFiles(t)
				require.Len(t, files, 1)
				data, err := os.ReadFile(files[0])
				require.NoError(t, err)
				require.Contains(t, string(data), "still-building")
				close(resume)
				<-done
				require.NoError(t, StartLogWriter())
				require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
				return
			}
			assert.Eventually(t, func() bool {
				taskLogProducers.Lock()
				defer taskLogProducers.Unlock()
				for p := range taskLogProducers.active {
					if p.waiting {
						return true
					}
				}
				return false
			}, time.Second, time.Millisecond)
			assert.Empty(t, pendingGapFiles(t))
			close(resume)
			<-done
			<-stopped
			if mode == "rollback" {
				require.ErrorContains(t, <-outcome, "rollback task")
			} else {
				require.NoError(t, <-outcome)
			}
			require.Empty(t, pendingGapFiles(t))
			require.NoError(t, StartLogWriter())
			require.NoError(t, WaitLogWriterDrained(t.Context(), 3*time.Second))
			var n uint64
			require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id='slow-event'").Row().Scan(&n))
			if mode == "rollback" {
				require.Zero(t, n)
			} else {
				require.EqualValues(t, 1, n)
			}
		})
	}
}

func TestLogWriterForcedHTTPShutdownGap(t *testing.T) {
	setupIsolatedClickHouseLogs(t)
	t.Setenv("LOG_WRITER_ASYNC", "false")
	RecordForcedLogShutdown()
	ShutdownLogWriter()
	files := pendingGapFiles(t)
	require.Len(t, files, 1)
	note, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(note), "http-shutdown-")
	require.NoError(t, StartLogWriter())
	require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
}

func TestAuditTokenCandidateShutdownRecovery(t *testing.T) {
	for _, committed := range []bool{true, false} {
		for _, offline := range []bool{false, true} {
			t.Run(fmt.Sprintf("committed=%v/offline-at-stop=%v", committed, offline), func(t *testing.T) {
				TokenAuditClickHouseForTest(t)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "/api/token/", nil)
				c.Set("id", 1)
				c.Set(common.RequestIdKey, "unresolved-audit")
				entry := PrepareAuditLog(c, AuditLog{UserId: 1, Username: "owner", ActorRole: common.RoleCommonUser, Action: "token.create", Category: AuditCategorySecurity})
				c.Set(TokenAuditEntryKey, entry)
				require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("reject_candidate", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Clauses["ON CONFLICT"]; ok && tx.Statement.Table == "audit_outbox" {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				token := Token{UserId: 1, Key: "private-test-value", Name: "candidate", ExpiredTime: -1}
				LoseCommitForTest(t, committed, func() { require.Error(t, token.InsertWithAudit(c, AuditFields{"name": token.Name})) })
				require.True(t, c.GetBool(TokenAuditEnqueuedKey))
				path := tokenAuditPath(entry.EventId)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				require.NotContains(t, string(data), token.Key)
				info, err := os.Stat(path)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0600), info.Mode().Perm())
				if !offline {
					require.NoError(t, DB.Callback().Create().Remove("reject_candidate"))
				}
				StopAuditOutbox()
				if offline {
					require.FileExists(t, path)
					unresolvedTokenAudits.Delete(entry.EventId)
					require.NoError(t, DB.Callback().Create().Remove("reject_candidate"))
				} else {
					require.NoFileExists(t, path)
					var future AuditOutbox
					require.NoError(t, DB.Where("event_id = ?", entry.EventId).First(&future).Error)
					require.Positive(t, future.DeliveredAt)
				}
				StartAuditOutbox()
				defer StopAuditOutbox()
				require.NoError(t, FlushAuditOutbox())
				StopAuditOutbox()
				require.NoFileExists(t, path)
				events, n, err := GetAuditLogs(AuditLogFilter{RequestId: entry.RequestId}, 0, 10, common.RoleRootUser)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				require.Len(t, events, 1)
				require.Equal(t, entry.EventId, events[0].EventId)
				require.Equal(t, entry.CreatedAt, events[0].CreatedAt)
				require.Equal(t, committed, events[0].Success)
				require.Equal(t, entry.Action, events[0].Action)
				var tokens int64
				require.NoError(t, DB.Model(&Token{}).Count(&tokens).Error)
				require.Equal(t, committed, tokens == 1)
			})
		}
	}
}

func TestLogWriterClosedTaskRetryNoGap(t *testing.T) {
	for _, kind := range []string{"settle", "refund"} {
		t.Run(kind, func(t *testing.T) {
			db, _, _ := setupIsolatedClickHouseLogs(t)
			require.NoError(t, migrateClickHouseLogDB())
			require.NoError(t, DB.AutoMigrate(&Task{}, &TaskBillingLogOutbox{}, &Token{}, &Channel{}))
			prev := common.LogConsumeEnabled
			common.LogConsumeEnabled = true
			defer func() { common.LogConsumeEnabled = prev }()
			user := User{Id: 1, Username: "retry", Quota: 160, UsedQuota: 40}
			token := Token{UserId: 1, Key: "retryfixture", RemainQuota: 160, UsedQuota: 40}
			ch := Channel{Id: 1, UsedQuota: 40}
			for _, row := range []any{&user, &token, &ch} {
				require.NoError(t, DB.Create(row).Error)
			}
			task := Task{TaskID: "persisted-retry", UserId: 1, ChannelId: 1, Quota: 40, PrivateData: TaskPrivateData{TokenId: token.Id}}
			if kind == "settle" {
				task.BillingSettlePending = true
				task.BillingPendingTarget = 30
			} else {
				task.PrivateData.RefundPending = true
			}
			require.NoError(t, DB.Create(&task).Error)
			if kind == "refund" {
				require.NoError(t, task.RefundFunding(t.Context()))
			}
			t.Setenv("LOG_WRITER_ASYNC", "false")
			require.NoError(t, StartLogWriter())
			ShutdownLogWriter()
			run := func() error {
				if kind == "settle" {
					_, err := task.SettleQuotaWithLog(t.Context(), 30, nil)
					return err
				}
				_, err := task.CompleteRefundWithReason(t.Context(), "failed")
				return err
			}
			lock := tokenStateLock(token.Id)
			lock.Lock()
			done := make(chan error, 1)
			go func() { done <- run() }()
			select {
			case err := <-done:
				lock.Unlock()
				require.ErrorIs(t, err, ErrTaskBillingClosed)
			case <-time.After(time.Second):
				lock.Unlock()
				t.Fatal("closed producer waited for token lock")
			}
			require.Empty(t, pendingGapFiles(t))
			var count int64
			require.NoError(t, DB.Model(&TaskBillingLogOutbox{}).Count(&count).Error)
			require.Zero(t, count)
			require.NoError(t, StartLogWriter())
			require.NoError(t, DB.First(&task, task.ID).Error)
			require.NoError(t, run())
			require.NoError(t, run())
			require.NoError(t, FlushTaskBillingLogs(t.Context(), 5))
			require.NoError(t, DB.Model(&TaskBillingLogOutbox{}).Where("delivered_at>0").Count(&count).Error)
			require.EqualValues(t, 1, count)
			left := 30
			if kind == "refund" {
				left = 0
			}
			require.NoError(t, DB.First(&user, 1).Error)
			require.NoError(t, DB.First(&token, token.Id).Error)
			require.NoError(t, DB.First(&ch, 1).Error)
			require.Equal(t, 200-left, user.Quota)
			require.Equal(t, 200-left, token.RemainQuota)
			require.EqualValues(t, left, user.UsedQuota)
			require.EqualValues(t, left, ch.UsedQuota)
			var logs []Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&logs).Error)
			require.Len(t, logs, 1)
			require.Equal(t, LogTypeRefund, logs[0].Type)
			require.Equal(t, 40-left, logs[0].Quota)
			require.Empty(t, pendingGapFiles(t))
			require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

func TestLogFallbackIsolatedTailRetry(t *testing.T) {
	for _, mode := range []string{"insert", "confirm", "broken", "tail-only"} {
		t.Run(mode, func(t *testing.T) {
			isolateLogWriter(t)
			old := common.LogDatabaseType()
			common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
			t.Cleanup(func() { common.SetLogDatabaseType(old) })
			t.Setenv("LOG_SQL_DSN", "clickhouse://127.0.0.1:1/isolated")
			f, err := getLogFallback()
			require.NoError(t, err)
			prefix, tail := "{\"user_id\":1}\n", "{\"user_id\":2}"
			if mode == "broken" {
				tail = "broken"
			}
			if mode == "tail-only" {
				prefix = ""
			}
			require.NoError(t, f.append([]byte(prefix+tail)))
			dir := f.spool.dir
			tmp := filepath.Join(dir, logSpoolMarkerName+".tmp")
			first := &adversarialInserter{}
			f.inserter = first
			if mode == "confirm" {
				require.NoError(t, os.Mkdir(tmp, 0700))
			} else {
				first.insertErr = context.DeadlineExceeded
			}
			err = f.drain(t.Context())
			if mode != "tail-only" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Empty(t, f.spool.marker)
			if mode == "confirm" {
				require.NoError(t, os.Remove(tmp))
			}
			check := func() {
				files, err := filepath.Glob(filepath.Join(dir, "fallback-corrupt-*.bin"))
				require.NoError(t, err)
				require.Len(t, files, 1)
				raw, err := os.ReadFile(files[0])
				require.NoError(t, err)
				require.True(t, strings.HasSuffix(string(raw), tail))
			}
			check()
			retry := &adversarialInserter{}
			f.inserter = retry
			require.NoError(t, f.drain(t.Context()))
			check()
			if prefix != "" {
				require.Len(t, retry.rows, 1)
				require.Len(t, retry.rows[0], 1)
				require.Equal(t, 1, retry.rows[0][0].UserId)
				require.EqualValues(t, len(prefix), f.spool.marker.Offset)
			} else {
				require.Zero(t, first.calls+retry.calls)
			}
			require.True(t, stopLogFallback())
			restarted, err := getLogFallback()
			require.NoError(t, err)
			after := &adversarialInserter{}
			restarted.inserter = after
			require.NoError(t, restarted.drain(t.Context()))
			require.Zero(t, after.calls)
			require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
			check()
		})
	}
}
