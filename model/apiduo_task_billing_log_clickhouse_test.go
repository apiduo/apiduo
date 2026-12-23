package model

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func clickHouseLogTestURL(dsn string) (*url.URL, error) {
	target, err := url.Parse(dsn)
	if err != nil || !isClickHouseDSN(dsn) || !net.ParseIP(target.Hostname()).IsLoopback() {
		return nil, errors.New("database tests require a loopback IP")
	}
	// 管理连接使用原 DSN，驱动还会从查询参数追加地址。
	query, err := url.ParseQuery(target.RawQuery)
	if err != nil || query.Has("hosts") || query.Has("alt_hosts") {
		return nil, errors.New("database tests reject alternate hosts or malformed parameters")
	}
	opts, err := clickhouse.ParseDSN(normalizeClickHouseDSN(dsn))
	if err != nil || opts.HTTPProxyURL != nil || len(opts.Addr) != 1 || opts.Addr[0] != target.Host {
		return nil, errors.New("database tests require a single loopback address")
	}
	return target, nil
}

func isolatedClickHouseLogTestDSN(t *testing.T, dsn, name string) string {
	t.Helper()
	target, err := clickHouseLogTestURL(dsn)
	require.NoError(t, err)
	target.Path = "/" + name
	query := target.Query()
	query.Del("database")
	target.RawQuery = query.Encode()
	return target.String()
}

func requireClickHouseLogTestDatabase(t *testing.T, db *gorm.DB, name string) {
	t.Helper()
	var database, version string
	require.NoError(t, db.Raw("SELECT currentDatabase(), version()").Row().Scan(&database, &version))
	require.Equal(t, name, database)
	t.Logf("log database: clickhouse %s", version)
}

func TestLogClickHouseIsolatedDSN(t *testing.T) {
	target := isolatedClickHouseLogTestDSN(t, "clickhouse://127.0.0.1:9000/default?database=other&dial_timeout=5s&database=again", "logs_test")
	assert.Equal(t, "clickhouse://127.0.0.1:9000/logs_test?dial_timeout=5s", target)
	assert.Equal(t, "clickhouse://[::1]:9000/logs_test", isolatedClickHouseLogTestDSN(t, "clickhouse://[::1]:9000/default", "logs_test"))
	for _, dsn := range []string{
		"clickhouse://127.0.0.1:9000/default?hosts=10.0.0.1:9000",
		"clickhouse://127.0.0.1:9000/default?alt_hosts=10.0.0.2:9000",
		"clickhouse://127.0.0.1:9000/default?%68osts=10.0.0.3%3A9000",
		"clickhouse://127.0.0.1:9000,127.0.0.2:9000/default",
		"clickhouse://10.0.0.4:9000/default",
		"http://127.0.0.1:8123/default?http_proxy=http%3A%2F%2F10.0.0.5%3A8080",
	} {
		_, err := clickHouseLogTestURL(dsn)
		assert.Error(t, err)
	}
}

func TestDeliverTaskLogLegacyMatchWindow(t *testing.T) {
	db := newLogStatsTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	entry := Log{UserId: 7, Type: LogTypeConsume, CreatedAt: 100, RequestId: "same", Quota: 100000}
	for _, tc := range []struct {
		at     int64
		quota  int
		found  bool
		offset int64
	}{
		{99, 100000, false, 0},
		{108, 100000, false, 0},
		{101, 1, false, 0},
		{107, 100000, true, 7},
		{101, 100000, true, 1},
		{100, 100000, true, 0},
	} {
		log := entry
		log.CreatedAt, log.Quota = tc.at, tc.quota
		require.NoError(t, db.Create(&log).Error)
		found, offset, err := clickHouseTaskLogMatch(db, &entry)
		require.NoError(t, err)
		assert.Equal(t, tc.found, found)
		assert.Equal(t, tc.offset, offset)
	}
}

