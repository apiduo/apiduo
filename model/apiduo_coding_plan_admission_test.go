package model

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useCodingAdmissionMiniRedis 把测试用 Redis 设为全局 Redis。
//
// 设置 TEST_REDIS_ADDR 时使用真实 Redis 服务器（每例开始与结束清空当前 DB），
// 否则启动 miniredis。Redis TIME 由所选后端提供。
func useCodingAdmissionMiniRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	if addr := strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")); addr != "" {
		options := &redis.Options{Addr: addr}
		if db := strings.TrimSpace(os.Getenv("TEST_REDIS_DB")); db != "" {
			if parsed, err := strconv.Atoi(db); err == nil {
				options.DB = parsed
			}
		}
		client := redis.NewClient(options)
		require.NoError(t, client.FlushDB(context.Background()).Err())
		common.RedisEnabled, common.RDB = true, client
		require.NoError(t, client.Set(t.Context(), codingPlanGateReadyKey(), "1", 0).Err())
		t.Logf("redis backend: real server %s (db %d)", addr, options.DB)
		t.Cleanup(func() {
			_ = client.FlushDB(context.Background()).Err()
			common.RedisEnabled, common.RDB = previousEnabled, previousRDB
			_ = client.Close()
		})
		return nil
	}
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled, common.RDB = true, client
	require.NoError(t, client.Set(t.Context(), codingPlanGateReadyKey(), "1", 0).Err())
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousRDB
		_ = client.Close()
	})
	return server
}

type codingAdmissionFixture struct {
	sub       UserSubscription
	plan      SubscriptionPlan
	retriever *miniredis.Miniredis
}

func seedCodingAdmissionFixture(t *testing.T, mutate func(*UserSubscription, *SubscriptionPlan)) codingAdmissionFixture {
	t.Helper()
	truncateTables(t)
	server := useCodingAdmissionMiniRedis(t)

	now := GetDBTimestamp()
	plan := SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    30,
		CodingWindowWeekQuota:  100,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	sub := UserSubscription{
		UserId:                 501,
		PlanId:                 0,
		AmountTotal:            120,
		StartTime:              now,
		EndTime:                now + 30*24*3600,
		Status:                 "active",
		CodingEnabled:          true,
		CodingProtocols:        plan.CodingProtocols,
		CodingModelPrefixes:    plan.CodingModelPrefixes,
		CodingWindow5hQuota:    30,
		CodingWindowWeekQuota:  100,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	if mutate != nil {
		mutate(&sub, &plan)
	}
	require.NoError(t, DB.Create(&plan).Error)
	sub.PlanId = plan.Id
	require.NoError(t, DB.Create(&sub).Error)
	return codingAdmissionFixture{sub: sub, plan: plan, retriever: server}
}

func admissionRequest(sub UserSubscription, requestId string, amount int64) CodingPlanAdmissionRequest {
	return CodingPlanAdmissionRequest{
		RequestId:      requestId,
		UserId:         sub.UserId,
		SubscriptionId: sub.Id,
		TokenId:        77,
		Amount:         amount,
	}
}

func assertCodingGateError(t *testing.T, err error, wantCode string, wantStatus int) {
	t.Helper()
	var gateErr *CodingPlanGateError
	require.True(t, errors.As(err, &gateErr), "expected CodingPlanGateError, got %v", err)
	assert.Equal(t, wantCode, gateErr.Code)
	assert.Equal(t, wantStatus, gateErr.Status)
	semantics, ok := codingplan.ErrorSemanticsOf(wantCode)
	require.True(t, ok, wantCode)
	assert.Equal(t, semantics.RetryAfterSeconds, gateErr.RetryAfter, "Retry-After 秒数必须与错误语义表一致")
}

func TestPreConsumeCodingPlanPersonalReset(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, plan *SubscriptionPlan) {
		plan.QuotaResetPeriod = SubscriptionResetDaily
		s.StartTime -= 2 * 86400
		s.NextResetTime = s.StartTime + 86400
		s.AmountUsed = s.AmountTotal
	})
	result, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "personal-reset", 10))
	require.NoError(t, err)
	assert.Zero(t, result.AmountUsedBefore)
	assert.EqualValues(t, 10, result.AmountUsedAfter)
	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.Greater(t, sub.NextResetTime, GetDBTimestamp())
}

func TestPreConsumeCodingPlanReservesConcurrencyWindowsAndMonthlyQuota(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	result, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-basic", 20))
	require.NoError(t, err)
	assert.Equal(t, fx.sub.Id, result.UserSubscriptionId)
	assert.EqualValues(t, 20, result.PreConsumed)
	assert.EqualValues(t, 120, result.AmountTotal)
	assert.EqualValues(t, 0, result.AmountUsedBefore)
	assert.EqualValues(t, 20, result.AmountUsedAfter)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed)

	var record SubscriptionPreConsumeRecord
	require.NoError(t, DB.Where("request_id = ?", "req-basic").First(&record).Error)
	assert.Equal(t, "consumed", record.Status)
	assert.EqualValues(t, 20, record.PreConsumed)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-basic").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusReserved, reservation.Status)
	assert.EqualValues(t, 20, reservation.ReservedQuota)
	assert.Equal(t, 77, reservation.TokenId)

	// Redis：两个窗口各占 20，并发租约占 1 个槽位。
	fiveHour, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-basic")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 20, fiveHour)
	week, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowLongQuotaKey(fx.sub.Id), codingGateMember("req-basic")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 20, week)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, leaseCount)
}

