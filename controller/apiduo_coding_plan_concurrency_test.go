package controller

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

func TestAdminCodingPlanGateRebuild(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			testAdminCodingPlanGateRebuild(t, dialect, dsn)
		})
	}
}

func testAdminCodingPlanGateRebuild(t *testing.T, dialect, dsn string) {
	db := modelManagementDB(t, dialect, dsn)
	common.SetLogDatabaseType(common.MainDatabaseType())
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.CasbinRule{}, &model.AuthzRole{},
		&model.UserSubscription{}, &model.CodingPlanReservation{}, &model.AuditOutbox{}, &model.CodingPlanGateEpoch{}, &model.CodingPlanGateCheck{}, &model.CodingPlanGateRebuildOp{}))
	require.NoError(t, authz.Init(db))
	admin := model.User{Username: "operator", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "operator"}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&model.CodingPlanGateEpoch{Id: 1, Epoch: "1"}).Error)
	sub := createCodingTestSubscription(t, 42, 2)
	user := model.User{Username: "reader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "reader"}
	require.NoError(t, db.Create(&user).Error)
	_, ordinary := createAccessTokenTestSession(t, user.Id, "reader")
	read, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
	write, _ := createScopedAccessToken(t, admin.Id, 0, "billing:write")
	engine := gin.New()
	const base = "/api/apiduo/admin/coding/subscriptions/"
	engine.POST(base+":id/gate/rebuild", middleware.DisableCache(), middleware.AdminAuth(), AdminRebuildCodingPlanGate)
	path := base + strconv.Itoa(sub.Id) + "/gate/rebuild"
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {ordinary, 403}, {read, 403}} {
		resp := accessTokenRequest(engine, http.MethodPost, path, tc.token, "", "")
		assert.Equal(t, tc.status, resp.Code)
		if tc.token == read {
			assert.Equal(t, "ACCESS_TOKEN_SCOPE_DENIED", decodeCodingPlanEnvelope(t, resp).Code)
		}
	}
	useCodingPlanIntegrationRedis(t)
	post := func(path, body string) codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodPost, path, write, "", body))
	}
	assert.Equal(t, "Invalid subscription ID", post(base+"bad/gate/rebuild", "").Message)
	assert.False(t, post(base+"999999/gate/rebuild", "").Success)
	assert.False(t, post(path, "{").Success)
	assert.False(t, post(path, fmt.Sprintf(`{"reason":"%s"}`, strings.Repeat("字", 201))).Success)
	common.RedisEnabled = false
	assert.False(t, post(path, "").Success)
	common.RedisEnabled = true
	for _, body := range []string{`{"operation_id":null}`, `{"operation_id":2}`} {
		assert.Equal(t, "Invalid parameters", post(path, body).Message)
	}
	for _, invalid := range []string{"invalid/id", "two words", strings.Repeat("a", 65), "非法"} {
		env := post(path, fmt.Sprintf(`{"operation_id":%q}`, invalid))
		assert.False(t, env.Success)
		assert.Equal(t, "Invalid parameters", env.Message)
	}
	var count int64
	for _, table := range []any{&model.CodingPlanGateRebuildOp{}, &model.AuditOutbox{}} {
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Zero(t, count, "%T", table)
	}
	require.NoError(t, db.Model(&model.AuditLog{}).Where("category = ?", model.AuditCategoryOperation).Count(&count).Error)
	assert.Zero(t, count)
	for i, body := range []string{`{"reason":"  capacity  ","operation_id":"  Op:1-a.b_c  "}`, `{"operation_id":"Op:1-a.b_c"}`, ""} {
		env := post(path, body)
		require.True(t, env.Success, env.Message)
		var result struct {
			OperationID string `json:"operation_id"`
		}
		require.NoError(t, common.Unmarshal(env.Data, &result))
		if i < 2 {
			assert.Equal(t, "Op:1-a.b_c", result.OperationID)
		} else {
			assert.Regexp(t, "^[a-f0-9]{32}$", result.OperationID)
		}
		assert.JSONEq(t, fmt.Sprintf(`{"subscription_id":%d,"rebuilt":true,"operation_id":%q}`, sub.Id, result.OperationID), string(env.Data))
	}
	require.NoError(t, model.FlushAuditOutbox())
	var entries []model.AuditLog
	require.NoError(t, db.Where("action = ?", "coding_plan.gate_rebuild").Order("id").Find(&entries).Error)
	require.Len(t, entries, 2)
	assert.Equal(t, admin.Id, entries[0].UserId)
	require.NotNil(t, entries[0].Other.Op)
	reason, err := common.Marshal(entries[0].Other.Op.Params["reason"])
	require.NoError(t, err)
	assert.JSONEq(t, `"capacity"`, string(reason))
	assert.Equal(t, fmt.Sprintf("Rebuilt the gate for Coding Plan subscription %d", sub.Id), entries[0].Content)
	assert.True(t, entries[0].Success)
	assert.Equal(t, base+":id/gate/rebuild", entries[0].Route)
	assert.NotEmpty(t, entries[0].RequestId)
	assert.NotEmpty(t, entries[0].Ip)
	var intent model.CodingPlanGateRebuildOp
	require.NoError(t, db.Where("operation_id = ?", "Op:1-a.b_c").First(&intent).Error)
	var snapshot model.AuditLog
	require.NoError(t, common.UnmarshalJsonStr(intent.Payload, &snapshot))
	assert.Equal(t, entries[0].EventId, snapshot.EventId)
	assert.Equal(t, entries[0].RequestId, snapshot.RequestId)
	assert.Equal(t, entries[0].UserAgent, snapshot.UserAgent)
	assert.Equal(t, entries[0].Other.AdminInfo, snapshot.Other.AdminInfo)

	hold := fmt.Sprintf("coding:v1:gate:hold:%d", sub.Id)
	require.NoError(t, common.RDB.Set(t.Context(), hold, "another-owner", 0).Err())
	const busy = `{"operation_id":"busy","reason":"check"}`
	failed := post(path, busy)
	require.False(t, failed.Success)
	require.Equal(t, "Coding Plan gate is unavailable", failed.Message)
	assert.Equal(t, "another-owner", common.RDB.Get(t.Context(), hold).Val())
	require.NoError(t, common.RDB.Del(t.Context(), hold).Err())
	assert.Equal(t, failed, post(path, busy))
	require.NoError(t, model.FlushAuditOutbox())
	require.NoError(t, db.Model(&model.AuditOutbox{}).Where("delivered_at > 0").Count(&count).Error)
	assert.EqualValues(t, 3, count)
	require.NoError(t, db.Model(&model.AuditLog{}).Where("category = ?", model.AuditCategoryOperation).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	var failure model.AuditLog
	require.NoError(t, db.Where("action = ? AND success = ?", entries[0].Action, false).First(&failure).Error)
	assert.Contains(t, failure.Content, "failed")
	require.NotNil(t, failure.Other.Op)
	params, err := common.Marshal(failure.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"operation_id":"busy","reason":"check","user_subscription_id":%d,"outcome":"failed"}`, sub.Id), string(params))

	const hook = "test:fail_rebuild_delivery"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.AuditOutbox); ok {
			tx.AddError(fmt.Errorf("private SQL text"))
		}
	}))
	const uncertain = `{"operation_id":"lost-result"}`
	env := post(path, uncertain)
	require.NoError(t, db.Callback().Create().Remove(hook))
	assert.False(t, env.Success)
	// 合并 rc.53 后数据库错误被上游 protectDatabaseError 包装为 *common.Message
	// 安全文案（details 不外泄），codingPlanTokenError 的 errors.As(*common.Message)
	// 分支原样透传该文案。
	assert.Equal(t, "Database error, please contact the administrator", env.Message)
	assert.NotContains(t, env.Message, "private SQL text")
	assert.Equal(t, "Coding Plan gate rebuild is already in progress", post(path, uncertain).Message)
	n, err := model.ReconcileCodingPlanGateRebuildOpsContext(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	assert.Equal(t, "Coding Plan gate rebuild requires verification", post(path, uncertain).Message)
	require.NoError(t, model.FlushAuditOutbox())
	require.NoError(t, db.Model(&model.AuditLog{}).Where("category = ?", model.AuditCategoryOperation).Count(&count).Error)
	assert.EqualValues(t, 4, count)
}

func TestCodingPlanAuditOutboxRecovery(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	db := model.DB
	logDB := model.LOG_DB
	require.NoError(t, logDB.AutoMigrate(&model.AuditLog{}))
	sub := createCodingTestSubscription(t, 42, 4)
	model.LOG_DB = nil
	defer func() { model.LOG_DB = logDB }()
	require.NoError(t, db.Model(&sub).Update("coding_team_seats", 2).Error)
	create := func() codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, "POST", "/coding-plan/subscriptions/"+strconv.Itoa(sub.Id)+"/seats", 42, gin.H{"name": "dev", "kind": "personal"}))
	}
	require.NoError(t, db.Exec("CREATE TRIGGER fail_audit BEFORE INSERT ON audit_outbox BEGIN SELECT RAISE(ABORT,'private SQL text'); END").Error)
	env := create()
	require.False(t, env.Success)
	assert.NotContains(t, env.Message, "private SQL")
	require.NoError(t, db.Exec("DROP TRIGGER fail_audit").Error)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	var count int64
	require.NoError(t, db.Model(&model.CodingPlanSeat{}).Count(&count).Error)
	assert.Zero(t, count)
	env = create()
	require.True(t, env.Success, env.Message)
	assert.False(t, create().Success)
	var pending []model.AuditOutbox
	require.NoError(t, db.Find(&pending).Error)
	require.Len(t, pending, 1)
	assert.Zero(t, pending[0].DeliveredAt)
	seat, err := model.CreateCodingPlanSeat(42, sub.Id, model.CodingPlanSeatCreate{Name: "ops", Kind: "project"})
	require.NoError(t, err)
	assert.True(t, seat.UsageAvailable)
	tok, key, err := model.CreateCodingPlanToken(42, sub.Id, seat.Id, "editor", 0, nil)
	require.NoError(t, err)
	_, err = model.ArchiveCodingPlanSeat(42, sub.Id, seat.Id)
	require.NoError(t, err)
	list, err := model.ListCodingPlanSeats(42, sub.Id)
	require.NoError(t, err)
	assert.True(t, list.UsageAvailable)
	for _, v := range list.Seats {
		assert.True(t, v.UsageAvailable)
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
	var recovered []model.AuditLog
	require.NoError(t, logDB.Where("event_id = ?", pending[0].EventId).Find(&recovered).Error)
	require.Len(t, recovered, 1)
	assert.Equal(t, "coding_plan.seat_create", recovered[0].Action)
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
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.CodingPlanUsageEvent{}, &model.CodingPlanLedgerBaseline{}, &model.CodingPlanSeatUsage{}, &model.CodingPlanReservation{}, &model.CodingPlanSeat{}))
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
		assert.Equal(t, "ledger_and_projection", data["check_scope"])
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
	assert.Equal(t, "Coding Plan subscriptions cannot be deleted. Cancel the subscription instead", body["message_key"])
}

func TestAdminCodingPlanUncertain(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			db := modelManagementDB(t, dialect, dsn)
			common.SetLogDatabaseType(common.MainDatabaseType())
			require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.CasbinRule{}, &model.AuthzRole{}))
			require.NoError(t, authz.Init(db))
			admin := model.User{Username: "operator", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "operator"}
			require.NoError(t, db.Create(&admin).Error)
			require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.CodingPlanReservation{}, &model.Task{}, &model.SubscriptionPreConsumeRecord{}, &model.CodingPlanUsageEvent{}, &model.AuditOutbox{}, &model.CodingPlanGateCompensation{}))
			sub := createCodingTestSubscription(t, 42, 2)
			user := model.User{Username: "ordinary", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "reader"}
			require.NoError(t, db.Create(&user).Error)
			_, ordinary := createAccessTokenTestSession(t, user.Id, "ordinary")
			_, browser := createAccessTokenTestSession(t, admin.Id, "browser")
			read, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
			write, _ := createScopedAccessToken(t, admin.Id, 0, "billing:write")
			engine := gin.New()
			const base = "/api/apiduo/admin/coding/subscriptions/"
			const endpoint = "/uncertain-reservations"
			group := engine.Group(base, middleware.DisableCache(), middleware.AdminAuth())
			group.GET(":id"+endpoint, AdminListCodingPlanUncertain)
			group.POST(":id"+endpoint+"/:requestId/resolve", AdminResolveCodingPlanUncertain)
			path := base + strconv.Itoa(sub.Id) + endpoint
			resolve := path + "/receipt/resolve"
			body := "{\"actual_quota\":0,\"expected_revision\":1,\"reason\":\"verified\",\"evidence\":\"private receipt\"}"
			for _, tc := range []struct {
				token  string
				status int
			}{{"", 401}, {ordinary, 403}, {read, 403}} {
				assert.Equal(t, tc.status, accessTokenRequest(engine, http.MethodPost, resolve, tc.token, "", body).Code)
				if tc.token != read {
					assert.Equal(t, tc.status, accessTokenRequest(engine, http.MethodGet, path, tc.token, "", "").Code)
				}
			}
			require.NoError(t, db.Create(&model.SubscriptionPreConsumeRecord{RequestId: "receipt", UserSubscriptionId: sub.Id, UserId: 42, PreConsumed: 5, Status: "consumed"}).Error)
			require.NoError(t, db.Create(&model.CodingPlanReservation{RequestId: "receipt", UserSubscriptionId: sub.Id, UserId: 42, ReservedQuota: 5, Revision: 1, ExecutionState: "uncertain", ReservedAt: common.GetTimestamp()}).Error)
			require.NoError(t, db.Model(&sub).Update("amount_used", 5).Error)
			for _, query := range []string{"?limit=101", "?cursor=-1", "?limit=bad", "?limit=0"} {
				assert.False(t, decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodGet, path+query, read, "", "")).Success)
			}
			for _, token := range []string{read, browser} {
				env := decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodGet, path, token, "", ""))
				require.True(t, env.Success, env.Message)
				assert.Contains(t, string(env.Data), "\"request_id\":\"receipt\"")
				assert.NotContains(t, string(env.Data), "private_data")
			}
			for _, bad := range []string{"{}", body + "{}", strings.Replace(body, ":0", ":-1", 1), strings.Replace(body, ":0", ":2147483648", 1), strings.Replace(body, ":0", ":0.5", 1), strings.Replace(body, ":0", ":\"0\"", 1), strings.Replace(body, ":1", ":null", 1), strings.Replace(body, "verified", "  ", 1), strings.Replace(body, "verified", strings.Repeat("界", 201), 1), strings.Replace(body, "private receipt", "", 1), strings.Replace(body, "private receipt", strings.Repeat("界", 501), 1)} {
				res := accessTokenRequest(engine, http.MethodPost, resolve, write, "", bad)
				require.Equal(t, 200, res.Code)
				assert.False(t, decodeCodingPlanEnvelope(t, res).Success)
			}
			useCodingPlanIntegrationRedis(t)
			res := accessTokenRequest(engine, http.MethodPost, resolve, write, "", body)
			env := decodeCodingPlanEnvelope(t, res)
			require.True(t, env.Success, env.Message)
			assert.JSONEq(t, fmt.Sprintf(`{"request_id":"receipt","subscription_id":%d,"reserved_quota":5,"settled_quota":0,"delta":-5,"revision":2}`, sub.Id), string(env.Data))
			res = accessTokenRequest(engine, http.MethodPost, resolve, browser, "", body)
			assert.Equal(t, 409, res.Code)
			assert.Equal(t, "coding_uncertain_conflict", decodeCodingPlanEnvelope(t, res).Code)
			require.NoError(t, model.FlushAuditOutbox())
			var logs []model.AuditLog
			require.NoError(t, db.Where("action = ?", "coding_plan.uncertain_settle").Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, admin.Id, logs[0].UserId)
			assert.Contains(t, logs[0].Content, "Settled uncertain request receipt")
			require.NotNil(t, logs[0].Other.Op)
			params, err := common.Marshal(logs[0].Other.Op.Params)
			require.NoError(t, err)
			assert.Contains(t, string(params), "\"delta\":-5")
			assert.Contains(t, string(params), "\"evidence_length\":15")
			assert.Contains(t, string(params), "\"reason_length\":8")
			assert.NotContains(t, string(params), "private receipt")
			assert.NotContains(t, string(params), write)
		})
	}
}
