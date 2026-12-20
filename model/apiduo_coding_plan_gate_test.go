package model

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func codingGateSeat(t *testing.T, sub UserSubscription, name string, limit int) (*CodingPlanSeatView, CodingPlanAdmissionRequest) {
	t.Helper()
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: name, Kind: "project", ConcurrencyLimit: limit})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, name, 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, name, 5)
	req.TokenId = token.Id
	return seat, req
}

func TestCodingPlanSeatConcurrency(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingConcurrencyLimit = 3, 1, 3
	}).sub
	ctx := t.Context()
	for _, n := range []int{-1, 4, 1001} {
		_, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "bad", Kind: "project", ConcurrencyLimit: n})
		require.ErrorContains(t, err, "Coding Plan seat concurrency limit")
	}
	a, ra := codingGateSeat(t, sub, "a", 0)
	b, rb := codingGateSeat(t, sub, "b", 2)
	assert.Equal(t, 1, a.EffectiveConcurrencyLimit)
	assert.Equal(t, 2, b.EffectiveConcurrencyLimit)
	require.True(t, a.ConcurrencyAvailable)
	_, err := PreConsumeCodingPlanSubscription(ra)
	require.NoError(t, err)
	require.NoError(t, acquireCodingPlanConcurrency(sub.Id, a.Id, "a", 1, 1))
	ra.RequestId = "blocked"
	_, err = PreConsumeCodingPlanSubscription(ra)
	assertCodingGateError(t, err, "coding_seat_concurrency_exhausted", 429)
	assert.EqualError(t, err, "Coding Plan seat concurrency limit reached")
	for _, table := range []any{&CodingPlanReservation{}, &SubscriptionPreConsumeRecord{}} {
		var count int64
		require.NoError(t, DB.Model(table).Where("request_id = ?", ra.RequestId).Count(&count).Error)
		assert.Zero(t, count)
	}
	assert.False(t, common.RDB.HExists(ctx, codingPlanWindowShortQuotaKey(sub.Id), codingGateMember("blocked")).Val())
	for _, id := range []string{"b", "b2"} {
		rb.RequestId = id
		_, err = PreConsumeCodingPlanSubscription(rb)
		require.NoError(t, err)
	}
	_, err = PreConsumeCodingPlanSubscription(ra)
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
	key := codingPlanSeatConcurrencyKey(sub.Id, b.Id)
	require.NoError(t, common.RDB.ZAdd(ctx, key, &redis.Z{Member: codingGateMember("expired"), Score: 1}).Err())
	list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	require.True(t, list.ConcurrencyAvailable)
	assert.Equal(t, 1, list.CodingSeatConcurrencyLimit)
	require.Len(t, list.Seats, 2)
	for _, v := range list.Seats {
		switch v.Id {
		case a.Id:
			assert.Equal(t, 1, v.ActiveConcurrency)
		case b.Id:
			assert.Equal(t, 2, v.ActiveConcurrency)
		default:
			t.Fatalf("unexpected seat %d", v.Id)
		}
	}
	for _, id := range []int{a.Id, b.Id} {
		_, err = UpdateCodingPlanSeat(sub.UserId, sub.Id, id, CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(4)})
		require.Error(t, err)
	}
	view, err := UpdateCodingPlanSeat(sub.UserId, sub.Id, b.Id, CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(0)})
	require.NoError(t, err)
	assert.Equal(t, 1, view.EffectiveConcurrencyLimit)
	assert.Equal(t, 2, view.ActiveConcurrency)
	_, err = UpdateCodingPlanConcurrency(sub.Id, 3, 1)
	require.NoError(t, err)
	held, err := RenewCodingPlanConcurrencyLease(sub.Id, b.Id, "b")
	require.NoError(t, err)
	require.True(t, held)
	require.NoError(t, SettleCodingPlanReservation("b", 0))
	assert.ErrorIs(t, common.RDB.ZScore(ctx, key, codingGateMember("b")).Err(), redis.Nil)
	_, err = PreConsumeCodingPlanSubscription(ra)
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
	require.NoError(t, RefundCodingPlanSubscription("a"))
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "b2").Update("updated_at", GetDBTimestamp()-10000).Error)
	swept, err := SweepStaleCodingPlanReservations(0, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, swept)
	assert.ErrorIs(t, common.RDB.ZScore(ctx, key, codingGateMember("b2")).Err(), redis.Nil)
	assert.Zero(t, common.RDB.ZCard(ctx, codingPlanConcurrencyKey(sub.Id)).Val())
	_, err = PreConsumeCodingPlanSubscription(ra)
	require.NoError(t, err)
}

func TestCodingPlanGateLeaseLifecycle(t *testing.T) {
	ctx := t.Context()
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatTokenLimit, s.CodingSeatConcurrencyLimit = 2, 2, 1
		p.CodingTeamSeats = 2
	}).sub
	seat, r := codingGateSeat(t, sub, "active", 2)
	key := codingPlanSeatConcurrencyKey(sub.Id, seat.Id)
	_, err := PreConsumeCodingPlanSubscription(r)
	require.NoError(t, err)
	require.NoError(t, common.RDB.ZRem(ctx, key, codingGateMember(r.RequestId)).Err())
	held, err := RenewCodingPlanConcurrencyLease(sub.Id, seat.Id, r.RequestId)
	require.NoError(t, err)
	assert.False(t, held)
	assert.Zero(t, common.RDB.ZCard(ctx, key).Val())
	require.NoError(t, acquireCodingPlanConcurrency(sub.Id, seat.Id, r.RequestId, 2, 2))
	for _, status := range []string{CodingSeatSuspended, CodingSeatArchived} {
		_, err = CodingPlanAudit(nil).ChangeSeat(sub.UserId, sub.Id, seat.Id, status, nil)
		require.NoError(t, err)
		r.RequestId = status
		_, err = PreConsumeCodingPlanSubscription(r)
		require.Error(t, err)
		for _, k := range []string{key, codingPlanConcurrencyKey(sub.Id)} {
			assert.Equal(t, []string{codingGateMember("active")}, common.RDB.ZRange(ctx, k, 0, -1).Val())
		}
	}
	require.NoError(t, RefundCodingPlanSubscription("active"))
	assert.Zero(t, common.RDB.ZCard(ctx, key).Val())
}

func assertCodingGateWindows(t *testing.T, sid int, want map[string]string) {
	t.Helper()
	keys := codingPlanWindowAllKeys(sid)
	expected := make(map[string]string, len(want))
	for id, v := range want {
		expected[codingGateMember(id)] = v
	}
	require.Len(t, expected, len(want))
	for i := range 2 {
		got, err := common.RDB.HGetAll(t.Context(), keys[2*i+1]).Result()
		require.NoError(t, err)
		assert.Equal(t, expected, got)
		var sum int64
		for id, v := range got {
			n, err := strconv.ParseInt(v, 10, 64)
			require.NoError(t, err)
			sum += n
			require.NoError(t, common.RDB.ZScore(t.Context(), keys[2*i], id).Err())
		}
		assert.EqualValues(t, len(want), common.RDB.ZCard(t.Context(), keys[2*i]).Val())
		used, err := common.RDB.Get(t.Context(), keys[4+i]).Int64()
		require.NoError(t, err)
		assert.Equal(t, sum, used)
	}
}

func TestCodingPlanGateHoldDefersReleases(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 2
	}).sub
	seat, req := codingGateSeat(t, sub, "settling", 2)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	req.RequestId = "refunding"
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("settling", 0))
	require.NoError(t, RefundCodingPlanSubscription("refunding"))
	keys := []string{"settle_release:settling", "release:refunding"}
	require.ErrorContains(t, ApplyCodingPlanGateCompensations(keys), "REBUILDING")
	var pending []CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").Find(&pending).Error)
	require.Len(t, pending, 2)
	for _, event := range pending {
		assert.Contains(t, event.LastError, "REBUILDING")
		assert.Equal(t, 2, event.Attempts)
	}
	for _, key := range codingPlanConcurrencyKeys(sub.Id, seat.Id) {
		assert.ElementsMatch(t, []string{codingGateMember("settling"), codingGateMember("refunding")}, common.RDB.ZRange(t.Context(), key, 0, -1).Val())
	}
	assertCodingGateWindows(t, sub.Id, map[string]string{"settling": "5", "refunding": "5"})
	unholdCodingPlanGate(sub.Id, owner)
	require.NoError(t, ApplyCodingPlanGateCompensations(keys))
	for _, key := range codingPlanConcurrencyKeys(sub.Id, seat.Id) {
		assert.Zero(t, common.RDB.ZCard(t.Context(), key).Val())
	}
	assertCodingGateWindows(t, sub.Id, map[string]string{"settling": "5"})
	var resolved int64
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("resolved_at > 0 AND event_key IN ?", keys).Count(&resolved).Error)
	assert.EqualValues(t, 2, resolved)
}

// 旧用例模拟窗口与租约局部丢失，保留全局就绪状态。
func clearCodingGateData(t *testing.T) {
	t.Helper()
	require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
	require.NoError(t, common.RDB.Set(t.Context(), codingPlanGateReadyKey(), "1", 0).Err())
}

func TestCodingPlanGateRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).Updates(map[string]any{"coding_team_seats": 2, "coding_seat_concurrency_limit": 2, "coding_reset_total": 1}).Error)
			seat, r := codingGateSeat(t, sub, "inflight", 0)
			ctx := t.Context()
			client := common.RDB
			key := codingPlanSeatConcurrencyKey(sub.Id, seat.Id)
			hold := codingPlanGateHoldKey(sub.Id)
			require.NoError(t, client.Set(ctx, hold, 1, time.Minute).Err())
			_, err := PreConsumeCodingPlanSubscription(r)
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			require.NoError(t, client.Del(ctx, hold).Err())
			for _, id := range []string{"inflight", "done"} {
				r.RequestId = id
				_, err = PreConsumeCodingPlanSubscription(r)
				require.NoError(t, err)
			}
			n, err := ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Zero(t, n)
			common.RedisEnabled = false
			require.NoError(t, SettleCodingPlanReservation("done", -2))
			require.NoError(t, AdjustCodingPlanWindowUsage("inflight", -1))
			require.NoError(t, FlushCodingPlanGateCompensations(200), "pending events are still in backoff")
			common.RedisEnabled = true
			var pending []CodingPlanGateCompensation
			require.NoError(t, db.Where("resolved_at = 0").Find(&pending).Error)
			require.Len(t, pending, 3)
			for _, e := range pending {
				assert.Equal(t, 1, e.Attempts)
				assert.NotEmpty(t, e.LastError)
				assert.Positive(t, e.NextRetryAt)
			}
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Update("next_retry_at", 0).Error)
			require.NoError(t, FlushCodingPlanGateCompensations(200))
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			assert.Equal(t, []string{codingGateMember("inflight")}, client.ZRange(ctx, key, 0, -1).Val())
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("kind = ?", "set_window").Update("resolved_at", 0).Error)
			require.NoError(t, FlushCodingPlanGateCompensations(200))
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			clearCodingGateData(t)
			for _, k := range []string{key, codingPlanConcurrencyKey(sub.Id)} {
				require.NoError(t, client.ZAdd(ctx, k, &redis.Z{Member: codingGateMember("leak"), Score: 1}).Err())
			}
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assert.Zero(t, client.Exists(ctx, hold).Val())
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			for _, k := range []string{key, codingPlanConcurrencyKey(sub.Id)} {
				assert.Equal(t, []string{codingGateMember("inflight")}, client.ZRange(ctx, k, 0, -1).Val())
			}
			require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", "done").Update("reserved_at", 1).Error)
			require.NoError(t, RebuildCodingPlanGateState(sub.Id))
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4"})
			updated, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
			require.NoError(t, err)
			assert.Equal(t, 1, updated.CodingWindowGeneration)
			r.RequestId = "new"
			_, err = PreConsumeCodingPlanSubscription(r)
			require.NoError(t, err)
			clearCodingGateData(t)
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assertCodingGateWindows(t, sub.Id, map[string]string{"new": "5"})
			assert.ElementsMatch(t, []string{codingGateMember("new"), codingGateMember("inflight")}, client.ZRange(ctx, key, 0, -1).Val())
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Zero(t, n)
			common.RedisEnabled = false
			for range 2 {
				require.NoError(t, RefundCodingPlanSubscription("new"))
			}
			common.RedisEnabled = true
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{"release:new"}))
			assertCodingGateWindows(t, sub.Id, map[string]string{})
			require.NoError(t, RefundCodingPlanSubscription("inflight"))
			assert.Zero(t, client.ZCard(ctx, key).Val())
			assert.Zero(t, client.ZCard(ctx, codingPlanConcurrencyKey(sub.Id)).Val())
			var count int64
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Count(&count).Error)
			assert.Zero(t, count)
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Zero(t, n)
		})
	}
}

