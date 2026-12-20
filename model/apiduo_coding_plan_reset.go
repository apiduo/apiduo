package model

import (
	"context"
	"errors"
	"fmt"

	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

// Coding Plan 窗口用量重置（活动赠送次数）。
//
// 语义：每次重置消耗 1 次已授予次数，清空该订阅短窗与长窗的滚动占用（不碰月额度、
// 不碰并发租约、不回退已结算账单）。旧代请求随后结算和退款仍记月额度，桶汇总只取当前代际。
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
// DB 先提交次数、代际和清窗意图。未知执行结果保留 pending，同代重试不重复扣次。
func ApplyCodingPlanReset(userId int, subscriptionId int) (*UserSubscription, error) {
	if subscriptionId <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	// 外部请求先核对归属，避免非订阅所有者短暂阻断准入。事务内仍用当前读复核。
	var before *UserSubscription
	var err error
	if userId > 0 {
		before, err = GetOwnedCodingPlanSubscription(DB, userId, subscriptionId)
		if err != nil {
			if errors.Is(err, ErrCodingPlanSubscriptionMissing) {
				return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return nil, err
		}
	}
	owner, err := holdCodingPlanGate(subscriptionId)
	// 有多个可用次数的并发重置短暂等待前一次释放；准入和维护不等待。
	if before != nil && before.CodingResetRemaining() > 1 && !before.CodingResetPending {
		for attempt := 0; attempt < 5 && err == errCodingGateRebuilding; attempt++ {
			time.Sleep((5 * time.Millisecond) << attempt)
			owner, err = holdCodingPlanGate(subscriptionId)
		}
	}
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
		if sub.CodingResetPending {
			generation = sub.CodingWindowGeneration
			return nil
		}
		if before != nil && before.CodingResetPending {
			// 预检后维护任务已完成本次清窗。
			return nil
		}
		if sub.CodingResetUsed >= sub.CodingResetTotal {
			return newCodingPlanGateError(codingplan.CodeResetUnavailable, "No Coding Plan reset credits available")
		}
		generation = sub.CodingWindowGeneration + 1
		return tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{
			"coding_window_generation": generation,
			"coding_window_rev":        sub.CodingWindowRev + 1,
			"coding_reset_used":        gorm.Expr("coding_reset_used + 1"),
			"coding_reset_pending":     true,
			"coding_last_reset_at":     now,
			"updated_at":               now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if generation > 0 {
		if err := finishPendingCodingPlanResetLocked(context.Background(), subscriptionId, owner, generation); err != nil {
			common.SysLog(common.LogText("Coding Plan reset pending for subscription %d generation %d: %s", subscriptionId, generation, err.Error()))
			return nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
	}
	var updated UserSubscription
	if err := DB.First(&updated, subscriptionId).Error; err != nil {
		return nil, err
	}
	return &updated, nil
}

var codingPlanClearWindowsApply = clearCodingPlanWindowsContext

func finishPendingCodingPlanResetLocked(ctx context.Context, subscriptionId int, owner string, generation int) error {
	if err := codingPlanClearWindowsApply(ctx, subscriptionId, owner, generation); err != nil {
		return err
	}
	now, err := codingMaintenanceTime(DB.WithContext(ctx))
	if err != nil {
		return err
	}
	result := DB.WithContext(ctx).Model(&UserSubscription{}).
		Where("id = ? AND coding_window_generation = ? AND coding_reset_pending = ?", subscriptionId, generation, true).
		Updates(map[string]any{"coding_reset_pending": false, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("Coding Plan pending reset changed")
	}
	return nil
}

// FinishPendingCodingPlanReset 持锁后重读，避免过期的扫描结果再次清掉新请求。
func FinishPendingCodingPlanReset(subscriptionId int) (bool, error) {
	return finishPendingCodingPlanReset(context.Background(), subscriptionId)
}

func finishPendingCodingPlanReset(ctx context.Context, subscriptionId int) (bool, error) {
	owner, err := holdCodingPlanGateContext(ctx, subscriptionId)
	if err != nil {
		return false, err
	}
	defer unholdCodingPlanGate(subscriptionId, owner)
	var sub UserSubscription
	if err := DB.WithContext(ctx).Select("id", "coding_reset_pending", "coding_window_generation").First(&sub, subscriptionId).Error; err != nil {
		return false, err
	}
	if !sub.CodingResetPending {
		return false, nil
	}
	err = finishPendingCodingPlanResetLocked(ctx, subscriptionId, owner, sub.CodingWindowGeneration)
	return err == nil, err
}

var codingPendingResetCursor CodingMaintenanceCursor

func CompletePendingCodingPlanResets(limit int) (int, error) {
	return CompletePendingCodingPlanResetsContext(context.Background(), limit)
}

func CompletePendingCodingPlanResetsContext(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	ids, err := codingPendingResetCursor.subscriptionIDs(ctx, "coding_reset_pending = ?", limit)
	if err != nil {
		return 0, err
	}
	var first error
	completed := 0
	for _, sid := range ids {
		if ctx.Err() != nil {
			return completed, ctx.Err()
		}
		ok, err := finishPendingCodingPlanReset(ctx, sid)
		if err == errCodingGateRebuilding {
			continue
		}
		if err != nil {
			common.SysLog(common.LogText("Coding Plan pending reset failed for subscription %d: %s", sid, err.Error()))
			if first == nil {
				first = fmt.Errorf("subscription %d: %w", sid, err)
			}
			continue
		}
		if ok {
			completed++
		}
	}
	return completed, first
}
