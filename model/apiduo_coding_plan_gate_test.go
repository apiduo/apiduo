package model

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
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
		b := bucketForRequest(t, id)
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		prev, _ := strconv.Atoi(expected[b])
		expected[b] = strconv.Itoa(prev + n)
	}
	assert.Zero(t, common.RDB.Exists(t.Context(), keys[6:8]...).Val())
	for i := range 2 {
		got, err := common.RDB.HGetAll(t.Context(), keys[2*i+1]).Result()
		require.NoError(t, err)
		for id, raw := range got {
			amount, rev, ok := strings.Cut(raw, ":")
			require.True(t, ok)
			_, err := strconv.ParseUint(rev, 10, 63)
			require.NoError(t, err)
			got[id] = amount
		}
		assert.Equal(t, expected, got)
		var sum int64
		for id, v := range got {
			n, err := strconv.ParseInt(v, 10, 64)
			require.NoError(t, err)
			sum += n
			bucket, err := strconv.ParseInt(id, 10, 64)
			require.NoError(t, err)
			assert.Equal(t, float64(bucket*60000+30000), common.RDB.ZScore(t.Context(), keys[2*i], id).Val())
			assert.True(t, common.RDB.HExists(t.Context(), keys[2*i+1], id).Val())
		}
		assert.EqualValues(t, len(expected), common.RDB.HLen(t.Context(), keys[2*i+1]).Val())
		assert.EqualValues(t, len(expected), common.RDB.ZCard(t.Context(), keys[2*i]).Val())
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
	keys := []string{"settle_release:settling", "sync:refunding:4"}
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
			require.Len(t, pending, 2)
			assert.ElementsMatch(t, []string{gateReleaseAll, gateSyncWindow}, []string{pending[0].Kind, pending[1].Kind})
			for _, e := range pending {
				assert.Equal(t, 1, e.Attempts)
				assert.NotEmpty(t, e.LastError)
				assert.Positive(t, e.NextRetryAt)
			}
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Update("next_retry_at", 0).Error)
			require.NoError(t, FlushCodingPlanGateCompensations(200))
			assertCodingGateWindows(t, sub.Id, map[string]string{"inflight": "4", "done": "3"})
			assert.Equal(t, []string{codingGateMember("inflight")}, client.ZRange(ctx, key, 0, -1).Val())
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("kind = ?", gateSyncWindow).Update("resolved_at", 0).Error)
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
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{"sync:new:7"}))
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
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"sync:task:4"}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"task": "6"})
	// 较新的目标已过保留期，旧补偿仍然不得覆盖当前结算金额。
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("event_key = ?", "sync:task:4").Update("resolved_at", 1).Error)
	n, err := PruneCodingPlanGateCompensations(0, 0) // 已处理项已过期
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"sync:task:3"}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"task": "6"})
	common.RDB = nil
	require.NoError(t, task.RefundFunding(t.Context()))
	releaseCodingPlanFailedAdmission(sub.Id, 0, "failed")
	common.RDB = client
	require.NoError(t, acquireCodingPlanConcurrency(sub.Id, 0, "failed", 2, 0))
	require.ErrorIs(t, reserveCodingPlanWindows(sub.Id, "failed", 1, 30, 100, 0, 0), errCodingGateSyncPending)
	// 失败清理意图先于断线写入，模拟那次尝试已经占用的信用。
	ctx := t.Context()
	member := codingGateMember("failed")
	require.NoError(t, client.HSet(ctx, codingPlanInflightQuotaKey(sub.Id), member, 1).Err())
	require.NoError(t, client.ZAdd(ctx, codingPlanInflightExpireKey(sub.Id), &redis.Z{Member: member, Score: float64(codingAdmissionRedisNowMs(t) + codingPlanInflightMillis)}).Err())
	for _, key := range codingPlanWindowAllKeys(sub.Id)[4:6] {
		require.NoError(t, client.Incr(ctx, key).Err())
	}
	assertCodingPlanGateUsage(t, sub.Id, 7, 7, 1)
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
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingConcurrencyLimit = 5 }).sub
	for _, id := range []string{"closing", "settling", "adjusting"} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 7))
		require.NoError(t, err)
	}
	const hook = "coding_gate_rebuild_interleave"
	fired := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); !ok || fired {
			return
		}
		fired = true
		require.NoError(t, RefundCodingPlanSubscription("closing"))
		require.NoError(t, SettleCodingPlanReservation("settling", -3))
		require.NoError(t, AdjustCodingPlanWindowUsage("adjusting", -2))
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "blocked", 3))
		require.ErrorIs(t, err, errCodingGateRebuilding)
		// 模拟扫描后才可见的已准入行，带同事务的桶快照。
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).First(&locked, sub.Id).Error; err != nil {
				return err
			}
			r := CodingPlanReservation{RequestId: "late", UserSubscriptionId: sub.Id, Status: CodingReservationStatusReserved, ReservedQuota: 6, ReservedAt: common.GetTimestamp()}
			if err := tx.Create(&r).Error; err != nil {
				return err
			}
			var events codingGateEvents
			if err := tx.Model(&locked).UpdateColumn("coding_window_rev", locked.CodingWindowRev+1).Error; err != nil {
				return err
			}
			return events.syncWindow(tx, &locked, &r, gateSyncWindow, codingGateMember(r.RequestId))
		}))
	}))
	defer func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) }()
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	require.True(t, fired)
	want := map[string]string{"settling": "4", "adjusting": "5", "late": "6"}
	assertCodingGateWindows(t, sub.Id, want)
	var pending []CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").Order("id DESC").Find(&pending).Error)
	require.Len(t, pending, 4)
	for _, event := range pending {
		require.NoError(t, ApplyCodingPlanGateCompensations([]string{event.EventKey}))
		assertCodingGateWindows(t, sub.Id, want)
	}
	assert.ElementsMatch(t, []string{codingGateMember("late"), codingGateMember("adjusting")}, common.RDB.ZRange(t.Context(), codingPlanConcurrencyKey(sub.Id), 0, -1).Val())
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
	value, err := codingBucketAmount(t, codingPlanWindowLongQuotaKey(sub.Id), bucketForRequest(t, "uncapped"))
	require.NoError(t, err)
	assert.EqualValues(t, 5, value)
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
		if e, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok && e.Kind == gateReleaseAll {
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
	assert.EqualValues(t, 1, count)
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
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*CodingPlanReservation); ok {
			common.RedisEnabled = false
			tx.AddError(errors.New("adjust failed after credit"))
		}
	}))
	err = AdjustCodingPlanWindowUsage("rollback", 2)
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.ErrorContains(t, err, "adjust failed after credit")
	assertCodingGateError(t, AdjustCodingPlanWindowUsage("rollback", 1), codingplan.CodeGateUnavailable, 503)
	var pending CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&pending).Error)
	assert.Equal(t, gateReleaseCredit, pending.Kind)
	require.NotEmpty(t, pending.CreditMember)
	common.RedisEnabled = true
	owner, ok := strings.CutPrefix(pending.EventKey, "rollback:"+pending.CreditMember+":")
	require.True(t, ok)
	assert.Regexp(t, "^2:.+$", owner)
	assert.Equal(t, owner, common.RDB.HGet(t.Context(), codingPlanInflightQuotaKey(sub.Id), pending.CreditMember).Val())
	assertCodingPlanGateUsage(t, sub.Id, 7, 7, 1)
	other := pending
	other.EventKey = "rollback:" + pending.CreditMember + ":2:" + common.GetUUID()
	require.NoError(t, other.apply())
	assert.Equal(t, owner, common.RDB.HGet(t.Context(), codingPlanInflightQuotaKey(sub.Id), pending.CreditMember).Val())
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
		if tx.Statement.TableExpr != nil && strings.Contains(tx.Statement.TableExpr.SQL, " AS t") {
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
	codingPlanClearWindowsApply = func(ctx context.Context, sid int, owner string, generation int) error {
		common.RDB = broken
		defer func() { common.RDB = client }()
		return apply(ctx, sid, owner, generation)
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
	// Subscription-only callers and optional seat heartbeats both renew without creating a seat member.
	held, err := RenewCodingPlanConcurrencyLease(sub.Id, 0, plain.RequestId)
	require.NoError(t, err)
	assert.True(t, held)
	held, err = RenewCodingPlanExecutionLease(sub.Id, res.CodingSeatId, plain.RequestId, false)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Zero(t, common.RDB.ZCard(t.Context(), codingPlanSeatConcurrencyKey(sub.Id, res.CodingSeatId)).Val())
	require.NoError(t, RefundCodingPlanSubscription(plain.RequestId))
	held, err = RenewCodingPlanExecutionLease(sub.Id, res.CodingSeatId, plain.RequestId, false)
	require.NoError(t, err)
	assert.False(t, held)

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
			verify := func(want int) {
				t.Helper()
				var before CodingPlanGateCheck
				require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Limit(1).Find(&before).Error)
				for tick := range 6 {
					stats, err := ReconcileCodingPlanGateStateWithStats(50)
					require.NoError(t, err)
					var after CodingPlanGateCheck
					require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Limit(1).Find(&after).Error)
					if stats.Rebuilds == want && (want == 1 || after.LastResult == "clean" && !stats.TimedOut && stats.CheckedCandidates == 1 && after.UpdatedAt != before.UpdatedAt) {
						break
					}
					progress := before.Phase != after.Phase || before.CursorId != after.CursorId || before.RowsChecked != after.RowsChecked || before.FinalState != after.FinalState
					require.True(t, tick < 5 && stats.Rebuilds == 0 && (stats.TimedOut || progress), "want %d phase=%s busy=%d timeout=%t reasons=%v stats=%+v", want, after.Phase, stats.Busy, stats.TimedOut, stats.RebuildReasons, stats)
					before = after
				}
				assertCodingGateWindows(t, sub.Id, map[string]string{"paid": "9"})
				assertCodingPlanGateUsage(t, sub.Id, 9, 9, 0)
				assert.Zero(t, client.Exists(ctx, codingPlanGateHoldKey(sub.Id)).Val())
			}
			// Small missing counters are repaired during pruning, without a rebuild.
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			verify(0)
			assert.Positive(t, client.PTTL(ctx, keys[4]).Val())
			verify(0)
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
				func() error { return client.HSet(ctx, keys[1], bucketForRequest(t, "paid"), "9").Err() },
				func() error { return client.Persist(ctx, keys[3]).Err() },
				func() error { return client.HSet(ctx, keys[3], bucketForRequest(t, "paid"), "9:1000").Err() },
				func() error { return client.HDel(ctx, keys[3], bucketForRequest(t, "paid")).Err() },
				func() error { return client.HSet(ctx, keys[1], bucketForRequest(t, "paid"), "8:2").Err() },
				func() error { return client.HSet(ctx, keys[3], bucketForRequest(t, "paid"), "bad").Err() },
				func() error { return client.ZRem(ctx, keys[0], bucketForRequest(t, "paid")).Err() },
			} {
				require.NoError(t, damage())
				verify(1)
				verify(0)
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
		{UserSubscriptionId: sub.Id, RequestId: "old", Status: "settled", SettledQuota: 2, ReservedAt: now - codingplan.DefaultWindowLongSeconds - 90},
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
	lease := sub.codingPlanAdmissionLease(DB, req)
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
	var event CodingPlanGateCompensation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&event).Error)
	require.ErrorContains(t, event.apply(), "REBUILDING")
	reply, err := codingGateEnsureMemberScript.Run(ctx, client, []string{codingPlanGateHoldKey(sub.Id), codingPlanGateReadyKey()}).Text()
	require.NoError(t, err)
	assert.Equal(t, "RETRY", reply)
	assert.Zero(t, client.Exists(ctx, keys...).Val())
	unholdCodingPlanGate(sub.Id, owner)
	for attempt := range 3 {
		if attempt == 2 {
			require.NoError(t, client.Del(ctx, keys[4:6]...).Err())
		}
		require.NoError(t, event.apply())
		ensureCodingPlanAdmissionMembers(req, lease, nil)
		assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "5"})
		for _, key := range keys[:6] {
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
		for _, key := range leases {
			assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
			assert.Positive(t, client.PTTL(ctx, key).Val())
		}
		for _, key := range []string{keys[0], keys[2]} {
			assert.Equal(t, float64(codingWindowCenter(codingWindowBucket(r.ReservedAt))), client.ZScore(ctx, key, bucketForRequest(t, req.RequestId)).Val())
		}
	}
	_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
	require.NoError(t, err)
	require.NoError(t, event.apply())
	ensureCodingPlanAdmissionMembers(req, lease, nil)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
	require.NoError(t, RefundCodingPlanSubscription(req.RequestId))
	req.Amount, req.RequestId = 0, "free"
	_, err = AdmitFreeCodingPlanRequest(req)
	require.NoError(t, err)
	require.NoError(t, client.Del(ctx, keys...).Err())
	ensureCodingPlanAdmissionMembers(req, lease, nil)
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
	for _, key := range leases {
		assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
	}
}

