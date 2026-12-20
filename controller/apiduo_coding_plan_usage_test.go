package controller

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserGetCodingPlanUsageReturnsAggregatesAndDefaults(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	now := time.Now().Unix()
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: 42, CreatedAt: now, Type: model.LogTypeConsume, Group: model.CodingPlanLogGroup,
		ModelName: "claude-sonnet-4-5", PromptTokens: 100, CompletionTokens: 20, Quota: 55,
		UseTimeMs: 800, TokenName: "dev", RequestId: "usage-1",
	}).Error)
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: 42, CreatedAt: now, Type: model.LogTypeConsume, Group: "default",
		ModelName: "gpt-5.4", PromptTokens: 1, Quota: 99, RequestId: "usage-2",
	}).Error)

	query := func(t *testing.T, target string) model.CodingPlanUsage {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, target, nil)
		request.Header.Set("X-Test-User-Id", "42")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		require.Equal(t, http.StatusOK, recorder.Code)
		envelope := decodeCodingPlanEnvelope(t, recorder)
		require.True(t, envelope.Success, envelope.Message)
		var usage model.CodingPlanUsage
		require.NoError(t, json.Unmarshal(envelope.Data, &usage))
		return usage
	}

	usage := query(t, "/coding-plan/usage?days=7&tz_offset_minutes=480")
	assert.Equal(t, 7, usage.Days)
	assert.Equal(t, 480, usage.TzOffsetMinutes)
	assert.Len(t, usage.Series, 7)
	assert.Equal(t, int64(1), usage.Summary.Requests, "只统计 coding 分组的消费日志")
	assert.EqualValues(t, 55, usage.Summary.Consumed)
	assert.EqualValues(t, 100, usage.Summary.PromptTokens)
	assert.EqualValues(t, 20, usage.Summary.CompletionTokens)
	require.Len(t, usage.Models, 1)
	assert.Equal(t, "claude-sonnet-4-5", usage.Models[0].Model)
	require.Len(t, usage.Recent, 1)
	assert.Equal(t, "claude-sonnet-4-5", usage.Recent[0].Model)
	assert.Equal(t, "dev", usage.Recent[0].TokenName)

	fallback := query(t, "/coding-plan/usage?days=abc&tz_offset_minutes=9999")
	assert.Equal(t, 7, fallback.Days, "非法 days 回落 7 天")
	assert.NotEqual(t, 9999, fallback.TzOffsetMinutes, "越界时区回落服务器本地时区")
	assert.Len(t, fallback.Series, 7)
}