func TestCodingPlanGateOfflineTasksAndRollback(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.AmountTotal = 8 }).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "task", 5))
	require.NoError(t, err)
	for range 2 {
		err = AdjustCodingPlanWindowUsage("task", 5)
		assertCodingGateError(t, err, codingplan.CodeMonthlyQuotaExhausted, 403)
		assertCodingGateWindows(t, sub.Id, map[string]string{"task": "5"})
	}
	require.NoError(t, SettleCodingPlanReservation("task", 0))
	task := &Task{TaskID: "task", UserId: sub.UserId, Status: TaskStatusInProgress, Quota: 5, SubmitTime: time.Now().Unix()}
	task.PrivateData.BillingSource = "subscription"
	task.PrivateData.SubscriptionId = sub.Id
	task.PrivateData.Execution = &TaskExecutionSnapshot{RequestID: "task"}
	insertTask(t, task)
	client := common.RDB
	broken := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	require.NoError(t, broken.Close())
	common.RDB = broken
	_, err = task.SettleQuota(t.Context(), 7)
	require.NoError(t, err)
	delta, err := task.SettleQuota(t.Context(), 6)
	require.NoError(t, err)
	assert.Equal(t, -1, delta)
	common.RDB = client
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"task_window:task:4"}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"task": "6"})
	// 较新的目标已过保留期，旧补偿仍然不得覆盖当前结算金额。
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("event_key = ?", "task_window:task:4").Update("resolved_at", 1).Error)
	n, err := PruneCodingPlanGateCompensations(0, 0) // 已处理项已过期
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"task_window:task:3"}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"task": "6"})
	common.RDB = nil
	require.NoError(t, task.RefundFunding(t.Context()))
	releaseCodingPlanFailedAdmission(sub.Id, 0, "failed")
	common.RDB = client
	require.NoError(t, acquireCodingPlanConcurrency(sub.Id, 0, "failed", 2, 0))
	require.NoError(t, reserveCodingPlanWindows(sub.Id, "failed", 1, 30, 100, 0, 0))
	var pending []CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").Find(&pending).Error)
	require.Len(t, pending, 2)
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Update("next_retry_at", 0).Error)
	require.NoError(t, FlushCodingPlanGateCompensations(10))
	assertCodingGateWindows(t, sub.Id, map[string]string{})
	assert.Zero(t, client.ZCard(t.Context(), codingPlanConcurrencyKey(sub.Id)).Val())
}

func TestCodingPlanGateAndSeatAvailability(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats = 2
		s.CodingSeatConcurrencyLimit = 1
	}).sub
	seat, _ := codingGateSeat(t, sub, "desk", 0)
	budget := codingUsageBudget(&sub, time.Now().Unix())
	require.True(t, budget.GateAvailable)
	client := common.RDB
	broken := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	require.NoError(t, broken.Close())
	common.RDB = broken
	defer func() { common.RDB = client }()
	offline := codingUsageBudget(&sub, time.Now().Unix())
	assert.False(t, offline.GateAvailable)
	list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	assert.False(t, list.ConcurrencyAvailable)
	common.RedisEnabled = false
	view, err := UpdateCodingPlanSeat(sub.UserId, sub.Id, seat.Id, CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(2)})
	require.NoError(t, err)
	assert.False(t, view.ConcurrencyAvailable)
	assert.Equal(t, 2, view.EffectiveConcurrencyLimit)
	assert.Zero(t, view.ActiveConcurrency)
}

func TestCodingPlanGateRebuildInterleaving(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "closing", 7))
	require.NoError(t, err)
	// 扫描后、写回前，一笔旧请求完成退款，另一笔已通过准入的预扣才提交。
	const hook = "coding_gate_rebuild_interleave"
	inserted := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); !ok || inserted {
			return
		}
		inserted = true
		require.NoError(t, RefundCodingPlanSubscription("closing"))
		_, _, err := preConsumeCodingPlanSubscriptionTx(admissionRequest(sub, "late", 6), GetDBTimestamp(), codingPlanAdmissionLease{concurrency: sub.CodingConcurrencyLimit})
		require.NoError(t, err)
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	require.True(t, inserted)
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"release:closing"}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"late": "6"})
	assert.Equal(t, []string{codingGateMember("late")}, common.RDB.ZRange(t.Context(), codingPlanConcurrencyKey(sub.Id), 0, -1).Val())
}

func TestCodingPlanGateRebuildWindowsAndUncappedSeats(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 2, 60, 600
	}).sub
	seat, r := codingGateSeat(t, sub, "uncapped", 0)
	_, err := PreConsumeCodingPlanSubscription(r)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", r.RequestId).Update("reserved_at", GetDBTimestamp()-120).Error)
	r.Amount, r.RequestId = 0, "free"
	_, err = AdmitFreeCodingPlanRequest(r)
	require.NoError(t, err)
	client, ctx := common.RDB, t.Context()
	clearCodingGateData(t)
	n, err := ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Zero(t, client.Exists(ctx, codingPlanSeatConcurrencyKey(sub.Id, seat.Id)).Val())
	assert.EqualValues(t, 2, client.ZCard(ctx, codingPlanConcurrencyKey(sub.Id)).Val())
	gate, err := GetCodingPlanGateUsage(sub.Id, 60, 600)
	require.NoError(t, err)
	assert.Zero(t, gate.Window5hUsed)
	assert.EqualValues(t, 5, gate.WindowWeekUsed)
	assert.Positive(t, client.PTTL(ctx, codingPlanWindowLongUsedKey(sub.Id)).Val())
	n, err = ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, SettleCodingPlanReservation("uncapped", 0))
	require.NoError(t, SettleCodingPlanReservation("free", 0))
	clearCodingGateData(t)
	n, err = ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, "5", client.HGet(ctx, codingPlanWindowLongQuotaKey(sub.Id), codingGateMember("uncapped")).Val())
	assert.Zero(t, client.Exists(ctx, codingPlanWindowShortQuotaKey(sub.Id)).Val())
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("user_subscription_id = ?", sub.Id).Update("reserved_at", 1).Error)
	clearCodingGateData(t)
	n, err = ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowLongQuotaKey(sub.Id)).Val())
}

func TestCodingPlanGateEnqueueFailureRollsBackSettlement(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "atomic", 7))
	require.NoError(t, err)
	const hook = "coding_gate_queue_error"
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if e, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok && e.Kind == gateReleaseConcurrency {
			tx.AddError(errors.New("queue write failed"))
		}
	}))
	defer func() { assert.NoError(t, DB.Callback().Create().Remove(hook)) }()
	require.ErrorContains(t, SettleCodingPlanReservation("atomic", -2), "queue write failed")
	var r CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "atomic").First(&r).Error)
	assert.Equal(t, CodingReservationStatusReserved, r.Status)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
	var count int64
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Count(&count).Error)
	assert.Zero(t, count)
	assertCodingGateWindows(t, sub.Id, map[string]string{"atomic": "7"})
	assert.EqualValues(t, 1, common.RDB.ZCard(t.Context(), codingPlanConcurrencyKey(sub.Id)).Val())
}

func TestCodingPlanGateParallelSeatCap(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 1
	}).sub
	seat, r := codingGateSeat(t, sub, "race", 0)
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		req := r
		req.RequestId += strconv.Itoa(i)
		go func() { <-start; _, err := PreConsumeCodingPlanSubscription(req); results <- err }()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	assertCodingGateError(t, second, codingplan.CodeSeatConcurrencyExhausted, 429)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, r.Amount, sub.AmountUsed)
	for _, key := range []string{codingPlanConcurrencyKey(sub.Id), codingPlanSeatConcurrencyKey(sub.Id, seat.Id)} {
		assert.EqualValues(t, 1, common.RDB.ZCard(t.Context(), key).Val())
	}
}

func TestCodingPlanGatePositiveAdjustmentOfflineRollback(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.AmountTotal = 8 }).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "rollback", 5))
	require.NoError(t, err)
	const hook = "coding_gate_adjust_disconnect"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); ok {
			common.RedisEnabled = false
		}
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	err = AdjustCodingPlanWindowUsage("rollback", 5)
	assertCodingGateError(t, err, codingplan.CodeMonthlyQuotaExhausted, 403)
	assertCodingGateError(t, AdjustCodingPlanWindowUsage("rollback", 1), codingplan.CodeGateUnavailable, 503)
	var pending CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&pending).Error)
	assert.Equal(t, "reserve_adjust_rollback:rollback:1", pending.EventKey)
	assert.EqualValues(t, 5, pending.TargetQuota)
	common.RedisEnabled = true
	assertCodingGateWindows(t, sub.Id, map[string]string{"rollback": "10"})
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{pending.EventKey}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"rollback": "5"})
}

func TestCodingPlanGateAdmissionRetryAndRefund(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	common.RedisEnabled = false
	releaseCodingPlanFailedAdmission(sub.Id, 0, "retry")
	common.RedisEnabled = true
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "retry", 3))
	require.NoError(t, err)
	require.NoError(t, FlushCodingPlanGateCompensations(1))
	assertCodingGateWindows(t, sub.Id, map[string]string{"retry": "3"})
	require.NoError(t, RefundCodingPlanSubscription("retry"))
	assertCodingGateWindows(t, sub.Id, map[string]string{})
	assert.Zero(t, common.RDB.ZCard(t.Context(), codingPlanConcurrencyKey(sub.Id)).Val())
}

func TestCodingPlanGatePreflightReadFailure(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 1
	}).sub
	_, req := codingGateSeat(t, sub, "preflight", 0)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	const hook = "coding_gate_preflight"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*CodingPlanSeat); !ok {
			return
		}
		if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
			tx.AddError(errors.New("seat lookup unavailable"))
		}
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	req.RequestId = "over-limit"
	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	assertCodingGateWindows(t, sub.Id, map[string]string{"preflight": "5"})
}

func TestCodingPlanGateResetClearFailureAfterCommit(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingResetTotal = 1 }).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "before-clear", 7))
	require.NoError(t, err)
	client := common.RDB
	broken := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	require.NoError(t, broken.Close())
	const hook = "coding_gate_reset_disconnect"
	var writes int
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*UserSubscription); ok {
			writes++
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(hook)) })
	apply := codingPlanClearWindowsApply
	t.Cleanup(func() { codingPlanClearWindowsApply = apply })
	codingPlanClearWindowsApply = func(sid int, owner string, generation int) error {
		common.RDB = broken
		defer func() { common.RDB = client }()
		return apply(sid, owner, generation)
	}
	_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	assert.Equal(t, 1, writes)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, 1, sub.CodingWindowGeneration)
	assert.Equal(t, 1, sub.CodingResetUsed)
	assert.True(t, sub.CodingResetPending)
	assert.Positive(t, sub.CodingLastResetAt)
	assert.Zero(t, client.Exists(t.Context(), codingPlanGateHoldKey(sub.Id)).Val())
	assertCodingGateWindows(t, sub.Id, map[string]string{"before-clear": "7"})
	codingPlanClearWindowsApply = apply
	n, err := CompletePendingCodingPlanResets(0)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 2, writes)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, 1, sub.CodingWindowGeneration)
	assert.Equal(t, 1, sub.CodingResetUsed)
	assert.False(t, sub.CodingResetPending)
	assert.Zero(t, client.Exists(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Val())
}