func runCodingGateAdminMatrix(t *testing.T, check func(*testing.T, UserSubscription)) {
	t.Helper()
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			check(t, seedCodingPlanMatrixAdmission(t, db).sub)
		})
	}
}

func TestCodingPlanGateControlledRebuild(t *testing.T) {
	runCodingGateAdminMatrix(t, checkCodingGateControlledRebuild)
}

func checkCodingGateControlledRebuild(t *testing.T, sub UserSubscription) {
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
	assertInternalGateRebuildAudit(t, entry, sub.Id)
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
	rows[1201].ReservedAt = now - 120
	rows[1202].ReservedAt = now - 60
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
		assert.Equal(t, 1200, stats.Commands)
		assert.Equal(t, 1000, stats.MaxPipelineCommands)
		assert.Zero(t, stats.Rebuilds)
		check := gateCheckProgress(t, sub.Id)
		assert.Equal(t, rows[(tick+1)*600-1].Id, check.CursorId)
		assert.EqualValues(t, (tick+1)*600, check.RowsChecked)
		assert.Equal(t, "scan", check.Phase)
		assert.Positive(t, check.RoundStartedAt)
	}
	stats, err = ReconcileCodingPlanGateStateWithStats(0)
	require.NoError(t, err)
	assert.Equal(t, 6, stats.RowsChecked)
	assert.Zero(t, stats.Rebuilds)
	check := gateCheckProgress(t, sub.Id)
	assert.Equal(t, "clean", check.LastResult)
	assert.Positive(t, check.LastCompletedAt)
	assert.Zero(t, check.CursorId)
	assert.Zero(t, check.RowsChecked)
	// 抵消的金额错误只有逐桶检查可以发现。
	require.NoError(t, common.RDB.HSet(t.Context(), codingPlanWindowShortQuotaKey(sub.Id), bucketForRequest(t, rows[1201].RequestId), "0:0", bucketForRequest(t, rows[1202].RequestId), "2:0").Err())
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
		value, err := codingBucketAmount(t, codingPlanWindowShortQuotaKey(sub.Id), bucketForRequest(t, r.RequestId))
		require.NoError(t, err)
		assert.EqualValues(t, 1, value)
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
	assert.GreaterOrEqual(t, stats.RowsChecked, 4)
	assert.Equal(t, 3, stats.RecheckedRows)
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
		id := strconv.Itoa(i + 1)
		scores[i] = &redis.Z{Member: id, Score: float64(codingWindowCenter(int64(i + 1)))}
		amounts[id] = "1:1"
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
	old := common.GetTimestamp() - codingplan.DefaultWindowShortSeconds - 90
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "old").Update("reserved_at", old).Error)
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	keys := codingPlanWindowAllKeys(sub.Id)
	id := bucketForRequest(t, "old")
	require.NoError(t, client.ZAdd(ctx, keys[0], &redis.Z{Member: id, Score: float64(codingWindowCenter(old / 60))}).Err())
	require.NoError(t, client.HSet(ctx, keys[1], id, "5:1").Err())
	require.NoError(t, client.IncrBy(ctx, keys[4], 5).Err())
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
	assert.Equal(t, map[string]string{bucketForRequest(t, "active"): "5:4"}, client.HGetAll(ctx, keys[1]).Val())
	assert.Equal(t, map[string]string{bucketForRequest(t, "active"): "5:4", bucketForRequest(t, "old"): "5:4"}, client.HGetAll(ctx, keys[3]).Val())
}

func seedGateMissingCounter(t *testing.T, sid int) {
	t.Helper()
	fields := make(map[string]any, codingPlanWindowCounterLimit+1)
	for i := range codingPlanWindowCounterLimit + 1 {
		fields[strconv.Itoa(i+1)] = 1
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
			seedGateResidue(t, sid, codingPlanWindowCounterLimit+1)
			require.NoError(t, common.RDB.ZAdd(t.Context(), codingPlanWindowShortZSetKey(sid), &redis.Z{Member: "active", Score: float64(codingAdmissionRedisNowMs(t))}).Err())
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
			assert.False(t, client.HExists(ctx, keys[6], codingGateMember(req.RequestId)).Val())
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
			value, err := codingBucketAmount(t, keys[1], bucketForRequest(t, req.RequestId))
			require.NoError(t, err)
			assert.EqualValues(t, 5, value)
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
	before, err := client.HGetAll(ctx, keys[1]).Result()
	require.NoError(t, err)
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
	assert.Equal(t, before, client.HGetAll(ctx, keys[1]).Val())
	assert.ErrorIs(t, client.ZScore(ctx, codingPlanConcurrencyKey(sid), codingGateMember("release")).Err(), redis.Nil)
	for _, event := range events {
		require.ErrorIs(t, event.apply(), errCodingPlanWindowCounterMissing)
	}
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
	require.NoError(t, SettleCodingPlanReservation("first", 0))
	require.NoError(t, SettleCodingPlanReservation("damaged", 0))
	require.NoError(t, common.RDB.HSet(t.Context(), codingPlanWindowLongQuotaKey(other.Id), bucketForRequest(t, "damaged"), 1).Err())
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
	assert.Equal(t, 1, stats.CheckedCandidates)
	assert.Equal(t, 1, stats.RowsChecked)
	assert.Zero(t, stats.Rebuilds)
	stats, err = ReconcileCodingPlanGateStateWithStats(50)
	require.NoError(t, err)
	assert.Zero(t, stats.RowsChecked)
	assert.Equal(t, 1, stats.RecheckedRows)
	assert.Equal(t, 1, stats.Rebuilds)
	assert.Positive(t, gateCheckProgress(t, sub.Id).LastCompletedAt)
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
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{"sync:cancel-final:2"}))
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
	assert.Equal(t, gateFailedAdmission, pending.Kind)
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
		{"window_missing", func() error { return client.Del(ctx, keys[1]).Err() }},
		{"window_missing", func() error { return client.Persist(ctx, keys[3]).Err() }},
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
		for _, key := range keys[:6] {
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
	require.NoError(t, client.HSet(ctx, keys[3], bucketForRequest(t, "fast"), 6).Err())
	stats, err = ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Zero(t, stats.Rebuilds)
	assert.Equal(t, 7, stats.Commands)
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
	assert.Equal(t, len(rows)*2+1, stats.Commands)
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
			codingPlanClearWindowsApply = func(context.Context, int, string, int) error { return errors.New("interrupted") }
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
			require.NoError(t, client.HDel(ctx, keys[3], bucketForRequest(t, "adjust")).Err())
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			var r CodingPlanReservation
			require.NoError(t, DB.Where("request_id = ?", "adjust").First(&r).Error)
			require.ErrorIs(t, adjustCodingPlanWindowsChecked(&sub, &r, 5), errCodingPlanWindowMemberMissing)
			value, err := codingBucketAmount(t, keys[1], bucketForRequest(t, "adjust"))
			require.NoError(t, err)
			assert.EqualValues(t, 20, value)
			assert.Zero(t, client.Exists(ctx, keys[4]).Val(), "预检失败不能回写另一窗口的计数器")
			const hook = "count_adjustment_rebuild"
			rebuilds := 0
			require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*UserSubscription); !ok || len(tx.Statement.Selects) > 0 || client.Exists(ctx, codingPlanGateHoldKey(sub.Id)).Val() == 0 {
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
						require.NoError(t, client.ZRem(ctx, keys[2], bucketForRequest(t, "adjust")).Err())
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

func seedCodingPlanRefundTask(t *testing.T, sub UserSubscription, requestID string, quota int) *Task {
	t.Helper()
	task := &Task{TaskID: requestID, UserId: sub.UserId, Quota: quota, PrivateData: TaskPrivateData{
		BillingSource: "subscription", SubscriptionId: sub.Id, Execution: &TaskExecutionSnapshot{RequestID: requestID},
	}}
	insertTask(t, task)
	return task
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
				require.NoError(t, client.ZRem(ctx, keys[2], bucketForRequest(t, "pending")).Err())
			case "task":
				require.NoError(t, client.ZAdd(ctx, keys[2], &redis.Z{Member: bucketForRequest(t, "pending"), Score: 1}).Err())
			}
			require.NoError(t, client.Del(ctx, keys[4]).Err())
			var task *Task
			if tc == "settle" {
				require.NoError(t, SettleCodingPlanReservation("pending", -3))
				task = seedCodingPlanRefundTask(t, sub, "pending", 7)
			} else {
				quota := 10
				if tc == "task from zero" {
					quota = 0
				}
				task = seedCodingPlanRefundTask(t, sub, "pending", quota)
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
			require.Empty(t, pending)
			var event CodingPlanGateCompensation
			require.NoError(t, DB.Where("request_id = ? AND kind IN ?", "pending", []string{gateSyncWindow, gateReleaseAll}).Order("id desc").First(&event).Error)
			assert.EqualValues(t, 7, event.WindowSum)
			assert.Positive(t, event.ResolvedAt)
			require.NoError(t, event.apply())
			stats, err := ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			assert.Zero(t, stats.Rebuilds)
			assertCodingGateWindows(t, sub.Id, map[string]string{"pending": "7"})
			require.NoError(t, RefundCodingPlanSubscription("pending"))
			assertCodingGateWindows(t, sub.Id, map[string]string{"pending": "7"})
			for range 2 {
				require.NoError(t, task.RefundFunding(ctx))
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
			require.NoError(t, client.Set(ctx, "coding:v2:gate:ready", "1", 0).Err())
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
				base = "coding:v2:window:" + w
				z, h, used = base+":subscription:"+sid, base+":quota:"+sid, base+":used:"+sid
				require.NoError(t, client.ZAdd(ctx, z, &redis.Z{Score: now, Member: codingGateMember(live)}).Err())
				require.NoError(t, client.HSet(ctx, h, codingGateMember(live), 5).Err())
				require.NoError(t, client.Set(ctx, used, 5, time.Hour).Err())
				legacy = append(legacy, z, h, used)
			}
			require.NoError(t, client.Set(ctx, "coding:v3:gate:ready", "1", 0).Err())
			for _, key := range codingLegacyWindowKeys(sub.Id) {
				if !strings.HasPrefix(key, "coding:v3:") {
					continue
				}
				legacy = append(legacy, key)
				switch {
				case strings.Contains(key, ":subscription:"), strings.Contains(key, ":zero:"), strings.Contains(key, ":expire:"):
					require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: now, Member: "123"}).Err())
				case strings.Contains(key, ":used:"):
					require.NoError(t, client.Set(ctx, key, 99, time.Hour).Err())
				default:
					require.NoError(t, client.HSet(ctx, key, "123", "99").Err())
				}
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
			require.Zero(t, client.Exists(ctx, "coding:v1:gate:ready", "coding:v2:gate:ready", "coding:v3:gate:ready").Val())
			for _, key := range []string{"coding:v1:gate:bootstrap", "coding:v2:gate:bootstrap", "coding:v3:gate:bootstrap"} {
				assert.Equal(t, "v4", client.Get(ctx, key).Val())
				assert.Equal(t, time.Duration(-1), client.PTTL(ctx, key).Val())
			}
			var published CodingPlanGateEpoch
			require.NoError(t, DB.First(&published, 1).Error)
			require.Len(t, published.Epoch, 32)
			require.Equal(t, published.Epoch, client.Get(ctx, codingPlanGateReadyKey()).Val())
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
			require.NoError(t, db.Where("event_key = ?", "sync:"+live+":3").First(&event).Error)
			assert.Equal(t, live, event.RequestId)
			var ledger []CodingPlanUsageEvent
			require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Find(&ledger).Error)
			require.Len(t, ledger, 3)
			for _, row := range ledger {
				assert.Equal(t, live, row.RequestId)
				assert.Equal(t, live, row.CodingOriginRequestId)
			}
			require.NoError(t, RefundCodingPlanSubscription(live))
			assertCodingPlanGateUsage(t, sub.Id, 7, 7, 0)
			require.NoError(t, seedCodingPlanRefundTask(t, sub, live, 7).RefundFunding(ctx))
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
	assert.Equal(t, "sync:settling:3", pending.EventKey)
	assert.Contains(t, pending.LastError, "GATE_RECOVERING")
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
	require.ErrorContains(t, ApplyCodingPlanGateCompensations([]string{pending.EventKey}), "GATE_RECOVERING")
	_, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	_, err = RecoverCodingPlanGateSubscriptions(20)
	require.NoError(t, err)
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
				{UserSubscriptionId: idle.Id, RequestId: "expired", Status: CodingReservationStatusSettled, ReservedAt: now - codingplan.DefaultWindowLongSeconds - 90, SettledQuota: 4},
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
			var published CodingPlanGateEpoch
			require.NoError(t, DB.First(&published, 1).Error)
			require.Len(t, published.Epoch, 32)
			assert.Equal(t, published.Epoch, client.Get(ctx, codingPlanGateReadyKey()).Val())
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
			require.NoError(t, seedCodingPlanRefundTask(t, second, "cancel", 15).RefundFunding(ctx))
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, db.First(&first, first.Id).Error)
			require.NoError(t, db.First(&second, second.Id).Error)
			assert.False(t, first.CodingGateRecovery)
			assert.True(t, second.CodingGateRecovery)
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{"sync:finish:3"}))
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

	// 页事务提交前就失锁，必须回滚标记。
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		assert.NoError(t, client.Set(ctx, codingGateBootstrapKey, "successor", time.Minute).Err())
	}))
	n, err = EnsureCodingPlanGateRecoveryState()
	require.NoError(t, DB.Callback().Update().Remove(hook))
	require.ErrorContains(t, err, "bootstrap lock lost")
	assert.Zero(t, n)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.False(t, sub.CodingGateRecovery)
	assert.Equal(t, "successor", client.Get(ctx, codingGateBootstrapKey).Val())
	require.NoError(t, client.FlushDB(ctx).Err())

	// DB 已经提交，发布 ready 时失去锁。旧节点既不能放行，也不能删除新锁。
	var stolen atomic.Bool
	client.AddHook(gateCommandHook(func(cmd redis.Cmder) {
		if cmd.Name() == "evalsha" && cmd.Args()[1] == codingGatePublishReadyScript.Hash() && stolen.CompareAndSwap(false, true) {
			assert.NoError(t, client.Set(ctx, codingGateBootstrapKey, "successor", time.Minute).Err())
		}
	}))
	n, err = EnsureCodingPlanGateRecoveryState()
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
	var published CodingPlanGateEpoch
	require.NoError(t, DB.First(&published, 1).Error)
	require.Len(t, published.Epoch, 32)
	assert.Equal(t, published.Epoch, restarted.Get(ctx, codingPlanGateReadyKey()).Val())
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
	runCodingGateAdminMatrix(t, checkCodingGateLocalLossAndAdminRecovery)
}