func TestPreConsumeCodingPlanRejectsFiveHourWindowExceeded(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 30
		sub.CodingWindowWeekQuota = 100
		sub.CodingConcurrencyLimit = 4
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-5h-1", 20))
	require.NoError(t, err)

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-5h-2", 15))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed, "5h 窗口超限时不得预扣月额度")

	var recordCount int64
	require.NoError(t, DB.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", "req-5h-2").Count(&recordCount).Error)
	assert.Zero(t, recordCount)

	// 失败请求必须释放并发租约；窗口里只剩第一条。并发上限 4 里占用的应是 1。
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, leaseCount)
	windowCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, windowCount)
}

func TestPreConsumeCodingPlanRejectsWeekWindowExceeded(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 30
		sub.CodingConcurrencyLimit = 4
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-week-1", 20))
	require.NoError(t, err)

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-week-2", 15))
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed)
}

func TestPreConsumeCodingPlanRejectsConcurrencyExceededAndReleasesOnSettle(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 200
		sub.CodingConcurrencyLimit = 1
	})

	first, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-conc-1", 10))
	require.NoError(t, err)
	require.NotNil(t, first)

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-conc-2", 10))
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)

	// 并发超限的请求既不能留窗口占用，也不能扣月额度。
	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 10, reloaded.AmountUsed)
	windowCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, windowCount)

	// 第一条结算后释放并发租约，新请求可以进入。
	require.NoError(t, SettleCodingPlanReservation("req-conc-1", 0))
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-conc-3", 10))
	require.NoError(t, err)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-conc-1").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusSettled, reservation.Status)
	assert.EqualValues(t, 10, reservation.SettledQuota)
}

func TestPreConsumeCodingPlanRejectsMonthlyQuotaExhausted(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.AmountTotal = 10
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 200
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-month-1", 20))
	assertCodingGateError(t, err, codingplan.CodeMonthlyQuotaExhausted, 403)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed)

	// 月额度失败后窗口与并发占用都要释放干净。
	windowCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, windowCount)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

func TestPreConsumeCodingPlanOnlyTouchesBoundSubscription(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	now := GetDBTimestamp()
	ordinary := UserSubscription{
		UserId:      fx.sub.UserId,
		PlanId:      fx.plan.Id,
		AmountTotal: 500,
		StartTime:   now - 3600,
		EndTime:     now + 3600, // 更早到期：旧逻辑按 end_time asc 会先扣它
		Status:      "active",
	}
	require.NoError(t, DB.Create(&ordinary).Error)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-bound", 20))
	require.NoError(t, err)

	var reloadedOrdinary, reloadedCoding UserSubscription
	require.NoError(t, DB.First(&reloadedOrdinary, ordinary.Id).Error)
	require.NoError(t, DB.First(&reloadedCoding, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloadedOrdinary.AmountUsed, "普通订阅不得被 Coding 令牌扣减")
	assert.EqualValues(t, 20, reloadedCoding.AmountUsed)
}

func TestPreConsumeCodingPlanFailsClosedWithoutRedis(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousRDB
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-no-redis", 20))
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed)
}

func TestPreConsumeCodingPlanIsIdempotentPerRequestId(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	first, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-idem", 20))
	require.NoError(t, err)
	second, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-idem", 20))
	require.NoError(t, err)
	assert.EqualValues(t, first.PreConsumed, second.PreConsumed)
	assert.EqualValues(t, first.AmountUsedAfter, second.AmountUsedAfter)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed, "重复 requestId 不得重复预扣")
}

func TestSettleCodingPlanReservationAdjustsWindowsAndIsIdempotent(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-settle", 20))
	require.NoError(t, err)

	require.NoError(t, SettleCodingPlanReservation("req-settle", -5))
	window, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-settle")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 15, window)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-settle").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusSettled, reservation.Status)
	assert.EqualValues(t, 15, reservation.SettledQuota)

	// 重复结算幂等：不得再次叠加差额。
	require.NoError(t, SettleCodingPlanReservation("req-settle", -5))
	window, err = common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-settle")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 15, window)
	var retry CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-settle").First(&retry).Error)
	assert.EqualValues(t, 15, retry.SettledQuota)
}

func TestSettleCodingPlanReservationToZeroReleasesWindowMember(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-zero", 20))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("req-zero", -20))

	exists, err := common.RDB.HExists(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-zero")).Result()
	require.NoError(t, err)
	assert.False(t, exists)
	members, err := common.RDB.ZCard(common.RDB.Context(), codingPlanWindowLongZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, members)
}

func TestRefundCodingPlanSubscriptionReleasesEverything(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-refund", 20))
	require.NoError(t, err)

	require.NoError(t, RefundCodingPlanSubscription("req-refund"))

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed, "退款必须回冲月额度")

	var record SubscriptionPreConsumeRecord
	require.NoError(t, DB.Where("request_id = ?", "req-refund").First(&record).Error)
	assert.Equal(t, "refunded", record.Status)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-refund").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusRefunded, reservation.Status)

	exists, err := common.RDB.HExists(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-refund")).Result()
	require.NoError(t, err)
	assert.False(t, exists)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)

	// 重复退款幂等：额度不得二次回冲。
	require.NoError(t, RefundCodingPlanSubscription("req-refund"))
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed)
}

