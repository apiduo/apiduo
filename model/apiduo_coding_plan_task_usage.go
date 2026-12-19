package model

import (
	"context"
	"errors"
	"math"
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

// AdjustCodingPlanTaskSettlement is retained for callers without a task snapshot.
func AdjustCodingPlanTaskSettlement(subscriptionId int, requestId string, delta int64) (bool, error) {
	if subscriptionId <= 0 || DB == nil {
		return false, nil
	}
	handled := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).First(&sub, subscriptionId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		handled = sub.CodingEnabled
		if !handled || delta == 0 {
			return nil
		}
		task := &Task{UserId: sub.UserId, PrivateData: TaskPrivateData{Execution: &TaskExecutionSnapshot{RequestID: requestId}}}
		return postCodingTaskUsage(tx, task, &sub, "task_adjust", delta)
	})
	if handled && err == nil {
		adjustCodingPlanTaskWindowsWithRetry(subscriptionId, requestId, delta)
	}
	return handled, err
}

func postCodingTaskUsage(tx *gorm.DB, task *Task, sub *UserSubscription, kind string, delta int64) error {
	requestID := taskCodingPlanRequestID(task)
	var r CodingPlanReservation
	if requestID != "" {
		if err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestID, sub.Id).Limit(1).Find(&r).Error; err != nil {
			return err
		}
	}
	if r.Id != 0 {
		if r.UserId != 0 && r.UserId != sub.UserId {
			return errors.New("task reservation owner mismatch")
		}
		if r.Status == CodingReservationStatusReserved {
			return errors.New("Coding Plan task submission is not settled")
		}
		if delta > 0 && r.SettledQuota > math.MaxInt64-delta {
			return errors.New("Coding Plan quota overflow")
		}
		delta = max(delta, -r.SettledQuota)
		r.SettledQuota += delta
		r.Revision++
		if err := tx.Save(&r).Error; err != nil {
			return err
		}
	} else {
		r.RequestId = requestID
		r.ModelName = task.Properties.OriginModelName
		r.TokenId = task.PrivateData.CodingTokenId
		r.SeatId = task.PrivateData.CodingSeatId
		var count int64
		if err := tx.Model(&CodingPlanUsageEvent{}).Where("user_subscription_id = ? AND task_id = ?", sub.Id, task.TaskID).Count(&count).Error; err != nil {
			return err
		}
		r.Revision = int(count) + 1
	}
	e := codingEvent(sub, &r, kind, task.TaskID)
	e.SettledDelta = delta
	return postCodingUsage(tx, sub, e)
}

// SettleQuota uses the durable task row as the idempotency boundary, also against a concurrent refund.
func (t *Task) SettleQuota(ctx context.Context, target int) (int, error) {
	if t.ID <= 0 || target < 0 || target > math.MaxInt32 {
		return 0, errors.New("invalid task settlement")
	}
	var stored Task
	var token Token
	var delta int
	wallet, coding := false, false
	err := DB.WithContext(context.WithoutCancel(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id", "user_id", "task_id", "channel_id", "group", "properties", "quota", "private_data").First(&stored, t.ID).Error; err != nil {
			return err
		}
		if stored.UserId != t.UserId || stored.TaskID != t.TaskID || stored.Quota < 0 || stored.PrivateData.FundingRefunded || stored.PrivateData.RefundPending {
			return errors.New("invalid task settlement state")
		}
		delta = target - stored.Quota
		if delta == 0 {
			return nil
		}
		data := stored.PrivateData
		if data.BillingSource == "subscription" && data.SubscriptionId > 0 {
			var sub UserSubscription
			if err := lockForUpdate(tx).Where("user_id = ?", stored.UserId).First(&sub, data.SubscriptionId).Error; err != nil {
				return err
			}
			if sub.CodingEnabled {
				coding = true
				if err := postCodingTaskUsage(tx, &stored, &sub, "task_adjust", int64(delta)); err != nil {
					return err
				}
			} else {
				if delta > 0 && (sub.AmountUsed > math.MaxInt64-int64(delta) || sub.AmountTotal > 0 && sub.AmountTotal-sub.AmountUsed < int64(delta)) {
					return errors.New("subscription used exceeds total")
				}
				if err := tx.Model(&sub).Update("amount_used", max(0, sub.AmountUsed+int64(delta))).Error; err != nil {
					return err
				}
			}
		} else {
			wallet = true
			result := tx.Model(&User{}).Where("id = ? AND quota <= ?", stored.UserId, common.MaxWalletQuota+min(delta, 0)).Update("quota", gorm.Expr("quota - ?", delta))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("wallet missing or refund exceeds quota limit")
			}
		}
		if data.TokenId > 0 {
			err := lockForUpdate(tx).Where("user_id = ?", stored.UserId).First(&token, data.TokenId).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				if err := tx.Model(&token).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta), "accessed_time": common.GetTimestamp()}).Error; err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&User{}).Where("id = ?", stored.UserId).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", stored.GetBillingChannelId()).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
			return err
		}
		result := tx.Model(&stored).Where("quota = ?", stored.Quota).Update("quota", target)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("task quota changed during settlement")
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	t.Quota = target
	if delta == 0 {
		return 0, nil
	}
	t.Group = stored.Group
	t.ChannelId = stored.ChannelId
	t.PrivateData.BillingChannelId = stored.PrivateData.BillingChannelId
	t.PrivateData.SubscriptionId = stored.PrivateData.SubscriptionId
	t.PrivateData.TokenId = stored.PrivateData.TokenId
	t.PrivateData.CodingSeatId = stored.PrivateData.CodingSeatId
	t.PrivateData.CodingTokenId = stored.PrivateData.CodingTokenId
	t.PrivateData.Execution = stored.PrivateData.Execution
	if wallet {
		if err := cacheDecrUserQuota(stored.UserId, int64(delta)); err != nil {
			common.SysError(common.LogText("Task wallet cache adjustment failed: %s", err.Error()))
		}
	} else if coding {
		adjustCodingPlanTaskWindowsWithRetry(stored.PrivateData.SubscriptionId, taskCodingPlanRequestID(&stored), int64(delta))
	}
	if token.Id > 0 && common.RedisEnabled {
		if _, err := cacheApplyTokenQuotaDelta(token.Id, token.Key, -int64(delta)); err != nil {
			common.SysError(common.LogText("Task token cache adjustment failed: %s", err.Error()))
		}
	}
	return delta, nil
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
	if err := postCodingTaskUsage(tx, task, sub, "task_refund", -quota); err != nil {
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
	// 缺少 reservation 时只使用任务创建时的归属快照。
	p.CodingSubscriptionId = max(task.PrivateData.SubscriptionId, 0)
	p.CodingSeatId, p.CodingTokenId = task.PrivateData.CodingSeatId, task.PrivateData.CodingTokenId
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
