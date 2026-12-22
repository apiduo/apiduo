package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type taskBillingReceiptKey struct{}
type TaskCommitOutcome uint8

const (
	TaskCommitPending TaskCommitOutcome = iota
	TaskCommitted
	TaskRolledBack
	TaskCommitConflict
)

var ErrTaskReceiptConflict = errors.New("task commit belongs to a different attempt")

type pendingTaskCommit struct {
	receipt taskBillingReceipt
	cause   error
}

func (e *pendingTaskCommit) Error() string {
	return fmt.Sprintf("commit pending for %s: %v", e.receipt.key, e.cause)
}
func (e *pendingTaskCommit) Unwrap() error { return e.cause }

func TaskTransactionOutcome(err error) TaskCommitOutcome {
	if err == nil {
		return TaskCommitted
	}
	if errors.Is(err, ErrTaskReceiptConflict) {
		return TaskCommitConflict
	}
	var pending *pendingTaskCommit
	if errors.As(err, &pending) {
		return TaskCommitPending
	}
	return TaskRolledBack
}

type taskBillingReceipt struct {
	attempt, requestID, marker string
	initial, revisionOnly      bool
	taskID                     int64
	initialTask                string
	userID                     int
	probeTask                  bool
	revision                   int64
	key                        string
	at                         int64
}