func TestCodingPlanSubscriptionUsageAndSeats(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	sub := createCodingTestSubscription(t, 42, 5)
	require.NoError(t, model.DB.Model(&sub).Updates(map[string]any{"coding_team_seats": 3, "coding_seat_token_limit": 2}).Error)
	base := "/coding-plan/subscriptions/" + strconv.Itoa(sub.Id)
	request := func(method, path string, uid int, body any) codingPlanEnvelope {
		t.Helper()
		r := codingPlanUserRequest(engine, method, path, uid, body)
		require.Equal(t, http.StatusOK, r.Code)
		return decodeCodingPlanEnvelope(t, r)
	}
	for _, path := range []string{"/seats", "/usage", "/usage/logs", "/usage/export"} {
		for _, uid := range []int{0, 41} {
			if path == "/usage/export" && uid == 0 {
				resp := codingPlanUserRequest(engine, "GET", base+path, uid, nil)
				require.Equal(t, http.StatusForbidden, resp.Code)
				env := decodeCodingPlanEnvelope(t, resp)
				assert.False(t, env.Success)
				assert.Empty(t, env.Data)
				assert.Equal(t, "AUTH_SESSION_REQUIRED", env.Code)
				continue
			}
			env := request("GET", base+path, uid, nil)
			assert.False(t, env.Success)
			assert.Empty(t, env.Data)
			assert.Equal(t, "Coding Plan subscription not found", env.Message)
		}
	}
	env := request("GET", base+"/seats", 42, nil)
	require.True(t, env.Success, env.Message)
	var list model.CodingPlanSeatList
	require.NoError(t, common.Unmarshal(env.Data, &list))
	require.Empty(t, list.Seats)
	assert.True(t, list.TeamEnabled)
	assert.Equal(t, 3, list.CodingTeamSeats)
	assert.Equal(t, 2, list.CodingSeatTokenLimit)
	assert.Equal(t, 5, list.CodingTokenLimit)
	assert.Zero(t, list.UsedSeatSlots)
	env = request("POST", "/coding-plan/tokens", 42, gin.H{"subscription_id": sub.Id, "name": "A"})
	assert.Equal(t, "coding_team_seat_required", env.Code)
	env = request("POST", base+"/seats", 42, gin.H{"name": "A,组", "kind": "personal"})
	require.True(t, env.Success, env.Message)
	var seat model.CodingPlanSeatView
	require.NoError(t, common.Unmarshal(env.Data, &seat))
	assert.NotContains(t, string(env.Data), "created_by")
	assert.Contains(t, string(env.Data), `"reserved_quota":0`)
	seatPath := base + "/seats/" + strconv.Itoa(seat.Id)
	env = request("PATCH", seatPath, 42, gin.H{"note": "versioned", "expected_version": 1, "budget_mode": "enforced", "budget_quota": 90})
	require.True(t, env.Success, env.Message)
	assert.Contains(t, string(env.Data), `"budget_mode":"enforced"`)
	assert.Contains(t, string(env.Data), `"usage_available":true`)
	env = request("PATCH", seatPath, 42, gin.H{"note": "stale", "expected_version": 1})
	assert.Equal(t, "coding_team_version_conflict", env.Code)
	env = request("POST", "/coding-plan/tokens", 42, gin.H{"name": "A", "seat_id": seat.Id, "subscription_id": sub.Id})
	require.True(t, env.Success, env.Message)
	var token CodingPlanTokenView
	require.NoError(t, common.Unmarshal(env.Data, &token))
	assert.Equal(t, seat.Name, token.SeatName)
	env = request("PATCH", "/coding-plan/tokens/"+strconv.Itoa(token.Id), 42, gin.H{"seat_id": seat.Id + 1})
	assert.False(t, env.Success)
	env = request("GET", "/coding-plan/tokens", 42, nil)
	require.True(t, env.Success)
	assert.Contains(t, string(env.Data), `"seat_name":"A,组"`)
	assert.NotContains(t, string(env.Data), "plaintext")
	now := time.Now().Add(-time.Second)
	row := model.Log{RequestId: "first", UserId: 42, Type: model.LogTypeConsume, Group: model.CodingPlanLogGroup, CreatedAt: now.Unix(), CodingSubscriptionId: sub.Id, CodingSeatId: seat.Id, CodingTokenId: token.Id, ModelName: "m", TokenName: "a\"b\nc", Quota: 123, UseTimeMs: 201}
	require.NoError(t, model.LOG_DB.Create(&row).Error)
	env = request("GET", base+"/usage?range=bad&tz_offset_minutes=-1000&seat_id=-2&token_id=bad", 42, nil)
	require.True(t, env.Success, env.Message)
	var usage model.CodingPlanScopedUsage
	require.NoError(t, common.Unmarshal(env.Data, &usage))
	assert.Equal(t, "7d", usage.Range)
	assert.Equal(t, 7, usage.Days)
	assert.Equal(t, model.CodingPlanUsageFilters{}, usage.Filters)
	assert.EqualValues(t, 123, usage.Summary.Consumed)
	assert.Equal(t, sub.Id, usage.SubscriptionId)
	assert.NotEqual(t, -1000, usage.TzOffsetMinutes)
	env = request("GET", base+"/usage/export?tz_offset_minutes=480", 42, nil)
	require.True(t, env.Success, env.Message)
	var export struct{ Filename, Content string }
	require.NoError(t, common.Unmarshal(env.Data, &export))
	assert.Regexp(t, "^tokenplan-usage-"+strconv.Itoa(sub.Id)+"-7d-[0-9]{8}\\.csv$", export.Filename)
	assert.True(t, strings.HasPrefix(export.Content, "\ufeff时间,分组ID,分组,KeyID,Key,模型,输入Token,输出Token,累计正向扣费,净消耗额度,耗时ms,原始请求ID\n"))
	data, err := csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, data, 2)
	assert.Equal(t, []string{now.In(time.FixedZone("", 28800)).Format(time.DateTime), strconv.Itoa(seat.Id), seat.Name, strconv.Itoa(token.Id), row.TokenName, "m", "0", "0", "123", "123", "201", row.RequestId}, data[1])
	rows := make([]model.Log, 4999)
	row.Id = 0
	for i := range rows {
		rows[i] = row
		rows[i].RequestId = "export-" + strconv.Itoa(i)
	}
	require.NoError(t, model.LOG_DB.CreateInBatches(&rows, 100).Error)
	env = request("GET", base+"/usage/export", 42, nil)
	require.True(t, env.Success, env.Message)
	require.NoError(t, common.Unmarshal(env.Data, &export))
	data, err = csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, data, 5001)
	row.RequestId = "over-limit"
	require.NoError(t, model.LOG_DB.Create(&row).Error)
	env = request("GET", base+"/usage/export", 42, nil)
	assert.False(t, env.Success)
	assert.Equal(t, "Export exceeds 5000 rows, narrow the range", env.Message)
	env = request("GET", base+"/usage/logs?cursor=abc&limit=-2", 42, nil)
	require.True(t, env.Success, env.Message)
	var page model.CodingPlanUsageLogs
	require.NoError(t, common.Unmarshal(env.Data, &page))
	assert.Len(t, page.Rows, 20)
	assert.NotEmpty(t, page.NextCursor)
	for _, action := range []string{"suspend", "resume", "archive"} {
		env = request("POST", seatPath+"/"+action, 42, nil)
		require.True(t, env.Success, env.Message)
	}
}

