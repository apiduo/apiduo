package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/clause"
)

type CodingPlanUsageFilters struct {
	SeatId  int    `json:"seat_id"`
	TokenId int    `json:"token_id"`
	Model   string `json:"model"`
}

type CodingPlanUsageParams struct {
	Range           string                 `json:"range"`
	TzOffsetMinutes int                    `json:"tz_offset_minutes"`
	Filters         CodingPlanUsageFilters `json:"filters"`
}

type CodingPlanUsageCycle struct {
	StartTime int64 `json:"start_time"`
	EndTime   int64 `json:"end_time"`
}

type CodingPlanUsageBudget struct {
	GateSampledAt            int64   `json:"gate_sampled_at"`
	GateAvailable            bool    `json:"gate_available"`
	AmountTotal              int64   `json:"amount_total"`
	AmountUsed               int64   `json:"amount_used"`
	Remaining                int64   `json:"remaining"`
	PercentUsed              float64 `json:"percent_used"`
	Window5hUsed             int64   `json:"window_5h_used"`
	WindowWeekUsed           int64   `json:"window_week_used"`
	CodingWindow5hQuota      int64   `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota    int64   `json:"coding_window_week_quota"`
	CodingWindowShortSeconds int64   `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds  int64   `json:"coding_window_long_seconds"`
	ConcurrencyActive        int     `json:"concurrency_active"`
	CodingConcurrencyLimit   int     `json:"coding_concurrency_limit"`
	DaysTotal                int64   `json:"days_total"`
	DaysElapsed              int64   `json:"days_elapsed"`
	DaysRemaining            int64   `json:"days_remaining"`
	PeriodElapsedPercent     float64 `json:"period_elapsed_percent"`
	CycleConsumed            int64   `json:"cycle_consumed"`
	DailyAvg                 int64   `json:"daily_avg"`
	EstimatedDaysLeft        int64   `json:"estimated_days_left"`
	PaceDiff                 float64 `json:"pace_diff"`
}

type CodingPlanUsageSeat struct {
	CycleConsumed int64  `json:"cycle_consumed"`
	SeatId        int    `json:"seat_id"`
	SeatName      string `json:"seat_name"`
	SeatKind      string `json:"seat_kind"`
	BudgetMode    string `json:"budget_mode"`
	BudgetQuota   int64  `json:"budget_quota"`
	CodingPlanUsageSummary
}

type CodingPlanUsageToken struct {
	TokenId     int    `json:"token_id"`
	TokenName   string `json:"token_name"`
	TokenPrefix string `json:"token_prefix"`
	SeatId      int    `json:"seat_id"`
	SeatName    string `json:"seat_name"`
	Status      string `json:"status"`
	LastUsedAt  int64  `json:"last_used_at"`
	CodingPlanUsageSummary
}

type CodingPlanScopedRecent struct {
	CodingPlanUsageRecent
	GrossConsumed int64  `json:"gross_consumed"`
	HasAdjustment bool   `json:"has_adjustment"`
	TokenId       int    `json:"token_id"`
	SeatId        int    `json:"seat_id"`
	SeatName      string `json:"seat_name"`
}

type CodingPlanUsageLogs struct {
	Rows       []CodingPlanScopedRecent `json:"rows"`
	NextCursor string                   `json:"next_cursor"`
}

type CodingPlanUsageCoverage struct {
	LegacyFallback       bool  `json:"legacy_fallback"`
	AttributionEpoch     int64 `json:"attribution_epoch"`
	UnattributedRequests int64 `json:"unattributed_requests"`
	UnattributedConsumed int64 `json:"unattributed_consumed"`
}