// 先在原生产者保护下核对，无法取得结论时把屏障转交给对应事件，不能依赖一次普通快照。
func taskBillingTransaction(db *gorm.DB, at int64, fn func(*gorm.DB) error) error {
	receipt := taskBillingReceipt{at: at, attempt: common.GetUUID()}
	prepared := false
	err := db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(tx.Statement.Context, taskBillingReceiptKey{}, &receipt)
		if err := fn(tx.WithContext(ctx)); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	if receipt.key == "" && receipt.revision > 0 {
		receipt.key = fmt.Sprintf("task_revision:%d:%d", receipt.taskID, receipt.revision)
		receipt.revisionOnly = true
	}
	if err == nil {
		receipt.retireReplaced()
	}
	if err != nil && prepared && receipt.key != "" {
		if decision, ok := db.Statement.Context.Value(submissionDecisionKey{}).(*SubmissionDecision); ok {
			decision.retain(receipt)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		state, checkErr := receipt.waitForCommit(ctx)
		if checkErr == nil {
			switch state {
			case TaskCommitted:
				receipt.retireReplaced()
				return nil
			case TaskCommitConflict:
				return errors.Join(ErrTaskReceiptConflict, err)
			}
		}
		if state == TaskCommitPending || checkErr != nil {
			taskLogProducers.Lock()
			taskLogProducers.unresolved[receipt.attempt] = receipt
			taskLogProducers.Unlock()
			common.SysError(common.LogText("Task billing commit unresolved (event=%s created_at=%d)", receipt.key, at))
			return &pendingTaskCommit{receipt: receipt, cause: err}
		}
	}
	return err
}

// 后续成功写入能证明旧尝试已经结束，但不能把后续调用的缓存副作用归给旧调用。
func (r taskBillingReceipt) retireReplaced() {
	if r.key == "" {
		return
	}
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	for id, prior := range taskLogProducers.unresolved {
		if prior.taskID == r.taskID && prior.initialTask == r.initialTask && prior.userID == r.userID &&
			(prior.key == r.key || prior.revisionOnly && r.revision > prior.revision) {
			forgetTaskCommitLocked(id)
		}
	}
}

func (r taskBillingReceipt) initialOwner(task Task) bool {
	p := task.PrivateData
	return task.TaskID == r.initialTask && task.UserId == r.userID && r.attempt != "" &&
		p.SubmissionAttempt == r.attempt && p.SubmissionTime == r.at && p.SubmissionRequest == r.requestID && p.SubmissionLogged == !r.probeTask
}

// 新任务尚未可见时 SELECT FOR UPDATE 可能锁不到行。唯一索引冲突探测会等待原写事务结束；探测事务必须回滚。
func (r taskBillingReceipt) waitForCommit(ctx context.Context) (TaskCommitOutcome, error) {
	tx := DB.WithContext(ctx).Begin()
	if tx.Error != nil {
		return TaskCommitPending, tx.Error
	}
	defer tx.Rollback()
	if r.revisionOnly {
		// SQLite 的普通快照不等待前一笔写事务，先取得写资格再读回执。
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Task{}).Where("id = ?", r.taskID).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return TaskCommitPending, err
			}
		}
		var task Task
		if err := lockForUpdate(tx).Select("id", "user_id", "task_id", "private_data", "billing_settle_revision").Take(&task, r.taskID).Error; err != nil {
			return TaskCommitPending, err
		}
		if task.TaskID != r.initialTask || task.UserId != r.userID {
			return TaskCommitConflict, nil
		}
		if task.BillingSettleRevision < r.revision {
			return TaskRolledBack, nil
		}
		if task.BillingSettleRevision == r.revision && task.PrivateData.BillingAttempt == r.attempt && r.attempt != "" {
			return TaskCommitted, nil
		}
		return TaskCommitConflict, nil
	}
	marker := "probe-" + common.GetUUID()
	// 关闭消费日志时没有 outbox，以任务主键作同样的唯一冲突探测。
	if r.probeTask {
		probe := Task{ID: r.taskID, TaskID: marker, UserId: r.userID}
		if err := tx.Select("id", "task_id", "user_id").Clauses(clause.OnConflict{DoNothing: true}).Create(&probe).Error; err != nil {
			return TaskCommitPending, err
		}
		var row Task
		if err := lockForUpdate(tx).Select("id", "task_id", "user_id", "private_data").Take(&row, r.taskID).Error; err != nil {
			return TaskCommitPending, err
		}
		if row.TaskID == marker {
			return TaskRolledBack, nil
		}
		if !r.initialOwner(row) {
			return TaskCommitConflict, nil
		}
		return TaskCommitted, nil
	}
	probe := TaskBillingLogOutbox{TaskId: r.taskID, EventKey: r.key, Payload: LongText(marker)}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&probe).Error; err != nil {
		return TaskCommitPending, err
	}
	var row TaskBillingLogOutbox
	if err := lockForUpdate(tx).Where("event_key = ?", r.key).Take(&row).Error; err != nil {
		return TaskCommitPending, err
	}
	if row.TaskId != r.taskID {
		return TaskCommitPending, errors.New("task billing receipt mismatch")
	}
	if row.Payload == LongText(marker) {
		// 探测已越过原写事务；初始 outbox 也可能已投递并被保留期清理。
		if r.initial {
			var task Task
			found := lockForUpdate(tx).Select("id", "task_id", "user_id", "private_data").Where("id = ?", r.taskID).Limit(1).Find(&task)
			if found.Error != nil {
				return TaskCommitPending, found.Error
			}
			if found.RowsAffected == 1 {
				if r.initialOwner(task) {
					return TaskCommitted, nil
				}
				return TaskCommitConflict, nil
			}
		}
		return TaskRolledBack, nil
	}
	var payload taskBillingPayload
	if common.UnmarshalJsonStr(string(row.Payload), &payload) != nil || payload.Attempt == "" {
		return TaskCommitPending, errors.New("task receipt has no valid attempt")
	}
	if payload.Attempt != r.attempt {
		return TaskCommitConflict, nil
	}
	if r.initial {
		var task Task
		if err := lockForUpdate(tx).Select("id", "task_id", "user_id", "private_data").Take(&task, r.taskID).Error; err != nil {
			return TaskCommitPending, err
		}
		if !r.initialOwner(task) || payload.PublicTaskID != r.initialTask || payload.InitialRequestID != r.requestID ||
			payload.Delta.RequestId != r.requestID || payload.Delta.UserId != r.userID || payload.Delta.Type != LogTypeConsume || payload.Delta.CreatedAt != r.at {
			return TaskCommitPending, errors.New("initial task billing identity mismatch")
		}
	}
	if payload.Delta.CreatedAt != r.at && (payload.Fallback == nil || payload.Fallback.CreatedAt != r.at) {
		return TaskCommitPending, errors.New("task event receipt mismatch")
	}
	return TaskCommitted, nil
}

