package service

import (
	"bytes"
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/h5"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/native"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
)

// WeChat Pay constants, aligned with sub2api's
// backend/internal/payment/provider/wxpay.go.
const (
	wxpayCurrency           = "CNY"
	wxpayH5Type             = "Wap"
	wxpayTradeStateSuccess  = "SUCCESS"
	wxpayEventTransactionOK = "TRANSACTION.SUCCESS"
	wxpayAPIv3KeyLength     = 32
	wxpayTradeStateClosed   = "CLOSED"
	wxpayTradeStateRevoked  = "REVOKED"
	wxpayTradeStatePayError = "PAYERROR"
	wxpayNotifyMaxSkew      = 5 * time.Minute
)

type wechatOfficialClient struct {
	appId   string
	mchId   string
	client  *core.Client
	handler *notify.Handler
}

var wechatOfficialClientCache struct {
	mu     sync.Mutex
	key    string
	holder *wechatOfficialClient
}

// formatPEM wraps a bare base64 key body in PEM headers, matching sub2api's
// formatPEM: users may paste either the .pem file or only its base64 body.
func formatPEM(key, keyType string) string {
	key = strings.TrimSpace(key)
	if strings.HasPrefix(key, "-----BEGIN") {
		return key
	}
	return fmt.Sprintf("-----BEGIN %s-----\n%s\n-----END %s-----", keyType, key, keyType)
}

func loadWechatOfficialPrivateKey(value string) (*rsa.PrivateKey, error) {
	return utils.LoadPrivateKey(formatPEM(value, "PRIVATE KEY"))
}

func loadWechatOfficialPublicKey(value string) (*rsa.PublicKey, error) {
	return utils.LoadPublicKey(formatPEM(value, "PUBLIC KEY"))
}

func wechatOfficialCredentials() (appId, mchId, privateKey, apiV3Key, certSerial, publicKey, publicKeyId string) {
	ps := operation_setting.GetPaymentSetting()
	return strings.TrimSpace(ps.WechatPayAppId),
		strings.TrimSpace(ps.WechatPayMchId),
		strings.TrimSpace(ps.WechatPayPrivateKey),
		strings.TrimSpace(ps.WechatPayApiV3Key),
		strings.TrimSpace(ps.WechatPaySerialNo),
		strings.TrimSpace(ps.WechatPayPublicKey),
		strings.TrimSpace(ps.WechatPayPublicKeyId)
}

// getWechatOfficialClient initializes the APIv3 client the same way sub2api
// does: merchant credential + WeChat Pay public key verifier (public key mode;
// platform certificate mode is intentionally unsupported).
func getWechatOfficialClient() (*wechatOfficialClient, error) {
	appId, mchId, privateKeyText, apiV3Key, certSerial, publicKeyText, publicKeyId := wechatOfficialCredentials()
	if appId == "" || mchId == "" || privateKeyText == "" || apiV3Key == "" || certSerial == "" || publicKeyText == "" || publicKeyId == "" {
		return nil, errors.New("wechat pay official credentials are not configured")
	}
	if len(apiV3Key) != wxpayAPIv3KeyLength {
		return nil, errors.New("wechat pay APIv3 key must be 32 characters")
	}
	key := strings.Join([]string{appId, mchId, certSerial, publicKeyId, common.Sha1([]byte(privateKeyText + "|" + publicKeyText + "|" + apiV3Key))}, "|")
	wechatOfficialClientCache.mu.Lock()
	defer wechatOfficialClientCache.mu.Unlock()
	if wechatOfficialClientCache.holder != nil && wechatOfficialClientCache.key == key {
		return wechatOfficialClientCache.holder, nil
	}
	privateKey, err := loadWechatOfficialPrivateKey(privateKeyText)
	if err != nil {
		return nil, fmt.Errorf("wechat pay load private key: %w", err)
	}
	publicKey, err := loadWechatOfficialPublicKey(publicKeyText)
	if err != nil {
		return nil, fmt.Errorf("wechat pay load public key: %w", err)
	}
	verifier := verifiers.NewSHA256WithRSAPubkeyVerifier(publicKeyId, *publicKey)
	client, err := core.NewClient(context.Background(),
		option.WithMerchantCredential(mchId, certSerial, privateKey),
		option.WithVerifier(verifier),
	)
	if err != nil {
		return nil, fmt.Errorf("wechat pay init client: %w", err)
	}
	handler, err := notify.NewRSANotifyHandler(apiV3Key, verifier)
	if err != nil {
		return nil, fmt.Errorf("wechat pay init notify handler: %w", err)
	}
	holder := &wechatOfficialClient{appId: appId, mchId: mchId, client: client, handler: handler}
	wechatOfficialClientCache.key = key
	wechatOfficialClientCache.holder = holder
	return holder, nil
}

