package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

var trustTokenKeySeq atomic.Uint64

func uniqueTestTokenKey() string {
	seq := trustTokenKeySeq.Add(1)
	return "trusttok" + strconv.FormatInt(time.Now().UnixNano(), 16) + strconv.FormatUint(seq, 16)
}

// trustTokenTestBackend 三库测试夹具：未配置外部 DSN 时对应子测试 t.Skip。
// 真 Redis 只使用 TEST_REDIS_DB（未指定时默认 DB 13 测试专用库），绝不执行 FlushDB，只精确删除本测试键。
func trustTokenTestBackend(t *testing.T, dialect string, useRealRedis bool) *gorm.DB {
	t.Helper()
	prevGinMode := gin.Mode()
	gin.SetMode(gin.TestMode)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLogType := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis, prevRDB := common.RedisEnabled, common.RDB
	prevBatch, prevMemoryCache := common.BatchUpdateEnabled, common.MemoryCacheEnabled
	prevQuotaPerUnit := common.QuotaPerUnit
	prevTrust := operation_setting.GetQuotaSetting().TrustQuotaUSD
	prevMult := operation_setting.GetQuotaSetting().PreConsumeMultiplier
	prevQuotaRemind := common.QuotaRemindEnabled
	prevModelRatio := ratio_setting.ModelRatio2JSONString()
	prevCompRatio := ratio_setting.CompletionRatio2JSONString()
	prevBillingCfg := config.GlobalConfig.ExportAllConfigs()["billing_setting.billing_mode"]
	prevGroupRatio := ratio_setting.GroupRatio2JSONString()

	var db *gorm.DB
	var rdb *redis.Client
	t.Cleanup(func() {
		common.QuotaRemindEnabled = prevQuotaRemind
		operation_setting.GetQuotaSetting().TrustQuotaUSD = prevTrust
		operation_setting.GetQuotaSetting().PreConsumeMultiplier = prevMult
		common.QuotaPerUnit = prevQuotaPerUnit
		common.MemoryCacheEnabled = prevMemoryCache
		common.BatchUpdateEnabled = prevBatch
		common.RedisEnabled, common.RDB = prevRedis, prevRDB
		common.SetMainDatabaseType(prevMain)
		common.SetLogDatabaseType(prevLogType)
		_ = ratio_setting.UpdateModelRatioByJSONString(prevModelRatio)
		_ = ratio_setting.UpdateCompletionRatioByJSONString(prevCompRatio)
		_ = ratio_setting.UpdateGroupRatioByJSONString(prevGroupRatio)
		_ = config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": prevBillingCfg})
		var createdUIDs []int
		if db != nil {
			_ = db.Model(&model.User{}).Pluck("id", &createdUIDs).Error
		}
		if db != nil && dialect != "sqlite" {
			_ = db.Migrator().DropTable(
				&model.SubscriptionPreConsumeRecord{}, &model.SubscriptionPlan{}, &model.UserSubscription{},
				&model.Log{}, &model.Token{}, &model.User{},
			)
		}
		if db != nil {
			if sqlDB, closeErr := db.DB(); closeErr == nil {
				_ = sqlDB.Close()
			}
		}
		model.DB, model.LOG_DB = prevDB, prevLogDB
		_ = model.InitLogDB()
		if rdb != nil {
			ctx := context.Background()
			var cursor uint64
			for {
				keys, next, scanErr := rdb.Scan(ctx, cursor, "*trusttok*", 200).Result()
				if scanErr != nil {
					break
				}
				if len(keys) > 0 {
					_ = rdb.Del(ctx, keys...).Err()
				}
				cursor = next
				if cursor == 0 {
					break
				}
			}
			for _, uid := range createdUIDs {
				_ = rdb.Del(ctx, "user:"+strconv.Itoa(uid), "auth:user:fence:{"+strconv.Itoa(uid)+"}").Err()
			}
			_ = rdb.Close()
		}
		gin.SetMode(prevGinMode)
	})

	prefix := "tt_" + strconv.FormatInt(time.Now().UnixNano(), 10) + "_"
	var dialector gorm.Dialector
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open("file:" + t.Name() + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "?mode=memory&cache=shared")
	case "mysql":
		dsn := strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN"))
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN not set")
		}
		dialector = mysql.Open(dsn)
	case "postgres":
		dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN not set")
		}
		dialector = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
	default:
		t.Fatalf("unsupported dialect %s", dialect)
	}

	opened, err := gorm.Open(dialector, &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: prefix},
		Logger:         logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	db = opened
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if dialect == "sqlite" {
		sqlDB.SetMaxOpenConns(1)
	}
	models := []any{&model.User{}, &model.Token{}, &model.Log{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}}
	require.NoError(t, db.AutoMigrate(models...))

	model.DB, model.LOG_DB = db, db
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	common.SetLogDatabaseType(common.DatabaseType(dialect))
	prevMaster := common.IsMasterNode
	common.IsMasterNode = false
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = prevMaster
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())

	common.BatchUpdateEnabled = false
	common.MemoryCacheEnabled = false
	common.QuotaRemindEnabled = false
	common.QuotaPerUnit = 500_000
	operation_setting.GetQuotaSetting().TrustQuotaUSD = 10
	operation_setting.GetQuotaSetting().PreConsumeMultiplier = 1
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"trust-reserve-test":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"trust-reserve-test":1000}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{"trust-reserve-test":"ratio"}`}))

	if useRealRedis {
		addr := strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR"))
		redisDB := 13
		if raw := strings.TrimSpace(os.Getenv("TEST_REDIS_DB")); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			require.NoError(t, parseErr)
			redisDB = parsed
		}
		rdb = redis.NewClient(&redis.Options{Addr: addr, DB: redisDB})
		require.NoError(t, rdb.Ping(context.Background()).Err())
		common.RedisEnabled, common.RDB = true, rdb
	} else {
		common.RedisEnabled, common.RDB = false, nil
	}
	return db
}

func trustTokenContext(t *testing.T, userID, tokenID int, tokenKey string, tokenRemain int) *gin.Context {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", userID)
	ctx.Set("token_id", tokenID)
	ctx.Set("token_key", tokenKey)
	ctx.Set("token_quota", tokenRemain)
	return ctx
}

func trustTokenRelayInfo(userID, tokenID int, tokenKey string, tokenUnlimited bool, maxTok uint, prompt int) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: tokenKey, TokenUnlimited: tokenUnlimited,
		OriginModelName: "trust-reserve-test", BillingModelName: "trust-reserve-test",
		RelayMode: relayconstant.RelayModeChatCompletions,
		UserGroup: "default", UsingGroup: "default",
		Request:   &dto.GeneralOpenAIRequest{Model: "trust-reserve-test", MaxTokens: &maxTok},
		PriceData: hosttypes.PriceData{ModelRatio: 2, CompletionRatio: 1000, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}
	info.SetEstimatePromptTokens(prompt)
	info.UserSetting.BillingPreference = "wallet_only"
	return info
}

func flushTrustTokens(t *testing.T) {
	t.Helper()
	var ids []int
	require.NoError(t, model.DB.Model(&model.Token{}).Pluck("id", &ids).Error)
	for _, id := range ids {
		require.NoError(t, model.FlushSubmissionToken(id))
	}
}

func newTrustTokenFixture(t *testing.T, db *gorm.DB, tokenRemain, walletQuota int) (*model.User, *model.Token) {
	t.Helper()
	seq := trustTokenKeySeq.Add(1)
	user := model.User{
		Username: "trust-u-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.FormatUint(seq, 10),
		AffCode:  "aff-tu-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.FormatUint(seq, 10),
		Status:   common.UserStatusEnabled, Quota: walletQuota, Group: "default",
	}
	require.NoError(t, db.Create(&user).Error)
	if common.RedisEnabled && common.RDB != nil {
		_ = common.RDB.Del(context.Background(), "user:"+strconv.Itoa(user.Id)).Err()
	}
	tok := model.Token{UserId: user.Id, Key: uniqueTestTokenKey(), Status: common.TokenStatusEnabled, RemainQuota: tokenRemain, UnlimitedQuota: false, ExpiredTime: -1}
	require.NoError(t, db.Create(&tok).Error)
	return &user, &tok
}

//go:noinline
func keepTrustTestImports() {
	_, _ = sync.Mutex{}, types.ErrorCodePreConsumeTokenQuotaFailed
	_ = assert.True
}

func TestTrustQuotaTokenHoldThreeDialectMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, realRedis := range []bool{false, true} {
			if realRedis && strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
				continue
			}
			name := fmtName(dialect, realRedis)
			t.Run(name, func(t *testing.T) {
				db := trustTokenTestBackend(t, dialect, realRedis)

				t.Run("trusted wallet holds limited token and settles exact", func(t *testing.T) {
					// Hold = input 200 + output (4000*2000 = 8,000,000) = 8,000,200.
					// Token remain = 15,000,000 ($30 > $10), wallet = 20,000,000 ($40 > $10).
					const tokenRemain, walletQuota, inputPre = 15_000_000, 20_000_000, 200
					user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

					info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
					ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
					require.Nil(t, PreConsumeBilling(ctx, inputPre, info))
					s := info.Billing.(*BillingSession)
					assert.True(t, s.trusted, "wallet remains trusted")
					assert.Equal(t, 0, s.preConsumedQuota, "wallet pre-consume stays 0")
					assert.Equal(t, inputPre+8_000_000, s.tokenConsumed, "token reserves input + output hold")

					// Concurrent burst with stale token_quota snapshot must all be rejected on token quota (403).
					var accepted, wrongReject atomic.Int32
					var wg sync.WaitGroup
					start := make(chan struct{})
					for range 3 {
						wg.Go(func() {
							<-start
							ctx2 := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
							info2 := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
							apiErr := PreConsumeBilling(ctx2, inputPre, info2)
							if apiErr == nil {
								accepted.Add(1)
								info2.Billing.Refund(ctx2)
								return
							}
							if apiErr.StatusCode != http.StatusForbidden || apiErr.GetErrorCode() != types.ErrorCodePreConsumeTokenQuotaFailed {
								wrongReject.Add(1)
							}
						})
					}
					close(start)
					wg.Wait()
					assert.Zero(t, accepted.Load(), "concurrent burst must not overdraw limited token")
					assert.Zero(t, wrongReject.Load(), "all rejections must be 403 token quota insufficient")

					const actual = 500_000
					require.NoError(t, info.Billing.Settle(actual))
					flushTrustTokens(t)
					assertBalances(t, db, user.Id, tok.Id, walletQuota-actual, tokenRemain-actual, actual)
				})

				t.Run("refund returns full hold and leaves trusted wallet untouched", func(t *testing.T) {
					const tokenRemain, walletQuota = 15_000_000, 20_000_000
					user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
					info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
					ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
					require.Nil(t, PreConsumeBilling(ctx, 200, info))
					require.NoError(t, info.Billing.(*BillingSession).refund(ctx, true, nil))
					flushTrustTokens(t)
					assertBalances(t, db, user.Id, tok.Id, walletQuota, tokenRemain, 0)
				})

				t.Run("unlimited token keeps legacy wallet trust behavior", func(t *testing.T) {
					const walletQuota = 20_000_000
					user, tok := newTrustTokenFixture(t, db, 1000, walletQuota)
					require.NoError(t, db.Model(tok).Update("unlimited_quota", true).Error)
					info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, true, 4000, 100)
					ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, 1000)
					require.Nil(t, PreConsumeBilling(ctx, 200, info))
					s := info.Billing.(*BillingSession)
					assert.True(t, s.trusted)
					assert.Equal(t, 0, s.preConsumedQuota)
					assert.Equal(t, 0, s.tokenConsumed)
					require.NoError(t, info.Billing.Settle(50_000))
					flushTrustTokens(t)
					var ru model.User
					require.NoError(t, db.First(&ru, user.Id).Error)
					assert.Equal(t, walletQuota-50_000, ru.Quota)
				})

				t.Run("non-trusted limited token keeps input pre-consume", func(t *testing.T) {
					const tokenRemain, walletQuota = 1_000_000, 20_000_000
					user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
					info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 100, 100) // hold = 200 + 200,000
					ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
					require.Nil(t, PreConsumeBilling(ctx, 200, info))
					s := info.Billing.(*BillingSession)
					assert.False(t, s.trusted)
					assert.Equal(t, 200, s.preConsumedQuota)
					assert.Equal(t, 200_200, s.tokenConsumed)
					require.NoError(t, info.Billing.Settle(1_000))
					flushTrustTokens(t)
					assertBalances(t, db, user.Id, tok.Id, walletQuota-1_000, tokenRemain-1_000, 1_000)
				})
			})
		}
	}
}

func fmtName(dialect string, realRedis bool) string {
	if realRedis {
		return dialect + "/real-redis"
	}
	return dialect + "/no-redis"
}

func assertBalances(t *testing.T, db *gorm.DB, userID, tokenID, wantWallet, wantRemain, wantUsed int) {
	t.Helper()
	var ru model.User
	var rt model.Token
	require.NoError(t, db.First(&ru, userID).Error)
	require.NoError(t, db.First(&rt, tokenID).Error)
	assert.Equal(t, wantWallet, ru.Quota, "wallet balance mismatch")
	assert.Equal(t, wantRemain, rt.RemainQuota, "token remain_quota mismatch")
	assert.Equal(t, wantUsed, rt.UsedQuota, "token used_quota mismatch")
}

func TestTrustQuotaTokenSettleBoundariesAndRefundMutex(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)

	t.Run("settle 0 exact and over tokenConsumed", func(t *testing.T) {
		cases := []struct {
			name   string
			actual int
		}{
			{"settle 0 releases all hold", 0},
			{"settle equal tokenConsumed", 8_000_200},
			{"settle over tokenConsumed charges diff", 9_000_000},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				const tokenRemain, walletQuota = 15_000_000, 20_000_000
				user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
				info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
				ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
				require.Nil(t, PreConsumeBilling(ctx, 200, info))
				require.NoError(t, info.Billing.Settle(tc.actual))
				require.NoError(t, info.Billing.Settle(tc.actual), "repeated Settle must be idempotent")
				flushTrustTokens(t)
				assertBalances(t, db, user.Id, tok.Id, walletQuota-tc.actual, tokenRemain-tc.actual, tc.actual)
			})
			_ = i
		}
	})

	t.Run("Refund then Settle never double-releases token hold", func(t *testing.T) {
		const tokenRemain, walletQuota = 15_000_000, 20_000_000
		user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
		ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		s := info.Billing.(*BillingSession)
		require.NoError(t, s.refund(ctx, true, nil))
		// Late Settle after refund must be rejected and must not credit token again.
		err := s.Settle(500_000)
		assert.ErrorIs(t, err, ErrBillingSessionRefunded)
		errZero := s.Settle(0)
		assert.ErrorIs(t, errZero, ErrBillingSessionRefunded)
		flushTrustTokens(t)
		assertBalances(t, db, user.Id, tok.Id, walletQuota, tokenRemain, 0)
	})

	t.Run("concurrent Refund vs Settle has single terminal path", func(t *testing.T) {
		const tokenRemain, walletQuota = 15_000_000, 20_000_000
		user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
		ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		s := info.Billing.(*BillingSession)
		const actual = 600_000
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			_ = s.Settle(actual)
		})
		wg.Go(func() {
			<-start
			_ = s.refund(ctx, true, nil)
		})
		close(start)
		wg.Wait()
		flushTrustTokens(t)
		var ru model.User
		var rt model.Token
		require.NoError(t, db.First(&ru, user.Id).Error)
		require.NoError(t, db.First(&rt, tok.Id).Error)
		// Either settle wins (both -actual) or refund wins (both unchanged) — never mixed.
		settledState := rt.RemainQuota == tokenRemain-actual && ru.Quota == walletQuota-actual
		refundedState := rt.RemainQuota == tokenRemain && ru.Quota == walletQuota
		assert.True(t, settledState || refundedState, "mixed settle/refund state detected: wallet=%d token=%d", ru.Quota, rt.RemainQuota)
	})
}

func TestTrustQuotaTokenTemporarilyExhaustedRecovers(t *testing.T) {
	for _, batchMode := range []bool{false, true} {
		name := "direct-write"
		if batchMode {
			name = "batch-update"
		}
		t.Run(name, func(t *testing.T) {
			// No Redis: hold consumes token balance down to exact 0 -> concurrent auth writes Exhausted -> after refund/settle token must work again.
			db := trustTokenTestBackend(t, "sqlite", false)
			common.BatchUpdateEnabled = batchMode
			const hold = 8_000_200 // input 200 + output 8,000,000
			user, tok := newTrustTokenFixture(t, db, hold, 20_000_000)
			// tok.RemainQuota == hold -> first request hold takes remain to 0.
			info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
			ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, hold)
			require.Nil(t, PreConsumeBilling(ctx, 200, info))
			assert.True(t, info.Billing.(*BillingSession).trusted)
			assert.Equal(t, hold, info.Billing.(*BillingSession).tokenConsumed)
			require.NoError(t, model.FlushSubmissionToken(tok.Id))

			// Concurrent request authenticates during the hold window and sees remain=0 -> marks Exhausted (no Redis behavior).
			_, authErr := model.ValidateUserToken(tok.Key)
			require.Error(t, authErr, "while hold consumes all token balance, concurrent auth must be rejected")
			var midTok model.Token
			require.NoError(t, db.First(&midTok, tok.Id).Error)
			require.Equal(t, common.TokenStatusExhausted, midTok.Status, "precondition: token persisted as Exhausted during temporary zero balance")

			// Request A settles small actual consumption (returns most of the hold to token).
			const actual = 500_000
			require.NoError(t, info.Billing.Settle(actual))
			require.NoError(t, model.FlushSubmissionToken(tok.Id))
			flushTrustTokens(t)
			require.NoError(t, model.FlushSubmissionWallet(user.Id))

			var afterTok model.Token
			require.NoError(t, db.First(&afterTok, tok.Id).Error)
			assert.Equal(t, tokenStatusEnabled(), afterTok.Status, "token status must recover to Enabled once hold returns balance")
			assert.Equal(t, hold-actual, afterTok.RemainQuota)

			// Subsequent real authentication and reservation succeed.
			_, authErr = model.ValidateUserToken(tok.Key)
			require.NoError(t, authErr, "recovered token must pass ValidateUserToken after settlement")

			// Also verify full refund path restores usability.
			user2, tok2 := newTrustTokenFixture(t, db, hold, 20_000_000)
			info2 := trustTokenRelayInfo(user2.Id, tok2.Id, tok2.Key, false, 4000, 100)
			require.Nil(t, PreConsumeBilling(trustTokenContext(t, user2.Id, tok2.Id, tok2.Key, hold), 200, info2))
			require.NoError(t, model.FlushSubmissionToken(tok2.Id))
			_, err2 := model.ValidateUserToken(tok2.Key)
			require.Error(t, err2)
			require.NoError(t, info2.Billing.(*BillingSession).refund(trustTokenContext(t, user2.Id, tok2.Id, tok2.Key, hold), true, nil))
			flushTrustTokens(t)
			_, err3 := model.ValidateUserToken(tok2.Key)
			require.NoError(t, err3, "token must pass auth after full hold refund")

			// Admin-disabled token (status=Disabled) must NOT be auto-enabled by balance refund.
			require.NoError(t, db.Model(tok2).Update("status", common.TokenStatusDisabled).Error)
			require.NoError(t, model.SettleTokenDelta(user2.Id, tok2.Id, tok2.Key, 1000))
			flushTrustTokens(t)
			var dis model.Token
			require.NoError(t, db.First(&dis, tok2.Id).Error)
			assert.Equal(t, common.TokenStatusDisabled, dis.Status, "admin-disabled token must never be auto-reactivated")
		})
	}
}

func tokenStatusEnabled() int { return common.TokenStatusEnabled }

func TestTrustQuotaTokenGapEvidenceAmounts(t *testing.T) {
	t.Run("H2 token pre-consume commit unknown records full token attempt", func(t *testing.T) {
		db := trustTokenTestBackend(t, "sqlite", false)
		spool := os.Getenv("LOG_WRITER_SPOOL_DIR")
		t.Cleanup(func() { resetTrustLogSpool(t) })

		const tokenRemain, walletQuota = 20_000_000, 20_000_000
		user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

		var fired bool
		// Fail AFTER transaction commit on tokens table: simulates lost commit receipt -> ErrQuotaCommitUnknown.
		require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("trust_test_commit_lost", func(tx *gorm.DB) {
			if tx.Statement != nil && strings.HasSuffix(tx.Statement.Table, "_tokens") && !fired {
				fired = true
				tx.AddError(context.DeadlineExceeded)
			}
		}))
		t.Cleanup(func() { _ = db.Callback().Update().Remove("trust_test_commit_lost") })

		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
		ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
		apiErr := PreConsumeBilling(ctx, 200, info)
		require.NotNil(t, apiErr)
		assert.True(t, fired, "injected commit-receipt failure must fire")

		files, err := filepath.Glob(filepath.Join(spool, "log-gap-*.pending"))
		require.NoError(t, err)
		require.NotEmpty(t, files, "commit unknown must record a billing gap file")
		contentBytes, readErr := os.ReadFile(files[0])
		require.NoError(t, readErr)
		note := string(contentBytes)
		assert.Contains(t, note, "phase=reservation attempted=0")
		assert.Contains(t, note, "funding=not_attempted token=unknown")
		assert.Contains(t, note, "funding_attempt=0 token_attempt=8000200", "token attempt must record full 8000200 hold, not 0 wallet pre-consume: %s", note)
	})

	t.Run("H3 token settle failure records opposite-sign token refund direction", func(t *testing.T) {
		db := trustTokenTestBackend(t, "sqlite", false)
		spool := os.Getenv("LOG_WRITER_SPOOL_DIR")
		t.Cleanup(func() { resetTrustLogSpool(t) })

		const tokenRemain, walletQuota = 15_000_000, 20_000_000
		user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
		ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		require.Equal(t, 8_000_200, info.Billing.(*BillingSession).tokenConsumed)

		// Inject failure only on subsequent token adjustments (after pre-consume succeeded).
		var blockToken atomic.Bool
		blockToken.Store(true)
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("trust_test_token_settle_fail", func(tx *gorm.DB) {
			if tx.Statement != nil && strings.HasSuffix(tx.Statement.Table, "_tokens") && blockToken.Load() {
				tx.AddError(context.DeadlineExceeded)
			}
		}))
		t.Cleanup(func() { _ = db.Callback().Update().Remove("trust_test_token_settle_fail") })

		// Wallet settle (500,000) succeeds; token refund of 7,500,200 fails -> gap evidence must show token attempt = -7,500,200 (refund), not +500,000.
		settleErr := info.Billing.Settle(500_000)
		require.Error(t, settleErr)

		files, err := filepath.Glob(filepath.Join(spool, "log-gap-*.pending"))
		require.NoError(t, err)
		require.NotEmpty(t, files)
		contentBytes, readErr := os.ReadFile(files[len(files)-1])
		require.NoError(t, readErr)
		note := string(contentBytes)
		assert.Contains(t, note, "phase=settlement")
		assert.Contains(t, note, "funding_attempt=500000 token_attempt=-7500200", "token delta in evidence must be -7500200 (refund direction), not +500000: %s", note)
		assert.Contains(t, note, "funding=confirmed")
	})
}

func TestTrustQuotaTokenTieredGroupRatioRetry(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)
	exprStr := `p * 4 + c * 4000`
	exprHash := billingexpr.ExprHashString(exprStr)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"trust-reserve-test":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"trust-reserve-test":"p * 4 + c * 4000"}`,
	}))

	snapFor := func(groupRatio float64) *billingexpr.BillingSnapshot {
		return &billingexpr.BillingSnapshot{
			BillingMode:              billing_setting.BillingModeTieredExpr,
			ExprString:               exprStr,
			ExprHash:                 exprHash,
			GroupRatio:               groupRatio,
			QuotaPerUnit:             500_000,
			EstimatedPromptTokens:    200,
			EstimatedQuotaAfterGroup: computeEstForSnap(exprStr, exprHash, groupRatio),
			EstimatedBillingUnit:     billingexpr.BillingUnitToken,
		}
	}

	const tokenRemain, walletQuota = 20_000_000, 100_000_000
	user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

	mkInfo := func() *relaycommon.RelayInfo {
		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 200)
		info.PriceData = hosttypes.PriceData{GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
		info.TieredBillingSnapshot = snapFor(1)
		return info
	}

	infoA := mkInfo()
	ctxA := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
	require.Nil(t, PreConsumeBilling(ctxA, 400, infoA))
	// fullEst at C=4000 groupRatio=1: (200*4 + 4000*4000)/1e6*500000 = 8,000,400.
	assert.Equal(t, 8_000_400, infoA.Billing.(*BillingSession).tokenConsumed)

	infoB := mkInfo()
	ctxB := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
	require.Nil(t, PreConsumeBilling(ctxB, 400, infoB), "both pass initial group-1 hold")

	// Simulate PrepareTieredBillingForSelectedGroup switching both to groupRatio=2 concurrently.
	errs := make([]error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, info := range []*relaycommon.RelayInfo{infoA, infoB} {
		wg.Go(func() {
			<-start
			info.TieredBillingSnapshot = snapFor(2)
			info.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
			est := computeEstForSnap(exprStr, exprHash, 2)
			info.TieredBillingSnapshot.EstimatedQuotaAfterGroup = est
			errs[i] = info.Billing.Reserve(est)
		})
	}
	close(start)
	wg.Wait()

	// Two requests together already hold 2*8,000,400 = 16,000,800 on 20M token (only 3,999,200 left).
	// Upgrading EITHER to groupRatio=2 requires topping up token hold to 16,000,800 (delta 8,000,400 > 3,999,200),
	// so BOTH upgrades must be rejected with 403 token quota insufficient (old trusted code returned nil and overdrew).
	for i, e := range errs {
		require.Error(t, e, "request %d upgrade to ratio=2 must be rejected when token hold cannot cover it", i)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, e, &apiErr)
		assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode())
	}
	// Both refund cleanly without overdraw.
	require.NoError(t, infoA.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	require.NoError(t, infoB.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	flushTrustTokens(t)
	assertBalances(t, db, user.Id, tok.Id, walletQuota, tokenRemain, 0)

	// Second scenario: single request in flight -> groupRatio=2 upgrade succeeds and covers 16M target.
	infoC := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 200)
	infoC.PriceData = hosttypes.PriceData{GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
	infoC.TieredBillingSnapshot = snapFor(1)
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), 400, infoC))
	infoC.TieredBillingSnapshot = snapFor(2)
	infoC.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
	est2 := computeEstForSnap(exprStr, exprHash, 2)
	infoC.TieredBillingSnapshot.EstimatedQuotaAfterGroup = est2
	require.NoError(t, infoC.Billing.Reserve(est2), "single request must successfully top up token hold to ratio=2")
	assert.GreaterOrEqual(t, infoC.Billing.(*BillingSession).tokenConsumed, 16_000_800)
	const actualWin = 16_000_000
	require.NoError(t, infoC.Billing.Settle(actualWin))
	flushTrustTokens(t)
	assertBalances(t, db, user.Id, tok.Id, walletQuota-actualWin, tokenRemain-actualWin, actualWin)
}

