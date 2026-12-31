package controller

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

type SubscriptionEpayPayRequest struct {
	PlanId        int    `json:"plan_id"`
	PaymentMethod string `json:"payment_method"`
	/* APIDUO:coding-plan-invite-coupon:BEGIN */
	CouponId *int `json:"coupon_id"`
	/* APIDUO:coding-plan-invite-coupon:END */
}

func SubscriptionRequestEpay(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}

	var req SubscriptionEpayPayRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	/* APIDUO:coding-plan-invite-coupon:BEGIN */
	provider := officialProviderForPaymentMethod(req.PaymentMethod)
	if req.CouponId != nil && provider == "" {
		common.ApiErrorT(c, "Coupon is only supported for Alipay or WeChat Pay")
		return
	}
	/* APIDUO:coding-plan-invite-coupon:END */

	plan, err := model.GetSubscriptionPlanById(req.PlanId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !plan.Enabled {
		common.ApiErrorT(c, "Subscription plan is not enabled")
		return
	}
	/* APIDUO:coding-plan-retire:BEGIN */
	// 全局开关关闭或计划配置不完整时不售出新的 Coding 计划（在途订单回调不受此限）。
	if !model.IsCodingPlanEnabled() {
		common.ApiErrorT(c, "Coding Plan is not on sale right now.")
		return
	}
	if !plan.CodingEnabled {
		common.ApiErrorT(c, "Only Coding Plan plans can be purchased")
		return
	}
	if err := validateCodingPlanConfig(plan); err != nil {
		common.ApiError(c, err)
		return
	}
	/* APIDUO:coding-plan-retire:END */
	if plan.PriceAmount < 0.01 {
		common.ApiErrorT(c, "Plan amount is too low")
		return
	}
	/* APIDUO:cny-plan-charge:BEGIN */
	// 易支付/官方直连都按人民币结算：金额必须等于页面展示的人民币报价（展示币种非 CNY 时拒绝）。
	planCharge, chargeErr := model.CodingPlanCNYCharge(plan)
	if chargeErr != nil {
		common.ApiError(c, chargeErr)
		return
	}
	if planCharge.InexactFloat64() < 0.01 {
		common.ApiErrorT(c, "Plan amount is too low")
		return
	}
	/* APIDUO:cny-plan-charge:END */
	if !operation_setting.ContainsPayMethod(req.PaymentMethod) {
		common.ApiErrorT(c, "Payment method does not exist")
		return
	}

	userId := c.GetInt("id")
	/* APIDUO:coding-plan-first-purchase:BEGIN */
	if rejectUsedFirstPurchasePlan(c, userId, plan) {
		return
	}
	/* APIDUO:coding-plan-first-purchase:END */
	/* APIDUO:official-payment:BEGIN */
	/* APIDUO:coding-plan-invite-coupon:BEGIN */
	if provider != "" {
		// 官方支付必须在创建订单前做限购检查：回调创建订阅时才检查会变成「收款后无法激活」。
		if plan.MaxPurchasePerUser > 0 {
			count, err := model.CountUserSubscriptionsByPlan(userId, plan.Id)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			if count >= int64(plan.MaxPurchasePerUser) {
				common.ApiErrorT(c, "Purchase limit for this plan has been reached")
				return
			}
		}
		requestSubscriptionOfficialPayment(c, userId, plan, req.PaymentMethod, provider, req.CouponId)
		return
	}
	/* APIDUO:coding-plan-invite-coupon:END */
	/* APIDUO:official-payment:END */
	if plan.MaxPurchasePerUser > 0 {
		count, err := model.CountUserSubscriptionsByPlan(userId, plan.Id)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if count >= int64(plan.MaxPurchasePerUser) {
			common.ApiErrorT(c, "Purchase limit for this plan has been reached")
			return
		}
	}

	/* APIDUO:coding-domain:BEGIN */
	callBackAddress := paymentCallbackBaseForRequest(c)
	/* APIDUO:coding-domain:END */
	returnUrl, err := url.Parse(callBackAddress + "/api/subscription/epay/return")
	if err != nil {
		common.ApiErrorT(c, "Callback URL configuration error")
		return
	}
	notifyUrl, err := url.Parse(callBackAddress + "/api/subscription/epay/notify")
	if err != nil {
		common.ApiErrorT(c, "Callback URL configuration error")
		return
	}

	tradeNo := fmt.Sprintf("%s%d", common.GetRandomString(6), time.Now().Unix())
	tradeNo = fmt.Sprintf("SUBUSR%dNO%s", userId, tradeNo)

	client := GetEpayClient()
	if client == nil {
		common.ApiErrorT(c, "Payment information has not been configured by administrator")
		return
	}

	order := &model.SubscriptionOrder{
		UserId:          userId,
		PlanId:          plan.Id,
		Money:           plan.PriceAmount,
		TradeNo:         tradeNo,
		PaymentMethod:   req.PaymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	/* APIDUO:cny-plan-charge:BEGIN */
	// 实收与订单金额都用页面展示的人民币报价（展示币种非 CNY 已在前面拒绝）。
	order.Money = planCharge.InexactFloat64()
	epayAmount := planCharge.StringFixed(2)
	/* APIDUO:cny-plan-charge:END */
	/* APIDUO:plan-snapshot:BEGIN */
	if err := order.InsertWithPlanSnapshot(plan); err != nil {
		common.ApiErrorT(c, "Failed to create order")
		return
	}
	/* APIDUO:plan-snapshot:END */
	/* APIDUO:cny-plan-charge:BEGIN */
	uri, params, err := client.Purchase(&epay.PurchaseArgs{
		Type:           req.PaymentMethod,
		ServiceTradeNo: tradeNo,
		Name:           fmt.Sprintf("SUB:%s", plan.Title),
		Money:          epayAmount,
		Device:         epay.PC,
		NotifyUrl:      notifyUrl,
		ReturnUrl:      returnUrl,
	})
	/* APIDUO:cny-plan-charge:END */
	if err != nil {
		_ = model.ExpireSubscriptionOrder(tradeNo, model.PaymentProviderEpay)
		common.ApiErrorT(c, "Failed to start payment")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri})
}