type CodingPlanUsageOptions struct {
	Models []string                     `json:"models"`
	Seats  []CodingPlanUsageSeatOption  `json:"seats"`
	Tokens []CodingPlanUsageTokenOption `json:"tokens"`
}
type CodingPlanUsageSeatOption struct {
	SeatId   int    `json:"seat_id"`
	SeatName string `json:"seat_name"`
	Status   string `json:"status"`
	Kind     string `json:"kind"`
}
type CodingPlanUsageTokenOption struct {
	TokenId   int    `json:"token_id"`
	TokenName string `json:"token_name"`
	SeatId    int    `json:"seat_id"`
	SeatName  string `json:"seat_name"`
	Status    string `json:"status"`
}
type CodingPlanScopedUsage struct {
	SeriesBaselineConsumed int64                   `json:"series_baseline_consumed"`
	Options                CodingPlanUsageOptions  `json:"options"`
	Coverage               CodingPlanUsageCoverage `json:"coverage"`
	SubscriptionId         int                     `json:"subscription_id"`
	PlanTitle              string                  `json:"plan_title"`
	IsTeam                 bool                    `json:"is_team"`
	CodingPlanUsageParams
	Days int `json:"days"`
	CodingPlanUsageCycle
	Cycle   CodingPlanUsageCycle     `json:"cycle"`
	Summary CodingPlanUsageSummary   `json:"summary"`
	Budget  CodingPlanUsageBudget    `json:"budget"`
	Series  []CodingPlanUsageDay     `json:"series"`
	Models  []CodingPlanUsageModel   `json:"models"`
	Seats   []CodingPlanUsageSeat    `json:"seats"`
	Tokens  []CodingPlanUsageToken   `json:"tokens"`
	Recent  []CodingPlanScopedRecent `json:"recent"`
}

func codingUsageBudget(sub *UserSubscription, now int64) CodingPlanUsageBudget {
	short, long := sub.CodingWindowSeconds()
	gate, gateErr := GetCodingPlanGateUsage(sub.Id, short, long)
	if gateErr != nil {
		gate = CodingPlanGateUsage{}
	}
	b := CodingPlanUsageBudget{
		GateAvailable: gateErr == nil, GateSampledAt: CodingPlanGateLastSampledAt(sub.Id),
		AmountTotal: sub.AmountTotal, AmountUsed: sub.AmountUsed, Remaining: max(sub.AmountTotal-sub.AmountUsed, 0),
		Window5hUsed: gate.Window5hUsed, WindowWeekUsed: gate.WindowWeekUsed,
		CodingWindow5hQuota: sub.CodingWindow5hQuota, CodingWindowWeekQuota: sub.CodingWindowWeekQuota,
		CodingWindowShortSeconds: short, CodingWindowLongSeconds: long,
		ConcurrencyActive: gate.ConcurrencyActive, CodingConcurrencyLimit: sub.CodingConcurrencyLimit,
		CycleConsumed: sub.AmountUsed,
	}
	if sub.AmountTotal > 0 {
		b.PercentUsed = max(math.Round(float64(sub.AmountUsed)*100/float64(sub.AmountTotal)), 0)
	}
	b.DaysTotal = max(1, (sub.EndTime-sub.StartTime+secondsPerDay-1)/secondsPerDay)
	b.DaysElapsed = min(b.DaysTotal, max(0, (now-sub.StartTime+secondsPerDay-1)/secondsPerDay))
	b.DaysRemaining = b.DaysTotal - b.DaysElapsed
	b.PeriodElapsedPercent = math.Round(float64(b.DaysElapsed) * 100 / float64(b.DaysTotal))
	b.PaceDiff = b.PercentUsed - b.PeriodElapsedPercent
	if b.DaysElapsed > 0 {
		b.DailyAvg = sub.AmountUsed / b.DaysElapsed
		if sub.AmountUsed%b.DaysElapsed*2 >= b.DaysElapsed {
			b.DailyAvg++
		}
	}
	if b.DailyAvg > 0 {
		b.EstimatedDaysLeft = b.Remaining / b.DailyAvg
	}
	return b
}

func (p *CodingPlanUsageParams) interval(sub *UserSubscription, now time.Time) CodingPlanUsageCycle {
	if p.TzOffsetMinutes < -720 || p.TzOffsetMinutes > 840 {
		_, offset := now.Zone()
		p.TzOffsetMinutes = offset / 60
	}
	offset := int64(p.TzOffsetMinutes) * 60
	end := ((now.Unix()+offset)/secondsPerDay+1)*secondsPerDay - offset
	days := int64(7)
	switch p.Range {
	case "cycle":
		return CodingPlanUsageCycle{sub.StartTime, min(sub.EndTime, end)}
	case "30d":
		days = 30
	case "14d":
		days = 14
	default:
		p.Range = "7d"
	}
	return CodingPlanUsageCycle{end - days*secondsPerDay, end}
}

