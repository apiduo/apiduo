package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	gateAdvanceRevision    = "advance_revision"
	gateReleaseAll         = "release_all"
	gateReleaseConcurrency = "release_concurrency"
	gateSyncWindow         = "sync_window"
	gateReleaseCredit      = "release_inflight"
	gateFailedAdmission    = "failed_admission"

	codingBucketSum = "COALESCE(SUM(CASE WHEN status='reserved' AND reserved_quota>0 THEN reserved_quota WHEN status='settled' AND settled_quota>0 THEN settled_quota ELSE 0 END),0)"

	// P2-1 retry escalation thresholds. Window-sync rows escalate to authoritative SQL rebuild rather
	// than marking resolved_at; non-window idempotent cleanups slow down to hourly retries, never dropped.
	codingWindowCompensationEscalateAttempts       = 8
	codingWindowCompensationEscalateBackoffSeconds = 60
	codingNonWindowCompensationSlowAttempts        = 16
	codingNonWindowCompensationSlowRetrySeconds    = 3600
)

type CodingPlanGateCompensation struct {
	Id                 int64  `gorm:"primaryKey"`
	EventKey           string `gorm:"type:varchar(160);not null;uniqueIndex"`
	UserSubscriptionId int    `gorm:"index;index:idx_cpgc_sub_rev,priority:1;index:idx_cpgc_sub_pending,priority:1;index:idx_cpgc_pending_sub,priority:2"`
	SeatId             int
	RequestId          string `gorm:"type:varchar(128);index"`
	Kind               string `gorm:"type:varchar(32)"`
	WindowBucket       int64
	WindowRev          int64 `gorm:"index:idx_cpgc_sub_rev,priority:2"`
	WindowSum          int64
	WindowGeneration   int
	ShortMillis        int64
	LongMillis         int64
	CreditMember       string `gorm:"type:varchar(12)"`
	ResolvedAt         int64  `gorm:"index;index:idx_cpgc_sub_pending,priority:2;index:idx_cpgc_pending_sub,priority:1;index:idx_cpgc_pending_age,priority:1"`
	Attempts           int
	NextRetryAt        int64 `gorm:"index"`
	ClaimUntil         int64
	LastError          string `gorm:"type:varchar(255)"`
	CreatedAt          int64  `gorm:"index:idx_cpgc_pending_age,priority:2"`
	UpdatedAt          int64
}

func EnqueueCodingPlanGateCompensation(tx *gorm.DB, event *CodingPlanGateCompensation) error {
	if len(event.EventKey) > 160 {
		event.EventKey = fmt.Sprintf("gate:%x", common.Sha256Raw([]byte(event.EventKey)))
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event).Error
}

type codingGateEvents []CodingPlanGateCompensation

func (keys *codingGateEvents) enqueue(tx *gorm.DB, event CodingPlanGateCompensation) error {
	// 新状态迁移必须写入自己的意图，唯一键冲突不能确认另一条事件。
	if err := tx.Create(&event).Error; err != nil {
		return err
	}
	*keys = append(*keys, event)
	return nil
}

func (sub *UserSubscription) windowRows(db *gorm.DB) *gorm.DB {
	return db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND window_generation = ? AND status IN ?", sub.Id, sub.CodingWindowGeneration, []string{CodingReservationStatusReserved, CodingReservationStatusSettled})
}

// 订阅锁内、写入 reservation 后取本分钟最新快照。事件自带时长，重放不读取当前账本。
func (keys *codingGateEvents) syncWindow(tx *gorm.DB, sub *UserSubscription, r *CodingPlanReservation, kind, credit string) error {
	bucket := codingWindowBucket(r.ReservedAt)
	short, long := sub.CodingWindowSeconds()
	event := CodingPlanGateCompensation{
		EventKey: fmt.Sprintf("sync:%s:%d", r.RequestId, sub.CodingWindowRev), Kind: kind, RequestId: r.RequestId, UserSubscriptionId: sub.Id, SeatId: r.SeatId,
		WindowBucket: bucket, WindowGeneration: sub.CodingWindowGeneration, WindowRev: sub.CodingWindowRev,
		ShortMillis: short * 1000, LongMillis: long * 1000, CreditMember: credit,
	}
	if err := sub.windowRows(tx).Where("reserved_at >= ? AND reserved_at < ?", bucket*60, (bucket+1)*60).Select(codingBucketSum).Scan(&event.WindowSum).Error; err != nil {
		return err
	}
	return keys.enqueue(tx, event)
}