func TestSettleCodingPlanReservationReportsRefundedBeforeSettle(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-refunded-settle", 20))
	require.NoError(t, err)
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-refunded-settle").Update("updated_at", GetDBTimestamp()-3*3600).Error)
	_, err = SweepStaleCodingPlanReservations(0, 0)
	require.NoError(t, err)
	err = SettleCodingPlanReservation("req-refunded-settle", 0)
	require.NoError(t, err)
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-refunded-settle").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusRefunded, reservation.Status)
	count, err := common.RDB.ZCard(common.RDB.Context(), codingPlanConcurrencyKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, count)
	require.Positive(t, reservation.SettledAt)
	assertCodingPlanGateUsage(t, fx.sub.Id, 0, 0, 0)
	require.NoError(t, RebuildCodingPlanGateState(fx.sub.Id))
	assertCodingPlanGateUsage(t, fx.sub.Id, 0, 0, 0)
	require.NoError(t, SettleCodingPlanReservation("req-refunded-settle", 0))
	require.NoError(t, DB.First(&fx.sub, fx.sub.Id).Error)
	assert.EqualValues(t, 20, fx.sub.AmountUsed)
	require.NoError(t, ReconcileCodingPlanLedger(fx.sub.Id))
}

func TestPreConsumeCodingPlanDuplicateRequestRestoresWindowTTL(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
	})
	require.NoError(t, reserveCodingPlanWindows(fx.sub.Id, "req-dup-ttl", 10, 100, 300, 0, 0))
	ctx := common.RDB.Context()
	for _, key := range codingPlanWindowAllKeys(fx.sub.Id) {
		require.NoError(t, common.RDB.Persist(ctx, key).Err())
		ttl, err := common.RDB.TTL(ctx, key).Result()
		require.NoError(t, err)
		assert.Equal(t, time.Duration(-1), ttl)
	}
	require.NoError(t, reserveCodingPlanWindows(fx.sub.Id, "req-dup-ttl", 10, 100, 300, 0, 0))
	for i, key := range codingPlanWindowAllKeys(fx.sub.Id) {
		ttl, err := common.RDB.TTL(ctx, key).Result()
		require.NoError(t, err)
		require.Greater(t, ttl, time.Duration(0))
		if i < 2 || i == 4 {
			assert.InDelta(t, (10 * time.Hour).Seconds(), ttl.Seconds(), 30)
		} else {
			assert.InDelta(t, (14 * 24 * time.Hour).Seconds(), ttl.Seconds(), 30)
		}
	}
}

