package model

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// 当月账单的实时视图。
//
// 已出账的账期读 billing_statement_lines，当月没有终点、也不能为它落一份
// 会立刻过期的明细，所以这里直接读 logs。两条路径共用同一个 BillingLineFilter
// 与同一个输出结构，页面与导出不必知道数据来自哪边。
//
// 聚合下推到数据库：一个月几十万行，搬进 Go 再 GROUP BY 会同时占满连接与内存，
// 而这些请求还要和转发抢同一个连接池。

// ClickHouse 聚合查询的内存策略。
//
// 线上账单页首屏连续三次全挂，报 (total) memory limit exceeded（current RSS
// 4.00 GiB / maximum 4.00 GiB），连 internal=0 也一样，前端只剩骨架。根因是
// 服务端两个默认值叠在一起：max_bytes_before_external_group_by=0 让分组聚合
// 只走内存、永不落盘，max_threads=32 又按线程数放大中间缓冲，而一个 63.7 万行
// 账期的汇总要把 other 大列（实测 185 MiB）逐行解四次 JSON。
//
// 手工加一组 settings 后同一查询秒级返回，所以这里固化成「到 200MB 就落盘 +
// 限 2 线程 + 限 800MB 预算」。只作用于这两个聚合查询，不影响转发链路。
const (
	billingAggregateMemoryUsage = 800_000_000 // 单条 800MB，实测一条需要 500~700MB
	billingAggregateSpillBytes  = 200_000_000 // 200 MB 就溢写到磁盘，别攒在内存里
	billingAggregateThreads     = 2           // 默认 32，是中间缓冲的主要放大项
)

// billingAggregateContext 给聚合查询挂上上面那组内存策略。
//
// 只能走查询级 settings（clickhouse.Context 随 statement.Context 下发到驱动），
// 不能拼进 SQL：GORM 把 Table() 的表达式放在 FROM 位置，写
// `Table("(?) AS agg SETTINGS ...")` 会生成
// `FROM (...) SETTINGS ... WHERE ... GROUP BY ...`，SETTINGS 落在 WHERE 之前，
// ClickHouse 直接语法错误（DryRun 验过）。其他方言没有这些参数，原样返回。
func billingAggregateContext(ctx context.Context) context.Context {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return ctx
	}
	return strictLogContext(ctx, clickhouse.Settings{
		"max_memory_usage":                   billingAggregateMemoryUsage,
		"max_bytes_before_external_group_by": billingAggregateSpillBytes,
		"max_threads":                        billingAggregateThreads,
		"max_execution_time":                 30,
	})
}

// 账单聚合的并发闸门与超时。
//
// 单条聚合实测需要 500~700MB（63.7 万行账期，other 列 185MB）。服务端总上限
// 5G，但要比对的是进程 RSS 而不是 MemoryTracking：空闲 RSS 已 3.3G（分配器驻留
// + page cache），只剩 1.7G 给查询。三条并发实测正好把 RSS 顶到 5.00G 并拒掉
// 一条（Code: 241），两条则稳定。给单条查询限内存防不住「很多条一起吃」，所以
// 这里再限并发数：1.7G / 0.8G ≈ 2 条。
//
// 名额是进程内的：多副本部署时实际上是「每副本 3 条」，要按副本数再核一次总预算。
var billingAggregateSlots = make(chan struct{}, 2)

// billingAggregateTimeout 是单条聚合的上限。没有它，一条被 ClickHouse 拖住的
// 查询会一直占着名额，把后面所有账单请求一起堵死；带上 deadline 后驱动还会顺带
// 下发 max_execution_time，服务端也会自己收手。
const billingAggregateTimeout = 30 * time.Second

// 服务端内存被打满时（Code: 241）重试一次的间隔。
//
// 这类失败是瞬时的：实测失败那一秒 RSS 顶在 5.00G，几十秒后自己回落到 3.3G。
// 页面是只读的，重试一次比给用户看「加载失败」划算；但必须有界，否则压力大时
// 会把重试放大成新的一轮压力。
const billingAggregateRetryDelay = 500 * time.Millisecond