func checkCodingGateLocalLossAndAdminRecovery(t *testing.T, first UserSubscription) {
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
	assertInternalGateRebuildAudit(t, entry, other.Id)
}

func assertInternalGateRebuildAudit(t *testing.T, entry AuditLog, subID int) {
	t.Helper()
	assert.Equal(t, "coding_plan.gate_rebuild", entry.Action)
	assert.True(t, entry.Success)
	var op CodingPlanGateRebuildOp
	require.NoError(t, DB.First(&op).Error)
	assert.Equal(t, subID, op.UserSubscriptionId)
	assert.NotEmpty(t, op.OperationId)
	assert.Equal(t, rebuildSucceeded, op.State)
	require.NotNil(t, entry.Other.Op)
	assert.Equal(t, common.RawMessage(`"succeeded"`), entry.Other.Op.Params["outcome"])
	assert.Equal(t, common.RawMessage(`"`+string(op.OperationId)+`"`), entry.Other.Op.Params["operation_id"])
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

	ids, _, err := codingGateCandidates(ctx, 0, codingGateCandidatePage)
	require.NoError(t, err)
	assert.Equal(t, []int{active.Id, reserved.Id, fallback.Id}, ids)

	scan := codingGateScan{}
	first, err := scan.candidates(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, []int{active.Id, reserved.Id}, first)
	for _, sid := range first {
		scan.advance(sid)
	}
	next, err := scan.candidates(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, []int{fallback.Id}, next)
}

func TestCodingPlanGateBucketBoundary(t *testing.T) {
	t.Setenv("TEST_REDIS_ADDR", "")
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 60, 600
	})
	sub := fx.sub
	base := common.GetTimestamp() / 60 * 60
	fx.retriever.SetTime(time.Unix(base+60, 0))
	for i, seconds := range []int64{0, 59, 60} {
		at := base + seconds
		assert.Equal(t, base/60+int64(i/2), codingWindowBucket(at))
		assert.InDelta(t, at*1000, codingWindowCenter(codingWindowBucket(at)), 30000)
		row := CodingPlanReservation{RequestId: "boundary-" + strconv.Itoa(i), UserSubscriptionId: sub.Id, ReservedAt: at, Status: "settled", SettledQuota: 5}
		require.NoError(t, DB.Create(&row).Error)
	}
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	assertCodingGateWindows(t, sub.Id, map[string]string{"boundary-0": "5", "boundary-1": "5", "boundary-2": "5"})
	for _, tc := range []struct{ ms, short, long int64 }{{89999, 15, 15}, {90000, 5, 15}, {150000, 0, 15}, {629999, 0, 15}, {630000, 0, 5}, {690000, 0, 0}} {
		fx.retriever.SetTime(time.UnixMilli(base*1000 + tc.ms))
		usage, err := GetCodingPlanGateUsage(sub.Id, 60, 600)
		require.NoError(t, err)
		assert.Equal(t, tc.short, usage.Window5hUsed, tc)
		assert.Equal(t, tc.long, usage.WindowWeekUsed, tc)
		if tc.ms == 89999 {
			assert.Equal(t, base+90, usage.ShortWindowReleaseAt)
			assert.Equal(t, base+150, usage.ShortWindowResetAt)
			assert.Equal(t, base+630, usage.LongWindowReleaseAt)
			assert.Equal(t, base+690, usage.LongWindowResetAt)
		}
		assert.Equal(t, base+(tc.ms+30000-60000)/60000*60, codingWindowFirstSecond(base*1000+tc.ms-60000))
		require.NoError(t, RebuildCodingPlanGateState(sub.Id))
		got, err := GetCodingPlanGateUsage(sub.Id, 60, 600)
		require.NoError(t, err)
		assert.Equal(t, usage, got)
	}
}

func TestCodingPlanGateParallelWindowLimit(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			sub.CodingConcurrencyLimit, sub.CodingWindow5hQuota = 64, 20
			require.NoError(t, db.Save(&sub).Error)
			start := make(chan struct{})
			type response struct {
				id  string
				err error
			}
			done := make(chan response, 24)
			for i := range 24 {
				go func() {
					<-start
					id := "cap-" + strconv.Itoa(i)
					_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
					done <- response{id, err}
				}()
			}
			close(start)
			want := map[string]string{}
			for range 24 {
				r := <-done
				if r.err != nil {
					assertCodingGateError(t, r.err, codingplan.Code5hWindowExhausted, 429)
				} else {
					want[r.id] = "5"
				}
			}
			require.Len(t, want, 4)
			assertCodingGateWindows(t, sub.Id, want)
			assertCodingPlanGateUsage(t, sub.Id, 20, 20, 4)
			for id := range want {
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
				require.NoError(t, err)
			}
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 4, sub.CodingWindowRev)
			assert.EqualValues(t, 20, sub.AmountUsed)
			assertCodingGateWindows(t, sub.Id, want)
		})
	}
}

func TestCodingPlanGateWindowClaimHandoffMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "committed", sub.CodingWindow5hQuota))
			require.NoError(t, err)
			var event CodingPlanGateCompensation
			require.NoError(t, db.Where("request_id = ?", "committed").First(&event).Error)
			require.NoError(t, db.Model(&event).Updates(map[string]any{"resolved_at": 0, "claim_until": common.GetTimestamp() + 60}).Error)
			// A peer has already written Redis. Hold its SQL acknowledgement past the former attempt limit.
			const hook = "gate_window_peer_ack"
			reads := 0
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]CodingPlanGateCompensation); !ok || tx.DryRun {
					return
				}
				reads++
				if reads == 11 {
					require.NoError(t, db.Model(&event).Updates(map[string]any{"resolved_at": common.GetTimestamp(), "claim_until": 0}).Error)
				}
			}))
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "after-claim", 1))
			require.NoError(t, db.Callback().Query().Remove(hook))
			assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
			assert.Equal(t, 11, reads)
			assertCodingPlanGateUsage(t, sub.Id, sub.CodingWindow5hQuota, sub.CodingWindow5hQuota, 1)
		})
	}
}