func TestCodingPlanSeatLeaseFlag(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingConcurrencyLimit = 2, 0, 2
	}).sub
	_, plain := codingGateSeat(t, sub, "plain", 0)
	res, err := PreConsumeCodingPlanSubscription(plain)
	require.NoError(t, err)
	assert.Positive(t, res.CodingSeatId)
	assert.False(t, res.CodingSeatConcurrencyLease)
	// Heartbeat passes seatID=0 when no seat lease was taken; it must renew cleanly.
	held, err := RenewCodingPlanConcurrencyLease(sub.Id, 0, plain.RequestId)
	require.NoError(t, err)
	assert.True(t, held)
	require.NoError(t, RefundCodingPlanSubscription(plain.RequestId))

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("coding_seat_concurrency_limit", 1).Error)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	seat, capped := codingGateSeat(t, sub, "capped", 0)
	require.Equal(t, 1, seat.EffectiveConcurrencyLimit)
	cappedRes, err := PreConsumeCodingPlanSubscription(capped)
	require.NoError(t, err)
	assert.True(t, cappedRes.CodingSeatConcurrencyLease)
	held, err = RenewCodingPlanConcurrencyLease(sub.Id, cappedRes.CodingSeatId, capped.RequestId)
	require.NoError(t, err)
	assert.True(t, held)
}

func TestCodingPlanGateSettledRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "paid", 10))
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation("paid", -1))
			client, ctx := common.RDB, t.Context()
			keys := codingPlanWindowAllKeys(sub.Id)
			// 小窗口缺计数器时在清理脚本内修复，无需全量替换。
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			n, err := ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			require.Zero(t, n)
			assertCodingGateWindows(t, sub.Id, map[string]string{"paid": "9"})
			assert.Positive(t, client.PTTL(ctx, keys[4]).Val())
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Zero(t, n)
			assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
			for _, damage := range []func() error{
				func() error { return client.Del(ctx, keys...).Err() },
				func() error { return client.HSet(ctx, keys[1], codingGateMember("extra"), 4).Err() },
				func() error {
					return client.ZAdd(ctx, keys[2], &redis.Z{Member: codingGateMember("extra"), Score: float64(codingAdmissionRedisNowMs(t))}).Err()
				},
				func() error {
					return client.ZAdd(ctx, codingPlanConcurrencyKey(sub.Id), &redis.Z{Member: codingGateMember("extra"), Score: float64(codingAdmissionRedisNowMs(t) + 60000)}).Err()
				},
				func() error { return client.Persist(ctx, keys[2]).Err() },
				func() error { return client.Set(ctx, keys[5], "90", 0).Err() },
				func() error { return client.HDel(ctx, keys[3], codingGateMember("paid")).Err() },
				func() error { return client.HSet(ctx, keys[1], codingGateMember("paid"), "8").Err() },
				func() error { return client.HSet(ctx, keys[3], codingGateMember("paid"), "bad").Err() },
				func() error { return client.ZRem(ctx, keys[0], codingGateMember("paid")).Err() },
			} {
				require.NoError(t, damage())
				n, err := ReconcileCodingPlanGateState(50)
				require.NoError(t, err)
				require.Equal(t, 1, n)
				assertCodingGateWindows(t, sub.Id, map[string]string{"paid": "9"})
				n, err = ReconcileCodingPlanGateState(50)
				require.NoError(t, err)
				assert.Zero(t, n)
			}
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "over", sub.CodingWindow5hQuota-8))
			assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
		})
	}
}

func TestCodingPlanGateSingleSeatLeaseLossRecovery(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatTokenLimit, s.CodingSeatConcurrencyLimit = 2, 2, 2
	}).sub
	seatA, reqA := codingGateSeat(t, sub, "seat-a", 0)
	seatB, reqB := codingGateSeat(t, sub, "seat-b", 0)
	reqA.RequestId, reqB.RequestId = "a-live", "b-live-1"
	_, err := PreConsumeCodingPlanSubscription(reqA)
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(reqB)
	require.NoError(t, err)

	ctx := t.Context()
	client := common.RDB
	seatKeyA, seatKeyB := codingPlanSeatConcurrencyKey(sub.Id, seatA.Id), codingPlanSeatConcurrencyKey(sub.Id, seatB.Id)
	subKey := codingPlanConcurrencyKey(sub.Id)
	require.Equal(t, []string{codingGateMember("a-live")}, client.ZRange(ctx, seatKeyA, 0, -1).Val())
	require.Equal(t, []string{codingGateMember("b-live-1")}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	require.Equal(t, []string{codingGateMember("a-live"), codingGateMember("b-live-1")}, client.ZRange(ctx, subKey, 0, -1).Val())

	// 只破坏分组 A 的并发集合：订阅并发、分组 B 与两个滚动窗口都保持完好。
	require.NoError(t, client.Del(ctx, seatKeyA).Err())
	assert.Equal(t, []string{codingGateMember("b-live-1")}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	assert.Equal(t, []string{codingGateMember("a-live"), codingGateMember("b-live-1")}, client.ZRange(ctx, subKey, 0, -1).Val())
	assertCodingGateWindows(t, sub.Id, map[string]string{"a-live": "5", "b-live-1": "5"})

	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RecheckedRows)
	assert.Equal(t, 1, stats.RebuildReasons["lease_missing"], "分组租约缺失必须被检测到")
	assert.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, []string{codingGateMember("a-live")}, client.ZRange(ctx, seatKeyA, 0, -1).Val())
	assert.Equal(t, []string{codingGateMember("b-live-1")}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	assert.Equal(t, []string{codingGateMember("a-live"), codingGateMember("b-live-1")}, client.ZRange(ctx, subKey, 0, -1).Val())
	assertCodingGateWindows(t, sub.Id, map[string]string{"a-live": "5", "b-live-1": "5"})

	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Empty(t, stats.RebuildReasons)
	assert.Zero(t, stats.RecheckedRows)
	assert.Zero(t, stats.Rebuilds, "恢复后再次检查不重复重建")
}

func TestCodingPlanGateRotation(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	first := sub.Id
	old := codingGateCursor.Swap(int64(first))
	t.Cleanup(func() { codingGateCursor.Store(old) })
	for i := range 3 {
		if i > 0 {
			sub.Id = 0
			require.NoError(t, DB.Create(&sub).Error)
		}
		id := strconv.Itoa(sub.Id)
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 4))
		require.NoError(t, err)
		if i != 1 {
			require.NoError(t, SettleCodingPlanReservation(id, 0))
		}
	}
	clearCodingGateData(t)
	for _, sid := range []int{first + 1, first + 2, first} {
		n, err := ReconcileCodingPlanGateState(1)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		assert.EqualValues(t, sid, codingGateCursor.Load())
		assertCodingGateWindows(t, sid, map[string]string{strconv.Itoa(sid): "4"})
	}
	clearCodingGateData(t)
	n, err := ReconcileCodingPlanGateState(1)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.EqualValues(t, first+1, codingGateCursor.Load())
	assertCodingGateWindows(t, first+1, map[string]string{strconv.Itoa(first + 1): "4"})
}

func TestCodingPlanGateExcludedHistory(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	now := common.GetTimestamp()
	rows := []CodingPlanReservation{
		{UserSubscriptionId: sub.Id, RequestId: "old", Status: "settled", SettledQuota: 2, ReservedAt: now - codingplan.DefaultWindowLongSeconds - 1},
		{UserSubscriptionId: sub.Id, RequestId: "reset", Status: "settled", SettledQuota: 3, ReservedAt: now, WindowGeneration: 1},
		{UserSubscriptionId: sub.Id, RequestId: "refunded", Status: "refunded", SettledQuota: 4, ReservedAt: now},
	}
	require.NoError(t, DB.Create(&rows).Error)
	n, err := ReconcileCodingPlanGateState(1)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Val())
}

func TestCodingPlanGateEffectiveLongWindow(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	// A valid short custom window excludes this charge, invalid pairs fall back to 5h/7d.
	paid := CodingPlanReservation{UserSubscriptionId: sub.Id, RequestId: "paid", Status: "settled", SettledQuota: 7, ReservedAt: common.GetTimestamp() - 7200}
	require.NoError(t, DB.Create(&paid).Error)
	for _, tc := range []struct {
		short, long int64
		rebuilt     int
	}{
		{60, 600, 0}, {0, 600, 1}, {30, 600, 1}, {60, -1, 1}, {600, 600, 1}, {60, 0, 1},
	} {
		require.NoError(t, DB.Model(&sub).Updates(map[string]any{"coding_window_short_seconds": tc.short, "coding_window_long_seconds": tc.long}).Error)
		clearCodingGateData(t)
		n, err := ReconcileCodingPlanGateState(0)
		require.NoError(t, err)
		assert.Equal(t, tc.rebuilt, n, tc)
	}
	require.NoError(t, DB.Model(&paid).Update("reserved_at", common.GetTimestamp()-8*86400).Error)
	require.NoError(t, DB.Model(&sub).Update("coding_window_long_seconds", 10*86400).Error)
	clearCodingGateData(t)
	n, err := ReconcileCodingPlanGateState(0)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, "7", common.RDB.Get(t.Context(), codingPlanWindowLongUsedKey(sub.Id)).Val())
	assert.Equal(t, "0", common.RDB.Get(t.Context(), codingPlanWindowShortUsedKey(sub.Id)).Val())
}

func TestCodingPlanGateEnsureCommittedMembers(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingResetTotal = 2, 1, 1
		p.CodingTeamSeats = 2
	}).sub
	seat, req := codingGateSeat(t, sub, "committed", 0)
	lease := sub.codingPlanAdmissionLease(req)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	var r CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&r).Error)
	ctx := t.Context()
	client := common.RDB
	leases := codingPlanConcurrencyKeys(sub.Id, seat.Id)
	keys := append(codingPlanWindowAllKeys(sub.Id), leases...)
	require.NoError(t, client.Del(ctx, keys...).Err())
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	reply, err := codingGateEnsureMemberScript.Run(ctx, client, append(keys, codingPlanGateHoldKey(sub.Id))).Text()
	require.NoError(t, err)
	assert.Equal(t, "RETRY", reply)
	assert.Zero(t, client.Exists(ctx, keys...).Val())
	unholdCodingPlanGate(sub.Id, owner)
	for attempt := range 3 {
		if attempt == 2 {
			require.NoError(t, client.Del(ctx, keys[4:6]...).Err())
		}
		ensureCodingPlanAdmissionMembers(&sub, r.ReservedAt, req, lease)
		assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "5"})
		for _, key := range keys[:6] {
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
		for _, key := range leases {
			assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
		for _, key := range []string{keys[0], keys[2]} {
			assert.Equal(t, float64(r.ReservedAt*1000), client.ZScore(ctx, key, codingGateMember(req.RequestId)).Val())
		}
	}
	_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
	require.NoError(t, err)
	ensureCodingPlanAdmissionMembers(&sub, r.ReservedAt, req, lease)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
	require.NoError(t, RefundCodingPlanSubscription(req.RequestId))
	req.Amount, req.RequestId = 0, "free"
	_, err = AdmitFreeCodingPlanRequest(req)
	require.NoError(t, err)
	require.NoError(t, client.Del(ctx, keys...).Err())
	ensureCodingPlanAdmissionMembers(&sub, GetDBTimestamp(), req, lease)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
	for _, key := range leases {
		assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
	}
}

