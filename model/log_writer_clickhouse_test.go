package model

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogLegacySpoolInvalidUTF8(t *testing.T) {
	db, name, dsn := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	native, err := newClickHouseLogInserter(dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, native.Close()) })
	var current string
	require.NoError(t, native.conn.QueryRow(t.Context(), "SELECT currentDatabase()").Scan(&current))
	require.Equal(t, name, current)
	legacy := &Log{CreatedAt: 1700000000, RequestId: "legacy", Type: LogTypeConsume, Quota: 42, Content: "bad\xff\xfe"}
	split := &Log{CreatedAt: 1700000001, RequestId: "split", Username: "\xc3", TokenName: "\xb1"}
	require.NoError(t, native.Insert(t.Context(), []*Log{legacy, split}))

	t.Run("corrupt only", func(t *testing.T) {
		dir := t.TempDir()
		file := "logspool-001.jsonl"
		data := []byte("{broken\n")
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), data, 0o600))
		t.Setenv("LOG_WRITER_ASYNC", "true")
		t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
		t.Setenv("LOG_WRITER_SPOOL_DIR", dir)
		t.Cleanup(ShutdownLogWriter)
		require.ErrorContains(t, StartLogWriter(), "corrupt log spool record")
		require.Nil(t, apiduoLogWriter)
		require.True(t, logReplayBlocked.Load())
		require.NoFileExists(t, filepath.Join(dir, logSpoolMarkerName))
		kept, err := os.ReadFile(filepath.Join(dir, file))
		require.NoError(t, err)
		require.Equal(t, data, kept)
	})

	require.NoError(t, db.Exec("ALTER TABLE logs MODIFY COLUMN username Nullable(String) DEFAULT NULL").Error)
	require.NoError(t, db.Exec("INSERT INTO logs (request_id, content) SELECT 'nullable', unhex('FF')").Error)
	var invalid uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE isNull(username) AND NOT isValidUTF8(content)").Row().Scan(&invalid))
	require.EqualValues(t, 1, invalid)

	dir := t.TempDir()
	spool, err := newLogSpool(dir, 1)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, spool.Close()) })
	writer := &logWriter{spool: spool, inserter: native, batchMax: 1}
	file, offset, err := spool.Append([]byte("{}\n"))
	require.NoError(t, err)
	require.NoError(t, spool.Confirm(file, offset))
	// 没有待重放记录时，库中有非法字节也不应阻止启动。
	replayed, err := writer.replay()
	require.NoError(t, err)
	require.Zero(t, replayed)
	markerPath := filepath.Join(dir, logSpoolMarkerName)
	before, err := os.ReadFile(markerPath)
	require.NoError(t, err)
	payload, err := encodeLogBatch([]*Log{legacy})
	require.NoError(t, err)
	// 坏行会先阻断重放，独立使用完整行验证旧 UTF-8 数据和查询可见性。
	pending, end, err := spool.Append(payload)
	require.NoError(t, err)
	require.NotEqual(t, file, pending)
	require.NoError(t, spool.Close())

	for _, tc := range []struct {
		label    string
		settings map[string]string
		want     string
	}{
		{"hidden logs", map[string]string{"additional_table_filters": "{'logs':'quota < 0'}"}, "additional_table_filters"},
		{"filtered results", map[string]string{"additional_result_filter": "1 = 1"}, "additional_result_filter"},
		{"leaf overflow", map[string]string{"max_rows_to_read_leaf": "1", "read_overflow_mode_leaf": "break"}, "code: 158"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			useClickHouseLogTestSettings(t, dsn, name, tc.settings)
			if tc.want == "additional_table_filters" {
				var visible uint64
				require.NoError(t, LOG_DB.Raw("SELECT count() FROM logs FINAL").Row().Scan(&visible))
				require.Zero(t, visible)
			}
			n, err := writer.replay()
			require.ErrorContains(t, err, tc.want)
			assert.ErrorContains(t, err, "retaining spool")
			assert.Zero(t, n)
			marker, err := os.ReadFile(markerPath)
			require.NoError(t, err)
			assert.Equal(t, before, marker)
			retained, err := os.ReadFile(filepath.Join(dir, pending))
			require.NoError(t, err)
			assert.Equal(t, payload, retained)
			var count uint64
			require.NoError(t, db.Raw("SELECT count() FROM logs SETTINGS final = 0").Row().Scan(&count))
			require.EqualValues(t, 3, count)
		})
	}

	replayed, err = writer.replay()
	require.ErrorContains(t, err, "3 ClickHouse log rows contain invalid UTF-8")
	assert.ErrorContains(t, err, "refusing automatic replay")
	assert.Zero(t, replayed)
	t.Setenv("LOG_WRITER_ASYNC", "true")
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_WRITER_SPOOL_DIR", dir)
	t.Cleanup(ShutdownLogWriter)
	require.ErrorContains(t, StartLogWriter(), "retaining spool")
	require.Nil(t, apiduoLogWriter)
	after, err := os.ReadFile(markerPath)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	data, err := os.ReadFile(filepath.Join(dir, pending))
	require.NoError(t, err)
	assert.Equal(t, payload, data)
	var count uint64
	require.NoError(t, db.Raw("SELECT count() FROM logs SETTINGS final = 0").Row().Scan(&count))
	require.EqualValues(t, 3, count)
	require.NoError(t, createLog(&Log{CreatedAt: 1700000002, RequestId: "sync", Type: LogTypeConsume}))
	require.NoError(t, db.Raw("SELECT count() FROM logs FINAL WHERE request_id = 'sync'").Row().Scan(&count))
	require.EqualValues(t, 1, count)

	require.NoError(t, db.Exec("RENAME TABLE logs TO quarantined_logs").Error)
	replayed, err = writer.replay()
	require.ErrorContains(t, err, "cannot check ClickHouse UTF-8")
	assert.Zero(t, replayed)
	after, err = os.ReadFile(markerPath)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	require.NoError(t, migrateClickHouseLogDB())
	replayed, err = writer.replay()
	require.NoError(t, err)
	require.EqualValues(t, 1, replayed)
	reopened, err := newLogSpool(dir, 1)
	require.NoError(t, err)
	assert.Equal(t, logSpoolMarker{File: pending, Offset: end}, reopened.marker)
	var rows []Log
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&rows).Error)
	want := *legacy
	want.Content = "bad\uFFFD\uFFFD"
	assert.Equal(t, []Log{want}, rows)
}

