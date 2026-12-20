package router

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanDelegatedScope(t *testing.T) {
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.AuditOutbox{}, &model.CodingPlanSeatUsage{}, &model.UserSubscription{}, &model.Task{}, &model.Midjourney{}, &model.Log{}, &model.CodingPlanUsageEvent{}))
	require.NoError(t, model.SetCodingPlanEnabled(true))
	u := model.User{Username: "scope", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, db.Create(&u).Error)
	sub := model.UserSubscription{UserId: u.Id, CodingEnabled: true, Status: "active", EndTime: common.GetTimestamp() + 3600, CodingTokenLimit: 5, CodingTeamSeats: 2, CodingSeatTokenLimit: 2}
	require.NoError(t, db.Create(&sub).Error)
	keys := map[string]string{}
	personal := sub
	personal.Id, personal.CodingTeamSeats, personal.CodingSeatTokenLimit = 0, 0, 0
	require.NoError(t, db.Create(&personal).Error)
	for _, kind := range []string{"project", "service", "personal"} {
		sid, id := sub.Id, 0
		if kind == "personal" {
			sid = personal.Id
		} else {
			seat, err := model.CreateCodingPlanSeat(u.Id, sid, model.CodingPlanSeatCreate{Name: kind, Kind: kind})
			require.NoError(t, err)
			id = seat.Id
		}
		_, key, err := model.CreateCodingPlanToken(u.Id, sid, id, kind, 0, nil)
		require.NoError(t, err)
		keys[kind] = key
	}
	require.NoError(t, db.Create(&model.Token{Key: "ordinary", UserId: u.Id, Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
	keys["ordinary"] = "sk-ordinary"
	e := gin.New()
	SetApiRouter(e)
	SetDashboardRouter(e)
	SetRelayRouter(e)
	SetTaskRouter(e)
	SetApiduoArkTaskAliasRoutes(e)
	SetTaskPluginProtocolRouter(e)
	e.NoRoute(ApiduoArkAliasDispatcher(e, func(c *gin.Context) { c.JSON(404, gin.H{"code": "plugin_missing"}) }))
	call := func(kind, path string) *httptest.ResponseRecorder {
		method, url, _ := strings.Cut(path, " ")
		r := httptest.NewRequest(method, url, nil)
		r.Header.Set("Authorization", "Bearer "+keys[kind])
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	for _, kind := range []string{"personal", "project", "service"} {
		for _, path := range []string{"POST /mj/submit/imagine", "POST /fast/mj/submit/imagine", "GET /mj/task/x/fetch", "GET /relax/mj/task/x/image-seed", "POST /mj/insight-face/swap", "GET /mj/image/x", "GET /fast/mj/image/x"} {
			w := call(kind, path)
			require.Equal(t, 403, w.Code, path)
			assert.Contains(t, w.Body.String(), "coding_scope_not_allowed", path)
			assert.Contains(t, w.Body.String(), "Midjourney", path)
			method, url, _ := strings.Cut(path, " ")
			r := httptest.NewRequest(method, url, nil)
			r.Header.Set("Authorization", "Bearer midjourney-proxy")
			r.Header.Set("mj-api-secret", "Bearer "+keys[kind])
			w = httptest.NewRecorder()
			e.ServeHTTP(w, r)
			require.Equal(t, 403, w.Code, path)
			assert.Contains(t, w.Body.String(), "coding_scope_not_allowed", path)
		}
	}
	for _, table := range []any{&model.Task{}, &model.Midjourney{}, &model.Log{}, &model.CodingPlanUsageEvent{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	var stored model.User
	require.NoError(t, db.First(&stored, u.Id).Error)
	assert.Equal(t, u.Quota, stored.Quota)
	assert.Zero(t, stored.UsedQuota)
	for _, id := range []int{sub.Id, personal.Id} {
		var current model.UserSubscription
		require.NoError(t, db.First(&current, id).Error)
		assert.Zero(t, current.AmountUsed)
	}
	assert.Contains(t, call("ordinary", "GET /mj/image/x").Body.String(), "midjourney_task_not_found")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest("GET", "/fast/mj/image/x", nil))
	assert.Contains(t, w.Body.String(), "midjourney_task_not_found")
	for _, path := range []string{"GET /v1/files", "POST /v1/files", "GET /v1/files/x", "DELETE /v1/files/x", "GET /v1/files/x/content", "GET /v1/dashboard/billing/subscription", "GET /dashboard/billing/usage", "GET /api/usage/token/", "GET /api/log/token", "GET /mj/task/x/fetch", "POST /mj/task/list-by-condition", "GET /v1/fine-tunes", "GET /v1/realtime"} {
		w := call("project", path)
		assert.Equal(t, 403, w.Code, path)
		assert.Contains(t, w.Body.String(), "coding_scope_not_allowed", path)
	}
	for kind := range keys {
		assert.Equal(t, 200, call(kind, "GET /v1/models").Code, kind)
	}
	// Realtime 在 TokenAuth 层对所有 Coding 令牌子统一 403，个人 Key 也不例外。
	realtime := call("personal", "GET /v1/realtime")
	assert.Equal(t, 403, realtime.Code)
	assert.Contains(t, realtime.Body.String(), "coding_scope_not_allowed")
	project, err := model.GetCodingPlanTokenByHash(model.HashCodingPlanToken(keys["project"]))
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Task{TaskID: "old", Platform: "8001", UserId: u.Id, PrivateData: model.TaskPrivateData{CodingSeatId: project.SeatId, CodingTokenId: project.Id}}).Error)
	for _, path := range []string{"GET /v1/tasks/", "GET /v1/contents/generations/tasks/", "GET /api/v3/contents/generations/tasks/"} {
		w := call("project", path+"old")
		assert.Equal(t, 200, w.Code, w.Body.String())
		other, missing := call("service", path+"old"), call("service", path+"missing")
		assert.Equal(t, 404, other.Code)
		assert.JSONEq(t, missing.Body.String(), other.Body.String())
	}
	for _, path := range []string{"GET /v1/tasks/ID/artifacts", "GET /v1/tasks/ID/artifacts/x/content", "GET /v1/videos/ID/content", "GET /v1/videos/ID"} {
		denied, missing := call("service", strings.Replace(path, "ID", "old", 1)), call("service", strings.Replace(path, "ID", "missing", 1))
		assert.Equal(t, missing.Code, denied.Code, path)
		assert.GreaterOrEqual(t, denied.Code, 400, path)
		assert.JSONEq(t, missing.Body.String(), denied.Body.String(), path)
	}
	require.NoError(t, db.Create(&model.Task{TaskID: "history", UserId: u.Id}).Error)
	assert.Equal(t, 404, call("project", "GET /v1/tasks/history").Code)
	for _, kind := range []string{"ordinary", "personal"} {
		assert.Equal(t, 200, call(kind, "GET /v1/tasks/history").Code)
		assert.NotContains(t, call(kind, "GET /api/usage/token/").Body.String(), "coding_scope_not_allowed")
	}
}
