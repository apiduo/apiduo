package service

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 出账测试用内存 SQLite，把主库与日志库都指向它：账单查询跨两边，
// 分开测反而漏掉「lines 写进去了、statement 没更新」这类问题。
func setupBillingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:billing-%d?mode=memory&cache=shared", time.Now().UnixNano())),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)

	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
	})

	require.NoError(t, db.AutoMigrate(
		&model.Log{},
		&model.TaskBillingLogOutbox{},
		&model.BillingCompletionReceipt{}, &model.BillingStatement{},
		&model.BillingStatementLine{},
		&model.BillingStatementExport{},
	))
	return db
}

func seedBillingLog(t *testing.T, db *gorm.DB, log model.Log) {
	t.Helper()
	require.NoError(t, db.Create(&log).Error)
}

// 账期边界按东八区算：9 月 30 日 23:59 属于 9 月，10 月 1 日 00:00 属于 10 月。
func TestBillingPeriodBounds(t *testing.T) {
	start, end, err := BillingPeriodBounds("2026-10")
	require.NoError(t, err)

	assert.Equal(t, "2026-10-01T00:00:00+08:00", time.Unix(start, 0).In(time.FixedZone("CST", 8*3600)).Format(time.RFC3339))
	assert.Equal(t, "2026-11-01T00:00:00+08:00", time.Unix(end, 0).In(time.FixedZone("CST", 8*3600)).Format(time.RFC3339))
	assert.EqualValues(t, 31*24*3600, end-start)

	_, _, err = BillingPeriodBounds("2026-13")
	assert.Error(t, err, "month 13 must be rejected")
	_, _, err = BillingPeriodBounds("2026/10")
	assert.Error(t, err)
}

func TestBuildBillingStatementFoldsLogs(t *testing.T) {
	db := setupBillingTestDB(t)
	start, _, err := BillingPeriodBounds("2026-10")
	require.NoError(t, err)

	seedBillingLog(t, db, model.Log{
		UserId: 1, Username: "alice", CreatedAt: start + 3600,
		Type: model.LogTypeConsume, ModelName: "claude-sonnet-4.5",
		Group: "vip", TokenName: "sk-alice", RequestId: "a-1",
		Quota: 100000, PromptTokens: 1000, CompletionTokens: 500,
		Other: `{"cache_tokens":200,"cache_write_tokens":100}`,
	})
	seedBillingLog(t, db, model.Log{
		UserId: 1, Username: "alice", CreatedAt: start + 7200,
		Type: model.LogTypeRefund, ModelName: "seedance-1.0-pro",
		Group: "vip", RequestId: "a-2", Quota: 20000,
		Other: `{"task_id":"task-9"}`,
	})
	seedBillingLog(t, db, model.Log{
		UserId: 1, Username: "alice", CreatedAt: start + 9000,
		Type: model.LogTypeError, ModelName: "gpt-5.1",
		Group: "vip", RequestId: "a-3", Quota: 9999999,
	})
	// 别的用户、别的月份都不该进来
	seedBillingLog(t, db, model.Log{UserId: 2, CreatedAt: start + 60, Type: model.LogTypeConsume, Quota: 999999})
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start - 60, Type: model.LogTypeConsume, Quota: 888888})

	snapshot := BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"}
	statement, created, err := BuildBillingStatement(context.Background(), "2026-10", 1, "alice", snapshot)
	require.NoError(t, err)
	require.True(t, created)

	assert.Equal(t, model.BillingStatusIssued, statement.Status)
	assert.Equal(t, 2, statement.Requests, "consume + error")
	assert.Equal(t, 1, statement.Errors)
	assert.Equal(t, 1, statement.Refunds)
	assert.EqualValues(t, 80000, statement.TotalQuota, "refund is subtracted, not added")
	assert.Equal(t, "1.168000", statement.TotalAmount)
	assert.InDelta(t, 7.3, statement.SettleRate, 1e-9)

	lines, err := model.ListBillingStatementLines(statement.Id, model.BillingLineFilter{}, 0, 50)
	require.NoError(t, err)
	require.Len(t, lines, 3)

	// 时间正序：消费 → 退款 → 错误
	assert.Equal(t, "a-1", lines[0].RequestId)
	assert.Equal(t, 1000, lines[0].InputTokens, "账单直接取日志 prompt_tokens，不做减法")
	assert.Equal(t, 200, lines[0].CacheReadTokens)
	assert.Equal(t, 100, lines[0].CacheWriteTokens)
	assert.Equal(t, "1.460000", lines[0].Amount, "100000 quota = 0.2 USD = 1.46 CNY")

	assert.Equal(t, "a-2", lines[1].RequestId)
	assert.EqualValues(t, -20000, lines[1].Quota, "refunds are stored signed")
	assert.Equal(t, "-0.292000", lines[1].Amount)
	assert.Equal(t, "task-9", lines[1].TaskId)

	assert.Equal(t, "a-3", lines[2].RequestId)
	assert.EqualValues(t, 0, lines[2].Quota)
	assert.Equal(t, "0.000000", lines[2].Amount)
}

