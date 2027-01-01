package model

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const (
	gateRebuildAction   = "coding_plan.gate_rebuild"
	rebuildPending      = "pending"
	rebuildSucceeded    = "succeeded"
	rebuildFailed       = "failed"
	rebuildVerification = "pending_verification"
	rebuildLeaseSeconds = 60

	// CodingGateRebuildOpRetentionSeconds retains terminal rebuild operations (succeeded/failed) for
	// operator idempotent replay before pruning. Non-terminal states (pending / pending_verification)
	// are never pruned here; pending rows are transitioned to pending_verification by the reconciler.
	CodingGateRebuildOpRetentionSeconds = int64(7 * 24 * 3600)
)

var gateRebuildIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

type gateRebuildID string

// 操作 ID 区分大小写，不能依赖 MySQL 库的默认排序规则。
func (gateRebuildID) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == string(common.DatabaseTypeMySQL) {
		return "varchar(64) CHARACTER SET ascii COLLATE ascii_bin"
	}
	return "varchar(64)"
}

type CodingPlanGateRebuildOp struct {
	Id                 int64         `gorm:"primaryKey"`
	OperationId        gateRebuildID `gorm:"not null;uniqueIndex:idx_cpgro_operation"`
	UserSubscriptionId int           `gorm:"not null;index"`
	State              string        `gorm:"type:varchar(24);not null;index:idx_cpgro_lease,priority:1"`
	Payload            string        `gorm:"type:text;not null"`
	FailureSummary     string        `gorm:"type:varchar(96);not null"`
	LeaseUntil         int64         `gorm:"not null;index:idx_cpgro_lease,priority:2"`
	StartedAt          int64
	FinishedAt         int64
	UpdatedAt          int64
}

func RebuildCodingPlanGate(subID int) error {
	return CodingPlanAudit(nil).RebuildCodingPlanGate(subID)
}

func (audit CodingPlanAudit) RebuildCodingPlanGate(subID int) error {
	_, _, err := audit.RebuildCodingPlanGateWithOperation(context.Background(), subID, "")
	return err
}

// 仅已提交终态审计的请求返回 eventID，重放沿用原事件。
func (audit CodingPlanAudit) RebuildCodingPlanGateWithOperation(ctx context.Context, subID int, operationID string) (id, eventID string, err error) {
	return audit.rebuildGate(ctx, subID, operationID, RebuildCodingPlanGateState, 10*time.Second)
}

