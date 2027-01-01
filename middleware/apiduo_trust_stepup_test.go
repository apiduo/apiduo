package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTrustStepUpTestEnv(t *testing.T) (*gorm.DB, model.AuthSessionIdentity, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	prevSession := common.SessionSecret
	prevPwLogin := common.PasswordLoginEnabled
	prevEncrypt := common.PasswordLoginEncryptionEnabled

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(common.GetUUID(), "-", "")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.UserAccessToken{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))
	model.DB = db
	model.EnsureUserIdentityHardDeleteHook(db)

	common.RedisEnabled = false
	common.RDB = nil
	common.CryptoSecret = "trust-stepup-test-crypto"
	common.SessionSecret = "trust-stepup-test-session-secret-32bytes!"
	common.PasswordLoginEnabled = true
	common.PasswordLoginEncryptionEnabled = false

	hashedPw, err := common.Password2Hash("CorrectHorseBatteryStaple9!")
	require.NoError(t, err)
	u := &model.User{
		Username:    "root_trust_test",
		Password:    hashedPw,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "trst1",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(u).Error)

	sid := "trustsess_" + strings.ReplaceAll(common.GetUUID(), "-", "")[:16]
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.UserSession{
		SID:             sid,
		UserID:          u.Id,
		Version:         1,
		UserAuthVersion: u.AuthVersion,
		Status:          "active",
		RefreshHash:     strings.Repeat("a", 64),
		LoginMethod:     "password",
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
		CreatedAt:       now,
	}).Error)

	identity := model.AuthSessionIdentity{UserID: u.Id, SessionID: sid, UserAuthVersion: u.AuthVersion, SessionVersion: 1}
	jwtTok, _, err := service.IssueAccessToken(service.AuthIdentity(identity))
	require.NoError(t, err)

	require.NoError(t, db.Create(&model.Option{Key: "ServerAddress", Value: "https://apiduo.cn"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "SMTPPort", Value: "465"}).Error)

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		common.SessionSecret = prevSession
		common.PasswordLoginEnabled = prevPwLogin
		common.PasswordLoginEncryptionEnabled = prevEncrypt
		if prevRDB != nil {
			_ = prevRDB.Close()
		}
	})

	return db, identity, jwtTok
}

func newTrustStepUpRouter(downstreamCode int, downstreamBody string) *gin.Engine {
	r := gin.New()
	h := func(c *gin.Context) {
		_, _ = io.Copy(io.Discard, c.Request.Body)
		c.Data(downstreamCode, "application/json", []byte(downstreamBody))
	}
	r.PUT("/api/option/", SecurityIngressGuard(), h)
	r.PUT("/api/option/batch", SecurityIngressGuard(), h)
	r.POST("/api/custom-oauth-provider", SecurityIngressGuard(), h)
	r.PUT("/api/custom-oauth-provider/:id", SecurityIngressGuard(), h)
	r.DELETE("/api/custom-oauth-provider/:id", SecurityIngressGuard(), h)
	r.GET("/api/custom-oauth-provider/", SecurityIngressGuard(), h)
	r.GET("/api/custom-oauth-provider/:id", SecurityIngressGuard(), h)
	r.POST("/api/custom-oauth-provider/discovery", SecurityIngressGuard(), h)
	return r
}