// isClickHouseMemoryLimit 判断错误是不是服务端内存超限（Code: 241）。
func isClickHouseMemoryLimit(err error) bool {
	var exception *clickhouse.Exception
	return errors.As(err, &exception) && exception.Code == 241
}

// beginBillingAggregate 取一个并发名额、压上超时、挂好内存策略。
// 返回的 done 必须调用，否则名额永不释放。
func beginBillingAggregate(ctx context.Context) (context.Context, func(), error) {
	capped, cancel := context.WithTimeout(ctx, billingAggregateTimeout)
	if err := capped.Err(); err != nil {
		cancel()
		return nil, nil, err
	}
	select {
	case billingAggregateSlots <- struct{}{}:
	case <-capped.Done():
		cancel()
		return nil, nil, capped.Err()
	}
	return billingAggregateContext(capped), func() {
		cancel()
		<-billingAggregateSlots
	}, nil
}

// runBillingAggregate 执行一次账单聚合，只在 241 上重试一次。
//
// 重试前先释放名额：睡着的请求不该占着并发额度，否则重试本身会加剧排队。
// 其他错误（语法、字段、超时）原样返回，不掩盖真问题。
func runBillingAggregate(ctx context.Context, query func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, billingAggregateTimeout)
	defer cancel()
	const attempts = 2
	for attempt := 1; ; attempt++ {
		aggCtx, done, err := beginBillingAggregate(ctx)
		if err != nil {
			return err
		}
		err = query(aggCtx)
		done()
		if err == nil || attempt >= attempts || !isClickHouseMemoryLimit(err) {
			return err
		}
		select {
		case <-time.After(billingAggregateRetryDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// billingJSONInt 返回从 logs.other 里取一个整数的方言表达式。
//
// key 只接受本文件里的两个常量，不来自请求。日志库四种形态都要能跑：
// 生产是 ClickHouse，开发与小型部署常见 SQLite / MySQL / PostgreSQL。
// 空 other 必须返回 0 而不是报错——历史行里确实有空串，一条坏数据不该
// 让整页 500；非法 JSON 属于写入侧 bug，让它报出来更好排查。
func billingJSONInt(key string) string {
	switch common.LogDatabaseType() {
	case common.DatabaseTypeClickHouse:
		return "JSONExtractInt(other, '" + key + "')"
	case common.DatabaseTypePostgreSQL:
		return "CASE WHEN other IS NULL OR other = '' THEN 0 ELSE COALESCE((other::json->>'" + key + "')::bigint, 0) END"
	case common.DatabaseTypeMySQL:
		return "CASE WHEN other IS NULL OR other = '' THEN 0 ELSE COALESCE(CAST(JSON_UNQUOTE(JSON_EXTRACT(other, '$." + key + "')) AS SIGNED), 0) END"
	default:
		return "CASE WHEN other IS NULL OR other = '' THEN 0 ELSE COALESCE(json_extract(other, '$." + key + "'), 0) END"
	}
}

// billingGroupColumn 返回引用 logs.group 的写法。
// group 在 ClickHouse、MySQL、PostgreSQL 里都是保留字，不转义直接语法错误；
// SQLite 同时接受反引号与双引号。
func billingGroupColumn() string {
	if common.UsingLogDatabase(common.DatabaseTypePostgreSQL) {
		return `"group"`
	}
	return "`group`"
}

// CountUserLogsForBilling 统计一个账期内要进账单的行数，用于导出前拒绝超限，
// 而不是写到一半停下。错误行计入统计，导出时再按规则排除。
func CountUserLogsForBilling(ctx context.Context, userId int, start, end int64) (int64, error) {
	var total int64
	ctx, cancel := HeavyLogRead(ctx)
	defer cancel()
	err := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Where("user_id = ? AND created_at >= ? AND created_at < ? AND type IN ?",
			userId, start, end, billingConsumeTypes()).
		Count(&total).Error
	return total, err
}

// BillingUserHasUsage 回答「这个账期内有没有要进账单的日志」。
//
// 与 CountUserLogsForBilling 的差别是代价：这里要一行就够（LIMIT 1），count 要把
// 匹配行全数一遍。代客查看只需要「有 / 没有」，数清没有意义。
//
// 线上 user_id=64/65 各只有 2~3 行，count 本身不算贵；问题是它与聚合查询抢
// 同一份服务端内存预算（max_server_memory_usage 只有 4G），别人把预算吃满时
// 它会在 12ms 内被直接拒绝（Code: 241），于是「查询失败」被上层误读成
// 「这个用户没有账单」。行数少、成本确定，这一层不该存在这种失败面。
func BillingUserHasUsage(ctx context.Context, userId int, start, end int64) (bool, error) {
	var probe struct{ Hit uint8 }
	ctx, cancel := HeavyLogRead(ctx)
	defer cancel()
	err := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Select("1 AS hit").
		Where("user_id = ? AND created_at >= ? AND created_at < ? AND type IN ?",
			userId, start, end, billingConsumeTypes()).
		Limit(1).
		Take(&probe).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return probe.Hit == 1, nil
}

// billingConsumeTypes 是账单明细的来源类型：消费、错误、退款。
// 充值与管理日志与用量无关，不进来。
func billingConsumeTypes() []int {
	return []int{LogTypeConsume, LogTypeError, LogTypeRefund}
}

// applyBillingLineFilter 把明细筛选条件落到 logs 查询上。
// 空值表示不限；type = 0 同样表示不限，与 BillingLineFilter 的约定一致。
func applyBillingLineFilter(tx *gorm.DB, filter BillingLineFilter) *gorm.DB {
	if filter.ModelName != "" {
		tx = tx.Where("model_name = ?", filter.ModelName)
	}
	if filter.UseGroup != "" {
		tx = tx.Where(billingGroupColumn()+" = ?", filter.UseGroup)
	}
	if filter.Type != 0 {
		tx = tx.Where("type = ?", filter.Type)
	}
	if filter.RequestId != "" {
		tx = tx.Where("request_id = ?", filter.RequestId)
	}
	return tx
}

// ListUserLogsForBilling 取当月明细的一页，按时间正序。
//
// ClickHouse 按完整去重键翻页，旧游标仍从该秒内的下一个请求开始。
func ListUserLogsForBilling(ctx context.Context, userId int, start, end int64, filter BillingLineFilter, cursor BillingLineCursor, limit int) ([]*Log, error) {
	if limit <= 0 || limit > BillingLinePageSizeMax+1 {
		limit = BillingLinePageSizeMax + 1
	}
	ctx, cancel := HeavyLogRead(ctx)
	defer cancel()
	tx := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Where("user_id = ? AND created_at >= ? AND created_at < ? AND type IN ?",
			userId, start, end, billingConsumeTypes())
	tx = applyBillingLineFilter(tx, filter)
	isClickHouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	byRequestId := isClickHouse || cursor.RequestId != ""
	if cursor.Valid {
		switch {
		case isClickHouse && cursor.EventKey > 0:
			tx = tx.Where("(created_at > ? OR (created_at = ? AND (request_id > ? OR (request_id = ? AND "+clickHouseLogEventKeyExpr+" > ?))))",
				cursor.CreatedAt, cursor.CreatedAt, cursor.RequestId, cursor.RequestId, cursor.EventKey)
		case byRequestId:
			tx = tx.Where("(created_at > ? OR (created_at = ? AND request_id > ?))",
				cursor.CreatedAt, cursor.CreatedAt, cursor.RequestId)
		default:
			tx = tx.Where("(created_at > ? OR (created_at = ? AND id > ?))",
				cursor.CreatedAt, cursor.CreatedAt, cursor.Id)
		}
	}
	order := "created_at ASC, id ASC"
	if byRequestId {
		order = "created_at ASC, request_id ASC"
	}
	if isClickHouse {
		const columns = "`logs`.`id`, user_id, created_at, type, username, token_name, model_name, " +
			"quota, prompt_tokens, completion_tokens, use_time, use_time_ms, is_stream, channel_id, token_id, " +
			"`group`, ip, request_id, upstream_request_id, other, coding_subscription_id, coding_seat_id, " +
			"coding_token_id, coding_origin_request_id, coding_event_kind"
		var page []struct {
			Log
			EventKey uint64 `gorm:"column:event_key"`
		}
		err := tx.Select(columns + ", " + clickHouseLogEventKeyExpr + " AS event_key").
			Order(order + ", " + clickHouseLogEventKeyExpr + " ASC").Limit(limit).Find(&page).Error
		if err != nil {
			return nil, err
		}
		rows := make([]*Log, len(page))
		for i := range page {
			page[i].Log.eventKey = page[i].EventKey
			rows[i] = &page[i].Log
		}
		return rows, nil
	}
	rows := make([]*Log, 0, limit)
	err := tx.Omit("content", "channel_name", "task_event_key").Order(order).Limit(limit).Find(&rows).Error
	return rows, err
}

// StreamUserLogsForBilling 按时间正序把整月日志交给 fn，供当月导出使用。
func StreamUserLogsForBilling(ctx context.Context, userId int, start, end int64, filter BillingLineFilter, fn func(*Log) error) error {
	ctx, cancel := streamLogRead(ctx)
	defer cancel()
	tx := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Where("user_id = ? AND created_at >= ? AND created_at < ? AND type IN ?",
			userId, start, end, billingConsumeTypes())
	tx = applyBillingLineFilter(tx, filter)
	order := "logs.created_at ASC, logs.request_id ASC"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order += ", " + clickHouseLogEventKeyExpr + " ASC"
	}
	return streamBillingLogs(tx, order, fn)
}

// streamBillingLogs 严格按调用方给的 order 逐行读日志，不做「最新在前」的改写。
//
// 不能复用 model/log.go 的 streamLogs：它在 ClickHouse 下无条件把 order 换成
// 「最新在前」，而账单明细要的是月初到月末，倒序会让明细表和汇总表读起来是两个
// 方向（生产 0.0.214 就是这样）。把遍历放在这里，上游那个函数一行都不用动。
func streamBillingLogs(tx *gorm.DB, order string, fn func(*Log) error) error {
	// 与 streamLogs 同理：Omit 会让 GORM 从「SELECT *」切换成逐列枚举，只读字段
	// channel_name 与 SQL 专用列 task_event_key 也会进列清单，而 ClickHouse 的
	// logs 表没有这两列。
	rows, err := tx.Omit("content", "channel_name", "task_event_key").Model(&Log{}).Order(order).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return err
		}
		if err := fn(&log); err != nil {
			return err
		}
	}
	return rows.Err()
}

