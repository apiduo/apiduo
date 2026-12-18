package controller

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

func writeWechatNotifyFailure(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"code": "FAIL", "message": message})
}

func wechatNotificationMatchesMerchant(notification *service.OfficialPaymentNotification) bool {
	ps := operation_setting.GetPaymentSetting()
	return notification.MchId == strings.TrimSpace(ps.WechatPayMchId) &&
		notification.AppId == strings.TrimSpace(ps.WechatPayAppId)
}

// WechatPayNotify handles WeChat Pay APIv3 payment notifications: the SDK
// verify handler checks the request signature and decrypts the AEAD_AES_256_GCM
// resource; the merchant identity and amount are then checked against the
// stored order before crediting quota.
func WechatPayNotify(c *gin.Context) {
	ctx := c.Request.Context()
	if !isWechatOfficialTopUpEnabled() {
		logger.LogWarn(ctx, common.LogText("WeChat Pay webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		writeWechatNotifyFailure(c, http.StatusServiceUnavailable, "wechat pay is not configured")
		return
	}

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logger.LogError(ctx, common.LogText("WeChat Pay webhook failed to read request body path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		writeWechatNotifyFailure(c, http.StatusBadRequest, "invalid request body")
		return
	}
	notification, err := service.ParseWechatNotification(ctx, body, c.Request.Header)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("WeChat Pay webhook signature verification failed path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		writeWechatNotifyFailure(c, http.StatusUnauthorized, "signature verification failed")
		return
	}
	if !service.IsWechatTransactionSuccessEvent(notification) {
		logger.LogInfo(ctx, common.LogText("WeChat Pay webhook ignored event event_type=%s client_ip=%s", notification.EventType, c.ClientIP()))
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}
	if !wechatNotificationMatchesMerchant(notification) {
		logger.LogWarn(ctx, common.LogText("WeChat Pay webhook merchant mismatch mchid=%q appid=%q client_ip=%s", notification.MchId, notification.AppId, c.ClientIP()))
		writeWechatNotifyFailure(c, http.StatusBadRequest, "merchant mismatch")
		return
	}
	if !notification.Paid {
		logger.LogInfo(ctx, common.LogText("WeChat Pay webhook ignored trade_state trade_no=%s trade_state=%s client_ip=%s", notification.OutTradeNo, notification.TradeStatus, c.ClientIP()))
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}
	if notification.OutTradeNo == "" {
		logger.LogWarn(ctx, common.LogText("WeChat Pay webhook missing out_trade_no client_ip=%s", c.ClientIP()))
		writeWechatNotifyFailure(c, http.StatusBadRequest, "missing out_trade_no")
		return
	}
	logger.LogInfo(ctx, common.LogText("WeChat Pay webhook received trade_no=%s transaction_id=%s amount_total=%s client_ip=%s", notification.OutTradeNo, notification.TradeNo, notification.TotalAmount.StringFixed(2), c.ClientIP()))

	LockOrder(notification.OutTradeNo)
	defer UnlockOrder(notification.OutTradeNo)
	alreadyDone, err := model.RechargeOfficial(notification.OutTradeNo, model.PaymentProviderWechatPay, "wxpay", notification.TotalAmount, c.ClientIP())
	if err != nil {
		switch {
		case errors.Is(err, model.ErrTopUpNotFound):
			logger.LogWarn(ctx, common.LogText("WeChat Pay callback order not found trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
		case errors.Is(err, model.ErrPaymentMethodMismatch):
			logger.LogWarn(ctx, common.LogText("WeChat Pay order payment gateway mismatch trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
		case errors.Is(err, model.ErrTopUpStatusInvalid):
			logger.LogWarn(ctx, common.LogText("WeChat Pay order status invalid trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
		case errors.Is(err, model.ErrTopUpAmountMismatch):
			logger.LogWarn(ctx, common.LogText("WeChat Pay order amount mismatch trade_no=%s amount_total=%s client_ip=%s", notification.OutTradeNo, notification.TotalAmount.StringFixed(2), c.ClientIP()))
		default:
			logger.LogError(ctx, common.LogText("WeChat Pay top-up processing failed trade_no=%s client_ip=%s error=%q", notification.OutTradeNo, c.ClientIP(), err.Error()))
		}
		writeWechatNotifyFailure(c, http.StatusInternalServerError, "order processing failed")
		return
	}
	if alreadyDone {
		logger.LogInfo(ctx, common.LogText("WeChat Pay duplicate callback ignored trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
	} else {
		logger.LogInfo(ctx, common.LogText("WeChat Pay top-up succeeded trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
	}
	c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
}
