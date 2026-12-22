package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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
	return tx.Create(&AuditOutbox{EventId: entry.EventId, CreatedAt: entry.CreatedAt, Payload: string(payload)}).Error
}

func persistClickHouseAudit(entry AuditLog) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if DB != nil {
		write, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
		db := DB.WithContext(write).Session(&gorm.Session{Logger: logger.Discard})
		if entry.Username == "" && entry.UserId > 0 {
			_ = db.Model(&User{}).Select("username").Where("id = ?", entry.UserId).Limit(1).Scan(&entry.Username).Error
		}
		err := enqueueOperationAudit(db, entry)
		stop()
		if err == nil {
			TriggerAuditDelivery(entry.EventId)
			return
		}
		verify, stop := context.WithTimeout(ctx, 500*time.Millisecond)
		var count int64
		err = DB.WithContext(verify).Model(&AuditOutbox{}).Where("event_id = ?", entry.EventId).Count(&count).Error
		stop()
		if err == nil && count > 0 {
			TriggerAuditDelivery(entry.EventId)
			return
		}
	}
	common.SysError(common.LogText("audit outbox unavailable (request_id=%q event_id=%q), checking direct delivery", entry.RequestId, entry.EventId))
	if !deliverAuditFallback(ctx, entry) {
		common.SysError(common.LogText("audit event may be lost (request_id=%q event_id=%q)", entry.RequestId, entry.EventId))
	}
}

// 直写与 worker 共用投递槽。驱动晚返回时仍持有槽，防止第二个写入者越过判重。
func deliverAuditFallback(ctx context.Context, entry AuditLog) bool {
	if LOG_DB == nil {
		return false
	}
	wait, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	select {
	case auditDeliverySlot <- struct{}{}:
	case <-wait.Done():
		return false
	}
	result := make(chan bool, 1)
	main, logs := DB, LOG_DB
	go func() {
		defer func() { <-auditDeliverySlot }()
		delivery, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := VerifyBillingLogVisibility(delivery); err != nil {
			result <- false
			return
		}
		db := logs.WithContext(strictLogContext(delivery, clickhouse.Settings{"async_insert": 0})).Session(&gorm.Session{Logger: logger.Discard})
		var count int64
		if err := db.Table("audit_logs").Where("created_at = ? AND event_id = ?", entry.CreatedAt, entry.EventId).Count(&count).Error; err != nil {
			result <- false
			return
		}
		if count == 0 && insertAuditLog(db, entry) != nil {
			result <- false
			return
		}
		if main != nil {
			if err := main.WithContext(ctx).Model(&AuditOutbox{}).Where("event_id = ? AND delivered_at = 0", entry.EventId).Updates(map[string]any{"delivered_at": common.GetTimestamp(), "claim_until": 0, "last_error": ""}).Error; err != nil {
				common.SysError(common.LogText("audit fallback acknowledgement pending (request_id=%q event_id=%q)", entry.RequestId, entry.EventId))
			}
		}
		result <- true
	}()
	select {
	case ok := <-result:
		return ok
	case <-ctx.Done():
		return false
	}
}

func PruneAuditOutboxBatches(ctx context.Context, olderThanSeconds int64, batchSize, maxBatches int) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if batchSize <= 0 {
		batchSize = 500
	}
	var total int64
	for range maxBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := PruneAuditOutboxContext(ctx, olderThanSeconds, batchSize)
		total += n
		if err != nil || n < int64(batchSize) {
			return total, err
		}
	}
	return total, nil
}

const auditDeliveryBatch = 100

// 同一事务内领取，提交后才接触日志库。ACK 还要匹配本次租约的 attempts。
func claimAuditEvents(ctx context.Context) ([]AuditOutbox, error) {
	var rows []AuditOutbox
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		if err := lockForUpdate(tx).Where("delivered_at = 0 AND claim_until <= ?", now).Order("attempts, id").Limit(auditDeliveryBatch).Find(&rows).Error; err != nil || len(rows) == 0 {
			return err
		}
		ids := make([]int64, len(rows))
		for i := range rows {
			ids[i] = rows[i].Id
		}
		result := tx.Model(&AuditOutbox{}).Where("id IN ? AND delivered_at = 0 AND claim_until <= ?", ids, now).Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "claim_until": now + 60})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(rows)) {
			return errors.New("audit lease conflict")
		}
		return nil
	})
	return rows, err
}

