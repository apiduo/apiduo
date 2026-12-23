package model

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestReplacingLogTableDDL(t *testing.T) {
	ddl, err := replacingLogTableDDL("logs_replacing_staging", 0)
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(clickHouseLogCreateTableSQL(0), "EXISTS logs (", "EXISTS logs_replacing_staging (", 1), ddl)
	assert.Contains(t, ddl, "CREATE TABLE IF NOT EXISTS logs_replacing_staging")
	assert.Contains(t, ddl, "ENGINE = ReplacingMergeTree()")
	assert.Contains(t, ddl, "ORDER BY (created_at, request_id, cityHash64(type, user_id,")
	assert.Contains(t, ddl, clickHouseLogOrderByClause)
	assert.NotContains(t, ddl, "ENGINE = MergeTree()")

	withTTL, err := replacingLogTableDDL("logs_replacing_staging", 30)
	require.NoError(t, err)
	assert.Contains(t, withTTL, clickHouseLogOrderByClause+"\nTTL ")
	assert.Contains(t, withTTL, "TTL toDateTime(created_at)")
	assert.NotContains(t, ddl, "TTL ", "补偿收敛前不应启用目标 TTL")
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
		table := clickHouseLogTable{Engine: tc.engine, SortingKey: tc.key, PartitionKey: clickHouseLogPartitionKey}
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

	require.Len(t, capture.queries, 16) // DryRun 无物理候选，列表与导出计数只执行探测。
	for i, sql := range capture.queries {
		switch i {
		case 6, 7, 10:
			assert.Contains(t, sql, "SELECT count() FROM (SELECT 1 FROM `logs` WHERE")
			assert.Contains(t, sql, "LIMIT 4097) AS physical")
			assert.Contains(t, sql, "logs.created_at >= 100 AND logs.created_at <= 200")
			assert.NotContains(t, sql, "FINAL")
			if i != 6 {
				assert.Contains(t, sql, "logs.user_id = 7")
			}
		case 8:
			assert.Equal(t, "SELECT created_at, request_id FROM logs WHERE token_id = 17 ORDER BY created_at DESC, request_id DESC LIMIT 1 BY created_at, request_id LIMIT 1 OFFSET 999", sql)
		case 9:
			assert.Equal(t, "SELECT * FROM logs AS logs FINAL PREWHERE (created_at, request_id) IN (SELECT created_at, request_id FROM logs WHERE token_id = 17) "+
				"WHERE token_id = 17 ORDER BY created_at desc, request_id desc, "+clickHouseLogEventKeyExpr+" desc LIMIT 1000", sql)
		default:
			assert.Contains(t, sql, "FROM logs AS logs FINAL WHERE")
		}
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
	assert.Contains(t, capture.queries[13], "`logs`.`id`", "流式读取仍由 Omit 枚举列")
	assert.Contains(t, capture.queries[14], "created_at = 120 AND request_id > 'retry-1'")
	assert.NotContains(t, capture.queries[14], clickHouseLogEventKeyExpr+" >")
	assert.Contains(t, capture.queries[15], "created_at = 120 AND (request_id > 'retry-1' OR (request_id = 'retry-1' AND "+clickHouseLogEventKeyExpr+" > 18446744073709551615")
	assert.Contains(t, capture.queries[1], "count(*)")
	assert.Contains(t, capture.queries[2], "SELECT DISTINCT `user_id`")
	assert.Contains(t, capture.queries[3], ") AS billing_draft")
	for _, i := range []int{9, 11, 12} {
		assert.Contains(t, capture.queries[i], "request_id desc, "+clickHouseLogEventKeyExpr+" desc")
	}

	capture.queries = nil
	require.NoError(t, copyClickHouseLogRows("logs_replacing_staging", "logs"))
	require.NoError(t, copyClickHouseLogRows("logs", "logs_replacing_staging"))
	require.Len(t, capture.queries, 2)
	assert.Contains(t, capture.queries[0], " FROM logs SETTINGS final = 0")
	assert.Contains(t, capture.queries[1], " FROM logs_replacing_staging SETTINGS final = 0")

	capture.queries = nil
	_, err = ScanFailures(ctx, 150, 100)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	require.Len(t, capture.queries, 1)
	assert.Contains(t, capture.queries[0], "FROM logs AS logs FINAL WHERE")
	assert.Contains(t, capture.queries[0], "COUNT(DISTINCT request_id)")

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

func SetupClickHouseLogSearchForTest(t *testing.T) {
	t.Helper()
	db, name, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })
}

