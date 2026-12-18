package controller

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func generateOfficialPaymentTestKeys(t *testing.T) (privateKeyB64 string, publicKeyB64 string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	prvDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(prvDER), base64.StdEncoding.EncodeToString(pubDER)
}

func TestCompleteOfficialSubscriptionOrderCreatesSnapshotIdempotently(t *testing.T) {
	setupCodingPurchaseAPI(t)
	user := purchaseTestUser(t, "official-sub-user", 0)
	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)

	order := &model.SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          plan.Id,
		Money:           plan.PriceAmount,
		TradeNo:         "official-sub-1",
		PaymentMethod:   "alipay",
		PaymentProvider: model.PaymentProviderAlipay,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	err := model.CompleteOfficialSubscriptionOrder(order.TradeNo, `{}`, model.PaymentProviderAlipay, "alipay", decimal.RequireFromString("1.00"))
	require.ErrorIs(t, err, model.ErrTopUpAmountMismatch)
	assert.Equal(t, common.TopUpStatusPending, model.GetSubscriptionOrderByTradeNo(order.TradeNo).Status)

	err = model.CompleteOfficialSubscriptionOrder(order.TradeNo, `{}`, model.PaymentProviderWechatPay, "wxpay", decimal.RequireFromString("99.00"))
	require.ErrorIs(t, err, model.ErrPaymentMethodMismatch)

	require.NoError(t, model.CompleteOfficialSubscriptionOrder(order.TradeNo, `{"provider":"alipay"}`, model.PaymentProviderAlipay, "alipay", decimal.RequireFromString("99.00")))
	var subs []model.UserSubscription
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	reloaded := model.GetSubscriptionOrderByTradeNo(order.TradeNo)
	require.NotNil(t, reloaded)
	assert.Equal(t, common.TopUpStatusSuccess, reloaded.Status)

	// A replayed callback must not create a second subscription.
	require.NoError(t, model.CompleteOfficialSubscriptionOrder(order.TradeNo, `{"provider":"alipay"}`, model.PaymentProviderAlipay, "alipay", decimal.RequireFromString("99.00")))
	subs = nil
	require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
}

func TestGetSubscriptionPayOrderStatusChecksOwnership(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	engine.GET("/api/subscription/pay/order/:trade_no", asTestUser(GetSubscriptionPayOrderStatus))

	owner := purchaseTestUser(t, "official-status-owner", 0)
	// purchaseTestUser leaves aff_code empty; a second user needs its own value
	// to satisfy the unique index.
	other := &model.User{
		Username:    "official-status-other",
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		AffCode:     "official-status-other-aff",
	}
	require.NoError(t, model.DB.Create(other).Error)
	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)

	order := &model.SubscriptionOrder{
		UserId:          owner.Id,
		PlanId:          plan.Id,
		Money:           plan.PriceAmount,
		TradeNo:         "official-status-1",
		PaymentMethod:   "alipay",
		PaymentProvider: model.PaymentProviderAlipay,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	request := func(userID int) map[string]any {
		req := httptest.NewRequest("GET", "/api/subscription/pay/order/"+order.TradeNo, nil)
		if userID > 0 {
			req.Header.Set("X-Test-User-Id", strconv.Itoa(userID))
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body
	}

	ownerBody := request(owner.Id)
	assert.Equal(t, true, ownerBody["success"])
	data, _ := ownerBody["data"].(map[string]any)
	require.NotNil(t, data)
	assert.Equal(t, "pending", data["status"])

	assert.Equal(t, false, request(other.Id)["success"])
	assert.Equal(t, false, request(0)["success"])
}

func TestSubscriptionRequestEpayRoutesToOfficialAlipay(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	engine.POST("/subscription/epay/pay", asTestUser(SubscriptionRequestEpay))
	user := purchaseTestUser(t, "official-epay-route", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	// 人民币渠道按页面展示的人民币报价收款：展示币种设为 CNY（汇率 1，与 price_amount 等值）。
	_, hideErr := model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: model.CodingPlanCurrencyCNY, Rate: 1})
	require.NoError(t, hideErr)

	privateKey, publicKey := generateOfficialPaymentTestKeys(t)
	paymentSetting := operation_setting.GetPaymentSetting()
	prevAppId, prevPrivate, prevPublic := paymentSetting.AlipayAppId, paymentSetting.AlipayPrivateKey, paymentSetting.AlipayPublicKey
	paymentSetting.AlipayAppId = "2026000000000001"
	paymentSetting.AlipayPrivateKey = privateKey
	paymentSetting.AlipayPublicKey = publicKey
	prevPayMethods := operation_setting.PayMethods
	operation_setting.PayMethods = []map[string]string{{"name": "支付宝", "type": "alipay"}}
	t.Cleanup(func() {
		paymentSetting.AlipayAppId, paymentSetting.AlipayPrivateKey, paymentSetting.AlipayPublicKey = prevAppId, prevPrivate, prevPublic
		operation_setting.PayMethods = prevPayMethods
	})

	body, err := json.Marshal(map[string]any{
		"plan_id":        plan.Id,
		"payment_method": "alipay",
	})
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "/subscription/epay/pay", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User-Id", strconv.Itoa(user.Id))
	// Mobile UA selects the WAP redirect flow, which is signed locally and does
	// not call the Alipay gateway.
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, 200, rec.Code)
	var resp struct {
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "success", resp.Message, string(rec.Body.Bytes()))
	assert.Equal(t, "redirect", resp.Data["pay_type"])
	assert.Equal(t, model.PaymentProviderAlipay, resp.Data["provider"])
	payURL, _ := resp.Data["pay_url"].(string)
	assert.True(t, strings.Contains(payURL, "alipay.trade.wap.pay"), payURL)
	assert.True(t, strings.Contains(payURL, "app_id=2026000000000001"), payURL)

	tradeNo, _ := resp.Data["trade_no"].(string)
	require.NotEmpty(t, tradeNo)
	order := model.GetSubscriptionOrderByTradeNo(tradeNo)
	require.NotNil(t, order)
	assert.Equal(t, user.Id, order.UserId)
	assert.Equal(t, plan.Id, order.PlanId)
	assert.Equal(t, model.PaymentProviderAlipay, order.PaymentProvider)
	assert.Equal(t, "alipay", order.PaymentMethod)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
	assert.InDelta(t, plan.PriceAmount, order.Money, 0.001)
}

