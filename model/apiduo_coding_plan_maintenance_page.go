package model

import (
	"context"
	"sync"
	"sync/atomic"

	"gorm.io/gorm"
)

// Freeze the primary-key ceiling until wraparound. Serialize only page
// selection, never settlement, external calls or a rebuild.
type CodingMaintenanceCursor struct {
	atomic.Int64
	mu      sync.Mutex
	db      *gorm.DB
	through int64
}

func nextCodingPage[T any](ctx context.Context, cursor *CodingMaintenanceCursor, table any, limit int, read func(*gorm.DB, *[]T) error, id func(T) int64) ([]T, error) {
	if limit <= 0 {
		limit = 50
	}
	cursor.mu.Lock()
	defer cursor.mu.Unlock()
	start := cursor.Load()
	if cursor.db != DB {
		start = 0
	}
	for {
		if start == 0 {
			if err := DB.WithContext(ctx).Model(table).Select("COALESCE(MAX(id),0)").Scan(&cursor.through).Error; err != nil {
				return nil, err
			}
			cursor.db = DB
		}
		var rows []T
		q := DB.WithContext(ctx).Model(table).Where("id > ? AND id <= ?", start, cursor.through).Order("id").Limit(limit)
		if err := read(q, &rows); err != nil {
			return nil, err
		}
		if len(rows) == 0 && start > 0 {
			start = 0
			continue
		}
		if len(rows) == limit && id(rows[len(rows)-1]) < cursor.through {
			cursor.Store(id(rows[len(rows)-1]))
		} else {
			cursor.Store(0)
		}
		return rows, nil
	}
}

func (c *CodingMaintenanceCursor) subscriptionIDs(ctx context.Context, filter string, limit int) ([]int, error) {
	return nextCodingPage(ctx, c, &UserSubscription{}, limit, func(q *gorm.DB, ids *[]int) error {
		return q.Where(filter, true).Pluck("id", ids).Error
	}, func(id int) int64 { return int64(id) })
}

func (c *CodingMaintenanceCursor) LedgerSubscriptions(ctx context.Context, limit int) ([]int, error) {
	return c.subscriptionIDs(ctx, "coding_enabled = ?", limit)
}

func (c *CodingMaintenanceCursor) PendingTasks(ctx context.Context, limit int) ([]Task, error) {
	return nextCodingPage(ctx, c, &Task{}, limit, func(q *gorm.DB, tasks *[]Task) error {
		return q.Select("id", "user_id", "task_id", "quota", "private_data", "properties", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").Where("billing_settle_pending = ?", true).Find(tasks).Error
	}, func(t Task) int64 { return t.ID })
}
