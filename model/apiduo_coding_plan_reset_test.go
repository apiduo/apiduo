package model

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEffectiveCodingWindowSecondsSanitizesInvalidCombinations(t *testing.T) {
	cases := []struct {
		name                string
		short, long         int64
		wantShort, wantLong int64
	}{
		{"zeros default", 0, 0, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
		{"short zero only", 0, 86400, codingplan.DefaultWindowShortSeconds, 86400},
		{"long zero only", 600, 0, 600, codingplan.DefaultWindowLongSeconds},
		{"valid custom", 60, 86400, 60, 86400},
		{"short below minimum", 59, 86400, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
		{"long above maximum", 3600, codingplan.MaxWindowSeconds + 1, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
		{"inverted", 3600, 600, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
		{"equal", 3600, 3600, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
		{"negative", -10, 3600, codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			short, long := EffectiveCodingWindowSeconds(tc.short, tc.long)
			assert.Equal(t, tc.wantShort, short)
			assert.Equal(t, tc.wantLong, long)
		})
	}
}

func TestGrantCodingPlanResetsAddsCreditsToActiveCodingSubscription(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	updated, err := GrantCodingPlanResets(fx.sub.Id, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, updated.CodingResetTotal)
	assert.Zero(t, updated.CodingResetUsed)
	assert.Equal(t, 2, updated.CodingResetRemaining())

	updated, err = GrantCodingPlanResets(fx.sub.Id, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, updated.CodingResetTotal)

	_, err = GrantCodingPlanResets(fx.sub.Id, 0)
	require.ErrorContains(t, err, "Reset count must be between 1 and 100")
	_, err = GrantCodingPlanResets(fx.sub.Id, codingPlanMaxResetGrant+1)
	require.ErrorContains(t, err, "Reset count must be between 1 and 100")
	_, err = GrantCodingPlanResets(999999, 1)
	assertCodingGateError(t, err, codingplan.CodeSubscriptionMissing, 403)

	// 非 Coding 订阅（历史普通订阅）不能获赠重置次数。
	legacy := UserSubscription{
		UserId:      fx.sub.UserId,
		PlanId:      fx.sub.PlanId,
		AmountTotal: 10,
		StartTime:   GetDBTimestamp() - 60,
		EndTime:     GetDBTimestamp() + 3600,
		Status:      "active",
	}
	require.NoError(t, DB.Create(&legacy).Error)
	_, err = GrantCodingPlanResets(legacy.Id, 1)
	assertCodingGateError(t, err, codingplan.CodeSubscriptionMissing, 403)

	expired := fx.sub
	expired.Id = 0
	expired.EndTime = GetDBTimestamp() - 1
	require.NoError(t, DB.Create(&expired).Error)
	_, err = GrantCodingPlanResets(expired.Id, 1)
	assertCodingGateError(t, err, codingplan.CodeSubscriptionExpired, 403)
}

func TestApplyCodingPlanResetClearsWindowsAndConsumesOneCredit(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 4
		sub.CodingResetTotal = 1
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-before-reset", 20))
	require.NoError(t, err)

	// 占用确实存在。
	windowCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, windowCount)

	require.NoError(t, reserveCodingPlanWindows(fx.sub.Id, "orphan", 5, 100, 300, 0, 0))
	updated, err := ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowAllKeys(fx.sub.Id)...).Val())
	assert.Equal(t, time.Duration(-1), common.RDB.PTTL(t.Context(), codingPlanGateHoldKey(fx.sub.Id)+":generation").Val())
	require.NoError(t, err)
	assert.Equal(t, 1, updated.CodingResetUsed)
	assert.Equal(t, 1, updated.CodingWindowGeneration)
	assert.Zero(t, updated.CodingResetRemaining())
	assert.Positive(t, updated.CodingLastResetAt)

	// 两个窗口的 zset 与 hash 都已清空；并发租约不受影响；月额度不因子网重置回退。
	ctx := common.RDB.Context()
	shortCount, err := common.RDB.ZCard(ctx, codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, shortCount)
	longCount, err := common.RDB.ZCard(ctx, codingPlanWindowLongZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, longCount)
	shortHash, err := common.RDB.HLen(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, shortHash)
	longHash, err := common.RDB.HLen(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, longHash)
	leaseCount, err := common.RDB.ZCard(ctx, codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, leaseCount, "重置只清窗口占用，不释放执行中的并发租约")
	reloaded, err := GetActiveCodingUserSubscription(fx.sub.UserId)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	assert.EqualValues(t, 20, reloaded.AmountUsed, "重置不回退月额度")
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, usage.Window5hUsed)
	assert.Zero(t, usage.WindowWeekUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)

	// 执行中请求重置后结算不会报错（窗口调整对缺失成员返回 MISSING），并发租约随之释放。
	require.NoError(t, SettleCodingPlanReservation("req-before-reset", 0))
	leaseCount, err = common.RDB.ZCard(ctx, codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, leaseCount)

	// 次数用尽后拒绝，且不磨损已用计数。
	_, err = ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	assertCodingGateError(t, err, codingplan.CodeResetUnavailable, 403)

	// 他人不能重置该订阅。
	otherUserErrSub := fx.sub
	otherUserErrSub.Id = 0
	otherUserErrSub.UserId = 777
	require.NoError(t, DB.Create(&otherUserErrSub).Error)
	_, err = ApplyCodingPlanReset(501, otherUserErrSub.Id)
	assertCodingGateError(t, err, codingplan.CodeSubscriptionMissing, 403)
}

