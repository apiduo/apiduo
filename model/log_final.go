package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Replay de-duplication for the ClickHouse log table (review item L5).
//
// The log writer is at-least-once: crashing between the insert and the spool
// marker replays that batch on the next start. The table used to be a plain
// MergeTree, where ORDER BY (created_at, request_id) is only a sort key, so a
// replayed batch stayed as duplicate rows and every count(*)/sum(quota) that
// read them doubled.
//
// Two halves, and neither works alone:
//   - the engine becomes ReplacingMergeTree, whose background merges collapse
//     rows sharing the sorting key;
//   - business reads (lists, exports, statistics and billing) use FINAL to
//     collapse replays immediately, before background merges run.

// 同一请求的失败尝试和最终消费可能同秒落库。用重放时不变的事件字段区分它们，
// 保留原 request_id 供关联查询，账单分页也使用同一个事件键。
const (
	clickHouseLogEventKeyExpr = "cityHash64(type, user_id, token_name, model_name, quota, prompt_tokens, completion_tokens, " +
		"use_time, use_time_ms, is_stream, channel_id, token_id, ip, content, upstream_request_id, other, " +
		"coding_subscription_id, coding_seat_id, coding_token_id, coding_origin_request_id, coding_event_kind)"
	clickHouseLogPartitionKey  = "toYYYYMM(toDateTime(created_at))"
	clickHouseLogSortingKey    = "created_at, request_id, " + clickHouseLogEventKeyExpr
	clickHouseLogOrderByClause = "ORDER BY (" + clickHouseLogSortingKey + ")"
	clickHouseLogStaging       = "logs_replacing_staging"
	clickHouseLogEngineBackup  = "logs_mergetree_backup"
	clickHouseLogOrderBackup   = "logs_order_backup"
)

// 原生写入与 spool JSON 重放必须使用相同的 UTF-8 字节，避免同一事件产生两个排序键。
func normalizeLogTextFields(log *Log) {
	if log == nil {
		return
	}
	for _, field := range []*string{
		&log.Content, &log.Username, &log.TokenName, &log.ModelName, &log.Group, &log.Ip,
		&log.RequestId, &log.UpstreamRequestId, &log.Other, &log.CodingOriginRequestId,
	} {
		*field = strings.ToValidUTF8(*field, "\uFFFD")
	}
	// Redact credentials before any SQL / ClickHouse / outbox write so raw DB reads
	// (including external SQL access) never expose upstream keys or passwords.
	log.Content = RedactLogSecrets(log.Content)
	log.Other = RedactLogOtherSecrets(log.Other)
}

// logQueryTable is the FROM target for log aggregations. ClickHouse needs
// FINAL; the other log databases insert once, never replay, and reject it.
func logQueryTable() string {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return "logs FINAL"
	}
	return "logs"
}

// logQueryTableForORM keeps GORM's column qualifier as logs when Omit expands
// the select list. GORM treats FINAL in "logs FINAL" as the alias, and
// ClickHouse requires the alias before FINAL. Keep logQueryTable unchanged
// for raw SQL and aggregates that already provide their own select lists.
func logQueryTableForORM() string {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return "logs AS logs FINAL"
	}
	return "logs"
}

// 只用不同请求的第 N 个排序键前缀估算下界，保留该请求的全部事件交给 FINAL。
func recentTokenLogs(contexts []context.Context, tokenID int, order string, limit int) (logs []*Log, err error) {
	// 候选集合与外层共享快照，只有外层显式 FINAL。
	ctx, cancel := shortLogRead(contexts, map[string]any{
		"final": 0, "enable_shared_storage_snapshot_in_query": 1, "max_final_threads": 1, "optimize_read_in_order": 1,
	})
	defer cancel()
	db := LOG_DB.WithContext(ctx)
	query := db.Model(&Log{}).Where("token_id = ?", tokenID).Order(order).Limit(limit).Session(&gorm.Session{})
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		err = query.Table(logQueryTableForORM()).Find(&logs).Error
		return logs, err
	}
	if limit == 0 {
		return []*Log{}, nil
	}

	const prefixes = "SELECT created_at, request_id FROM logs WHERE token_id = ?"
	const newest = " ORDER BY created_at DESC, request_id DESC LIMIT 1 BY created_at, request_id LIMIT "
	var cutoff []struct {
		CreatedAt int64
		RequestID string
	}
	if limit > 0 {
		if err = db.Raw(prefixes+newest+"1 OFFSET ?", tokenID, limit-1).Find(&cutoff).Error; err != nil {
			return nil, err
		}
	}

	// PREWHERE 只按排序键前缀筛选，同键的所有版本一起交给 FINAL，再按 token_id 筛选胜者。
	table := logQueryTableForORM() + " PREWHERE (created_at, request_id) IN (" + prefixes
	if len(cutoff) > 0 {
		// 展开二元组下界，让主键索引也能跳过热点秒内较早的请求。
		const lower = " AND created_at >= ? AND (created_at > ? OR request_id >= ?)"
		at, id := cutoff[0].CreatedAt, cutoff[0].RequestID
		err = query.Table(table+lower+newest+"?)"+lower, tokenID, at, at, id, limit, at, at, id).Find(&logs).Error
		if err != nil || len(logs) == limit {
			return logs, err
		}

		// 探测后可能有删除。用同一条 SQL 重新探测最新 N 个前缀并读取，避免沿用过期下界。
		logs = nil
		err = query.Table(table+newest+"?)", tokenID, limit).Find(&logs).Error
		if err != nil || len(logs) == limit {
			return logs, err
		}
		logs = nil
	}
	// 不足 N 个请求或重试仍未满页，按完整候选集核实，绝不拼接不同快照。
	err = query.Table(table+")", tokenID).Find(&logs).Error
	return logs, err
}

