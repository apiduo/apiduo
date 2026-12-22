package service

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 保留期是「含当月往前数 N 个月」：2026-11 留 6 个月 → 保留 06..11，cutoff=2026-06。
func TestBillingRetentionCutoff(t *testing.T) {
	now := time.Date(2026, 11, 24, 8, 0, 0, 0, time.FixedZone("CST", billingZoneOffset))
	assert.Equal(t, "2026-06", billingRetentionCutoff(now, 6))
	assert.Equal(t, "2026-11", billingRetentionCutoff(now, 1))
	assert.Equal(t, "2026-02", billingRetentionCutoff(now, 10))

	january := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, "2025-08", billingRetentionCutoff(january, 6), "跨年要往前退一年")
}

// 只删完全早于 cutoff 的账期；明细、归档记录与磁盘文件一起删，保留下来的一个都不能动。
func TestPurgeBillingBeforeRemovesOlderPeriodsOnly(t *testing.T) {
	db := setupBillingTestDB(t)
	root := t.TempDir()
	t.Setenv(ExportFileDirEnv, root)

	seed := func(period string) (statement *model.BillingStatement, objectKey string) {
		start, end, boundsErr := BillingPeriodBounds(period)
		require.NoError(t, boundsErr)
		statement = &model.BillingStatement{
			Period: period, UserId: 7, Username: "u7", Status: model.BillingStatusIssued,
			PeriodStart: start, PeriodEnd: end, Requests: 1, TotalQuota: 100, TotalAmount: "0.000200",
		}
		require.NoError(t, db.Create(statement).Error)
		require.NoError(t, db.Create(&model.BillingStatementLine{
			StatementId: statement.Id, UserId: 7, CreatedAt: start,
			Type: model.LogTypeConsume, Quota: 100, Amount: "0.000200",
		}).Error)

		objectKey = BillingExportKey(period, statement.Id, 7, BillingProjectionAdmin)
		_, _, err := WriteExportFile(objectKey, func(w io.Writer) error {
			_, writeErr := w.Write([]byte("xlsx"))
			return writeErr
		})
		require.NoError(t, err)
		require.NoError(t, model.UpsertBillingStatementExport(&model.BillingStatementExport{
			StatementId: statement.Id, Projection: string(BillingProjectionAdmin),
			ObjectKey: objectKey, Bytes: 4, Rows: 1, Sha256: "x",
		}))
		return statement, objectKey
	}

	_, oldKey := seed("2026-05")
	_, keptKey := seed("2026-06") // cutoff 自身要保留

	result, err := PurgeBillingBefore(context.Background(), "2026-06")
	require.NoError(t, err)
	assert.Equal(t, "2026-06", result.Cutoff)
	assert.Equal(t, 1, result.Statements)
	assert.EqualValues(t, 1, result.Lines)
	assert.Equal(t, 1, result.Exports)
	assert.Equal(t, 1, result.Files)
	assert.Greater(t, result.Bytes, int64(0))

	_, found, err := model.FindBillingStatement("2026-05", 7)
	require.NoError(t, err)
	assert.False(t, found, "早于 cutoff 的账单头要删掉")

	oldPath, err := ExportFilePath(oldKey)
	require.NoError(t, err)
	_, statErr := os.Stat(oldPath)
	assert.True(t, os.IsNotExist(statErr), "归档文件要跟着删")

	_, found, err = model.FindBillingStatement("2026-06", 7)
	require.NoError(t, err)
	assert.True(t, found, "cutoff 自身不删")

	keptPath, err := ExportFilePath(keptKey)
	require.NoError(t, err)
	_, statErr = os.Stat(keptPath)
	assert.NoError(t, statErr, "保留期内的文件不能动")

	// 幂等：再跑一次什么都不删。
	again, err := PurgeBillingBefore(context.Background(), "2026-06")
	require.NoError(t, err)
	assert.Zero(t, again.Statements)
}

