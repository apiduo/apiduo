package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// SumLogStats aggregates the usage (quota) and the last-minute request/token
// rate for the logs matching filter. It builds the query through the same
// LogFilter.apply as the log list and the export, so every filter narrowing the
// list (user keyword, user ID, request id, type, ...) narrows Usage / RPM / TPM
// the same way instead of leaving the site-wide total on screen.
//
// userId > 0 restricts the aggregation to that user's own logs, mirroring
// GetUserLogs; userId 0 is the administrator view.
//
// Usage only counts consume logs, as it always has: top-up, manage, system,
// error and refund rows never add to it. When the filter itself selects another
// log type the intersection is empty and the stat is zero rather than leaking
// the unfiltered consumption total.
func SumLogStats(filter LogFilter, userId int, contexts ...context.Context) (stat Stat, err error) {
	ctx, cancel := shortLogRead(contexts, logSearchSettings())
	defer cancel()
	tx := LOG_DB.WithContext(ctx).Table(logQueryTable())
	if userId > 0 {
		tx = tx.Where("logs.user_id = ?", userId)
	}
	base, err := filter.apply(tx)
	if err != nil {
		return stat, err
	}
	base = base.Where("logs.type = ?", LogTypeConsume)

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		var windows clickHouseLogWindows
		windows, err = planClickHouseLogWindows(base, filter)
		if err == nil {
			if windows.matched == nil {
				return stat, nil
			}
			err = windows.aggregate("sum(quota)", &stat.Quota)
		}
	} else {
		quotaQuery := base.Session(&gorm.Session{})
		err = quotaQuery.Select("COALESCE(sum(logs.quota), 0) quota").Scan(&stat).Error
	}
	if err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}

	// Only the last 60 seconds count towards rpm/tpm.
	rateQuery := base.Session(&gorm.Session{}).
		Where("logs.created_at >= ?", time.Now().Add(-60*time.Second).Unix())
	var rateStat struct {
		Rpm int
		Tpm int
	}
	if err := rateQuery.Select("count(*) rpm, COALESCE(sum(logs.prompt_tokens), 0) + COALESCE(sum(logs.completion_tokens), 0) tpm").Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, nil
}
