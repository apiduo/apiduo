package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedStatementForPurge creates a billing statement with one line and one
// export record. fileMode controls the archive file on disk:
//
//	"file"    – a regular file exists (the normal case)
//	"missing" – no file exists at the export path
//	"dir"     – a non-empty directory sits at the export path so os.Remove fails
func seedStatementForPurge(t *testing.T, db *gorm.DB, period string, userId int, fileMode string) (int, string) {
	t.Helper()
	start, end, boundsErr := BillingPeriodBounds(period)
	require.NoError(t, boundsErr)
	statement := &model.BillingStatement{
		Period: period, UserId: userId, Username: "u", Status: model.BillingStatusIssued,
		PeriodStart: start, PeriodEnd: end, Requests: 1, TotalQuota: 100, TotalAmount: "0.000200",
	}
	require.NoError(t, db.Create(statement).Error)
	require.NoError(t, db.Create(&model.BillingStatementLine{
		StatementId: statement.Id, UserId: userId, CreatedAt: start,
		Type: model.LogTypeConsume, Quota: 100, Amount: "0.000200",
	}).Error)
	objectKey := BillingExportKey(period, statement.Id, userId, BillingProjectionAdmin)
	switch fileMode {
	case "file":
		_, _, err := WriteExportFile(objectKey, func(w io.Writer) error {
			_, writeErr := w.Write([]byte("xlsx"))
			return writeErr
		})
		require.NoError(t, err)
	case "dir":
		path, err := ExportFilePath(objectKey)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(path, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o644))
	case "missing":
		// nothing on disk
	default:
		t.Fatalf("unknown file mode %q", fileMode)
	}
	require.NoError(t, model.UpsertBillingStatementExport(&model.BillingStatementExport{
		StatementId: statement.Id, Projection: string(BillingProjectionAdmin),
		ObjectKey: objectKey, Bytes: 4, Rows: 1, Sha256: "x",
	}))
	return statement.Id, objectKey
}

// The cursor loop issues one extra empty query when the expired statements
// divide evenly by the batch size; counts must not double and the loop must
// terminate for 1..4 statements at batch size 2 (partial, exact, exact+1,
// two exact batches).
func TestPurgeBillingBeforeExactBatchMultiples(t *testing.T) {
	for _, count := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprintf("%d statements", count), func(t *testing.T) {
			db := setupBillingTestDB(t)
			root := t.TempDir()
			t.Setenv(ExportFileDirEnv, root)
			for i := 0; i < count; i++ {
				seedStatementForPurge(t, db, fmt.Sprintf("2026-0%d", i+1), 7+i%2, "file")
			}
			keptID, _ := seedStatementForPurge(t, db, "2026-06", 7, "file")

			result, err := purgeBillingBefore(context.Background(), "2026-06", 2)
			require.NoError(t, err)
			assert.Equal(t, "2026-06", result.Cutoff)
			assert.Equal(t, count, result.Statements)
			assert.EqualValues(t, count, result.Lines)
			assert.Equal(t, count, result.Exports)
			assert.Equal(t, count, result.Files)
			assert.Greater(t, result.Bytes, int64(0))

			var left int64
			require.NoError(t, db.Model(&model.BillingStatement{}).Count(&left).Error)
			assert.EqualValues(t, 1, left, "only the kept statement remains")
			require.NoError(t, db.Model(&model.BillingStatement{}).Where("id = ?", keptID).Count(&left).Error)
			assert.EqualValues(t, 1, left)

			again, err := purgeBillingBefore(context.Background(), "2026-06", 2)
			require.NoError(t, err)
			assert.Zero(t, again.Statements)
			assert.Zero(t, again.Lines)
			assert.Zero(t, again.Exports)
			assert.Zero(t, again.Files)
		})
	}
}

