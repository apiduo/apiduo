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
	"gorm.io/gorm"
)

// useCodingAdmissionMiniRedis 把测试用 Redis 设为全局 Redis。
//
// 设置 TEST_REDIS_ADDR 时使用真实 Redis 服务器（每例开始与结束清空当前 DB），
// 否则启动 miniredis。Redis TIME 由所选后端提供。
func useCodingAdmissionMiniRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	db := DB
	require.NoError(t, db.Save(&CodingPlanGateEpoch{Id: 1, Epoch: "1"}).Error)
	t.Cleanup(func() { assert.NoError(t, db.Delete(&CodingPlanGateEpoch{}, 1).Error) })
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
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "personal-reset", 10))
	assertCodingGateError(t, err, codingplan.CodeMonthlyQuotaExhausted, 403)
	assertCodingAdmissionRejected(t, fx.sub)
	sub := getSubscriptionResetSub(t, fx.sub.Id)
	assert.Equal(t, fx.sub.NextResetTime, sub.NextResetTime)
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
	fiveHour, err := codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-basic"))
	require.NoError(t, err)
	assert.EqualValues(t, 20, fiveHour)
	week, err := codingBucketAmount(t, codingPlanWindowLongQuotaKey(fx.sub.Id), bucketForRequest(t, "req-basic"))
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
	window, err := codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-settle"))
	require.NoError(t, err)
	assert.EqualValues(t, 15, window)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-settle").First(&reservation).Error)
	assert.Equal(t, CodingReservationStatusSettled, reservation.Status)
	assert.EqualValues(t, 15, reservation.SettledQuota)

	// 重复结算幂等：不得再次叠加差额。
	require.NoError(t, SettleCodingPlanReservation("req-settle", -5))
	window, err = codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-settle"))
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

	exists, err := common.RDB.HExists(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-zero")).Result()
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

	exists, err := common.RDB.HExists(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-refund")).Result()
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

func bucketForRequest(t *testing.T, id string) string {
	t.Helper()
	var r CodingPlanReservation
	require.NoError(t, DB.Select("reserved_at").Where("request_id = ?", id).First(&r).Error)
	return strconv.FormatInt(codingWindowBucket(r.ReservedAt), 10)
}

// 裸脚本测试传入自定义限额，但仍需使用当前代际和版本。
func reserveTestWindowCredit(db *gorm.DB, sub *UserSubscription, member string, amount, at int64, existing bool) (bool, error) {
	current := *sub
	if err := db.Select("coding_window_generation", "coding_window_rev").Limit(1).Find(&current).Error; err != nil {
		return false, err
	}
	return reserveCodingWindowCredit(db, &current, member, amount, at, existing, "")
}

func reserveCodingPlanWindows(sid int, id string, amount, shortLimit, longLimit, short, long int64) error {
	sub := UserSubscription{Id: sid, CodingWindowShortSeconds: short, CodingWindowLongSeconds: long, CodingWindow5hQuota: shortLimit, CodingWindowWeekQuota: longLimit}
	_, err := reserveTestWindowCredit(DB, &sub, codingGateMember(id), amount, common.GetTimestamp(), false)
	return err
}

func adjustCodingPlanWindowsChecked(sub *UserSubscription, r *CodingPlanReservation, amount int64) error {
	_, err := reserveTestWindowCredit(DB, sub, codingGateMember("adjust-"+r.RequestId), amount, r.ReservedAt, true)
	return err
}

func TestPreConsumeCodingPlanDuplicateRequestRestoresWindowTTL(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	ctx, client := t.Context(), common.RDB
	keys := codingPlanWindowAllKeys(sub.Id)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "live", 5))
	require.NoError(t, err)
	for i := range 2 {
		added, err := reserveTestWindowCredit(DB, &sub, codingGateMember("dup"), 10, GetDBTimestamp(), false)
		require.NoError(t, err)
		assert.Equal(t, i == 0, added)
		for _, key := range keys[:8] {
			assert.Positive(t, client.PTTL(ctx, key).Val())
			if i == 0 {
				require.True(t, client.Persist(ctx, key).Val())
			}
		}
	}
	assertCodingPlanGateUsage(t, sub.Id, 15, 15, 1)
	require.NoError(t, releaseCodingPlanGateState(sub.Id, 0, "dup"))
	assertCodingPlanGateUsage(t, sub.Id, 5, 5, 1)
}