func (keys *codingGateEvents) advance(tx *gorm.DB, sub *UserSubscription, r *CodingPlanReservation) error {
	return keys.enqueue(tx, CodingPlanGateCompensation{EventKey: fmt.Sprintf("advance:%s:%d", r.RequestId, sub.CodingWindowRev), UserSubscriptionId: sub.Id, RequestId: r.RequestId, Kind: gateAdvanceRevision, WindowRev: sub.CodingWindowRev})
}

// set_window、未知类型及缺少窗口快照的旧事件只允许由权威重建结清。MySQL 默认排序规则会忽略大小写及尾空格。
var codingGateNonWindowKinds = []string{gateReleaseConcurrency, gateAdvanceRevision, gateReleaseCredit, gateFailedAdmission}
var codingGateSupportedKinds = append([]string{gateSyncWindow, gateReleaseAll}, codingGateNonWindowKinds...)

func codingGateKindColumn() string {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return "CAST(kind AS BINARY)"
	}
	return "kind"
}

// v2 release_all was a failed-admission cleanup. The new window columns
// are NULL after upgrade. Only a complete v4 window snapshot is replayable.
const codingGateValidWindow = "(COALESCE(window_rev,0)>0 AND COALESCE(window_bucket,0)>0 AND COALESCE(short_millis,0)>0 AND COALESCE(long_millis,0)>short_millis AND COALESCE(window_generation,-1)>=0 AND COALESCE(window_sum,-1)>=0)"

func codingGateTrustedPayload() string {
	return "(" + codingGateKindColumn() + " NOT IN ('sync_window','release_all') OR " + codingGateValidWindow + ")"
}

func codingGateBlockingKind() string {
	return "kind IS NULL OR " + codingGateKindColumn() + " NOT IN ?"
}

func legacyCodingGateEvents(db *gorm.DB) *gorm.DB {
	return db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0 AND ("+codingGateBlockingKind()+" OR NOT "+codingGateTrustedPayload()+")", codingGateSupportedKinds)
}

func pendingCodingWindowEvents(db *gorm.DB, sid int) *gorm.DB {
	return db.Model(&CodingPlanGateCompensation{}).Where("user_subscription_id = ? AND resolved_at = 0 AND ("+codingGateBlockingKind()+")", sid, codingGateNonWindowKinds)
}

func syncPendingCodingWindows(sid int) error {
	// P0-3: 未标 resolved_at 的未解决窗口事件（含乱序跳号保留的行）由这里按 id 顺序冲刷（自带 claim CAS 租约检查）。
	// 若前序版本尚未写入 Redis（仍在退避或已被认领），保持未解决并由下一次触发/维护按序收敛，绝不强行越权重放。
	err := flushCodingGateEvents(pendingCodingWindowEvents(DB, sid).Limit(20))
	if codingPlanWindowRecoveryRequired(err) {
		// 最后一笔退款后可能已不再是快检候选，损坏不能永久卡住重放。
		mark := DB.Model(&UserSubscription{}).Where("id = ? AND coding_enabled = ?", sid, true).UpdateColumn("coding_gate_recovery", true)
		return errors.Join(err, mark.Error)
	}
	return err
}

func (events codingGateEvents) apply() {
	events.applyCommitted(nil)
}

// 仅处理本事务新建的意图。维护可能已抢先认领，不能覆盖其尝试次数、租期或退避。
func (events codingGateEvents) applyCommitted(leases []string) bool {
	held := false
	for i := range events {
		e := &events[i]
		outcome, curHeld, err := e.applyOutcome(context.Background(), leases)
		if len(leases) > 0 && e.Kind == gateSyncWindow {
			held = curHeld
		}
		now := common.GetTimestamp()
		updates := map[string]any{"resolved_at": now}
		if outcome == codingApplyPendingOrder {
			// P0-3：Lua 只更新了局部桶/租约而未将 :applied 推进到本版本（乱序跳号），
			// 不标 resolved_at、不报错、不消耗 attempts，保留为未解决，交由后续事件推进或维护 flush 按序补齐。
			continue
		}
		if err != nil {
			message := []rune(err.Error())
			updates = map[string]any{"attempts": 1, "next_retry_at": now + 5, "last_error": string(message[:min(len(message), 255)])}
		}
		ack := DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Model(&CodingPlanGateCompensation{}).
			Where("id = ? AND event_key = ? AND resolved_at = 0 AND attempts = 0 AND claim_until = 0", e.Id, e.EventKey).Updates(updates)
		if pending := errors.Join(err, ack.Error); pending != nil {
			common.SysLog(common.LogText("Coding Plan gate compensation pending: %s", pending.Error()))
		}
	}
	return held
}