func TestBuildBillingStatementIsIdempotent(t *testing.T) {
	db := setupBillingTestDB(t)
	start, _, err := BillingPeriodBounds("2026-10")
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{
		UserId: 1, CreatedAt: start + 60, Type: model.LogTypeConsume,
		ModelName: "gpt-5.1", Quota: 1000,
	})

	snapshot := BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"}
	first, created, err := BuildBillingStatement(context.Background(), "2026-10", 1, "alice", snapshot)
	require.NoError(t, err)
	require.True(t, created)

	second, created, err := BuildBillingStatement(context.Background(), "2026-10", 1, "alice", snapshot)
	require.NoError(t, err)
	assert.False(t, created, "a second run must not produce a second statement")
	assert.Equal(t, first.Id, second.Id)
	assert.Equal(t, first.TotalAmount, second.TotalAmount)

	total, err := model.CountBillingStatementLines(first.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total, "rerunning must not duplicate lines")
}

func TestBuildBillingStatementChoosesSnapshotOnce(t *testing.T) {
	db := setupBillingTestDB(t)
	start, _, err := BillingPeriodBounds("2026-10")
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{
		UserId: 1, CreatedAt: start + 60, Type: model.LogTypeConsume,
		ModelName: "gpt-5.1", Quota: 500000,
	})

	// 出账时汇率是 7.3，之后管理员改成 9.0，历史账单不能跟着变。
	previousRate := operation_setting.USDExchangeRate
	t.Cleanup(func() { operation_setting.USDExchangeRate = previousRate })
	operation_setting.USDExchangeRate = 7.3
	// 这个用例测的是「快照不随后续改动漂移」，所以显式站在 CNY 展示口径上；
	// 默认的 USD 口径由 TestCurrentBillingSnapshotFollowsDisplayType 覆盖。
	settings := operation_setting.GetGeneralSetting()
	previousDisplayType := settings.QuotaDisplayType
	t.Cleanup(func() { settings.QuotaDisplayType = previousDisplayType })
	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY

	statement, _, err := BuildBillingStatement(context.Background(), "2026-10", 1, "alice", CurrentBillingSnapshot())
	require.NoError(t, err)
	assert.Equal(t, "7.300000", statement.TotalAmount)

	operation_setting.USDExchangeRate = 9.0
	reloaded, err := model.GetBillingStatement("2026-10", 1)
	require.NoError(t, err)
	assert.Equal(t, "7.300000", reloaded.TotalAmount, "the statement keeps its own snapshot")
	assert.InDelta(t, 7.3, reloaded.SettleRate, 1e-9)
}

// 账单金额是「日志里那些金额的合计」，而日志金额由展示类型决定。
// 出账若固定乘 USDExchangeRate，USD 站点的账单会比日志大 7.3 倍。
func TestCurrentBillingSnapshotFollowsDisplayType(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousType := settings.QuotaDisplayType
	previousRate := operation_setting.USDExchangeRate
	t.Cleanup(func() {
		settings.QuotaDisplayType = previousType
		operation_setting.USDExchangeRate = previousRate
	})
	operation_setting.USDExchangeRate = 7.3
	previousQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	common.QuotaPerUnit = 500000

	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	snapshot := CurrentBillingSnapshot()
	assert.Equal(t, "USD", snapshot.Currency)
	assert.InDelta(t, 1.0, snapshot.SettleRate, 1e-9)
	assert.Equal(t, "1.000000", snapshot.AmountOf(500000))

	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	snapshot = CurrentBillingSnapshot()
	assert.Equal(t, "CNY", snapshot.Currency)
	assert.InDelta(t, 7.3, snapshot.SettleRate, 1e-9)
	assert.Equal(t, "7.300000", snapshot.AmountOf(500000))

	// TOKENS 只改控制台展示，账单仍按美元额度结算。
	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	snapshot = CurrentBillingSnapshot()
	assert.Equal(t, "USD", snapshot.Currency)
	assert.Equal(t, "1.000000", snapshot.AmountOf(500000))
}

