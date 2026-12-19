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
	seat, err := model.CreateCodingPlanSeat(c.GetInt("id"), id, req)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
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
	seat, err := model.UpdateCodingPlanSeat(c.GetInt("id"), id, seatID, req)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, seat)
}

func codingPlanSeatAction(c *gin.Context, action func(int, int, int) (*model.CodingPlanSeatView, error)) {
	id, seatID := codingPlanSeatIDs(c)
	if id == 0 {
		return
	}
	seat, err := action(c.GetInt("id"), id, seatID)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, seat)
}

func UserSuspendCodingPlanSeat(c *gin.Context) { codingPlanSeatAction(c, model.SuspendCodingPlanSeat) }
func UserResumeCodingPlanSeat(c *gin.Context)  { codingPlanSeatAction(c, model.ResumeCodingPlanSeat) }
func UserArchiveCodingPlanSeat(c *gin.Context) { codingPlanSeatAction(c, model.ArchiveCodingPlanSeat) }

func AdminEnableCodingPlanTeam(c *gin.Context) {
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return
	}
	var req struct {
		TeamSeats      int    `json:"coding_team_seats"`
		SeatTokenLimit int    `json:"coding_seat_token_limit"`
		TokenLimit     int    `json:"coding_token_limit"`
		Reason         string `json:"reason"`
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
	change, err := model.EnableCodingPlanTeamTx(id, req.TeamSeats, req.SeatTokenLimit, req.TokenLimit)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	before := change.Before
	recordManageAudit(c, "coding_plan.team_enable", map[string]any{
		"target_user_id":       before.UserId,
		"user_subscription_id": id,
		"plan_id":              before.PlanId,
		"reason":               reason,
		"legacy_seat_id":       change.LegacySeatId,
		"bound_tokens":         change.BoundTokens,
		"changed": gin.H{
			"coding_team_seats":       gin.H{"before": before.CodingTeamSeats, "after": change.CodingTeamSeats},
			"coding_seat_token_limit": gin.H{"before": before.CodingSeatTokenLimit, "after": change.CodingSeatTokenLimit},
			"coding_token_limit":      gin.H{"before": before.CodingTokenLimit, "after": change.CodingTokenLimit},
		},
	})
	common.ApiSuccess(c, change)
}
