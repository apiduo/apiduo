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
	// Subscription A is the ONLY pool with m2 rate and its balance is 0; Topup B lacks m2 rate.
	// Selector must NEVER borrow A's m2 rate to charge Topup B: chosen pool must remain A (Gate then reports quota exhausted on A).
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Update("amount_used", subPool.AmountTotal).Error)
	got := ApplySiteCreditBillingForRequest(c, info, 123456)
	cvA, _ := c.Get(model.CodingPlanSubscriptionContextKey)
	assert.Equal(t, subPool.Id, cvA.(*model.UserSubscription).Id, "must never charge Topup pool B using Subscription pool A's frozen m2 rate")
	assert.NotEqual(t, -1, got)

	// Case 1b: all pools exhausted (balance == 0) -> return preConsumedQuota so Gate raises native quota-exhausted error (NOT ModelPriceError).
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", 987655).Update("amount_used", 100_000_000).Error)
	infoEx := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	infoEx.SetEstimatePromptTokens(1000)
	gotEx := ApplySiteCreditBillingForRequest(c, infoEx, 123456)
	assert.NotEqual(t, -1, gotEx, "exhausted balance must not masquerade as ModelPriceError")

	// Case 2: all pools lack coding_model_rates -> return -1 (fail closed), not catalog USD price.
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", 987655).Update("coding_model_rates", "").Error)
	c2, _ := gin.CreateTestContext(nil)
	c2.Set(model.CodingPlanTokenContextKey, tok.Id)
	c2.Set(model.CodingPlanSubscriptionContextKey, &subPool)
	info2 := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info2.SetEstimatePromptTokens(1000)
	got2 := ApplySiteCreditBillingForRequest(c2, info2, 123456)
	assert.Equal(t, -1, got2, "all pools missing model rate snapshot must fail closed (-1 -> 400 ModelPriceError)")

	// Case 3: subscription pool has 30 credits remaining with rate 20/M, topup pool has 100 credits with rate 40/M.
	// Input estimate needs 25 credits -> subscription pool CAN cover it with its OWN 20 rate and must be chosen.
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subPool.Id).Updates(map[string]any{
		"amount_total": 100 * 50000, "amount_used": 70 * 50000, "coding_model_rates": string(rawSub),
	}).Error)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", topPool.Id).Updates(map[string]any{
		"amount_total": 100 * 50000, "amount_used": 0,
	}).Error)
	c3, _ := gin.CreateTestContext(nil)
	c3.Set(model.CodingPlanTokenContextKey, tok.Id)
	c3.Set(model.CodingPlanSubscriptionContextKey, &topPool)
	info3 := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info3.SetEstimatePromptTokens(1_000_000)
	got3 := ApplySiteCreditBillingForRequest(c3, info3, 123456)
	assert.Equal(t, 20*50_000, got3, "subscription pool must be evaluated with its OWN rate (20*50k=1,000,000 quota = 20 credits < 30 remaining)")
	cv3, _ := c3.Get(model.CodingPlanSubscriptionContextKey)
	assert.Equal(t, subPool.Id, cv3.(*model.UserSubscription).Id, "subscription pool chosen over topup when it fits by its own rate")

	// Case 4: seat-bound subscription (CodingTeamSeats > 0) with empty rates must also fail closed (-1).
	seatSub := subPool
	seatSub.Id = 888001
	seatSub.CodingTeamSeats = 3
	seatSub.CodingModelRates = ""
	c4, _ := gin.CreateTestContext(nil)
	c4.Set(model.CodingPlanTokenContextKey, tok.Id)
	c4.Set(model.CodingPlanSubscriptionContextKey, &seatSub)
	// Persist seatSub row so DB.First(&realRow) finds it
	row4 := model.UserSubscription{
		Id: 888001, UserId: 987655, PlanId: planSub.Id, SiteKey: sk, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now, EndTime: now + 86400, AmountTotal: 1000000,
		CodingEnabled: true, CodingTeamSeats: 3, CodingModelPrefixes: prefixes, CodingModelRates: "",
	}
	require.NoError(t, model.DB.Create(&row4).Error)
	defer model.DB.Where("id = ?", 888001).Delete(&model.UserSubscription{})
	info4 := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info4.SetEstimatePromptTokens(1000)
	got4 := ApplySiteCreditBillingForRequest(c4, info4, 500000)
	assert.Equal(t, -1, got4, "team seat subscription missing model rate snapshot must also fail closed")

	// Case 5: PreConsumeBilling with -1 aborts cleanly (returns non-nil NewAPIError with HTTP 400) and creates NO BillingSession.
	info5 := &relaycommon.RelayInfo{UserId: 987655, OriginModelName: "m1", Request: &dto.GeneralOpenAIRequest{Model: "m1"}}
	info5.SetEstimatePromptTokens(1000)
	c5, _ := gin.CreateTestContext(nil)
	c5.Set(model.CodingPlanTokenContextKey, tok.Id)
	c5.Set(model.CodingPlanSubscriptionContextKey, &seatSub)
	apiErr := PreConsumeBilling(c5, 500000, info5)
	require.NotNil(t, apiErr, "PreConsumeBilling must reject fail-closed (-1) pre-consumption")
	assert.Nil(t, info5.Billing, "no BillingSession created when rate snapshot is missing")
	assert.Equal(t, 400, apiErr.StatusCode)
}