// TestClickHouseLogInserterRoundTrip verifies the column order and value types
// of the native batch against a real ClickHouse instance. The GORM based unit
// tests cannot catch a misaligned column list, which would silently shift every
// field one column to the right.
//
// Enable with TEST_CLICKHOUSE_DSN pointing at a scratch database; the test
// drops and recreates the logs table there.
func TestClickHouseLogInserterRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("TEST_CLICKHOUSE_DSN is not configured")
	}

	inserter, err := newClickHouseLogInserter(dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, inserter.Close()) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, inserter.conn.Exec(ctx, "DROP TABLE IF EXISTS logs"))
	require.NoError(t, inserter.conn.Exec(ctx, clickHouseLogCreateTableSQL(0)))
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_ = inserter.conn.Exec(cleanupCtx, "DROP TABLE IF EXISTS logs")
	})

	now := time.Now().Unix()
	rows := []*Log{
		{
			UserId: 11, CreatedAt: now, Type: LogTypeConsume, Content: "consume", Username: "alice",
			TokenName: "tk-a", ModelName: "gpt-x", Quota: 1234, PromptTokens: 10, CompletionTokens: 20,
			UseTime: 3, IsStream: true, ChannelId: 7, TokenId: 9, Group: "vip", Ip: "1.2.3.4",
			RequestId: "req-1", UpstreamRequestId: "up-1", Other: `{"cache_tokens":5}`,
		},
		{
			UserId: 12, CreatedAt: now + 1, Type: LogTypeError, Content: "error", Username: "bob",
			ModelName: "gpt-y", IsStream: false, ChannelId: 8, RequestId: "req-2",
		},
	}
	require.NoError(t, inserter.Insert(ctx, rows))

	var total uint64
	require.NoError(t, inserter.conn.QueryRow(ctx, "SELECT count() FROM logs").Scan(&total))
	require.EqualValues(t, 2, total)

	var (
		userID     int32
		createdAt  int64
		logType    int32
		content    string
		username   string
		modelName  string
		quota      int32
		promptTok  int32
		compTok    int32
		useTime    int32
		isStream   uint8
		channelID  int32
		tokenID    int32
		groupName  string
		ip         string
		requestID  string
		upstreamID string
		other      string
	)
	require.NoError(t, inserter.conn.QueryRow(ctx, `
		SELECT user_id, created_at, type, content, username, model_name, quota,
		       prompt_tokens, completion_tokens, use_time, is_stream, channel_id, token_id,
		       `+"`group`"+`, ip, request_id, upstream_request_id, other
		FROM logs WHERE request_id = 'req-1'`).Scan(
		&userID, &createdAt, &logType, &content, &username, &modelName, &quota,
		&promptTok, &compTok, &useTime, &isStream, &channelID, &tokenID,
		&groupName, &ip, &requestID, &upstreamID, &other,
	))

	assert.EqualValues(t, 11, userID)
	assert.Equal(t, now, createdAt)
	assert.EqualValues(t, LogTypeConsume, logType)
	assert.Equal(t, "consume", content)
	assert.Equal(t, "alice", username)
	assert.Equal(t, "gpt-x", modelName)
	assert.EqualValues(t, 1234, quota)
	assert.EqualValues(t, 10, promptTok)
	assert.EqualValues(t, 20, compTok)
	assert.EqualValues(t, 3, useTime)
	assert.EqualValues(t, 1, isStream)
	assert.EqualValues(t, 7, channelID)
	assert.EqualValues(t, 9, tokenID)
	assert.Equal(t, "vip", groupName)
	assert.Equal(t, "1.2.3.4", ip)
	assert.Equal(t, "req-1", requestID)
	assert.Equal(t, "up-1", upstreamID)
	assert.Equal(t, `{"cache_tokens":5}`, other)
}

