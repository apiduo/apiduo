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
	Delta           Log    `json:"delta"`
	Fallback        *Log   `json:"fallback,omitempty"`
	NodeName        string `json:"node_name"`
	Export          bool   `json:"export,omitempty"`
	ConsumeDisabled bool   `json:"consume_disabled,omitempty"`
}

func (task *Task) billingDeltaKey() string {
	return fmt.Sprintf("task_delta:%d:%d", task.ID, task.BillingSettleRevision)
}

// The locked snapshot still has the pre-charge and pending flag, but carries the committed revision.
func enqueueTaskBillingDelta(tx *gorm.DB, task *Task, tokenName string, delta int, reason *common.Message, clamps []*common.QuotaClamp) (bool, error) {
	now := common.GetTimestamp()
	key := task.billingDeltaKey()
	var user User
	if err := tx.Select("username").Where("id = ?", task.UserId).Limit(1).Find(&user).Error; err != nil {
		return false, err
	}
	bc := task.PrivateData.BillingContext
	name := task.Properties.OriginModelName
	if bc != nil && bc.OriginModelName != "" {
		name = bc.OriginModelName
	}
	base := Log{
		UserId: task.UserId, CreatedAt: now, Username: user.Username, TokenName: tokenName,
		TokenId: task.PrivateData.TokenId, Group: task.Group, ModelName: name, ChannelId: task.GetBillingChannelId(),
	}
	payload := taskBillingPayload{
		Delta: base, NodeName: task.PrivateData.NodeName,
		Export: delta > 0 && common.DataExportEnabled, ConsumeDisabled: delta > 0 && !common.LogConsumeEnabled,
	}
	if payload.NodeName == "" {
		payload.NodeName = common.NodeName
	}
	entry := &payload.Delta
	entry.RequestId = key
	entry.Type, entry.Quota = LogTypeConsume, delta
	if delta < 0 {
		entry.Type, entry.Quota = LogTypeRefund, -delta
	}
	attr, err := (RecordTaskBillingLogParams{}).withCodingPlanTask(tx, task)
	if err != nil && attr.CodingOriginRequestId != "" && !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	entry.CodingSubscriptionId, entry.CodingSeatId, entry.CodingTokenId = attr.CodingSubscriptionId, attr.CodingSeatId, attr.CodingTokenId
	entry.CodingOriginRequestId, entry.CodingEventKind = attr.CodingOriginRequestId, attr.CodingEventKind
	other := TaskBillingOther(task)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("task_billing_adjustment", true)
	other.SetPublic("pre_consumed_quota", task.Quota)
	other.SetPublic("actual_quota", task.Quota+delta)
	if e := task.PrivateData.Settlement; task.BillingSettlePending && e != nil && e.Reason != nil && e.Revision == task.BillingSettleRevision-1 {
		reason = e.Reason
		if e.Saturation != nil {
			other.SetAdmin("quota_saturation", e.Saturation)
			clamps = nil // The committed terminal evidence takes precedence over a replaying caller.
		}
		if bc != nil && bc.TieredSnapshot != nil && RecordedUsageFallback(bc.TieredSnapshot.ExprString, bc.TieredSnapshot.UsageFacts) {
			audit := TaskUsageFallbackLog(task, name, task.Quota, task.Quota+delta)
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
	if entry.Other == "" {
		return false, errors.New("invalid task billing log")
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return false, err
	}
	intent := TaskBillingLogOutbox{
		TaskId: task.ID, EventKey: key, Payload: LongText(data), CreatedAt: now, NextRetryAt: now,
	}
	return payload.Fallback != nil, tx.Create(&intent).Error
}

// Never acknowledge an in-memory enqueue. ClickHouse may also buffer inserts server-side.
func deliverTaskLog(db *gorm.DB, entry *Log) error {
	query := db.Model(&Log{}).Where("request_id = ?", entry.RequestId)
	isClickHouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	if isClickHouse {
		query = query.Where("created_at = ?", entry.CreatedAt)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil || count != 0 {
		return err
	}
	if err := db.Create(entry).Error; err != nil {
		return err
	}
	if isClickHouse {
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return errors.New("task log insert not visible")
		}
	}
	return nil
}

func (p *taskBillingPayload) deliver(ctx context.Context, row *TaskBillingLogOutbox) error {
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	if err := common.UnmarshalJsonStr(string(row.Payload), p); err != nil {
		return err
	}
	if row.EventKey == "" || p.Delta.RequestId != row.EventKey || p.Fallback != nil && p.Fallback.RequestId != row.EventKey+":fallback" {
		return errors.New("task log event key mismatch")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"wait_for_async_insert": 1}))
	}
	db := LOG_DB.WithContext(ctx)
	if p.Fallback != nil {
		if err := deliverTaskLog(db, p.Fallback); err != nil {
			return err
		}
	}
	if p.ConsumeDisabled {
		return nil
	}
	return deliverTaskLog(db, &p.Delta)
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
	if olderThanSeconds <= 0 {
		olderThanSeconds = 30 * 86400
	}
	if limit <= 0 {
		limit = 500
	}
	cutoff := common.GetTimestamp() - olderThanSeconds
	const completed = "delivered_at > 0 AND delivered_at < ?"
	var ids []int64
	if err := DB.Model(&TaskBillingLogOutbox{}).Where(completed, cutoff).Order("delivered_at, id").Limit(min(limit, 500)).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return 0, err
	}
	result := DB.Where(completed, cutoff).Where("id IN ?", ids).Delete(&TaskBillingLogOutbox{})
	return result.RowsAffected, result.Error
}
