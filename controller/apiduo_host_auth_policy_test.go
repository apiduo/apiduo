package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestHostAuthPolicyHotReloadWithoutRestart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	prevRegEnabled := common.RegisterEnabled
	prevPwdReg := common.PasswordRegisterEnabled
	prevPwdLogin := common.PasswordLoginEnabled
	prevPhoneOpt := common.OptionMap["ApiduoPhoneAuthSettings"]
	prevHostOpt := common.OptionMap[service.HostAuthPoliciesOptionKey]
	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		common.RegisterEnabled = prevRegEnabled
		common.PasswordRegisterEnabled = prevPwdReg
		common.PasswordLoginEnabled = prevPwdLogin
		common.OptionMap["ApiduoPhoneAuthSettings"] = prevPhoneOpt
		if common.OptionMap != nil {
			common.OptionMap[service.HostAuthPoliciesOptionKey] = prevHostOpt
		}
		common.ReloadPhoneAuthSettingsFromOptions()
		service.SetSMSSenderForTest(nil)
		service.InvalidateAuthCredentialsCache()
	})
	// Clear legacy env overrides so ONLY hot policy drives behavior:
	t.Setenv("APIDUO_PHONE_PEPPER", "hot-policy-pepper-32bytes-dddddddd")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-pnvs-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-pnvs-sk")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")
	service.SetSMSSenderForTest(&mockSMSSenderForTest{pass: true, lastCode: "112233"})
	service.InvalidateAuthCredentialsCache()
	t.Setenv("PHONE_ONLY_REGISTER_HOSTS", "")
	t.Setenv("ANONYMOUS_PHONE_HOSTS", "")

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.RDB = rdb
	common.RedisEnabled = true
	common.CryptoSecret = "hot-policy-crypto-secret-32bytes!"
	common.RegisterEnabled = true
	common.PasswordRegisterEnabled = true
	common.PasswordLoginEnabled = true
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMap["ApiduoPhoneAuthSettings"] = `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`
	common.OptionMap[service.HostAuthPoliciesOptionKey] = ""
	common.ReloadPhoneAuthSettingsFromOptions()

	db, err := gorm.Open(sqlite.Open("file:hot_policy_test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.Option{}, &model.UserIdentity{}, &model.UserSession{}, &model.Token{}, &model.TwoFA{}, &model.UserSubscription{}))
	model.DB = db

	r := gin.New()
	guardRan := make(chan string, 16)
	// Use the real router guard by testing behavior directly against its predicates + a mirror of the exact middleware logic
	r.Use(func(c *gin.Context) {
		if c.Request.Method == http.MethodPost {
			if c.FullPath() == "/api/user/register" && service.PhonePasswordRegisterForbidden(c.Request.Host) {
				guardRan <- "register_blocked"
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password registration is disabled on this site; please register with phone SMS or WeChat"))
				c.Abort()
				return
			}
			if c.FullPath() == "/api/user/login" && !service.HostPasswordLoginAllowed(c.Request.Host) {
				guardRan <- "login_blocked"
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password login is disabled on this site; please use phone SMS or WeChat"))
				c.Abort()
				return
			}
		}
		c.Next()
	})
	r.POST("/api/user/login", func(c *gin.Context) { c.JSON(200, gin.H{"ok": "login"}) })
	r.POST("/api/user/register", func(c *gin.Context) { c.JSON(200, gin.H{"ok": "register"}) })
	r.GET("/api/apiduo/auth/site-config", ApiduoAuthSiteConfig)
	r.POST("/api/apiduo/auth/sms/send", ApiduoAuthSMSSend)

	req := func(method, host, path, body string) (int, map[string]any) {
		rq := httptest.NewRequest(method, "https://"+host+path, bytes.NewBufferString(body))
		rq.Host = host
		rq.Header.Set("Content-Type", "application/json")
		rq.Header.Set("Origin", "https://"+host)
		rq.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, rq)
		var obj map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &obj)
		return w.Code, obj
	}

	// ── Phase 0: NO hot policy -> all hosts follow global defaults (password reg on, anon SMS off) ──
	scJie := func() map[string]any {
		_, o := req("GET", "jieapi.cn", "/api/apiduo/auth/site-config", "")
		return o["data"].(map[string]any)
	}
	scTok := func() map[string]any {
		_, o := req("GET", "tokenduo.cn", "/api/apiduo/auth/site-config", "")
		return o["data"].(map[string]any)
	}
	assert.Contains(t, scJie()["auth_methods"], "password")
	assert.NotContains(t, scJie()["auth_methods"], "mobile")
	assert.Equal(t, true, scJie()["password_register_enabled"])
	st, _ := req("POST", "jieapi.cn", "/api/user/register", `{"username":"u1","password":"abc"}`)
	assert.Equal(t, 200, st)

	// ── Phase 1: Hot-update policy in DB (simulate MutateOption effect on OptionMap) — ZERO restart, ZERO env change ──
	hotJSON := `{
		"jieapi.cn": {
			"password_login": true, "mobile_login": true, "wechat_login": true,
			"password_register": false, "mobile_register": true, "wechat_register": true
		},
		"tokenduo.cn": {
			"password_login": true, "mobile_login": true, "wechat_login": false,
			"password_register": false, "mobile_register": true, "wechat_register": false
		}
	}`
	common.OptionMap[service.HostAuthPoliciesOptionKey] = hotJSON

	// Immediately (same process, same tick) behavior changes ONLY for listed hosts:
	cfgJie := scJie()
	assert.Contains(t, cfgJie["auth_methods"], "password")
	assert.Contains(t, cfgJie["auth_methods"], "mobile")
	assert.Equal(t, true, cfgJie["password_login_enabled"])
	assert.Equal(t, false, cfgJie["password_register_enabled"])
	assert.Equal(t, true, cfgJie["mobile_register_enabled"])

	cfgTok := scTok()
	assert.Contains(t, cfgTok["auth_methods"], "password")
	assert.Contains(t, cfgTok["auth_methods"], "mobile", "tokenduo.cn gets mobile login too via hot policy")
	assert.Equal(t, false, cfgTok["password_register_enabled"])

	// Backend POST /api/user/register now 403 on BOTH listed hosts
	st, _ = req("POST", "jieapi.cn", "/api/user/register", `{"username":"u2","password":"abc"}`)
	assert.Equal(t, 403, st)
	st, _ = req("POST", "tokenduo.cn", "/api/user/register", `{"username":"u3","password":"abc"}`)
	assert.Equal(t, 403, st)

	// Unlisted host keeps password registration
	st, _ = req("POST", "example.com", "/api/user/register", `{"username":"u4","password":"abc"}`)
	assert.Equal(t, 200, st)

	// SMS send on both listed hosts allowed past policy (demands PoW, not 403)
	st, sms1 := req("POST", "jieapi.cn", "/api/apiduo/auth/sms/send", `{"phone":"13811112222"}`)
	assert.Equal(t, 200, st)
	assert.Equal(t, "pow_required", sms1["code"])
	st, sms2 := req("POST", "tokenduo.cn", "/api/apiduo/auth/sms/send", `{"phone":"13811112222"}`)
	assert.Equal(t, 200, st)
	assert.Equal(t, "pow_required", sms2["code"])

	// ── Phase 2: Operator turns OFF password login on jieapi.cn via hot policy only ──
	common.OptionMap[service.HostAuthPoliciesOptionKey] = `{"jieapi.cn":{"password_login":false,"mobile_login":true,"wechat_login":false,"password_register":false,"mobile_register":true,"wechat_register":false}}`
	st, _ = req("POST", "jieapi.cn", "/api/user/login", `{"username":"legacy","password":"abc"}`)
	assert.Equal(t, 403, st, "disabling password_login on jieapi.cn must block POST /api/user/login immediately")
	assert.Equal(t, []any{"mobile"}, scJie()["auth_methods"], "only mobile in auth_methods when password & wechat disabled")

	// tokenduo.cn still allows password login (unaffected):
	st, _ = req("POST", "tokenduo.cn", "/api/user/login", `{"username":"legacy","password":"abc"}`)
	assert.Equal(t, 200, st)
	assert.Contains(t, scTok()["auth_methods"], "password")

	// ── Phase 3: Wildcard *.example.com with exact override ──
	common.OptionMap[service.HostAuthPoliciesOptionKey] = `{
		"*.example.com":{"password_login":true,"mobile_login":true,"wechat_login":false,"password_register":false,"mobile_register":true,"wechat_register":false},
		"vip.example.com":{"password_login":false,"mobile_login":true,"wechat_login":false,"password_register":false,"mobile_register":true,"wechat_register":false}
	}`
	pWild, ok := service.ResolveHostAuthPolicy("api.example.com")
	assert.True(t, ok)
	assert.True(t, pWild.PasswordLogin)
	pVip, ok := service.ResolveHostAuthPolicy("vip.example.com")
	assert.True(t, ok)
	assert.False(t, pVip.PasswordLogin, "exact match must beat wildcard")
}
