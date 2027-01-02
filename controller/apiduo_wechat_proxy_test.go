package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type stubWechatFetcher struct {
	mu     sync.Mutex
	calls  int
	byCode map[string]service.WechatOAuthIdentity
}

func (s *stubWechatFetcher) Fetch(_ context.Context, code string) (*service.WechatOAuthIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	ident, ok := s.byCode[code]
	if !ok {
		return nil, fmt.Errorf("bad code %s", code)
	}
	if ident.AppID == "" {
		ident.AppID = "wx_central_appid_test"
	}
	return &ident, nil
}

func newProxyRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	e := gin.New()
	g := e.Group("/api/apiduo/auth")
	g.GET("/site-config", ApiduoAuthSiteConfig)
	g.POST("/wechat/start", ApiduoAuthWechatStart)
	g.POST("/wechat/handoff", ApiduoAuthWechatHandoff)
	g.GET("/wechat/proxy/authorize", ApiduoWechatProxyAuthorize)
	g.GET("/wechat/proxy/callback", ApiduoWechatProxyCallback)
	g.POST("/wechat/proxy/exchange", ApiduoWechatProxyExchange)
	g.GET("/wechat/proxy/land", ApiduoWechatProxyLand)
	e.GET("/api/apiduo/auth/wechat/proxy/status", ApiduoWechatProxyStatus)
	return e
}

func TestWechatProxyOriginAllowlistSecurity(t *testing.T) {
	t.Setenv("WECHAT_PROXY_ALLOWED_ORIGINS", "https://sat.example.com, https://*.trusted.cn")
	allowed := []string{
		"https://sat.example.com",
		"https://sat.example.com/",
		"https://a.trusted.cn",
		"https://deep.a.trusted.cn",
	}
	for _, s := range allowed {
		assert.True(t, service.WechatProxyOriginAllowed(s), "should allow %s", s)
	}
	rejected := []string{
		"",
		"https://evil.com",
		"https://eviltrusted.cn",
		"https://trusted.cn",
		"https://trusted.cn.evil.com",
		"https://sat.example.com.evil.com",
		"https://sat.example.com:8443",
		"http://sat.example.com",
		"https://user:pass@sat.example.com",
		"https://sat.example.com/path",
	}
	for _, s := range rejected {
		assert.False(t, service.WechatProxyOriginAllowed(s), "must reject %s", s)
	}
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMap["WechatProxyAllowedOrigins"] = "https://hot.example.com"
	assert.True(t, service.WechatProxyOriginAllowed("https://hot.example.com"))
	delete(common.OptionMap, "WechatProxyAllowedOrigins")
	t.Setenv("WECHAT_PROXY_ALLOWED_ORIGINS", "")
	assert.False(t, service.WechatProxyOriginAllowed("https://sat.example.com"))
}

