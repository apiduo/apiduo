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

// taskCodingPlanRequestID 返回任务提交时对应的 Coding reservation 请求 id（来自请求执行快照）。
func taskCodingPlanRequestID(task *Task) string {
	if task == nil || task.PrivateData.Execution == nil {
		return ""
	}
	return strings.TrimSpace(task.PrivateData.Execution.RequestID)
}

// Only a pending increase can leave the gate below the durable target.
func (t *Task) pendingSubscription(target int) int {
	if t.BillingSettlePending && target > t.Quota && t.PrivateData.BillingSource == "subscription" {
		return max(t.PrivateData.SubscriptionId, 0)
	}
	return 0
}

// Existing tasks lock task → subscription. Admission never takes a task lock.
func lockPendingSubscription(tx *gorm.DB, id int) error {
	return lockForUpdate(tx).Select("id").First(&UserSubscription{}, id).Error
}

// The task can be observed by a local worker as soon as INSERT commits.
func (t *Task) prepareCodingPlanSubmission(tx *gorm.DB) error {
	requestID := taskCodingPlanRequestID(t)
	if requestID == "" || t.Quota < 0 || t.Quota > math.MaxInt32 {
		return errors.New("invalid Coding Plan task submission")
	}

	if t.PrivateData.SubscriptionId <= 0 {
		return errors.New("invalid Coding Plan task subscription")
	}
	if err := lockPendingSubscription(tx, t.PrivateData.SubscriptionId); err != nil {
		return err
	}
	result := codingReservationAwaitingIntent(tx, requestID).
		Where("user_id = ? AND user_subscription_id = ? AND token_id = ?", t.UserId, t.PrivateData.SubscriptionId, t.PrivateData.CodingTokenId).
		Updates(map[string]any{"settlement_pending": true, "settlement_delta": gorm.Expr("? - reserved_quota", int64(t.Quota)), "intent_at_ms": codingIntentClockExpr()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("Coding Plan task reservation unavailable")
	}
	return nil
}

// Only the matching terminal revision may reuse these audit facts.
type TaskSettlementEvidence struct {
	Revision   int64           `json:"revision"`
	Reason     *common.Message `json:"reason"`
	Saturation map[string]any  `json:"saturation,omitempty"`
}

// A delayed failure may only replace the state it observed, even if the quota has since cycled back.
func MarkTaskPendingSettlement(task *Task, target int) error {
	if task == nil || task.ID <= 0 || target < 0 || target > math.MaxInt32 {
		return errors.New("invalid task settlement")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var stored Task
		if err := lockForUpdate(tx).Select("id", "task_id", "user_id", "private_data", "quota", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").First(&stored, task.ID).Error; err != nil {
			return err
		}
		if stored.UserId != task.UserId || stored.TaskID != task.TaskID || stored.PrivateData.FundingRefunded || stored.PrivateData.RefundPending {
			return errors.New("invalid task settlement state")
		}
		if stored.BillingSettlePending && stored.BillingPendingTarget == target || !stored.BillingSettlePending && stored.Quota == target {
			return nil
		}
		if stored.BillingSettleRevision != task.BillingSettleRevision || stored.Quota != task.Quota ||
			stored.BillingSettlePending != task.BillingSettlePending || stored.BillingPendingTarget != task.BillingPendingTarget {
			return errors.New("task settlement target changed")
		}
		stored.BillingSettlePending = true
		sid := stored.pendingSubscription(target)
		if sid > 0 {
			if err := lockPendingSubscription(tx, sid); err != nil {
				return err
			}
		}
		return tx.Model(&stored).Updates(map[string]any{
			"billing_pending_subscription_id": sid, "billing_pending_target": target, "billing_settle_pending": true, "billing_settle_revision": stored.BillingSettleRevision + 1,
		}).Error
	})
}

func ListPendingTaskSettlements(limit int) ([]Task, error) {
	return ListPendingTaskSettlementsAfter(0, limit)
}

func ListPendingTaskSettlementsAfter(afterID int64, limit int) ([]Task, error) {
	return ListPendingTaskSettlementsContext(context.Background(), afterID, limit)
}