func setupIsolatedClickHouseLogs(t *testing.T) (*gorm.DB, string, string) {
	t.Helper()
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		dsn = os.Getenv("AUDIT_CLICKHOUSE_DSN")
	}
	if dsn == "" {
		t.Skip("TEST_CLICKHOUSE_DSN and AUDIT_CLICKHOUSE_DSN are not configured")
	}
	name := fmt.Sprintf("newapi_task_logs_%d", time.Now().UnixNano())
	targetDSN := isolatedClickHouseLogTestDSN(t, dsn, name)
	admin, err := newClickHouseLogInserter(dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, admin.Close()) })
	require.NoError(t, admin.conn.Exec(t.Context(), "CREATE DATABASE "+name+" ENGINE = Atomic"))
	t.Cleanup(func() { assert.NoError(t, admin.conn.Exec(context.Background(), "DROP DATABASE "+name)) })

	main := newLogStatsTestDB(t)
	mainSQL, err := main.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, mainSQL.Close()) })
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		common.SetDatabaseTypes(previousMain, previousLog)
		initCol()
	})
	isolateLogWriter(t)
	t.Setenv("LOG_SQL_DSN", targetDSN)
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	db, kind, err := chooseDB("LOG_SQL_DSN", true)
	require.NoError(t, err)
	require.Equal(t, common.DatabaseTypeClickHouse, kind)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	requireClickHouseLogTestDatabase(t, db, name)
	LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, kind)
	initCol()
	return db, name, targetDSN
}

