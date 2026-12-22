package service

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogCleanupBillingGuard(t *testing.T) {
	db := setupBillingTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	now := time.Now()
	period := previousBillingPeriod(now)
	start, target, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	for _, ts := range []int64{-1, 0, now.Unix() + 1, now.Unix() * 1000, target + 1} {
		_, err := StartLogCleanupTask(ts)
		require.Error(t, err)
	}
	for id, typ := range []int{model.LogTypeConsume, model.LogTypeRefund} {
		seedBillingLog(t, db, model.Log{UserId: id + 1, CreatedAt: target - 1, Type: typ, Quota: 4})
	}
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, period)
	paid, _, err := BuildBillingStatement(t.Context(), period, 1, "paid", CurrentBillingSnapshot())
	require.NoError(t, err)
	require.NoError(t, db.Model(paid).Update("status", model.BillingStatusPaid).Error)
	head := model.BillingStatement{Period: period, UserId: 2, Status: model.BillingStatusBuilding}
	require.NoError(t, db.Create(&head).Error)
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, period)
	_, _, err = BuildBillingStatement(t.Context(), period, 2, "user", CurrentBillingSnapshot())
	require.NoError(t, err)
	intent := model.TaskBillingLogOutbox{EventKey: "pending", CreatedAt: target + 1, Payload: model.LongText(fmt.Sprintf(`{"delta":{"created_at":%d},"fallback":{"created_at":%d}}`, target, start-1))}
	require.NoError(t, db.Create(&intent).Error)
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "1 undelivered")
	require.NoError(t, db.Model(&intent).Update("delivered_at", now.Unix()).Error)
	require.True(t, TryStartBillingIssue(period))
	_, err = StartLogCleanupTask(target)
	FinishBillingIssue(period, BillingIssueResult{}, nil)
	require.ErrorContains(t, err, "billing to finish")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	task, err := StartLogCleanupTask(target)
	require.NoError(t, err)
	require.NotNil(t, task)
}

func TestLogCleanupRevalidatesBeforeDelete(t *testing.T) {
	for _, mode := range []string{"future", "unbilled", "increased", "ready"} {
		t.Run(mode, func(t *testing.T) {
			db := setupBillingTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
			now := time.Now()
			target, _, err := BillingPeriodBounds(CurrentBillingPeriod(now))
			require.NoError(t, err)
			t.Setenv("LOG_CLEANUP_CONFIRM_THRESHOLD", "1")
			seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: target - 1, Type: model.LogTypeError})
			task, err := StartLogCleanupTask(target)
			require.NoError(t, err)
			claimed, ok, err := model.ClaimSystemTask(task.ID, task.Type, "guard", now.Unix()+60)
			require.NoError(t, err)
			require.True(t, ok)
			left := 1
			switch mode {
			case "future":
				claimed.Payload = fmt.Sprintf(`{"target_timestamp":%d}`, now.Unix()+3600)
			case "unbilled":
				seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: target - 1, Type: model.LogTypeConsume})
				left++
			case "increased":
				seedBillingLog(t, db, model.Log{UserId: 2, CreatedAt: target - 1, Type: model.LogTypeError})
				left++
			case "ready":
				left = 0
			}
			runLogCleanupTask(t.Context(), claimed, "guard")
			stored, err := model.GetSystemTaskByTaskID(task.TaskID)
			require.NoError(t, err)
			require.NotNil(t, stored)
			if mode == "ready" {
				assert.Equal(t, model.SystemTaskStatusSucceeded, stored.Status)
			} else {
				assert.Equal(t, model.SystemTaskStatusFailed, stored.Status)
			}
			var count int64
			require.NoError(t, db.Model(&model.Log{}).Count(&count).Error)
			assert.EqualValues(t, left, count)
		})
	}
}

