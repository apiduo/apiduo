package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminCodingPlanConcurrencyErrors(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	sub := createCodingTestSubscription(t, 42, 2)
	id := strconv.Itoa(sub.Id)
	expired := createCodingTestSubscription(t, 42, 2)
	require.NoError(t, model.DB.Model(&expired).Update("status", "cancelled").Error)
	const invalid = "coding_concurrency_limit_invalid"
	const expected = "coding_concurrency_expected_required"
	const valid = `{"coding_concurrency_limit":7,"expected_concurrency_limit":4,"reason":"capacity"}`
	for _, tc := range []struct {
		id, body, code string
	}{
		{"abc", valid, "invalid_subscription_id"},
		{"0", valid, "invalid_subscription_id"},
		{"99999", valid, "coding_subscription_missing"},
		{strconv.Itoa(expired.Id), valid, "coding_subscription_expired"},
		{id, valid + "{}", invalid},
		{id, `{"expected_concurrency_limit":4,"reason":"x"}`, invalid},
		{id, `{"coding_concurrency_limit":7,"reason":"x"}`, expected},
		{id, `{"coding_concurrency_limit":7,"expected_concurrency_limit":4}`, invalid},
		{id, strings.Replace(valid, "capacity", "   ", 1), invalid},
		{id, strings.Replace(valid, "capacity", strings.Repeat("界", 201), 1), invalid},
		{id, strings.Replace(valid, "7", "0", 1), invalid},
		{id, strings.Replace(valid, "7", "-1", 1), invalid},
		{id, strings.Replace(valid, "7", "1001", 1), invalid},
		{id, strings.Replace(valid, "7", "7.0", 1), invalid},
		{id, strings.Replace(valid, "7", "1.5", 1), invalid},
		{id, strings.Replace(valid, "7", `"7"`, 1), invalid},
		{id, strings.Replace(valid, "7", "null", 1), invalid},
		{id, strings.Replace(valid, "4", "null", 1), expected},
		{id, strings.Replace(valid, "4", "-1", 1), expected},
		{id, strings.Replace(valid, "4", "4.5", 1), expected},
		{id, strings.Replace(valid, "4", `"4"`, 1), expected},
		{id, strings.Replace(valid, "4", "0", 1), "coding_concurrency_conflict"},
	} {
		resp := accessTokenRequest(engine, http.MethodPatch, "/subscriptions/"+tc.id+"/concurrency", "", "", tc.body)
		require.Equal(t, http.StatusOK, resp.Code)
		env := decodeCodingPlanEnvelope(t, resp)
		assert.False(t, env.Success, tc.body)
		assert.Equal(t, tc.code, env.Code, tc.body)
		assert.NotEmpty(t, env.Message)
		if tc.code == "coding_concurrency_conflict" {
			var fields struct {
				Current int `json:"current_concurrency_limit"`
			}
			require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &fields))
			assert.Equal(t, 4, fields.Current)
		}
	}
	var stored model.UserSubscription
	require.NoError(t, model.DB.First(&stored, sub.Id).Error)
	assert.Equal(t, sub, stored)
	var count int64
	require.NoError(t, model.DB.Model(&model.AuditLog{}).Where("action = ?", "coding_plan.subscription_concurrency_update").Count(&count).Error)
	assert.Zero(t, count)
}