func TestClickHouseLogSearch(t *testing.T) {
	SetupClickHouseLogSearchForTest(t)
	db := LOG_DB
	require.NoError(t, DB.Create(&User{Id: 7, Username: "sample-owner", Email: "owner@example.test", AffCode: "logtest"}).Error)
	require.NoError(t, DB.AutoMigrate(&Channel{}))
	require.NoError(t, DB.Create(&Channel{Id: 12, Name: "sample-channel"}).Error)
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldCache })
	now := time.Now().Unix()
	event := Log{Id: 10, UserId: 7, CreatedAt: now, RequestId: "same", Type: LogTypeConsume, Content: "one", Quota: 25,
		Username: "before", Group: "first", TokenName: "t", ModelName: "sample-v1", ChannelId: 12, Ip: "10.1.2.3",
		PromptTokens: 11, CompletionTokens: 7, UpstreamRequestId: "up", Other: `{"admin_info":{"private":true}}`}
	other := event
	other.Content = "two"
	other.Username = "other"
	failure := event
	failure.Type = LogTypeError
	failure.Content = "failure"
	winner := event
	winner.Id = 1
	winner.Username = "after"
	winner.Group = "last"
	require.NoError(t, db.Omit("task_event_key").Create(&[]Log{event, other, failure,
		{Id: 11, UserId: 8, Type: LogTypeConsume, CreatedAt: now, RequestId: "z", Quota: 77, Content: "foreign"},
		{Id: 12, UserId: 7, Type: LogTypeConsume, CreatedAt: now - 90, RequestId: "old", Quota: 5},
		{Id: 13, UserId: 7, Type: LogTypeConsume, CreatedAt: 1600000000, RequestId: "history", Quota: 3},
		{Id: 14, UserId: 7, Type: LogTypeConsume, CreatedAt: 1500000000, RequestId: "history", Quota: 4},
	}).Error)
	require.NoError(t, db.Omit("task_event_key").Create(&[]Log{winner, other}).Error)
	var physical uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs SETTINGS final=0").Row().Scan(&physical))
	require.EqualValues(t, 9, physical)

	for _, tc := range []struct {
		name               string
		user, offset, size int
		filter             LogFilter
	}{
		{"all", 0, 0, 100, LogFilter{}},
		{"cross month", 7, 3, 3, LogFilter{}},
		{"event boundary", 7, 1, 1, LogFilter{StartTimestamp: now, EndTimestamp: now}},
		{"old winner excluded", 0, 0, 10, LogFilter{Username: "before", Group: "first"}},
		{"combined", 0, 0, 10, LogFilter{UserKeyword: "owner@example.test", UserId: 7, ModelName: "sample%", Username: "after", Group: "last", TokenName: "t", Channel: 12, Ip: "10.1.*,192.0.2.1", RequestId: "same", UpstreamRequestId: "up", Type: LogTypeConsume, StartTimestamp: now - 100, EndTimestamp: now}},
		{"only loser", 0, 0, 10, LogFilter{Username: "before", Group: "first", Type: LogTypeConsume, RequestId: "same"}},
		{"empty keyword", 0, 0, 10, LogFilter{UserKeyword: "no-match"}},
		{"empty user", 6139, 0, 20, LogFilter{StartTimestamp: now - 30*86400}},
		{"empty user with type", 6139, 0, 20, LogFilter{Type: LogTypeConsume, StartTimestamp: now - 3600, EndTimestamp: now}},
		{"conflicting user", 7, 0, 10, LogFilter{UserId: 8}},
		{"error only", 7, 0, 10, LogFilter{Type: LogTypeError}},
		{"deep empty page", 7, 1000000, 100, LogFilter{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := db.Table("logs AS logs FINAL")
			if tc.user > 0 {
				base = base.Where("logs.user_id = ?", tc.user)
			}
			base, err := tc.filter.apply(base)
			require.NoError(t, err)
			var expected []*Log
			require.NoError(t, base.Order(clickHouseLogOrder("logs.")).Find(&expected).Error)
			var wantStat Stat
			for _, row := range expected {
				if row.Type != LogTypeConsume {
					continue
				}
				wantStat.Quota += row.Quota
				if row.CreatedAt >= now-60 {
					wantStat.Rpm++
					wantStat.Tpm += row.PromptTokens + row.CompletionTokens
				}
			}
			start := min(tc.offset, len(expected))
			want := expected[start:min(start+tc.size, len(expected))]
			var got []*Log
			var total int64
			if tc.user == 0 {
				assignDisplayLogIds(want, tc.offset)
				for _, row := range want {
					if row.ChannelId == 12 {
						row.ChannelName = "sample-channel"
					}
				}
				got, total, err = GetAllLogs(tc.filter, tc.offset, tc.size, t.Context())
			} else {
				formatUserLogs(want, tc.offset)
				got, total, err = GetUserLogs(tc.user, tc.filter, tc.offset, tc.size, t.Context())
			}
			require.NoError(t, err)
			assert.EqualValues(t, len(expected), total)
			assert.Equal(t, want, got)
			count, err := CountLogsForExport(t.Context(), tc.filter, tc.user)
			require.NoError(t, err)
			assert.EqualValues(t, len(expected), count)
			stat, err := SumLogStats(tc.filter, tc.user, t.Context())
			require.NoError(t, err)
			assert.Equal(t, wantStat, stat)
		})
	}
	t.Run("hot second", func(t *testing.T) {
		require.NoError(t, db.Exec("INSERT INTO logs (user_id, created_at, request_id, type, quota, content) "+
			"SELECT 42, 1700000000, toString(number), 2, 1, toString(number) FROM numbers(4100)").Error)
		var want []*Log
		require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE user_id = 42 ORDER BY "+clickHouseLogOrder("")+" LIMIT 20 OFFSET 4090").Find(&want).Error)
		formatUserLogs(want, 4090)
		got, total, err := GetUserLogs(42, LogFilter{}, 4090, 20, t.Context())
		require.NoError(t, err)
		require.Len(t, want, 10)
		assert.EqualValues(t, 4100, total)
		assert.Equal(t, want, got)
	})

	t.Run("empty search budgets", func(t *testing.T) {
		var budgets [][5]uint64
		const hook = "test:log_search_budget"
		require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
			if tx.DryRun {
				return
			}
			assert.NotContains(t, tx.Statement.SQL.String(), "FINAL")
			var settings [5]uint64
			require.NoError(t, db.WithContext(tx.Statement.Context).Raw(
				"SELECT toUInt64(getSetting('max_memory_usage')),toUInt64(getSetting('max_execution_time')),"+
					"toUInt64(getSetting('max_threads')),toUInt64(getSetting('max_final_threads')),toUInt64(getSetting('use_query_condition_cache'))").
				Row().Scan(&settings[0], &settings[1], &settings[2], &settings[3], &settings[4]))
			budgets = append(budgets, settings)
		}))
		defer func() { assert.NoError(t, db.Callback().Query().Remove(hook)) }()
		filter := LogFilter{StartTimestamp: now - 3600}
		_, _, err := GetUserLogs(6139, filter, 0, 20, t.Context())
		require.NoError(t, err)
		_, _, err = GetAllLogs(LogFilter{UserId: 6139}, 0, 20, t.Context())
		require.NoError(t, err)
		_, err = SumLogStats(filter, 6139, t.Context())
		require.NoError(t, err)
		_, err = CountLogsForExport(t.Context(), filter, 6139)
		require.NoError(t, err)
		short := [5]uint64{512_000_000, 10, 2, 1, 0}
		assert.Equal(t, [][5]uint64{short, short, short, {800_000_000, 20, 2, 1, 0}}, budgets)
	})
}