func TestCodingPlanGateWindowCounterLifetime(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindowShortSeconds, sub.CodingWindowLongSeconds = 60, 600
		sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota = 10, 20
	})
	sub := fx.sub
	sid, ctx, client := sub.Id, t.Context(), common.RDB
	keys := codingPlanWindowAllKeys(sid)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "live", 9))
	require.NoError(t, err)
	if fx.retriever != nil {
		require.NoError(t, client.ScriptFlush(ctx).Err())
	}
	for _, key := range keys[:6] {
		require.NoError(t, client.PExpire(ctx, key, 30*time.Second).Err())
	}
	require.NoError(t, client.Del(ctx, keys[4:6]...).Err())
	for _, adjust := range []bool{false, true} {
		for i, limits := range [][2]int64{{10, 20}, {20, 10}} {
			sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota = limits[0], limits[1]
			_, err := reserveTestWindowCredit(DB, &sub, codingGateMember("rejected"), 2, GetDBTimestamp(), adjust)
			assertCodingGateError(t, err, []string{codingplan.Code5hWindowExhausted, codingplan.CodeWeekWindowExhausted}[i], 429)
			for w := range 2 {
				assert.Equal(t, "9", client.Get(ctx, keys[4+w]).Val())
				ttl := client.PTTL(ctx, keys[4+w]).Val()
				assert.Positive(t, ttl)
				assert.LessOrEqual(t, ttl, 30*time.Second)
				assert.InDelta(t, ttl.Milliseconds(), client.PTTL(ctx, keys[w*2]).Val().Milliseconds(), 100)
			}
			require.True(t, client.Persist(ctx, keys[4]).Val())
			require.NoError(t, client.Del(ctx, keys[5]).Err())
		}
	}
	require.NoError(t, AdjustCodingPlanWindowUsage("live", 1))
	assertCodingGateWindows(t, sid, map[string]string{"live": "10"})
	require.NoError(t, client.Del(ctx, keys[4:6]...).Err())
	require.NoError(t, AdjustCodingPlanWindowUsage("live", -2))
	assertCodingGateWindows(t, sid, map[string]string{"live": "8"})
	require.NoError(t, RefundCodingPlanSubscription("live"))
	assertCodingGateWindows(t, sid, map[string]string{})
	require.NoError(t, reserveCodingPlanWindows(sid, "expiring", 9, 10, 20, 60, 600))
	require.NoError(t, client.Del(ctx, keys[4:6]...).Err())
	require.NoError(t, reserveCodingPlanWindows(sid, "expiring", 9, 10, 20, 60, 600))
	assertCodingPlanGateUsage(t, sid, 9, 9, 0)
	if fx.retriever != nil {
		fx.retriever.FastForward(31 * time.Minute)
	} else {
		for _, key := range keys {
			require.NoError(t, client.PExpire(ctx, key, 250*time.Millisecond).Err())
		}
		assertCodingGateError(t, reserveCodingPlanWindows(sid, "rejected", 2, 10, 20, 60, 600), codingplan.Code5hWindowExhausted, 429)
	}
	require.Eventually(t, func() bool { return client.Exists(ctx, keys...).Val() == 0 }, time.Second, 10*time.Millisecond)
}