func yuanToFen(money decimal.Decimal) (int64, error) {
	totalFen := money.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
	if totalFen <= 0 {
		return 0, errors.New("wechat pay amount must be positive")
	}
	return totalFen, nil
}

func wechatOfficialStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// CreateWechatNativePayment creates a WeChat Pay APIv3 Native order and
// returns its code_url as a QR payment intent.
func CreateWechatNativePayment(ctx context.Context, tradeNo string, money decimal.Decimal, description string, notifyURL string) (*OfficialPaymentIntent, error) {
	c, err := getWechatOfficialClient()
	if err != nil {
		return nil, err
	}
	totalFen, err := yuanToFen(money)
	if err != nil {
		return nil, err
	}
	cur := wxpayCurrency
	svc := native.NativeApiService{Client: c.client}
	resp, _, err := svc.Prepay(ctx, native.PrepayRequest{
		Appid:       core.String(c.appId),
		Mchid:       core.String(c.mchId),
		Description: core.String(description),
		OutTradeNo:  core.String(tradeNo),
		NotifyUrl:   core.String(notifyURL),
		Amount:      &native.Amount{Total: core.Int64(totalFen), Currency: &cur},
	})
	if err != nil {
		return nil, fmt.Errorf("wxpay native prepay: %w", err)
	}
	codeURL := ""
	if resp != nil {
		codeURL = wechatOfficialStringValue(resp.CodeUrl)
	}
	if strings.TrimSpace(codeURL) == "" {
		return nil, errors.New("wxpay native prepay: empty code_url")
	}
	return &OfficialPaymentIntent{PayType: OfficialPayTypeQR, QrCode: codeURL}, nil
}