func TestLogCleanupClickHouseWriterBacklog(t *testing.T) {
	_, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	t.Setenv("LOG_WRITER_ASYNC", "true")
	t.Setenv("LOG_WRITER_INTERVAL_MS", "60000")
	t.Setenv("LOG_WRITER_BATCH_SIZE", "1")
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	t.Cleanup(model.ShutdownLogWriter)
	require.NoError(t, model.StartLogWriter())
	target, _, err := BillingPeriodBounds(CurrentBillingPeriod(time.Now()))
	require.NoError(t, err)
	require.NoError(t, model.EnqueueLog(&model.Log{UserId: 1, Type: model.LogTypeConsume, CreatedAt: target - 1}))
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "pending log writes")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "incomplete")

	// 保持主库在线，单独让 ClickHouse 写入失败直到内存队列触发 gap。
	require.NoError(t, model.LOG_DB.Exec("RENAME TABLE logs TO offline_logs").Error)
	for i := range 11 {
		require.NoError(t, model.EnqueueLog(&model.Log{UserId: i + 2, CreatedAt: target - 1, Type: model.LogTypeRefund}))
	}
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), 3*time.Second), "gap")
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "pending log writes")
	_, err = RunBillingIssueForPeriod(t.Context(), previousBillingPeriod(time.Now()))
	require.ErrorContains(t, err, "gap")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	require.NoError(t, model.LOG_DB.Exec("RENAME TABLE offline_logs TO logs").Error)
	model.ShutdownLogWriter()
	t.Setenv("LOG_WRITER_ASYNC", "false")
	require.ErrorContains(t, model.StartLogWriter(), "requires replay")
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "pending log writes")
	model.ShutdownLogWriter()
	t.Setenv("LOG_WRITER_ASYNC", "true")
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
	users, err := model.ListBillingCandidateUsers(t.Context(), target-2, target)
	require.NoError(t, err)
	assert.Len(t, users, 12)
	model.ShutdownLogWriter()
	marker := filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-unreconciled.pending")
	require.NoError(t, os.WriteFile(marker, []byte("unpersisted"), 0600))
	require.NoError(t, model.StartLogWriter())
	_, err = RunBillingIssueForPeriod(t.Context(), previousBillingPeriod(time.Now()))
	require.ErrorContains(t, err, "gap")
	_, err = StartLogCleanupTask(target)
	require.ErrorContains(t, err, "pending log writes")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	model.ShutdownLogWriter()
	require.NoError(t, os.Rename(marker, marker+".resolved"))
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
}

func TestLogCleanupEveryCoveredMonth(t *testing.T) {
	db := setupBillingTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	oct, nov, err := BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	_, dec, err := BillingPeriodBounds("2025-11")
	require.NoError(t, err)
	for _, row := range []model.Log{{CreatedAt: oct - 1, UserId: 1, Type: model.LogTypeError}, {CreatedAt: oct, UserId: 2, Type: model.LogTypeConsume}, {CreatedAt: nov, UserId: 3, Type: model.LogTypeRefund}} {
		seedBillingLog(t, db, row)
	}
	_, _, err = BuildBillingStatement(t.Context(), "2025-11", 3, "nov", CurrentBillingSnapshot())
	require.NoError(t, err)
	_, err = StartLogCleanupTask(dec)
	require.ErrorContains(t, err, "2025-10")
	head := model.BillingStatement{UserId: 2, Period: "2025-10", Status: model.BillingStatusBuilding}
	require.NoError(t, db.Create(&head).Error)
	_, err = StartLogCleanupTask(dec)
	require.ErrorContains(t, err, "2025-10")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	_, _, err = BuildBillingStatement(t.Context(), "2025-10", 2, "oct", CurrentBillingSnapshot())
	require.NoError(t, err)
	_, err = StartLogCleanupTask(dec)
	require.NoError(t, err)
}

func TestLogCleanupRetiredReceiptScopeAndRollback(t *testing.T) {
	db := setupBillingTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	start, end, err := BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start, Type: model.LogTypeConsume, Quota: 50})
	head, _, err := BuildBillingStatement(t.Context(), "2025-10", 1, "original", CurrentBillingSnapshot())
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TRIGGER stop_retirement BEFORE DELETE ON billing_statements BEGIN SELECT RAISE(ABORT,'retirement failed'); END").Error)
	_, err = PurgeBillingBefore(t.Context(), "2025-11")
	require.ErrorContains(t, err, "retirement failed")
	retired, err := model.BillingStatementRetired(t.Context(), "2025-10", 1)
	require.NoError(t, err)
	require.False(t, retired)
	n, err := model.CountBillingStatementLines(head.Id)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Exec("DROP TRIGGER stop_retirement").Error)
	t.Setenv("BILLING_RETENTION_MONTHS", "6")
	_, err = PurgeBillingRetention(t.Context(), time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	result, err := RunBillingIssueForPeriod(t.Context(), "2025-10")
	require.NoError(t, err)
	assert.Equal(t, 1, result.Skipped)
	assert.Zero(t, result.Issued)
	require.NoError(t, checkLogCleanup(t.Context(), end))
	require.NoError(t, db.Create(&model.TaskBillingLogOutbox{EventKey: "task_initial:91", TaskId: 91, Payload: model.LongText(fmt.Sprintf(`{"initial_request_id":"late","delta":{"user_id":1,"type":2,"created_at":%d,"request_id":"late","quota":9}}`, start))}).Error)
	require.ErrorContains(t, model.FlushTaskBillingLogs(t.Context(), 1), "lines retired")
	require.ErrorContains(t, checkLogCleanup(t.Context(), end), "undelivered")
	require.NoError(t, db.Model(&model.TaskBillingLogOutbox{}).Where("task_id = ?", 91).Update("delivered_at", end).Error)
	seedBillingLog(t, db, model.Log{UserId: 2, CreatedAt: start, Type: model.LogTypeRefund, Quota: 8})
	require.ErrorContains(t, checkLogCleanup(t.Context(), end), "2025-10")
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start - 1, Type: model.LogTypeConsume, Quota: 10})
	require.ErrorContains(t, checkLogCleanup(t.Context(), end), "2025-09")
}

