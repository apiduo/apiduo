package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminSubscriptionGuardsAndListRoleFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{},
		&model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.GrowthUserBoard{}, &model.AuditLog{},
	))

	rootUser := model.User{Username: "adm-root", Password: "x12345678", Role: common.RoleRootUser, Status: 1, AffCode: "sg-root"}
	adminPeer := model.User{Username: "adm-peer", Password: "x12345678", Role: common.RoleAdminUser, Status: 1, AffCode: "sg-peer"}
	adminTarget := model.User{Username: "adm-target", Password: "x12345678", Role: common.RoleAdminUser, Status: 1, AffCode: "sg-tgt"}
	normalUser := model.User{Username: "adm-user", Password: "x12345678", Role: common.RoleCommonUser, Status: 1, AffCode: "sg-user"}
	for _, u := range []*model.User{&rootUser, &adminPeer, &adminTarget, &normalUser} {
		require.NoError(t, db.Create(u).Error)
	}
	subNormal := model.UserSubscription{UserId: normalUser.Id, PlanId: 1, Status: "active", EndTime: common.GetTimestamp() + 3600, CodingEnabled: true}
	subAdminTarget := model.UserSubscription{UserId: adminTarget.Id, PlanId: 1, Status: "active", EndTime: common.GetTimestamp() + 3600, CodingEnabled: true}
	require.NoError(t, db.Create(&subNormal).Error)
	require.NoError(t, db.Create(&subAdminTarget).Error)

	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", adminPeer.Id); c.Set("role", common.RoleAdminUser); c.Next() })
	r.GET("/api/user/domains/list", AdminListUsersWithDomains)
	r.POST("/api/apiduo/admin/coding/subscriptions/:id/resets", AdminGuardSubscriptionOwnerRole(), AdminGrantCodingPlanResets)
	r.PATCH("/api/apiduo/admin/coding/subscriptions/:id/concurrency", AdminGuardSubscriptionOwnerRole(), AdminUpdateCodingPlanConcurrency)
	r.POST("/api/apiduo/admin/coding/users/:id/subscriptions", AdminGrantUserCodingPlan)
	r.POST("/api/apiduo/admin/coding/subscriptions/:id/cancel", AdminInvalidateUserCodingSubscription)

	// 1) 非 Root（role=10）列表只包含 role < 10 的用户，不泄露 Root 或同级 Admin 账号
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list", nil))
	require.Contains(t, w.Body.String(), normalUser.Username)
	assert.NotContains(t, w.Body.String(), rootUser.Username)
	assert.NotContains(t, w.Body.String(), adminTarget.Username)
	assert.NotContains(t, w.Body.String(), adminPeer.Username)

	// 2) 发卡 /resets 与调并发 /concurrency 挂路由守卫后，非 Root 不能给同级 adminTarget 发卡或调并发
	for _, reqCase := range []struct {
		method, path, body string
	}{
		{http.MethodPost, fmt.Sprintf("/api/apiduo/admin/coding/subscriptions/%d/resets", subAdminTarget.Id), `{"count":1}`},
		{http.MethodPatch, fmt.Sprintf("/api/apiduo/admin/coding/subscriptions/%d/concurrency", subAdminTarget.Id), `{"coding_concurrency_limit":4,"expected_concurrency_limit":0,"reason":"test"}`},
		{http.MethodPost, fmt.Sprintf("/api/apiduo/admin/coding/subscriptions/%d/cancel", subAdminTarget.Id), `{}`},
	} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(reqCase.method, reqCase.path, bytes.NewBufferString(reqCase.body)))
		assert.Contains(t, w.Body.String(), `"success":false`, reqCase.path)
	}

	// 对普通用户（role=1）不再被权限守卫拦截（不会返回 "No permission" 越权文案）
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/apiduo/admin/coding/subscriptions/%d/cancel", subNormal.Id), bytes.NewBufferString("{}")))
	assert.NotContains(t, w.Body.String(), "No permission")

	// 3) 非 Root 给自己/同级/Root 开通套餐均被拦截
	for _, targetID := range []int{rootUser.Id, adminTarget.Id, adminPeer.Id} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/apiduo/admin/coding/users/%d/subscriptions", targetID), bytes.NewBufferString(`{"plan_id":1}`)))
		assert.Contains(t, w.Body.String(), `"success":false`)
		assert.Contains(t, w.Body.String(), "No permission")
	}

	// 4) 新增接口 PAT scope 规则已声明且为 billing:write
	for _, key := range []string{
		"POST /api/apiduo/admin/coding/users/:id/subscriptions",
		"POST /api/apiduo/admin/coding/subscriptions/:id/cancel",
	} {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind())
		assert.Equal(t, "billing:write", rule.Scope())
	}

	// 5) 参数校验错误走 message_key（7 语可翻译）而非裸字符串
	dr := gin.New()
	dr.POST("/api/user/domains/:domain/user/:uid/actions/:action", AdminExecuteUserDomainAction)
	w = httptest.NewRecorder()
	dr.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/user/domains/wallet/user/1/actions/hack", bytes.NewBufferString(`{}`)))
	var resp struct {
		MessageKey string `json:"message_key"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "Unsupported action for this business domain", resp.MessageKey)
}