func ListPendingTaskSettlementsContext(ctx context.Context, afterID int64, limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []Task
	err := DB.WithContext(ctx).Select("id", "user_id", "task_id", "quota", "private_data", "properties", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").
		Where("billing_settle_pending = ? AND id > ?", true, afterID).Order("id").Limit(limit).Find(&tasks).Error
	return tasks, err
}

func postCodingTaskUsage(tx *gorm.DB, task *Task, sub *UserSubscription, kind string, delta int64, events *codingGateEvents) error {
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
		if r.SettlementPending || r.Status == CodingReservationStatusReserved || r.Status == CodingReservationStatusRefunded && r.SettledAt == 0 {
			return errors.New("Coding Plan task submission is not settled")
		}
		if r.Status == CodingReservationStatusRefunded && r.SettledQuota == 0 && task.Quota > 0 && delta > 0 {
			return errors.New("Coding Plan task submission was refunded")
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
	if err := postCodingUsageWithProjection(tx, sub, e, nil, r.Id != 0 && delta != 0); err != nil {
		return err
	}
	if r.Id == 0 || delta == 0 {
		return nil
	}
	return events.syncWindow(tx, sub, &r, gateSyncWindow, "")
}

// SettleQuota uses the durable task row as the idempotency boundary, also against a concurrent refund.
func (t *Task) SettleQuota(ctx context.Context, target int) (int, error) {
	return t.SettleQuotaWithLog(ctx, target, nil)
}

func (t *Task) SettleQuotaWithLog(ctx context.Context, target int, reason *common.Message, clamps ...*common.QuotaClamp) (int, error) {
	if t.ID <= 0 || target < 0 || target > math.MaxInt32 {
		return 0, errors.New("invalid task settlement")
	}
	var stored Task
	var token Token
	var delta int
	var fallback bool
	var uncovered int64
	options := taskLogOptionsSnapshot()
	producer := registerLogProducer(Log{RequestId: t.TaskID, UserId: t.UserId}, false, true)
	if producer.expired.Load() {
		return 0, ErrTaskBillingClosed
	}
	at, release := producer.row.CreatedAt, producer.finish
	defer release()
	wallet := false
	var events codingGateEvents
	tokenID, unlock, err := lockTaskToken(context.WithoutCancel(ctx), t.ID)
	if err != nil {
		return 0, err
	}
	defer unlock()
	// 补扣提交到重建之间不得按旧余额预扣。锁序为 Token、钱包、主库行。
	if common.RedisEnabled {
		guard := walletLock(t.UserId)
		guard.Lock()
		defer guard.Unlock()
	}
	err = taskBillingTransaction(DB.WithContext(context.WithoutCancel(ctx)), at, func(tx *gorm.DB) error {
		uncovered = 0
		if err := lockForUpdate(tx).Select("id", "user_id", "task_id", "channel_id", "group", "properties", "quota", "private_data", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").First(&stored, t.ID).Error; err != nil {
			return err
		}
		if stored.PrivateData.TokenId != tokenID {
			return errors.New("task token changed during settlement")
		}
		if stored.UserId != t.UserId || stored.TaskID != t.TaskID || stored.Quota < 0 || stored.PrivateData.FundingRefunded || stored.PrivateData.RefundPending {
			return errors.New("invalid task settlement state")
		}
		if stored.BillingSettlePending {
			if stored.BillingPendingTarget != target || t.BillingSettlePending && stored.BillingSettleRevision != t.BillingSettleRevision {
				return errors.New("task settlement target changed")
			}
		} else if t.BillingSettlePending || stored.BillingSettleRevision != t.BillingSettleRevision {
			if stored.Quota == target {
				return nil
			}
			return errors.New("task settlement target changed")
		}
		delta = target - stored.Quota
		if err := producer.startAdjustment(delta); err != nil {
			return err
		}
		stored.BillingSettleRevision++
		receipt := tx.Statement.Context.Value(taskBillingReceiptKey{}).(*taskBillingReceipt)
		receipt.taskID, receipt.revision = stored.ID, stored.BillingSettleRevision
		receipt.initialTask, receipt.userID = stored.TaskID, stored.UserId
		stored.PrivateData.BillingAttempt = receipt.attempt
		if delta == 0 {
			return tx.Model(&stored).Updates(map[string]any{"billing_pending_subscription_id": 0, "billing_pending_target": 0, "billing_settle_pending": false, "billing_settle_revision": stored.BillingSettleRevision, "private_data": stored.PrivateData}).Error
		}
		data := stored.PrivateData
		if data.BillingSource == "subscription" && data.SubscriptionId > 0 {
			var sub UserSubscription
			if err := lockForUpdate(tx).Where("user_id = ?", stored.UserId).First(&sub, data.SubscriptionId).Error; err != nil {
				return err
			}
			if sub.CodingEnabled {
				if err := postCodingTaskUsage(tx, &stored, &sub, "task_adjust", int64(delta), &events); err != nil {
					return err
				}
			} else {
				// 与上游 1c0b4d647 一致：普通订阅最终结算的正差额封顶到剩余额度，
				// 不再整笔拒绝（否则订阅永远耗不完、后续小预扣持续免费通过），
				// 未覆盖的部分记录日志；负差额仍全额退回并下限到 0。
				charged := int64(delta)
				if charged > 0 {
					limit := int64(math.MaxInt64)
					if sub.AmountTotal > 0 {
						limit = sub.AmountTotal
					}
					room := max(limit-max(sub.AmountUsed, 0), 0)
					if charged > room {
						uncovered = charged - room
						charged = room
						stored.PrivateData.SubscriptionUncovered += int(uncovered)
					}
				}
				if err := tx.Model(&sub).Update("amount_used", max(sub.AmountUsed+charged, 0)).Error; err != nil {
					return err
				}
			}
		} else {
			wallet = true
			result := tx.Unscoped().Model(&User{}).Where("id = ? AND quota <= ?", stored.UserId, common.MaxWalletQuota+min(delta, 0)).Update("quota", gorm.Expr("quota - ?", delta))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("wallet missing or refund exceeds quota limit")
			}
		}
		if data.TokenId > 0 {
			if err := lockForUpdate(tx.Unscoped()).Where("user_id = ?", stored.UserId).First(&token, data.TokenId).Error; err != nil {
				return err
			}
			if token.Key == "" || data.BillingTokenRef != "" && data.BillingTokenRef != AccessTokenFingerprint(token.Key) {
				return errors.New("task token identity mismatch")
			}
			result := tx.Unscoped().Model(&token).Where("user_id = ?", stored.UserId).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta), "accessed_time": common.GetTimestamp()})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", stored.UserId).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", stored.GetBillingChannelId()).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
			return err
		}
		// Updates also assigns the new quota and clears pending in stored.
		before := stored
		result := tx.Model(&stored).Where("quota = ?", stored.Quota).Updates(map[string]any{"quota": target, "private_data": stored.PrivateData, "billing_settle_revision": stored.BillingSettleRevision, "billing_pending_subscription_id": 0, "billing_pending_target": 0, "billing_settle_pending": false})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("task quota changed during settlement")
		}
		var err error
		fallback, err = enqueueTaskBillingDelta(tx, &before, token.Name, delta, reason, clamps, options, at)
		return err
	})
	release()
	if wallet && common.RedisEnabled {
		refreshWalletLocked(stored.UserId)
	}
	if err != nil {
		if token.Id > 0 {
			distrustTokenQuota(token.Id)
		}
		return 0, err
	}
	if wallet {
		// 负差额把钱退回钱包可能恢复提醒阈值；无标记时内部快速返回。
		rearmWalletQuotaReminderIfRecovered(stored.UserId)
	}
	if uncovered > 0 {
		common.SysLog(common.LogText("subscription %d exhausted at settlement, %d quota of the final delta uncovered", stored.PrivateData.SubscriptionId, uncovered))
	}
	if token.Id > 0 {
		syncTokenQuotaLocked(token.Id, token.Key, -delta)
	}
	t.BillingPendingSubscriptionId = 0
	t.Quota, t.BillingPendingTarget, t.BillingSettlePending = target, 0, false
	t.BillingSettleRevision = stored.BillingSettleRevision
	if delta == 0 {
		return 0, nil
	}
	if fallback {
		common.SysLog(common.LogText("WARN task %s settled without usage tokens (reserved %d, settled %d)", stored.TaskID, target-delta, target))
	}
	t.PrivateData.BillingAttempt = stored.PrivateData.BillingAttempt
	t.PrivateData.Settlement = stored.PrivateData.Settlement
	t.Group = stored.Group
	t.ChannelId = stored.ChannelId
	t.PrivateData.BillingChannelId = stored.PrivateData.BillingChannelId
	t.PrivateData.SubscriptionId = stored.PrivateData.SubscriptionId
	t.PrivateData.TokenId = stored.PrivateData.TokenId
	t.PrivateData.CodingSeatId = stored.PrivateData.CodingSeatId
	t.PrivateData.CodingTokenId = stored.PrivateData.CodingTokenId
	t.PrivateData.Execution = stored.PrivateData.Execution
	t.PrivateData.SubscriptionUncovered = stored.PrivateData.SubscriptionUncovered
	if !wallet {
		events.apply()
	}
	return delta, nil
}

