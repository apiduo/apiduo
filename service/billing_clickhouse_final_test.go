package service

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/gorm"
)

func isolatedBillingClickHouseDSN(parsed url.URL, name string) string {
	parsed.Path = "/" + name
	query := parsed.Query()
	query.Del("database")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func TestBillingClickHouseIsolatedDatabaseDSN(t *testing.T) {
	source, err := url.Parse("clickhouse://127.0.0.1:9000/default?database=someone_else&dial_timeout=5s")
	require.NoError(t, err)
	isolated, err := url.Parse(isolatedBillingClickHouseDSN(*source, "newapi_billing_123"))
	require.NoError(t, err)
	assert.Equal(t, "/newapi_billing_123", isolated.Path)
	assert.False(t, isolated.Query().Has("database"))
	assert.Equal(t, "5s", isolated.Query().Get("dial_timeout"))
}

// 先验证隔离连接的实际落点，再允许建旧表或调用 InitLogDB 迁移。
func setupBillingClickHouse(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	dsn := os.Getenv("AUDIT_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("AUDIT_CLICKHOUSE_DSN is not configured")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback(), "database tests only permit loopback instances")
	admin, err := gorm.Open(clickhouse.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	name := fmt.Sprintf("newapi_billing_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })

	mainDB := setupBillingTestDB(t)
	mainSQL, err := mainDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, mainSQL.Close()) })
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster := common.IsMasterNode
	t.Cleanup(func() {
		common.SetDatabaseTypes(previousMain, previousLog)
		common.IsMasterNode = previousMaster
	})
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.IsMasterNode = true
	isolatedDSN := isolatedBillingClickHouseDSN(*parsed, name)
	db, err := gorm.Open(clickhouse.Open(isolatedDSN), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	var database string
	require.NoError(t, db.Raw("SELECT currentDatabase()").Scan(&database).Error)
	require.Equal(t, name, database)
	t.Setenv("LOG_SQL_DSN", isolatedDSN)
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	return db, name
}

func initBillingClickHouseLogs(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, tryInitBillingClickHouseLogs(t, name))
}

func tryInitBillingClickHouseLogs(t *testing.T, name string) error {
	t.Helper()
	previous := model.LOG_DB
	initErr := model.InitLogDB()
	if model.LOG_DB == nil || model.LOG_DB == previous {
		require.Error(t, initErr)
		return initErr
	}
	logSQL, err := model.LOG_DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, logSQL.Close()) })
	var database, version string
	require.NoError(t, model.LOG_DB.Raw("SELECT currentDatabase(), version()").Row().Scan(&database, &version))
	require.Equal(t, name, database)
	t.Logf("log database: clickhouse %s", version)
	return initErr
}

func TestBillingClickHouseFinal(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	initBillingClickHouseLogs(t, name)
	var leftovers []string
	require.NoError(t, db.Raw("SELECT name FROM system.tables WHERE database = currentDatabase() AND name IN ('logs_replacing_staging', 'logs_order_backup', 'logs_mergetree_backup')").Scan(&leftovers).Error)
	assert.Empty(t, leftovers)
	verifyBillingErrorQuota(t, "2026-10")
}

func TestBillingClickHouseFinalAuditReadiness(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, db.Exec("RENAME TABLE audit_logs TO saved_audit_logs").Error)
	common.IsMasterNode = false
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "audit_logs missing")
	common.IsMasterNode = true
	initBillingClickHouseLogs(t, name)
	common.IsMasterNode = false
	initBillingClickHouseLogs(t, name)

	require.NoError(t, db.Exec("ALTER TABLE audit_logs DROP COLUMN other").Error)
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "audit_logs missing required column other")
	common.IsMasterNode = true
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "audit_logs missing required column other")
}

func TestBillingClickHouseFinalOrdinary(t *testing.T) {
	admin, name := setupBillingClickHouse(t)
	name += "_ordinary"
	pool, err := admin.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(t.Context(), "SET allow_deprecated_database_ordinary = 1")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "CREATE DATABASE "+name+" ENGINE = Ordinary")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })
	target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	t.Setenv("LOG_SQL_DSN", isolatedBillingClickHouseDSN(*target, name))
	initBillingClickHouseLogs(t, name)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, model.LOG_DB.Exec("RENAME TABLE logs TO fresh_logs").Error)
	require.NoError(t, model.LOG_DB.Exec(oldBillingClickHouseLogDDL).Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "requires an Atomic database")
	var staging uint8
	require.NoError(t, model.LOG_DB.Raw("EXISTS TABLE logs_replacing_staging").Row().Scan(&staging))
	assert.Zero(t, staging)
}

