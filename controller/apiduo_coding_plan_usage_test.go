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
	require.Len(t, list.Seats, 1)
	assert.True(t, list.TeamEnabled)
	assert.Equal(t, 3, list.CodingTeamSeats)
	assert.Equal(t, 2, list.CodingSeatTokenLimit)
	assert.Equal(t, 5, list.CodingTokenLimit)
	assert.Equal(t, list.LegacySeatId, list.Seats[0].Id)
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
	env = request("PATCH", seatPath, 42, gin.H{"note": "versioned", "expected_version": 1})
	require.True(t, env.Success, env.Message)
	env = request("PATCH", seatPath, 42, gin.H{"note": "stale", "expected_version": 1})
	assert.Equal(t, "coding_team_version_conflict", env.Code)
	env = request("POST", "/coding-plan/tokens", 42, gin.H{"name": "A", "seat_id": seat.Id, "subscription_id": sub.Id})
	require.True(t, env.Success, env.Message)
	var token CodingPlanTokenView
	require.NoError(t, common.Unmarshal(env.Data, &token))
	assert.Equal(t, seat.Name, token.SeatName)
	env = request("PATCH", "/coding-plan/tokens/"+strconv.Itoa(token.Id), 42, gin.H{"seat_id": list.LegacySeatId})
	assert.False(t, env.Success)
	env = request("GET", "/coding-plan/tokens", 42, nil)
	require.True(t, env.Success)
	assert.Contains(t, string(env.Data), `"seat_name":"A,组"`)
	assert.NotContains(t, string(env.Data), "plaintext")
	now := time.Now().Add(-time.Second)
	row := model.Log{UserId: 42, Type: model.LogTypeConsume, Group: model.CodingPlanLogGroup, CreatedAt: now.Unix(), CodingSubscriptionId: sub.Id, CodingSeatId: seat.Id, CodingTokenId: token.Id, ModelName: "m", TokenName: "a\"b\nc", Quota: 123, UseTimeMs: 201}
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
	assert.True(t, strings.HasPrefix(export.Content, "\ufeff时间,席位,令牌,模型,输入Token,输出Token,净消耗额度,耗时ms\n"))
	data, err := csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, data, 2)
	assert.Equal(t, []string{now.In(time.FixedZone("", 28800)).Format(time.DateTime), seat.Name, row.TokenName, "m", "0", "0", "123", "201"}, data[1])
	rows := make([]model.Log, 4999)
	row.Id = 0
	for i := range rows {
		rows[i] = row
	}
	require.NoError(t, model.LOG_DB.CreateInBatches(&rows, 100).Error)
	env = request("GET", base+"/usage/export", 42, nil)
	require.True(t, env.Success, env.Message)
	require.NoError(t, common.Unmarshal(env.Data, &export))
	data, err = csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	require.NoError(t, err)
	require.Len(t, data, 5001)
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