func TestSubscriptionOfficialPaymentChargesDisplayedCNYAmount(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	engine.POST("/subscription/epay/pay", asTestUser(SubscriptionRequestEpay))
	user := purchaseTestUser(t, "official-cny-charge", 0)

	plan := purchaseTestCodingPlan()
	require.NoError(t, model.DB.Create(plan).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	privateKey, publicKey := generateOfficialPaymentTestKeys(t)
	paymentSetting := operation_setting.GetPaymentSetting()
	prevAppId, prevPrivate, prevPublic := paymentSetting.AlipayAppId, paymentSetting.AlipayPrivateKey, paymentSetting.AlipayPublicKey
	paymentSetting.AlipayAppId = "2026000000000042"
	paymentSetting.AlipayPrivateKey = privateKey
	paymentSetting.AlipayPublicKey = publicKey
	prevPayMethods := operation_setting.PayMethods
	operation_setting.PayMethods = []map[string]string{{"name": "支付宝", "type": "alipay"}}
	gs := operation_setting.GetGeneralSetting()
	prevDisplay := gs.QuotaDisplayType
	gs.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		paymentSetting.AlipayAppId, paymentSetting.AlipayPrivateKey, paymentSetting.AlipayPublicKey = prevAppId, prevPrivate, prevPublic
		operation_setting.PayMethods = prevPayMethods
		gs.QuotaDisplayType = prevDisplay
	})

	requestOfficial := func() (map[string]any, int64) {
		body, err := json.Marshal(map[string]any{"plan_id": plan.Id, "payment_method": "alipay"})
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/subscription/epay/pay", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User-Id", strconv.Itoa(user.Id))
		req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		var count int64
		require.NoError(t, model.DB.Model(&model.SubscriptionOrder{}).Where("user_id = ?", user.Id).Count(&count).Error)
		return resp, count
	}

	// 展示币种跟随站点（USD）：页面报价不是人民币，人民币渠道必须拒绝下单，不能按 price_amount 直接收款。
	_, hideErr := model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: model.CodingPlanCurrencyInherit})
	require.NoError(t, hideErr)
	resp, count := requestOfficial()
	assert.NotEqual(t, "success", resp["message"], "非 CNY 展示币种不得创建官方支付订单")
	assert.Contains(t, resp["message"], "display currency")
	assert.Zero(t, count, "被拒绝的请求不得留下订单")

	// 展示币种 CNY × 汇率 7.3：实收 = 页面展示的 ¥722.70（99 × 7.3），与 order.Money 一致。
	_, hideErr = model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: model.CodingPlanCurrencyCNY, Rate: 7.3})
	require.NoError(t, hideErr)
	resp, count = requestOfficial()
	require.Equal(t, "success", resp["message"], resp)
	require.EqualValues(t, 1, count)
	data, ok := resp["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "722.70", data["amount"])
	payURL, _ := data["pay_url"].(string)
	parsedURL, parseErr := url.Parse(payURL)
	require.NoError(t, parseErr)
	var bizContent struct {
		TotalAmount string `json:"total_amount"`
	}
	require.NoError(t, json.Unmarshal([]byte(parsedURL.Query().Get("biz_content")), &bizContent))
	assert.Equal(t, "722.70", bizContent.TotalAmount)
	order := model.GetSubscriptionOrderByTradeNo(data["trade_no"].(string))
	require.NotNil(t, order)
	assert.InDelta(t, 722.70, order.Money, 0.001)

	// 易支付走同一人民币口径：展示币种非 CNY 同样拒绝。
	paymentSetting.AlipayAppId = ""
	_, hideErr = model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: model.CodingPlanCurrencyInherit})
	require.NoError(t, hideErr)
	prevPayAddress, prevEpayId, prevEpayKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = "https://pay.example.com", "1001", "epay-secret"
	t.Cleanup(func() {
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = prevPayAddress, prevEpayId, prevEpayKey
	})
	resp, countAfterReject := requestOfficial()
	assert.NotEqual(t, "success", resp["message"], "易支付在非 CNY 展示币种下不得按 price_amount 收款")
	assert.Equal(t, count, countAfterReject, "被拒绝的易支付请求不得留下订单")

	_, hideErr = model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: model.CodingPlanCurrencyCNY, Rate: 7.3})
	require.NoError(t, hideErr)
	resp, countAfterEpay := requestOfficial()
	require.Equal(t, "success", resp["message"], resp)
	require.Equal(t, count+1, countAfterEpay)
	var epayOrder model.SubscriptionOrder
	require.NoError(t, model.DB.Where("payment_provider = ?", model.PaymentProviderEpay).Order("id desc").First(&epayOrder).Error)
	assert.InDelta(t, 722.70, epayOrder.Money, 0.001)
	assert.Equal(t, model.PaymentProviderEpay, epayOrder.PaymentProvider)
}