func TestCurrentBillingPeriodUsesShanghai(t *testing.T) {
	// UTC 9 月 30 日 16:30 = 东八区 10 月 1 日 00:30
	utc := time.Date(2026, 9, 30, 16, 30, 0, 0, time.UTC)
	assert.Equal(t, "2026-10", CurrentBillingPeriod(utc))
	assert.Equal(t, "2026-09", CurrentBillingPeriod(utc.Add(-time.Hour)))
}

func TestBuildBillingStatementRejectsBadPeriod(t *testing.T) {
	setupBillingTestDB(t)
	_, _, err := BuildBillingStatement(context.Background(), "2026-1", 1, "alice", BillingSnapshot{QuotaPerUnit: 500000})
	require.Error(t, err)

	_ = common.QuotaPerUnit
}

// 业务逻辑在 SQLite 上跑得快，但 SQLite 证明不了 MySQL 的唯一索引、varchar 长度
// 与批量插入行为。这里用同一个用例跑多个库：没有 DSN 就跳过，不假装验证过。
func TestBuildBillingStatementDatabaseMatrix(t *testing.T) {
	cases := []struct {
		name   string
		env    string
		driver string
	}{
		{"sqlite", "", "sqlite"},
		{"mysql", "BILLING_TEST_MYSQL_DSN", "mysql"},
		{"postgres", "BILLING_TEST_POSTGRES_DSN", "postgres"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}

			var dialector gorm.Dialector
			switch tc.driver {
			case "mysql":
				dialector = mysql.Open(dsn)
			case "postgres":
				dialector = postgres.Open(dsn)
			default:
				dialector = sqlite.Open(fmt.Sprintf("file:matrix-%d?mode=memory&cache=shared", time.Now().UnixNano()))
			}

			db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)

			previousDB, previousLogDB := model.DB, model.LOG_DB
			previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
			model.DB, model.LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(tc.driver), common.DatabaseType(tc.driver))
			t.Cleanup(func() {
				model.DB, model.LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousMain, previousLog)
			})

			versionSQL := "SELECT version()"
			if tc.driver == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("billing database: %s %s", tc.driver, version)

			// 每次从空表开始，避免上一轮残留撞唯一键
			require.NoError(t, db.Migrator().DropTable(
				&model.Log{},
				&model.BillingStatementLine{},
				&model.BillingStatementExport{},
				&model.BillingCompletionReceipt{}, &model.BillingStatement{},
			))
			require.NoError(t, db.AutoMigrate(
				&model.TaskBillingLogOutbox{},
				&model.Log{},
				&model.BillingCompletionReceipt{}, &model.BillingStatement{},
				&model.BillingStatementLine{},
				&model.BillingStatementExport{},
			))

			t.Run("billable sources", func(t *testing.T) { testBillableSources(t, db) })
			start, _, err := BillingPeriodBounds("2026-10")
			require.NoError(t, err)
			seedBillingLog(t, db, model.Log{
				UserId: 7, Username: "matrix", CreatedAt: start + 60,
				Type: model.LogTypeConsume, ModelName: "gpt-5.1", Group: "vip",
				TokenName: "sk-m", RequestId: "m-1", Quota: 250000,
				PromptTokens: 800, CompletionTokens: 200,
				Other: `{"cache_tokens":300,"cache_write_tokens":100}`,
			})
			seedBillingLog(t, db, model.Log{
				UserId: 7, Username: "matrix", CreatedAt: start + 120,
				Type: model.LogTypeRefund, ModelName: "gpt-5.1", Group: "vip",
				RequestId: "m-2", Quota: 50000,
			})

			statement, created, err := BuildBillingStatement(context.Background(), "2026-10", 7, "matrix",
				BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"})
			require.NoError(t, err)
			require.True(t, created)
			assert.EqualValues(t, 200000, statement.TotalQuota)
			assert.Equal(t, "2.920000", statement.TotalAmount)

			lines, err := model.ListBillingStatementLines(statement.Id, model.BillingLineFilter{}, 0, 10)
			require.NoError(t, err)
			require.Len(t, lines, 2)
			assert.Equal(t, 800, lines[0].InputTokens, "上游口径的 prompt_tokens 原值")
			assert.EqualValues(t, -50000, lines[1].Quota)

			// 唯一键必须真的挡住第二次出账
			_, created, err = BuildBillingStatement(context.Background(), "2026-10", 7, "matrix",
				BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"})
			require.NoError(t, err)
			assert.False(t, created)

			// 使用尚未出账的月份，确保管理员汇总从日志读取。
			verifyBillingErrorQuota(t, "2026-11")
		})
	}
}