// BenchmarkClickHouseLogInserterBatch measures one 580 row native batch, which
// is the size a 5 second window produces at 116 rows per second.
func BenchmarkClickHouseLogInserterBatch(b *testing.B) {
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		b.Skip("TEST_CLICKHOUSE_DSN is not configured")
	}
	inserter, err := newClickHouseLogInserter(dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer inserter.Close()

	ctx := context.Background()
	if err := inserter.conn.Exec(ctx, "DROP TABLE IF EXISTS logs"); err != nil {
		b.Fatal(err)
	}
	if err := inserter.conn.Exec(ctx, clickHouseLogCreateTableSQL(0)); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = inserter.conn.Exec(context.Background(), "DROP TABLE IF EXISTS logs") }()

	now := time.Now().Unix()
	rows := make([]*Log, 580)
	for i := range rows {
		rows[i] = &Log{
			UserId: i + 1, CreatedAt: now, Type: LogTypeConsume,
			ModelName: "gpt-bench", Quota: 10, Other: `{"cache_tokens":0,"model_ratio":1}`,
			RequestId: "bench-" + time.Now().Format("150405.000000000") + "-" + string(rune('a'+i%26)),
		}
	}

	b.ResetTimer()
	for range b.N {
		if err := inserter.Insert(ctx, rows); err != nil {
			b.Fatal(err)
		}
	}
}

func TestLogClickHouseWriterRejectsSplitDatabase(t *testing.T) {
	_, _, other := setupIsolatedClickHouseLogs(t)
	setupIsolatedClickHouseLogs(t)
	t.Setenv("LOG_SQL_DSN", other)
	t.Setenv("LOG_WRITER_ASYNC", "true")
	require.ErrorContains(t, StartLogWriter(), "log database split")
	require.Nil(t, apiduoLogWriter)
	require.True(t, logReplayBlocked.Load())
	// 独立 fallback 使用相同的目标核对，拒绝时保留原确认位置。
	spool, err := newLogSpool(t.TempDir(), 0)
	require.NoError(t, err)
	defer spool.Close()
	f := &logFallback{spool: spool, dsn: other}
	require.NoError(t, f.append([]byte("{}\n")))
	require.ErrorContains(t, f.drain(t.Context()), "log database split")
	require.Empty(t, spool.marker)
	require.True(t, f.pending.Load())
}

func TestLogClickHouseInt32Boundary(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	t.Setenv("LOG_WRITER_ASYNC", "true")
	require.NoError(t, StartLogWriter())
	for _, tokens := range []int{math.MaxInt32, math.MaxInt32 + 1, 1} {
		require.NoError(t, EnqueueLog(&Log{Type: LogTypeConsume, CreatedAt: time.Now().Unix(), PromptTokens: tokens}))
	}
	ShutdownLogWriter()
	require.True(t, logReplayBlocked.Load())
	var count, total uint64
	require.NoError(t, db.Raw("SELECT count(), toUInt64(sum(prompt_tokens)) FROM logs FINAL").Row().Scan(&count, &total))
	require.EqualValues(t, 2, count)
	require.EqualValues(t, math.MaxInt32+1, total)
}
