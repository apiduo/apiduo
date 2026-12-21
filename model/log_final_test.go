package model

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/gorm"
)

// The migration derives the replacement DDL from the upstream builder instead
// of copying the column list, so this pins the two substitutions that turn it
// into a replacing table.
func TestReplacingLogTableDDL(t *testing.T) {
	ddl, err := replacingLogTableDDL("logs_replacing_staging", 0)
	require.NoError(t, err)
	assert.Contains(t, ddl, "CREATE TABLE IF NOT EXISTS logs_replacing_staging")
	assert.Contains(t, ddl, "ENGINE = ReplacingMergeTree()")
	assert.Contains(t, ddl, "ORDER BY (created_at, request_id, cityHash64(type, user_id,")
	assert.Contains(t, ddl, clickHouseLogOrderByClause)
	assert.NotContains(t, ddl, "ENGINE = MergeTree()")

	withTTL, err := replacingLogTableDDL("logs_replacing_staging", 30)
	require.NoError(t, err)
	assert.Contains(t, withTTL, clickHouseLogOrderByClause+"\nTTL ")
	assert.Contains(t, withTTL, "TTL toDateTime(created_at)",
		"迁移必须带上 TTL，否则换表后保留策略丢失")
}

func TestLogClickHouseReadiness(t *testing.T) {
	for _, tc := range []struct {
		engine, key string
		ready       bool
		backup      string
	}{
		{"ReplacingMergeTree", clickHouseLogSortingKey, true, "logs_order_backup"},
		{"ReplacingMergeTree", strings.ReplaceAll(clickHouseLogSortingKey, ", ", ",\n\t"), true, "logs_order_backup"},
		{"ReplacingMergeTree", "created_at, request_id", false, "logs_order_backup"},
		{"ReplacingMergeTree", clickHouseLogSortingKey + ", id", false, "logs_order_backup"},
		{"ReplacingMergeTree", "request_id, created_at, " + clickHouseLogEventKeyExpr, false, "logs_order_backup"},
		{"MergeTree", clickHouseLogSortingKey, false, "logs_mergetree_backup"},
		{"ReplicatedReplacingMergeTree", clickHouseLogSortingKey, false, ""},
		{"ReplicatedMergeTree", "created_at, request_id", false, ""},
		{"View", "", false, ""},
	} {
		table := clickHouseLogTable{Engine: tc.engine, SortingKey: tc.key}
		assert.Equal(t, tc.ready, table.ready(), "%s: %s", tc.engine, tc.key)
		backup, err := table.backupName()
		if tc.backup == "" {
			require.ErrorContains(t, err, "unsupported")
		} else {
			require.NoError(t, err)
			assert.Equal(t, tc.backup, backup)
		}
	}
}

func TestLogClickHouseExistenceErrorsBlockBootstrap(t *testing.T) {
	db := newLogStatsTestDB(t)
	conn, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	_, err = clickHouseLogTableExists("other_table")
	require.ErrorContains(t, err, "invalid ClickHouse log table name")
	_, err = clickHouseLogTableExists(clickHouseLogStaging)
	require.ErrorContains(t, err, "database is closed")
	require.ErrorContains(t, checkClickHouseLogBootstrapState(), "database is closed")
	require.ErrorContains(t, verifyClickHouseLogReadiness(), "database is closed")
}

func TestLogTextFieldsStableThroughSpool(t *testing.T) {
	const invalid = "before\xff\xfeafter"
	log := Log{
		CreatedAt: 1700000000, Type: LogTypeConsume, UserId: 7, Quota: 42,
		Content: invalid, Username: invalid, TokenName: invalid, ModelName: invalid, Group: invalid,
		Ip: invalid, RequestId: invalid, UpstreamRequestId: invalid, Other: invalid, CodingOriginRequestId: invalid,
	}
	writer := &logWriter{ch: make(chan *Log, 1), stop: make(chan struct{})}
	withAdversarialWriter(t, writer, func() {
		require.NoError(t, createLog(&log))
	})
	require.Len(t, writer.ch, 1)
	queued := <-writer.ch
	for _, value := range []string{
		queued.Content, queued.Username, queued.TokenName, queued.ModelName, queued.Group, queued.Ip, queued.RequestId,
		queued.UpstreamRequestId, queued.Other, queued.CodingOriginRequestId,
	} {
		assert.True(t, utf8.ValidString(value))
		assert.Equal(t, "before\uFFFDafter", value)
	}
	data, err := encodeLogBatch([]*Log{queued})
	require.NoError(t, err)
	var replay Log
	require.NoError(t, common.Unmarshal(data, &replay))
	assert.Equal(t, log, replay)
	assert.True(t, logEventFieldsEqual(&log, &replay))
	replay.Quota++
	assert.False(t, logEventFieldsEqual(&log, &replay))
}