func TestCodingPlanGateWindowCounterLifetime(t *testing.T) {
	server := useCodingAdmissionMiniRedis(t)
	ctx, client := t.Context(), common.RDB
	const sid = 71
	keys := codingPlanWindowAllKeys(sid)
	check := func(want int64, maxTTL time.Duration) {
		t.Helper()
		for i := range 2 {
			got, err := client.Get(ctx, keys[4+i]).Int64()
			require.NoError(t, err)
			assert.Equal(t, want, got)
			ttl, err := client.PTTL(ctx, keys[4+i]).Result()
			require.NoError(t, err)
			assert.Positive(t, ttl)
			assert.LessOrEqual(t, ttl, maxTTL)
			if want > 0 {
				for _, key := range keys[i*2 : i*2+2] {
					bodyTTL, err := client.PTTL(ctx, key).Result()
					require.NoError(t, err)
					assert.Positive(t, bodyTTL)
					assert.InDelta(t, bodyTTL.Milliseconds(), ttl.Milliseconds(), 100)
				}
			}
		}
	}
	require.NoError(t, reserveCodingPlanWindows(sid, "live", 9, 10, 20, 60, 600))
	check(9, 20*time.Minute)
	if server != nil {
		// SCRIPT FLUSH affects every logical DB, so only flush the private test server.
		require.NoError(t, client.ScriptFlush(ctx).Err())
	}
	for _, key := range keys {
		require.NoError(t, client.PExpire(ctx, key, 30*time.Second).Err())
	}
	require.NoError(t, client.Del(ctx, keys[4:]...).Err())
	assertCodingGateError(t, reserveCodingPlanWindows(sid, "short", 2, 10, 20, 60, 600), codingplan.Code5hWindowExhausted, 429)
	check(9, 30*time.Second)
	assertCodingGateError(t, reserveCodingPlanWindows(sid, "long", 2, 20, 10, 60, 600), codingplan.CodeWeekWindowExhausted, 429)
	check(9, 30*time.Second)
	require.NoError(t, client.Persist(ctx, keys[4]).Err())
	require.NoError(t, client.Del(ctx, keys[5]).Err())
	sub := UserSubscription{Id: sid, CodingWindowShortSeconds: 60, CodingWindowLongSeconds: 600, CodingWindow5hQuota: 10, CodingWindowWeekQuota: 20}
	r := CodingPlanReservation{RequestId: "live", ReservedAt: codingAdmissionRedisNowMs(t) / 1000, ReservedQuota: 9}
	assertCodingGateError(t, adjustCodingPlanWindowsChecked(&sub, &r, 2), codingplan.Code5hWindowExhausted, 429)
	check(9, 30*time.Second)
	sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota = 20, 10
	assertCodingGateError(t, adjustCodingPlanWindowsChecked(&sub, &r, 2), codingplan.CodeWeekWindowExhausted, 429)
	check(9, 30*time.Second)
	sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota = 10, 20
	require.NoError(t, adjustCodingPlanWindowsChecked(&sub, &r, 1))
	check(10, 30*time.Second)
	require.NoError(t, client.Del(ctx, keys[4:]...).Err())
	require.NoError(t, codingPlanAdjustWindowsScript.Run(ctx, client, append(keys, codingPlanGateHoldKey(sid)), codingGateMember("live"), 8, 60000, 600000, r.ReservedAt*1000, 1, 1).Err())
	check(8, 30*time.Second)
	require.NoError(t, client.Del(ctx, keys[4:]...).Err())
	require.NoError(t, releaseCodingPlanGateState(sid, 0, "live"))
	check(0, time.Minute)
	require.NoError(t, reserveCodingPlanWindows(sid, "expiring", 9, 10, 20, 60, 600))
	require.NoError(t, client.Del(ctx, keys[4:]...).Err())
	require.NoError(t, reserveCodingPlanWindows(sid, "expiring", 9, 10, 20, 60, 600))
	check(9, 20*time.Minute)
	if server != nil {
		server.FastForward(21 * time.Minute)
	} else {
		for _, key := range keys[:4] {
			require.NoError(t, client.PExpire(ctx, key, 250*time.Millisecond).Err())
		}
		assertCodingGateError(t, reserveCodingPlanWindows(sid, "rejected", 2, 10, 20, 60, 600), codingplan.Code5hWindowExhausted, 429)
		check(9, 250*time.Millisecond)
	}
	require.Eventually(t, func() bool {
		count, err := client.Exists(ctx, keys...).Result()
		return err == nil && count == 0
	}, time.Second, 10*time.Millisecond)
	usage, err := GetCodingPlanGateUsage(sid, 60, 600)
	require.NoError(t, err)
	assert.Zero(t, usage)
}

func TestAdjustCodingPlanWindowUsageExtendsReservationAndWindows(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-extra", 20))
	require.NoError(t, err)
	require.NoError(t, AdjustCodingPlanWindowUsage("req-extra", 10))

	window, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-extra")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 30, window)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-extra").First(&reservation).Error)
	assert.EqualValues(t, 30, reservation.ReservedQuota)

	require.NoError(t, SettleCodingPlanReservation("req-extra", -25))
	window, err = common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-extra")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 5, window)
	require.NoError(t, DB.Where("request_id = ?", "req-extra").First(&reservation).Error)
	assert.EqualValues(t, 5, reservation.SettledQuota)
}

func TestPreConsumeCodingPlanPrunesExpiredWindowMembers(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 30
		sub.CodingWindowWeekQuota = 100
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-old", 25))
	require.NoError(t, err)

	// 把第一条记录在 5h 窗口的预占时间拨回到 5 小时前：下一次预扣的窗口清理应把它清掉，
	// 周窗口里的占用保持不动。不依赖 miniredis 的时钟推进（其 Lua TIME 不随 FastForward 变化）。
	nowMsOut, err := common.RDB.Eval(common.RDB.Context(),
		"local t = redis.call('TIME'); return string.format('%d', tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000))", nil).Result()
	require.NoError(t, err)
	nowMs, err := strconv.ParseInt(nowMsOut.(string), 10, 64)
	require.NoError(t, err)
	oldScore := nowMs - (5*60+1)*60*1000
	require.NoError(t, common.RDB.ZAdd(common.RDB.Context(), codingPlanWindowShortZSetKey(fx.sub.Id),
		&redis.Z{Score: float64(oldScore), Member: codingGateMember("req-old")}).Err())
	// 同步把周窗口里这条记录也拨回（仍然在 7 天窗口内）。
	require.NoError(t, common.RDB.ZAdd(common.RDB.Context(), codingPlanWindowLongZSetKey(fx.sub.Id),
		&redis.Z{Score: float64(nowMs - 6*24*60*60*1000), Member: codingGateMember("req-old")}).Err())

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-new", 25))
	require.NoError(t, err, "5h 窗口过期后旧占用不应再阻止新请求")

	fiveHourKeys, err := common.RDB.HKeys(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{codingGateMember("req-new")}, fiveHourKeys)
	weekKeys, err := common.RDB.HKeys(common.RDB.Context(), codingPlanWindowLongQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{codingGateMember("req-old"), codingGateMember("req-new")}, weekKeys)
}