func TestCodingPlanGateInflightExpiryAndReplay(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	member := codingGateMember("orphan")
	now := GetDBTimestamp()
	keys := codingPlanWindowAllKeys(sub.Id)
	ctx, client := t.Context(), common.RDB
	for i := range 2 {
		added, err := reserveTestWindowCredit(DB, &sub, member, 22, now, false)
		require.NoError(t, err)
		assert.Equal(t, i == 0, added)
	}
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "excess", 10))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	assertCodingPlanGateUsage(t, sub.Id, 22, 22, 0)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "ok", 5))
	require.NoError(t, err)
	assertCodingPlanGateUsage(t, sub.Id, 27, 27, 1)
	stats, err := ReconcileCodingPlanGateStateWithStats(1)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Busy)
	assert.Zero(t, stats.Rebuilds)
	require.NoError(t, client.ZAddXX(ctx, keys[7], &redis.Z{Member: member, Score: 1}).Err())
	assertCodingPlanGateUsage(t, sub.Id, 5, 5, 1)
	stats, err = ReconcileCodingPlanGateStateWithStats(1)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Pruned)
	assert.Zero(t, stats.Rebuilds)
	assertCodingGateWindows(t, sub.Id, map[string]string{"ok": "5"})
	added, err := reserveTestWindowCredit(DB, &sub, member, 22, now, false)
	require.NoError(t, err)
	require.True(t, added)
	require.NoError(t, client.ZAddXX(ctx, keys[7], &redis.Z{Member: member, Score: 1}).Err())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "next", 25))
	require.NoError(t, err)
	assertCodingGateWindows(t, sub.Id, map[string]string{"ok": "5", "next": "25"})
}

func TestCodingPlanGateCommittedCreditOutOfOrder(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingResetTotal = 1 }).sub
	ctx, client := t.Context(), common.RDB
	const hook = "coding_gate_commit_before_apply"
	require.NoError(t, DB.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok && event.Kind == gateSyncWindow {
			require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
			tx.AddError(errors.New("lost acknowledgement"))
		}
	}))
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "lost", 12))
	require.NoError(t, DB.Callback().Create().Remove(hook))
	require.ErrorContains(t, err, "lost acknowledgement")
	var event CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&event).Error)
	assert.EqualValues(t, 12, event.WindowSum)
	assert.EqualValues(t, 1, event.WindowRev)
	amount, attempt, found := strings.Cut(client.HGet(ctx, codingPlanInflightQuotaKey(sub.Id), event.CreditMember).Val(), ":")
	require.True(t, found)
	assert.Equal(t, "12", amount)
	assert.Len(t, attempt, 32)
	assertCodingPlanGateUsage(t, sub.Id, 12, 12, 1)
	require.NoError(t, AdjustCodingPlanWindowUsage("lost", -2))
	// 新版本已包含本次请求，旧事件只需归还它自己的预占。
	assertCodingPlanGateUsage(t, sub.Id, 22, 22, 1)
	require.NoError(t, FlushCodingPlanGateCompensations(20))
	require.NoError(t, event.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{"lost": "10"})
	require.NoError(t, RefundCodingPlanSubscription("lost"))
	require.NoError(t, event.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{})
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	require.NoError(t, event.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{})
	_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
	require.NoError(t, err)
	require.NoError(t, event.apply())
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())

	require.NoError(t, client.FlushDB(ctx).Err())
	count, err := EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)
	assert.Zero(t, count)
	require.NoError(t, event.apply())
	assert.Zero(t, client.Exists(ctx, codingPlanWindowAllKeys(sub.Id)...).Val())
}

type gateCommandHook func(redis.Cmder)

func (h gateCommandHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	h(cmd)
	return ctx, nil
}
func (gateCommandHook) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (gateCommandHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (gateCommandHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

type removeGateShadow struct {
	prefix string
}

func (h removeGateShadow) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (h removeGateShadow) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (h removeGateShadow) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (h removeGateShadow) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	for _, cmd := range cmds {
		if cmd.Name() == "hset" {
			key, _ := cmd.Args()[1].(string)
			if strings.HasPrefix(key, h.prefix) {
				return common.RDB.Del(ctx, key).Err()
			}
		}
	}
	return nil
}

func TestCodingPlanGateRejectsMissingBucketShadow(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "original", 8))
	require.NoError(t, err)
	common.RDB.AddHook(removeGateShadow{prefix: codingPlanWindowLongQuotaKey(sub.Id) + ":rebuild:"})
	require.ErrorContains(t, RebuildCodingPlanGateState(sub.Id), "window shadow count mismatch")
	assertCodingGateWindows(t, sub.Id, map[string]string{"original": "8"})
	assert.Empty(t, common.RDB.Keys(t.Context(), "*:rebuild:*").Val())
}

func TestCodingPlanGateExpiredCreditWithPendingCommit(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	ctx, client := t.Context(), common.RDB
	const hook = "coding_gate_pending_credit"
	require.NoError(t, DB.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok {
			require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sub.Id), "pause", time.Minute).Err())
		}
	}))
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "waiting", 20))
	require.NoError(t, DB.Callback().Create().Remove(hook))
	require.NoError(t, err)
	unholdCodingPlanGate(sub.Id, "pause")
	var event CodingPlanGateCompensation
	require.NoError(t, DB.Where("resolved_at = 0").First(&event).Error)
	assert.Contains(t, event.LastError, "REBUILDING")
	require.NoError(t, client.ZAddXX(ctx, codingPlanInflightExpireKey(sub.Id), &redis.Z{Member: event.CreditMember, Score: 1}).Err())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "would-overrun", 15))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	require.NoError(t, DB.First(&event, event.Id).Error)
	assert.Positive(t, event.ResolvedAt)
	assert.Zero(t, client.HLen(ctx, codingPlanInflightQuotaKey(sub.Id)).Val())
	require.NoError(t, ApplyCodingPlanGateCompensations([]string{event.EventKey}))
	assertCodingGateWindows(t, sub.Id, map[string]string{"waiting": "20"})
	assertCodingPlanGateUsage(t, sub.Id, 20, 20, 1)
}

func TestCodingPlanGateBucketLifecycle(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	first, second := "net", "refundable"
	check := func(rev, amount int64, leases int) {
		t.Helper()
		require.NoError(t, DB.First(&sub, sub.Id).Error)
		assert.Equal(t, rev, sub.CodingWindowRev)
		rows, err := (&codingGateSnapshot{sub: sub}).buckets(t.Context(), 0, GetDBTimestamp()+60, 500)
		require.NoError(t, err)
		var sum int64
		keys := codingPlanWindowAllKeys(sub.Id)
		for _, row := range rows {
			sum += row.Amount
			id := strconv.FormatInt(row.Start/60, 10)
			for w := range 2 {
				value, err := codingBucketAmount(t, keys[2*w+1], id)
				require.NoError(t, err)
				assert.Equal(t, row.Amount, value)
				assert.Equal(t, float64(row.Start*1000+30000), common.RDB.ZScore(t.Context(), keys[2*w], id).Val())
			}
		}
		assert.Equal(t, amount, sum)
		for w := range 2 {
			assert.EqualValues(t, len(rows), common.RDB.ZCard(t.Context(), keys[2*w]).Val())
			assert.Equal(t, strconv.FormatInt(amount, 10), common.RDB.Get(t.Context(), keys[4+w]).Val())
		}
		assertCodingPlanGateUsage(t, sub.Id, amount, amount, leases)
	}
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, first, 8))
	require.NoError(t, err)
	check(1, 8, 1)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, second, 5))
	require.NoError(t, err)
	check(2, 13, 2)
	require.NoError(t, AdjustCodingPlanWindowUsage(first, 4))
	check(3, 17, 2)
	require.NoError(t, AdjustCodingPlanWindowUsage(first, -2))
	check(4, 15, 2)
	require.NoError(t, SettleCodingPlanReservation(first, 6))
	check(5, 21, 1)
	require.NoError(t, RefundCodingPlanSubscription(second))
	check(6, 16, 0)
	require.NoError(t, SettleCodingPlanReservation(second, 1))
	check(7, 16, 0)
	require.NoError(t, RefundCodingPlanSubscription(first))
	check(7, 16, 0)
	require.NoError(t, seedCodingPlanRefundTask(t, sub, first, 16).RefundFunding(t.Context()))
	check(8, 0, 0)
	assert.EqualValues(t, 6, sub.AmountUsed)
	require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
}

func TestCodingPlanGateDirectApplyClaimAndLeaseRepair(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingRPMLimit = 2, 1, 1
	}).sub
	seat, req := codingGateSeat(t, sub, "claim-race", 1)
	ctx, client := t.Context(), common.RDB
	key := codingPlanSeatConcurrencyKey(sub.Id, seat.Id)
	const hook = "coding_gate_after_lease_loss"
	require.NoError(t, DB.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok {
			require.EqualValues(t, 1, client.Del(ctx, key).Val())
		}
	}))
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, DB.Callback().Create().Remove(hook))
	require.NoError(t, err)
	assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
	var event CodingPlanGateCompensation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&event).Error)
	require.Positive(t, event.ResolvedAt)
	// 维护已认领后，迟到的直连成功及失败都不改写维护元数据。
	deadline := common.GetTimestamp() + 60
	require.NoError(t, DB.Model(&event).Updates(map[string]any{"resolved_at": 0, "claim_until": deadline, "attempts": 3, "last_error": "pending", "next_retry_at": deadline}).Error)
	events := codingGateEvents{event}
	events.apply()
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	events.apply()
	unholdCodingPlanGate(sub.Id, owner)
	require.NoError(t, DB.First(&event, event.Id).Error)
	assert.Zero(t, event.ResolvedAt)
	assert.Equal(t, deadline, event.ClaimUntil)
	assert.Equal(t, deadline, event.NextRetryAt)
	assert.Equal(t, 3, event.Attempts)
	assert.Equal(t, "pending", event.LastError)
	require.NoError(t, DB.Model(&event).Updates(map[string]any{"claim_until": 0, "next_retry_at": 0}).Error)
	require.NoError(t, FlushCodingPlanGateCompensations(1))
	require.NoError(t, DB.First(&event, event.Id).Error)
	assert.Positive(t, event.ResolvedAt)
	assert.Equal(t, 4, event.Attempts)
	assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "5"})
	require.NoError(t, SettleCodingPlanReservation(req.RequestId, -2))
	ensureCodingPlanAdmissionMembers(req, sub.codingPlanAdmissionLease(DB, req), events)
	assertCodingGateWindows(t, sub.Id, map[string]string{req.RequestId: "3"})
	assertCodingPlanGateUsage(t, sub.Id, 3, 3, 0)
}

func TestCodingPlanGateOrphanLedgerConflict(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingRPMLimit = 1 }).sub
	req := admissionRequest(sub, "orphan", 5)
	require.NoError(t, DB.Create(&CodingPlanUsageEvent{EventKey: "reserve:orphan", UserSubscriptionId: sub.Id, ReservedDelta: 5}).Error)
	_, err := PreConsumeCodingPlanSubscription(req)
	require.Error(t, err)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	assert.Zero(t, sub.CodingWindowRev)
	for _, table := range []any{&CodingPlanReservation{}, &SubscriptionPreConsumeRecord{}, &CodingPlanGateCompensation{}} {
		var count int64
		require.NoError(t, DB.Model(table).Where("request_id = ?", req.RequestId).Count(&count).Error)
		assert.Zero(t, count)
	}
	usage, err := GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanGateUsage{}, usage)
}