// 同一组断言覆盖 SQL 日志库和带重放副本的 ClickHouse 日志库。
func verifyBillingErrorQuota(t *testing.T, period string) {
	t.Helper()
	ctx := t.Context()
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	logs := []model.Log{
		{UserId: 7, CreatedAt: start + 60, ModelName: "m", Group: "vip", Type: model.LogTypeConsume, RequestId: "req-1", Quota: 100000},
		{UserId: 7, CreatedAt: start + 60, ModelName: "m", Group: "vip", Type: model.LogTypeRefund, RequestId: "req-2", Quota: 20000},
		{UserId: 7, CreatedAt: start + 60, ModelName: "m", Group: "vip", Type: model.LogTypeError, RequestId: "req-3", Quota: 9999999},
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		logDB := model.LOG_DB
		var database string
		require.NoError(t, logDB.Raw("SELECT currentDatabase()").Scan(&database).Error)
		require.Regexp(t, "^newapi_billing_[0-9]+$", database)
		table := database + ".logs"
		require.NoError(t, logDB.Exec("SYSTEM STOP MERGES "+table).Error)
		t.Cleanup(func() { assert.NoError(t, logDB.Exec("SYSTEM START MERGES "+table).Error) })

		// optimize_on_insert 会折叠同批副本，重放必须单独 INSERT。
		for range 2 {
			batch := append([]model.Log(nil), logs...)
			require.NoError(t, logDB.Omit("task_event_key").Create(&batch).Error)
		}
		var physical, logical uint64
		require.NoError(t, model.LOG_DB.Raw("SELECT count() FROM logs").Scan(&physical).Error)
		require.EqualValues(t, 6, physical)
		require.NoError(t, model.LOG_DB.Raw("SELECT count() FROM logs FINAL").Scan(&logical).Error)
		require.EqualValues(t, 3, logical)
	} else {
		require.NoError(t, model.LOG_DB.Create(&logs).Error)
	}

	wantSummary := []model.BillingSummaryRow{{
		ModelName: "m", UseGroup: "vip", Requests: 1, Errors: 1, Refunds: 1, Quota: 80000,
	}}
	summary, err := model.SummarizeUserLogsForBilling(ctx, 7, start, end)
	require.NoError(t, err)
	assert.Equal(t, wantSummary, summary)
	users, err := model.SummarizeUserLogsByUser(ctx, start, end)
	require.NoError(t, err)
	assert.Equal(t, []model.BillingUserTotal{{UserId: 7, Requests: 1, Errors: 1, Refunds: 1, Quota: 80000}}, users)
	count, err := model.CountUserLogsForBilling(ctx, 7, start, end)
	require.NoError(t, err)
	assert.EqualValues(t, 3, count)
	hasUsage, err := model.BillingUserHasUsage(ctx, 7, start, end)
	require.NoError(t, err)
	assert.True(t, hasUsage)
	candidates, err := model.ListBillingCandidateUsers(ctx, start, end)
	require.NoError(t, err)
	assert.Equal(t, []int{7}, candidates)

	var cursor model.BillingLineCursor
	var paged, streamed []string
	for _, size := range []int{2, 1, 0} {
		page, err := model.ListUserLogsForBilling(ctx, 7, start, end, model.BillingLineFilter{}, cursor, 2)
		require.NoError(t, err)
		require.Len(t, page, size)
		for _, log := range page {
			paged = append(paged, log.RequestId)
			cursor = model.BillingLineCursorFromLog(log)
		}
	}
	wantIDs := []string{"req-1", "req-2", "req-3"}
	assert.Equal(t, wantIDs, paged)
	require.NoError(t, model.StreamUserLogsForBilling(ctx, 7, start, end, model.BillingLineFilter{}, func(log *model.Log) error {
		streamed = append(streamed, log.RequestId)
		return nil
	}))
	assert.Equal(t, wantIDs, streamed)

	admin, live, err := LoadBillingUserSummaries(ctx, period, "")
	require.NoError(t, err)
	require.True(t, live)
	require.Len(t, admin, 1)
	assert.Equal(t, 7, admin[0].UserId)
	assert.EqualValues(t, 80000, admin[0].Quota)
	assert.Equal(t, 2, admin[0].Requests)
	assert.Equal(t, 1, admin[0].Errors)
	assert.Equal(t, 1, admin[0].Refunds)

	snapshot := BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"}
	draft, err := LoadDraftBillingReport(ctx, period, 7, "matrix", snapshot, BillingProjectionAdmin)
	require.NoError(t, err)
	require.True(t, draft.IsDraft)
	assert.Equal(t, wantSummary, draft.Summary)
	assert.EqualValues(t, 80000, draft.Statement.TotalQuota)
	assert.Equal(t, "1.168000", draft.Statement.TotalAmount)
	lines, next, err := LoadBillingLinesPage(ctx, draft, model.BillingLineFilter{}, model.BillingLineCursor{}, 3)
	require.NoError(t, err)
	assert.False(t, next.Valid)
	require.Len(t, lines, 3)
	assert.Equal(t, "req-3", lines[2].RequestId)
	assert.Zero(t, lines[2].Quota)
	assert.Equal(t, "0.000000", lines[2].Amount)
	assertBillingErrorQuotaXLSX(t, draft)

	statement, created, err := BuildBillingStatement(ctx, period, 7, "matrix", snapshot)
	require.NoError(t, err)
	require.True(t, created)
	assert.EqualValues(t, 80000, statement.TotalQuota)
	assert.Equal(t, "1.168000", statement.TotalAmount)
	assert.Equal(t, 2, statement.Requests)
	assert.Equal(t, 1, statement.Errors)
	assert.Equal(t, 1, statement.Refunds)
	lines, err = model.ListBillingStatementLines(statement.Id, model.BillingLineFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, lines, 3)
	assert.Equal(t, "req-3", lines[2].RequestId)
	assert.Equal(t, model.LogTypeError, lines[2].Type)
	assert.Zero(t, lines[2].Quota)
	assert.Equal(t, "0.000000", lines[2].Amount)
	summary, err = model.SummarizeBillingStatementLines(statement.Id)
	require.NoError(t, err)
	assert.Equal(t, wantSummary, summary)

	// 模拟旧版出账留下的非零失败行，汇总与导出仍应与账单头一致。
	updated := model.DB.Model(lines[2]).Updates(map[string]any{"quota": 9999999, "amount": "145.999985"})
	require.NoError(t, updated.Error)
	require.EqualValues(t, 1, updated.RowsAffected)
	issued, err := LoadIssuedBillingReport(ctx, statement, BillingProjectionAdmin)
	require.NoError(t, err)
	assert.Equal(t, wantSummary, issued.Summary)
	page, next, err := LoadBillingLinesPage(ctx, issued, model.BillingLineFilter{}, model.BillingLineCursor{}, 10)
	require.NoError(t, err)
	assert.False(t, next.Valid)
	require.Len(t, page, 3)
	assert.Equal(t, "req-1", page[0].RequestId)
	assert.EqualValues(t, 100000, page[0].Quota)
	assert.Equal(t, "1.460000", page[0].Amount)
	assert.Equal(t, "req-2", page[1].RequestId)
	assert.EqualValues(t, -20000, page[1].Quota)
	assert.Equal(t, "-0.292000", page[1].Amount)
	assert.Equal(t, "req-3", page[2].RequestId)
	assert.Equal(t, model.LogTypeError, page[2].Type)
	assert.Zero(t, page[2].Quota)
	assert.Equal(t, "0.000000", page[2].Amount)
	var streamedLines []*model.BillingStatementLine
	require.NoError(t, issued.Lines(func(line *model.BillingStatementLine) error {
		streamedLines = append(streamedLines, line)
		return nil
	}))
	assert.Equal(t, page, streamedLines)
	assertBillingErrorQuotaXLSX(t, issued)
	frozen, err := model.ListBillingStatementLines(statement.Id, model.BillingLineFilter{RequestId: "req-3"}, 0, 1)
	require.NoError(t, err)
	require.Len(t, frozen, 1)
	assert.EqualValues(t, 9999999, frozen[0].Quota)
	assert.Equal(t, "145.999985", frozen[0].Amount)
}

