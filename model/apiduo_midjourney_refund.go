package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"gorm.io/gorm"
)

// 失败终态、两侧退款、统计及日志意图共用一次提交。旧任务主键用负值隔离普通任务的 outbox 命名空间。
func (task *Midjourney) RefundWithLog(ctx context.Context, fromStatus *string, modelName, reason string) error {
	if task.Quota == 0 {
		return nil
	}
	if task.Id <= 0 || task.UserId <= 0 || task.Quota < 0 || task.MjId == "" {
		return errors.New("invalid legacy refund")
	}
	key := fmt.Sprintf("mj_refund:%d", task.Id)
	p := registerLogProducer(Log{UserId: task.UserId, RequestId: key}, false, true)
	defer p.finish()
	if p.expired.Load() {
		return ErrTaskBillingClosed
	}
	if task.TokenId > 0 {
		g := tokenStateLock(task.TokenId)
		g.Lock()
		defer g.Unlock()
		if err := reconcileTokenLocked(task.TokenId); err != nil {
			return err
		}
	}
	wallet := walletLock(task.UserId)
	wallet.Lock()
	defer wallet.Unlock()
	amount := task.Quota
	var token Token
	var updated, superseded bool
	evidence := wsmanager.SessionInfo{
		Kind: "task", Phase: "midjourney_refund", RequestID: task.MjId, UserID: task.UserId, TokenID: task.TokenId,
		ChannelID: task.GetBillingChannelId(), Started: p.row.CreatedAt, Prepaid: amount, Attempted: -amount,
		Source: "wallet", Funding: "not_attempted", Token: "not_attempted", LogState: "pending",
	}
	err := taskBillingTransaction(DB.WithContext(ctx), p.row.CreatedAt, func(tx *gorm.DB) error {
		var stored Midjourney
		if err := lockForUpdate(tx).Where("id=? AND user_id=? AND mj_id=?", task.Id, task.UserId, task.MjId).Take(&stored).Error; err != nil {
			return err
		}
		if stored.BillingIntent != "" {
			return errMidjourneyPending
		}
		if stored.Quota == 0 {
			return nil
		}
		if fromStatus != nil && stored.Status != *fromStatus {
			superseded = true
			return nil
		}
		if stored.Quota != amount || stored.TokenId != task.TokenId || stored.GetBillingChannelId() != task.GetBillingChannelId() {
			return errors.New("legacy refund identity changed")
		}
		if err := p.startAdjustment(-amount); err != nil {
			return err
		}
		var user User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "username").Take(&user, stored.UserId).Error; err != nil {
			return err
		}
		if stored.TokenId > 0 {
			if err := lockForUpdate(tx.Unscoped()).Where("user_id=?", stored.UserId).Select("id", "key", "name").Take(&token, stored.TokenId).Error; err != nil {
				return err
			}
		}
		if stored.TokenId > 0 && stored.BillingTokenRef != "" && stored.BillingTokenRef != AccessTokenFingerprint(token.Key) {
			return errors.New("legacy refund credential mismatch")
		}
		if err := common.ValidateWalletQuota(amount); err != nil {
			return err
		}
		evidence.FundingAttempt = -amount
		result := tx.Unscoped().Model(&User{}).Where("id=? AND quota<=?", user.Id, common.MaxWalletQuota-amount).Updates(map[string]any{"quota": gorm.Expr("quota + ?", amount), "used_quota": gorm.Expr("used_quota - ?", amount)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWalletQuotaLimitExceeded
		}
		if token.Id > 0 {
			evidence.TokenAttempt = -amount
			result = tx.Unscoped().Model(&Token{}).Where("id=? AND user_id=?", token.Id, user.Id).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", amount), "used_quota": gorm.Expr("used_quota - ?", amount), "accessed_time": common.GetTimestamp()})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		if err := tx.Model(&Channel{}).Where("id=?", stored.GetBillingChannelId()).Update("used_quota", gorm.Expr("used_quota - ?", amount)).Error; err != nil {
			return err
		}
		next := stored
		if fromStatus != nil {
			next = *task
			next.BillingIntent, next.BillingTokenRef = "", stored.BillingTokenRef
		}
		next.Quota = 0
		result = tx.Model(&next).Where("quota=? AND status=?", amount, stored.Status).Select("*").Updates(&next)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("legacy refund already claimed")
		}
		other := NewLogOther()
		other.SetPublic("task_id", stored.MjId)
		other.SetPublic("reason", reason)
		entry := Log{CreatedAt: p.row.CreatedAt, RequestId: key, Type: LogTypeRefund, UserId: user.Id, Username: user.Username, TokenId: token.Id, TokenName: token.Name, Quota: amount, ChannelId: stored.GetBillingChannelId(), ModelName: modelName}
		entry.Content = other.setContent(nil)
		entry.Other = other.JSONString()
		updated = true
		return saveTaskLogIntent(tx, -int64(stored.Id), key, taskBillingPayload{Delta: entry, NodeName: common.NodeName})
	})
	if superseded || errors.Is(err, ErrTaskBillingClosed) || errors.Is(err, errMidjourneyPending) {
		return err
	}
	if err != nil {
		status := "rolled_back"
		if outcome := TaskTransactionOutcome(err); outcome == TaskCommitPending || outcome == TaskCommitConflict {
			status = "unknown"
			if token.Id > 0 {
				distrustTokenQuota(token.Id)
			}
			if common.RedisEnabled {
				refreshWalletLocked(task.UserId)
			}
		}
		evidence.FundingFlush, evidence.TokenFlush = status, status
		if evidence.FundingAttempt != 0 {
			evidence.Funding = status
		}
		if evidence.TokenAttempt != 0 {
			evidence.Token = status
		}
		RecordBillingGap(evidence)
		return err
	}
	task.Quota = 0
	if updated {
		if common.RedisEnabled {
			refreshWalletLocked(task.UserId)
		}
		if token.Id > 0 {
			syncTokenQuotaLocked(token.Id, token.Key, amount)
		}
	}
	return nil
}

func (task *Midjourney) DeliverRefundLog() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := flushTaskBillingLogs(ctx, DB.Where("event_key = ?", fmt.Sprintf("mj_refund:%d", task.Id)), 1); err != nil {
		common.SysError(common.LogText("Midjourney refund outbox pending for task %d: %s", task.Id, err.Error()))
	}
}
