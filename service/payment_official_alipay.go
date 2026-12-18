package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/smartwalle/alipay/v3"
	"github.com/smartwalle/ncrypto"
)

// Alipay product codes and error codes, aligned with sub2api's
// backend/internal/payment/provider/alipay.go.
const (
	alipayProductCodePreCreate = "FACE_TO_FACE_PAYMENT"
	alipayProductCodeWapPay    = "QUICK_WAP_WAY"
	alipayProductCodePagePay   = "FAST_INSTANT_TRADE_PAY"
	alipayErrTradeNotExist     = "ACQ.TRADE_NOT_EXIST"
)

// OfficialPaymentIntent is the provider-neutral result of creating a payment
// order with an official gateway. PayType is either OfficialPayTypeQR (render
// QrCode as a QR code) or OfficialPayTypeRedirect (navigate to PayURL).
type OfficialPaymentIntent struct {
	PayType string
	QrCode  string
	PayURL  string
}

const (
	OfficialPayTypeQR       = "qr"
	OfficialPayTypeRedirect = "redirect"
)

// OfficialTradeState is the outcome of querying an official gateway for a
// previously created order.
type OfficialTradeState struct {
	TradeStatus string
	Paid        bool
	Closed      bool
	TotalAmount decimal.Decimal
	TradeNo     string
	AppId       string
	MchId       string
}

// OfficialPaymentNotification is the verified and decrypted payload of an
// official gateway callback.
type OfficialPaymentNotification struct {
	EventType   string
	OutTradeNo  string
	TradeNo     string
	TradeStatus string
	Paid        bool
	Closed      bool
	TotalAmount decimal.Decimal
	AppId       string
	MchId       string
}

