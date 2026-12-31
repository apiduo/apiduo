package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func setupCodingPlanFundingTest(t *testing.T) (*model.User, *model.UserSubscription) {
	return setupCodingPlanFundingTestBackend(t, "sqlite", "")
}

// setupCodingPlanFundingTestBackend 按方言与 Redis 后端准备计费会话测试环境。
//
// sqlite 使用内存库；mysql/postgres 通过 TEST_MYSQL_DSN / TEST_POSTGRES_DSN 建独立前缀表并在结束时删除。
// 设置 TEST_REDIS_ADDR 时使用真实 Redis 服务器（每例清空当前 DB），否则使用 miniredis。
func setupCodingPlanFundingTestBackend(t *testing.T, dialect, dsn string) (*model.User, *model.UserSubscription) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousMain := common.MainDatabaseType()
	previousRedis := common.RedisEnabled
	previousRDB := common.RDB
	previousBatch := common.BatchUpdateEnabled

	var db *gorm.DB
	var err error
	switch dialect {
	case "sqlite":
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	case "mysql":
		db, err = gorm.Open(mysql.Open(dsn), &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "funding_it_"}})
	case "postgres":
		db, err = gorm.Open(postgres.Open(dsn), &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "funding_it_"}})
	default:
		t.Fatalf("unsupported dialect %q", dialect)
	}
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if dialect == "sqlite" {
		sqlDB.SetMaxOpenConns(1)
	}
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	common.BatchUpdateEnabled = false
	model.PurgeSubscriptionPlanCache()

	useRealRedis := false
	var redisClient *redis.Client
	if addr := strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")); addr != "" {
		options := &redis.Options{Addr: addr}
		if dbIndex := strings.TrimSpace(os.Getenv("TEST_REDIS_DB")); dbIndex != "" {
			if parsed, parseErr := strconv.Atoi(dbIndex); parseErr == nil {
				options.DB = parsed
			}
		}
		redisClient = redis.NewClient(options)
		require.NoError(t, redisClient.FlushDB(context.Background()).Err())
		useRealRedis = true
		t.Logf("redis backend: real server %s (db %d)", addr, options.DB)
	} else {
		miniRedis := miniredis.RunT(t)
		redisClient = redis.NewClient(&redis.Options{Addr: miniRedis.Addr()})
	}
	// Low-balance reminder gate is disabled for this test binary (see apiduo_perf_metrics_test_guard_test.go),
	// so postConsumeQuota never spawns gopool reminder goroutines that race on common.RDB / common.RedisEnabled.
	common.RedisEnabled = true
	common.RDB = redisClient

	t.Cleanup(func() {
		// 这些用例的 RelayInfo 都不带普通令牌 id（token_id=0）：Coding 令牌的通用
		// token_id 恒为 0，Increase/DecreaseTokenQuota 对 id<=0 直接返回，不会经
		// gopool 异步读 common.RDB，因此换回全局前无需等待异步任务。
		if useRealRedis {
			_ = redisClient.FlushDB(context.Background()).Err()
		}
		if dialect != "sqlite" {
			_ = db.Migrator().DropTable(
				&model.Task{}, &model.TaskBillingLogOutbox{},
				&model.CodingPlanReservation{}, &model.CodingPlanGateCompensation{}, &model.CodingPlanGateEpoch{}, &model.CodingPlanGateCheck{},
				&model.CodingPlanGateRebuildOp{}, &model.AuditOutbox{},
				&model.CodingPlanUsageEvent{}, &model.CodingPlanLedgerBaseline{}, &model.CodingPlanSeatUsage{},
				&model.CodingPlanSeat{},
				&model.SubscriptionPreConsumeRecord{},
				&model.UserSubscription{},
				&model.SubscriptionPlan{},
				&model.Token{},
				&model.User{},
			)
		}
		_ = model.PurgeSubscriptionPlanCache()
		common.SetMainDatabaseType(previousMain)
		common.RedisEnabled = previousRedis
		common.RDB = previousRDB
		common.BatchUpdateEnabled = previousBatch
		_ = redisClient.Close()
		_ = sqlDB.Close()
		model.DB = previousDB
	})

	require.NoError(t, db.AutoMigrate(
		&model.Task{}, &model.TaskBillingLogOutbox{},
		&model.User{},
		&model.Token{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
		&model.CodingPlanReservation{}, &model.CodingPlanGateCompensation{}, &model.CodingPlanGateEpoch{}, &model.CodingPlanGateCheck{},
		&model.CodingPlanGateRebuildOp{}, &model.AuditOutbox{},
		&model.CodingPlanUsageEvent{}, &model.CodingPlanLedgerBaseline{}, &model.CodingPlanSeatUsage{},
		&model.CodingPlanSeat{},
	))

	_, err = model.EnsureCodingPlanGateRecoveryState()
	require.NoError(t, err)

	var version string
	versionQuery := "SELECT version()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database version: %s", version)

	now := common.GetTimestamp()
	user := &model.User{
		Username:    "coding-funding-user",
		Password:    "password-placeholder",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "coding-funding-aff",
		AuthVersion: 1,
		Quota:       1_000_000,
	}
	require.NoError(t, db.Create(user).Error)

	plan := &model.SubscriptionPlan{
		Title:            "Pro",
		PriceAmount:      99,
		DurationUnit:     model.SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      1000,
		Enabled:          true,
		CodingEnabled:    true,
		CodingVersion:    "v1",
		QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(t, db.Create(plan).Error)

	sub := &model.UserSubscription{
		UserId:                 user.Id,
		PlanId:                 plan.Id,
		AmountTotal:            1000,
		AmountUsed:             0,
		StartTime:              now - 60,
		EndTime:                now + 3600,
		Status:                 "active",
		AllowWalletOverflow:    true,
		CodingEnabled:          true,
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  500,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, db.Create(sub).Error)
	return user, sub
}

func codingPlanFundingContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set("token_unlimited_quota", true)
	return c
}

func TestCodingPlanFundingCompensatesReservationRefundedBeforeSettle(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-refunded-before-settle", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.NoError(t, session.funding.Refund())
	require.NoError(t, session.Settle(15))
	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 15, reloaded.AmountUsed)
	assert.True(t, session.settled)
	assert.True(t, session.fundingSettled)
	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", relayInfo.RequestId).First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusRefunded, reservation.Status)
}

func TestCodingPlanFundingCompensatesRefundedReservationOnZeroDelta(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-refunded-before-zero-settle", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.NoError(t, session.funding.Refund())
	require.NoError(t, session.Settle(10))
	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 10, reloaded.AmountUsed)
	assert.True(t, session.settled)
	assert.True(t, session.fundingSettled)
}

func TestCodingPlanReservationHeartbeatStopsAfterSettleAndRefund(t *testing.T) {
	oldInterval := codingPlanReservationHeartbeatInterval
	codingPlanReservationHeartbeatInterval = 20 * time.Millisecond
	defer func() { codingPlanReservationHeartbeatInterval = oldInterval }()

	user, sub := setupCodingPlanFundingTest(t)
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-heartbeat-settle", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", relayInfo.RequestId).First(&reservation).Error)
	initial := model.GetDBTimestamp() - 10
	require.NoError(t, model.DB.Model(&model.CodingPlanReservation{}).Where("request_id = ?", relayInfo.RequestId).Update("updated_at", initial).Error)
	require.Eventually(t, func() bool {
		return model.DB.Where("request_id = ? AND status = ? AND updated_at > ?", relayInfo.RequestId, model.CodingReservationStatusReserved, initial).First(&reservation).Error == nil
	}, time.Second, 10*time.Millisecond)
	require.NoError(t, session.Settle(10))
	require.NoError(t, model.DB.First(&reservation, reservation.Id).Error)
	stopped := reservation.UpdatedAt
	time.Sleep(70 * time.Millisecond)
	require.NoError(t, model.DB.First(&reservation, reservation.Id).Error)
	assert.Equal(t, stopped, reservation.UpdatedAt)

	ctx = codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	refundInfo := *relayInfo
	refundInfo.RequestId = "coding-heartbeat-refund"
	session, apiErr = NewBillingSession(ctx, &refundInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.NoError(t, session.funding.Refund())
	require.Eventually(t, func() bool {
		return model.DB.Where("request_id = ?", relayInfo.RequestId).First(&reservation).Error == nil
	}, time.Second, 10*time.Millisecond)
	refundedAt := reservation.UpdatedAt
	time.Sleep(70 * time.Millisecond)
	require.NoError(t, model.DB.Where("request_id = ?", relayInfo.RequestId).First(&reservation).Error)
	assert.Equal(t, refundedAt, reservation.UpdatedAt)
}

// 退款后结算且实际用量小于预扣额（负差额）：补偿必须按 preConsumed+delta 一次入账，不能被余额下限吞掉。
func TestCodingPlanFundingCompensatesRefundedReservationWithNegativeDelta(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-refunded-before-negative-settle", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.NoError(t, session.funding.Refund())

	// 预扣 10，实际用量 5：delta = -5；失败清理已回冲 10。
	require.NoError(t, session.Settle(5))
	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 5, reloaded.AmountUsed, "退款后负差额结算最终只能扣实际用量 5")
	assert.True(t, session.settled)
	assert.True(t, session.fundingSettled)
}

// Coding 令牌即使遇到 wallet_only 偏好与允许钱包回退的订阅，也必须走订阅预扣、不回退钱包。
func TestNewBillingSessionCodingPlanTokenForcesSubscriptionFunding(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-req-1",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "wallet_only"},
	}

	// 对照：普通请求在 wallet_only 偏好下走钱包。
	plainContext := codingPlanFundingContext()
	walletSession, apiErr := NewBillingSession(plainContext, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, walletSession)
	assert.Equal(t, BillingSourceWallet, walletSession.funding.Source())

	// Coding 令牌：同一偏好下强制订阅预扣，并在订阅快照上累计 AmountUsed。
	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	codingRelayInfo := *relayInfo
	codingRelayInfo.RequestId = "coding-plan-funding-req-2"
	session, apiErr := NewBillingSession(codingContext, &codingRelayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	assert.Equal(t, BillingSourceSubscription, session.funding.Source())

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 10, reloaded.AmountUsed)
	assert.EqualValues(t, 1000, reloaded.AmountTotal)

	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-req-2").First(&record).Error)
	assert.Equal(t, sub.Id, record.UserSubscriptionId)
	assert.EqualValues(t, 10, record.PreConsumed)

	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-req-2").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusReserved, reservation.Status)

	// 结算：实际用量比预扣多 5，窗口占用与 reservation 同步放大，并释放并发租约。
	require.NoError(t, session.Settle(15))
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 15, reloaded.AmountUsed)
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-req-2").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusSettled, reservation.Status)
	assert.EqualValues(t, 15, reservation.SettledQuota)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), "concurrency:v2:subscription:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

// 订阅额度耗尽时 Coding 令牌直接报错，不回落钱包（即使同一用户另有允许钱包回退的订阅）。
func TestNewBillingSessionCodingPlanTokenDoesNotFallBackToWallet(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).
		Updates(map[string]any{"amount_used": 995}).Error)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-req-3",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	// 月额度不足现在返回稳定的 Coding 业务错误码（403），同样是客户端不可重试的拒绝语义。
	assert.Equal(t, types.ErrorCode(codingplan.CodeMonthlyQuotaExhausted), apiErr.GetErrorCode())
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 995, reloaded.AmountUsed, "额度不足时不得扣减订阅")
}

// Coding 令牌缺少绑定订阅上下文时必须失败关闭，绝不落到通用订阅选择。
func TestNewBillingSessionCodingPlanTokenWithoutBoundSubscriptionFailsClosed(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-req-4",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCode(codingplan.CodeSubscriptionMissing), apiErr.GetErrorCode())
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed)
}

// Coding 预扣失败退款：月额度回冲、reservation 置 refunded、窗口与并发占用全部释放。
func TestCodingPlanFundingRefundReleasesGateState(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-refund-1",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	refundErr := session.funding.Refund()
	require.NoError(t, refundErr)

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed, "退款必须回冲月额度")

	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-refund-1").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusRefunded, reservation.Status)

	window, err := common.RDB.HLen(common.RDB.Context(), "coding:v4:window:short:quota:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, window)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), "concurrency:v2:subscription:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

// delta==0 的结算路径也必须把 reservation 置 settled 并释放并发租约。
func TestCodingPlanFundingSettleWithoutDeltaReleasesLease(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-settle-zero",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	require.NoError(t, session.Settle(10))

	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-settle-zero").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusSettled, reservation.Status)
	assert.EqualValues(t, 10, reservation.SettledQuota)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), "concurrency:v2:subscription:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

// delta==0 结算时若 reservation 清理失败，Settle 返回错误且不置 fundingSettled/settled，重试仍可完成结算。
func TestCodingPlanFundingSettleWithoutDeltaRetriesAfterFinalizeFailure(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-settle-retry",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	// 用已关闭的数据库连接模拟结算清理失败。
	badDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	badSQL, err := badDB.DB()
	require.NoError(t, err)
	require.NoError(t, badSQL.Close())

	originalDB := model.DB
	model.DB = badDB
	err = session.Settle(10)
	session.funding.(*SubscriptionFunding).stopSettlementRetry()
	model.DB = originalDB
	require.Error(t, err, "结算清理失败必须返回错误")
	assert.False(t, session.settled)
	assert.False(t, session.fundingSettled)

	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-settle-retry").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusReserved, reservation.Status)
	leaseCount, err := common.RDB.ZCard(common.RDB.Context(), "concurrency:v2:subscription:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 1, leaseCount, "清理失败时租约与 reservation 必须保留")

	// 重试同一结算：成功落 settled 并释放租约。
	require.NoError(t, session.Settle(10))
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-settle-retry").First(&reservation).Error)
	assert.Equal(t, model.CodingReservationStatusSettled, reservation.Status)
	leaseCount, err = common.RDB.ZCard(common.RDB.Context(), "concurrency:v2:subscription:"+strconv.Itoa(sub.Id)).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 0, leaseCount)
}

// 中途补扣时窗口/reservation 调整失败：回滚刚补扣的月额度并让请求失败，DB 与 Redis 不出现分叉。
func TestCodingPlanFundingReserveRollsBackWhenWindowAdjustFails(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)

	codingContext := codingPlanFundingContext()
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	codingContext.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		RequestId:       "coding-plan-funding-reserve-adjust-fail",
		TokenUnlimited:  true,
		OriginModelName: "claude-sonnet-4-5",
		UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
	}
	session, apiErr := NewBillingSession(codingContext, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	// 关闭 Redis 客户端模拟窗口调整失败。
	require.NoError(t, common.RDB.Close())

	reserveErr := session.ReserveBeforeSubmit(20)
	require.Error(t, reserveErr)
	var reserveAPIErr *types.NewAPIError
	require.ErrorAs(t, reserveErr, &reserveAPIErr)
	assert.Equal(t, types.ErrorCode(codingplan.CodeGateUnavailable), reserveAPIErr.GetErrorCode())
	assert.Equal(t, http.StatusServiceUnavailable, reserveAPIErr.StatusCode)

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 10, reloaded.AmountUsed, "窗口调整失败必须回滚刚补扣的月额度")
	var reservation model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", "coding-plan-funding-reserve-adjust-fail").First(&reservation).Error)
	assert.EqualValues(t, 10, reservation.ReservedQuota)
	assert.EqualValues(t, 10, reservation.Window5hReserved)
	assert.EqualValues(t, 10, reservation.WindowWeekReserved)
	assert.EqualValues(t, 0, session.extraReserved)
}

