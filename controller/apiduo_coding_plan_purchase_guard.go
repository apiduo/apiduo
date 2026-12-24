package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// rejectUsedFirstPurchasePlan 在创建支付订单前拦截已用过首开资格（账号历史有任意
// 订阅或已支付订单）的请求，避免先收款、回调建订阅时才失败。
// 返回 true 表示已经写出错误响应，调用方应立即 return。
func rejectUsedFirstPurchasePlan(c *gin.Context, userId int, plan *model.SubscriptionPlan) bool {
	if plan == nil || !plan.FirstPurchaseOnly || userId <= 0 {
		return false
	}
	used, err := model.HasPriorSubscriptionPurchase(userId)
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
