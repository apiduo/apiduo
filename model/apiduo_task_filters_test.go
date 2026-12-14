package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// useApiduoTaskTestDB 让这套用例在 SQLite 之外跑同一份样本。
//
//	TEST_TASK_DB_DIALECT=postgres TEST_POSTGRES_DSN=... go test ./model -run TestApiduoTask
//	TEST_TASK_DB_DIALECT=mysql    TEST_MYSQL_DSN=...    go test ./model -run TestApiduoTask
//
// 与 controller 的 openTaskDialectDatabase 同一套开关，CI 不设变量时仍是 TestMain
// 的 SQLite。存在的理由：模型筛选的三种方言各写一套 JSON 取值表达式，
// 「只测过一种、另外两种靠语法自信」正是线上最容易翻车的地方。
func useApiduoTaskTestDB(t *testing.T) {
	t.Helper()
	dialect := os.Getenv("TEST_TASK_DB_DIALECT")
	if dialect == "" || dialect == "sqlite" {
		return
	}

	var driver gorm.Dialector
	switch dialect {
	case "postgres":
		driver = postgres.New(postgres.Config{
			DSN:                  os.Getenv("TEST_POSTGRES_DSN"),
			PreferSimpleProtocol: true,
		})
	case "mysql":
		driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
	default:
		t.Fatalf("unsupported test dialect %q", dialect)
	}

	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	// tasks 表归本用例独占：跑前跑后都重建，避免残留样本让断言串味。
	require.NoError(t, db.Migrator().DropTable(&Task{}))
	require.NoError(t, db.AutoMigrate(&Task{}))

	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		_ = db.Migrator().DropTable(&Task{})
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	t.Logf("task filter test database: %s", dialect)
}

// newApiduoTaskFilterFixture 清空 tasks 表并写入固定的样本。
// 这些样本刻意覆盖：只有 origin、origin 与 upstream 不同、properties 为空、
// 以及名字里带 LIKE 元字符的模型名。
func newApiduoTaskFilterFixture(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Where("1 = 1").Delete(&Task{}).Error)

	tasks := []*Task{
		{
			TaskID: "origin-only", Platform: constant.TaskPlatform("kling"), UserId: 1, ChannelId: 11,
			Action: "text_to_video", Status: TaskStatusSuccess, SubmitTime: 100,
			Properties: Properties{OriginModelName: "MiniMax-Hailuo-2.3"},
		},
		{
			TaskID: "mapped", Platform: constant.TaskPlatform("kling"), UserId: 1, ChannelId: 11,
			Action: "text_to_video", Status: TaskStatusFailure, SubmitTime: 200,
			Properties: Properties{OriginModelName: "flux-3-image", UpstreamModelName: "bfl/flux-3"},
		},
		{
			TaskID: "empty-props", Platform: constant.TaskPlatform("suno"), UserId: 2, ChannelId: 12,
			Action: "music", Status: TaskStatusInProgress, SubmitTime: 300,
			Properties: Properties{},
		},
		{
			TaskID: "literal-percent", Platform: constant.TaskPlatform("suno"), UserId: 2, ChannelId: 12,
			Action: "music", Status: TaskStatusQueued, SubmitTime: 400,
			Properties: Properties{OriginModelName: "wan_2.5%preview"},
		},
	}
	for _, task := range tasks {
		require.NoError(t, DB.Create(task).Error)
	}
}

func listApiduoTaskIDs(t *testing.T, params SyncTaskQueryParams) []string {
	t.Helper()
	found := TaskGetAllTasks(0, 50, params)
	ids := make([]string, 0, len(found))
	for _, task := range found {
		ids = append(ids, task.TaskID)
	}
	require.Equal(t, int(TaskCountAllTasks(params)), len(ids), "count must agree with the list")
	return ids
}

func TestApiduoTaskModelFilter(t *testing.T) {
	useApiduoTaskTestDB(t)
	newApiduoTaskFilterFixture(t)

	tests := []struct {
		name  string
		model string
		want  []string
	}{
		{name: "origin only", model: "MiniMax-Hailuo-2.3", want: []string{"origin-only"}},
		{name: "origin substring and case insensitive", model: "hailuo", want: []string{"origin-only"}},
		{name: "upstream name", model: "bfl/flux", want: []string{"mapped"}},
		{name: "origin wins over upstream for the same row", model: "flux-3-image", want: []string{"mapped"}},
		{name: "wildcard is a literal", model: "%", want: []string{"literal-percent"}},
		{name: "underscore is a literal", model: "wan_2.5", want: []string{"literal-percent"}},
		{name: "underscore does not match other characters", model: "wan.2.5", want: []string{}},
		{name: "no match", model: "gpt-4o", want: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, listApiduoTaskIDs(t, SyncTaskQueryParams{Model: test.model}))
		})
	}
}