func TestBillingIncompletePeriodAndPendingEvents(t *testing.T) {
	db := setupBillingTestDB(t)
	t.Setenv(ExportFileDirEnv, t.TempDir())
	now := time.Now()
	for _, p := range []string{CurrentBillingPeriod(now), CurrentBillingPeriod(now.AddDate(0, 2, 0))} {
		_, err := RunBillingIssueForPeriod(t.Context(), p)
		require.ErrorContains(t, err, "period ends")
		_, created, err := BuildBillingStatement(t.Context(), p, 3, "user", CurrentBillingSnapshot())
		require.ErrorContains(t, err, "period ends")
		assert.False(t, created)
	}
	period := previousBillingPeriod(now)
	start, end, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{UserId: 3, CreatedAt: end - 1, Type: model.LogTypeConsume, Quota: 10})
	for i, ts := range [][2]int64{{start, end}, {end, end - 1}, {start - 1, end}} {
		payload := fmt.Sprintf(`{"delta":{"created_at":%d},"fallback":{"created_at":%d}}`, ts[0], ts[1])
		require.NoError(t, db.Create(&model.TaskBillingLogOutbox{EventKey: fmt.Sprint(i), CreatedAt: now.Unix(), Payload: model.LongText(payload)}).Error)
	}
	_, err = RunBillingIssueForPeriod(t.Context(), period)
	require.ErrorContains(t, err, "2 undelivered")
	var count int64
	require.NoError(t, db.Model(&model.BillingStatement{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&model.TaskBillingLogOutbox{}).Where("event_key IN ?", []string{"0", "1"}).Update("delivered_at", now.Unix()).Error)
	result, err := RunBillingIssueForPeriod(t.Context(), period)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Issued)
}

