package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	officialPaymentSubOrderTimeout  = 15 * time.Second
	officialPayStatusSyncInterval   = 6 * time.Second
	officialPayStatusSyncMaxEntries = 4096
)

func officialPaymentStoredAmount(amount int64) int64 {
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dAmount := decimal.NewFromInt(amount)
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		return dAmount.Div(dQuotaPerUnit).IntPart()
	}
	return amount
}

func officialPaymentCallbackBase() string {
	return strings.TrimRight(service.GetCallbackAddress(), "/")
}

func isOfficialPaymentProvider(provider string) bool {
	return provider == model.PaymentProviderAlipay || provider == model.PaymentProviderWechatPay
}

// requestOfficialPayment creates a top-up order for an official Alipay / WeChat
// Pay payment and returns the QR code or redirect URL the client must use.
func requestOfficialPayment(c *gin.Context, userId int, amount int64, paymentMethod string, provider string, payMoney float64) {
	roundedMoney := decimal.NewFromFloat(payMoney).Round(2)
	if roundedMoney.LessThan(decimal.NewFromFloat(0.01)) {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}

	tradeNo := fmt.Sprintf("USR%dNO%s%d", userId, common.GetRandomString(6), time.Now().Unix())
	topUp := &model.TopUp{
		UserId:          userId,
		Amount:          officialPaymentStoredAmount(amount),
		Money:           roundedMoney.InexactFloat64(),
		TradeNo:         tradeNo,
		PaymentMethod:   paymentMethod,
		PaymentProvider: provider,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if err := topUp.Insert(); err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official payment failed to create top-up order user_id=%d trade_no=%s provider=%s amount=%d error=%q", userId, tradeNo, provider, amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), officialPaymentSubOrderTimeout)
	defer cancel()
	subject := fmt.Sprintf("TUC%d", amount)

	var intent *service.OfficialPaymentIntent
	var err error
	switch provider {
	case model.PaymentProviderAlipay:
		notifyURL := paymentCallbackBaseForRequest(c) + "/api/user/alipay/notify"
		returnURL := paymentReturnPath(c, "/wallet")
		intent, err = service.CreateAlipayOfficialPayment(ctx, tradeNo, roundedMoney, subject, c.Request.UserAgent(), notifyURL, returnURL)
	case model.PaymentProviderWechatPay:
		notifyURL := paymentCallbackBaseForRequest(c) + "/api/user/wechat/notify"
		if service.IsMobileUserAgent(c.Request.UserAgent()) {
			intent, err = service.CreateWechatH5Payment(ctx, tradeNo, roundedMoney, subject, notifyURL, c.ClientIP(), paymentReturnPath(c, "/wallet"))
		} else {
			intent, err = service.CreateWechatNativePayment(ctx, tradeNo, roundedMoney, subject, notifyURL)
		}
	default:
		err = fmt.Errorf("unsupported official payment provider %q", provider)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official payment failed to start payment user_id=%d trade_no=%s provider=%s amount=%d error=%q", userId, tradeNo, provider, amount, err.Error()))
		_ = model.UpdatePendingTopUpStatus(tradeNo, provider, common.TopUpStatusExpired)
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	data := gin.H{
		"pay_type": intent.PayType,
		"provider": provider,
		"trade_no": tradeNo,
		"amount":   roundedMoney.StringFixed(2),
	}
	switch intent.PayType {
	case service.OfficialPayTypeQR:
		data["qr_code"] = intent.QrCode
	case service.OfficialPayTypeRedirect:
		data["pay_url"] = intent.PayURL
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Official payment order created user_id=%d trade_no=%s provider=%s payment_method=%s amount=%d money=%.2f pay_type=%s", userId, tradeNo, provider, paymentMethod, amount, roundedMoney.InexactFloat64(), intent.PayType))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": data})
}

var officialPayStatusSyncState = struct {
	sync.Mutex
	last map[string]int64
}{last: map[string]int64{}}

func allowOfficialPayStatusSync(tradeNo string) bool {
	now := time.Now().Unix()
	officialPayStatusSyncState.Lock()
	defer officialPayStatusSyncState.Unlock()
	if len(officialPayStatusSyncState.last) > officialPayStatusSyncMaxEntries {
		officialPayStatusSyncState.last = map[string]int64{}
	}
	if last, ok := officialPayStatusSyncState.last[tradeNo]; ok && now-last < int64(officialPayStatusSyncInterval/time.Second) {
		return false
	}
	officialPayStatusSyncState.last[tradeNo] = now
	return true
}

// GetPayOrderStatus returns the status of the current user's top-up order.
// With ?sync=1 it first queries the official gateway (throttled per order) so
// a delayed callback does not leave the QR dialog spinning.
func GetPayOrderStatus(c *gin.Context) {
	tradeNo := strings.TrimSpace(c.Param("trade_no"))
	if tradeNo == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	userId := c.GetInt("id")
	topUp := model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil || topUp.UserId != userId {
		common.ApiErrorT(c, "Top-up order does not exist")
		return
	}

	if topUp.Status == common.TopUpStatusPending && c.Query("sync") == "1" && isOfficialPaymentProvider(topUp.PaymentProvider) && allowOfficialPayStatusSync(tradeNo) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
		if _, err := service.QueryAndSettleOfficialTopUp(ctx, topUp); err != nil {
			logger.LogWarn(c.Request.Context(), common.LogText("Official payment status sync failed trade_no=%s provider=%s error=%q", tradeNo, topUp.PaymentProvider, err.Error()))
		}
		cancel()
		if fresh := model.GetTopUpByTradeNo(tradeNo); fresh != nil {
			topUp = fresh
		}
	}

	common.ApiSuccess(c, gin.H{"trade_no": topUp.TradeNo, "status": topUp.Status})
}
