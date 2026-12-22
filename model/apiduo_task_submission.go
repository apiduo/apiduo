package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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
	options    taskLogOptions
	entry      *Log
	release    func()
	stopCancel func() bool
	closed     bool
}

// Freeze the request-only fields before taking database locks. The report hook
// still needs the settlement parameters when consume logging is off.
func WithTaskConsumption(c *gin.Context, userID int, params RecordConsumeLogParams) context.Context {
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	s := taskSubmission{options: taskLogOptionsSnapshot()}
	if s.options.consume {
		at, release := beginTaskLogProducer(Log{Type: LogTypeConsume, UserId: userID, Quota: params.Quota, RequestId: c.GetString(common.RequestIdKey)})
		if at == 0 {
			s.closed = true
			return context.WithValue(c.Request.Context(), taskSubmissionKey{}, s)
		}
		s.release = release
		// 从构造到事务只持有一份登记。若请求放弃提交，由取消回调释放。
		defer func() {
			if s.stopCancel == nil {
				release()
			}
		}()
		s.entry = buildConsumeLog(c, userID, params, at)
		s.stopCancel = context.AfterFunc(c.Request.Context(), release)
	}
	return context.WithValue(c.Request.Context(), taskSubmissionKey{}, s)
}

func (t *Task) DeliverSubmissionLog(ctx context.Context) {
	if s, ok := ctx.Value(taskSubmissionKey{}).(taskSubmission); ok && !s.options.consume {
		return
	}
	t.DeliverBillingLogs(0)
}

func (t *Task) submissionReceipt() taskBillingReceipt {
	return taskBillingReceipt{
		key: fmt.Sprintf("task_initial:%d", t.ID), taskID: t.ID, initialTask: t.TaskID, userID: t.UserId,
		probeTask: !t.PrivateData.SubmissionLogged, initial: true, attempt: t.PrivateData.SubmissionAttempt,
		requestID: t.PrivateData.SubmissionRequest, at: t.PrivateData.SubmissionTime,
	}
}

// 保留旧 bool 入口。只有锁定探测证实回滚才清空 ID。
func (t *Task) SubmissionCommitted() bool {
	if t.ID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	state, err := t.submissionReceipt().waitForCommit(ctx)
	if err != nil {
		common.SysError(common.LogText("Submission outcome unresolved for task %d", t.ID))
	}
	if state == TaskRolledBack {
		t.ID = 0
	}
	return state == TaskCommitted
}

type submissionDecisionKey struct{}
type SubmissionDecision struct {
	release                                       func()
	marker                                        string
	requestID                                     string
	streamed                                      bool
	task                                          *Task
	disputed                                      bool
	prepaid, tokenPrepaid                         int
	fundingConfirmed, tokenConfirmed, stageFailed bool
}

// HTTP 持有原生产者直到完成资金与消费日志交接，不在后台保留可被复用的 Gin Context。
func TrackSubmissionDecision(ctx context.Context, requestID string, streamed bool) (context.Context, *SubmissionDecision) {
	d := &SubmissionDecision{requestID: requestID, streamed: streamed}
	return context.WithValue(ctx, submissionDecisionKey{}, d), d
}

func (d *SubmissionDecision) Close() {
	if d.release != nil {
		defer d.release()
	}
	if d.marker != "" {
		logReplayBlocked.Store(true)
		common.SysError(common.LogText("Submission requires reconciliation: %s", d.marker))
	}
}

func (d *SubmissionDecision) SetReservation(funding, token int) {
	d.prepaid, d.tokenPrepaid = funding, token
}

// 只追加已确认阶段，崩溃后以最后一条完整记录为核对起点，不自动重放资金增量。
func (d *SubmissionDecision) Checkpoint(stage string) {
	if d.marker == "" {
		return
	}
	file, err := os.OpenFile(d.marker, os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		_, err = fmt.Fprintf(file, "stage=%s at=%d\n", stage, common.GetTimestamp())
		err = errors.Join(err, file.Sync(), file.Close())
	}
	if err != nil {
		d.stageFailed = true
		common.SysError(common.LogText("Task submission checkpoint failed (request_id=%q stage=%s)", d.requestID, stage))
	}
}

func (d *SubmissionDecision) ConfirmFunding() error {
	if !d.disputed || d.fundingConfirmed {
		return nil
	}
	if d.task.PrivateData.BillingSource != "subscription" {
		if err := FlushSubmissionWallet(d.task.UserId); err != nil {
			d.Checkpoint("funding_unconfirmed")
			return err
		}
	}
	d.fundingConfirmed = true
	d.Checkpoint("funding_confirmed")
	return nil
}