func TestBillingBuildingRecoveryAndPartialSummaries(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	for id := 1; id <= 2; id++ {
		seedBillingLog(t, db, model.Log{UserId: id, CreatedAt: start, Type: model.LogTypeConsume, Quota: 100 / id, RequestId: "live"})
	}
	head := model.BillingStatement{Period: period, UserId: 1, Status: model.BillingStatusBuilding, TotalQuota: 888, Refunds: 9}
	require.NoError(t, db.Create(&head).Error)
	require.NoError(t, db.Create(&model.BillingStatementLine{StatementId: head.Id, RequestId: "partial"}).Error)
	snap := CurrentBillingSnapshot()
	partial := &BillingReport{Statement: &head}
	_, err = GenerateBillingExport(t.Context(), partial)
	require.Error(t, err)
	_, _, err = LoadBillingLinesPage(t.Context(), partial, model.BillingLineFilter{}, model.BillingLineCursor{}, 10)
	require.Error(t, err)
	report, err := LoadBillingReport(t.Context(), period, 1, "alice", snap, BillingProjectionCustomer)
	require.NoError(t, err)
	require.True(t, report.IsDraft)
	assert.EqualValues(t, 100, report.Statement.TotalQuota)
	lines, _, err := LoadBillingLinesPage(t.Context(), report, model.BillingLineFilter{}, model.BillingLineCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	assert.Equal(t, "live", lines[0].RequestId)
	summaries, draft, err := LoadBillingUserSummaries(t.Context(), period, "")
	require.NoError(t, err)
	require.True(t, draft)
	require.Len(t, summaries, 2)
	assert.False(t, summaries[0].IsIssued)
	for i := range 2 {
		statement, created, err := BuildBillingStatement(t.Context(), period, 1, "alice", snap)
		require.NoError(t, err)
		assert.Equal(t, i == 0, created)
		assert.Equal(t, head.Id, statement.Id)
		assert.Equal(t, model.BillingStatusIssued, statement.Status)
		assert.Equal(t, "alice", statement.Username)
		assert.Zero(t, statement.Refunds)
		assert.EqualValues(t, 100, statement.TotalQuota)
		count, err := model.CountBillingStatementLines(head.Id)
		require.NoError(t, err)
		assert.EqualValues(t, 1, count)
		lines, err := model.ListBillingStatementLines(head.Id, model.BillingLineFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, lines, 1)
		assert.Equal(t, "live", lines[0].RequestId)
	}
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start + 1, Type: model.LogTypeConsume, Quota: 777})
	summaries, draft, isPartial, err := LoadBillingUserSummariesWithStatus(t.Context(), period, "")
	require.True(t, isPartial)
	require.NoError(t, err)
	require.False(t, draft)
	require.Len(t, summaries, 2)
	assert.True(t, summaries[0].IsIssued)
	assert.EqualValues(t, 100, summaries[0].Quota)
	assert.False(t, summaries[1].IsIssued)
	assert.EqualValues(t, 50, summaries[1].Quota)
}