// CreateWechatH5Payment creates a WeChat Pay APIv3 H5 order for mobile
// browsers and returns the h5_url redirect, with the wallet return path
// appended as redirect_url (same as sub2api's appendWxpayRedirectURL).
func CreateWechatH5Payment(ctx context.Context, tradeNo string, money decimal.Decimal, description string, notifyURL string, clientIP string, returnURL string) (*OfficialPaymentIntent, error) {
	c, err := getWechatOfficialClient()
	if err != nil {
		return nil, err
	}
	totalFen, err := yuanToFen(money)
	if err != nil {
		return nil, err
	}
	cur := wxpayCurrency
	sceneType := wxpayH5Type
	svc := h5.H5ApiService{Client: c.client}
	resp, _, err := svc.Prepay(ctx, h5.PrepayRequest{
		Appid:       core.String(c.appId),
		Mchid:       core.String(c.mchId),
		Description: core.String(description),
		OutTradeNo:  core.String(tradeNo),
		NotifyUrl:   core.String(notifyURL),
		Amount:      &h5.Amount{Total: core.Int64(totalFen), Currency: &cur},
		SceneInfo: &h5.SceneInfo{
			PayerClientIp: core.String(clientIP),
			H5Info: &h5.H5Info{
				Type:    &sceneType,
				AppName: core.String(common.SystemName),
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("wxpay h5 prepay: %w", err)
	}
	h5URL := ""
	if resp != nil {
		h5URL = wechatOfficialStringValue(resp.H5Url)
	}
	if strings.TrimSpace(h5URL) == "" {
		return nil, errors.New("wxpay h5 prepay: empty h5_url")
	}
	return &OfficialPaymentIntent{PayType: OfficialPayTypeRedirect, PayURL: appendWxpayRedirectURL(h5URL, returnURL)}, nil
}

func appendWxpayRedirectURL(h5URL string, returnURL string) string {
	h5URL = strings.TrimSpace(h5URL)
	returnURL = strings.TrimSpace(returnURL)
	if h5URL == "" || returnURL == "" {
		return h5URL
	}
	sep := "&"
	if !strings.Contains(h5URL, "?") {
		sep = "?"
	}
	return h5URL + sep + "redirect_url=" + url.QueryEscape(returnURL)
}

// QueryWechatOfficialTrade queries the WeChat Pay APIv3 order status via
// query order by out_trade_no.
func QueryWechatOfficialTrade(ctx context.Context, tradeNo string) (*OfficialTradeState, error) {
	c, err := getWechatOfficialClient()
	if err != nil {
		return nil, err
	}
	svc := native.NativeApiService{Client: c.client}
	tx, _, err := svc.QueryOrderByOutTradeNo(ctx, native.QueryOrderByOutTradeNoRequest{
		OutTradeNo: core.String(tradeNo),
		Mchid:      core.String(c.mchId),
	})
	if err != nil {
		return nil, fmt.Errorf("wxpay query order: %w", err)
	}
	if tx == nil {
		return nil, errors.New("wxpay query order: empty response")
	}
	state := &OfficialTradeState{
		TradeStatus: strings.TrimSpace(wechatOfficialStringValue(tx.TradeState)),
		TradeNo:     strings.TrimSpace(wechatOfficialStringValue(tx.TransactionId)),
		AppId:       strings.TrimSpace(wechatOfficialStringValue(tx.Appid)),
		MchId:       strings.TrimSpace(wechatOfficialStringValue(tx.Mchid)),
	}
	if state.TradeNo == "" {
		state.TradeNo = tradeNo
	}
	switch state.TradeStatus {
	case wxpayTradeStateSuccess:
		state.Paid = true
		if tx.Amount != nil && tx.Amount.Total != nil {
			state.TotalAmount = decimal.New(*tx.Amount.Total, -2)
		}
		if state.TotalAmount.LessThanOrEqual(decimal.Zero) {
			return nil, errors.New("wxpay query order: missing paid amount")
		}
	case wxpayTradeStateClosed, wxpayTradeStateRevoked, wxpayTradeStatePayError:
		state.Closed = true
	}
	return state, nil
}

// ParseWechatNotification verifies and decrypts a WeChat Pay APIv3 callback
// through the SDK notify handler, then maps the transaction to the neutral
// notification form.
func ParseWechatNotification(ctx context.Context, rawBody []byte, headers http.Header) (*OfficialPaymentNotification, error) {
	// Replay window: reject callbacks whose signed timestamp is outside five
	// minutes, so a captured notification cannot be re-presented much later.
	timestamp, err := strconv.ParseInt(strings.TrimSpace(headers.Get("Wechatpay-Timestamp")), 10, 64)
	if err != nil {
		return nil, errors.New("wxpay verify notification: invalid timestamp header")
	}
	if delta := time.Since(time.Unix(timestamp, 0)); delta > wxpayNotifyMaxSkew || delta < -wxpayNotifyMaxSkew {
		return nil, errors.New("wxpay verify notification: timestamp outside allowed window")
	}
	c, err := getWechatOfficialClient()
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", io.NopCloser(bytes.NewReader(rawBody)))
	if err != nil {
		return nil, fmt.Errorf("wxpay construct request: %w", err)
	}
	for key, values := range headers {
		for _, value := range values {
			r.Header.Add(key, value)
		}
	}
	var tx payments.Transaction
	nr, err := c.handler.ParseNotifyRequest(ctx, r, &tx)
	if err != nil {
		return nil, fmt.Errorf("wxpay verify notification: %w", err)
	}
	if nr == nil {
		return nil, errors.New("wxpay verify notification: empty notification")
	}
	notification := &OfficialPaymentNotification{
		EventType:   nr.EventType,
		OutTradeNo:  strings.TrimSpace(wechatOfficialStringValue(tx.OutTradeNo)),
		TradeNo:     strings.TrimSpace(wechatOfficialStringValue(tx.TransactionId)),
		TradeStatus: strings.TrimSpace(wechatOfficialStringValue(tx.TradeState)),
		AppId:       strings.TrimSpace(wechatOfficialStringValue(tx.Appid)),
		MchId:       strings.TrimSpace(wechatOfficialStringValue(tx.Mchid)),
	}
	if tx.Amount != nil {
		if tx.Amount.Total != nil {
			notification.TotalAmount = decimal.New(*tx.Amount.Total, -2)
		}
		currency := strings.TrimSpace(wechatOfficialStringValue(tx.Amount.Currency))
		if currency != "" && currency != wxpayCurrency {
			return nil, fmt.Errorf("wxpay verify notification: unsupported currency %q", currency)
		}
	}
	switch notification.TradeStatus {
	case wxpayTradeStateSuccess:
		notification.Paid = true
	case wxpayTradeStateClosed, wxpayTradeStateRevoked, wxpayTradeStatePayError:
		notification.Closed = true
	}
	return notification, nil
}

// IsWechatTransactionSuccessEvent reports whether the callback event is a
// payment success notification.
func IsWechatTransactionSuccessEvent(notification *OfficialPaymentNotification) bool {
	return notification != nil && notification.EventType == wxpayEventTransactionOK
}
