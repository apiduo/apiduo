package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClickHouseLogPreparedMarkerRoundTrip(t *testing.T) {
	const uuid = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	marker := formatClickHouseLogPreparedMarker(uuid, 1700000001, 1700000042)
	parsed, ok := parseClickHouseLogPreparedMarker(marker)
	require.True(t, ok)
	assert.Equal(t, clickHouseLogPreparedMarker{SourceUUID: uuid, PreparedAt: 1700000001, VerifiedAt: 1700000042}, parsed)
	for _, invalid := range []string{
		"",
		"other",
		"apiduo-prepared:v1:" + uuid + ":1700000001",
		"apiduo-prepared:v1:" + uuid + ":x:1700000042",
		"apiduo-prepared:v1:" + uuid + ":0:1700000042",
		"apiduo-prepared:v1::1700000001:1700000042",
	} {
		_, ok := parseClickHouseLogPreparedMarker(invalid)
		assert.False(t, ok, "%q", invalid)
	}
}

func TestClickHouseLogCopySelectListDefaultsMissingColumns(t *testing.T) {
	source := []string{
		"id", "user_id", "created_at", "type", "content", "username", "token_name", "model_name",
		"quota", "prompt_tokens", "completion_tokens", "use_time", "is_stream", "channel_id", "token_id",
		"group", "ip", "request_id", "upstream_request_id", "other",
	}
	list, err := clickHouseLogCopySelectList(source)
	require.NoError(t, err)
	assert.Contains(t, list, "toInt32(0)")
	assert.Contains(t, list, "toInt64(0)")
	assert.Contains(t, list, "''")
	assert.Contains(t, list, "`group`")
	missingQuota := make([]string, 0, len(source))
	for _, name := range source {
		if name != "quota" {
			missingQuota = append(missingQuota, name)
		}
	}
	_, err = clickHouseLogCopySelectList(missingQuota)
	require.ErrorContains(t, err, "missing required column quota")
}

// setupPreparedClickHouseLogs bootstraps an isolated ClickHouse log database with
// audit_logs, then replaces logs with the 0.0.313 schema (21 columns, old sort key).
func setupPreparedClickHouseLogs(t *testing.T) (*gorm.DB, string, string) {
	t.Helper()
	db, name, dsn := setupIsolatedClickHouseLogs(t)
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, db.Exec("DROP TABLE logs").Error)
	oldDDL := strings.Replace(clickHouseLogCreateTableSQL(0), clickHouseLogOrderByClause, "ORDER BY (created_at, request_id)", 1)
	require.NoError(t, db.Exec(oldDDL).Error)
	for _, column := range []string{
		"coding_subscription_id", "coding_seat_id", "coding_token_id", "coding_origin_request_id", "coding_event_kind",
	} {
		require.NoError(t, db.Exec("ALTER TABLE logs DROP COLUMN "+column).Error)
	}
	require.NoError(t, db.Exec("SYSTEM STOP MERGES "+name+".logs").Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("SYSTEM START MERGES "+name+".logs").Error) })
	table, err := readClickHouseLogTable("logs")
	require.NoError(t, err)
	require.False(t, table.ready())
	return db, name, dsn
}

const oldClickHouseLogInsert = "INSERT INTO logs (id, user_id, created_at, type, content, username, token_name, model_name, " +
	"quota, prompt_tokens, completion_tokens, use_time, use_time_ms, is_stream, channel_id, token_id, `group`, ip, " +
	"request_id, upstream_request_id, other) VALUES (?, 7, ?, 2, ?, '', '', 'm', ?, 0, 0, 0, 0, 0, 1, 0, '', '', ?, '', '')"

type oldLogRow struct {
	id        int64
	createdAt int64
	content   string
	quota     int32
	requestID string
}

func insertOldClickHouseLog(t *testing.T, db *gorm.DB, row oldLogRow) {
	t.Helper()
	require.NoError(t, db.Exec(oldClickHouseLogInsert, row.id, row.createdAt, row.content, row.quota, row.requestID).Error)
}

