package controller

import (
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 通用日志页的「用量 / RPM / TPM」徽标与列表共用同一套筛选参数。这里从真实
// handler 进、按 HTTP query 断言，锁住 `user` 关键词、请求 ID、类型与 self 视图
// 在统计接口上真的生效 —— 0.0.310 把 username 框换成 user 框后统计接口没解析
// user，列表筛成一个人而顶部仍是全站数字。
func TestLogStatsFilterContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))

	now := time.Now().Unix()
	alice := model.User{Id: 9421, Username: "contract-alice", Email: "contract-alice@stats.test", AffCode: "contract-aff-a"}
	bob := model.User{Id: 9422, Username: "contract-bob", Email: "contract-bob@stats.test", AffCode: "contract-aff-b"}
	require.NoError(t, db.Create(&alice).Error)
	require.NoError(t, db.Create(&bob).Error)
	for _, row := range []model.Log{
		{UserId: alice.Id, Username: alice.Username, CreatedAt: now, Type: model.LogTypeConsume, ModelName: "m-a", Quota: 30, PromptTokens: 10, CompletionTokens: 5, RequestId: "contract-a-now", Ip: "10.0.0.1"},
		{UserId: bob.Id, Username: bob.Username, CreatedAt: now, Type: model.LogTypeConsume, ModelName: "m-b", Quota: 70, PromptTokens: 20, CompletionTokens: 10, RequestId: "contract-b-now", Ip: "2001:db8::1"},
		{UserId: alice.Id, Username: alice.Username, CreatedAt: now - 3600, Type: model.LogTypeConsume, ModelName: "m-a", Quota: 5, PromptTokens: 4, CompletionTokens: 1, RequestId: "contract-a-old", Ip: "10.0.0.10"},
		{UserId: alice.Id, Username: alice.Username, CreatedAt: now, Type: model.LogTypeError, ModelName: "m-a", Quota: 999, RequestId: "contract-a-error"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}

	window := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*3600, now+3600)
	stat := func(handler gin.HandlerFunc, userId int, role int, query string) map[string]any {
		t.Helper()
		body := callLogHandler(t, handler, userId, role, query)
		require.Len(t, body, 1)
		require.Equal(t, true, body[0]["success"], "body: %v", body[0])
		return body[0]["data"].(map[string]any)
	}

	sitewide := map[string]any{"quota": float64(105), "rpm": float64(2), "tpm": float64(45)}
	assert.Equal(t, sitewide, stat(GetLogsStat, 99, common.RoleAdminUser, window))

	filtered := stat(GetLogsStat, 99, common.RoleAdminUser, window+"&user=contract-alice")
	assert.Equal(t, map[string]any{"quota": float64(35), "rpm": float64(1), "tpm": float64(15)}, filtered,
		"按用户关键词筛选后，统计必须同步收窄到该用户")

	assert.Equal(t, map[string]any{"quota": float64(0), "rpm": float64(0), "tpm": float64(0)},
		stat(GetLogsStat, 99, common.RoleAdminUser, window+"&user=contract-nobody"),
		"关键词没人匹配时统计为 0，不能回退成全站")

	assert.Equal(t, map[string]any{"quota": float64(70), "rpm": float64(1), "tpm": float64(30)},
		stat(GetLogsStat, 99, common.RoleAdminUser, window+"&request_id=contract-b-now"))

	assert.Equal(t, map[string]any{"quota": float64(0), "rpm": float64(0), "tpm": float64(0)},
		stat(GetLogsStat, 99, common.RoleAdminUser, window+"&type=5"),
		"筛到错误类型时用量不应仍是消费总额")

	listed := callLogHandler(t, GetAllLogs, 99, common.RoleAdminUser, "p=1&page_size=20&"+window+"&user=contract-alice")[0]
	require.Equal(t, true, listed["success"])
	assert.EqualValues(t, 3, listed["data"].(map[string]any)["total"], "同一 user 参数下列表命中 alice 的 3 条日志")

	self := stat(GetLogsSelfStat, alice.Id, common.RoleCommonUser, window)
	assert.Equal(t, map[string]any{"quota": float64(35), "rpm": float64(1), "tpm": float64(15)}, self,
		"self 视图按登录用户 id 统计，和 /api/log/self 的列表口径一致")

	selfWithUser := stat(GetLogsSelfStat, alice.Id, common.RoleCommonUser, window+"&user=contract-bob")
	assert.Equal(t, self, selfWithUser, "非管理员传 user 参数不能越过本人范围")

	setting := operation_setting.GetLogSetting()
	previousExport := setting.UserExportEnabled
	setting.UserExportEnabled = true
	t.Cleanup(func() { setting.UserExportEnabled = previousExport })
	ipQuery := window + "&ip=10.0.0.1,2001:DB8:*"
	for _, tc := range []struct {
		name                string
		list, stats, export gin.HandlerFunc
		id, role            int
		query               string
		requestIDs          []any
		wantStats           map[string]any
	}{
		{
			"admin", GetAllLogs, GetLogsStat, ExportAllLogs, 99, common.RoleAdminUser,
			ipQuery, []any{"contract-a-now", "contract-b-now"},
			map[string]any{"quota": float64(100), "rpm": float64(2), "tpm": float64(45)},
		},
		{
			"self", GetUserLogs, GetLogsSelfStat, ExportUserLogs, alice.Id, common.RoleCommonUser,
			ipQuery + "&user=contract-bob&user_id=9422&username=contract-bob&channel=9", []any{"contract-a-now"},
			map[string]any{"quota": float64(30), "rpm": float64(1), "tpm": float64(15)},
		},
	} {
		t.Run("ip/"+tc.name, func(t *testing.T) {
			page := callLogHandler(t, tc.list, tc.id, tc.role, tc.query)[0]
			require.Equal(t, true, page["success"], "%v", page)
			data := page["data"].(map[string]any)
			assert.EqualValues(t, len(tc.requestIDs), data["total"])
			var ids []any
			for _, item := range data["items"].([]any) {
				ids = append(ids, item.(map[string]any)["request_id"])
			}
			assert.ElementsMatch(t, tc.requestIDs, ids)
			assert.Equal(t, tc.wantStats, stat(tc.stats, tc.id, tc.role, tc.query))

			lines := callLogHandler(t, tc.export, tc.id, tc.role, tc.query)
			require.Equal(t, true, lines[len(lines)-1]["success"], "%v", lines)
			assert.ElementsMatch(t, tc.requestIDs, exportedRequestIds(lines))

			for _, handler := range []gin.HandlerFunc{tc.list, tc.stats, tc.export} {
				rejected := callLogHandler(t, handler, tc.id, tc.role, window+"&ip=10.0.0.1,*%00ab")
				require.Len(t, rejected, 1)
				assert.Equal(t, false, rejected[0]["success"])
				assert.Equal(t, "The IP filter cannot contain control characters", rejected[0]["message_key"])
			}
		})
	}
}