// 每次只归并一个月内重叠的 part，小块读取给宽列缓冲和深分页的外排留出空间。
func logSearchSettings() map[string]any {
	return map[string]any{
		"final": 0, "enable_shared_storage_snapshot_in_query": 1,
		"max_final_threads": 1, "max_block_size": 1024,
		"do_not_merge_across_partitions_select_final": 1, "optimize_move_to_prewhere_if_final": 0,
		// 条件缓存按 granule 读取，会使过滤查询无法维持小块归并。
		"use_query_condition_cache": 0, "max_bytes_before_external_sort": 48_000_000,
	}
}

type clickHouseLogWindows struct {
	matched *gorm.DB
	cuts    []string
}

// 业务条件只用于判空和选择稀疏计划。切分点必须覆盖时间范围内的所有月份。
func planClickHouseLogWindows(tx *gorm.DB, filter LogFilter) (clickHouseLogWindows, error) {
	const sparseLimit = 4096
	base := tx.Session(&gorm.Session{})
	physical := base.Table("logs").Session(&gorm.Session{})
	db := LOG_DB.WithContext(tx.Statement.Context)
	var rows uint64
	err := db.Raw("SELECT count() FROM (?) AS physical", physical.Select("1").Limit(sparseLimit+1)).Find(&rows).Error
	if err != nil || rows == 0 {
		return clickHouseLogWindows{}, err
	}

	span := LogFilter{StartTimestamp: filter.StartTimestamp, EndTimestamp: filter.EndTimestamp}
	times, err := span.apply(db.Table("logs"))
	if err != nil {
		return clickHouseLogWindows{}, err
	}
	var months []int64
	err = times.Select("min(created_at) AS first_at").
		Group("toYYYYMM(toDateTime(created_at))").Order("first_at DESC").Find(&months).Error
	if err != nil {
		return clickHouseLogWindows{}, err
	}

	// 最多 24 段。首尾保持开放，即使两次探测之间发生增删也不截断历史。
	const maxWindows = 24
	stride := max(1, (len(months)+maxWindows-1)/maxWindows)
	var cuts []string
	for i := stride; i < len(months); i += stride {
		cuts = append(cuts, strconv.FormatInt(months[i-1], 10))
	}
	table := logQueryTableForORM()
	matched := base.Table(table)
	// 候选多时反复建集合比直接按月归并更慢。阈值只选计划，不限制返回行数。
	if rows <= sparseLimit {
		// 只有排序键前缀能安全地提前过滤。最终仍对胜者重做全部条件，包括用户名和分组。
		keys := physical.Select("created_at, request_id")
		matched = base.Table(table+" PREWHERE (created_at, request_id) IN (?)", keys)
	}
	return clickHouseLogWindows{matched: matched, cuts: cuts}, nil
}

// 每个区间都是完整排序键的并集。标量子查询共享快照，避免并行 UNION 同时持有各段的归并缓冲。
func (w clickHouseLogWindows) aggregates(expr string) []string {
	parts := make([]string, len(w.cuts)+1)
	for i := range parts {
		where := "1"
		if i > 0 {
			where += " AND created_at < " + w.cuts[i-1]
		}
		if i < len(w.cuts) {
			where += " AND created_at >= " + w.cuts[i]
		}
		parts[i] = "ifNull((SELECT " + expr + " FROM matched WHERE " + where + "), 0)"
	}
	return parts
}

func (w clickHouseLogWindows) aggregate(expr string, dest any) error {
	sql := "WITH matched AS (?) SELECT " + strings.Join(w.aggregates(expr), " + ")
	return LOG_DB.WithContext(w.matched.Statement.Context).Raw(sql, w.matched).Find(dest).Error
}

func clickHouseLogPage(tx *gorm.DB, filter LogFilter, start, size int) ([]*Log, int64, error) {
	w, err := planClickHouseLogWindows(tx, filter)
	if err != nil || w.matched == nil {
		return []*Log{}, 0, err
	}
	// 用同一快照的各段精确计数定位跨段页面，OFFSET 只在命中的区间内生效。
	sql := "WITH matched AS (?), [" + strings.Join(w.aggregates("count()"), ",") + "] AS counts, " +
		"arrayCumSum(counts) AS sums, CAST([" + strings.Join(w.cuts, ",") + "] AS Array(Int64)) AS cuts, " +
		"arraySum(counts) AS exact_total, arrayCount(x -> x <= ?, sums) AS skipped, " +
		"arrayCount(x -> x < least(?,exact_total), sums) AS last_window, " +
		"toUInt64(? - sums[skipped]) AS local_offset " +
		"SELECT exact_total, page.* FROM (?) AS page RIGHT JOIN (SELECT 1) AS anchor ON 1 ORDER BY " + clickHouseLogOrder("")
	// 深分页只排序键和胜者的物理位置。最多按本页的 100 个位置回读宽列。
	keys := "SELECT source_part, source_pos FROM matched WHERE exact_total > ? " +
		"AND (skipped = 0 OR created_at < cuts[skipped]) " +
		"AND (last_window >= length(cuts) OR created_at >= cuts[last_window+1]) " +
		"ORDER BY " + clickHouseLogOrder("") + " LIMIT ? OFFSET (SELECT local_offset)"
	page := tx.Session(&gorm.Session{}).Table("logs AS logs PREWHERE (_part, _part_offset) IN ("+keys+")", start, size).
		Select("logs.*, toUInt8(1) AS page_present")
	source := w.matched.Select("logs.*, _part AS source_part, _part_offset AS source_pos")
	var rows []struct {
		Log
		ExactTotal  int64
		PagePresent uint8
	}
	err = LOG_DB.WithContext(tx.Statement.Context).Raw(sql, source, start, uint64(start)+uint64(size), start, page).Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	// 空页仍由 anchor 返回一行总数。
	if len(rows) == 0 {
		return nil, 0, errors.New("missing ClickHouse log page total")
	}
	total := rows[0].ExactTotal
	if int64(start) >= total {
		return []*Log{}, total, nil
	}
	if int64(len(rows)) != min(int64(size), total-int64(start)) {
		return nil, 0, errors.New("incomplete ClickHouse log page")
	}
	logs := make([]*Log, len(rows))
	for i := range rows {
		if rows[i].PagePresent != 1 {
			return nil, 0, errors.New("incomplete ClickHouse log page")
		}
		logs[i] = &rows[i].Log
	}
	return logs, total, nil
}

