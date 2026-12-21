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
)

func codingTeamInvalid(c *gin.Context, message string) {
	common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(message), gin.H{"code": codingplan.CodeTeamSeatInvalidRequest})
}

func codingPlanSubscriptionID(c *gin.Context) int {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Coding Plan subscription not found")
		return 0
	}
	return id
}

func UserListCodingPlanSeats(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	list, err := model.ListCodingPlanSeats(c.GetInt("id"), id)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, list)
}

func UserCreateCodingPlanSeat(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	var req model.CodingPlanSeatCreate
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		codingTeamInvalid(c, "Invalid Coding Plan seat request")
		return
	}
	seat, err := codingPlanAudit(c, "").CreateSeat(c.GetInt("id"), id, req)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	finishCodingPlanAudit(c)
	common.ApiSuccess(c, seat)
}

func codingPlanSeatIDs(c *gin.Context) (int, int) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return 0, 0
	}
	seatID, err := strconv.Atoi(c.Param("seatId"))
	if err != nil || seatID <= 0 {
		codingTeamInvalid(c, "Invalid Coding Plan seat request")
		return 0, 0
	}
	return id, seatID
}

func UserUpdateCodingPlanSeat(c *gin.Context) {
	id, seatID := codingPlanSeatIDs(c)
	if id == 0 {
		return
	}
	var req model.CodingPlanSeatPatch
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		codingTeamInvalid(c, "Invalid Coding Plan seat request")
		return
	}
	seat, err := codingPlanAudit(c, "").ChangeSeat(c.GetInt("id"), id, seatID, "", &req)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	finishCodingPlanAudit(c)
	common.ApiSuccess(c, seat)
}

func codingPlanSeatAction(c *gin.Context, status string) {
	id, seatID := codingPlanSeatIDs(c)
	if id == 0 {
		return
	}
	seat, err := codingPlanAudit(c, "").ChangeSeat(c.GetInt("id"), id, seatID, status, nil)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	finishCodingPlanAudit(c)
	common.ApiSuccess(c, seat)
}

func UserSuspendCodingPlanSeat(c *gin.Context) { codingPlanSeatAction(c, model.CodingSeatSuspended) }
func UserResumeCodingPlanSeat(c *gin.Context)  { codingPlanSeatAction(c, model.CodingSeatActive) }
func UserArchiveCodingPlanSeat(c *gin.Context) { codingPlanSeatAction(c, model.CodingSeatArchived) }

func AdminRebuildCodingPlanGate(c *gin.Context) {
	// 此路由只由操作意图产生审计，拒绝、重放和待核实请求不能另写兜底事件。
	markAuditLogged(c)
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid subscription ID")
		return
	}
	var req struct {
		Reason      string            `json:"reason"`
		OperationID common.RawMessage `json:"operation_id"`
	}
	if c.Request.Body != nil {
		if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil && !errors.Is(err, io.EOF) {
			codingTeamInvalid(c, "Invalid parameters")
			return
		}
	}
	if utf8.RuneCountInString(req.Reason) > 200 {
		codingTeamInvalid(c, "Enter a reason between 1 and 200 characters.")
		return
	}
	var operationID string
	if req.OperationID != nil && (common.GetJsonType(req.OperationID) != "string" || common.Unmarshal(req.OperationID, &operationID) != nil) {
		codingTeamInvalid(c, "Invalid parameters")
		return
	}
	operationID, eventID, err := codingPlanAudit(c, strings.TrimSpace(req.Reason)).RebuildCodingPlanGateWithOperation(c.Request.Context(), id, operationID)
	if eventID != "" {
		c.Set(codingAuditEventKey, eventID)
		finishCodingPlanAudit(c)
	}
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"subscription_id": id, "rebuilt": true, "operation_id": operationID})
}

const codingAuditEventKey = "coding_plan_audit_event"

func codingPlanAudit(c *gin.Context, reason string) model.CodingPlanAudit {
	actor := auditOperatorInfo(c)
	return func(action string, params map[string]any) model.AuditLog {
		if reason != "" {
			params["reason"] = reason
		}
		entry := model.BuildOperationAuditLog(actor.AdminID, actor.AdminRole, auditContentEN(action, params), c.ClientIP(), action, params, actor, nil)
		entry.Username = actor.AdminUsername
		entry = model.PrepareAuditLog(c, entry)
		c.Set(codingAuditEventKey, entry.EventId)
		return entry
	}
}

func finishCodingPlanAudit(c *gin.Context) {
	if id := c.GetString(codingAuditEventKey); id != "" {
		markAuditLogged(c)
		model.TriggerAuditDelivery(id)
	}
}

func AdminGetCodingPlanLedgerReconcile(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid subscription ID")
		return
	}
	report, err := model.BuildCodingPlanLedgerReport(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, report)
}

func AdminListCodingPlanUncertain(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	cursor, err := strconv.Atoi(c.DefaultQuery("cursor", "0"))
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil || limitErr != nil || cursor < 0 || limit < 1 || limit > 100 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	page, err := model.ListCodingPlanUncertainReservations(id, cursor, limit)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, page)
}

func AdminResolveCodingPlanUncertain(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	var req struct {
		Actual   common.RawMessage `json:"actual_quota"`
		Expected common.RawMessage `json:"expected_revision"`
		Reason   string            `json:"reason"`
		Evidence string            `json:"evidence"`
	}
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	actual, err := strconv.ParseInt(string(req.Actual), 10, 64)
	expected, revisionErr := strconv.Atoi(string(req.Expected))
	if err != nil || revisionErr != nil || actual < 0 || actual > common.MaxQuota || expected < 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	result, err := codingPlanAudit(c, "").ResolveUncertainCodingPlanReservation(id, c.Param("requestId"), actual, expected, req.Reason, req.Evidence)
	if errors.Is(err, model.ErrCodingUncertainConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage(model.ErrCodingUncertainConflict.Error()), gin.H{"code": "coding_uncertain_conflict"})
		return
	}
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	finishCodingPlanAudit(c)
	common.ApiSuccess(c, result)
}