func TestClickHouseLogSearchSparseMonths(t *testing.T) {
	SetupClickHouseLogSearchForTest(t)
	db := LOG_DB
	first := time.Date(2024, time.January, 5, 12, 0, 0, 0, time.UTC)
	var months [5]int64
	for i := range months {
		months[i] = first.AddDate(0, i, 0).Unix()
		require.NoError(t, db.Exec("INSERT INTO logs (user_id, created_at, request_id, type, content) "+
			"SELECT 9, ?, 'background', 5, repeat('x', 4096)", months[i]).Error)
	}
	const target = 42
	at := months[2] + 3600
	require.NoError(t, db.Exec("INSERT INTO logs (user_id, created_at, request_id, type, quota, content, username) "+
		"SELECT ?, ?, toString(number), 2, number+1, toString(number), 'before' FROM numbers(4100)", target, at).Error)
	require.NoError(t, db.Exec("INSERT INTO logs (user_id, created_at, request_id, type, quota, content, username) "+
		"SELECT ?, ?, '999', 2, 1000, '999', 'winner'", target, at).Error)

	var want []*Log
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE user_id = ? AND type = 2 ORDER BY "+clickHouseLogOrder("")+" LIMIT 20", target).Find(&want).Error)
	require.Len(t, want, 20)
	require.Equal(t, "winner", want[0].Username)
	var count, quota int64
	require.NoError(t, db.Raw("SELECT count(),sum(quota) FROM logs FINAL WHERE user_id = ? AND type = 2", target).Row().Scan(&count, &quota))
	require.EqualValues(t, 4100, count)

	capture := &sqlCaptureLogger{}
	LOG_DB = db.Session(&gorm.Session{Logger: capture})
	admin, total, err := GetAllLogs(LogFilter{UserId: target}, 0, 20, t.Context())
	require.NoError(t, err)
	assert.Equal(t, count, total)
	assignDisplayLogIds(want, 0)
	assert.Equal(t, want, admin)

	filter := LogFilter{Type: LogTypeConsume, StartTimestamp: months[1], EndTimestamp: months[3]}
	self, total, err := GetUserLogs(target, filter, 0, 20, t.Context())
	require.NoError(t, err)
	assert.Equal(t, count, total)
	formatUserLogs(want, 0)
	assert.Equal(t, want, self)
	exported, err := CountLogsForExport(t.Context(), filter, target)
	require.NoError(t, err)
	assert.Equal(t, count, exported)
	stat, err := SumLogStats(filter, target, t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, quota, stat.Quota)

	var segments []int
	for _, sql := range capture.queries {
		if !strings.HasPrefix(sql, "WITH matched AS") {
			continue
		}
		segments = append(segments, strings.Count(sql, "FROM matched WHERE 1"))
		assert.NotContains(t, sql, "PREWHERE (created_at, request_id)")
		cuts := months[2:4]
		if len(segments) == 1 {
			cuts = months[1:]
		}
		for _, cut := range cuts {
			assert.Contains(t, sql, "created_at < "+strconv.FormatInt(cut, 10))
		}
	}
	assert.Equal(t, []int{5, 3, 3, 3}, segments, "按时间范围内全部月份切分，不能只保留业务命中的三月")
}

func TestClickHouseLogSearchAnchor(t *testing.T) {
	SetupClickHouseLogSearchForTest(t)
	db := LOG_DB
	require.NoError(t, db.Exec("INSERT INTO logs (id,user_id,created_at,request_id) VALUES (0,7,1700000000,'zero-id')").Error)
	got, total, err := GetAllLogs(LogFilter{}, 0, 1, t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, got, 1)
	assert.Equal(t, "zero-id", got[0].RequestId)
	got, total, err = GetAllLogs(LogFilter{}, 1, 1, t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	assert.Empty(t, got)

	// 只阻止物理位置回读，保留真实的 FINAL 总数和 RIGHT JOIN 占位行。
	const hook = "test:missing_log_page"
	fired := false
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if table := tx.Statement.TableExpr; table != nil && strings.Contains(table.SQL, "(_part, _part_offset) IN") {
			fired = true
			tx.Where("1 = 0")
		}
	}))
	defer func() { assert.NoError(t, db.Callback().Query().Remove(hook)) }()
	got, _, err = GetAllLogs(LogFilter{}, 0, 1, t.Context())
	require.True(t, fired)
	require.ErrorContains(t, err, "incomplete ClickHouse log page")
	assert.Empty(t, got)
}

