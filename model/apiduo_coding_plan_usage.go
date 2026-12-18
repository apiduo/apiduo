package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CodingPlanLogGroup 是 Coding Plan 专用令牌请求在 logs.group 里的固定分组名
// （middleware 的 Coding Plan 鉴权把它写入 token/using group）。用量看板只统计
// 这个分组的消费日志，不把普通按量请求算进 Token Plan 用量。
const CodingPlanLogGroup = "coding"

const (
	codingPlanUsageDefaultDays = 7
	codingPlanUsageMaxDays     = 30
	codingPlanUsageModelLimit  = 8
	codingPlanUsageRecentLimit = 12
)

// codingPlanUsageNow 可在测试里替换以固定「今天」，保证按日分桶断言稳定。
var codingPlanUsageNow = time.Now

// CodingPlanUsageSummary 是所选时间范围内的 Token Plan 合计。
type CodingPlanUsageSummary struct {
	Requests         int64 `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	Consumed         int64 `json:"consumed"`
}

// CodingPlanUsageDay 是趋势图上的一天（按调用方时区切日，无调用的日期补零）。
type CodingPlanUsageDay struct {
	Date             string `json:"date"`
	Requests         int64  `json:"requests"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Consumed         int64  `json:"consumed"`
}

// CodingPlanUsageModel 是按模型聚合的用量行。
type CodingPlanUsageModel struct {
	Model            string `json:"model"`
	Requests         int64  `json:"requests"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Consumed         int64  `json:"consumed"`
}

// CodingPlanUsageRecent 是最近一条调用记录（看板「最近调用」列表）。
type CodingPlanUsageRecent struct {
	CreatedAt        int64  `json:"created_at"`
	Model            string `json:"model"`
	TokenName        string `json:"token_name"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Consumed         int64  `json:"consumed"`
	UseTimeMs        int64  `json:"use_time_ms"`
}

// CodingPlanUsage 是 Token Plan 看板用量统计的返回体。
type CodingPlanUsage struct {
	Days            int                     `json:"days"`
	TzOffsetMinutes int                     `json:"tz_offset_minutes"`
	StartTime       int64                   `json:"start_time"`
	EndTime         int64                   `json:"end_time"`
	Summary         CodingPlanUsageSummary  `json:"summary"`
	Series          []CodingPlanUsageDay    `json:"series"`
	Models          []CodingPlanUsageModel  `json:"models"`
	Recent          []CodingPlanUsageRecent `json:"recent"`
}

type codingPlanUsageAggRow struct {
	DayIndex         int64 `gorm:"column:day_index"`
	Model            string
	Requests         int64
	PromptTokens     int64 `gorm:"column:prompt_tokens"`
	CompletionTokens int64 `gorm:"column:completion_tokens"`
	Consumed         int64
}

type codingPlanUsageRecentRow struct {
	CreatedAt        int64
	ModelName        string
	TokenName        string
	PromptTokens     int64
	CompletionTokens int64
	Quota            int64
	UseTimeMs        int64
	UseTime          int64
}