// 只有任务行内完成的事务可以靠重读回执自动解除。初始提交的外部预扣仍须单独核对。
type taskCommitCheckpoint struct {
	Attempt  string `json:"attempt"`
	Event    string `json:"event_key"`
	TaskID   int64  `json:"task_pk"`
	PublicID string `json:"task_id"`
	UserID   int    `json:"user_id"`
	At       int64  `json:"created_at"`
	Revision int64  `json:"revision"`
}

const taskCheckpointPrefix = "log-gap-task-receipt-"

func (r taskBillingReceipt) persistLocked() bool {
	if r.initial || r.revision <= 0 || r.taskID <= 0 || r.attempt == "" {
		return false
	}
	if r.marker != "" {
		return true
	}
	data, err := common.Marshal(taskCommitCheckpoint{Attempt: r.attempt, Event: r.key, TaskID: r.taskID, PublicID: r.initialTask, UserID: r.userID, At: r.at, Revision: r.revision})
	if err != nil {
		return false
	}
	name := taskCheckpointPrefix + r.attempt + ".pending"
	for _, dir := range logGapDirectories() {
		if err := persistLogGap(dir, name, string(data)); err != nil {
			continue
		}
		r.marker = filepath.Join(dir, name)
		taskLogProducers.unresolved[r.attempt] = r
		common.SysError(common.LogText("Pending task billing commit saved for recheck: %s", r.marker))
		return true
	}
	return false
}

func loadTaskCheckpointLocked(path string) bool {
	var saved taskCommitCheckpoint
	data, err := os.ReadFile(path)
	if err != nil || common.Unmarshal(data, &saved) != nil || len(saved.Attempt) != 32 || filepath.Base(path) != taskCheckpointPrefix+saved.Attempt+".pending" || saved.TaskID <= 0 || saved.Revision <= 0 || saved.At < 0 {
		return false
	}
	suffix := fmt.Sprintf(":%d:%d", saved.TaskID, saved.Revision)
	revisionOnly := saved.Event == "task_revision"+suffix
	if !revisionOnly && saved.Event != "task_delta"+suffix && saved.Event != "task_refund"+suffix {
		return false
	}
	taskLogProducers.unresolved[saved.Attempt] = taskBillingReceipt{marker: path, attempt: saved.Attempt, key: saved.Event, taskID: saved.TaskID, initialTask: saved.PublicID, userID: saved.UserID, at: saved.At, revision: saved.Revision, revisionOnly: revisionOnly}
	return true
}

func forgetTaskCommitLocked(attempt string) {
	if path := taskLogProducers.unresolved[attempt].marker; path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			common.SysError(common.LogText("Cannot retire task receipt %s: %s", path, err.Error()))
			return
		}
		common.SysLog(common.LogText("Task billing commit reconciled: %s", path))
	}
	delete(taskLogProducers.unresolved, attempt)
}

func hasTaskCheckpointsLocked() bool {
	for _, r := range taskLogProducers.unresolved {
		if r.marker != "" {
			return true
		}
	}
	return false
}

func ReconcileTaskBillingCommits(ctx context.Context, start, end int64) error {
	taskLogProducers.Lock()
	var pending []taskBillingReceipt
	for _, r := range taskLogProducers.unresolved {
		// 重启遗留的回执会阻断全局排空，不能因资金退款的事件时间为零而跳过复核。
		if r.marker != "" || r.at >= start && r.at < end {
			pending = append(pending, r)
		}
	}
	taskLogProducers.Unlock()
	var failures error
	for _, r := range pending {
		if ctx.Err() != nil {
			return errors.Join(failures, ctx.Err())
		}
		if _, err := r.waitForCommit(ctx); err != nil {
			failures = errors.Join(failures, fmt.Errorf("task billing commit still unresolved for %s: %w", r.key, err))
			continue
		}
		taskLogProducers.Lock()
		forgetTaskCommitLocked(r.attempt)
		taskLogProducers.Unlock()
	}
	return failures
}