func TestGetLogByTokenIdClickHouse(t *testing.T) {
	db, name, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })

	// 分批插入，防止 optimize_on_insert 在测试查询前消除重放。
	const insert = "INSERT INTO logs (id, token_id, created_at, request_id, content, quota, username, `group`, other) VALUES "
	const replay = `(7, 17, 1700000000, 'retry', 'failed', 0, 'alice', 'a', '{}')`
	require.NoError(t, db.Exec(insert+replay+`,
		(1, 17, 1400000000, 'history', 'expired', 8, 'old', 'a', '{}'),
		(9, 17, 1700000000, 'retry', 'ok', 42, 'old', 'a', '{"admin_info":{"internal":true}}'),
		(8, 17, 1700000000, 'z', 'first', 1, 'alice', 'a', '{}'),
		(6, 18, 1700000000, 'z', 'foreign', 2, 'bob', 'b', '{}')`).Error)
	require.NoError(t, db.Exec(insert+replay+`,
		(6, 18, 1700000000, 'z', 'foreign', 2, 'bob', 'b', '{}'),
		(3, 17, 1700000000, 'retry', 'ok', 42, 'new', 'b', '{"admin_info":{"internal":true}}')`).Error)
	// 第 N 条与下一条同秒同请求，必须按事件键截断。数据跨月，不能依赖固定时间窗。
	require.NoError(t, db.Exec("INSERT INTO logs (token_id, created_at, request_id, content, quota) "+
		"SELECT 17, 1600000000 + intDiv(number, 2), if(number IN (2, 3), 'boundary', toString(number)), "+
		"toString(number), number FROM numbers(?)", common.MaxRecentItems).Error)

	ctx, cancel := shortLogRead([]context.Context{t.Context()}, nil)
	defer cancel()
	var physical, memory uint64
	require.NoError(t, db.WithContext(ctx).Raw("SELECT count(), toUInt64(getSetting('max_memory_usage')) FROM logs WHERE token_id = 17 SETTINGS final = 0").Row().Scan(&physical, &memory))
	require.EqualValues(t, common.MaxRecentItems+6, physical)
	require.EqualValues(t, 512_000_000, memory)

	var want []*Log
	require.NoError(t, db.WithContext(ctx).Raw("SELECT * FROM logs FINAL WHERE token_id = ? "+
		"ORDER BY created_at DESC, request_id DESC, "+clickHouseLogEventKeyExpr+" DESC LIMIT ?", 17, common.MaxRecentItems).Find(&want).Error)
	formatUserLogs(want, 0)
	capture := &sqlCaptureLogger{}
	LOG_DB = db.Session(&gorm.Session{Logger: capture})
	got, err := GetLogByTokenId(17, t.Context())
	require.NoError(t, err)
	require.Len(t, capture.queries, 2)
	const lower = "created_at >= 1600000000 AND (created_at > 1600000000 OR request_id >= '1')"
	assert.Equal(t, 2, strings.Count(capture.queries[1], lower), "候选和 FINAL 均排除旧分区")
	assert.Contains(t, capture.queries[1], "ORDER BY created_at DESC, request_id DESC LIMIT 1 BY created_at, request_id LIMIT 1000)")
	require.Len(t, got, common.MaxRecentItems)
	assert.Equal(t, "boundary", got[len(got)-1].RequestId)
	assert.Equal(t, "z", got[0].RequestId)
	assert.ElementsMatch(t, []string{"failed", "ok"}, []string{got[1].Content, got[2].Content})
	for _, row := range got[1:3] {
		assert.Equal(t, "retry", row.RequestId)
		if row.Content == "ok" {
			assert.Equal(t, 42, row.Quota)
			assert.Equal(t, "new", row.Username)
			assert.Equal(t, "b", row.Group)
			assert.NotContains(t, row.Other, "admin_info")
		}
	}
	require.Len(t, want, len(got))
	for i := range want {
		require.Equal(t, want[i], got[i], "row %d", i)
	}

	short, err := GetLogByTokenId(18, t.Context())
	require.NoError(t, err)
	require.Len(t, short, 1)
	assert.Equal(t, "foreign", short[0].Content)

	empty, err := GetLogByTokenId(19, t.Context())
	require.NoError(t, err)
	assert.Empty(t, empty)
	zero, err := recentTokenLogs([]context.Context{t.Context()}, 17, clickHouseLogOrder(""), 0)
	require.NoError(t, err)
	assert.Empty(t, zero)

	require.NoError(t, db.Exec("INSERT INTO logs (token_id, created_at, request_id, quota) "+
		"SELECT 19, 1700000000, 'single', number FROM numbers(3)").Error)
	events, err := recentTokenLogs([]context.Context{t.Context()}, 19, clickHouseLogOrder(""), 2)
	require.NoError(t, err)
	var ordered []*Log
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE token_id = 19 ORDER BY "+clickHouseLogOrder("")+" LIMIT 2").Find(&ordered).Error)
	require.Len(t, ordered, 2)
	assert.Equal(t, ordered, events)
}