func TestCodingPlanGateYearWindowTombstoneAndIdleCredit(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 18000, 31622400
	}).sub
	ctx, client := t.Context(), common.RDB
	short, long := sub.CodingWindowSeconds()
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "year", 5))
	require.NoError(t, err)
	var stale CodingPlanGateCompensation
	require.NoError(t, DB.Where("request_id = ?", "year").First(&stale).Error)
	require.NoError(t, RefundCodingPlanSubscription("year"))
	zero := codingPlanWindowZeroKey(sub.Id)
	require.NoError(t, stale.apply())
	assert.EqualValues(t, 1, client.ZCard(ctx, zero).Val())
	assert.InDelta(t, (367 * 24 * time.Hour).Seconds(), client.TTL(ctx, zero).Val().Seconds(), 5)
	require.NoError(t, reserveCodingPlanWindows(sub.Id, "credit", 10, 30, 100, short, long))
	seedGateResidue(t, sub.Id, 1001)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "too-large", 21))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	usage, err := GetCodingPlanGateUsage(sub.Id, short, long)
	require.NoError(t, err)
	assert.EqualValues(t, 10, usage.Window5hUsed)
	assert.EqualValues(t, 10, usage.WindowWeekUsed)
	require.NoError(t, releaseCodingPlanGateState(sub.Id, 0, "credit"))
	require.NoError(t, stale.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{})
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "live-year", 7))
	require.NoError(t, err)
	require.NoError(t, client.ZAdd(ctx, zero, &redis.Z{Member: "1:1", Score: 90000}).Err())
	require.NoError(t, client.Persist(ctx, zero).Err())
	stats, err := ReconcileCodingPlanGateFastState(0)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RebuildReasons["tomb_ttl"])
	assert.Zero(t, client.Exists(ctx, zero).Val())
	require.NoError(t, stale.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{"live-year": "7"})
}

func TestCodingPlanGatePartialLossRejectsStaleBucket(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "partial", 10))
	require.NoError(t, err)
	var old CodingPlanGateCompensation
	require.NoError(t, DB.Where("request_id = ?", "partial").First(&old).Error)
	require.NoError(t, AdjustCodingPlanWindowUsage("partial", 5))
	ctx, client, keys := t.Context(), common.RDB, codingPlanWindowAllKeys(sub.Id)
	require.NoError(t, client.Del(ctx, keys[0], keys[1]).Err())
	require.NoError(t, old.apply())
	assert.Zero(t, client.HLen(ctx, keys[1]).Val())
	assert.Equal(t, "15", client.Get(ctx, keys[4]).Val())
	require.NoError(t, client.Del(ctx, keys[3], keys[5]).Err())
	_, err = GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.ErrorContains(t, err, "COUNTER_MISSING")
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "after-loss", 16))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	assertCodingGateWindows(t, sub.Id, map[string]string{"partial": "15"})
}

func TestCodingPlanGateRedisLossCommitBarrier(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			for _, phase := range []string{"precommit", "idle-fence", "postcommit", "pending-refund"} {
				t.Run(phase, func(t *testing.T) {
					sub := seedCodingPlanMatrixAdmission(t, db).sub
					sid, ctx, client := sub.Id, t.Context(), common.RDB
					if phase == "idle-fence" {
						_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "idle-history", 1))
						require.NoError(t, err)
						require.NoError(t, RefundCodingPlanSubscription("idle-history"))
					}
					req := admissionRequest(sub, phase, 80)
					refund := phase == "pending-refund"
					if refund {
						_, err := PreConsumeCodingPlanSubscription(req)
						require.NoError(t, err)
					}
					paused, resume := make(chan struct{}), make(chan struct{})
					started := make(chan struct{})
					var stopped, observed atomic.Bool
					before := phase == "precommit" || phase == "idle-fence"
					const hook = "coding_gate_barrier"
					require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
						if _, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok && before && stopped.CompareAndSwap(false, true) {
							close(paused)
							<-resume
						}
					}))
					defer func() { assert.NoError(t, db.Callback().Create().Remove(hook)) }()
					require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
						if _, ok := tx.Statement.Dest.(*[]UserSubscription); ok && dialect != "sqlite" && observed.CompareAndSwap(false, true) {
							close(started)
						}
					}))
					defer func() { assert.NoError(t, db.Callback().Query().Remove(hook)) }()
					client.AddHook(gateCommandHook(func(cmd redis.Cmder) {
						if len(cmd.Args()) < 2 {
							return
						}
						if dialect == "sqlite" && cmd.Name() == "set" && cmd.Args()[1] == codingGateBootstrapKey && observed.CompareAndSwap(false, true) {
							close(started)
						}
						if !before && cmd.Name() == "evalsha" && cmd.Args()[1] == codingPlanSyncWindowScript.Hash() && stopped.CompareAndSwap(false, true) {
							close(paused)
							<-resume
						}
					}))
					done := make(chan error, 1)
					go func() {
						if refund {
							done <- RefundCodingPlanSubscription(req.RequestId)
							return
						}
						_, err := PreConsumeCodingPlanSubscription(req)
						done <- err
					}()
					select {
					case <-paused:
					case err := <-done:
						t.Fatalf("missed pause: %v", err)
					}
					if !refund {
						assert.True(t, client.HExists(ctx, codingPlanInflightQuotaKey(sid), codingGateMember(phase)).Val())
						assert.NoError(t, client.ZScore(ctx, codingPlanConcurrencyKey(sid), codingGateMember(phase)).Err())
					}
					assert.NoError(t, client.FlushDB(ctx).Err())
					type result struct {
						marked int
						err    error
					}
					boot := make(chan result, 1)
					go func() { n, err := EnsureCodingPlanGateRecoveryState(); boot <- result{n, err} }()
					var init result
					if before {
						select {
						case <-started:
						case init = <-boot:
							close(resume)
							<-done
							t.Fatalf("bootstrap missed locked subscription: %+v", init)
						}
						assert.Zero(t, client.Exists(ctx, codingPlanGateReadyKey()).Val())
						close(resume)
						init = <-boot
					} else {
						init = <-boot
						close(resume)
					}
					require.NoError(t, <-done)
					require.NoError(t, init.err)
					require.Positive(t, init.marked)
					require.NoError(t, db.First(&sub, sid).Error)
					require.True(t, sub.CodingGateRecovery)
					assert.Zero(t, client.Exists(ctx, codingPlanWindowFloorKey(sid)).Val())
					_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, phase+"-blocked", 1))
					assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
					n, err := RecoverCodingPlanGateSubscriptions(20)
					require.NoError(t, err)
					require.Equal(t, init.marked, n)
					var event CodingPlanGateCompensation
					require.NoError(t, db.Where("request_id = ?", phase).Order("id DESC").First(&event).Error)
					require.NoError(t, ApplyCodingPlanGateCompensations([]string{event.EventKey}))
					require.NoError(t, db.First(&event, event.Id).Error)
					assert.Positive(t, event.ResolvedAt)
					assert.Equal(t, sub.CodingWindowRev, event.WindowRev)
					assert.Equal(t, sub.AmountUsed, event.WindowSum)
					if refund {
						assert.Zero(t, sub.AmountUsed)
						assertCodingPlanGateUsage(t, sid, 0, 0, 0)
						return
					}
					assert.EqualValues(t, 80, sub.AmountUsed)
					assertCodingPlanGateUsage(t, sid, 80, 80, 1)
					_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, phase+"-excess", 21))
					assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
					_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, phase+"-last", 20))
					require.NoError(t, err)
					_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, phase+"-busy", 1))
					assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
					assertCodingPlanGateUsage(t, sid, 100, 100, 2)
					require.NoError(t, db.First(&sub, sid).Error)
					assert.EqualValues(t, 100, sub.AmountUsed)
					require.NoError(t, ReconcileCodingPlanLedger(sid))
				})
			}
		})
	}
}

func TestCodingPlanGateRedisLossSnapshot(t *testing.T) {
	for _, mode := range []string{"epoch", "short", "long", "all", "no-stamp", "generation", "legacy", "rollback", "leases"} {
		t.Run(mode, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingConcurrencyLimit = 1 }).sub
			sid, ctx, client := sub.Id, t.Context(), common.RDB
			keys := codingPlanWindowAllKeys(sid)
			original := client.Get(ctx, codingPlanGateReadyKey()).Val()
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "live", 20))
			require.NoError(t, err)
			if mode != "leases" {
				require.NoError(t, SettleCodingPlanReservation("live", 0))
			}
			switch mode {
			case "epoch":
				require.NoError(t, client.FlushDB(ctx).Err())
				n, err := EnsureCodingPlanGateRecoveryState()
				require.NoError(t, err)
				require.Equal(t, 1, n)
				n, err = RecoverCodingPlanGateSubscriptions(1)
				require.NoError(t, err)
				require.Equal(t, 1, n)
				require.NotEqual(t, original, client.Get(ctx, codingPlanGateReadyKey()).Val())
				require.NoError(t, client.FlushDB(ctx).Err())
				require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), original, 0).Err())
			case "short", "long":
				w := 0
				if mode == "long" {
					w = 1
				}
				require.NoError(t, client.Del(ctx, keys[2*w], keys[2*w+1], keys[4+w]).Err())
			case "all", "no-stamp", "legacy":
				require.NoError(t, client.Del(ctx, keys...).Err())
				if mode != "all" {
					require.NoError(t, client.Del(ctx, codingGateAppliedKey(sid)).Err())
				}
				if mode == "legacy" {
					require.NoError(t, DB.Model(&sub).UpdateColumn("coding_window_rev", 0).Error)
				}
			case "generation":
				require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sid)+":generation", 1, 0).Err())
			case "rollback":
				old := client.Get(ctx, codingGateAppliedKey(sid)).Val()
				task := seedCodingPlanRefundTask(t, sub, "live", 20)
				_, err := task.SettleQuota(ctx, 27)
				require.NoError(t, err)
				require.NoError(t, client.Set(ctx, codingGateAppliedKey(sid), old, 0).Err())
				for w := range 2 {
					require.NoError(t, client.HSet(ctx, keys[2*w+1], bucketForRequest(t, "live"), "20:1").Err())
					require.NoError(t, client.Set(ctx, keys[4+w], 20, time.Hour).Err())
				}
			case "leases":
				require.NoError(t, client.Del(ctx, codingPlanConcurrencyKey(sid)).Err())
			}
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "next", 8))
			if mode == "leases" {
				assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
				assertCodingPlanGateUsage(t, sid, 20, 20, 1)
			} else if mode == "rollback" {
				assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
				assertCodingPlanGateUsage(t, sid, 27, 27, 0)
			} else {
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
				n, err := EnsureCodingPlanGateRecoveryState()
				require.NoError(t, err)
				if mode == "epoch" {
					assert.Equal(t, 1, n)
				} else {
					assert.Zero(t, n)
				}
				n, err = RecoverCodingPlanGateSubscriptions(1)
				require.NoError(t, err)
				require.Equal(t, 1, n)
				assertCodingPlanGateUsage(t, sid, 20, 20, 0)
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "over", 11))
				assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "remaining", 10))
				require.NoError(t, err)
				assertCodingPlanGateUsage(t, sid, 30, 30, 1)
			}
		})
	}
}

type gateLostReplyConn struct {
	net.Conn
	replies *atomic.Int32
}