// SummarizeUserLogsForBilling 按 (model, group) 汇总当月用量。
//
// 输入 token 直接 SUM(prompt_tokens)：账单是日志的投影，不做推导。
// 「prompt 减缓存」只对 OpenAI 系口径成立，MiniMax / Anthropic 系的 prompt
// 本就不含缓存，减完会变成负数再被 clamp 掉，合计反而比日志少。
func SummarizeUserLogsForBilling(ctx context.Context, userId int, start, end int64) ([]BillingSummaryRow, error) {
	read := billingJSONInt("cache_tokens")
	write := billingJSONInt("cache_write_tokens")
	group := billingGroupColumn()
	consume, errorType, refund := strconv.Itoa(LogTypeConsume), strconv.Itoa(LogTypeError), strconv.Itoa(LogTypeRefund)

	rows := make([]BillingSummaryRow, 0, 16)
	err := runBillingAggregate(ctx, func(aggCtx context.Context) error {
		rows = rows[:0]
		inner := LOG_DB.WithContext(aggCtx).Table(logQueryTableForORM()).
			Select(`model_name AS model_name,
				`+group+` AS use_group,
				type AS type,
				quota AS quota,
				completion_tokens AS output_tokens,
				`+read+` AS cache_read_tokens,
				`+write+` AS cache_write_tokens,
				prompt_tokens AS input_tokens`).
			Where("user_id = ? AND created_at >= ? AND created_at < ? AND type IN ?",
				userId, start, end, billingConsumeTypes())
		return LOG_DB.WithContext(aggCtx).Table("(?) AS billing_draft", inner).
			Select(`model_name,
				use_group,
				SUM(CASE WHEN type = ` + consume + ` THEN 1 ELSE 0 END) AS requests,
				SUM(CASE WHEN type = ` + errorType + ` THEN 1 ELSE 0 END) AS errors,
				SUM(CASE WHEN type = ` + refund + ` THEN 1 ELSE 0 END) AS refunds,
				SUM(input_tokens) AS input_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens,
				SUM(cache_write_tokens) AS cache_write_tokens,
				SUM(output_tokens) AS output_tokens,
				SUM(CASE WHEN type = ` + refund + ` THEN -quota WHEN type = ` + consume + ` THEN quota ELSE 0 END) AS quota`).
			Group("model_name, use_group").
			Scan(&rows).Error
	})
	// 排序放在 Go 里：ClickHouse 不接受 ORDER BY 里再写一遍 SUM(CASE ...)
	// —— 它把 SELECT 的聚合别名当成中间结果，报「aggregate inside aggregate」。
	// 汇总行数是模型 × 分组，几十行，Go 排序比为了方言一致再拼一段 SQL 便宜。
	sortBillingSummary(rows)
	return rows, err
}

