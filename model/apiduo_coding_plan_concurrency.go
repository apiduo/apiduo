package model

import (
	"errors"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

const CodingConcurrencyConflict = "coding_concurrency_conflict"

type CodingPlanConcurrencyChange struct {
	UserSubscriptionID       int  `json:"user_subscription_id"`
	UserID                   int  `json:"user_id"`
	PlanID                   int  `json:"plan_id"`
	PreviousConcurrencyLimit int  `json:"previous_concurrency_limit"`
	CodingConcurrencyLimit   int  `json:"coding_concurrency_limit"`
	Changed                  bool `json:"changed"`
}

func UpdateCodingPlanConcurrency(subscriptionID, expected, limit int) (CodingPlanConcurrencyChange, error) {
	var change CodingPlanConcurrencyChange
	if subscriptionID <= 0 {
		return change, newCodingPlanGateError("invalid_subscription_id", "Invalid ID")
	}
	if limit < 1 || limit > 1000 {
		return change, newCodingPlanGateError("coding_concurrency_limit_invalid", "Enter an integer from 1 to 1000.")
	}
	if expected < 0 {
		return change, newCodingPlanGateError("coding_concurrency_expected_required", "Provide the previous concurrency limit as a non-negative integer.")
	}
	now := GetDBTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		err := lockForUpdate(tx).First(&sub, subscriptionID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !sub.CodingEnabled) {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		if err != nil {
			return err
		}
		if sub.Status != "active" || sub.EndTime <= now {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription is not active")
		}

		change = CodingPlanConcurrencyChange{
			UserSubscriptionID:       sub.Id,
			UserID:                   sub.UserId,
			PlanID:                   sub.PlanId,
			PreviousConcurrencyLimit: sub.CodingConcurrencyLimit,
			CodingConcurrencyLimit:   sub.CodingConcurrencyLimit,
		}
		if sub.CodingConcurrencyLimit != expected {
			return newCodingPlanGateError(CodingConcurrencyConflict, "The concurrency limit has changed.")
		}
		if sub.CodingConcurrencyLimit == limit {
			return nil
		}
		result := tx.Model(&UserSubscription{}).
			Where("id = ? AND coding_concurrency_limit = ?", sub.Id, expected).
			UpdateColumns(map[string]any{"coding_concurrency_limit": limit, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			if err := lockForUpdate(tx).Select("coding_concurrency_limit").First(&sub, subscriptionID).Error; err != nil {
				return err
			}
			change.CodingConcurrencyLimit = sub.CodingConcurrencyLimit
			return newCodingPlanGateError(CodingConcurrencyConflict, "The concurrency limit has changed.")
		}
		change.CodingConcurrencyLimit = limit
		change.Changed = true
		return nil
	})
	return change, err
}