// logWhere accumulates a parameterised WHERE body. Text filters keep the LIKE
// form the upstream query builder produces, because a value containing % is a
// pattern rather than a literal.
type logWhere struct {
	conditions []string
	args       []any
}

func (w *logWhere) text(column string, value string) error {
	if value == "" {
		return nil
	}
	if strings.Contains(value, "%") {
		condition, pattern, err := buildLogLikeCondition(column, value)
		if err != nil {
			return err
		}
		w.conditions = append(w.conditions, condition)
		w.args = append(w.args, pattern)
		return nil
	}
	w.conditions = append(w.conditions, column+" = ?")
	w.args = append(w.args, value)
	return nil
}

func (w *logWhere) eq(column string, value any) {
	w.conditions = append(w.conditions, column+" = ?")
	w.args = append(w.args, value)
}

func (w *logWhere) raw(condition string, args ...any) {
	w.conditions = append(w.conditions, condition)
	w.args = append(w.args, args...)
}

func (w *logWhere) clause() string {
	if len(w.conditions) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.conditions, " AND ")
}

// with returns a copy carrying one more condition, leaving the receiver intact
// so the consumption window and the rpm window can share a base filter.
func (w *logWhere) with(condition string, args ...any) *logWhere {
	next := &logWhere{
		conditions: make([]string, 0, len(w.conditions)+1),
		args:       make([]any, 0, len(w.args)+1),
	}
	next.conditions = append(next.conditions, w.conditions...)
	next.args = append(next.args, w.args...)
	next.conditions = append(next.conditions, condition)
	next.args = append(next.args, args...)
	return next
}

// sumUsedQuotaFinal answers SumUsedQuota for ClickHouse. ok is false when this
// database does not need (and would reject) FINAL, in which case the caller
// runs the upstream query unchanged.
func sumUsedQuotaFinal(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string) (stat Stat, ok bool, err error) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return Stat{}, false, nil
	}

	where := &logWhere{}
	if err = where.text("username", username); err != nil {
		return stat, true, err
	}
	if tokenName != "" {
		where.eq("token_name", tokenName)
	}
	if startTimestamp != 0 {
		where.raw("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		where.raw("created_at <= ?", endTimestamp)
	}
	if err = where.text("model_name", modelName); err != nil {
		return stat, true, err
	}
	if channel != 0 {
		where.eq("channel_id", channel)
	}
	if group != "" {
		where.eq(logGroupCol, group)
	}
	where.eq("type", LogTypeConsume)

	table := logQueryTable()
	quotaSQL := "SELECT COALESCE(sum(quota), 0) AS quota FROM " + table + where.clause()
	if err = LOG_DB.Raw(quotaSQL, where.args...).Scan(&stat).Error; err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, true, common.NewMessage("Failed to query statistics")
	}

	// Only the last 60 seconds count towards rpm/tpm.
	rate := where.with("created_at >= ?", time.Now().Add(-60*time.Second).Unix())
	var rateStat struct {
		Rpm int
		Tpm int
	}
	rateSQL := "SELECT count(*) AS rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) AS tpm FROM " + table + rate.clause()
	if err = LOG_DB.Raw(rateSQL, rate.args...).Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, true, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, true, nil
}

// sumUsedTokenFinal answers SumUsedToken for ClickHouse.
func sumUsedTokenFinal(startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int, ok bool) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return 0, false
	}

	where := &logWhere{}
	if username != "" {
		where.eq("username", username)
	}
	if tokenName != "" {
		where.eq("token_name", tokenName)
	}
	if startTimestamp != 0 {
		where.raw("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		where.raw("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		where.eq("model_name", modelName)
	}
	sql := "SELECT COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) AS total FROM " + logQueryTable() + where.clause()
	if err := LOG_DB.Raw(sql, where.args...).Scan(&token).Error; err != nil {
		common.SysError(common.LogText("failed to query log token: %s", err.Error()))
		return 0, true
	}
	return token, true
}

const clickHouseLogMigrationLockPrefix = "apiduo_clickhouse_log_migration:"

var (
	clickHouseLogMigrationMu      sync.Mutex
	clickHouseLogLockKeepalive    = time.Second
	errClickHouseLogMigrationBusy = errors.New("ClickHouse log migration lock busy: another migrator may be active")
)

func clickHouseLogMigrationEnabled() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_SQL_CLICKHOUSE_MIGRATE")))
	return value == "true" || value == "1"
}

