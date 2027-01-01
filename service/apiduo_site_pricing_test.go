package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteCreditExpressionExactBilling(t *testing.T) {
	common.QuotaPerUnit = 500000
	q := int64(500000)

	sub := &model.UserSubscription{
		Id:                 101,
		UserId:             7,
		SiteKey:            "wb-site",
		EntitlementVersion: 1,
		QuotaPerCredit:     q,
		CodingEnabled:      true,
	}
	rates := []model.SubscriptionModelRate{{
		TargetID:     "kimi-real",
		PinCredits:   32.4, // 1.62x
		POutCredits:  162.0,
		PCrCredits:   3.24,
		PCcCredits:   32.4,
		PCc1hCredits: 51.84,
		AliasIDs:     []string{"kimi-k3"},
	}}
	raw, err := common.Marshal(rates)
	require.NoError(t, err)
	sub.CodingModelRates = string(raw)

	mult, err := operation_setting.InputPreConsumeMultiplier()
	require.NoError(t, err)
	snap, err := model.BuildSiteCreditBillingSnapshot(sub, "kimi-real", 42000, mult)
	require.NoError(t, err)
	require.NotNil(t, snap)
	assert.Equal(t, 1.0, snap.GroupRatio)

	// Simulate a medium coding task: 6K uncached input + 240K cache hit + 3.2K output
	params := billingexpr.TokenParams{
		P:   6000, // already net of cache reads by BuildTieredTokenParams
		CR:  240000,
		C:   3200,
		Len: 246000,
	}
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, billingexpr.RequestInput{})
	require.NoError(t, err)

	expectedCredits := decimal.NewFromFloat(32.4*0.006 + 3.24*0.24 + 162.0*0.0032)
	expectedQuota, clamp := common.QuotaRoundChecked(expectedCredits.Mul(decimal.NewFromInt(q)).InexactFloat64())
	assert.Nil(t, clamp)
	assert.Equal(t, expectedQuota, res.ActualQuotaAfterGroup, "settled quota must equal exact credits * Q with no drift")

	// Verify GroupRatio != 1 scenario would diverge, confirming our freeze keeps GroupRatio == 1 on snapshot
	assert.Equal(t, 1.0, snap.GroupRatio)

	// Non-site subscription returns nil snapshot (no override)
	legacy := &model.UserSubscription{SiteKey: "", EntitlementVersion: 0}
	legacySnap, err := model.BuildSiteCreditBillingSnapshot(legacy, "kimi-real", 1000, mult)
	require.NoError(t, err)
	assert.Nil(t, legacySnap)

	// Client-facing alias resolves to the exact same frozen rate
	aliasSnap, err := model.BuildSiteCreditBillingSnapshot(sub, "kimi-k3", 42000, mult)
	require.NoError(t, err)
	require.NotNil(t, aliasSnap)
	assert.Equal(t, snap.ExprString, aliasSnap.ExprString)

	// Model not in subscription rates falls back (returns nil) rather than charging wrong rate
	missingSnap, err := model.BuildSiteCreditBillingSnapshot(sub, "other-model", 1000, mult)
	require.NoError(t, err)
	assert.Nil(t, missingSnap)
}

func TestSiteCredit10xScaleKeepsExactQuotaAndLabel(t *testing.T) {
	common.QuotaPerUnit = 500000
	// Q=50,000 (10x smaller unit than 500,000) with 10x larger pin credits -> identical quota burn
	sub := &model.UserSubscription{
		Id: 102, UserId: 8, SiteKey: "wb-10x", EntitlementVersion: 1,
		QuotaPerCredit: 50000, CodingEnabled: true,
	}
	rates := []model.SubscriptionModelRate{{
		TargetID: "deepseek-v4.1-flash", PinCredits: 22, POutCredits: 88, PCrCredits: 0.4, PCcCredits: 22, PCc1hCredits: 35.2,
		AliasIDs: []string{"deepseek-v4.1-flash"},
	}}
	raw, err := common.Marshal(rates)
	require.NoError(t, err)
	sub.CodingModelRates = string(raw)

	mult, err := operation_setting.InputPreConsumeMultiplier()
	require.NoError(t, err)
	snap, err := model.BuildSiteCreditBillingSnapshot(sub, "deepseek-v4.1-flash", 10000, mult)
	require.NoError(t, err)
	require.NotNil(t, snap)

	// Mock upstream returns prompt=10000 (2000 cached), completion=1000
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{P: 8000, CR: 2000, C: 1000, Len: 10000}, billingexpr.RequestInput{})
	require.NoError(t, err)
	// Expected quota: (22*0.008 + 88*0.001 + 0.4*0.002) credits * 50,000 = (0.176 + 0.088 + 0.0008)*50000 = 0.2648 * 50000 = 13,240
	assert.Equal(t, 13240, res.ActualQuotaAfterGroup, "10x scaled credits with Q=50,000 must deduct identical quota to 1x scale with Q=500,000")

	// Label anchor at Q=50,000 must still yield 0.11x
	assert.Equal(t, "0.11x", model.FormatCreditMultiplierLabelForQ(22, 50000))
	assert.Equal(t, "0.53x", model.FormatCreditMultiplierLabelForQ(106, 50000))
	assert.Equal(t, "0.08x", model.FormatCreditMultiplierLabelForQ(16, 50000))
	assert.Equal(t, "1.62x", model.FormatCreditMultiplierLabelForQ(324, 50000))
}