// When a later batch fails to delete, the rows of earlier batches stay gone,
// the failed batch keeps its statement header (so the next run can pick it up,
// because the cursor always restarts at id > 0), and a retry finishes the job
// without recounting earlier work.
func TestPurgeBillingBeforeResumesAfterDeleteFailure(t *testing.T) {
	db := setupBillingTestDB(t)
	t.Setenv(ExportFileDirEnv, t.TempDir())

	var ids []int
	for i, period := range []string{"2026-01", "2026-02", "2026-03"} {
		id, _ := seedStatementForPurge(t, db, period, 7+i, "file")
		ids = append(ids, id)
	}
	keptID, keptKey := seedStatementForPurge(t, db, "2026-06", 7, "file")
	blockedID := ids[2]

	// SQLite trigger makes the export-row delete of the last statement fail.
	require.NoError(t, db.Exec(fmt.Sprintf(`CREATE TRIGGER purge_fail_export
		BEFORE DELETE ON billing_statement_exports
		WHEN OLD.statement_id = %d
		BEGIN SELECT RAISE(ABORT, 'injected delete failure'); END`, blockedID)).Error)

	failed, err := purgeBillingBefore(context.Background(), "2026-06", 2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "injected delete failure")
	assert.Equal(t, 2, failed.Statements, "first batch is committed before the failure")
	assert.EqualValues(t, 2, failed.Lines)
	assert.Equal(t, 2, failed.Exports)
	assert.Equal(t, 2, failed.Files, "only committed batches may remove files")
	blockedPath, err := ExportFilePath(BillingExportKey("2026-03", blockedID, 9, BillingProjectionAdmin))
	require.NoError(t, err)
	require.FileExists(t, blockedPath)

	var left int64
	require.NoError(t, db.Model(&model.BillingStatement{}).Where("period < ?", "2026-06").Count(&left).Error)
	assert.EqualValues(t, 1, left, "failed batch keeps its statement header")
	require.NoError(t, db.Model(&model.BillingStatement{}).Where("id = ?", blockedID).Count(&left).Error)
	assert.EqualValues(t, 1, left)
	require.NoError(t, db.Model(&model.BillingStatementLine{}).Where("statement_id = ?", blockedID).Count(&left).Error)
	assert.EqualValues(t, 1, left, "failed batch keeps its lines")

	require.NoError(t, db.Exec(`DROP TRIGGER purge_fail_export`).Error)

	resumed, err := purgeBillingBefore(context.Background(), "2026-06", 2)
	require.NoError(t, err)
	assert.Equal(t, 1, resumed.Statements)
	assert.EqualValues(t, 1, resumed.Lines)
	assert.Equal(t, 1, resumed.Exports)
	assert.Equal(t, 1, resumed.Files, "retry must remove the retained archive after commit")

	require.NoError(t, db.Model(&model.BillingStatement{}).Where("period < ?", "2026-06").Count(&left).Error)
	assert.Zero(t, left, "retry clears the remaining expired statement")
	require.NoError(t, db.Model(&model.BillingStatement{}).Where("id = ?", keptID).Count(&left).Error)
	assert.EqualValues(t, 1, left, "kept statement untouched")
	keptPath, pathErr := ExportFilePath(keptKey)
	require.NoError(t, pathErr)
	_, statErr := os.Stat(keptPath)
	assert.NoError(t, statErr, "kept archive file must still exist")

	again, err := purgeBillingBefore(context.Background(), "2026-06", 2)
	require.NoError(t, err)
	assert.Zero(t, again.Statements)
}