func codingFundingMatrixContext(sub *model.UserSubscription) *gin.Context {
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	return ctx
}

// Coding 计费会话（预扣 / 结算 / 退款 / 中途补扣 / delta=0 结算）在三种数据库与真实或模拟 Redis 上的全链路验证。
func TestCodingPlanFundingDatabaseMatrix(t *testing.T) {
	dialects := []struct{ kind, dsnEnv string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
	}
	for _, dialect := range dialects {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := ""
			if dialect.dsnEnv != "" {
				dsn = strings.TrimSpace(os.Getenv(dialect.dsnEnv))
				if dsn == "" {
					t.Skip(dialect.dsnEnv + " is not configured")
				}
			}
			user, sub := setupCodingPlanFundingTestBackend(t, dialect.kind, dsn)

			// 1) 预扣 10 并结算到 15。
			relayInfo := &relaycommon.RelayInfo{
				UserId:          user.Id,
				RequestId:       "matrix-funding-1",
				TokenUnlimited:  true,
				OriginModelName: "claude-sonnet-4-5",
				UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
			}
			session, apiErr := NewBillingSession(codingFundingMatrixContext(sub), relayInfo, 10)
			require.Nil(t, apiErr)
			require.NotNil(t, session)
			assert.Equal(t, BillingSourceSubscription, session.funding.Source())
			usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 10, usage.Window5hUsed)
			assert.EqualValues(t, 10, usage.WindowWeekUsed)
			assert.Equal(t, 1, usage.ConcurrencyActive)

			require.NoError(t, session.Settle(15))
			var reloaded model.UserSubscription
			require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
			assert.EqualValues(t, 15, reloaded.AmountUsed)
			usage, err = model.GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 15, usage.Window5hUsed)
			assert.EqualValues(t, 15, usage.WindowWeekUsed)
			assert.Equal(t, 0, usage.ConcurrencyActive)

			// 2) 预扣 10 后退款：月额度回冲，窗口与并发释放。
			refundInfo := &relaycommon.RelayInfo{
				UserId:          user.Id,
				RequestId:       "matrix-funding-2",
				TokenUnlimited:  true,
				OriginModelName: "claude-sonnet-4-5",
				UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
			}
			refundSession, apiErr := NewBillingSession(codingFundingMatrixContext(sub), refundInfo, 10)
			require.Nil(t, apiErr)
			require.NotNil(t, refundSession)
			require.NoError(t, refundSession.funding.Refund())
			reloaded = model.UserSubscription{}
			require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
			assert.EqualValues(t, 15, reloaded.AmountUsed)
			usage, err = model.GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 15, usage.Window5hUsed)
			assert.EqualValues(t, 15, usage.WindowWeekUsed)
			assert.Equal(t, 0, usage.ConcurrencyActive)

			// 3) 预扣 10 后中途补扣到 25，再以 delta=0 结算并释放租约。
			reserveInfo := &relaycommon.RelayInfo{
				UserId:          user.Id,
				RequestId:       "matrix-funding-3",
				TokenUnlimited:  true,
				OriginModelName: "claude-sonnet-4-5",
				UserSetting:     dto.UserSetting{BillingPreference: "subscription_first"},
			}
			reserveSession, apiErr := NewBillingSession(codingFundingMatrixContext(sub), reserveInfo, 10)
			require.Nil(t, apiErr)
			require.NotNil(t, reserveSession)
			require.NoError(t, reserveSession.ReserveBeforeSubmit(25))

			reloaded = model.UserSubscription{}
			require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
			assert.EqualValues(t, 40, reloaded.AmountUsed)
			var reservation model.CodingPlanReservation
			require.NoError(t, model.DB.Where("request_id = ?", "matrix-funding-3").First(&reservation).Error)
			assert.Equal(t, model.CodingReservationStatusReserved, reservation.Status)
			assert.EqualValues(t, 25, reservation.ReservedQuota)
			usage, err = model.GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 40, usage.Window5hUsed)
			assert.EqualValues(t, 40, usage.WindowWeekUsed)
			assert.Equal(t, 1, usage.ConcurrencyActive)

			require.NoError(t, reserveSession.Settle(25))
			reservation = model.CodingPlanReservation{}
			require.NoError(t, model.DB.Where("request_id = ?", "matrix-funding-3").First(&reservation).Error)
			assert.Equal(t, model.CodingReservationStatusSettled, reservation.Status)
			assert.EqualValues(t, 25, reservation.SettledQuota)
			usage, err = model.GetCodingPlanGateUsage(sub.Id, 0, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 40, usage.Window5hUsed)
			assert.EqualValues(t, 40, usage.WindowWeekUsed)
			assert.Equal(t, 0, usage.ConcurrencyActive)
		})
	}
}

func TestCodingPlanReservationHeartbeatRenewsConcurrencyLease(t *testing.T) {
	for _, initial := range []int{1, 0} {
		t.Run(strconv.Itoa(initial), func(t *testing.T) {
			testCodingPlanHeartbeatLease(t, initial)
		})
	}
}

func testCodingPlanHeartbeatLease(t *testing.T, initial int) {
	oldInterval := codingPlanReservationHeartbeatInterval
	codingPlanReservationHeartbeatInterval = 20 * time.Millisecond
	defer func() { codingPlanReservationHeartbeatInterval = oldInterval }()

	user, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.CodingPlanSeat{}, &model.CodingPlanToken{}, &model.AuditOutbox{}))
	require.NoError(t, model.DB.Model(sub).Updates(map[string]any{"coding_team_seats": 2, "coding_seat_concurrency_limit": initial}).Error)
	seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Kind: "project", Status: "active", Name: "api", BudgetMode: "shared"}
	require.NoError(t, model.DB.Create(&seat).Error)
	token := model.CodingPlanToken{Id: 7, UserId: user.Id, UserSubscriptionId: sub.Id, SeatId: seat.Id, Status: "active"}
	require.NoError(t, model.DB.Create(&token).Error)
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-heartbeat-lease", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 10)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	if initial == 0 {
		_, err := model.UpdateCodingPlanSeat(user.Id, sub.Id, seat.Id, model.CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(1)})
		require.NoError(t, err)
		n, err := model.RecoverCodingPlanGateSubscriptions(1)
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}

	blocked := codingPlanFundingContext()
	blocked.Set(model.CodingPlanTokenContextKey, token.Id)
	blocked.Set(model.CodingPlanSubscriptionContextKey, sub)
	_, denied := NewBillingSession(blocked, &relaycommon.RelayInfo{UserId: user.Id, RequestId: "seat-blocked", TokenUnlimited: true, OriginModelName: relayInfo.OriginModelName}, 10)
	require.NotNil(t, denied)
	assert.Equal(t, http.StatusTooManyRequests, denied.StatusCode)
	assert.Equal(t, types.ErrorCode(codingplan.CodeSeatConcurrencyExhausted), denied.GetErrorCode())
	var metadata map[string]string
	require.NoError(t, common.Unmarshal(denied.Metadata, &metadata))
	assert.Equal(t, "5", metadata["retry_after"])

	// 并发租约短于长请求的执行时间：把租约改到过去，心跳必须把它续到未来。
	leaseKey := "concurrency:v2:subscription:" + strconv.Itoa(sub.Id)
	seatKey := leaseKey + ":seat:" + strconv.Itoa(seat.Id)
	redisCtx := context.Background()
	members, err := common.RDB.ZRange(redisCtx, leaseKey, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, members, 1)
	member := members[0]
	require.Len(t, member, 12)
	require.Equal(t, members, common.RDB.ZRange(redisCtx, seatKey, 0, -1).Val())
	stale := time.Now().Add(-time.Minute).UnixMilli()
	require.NoError(t, common.RDB.ZAdd(redisCtx, leaseKey, &redis.Z{Score: float64(stale), Member: member}).Err())
	require.NoError(t, common.RDB.ZAddXX(redisCtx, seatKey, &redis.Z{Score: float64(stale), Member: member}).Err())
	require.Eventually(t, func() bool {
		seatScore, seatErr := common.RDB.ZScore(redisCtx, seatKey, member).Result()
		if seatErr != nil || seatScore <= float64(time.Now().UnixMilli()) {
			return false
		}
		score, err := common.RDB.ZScore(redisCtx, leaseKey, member).Result()
		return err == nil && score > float64(time.Now().UnixMilli())
	}, time.Second, 10*time.Millisecond, "心跳应把临近过期的并发租约续到未来")

	require.NoError(t, session.Settle(10))
	time.Sleep(70 * time.Millisecond)
	assert.ErrorIs(t, common.RDB.ZScore(redisCtx, seatKey, member).Err(), redis.Nil)
	_, err = common.RDB.ZScore(redisCtx, leaseKey, member).Result()
	assert.ErrorIs(t, err, redis.Nil, "结算释放租约后心跳不得复活")
}

func TestNewBillingSessionCodingPlanConcurrencyFailureReturnsRetryAfter(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("coding_concurrency_limit", 1).Error)
	sub.CodingConcurrencyLimit = 1

	newSession := func(requestId string) (*BillingSession, *types.NewAPIError) {
		ctx := codingPlanFundingContext()
		ctx.Set(model.CodingPlanTokenContextKey, 7)
		ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
		relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: requestId, TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
		return NewBillingSession(ctx, relayInfo, 10)
	}

	first, apiErr := newSession("coding-concurrency-first")
	require.Nil(t, apiErr)
	require.NotNil(t, first)

	_, apiErr = newSession("coding-concurrency-second")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCode(codingplan.CodeConcurrencyExhausted), apiErr.GetErrorCode())
	var metadata map[string]string
	require.NoError(t, json.Unmarshal(apiErr.Metadata, &metadata))
	assert.Equal(t, "5", metadata["retry_after"])
}

func TestCodingPlanFundingTeamAttribution(t *testing.T) {
	for _, scope := range []string{"personal", "team"} {
		t.Run(scope, func(t *testing.T) {
			user, sub := setupCodingPlanFundingTest(t)
			oldLog, enabled := model.LOG_DB, common.LogConsumeEnabled
			model.LOG_DB, common.LogConsumeEnabled = model.DB, true
			t.Cleanup(func() { model.LOG_DB, common.LogConsumeEnabled = oldLog, enabled })
			require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.Channel{}, &model.Task{}, &model.CodingPlanToken{}, &model.AuditOutbox{}, &model.CodingPlanSeat{}))
			seedChannel(t, 1)
			wantSeat := 0
			if scope == "team" {
				require.NoError(t, model.DB.Model(sub).Update("coding_team_seats", 2).Error)
				seat, err := model.CreateCodingPlanSeat(user.Id, sub.Id, model.CodingPlanSeatCreate{Name: "team", Kind: "project"})
				require.NoError(t, err)
				wantSeat = seat.Id
			}
			key, _, err := model.CreateCodingPlanToken(user.Id, sub.Id, wantSeat, scope, 0, nil)
			require.NoError(t, err)
			assert.Equal(t, wantSeat, key.SeatId)
			ctx := codingPlanFundingContext()
			ctx.Set(common.RequestIdKey, scope)
			ctx.Set(model.CodingPlanTokenContextKey, key.Id)
			ctx.Set(model.CodingPlanSubscriptionContextKey, sub)
			ctx.Set(model.CodingPlanSeatContextKey, 0)
			info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: scope, TokenUnlimited: true, OriginModelName: "test-model", ForcePreConsume: true}
			require.Nil(t, PreConsumeBilling(ctx, 10, info))
			require.NotNil(t, info.Billing)
			require.NoError(t, info.Billing.Settle(10))
			assert.Equal(t, wantSeat, ctx.GetInt(model.CodingPlanSeatContextKey))
			assert.Same(t, sub, ctx.MustGet(model.CodingPlanSubscriptionContextKey))
			assert.Equal(t, key.Id, ctx.GetInt(model.CodingPlanTokenContextKey))
			req := model.CodingPlanAdmissionRequest{RequestId: scope, UserId: user.Id, SubscriptionId: sub.Id, TokenId: key.Id, Amount: 10}
			replay, err := model.PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			assert.Equal(t, wantSeat, replay.CodingSeatId)
			model.RecordConsumeLog(ctx, user.Id, model.RecordConsumeLogParams{Group: model.CodingPlanLogGroup, ModelName: "test-model", Quota: 10})
			seedChargedAccounting(t, user.Id, 1, 0, 10, 1)
			task := makeTask(user.Id, 1, 10, 0, BillingSourceSubscription, sub.Id)
			task.Group = model.CodingPlanLogGroup
			task.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestID: scope}
			require.NoError(t, model.DB.Create(task).Error)
			RecalculateTaskQuota(t.Context(), task, 12, common.NewMessage("adjustment"))
			require.Equal(t, 12, task.Quota)
			require.True(t, RefundTaskQuota(t.Context(), task, "failed"))
			var r model.CodingPlanReservation
			require.NoError(t, model.DB.Where("request_id = ?", scope).First(&r).Error)
			assert.Equal(t, wantSeat, r.SeatId)
			assert.Equal(t, key.Id, r.TokenId)
			assert.Equal(t, sub.Id, r.UserSubscriptionId)
			assert.Zero(t, r.SettledQuota)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Order("id").Find(&logs).Error)
			require.Len(t, logs, 3)
			for i, row := range logs {
				assert.Equal(t, []int{10, 2, 12}[i], row.Quota)
				assert.Equal(t, []int{model.LogTypeConsume, model.LogTypeConsume, model.LogTypeRefund}[i], row.Type)
				assert.Equal(t, []int{1, 2, 2}[i], row.CodingEventKind)
				assert.Equal(t, r.RequestId, row.CodingOriginRequestId)
				assert.Equal(t, r.UserSubscriptionId, row.CodingSubscriptionId)
				assert.Equal(t, r.SeatId, row.CodingSeatId)
				assert.Equal(t, r.TokenId, row.CodingTokenId)
			}

			// 旧任务没有 reservation，退款日志仍须保留提交时订阅。
			old := makeTask(user.Id, 1, 5, 0, BillingSourceSubscription, sub.Id)
			old.Group = model.CodingPlanLogGroup
			old.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestID: "missing"}
			require.NoError(t, model.DB.Model(sub).Update("amount_used", 5).Error)
			seedChargedAccounting(t, user.Id, 1, 0, 5, 1)
			require.NoError(t, model.DB.Create(old).Error)
			require.True(t, RefundTaskQuota(t.Context(), old, "old task"))
			var refund model.Log
			require.NoError(t, model.LOG_DB.Where("coding_origin_request_id = ?", "missing").First(&refund).Error)
			assert.Equal(t, model.LogTypeRefund, refund.Type)
			assert.Equal(t, sub.Id, refund.CodingSubscriptionId)
			assert.Equal(t, 2, refund.CodingEventKind)
			assert.Zero(t, refund.CodingSeatId)
			assert.Zero(t, refund.CodingTokenId)
		})
	}
}

