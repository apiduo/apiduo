package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentSMSConfigGuideSchemaAndOptimisticConcurrency(t *testing.T) {
	setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-pepper-for-agent-sms-endpoints")
	service.InvalidateAuthCredentialsCache()
	t.Cleanup(func() { service.InvalidateAuthCredentialsCache() })

	operator, adminIdent := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Log{}, &model.UserAccessToken{}))
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	_ = model.PublishUserAuthCache(operator.Id)

	// Check PAT rules declared for all 5 agent routes:
	for _, k := range []string{
		"GET /api/apiduo/admin/auth/sms-config/guide",
		"GET /api/apiduo/admin/auth/sms-config/schema",
		"GET /api/apiduo/admin/auth/sms-config",
		"POST /api/apiduo/admin/auth/sms-config/preview",
		"PUT /api/apiduo/admin/auth/sms-config",
	} {
		rule, ok := middleware.AccessTokenRouteRule(k)
		require.True(t, ok, "PAT rule missing for %s", k)
		assert.Equal(t, "scope", rule.Kind())
	}

	gin.SetMode(gin.TestMode)
	e := gin.New()
	g := e.Group("/api/apiduo/admin/auth/sms-config", middleware.AdminAuth())
	g.GET("/guide", ApiduoAgentGetSMSConfigGuide)
	g.GET("/schema", ApiduoAgentGetSMSConfigSchema)
	g.GET("", ApiduoAgentGetSMSConfig)
	g.POST("/preview", ApiduoAgentPreviewSMSConfig)
	g.PUT("", ApiduoAgentUpdateSMSConfig)

	doReq := func(method, path, body string, ident model.AuthSessionIdentity, role int) *httptest.ResponseRecorder {
		return adminUserRequest(method, path, body, "", ident, role, nil, func(c *gin.Context) {
			switch path {
			case "/api/apiduo/admin/auth/sms-config/guide":
				ApiduoAgentGetSMSConfigGuide(c)
			case "/api/apiduo/admin/auth/sms-config/schema":
				ApiduoAgentGetSMSConfigSchema(c)
			case "/api/apiduo/admin/auth/sms-config":
				if method == http.MethodGet {
					ApiduoAgentGetSMSConfig(c)
				} else {
					ApiduoAgentUpdateSMSConfig(c)
				}
			default:
				ApiduoAgentPreviewSMSConfig(c)
			}
		})
	}
	_ = bytes.NewReader
	_ = doReq

	call := func(method, path, body string) *httptest.ResponseRecorder {
		// Wrap handler directly through adminUserRequest context
		h := gin.HandlerFunc(nil)
		switch {
		case path == "/api/apiduo/admin/auth/sms-config/guide":
			h = ApiduoAgentGetSMSConfigGuide
		case path == "/api/apiduo/admin/auth/sms-config/schema":
			h = ApiduoAgentGetSMSConfigSchema
		case method == http.MethodGet:
			h = ApiduoAgentGetSMSConfig
		case method == http.MethodPost:
			h = ApiduoAgentPreviewSMSConfig
		default:
			h = ApiduoAgentUpdateSMSConfig
		}
		return adminUserRequest(method, path, body, "", adminIdent, common.RoleRootUser, nil, h)
	}

	// 1) Guide & Schema return success=true
	recG := call(http.MethodGet, "/api/apiduo/admin/auth/sms-config/guide", "")
	assert.Equal(t, http.StatusOK, recG.Code)
	assert.Contains(t, recG.Body.String(), "expected_revision")
	recS := call(http.MethodGet, "/api/apiduo/admin/auth/sms-config/schema", "")
	assert.Equal(t, http.StatusOK, recS.Code)

	// 2) Dry-run preview never mutates DB
	beforeRev := currentCredentialRevision()
	recP := call(http.MethodPost, "/api/apiduo/admin/auth/sms-config/preview", `{"sms_provider":"volc","volc":{"access_key_id":"AKLTdry","volc_extra":"x"}}`)
	_ = recP
	recP = call(http.MethodPost, "/api/apiduo/admin/auth/sms-config/preview", `{"sms_provider":"volc","volc":{"access_key_id":"AKLTdry"}}`)
	assert.Equal(t, http.StatusOK, recP.Code, recP.Body.String())
	assert.Contains(t, recP.Body.String(), `"dry_run":true`)
	assert.Equal(t, beforeRev, currentCredentialRevision(), "preview must NOT change revision in DB")

	// 3) PUT with wrong expected_revision returns 409 conflict
	recConflict := call(http.MethodPut, "/api/apiduo/admin/auth/sms-config", `{"expected_revision":999999,"sms_provider":"volc"}`)
	assert.Equal(t, http.StatusConflict, recConflict.Code, recConflict.Body.String())
	assert.Contains(t, recConflict.Body.String(), "revision_conflict")

	// 4) PUT with correct expected_revision persists Volc credentials and bumps revision:
	body := map[string]any{
		"expected_revision": currentCredentialRevision(),
		"sms_provider":      "volc",
		"volc": map[string]any{
			"access_key_id":     "AKLTagent001",
			"access_key_secret": "agent-volc-secret",
			"sms_account":       "agent-acc",
			"sign_name":         "AgentSign",
			"template_id":       "ST_agent_1",
		},
	}
	bb, _ := json.Marshal(body)
	recPut := call(http.MethodPut, "/api/apiduo/admin/auth/sms-config", string(bb))
	require.Equal(t, http.StatusOK, recPut.Code, recPut.Body.String())
	assert.Contains(t, recPut.Body.String(), `"applied":true`)
	service.InvalidateAuthCredentialsCache()
	res := service.ResolveAuthCredentials()
	assert.Equal(t, service.SMSProviderVolc, res.SMSProvider)
	assert.True(t, res.VolcReady)
	// Response must NOT leak plaintext secret:
	assert.NotContains(t, recPut.Body.String(), "agent-volc-secret")
}
