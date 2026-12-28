package middleware

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 声明表是 fail-closed 的：没登记的路由，任何 scoped token 都会被
// 403 ACCESS_TOKEN_ROUTE_UNDECLARED 挡掉，而且只有运行时才暴露 ——
// 轨迹详情 2026-11-11 上线时就漏了这一步，生产 root PAT 调
// /api/apiduo/trace/detail/:trace_id 直接 403。
//
// 四个入口都必须是 log:read：抽屉展示的是日志行那条请求的 prompt/answer，
// 与 /api/log/ 同权限域；降级成 accessTokenAnyRule 等于让任何 token 都能
// 读别人的正文，这里钉住不许漂移。
func TestTraceRoutesDeclareScopes(t *testing.T) {
	cases := map[string]string{
		"GET /api/apiduo/trace/config":                "log:read",
		"GET /api/apiduo/trace/detail/:trace_id":      "log:read",
		"GET /api/apiduo/trace/detail/:trace_id/meta": "log:read",
		"GET /api/apiduo/trace/detail/:trace_id/io":   "log:read",
	}

	for key, want := range cases {
		rule, declared := AccessTokenRouteRule(key)
		assert.True(t, declared, "%s must declare an access token rule", key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, want, rule.Scope(), key)
	}
}

func TestTraceRoutesDeclareScopesEnforcedByAdminAuth(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	admin := createMiddlewarePATUser(t, "trace-admin", "trace-test-placeholder")
	require.NoError(t, model.DB.Model(admin).Update("role", common.RoleAdminUser).Error)
	logs, _ := createMiddlewareScopedToken(t, admin.Id, 0, "log:read")
	profile, _ := createMiddlewareScopedToken(t, admin.Id, 0, "profile:read")
	engine := gin.New()
	for _, suffix := range []string{"/meta", "/io"} {
		engine.GET("/api/apiduo/trace/detail/:trace_id"+suffix, AdminAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
		path := "/api/apiduo/trace/detail/6c65e85975171df231e8bcc957efae7d" + suffix
		assert.Equal(t, http.StatusNoContent, middlewareBearerRequest(engine, path, logs).Code, path)
		denied := middlewareBearerRequest(engine, path, profile)
		assert.Equal(t, http.StatusForbidden, denied.Code, path)
		assert.Contains(t, denied.Body.String(), "ACCESS_TOKEN_SCOPE_DENIED", path)
	}
}