func TestApiduoTaskModelFilterScopedToUser(t *testing.T) {
	useApiduoTaskTestDB(t)
	newApiduoTaskFilterFixture(t)

	items := TaskGetAllUserTask(2, 0, 50, SyncTaskQueryParams{Model: "hailuo"})
	assert.Empty(t, items, "another user's task must not leak through the model filter")
	assert.Equal(t, int64(0), TaskCountAllUserTask(2, SyncTaskQueryParams{Model: "hailuo"}))

	items = TaskGetAllUserTask(1, 0, 50, SyncTaskQueryParams{Model: "hailuo"})
	require.Len(t, items, 1)
	assert.Equal(t, "origin-only", items[0].TaskID)
}

// properties 列在 SQLite 上是 TEXT（GORM 的 type:json 只是声明，SQLite 不做校验），
// 旧版本或手工改库都可能留下坏 JSON。MySQL/PostgreSQL 的 json 列由数据库保证合法，
// 这条只对 SQLite 有意义 —— 而它正是最容易「一行脏数据让整页 500」的那条路径。
func TestApiduoTaskModelFilterToleratesBrokenJSONRow(t *testing.T) {
	useApiduoTaskTestDB(t)
	if DB.Dialector.Name() != "sqlite" {
		t.Skip("only SQLite stores properties as TEXT without validation")
	}
	newApiduoTaskFilterFixture(t)
	require.NoError(t, DB.Exec(
		"INSERT INTO tasks (task_id, platform, user_id, channel_id, action, status, submit_time, properties) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		"broken-json", "kling", 9, 99, "text_to_video", "SUCCESS", 500, "{oops",
	).Error)

	// 坏 JSON 里的字面量不该被当成命中，也不该让整条查询报错。
	assert.Empty(t, listApiduoTaskIDs(t, SyncTaskQueryParams{Model: "oops"}))
	assert.Equal(t,
		[]string{"origin-only"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Model: "hailuo"}),
		"a broken row must not break the whole page",
	)
}

func TestApiduoTaskStatusFilter(t *testing.T) {
	useApiduoTaskTestDB(t)
	newApiduoTaskFilterFixture(t)

	// 前端把「排队中」展开成三个库内状态，等值 Status 被清空后走集合。
	queued := ParseApiduoTaskStatuses("NOT_START,QUEUED,SUBMITTED")
	require.Equal(t, []string{"NOT_START", "QUEUED", "SUBMITTED"}, queued)
	assert.Equal(t,
		[]string{"literal-percent"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Statuses: queued}),
	)

	assert.Equal(t,
		[]string{"mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Statuses: ParseApiduoTaskStatuses("FAILURE")}),
	)

	// 拼错的状态必须是空结果。曾经的实现先过白名单、把非法值丢掉，
	// 于是「不过滤」生效 ⇒ 一次笔误返回全量，线上排查会被这个骗。
	assert.Empty(t,
		listApiduoTaskIDs(t, SyncTaskQueryParams{Statuses: ParseApiduoTaskStatuses("FAILUR")}),
		"an unknown status must match nothing, not everything",
	)
}

func TestApiduoTaskStatusFilterAndModelCombine(t *testing.T) {
	useApiduoTaskTestDB(t)
	newApiduoTaskFilterFixture(t)

	combined := SyncTaskQueryParams{
		Model:    "flux",
		Statuses: ParseApiduoTaskStatuses("SUCCESS"),
	}
	assert.Empty(t, listApiduoTaskIDs(t, combined), "model and status must be ANDed")
}