func TestAdminCodingPlanConcurrencyPermissionsAndAudit(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}))
	user := model.User{Username: "subscriber", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "sub"}
	require.NoError(t, model.DB.Create(&user).Error)
	sub := createCodingTestSubscription(t, user.Id, 2)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).UpdateColumn("coding_concurrency_limit", 9).Error)
	_, ordinary := createAccessTokenTestSession(t, user.Id, "ordinary-browser")
	_, browser := createAccessTokenTestSession(t, admin.Id, "admin-browser")
	read, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
	write, _ := createScopedAccessToken(t, admin.Id, 0, "billing:write")
	engine := gin.New()
	const base = "/api/apiduo/admin/coding/subscriptions/"
	engine.PATCH(base+":id/concurrency", middleware.DisableCache(), middleware.AdminAuth(), AdminUpdateCodingPlanConcurrency)
	path := base + strconv.Itoa(sub.Id) + "/concurrency"
	reason := strings.Repeat("界", 200)
	body := `{"coding_concurrency_limit":6,"expected_concurrency_limit":9,"reason":"  ` + reason + `  ","user_id":999,"previous_concurrency_limit":77}`
	for _, tc := range []struct{ credential, code string }{
		{ordinary, "AUTH_INSUFFICIENT_PRIVILEGE"},
		{read, "ACCESS_TOKEN_SCOPE_DENIED"},
	} {
		resp := accessTokenRequest(engine, http.MethodPatch, path, tc.credential, "", body)
		require.Equal(t, http.StatusForbidden, resp.Code)
		assert.Equal(t, tc.code, decodeCodingPlanEnvelope(t, resp).Code)
	}
	resp := accessTokenRequest(engine, http.MethodPatch, path, write, "", body)
	require.Equal(t, http.StatusOK, resp.Code)
	env := decodeCodingPlanEnvelope(t, resp)
	require.True(t, env.Success, env.Message)
	const response = `{
 "user_subscription_id":%d, "user_id":%d, "plan_id":1,
 "previous_concurrency_limit":%d, "coding_concurrency_limit":6, "changed":%t
 }`
	assert.JSONEq(t, fmt.Sprintf(response, sub.Id, user.Id, 9, true), string(env.Data))
	var entry model.AuditLog
	require.NoError(t, model.DB.Where("action = ?", "coding_plan.subscription_concurrency_update").First(&entry).Error)
	assert.Equal(t, admin.Id, entry.UserId)
	assert.Contains(t, entry.Content, "Coding Plan subscription "+strconv.Itoa(sub.Id))
	require.NotNil(t, entry.Other.Op)
	params, err := common.Marshal(entry.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{
 "target_user_id":%d, "user_subscription_id":%d, "plan_id":1, "reason":%q,
 "changed":{"coding_concurrency_limit":{"before":9,"after":6}}
 }`, user.Id, sub.Id, reason), string(params))

	resp = accessTokenRequest(engine, http.MethodPatch, path, browser, "", strings.Replace(body, ":9,", ":6,", 1))
	env = decodeCodingPlanEnvelope(t, resp)
	require.True(t, env.Success, env.Message)
	assert.JSONEq(t, fmt.Sprintf(response, sub.Id, user.Id, 6, false), string(env.Data))
	var events []model.AuditLog
	require.NoError(t, model.DB.Where("action = ?", entry.Action).Order("id").Find(&events).Error)
	require.Len(t, events, 2)
	require.NotNil(t, events[1].Other.Op)
	noChange, err := common.Marshal(events[1].Other.Op.Params["changed"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"coding_concurrency_limit":{"before":6,"after":6}}`, string(noChange))
}