func TestGetLogByTokenIdClickHouseRetry(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
	const limit = 4
	for _, tc := range []struct {
		name        string
		token, rows int
		wantRows    []int64
	}{
		{"retry fills page", 31, 5, []int64{1, 3, 4}},
		{"retry still short", 32, 4, []int64{1, 3, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec("INSERT INTO logs (token_id, created_at, request_id, quota, content) "+
				"SELECT ?, 1700000000 + number, toString(number), number, toString(number) FROM numbers(?)", tc.token, tc.rows).Error)

			var queries []string
			var rows []int64
			var deadline time.Time
			const hook = "test:token_log_delete_after_probe"
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				queries = append(queries, tx.Statement.SQL.String())
				rows = append(rows, tx.RowsAffected)
				ctx := tx.Statement.Context
				end, ok := ctx.Deadline()
				require.True(t, ok)
				if len(queries) == 1 {
					deadline = end
					var memory, seconds uint64
					require.NoError(t, db.WithContext(ctx).Raw("SELECT toUInt64(getSetting('max_memory_usage')), "+
						"toUInt64(getSetting('max_execution_time'))").Row().Scan(&memory, &seconds))
					assert.EqualValues(t, 512_000_000, memory)
					assert.EqualValues(t, 10, seconds)
					// 等待隔离表的删除完成，再让首次明细读取过期下界。
					require.NoError(t, db.WithContext(ctx).Exec("ALTER TABLE logs DELETE WHERE token_id = ? AND request_id = '1' SETTINGS mutations_sync = 1", tc.token).Error)
				}
				assert.Equal(t, deadline, end)
				if len(queries) == 3 && tx.RowsAffected < limit {
					// 最后一次查询应看到新写入的旧事件，不能返回或拼接上一次的部分结果。
					require.NoError(t, db.Exec("INSERT INTO logs (token_id, created_at, request_id, quota, content) VALUES (?, 1500000000, 'history', 7, 'backfill')", tc.token).Error)
				}
			}))
			defer func() { assert.NoError(t, db.Callback().Query().Remove(hook)) }()
			got, err := recentTokenLogs([]context.Context{t.Context()}, tc.token, clickHouseLogOrder(""), limit)
			require.NoError(t, err)
			require.Equal(t, tc.wantRows, rows)
			assert.Contains(t, queries[1], "created_at >= ?")
			assert.Contains(t, queries[2], "LIMIT 1 BY created_at, request_id LIMIT ?")
			assert.NotContains(t, queries[2], "created_at >= ?")
			last := queries[len(queries)-1]
			assert.NotContains(t, last, "created_at >= ?")
			if len(queries) == 4 {
				assert.NotContains(t, last, "LIMIT 1 BY")
			}

			var want []*Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE token_id = ? ORDER BY "+clickHouseLogOrder("")+" LIMIT ?", tc.token, limit).Scan(&want).Error)
			require.Len(t, want, limit)
			assert.Equal(t, want, got)
		})
	}
}

func TestGetLogByTokenIdSQL(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openCodingMigrationDB(t, dialect)
			require.NoError(t, LOG_DB.AutoMigrate(&Log{}))
			require.NoError(t, LOG_DB.Create(&[]Log{
				{Id: 1, TokenId: 17, CreatedAt: 200, Content: "earlier id"},
				{Id: 2, TokenId: 17, CreatedAt: 100, Content: "later id"},
				{Id: 3, TokenId: 18, CreatedAt: 300, Content: "foreign"},
			}).Error)
			got, err := GetLogByTokenId(17, t.Context())
			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, "later id", got[0].Content)
			assert.Equal(t, "earlier id", got[1].Content)
			assert.Equal(t, 1, got[0].Id)
			assert.Equal(t, 2, got[1].Id)
		})
	}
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

func TestClickHouseLogMigrationAuthorization(t *testing.T) {
	for _, value := range []string{"", "0", "false", "on", "yes", "01", "true!", "t"} {
		t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", value)
		assert.False(t, clickHouseLogMigrationEnabled(), "%q", value)
	}
	for _, value := range []string{"true", "  TrUE\n", "1", " 1 "} {
		t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", value)
		assert.True(t, clickHouseLogMigrationEnabled(), "%q", value)
	}
}

func TestClickHouseLogMigrationLock(t *testing.T) {
	for _, tc := range []struct {
		kind common.DatabaseType
		env  string
	}{
		{common.DatabaseTypeSQLite, ""},
		{common.DatabaseTypeMySQL, "TEST_MYSQL_DSN"},
		{common.DatabaseTypePostgreSQL, "TEST_POSTGRES_DSN"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			previous, previousKind := DB, common.MainDatabaseType()
			t.Cleanup(func() {
				DB = previous
				common.SetMainDatabaseType(previousKind)
			})
			common.SetMainDatabaseType(tc.kind)
			if tc.env != "" {
				dsn := os.Getenv(tc.env)
				if dsn == "" {
					t.Skip(tc.env + " is not configured")
				}
				var dialector gorm.Dialector = mysql.Open(dsn)
				if tc.kind == common.DatabaseTypePostgreSQL {
					dialector = postgres.Open(dsn)
				}
				db, err := gorm.Open(dialector, &gorm.Config{})
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, pool.Close()) })
				DB = db
			}
			var version string
			sql := "SELECT version()"
			if tc.kind == common.DatabaseTypeSQLite {
				sql = "SELECT sqlite_version()"
			}
			require.NoError(t, DB.Raw(sql).Row().Scan(&version))
			t.Log(version)
			aborted := errors.New("migration aborted")
			calls := 0
			try := func(checkLock func() error) error {
				calls++
				return checkLock()
			}
			err := withClickHouseLogMigrationLock(func(checkLock func() error) error {
				require.NoError(t, checkLock())
				// 持锁期间用另一条连接抢锁，失败不能调用迁移回调。
				assert.ErrorContains(t, withClickHouseLogMigrationLock(try), "busy")
				if tc.kind == common.DatabaseTypePostgreSQL {
					var available bool
					require.NoError(t, DB.Raw("SELECT pg_try_advisory_xact_lock(hashtext(? || current_database()::text))", clickHouseLogMigrationLockPrefix).Row().Scan(&available))
					assert.False(t, available)
				}
				return aborted
			})
			require.ErrorIs(t, err, aborted)
			assert.Zero(t, calls)
			if tc.env != "" {
				// 占住刚归还的连接，防止同一会话可重入导致误判释放成功。
				pool, err := DB.DB()
				require.NoError(t, err)
				held, err := pool.Conn(t.Context())
				require.NoError(t, err)
				defer held.Close()
			}
			require.NoError(t, withClickHouseLogMigrationLock(try))
			assert.Equal(t, 1, calls)
			require.NoError(t, withClickHouseLogMigrationLock(try))
			assert.Equal(t, 2, calls, "提交后应释放迁移锁")
			require.Panics(t, func() {
				_ = withClickHouseLogMigrationLock(func(func() error) error { panic("interrupted migration") })
			})
			require.NoError(t, withClickHouseLogMigrationLock(try))
			assert.Equal(t, 3, calls, "回调 panic 也必须释放迁移锁")
		})
	}
}