func TestCodingPlanSeatBudgetReserve(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.CodingPlanToken{}))
	require.NoError(t, db.Model(sub).Update("coding_team_seats", 2).Error)
	seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Kind: "project", Status: model.CodingSeatActive, BudgetMode: model.CodingSeatBudgetEnforced, BudgetQuota: 30}
	require.NoError(t, db.Create(&seat).Error)
	require.NoError(t, db.Create(&model.CodingPlanToken{Id: 7, UserId: user.Id, UserSubscriptionId: sub.Id, SeatId: seat.Id, Status: "active"}).Error)
	c := codingFundingMatrixContext(sub)
	info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "budget", TokenUnlimited: true, ForcePreConsume: true}
	info.PriceData.FreeModel = true
	require.Nil(t, PreConsumeBilling(c, 0, info))
	info.PriceData.FreeModel = false
	require.Nil(t, PreConsumeBilling(c, 10, info))
	var apiErr *types.NewAPIError
	require.ErrorAs(t, info.Billing.Reserve(40), &apiErr)
	assert.Equal(t, 403, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCode(codingplan.CodeSeatBudgetExhausted), apiErr.GetErrorCode())
	info.PriceData.UsePrice = true
	info.PriceData.ModelPrice = 20 / common.QuotaPerUnit
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	imageErr := PrepareImageBillingForRequest(c, info, 2)
	require.NotNil(t, imageErr)
	assert.Equal(t, http.StatusForbidden, imageErr.StatusCode)
	assert.Equal(t, types.ErrorCode(codingplan.CodeSeatBudgetExhausted), imageErr.GetErrorCode())
	taskErr := TaskErrorFromAPIError(PreConsumeBilling(c, 40, info))
	require.NotNil(t, taskErr)
	assert.Equal(t, 403, taskErr.StatusCode)
	assert.Equal(t, codingplan.CodeSeatBudgetExhausted, taskErr.Code)
	assert.Equal(t, 10, info.Billing.GetPreConsumedQuota())
	require.NoError(t, info.Billing.Reserve(20))
	require.NoError(t, info.Billing.Settle(45))
	require.NoError(t, db.First(sub, sub.Id).Error)
	assert.EqualValues(t, 45, sub.AmountUsed)
	require.NoError(t, model.ReconcileCodingPlanLedger(sub.Id))
}

func TestCodingPlanViolationFeeExemption(t *testing.T) {
	settings := model_setting.GetGrokSettings()
	old := *settings
	t.Cleanup(func() { *settings = old })
	settings.ViolationDeductionEnabled = true
	settings.ViolationDeductionAmount = 10 / common.QuotaPerUnit
	apiErr := NormalizeViolationFeeError(types.NewErrorWithStatusCode(errors.New(CSAMViolationMarker), types.ErrorCodeDoRequestFailed, 400))
	require.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, apiErr.GetErrorCode())
	require.True(t, types.IsSkipRetryError(apiErr))
	for _, scope := range []string{"personal", "team"} {
		t.Run(scope, func(t *testing.T) {
			user, sub := setupCodingPlanFundingTest(t)
			db := model.DB
			oldLog, enabled := model.LOG_DB, common.LogConsumeEnabled
			model.LOG_DB, common.LogConsumeEnabled = db, true
			t.Cleanup(func() { model.LOG_DB, common.LogConsumeEnabled = oldLog, enabled })
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.CodingPlanToken{}))
			seedChannel(t, 1)
			c := codingFundingMatrixContext(sub)
			if scope == "team" {
				require.NoError(t, db.Model(sub).Update("coding_team_seats", 2).Error)
				seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Kind: "project", Status: model.CodingSeatActive, BudgetMode: model.CodingSeatBudgetEnforced, BudgetQuota: 50}
				require.NoError(t, db.Create(&seat).Error)
				require.NoError(t, db.Create(&model.CodingPlanToken{Id: 7, UserId: user.Id, UserSubscriptionId: sub.Id, SeatId: seat.Id, Status: "active"}).Error)
				c.Set(model.CodingPlanDelegatedKeyContextKey, true)
			}
			info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: scope, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}, TokenUnlimited: true, StartTime: time.Now()}
			info.PriceData.GroupRatioInfo.GroupRatio = 1
			require.Nil(t, PreConsumeBilling(c, 20, info))
			before, err := model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.False(t, ChargeViolationFeeIfNeeded(c, info, apiErr))
			after, err := model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			require.NoError(t, info.Billing.(*BillingSession).funding.Refund())
			assert.False(t, ChargeViolationFeeIfNeeded(c, info, apiErr))
			after, err = model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.True(t, after.Ok)
			assert.Zero(t, after.AmountUsed)
			assert.EqualValues(t, 2, after.EventCount)
			require.Len(t, after.Seats, 1)
			assert.Zero(t, after.Seats[0].ProjectionReserved)
			assert.Zero(t, after.Seats[0].ProjectionSettled)
			var events []string
			require.NoError(t, db.Model(&model.CodingPlanUsageEvent{}).Order("id").Pluck("event_type", &events).Error)
			assert.Equal(t, []string{"reserve", "refund"}, events)
			assert.Zero(t, countLogs(t))
			var stored model.User
			require.NoError(t, db.First(&stored, user.Id).Error)
			assert.Equal(t, user.Quota, stored.Quota)
			assert.Zero(t, stored.UsedQuota)
		})
	}
}

func TestViolationFeeWalletAndDisabled(t *testing.T) {
	truncate(t)
	seedUser(t, 1, 1000000)
	seedChannel(t, 1)
	seedToken(t, 1, 1, "sk-change-me", 1000000)
	settings := model_setting.GetGrokSettings()
	old := *settings
	t.Cleanup(func() { *settings = old })
	settings.ViolationDeductionAmount = 10 / common.QuotaPerUnit
	c := codingPlanFundingContext()
	info := &relaycommon.RelayInfo{UserId: 1, UserQuota: 1000000, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}, TokenId: 1, TokenKey: "sk-change-me", BillingSource: BillingSourceWallet, StartTime: time.Now()}
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	apiErr := NormalizeViolationFeeError(types.NewErrorWithStatusCode(errors.New(CSAMViolationMarker), types.ErrorCodeDoRequestFailed, 400))
	settings.ViolationDeductionEnabled = false
	assert.False(t, ChargeViolationFeeIfNeeded(c, info, apiErr))
	assert.Zero(t, countLogs(t))
	settings.ViolationDeductionEnabled = true
	require.True(t, ChargeViolationFeeIfNeeded(c, info, apiErr))
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	assert.Equal(t, 999990, user.Quota)
	assert.EqualValues(t, 10, user.UsedQuota)
	require.EqualValues(t, 1, countLogs(t))
	var log model.Log
	require.NoError(t, model.LOG_DB.First(&log).Error)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, 10, log.Quota)
	assert.Contains(t, log.Other, "violation_fee")
}

func TestCodingPlanExtraRefundOnce(t *testing.T) {
	u, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.Model(sub).Update("amount_used", 70).Error)
	c := codingFundingMatrixContext(sub)
	info := &relaycommon.RelayInfo{UserId: u.Id, RequestId: "extra", TokenUnlimited: true}
	session, apiErr := NewBillingSession(c, info, 10)
	require.Nil(t, apiErr)
	require.NoError(t, session.Reserve(30))
	session.Refund(c)
	session.Refund(c)
	require.Eventually(t, func() bool {
		usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
		return err == nil && usage.ConcurrencyActive == 0 && usage.Window5hUsed == 0 && usage.WindowWeekUsed == 0
	}, time.Second, 10*time.Millisecond)
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 70, sub.AmountUsed)
	var r model.CodingPlanReservation
	var rec model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.First(&r).Error)
	require.NoError(t, model.DB.First(&rec).Error)
	assert.Equal(t, "refunded", r.Status)
	assert.Equal(t, "refunded", rec.Status)
	assert.EqualValues(t, 30, rec.PreConsumed)
}

func TestCodingPlanAtomicSettlement(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(strconv.FormatBool(late), func(t *testing.T) {
			u, sub := setupCodingPlanFundingTest(t)
			s, apiErr := NewBillingSession(codingFundingMatrixContext(sub), &relaycommon.RelayInfo{UserId: u.Id, RequestId: "atomic", TokenUnlimited: true}, 20)
			require.Nil(t, apiErr)
			f := s.funding.(*SubscriptionFunding)
			if late {
				require.NoError(t, model.RefundCodingPlanSubscription("atomic"))
			} else {
				require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_settle BEFORE UPDATE OF amount_used ON user_subscriptions BEGIN SELECT RAISE(ABORT,'fail'); END").Error)
				require.Error(t, s.Settle(15))
				var r model.CodingPlanReservation
				require.NoError(t, model.DB.First(&r).Error)
				assert.Equal(t, "reserved", r.Status)
				require.NoError(t, model.DB.Exec("DROP TRIGGER fail_settle").Error)
			}
			require.NoError(t, common.RDB.Close())
			require.NoError(t, s.Settle(15))
			require.NoError(t, f.settleCodingPlanAdmission(-5))
			require.NoError(t, model.DB.First(sub, sub.Id).Error)
			assert.EqualValues(t, 15, sub.AmountUsed)
		})
	}
}
func TestCodingPlanFreeAdmission(t *testing.T) {
	u, sub := setupCodingPlanFundingTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.CodingPlanToken{}, &model.AuditOutbox{}, &model.CodingPlanSeat{}, &model.Log{}))
	require.NoError(t, db.Model(sub).Updates(map[string]any{"coding_team_seats": 2, "coding_concurrency_limit": 1, "coding_rpm_limit": 2}).Error)
	seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Kind: "service", Status: "active", Name: "service"}
	require.NoError(t, db.Create(&seat).Error)
	token := model.CodingPlanToken{Id: 7, UserId: u.Id, UserSubscriptionId: sub.Id, Status: "active", SeatId: seat.Id}
	require.NoError(t, db.Create(&token).Error)
	c := codingFundingMatrixContext(sub)
	admit := func(id string) *types.NewAPIError {
		info := &relaycommon.RelayInfo{UserId: u.Id, RequestId: id, TokenUnlimited: true, OriginModelName: "free"}
		info.PriceData.FreeModel = true
		return PreConsumeBilling(c, 0, info)
	}
	require.NoError(t, db.Model(&seat).Update("status", "suspended").Error)
	require.Equal(t, types.ErrorCode(codingplan.CodeSeatDisabled), admit("suspended").GetErrorCode())
	require.NoError(t, db.Model(&seat).Update("status", "active").Error)
	require.NoError(t, db.Model(&token).Update("status", "revoked").Error)
	require.Equal(t, types.ErrorCode(codingplan.CodeTokenRevoked), admit("revoked").GetErrorCode())
	require.NoError(t, db.Model(&token).Update("status", "active").Error)
	info := &relaycommon.RelayInfo{UserId: u.Id, RequestId: "free", TokenUnlimited: true, OriginModelName: "free"}
	info.PriceData.FreeModel = true
	require.Nil(t, PreConsumeBilling(c, 0, info))
	assert.Equal(t, 0, info.Billing.GetPreConsumedQuota())
	assert.Equal(t, seat.Id, c.GetInt(model.CodingPlanSeatContextKey))
	assert.Equal(t, sub.Id, info.SubscriptionId)
	require.Equal(t, types.ErrorCode("coding_concurrency_exhausted"), admit("busy").GetErrorCode())
	replay, err := model.AdmitFreeCodingPlanRequest(model.CodingPlanAdmissionRequest{UserId: u.Id, TokenId: token.Id, SubscriptionId: sub.Id, RequestId: "free"})
	require.NoError(t, err)
	assert.Zero(t, replay.PreConsumed)
	usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, usage.ConcurrencyActive)
	assert.Zero(t, usage.Window5hUsed)
	require.NoError(t, info.Billing.Settle(0))
	oldLog, enabled := model.LOG_DB, common.LogConsumeEnabled
	model.LOG_DB, common.LogConsumeEnabled = db, true
	t.Cleanup(func() { model.LOG_DB, common.LogConsumeEnabled = oldLog, enabled })
	c.Set(common.RequestIdKey, info.RequestId)
	model.RecordConsumeLog(c, u.Id, model.RecordConsumeLogParams{Group: model.CodingPlanLogGroup, ModelName: "free"})
	var row model.Log
	require.NoError(t, db.First(&row).Error)
	assert.Zero(t, row.Quota)
	assert.Equal(t, sub.Id, row.CodingSubscriptionId)
	assert.Equal(t, seat.Id, row.CodingSeatId)
	assert.Equal(t, token.Id, row.CodingTokenId)
	assert.Equal(t, "free", row.CodingOriginRequestId)
	assert.Equal(t, 1, row.CodingEventKind)
	info.Billing = nil
	info.RequestId = "free2"
	require.Nil(t, PreConsumeBilling(c, 0, info))
	assert.True(t, info.Billing.NeedsRefund())
	require.NoError(t, info.Billing.(*BillingSession).funding.Refund())
	require.Equal(t, types.ErrorCode(codingplan.CodeRateLimited), admit("rpm").GetErrorCode())
	require.NoError(t, db.First(sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	usage, err = model.GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, usage.ConcurrencyActive)
	assert.Zero(t, usage.Window5hUsed)
}

func TestCodingPlanTaskSettlementRetryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			user, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
			db := model.DB
			oldLog, enabled := model.LOG_DB, common.LogConsumeEnabled
			model.LOG_DB, common.LogConsumeEnabled = db, true
			tables := []any{&model.Task{}, &model.Channel{}, &model.Log{}, &model.CodingPlanToken{}, &model.AuditOutbox{}, &model.Option{}}
			t.Cleanup(func() {
				model.LOG_DB, common.LogConsumeEnabled = oldLog, enabled
				if dialect != "sqlite" {
					assert.NoError(t, db.Migrator().DropTable(tables...))
				}
			})
			require.NoError(t, db.AutoMigrate(tables...))
			seedChannel(t, 1)
			require.NoError(t, db.Model(sub).Update("coding_team_seats", 2).Error)
			seat, err := model.CreateCodingPlanSeat(user.Id, sub.Id, model.CodingPlanSeatCreate{Name: "ops", Kind: "service"})
			require.NoError(t, err)
			token, _, err := model.CreateCodingPlanToken(user.Id, sub.Id, seat.Id, "ops", 0, nil)
			require.NoError(t, err)
			req := model.CodingPlanAdmissionRequest{UserId: user.Id, SubscriptionId: sub.Id, TokenId: token.Id, RequestId: "settle-retry", Amount: 10}
			_, err = model.PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, model.SettleCodingPlanReservation(req.RequestId, 0))
			task := makeTask(user.Id, 1, 10, 0, BillingSourceSubscription, sub.Id)
			task.Group = model.CodingPlanLogGroup
			task.Status = model.TaskStatusSuccess
			task.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestID: req.RequestId}
			require.NoError(t, db.Create(task).Error)
			failure := errors.New("task quota write failed")
			const hook = "fail_task_settlement"
			fail := true
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.Task); ok && fail {
					fail = false
					tx.AddError(failure)
				}
			}))
			err = RecalculateTaskQuota(t.Context(), task, 17, common.NewMessage("adjust"))
			require.NoError(t, db.Callback().Update().Remove(hook))
			require.ErrorIs(t, err, failure)
			pending, err := model.ListPendingTaskSettlements(1)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, task.ID, pending[0].ID)
			assert.Equal(t, 10, pending[0].Quota)
			assert.Equal(t, 17, pending[0].BillingPendingTarget)
			report, err := model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.True(t, report.Ok)
			assert.EqualValues(t, 10, report.AmountUsed)
			assert.EqualValues(t, 2, report.EventCount)
			if dialect == "sqlite" {
				initCodingPlanMaintenanceTestDB(t)
				runCodingPlanMaintenance(1)
			} else {
				require.NoError(t, RetryPendingTaskSettlements(50))
			}
			var stored model.Task
			require.NoError(t, db.First(&stored, task.ID).Error)
			require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
			assert.Equal(t, 17, stored.Quota)
			assert.Zero(t, stored.BillingPendingTarget)
			// 迁移前可能存在已达目标但尚未清除的 pending。
			require.NoError(t, db.Model(task).Updates(map[string]any{"billing_settle_pending": true, "billing_pending_target": 17}).Error)
			stale, err := model.ListPendingTaskSettlements(1)
			require.NoError(t, err)
			require.Len(t, stale, 1)
			require.NoError(t, model.MarkTaskPendingSettlement(&stale[0], 18))
			_, err = stale[0].SettleQuota(t.Context(), 17)
			require.Error(t, err)
			require.NoError(t, db.First(&stored, task.ID).Error)
			assert.Equal(t, 18, stored.BillingPendingTarget)
			require.ErrorContains(t, model.MarkTaskPendingSettlement(&stale[0], 19), "target changed")
			require.NoError(t, model.MarkTaskPendingSettlement(&stored, 17))
			for range 2 {
				require.NoError(t, RetryPendingTaskSettlements(50))
			}
			require.NoError(t, db.First(&stored, task.ID).Error)
			assert.Zero(t, stored.BillingPendingTarget)
			assert.Equal(t, 17, stored.Quota)
			report, err = model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, report.Ok, report.Issues)
			assert.EqualValues(t, 17, report.AmountUsed)
			assert.EqualValues(t, 3, report.EventCount)
			require.Len(t, report.Seats, 1)
			assert.EqualValues(t, 17, report.Seats[0].ProjectionSettled)
			var logs []model.Log
			require.NoError(t, db.Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, 7, logs[0].Quota)
			assert.Equal(t, 2, logs[0].CodingEventKind)
			assert.Equal(t, seat.Id, logs[0].CodingSeatId)
			assert.Equal(t, req.RequestId, logs[0].CodingOriginRequestId)
			require.NoError(t, RecalculateTaskQuota(t.Context(), &stored, 14, common.NewMessage("adjust")))
			require.NoError(t, db.First(&stored, task.ID).Error)
			assert.Equal(t, 14, stored.Quota)
			assert.Zero(t, stored.BillingPendingTarget)
			assert.False(t, stored.BillingSettlePending)

			// 实际应扣为 0：目标值与列默认值相同，必须靠独立的 pending 标记仍可重试。
			zeroReq := req
			zeroReq.RequestId, zeroReq.Amount = "settle-retry-zero", 8
			_, err = model.PreConsumeCodingPlanSubscription(zeroReq)
			require.NoError(t, err)
			require.NoError(t, model.SettleCodingPlanReservation(zeroReq.RequestId, 0))
			zeroTask := makeTask(user.Id, 1, 8, 0, BillingSourceSubscription, sub.Id)
			zeroTask.Group = model.CodingPlanLogGroup
			zeroTask.Status = model.TaskStatusSuccess
			zeroTask.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestID: zeroReq.RequestId}
			require.NoError(t, db.Create(zeroTask).Error)
			fail = true
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.Task); ok && fail {
					fail = false
					tx.AddError(failure)
				}
			}))
			err = RecalculateTaskQuota(t.Context(), zeroTask, 0, common.NewMessage("zero actual"))
			require.NoError(t, db.Callback().Update().Remove(hook))
			require.ErrorIs(t, err, failure)
			pending, err = model.ListPendingTaskSettlements(10)
			require.NoError(t, err)
			var zeroPending *model.Task
			for i := range pending {
				if pending[i].ID == zeroTask.ID {
					zeroPending = &pending[i]
				}
			}
			require.NotNil(t, zeroPending)
			assert.Zero(t, zeroPending.BillingPendingTarget)
			assert.True(t, zeroPending.BillingSettlePending)
			require.NoError(t, RetryPendingTaskSettlements(50))
			require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
			var zeroStored model.Task
			require.NoError(t, db.First(&zeroStored, zeroTask.ID).Error)
			assert.Zero(t, zeroStored.Quota)
			assert.Zero(t, zeroStored.BillingPendingTarget)
			assert.False(t, zeroStored.BillingSettlePending)
			report, err = model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, report.Ok, report.Issues)
			assert.EqualValues(t, 14, report.AmountUsed)

			before := zeroStored
			for range 2 {
				require.NoError(t, model.MarkTaskPendingSettlement(&before, 14))
			}
			workers, err := model.ListPendingTaskSettlements(50)
			require.NoError(t, err)
			require.Len(t, workers, 1)
			var wg sync.WaitGroup
			var deltas [2]int
			for i := range deltas {
				wg.Go(func() {
					worker := workers[0]
					delta, err := worker.SettleQuota(t.Context(), 14)
					assert.NoError(t, err)
					deltas[i] = delta
				})
			}
			wg.Wait()
			assert.ElementsMatch(t, []int{0, 14}, deltas[:])
			_, err = zeroPending.SettleQuota(t.Context(), 0)
			require.ErrorContains(t, err, "target changed")
			require.ErrorContains(t, model.MarkTaskPendingSettlement(&before, 21), "target changed")
			require.NoError(t, db.First(&zeroStored, zeroTask.ID).Error)
			assert.Equal(t, 14, zeroStored.Quota)
			assert.False(t, zeroStored.BillingSettlePending)
			beforeCycle := zeroStored
			for _, target := range []int{14, 8, 14, 14} {
				_, err = zeroStored.SettleQuota(t.Context(), target)
				require.NoError(t, err)
			}
			require.ErrorContains(t, model.MarkTaskPendingSettlement(&beforeCycle, 8), "target changed")
			require.ErrorContains(t, model.MarkTaskPendingSettlement(&workers[0], 8), "target changed")
			delta, err := workers[0].SettleQuota(t.Context(), 14)
			require.NoError(t, err)
			assert.Zero(t, delta)
			report, err = model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, report.Ok, report.Issues)
			assert.EqualValues(t, 28, report.AmountUsed)
			require.NoError(t, model.MarkTaskPendingSettlement(&zeroStored, 0))
			pending, err = model.ListPendingTaskSettlements(50)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			require.NoError(t, zeroStored.RefundFunding(t.Context()))
			_, err = pending[0].SettleQuota(t.Context(), 0)
			require.ErrorContains(t, err, "invalid task settlement state")
			require.ErrorContains(t, model.MarkTaskPendingSettlement(&pending[0], 9), "invalid task settlement state")
			pending, err = model.ListPendingTaskSettlements(50)
			require.NoError(t, err)
			assert.Empty(t, pending)
			report, err = model.BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, report.Ok, report.Issues)
			assert.EqualValues(t, 14, report.AmountUsed)
		})
	}
}

func TestCodingPlanTaskSettlementRotation(t *testing.T) {
	user, _ := setupCodingPlanFundingTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}, &model.Log{}))
	oldLog, oldCursor := model.LOG_DB, lastPendingSettlementID.Swap(0)
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = oldLog; lastPendingSettlementID.Store(oldCursor) })
	seedChannel(t, 1)
	tasks := make([]model.Task, 51)
	for i := range tasks {
		task := makeTask(user.Id, 1, 10, 0, BillingSourceWallet, 0)
		task.TaskID = "rotate-" + strconv.Itoa(i)
		task.BillingSettlePending, task.BillingPendingTarget = true, 11
		if i < 50 {
			task.UserId = user.Id + 1
		}
		tasks[i] = *task
	}
	require.NoError(t, db.Create(&tasks).Error)
	require.ErrorContains(t, RetryPendingTaskSettlements(50), "wallet missing")
	require.NoError(t, RetryPendingTaskSettlements(50))
	rows, err := model.ListPendingTaskSettlements(100)
	require.NoError(t, err)
	require.Len(t, rows, 50)
	require.NoError(t, db.Model(&tasks[0]).Update("user_id", user.Id).Error)
	require.ErrorContains(t, RetryPendingTaskSettlements(50), "wallet missing")
	require.ErrorContains(t, RetryPendingTaskSettlements(50), "wallet missing")
	rows, err = model.ListPendingTaskSettlements(100)
	require.NoError(t, err)
	require.Len(t, rows, 49)
	assert.Equal(t, tasks[1].ID, rows[0].ID)
	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, user.Quota-2, updated.Quota)
}

func codingSettlementFixture(t *testing.T, dialect string) (*BillingSession, *model.Task) {
	t.Helper()
	dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
	if dialect != "sqlite" && dsn == "" {
		t.Skip("missing test DSN")
	}
	user, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
	db := model.DB
	tables := []any{&model.Task{}, &model.Channel{}, &model.Log{}, &model.CodingPlanToken{}, &model.AuditOutbox{}, &model.Option{}}
	oldLog, oldEnabled := model.LOG_DB, common.LogConsumeEnabled
	model.LOG_DB, common.LogConsumeEnabled = db, true
	t.Cleanup(func() {
		model.LOG_DB, common.LogConsumeEnabled = oldLog, oldEnabled
		if dialect != "sqlite" {
			assert.NoError(t, db.Migrator().DropTable(tables...))
		}
	})
	require.NoError(t, db.AutoMigrate(tables...))
	seedChannel(t, 1)
	require.NoError(t, db.Model(sub).Update("coding_team_seats", 2).Error)
	seat, err := model.CreateCodingPlanSeat(user.Id, sub.Id, model.CodingPlanSeatCreate{Name: "ops", Kind: "project"})
	require.NoError(t, err)
	token, _, err := model.CreateCodingPlanToken(user.Id, sub.Id, seat.Id, "ops", 0, nil)
	require.NoError(t, err)
	c := codingFundingMatrixContext(sub)
	c.Set(model.CodingPlanTokenContextKey, token.Id)
	info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "recover", TokenUnlimited: true, OriginModelName: "test-model"}
	session, apiErr := NewBillingSession(c, info, 100)
	require.Nil(t, apiErr)
	t.Cleanup(session.funding.(*SubscriptionFunding).stopCodingPlanReservationHeartbeat)
	task := makeTask(user.Id, 1, 100, 0, BillingSourceSubscription, sub.Id)
	task.TaskID, task.Group = "recover-task", model.CodingPlanLogGroup
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestID: info.RequestId}
	task.PrivateData.CodingTokenId, task.PrivateData.CodingSeatId = token.Id, seat.Id
	return session, task
}

func checkCodingSettlement(t *testing.T, task *model.Task, want, events int) {
	t.Helper()
	var r model.CodingPlanReservation
	require.NoError(t, model.DB.Where("request_id = ?", task.PrivateData.Execution.RequestID).First(&r).Error)
	assert.False(t, r.SettlementPending)
	assert.Zero(t, r.SettlementDelta)
	assert.Positive(t, r.SettledAt)
	assert.EqualValues(t, want, r.SettledQuota)
	report, err := model.BuildCodingPlanLedgerReport(task.PrivateData.SubscriptionId)
	require.NoError(t, err)
	require.True(t, report.Ok, report.Issues)
	assert.EqualValues(t, events, report.EventCount)
	assert.EqualValues(t, want, report.AmountUsed)
	assert.EqualValues(t, want, report.EventBalance)
	require.Len(t, report.Seats, 1)
	assert.Zero(t, report.Seats[0].ProjectionReserved)
	assert.EqualValues(t, want, report.Seats[0].ProjectionSettled)
	usage, err := model.GetCodingPlanGateUsage(r.UserSubscriptionId, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, usage.ConcurrencyActive)
	if r.Status == model.CodingReservationStatusSettled {
		assert.EqualValues(t, want, usage.Window5hUsed)
		assert.EqualValues(t, want, usage.WindowWeekUsed)
	}
	if task.ID > 0 {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, task.ID).Error)
		assert.Equal(t, want, stored.Quota)
		assert.False(t, stored.BillingSettlePending)
		assert.Zero(t, stored.BillingPendingTarget)
		assert.False(t, stored.PrivateData.RefundPending)
	}
}

func failCodingSettlementOnce(t *testing.T, stage string) error {
	t.Helper()
	db := model.DB
	failure := errors.New("injected " + stage)
	const hook = "fail_coding_settlement_once"
	fired := false
	if stage == "lost commit" {
		require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
			// The final event now carries both the bucket snapshot and lease release.
			if event, ok := tx.Statement.Dest.(*model.CodingPlanGateCompensation); ok && event.Kind == "release_all" && !fired {
				fired = true
				require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
				tx.AddError(failure)
			}
		}))
		t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(hook)) })
	} else if stage == "event" || stage == "enqueue" {
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
			_, event := tx.Statement.Dest.(*model.CodingPlanUsageEvent)
			_, enqueue := tx.Statement.Dest.(*model.CodingPlanGateCompensation)
			if !fired && (stage == "event" && event || stage == "enqueue" && enqueue) {
				fired = true
				tx.AddError(failure)
			}
		}))
		t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(hook)) })
	} else {
		require.NoError(t, db.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
			_, balance := tx.Statement.Model.(*model.UserSubscription)
			_, projection := tx.Statement.Model.(*model.CodingPlanSeatUsage)
			_, intent := tx.Statement.Model.(*model.CodingPlanReservation)
			match := stage == "projection" && projection || stage == "intent" && intent ||
				stage == "balance" && balance
			if fired || !match {
				return
			}
			fired = true
			tx.AddError(failure)
		}))
		t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(hook)) })
	}
	return failure
}

