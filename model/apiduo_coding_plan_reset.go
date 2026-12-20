package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

// Coding Plan 窗口用量重置（活动赠送次数）。
//
// 语义：每次重置消耗 1 次已授予次数，清空该订阅短窗与长窗的滚动占用（不碰月额度、
// 不碰并发租约、不回退已结算账单）。执行中请求随后结算/退款时窗口调整对缺失成员返回
// MISSING，不会报错；它们的月额度仍按正常预扣/结算记账。
const codingPlanMaxResetGrant = 100

// GrantCodingPlanResets 给一个生效中的 Coding 订阅追加重置次数（购买附带之外的活动赠送）。
//
// 只对 CodingEnabled 且 active 且未过期的订阅生效；count 允许 1..100。
func GrantCodingPlanResets(subscriptionId int, count int) (*UserSubscription, error) {
	if subscriptionId <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	if count <= 0 || count > codingPlanMaxResetGrant {
		return nil, common.NewMessage("Reset count must be between 1 and 100")
	}
	now := GetDBTimestamp()
	var updated UserSubscription
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return err
		}
		if !sub.CodingEnabled {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		if sub.Status != "active" || sub.EndTime <= now {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription is not active")
		}
		if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{
			"coding_reset_total": gorm.Expr("coding_reset_total + ?", count),
			"updated_at":         now,
		}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", sub.Id).First(&updated).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// ApplyCodingPlanReset 消耗一次重置次数并清空订阅的短窗/长窗滚动占用。
//
// userId > 0 时校验订阅归属；<= 0 供管理端按订阅 ID 直接操作。Redis 清空失败会回退刚消耗的
// 次数并返回 coding_gate_unavailable，不白扣用户次数。
func ApplyCodingPlanReset(userId int, subscriptionId int) (*UserSubscription, error) {
	if subscriptionId <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	// 外部请求先核对归属，避免非订阅所有者短暂阻断准入。事务内仍用当前读复核。
	if userId > 0 {
		if _, err := GetOwnedCodingPlanSubscription(DB, userId, subscriptionId); err != nil {
			if errors.Is(err, ErrCodingPlanSubscriptionMissing) {
				return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return nil, err
		}
	}
	owner, err := holdCodingPlanGate(subscriptionId)
	if err != nil {
		return nil, err
	}
	defer unholdCodingPlanGate(subscriptionId, owner)
	var generation int
	now := GetDBTimestamp()
	err = DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return err
		}
		if (userId > 0 && sub.UserId != userId) || !sub.CodingEnabled {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		if sub.Status != "active" || sub.EndTime <= now {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
		}
		if sub.CodingResetUsed >= sub.CodingResetTotal {
			return newCodingPlanGateError(codingplan.CodeResetUnavailable, "No Coding Plan reset credits available")
		}
		generation = sub.CodingWindowGeneration + 1
		return tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{
			"coding_window_generation": gorm.Expr("coding_window_generation + 1"),
			"coding_reset_used":        gorm.Expr("coding_reset_used + 1"),
			"updated_at":               now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if err := clearCodingPlanWindows(subscriptionId, generation); err != nil {
		// Redis 清空失败：回退刚消耗的次数，避免白扣。
		if rollbackErr := DB.Model(&UserSubscription{}).
			Where("id = ? AND coding_reset_used > 0", subscriptionId).
			Updates(map[string]any{
				"coding_window_generation": gorm.Expr("coding_window_generation - 1"),
				"coding_reset_used":        gorm.Expr("coding_reset_used - 1"),
				"updated_at":               GetDBTimestamp(),
			}).Error; rollbackErr != nil {
			common.SysLog(common.LogText("Coding Plan reset credit rollback failed for subscription %d: %s", subscriptionId, rollbackErr.Error()))
		} else {
			common.SysLog(common.LogText("Coding Plan window reset failed for subscription %d, reset credit rolled back: %s", subscriptionId, err.Error()))
		}
		return nil, err
	}
	// 最近一次重置时间只用于展示与排错，写入失败不影响已清空的窗口。
	if err := DB.Model(&UserSubscription{}).Where("id = ?", subscriptionId).
		UpdateColumn("coding_last_reset_at", now).Error; err != nil {
		common.SysLog(common.LogText("Coding Plan last reset timestamp update failed for subscription %d: %s", subscriptionId, err.Error()))
	}
	var updated UserSubscription
	if err := DB.Where("id = ?", subscriptionId).First(&updated).Error; err != nil {
		return nil, err
	}
	return &updated, nil
}
