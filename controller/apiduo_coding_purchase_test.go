package controller

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupCodingPurchaseAPI 挂载 Coding 购买接线相关的接口与数据表（SQLite）。
func setupCodingPurchaseAPI(t *testing.T) *gin.Engine {
	return setupCodingPurchaseAPIWithDialect(t, "sqlite", "")
}

// setupCodingPurchaseAPIWithDialect 按指定方言建独立数据库并挂载 Coding 购买接口。
func setupCodingPurchaseAPIWithDialect(t *testing.T, kind, dsn string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db := modelManagementDB(t, kind, dsn)
	// 每个测试用独立 SQLite 库，计划 ID 会重复；清掉进程级计划缓存避免读到上一个测试的计划。
	model.PurgeSubscriptionPlanCache()
	t.Cleanup(func() { _ = model.PurgeSubscriptionPlanCache() })
	require.NoError(t, db.AutoMigrate(
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionOrder{},
		&model.SubscriptionPreConsumeRecord{},
		&model.TopUp{},
		&model.Option{},
		&model.User{},
		&model.CodingPlanToken{},
		&model.ApiduoInviteCode{},
		&model.ApiduoInviteBinding{},
		&model.ApiduoInvitePurchaseClaim{},
		&model.ApiduoInviteReward{},
	))

	paymentSetting := operation_setting.GetPaymentSetting()
	previousConfirmed, previousVersion := paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion
	paymentSetting.ComplianceConfirmed = true
	paymentSetting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() {
		paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion = previousConfirmed, previousVersion
	})

	engine := gin.New()
	engine.GET("/coding-plans", asTestUser(UserListCodingPlans))
	engine.POST("/subscription/balance/pay", asTestUser(SubscriptionRequestBalancePay))
	return engine
}

func purchaseTestCodingPlan() *model.SubscriptionPlan {
	return &model.SubscriptionPlan{
		Title:                  "Pro",
		Subtitle:               "For full-time coding",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1700000000",
		StripePriceId:          "price_coding_pro",
		WaffoPancakeProductId:  "prod_coding_pro",
		MaxPurchasePerUser:     1,
	}
}

func purchaseTestUser(t *testing.T, username string, quota int) *model.User {
	t.Helper()
	user := &model.User{
		Username:    username,
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		Quota:       quota,
		AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

func TestUserListCodingPlansExposesPurchaseFlags(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "coding-purchase-flags", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	now := common.GetTimestamp()
	expired := &model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 120,
		StartTime:   now - 40*24*3600,
		EndTime:     now - 24*3600,
		Status:      "active",
	}
	require.NoError(t, model.DB.Create(expired).Error)

	recorder := codingPlanUserRequest(engine, http.MethodGet, "/coding-plans", user.Id, nil)
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)

	var payload struct {
		Enabled bool                   `json:"enabled"`
		Plans   []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	require.Len(t, payload.Plans, 1)
	view := payload.Plans[0]
	assert.True(t, view.AllowBalancePay, "AllowBalancePay 为空时按默认允许处理")
	assert.True(t, view.SupportsStripe)
	assert.False(t, view.SupportsCreem, "未配置 Creem 产品号时不应展示 Creem 支付")
	assert.True(t, view.SupportsWaffoPancake)
	assert.Equal(t, 1, view.MaxPurchasePerUser)
	assert.Equal(t, 0, view.PurchasedCount, "已过期订阅不计入限购计数")

	active := &model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 120,
		StartTime:   now - 3600,
		EndTime:     now + 24*3600,
		Status:      "active",
	}
	require.NoError(t, model.DB.Create(active).Error)

	recorder = codingPlanUserRequest(engine, http.MethodGet, "/coding-plans", user.Id, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	require.Len(t, payload.Plans, 1)
	assert.Equal(t, 1, payload.Plans[0].PurchasedCount, "生效订阅计入限购计数")
}

func TestSubscriptionReturnPaths(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	_ = engine

	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dash.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	codingPlan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(codingPlan).Error)

	legacyPlan := &model.SubscriptionPlan{
		Title:         "Legacy",
		PriceAmount:   9.9,
		Currency:      "USD",
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   100,
		Enabled:       true,
	}
	require.NoError(t, model.DB.Create(legacyPlan).Error)

	codingOrder := &model.SubscriptionOrder{
		UserId: 1, PlanId: codingPlan.Id, Money: 99, TradeNo: "coding-return-order",
		PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe,
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, codingOrder.Insert())
	legacyOrder := &model.SubscriptionOrder{
		UserId: 1, PlanId: legacyPlan.Id, Money: 9.9, TradeNo: "legacy-return-order",
		PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe,
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, legacyOrder.Insert())

	assert.Equal(t, "https://dash.example.com/coding-plan/console?pay=success", subscriptionOrderReturnPath(nil, "coding-return-order", "success"))
	assert.Equal(t, "https://dash.example.com/coding-plan/console?pay=fail", subscriptionOrderReturnPath(nil, "coding-return-order", "fail"))
	assert.Equal(t, "https://dash.example.com/wallet?pay=success", subscriptionOrderReturnPath(nil, "legacy-return-order", "success"))
	assert.Equal(t, "https://dash.example.com/wallet?pay=pending", subscriptionOrderReturnPath(nil, "missing-trade-no", "pending"))

	assert.Equal(t, "https://dash.example.com/coding-plan/console?pay=success", subscriptionReturnPathForPlan(nil, codingPlan, "success"))
	assert.Equal(t, "https://dash.example.com/wallet?pay=fail", subscriptionReturnPathForPlan(nil, legacyPlan, "fail"))
	assert.Equal(t, "https://dash.example.com/wallet?pay=fail", subscriptionReturnPathForPlan(nil, nil, "fail"))
}