const codingPlanLogAttributionEpochKey = "coding_plan_setting.log_attribution_epoch"

func EnsureCodingPlanLogAttributionEpoch() error {
	return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{
		Key: codingPlanLogAttributionEpochKey, Value: strconv.FormatInt(common.GetTimestamp(), 10),
	}).Error
}

func CodingPlanLogAttributionEpoch() int64 {
	value, found, err := GetOptionRaw(codingPlanLogAttributionEpochKey)
	if err != nil || !found {
		return 0
	}
	epoch, err := strconv.ParseInt(value, 10, 64)
	if err != nil || epoch <= 0 {
		return 0
	}
	return epoch
}

// 统计截点前的全部订阅，过期或取消不能让另一份订阅接管旧用量。
func codingPlanLegacyFallbackEligible(sub *UserSubscription, epoch int64) (bool, error) {
	var ids []int
	err := DB.Model(&UserSubscription{}).Where("user_id = ? AND coding_enabled = ? AND start_time > 0 AND start_time < ?", sub.UserId, true, epoch).
		Limit(2).Pluck("id", &ids).Error
	return len(ids) == 1 && ids[0] == sub.Id, err
}

type codingUsageQuery struct {
	unattributed   *logWhere
	epoch          int64
	legacyFallback bool
	requests       string
	where          logWhere
	aggregates     string
	consumed       string
	dayExpr        string
}

func newCodingUsageQuery(sub *UserSubscription, interval CodingPlanUsageCycle, f CodingPlanUsageFilters) (codingUsageQuery, error) {
	var q codingUsageQuery
	if LOG_DB == nil {
		return q, errors.New("log database is not initialized")
	}
	q.where.eq("user_id", sub.UserId)
	q.where.eq(logGroupCol, CodingPlanLogGroup)
	q.where.raw("type IN (?, ?) AND created_at >= ? AND created_at < ?", LogTypeConsume, LogTypeRefund, interval.StartTime, interval.EndTime)
	if f.SeatId > 0 {
		q.where.eq("coding_seat_id", f.SeatId)
	}
	if f.TokenId > 0 {
		q.where.eq("coding_token_id", f.TokenId)
	}
	if f.Model != "" {
		q.where.eq("model_name", f.Model)
	}
	q.dayExpr = "FLOOR((created_at + ?) / 86400)"
	q.epoch = CodingPlanLogAttributionEpoch()
	if sub.StartTime > 0 && sub.StartTime < q.epoch {
		eligible, err := codingPlanLegacyFallbackEligible(sub, q.epoch)
		if err != nil {
			return q, err
		}
		q.legacyFallback = eligible
	}
	q.unattributed = q.where.with("coding_subscription_id = 0")
	if q.legacyFallback {
		end := q.epoch
		if sub.EndTime > 0 {
			end = min(end, sub.EndTime)
		}
		q.where.raw("(coding_subscription_id = ? OR (coding_subscription_id = 0 AND created_at >= ? AND created_at < ?))", sub.Id, sub.StartTime, end)
		q.unattributed.raw("(created_at < ? OR created_at >= ?)", sub.StartTime, end)
	} else {
		q.where.eq("coding_subscription_id", sub.Id)
	}
	requests, consumed := codingPlanUsageRequestsExpr, codingPlanUsageConsumedExpr
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		q.dayExpr = "intDiv(created_at + ?, 86400)"
		requests = fmt.Sprintf("countIf(type = %d AND NOT like(other, '%s'))", LogTypeConsume, codingPlanUsageAdjustmentPattern)
		consumed = fmt.Sprintf("sumIf(quota, type = %d) - sumIf(quota, type = %d)", LogTypeConsume, LogTypeRefund)
	}
	q.requests = requests + " AS requests"
	q.consumed = consumed + " AS consumed"
	q.aggregates = q.requests + ", COALESCE(sum(prompt_tokens),0) AS prompt_tokens, " +
		"COALESCE(sum(completion_tokens),0) AS completion_tokens, " + q.consumed
	return q, nil
}