func (audit CodingPlanAudit) rebuildGate(ctx context.Context, subID int, operationID string, rebuild func(int) error, renewEvery time.Duration) (id, eventID string, err error) {
	id = strings.TrimSpace(operationID)
	if id == "" {
		id = common.GetUUID()
	} else if !gateRebuildIDPattern.MatchString(id) {
		return "", "", common.NewMessage("Invalid parameters")
	}
	db := DB.WithContext(ctx)
	var existing CodingPlanGateRebuildOp
	if err := db.Where("operation_id = ?", id).Limit(1).Find(&existing).Error; err != nil {
		return "", "", err
	}
	if existing.Id == 0 {
		var sub UserSubscription
		err := db.Select("id").Where("id = ? AND coding_enabled = ?", subID, true).First(&sub).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", "", ErrCodingPlanSubscriptionMissing
		}
		if err != nil {
			return "", "", err
		}
		if ready, err := CodingPlanGateReady(ctx); err != nil || !ready {
			return "", "", errCodingGateRebuilding
		}
	}
	entry := audit.entry(0, gateRebuildAction, map[string]any{"user_subscription_id": subID, "operation_id": id})
	if existing.Id != 0 {
		return existing.replay(id, subID, entry)
	}
	if entry.EventId == "" || entry.Other.Op == nil || entry.Other.Op.Params == nil {
		return "", "", errors.New("incomplete gate rebuild audit")
	}
	payload, err := common.Marshal(entry)
	if err != nil {
		return "", "", err
	}
	op := CodingPlanGateRebuildOp{OperationId: gateRebuildID(id), UserSubscriptionId: subID, State: rebuildPending, Payload: string(payload)}
	err = db.Transaction(func(tx *gorm.DB) error {
		now, err := codingMaintenanceTime(tx)
		if err != nil {
			return err
		}
		op.StartedAt, op.UpdatedAt, op.LeaseUntil = now, now, now+rebuildLeaseSeconds
		return tx.Create(&op).Error
	})
	if err != nil {
		// 唯一键竞争必须在失败事务外重读，提交回执丢失也不能再次执行。
		if q := db.Where("operation_id = ?", id).Limit(1).Find(&existing); q.Error == nil && q.RowsAffected == 1 {
			return existing.replay(id, subID, entry)
		}
		return "", "", err
	}

	// 意图提交后即使客户端断开也要完成重建、续租和结果事务。
	ctx = context.WithoutCancel(ctx)
	runErr := op.run(ctx, rebuild, renewEvery)
	state, summary := rebuildSucceeded, ""
	if runErr != nil {
		state, summary = rebuildFailed, "Coding Plan operation failed"
		var gate *CodingPlanGateError
		switch {
		case errors.As(runErr, &gate):
			summary = errCodingGateRebuilding.Message
		case errors.Is(runErr, ErrCodingPlanSubscriptionMissing):
			summary = "Coding Plan subscription not found"
		}
	}
	result, stop := context.WithTimeout(ctx, 10*time.Second)
	finished, err := op.finish(result, state, summary, 0)
	stop()
	if err != nil {
		expire, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		DB.WithContext(expire).Model(&CodingPlanGateRebuildOp{}).Where("id = ? AND state = ?", op.Id, rebuildPending).UpdateColumn("lease_until", 0)
		return id, "", err
	}
	if !finished {
		return id, "", common.NewMessage("Coding Plan gate rebuild requires verification")
	}
	return id, entry.EventId, runErr
}

func (op CodingPlanGateRebuildOp) replay(id string, subID int, actor AuditLog) (string, string, error) {
	var entry AuditLog
	if err := common.UnmarshalJsonStr(op.Payload, &entry); err != nil {
		return "", "", err
	}
	if op.UserSubscriptionId != subID || string(op.OperationId) != id || entry.UserId != actor.UserId {
		return "", "", common.NewMessage("Invalid parameters")
	}
	if owner := entry.Other.AdminInfo; owner != nil && (actor.Other.AdminInfo == nil || owner.AdminID != actor.Other.AdminInfo.AdminID) {
		return "", "", common.NewMessage("Invalid parameters")
	}
	switch op.State {
	case rebuildSucceeded:
		return id, entry.EventId, nil
	case rebuildFailed:
		switch op.FailureSummary {
		case errCodingGateRebuilding.Message:
			return id, entry.EventId, errCodingGateRebuilding
		case "Coding Plan subscription not found":
			return id, entry.EventId, ErrCodingPlanSubscriptionMissing
		default:
			return id, entry.EventId, common.NewMessage("Coding Plan operation failed")
		}
	case rebuildPending:
		return id, "", common.NewMessage("Coding Plan gate rebuild is already in progress")
	default:
		return id, "", common.NewMessage("Coding Plan gate rebuild requires verification")
	}
}