var taskLogProducers = struct {
	sync.Mutex
	now        func() int64
	active     map[*logProducer]struct{}
	unresolved map[string]taskBillingReceipt
	changed    chan struct{}
}{now: common.GetTimestamp, active: make(map[*logProducer]struct{}), unresolved: make(map[string]taskBillingReceipt)}

type logProducer struct {
	row       Log
	direct    bool
	preflight bool
	expired   atomic.Bool
	waiting   bool // 由生产者登记锁保护
}

func (p *logProducer) finish() {
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	p.removeLocked()
}

func (p *logProducer) removeLocked() {
	if _, ok := taskLogProducers.active[p]; !ok {
		return
	}
	delete(taskLogProducers.active, p)
	if p.direct {
		syncLogActive.Add(-1)
	}
	if taskLogProducers.changed != nil {
		close(taskLogProducers.changed)
		taskLogProducers.changed = nil
	}
}

// 时间、身份、准入与关闭登记共用一把锁。拒绝时先同步留证，不能等请求体或日志构造完成。
func registerLogProducer(row Log, direct, preflight bool) *logProducer {
	ensureLogRequestId(&row)
	p := &logProducer{row: row, direct: direct, preflight: preflight}
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	if p.row.CreatedAt == 0 {
		p.row.CreatedAt = taskLogProducers.now()
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		closed := logWriterShuttingDown.Load()
		if !closed {
			fallbackMu.Lock()
			closed = fallbackStopped
			fallbackMu.Unlock()
		}
		if closed {
			p.expired.Store(true)
			if !preflight && (row.Type == LogTypeConsume || row.Type == LogTypeRefund) {
				recordLogGap(&p.row, "billing producer started after shutdown barrier")
			}
			return p
		}
	}
	taskLogProducers.active[p] = struct{}{}
	if direct {
		syncLogActive.Add(1)
	}
	return p
}

var ErrTaskBillingClosed = errors.New("task billing is stopping; retry the durable task")

// 重试任务在资金事务开始前可以安全拒绝。只有锁定任务后才能知道实际计费方向和差额。
func (p *logProducer) startAdjustment(delta int) error {
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	if p.expired.Load() || logWriterShuttingDown.Load() {
		return ErrTaskBillingClosed
	}
	if delta == 0 {
		return nil
	}
	p.preflight = false
	p.row.Type, p.row.Quota = LogTypeConsume, delta
	if delta < 0 {
		p.row.Type, p.row.Quota = LogTypeRefund, -delta
	}
	return nil
}

func beginTaskLogProducer(row Log) (int64, func()) {
	p := registerLogProducer(row, false, false)
	if p.expired.Load() {
		return 0, p.finish
	}
	return p.row.CreatedAt, p.finish
}

func beginLogEvent(row Log) (int64, func(), *logProducer) {
	ch := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	if !ch && row.Type != LogTypeConsume && row.Type != LogTypeRefund {
		return common.GetTimestamp(), func() {}, nil
	}
	p := registerLogProducer(row, ch, false)
	return p.row.CreatedAt, p.finish, p
}

func inFlightTaskLogsLocked(start, end int64) int64 {
	var count int64
	for p := range taskLogProducers.active {
		if start <= p.row.CreatedAt && p.row.CreatedAt < end {
			count++
		}
	}
	return count
}

func CountInFlightTaskBillingLogs(start, end int64) int64 {
	taskLogProducers.Lock()
	defer taskLogProducers.Unlock()
	n := inFlightTaskLogsLocked(start, end)
	for _, r := range taskLogProducers.unresolved {
		if r.at >= start && r.at < end {
			n++
		}
	}
	return n
}

func WaitTaskBillingLogProducersIdle(ctx context.Context, start, end int64, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		taskLogProducers.Lock()
		count := inFlightTaskLogsLocked(start, end)
		if count == 0 {
			taskLogProducers.Unlock()
			if err := ctx.Err(); err != nil {
				return err
			}
			return ReconcileTaskBillingCommits(ctx, start, end)
		}
		if taskLogProducers.changed == nil {
			taskLogProducers.changed = make(chan struct{})
		}
		changed := taskLogProducers.changed
		taskLogProducers.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("%d task billing log producers still in flight: %w", count, ctx.Err())
		}
	}
}