func TestCodingPlanGateControlledRebuild(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "rebuild", 9))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("rebuild", 1))
	require.NoError(t, common.RDB.Del(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Err())
	require.ErrorIs(t, RebuildCodingPlanGate(sub.Id+1), ErrCodingPlanSubscriptionMissing)
	require.NoError(t, RebuildCodingPlanGate(sub.Id))
	assertCodingGateWindows(t, sub.Id, map[string]string{"rebuild": "10"})
	var rows []AuditOutbox
	require.NoError(t, DB.Find(&rows).Error)
	require.Len(t, rows, 1)
	var entry AuditLog
	require.NoError(t, common.UnmarshalJsonStr(rows[0].Payload, &entry))
	assert.Equal(t, "coding_plan.gate_rebuild", entry.Action)
	assert.Zero(t, rows[0].DeliveredAt)
	require.NoError(t, DB.Model(&sub).Update("coding_enabled", false).Error)
	require.ErrorIs(t, RebuildCodingPlanGate(sub.Id), ErrCodingPlanSubscriptionMissing)
}

func gateCheckProgress(t *testing.T, sid int) CodingPlanGateCheck {
	t.Helper()
	var check CodingPlanGateCheck
	require.NoError(t, DB.Where("user_subscription_id = ?", sid).First(&check).Error)
	return check
}

func TestCodingPlanGateVerifyBudget(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 2
	}).sub
	seat, _ := codingGateSeat(t, sub, "batch", 0)
	rows := make([]CodingPlanReservation, 1203)
	now := common.GetTimestamp()
	for i := range rows {
		rows[i] = CodingPlanReservation{UserSubscriptionId: sub.Id, SeatId: seat.Id, RequestId: "batch-" + strconv.Itoa(i), Status: CodingReservationStatusReserved, ReservedQuota: 1, ReservedAt: now}
	}
	require.NoError(t, DB.CreateInBatches(rows, 100).Error)
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	oldRows, oldDuration, oldCursor := codingGateVerifyTickRows, codingGateVerifyTickDuration, codingGateCursor.Swap(0)
	t.Cleanup(func() {
		codingGateVerifyTickRows, codingGateVerifyTickDuration = oldRows, oldDuration
		codingGateCursor.Store(oldCursor)
	})
	codingGateVerifyTickRows = 600
	codingGateVerifyTickDuration = 0
	stats, err := ReconcileCodingPlanGateStateWithStats(0)
	require.NoError(t, err)
	assert.Zero(t, stats.CheckedCandidates)
	assert.True(t, stats.TimedOut)
	codingGateVerifyTickDuration = oldDuration
	for tick := range 2 {
		codingGateCursor.Store(0)
		stats, err = ReconcileCodingPlanGateStateWithStats(0)
		require.NoError(t, err)
		require.Equal(t, 600, stats.RowsChecked)
		assert.Equal(t, 2, stats.Batches)
		assert.Equal(t, 3600, stats.Commands)
		assert.Equal(t, 3000, stats.MaxPipelineCommands)
		assert.Zero(t, stats.Rebuilds)
		check := gateCheckProgress(t, sub.Id)
		assert.Equal(t, rows[(tick+1)*600-1].Id, check.CursorId)
		assert.EqualValues(t, (tick+1)*600, check.RowsChecked)
		assert.Equal(t, "scan", check.Phase)
		assert.Positive(t, check.RoundStartedAt)
	}
	stats, err = ReconcileCodingPlanGateStateWithStats(0)
	require.NoError(t, err)
	assert.Equal(t, 3, stats.RowsChecked)
	assert.Zero(t, stats.Rebuilds)
	check := gateCheckProgress(t, sub.Id)
	assert.Equal(t, "clean", check.LastResult)
	assert.Positive(t, check.LastCompletedAt)
	assert.Zero(t, check.CursorId)
	assert.Zero(t, check.RowsChecked)
	// 抵消的金额错误只有逐行检查可以发现。
	require.NoError(t, common.RDB.HSet(t.Context(), codingPlanWindowShortQuotaKey(sub.Id), codingGateMember(rows[1201].RequestId), 0, codingGateMember(rows[1202].RequestId), 2).Err())
	for range 2 {
		stats, err = ReconcileCodingPlanGateStateWithStats(0)
		require.NoError(t, err)
		assert.Zero(t, stats.Rebuilds)
	}
	stats, err = ReconcileCodingPlanGateStateWithStats(0)
	require.NoError(t, err)
	assert.Equal(t, 2, stats.RecheckedRows)
	require.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, 1, stats.RebuildReasons["window_value"])
	assert.Equal(t, "rebuilt", gateCheckProgress(t, sub.Id).LastResult)
	for _, r := range rows[1201:] {
		assert.Equal(t, "1", common.RDB.HGet(t.Context(), codingPlanWindowShortQuotaKey(sub.Id), codingGateMember(r.RequestId)).Val())
	}
}

func TestCodingPlanGateScanInterleaving(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingConcurrencyLimit = 4 }).sub
	for _, id := range []string{"finish", "cancel", "adjust"} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
		require.NoError(t, err)
	}
	const hook = "coding_gate_scan_interleaving"
	fired := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); !ok || fired {
			return
		}
		fired = true
		require.NoError(t, SettleCodingPlanReservation("finish", -1))
		require.NoError(t, RefundCodingPlanSubscription("cancel"))
		require.NoError(t, AdjustCodingPlanWindowUsage("adjust", 2))
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "new", 3))
		require.NoError(t, err)
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	require.True(t, fired)
	assert.Equal(t, 3, stats.RowsChecked)
	assert.Equal(t, 2, stats.RecheckedRows)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
	assertCodingGateWindows(t, sub.Id, map[string]string{"finish": "4", "adjust": "7", "new": "3"})
}

func TestCodingPlanGateFinalHoldAndFailure(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "paid", 7))
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Busy)
	assert.Equal(t, "final", gateCheckProgress(t, sub.Id).Phase)
	unholdCodingPlanGate(sub.Id, owner)
	require.NoError(t, client.Set(ctx, codingPlanWindowLongUsedKey(sub.Id), 90, time.Minute).Err())
	const hook = "coding_gate_lose_owner"
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); ok {
			require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sub.Id), "new-owner", time.Minute).Err())
		}
	}))
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, DB.Callback().Query().Remove(hook))
	require.ErrorContains(t, err, "hold expired")
	assert.Zero(t, stats.RowsChecked)
	assert.Equal(t, 1, stats.Failures)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, 1, stats.RebuildReasons["aggregate_mismatch"])
	assert.Equal(t, "final", gateCheckProgress(t, sub.Id).Phase)
	assert.Equal(t, "new-owner", client.Get(ctx, codingPlanGateHoldKey(sub.Id)).Val())
	unholdCodingPlanGate(sub.Id, "new-owner")
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, 1, stats.RebuildReasons["aggregate_mismatch"])
	assertCodingGateWindows(t, sub.Id, map[string]string{"paid": "7"})
}

func seedGateResidue(t *testing.T, sid, n int) {
	t.Helper()
	keys := codingPlanWindowAllKeys(sid)
	scores := make([]*redis.Z, n)
	amounts := make(map[string]any, n)
	for i := range n {
		id := codingGateMember("expired-" + strconv.Itoa(i))
		scores[i] = &redis.Z{Member: id, Score: 1}
		amounts[id] = 1
	}
	ctx, client := t.Context(), common.RDB
	for w := range 2 {
		require.NoError(t, client.ZAdd(ctx, keys[2*w], scores...).Err())
		require.NoError(t, client.HSet(ctx, keys[2*w+1], amounts).Err())
		require.NoError(t, client.IncrBy(ctx, keys[4+w], int64(n)).Err())
	}
	for _, key := range keys {
		require.NoError(t, client.PExpire(ctx, key, time.Hour).Err())
	}
}

func TestCodingPlanGateFinalPrune(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	for _, id := range []string{"old", "active"} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
		require.NoError(t, err)
		require.NoError(t, SettleCodingPlanReservation(id, 0))
	}
	// 时间自然滚出短窗后没有新准入，物理 used 仍包含旧成员。
	ctx, client := t.Context(), common.RDB
	old := common.GetTimestamp() - codingplan.DefaultWindowShortSeconds - 10
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "old").Update("reserved_at", old).Error)
	keys := codingPlanWindowAllKeys(sub.Id)
	for w := range 2 {
		require.NoError(t, client.ZAdd(ctx, keys[w*2], &redis.Z{Member: codingGateMember("old"), Score: float64(old * 1000)}).Err())
	}
	seedGateResidue(t, sub.Id, codingGatePruneBatch+2)
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 2*codingGatePruneBatch, stats.Pruned)
	assert.Zero(t, stats.Rebuilds)
	check := gateCheckProgress(t, sub.Id)
	require.Equal(t, "final", check.Phase)
	assert.Equal(t, "residue_pending", check.LastResult)
	assert.EqualValues(t, 2, check.RowsChecked)
	for w := range 2 {
		assert.Equal(t, "12", client.Get(ctx, keys[4+w]).Val())
		assert.Positive(t, client.PTTL(ctx, keys[4+w]).Val())
		assert.LessOrEqual(t, client.PTTL(ctx, keys[4+w]).Val(), time.Hour)
	}
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Zero(t, stats.RowsChecked)
	assert.Equal(t, 5, stats.Pruned)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
	n, err := ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, "5", client.Get(ctx, keys[4]).Val())
	assert.Equal(t, "10", client.Get(ctx, keys[5]).Val())
	assert.Equal(t, map[string]string{codingGateMember("active"): "5"}, client.HGetAll(ctx, keys[1]).Val())
	assert.Equal(t, map[string]string{codingGateMember("active"): "5", codingGateMember("old"): "5"}, client.HGetAll(ctx, keys[3]).Val())
}

func seedGateMissingCounter(t *testing.T, sid int) {
	t.Helper()
	fields := make(map[string]any, codingPlanWindowCounterLimit+1)
	for i := range codingPlanWindowCounterLimit + 1 {
		fields[codingGateMember("member-"+strconv.Itoa(i))] = 1
	}
	require.NoError(t, common.RDB.HSet(t.Context(), codingPlanWindowLongQuotaKey(sid), fields).Err())
	require.NoError(t, common.RDB.Del(t.Context(), codingPlanWindowLongUsedKey(sid)).Err())
}

func TestCodingPlanGateBoundedWindowRecovery(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed func(*testing.T, int)
		want error
	}{
		{"backlog", func(t *testing.T, sid int) {
			seedGateResidue(t, sid, codingPlanWindowPruneBatchLimit+codingPlanWindowResidueScanLimit+1)
		}, errCodingPlanWindowResidueBacklog},
		{"counter", seedGateMissingCounter, errCodingPlanWindowCounterMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
				s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingRPMLimit = 2, 1, 1
			}).sub
			seat, req := codingGateSeat(t, sub, "recover", 0)
			sid, ctx, client := sub.Id, t.Context(), common.RDB
			keys := codingPlanWindowAllKeys(sid)
			tc.seed(t, sid)
			before := client.HLen(ctx, keys[1]).Val()
			require.ErrorIs(t, reserveCodingPlanWindows(sid, req.RequestId, 5, 30, 100, 0, 0), tc.want)
			assert.Equal(t, before, client.HLen(ctx, keys[1]).Val())
			assert.False(t, client.HExists(ctx, keys[1], codingGateMember(req.RequestId)).Val())
			_, err := GetCodingPlanGateUsage(sid, 0, 0)
			require.ErrorContains(t, err, tc.want.Error())
			assert.False(t, codingUsageBudget(&sub, common.GetTimestamp()).GateAvailable)
			batch := GetCodingPlanGateUsages(ctx, []UserSubscription{sub, {Id: sid + 1}})
			require.ErrorContains(t, batch[0].Err, tc.want.Error())
			assert.NoError(t, batch[1].Err)
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			assert.Equal(t, "rebuilt", gateCheckProgress(t, sid).LastResult)
			assertCodingGateWindows(t, sid, map[string]string{req.RequestId: "5"})
			for _, key := range append(codingPlanConcurrencyKeys(sid, seat.Id), codingPlanRPMKey(sid)) {
				assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
			}
			tc.seed(t, sid)
			before = client.HLen(ctx, keys[1]).Val()
			var r CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&r).Error)
			require.ErrorIs(t, adjustCodingPlanWindowsChecked(&sub, &r, 2), tc.want)
			assert.Equal(t, before, client.HLen(ctx, keys[1]).Val())
			assert.Equal(t, "5", client.HGet(ctx, keys[1], codingGateMember(req.RequestId)).Val())
			require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, 2))
			assertCodingGateWindows(t, sid, map[string]string{req.RequestId: "7"})
			n, err := ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Zero(t, n)
			require.NoError(t, DB.First(&sub, sid).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
		})
	}
}

