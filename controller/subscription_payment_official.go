package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// requestSubscriptionOfficialPayment creates a subscription order for an
// official Alipay / WeChat Pay payment and returns the QR code or redirect URL
// the client must use. Mirrors requestOfficialPayment for wallet top-ups.
func requestSubscriptionOfficialPayment(c *gin.Context, userId int, plan *model.SubscriptionPlan, paymentMethod string, provider string, couponId *int) {
	money, err := model.CodingPlanCNYCharge(plan)
	if err != nil {
		paymentError(c, err)
		return
	}
	if money.LessThan(decimal.NewFromFloat(0.01)) {
		paymentError(c, common.NewMessage("Plan amount is too low"))
		return
	}

	tradeNo := fmt.Sprintf("SUBUSR%dNO%s%d", userId, common.GetRandomString(6), time.Now().Unix())
	order := &model.SubscriptionOrder{
		UserId:          userId,
		PlanId:          plan.Id,
		Money:           money.InexactFloat64(),
		TradeNo:         tradeNo,
		PaymentMethod:   paymentMethod,
		PaymentProvider: provider,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if couponId != nil {
		money, err = model.InsertOfficialSubscriptionOrderWithCoupon(order, plan, userId, *couponId, money.Shift(2).IntPart())
		if err == model.ErrInviteCouponPlan || err == model.ErrInviteCouponUnavailable {
			common.ApiError(c, err)
			return
		}
	} else {
		err = order.InsertWithPlanSnapshot(plan)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official subscription payment failed to create order user_id=%d trade_no=%s provider=%s error=%q", userId, tradeNo, provider, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), officialPaymentSubOrderTimeout)
	defer cancel()
	subject := fmt.Sprintf("SUB:%s", plan.Title)
	returnURL := subscriptionReturnPathForPlan(c, plan, "success")

	var intent *service.OfficialPaymentIntent
	switch provider {
	case model.PaymentProviderAlipay:
		notifyURL := paymentCallbackBaseForRequest(c) + "/api/subscription/alipay/notify"
		alipayReturnURL := paymentCallbackBaseForRequest(c) + "/api/subscription/alipay/return"
		intent, err = service.CreateAlipayOfficialPayment(ctx, tradeNo, money, subject, c.Request.UserAgent(), notifyURL, alipayReturnURL)
	case model.PaymentProviderWechatPay:
		notifyURL := paymentCallbackBaseForRequest(c) + "/api/subscription/wechat/notify"
		if service.IsMobileUserAgent(c.Request.UserAgent()) {
			intent, err = service.CreateWechatH5Payment(ctx, tradeNo, money, subject, notifyURL, c.ClientIP(), returnURL)
		} else {
			intent, err = service.CreateWechatNativePayment(ctx, tradeNo, money, subject, notifyURL)
		}
	default:
		err = fmt.Errorf("unsupported official payment provider %q", provider)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official subscription payment failed to start payment user_id=%d trade_no=%s provider=%s error=%q", userId, tradeNo, provider, err.Error()))
		_ = model.ExpireSubscriptionOrder(tradeNo, provider)
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	data := gin.H{
		"pay_type": intent.PayType,
		"provider": provider,
		"trade_no": tradeNo,
		"amount":   money.StringFixed(2),
	}
	switch intent.PayType {
	case service.OfficialPayTypeQR:
		data["qr_code"] = intent.QrCode
	case service.OfficialPayTypeRedirect:
		data["pay_url"] = intent.PayURL
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Official subscription order created user_id=%d trade_no=%s provider=%s payment_method=%s money=%.2f pay_type=%s", userId, tradeNo, provider, paymentMethod, money.InexactFloat64(), intent.PayType))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": data})
}

func subscriptionOrderPayload(provider string, notification *service.OfficialPaymentNotification) string {
	return common.GetJsonString(map[string]string{
		"provider":     provider,
		"out_trade_no": notification.OutTradeNo,
		"trade_no":     notification.TradeNo,
		"trade_status": notification.TradeStatus,
		"total_amount": notification.TotalAmount.StringFixed(2),
		"event_type":   notification.EventType,
	})
}

func settleSubscriptionOfficialNotification(c *gin.Context, provider string, notification *service.OfficialPaymentNotification) error {
	tradeNo := notification.OutTradeNo
	LockOrder(tradeNo)
	defer UnlockOrder(tradeNo)
	err := model.CompleteOfficialSubscriptionOrder(tradeNo, subscriptionOrderPayload(provider, notification), provider, notificationMethod(provider), notification.TotalAmount)
	if err != nil {
		return err
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Official subscription order succeeded trade_no=%s provider=%s client_ip=%s", tradeNo, provider, c.ClientIP()))
	return nil
}

func notificationMethod(provider string) string {
	if provider == model.PaymentProviderAlipay {
		return "alipay"
	}
	return "wxpay"
}

// SubscriptionAlipayNotify handles the asynchronous notification for Coding
// Plan subscription orders paid through the official Alipay gateway.
func SubscriptionAlipayNotify(c *gin.Context) {
	ctx := c.Request.Context()
	if !isAlipayOfficialTopUpEnabled() {
		logger.LogWarn(ctx, common.LogText("Alipay subscription webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.URL.Path, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	values := alipayCallbackValues(c)
	if len(values) == 0 {
		logger.LogWarn(ctx, common.LogText("Alipay subscription webhook params are empty path=%q client_ip=%s", c.Request.URL.Path, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	notification, err := service.ParseAlipayNotification(ctx, values)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("Alipay subscription webhook signature verification failed path=%q client_ip=%s error=%q", c.Request.URL.Path, c.ClientIP(), err.Error()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	if !alipayNotificationMatchesAppId(notification) {
		logger.LogWarn(ctx, common.LogText("Alipay subscription webhook app_id mismatch path=%q client_ip=%s app_id=%q", c.Request.URL.Path, c.ClientIP(), notification.AppId))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	if notification.OutTradeNo == "" {
		logger.LogWarn(ctx, common.LogText("Alipay subscription webhook missing out_trade_no path=%q client_ip=%s", c.Request.URL.Path, c.ClientIP()))
		writeAlipayNotifyBody(c, "fail")
		return
	}
	if notification.Paid {
		if err := settleSubscriptionOfficialNotification(c, model.PaymentProviderAlipay, notification); err != nil {
			logger.LogWarn(ctx, common.LogText("Alipay subscription top-up processing failed trade_no=%s client_ip=%s error=%q", notification.OutTradeNo, c.ClientIP(), err.Error()))
			writeAlipayNotifyBody(c, "fail")
			return
		}
		writeAlipayNotifyBody(c, "success")
		return
	}
	if notification.Closed {
		if err := model.ExpireSubscriptionOrder(notification.OutTradeNo, model.PaymentProviderAlipay); err != nil {
			logger.LogWarn(ctx, common.LogText("Alipay subscription failed to expire closed order trade_no=%s error=%q", notification.OutTradeNo, err.Error()))
		}
		writeAlipayNotifyBody(c, "success")
		return
	}
	writeAlipayNotifyBody(c, "success")
}

// SubscriptionAlipayReturn handles the browser redirect back from Alipay for a
// subscription order. The asynchronous notification is authoritative; this only
// attempts an idempotent settlement so the console reflects the purchase
// immediately, then redirects to the return path for the plan type.
func SubscriptionAlipayReturn(c *gin.Context) {
	ctx := c.Request.Context()
	values := alipayCallbackValues(c)
	if len(values) == 0 {
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		return
	}
	if !isAlipayOfficialTopUpEnabled() {
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		return
	}
	notification, err := service.ParseAlipayNotification(ctx, values)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("Alipay subscription return signature verification failed error=%q", err.Error()))
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		return
	}
	if !alipayNotificationMatchesAppId(notification) || notification.OutTradeNo == "" {
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		return
	}
	if notification.Paid {
		if settleErr := settleSubscriptionOfficialNotification(c, model.PaymentProviderAlipay, notification); settleErr != nil {
			logger.LogWarn(ctx, common.LogText("Alipay subscription return settlement failed trade_no=%s error=%q", notification.OutTradeNo, settleErr.Error()))
			c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, notification.OutTradeNo, "fail"))
			return
		}
		c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, notification.OutTradeNo, "success"))
		return
	}
	c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, notification.OutTradeNo, "pending"))
}

// SubscriptionWechatNotify handles WeChat Pay APIv3 notifications for Coding
// Plan subscription orders.
func SubscriptionWechatNotify(c *gin.Context) {
	ctx := c.Request.Context()
	if !isWechatOfficialTopUpEnabled() {
		logger.LogWarn(ctx, common.LogText("WeChat Pay subscription webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.URL.Path, c.ClientIP()))
		writeWechatNotifyFailure(c, http.StatusServiceUnavailable, "wechat pay is not configured")
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logger.LogError(ctx, common.LogText("WeChat Pay subscription webhook failed to read request body path=%q client_ip=%s error=%q", c.Request.URL.Path, c.ClientIP(), err.Error()))
		writeWechatNotifyFailure(c, http.StatusBadRequest, "invalid request body")
		return
	}
	notification, err := service.ParseWechatNotification(ctx, body, c.Request.Header)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("WeChat Pay subscription webhook signature verification failed path=%q client_ip=%s error_type=%T", c.Request.URL.Path, c.ClientIP(), err))
		writeWechatNotifyFailure(c, http.StatusUnauthorized, "signature verification failed")
		return
	}
	if !service.IsWechatTransactionSuccessEvent(notification) {
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}
	if !wechatNotificationMatchesMerchant(notification) {
		logger.LogWarn(ctx, common.LogText("WeChat Pay subscription webhook merchant mismatch mchid=%q appid=%q client_ip=%s", notification.MchId, notification.AppId, c.ClientIP()))
		writeWechatNotifyFailure(c, http.StatusBadRequest, "merchant mismatch")
		return
	}
	if !notification.Paid || notification.OutTradeNo == "" {
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}
	LockOrder(notification.OutTradeNo)
	err = model.CompleteOfficialSubscriptionOrder(notification.OutTradeNo, subscriptionOrderPayload(model.PaymentProviderWechatPay, notification), model.PaymentProviderWechatPay, "wxpay", notification.TotalAmount)
	UnlockOrder(notification.OutTradeNo)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("WeChat Pay subscription order processing failed trade_no=%s client_ip=%s error=%q", notification.OutTradeNo, c.ClientIP(), err.Error()))
		writeWechatNotifyFailure(c, http.StatusInternalServerError, "order processing failed")
		return
	}
	logger.LogInfo(ctx, common.LogText("WeChat Pay subscription order succeeded trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
	c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
}

// GetSubscriptionPayOrderStatus returns the status of the current user's
// subscription order. With ?sync=1 it first queries the official gateway
// (throttled per order) so a delayed callback does not leave the QR dialog
// spinning.
func GetSubscriptionPayOrderStatus(c *gin.Context) {
	tradeNo := strings.TrimSpace(c.Param("trade_no"))
	if tradeNo == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	order := model.GetSubscriptionOrderByTradeNo(tradeNo)
	if order == nil || order.UserId != c.GetInt("id") {
		common.ApiErrorT(c, "Subscription order does not exist")
		return
	}
	if order.Status == common.TopUpStatusPending && c.Query("sync") == "1" && isOfficialPaymentProvider(order.PaymentProvider) && allowOfficialPayStatusSync(tradeNo) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
		if _, err := service.QueryAndSettleOfficialSubscriptionOrder(ctx, tradeNo); err != nil {
			logger.LogWarn(c.Request.Context(), common.LogText("Official subscription payment status sync failed trade_no=%s provider=%s error=%q", tradeNo, order.PaymentProvider, err.Error()))
		}
		cancel()
		if fresh := model.GetSubscriptionOrderByTradeNo(tradeNo); fresh != nil {
			order = fresh
		}
	}
	common.ApiSuccess(c, gin.H{"trade_no": order.TradeNo, "status": order.Status})
}
