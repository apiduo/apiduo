package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdminCodingPlanResetRouteRegistered 在真实路由树上验证单数 /reset（代客刷窗）与复数 /resets（发卡）并存且规则一致。
func TestAdminCodingPlanResetRouteRegistered(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.UserAccessToken{}, &model.AuditLog{}, &model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	require.NoError(t, authz.Init(model.DB))

	rule, ok := middleware.AccessTokenRouteRule("POST /api/apiduo/admin/coding/subscriptions/:id/reset")
	require.True(t, ok)
	assert.Equal(t, "billing:write", rule.Scope())
	grantRule, ok := middleware.AccessTokenRouteRule("POST /api/apiduo/admin/coding/subscriptions/:id/resets")
	require.True(t, ok)
	assert.Equal(t, "billing:write", grantRule.Scope())

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)

	found := false
	for _, route := range engine.Routes() {
		if route.Method == http.MethodPost && route.Path == "/api/apiduo/admin/coding/subscriptions/:id/reset" {
			found = true
		}
	}
	require.True(t, found, "POST /api/apiduo/admin/coding/subscriptions/:id/reset must be registered")

	admin := model.User{Username: "reset-route-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "routeadm"}
	require.NoError(t, model.DB.Create(&admin).Error)
	readPAT := "nap_" + strings.Repeat("r", 43)
	require.NoError(t, model.CreateUserAccessToken(admin.Id, &model.UserAccessToken{
		Name: "read only", TokenHash: model.AccessTokenFingerprint(readPAT), TokenHint: model.AccessTokenHint(readPAT),
		Scopes: `["billing:read"]`,
	}, 10))

	// billing:read PAT 在管理端单数 /reset 被拒绝为 scope_denied（而不是 404 路由未注册）。
	req := httptest.NewRequest(http.MethodPost, "/api/apiduo/admin/coding/subscriptions/123/reset", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+readPAT)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "ACCESS_TOKEN_SCOPE_DENIED")
}