func (d *SubmissionDecision) ConfirmToken() error {
	if !d.disputed || d.tokenConfirmed {
		return nil
	}
	if err := FlushSubmissionToken(d.task.PrivateData.TokenId); err != nil {
		d.Checkpoint("token_unconfirmed")
		return err
	}
	d.tokenConfirmed = true
	d.Checkpoint("token_confirmed")
	return nil
}

func (d *SubmissionDecision) Complete() {
	if !d.disputed {
		return
	}
	err := errors.Join(d.ConfirmFunding(), d.ConfirmToken())
	if err != nil {
		common.SysError(common.LogText("Task submission balances unconfirmed (request_id=%q): %s", d.requestID, err.Error()))
		return
	}
	if d.marker == "" || d.stageFailed {
		return
	}
	d.Checkpoint("complete")
	if d.stageFailed {
		return
	}
	if err := os.Remove(d.marker); err != nil && !os.IsNotExist(err) {
		return
	}
	d.marker = ""
}

func (d *SubmissionDecision) Pending() bool { return d.disputed }

func (d *SubmissionDecision) retain(r taskBillingReceipt) {
	if d.disputed {
		return
	}
	d.disputed = true
	t := d.task
	name := "log-gap-submission-" + common.GetUUID() + ".pending"
	note := fmt.Sprintf("event=%q request_id=%q task_pk=%d task_id=%q user_id=%d token_id=%d channel_id=%d quota=%d source=%q subscription_id=%d streamed=%t created_at=%d prepaid=%d token_prepaid=%d final=%d attempt=%q stage=commit_unknown\n", r.key, d.requestID, t.ID, t.TaskID, t.UserId, t.PrivateData.TokenId, t.GetBillingChannelId(), t.Quota, t.PrivateData.BillingSource, t.PrivateData.SubscriptionId, d.streamed, r.at, d.prepaid, d.tokenPrepaid, t.Quota, r.attempt)
	for _, dir := range logGapDirectories() {
		if persistLogGap(dir, name, note) == nil {
			d.marker = filepath.Join(dir, name)
			break
		}
	}
	if d.marker == "" {
		logReplayBlocked.Store(true)
		common.SysError(common.LogText("Cannot persist pending submission: %s", note))
	}
}

// 回执未决期间保留请求调用栈和预扣，独立限时探测；进程关闭后由持久证据阻断自动出账。
func (d *SubmissionDecision) Resolve(t *Task, err error) TaskCommitOutcome {
	var pending *pendingTaskCommit
	if err == nil {
		return TaskCommitted
	}
	if errors.Is(err, ErrTaskReceiptConflict) {
		return TaskCommitConflict
	}
	if !errors.As(err, &pending) {
		// 已进入 COMMIT 复核且未返回未决错误，说明唯一键探测已确认回滚。
		if d.disputed {
			t.ID = 0
			return TaskRolledBack
		}
		if t.ID <= 0 {
			return TaskRolledBack
		}
		// 驱动/回调报错可能发生在主库已经接受写入以后。探测前保留任务身份。
		r := t.submissionReceipt()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		state, _ := r.waitForCommit(ctx)
		cancel()
		if state == TaskCommitConflict {
			d.retain(r)
			return state
		}
		if state == TaskCommitted {
			return state
		}
		if state == TaskRolledBack {
			t.ID = 0
			return state
		}
		pending = &pendingTaskCommit{receipt: r, cause: err}
	}
	r := pending.receipt
	if d.release == nil {
		_, d.release = beginTaskLogProducer(Log{UserId: t.UserId, CreatedAt: r.at, RequestId: d.requestID, Quota: t.Quota, Type: LogTypeConsume})
	}
	d.retain(r)
	for !logWriterShuttingDown.Load() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		state, probeErr := r.waitForCommit(ctx)
		cancel()
		if probeErr == nil && state != TaskCommitPending {
			taskLogProducers.Lock()
			delete(taskLogProducers.unresolved, r.attempt)
			taskLogProducers.Unlock()
			if state == TaskRolledBack {
				t.ID = 0
			}
			return state
		}
		time.Sleep(250 * time.Millisecond)
	}
	return TaskCommitPending
}

