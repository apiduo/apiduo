package model

import (
	"math"
	"math/bits"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CodingPlanSeatBudgetAlert struct {
	Id                 int   `gorm:"primaryKey"`
	UserSubscriptionId int   `gorm:"not null;uniqueIndex:idx_cpsba_cycle,priority:1;index"`
	SeatId             int   `gorm:"not null;uniqueIndex:idx_cpsba_cycle,priority:2;index"`
	CycleStart         int64 `gorm:"not null;uniqueIndex:idx_cpsba_cycle,priority:3"`
	Threshold          int   `gorm:"not null;uniqueIndex:idx_cpsba_cycle,priority:4"`
	UsedQuota          int64
	BudgetQuota        int64
	Percent            int
	Status             string `gorm:"type:varchar(16);not null;default:'pending';index"`
	Attempts           int
	LastError          string `gorm:"type:varchar(255);not null;default:''"`
	NextRetryAt        int64  `gorm:"not null;default:0"`
	ClaimUntil         int64  `gorm:"not null;default:0"`
	CreatedAt          int64
	UpdatedAt          int64
	SentAt             int64
}

type CodingPlanSeatBudget struct {
	Name        string
	BudgetQuota int64
	UsedQuota   int64
	Percent     int
}

func ReadCodingPlanSeatBudget(tx *gorm.DB, subID, seatID int) (CodingPlanSeatBudget, error) {
	var budget CodingPlanSeatBudget
	var seat CodingPlanSeat
	if tx == nil {
		tx = DB
	}
	if err := tx.Select("id", "user_subscription_id", "name", "status", "budget_mode", "budget_quota").
		Where("id = ? AND user_subscription_id = ?", seatID, subID).Limit(1).Find(&seat).Error; err != nil {
		return budget, err
	}
	return seat.readBudget(tx)
}

func (seat *CodingPlanSeat) readBudget(db *gorm.DB) (CodingPlanSeatBudget, error) {
	var budget CodingPlanSeatBudget
	if seat.Id == 0 || seat.Status == CodingSeatArchived || seat.BudgetQuota <= 0 ||
		(seat.BudgetMode != CodingSeatBudgetSoft && seat.BudgetMode != CodingSeatBudgetEnforced) {
		return budget, nil
	}
	var usage CodingPlanSeatUsage
	if err := db.Select("reserved_quota", "settled_quota").Where("user_subscription_id = ? AND seat_id = ?", seat.UserSubscriptionId, seat.Id).Limit(1).Find(&usage).Error; err != nil {
		return budget, err
	}
	budget.Name, budget.BudgetQuota = seat.Name, seat.BudgetQuota
	budget.UsedQuota = max(usage.ReservedQuota+usage.SettledQuota, 0)
	// The projection fits int64, but multiplying it by 100 may not.
	hi, lo := bits.Mul64(uint64(budget.UsedQuota), 100)
	budget.Percent = math.MaxInt
	if hi < uint64(seat.BudgetQuota) {
		percent, _ := bits.Div64(hi, lo, uint64(seat.BudgetQuota))
		budget.Percent = int(min(percent, uint64(math.MaxInt)))
	}
	return budget, nil
}

// 扫描已提交的投影，归档和共享分组也要撤回未投递的提醒。
func ScanCodingPlanSeatBudgetAlerts(afterID, limit int) (lastID int, err error) {
	if limit <= 0 {
		limit = 200
	}
	var seats []CodingPlanSeat
	if err := DB.Where("id > ?", afterID).Order("id").Limit(limit).Find(&seats).Error; err != nil {
		return 0, err
	}
	now := common.GetTimestamp()
	for _, seat := range seats {
		var sub UserSubscription
		if err := DB.Select("id", "user_id", "coding_enabled", "status", "start_time", "end_time").Where("id = ?", seat.UserSubscriptionId).Limit(1).Find(&sub).Error; err != nil {
			return lastID, err
		}
		var budget CodingPlanSeatBudget
		if sub.Id > 0 && sub.CodingEnabled && sub.Status == "active" && sub.EndTime > now {
			budget, err = seat.readBudget(DB)
			if err != nil {
				return lastID, err
			}
		}
		pending := DB.Where("user_subscription_id = ? AND seat_id = ? AND status = ?", seat.UserSubscriptionId, seat.Id, "pending")
		if budget.BudgetQuota > 0 {
			pending = pending.Where("cycle_start <> ? OR threshold > ?", sub.StartTime, budget.Percent)
		}
		if err := pending.Delete(&CodingPlanSeatBudgetAlert{}).Error; err != nil {
			return lastID, err
		}
		var alerts []CodingPlanSeatBudgetAlert
		for _, threshold := range []int{80, 95, 100} {
			if budget.Percent < threshold {
				break
			}
			alerts = append(alerts, CodingPlanSeatBudgetAlert{
				UserSubscriptionId: sub.Id, SeatId: seat.Id, CycleStart: sub.StartTime, Threshold: threshold,
				UsedQuota: budget.UsedQuota, BudgetQuota: budget.BudgetQuota, Percent: budget.Percent,
				Status: "pending", CreatedAt: now, UpdatedAt: now,
			})
		}
		if len(alerts) > 0 {
			if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&alerts).Error; err != nil {
				return lastID, err
			}
		}
		lastID = seat.Id
	}
	return lastID, nil
}
