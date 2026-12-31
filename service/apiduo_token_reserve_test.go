package service

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupLimitedTokenReserveFixture(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prevDB := model.DB
	prevBatch := common.BatchUpdateEnabled
	prevRedisEnabled := common.RedisEnabled
	prevTrust := operation_setting.GetQuotaSetting().TrustQuotaUSD
	prevMult := operation_setting.GetQuotaSetting().PreConsumeMultiplier
	prevQuotaPerUnit := common.QuotaPerUnit

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	common.QuotaPerUnit = 500_000
	// Disable trust bypass for deterministic reserve assertions.
	operation_setting.GetQuotaSetting().TrustQuotaUSD = 0
	operation_setting.GetQuotaSetting().PreConsumeMultiplier = 1
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.UserSubscription{}, &model.SubscriptionPlan{}))

	// modelRatio=2 ($4/1M input), completionRatio=3 ($12/1M output) => quota = outTokens * 6.
	// tiered model: p*2 + c*6 ($2/1M in, $6/1M out) => quota = P + 3*C.
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"limited-token-test":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"limited-token-test":3}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"limited-token-test":"ratio","limited-tiered-test":"tiered_expr"}`,
		"billing_setting.billing_expr":    `{"limited-tiered-test":"p * 2 + c * 6"}`,
		"group_ratio_setting.group_ratio": `{"default":1}`,
	}))

	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().TrustQuotaUSD = prevTrust
		operation_setting.GetQuotaSetting().PreConsumeMultiplier = prevMult
		common.QuotaPerUnit = prevQuotaPerUnit
		common.BatchUpdateEnabled = prevBatch
		common.RedisEnabled = prevRedisEnabled
		model.DB = prevDB
		_ = sqlDB.Close()
	})
	return db
}

func newLimitedTokenContext(t *testing.T, tokenRemain int) *gin.Context {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("token_quota", tokenRemain)
	return ctx
}

func hostPriceDataForTest(modelRatio, completionRatio float64) hosttypes.PriceData {
	return hosttypes.PriceData{ModelRatio: modelRatio, CompletionRatio: completionRatio, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
}

func TestLimitedTokenConcurrentPreConsumeDoesNotOverdraw(t *testing.T) {
	db := setupLimitedTokenReserveFixture(t)

	// Each request max_tokens=150 at output price 6 quota/token costs up to ~900-1000 quota.
	// Token has 2000 remain_quota: at most 2 concurrent holds (~2250+ input each) fit.
	const tokenRemain = 2000
	const maxTok = uint(150)
	user := model.User{Username: "conc-user", AffCode: "aff-conc-user", Status: common.UserStatusEnabled, Quota: 10_000_000, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	tok := model.Token{UserId: user.Id, Key: "conctokkey123456", Status: common.TokenStatusEnabled, RemainQuota: tokenRemain, UnlimitedQuota: false, ExpiredTime: -1}
	require.NoError(t, db.Create(&tok).Error)

	const concurrency = 8
	sessions := make([]*BillingSession, concurrency)
	infos := make([]*relaycommon.RelayInfo, concurrency)
	results := make([]bool, concurrency)

	start := make(chan struct{})
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := range concurrency {
		wg.Go(func() {
			<-start
			ctx := newLimitedTokenContext(t, tokenRemain)
			ctx.Set("token_quota", tokenRemain)
			mt := maxTok
			infos[i] = &relaycommon.RelayInfo{
				UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
				OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
				RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
				Request: &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			}
			infos[i].SetEstimatePromptTokens(100)
			infos[i].PriceData = hostPriceDataForTest(2, 3)
			// Input pre-consume is 200; output hold is 150*6=900 -> token target = 1100.
			s, apiErr := NewBillingSession(ctx, infos[i], 200)
			if apiErr == nil && s != nil {
				sessions[i] = s
				results[i] = true
				accepted.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()

	// Each hold is 200 + 150*6 = 1100, so exactly floor(2000/1100)=1 request can pass.
	assert.Equal(t, 1, int(accepted.Load()), "exactly 1 of 8 concurrent holds must pass on 2000 remain_quota")

	// Simulate all accepted requests completing with full 150 completion tokens (charge = 100 + 150*6 = 1000).
	for i := range concurrency {
		if sessions[i] != nil {
			require.NoError(t, sessions[i].Settle(100+150*6))
		}
	}
	var reloadedTok model.Token
	require.NoError(t, db.First(&reloadedTok, tok.Id).Error)
	assert.GreaterOrEqual(t, reloadedTok.RemainQuota, 0, "token remain_quota must never go negative")
	expectedRemain := tokenRemain - int(accepted.Load())*1000
	assert.Equal(t, expectedRemain, reloadedTok.RemainQuota, "settled token balance must equal initial minus actual consumption")

	var reloadedUser model.User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, 10_000_000-int(accepted.Load())*1000, reloadedUser.Quota, "wallet quota must equal actual consumption without token hold leakage")
}

func TestLimitedTokenHoldLifecycleAndScopes(t *testing.T) {
	db := setupLimitedTokenReserveFixture(t)
	mt := uint(200)
	// Input 100 * modelRatio 2 = 200; output hold 200 * 2 * 3 = 1200 -> token hold = 1400.
	// Actual settlement: prompt 100, completion 50 => quota = 100*2 + 50*6 = 500.

	t.Run("settle releases surplus hold and charges exact", func(t *testing.T) {
		user := model.User{Username: "u1", AffCode: "aff-u1", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "life1key1234567", Status: common.TokenStatusEnabled, RemainQuota: 5000, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)
		ctx := newLimitedTokenContext(t, 5000)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(2, 3),
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		s := info.Billing.(*BillingSession)
		assert.Equal(t, 200, s.preConsumedQuota, "funding pre-consume stays at input estimate")
		assert.Equal(t, 1400, s.tokenConsumed, "token pre-consume includes output hold")

		require.NoError(t, info.Billing.Settle(500))
		var ru model.User
		var rt model.Token
		require.NoError(t, db.First(&ru, user.Id).Error)
		require.NoError(t, db.First(&rt, tok.Id).Error)
		assert.Equal(t, 1_000_000-500, ru.Quota)
		assert.Equal(t, 5000-500, rt.RemainQuota)
	})

	t.Run("refund returns entire hold and funding pre-consume", func(t *testing.T) {
		user := model.User{Username: "u2", AffCode: "aff-u2", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "life2key1234567", Status: common.TokenStatusEnabled, RemainQuota: 5000, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)
		ctx := newLimitedTokenContext(t, 5000)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(2, 3),
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		require.NoError(t, info.Billing.(*BillingSession).refund(ctx, true, nil))
		var ru model.User
		var rt model.Token
		require.NoError(t, db.First(&ru, user.Id).Error)
		require.NoError(t, db.First(&rt, tok.Id).Error)
		assert.Equal(t, 1_000_000, ru.Quota)
		assert.Equal(t, 5000, rt.RemainQuota)
	})

	t.Run("unlimited token keeps legacy input-only pre-consume", func(t *testing.T) {
		user := model.User{Username: "u3", AffCode: "aff-u3", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "life3key1234567", Status: common.TokenStatusEnabled, RemainQuota: 100, UnlimitedQuota: true, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)
		ctx := newLimitedTokenContext(t, 100)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: true,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(2, 3),
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 200, info))
		s := info.Billing.(*BillingSession)
		assert.Equal(t, 200, s.tokenConsumed)
		require.NoError(t, info.Billing.Settle(500))
	})

	t.Run("insufficient token hold rejects before upstream and rolls back wallet", func(t *testing.T) {
		user := model.User{Username: "u4", AffCode: "aff-u4", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "life4key1234567", Status: common.TokenStatusEnabled, RemainQuota: 1000, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)
		ctx := newLimitedTokenContext(t, 1000)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(2, 3),
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.BillingPreference = "wallet_only"
		apiErr := PreConsumeBilling(ctx, 200, info)
		require.NotNil(t, apiErr, "hold of 1400 exceeds 1000 remain_quota and must be rejected")
		var ru model.User
		require.NoError(t, db.First(&ru, user.Id).Error)
		assert.Equal(t, 1_000_000, ru.Quota, "wallet pre-consume must be rolled back on hold rejection")
	})

	t.Run("tiered expression output hold and claude messages max_tokens", func(t *testing.T) {
		// Expression p*2 + c*6 in $/1M => quota = P + 3*C.
		// max_tokens=1000 => C hold = 3000; prompt=500 => P quota = 500; total token hold = 3500.
		user := model.User{Username: "u5", AffCode: "aff-u5", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "life5key1234567", Status: common.TokenStatusEnabled, RemainQuota: 10_000, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)
		ctx := newLimitedTokenContext(t, 10_000)
		ctMax := uint(1000)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-tiered-test", BillingModelName: "limited-tiered-test",
			RelayMode: relayconstant.RelayModeUnknown, UserGroup: "default", UsingGroup: "default",
			Request: &dto.ClaudeRequest{Model: "limited-tiered-test", MaxTokens: &ctMax},
		}
		info.SetEstimatePromptTokens(500)
		// Funding pre-consume from ModelPriceHelper tiered is prompt*2/1e6*QuotaPerUnit = 500.
		info.PriceData = hosttypes.PriceData{ModelRatio: 2, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 500, info))
		s := info.Billing.(*BillingSession)
		// hold = P(500) diff (withCost P=500, C=1000 => (1000+6000 - 1000)/1e6*500000 = 3000) => 500 + 3000 = 3500.
		assert.Equal(t, 3500, s.tokenConsumed)
		require.NoError(t, info.Billing.Settle(800)) // actual P=500(500) + C=100(300) = 800
		var rt model.Token
		require.NoError(t, db.First(&rt, tok.Id).Error)
		assert.Equal(t, 10_000-800, rt.RemainQuota)
	})
}

func TestLimitedTokenZeroInputPreConsumeStillReservesOutputHold(t *testing.T) {
	db := setupLimitedTokenReserveFixture(t)

	t.Run("direct preConsumedQuota=0 reserves hold and blocks concurrent burst", func(t *testing.T) {
		user := model.User{Username: "tiny-u", AffCode: "aff-tiny-u", Status: common.UserStatusEnabled, Quota: 10_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		// Hold = 5000*0.05*4 = 1000 quota; token has 1200 -> first hold passes, concurrent second must fail.
		tok := model.Token{UserId: user.Id, Key: "tinytok0001abcd", Status: common.TokenStatusEnabled, RemainQuota: 1200, UnlimitedQuota: false, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)

		mt := uint(5000)
		ctx := newLimitedTokenContext(t, 1200)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(0.05, 4),
		}
		info.SetEstimatePromptTokens(8)
		info.UserSetting.BillingPreference = "wallet_only"
		operation_setting.GetQuotaSetting().TrustQuotaUSD = 10

		require.Nil(t, PreConsumeBilling(ctx, 0, info), "input preConsumedQuota=0 must still admit when hold fits")
		s := info.Billing.(*BillingSession)
		assert.False(t, s.trusted, "token with remain=1200 must not be trusted at $10 threshold")
		assert.Equal(t, 0, s.preConsumedQuota, "funding pre-consume stays 0")
		assert.Equal(t, 1000, s.tokenConsumed, "token leg reserves full output hold even though effectiveQuota==0")

		info2 := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(0.05, 4),
		}
		info2.SetEstimatePromptTokens(8)
		info2.UserSetting.BillingPreference = "wallet_only"
		require.NotNil(t, PreConsumeBilling(newLimitedTokenContext(t, 1200), 0, info2), "concurrent burst on remaining 200 must be rejected by hold")

		require.NoError(t, info.Billing.Settle(800))
		var rt model.Token
		require.NoError(t, db.First(&rt, tok.Id).Error)
		assert.Equal(t, 1200-800, rt.RemainQuota)
		assert.Equal(t, 800, rt.UsedQuota)
	})

	t.Run("insufficient token rejected at input=0 and wallet unchanged", func(t *testing.T) {
		user := model.User{Username: "tiny-u2", AffCode: "aff-tiny-u2", Status: common.UserStatusEnabled, Quota: 10_000_000, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		tok := model.Token{UserId: user.Id, Key: "tinytok0002abcd", Status: common.TokenStatusEnabled, RemainQuota: 100, UnlimitedQuota: false, ExpiredTime: -1}
		require.NoError(t, db.Create(&tok).Error)

		mt := uint(5000)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, TokenId: tok.Id, TokenKey: tok.Key, TokenUnlimited: false,
			OriginModelName: "limited-token-test", BillingModelName: "limited-token-test",
			RelayMode: relayconstant.RelayModeChatCompletions, UserGroup: "default", UsingGroup: "default",
			Request:   &dto.GeneralOpenAIRequest{Model: "limited-token-test", MaxTokens: &mt},
			PriceData: hostPriceDataForTest(0.05, 4),
		}
		info.SetEstimatePromptTokens(8)
		info.UserSetting.BillingPreference = "wallet_only"
		apiErr := PreConsumeBilling(newLimitedTokenContext(t, 100), 0, info)
		require.NotNil(t, apiErr, "token with 100 remain must be rejected before upstream when hold is 1000")
		assert.Equal(t, 403, apiErr.StatusCode)

		var rt model.Token
		var ru model.User
		require.NoError(t, db.First(&rt, tok.Id).Error)
		require.NoError(t, db.First(&ru, user.Id).Error)
		assert.Equal(t, 100, rt.RemainQuota, "rejected token hold must not leak deduction")
		assert.Equal(t, 10_000_000, ru.Quota, "wallet untouched when token hold rejects")
	})
}

func TestLimitedTokenOutputTokensCoversClaudeSampleAndCompaction(t *testing.T) {
	mtSample := uint(4000)
	claude := &relaycommon.RelayInfo{
		TokenId: 1, Request: &dto.ClaudeRequest{MaxTokensToSample: &mtSample},
		PriceData: hostPriceDataForTest(2, 3),
	}
	assert.True(t, isTokenOutputReserveRequest(claude))
	assert.Equal(t, uint64(4000), limitedTokenOutputTokens(nil, claude))

	comp := &relaycommon.RelayInfo{
		TokenId: 1, RelayMode: relayconstant.RelayModeResponsesCompact,
		Request:   &dto.OpenAIResponsesCompactionRequest{},
		PriceData: hostPriceDataForTest(2, 3),
	}
	assert.True(t, isTokenOutputReserveRequest(comp))
}