func (c gateLostReplyConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if bytes.Contains(b[:n], []byte("OK_ADDED")) && c.replies.Add(1) == 1 {
		return 0, io.EOF
	}
	return n, err
}

func TestCodingPlanGateAdmissionLostReply(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run("rollback="+strconv.FormatBool(rollback), func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
				s.CodingTeamSeats, s.CodingSeatConcurrencyLimit, s.CodingRPMLimit = 1, 1, 1
				if rollback {
					s.AmountTotal = 4
				}
			}).sub
			seat, req := codingGateSeat(t, sub, "reply", 1)
			ctx, client := t.Context(), common.RDB
			replies := new(atomic.Int32)
			opts := *client.Options()
			dial := opts.Dialer
			opts.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dial(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return gateLostReplyConn{conn, replies}, nil
			}
			retry := redis.NewClient(&opts)
			common.RDB = retry
			defer func() { common.RDB = client; assert.NoError(t, retry.Close()) }()
			_, err := PreConsumeCodingPlanSubscription(req)
			require.EqualValues(t, 2, replies.Load())
			want := int64(5)
			count := 1
			if rollback {
				assertCodingGateError(t, err, codingplan.CodeMonthlyQuotaExhausted, 403)
				want, count = 0, 0
			} else {
				require.NoError(t, err)
				_, err = PreConsumeCodingPlanSubscription(req)
				require.NoError(t, err)
			}
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			assert.Equal(t, want, sub.AmountUsed)
			assertCodingPlanGateUsage(t, sub.Id, want, want, count)
			assert.Zero(t, client.Exists(ctx, codingPlanInflightQuotaKey(sub.Id), codingPlanInflightExpireKey(sub.Id)).Val())
			for _, key := range append(codingPlanConcurrencyKeys(sub.Id, seat.Id), codingPlanRPMKey(sub.Id)) {
				assert.EqualValues(t, count, client.ZCard(ctx, key).Val())
			}
			require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
		})
	}
}

func TestCodingPlanGatePendingIncrease(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&Channel{})) })
			for _, mode := range []string{"settle", "task", "ack", "out-of-order"} {
				t.Run(mode, func(t *testing.T) {
					sub := seedCodingPlanMatrixAdmission(t, db).sub
					sid, ctx := sub.Id, t.Context()
					require.NoError(t, db.Model(&sub).UpdateColumn("coding_window_5h_quota", 30).Error)
					_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, mode, 5))
					require.NoError(t, err)
					if mode == "out-of-order" {
						require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", mode).UpdateColumn("reserved_at", GetDBTimestamp()-180).Error)
						require.NoError(t, RebuildCodingPlanGateState(sid))
						_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "other-bucket", 2))
						require.NoError(t, err)
					}
					var task *Task
					if mode == "task" {
						require.NoError(t, SettleCodingPlanReservation(mode, 0))
						task = seedCodingPlanRefundTask(t, sub, mode, 5)
					}
					var owner string
					const hook = "coding_gate_lost_ack"
					if mode == "ack" {
						require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
							if tx.Statement.Table == db.NamingStrategy.TableName("CodingPlanGateCompensation") {
								tx.AddError(errors.New("ack failed"))
							}
						}))
					} else {
						owner, err = holdCodingPlanGate(sid)
						require.NoError(t, err)
					}
					if task != nil {
						delta, err := task.SettleQuota(ctx, 30)
						require.NoError(t, err)
						require.Equal(t, 25, delta)
					} else {
						require.NoError(t, SettleCodingPlanReservation(mode, 25))
					}
					if mode == "ack" {
						require.NoError(t, db.Callback().Update().Remove(hook))
					}
					var event CodingPlanGateCompensation
					require.NoError(t, pendingCodingWindowEvents(db, sid).First(&event).Error)
					require.Empty(t, event.CreditMember)
					require.EqualValues(t, 30, event.WindowSum)
					if mode == "task" {
						assert.Equal(t, gateSyncWindow, event.Kind)
					} else {
						assert.Equal(t, gateReleaseAll, event.Kind)
					}
					next := admissionRequest(sub, mode+"-next", 20)
					switch mode {
					case "out-of-order":
						require.NoError(t, RefundCodingPlanSubscription("other-bucket"))
						unholdCodingPlanGate(sid, owner)
						var later CodingPlanGateCompensation
						require.NoError(t, pendingCodingWindowEvents(db, sid).Where("window_rev > ?", event.WindowRev).First(&later).Error)
						require.NotEqual(t, event.WindowBucket, later.WindowBucket)
						require.NoError(t, ApplyCodingPlanGateCompensations([]string{later.EventKey}))
						assertCodingPlanGateUsage(t, sid, 5, 5, 1)
					case "ack":
						assertCodingPlanGateUsage(t, sid, 30, 30, 0)
						require.Zero(t, event.Attempts)
						require.NoError(t, db.Model(&event).Updates(map[string]any{"attempts": 1, "claim_until": common.GetTimestamp() + 60}).Error)
						_, err = PreConsumeCodingPlanSubscription(next)
						assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
						require.NoError(t, db.Model(&event).UpdateColumn("claim_until", 0).Error)
					default:
						assert.Contains(t, event.LastError, "REBUILDING")
						_, err = PreConsumeCodingPlanSubscription(next)
						assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
						require.NoError(t, db.First(&event, event.Id).Error)
						assert.Zero(t, event.ResolvedAt)
						assert.Equal(t, 2, event.Attempts)
						assert.Positive(t, event.NextRetryAt)
						leases := 1
						if task != nil {
							leases = 0
						}
						assertCodingPlanGateUsage(t, sid, 5, 5, leases)
						unholdCodingPlanGate(sid, owner)
					}
					_, err = PreConsumeCodingPlanSubscription(next)
					assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
					require.NoError(t, db.First(&event, event.Id).Error)
					assert.Positive(t, event.ResolvedAt)
					require.NoError(t, event.apply())
					require.NoError(t, db.First(&sub, sid).Error)
					assert.EqualValues(t, 30, sub.AmountUsed)
					assertCodingPlanGateUsage(t, sid, 30, 30, 0)
					var count int64
					require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", next.RequestId).Count(&count).Error)
					assert.Zero(t, count)
					require.NoError(t, db.Model(&sub).UpdateColumn("coding_window_5h_quota", 32).Error)
					next.Amount = 2
					_, err = PreConsumeCodingPlanSubscription(next)
					require.NoError(t, err)
					require.NoError(t, event.apply())
					assertCodingPlanGateUsage(t, sid, 32, 32, 1)
					require.NoError(t, ReconcileCodingPlanLedger(sid))
				})
			}
		})
	}
}

func TestCodingPlanGateTerminalLease(t *testing.T) {
	for _, mode := range []string{"settle", "refund", "hold"} {
		t.Run(mode, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
				s.CodingConcurrencyLimit, s.CodingTeamSeats, s.CodingSeatConcurrencyLimit = 1, 1, 1
			}).sub
			seat, req := codingGateSeat(t, sub, mode, 1)
			sid, ctx, client := sub.Id, t.Context(), common.RDB
			_, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			var owner string
			if mode == "hold" {
				owner, err = holdCodingPlanGate(sid)
				require.NoError(t, err)
			}
			seedGateMissingCounter(t, sid)
			want := int64(8)
			if mode == "refund" {
				require.NoError(t, RefundCodingPlanSubscription(mode))
				want = 0
			} else {
				require.NoError(t, SettleCodingPlanReservation(mode, 3))
			}
			var event CodingPlanGateCompensation
			require.NoError(t, pendingCodingWindowEvents(DB, sid).First(&event).Error)
			require.Equal(t, gateReleaseAll, event.Kind)
			assert.Positive(t, event.NextRetryAt)
			keys := codingPlanConcurrencyKeys(sid, seat.Id)
			if mode == "hold" {
				assert.Contains(t, event.LastError, "REBUILDING")
				for _, key := range keys {
					assert.NoError(t, client.ZScore(ctx, key, codingGateMember(mode)).Err())
				}
				unholdCodingPlanGate(sid, owner)
				require.ErrorIs(t, ApplyCodingPlanGateCompensations([]string{event.EventKey}), errCodingPlanWindowCounterMissing)
				require.NoError(t, DB.First(&event, event.Id).Error)
			}
			assert.Equal(t, "COUNTER_MISSING", event.LastError)
			assert.Zero(t, event.ResolvedAt)
			for _, key := range keys {
				assert.ErrorIs(t, client.ZScore(ctx, key, codingGateMember(mode)).Err(), redis.Nil)
			}
			_, err = GetCodingPlanGateUsage(sid, 0, 0)
			require.ErrorContains(t, err, "COUNTER_MISSING")
			// 仅恢复计数器，未重建、未补偿时已经不占并发。
			require.NoError(t, client.Set(ctx, codingPlanWindowLongUsedKey(sid), req.Amount, time.Hour).Err())
			assertCodingPlanGateUsage(t, sid, req.Amount, req.Amount, 0)
			if mode == "refund" {
				require.NoError(t, client.Del(ctx, codingPlanWindowLongUsedKey(sid)).Err())
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "damaged", 1))
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
				n, err := RecoverCodingPlanGateSubscriptions(1)
				require.NoError(t, err)
				require.Equal(t, 1, n)
			} else {
				require.NoError(t, RebuildCodingPlanGateState(sid))
			}
			assertCodingPlanGateUsage(t, sid, want, want, 0)
			req.RequestId = "next"
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, DB.First(&event, event.Id).Error)
			assert.Positive(t, event.ResolvedAt)
			require.NoError(t, event.apply())
			assertCodingPlanGateUsage(t, sid, want+5, want+5, 1)
			for _, key := range keys {
				assert.Equal(t, []string{codingGateMember(req.RequestId)}, client.ZRange(ctx, key, 0, -1).Val())
			}
		})
	}
}

func TestCodingPlanGateAttemptIsolation(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingRPMLimit = 1 }).sub
	req := admissionRequest(sub, "retry", 7)
	sid, ctx, client := sub.Id, t.Context(), common.RDB
	member := codingGateMember(req.RequestId)
	state, err := sub.admissionState(DB, codingPlanAdmissionLease{})
	require.NoError(t, err)
	held, err := state.acquireCodingPlanAdmission(DB, &sub, codingPlanAdmissionLease{}, member, req.RequestId, req.Amount, state.Now)
	require.NoError(t, err)
	require.True(t, held)
	credit, err := client.HGet(ctx, codingPlanInflightQuotaKey(sid), member).Result()
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	assert.Equal(t, credit, client.HGet(ctx, codingPlanInflightQuotaKey(sid), member).Val())
	assertCodingPlanGateUsage(t, sid, 7, 7, 1)
	assert.EqualValues(t, 1, client.ZCard(ctx, codingPlanRPMKey(sid)).Val())
	releaseCodingPlanFailedAdmission(sid, 0, req.RequestId)
	assertCodingPlanGateUsage(t, sid, 0, 0, 0)
}

