package model

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// 在线预迁移（prepare）生成的事件键快照表。finalize 时由带 LOG_SQL_CLICKHOUSE_MIGRATE=true
// 的单实例启动迁移在维护锁内接管：补齐停写前增量、按事件键收敛缺失事件，再原子换表。
const (
	clickHouseLogPreparedStaging      = "logs_prepared_staging"
	clickHouseLogPreparedMarkerPrefix = "apiduo-prepared:v1:"
	// finalize 按 created_at 回补 prepare 校验结束前 overlap 秒内的写入；
	// created_at 早于该窗口、写入时间较晚的事件由事件键反向对账补齐。
	clickHouseLogPreparedDeltaOverlapSeconds = 7200
	// prepare 在线校验允许的缺口：拷贝和校验期间旧表仍在持续写入。
	clickHouseLogPreparedMissingLimit = 50000
	clickHouseLogPreparedRepairBatch  = 1000
	clickHouseLogPreparedRepairRounds = 10
)

type clickHouseLogPreparedMarker struct {
	SourceUUID string
	PreparedAt int64
	VerifiedAt int64
}

type clickHouseLogEventRef struct {
	CreatedAt int64
	RequestID string
	K         uint64
}

// 旧表可能缺少后加的列；拷贝时用默认字面量补齐，避免提前改写线上 logs 表。
var clickHouseLogColumnDefaults = map[string]string{
	"use_time_ms":              "toInt32(0)",
	"coding_subscription_id":   "toInt64(0)",
	"coding_seat_id":           "toInt64(0)",
	"coding_token_id":          "toInt64(0)",
	"coding_origin_request_id": "''",
	"coding_event_kind":        "toInt32(0)",
}

func formatClickHouseLogPreparedMarker(sourceUUID string, preparedAt, verifiedAt int64) string {
	return fmt.Sprintf("%s%s:%d:%d", clickHouseLogPreparedMarkerPrefix, sourceUUID, preparedAt, verifiedAt)
}

func parseClickHouseLogPreparedMarker(comment string) (clickHouseLogPreparedMarker, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(comment), clickHouseLogPreparedMarkerPrefix)
	if !ok {
		return clickHouseLogPreparedMarker{}, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 || parts[0] == "" {
		return clickHouseLogPreparedMarker{}, false
	}
	preparedAt, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || preparedAt <= 0 {
		return clickHouseLogPreparedMarker{}, false
	}
	verifiedAt, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || verifiedAt <= 0 {
		return clickHouseLogPreparedMarker{}, false
	}
	return clickHouseLogPreparedMarker{SourceUUID: parts[0], PreparedAt: preparedAt, VerifiedAt: verifiedAt}, true
}

func clickHouseLogTableComment(name string) (string, error) {
	var comment string
	err := LOG_DB.Raw("SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = ?", name).Row().Scan(&comment)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read ClickHouse %s comment: %w", name, err)
	}
	return comment, nil
}