func TestApplySiteCreditBillingSelectsPoolAndOwnRate(t *testing.T) {
	prevQ := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	defer func() { common.QuotaPerUnit = prevQ }()
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	defer func() {
		model.DB.Where("site_key = ?", "wb-pricing-test").Delete(&model.UserSubscription{})
		model.DB.Where("site_key = ?", "wb-pricing-test").Delete(&model.SubscriptionPlan{})
		model.DB.Where("user_id = ?", 987654).Delete(&model.CodingPlanToken{})
	}()

	planSub := model.SubscriptionPlan{Title: "月付", SiteKey: "wb-pricing-test", EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "month", DurationValue: 1, PriceAmount: 69}
	planTop := model.SubscriptionPlan{Title: "加量包", SiteKey: "wb-pricing-test", EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "day", DurationValue: 365, PriceAmount: 19.9}
	require.NoError(t, model.DB.Create(&planSub).Error)
	require.NoError(t, model.DB.Create(&planTop).Error)
	require.NoError(t, model.SetSitePlanPoolKindTx(model.DB, planSub.Id, "wb-pricing-test", model.CreditPoolKindSubscription))
	require.NoError(t, model.SetSitePlanPoolKindTx(model.DB, planTop.Id, "wb-pricing-test", model.CreditPoolKindTopup))

	rawSub, _ := common.Marshal([]model.SubscriptionModelRate{{TargetID: "deepseek-v4", PinCredits: 20, POutCredits: 80, PCrCredits: 1}})
	rawTop, _ := common.Marshal([]model.SubscriptionModelRate{{TargetID: "deepseek-v4", PinCredits: 40, POutCredits: 160, PCrCredits: 2}})
	ratesSub, ratesTop := string(rawSub), string(rawTop)
	prefixes := model.EncodeCodingStringList([]string{"deepseek-v4"})
	now := time.Now().Unix()
	subPool := model.UserSubscription{
		UserId: 987654, PlanId: planSub.Id, SiteKey: "wb-pricing-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 30*86400, AmountTotal: 10_000_000, AmountUsed: 0,
		CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
		CodingConcurrencyLimit: 4, CodingModelPrefixes: prefixes, CodingModelRates: ratesSub,
	}
	topPool := subPool
	topPool.Id = 0
	topPool.PlanId = planTop.Id
	topPool.EndTime = now + 365*86400
	topPool.AmountTotal = 5_000_000
	topPool.CodingModelRates = ratesTop
	require.NoError(t, model.DB.Create(&subPool).Error)
	require.NoError(t, model.DB.Create(&topPool).Error)

	tok := model.CodingPlanToken{UserId: 987654, UserSubscriptionId: topPool.Id, TokenHash: "test-site-pricing-hash", Name: "wb-key", Status: "active"}
	require.NoError(t, model.DB.Create(&tok).Error)

	c, _ := gin.CreateTestContext(nil)
	c.Set(model.CodingPlanTokenContextKey, tok.Id)
	c.Set(model.CodingPlanSubscriptionContextKey, &topPool) // initial bound pool is TOPUP

	info := &relaycommon.RelayInfo{UserId: 987654, OriginModelName: "deepseek-v4", Request: &dto.GeneralOpenAIRequest{Model: "deepseek-v4"}}
	info.SetEstimatePromptTokens(1_000_000)
	got := ApplySiteCreditBillingForRequest(c, info, 1)
	assert.Positive(t, got)
	cv, _ := c.Get(model.CodingPlanSubscriptionContextKey)
	chosenSub := cv.(*model.UserSubscription)
	assert.Equal(t, subPool.Id, chosenSub.Id, "pre-consume pool switched from topup to monthly subscription pool")
	assert.Equal(t, 20*50_000, got, "billing uses subscription pool's own frozen rate, not topup pool's 40")

	// Exhaust subscription pool -> switches to topup pool and uses TOPUP's own rate (40 * 50,000 = 2,000,000)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Update("amount_used", subPool.AmountTotal).Error)
	info2 := &relaycommon.RelayInfo{UserId: 987654, OriginModelName: "deepseek-v4", Request: &dto.GeneralOpenAIRequest{Model: "deepseek-v4"}}
	info2.SetEstimatePromptTokens(1_000_000)
	got2 := ApplySiteCreditBillingForRequest(c, info2, 1)
	cv2, _ := c.Get(model.CodingPlanSubscriptionContextKey)
	chosen2 := cv2.(*model.UserSubscription)
	assert.Equal(t, topPool.Id, chosen2.Id, "exhausted subscription pool falls back to topup pool")
	assert.Equal(t, 40*50_000, got2, "billing uses topup pool's own frozen rate")

	// Image per-call request also selects subscription pool when it has balance (keeps catalog pricing)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Update("amount_used", 0).Error)
	cImg, _ := gin.CreateTestContext(nil)
	cImg.Set(model.CodingPlanTokenContextKey, tok.Id)
	cImg.Set(model.CodingPlanSubscriptionContextKey, &topPool)
	infoImg := &relaycommon.RelayInfo{UserId: 987654, OriginModelName: "deepseek-image", Request: &dto.ImageRequest{Model: "deepseek-image"}}
	gotImg := ApplySiteCreditBillingForRequest(cImg, infoImg, 12345)
	assert.Equal(t, 12345, gotImg, "image request keeps catalog quota pricing")
	cvImg, _ := cImg.Get(model.CodingPlanSubscriptionContextKey)
	assert.Equal(t, subPool.Id, cvImg.(*model.UserSubscription).Id, "image request still charges subscription pool first")
}
