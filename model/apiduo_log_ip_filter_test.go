package model

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLogIPFilter(t *testing.T) {
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		t.Run(string(dialect), func(t *testing.T) {
			db := newLogIPTestDB(t, dialect)
			now := time.Now().Unix()
			rows := []Log{
				{Id: 1, UserId: 7, Ip: "10.0.0.1", CreatedAt: now, Type: LogTypeConsume, Quota: 10, PromptTokens: 2, CompletionTokens: 3},
				{Id: 2, UserId: 7, Ip: "10.0.0.10", CreatedAt: now, Type: LogTypeConsume, Quota: 20, PromptTokens: 6},
				{Id: 3, UserId: 8, Ip: "2001:db8::a", CreatedAt: now, Type: LogTypeConsume, Quota: 30, PromptTokens: 7},
				{Id: 4, UserId: 7, Ip: "2001:db8::ab", CreatedAt: now, Type: LogTypeConsume, Quota: 40, PromptTokens: 8},
				{Id: 5, UserId: 7, Ip: "", CreatedAt: now, Type: LogTypeError},
				{Id: 6, UserId: 7, Ip: "2001:DB9::B", CreatedAt: now, Type: LogTypeError},
				{Id: 7, UserId: 7, Ip: "2001:0DBA:0000:0000:0000:0000:0000:000C", CreatedAt: now, Type: LogTypeError},
				{Id: 8, UserId: 7, Ip: "2001:dBc::D", CreatedAt: now, Type: LogTypeError},
			}
			require.NoError(t, db.Select("id", "user_id", "ip", "created_at", "type", "quota", "prompt_tokens", "completion_tokens").Create(&rows).Error)

			for _, tc := range []struct {
				input string
				want  []int
			}{
				{"", []int{1, 2, 3, 4, 5, 6, 7, 8}},
				{" \t\n ", []int{1, 2, 3, 4, 5, 6, 7, 8}},
				{" , ,, ", []int{1, 2, 3, 4, 5, 6, 7, 8}},
				{" 10.0.0.1 ", []int{1}},
				{"2001:0DB8:0000:0000:0000:0000:0000:000A", []int{3}},
				{"10.0.", []int{1, 2}},
				{"10.0", []int{1, 2}},
				{"2001:DB8:", []int{3, 4}},
				{"10.*.1", []int{1}},
				{"2001:DB8:%b", []int{4}},
				{"2001:DB9::B", []int{6}},
				{"2001:db9::b", []int{6}},
				{"*DB9*", []int{6}},
				{"2001:0DBA:0000:0000:0000:0000:0000:000C", []int{7}},
				{"2001:0dba:0000:0000:0000:0000:0000:000c", []int{7}},
				{"2001:dba::c", []int{7}},
				{"2001:dbc::d", []int{8}},
				{"2001:db9:", []int{6}},
				{"2001:0dba:", []int{7}},
				{"2001:*:000c", []int{7}},
				{strings.Repeat("10.0.,", 64), []int{1, 2}},
				{strings.Repeat(" ", 1016) + "10.0.0.1", []int{1}},
				{",10.0.0.10,, 2001:DB8::A\t10.0.0.1,", []int{1, 2, 3}},
				{"10_0*", nil},
			} {
				logs, total, err := GetAllLogs(LogFilter{Ip: tc.input}, 0, 20)
				require.NoError(t, err, "ip=%q", tc.input)
				assert.EqualValues(t, len(tc.want), total, "ip=%q", tc.input)
				var ids []int
				for _, log := range logs {
					ids = append(ids, log.Id)
				}
				assert.ElementsMatch(t, tc.want, ids, "ip=%q", tc.input)
			}

			for _, invalid := range []string{"%", "*", "10.%%", "10.0.0.1,10.**", "a*b*c*d"} {
				_, _, err := GetAllLogs(LogFilter{Ip: invalid}, 0, 20)
				assert.Error(t, err, "ip=%q", invalid)
			}
			for _, tc := range []struct{ input, message string }{
				{"*\x00ab", "The IP filter cannot contain control characters"},
				{"10.0.0.1,*\x00ab", "The IP filter cannot contain control characters"},
				{"10.0.\u007f", "The IP filter cannot contain control characters"},
				{strings.Repeat("10.0.,", 65), "The IP filter accepts at most 64 values"},
				{strings.Repeat(" ", 1017) + "10.0.0.1", "The IP filter cannot exceed 1024 bytes"},
				{strings.Repeat("界", 342), "The IP filter cannot exceed 1024 bytes"},
			} {
				_, _, err := GetAllLogs(LogFilter{Ip: tc.input}, 0, 20)
				var message *common.Message
				require.ErrorAs(t, err, &message)
				assert.EqualError(t, err, tc.message)
			}

			filter := LogFilter{Ip: "10.0.0.1,2001:DB8:*"}
			all, err := SumLogStats(filter, 0)
			require.NoError(t, err)
			assert.Equal(t, Stat{Quota: 80, Rpm: 3, Tpm: 20}, all)
			self, err := SumLogStats(filter, 7)
			require.NoError(t, err)
			assert.Equal(t, Stat{Quota: 50, Rpm: 2, Tpm: 13}, self)
			count, err := CountLogsForExport(t.Context(), filter, 7)
			require.NoError(t, err)
			assert.EqualValues(t, 2, count)
		})
	}
}

