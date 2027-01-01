package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type turnstileStubTransport struct {
	handler func(req *http.Request) (*http.Response, error)
}

func (t turnstileStubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.handler(req)
}

func setupTurnstileGuardTest(t *testing.T, cfResponseJSON string, cfStatus int) (*atomic.Int32, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())

	prevEnabled, prevSecret := common.TurnstileCheckEnabled, common.TurnstileSecretKey
	prevServerAddr := system_setting.ServerAddress
	prevClientTransport := turnstileClient.Transport

	common.TurnstileCheckEnabled = true
	common.TurnstileSecretKey = "0x4AAAAAAABfakeProductionSecretKey123456" // looks like real secret (not test secret)
	system_setting.ServerAddress = "https://apiduo.cn"

	calls := &atomic.Int32{}
	turnstileClient.Transport = turnstileStubTransport{handler: func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		require.Equal(t, "challenges.cloudflare.com", req.URL.Host)
		require.NoError(t, req.ParseForm())
		return &http.Response{
			StatusCode: cfStatus,
			Body:       io.NopCloser(strings.NewReader(cfResponseJSON)),
			Header:     make(http.Header),
		}, nil
	}}

	return calls, func() {
		common.TurnstileCheckEnabled, common.TurnstileSecretKey = prevEnabled, prevSecret
		system_setting.ServerAddress = prevServerAddr
		turnstileClient.Transport = prevClientTransport
	}
}

func runTurnstileRequest(method, path string, headers map[string]string, body string) *httptest.ResponseRecorder {
	router := gin.New()
	router.Use(I18n())
	router.GET("/api/verification", TurnstileCheck(), func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"reached": true}) })
	router.POST("/api/user/login", TurnstileCheck(), func(c *gin.Context) {
		// Verify downstream handler still sees the JSON body intact (with turnstile removed).
		raw, _ := io.ReadAll(c.Request.Body)
		c.JSON(http.StatusOK, gin.H{"reached": true, "remaining_body": string(raw)})
	})
	w := httptest.NewRecorder()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	router.ServeHTTP(w, req)
	return w
}

