package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type TaskBillingLogOutbox struct {
	Id          int64    `gorm:"primaryKey;index:idx_tbl_task,priority:3;index:idx_tbl_due,priority:3;index:idx_tbl_retention,priority:2"`
	EventKey    string   `gorm:"type:varchar(64);not null;uniqueIndex:idx_tbl_event"`
	TaskId      int64    `gorm:"not null;index:idx_tbl_task,priority:1"`
	Payload     LongText `gorm:"not null"`
	CreatedAt   int64
	DeliveredAt int64 `gorm:"not null;index:idx_tbl_due,priority:1;index:idx_tbl_task,priority:2;index:idx_tbl_retention,priority:1"`
	NextRetryAt int64 `gorm:"not null;index:idx_tbl_due,priority:2"`
	ClaimUntil  int64 `gorm:"not null"`
	Attempts    int
	LastError   string `gorm:"type:varchar(128)"`
}

func (TaskBillingLogOutbox) TableName(n schema.Namer) string {
	return strings.TrimSuffix(n.TableName("TaskBillingLogOutbox"), "es")
}

type taskBillingPayload struct {
	// APIDUO:billing-recovery:BEGIN
	MJAttempt string `json:"mj_attempt,omitempty"`
	// APIDUO:billing-recovery:END
	Attempt          string `json:"attempt,omitempty"`
	PublicTaskID     string `json:"public_task_id,omitempty"`
	InitialRequestID string `json:"initial_request_id,omitempty"`
	Delta            Log    `json:"delta"`
	Fallback         *Log   `json:"fallback,omitempty"`
	NodeName         string `json:"node_name"`
	Export           bool   `json:"export,omitempty"`
	ConsumeDisabled  bool   `json:"consume_disabled,omitempty"`
}

// 一个意图可能带两个事件，按实际时间命中任一事件即计入一次。
func CountPendingTaskBillingLogs(ctx context.Context, start, end int64) (int64, error) {
	rows, err := DB.WithContext(ctx).Model(&TaskBillingLogOutbox{}).Select("id", "payload").Where("delivered_at = 0").Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var count int64
	for rows.Next() {
		var id int64
		var payload string
		if err := rows.Scan(&id, &payload); err != nil {
			return 0, err
		}
		var event taskBillingPayload
		if err := common.UnmarshalJsonStr(payload, &event); err != nil {
			return 0, fmt.Errorf("invalid task billing outbox payload %d", id)
		}
		delta := event.Delta.CreatedAt
		var fallback int64
		if event.Fallback != nil {
			fallback = event.Fallback.CreatedAt
		}
		if delta <= 0 && fallback <= 0 || event.Fallback != nil && fallback <= 0 {
			return 0, fmt.Errorf("missing event time in task billing outbox %d", id)
		}
		if delta > 0 && start <= delta && delta < end || fallback > 0 && start <= fallback && fallback < end {
			count++
		}
	}
	return count, rows.Err()
}

func (task *Task) billingDeltaKey() string {
	return fmt.Sprintf("task_delta:%d:%d", task.ID, task.BillingSettleRevision)
}

func taskBillingEntry(tx *gorm.DB, task *Task, tokenName string, at int64) (Log, error) {
	var user User
	if err := tx.Select("username").Where("id = ?", task.UserId).Limit(1).Find(&user).Error; err != nil {
		return Log{}, err
	}
	bc := task.PrivateData.BillingContext
	name := task.Properties.OriginModelName
	if bc != nil && bc.OriginModelName != "" {
		name = bc.OriginModelName
	}
	entry := Log{
		UserId: task.UserId, CreatedAt: at, Username: user.Username, TokenName: tokenName,
		TokenId: task.PrivateData.TokenId, Group: task.Group, ModelName: name, ChannelId: task.GetBillingChannelId(),
	}

	attr, err := (RecordTaskBillingLogParams{}).withCodingPlanTask(tx, task)
	if err != nil && attr.CodingOriginRequestId != "" && !errors.Is(err, gorm.ErrRecordNotFound) {
		return Log{}, err
	}
	entry.CodingSubscriptionId, entry.CodingSeatId, entry.CodingTokenId = attr.CodingSubscriptionId, attr.CodingSeatId, attr.CodingTokenId
	entry.CodingOriginRequestId, entry.CodingEventKind = attr.CodingOriginRequestId, attr.CodingEventKind
	return entry, nil
}