func TestClickHouseLogMigrationPostgresTimeout(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	previous, kind, interval := DB, common.MainDatabaseType(), clickHouseLogLockKeepalive
	t.Cleanup(func() {
		DB, clickHouseLogLockKeepalive = previous, interval
		common.SetMainDatabaseType(kind)
	})
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	for _, tc := range []struct {
		name, timeout   string
		heartbeat, work time.Duration
		lost            bool
	}{
		{"lost", "50ms", time.Second, 300 * time.Millisecond, true},
		{"kept alive", "1500ms", 100 * time.Millisecond, 2500 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, pool.Close()) })
			DB, clickHouseLogLockKeepalive = db, tc.heartbeat
			var checked error
			err = db.Transaction(func(tx *gorm.DB) error {
				// 事务池可能更换后端，设置、验证和持锁必须在同一事务内完成。
				require.NoError(t, tx.Exec("SET LOCAL idle_in_transaction_session_timeout = '"+tc.timeout+"'").Error)
				var actual string
				require.NoError(t, tx.Raw("SELECT current_setting('idle_in_transaction_session_timeout')").Row().Scan(&actual))
				require.Equal(t, tc.timeout, actual)
				return runWithPostgresLogLock(tx, func(checkLock func() error) error {
					time.Sleep(tc.work) // 模拟事务中只操作 ClickHouse，跨过主库空闲超时。
					checked = checkLock()
					return nil
				})
			})
			if tc.lost {
				require.ErrorContains(t, checked, "migration lock lost")
				require.ErrorContains(t, err, "migration lock lost", "即使回调返回 nil 也必须拒绝启动")
			} else {
				require.NoError(t, checked)
				require.NoError(t, err)
			}
			require.NoError(t, withClickHouseLogMigrationLock(func(checkLock func() error) error { return checkLock() }))
		})
	}
}

func TestClickHouseLogMigrationLockCheckedBeforeEachAlter(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, db.Exec("CREATE TABLE logs (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
	lost := errors.New("migration lock lost")
	fail := func() error { return lost }
	capture := &sqlCaptureLogger{}
	LOG_DB = db.Session(&gorm.Session{Logger: capture})
	require.ErrorIs(t, ensureClickHouseLogColumns(fail), lost)
	assert.Empty(t, capture.queries)
	checks := 0
	err := ensureClickHouseLogColumns(func() error {
		checks++
		if checks == 1 {
			return nil
		}
		return lost
	})
	require.ErrorIs(t, err, lost)
	columns, err := clickHouseTableColumns("logs")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"created_at", "use_time_ms"}, columns)

	require.ErrorIs(t, syncClickHouseLogTTL(7, fail), lost)
	matches, err := clickHouseLogTTLMatches(0)
	require.NoError(t, err)
	require.True(t, matches)
	require.NoError(t, db.Exec("ALTER TABLE logs MODIFY TTL toDateTime(created_at) + INTERVAL 7 DAY DELETE").Error)
	capture.queries = nil
	err = syncClickHouseLogTTL(0, func() error {
		require.Contains(t, capture.queries, "SHOW CREATE TABLE logs")
		return lost
	})
	require.ErrorIs(t, err, lost)
	assert.NotContains(t, strings.Join(capture.queries, "\n"), "ALTER TABLE")
	matches, err = clickHouseLogTTLMatches(7)
	require.NoError(t, err)
	assert.True(t, matches)
}

func useClickHouseLogTestSettings(t *testing.T, dsn, name string, settings map[string]string) {
	t.Helper()
	target, err := url.Parse(dsn)
	require.NoError(t, err)
	query := target.Query()
	for key, value := range settings {
		query.Set(key, value)
	}
	target.RawQuery = query.Encode()
	t.Setenv("LOG_SQL_DSN", target.String())
	db, _, err := chooseDB("LOG_SQL_DSN", true)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	previous := LOG_DB
	t.Cleanup(func() {
		LOG_DB = previous
		assert.NoError(t, pool.Close())
	})
	requireClickHouseLogTestDatabase(t, db, name)
	LOG_DB = db
}

func TestClickHouseLogMigrationSessionFilters(t *testing.T) {
	db, name, dsn := setupIsolatedClickHouseLogs(t)
	for _, tc := range []struct{ label, filters string }{
		{"qualified logs", "{'" + name + ".logs':'quota > 0'}"},
		{"order backup", "{'logs_order_backup':'1'}"},
		{"engine backup", "{'logs_mergetree_backup':'1'}"},
		{"wildcard", "{'*.logs':'1'}"},
		{"empty key", "{'':'1'}"},
		{"ambiguous", "{'db.other.logs':'1'}"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			useClickHouseLogTestSettings(t, dsn, name, map[string]string{"additional_table_filters": tc.filters})
			require.ErrorContains(t, migrateClickHouseLogDB(), "additional_table_filters")
			var tables uint64
			require.NoError(t, db.Raw("SELECT count() FROM system.tables WHERE database = currentDatabase()").Row().Scan(&tables))
			assert.Zero(t, tables, "过滤检查必须早于所有建表操作")
		})
	}
	t.Run("unrelated tables", func(t *testing.T) {
		useClickHouseLogTestSettings(t, dsn, name, map[string]string{
			"additional_table_filters": "{'other_db.logs':'quota > 0', 'metrics':'value IN (1, 2)'}",
		})
		require.NoError(t, migrateClickHouseLogDB())
		require.NoError(t, verifyClickHouseLogReadiness())
	})
}

