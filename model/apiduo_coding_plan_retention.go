package model

import (
	"database/sql"

	"github.com/QuantumNous/new-api/common"
)

func PruneCodingPlanGateCompensations(olderThanSeconds int64, limit int) (int64, error) {
	return pruneCompletedRows(&CodingPlanGateCompensation{}, "resolved_at > 0 AND resolved_at < ?", olderThanSeconds, limit)
}

// CodingPlanGateCompensationCleanupWatermark 返回最早一条可清理补偿的 resolved_at；
// 没有可清理记录时返回 0。只查索引上的 MIN，不统计行数，积压很大时也不会扫全表。
func CodingPlanGateCompensationCleanupWatermark(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	cutoff := common.GetTimestamp() - olderThanSeconds
	var oldest sql.NullInt64
	err := DB.Model(&CodingPlanGateCompensation{}).
		Where("resolved_at > 0 AND resolved_at < ?", cutoff).
		Select("MIN(resolved_at)").
		Row().Scan(&oldest)
	return oldest.Int64, err
}

func PruneAuditOutbox(olderThanSeconds int64, limit int) (int64, error) {
	return pruneCompletedRows(&AuditOutbox{}, "delivered_at > 0 AND delivered_at < ?", olderThanSeconds, limit)
}

func pruneCompletedRows(table any, completed string, olderThanSeconds int64, limit int) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	if limit <= 0 {
		limit = 500
	}
	cutoff := common.GetTimestamp() - olderThanSeconds
	// MySQL 删除同表记录需要额外一层派生表。外层复核，避免误删重新打开的补偿。
	ids := DB.Model(table).Select("id").Where(completed, cutoff).Order("id").Limit(limit)
	victims := DB.Table("(?) AS victims", ids).Select("id")
	result := DB.Where("id IN (?)", victims).Where(completed, cutoff).Delete(table)
	return result.RowsAffected, result.Error
}