// Only ClickHouse needs FINAL; the other log databases insert once and would
// reject the keyword.
func TestLogQueryTable(t *testing.T) {
	previous := common.LogDatabaseType()
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		common.SetLogDatabaseType(dialect)
		assert.Equal(t, "logs", logQueryTable(), "默认（SQLite/MySQL/PG）应返回裸表名")
		assert.Equal(t, "logs", logQueryTableForORM(), "dialect %s", dialect)
	}

	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	assert.Equal(t, "logs FINAL", logQueryTable(),
		"ClickHouse 上必须读 FINAL；漏掉它，重放的重复行会直接进入 sum(quota)")
	assert.Equal(t, "logs AS logs FINAL", logQueryTableForORM())
}

func TestLogQueryTableForORMClickHouse(t *testing.T) {
	capture := &sqlCaptureLogger{}
	db, err := gorm.Open(clickhouse.New(clickhouse.Config{
		Conn:                      logStatsDryRunConnPool{},
		SkipInitializeWithVersion: true,
	}), &gorm.Config{DryRun: true, Logger: capture})
	require.NoError(t, err)
	capture.queries = nil
	previousDB, previousType := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() {
		LOG_DB = previousDB
		common.SetLogDatabaseType(previousType)
	})

	ctx := t.Context()
	_, err = ListUserLogsForBilling(ctx, 7, 100, 200, BillingLineFilter{}, BillingLineCursor{}, 2)
	require.NoError(t, err)
	_, err = CountUserLogsForBilling(ctx, 7, 100, 200)
	require.NoError(t, err)
	_, err = ListBillingCandidateUsers(ctx, 100, 200)
	require.NoError(t, err)
	// Scan 在 DryRun 下只生成 SQL，没有结果集可读。
	_, err = SummarizeUserLogsForBilling(ctx, 7, 100, 200)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	_, err = BillingUserHasUsage(ctx, 7, 100, 200)
	require.NoError(t, err)
	_, err = SummarizeUserLogsByUser(ctx, 100, 200)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)

	filter := LogFilter{StartTimestamp: 100, EndTimestamp: 200}
	_, _, err = GetAllLogs(filter, 0, 10)
	require.NoError(t, err)
	_, _, err = GetUserLogs(7, filter, 0, 10)
	require.NoError(t, err)
	_, err = GetLogByTokenId(17)
	require.NoError(t, err)
	_, err = CountLogsForExport(ctx, filter, 7)
	require.NoError(t, err)
	// Rows 与 Scan 一样，在 DryRun 下无法返回结果集。
	visit := func(*Log) error { return nil }
	require.ErrorIs(t, StreamAllLogs(ctx, filter, common.RoleAdminUser, visit), gorm.ErrDryRunModeUnsupported)
	require.ErrorIs(t, StreamUserLogs(ctx, 7, filter, visit), gorm.ErrDryRunModeUnsupported)
	require.ErrorIs(t, StreamUserLogsForBilling(ctx, 7, 100, 200, BillingLineFilter{}, visit), gorm.ErrDryRunModeUnsupported)

	cursor := BillingLineCursor{Valid: true, CreatedAt: 120, RequestId: "retry-1"}
	_, err = ListUserLogsForBilling(ctx, 7, 100, 200, BillingLineFilter{}, cursor, 1)
	require.NoError(t, err)
	cursor.EventKey = 18446744073709551615
	_, err = ListUserLogsForBilling(ctx, 7, 100, 200, BillingLineFilter{}, cursor, 1)
	require.NoError(t, err)

	require.Len(t, capture.queries, 17) // 两个列表各有 Count 和 Find。
	for _, sql := range capture.queries {
		assert.Contains(t, sql, "FROM logs AS logs FINAL WHERE")
		assert.NotContains(t, sql, "`FINAL`.")
	}
	assert.Contains(t, capture.queries[0], "`logs`.`id`")
	assert.NotContains(t, capture.queries[0], "task_event_key")
	assert.NotContains(t, capture.queries[0], "channel_name")
	columns, _, ok := strings.Cut(capture.queries[0], ", "+clickHouseLogEventKeyExpr+" AS event_key FROM")
	require.True(t, ok)
	assert.NotContains(t, columns, "content")
	assert.Contains(t, columns, "coding_event_kind")
	assert.Contains(t, capture.queries[0], "ORDER BY created_at ASC, request_id ASC, "+clickHouseLogEventKeyExpr+" ASC")
	assert.Contains(t, capture.queries[14], "`logs`.`id`", "流式读取仍由 Omit 枚举列")
	assert.Contains(t, capture.queries[15], "created_at = 120 AND request_id > 'retry-1'")
	assert.NotContains(t, capture.queries[15], clickHouseLogEventKeyExpr+" >")
	assert.Contains(t, capture.queries[16], "created_at = 120 AND (request_id > 'retry-1' OR (request_id = 'retry-1' AND "+clickHouseLogEventKeyExpr+" > 18446744073709551615")
	assert.Contains(t, capture.queries[1], "count(*)")
	assert.Contains(t, capture.queries[2], "SELECT DISTINCT `user_id`")
	assert.Contains(t, capture.queries[3], ") AS billing_draft")
	// DryRun 下列表的 Count 会保留在 Statement.SQL，排序另由真实库的 OFFSET 翻页验证。
	for _, i := range []int{10, 12, 13} {
		assert.Contains(t, capture.queries[i], "request_id desc, "+clickHouseLogEventKeyExpr+" desc")
	}

	capture.queries = nil
	require.NoError(t, copyClickHouseLogRows("logs_replacing_staging", "logs"))
	require.NoError(t, copyClickHouseLogRows("logs", "logs_replacing_staging"))
	require.Len(t, capture.queries, 2)
	assert.Contains(t, capture.queries[0], " FROM logs SETTINGS final = 0")
	assert.Contains(t, capture.queries[1], " FROM logs_replacing_staging SETTINGS final = 0")

	capture.queries = nil
	_, err = ScanOpsSeries(ctx, 100, 200, 60, "m")
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	_, err = ScanOpsBreakdown(ctx, 100, 200, "model", "m")
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	_, err = ScanChannelMargins(ctx, 100, 200)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	_, err = ScanErrorClusters(ctx, 100, 200, 10, "m")
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	require.Len(t, capture.queries, 4)
	for _, sql := range capture.queries {
		assert.Contains(t, sql, "FROM logs FINAL")
	}
}

// The branch functions must hand non-ClickHouse databases back to the upstream
// query instead of running FINAL against a database that rejects it.
func TestFinalBranchesSkipNonClickHouse(t *testing.T) {
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { common.SetLogDatabaseType(common.DatabaseTypeSQLite) })

	_, ok, err := sumUsedQuotaFinal(2, 0, 0, "", "", "", 0, "")
	assert.False(t, ok, "非 ClickHouse 必须交回上游查询")
	assert.NoError(t, err)

	token, ok := sumUsedTokenFinal(0, 0, "", "", "")
	assert.False(t, ok, "非 ClickHouse 必须交回上游查询")
	assert.Zero(t, token)
}

func TestLogWhereClause(t *testing.T) {
	w := &logWhere{}
	require.NoError(t, w.text("username", "alice"))
	w.eq("type", 2)
	w.raw("created_at >= ?", 100)
	assert.Equal(t, " WHERE username = ? AND type = ? AND created_at >= ?", w.clause())
	assert.Equal(t, []any{"alice", 2, 100}, w.args)

	// Empty text filter contributes nothing.
	empty := &logWhere{}
	require.NoError(t, empty.text("username", ""))
	assert.Equal(t, "", empty.clause())
}
