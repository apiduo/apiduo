package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

func alipayCallbackValues(c *gin.Context) url.Values {
	values := url.Values{}
	if c.Request.Method == http.MethodPost {
		if err := c.Request.ParseForm(); err != nil {
			return values
		}
		for key := range c.Request.PostForm {
			values.Set(key, c.Request.PostForm.Get(key))
		}
		return values
	}
	for key := range c.Request.URL.Query() {
		values.Set(key, c.Request.URL.Query().Get(key))
	}
	return values
}

func alipayNotificationMatchesAppId(notification *service.OfficialPaymentNotification) bool {
	expected := strings.TrimSpace(operation_setting.GetPaymentSetting().AlipayAppId)
	return expected != "" && notification.AppId == expected
}

// settleAlipayNotification credits a verified successful Alipay payment. The
// amount check happens inside RechargeOfficial against the stored order.
func settleAlipayNotification(c *gin.Context, notification *service.OfficialPaymentNotification) (bool, error) {
	tradeNo := notification.OutTradeNo
	LockOrder(tradeNo)
	defer UnlockOrder(tradeNo)
	alreadyDone, err := model.RechargeOfficial(tradeNo, model.PaymentProviderAlipay, "alipay", notification.TotalAmount, c.ClientIP())
	if err != nil {
		return false, err
	}
	if alreadyDone {
		logger.LogInfo(c.Request.Context(), common.LogText("Alipay duplicate callback ignored trade_no=%s client_ip=%s", tradeNo, c.ClientIP()))
	} else {
		logger.LogInfo(c.Request.Context(), common.LogText("Alipay top-up succeeded trade_no=%s client_ip=%s", tradeNo, c.ClientIP()))
	}
	return true, nil
}

func writeAlipayNotifyBody(c *gin.Context, body string) {
	_, _ = c.Writer.Write([]byte(body))
}

// AlipayNotify handles the asynchronous notification (server-to-server) from
// the official Alipay open platform.
func AlipayNotify(c *gin.Context) {
	ctx := c.Request.Context()
	if !isAlipayOfficialTopUpEnabled() {
		logger.LogWarn(ctx, common.LogText("Alipay webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}

	values := alipayCallbackValues(c)
	if len(values) == 0 {
		logger.LogWarn(ctx, common.LogText("Alipay webhook params are empty path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	notification, err := service.ParseAlipayNotification(ctx, values)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("Alipay webhook signature verification failed path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	if !alipayNotificationMatchesAppId(notification) {
		logger.LogWarn(ctx, common.LogText("Alipay webhook app_id mismatch path=%q client_ip=%s app_id=%q", c.Request.RequestURI, c.ClientIP(), notification.AppId))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	if notification.OutTradeNo == "" {
		logger.LogWarn(ctx, common.LogText("Alipay webhook missing out_trade_no path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	logger.LogInfo(ctx, common.LogText("Alipay webhook received trade_no=%s trade_status=%s trade_no_gateway=%s total_amount=%s client_ip=%s", notification.OutTradeNo, notification.TradeStatus, notification.TradeNo, notification.TotalAmount.StringFixed(2), c.ClientIP()))

	if notification.Paid {
		if _, err := settleAlipayNotification(c, notification); err != nil {
			switch {
			case errors.Is(err, model.ErrTopUpNotFound):
				logger.LogWarn(ctx, common.LogText("Alipay callback order not found trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
			case errors.Is(err, model.ErrPaymentMethodMismatch):
				logger.LogWarn(ctx, common.LogText("Alipay order payment gateway mismatch trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
			case errors.Is(err, model.ErrTopUpStatusInvalid):
				logger.LogWarn(ctx, common.LogText("Alipay order status invalid trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
			case errors.Is(err, model.ErrTopUpAmountMismatch):
				logger.LogWarn(ctx, common.LogText("Alipay order amount mismatch trade_no=%s total_amount=%s client_ip=%s", notification.OutTradeNo, notification.TotalAmount.StringFixed(2), c.ClientIP()))
			default:
				logger.LogError(ctx, common.LogText("Alipay top-up processing failed trade_no=%s client_ip=%s error=%q", notification.OutTradeNo, c.ClientIP(), err.Error()))
			}
			writeAlipayNotifyBody(c, "fail")
			return
		}
		writeAlipayNotifyBody(c, "success")
		return
	}
	if notification.Closed {
		if err := model.UpdatePendingTopUpStatus(notification.OutTradeNo, model.PaymentProviderAlipay, common.TopUpStatusExpired); err != nil && !errors.Is(err, model.ErrTopUpStatusInvalid) {
			logger.LogWarn(ctx, common.LogText("Alipay failed to expire closed order trade_no=%s error=%q", notification.OutTradeNo, err.Error()))
		}
		logger.LogInfo(ctx, common.LogText("Alipay webhook marked order closed trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
		writeAlipayNotifyBody(c, "success")
		return
	}
	logger.LogInfo(ctx, common.LogText("Alipay webhook ignored trade_status trade_no=%s trade_status=%s client_ip=%s", notification.OutTradeNo, notification.TradeStatus, c.ClientIP()))
	writeAlipayNotifyBody(c, "success")
}

// AlipayReturn handles the browser redirect back from Alipay after payment.
// The asynchronous notification is authoritative; this handler only attempts
// an idempotent settlement so the wallet page shows the result immediately,
// then redirects back to the wallet.
func AlipayReturn(c *gin.Context) {
	ctx := c.Request.Context()
	values := alipayCallbackValues(c)
	if len(values) > 0 && isAlipayOfficialTopUpEnabled() {
		if notification, err := service.ParseAlipayNotification(ctx, values); err == nil {
			if alipayNotificationMatchesAppId(notification) && notification.Paid && notification.OutTradeNo != "" {
				if _, settleErr := settleAlipayNotification(c, notification); settleErr != nil && !errors.Is(settleErr, model.ErrTopUpNotFound) {
					logger.LogWarn(ctx, common.LogText("Alipay return settlement failed trade_no=%s error=%q", notification.OutTradeNo, settleErr.Error()))
				}
			}
		} else {
			logger.LogWarn(ctx, common.LogText("Alipay return signature verification failed error=%q", err.Error()))
		}
	}
	c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet"))
}
