package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type CodingPlanUsageEvent struct {
	Id                    int64  `gorm:"primaryKey;index:idx_cpue_sub_time,priority:3;index:idx_cpue_seat_time,priority:3"`
	EventKey              string `gorm:"type:varchar(128);not null;uniqueIndex"`
	RequestId             string `gorm:"type:varchar(128);index:idx_cpue_req_rev,priority:1"`
	TaskId                string `gorm:"type:varchar(128);index"`
	CodingOriginRequestId string `gorm:"type:varchar(128)"`
	UserSubscriptionId    int    `gorm:"not null;index:idx_cpue_sub_time,priority:1"`
	OwnerUserId           int
	SeatId                int `gorm:"index:idx_cpue_seat_time,priority:1"`
	CodingTokenId         int
	EventType             string `gorm:"type:varchar(32)"`
	ReservedDelta         int64
	SettledDelta          int64
	TotalDelta            int64
	ModelName             string `gorm:"type:varchar(128)"`
	Revision              int    `gorm:"index:idx_cpue_req_rev,priority:2"`
	OccurredAt            int64
	PostedAt              int64 `gorm:"index;index:idx_cpue_sub_time,priority:2;index:idx_cpue_seat_time,priority:2"`
}

type CodingPlanSeatUsage struct {
	Id                 int `gorm:"primaryKey"`
	UserSubscriptionId int `gorm:"uniqueIndex:idx_cpsu_sub_seat,priority:1"`
	SeatId             int `gorm:"uniqueIndex:idx_cpsu_sub_seat,priority:2"`
	ReservedQuota      int64
	SettledQuota       int64
	UpdatedAt          int64
	Version            int
}

func (CodingPlanSeatUsage) TableName(n schema.Namer) string {
	return strings.TrimSuffix(n.TableName("CodingPlanSeatUsage"), "s")
}

func lockCodingSeatUsage(tx *gorm.DB, subID, seatID int) (CodingPlanSeatUsage, error) {
	usage := CodingPlanSeatUsage{UserSubscriptionId: subID, SeatId: seatID}
	err := lockForUpdate(tx).Where("user_subscription_id = ? AND seat_id = ?", subID, seatID).Limit(1).Find(&usage).Error
	return usage, err
}

// All writers serialize on the subscription. The locked state/revision handles replay before INSERT.
func appendCodingEvent(tx *gorm.DB, e CodingPlanUsageEvent) error {
	e.PostedAt = common.GetTimestamp()
	e.OccurredAt = e.PostedAt
	if err := tx.Create(&e).Error; err != nil {
		return err
	}
	if e.SeatId <= 0 {
		return nil
	}
	usage, err := lockCodingSeatUsage(tx, e.UserSubscriptionId, e.SeatId)
	if err != nil {
		return err
	}
	usage.ReservedQuota += e.ReservedDelta
	usage.SettledQuota += e.SettledDelta
	if usage.ReservedQuota < 0 || usage.SettledQuota < 0 || usage.SettledQuota > math.MaxInt64-usage.ReservedQuota {
		return errors.New("invalid Coding Plan seat balance")
	}
	usage.Version++
	return tx.Save(&usage).Error
}

func codingEvent(sub *UserSubscription, r *CodingPlanReservation, kind, taskID string) CodingPlanUsageEvent {
	key := kind + ":" + r.RequestId
	switch kind {
	case "reserve_adjust", "settle":
		key += fmt.Sprintf(":%d", r.Revision)
	case "task_adjust", "task_refund":
		if taskID != "" {
			key = kind + ":" + taskID
		}
		if kind == "task_adjust" {
			key += fmt.Sprintf(":%d", r.Revision)
		}
	case "correction":
		key = kind + ":" + common.GetUUID()
	}
	if len(taskID) > 128 {
		taskID = fmt.Sprintf("sha256-%x", sha256.Sum256([]byte(taskID)))
	}
	return CodingPlanUsageEvent{
		EventKey: key, EventType: kind, TaskId: taskID, RequestId: r.RequestId,
		CodingOriginRequestId: r.RequestId, UserSubscriptionId: sub.Id, OwnerUserId: sub.UserId,
		SeatId: r.SeatId, CodingTokenId: r.TokenId, ModelName: r.ModelName, Revision: r.Revision,
	}
}

