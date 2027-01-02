package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPhoneOnlyRegisterHostPolicyIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	prevRegEnabled := common.RegisterEnabled
	prevPwdReg := common.PasswordRegisterEnabled
	prevPwdLogin := common.PasswordLoginEnabled
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		common.RegisterEnabled = prevRegEnabled
		common.PasswordRegisterEnabled = prevPwdReg
		common.PasswordLoginEnabled = prevPwdLogin
		if common.OptionMap != nil {
			common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		}
		common.ReloadPhoneAuthSettingsFromOptions()
		service.SetSMSSenderForTest(nil)
		service.InvalidateAuthCredentialsCache()
	})

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.RDB = rdb
	common.RedisEnabled = true
	common.CryptoSecret = "phone-scope-crypto-secret-32bytes!"
	common.RegisterEnabled = true
	common.PasswordRegisterEnabled = true // global password registration enabled (for tokenduo.cn)
	common.PasswordLoginEnabled = true
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	// Global anonymous phone login stays FALSE (production jieapi-master-cn policy)
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`
	common.ReloadPhoneAuthSettingsFromOptions()

	db, err := gorm.Open(sqlite.Open("file:phone_scope_test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{}, &model.UserSession{}, &model.Token{}))
	model.DB = db

	t.Setenv("APIDUO_PHONE_PEPPER", "phone-scope-pepper-32bytes-bbbbbbbb")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-pnvs-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-pnvs-sk")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")
	service.SetSMSSenderForTest(&mockSMSSenderForTest{pass: true, lastCode: "112233"})
	service.InvalidateAuthCredentialsCache()

	// Per-host rules: jieapi.cn phone-only registration; tokenduo.cn untouched.
	t.Setenv("PHONE_ONLY_REGISTER_HOSTS", "jieapi.cn")
	t.Setenv("ANONYMOUS_PHONE_HOSTS", "jieapi.cn")
	t.Setenv("WECHAT_PROXY_UPSTREAM", "")
	t.Setenv("WECHAT_PROXY_HUB_ORIGIN", "")

	// Build a router using the exact same middleware placement as registerApiduoRoutes
	// (apiRouter.Use(guard) BEFORE userRoute.POST("/register")), verifying real Gin chain execution.
	r := gin.New()
	api := r.Group("/api")
	api.Use(routerPhoneOnlyRegisterGuardForTest())
	// Simulated upstream handler to prove whether guard aborted before reaching it
	reachedUpstream := false
	userRoute := api.Group("/user")
	userRoute.POST("/register", func(c *gin.Context) {
		reachedUpstream = true
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "reached upstream register"})
	})
	registerApiduoAuthRoutesForScopeTest(api)

	post := func(host, path, body string, origin string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "https://"+host+path, bytes.NewBufferString(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var obj map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &obj)
		return w.Code, obj
	}
	getSiteCfg := func(host string) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/apiduo/auth/site-config", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var obj map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &obj)
		return obj["data"].(map[string]any)
	}

	// 1. jieapi.cn password register -> 403, upstream handler NEVER reached
	reachedUpstream = false
	st, res := post("jieapi.cn", "/api/user/register", `{"username":"newuser","password":"abc12345"}`, "https://jieapi.cn")
	assert.Equal(t, 403, st)
	assert.False(t, res["success"].(bool))
	assert.False(t, reachedUpstream, "must abort BEFORE password register handler runs")

	// 2. tokenduo.cn password register on SAME instance -> NOT blocked by guard
	reachedUpstream = false
	st, res = post("tokenduo.cn", "/api/user/register", `{"username":"newuser","password":"abc12345"}`, "https://tokenduo.cn")
	assert.Equal(t, 200, st)
	assert.True(t, reachedUpstream, "tokenduo.cn password registration must remain unaffected")

	// 3. site-config for jieapi.cn: mobile allowed, password_register_enabled=false; for tokenduo.cn: no mobile
	cfgJie := getSiteCfg("jieapi.cn")
	assert.Contains(t, cfgJie["auth_methods"], "mobile")
	assert.Equal(t, false, cfgJie["password_register_enabled"])
	assert.Equal(t, true, cfgJie["mobile_register_enabled"])

	cfgTok := getSiteCfg("tokenduo.cn")
	assert.NotContains(t, cfgTok["auth_methods"], "mobile")
	assert.Equal(t, true, cfgTok["password_register_enabled"])

	// 4. Anonymous SMS send on jieapi.cn allowed with PoW (creates flow, sends via mock SMS) even though global anonymous switch is false.
	// First verify WITHOUT pow -> returns pow_required (HTTP 200 with success=false) rather than 403 auth_method_disabled!
	st, sendNoPow := post("jieapi.cn", "/api/apiduo/auth/sms/send", `{"phone":"13900001111"}`, "https://jieapi.cn")
	assert.Equal(t, 200, st)
	assert.Equal(t, "pow_required", sendNoPow["code"], "jieapi.cn should pass policy gate and only demand PoW, not 403")

	// 5. Same anonymous SMS send on tokenduo.cn -> still 403 auth_method_disabled (global switch remains off)
	stTok, resTok := post("tokenduo.cn", "/api/apiduo/auth/sms/send", `{"phone":"13900001111"}`, "https://tokenduo.cn")
	assert.Equal(t, 403, stTok)
	assert.Equal(t, "auth_method_disabled", resTok["code"])
}

// Small indirections so tests don't depend on router package import cycles (router imports controller).
// Instead we construct the exact guard function inline matching router.PhoneOnlyRegisterHostGuard.
func routerPhoneOnlyRegisterGuardForTest() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && c.FullPath() == "/api/user/register" {
			if service.PhonePasswordRegisterForbidden(c.Request.Host) {
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password registration is disabled on this site; please register with phone SMS or WeChat"))
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

func registerApiduoAuthRoutesForScopeTest(api *gin.RouterGroup) {
	r := api.Group("/apiduo/auth")
	r.GET("/site-config", ApiduoAuthSiteConfig)
	r.POST("/sms/send", ApiduoAuthSMSSend)
	r.POST("/sms/verify", ApiduoAuthSMSVerify)
}

func TestJieapiPhoneRegistrationE2EOnScopedHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	prevSession := common.SessionSecret
	prevRegEnabled := common.RegisterEnabled
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		common.SessionSecret = prevSession
		common.RegisterEnabled = prevRegEnabled
		common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		common.ReloadPhoneAuthSettingsFromOptions()
		service.SetSMSSenderForTest(nil)
		service.InvalidateAuthCredentialsCache()
	})

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.RDB = rdb
	common.RedisEnabled = true
	common.CryptoSecret = "jieapi-reg-crypto-secret-32bytes!"
	common.SessionSecret = "jieapi-reg-session-secret-32bytes!!"
	common.RegisterEnabled = true
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`
	common.ReloadPhoneAuthSettingsFromOptions()

	db, err := gorm.Open(sqlite.Open("file:jieapi_reg_e2e?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{}, &model.UserSession{}, &model.Token{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.UserSubscription{}, &model.TopUp{}, &model.Redemption{}, &model.UserAccessToken{}, &model.UserOAuthBinding{}, &model.Log{}, &model.TwoFABackupCode{}))
	model.DB = db

	t.Setenv("APIDUO_PHONE_PEPPER", "jieapi-reg-pepper-32bytes-cccccccc")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-pnvs-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-pnvs-sk")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")
	smsM := &mockSMSSenderForTest{pass: true, lastCode: "775566"}
	service.SetSMSSenderForTest(smsM)
	service.InvalidateAuthCredentialsCache()

	t.Setenv("PHONE_ONLY_REGISTER_HOSTS", "jieapi.cn")
	t.Setenv("ANONYMOUS_PHONE_HOSTS", "jieapi.cn")

	r := gin.New()
	api := r.Group("/api")
	registerApiduoAuthRoutesForScopeTest(api)
	api.GET("/apiduo/auth/pow-challenge", ApiduoAuthPowChallenge)

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar, Transport: &protoHeaderTransport{base: http.DefaultTransport}}
	srv := httptest.NewServer(r)
	defer srv.Close()
	_ = srv
	// Use https-looking host header so cookies have __Host- wire names, still loopback in requests
	doReq := func(method, host, path, body string, withCookies http.Header) (int, map[string]any, http.Header) {
		req := httptest.NewRequest(method, "https://"+host+path, bytes.NewBufferString(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://"+host)
		if withCookies != nil {
			for k, vals := range withCookies {
				for _, v := range vals {
					req.Header.Add(k, v)
				}
			}
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var obj map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &obj)
		return w.Code, obj, w.Header()
	}
	_ = cli

	// Solve PoW for jieapi.cn
	_, powObj, _ := doReq(http.MethodGet, "jieapi.cn", "/api/apiduo/auth/pow-challenge", "", nil)
	pd := powObj["data"].(map[string]any)
	token := pd["pow_token"].(string)
	bits := int(pd["difficulty"].(float64))
	rawB64 := strings.Split(token, ".")[0]
	rawBytes, _ := base64.RawURLEncoding.DecodeString(rawB64)
	var nonce string
	for i := 1; i < 50000000; i++ {
		cand := strconv.Itoa(i)
		h := sha256.Sum256(append(append([]byte{}, rawBytes...), []byte(":"+cand)...))
		if new(big.Int).SetBytes(h[:]).BitLen() <= 256-bits {
			nonce = cand
			break
		}
	}
	require.NotEmpty(t, nonce)

	phone := "13800138001"
	st, sendObj, hdrs := doReq(http.MethodPost, "jieapi.cn", "/api/apiduo/auth/sms/send",
		fmt.Sprintf(`{"phone":%q,"pow_token":%q,"pow_nonce":%q}`, phone, token, nonce), nil)
	require.Equal(t, 200, st, fmt.Sprint(sendObj))
	require.Equal(t, true, sendObj["success"], fmt.Sprint(sendObj))
	flowID := sendObj["data"].(map[string]any)["flow_id"].(string)

	// Extract session/flow cookie from Set-Cookie to send with verify
	cookieHdr := ""
	for _, sc := range hdrs.Values("Set-Cookie") {
		pair := strings.SplitN(sc, ";", 2)[0]
		if strings.Contains(pair, "sms_flow_") && !strings.HasSuffix(pair, "=") {
			cookieHdr = pair
		}
	}
	require.NotEmpty(t, cookieHdr)

	cookieMap := http.Header{}
	cookieMap.Set("Cookie", cookieHdr)
	stV, verObj, _ := doReq(http.MethodPost, "jieapi.cn", "/api/apiduo/auth/sms/verify",
		fmt.Sprintf(`{"flow_id":%q,"code":"775566"}`, flowID), cookieMap)
	require.Equal(t, 200, stV, fmt.Sprint(verObj))
	require.Equal(t, true, verObj["success"], fmt.Sprint(verObj))

	// Verify new user created with username == phone number and bound mobile identity, ZERO extra users
	var users []model.User
	require.NoError(t, db.Find(&users).Error)
	require.Len(t, users, 1)
	assert.Equal(t, phone, users[0].Username)
	mobileRow, err := model.GetUserMobileIdentity(users[0].Id)
	require.NoError(t, err)
	require.NotNil(t, mobileRow)
}