func (t *Task) insertSubmission(db *gorm.DB, omitColumns ...string) error {
	if d, ok := db.Statement.Context.Value(submissionDecisionKey{}).(*SubmissionDecision); ok {
		d.task = t
	}
	s, prepared := db.Statement.Context.Value(taskSubmissionKey{}).(taskSubmission)
	if !prepared {
		s.options = taskLogOptionsSnapshot()
	}
	if s.closed {
		return errors.New("task log admission closed")
	}
	var at int64
	if !s.options.consume {
		taskLogProducers.Lock()
		at = taskLogProducers.now()
		taskLogProducers.Unlock()
	} else {
		if s.entry != nil {
			snapshot := *s.entry
			s.entry = &snapshot
			at = s.entry.CreatedAt
		}
		var release func()
		if s.stopCancel != nil && s.stopCancel() {
			release = s.release
		} else {
			at, release = beginTaskLogProducer(Log{Type: LogTypeConsume, UserId: t.UserId, Quota: t.Quota, RequestId: t.TaskID, CreatedAt: at})
			if at == 0 {
				return errors.New("task log admission closed")
			}
		}
		if d, ok := db.Statement.Context.Value(submissionDecisionKey{}).(*SubmissionDecision); ok {
			d.release = release
		} else {
			defer release()
		}
	}
	if t.Quota < 0 || t.Quota > math.MaxInt32 {
		return errors.New("invalid task submission quota")
	}
	return taskBillingTransaction(db, at, func(tx *gorm.DB) error {
		if t.PrivateData.CodingTokenId > 0 && t.PrivateData.BillingSource == "subscription" {
			if err := t.prepareCodingPlanSubmission(tx); err != nil {
				return err
			}
		}
		r := tx.Statement.Context.Value(taskBillingReceiptKey{}).(*taskBillingReceipt)
		r.initial, r.initialTask, r.userID = true, t.TaskID, t.UserId
		r.requestID = taskCodingPlanRequestID(t)
		if s.entry != nil && s.entry.RequestId != "" {
			r.requestID = s.entry.RequestId
		}
		if r.requestID == "" {
			if d, ok := db.Statement.Context.Value(submissionDecisionKey{}).(*SubmissionDecision); ok {
				r.requestID = d.requestID
			}
		}
		if r.requestID == "" {
			r.requestID = common.NewRequestId()
		}
		t.PrivateData.SubmissionLogged = s.options.consume
		t.PrivateData.SubmissionAttempt, t.PrivateData.SubmissionRequest, t.PrivateData.SubmissionTime = r.attempt, r.requestID, r.at
		if err := tx.Omit(omitColumns...).Create(t).Error; err != nil {
			return err
		}
		// The task primary key is the receipt for both counters, even in batch mode.
		channel := t.GetBillingChannelId()
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", t.UserId).Updates(map[string]any{
			"used_quota":    gorm.Expr("used_quota + ?", t.Quota),
			"request_count": gorm.Expr("request_count + 1"),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel).Update("used_quota", gorm.Expr("used_quota + ?", t.Quota)).Error; err != nil {
			return err
		}
		if !s.options.consume {
			*r = t.submissionReceipt()
			return nil
		}
		entry := s.entry
		if entry == nil {
			// Non-HTTP submissions have only the persisted billing snapshot.
			other := TaskBillingOther(t)
			if t.Status == TaskStatusSuccess || t.Status == TaskStatusFailure {
				other.SetPublic("task_sync", true)
			}
			entry = &Log{UserId: t.UserId, Type: LogTypeConsume, CreatedAt: at, Group: t.Group,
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
		entry.RequestId = r.requestID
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

func enqueueTaskRefund(tx *gorm.DB, t *Task, tokenName, reason string, at int64) error {
	key := fmt.Sprintf("task_refund:%d:%d", t.ID, t.BillingSettleRevision+1)
	entry, err := taskBillingEntry(tx, t, tokenName, at)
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

// 等待回执可能跨账期，流式回滚补记必须使用提交前的事件时间与实际额度。
func RecordStreamedRollback(ctx context.Context, t *Task) error {
	s, ok := ctx.Value(taskSubmissionKey{}).(taskSubmission)
	if !ok || t.ID != 0 {
		return errors.New("streamed task rollback not confirmed")
	}
	if s.options.consume {
		if s.entry == nil {
			return errors.New("missing streamed task event")
		}
		event := *s.entry
		event.Quota = t.Quota
		if err := EnqueueLog(&event); err != nil {
			return err
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", t.UserId).Updates(map[string]any{"used_quota": gorm.Expr("used_quota + ?", t.Quota), "request_count": gorm.Expr("request_count + 1")}).Error; err != nil {
			return err
		}
		return tx.Model(&Channel{}).Where("id = ?", t.GetBillingChannelId()).Update("used_quota", gorm.Expr("used_quota + ?", t.Quota)).Error
	})
}
