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

	updated, err := ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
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

func TestApplyCodingPlanResetRollsBackCreditWhenRedisClearFails(t *testing.T) {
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

	// 次数已回退，窗口占用保持原样。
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

	// 恢复后仍可成功重置，证明失败回滚未破坏后续使用。
	time.Sleep(1 * time.Millisecond)
	updated, err := ApplyCodingPlanReset(fx.sub.UserId, fx.sub.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, updated.CodingResetUsed)
	assert.Equal(t, 1, updated.CodingWindowGeneration)
}
