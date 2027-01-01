package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteCreditBillingFailsClosedOnMissingOrWrongPoolRates(t *testing.T) {
	prevQ := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	defer func() { common.QuotaPerUnit = prevQ }()
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	sk := "wb-p0-safety"
	defer func() {
		model.DB.Where("site_key = ?", sk).Delete(&model.UserSubscription{})
		model.DB.Where("site_key = ?", sk).Delete(&model.SubscriptionPlan{})
		model.DB.Where("user_id = ?", 987655).Delete(&model.CodingPlanToken{})
	}()

	planSub := model.SubscriptionPlan{Title: "月付安全测试", SiteKey: sk, EntitlementVersion: 1, CodingEnabled: true, Enabled: true, DurationUnit: "month", DurationValue: 1, PriceAmount: 69}
	require.NoError(t, model.DB.Create(&planSub).Error)
	require.NoError(t, model.SetSitePlanPoolKindTx(model.DB, planSub.Id, sk, model.CreditPoolKindSubscription))

	// Subscription pool priced at PinCredits=20, topup pool priced at PinCredits=40 for m1 only.
	rawSub, _ := common.Marshal([]model.SubscriptionModelRate{{TargetID: "m1", PinCredits: 20, POutCredits: 80}})
	rawTop, _ := common.Marshal([]model.SubscriptionModelRate{{TargetID: "m1", PinCredits: 40, POutCredits: 160}})
	prefixes := model.EncodeCodingStringList([]string{"m1"})
	now := time.Now().Unix()
	subPool := model.UserSubscription{
		UserId: 987655, PlanId: planSub.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 30*86400, AmountTotal: 10_000_000,
		CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
		CodingConcurrencyLimit: 4, CodingModelPrefixes: prefixes, CodingModelRates: string(rawSub),
	}
	topPool := subPool
	topPool.Id = 0
	topPool.EndTime = now + 365*86400
	topPool.AmountTotal = 5_000_000
	topPool.CodingModelRates = string(rawTop)
	require.NoError(t, model.DB.Create(&subPool).Error)
	require.NoError(t, model.DB.Create(&topPool).Error)

	tok := model.CodingPlanToken{UserId: 987655, UserSubscriptionId: topPool.Id, TokenHash: "p0-safety-hash", Name: "wb-key", Status: "active"}
	require.NoError(t, model.DB.Create(&tok).Error)

	// Case 1: chosen pool (topup) HAS rate for m2? m2 is in subPool rates? Put m2 ONLY in subPool rates, switch to topup pool that lacks m2.
	rawSubM2, _ := common.Marshal([]model.SubscriptionModelRate{
		{TargetID: "m1", PinCredits: 20, POutCredits: 80},
		{TargetID: "m2", PinCredits: 10, POutCredits: 40},
	})
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Update("coding_model_rates", string(rawSubM2)).Error)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Update("amount_used", subPool.AmountTotal).Error) // exhaust subscription

	c, _ := gin.CreateTestContext(nil)
	c.Set(model.CodingPlanTokenContextKey, tok.Id)
	c.Set(model.CodingPlanSubscriptionContextKey, &subPool)
	info := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m2", Request: &dto.GeneralOpenAIRequest{Model: "m2"}}
	info.SetEstimatePromptTokens(1000)
	// Subscription exhausted -> chosen switches to topup pool. Topup lacks m2 rate:
	// must NOT reuse subPool's m2 rate, and must NOT fall back to catalog USD quota. Must return -1.
	got := ApplySiteCreditBillingForRequest(c, info, 123456)
	assert.Equal(t, -1, got, "missing rate on chosen pool must fail closed (-1 -> 400 ModelPriceError), never charge another pool's rate or catalog USD price")

	// Case 2: empty coding_model_rates on the pool -> return -1 (fail closed), not catalog USD price.
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Updates(map[string]any{"amount_used": 0, "coding_model_rates": ""}).Error)
	c2, _ := gin.CreateTestContext(nil)
	c2.Set(model.CodingPlanTokenContextKey, tok.Id)
	c2.Set(model.CodingPlanSubscriptionContextKey, &subPool)
	info2 := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info2.SetEstimatePromptTokens(1000)
	got2 := ApplySiteCreditBillingForRequest(c2, info2, 123456)
	assert.Equal(t, -1, got2, "empty model rate snapshot must fail closed")
}