func TestCodingPlanSettlementRecovery(t *testing.T) {
	for _, actual := range []int{0, 60, 100, 130} {
		for _, stage := range []string{"balance", "event", "enqueue", "intent"} {
			// Equal charges move the seat projection without an amount_used UPDATE.
			if actual == 100 && stage == "balance" {
				stage = "projection"
			}
			t.Run(strconv.Itoa(actual)+"/"+stage, func(t *testing.T) {
				session, task := codingSettlementFixture(t, "sqlite")
				failure := failCodingSettlementOnce(t, stage)
				require.ErrorIs(t, session.Settle(actual), failure)
				var r model.CodingPlanReservation
				require.NoError(t, model.DB.First(&r).Error)
				require.True(t, r.SettlementPending)
				assert.EqualValues(t, actual-100, r.SettlementDelta)
				assert.Equal(t, model.CodingReservationStatusReserved, r.Status)
				require.NoError(t, model.DB.Model(&r).Update("updated_at", 1).Error)
				n, err := model.SweepStaleCodingPlanReservations(0, 10)
				require.NoError(t, err)
				require.Zero(t, n)
				report, err := model.BuildCodingPlanLedgerReport(r.UserSubscriptionId)
				require.NoError(t, err)
				require.True(t, report.Ok)
				assert.EqualValues(t, 100, report.AmountUsed)
				assert.EqualValues(t, 1, report.EventCount)
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() { assert.NoError(t, model.RetryPendingCodingPlanSettlements(50)) })
				}
				wg.Go(func() {
					n, err := model.SweepStaleCodingPlanReservations(0, 10)
					assert.NoError(t, err)
					assert.Zero(t, n)
				})
				wg.Wait()
				checkCodingSettlement(t, task, actual, 2)
				assert.Zero(t, countLogs(t))
			})
		}
	}
}

func TestCodingPlanExecutionMarkerFailurePreventsDispatch(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	db := model.DB
	require.NoError(t, db.Exec("CREATE TRIGGER fail_execution BEFORE UPDATE OF execution_state ON coding_plan_reservations WHEN NEW.execution_state = 'executing' BEGIN SELECT RAISE(ABORT,'execution unavailable'); END").Error)
	info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "not-sent", TokenUnlimited: true}
	apiErr := PreConsumeBilling(codingFundingMatrixContext(sub), 10, info)
	require.NotNil(t, apiErr)
	assert.Nil(t, info.Billing)
	// 执行标记失败时请求未发送，准入已提交但必须立即回退，不能等孤儿回收。
	var r model.CodingPlanReservation
	require.NoError(t, db.First(&r).Error)
	assert.Equal(t, model.CodingReservationStatusRefunded, r.Status)
	assert.Empty(t, r.ExecutionState)
	assert.False(t, r.SettlementPending)
	var rec model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", "not-sent").First(&rec).Error)
	assert.Equal(t, "refunded", rec.Status)
	n, err := model.SweepStaleCodingPlanReservations(0, 1)
	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, db.Exec("DROP TRIGGER fail_execution").Error)
	require.Error(t, model.BeginCodingPlanExecution(r.RequestId))
	require.NoError(t, db.First(sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, usage)
	require.NoError(t, model.ReconcileCodingPlanLedger(sub.Id))
}

func TestSettleCodingPlanReservationIntentFailureMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, mode := range []string{"exit", "live"} {
			t.Run(dialect+"/"+mode, func(t *testing.T) {
				session, task := codingSettlementFixture(t, dialect)
				funding := session.funding.(*SubscriptionFunding)
				db := model.DB
				var attempts atomic.Int32
				const hook = "fail_coding_intents"
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
					values, ok := tx.Statement.Dest.(map[string]any)
					if ok && values["settlement_pending"] == true && attempts.Add(1) <= 2 {
						tx.AddError(errors.New("intent unavailable"))
					}
				}))
				t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(hook)) })
				sid := task.PrivateData.SubscriptionId
				if mode == "exit" {
					funding.stopCodingPlanReservationHeartbeat()
					require.ErrorIs(t, model.SettleCodingPlanReservation("recover", 30), model.ErrCodingPlanSettlementIntent)
					require.EqualValues(t, 2, attempts.Load())
					var r model.CodingPlanReservation
					require.NoError(t, db.First(&r).Error)
					require.Equal(t, "executing", r.ExecutionState)
					require.False(t, r.SettlementPending)
					require.NoError(t, db.Model(&r).Update("updated_at", model.GetDBTimestamp()-3*3600).Error)
					for range 2 {
						n, err := model.SweepStaleCodingPlanReservations(0, 1)
						require.NoError(t, err)
						require.Zero(t, n)
					}
					require.NoError(t, model.RefundCodingPlanSubscription("recover"))
					require.NoError(t, db.First(&r).Error)
					assert.Equal(t, "uncertain", r.ExecutionState)
					assert.Equal(t, model.CodingReservationStatusReserved, r.Status)
					assert.EqualValues(t, 100, r.ReservedQuota)
					assert.Zero(t, r.SettledAt)
					var rec model.SubscriptionPreConsumeRecord
					require.NoError(t, db.First(&rec).Error)
					assert.Equal(t, "consumed", rec.Status)
					report, err := model.BuildCodingPlanLedgerReport(sid)
					require.NoError(t, err)
					require.True(t, report.Ok)
					assert.EqualValues(t, 100, report.AmountUsed)
					assert.EqualValues(t, 1, report.EventCount)
					require.Len(t, report.Seats, 1)
					assert.EqualValues(t, 100, report.Seats[0].ProjectionReserved)
					assert.Zero(t, report.Seats[0].ProjectionSettled)
					usage, err := model.GetCodingPlanGateUsage(sid, 0, 0)
					require.NoError(t, err)
					assert.EqualValues(t, 100, usage.Window5hUsed)
					assert.EqualValues(t, 100, usage.WindowWeekUsed)
					assert.Equal(t, 1, usage.ConcurrencyActive)
					// Operator supplies the verified delta after restart.
					require.NoError(t, model.SettleCodingPlanReservation("recover", 30))
				} else {
					require.ErrorIs(t, session.Settle(130), model.ErrCodingPlanSettlementIntent)
					require.NotNil(t, funding.stopSettlementRetry)
					t.Cleanup(funding.stopSettlementRetry)
					assert.False(t, session.NeedsRefund())
					session.Refund(codingPlanFundingContext())
					require.Eventually(t, func() bool {
						var r model.CodingPlanReservation
						return db.First(&r).Error == nil && r.Status == model.CodingReservationStatusSettled
					}, 5*time.Second, 10*time.Millisecond)
					funding.stopSettlementRetry()
					assert.EqualValues(t, 3, attempts.Load())
				}
				checkCodingSettlement(t, task, 130, 2)
				require.NoError(t, model.SettleCodingPlanReservation("recover", 30))
				require.NoError(t, model.RetryPendingCodingPlanSettlements(10))
				checkCodingSettlement(t, task, 130, 2)
			})
		}
	}
}

func TestCodingPlanSettlementLostCommitAndLateReplay(t *testing.T) {
	for _, stage := range []string{"lost commit", "late"} {
		t.Run(stage, func(t *testing.T) {
			session, task := codingSettlementFixture(t, "sqlite")
			if stage == "late" {
				require.NoError(t, model.RefundCodingPlanSubscription("recover"))
				failure := failCodingSettlementOnce(t, "balance")
				require.ErrorIs(t, session.Settle(130), failure)
			} else {
				failure := failCodingSettlementOnce(t, stage)
				require.ErrorIs(t, session.Settle(130), failure)
				require.NoError(t, model.FlushCodingPlanGateCompensations(50))
				checkCodingSettlement(t, task, 130, 2)
				// A stale intent from a prior scan cannot reopen the committed charge.
				require.NoError(t, model.DB.Model(&model.CodingPlanReservation{}).Where("request_id = ?", "recover").
					Updates(map[string]any{"settlement_pending": true, "settlement_delta": 30}).Error)
			}
			require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
			require.NoError(t, model.FlushCodingPlanGateCompensations(50))
			wantEvents := 2
			if stage == "late" {
				wantEvents = 3
			}
			checkCodingSettlement(t, task, 130, wantEvents)
		})
	}
}

func TestCodingPlanTaskSettlementSubmissionRecovery(t *testing.T) {
	for _, tc := range []struct {
		mode              string
		submission, final int
	}{
		{"poll", 60, 130},
		{"equal", 60, 60},
		{"per-call", 100, 100},
		{"immediate", 60, 60},
		{"immediate-failure", 0, 0},
		{"local", 100, 100},
		{"local-failure", 60, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			session, task := codingSettlementFixture(t, "sqlite")
			db := model.DB
			ctx := t.Context()
			switch tc.mode {
			case "local", "local-failure":
				task.ExecutionMode = model.TaskExecutionModeLocal
			case "immediate":
				task.Status = model.TaskStatusSuccess
			case "immediate-failure":
				task.Status = model.TaskStatusFailure
			case "per-call":
				task.PrivateData.BillingContext.PerCallBilling = true
			}
			task.Quota = tc.submission
			task.PrivateData.BillingContext.ModelRatio = new(1.0)
			require.NoError(t, task.InsertWithContext(ctx))
			var r model.CodingPlanReservation
			require.NoError(t, db.First(&r).Error)
			require.True(t, r.SettlementPending)
			require.EqualValues(t, tc.submission-100, r.SettlementDelta)
			if tc.mode != "local" {
				failure := failCodingSettlementOnce(t, "event")
				require.ErrorIs(t, session.Settle(tc.submission), failure)
			}
			require.NoError(t, db.Model(&r).Update("updated_at", 1).Error)
			n, err := model.SweepStaleCodingPlanReservations(0, 1)
			require.NoError(t, err)
			require.Zero(t, n)
			switch tc.mode {
			case "local":
				// Worker completes before SettleBilling is ever called.
				apiduoSucceedLocalTask(ctx, task, "")
			case "local-failure":
				apiduoFailLocalTask(ctx, task, "failed")
			case "poll", "equal", "per-call":
				tokens := tc.final
				if tc.mode == "per-call" {
					tokens = 150
				}
				adaptor := &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: tokens}}
				require.NoError(t, updateVideoSingleTask(ctx, adaptor, &model.Channel{Id: 1}, task))
			}
			var stored model.Task
			require.NoError(t, db.First(&stored, task.ID).Error)
			assert.Equal(t, tc.submission, stored.Quota)
			assert.Equal(t, tc.mode == "poll", stored.BillingSettlePending)
			assert.Equal(t, tc.mode == "local-failure", stored.PrivateData.RefundPending)
			if strings.HasSuffix(tc.mode, "failure") {
				assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
			} else {
				assert.EqualValues(t, model.TaskStatusSuccess, stored.Status)
			}
			if tc.mode == "poll" {
				const hook = "coding_gate_check_after_settlement"
				pending := model.UserSubscription{CodingEnabled: true, CodingResetPending: true, CodingWindowGeneration: 1, CodingResetUsed: 1}
				require.NoError(t, db.Create(&pending).Error)
				compensation := model.CodingPlanGateCompensation{UserSubscriptionId: pending.Id, Kind: "release_concurrency", RequestId: "prior", EventKey: "release:prior"}
				require.NoError(t, db.Create(&compensation).Error)
				var stages []string
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
					// 候选 UNION 的子查询构造也会触发 GORM 回调，只记录实际执行的维护阶段。
					if tx.DryRun {
						return
					}
					switch tx.Statement.Dest.(type) {
					case *[]int:
						if _, ok := tx.Statement.Model.(*model.UserSubscription); !ok {
							return
						}
						if len(stages) != 0 {
							stages = append(stages, "recovery")
							break
						}
						require.NoError(t, db.First(&compensation, compensation.Id).Error)
						assert.Positive(t, compensation.ResolvedAt)
						var settled model.CodingPlanReservation
						require.NoError(t, db.First(&settled, r.Id).Error)
						assert.False(t, settled.SettlementPending)
						assert.EqualValues(t, tc.submission, settled.SettledQuota)
						stages = append(stages, "reset")
						return
					case *[]model.Task:
						require.NoError(t, db.First(&pending, pending.Id).Error)
						assert.False(t, pending.CodingResetPending)
						stages = append(stages, "task")
						return
					case *[]model.CodingPlanReservation:
						if len(stages) == 0 || stages[len(stages)-1] != "recovery" {
							return
						}
						stages = append(stages, "fast")
					case *model.CodingPlanGateCheck:
						stages = append(stages, "deep")
					default:
						return
					}
					var recovered model.CodingPlanReservation
					require.NoError(t, db.First(&recovered, r.Id).Error)
					assert.False(t, recovered.SettlementPending)
					assert.EqualValues(t, tc.final, recovered.SettledQuota)
					var completed model.Task
					require.NoError(t, db.First(&completed, task.ID).Error)
					assert.False(t, completed.BillingSettlePending)
					assert.Equal(t, tc.final, completed.Quota)
				}))
				runCodingPlanMaintenance(1)
				require.NoError(t, db.Callback().Query().Remove(hook))
				require.Equal(t, []string{"reset", "task", "recovery", "fast", "deep"}, stages)
				checkCodingSettlement(t, task, tc.final, 3)
				var submission model.CodingPlanUsageEvent
				require.NoError(t, db.Where("event_type = ?", "settle").First(&submission).Error)
				assert.EqualValues(t, tc.submission, submission.SettledDelta)
			} else {
				require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
				require.NoError(t, db.First(&r).Error)
				require.EqualValues(t, tc.submission, r.SettledQuota)
			}
			for range 2 {
				require.NoError(t, RetryPendingTaskSettlements(50))
				retryPendingTaskRefunds(ctx)
			}
			events := 2
			if tc.submission != tc.final {
				events++
			}
			require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
			checkCodingSettlement(t, task, tc.final, events)
			assert.EqualValues(t, events-1, countLogs(t))
			assertTaskInitial(t, task, tc.submission, tc.final)
			if tc.mode == "poll" {
				assert.Contains(t, getLastLog(t).Content, "Recalculated from tokens: tokens 130")
			}
		})
	}
}

func TestCodingPlanTaskSettlementTerminalCrash(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, target := range []int{0, 130} {
			t.Run(dialect+"/"+strconv.Itoa(target), func(t *testing.T) {
				session, task := codingSettlementFixture(t, dialect)
				expr := `u("units") == 100 ? tier("estimate", 100) : tier("final", u("units"))`
				task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
					ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), ExprVersion: 1, TaskUsageBilling: true,
					GroupRatio: 1, QuotaPerUnit: 1, UsageFacts: map[string]any{"units": float64(100)}, EstimatedTier: "estimate",
				}
				task.Quota = 60
				require.NoError(t, task.InsertWithContext(t.Context()))
				failure := failCodingSettlementOnce(t, "balance")
				require.ErrorIs(t, session.Settle(60), failure)
				loser := *task
				task.Status = model.TaskStatusSuccess
				result := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, UsageFacts: map[string]any{"units": float64(target)}}
				won, err := updatePolledTask(t.Context(), &mockAdaptor{}, task, model.TaskStatusInProgress, result)
				require.NoError(t, err)
				require.True(t, won)
				// No finalizeTerminalTask. Recovery must rely solely on committed rows.
				loser.Status = model.TaskStatusFailure
				prepareTaskFailureRefund(&loser)
				won, err = loser.UpdateWithStatus(model.TaskStatusInProgress)
				require.NoError(t, err)
				require.False(t, won)
				var stored model.Task
				require.NoError(t, model.DB.First(&stored, task.ID).Error)
				require.True(t, stored.BillingSettlePending)
				require.Equal(t, target, stored.BillingPendingTarget)
				require.EqualValues(t, model.TaskStatusSuccess, stored.Status)
				require.Equal(t, 60, stored.Quota)
				require.ErrorContains(t, RetryPendingTaskSettlements(50), "submission is not settled")
				require.Zero(t, countLogs(t))
				require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() { assert.NoError(t, RetryPendingTaskSettlements(50)) })
				}
				wg.Wait()
				require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
				checkCodingSettlement(t, task, target, 3)
				var final model.Task
				require.NoError(t, model.DB.First(&final, task.ID).Error)
				snapshot := final.PrivateData.BillingContext.TieredSnapshot
				require.NotNil(t, snapshot)
				assert.Equal(t, "final", snapshot.EstimatedTier)
				assert.Equal(t, float64(target), snapshot.UsageFacts["units"])
				require.EqualValues(t, 2, countLogs(t))
				assertTaskInitial(t, task, 60, target)
				log := getLastLog(t)
				require.NotNil(t, log)
				if target == 0 {
					assert.Equal(t, model.LogTypeRefund, log.Type)
					assert.Equal(t, 60, log.Quota)
				} else {
					assert.Equal(t, model.LogTypeConsume, log.Type)
					assert.Equal(t, 70, log.Quota)
				}
				assert.Equal(t, "Settled by the task usage expression", log.Content)
				assert.Equal(t, "recover", log.CodingOriginRequestId)
				assert.Equal(t, task.PrivateData.CodingSeatId, log.CodingSeatId)
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
				assert.Equal(t, "final", other["matched_tier"])
				assert.Equal(t, snapshot.UsageFacts, other["usage_facts"])
				assert.Equal(t, float64(60), other["pre_consumed_quota"])
				assert.Equal(t, float64(target), other["actual_quota"])
			})
		}
	}
}

