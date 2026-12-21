package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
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

type clickHouseLogTable struct {
	Engine     string
	SortingKey string
}

func (table clickHouseLogTable) ready() bool {
	return table.Engine == "ReplacingMergeTree" &&
		strings.Join(strings.Fields(table.SortingKey), "") == strings.Join(strings.Fields(clickHouseLogSortingKey), "")
}

func clickHouseLogTableExists(name string) (bool, error) {
	switch name {
	case "logs", clickHouseLogStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup:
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

func checkClickHouseLogBootstrapState() error {
	if exists, err := clickHouseLogTableExists("logs"); err != nil || exists {
		return err
	}
	// 旧版多表 RENAME 可能只完成了第一步，不能用空表掩盖待恢复的数据。
	for _, name := range []string{clickHouseLogStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup} {
		exists, err := clickHouseLogTableExists(name)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("ClickHouse logs missing but %s exists, refusing to create an empty table; manual recovery required", name)
		}
	}
	// 新建的 MergeTree 也要交换成 ReplacingMergeTree，建表前先检查。
	return requireClickHouseLogExchangeSupport()
}

func readClickHouseLogTable(name string) (clickHouseLogTable, error) {
	var table clickHouseLogTable
	exists, err := clickHouseLogTableExists(name)
	if err != nil {
		return table, err
	}
	if !exists {
		return table, fmt.Errorf("ClickHouse table %s missing", name)
	}
	err = LOG_DB.Raw("SELECT engine, sorting_key FROM system.tables WHERE database = currentDatabase() AND name = ?", name).
		Row().Scan(&table.Engine, &table.SortingKey)
	if err != nil {
		return table, fmt.Errorf("read ClickHouse table %s metadata: %w", name, err)
	}
	return table, nil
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

// 旧表补列顺序可能不同。显式关闭会话 FINAL，防止旧键先折叠掉同秒的不同事件。
func copyClickHouseLogRows(dst, src string) error {
	statement := "INSERT INTO " + dst + " (" + clickHouseLogColumnList + ") SELECT " +
		clickHouseLogColumnList + " FROM " + src + " SETTINGS final = 0"
	if err := LOG_DB.Exec(statement).Error; err != nil {
		return fmt.Errorf("copy ClickHouse logs from %s to %s: %w", src, dst, err)
	}
	return nil
}

// upgradeClickHouseLogEngine 要求只有一个迁移者，且所有写入者均已停止并排空待发送日志。
// EXCHANGE 只原子交换表名，不能替代跨实例的停写和迁移互斥。
func upgradeClickHouseLogEngine(ttlDays int) error {
	const staging = clickHouseLogStaging
	current, err := readClickHouseLogTable("logs")
	if err != nil {
		return err
	}
	hasStaging, err := clickHouseLogTableExists(staging)
	if err != nil {
		return err
	}
	recovering := current.ready()
	if recovering && !hasStaging {
		return verifyClickHouseLogColumns()
	}
	old := current
	if recovering {
		old, err = readClickHouseLogTable(staging)
		if err != nil {
			return err
		}
	}
	backup, err := old.backupName()
	if err != nil {
		// 旧部署可能用只读视图暴露 logs，保留原有的补列失败及缺列诊断。
		if !recovering && current.Engine == "View" {
			if columnErr := ensureClickHouseLogColumns(); columnErr != nil {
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
		if err := ensureClickHouseLogColumns(); err != nil {
			return fmt.Errorf("clickhouse log column migration failed: %w", err)
		}
		ddl, err := replacingLogTableDDL(staging, ttlDays)
		if err != nil {
			return err
		}
		// 交换前崩溃时，完整旧表仍叫 logs，可从头构建快照。
		if hasStaging {
			if err := LOG_DB.Exec("DROP TABLE IF EXISTS " + staging).Error; err != nil {
				return fmt.Errorf("drop incomplete ClickHouse log snapshot: %w", err)
			}
		}
		if err := LOG_DB.Exec(ddl).Error; err != nil {
			return fmt.Errorf("create ClickHouse log staging table: %w", err)
		}
		if err := copyClickHouseLogRows(staging, "logs"); err != nil {
			return err
		}
		if err := LOG_DB.Exec("EXCHANGE TABLES logs AND " + staging).Error; err != nil {
			return fmt.Errorf("exchange ClickHouse log tables: %w", err)
		}
	} else if err := verifyClickHouseLogColumns(); err != nil {
		return err
	}

	// 补齐交换后遗留在旧表的事件；若在改名前崩溃，下次仍从这里重放，由事件键去重。
	if err := copyClickHouseLogRows("logs", staging); err != nil {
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
	return nil
}

// replacingLogTableDDL derives the replacement DDL from the upstream builder so
// a column added there reaches the migration automatically. It fails loudly
// rather than returning a MergeTree statement if the upstream engine line ever
// changes shape.
func replacingLogTableDDL(table string, ttlDays int) (string, error) {
	base := clickHouseLogCreateTableSQL(ttlDays)
	ddl := strings.Replace(base, "CREATE TABLE IF NOT EXISTS logs", "CREATE TABLE IF NOT EXISTS "+table, 1)
	ddl = strings.Replace(ddl, "ENGINE = MergeTree()", "ENGINE = ReplacingMergeTree()", 1)
	if !strings.Contains(ddl, "ReplacingMergeTree") {
		return "", fmt.Errorf("log table DDL does not declare ENGINE = MergeTree(); cannot derive the replacing engine")
	}
	if !strings.Contains(ddl, clickHouseLogOrderByClause) {
		return "", fmt.Errorf("log table DDL is missing the event key in ORDER BY")
	}
	return ddl, nil
}