func TestCodingPlanGateEpochOverlap(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "live", 12))
	require.NoError(t, err)
	ctx, client := t.Context(), common.RDB
	require.NoError(t, client.FlushDB(ctx).Err())
	var expired atomic.Bool
	var successor string
	client.AddHook(gateCommandHook(func(cmd redis.Cmder) {
		if cmd.Name() != "evalsha" || cmd.Args()[1] != codingGatePublishReadyScript.Hash() || !expired.CompareAndSwap(false, true) {
			return
		}
		require.NoError(t, client.Del(ctx, codingGateBootstrapKey).Err())
		n, err := EnsureCodingPlanGateRecoveryState()
		require.NoError(t, err)
		require.Equal(t, 1, n)
		successor = client.Get(ctx, codingPlanGateReadyKey()).Val()
	}))
	_, err = EnsureCodingPlanGateRecoveryState()
	require.ErrorContains(t, err, "bootstrap lock lost")
	require.Len(t, successor, 32)
	assert.Equal(t, successor, client.Get(ctx, codingPlanGateReadyKey()).Val())
	var epoch CodingPlanGateEpoch
	require.NoError(t, DB.First(&epoch, 1).Error)
	assert.Equal(t, successor, epoch.Epoch)
	n, err := RecoverCodingPlanGateSubscriptions(1)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	assertCodingPlanGateUsage(t, sub.Id, 12, 12, 1)
}

func TestCodingPlanSeatEnableCapRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).Updates(map[string]any{"coding_team_seats": 3, "coding_concurrency_limit": 8}).Error)
			seat, req := codingGateSeat(t, sub, "api", 0)
			ctx, client := t.Context(), common.RDB
			key := codingPlanSeatConcurrencyKey(sub.Id, seat.Id)
			var members []string
			for _, id := range []string{"old1", "old2", "old3"} {
				req.RequestId = id
				res, err := PreConsumeCodingPlanSubscription(req)
				require.NoError(t, err)
				require.False(t, res.CodingSeatConcurrencyLease)
				members = append(members, codingGateMember(id))
			}
			require.Zero(t, client.Exists(ctx, key).Val())
			setCap := func(n int) *CodingPlanSeatView {
				view, err := UpdateCodingPlanSeat(sub.UserId, sub.Id, seat.Id, CodingPlanSeatPatch{ConcurrencyLimit: &n})
				require.NoError(t, err)
				return view
			}
			req.RequestId = "new"
			blocked := func() {
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.True(t, sub.CodingGateRecovery)
				_, err := PreConsumeCodingPlanSubscription(req)
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			}
			assert.False(t, setCap(1).ConcurrencyAvailable)
			blocked()
			require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "wrong", 0).Err())
			_, err := RecoverCodingPlanGateSubscriptions(1)
			require.Error(t, err)
			require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "1", 0).Err())
			blocked()
			// Publish an old snapshot, then change the cap, lose the seat key or lose Redis before clearing SQL.
			for _, fault := range []string{"edit", "seat", "redis"} {
				owner, err := holdCodingPlanGate(sub.Id)
				require.NoError(t, err)
				g, err := readCodingGateSnapshot(ctx, sub.Id)
				require.NoError(t, err)
				g.recoveryEpoch = "1"
				require.NoError(t, g.rebuildLocked(ctx, owner))
				switch fault {
				case "edit":
					setCap(2)
				case "seat":
					require.NoError(t, client.Del(ctx, key).Err())
				case "redis":
					require.NoError(t, client.FlushDB(ctx).Err())
				}
				done, err := g.finishCodingPlanGateRecovery(t.Context(), owner)
				require.Error(t, err)
				require.False(t, done)
				unholdCodingPlanGate(sub.Id, owner)
				blocked()
			}
			_, err = EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			n, err := RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			assertCodingPlanGateUsage(t, sub.Id, 15, 15, 3)
			for _, k := range []string{codingPlanConcurrencyKey(sub.Id), key} {
				assert.ElementsMatch(t, members, client.ZRange(ctx, k, 0, -1).Val())
			}
			for _, id := range []string{"old1", "old2"} {
				_, err = PreConsumeCodingPlanSubscription(req)
				assertCodingGateError(t, err, codingplan.CodeSeatConcurrencyExhausted, 429)
				require.NoError(t, RefundCodingPlanSubscription(id))
			}
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			assert.EqualValues(t, 2, client.ZCard(ctx, key).Val())
			for _, limit := range []int{1, 2, 0} {
				assert.True(t, setCap(limit).ConcurrencyAvailable)
			}
			setCap(1)
			setCap(0)
			blocked()
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			assert.Zero(t, client.ZCard(ctx, key).Val())
			assertCodingPlanGateUsage(t, sub.Id, 10, 10, 2)
			other, _ := codingGateSeat(t, sub, "other", 6)
			_, err = UpdateCodingPlanConcurrency(sub.Id, 8, 3)
			require.NoError(t, err)
			view, err := UpdateCodingPlanSeat(sub.UserId, sub.Id, other.Id, CodingPlanSeatPatch{Name: common.GetPointer("renamed"), Note: common.GetPointer("note")})
			require.NoError(t, err)
			assert.Equal(t, 6, view.ConcurrencyLimit)
			assert.Equal(t, 3, view.EffectiveConcurrencyLimit)
			list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
			require.NoError(t, err)
			require.Len(t, list.Seats, 2)
			assert.Equal(t, 3, list.Seats[1].EffectiveConcurrencyLimit)
			assert.True(t, list.ConcurrencyAvailable)
			_, err = UpdateCodingPlanSeat(sub.UserId, sub.Id, other.Id, CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(6)})
			require.ErrorContains(t, err, "cannot exceed")
			_, err = CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "bad", Kind: "project", ConcurrencyLimit: 4})
			require.ErrorContains(t, err, "cannot exceed")
		})
	}
}

func TestCodingPlanGateIntentMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&Channel{})) })
			for _, mode := range []string{"sync", "submit", "cas", "mark"} {
				t.Run(mode, func(t *testing.T) {
					sub := seedCodingPlanMatrixAdmission(t, db).sub
					sub.CodingConcurrencyLimit, sub.CodingWindow5hQuota, sub.CodingTeamSeats = 4, 30, 1
					require.NoError(t, db.Save(&sub).Error)
					seat, a := codingGateSeat(t, sub, mode, 4)
					require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Updates(map[string]any{"budget_mode": CodingSeatBudgetEnforced, "budget_quota": 30}).Error)
					_, err := PreConsumeCodingPlanSubscription(a)
					require.NoError(t, err)
					b := a
					b.RequestId, b.Amount = mode+"-free", 0
					_, err = AdmitFreeCodingPlanRequest(b)
					require.NoError(t, err)
					next := a
					next.RequestId, next.Amount = mode+"-next", 20
					task := Task{TaskID: mode, UserId: sub.UserId, Quota: 30, Status: TaskStatusInProgress, PrivateData: TaskPrivateData{
						BillingSource: "subscription", SubscriptionId: sub.Id, CodingTokenId: a.TokenId, CodingSeatId: seat.Id, Execution: &TaskExecutionSnapshot{RequestID: a.RequestId},
					}}
					if mode == "cas" || mode == "mark" {
						task.Quota = 5
						require.NoError(t, task.Insert())
						require.NoError(t, SettleCodingPlanReservation(mode, 0))
					}
					const hook = "intent_publication"
					locked, release, reader := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
					var armed atomic.Bool
					armed.Store(true)
					require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
						if _, ok := tx.Statement.Dest.(*UserSubscription); ok && !tx.DryRun && !armed.Load() {
							select {
							case reader <- struct{}{}:
							default:
							}
						}
					}))
					require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook+"_locked", func(tx *gorm.DB) {
						if _, ok := tx.Statement.Dest.(*UserSubscription); ok && !tx.DryRun && armed.CompareAndSwap(true, false) {
							close(locked)
							<-release
						}
					}))
					failure := errors.New("funds rollback")
					if mode == "sync" {
						require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
							if e, ok := tx.Statement.Dest.(*CodingPlanUsageEvent); ok && e.EventType == "settle" {
								tx.AddError(failure)
							}
						}))
					}
					writer := make(chan error, 1)
					go func() {
						switch mode {
						case "sync":
							_, err := publishCodingSettlementIntent(mode, 25)
							writer <- err
						case "submit":
							writer <- task.Insert()
						case "mark":
							writer <- MarkTaskPendingSettlement(&task, 30)
						case "cas":
							task.Status, task.BillingSettlePending, task.BillingPendingTarget = TaskStatusSuccess, true, 30
							won, err := task.UpdateWithStatus(TaskStatusInProgress)
							assert.True(t, won)
							writer <- err
						}
					}()
					select {
					case <-locked:
					case err := <-writer:
						t.Fatalf("writer finished without locking subscription: %v", err)
					case <-time.After(5 * time.Second):
						t.Fatal("writer did not acquire lock")
					}
					admission := make(chan error, 1)
					go func() { _, err := PreConsumeCodingPlanSubscription(next); admission <- err }()
					if dialect != "sqlite" {
						select {
						case <-reader:
						case <-time.After(5 * time.Second):
							t.Error("reader never attempted subscription lock")
						}
					}
					close(release)
					err = <-writer
					admitErr := <-admission
					require.NoError(t, db.Callback().Query().Remove(hook))
					require.NoError(t, db.Callback().Query().Remove(hook+"_locked"))
					require.NoError(t, err)
					assertCodingGateError(t, admitErr, codingplan.CodeGateUnavailable, 503)
					assertCodingGateError(t, AdjustCodingPlanWindowUsage(b.RequestId, 20), codingplan.CodeGateUnavailable, 503)
					if mode == "sync" {
						err = SettleCodingPlanReservation(mode, 25)
						require.NoError(t, db.Callback().Create().Remove(hook))
						require.ErrorIs(t, err, failure)
						_, err = PreConsumeCodingPlanSubscription(next)
						assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
					}
					active := 2
					if mode == "cas" || mode == "mark" {
						active = 1
					}
					assertCodingPlanGateUsage(t, sub.Id, 5, 5, active)
					if mode == "sync" || mode == "submit" {
						require.NoError(t, RetryPendingCodingPlanSettlements(50))
						require.NoError(t, SettleCodingPlanReservation(mode, 25))
					} else {
						delta, err := task.SettleQuota(t.Context(), 30)
						require.NoError(t, err)
						assert.Equal(t, 25, delta)
						delta, err = task.SettleQuota(t.Context(), 30)
						require.NoError(t, err)
						assert.Zero(t, delta)
					}
					_, err = PreConsumeCodingPlanSubscription(next)
					assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
					assertCodingPlanGateUsage(t, sub.Id, 30, 30, 1)
					report, err := BuildCodingPlanLedgerReport(sub.Id)
					require.NoError(t, err)
					require.True(t, report.Ok, report.Issues)
					assert.EqualValues(t, 30, report.AmountUsed)
					assert.EqualValues(t, 30, report.Seats[0].ProjectionSettled)
				})
			}
			t.Run("decreases", func(t *testing.T) {
				sub := seedCodingPlanMatrixAdmission(t, db).sub
				a := admissionRequest(sub, "decrease", 5)
				_, err := PreConsumeCodingPlanSubscription(a)
				require.NoError(t, err)
				task := Task{TaskID: "decrease", UserId: sub.UserId, Quota: 4, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: sub.Id, CodingTokenId: a.TokenId, Execution: &TaskExecutionSnapshot{RequestID: a.RequestId}}}
				require.NoError(t, task.Insert())
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "second", 1))
				require.NoError(t, err)
				require.NoError(t, SettleCodingPlanReservation(a.RequestId, -1))
				require.NoError(t, MarkTaskPendingSettlement(&task, 2))
				require.NoError(t, AdjustCodingPlanWindowUsage("second", 2))
				require.NoError(t, task.RefundFunding(t.Context()))
				assertCodingPlanGateUsage(t, sub.Id, 3, 3, 1)
				require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
			})
		})
	}
}

func TestCodingPlanGateUncertainMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			sub.CodingTeamSeats, sub.CodingConcurrencyLimit = 1, 1
			require.NoError(t, db.Save(&sub).Error)
			seat, req := codingGateSeat(t, sub, "uncertain", 1)
			require.NoError(t, db.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Updates(map[string]any{"budget_mode": CodingSeatBudgetEnforced, "budget_quota": 12}).Error)
			other := sub
			other.Id = 0
			require.NoError(t, db.Create(&other).Error)
			var total int64
			for _, actual := range []int64{0, 2, 5, 9} {
				req.RequestId = "manual-" + strconv.FormatInt(actual, 10)
				_, err := PreConsumeCodingPlanSubscription(req)
				require.NoError(t, err)
				page, err := ListCodingPlanUncertainReservations(sub.Id, 0, 1)
				require.NoError(t, err)
				require.Empty(t, page.Items)
				require.NoError(t, BeginCodingPlanExecution(req.RequestId))
				require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", req.RequestId).UpdateColumn("updated_at", common.GetTimestamp()-10000).Error)
				n, err := SweepStaleCodingPlanReservations(0, 10)
				require.NoError(t, err)
				require.Zero(t, n)
				page, err = ListCodingPlanUncertainReservations(sub.Id, 0, 1)
				require.NoError(t, err)
				require.Len(t, page.Items, 1)
				row := page.Items[0]
				assert.Equal(t, req.RequestId, row.RequestId)
				assert.Equal(t, req.TokenId, row.TokenId)
				assert.Equal(t, codingExecutionUncertain, row.ExecutionState)
				assert.Equal(t, seat.Id, row.SeatId)
				for _, arg := range [][2]int{{sub.Id, row.Id}, {other.Id, 0}} {
					page, err = ListCodingPlanUncertainReservations(arg[0], arg[1], 1)
					require.NoError(t, err)
					assert.Empty(t, page.Items)
				}
				resolve := func(sid, revision int) (CodingUncertainSettlement, error) {
					return CodingPlanAudit(nil).ResolveUncertainCodingPlanReservation(sid, req.RequestId, actual, revision, "verified", "provider receipt")
				}
				_, err = resolve(other.Id, row.Revision)
				require.ErrorIs(t, err, ErrCodingUncertainConflict)
				_, err = resolve(sub.Id, row.Revision-1)
				require.ErrorIs(t, err, ErrCodingUncertainConflict)
				if actual == 0 {
					for _, flag := range []bool{true, false} {
						require.NoError(t, db.Model(&CodingPlanReservation{}).Where("id = ?", row.Id).UpdateColumn("settlement_pending", flag).Error)
						if flag {
							_, err = resolve(sub.Id, row.Revision)
							require.ErrorIs(t, err, ErrCodingUncertainConflict)
						}
					}
					const hook = "fail_manual_audit"
					require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
						if _, ok := tx.Statement.Dest.(*AuditOutbox); ok {
							tx.AddError(errors.New("audit unavailable"))
						}
					}))
					_, err = resolve(sub.Id, row.Revision)
					require.NoError(t, db.Callback().Create().Remove(hook))
					require.ErrorContains(t, err, "audit unavailable")
					assertCodingPlanGateUsage(t, sub.Id, 5, 5, 1)
					require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
				}
				res, err := resolve(sub.Id, row.Revision)
				require.NoError(t, err)
				assert.Equal(t, row.Revision+1, res.Revision)
				assert.Equal(t, actual-5, res.Delta)
				_, err = resolve(sub.Id, row.Revision)
				require.ErrorIs(t, err, ErrCodingUncertainConflict)
				require.NoError(t, SettleCodingPlanReservation(req.RequestId, 55))
				var final CodingPlanReservation
				require.NoError(t, db.First(&final, row.Id).Error)
				assert.Equal(t, actual, final.SettledQuota)
				assert.Equal(t, CodingReservationStatusSettled, final.Status)
				assert.Empty(t, final.ExecutionState)
				assert.Positive(t, final.SettledAt)
				total += actual
				report, err := BuildCodingPlanLedgerReport(sub.Id)
				require.NoError(t, err)
				require.True(t, report.Ok, report.Issues)
				assert.Equal(t, total, report.AmountUsed)
				assert.Equal(t, total, report.Seats[0].ProjectionSettled)
				assert.Zero(t, report.Seats[0].ProjectionReserved)
				assertCodingPlanGateUsage(t, sub.Id, total, total, 0)
			}

			other.CodingTeamSeats, other.CodingConcurrencyLimit = 0, 4
			require.NoError(t, db.Save(&other).Error)
			for _, id := range []string{"race", "linked", "heartbeat"} {
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(other, id, 5))
				require.NoError(t, err)
				require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", id).UpdateColumn("execution_state", codingExecutionUncertain).Error)
			}
			page, err := ListCodingPlanUncertainReservations(other.Id, 0, 2)
			require.NoError(t, err)
			require.Len(t, page.Items, 2)
			assert.Equal(t, page.Items[1].Id, page.NextCursor)
			seedCodingPlanRefundTask(t, other, "linked", 5)
			require.NoError(t, TouchCodingPlanReservation("heartbeat"))
			for _, id := range []string{"linked", "heartbeat"} {
				_, err := CodingPlanAudit(nil).ResolveUncertainCodingPlanReservation(other.Id, id, 0, 1, "verified", "receipt")
				assert.ErrorIs(t, err, ErrCodingUncertainConflict)
			}
			manual, late := make(chan error, 1), make(chan error, 1)
			start := make(chan struct{})
			go func() {
				<-start
				_, err := CodingPlanAudit(nil).ResolveUncertainCodingPlanReservation(other.Id, "race", 2, 1, "verified", "receipt")
				manual <- err
			}()
			go func() { <-start; late <- SettleCodingPlanReservation("race", 3) }()
			close(start)
			err = <-manual
			require.NoError(t, <-late)
			want := int64(2)
			if err != nil {
				require.ErrorIs(t, err, ErrCodingUncertainConflict)
				want = 8
			}
			report, err := BuildCodingPlanLedgerReport(other.Id)
			require.NoError(t, err)
			require.True(t, report.Ok, report.Issues)
			assert.Equal(t, want+10, report.AmountUsed)
			assert.EqualValues(t, 4, report.EventCount)
			assertCodingPlanGateUsage(t, other.Id, want+10, want+10, 2)
		})
	}
}

func TestCodingPlanGateAdjustmentLostReplyMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			sub.CodingTeamSeats, sub.CodingSeatConcurrencyLimit, sub.CodingRPMLimit = 2, 1, 100
			require.NoError(t, db.Save(&sub).Error)
			seat, req := codingGateSeat(t, sub, "adjust", 1)
			ctx, client := t.Context(), common.RDB
			for _, initial := range []int64{0, 5} {
				for _, mode := range []string{"commit", "rollback", "lost-commit", "no-retry"} {
					t.Run(mode+strconv.FormatInt(initial, 10), func(t *testing.T) {
						req.Amount, req.RequestId = initial, mode+strconv.FormatInt(initial, 10)
						var err error
						if initial == 0 {
							_, err = AdmitFreeCodingPlanRequest(req)
						} else {
							_, err = PreConsumeCodingPlanSubscription(req)
						}
						require.NoError(t, err)
						replies := new(atomic.Int32)
						opts := *client.Options()
						dial := opts.Dialer
						opts.MaxRetries = 2
						if mode == "no-retry" {
							opts.MaxRetries = -1
						}
						opts.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
							conn, err := dial(ctx, network, addr)
							if err != nil {
								return nil, err
							}
							return gateLostReplyConn{conn, replies}, nil
						}
						retry := redis.NewClient(&opts)
						defer func() { common.RDB = client; assert.NoError(t, retry.Close()) }()
						common.RDB = retry
						const hook = "lose_adjust_ack"
						injected := errors.New("adjust write interrupted")
						if mode == "rollback" || mode == "lost-commit" {
							require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
								if e, ok := tx.Statement.Dest.(*CodingPlanGateCompensation); ok && e.Kind == gateSyncWindow {
									if mode == "lost-commit" {
										require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
									}
									tx.AddError(injected)
								}
							}))
						}
						err = AdjustCodingPlanWindowUsage(req.RequestId, 10)
						if mode == "rollback" || mode == "lost-commit" {
							require.NoError(t, db.Callback().Create().Remove(hook))
							require.ErrorIs(t, err, injected)
						} else if mode == "no-retry" {
							require.Error(t, err)
						} else {
							require.NoError(t, err)
						}
						if mode == "no-retry" {
							require.EqualValues(t, 1, replies.Load())
						} else {
							require.EqualValues(t, 2, replies.Load())
						}
						want := initial
						if mode == "commit" || mode == "lost-commit" {
							want += 10
						}
						require.NoError(t, db.First(&sub, sub.Id).Error)
						assert.Equal(t, want, sub.AmountUsed)
						assertCodingPlanGateUsage(t, sub.Id, want, want, 1)
						assert.Zero(t, client.Exists(ctx, codingPlanInflightQuotaKey(sub.Id), codingPlanInflightExpireKey(sub.Id)).Val())
						require.NoError(t, RebuildCodingPlanGateState(sub.Id))
						assertCodingPlanGateUsage(t, sub.Id, want, want, 1)
						for _, key := range append(codingPlanConcurrencyKeys(sub.Id, seat.Id), codingPlanRPMKey(sub.Id)) {
							assert.EqualValues(t, 1, client.ZCard(ctx, key).Val())
						}
						require.NoError(t, RefundCodingPlanSubscription(req.RequestId))
						require.NoError(t, releaseCodingPlanRPM(sub.Id, req.RequestId))
						assertCodingPlanGateUsage(t, sub.Id, 0, 0, 0)
					})
				}
			}
		})
	}
}

func TestCodingPlanGatePipelineTailMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			ctx := t.Context()
			g, err := readCodingGateSnapshot(ctx, sub.Id)
			require.NoError(t, err)
			owner, err := holdCodingPlanGate(sub.Id)
			require.NoError(t, err)
			defer unholdCodingPlanGate(sub.Id, owner)
			g.seats = make(map[int]int)
			totals := codingGateTotals{seats: map[int]int64{2982: 1}}
			require.NoError(t, common.RDB.ZAdd(ctx, codingPlanSeatConcurrencyKey(sub.Id, 2982), &redis.Z{Member: "live", Score: float64(g.now + 60000)}).Err())
			for _, n := range []int{2981, 2982, 2983, 2984, 5980, 5981, 5982, 5983} {
				for id := len(g.seats) + 1; id <= n; id++ {
					g.seats[id] = 1
				}
				v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
				match, err := v.checkGateTotals(ctx, &g, owner, &totals)
				require.NoError(t, err)
				require.True(t, match, "seats=%d", n)
				assert.LessOrEqual(t, v.MaxPipelineCommands, codingGatePipelineLimit)
				assert.Equal(t, n+19, v.Commands)
			}
			totals.seats[2982] = 0
			v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
			match, err := v.checkGateTotals(ctx, &g, owner, &totals)
			require.NoError(t, err)
			assert.False(t, match)
		})
	}
}