func TestCodingPlanTaskSettlementAuditReplay(t *testing.T) {
	for _, tc := range []struct {
		name         string
		price        float64
		target, rows int
	}{
		{"fallback equal", 100, 100, 1},
		{"fallback clamped", 3_000_000_000, common.MaxQuota, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, task := codingSettlementFixture(t, "sqlite")
			expr := `u("tokens") > 0 ? tier("token", u("tokens")) : tier("fallback", u("count") * 1000)`
			task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
				ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), ExprVersion: 1, TaskUsageBilling: true,
				GroupRatio: 1, QuotaPerUnit: tc.price / 1000, UsageFacts: map[string]any{"count": float64(1), "tokens": float64(1)},
			}
			require.NoError(t, task.Insert())
			require.NoError(t, session.Settle(100))
			task.Status = model.TaskStatusSuccess
			won, err := updatePolledTask(t.Context(), &mockAdaptor{}, task, model.TaskStatusInProgress, &relaycommon.TaskInfo{UsageFacts: map[string]any{"tokens": float64(0)}})
			require.NoError(t, err)
			require.True(t, won)
			assert.Equal(t, tc.target != 100, task.BillingSettlePending)
			for range 2 {
				require.NoError(t, RetryPendingTaskSettlements(50))
			}
			require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("coding_event_kind <> 1").Order("id").Find(&logs).Error)
			assertTaskInitial(t, task, 100, tc.target)
			require.Len(t, logs, tc.rows)
			assert.Equal(t, model.LogTypeSystem, logs[0].Type)
			assert.Contains(t, logs[0].Other, "tokens_missing")
			if tc.rows == 2 {
				assert.Equal(t, tc.target-100, logs[1].Quota)
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(logs[1].Other, &other))
				admin, ok := other["admin_info"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{"op": "QuotaRound", "kind": "overflow", "clamped": float64(common.MaxQuota), "original": float64(3_000_000_000)}, admin["quota_saturation"])
			}
		})
	}
}

func TestCodingPlanTaskSettlementRefundFencesStaleCAS(t *testing.T) {
	for _, initial := range []int{0, 100} {
		t.Run(strconv.Itoa(initial), func(t *testing.T) {
			session, task := codingSettlementFixture(t, "sqlite")
			task.Quota = initial
			require.NoError(t, task.Insert())
			require.NoError(t, session.Settle(initial))
			stale := *task
			require.NoError(t, model.MarkTaskPendingSettlement(task, 130))
			pending, err := model.ListPendingTaskSettlements(1)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			require.True(t, RefundTaskQuota(t.Context(), task, "cancelled"))
			adaptor := &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 130}}
			require.NoError(t, updateVideoSingleTask(t.Context(), adaptor, &model.Channel{Id: 1}, &stale))
			assert.EqualValues(t, model.TaskStatusInProgress, stale.Status)
			assert.True(t, stale.PrivateData.FundingRefunded)
			_, err = pending[0].SettleQuota(t.Context(), 130)
			require.ErrorContains(t, err, "invalid task settlement state")
			require.NoError(t, RetryPendingTaskSettlements(50))
			events := 2
			if initial > 0 {
				events++
			}
			checkCodingSettlement(t, task, 0, events)
		})
	}
}

func TestCodingPlanTaskSettlementInsertRollback(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			session, task := codingSettlementFixture(t, dialect)
			if dialect == "sqlite" {
				require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT,'insert failed'); END").Error)
				require.ErrorContains(t, task.Insert(), "insert failed")
			} else {
				other := &model.Task{TaskID: "unrelated"}
				require.NoError(t, model.DB.Create(other).Error)
				task.ID = other.ID
				require.Error(t, task.Insert())
			}
			var r model.CodingPlanReservation
			require.NoError(t, model.DB.First(&r).Error)
			assert.False(t, r.SettlementPending)
			assert.Equal(t, model.CodingReservationStatusReserved, r.Status)
			session.Refund(codingPlanFundingContext())
			require.Eventually(t, func() bool {
				usage, err := model.GetCodingPlanGateUsage(r.UserSubscriptionId, 0, 0)
				return err == nil && usage.ConcurrencyActive == 0 && usage.Window5hUsed == 0
			}, 3*time.Second, 10*time.Millisecond)
			require.NoError(t, model.DB.First(&r).Error)
			assert.Equal(t, model.CodingReservationStatusRefunded, r.Status)
			var count int64
			require.NoError(t, model.DB.Model(&model.Task{}).Where("task_id = ?", task.TaskID).Count(&count).Error)
			assert.Zero(t, count)
			report, err := model.BuildCodingPlanLedgerReport(r.UserSubscriptionId)
			require.NoError(t, err)
			require.True(t, report.Ok)
			assert.Zero(t, report.AmountUsed)
			assert.EqualValues(t, 2, report.EventCount)
			require.Len(t, report.Seats, 1)
			assert.Zero(t, report.Seats[0].ProjectionReserved)
			assert.Zero(t, report.Seats[0].ProjectionSettled)
			usage, err := model.GetCodingPlanGateUsage(r.UserSubscriptionId, 0, 0)
			require.NoError(t, err)
			assert.Zero(t, usage)
		})
	}
}

func TestCodingPlanTaskSettlementLostInsertCommitMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, order := range []string{"cleanup-first", "settle-first"} {
			t.Run(dialect+"/"+order, func(t *testing.T) {
				session, task := codingSettlementFixture(t, dialect)
				task.Quota = 60
				db := model.DB
				lost := errors.New("task commit acknowledgement lost")
				const hook = "lose_task_commit_ack"
				require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*model.TaskBillingLogOutbox); ok && tx.Error == nil {
						require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
						tx.AddError(lost)
					}
				}))
				t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(hook)) })
				require.ErrorIs(t, task.InsertWithContext(t.Context()), lost)
				require.Positive(t, task.ID)
				if order == "cleanup-first" {
					require.NoError(t, session.funding.Refund())
					var r model.CodingPlanReservation
					require.NoError(t, db.First(&r).Error)
					assert.True(t, r.SettlementPending)
					assert.EqualValues(t, -40, r.SettlementDelta)
					assert.Equal(t, model.CodingReservationStatusReserved, r.Status)
				}
				require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
				checkCodingSettlement(t, task, 60, 2)
				require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 100))
				assertTaskInitial(t, task, 60, 60)
				var before, after []model.CodingPlanGateCompensation
				require.NoError(t, db.Order("id").Find(&before).Error)
				require.NoError(t, session.funding.Refund())
				require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
				require.NoError(t, db.Order("id").Find(&after).Error)
				assert.Equal(t, before, after)
				checkCodingSettlement(t, task, 60, 2)
			})
		}
	}
}

func TestCodingPlanSettlementRetryRotation(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_post BEFORE INSERT ON coding_plan_usage_events WHEN NEW.event_type = 'settle' BEGIN SELECT RAISE(ABORT,'event unavailable'); END").Error)
	var sessions []*BillingSession
	for _, id := range []string{"blocked", "ready"} {
		session, apiErr := NewBillingSession(codingFundingMatrixContext(sub), &relaycommon.RelayInfo{UserId: user.Id, RequestId: id, TokenUnlimited: true}, 10)
		require.Nil(t, apiErr)
		sessions = append(sessions, session)
	}
	for _, session := range sessions {
		require.ErrorContains(t, session.Settle(13), "event unavailable")
	}
	require.ErrorContains(t, model.RetryPendingCodingPlanSettlements(1), "blocked")
	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_post").Error)
	require.NoError(t, model.RetryPendingCodingPlanSettlements(1))
	var pending []model.CodingPlanReservation
	require.NoError(t, model.DB.Where("settlement_pending = ?", true).Find(&pending).Error)
	require.Len(t, pending, 1)
	assert.Equal(t, "blocked", pending[0].RequestId)
	require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 26, sub.AmountUsed)
}

func TestCodingPlanGateMaintenanceAfterRedisLoss(t *testing.T) {
	_, sub := setupCodingPlanFundingTest(t)
	initCodingPlanMaintenanceTestDB(t)
	req := model.CodingPlanAdmissionRequest{UserId: sub.UserId, SubscriptionId: sub.Id, RequestId: "in-flight", TokenId: 7, Amount: 18}
	_, err := model.PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
	runCodingPlanMaintenance(1)
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.False(t, sub.CodingGateRecovery)
	usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 18, usage.Window5hUsed)
	assert.EqualValues(t, 18, usage.WindowWeekUsed)
	assert.Equal(t, 1, usage.ConcurrencyActive)
}

func TestCodingPlanMaintenanceCoordinatorMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			_, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
			db, ctx := model.DB, t.Context()
			require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}, &model.Task{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&model.SystemTaskLock{}, &model.Task{})) })
			_, err := model.PreConsumeCodingPlanSubscription(model.CodingPlanAdmissionRequest{UserId: sub.UserId, SubscriptionId: sub.Id, RequestId: "orphan", Amount: 5})
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.CodingPlanReservation{}).Where("request_id = ?", "orphan").UpdateColumn("updated_at", common.GetTimestamp()-10000).Error)
			require.NoError(t, common.RDB.FlushDB(ctx).Err())

			intent := model.CodingPlanGateRebuildOp{OperationId: "leader-recovery", State: "pending", UserSubscriptionId: sub.Id, StartedAt: common.GetTimestamp() - 120,
				Payload: `{"event_id":"leader-audit","action":"coding_plan.gate_rebuild","other":{"op":{"action":"coding_plan.gate_rebuild","params":{"operation_id":"leader-recovery","user_subscription_id":1}}}}`}
			require.NoError(t, db.Create(&intent).Error)
			type counts struct{ bootstrap, reaper, maintenance atomic.Int32 }
			var calls [2]counts
			var nodes [2]*codingMaintenanceCoordinator
			var wg sync.WaitGroup
			for i := range nodes {
				nodes[i] = &codingMaintenanceCoordinator{owner: "node-" + strconv.Itoa(i), run: func(term context.Context, _ *codingMaintenanceProgress) {
					calls[i].bootstrap.Add(1)
					_, err := model.EnsureCodingPlanGateRecoveryStateContext(term)
					assert.NoError(t, err)
					var cursor model.CodingPlanSweepCursor
					runCodingPlanReservationReaperOnce(term, &cursor)
					calls[i].reaper.Add(1)
					runCodingPlanMaintenanceContext(term, 1, &model.CodingPlanQueueMonitor{})
					calls[i].maintenance.Add(1)
					<-term.Done()
				}}
				defer nodes[i].stop()
				wg.Go(func() {
					ready := make(chan struct{})
					nodes[i].poll(ctx, sync.OnceFunc(func() { close(ready) }))
					<-ready
				})
			}
			wg.Wait()
			winner := 0
			if nodes[0].term == nil {
				winner = 1
			}
			first, second := nodes[winner], nodes[1-winner]
			require.NotNil(t, first.term)
			require.Nil(t, second.term)
			assert.Equal(t, first.owner, second.status.Load().holder)
			assertCalls := func(i int, n int32) {
				require.Eventually(t, func() bool { return calls[i].maintenance.Load() == n }, 5*time.Second, time.Millisecond)
				assert.Equal(t, n, calls[i].bootstrap.Load())
				assert.Equal(t, n, calls[i].reaper.Load())
				assert.Equal(t, n, calls[i].maintenance.Load())
			}
			assertCalls(winner, 1)
			assertCalls(1-winner, 0)
			require.NoError(t, db.First(&intent, intent.Id).Error)
			assert.Equal(t, "pending_verification", intent.State)
			var row model.CodingPlanReservation
			require.NoError(t, db.Where("request_id = ?", "orphan").First(&row).Error)
			assert.Equal(t, model.CodingReservationStatusRefunded, row.Status)
			require.NoError(t, db.First(sub, sub.Id).Error)
			assert.False(t, sub.CodingGateRecovery)
			first.poll(ctx, func() {})
			assertCalls(winner, 1)
			require.NoError(t, db.Model(&model.SystemTaskLock{}).Where("type = ?", model.CodingPlanMaintenanceType).UpdateColumn("locked_until", common.GetTimestamp()-1).Error)
			ready := make(chan struct{})
			second.poll(ctx, sync.OnceFunc(func() { close(ready) }))
			<-ready
			require.NotNil(t, second.term)
			first.poll(ctx, func() {})
			require.ErrorIs(t, first.term.Err(), context.Canceled)
			first.poll(ctx, func() {})
			assertCalls(winner, 1)
			assertCalls(1-winner, 1)
			require.NoError(t, second.term.Err())
			assert.Equal(t, second.owner, first.status.Load().holder)
			second.stop()
			ready = make(chan struct{})
			first.poll(ctx, sync.OnceFunc(func() { close(ready) }))
			<-ready
			assertCalls(winner, 2)
			assertCalls(1-winner, 1)
			var total int64
			require.NoError(t, db.Model(&model.AuditOutbox{}).Where("event_id = ?", "leader-audit").Count(&total).Error)
			assert.EqualValues(t, 1, total)
		})
	}
}

func TestCodingPlanMaintenanceNoLeaderWarning(t *testing.T) {
	var c codingMaintenanceCoordinator
	start := time.Now()
	assert.False(t, c.noLeaderWarning(start))
	assert.False(t, c.noLeaderWarning(start.Add(model.CodingPlanMaintenanceTTL-time.Second)))
	end := start.Add(model.CodingPlanMaintenanceTTL)
	assert.True(t, c.noLeaderWarning(end))
	assert.False(t, c.noLeaderWarning(end.Add(time.Second)))
	assert.True(t, c.noLeaderWarning(end.Add(time.Minute)))
}