func TestP0dTurnstileRejectsCrossSiteTokenReplay(t *testing.T) {
	// Token minted on attacker-owned domain using same CF account (hostname=evil.example.com).
	calls, cleanup := setupTurnstileGuardTest(t, `{"success":true,"hostname":"evil.example.com","action":""}`, http.StatusOK)
	defer cleanup()

	// 1. Sent via Header X-Turnstile-Token: Cloudflare returns success:true but hostname=evil.example.com -> REJECTED!
	w := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "cross-site-token", "Host": "apiduo.cn"}, `{"username":"victim","password":"pw"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Turnstile verification failed")
	assert.NotContains(t, w.Body.String(), `"reached":true`)
	assert.Equal(t, int32(1), calls.Load(), "cross-site token must reach siteverify (cannot pre-judge) and be rejected on hostname")

	// 2. Sent via legacy query: also rejected on hostname mismatch.
	w2 := runTurnstileRequest(http.MethodGet, "/api/verification?turnstile=cross-site-token&email=a%40b.com",
		map[string]string{"Host": "apiduo.cn"}, "")
	assert.Contains(t, w2.Body.String(), "Turnstile verification failed")
	assert.NotContains(t, w2.Body.String(), `"reached":true`)

	// 3. Attacker tries spoofing X-Forwarded-Host header to evil.example.com — our hostname check
	//    ALSO requires exact match with allowed set, and if X-Forwarded-Host is evil.example.com
	//    the token hostname matches X-Forwarded-Host, so tighten: X-Forwarded-Host is NOT authoritative.
	//    Verify behavior explicitly:
	w3 := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "cross-site-token", "Host": "apiduo.cn", "X-Forwarded-Host": "evil.example.com"},
		`{"username":"victim"}`)
	assert.NotContains(t, w3.Body.String(), `"reached":true`, "spoofed X-Forwarded-Host must never authorize cross-site Turnstile token")
}

func TestP0dTurnstileAllowsMatchingHostnameViaHeaderBodyAndQuery(t *testing.T) {
	_, cleanup := setupTurnstileGuardTest(t, `{"success":true,"hostname":"apiduo.cn"}`, http.StatusOK)
	defer cleanup()

	// 1. Header transport (preferred).
	w1 := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "valid-token", "Host": "apiduo.cn"},
		`{"username":"bob","password":"secretpw"}`)
	assert.Contains(t, w1.Body.String(), `"reached":true`)
	assert.NotContains(t, w1.Body.String(), "secretpw Turnstile")
	// Ensure Turnstile token did not leak into JSON body downstream either:
	assert.NotContains(t, w1.Body.String(), "valid-token")

	// 2. JSON body field "turnstile".
	w2 := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"Host": "apiduo.cn"},
		`{"username":"bob","password":"pw2","turnstile":"body-token"}`)
	assert.Contains(t, w2.Body.String(), `"reached":true`)
	assert.NotContains(t, w2.Body.String(), "body-token")

}

func TestP0dTurnstileSubdomainTokenRequiresExplicitAllowlist(t *testing.T) {
	// Token minted on sub.apiduo.cn (hostname=sub.apiduo.cn), replayed against main site
	// while forging Host: sub.apiduo.cn — must be rejected when only ServerAddress=apiduo.cn is trusted.
	_, cleanup := setupTurnstileGuardTest(t, `{"success":true,"hostname":"sub.apiduo.cn"}`, http.StatusOK)
	defer cleanup()

	wSub := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "tok", "Host": "sub.apiduo.cn"}, `{"username":"x"}`)
	assert.NotContains(t, wSub.Body.String(), `"reached":true`, "token minted on sub.apiduo.cn must be rejected without explicit allowlist")

	// With explicit APIDUO_TURNSTILE_ALLOWED_HOSTNAMES=sub.apiduo.cn, legitimate multi-domain use works.
	t.Setenv("APIDUO_TURNSTILE_ALLOWED_HOSTNAMES", "sub.apiduo.cn")
	wExtra := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "tok-extra", "Host": "sub.apiduo.cn"}, `{"username":"x"}`)
	assert.Contains(t, wExtra.Body.String(), `"reached":true`)
}

func TestP0dTurnstileStrictServerAddressBindingPreventsSpoofedHostHeader(t *testing.T) {
	// Direct-HTTP attacker can forge Host header to match evil.example.com even if hitting origin IP.
	// Therefore when ServerAddress is configured, hostname MUST match ServerAddress (or X-Forwarded-Host
	// validated behind trusted proxy), NEVER the attacker-controlled Host header alone.
	_, cleanup := setupTurnstileGuardTest(t, `{"success":true,"hostname":"evil.example.com"}`, http.StatusOK)
	defer cleanup()

	w := runTurnstileRequest(http.MethodPost, "/api/user/login",
		map[string]string{"X-Turnstile-Token": "cross-site-token", "Host": "evil.example.com"},
		`{"username":"victim"}`)
	assert.NotContains(t, w.Body.String(), `"reached":true`,
		"attacker-controlled Host header alone must NOT authorize cross-site Turnstile token")
}

func TestP0dTurnstileQueryTokenStrippedBeforeDownstream(t *testing.T) {
	_, cleanup := setupTurnstileGuardTest(t, `{"success":true,"hostname":"apiduo.cn"}`, http.StatusOK)
	defer cleanup()

	w := runTurnstileRequest(http.MethodGet, "/api/verification?turnstile=query-token-999&email=u%40x.com",
		map[string]string{"Host": "apiduo.cn"}, "")
	require.Contains(t, w.Body.String(), `"reached":true`)
	assert.NotContains(t, w.Body.String(), "query-token-999")
}