func TestClickHouseLogPrepareAndAdopt(t *testing.T) {
	db, _, _ := setupPreparedClickHouseLogs(t)
	base := time.Now().Unix() - 600
	insertOldClickHouseLog(t, db, oldLogRow{1, base, "same second", 10, "req-same"})
	insertOldClickHouseLog(t, db, oldLogRow{2, base, "same second", 20, "req-same"})
	insertOldClickHouseLog(t, db, oldLogRow{3, base + 1, "normal", 30, "req-normal"})
	oldTable, err := readClickHouseLogTable("logs")
	require.NoError(t, err)

	var lines []string
	require.NoError(t, PrepareClickHouseLogMigration(func(line string) { lines = append(lines, line) }))
	require.NotEmpty(t, lines)

	preparedTable, err := validateClickHouseLogPreparedTable(clickHouseLogPreparedStaging)
	require.NoError(t, err)
	require.True(t, preparedTable.ready())
	marker, ok, err := readClickHouseLogPreparedMarker(clickHouseLogPreparedStaging, oldTable.UUID)
	require.NoError(t, err)
	require.True(t, ok, "prepared snapshot must carry a marker for the source uuid")
	assert.Greater(t, marker.PreparedAt, int64(0))

	var quotas []int32
	require.NoError(t, db.Raw("SELECT quota FROM logs_prepared_staging FINAL ORDER BY quota").Scan(&quotas).Error)
	assert.Equal(t, []int32{10, 20, 30}, quotas)

	// 重复执行 prepare 必须幂等，不重建也不改标记。
	commentBefore, err := clickHouseLogTableComment(clickHouseLogPreparedStaging)
	require.NoError(t, err)
	lines = nil
	require.NoError(t, PrepareClickHouseLogMigration(func(line string) { lines = append(lines, line) }))
	require.NotEmpty(t, lines)
	assert.Contains(t, lines[0], "already complete")
	commentAfter, err := clickHouseLogTableComment(clickHouseLogPreparedStaging)
	require.NoError(t, err)
	assert.Equal(t, commentBefore, commentAfter)

	// 没有迁移开关时不能接管已准备的快照。
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	require.ErrorContains(t, migrateClickHouseLogDB(), "LOG_SQL_CLICKHOUSE_MIGRATE=true")
	stillOld, err := readClickHouseLogTable("logs")
	require.NoError(t, err)
	assert.Equal(t, oldTable, stillOld)

	// 缺标记（prepare 中断留下的表）拒绝自动接管，重跑 prepare 会重建。
	require.NoError(t, setClickHouseLogTableComment(clickHouseLogPreparedStaging, ""))
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.ErrorContains(t, migrateClickHouseLogDB(), "rerun log-migrate prepare")
	stillOld, err = readClickHouseLogTable("logs")
	require.NoError(t, err)
	assert.Equal(t, oldTable, stillOld)

	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "")
	require.NoError(t, PrepareClickHouseLogMigration(nil))
	marker, ok, err = readClickHouseLogPreparedMarker(clickHouseLogPreparedStaging, oldTable.UUID)
	require.NoError(t, err)
	require.True(t, ok)

	// prepare 之后旧表继续写入：正常的新日志（created_at 在 overlap 窗口内）
	// 由增量补齐；created_at 很早、写入很晚的任务结算日志由事件键对账补齐；
	// 同一条事件的重放只能保留一个逻辑事件。
	insertOldClickHouseLog(t, db, oldLogRow{4, marker.VerifiedAt + 60, "after prepare", 40, "req-new"})
	insertOldClickHouseLog(t, db, oldLogRow{5, marker.VerifiedAt - 3*86400, "late settlement", 50, "req-late"})
	insertOldClickHouseLog(t, db, oldLogRow{6, base + 1, "normal", 30, "req-normal"})

	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "30")
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.NoError(t, migrateClickHouseLogDB())

	migrated, err := readClickHouseLogTable("logs")
	require.NoError(t, err)
	assert.True(t, migrated.ready())
	assert.NotEqual(t, oldTable.UUID, migrated.UUID)
	exists, err := clickHouseLogTableExists(clickHouseLogPreparedStaging)
	require.NoError(t, err)
	assert.False(t, exists)
	exists, err = clickHouseLogTableExists(clickHouseLogStaging)
	require.NoError(t, err)
	assert.False(t, exists)
	backup, err := readClickHouseLogTable(clickHouseLogOrderBackup)
	require.NoError(t, err)
	assert.Equal(t, oldTable.Engine, backup.Engine)
	assert.Contains(t, backup.SortingKey, "request_id")
	assert.NotContains(t, backup.SortingKey, "cityHash64")

	require.NoError(t, db.Raw("SELECT quota FROM logs FINAL ORDER BY quota").Scan(&quotas).Error)
	assert.Equal(t, []int32{10, 20, 30, 40, 50}, quotas)

	var logsColumns, backupColumns int
	require.NoError(t, db.Raw("SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = 'logs'").Row().Scan(&logsColumns))
	require.NoError(t, db.Raw("SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = 'logs_order_backup'").Row().Scan(&backupColumns))
	assert.Equal(t, 26, logsColumns)
	assert.Equal(t, 26, backupColumns, "补列必须先于换表，保证中断恢复路径可用")

	matches, err := clickHouseLogTTLMatches(30)
	require.NoError(t, err)
	assert.True(t, matches)
	comment, err := clickHouseLogTableComment("logs")
	require.NoError(t, err)
	assert.Empty(t, comment, "换表完成后清除 prepared 标记注释")

	// fast path 幂等。
	require.NoError(t, migrateClickHouseLogDB())
}

