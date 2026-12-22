package controller

import (
	"fmt"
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

func TestLogViewerProjection(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	t.Cleanup(snapshotTraceSettings())
	applyTraceViewers([]int{3})
	now := time.Now().Unix()
	require.NoError(t, db.Create(&[]model.Log{
		{UserId: 1, CreatedAt: now - 2, Other: "{broken"},
		{UserId: 1, CreatedAt: now - 1, Other: `{"number":9007199254740993,"channel_id":11,"reject_reason":"legacy","root_info":{"node":"private"},"admin_info":{"trace_id":"trace","extra":9007199254740995}}`},
	}).Error)
	for _, tc := range []struct {
		id, role    int
		trace, root bool
	}{
		{1, common.RoleCommonUser, false, false}, {2, common.RoleAdminUser, false, false}, {3, common.RoleAdminUser, true, false}, {4, common.RoleRootUser, true, true},
	} {
		list, export := GetAllLogs, ExportAllLogs
		admin := tc.role >= common.RoleAdminUser
		if !admin {
			list, export = GetUserLogs, ExportUserLogs
		}
		page := callLogHandler(t, list, tc.id, tc.role, "")[0]
		require.Equal(t, true, page["success"])
		items := page["data"].(map[string]any)["items"].([]any)
		lines := callLogHandler(t, export, tc.id, tc.role, "")
		require.Len(t, items, 2)
		require.Len(t, lines, 3)
		require.Equal(t, true, lines[2]["success"])
		for i := range items {
			require.Equal(t, items[i].(map[string]any)["other"], lines[i]["other"])
		}
		other := lines[0]["other"].(string)
		assert.Contains(t, other, "9007199254740993")
		for key, want := range map[string]bool{"root_info": tc.root, "trace_id": tc.trace, "admin_info": admin, "9007199254740995": admin, "legacy": admin, "channel_id": admin} {
			assert.Equal(t, want, strings.Contains(other, key), "%s in %s", key, other)
		}
		if tc.root {
			assert.Equal(t, "{broken", lines[1]["other"])
		} else {
			assert.Equal(t, "{}", lines[1]["other"])
		}
	}
}

func TestLogPageBounds(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	rows := make([]model.Log, 105)
	for i := range rows {
		rows[i] = model.Log{UserId: 1, CreatedAt: time.Now().Unix() - 1}
	}
	require.NoError(t, db.CreateInBatches(rows, 20).Error)
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count_queries", func(*gorm.DB) { queries++ }))
	for _, role := range []int{common.RoleAdminUser, common.RoleCommonUser} {
		handler := GetAllLogs
		if role == common.RoleCommonUser {
			handler = GetUserLogs
		}
		for _, q := range []string{"p=-1", "page_size=-1", "ps=-5", "size=-7", "p=9223372036854775807", "p=99999999999999999999999", "p=10002&page_size=100"} {
			before := queries
			resp := callLogHandler(t, handler, 1, role, q)[0]
			assert.Equal(t, false, resp["success"], q)
			assert.Equal(t, before, queries)
		}
		for q, n := range map[string]int{"p=0&page_size=7": 7, "page_size=101": 100, "p=2&ps=100": 5} {
			data := callLogHandler(t, handler, 1, role, q)[0]["data"].(map[string]any)
			assert.Len(t, data["items"], n)
			assert.EqualValues(t, 105, data["total"])
		}
	}
	for _, n := range []int{-1, 0, 100000000} {
		all, total, err := model.GetAllLogs(model.LogFilter{}, -10, n)
		require.NoError(t, err)
		assert.EqualValues(t, 105, total)
		assert.Len(t, all, 100)
		own, total, err := model.GetUserLogs(1, model.LogFilter{}, -10, n)
		require.NoError(t, err)
		assert.EqualValues(t, 105, total)
		require.Len(t, own, 100)
		assert.Equal(t, 1, own[0].Id)
	}
}

func TestLogExportSharedSingleConnection(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	old := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	defer func() { common.MemoryCacheEnabled = old }()
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}))
	require.NoError(t, db.Create(&model.Channel{Id: 9, Name: "single-connection"}).Error)
	t.Setenv("LOG_EXPORT_MAX_ROWS", "1000")
	rows := make([]model.Log, 607)
	now := time.Now().Unix() - 1
	for i := range rows {
		rows[i] = model.Log{UserId: 1, Type: model.LogTypeConsume, CreatedAt: now - int64(i/350), ChannelId: 9, RequestId: fmt.Sprint(i)}
	}
	require.NoError(t, db.CreateInBatches(rows, 20).Error)
	lines := callLogHandler(t, ExportAllLogs, 1, common.RoleAdminUser, "")
	require.Len(t, lines, len(rows)+1)
	require.Equal(t, true, lines[len(rows)]["success"])
	for i, line := range lines[:len(rows)] {
		want := 349 - i
		if i >= 350 {
			want = 606 - (i - 350)
		}
		require.Equal(t, fmt.Sprint(want), line["request_id"])
		require.Equal(t, "single-connection", line["channel_name"])
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("remove_after_count", func(tx *gorm.DB) {
		if tx.Statement.Table == "logs" && strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "count(") {
			tx.AddError(db.Delete(&rows[0]).Error)
		}
	}))
	lines = callLogHandler(t, ExportAllLogs, 1, common.RoleAdminUser, "")
	require.Len(t, lines, len(rows))
	require.Equal(t, false, lines[len(lines)-1]["success"])
}