func TestBalancePayCreatesCodingSubscriptionWithSnapshot(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	// 99 USD 需要 ceil(99*500000)=49,500,000 quota
	user := purchaseTestUser(t, "coding-balance-payer", 120000000)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", user.Id, map[string]any{"plan_id": plan.Id})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)

	var reloadedUser model.User
	require.NoError(t, model.DB.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, 120000000-49500000, reloadedUser.Quota, "应扣除计划价格对应的钱包额度")

	var subs []model.UserSubscription
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	sub := subs[0]
	assert.True(t, sub.CodingEnabled)
	assert.Equal(t, plan.CodingProtocols, sub.CodingProtocols)
	assert.Equal(t, plan.CodingModelPrefixes, sub.CodingModelPrefixes)
	assert.EqualValues(t, 12, sub.CodingWindow5hQuota)
	assert.EqualValues(t, 45, sub.CodingWindowWeekQuota)
	assert.Equal(t, 4, sub.CodingConcurrencyLimit)
	assert.Equal(t, 4, sub.CodingTokenLimit)
	assert.Equal(t, "v1700000000", sub.CodingVersion)
	assert.False(t, sub.AllowWalletOverflow)
	assert.Equal(t, "", sub.UpgradeGroup)
	assert.Equal(t, "", sub.PrevUserGroup)
	assert.Equal(t, "", sub.DowngradeGroup)
	assert.Equal(t, "active", sub.Status)
	assert.EqualValues(t, 120, sub.AmountTotal)

	var orders []model.SubscriptionOrder
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&orders).Error)
	require.Len(t, orders, 1)
	assert.Equal(t, common.TopUpStatusSuccess, orders[0].Status)
	assert.Equal(t, model.PaymentProviderBalance, orders[0].PaymentProvider)

	// 限购 1：已有生效订阅后再买应被拒绝。
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", user.Id, map[string]any{"plan_id": plan.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Purchase limit for this plan has been reached")

	var count int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)

	require.NoError(t, model.DB.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, 120000000-49500000, reloadedUser.Quota, "限购拒绝时不得重复扣款")
}

func TestBalancePayRejectsInsufficientCodingBalance(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "coding-balance-poor", 100)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", user.Id, map[string]any{"plan_id": plan.Id})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Insufficient balance")

	var count int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count, "余额不足不得创建订阅")

	var reloadedUser model.User
	require.NoError(t, model.DB.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, 100, reloadedUser.Quota, "余额不足不得扣款")
}

