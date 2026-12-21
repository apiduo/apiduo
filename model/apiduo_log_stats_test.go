package model

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newLogStatsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Log{}, &User{}))

	previousDB, previousLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	t.Cleanup(func() { DB, LOG_DB = previousDB, previousLogDB })
	return db
}

// 统计与列表共用 LogFilter.apply：列表认的每个筛选（用户关键词、用户 ID、
// 请求 ID、上游请求 ID、类型）都必须同步收窄 用量 / RPM / TPM。
func TestSumLogStatsFollowsLogFilter(t *testing.T) {
	db := newLogStatsTestDB(t)
	now := time.Now().Unix()
	old := now - 3600
	window := LogFilter{StartTimestamp: old - 60, EndTimestamp: now + 60}

	alice := User{Id: 9411, Username: "stat-alice", Email: "alice@stats.test", DisplayName: "Alice Stats", AffCode: "stat-aff-a"}
	bob := User{Id: 9412, Username: "stat-bob", Email: "bob@stats.test", DisplayName: "Bob Stats", AffCode: "stat-aff-b"}
	require.NoError(t, db.Create(&alice).Error)
	require.NoError(t, db.Create(&bob).Error)

	for _, row := range []Log{
		{UserId: alice.Id, Username: alice.Username, CreatedAt: now, Type: LogTypeConsume, ModelName: "m-a", Quota: 30, PromptTokens: 10, CompletionTokens: 5, RequestId: "stat-a-now", UpstreamRequestId: "stat-up-a"},
		{UserId: bob.Id, Username: bob.Username, CreatedAt: now, Type: LogTypeConsume, ModelName: "m-b", Quota: 70, PromptTokens: 20, CompletionTokens: 10, RequestId: "stat-b-now", UpstreamRequestId: "stat-up-b"},
		{UserId: alice.Id, Username: alice.Username, CreatedAt: old, Type: LogTypeConsume, ModelName: "m-a", Quota: 5, PromptTokens: 4, CompletionTokens: 1, RequestId: "stat-a-old"},
		{UserId: alice.Id, Username: alice.Username, CreatedAt: now, Type: LogTypeError, ModelName: "m-a", Quota: 999, RequestId: "stat-a-error"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}

	stat := func(filter LogFilter, userId int) Stat {
		t.Helper()
		got, err := SumLogStats(filter, userId)
		require.NoError(t, err)
		return got
	}

	assert.Equal(t, Stat{Quota: 105, Rpm: 2, Tpm: 45}, stat(window, 0), "全站只计入消费类型；RPM/TPM 只看最近 60 秒")

	for name, keyword := range map[string]string{
		"username":     "stat-alice",
		"email":        "alice@stats.test",
		"display name": "Alice Stats",
		"numeric id":   "9411",
	} {
		t.Run("user keyword "+name, func(t *testing.T) {
			filter := window
			filter.UserKeyword = keyword
			assert.Equal(t, Stat{Quota: 35, Rpm: 1, Tpm: 15}, stat(filter, 0))
		})
	}

	t.Run("user keyword without match yields zero", func(t *testing.T) {
		filter := window
		filter.UserKeyword = "stat-nobody"
		assert.Equal(t, Stat{}, stat(filter, 0), "解析成空集不能退化成不过滤")
	})

	t.Run("legacy user_id", func(t *testing.T) {
		filter := window
		filter.UserId = bob.Id
		assert.Equal(t, Stat{Quota: 70, Rpm: 1, Tpm: 30}, stat(filter, 0))
	})

	t.Run("request id", func(t *testing.T) {
		filter := window
		filter.RequestId = "stat-b-now"
		assert.Equal(t, Stat{Quota: 70, Rpm: 1, Tpm: 30}, stat(filter, 0))
	})

	t.Run("upstream request id", func(t *testing.T) {
		filter := window
		filter.UpstreamRequestId = "stat-up-b"
		assert.Equal(t, Stat{Quota: 70, Rpm: 1, Tpm: 30}, stat(filter, 0))
	})

	t.Run("type filter other than consume has empty intersection", func(t *testing.T) {
		filter := window
		filter.Type = LogTypeError
		assert.Equal(t, Stat{}, stat(filter, 0), "列表只剩错误日志时用量不能仍显示全站消费额")
	})

	t.Run("type filter consume keeps the totals", func(t *testing.T) {
		filter := window
		filter.Type = LogTypeConsume
		assert.Equal(t, Stat{Quota: 105, Rpm: 2, Tpm: 45}, stat(filter, 0))
	})

	t.Run("self view scopes by user id like GetUserLogs", func(t *testing.T) {
		assert.Equal(t, Stat{Quota: 35, Rpm: 1, Tpm: 15}, stat(window, alice.Id))

		filter := window
		filter.UserKeyword = "stat-bob"
		assert.Equal(t, Stat{}, stat(filter, alice.Id), "自己视图与用户关键词取交集")
	})
}

// ClickHouse 的聚合必须读 logs FINAL（重放去重），且沿用同一套 filter 条件；
// 这里用真实 ClickHouse dialector 生成 SQL 断言，防止 Table("logs FINAL")
// 被引号包成单个标识符或条件前缀丢表名。
type logStatsDryRunConnPool struct{}

func (logStatsDryRunConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, errors.New("dry run")
}
func (logStatsDryRunConnPool) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("dry run")
}
func (logStatsDryRunConnPool) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errors.New("dry run")
}
func (logStatsDryRunConnPool) QueryRowContext(context.Context, string, ...any) *sql.Row {
	return nil
}

func TestSumLogStatsClickHouseQueryUsesFinalAndFilter(t *testing.T) {
	_ = newLogStatsTestDB(t)
	require.NoError(t, DB.Create(&User{Id: 9431, Username: "stat-ch-user", AffCode: "stat-ch-aff"}).Error)

	clickhouseDB, err := gorm.Open(clickhouse.New(clickhouse.Config{
		Conn:                      logStatsDryRunConnPool{},
		SkipInitializeWithVersion: true,
	}), &gorm.Config{})
	require.NoError(t, err)

	previousLogType := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(previousLogType) })

	filter := LogFilter{
		StartTimestamp: 100,
		EndTimestamp:   200,
		UserKeyword:    "stat-ch-user",
		RequestId:      "req-1",
		Ip:             "10.0.0.1,2001:DB8:*",
		Group:          "default",
	}
	var generated string
	clickhouseDB.ToSQL(func(tx *gorm.DB) *gorm.DB {
		base, err := filter.apply(tx.Table(logQueryTable()))
		require.NoError(t, err)
		var stat Stat
		res := base.Where("logs.type = ?", LogTypeConsume).
			Select("COALESCE(sum(logs.quota), 0) quota").
			Scan(&stat)
		generated = res.Statement.SQL.String()
		assert.Contains(t, res.Statement.Vars, "10.0.0.1")
		assert.Contains(t, res.Statement.Vars, "2001:db8:%")
		return res
	})

	assert.Contains(t, generated, "FROM logs FINAL WHERE")
	assert.Contains(t, generated, "logs.user_id IN")
	assert.Contains(t, generated, "logs.request_id = ?")
	assert.Contains(t, generated, "(logs.ip = ? OR LOWER(logs.ip) LIKE ?)")
	assert.NotContains(t, generated, "ESCAPE")
	assert.Contains(t, generated, "logs.created_at >= ?")
	assert.Contains(t, generated, "logs.created_at <= ?")
	assert.Contains(t, generated, "logs.`group` = ?")
	assert.Contains(t, generated, "logs.type = ?")
}