func SubscriptionEpayNotify(c *gin.Context) {
	var params map[string]string

	if c.Request.Method == "POST" {
		// POST 请求：从 POST body 解析参数
		if err := c.Request.ParseForm(); err != nil {
			_, _ = c.Writer.Write([]byte("fail"))
			return
		}
		params = lo.Reduce(lo.Keys(c.Request.PostForm), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.PostForm.Get(t)
			return r
		}, map[string]string{})
	} else {
		// GET 请求：从 URL Query 解析参数
		params = lo.Reduce(lo.Keys(c.Request.URL.Query()), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.URL.Query().Get(t)
			return r
		}, map[string]string{})
	}

	if len(params) == 0 {
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	client := GetEpayClient()
	if client == nil {
		/* APIDUO:epay-notify-log:BEGIN */
		logSubscriptionEpayNotifyFailure("config_missing", params["out_trade_no"], "epay client is not configured")
		/* APIDUO:epay-notify-log:END */
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	verifyInfo, err := client.Verify(params)
	if err != nil || !verifyInfo.VerifyStatus {
		/* APIDUO:epay-notify-log:BEGIN */
		detail := "signature verification failed"
		if err != nil {
			detail = err.Error()
		}
		logSubscriptionEpayNotifyFailure("verify", params["out_trade_no"], detail)
		/* APIDUO:epay-notify-log:END */
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	if !epayCallbackPartnerMatches(client, params) {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook partner id mismatch path=%q client_ip=%s callback_pid=%q", c.Request.RequestURI, c.ClientIP(), params["pid"]))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	if verifyInfo.TradeStatus != epay.StatusTradeSuccess {
		/* APIDUO:epay-notify-log:BEGIN */
		logSubscriptionEpayNotifyFailure("trade_status", verifyInfo.ServiceTradeNo, "trade_status="+verifyInfo.TradeStatus)
		/* APIDUO:epay-notify-log:END */
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	LockOrder(verifyInfo.ServiceTradeNo)
	defer UnlockOrder(verifyInfo.ServiceTradeNo)

	/* APIDUO:epay-notify-log:BEGIN */
	paidMoney, payErr := epayPaidMoneyDecimal(verifyInfo.Money)
	if payErr != nil {
		logSubscriptionEpayNotifyFailure("amount_parse", verifyInfo.ServiceTradeNo, verifyInfo.Money)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	if err := model.CompleteSubscriptionOrder(verifyInfo.ServiceTradeNo, common.GetJsonString(verifyInfo), model.PaymentProviderEpay, verifyInfo.Type, paidMoney); err != nil {
		logSubscriptionEpayNotifyFailure("complete", verifyInfo.ServiceTradeNo, err.Error())
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	/* APIDUO:epay-notify-log:END */

	_, _ = c.Writer.Write([]byte("success"))
}

// SubscriptionEpayReturn handles browser return after payment.
// It verifies the payload and completes the order, then redirects to console.
func SubscriptionEpayReturn(c *gin.Context) {
	var params map[string]string

	if c.Request.Method == "POST" {
		// POST 请求：从 POST body 解析参数
		if err := c.Request.ParseForm(); err != nil {
			/* APIDUO:coding-domain:BEGIN */
			c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
			/* APIDUO:coding-domain:END */
			return
		}
		params = lo.Reduce(lo.Keys(c.Request.PostForm), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.PostForm.Get(t)
			return r
		}, map[string]string{})
	} else {
		// GET 请求：从 URL Query 解析参数
		params = lo.Reduce(lo.Keys(c.Request.URL.Query()), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.URL.Query().Get(t)
			return r
		}, map[string]string{})
	}

	if len(params) == 0 {
		/* APIDUO:coding-domain:BEGIN */
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		/* APIDUO:coding-domain:END */
		return
	}

	client := GetEpayClient()
	if client == nil {
		/* APIDUO:coding-domain:BEGIN */
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		/* APIDUO:coding-domain:END */
		return
	}
	verifyInfo, err := client.Verify(params)
	if err != nil || !verifyInfo.VerifyStatus {
		/* APIDUO:coding-domain:BEGIN */
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		/* APIDUO:coding-domain:END */
		return
	}
	if !epayCallbackPartnerMatches(client, params) {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook partner id mismatch path=%q client_ip=%s callback_pid=%q", c.Request.RequestURI, c.ClientIP(), params["pid"]))
		/* APIDUO:coding-domain:BEGIN */
		// apiduo 的 paymentReturnPath 按请求 Host 决定独立域名回跳，需带上下文。
		c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
		/* APIDUO:coding-domain:END */
		return
	}
	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		LockOrder(verifyInfo.ServiceTradeNo)
		defer UnlockOrder(verifyInfo.ServiceTradeNo)
		/* APIDUO:coding-plan-purchase:BEGIN */
		paidMoney, payErr := epayPaidMoneyDecimal(verifyInfo.Money)
		if payErr != nil {
			c.Redirect(http.StatusFound, paymentReturnPath(c, "/wallet?pay=fail"))
			return
		}
		if err := model.CompleteSubscriptionOrder(verifyInfo.ServiceTradeNo, common.GetJsonString(verifyInfo), model.PaymentProviderEpay, verifyInfo.Type, paidMoney); err != nil {
			// Coding 订单回控制台并携带失败标记；历史普通订单仍回钱包页。
			c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, verifyInfo.ServiceTradeNo, "fail"))
			return
		}
		/* APIDUO:coding-plan-purchase:END */
		/* APIDUO:coding-plan-purchase:BEGIN */
		c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, verifyInfo.ServiceTradeNo, "success"))
		/* APIDUO:coding-plan-purchase:END */
		return
	}
	/* APIDUO:coding-plan-purchase:BEGIN */
	c.Redirect(http.StatusFound, subscriptionOrderReturnPath(c, verifyInfo.ServiceTradeNo, "pending"))
	/* APIDUO:coding-plan-purchase:END */
}