func TestAdminCodingPlanTeamEnableScopeAndAudit(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}, &model.AuditOutbox{}, &model.CodingPlanSeat{}, &model.CodingPlanToken{}))
	sub := createCodingTestSubscription(t, 42, 2)
	token, _, err := model.CreateCodingPlanToken(42, sub.Id, 0, "legacy", 0, nil)
	require.NoError(t, err)
	read, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
	write, _ := createScopedAccessToken(t, admin.Id, 0, "billing:write")
	engine := gin.New()
	const base = "/api/apiduo/admin/coding/subscriptions/"
	engine.POST(base+":id/team/enable", middleware.DisableCache(), middleware.AdminAuth(), AdminEnableCodingPlanTeam)
	path := base + strconv.Itoa(sub.Id) + "/team/enable"
	const body = `{"coding_team_seats":3,"coding_seat_token_limit":2,"coding_seat_concurrency_limit":1,"coding_token_limit":6,"reason":"  capacity  "}`
	resp := accessTokenRequest(engine, http.MethodPost, path, read, "", body)
	require.Equal(t, http.StatusForbidden, resp.Code)
	assert.Equal(t, "ACCESS_TOKEN_SCOPE_DENIED", decodeCodingPlanEnvelope(t, resp).Code)
	for _, invalid := range []string{
		strings.Replace(body, "capacity", "   ", 1), strings.Replace(body, "capacity", strings.Repeat("字", 201), 1),
		strings.Replace(body, ":3", ":1", 1), strings.Replace(body, ":3", ":101", 1), strings.Replace(body, ":6", ":0", 1), strings.Replace(body, ":6", ":1", 1), strings.Replace(body, ":2", ":7", 1), strings.Replace(body, ":1,", ":5,", 1),
	} {
		env := decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodPost, path, write, "", invalid))
		require.False(t, env.Success, invalid)
		assert.Empty(t, env.Data)
	}
	env := decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodPost, path, write, "", body))
	require.True(t, env.Success, env.Message)
	var legacy model.CodingPlanSeat
	require.NoError(t, model.DB.Where("user_subscription_id = ?", sub.Id).First(&legacy).Error)
	assert.Equal(t, model.LegacyCodingSeatName, legacy.Name)
	assert.JSONEq(t, fmt.Sprintf(`{"user_subscription_id":%d,"coding_team_seats":3,"coding_seat_token_limit":2,"coding_seat_concurrency_limit":1,"coding_token_limit":6,"legacy_seat_id":%d,"bound_tokens":1}`, sub.Id, legacy.Id), string(env.Data))
	require.NoError(t, model.DB.First(token, token.Id).Error)
	assert.Equal(t, legacy.Id, token.SeatId)
	env = decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodPost, path, write, "", body))
	require.False(t, env.Success)
	assert.Contains(t, env.Message, "already enabled")
	var entries []model.AuditLog
	require.NoError(t, model.DB.Where("action = ?", "coding_plan.team_enable").Find(&entries).Error)
	require.Len(t, entries, 1)
	assert.Equal(t, admin.Id, entries[0].UserId)
	require.NotNil(t, entries[0].Other.Op)
	params := entries[0].Other.Op.Params
	reason, err := common.Marshal(params["reason"])
	require.NoError(t, err)
	assert.JSONEq(t, `"capacity"`, string(reason))
	data, err := common.Marshal(params["changed"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"coding_team_seats":{"before":0,"after":3},"coding_seat_token_limit":{"before":0,"after":2},"coding_seat_concurrency_limit":{"before":0,"after":1},"coding_token_limit":{"before":2,"after":6}}`, string(data))
}

func TestCodingPlanAuditOutboxRecovery(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	db := model.DB
	logDB := model.LOG_DB
	require.NoError(t, logDB.AutoMigrate(&model.AuditLog{}))
	sub := createCodingTestSubscription(t, 42, 4)
	model.LOG_DB = nil
	defer func() { model.LOG_DB = logDB }()
	engine.POST("/coding-plan/subscriptions/:id/team/enable", func(c *gin.Context) {
		c.Set("id", 7)
		c.Set("role", common.RoleAdminUser)
		AdminEnableCodingPlanTeam(c)
	})
	route := "/coding-plan/subscriptions/" + strconv.Itoa(sub.Id) + "/team/enable"
	body := map[string]any{"coding_team_seats": 2, "coding_seat_token_limit": 2, "reason": "capacity"}
	enable := func() codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "POST", route, body))
	}
	require.NoError(t, db.Exec("CREATE TRIGGER fail_audit BEFORE INSERT ON audit_outbox BEGIN SELECT RAISE(ABORT,'private SQL text'); END").Error)
	env := enable()
	require.False(t, env.Success)
	assert.NotContains(t, env.Message, "private SQL")
	require.NoError(t, db.Exec("DROP TRIGGER fail_audit").Error)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.CodingTeamSeats)
	env = enable()
	require.True(t, env.Success, env.Message)
	assert.False(t, enable().Success)
	var pending []model.AuditOutbox
	require.NoError(t, db.Find(&pending).Error)
	require.Len(t, pending, 1)
	assert.Zero(t, pending[0].DeliveredAt)
	seat, err := model.CreateCodingPlanSeat(42, sub.Id, model.CodingPlanSeatCreate{Name: "ops", Kind: "project"})
	require.NoError(t, err)
	assert.False(t, seat.UsageAvailable)
	tok, key, err := model.CreateCodingPlanToken(42, sub.Id, seat.Id, "editor", 0, nil)
	require.NoError(t, err)
	_, err = model.ArchiveCodingPlanSeat(42, sub.Id, seat.Id)
	require.NoError(t, err)
	list, err := model.ListCodingPlanSeats(42, sub.Id)
	require.NoError(t, err)
	assert.False(t, list.UsageAvailable)
	for _, v := range list.Seats {
		assert.False(t, v.UsageAvailable)
	}
	model.LOG_DB = logDB
	require.NoError(t, model.FlushAuditOutbox())
	require.NoError(t, db.Model(&model.AuditOutbox{}).Where("id = ?", pending[0].Id).Update("delivered_at", 0).Error)
	require.NoError(t, model.FlushAuditOutbox())
	var audits []model.AuditLog
	require.NoError(t, logDB.Where("action LIKE ?", "coding_plan.%").Order("id").Find(&audits).Error)
	require.Len(t, audits, 3)
	byAction := map[string]model.AuditLog{}
	for _, entry := range audits {
		byAction[entry.Action] = entry
	}
	assert.Equal(t, pending[0].EventId, byAction["coding_plan.team_enable"].EventId)
	require.Contains(t, byAction, "coding_plan.seat_archive")
	raw, err := common.Marshal(byAction["coding_plan.seat_archive"].Other.Op)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"revoked_tokens":1`)
	assert.NotContains(t, string(raw), key)
	assert.NotContains(t, string(raw), tok.TokenHash)
}