func computeEstForSnap(expr, hash string, groupRatio float64) int {
	cost, _, err := billingexpr.RunExprByHashWithRequest(expr, hash, billingexpr.TokenParams{P: 200, C: 4000, Len: 200}, billingexpr.RequestInput{})
	if err != nil {
		return 0
	}
	return int(cost / 1_000_000 * 500_000 * groupRatio)
}

func TestTrustQuotaTokenTieredTokenToFixedBranch(t *testing.T) {
	exprStr := `c == 0 ? tier("in", p * 4) : tier("out", fixed(20))`
	info := &relaycommon.RelayInfo{
		TokenId: 1, TokenUnlimited: false,
		Request:   &dto.GeneralOpenAIRequest{Model: "trust-reserve-test"},
		PriceData: hosttypes.PriceData{GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}
	info.SetEstimatePromptTokens(200)
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode: billing_setting.BillingModeTieredExpr,
		ExprString:  exprStr, ExprHash: billingexpr.ExprHashString(exprStr),
		GroupRatio: 1, QuotaPerUnit: 500_000,
	}
	target, err := limitedTokenPreConsumeTarget(nil, info, 400)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, target, 10_000_000, "token->fixed high branch must reserve fixed output cost, got %d", target)
}

func TestTrustQuotaReserveBeforeSubmitConservation(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)
	const tokenRemain, walletQuota = 30_000_000, 30_000_000
	user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
	info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
	ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
	require.Nil(t, PreConsumeBilling(ctx, 200, info))
	s := info.Billing.(*BillingSession)
	assert.Equal(t, 8_000_200, s.tokenConsumed)

	// Non-forced Reserve with target below current token hold keeps wallet trusted and token hold untouched.
	require.NoError(t, s.Reserve(100))
	assert.Equal(t, 0, s.preConsumedQuota)
	assert.Equal(t, 8_000_200, s.tokenConsumed)
	assert.True(t, s.trusted)

	// Forced ReserveBeforeSubmit raises both legs by the same delta -> difference stays 8,000,200.
	require.NoError(t, s.ReserveBeforeSubmit(1_000_000))
	assert.Equal(t, 1_000_000, s.preConsumedQuota)
	assert.Equal(t, 9_000_200, s.tokenConsumed)
	assert.False(t, s.trusted)

	require.NoError(t, info.Billing.Settle(2_000_000))
	flushTrustTokens(t)
	assertBalances(t, db, user.Id, tok.Id, walletQuota-2_000_000, tokenRemain-2_000_000, 2_000_000)
}

