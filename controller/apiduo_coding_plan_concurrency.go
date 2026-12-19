package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func AdminUpdateCodingPlanConcurrency(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid ID"), gin.H{"code": "invalid_subscription_id"})
		return
	}
	var req struct {
		Limit    common.RawMessage `json:"coding_concurrency_limit"`
		Expected common.RawMessage `json:"expected_concurrency_limit"`
		Reason   string            `json:"reason"`
	}
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid parameters"), gin.H{"code": "coding_concurrency_limit_invalid"})
		return
	}
	// Parse the JSON literals directly so strings, fractions and null cannot become integers.
	limit, err := strconv.Atoi(string(req.Limit))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter an integer from 1 to 1000."), gin.H{"code": "coding_concurrency_limit_invalid"})
		return
	}
	expected, err := strconv.Atoi(string(req.Expected))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Provide the previous concurrency limit as a non-negative integer."), gin.H{"code": "coding_concurrency_expected_required"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > 200 {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter a reason between 1 and 200 characters."), gin.H{"code": "coding_concurrency_limit_invalid"})
		return
	}
	change, err := model.UpdateCodingPlanConcurrency(id, expected, limit)
	if err != nil {
		var gateErr *model.CodingPlanGateError
		if !errors.As(err, &gateErr) {
			codingPlanTokenError(c, err)
			return
		}
		fields := gin.H{"code": gateErr.Code}
		if gateErr.Code == model.CodingConcurrencyConflict {
			fields["current_concurrency_limit"] = change.CodingConcurrencyLimit
		}
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(gateErr.Message), fields)
		return
	}
	recordManageAudit(c, "coding_plan.subscription_concurrency_update", map[string]any{
		"target_user_id":       change.UserID,
		"user_subscription_id": change.UserSubscriptionID,
		"plan_id":              change.PlanID,
		"reason":               reason,
		"changed":              gin.H{"coding_concurrency_limit": gin.H{"before": change.PreviousConcurrencyLimit, "after": change.CodingConcurrencyLimit}},
	})
	common.ApiSuccess(c, change)
}
