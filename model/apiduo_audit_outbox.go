package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type AuditOutbox struct {
	Id          int64  `gorm:"primaryKey"`
	EventId     string `gorm:"type:varchar(64);not null;uniqueIndex"`
	Payload     string `gorm:"type:text;not null"`
	CreatedAt   int64
	DeliveredAt int64 `gorm:"index:idx_audit_pending,priority:1"`
	ClaimUntil  int64 `gorm:"index:idx_audit_pending,priority:2"`
	Attempts    int
	LastError   string `gorm:"type:text"`
}

func (AuditOutbox) TableName(n schema.Namer) string {
	return strings.TrimSuffix(n.TableName("AuditOutbox"), "es")
}

type CodingPlanAudit func(action string, params map[string]any) AuditLog

func (build CodingPlanAudit) entry(userID int, action string, params map[string]any) AuditLog {
	var entry AuditLog
	if build != nil {
		entry = build(action, params)
	} else {
		actor := &AuditAdminInfo{AdminID: userID, AdminRole: common.RoleCommonUser, AuthMethod: "internal"}
		if userID == 0 {
			actor.AdminRole = 0
		}
		entry = BuildOperationAuditLog(userID, actor.AdminRole, action, "", action, params, actor, nil)
		entry.AuthMethod = "internal"
		entry = PrepareAuditLog(nil, entry)
	}
	return entry
}

func (build CodingPlanAudit) enqueue(tx *gorm.DB, userID int, action string, params map[string]any) error {
	return enqueueOperationAudit(tx, build.entry(userID, action, params))
}

func enqueueOperationAudit(tx *gorm.DB, entry AuditLog) error {
	payload, err := common.Marshal(entry)
	if err != nil {
		return err
	}
	return tx.Create(&AuditOutbox{EventId: entry.EventId, Payload: string(payload)}).Error
}

func deliverOperationAudit(row AuditOutbox) error {
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	var entry AuditLog
	if err := common.UnmarshalJsonStr(row.Payload, &entry); err != nil {
		return err
	}
	if entry.EventId == "" || entry.EventId != row.EventId {
		return errors.New("audit event id mismatch")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	db := LOG_DB.WithContext(ctx)
	var count int64
	if err := db.Table("audit_logs").Where("event_id = ?", row.EventId).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	return insertAuditLog(db, entry)
}

// Claim before contacting a separate log database. A crashed worker's lease expires automatically.
func flushAuditOutbox(eventID string) error {
	var rows []AuditOutbox
	q := DB.Where("delivered_at = 0 AND claim_until <= ?", common.GetTimestamp())
	if eventID != "" {
		q = q.Where("event_id = ?", eventID)
	}
	if err := q.Order("attempts, id").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	var first error
	for _, row := range rows {
		now := common.GetTimestamp()
		claim := DB.Model(&row).Where("delivered_at = 0 AND claim_until <= ? AND attempts = ?", now, row.Attempts).Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "claim_until": now + 60})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		updates := map[string]any{"claim_until": 0, "last_error": ""}
		if err := deliverOperationAudit(row); err != nil {
			updates["last_error"] = "Audit delivery failed"
			if first == nil {
				first = err
			}
		} else {
			updates["delivered_at"] = common.GetTimestamp()
		}
		if err := DB.Model(&AuditOutbox{}).Where("id = ? AND attempts = ?", row.Id, row.Attempts+1).Updates(updates).Error; err != nil {
			return err
		}
	}
	return first
}

func FlushAuditOutbox() error { return flushAuditOutbox("") }

func TriggerAuditDelivery(eventID string) {
	if eventID == "" {
		return
	}
	if err := flushAuditOutbox(eventID); err != nil {
		common.SysLog(common.LogText("Operation audit delivery pending for %s: %s", eventID, err.Error()))
	}
}

func StartAuditOutbox() {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			if err := FlushAuditOutbox(); err != nil {
				common.SysLog(common.LogText("Audit outbox delivery failed: %s", err.Error()))
			}
			<-ticker.C
		}
	}()
}