func TestCodingPlanMaintenanceConcurrentStart(t *testing.T) {
	setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTaskLock{}))
	require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
	master := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = master })
	var c codingMaintenanceCoordinator
	var starts atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			c.start("standby", func(ctx context.Context, progress *codingMaintenanceProgress) {
				starts.Add(1)
				runCodingPlanWorkers(ctx, progress)
			})
		})
	}
	wg.Wait()
	t.Cleanup(func() { c.shutdown(); <-c.stopped })
	require.Eventually(t, func() bool { return c.progress.ready.Load() > 0 }, 5*time.Second, time.Millisecond)
	require.EqualValues(t, 1, starts.Load())
	lease, err := model.GetCodingPlanMaintenanceLease(t.Context())
	require.NoError(t, err)
	assert.Equal(t, c.owner, lease.LockedBy)
	assert.Equal(t, map[string]any{"last_redis_probe_at": c.progress.probe.Load(), "last_gate_ready_at": c.progress.ready.Load(), "last_gate_recovery_at": int64(0), "last_maintenance_at": int64(0), "leader": c.owner, "locked_until": lease.LockedUntil, "is_leader": true}, c.instanceExtra()["coding_plan_maintenance"])
	var epoch model.CodingPlanGateEpoch
	require.NoError(t, model.DB.First(&epoch, 1).Error)
	require.NotEmpty(t, epoch.Epoch)
	assert.Equal(t, epoch.Epoch, common.RDB.Get(t.Context(), "coding:v4:gate:ready").Val())
	assert.False(t, common.IsMasterNode)
	c.shutdown()
	<-c.stopped
	lease, err = model.GetCodingPlanMaintenanceLease(t.Context())
	require.NoError(t, err)
	assert.Zero(t, lease)
	assert.Equal(t, map[string]any{"last_redis_probe_at": c.progress.probe.Load(), "last_gate_ready_at": c.progress.ready.Load(), "last_gate_recovery_at": int64(0), "last_maintenance_at": int64(0), "leader": "", "locked_until": int64(0), "is_leader": false}, c.instanceExtra()["coding_plan_maintenance"])
}

func TestCodingPlanMaintenanceInspections(t *testing.T) {
	assert.Empty(t, legacyCompensationAlert(model.LegacyCompensationReport{}))
	line := legacyCompensationAlert(model.LegacyCompensationReport{Total: 3, Subscriptions: 2, Kinds: map[string]int64{"set_window": 2}, NullKind: 1})
	for _, text := range []string{"pending=3", "subscriptions=2", `"set_window":2`, "null_kind=1", "fails closed", "rebuild"} {
		assert.Contains(t, line, text)
	}
	var m codingPlanMonitor
	now := time.Now()
	stats := model.CodingPlanRedisCapacity{Max: 192 << 20, Policy: "noeviction"}
	assert.Contains(t, m.capacityAlert(now, stats, nil), "193.47 MiB")
	assert.Empty(t, m.capacityAlert(now.Add(time.Minute), stats, nil))
	stats.Used = 180 << 20
	assert.Contains(t, m.capacityAlert(now.Add(2*time.Minute), stats, nil), "CRITICAL")
	assert.Empty(t, m.capacityAlert(now.Add(11*time.Minute), stats, nil))
	assert.Contains(t, m.capacityAlert(now.Add(12*time.Minute), stats, nil), "CRITICAL")
	stats.Max = 0
	assert.Empty(t, m.capacityAlert(now.Add(13*time.Minute), stats, nil))
	assert.Contains(t, m.capacityAlert(now.Add(14*time.Minute), stats, context.DeadlineExceeded), "unavailable")
}

func TestCodingPlanTaskSettlementLogOutboxMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			session, task := codingSettlementFixture(t, dialect)
			ctx, db := t.Context(), model.DB
			task.PrivateData.NodeName = "submit-node"
			task.Properties.UpstreamModelName = "mapped"
			require.NoError(t, task.Insert())
			require.NoError(t, session.Settle(100))
			task.Status = model.TaskStatusSuccess
			task.BillingSettlePending, task.BillingPendingTarget = true, 130
			task.PrivateData.Settlement = &model.TaskSettlementEvidence{Revision: task.BillingSettleRevision + 1, Reason: common.NewMessage("stored reason"), Saturation: map[string]any{"kind": "overflow"}}
			won, err := task.UpdateWithStatus(model.TaskStatusInProgress)
			require.NoError(t, err)
			require.True(t, won)
			const hook = "reject_task_log_intent"
			require.NoError(t, db.Callback().Create().After("gorm:create").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.TaskBillingLogOutbox); ok {
					tx.AddError(errors.New("reject intent"))
				}
			}))
			_, err = task.SettleQuota(ctx, 130)
			require.NoError(t, db.Callback().Create().Remove(hook))
			require.ErrorContains(t, err, "reject intent")
			pending, err := model.ListPendingTaskSettlements(1)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, 100, pending[0].Quota)
			assert.Equal(t, 130, pending[0].BillingPendingTarget)
			report, err := model.BuildCodingPlanLedgerReport(task.PrivateData.SubscriptionId)
			require.NoError(t, err)
			require.True(t, report.Ok)
			assert.EqualValues(t, 100, report.AmountUsed)
			assert.EqualValues(t, 2, report.EventCount)
			assert.EqualValues(t, 100, report.Seats[0].ProjectionSettled)
			var rows []model.TaskBillingLogOutbox
			require.NoError(t, db.Where("event_key LIKE ?", "task_delta:%").Find(&rows).Error)
			require.Empty(t, rows)

			sid := task.PrivateData.SubscriptionId
			require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sid).UpdateColumn("coding_window_5h_quota", 130).Error)
			next := model.CodingPlanAdmissionRequest{RequestId: "after-rollback", UserId: task.UserId, SubscriptionId: sid, TokenId: task.PrivateData.CodingTokenId, Amount: 1}
			_, err = model.PreConsumeCodingPlanSubscription(next)
			var gate *model.CodingPlanGateError
			require.ErrorAs(t, err, &gate)
			require.Equal(t, codingplan.CodeGateUnavailable, gate.Code)

			// Simulate exit after commit, before the service can contact the log database.
			stale := pending[0]
			stale.PrivateData.NodeName = "wrong"
			stale.PrivateData.Settlement = nil
			stale.PrivateData.BillingContext = nil
			stale.Properties = model.Properties{OriginModelName: "wrong"}
			delta, err := stale.SettleQuota(ctx, 130)
			require.NoError(t, err)
			assert.Equal(t, 30, delta)
			checkCodingSettlement(t, task, 130, 3)
			_, err = model.PreConsumeCodingPlanSubscription(next)
			require.ErrorAs(t, err, &gate)
			require.Equal(t, codingplan.Code5hWindowExhausted, gate.Code)
			require.Zero(t, countLogs(t))
			require.NoError(t, db.Where("event_key LIKE ?", "task_delta:%").Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.Zero(t, rows[0].DeliveredAt)
			assert.Contains(t, string(rows[0].Payload), "submit-node")
			assert.NotContains(t, string(rows[0].Payload), "wrong")
			require.NoError(t, RecalculateTaskQuota(ctx, &pending[0], 130, common.NewMessage("replay")))
			require.NoError(t, RecalculateTaskQuota(ctx, &pending[0], 130, common.NewMessage("again")))
			require.EqualValues(t, 2, countLogs(t))
			assertTaskInitial(t, task, 100, 130)
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, rows[0].EventKey, log.RequestId)
			assert.LessOrEqual(t, len(log.RequestId), 64)
			assert.Equal(t, model.LogTypeConsume, log.Type)
			assert.Equal(t, 30, log.Quota)
			assert.Equal(t, "stored reason", log.Content)
			assert.Equal(t, "test-model", log.ModelName)
			assert.Equal(t, task.PrivateData.SubscriptionId, log.CodingSubscriptionId)
			assert.Equal(t, task.PrivateData.CodingSeatId, log.CodingSeatId)
			assert.Equal(t, task.PrivateData.CodingTokenId, log.CodingTokenId)
			assert.Equal(t, "recover", log.CodingOriginRequestId)
			assert.Equal(t, 2, log.CodingEventKind)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			assert.Equal(t, true, other["task_billing_adjustment"])
			assert.Equal(t, float64(100), other["pre_consumed_quota"])
			assert.Equal(t, float64(130), other["actual_quota"])
			require.Contains(t, other, "admin_info")
			assert.Equal(t, map[string]any{"kind": "overflow"}, other["admin_info"].(map[string]any)["quota_saturation"])
			assert.Contains(t, log.Other, "submit-node")
			assert.Contains(t, log.Other, "mapped")
			require.NoError(t, db.Where("event_key LIKE ?", "task_delta:%").Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.Positive(t, rows[0].DeliveredAt)
			assert.Equal(t, 1, rows[0].Attempts)

			// Lose the acknowledgement after the insert. The lease fences a live peer.
			delta, err = pending[0].SettleQuotaWithLog(ctx, 100, common.NewMessage("refund"), &common.QuotaClamp{Op: "QuotaRound", Kind: common.QuotaClampOverflow, Original: 1e12, Clamped: common.MaxQuota})
			require.NoError(t, err)
			assert.Equal(t, -30, delta)
			model.LOG_DB = nil
			err = model.FlushTaskBillingLogs(ctx, 1)
			model.LOG_DB = db
			require.ErrorContains(t, err, "unavailable")
			var row model.TaskBillingLogOutbox
			require.NoError(t, db.Order("id desc").First(&row).Error)
			assert.NotEqual(t, log.RequestId, row.EventKey)
			assert.Equal(t, 1, row.Attempts)
			assert.Positive(t, row.NextRetryAt-row.CreatedAt)
			assert.NotEmpty(t, row.LastError)
			assert.Zero(t, row.ClaimUntil)
			assert.Zero(t, row.DeliveredAt)
			require.NoError(t, model.FlushTaskBillingLogs(ctx, 1))
			require.EqualValues(t, 2, countLogs(t))
			require.NoError(t, db.Model(&row).Update("next_retry_at", 0).Error)
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
				if fields, ok := tx.Statement.Dest.(map[string]any); ok && fields["delivered_at"] != nil {
					tx.AddError(errors.New("lost ack"))
				}
			}))
			err = model.FlushTaskBillingLogs(ctx, 1)
			require.NoError(t, db.Callback().Update().Remove(hook))
			require.ErrorContains(t, err, "lost ack")
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Zero(t, row.DeliveredAt)
			assert.Positive(t, row.ClaimUntil)
			require.NoError(t, model.FlushTaskBillingLogs(ctx, 1))
			require.EqualValues(t, 3, countLogs(t))
			require.NoError(t, db.Model(&row).Update("claim_until", common.GetTimestamp()-1).Error)
			require.NoError(t, model.FlushTaskBillingLogs(ctx, 1))
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Positive(t, row.DeliveredAt)
			assert.Equal(t, 3, row.Attempts)
			assert.Empty(t, row.LastError)
			require.EqualValues(t, 3, countLogs(t))
			refund := getLastLog(t)
			require.NotNil(t, refund)
			assert.Equal(t, model.LogTypeRefund, refund.Type)
			assert.Equal(t, 30, refund.Quota)
			assert.Equal(t, row.EventKey, refund.RequestId)
			assert.Contains(t, refund.Other, "quota_saturation")

			// Same direction and amount as revision one, but a different transition.
			_, err = pending[0].SettleQuota(ctx, 130)
			require.NoError(t, err)
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() { assert.NoError(t, model.FlushTaskBillingLogs(ctx, 10)) })
			}
			wg.Wait()
			require.EqualValues(t, 4, countLogs(t))
			require.NoError(t, db.Where("event_key LIKE ?", "task_delta:%").Order("id").Find(&rows).Error)
			require.Len(t, rows, 3)
			assert.Equal(t, 1, rows[2].Attempts)
			assert.NotEqual(t, log.RequestId, rows[2].EventKey)
			assert.Positive(t, rows[2].DeliveredAt)
			n, age, err := model.TaskBillingLogBacklog(ctx)
			require.NoError(t, err)
			assert.Zero(t, n)
			assert.Zero(t, age)
		})
	}
}

func TestCodingPlanTaskSettlementFundingOutboxMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			session, coding := codingSettlementFixture(t, dialect)
			require.NoError(t, session.Settle(100))
			userID := coding.UserId
			ctx, db := t.Context(), model.DB
			common.RedisEnabled = false
			seedSubscription(t, 501, userID, 1000, 100)
			for i, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
				id := 501 + i
				seedToken(t, id, userID, "sk-change-me-"+strconv.Itoa(i), 500)
				task := makeTask(userID, 1, 100, id, source, 501)
				task.BillingSettlePending, task.BillingPendingTarget = true, 125
				require.NoError(t, db.Create(task).Error)
				wallet := getUserQuota(t, userID)
				used := getChannelUsedQuota(t, 1)
				const hook = "reject_funding_log"
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Model.(*model.TaskBillingLogOutbox); ok {
						tx.AddError(errors.New("reject intent"))
					}
				}))
				err := RecalculateTaskQuota(ctx, task, 125, common.NewMessage("retry"))
				require.NoError(t, db.Callback().Create().Remove(hook))
				require.ErrorContains(t, err, "reject intent")
				assert.Equal(t, wallet, getUserQuota(t, userID))
				assert.EqualValues(t, 100, getSubscriptionUsed(t, 501))
				assert.Equal(t, 500, getTokenRemainQuota(t, id))
				assert.Equal(t, used, getChannelUsedQuota(t, 1))
				var stored model.Task
				require.NoError(t, db.First(&stored, task.ID).Error)
				assert.Equal(t, 100, stored.Quota)
				require.True(t, stored.BillingSettlePending)
				assert.Equal(t, 125, stored.BillingPendingTarget)
				model.LOG_DB = nil
				err = RecalculateTaskQuota(ctx, &stored, 125, common.NewMessage("retry"))
				model.LOG_DB = db
				require.NoError(t, err)
				assert.Equal(t, 475, getTokenRemainQuota(t, id))
				assert.Equal(t, used+25, getChannelUsedQuota(t, 1))
				if source == BillingSourceWallet {
					assert.Equal(t, wallet-25, getUserQuota(t, userID))
				} else {
					assert.Equal(t, wallet, getUserQuota(t, userID))
					assert.EqualValues(t, 125, getSubscriptionUsed(t, 501))
				}
				var intent model.TaskBillingLogOutbox
				require.NoError(t, db.Where("task_id = ?", stored.ID).First(&intent).Error)
				assert.Zero(t, intent.DeliveredAt)
				assert.Equal(t, 1, intent.Attempts)
				assert.Positive(t, intent.NextRetryAt)
				require.NoError(t, db.Model(&intent).Update("next_retry_at", 0).Error)
				require.NoError(t, RecalculateTaskQuota(ctx, &stored, 125, common.NewMessage("ignored")))
				log := getLastLog(t)
				require.NotNil(t, log)
				assert.Equal(t, "test_token", log.TokenName)
				assert.Equal(t, "retry", log.Content)
				assert.Equal(t, 25, log.Quota)
				assert.Equal(t, intent.EventKey, log.RequestId)
				assert.EqualValues(t, i+1, countLogs(t))
			}
		})
	}
}

