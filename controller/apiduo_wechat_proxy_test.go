package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	ident.AppID = "wx_central_appid_test"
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
	assert.Contains(t, string(replayLandBody), "Login ticket verification failed")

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