func TestBillingClickHouseFinalSameSecondRetries(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })

	ctx := t.Context()
	start, end, err := BillingPeriodBounds("2026-09")
	require.NoError(t, err)
	events := []model.Log{
		{RequestId: "retry-1", ChannelId: 3, Type: model.LogTypeConsume, Quota: 100000},
		{RequestId: "retry-1", ChannelId: 1, Type: model.LogTypeError, Quota: 9999999},
		{RequestId: "retry-2", ChannelId: 2, Type: model.LogTypeError, Quota: 9999999},
		{RequestId: "retry-2", ChannelId: 2, Type: model.LogTypeConsume, Quota: 200000},
	}
	for i := range events {
		log := &events[i]
		log.UserId, log.CreatedAt = 8, start+60
		log.Username, log.ModelName, log.Group = "retry", "m", "vip"
		log.TokenId, log.TokenName, log.UseTimeMs = 9, "token", 321
		log.Ip, log.UseTime, log.IsStream = "192.0.2.1", 1, true
		log.CodingSubscriptionId, log.CodingSeatId, log.CodingTokenId = 10, 11, 12
		log.UpstreamRequestId, log.Other = "up-"+log.RequestId, `{"request_path":"/v1/messages"}`
		log.CodingOriginRequestId, log.CodingEventKind = log.RequestId, 1
	}
	// 两种落库顺序分别重放消费和失败，保持每次投递独立。
	for _, i := range []int{0, 1, 0, 2, 3, 2} {
		log := events[i]
		log.Content = "excluded from billing"
		require.NoError(t, db.Omit("task_event_key").Create(&log).Error)
	}
	var physical, logical uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs").Scan(&physical).Error)
	require.EqualValues(t, 6, physical)
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL").Scan(&logical).Error)
	require.EqualValues(t, 4, logical)

	summary, err := model.SummarizeUserLogsForBilling(ctx, 8, start, end)
	require.NoError(t, err)
	assert.Equal(t, []model.BillingSummaryRow{{ModelName: "m", UseGroup: "vip", Requests: 2, Errors: 2, Quota: 300000}}, summary)
	users, err := model.SummarizeUserLogsByUser(ctx, start, end)
	require.NoError(t, err)
	assert.Equal(t, []model.BillingUserTotal{{UserId: 8, Requests: 2, Errors: 2, Quota: 300000}}, users)

	var cursor model.BillingLineCursor
	var paged, streamed []string
	type event struct {
		requestID string
		logType   int
	}
	var ascending []event
	for range len(events) {
		page, err := model.ListUserLogsForBilling(ctx, 8, start, end, model.BillingLineFilter{}, cursor, 1)
		require.NoError(t, err)
		require.Len(t, page, 1)
		log := page[0]
		ascending = append(ascending, event{log.RequestId, log.Type})
		next := model.BillingLineCursorFromLog(log)
		require.True(t, next.Valid)
		require.NotZero(t, next.EventKey)
		if next.RequestId == cursor.RequestId {
			assert.Greater(t, next.EventKey, cursor.EventKey)
		}
		cursor = ParseBillingLineCursor(FormatBillingLineCursor(next))
		require.Equal(t, next, cursor)
		encoded, err := common.Marshal(log)
		require.NoError(t, err)
		paged = append(paged, string(encoded))
	}
	last, err := model.ListUserLogsForBilling(ctx, 8, start, end, model.BillingLineFilter{}, cursor, 1)
	require.NoError(t, err)
	assert.Empty(t, last)
	var want []string
	for _, log := range events {
		encoded, err := common.Marshal(log)
		require.NoError(t, err)
		want = append(want, string(encoded))
	}
	assert.ElementsMatch(t, want, paged)
	require.NoError(t, model.StreamUserLogsForBilling(ctx, 8, start, end, model.BillingLineFilter{}, func(log *model.Log) error {
		encoded, err := common.Marshal(log)
		if err != nil {
			return err
		}
		streamed = append(streamed, string(encoded))
		return nil
	}))
	assert.Equal(t, paged, streamed)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	filter := model.LogFilter{UserId: 8, StartTimestamp: start, EndTimestamp: end - 1}
	var listed, exported []event
	for offset := range len(events) {
		rows, total, err := model.GetAllLogs(filter, offset, 1)
		require.NoError(t, err)
		require.EqualValues(t, 4, total)
		require.Len(t, rows, 1)
		item := event{rows[0].RequestId, rows[0].Type}
		assert.Equal(t, ascending[len(events)-1-offset], item)
		listed = append(listed, item)
	}
	require.NoError(t, model.StreamUserLogs(ctx, 8, filter, func(log *model.Log) error {
		exported = append(exported, event{log.RequestId, log.Type})
		return nil
	}))
	assert.Equal(t, listed, exported)
	filtered, err := model.ListUserLogsForBilling(ctx, 8, start, end, model.BillingLineFilter{RequestId: "retry-1"}, model.BillingLineCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, filtered, 2)
	assert.ElementsMatch(t, []int{model.LogTypeConsume, model.LogTypeError}, []int{filtered[0].Type, filtered[1].Type})

	statement, created, err := BuildBillingStatement(ctx, "2026-09", 8, "retry",
		BillingSnapshot{QuotaPerUnit: 500000, SettleRate: 7.3, Currency: "CNY"})
	require.NoError(t, err)
	require.True(t, created)
	assert.EqualValues(t, 300000, statement.TotalQuota)
	assert.Equal(t, "4.380000", statement.TotalAmount)
	assert.Equal(t, 4, statement.Requests)
	assert.Equal(t, 2, statement.Errors)
	failures, err := model.ListBillingStatementLines(statement.Id, model.BillingLineFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Len(t, failures, 2)
	for _, line := range failures {
		assert.Zero(t, line.Quota)
		assert.Equal(t, "0.000000", line.Amount)
	}
}

