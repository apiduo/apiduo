package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContactAdminPATScopeEnforcementWithRealTokens(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	gin.SetMode(gin.TestMode)
	wasMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = wasMaster })
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))

	rootUser := createMiddlewarePATUser(t, "contact-pat-root", "contact-root-legacy")
	require.NoError(t, model.DB.Model(rootUser).Update("role", common.RoleRootUser).Error)
	readOnlyPAT, _ := createMiddlewareScopedToken(t, rootUser.Id, time.Now().Unix()+3600, "contact:read")
	writePAT, _ := createMiddlewareScopedToken(t, rootUser.Id, time.Now().Unix()+3600, "contact:write")

	// 非 Root（Admin）持有 contact:write PAT：RootAuth 也必须拒绝（因为 contact 属于全站对外承诺）
	adminUser := createMiddlewarePATUser(t, "contact-pat-admin", "contact-admin-legacy")
	require.NoError(t, model.DB.Model(adminUser).Update("role", common.RoleAdminUser).Error)
	// 直接改库给 admin 挂 contact:write 测试 RootAuth 角色兜底（即便绕过签发校验挂上了 scope 也进不来）
	// 用 model 直接建一条带 contact:write 的 admin PAT（绕过签发校验，测试 RootAuth 角色兜底）
	adminWriteRaw := "contact-admin-write-raw-0123456789"
	require.NoError(t, model.DB.Create(&model.UserAccessToken{
		UserId: adminUser.Id, Name: "admin-forged", TokenHash: model.AccessTokenFingerprint(adminWriteRaw),
		TokenHint: model.AccessTokenHint(adminWriteRaw), ExpiresAt: time.Now().Unix() + 3600,
		AuthVersion: adminUser.AuthVersion, Scopes: `["contact:write"]`,
	}).Error)

	okHandler := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
	r := gin.New()
	r.GET("/api/apiduo/admin/contact-setting", RootAuth(), okHandler)
	r.PUT("/api/apiduo/admin/contact-setting/draft", RootAuth(), okHandler)
	r.POST("/api/apiduo/admin/contact-setting/publish", RootAuth(), okHandler)
	r.GET("/api/apiduo/contact", okHandler) // 公开接口无 RootAuth

	// contact:read 可以读
	assert.Equal(t, http.StatusOK, doPATReq(r, http.MethodGet, "/api/apiduo/admin/contact-setting", readOnlyPAT).Code)
	// contact:read 写草稿 → 403（scope 不够）
	assert.Equal(t, http.StatusForbidden, doPATReq(r, http.MethodPut, "/api/apiduo/admin/contact-setting/draft", readOnlyPAT).Code)
	// contact:write 写草稿与发布 → 200
	assert.Equal(t, http.StatusOK, doPATReq(r, http.MethodPut, "/api/apiduo/admin/contact-setting/draft", writePAT).Code)
	assert.Equal(t, http.StatusOK, doPATReq(r, http.MethodPost, "/api/apiduo/admin/contact-setting/publish", writePAT).Code)
	// 非 Root 用户持有的 PAT 调管理接口 → 401/403（非 RootAuth）
	code := doPATReq(r, http.MethodGet, "/api/apiduo/admin/contact-setting", "contact-admin-legacy").Code
	assert.True(t, code == http.StatusForbidden || code == http.StatusUnauthorized, "non-root must be denied, got %d", code)
}

func doPATReq(r *gin.Engine, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}