func TestCompleteCodingSubscriptionOrderCreatesSnapshotIdempotently(t *testing.T) {
	setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "coding-order-user", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)

	order := &model.SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          plan.Id,
		Money:           99,
		TradeNo:         "coding-order-complete-1",
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, `{"event":"checkout.completed"}`, model.PaymentProviderStripe, ""))

	var subs []model.UserSubscription
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	sub := subs[0]
	assert.True(t, sub.CodingEnabled)
	assert.Equal(t, plan.CodingProtocols, sub.CodingProtocols)
	assert.Equal(t, plan.CodingModelPrefixes, sub.CodingModelPrefixes)
	assert.EqualValues(t, 12, sub.CodingWindow5hQuota)
	assert.EqualValues(t, 45, sub.CodingWindowWeekQuota)
	assert.Equal(t, 4, sub.CodingConcurrencyLimit)
	assert.Equal(t, 4, sub.CodingTokenLimit)
	assert.Equal(t, "v1700000000", sub.CodingVersion)
	assert.False(t, sub.AllowWalletOverflow)
	assert.Equal(t, "", sub.UpgradeGroup)
	assert.Equal(t, "", sub.PrevUserGroup)
	assert.Equal(t, "", sub.DowngradeGroup)
	assert.Equal(t, "active", sub.Status)
	assert.EqualValues(t, 120, sub.AmountTotal)

	var reloadedUser model.User
	require.NoError(t, model.DB.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, "default", reloadedUser.Group, "Coding 订单完成不得修改用户全局分组")

	var storedOrder model.SubscriptionOrder
	require.NoError(t, model.DB.Where("trade_no = ?", order.TradeNo).First(&storedOrder).Error)
	assert.Equal(t, common.TopUpStatusSuccess, storedOrder.Status)

	// 重复回调：幂等返回成功，不重复创建订阅。
	require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, `{"event":"checkout.completed"}`, model.PaymentProviderStripe, ""))
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestCompleteCodingSubscriptionOrderRejectsProviderMismatch(t *testing.T) {
	setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "coding-order-mismatch", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)

	order := &model.SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          plan.Id,
		Money:           99,
		TradeNo:         "coding-order-mismatch-1",
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	err := model.CompleteSubscriptionOrder(order.TradeNo, `{}`, model.PaymentProviderEpay, "")
	require.Error(t, err)
	assert.ErrorIs(t, err, model.ErrPaymentMethodMismatch)

	var count int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
}

// 全局开关关闭只拦新购，不拦已经创建的在途订单回调完成。
func TestCompleteCodingSubscriptionOrderAllowsInFlightOrderAfterSwitchOff(t *testing.T) {
	setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "coding-inflight-user", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)

	order := &model.SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          plan.Id,
		Money:           99,
		TradeNo:         "coding-inflight-switch-off",
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())
	require.NoError(t, model.SetCodingPlanEnabled(false))

	require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, `{"event":"checkout.completed"}`, model.PaymentProviderStripe, ""))

	var subs []model.UserSubscription
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.True(t, subs[0].CodingEnabled)
}

// 历史普通计划的 pending 订单（退场前已付款的在途订单）必须能完成并创建订阅，重复回调幂等。
func TestCompleteLegacySubscriptionOrderCompletesInFlightOrder(t *testing.T) {
	setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "legacy-order-user", 0)

	legacy := &model.SubscriptionPlan{
		Title:         "Legacy",
		PriceAmount:   9.9,
		Currency:      "USD",
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
		Enabled:       true,
	}
	require.NoError(t, model.DB.Create(legacy).Error)
	order := &model.SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          legacy.Id,
		Money:           9.9,
		TradeNo:         "legacy-order-complete-1",
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, `{}`, model.PaymentProviderStripe, ""))
	var subs []model.UserSubscription
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, legacy.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.False(t, subs[0].CodingEnabled)

	var stored model.SubscriptionOrder
	require.NoError(t, model.DB.Where("trade_no = ?", order.TradeNo).First(&stored).Error)
	assert.Equal(t, common.TopUpStatusSuccess, stored.Status)

	// 幂等重放不重复创建订阅。
	require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, `{}`, model.PaymentProviderStripe, ""))
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, legacy.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
}