func TestCodingPlanScopedUsageRequiresAuth(t *testing.T) {
	setupAccessTokenAudit(t)
	engine := gin.New()
	engine.GET("/api/apiduo/coding-plan/subscriptions/:id/usage", middleware.UserAuth(), UserGetCodingPlanSubscriptionUsage)
	resp := accessTokenRequest(engine, http.MethodGet, "/api/apiduo/coding-plan/subscriptions/1/usage", "", "", "")
	assert.Equal(t, http.StatusUnauthorized, resp.Code)
}

func TestCodingPlanScopedUsagePermissions(t *testing.T) {
	user, legacy := setupAccessTokenAudit(t)
	// 初始化日志方言和保留字列名，独立运行时也能查询分组和截点。
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.CodingPlanToken{}, &model.AuditOutbox{}, &model.CodingPlanSeat{}, &model.CodingPlanSeatUsage{}))
	sub := createCodingTestSubscription(t, user.Id, 5)
	key, _, err := model.CreateCodingPlanToken(user.Id, sub.Id, 0, "unused", 0, nil)
	require.NoError(t, err)
	_, browser := createAccessTokenTestSession(t, user.Id, "usage-test")
	wallet, _ := createScopedAccessToken(t, user.Id, 0, "wallet:read")
	usage, _ := createScopedAccessToken(t, user.Id, 0, "usage:read")
	keys, _ := createScopedAccessToken(t, user.Id, 0, "api_key:read")
	both, _ := createScopedAccessToken(t, user.Id, 0, "usage:read", "api_key:read")
	engine := gin.New()
	const base = "/api/apiduo/coding-plan/subscriptions/"
	group := engine.Group(base+":id/usage", middleware.UserAuth())
	group.GET("", UserGetCodingPlanSubscriptionUsage)
	group.GET("/logs", UserGetCodingPlanSubscriptionUsageLogs)
	group.GET("/export", UserGetCodingPlanSubscriptionUsageExport)
	const denied = "ACCESS_TOKEN_SCOPE_DENIED"
	const session = "AUTH_SESSION_REQUIRED"
	for _, tc := range []struct {
		name, credential string
		codes            [3]string
	}{
		{"session", browser, [3]string{}},
		{"wallet", wallet, [3]string{denied, denied, session}},
		{"keys", keys, [3]string{denied, denied, session}},
		{"usage", usage, [3]string{denied, "", session}},
		{"combined", both, [3]string{"", "", session}},
		{"legacy", legacy, [3]string{denied, "", session}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i, suffix := range []string{"", "/logs", "/export"} {
				resp := accessTokenRequest(engine, http.MethodGet, base+strconv.Itoa(sub.Id)+"/usage"+suffix, tc.credential, "", "")
				env := decodeCodingPlanEnvelope(t, resp)
				if code := tc.codes[i]; code != "" {
					require.Equal(t, http.StatusForbidden, resp.Code, suffix)
					assert.Equal(t, code, env.Code)
					assert.False(t, env.Success)
					assert.Empty(t, env.Data)
					if i == 0 && tc.name == "usage" {
						assert.Contains(t, resp.Body.String(), "api_key:read")
					}
					continue
				}
				require.Equal(t, http.StatusOK, resp.Code, suffix)
				require.True(t, env.Success, env.Message)
				if i == 0 {
					assert.Contains(t, string(env.Data), key.TokenPrefix)
				}
			}
		})
	}
}