const oldBillingClickHouseLogDDL = `CREATE TABLE logs (
		id Int64 DEFAULT 0, user_id Int32 DEFAULT 0, created_at Int64 DEFAULT 0, type Int32 DEFAULT 0,
		content String DEFAULT '', username String DEFAULT '', token_name String DEFAULT '', model_name String DEFAULT '',
		quota Int32 DEFAULT 0, prompt_tokens Int32 DEFAULT 0, completion_tokens Int32 DEFAULT 0,
		use_time Int32 DEFAULT 0, use_time_ms Int32 DEFAULT 0, is_stream UInt8 DEFAULT 0,
		channel_id Int32 DEFAULT 0, token_id Int32 DEFAULT 0, ` + "`group`" + ` String DEFAULT '',
		ip String DEFAULT '', request_id String DEFAULT '', upstream_request_id String DEFAULT '', other String DEFAULT '',
		coding_subscription_id Int64 DEFAULT 0, coding_seat_id Int64 DEFAULT 0, coding_token_id Int64 DEFAULT 0,
		coding_origin_request_id String DEFAULT '', coding_event_kind Int32 DEFAULT 0
	) ENGINE = ReplacingMergeTree()
	PARTITION BY toYYYYMM(toDateTime(created_at))
	ORDER BY (created_at, request_id)`