func TestAdminCodingPlanLedgerReconcile(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.CodingPlanUsageEvent{}, &model.CodingPlanSeatUsage{}, &model.CodingPlanReservation{}, &model.CodingPlanSeat{}))
	user := model.User{Username: "reader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "reader"}
	require.NoError(t, db.Create(&user).Error)
	sub := createCodingTestSubscription(t, user.Id, 2)
	_, ordinary := createAccessTokenTestSession(t, user.Id, "reader")
	read, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
	other, _ := createScopedAccessToken(t, admin.Id, 0, "wallet:read")
	engine := gin.New()
	const base = "/api/apiduo/admin/coding/subscriptions/"
	engine.GET(base+":id/ledger/reconcile", middleware.AdminAuth(), AdminGetCodingPlanLedgerReconcile)
	path := base + strconv.Itoa(sub.Id) + "/ledger/reconcile"
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {ordinary, 403}, {other, 403}} {
		resp := accessTokenRequest(engine, http.MethodGet, path, tc.token, "", "")
		assert.Equal(t, tc.status, resp.Code)
	}
	for _, used := range []int{0, 13} {
		require.NoError(t, db.Model(&sub).Update("amount_used", used).Error)
		env := decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodGet, path, read, "", ""))
		require.True(t, env.Success, env.Message)
		var data map[string]any
		require.NoError(t, common.Unmarshal(env.Data, &data))
		assert.Equal(t, float64(sub.Id), data["subscription_id"])
		assert.Equal(t, used == 0, data["ok"])
		assert.Equal(t, []any{}, data["seats"])
		if used == 0 {
			assert.Equal(t, []any{}, data["issues"])
		} else {
			assert.Contains(t, string(env.Data), "13")
			assert.NotEmpty(t, data["issues"])
		}
	}
	env := decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodGet, base+"bad/ledger/reconcile", read, "", ""))
	assert.False(t, env.Success)
	assert.Equal(t, "Invalid subscription ID", env.Message)
	require.NoError(t, db.Model(&sub).Update("coding_team_seats", 2).Error)
	engine.DELETE("/subscriptions/:id", AdminDeleteUserSubscription)
	resp := accessTokenRequest(engine, http.MethodDelete, "/subscriptions/"+strconv.Itoa(sub.Id), "", "", "")
	var body map[string]any
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &body))
	assert.Equal(t, false, body["success"])
	assert.Equal(t, "Team subscriptions cannot be deleted; cancel the subscription instead", body["message_key"])
}
