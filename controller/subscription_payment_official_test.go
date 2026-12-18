package controller

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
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
