package model

import (
	"errors"
	"strconv"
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
	assert.False(t, common.RDB.HExists(ctx, codingPlanWindowShortQuotaKey(sub.Id), "blocked").Val())
	for _, id := range []string{"b", "b2"} {
		rb.RequestId = id
		_, err = PreConsumeCodingPlanSubscription(rb)
		require.NoError(t, err)
	}
	_, err = PreConsumeCodingPlanSubscription(ra)
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
	key := codingPlanSeatConcurrencyKey(sub.Id, b.Id)
	require.NoError(t, common.RDB.ZAdd(ctx, key, &redis.Z{Member: "expired", Score: 1}).Err())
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
	assert.ErrorIs(t, common.RDB.ZScore(ctx, key, "b").Err(), redis.Nil)
	_, err = PreConsumeCodingPlanSubscription(ra)
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
	require.NoError(t, RefundCodingPlanSubscription("a"))
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "b2").Update("updated_at", GetDBTimestamp()-10000).Error)
	swept, err := SweepStaleCodingPlanReservations(0, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, swept)
	assert.ErrorIs(t, common.RDB.ZScore(ctx, key, "b2").Err(), redis.Nil)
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
	require.NoError(t, common.RDB.ZRem(ctx, key, r.RequestId).Err())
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
			assert.Equal(t, []string{"active"}, common.RDB.ZRange(ctx, k, 0, -1).Val())
		}
	}
	require.NoError(t, RefundCodingPlanSubscription("active"))
	assert.Zero(t, common.RDB.ZCard(ctx, key).Val())
}