func TestBillingClickHouseFinalOrderMigration(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, db.Exec("RENAME TABLE logs TO interrupted_snapshot").Error)
	require.NoError(t, db.Exec(oldBillingClickHouseLogDDL).Error)
	require.NoError(t, db.Exec("CREATE TABLE logs_mergetree_backup (marker UInt8) ENGINE = Memory").Error)
	// 旧键 staging 可能是其他迁移者交换出的完整旧表，不能当作未完成的快照。
	require.NoError(t, db.Exec("CREATE TABLE logs_replacing_staging AS logs").Error)
	require.NoError(t, db.Table("logs_replacing_staging").Omit("task_event_key").Create(&model.Log{RequestId: "stale", CreatedAt: 1790000000}).Error)
	stopped := name + ".logs"
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+stopped).Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+stopped).Error) })
	consume := model.Log{UserId: 8, CreatedAt: 1790000000, RequestId: "legacy", Type: model.LogTypeConsume, Quota: 100000}
	failure := consume
	failure.Type, failure.Quota = model.LogTypeError, 9999999
	for _, log := range []model.Log{consume, failure, consume} {
		require.NoError(t, db.Omit("task_event_key").Create(&log).Error)
	}
	var physical uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs").Scan(&physical).Error)
	require.EqualValues(t, 3, physical)

	target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	query := target.Query()
	query.Set("final", "1")
	target.RawQuery = query.Encode()
	t.Setenv("LOG_SQL_DSN", target.String())
	common.IsMasterNode = false
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "logs not ready")
	var setting, implicitCount uint64
	require.NoError(t, model.LOG_DB.Raw("SELECT toUInt64(getSetting('final'))").Scan(&setting).Error)
	require.EqualValues(t, 1, setting)
	require.NoError(t, model.LOG_DB.Raw("SELECT count() FROM logs").Scan(&implicitCount).Error)
	require.EqualValues(t, 1, implicitCount)
	common.IsMasterNode = true
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "LOG_SQL_CLICKHOUSE_MIGRATE=true")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "refusing to drop logs_replacing_staging")
	var preserved []string
	require.NoError(t, db.Raw("SELECT request_id FROM logs_replacing_staging").Scan(&preserved).Error)
	require.Equal(t, []string{"stale"}, preserved)
	require.NoError(t, db.Exec("RENAME TABLE logs_replacing_staging TO saved_legacy").Error)
	// 新键 staging 只含 logs 的子集，允许重建。
	require.NoError(t, db.Exec("RENAME TABLE interrupted_snapshot TO logs_replacing_staging").Error)
	require.NoError(t, db.Table("logs_replacing_staging").Omit("task_event_key").Create(&consume).Error)

	var firstDDL, firstBackup, firstUUID string
	for attempt := range 2 {
		initBillingClickHouseLogs(t, name)
		t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
		var engine, sortingKey, uuid string
		require.NoError(t, db.Raw("SELECT engine, sorting_key, toString(uuid) FROM system.tables WHERE database = currentDatabase() AND name = 'logs'").Row().Scan(&engine, &sortingKey, &uuid))
		require.Equal(t, "ReplacingMergeTree", engine)
		require.True(t, strings.HasPrefix(sortingKey, "created_at, request_id, cityHash64("), sortingKey)
		var ddl, backup string
		require.NoError(t, db.Raw("SHOW CREATE TABLE logs").Scan(&ddl).Error)
		require.Contains(t, ddl, "ReplacingMergeTree")
		require.Contains(t, ddl, "ORDER BY (created_at, request_id, cityHash64(")
		require.NoError(t, db.Raw("SHOW CREATE TABLE logs_order_backup").Scan(&backup).Error)
		stopped = name + ".logs_order_backup"
		require.Contains(t, backup, "ORDER BY (created_at, request_id)")
		if attempt == 0 {
			firstDDL, firstBackup, firstUUID = ddl, backup, uuid
		} else {
			assert.Equal(t, firstUUID, uuid)
			assert.Equal(t, firstDDL, ddl)
			assert.Equal(t, firstBackup, backup)
		}
		var prior string
		require.NoError(t, db.Raw("SHOW CREATE TABLE logs_mergetree_backup").Scan(&prior).Error)
		assert.Contains(t, prior, "marker")
		var staging uint64
		require.NoError(t, db.Raw("SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'logs_replacing_staging'").Scan(&staging).Error)
		assert.Zero(t, staging)
		var kept []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs FINAL ORDER BY type").Scan(&kept).Error)
		assert.Equal(t, []model.Log{consume, failure}, kept)
	}
	common.IsMasterNode = false
	initBillingClickHouseLogs(t, name)
}

func limitBillingClickHouseDistinct(t *testing.T) {
	t.Helper()
	target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	query := target.Query()
	query.Set("max_rows_in_distinct", "1")
	query.Set("distinct_overflow_mode", "break")
	query.Set("optimize_distinct_in_order", "0")
	target.RawQuery = query.Encode()
	t.Setenv("LOG_SQL_DSN", target.String())
}