// Each credit and its checkpoint commit together under the task row lock.
func (t *Task) updateRefund(ctx context.Context, at int64, adjust func(*gorm.DB, *Task) error) error {
	var stored Task
	err := taskBillingTransaction(DB.WithContext(ctx), at, func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id", "task_id", "user_id", "channel_id", "group", "properties", "quota", "private_data", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").First(&stored, t.ID).Error; err != nil {
			return err
		}
		if stored.Quota == 0 && !stored.BillingSettlePending {
			return nil
		}
		if stored.Quota < 0 {
			return errors.New("task refund quota cannot be negative")
		}
		if stored.Quota == 0 {
			// A pending increase from zero must not survive an explicit refund.
			stored.PrivateData.FundingRefunded = true
			stored.PrivateData.RefundPending = false
		} else if err := adjust(tx, &stored); err != nil {
			return err
		}
		// 资金退款后不再重试原目标（含零目标）。
		stored.BillingPendingTarget, stored.BillingSettlePending = 0, false
		stored.BillingSettleRevision++
		receipt := tx.Statement.Context.Value(taskBillingReceiptKey{}).(*taskBillingReceipt)
		receipt.taskID, receipt.revision = stored.ID, stored.BillingSettleRevision
		receipt.initialTask, receipt.userID = stored.TaskID, stored.UserId
		stored.PrivateData.BillingAttempt = receipt.attempt
		return tx.Model(&stored).Select("quota", "private_data", "billing_pending_subscription_id", "billing_pending_target", "billing_settle_pending", "billing_settle_revision").Updates(&stored).Error
	})
	if err == nil {
		t.BillingPendingSubscriptionId = 0
		t.UserId, t.ChannelId = stored.UserId, stored.ChannelId
		t.Quota, t.PrivateData, t.BillingPendingTarget, t.BillingSettlePending = stored.Quota, stored.PrivateData, 0, false
		t.BillingSettleRevision = stored.BillingSettleRevision
	}
	return err
}

