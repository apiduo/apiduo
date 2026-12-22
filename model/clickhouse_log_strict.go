package model

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
)

// WithSettings 会替换先前的设置，调用方的资源预算必须与完整性策略一次下发。
func strictLogContext(ctx context.Context, settings clickhouse.Settings) context.Context {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return ctx
	}
	if settings == nil {
		settings = clickhouse.Settings{}
	}
	settings["use_query_cache"] = 0
	settings["limit"] = 0
	settings["offset"] = 0
	for _, mode := range []string{"read_overflow_mode", "read_overflow_mode_leaf", "distinct_overflow_mode", "join_overflow_mode", "set_overflow_mode", "result_overflow_mode", "timeout_overflow_mode", "timeout_overflow_mode_leaf", "group_by_overflow_mode", "sort_overflow_mode"} {
		settings[mode] = "throw"
	}
	return clickhouse.Context(ctx, clickhouse.WithSettings(settings))
}

// 预算和完整性设置一次下发，避免覆盖审计 JSON 的解码参数。
func shortLogRead(contexts []context.Context, settings clickhouse.Settings) (context.Context, context.CancelFunc) {
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	return budgetLogRead(ctx, 10, 512_000_000, settings)
}

func HeavyLogRead(ctx context.Context) (context.Context, context.CancelFunc) {
	return budgetLogRead(ctx, 20, billingAggregateMemoryUsage, clickhouse.Settings{"max_bytes_before_external_group_by": billingAggregateSpillBytes})
}

// 流式预算包含 Rows.Next 之间的明细入库、压缩或 HTTP 写出。
func streamLogRead(ctx context.Context) (context.Context, context.CancelFunc) {
	return budgetLogRead(ctx, 180, billingAggregateMemoryUsage, clickhouse.Settings{"max_bytes_before_external_group_by": billingAggregateSpillBytes})
}

func budgetLogRead(ctx context.Context, seconds, memory int, settings clickhouse.Settings) (context.Context, context.CancelFunc) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return ctx, func() {}
	}
	if settings == nil {
		settings = clickhouse.Settings{}
	}
	settings["max_threads"] = 2
	settings["max_memory_usage"] = memory
	settings["max_execution_time"] = seconds
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	return strictLogContext(ctx, settings), cancel
}

func EarliestBillableLog(ctx context.Context, target int64) (int64, bool, error) {
	var times []int64
	ctx, cancel := HeavyLogRead(ctx)
	defer cancel()
	err := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Where("created_at >= ? AND created_at < ? AND type IN ?", 0, target, []int{LogTypeConsume, LogTypeRefund}).
		Order("created_at ASC").Limit(1).Pluck("created_at", &times).Error
	if err != nil || len(times) == 0 {
		return 0, false, err
	}
	return times[0], true, nil
}
