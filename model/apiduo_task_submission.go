package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type taskLogOptions struct{ consume, export bool }

func taskLogOptionsSnapshot() taskLogOptions {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return taskLogOptions{common.LogConsumeEnabled, common.DataExportEnabled}
}

type taskSubmissionKey struct{}
type taskSubmission struct {
	options taskLogOptions
	entry   *Log
}

// Freeze the request-only fields before taking database locks. The report hook
// still needs the settlement parameters when consume logging is off.
func WithTaskConsumption(c *gin.Context, userID int, params RecordConsumeLogParams) context.Context {
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	s := taskSubmission{options: taskLogOptionsSnapshot()}
	if s.options.consume {
		s.entry = buildConsumeLog(c, userID, params)
	}
	return context.WithValue(c.Request.Context(), taskSubmissionKey{}, s)
}

func (t *Task) DeliverSubmissionLog(ctx context.Context) {
	if s, ok := ctx.Value(taskSubmissionKey{}).(taskSubmission); ok && !s.options.consume {
		return
	}
	t.DeliverBillingLogs(0)
}

// A generated id alone is not proof of COMMIT. Only a confirmed rollback
// permits the already-streamed, rowless fallback to increment counters.
func (t *Task) SubmissionCommitted() bool {
	if t.ID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var stored Task
	q := DB.WithContext(ctx).Select("id").Where("id = ? AND task_id = ? AND user_id = ?", t.ID, t.TaskID, t.UserId).Limit(1).Find(&stored)
	if q.Error != nil {
		common.SysError(common.LogText("Task insert outcome unknown for task %d: %s", t.ID, q.Error.Error()))
		return false
	}
	if q.RowsAffected == 0 {
		t.ID = 0
		return false
	}
	return true
}

func (t *Task) insertSubmission(db *gorm.DB, omitColumns ...string) error {
	if t.Quota < 0 || t.Quota > math.MaxInt32 {
		return errors.New("invalid task submission quota")
	}
	s, prepared := db.Statement.Context.Value(taskSubmissionKey{}).(taskSubmission)
	if !prepared {
		s.options = taskLogOptionsSnapshot()
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if t.PrivateData.CodingTokenId > 0 && t.PrivateData.BillingSource == "subscription" {
			if err := t.prepareCodingPlanSubmission(tx); err != nil {
				return err
			}
		}
		if err := tx.Omit(omitColumns...).Create(t).Error; err != nil {
			return err
		}
		// The task primary key is the receipt for both counters, even in batch mode.
		channel := t.GetBillingChannelId()
		if err := tx.Model(&User{}).Where("id = ?", t.UserId).Updates(map[string]any{
			"used_quota":    gorm.Expr("used_quota + ?", t.Quota),
			"request_count": gorm.Expr("request_count + 1"),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel).Update("used_quota", gorm.Expr("used_quota + ?", t.Quota)).Error; err != nil {
			return err
		}
		if !s.options.consume {
			return nil
		}
		entry := s.entry
		if entry == nil {
			// Non-HTTP submissions have only the persisted billing snapshot.
			other := TaskBillingOther(t)
			if t.Status == TaskStatusSuccess || t.Status == TaskStatusFailure {
				other.SetPublic("task_sync", true)
			}
			entry = &Log{UserId: t.UserId, Type: LogTypeConsume, CreatedAt: common.GetTimestamp(), Group: t.Group,
				ChannelId: channel, TokenId: t.PrivateData.TokenId, ModelName: t.Properties.OriginModelName, RequestId: taskCodingPlanRequestID(t)}
			if bc := t.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
				entry.ModelName = bc.OriginModelName
			}
			if err := tx.Model(&User{}).Where("id = ?", t.UserId).Pluck("username", &entry.Username).Error; err != nil {
				return err
			}
			if entry.TokenId > 0 {
				if err := tx.Model(&Token{}).Where("id = ? AND user_id = ?", entry.TokenId, t.UserId).Pluck("name", &entry.TokenName).Error; err != nil {
					return err
				}
			}
			entry.Content = other.setContent([]*common.Message{common.NewMessage("Action {{action}}", map[string]any{"action": t.Action})})
			entry.Other = other.JSONString()
		}
		if entry.RequestId == "" {
			entry.RequestId = taskCodingPlanRequestID(t)
		}
		entry.Quota = t.Quota
		ensureLogRequestId(entry)
		if t.Group == CodingPlanLogGroup && t.PrivateData.CodingTokenId > 0 && entry.CodingEventKind == 0 {
			entry.CodingSubscriptionId, entry.CodingSeatId, entry.CodingTokenId = t.PrivateData.SubscriptionId, t.PrivateData.CodingSeatId, t.PrivateData.CodingTokenId
			entry.CodingEventKind, entry.CodingOriginRequestId = 1, entry.RequestId
		}
		key := fmt.Sprintf("task_initial:%d", t.ID)
		return enqueueTaskLog(tx, t, key, taskBillingPayload{Delta: *entry, InitialRequestID: entry.RequestId, Export: s.options.export})
	})
}

func enqueueTaskRefund(tx *gorm.DB, t *Task, tokenName, reason string) error {
	key := fmt.Sprintf("task_refund:%d:%d", t.ID, t.BillingSettleRevision+1)
	entry, err := taskBillingEntry(tx, t, tokenName)
	if err != nil {
		return err
	}
	entry.RequestId, entry.Type, entry.Quota = key, LogTypeRefund, t.Quota
	other := TaskBillingOther(t)
	other.SetPublic("task_id", t.TaskID)
	other.SetPublic("reason", reason)
	entry.Other = other.JSONString()
	return enqueueTaskLog(tx, t, key, taskBillingPayload{Delta: entry})
}