func ApplyCodingPlanGateCompensations(eventKeys []string) error {
	if len(eventKeys) == 0 {
		return nil
	}
	return flushCodingGateEvents(DB.Where("event_key IN ?", eventKeys))
}

func FlushCodingPlanGateCompensations(limit int) error {
	_, err := FlushCodingPlanGateCompensationsWithStats(context.Background(), limit)
	return err
}

type CodingGateFlushStats struct {
	RetryDue, FreshDue                          int
	RetryLimited, FreshLimited                  bool
	Due, FailedRetry, Flushed, Resolved, Failed int
	DueLimited                                  bool
}

func FlushCodingPlanGateCompensationsWithStats(ctx context.Context, limit int) (CodingGateFlushStats, error) {
	var stats CodingGateFlushStats
	if limit <= 0 {
		limit = 200
	}
	now := common.GetTimestamp()
	due := DB.WithContext(ctx).Where("resolved_at = 0 AND next_retry_at <= ? AND claim_until <= ? AND "+codingGateKindColumn()+" IN ? AND "+codingGateTrustedPayload(), now, now, codingGateSupportedKinds).
		Order("next_retry_at, id").Limit(limit + 1).Session(&gorm.Session{})
	// attempts 只增不减，先查重试再查新事件，两个结果不会包含同一事件。
	var retry, fresh []CodingPlanGateCompensation
	if err := due.Where("attempts > 0").Find(&retry).Error; err != nil {
		return stats, err
	}
	if err := due.Where("attempts = 0").Find(&fresh).Error; err != nil {
		return stats, err
	}
	stats.RetryDue, stats.FreshDue = len(retry), len(fresh)
	stats.RetryLimited, stats.FreshLimited = len(retry) > limit, len(fresh) > limit
	stats.Due = stats.RetryDue + stats.FreshDue
	stats.DueLimited = stats.RetryLimited || stats.FreshLimited
	// 重试保底四分之一，任一队列空出的名额给另一队列。
	n := min(len(retry), max((limit+3)/4, limit-len(fresh)))
	events := append(retry[:n], fresh[:min(len(fresh), limit-n)]...)
	err := stats.flush(ctx, events)
	return stats, err
}

func flushCodingGateEvents(query *gorm.DB) error {
	var events []CodingPlanGateCompensation
	if err := query.Where("resolved_at = 0 AND claim_until <= ? AND "+codingGateKindColumn()+" IN ? AND "+codingGateTrustedPayload(), common.GetTimestamp(), codingGateSupportedKinds).Order("id").Find(&events).Error; err != nil {
		return err
	}
	var stats CodingGateFlushStats
	return stats.flush(context.Background(), events)
}