// GetCodingPlanUsage 汇总 userID 最近 days 天（按 tzOffsetMinutes 时区切日）的
// Token Plan 调用：每日序列（缺失日期补零）、按模型聚合、最近请求与合计。
//
// 数据来自 logs 表里 group='coding' 且 type=2（消费）的记录；ClickHouse 与
// SQLite/MySQL/PostgreSQL 两种日志库都走聚合下推，不把原始日志搬进内存。
// 调用失败返回错误（由上层转成接口错误，前端用量面板 fail-soft 展示重试）。
func GetCodingPlanUsage(ctx context.Context, userID int, days int, tzOffsetMinutes int) (CodingPlanUsage, error) {
	now := codingPlanUsageNow()
	if days <= 0 {
		days = codingPlanUsageDefaultDays
	}
	if days > codingPlanUsageMaxDays {
		days = codingPlanUsageMaxDays
	}
	if tzOffsetMinutes < -720 || tzOffsetMinutes > 840 {
		_, localOffset := now.Zone()
		tzOffsetMinutes = localOffset / 60
	}
	offsetSeconds := int64(tzOffsetMinutes) * 60
	endDay := (now.Unix() + offsetSeconds) / secondsPerDay
	startDay := endDay - int64(days) + 1
	startTime := startDay*secondsPerDay - offsetSeconds
	endTime := (endDay+1)*secondsPerDay - offsetSeconds

	usage := CodingPlanUsage{
		Days:            days,
		TzOffsetMinutes: tzOffsetMinutes,
		StartTime:       startTime,
		EndTime:         endTime,
		Series:          make([]CodingPlanUsageDay, 0, days),
		Models:          make([]CodingPlanUsageModel, 0),
		Recent:          make([]CodingPlanUsageRecent, 0),
	}
	if err := ctx.Err(); err != nil {
		return usage, err
	}
	if userID <= 0 {
		usage.Series = zeroCodingPlanUsageSeries(startDay, days)
		return usage, nil
	}

	dayRows, modelRows, recentRows, err := queryCodingPlanUsageRows(ctx, userID, startTime, endTime, offsetSeconds)
	if err != nil {
		return usage, err
	}

	byDay := make(map[int64]CodingPlanUsageDay, len(dayRows))
	for _, row := range dayRows {
		byDay[row.DayIndex] = CodingPlanUsageDay{
			Date:             dayIndexToDate(row.DayIndex),
			Requests:         row.Requests,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			Consumed:         row.Consumed,
		}
		usage.Summary.Requests += row.Requests
		usage.Summary.PromptTokens += row.PromptTokens
		usage.Summary.CompletionTokens += row.CompletionTokens
		usage.Summary.Consumed += row.Consumed
	}
	for day := startDay; day <= endDay; day++ {
		if point, ok := byDay[day]; ok {
			usage.Series = append(usage.Series, point)
			continue
		}
		usage.Series = append(usage.Series, CodingPlanUsageDay{Date: dayIndexToDate(day)})
	}

	for _, row := range modelRows {
		name := strings.TrimSpace(row.Model)
		if name == "" {
			name = "(unknown)"
		}
		usage.Models = append(usage.Models, CodingPlanUsageModel{
			Model:            name,
			Requests:         row.Requests,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			Consumed:         row.Consumed,
		})
	}

	for _, row := range recentRows {
		latency := row.UseTimeMs
		if latency <= 0 && row.UseTime > 0 {
			latency = row.UseTime * 1000
		}
		name := strings.TrimSpace(row.ModelName)
		if name == "" {
			name = "(unknown)"
		}
		usage.Recent = append(usage.Recent, CodingPlanUsageRecent{
			CreatedAt:        row.CreatedAt,
			Model:            name,
			TokenName:        row.TokenName,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			Consumed:         row.Quota,
			UseTimeMs:        latency,
		})
	}
	return usage, nil
}

func zeroCodingPlanUsageSeries(startDay int64, days int) []CodingPlanUsageDay {
	series := make([]CodingPlanUsageDay, 0, days)
	for i := range days {
		series = append(series, CodingPlanUsageDay{Date: dayIndexToDate(startDay + int64(i))})
	}
	return series
}

// 异步任务终态差额/退款日志（RecalculateTaskQuota 写入的补差行）带
// other.task_billing_adjustment 标记。它们不是一次新的调用请求：
//   - 请求次数只统计原始消费行（Consume 类型且不带标记）；
//   - 已消耗额度按消费行减退款行（type=LogTypeRefund）计算净额，
//     失败任务全额退款后净消费为 0，正/负差额也并入原请求；
//   - 最近调用同样只列原始消费行，避免补差行被当成新请求。
const (
	codingPlanUsageAdjustmentPattern = `%"task_billing_adjustment":true%`
)

var (
	codingPlanUsageRequestsExpr = fmt.Sprintf(
		"SUM(CASE WHEN type = %d AND COALESCE(other, '') NOT LIKE '%s' THEN 1 ELSE 0 END)",
		LogTypeConsume, codingPlanUsageAdjustmentPattern)
	codingPlanUsageConsumedExpr = fmt.Sprintf(
		"COALESCE(SUM(CASE WHEN type = %d THEN quota ELSE -quota END), 0)",
		LogTypeConsume)
)