// codingPlanTaskRefund 记录失败退款需要同步释放的窗口占用（在 Task.RefundFunding 事务内填充）。
type codingPlanTaskRefund struct {
	events codingGateEvents
}

func captureCodingPlanTaskRefund(tx *gorm.DB, task *Task, sub *UserSubscription, state *codingPlanTaskRefund) error {
	if task == nil || sub == nil || state == nil || !sub.CodingEnabled {
		return nil
	}
	return postCodingTaskUsage(tx, task, sub, "task_refund", -int64(task.Quota), &state.events)
}

func releaseCodingPlanTaskRefundWindows(state *codingPlanTaskRefund) {
	if state != nil {
		state.events.apply()
	}
}

// 异步终态没有请求上下文，按提交时的 reservation 归因，令牌之后可能已被吊销。
func (p RecordTaskBillingLogParams) WithCodingPlanTask(task *Task) RecordTaskBillingLogParams {
	out, err := p.withCodingPlanTask(DB, task)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan task attribution unavailable for task %q, request %q: %s", task.TaskID, out.CodingOriginRequestId, err.Error()))
	}
	return out
}

func (p RecordTaskBillingLogParams) withCodingPlanTask(db *gorm.DB, task *Task) (RecordTaskBillingLogParams, error) {
	if task == nil || task.Group != CodingPlanLogGroup {
		return p, nil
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
	case db == nil:
		err = errors.New("database is not initialized")
	default:
		query := db.Where("request_id = ? AND user_id = ?", origin, task.UserId)
		if p.CodingSubscriptionId > 0 {
			query = query.Where("user_subscription_id = ?", p.CodingSubscriptionId)
		}
		err = query.First(&r).Error
	}
	if err != nil {
		return p, err
	}
	p.CodingSubscriptionId = r.UserSubscriptionId
	p.CodingSeatId = r.SeatId
	p.CodingTokenId = r.TokenId
	return p, nil
}