func (stats *CodingGateFlushStats) flush(ctx context.Context, events []CodingPlanGateCompensation) error {
	var first error
	var escalations []int
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return errors.Join(first, err)
		}
		now := common.GetTimestamp()
		claim := DB.WithContext(ctx).Model(&CodingPlanGateCompensation{}).Where("id = ? AND resolved_at = 0 AND attempts = ? AND claim_until <= ?", event.Id, event.Attempts, now).
			Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "claim_until": now + 60})
		if claim.Error != nil {
			if first == nil {
				first = claim.Error
			}
			stats.Failed++
			continue
		}
		if claim.RowsAffected == 0 {
			continue
		}
		stats.Flushed++
		if event.Attempts > 0 {
			stats.FailedRetry++
		}
		outcome, _, err := event.applyOutcome(ctx, nil)
		now = common.GetTimestamp()
		updates := map[string]any{"claim_until": 0, "last_error": "", "resolved_at": now, "next_retry_at": 0}
		if outcome == codingApplyPendingOrder && err == nil {
			// P0-3：维护 flush 执行了乱序高版本行但 :applied 尚未覆盖它：释放 claim、回退本次 attempts 增量、
			// 不标 resolved_at、不报错（不增加 stats.Failed），短暂延后下次检查（next_retry_at = now + 2s）。
			updates["resolved_at"] = 0
			updates["attempts"] = event.Attempts
			updates["next_retry_at"] = now + 2
		} else if err != nil {
			if first == nil {
				first = err
			}
			backoff := [...]int64{5, 15, 60, 300}
			next := backoff[min(event.Attempts, len(backoff)-1)]
			escalateRecovery := false
			if event.Kind == gateSyncWindow || event.Kind == gateReleaseAll {
				if event.Attempts+1 >= codingWindowCompensationEscalateAttempts {
					// P2-1: Repeatedly failing window sync escalates to authoritative SQL rebuild rather
					// than spinning forever. Row stays unresolved (resolved_at=0) and converges via
					// idempotent replay once rebuild aligns Redis windows and :applied with SQL.
					next = codingWindowCompensationEscalateBackoffSeconds
					escalateRecovery = true
				}
			} else if event.Attempts+1 >= codingNonWindowCompensationSlowAttempts {
				// Non-window idempotent cleanups are never dropped (resolved_at stays 0); after repeated
				// failures they drop to hourly retries so poison rows stop hogging the retry budget.
				next = codingNonWindowCompensationSlowRetrySeconds
			}
			message := []rune(err.Error())
			updates["resolved_at"] = 0
			updates["last_error"] = string(message[:min(len(message), 255)])
			updates["next_retry_at"] = now + next
			if escalateRecovery {
				escalations = append(escalations, event.UserSubscriptionId)
			}
		}
		ack := DB.WithContext(ctx).Model(&CodingPlanGateCompensation{}).Where("id = ? AND attempts = ? AND resolved_at = 0", event.Id, event.Attempts+1).Updates(updates)
		if ack.Error != nil && first == nil {
			first = ack.Error
		}
		if outcome == codingApplyPendingOrder && err == nil {
			if ack.Error != nil {
				if first == nil {
					first = ack.Error
				}
				stats.Failed++
			}
		} else if err != nil || ack.Error != nil {
			stats.Failed++
		} else if ack.RowsAffected == 1 {
			stats.Resolved++
		}
	}
	for _, sid := range uniqueInts(escalations) {
		if markErr := DB.WithContext(ctx).Model(&UserSubscription{}).
			Where("id = ? AND coding_enabled = ? AND coding_gate_recovery = ?", sid, true, false).
			UpdateColumn("coding_gate_recovery", true).Error; markErr != nil && ctx.Err() == nil {
			common.SysLog(common.LogText("Coding Plan window compensation escalation mark failed subscription=%d: %s", sid, markErr.Error()))
		}
	}
	return first
}

func uniqueInts(vals []int) []int {
	if len(vals) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(vals))
	out := make([]int, 0, len(vals))
	for _, v := range vals {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

var errCodingGateOrderSkipped = errors.New("SKIPPED_ORDER")

type codingApplyOutcome int

const (
	codingApplyResolved codingApplyOutcome = iota
	codingApplyFailed
	codingApplyPendingOrder
)

func (event *CodingPlanGateCompensation) apply() error {
	return event.applyContext(context.Background())
}

func (event *CodingPlanGateCompensation) applyContext(ctx context.Context) error {
	// Pure Redis application keeps its historical signature and return contract:
	// out-of-order bucket updates succeeded locally (buckets repaired), so apply() returns nil.
	// Only callers that persist resolved_at (applyCommitted / maintenance flush) use applyOutcome
	// to decide whether the contiguous revision is confirmed.
	_, _, err := event.applyOutcome(ctx, nil)
	if errors.Is(err, errCodingGateOrderSkipped) {
		return nil
	}
	return err
}

// applyOutcome runs the Redis side effects and reports whether resolved_at may be written.
// Only sync_window / release_all that arrived ahead of contiguous :applied (pure gap) return
// codingApplyPendingOrder; late repairs on lost windows, tombstones, already-applied versions,
// or older generations all return codingApplyResolved exactly like before (P0-3 scope control).
func (event *CodingPlanGateCompensation) applyOutcome(ctx context.Context, leases []string) (codingApplyOutcome, bool, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return codingApplyFailed, false, err
	}
	var err error
	held := false
	if len(leases) > 0 && event.Kind == gateSyncWindow {
		held, err = event.syncRedisContext(ctx, leases)
	} else {
		err = event.applyRedisContext(ctx)
	}
	if errors.Is(err, errCodingGateOrderSkipped) {
		return codingApplyPendingOrder, held, nil
	}
	if err != nil {
		return codingApplyFailed, held, err
	}
	return codingApplyResolved, held, nil
}

