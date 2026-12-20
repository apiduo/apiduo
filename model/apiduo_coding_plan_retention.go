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
		// Do this read outside DELETE to avoid locking subscriptions in InnoDB.
		sub := db.Model(&UserSubscription{}).Select("coding_window_rev").Where("id = " + name + ".user_subscription_id")
		query = query.Select("id, resolved_at AS stamp, CASE WHEN COALESCE(window_rev,0) = 0 OR window_rev <= (?) THEN 0 ELSE 1 END AS blocked", sub)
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
	cutoff := common.GetTimestamp() - olderThanSeconds
	var oldest sql.NullInt64
	err := DB.WithContext(ctx).Model(&CodingPlanGateCompensation{}).
		Where("resolved_at > 0 AND resolved_at < ?", cutoff).
		Select("MIN(resolved_at)").
		Row().Scan(&oldest)
	return oldest.Int64, err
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
