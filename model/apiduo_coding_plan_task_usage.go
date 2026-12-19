package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Coding Plan 异步任务在提交时已把 reservation 结算为 settled，但任务往往在后台
// 运行数分钟到数十分钟后才进入终态。终态失败退款与成功差额结算此前只调整订阅的
// amount_used，5h/周窗口占用与 reservation.settled_quota 停留在提交时的值：
// 失败任务持续占窗、补扣任务少占窗。下面的函数在终态把月额度、窗口与 reservation
// 一起调整到最终净额（允许越过窗口/月额度上限记账 —— 实际消耗已经发生）。

const codingPlanTaskWindowAdjustAttempts = 3

// taskCodingPlanRequestID 返回任务提交时对应的 Coding reservation 请求 id（来自请求执行快照）。
func taskCodingPlanRequestID(task *Task) string {
	if task == nil || task.PrivateData.Execution == nil {
		return ""
	}
	return strings.TrimSpace(task.PrivateData.Execution.RequestID)
}

// AdjustCodingPlanTaskWindows 按差额调整已结算任务在 Coding 窗口里的占用。
// 窗口成员已滚出时为空操作（MISSING），不报错。
func AdjustCodingPlanTaskWindows(subscriptionId int, requestId string, delta int64) error {
	if subscriptionId <= 0 || strings.TrimSpace(requestId) == "" || delta == 0 || DB == nil {
		return nil
	}
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	var sub UserSubscription
	if err := DB.Select("id", "coding_window_short_seconds", "coding_window_long_seconds").
		Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
		return err
	}
	shortSeconds, longSeconds := EffectiveCodingWindowSeconds(sub.CodingWindowSeconds())
	return adjustCodingPlanWindows(subscriptionId, requestId, delta, shortSeconds*1000, longSeconds*1000)
}

func adjustCodingPlanTaskWindowsWithRetry(subscriptionId int, requestId string, delta int64) {
	for attempt := range codingPlanTaskWindowAdjustAttempts {
		err := AdjustCodingPlanTaskWindows(subscriptionId, requestId, delta)
		if err == nil {
			return
		}
		if attempt == codingPlanTaskWindowAdjustAttempts-1 {
			common.SysLog(common.LogText("Coding Plan task window adjust failed for request %s: %s", requestId, err.Error()))
		}
	}
}

// AdjustCodingPlanTaskSettlement 处理 Coding 订阅已结算异步任务的终态差额结算。
// 返回 handled=false 表示该订阅不是 Coding 订阅（调用方继续走普通订阅差额逻辑）。
//
// delta > 0 补扣（实际用量高于预扣），delta < 0 退还。月额度与窗口都允许越过上限记账
// （clamp 到 0 为止），并同步 reservation.settled_quota，保证看板与审计一致。
func AdjustCodingPlanTaskSettlement(subscriptionId int, requestId string, delta int64) (bool, error) {
	if subscriptionId <= 0 || DB == nil {
		return false, nil
	}
	var sub UserSubscription
	if err := DB.Select("id", "coding_enabled").Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if !sub.CodingEnabled {
		return false, nil
	}
	if delta == 0 {
		return true, nil
	}
	requestId = strings.TrimSpace(requestId)
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", subscriptionId).First(&locked).Error; err != nil {
			return err
		}
		newUsed := max(locked.AmountUsed+delta, 0)
		if err := tx.Model(&UserSubscription{}).Where("id = ?", subscriptionId).Update("amount_used", newUsed).Error; err != nil {
			return err
		}
		if requestId == "" {
			return nil
		}
		var reservation CodingPlanReservation
		err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, subscriptionId).First(&reservation).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		return tx.Model(&CodingPlanReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
			"settled_quota": max(reservation.SettledQuota+delta, 0),
			"updated_at":    common.GetTimestamp(),
		}).Error
	})
	if err != nil {
		return true, err
	}
	if requestId != "" {
		adjustCodingPlanTaskWindowsWithRetry(subscriptionId, requestId, delta)
	}
	return true, nil
}

// codingPlanTaskRefund 记录失败退款需要同步释放的窗口占用（在 Task.RefundFunding 事务内填充）。
type codingPlanTaskRefund struct {
	subscriptionId int
	requestId      string
	quota          int64
}

// captureCodingPlanTaskRefund 在任务退款事务里同步 Coding reservation 的 settled_quota；
// 窗口占用（Redis）不能在数据库事务里改，记录到 state 由事务提交后释放。
func captureCodingPlanTaskRefund(tx *gorm.DB, task *Task, sub *UserSubscription, state *codingPlanTaskRefund) error {
	if task == nil || sub == nil || state == nil || !sub.CodingEnabled {
		return nil
	}
	quota := int64(task.Quota)
	requestId := taskCodingPlanRequestID(task)
	if quota <= 0 || requestId == "" {
		return nil
	}
	var reservation CodingPlanReservation
	err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, sub.Id).First(&reservation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if err := tx.Model(&CodingPlanReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
		"settled_quota": max(reservation.SettledQuota-quota, 0),
		"updated_at":    common.GetTimestamp(),
	}).Error; err != nil {
		return err
	}
	state.subscriptionId = sub.Id
	state.requestId = requestId
	state.quota = quota
	return nil
}

// releaseCodingPlanTaskRefundWindows 在退款事务提交后释放窗口占用；Redis 失败只记日志，
// 月额度与 reservation 已经按退款记账，窗口残留会在窗口滚动时自然消失。
func releaseCodingPlanTaskRefundWindows(state *codingPlanTaskRefund) {
	if state == nil || state.subscriptionId <= 0 || state.requestId == "" || state.quota <= 0 {
		return
	}
	adjustCodingPlanTaskWindowsWithRetry(state.subscriptionId, state.requestId, -state.quota)
}

// 异步终态没有请求上下文，按提交时的 reservation 归因，令牌之后可能已被吊销。
func (p RecordTaskBillingLogParams) WithCodingPlanTask(task *Task) RecordTaskBillingLogParams {
	if task == nil || task.Group != CodingPlanLogGroup {
		return p
	}
	origin := taskCodingPlanRequestID(task)
	p.CodingEventKind = 2
	p.CodingOriginRequestId = origin
	// 缺少 reservation 时只信任任务订阅快照。截点后零订阅的调整不参与历史兜底。
	p.CodingSubscriptionId = max(task.PrivateData.SubscriptionId, 0)
	p.CodingSeatId, p.CodingTokenId = 0, 0
	var r CodingPlanReservation
	var err error
	switch {
	case origin == "":
		err = errors.New("missing execution request ID")
	case DB == nil:
		err = errors.New("database is not initialized")
	default:
		query := DB.Where("request_id = ? AND user_id = ?", origin, task.UserId)
		if p.CodingSubscriptionId > 0 {
			query = query.Where("user_subscription_id = ?", p.CodingSubscriptionId)
		}
		err = query.First(&r).Error
	}
	if err != nil {
		common.SysLog(common.LogText("Coding Plan task attribution unavailable for task %q, request %q: %s", task.TaskID, origin, err.Error()))
		return p
	}
	p.CodingSubscriptionId = r.UserSubscriptionId
	p.CodingSeatId = r.SeatId
	p.CodingTokenId = r.TokenId
	return p
}
