package model

import "github.com/QuantumNous/new-api/common"

func PruneCodingPlanGateCompensations(olderThanSeconds int64, limit int) (int64, error) {
	return pruneCompletedRows(&CodingPlanGateCompensation{}, "resolved_at > 0 AND resolved_at < ?", olderThanSeconds, limit)
}

func PruneCodingPlanSeatBudgetAlerts(olderThanSeconds int64, limit int) (int64, error) {
	return pruneCompletedRows(&CodingPlanSeatBudgetAlert{}, "status IN ('sent','skipped','failed') AND updated_at < ?", olderThanSeconds, limit)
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