func TestApplyCodingPlanResetPreservesPendingWhenRedisClearFails(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 4
		sub.CodingResetTotal = 1
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-reset-fail", 20))
	require.NoError(t, err)

	originalRDB := common.RDB
	broken := redis.NewClient(&redis.Options{
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("forced redis failure")
		},
		MaxRetries: -1,
	})
	common.RDB = broken
	_, err = ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	common.RDB = originalRDB
	_ = broken.Close()
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)

	// 未拿到 hold，尚未消耗次数，窗口占用保持原样。
	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.Equal(t, 1, reloaded.CodingResetTotal)
	assert.Zero(t, reloaded.CodingResetUsed)
	assert.Zero(t, reloaded.CodingWindowGeneration)
	assert.Zero(t, reloaded.CodingLastResetAt)
	ctx := common.RDB.Context()
	shortCount, err := common.RDB.ZCard(ctx, codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, shortCount)

	// Redis 不可用（未启用）时不消耗次数，返回闸门不可用。
	previousEnabled := common.RedisEnabled
	common.RedisEnabled = false
	_, err = ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	common.RedisEnabled = previousEnabled
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.Zero(t, reloaded.CodingResetUsed)
	assert.Zero(t, reloaded.CodingWindowGeneration)

	apply := codingPlanClearWindowsApply
	t.Cleanup(func() { codingPlanClearWindowsApply = apply })
	codingPlanClearWindowsApply = func(context.Context, int, string, int) error { return errors.New("interrupted before clear") }
	_, err = ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.Equal(t, 1, reloaded.CodingResetUsed)
	assert.Equal(t, 1, reloaded.CodingWindowGeneration)
	assert.True(t, reloaded.CodingResetPending)
	assert.Positive(t, reloaded.CodingLastResetAt)
	assertCodingGateWindows(t, fx.sub.Id, map[string]string{"req-reset-fail": "20"})

	codingPlanClearWindowsApply = apply
	updated, err := ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, updated.CodingResetUsed)
	assert.Equal(t, 1, updated.CodingWindowGeneration)
	assert.False(t, updated.CodingResetPending)
	assert.Equal(t, reloaded.CodingLastResetAt, updated.CodingLastResetAt)
	assert.Zero(t, common.RDB.Exists(ctx, codingPlanWindowAllKeys(fx.sub.Id)...).Val())
}

