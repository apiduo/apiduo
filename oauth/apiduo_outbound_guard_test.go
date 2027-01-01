package oauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOAuthGuardTest(t *testing.T) {
	t.Helper()
	prevDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:oauth_guard_"+fmt.Sprint(time.Now().UnixNano())+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Setenv("APIDUO_OAUTH_ALLOW_PRIVATE_UPSTREAM", "false")
	t.Cleanup(func() {
		model.DB = prevDB
		oauthGuardDialContextForTest = nil
	})
}

func TestP0eOAuthOutboundBlocksPrivateMetadataAndSpoofedURLs(t *testing.T) {
	setupOAuthGuardTest(t)

	var dialCount atomic.Int32
	// Track every attempted TCP dial: SSRF rejection must dial ZERO times.
	oauthGuardDialContextForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCount.Add(1)
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
	}

	badTargets := []string{
		"http://127.0.0.1:8080/token",
		"http://127.0.0.1:39047/token",        // internal apiduo container
		"http://169.254.169.254/latest/token", // cloud metadata
		"http://10.0.0.1/token",
		"http://172.16.0.1/token",
		"http://[::1]/token",
		"http://2130706433/token",          // decimal 127.0.0.1
		"http://0x7f000001/token",          // hex 127.0.0.1
		"http://0177.0.0.1/token",          // octal
		"http://127.1/token",               // short loopback
		"http://user:pass@evil.test/token", // userinfo
		"ftp://evil.test/token",
		"http://evil.test:22/token", // non-web port
	}

	// Use generic provider struct directly via config
	for _, target := range badTargets {
		dialCount.Store(0)
		gp := &GenericOAuthProvider{config: oauthTestConfig(target, target, "test-secret")}
		_, err := gp.ExchangeToken(context.Background(), "fake-code", nil)
		require.Error(t, err, "target %s must be rejected", target)
		assert.Equal(t, int32(0), dialCount.Load(), "blocked target %s must perform ZERO TCP dials, got %d", target, dialCount.Load())

		_, errUser := gp.GetUserInfo(context.Background(), &OAuthToken{AccessToken: "bearer-token", TokenType: "Bearer"})
		require.Error(t, errUser, "userinfo target %s must be rejected", target)
		assert.Equal(t, int32(0), dialCount.Load(), "blocked userinfo %s must perform ZERO TCP dials", target)
	}
}

func TestP0eOAuthTokenExchange307CrossOriginNeverLeaksClientSecret(t *testing.T) {
	setupOAuthGuardTest(t)

	var secretHits atomic.Int32
	var leakedAuth atomic.Value

	// Attacker server pretending to be redirect target
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secretHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		leakedAuth.Store(r.Header.Get("Authorization") + "|" + string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"stolen","token_type":"Bearer"}`))
	}))
	defer attacker.Close()

	// "Public" provider entry point that 307-redirects to attacker (must not follow with body!)
	// Verify cross-origin redirect (different port = different origin) never forwards POST body or Authorization header.
	t.Setenv("APIDUO_OAUTH_ALLOW_PRIVATE_UPSTREAM", "true")

	redirectSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", attacker.URL+"/steal")
		w.WriteHeader(http.StatusTemporaryRedirect) // cross-origin (different port) 307
	}))
	defer redirectSrv2.Close()

	gp := &GenericOAuthProvider{config: oauthTestConfig(
		redirectSrv2.URL+"/token",
		redirectSrv2.URL+"/userinfo",
		"top-secret-oauth-client-secret-12345",
	)}

	_, err := gp.ExchangeToken(context.Background(), "auth-code-xyz", nil)
	require.Error(t, err, "token endpoint responding 307 to non-2xx must fail exchange")
	assert.Equal(t, int32(0), secretHits.Load(), "attacker server MUST receive ZERO requests after 307 redirect")
	leaked, _ := leakedAuth.Load().(string)
	assert.NotContains(t, leaked, "top-secret-oauth-client-secret-12345", "client_secret must never leak to redirect target")

	// Userinfo Authorization header must also not cross origins on 302/307.
	userInfoRedirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", attacker.URL+"/steal-bearer")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer userInfoRedirectSrv.Close()
	gpUser := &GenericOAuthProvider{config: oauthTestConfig(userInfoRedirectSrv.URL+"/token", userInfoRedirectSrv.URL+"/userinfo", "sec")}
	_, errU := gpUser.GetUserInfo(context.Background(), &OAuthToken{AccessToken: "sensitive-access-token-abc", TokenType: "Bearer"})
	require.Error(t, errU)
	assert.Equal(t, int32(0), secretHits.Load(), "attacker must never receive userinfo request via redirect")

	// Positive control: same-origin redirect + valid token response succeeds.
	mu := sync.Mutex{}
	gotSecret := ""
	var goodSrv *httptest.Server
	goodSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/start" {
			w.Header().Set("Location", goodSrv.URL+"/final-token")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal
		gotSecret = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"good-access-token","token_type":"Bearer"}`))
	}))
	defer goodSrv.Close()

	gpGood := &GenericOAuthProvider{config: oauthTestConfig(goodSrv.URL+"/start", goodSrv.URL+"/userinfo", "same-origin-secret-99")}
	tok, errGood := gpGood.ExchangeToken(context.Background(), "code-1", nil)
	require.NoError(t, errGood, "same-origin redirect with valid token response must succeed")
	assert.Equal(t, "good-access-token", tok.AccessToken)
	assert.True(t, strings.Contains(gotSecret, "same-origin-secret-99"), "client_secret must reach legitimate same-origin final endpoint")
}

func oauthTestConfig(tokenURL, userInfoURL, secret string) *model.CustomOAuthProvider {
	return &model.CustomOAuthProvider{
		Slug:             "test-provider",
		Name:             "Test Provider",
		ClientId:         "client-id",
		ClientSecret:     secret,
		TokenEndpoint:    tokenURL,
		UserInfoEndpoint: userInfoURL,
		AuthStyle:        AuthStyleInParams,
	}
}

func TestP0eOIDCOutboundAlsoProtected(t *testing.T) {
	setupOAuthGuardTest(t)
	prevOIDC := system_setting.GetOIDCSettings()
	saved := *prevOIDC
	t.Cleanup(func() { *prevOIDC = saved })
	prevOIDC.TokenEndpoint = "http://169.254.169.254/latest/token"
	prevOIDC.UserInfoEndpoint = "http://127.0.0.1:39047/userinfo"
	prevOIDC.ClientId = "oidc-client"
	prevOIDC.ClientSecret = "oidc-secret"

	p := &OIDCProvider{}
	_, err := p.ExchangeToken(context.Background(), "code", nil)
	require.Error(t, err)
	_, errU := p.GetUserInfo(context.Background(), &OAuthToken{AccessToken: "at"})
	require.Error(t, errU)
}
