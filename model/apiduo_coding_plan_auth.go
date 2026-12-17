package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CodingPlanTokenContextKey marks a request authenticated by a Coding Plan token.
const CodingPlanTokenContextKey = "coding_plan_token_id"

// CodingPlanSubscriptionContextKey stores the subscription snapshot bound to the
// authenticated Coding Plan token for the distribution gate.
const CodingPlanSubscriptionContextKey = "coding_plan_subscription"

var (
	ErrCodingPlanSubscriptionMissing = errors.New("Coding Plan subscription not found")
	ErrCodingPlanSubscriptionExpired = errors.New("Coding Plan subscription expired")
)

// GetCodingPlanSubscriptionForToken loads and validates the subscription bound to
// a token. The token's binding is authoritative for authentication.
func GetCodingPlanSubscriptionForToken(token *CodingPlanToken, now int64) (*UserSubscription, error) {
	if token == nil || token.UserId <= 0 || token.UserSubscriptionId <= 0 {
		return nil, ErrCodingPlanSubscriptionMissing
	}

	var subscription UserSubscription
	if err := DB.First(&subscription, token.UserSubscriptionId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCodingPlanSubscriptionMissing
		}
		return nil, err
	}
	if subscription.UserId != token.UserId || !subscription.CodingEnabled {
		return nil, ErrCodingPlanSubscriptionMissing
	}
	if subscription.Status != "active" || subscription.EndTime <= now {
		return nil, ErrCodingPlanSubscriptionExpired
	}
	return &subscription, nil
}

// CodingPlanTokenLastUsed updates the best-effort usage timestamp without
// making authentication depend on a write succeeding.
//
// 正常使用按 60 秒节流；库中时间领先当前时间超过 60 秒时，允许一次写入来纠正时钟回拨或漂移。
func CodingPlanTokenLastUsed(tokenID int, now int64) error {
	if tokenID <= 0 {
		return nil
	}
	return DB.Model(&CodingPlanToken{}).
		Where("id = ? AND (last_used_at <= ? OR last_used_at > ?)", tokenID, now-60, now+60).
		Updates(map[string]any{
			"last_used_at": now,
			"updated_at":   common.GetTimestamp(),
		}).Error
}
