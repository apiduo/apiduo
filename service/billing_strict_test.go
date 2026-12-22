package service

import (
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/gorm"
)

func TestBillingStrictClickHouse(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	period := previousBillingPeriod(time.Now())
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	var logs []model.Log
	for i := range 32 {
		logs = append(logs, model.Log{CreatedAt: start + int64(i), UserId: 1 + i%3, Type: model.LogTypeConsume, Quota: 100, RequestId: fmt.Sprint("strict-", i)})
	}
	require.NoError(t, db.Omit("task_event_key").Create(&logs).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	for _, mode := range []string{"leaf", "distinct"} {
		t.Run(mode, func(t *testing.T) {
			target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
			require.NoError(t, err)
			q := target.Query()
			q.Set("max_threads", "1")
			q.Set("max_block_size", "1")
			if mode == "leaf" {
				q.Set("optimize_trivial_count_query", "0")
				q.Set("max_rows_to_read_leaf", "1")
				q.Set("read_overflow_mode_leaf", "break")
			} else {
				q.Set("max_rows_in_distinct", "1")
				q.Set("distinct_overflow_mode", "break")
				q.Set("optimize_distinct_in_order", "0")
			}
			target.RawQuery = q.Encode()
			limited, err := gorm.Open(clickhouse.Open(target.String()), &gorm.Config{})
			require.NoError(t, err)
			conn, err := limited.DB()
			require.NoError(t, err)
			original := model.LOG_DB
			model.LOG_DB = limited
			t.Cleanup(func() { model.LOG_DB = original; conn.Close() })
			_, err = model.ListBillingCandidateUsers(t.Context(), start, end)
			require.ErrorContains(t, err, "code:")
			_, err = StartLogCleanupTask(end)
			require.ErrorContains(t, err, "code:")
			if mode == "leaf" {
				_, _, err := BuildBillingStatement(t.Context(), period, 1, "strict", CurrentBillingSnapshot())
				require.ErrorContains(t, err, "code: 158")
				_, err = LoadDraftBillingReport(t.Context(), period, 1, "strict", CurrentBillingSnapshot(), BillingProjectionCustomer)
				require.ErrorContains(t, err, "code: 158")
				_, err = model.CountUserLogsForBilling(t.Context(), 1, start, end)
				require.ErrorContains(t, err, "code: 158")
				_, err = EstimateLogCleanup(t.Context(), start+16)
				require.ErrorContains(t, err, "code: 158")
			}
			var n int64
			require.NoError(t, model.DB.Model(&model.BillingStatement{}).Count(&n).Error)
			require.Zero(t, n)
		})
	}
	head, created, err := BuildBillingStatement(t.Context(), period, 1, "strict", CurrentBillingSnapshot())
	require.NoError(t, err)
	require.True(t, created)
	require.EqualValues(t, 1100, head.TotalQuota)
}

func TestBillingReadyClickHouseSessionFilters(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	initBillingClickHouseLogs(t, name)
	period := previousBillingPeriod(time.Now())
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	require.NoError(t, db.Omit("task_event_key").Create(&model.Log{CreatedAt: start, UserId: 41, Type: model.LogTypeConsume, Quota: 100, RequestId: "hidden"}).Error)
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	q := target.Query()
	q.Set("additional_table_filters", "{'logs':'quota < 10'}")
	target.RawQuery = q.Encode()
	t.Setenv("LOG_SQL_DSN", target.String())
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	for _, master := range []bool{true, false} {
		common.IsMasterNode = master
		require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "additional_table_filters")
		var visible uint64
		require.NoError(t, model.LOG_DB.Raw("SELECT count() FROM logs FINAL").Row().Scan(&visible))
		require.Zero(t, visible)
		_, err = RunBillingIssueForPeriod(t.Context(), period)
		require.ErrorContains(t, err, "additional_table_filters")
		_, _, err = BuildBillingStatement(t.Context(), period, 41, "hidden", CurrentBillingSnapshot())
		require.ErrorContains(t, err, "additional_table_filters")
		_, err = EstimateLogCleanup(t.Context(), end)
		require.ErrorContains(t, err, "additional_table_filters")
		_, err = StartLogCleanupTask(end)
		require.ErrorContains(t, err, "additional_table_filters")
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.BillingStatement{}).Count(&count).Error)
	require.Zero(t, count)
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
}

func TestBillingStrictSessionLimitOffset(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	t.Setenv(ExportFileDirEnv, t.TempDir())
	period := previousBillingPeriod(time.Now())
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	for i := range 3 {
		require.NoError(t, db.Omit("task_event_key").Create(&model.Log{UserId: i + 1, Type: model.LogTypeConsume, CreatedAt: start + int64(i), Quota: 10, RequestId: fmt.Sprint("event-", i)}).Error)
	}
	limitedURL, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	query := limitedURL.Query()
	query.Set("limit", "1")
	query.Set("offset", "1")
	limitedURL.RawQuery = query.Encode()
	limited, err := gorm.Open(clickhouse.New(clickhouse.Config{DSN: limitedURL.String(), SkipInitializeWithVersion: true}), &gorm.Config{})
	require.NoError(t, err)
	pool, err := limited.DB()
	require.NoError(t, err)
	old := model.LOG_DB
	model.LOG_DB = limited
	t.Cleanup(func() { model.LOG_DB = old; pool.Close() })
	var truncated []int
	require.NoError(t, limited.Raw("SELECT DISTINCT user_id FROM logs FINAL ORDER BY user_id").Scan(&truncated).Error)
	require.Equal(t, []int{2}, truncated)
	require.NoError(t, model.VerifyBillingLogVisibility(t.Context()))
	users, err := model.ListBillingCandidateUsers(t.Context(), start, end)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{1, 2, 3}, users)
	_, _, err = BuildBillingStatement(t.Context(), period, 2, "visible", CurrentBillingSnapshot())
	require.NoError(t, err)
	_, err = StartLogCleanupTask(end)
	require.ErrorContains(t, err, period)
	require.Zero(t, countSystemTasks(t, model.SystemTaskTypeLogCleanup))
	result, err := RunBillingIssueForPeriod(t.Context(), period)
	require.NoError(t, err)
	require.Equal(t, 2, result.Issued)
	require.Equal(t, 1, result.Skipped)
	require.Zero(t, result.Failed)
	require.NoError(t, checkLogCleanup(t.Context(), end))
}

func TestBillingClickHouseBillableSources(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	testBillableSources(t, db)
}