// The locked snapshot still has the pre-charge and pending flag, but carries the committed revision.
func enqueueTaskBillingDelta(tx *gorm.DB, task *Task, tokenName string, delta int, reason *common.Message, clamps []*common.QuotaClamp, options taskLogOptions, at int64) (bool, error) {
	key := task.billingDeltaKey()
	bc, evidence := task.PrivateData.BillingContext, task.PrivateData.Settlement
	recorded := task.BillingSettlePending && evidence != nil && evidence.Reason != nil && evidence.Revision == task.BillingSettleRevision-1
	fallback := recorded && bc != nil && bc.TieredSnapshot != nil && RecordedUsageFallback(bc.TieredSnapshot.ExprString, bc.TieredSnapshot.UsageFacts)
	if delta > 0 && !options.consume {
		if !fallback {
			return false, nil
		}
		other := NewLogOther()
		other.SetPublic("task_id", task.TaskID)
		other.SetPublic("usage_fallback", "tokens_missing")
		other.SetPublic("pre_consumed_quota", task.Quota)
		other.SetPublic("actual_quota", task.Quota+delta)
		content := other.setContent([]*common.Message{common.NewMessage("Task settled on the fallback tier: the vendor reported no usage tokens")})
		details := other.JSONString()
		if details == "" {
			return false, errors.New("invalid task fallback audit")
		}
		// Keep the existing wire format but omit every unused consume field.
		return true, saveTaskLogIntent(tx, task.ID, key, map[string]any{
			"consume_disabled": true, "delta": map[string]any{"request_id": key},
			"fallback": map[string]any{
				"request_id": key + ":fallback", "type": LogTypeSystem, "created_at": at,
				"user_id": task.UserId, "channel": task.ChannelId, "content": content, "other": details,
			},
		})
	}
	base, err := taskBillingEntry(tx, task, tokenName, at)
	if err != nil {
		return false, err
	}
	payload := taskBillingPayload{Delta: base, Export: delta > 0 && options.export}
	entry := &payload.Delta
	entry.RequestId = key
	entry.Type, entry.Quota = LogTypeConsume, delta
	if delta < 0 {
		entry.Type, entry.Quota = LogTypeRefund, -delta
	}
	other := TaskBillingOther(task)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("task_billing_adjustment", true)
	other.SetPublic("pre_consumed_quota", task.Quota)
	other.SetPublic("actual_quota", task.Quota+delta)
	if e := evidence; recorded {
		reason = e.Reason
		if e.Saturation != nil {
			other.SetAdmin("quota_saturation", e.Saturation)
			clamps = nil // The committed terminal evidence takes precedence over a replaying caller.
		}
		if fallback {
			audit := TaskUsageFallbackLog(task, base.ModelName, task.Quota, task.Quota+delta)
			base.RequestId, base.Type, base.ChannelId = key+":fallback", audit.LogType, audit.ChannelId
			base.Content = audit.Other.setContent(audit.Content)
			base.Other = audit.Other.JSONString()
			if base.Other == "" {
				return false, errors.New("invalid task fallback audit")
			}
			payload.Fallback = &base
		}
	}
	for _, clamp := range clamps {
		if clamp == nil {
			continue
		}
		value := clamp.AuditMap()
		if math.IsInf(clamp.Original, 0) || math.IsNaN(clamp.Original) {
			value["original"] = fmt.Sprint(clamp.Original)
		}
		other.SetAdmin("quota_saturation", value)
	}
	if reason == nil {
		reason = common.NewMessage("Task billing")
	}
	entry.Content = other.setContent([]*common.Message{reason})
	entry.Other = other.JSONString()
	return fallback, enqueueTaskLog(tx, task, key, payload)
}

func enqueueTaskLog(tx *gorm.DB, task *Task, key string, payload taskBillingPayload) error {
	if payload.Delta.Other == "" {
		return errors.New("invalid task log")
	}
	payload.NodeName = task.PrivateData.NodeName
	if payload.NodeName == "" {
		payload.NodeName = common.NodeName
	}
	return saveTaskLogIntent(tx, task.ID, key, payload)
}

