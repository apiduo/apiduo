package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func generateTestRSAKey(t *testing.T) (*rsa.PrivateKey, string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	prvDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return key,
		base64.StdEncoding.EncodeToString(prvDER),
		base64.StdEncoding.EncodeToString(pubDER)
}

func TestIsMobileUserAgent(t *testing.T) {
	assert.True(t, IsMobileUserAgent("Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148"))
	assert.True(t, IsMobileUserAgent("Mozilla/5.0 (Linux; Android 14; Pixel 8)"))
	assert.False(t, IsMobileUserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"))
}

func TestWechatAmountAndRedirectHelpers(t *testing.T) {
	fen, err := yuanToFen(decimal.RequireFromString("10.00"))
	require.NoError(t, err)
	assert.Equal(t, int64(1000), fen)

	_, err = yuanToFen(decimal.Zero)
	assert.Error(t, err)

	assert.Equal(t,
		"https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb?prepay_id=1&redirect_url=https%3A%2F%2Fexample.com%2Fwallet",
		appendWxpayRedirectURL("https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb?prepay_id=1", "https://example.com/wallet"))
	assert.Equal(t,
		"https://wx.tenpay.com/pay?redirect_url=https%3A%2F%2Fexample.com%2Fwallet",
		appendWxpayRedirectURL("https://wx.tenpay.com/pay", "https://example.com/wallet"))
}

func TestFormatPEMWrapsBareKeyMaterial(t *testing.T) {
	_, prv, _ := generateTestRSAKey(t)
	wrapped := formatPEM(prv, "PRIVATE KEY")
	assert.True(t, strings.HasPrefix(wrapped, "-----BEGIN PRIVATE KEY-----"))
	assert.True(t, strings.HasSuffix(wrapped, "-----END PRIVATE KEY-----"))
	alreadyPEM := "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----"
	assert.Equal(t, alreadyPEM, formatPEM(alreadyPEM, "PRIVATE KEY"))
}

func TestValidateOfficialPaymentOption(t *testing.T) {
	_, prv, pub := generateTestRSAKey(t)

	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.alipay_private_key", prv))
	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.alipay_public_key", pub))
	assert.Error(t, ValidateOfficialPaymentOption("payment_setting.alipay_private_key", "not-a-key"))
	assert.Error(t, ValidateOfficialPaymentOption("payment_setting.alipay_public_key", "not-a-key"))

	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.wechatpay_private_key", prv))
	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.wechatpay_public_key", pub))
	assert.Error(t, ValidateOfficialPaymentOption("payment_setting.wechatpay_public_key", "not-a-key"))

	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.wechatpay_api_v3_secret", strings.Repeat("a", 32)))
	assert.Error(t, ValidateOfficialPaymentOption("payment_setting.wechatpay_api_v3_secret", "short"))

	// Empty values always pass so a field can stay untouched while its pair is
	// being configured.
	assert.NoError(t, ValidateOfficialPaymentOption("payment_setting.alipay_private_key", ""))
}

func signAlipayNotificationForTest(t *testing.T, platformKey *rsa.PrivateKey, params map[string]string) string {
	t.Helper()
	keys := make([]string, 0, len(params))
	for key, value := range params {
		if key == "sign" || key == "sign_type" || strings.TrimSpace(value) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+params[key])
	}
	digest := sha256.Sum256([]byte(strings.Join(parts, "&")))
	signature, err := rsa.SignPKCS1v15(rand.Reader, platformKey, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(signature)
}

func TestParseAlipayNotification(t *testing.T) {
	_, merchantPrivate, _ := generateTestRSAKey(t)
	platformKey, _, platformPublic := generateTestRSAKey(t)

	ps := operation_setting.GetPaymentSetting()
	old := *ps
	t.Cleanup(func() { *ps = old })
	ps.AlipayAppId = "2026000000000001"
	ps.AlipayPrivateKey = merchantPrivate
	ps.AlipayPublicKey = platformPublic

	params := map[string]string{
		"app_id":       ps.AlipayAppId,
		"charset":      "utf-8",
		"out_trade_no": "USR1NOTEST123",
		"trade_no":     "2026121722001400000000000001",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "10.00",
		"sign_type":    "RSA2",
	}
	params["sign"] = signAlipayNotificationForTest(t, platformKey, params)

	values := url.Values{}
	for key, value := range params {
		values.Set(key, value)
	}
	notification, err := ParseAlipayNotification(context.Background(), values)
	require.NoError(t, err)
	assert.True(t, notification.Paid)
	assert.False(t, notification.Closed)
	assert.Equal(t, "USR1NOTEST123", notification.OutTradeNo)
	assert.Equal(t, ps.AlipayAppId, notification.AppId)
	assert.Equal(t, "10.00", notification.TotalAmount.StringFixed(2))

	// Tampering with the amount invalidates the signature.
	tampered := url.Values{}
	for key, value := range params {
		tampered.Set(key, value)
	}
	tampered.Set("total_amount", "0.01")
	_, err = ParseAlipayNotification(context.Background(), tampered)
	assert.Error(t, err)
}

func encryptWechatResourceForTest(t *testing.T, apiV3Key string, nonce string, payload any) string {
	t.Helper()
	plaintext, err := json.Marshal(payload)
	require.NoError(t, err)
	block, err := aes.NewCipher([]byte(apiV3Key))
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	ciphertext := gcm.Seal(nil, []byte(nonce), plaintext, []byte("transaction"))
	return base64.StdEncoding.EncodeToString(ciphertext)
}

func TestParseWechatNotification(t *testing.T) {
	_, merchantPrivate, _ := generateTestRSAKey(t)
	platformKey, _, platformPublic := generateTestRSAKey(t)
	apiV3Key := "0123456789abcdef0123456789abcdef"

	ps := operation_setting.GetPaymentSetting()
	old := *ps
	t.Cleanup(func() { *ps = old })
	ps.WechatPayAppId = "wx0000000000000001"
	ps.WechatPayMchId = "1900000001"
	ps.WechatPayApiV3Key = apiV3Key
	ps.WechatPayPrivateKey = merchantPrivate
	ps.WechatPaySerialNo = "5157F09EFDC096DE15EBE81A47057A76"
	ps.WechatPayPublicKey = platformPublic
	ps.WechatPayPublicKeyId = "PUB_KEY_ID_000000000000000000"

	resource := map[string]any{
		"algorithm": "AEAD_AES_256_GCM",
		"ciphertext": encryptWechatResourceForTest(t, apiV3Key, "123456789012", map[string]any{
			"appid":          ps.WechatPayAppId,
			"mchid":          ps.WechatPayMchId,
			"out_trade_no":   "USR2NOTEST456",
			"transaction_id": "4200000000202612170000000001",
			"trade_state":    "SUCCESS",
			"amount":         map[string]any{"total": 1000, "currency": "CNY"},
		}),
		"associated_data": "transaction",
		"nonce":           "123456789012",
		"original_type":   "transaction",
	}
	body, err := json.Marshal(map[string]any{
		"id":            "EV-2018022511223320873",
		"event_type":    "TRANSACTION.SUCCESS",
		"resource_type": "encrypt-resource",
		"resource":      resource,
	})
	require.NoError(t, err)

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "test-nonce-123456"
	message := timestamp + "\n" + nonce + "\n" + string(body) + "\n"
	digest := sha256.Sum256([]byte(message))
	signature, err := rsa.SignPKCS1v15(rand.Reader, platformKey, crypto.SHA256, digest[:])
	require.NoError(t, err)

	headers := http.Header{}
	headers.Set("Wechatpay-Timestamp", timestamp)
	headers.Set("Wechatpay-Nonce", nonce)
	headers.Set("Wechatpay-Serial", ps.WechatPayPublicKeyId)
	headers.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(signature))

	notification, err := ParseWechatNotification(context.Background(), body, headers)
	require.NoError(t, err)
	assert.True(t, IsWechatTransactionSuccessEvent(notification))
	assert.True(t, notification.Paid)
	assert.Equal(t, "USR2NOTEST456", notification.OutTradeNo)
	assert.Equal(t, "4200000000202612170000000001", notification.TradeNo)
	assert.Equal(t, "10.00", notification.TotalAmount.StringFixed(2))

	// A tampered body fails signature verification.
	tamperedBody := bytes.Replace(body, []byte("EV-2018022511223320873"), []byte("EV-2018022511223320874"), 1)
	_, err = ParseWechatNotification(context.Background(), tamperedBody, headers)
	assert.Error(t, err)

	// A tampered signature fails verification.
	badHeaders := headers.Clone()
	badHeaders.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString([]byte("bad-signature")))
	_, err = ParseWechatNotification(context.Background(), body, badHeaders)
	assert.Error(t, err)
	_ = fmt.Sprintf
}