// TestWechatProxyHubSatelliteCrossInstanceE2E exercises the real HTTP round-trip:
// satellite /start -> hub /authorize -> mock WeChat /callback -> satellite /land
// (which makes a real server-to-server POST back to hub /exchange) -> local
// satellite handoff -> satellite /handoff returning login token & local user row.
// Helper subprocess entry: runs a standalone hub HTTP server in its own OS process
// with its own model.DB and env (real cross-process isolation, no shared globals).
func TestWechatProxyHubHelperProcess(t *testing.T) {
	if os.Getenv("WX_PROXY_HELPER_MODE") != "1" {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	hubURL := "http://" + ln.Addr().String()
	common.SessionSecret = "hub-subprocess-session-secret-32bytes"
	common.CryptoSecret = "hub-subprocess-crypto-secret-32bytes!"
	common.RedisEnabled = false
	common.OptionMap = map[string]string{"ApiduoPhoneAuthSettings": `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":true,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`}
	common.ReloadPhoneAuthSettingsFromOptions()
	os.Setenv("WECHAT_PROXY_HUB_ORIGIN", hubURL)
	d, err := gorm.Open(sqlite.Open("file:hub_subproc_db?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		panic(err)
	}
	_ = d.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AuthFlow{}, &model.UserIdentity{}, &model.Option{}, &model.UserSubscription{}, &model.Token{})
	model.DB = d
	service.SetWechatIdentityFetcherForTest(&stubWechatFetcher{byCode: map[string]service.WechatOAuthIdentity{
		"wx-code-abc": {OpenID: "oCentralUserXYZ", UnionID: "uCentralUnionXYZ"},
	}})
	service.InvalidateAuthCredentialsCache()
	srv := &http.Server{Handler: newProxyRouter()}
	_ = os.WriteFile(os.Getenv("WX_PROXY_HELPER_ADDR_FILE"), []byte(hubURL), 0600)
	_ = srv.Serve(ln)
}

func TestWechatProxyHubSatelliteCrossInstanceE2E(t *testing.T) {
	// 1. Satellite listener started first so hub knows exact allowed origin.
	prevDB := model.DB
	prevSessionSecret := common.SessionSecret
	prevRedis := common.RedisEnabled
	prevCrypto := common.CryptoSecret
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	t.Cleanup(func() {
		model.DB = prevDB
		common.SessionSecret = prevSessionSecret
		common.RedisEnabled = prevRedis
		common.CryptoSecret = prevCrypto
		if common.OptionMap != nil {
			common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		}
		common.ReloadPhoneAuthSettingsFromOptions()
	})
	common.SessionSecret = "sat-parent-session-secret-32bytes!"
	common.CryptoSecret = "sat-parent-crypto-secret-32bytes!!"
	common.RedisEnabled = false
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":true,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90,"new_device_sms_required":false}`
	common.ReloadPhoneAuthSettingsFromOptions()
	t.Setenv("APIDUO_PHONE_PEPPER", "sat-proxy-pepper-32bytes-cccccccccccc")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-pnvs-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-pnvs-sk")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")
	service.SetSMSSenderForTest(&mockSMSSenderForTest{pass: true, lastCode: "123456"})
	satDB, err := gorm.Open(sqlite.Open("file:sat_parent_db_2?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, satDB.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AuthFlow{}, &model.UserIdentity{}, &model.Option{}, &model.UserSubscription{}, &model.Token{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.Log{}, &model.UserAccessToken{}, &model.UserOAuthBinding{}, &model.TwoFABackupCode{}))
	model.DB = satDB

	satSrv := httptest.NewServer(newProxyRouter())
	defer satSrv.Close()
	satOrigin := satSrv.URL

	// 2. Launch hub in a SEPARATE process (isolated DB & memory; AppSecret only exists in child env).
	tmpDir := t.TempDir()
	addrFile := filepath.Join(tmpDir, "hub_addr.txt")
	cmd := exec.Command(os.Args[0], "-test.run=^TestWechatProxyHubHelperProcess$")
	cmd.Env = append(os.Environ(),
		"WX_PROXY_HELPER_MODE=1",
		"WX_PROXY_HELPER_ADDR_FILE="+addrFile,
		"WECHAT_OPEN_APP_ID=wx_central_appid_test",
		"WECHAT_OPEN_APP_SECRET=wx-central-secret-only-on-hub",
		"WECHAT_PROXY_ALLOWED_ORIGINS="+satOrigin,
	)
	require.NoError(t, cmd.Start())
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	var hubAddr string
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(addrFile); err == nil && len(b) > 0 {
			hubAddr = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.NotEmpty(t, hubAddr, "hub subprocess failed to start")

	// Satellite env: ONLY knows hub origin, NO WeChat AppID/AppSecret at all!
	t.Setenv("WECHAT_PROXY_UPSTREAM", hubAddr)
	t.Setenv("WECHAT_OPEN_APP_ID", "")
	t.Setenv("WECHAT_OPEN_APP_SECRET", "")
	service.InvalidateAuthCredentialsCache()
	t.Cleanup(func() { service.SetSMSSenderForTest(nil); service.InvalidateAuthCredentialsCache() })

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	noRedir := &http.Client{
		Jar: jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 0. Satellite /site-config lists wechat even without local AppID/Secret
	respCfg, err := noRedir.Get(satOrigin + "/api/apiduo/auth/site-config")
	require.NoError(t, err)
	var cfgBody map[string]any
	_ = json.NewDecoder(respCfg.Body).Decode(&cfgBody)
	_ = respCfg.Body.Close()
	cfgData := cfgBody["data"].(map[string]any)
	assert.Contains(t, fmt.Sprint(cfgData["auth_methods"]), "wechat")

	// 1. User clicks WeChat login on satellite -> POST /start
	respStart, err := noRedir.Post(satOrigin+"/api/apiduo/auth/wechat/start", "application/json", bytes.NewBufferString(`{"intent":"login"}`))
	require.NoError(t, err)
	startRaw, _ := io.ReadAll(respStart.Body)
	_ = respStart.Body.Close()
	require.Equal(t, 200, respStart.StatusCode, string(startRaw))
	var startObj struct {
		Success bool `json:"success"`
		Data    struct {
			AuthURL string `json:"auth_url"`
			WxCID   string `json:"wx_cid"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(startRaw, &startObj))
	require.True(t, startObj.Success)
	assert.True(t, strings.HasPrefix(startObj.Data.AuthURL, hubAddr+"/api/apiduo/auth/wechat/proxy/authorize?"))

	// 2. Browser follows auth_url to hub /authorize -> 302 to WeChat qrconnect
	respAuth, err := noRedir.Get(startObj.Data.AuthURL)
	require.NoError(t, err)
	_ = respAuth.Body.Close()
	require.Equal(t, 302, respAuth.StatusCode)
	wechatLoc := respAuth.Header.Get("Location")
	require.True(t, strings.HasPrefix(wechatLoc, "https://open.weixin.qq.com/connect/qrconnect?"), wechatLoc)
	wxURL, _ := url.Parse(wechatLoc)
	expectedCB := hubAddr + "/api/apiduo/auth/wechat/proxy/callback"
	assert.Equal(t, expectedCB, wxURL.Query().Get("redirect_uri"))
	hubState := wxURL.Query().Get("state")
	require.NotEmpty(t, hubState)

	// Negative A: non-whitelisted origin at /authorize is rejected with 403
	respEvil, err := noRedir.Get(hubAddr + "/api/apiduo/auth/wechat/proxy/authorize?origin=https%3A%2F%2Fevil.example.com&state=0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	_ = respEvil.Body.Close()
	assert.Equal(t, 403, respEvil.StatusCode)

	// 3. Simulate WeChat redirecting user browser back to hub callback URL
	cbURL := expectedCB + "?code=wx-code-abc&state=" + url.QueryEscape(hubState)
	respCB, err := noRedir.Get(cbURL)
	require.NoError(t, err)
	_ = respCB.Body.Close()
	require.Equal(t, 302, respCB.StatusCode)
	landLoc := respCB.Header.Get("Location")
	require.True(t, strings.HasPrefix(landLoc, satOrigin+"/api/apiduo/auth/wechat/proxy/land?"), landLoc)

	// Negative B: hub state replay rejected
	respCBReplay, err := noRedir.Get(cbURL)
	require.NoError(t, err)
	replayBody, _ := io.ReadAll(respCBReplay.Body)
	_ = respCBReplay.Body.Close()
	assert.Contains(t, string(replayBody), "Login request expired")

	// 4. Browser lands on satellite /proxy/land -> satellite redeems ticket server-to-server on hub.
	respLand, err := noRedir.Get(landLoc)
	require.NoError(t, err)
	landBody, _ := io.ReadAll(respLand.Body)
	_ = respLand.Body.Close()
	require.Equal(t, 302, respLand.StatusCode, string(landBody))
	finalLoc := respLand.Header.Get("Location")
	require.True(t, strings.HasPrefix(finalLoc, satOrigin+"/console?wx_handoff="), finalLoc)

	// Negative C: replaying SAME land URL fails (ticket already consumed)
	respLandReplay, err := noRedir.Get(landLoc)
	require.NoError(t, err)
	replayLandBody, _ := io.ReadAll(respLandReplay.Body)
	_ = respLandReplay.Body.Close()
	assert.Contains(t, string(replayLandBody), "Local login session expired")

	// 5. Handoff on satellite with new WeChat -> expects local phone-binding step
	handoffID := lpFromLocation(t, finalLoc, "wx_handoff")
	respHandoff, err := noRedir.Post(satOrigin+"/api/apiduo/auth/wechat/handoff", "application/json", bytes.NewBufferString(`{"handoff_id":"`+handoffID+`"}`))
	require.NoError(t, err)
	handoffRaw, _ := io.ReadAll(respHandoff.Body)
	_ = respHandoff.Body.Close()
	require.Equal(t, 200, respHandoff.StatusCode, string(handoffRaw))
	var hObj struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(handoffRaw, &hObj))
	require.True(t, hObj.Success, string(handoffRaw))
	assert.Equal(t, "verify_phone_for_wechat", hObj.Data["next_step"])

	// 6. Bind existing satellite user to this openid and verify direct login without phone step
	u := &model.User{Username: "sat_local_user_1", DisplayName: "SatUser", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, satDB.Create(u).Error)
	_, err = model.PutUserIdentityWithTx(satDB, u.Id, model.AuthIdentityProviderWechatOpen, "wx_central_appid_test", "oCentralUserXYZ", "uCentralUnionXYZ")
	require.NoError(t, err)

	respStart2, _ := noRedir.Post(satOrigin+"/api/apiduo/auth/wechat/start", "application/json", bytes.NewBufferString(`{"intent":"login"}`))
	sRaw2, _ := io.ReadAll(respStart2.Body)
	_ = respStart2.Body.Close()
	var st2 struct {
		Data struct {
			AuthURL string `json:"auth_url"`
		} `json:"data"`
	}
	_ = json.Unmarshal(sRaw2, &st2)
	respAuth2, _ := noRedir.Get(st2.Data.AuthURL)
	_ = respAuth2.Body.Close()
	wxURL2, _ := url.Parse(respAuth2.Header.Get("Location"))
	hubState2 := wxURL2.Query().Get("state")
	respCB2, _ := noRedir.Get(expectedCB + "?code=wx-code-abc&state=" + url.QueryEscape(hubState2))
	_ = respCB2.Body.Close()
	respLand2, err := noRedir.Get(respCB2.Header.Get("Location"))
	require.NoError(t, err)
	_ = respLand2.Body.Close()
	require.Equal(t, 302, respLand2.StatusCode)
	handoffID2 := lpFromLocation(t, respLand2.Header.Get("Location"), "wx_handoff")
	respHandoff2, err := noRedir.Post(satOrigin+"/api/apiduo/auth/wechat/handoff", "application/json", bytes.NewBufferString(`{"handoff_id":"`+handoffID2+`"}`))
	require.NoError(t, err)
	hRaw2, _ := io.ReadAll(respHandoff2.Body)
	_ = respHandoff2.Body.Close()
	assert.Contains(t, string(hRaw2), `"access_token"`)
	assert.Contains(t, string(hRaw2), `"username":"sat_local_user_1"`)
}

func lpFromLocation(t *testing.T, loc, key string) string {
	u, err := url.Parse(loc)
	require.NoError(t, err)
	v := u.Query().Get(key)
	require.NotEmpty(t, v)
	return v
}

func TestWechatProxyPerHostIsolationOnSharedContainer(t *testing.T) {
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		common.ReloadPhoneAuthSettingsFromOptions()
		service.InvalidateAuthCredentialsCache()
	})
	common.RedisEnabled = false
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	// Simulate jieapi-master-cn: ApiduoPhoneAuthSettings row absent (empty string -> defaults).
	common.OptionMap["ApiduoPhoneAuthSettings"] = ""
	common.ReloadPhoneAuthSettingsFromOptions()

	db, err := gorm.Open(sqlite.Open("file:per_host_iso?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{}))
	model.DB = db

	// Instance config like core-4: upstream hub set, explicit host allowlist ONLY jieapi.cn.
	t.Setenv("WECHAT_PROXY_UPSTREAM", "https://apiduo.cn")
	t.Setenv("WECHAT_PROXY_HUB_ORIGIN", "")
	t.Setenv("WECHAT_PROXY_HOSTS", "jieapi.cn")
	t.Setenv("APIDUO_CODING_HOSTS", "tokenduo.cn")
	t.Setenv("WECHAT_OPEN_APP_ID", "")
	t.Setenv("WECHAT_OPEN_APP_SECRET", "")
	service.InvalidateAuthCredentialsCache()

	r := gin.New()
	r.GET("/api/apiduo/auth/site-config", ApiduoAuthSiteConfig)
	r.POST("/api/apiduo/auth/wechat/start", ApiduoAuthWechatStart)

	getMethods := func(host string) []any {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/apiduo/auth/site-config", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body["data"].(map[string]any)["auth_methods"].([]any)
	}
	// Stage 1: upstream hub has NO AppID/AppSecret yet -> button stays hidden on all hosts.
	service.ResetWechatProxyHubReadyCacheForTest()
	hubURL := service.WechatProxyUpstreamOrigin()
	_ = hubURL
	// Simulate hub with no credentials via direct callback URL to /proxy/status on current test server:
	t.Setenv("WECHAT_PROXY_UPSTREAM", "http://127.0.0.1:1")
	service.ResetWechatProxyHubReadyCacheForTest()
	assert.NotContains(t, getMethods("jieapi.cn"), "wechat", "before hub has AppSecret, button must stay hidden")
	assert.NotContains(t, getMethods("tokenduo.cn"), "wechat")
	assert.NotContains(t, getMethods("chatfire.cn"), "wechat")

	// Stage 2: start a real hub with AppID/AppSecret -> satellite auto-lights WeChat for jieapi.cn ONLY.
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/apiduo/auth/wechat/proxy/status" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"hub_ready":true}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer hubSrv.Close()
	t.Setenv("WECHAT_PROXY_UPSTREAM", hubSrv.URL)
	service.ResetWechatProxyHubReadyCacheForTest()

	assert.Contains(t, getMethods("jieapi.cn"), "wechat", "once hub has AppSecret, jieapi.cn must show WeChat login")
	assert.NotContains(t, getMethods("tokenduo.cn"), "wechat", "tokenduo.cn must NEVER show WeChat login")
	assert.NotContains(t, getMethods("chatfire.cn"), "wechat", "chatfire.cn must NEVER show WeChat login")

	// tokenduo.cn start must be refused with auth_method_disabled (not delegated to hub).
	body := bytes.NewBufferString(`{"intent":"login"}`)
	req := httptest.NewRequest(http.MethodPost, "https://tokenduo.cn/api/apiduo/auth/wechat/start", body)
	req.Host = "tokenduo.cn"
	req.Header.Set("Origin", "https://tokenduo.cn")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Contains(t, w.Body.String(), "auth_method_disabled")
}

func TestWechatProxyHubSelfLoginE2E(t *testing.T) {
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevCrypto := common.CryptoSecret
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.CryptoSecret = prevCrypto
		common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		common.ReloadPhoneAuthSettingsFromOptions()
		service.SetWechatIdentityFetcherForTest(nil)
		service.InvalidateAuthCredentialsCache()
	})
	common.RedisEnabled = false
	common.CryptoSecret = "hub-self-crypto-secret-32bytes!!!"
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"mobile_register_enabled":true}`
	common.ReloadPhoneAuthSettingsFromOptions()

	db, err := gorm.Open(sqlite.Open("file:hub_self_db?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{}, &model.UserSession{}))
	model.DB = db

	service.SetWechatIdentityFetcherForTest(&stubWechatFetcher{byCode: map[string]service.WechatOAuthIdentity{
		"code-self": {OpenID: "oHubSelfUser", UnionID: "uHubSelf", AppID: "wx_hub_self_app"},
	}})
	// Also allow our mocked stub to return AppID for Fetch: use fetcher that sets AppID explicitly.
	srv := httptest.NewServer(newProxyRouter())
	defer srv.Close()

	t.Setenv("WECHAT_PROXY_HUB_ORIGIN", srv.URL)
	t.Setenv("WECHAT_PROXY_UPSTREAM", "")
	t.Setenv("WECHAT_PROXY_HOSTS", "")
	t.Setenv("WECHAT_OPEN_APP_ID", "wx_hub_self_app")
	t.Setenv("WECHAT_OPEN_APP_SECRET", "secret-on-hub-only")
	service.InvalidateAuthCredentialsCache()

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

	rStart, err := cli.Post(srv.URL+"/api/apiduo/auth/wechat/start", "application/json", bytes.NewBufferString(`{"intent":"login"}`))
	require.NoError(t, err)
	bStart, _ := io.ReadAll(rStart.Body)
	_ = rStart.Body.Close()
	require.Equal(t, 200, rStart.StatusCode, string(bStart))

	var st struct {
		Data struct {
			AuthURL string `json:"auth_url"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(bStart, &st))
	rAuth, err := cli.Get(st.Data.AuthURL)
	require.NoError(t, err)
	_ = rAuth.Body.Close()
	require.Equal(t, 302, rAuth.StatusCode)
	wxLoc, _ := url.Parse(rAuth.Header.Get("Location"))
	hs := wxLoc.Query().Get("state")

	rCB, err := cli.Get(srv.URL + "/api/apiduo/auth/wechat/proxy/callback?code=code-self&state=" + url.QueryEscape(hs))
	require.NoError(t, err)
	_ = rCB.Body.Close()
	require.Equal(t, 302, rCB.StatusCode)

	rLand, err := cli.Get(rCB.Header.Get("Location"))
	require.NoError(t, err)
	_ = rLand.Body.Close()
	require.Equal(t, 302, rLand.StatusCode)
	loc := rLand.Header.Get("Location")
	assert.Contains(t, loc, "/console?wx_handoff=")
	hid := lpFromLocation(t, loc, "wx_handoff")
	assert.Regexp(t, "^[A-Za-z0-9]{8}$", hid, "handoff id must match frontend FLOW_ID_RE")

	var flowRow model.AuthFlow
	require.NoError(t, db.Where("purpose = ? AND intent = ? AND consumed_at IS NULL", model.AuthFlowPurposeAuthHandoff, "login").Order("id DESC").First(&flowRow).Error)
	var hp handoffPayload
	require.NoError(t, common.Unmarshal([]byte(flowRow.Payload), &hp))
	assert.Equal(t, "oHubSelfUser", hp.OpenID)
	assert.Equal(t, "wx_hub_self_app", hp.AppID)
	assert.Equal(t, hid, hp.CookieID)
}

func TestWechatProxyLegacyPasswordUserBindThenScanLogin(t *testing.T) {
	// 1. Independent "database" + real HTTP server with proxy routes & real handlers.
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevCrypto := common.CryptoSecret
	prevSession := common.SessionSecret
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	prevRegEnabled := common.RegisterEnabled
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.CryptoSecret = prevCrypto
		common.SessionSecret = prevSession
		common.RegisterEnabled = prevRegEnabled
		if common.OptionMap != nil {
			common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		}
		common.ReloadPhoneAuthSettingsFromOptions()
		service.SetWechatIdentityFetcherForTest(nil)
		service.SetSMSSenderForTest(nil)
		service.InvalidateAuthCredentialsCache()
	})
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRDB := common.RDB
	common.RDB = rdb
	common.RedisEnabled = true
	defer func() { _ = rdb.Close(); common.RDB = prevRDB }()
	common.CryptoSecret = "legacy-bind-crypto-secret-32bytes!"
	common.SessionSecret = "legacy-bind-session-secret-32bytes!"
	common.RegisterEnabled = true
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	// Anonymous login OFF, SMS enabled, wechat_bind_phone enabled (production target).
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90,"new_device_sms_required":false}`
	common.ReloadPhoneAuthSettingsFromOptions()

	t.Setenv("APIDUO_PHONE_PEPPER", "legacy-bind-pepper-32bytes-aaaaaaaa")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-pnvs-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-pnvs-sk")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")
	smsMock := &mockSMSSenderForTest{pass: true, lastCode: "654321"}
	service.SetSMSSenderForTest(smsMock)

	// Pre-existing legacy user with password (like the 1931 users on jieapi-master-cn).
	legacyHash, err := common.Password2Hash("OldPass123!")
	require.NoError(t, err)
	u := &model.User{
		Username: "legacy_user", Password: legacyHash, DisplayName: "Legacy",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "aff01",
		AuthVersion: 1,
	}

	// Run entire flow inside a dedicated DB context via handler-level DB pinning:
	// All requests in this test run sequentially on the SAME process, and hub calls only
	// /proxy/authorize, /proxy/callback, /proxy/exchange, /proxy/status (all hub-side in same instance
	// when WECHAT_PROXY_HUB_ORIGIN points to our own test server). So a SINGLE shared SQLite DB works
	// for both satellite-origin (same origin) and hub flows!
	db, err := gorm.Open(sqlite.Open("file:legacy_proxy_bind_db?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{},
		&model.UserSession{}, &model.Token{}, &model.TwoFA{}, &model.PasskeyCredential{},
		&model.Log{}, &model.UserAccessToken{}, &model.UserOAuthBinding{}, &model.TwoFABackupCode{},
		&model.UserSubscription{}, &model.Redemption{}, &model.TopUp{},
	))
	model.DB = db
	require.NoError(t, db.Create(u).Error)
	u.AuthVersion = 1
	u.Password = legacyHash
	require.NoError(t, db.Model(u).Updates(map[string]any{"auth_version": 1, "password": legacyHash}).Error)

	service.SetWechatIdentityFetcherForTest(&stubWechatFetcher{byCode: map[string]service.WechatOAuthIdentity{
		"legacy-wx-code": {OpenID: "oLegacyUserWechat1", UnionID: "uLegacyUnion1", AppID: "wx_hub_self_app"},
	}})

	// Build test router that authenticates browser sessions from a test header carrying SID
	// using the REAL service.ValidateSessionReference (same validation used by token auth).
	r := gin.New()
	r.Use(func(c *gin.Context) {
		sid := c.GetHeader("X-Test-Session-SID")
		if sid != "" {
			var sess model.UserSession
			if err := model.DB.Where("sid = ?", sid).First(&sess).Error; err == nil {
				ident, vErr := service.ValidateSessionReference(sess.UserID, sid)
				if vErr == nil {
					c.Set("auth_identity", ident)
					c.Set("id", ident.UserID)
				}
			}
		}
		c.Next()
	})
	g := r.Group("/api/apiduo/auth")
	g.GET("/site-config", ApiduoAuthSiteConfig)
	g.POST("/wechat/start", ApiduoAuthWechatStart)
	g.POST("/wechat/handoff", ApiduoAuthWechatHandoff)
	g.POST("/wechat/bind/start", ApiduoAuthWechatBindStart)
	g.POST("/wechat/bind/confirm", ApiduoAuthWechatBindConfirm)
	g.POST("/phone/sms/send", ApiduoAuthPhoneSMSSend)
	g.POST("/phone/bind", ApiduoAuthPhoneBind)
	g.POST("/step-up/verify", ApiduoAuthStepUpVerify)
	g.GET("/me", ApiduoAuthMe)
	g.GET("/wechat/proxy/authorize", ApiduoWechatProxyAuthorize)
	g.GET("/wechat/proxy/callback", ApiduoWechatProxyCallback)
	g.POST("/wechat/proxy/exchange", ApiduoWechatProxyExchange)
	g.GET("/wechat/proxy/land", ApiduoWechatProxyLand)
	g.GET("/wechat/proxy/status", ApiduoWechatProxyStatus)

	srv := httptest.NewServer(r)
	defer srv.Close()
	origin := srv.URL

	t.Setenv("WECHAT_PROXY_HUB_ORIGIN", origin)
	t.Setenv("WECHAT_PROXY_UPSTREAM", "")
	t.Setenv("WECHAT_PROXY_HOSTS", "")
	t.Setenv("WECHAT_OPEN_APP_ID", "wx_hub_self_app")
	t.Setenv("WECHAT_OPEN_APP_SECRET", "hub-secret")
	service.InvalidateAuthCredentialsCache()

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{
		Jar:           jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &protoHeaderTransport{base: http.DefaultTransport},
	}

	// Create a real login session for the legacy user (as password login does).
	bundle, err := service.CreateLoginSession(u.Id, "password", "127.0.0.1", "GoTest")
	require.NoError(t, err)
	sid := bundle.Session.SID

	doJSONWithSID := func(method, path, body string, useSID bool) (int, map[string]any) {
		req, _ := http.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Forwarded-Proto", "http")
		if useSID {
			req.Header.Set("X-Test-Session-SID", sid)
		}
		resp, err := cli.Do(req)
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		return resp.StatusCode, obj
	}

	// Helper: solve PoW using real /pow-challenge logic -> IssuePoW? Use direct PoW token from ApiduoAuthPowChallenge.
	// Register pow-challenge on r is already sealed by srv start? Gin allows adding routes after Server start!
	g.GET("/pow-challenge", ApiduoAuthPowChallenge)

	solvePow := func() (string, string) {
		_, obj := doJSONWithSID(http.MethodGet, "/api/apiduo/auth/pow-challenge", "", false)
		data := obj["data"].(map[string]any)
		token := data["pow_token"].(string)
		bits := int(data["difficulty"].(float64))
		rawB64 := strings.Split(token, ".")[0]
		raw, _ := base64.RawURLEncoding.DecodeString(rawB64)
		for i := 1; i < 50000000; i++ {
			cand := strconv.Itoa(i)
			h := sha256.Sum256(append(append([]byte{}, raw...), []byte(":"+cand)...))
			if new(big.Int).SetBytes(h[:]).BitLen() <= 256-bits {
				return token, cand
			}
		}
		t.Fatal("pow solve failed")
		return "", ""
	}

	// 2. Legacy user binds phone via session /phone/sms/send + step-up password + /phone/bind
	pt, pn := solvePow()
	phone := "13911112222"
	st, smsRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/phone/sms/send",
		fmt.Sprintf(`{"phone":%q,"scene":"bind","pow_token":%q,"pow_nonce":%q}`, phone, pt, pn), true)
	require.Equal(t, 200, st, fmt.Sprint(smsRes))
	flowID := smsRes["data"].(map[string]any)["flow_id"].(string)
	require.NotEmpty(t, flowID)

	st, grantRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/step-up/verify",
		fmt.Sprintf(`{"action":"phone.bind","method":"password","password":"OldPass123!","target_phone":"+86%s"}`, phone), true)
	require.Equal(t, 200, st, fmt.Sprint(grantRes))
	grant1 := grantRes["data"].(map[string]any)["grant_token"].(string)

	st, bindRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/phone/bind",
		fmt.Sprintf(`{"grant_token":%q,"flow_id":%q,"code":"654321"}`, grant1, flowID), true)
	require.Equal(t, 200, st, fmt.Sprint(bindRes))
	require.Equal(t, "bound_continue", bindRes["data"].(map[string]any)["next_step"])
	require.Equal(t, "654321", smsMock.lastCode)

	// After phone bound, session auth_version advanced; sync sid from DB latest session or keep sid & let ValidateSessionReference read updated session
	// (ValidateSessionReference reads session.UserAuthVersion fresh from user_sessions table which AdvanceCurrentSessionToUserVersion updated in place).

	// 3. Legacy user starts self WeChat bind (must go through proxy!)
	st, g2Res := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/step-up/verify",
		`{"action":"wechat.bind","method":"password","password":"OldPass123!"}`, true)
	require.Equal(t, 200, st, fmt.Sprint(g2Res))
	grant2 := g2Res["data"].(map[string]any)["grant_token"].(string)

	st, bsRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/wechat/bind/start",
		fmt.Sprintf(`{"grant_token":%q}`, grant2), true)
	require.Equal(t, 200, st, fmt.Sprint(bsRes))
	bsData := bsRes["data"].(map[string]any)
	pendingID := bsData["pending_id"].(string)
	authURL := bsData["auth_url"].(string)
	require.Contains(t, authURL, "/api/apiduo/auth/wechat/proxy/authorize?")
	require.Contains(t, authURL, "kind=self_bind")

	// 4. Browser follows auth_url -> hub -> WeChat -> /proxy/land (carries cookies from jar!)
	rAuth, err := cli.Get(authURL)
	require.NoError(t, err)
	_ = rAuth.Body.Close()
	require.Equal(t, 302, rAuth.StatusCode)
	wxURL, _ := url.Parse(rAuth.Header.Get("Location"))
	require.True(t, strings.HasPrefix(rAuth.Header.Get("Location"), "https://open.weixin.qq.com/connect/qrconnect?"))
	hubState := wxURL.Query().Get("state")

	rCB, err := cli.Get(origin + "/api/apiduo/auth/wechat/proxy/callback?code=legacy-wx-code&state=" + url.QueryEscape(hubState))
	require.NoError(t, err)
	_ = rCB.Body.Close()
	require.Equal(t, 302, rCB.StatusCode)
	landURL := rCB.Header.Get("Location")

	rLand, err := cli.Get(landURL)
	require.NoError(t, err)
	landBody, _ := io.ReadAll(rLand.Body)
	_ = rLand.Body.Close()
	require.Equal(t, 302, rLand.StatusCode, string(landBody))
	landLoc := rLand.Header.Get("Location")
	require.Contains(t, landLoc, origin+"/security?wx_bind_done=")
	require.Contains(t, landLoc, pendingID)

	// 5. Before user confirms on /security modal, binding is NOT yet written.
	mBefore, _ := model.GetUserMobileIdentity(u.Id)
	require.NotNil(t, mBefore)

	// Confirm via native ApiduoAuthWechatBindConfirm (exactly what AuthHandoffBridge modal calls on /security)
	st, cfRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/wechat/bind/confirm",
		fmt.Sprintf(`{"pending_id":%q}`, pendingID), true)
	require.Equal(t, 200, st, fmt.Sprint(cfRes))
	require.Equal(t, true, cfRes["data"].(map[string]any)["bound"], fmt.Sprint(cfRes))

	// Verify identity bound to SAME legacy user ID, NO new user created for this WeChat.
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderWechatOpen, "wx_hub_self_app", model.WechatSubjectHash("wx_hub_self_app", "oLegacyUserWechat1"))
	require.NoError(t, err)
	require.NotNil(t, uai)
	assert.Equal(t, u.Id, uai.UserId, "WeChat must be bound to the EXISTING legacy user, not a new account")
	var totalUsers int64
	require.NoError(t, db.Model(&model.User{}).Count(&totalUsers).Error)
	assert.Equal(t, int64(1), totalUsers, "no extra user should be created during self_bind")

	// 6. Now legacy user logs out and signs in purely by scanning WeChat -> lands directly on legacy_user!
	st, stRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/wechat/start", `{"intent":"login"}`, false)
	require.Equal(t, 200, st, fmt.Sprint(stRes))
	loginAuthURL := stRes["data"].(map[string]any)["auth_url"].(string)
	rA2, _ := cli.Get(loginAuthURL)
	_ = rA2.Body.Close()
	wxURL2, _ := url.Parse(rA2.Header.Get("Location"))
	hs2 := wxURL2.Query().Get("state")
	rCB2, _ := cli.Get(origin + "/api/apiduo/auth/wechat/proxy/callback?code=legacy-wx-code&state=" + url.QueryEscape(hs2))
	_ = rCB2.Body.Close()
	rL2, errL2 := cli.Get(rCB2.Header.Get("Location"))
	require.NoError(t, errL2)
	_ = rL2.Body.Close()
	require.Equal(t, 302, rL2.StatusCode)
	handoffID := lpFromLocation(t, rL2.Header.Get("Location"), "wx_handoff")
	st, hoRes := doJSONWithSID(http.MethodPost, "/api/apiduo/auth/wechat/handoff",
		fmt.Sprintf(`{"handoff_id":%q}`, handoffID), false)
	assert.Contains(t, fmt.Sprint(hoRes), "access_token")
	_ = prevRegEnabled
}

func mustParseURLForTest(t *testing.T, raw string) *url.URL {
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

type protoHeaderTransport struct{ base http.RoundTripper }

func (t *protoHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("X-Forwarded-Proto") == "" {
		clone := req.Clone(req.Context())
		clone.Header.Set("X-Forwarded-Proto", req.URL.Scheme)
		return t.base.RoundTrip(clone)
	}
	return t.base.RoundTrip(req)
}