// Row bookkeeping follows the database (RowsAffected), not the files on disk:
// a missing archive or a remove failure must not stop, or skew, the purge.
func TestPurgeBillingBeforeCountsRowsWhenFilesAreMissingOrUnremovable(t *testing.T) {
	db := setupBillingTestDB(t)
	t.Setenv(ExportFileDirEnv, t.TempDir())

	_, missingKey := seedStatementForPurge(t, db, "2026-01", 7, "missing")
	_, dirKey := seedStatementForPurge(t, db, "2026-02", 8, "dir")
	_, okKey := seedStatementForPurge(t, db, "2026-03", 9, "file")

	result, err := purgeBillingBefore(context.Background(), "2026-06", 10)
	require.NoError(t, err)
	assert.Equal(t, 3, result.Statements)
	assert.EqualValues(t, 3, result.Lines)
	assert.Equal(t, 3, result.Exports)
	assert.Equal(t, 1, result.Files, "only the regular archive file counts")
	assert.Greater(t, result.Bytes, int64(0))

	var left int64
	require.NoError(t, db.Model(&model.BillingStatement{}).Count(&left).Error)
	assert.Zero(t, left, "rows are deleted even when file removal fails")
	require.NoError(t, db.Model(&model.BillingStatementLine{}).Count(&left).Error)
	assert.Zero(t, left)
	require.NoError(t, db.Model(&model.BillingStatementExport{}).Count(&left).Error)
	assert.Zero(t, left)

	missingPath, err := ExportFilePath(missingKey)
	require.NoError(t, err)
	_, statErr := os.Stat(missingPath)
	assert.True(t, os.IsNotExist(statErr), "missing archive stays absent")

	dirPath, err := ExportFilePath(dirKey)
	require.NoError(t, err)
	info, statErr := os.Stat(dirPath)
	require.NoError(t, statErr)
	assert.True(t, info.IsDir(), "unremovable directory is left in place")
	_ = os.RemoveAll(dirPath)

	okPath, err := ExportFilePath(okKey)
	require.NoError(t, err)
	_, statErr = os.Stat(okPath)
	assert.True(t, os.IsNotExist(statErr), "regular archive is removed")
}

// The exported purge path must keep a positive batch size: a zero limit would
// keep reading the same cursor forever.
func TestPurgeBillingBeforeDefaultBatchSizeIsUsable(t *testing.T) {
	db := setupBillingTestDB(t)
	t.Setenv(ExportFileDirEnv, t.TempDir())
	require.Greater(t, billingPurgeBatchSize, 0)

	seedStatementForPurge(t, db, "2026-01", 7, "file")
	result, err := PurgeBillingBefore(context.Background(), "2026-06")
	require.NoError(t, err)
	assert.Equal(t, 1, result.Statements)
	assert.Equal(t, 1, result.Exports)
	assert.Equal(t, 1, result.Files)
}

func TestBillingRetentionPreservesPendingEvidence(t *testing.T) {
	db := setupBillingTestDB(t)
	t.Setenv(ExportFileDirEnv, t.TempDir())
	id, key := seedStatementForPurge(t, db, "2025-10", 1, "file")
	seedStatementForPurge(t, db, "2025-10", 2, "file")
	at, end, err := BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.BillingStatementLine{}).Where("statement_id = ?", id).Update("request_id", "ack").Error)
	eventKey := "task_initial:9"
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, Quota: 100, CreatedAt: at, RequestId: "ack", TaskEventKey: &eventKey}).Error)
	intent := model.TaskBillingLogOutbox{TaskId: 9, CreatedAt: end + 1, EventKey: "task_initial:9", Payload: model.LongText(fmt.Sprintf(`{"initial_request_id":"ack","delta":{"user_id":1,"request_id":"ack","created_at":%d,"type":2,"quota":100}}`, at))}
	require.NoError(t, db.Create(&intent).Error)
	first, err := purgeBillingBefore(t.Context(), "2025-11", 1)
	require.NoError(t, err)
	assert.Equal(t, 1, first.Statements)
	path, err := ExportFilePath(key)
	require.NoError(t, err)
	require.FileExists(t, path)
	n, err := model.CountBillingStatementLines(id)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 5))
	require.NoError(t, db.First(&intent, intent.Id).Error)
	require.Positive(t, intent.DeliveredAt)
	require.NoError(t, db.Model(&model.Log{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
	second, err := purgeBillingBefore(t.Context(), "2025-11", 1)
	require.NoError(t, err)
	assert.Equal(t, 1, second.Statements)
	assert.Equal(t, 1, second.Files)
}