func TestClickHouseLogPrepareRefusals(t *testing.T) {
	t.Run("lock busy", func(t *testing.T) {
		db, _, _ := setupPreparedClickHouseLogs(t)
		insertOldClickHouseLog(t, db, oldLogRow{1, 1700000100, "row", 10, "req"})
		require.ErrorContains(t, withClickHouseLogMigrationLock(func(func() error) error {
			return PrepareClickHouseLogMigration(nil)
		}), "busy")
	})

	t.Run("staging exists", func(t *testing.T) {
		db, _, _ := setupPreparedClickHouseLogs(t)
		require.NoError(t, db.Exec("CREATE TABLE logs_replacing_staging (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
		require.ErrorContains(t, PrepareClickHouseLogMigration(nil), "refusing to prepare during a migration or recovery")
	})

	t.Run("backup exists", func(t *testing.T) {
		db, _, _ := setupPreparedClickHouseLogs(t)
		require.NoError(t, db.Exec("CREATE TABLE logs_order_backup (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
		require.ErrorContains(t, PrepareClickHouseLogMigration(nil), "backup logs_order_backup already exists")
	})

	t.Run("already ready", func(t *testing.T) {
		_, _, _ = setupIsolatedClickHouseLogs(t)
		t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
		require.NoError(t, migrateClickHouseLogDB())
		var lines []string
		require.NoError(t, PrepareClickHouseLogMigration(func(line string) { lines = append(lines, line) }))
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], "already uses the event-key schema")
		exists, err := clickHouseLogTableExists(clickHouseLogPreparedStaging)
		require.NoError(t, err)
		assert.False(t, exists)
	})

	t.Run("invalid prepared table", func(t *testing.T) {
		db, _, _ := setupPreparedClickHouseLogs(t)
		require.NoError(t, db.Exec("CREATE TABLE logs_prepared_staging (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
		require.ErrorContains(t, PrepareClickHouseLogMigration(nil), "not a prepared event-key snapshot")
	})

	t.Run("both tables exist", func(t *testing.T) {
		db, _, _ := setupPreparedClickHouseLogs(t)
		require.NoError(t, db.Exec("CREATE TABLE logs_replacing_staging (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
		require.NoError(t, db.Exec("CREATE TABLE logs_prepared_staging (created_at Int64) ENGINE = MergeTree ORDER BY created_at").Error)
		t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
		require.ErrorContains(t, migrateClickHouseLogDB(), "both logs_prepared_staging and logs_replacing_staging exist")
	})
}

func TestClickHouseLogPreparedMarkerNotInheritedByAnotherSource(t *testing.T) {
	db, _, _ := setupPreparedClickHouseLogs(t)
	ddl, err := replacingLogTableDDL(clickHouseLogPreparedStaging, 0)
	require.NoError(t, err)
	require.NoError(t, db.Exec(strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS", "CREATE TABLE", 1)).Error)
	// 使用假来源 UUID 的标记：不能接管其他日志表的快照。
	require.NoError(t, setClickHouseLogTableComment(clickHouseLogPreparedStaging, formatClickHouseLogPreparedMarker("00000000-0000-0000-0000-000000000000", 1, 2)))
	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.ErrorContains(t, migrateClickHouseLogDB(), "belongs to another logs table")

	oldTable, err := readClickHouseLogTable("logs")
	require.NoError(t, err)
	assert.False(t, oldTable.ready())
}

func TestClickHouseLogPreparedRecoveryAfterRename(t *testing.T) {
	db, _, _ := setupPreparedClickHouseLogs(t)
	now := time.Now().Unix() - 600
	insertOldClickHouseLog(t, db, oldLogRow{1, now, "before", 10, "req-1"})
	insertOldClickHouseLog(t, db, oldLogRow{2, now + 1, "before", 20, "req-2"})
	require.NoError(t, PrepareClickHouseLogMigration(nil))
	insertOldClickHouseLog(t, db, oldLogRow{3, now + 2, "after", 30, "req-3"})
	// 模拟 rename 到官方 staging 后、EXCHANGE 前崩溃。
	require.NoError(t, db.Exec("RENAME TABLE logs_prepared_staging TO "+clickHouseLogStaging).Error)

	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.NoError(t, migrateClickHouseLogDB())
	var quotas []int32
	require.NoError(t, db.Raw("SELECT quota FROM logs FINAL ORDER BY quota").Scan(&quotas).Error)
	assert.Equal(t, []int32{10, 20, 30}, quotas)
	exists, err := clickHouseLogTableExists(clickHouseLogStaging)
	require.NoError(t, err)
	assert.False(t, exists)
	exists, err = clickHouseLogTableExists(clickHouseLogOrderBackup)
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestClickHouseLogPreparedRecoveryAfterExchange(t *testing.T) {
	db, _, _ := setupPreparedClickHouseLogs(t)
	now := time.Now().Unix() - 600
	insertOldClickHouseLog(t, db, oldLogRow{1, now, "before", 10, "req-1"})
	insertOldClickHouseLog(t, db, oldLogRow{2, now, "before", 20, "req-1"})
	require.NoError(t, PrepareClickHouseLogMigration(nil))
	// 模拟 EXCHANGE 后、RENAME backup 前崩溃：logs 已是新表，staging 是旧表。
	require.NoError(t, db.Exec("RENAME TABLE logs_prepared_staging TO "+clickHouseLogStaging).Error)
	require.NoError(t, db.Exec("EXCHANGE TABLES logs AND "+clickHouseLogStaging).Error)

	t.Setenv("LOG_SQL_CLICKHOUSE_MIGRATE", "true")
	require.NoError(t, migrateClickHouseLogDB())
	var quotas []int32
	require.NoError(t, db.Raw("SELECT quota FROM logs FINAL ORDER BY quota").Scan(&quotas).Error)
	assert.Equal(t, []int32{10, 20}, quotas)
	exists, err := clickHouseLogTableExists(clickHouseLogStaging)
	require.NoError(t, err)
	assert.False(t, exists)
	exists, err = clickHouseLogTableExists(clickHouseLogOrderBackup)
	require.NoError(t, err)
	assert.True(t, exists)
	comment, err := clickHouseLogTableComment("logs")
	require.NoError(t, err)
	assert.Empty(t, comment)
}