func TestLogCleanupUnresolvedQuarantineSurvivesRestart(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	dir := t.TempDir()
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", dir)
	t.Setenv("LOG_WRITER_ASYNC", "false")
	t.Cleanup(model.ShutdownLogWriter)
	period := previousBillingPeriod(time.Now())
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	content := fmt.Sprintf("{\"created_at\":%d,\"type\":5,\"request_id\":\"prefix\"}\nbad\n{\"created_at\":%d,\"type\":5,\"request_id\":\"suffix\"}\n", start, start)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "logspool-001.jsonl"), []byte(content), 0600))
	require.NoError(t, model.StartLogWriter())
	require.Eventually(t, func() bool {
		var n uint64
		return db.Raw("SELECT count() FROM logs FINAL WHERE request_id IN ('prefix','suffix')").Row().Scan(&n) == nil && n == 2
	}, 3*time.Second, 10*time.Millisecond)
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
	model.ShutdownLogWriter()
	require.NoError(t, model.StartLogWriter())
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
	_, err = RunBillingIssueForPeriod(t.Context(), period)
	require.ErrorContains(t, err, "gap")
	_, _, err = BuildBillingStatement(t.Context(), period, 1, "blocked", CurrentBillingSnapshot())
	require.ErrorContains(t, err, "gap")
	_, err = StartLogCleanupTask(end)
	require.ErrorContains(t, err, "pending log writes")
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	model.ShutdownLogWriter()
	files, err := filepath.Glob(filepath.Join(dir, "fallback-corrupt-*.bin"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
	require.NoError(t, checkLogCleanup(t.Context(), end))
}

func TestLogCleanupSQLGapScanFailure(t *testing.T) {
	setupBillingTestDB(t)
	bad := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(bad, []byte("blocked"), 0600))
	fallback := t.TempDir()
	t.Setenv("LOG_WRITER_SPOOL_DIR", bad)
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", fallback)
	gap := filepath.Join(fallback, "log-gap-session.pending")
	require.NoError(t, os.WriteFile(gap, []byte("request_id=scan-failure"), 0600))
	period := previousBillingPeriod(time.Now())
	_, target, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	check := func() {
		require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
		_, err := RunBillingIssueForPeriod(t.Context(), period)
		require.ErrorContains(t, err, "gap")
		require.ErrorContains(t, checkLogCleanup(t.Context(), target), "pending log writes")
	}
	require.ErrorContains(t, model.StartLogWriter(), "scan log gaps")
	check()
	require.NoError(t, os.Rename(gap, gap+".resolved"))
	require.ErrorContains(t, model.StartLogWriter(), "scan log gaps")
	check()
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	shutdown := filepath.Join(fallback, "log-gap-shutdown-test.pending")
	require.NoError(t, os.WriteFile(shutdown, []byte("log writer shutdown in progress"), 0600))
	require.NoError(t, model.StartLogWriter())
	check()
	require.NoError(t, os.Rename(shutdown, shutdown+".resolved"))
	require.NoError(t, os.Rename(gap+".resolved", gap))
	require.NoError(t, model.StartLogWriter())
	check()
	require.NoError(t, os.Rename(gap, gap+".resolved"))
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
	require.NoError(t, checkLogCleanup(t.Context(), target))
	_, err = RunBillingIssueForPeriod(t.Context(), period)
	require.NoError(t, err)
}