type codingUsageGroup struct {
	CodingPlanUsageSummary
	SeatId    int
	TokenId   int
	TokenName string
}

func (q *codingUsageQuery) grouped(ctx context.Context, columns, group string, dest any, args ...any) error {
	sql := "SELECT " + columns + ", " + q.aggregates + " FROM " + logQueryTable() + q.where.clause() + " GROUP BY " + group
	return LOG_DB.WithContext(ctx).Raw(sql, append(args, q.where.args...)...).Scan(dest).Error
}

func ListCodingPlanSeatCycleUsage(ctx context.Context, sub *UserSubscription) (map[int]int64, error) {
	if sub == nil || sub.Id <= 0 || !sub.CodingEnabled {
		return nil, ErrCodingPlanSubscriptionMissing
	}
	q, err := newCodingUsageQuery(sub, CodingPlanUsageCycle{sub.StartTime, min(codingPlanUsageNow().Unix(), sub.EndTime)}, CodingPlanUsageFilters{})
	if err != nil {
		return nil, err
	}
	// 列表仅需净额，避免读取大字段 other 计算请求数。
	var rows []struct {
		SeatId   int
		Consumed int64
	}
	sql := "SELECT coding_seat_id AS seat_id, " + q.consumed + " FROM " + logQueryTable() + q.where.clause() + " GROUP BY coding_seat_id"
	if err := LOG_DB.WithContext(ctx).Raw(sql, q.where.args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	usage := make(map[int]int64, len(rows))
	for _, row := range rows {
		usage[row.SeatId] = row.Consumed
	}
	return usage, nil
}

func codingUsageSeats(ctx context.Context, sub *UserSubscription) (map[int]CodingPlanSeat, error) {
	byID := make(map[int]CodingPlanSeat)
	if sub.CodingTeamSeats == 0 {
		return byID, nil
	}
	var seats []CodingPlanSeat
	if err := DB.WithContext(ctx).Where("user_subscription_id = ?", sub.Id).Find(&seats).Error; err != nil {
		return nil, err
	}
	for _, seat := range seats {
		byID[seat.Id] = seat
	}
	return byID, nil
}

func (q *codingUsageQuery) details(ctx context.Context, seats map[int]CodingPlanSeat, limit int, cursor string) (CodingPlanUsageLogs, error) {
	page := CodingPlanUsageLogs{Rows: make([]CodingPlanScopedRecent, 0)}
	// 先按筛选范围聚合，再对整组翻页。跨期退款单独成组，净额可为负。
	sql := `SELECT * FROM (
		SELECT CASE WHEN coding_origin_request_id <> '' THEN coding_origin_request_id ELSE request_id END AS origin_key,
			MIN(created_at) AS first_at, MAX(created_at) AS last_at,
			MAX(model_name) AS model, MAX(token_name) AS key_name,
			MAX(coding_seat_id) AS seat_id, MAX(coding_token_id) AS token_id,
			SUM(CASE WHEN type = 2 THEN COALESCE(prompt_tokens, 0) ELSE 0 END) AS input_tokens,
			SUM(CASE WHEN type = 2 THEN COALESCE(completion_tokens, 0) ELSE 0 END) AS output_tokens,
			SUM(CASE WHEN type = 2 THEN quota ELSE 0 END) AS gross_consumed,
			` + q.consumed + `,
			MAX(CASE WHEN type = 2 THEN COALESCE(use_time_ms, 0) ELSE 0 END) AS elapsed_ms,
			MAX(CASE WHEN type = 2 THEN COALESCE(use_time, 0) ELSE 0 END) AS elapsed_seconds,
			MAX(CASE WHEN type = 6 OR (type = 2 AND COALESCE(other, '') LIKE ?) THEN 1 ELSE 0 END) AS adjusted
		FROM ` + logQueryTable() + q.where.clause() + " GROUP BY origin_key) AS origins"
	args := append([]any{codingPlanUsageAdjustmentPattern}, q.where.args...)
	if stamp, key, ok := strings.Cut(cursor, ":"); ok {
		ts, err := strconv.ParseInt(stamp, 10, 64)
		if err == nil && ts > 0 && !strings.HasPrefix(stamp, "+") && key != "" &&
			!strings.HasPrefix(key, "+") && !strings.Contains(key, ":") && utf8.ValidString(key) && utf8.RuneCountInString(key) <= 128 {
			sql += " WHERE last_at < ? OR (last_at = ? AND origin_key < ?)"
			args = append(args, ts, ts, key)
		}
	}
	sql += " ORDER BY last_at DESC, origin_key DESC LIMIT ?"
	var rows []struct {
		OriginKey, Model, KeyName                                                     string
		FirstAt, LastAt                                                               int64
		TokenId, SeatId, Adjusted                                                     int
		InputTokens, OutputTokens, Consumed, GrossConsumed, ElapsedMs, ElapsedSeconds int64
	}
	if err := LOG_DB.WithContext(ctx).Raw(sql, append(args, limit+1)...).Scan(&rows).Error; err != nil {
		return page, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = fmt.Sprintf("%d:%s", last.LastAt, last.OriginKey)
	}
	for _, r := range rows {
		if r.ElapsedMs <= 0 && r.ElapsedSeconds > 0 {
			r.ElapsedMs = r.ElapsedSeconds * 1000
		}
		page.Rows = append(page.Rows, CodingPlanScopedRecent{
			CodingPlanUsageRecent: CodingPlanUsageRecent{
				CreatedAt: r.FirstAt, Model: r.Model, TokenName: r.KeyName,
				PromptTokens: r.InputTokens, CompletionTokens: r.OutputTokens,
				Consumed: r.Consumed, UseTimeMs: r.ElapsedMs,
			},
			GrossConsumed: r.GrossConsumed, HasAdjustment: r.Adjusted != 0,
			TokenId: r.TokenId, SeatId: r.SeatId, SeatName: seats[r.SeatId].Name,
		})
	}
	return page, nil
}

func ListCodingPlanScopedUsageLogs(ctx context.Context, sub *UserSubscription, params CodingPlanUsageParams, limit int, cursor string) (CodingPlanUsageLogs, error) {
	if sub == nil || sub.Id <= 0 || !sub.CodingEnabled {
		return CodingPlanUsageLogs{}, ErrCodingPlanSubscriptionMissing
	}
	if limit < 1 || limit > 5000 {
		limit = 20
	}
	q, err := newCodingUsageQuery(sub, params.interval(sub, codingPlanUsageNow()), params.Filters)
	if err != nil {
		return CodingPlanUsageLogs{}, err
	}
	seats, err := codingUsageSeats(ctx, sub)
	if err != nil {
		return CodingPlanUsageLogs{}, err
	}
	return q.details(ctx, seats, limit, cursor)
}

func GetCodingPlanScopedUsage(ctx context.Context, sub *UserSubscription, params CodingPlanUsageParams) (CodingPlanScopedUsage, error) {
	if sub == nil || sub.Id <= 0 || !sub.CodingEnabled {
		return CodingPlanScopedUsage{}, ErrCodingPlanSubscriptionMissing
	}
	now := codingPlanUsageNow()
	period := params.interval(sub, now)
	usage := CodingPlanScopedUsage{
		SubscriptionId: sub.Id, PlanTitle: codingPlanTitle(sub.PlanId), IsTeam: sub.CodingTeamSeats > 0,
		CodingPlanUsageParams: params, CodingPlanUsageCycle: period, Cycle: CodingPlanUsageCycle{sub.StartTime, sub.EndTime},
		Budget: codingUsageBudget(sub, now.Unix()), Models: []CodingPlanUsageModel{}, Seats: []CodingPlanUsageSeat{}, Tokens: []CodingPlanUsageToken{},
	}
	q, err := newCodingUsageQuery(sub, period, params.Filters)
	if err != nil {
		return usage, err
	}
	var missing CodingPlanUsageSummary
	sql := "SELECT " + q.requests + ", " + q.consumed + " FROM " + logQueryTable() + q.unattributed.clause()
	if err := LOG_DB.WithContext(ctx).Raw(sql, q.unattributed.args...).Scan(&missing).Error; err != nil {
		return usage, err
	}
	usage.Coverage = CodingPlanUsageCoverage{
		LegacyFallback: q.legacyFallback, AttributionEpoch: q.epoch,
		UnattributedRequests: missing.Requests, UnattributedConsumed: missing.Consumed,
	}
	offset := int64(params.TzOffsetMinutes) * 60
	endDay := (period.EndTime - 1 + offset) / secondsPerDay
	// 长周期合计保留全量，图表仅展示最近 31 个自然日。
	startDay := max((period.StartTime+offset)/secondsPerDay, endDay-30)
	if period.EndTime > period.StartTime {
		usage.Days = int(endDay - startDay + 1)
	}
	usage.Series = zeroCodingPlanUsageSeries(startDay, usage.Days)
	var daily []codingPlanUsageAggRow
	if err := q.grouped(ctx, q.dayExpr+" AS day_index", "day_index", &daily, offset); err != nil {
		return usage, err
	}
	for _, row := range daily {
		usage.Summary.Requests += row.Requests
		usage.Summary.PromptTokens += row.PromptTokens
		usage.Summary.CompletionTokens += row.CompletionTokens
		usage.Summary.Consumed += row.Consumed
		if row.DayIndex < startDay {
			usage.SeriesBaselineConsumed += row.Consumed
		}
		if i := row.DayIndex - startDay; i >= 0 && i < int64(len(usage.Series)) {
			usage.Series[i] = CodingPlanUsageDay{Date: dayIndexToDate(row.DayIndex), Requests: row.Requests, PromptTokens: row.PromptTokens, CompletionTokens: row.CompletionTokens, Consumed: row.Consumed}
		}
	}
	models := fmt.Sprintf("model_name ORDER BY consumed DESC, requests DESC, model_name LIMIT %d", codingPlanUsageModelLimit)
	if err := q.grouped(ctx, "model_name AS model", models, &usage.Models); err != nil {
		return usage, err
	}
	seats, err := codingUsageSeats(ctx, sub)
	if err != nil {
		return usage, err
	}
	if usage.IsTeam {
		cycleUsage, err := ListCodingPlanSeatCycleUsage(ctx, sub)
		if err != nil {
			return usage, err
		}
		var rows []codingUsageGroup
		if err := q.grouped(ctx, "coding_seat_id AS seat_id", "coding_seat_id", &rows); err != nil {
			return usage, err
		}
		totals := make(map[int]CodingPlanUsageSummary, len(rows))
		for _, row := range rows {
			totals[row.SeatId] = row.CodingPlanUsageSummary
		}
		for id, seat := range seats {
			total, used := totals[id]
			if !used && (seat.Kind == CodingSeatKindLegacy || (seat.Status != CodingSeatActive && seat.Status != CodingSeatSuspended)) {
				continue
			}
			usage.Seats = append(usage.Seats, CodingPlanUsageSeat{
				SeatId: id, SeatName: seat.Name, SeatKind: seat.Kind, CycleConsumed: cycleUsage[id],
				BudgetMode: seat.BudgetMode, BudgetQuota: seat.BudgetQuota, CodingPlanUsageSummary: total,
			})
		}
		slices.SortFunc(usage.Seats, func(a, b CodingPlanUsageSeat) int {
			return cmp.Or(cmp.Compare(b.Consumed, a.Consumed), cmp.Compare(a.SeatId, b.SeatId))
		})
	}
	usage.Tokens, err = q.tokens(ctx, sub, seats, params.Filters.TokenId, now.Unix())
	if err != nil {
		return usage, err
	}
	unfiltered := q
	allTokens := usage.Tokens
	if params.Filters != (CodingPlanUsageFilters{}) {
		unfiltered, err = newCodingUsageQuery(sub, period, CodingPlanUsageFilters{})
		if err != nil {
			return usage, err
		}
		allTokens, err = unfiltered.tokens(ctx, sub, seats, 0, now.Unix())
		if err != nil {
			return usage, err
		}
	}
	opts := CodingPlanUsageOptions{Models: []string{}, Seats: make([]CodingPlanUsageSeatOption, 0, len(seats)), Tokens: make([]CodingPlanUsageTokenOption, 0, len(allTokens))}
	sql = "SELECT DISTINCT model_name FROM " + logQueryTable() + unfiltered.where.clause() + " AND model_name <> '' ORDER BY model_name LIMIT 200"
	if err := LOG_DB.WithContext(ctx).Raw(sql, unfiltered.where.args...).Scan(&opts.Models).Error; err != nil {
		return usage, err
	}
	for _, s := range seats {
		opts.Seats = append(opts.Seats, CodingPlanUsageSeatOption{s.Id, s.Name, s.Status, s.Kind})
	}
	for _, token := range allTokens {
		opts.Tokens = append(opts.Tokens, CodingPlanUsageTokenOption{token.TokenId, token.TokenName, token.SeatId, token.SeatName, token.Status})
	}
	slices.SortFunc(opts.Seats, func(a, b CodingPlanUsageSeatOption) int { return cmp.Compare(a.SeatId, b.SeatId) })
	slices.SortFunc(opts.Tokens, func(a, b CodingPlanUsageTokenOption) int { return cmp.Compare(a.TokenId, b.TokenId) })
	usage.Options = opts
	recent, err := q.details(ctx, seats, codingPlanUsageRecentLimit, "")
	usage.Recent = recent.Rows
	return usage, err
}

func (q *codingUsageQuery) tokens(ctx context.Context, sub *UserSubscription, seats map[int]CodingPlanSeat, tokenID int, now int64) ([]CodingPlanUsageToken, error) {
	var rows []codingUsageGroup
	if err := q.grouped(ctx, "coding_token_id AS token_id, MAX(coding_seat_id) AS seat_id, MAX(token_name) AS token_name", "coding_token_id", &rows); err != nil {
		return nil, err
	}
	var tokens []CodingPlanToken
	query := DB.WithContext(ctx).Where("user_subscription_id = ? AND user_id = ?", sub.Id, sub.UserId)
	if tokenID > 0 {
		query = query.Where("id = ?", tokenID)
	}
	if err := query.Select("id", "name", "token_prefix", "status", "expires_at", "last_used_at", "seat_id").Find(&tokens).Error; err != nil {
		return nil, err
	}
	byID := make(map[int]CodingPlanUsageToken, len(rows))
	for _, r := range rows {
		if r.TokenId <= 0 {
			continue
		}
		byID[r.TokenId] = CodingPlanUsageToken{TokenId: r.TokenId, TokenName: r.TokenName, SeatId: r.SeatId, SeatName: seats[r.SeatId].Name, Status: CodingPlanTokenStatusRevoked, CodingPlanUsageSummary: r.CodingPlanUsageSummary}
	}
	for _, t := range tokens {
		item := byID[t.Id]
		item.TokenId, item.TokenPrefix = t.Id, t.TokenPrefix
		if t.Name != "" {
			item.TokenName = t.Name
		}
		item.SeatId, item.SeatName = t.SeatId, seats[t.SeatId].Name
		item.Status, item.LastUsedAt = EffectiveCodingPlanTokenStatus(&t, now), t.LastUsedAt
		byID[t.Id] = item
	}
	out := make([]CodingPlanUsageToken, 0, len(byID))
	for _, t := range byID {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b CodingPlanUsageToken) int {
		if a.Consumed != b.Consumed {
			return cmp.Compare(b.Consumed, a.Consumed)
		}
		if a.Status != b.Status {
			if a.Status == CodingPlanTokenStatusActive {
				return -1
			}
			if b.Status == CodingPlanTokenStatusActive {
				return 1
			}
		}
		return cmp.Compare(a.TokenId, b.TokenId)
	})
	return out, nil
}