func saveTaskLogIntent(tx *gorm.DB, taskID int64, key string, payload any) error {
	now := common.GetTimestamp()
	if r, ok := tx.Statement.Context.Value(taskBillingReceiptKey{}).(*taskBillingReceipt); ok {
		switch event := payload.(type) {
		case taskBillingPayload:
			event.Attempt, event.PublicTaskID = r.attempt, r.initialTask
			payload = event
		case map[string]any:
			event["attempt"], event["public_task_id"] = r.attempt, r.initialTask
		}
	}
	if event, ok := payload.(taskBillingPayload); ok {
		normalizeLogTextFields(&event.Delta)
		if event.Fallback != nil {
			cp := *event.Fallback
			normalizeLogTextFields(&cp)
			event.Fallback = &cp
		}
		payload = event
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	intent := TaskBillingLogOutbox{TaskId: taskID, EventKey: key, Payload: LongText(data), CreatedAt: now, NextRetryAt: now}
	if err := tx.Create(&intent).Error; err != nil {
		return err
	}
	if receipt, ok := tx.Statement.Context.Value(taskBillingReceiptKey{}).(*taskBillingReceipt); ok {
		receipt.key = key
		receipt.taskID = taskID
	}
	return nil
}

// The nullable SQL unique key fences a late writer even after the claim expires.
// Pre-upgrade adjustments have only the deterministic request id.
func deliverTaskLog(db *gorm.DB, entry *Log, key string) error {
	rawBeforeRedact := *entry
	normalizeLogTextFields(entry)
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		query := db.Model(&Log{}).Where("task_event_key = ?", key)
		if key == entry.RequestId {
			query = query.Or("task_event_key IS NULL AND request_id = ? AND type = ?", key, entry.Type)
		}
		var count int64
		if err := query.Count(&count).Error; err != nil || count != 0 {
			return err
		}
		entry.TaskEventKey = &key
		return db.Create(entry).Error
	}
	// 账期由 outbox 冻结的时间决定；同秒的其他事件由排序键区分。
	db = db.WithContext(strictLogContext(db.Statement.Context, clickhouse.Settings{"wait_for_async_insert": 1}))
	found, offset, err := clickHouseTaskLogMatch(db, entry, &rawBeforeRedact)
	if err != nil {
		return err
	}
	if found {
		if offset > 0 {
			return fmt.Errorf("legacy shifted task log found at created_at+%d; refusing duplicate insert", offset)
		}
		return nil
	}
	if err := db.Omit("task_event_key").Create(entry).Error; err != nil {
		return err
	}
	found, offset, err = clickHouseTaskLogMatch(db, entry, &rawBeforeRedact)
	if err != nil {
		return err
	}
	if !found || offset != 0 {
		return errors.New("task log insert not visible")
	}
	return nil
}

// 旧版最多尝试原秒及后续七秒。优先匹配原秒，顺延记录须人工核对账期。
// extra 兼容升级前已写入 ClickHouse 但尚未确认 outbox 的未脱敏原文行，避免重投重复插入。
func clickHouseTaskLogMatch(db *gorm.DB, entry *Log, extra ...*Log) (bool, int64, error) {
	end := min(entry.CreatedAt, math.MaxInt64-7) + 7
	var existing []Log
	err := db.WithContext(strictLogContext(db.Statement.Context, clickhouse.Settings{"wait_for_async_insert": 1})).Table(logQueryTableForORM()).
		Where("request_id = ? AND created_at >= ? AND created_at <= ?", entry.RequestId, entry.CreatedAt, end).
		Order("created_at ASC").Find(&existing).Error
	if err != nil {
		return false, 0, err
	}
	for i := range existing {
		if logEventFieldsEqual(&existing[i], entry) {
			return true, existing[i].CreatedAt - entry.CreatedAt, nil
		}
		for _, cand := range extra {
			if cand != nil && logEventFieldsEqual(&existing[i], cand) {
				return true, existing[i].CreatedAt - entry.CreatedAt, nil
			}
		}
	}
	return false, 0, nil
}

