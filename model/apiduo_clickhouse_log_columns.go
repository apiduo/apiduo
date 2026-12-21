package model

import (
	"errors"
	"fmt"
	"strings"
)

func requiredClickHouseLogColumns() []string {
	columns := strings.Split(clickHouseLogColumnList, ",")
	for i, name := range columns {
		columns[i] = strings.Trim(strings.TrimSpace(name), "`")
	}
	return columns
}

func checkClickHouseLogColumns(names []string) error {
	found := make(map[string]bool, len(names))
	for _, name := range names {
		found[name] = true
	}
	var missing []string
	for _, name := range requiredClickHouseLogColumns() {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("clickhouse logs missing required columns: %s", strings.Join(missing, ", "))
	}
	return nil
}

// 非主节点也必须在启动固定列写入器之前确认主节点已完成补列。
func verifyClickHouseLogColumns() error {
	var names []string
	if err := LOG_DB.Raw("SELECT name FROM system.columns WHERE database = currentDatabase() AND table = 'logs'").Scan(&names).Error; err != nil {
		return fmt.Errorf("read clickhouse logs columns: %w", err)
	}
	return checkClickHouseLogColumns(names)
}

func ensureClickHouseLogColumns(checkLock func() error) error {
	if LOG_DB == nil {
		return errors.New("log database is not initialized")
	}
	alters := []string{
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS use_time_ms Int32 DEFAULT 0",
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS coding_subscription_id Int64 DEFAULT 0",
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS coding_seat_id Int64 DEFAULT 0",
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS coding_token_id Int64 DEFAULT 0",
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS coding_origin_request_id String DEFAULT ''",
		"ALTER TABLE logs ADD COLUMN IF NOT EXISTS coding_event_kind Int32 DEFAULT 0",
	}
	for i, stmt := range alters {
		if err := checkLock(); err != nil {
			return err
		}
		if err := LOG_DB.Exec(stmt).Error; err != nil {
			failure := fmt.Errorf("%s: %w", stmt, err)
			if i+1 < len(alters) {
				failure = fmt.Errorf("%w; skipped: %s", failure, strings.Join(alters[i+1:], "; "))
			}
			return errors.Join(failure, verifyClickHouseLogColumns())
		}
	}
	return verifyClickHouseLogColumns()
}