func TestCodingPlanUsageCSVNetByOrigin(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	sub := createCodingTestSubscription(t, 42, 5)
	base := "/coding-plan/subscriptions/" + strconv.Itoa(sub.Id) + "/usage"
	start := time.Now().UTC().Truncate(24*time.Hour).Unix() - 86400
	var rows []model.Log
	for i, name := range []string{"extra", "partial", "full", "next-day"} {
		row := model.Log{UserId: 42, Group: model.CodingPlanLogGroup, CodingSubscriptionId: sub.Id, RequestId: name, CodingOriginRequestId: name,
			Type: model.LogTypeConsume, CreatedAt: start, ModelName: name, Quota: 100}
		rows = append(rows, row)
		row.RequestId += "-adjust"
		row.CodingEventKind = 2
		row.CreatedAt += 60
		row.Quota = []int{20, 80, 100, 40}[i]
		if i == 0 {
			row.Other = `{"task_billing_adjustment":true}`
		} else {
			row.Type = model.LogTypeRefund
		}
		if i == 3 {
			row.CreatedAt = start + 86400
		}
		rows = append(rows, row)
	}
	require.NoError(t, model.LOG_DB.Create(&rows).Error)
	get := func(suffix string, dest any) {
		t.Helper()
		resp := codingPlanUserRequest(engine, "GET", base+suffix+"?tz_offset_minutes=0", 42, nil)
		require.Equal(t, http.StatusOK, resp.Code)
		env := decodeCodingPlanEnvelope(t, resp)
		require.True(t, env.Success, env.Message)
		require.NoError(t, common.Unmarshal(env.Data, dest))
	}
	var usage model.CodingPlanScopedUsage
	var logs model.CodingPlanUsageLogs
	var export struct{ Content string }
	get("", &usage)
	get("/logs", &logs)
	get("/export", &export)
	require.Len(t, logs.Rows, 4)
	assert.EqualValues(t, 4, usage.Summary.Requests)
	assert.EqualValues(t, 200, usage.Summary.Consumed)
	csvRows, err := csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, csvRows, 5)
	want := map[string][2]int64{"extra": {120, 120}, "partial": {100, 20}, "full": {100, 0}, "next-day": {100, 60}}
	var net int64
	for i, row := range logs.Rows {
		require.Contains(t, want, row.Model)
		assert.True(t, row.HasAdjustment)
		assert.Equal(t, want[row.Model], [2]int64{row.GrossConsumed, row.Consumed})
		assert.Equal(t, row.Model, csvRows[i+1][5])
		assert.Equal(t, row.Model, row.RequestId)
		assert.Equal(t, row.RequestId, csvRows[i+1][11])
		assert.Equal(t, []string{strconv.FormatInt(row.GrossConsumed, 10), strconv.FormatInt(row.Consumed, 10)}, csvRows[i+1][8:10])
		net += row.Consumed
	}
	assert.Equal(t, usage.Summary.Consumed, net)
}

func TestCodingPlanSafeCSV(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	sub := createCodingTestSubscription(t, 42, 2)
	require.NoError(t, model.DB.Model(&sub).Update("coding_team_seats", 2).Error)
	seat, err := model.CreateCodingPlanSeat(42, sub.Id, model.CodingPlanSeatCreate{Name: "=1", Kind: "personal"})
	require.NoError(t, err)
	values := []string{"=1", " +x", "　-2", "@f", "\ttext", "\rtext", "\ntext", "＝1", "＋2", "－3", "＠a", "中文", "a,\"\nb", ""}
	for i, name := range values {
		id := "=formula" + strconv.Itoa(i)
		r := model.Log{UserId: 42, Type: model.LogTypeConsume, Group: "coding", CodingSubscriptionId: sub.Id, CodingSeatId: seat.Id, RequestId: id, CodingOriginRequestId: id, CreatedAt: common.GetTimestamp() - 60, TokenName: " +x", ModelName: name, Quota: 1}
		require.NoError(t, model.LOG_DB.Create(&r).Error)
		r.Id = 0
		r.RequestId += "r"
		r.Type = model.LogTypeRefund
		r.Quota = 2
		require.NoError(t, model.LOG_DB.Create(&r).Error)
	}
	resp := codingPlanUserRequest(engine, "GET", "/coding-plan/subscriptions/"+strconv.Itoa(sub.Id)+"/usage/export", 42, nil)
	var data struct{ Content string }
	require.NoError(t, common.Unmarshal(decodeCodingPlanEnvelope(t, resp).Data, &data))
	require.True(t, strings.HasPrefix(data.Content, "\ufeff"))
	rows, err := csv.NewReader(strings.NewReader(data.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, len(values)+1)
	var got []string
	for _, row := range rows[1:] {
		assert.Equal(t, "'=1", row[2])
		assert.Equal(t, "' +x", row[4])
		assert.Equal(t, "-1", row[9])
		assert.True(t, strings.HasPrefix(row[11], "'=formula"))
		got = append(got, row[5])
	}
	for i := range 11 {
		values[i] = "'" + values[i]
	}
	assert.ElementsMatch(t, values, got)
}