func TestBillingClickHouseFinalStagingOnlyEventsBlocked(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, db.Exec("RENAME TABLE logs TO logs_replacing_staging").Error)
	require.NoError(t, db.Exec(oldBillingClickHouseLogDDL).Error)
	consume := model.Log{UserId: 8, CreatedAt: 1790000000, RequestId: "same", Type: model.LogTypeConsume, Quota: 100000}
	failure := consume
	failure.Type, failure.Quota = model.LogTypeError, 0
	// 旧表在停机期间已合并，只有交换前的快照仍保留失败事件。
	require.NoError(t, db.Omit("task_event_key").Create(&consume).Error)
	require.NoError(t, db.Table("logs_replacing_staging").Omit("task_event_key").Create(&[]model.Log{consume, failure}).Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	t.Run("distinct overflow must not authorize drop", func(t *testing.T) {
		limitBillingClickHouseDistinct(t)
		err := tryInitBillingClickHouseLogs(t, name)
		require.Error(t, err)
		require.True(t, strings.Contains(err.Error(), "Limit for DISTINCT") || strings.Contains(err.Error(), "refusing to drop"), "%v", err)
		var retained []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs_replacing_staging ORDER BY type SETTINGS final = 0").Scan(&retained).Error)
		require.Equal(t, []model.Log{consume, failure}, retained)
	})
	err := tryInitBillingClickHouseLogs(t, name)
	require.ErrorContains(t, err, "1 events missing from logs")
	assert.ErrorContains(t, err, "refusing to drop")
	var staged, old, migrated []model.Log
	require.NoError(t, db.Raw("SELECT * FROM logs_replacing_staging ORDER BY type SETTINGS final = 0").Scan(&staged).Error)
	require.Equal(t, []model.Log{consume, failure}, staged)
	require.NoError(t, db.Raw("SELECT * FROM logs SETTINGS final = 0").Scan(&old).Error)
	require.Equal(t, []model.Log{consume}, old)
	require.NoError(t, db.Exec("RENAME TABLE logs_replacing_staging TO saved_snapshot").Error)
	initBillingClickHouseLogs(t, name)
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&migrated).Error)
	assert.Equal(t, []model.Log{consume}, migrated)
}

func setupBillingClickHouseStagingTail(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	var key string
	require.NoError(t, db.Raw("SELECT sorting_key FROM system.tables WHERE database = currentDatabase() AND name = 'logs'").Row().Scan(&key))
	// 一行一个粒度，单线程分块读。前 128 行相同，最后一行仅存在于快照中。
	require.NoError(t, db.Exec("CREATE TABLE logs_replacing_staging AS logs ENGINE = ReplacingMergeTree ORDER BY ("+key+") SETTINGS index_granularity = 1").Error)
	require.NoError(t, db.Exec("RENAME TABLE logs TO fresh_logs").Error)
	require.NoError(t, db.Exec(oldBillingClickHouseLogDDL).Error)
	const events = " (created_at, request_id, type, quota) SELECT 1700000000 + number, 'leaf', 2, number FROM numbers"
	require.NoError(t, db.Exec("INSERT INTO logs"+events+"(128)").Error)
	require.NoError(t, db.Exec("INSERT INTO logs_replacing_staging"+events+"(129)").Error)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	return db, name
}