func (event *CodingPlanGateCompensation) applyRedisContext(ctx context.Context) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	sid, id := event.UserSubscriptionId, event.RequestId
	switch event.Kind {
	case gateSyncWindow, gateReleaseAll:
		_, err := event.syncRedisContext(ctx, nil)
		return err
	case gateReleaseCredit:
		keys := append(codingPlanWindowAllKeys(sid), codingPlanGateHoldKey(sid))
		owner, ok := strings.CutPrefix(event.EventKey, "rollback:"+event.CreditMember+":")
		if !ok {
			owner = "" // Pre-attempt rollback.
		}
		return codingGateCompensationResult(codingPlanReleaseInflightScript.Run(ctx, common.RDB, keys, event.CreditMember, "", owner).Text())
	case gateFailedAdmission:
		// 失败准入可复用请求号，清理与下一次准入也按订阅锁串行。
		return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var sub UserSubscription
			if err := lockForUpdate(tx).Select("id").First(&sub, sid).Error; err != nil {
				return err
			}
			var r CodingPlanReservation
			q := tx.Select("id").Where("user_subscription_id = ? AND request_id = ?", sid, id).Limit(1).Find(&r)
			if q.Error != nil || q.RowsAffected > 0 {
				return q.Error
			}
			err := releaseCodingPlanGateStateContext(ctx, sid, event.SeatId, id)
			if codingPlanWindowRecoveryRequired(err) {
				err = errors.Join(err, releaseCodingPlanConcurrencyContext(ctx, sid, event.SeatId, id))
			}
			return errors.Join(releaseCodingPlanRPMContext(ctx, sid, id), err)
		})
	case gateReleaseConcurrency, gateAdvanceRevision:
		keys := []string{codingPlanGateHoldKey(sid), codingGateAppliedKey(sid)}
		if event.Kind == gateReleaseConcurrency {
			keys = append(keys, codingPlanConcurrencyKeys(sid, event.SeatId)...)
		}
		return codingGateCompensationResult(codingPlanReleaseConcurrencyScript.Run(ctx, common.RDB, keys, codingGateMember(id), event.WindowRev-1, event.WindowRev).Text())
	default:
		return errors.New("unknown Coding Plan gate compensation")
	}
}

func (event *CodingPlanGateCompensation) syncRedis(verify []string) (bool, error) {
	return event.syncRedisContext(context.Background(), verify)
}

func (event *CodingPlanGateCompensation) syncRedisContext(ctx context.Context, verify []string) (bool, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return false, err
	}
	sid := event.UserSubscriptionId
	hold := codingPlanGateHoldKey(sid)
	keys := append(codingPlanWindowAllKeys(sid), hold, codingPlanGateReadyKey(), hold+":generation", codingPlanWindowFloorKey(sid), codingGateAppliedKey(sid))
	if event.Kind == gateReleaseAll {
		keys = append(keys, codingPlanConcurrencyKeys(sid, event.SeatId)...)
	} else {
		keys = append(keys, verify...)
	}
	result, err := codingPlanSyncWindowScript.Run(ctx, common.RDB, keys,
		event.WindowBucket, codingWindowCenter(event.WindowBucket), event.WindowRev, event.WindowSum, event.WindowGeneration,
		event.ShortMillis, event.LongMillis, event.CreditMember, codingGateMember(event.RequestId), len(verify), event.WindowRev-1).Text()
	if err == nil && result == "LEASE_MISSING" {
		return false, nil
	}
	if err == nil && result == "SKIPPED_ORDER" {
		return false, errCodingGateOrderSkipped
	}
	return err == nil && result == "OK", codingGateCompensationResult(result, err)
}
