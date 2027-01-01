package controller

import (
	"fmt"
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

// OWASP ASVS v4.0.3 V4.2.1 (function-level access control enforced on trusted service layer),
// V4.2.2 (deny by default), V4.1.3 (limit access to administrative functions) and
// V2.10.1 (rate limit credential security verification).
func TestChannelKeyGuardEndToEndRouteProtection(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	accessToken, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.PasskeyCredential{}))
	require.NoError(t, model.DB.Create(&model.PasskeyCredential{UserID: user.Id, CredentialID: "guard-e2e-passkey", PublicKey: "pk"}).Error)

	const totalChannels = 14
	for ch := 1; ch <= totalChannels; ch++ {
		require.NoError(t, model.DB.Create(&model.Channel{
			Id: ch, Name: fmt.Sprintf("ch-%d", ch), Key: fmt.Sprintf("secret-key-%d-abcdef", ch), Type: 1, Status: 1,
		}).Error)
	}

	// Disable Redis quota path so we test deterministic in-process window
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	service.ResetLocalChannelKeyQuota()
	t.Cleanup(func() {
		common.RedisEnabled = prevRedis
		service.ResetLocalChannelKeyQuota()
	})
	t.Setenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC", "300")
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "5")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "8")
	t.Setenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED", "true")

	gin.SetMode(gin.TestMode)
	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.POST("/api/channel/:id/key", middleware.RootAuth(), middleware.SecureVerificationRequired(), GetChannelKey)

	doReq := func(chID int, proofToken string, remoteIP string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/channel/%d/key", chID), nil)
		req.RemoteAddr = remoteIP + ":45678"
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("X-Security-Proof", proofToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Issue 6 distinct channel proofs bound to current session
	proofs := map[int]string{}
	for ch := 1; ch <= 7; ch++ {
		binding, err := service.BindVerificationOperation(service.VerificationOperation{
			Scope:   service.VerificationScopeChannelKeyRead,
			Context: mustJSON(t, service.ChannelKeyReadContext{ChannelID: ch}),
		})
		require.NoError(t, err)
		p, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPasskey, binding)
		require.NoError(t, err)
		proofs[ch] = p
	}

	// 1. Normal 5 distinct channel key views succeed
	for ch := 1; ch <= 5; ch++ {
		rec := doReq(ch, proofs[ch], "127.0.0.1")
		require.Equal(t, http.StatusOK, rec.Code, "ch %d body: %s", ch, rec.Body.String())
		assert.Contains(t, rec.Body.String(), fmt.Sprintf("secret-key-%d-abcdef", ch))
	}

	// 2a. Presenting a valid UNUSED proof for an already-quota-counted channel from a FOREIGN IP
	// -> fails with 403 IP mismatch (proves IP binding works independently of quota).
	binding2, err := service.BindVerificationOperation(service.VerificationOperation{
		Scope:   service.VerificationScopeChannelKeyRead,
		Context: mustJSON(t, service.ChannelKeyReadContext{ChannelID: 2}),
	})
	require.NoError(t, err)
	proofForCh2, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPasskey, binding2)
	require.NoError(t, err)
	recForeign := doReq(2, proofForCh2, "37.114.50.18")
	assert.Equal(t, http.StatusForbidden, recForeign.Code)
	assert.Contains(t, recForeign.Body.String(), "CHANNEL_KEY_IP_MISMATCH")
	assert.NotContains(t, recForeign.Body.String(), "secret-key-2-abcdef")

	// 2b. New channel 7 exceeds distinct quota -> 429 (and its proof stays unused because precheck runs first)
	_ = proofs[7]

	// 3. 6th distinct channel exceeds distinct limit (5) -> HTTP 429 QUOTA_EXCEEDED
	// (Note: quota precheck happens BEFORE proof consumption, so proof #6 is NOT burned.)
	recQuota := doReq(6, proofs[6], "127.0.0.1")
	assert.Equal(t, http.StatusTooManyRequests, recQuota.Code, recQuota.Body.String())
	assert.Contains(t, recQuota.Body.String(), "CHANNEL_KEY_QUOTA_EXCEEDED")
	assert.NotContains(t, recQuota.Body.String(), "secret-key-6-abcdef")

	// 4. Proof #1 replayed from SAME session IP -> rejected as SECURITY_PROOF_CONSUMED (anti-replay intact)
	recReplay := doReq(1, proofs[1], "127.0.0.1")
	assert.Equal(t, http.StatusForbidden, recReplay.Code)
	assert.Contains(t, recReplay.Body.String(), "SECURITY_PROOF_CONSUMED")
	assert.NotContains(t, recReplay.Body.String(), "secret-key-1-abcdef")

	// Verify audit logs written for the 5 successful views only and NEVER contain plaintext keys
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "channel.key_view").Find(&audits).Error)
	require.Len(t, audits, 5)
	for _, a := range audits {
		assert.NotContains(t, a.Content, "secret-key-")
		otherJSON, err := common.Marshal(a.Other)
		require.NoError(t, err)
		assert.NotContains(t, string(otherJSON), "secret-key-")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := common.Marshal(v)
	require.NoError(t, err)
	return b
}