// 任务表不存 username：按用户名筛走 users 子查询换成 user_id 集合。
// 精确、模糊（含 %）与不存在的用户名都要有确定答案，且 user_id 与 username
// 两条路径对同一批任务必须给出同样的结果。
func TestApiduoTaskUsernameFilter(t *testing.T) {
	useApiduoTaskTestDB(t)
	newApiduoTaskFilterFixture(t)
	require.NoError(t, DB.Where("id IN ?", []int{9101, 9102}).Delete(&User{}).Error)
	require.NoError(t, DB.Create(&User{Id: 9101, Username: "apiduo-filter-alice", AffCode: "apiduo-filter-aff-1"}).Error)
	require.NoError(t, DB.Create(&User{Id: 9102, Username: "apiduo-filter-bob", AffCode: "apiduo-filter-aff-2"}).Error)
	t.Cleanup(func() { require.NoError(t, DB.Where("id IN ?", []int{9101, 9102}).Delete(&User{}).Error) })

	// fixture 用 UserId 1/2；这里另建一组 user_id 匹配的行不如直接复用 1/2 的
	// 语义：把 fixture 的两行任务挂到真实存在的用户名上，再验过滤。
	require.NoError(t, DB.Model(&Task{}).Where("user_id = ?", 1).Update("user_id", 9101).Error)
	require.NoError(t, DB.Model(&Task{}).Where("user_id = ?", 2).Update("user_id", 9102).Error)

	assert.ElementsMatch(t,
		[]string{"origin-only", "mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Username: "apiduo-filter-alice"}),
	)
	assert.ElementsMatch(t,
		[]string{"empty-props", "literal-percent"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Username: "apiduo-filter-bob"}),
	)
	assert.ElementsMatch(t,
		[]string{"origin-only", "mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{Username: "apiduo-filter-%alice"}),
		"a value containing % is a LIKE pattern",
	)
	assert.Empty(t, listApiduoTaskIDs(t, SyncTaskQueryParams{Username: "apiduo-filter-nobody"}))
	assert.ElementsMatch(t,
		[]string{"origin-only", "mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{UserID: "9101"}),
		"user_id and username must select the same rows",
	)
	assert.ElementsMatch(t,
		[]string{"origin-only", "mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{UserKeyword: "apiduo-filter-alice"}),
		"the user keyword resolves through the same search as the users page",
	)
	assert.ElementsMatch(t,
		[]string{"origin-only", "mapped"},
		listApiduoTaskIDs(t, SyncTaskQueryParams{UserKeyword: "9101"}),
		"a numeric keyword also matches the user id",
	)
	assert.Empty(t,
		listApiduoTaskIDs(t, SyncTaskQueryParams{UserKeyword: "apiduo-filter-nobody"}),
		"an unmatched keyword must match nothing, not everything",
	)
}

func TestParseApiduoTaskStatuses(t *testing.T) {
	assert.Empty(t, ParseApiduoTaskStatuses(""))
	assert.Empty(t, ParseApiduoTaskStatuses(" , ,"), "only separators means no filter")
	assert.Equal(t,
		[]string{"SUCCESS", "FAILURE"},
		ParseApiduoTaskStatuses(" SUCCESS , FAILURE ,SUCCESS, "),
		"whitespace, duplicates and a trailing comma are normalized",
	)
	// 值随参数占位符进 SQL，不拼字符串，所以未知值原样保留是安全的；
	// 换来的语义是「未知 = 空结果」，与上游等值匹配一致。
	assert.Equal(t,
		[]string{"DROP TABLE tasks"},
		ParseApiduoTaskStatuses("DROP TABLE tasks"),
		"unknown values are passed through as literal values",
	)
	assert.Equal(t,
		[]string{"success"},
		ParseApiduoTaskStatuses("success"),
		"case is preserved: the database decides how it compares",
	)
}

func TestApiduoTaskModelJSONExprPerDialect(t *testing.T) {
	origin, upstream, valid := apiduoTaskModelJSONExpr("mysql")
	assert.Contains(t, origin, "JSON_UNQUOTE(JSON_EXTRACT(properties, '$.origin_model_name'))")
	assert.Contains(t, upstream, "JSON_UNQUOTE(JSON_EXTRACT(properties, '$.upstream_model_name'))")
	assert.Contains(t, valid, "JSON_VALID(properties)", "one malformed row must not break the whole page")

	origin, upstream, valid = apiduoTaskModelJSONExpr("postgres")
	assert.Equal(t, "properties->>'origin_model_name'", origin)
	assert.Equal(t, "properties->>'upstream_model_name'", upstream)
	assert.Equal(t, "properties IS NOT NULL", valid)

	origin, upstream, valid = apiduoTaskModelJSONExpr("sqlite")
	assert.Contains(t, origin, "json_extract(properties, '$.origin_model_name')")
	assert.Contains(t, upstream, "json_extract(properties, '$.upstream_model_name')")
	assert.Contains(t, valid, "json_valid(properties)")

	origin, upstream, valid = apiduoTaskModelJSONExpr("sqlserver")
	assert.Empty(t, origin)
	assert.Empty(t, upstream)
	assert.Empty(t, valid)
}

func TestApiduoTaskModelLikeLiteral(t *testing.T) {
	assert.Equal(t, "abc", apiduoTaskModelLikeLiteral("abc"))
	assert.Equal(t, "!%", apiduoTaskModelLikeLiteral("%"))
	assert.Equal(t, "!_", apiduoTaskModelLikeLiteral("_"))
	assert.Equal(t, "!!", apiduoTaskModelLikeLiteral("!"), "the escape char itself must be escaped first")
}
