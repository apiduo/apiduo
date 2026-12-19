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

// A nil transaction reads the latest committed budget for delivery. Ineligible seats have zero budget.
func ReadCodingPlanSeatBudget(tx *gorm.DB, subID, seatID int) (CodingPlanSeatBudget, error) {
	var budget CodingPlanSeatBudget
	var seat CodingPlanSeat
	db := DB
	if tx != nil {
		db = lockForUpdate(tx)
	}
	if err := db.Select("id", "name", "kind", "status", "budget_mode", "budget_quota").
		Where("id = ? AND user_subscription_id = ?", seatID, subID).Limit(1).Find(&seat).Error; err != nil {
		return budget, err
	}
	if seat.Id == 0 || seat.Kind == CodingSeatKindLegacy || seat.Status == CodingSeatArchived || seat.BudgetQuota <= 0 ||
		(seat.BudgetMode != CodingSeatBudgetSoft && seat.BudgetMode != CodingSeatBudgetEnforced) {
		return budget, nil
	}
	if tx == nil {
		tx = DB
	}
	var usage CodingPlanSeatUsage
	if err := tx.Select("reserved_quota", "settled_quota").Where("user_subscription_id = ? AND seat_id = ?", subID, seatID).Limit(1).Find(&usage).Error; err != nil {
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

func enqueueCodingSeatBudgetAlerts(tx *gorm.DB, sub *UserSubscription, seatID int) error {
	budget, err := ReadCodingPlanSeatBudget(tx, sub.Id, seatID)
	if err != nil {
		return err
	}
	if budget.Percent < 100 {
		if err := tx.Where("user_subscription_id = ? AND seat_id = ? AND cycle_start = ? AND status = ? AND threshold > ?", sub.Id, seatID, sub.StartTime, "pending", budget.Percent).
			Delete(&CodingPlanSeatBudgetAlert{}).Error; err != nil {
			return err
		}
	}
	now := common.GetTimestamp()
	var alerts []CodingPlanSeatBudgetAlert
	for _, threshold := range []int{80, 95, 100} {
		if budget.Percent < threshold {
			break
		}
		alerts = append(alerts, CodingPlanSeatBudgetAlert{
			UserSubscriptionId: sub.Id, SeatId: seatID, CycleStart: sub.StartTime, Threshold: threshold,
			UsedQuota: budget.UsedQuota, BudgetQuota: budget.BudgetQuota, Percent: budget.Percent,
			Status: "pending", CreatedAt: now, UpdatedAt: now,
		})
	}
	if len(alerts) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&alerts).Error
}