func TestBillingClickHouseFinalStagingSessionFilters(t *testing.T) {
	db, name := setupBillingClickHouseStagingTail(t)
	const identity = "SELECT concat(toString(uuid), create_table_query) FROM system.tables WHERE database = currentDatabase() AND name IN ('logs', 'logs_replacing_staging') ORDER BY name"
	var before []string
	require.NoError(t, db.Raw(identity).Scan(&before).Error)
	require.Len(t, before, 2)
	for _, tc := range []struct {
		label, setting, value string
	}{
		{"staging", "additional_table_filters", "{'logs_replacing_staging':'quota < 128'}"},
		{"qualified staging", "additional_table_filters", "{'" + name + ".logs_replacing_staging':'quota < 128'}"},
		{"result", "additional_result_filter", "1 = 1"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
			require.NoError(t, err)
			query := target.Query()
			query.Set(tc.setting, tc.value)
			target.RawQuery = query.Encode()
			t.Setenv("LOG_SQL_DSN", target.String())
			err = tryInitBillingClickHouseLogs(t, name)
			require.ErrorContains(t, err, tc.setting)
			var rows uint64
			var last int32
			const snapshot = "SELECT count(), max(quota) FROM logs_replacing_staging SETTINGS final = 0"
			if tc.setting == "additional_table_filters" {
				require.NoError(t, model.LOG_DB.Raw(snapshot).Row().Scan(&rows, &last))
				require.EqualValues(t, 128, rows)
				require.EqualValues(t, 127, last)
			} else {
				var filter string
				require.NoError(t, model.LOG_DB.Raw("SELECT getSetting('additional_result_filter')").Row().Scan(&filter))
				require.Equal(t, tc.value, filter)
			}
			var after []string
			require.NoError(t, db.Raw(identity).Scan(&after).Error)
			require.Equal(t, before, after)
			require.NoError(t, db.Raw(snapshot).Row().Scan(&rows, &last))
			require.EqualValues(t, 129, rows)
			require.EqualValues(t, 128, last)
			require.NoError(t, db.Raw("SELECT count(), max(quota) FROM logs SETTINGS final = 0").Row().Scan(&rows, &last))
			require.EqualValues(t, 128, rows)
			require.EqualValues(t, 127, last)
		})
	}
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "1 events missing from logs")
}

func TestBillingClickHouseFinalStagingLeafReadOverflow(t *testing.T) {
	db, name := setupBillingClickHouseStagingTail(t)
	target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
	require.NoError(t, err)
	query := target.Query()
	query.Set("max_rows_to_read_leaf", "128")
	query.Set("read_overflow_mode_leaf", "break")
	query.Set("max_block_size", "1")
	query.Set("max_threads", "1")
	query.Set("optimize_read_in_order", "0")
	target.RawQuery = query.Encode()
	t.Setenv("LOG_SQL_DSN", target.String())
	err = tryInitBillingClickHouseLogs(t, name)
	require.ErrorContains(t, err, "check ClickHouse log events missing from logs")
	require.ErrorContains(t, err, "code: 158")
	require.ErrorContains(t, err, "leaf")
	var limit, visible uint64
	var mode string
	require.NoError(t, model.LOG_DB.Raw("SELECT toUInt64(getSetting('max_rows_to_read_leaf')), toString(getSetting('read_overflow_mode_leaf'))").Row().Scan(&limit, &mode))
	require.EqualValues(t, 128, limit)
	require.Equal(t, "break", mode)
	const countRows = "SELECT count(), max(quota) FROM logs_replacing_staging SETTINGS final = 0"
	var last int32
	require.NoError(t, model.LOG_DB.Raw(countRows).Row().Scan(&visible, &last))
	require.Less(t, last, int32(128))
	t.Logf("leaf limit=%d mode=%s visible=%d last=%d; migration: %v", limit, mode, visible, last, err)
	require.NoError(t, db.Raw(countRows).Row().Scan(&visible, &last))
	require.EqualValues(t, 129, visible)
	assert.EqualValues(t, 128, last)
}

func TestBillingClickHouseFinalMigrationWithExpiredHistory(t *testing.T) {
	for _, initialTTL := range []string{"0", "7"} {
		t.Run("initial_ttl_"+initialTTL, func(t *testing.T) {
			db, name := setupBillingClickHouse(t)
			require.NoError(t, db.Exec(oldBillingClickHouseLogDDL).Error)
			old := model.Log{CreatedAt: 1600000000, RequestId: "expired", Type: model.LogTypeConsume, Quota: 42}
			current := model.Log{CreatedAt: time.Now().Unix(), RequestId: "current", Type: model.LogTypeConsume, Quota: 43}
			require.NoError(t, db.Omit("task_event_key").Create(&[]model.Log{old, current}).Error)
			t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", initialTTL)
			t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
			initBillingClickHouseLogs(t, name)
			var firstDDL string
			require.NoError(t, db.Raw("SHOW CREATE TABLE logs").Row().Scan(&firstDDL))
			if initialTTL == "0" {
				require.NotContains(t, firstDDL, "TTL ")
			} else {
				require.Contains(t, firstDDL, "TTL toDateTime(created_at) + toIntervalDay(7)")
			}
			var firstFresh []model.Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE request_id = 'current'").Scan(&firstFresh).Error)
			require.Equal(t, []model.Log{current}, firstFresh)
			var backup []model.Log
			require.NoError(t, db.Raw("SELECT * FROM logs_order_backup ORDER BY created_at SETTINGS final = 0").Scan(&backup).Error)
			require.Equal(t, []model.Log{old, current}, backup)
			// 分步用例在启用 TTL 前检查补偿完整性，直接启用用例覆盖真实升级顺序。
			if initialTTL == "0" {
				var beforeTTL []model.Log
				require.NoError(t, db.Raw("SELECT * FROM logs FINAL ORDER BY created_at").Scan(&beforeTTL).Error)
				require.Equal(t, []model.Log{old, current}, beforeTTL)
			}
			t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
			t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "7")
			initBillingClickHouseLogs(t, name)
			var ddl string
			require.NoError(t, db.Raw("SHOW CREATE TABLE logs").Row().Scan(&ddl))
			require.Contains(t, ddl, "TTL toDateTime(created_at) + toIntervalDay(7)")
			var fresh []model.Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE request_id = 'current'").Scan(&fresh).Error)
			require.Equal(t, []model.Log{current}, fresh)
			require.NoError(t, db.Exec("OPTIMIZE TABLE logs FINAL").Error)
			var kept []model.Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&kept).Error)
			assert.Equal(t, []model.Log{current}, kept)
		})
	}
}