func assertCodingGateWindows(t *testing.T, sid int, want map[string]string) {
	t.Helper()
	keys := codingPlanWindowAllKeys(sid)
	for i := range 2 {
		got, err := common.RDB.HGetAll(t.Context(), keys[2*i+1]).Result()
		require.NoError(t, err)
		assert.Equal(t, want, got)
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
		assert.ElementsMatch(t, []string{"settling", "refunding"}, common.RDB.ZRange(t.Context(), key, 0, -1).Val())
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
			assert.Equal(t, []string{"inflight"}, client.ZRange(ctx, key, 0, -1).Val())
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("kind = ?", "set_window").Update("resolved_at", 0).Error)
			require.NoError(t, FlushCodingPlanGateCompensations(200))
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			require.NoError(t, client.FlushDB(ctx).Err())
			for _, k := range []string{key, codingPlanConcurrencyKey(sub.Id)} {
				require.NoError(t, client.ZAdd(ctx, k, &redis.Z{Member: "leak", Score: 1}).Err())
			}
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assert.Zero(t, client.Exists(ctx, hold).Val())
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			for _, k := range []string{key, codingPlanConcurrencyKey(sub.Id)} {
				assert.Equal(t, []string{"inflight"}, client.ZRange(ctx, k, 0, -1).Val())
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
			require.NoError(t, client.FlushDB(ctx).Err())
			n, err = ReconcileCodingPlanGateState(50)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assertCodingGateWindows(t, sub.Id, map[string]string{"new": "5"})
			assert.ElementsMatch(t, []string{"new", "inflight"}, client.ZRange(ctx, key, 0, -1).Val())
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
	assert.Equal(t, []string{"late"}, common.RDB.ZRange(t.Context(), codingPlanConcurrencyKey(sub.Id), 0, -1).Val())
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
	require.NoError(t, client.FlushDB(ctx).Err())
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
	require.NoError(t, client.FlushDB(ctx).Err())
	n, err = ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, "5", client.HGet(ctx, codingPlanWindowLongQuotaKey(sub.Id), "uncapped").Val())
	assert.Zero(t, client.Exists(ctx, codingPlanWindowShortQuotaKey(sub.Id)).Val())
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("user_subscription_id = ?", sub.Id).Update("reserved_at", 1).Error)
	require.NoError(t, client.FlushDB(ctx).Err())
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
	client := common.RDB
	broken := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	require.NoError(t, broken.Close())
	const hook = "coding_gate_reset_disconnect"
	var writes int
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*UserSubscription); !ok {
			return
		}
		writes++
		if writes == 1 {
			common.RDB = broken
		} else {
			common.RDB = client
		}
	}))
	defer func() { common.RDB = client; assert.NoError(t, DB.Callback().Update().Remove(hook)) }()
	_, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	assert.Equal(t, 2, writes)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.CodingWindowGeneration)
	assert.Zero(t, sub.CodingResetUsed)
	assert.Zero(t, client.Exists(t.Context(), codingPlanGateHoldKey(sub.Id)).Val())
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
			for _, damage := range []func() error{
				func() error { return client.FlushDB(ctx).Err() },
				func() error { return client.Del(ctx, keys[4]).Err() },
				func() error { return client.Set(ctx, keys[5], "90", 0).Err() },
				func() error { return client.HDel(ctx, keys[3], "paid").Err() },
				func() error { return client.HSet(ctx, keys[1], "paid", "8").Err() },
				func() error { return client.HSet(ctx, keys[3], "paid", "bad").Err() },
				func() error { return client.ZRem(ctx, keys[0], "paid").Err() },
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
	reqA.RequestId, reqB.RequestId = "a-live", "b-live"
	_, err := PreConsumeCodingPlanSubscription(reqA)
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(reqB)
	require.NoError(t, err)

	ctx := t.Context()
	client := common.RDB
	seatKeyA, seatKeyB := codingPlanSeatConcurrencyKey(sub.Id, seatA.Id), codingPlanSeatConcurrencyKey(sub.Id, seatB.Id)
	subKey := codingPlanConcurrencyKey(sub.Id)
	require.Equal(t, []string{"a-live"}, client.ZRange(ctx, seatKeyA, 0, -1).Val())
	require.Equal(t, []string{"b-live"}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	require.Equal(t, []string{"a-live", "b-live"}, client.ZRange(ctx, subKey, 0, -1).Val())

	// 只破坏分组 A 的并发集合：订阅并发、分组 B 与两个滚动窗口都保持完好。
	require.NoError(t, client.Del(ctx, seatKeyA).Err())
	assert.Equal(t, []string{"b-live"}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	assert.Equal(t, []string{"a-live", "b-live"}, client.ZRange(ctx, subKey, 0, -1).Val())
	assertCodingGateWindows(t, sub.Id, map[string]string{"a-live": "5", "b-live": "5"})

	needed, err := codingPlanGateNeedsRebuild(sub.Id)
	require.NoError(t, err)
	assert.True(t, needed, "分组租约缺失必须被检测到")

	rebuilt, err := ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Equal(t, 1, rebuilt)
	assert.Equal(t, []string{"a-live"}, client.ZRange(ctx, seatKeyA, 0, -1).Val())
	assert.Equal(t, []string{"b-live"}, client.ZRange(ctx, seatKeyB, 0, -1).Val())
	assert.Equal(t, []string{"a-live", "b-live"}, client.ZRange(ctx, subKey, 0, -1).Val())
	assertCodingGateWindows(t, sub.Id, map[string]string{"a-live": "5", "b-live": "5"})

	needed, err = codingPlanGateNeedsRebuild(sub.Id)
	require.NoError(t, err)
	assert.False(t, needed)
	rebuilt, err = ReconcileCodingPlanGateState(50)
	require.NoError(t, err)
	assert.Zero(t, rebuilt, "恢复后再次检查不重复重建")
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
	ctx := t.Context()
	require.NoError(t, common.RDB.FlushDB(ctx).Err())
	for _, sid := range []int{first + 1, first + 2, first} {
		n, err := ReconcileCodingPlanGateState(1)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		assert.EqualValues(t, sid, codingGateCursor.Load())
		assertCodingGateWindows(t, sid, map[string]string{strconv.Itoa(sid): "4"})
	}
	require.NoError(t, common.RDB.FlushDB(ctx).Err())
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
		require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
		n, err := ReconcileCodingPlanGateState(0)
		require.NoError(t, err)
		assert.Equal(t, tc.rebuilt, n, tc)
	}
	require.NoError(t, DB.Model(&paid).Update("reserved_at", common.GetTimestamp()-8*86400).Error)
	require.NoError(t, DB.Model(&sub).Update("coding_window_long_seconds", 10*86400).Error)
	require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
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
			assert.Equal(t, []string{req.RequestId}, client.ZRange(ctx, key, 0, -1).Val())
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
		for _, key := range []string{keys[0], keys[2]} {
			assert.Equal(t, float64(r.ReservedAt*1000), client.ZScore(ctx, key, req.RequestId).Val())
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
		assert.Equal(t, []string{req.RequestId}, client.ZRange(ctx, key, 0, -1).Val())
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
