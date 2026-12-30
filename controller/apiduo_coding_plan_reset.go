package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func init() {
	// 审计英文兜底模板在自有文件 init() 登记，避免在上游 controller/audit.go 增加标记块。
	auditContentTemplates["coding_plan.reset_apply"] = "Reset the rolling windows for Coding Plan subscription ${user_subscription_id} of user ${target_user_id} (generation ${generation})"
	auditContentTemplates["coding_plan.reset_grant"] = "Granted ${count} window reset credit(s) to Coding Plan subscription ${user_subscription_id} of user ${target_user_id}"
}

type adminResetCodingPlanRequest struct {
	GrantIfEmpty common.RawMessage `json:"grant_if_empty"`
	Reason       string            `json:"reason"`
}

// AdminResetCodingPlanSubscription 管理员代客消耗一次窗口重置卡，清空该订阅短窗/长窗已用占用。
//
// 与 AdminGrantCodingPlanResets（发卡）对称，走完整 model.ApplyCodingPlanReset（gate hold +
// 代际递增 + 清窗 Lua + pending 收尾），不重置月总额度、不回退账单。grant_if_empty=true 时若订阅
// 剩余卡数为 0 则先自动赠送 1 次再消耗（granted 字段标记本次是否补发过卡）。支持空请求体。
func AdminResetCodingPlanSubscription(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid subscription ID"), gin.H{"code": "invalid_subscription_id"})
		return
	}
	var req adminResetCodingPlanRequest
	if c.Request.Body != nil {
		if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil && !errors.Is(err, io.EOF) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid parameters"), gin.H{"code": "invalid_reset_request"})
			return
		}
	}
	grantIfEmpty := false
	if req.GrantIfEmpty != nil {
		switch string(req.GrantIfEmpty) {
		case "true":
			grantIfEmpty = true
		case "false":
		default:
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid parameters"), gin.H{"code": "invalid_reset_request"})
			return
		}
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > 200 {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter a reason between 1 and 200 characters."), gin.H{"code": "invalid_reset_request"})
		return
	}

	var sub model.UserSubscription
	if err := model.DB.First(&sub, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			codingPlanTokenError(c, adminResetGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable"))
		} else {
			codingPlanTokenError(c, err)
		}
		return
	}
	if !sub.CodingEnabled {
		codingPlanTokenError(c, adminResetGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable"))
		return
	}
	if sub.Status != "active" || sub.EndTime <= model.GetDBTimestamp() {
		codingPlanTokenError(c, adminResetGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription is not active"))
		return
	}
	// 非 Root 操作者不能对同级或更高 role 的目标用户执行清窗/补卡。
	if !canManageTargetRole(c.GetInt("role"), userRoleByID(sub.UserId)) {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}
	if sub.CodingResetPending {
		codingPlanTokenError(c, adminResetGateError(codingplan.CodeGateUnavailable, "A window reset is pending processing."))
		return
	}

	updated, granted, err := model.AdminApplyCodingPlanReset(id, grantIfEmpty)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	if granted {
		// 原子补发 1 次卡同时记录发卡审计，保持卡数变化可追溯。
		recordManageAudit(c, "coding_plan.reset_grant", map[string]any{
			"target_user_id":       updated.UserId,
			"user_subscription_id": updated.Id,
			"count":                1,
			"via":                  "admin_reset_grant_if_empty",
		})
	}

	recordManageAudit(c, "coding_plan.reset_apply", map[string]any{
		"target_user_id":       updated.UserId,
		"user_subscription_id": updated.Id,
		"granted":              granted,
		"generation":           updated.CodingWindowGeneration,
		"reset_total":          updated.CodingResetTotal,
		"reset_used":           updated.CodingResetUsed,
		"reset_remaining":      updated.CodingResetRemaining(),
		"reason":               reason,
	})
	common.ApiSuccess(c, gin.H{
		"subscription":      buildCodingPlanCurrentViews(c.Request.Context(), []model.UserSubscription{*updated})[0],
		"granted":           granted,
		"reset_total":       updated.CodingResetTotal,
		"reset_used":        updated.CodingResetUsed,
		"reset_remaining":   updated.CodingResetRemaining(),
		"window_generation": updated.CodingWindowGeneration,
	})
}

func adminResetGateError(code, message string) *model.CodingPlanGateError {
	semantics, _ := codingplan.ErrorSemanticsOf(code)
	return &model.CodingPlanGateError{
		Code:       code,
		Message:    message,
		Status:     semantics.Status,
		Retryable:  semantics.Retryable,
		RetryAfter: semantics.RetryAfterSeconds,
	}
}

// userRoleByID 读取目标用户角色；用户不存在时返回 RoleRootUser 触发拒绝（fail-closed）。
func userRoleByID(uid int) int {
	var u model.User
	if uid <= 0 || model.DB.Select("id", "role").First(&u, uid).Error != nil {
		return common.RoleRootUser
	}
	return u.Role
}