func TestBuildBillingStatementPublicationFailure(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start, Type: model.LogTypeConsume, Quota: 42})
	require.NoError(t, db.Exec("CREATE TRIGGER fail_publish BEFORE UPDATE ON billing_statements WHEN NEW.status = 'issued' BEGIN SELECT RAISE(ABORT, 'publish failed'); END").Error)
	_, created, err := BuildBillingStatement(t.Context(), period, 1, "alice", CurrentBillingSnapshot())
	require.ErrorContains(t, err, "publish failed")
	assert.False(t, created)
	for _, table := range []any{&model.BillingStatement{}, &model.BillingStatementLine{}} {
		var n int64
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.Zero(t, n)
	}
}

func TestBuildBillingStatementMissingLineAndCleanupFailure(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	for _, id := range []string{"first", "missing"} {
		seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start, Type: model.LogTypeConsume, Quota: 25, RequestId: id})
	}
	require.NoError(t, db.Exec("CREATE TRIGGER skip_line BEFORE INSERT ON billing_statement_lines WHEN NEW.request_id = 'missing' BEGIN SELECT RAISE(IGNORE); END").Error)
	require.NoError(t, db.Exec("CREATE TRIGGER keep_lines BEFORE DELETE ON billing_statement_lines BEGIN SELECT RAISE(ABORT, 'cannot clean'); END").Error)
	_, created, err := BuildBillingStatement(t.Context(), period, 1, "alice", CurrentBillingSnapshot())
	require.ErrorContains(t, err, "has 1 lines, expected 2")
	assert.False(t, created)
	head, err := model.GetBillingStatement(period, 1)
	require.NoError(t, err)
	require.Equal(t, model.BillingStatusBuilding, head.Status)
	_, created, err = BuildBillingStatement(t.Context(), period, 1, "alice", CurrentBillingSnapshot())
	require.ErrorContains(t, err, "cannot clean")
	assert.False(t, created)
	require.NoError(t, db.Exec("DROP TRIGGER skip_line").Error)
	require.NoError(t, db.Exec("DROP TRIGGER keep_lines").Error)
	published, created, err := BuildBillingStatement(t.Context(), period, 1, "alice", CurrentBillingSnapshot())
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, head.Id, published.Id)
	assert.Equal(t, model.BillingStatusIssued, published.Status)
	assert.Equal(t, 2, published.Requests)
	assert.EqualValues(t, 50, published.TotalQuota)
}

