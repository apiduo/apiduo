package controller

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func signEpayParamsMD5(params map[string]string, key string) map[string]string {
	filtered := epay.ParamsFilter(params)
	keys, values := epay.ParamsSort(filtered)
	qs, err := epay.CreateUrlStringWithError(keys, values)
	if err != nil {
		return params
	}
	sum := md5.Sum([]byte(qs + key))
	params["sign"] = hex.EncodeToString(sum[:])
	params["sign_type"] = "MD5"
	return params
}

func setupEpayGuardHTTPTest(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	confirmPaymentComplianceForTest(t)
	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	prevBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	prevAddr, prevID, prevKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	ps := operation_setting.GetPaymentSetting()
	prevSign := ps.EpaySignType
	prevMethods := operation_setting.PayMethods

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TopUp{}, &model.SubscriptionOrder{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.Log{}))
	model.DB, model.LOG_DB = db, db
	operation_setting.PayAddress = "https://pay.example.com"
	operation_setting.EpayId = "10001"
	operation_setting.EpayKey = "secret-md5-key"
	ps.EpaySignType = operation_setting.EpaySignTypeMD5
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}

	t.Cleanup(func() {
		common.RedisEnabled = prevRedis
		common.BatchUpdateEnabled = prevBatch
		model.DB, model.LOG_DB = prevDB, prevLogDB
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = prevAddr, prevID, prevKey
		ps.EpaySignType = prevSign
		operation_setting.PayMethods = prevMethods
	})
	return db
}

func TestEpayWebhookRejectsPidAndMoneyMismatch(t *testing.T) {
	db := setupEpayGuardHTTPTest(t)
	u := model.User{Username: "epay_http_u", Status: common.UserStatusEnabled, Quota: 0, AffCode: "epayhttpu1"}
	require.NoError(t, db.Create(&u).Error)
	top := model.TopUp{
		UserId: u.Id, Amount: 1, Money: 1.00, TradeNo: "HTTP-EPAY-GUARD-1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(&top).Error)

	r := gin.New()
	r.POST("/api/user/epay/notify", EpayNotify)

	send := func(mutate func(map[string]string)) string {
		params := map[string]string{
			"pid": "10001", "type": "alipay", "out_trade_no": "HTTP-EPAY-GUARD-1",
			"name": "topup", "money": "1.00", "trade_status": epay.StatusTradeSuccess,
		}
		mutate(params)
		params = signEpayParamsMD5(params, "secret-md5-key")
		form := url.Values{}
		for k, v := range params {
			form.Set(k, v)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/user/epay/notify", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return strings.TrimSpace(w.Body.String())
	}

	// 1. Wrong pid with valid signature (simulating cross-merchant shared key)
	assert.Equal(t, "fail", send(func(p map[string]string) { p["pid"] = "99999" }))
	assert.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(top.TradeNo).Status)

	// 2. Missing pid
	assert.Equal(t, "fail", send(func(p map[string]string) { delete(p, "pid") }))
	assert.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(top.TradeNo).Status)

	// 3. Underpayment with valid signature and correct pid
	assert.Equal(t, "fail", send(func(p map[string]string) { p["money"] = "0.01" }))
	assert.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(top.TradeNo).Status)
	assert.Equal(t, 0, mustGetQuota(t, u.Id))

	// 4. Invalid money format
	assert.Equal(t, "fail", send(func(p map[string]string) { p["money"] = "abc" }))
	assert.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(top.TradeNo).Status)

	// 5. Exact paid money succeeds once; duplicate callback idempotent
	assert.Equal(t, "success", send(func(p map[string]string) {}))
	assert.Equal(t, "success", send(func(p map[string]string) {}))
	assert.Equal(t, int(common.QuotaPerUnit), mustGetQuota(t, u.Id))
}

func mustGetQuota(t *testing.T, uid int) int {
	t.Helper()
	q, err := model.GetUserQuota(uid, true)
	require.NoError(t, err)
	return q
}