func TestLogIPFilterDeduplicatesPredicates(t *testing.T) {
	db := newLogStatsTestDB(t).Session(&gorm.Session{DryRun: true})
	filter := LogFilter{Ip: "10.0.0.1,10.0.0.1,2001:0DB8::A,2001:db8::a,10.0.,10.0.*,10.0.%,2001:DB8:*,2001:db8:,*DB9*,%db9%"}
	tx, err := filter.apply(db.Model(&Log{}))
	require.NoError(t, err)
	stmt := tx.Find(&[]Log{}).Statement
	query := stmt.SQL.String()
	assert.Equal(t, 1, strings.Count(query, "logs.ip IN ("))
	assert.Equal(t, 1, strings.Count(query, "LOWER(logs.ip) IN ("))
	assert.Equal(t, 1, strings.Count(query, "logs.ip LIKE ? ESCAPE '!'"))
	assert.Equal(t, 2, strings.Count(query, "LOWER(logs.ip) LIKE ? ESCAPE '!'"))
	const expanded = "2001:0db8:0000:0000:0000:0000:0000:000a"
	assert.ElementsMatch(t, []any{
		"10.0.0.1", "2001:0DB8::A", "2001:0db8::a", "2001:db8::a", expanded, strings.ToUpper(expanded),
		"2001:0db8::a", "2001:db8::a", expanded,
		"10.0.%", "2001:db8:%", "%db9%",
	}, stmt.Vars)

	tx, err = (LogFilter{Ip: "10.0.0.1,10.0.0.1"}).apply(db.Model(&Log{}))
	require.NoError(t, err)
	stmt = tx.Find(&[]Log{}).Statement
	assert.Contains(t, stmt.SQL.String(), "logs.ip = ?")
	assert.NotContains(t, stmt.SQL.String(), "LOWER(")
	assert.Equal(t, []any{"10.0.0.1"}, stmt.Vars)
}

func TestLogIPNormalization(t *testing.T) {
	assert.Equal(t, "2001:db8::a", normalizeLogIP("2001:0DB8:0000:0000:0000:0000:0000:000A"))
	assert.Equal(t, "10.0.0.1", normalizeLogIP("10.0.0.1"))
	assert.Equal(t, "Unknown", normalizeLogIP("Unknown"))
	assert.Empty(t, normalizeLogIP(""))
}

func TestLogIPCanonicalWrites(t *testing.T) {
	db := newLogStatsTestDB(t)
	user := createIPSettingTestUser(t, 1)
	const raw = "2001:0DB8:0000:0000:0000:0000:0000:000A"
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Request.RemoteAddr = "127.0.0.1:4321"
	c.Request.Header.Set("X-Forwarded-For", raw)
	RecordTopupLog(user.Id, common.NewMessage("Top-up"), raw, "", "")
	RecordErrorLog(c, user.Id, 0, "test", "", "error", 0, 0, false, "", NewLogOther())
	RecordConsumeLog(c, user.Id, RecordConsumeLogParams{ModelName: "test"})

	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 3)
	for _, log := range logs {
		assert.Equal(t, "2001:db8::a", log.Ip, "log type %d", log.Type)
	}
}

func newLogIPTestDB(t *testing.T, dialect common.DatabaseType) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	versionQuery := "SELECT version()"
	switch dialect {
	case common.DatabaseTypeSQLite:
		driver = sqlite.Open(":memory:")
		versionQuery = "SELECT sqlite_version()"
	case common.DatabaseTypeMySQL:
		dsn := os.Getenv("TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		driver = mysql.Open(dsn)
	case common.DatabaseTypePostgreSQL:
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		driver = postgres.Open(dsn)
	}
	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	previousDB, previousType := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(dialect)
	t.Cleanup(func() {
		LOG_DB = previousDB
		common.SetLogDatabaseType(previousType)
		assert.NoError(t, pool.Close())
	})
	var version string
	require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database version: %s", version)
	// LogFilter 使用固定表名 logs，连接级临时表可隔离同名的现有日志。
	require.NoError(t, db.Exec(`CREATE TEMPORARY TABLE logs (
		id INTEGER PRIMARY KEY, user_id INTEGER, ip VARCHAR(64), created_at BIGINT,
		type INTEGER, quota INTEGER, prompt_tokens INTEGER, completion_tokens INTEGER,
		task_event_key VARCHAR(64)
	)`).Error)
	return db
}
