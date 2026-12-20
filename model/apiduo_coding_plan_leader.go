package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CodingPlanMaintenanceType = "coding_plan_maintenance"
	CodingPlanMaintenanceTTL  = 90 * time.Second
)

// TaskID 是每个任期唯一的 CAS 标识，同一进程重新当选也不能沿用旧任期。
type CodingPlanMaintenanceLease struct {
	SystemTaskLock
	ExpiresIn int64
}

func codingMaintenanceTime(db *gorm.DB) (int64, error) {
	query := "SELECT UNIX_TIMESTAMP()"
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		query = "SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::bigint"
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		query = "SELECT CAST(strftime('%s','now') AS INTEGER)"
	}
	var now int64
	if err := db.Raw(query).Scan(&now).Error; err != nil {
		return 0, err
	}
	if now <= 0 {
		return 0, errors.New("invalid Coding Plan maintenance clock")
	}
	return now, nil
}

func GetCodingPlanMaintenanceLease(ctx context.Context) (CodingPlanMaintenanceLease, error) {
	var lease CodingPlanMaintenanceLease
	db := DB.WithContext(ctx)
	if err := db.Where("type = ?", CodingPlanMaintenanceType).Limit(1).Find(&lease.SystemTaskLock).Error; err != nil {
		return lease, err
	}
	if lease.TaskID != "" {
		now, err := codingMaintenanceTime(db)
		if err != nil {
			return lease, err
		}
		lease.ExpiresIn = max(0, lease.LockedUntil-now)
	}
	return lease, nil
}

// 只在空表时竞争主键。过期行按旧任期和截止时间条件替换，MySQL 不依赖无变化更新的行数。
func AcquireCodingPlanMaintenanceLease(ctx context.Context, owner string) (lease CodingPlanMaintenanceLease, acquired bool, previous string, err error) {
	if owner == "" {
		return lease, false, "", errors.New("empty Coding Plan maintenance owner")
	}
	current, err := GetCodingPlanMaintenanceLease(ctx)
	if err != nil || current.ExpiresIn > 0 {
		return current, false, "", err
	}
	db := DB.WithContext(ctx)
	now, err := codingMaintenanceTime(db)
	if err != nil {
		return lease, false, "", err
	}
	next := SystemTaskLock{Type: CodingPlanMaintenanceType, TaskID: common.GetUUID(), LockedBy: owner, UpdatedAt: now, LockedUntil: now + int64(CodingPlanMaintenanceTTL/time.Second)}
	if current.Type == "" {
		err = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&next).Error
	} else {
		err = db.Model(&SystemTaskLock{}).Where("type = ? AND task_id = ? AND locked_until = ? AND locked_until <= ?", next.Type, current.TaskID, current.LockedUntil, now).
			UpdateColumns(map[string]any{"task_id": next.TaskID, "locked_by": owner, "locked_until": next.LockedUntil, "updated_at": now}).Error
	}
	if err != nil {
		return lease, false, "", err
	}
	lease, err = GetCodingPlanMaintenanceLease(ctx)
	acquired = err == nil && lease.TaskID == next.TaskID && lease.ExpiresIn > 0
	if acquired {
		previous = current.LockedBy
	}
	return
}

func (lease *CodingPlanMaintenanceLease) Renew(ctx context.Context) error {
	var renewed int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lock SystemTaskLock
		if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ?", CodingPlanMaintenanceType, lease.TaskID, lease.LockedBy).Limit(1).Find(&lock).Error; err != nil {
			return err
		}
		now, err := codingMaintenanceTime(tx)
		if err != nil {
			return err
		}
		if lock.LockedUntil <= now {
			return ErrSystemTaskLockLost
		}
		renewed = now
		return tx.Model(&lock).Where("task_id = ? AND locked_by = ?", lease.TaskID, lease.LockedBy).
			UpdateColumns(map[string]any{"locked_until": now + int64(CodingPlanMaintenanceTTL/time.Second), "updated_at": now}).Error
	})
	if err == nil {
		lease.UpdatedAt = renewed
		lease.ExpiresIn = int64(CodingPlanMaintenanceTTL / time.Second)
		lease.LockedUntil = renewed + lease.ExpiresIn
	}
	return err
}

func (lease CodingPlanMaintenanceLease) Release(ctx context.Context) error {
	q := DB.WithContext(ctx).Where("type = ? AND task_id = ? AND locked_by = ?", CodingPlanMaintenanceType, lease.TaskID, lease.LockedBy).Delete(&SystemTaskLock{})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		return ErrSystemTaskLockLost
	}
	return nil
}

// An empty epoch advertises Redis on cold start but never authorizes admission.
// The bootstrap owner alone replaces it with a usable epoch.
func RegisterCodingPlanRedis(ctx context.Context) error {
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&CodingPlanGateEpoch{Id: 1}).Error
}

func CodingPlanRedisRegistered(ctx context.Context) (bool, error) {
	q := DB.WithContext(ctx).Where("id = ?", 1).Limit(1).Find(&CodingPlanGateEpoch{})
	return q.RowsAffected > 0, q.Error
}

func CodingPlanGateReady(ctx context.Context) (bool, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return false, err
	}
	return codingGateEpochMatchesTx(DB.WithContext(ctx))
}