func setClickHouseLogTableComment(name, comment string) error {
	escaped := strings.ReplaceAll(comment, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	return LOG_DB.Exec("ALTER TABLE " + name + " MODIFY COMMENT '" + escaped + "'").Error
}

func clearClickHouseLogPreparedMarkerComment(name string) {
	comment, err := clickHouseLogTableComment(name)
	if err != nil || !strings.HasPrefix(comment, clickHouseLogPreparedMarkerPrefix) {
		return
	}
	if err := setClickHouseLogTableComment(name, ""); err != nil {
		common.SysError(common.LogText("failed to clear ClickHouse %s prepared marker comment: %s", name, err.Error()))
	}
}

func clickHouseLogTableTTLDays(name string) (int, error) {
	var engine string
	err := LOG_DB.Raw("SELECT engine_full FROM system.tables WHERE database = currentDatabase() AND name = ?", name).Row().Scan(&engine)
	if err != nil {
		return 0, fmt.Errorf("read ClickHouse %s TTL: %w", name, err)
	}
	return logTTLDaysFromEngine(engine)
}

func readClickHouseLogPreparedMarker(tableName, sourceUUID string) (clickHouseLogPreparedMarker, bool, error) {
	comment, err := clickHouseLogTableComment(tableName)
	if err != nil {
		return clickHouseLogPreparedMarker{}, false, err
	}
	marker, ok := parseClickHouseLogPreparedMarker(comment)
	if !ok || marker.SourceUUID != sourceUUID {
		return clickHouseLogPreparedMarker{}, false, nil
	}
	return marker, true, nil
}

// 已准备的快照必须就是目标结构（事件键排序、26 列、无 TTL），否则拒绝复用。
func validateClickHouseLogPreparedTable(name string) (clickHouseLogTable, error) {
	table, err := readClickHouseLogTable(name)
	if err != nil {
		return table, err
	}
	if !table.ready() {
		return table, fmt.Errorf("ClickHouse table %s is not a prepared event-key snapshot: engine=%q sorting_key=%q", name, table.Engine, table.SortingKey)
	}
	columns, err := clickHouseTableColumns(name)
	if err != nil {
		return table, err
	}
	if err := checkClickHouseLogColumns(columns); err != nil {
		return table, fmt.Errorf("ClickHouse prepared snapshot %s: %w", name, err)
	}
	ttlDays, err := clickHouseLogTableTTLDays(name)
	if err != nil {
		return table, err
	}
	if ttlDays != 0 {
		return table, fmt.Errorf("ClickHouse prepared snapshot %s has a TTL of %d days, refusing to reuse it", name, ttlDays)
	}
	return table, nil
}

// 固定 26 列写入目标表；源表缺失的后加列用默认字面量补齐。
func clickHouseLogCopySelectList(sourceColumns []string) (string, error) {
	present := make(map[string]bool, len(sourceColumns))
	for _, name := range sourceColumns {
		present[name] = true
	}
	targets := requiredClickHouseLogColumns()
	expressions := make([]string, len(targets))
	for i, name := range targets {
		if present[name] {
			expressions[i] = "`" + name + "`"
			continue
		}
		literal, ok := clickHouseLogColumnDefaults[name]
		if !ok {
			return "", fmt.Errorf("ClickHouse logs source is missing required column %s", name)
		}
		expressions[i] = literal
	}
	return strings.Join(expressions, ", "), nil
}

func copyClickHouseLogRowsProjected(dst, src, selectList string, since int64) error {
	statement := "INSERT INTO " + dst + " (" + clickHouseLogColumnList + ") SELECT " + selectList + " FROM " + src
	if since > 0 {
		if err := LOG_DB.Exec(statement+" WHERE created_at >= ?"+clickHouseLogDecisionSettings, since).Error; err != nil {
			return fmt.Errorf("copy ClickHouse logs from %s to %s: %w", src, dst, err)
		}
		return nil
	}
	if err := LOG_DB.Exec(statement + clickHouseLogDecisionSettings).Error; err != nil {
		return fmt.Errorf("copy ClickHouse logs from %s to %s: %w", src, dst, err)
	}
	return nil
}

func fetchClickHouseLogMissingEvents(dst, src string, limit int) ([]clickHouseLogEventRef, error) {
	var missing []clickHouseLogEventRef
	query := clickHouseLogMissingEventsSQL(dst, src) + fmt.Sprintf(" LIMIT %d", limit) + clickHouseLogDecisionSettings
	if err := LOG_DB.Raw(query).Scan(&missing).Error; err != nil {
		return nil, fmt.Errorf("check missing ClickHouse log events: %w", err)
	}
	return missing, nil
}

func repairClickHouseLogEvents(dst, src string, missing []clickHouseLogEventRef) error {
	keys := make([][]any, len(missing))
	for i, event := range missing {
		keys[i] = []any{event.CreatedAt, event.RequestID, event.K}
	}
	statement := "INSERT INTO " + dst + " (" + clickHouseLogColumnList + ") SELECT " + clickHouseLogColumnList +
		" FROM " + src + " WHERE (" + clickHouseLogSortingKey + ") IN ? LIMIT 1 BY " +
		clickHouseLogSortingKey + clickHouseLogDecisionSettings
	if err := LOG_DB.Exec(statement, keys).Error; err != nil {
		return fmt.Errorf("repair missing ClickHouse log events: %w", err)
	}
	return nil
}

// 在停写后的锁内证明 src 的每个事件都存在于 dst（src \ dst 为空）。
func verifyPreparedClickHouseLogCoverage(dst, src string, checkLock func() error) error {
	for round := 1; ; round++ {
		if err := checkLock(); err != nil {
			return err
		}
		missing, err := fetchClickHouseLogMissingEvents(dst, src, clickHouseLogPreparedRepairBatch)
		if err != nil {
			return err
		}
		if len(missing) == 0 {
			return nil
		}
		if round >= clickHouseLogPreparedRepairRounds {
			return fmt.Errorf("ClickHouse log migration did not converge: at least %d events missing, retaining %s", len(missing), clickHouseLogStaging)
		}
		time.Sleep(150 * time.Millisecond)
		if err := checkLock(); err != nil {
			return err
		}
		if err := repairClickHouseLogEvents(dst, src, missing); err != nil {
			return err
		}
	}
}

// finalize 阶段的增量补齐：先按 created_at 补 prepare 校验结束后正常写入的尾部，
// 再按事件键收敛缺失事件（覆盖 created_at 早于水位、写入较晚的任务结算日志）。
func catchUpPreparedClickHouseLogRows(dst string, marker clickHouseLogPreparedMarker, checkLock func() error) error {
	columns, err := clickHouseTableColumns("logs")
	if err != nil {
		return err
	}
	selectList, err := clickHouseLogCopySelectList(columns)
	if err != nil {
		return err
	}
	since := marker.VerifiedAt - clickHouseLogPreparedDeltaOverlapSeconds
	if since < 0 {
		since = 0
	}
	if err := copyClickHouseLogRowsProjected(dst, "logs", selectList, since); err != nil {
		return err
	}
	return verifyPreparedClickHouseLogCoverage(dst, "logs", checkLock)
}

// PrepareClickHouseLogMigration 在线上服务继续写入旧 logs 表时，按新排序键把现有日志
// 拷贝到影子表 logs_prepared_staging，并记录来源 UUID 与校验时间。它不修改 logs、
// 不切换流量；finalize 仍由带 LOG_SQL_CLICKHOUSE_MIGRATE=true 的单实例启动完成。
func PrepareClickHouseLogMigration(progress func(string)) error {
	return withClickHouseLogMigrationLock(func(checkLock func() error) error {
		return prepareClickHouseLogMigrationLocked(checkLock, progress)
	})
}

func prepareClickHouseLogMigrationLocked(checkLock func() error, progress func(string)) error {
	report := func(format string, args ...any) {
		if progress != nil {
			progress(fmt.Sprintf(format, args...))
		}
	}
	if err := verifyClickHouseLogSessionFilters(); err != nil {
		return err
	}
	ttlDays, err := clickHouseLogTTLDays()
	if err != nil {
		return err
	}
	if err := checkClickHouseLogMigrationTTLPolicy(ttlDays); err != nil {
		return err
	}
	exists, err := clickHouseLogTableExists("logs")
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("ClickHouse logs table is missing; start the gateway once to bootstrap it before preparing a migration")
	}
	current, err := readClickHouseLogTable("logs")
	if err != nil {
		return err
	}
	if current.ready() {
		report("ClickHouse logs already uses the event-key schema; nothing to prepare")
		return nil
	}
	backup, err := current.backupName()
	if err != nil {
		return err
	}
	if exists, err := clickHouseLogTableExists(backup); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("ClickHouse log backup %s already exists, refusing to prepare", backup)
	}
	if exists, err := clickHouseLogTableExists(clickHouseLogStaging); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("ClickHouse staging table %s exists, refusing to prepare during a migration or recovery", clickHouseLogStaging)
	}
	if err := requireClickHouseLogExchangeSupport(); err != nil {
		return err
	}
	// 补齐后加列（常量默认值，元数据操作）。旧版读写命名列不受影响，且让新旧两表
	// 的事件键哈希在同一列集上可比较；原迁移路径也是在拷贝前执行同样的补列。
	if err := ensureClickHouseLogColumns(checkLock); err != nil {
		return fmt.Errorf("clickhouse log column migration failed: %w", err)
	}
	if exists, err := clickHouseLogTableExists(clickHouseLogPreparedStaging); err != nil {
		return err
	} else if exists {
		if _, err := validateClickHouseLogPreparedTable(clickHouseLogPreparedStaging); err != nil {
			return err
		}
		marker, ok, err := readClickHouseLogPreparedMarker(clickHouseLogPreparedStaging, current.UUID)
		if err != nil {
			return err
		}
		if ok {
			report("prepared snapshot %s is already complete (source uuid %s, verified_at=%d); nothing to do", clickHouseLogPreparedStaging, marker.SourceUUID, marker.VerifiedAt)
			return nil
		}
		if err := checkLock(); err != nil {
			return err
		}
		report("dropping incomplete prepared snapshot %s", clickHouseLogPreparedStaging)
		if err := LOG_DB.Exec("DROP TABLE " + clickHouseLogPreparedStaging).Error; err != nil {
			return fmt.Errorf("drop incomplete ClickHouse prepared snapshot: %w", err)
		}
	}
	ddl, err := replacingLogTableDDL(clickHouseLogPreparedStaging, 0)
	if err != nil {
		return err
	}
	if err := checkLock(); err != nil {
		return err
	}
	if err := LOG_DB.Exec(strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS", "CREATE TABLE", 1)).Error; err != nil {
		return fmt.Errorf("create ClickHouse prepared snapshot: %w", err)
	}
	if _, err := validateClickHouseLogPreparedTable(clickHouseLogPreparedStaging); err != nil {
		return err
	}
	sourceColumns, err := clickHouseTableColumns("logs")
	if err != nil {
		return err
	}
	selectList, err := clickHouseLogCopySelectList(sourceColumns)
	if err != nil {
		return err
	}
	preparedAt := time.Now().Unix()
	report("copying ClickHouse logs into %s (source uuid %s)", clickHouseLogPreparedStaging, current.UUID)
	start := time.Now()
	if err := copyClickHouseLogRowsProjected(clickHouseLogPreparedStaging, "logs", selectList, 0); err != nil {
		return err
	}
	report("copied in %s; verifying event coverage", time.Since(start).Round(time.Second))
	if err := checkLock(); err != nil {
		return err
	}
	missing, err := clickHouseLogEventsMissing(clickHouseLogPreparedStaging, "logs")
	if err != nil {
		return err
	}
	if missing > clickHouseLogPreparedMissingLimit {
		return fmt.Errorf("prepared snapshot %s is missing %d events (limit %d); rerun prepare", clickHouseLogPreparedStaging, missing, clickHouseLogPreparedMissingLimit)
	}
	if err := current.requireUnchanged("logs"); err != nil {
		return err
	}
	if _, err := validateClickHouseLogPreparedTable(clickHouseLogPreparedStaging); err != nil {
		return err
	}
	verifiedAt := time.Now().Unix()
	marker := formatClickHouseLogPreparedMarker(current.UUID, preparedAt, verifiedAt)
	if err := checkLock(); err != nil {
		return err
	}
	if err := setClickHouseLogTableComment(clickHouseLogPreparedStaging, marker); err != nil {
		return fmt.Errorf("mark ClickHouse prepared snapshot ready: %w", err)
	}
	report("prepared snapshot ready: missing=%d events will be reconciled at finalize; verified_at=%d", missing, verifiedAt)
	return nil
}