func TestAdjustCodingPlanWindowUsageExtendsReservationAndWindows(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-extra", 20))
	require.NoError(t, err)
	require.NoError(t, AdjustCodingPlanWindowUsage("req-extra", 10))

	window, err := codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-extra"))
	require.NoError(t, err)
	assert.EqualValues(t, 30, window)

	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-extra").First(&reservation).Error)
	assert.EqualValues(t, 30, reservation.ReservedQuota)

	require.NoError(t, SettleCodingPlanReservation("req-extra", -25))
	window, err = codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-extra"))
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

	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-old").Update("reserved_at", GetDBTimestamp()-6*86400).Error)
	require.NoError(t, RebuildCodingPlanGateState(fx.sub.Id))
	seedGateResidue(t, fx.sub.Id, 1)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-new", 25))
	require.NoError(t, err, "5h 窗口过期后旧占用不应再阻止新请求")

	fiveHourKeys, err := common.RDB.HKeys(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{bucketForRequest(t, "req-new")}, fiveHourKeys)
	weekKeys, err := common.RDB.HKeys(common.RDB.Context(), codingPlanWindowLongQuotaKey(fx.sub.Id)).Result()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{bucketForRequest(t, "req-old"), bucketForRequest(t, "req-new")}, weekKeys)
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
	for i, id := range []string{"req-usage-a", "req-usage-b"} {
		b, err := strconv.ParseInt(bucketForRequest(t, id), 10, 64)
		require.NoError(t, err)
		assert.Equal(t, b*60+30+codingplan.DefaultWindowShortSeconds, []int64{usage.ShortWindowReleaseAt, usage.ShortWindowResetAt}[i])
		assert.Equal(t, b*60+30+codingplan.DefaultWindowLongSeconds, []int64{usage.LongWindowReleaseAt, usage.LongWindowResetAt}[i])
	}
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
	assertCodingPlanGateUsage(t, fx.sub.Id, 5, 5, 0)
	require.NoError(t, seedCodingPlanRefundTask(t, fx.sub, "req-usage-a", 5).RefundFunding(t.Context()))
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

	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-usage-old").Update("reserved_at", GetDBTimestamp()-8*86400).Error)
	require.NoError(t, RebuildCodingPlanGateState(fx.sub.Id))
	keys := codingPlanWindowAllKeys(fx.sub.Id)
	id := bucketForRequest(t, "req-usage-old")
	b, err := strconv.ParseInt(id, 10, 64)
	require.NoError(t, err)
	for w := range 2 {
		require.NoError(t, common.RDB.ZAdd(t.Context(), keys[2*w], &redis.Z{Score: float64(codingWindowCenter(b)), Member: id}).Err())
		require.NoError(t, common.RDB.HSet(t.Context(), keys[2*w+1], id, "15:1").Err())
		require.NoError(t, common.RDB.IncrBy(t.Context(), keys[4+w], 15).Err())
	}
	require.NoError(t, common.RDB.ZAdd(t.Context(), codingPlanConcurrencyKey(fx.sub.Id), &redis.Z{Score: 1, Member: codingGateMember("req-usage-old")}).Err())
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 10, usage.Window5hUsed, "过期 5h 成员不应计入已用")
	assert.EqualValues(t, 10, usage.WindowWeekUsed, "过期周成员不应计入已用")
	assert.Equal(t, 1, usage.ConcurrencyActive, "过期并发租约不应计入占用")

	// 只读查询不得修改 Redis：残留 HASH 成员仍在。
	residual, err := codingBucketAmount(t, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "req-usage-old"))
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
	ctx := context.Background()
	const staleCount = 505
	pipe := common.RDB.Pipeline()
	for i := range staleCount {
		bucket := nowMs/60000 - 8*1440 - int64(i)
		member := strconv.FormatInt(bucket, 10)
		oldScore := float64(codingWindowCenter(bucket))
		pipe.ZAdd(ctx, codingPlanWindowShortZSetKey(fx.sub.Id), &redis.Z{Score: oldScore, Member: member})
		pipe.HSet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), member, "1000:0")
		pipe.ZAdd(ctx, codingPlanWindowLongZSetKey(fx.sub.Id), &redis.Z{Score: oldScore, Member: member})
		pipe.HSet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), member, "1000:0")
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
	assertTTL(codingPlanWindowLongZSetKey(fx.sub.Id), 8*24*time.Hour)
	assertTTL(codingPlanWindowLongQuotaKey(fx.sub.Id), 8*24*time.Hour)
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

	// 本用例短窗配额与长窗配额相等（均为 100），短窗独立限制按豁免规则不触发；
	// 已用 20 再要 85（共 105 > 100）由长窗额度把关，报长窗限额错误码而非短窗错误码。
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-custom-short", 85))
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)

	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-custom-a").Update("reserved_at", GetDBTimestamp()-120).Error)
	require.NoError(t, RebuildCodingPlanGateState(fx.sub.Id))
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

func codingBucketAmount(t *testing.T, key, id string) (int64, error) {
	t.Helper()
	raw, err := common.RDB.HGet(t.Context(), key, id).Result()
	if err != nil {
		return 0, err
	}
	amount, version, ok := strings.Cut(raw, ":")
	require.True(t, ok)
	_, err = strconv.ParseUint(version, 10, 63)
	require.NoError(t, err)
	return strconv.ParseInt(amount, 10, 64)
}