// BillingUserTotal 是一个用户在一个账期内的实时合计，供管理员的全站视图使用。
type BillingUserTotal struct {
	UserId   int
	Requests int64
	Errors   int64
	Refunds  int64
	Quota    int64
}

// SummarizeUserLogsByUser 按用户汇总一个账期。当月没有出账快照，管理员要看到
// 「谁用了多少」只能实时聚合；一次 GROUP BY 回几十到几百行，比逐用户查便宜得多。
// 同样是 ClickHouse 上会撞内存的一组，聚合前先套上同一份内存策略。
func SummarizeUserLogsByUser(ctx context.Context, start, end int64) ([]BillingUserTotal, error) {
	consume, errorType, refund := strconv.Itoa(LogTypeConsume), strconv.Itoa(LogTypeError), strconv.Itoa(LogTypeRefund)
	rows := make([]BillingUserTotal, 0, 64)
	err := runBillingAggregate(ctx, func(aggCtx context.Context) error {
		rows = rows[:0]
		return LOG_DB.WithContext(aggCtx).Table(logQueryTableForORM()).
			Select(`user_id AS user_id,
				SUM(CASE WHEN type = `+consume+` THEN 1 ELSE 0 END) AS requests,
				SUM(CASE WHEN type = `+errorType+` THEN 1 ELSE 0 END) AS errors,
				SUM(CASE WHEN type = `+refund+` THEN 1 ELSE 0 END) AS refunds,
				SUM(CASE WHEN type = `+refund+` THEN -quota WHEN type = `+consume+` THEN quota ELSE 0 END) AS quota`).
			Where("created_at >= ? AND created_at < ? AND type IN ?", start, end, billingConsumeTypes()).
			Group("user_id").
			Scan(&rows).Error
	})
	return rows, err
}

// BillingUsernames 批量取用户名。删除过的用户查不到，调用方回落成 user#id。
func BillingUsernames(ids []int) (map[int]string, error) {
	names := make(map[int]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	type row struct {
		Id       int
		Username string
	}
	rows := make([]row, 0, len(ids))
	if err := DB.Model(&User{}).Select("id, username").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, item := range rows {
		names[item.Id] = item.Username
	}
	return names, nil
}