// 清理按主键游标分批：批大小小于过期账单数时要跨多轮删干净，计数不重不漏，
// 保留期内（cutoff 自身）的账单、明细、导出记录与文件一份都不能动。
func TestPurgeBillingBeforePagesThroughAllBatches(t *testing.T) {
	db := setupBillingTestDB(t)
	root := t.TempDir()
	t.Setenv(ExportFileDirEnv, root)

	seed := func(period string, userId int) string {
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
		_, _, err := WriteExportFile(objectKey, func(w io.Writer) error {
			_, writeErr := w.Write([]byte("xlsx"))
			return writeErr
		})
		require.NoError(t, err)
		require.NoError(t, model.UpsertBillingStatementExport(&model.BillingStatementExport{
			StatementId: statement.Id, Projection: string(BillingProjectionAdmin),
			ObjectKey: objectKey, Bytes: 4, Rows: 1, Sha256: "x",
		}))
		return objectKey
	}

	// 5 份过期账单（3 个账期、2 个用户），批大小 2 → 2 + 2 + 1 三轮；
	// cutoff 自身再放一份，验证分批后仍只删完全早于 cutoff 的账期。
	oldKeys := make([]string, 0, 5)
	for i, period := range []string{"2026-01", "2026-02", "2026-02", "2026-03", "2026-04"} {
		oldKeys = append(oldKeys, seed(period, 7+i%2))
	}
	keptKey := seed("2026-06", 7)

	result, err := purgeBillingBefore(context.Background(), "2026-06", 2)
	require.NoError(t, err)
	assert.Equal(t, "2026-06", result.Cutoff)
	assert.Equal(t, 5, result.Statements)
	assert.EqualValues(t, 5, result.Lines)
	assert.Equal(t, 5, result.Exports)
	assert.Equal(t, 5, result.Files)
	assert.Greater(t, result.Bytes, int64(0))

	var left int64
	require.NoError(t, db.Model(&model.BillingStatement{}).Where("period < ?", "2026-06").Count(&left).Error)
	assert.Zero(t, left, "分批后不能留下过期账单头")
	require.NoError(t, db.Model(&model.BillingStatement{}).Count(&left).Error)
	assert.EqualValues(t, 1, left, "保留期内的账单头还在")
	require.NoError(t, db.Model(&model.BillingStatementLine{}).Count(&left).Error)
	assert.EqualValues(t, 1, left, "只剩保留期账单的那一条明细")
	require.NoError(t, db.Model(&model.BillingStatementExport{}).Count(&left).Error)
	assert.EqualValues(t, 1, left, "只剩保留期账单的那一条导出记录")

	for _, key := range oldKeys {
		path, err := ExportFilePath(key)
		require.NoError(t, err)
		_, statErr := os.Stat(path)
		assert.True(t, os.IsNotExist(statErr), "过期归档文件要删掉: %s", key)
	}
	keptPath, err := ExportFilePath(keptKey)
	require.NoError(t, err)
	_, statErr := os.Stat(keptPath)
	assert.NoError(t, statErr, "保留期内的文件不能动")

	again, err := purgeBillingBefore(context.Background(), "2026-06", 2)
	require.NoError(t, err)
	assert.Zero(t, again.Statements)
}

// 保留期设成 0 表示永久保留，不能有任何删除动作。
func TestPurgeBillingRetentionDisabled(t *testing.T) {
	setupBillingTestDB(t)
	t.Setenv("BILLING_RETENTION_MONTHS", "0")

	result, err := PurgeBillingRetention(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Zero(t, result.Statements)
	assert.Empty(t, result.Cutoff)
}

// 手动补跑与定时出账共用一把锁：同时在跑时第二次启动必须失败。
func TestTryStartBillingIssueIsExclusive(t *testing.T) {
	assert.True(t, TryStartBillingIssue("2026-10"))
	status := BillingIssueStatusSnapshot()
	assert.True(t, status.Running)
	assert.Equal(t, "2026-10", status.Period)

	assert.False(t, TryStartBillingIssue("2026-09"), "已有出账在跑时不能再起一份")

	FinishBillingIssue("2026-10", BillingIssueResult{Period: "2026-10", Issued: 2, Skipped: 1}, nil)
	status = BillingIssueStatusSnapshot()
	assert.False(t, status.Running)
	assert.Equal(t, 2, status.Issued)
	assert.Equal(t, 1, status.Skipped)
	assert.Empty(t, status.Error)
	assert.NotZero(t, status.FinishedAt)

	assert.True(t, TryStartBillingIssue("2026-09"), "上一次跑完可以再起")
	FinishBillingIssue("2026-09", BillingIssueResult{}, os.ErrDeadlineExceeded)
	status = BillingIssueStatusSnapshot()
	assert.False(t, status.Running)
	assert.Equal(t, os.ErrDeadlineExceeded.Error(), status.Error)
}