func TestBillingClickHouseFinalExchangeRecovery(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	initBillingClickHouseLogs(t, name)
	// 模拟交换完成但未补偿：新表只有快照，旧表还有一条时间更早的迟到记录。
	stagingDDL := strings.Replace(oldBillingClickHouseLogDDL, "CREATE TABLE logs", "CREATE TABLE logs_replacing_staging", 1)
	require.NoError(t, db.Exec(stagingDDL).Error)
	snapshot := model.Log{UserId: 8, CreatedAt: 1790000000, RequestId: "snapshot", Type: model.LogTypeConsume, Quota: 100000}
	late := model.Log{UserId: 8, CreatedAt: 1789999999, RequestId: "late", Type: model.LogTypeConsume, Quota: 200000}
	require.NoError(t, db.Omit("task_event_key").Create(&snapshot).Error)
	require.NoError(t, db.Table("logs_replacing_staging").Omit("task_event_key").Create(&[]model.Log{snapshot, late}).Error)
	common.IsMasterNode = false
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "migration pending")
	common.IsMasterNode = true
	require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "LOG_SQL_CLICKHOUSE_MIGRATE=true")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })
	require.NoError(t, db.Exec("CREATE TABLE logs_order_backup (marker UInt8) ENGINE = Memory").Error)
	for range 2 {
		require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "logs_order_backup already exists")
		var physical []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs SETTINGS final = 0").Scan(&physical).Error)
		assert.Equal(t, []model.Log{snapshot}, physical)
	}
	require.NoError(t, db.Exec("RENAME TABLE logs_order_backup TO saved_backup").Error)
	t.Run("filtered staging cannot authorize recovery", func(t *testing.T) {
		target, err := url.Parse(os.Getenv("LOG_SQL_DSN"))
		require.NoError(t, err)
		query := target.Query()
		query.Set("additional_table_filters", "{'logs_replacing_staging':'quota < 200000'}")
		target.RawQuery = query.Encode()
		t.Setenv("LOG_SQL_DSN", target.String())
		require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "additional_table_filters")
		var kept, staged []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs SETTINGS final = 0").Scan(&kept).Error)
		assert.Equal(t, []model.Log{snapshot}, kept, "拒绝恢复时不得先复制快照")
		require.NoError(t, db.Raw("SELECT * FROM logs_replacing_staging ORDER BY created_at SETTINGS final = 0").Scan(&staged).Error)
		assert.Equal(t, []model.Log{late, snapshot}, staged)
	})
	t.Run("distinct overflow must not authorize rename", func(t *testing.T) {
		limitBillingClickHouseDistinct(t)
		err := tryInitBillingClickHouseLogs(t, name)
		require.ErrorContains(t, err, "check missing ClickHouse log events")
		require.ErrorContains(t, err, "DISTINCT")
		var retained []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs_replacing_staging ORDER BY created_at SETTINGS final = 0").Scan(&retained).Error)
		require.Equal(t, []model.Log{late, snapshot}, retained)
	})
	for range 2 {
		initBillingClickHouseLogs(t, name)
		t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
		var kept []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs FINAL ORDER BY created_at").Scan(&kept).Error)
		assert.Equal(t, []model.Log{late, snapshot}, kept)
		var tables []string
		require.NoError(t, db.Raw("SELECT name FROM system.tables WHERE database = currentDatabase() AND name IN ('logs_order_backup', 'logs_replacing_staging')").Scan(&tables).Error)
		assert.Equal(t, []string{"logs_order_backup"}, tables)
	}
}