func TestCodingPlanGateRecoveryReacquiresSeat(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingRPMLimit = 2, 1, 2
	}).sub
	seat, req := codingGateSeat(t, sub, "held", 0)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.Del(ctx, codingPlanSeatConcurrencyKey(sub.Id, seat.Id)).Err())
	seedGateMissingCounter(t, sub.Id)
	req.RequestId = "blocked"
	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeSeatConcurrencyExhausted, 429)
	for _, key := range append(codingPlanConcurrencyKeys(sub.Id, seat.Id), codingPlanRPMKey(sub.Id)) {
		assert.Equal(t, []string{codingGateMember("held")}, client.ZRange(ctx, key, 0, -1).Val())
	}
	assertCodingGateWindows(t, sub.Id, map[string]string{"held": "5"})
}

func TestCodingPlanGateCounterCompensationRetry(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	sid, ctx, client := sub.Id, t.Context(), common.RDB
	for _, id := range []string{"adjust", "release"} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
		require.NoError(t, err)
	}
	keys := codingPlanWindowAllKeys(sid)
	seedGateMissingCounter(t, sid)
	require.NoError(t, client.Del(ctx, keys[4]).Err())
	require.NoError(t, AdjustCodingPlanWindowUsage("adjust", -2))
	require.NoError(t, RefundCodingPlanSubscription("release"))
	var events []CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").Find(&events).Error)
	require.Len(t, events, 2)
	var pending []string
	for _, event := range events {
		assert.Equal(t, "COUNTER_MISSING", event.LastError)
		assert.Positive(t, event.NextRetryAt)
		pending = append(pending, event.EventKey)
	}
	assert.Zero(t, client.Exists(ctx, keys[4], keys[5]).Val())
	assert.Equal(t, map[string]string{codingGateMember("adjust"): "5", codingGateMember("release"): "5"}, client.HGetAll(ctx, keys[1]).Val())
	assert.NoError(t, client.ZScore(ctx, codingPlanConcurrencyKey(sid), codingGateMember("release")).Err())
	// 缺失大计数器时，提交后的补写仍能修复成员。
	require.NoError(t, client.HDel(ctx, keys[3], codingGateMember("adjust")).Err())
	ensureCodingPlanAdmissionMembers(&sub, common.GetTimestamp(), admissionRequest(sub, "adjust", 3), codingPlanAdmissionLease{})
	assert.Equal(t, "3", client.HGet(ctx, keys[3], codingGateMember("adjust")).Val())
	assert.Zero(t, client.Exists(ctx, keys[5]).Val())
	require.NoError(t, RebuildCodingPlanGateState(sid))
	require.NoError(t, ApplyCodingPlanGateCompensations(pending))
	var unresolved int64
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Count(&unresolved).Error)
	assert.Zero(t, unresolved)
	assertCodingGateWindows(t, sid, map[string]string{"adjust": "3"})
	assert.Equal(t, []string{codingGateMember("adjust")}, client.ZRange(ctx, codingPlanConcurrencyKey(sid), 0, -1).Val())
	seedGateMissingCounter(t, sid)
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, 1, stats.RebuildReasons["counter_missing"])
	assertCodingGateWindows(t, sid, map[string]string{"adjust": "3"})
}

func TestCodingPlanGateVerifyRotationAndRecheck(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	oldRows, oldCursor := codingGateVerifyTickRows, codingGateCursor.Swap(0)
	t.Cleanup(func() { codingGateVerifyTickRows = oldRows; codingGateCursor.Store(oldCursor) })
	codingGateVerifyTickRows = 1
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "first", 3))
	require.NoError(t, err)
	other := sub
	other.Id = 0
	require.NoError(t, DB.Create(&other).Error)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(other, "damaged", 4))
	require.NoError(t, err)
	require.NoError(t, common.RDB.HSet(t.Context(), codingPlanWindowLongQuotaKey(other.Id), codingGateMember("damaged"), 1).Err())
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.CheckedCandidates)
	assert.EqualValues(t, sub.Id, codingGateCursor.Load())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "late", 5))
	require.NoError(t, err)
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RowsChecked)
	assert.Zero(t, stats.RecheckedRows)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, "recheck_pending", gateCheckProgress(t, other.Id).LastResult)
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 2, stats.CheckedCandidates)
	assert.Zero(t, stats.RowsChecked)
	assert.Equal(t, 1, stats.RecheckedRows)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
	assertCodingGateWindows(t, other.Id, map[string]string{"damaged": "4"})
}

func TestCodingPlanGateVerifyRestartsAfterReset(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingResetTotal = 1 }).sub
	old := codingGateVerifyTickRows
	t.Cleanup(func() { codingGateVerifyTickRows = old })
	codingGateVerifyTickRows = 1
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "prior", 5))
	require.NoError(t, err)
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RowsChecked)
	require.Positive(t, gateCheckProgress(t, sub.Id).CursorId)
	updated, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
	require.NoError(t, err)
	codingGateVerifyTickRows = old
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RowsChecked)
	assert.Zero(t, stats.Rebuilds)
	check := gateCheckProgress(t, sub.Id)
	assert.Equal(t, updated.CodingWindowGeneration, check.Generation)
	assert.Equal(t, "clean", check.LastResult)
	assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Val())
}

func TestCodingPlanGateFinalConcurrentRefund(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "cancel-final", 5))
	require.NoError(t, err)
	const hook = "coding_gate_refund_under_final_hold"
	fired := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*UserSubscription); !ok || fired {
			return
		}
		if common.RDB.Exists(t.Context(), codingPlanGateHoldKey(sub.Id)).Val() == 0 {
			return
		}
		fired = true
		require.NoError(t, RefundCodingPlanSubscription("cancel-final"))
	}))
	stats, err := ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, DB.Callback().Query().Remove(hook))
	require.NoError(t, err)
	require.True(t, fired)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, "final", gateCheckProgress(t, sub.Id).Phase)
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"release:cancel-final"}))
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Zero(t, stats.RowsChecked)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
	assert.Zero(t, common.RDB.ZCard(t.Context(), codingPlanConcurrencyKey(sub.Id)).Val())
}

func TestCodingPlanGateAdmissionRecoveryFailure(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingRPMLimit = 1 }).sub
	seedGateMissingCounter(t, sub.Id)
	const hook = "coding_gate_recovery_read_failure"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); ok {
			tx.AddError(errors.New("failed to load reservations"))
		}
	}))
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "cannot-rebuild", 5))
	require.NoError(t, DB.Callback().Query().Remove(hook))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	for _, key := range []string{codingPlanRPMKey(sub.Id), codingPlanConcurrencyKey(sub.Id), codingPlanGateHoldKey(sub.Id)} {
		assert.Zero(t, common.RDB.Exists(t.Context(), key).Val())
	}
	var pending CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&pending).Error)
	assert.Equal(t, "release:cannot-rebuild", pending.EventKey)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
}

func TestCodingPlanGateFastDamage(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 2
	}).sub
	seat, req := codingGateSeat(t, sub, "fast", 0)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	keys := codingPlanWindowAllKeys(sub.Id)
	lease := codingPlanConcurrencyKey(sub.Id)
	seatLease := codingPlanSeatConcurrencyKey(sub.Id, seat.Id)
	for _, tc := range []struct {
		reason string
		damage func() error
	}{
		{"lease_missing", func() error { return client.Del(ctx, lease).Err() }},
		{"lease_missing", func() error { return client.Del(ctx, seatLease).Err() }},
		{"lease_missing", func() error {
			return client.ZAdd(ctx, seatLease, &redis.Z{Member: codingGateMember(req.RequestId), Score: 1}).Err()
		}},
		{"window_missing", func() error { return client.Del(ctx, keys[0]).Err() }},
		{"window_missing", func() error { return client.Del(ctx, keys[3]).Err() }},
		{"window_missing", func() error { return client.Persist(ctx, keys[1]).Err() }},
		{"counter_ttl", func() error { return client.Persist(ctx, keys[5]).Err() }},
	} {
		require.NoError(t, tc.damage())
		stats, err := ReconcileCodingPlanGateFastState(0)
		require.NoError(t, err)
		require.Equal(t, 1, stats.Rebuilds)
		assert.Equal(t, map[string]int{tc.reason: 1}, stats.RebuildReasons)
		assert.Equal(t, 1, stats.ReservedRows)
		assert.Equal(t, "rebuilt", gateCheckProgress(t, sub.Id).LastResult)
		assertCodingGateWindows(t, sub.Id, map[string]string{"fast": "5"})
		for _, key := range []string{lease, seatLease} {
			assert.Greater(t, client.ZScore(ctx, key, codingGateMember(req.RequestId)).Val(), float64(codingAdmissionRedisNowMs(t)))
		}
		for _, key := range keys {
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
	}
	require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
	require.NoError(t, client.Del(ctx, keys[2]).Err())
	stats, err := ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RebuildReasons["window_missing"])
	assert.Zero(t, stats.ReservedRows)
	assertCodingGateWindows(t, sub.Id, map[string]string{"fast": "5"})
	check := gateCheckProgress(t, sub.Id)
	seedGateResidue(t, sub.Id, 3)
	require.NoError(t, client.Del(ctx, keys[4]).Err())
	require.NoError(t, client.HSet(ctx, keys[3], codingGateMember("fast"), 6).Err())
	stats, err = ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, 6, stats.Commands)
	assert.EqualValues(t, 4, client.ZCard(ctx, keys[0]).Val())
	assert.Zero(t, client.Exists(ctx, keys[4]).Val())
	assert.Equal(t, check, gateCheckProgress(t, sub.Id))
}

func TestCodingPlanGateFastConcurrentClose(t *testing.T) {
	for _, action := range []string{"settle", "refund"} {
		t.Run(action, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, nil).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, action, 5))
			require.NoError(t, err)
			const hook = "fast_check_close"
			fired := false
			require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); !ok || fired {
					return
				}
				fired = true
				if action == "refund" {
					require.NoError(t, RefundCodingPlanSubscription(action))
				} else {
					require.NoError(t, SettleCodingPlanReservation(action, -1))
				}
			}))
			stats, err := ReconcileCodingPlanGateFastState(0)
			require.NoError(t, DB.Callback().Query().Remove(hook))
			require.NoError(t, err)
			require.True(t, fired)
			assert.Equal(t, 1, stats.ReservedRows)
			assert.Zero(t, stats.Rebuilds)
			assert.Empty(t, stats.RebuildReasons)
			assert.Zero(t, stats.Failures)
			assert.Zero(t, common.RDB.ZCard(t.Context(), codingPlanConcurrencyKey(sub.Id)).Val())
		})
	}
}

