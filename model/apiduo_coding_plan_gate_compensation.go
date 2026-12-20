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
	gateSyncWindow         = "sync_window"
	gateReleaseCredit      = "release_inflight"
	gateFailedAdmission    = "failed_admission"

	codingBucketSum = "COALESCE(SUM(CASE WHEN status='reserved' AND reserved_quota>0 THEN reserved_quota WHEN status='settled' AND settled_quota>0 THEN settled_quota ELSE 0 END),0)"
)

type CodingPlanGateCompensation struct {
	Id                 int64  `gorm:"primaryKey"`
	EventKey           string `gorm:"type:varchar(160);not null;uniqueIndex"`
	UserSubscriptionId int    `gorm:"index;index:idx_cpgc_sub_rev,priority:1"`
	SeatId             int
	RequestId          string `gorm:"type:varchar(128);index"`
	Kind               string `gorm:"type:varchar(32)"`
	WindowBucket       int64
	WindowRev          int64 `gorm:"index:idx_cpgc_sub_rev,priority:2"`
	WindowSum          int64
	WindowGeneration   int
	ShortMillis        int64
	LongMillis         int64
	CreditMember       string `gorm:"type:varchar(12)"`
	ResolvedAt         int64  `gorm:"index"`
	Attempts           int
	NextRetryAt        int64 `gorm:"index"`
	ClaimUntil         int64
	LastError          string `gorm:"type:varchar(255)"`
	CreatedAt          int64
	UpdatedAt          int64
}

func EnqueueCodingPlanGateCompensation(tx *gorm.DB, event *CodingPlanGateCompensation) error {
	if len(event.EventKey) > 160 {
		event.EventKey = fmt.Sprintf("gate:%x", common.Sha256Raw([]byte(event.EventKey)))
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event).Error
}

type codingGateEvents []string

func (keys *codingGateEvents) enqueue(tx *gorm.DB, event CodingPlanGateCompensation) error {
	if err := EnqueueCodingPlanGateCompensation(tx, &event); err != nil {
		return err
	}
	*keys = append(*keys, event.EventKey)
	return nil
}

func (sub *UserSubscription) bumpWindowRev(tx *gorm.DB) error {
	sub.CodingWindowRev++
	return tx.Model(sub).UpdateColumn("coding_window_rev", sub.CodingWindowRev).Error
}

func (sub *UserSubscription) windowRows(db *gorm.DB) *gorm.DB {
	return db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND window_generation = ? AND status IN ?", sub.Id, sub.CodingWindowGeneration, []string{CodingReservationStatusReserved, CodingReservationStatusSettled})
}

// 订阅锁内、写入 reservation 后取本分钟最新快照。事件自带时长，重放不读取当前账本。
func (keys *codingGateEvents) syncWindow(tx *gorm.DB, sub *UserSubscription, r *CodingPlanReservation, kind, credit string) error {
	if err := sub.bumpWindowRev(tx); err != nil {
		return err
	}
	bucket := codingWindowBucket(r.ReservedAt)
	short, long := sub.CodingWindowSeconds()
	event := CodingPlanGateCompensation{
		EventKey: fmt.Sprintf("sync:%s:%d", r.RequestId, sub.CodingWindowRev), Kind: kind, RequestId: r.RequestId, UserSubscriptionId: sub.Id, SeatId: r.SeatId,
		WindowBucket: bucket, WindowGeneration: sub.CodingWindowGeneration, WindowRev: sub.CodingWindowRev,
		ShortMillis: short * 1000, LongMillis: long * 1000, CreditMember: credit,
	}
	if err := sub.windowRows(tx).Where("reserved_at >= ? AND reserved_at < ?", bucket*60, (bucket+1)*60).Select(codingBucketSum).Scan(&event.WindowSum).Error; err != nil {
		return err
	}
	return keys.enqueue(tx, event)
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
	switch event.Kind {
	case gateSyncWindow, gateReleaseAll:
		hold := codingPlanGateHoldKey(sid)
		keys := append(codingPlanWindowAllKeys(sid), hold, codingPlanGateReadyKey(), hold+":generation", codingPlanWindowFloorKey(sid))
		if event.Kind == gateReleaseAll {
			keys = append(keys, codingPlanConcurrencyKeys(sid, event.SeatId)...)
		}
		return codingGateCompensationResult(codingPlanSyncWindowScript.Run(context.Background(), common.RDB, keys,
			event.WindowBucket, codingWindowCenter(event.WindowBucket), event.WindowRev, event.WindowSum, event.WindowGeneration,
			event.ShortMillis, event.LongMillis, event.CreditMember, codingGateMember(id)).Text())
	case gateReleaseCredit:
		keys := append(codingPlanWindowAllKeys(sid), codingPlanGateHoldKey(sid))
		return codingGateCompensationResult(codingPlanReleaseInflightScript.Run(context.Background(), common.RDB, keys, event.CreditMember, "").Text())
	case gateFailedAdmission:
		// 失败准入可复用请求号，清理与下一次准入也按订阅锁串行。
		return DB.Transaction(func(tx *gorm.DB) error {
			var sub UserSubscription
			if err := lockForUpdate(tx).Select("id").First(&sub, sid).Error; err != nil {
				return err
			}
			var r CodingPlanReservation
			q := tx.Select("id").Where("user_subscription_id = ? AND request_id = ?", sid, id).Limit(1).Find(&r)
			if q.Error != nil || q.RowsAffected > 0 {
				return q.Error
			}
			err := releaseCodingPlanGateState(sid, event.SeatId, id)
			if codingPlanWindowRecoveryRequired(err) {
				err = errors.Join(err, releaseCodingPlanConcurrency(sid, event.SeatId, id))
			}
			return errors.Join(releaseCodingPlanRPM(sid, id), err)
		})
	case gateReleaseConcurrency:
		return releaseCodingPlanConcurrency(sid, event.SeatId, id)
	default:
		return errors.New("unknown Coding Plan gate compensation")
	}
}