func (op CodingPlanGateRebuildOp) run(parent context.Context, rebuild func(int) error, renewEvery time.Duration) error {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(renewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renew, stop := context.WithTimeout(ctx, 5*time.Second)
				db := DB.WithContext(renew)
				now, err := codingMaintenanceTime(db)
				if err == nil {
					err = db.Model(&CodingPlanGateRebuildOp{}).Where("id = ? AND state = ?", op.Id, rebuildPending).UpdateColumns(map[string]any{
						"lease_until": now + rebuildLeaseSeconds, "updated_at": now,
					}).Error
				}
				stop()
				if err != nil && ctx.Err() == nil {
					common.SysLog(common.LogText("Coding Plan gate rebuild lease renewal failed id=%d", op.Id))
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-done
	}()
	return rebuild(op.UserSubscriptionId)
}

func (op CodingPlanGateRebuildOp) finish(ctx context.Context, state, summary string, expiredBefore int64) (bool, error) {
	var entry AuditLog
	if err := common.UnmarshalJsonStr(op.Payload, &entry); err != nil {
		return false, err
	}
	if entry.EventId == "" || entry.Other.Op == nil || entry.Other.Op.Params == nil {
		return false, errors.New("incomplete gate rebuild audit")
	}
	entry.Action, entry.Other.Op.Action = gateRebuildAction, gateRebuildAction
	entry.Other.Op.Params["user_subscription_id"] = op.UserSubscriptionId
	entry.Other.Op.Params["operation_id"] = string(op.OperationId)
	entry.Other.Op.Params["outcome"] = state
	entry.Success = state == rebuildSucceeded
	if entry.Other.AuditInfo != nil {
		entry.Other.AuditInfo.Success = entry.Success
	}
	switch state {
	case rebuildSucceeded:
		entry.Content = fmt.Sprintf("Rebuilt the gate for Coding Plan subscription %d", op.UserSubscriptionId)
	case rebuildFailed:
		entry.Content = fmt.Sprintf("Coding Plan gate rebuild failed for subscription %d (operation %s)", op.UserSubscriptionId, op.OperationId)
	case rebuildVerification:
		entry.Content = fmt.Sprintf("Coding Plan gate rebuild requires verification for subscription %d (operation %s)", op.UserSubscriptionId, op.OperationId)
	}
	var changed bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := codingMaintenanceTime(tx)
		if err != nil {
			return err
		}
		q := tx.Model(&CodingPlanGateRebuildOp{}).Where("id = ? AND state = ?", op.Id, rebuildPending)
		if state == rebuildVerification {
			q = q.Where("lease_until < ?", expiredBefore)
		}
		q = q.UpdateColumns(map[string]any{"state": state, "lease_until": 0, "failure_summary": summary, "finished_at": now, "updated_at": now})
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		changed = true
		return enqueueOperationAudit(tx, entry)
	})
	return changed && err == nil, err
}

// 过期仅能证明执行结果未知。协调器不重放 Redis 操作。
func ReconcileCodingPlanGateRebuildOpsContext(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	db := DB.WithContext(ctx)
	now, err := codingMaintenanceTime(db)
	if err != nil {
		return 0, err
	}
	var ops []CodingPlanGateRebuildOp
	if err := db.Where("state = ? AND lease_until < ?", rebuildPending, now).Order("id").Limit(limit).Find(&ops).Error; err != nil {
		return 0, err
	}
	var first error
	n := 0
	for _, op := range ops {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		item, cancel := context.WithTimeout(ctx, 2*time.Second)
		changed, err := op.finish(item, rebuildVerification, "Coding Plan gate rebuild requires verification", now)
		cancel()
		if err != nil && first == nil {
			first = fmt.Errorf("rebuild id=%d: %w", op.Id, err)
		}
		if changed {
			n++
		}
	}
	return n, first
}

// PruneCodingPlanGateRebuildOpsContext deletes only terminal rebuild operations whose finished_at is
// older than retentionSeconds. pending and pending_verification rows are never deleted (they drive
// reconciliation and operator visibility), and fresh terminal rows stay replayable.
func PruneCodingPlanGateRebuildOpsContext(ctx context.Context, retentionSeconds int64, limit int) (int64, error) {
	if retentionSeconds <= 0 {
		retentionSeconds = CodingGateRebuildOpRetentionSeconds
	}
	if limit <= 0 {
		limit = 500
	}
	cutoff := common.GetTimestamp() - retentionSeconds
	db := DB.WithContext(ctx)
	var ids []int64
	if err := db.Model(&CodingPlanGateRebuildOp{}).
		Where("state IN ? AND finished_at > 0 AND finished_at < ?", []string{rebuildSucceeded, rebuildFailed}, cutoff).
		Order("finished_at, id").Limit(min(limit, 2000)).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := db.Where("id IN ? AND state IN ? AND finished_at > 0 AND finished_at < ?", ids, []string{rebuildSucceeded, rebuildFailed}, cutoff).Delete(&CodingPlanGateRebuildOp{})
	return res.RowsAffected, res.Error
}