func TestBillingUserSummariesWhenLogsUnavailable(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	require.NoError(t, db.Create(&model.BillingStatement{UserId: 8, Period: period, Status: model.BillingStatusPaid, TotalQuota: 34}).Error)
	_, draft, partial, err := LoadBillingUserSummariesWithStatus(t.Context(), period, "")
	require.NoError(t, err)
	assert.False(t, draft)
	assert.False(t, partial)
	require.NoError(t, db.Migrator().RenameTable("logs", "unavailable"))
	rows, draft, partial, err := LoadBillingUserSummariesWithStatus(t.Context(), period, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.False(t, draft)
	assert.True(t, partial)
	assert.EqualValues(t, 34, rows[0].Quota)
	_, _, _, err = LoadBillingUserSummariesWithStatus(t.Context(), CurrentBillingPeriod(time.Now()), "")
	require.Error(t, err)
}

func TestBuildBillingStatementRejectsQuotaMismatch(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	seedBillingLog(t, db, model.Log{UserId: 1, CreatedAt: start, Type: model.LogTypeRefund, Quota: 20})
	require.NoError(t, db.Exec("CREATE TRIGGER corrupt_line AFTER INSERT ON billing_statement_lines BEGIN UPDATE billing_statement_lines SET quota=0 WHERE id=NEW.id; END").Error)
	_, created, err := BuildBillingStatement(t.Context(), period, 1, "test", CurrentBillingSnapshot())
	require.ErrorContains(t, err, "quota mismatch")
	assert.False(t, created)
	_, found, err := model.FindBillingStatement(period, 1)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestBuildBillingStatementSharedSingleConnection(t *testing.T) {
	db := setupBillingTestDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	const n = 2107
	start, _, err := BillingPeriodBounds("2025-11")
	require.NoError(t, err)
	rows := make([]model.Log, n)
	for i := range rows {
		rows[i] = model.Log{UserId: 21, CreatedAt: start + int64(i/1200), RequestId: "same-second", Type: model.LogTypeConsume, Quota: 3}
	}
	require.NoError(t, db.CreateInBatches(rows, 100).Error)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	head, created, err := BuildBillingStatement(ctx, "2025-11", 21, "single", CurrentBillingSnapshot())
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, n, head.Requests)
	assert.EqualValues(t, n*3, head.TotalQuota)
	count, err := model.CountBillingStatementLines(head.Id)
	require.NoError(t, err)
	assert.EqualValues(t, n, count)
}

func testBillableSources(t *testing.T, db *gorm.DB) {
	const period = "2025-09"
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	for _, tc := range []struct{ id, kind int }{{910, 0}, {911, model.LogTypeError}, {912, model.LogTypeRefund}} {
		if tc.kind != 0 {
			row := model.Log{UserId: tc.id, CreatedAt: start + 1, Type: tc.kind, Quota: 33, RequestId: fmt.Sprint(tc.id)}
			require.NoError(t, db.Omit("task_event_key").Create(&row).Error)
		}
		head, created, err := BuildBillingStatement(t.Context(), period, tc.id, "source", CurrentBillingSnapshot())
		if tc.kind == model.LogTypeRefund {
			require.NoError(t, err)
			require.True(t, created)
			require.True(t, head.IsIssued())
			require.EqualValues(t, -33, head.TotalQuota)
			require.EqualValues(t, 1, head.Refunds)
			continue
		}
		require.ErrorIs(t, err, model.ErrNoBillableUsage)
		require.False(t, created)
		require.Nil(t, head)
		for _, table := range []any{&model.BillingStatement{}, &model.BillingStatementLine{}} {
			var n int64
			require.NoError(t, model.DB.Model(table).Where("user_id = ?", tc.id).Count(&n).Error)
			require.Zero(t, n)
		}
	}
}

func TestBillingSkipVanishedCandidate(t *testing.T) {
	db := setupBillingTestDB(t)
	period := previousBillingPeriod(time.Now())
	start, _, err := BillingPeriodBounds(period)
	require.NoError(t, err)
	row := model.Log{UserId: 75, CreatedAt: start, Type: model.LogTypeConsume, Quota: 42}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("vanished_candidate", func(tx *gorm.DB) {
		if tx.Statement.Table == "logs" && tx.Statement.Distinct {
			tx.AddError(db.Delete(&row).Error)
		}
	}))
	result, err := RunBillingIssueForPeriod(t.Context(), period)
	require.NoError(t, err)
	require.Equal(t, 1, result.Skipped)
	require.Zero(t, result.Failed)
	require.Zero(t, result.Issued)
	var n int64
	require.NoError(t, db.Model(&model.BillingStatement{}).Count(&n).Error)
	require.Zero(t, n)
}
