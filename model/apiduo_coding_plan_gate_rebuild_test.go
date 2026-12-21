package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func rebuildTestAudit(actor int) CodingPlanAudit {
	return func(action string, params map[string]any) AuditLog {
		params["reason"] = "verify windows"
		admin := &AuditAdminInfo{AdminID: actor, AdminRole: common.RoleAdminUser, AdminUsername: "operator"}
		entry := BuildOperationAuditLog(actor, admin.AdminRole, "snapshot", "192.0.2.1", action, params, admin, nil)
		entry.Method, entry.Route, entry.UserAgent = "POST", "/subscriptions/:id/gate/rebuild", "test-agent"
		return PrepareAuditLog(nil, entry)
	}
}

func checkRebuildOperation(t *testing.T, id string, sid int, state string) CodingPlanGateRebuildOp {
	t.Helper()
	var op CodingPlanGateRebuildOp
	require.NoError(t, DB.Where("operation_id = ?", id).First(&op).Error)
	require.Equal(t, state, op.State)
	assert.Equal(t, sid, op.UserSubscriptionId)
	var snapshot AuditLog
	require.NoError(t, common.UnmarshalJsonStr(op.Payload, &snapshot))
	require.NotEmpty(t, snapshot.EventId)
	assert.Equal(t, 42, snapshot.UserId)
	assert.Equal(t, "test-agent", snapshot.UserAgent)
	assert.Equal(t, "192.0.2.1", snapshot.Ip)
	assert.Equal(t, "/subscriptions/:id/gate/rebuild", snapshot.Route)
	require.NotEmpty(t, snapshot.RequestId)
	require.NotNil(t, snapshot.Other.Op)
	assert.Equal(t, common.RawMessage(`"verify windows"`), snapshot.Other.Op.Params["reason"])
	var rows []AuditOutbox
	require.NoError(t, DB.Where("event_id = ?", snapshot.EventId).Find(&rows).Error)
	if state == rebuildPending {
		assert.Zero(t, op.FinishedAt)
		assert.Empty(t, rows)
		return op
	}
	require.Len(t, rows, 1)
	assert.GreaterOrEqual(t, op.FinishedAt, op.StartedAt)
	assert.Equal(t, op.FinishedAt, op.UpdatedAt)
	var event AuditLog
	require.NoError(t, common.UnmarshalJsonStr(rows[0].Payload, &event))
	assert.Equal(t, snapshot.EventId, event.EventId)
	assert.Equal(t, snapshot.RequestId, event.RequestId)
	assert.Equal(t, snapshot.Other.AdminInfo, event.Other.AdminInfo)
	assert.Equal(t, "coding_plan.gate_rebuild", event.Action)
	require.NotNil(t, event.Other.Op)
	assert.Equal(t, event.Action, event.Other.Op.Action)
	assert.Equal(t, state == rebuildSucceeded, event.Success)
	params, err := common.Marshal(event.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"operation_id":%q,"user_subscription_id":%d,"reason":"verify windows","outcome":%q}`, id, sid, state), string(params))
	if state == rebuildSucceeded {
		assert.Equal(t, fmt.Sprintf("Rebuilt the gate for Coding Plan subscription %d", sid), event.Content)
		assert.Empty(t, op.FailureSummary)
	} else {
		assert.NotEmpty(t, op.FailureSummary)
		assert.Contains(t, event.Content, "operation "+id)
		if state == rebuildVerification {
			assert.Contains(t, event.Content, "requires verification")
		} else {
			assert.Contains(t, event.Content, "failed")
		}
	}
	return op
}

func TestCodingPlanGateRebuildOperationMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			ctx, sid, client := t.Context(), sub.Id, common.RDB
			audit := rebuildTestAudit(42)
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "window", 9))
			require.NoError(t, err)
			keys := codingPlanWindowAllKeys(sid)
			require.NoError(t, client.Del(ctx, keys...).Err())
			var holds atomic.Int32
			client.AddHook(gateCommandHook(func(cmd redis.Cmder) {
				if cmd.Name() == "set" && cmd.Args()[1] == codingPlanGateHoldKey(sid) {
					holds.Add(1)
				}
			}))

			other := sub
			other.Id, other.CodingEnabled = 0, false
			require.NoError(t, db.Create(&other).Error)
			for _, invalid := range []int{other.Id, other.Id + 1} {
				_, _, err := audit.RebuildCodingPlanGateWithOperation(ctx, invalid, "missing")
				require.ErrorIs(t, err, ErrCodingPlanSubscriptionMissing)
			}
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "bad/id")
			require.EqualError(t, err, "Invalid parameters")
			common.RedisEnabled = false
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "disabled")
			common.RedisEnabled = true
			require.ErrorIs(t, err, errCodingGateRebuilding)
			require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "mismatch", 0).Err())
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "not-ready")
			require.ErrorIs(t, err, errCodingGateRebuilding)
			require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "1", 0).Err())

			injected := errors.New("private SQL text")
			const hook = "test:reject_rebuild_insert"
			require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*CodingPlanGateRebuildOp); ok {
					tx.AddError(injected)
				}
			}))
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "no-intent")
			require.ErrorIs(t, err, injected)
			require.NoError(t, db.Callback().Create().Remove(hook))
			for _, table := range []any{&CodingPlanGateRebuildOp{}, &AuditOutbox{}} {
				var n int64
				require.NoError(t, db.Model(table).Count(&n).Error)
				assert.Zero(t, n)
			}
			assert.Zero(t, holds.Load())
			assert.Zero(t, client.Exists(ctx, keys...).Val())

			id, eventID, err := audit.rebuildGate(ctx, sid, "  first  ", func(sid int) error {
				op := checkRebuildOperation(t, "first", sid, rebuildPending)
				assert.Equal(t, op.StartedAt+60, op.LeaseUntil)
				assert.Zero(t, client.Exists(ctx, keys...).Val())
				_, _, err := audit.RebuildCodingPlanGateWithOperation(ctx, sid, "first")
				require.EqualError(t, err, "Coding Plan gate rebuild is already in progress")
				return RebuildCodingPlanGateState(sid)
			}, 10*time.Second)
			require.NoError(t, err)
			assert.Equal(t, "first", id)
			checkRebuildOperation(t, id, sid, rebuildSucceeded)
			assertCodingGateWindows(t, sid, map[string]string{"window": "9"})
			common.RedisEnabled = false
			same, replay, err := audit.RebuildCodingPlanGateWithOperation(ctx, sid, id)
			common.RedisEnabled = true
			require.NoError(t, err)
			assert.Equal(t, id, same)
			assert.Equal(t, eventID, replay)
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, other.Id, id)
			require.EqualError(t, err, "Invalid parameters")
			_, _, err = rebuildTestAudit(43).RebuildCodingPlanGateWithOperation(ctx, sid, id)
			require.EqualError(t, err, "Invalid parameters")
			assert.EqualValues(t, 1, holds.Load())

			owner, err := holdCodingPlanGate(sid)
			require.NoError(t, err)
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "busy")
			require.ErrorIs(t, err, errCodingGateRebuilding)
			assert.Equal(t, owner, client.Get(ctx, codingPlanGateHoldKey(sid)).Val())
			unholdCodingPlanGate(sid, owner)
			before := holds.Load()
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "busy")
			require.ErrorIs(t, err, errCodingGateRebuilding)
			assert.Equal(t, before, holds.Load())
			checkRebuildOperation(t, "busy", sid, rebuildFailed)
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "Busy")
			require.NoError(t, err)
			checkRebuildOperation(t, "Busy", sid, rebuildSucceeded)

			_, _, err = audit.rebuildGate(ctx, sid, "storage", func(int) error { return injected }, time.Second)
			require.ErrorIs(t, err, injected)
			failed := checkRebuildOperation(t, "storage", sid, rebuildFailed)
			assert.NotContains(t, failed.FailureSummary, injected.Error())
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "storage")
			require.EqualError(t, err, "Coding Plan operation failed")

			require.NoError(t, client.Del(ctx, keys...).Err())
			require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*AuditOutbox); ok {
					tx.AddError(injected)
				}
			}))
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "rollback")
			require.ErrorIs(t, err, injected)
			assertCodingGateWindows(t, sid, map[string]string{"window": "9"})
			rolled := checkRebuildOperation(t, "rollback", sid, rebuildPending)
			assert.Less(t, rolled.LeaseUntil, common.GetTimestamp())
			n, err := ReconcileCodingPlanGateRebuildOpsContext(ctx, 0)
			require.ErrorIs(t, err, injected)
			assert.Zero(t, n)
			checkRebuildOperation(t, "rollback", sid, rebuildPending)
			require.NoError(t, db.Callback().Create().Remove(hook))

			require.NoError(t, client.Del(ctx, keys...).Err())
			require.PanicsWithValue(t, "exit after swap", func() {
				_, _, _ = audit.rebuildGate(ctx, sid, "crash", func(sid int) error {
					require.NoError(t, RebuildCodingPlanGateState(sid))
					panic("exit after swap")
				}, time.Second)
			})
			assertCodingGateWindows(t, sid, map[string]string{"window": "9"})
			crash := checkRebuildOperation(t, "crash", sid, rebuildPending)
			n, err = ReconcileCodingPlanGateRebuildOpsContext(ctx, 0)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			verify := checkRebuildOperation(t, "rollback", sid, rebuildVerification)
			assert.Equal(t, rolled.Payload, verify.Payload)
			checkRebuildOperation(t, "crash", sid, rebuildPending)
			require.NoError(t, db.Model(&crash).UpdateColumn("lease_until", 0).Error)
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			n, err = ReconcileCodingPlanGateRebuildOpsContext(cancelled, 0)
			require.ErrorIs(t, err, context.Canceled)
			assert.Zero(t, n)

			before = holds.Load()
			var wg sync.WaitGroup
			var flagged atomic.Int32
			for range 2 {
				wg.Go(func() {
					n, err := ReconcileCodingPlanGateRebuildOpsContext(ctx, 1)
					assert.NoError(t, err)
					flagged.Add(int32(n))
				})
			}
			wg.Wait()
			assert.EqualValues(t, 1, flagged.Load())
			n, err = ReconcileCodingPlanGateRebuildOpsContext(ctx, 0)
			require.NoError(t, err)
			assert.Zero(t, n)
			changed, err := crash.finish(ctx, rebuildSucceeded, "", 0)
			require.NoError(t, err)
			assert.False(t, changed)
			for _, id := range []string{"crash", "rollback"} {
				checkRebuildOperation(t, id, sid, rebuildVerification)
				_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, id)
				require.EqualError(t, err, "Coding Plan gate rebuild requires verification")
			}
			assert.Equal(t, before, holds.Load())
			_, _, err = audit.RebuildCodingPlanGateWithOperation(ctx, sid, "verified-new")
			require.NoError(t, err)
			checkRebuildOperation(t, "verified-new", sid, rebuildSucceeded)
			var count int64
			require.NoError(t, db.Model(&AuditOutbox{}).Count(&count).Error)
			assert.EqualValues(t, 7, count)
		})
	}
}

func TestCodingPlanGateRebuildConcurrentMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sid := seedCodingPlanMatrixAdmission(t, db).sub.Id
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			// 两个请求都读到空行后再竞争唯一键，执行者等另一方重读 pending。
			var arrivals, runs atomic.Int32
			both, release := make(chan struct{}), make(chan struct{})
			audit := CodingPlanAudit(func(action string, params map[string]any) AuditLog {
				if arrivals.Add(1) == 2 {
					close(both)
				}
				select {
				case <-both:
				case <-ctx.Done():
				}
				return rebuildTestAudit(42)(action, params)
			})
			rebuild := func(sid int) error {
				runs.Add(1)
				select {
				case <-release:
					return RebuildCodingPlanGateState(sid)
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			results := make(chan error, 2)
			for range 2 {
				go func() {
					_, _, err := audit.rebuildGate(ctx, sid, "shared", rebuild, 10*time.Second)
					results <- err
				}()
			}
			loser := <-results
			close(release)
			winner := <-results
			require.EqualError(t, loser, "Coding Plan gate rebuild is already in progress")
			require.NoError(t, winner)
			_, _, err := audit.rebuildGate(ctx, sid, "shared", rebuild, 10*time.Second)
			require.NoError(t, err)
			assert.EqualValues(t, 1, runs.Load())
			checkRebuildOperation(t, "shared", sid, rebuildSucceeded)
			var count int64
			require.NoError(t, db.Model(&AuditOutbox{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)

			// 在重建回调内把初始租约移到过去，等待真实 ticker 续租后再让过期扫描尝试 CAS。
			renewed := make(chan struct{}, 1)
			const hook = "test:observe_renew"
			require.NoError(t, db.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
				values, ok := tx.Statement.Dest.(map[string]any)
				if ok && values["lease_until"] != nil && values["state"] == nil && values["updated_at"] != nil {
					select {
					case renewed <- struct{}{}:
					default:
					}
				}
			}))
			_, _, err = audit.rebuildGate(ctx, sid, "slow", func(sid int) error {
				ongoing := checkRebuildOperation(t, "slow", sid, rebuildPending)
				now := ongoing.StartedAt
				require.NoError(t, db.Model(&ongoing).UpdateColumns(map[string]any{"started_at": now - 70, "lease_until": now - 10}).Error)
				select {
				case <-renewed:
				case <-ctx.Done():
					return ctx.Err()
				}
				current := checkRebuildOperation(t, "slow", sid, rebuildPending)
				assert.GreaterOrEqual(t, current.LeaseUntil, now+60)
				changed, err := ongoing.finish(ctx, rebuildVerification, "stale scan", now)
				require.NoError(t, err)
				assert.False(t, changed)
				n, err := ReconcileCodingPlanGateRebuildOpsContext(ctx, 0)
				require.NoError(t, err)
				assert.Zero(t, n)
				return RebuildCodingPlanGateState(sid)
			}, 20*time.Millisecond)
			require.NoError(t, err)
			require.NoError(t, db.Callback().Update().Remove(hook))
			checkRebuildOperation(t, "slow", sid, rebuildSucceeded)
		})
	}
}

func TestCodingPlanGateRebuildReconcileMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			ctx := t.Context()
			now := common.GetTimestamp()
			rows := make([]CodingPlanGateRebuildOp, 22)
			for i := range rows {
				id := fmt.Sprintf("stale-%d", i)
				entry := rebuildTestAudit(42)(gateRebuildAction, map[string]any{"user_subscription_id": 17, "operation_id": id})
				payload, err := common.Marshal(entry)
				require.NoError(t, err)
				rows[i] = CodingPlanGateRebuildOp{OperationId: gateRebuildID(id), UserSubscriptionId: 17, State: rebuildPending, StartedAt: now - 120, LeaseUntil: now - 60, Payload: string(payload)}
			}
			require.NoError(t, db.Create(&rows).Error)
			var first AuditLog
			require.NoError(t, common.UnmarshalJsonStr(rows[0].Payload, &first))
			const fail = "test:fail_one_recovery"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(fail, func(tx *gorm.DB) {
				if row, ok := tx.Statement.Dest.(*AuditOutbox); ok && row.EventId == first.EventId {
					tx.AddError(errors.New("first insert rejected"))
				}
			}))
			n, err := ReconcileCodingPlanGateRebuildOpsContext(ctx, 0)
			require.ErrorContains(t, err, "first insert rejected")
			assert.Equal(t, 19, n)
			require.NoError(t, db.Callback().Create().Remove(fail))
			checkRebuildOperation(t, "stale-0", 17, rebuildPending)
			checkRebuildOperation(t, "stale-19", 17, rebuildVerification)
			checkRebuildOperation(t, "stale-20", 17, rebuildPending)
			var monitor CodingPlanQueueMonitor
			w, err := monitor.Read(ctx)
			require.NoError(t, err)
			assert.Equal(t, 3, w.RebuildPending)
			assert.Equal(t, 19, w.RebuildVerification)
			assert.False(t, w.RebuildLimited)
			assert.GreaterOrEqual(t, w.OldestRebuildAge, int64(120))
			n, err = ReconcileCodingPlanGateRebuildOpsContext(ctx, 1)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			checkRebuildOperation(t, "stale-0", 17, rebuildVerification)
			n, err = ReconcileCodingPlanGateRebuildOpsContext(ctx, 20)
			require.NoError(t, err)
			assert.Equal(t, 2, n)
			var total int64
			require.NoError(t, db.Model(&AuditOutbox{}).Count(&total).Error)
			assert.EqualValues(t, 22, total)
		})
	}
}