func TestApplyCodingPlanResetUnknownResult(t *testing.T) {
	for _, stage := range []string{"lost reply", "DB acknowledgement"} {
		t.Run(stage, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingResetTotal = 2 }).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "unknown", 8))
			require.NoError(t, err)
			apply := codingPlanClearWindowsApply
			t.Cleanup(func() { codingPlanClearWindowsApply = apply })
			codingPlanClearWindowsApply = func(ctx context.Context, sid int, owner string, generation int) error {
				if err := apply(ctx, sid, owner, generation); err != nil {
					return err
				}
				if stage == "lost reply" {
					return errors.New("reply lost after EVAL")
				}
				const hook = "reset_ack_failure"
				require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
					tx.AddError(errors.New("cannot acknowledge reset"))
				}))
				return nil
			}
			_, err = ApplyCodingPlanReset(sub.UserId, sub.Id)
			if stage == "DB acknowledgement" {
				require.NoError(t, DB.Callback().Update().Remove("reset_ack_failure"))
			}
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			require.NoError(t, DB.First(&sub, sub.Id).Error)
			assert.True(t, sub.CodingResetPending)
			assert.Equal(t, 1, sub.CodingWindowGeneration)
			assert.Equal(t, 1, sub.CodingResetUsed)
			assert.Positive(t, sub.CodingLastResetAt)
			generationKey := codingPlanGateHoldKey(sub.Id) + ":generation"
			assert.Equal(t, "1", common.RDB.Get(t.Context(), generationKey).Val())
			assert.Equal(t, time.Duration(-1), common.RDB.PTTL(t.Context(), generationKey).Val())
			assert.Zero(t, common.RDB.Exists(t.Context(), codingPlanWindowAllKeys(sub.Id)...).Val())
			codingPlanClearWindowsApply = apply
			updated, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
			require.NoError(t, err)
			assert.False(t, updated.CodingResetPending)
			assert.Equal(t, 1, updated.CodingWindowGeneration)
			assert.Equal(t, 1, updated.CodingResetUsed)
			assert.Equal(t, sub.CodingLastResetAt, updated.CodingLastResetAt)
			assertCodingPlanGateUsage(t, sub.Id, 0, 0, 1)
		})
	}
}

func TestApplyCodingPlanResetRequiresHoldAndGeneration(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	sid, ctx := sub.Id, t.Context()
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "newer", 6))
	require.NoError(t, err)
	owner, err := holdCodingPlanGate(sid)
	require.NoError(t, err)
	hold := codingPlanGateHoldKey(sid)
	require.NoError(t, common.RDB.Set(ctx, hold+":generation", 2, 0).Err())
	require.ErrorContains(t, clearCodingPlanWindows(sid, "wrong", 3), "HOLD_LOST")
	assertCodingGateWindows(t, sid, map[string]string{"newer": "6"})
	require.ErrorContains(t, clearCodingPlanWindows(sid, owner, 1), "STALE_GENERATION")
	assertCodingGateWindows(t, sid, map[string]string{"newer": "6"})
	require.NoError(t, common.RDB.PExpire(ctx, hold, 0).Err())
	require.ErrorContains(t, clearCodingPlanWindows(sid, owner, 3), "HOLD_LOST")
	assertCodingGateWindows(t, sid, map[string]string{"newer": "6"})
	assert.Equal(t, "2", common.RDB.Get(ctx, hold+":generation").Val())
}

func TestPreConsumeCodingPlanFinishesInterruptedReset(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingResetTotal, s.CodingConcurrencyLimit = 1, 3
	}).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "old", 25))
	require.NoError(t, err)
	require.NoError(t, DB.Model(&sub).Updates(map[string]any{
		"coding_reset_pending": true, "coding_reset_used": 1, "coding_window_generation": 1, "coding_last_reset_at": common.GetTimestamp(),
	}).Error)
	req := admissionRequest(sub, "first-new", 10)
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(req)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "old", 25))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	n, err := CompletePendingCodingPlanResets(1)
	require.NoError(t, err)
	assert.Zero(t, n)
	unholdCodingPlanGate(sub.Id, owner)
	common.RedisEnabled = false
	_, err = PreConsumeCodingPlanSubscription(req)
	common.RedisEnabled = true
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	assertCodingGateWindows(t, sub.Id, map[string]string{"old": "25"})
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.False(t, sub.CodingResetPending)
	assert.Equal(t, 1, sub.CodingResetUsed)
	assert.Equal(t, 1, sub.CodingWindowGeneration)
	var current CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&current).Error)
	assert.Equal(t, 1, current.WindowGeneration)
	assertCodingGateWindows(t, sub.Id, map[string]string{"first-new": "10"})
	ok, err := FinishPendingCodingPlanReset(sub.Id)
	require.NoError(t, err)
	assert.False(t, ok)
	var old CodingPlanGateCompensation
	require.NoError(t, DB.Where("request_id = ? AND kind = ?", "old", gateSyncWindow).First(&old).Error)
	require.NoError(t, old.apply())
	assertCodingGateWindows(t, sub.Id, map[string]string{"first-new": "10"})
	require.NoError(t, AdjustCodingPlanWindowUsage("old", 2))
	assertCodingGateWindows(t, sub.Id, map[string]string{"first-new": "10"})
	require.NoError(t, SettleCodingPlanReservation("old", -3))
	assertCodingGateWindows(t, sub.Id, map[string]string{"first-new": "10"})
	require.NoError(t, RefundCodingPlanSubscription("old"))
	assert.EqualValues(t, 34, getSubscriptionResetSub(t, sub.Id).AmountUsed)
	require.NoError(t, seedCodingPlanRefundTask(t, sub, "old", 24).RefundFunding(t.Context()))
	assertCodingGateWindows(t, sub.Id, map[string]string{"first-new": "10"})
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 10, sub.AmountUsed)
}

