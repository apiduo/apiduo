package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type epayNotifyLogCapture struct {
	writer      *bytes.Buffer
	errorWriter *bytes.Buffer
}

// setupEpayNotifyLogTest 配置 MD5 易支付网关并把 gin 的两路输出换成内存缓冲。
func setupEpayNotifyLogTest(t *testing.T) *epayNotifyLogCapture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	originalPayAddress := operation_setting.PayAddress
	originalEpayID := operation_setting.EpayId
	originalEpayKey := operation_setting.EpayKey
	paymentSetting := operation_setting.GetPaymentSetting()
	originalSignType := paymentSetting.EpaySignType
	originalMerchantPrivateKey := paymentSetting.EpayMerchantPrivateKey
	originalPlatformPublicKey := paymentSetting.EpayPlatformPublicKey
	originalOut, originalErrOut := gin.DefaultWriter, gin.DefaultErrorWriter
	originalDB, originalLogDB := model.DB, model.LOG_DB
	capture := &epayNotifyLogCapture{writer: &bytes.Buffer{}, errorWriter: &bytes.Buffer{}}
	t.Cleanup(func() {
		operation_setting.PayAddress = originalPayAddress
		operation_setting.EpayId = originalEpayID
		operation_setting.EpayKey = originalEpayKey
		paymentSetting.EpaySignType = originalSignType
		paymentSetting.EpayMerchantPrivateKey = originalMerchantPrivateKey
		paymentSetting.EpayPlatformPublicKey = originalPlatformPublicKey
		gin.DefaultWriter, gin.DefaultErrorWriter = originalOut, originalErrOut
		model.DB, model.LOG_DB = originalDB, originalLogDB
	})
	operation_setting.PayAddress = "https://pay.example.com"
	operation_setting.EpayId = "epay_id"
	operation_setting.EpayKey = "test-key"
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeMD5
	paymentSetting.EpayMerchantPrivateKey = ""
	paymentSetting.EpayPlatformPublicKey = ""
	gin.DefaultWriter = capture.writer
	gin.DefaultErrorWriter = capture.errorWriter
	return capture
}

func postEpayNotify(t *testing.T, params map[string]string) string {
	t.Helper()
	router := gin.New()
	router.POST("/notify", SubscriptionEpayNotify)
	form := url.Values{}
	for key, value := range params {
		form.Set(key, value)
	}
	request := httptest.NewRequest(http.MethodPost, "/notify", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder.Body.String()
}

func TestSubscriptionEpayNotifyLogsRejectedRealCallbacks(t *testing.T) {
	capture := setupEpayNotifyLogTest(t)

	forged := map[string]string{
		"pid": "epay_id", "type": "alipay", "money": "9.90", "name": "SUB:Lite",
		"out_trade_no": "SUBUSR1NOforged", "trade_status": epay.StatusTradeSuccess,
		"sign_type": "MD5", "sign": "invalid",
	}
	require.Equal(t, "fail", postEpayNotify(t, forged))
	assert.Contains(t, capture.errorWriter.String(), "epay_subscription_notify_failed stage=verify trade_no=SUBUSR1NOforged")
	assert.NotContains(t, capture.writer.String(), "epay_subscription_notify_failed")

	// 无订单号的探测请求只写普通 SYS 日志，不进入巡检风险标记。
	capture.writer.Reset()
	capture.errorWriter.Reset()
	probe := map[string]string{"pid": "epay_id", "out_trade_no": "probe", "sign_type": "MD5", "sign": "invalid"}
	require.Equal(t, "fail", postEpayNotify(t, probe))
	assert.NotContains(t, capture.errorWriter.String(), "epay_subscription_notify_failed")
	assert.Contains(t, capture.writer.String(), "subscription epay notify skipped stage=verify trade_no=probe")
}

func TestSubscriptionEpayNotifyLogsMissingClient(t *testing.T) {
	capture := setupEpayNotifyLogTest(t)
	operation_setting.EpayKey = ""
	params := map[string]string{
		"pid": "epay_id", "out_trade_no": "SUBUSR1NOconfig",
		"trade_status": epay.StatusTradeSuccess, "sign_type": "MD5", "sign": "invalid",
	}
	require.Equal(t, "fail", postEpayNotify(t, params))
	assert.Contains(t, capture.errorWriter.String(), "epay_subscription_notify_failed stage=config_missing trade_no=SUBUSR1NOconfig")
}

func TestSubscriptionEpayNotifyLogsCompletionFailure(t *testing.T) {
	capture := setupEpayNotifyLogTest(t)
	// 空库没有 subscription_orders 表：验签通过后订单完成必然失败，用于覆盖 complete 分支。
	setupModelListControllerTestDB(t)
	client := GetEpayClient()
	require.NotNil(t, client)
	signed, err := client.SignParams(map[string]string{
		"type": "alipay", "money": "9.90", "name": "SUB:Lite",
		"out_trade_no": "SUBUSR1NOcomplete", "trade_status": epay.StatusTradeSuccess,
	})
	require.NoError(t, err)
	require.Equal(t, "fail", postEpayNotify(t, signed))
	assert.Contains(t, capture.errorWriter.String(), "epay_subscription_notify_failed stage=complete trade_no=SUBUSR1NOcomplete")
}
