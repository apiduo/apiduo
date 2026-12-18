package model

import (
	"context"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newCodingPlanUsageTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Log{}))

	previousDB, previousLogDB := DB, LOG_DB
	previousGroupCol := logGroupCol
	DB, LOG_DB = db, db
	logGroupCol = "`group`"
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		logGroupCol = previousGroupCol
	})
	return db
}

func fixCodingPlanUsageNow(t *testing.T, now time.Time) {
	t.Helper()
	previous := codingPlanUsageNow
	codingPlanUsageNow = func() time.Time { return now }
	t.Cleanup(func() { codingPlanUsageNow = previous })
}

func TestGetCodingPlanUsageAggregatesCodingLogsByDayModelAndRecent(t *testing.T) {
	db := newCodingPlanUsageTestDB(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) // 北京时间 2026-12-18 20:00
	fixCodingPlanUsageNow(t, now)
	cst := time.FixedZone("CST", 8*3600)
	startTs := time.Date(2026, 12, 12, 0, 0, 0, 0, cst).Unix()

	logs := []Log{
		// 区间首日（2026-12-12）：命中一次。
		{UserId: 1, CreatedAt: startTs + 10, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "claude-sonnet-4-5", PromptTokens: 100, CompletionTokens: 50, Quota: 30, UseTimeMs: 1200, TokenName: "dev", RequestId: "u-1"},
		// 今天（2026-12-18）：两条，其中一条只有 use_time 需要回退成毫秒。
		{UserId: 1, CreatedAt: now.Unix(), Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "claude-sonnet-4-5", PromptTokens: 200, CompletionTokens: 100, Quota: 70, UseTime: 3, TokenName: "dev", RequestId: "u-2"},
		{UserId: 1, CreatedAt: now.Unix() - 1, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", PromptTokens: 10, CompletionTokens: 5, Quota: 200, UseTimeMs: 500, TokenName: "ci", RequestId: "u-3"},
		// 以下都不应计入：别的分组、错误日志、别的用户、区间前一天。
		{UserId: 1, CreatedAt: now.Unix(), Type: LogTypeConsume, Group: "default", ModelName: "gpt-5.4", PromptTokens: 999, Quota: 9999, RequestId: "u-4"},
		{UserId: 1, CreatedAt: now.Unix(), Type: LogTypeError, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 999, RequestId: "u-5"},
		{UserId: 2, CreatedAt: now.Unix(), Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 500, RequestId: "u-6"},
		{UserId: 1, CreatedAt: startTs - 1, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 1000, RequestId: "u-7"},
	}
	for i := range logs {
		require.NoError(t, db.Create(&logs[i]).Error)
	}

	usage, err := GetCodingPlanUsage(context.Background(), 1, 7, 480)
	require.NoError(t, err)

	assert.Equal(t, 7, usage.Days)
	assert.Equal(t, 480, usage.TzOffsetMinutes)
	require.Len(t, usage.Series, 7)
	assert.Equal(t, "2026-12-12", usage.Series[0].Date)
	assert.Equal(t, "2026-12-18", usage.Series[6].Date)
	for i := 1; i < 6; i++ {
		assert.Zero(t, usage.Series[i].Requests, "无调用的日期补零")
		assert.Zero(t, usage.Series[i].Consumed)
	}
	assert.Equal(t, CodingPlanUsageDay{
		Date: "2026-12-12", Requests: 1, PromptTokens: 100, CompletionTokens: 50, Consumed: 30,
	}, usage.Series[0])
	assert.Equal(t, CodingPlanUsageDay{
		Date: "2026-12-18", Requests: 2, PromptTokens: 210, CompletionTokens: 105, Consumed: 270,
	}, usage.Series[6])

	assert.Equal(t, CodingPlanUsageSummary{
		Requests: 3, PromptTokens: 310, CompletionTokens: 155, Consumed: 300,
	}, usage.Summary)

	require.Len(t, usage.Models, 2)
	assert.Equal(t, "gpt-5.4", usage.Models[0].Model, "模型按消耗额度降序")
	assert.Equal(t, CodingPlanUsageModel{
		Model: "gpt-5.4", Requests: 1, PromptTokens: 10, CompletionTokens: 5, Consumed: 200,
	}, usage.Models[0])
	assert.Equal(t, CodingPlanUsageModel{
		Model: "claude-sonnet-4-5", Requests: 2, PromptTokens: 300, CompletionTokens: 150, Consumed: 100,
	}, usage.Models[1])

	require.Len(t, usage.Recent, 3)
	assert.Equal(t, CodingPlanUsageRecent{
		CreatedAt: now.Unix(), Model: "claude-sonnet-4-5", TokenName: "dev",
		PromptTokens: 200, CompletionTokens: 100, Consumed: 70, UseTimeMs: 3000,
	}, usage.Recent[0], "use_time_ms 缺失时用 use_time*1000 兜底")
	assert.Equal(t, CodingPlanUsageRecent{
		CreatedAt: now.Unix() - 1, Model: "gpt-5.4", TokenName: "ci",
		PromptTokens: 10, CompletionTokens: 5, Consumed: 200, UseTimeMs: 500,
	}, usage.Recent[1])
	assert.Equal(t, CodingPlanUsageRecent{
		CreatedAt: startTs + 10, Model: "claude-sonnet-4-5", TokenName: "dev",
		PromptTokens: 100, CompletionTokens: 50, Consumed: 30, UseTimeMs: 1200,
	}, usage.Recent[2])
}

func TestGetCodingPlanUsageNormalizesDaysAndLimitsRows(t *testing.T) {
	db := newCodingPlanUsageTestDB(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	fixCodingPlanUsageNow(t, now)

	// 15 条最近调用（跨 9 个模型）：最近列表截断到 12，模型分布截断到 8。
	for i := range 15 {
		modelName := "model-" + string(rune('a'+i%9))
		require.NoError(t, db.Create(&Log{
			UserId: 7, CreatedAt: now.Unix() - int64(i), Type: LogTypeConsume, Group: CodingPlanLogGroup,
			ModelName: modelName, Quota: 15 - i, RequestId: "limit-" + string(rune('a'+i)),
		}).Error)
	}

	usage, err := GetCodingPlanUsage(context.Background(), 7, 0, 480)
	require.NoError(t, err)
	assert.Equal(t, 7, usage.Days, "days<=0 回落到默认 7 天")
	assert.Len(t, usage.Recent, codingPlanUsageRecentLimit)
	assert.Equal(t, now.Unix(), usage.Recent[0].CreatedAt, "最近调用按时间倒序，第一条是最新的")
	assert.Len(t, usage.Models, codingPlanUsageModelLimit)

	clamped, err := GetCodingPlanUsage(context.Background(), 7, 100, 480)
	require.NoError(t, err)
	assert.Equal(t, codingPlanUsageMaxDays, clamped.Days, "days 上限 30")
	assert.Len(t, clamped.Series, codingPlanUsageMaxDays)

	empty, err := GetCodingPlanUsage(context.Background(), 0, 3, 480)
	require.NoError(t, err)
	assert.Equal(t, 3, empty.Days)
	assert.Len(t, empty.Series, 3)
	assert.Zero(t, empty.Summary.Requests)
	assert.Empty(t, empty.Models)
	assert.Empty(t, empty.Recent)
}