func TestApplyCodingPlanResetConcurrent(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingResetTotal = 2 }).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "twice", 5))
	require.NoError(t, err)
	const hook = "reset_concurrent_preflight"
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*UserSubscription); ok && tx.Statement.RowsAffected == 1 {
			select {
			case <-start:
			default:
				ready <- struct{}{}
				<-start
			}
		}
	}))
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
			results <- err
		}()
	}
	<-ready
	<-ready
	close(start)
	first, second := <-results, <-results
	require.NoError(t, DB.Callback().Query().Remove(hook))
	require.NoError(t, first)
	require.NoError(t, second)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, 2, sub.CodingResetUsed)
	assert.Equal(t, 2, sub.CodingWindowGeneration)
	assert.False(t, sub.CodingResetPending)
	assert.Equal(t, "2", common.RDB.Get(t.Context(), codingPlanGateHoldKey(sub.Id)+":generation").Val())
	assertCodingPlanGateUsage(t, sub.Id, 0, 0, 1)
}

func TestApplyCodingPlanResetBlocksAdmissionAndSecondReset(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingResetTotal, s.CodingRPMLimit = 1, 2
	}).sub
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "old", 6))
	require.NoError(t, err)
	var r CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "old").First(&r).Error)
	apply := codingPlanClearWindowsApply
	t.Cleanup(func() { codingPlanClearWindowsApply = apply })
	held, release := make(chan struct{}), make(chan struct{})
	codingPlanClearWindowsApply = func(ctx context.Context, sid int, owner string, generation int) error {
		close(held)
		<-release
		return apply(ctx, sid, owner, generation)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ApplyCodingPlanReset(sub.UserId, sub.Id)
		done <- err
	}()
	<-held
	req := admissionRequest(sub, "during", 4)
	_, secondErr := ApplyCodingPlanReset(sub.UserId, sub.Id)
	_, admissionErr := PreConsumeCodingPlanSubscription(req)
	reserveErr := reserveCodingPlanWindows(sub.Id, "during", 4, 30, 100, 0, 0)
	adjustErr := adjustCodingPlanWindowsChecked(&sub, &r, 2)
	adjustAPI := AdjustCodingPlanWindowUsage("old", 2)
	close(release)
	require.NoError(t, <-done)
	assertCodingGateError(t, secondErr, codingplan.CodeGateUnavailable, 503)
	assertCodingGateError(t, admissionErr, codingplan.CodeGateUnavailable, 503)
	require.ErrorIs(t, reserveErr, errCodingGateRebuilding)
	require.ErrorIs(t, adjustErr, errCodingGateRebuilding)
	assertCodingGateError(t, adjustAPI, codingplan.CodeGateUnavailable, 503)
	for _, key := range []string{codingPlanRPMKey(sub.Id), codingPlanConcurrencyKey(sub.Id)} {
		assert.Equal(t, []string{codingGateMember("old")}, common.RDB.ZRange(t.Context(), key, 0, -1).Val())
	}
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	assertCodingGateWindows(t, sub.Id, map[string]string{"during": "4"})
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, 1, sub.CodingResetUsed)
	assert.Equal(t, 1, sub.CodingWindowGeneration)
	assert.False(t, sub.CodingResetPending)
	assert.EqualValues(t, 10, sub.AmountUsed)
}