func TestBillingClickHouseFinalBackupConflict(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	// 同时缺列的历史表也应原样保留到冲突解除。
	oldDDL := strings.Replace(oldBillingClickHouseLogDDL, "use_time_ms Int32 DEFAULT 0, ", "", 1)
	require.NoError(t, db.Exec(oldDDL).Error)
	stopped := name + ".logs"
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+stopped).Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+stopped).Error) })
	entry := model.Log{UserId: 8, CreatedAt: 1790000000, RequestId: "original", Type: model.LogTypeConsume, Quota: 100000}
	require.NoError(t, db.Omit("task_event_key", "use_time_ms").Create(&entry).Error)
	require.NoError(t, db.Exec("CREATE TABLE logs_order_backup (marker UInt8) ENGINE = Memory").Error)
	require.NoError(t, db.Exec("INSERT INTO logs_order_backup SELECT toUInt8(42)").Error)
	const tableIDs = "SELECT toString(uuid) FROM system.tables WHERE database = currentDatabase() AND name IN ('logs', 'logs_order_backup') ORDER BY name"
	var before []string
	require.NoError(t, db.Raw(tableIDs).Scan(&before).Error)
	require.Len(t, before, 2)
	for range 2 {
		require.ErrorContains(t, tryInitBillingClickHouseLogs(t, name), "logs_order_backup already exists")
		var after []string
		require.NoError(t, db.Raw(tableIDs).Scan(&after).Error)
		assert.Equal(t, before, after)
		var ddl string
		require.NoError(t, db.Raw("SHOW CREATE TABLE logs").Scan(&ddl).Error)
		assert.NotContains(t, ddl, "use_time_ms")
		var staging uint8
		require.NoError(t, db.Raw("EXISTS TABLE logs_replacing_staging").Row().Scan(&staging))
		assert.Zero(t, staging)
		var count, marker uint64
		require.NoError(t, db.Raw("SELECT count(), sum(marker) FROM logs_order_backup").Row().Scan(&count, &marker))
		assert.EqualValues(t, 1, count)
		assert.EqualValues(t, 42, marker)
		var original []model.Log
		require.NoError(t, db.Raw("SELECT * FROM logs SETTINGS final = 0").Scan(&original).Error)
		assert.Equal(t, []model.Log{entry}, original)
	}
	require.NoError(t, db.Exec("RENAME TABLE logs_order_backup TO saved_backup").Error)
	initBillingClickHouseLogs(t, name)
	stopped = name + ".logs_order_backup"
	var kept []model.Log
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&kept).Error)
	assert.Equal(t, []model.Log{entry}, kept)
}

func TestBillingClickHouseFinalMissingLogsWithMigrationResidue(t *testing.T) {
	db, name := setupBillingClickHouse(t)
	for _, table := range []string{"logs_replacing_staging", "logs_mergetree_backup", "logs_order_backup"} {
		require.NoError(t, db.Exec("CREATE TABLE "+table+" (marker UInt8) ENGINE = Memory").Error)
		require.NoError(t, db.Exec("INSERT INTO "+table+" SELECT toUInt8(42)").Error)
		err := tryInitBillingClickHouseLogs(t, name)
		require.ErrorContains(t, err, "manual recovery required")
		assert.ErrorContains(t, err, table)
		var exists uint8
		require.NoError(t, db.Raw("EXISTS TABLE logs").Row().Scan(&exists))
		require.Zero(t, exists)
		var marker uint8
		require.NoError(t, db.Raw("SELECT marker FROM "+table).Row().Scan(&marker))
		assert.EqualValues(t, 42, marker)
		require.NoError(t, db.Exec("RENAME TABLE "+table+" TO saved_"+table).Error)
	}
	initBillingClickHouseLogs(t, name)
}