func TestDeliverTaskLogClickHouse(t *testing.T) {
	db, name, targetDSN := setupIsolatedClickHouseLogs(t)
	main := DB
	require.NoError(t, main.AutoMigrate(&TaskBillingLogOutbox{}, &BillingCompletionReceipt{}, &BillingStatement{}, &BillingStatementLine{}))
	exists, err := clickHouseLogTableExists("logs")
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, migrateClickHouseLogDB())
	exists, err = clickHouseLogTableExists("logs")
	require.NoError(t, err)
	require.True(t, exists)
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })

	t.Run("model usage and ops exclude replays", func(t *testing.T) {
		usageCacheMu.Lock()
		previousCache := usageCache
		usageCache = make(map[int]usageCacheEntry)
		usageCacheMu.Unlock()
		previousUnit := common.QuotaPerUnit
		common.QuotaPerUnit = 500000
		t.Cleanup(func() {
			common.QuotaPerUnit = previousUnit
			usageCacheMu.Lock()
			usageCache = previousCache
			usageCacheMu.Unlock()
		})
		now := common.GetTimestamp()
		consume := Log{UserId: 12, CreatedAt: now, RequestId: "ops", ModelName: "ops-model", ChannelId: 37,
			Type: LogTypeConsume, Quota: 100000, PromptTokens: 30, CompletionTokens: 12, UseTimeMs: 250, Other: "{}"}
		failure := consume
		failure.Type, failure.Content = LogTypeError, "status_code=503 unavailable"
		for range 2 {
			require.NoError(t, db.Omit("task_event_key").Create(&[]Log{consume, failure}).Error)
		}
		var physical uint64
		require.NoError(t, db.Raw("SELECT count() FROM logs WHERE request_id = 'ops' SETTINGS final = 0").Row().Scan(&physical))
		require.EqualValues(t, 4, physical)
		failures, err := ScanFailures(t.Context(), now, now-1)
		require.NoError(t, err)
		assert.Equal(t, FailureStat{Failures7d: 1, Failures30d: 1}, failures[consume.UserId])
		usage, total, err := GetModelUsage(7)
		require.NoError(t, err)
		assert.Equal(t, []ModelUsageRow{{ModelName: "ops-model", Tokens: 42, Calls: 1}}, usage)
		assert.EqualValues(t, 42, total)
		margins, err := ScanChannelMargins(t.Context(), now, now+1)
		require.NoError(t, err)
		require.Len(t, margins, 1)
		assert.Equal(t, 37, margins[0].ChannelId)
		assert.Equal(t, 1, margins[0].Requests)
		assert.InDelta(t, 0.2, margins[0].RevenueUSD, 1e-9)
		series, err := ScanOpsSeries(t.Context(), now, now+1, 60, "ops-model")
		require.NoError(t, err)
		require.Len(t, series, 1)
		assert.Equal(t, 1, series[0].Requests)
		assert.Equal(t, 1, series[0].Failures)
		breakdown, err := ScanOpsBreakdown(t.Context(), now, now+1, "model", "ops-model")
		require.NoError(t, err)
		require.Len(t, breakdown, 1)
		assert.Equal(t, 1, breakdown[0].Requests)
		assert.Equal(t, 1, breakdown[0].Failures)
		clusters, err := ScanErrorClusters(t.Context(), now, now+1, 10, "ops-model")
		require.NoError(t, err)
		require.Len(t, clusters, 1)
		assert.Equal(t, []StatusCodeCount{{Code: "503", Count: 1}}, clusters[0].StatusCodes)
	})

	october := time.Date(2026, 10, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	november := october.AddDate(0, 1, 0)
	lastSecond := november.Unix() - 1
	for i, order := range []string{"error-first", "consume-first"} {
		t.Run(order, func(t *testing.T) {
			consume := Log{UserId: 8 + i, CreatedAt: lastSecond, RequestId: order, ModelName: "m", Type: LogTypeConsume, Quota: 100000}
			failure := consume
			failure.Type, failure.Quota = LogTypeError, 9999999
			if order == "error-first" {
				require.NoError(t, db.Omit("task_event_key").Create(&failure).Error)
			}
			require.NoError(t, deliverTaskLog(db, &consume, order))
			require.Equal(t, lastSecond, consume.CreatedAt)
			if order == "consume-first" {
				require.NoError(t, db.Omit("task_event_key").Create(&failure).Error)
			}
			require.NoError(t, deliverTaskLog(db, &consume, order))
			assert.Equal(t, lastSecond, consume.CreatedAt)
			var physical uint64
			require.NoError(t, db.Raw("SELECT count() FROM logs WHERE request_id = ? SETTINGS final = 0", order).Scan(&physical).Error)
			assert.EqualValues(t, 2, physical)
			var kept []Log
			require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE request_id = ? ORDER BY type", order).Scan(&kept).Error)
			assert.Equal(t, []Log{consume, failure}, kept)
			rows, err := SummarizeUserLogsForBilling(t.Context(), consume.UserId, october.Unix(), november.Unix())
			require.NoError(t, err)
			assert.Equal(t, []BillingSummaryRow{{ModelName: "m", Requests: 1, Errors: 1, Quota: 100000}}, rows)
			rows, err = SummarizeUserLogsForBilling(t.Context(), consume.UserId, november.Unix(), november.AddDate(0, 1, 0).Unix())
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}

	t.Run("same amount different model stays pending", func(t *testing.T) {
		head := BillingStatement{UserId: 102, Period: "2026-10", Status: BillingStatusIssued}
		require.NoError(t, main.Create(&head).Error)
		const request = "different-model"
		entry := Log{UserId: 102, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: request, ModelName: "new", TokenName: "one", Quota: 100000}
		sibling := entry
		sibling.ModelName = "old"
		require.NoError(t, db.Omit("task_event_key").Create(&sibling).Error)
		require.NoError(t, main.Create(&BillingStatementLine{UserId: 102, StatementId: head.Id, CreatedAt: lastSecond, RequestId: request, Quota: 100000, Type: LogTypeConsume, ModelName: sibling.ModelName, TokenName: "one"}).Error)
		require.NoError(t, saveTaskLogIntent(main, 102, "task_initial:102", taskBillingPayload{InitialRequestID: request, Delta: entry}))
		require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 1), "metadata mismatch")
		var pending TaskBillingLogOutbox
		require.NoError(t, main.Where("task_id = ?", 102).First(&pending).Error)
		require.Zero(t, pending.DeliveredAt)
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id=? SETTINGS final=0", request).Scan(&stored).Error)
		assert.Equal(t, []Log{sibling}, stored)
	})
	t.Run("same projection different channel stays pending", func(t *testing.T) {
		head := BillingStatement{UserId: 103, Period: "2026-10", Status: BillingStatusPaid}
		require.NoError(t, main.Create(&head).Error)
		const request = "different-channel"
		entry := Log{UserId: 103, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: request, ChannelId: 19, Quota: 123}
		sibling := entry
		sibling.ChannelId++
		require.NoError(t, db.Omit("task_event_key").Create(&sibling).Error)
		require.NoError(t, main.Create(&BillingStatementLine{UserId: 103, StatementId: head.Id, CreatedAt: lastSecond, RequestId: request, Quota: 123, Type: LogTypeConsume}).Error)
		require.NoError(t, saveTaskLogIntent(main, 103, "task_initial:103", taskBillingPayload{InitialRequestID: request, Delta: entry}))
		require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 1), "no unique identical source event")
		var row TaskBillingLogOutbox
		require.NoError(t, main.Where("task_id = ?", 103).First(&row).Error)
		require.Zero(t, row.DeliveredAt)
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id=? SETTINGS final=0", request).Scan(&stored).Error)
		assert.Equal(t, []Log{sibling}, stored)
	})
	t.Run("wrong amount keeps issued event pending", func(t *testing.T) {
		head := BillingStatement{UserId: 101, Period: "2026-10", Status: BillingStatusIssued}
		require.NoError(t, main.Create(&head).Error)
		const request = "outbox-mismatch"
		entry := Log{UserId: 101, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: request, Quota: 100000}
		sibling := entry
		sibling.Quota = 10
		require.NoError(t, db.Omit("task_event_key").Create(&sibling).Error)
		require.NoError(t, main.Create(&BillingStatementLine{UserId: 101, StatementId: head.Id, CreatedAt: lastSecond, RequestId: request, Quota: 10, Type: LogTypeConsume}).Error)
		require.NoError(t, saveTaskLogIntent(main, 101, "task_initial:101", taskBillingPayload{InitialRequestID: request, Delta: entry}))
		require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 1), "late billing event")
		var pending TaskBillingLogOutbox
		require.NoError(t, main.Where("task_id = ?", 101).First(&pending).Error)
		assert.Zero(t, pending.DeliveredAt)
		assert.Contains(t, pending.LastError, "no unique matching line")
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id=? SETTINGS final=0", request).Scan(&stored).Error)
		assert.Equal(t, []Log{sibling}, stored)
	})
	t.Run("matching amount and user outbox retry and lost acknowledgement", func(t *testing.T) {
		task := Task{ID: 81}
		head := BillingStatement{UserId: 10, Period: "2026-10", Status: BillingStatusIssued}
		require.NoError(t, main.Create(&head).Error)
		require.NoError(t, main.Create(&BillingStatementLine{UserId: 10, StatementId: head.Id, CreatedAt: lastSecond, RequestId: "outbox", Type: LogTypeConsume, Quota: 100000, ModelName: "m"}).Error)
		entry := Log{UserId: 10, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: "outbox", Quota: 100000, ModelName: "m"}
		sibling := entry
		sibling.Quota = 10
		require.NoError(t, db.Omit("task_event_key").Create(&sibling).Error)
		require.NoError(t, db.Omit("task_event_key").Create(&entry).Error)
		require.NoError(t, saveTaskLogIntent(main, task.ID, "task_initial:81", taskBillingPayload{
			InitialRequestID: entry.RequestId, Delta: entry,
		}))
		LOG_DB = nil
		err := FlushTaskBillingLogs(t.Context(), 1)
		LOG_DB = db
		require.ErrorContains(t, err, "log database unavailable")
		var row TaskBillingLogOutbox
		require.NoError(t, main.Where("task_id = ?", task.ID).First(&row).Error)
		assert.Zero(t, row.DeliveredAt)
		assert.Positive(t, row.NextRetryAt)
		require.NoError(t, main.Model(&row).Update("next_retry_at", 0).Error)
		require.NoError(t, FlushTaskBillingLogs(t.Context(), 1))
		require.NoError(t, main.First(&row, row.Id).Error)
		require.Positive(t, row.DeliveredAt)
		require.NoError(t, main.Model(&row).Update("delivered_at", 0).Error)
		task.DeliverBillingLogs(0)
		require.NoError(t, main.First(&row, row.Id).Error)
		require.Positive(t, row.DeliveredAt)
		assert.Equal(t, 3, row.Attempts)
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id = ? ORDER BY quota SETTINGS final = 0", entry.RequestId).Scan(&stored).Error)
		assert.Equal(t, []Log{sibling, entry}, stored)
	})

	t.Run("limited session cannot hide shifted sibling", func(t *testing.T) {
		entry := Log{UserId: 14, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: "limited-shift", Quota: 101}
		sibling, shifted := entry, entry
		sibling.ChannelId = 2
		shifted.CreatedAt++
		require.NoError(t, db.Omit("task_event_key").Create(&[]Log{sibling, shifted}).Error)
		useClickHouseLogTestSettings(t, targetDSN, name, map[string]string{"limit": "1"})
		var observed []Log
		require.NoError(t, LOG_DB.Raw("SELECT * FROM logs FINAL WHERE request_id=? ORDER BY created_at", entry.RequestId).Scan(&observed).Error)
		require.Equal(t, []Log{sibling}, observed)
		require.ErrorContains(t, deliverTaskLog(LOG_DB, &entry, "limited"), "legacy shifted task log found at created_at+1")
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id=? ORDER BY created_at SETTINGS final=0", entry.RequestId).Scan(&stored).Error)
		assert.Equal(t, []Log{sibling, shifted}, stored)
	})
	t.Run("legacy shifted delivery remains pending", func(t *testing.T) {
		entry := Log{UserId: 13, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: "shifted", Quota: 100000}
		shifted := entry
		shifted.CreatedAt++
		require.NoError(t, db.Omit("task_event_key").Create(&shifted).Error)
		const key = "task_initial:82"
		require.NoError(t, saveTaskLogIntent(main, 82, key, taskBillingPayload{InitialRequestID: entry.RequestId, Delta: entry}))
		require.ErrorContains(t, deliverTaskLog(db, &entry, key), "legacy shifted task log found at created_at+1")
		assert.Equal(t, lastSecond, entry.CreatedAt)
		require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 1), "legacy shifted task log")
		var pending TaskBillingLogOutbox
		require.NoError(t, main.Where("event_key = ?", key).First(&pending).Error)
		assert.Zero(t, pending.DeliveredAt)
		assert.Positive(t, pending.NextRetryAt)
		var stored []Log
		require.NoError(t, db.Raw("SELECT * FROM logs WHERE request_id = ? SETTINGS final = 0", entry.RequestId).Scan(&stored).Error)
		assert.Equal(t, []Log{shifted}, stored)
	})

	t.Run("native write and UTF-8 spool replay", func(t *testing.T) {
		native, err := newClickHouseLogInserter(targetDSN)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, native.Close()) })
		var current string
		require.NoError(t, native.conn.QueryRow(t.Context(), "SELECT currentDatabase()").Scan(&current))
		require.Equal(t, name, current)
		writer := newTestLogWriter(t, t.TempDir(), 10)
		writer.inserter = native
		entry := Log{UserId: 11, Type: LogTypeConsume, CreatedAt: lastSecond, RequestId: "spool",
			Content: "bad\xff\xfe", UpstreamRequestId: "up\xc3", Other: "{\"v\":\"\xff\"}"}
		withAdversarialWriter(t, writer, func() { require.NoError(t, createLog(&entry)) })
		require.Len(t, writer.ch, 1)
		batch := []*Log{<-writer.ch}
		data, err := encodeLogBatch(batch)
		require.NoError(t, err)
		_, _, err = writer.spool.Append(data)
		require.NoError(t, err)
		require.NoError(t, native.Insert(t.Context(), batch))
		replayed, err := writer.replay()
		require.NoError(t, err)
		require.EqualValues(t, 1, replayed)
		var physical, keys uint64
		require.NoError(t, db.Raw("SELECT count(), uniqExact("+clickHouseLogEventKeyExpr+") FROM logs WHERE request_id = ? SETTINGS final = 0", entry.RequestId).Row().Scan(&physical, &keys))
		assert.EqualValues(t, 2, physical)
		assert.EqualValues(t, 1, keys)
		var kept []Log
		require.NoError(t, db.Raw("SELECT * FROM logs FINAL WHERE request_id = ?", entry.RequestId).Scan(&kept).Error)
		assert.Equal(t, []Log{entry}, kept)
	})
}