func doTrustStepUpHTTP(r http.Handler, method, path string, body any, authHeader, stepToken string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if stepToken != "" {
		req.Header.Set("X-Trust-StepUp-Token", stepToken)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func extractStepUpContext(t *testing.T, body string) service.TrustStepUpContext {
	t.Helper()
	var resp struct {
		Code    string                     `json:"code"`
		Context service.TrustStepUpContext `json:"context"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &resp))
	assert.Equal(t, service.TrustStepUpRequiredCode, resp.Code)
	return resp.Context
}

func TestP0fTrustStepUpBlocksAnchorsAllowsNormalOptionsAndPATRules(t *testing.T) {
	db, identity, jwtTok := setupTrustStepUpTestEnv(t)
	router := newTrustStepUpRouter(http.StatusOK, `{"success":true,"message":""}`)

	// 1. Ordinary business option without step-up token -> passes to downstream.
	w1 := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ChannelDisableThreshold", "value": "5"}, "Bearer "+jwtTok, "")
	require.Equal(t, http.StatusOK, w1.Code, "body=%s", w1.Body.String())

	// 2. Setting trust anchor to its EXISTING value (no real change) -> passes without token.
	wNoChange := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://apiduo.cn"}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusOK, wNoChange.Code, "unchanged trust anchor should not force step-up")

	// 2b. Masked secret field with "" while DB has non-empty secret -> treated as unchanged (keep existing).
	require.NoError(t, db.Exec("INSERT INTO options (`key`, value) VALUES ('SMTPToken', 'existing-smtp-secret-token')").Error)
	wEmptySecret := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "SMTPToken", "value": ""}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusOK, wEmptySecret.Code, "empty secret field on settings save must be treated as keep-existing")

	// 3. Changing trust anchor WITHOUT token -> 403 TRUST_STEPUP_REQUIRED with context.
	wBlocked := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://evil.example.com"}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusForbidden, wBlocked.Code)
	ctx := extractStepUpContext(t, wBlocked.Body.String())
	assert.Equal(t, "options", ctx.Kind)
	assert.Contains(t, ctx.Summary, "ServerAddress")

	// 4. PAT with option:write scope from Root user -> 403 TRUST_STEPUP_PAT_FORBIDDEN on trust anchor,
	//    but 200 on ordinary business options (preserves Agent automation).
	patRaw := model.AccessTokenPrefix + strings.Repeat("z", 40)
	var u model.User
	require.NoError(t, db.First(&u, identity.UserID).Error)
	tokenHash := model.AccessTokenFingerprint(patRaw)
	require.NoError(t, db.Create(&model.UserAccessToken{
		UserId:      u.Id,
		Name:        "pat_trust_test",
		TokenHash:   tokenHash,
		TokenHint:   "123456",
		Scopes:      `["option:write"]`,
		ExpiresAt:   common.GetTimestamp() + 3600,
		CreatedAt:   common.GetTimestamp(),
		AuthVersion: u.AuthVersion,
	}).Error)

	wPatNormal := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ChannelDisableThreshold", "value": "3"}, "Bearer "+patRaw, "")
	assert.Equal(t, http.StatusOK, wPatNormal.Code, "PAT option:write must still manage normal options")

	wPatAnchor := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://evil.example.com"}, "Bearer "+patRaw, "")
	assert.Equal(t, http.StatusForbidden, wPatAnchor.Code)
	assert.Contains(t, wPatAnchor.Body.String(), service.TrustStepUpPATForbidden)
}

func TestP0fTrustStepUpLifecycleSingleUseContextBoundAndFailureRelease(t *testing.T) {
	_, identity, jwtTok := setupTrustStepUpTestEnv(t)
	var hitCount int
	router := gin.New()
	router.PUT("/api/option/", SecurityIngressGuard(), func(c *gin.Context) {
		hitCount++
		var req struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		_ = common.DecodeJson(c.Request.Body, &req)
		// Simulate business validation rejecting one specific port value:
		if req.Value == "99999" {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "Invalid port"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
	})
	// Helper to mint token directly via service (browser identity).
	mintDirect := func(ctxInfo *service.TrustStepUpContext) string {
		tok, _, err := service.VerifyAndIssueTrustStepUp(identity, ctxInfo, "password", "CorrectHorseBatteryStaple9!", "", "", "")
		require.NoError(t, err)
		return tok
	}

	// 1. Obtain context from 403 challenge.
	wCh := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://new-domain.example"}, "Bearer "+jwtTok, "")
	ctxInfo := extractStepUpContext(t, wCh.Body.String())

	// 2. Wrong password cannot mint token.
	_, _, errBad := service.VerifyAndIssueTrustStepUp(identity, &ctxInfo, "password", "WrongPassword!", "", "", "")
	require.ErrorIs(t, errBad, service.ErrTrustStepUpInvalid)

	// 3. Valid token works ONCE for the exact change, second replay is rejected.
	tok1 := mintDirect(&ctxInfo)
	wOK := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://new-domain.example"}, "Bearer "+jwtTok, tok1)
	assert.Equal(t, http.StatusOK, wOK.Code)
	assert.Contains(t, wOK.Body.String(), `"success":true`)
	assert.Equal(t, 1, hitCount, "downstream handler must execute exactly once")

	wReplay := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://new-domain.example"}, "Bearer "+jwtTok, tok1)
	assert.Equal(t, http.StatusForbidden, wReplay.Code, "replayed step-up token must be rejected")
	assert.Equal(t, 1, hitCount)

	// 4. Context binding: valid token for X cannot be used to change to Y.
	wChY := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://other.example"}, "Bearer "+jwtTok, "")
	ctxY := extractStepUpContext(t, wChY.Body.String())
	tokXForY := mintDirect(&ctxInfo)
	wMismatch := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://other.example"}, "Bearer "+jwtTok, tokXForY)
	assert.Equal(t, http.StatusForbidden, wMismatch.Code)
	_ = ctxY

	// 5. Business validation failure releases reservation (token not permanently burned).
	wChBad := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "SMTPPort", "value": "99999"}, "Bearer "+jwtTok, "")
	ctxBad := extractStepUpContext(t, wChBad.Body.String())
	tokBad := mintDirect(&ctxBad)
	wFail := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "SMTPPort", "value": "99999"}, "Bearer "+jwtTok, tokBad)
	assert.Contains(t, wFail.Body.String(), `"success":false`)

	// Verify that the failed request did NOT permanently consume tokBad (can retry exact payload once):
	wRetryExact := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "SMTPPort", "value": "99999"}, "Bearer "+jwtTok, tokBad)
	assert.NotContains(t, wRetryExact.Body.String(), "Verification was already used", "failed downstream attempt must release token reservation")

	// 6. Session binding: token minted by session A rejected by different session identity.
	otherIdent := identity
	otherIdent.SessionID = "another_session_id"
	require.Error(t, service.ValidateTrustStepUpToken(tok1, otherIdent, &ctxInfo))
}

func TestP0fBatchAndCustomOAuthRoutesProtected(t *testing.T) {
	_, _, jwtTok := setupTrustStepUpTestEnv(t)
	router := newTrustStepUpRouter(http.StatusOK, `{"success":true}`)

	// Batch with ONLY ordinary options -> 200 without token.
	wBatchNormal := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/batch", map[string]any{
		"options": map[string]any{"ChannelDisableThreshold": 5, "RetryTimes": 2},
	}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusOK, wBatchNormal.Code)

	// Batch mixing ordinary + SMTP trust anchor -> 403 TRUST_STEPUP_REQUIRED.
	wBatchAnchor := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/batch", map[string]any{
		"options": map[string]any{"ChannelDisableThreshold": 5, "SMTPToken": "new-secret-smtp-token"},
	}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusForbidden, wBatchAnchor.Code)
	assert.Contains(t, wBatchAnchor.Body.String(), service.TrustStepUpRequiredCode)

	// Custom OAuth create / update / delete -> 403; discovery & GET list unaffected.
	for _, tc := range [][2]string{
		{http.MethodPost, "/api/custom-oauth-provider"},
		{http.MethodPut, "/api/custom-oauth-provider/1"},
		{http.MethodDelete, "/api/custom-oauth-provider/1"},
	} {
		w := doTrustStepUpHTTP(router, tc[0], tc[1], map[string]any{"slug": "evil-idp", "user_info_endpoint": "http://169.254.169.254/"}, "Bearer "+jwtTok, "")
		assert.Equal(t, http.StatusForbidden, w.Code, "%s %s must be protected", tc[0], tc[1])
	}

	wDisc := doTrustStepUpHTTP(router, http.MethodPost, "/api/custom-oauth-provider/discovery", map[string]any{"issuer_url": "https://accounts.google.com"}, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusOK, wDisc.Code)
	wList := doTrustStepUpHTTP(router, http.MethodGet, "/api/custom-oauth-provider/", nil, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusOK, wList.Code)
}

func TestP0fAnonymousAndCustomOAuthReadRequestsNotMisclassified(t *testing.T) {
	_, _, jwtTok := setupTrustStepUpTestEnv(t)
	router := newTrustStepUpRouter(http.StatusForbidden, `{"success":false,"code":"AUTH_INSUFFICIENT_PRIVILEGE"}`)

	// Anonymous request on trust-anchor route must hit downstream RootAuth rejection, not trust-anchor 403.
	wAnon := doTrustStepUpHTTP(router, http.MethodPut, "/api/option/", map[string]any{"key": "ServerAddress", "value": "https://evil.example"}, "", "")
	assert.Equal(t, http.StatusForbidden, wAnon.Code)
	assert.Contains(t, wAnon.Body.String(), "AUTH_INSUFFICIENT_PRIVILEGE")

	// Custom OAuth GET from Root session is a read -> not intercepted.
	wGet := doTrustStepUpHTTP(router, http.MethodGet, "/api/custom-oauth-provider/1", nil, "Bearer "+jwtTok, "")
	assert.Equal(t, http.StatusForbidden, wGet.Code)
}