// codingAdmissionRedisNowMs 与闸门脚本同源，取 Redis TIME 毫秒。
func codingAdmissionRedisNowMs(t *testing.T) int64 {
	t.Helper()
	out, err := common.RDB.Eval(common.RDB.Context(),
		"local t = redis.call('TIME'); return string.format('%d', tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000))", nil).Result()
	require.NoError(t, err)
	nowMs, err := strconv.ParseInt(out.(string), 10, 64)
	require.NoError(t, err)
	return nowMs
}

func TestGetCodingPlanGateUsageReportsLiveWindowsAndConcurrency(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 4
	})

	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanGateUsage{}, usage, "未预扣时占用为零")

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-usage-a", 20))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-usage-b", 10))
	require.NoError(t, err)

	usage, err = GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 30, usage.Window5hUsed)
	assert.EqualValues(t, 30, usage.WindowWeekUsed)
	assert.Equal(t, 2, usage.ConcurrencyActive)
	// 两笔预扣都基于当前时间：最早释放与完全清空都应落在「现在 + 窗口时长」附近。
	nowSec := time.Now().Unix()
	assert.InDelta(t, nowSec+int64(codingplan.DefaultWindowShortSeconds), usage.ShortWindowReleaseAt, 10)
	assert.InDelta(t, nowSec+int64(codingplan.DefaultWindowShortSeconds), usage.ShortWindowResetAt, 10)
	assert.InDelta(t, nowSec+int64(codingplan.DefaultWindowLongSeconds), usage.LongWindowReleaseAt, 10)
	assert.InDelta(t, nowSec+int64(codingplan.DefaultWindowLongSeconds), usage.LongWindowResetAt, 10)

	// 结算缩量并释放租约：req-usage-a 由 20 调成 5。
	require.NoError(t, SettleCodingPlanReservation("req-usage-a", -15))
	usage, err = GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 15, usage.Window5hUsed)
	assert.EqualValues(t, 15, usage.WindowWeekUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)

	// 退款 req-usage-b：窗口与并发都应释放。
	require.NoError(t, RefundCodingPlanSubscription("req-usage-b"))
	usage, err = GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 5, usage.Window5hUsed)
	assert.EqualValues(t, 5, usage.WindowWeekUsed)
	assert.Equal(t, 0, usage.ConcurrencyActive)
	assert.Greater(t, usage.ShortWindowReleaseAt, int64(0), "仍有活跃用量时应给出释放时间")
	assert.Greater(t, usage.LongWindowResetAt, int64(0))

	// 全部退款后窗口无活跃占用：释放/清空时间归零。
	require.NoError(t, RefundCodingPlanSubscription("req-usage-a"))
	usage, err = GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 0, usage.Window5hUsed)
	assert.EqualValues(t, 0, usage.WindowWeekUsed)
	assert.EqualValues(t, 0, usage.ShortWindowReleaseAt)
	assert.EqualValues(t, 0, usage.ShortWindowResetAt)
	assert.EqualValues(t, 0, usage.LongWindowReleaseAt)
	assert.EqualValues(t, 0, usage.LongWindowResetAt)
}

func TestGetCodingPlanGateUsageIgnoresExpiredMembersAndLeases(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 4
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-usage-live", 10))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-usage-old", 15))
	require.NoError(t, err)

	// 将旧记录在 5h、周窗口（score 为开始时间）与并发租约（score 为到期时间）都拨到过期，
	// 但保留 quota HASH 中的残留值。
	nowMs := codingAdmissionRedisNowMs(t)
	expiredScores := map[string]float64{
		codingPlanWindowShortZSetKey(fx.sub.Id): float64(nowMs - codingplan.DefaultWindowShortSeconds*1000 - 1000),
		codingPlanWindowLongZSetKey(fx.sub.Id):  float64(nowMs - codingplan.DefaultWindowLongSeconds*1000 - 1000),
		codingPlanConcurrencyKey(fx.sub.Id):     float64(nowMs - 1000),
	}
	for key, score := range expiredScores {
		require.NoError(t, common.RDB.ZAdd(common.RDB.Context(), key,
			&redis.Z{Score: score, Member: codingGateMember("req-usage-old")}).Err())
	}

	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 10, usage.Window5hUsed, "过期 5h 成员不应计入已用")
	assert.EqualValues(t, 10, usage.WindowWeekUsed, "过期周成员不应计入已用")
	assert.Equal(t, 1, usage.ConcurrencyActive, "过期并发租约不应计入占用")

	// 只读查询不得修改 Redis：残留 HASH 成员仍在。
	residual, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-usage-old")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 15, residual)

	// 订阅隔离：另一条订阅看到的是零占用。
	other := fx.sub
	other.Id = 0
	other.UserId = 777
	require.NoError(t, DB.Create(&other).Error)
	otherUsage, err := GetCodingPlanGateUsage(other.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanGateUsage{}, otherUsage)
}

func TestGetCodingPlanGateUsageErrors(t *testing.T) {
	useCodingAdmissionMiniRedis(t)

	_, err := GetCodingPlanGateUsage(0, 0, 0)
	require.Error(t, err)

	previousEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousEnabled })
	_, err = GetCodingPlanGateUsage(1, 0, 0)
	require.Error(t, err)
}