var errLateBillingEvent = errors.New("late billing event for issued statement")

func checkLateBillingEvent(ctx context.Context, event *Log) (bool, error) {
	if event.Type != LogTypeConsume && event.Type != LogTypeRefund {
		return false, nil
	}
	zone := time.FixedZone("CST", 8*3600)
	period := time.Unix(event.CreatedAt, 0).In(zone).Format("2006-01")
	if period >= time.Now().In(zone).Format("2006-01") {
		return false, nil
	}
	db := DB.WithContext(ctx)
	var head BillingStatement
	result := db.Select("id").Where("period = ? AND user_id = ? AND status IN ?", period, event.UserId, []string{BillingStatusIssued, BillingStatusPaid}).Limit(1).Find(&head)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		retired, err := BillingStatementRetired(ctx, period, event.UserId)
		if err != nil {
			return false, err
		}
		if retired {
			return false, fmt.Errorf("%w (%s): lines retired, reconciliation required", errLateBillingEvent, period)
		}
		return false, nil
	}
	var other struct {
		TaskId           string `json:"task_id"`
		CacheTokens      int    `json:"cache_tokens"`
		CacheWriteTokens int    `json:"cache_write_tokens"`
		RequestPath      string `json:"request_path"`
	}
	if event.Other != "" && common.UnmarshalJsonStr(event.Other, &other) != nil {
		return false, fmt.Errorf("%w %d (%s): invalid task metadata", errLateBillingEvent, head.Id, period)
	}
	quota := int64(event.Quota)
	if event.Type == LogTypeRefund {
		quota = -quota
	}
	var matches []BillingStatementLine
	q := db.Where("statement_id = ? AND user_id = ? AND created_at = ? AND request_id = ? AND type = ? AND quota = ?", head.Id, event.UserId, event.CreatedAt, event.RequestId, event.Type, quota)
	if other.TaskId != "" {
		q = q.Where("task_id = ?", other.TaskId)
	}
	if err := q.Limit(2).Find(&matches).Error; err != nil {
		return false, err
	}
	if len(matches) != 1 {
		return false, fmt.Errorf("%w %d (%s): no unique matching line", errLateBillingEvent, head.Id, period)
	}
	line := matches[0]
	if line.RequestId != event.RequestId || line.TaskId != other.TaskId || line.ModelName != event.ModelName ||
		line.TokenName != event.TokenName || line.UseGroup != event.Group || line.InputTokens != event.PromptTokens ||
		line.OutputTokens != event.CompletionTokens || line.CacheReadTokens != other.CacheTokens ||
		line.CacheWriteTokens != other.CacheWriteTokens || line.UseTimeMs != event.UseTimeMs || line.Endpoint != other.RequestPath {
		return false, fmt.Errorf("%w %d (%s): billing event metadata mismatch", errLateBillingEvent, head.Id, period)
	}
	// 正式账单没有冻结全部事件字段。只允许确认已存在的原始事件，禁止补插。
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		normalizeLogTextFields(event)
	}
	var source []Log
	err := LOG_DB.WithContext(strictLogContext(ctx, clickhouse.Settings{"wait_for_async_insert": 1})).Table(logQueryTableForORM()).
		Where("user_id = ? AND request_id = ? AND created_at = ? AND type = ? AND quota = ?", event.UserId, event.RequestId, event.CreatedAt, event.Type, event.Quota).
		Limit(2).Find(&source).Error
	if err != nil {
		return false, err
	}
	if len(source) != 1 || source[0].RequestId != event.RequestId || source[0].Group != event.Group || !logEventFieldsEqual(&source[0], event) {
		return false, fmt.Errorf("%w %d (%s): no unique identical source event", errLateBillingEvent, head.Id, period)
	}
	return true, nil
}
