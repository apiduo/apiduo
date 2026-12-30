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

// AdminApplyCodingPlanReset 管理员代客清窗：在单次 gate hold + 单次行锁事务内完成
// 「可选补发 1 次卡 + 扣 1 次卡 + 代际递增 + 清窗 pending」，再执行清窗收尾。
// 与先 GrantCodingPlanResets 再 ApplyCodingPlanReset 的两步调用相比：
// 1. 并发两个请求不会在同时看到 0 卡时各补发 1 张卡（原子扣减 + 同事务补卡）；
// 2. 不会出现「卡已补发成功但清窗失败、白送一张卡留在账户」的中间态；
// 3. 若订阅已有 pending 清窗，明确返回 CodeGateUnavailable 而不是不扣卡却返回成功。
func AdminApplyCodingPlanReset(subscriptionId int, grantIfEmpty bool) (*UserSubscription, bool, error) {
	updated, granted, err := applyCodingPlanReset(subscriptionId, 0, grantIfEmpty, true)
	return updated, granted, err
}

// ApplyCodingPlanReset 消耗一次重置次数并清空订阅的短窗/长窗滚动占用。
//
// DB 先提交次数、代际和清窗意图。未知执行结果保留 pending，同代重试不重复扣次。
func ApplyCodingPlanReset(userId int, subscriptionId int) (*UserSubscription, error) {
	updated, _, err := applyCodingPlanReset(subscriptionId, userId, false, false)
	return updated, err
}

func applyCodingPlanReset(subscriptionId int, userId int, grantIfEmpty bool, strictPending bool) (*UserSubscription, bool, error) {
	if subscriptionId <= 0 {
		return nil, false, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	// 外部请求先核对归属，避免非订阅所有者短暂阻断准入。事务内仍用当前读复核。
	// 管理员路径（grantIfEmpty）同样读一份快照用于判断是否需要对短暂 hold 冲突做有界退避。
	var before *UserSubscription
	var err error
	if userId > 0 {
		before, err = GetOwnedCodingPlanSubscription(DB, userId, subscriptionId)
		if err != nil {
			if errors.Is(err, ErrCodingPlanSubscriptionMissing) {
				return nil, false, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return nil, false, err
		}
	} else if strictPending {
		var snap UserSubscription
		if qErr := DB.Select("id", "coding_reset_total", "coding_reset_used", "coding_reset_pending").First(&snap, subscriptionId).Error; qErr == nil {
			before = &snap
		}
	}
	owner, err := holdCodingPlanGate(subscriptionId)
	// 有多个可用次数（或管理员开启自动补卡）的并发重置短暂等待前一次释放；准入和维护不等待。
	canWaitHold := before != nil && !before.CodingResetPending &&
		(before.CodingResetRemaining() > 1 || (strictPending && grantIfEmpty))
	if canWaitHold {
		maxAttempts := 5
		if strictPending {
			maxAttempts = 10
		}
		for attempt := 0; attempt < maxAttempts && errors.Is(err, errCodingGateRebuilding); attempt++ {
			time.Sleep((5 * time.Millisecond) << min(attempt, 5))
			owner, err = holdCodingPlanGate(subscriptionId)
		}
	}
	if err != nil {
		return nil, false, err
	}
	defer unholdCodingPlanGate(subscriptionId, owner)
	var generation int
	granted := false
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
			if strictPending {
				return newCodingPlanGateError(codingplan.CodeGateUnavailable, "A window reset is pending processing.")
			}
			generation = sub.CodingWindowGeneration
			return nil
		}
		if before != nil && before.CodingResetPending {
			// 预检后维护任务已完成本次清窗。
			return nil
		}
		updates := map[string]any{}
		if sub.CodingResetUsed >= sub.CodingResetTotal {
			if !grantIfEmpty {
				return newCodingPlanGateError(codingplan.CodeResetUnavailable, "No Coding Plan reset credits available")
			}
			// 与扣次同一行锁事务内补发 1 次：并发请求串行化后不会重复补卡；清窗失败整笔回滚，不留白送卡。
			granted = true
			updates["coding_reset_total"] = sub.CodingResetTotal + 1
			sub.CodingResetTotal++
		}
		generation = sub.CodingWindowGeneration + 1
		updates["coding_window_generation"] = generation
		updates["coding_window_rev"] = sub.CodingWindowRev + 1
		updates["coding_reset_used"] = gorm.Expr("coding_reset_used + 1")
		updates["coding_reset_pending"] = true
		updates["coding_last_reset_at"] = now
		updates["updated_at"] = now
		return tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(updates).Error
	})
	if err != nil {
		return nil, false, err
	}
	if generation > 0 {
		if err := finishPendingCodingPlanResetLocked(context.Background(), subscriptionId, owner, generation); err != nil {
			common.SysLog(common.LogText("Coding Plan reset pending for subscription %d generation %d: %s", subscriptionId, generation, err.Error()))
			return nil, false, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
	}
	var updated UserSubscription
	if err := DB.First(&updated, subscriptionId).Error; err != nil {
		return nil, false, err
	}
	return &updated, granted, nil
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