func withClickHouseLogMigrationLock(fn func(checkLock func() error) error) (err error) {
	if !common.UsingMainDatabase(common.DatabaseTypeMySQL) && !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		// SQLite 通常单进程部署。只有共享同一 MySQL / PostgreSQL 主库才提供跨进程互斥。
		if !clickHouseLogMigrationMu.TryLock() {
			return errClickHouseLogMigrationBusy
		}
		defer clickHouseLogMigrationMu.Unlock()
		return fn(func() error { return nil })
	}
	if DB == nil {
		return errors.New("ClickHouse log migration lock requires an initialized primary database")
	}
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		// PgBouncer 事务池只在事务内固定后端连接，提交或回滚时自动释放锁。
		return DB.Transaction(func(tx *gorm.DB) error {
			return runWithPostgresLogLock(tx, fn)
		})
	}
	pool, err := DB.DB()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("get primary connection for ClickHouse log migration lock: %w", err)
	}
	defer conn.Close()
	var database string
	if err := conn.QueryRowContext(ctx, "SELECT COALESCE(DATABASE(), '')").Scan(&database); err != nil {
		return fmt.Errorf("read primary database for ClickHouse log migration lock: %w", err)
	}
	lockName := clickHouseLogMigrationLockPrefix + database
	if len(lockName) > 64 {
		digest := sha256.Sum256([]byte(database))
		lockName = fmt.Sprintf("%s%x", clickHouseLogMigrationLockPrefix, digest[:16])
	}
	var locked sql.NullBool
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", lockName).Scan(&locked); err != nil {
		// 会话锁结果不明时丢弃连接，不能把可能持锁的会话放回连接池。
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("acquire ClickHouse log migration lock: %w", err)
	}
	if !locked.Valid || !locked.Bool {
		return errClickHouseLogMigrationBusy
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released bool
		unlockErr := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(?)", lockName).Scan(&released)
		if unlockErr != nil || !released {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, errors.New("failed to release ClickHouse log migration lock"), unlockErr)
		}
	}()
	checkLock := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var owned sql.NullBool
		if err := conn.QueryRowContext(ctx, "SELECT IS_USED_LOCK(?) = CONNECTION_ID()", lockName).Scan(&owned); err != nil {
			return fmt.Errorf("ClickHouse log migration lock lost: %w", err)
		}
		if !owned.Valid || !owned.Bool {
			return errors.New("ClickHouse log migration lock lost: MySQL connection no longer owns the lock")
		}
		return nil
	}
	return errors.Join(fn(checkLock), checkLock())
}

// 主库事务在 ClickHouse 长查询期间也必须保持活动。任一次探测失败都永久中止本轮授权。
func runWithPostgresLogLock(tx *gorm.DB, fn func(checkLock func() error) error) (err error) {
	var locked bool
	if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtext(? || current_database()::text))", clickHouseLogMigrationLockPrefix).Row().Scan(&locked); err != nil {
		return fmt.Errorf("acquire ClickHouse log migration lock: %w", err)
	}
	if !locked {
		return errClickHouseLogMigrationBusy
	}
	var mu sync.Mutex
	var lost error
	checkLock := func() error {
		mu.Lock()
		defer mu.Unlock()
		if lost != nil {
			return lost
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var one int
		if err := tx.WithContext(ctx).Raw("SELECT 1").Row().Scan(&one); err != nil {
			lost = fmt.Errorf("ClickHouse log migration lock lost: PostgreSQL transaction unavailable: %w", err)
		}
		return lost
	}
	ticker := time.NewTicker(clickHouseLogLockKeepalive)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if checkLock() != nil {
					return
				}
			}
		}
	}()
	defer func() {
		ticker.Stop()
		close(stop)
		<-done
		if lockErr := checkLock(); lockErr != nil && !errors.Is(err, lockErr) {
			err = errors.Join(err, lockErr)
		}
	}()
	return fn(checkLock)
}

type clickHouseLogTable struct {
	Engine       string
	SortingKey   string
	PartitionKey string
	UUID         string
}

func (table clickHouseLogTable) ready() bool {
	return table.hasEventKey() && table.PartitionKey == clickHouseLogPartitionKey
}

func (table clickHouseLogTable) hasEventKey() bool {
	return table.Engine == "ReplacingMergeTree" &&
		strings.Join(strings.Fields(table.SortingKey), "") == strings.Join(strings.Fields(clickHouseLogSortingKey), "")
}

func clickHouseLogTableExists(name string) (bool, error) {
	switch name {
	case "logs", "audit_logs", clickHouseLogStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup, clickHouseLogPreparedStaging:
	default:
		return false, fmt.Errorf("invalid ClickHouse log table name %q", name)
	}
	var exists uint8
	if err := LOG_DB.Raw("EXISTS TABLE " + name).Row().Scan(&exists); err != nil {
		return false, fmt.Errorf("check ClickHouse table %s existence: %w", name, err)
	}
	if exists > 1 {
		return false, fmt.Errorf("unexpected EXISTS TABLE result for %s: %d", name, exists)
	}
	return exists == 1, nil
}

func requireClickHouseLogExchangeSupport() error {
	var engine string
	if err := LOG_DB.Raw("SELECT engine FROM system.databases WHERE name = currentDatabase()").Row().Scan(&engine); err != nil {
		return fmt.Errorf("read ClickHouse database engine: %w", err)
	}
	if engine != "Atomic" {
		return fmt.Errorf("ClickHouse log migration requires an Atomic database for EXCHANGE TABLES, got %q", engine)
	}
	return nil
}

func clickHouseLogFastPathReady() (bool, error) {
	current, exists, err := lookupClickHouseLogTable("logs")
	if err != nil || !exists || !current.ready() {
		return false, err
	}
	if staging, err := clickHouseLogTableExists(clickHouseLogStaging); err != nil || staging {
		return false, err
	}
	columns, err := clickHouseTableColumns("logs")
	if err != nil || checkClickHouseLogColumns(columns) != nil {
		return false, err
	}
	columns, err = clickHouseTableColumns("audit_logs")
	if err != nil || checkClickHouseAuditLogColumns(columns) != nil {
		return false, err
	}
	days, err := clickHouseLogTTLDays()
	if err != nil {
		return false, err
	}
	return clickHouseLogTTLMatches(days)
}