func TestLogExportLimitedClickHouseSession(t *testing.T) {
	dsn := os.Getenv("AUDIT_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("AUDIT_CLICKHOUSE_DSN not set")
	}
	db, isolated := newAuditTestDatabase(t, "clickhouse", dsn)
	main, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, main, db, common.DatabaseTypeSQLite, common.DatabaseTypeClickHouse)
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	previous := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previous })
	t.Setenv("LOG_SQL_DSN", isolated)
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "0")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, main.AutoMigrate(&model.Channel{}))
	seedExportLogs(t, main, model.LOG_DB, time.Now().Unix())
	for _, mode := range []string{"limited", "filtered"} {
		t.Run(mode, func(t *testing.T) {
			target, err := url.Parse(isolated)
			require.NoError(t, err)
			q := target.Query()
			if mode == "limited" {
				q.Set("limit", "1")
				q.Set("offset", "1")
			} else {
				q.Set("additional_table_filters", "{'logs':'user_id=1'}")
			}
			target.RawQuery = q.Encode()
			limited, err := gorm.Open(clickhouse.New(clickhouse.Config{DSN: target.String(), SkipInitializeWithVersion: true}), &gorm.Config{})
			require.NoError(t, err)
			pool, err := limited.DB()
			require.NoError(t, err)
			prev := model.LOG_DB
			model.LOG_DB = limited
			defer func() { model.LOG_DB = prev; assert.NoError(t, pool.Close()) }()
			if mode == "limited" {
				var raw []model.Log
				require.NoError(t, limited.Raw("SELECT * FROM logs FINAL").Scan(&raw).Error)
				require.Len(t, raw, 1)
			}
			for _, admin := range []bool{false, true} {
				handler, role, want := ExportUserLogs, common.RoleCommonUser, []any{"a-2", "a-1"}
				if admin {
					handler, role, want = ExportAllLogs, common.RoleAdminUser, []any{"a-2", "b-1", "a-1"}
				}
				lines := callLogHandler(t, handler, 1, role, "start_timestamp="+fmt.Sprint(time.Now().Unix()-86400))
				require.Equal(t, mode == "limited", lines[len(lines)-1]["success"], "%v", lines)
				if mode == "limited" {
					require.Equal(t, want, exportedRequestIds(lines))
				} else {
					require.Len(t, lines, 1)
				}
			}
		})
	}
}