// clickhouse-go 的 database/sql 事务在 Prepare 时创建 native batch，Commit 时一次发送。
func insertClickHouseAudits(ctx context.Context, entries []AuditLog) error {
	db, err := LOG_DB.DB()
	if err != nil {
		return err
	}
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0}))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO audit_logs (id,event_id,user_id,username,actor_role,created_at,category,action,token_ref,auth_method,ip,user_agent,method,route,status,success,request_id,content,other)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		other, err := common.Marshal(e.Other)
		if err != nil {
			return err
		}
		if _, err = stmt.ExecContext(ctx, int64(e.Id), e.EventId, int64(e.UserId), e.Username, int32(e.ActorRole), e.CreatedAt, e.Category, e.Action, e.TokenRef, e.AuthMethod, e.Ip, e.UserAgent, e.Method, e.Route, int32(e.Status), boolToUInt8(e.Success), e.RequestId, e.Content, string(other)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func deliverOperationAudits(ctx context.Context, rows []AuditOutbox) (map[string]bool, error) {
	delivered := make(map[string]bool, len(rows))
	if LOG_DB == nil {
		return delivered, errors.New("log database unavailable")
	}
	if err := VerifyBillingLogVisibility(ctx); err != nil {
		return delivered, err
	}
	db := LOG_DB.WithContext(strictLogContext(ctx, nil))
	ids := make([]string, 0, len(rows))
	times := make([]int64, 0, len(rows))
	entries := make([]AuditLog, 0, len(rows))
	seen := make(map[string]int64, len(rows))
	var first error
	for _, row := range rows {
		var entry AuditLog
		if err := common.UnmarshalJsonStr(row.Payload, &entry); err != nil || entry.EventId == "" || entry.EventId != row.EventId {
			first = errors.New("invalid audit event")
			continue
		}
		if _, ok := seen[entry.EventId]; ok {
			continue
		}
		seen[entry.EventId] = entry.CreatedAt
		ids = append(ids, entry.EventId)
		times = append(times, entry.CreatedAt)
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return delivered, first
	}
	var existing []struct {
		EventId   string
		CreatedAt int64
	}
	if err := db.Table("audit_logs").Select("created_at,event_id").Where("created_at IN ? AND event_id IN ?", times, ids).Find(&existing).Error; err != nil {
		return delivered, err
	}
	for _, event := range existing {
		if seen[event.EventId] == event.CreatedAt {
			delivered[event.EventId] = true
		}
	}
	pending := entries[:0]
	for _, entry := range entries {
		if !delivered[entry.EventId] {
			pending = append(pending, entry)
		}
	}
	if len(pending) > 0 && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if err := insertClickHouseAudits(ctx, pending); err != nil {
			return delivered, err
		}
		for _, entry := range pending {
			delivered[entry.EventId] = true
		}
	} else {
		for _, entry := range pending {
			if err := insertAuditLog(db, entry); err != nil {
				first = err
				continue
			}
			delivered[entry.EventId] = true
		}
	}
	return delivered, first
}

var (
	auditWake         = make(chan struct{}, 1)
	auditDeliverySlot = make(chan struct{}, 1)
	auditWorkerMu     sync.Mutex
	auditCancel       context.CancelFunc
	auditDone         chan struct{}
)

func FlushAuditOutbox() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return FlushAuditOutboxContext(ctx)
}

func FlushAuditOutboxContext(ctx context.Context) error {
	select {
	case auditDeliverySlot <- struct{}{}:
		defer func() { <-auditDeliverySlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	retryTokenAudits(ctx)
	for {
		rows, err := claimAuditEvents(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		delivery, cancel := context.WithTimeout(ctx, 10*time.Second)
		delivered, sendErr := deliverOperationAudits(delivery, rows)
		cancel()
		err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := common.GetTimestamp()
			for _, row := range rows {
				updates := map[string]any{"claim_until": 0, "last_error": ""}
				if delivered[row.EventId] {
					updates["delivered_at"] = now
				} else {
					delay := [...]int64{5, 15, 60, 300}
					updates["claim_until"] = now + delay[min(max(row.Attempts, 0), len(delay)-1)]
					updates["last_error"] = "Audit delivery failed"
				}
				if err := tx.Model(&AuditOutbox{}).Where("id = ? AND attempts = ? AND delivered_at = 0", row.Id, row.Attempts+1).Updates(updates).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if sendErr != nil || len(rows) < auditDeliveryBatch {
			return sendErr
		}
	}
}

func TriggerAuditDelivery(eventID string) {
	if eventID != "" {
		select {
		case auditWake <- struct{}{}:
		default:
		}
	}
}

func StartAuditOutbox() {
	auditWorkerMu.Lock()
	defer auditWorkerMu.Unlock()
	if auditCancel != nil {
		return
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		restoreTokenAudits()
	}
	ctx, cancel := context.WithCancel(context.Background())
	auditCancel = cancel
	auditDone = make(chan struct{})
	go func() {
		defer close(auditDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			run, stop := context.WithTimeout(ctx, 30*time.Second)
			err := FlushAuditOutboxContext(run)
			stop()
			if err != nil && ctx.Err() == nil {
				common.SysError(common.LogText("Audit outbox delivery pending, retry scheduled"))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-auditWake:
				// 合并突发请求，避免每次唤醒都产生一个小 part。
				select {
				case <-ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
	}()
}

func StopAuditOutbox() {
	auditWorkerMu.Lock()
	defer auditWorkerMu.Unlock()
	running := auditCancel != nil
	if running {
		auditCancel()
		<-auditDone
		auditCancel = nil
	}
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unresolvedTokenAudits.Range(func(_, v any) bool {
		if ctx.Err() != nil {
			return false
		}
		running = true
		candidate := v.(AuditOutbox)
		if _, err := reconcileTokenAudit(ctx, candidate); err != nil {
			retainTokenAudit(candidate)
		}
		return true
	})
	if running && DB != nil && LOG_DB != nil {
		if err := FlushAuditOutboxContext(ctx); err != nil {
			common.SysError(common.LogText("Audit shutdown flush pending: %s", err.Error()))
		}
	}
}