func TestTrustQuotaNonReserveScopesUnchanged(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)
	user, tok := newTrustTokenFixture(t, db, 20_000_000, 20_000_000)

	pgInfo := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
	pgInfo.IsPlayground = true
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, 20_000_000), 200, pgInfo))
	assert.Equal(t, 0, pgInfo.Billing.(*BillingSession).tokenConsumed)
	require.NoError(t, pgInfo.Billing.Settle(50_000))

	fcInfo := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
	fcInfo.ForcePreConsume = true
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, 20_000_000), 200, fcInfo))
	assert.False(t, fcInfo.Billing.(*BillingSession).trusted, "ForcePreConsume must never hit trust bypass")
	require.NoError(t, fcInfo.Billing.Settle(200))
	flushTrustTokens(t)
}

func TestTrustQuotaTokenConcurrentOverdrawRegression(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, realRedis := range []bool{false, true} {
			if realRedis && strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
				continue
			}
			t.Run(fmtName(dialect, realRedis), func(t *testing.T) {
				db := trustTokenTestBackend(t, dialect, realRedis)
				const tokenRemain, walletQuota, actual = 20_000_000, 100_000_000, 8_000_000
				user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

				const concurrency = 32
				type res struct {
					code int
					err  error
				}
				results := make([]*res, concurrency)
				// Barrier 1: all 32 goroutines ready before admission starts.
				ready := make(chan struct{}, concurrency)
				releaseAdmission := make(chan struct{})
				// Barrier 2: accepted requests hold their position until all requests have finished admission,
				// so tokens are never prematurely released before other goroutines try to reserve.
				allDoneAdmission := make(chan struct{})

				var finishAdmission sync.WaitGroup
				finishAdmission.Add(concurrency)
				go func() {
					finishAdmission.Wait()
					close(allDoneAdmission)
				}()

				start := make(chan struct{})
				var wg sync.WaitGroup
				for i := range concurrency {
					wg.Go(func() {
						ready <- struct{}{}
						<-start
						<-releaseAdmission
						ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
						info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
						apiErr := PreConsumeBilling(ctx, 200, info)
						finishAdmission.Done()
						if apiErr != nil {
							results[i] = &res{code: apiErr.StatusCode, err: apiErr}
							return
						}
						// Hold position until every concurrent request has completed admission.
						<-allDoneAdmission
						settleErr := info.Billing.Settle(actual)
						results[i] = &res{code: 200, err: settleErr}
					})
				}
				for range concurrency {
					<-ready
				}
				close(start)
				close(releaseAdmission)
				wg.Wait()
				flushTrustTokens(t)

				accepted, rejected403 := 0, 0
				for i, r := range results {
					require.NotNil(t, r, "request %d produced no result", i)
					if r.code == 200 {
						require.NoError(t, r.err, "settlement of accepted request %d failed", i)
						accepted++
					} else {
						assert.Equal(t, http.StatusForbidden, r.code, "request %d rejected with non-403 status", i)
						var apiErr *types.NewAPIError
						if errors.As(r.err, &apiErr) {
							assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode(), "rejection %d must be token quota failure, not DB/cache error", i)
						}
						rejected403++
					}
				}
				assert.Equal(t, 2, accepted, "exactly floor(20M/8.0002M)=2 holds fit on 20M")
				assert.Equal(t, concurrency-2, rejected403)

				wantConsumed := accepted * actual
				assertBalances(t, db, user.Id, tok.Id, walletQuota-wantConsumed, tokenRemain-wantConsumed, wantConsumed)
				var rt model.Token
				require.NoError(t, db.First(&rt, tok.Id).Error)
				require.GreaterOrEqual(t, rt.RemainQuota, 0, "token remain_quota must never be negative")
			})
		}
	}
}