func TestCodingPlanGateFastLeaseBudget(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 2
	}).sub
	seat, _ := codingGateSeat(t, sub, "many", 0)
	old := codingGateFastLeaseLimit
	t.Cleanup(func() { codingGateFastLeaseLimit = old })
	rows := make([]CodingPlanReservation, 1501)
	for i := range rows {
		rows[i] = CodingPlanReservation{UserSubscriptionId: sub.Id, RequestId: "lease-" + strconv.Itoa(i), SeatId: seat.Id, Status: CodingReservationStatusReserved}
	}
	require.NoError(t, DB.CreateInBatches(rows, 100).Error)
	stats, err := ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Rebuilds)
	assert.Equal(t, 1, stats.RebuildReasons["reserved_backlog"])
	assert.Equal(t, 1001, stats.ReservedRows)
	codingGateFastLeaseLimit = len(rows)
	stats, err = ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, len(rows)*2, stats.Commands)
	assert.Equal(t, 3000, stats.MaxPipelineCommands)
	assertCodingGateWindows(t, sub.Id, map[string]string{})
}

func TestCodingPlanGateFastRotationAndIsolation(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	cursor, deep := codingGateFastCursor.Swap(0), codingGateCursor.Load()
	t.Cleanup(func() { codingGateFastCursor.Store(cursor) })
	ctx, client := t.Context(), common.RDB
	var rows []CodingPlanReservation
	for i := range 201 {
		if i > 0 {
			sub.Id = 0
			require.NoError(t, DB.Create(&sub).Error)
		}
		rows = append(rows, CodingPlanReservation{UserSubscriptionId: sub.Id, RequestId: strconv.Itoa(i), Status: CodingReservationStatusReserved})
		require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sub.Id), "busy", time.Minute).Err())
	}
	require.NoError(t, DB.CreateInBatches(rows, 100).Error)
	first, last := rows[0].UserSubscriptionId, rows[200].UserSubscriptionId
	require.NoError(t, client.Del(ctx, codingPlanGateHoldKey(first), codingPlanGateHoldKey(rows[1].UserSubscriptionId), codingPlanGateHoldKey(last)).Err())
	require.NoError(t, client.Set(ctx, codingPlanConcurrencyKey(first), "bad-type", time.Minute).Err())
	stats, err := ReconcileCodingPlanGateFastState(0)
	require.ErrorContains(t, err, "WRONGTYPE")
	assert.Equal(t, 200, stats.CheckedCandidates)
	assert.Equal(t, 1, stats.Failures)
	assert.Equal(t, 198, stats.Busy)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.NoError(t, client.ZScore(ctx, codingPlanConcurrencyKey(rows[1].UserSubscriptionId), codingGateMember("1")).Err())
	stats, err = ReconcileCodingPlanGateFastState(1)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.NoError(t, client.ZScore(ctx, codingPlanConcurrencyKey(last), codingGateMember("200")).Err())
	require.NoError(t, client.Del(ctx, codingPlanConcurrencyKey(first)).Err())
	stats, err = ReconcileCodingPlanGateFastState(1)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.NoError(t, client.ZScore(ctx, codingPlanConcurrencyKey(first), codingGateMember("0")).Err())
	assert.Equal(t, deep, codingGateCursor.Load())
}

func TestCodingPlanGatePendingResetMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			_, err := GrantCodingPlanResets(sub.Id, 1)
			require.NoError(t, err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "before", 5))
			require.NoError(t, err)
			require.NoError(t, common.RDB.Del(t.Context(), codingPlanConcurrencyKey(sub.Id)).Err())
			stats, err := ReconcileCodingPlanGateFastState(0)
			require.NoError(t, err)
			assert.Equal(t, 1, stats.RebuildReasons["lease_missing"])
			apply := codingPlanClearWindowsApply
			codingPlanClearWindowsApply = func(int, string, int) error { return errors.New("interrupted") }
			_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
			codingPlanClearWindowsApply = apply
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.True(t, sub.CodingResetPending)
			assert.Equal(t, 1, sub.CodingResetUsed)
			assert.Equal(t, 1, sub.CodingWindowGeneration)
			assert.Positive(t, sub.CodingLastResetAt)
			assertCodingGateWindows(t, sub.Id, map[string]string{"before": "5"})
			n, err := CompletePendingCodingPlanResets(0)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			n, err = CompletePendingCodingPlanResets(0)
			require.NoError(t, err)
			assert.Zero(t, n)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.False(t, sub.CodingResetPending)
			assert.Equal(t, 1, sub.CodingResetUsed)
			assert.Equal(t, 1, sub.CodingWindowGeneration)
			assertCodingPlanGateUsage(t, sub.Id, 0, 0, 1)
		})
	}
}

func TestAdjustCodingPlanWindowUsageMissingActive(t *testing.T) {
	for _, tc := range []string{"success", "rebuild failed", "still missing", "limit exceeded"} {
		t.Run(tc, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, nil).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "adjust", 20))
			require.NoError(t, err)
			keys, ctx, client := codingPlanWindowAllKeys(sub.Id), t.Context(), common.RDB
			require.NoError(t, client.HDel(ctx, keys[3], codingGateMember("adjust")).Err())
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			var r CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "adjust").First(&r).Error)
			require.ErrorIs(t, adjustCodingPlanWindowsChecked(&sub, &r, 5), errCodingPlanWindowMemberMissing)
			assert.Equal(t, "20", client.HGet(ctx, keys[1], codingGateMember("adjust")).Val())
			assert.Zero(t, client.Exists(ctx, keys[4]).Val(), "预检失败不能回写另一窗口的计数器")
			const hook = "count_adjustment_rebuild"
			rebuilds := 0
			require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*UserSubscription); !ok || client.Exists(ctx, codingPlanGateHoldKey(sub.Id)).Val() == 0 {
					return
				}
				rebuilds++
				if tc == "rebuild failed" {
					tx.AddError(errors.New("snapshot unavailable"))
				}
			}))
			if tc == "still missing" {
				require.NoError(t, DB.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*CodingPlanGateCheck); ok {
						require.NoError(t, client.ZRem(ctx, keys[2], codingGateMember("adjust")).Err())
					}
				}))
			}
			delta := int64(5)
			if tc == "limit exceeded" {
				delta = 11
			}
			err = AdjustCodingPlanWindowUsage("adjust", delta)
			require.NoError(t, DB.Callback().Query().Remove(hook))
			if tc == "still missing" {
				require.NoError(t, DB.Callback().Create().Remove(hook))
			}
			assert.Equal(t, 1, rebuilds)
			want := int64(20)
			switch tc {
			case "success":
				require.NoError(t, err)
				want = 25
				assertCodingGateWindows(t, sub.Id, map[string]string{"adjust": "25"})
			case "limit exceeded":
				assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
				assertCodingGateWindows(t, sub.Id, map[string]string{"adjust": "20"})
			default:
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			}
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			require.NoError(t, DB.First(&r, r.Id).Error)
			var record SubscriptionPreConsumeRecord
			require.NoError(t, DB.Where("request_id = ?", "adjust").First(&record).Error)
			assert.Equal(t, want, sub.AmountUsed)
			assert.Equal(t, want, r.ReservedQuota)
			assert.Equal(t, want, record.PreConsumed)
		})
	}
}

func TestSettleCodingPlanReservationMissingActive(t *testing.T) {
	for _, tc := range []string{"settle", "task", "task from zero"} {
		t.Run(tc, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, nil).sub
			keys, ctx, client := codingPlanWindowAllKeys(sub.Id), t.Context(), common.RDB
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "pending", 10))
			require.NoError(t, err)
			if tc != "settle" {
				delta := int64(0)
				if tc == "task from zero" {
					delta = -10
				}
				require.NoError(t, SettleCodingPlanReservation("pending", delta))
			}
			switch tc {
			case "settle":
				require.NoError(t, client.ZRem(ctx, keys[2], codingGateMember("pending")).Err())
			case "task":
				require.NoError(t, client.ZAdd(ctx, keys[2], &redis.Z{Member: codingGateMember("pending"), Score: 1}).Err())
			}
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			if tc == "settle" {
				require.NoError(t, SettleCodingPlanReservation("pending", -3))
			} else {
				task := &Task{TaskID: "pending", UserId: sub.UserId, Quota: 10, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: sub.Id, Execution: &TaskExecutionSnapshot{RequestID: "pending"}}}
				if tc == "task from zero" {
					task.Quota = 0
				}
				insertTask(t, task)
				_, err = task.SettleQuota(ctx, 7)
				require.NoError(t, err)
			}
			require.NoError(t, SettleCodingPlanReservation("pending", -3))
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			var r CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "pending").First(&r).Error)
			assert.EqualValues(t, 7, r.SettledQuota)
			var pending []CodingPlanGateCompensation
			require.NoError(t, DB.Where("resolved_at = 0").Find(&pending).Error)
			require.Len(t, pending, 1)
			event := pending[0]
			assert.Equal(t, gateSetWindow, event.Kind)
			assert.Equal(t, "MISSING_ACTIVE", event.LastError)
			assert.Equal(t, 1, event.Attempts)
			assert.Positive(t, event.NextRetryAt)
			if tc != "task from zero" {
				assert.Equal(t, "10", client.HGet(ctx, keys[1], codingGateMember("pending")).Val())
				assert.Zero(t, client.Exists(ctx, keys[4]).Val())
			}
			stats, err := ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			assert.Equal(t, 1, stats.Rebuilds)
			require.NoError(t, DB.Model(&event).Update("next_retry_at", 0).Error)
			require.NoError(t, FlushCodingPlanGateCompensations(10))
			require.NoError(t, DB.First(&event, event.Id).Error)
			assert.Equal(t, 2, event.Attempts)
			assert.Positive(t, event.ResolvedAt)
			assert.Empty(t, event.LastError)
			assertCodingGateWindows(t, sub.Id, map[string]string{"pending": "7"})
			for range 2 {
				require.NoError(t, RefundCodingPlanSubscription("pending"))
			}
			assertCodingGateWindows(t, sub.Id, map[string]string{})
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			assert.Zero(t, sub.AmountUsed)
		})
	}
}

func TestAdjustCodingPlanWindowUsageFreeRequestEntersAtAdjustment(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 2, 2
		s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 60, 600
	}).sub
	_, req := codingGateSeat(t, sub, "free-adjust", 0)
	req.Amount = 0
	_, err := AdmitFreeCodingPlanRequest(req)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", req.RequestId).Update("reserved_at", 1).Error)
	assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Val())
	start := common.GetTimestamp()
	require.NoError(t, AdjustCodingPlanWindowUsage(req.RequestId, 5))
	assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "5"})
	var r CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&r).Error)
	assert.GreaterOrEqual(t, r.ReservedAt, start)
	assert.EqualValues(t, 5, r.ReservedQuota)
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "5"})
}

func TestCodingPlanGateMember(t *testing.T) {
	const id = "20261220160233123456789deadbeefABCDEF12"
	assert.Equal(t, "TVHdHPwvxKQ7", codingGateMember(id))
	assert.Equal(t, "ungWv48Bz-pB", codingGateMember("abc"))
	prefix := strings.Repeat("a", 127)
	seen := map[string]bool{}
	for _, raw := range []string{id, "TVHdHPwvxKQ7", prefix + "0", prefix + "1", "abc", "ABC", "abc "} {
		member := codingGateMember(raw)
		assert.Regexp(t, "^[A-Za-z0-9_-]{12}$", member)
		assert.Equal(t, member, codingGateMember(raw))
		assert.False(t, seen[member])
		seen[member] = true
	}
}

