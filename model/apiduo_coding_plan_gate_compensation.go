package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	gateReleaseAll         = "release_all"
	gateReleaseConcurrency = "release_concurrency"
	gateSetWindow          = "set_window"
)

type CodingPlanGateCompensation struct {
	Id                 int64  `gorm:"primaryKey"`
	EventKey           string `gorm:"type:varchar(160);not null;uniqueIndex"`
	UserSubscriptionId int    `gorm:"index"`
	SeatId             int
	RequestId          string `gorm:"type:varchar(128);index"`
	Kind               string `gorm:"type:varchar(32)"`
	TargetQuota        int64
	ResolvedAt         int64 `gorm:"index"`
	Attempts           int
	NextRetryAt        int64 `gorm:"index"`
	ClaimUntil         int64
	LastError          string `gorm:"type:varchar(255)"`
	CreatedAt          int64
	UpdatedAt          int64
}

func EnqueueCodingPlanGateCompensation(tx *gorm.DB, event *CodingPlanGateCompensation) error {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event).Error; err != nil {
		return err
	}
	// 同一 requestId 准入失败后可再次成功，退款仍要执行本次释放。
	if event.Kind == gateReleaseAll {
		return tx.Model(&CodingPlanGateCompensation{}).Where("event_key = ? AND resolved_at > 0", event.EventKey).Updates(map[string]any{"resolved_at": 0, "seat_id": event.SeatId, "user_subscription_id": event.UserSubscriptionId}).Error
	}
	return nil
}

// 只在业务事务提交成功后使用这些键，避免持有订阅行锁等待 Redis。
type codingGateEvents []string

func (keys *codingGateEvents) enqueue(tx *gorm.DB, r *CodingPlanReservation, kind, key string, target int64) error {
	if len(key) > 160 {
		key = fmt.Sprintf("gate:%x", common.Sha256Raw([]byte(key)))
	}
	event := CodingPlanGateCompensation{EventKey: key, UserSubscriptionId: r.UserSubscriptionId, SeatId: r.SeatId, RequestId: r.RequestId, Kind: kind, TargetQuota: target}
	if err := EnqueueCodingPlanGateCompensation(tx, &event); err != nil {
		return err
	}
	*keys = append(*keys, key)
	return nil
}

func (keys codingGateEvents) apply() {
	if err := ApplyCodingPlanGateCompensations(keys); err != nil {
		common.SysLog(common.LogText("Coding Plan gate compensation pending: %s", err.Error()))
	}
}

func ApplyCodingPlanGateCompensations(eventKeys []string) error {
	if len(eventKeys) == 0 {
		return nil
	}
	return flushCodingGateEvents(DB.Where("event_key IN ?", eventKeys))
}

func FlushCodingPlanGateCompensations(limit int) error {
	if limit <= 0 {
		limit = 200
	}
	return flushCodingGateEvents(DB.Where("next_retry_at <= ?", common.GetTimestamp()).Order("attempts").Limit(limit))
}

func flushCodingGateEvents(query *gorm.DB) error {
	var events []CodingPlanGateCompensation
	if err := query.Where("resolved_at = 0 AND claim_until <= ?", common.GetTimestamp()).Order("id").Find(&events).Error; err != nil {
		return err
	}
	var first error
	for _, event := range events {
		now := common.GetTimestamp()
		claim := DB.Model(&CodingPlanGateCompensation{}).Where("id = ? AND resolved_at = 0 AND attempts = ? AND claim_until <= ?", event.Id, event.Attempts, now).
			Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "claim_until": now + 60})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		err := event.apply()
		now = common.GetTimestamp()
		updates := map[string]any{"claim_until": 0, "last_error": "", "resolved_at": now, "next_retry_at": 0}
		if err != nil {
			if first == nil {
				first = err
			}
			backoff := [...]int64{5, 15, 60, 300}
			message := []rune(err.Error())
			updates["resolved_at"] = 0
			updates["last_error"] = string(message[:min(len(message), 255)])
			updates["next_retry_at"] = now + backoff[min(event.Attempts, len(backoff)-1)]
		}
		if err := DB.Model(&CodingPlanGateCompensation{}).Where("id = ? AND attempts = ? AND resolved_at = 0", event.Id, event.Attempts+1).Updates(updates).Error; err != nil {
			return err
		}
	}
	return first
}

func (event *CodingPlanGateCompensation) apply() error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	sid, id := event.UserSubscriptionId, event.RequestId
	// 重建可能已读到旧状态，待原子替换结束后再释放，防止旧快照复活已退款请求。
	if event.Kind == gateReleaseAll || event.Kind == gateReleaseConcurrency {
		held, err := common.RDB.Exists(context.Background(), codingPlanGateHoldKey(sid)).Result()
		if err != nil {
			return err
		}
		if held > 0 {
			return errors.New("Coding Plan gate is rebuilding")
		}
	}
	switch event.Kind {
	case gateReleaseAll:
		// 失败准入重试可能已成功，不能用旧的清理任务释放有效租约。
		var r CodingPlanReservation
		if err := DB.Select("id", "status", "seat_id").Where("user_subscription_id = ? AND request_id = ?", sid, id).Limit(1).Find(&r).Error; err != nil {
			return err
		}
		if r.Id != 0 && r.Status != CodingReservationStatusRefunded {
			return nil
		}
		if r.Id != 0 {
			event.SeatId = r.SeatId
		}
		return releaseCodingPlanGateState(sid, event.SeatId, id)
	case gateReleaseConcurrency:
		return releaseCodingPlanConcurrency(sid, event.SeatId, id)
	case gateSetWindow:
		var sub UserSubscription
		if err := DB.Select("id", "coding_window_short_seconds", "coding_window_long_seconds").First(&sub, sid).Error; err != nil {
			return err
		}
		short, long := sub.CodingWindowSeconds()
		// 旧事件可能在新一轮任务补差之后才重试。只写最新目标，回滚以当前账本为准。
		var latest CodingPlanGateCompensation
		if err := DB.Select("id").Where("request_id = ? AND kind = ?", id, gateSetWindow).
			Where("id > ? OR (id < ? AND claim_until > ?)", event.Id, event.Id, common.GetTimestamp()).
			Order("id DESC").Limit(1).Find(&latest).Error; err != nil {
			return err
		}
		if latest.Id > event.Id {
			return nil
		}
		if latest.Id != 0 {
			return errors.New("earlier Coding Plan window adjustment is in progress")
		}
		// 较新的已解决补偿可能已清理，重放目标以当前 reservation 为准。
		var current CodingPlanReservation
		if err := DB.Select("status", "reserved_quota", "settled_quota").Where("request_id = ? AND user_subscription_id = ?", id, sid).First(&current).Error; err != nil {
			return err
		}
		switch current.Status {
		case CodingReservationStatusReserved:
			event.TargetQuota = current.ReservedQuota
		case CodingReservationStatusSettled:
			event.TargetQuota = current.SettledQuota
		default:
			return nil
		}
		return common.RDB.Eval(context.Background(), codingPlanAdjustWindowsScript, append(codingPlanWindowAllKeys(sid), codingPlanGateHoldKey(sid)), id, event.TargetQuota, short*1000, long*1000).Err()
	default:
		return errors.New("unknown Coding Plan gate compensation")
	}
}
