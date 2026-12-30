package controller

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func init() {
	auditContentTemplates["coding_plan.subscription_grant"] = "Granted Token Plan ${plan_id} to user ${target_user_id}"
	auditContentTemplates["coding_plan.subscription_invalidate"] = "Invalidated Token Plan subscription ${user_subscription_id} of user ${target_user_id}"
}

// AdminGuardUserCodingSubscriptionByID 路由级目标用户角色守卫：根据 user_subscription_id（或显式 user id）找到归属用户，
// 非 Root 操作者不能对同级/更高级（含 Root）用户执行写操作。挂在 gin 路由链上，对所有调用方（含浏览器会话与 PAT）生效。
func AdminGuardUserCodingSubscriptionByID(targetParam string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param(targetParam))
		if err != nil || id <= 0 {
			common.ApiErrorT(c, "Invalid user ID")
			c.Abort()
			return
		}
		if !checkDomainTargetUserPermission(c, id, true) {
			c.Abort()
			return
		}
		c.Next()
	}
}

// AdminGuardSubscriptionOwnerRole 路由级守卫：根据订阅 ID（参数名固定 :id）查到归属用户后校验角色权限。
// 用于既有发卡 /resets 与调并发 /concurrency 路由（它们只带订阅 ID 参数，handler 内原本不查目标用户角色）。
func AdminGuardSubscriptionOwnerRole() gin.HandlerFunc {
	return func(c *gin.Context) {
		subId, err := strconv.Atoi(c.Param("id"))
		if err != nil || subId <= 0 {
			common.ApiErrorT(c, "Invalid subscription ID")
			c.Abort()
			return
		}
		var sub model.UserSubscription
		if err := model.DB.Select("id", "user_id").First(&sub, subId).Error; err != nil {
			common.ApiErrorT(c, "Subscription does not exist")
			c.Abort()
			return
		}
		if !checkDomainTargetUserPermission(c, sub.UserId, true) {
			c.Abort()
			return
		}
		c.Next()
	}
}

// AdminGrantUserCodingPlan 用户详情抽屉「手动开通 Token Plan」专用接口。
// 与上游通用 /api/subscription/admin/users/:id/subscriptions 相比，额外强制 canManageTargetRole 校验与审计。
func AdminGrantUserCodingPlan(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("id"))
	if err != nil || userId <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	// 先校验目标用户角色权限，再检查支付合规与业务参数（避免越权请求探测服务端配置状态）。
	if !checkDomainTargetUserPermission(c, userId, true) {
		return
	}
	if !requirePaymentCompliance(c) {
		return
	}
	var req struct {
		PlanId int `json:"plan_id"`
	}
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil || req.PlanId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := validateSubscriptionBindablePlan(req.PlanId); err != nil {
		common.ApiError(c, err)
		return
	}
	notice, err := model.AdminBindSubscription(userId, req.PlanId, "admin user detail grant")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := map[string]any{
		"target_user_id": userId,
		"plan_id":        req.PlanId,
	}
	msg := ""
	if notice != nil {
		msg = notice.Error()
	}
	recordManageAuditFor(c, userId, "coding_plan.subscription_grant", params)
	if notice != nil {
		subscriptionChangeSuccess(c, notice)
		return
	}
	common.ApiSuccessT(c, "Plan granted successfully", gin.H{"message": msg})
}

// AdminInvalidateUserCodingSubscription 用户详情抽屉「作废订阅」专用接口（按订阅 ID 定位归属用户并校验角色）。
func AdminInvalidateUserCodingSubscription(c *gin.Context) {
	subId, err := strconv.Atoi(c.Param("id"))
	if err != nil || subId <= 0 {
		common.ApiErrorT(c, "Invalid subscription ID")
		return
	}
	var sub model.UserSubscription
	if err := model.DB.Select("id", "user_id", "plan_id", "coding_enabled").First(&sub, subId).Error; err != nil {
		common.ApiErrorT(c, "Subscription does not exist")
		return
	}
	if !sub.CodingEnabled {
		common.ApiErrorT(c, "Only Token Plan subscriptions can be invalidated here")
		return
	}
	if !checkDomainTargetUserPermission(c, sub.UserId, true) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if c.Request.Body != nil {
		_ = common.DecodeJsonBody(c.Request.Body, &req)
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > 200 {
		common.ApiErrorT(c, "Enter a reason between 1 and 200 characters.")
		return
	}
	notice, err := model.AdminInvalidateUserSubscription(subId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := map[string]any{
		"target_user_id":       sub.UserId,
		"user_subscription_id": subId,
		"plan_id":              sub.PlanId,
	}
	if reason != "" {
		params["reason"] = reason
	}
	recordManageAuditFor(c, sub.UserId, "coding_plan.subscription_invalidate", params)
	subscriptionChangeSuccess(c, notice)
}