func TestTrustQuotaTokenHoldWithBatchUpdateAndRedis(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			db := trustTokenTestBackend(t, dialect, strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) != "")
			common.BatchUpdateEnabled = true
			const tokenRemain, walletQuota = 15_000_000, 20_000_000
			user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
			info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
			ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
			require.Nil(t, PreConsumeBilling(ctx, 200, info))
			require.NoError(t, info.Billing.Settle(500_000))
			flushTrustTokens(t)
			require.NoError(t, model.FlushSubmissionWallet(user.Id))
			assertBalances(t, db, user.Id, tok.Id, walletQuota-500_000, tokenRemain-500_000, 500_000)
		})
	}
}

// resetTrustLogSpool 清理本测试产生的 .pending gap 文件（重命名为 .resolved 供扫描器忽略），
// 并调用 model.StartLogWriter 触发非 ClickHouse 模式的 restoreLogGaps 复位进程内 logReplayBlocked 标志，
// 避免后续同进程 BillingExport 等测试因 "log spool gap requires replay" 失败。
func resetTrustLogSpool(t *testing.T) {
	t.Helper()
	for _, dir := range []string{os.Getenv("LOG_WRITER_SPOOL_DIR"), os.Getenv("LOG_SYNC_FALLBACK_SPOOL_DIR")} {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, "log-gap-*.pending"))
		for _, f := range files {
			_ = os.Rename(f, f+".resolved")
		}
	}
	require.NoError(t, model.StartLogWriter())
}