// request_id 和 created_at 已由查询限定，其余字段与 clickHouseLogEventKeyExpr 一致。
func logEventFieldsEqual(a, b *Log) bool {
	return a.Type == b.Type && a.UserId == b.UserId && a.TokenName == b.TokenName &&
		a.ModelName == b.ModelName && a.Quota == b.Quota && a.PromptTokens == b.PromptTokens &&
		a.CompletionTokens == b.CompletionTokens && a.UseTime == b.UseTime && a.UseTimeMs == b.UseTimeMs &&
		a.IsStream == b.IsStream && a.ChannelId == b.ChannelId && a.TokenId == b.TokenId &&
		a.Ip == b.Ip && a.Content == b.Content && a.UpstreamRequestId == b.UpstreamRequestId && a.Other == b.Other &&
		a.CodingSubscriptionId == b.CodingSubscriptionId && a.CodingSeatId == b.CodingSeatId &&
		a.CodingTokenId == b.CodingTokenId && a.CodingOriginRequestId == b.CodingOriginRequestId &&
		a.CodingEventKind == b.CodingEventKind
}

func (p *taskBillingPayload) deliver(ctx context.Context, row *TaskBillingLogOutbox) error {
	if err := common.UnmarshalJsonStr(string(row.Payload), p); err != nil {
		return err
	}
	if strings.HasPrefix(row.EventKey, "mj_pending:") {
		return errMidjourneyPending
	}
	expected := row.EventKey
	if row.EventKey == fmt.Sprintf("task_initial:%d", row.TaskId) || row.TaskId < 0 && row.EventKey == fmt.Sprintf("mj_submit:%d", -row.TaskId) {
		expected = p.InitialRequestID
	}
	if expected == "" || p.Delta.RequestId != expected || p.Fallback != nil && p.Fallback.RequestId != row.EventKey+":fallback" {
		return errors.New("task log event key mismatch")
	}
	if p.ConsumeDisabled && p.Fallback == nil {
		return nil
	}
	if strings.HasPrefix(row.EventKey, "task_refund:") || strings.HasPrefix(row.EventKey, "mj_refund:") {
		var older int64
		if err := DB.WithContext(ctx).Model(&TaskBillingLogOutbox{}).Where("task_id = ? AND delivered_at = 0 AND id < ?", row.TaskId, row.Id).Count(&older).Error; err != nil {
			return err
		}
		if older > 0 {
			return errors.New("earlier task log pending")
		}
	}
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if err := VerifyBillingLogVisibility(ctx); err != nil {
			return err
		}
		ctx = strictLogContext(ctx, clickhouse.Settings{"wait_for_async_insert": 1})
	}
	var billed, fallbackBilled bool
	var err error
	if !p.ConsumeDisabled {
		if billed, err = checkLateBillingEvent(ctx, &p.Delta); err != nil {
			return err
		}
	}
	if p.Fallback != nil {
		if fallbackBilled, err = checkLateBillingEvent(ctx, p.Fallback); err != nil {
			return err
		}
	}
	db := LOG_DB.WithContext(ctx)
	if p.Fallback != nil && !fallbackBilled {
		if err := deliverTaskLog(db, p.Fallback, row.EventKey+":fallback"); err != nil {
			return err
		}
	}
	if p.ConsumeDisabled || billed {
		return nil
	}
	return deliverTaskLog(db, &p.Delta, row.EventKey)
}

func FlushTaskBillingLogs(ctx context.Context, limit int) error {
	return flushTaskBillingLogs(ctx, DB.Order("next_retry_at, id"), limit)
}