func TestClickHouseLogMigrationProbeFailures(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateLOGDB())
	capture := &sqlCaptureLogger{}
	LOG_DB = db.Session(&gorm.Session{Logger: capture})
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "7")
	require.NoError(t, migrateLOGDB())
	sql := strings.Join(capture.queries, "\n")
	assert.Contains(t, sql, "ALTER TABLE logs MODIFY TTL")
	assert.NotContains(t, sql, "CREATE TABLE")

	require.NoError(t, db.Exec("ALTER TABLE audit_logs DROP COLUMN other").Error)
	capture.queries = nil
	require.ErrorContains(t, migrateLOGDB(), "audit_logs missing required column other")
	assert.NotContains(t, strings.Join(capture.queries, "\n"), "CREATE TABLE")
	require.NoError(t, db.Exec("RENAME TABLE audit_logs TO missing_column_audit_logs").Error)
	require.NoError(t, migrateLOGDB())
	require.NoError(t, verifyClickHouseAuditLogReadiness())
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	capture.queries = nil
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error {
		err := migrateClickHouseLogDB()
		require.ErrorContains(t, err, "database is closed")
		assert.NotContains(t, err.Error(), "busy")
		return nil
	}))
	assert.NotContains(t, strings.Join(capture.queries, "\n"), "CREATE TABLE")
}

func checkClickHouseTestPartition(t *testing.T, db *gorm.DB) {
	t.Helper()
	var name, key string
	require.NoError(t, db.Raw("SELECT name, partition_key FROM system.tables WHERE database = currentDatabase() AND lower(name) = 'logs'").Row().Scan(&name, &key))
	t.Logf("system.tables name=%q partition_key=%q", name, key)
	assert.Equal(t, "logs", name)
	assert.Equal(t, "toYYYYMM(toDateTime(created_at))", key)
}

func TestClickHouseLogSearchPartitionMismatch(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	wrong := strings.Replace(clickHouseLogCreateTableSQL(0), "PARTITION BY toYYYYMM(toDateTime(created_at))", "PARTITION BY id", 1)
	require.NoError(t, db.Exec(wrong).Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "1")
	require.ErrorContains(t, verifyClickHouseLogReadiness(), "partition_key")
	require.ErrorContains(t, migrateClickHouseLogDB(), "partition_key")
	// 校验失败不能触发换表；旧备份的分区键也不应阻止标准新表启动。
	require.NoError(t, db.Exec("RENAME TABLE logs TO logs_order_backup").Error)
	require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, verifyClickHouseLogReadiness())
}

func TestClickHouseLogMigrationState(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error {
		require.ErrorContains(t, migrateLOGDB(), "busy")
		require.ErrorContains(t, verifyClickHouseAuditLogReadiness(), "audit_logs missing")
		return nil
	}))
	exists, err := clickHouseLogTableExists("logs")
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, migrateLOGDB())
	checkClickHouseTestPartition(t, db)
	require.NoError(t, verifyClickHouseAuditLogReadiness())
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error { return migrateClickHouseLogDB() }))
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "30")
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error {
		require.ErrorContains(t, migrateClickHouseLogDB(), "busy")
		hasTTL, err := clickHouseLogTableHasTTL()
		require.NoError(t, err)
		assert.False(t, hasTTL)
		return nil
	}))
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error { return migrateLOGDB() }))
	t.Setenv("LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN", "false")
	for _, bad := range []string{"7", "invalid", "-1"} {
		t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", bad)
		require.Error(t, migrateClickHouseLogDB())
		unchanged, err := clickHouseLogTTLMatches(30)
		require.NoError(t, err)
		require.True(t, unchanged)
	}
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
	require.ErrorContains(t, migrateClickHouseLogDB(), "from 30 to 0")
	t.Setenv("LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN", "true")
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, withClickHouseLogMigrationLock(func(func() error) error { return migrateLOGDB() }))
	original, err := readClickHouseLogTable("logs")
	require.NoError(t, err)
	require.True(t, original.ready())
	require.NoError(t, db.Exec("RENAME TABLE logs TO saved_logs").Error)
	require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
	require.ErrorContains(t, original.requireUnchanged("logs"), "changed during migration")

	oldDDL := strings.Replace(clickHouseLogCreateTableSQL(0), clickHouseLogOrderByClause, "ORDER BY (created_at, request_id)", 1)
	oldDDL = strings.Replace(oldDDL, "ReplacingMergeTree()", "MergeTree()", 1)
	require.NoError(t, db.Exec("RENAME TABLE logs TO new_logs").Error)
	require.NoError(t, db.Exec(oldDDL).Error)
	require.ErrorContains(t, migrateClickHouseLogDB(), "LOG_SQL_CLICKHOUSE_MIGRATE=true")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "1")
	require.NoError(t, migrateClickHouseLogDB())
	checkClickHouseTestPartition(t, db)
	require.NoError(t, db.Exec("RENAME TABLE logs_mergetree_backup TO logs_replacing_staging").Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	require.ErrorContains(t, migrateClickHouseLogDB(), "LOG_SQL_CLICKHOUSE_MIGRATE=true")

	const insert = "INSERT INTO logs_replacing_staging (created_at, request_id, quota) VALUES (1700000000, 'retry', ?)"
	require.NoError(t, db.Exec(insert, 10).Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.NoError(t, withClickHouseLogMigrationLock(reconcileClickHouseLogRows))
	// 前一轮已收敛，随后旧表收到同秒、同请求的另一事件和重复投递。
	require.NoError(t, db.Exec(insert, 20).Error)
	require.NoError(t, db.Exec(insert, 10).Error)
	// 模拟长补偿查询结束时失锁，已补齐行也不能授权把 staging 改名。
	lost := errors.New("lost lock after reconciliation")
	err = withClickHouseLogMigrationLock(func(checkLock func() error) error {
		return migrateClickHouseLogDBLocked(func() error {
			if err := checkLock(); err != nil {
				return err
			}
			var copied uint64
			if err := db.Raw("SELECT count() FROM logs FINAL WHERE quota = 20").Row().Scan(&copied); err != nil {
				return err
			}
			if copied > 0 {
				return lost
			}
			return nil
		})
	})
	require.ErrorIs(t, err, lost)
	require.ErrorContains(t, verifyClickHouseLogReadiness(), "migration pending")
	exists, err = clickHouseLogTableExists(clickHouseLogEngineBackup)
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	require.NoError(t, migrateClickHouseLogDB())
	var quotas []int32
	require.NoError(t, db.Raw("SELECT quota FROM logs FINAL ORDER BY quota").Scan(&quotas).Error)
	assert.Equal(t, []int32{10, 20}, quotas)
}

func TestClickHouseLogMigrationKeepsUnreconciledStaging(t *testing.T) {
	db, name, _ := setupIsolatedClickHouseLogs(t)
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "30")
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })
	require.NoError(t, db.Exec("CREATE TABLE logs_replacing_staging AS logs ENGINE = MergeTree ORDER BY (created_at, request_id)").Error)
	require.NoError(t, db.Exec("INSERT INTO logs_replacing_staging (created_at, request_id, quota) SELECT toUnixTimestamp(now()), ?, 1", "late").Error)
	require.NoError(t, db.Exec("INSERT INTO logs_replacing_staging (created_at, request_id, quota) SELECT toUnixTimestamp(now()), ?, 101", "quoted'key").Error)
	// 每轮复制为两个请求分别产生同秒新事件，验证成批补缺且不重复复制。
	require.NoError(t, db.Exec("CREATE MATERIALIZED VIEW late_writes TO logs_replacing_staging AS "+
		"SELECT created_at, request_id, toInt32(max(quota) + 1) AS quota FROM logs GROUP BY created_at, request_id").Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.ErrorContains(t, migrateClickHouseLogDB(), "did not converge")
	require.ErrorContains(t, verifyClickHouseLogReadiness(), "migration pending")
	hasTTL, err := clickHouseLogTableHasTTL()
	require.NoError(t, err)
	assert.False(t, hasTTL)
	var physical, logical uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs SETTINGS final = 0").Row().Scan(&physical))
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL").Row().Scan(&logical))
	assert.Equal(t, logical, physical, "补偿重试不得复制已存在的事件")
	var pending []int32
	require.NoError(t, db.Raw("SELECT DISTINCT quota FROM logs_replacing_staging ORDER BY quota").Scan(&pending).Error)
	require.Contains(t, pending, int32(3))
	require.Contains(t, pending, int32(103))
	exists, err := clickHouseLogTableExists(clickHouseLogEngineBackup)
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, db.Exec("DETACH TABLE late_writes").Error)
	require.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error)
	require.NoError(t, migrateClickHouseLogDB())
	matches, err := clickHouseLogTTLMatches(30)
	require.NoError(t, err)
	require.True(t, matches)
	var kept []int32
	require.NoError(t, db.Raw("SELECT quota FROM logs FINAL ORDER BY quota").Scan(&kept).Error)
	assert.Equal(t, pending, kept)
}