func TestLogFilterBounds(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.AuditLog{}))
	users := make([]model.User, 201)
	for i := range users {
		users[i] = model.User{Username: fmt.Sprintf("matches-%d", i), AffCode: fmt.Sprintf("aff-%d", i)}
	}
	require.NoError(t, db.CreateInBatches(users[:200], 20).Error)
	require.True(t, callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, "user=matches-")[0]["success"].(bool))
	require.NoError(t, db.Create(&users[200]).Error)
	for _, handler := range []gin.HandlerFunc{GetAllLogs, GetLogsStat, ExportAllLogs} {
		resp := callLogHandler(t, handler, 1, common.RoleAdminUser, "user=matches-")[0]
		require.Equal(t, "More than 200 users match. Narrow your search.", resp["message_key"])
		for _, q := range []string{"start_timestamp=x", "end_timestamp=-1", "from=42&to=41", "to=bad", "from=-1", "from=100&to=0", "start_timestamp=0&from=100", "start_timestamp=100&from=0", "from=100&from=bad", "from=100&from=%ZZ", "to=%", "end_timestamp=123&to=%2", "from=", "to=0&end_timestamp=1", "to=1&to=2"} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/?"+q, nil)
			handler(c)
			require.Equal(t, 400, w.Code, q)
		}
	}
	for _, q := range []string{"from=100&from=100&start_timestamp=100", "to=0&end_timestamp=0", "from=0&from=0"} {
		resp := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, q)
		require.Equal(t, true, resp[0]["success"], q)
	}
	require.Equal(t, false, callLogHandler(t, GetAuditLogs, 1, common.RoleAdminUser, "p=10002&page_size=100")[0]["success"])
	for _, page := range [][2]int{{-1, 10}, {1_000_001, 10}, {0, 101}, {0, 0}} {
		_, _, err := model.GetAuditLogs(model.AuditLogFilter{}, page[0], page[1], common.RoleAdminUser)
		require.Error(t, err)
	}
	_, _, err := model.GetAuditLogs(model.AuditLogFilter{}, 1_000_000, 100, common.RoleAdminUser)
	require.NoError(t, err)
}
