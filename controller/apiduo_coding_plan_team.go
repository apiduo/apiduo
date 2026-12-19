package controller

import (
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

func AdminEnableCodingPlanTeam(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	var req struct {
		TeamSeats            int    `json:"coding_team_seats"`
		SeatTokenLimit       int    `json:"coding_seat_token_limit"`
		SeatConcurrencyLimit int    `json:"coding_seat_concurrency_limit"`
		TokenLimit           int    `json:"coding_token_limit"`
		Reason               string `json:"reason"`
	}
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		codingTeamInvalid(c, "Invalid parameters")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > 200 {
		codingTeamInvalid(c, "Enter a reason between 1 and 200 characters.")
		return
	}
	change, err := codingPlanAudit(c, reason).EnableCodingPlanTeamTx(id, req.TeamSeats, req.SeatTokenLimit, req.TokenLimit, req.SeatConcurrencyLimit)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	finishCodingPlanAudit(c)
	common.ApiSuccess(c, change)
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