func TestCodingPlanTaskSettlementSlowLogMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			session, task := codingSettlementFixture(t, dialect)
			require.NoError(t, session.Settle(100))
			ctx, db := t.Context(), model.DB
			batch := make([]model.Task, 50)
			for i := range batch {
				row := makeTask(task.UserId, 1, 10, 0, BillingSourceWallet, 0)
				row.TaskID = "slow-log-" + strconv.Itoa(i)
				row.Status, row.BillingSettlePending, row.BillingPendingTarget = model.TaskStatusSuccess, true, 12
				batch[i] = *row
			}
			require.NoError(t, db.Create(&batch).Error)
			const hook = "slow_task_logs"
			var calls atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.Log); !ok {
					return
				}
				if calls.Add(1) == 1 {
					close(entered)
				}
				select {
				case <-release:
				case <-tx.Statement.Context.Done():
					tx.AddError(tx.Statement.Context.Err())
				}
			}))
			require.NoError(t, common.RDB.FlushDB(ctx).Err())
			var progress codingMaintenanceProgress
			var queues model.CodingPlanQueueMonitor
			start := time.Now()
			progress.maintain(ctx, 1, &queues)
			elapsed := time.Since(start)
			require.Less(t, elapsed, 10*time.Second)
			require.Zero(t, calls.Load())
			require.Positive(t, progress.ready.Load())
			require.Positive(t, progress.recovery.Load())
			require.Positive(t, progress.maintenance.Load())
			checkCodingSettlement(t, task, 100, 2)
			pending, _, err := model.TaskBillingLogBacklog(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 50, pending)
			done := make(chan error, 1)
			go func() { done <- model.FlushTaskBillingLogs(ctx, 100) }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("log worker failed to claim")
			}
			require.NoError(t, common.RDB.FlushDB(ctx).Err())
			progress.maintain(ctx, 2, &queues)
			ready, err := model.CodingPlanGateReady(ctx)
			require.NoError(t, err)
			require.True(t, ready)
			checkCodingSettlement(t, task, 100, 2)
			close(release)
			require.NoError(t, <-done)
			require.NoError(t, db.Callback().Query().Remove(hook))
			require.NoError(t, model.FlushTaskBillingLogs(ctx, 100))
			assert.EqualValues(t, 50, countLogs(t))
			var unique int64
			require.NoError(t, db.Model(&model.Log{}).Distinct("request_id").Count(&unique).Error)
			assert.EqualValues(t, 50, unique)
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.Log); ok {
					<-tx.Statement.Context.Done()
					tx.AddError(tx.Statement.Context.Err())
				}
			}))
			client, disconnect := context.WithCancel(ctx)
			disconnect()
			var current model.Task
			require.NoError(t, db.First(&current, batch[0].ID).Error)
			require.False(t, current.BillingSettlePending)
			require.Equal(t, 12, current.Quota)
			start = time.Now()
			err = RecalculateTaskQuota(client, &current, 13, common.NewMessage("polling"))
			immediate := time.Since(start)
			require.NoError(t, db.Callback().Query().Remove(hook))
			require.NoError(t, err)
			require.Less(t, immediate, 1500*time.Millisecond)
			var retry model.TaskBillingLogOutbox
			require.NoError(t, db.Where("delivered_at = 0").First(&retry).Error)
			assert.Equal(t, 1, retry.Attempts)
			assert.Zero(t, retry.ClaimUntil)
			assert.NotEmpty(t, retry.LastError)
			require.NoError(t, db.Model(&retry).UpdateColumn("next_retry_at", 0).Error)
			for range 2 {
				require.NoError(t, model.FlushTaskBillingLogs(ctx, 100))
			}
			assert.EqualValues(t, 51, countLogs(t))
			t.Logf("50 settlements + gate recovery=%v inline writes=0 unique=%d disconnected poll=%v delivered=51", elapsed, unique, immediate)
		})
	}
}

func TestCodingPlanMaintenanceCapabilityMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			_, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
			db, ctx := model.DB, t.Context()
			require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&model.SystemTaskLock{})) })
			idle := func() {}
			run := func(ctx context.Context, p *codingMaintenanceProgress) {
				p.ensureGate(ctx)
				<-ctx.Done()
			}
			offline := func(context.Context) error { return errors.New("Redis offline") }
			a := &codingMaintenanceCoordinator{owner: "a", run: run, probe: offline}
			b := &codingMaintenanceCoordinator{owner: "b", run: run}
			defer a.stop()
			defer b.stop()
			common.RedisEnabled = false
			a.poll(ctx, idle)
			assert.Nil(t, a.cancel)
			common.RedisEnabled = true
			a.poll(ctx, idle)
			require.True(t, a.cooldown.After(time.Now()))
			b.poll(ctx, idle)
			require.Eventually(t, func() bool { return b.progress.ready.Load() > 0 }, 3*time.Second, time.Millisecond)
			require.NotNil(t, b.cancel)
			b.probe = offline
			b.poll(ctx, idle)
			require.NotNil(t, b.cancel)
			b.poll(ctx, idle)
			require.Nil(t, b.cancel)
			assert.False(t, b.lastProbeWarn.IsZero())
			lease, err := model.GetCodingPlanMaintenanceLease(ctx)
			require.NoError(t, err)
			require.Zero(t, lease)
			b.lastSeen = time.Now().Add(-model.CodingPlanMaintenanceTTL)
			b.poll(ctx, idle)
			warn := b.lastWarn
			assert.False(t, warn.IsZero())
			b.poll(ctx, idle)
			assert.Equal(t, warn, b.lastWarn)
			require.NoError(t, common.RDB.FlushDB(ctx).Err())
			a.probe, b.probe = nil, nil
			b.poll(ctx, idle)
			assert.Nil(t, b.cancel)
			a.cooldown = time.Time{}
			a.poll(ctx, idle)
			require.Eventually(t, func() bool { return a.progress.ready.Load() > 0 }, 3*time.Second, time.Millisecond)
			b.poll(ctx, idle)
			require.Equal(t, a.owner, b.status.Load().holder)
			assert.Nil(t, b.cancel)
			require.NoError(t, common.RDB.FlushDB(ctx).Err())
			require.NoError(t, common.RDB.Set(ctx, "coding:v4:gate:bootstrap", "unavailable", time.Minute).Err())
			for range codingFailureLimit {
				require.False(t, a.progress.ensureGate(ctx))
			}
			a.poll(ctx, idle)
			require.NoError(t, common.RDB.FlushDB(ctx).Err())
			require.Nil(t, a.cancel)
			b.cooldown = time.Time{}
			b.progress.ready.Store(0)
			b.poll(ctx, idle)
			require.NotNil(t, b.cancel)
			require.Eventually(t, func() bool { return b.progress.ready.Load() > 0 }, 3*time.Second, time.Millisecond)
			a.poll(ctx, idle)
			require.Equal(t, b.owner, a.status.Load().holder)
			b.stop()

			_, err = model.PreConsumeCodingPlanSubscription(model.CodingPlanAdmissionRequest{UserId: sub.UserId, SubscriptionId: sub.Id, RequestId: "sql-reap", Amount: 1})
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.CodingPlanReservation{}).Where("request_id = ?", "sql-reap").UpdateColumn("updated_at", 1).Error)
			require.NoError(t, db.Delete(&model.CodingPlanGateEpoch{}, 1).Error)
			common.RedisEnabled = false
			sqlOnly := &codingMaintenanceCoordinator{owner: "sql", run: runCodingPlanWorkers}
			defer sqlOnly.stop()
			sqlOnly.poll(ctx, idle)
			require.NotNil(t, sqlOnly.cancel)
			require.Eventually(t, func() bool {
				var r model.CodingPlanReservation
				return db.Where("request_id = ?", "sql-reap").First(&r).Error == nil && r.Status == model.CodingReservationStatusRefunded
			}, 3*time.Second, 10*time.Millisecond)
			sqlOnly.stop()
			assert.Zero(t, sqlOnly.progress.probe.Load())
			assert.Zero(t, sqlOnly.progress.ready.Load())
		})
	}
}

func TestCodingPlanMaintenanceSlowBootstrap(t *testing.T) {
	setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTaskLock{}))
	require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
	var c codingMaintenanceCoordinator
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		c.start("slow", func(ctx context.Context, p *codingMaintenanceProgress) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
			p.ensureGate(ctx)
			<-ctx.Done()
		})
		close(returned)
	}()
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("bootstrap not started")
	}
	defer func() { c.shutdown(); <-c.stopped }()
	select {
	case <-returned:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("startup waited for bootstrap")
	}
	ready, err := model.CodingPlanGateReady(t.Context())
	require.NoError(t, err)
	assert.False(t, ready)
	close(release)
	require.Eventually(t, func() bool { return c.progress.ready.Load() > 0 }, 3*time.Second, time.Millisecond)
	ready, err = model.CodingPlanGateReady(t.Context())
	require.NoError(t, err)
	assert.True(t, ready)
}

func assertTaskInitial(t *testing.T, task *model.Task, initial, net int) {
	t.Helper()
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("coding_event_kind = 1").Find(&logs).Error)
	require.Len(t, logs, 1)
	l := logs[0]
	assert.Equal(t, model.LogTypeConsume, l.Type)
	assert.Equal(t, initial, l.Quota)
	assert.Equal(t, "recover", l.RequestId)
	assert.Equal(t, l.RequestId, l.CodingOriginRequestId)
	assert.Equal(t, task.PrivateData.CodingSeatId, l.CodingSeatId)
	assert.Equal(t, task.PrivateData.CodingTokenId, l.CodingTokenId)
	assert.Equal(t, task.PrivateData.SubscriptionId, l.CodingSubscriptionId)
	used, requests := getUserUsageAccounting(t, task.UserId)
	assert.Equal(t, net, used)
	assert.Equal(t, 1, requests)
	assert.EqualValues(t, net, getChannelUsedQuota(t, task.GetBillingChannelId()))
}

func TestCodingPlanTaskSettlementInitialRefundMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, source := range []string{BillingSourceWallet, BillingSourceSubscription, "coding"} {
			t.Run(dialect+"/"+source, func(t *testing.T) {
				session, task := codingSettlementFixture(t, dialect)
				db := model.DB
				common.BatchUpdateEnabled = true
				task.Quota = 60
				task.Status = model.TaskStatusSuccess
				if source != "coding" {
					require.NoError(t, session.Settle(100))
					seedSubscription(t, 501, task.UserId, 300, 60)
					task = makeTask(task.UserId, 1, 60, 0, source, 501)
					task.Status = model.TaskStatusSuccess
				}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
				c.Set(common.RequestIdKey, "recover")
				c.Set(common.UpstreamRequestIdKey, "vendor")
				c.Set("token_name", "display")
				c.Set("username", "owner")
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{RecordIpLog: new(source != "coding")})
				info := &relaycommon.RelayInfo{UserId: task.UserId, UsingGroup: task.Group, OriginModelName: "origin", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, IsModelMapped: true, UpstreamModelName: "mapped"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: "GENERATE"}}
				info.PriceData.ModelPrice, info.PriceData.Quota = 0.02, 60
				info.PriceData.AddOtherRatio("seconds", 5)
				info.RequestPluginSteps = []relaycommon.RequestPluginStep{{Instance: "audit-test"}}
				task.PrivateData.UpstreamKey = "sk-change-me"
				ctx := TaskSubmissionContext(c, info, task)
				const hook = "fail_task_intent"
				reject := func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*model.TaskBillingLogOutbox); ok {
						tx.AddError(errors.New("outbox failed"))
					}
				}
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, reject))
				require.ErrorContains(t, task.InsertWithContext(ctx), "outbox failed")
				require.NoError(t, db.Callback().Create().Remove(hook))
				require.False(t, task.SubmissionCommitted())
				used, calls := getUserUsageAccounting(t, task.UserId)
				require.Zero(t, used)
				require.Zero(t, calls)
				require.Zero(t, getChannelUsedQuota(t, 1))
				require.NoError(t, task.InsertWithContext(ctx))
				if source == "coding" {
					require.NoError(t, session.Settle(60))
				}
				used, calls = getUserUsageAccounting(t, task.UserId)
				assert.Equal(t, 60, used)
				assert.Equal(t, 1, calls)
				assert.EqualValues(t, 60, getChannelUsedQuota(t, 1))
				var first model.TaskBillingLogOutbox
				require.NoError(t, db.First(&first).Error)
				assert.NotContains(t, string(first.Payload), "sk-change-me")
				model.LOG_DB = nil
				LogTaskConsumption(c, info, task)
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, reject))
				require.False(t, RefundTaskQuota(ctx, task, "failed"))
				require.NoError(t, db.Callback().Create().Remove(hook))
				require.Equal(t, 60, getTaskQuota(t, task.ID))
				require.EqualValues(t, 60, getChannelUsedQuota(t, 1))
				require.True(t, RefundTaskQuota(ctx, task, "failed"))
				require.True(t, RefundTaskQuota(ctx, task, "duplicate"))
				model.LOG_DB = db
				require.Zero(t, getTaskQuota(t, task.ID))
				used, calls = getUserUsageAccounting(t, task.UserId)
				assert.Zero(t, used)
				assert.Equal(t, 1, calls)
				assert.Zero(t, getChannelUsedQuota(t, 1))
				require.Zero(t, countLogs(t))
				for range 2 {
					require.NoError(t, db.Model(&model.TaskBillingLogOutbox{}).Where("task_id = ?", task.ID).Updates(map[string]any{"next_retry_at": 0, "delivered_at": 0}).Error)
					require.NoError(t, model.FlushTaskBillingLogs(ctx, 100))
					LogTaskConsumption(c, info, task)
				}
				var logs []model.Log
				require.NoError(t, db.Order("id").Find(&logs).Error)
				require.Len(t, logs, 2)
				l := logs[0]
				assert.Equal(t, "recover", l.RequestId)
				assert.Equal(t, "vendor", l.UpstreamRequestId)
				assert.Equal(t, "owner", l.Username)
				assert.Equal(t, "display", l.TokenName)
				assert.Equal(t, "origin", l.ModelName)
				assert.Equal(t, task.Group, l.Group)
				assert.Equal(t, source == "coding", l.Ip == "")
				assert.Equal(t, "Action GENERATE, Billing parameters: seconds: 5.00", l.Content)
				for _, field := range []string{"task_sync", "/v1/videos", "billed_seconds", "mapped", "audit-test", "model_price"} {
					assert.Contains(t, l.Other, field)
				}
				assert.Equal(t, 60, l.Quota)
				assert.Equal(t, model.LogTypeRefund, logs[1].Type)
				assert.Equal(t, 60, logs[1].Quota)
				assert.Contains(t, logs[1].Other, "failed")
				assert.NotContains(t, logs[1].Other, "duplicate")
				if source == "coding" {
					assertTaskInitial(t, task, 60, 0)
					checkCodingSettlement(t, task, 0, 3)
					assert.Equal(t, task.PrivateData.CodingSeatId, logs[1].CodingSeatId)
					assert.Equal(t, "recover", logs[1].CodingOriginRequestId)
				}
			})
		}
	}
}