func TestClickHouseLogTTLPolicy(t *testing.T) {
	const key = "LOG_SQL_CLICKHOUSE_TTL_DAYS"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	days, err := clickHouseLogTTLDays()
	require.NoError(t, err)
	require.Zero(t, days)
	for _, raw := range []string{"", "-1", "typo"} {
		t.Setenv(key, raw)
		_, err = clickHouseLogTTLDays()
		require.Error(t, err)
	}
	for _, raw := range []string{"0", "30"} {
		t.Setenv(key, raw)
		days, err = clickHouseLogTTLDays()
		require.NoError(t, err)
		actual, err := logTTLDaysFromEngine("MergeTree()" + clickHouseLogTTLClause(days))
		require.NoError(t, err)
		require.Equal(t, days, actual)
	}
	actual, err := logTTLDaysFromEngine("MergeTree() TTL toDateTime(created_at) + toIntervalDay(30) SETTINGS index_granularity = 8192")
	require.NoError(t, err)
	require.Equal(t, 30, actual)
	_, err = logTTLDaysFromEngine("MergeTree() TTL custom")
	require.Error(t, err)
	t.Setenv("LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN", "false")
	require.Error(t, checkTTLReduction(30, 7))
	require.Error(t, checkTTLReduction(30, 0))
	require.NoError(t, checkTTLReduction(30, 30))
	require.NoError(t, checkTTLReduction(0, 7))
	t.Setenv("LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN", "true")
	require.NoError(t, checkTTLReduction(30, 7))
	require.NoError(t, checkTTLReduction(30, 0))
}

func TestClickHouseLogPoolAndTarget(t *testing.T) {
	setupLogWriterTestDB(t)
	db, err := LOG_DB.DB()
	require.NoError(t, err)
	old := common.LogDatabaseType()
	defer common.SetLogDatabaseType(old)
	t.Setenv("SQL_MAX_OPEN_CONNS", "47")
	t.Setenv("LOG_SQL_MAX_OPEN_CONNS", "")
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	configureLogPool(db)
	require.Equal(t, 24, db.Stats().MaxOpenConnections)
	t.Setenv("LOG_SQL_MAX_OPEN_CONNS", "12")
	configureLogPool(db)
	require.Equal(t, 12, db.Stats().MaxOpenConnections)
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	configureLogPool(db)
	require.Equal(t, 47, db.Stats().MaxOpenConnections)
	require.ErrorContains(t, verifyLogTarget("logs", "default"), "log database split")
	require.NoError(t, verifyLogTarget("logs", "logs"))
}