func TestPreConsumeCodingPlanRejectsIdempotencyReplayFromAnotherOwner(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	first, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-replay", 20))
	require.NoError(t, err)
	again, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-replay", 20))
	require.NoError(t, err)
	assert.Equal(t, first.PreConsumed, again.PreConsumed)
	assert.Equal(t, first.UserSubscriptionId, again.UserSubscriptionId)

	// 同 requestId 但用户不同：拒绝，不得复用他人的预扣结果。
	otherUser := admissionRequest(fx.sub, "req-replay", 20)
	otherUser.UserId = fx.sub.UserId + 1
	_, err = PreConsumeCodingPlanSubscription(otherUser)
	assertCodingGateError(t, err, codingplan.CodeInvalidQuota, 400)

	// 同 requestId 但订阅不同：拒绝。
	otherSub := fx.sub
	otherSub.Id = 0
	require.NoError(t, DB.Create(&otherSub).Error)
	otherSubscriptionReq := admissionRequest(fx.sub, "req-replay", 20)
	otherSubscriptionReq.SubscriptionId = otherSub.Id
	_, err = PreConsumeCodingPlanSubscription(otherSubscriptionReq)
	assertCodingGateError(t, err, codingplan.CodeInvalidQuota, 400)

	// 同 requestId 但令牌不同：拒绝。
	otherToken := admissionRequest(fx.sub, "req-replay", 20)
	otherToken.TokenId = 78
	_, err = PreConsumeCodingPlanSubscription(otherToken)
	assertCodingGateError(t, err, codingplan.CodeInvalidQuota, 400)

	// 月额度只扣了一次。
	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed)
}

func TestAdjustCodingPlanWindowUsageRollsBackDatabaseWhenRedisFails(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-adjust-fail", 20))
	require.NoError(t, err)
	// 关闭 Redis 客户端模拟窗口调整失败。
	require.NoError(t, common.RDB.Close())

	err = AdjustCodingPlanWindowUsage("req-adjust-fail", 10)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-adjust-fail").First(&reservation).Error)
	assert.EqualValues(t, 20, reservation.ReservedQuota, "Redis 调整失败必须回滚 reservation 预留值")
	assert.EqualValues(t, 20, reservation.Window5hReserved)
	assert.EqualValues(t, 20, reservation.WindowWeekReserved)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed)
}

func TestPreConsumeCodingPlanPruneIsBoundedAndIgnoresStaleWindowHash(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
	})

	nowMs := codingAdmissionRedisNowMs(t)
	oldScore := float64(nowMs - 8*24*60*60*1000)
	ctx := context.Background()
	const staleCount = 505
	pipe := common.RDB.Pipeline()
	for i := range staleCount {
		member := codingGateMember("req-stale-" + strconv.Itoa(i))
		pipe.ZAdd(ctx, codingPlanWindowShortZSetKey(fx.sub.Id), &redis.Z{Score: oldScore, Member: member})
		pipe.HSet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), member, 1000)
		pipe.ZAdd(ctx, codingPlanWindowLongZSetKey(fx.sub.Id), &redis.Z{Score: oldScore, Member: member})
		pipe.HSet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), member, 1000)
	}
	_, err := pipe.Exec(ctx)
	require.NoError(t, err)

	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-after-prune", 25))
	require.NoError(t, err, "残留的过期 HASH 值不得计入窗口已用，否则 505*1000 会直接超限")

	// 单次预扣最多清理 500 个过期成员：5h 与周窗口各剩 5 个旧成员 + 本次新成员。
	fiveHourCount, err := common.RDB.ZCard(ctx, codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, staleCount-500+1, fiveHourCount)
	fiveHourHash, err := common.RDB.HLen(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, staleCount-500+1, fiveHourHash)
	weekCount, err := common.RDB.ZCard(ctx, codingPlanWindowLongZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, staleCount-500+1, weekCount)
}

func TestPreConsumeCodingPlanSetsRedisKeyTTL(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 2
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-ttl", 20))
	require.NoError(t, err)

	ctx := common.RDB.Context()
	assertTTL := func(key string, expected time.Duration) {
		t.Helper()
		ttl, ttlErr := common.RDB.TTL(ctx, key).Result()
		require.NoError(t, ttlErr)
		require.Greater(t, ttl, time.Duration(0), "key %s 必须带 TTL", key)
		assert.InDelta(t, expected.Seconds(), ttl.Seconds(), 30, "key %s 的 TTL 应约为 %s", key, expected)
	}
	assertTTL(codingPlanWindowShortZSetKey(fx.sub.Id), 2*5*time.Hour)
	assertTTL(codingPlanWindowShortQuotaKey(fx.sub.Id), 2*5*time.Hour)
	assertTTL(codingPlanWindowLongZSetKey(fx.sub.Id), 2*7*24*time.Hour)
	assertTTL(codingPlanWindowLongQuotaKey(fx.sub.Id), 2*7*24*time.Hour)
	assertTTL(codingPlanConcurrencyKey(fx.sub.Id), 4*15*time.Minute)
}

