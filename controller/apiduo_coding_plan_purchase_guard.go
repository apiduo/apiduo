package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// rejectUsedFirstPurchasePlan 在创建支付订单前拦截已用过首开资格（账号已购买过本计划）
// 的请求，避免先收款、回调建订阅时才失败。
// 返回 true 表示已经写出错误响应，调用方应立即 return。
func rejectUsedFirstPurchasePlan(c *gin.Context, userId int, plan *model.SubscriptionPlan) bool {
	if enforceSitePlanPaymentPolicy(c, plan) {
		return true
	}
	if plan == nil || !plan.FirstPurchaseOnly || userId <= 0 {
		return false
	}
	used, err := model.HasPriorPlanPurchase(userId, plan.Id)
	if err != nil {
		common.ApiError(c, err)
		return true
	}
	if used {
		common.ApiErrorT(c, "Purchase limit for this plan has been reached")
		return true
	}
	return false
}

// enforceSitePlanPaymentPolicy blocks non-CNY / unallowed payment methods on plans owned by an independent site
// and rejects cross-site purchase attempts where Host belongs to a different published site.
func enforceSitePlanPaymentPolicy(c *gin.Context, plan *model.SubscriptionPlan) bool {
	if plan == nil {
		return false
	}
	planSite := strings.TrimSpace(plan.SiteKey)
	// Strict two-way plan/site ownership on purchase:
	// - On an independent site host: only its own plans (site_key == plan.SiteKey) may be purchased
	//   (main-site plans with site_key="" are also rejected here, never silently sold on a credits site).
	// - On a non-site host (main / static coding host): only unassigned main plans (site_key=="") may be
	//   purchased; site-dedicated plans must be purchased from their owning site domain.
	if reqSite := model.FindPublishedSiteByHost(c.Request.Host); reqSite != nil {
		if reqSite.SiteKey != planSite {
			common.ApiErrorT(c, "This plan belongs to another site and cannot be purchased from this domain")
			return true
		}
	} else if planSite != "" {
		common.ApiErrorT(c, "This plan belongs to an independent site and must be purchased on that site's domain")
		return true
	}
	// Wallet balance purchase is forbidden for plans with AllowBalancePay=false
	// (SubscriptionRequestBalancePay also enforces this at its entry point).
	if strings.HasSuffix(c.Request.URL.Path, "/balance/pay") && !plan.AllowBalancePayValue() {
		common.ApiErrorT(c, "Balance payment is not allowed for this site plan")
		return true
	}
	// External USD channels (stripe / creem / waffo-pancake) are forbidden on site plans
	p := c.Request.URL.Path
	if strings.Contains(p, "/stripe/") || strings.Contains(p, "/creem/") || strings.Contains(p, "waffo") {
		common.ApiErrorT(c, "External currency payment channels are not supported for this site plan")
		return true
	}
	// For epay endpoint: check payment method against site's settlement whitelist
	if strings.Contains(p, "/epay/pay") {
		method := strings.ToLower(strings.TrimSpace(c.PostForm("payment_method")))
		if method == "" {
			// JSON body fallback: read payment method via ShouldBindJSON copy
			var body struct {
				PaymentMethod string `json:"payment_method"`
			}
			if b, err := c.GetRawData(); err == nil && len(b) > 0 {
				c.Request.Body = io.NopCloser(bytes.NewReader(b))
				_ = json.Unmarshal(b, &body)
				method = strings.ToLower(strings.TrimSpace(body.PaymentMethod))
			}
		}
		doc := model.FindPublishedSiteByKey(plan.SiteKey)
		if doc != nil && method != "" {
			allowed := false
			for _, m := range doc.Settlement.Methods {
				if m == method || (m == "wechat" && method == "wxpay") || (m == "epay") {
					allowed = true
					break
				}
			}
			if !allowed {
				common.ApiErrorT(c, "This payment method is not enabled on this site")
				return true
			}
		}
	}
	return false
}