func TestCodingPlanGateRejectsCollapsedShadow(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	prefix := strings.Repeat("a", 127)
	first, second := prefix+"0", prefix+"1"
	for _, id := range []string{first, second} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
		require.NoError(t, err)
	}
	ctx, client := t.Context(), common.RDB
	want := map[string]string{first: "5", second: "5"}
	assertCodingGateWindows(t, sub.Id, want)

	// 让扫描结果的两个请求映射到同一成员，模拟影子集合折叠。
	const hook = "coding_gate_collapsed_shadow"
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if rows, ok := tx.Statement.Dest.(*[]CodingPlanReservation); ok && len(*rows) == 2 {
			(*rows)[1].RequestId = (*rows)[0].RequestId
		}
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	require.ErrorContains(t, RebuildCodingPlanGateState(sub.Id), "shadow count mismatch")
	assertCodingGateWindows(t, sub.Id, want)
	assert.ElementsMatch(t, []string{codingGateMember(first), codingGateMember(second)}, client.ZRange(ctx, codingPlanConcurrencyKey(sub.Id), 0, -1).Val())
	keys, err := client.Keys(ctx, "*:rebuild:*").Result()
	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.Zero(t, client.Exists(ctx, codingPlanGateHoldKey(sub.Id)).Val())
}

func TestCodingPlanGateLayoutUpgradeMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).Updates(map[string]any{"coding_team_seats": 2, "coding_seat_concurrency_limit": 2, "coding_rpm_limit": 2}).Error)
			seat, req := codingGateSeat(t, sub, "upgrade", 0)
			const live = "20261220160233123456789deadbeefABCDEF12"
			req.RequestId = live
			_, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			next := req
			next.RequestId = "after-cutover"
			ctx, client := t.Context(), common.RDB
			require.NoError(t, client.FlushDB(ctx).Err())
			require.NoError(t, client.Set(ctx, "coding:v1:gate:ready", "1", 0).Err())
			now := float64(codingAdmissionRedisNowMs(t))
			sid := strconv.Itoa(sub.Id)
			var legacy []string
			for _, w := range []string{"short", "long"} {
				base := "coding:v1:window:" + w
				z, h, used := base+":subscription:"+sid, base+":quota:"+sid, base+":used:"+sid
				require.NoError(t, client.ZAdd(ctx, z, &redis.Z{Score: now, Member: live}).Err())
				require.NoError(t, client.HSet(ctx, h, live, 5).Err())
				require.NoError(t, client.Set(ctx, used, 5, time.Hour).Err())
				legacy = append(legacy, z, h, used)
			}
			lease := "concurrency:v1:subscription:" + sid
			for _, key := range []string{lease, lease + ":seat:" + strconv.Itoa(seat.Id)} {
				require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: now + 60000, Member: live}).Err())
				legacy = append(legacy, key)
			}
			rpm := codingPlanLegacyRPMKey(sub.Id)
			require.NoError(t, client.ZAdd(ctx, rpm, &redis.Z{Member: live, Score: now - 1000}, &redis.Z{Member: "refunded", Score: now - 2000}, &redis.Z{Member: "expired", Score: now - 61000}).Err())
			_, err = PreConsumeCodingPlanSubscription(next)
			require.ErrorIs(t, err, errCodingGateRebuilding)
			_, err = PreConsumeCodingPlanSubscription(req)
			require.ErrorIs(t, err, errCodingGateRebuilding)
			require.ErrorIs(t, reserveCodingPlanWindows(sub.Id, next.RequestId, 1, 100, 300, 0, 0), errCodingGateRebuilding)
			_, err = GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.ErrorContains(t, err, "GATE_RECOVERING")
			require.EqualValues(t, len(legacy), client.Exists(ctx, legacy...).Val())
			n, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.True(t, sub.CodingGateRecovery)
			require.Zero(t, client.Exists(ctx, "coding:v1:gate:ready").Val())
			require.Equal(t, "1", client.Get(ctx, codingPlanGateReadyKey()).Val())
			_, err = PreConsumeCodingPlanSubscription(next)
			require.ErrorIs(t, err, errCodingGateRebuilding)
			require.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Zero(t, client.Exists(ctx, legacy...).Val())
			assertCodingGateWindows(t, sub.Id, map[string]string{live: "5"})
			for _, key := range codingPlanConcurrencyKeys(sub.Id, seat.Id) {
				require.Equal(t, []string{codingGateMember(live)}, client.ZRange(ctx, key, 0, -1).Val())
			}
			usage, err := GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.Equal(t, 2, usage.RPMUsed)
			_, err = PreConsumeCodingPlanSubscription(next)
			var rate *CodingPlanGateError
			require.ErrorAs(t, err, &rate)
			assert.Equal(t, codingplan.CodeRateLimited, rate.Code)
			assert.Positive(t, rate.RetryAfter)
			require.Zero(t, client.Exists(ctx, rpm).Val())
			require.NoError(t, acquireCodingPlanRPM(sub.Id, live, 2))
			assert.Equal(t, now-1000, client.ZScore(ctx, codingPlanRPMKey(sub.Id), codingGateMember(live)).Val())
			assert.ElementsMatch(t, []string{codingGateMember(live), codingGateMember("refunded")}, client.ZRange(ctx, codingPlanRPMKey(sub.Id), 0, -1).Val())
			held, err := RenewCodingPlanConcurrencyLease(sub.Id, seat.Id, live)
			require.NoError(t, err)
			require.True(t, held)
			require.NoError(t, AdjustCodingPlanWindowUsage(live, 3))
			require.NoError(t, SettleCodingPlanReservation(live, -1))
			require.NoError(t, RebuildCodingPlanGate(sub.Id))
			assertCodingGateWindows(t, sub.Id, map[string]string{live: "7"})
			assertCodingPlanGateUsage(t, sub.Id, 7, 7, 0)
			var event CodingPlanGateCompensation
			require.NoError(t, db.Where("event_key = ?", "settle:"+live).First(&event).Error)
			assert.Equal(t, live, event.RequestId)
			var ledger []CodingPlanUsageEvent
			require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Find(&ledger).Error)
			require.Len(t, ledger, 3)
			for _, row := range ledger {
				assert.Equal(t, live, row.RequestId)
				assert.Equal(t, live, row.CodingOriginRequestId)
			}
			require.NoError(t, RefundCodingPlanSubscription(live))
			assertCodingPlanGateUsage(t, sub.Id, 0, 0, 0)

			// 最早的 RPM 滚出后，新请求可准入；迟到的迁移批次不能复活旧位置。
			currentRPM := codingPlanRPMKey(sub.Id)
			require.NoError(t, client.ZAddXX(ctx, currentRPM, &redis.Z{Member: codingGateMember("refunded"), Score: now - 61000}).Err())
			_, err = PreConsumeCodingPlanSubscription(next)
			require.NoError(t, err)
			require.NoError(t, codingPlanMigrateRPMScript.Run(ctx, client, []string{currentRPM, codingPlanGateReadyKey(), rpm}, "refunded", codingGateMember("refunded")).Err())
			assert.ElementsMatch(t, []string{codingGateMember(live), codingGateMember(next.RequestId)}, client.ZRange(ctx, currentRPM, 0, -1).Val())
			assertCodingGateWindows(t, sub.Id, map[string]string{next.RequestId: "5"})
		})
	}
}

func TestCodingPlanGateRedisLoss(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingRPMLimit, s.CodingTeamSeats = 10, 1
	}).sub
	seat, req := codingGateSeat(t, sub, "settling", 2)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	req.RequestId = "refunding"
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.FlushDB(ctx).Err())

	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	req.RequestId = "blocked"
	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	req.Amount = 0
	_, err = AdmitFreeCodingPlanRequest(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	require.ErrorIs(t, acquireCodingPlanRPM(sub.Id, "rpm", 1), errCodingGateRebuilding)
	require.ErrorIs(t, acquireCodingPlanConcurrency(sub.Id, seat.Id, "lease", 1, 1), errCodingGateRebuilding)
	require.ErrorIs(t, reserveCodingPlanWindows(sub.Id, "window", 1, 30, 100, 0, 0), errCodingGateRebuilding)
	assertCodingGateError(t, AdjustCodingPlanWindowUsage("settling", 2), codingplan.CodeGateUnavailable, 503)
	_, err = GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.ErrorContains(t, err, "GATE_RECOVERING")
	require.ErrorContains(t, GetCodingPlanGateUsages(ctx, []UserSubscription{sub})[0].Err, "GATE_RECOVERING")
	assert.False(t, codingUsageBudget(&sub, common.GetTimestamp()).GateAvailable)
	list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	assert.False(t, list.ConcurrencyAvailable)
	keys := append(codingPlanWindowAllKeys(sub.Id), codingPlanRPMKey(sub.Id), codingPlanConcurrencyKey(sub.Id), codingPlanSeatConcurrencyKey(sub.Id, seat.Id))
	assert.Zero(t, client.Exists(ctx, keys...).Val())
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 10, sub.AmountUsed)
	for _, table := range []any{&SubscriptionPreConsumeRecord{}, &CodingPlanReservation{}, &CodingPlanUsageEvent{}} {
		var n int64
		require.NoError(t, DB.Model(table).Count(&n).Error)
		assert.EqualValues(t, 2, n)
	}

	require.NoError(t, SettleCodingPlanReservation("settling", 2))
	require.NoError(t, RefundCodingPlanSubscription("refunding"))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
	var pending CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&pending).Error)
	assert.Equal(t, "settle:settling", pending.EventKey)
	assert.Contains(t, pending.LastError, "MISSING_ACTIVE")
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{pending.EventKey}))
	require.NoError(t, DB.First(&pending, pending.Id).Error)
	assert.Positive(t, pending.ResolvedAt)
	assertCodingGateWindows(t, sub.Id, map[string]string{"settling": "7"})
}

func TestCodingPlanGatePersistentRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			first := seedCodingPlanMatrixAdmission(t, db).sub
			second, idle := first, first
			second.Id, idle.Id = 0, 0
			require.NoError(t, db.Create(&second).Error)
			require.NoError(t, db.Create(&idle).Error)
			require.NoError(t, db.Model(&first).UpdateColumn("coding_rpm_limit", 10).Error)
			for _, req := range []CodingPlanAdmissionRequest{
				admissionRequest(first, "live", 45), admissionRequest(first, "finish", 20),
				admissionRequest(second, "paid", 30), admissionRequest(second, "cancel", 15),
			} {
				_, err := PreConsumeCodingPlanSubscription(req)
				require.NoError(t, err)
			}
			require.NoError(t, SettleCodingPlanReservation("paid", 0))
			require.NoError(t, SettleCodingPlanReservation("cancel", 0))
			now := common.GetTimestamp()
			history := []CodingPlanReservation{
				{UserSubscriptionId: idle.Id, RequestId: "expired", Status: CodingReservationStatusSettled, ReservedAt: now - codingplan.DefaultWindowLongSeconds - 10, SettledQuota: 4},
				{UserSubscriptionId: idle.Id, RequestId: "old-generation", Status: CodingReservationStatusSettled, ReservedAt: now, WindowGeneration: 1, SettledQuota: 3},
				{UserSubscriptionId: idle.Id, RequestId: "refunded", Status: CodingReservationStatusRefunded, ReservedAt: now},
			}
			require.NoError(t, db.Create(&history).Error)
			require.NoError(t, db.Create(&CodingPlanGateCheck{UserSubscriptionId: second.Id, RoundStartedAt: now, Phase: "final"}).Error)
			require.NoError(t, db.Model(&first).UpdateColumn("updated_at", 123).Error)
			ctx, client := t.Context(), common.RDB
			require.NoError(t, client.FlushDB(ctx).Err())
			n, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			require.Equal(t, 2, n)
			assert.Equal(t, "1", client.Get(ctx, codingPlanGateReadyKey()).Val())
			assert.Equal(t, time.Duration(-1), client.PTTL(ctx, codingPlanGateReadyKey()).Val())
			require.NoError(t, db.First(&first, first.Id).Error)
			require.NoError(t, db.First(&second, second.Id).Error)
			require.NoError(t, db.First(&idle, idle.Id).Error)
			assert.EqualValues(t, 123, first.UpdatedAt)
			assert.True(t, first.CodingGateRecovery)
			assert.True(t, second.CodingGateRecovery)
			assert.False(t, idle.CodingGateRecovery)
			// 模拟重启，清空内存游标，但保留已标记的主库和已发布的 ready。
			cursor := codingGateRecoveryCursor.Swap(0)
			t.Cleanup(func() { codingGateRecoveryCursor.Store(cursor) })
			n, err = EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			assert.Zero(t, n)
			for _, sub := range []UserSubscription{first, second} {
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "blocked", 1))
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
				keys := append(codingPlanWindowAllKeys(sub.Id), codingPlanConcurrencyKey(sub.Id), codingPlanRPMKey(sub.Id))
				assert.Zero(t, client.Exists(ctx, keys...).Val())
			}
			assertCodingGateError(t, AdjustCodingPlanWindowUsage("live", 1), codingplan.CodeGateUnavailable, 503)
			_, err = GetCodingPlanGateUsage(first.Id, 0, 0)
			assert.ErrorIs(t, err, errCodingGateRebuilding)
			assert.False(t, codingUsageBudget(&first, now).GateAvailable)
			batch := GetCodingPlanGateUsages(ctx, []UserSubscription{first, idle, second})
			assert.Error(t, batch[0].Err)
			assert.NoError(t, batch[1].Err)
			assert.Error(t, batch[2].Err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(idle, "idle", 1))
			require.NoError(t, err)
			fast, err := ReconcileCodingPlanGateFastState(50)
			require.NoError(t, err)
			assert.Equal(t, 1, fast.CheckedCandidates)
			assert.Zero(t, fast.Rebuilds)
			deep, err := ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			assert.Equal(t, 1, deep.CheckedCandidates)
			assert.Zero(t, deep.Rebuilds)
			assert.Equal(t, "final", gateCheckProgress(t, second.Id).Phase)

			require.NoError(t, SettleCodingPlanReservation("finish", 5))
			require.NoError(t, RefundCodingPlanSubscription("cancel"))
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, db.First(&first, first.Id).Error)
			require.NoError(t, db.First(&second, second.Id).Error)
			assert.False(t, first.CodingGateRecovery)
			assert.True(t, second.CodingGateRecovery)
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{"settle:finish"}))
			assertCodingPlanGateUsage(t, first.Id, 70, 70, 1)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(first, "too-much", 31))
			assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(first, "accepted", 30))
			require.NoError(t, err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(first, "too-many", 1))
			assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(second, "still-blocked", 1))
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			assertCodingPlanGateUsage(t, second.Id, 30, 30, 0)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(second, "last", 3))
			require.NoError(t, err)
			n, err = RecoverCodingPlanGateSubscriptions(0)
			require.NoError(t, err)
			assert.Zero(t, n)
			var unresolved int64
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Count(&unresolved).Error)
			assert.Zero(t, unresolved)
		})
	}
}

func TestCodingPlanGateBootstrapRetry(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "survivor", 5))
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.FlushDB(ctx).Err())
	require.NoError(t, client.Set(ctx, codingGateBootstrapKey, "peer", time.Minute).Err())
	n, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
	require.NoError(t, client.Del(ctx, codingGateBootstrapKey).Err())

	const hook = "coding_gate_mark_failure"
	failure := errors.New("cannot mark recovery")
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
		tx.AddError(failure)
	}))
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.ErrorIs(t, err, failure)
	assert.Zero(t, n)
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey(), codingGateBootstrapKey).Val())
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.False(t, sub.CodingGateRecovery)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "blocked", 1))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)

	// DB 已经提交，发布 ready 时失去锁。旧节点既不能放行，也不能删除新锁。
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		assert.NoError(t, client.Set(ctx, codingGateBootstrapKey, "successor", time.Minute).Err())
	}))
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.ErrorContains(t, err, "bootstrap lock lost")
	assert.Equal(t, 1, n)
	assert.Equal(t, "successor", client.Get(ctx, codingGateBootstrapKey).Val())
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.True(t, sub.CodingGateRecovery)

	// 提交后 Redis 连接断开，发布失败不能吞掉错误或丢失标记。
	require.NoError(t, client.FlushDB(ctx).Err())
	broken := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	require.NoError(t, broken.Close())
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		common.RDB = broken
	}))
	n, err = EnsureCodingPlanGateRecoveryState()
	common.RDB = client
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.Error(t, err)
	assert.Equal(t, 1, n)
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.True(t, sub.CodingGateRecovery)

	// 换一个客户端从空 Redis 启动，持久队列保留。
	require.NoError(t, client.FlushDB(ctx).Err())
	restarted := redis.NewClient(&redis.Options{Addr: client.Options().Addr, DB: client.Options().DB})
	common.RDB = restarted
	defer func() {
		common.RDB = client
		assert.NoError(t, restarted.Close())
	}()
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	require.Equal(t, 1, n)
	assert.Equal(t, "1", restarted.Get(ctx, codingPlanGateReadyKey()).Val())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "blocked", 1))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		tx.AddError(failure)
	}))
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.ErrorIs(t, err, failure)
	assert.Zero(t, n)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "clear-failed", 1))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assertCodingPlanGateUsage(t, sub.Id, 5, 5, 1)
}

func TestCodingPlanGateRecoveryRotationAndFailure(t *testing.T) {
	first := seedCodingAdmissionFixture(t, nil).sub
	cursor := codingGateRecoveryCursor.Swap(0)
	t.Cleanup(func() { codingGateRecoveryCursor.Store(cursor) })
	second, third, disabled := first, first, first
	for _, sub := range []*UserSubscription{&second, &third, &disabled} {
		sub.Id = 0
		require.NoError(t, DB.Create(sub).Error)
	}
	for _, sub := range []UserSubscription{first, second, third, disabled} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, strconv.Itoa(sub.Id), 6))
		require.NoError(t, err)
	}
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.FlushDB(ctx).Err())
	n, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.NoError(t, DB.Model(&disabled).UpdateColumn("coding_enabled", false).Error)
	owner, err := holdCodingPlanGate(first.Id)
	require.NoError(t, err)
	n, err = RecoverCodingPlanGateSubscriptions(2)
	require.ErrorIs(t, err, errCodingGateRebuilding)
	assert.Equal(t, 1, n)
	assertCodingPlanGateUsage(t, second.Id, 6, 6, 1)
	unholdCodingPlanGate(first.Id, owner)
	n, err = RecoverCodingPlanGateSubscriptions(2)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assertCodingPlanGateUsage(t, third.Id, 6, 6, 1)
	require.NoError(t, DB.First(&disabled, disabled.Id).Error)
	assert.False(t, disabled.CodingGateRecovery)
	require.NoError(t, DB.First(&first, first.Id).Error)
	assert.True(t, first.CodingGateRecovery)

	// 第二次整库丢失发生在 EXEC 成功后、清标事务提交前。
	const hook = "coding_gate_flush_before_clear"
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		assert.NoError(t, client.FlushDB(ctx).Err())
	}))
	n, err = RecoverCodingPlanGateSubscriptions(1)
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.Error(t, err)
	assert.Zero(t, n)
	require.NoError(t, DB.First(&first, first.Id).Error)
	assert.True(t, first.CodingGateRecovery)
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, err)
	assert.Equal(t, 2, n, "本轮继续处理游标之后的订阅")
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "回绕后重试上轮失败项")
	assertCodingPlanGateUsage(t, first.Id, 6, 6, 1)
}

func TestCodingPlanGateLocalLossAndAdminRecovery(t *testing.T) {
	first := seedCodingAdmissionFixture(t, nil).sub
	other := first
	other.Id = 0
	require.NoError(t, DB.Create(&other).Error)
	for _, sub := range []UserSubscription{first, other} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, strconv.Itoa(sub.Id), 8))
		require.NoError(t, err)
	}
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.Del(ctx, codingPlanWindowShortZSetKey(first.Id)).Err())
	n, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowShortZSetKey(first.Id)).Val())
	fast, err := ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Equal(t, 1, fast.RebuildReasons["window_missing"])
	assertCodingPlanGateUsage(t, first.Id, 8, 8, 1)
	assertCodingPlanGateUsage(t, other.Id, 8, 8, 1)

	require.NoError(t, client.FlushDB(ctx).Err())
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.NoError(t, RebuildCodingPlanGate(other.Id))
	assertCodingPlanGateUsage(t, other.Id, 8, 8, 1)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(other, "admin-restored", 1))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(first, "blocked", 1))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	n, err = RecoverCodingPlanGateSubscriptions(0)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assertCodingPlanGateUsage(t, first.Id, 8, 8, 1)
	var outbox []AuditOutbox
	require.NoError(t, DB.Find(&outbox).Error)
	require.Len(t, outbox, 1)
	var entry AuditLog
	require.NoError(t, common.UnmarshalJsonStr(outbox[0].Payload, &entry))
	assert.Equal(t, "coding_plan.gate_rebuild", entry.Action)
}

func TestCodingPlanGateCandidatesDiscovery(t *testing.T) {
	ctx := t.Context()
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 60, 600
	})
	active := fx.sub
	create := func(mut func(*UserSubscription)) UserSubscription {
		s := active
		s.Id = 0
		mut(&s)
		require.NoError(t, DB.Create(&s).Error)
		return s
	}
	now := GetDBTimestamp()
	row := func(sub UserSubscription, req, status string, generation int, reservedAt, quota int64) {
		r := CodingPlanReservation{RequestId: req, UserId: sub.UserId, UserSubscriptionId: sub.Id, Status: status,
			WindowGeneration: generation, ReservedAt: reservedAt, ReservedQuota: quota, SettledQuota: quota, UpdatedAt: now}
		require.NoError(t, DB.Create(&r).Error)
	}
	// 有效窗内（长窗在窗、已滚出 60 秒短窗）的当前代际已结算行：候选。
	row(active, "cand-active", CodingReservationStatusSettled, 0, now-120, 5)
	// 旧代际已结算行不构成候选（重置后由补偿/重建处理范围之外的旧行）。
	oldGeneration := create(func(s *UserSubscription) { s.CodingWindowGeneration = 1 })
	row(oldGeneration, "cand-old-generation", CodingReservationStatusSettled, 0, now-30, 5)
	// 在途 reserved 行不论代际与时间都让订阅成为候选。
	reserved := create(func(*UserSubscription) {})
	row(reserved, "cand-reserved", CodingReservationStatusReserved, 0, 1, 5)
	// 超出长窗（含候选粗筛额外 1 小时余量）的已结算行不是候选。
	expired := create(func(*UserSubscription) {})
	row(expired, "cand-expired", CodingReservationStatusSettled, 0, now-4300, 5)
	// 恢复中的订阅由恢复队列独占，不进入周期校验候选。
	recovering := create(func(s *UserSubscription) { s.CodingGateRecovery = true })
	row(recovering, "cand-recovering", CodingReservationStatusSettled, 0, now-10, 5)
	// 非法窗口组合回落默认 5h/7d：一小时前的行仍是候选。
	fallback := create(func(s *UserSubscription) { s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 600, 600 })
	row(fallback, "cand-fallback", CodingReservationStatusSettled, 0, now-3600, 5)

	ids, err := codingGateCandidates(ctx, 0, 200)
	require.NoError(t, err)
	assert.Equal(t, []int{active.Id, reserved.Id, fallback.Id}, ids)

	first, err := codingGateCandidates(ctx, 0, 2)
	require.NoError(t, err)
	assert.Equal(t, []int{active.Id, reserved.Id}, first)
	next, err := codingGateCandidates(ctx, int64(first[len(first)-1]), 2)
	require.NoError(t, err)
	assert.Equal(t, []int{fallback.Id}, next)
}