func TestSweepStaleCodingPlanReservationsRefundsAndReleases(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 300
		sub.CodingConcurrencyLimit = 3
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-stale-a", 20))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-stale-b", 10))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-fresh", 5))
	require.NoError(t, err)

	staleAt := GetDBTimestamp() - 3*3600
	require.NoError(t, DB.Model(&CodingPlanReservation{}).
		Where("request_id IN ?", []string{"req-stale-a", "req-stale-b"}).
		Update("updated_at", staleAt).Error)

	// limit 分页：每次只处理 1 条孤儿。
	swept, err := SweepStaleCodingPlanReservations(0, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, swept)

	swept, err = SweepStaleCodingPlanReservations(0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, swept)

	// 再扫没有可回收记录。
	swept, err = SweepStaleCodingPlanReservations(0, 0)
	require.NoError(t, err)
	assert.Zero(t, swept)

	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 5, sub.AmountUsed, "孤儿预扣必须回冲，只保留 fresh 请求的 5")

	for _, requestId := range []string{"req-stale-a", "req-stale-b"} {
		var record SubscriptionPreConsumeRecord
		require.NoError(t, DB.Where("request_id = ?", requestId).First(&record).Error)
		assert.Equal(t, "refunded", record.Status, requestId)
		var reservation CodingPlanReservation
		require.NoError(t, DB.Where("request_id = ?", requestId).First(&reservation).Error)
		assert.Equal(t, CodingReservationStatusRefunded, reservation.Status, requestId)
	}

	// 未超时的 reserved 记录保持不动。
	var fresh CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-fresh").First(&fresh).Error)
	assert.Equal(t, CodingReservationStatusReserved, fresh.Status)

	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 5, usage.Window5hUsed)
	assert.EqualValues(t, 5, usage.WindowWeekUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)

	// 已结算记录即使被拨旧也不回收。
	require.NoError(t, SettleCodingPlanReservation("req-fresh", 0))
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-fresh").Update("updated_at", staleAt).Error)
	swept, err = SweepStaleCodingPlanReservations(0, 0)
	require.NoError(t, err)
	assert.Zero(t, swept)
}

func TestRenewCodingPlanConcurrencyLeaseExtendsExistingMemberOnly(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-renew", 10))
	require.NoError(t, err)

	key := codingPlanConcurrencyKey(fx.sub.Id)
	ctx := context.Background()
	// 把租约到期时间改到过去模拟临近过期：续租必须把 score 推回 now+lease 并刷新 TTL。
	require.NoError(t, common.RDB.ZAdd(ctx, key, &redis.Z{Score: 1, Member: codingGateMember("req-renew")}).Err())

	held, err := RenewCodingPlanConcurrencyLease(fx.sub.Id, 0, "req-renew")
	require.NoError(t, err)
	assert.True(t, held)

	score, err := common.RDB.ZScore(ctx, key, codingGateMember("req-renew")).Result()
	require.NoError(t, err)
	assert.Greater(t, score, float64(time.Now().UnixMilli()), "续租后租约到期时间应指向未来")
	ttl, err := common.RDB.PTTL(ctx, key).Result()
	require.NoError(t, err)
	assert.Greater(t, ttl, time.Duration(codingPlanConcurrencyLeaseMillis/2)*time.Millisecond)
	assert.LessOrEqual(t, ttl, time.Duration(codingPlanConcurrencyLeaseMillis*4)*time.Millisecond)

	// 不存在的成员只返回 false，不新增槽位。
	held, err = RenewCodingPlanConcurrencyLease(fx.sub.Id, 0, "req-missing")
	require.NoError(t, err)
	assert.False(t, held)
	leaseCount, err := common.RDB.ZCard(ctx, key).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, leaseCount)

	// 结算释放后不再复活。
	require.NoError(t, SettleCodingPlanReservation("req-renew", 0))
	held, err = RenewCodingPlanConcurrencyLease(fx.sub.Id, 0, "req-renew")
	require.NoError(t, err)
	assert.False(t, held)
	leaseCount, err = common.RDB.ZCard(ctx, key).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