// Post the actual movement, including a floor correction when a prior subscription reset absorbed a debit.
func postCodingUsage(tx *gorm.DB, sub *UserSubscription, e CodingPlanUsageEvent) error {
	delta := e.ReservedDelta + e.SettledDelta + e.TotalDelta
	if delta > 0 && sub.AmountUsed > math.MaxInt64-delta {
		return errors.New("Coding Plan quota overflow")
	}
	next := max(sub.AmountUsed+delta, 0)
	e.TotalDelta += next - sub.AmountUsed - delta
	if len(e.EventKey) > 128 {
		e.EventKey = fmt.Sprintf("%s:%x", e.EventType, sha256.Sum256([]byte(e.EventKey)))
	}
	if len(e.ModelName) > 128 {
		name := []rune(e.ModelName)
		e.ModelName = string(name[:min(128, len(name))])
	}
	// The subscription lock serializes same-owner posts. Treat only identical payloads as replay.
	var prior CodingPlanUsageEvent
	q := tx.Where("event_key = ?", e.EventKey).Limit(1).Find(&prior)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 0 {
		prior.Id, prior.OccurredAt, prior.PostedAt = 0, 0, 0
		if prior != e {
			return errors.New("conflicting Coding Plan usage event")
		}
		return nil
	}
	if err := appendCodingEvent(tx, e); err != nil {
		return err
	}
	if next == sub.AmountUsed {
		return nil
	}
	sub.AmountUsed = next
	return tx.Model(sub).Update("amount_used", next).Error
}

func correctCodingUsage(tx *gorm.DB, sub *UserSubscription, delta int64) error {
	if !sub.CodingEnabled || delta == 0 {
		return nil
	}
	e := codingEvent(sub, &CodingPlanReservation{}, "correction", "")
	e.TotalDelta = delta
	return postCodingUsage(tx, sub, e)
}

func EnsureCodingPlanLedgerBackfill() error {
	var ids []int
	posted := DB.Model(&CodingPlanUsageEvent{}).Select("user_subscription_id")
	if err := DB.Model(&UserSubscription{}).Where("coding_enabled = ? AND id NOT IN (?)", true, posted).Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		err := DB.Transaction(func(tx *gorm.DB) error {
			var sub UserSubscription
			if err := lockForUpdate(tx).First(&sub, id).Error; err != nil {
				return err
			}
			var count int64
			if err := tx.Model(&CodingPlanUsageEvent{}).Where("user_subscription_id = ?", id).Count(&count).Error; err != nil || count != 0 {
				return err
			}
			e := CodingPlanUsageEvent{UserSubscriptionId: id, OwnerUserId: sub.UserId, EventType: "opening_balance", EventKey: fmt.Sprintf("opening_balance:%d", id), TotalDelta: sub.AmountUsed}
			if err := appendCodingEvent(tx, e); err != nil {
				return err
			}
			// Attribute known historical balances without charging the opening balance twice.
			var rows []CodingPlanSeatUsage
			if err := tx.Model(&CodingPlanReservation{}).Select("seat_id, SUM(CASE WHEN status = 'reserved' THEN reserved_quota ELSE 0 END) AS reserved_quota, SUM(CASE WHEN status = 'settled' THEN settled_quota ELSE 0 END) AS settled_quota").Where("user_subscription_id = ? AND seat_id > 0", id).Group("seat_id").Scan(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				e.EventType = "correction"
				e.EventKey = fmt.Sprintf("opening_seat:%d:%d", id, row.SeatId)
				e.SeatId = row.SeatId
				e.ReservedDelta, e.SettledDelta = row.ReservedQuota, row.SettledQuota
				e.TotalDelta = -row.ReservedQuota - row.SettledQuota
				if err := appendCodingEvent(tx, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func ReconcileCodingPlanLedger(subID int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).First(&sub, subID).Error; err != nil {
			return err
		}
		var sums []CodingPlanUsageEvent
		if err := tx.Model(&CodingPlanUsageEvent{}).Select("seat_id, SUM(reserved_delta) AS reserved_delta, SUM(settled_delta) AS settled_delta, SUM(total_delta) AS total_delta").Where("user_subscription_id = ?", subID).Group("seat_id").Scan(&sums).Error; err != nil {
			return err
		}
		var rows []CodingPlanSeatUsage
		if err := tx.Where("user_subscription_id = ?", subID).Find(&rows).Error; err != nil {
			return err
		}
		seats := make(map[int]CodingPlanSeatUsage)
		for _, u := range rows {
			seats[u.SeatId] = u
		}
		var total int64
		for _, sum := range sums {
			total += sum.ReservedDelta + sum.SettledDelta + sum.TotalDelta
			if sum.SeatId == 0 {
				continue
			}
			u, ok := seats[sum.SeatId]
			if !ok || sum.ReservedDelta != u.ReservedQuota || sum.SettledDelta != u.SettledQuota {
				return fmt.Errorf("Coding Plan seat %d balance mismatch", sum.SeatId)
			}
			delete(seats, sum.SeatId)
		}
		if total != sub.AmountUsed || len(seats) != 0 {
			return fmt.Errorf("Coding Plan subscription %d balance mismatch: events %d used %d unmatched seats %d", subID, total, sub.AmountUsed, len(seats))
		}
		return nil
	})
}
