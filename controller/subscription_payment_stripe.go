package controller

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/thanhpk/randstr"
)

type SubscriptionStripePayRequest struct {
	PlanId int `json:"plan_id"`
}

func SubscriptionRequestStripePay(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}

	var req SubscriptionStripePayRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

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
	if plan.StripePriceId == "" {
		common.ApiErrorT(c, "StripePriceId is not configured for this plan")
		return
	}
	if !strings.HasPrefix(setting.StripeApiSecret, "sk_") && !strings.HasPrefix(setting.StripeApiSecret, "rk_") {
		common.ApiErrorT(c, "Stripe is not configured or key is invalid")
		return
	}
	if setting.StripeWebhookSecret == "" {
		common.ApiErrorT(c, "Stripe webhook is not configured")
		return
	}

	userId := c.GetInt("id")
	user, err := model.GetUserById(userId, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user == nil {
		common.ApiErrorT(c, "User does not exist")
		return
	}

	/* APIDUO:coding-plan-first-purchase:BEGIN */
	if rejectUsedFirstPurchasePlan(c, userId, plan) {
		return
	}
	/* APIDUO:coding-plan-first-purchase:END */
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

	reference := fmt.Sprintf("sub-stripe-ref-%d-%d-%s", user.Id, time.Now().UnixMilli(), randstr.String(4))
	referenceId := "sub_ref_" + common.Sha1([]byte(reference))

	/* APIDUO:coding-plan-purchase:BEGIN */
	// Coding 订单支付完成后回控制台，取消/失败也回控制台并带标记；
	// 历史普通计划订单保持回钱包页。
	stripeSuccessURL := subscriptionReturnPathForPlan(c, plan, "success")
	stripeCancelURL := subscriptionReturnPathForPlan(c, plan, "fail")
	payLink, err := genStripeSubscriptionLink(referenceId, user.StripeCustomer, user.Email, plan.StripePriceId, stripeSuccessURL, stripeCancelURL)
	/* APIDUO:coding-plan-purchase:END */
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Stripe failed to create subscription payment link trade_no=%s plan_id=%d error=%q", referenceId, plan.Id, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	order := &model.SubscriptionOrder{
		UserId:          userId,
		PlanId:          plan.Id,
		Money:           plan.PriceAmount,
		TradeNo:         referenceId,
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	/* APIDUO:plan-snapshot:BEGIN */
	if err := order.InsertWithPlanSnapshot(plan); err != nil {
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	/* APIDUO:plan-snapshot:END */

	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data": gin.H{
			"pay_link": payLink,
		},
	})
}

/* APIDUO:coding-plan-purchase:BEGIN */
func genStripeSubscriptionLink(referenceId string, customerId string, email string, priceId string, successURL string, cancelURL string) (string, error) {
	/* APIDUO:coding-plan-purchase:END */
	stripe.Key = setting.StripeApiSecret

	params := &stripe.CheckoutSessionParams{
		ClientReferenceID: stripe.String(referenceId),
		/* APIDUO:coding-plan-purchase:BEGIN */
		SuccessURL: stripe.String(successURL),
		CancelURL:  stripe.String(cancelURL),
		/* APIDUO:coding-plan-purchase:END */
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{
				Price:    stripe.String(priceId),
				Quantity: stripe.Int64(1),
			},
		},
		Mode: stripe.String(string(stripe.CheckoutSessionModeSubscription)),
	}

	if "" == customerId {
		if "" != email {
			params.CustomerEmail = stripe.String(email)
		}
		params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))
	} else {
		params.Customer = stripe.String(customerId)
	}

	result, err := session.New(params)
	if err != nil {
		return "", err
	}
	return result.URL, nil
}