func TestPreConsumeCodingPlanUsesCustomWindowDurations(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 100
		sub.CodingWindowWeekQuota = 100
		sub.CodingConcurrencyLimit = 4
		sub.AmountTotal = 300
		sub.CodingWindowShortSeconds = 60
		sub.CodingWindowLongSeconds = 3600
	})

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-custom-a", 20))
	require.NoError(t, err)

	// Redis 窗口键 TTL 必须是 2 倍自定义窗口（短窗 60s → 120s，长窗 1h → 7200s）。
	ctx := common.RDB.Context()
	shortTTL, err := common.RDB.TTL(ctx, codingPlanWindowShortZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.InDelta(t, (2 * time.Minute).Seconds(), shortTTL.Seconds(), 30)
	shortQuotaTTL, err := common.RDB.TTL(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.InDelta(t, (2 * time.Minute).Seconds(), shortQuotaTTL.Seconds(), 30)
	longTTL, err := common.RDB.TTL(ctx, codingPlanWindowLongZSetKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.InDelta(t, (2 * time.Hour).Seconds(), longTTL.Seconds(), 30)
	longQuotaTTL, err := common.RDB.TTL(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.InDelta(t, (2 * time.Hour).Seconds(), longQuotaTTL.Seconds(), 30)

	// 短窗 60s 超限：短窗配额 100 里已用 20，再要 85 被拒。
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-custom-short", 85))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)

	// 把 short 窗口成员拨到 61 秒前：短窗释放，长窗仍占用。
	nowMs := codingAdmissionRedisNowMs(t)
	require.NoError(t, common.RDB.ZAdd(ctx, codingPlanWindowShortZSetKey(fx.sub.Id), &redis.Z{
		Score:  float64(nowMs - 61*1000),
		Member: codingGateMember("req-custom-a"),
	}).Err())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-custom-b", 15))
	require.NoError(t, err, "短窗口过期后应释放对应额度")

	// 短窗现有 req-custom-b（15）+ 70 不超过 100，但长窗仍统计 req-custom-a（20）+ req-custom-b（15）+ 70 = 105 超出 100。
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-custom-c", 70))
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)

	// 生效窗口时长按订阅快照返回，未配置时回落 5h / 7d。
	shortSeconds, longSeconds := fx.sub.CodingWindowSeconds()
	assert.EqualValues(t, 60, shortSeconds)
	assert.EqualValues(t, 3600, longSeconds)
	zero := UserSubscription{}
	shortSeconds, longSeconds = zero.CodingWindowSeconds()
	assert.EqualValues(t, codingplan.DefaultWindowShortSeconds, shortSeconds)
	assert.EqualValues(t, codingplan.DefaultWindowLongSeconds, longSeconds)
}

func TestPreConsumeCodingPlanEnforcesPerMinuteRateLimit(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingRPMLimit = 2
		sub.CodingConcurrencyLimit = 10
		sub.CodingWindow5hQuota = 1000
		sub.CodingWindowWeekQuota = 3000
	})

	for _, id := range []string{"req-rpm-1", "req-rpm-2"} {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, id, 10))
		require.NoError(t, err, id)
	}

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-rpm-3", 10))
	require.Error(t, err)
	var gateErr *CodingPlanGateError
	require.True(t, errors.As(err, &gateErr), "expected CodingPlanGateError, got %v", err)
	assert.Equal(t, codingplan.CodeRateLimited, gateErr.Code)
	assert.Equal(t, 429, gateErr.Status)
	assert.True(t, gateErr.Retryable)
	assert.GreaterOrEqual(t, gateErr.RetryAfter, 1)
	assert.LessOrEqual(t, gateErr.RetryAfter, 60)

	// 被频控拒绝的请求不得占用并发、窗口、月额度或频控计数。
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, usage.RPMUsed)
	assert.Equal(t, 2, usage.ConcurrencyActive)
	assert.EqualValues(t, 20, usage.Window5hUsed)
	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed)
	count, err := common.RDB.ZCard(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 2, count, "被拒请求不应写入频控窗口")
}

func TestPreConsumeCodingPlanRateLimitZeroIsUnlimited(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingRPMLimit = 0
		sub.CodingConcurrencyLimit = 8
		sub.CodingWindow5hQuota = 1000
		sub.CodingWindowWeekQuota = 3000
	})

	for i := range 5 {
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-unlimited-"+strconv.Itoa(i), 10))
		require.NoError(t, err)
	}
	exists, err := common.RDB.Exists(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.Zero(t, exists, "0 表示不限制，不应写入频控键")
}

func TestPreConsumeCodingPlanReleasesRateLimitWhenLaterGateFails(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingRPMLimit = 5
		sub.CodingConcurrencyLimit = 1
		sub.CodingWindow5hQuota = 30
		sub.CodingWindowWeekQuota = 100
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-hold", 10))
	require.NoError(t, err)

	// 并发槽已满：第二个请求先通过频控计数，再在并发闸门失败，频控计数必须回滚。
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-concurrency-fail", 10))
	assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
	rpmCount, err := common.RDB.ZCard(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, rpmCount, "并发失败后频控计数应回滚")
	_, err = common.RDB.ZScore(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id), codingGateMember("req-concurrency-fail")).Result()
	assert.ErrorIs(t, err, redis.Nil)
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, usage.RPMUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)

	// 窗口超限：提升并发上限后，第二个请求通过频控与并发，在窗口预留失败，频控与并发都必须回滚。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).Update("coding_concurrency_limit", 4).Error)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-window-fail", 25))
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	rpmCount, err = common.RDB.ZCard(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, rpmCount, "窗口失败后频控计数应回滚")
	usage, err = GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, usage.RPMUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)
	assert.EqualValues(t, 10, usage.Window5hUsed)
}

func TestPreConsumeCodingPlanRateLimitWindowSlides(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingRPMLimit = 1
		sub.CodingConcurrencyLimit = 4
		sub.CodingWindow5hQuota = 1000
		sub.CodingWindowWeekQuota = 3000
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-slide-1", 10))
	require.NoError(t, err)

	// 拨到 61 秒前：滑出 60 秒窗口后应允许新请求。
	nowMs := codingAdmissionRedisNowMs(t)
	require.NoError(t, common.RDB.ZAdd(common.RDB.Context(), codingPlanRPMKey(fx.sub.Id), &redis.Z{
		Score:  float64(nowMs - 61*1000),
		Member: codingGateMember("req-slide-1"),
	}).Err())
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-slide-2", 10))
	require.NoError(t, err)
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, usage.RPMUsed)
}