func queryCodingPlanUsageRows(ctx context.Context, userID int, startTime, endTime, offsetSeconds int64) ([]codingPlanUsageAggRow, []codingPlanUsageAggRow, []codingPlanUsageRecentRow, error) {
	if LOG_DB == nil {
		return nil, nil, nil, fmt.Errorf("log database is not initialized")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return queryCodingPlanUsageRowsClickHouse(ctx, userID, startTime, endTime, offsetSeconds)
	}

	dayExpr := fmt.Sprintf("FLOOR((created_at + ?) / %d) as day_index", secondsPerDay)
	base := func() *gorm.DB {
		return LOG_DB.WithContext(ctx).Table(logQueryTable()).
			Where("user_id = ? AND type IN ? AND "+logGroupCol+" = ? AND created_at >= ? AND created_at < ?",
				userID, []int{LogTypeConsume, LogTypeRefund}, CodingPlanLogGroup, startTime, endTime)
	}

	var dayRows []codingPlanUsageAggRow
	dayQuery := base().
		Select(dayExpr+", "+codingPlanUsageRequestsExpr+" as requests, COALESCE(sum(prompt_tokens), 0) as prompt_tokens, COALESCE(sum(completion_tokens), 0) as completion_tokens, "+codingPlanUsageConsumedExpr+" as consumed", offsetSeconds).
		Group("day_index").
		Order("day_index")
	if err := dayQuery.Scan(&dayRows).Error; err != nil {
		return nil, nil, nil, err
	}

	var modelRows []codingPlanUsageAggRow
	modelQuery := base().
		Select("model_name as model, " + codingPlanUsageRequestsExpr + " as requests, COALESCE(sum(prompt_tokens), 0) as prompt_tokens, COALESCE(sum(completion_tokens), 0) as completion_tokens, " + codingPlanUsageConsumedExpr + " as consumed").
		Group("model_name").
		Order("consumed desc, requests desc").
		Limit(codingPlanUsageModelLimit)
	if err := modelQuery.Scan(&modelRows).Error; err != nil {
		return nil, nil, nil, err
	}

	var recentRows []codingPlanUsageRecentRow
	recentQuery := base().
		Where("type = ? AND COALESCE(other, '') NOT LIKE ?", LogTypeConsume, codingPlanUsageAdjustmentPattern).
		Select("created_at, model_name, token_name, COALESCE(prompt_tokens, 0) as prompt_tokens, COALESCE(completion_tokens, 0) as completion_tokens, COALESCE(quota, 0) as quota, COALESCE(use_time_ms, 0) as use_time_ms, COALESCE(use_time, 0) as use_time").
		Order("created_at desc, id desc").
		Limit(codingPlanUsageRecentLimit)
	if err := recentQuery.Scan(&recentRows).Error; err != nil {
		return nil, nil, nil, err
	}
	return dayRows, modelRows, recentRows, nil
}

// queryCodingPlanUsageRowsClickHouse 把三个聚合全部下推到 ClickHouse。
// 与 apiduo_ops.go 的 scanOpsSeriesCH 同口径：只回聚合行（桶数 / 模型数 / 最近 N 条）。
func queryCodingPlanUsageRowsClickHouse(ctx context.Context, userID int, startTime, endTime, offsetSeconds int64) ([]codingPlanUsageAggRow, []codingPlanUsageAggRow, []codingPlanUsageRecentRow, error) {
	conn := LOG_DB.WithContext(ctx)
	table := logQueryTable()
	where := "WHERE user_id = ? AND type IN (?, ?) AND " + logGroupCol + " = ? AND created_at >= ? AND created_at < ?"
	filterArgs := []any{userID, LogTypeConsume, LogTypeRefund, CodingPlanLogGroup, startTime, endTime}
	requestsExpr := fmt.Sprintf("countIf(type = %d AND NOT like(other, '%s'))", LogTypeConsume, codingPlanUsageAdjustmentPattern)
	consumedExpr := fmt.Sprintf("sumIf(quota, type = %d) - sumIf(quota, type = %d)", LogTypeConsume, LogTypeRefund)

	var dayRows []codingPlanUsageAggRow
	daySQL := fmt.Sprintf(`
		SELECT intDiv(created_at + ?, %d) AS day_index,
		       %s AS requests,
		       sum(prompt_tokens) AS prompt_tokens,
		       sum(completion_tokens) AS completion_tokens,
		       %s AS consumed
		FROM %s
		%s
		GROUP BY day_index
		ORDER BY day_index
	`, secondsPerDay, requestsExpr, consumedExpr, table, where)
	if err := conn.Raw(daySQL, append([]any{offsetSeconds}, filterArgs...)...).Scan(&dayRows).Error; err != nil {
		return nil, nil, nil, err
	}

	var modelRows []codingPlanUsageAggRow
	modelSQL := fmt.Sprintf(`
		SELECT model_name AS model,
		       %s AS requests,
		       sum(prompt_tokens) AS prompt_tokens,
		       sum(completion_tokens) AS completion_tokens,
		       %s AS consumed
		FROM %s
		%s
		GROUP BY model_name
		ORDER BY consumed DESC, requests DESC
		LIMIT %d
	`, requestsExpr, consumedExpr, table, where, codingPlanUsageModelLimit)
	if err := conn.Raw(modelSQL, filterArgs...).Scan(&modelRows).Error; err != nil {
		return nil, nil, nil, err
	}

	var recentRows []codingPlanUsageRecentRow
	recentSQL := fmt.Sprintf(`
		SELECT created_at, model_name, token_name,
		       prompt_tokens, completion_tokens, quota, use_time_ms, use_time
		FROM %s
		%s AND type = %d AND NOT like(other, '%s')
		ORDER BY created_at DESC, request_id DESC
		LIMIT %d
	`, table, where, LogTypeConsume, codingPlanUsageAdjustmentPattern, codingPlanUsageRecentLimit)
	if err := conn.Raw(recentSQL, filterArgs...).Scan(&recentRows).Error; err != nil {
		return nil, nil, nil, err
	}
	return dayRows, modelRows, recentRows, nil
}
