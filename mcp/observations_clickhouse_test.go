package mcp

import (
	"crypto/rand"
	"net"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/gorm"
)

func TestQueryParamsClickHouseExcludesReplays(t *testing.T) {
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		dsn = os.Getenv("AUDIT_CLICKHOUSE_DSN")
	}
	if dsn == "" {
		t.Skip("TEST_CLICKHOUSE_DSN and AUDIT_CLICKHOUSE_DSN are not configured")
	}
	target, err := url.Parse(dsn)
	require.NoError(t, err)
	require.True(t, net.ParseIP(target.Hostname()).IsLoopback(), "database tests only permit loopback instances")
	query := target.Query()
	query.Del("database")
	// 禁用会话隐式 FINAL，确保测试能发现业务 SQL 漏写 FINAL。
	query.Set("final", "0")
	target.RawQuery = query.Encode()
	admin, err := gorm.Open(clickhouse.Open(target.String()), &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	name := "newapi_mcp_" + rand.Text()
	require.NoError(t, admin.Exec("CREATE DATABASE "+name+" ENGINE = Atomic").Error)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })

	target.Path = "/" + name
	db, err := gorm.Open(clickhouse.Open(target.String()), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	var database, version string
	require.NoError(t, db.Raw("SELECT currentDatabase(), version()").Row().Scan(&database, &version))
	require.Equal(t, name, database)
	t.Logf("ClickHouse %s", version)
	require.NoError(t, db.Exec(`CREATE TABLE logs (
		created_at Int64, model_name String, type Int32, other String
	) ENGINE = ReplacingMergeTree ORDER BY (created_at, model_name, type, other)`).Error)
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })

	const insert = "INSERT INTO logs (created_at, model_name, type, other) VALUES (?, ?, ?, ?)"
	const modelName = "replay-image"
	const since int64 = 1700000000
	const success = `{"admin_info":{"param_snapshot":{"size":"1024"}}}`
	for range 2 {
		require.NoError(t, db.Exec(insert, since, modelName, logTypeConsume, success).Error)
	}
	var physical, logical uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs").Row().Scan(&physical))
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL").Row().Scan(&logical))
	require.EqualValues(t, 2, physical)
	require.EqualValues(t, 1, logical)

	stats, err := queryParamsClickHouse(db, modelName, []string{"size"}, since)
	require.NoError(t, err)
	assert.Equal(t, []ParamStat{{Param: "size", Value: "1024", OK: 1, Fail: 0}}, stats)

	for range 2 {
		require.NoError(t, db.Exec(insert, since, modelName, logTypeMCPObservation, success).Error)
	}
	const failure = `{"admin_info":{"param_snapshot":{"size":"1024"},"failed_param":"size"}}`
	require.NoError(t, db.Exec(insert, since+1, modelName, logTypeError, failure).Error)
	stats, err = queryParamsClickHouse(db, modelName, []string{"size"}, since)
	require.NoError(t, err)
	assert.Equal(t, []ParamStat{{Param: "size", Value: "1024", OK: 2, Fail: 1}}, stats)
}
