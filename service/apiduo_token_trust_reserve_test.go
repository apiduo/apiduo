package service

import (
	"context"
	"fmt"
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

var trustRedisKeysRegistry sync.Map // map[string]*trustTestKeys

type trustTestKeys struct {
	mu        sync.Mutex
	userIDs   []int
	tokenKeys []string
}

func currentTrustTestKeys(t *testing.T) *trustTestKeys {
	v, ok := trustRedisKeysRegistry.Load(t.Name())
	if !ok {
		k := &trustTestKeys{}
		trustRedisKeysRegistry.Store(t.Name(), k)
		return k
	}
	return v.(*trustTestKeys)
}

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
	prevBillingMap := config.GlobalConfig.ExportAllConfigs()
	prevBillingCfg := prevBillingMap["billing_setting.billing_mode"]
	prevBillingExpr := prevBillingMap["billing_setting.billing_expr"]
	prevGroupRatio := ratio_setting.GroupRatio2JSONString()

	var db *gorm.DB
	var rdb *redis.Client
	reg := currentTrustTestKeys(t)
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
		_ = config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": prevBillingCfg, "billing_setting.billing_expr": prevBillingExpr})
		reg.mu.Lock()
		createdUIDs := append([]int(nil), reg.userIDs...)
		createdTokenKeys := append([]string(nil), reg.tokenKeys...)
		reg.mu.Unlock()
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
		// Restore commonKeyCol for prevMain without connecting to any external LOG_SQL_DSN:
		t.Setenv("LOG_SQL_DSN", "")
		model.DB = prevDB
		prevMasterInCleanup := common.IsMasterNode
		common.IsMasterNode = false
		common.SetMainDatabaseType(prevMain)
		_ = model.InitLogDB()
		common.IsMasterNode = prevMasterInCleanup
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.SetLogDatabaseType(prevLogType)
		if rdb != nil {
			ctx := context.Background()
			for _, tk := range createdTokenKeys {
				hash := common.GenerateHMAC(tk)
				_ = rdb.Del(ctx,
					"token:"+hash,
					"token:fence:{token:"+hash+"}",
					"token:publish:{token:"+hash+"}",
				).Err()
			}
			for _, uid := range createdUIDs {
				uk := "user:" + strconv.Itoa(uid)
				_ = rdb.Del(ctx, uk, "auth:user:fence:{"+uk+"}", "auth:user:version:{"+uk+"}").Err()
			}
			_ = rdb.Close()
		}
		trustRedisKeysRegistry.Delete(t.Name())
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
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode = false
	initErr := model.InitLogDB()
	common.IsMasterNode = prevMaster
	require.NoError(t, initErr)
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
	reg := currentTrustTestKeys(t)
	reg.mu.Lock()
	reg.userIDs = append(reg.userIDs, user.Id)
	reg.mu.Unlock()
	tok := model.Token{UserId: user.Id, Key: uniqueTestTokenKey(), Status: common.TokenStatusEnabled, RemainQuota: tokenRemain, UnlimitedQuota: false, ExpiredTime: -1}
	require.NoError(t, db.Create(&tok).Error)
	reg.mu.Lock()
	reg.tokenKeys = append(reg.tokenKeys, tok.Key)
	reg.mu.Unlock()
	if common.RedisEnabled && common.RDB != nil {
		// Only invalidate user cache entry for this freshly inserted row; token cache has unique random key.
		uk := "user:" + strconv.Itoa(user.Id)
		_ = common.RDB.Del(context.Background(), uk).Err()
	}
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

func TestTrustQuotaTokenTieredGroupRetryRealPrepare(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)
	exprStr := `p * 4 + c * 4000`
	exprHash := billingexpr.ExprHashString(exprStr)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"trust-reserve-test":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"trust-reserve-test":"p * 4 + c * 4000"}`,
	}))
	savedMode := config.GlobalConfig.ExportAllConfigs()["billing_setting.billing_mode"]
	savedExpr := config.GlobalConfig.ExportAllConfigs()["billing_setting.billing_expr"]
	_ = savedMode
	_ = savedExpr

	// Input-only estimate (C=0) at groupRatio=1: p*4 = 800 -> 800/1e6*500000 = 400; at groupRatio=2 -> 800.
	inputEst := func(grp float64) int {
		cost, _, err := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, billingexpr.TokenParams{P: 200, C: 0, Len: 200}, billingexpr.RequestInput{})
		require.NoError(t, err)
		v, err := common.QuotaFromFloatStrict(cost / 1_000_000 * 500_000 * grp)
		require.NoError(t, err)
		return v
	}
	require.Equal(t, 400, inputEst(1))
	require.Equal(t, 800, inputEst(2))

	const tokenRemain, walletQuota = 20_000_000, 100_000_000
	user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

	mkPair := func() (*gin.Context, *relaycommon.RelayInfo) {
		ctx := trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain)
		info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 200)
		info.PriceData = hosttypes.PriceData{ModelRatio: 4, CompletionRatio: 4000, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
		snap := &billingexpr.BillingSnapshot{
			BillingMode: billing_setting.BillingModeTieredExpr,
			ExprString:  exprStr, ExprHash: exprHash,
			GroupRatio: 1, QuotaPerUnit: 500_000,
			EstimatedPromptTokens: 200, EstimatedQuotaBeforeGroup: 400, EstimatedQuotaAfterGroup: 400,
			EstimatedBillingUnit: billingexpr.BillingUnitToken,
		}
		info.TieredBillingSnapshot = snap
		require.Nil(t, PreConsumeBilling(ctx, 400, info))
		return ctx, info
	}

	ctxA, infoA := mkPair()
	ctxB, infoB := mkPair()
	_ = ctxA
	_ = ctxB
	assert.Equal(t, 8_000_400, infoA.Billing.(*BillingSession).tokenConsumed)

	// Switch both to group ratio 2 via real production PrepareTieredBillingForSelectedGroup entry.
	infos := []*relaycommon.RelayInfo{infoA, infoB}
	errs := make([]error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, inf := range infos {
		wg.Go(func() {
			<-start
			inf.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
			inf.TieredBillingSnapshot.GroupRatio = 1 // force refreshTieredBillingGroup to update to new group ratio
			// refreshTieredBillingGroup reads PriceData.GroupRatioInfo.ModelMultiplier() when GroupRatio differs
			errs[i] = PrepareTieredBillingForSelectedGroup(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), inf)
		})
	}
	close(start)
	wg.Wait()

	for i, e := range errs {
		require.Error(t, e, "request %d cross-group upgrade must be rejected via PrepareTieredBillingForSelectedGroup", i)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, e, &apiErr, "request %d rejection must be NewAPIError, got %v", i, e)
		assert.Equal(t, http.StatusForbidden, apiErr.StatusCode, "request %d must fail with 403 token quota error", i)
		assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode(), "request %d must fail specifically on token quota insufficient", i)
	}
	// Both refund cleanly without overdraw.
	require.NoError(t, infoA.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	require.NoError(t, infoB.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	flushTrustTokens(t)
	assertBalances(t, db, user.Id, tok.Id, walletQuota, tokenRemain, 0)
	_ = inputEst

	// Non-trusted cross-group retry also tops up token output hold (M3).
	u2, t2 := newTrustTokenFixture(t, db, 15_000_000, 1_000_000) // wallet $2 (< $10) -> not trusted; token 15M - 8M = 7M left < 8M topup
	infoC := trustTokenRelayInfo(u2.Id, t2.Id, t2.Key, false, 4000, 200)
	infoC.PriceData = hosttypes.PriceData{ModelRatio: 4, CompletionRatio: 4000, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
	infoC.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode: billing_setting.BillingModeTieredExpr, ExprString: exprStr, ExprHash: exprHash,
		GroupRatio: 1, QuotaPerUnit: 500_000, EstimatedQuotaBeforeGroup: 400, EstimatedQuotaAfterGroup: 400,
		EstimatedBillingUnit: billingexpr.BillingUnitToken,
	}
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, u2.Id, t2.Id, t2.Key, 15_000_000), 400, infoC))
	assert.Equal(t, 400, infoC.Billing.(*BillingSession).preConsumedQuota)
	assert.Equal(t, 8_000_400, infoC.Billing.(*BillingSession).tokenConsumed)
	infoC.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
	infoC.TieredBillingSnapshot.GroupRatio = 1
	nonTrustedErr := PrepareTieredBillingForSelectedGroup(trustTokenContext(t, u2.Id, t2.Id, t2.Key, 15_000_000), infoC)
	require.Error(t, nonTrustedErr, "remaining token insufficient to top up to 16M so non-trusted cross-group upgrade rejected")
	var ntAPIErr *types.NewAPIError
	require.ErrorAs(t, nonTrustedErr, &ntAPIErr)
	assert.Equal(t, http.StatusForbidden, ntAPIErr.StatusCode)
	assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, ntAPIErr.GetErrorCode())
	require.NoError(t, infoC.Billing.(*BillingSession).refund(trustTokenContext(t, u2.Id, t2.Id, t2.Key, 15_000_000), true, nil))
	flushTrustTokens(t)
}

func TestRatioModeCrossGroupRetryTopsUpTokenHold(t *testing.T) {
	// H3 ratio-mode: billing_mode=ratio has no TieredBillingSnapshot; PrepareTieredBillingForSelectedGroup must still re-top-up token hold.
	db := trustTokenTestBackend(t, "sqlite", false)
	const tokenRemain, walletQuota = 20_000_000, 100_000_000
	user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)

	// modelRatio=2, completionRatio=1000, input preConsume passed explicitly 200 (100 prompt * ratio 2); group 1 multiplier = 1.
	// Initial hold = 200 + 4000*2*1000*1 = 8,000,200.
	infoA := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
	infoA.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 1}
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), 200, infoA))
	assert.Equal(t, 8_000_200, infoA.Billing.(*BillingSession).tokenConsumed)

	infoB := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 100)
	infoB.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 1}
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), 200, infoB))
	assert.Equal(t, 8_000_200, infoB.Billing.(*BillingSession).tokenConsumed)

	// Switch group ratio to 2 (ratio mode -> TieredBillingSnapshot is nil, triggers reserveRatioGroupChange).
	for _, inf := range []*relaycommon.RelayInfo{infoA, infoB} {
		inf.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
		inf.TieredBillingSnapshot = nil
		err := PrepareTieredBillingForSelectedGroup(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), inf)
		require.Error(t, err, "ratio-mode cross-group retry with insufficient token balance must reject new hold")
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode())
	}
	require.NoError(t, infoA.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	require.NoError(t, infoB.Billing.(*BillingSession).refund(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), true, nil))
	flushTrustTokens(t)
	assertBalances(t, db, user.Id, tok.Id, walletQuota, tokenRemain, 0)
}

func TestTokenHoldSupplementCommitUnknownWritesGap(t *testing.T) {
	db := trustTokenTestBackend(t, "sqlite", false)
	spool := t.TempDir()
	t.Setenv("LOG_WRITER_SPOOL_DIR", spool)
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	t.Cleanup(func() { resetTrustLogSpool(t) })

	// Token has 25,000,000: initial 8M hold fits; top-up to 16M also fits, but commit receipt is lost.
	const tokenRemain, walletQuota = 25_000_000, 100_000_000
	user, tok := newTrustTokenFixture(t, db, tokenRemain, walletQuota)
	exprStr := `p * 4 + c * 4000`
	info := trustTokenRelayInfo(user.Id, tok.Id, tok.Key, false, 4000, 200)
	info.PriceData = hosttypes.PriceData{ModelRatio: 4, CompletionRatio: 4000, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode: billing_setting.BillingModeTieredExpr, ExprString: exprStr, ExprHash: billingexpr.ExprHashString(exprStr),
		GroupRatio: 1, QuotaPerUnit: 500_000, EstimatedBillingUnit: billingexpr.BillingUnitToken,
	}
	require.Nil(t, PreConsumeBilling(trustTokenContext(t, user.Id, tok.Id, tok.Key, tokenRemain), 400, info))

	var fired bool
	require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("trust_supp_lost", func(tx *gorm.DB) {
		if tx.Statement != nil && strings.HasSuffix(tx.Statement.Table, "_tokens") && !fired {
			fired = true
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove("trust_supp_lost") })

	info.TieredBillingSnapshot.GroupRatio = 2
	info.PriceData.GroupRatioInfo = hosttypes.GroupRatioInfo{GroupRatio: 2}
	estIn := 800 // C=0 input estimate at ratio 2
	reserveErr := info.Billing.Reserve(estIn)
	require.Error(t, reserveErr)
	assert.True(t, fired, "injected commit receipt loss on supplement must fire")

	files, err := filepath.Glob(filepath.Join(spool, "log-gap-*.pending"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "trusted token supplement commit unknown must write a supplement gap file (R3 H1)")
	found := false
	for _, f := range files {
		b, rErr := os.ReadFile(f)
		require.NoError(t, rErr)
		txt := string(b)
		if strings.Contains(txt, "phase=supplement") {
			found = true
			assert.Contains(t, txt, "token_attempt=8000400")
			assert.Contains(t, txt, "funding=not_attempted token=unknown")
		}
	}
	assert.True(t, found, "expected supplement gap among %d files", len(files))
}

func TestValidateTokenExhaustedConcurrentWriteBackGuard(t *testing.T) {
	// H2 race: after auth read stale Enabled balance=0 snapshot, if refund restored balance before SelectUpdate,
	// SelectUpdate must NOT overwrite to Exhausted; also must not overwrite admin Disabled.
	for _, scenario := range []string{"refund_restored_balance", "admin_disabled"} {
		t.Run(scenario, func(t *testing.T) {
			db := trustTokenTestBackend(t, "sqlite", false)
			// Create token with positive balance, then simulate stale Enabled object with remain=0 calling SelectUpdate.
			_, tok := newTrustTokenFixture(t, db, 10_000_000, 20_000_000)
			stale := *tok
			stale.RemainQuota = 0
			stale.Status = common.TokenStatusExhausted
			if scenario == "admin_disabled" {
				require.NoError(t, db.Model(tok).Update("status", common.TokenStatusDisabled).Error)
			}
			require.NoError(t, stale.SelectUpdate())
			var cur model.Token
			require.NoError(t, db.First(&cur, tok.Id).Error)
			if scenario == "admin_disabled" {
				assert.Equal(t, common.TokenStatusDisabled, cur.Status, "stale Exhausted write-back must never overwrite admin Disabled")
			} else {
				assert.Equal(t, common.TokenStatusEnabled, cur.Status, "stale Exhausted write-back must never overwrite positive balance")
			}
		})
	}
}

func TestTieredNonMonotonicFixedBranchUpperBound(t *testing.T) {
	// R3 M3: intermediate fixed(20) is far more expensive than max_tokens branch fixed(1).
	exprStr := `c == 0 ? tier("in", p * 4) : (c <= 1000 ? tier("short", fixed(20)) : tier("long", fixed(1)))`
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
	assert.GreaterOrEqual(t, target, 10_000_000, "must reserve the maximum fixed branch (fixed(20) = 10M quota), got %d", target)
}

func TestExhaustedRecoveryThreeDialectBoundaries(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := trustTokenTestBackend(t, dialect, false)
			// Start with negative balances marked Exhausted and verify CAS only recovers when new balance > 0.
			cases := []struct {
				origRemain, delta, newRemain int
				wantEnabled                  bool
			}{
				{-100, 40, -60, false},
				{-100, 100, 0, false},
				{-100, 101, 1, true},
				{0, 100, 100, true},
			}
			for i, tc := range cases {
				user := model.User{Username: fmt.Sprintf("ex-bnd-%d-%d", time.Now().UnixNano(), i), AffCode: fmt.Sprintf("aff-b-%d", time.Now().UnixNano()+int64(i)), Status: common.UserStatusEnabled, Quota: 10_000_000, Group: "default"}
				require.NoError(t, db.Create(&user).Error)
				tok := model.Token{UserId: user.Id, Key: uniqueTestTokenKey(), Status: common.TokenStatusExhausted, RemainQuota: tc.origRemain, UnlimitedQuota: false, ExpiredTime: -1}
				require.NoError(t, db.Create(&tok).Error)
				require.NoError(t, model.SettleTokenDelta(user.Id, tok.Id, tok.Key, tc.delta))
				flushTrustTokens(t)
				var cur model.Token
				require.NoError(t, db.First(&cur, tok.Id).Error)
				assert.Equal(t, tc.newRemain, cur.RemainQuota)
				if tc.wantEnabled {
					assert.Equal(t, common.TokenStatusEnabled, cur.Status, "case %d: balance > 0 should be Enabled", i)
				} else {
					assert.Equal(t, common.TokenStatusExhausted, cur.Status, "case %d: balance <= 0 must remain Exhausted", i)
				}
			}
		})
	}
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

	// Forced ReserveBeforeSubmit aligns wallet to target (1M) and token to newInput (1M) + output hold (8M) = 9M.
	require.NoError(t, s.ReserveBeforeSubmit(1_000_000))
	assert.Equal(t, 1_000_000, s.preConsumedQuota)
	assert.Equal(t, 9_000_000, s.tokenConsumed)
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
						require.ErrorAs(t, r.err, &apiErr, "rejection %d must carry NewAPIError", i)
						assert.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode(), "rejection %d must be token quota failure, not DB/cache error", i)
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