// IsMobileUserAgent reports whether the request comes from a mobile browser,
// which selects the H5 / WAP redirect flows of both official gateways.
func IsMobileUserAgent(userAgent string) bool {
	ua := strings.ToLower(userAgent)
	for _, marker := range []string{"mobile", "android", "iphone", "ipad", "ipod", "harmonyos"} {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

var alipayOfficialClientCache struct {
	mu     sync.Mutex
	key    string
	client *alipay.Client
}

func alipayOfficialCredentials() (appId, privateKey, publicKey string) {
	ps := operation_setting.GetPaymentSetting()
	return strings.TrimSpace(ps.AlipayAppId), strings.TrimSpace(ps.AlipayPrivateKey), strings.TrimSpace(ps.AlipayPublicKey)
}

func getAlipayOfficialClient() (*alipay.Client, error) {
	appId, privateKey, publicKey := alipayOfficialCredentials()
	if appId == "" || privateKey == "" || publicKey == "" {
		return nil, errors.New("alipay official credentials are not configured")
	}
	key := appId + "|" + common.Sha1([]byte(privateKey+"|"+publicKey))
	alipayOfficialClientCache.mu.Lock()
	defer alipayOfficialClientCache.mu.Unlock()
	if alipayOfficialClientCache.client != nil && alipayOfficialClientCache.key == key {
		return alipayOfficialClientCache.client, nil
	}
	client, err := alipay.New(appId, privateKey, true)
	if err != nil {
		return nil, fmt.Errorf("alipay init client: %w", err)
	}
	if err := client.LoadAliPayPublicKey(publicKey); err != nil {
		return nil, fmt.Errorf("alipay load public key: %w", err)
	}
	alipayOfficialClientCache.key = key
	alipayOfficialClientCache.client = client
	return client, nil
}

// CreateAlipayOfficialPayment follows sub2api's Alipay routing:
//   - Mobile: alipay.trade.wap.pay redirect into the Alipay app or H5 page.
//   - Desktop: alipay.trade.precreate (FACE_TO_FACE_PAYMENT) returning a
//     scannable QR payload; when precreate is unavailable for the merchant,
//     fall back to alipay.trade.page.pay and expose the checkout URL only.
func CreateAlipayOfficialPayment(ctx context.Context, tradeNo string, money decimal.Decimal, subject string, userAgent string, notifyURL string, returnURL string) (*OfficialPaymentIntent, error) {
	client, err := getAlipayOfficialClient()
	if err != nil {
		return nil, err
	}
	amount := money.StringFixed(2)
	if IsMobileUserAgent(userAgent) {
		return createAlipayWapTrade(client, tradeNo, amount, subject, notifyURL, returnURL)
	}
	intent, precreateErr := createAlipayPrecreateTrade(ctx, client, tradeNo, amount, subject, notifyURL)
	if precreateErr == nil {
		return intent, nil
	}
	intent, pagePayErr := createAlipayPagePayTrade(client, tradeNo, amount, subject, notifyURL, returnURL)
	if pagePayErr == nil {
		return intent, nil
	}
	return nil, fmt.Errorf("alipay desktop payment failed: precreate=%v; pagepay=%w", precreateErr, pagePayErr)
}

func createAlipayWapTrade(client *alipay.Client, tradeNo, amount, subject, notifyURL, returnURL string) (*OfficialPaymentIntent, error) {
	param := alipay.TradeWapPay{}
	param.OutTradeNo = tradeNo
	param.TotalAmount = amount
	param.Subject = subject
	param.ProductCode = alipayProductCodeWapPay
	param.NotifyURL = notifyURL
	param.ReturnURL = returnURL
	payURL, err := client.TradeWapPay(param)
	if err != nil {
		return nil, fmt.Errorf("alipay TradeWapPay: %w", err)
	}
	return &OfficialPaymentIntent{PayType: OfficialPayTypeRedirect, PayURL: payURL.String()}, nil
}

func createAlipayPrecreateTrade(ctx context.Context, client *alipay.Client, tradeNo, amount, subject, notifyURL string) (*OfficialPaymentIntent, error) {
	param := alipay.TradePreCreate{}
	param.OutTradeNo = tradeNo
	param.TotalAmount = amount
	param.Subject = subject
	param.ProductCode = alipayProductCodePreCreate
	param.NotifyURL = notifyURL
	rsp, err := client.TradePreCreate(ctx, param)
	if err != nil {
		return nil, fmt.Errorf("alipay TradePreCreate: %w", err)
	}
	if rsp == nil {
		return nil, errors.New("alipay TradePreCreate: empty response")
	}
	if rsp.IsFailure() {
		return nil, fmt.Errorf("alipay TradePreCreate failed: %s", rsp.Error.Error())
	}
	if strings.TrimSpace(rsp.QRCode) == "" {
		return nil, errors.New("alipay TradePreCreate: empty qr_code")
	}
	return &OfficialPaymentIntent{PayType: OfficialPayTypeQR, QrCode: rsp.QRCode}, nil
}

func createAlipayPagePayTrade(client *alipay.Client, tradeNo, amount, subject, notifyURL, returnURL string) (*OfficialPaymentIntent, error) {
	param := alipay.TradePagePay{}
	param.OutTradeNo = tradeNo
	param.TotalAmount = amount
	param.Subject = subject
	param.ProductCode = alipayProductCodePagePay
	param.NotifyURL = notifyURL
	param.ReturnURL = returnURL
	payURL, err := client.TradePagePay(param)
	if err != nil {
		return nil, fmt.Errorf("alipay TradePagePay: %w", err)
	}
	// Only PayURL is exposed: page.pay returns a checkout page URL, not a
	// scannable payment QR code.
	return &OfficialPaymentIntent{PayType: OfficialPayTypeRedirect, PayURL: payURL.String()}, nil
}

func parseAlipayAmount(values ...string) (decimal.Decimal, error) {
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		amount, err := decimal.NewFromString(raw)
		if err == nil {
			return amount, nil
		}
	}
	return decimal.Zero, errors.New("no valid amount field")
}

func alipayTradeStatusState(status alipay.TradeStatus) (paid, closed bool) {
	switch status {
	case alipay.TradeStatusSuccess, alipay.TradeStatusFinished:
		return true, false
	case alipay.TradeStatusClosed:
		return false, true
	}
	return false, false
}

// ParseAlipayNotification verifies the RSA2 signature of an asynchronous
// Alipay notification through the SDK and maps it to the neutral form.
func ParseAlipayNotification(ctx context.Context, params url.Values) (*OfficialPaymentNotification, error) {
	// Public-key mode only. The SDK would otherwise treat a non-empty
	// alipay_cert_sn as a certificate-mode request and download that
	// attacker-chosen certificate, so reject the field outright.
	// 必须按原值判断：TrimSpace 为空白的值（"   "）仍会被 SDK 当成证书序列号并触发
	// 证书下载（其按原串查缓存、未命中即持锁下载），匿名请求可借此阻塞验签。
	if _, present := params["alipay_cert_sn"]; present {
		return nil, errors.New("alipay notification carries alipay_cert_sn; certificate mode is not enabled")
	}
	client, err := getAlipayOfficialClient()
	if err != nil {
		return nil, err
	}
	notification, err := client.DecodeNotification(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("alipay verify notification: %w", err)
	}
	if notification == nil {
		return nil, errors.New("alipay verify notification: empty notification")
	}
	amount, err := parseAlipayAmount(notification.TotalAmount, notification.ReceiptAmount, notification.BuyerPayAmount)
	if err != nil {
		return nil, fmt.Errorf("alipay parse notification amount: %w", err)
	}
	paid, closed := alipayTradeStatusState(notification.TradeStatus)
	return &OfficialPaymentNotification{
		OutTradeNo:  strings.TrimSpace(notification.OutTradeNo),
		TradeNo:     strings.TrimSpace(notification.TradeNo),
		TradeStatus: string(notification.TradeStatus),
		Paid:        paid,
		Closed:      closed,
		TotalAmount: amount,
		AppId:       strings.TrimSpace(notification.AppId),
	}, nil
}

func isAlipayTradeNotExist(err error) bool {
	return err != nil && strings.Contains(err.Error(), alipayErrTradeNotExist)
}

// QueryAlipayOfficialTrade queries the Alipay gateway for the state of an
// existing order through alipay.trade.query.
func QueryAlipayOfficialTrade(ctx context.Context, tradeNo string) (*OfficialTradeState, error) {
	client, err := getAlipayOfficialClient()
	if err != nil {
		return nil, err
	}
	result, err := client.TradeQuery(ctx, alipay.TradeQuery{OutTradeNo: tradeNo})
	if err != nil {
		if isAlipayTradeNotExist(err) {
			return &OfficialTradeState{TradeStatus: "TRADE_NOT_EXIST"}, nil
		}
		return nil, fmt.Errorf("alipay TradeQuery: %w", err)
	}
	if result == nil {
		return nil, errors.New("alipay TradeQuery: empty response")
	}
	if result.IsFailure() {
		if string(result.Error.SubCode) == alipayErrTradeNotExist || isAlipayTradeNotExist(result.Error) {
			return &OfficialTradeState{TradeStatus: "TRADE_NOT_EXIST"}, nil
		}
		return nil, fmt.Errorf("alipay TradeQuery failed: %s", result.Error.Error())
	}
	paid, closed := alipayTradeStatusState(result.TradeStatus)
	state := &OfficialTradeState{
		TradeStatus: string(result.TradeStatus),
		Paid:        paid,
		Closed:      closed,
		TradeNo:     strings.TrimSpace(result.TradeNo),
	}
	if paid {
		amount, amountErr := parseAlipayAmount(result.TotalAmount, result.ReceiptAmount, result.BuyerPayAmount, result.InvoiceAmount)
		if amountErr != nil {
			return nil, fmt.Errorf("alipay parse amount: %w", amountErr)
		}
		state.TotalAmount = amount
	}
	return state, nil
}

// ValidateOfficialPaymentOption rejects malformed official payment credentials
// when an administrator saves them, using the same key parsers as the SDKs.
// Empty values are always accepted so a field can stay untouched.
func ValidateOfficialPaymentOption(key, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	switch key {
	case "payment_setting.alipay_private_key":
		if _, err := alipay.New("validate", trimmed, true); err != nil {
			return common.NewMessage("The Alipay application private key is invalid. Paste the RSA2 application private key as base64 or PEM.")
		}
	case "payment_setting.alipay_public_key":
		if _, err := ncrypto.DecodePublicKey([]byte(trimmed)).PKIX().RSAPublicKey(); err != nil {
			return common.NewMessage("The Alipay public key is invalid. Paste the Alipay public key as base64 or PEM.")
		}
	case "payment_setting.wechatpay_private_key":
		if _, err := loadWechatOfficialPrivateKey(trimmed); err != nil {
			return common.NewMessage("The WeChat Pay merchant private key is invalid. Paste apiclient_key.pem content.")
		}
	case "payment_setting.wechatpay_public_key":
		if _, err := loadWechatOfficialPublicKey(trimmed); err != nil {
			return common.NewMessage("The WeChat Pay public key is invalid. Paste the WeChat Pay public key PEM.")
		}
	case "payment_setting.wechatpay_api_v3_secret":
		if len(trimmed) != 32 {
			return common.NewMessage("The WeChat Pay APIv3 key must be exactly 32 characters.")
		}
	}
	return nil
}