// DescribeClickHouseLogMigrationStatus 供 `log-migrate status` 与预演脚本只读查询。
func DescribeClickHouseLogMigrationStatus() (string, error) {
	var b strings.Builder
	for _, name := range []string{"logs", clickHouseLogStaging, clickHouseLogPreparedStaging, clickHouseLogEngineBackup, clickHouseLogOrderBackup} {
		exists, err := clickHouseLogTableExists(name)
		if err != nil {
			return "", err
		}
		if !exists {
			fmt.Fprintf(&b, "%s: missing\n", name)
			continue
		}
		table, _, err := lookupClickHouseLogTable(name)
		if err != nil {
			return "", err
		}
		var rows, bytes uint64
		if err := LOG_DB.Raw("SELECT COALESCE(sum(rows), 0), COALESCE(sum(bytes_on_disk), 0) FROM system.parts WHERE database = currentDatabase() AND table = ? AND active", name).Row().Scan(&rows, &bytes); err != nil {
			return "", fmt.Errorf("read ClickHouse %s size: %w", name, err)
		}
		ttlDays, err := clickHouseLogTableTTLDays(name)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s: engine=%s ready=%t uuid=%s rows=%d bytes=%d ttl_days=%d\n", name, table.Engine, table.ready(), table.UUID, rows, bytes, ttlDays)
		if name == "logs" || name == clickHouseLogPreparedStaging {
			comment, err := clickHouseLogTableComment(name)
			if err != nil {
				return "", err
			}
			if comment != "" {
				fmt.Fprintf(&b, "  comment: %s\n", comment)
			}
		}
	}
	return b.String(), nil
}
