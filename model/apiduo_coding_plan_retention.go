package model

import (
	"context"
	"database/sql"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	CodingGateRetentionSeconds  = 3600
	SubscriptionPreConsumeBatch = 1000
)

// A cursor is only a scheduling hint. Revisit skipped rows on the next sweep.
type retentionCursor struct {
	Stamp, Id int64
}

func (c retentionCursor) page(q *gorm.DB, stamp string, limit int) *gorm.DB {
	if c.Stamp != 0 || c.Id != 0 {
		q = q.Where(stamp+" >= ? AND ("+stamp+" > ? OR id > ?)", c.Stamp, c.Stamp, c.Id)
	}
	return q.Order(stamp + ", id").Limit(limit)
}

type cleanupScan struct {
	mu        sync.Mutex
	cursor    retentionCursor
	db        *gorm.DB
	retention int64
}

var gateCleanup, preConsumeCleanup cleanupScan

func PruneCodingPlanGateCompensations(olderThanSeconds int64, limit int) (int64, error) {
	n, _, err := PruneCodingPlanGateBatch(olderThanSeconds, limit)
	return n, err
}

func PruneCodingPlanGateBatch(olderThanSeconds int64, limit int) (int64, bool, error) {
	return PruneCodingPlanGateBatchContext(context.Background(), olderThanSeconds, limit)
}

func PruneCodingPlanGateBatchContext(ctx context.Context, olderThanSeconds int64, limit int) (int64, bool, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = CodingGateRetentionSeconds
	}
	if limit <= 0 {
		limit = 500
	}
	result, full := gateCleanup.prune(DB.WithContext(ctx), &CodingPlanGateCompensation{}, "resolved_at", olderThanSeconds, min(limit, 4000), common.GetTimestamp()-olderThanSeconds)
	return result.RowsAffected, full, result.Error
}

func PruneSubscriptionPreConsumeBatch() (int64, bool, error) {
	return PruneSubscriptionPreConsumeBatchContext(context.Background())
}

func PruneSubscriptionPreConsumeBatchContext(ctx context.Context) (int64, bool, error) {
	const retention = 7 * 86400
	now, err := codingMaintenanceTime(DB.WithContext(ctx))
	if err != nil {
		return 0, false, err
	}
	result, full := preConsumeCleanup.prune(DB.WithContext(ctx), &SubscriptionPreConsumeRecord{}, "updated_at", retention, SubscriptionPreConsumeBatch, now-retention)
	return result.RowsAffected, full, result.Error
}

// A full page can contain only protected rows. Advance past them and signal
// more work even when DELETE affected zero rows.
func (s *cleanupScan) prune(db *gorm.DB, table any, stamp string, retention int64, limit int, cutoff int64) (*gorm.DB, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if DB != s.db || retention != s.retention {
		s.db, s.retention, s.cursor = DB, retention, retentionCursor{}
	}
	aged := db.Model(table).Where(stamp+" < ?", cutoff)
	if stamp == "resolved_at" {
		aged = aged.Where("resolved_at > 0")
	}
	query := aged.Session(&gorm.Session{})
	if stamp == "resolved_at" {
		name := db.NamingStrategy.TableName("CodingPlanGateCompensation")
		if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			// InnoDB's time index includes the PK. Avoid skip scan + filesort on (sid,resolved_at).
			query = query.Table(name + " FORCE INDEX (" + db.NamingStrategy.IndexName(name, "resolved_at") + ")")
		}
		// Revisions are immutable and the subscription revision only advances.
		// Orphan rows whose subscription was hard-deleted have no future window to protect and must not be kept forever.
		subA := codingGateSubscriptionRevSubquery(db, name)
		subB := codingGateSubscriptionRevSubquery(db, name)
		query = query.Select("id, resolved_at AS stamp, CASE WHEN COALESCE(window_rev,0) = 0 OR (?) IS NULL OR window_rev <= (?) THEN 0 ELSE 1 END AS blocked", subA, subB)
	} else {
		query = query.Select("id, updated_at AS stamp")
	}
	var page []struct {
		Id, Stamp int64
		Blocked   bool
	}
	res := s.cursor.page(query, stamp, limit).Find(&page)
	if res.Error != nil {
		return res, false
	}
	next := retentionCursor{}
	full := len(page) == limit
	if full {
		last := page[len(page)-1]
		next = retentionCursor{last.Stamp, last.Id}
	}
	ids := make([]int64, 0, len(page))
	for _, r := range page {
		if !r.Blocked {
			ids = append(ids, r.Id)
		}
	}
	if len(ids) == 0 {
		s.cursor = next
		res.RowsAffected = 0
		return res, full
	}
	q := aged.Where("id IN ?", ids)
	if stamp == "updated_at" {
		pre := db.NamingStrategy.TableName("SubscriptionPreConsumeRecord")
		// Scalar lookup on the unique request id avoids a PostgreSQL anti-join
		// scanning the whole reservation history for every page.
		open := db.Model(&CodingPlanReservation{}).Select("1").Where("request_id = "+pre+".request_id").
			Where("status IS NULL OR status NOT IN ? OR settlement_pending = ? OR execution_state = ? OR updated_at >= ? OR settled_at >= ?", []string{CodingReservationStatusSettled, CodingReservationStatusRefunded}, true, codingExecutionUncertain, cutoff, cutoff)
		q = q.Where("status IN ?", []string{"consumed", "refunded"}).Where("(?) IS NULL", open)
	}
	// Recheck age and state after concurrent reopens or refreshes.
	result := q.Delete(table)
	if result.Error == nil {
		s.cursor = next
	}
	return result, full
}