var clickHouseFilterTableName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*(\.[a-zA-Z_][a-zA-Z_0-9]*)?$`)

// 只取 Map 的键，避免解析或记录过滤表达式。无法确定作用范围的键一律拒绝。
func verifyClickHouseLogSessionFilters() error {
	return VerifyBillingLogVisibility(context.Background())
}

func VerifyBillingLogVisibility(ctx context.Context) error {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const query = "SELECT currentDatabase(), toJSONString(mapKeys(getSetting('additional_table_filters'))), " +
		"notEmpty(getSetting('additional_result_filter')), toUInt64(getSetting('limit')), toUInt64(getSetting('offset')) SETTINGS use_query_cache = 0"
	var database, encodedKeys string
	var resultFiltered uint8
	var limit, offset uint64
	if err := LOG_DB.WithContext(strictLogContext(ctx, nil)).Raw(query).Row().Scan(&database, &encodedKeys, &resultFiltered, &limit, &offset); err != nil {
		return fmt.Errorf("read ClickHouse session filters (additional_table_filters, additional_result_filter): %w", err)
	}
	if limit != 0 || offset != 0 {
		return errors.New("ClickHouse limit or offset still active on strict log queries")
	}
	if resultFiltered != 0 {
		return errors.New("ClickHouse additional_result_filter is active, refusing to rely on filtered log results")
	}
	var keys []string
	if err := common.UnmarshalJsonStr(encodedKeys, &keys); err != nil || keys == nil || database == "" {
		return errors.New("cannot determine ClickHouse additional_table_filters scope")
	}
	for _, key := range keys {
		if !clickHouseFilterTableName.MatchString(key) {
			return errors.New("ambiguous ClickHouse additional_table_filters target, refusing filtered log reads")
		}
		table := key
		if schema, name, qualified := strings.Cut(key, "."); qualified {
			if !strings.EqualFold(schema, database) {
				continue
			}
			table = name
		}
		switch strings.ToLower(table) {
		case "logs", "audit_logs", clickHouseLogStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup, clickHouseLogPreparedStaging:
			return fmt.Errorf("ClickHouse additional_table_filters affects %s, refusing filtered log reads", table)
		}
	}
	return nil
}

// 交换旧表或临时停用 TTL 前先核实原保留期，避免中断恢复丢失缩短保护。
func checkClickHouseLogMigrationTTLPolicy(ttlDays int) error {
	var engines []struct {
		Name       string
		EngineFull string
	}
	if err := LOG_DB.WithContext(strictLogContext(context.Background(), nil)).Raw("SELECT name, engine_full FROM system.tables WHERE database=currentDatabase() AND name IN ?", []string{"logs", clickHouseLogStaging, clickHouseLogPreparedStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup}).Scan(&engines).Error; err != nil {
		return err
	}
	for _, table := range engines {
		current, err := logTTLDaysFromEngine(table.EngineFull)
		if err != nil {
			return fmt.Errorf("%s: %w", table.Name, err)
		}
		if current > 0 && table.Name != "logs" {
			common.SysLog(common.LogText("ClickHouse %s has its own TTL of %d days", table.Name, current))
		}
		if err := checkTTLReduction(current, ttlDays); err != nil {
			return fmt.Errorf("%s: %w", table.Name, err)
		}
	}
	return nil
}

func migrateClickHouseLogDBLocked(checkLock func() error) error {
	if err := verifyClickHouseLogSessionFilters(); err != nil {
		return err
	}
	ttlDays, err := clickHouseLogTTLDays()
	if err != nil {
		return err
	}
	// 交换旧表或临时停用 TTL 前先核实原保留期，避免中断恢复丢失缩短保护。
	if err := checkClickHouseLogMigrationTTLPolicy(ttlDays); err != nil {
		return err
	}
	exists, err := clickHouseLogTableExists("logs")
	if err != nil {
		return err
	}
	if !exists {
		if err := checkClickHouseLogBootstrapState(); err != nil {
			return err
		}
		if err := checkLock(); err != nil {
			return err
		}
		if err := LOG_DB.Exec(clickHouseLogCreateTableSQL(ttlDays)).Error; err != nil {
			return err
		}
	}
	// 旧排序键会把同秒的失败和消费折叠，迁移和实际表校验均成功后才能启动。
	if err := upgradeClickHouseLogEngine(checkLock); err != nil {
		return fmt.Errorf("ClickHouse log migration failed: %w", err)
	}
	if err := verifyClickHouseLogReadiness(); err != nil {
		return err
	}
	matches, err := clickHouseLogTTLMatches(ttlDays)
	if err != nil {
		return err
	}
	if !matches {
		if err := syncClickHouseLogTTL(ttlDays, checkLock); err != nil {
			return err
		}
	}
	auditExists, err := clickHouseLogTableExists("audit_logs")
	if err != nil {
		return err
	}
	if !auditExists {
		if err := checkLock(); err != nil {
			return err
		}
		if err := MigrateAuditLogs(); err != nil {
			return err
		}
	}
	if err := verifyClickHouseAuditLogReadiness(); err != nil {
		return err
	}
	return checkLock()
}

func checkClickHouseLogBootstrapState() error {
	// 旧版多表 RENAME 可能只完成了第一步，不能用空表掩盖待恢复的数据。
	for _, name := range []string{clickHouseLogStaging, clickHouseLogPreparedStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup} {
		exists, err := clickHouseLogTableExists(name)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("ClickHouse logs missing but %s exists, refusing to create an empty table; manual recovery required", name)
		}
	}
	return nil
}

func lookupClickHouseLogTable(name string) (clickHouseLogTable, bool, error) {
	var table clickHouseLogTable
	exists, err := clickHouseLogTableExists(name)
	if err != nil || !exists {
		return table, false, err
	}
	err = LOG_DB.Raw("SELECT engine, sorting_key, partition_key, toString(uuid) FROM system.tables WHERE database = currentDatabase() AND name = ?", name).
		Row().Scan(&table.Engine, &table.SortingKey, &table.PartitionKey, &table.UUID)
	if err != nil {
		return table, false, fmt.Errorf("read ClickHouse table %s metadata: %w", name, err)
	}
	// 已有事件键的正式表不能因分区键错误而被当成旧表自动换表。
	if name == "logs" && table.PartitionKey != clickHouseLogPartitionKey && table.hasEventKey() {
		return table, false, fmt.Errorf("ClickHouse logs requires partition_key %q, got %q", clickHouseLogPartitionKey, table.PartitionKey)
	}
	return table, true, nil
}

func readClickHouseLogTable(name string) (clickHouseLogTable, error) {
	table, exists, err := lookupClickHouseLogTable(name)
	if err == nil && !exists {
		return table, fmt.Errorf("ClickHouse table %s missing", name)
	}
	return table, err
}

func (table clickHouseLogTable) requireUnchanged(name string) error {
	actual, err := readClickHouseLogTable(name)
	if err != nil {
		return err
	}
	if actual != table {
		return fmt.Errorf("ClickHouse table %s changed during migration, refusing to proceed", name)
	}
	return nil
}

func verifyClickHouseLogReadiness() error {
	current, err := readClickHouseLogTable("logs")
	if err != nil {
		return err
	}
	if !current.ready() {
		return fmt.Errorf("ClickHouse logs not ready: expected ReplacingMergeTree with event key, got engine=%q sorting_key=%q", current.Engine, current.SortingKey)
	}
	// 交换后新表的键已正确，但主节点可能还未补齐复制窗口内的写入。
	if pending, err := clickHouseLogTableExists(clickHouseLogStaging); err != nil {
		return err
	} else if pending {
		return fmt.Errorf("ClickHouse logs not ready: migration pending for %s", clickHouseLogStaging)
	}
	return nil
}

func clickHouseTableColumns(name string) ([]string, error) {
	var columns []string
	if err := LOG_DB.Raw("SELECT name FROM system.columns WHERE database = currentDatabase() AND table = ?", name).Scan(&columns).Error; err != nil {
		return nil, fmt.Errorf("read ClickHouse %s columns: %w", name, err)
	}
	return columns, nil
}

func verifyClickHouseAuditLogReadiness() error {
	columns, err := clickHouseTableColumns("audit_logs")
	if err != nil {
		return err
	}
	return checkClickHouseAuditLogColumns(columns)
}

func checkClickHouseAuditLogColumns(columns []string) error {
	if len(columns) == 0 {
		return errors.New("ClickHouse audit_logs missing")
	}
	for _, column := range []string{
		"id", "event_id", "user_id", "username", "actor_role", "created_at", "category", "action", "token_ref",
		"auth_method", "ip", "user_agent", "method", "route", "status", "success", "request_id", "content", "other",
	} {
		if !slices.Contains(columns, column) {
			return fmt.Errorf("ClickHouse audit_logs missing required column %s", column)
		}
	}
	return nil
}

func clickHouseLogTTLMatches(ttlDays int) (bool, error) {
	var engine string
	if err := LOG_DB.Raw("SELECT engine_full FROM system.tables WHERE database = currentDatabase() AND name = 'logs'").Row().Scan(&engine); err != nil {
		return false, fmt.Errorf("read ClickHouse logs TTL: %w", err)
	}
	current, err := logTTLDaysFromEngine(engine)
	return current == ttlDays, err
}

var logTTLPattern = regexp.MustCompile(`^toDateTime\(created_at\) \+ (?:toIntervalDay\(([0-9]+)\)|INTERVAL ([0-9]+) DAY)(?: DELETE)?$`)

func logTTLDaysFromEngine(engine string) (int, error) {
	_, ttl, ok := strings.Cut(strings.Join(strings.Fields(engine), " "), " TTL ")
	if !ok {
		return 0, nil
	}
	ttl, _, _ = strings.Cut(ttl, " SETTINGS ")
	if groups := logTTLPattern.FindStringSubmatch(ttl); groups != nil {
		if days, err := strconv.Atoi(groups[1] + groups[2]); err == nil && days > 0 {
			return days, nil
		}
	}
	return 0, fmt.Errorf("unrecognized ClickHouse logs TTL %q, refusing TTL changes", ttl)
}

func checkTTLReduction(current, target int) error {
	if current > target && !strings.EqualFold(os.Getenv("LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN"), "true") {
		return fmt.Errorf("refusing ClickHouse log TTL change from %d to %d days without LOG_SQL_CLICKHOUSE_ALLOW_TTL_SHORTEN=true", current, target)
	}
	return nil
}

func (table clickHouseLogTable) backupName() (string, error) {
	switch table.Engine {
	case "MergeTree":
		return clickHouseLogEngineBackup, nil
	case "ReplacingMergeTree":
		return clickHouseLogOrderBackup, nil
	default:
		return "", fmt.Errorf("unsupported ClickHouse log table engine %q, refusing automatic migration", table.Engine)
	}
}

// 不改变 profile 的资源上限。截断或缓存的集合不能用于授权 DROP 或 RENAME。
const clickHouseLogDecisionSettings = " SETTINGS final = 0, use_query_cache = 0, " +
	"distinct_overflow_mode = 'throw', set_overflow_mode = 'throw', join_overflow_mode = 'throw', " +
	"read_overflow_mode = 'throw', read_overflow_mode_leaf = 'throw', result_overflow_mode = 'throw', timeout_overflow_mode = 'throw'"

// 旧表补列顺序可能不同。显式关闭会话 FINAL，防止旧键先折叠掉同秒的不同事件。
func copyClickHouseLogRows(dst, src string) error {
	statement := "INSERT INTO " + dst + " (" + clickHouseLogColumnList + ") SELECT " +
		clickHouseLogColumnList + " FROM " + src + clickHouseLogDecisionSettings
	if err := LOG_DB.Exec(statement).Error; err != nil {
		return fmt.Errorf("copy ClickHouse logs from %s to %s: %w", src, dst, err)
	}
	return nil
}

func clickHouseLogMissingEventsSQL(dst, src string) string {
	const keys = "SELECT DISTINCT created_at, request_id, " + clickHouseLogEventKeyExpr + " AS k FROM "
	return "SELECT s.created_at AS created_at, s.request_id AS request_id, s.k AS k FROM (" + keys + src +
		") AS s LEFT ANTI JOIN (" + keys + dst + ") AS l ON s.created_at = l.created_at AND s.request_id = l.request_id AND s.k = l.k"
}

func clickHouseLogEventsMissing(dst, src string) (uint64, error) {
	var missing uint64
	query := "SELECT count() FROM (" + clickHouseLogMissingEventsSQL(dst, src) + ")" + clickHouseLogDecisionSettings
	if err := LOG_DB.Raw(query).Row().Scan(&missing); err != nil {
		return 0, fmt.Errorf("check ClickHouse log events missing from %s: %w", dst, err)
	}
	return missing, nil
}

// EXCHANGE 只原子换名。已绑定旧表的 PrepareBatch 仍可能在最后一次检查后才 Send。
// 收敛检查只能缩小窗口，维护前必须停掉所有实例的写入器，排空 outbox 和 spool，且只授权一个迁移者。
func reconcileClickHouseLogRows(checkLock func() error) error {
	if err := checkLock(); err != nil {
		return err
	}
	if err := copyClickHouseLogRows("logs", clickHouseLogStaging); err != nil {
		return err
	}
	const repair = clickHouseLogInsertStatement + " SELECT " + clickHouseLogColumnList +
		" FROM " + clickHouseLogStaging + " WHERE (" + clickHouseLogSortingKey + ") IN ? LIMIT 1 BY " +
		clickHouseLogSortingKey + clickHouseLogDecisionSettings
	check := clickHouseLogMissingEventsSQL("logs", clickHouseLogStaging) + " LIMIT 500" + clickHouseLogDecisionSettings
	for attempt := 1; ; attempt++ {
		var missing []struct {
			CreatedAt int64
			RequestID string
			K         uint64
		}
		if err := LOG_DB.Raw(check).Scan(&missing).Error; err != nil {
			return fmt.Errorf("check missing ClickHouse log events: %w", err)
		}
		if len(missing) == 0 {
			return nil
		}
		if attempt == 5 {
			return fmt.Errorf("ClickHouse log migration did not converge: at least %d events missing, retaining %s", len(missing), clickHouseLogStaging)
		}
		keys := make([][]any, len(missing))
		for i, event := range missing {
			keys[i] = []any{event.CreatedAt, event.RequestID, event.K}
		}
		time.Sleep(150 * time.Millisecond)
		if err := checkLock(); err != nil {
			return err
		}
		if err := LOG_DB.Exec(repair, keys).Error; err != nil {
			return fmt.Errorf("repair missing ClickHouse log events: %w", err)
		}
	}
}

// Called under the primary database lock, including recovery after an interrupted EXCHANGE.
func upgradeClickHouseLogEngine(checkLock func() error) error {
	const staging = clickHouseLogStaging
	current, err := readClickHouseLogTable("logs")
	if err != nil {
		return err
	}
	hasStaging, err := clickHouseLogTableExists(staging)
	if err != nil {
		return err
	}
	hasPrepared, err := clickHouseLogTableExists(clickHouseLogPreparedStaging)
	if err != nil {
		return err
	}
	if hasStaging && hasPrepared {
		return fmt.Errorf("both %s and %s exist, refusing automatic ClickHouse log migration; manual recovery required", clickHouseLogPreparedStaging, staging)
	}
	recovering := current.ready()
	if recovering && !hasStaging {
		return verifyClickHouseLogColumns()
	}
	if !clickHouseLogMigrationEnabled() {
		return errors.New("ClickHouse log migration or recovery required: stop all writers and drain outbox and spool, then set LOG_SQL_CLICKHOUSE_MIGRATE=true on exactly one instance during maintenance")
	}
	old := current
	var snapshot clickHouseLogTable
	var prepared clickHouseLogPreparedMarker
	adopting := false
	if hasStaging {
		snapshot, err = readClickHouseLogTable(staging)
		if err != nil {
			return err
		}
		if recovering {
			old = snapshot
		} else {
			if !snapshot.ready() {
				return fmt.Errorf("refusing to drop %s: not a replacement snapshot, manual recovery required", staging)
			}
			prepared, adopting, err = readClickHouseLogPreparedMarker(staging, current.UUID)
			if err != nil {
				return err
			}
		}
	}
	if hasPrepared && !recovering {
		prepared, adopting, err = readClickHouseLogPreparedMarker(clickHouseLogPreparedStaging, current.UUID)
		if err != nil {
			return err
		}
		if !adopting {
			return fmt.Errorf("ClickHouse prepared snapshot %s is incomplete or belongs to another logs table; rerun log-migrate prepare", clickHouseLogPreparedStaging)
		}
	}
	backup, err := old.backupName()
	if err != nil {
		// 旧部署可能用只读视图暴露 logs，保留原有的补列失败及缺列诊断。
		if !recovering && current.Engine == "View" {
			if columnErr := ensureClickHouseLogColumns(checkLock); columnErr != nil {
				return fmt.Errorf("%w: clickhouse log column migration failed: %w", err, columnErr)
			}
		}
		return err
	}
	if exists, err := clickHouseLogTableExists(backup); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("ClickHouse log backup %s already exists, refusing to overwrite it", backup)
	}

	if !recovering {
		if err := requireClickHouseLogExchangeSupport(); err != nil {
			return err
		}
		// 补列也是写操作，必须在备份和数据库引擎检查通过后才能执行。
		if err := ensureClickHouseLogColumns(checkLock); err != nil {
			return fmt.Errorf("clickhouse log column migration failed: %w", err)
		}
		// 在补偿完成并保留旧表之后再设置目标 TTL，防止历史事件提前过期。
		ddl, err := replacingLogTableDDL(staging, 0)
		if err != nil {
			return err
		}
		if hasStaging && !adopting {
			// 旧键表的后台合并可能已折叠同秒事件，只有快照仍是子集时才可重建。
			missing, err := clickHouseLogEventsMissing("logs", staging)
			if err != nil {
				return err
			}
			if missing != 0 {
				return fmt.Errorf("staging %s contains %d events missing from logs, refusing to drop it; manual recovery required", staging, missing)
			}
			if err := snapshot.requireUnchanged(staging); err != nil {
				return err
			}
			if err := current.requireUnchanged("logs"); err != nil {
				return err
			}
			if err := checkLock(); err != nil {
				return err
			}
			if err := LOG_DB.Exec("DROP TABLE " + staging).Error; err != nil {
				return fmt.Errorf("drop incomplete ClickHouse log snapshot: %w", err)
			}
		}
		switch {
		case adopting:
			// 接管 log-migrate prepare 已拷贝并校验过的快照：停写后只补增量、
			// 按事件键收敛缺失事件，再原子换表；不再执行第二次全量复制。
			if !hasStaging {
				if _, err := validateClickHouseLogPreparedTable(clickHouseLogPreparedStaging); err != nil {
					return err
				}
				if err := checkLock(); err != nil {
					return err
				}
				if err := LOG_DB.Exec("RENAME TABLE " + clickHouseLogPreparedStaging + " TO " + staging).Error; err != nil {
					return fmt.Errorf("rename ClickHouse prepared snapshot to %s: %w", staging, err)
				}
			}
			snapshot, err = validateClickHouseLogPreparedTable(staging)
			if err != nil {
				return err
			}
			renamedMarker, ok, err := readClickHouseLogPreparedMarker(staging, current.UUID)
			if err != nil {
				return err
			}
			if !ok || renamedMarker != prepared {
				return errors.New("ClickHouse prepared snapshot marker changed before exchange, refusing to proceed")
			}
			if err := checkLock(); err != nil {
				return err
			}
			if err := catchUpPreparedClickHouseLogRows(staging, prepared, checkLock); err != nil {
				return err
			}
			if err := snapshot.requireUnchanged(staging); err != nil {
				return err
			}
			if err := current.requireUnchanged("logs"); err != nil {
				return err
			}
			if err := checkLock(); err != nil {
				return err
			}
			if err := LOG_DB.Exec("EXCHANGE TABLES logs AND " + staging).Error; err != nil {
				return fmt.Errorf("exchange ClickHouse log tables: %w", err)
			}
			current = snapshot
		default:
			// 不复用检查后意外出现的同名表。
			if err := checkLock(); err != nil {
				return err
			}
			if err := LOG_DB.Exec(strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS", "CREATE TABLE", 1)).Error; err != nil {
				return fmt.Errorf("create ClickHouse log staging table: %w", err)
			}
			snapshot, err = readClickHouseLogTable(staging)
			if err != nil {
				return err
			}
			if !snapshot.ready() {
				return fmt.Errorf("ClickHouse log staging table %s not ready", staging)
			}
			if err := checkLock(); err != nil {
				return err
			}
			if err := copyClickHouseLogRows(staging, "logs"); err != nil {
				return err
			}
			if err := snapshot.requireUnchanged(staging); err != nil {
				return err
			}
			if err := current.requireUnchanged("logs"); err != nil {
				return err
			}
			if err := checkLock(); err != nil {
				return err
			}
			if err := LOG_DB.Exec("EXCHANGE TABLES logs AND " + staging).Error; err != nil {
				return fmt.Errorf("exchange ClickHouse log tables: %w", err)
			}
			current = snapshot
		}
	} else if err := verifyClickHouseLogColumns(); err != nil {
		return err
	}

	// 复制前核对交换后的两张表，收敛后立即改名。中断时由下次启动按事件键重放。
	if err := current.requireUnchanged("logs"); err != nil {
		return err
	}
	if err := old.requireUnchanged(staging); err != nil {
		return err
	}
	if adopting {
		// 停写后的增量补齐与事件键覆盖校验已在 EXCHANGE 前、持锁且无写入者时完成；
		// 再次全量复制只会制造物理重复行，因此这里直接保留旧表并结束。
		if err := checkLock(); err != nil {
			return err
		}
		if err := LOG_DB.Exec("RENAME TABLE " + staging + " TO " + backup).Error; err != nil {
			return fmt.Errorf("rename ClickHouse log staging table to %s: %w", backup, err)
		}
		clearClickHouseLogPreparedMarkerComment("logs")
		common.SysLog(common.LogText("log table order upgraded from prepared snapshot; previous table kept as %s", backup))
		return nil
	}
	if recovering {
		if err := syncClickHouseLogTTL(0, checkLock); err != nil {
			return fmt.Errorf("suspend ClickHouse logs TTL during recovery: %w", err)
		}
	}
	if err := reconcileClickHouseLogRows(checkLock); err != nil {
		return err
	}
	if err := checkLock(); err != nil {
		return err
	}
	if err := LOG_DB.Exec("RENAME TABLE " + staging + " TO " + backup).Error; err != nil {
		return fmt.Errorf("rename ClickHouse log staging table to %s: %w", backup, err)
	}
	switch {
	case recovering:
		common.SysLog(common.LogText("recovered ClickHouse log migration, previous table kept as %s", backup))
	case old.Engine == "ReplacingMergeTree":
		common.SysLog(common.LogText("log table order upgraded to include the event key; previous table kept as %s", backup))
	default:
		common.SysLog(common.LogText("log table engine upgraded to ReplacingMergeTree; previous table kept as %s", backup))
	}
	clearClickHouseLogPreparedMarkerComment("logs")
	return nil
}

// Staging uses the fresh-install schema with TTL deferred until after reconciliation.
func replacingLogTableDDL(table string, ttlDays int) (string, error) {
	base := clickHouseLogCreateTableSQL(ttlDays)
	const prefix = "CREATE TABLE IF NOT EXISTS logs ("
	if !strings.Contains(base, prefix) {
		return "", fmt.Errorf("cannot identify logs in ClickHouse table DDL")
	}
	ddl := strings.Replace(base, prefix, "CREATE TABLE IF NOT EXISTS "+table+" (", 1)
	if !strings.Contains(ddl, "ENGINE = ReplacingMergeTree()") {
		return "", fmt.Errorf("log table DDL does not declare ENGINE = ReplacingMergeTree()")
	}
	if !strings.Contains(ddl, clickHouseLogOrderByClause) {
		return "", fmt.Errorf("log table DDL is missing the event key in ORDER BY")
	}
	return ddl, nil
}