func flushTaskBillingLogs(ctx context.Context, query *gorm.DB, limit int) error {
	db := DB.WithContext(ctx)
	now := common.GetTimestamp()
	const due = "delivered_at = 0 AND next_retry_at <= ? AND claim_until <= ?"
	query = query.WithContext(ctx).Where(due, now, now)
	var rows []TaskBillingLogOutbox
	if err := query.Limit(min(max(limit, 1), 100)).Find(&rows).Error; err != nil {
		return err
	}
	var first error
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Include time spent waiting on the claim in the write budget.
		start := time.Now()
		now = start.Unix()
		claim := db.Model(&TaskBillingLogOutbox{}).Where("id = ? AND attempts = ?", row.Id, row.Attempts).Where(due, now, now).
			Updates(map[string]any{"attempts": row.Attempts + 1, "claim_until": now + 60})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		var payload taskBillingPayload
		deadline := start.Add(5 * time.Second)
		if end, ok := ctx.Deadline(); ok && end.Before(deadline.Add(200*time.Millisecond)) {
			deadline = end.Add(-200 * time.Millisecond) // Leave time to relinquish the claim on timeout.
		}
		delivery, cancel := context.WithDeadline(ctx, deadline)
		err := payload.deliver(delivery, &row)
		cancel()
		updates := map[string]any{"claim_until": 0, "last_error": "", "next_retry_at": 0}
		if err == nil {
			updates["delivered_at"] = common.GetTimestamp()
		} else {
			delay := [...]int64{5, 15, 60, 300}
			updates["next_retry_at"] = common.GetTimestamp() + delay[min(row.Attempts, len(delay)-1)]
			updates["last_error"] = "Task billing log delivery failed"
			if errors.Is(err, errLateBillingEvent) {
				updates["last_error"] = err.Error()
			}
			if first == nil {
				first = err
			}
		}
		ack := db.Model(&TaskBillingLogOutbox{}).Where("id = ? AND attempts = ? AND delivered_at = 0", row.Id, row.Attempts+1).Updates(updates)
		if ack.Error != nil {
			return ack.Error
		}
		if ack.RowsAffected == 1 && err == nil && payload.Export && !payload.ConsumeDisabled {
			l := payload.Delta
			LogQuotaData(QuotaDataLogParams{
				UserID: l.UserId, Username: l.Username, ModelName: l.ModelName, Quota: l.Quota, CreatedAt: l.CreatedAt,
				UseGroup: l.Group, TokenID: l.TokenId, ChannelID: l.ChannelId, NodeName: payload.NodeName,
			})
		}
	}
	return first
}

// Replaying a settled task may have advanced its revision again. Search all due intents in that case.
func (task *Task) DeliverBillingLogs(delta int) {
	if task.ID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	query := DB.Where("task_id = ?", task.ID)
	if delta != 0 {
		query = query.Where("event_key = ?", task.billingDeltaKey())
	}
	if err := flushTaskBillingLogs(ctx, query.Order("id"), 10); err != nil {
		common.SysLog(common.LogText("Task billing log pending for task %d: %s", task.ID, err.Error()))
	}
}

func TaskBillingLogBacklog(ctx context.Context) (int64, int64, error) {
	var stats struct{ Pending, Oldest int64 }
	err := DB.WithContext(ctx).Model(&TaskBillingLogOutbox{}).Select("COUNT(*) AS pending, COALESCE(MIN(created_at),0) AS oldest").Where("delivered_at = 0").Scan(&stats).Error
	if stats.Pending == 0 {
		return 0, 0, err
	}
	return stats.Pending, max(0, common.GetTimestamp()-stats.Oldest), err
}

func PruneTaskBillingLogOutbox(olderThanSeconds int64, limit int) (int64, error) {
	return pruneTaskLogs(DB, olderThanSeconds, limit)
}

func PruneDeliveredTaskLogs(ctx context.Context) (int64, error) {
	var total int64
	for range 10 {
		n, err := pruneTaskLogs(DB.WithContext(ctx), 30*86400, 500)
		total += n
		if err != nil || n < 500 {
			return total, err
		}
	}
	return total, nil
}

func pruneTaskLogs(db *gorm.DB, olderThanSeconds int64, limit int) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 30 * 86400
	}
	if limit <= 0 {
		limit = 500
	}
	cutoff := common.GetTimestamp() - olderThanSeconds
	const completed = "delivered_at > 0 AND delivered_at < ?"
	var ids []int64
	if err := db.Model(&TaskBillingLogOutbox{}).Where(completed, cutoff).Order("delivered_at, id").Limit(min(limit, 500)).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return 0, err
	}
	result := db.Where(completed, cutoff).Where("id IN ?", ids).Delete(&TaskBillingLogOutbox{})
	return result.RowsAffected, result.Error
}