// CodingPlanGateCompensationCleanupWatermark 查最早过期确认时间，不做全表计数。
func CodingPlanGateCompensationCleanupWatermark(olderThanSeconds int64) (int64, error) {
	return CodingPlanGateCompensationCleanupWatermarkContext(context.Background(), olderThanSeconds)
}

func CodingPlanGateCompensationCleanupWatermarkContext(ctx context.Context, olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = CodingGateRetentionSeconds
	}
	db := DB.WithContext(ctx)
	name := db.NamingStrategy.TableName("CodingPlanGateCompensation")
	subA := codingGateSubscriptionRevSubquery(db, name)
	subB := codingGateSubscriptionRevSubquery(db, name)
	cutoff := common.GetTimestamp() - olderThanSeconds
	q := db.Model(&CodingPlanGateCompensation{}).
		Where("resolved_at > 0 AND resolved_at < ?", cutoff).
		Where("COALESCE(window_rev,0) = 0 OR (?) IS NULL OR window_rev <= (?)", subA, subB)
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		q = q.Table(name + " FORCE INDEX (" + db.NamingStrategy.IndexName(name, "resolved_at") + ")")
	}
	var oldest sql.NullInt64
	err := q.Select("MIN(resolved_at)").Row().Scan(&oldest)
	return oldest.Int64, err
}

func codingGateSubscriptionRevSubquery(db *gorm.DB, tableName string) *gorm.DB {
	return db.Session(&gorm.Session{NewDB: true}).Model(&UserSubscription{}).
		Select("coding_window_rev").
		Where("id = " + tableName + ".user_subscription_id")
}

// PruneOrphanCodingPlanGateCompensations removes unresolved compensation rows whose subscription no
// longer exists once they exceed graceSeconds. Only orphan rows are eligible: rows belonging to a live
// subscription are never deleted by this sweeper, preserving admission safety invariants.
func PruneOrphanCodingPlanGateCompensations(graceSeconds int64, limit int) (int64, error) {
	return PruneOrphanCodingPlanGateCompensationsContext(context.Background(), graceSeconds, limit)
}

func PruneOrphanCodingPlanGateCompensationsContext(ctx context.Context, graceSeconds int64, limit int) (int64, error) {
	if graceSeconds <= 0 {
		graceSeconds = 300
	}
	if limit <= 0 {
		limit = 500
	}
	db := DB.WithContext(ctx)
	table := db.NamingStrategy.TableName("CodingPlanGateCompensation")
	cutoff := common.GetTimestamp() - graceSeconds
	q := db.Model(&CodingPlanGateCompensation{}).
		Where("resolved_at = 0 AND created_at < ?", cutoff).
		Where("NOT EXISTS (?)", db.Session(&gorm.Session{NewDB: true}).Table(db.NamingStrategy.TableName("UserSubscription")+" AS s").Select("1").Where("s.id = "+table+".user_subscription_id"))
	var ids []int64
	if err := q.Order("id").Limit(min(limit, 2000)).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	// Recheck unresolved state in DELETE so concurrent recovery settling a row is never clobbered.
	res := db.Where("id IN ? AND resolved_at = 0", ids).Delete(&CodingPlanGateCompensation{})
	return res.RowsAffected, res.Error
}

func PruneAuditOutbox(olderThanSeconds int64, limit int) (int64, error) {
	return PruneAuditOutboxContext(context.Background(), olderThanSeconds, limit)
}

func PruneAuditOutboxContext(ctx context.Context, olderThanSeconds int64, limit int) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	if limit <= 0 {
		limit = 500
	}
	cutoff := common.GetTimestamp() - olderThanSeconds
	table := &AuditOutbox{}
	const completed = "delivered_at > 0 AND delivered_at < ?"
	// MySQL 删除同表记录需要额外一层派生表。
	db := DB.WithContext(ctx)
	ids := db.Model(table).Select("id").Where(completed, cutoff).Order("id").Limit(limit)
	victims := db.Table("(?) AS victims", ids).Select("id")
	result := db.Where("id IN (?)", victims).Where(completed, cutoff).Delete(table)
	return result.RowsAffected, result.Error
}
