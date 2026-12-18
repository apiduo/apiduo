package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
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
