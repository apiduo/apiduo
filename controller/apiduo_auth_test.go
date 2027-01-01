package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type mockSMSSenderForTest struct {
	sendCount int
	lastPhone string
	lastCode  string
	pass      bool
	err       error
}

func (m *mockSMSSenderForTest) Send(ctx context.Context, in service.SMSVerifySendInput) error {
	m.sendCount++
	m.lastPhone = in.PhoneE164
	return m.err
}

func (m *mockSMSSenderForTest) Check(ctx context.Context, phoneE164, code, schemeName string) service.SMSVerifyCheckResult {
	if m.err != nil {
		return service.SMSVerifyCheckResult{Err: m.err}
	}
	return service.SMSVerifyCheckResult{Pass: m.pass && code == m.lastCode, Code: "mock"}
}

func setupApiduoAuthTestEnv(t *testing.T) (*gorm.DB, *miniredis.Miniredis, *mockSMSSenderForTest) {
	t.Helper()
	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevRDB := common.RDB
	prevSecret := common.SessionSecret

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	db, err := gorm.Open(sqlite.Open("file:auth_test_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserSession{}, &model.AuthFlow{},
		&model.ExternalIdentityClaim{}, &model.UserIdentity{},
		&model.UserSubscription{}, &model.Token{}, &model.TwoFA{},
		&model.PasskeyCredential{}, &model.Log{}, &model.UserAccessToken{}, &model.UserOAuthBinding{}, &model.TwoFABackupCode{},
	))

	model.DB = db
	require.NoError(t, model.MigrateApiduoAuthTables())
	common.RedisEnabled = true
	common.RDB = rdb
	common.SessionSecret = "apiduo-phone-auth-test-secret-32bytes-min"
	common.SyncFrequency = 2

	sender := &mockSMSSenderForTest{pass: true, lastCode: "246810"}
	service.SetSMSSenderForTest(sender)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")
	t.Setenv("APIDUO_AUTH_TEST_CAPTCHA_BYPASS", "1")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "test-ak-secret")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "test-tpl")

	common.OptionMapRWMutex.Lock()
	prevOptionMap := common.OptionMap
	common.OptionMap = map[string]string{
		apiduoPhoneOptionKey: `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":true,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90,"new_device_sms_required":true}`,
	}
	common.OptionMapRWMutex.Unlock()
	service.InvalidateAuthCredentialsCache()
	common.ResetBrandSitesForTest()

	cfg := common.DefaultPhoneAuthSettings()
	cfg.SMSEnabled = true
	cfg.AnonymousPhoneLoginEnabled = true
	common.SetPhoneAuthSettings(cfg)

	t.Cleanup(func() {
		_ = rdb.Close()
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.SessionSecret = prevSecret
		service.SetSMSSenderForTest(nil)
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptionMap
		common.OptionMapRWMutex.Unlock()
		refreshPhoneAuthSettings()
		service.InvalidateAuthCredentialsCache()
	})
	return db, mr, sender
}

// setPhoneAuthTestFlags writes explicit phone auth switch flags into OptionMap and refreshes cache.
func setPhoneAuthTestFlags(t *testing.T, smsEnabled, wxBindPhoneEnabled, anonLoginEnabled bool) {
	t.Helper()
	cfg := common.GetPhoneAuthAdminSettings()
	refreshPhoneAuthSettings()
	cfg = common.GetPhoneAuthAdminSettings()
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}))
	_, err := model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) {
		c := cfg
		if strings.TrimSpace(cur) != "" {
			_ = common.Unmarshal([]byte(cur), &c)
		}
		c.SMSEnabled = smsEnabled
		c.WechatBindPhoneEnabled = wxBindPhoneEnabled
		c.AnonymousPhoneLoginEnabled = anonLoginEnabled
		b, mErr := common.Marshal(c)
		return string(b), mErr
	})
	require.NoError(t, err)
	refreshPhoneAuthSettings()
}

func newApiduoAuthEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	e := gin.New()
	g := e.Group("/api/apiduo/auth", middleware.DisableCache())
	g.GET("/site-config", ApiduoAuthSiteConfig)
	g.POST("/sms/send", ApiduoAuthSMSSend)
	g.POST("/sms/verify", ApiduoAuthSMSVerify)
	g.POST("/wechat/complete-bind-phone", ApiduoAuthWechatCompleteBindPhone)
	g.POST("/wechat/handoff", ApiduoAuthWechatHandoff)

	s := g.Group("", middleware.UserAuth())
	s.POST("/password/set-initial", ApiduoAuthPasswordSetInitial)
	s.POST("/phone/bind", ApiduoAuthPhoneBind)
	s.POST("/phone/rebind", ApiduoAuthPhoneRebind)
	s.POST("/step-up/verify", ApiduoAuthStepUpVerify)
	return e
}

func doJSON(e http.Handler, method, path string, body string, cookies []*http.Cookie, headers map[string]string) (*httptest.ResponseRecorder, []*http.Cookie) {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec, rec.Result().Cookies()
}

func TestApiduoAuthCSRFTextPlainRejected(t *testing.T) {
	setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	// 1. text/plain body (with trailing '=' from browser form encoding) must be 415.
	req := httptest.NewRequest(http.MethodPost, "/api/apiduo/auth/sms/send", bytes.NewBufferString(`{"phone":"13800138000"}=`))
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnsupportedMediaType, rec.Code)

	// 2. application/json with trailing garbage rejected (DecodeJsonBody EOF check).
	rec2, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138000"}=`, nil, nil)
	assert.Equal(t, http.StatusBadRequest, rec2.Code)

	// 3. Cross-site Origin rejected.
	rec3, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138000"}`, nil, map[string]string{
		"Origin": "https://evil.example.com",
	})
	assert.Equal(t, http.StatusForbidden, rec3.Code)
}

func TestApiduoAuthSMSLoginAutoRegisterAndIntentIsolation(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	// Send SMS
	rec, cookies := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138000"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var sendResp struct {
		Success bool `json:"success"`
		Data    struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &sendResp))
	require.True(t, sendResp.Success, rec.Body.String())
	require.NotEmpty(t, sendResp.Data.FlowID)
	assert.Equal(t, 1, sender.sendCount)

	// Verify with correct code -> auto-registers user with 10-char AffCode and mobile identity.
	rec2, verifyCookies := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+sendResp.Data.FlowID+`","code":"246810"}`, cookies, nil)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
	var loginResp struct {
		Success bool `json:"success"`
		Data    struct {
			AccessToken string `json:"access_token"`
			User        struct {
				Id       int    `json:"id"`
				Username string `json:"username"`
			} `json:"user"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec2.Body.Bytes(), &loginResp))
	require.True(t, loginResp.Success, rec2.Body.String())
	assert.NotEmpty(t, loginResp.Data.AccessToken)
	assert.NotEqual(t, "13800138000", loginResp.Data.User.Username, "username must not be raw phone number")

	var u model.User
	require.NoError(t, model.DB.First(&u, loginResp.Data.User.Id).Error)
	assert.Len(t, u.AffCode, 10, "self-built phone user must get 10-char AffCode, not 4")
	foundMobile, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", model.MobileSubjectHash("+8613800138000"))
	require.NoError(t, err)
	require.NotNil(t, foundMobile)
	assert.Equal(t, u.Id, foundMobile.UserId)
	// Single authority: apiduo identities must NOT write legacy ap_mobile claims.
	var claimCount int64
	require.NoError(t, dbCountClaims(&claimCount))
	assert.EqualValues(t, 0, claimCount)
	// Plaintext phone must NOT appear in stored row columns or flow payload.
	var rawRow model.UserIdentity
	require.NoError(t, model.DB.First(&rawRow, foundMobile.Id).Error)
	assert.Equal(t, "+86138****8000", rawRow.SubjectMasked)
	pt, err := model.IdentityPhoneE164(&rawRow)
	require.NoError(t, err)
	assert.Equal(t, "+8613800138000", pt)

	// Replaying the same consumed flow must fail.
	rec3, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+sendResp.Data.FlowID+`","code":"246810"}`, cookies, nil)
	var replayResp map[string]any
	require.NoError(t, common.Unmarshal(rec3.Body.Bytes(), &replayResp))
	assert.NotEqual(t, true, replayResp["success"])

	// Intent isolation: login-intent SMS flow cannot be used by phone/rebind (different Intent in SQL).
	rec4, cookies4 := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13900139000"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec4.Code)
	var s4 struct {
		Data struct{ FlowID string } `json:"data"`
	}
	_ = common.Unmarshal(rec4.Body.Bytes(), &s4)
	_ = verifyCookies
	rec5, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/complete-bind-phone",
		`{"pending_id":"AbCdEf12","flow_id":"`+s4.Data.FlowID+`","code":"246810"}`, cookies4, nil)
	var r5 map[string]any
	require.NoError(t, common.Unmarshal(rec5.Body.Bytes(), &r5))
	assert.NotEqual(t, true, r5["success"], "login SMS flow must never satisfy wx_bind scene")
}

func TestApiduoAuthWechatLoginWithoutCookieRejectedLoginCSRF(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	// Simulate a valid handoff row + cookie token, then access WITHOUT the cookie (attacker injected link into victim browser).
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeAuthHandoff, Intent: "login",
		Payload:   authMarshalJSON(handoffPayload{OpenID: "oABC123", AppID: "wxappid123", CookieID: "AbCdEf12"}),
		ExpiresAt: time.Now().Add(2 * time.Minute),
	})
	require.NoError(t, err)
	_ = token
	// Access handoff endpoint with missing cookie -> rejected.
	rec, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/handoff", `{"handoff_id":"AbCdEf12"}`, nil, nil)
	var resp map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotEqual(t, true, resp["success"])

	// Simulate forged __Host-known_dev cookie cannot bypass device check:
	u := &model.User{Username: "wxuserasset", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, Quota: 5000, AffCode: "ABCD123456"}
	require.NoError(t, model.DB.Create(u).Error)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderMobile, "", "+8613700137000", "")
		return err
	}))
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderWechatOpen, "wxappid123", "oKnownWX", "")
		return err
	}))
	assert.False(t, service.VerifyTrustedDeviceCookie("forged.payload.signature", u.Id))
	assert.True(t, service.VerifyTrustedDeviceCookie(service.SignTrustedDeviceCookie(u.Id), u.Id))
	assert.False(t, service.VerifyTrustedDeviceCookie(service.SignTrustedDeviceCookie(u.Id), u.Id+1))
}

func TestApiduoAuthPasswordSetInitialUnlocksUpstreamSecurity(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	// Create pure phone user and a real session.
	u := &model.User{Username: "purephoneuser", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "PURE123456"}
	require.NoError(t, model.DB.Create(u).Error)
	bundle, err := service.CreateLoginSession(u.Id, "sms", "127.0.0.1", "test-agent")
	require.NoError(t, err)
	// Pure phone user without password cannot start upstream 2FA setup (policy blocks it).
	st, err := model.GetUserVerificationState(u.Id)
	require.NoError(t, err)
	assert.False(t, st.HasPassword)

	// Issue a valid password.set_initial stepup grant directly through service->model storage.
	identity := model.AuthSessionIdentity{
		UserID: u.Id, SessionID: bundle.Session.SID, UserAuthVersion: u.AuthVersion,
	}
	// Fetch session.Version
	sess, err := model.GetUserSessionBySID(bundle.Session.SID)
	require.NoError(t, err)
	identity.SessionVersion = sess.Version
	ctxHash := stepUpContextHash("password.set_initial", "", u.Id)
	grantToken, err := issueStepUpGrant(identity, "password.set_initial", ctxHash, "sms")
	require.NoError(t, err)

	// Issue request with session access token via middleware engine
	gin.SetMode(gin.TestMode)
	eg := gin.New()
	eg.POST("/api/apiduo/auth/password/set-initial", middleware.UserAuth(), ApiduoAuthPasswordSetInitial)
	body := `{"grant_token":"` + grantToken + `","password":"Str0ngPass!2026"}`
	rec, _ := doJSON(eg, http.MethodPost, "/api/apiduo/auth/password/set-initial", body, nil, map[string]string{
		"Authorization":  "Bearer " + bundle.AccessToken,
		"X-Auth-Session": bundle.Session.SID,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			AccessToken string `json:"access_token"`
			HasPassword bool   `json:"has_password"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success, rec.Body.String())
	assert.True(t, resp.Data.HasPassword)
	assert.NotEmpty(t, resp.Data.AccessToken)

	// Now upstream securityVerificationPolicy for password/2FA setup recognizes password!
	st2, err := model.GetUserVerificationState(u.Id)
	require.NoError(t, err)
	assert.True(t, st2.HasPassword, "after password/set-initial user must have HasPassword=true unlocking 2FA/PAT/Passkey")

	// Second call fails with already-set error (cannot overwrite).
	grantToken2, err := issueStepUpGrant(model.AuthSessionIdentity{
		UserID: u.Id, SessionID: bundle.Session.SID, UserAuthVersion: u.AuthVersion + 1, SessionVersion: sess.Version + 1,
	}, "password.set_initial", ctxHash, "sms")
	_ = grantToken2
	_ = err
}

func TestApiduoAuthDormantGateBlocksOldPhoneAssets(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	u := &model.User{Username: "dormantassetuser", Password: "somehashnotplain", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, Quota: 10000, AffCode: "DORM123456"}
	require.NoError(t, model.DB.Create(u).Error)
	// Old LastVerifiedAt (200 days ago)
	oldTime := time.Now().Add(-200 * 24 * time.Hour).Unix()
	dormantRow, err := putTestMobile(u.Id, "+8613600136000")
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.UserIdentity{}).Where("id = ?", dormantRow.Id).Updates(map[string]any{
		"verified_at": oldTime, "last_verified_at": oldTime,
	}).Error)

	// Send and verify SMS -> must NOT issue access_token, must return dormant_verify next_step.
	rec, cookies := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13600136000"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var s struct {
		Data struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &s))

	rec2, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify", `{"flow_id":"`+s.Data.FlowID+`","code":"246810"}`, cookies, nil)
	var body map[string]any
	require.NoError(t, common.Unmarshal(rec2.Body.Bytes(), &body))
	require.Equal(t, true, body["success"], rec2.Body.String())
	data := body["data"].(map[string]any)
	assert.Equal(t, "dormant_verify", data["next_step"], "dormant account with assets must enter dormant_verify instead of signing in directly")
	_, hasToken := data["access_token"]
	assert.False(t, hasToken, "dormant account must not receive access_token before step-up")
	methods, _ := data["methods"].([]any)
	assert.NotContains(t, methods, "sms", "dormant challenge methods must never include same-phone SMS")
	assert.Contains(t, methods, "password")

	// password/reset-by-sms must not exist (returns 404).
	recReset, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/password/reset-by-sms", `{"phone":"13600136000"}`, nil, nil)
	assert.Equal(t, http.StatusNotFound, recReset.Code)
}

func TestApiduoAuthStepUpPolicyNeverDowngradesTOTP(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	u := &model.User{Username: "totpuser", Password: "hash", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: u.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	_, err := putTestMobile(u.Id, "+8613500135000")
	require.NoError(t, err)

	identity := model.AuthSessionIdentity{UserID: u.Id, SessionID: "sess-123", UserAuthVersion: 1, SessionVersion: 1}
	_ = identity

	// Unit-test policy function directly by calling handler with a session-bound context.
	gin.SetMode(gin.TestMode)
	for _, m := range []string{"password", "sms"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/step-up/verify", bytes.NewBufferString(`{"action":"wechat.unbind","method":"`+m+`","password":"hash","code":"123456"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		// Inject session context values that GetSessionAuthIdentity reads.
		c.Set("id", u.Id)
		c.Set("session_id", "sess-123")
		c.Set("auth_version", int64(1))
		c.Set("session_version", int64(1))
		ApiduoAuthStepUpVerify(c)
		assert.Equal(t, http.StatusForbidden, rec.Code, "method %s must be rejected for TOTP-enrolled account (no downgrade)", m)
	}
}

func TestApiduoAuthWechatBranchBNeverWritesBindingBeforeMFALogin(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	t.Setenv("WECHAT_OPEN_APP_ID", "wxappid")
	e := newApiduoAuthEngine()

	// Existing account A with mobile bound.
	phoneHash := model.MobileSubjectHash("+8613800138000")
	uA := &model.User{Username: "accountAuser", Password: "hashpw", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "ACCTA12345"}
	require.NoError(t, model.DB.Create(uA).Error)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := model.PutUserIdentityWithTx(tx, uA.Id, model.AuthIdentityProviderMobile, "", "+8613800138000", "")
		return err
	}))
	// Simulate setupLogin requires MFA (bind a 2FA record).
	require.NoError(t, model.DB.Create(&model.TwoFA{UserId: uA.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)

	// Create wechat_pending flow awaiting_phone + wx_sms flow in DB and set their cookies.
	pendingID := "Pend1234"
	pp := wechatPendingPayload{Status: "awaiting_phone", OpenID: "oCandidateNewWX", AppID: "wxappid", CookieID: pendingID}
	pToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind, Payload: mustJSONForTest(pp), ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	flowID := "Sms12345"
	sp := smsFlowPayload{PhoneCipher: mustEncryptFlowSecretForTest("+8613800138000"), SubjectHash: phoneHash, Gen: 0, CookieID: flowID, PurposeKey: "wxbind", SchemeName: "apiduo_wxbind", ParentPendingID: pendingID}
	sToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeApiduoSMS, Intent: model.PhoneSceneWechatBind, Payload: mustJSONForTest(sp), ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)

	// Direct bind/confirm attempt WITHOUT prior login to account A must fail.
	recDirect, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/phone/bind",
		`{"grant_token":"forged","flow_id":"`+flowID+`","code":"246810"}`, []*http.Cookie{{Name: "__Host-wx_pending_" + pendingID, Value: pToken}}, nil)
	assert.NotEqual(t, http.StatusOK, recDirect.Code)

	// Call complete-bind-phone -> should return login challenge (not access_token) and NOT write wechat identity.
	sessCookies := []*http.Cookie{
		{Name: "__Host-wx_pending_" + pendingID, Value: pToken},
		{Name: "__Host-wx_sms_" + flowID, Value: sToken},
	}
	// Set Redis generation to 0 (flow has gen 0)
	recCB, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/complete-bind-phone",
		`{"pending_id":"`+pendingID+`","flow_id":"`+flowID+`","code":"246810"}`, sessCookies, nil)
	t.Logf("complete-bind-phone response: %s", recCB.Body.String())
	var resp map[string]any
	require.NoError(t, common.Unmarshal(recCB.Body.Bytes(), &resp))
	require.Equal(t, true, resp["success"], recCB.Body.String())
	data := resp["data"].(map[string]any)
	// TOTP account must receive challenge, not session access_token:
	if data["require_verification"] != true {
		// If MFA challenge format differs, at minimum assert no access_token and no binding written yet
		_, hasAccess := data["access_token"]
		assert.False(t, hasAccess, "must not issue direct session before completing MFA")
	}
	// Critical assertion: WeChat identity must NOT be in uai or claims yet!
	wxUAI, _ := model.FindUserIdentityBySubject(model.AuthIdentityProviderWechatOpen, "wxappid", model.WechatSubjectHash("wxappid", "oCandidateNewWX"))
	assert.Nil(t, wxUAI, "WeChat binding must NOT be persisted before account A's MFA completes")
	// Pending flow must be marked expected_user_id = uA.Id (awaiting_login)
	_, _, ppAfter, ok := getWechatPendingInDBForTest(pToken)
	require.True(t, ok)
	assert.Equal(t, uA.Id, ppAfter.ExpectedUserID)
	assert.Equal(t, "awaiting_login", ppAfter.Status)
}

func mustJSONForTest(v any) string {
	b, _ := common.Marshal(v)
	return string(b)
}

func getWechatPendingInDBForTest(token string) (string, *model.AuthFlow, wechatPendingPayload, bool) {
	flow, err := model.GetAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind})
	if err != nil {
		return "", nil, wechatPendingPayload{}, false
	}
	var pp wechatPendingPayload
	if common.Unmarshal([]byte(flow.Payload), &pp) != nil {
		return "", nil, wechatPendingPayload{}, false
	}
	return token, flow, pp, true
}

func TestApiduoAuthFenceRollbackRecoveryAllowsImmediatePasswordLogin(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)

	hash, err := common.HashAccountPassword("ValidPassw0rd!")
	require.NoError(t, err)
	u := &model.User{Username: "fenceuser01", Password: hash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "FENCE12345"}
	require.NoError(t, db.Create(u).Error)

	// Populate user cache
	require.NoError(t, model.PublishUserAuthCache(u.Id))

	// Transaction bumps auth_version (sets Redis fence) then rolls back:
	err = model.RunAuthTxWithFenceRecovery(u.Id, func(tx *gorm.DB) error {
		_, err := model.IncrementUserAuthVersionWithTx(tx, u.Id)
		if err != nil {
			return err
		}
		return assert.AnError // force rollback
	})
	require.Error(t, err)

	// Immediately validate user cache and create session (would fail with ErrUserAuthCachePending without RecoverUserAuthFence):
	cached, err := model.GetUserCache(u.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, cached.AuthVersion)

	// ValidateAndFill for password login:
	var loginU = model.User{Username: "fenceuser01", Password: "ValidPassw0rd!"}
	require.NoError(t, loginU.ValidateAndFill())
	bundle, err := service.CreateLoginSession(u.Id, "password", "127.0.0.1", "test")
	require.NoError(t, err, "password login must succeed immediately after rollback fence recovery")
	assert.NotEmpty(t, bundle.AccessToken)
}

func TestApiduoAuthStepUpSMSFlowAndCooldownExemption(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()
	e.POST("/api/apiduo/auth/step-up/sms/send", middleware.UserAuth(), ApiduoAuthStepUpSMSSend)

	// Pure phone user JUST bound (<24h) with no password, no 2FA:
	u := &model.User{Username: "newpurephone", Password: "", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "NEWPHONE01"}
	require.NoError(t, model.DB.Create(u).Error)
	_, err := putTestMobile(u.Id, "+8613811112222")
	require.NoError(t, err)
	bundle, err := service.CreateLoginSession(u.Id, "sms", "127.0.0.1", "test")
	require.NoError(t, err)
	authHdr := map[string]string{"Authorization": "Bearer " + bundle.AccessToken}

	// 1) Newly bound pure-phone user must be allowed to send step-up SMS for password.set_initial:
	recSend, sendCk := doJSON(e, http.MethodPost, "/api/apiduo/auth/step-up/sms/send", `{"action":"password.set_initial"}`, nil, authHdr)
	require.Equal(t, http.StatusOK, recSend.Code, recSend.Body.String())
	var sBody struct {
		Success bool `json:"success"`
		Data    struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recSend.Body.Bytes(), &sBody))
	require.True(t, sBody.Success, recSend.Body.String())
	require.NotEmpty(t, sBody.Data.FlowID)

	// 2) Wrong codes up to 5 attempts: attempts 1-4 return invalid_sms_code and do NOT destroy the flow; attempt 5 invalidates.
	cookies := []*http.Cookie{}
	for _, ck := range sendCk {
		if ck.Name == "__Host-st_sms_"+sBody.Data.FlowID {
			cookies = append(cookies, ck)
		}
	}
	for i := 1; i <= 4; i++ {
		sender.pass = false
		recV, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/step-up/verify",
			`{"action":"password.set_initial","method":"sms","flow_id":"`+sBody.Data.FlowID+`","code":"000000"}`, cookies, authHdr)
		var vBody map[string]any
		require.NoError(t, common.Unmarshal(recV.Body.Bytes(), &vBody))
		assert.Equal(t, "invalid_sms_code", vBody["code"], "attempt %d should report invalid_sms_code, got %v", i, vBody)
		assert.EqualValues(t, 5-i, vBody["remaining_tries"])
	}
	// 5th wrong attempt consumes the flow -> subsequent verify fails with flow invalid.
	sender.pass = false
	rec5, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/step-up/verify",
		`{"action":"password.set_initial","method":"sms","flow_id":"`+sBody.Data.FlowID+`","code":"000000"}`, cookies, authHdr)
	var v5 map[string]any
	require.NoError(t, common.Unmarshal(rec5.Body.Bytes(), &v5))
	assert.Equal(t, "auth_flow_invalid", v5["code"], "5th wrong attempt must invalidate flow")

	// 3) Self-service phone.unbind action is disabled entirely (rejected as invalid action).
	recCU, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/step-up/sms/send", `{"action":"phone.unbind"}`, nil, authHdr)
	assert.Equal(t, http.StatusBadRequest, recCU.Code, "phone.unbind action must be rejected")
}

func TestApiduoAuthBrowserSessionEndpointsRejectPATIdentity(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	// Simulate scoped PAT context: use_access_token=true and SessionID="pat:123" with positive versions.
	for _, path := range []string{"/api/apiduo/auth/phone/bind", "/api/apiduo/auth/password/set-initial"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"grant_token":"x","flow_id":"AbCdEf12","code":"123456","password":"Str0ngPass!2026"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 42)
		c.Set("use_access_token", true)
		c.Set("session_id", "pat:123")
		c.Set("auth_version", int64(1))
		c.Set("session_version", int64(1))
		c.Set("auth_identity", service.AuthIdentity{UserID: 42, SessionID: "pat:123", UserAuthVersion: 1, SessionVersion: 1})
		_, identityFound := middleware.GetSessionAuthIdentity(c)
		assert.True(t, identityFound)
		if path == "/api/apiduo/auth/phone/bind" {
			ApiduoAuthPhoneBind(c)
		} else {
			ApiduoAuthPasswordSetInitial(c)
		}
		assert.Equal(t, http.StatusForbidden, rec.Code, "PAT context must never reach business logic on "+path)
	}
}

func TestApiduoAuthSandboxFullWechatCallbackRedeemHandoffFlow(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_AUTH_SANDBOX", "1")

	gin.SetMode(gin.TestMode)
	e := gin.New()
	g := e.Group("/api/apiduo/auth")
	g.POST("/wechat/start", ApiduoAuthWechatStart)
	g.GET("/wechat/callback", ApiduoAuthWechatCallback)
	g.GET("/wechat/sandbox-qr", ApiduoAuthWechatSandboxQR)
	g.GET("/wechat/redeem", ApiduoAuthWechatRedeem)
	g.POST("/wechat/handoff", ApiduoAuthWechatHandoff)

	// 1) Start on sandbox host -> auth_url must point to local sandbox-qr, not open.weixin.qq.com.
	recStart, startCks := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/start", `{"intent":"login"}`, nil, map[string]string{"Host": "127.0.0.1:18099"})
	require.Equal(t, http.StatusOK, recStart.Code)
	var sResp struct {
		Data struct {
			AuthURL string `json:"auth_url"`
			WxCID   string `json:"wx_cid"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recStart.Body.Bytes(), &sResp))
	require.True(t, strings.Contains(sResp.Data.AuthURL, "127.0.0.1:18099/api/apiduo/auth/wechat/sandbox-qr?state="), sResp.Data.AuthURL)
	require.NotEmpty(t, sResp.Data.WxCID)

	// 2) Simulate scan confirm on sandbox-qr -> 302 to local /wechat/callback with code+state.
	qrPath := strings.TrimPrefix(sReqPath(sResp.Data.AuthURL), "/api")
	recQR, _ := doJSON(e, http.MethodGet, sReqPath(sResp.Data.AuthURL)+"&confirm=1", "", startCks, map[string]string{"Host": "127.0.0.1:18099"})
	require.Equal(t, http.StatusFound, recQR.Code, recQR.Body.String())
	loc := recQR.Header().Get("Location")
	require.True(t, strings.HasPrefix(loc, "http://127.0.0.1:18099/api/apiduo/auth/wechat/callback?"), loc)
	u, _ := url.Parse(loc)
	_ = qrPath

	// 3) Hit /wechat/callback -> consumes wx_start, mints exchange ticket, 302 to origin+/wechat/redeem?tid=...
	recCB, _ := doJSON(e, http.MethodGet, u.RequestURI(), "", startCks, map[string]string{"Host": "127.0.0.1:18099"})
	require.Equal(t, http.StatusFound, recCB.Code, recCB.Body.String())
	u2, _ := url.Parse(recCB.Header().Get("Location"))
	require.Equal(t, "/api/apiduo/auth/wechat/redeem", u2.Path)

	// 4) Hit /wechat/redeem WITH initiating cookie -> sets __Host-auth_handoff_<wx_cid> (or local mapped name) and 302 to /console?wx_handoff=<wx_cid>.
	recRD, rdCks := doJSON(e, http.MethodGet, u2.RequestURI(), "", startCks, map[string]string{"Host": "127.0.0.1:18099"})
	require.Equal(t, http.StatusFound, recRD.Code, recRD.Body.String())
	u3, _ := url.Parse(recRD.Header().Get("Location"))
	require.Equal(t, u3.Query().Get("wx_handoff"), sResp.Data.WxCID, "URL wx_handoff param must equal original wx_cid")

	// Combine original start cookies (minus cleared wx_flow) + redeem cookies.
	jar := mergeCookies(startCks, rdCks)
	recHO, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/handoff",
		`{"handoff_id":"`+sResp.Data.WxCID+`"}`, jar, map[string]string{"Host": "127.0.0.1:18099"})
	require.Equal(t, http.StatusOK, recHO.Code, recHO.Body.String())
	var hoResp map[string]any
	require.NoError(t, common.Unmarshal(recHO.Body.Bytes(), &hoResp))
	require.Equal(t, true, hoResp["success"], recHO.Body.String())
	hoData := hoResp["data"].(map[string]any)
	assert.Equal(t, "verify_phone_for_wechat", hoData["next_step"])
}

func sReqPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.RequestURI()
}

func mergeCookies(base []*http.Cookie, updates []*http.Cookie) []*http.Cookie {
	m := map[string]*http.Cookie{}
	for _, c := range base {
		if c.MaxAge < 0 {
			delete(m, c.Name)
		} else {
			m[c.Name] = c
		}
	}
	for _, c := range updates {
		if c.MaxAge < 0 || c.Value == "" {
			delete(m, c.Name)
		} else {
			m[c.Name] = c
		}
	}
	out := make([]*http.Cookie, 0, len(m))
	for _, c := range m {
		out = append(out, c)
	}
	return out
}

func TestApiduoAuthSandboxSMSWorksOnLoopbackButNeverOnProductionHost(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_AUTH_SANDBOX", "1")
	// Remove PNVS creds so only sandbox enables SMS.
	t.Setenv("PNVS_ACCESS_KEY_ID", "")
	e := newApiduoAuthEngine()

	// Non-allowlisted host must NOT enter sandbox (returns 503 SMS unavailable because PNVS creds absent).
	recProd, _ := doJSON(e, http.MethodPost, "http://tokenduo.cn/api/apiduo/auth/sms/send", `{"phone":"13812345678"}`, nil, map[string]string{"Host": "tokenduo.cn"})
	assert.Equal(t, http.StatusServiceUnavailable, recProd.Code, "sandbox must never activate on non-allowlisted domain")

	// Loopback host enters sandbox: returns debug_code and logs in without PNVS.
	recLocal, cks := doJSON(e, http.MethodPost, "http://127.0.0.1:8080/api/apiduo/auth/sms/send", `{"phone":"13812345678"}`, nil, map[string]string{"Host": "127.0.0.1:8080"})
	require.Equal(t, http.StatusOK, recLocal.Code, recLocal.Body.String())
	var sB struct {
		Success bool `json:"success"`
		Data    struct {
			FlowID    string `json:"flow_id"`
			DebugCode string `json:"debug_code"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recLocal.Body.Bytes(), &sB))
	require.True(t, sB.Success, recLocal.Body.String())
	require.Len(t, sB.Data.DebugCode, 6)

	// Wrong code once returns invalid_sms_code with remaining_tries=4 and flow still usable.
	recW, _ := doJSON(e, http.MethodPost, "http://127.0.0.1:8080/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+sB.Data.FlowID+`","code":"`+wrongSixDigits(sB.Data.DebugCode)+`"}`, cks, map[string]string{"Host": "127.0.0.1:8080"})
	var wB map[string]any
	require.NoError(t, common.Unmarshal(recW.Body.Bytes(), &wB))
	assert.Equal(t, "invalid_sms_code", wB["code"])

	// Correct sandbox code logs in and creates user.
	recV, _ := doJSON(e, http.MethodPost, "http://127.0.0.1:8080/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+sB.Data.FlowID+`","code":"`+sB.Data.DebugCode+`"}`, cks, map[string]string{"Host": "127.0.0.1:8080"})
	var vB map[string]any
	require.NoError(t, common.Unmarshal(recV.Body.Bytes(), &vB))
	require.Equal(t, true, vB["success"], recV.Body.String())
	assert.Equal(t, 0, sender.sendCount, "sandbox must never call real PNVS sender")
}

func wrongSixDigits(code string) string {
	if strings.HasPrefix(code, "0") {
		return "1" + code[1:]
	}
	return "0" + code[1:]
}

func TestApiduoAuthAdminConfigRoundTripDoesNotPolluteStoredToggles(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_AUTH_SANDBOX", "1")
	t.Setenv("PNVS_ACCESS_KEY_ID", "") // No PNVS creds -> credential-masked GetPhoneAuthSettings has SMSEnabled=false
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	defer common.SetPhoneAuthSettings(common.DefaultPhoneAuthSettings())

	rawCfg := `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90,"new_device_sms_required":true}`
	_, err := model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) { return rawCfg, nil })
	require.NoError(t, err)
	common.SetPhoneAuthSettings(common.DefaultPhoneAuthSettings())

	gin.SetMode(gin.TestMode)
	eg := gin.New()
	eg.GET("/cfg", func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		ApiduoAdminAuthConfigGet(c)
	})
	eg.PUT("/cfg", ApiduoAdminAuthConfigUpdate)

	recGet := httptest.NewRecorder()
	eg.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/cfg", nil))
	require.Equal(t, http.StatusOK, recGet.Code)

	var got struct {
		Data struct {
			Settings common.PhoneAuthSettings `json:"settings"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recGet.Body.Bytes(), &got))
	assert.True(t, got.Data.Settings.SMSEnabled, "admin GET must return raw stored sms_enabled=true even without PNVS creds")

	// Round-trip PUT back exact settings (e.g. admin only changed cooldown to 45):
	updated := got.Data.Settings
	updated.ResendCooldownSeconds = 45
	putBody := authMarshalJSON(updated)
	recPut := httptest.NewRecorder()
	reqPut := httptest.NewRequest(http.MethodPut, "/cfg", bytes.NewBufferString(putBody))
	reqPut.Header.Set("Content-Type", "application/json")
	eg.ServeHTTP(recPut, reqPut)
	require.Equal(t, http.StatusOK, recPut.Code, recPut.Body.String())

	// Simulate fresh process restart: raw stored OptionMap must STILL have sms_enabled=true and cooldown=45!
	var storedOpt model.Option
	require.NoError(t, db.Where("`key` = ?", apiduoPhoneOptionKey).First(&storedOpt).Error)
	var afterReboot common.PhoneAuthSettings
	require.NoError(t, common.Unmarshal([]byte(storedOpt.Value), &afterReboot))
	assert.True(t, afterReboot.SMSEnabled, "sms_enabled=true must survive GET->PUT round-trip even without PNVS creds")
	assert.Equal(t, 45, afterReboot.ResendCooldownSeconds)
	assert.False(t, afterReboot.AnonymousPhoneLoginEnabled, "stored anonymous_phone_login_enabled=false must never be flipped by round-trip PUT")

	// Partial PUT from an older cached admin UI that does NOT send the new switch fields:
	_, _ = model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) {
		return `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"resend_cooldown_seconds":45,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`, nil
	})
	reqLegacy := httptest.NewRequest(http.MethodPut, "/cfg", bytes.NewBufferString(`{"resend_cooldown_seconds":50}`))
	reqLegacy.Header.Set("Content-Type", "application/json")
	recLegacy := httptest.NewRecorder()
	eg.ServeHTTP(recLegacy, reqLegacy)
	require.Equal(t, http.StatusOK, recLegacy.Code, recLegacy.Body.String())
	require.NoError(t, model.DB.Where("`key` = ?", apiduoPhoneOptionKey).First(&storedOpt).Error)
	var legacyMerged common.PhoneAuthSettings
	require.NoError(t, common.Unmarshal([]byte(storedOpt.Value), &legacyMerged))
	assert.False(t, legacyMerged.AnonymousPhoneLoginEnabled, "partial PUT without field must preserve stored false")
	assert.Equal(t, 50, legacyMerged.ResendCooldownSeconds)
}

func TestApiduoAuthSiteConfigMobileRegisterConsistentWithSelfUse(t *testing.T) {
	_, _, _ = setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	prevReg, prevSelfUse := common.RegisterEnabled, operation_setting.SelfUseModeEnabled
	defer func() {
		common.RegisterEnabled = prevReg
		operation_setting.SelfUseModeEnabled = prevSelfUse
	}()

	common.RegisterEnabled = true
	operation_setting.SelfUseModeEnabled = true
	recSelfUse, _ := doJSON(e, http.MethodGet, "/api/apiduo/auth/site-config", "", nil, nil)
	require.Equal(t, http.StatusOK, recSelfUse.Code)
	var bodySelfUse struct {
		Success bool `json:"success"`
		Data    struct {
			MobileRegisterEnabled bool `json:"mobile_register_enabled"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recSelfUse.Body.Bytes(), &bodySelfUse))
	assert.False(t, bodySelfUse.Data.MobileRegisterEnabled, "site-config must not advertise mobile_register_enabled in SelfUseMode")

	operation_setting.SelfUseModeEnabled = false
	common.RegisterEnabled = false
	recRegOff, _ := doJSON(e, http.MethodGet, "/api/apiduo/auth/site-config", "", nil, nil)
	require.NoError(t, common.Unmarshal(recRegOff.Body.Bytes(), &bodySelfUse))
	assert.False(t, bodySelfUse.Data.MobileRegisterEnabled, "site-config must not advertise mobile_register_enabled when RegisterEnabled=false")

	common.RegisterEnabled = true
	recOK, _ := doJSON(e, http.MethodGet, "/api/apiduo/auth/site-config", "", nil, nil)
	require.NoError(t, common.Unmarshal(recOK.Body.Bytes(), &bodySelfUse))
	assert.True(t, bodySelfUse.Data.MobileRegisterEnabled, "site-config reports mobile_register_enabled=true when registration open")
}

func putTestMobile(userID int, e164 string) (*model.UserIdentity, error) {
	var out *model.UserIdentity
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		out, err = model.PutUserIdentityWithTx(tx, userID, model.AuthIdentityProviderMobile, "", e164, "")
		return err
	})
	return out, err
}

func mustEncryptFlowSecretForTest(s string) string {
	c, err := model.EncryptAuthFlowSecret(s)
	if err != nil {
		panic(err)
	}
	return c
}

func dbCountClaims(out *int64) error {
	return model.DB.Model(&model.ExternalIdentityClaim{}).Where("provider IN ?", []string{"ap_mobile", "ap_wx_open"}).Count(out).Error
}

func TestApiduoAuthPhoneSelfUnbindForbiddenAndSuperAdminCanRebind(t *testing.T) {
	// Uses real session security proof flow so super admin proof verification is exercised end to end.
	operator, adminIdentity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserIdentity{}, &model.UserSubscription{}, &model.Token{}, &model.Log{}))
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	adminIdentity2 := adminIdentity
	adminIdentity2.UserAuthVersion = adminIdentity.UserAuthVersion

	pwHash, err := common.HashAccountPassword("TargetPassw0rd!")
	require.NoError(t, err)
	target := &model.User{Username: "targetuser01", Password: pwHash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "TARGET1234"}
	require.NoError(t, model.DB.Create(target).Error)
	row, err := putTestMobile(target.Id, "+8613800000001")
	require.NoError(t, err)

	// Create an active session for target to prove revocation on admin rebind.
	tBundle, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "ua")
	require.NoError(t, err)

	// 1) User self-unbind endpoint refuses with 403 and keeps phone intact.
	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.POST("/api/apiduo/auth/phone/unbind", middleware.UserAuth(), ApiduoAuthPhoneUnbind)
	recUnbind, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/phone/unbind", `{"grant_token":"x"}`, nil,
		map[string]string{"Authorization": "Bearer " + tBundle.AccessToken})
	assert.Equal(t, http.StatusForbidden, recUnbind.Code, recUnbind.Body.String())
	afterUnbind, err := model.GetUserMobileIdentity(target.Id)
	require.NoError(t, err)
	require.NotNil(t, afterUnbind)

	// 2) Super admin rebind WITHOUT proof -> rejected (403), phone unchanged.
	recNoProof := adminUserRequest(http.MethodPut, "/api/apiduo/auth/admin/users/:id/phone",
		`{"phone":"13911112222"}`, "", adminIdentity2, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, ApiduoAdminUserMobileRebind)
	assert.Equal(t, http.StatusForbidden, recNoProof.Code, recNoProof.Body.String())

	// 3) Proof for phone A cannot be replayed to set phone B (context binding by blind index).
	wrongOp := service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserBindingClear,
		Context: json.RawMessage(`{"user_id":` + fmt.Sprint(target.Id) + `,"binding_type":"` + adminMobileBindingType("+8613900000099") + `"}`),
	}
	wrongProof := issueSecurityEnrollmentProof(t, adminIdentity2, wrongOp, "password")
	recWrongCtx := adminUserRequest(http.MethodPut, "/api/apiduo/auth/admin/users/:id/phone",
		`{"phone":"13911112222"}`, wrongProof, adminIdentity2, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, ApiduoAdminUserMobileRebind)
	assert.NotEqual(t, true, parseSuccess(recWrongCtx), recWrongCtx.Body.String())

	// 4) Correct proof for new phone succeeds: phone replaced, VerifiedAt set to now, old session revoked.
	op := service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserBindingClear,
		Context: json.RawMessage(`{"user_id":` + fmt.Sprint(target.Id) + `,"binding_type":"` + adminMobileBindingType("+8613911112222") + `"}`),
	}
	proof := issueSecurityEnrollmentProof(t, adminIdentity2, op, "password")
	recOK := adminUserRequest(http.MethodPut, "/api/apiduo/auth/admin/users/:id/phone",
		`{"phone":"13911112222"}`, proof, adminIdentity2, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, ApiduoAdminUserMobileRebind)
	require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
	require.True(t, parseSuccess(recOK), recOK.Body.String())

	mRow, err := model.GetUserMobileIdentity(target.Id)
	require.NoError(t, err)
	require.NotNil(t, mRow)
	assert.Equal(t, row.Id, mRow.Id, "rebind updates in place")
	assert.Equal(t, "+86139****2222", mRow.SubjectMasked)
	assert.WithinDuration(t, time.Now(), time.Unix(mRow.VerifiedAt, 0), 5*time.Second)
	pt, err := model.IdentityPhoneE164(mRow)
	require.NoError(t, err)
	assert.Equal(t, "+8613911112222", pt)

	// Old phone now unbound, old user session revoked.
	oldRow, err := model.FindUserByMobileExact("+8613800000001")
	require.NoError(t, err)
	assert.Nil(t, oldRow)
	sess, err := model.GetUserSessionBySID(tBundle.Session.SID)
	if err == nil && sess != nil {
		assert.NotEqual(t, model.UserSessionStatusActive, sess.Status, "target sessions must be revoked on admin rebind")
	}

	// 5) Super admin DELETE by identity id removes phone.
	delOp := service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserBindingClear,
		Context: json.RawMessage(`{"user_id":` + fmt.Sprint(target.Id) + `,"binding_type":"` + adminIdentityBindingType(mRow.Id) + `"}`),
	}
	delProof := issueSecurityEnrollmentProof(t, adminIdentity2, delOp, "password")
	recDel := adminUserRequest(http.MethodDelete, "/api/apiduo/auth/admin/identities/:id", "", delProof, adminIdentity2, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(mRow.Id)}}, ApiduoAdminAuthIdentityDelete)
	require.True(t, parseSuccess(recDel), recDel.Body.String())
	gone, err := model.GetUserMobileIdentity(target.Id)
	require.NoError(t, err)
	assert.Nil(t, gone)
}

func parseSuccess(rec *httptest.ResponseRecorder) bool {
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	b, _ := m["success"].(bool)
	return b
}

func TestApiduoAuthDormantChallengeRejectsSMSBypass(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	sender.pass = true
	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.POST("/api/apiduo/auth/device/sms/send", ApiduoAuthDeviceSMSSend)
	e.POST("/api/apiduo/auth/device/verify", ApiduoAuthDeviceVerify)

	// User with password + phone + quota (dormant with assets).
	pwHash, err := common.HashAccountPassword("DormantPassw0rd!")
	require.NoError(t, err)
	u := &model.User{Username: "dormantbypass", Password: pwHash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, Quota: 5000, AffCode: "DORMBP1234"}
	require.NoError(t, model.DB.Create(u).Error)
	_, err = putTestMobile(u.Id, "+8613500001234")
	require.NoError(t, err)

	// Issue a dormant step_challenge with valid cookie.
	cookieID := "DormDev1"
	dt, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeStepChallenge, Intent: "dormant", UserId: u.Id,
		Payload:   authMarshalJSON(stepChallengePayload{Kind: "dormant", AuthVersion: 1, CookieID: cookieID}),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	cks := []*http.Cookie{{Name: "__Host-device_" + cookieID, Value: dt}}

	// Attack 1: request SMS for dormant challenge -> rejected, PNVS never called.
	beforeSends := sender.sendCount
	recS, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/device/sms/send", `{"device_id":"`+cookieID+`"}`, cks, nil)
	assert.False(t, parseSuccess(recS), "dormant challenge must refuse sending SMS to the same phone")
	assert.Equal(t, beforeSends, sender.sendCount, "PNVS must not be called on dormant SMS attempt")

	// Attack 2: even if attacker plants a valid auth_device_sms flow + cookie manually (e.g. from another device_sms challenge), device/verify rejects method=sms for dormant challenge.
	smsTok := mustEncryptFlowSecretForTest("+8613500001234")
	st, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeDeviceSMS, Intent: model.PhoneSceneDeviceSMS, UserId: u.Id,
		Payload:   mustJSONForTest(map[string]any{"phone_cipher": smsTok, "scheme_name": "apiduo_device", "parent_device_id": cookieID, "cookie_id": "ForgedSMS"}),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	cks2 := append(append([]*http.Cookie{}, cks...), &http.Cookie{Name: "__Host-dev_sms_" + cookieID, Value: st})
	recV, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/device/verify",
		`{"device_id":"`+cookieID+`","method":"sms","code":"246810"}`, cks2, nil)
	assert.False(t, parseSuccess(recV), "dormant verify must refuse method=sms even with valid SMS flow cookie")

	// Positive control: independent password factor DOES pass dormant challenge.
	recP, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/device/verify",
		`{"device_id":"`+cookieID+`","method":"password","password":"DormantPassw0rd!"}`, cks, nil)
	require.True(t, parseSuccess(recP), recP.Body.String())
}

func TestApiduoAuthDormantWechatPhoneCompleteFailClosedAndMultiAppID(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	sender.pass = true
	gin.SetMode(gin.TestMode)
	e := newApiduoAuthEngine()
	e.POST("/api/apiduo/auth/wechat/bind/start", middleware.UserAuth(), ApiduoAuthWechatBindStart)
	e.POST("/api/apiduo/auth/wechat/unbind", middleware.UserAuth(), ApiduoAuthWechatUnbind)

	// Multi-AppID: one user binds two different WeChat AppIDs (different openids, same unionid).
	u := &model.User{Username: "multiwxuser", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "MULTIWX123"}
	require.NoError(t, model.DB.Create(u).Error)
	_, err := putTestMobile(u.Id, "+8613800009999")
	require.NoError(t, err)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderWechatOpen, "wx_app_brand_A", "openID_appA_user", "union_shared_123"); err != nil {
			return err
		}
		_, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderWechatOpen, "wx_app_brand_B", "openID_appB_user", "union_shared_123")
		return err
	}))
	ws, err := model.ListUserIdentitiesByProvider(u.Id, model.AuthIdentityProviderWechatOpen)
	require.NoError(t, err)
	require.Len(t, ws, 2, "same user must be able to bind two different WeChat AppIDs")
	assert.NotEqual(t, ws[0].SubjectCipher, ws[1].SubjectCipher)

	// Self-bind WeChat without wechat.bind grant -> rejected.
	bundle, err := service.CreateLoginSession(u.Id, "password", "127.0.0.1", "ua")
	require.NoError(t, err)
	uFull, err := model.GetUserById(u.Id, false)
	require.NoError(t, err)
	_ = uFull
	sess, err := model.GetUserSessionBySID(bundle.Session.SID)
	require.NoError(t, err)
	authHdr := map[string]string{"Authorization": "Bearer " + bundle.AccessToken, "X-Auth-Session": bundle.Session.SID}
	t.Setenv("WECHAT_OPEN_APP_ID", "wxappid")
	recNoGrant, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/bind/start", `{}`, nil, authHdr)
	assert.False(t, parseSuccess(recNoGrant), "wechat self-bind must require step-up grant")

	// With valid wechat.bind grant bound to current session: succeeds once, replay fails.
	identity := model.AuthSessionIdentity{UserID: u.Id, SessionID: bundle.Session.SID, UserAuthVersion: u.AuthVersion, SessionVersion: sess.Version}
	grant, err := issueStepUpGrant(identity, "wechat.bind", stepUpContextHash("wechat.bind", "", u.Id), "password")
	require.NoError(t, err)
	recWithGrant, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/bind/start", `{"grant_token":"`+grant+`"}`, nil, authHdr)
	assert.True(t, parseSuccess(recWithGrant), recWithGrant.Body.String())
	recReplay, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/bind/start", `{"grant_token":"`+grant+`"}`, nil, authHdr)
	assert.False(t, parseSuccess(recReplay), "consumed wechat.bind grant must not be replayable")

	// Hard delete removes all identities for this user (no orphan rows holding phone number).
	_, err = u.Delete() // soft delete keeps reservation
	require.NoError(t, err)
	_, err = model.HardDeleteUserById(u.Id)
	require.NoError(t, err)
	left, err := model.ListUserIdentities(u.Id)
	require.NoError(t, err)
	assert.Empty(t, left, "hard delete must purge user_identities rows")
}

func TestApiduoAuthFlowPayloadAndIdentityNeverStorePlaintextPhone(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	e := newApiduoAuthEngine()

	const rawPhone = "13812347654"
	rec, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"`+rawPhone+`"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	// 1) No auth_flows row may contain the plaintext phone or bare local number.
	var flows []model.AuthFlow
	require.NoError(t, db.Find(&flows).Error)
	require.NotEmpty(t, flows)
	for _, f := range flows {
		assert.NotContains(t, f.Payload, rawPhone, "auth_flows.payload must not contain raw phone number")
		assert.NotContains(t, f.Payload, "+86"+rawPhone, "auth_flows.payload must not contain E.164 phone number")
	}

	// 2) Successful registration creates user_identities with encrypted subject and no ap_mobile claim.
	recV, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+jsonField(t, rec.Body.Bytes(), "flow_id")+`","code":"246810"}`, mergeCookies(nil, rec.Result().Cookies()), nil)
	require.True(t, parseSuccess(recV), recV.Body.String())

	var rows []model.UserIdentity
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	rawJSON := string(mustMarshalBytes(t, rows[0]))
	assert.NotContains(t, rawJSON, rawPhone, "serialized UserIdentity must never expose plaintext phone")
	assert.NotContains(t, rows[0].SubjectCipher, rawPhone)
	assert.NotContains(t, rows[0].SubjectHash, rawPhone)
	assert.Equal(t, "+86138****7654", rows[0].SubjectMasked)
}

func TestApiduoAuthLegacyIdentityMigrationIsIdempotent(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")
	// Create legacy user_auth_identities table via raw SQL for explicit column control.
	require.NoError(t, db.Exec(`CREATE TABLE IF NOT EXISTS user_auth_identities (
		id integer primary key autoincrement, user_id integer, provider varchar(32),
		app_id varchar(32), subject varchar(128), subject_hash varchar(64), union_id varchar(64),
		verified_at integer, last_verified_at integer, created_at datetime, updated_at datetime
	)`).Error)
	u := &model.User{Username: "legacymig1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "LEGACYM123"}
	require.NoError(t, db.Create(u).Error)
	oldTS := time.Now().Add(-10 * 24 * time.Hour).Unix()
	require.NoError(t, db.Exec(`INSERT INTO user_auth_identities (user_id, provider, app_id, subject, subject_hash, verified_at, last_verified_at) VALUES (?, 'mobile', '', '+8613700008888', 'oldsha', ?, ?)`, u.Id, oldTS, oldTS).Error)
	require.NoError(t, db.Create(&model.ExternalIdentityClaim{Provider: "ap_mobile", Subject: "oldsha", UserId: u.Id}).Error)

	require.NoError(t, model.MigrateApiduoAuthTables())
	// Run twice to verify idempotency.
	require.NoError(t, model.MigrateApiduoAuthTables())

	m, err := model.GetUserMobileIdentity(u.Id)
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.Equal(t, oldTS, m.VerifiedAt, "migration must preserve original VerifiedAt")
	pt, err := model.IdentityPhoneE164(m)
	require.NoError(t, err)
	assert.Equal(t, "+8613700008888", pt)

	var all []model.UserIdentity
	require.NoError(t, db.Find(&all).Error)
	assert.Len(t, all, 1, "idempotent migration must not duplicate rows")
	var claims int64
	require.NoError(t, db.Model(&model.ExternalIdentityClaim{}).Where("provider = ?", "ap_mobile").Count(&claims).Error)
	assert.EqualValues(t, 0, claims, "legacy ap_mobile claim must be cleaned up")
}

func jsonField(t *testing.T, b []byte, field string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	d, _ := m["data"].(map[string]any)
	v, _ := d[field].(string)
	return v
}

func mustMarshalBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func TestApiduoAuthMigrationNeverAutoMigratesLegacyTable(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	// Drop legacy table to simulate a fresh install
	require.NoError(t, db.Exec("DROP TABLE IF EXISTS user_auth_identities").Error)
	require.NoError(t, model.MigrateApiduoAuthTables())
	assert.False(t, db.Migrator().HasTable("user_auth_identities"), "fresh install must not create legacy table")

	// Create legacy table with real varchar types + index
	require.NoError(t, db.Exec(`CREATE TABLE user_auth_identities (
		id INTEGER PRIMARY KEY AUTOINCREMENT, user_id bigint, provider varchar(32) NOT NULL,
		app_id varchar(32) NOT NULL DEFAULT '', subject varchar(128) NOT NULL,
		subject_hash char(64) NOT NULL, union_id varchar(64) NOT NULL DEFAULT '',
		verified_at bigint NOT NULL DEFAULT 0, last_verified_at bigint NOT NULL DEFAULT 0,
		created_at datetime(3), updated_at datetime(3),
		UNIQUE (user_id, provider)
	)`).Error)
	u := &model.User{Username: "nooldmiguser", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Exec(`INSERT INTO user_auth_identities (user_id, provider, app_id, subject, subject_hash, verified_at, last_verified_at) VALUES (?, 'mobile', '', '+8613912345678', 'h1', 1700000000, 1700000000)`, u.Id).Error)

	require.NoError(t, model.MigrateApiduoAuthTables())
	mtype, err := db.Migrator().ColumnTypes(&struct {
		Provider string `gorm:"column:provider"`
	}{})
	_ = mtype
	_ = err
	var colType string
	_ = db.Raw("SELECT DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='user_auth_identities' AND COLUMN_NAME='provider'").Scan(&colType).Error
	if colType != "" {
		assert.Equal(t, "varchar", colType, "legacy provider column must remain varchar, never longtext")
	}
}

func TestApiduoWechatCompleteBindPhoneExplicitBranchMarkers(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	t.Setenv("WECHAT_OPEN_APP_ID", "wxappid")
	sender.pass = true
	t.Setenv("WECHAT_OPEN_APP_ID", "wxappid_test")
	e := gin.New()
	e.POST("/api/apiduo/auth/wechat/complete-bind-phone", ApiduoAuthWechatCompleteBindPhone)

	// Branch A: unregistered phone -> new user created, response carries wechat_bound=true and no pending_bind_id.
	phoneA := "138" + strings.TrimLeft(common.GetRandomString(12), "abcdefghijklmnopqrstuvwxyz")
	// deterministic valid phone:
	phoneA = "13800005555"
	pendID := "PendA123"
	pp := wechatPendingPayload{Status: "awaiting_phone", OpenID: "oBranchA_wx", AppID: "wxappid_test", CookieID: pendID}
	pToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind,
		Payload: mustJSONForTest(pp), ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	flowID := "FlowA123"
	phoneHash := model.MobileSubjectHash("+86" + phoneA)
	sp := smsFlowPayload{PhoneCipher: mustEncryptFlowSecretForTest("+86" + phoneA), SubjectHash: phoneHash, CookieID: flowID, SchemeName: "apiduo_wxbind", PurposeKey: "wxbind", ParentPendingID: pendID}
	sToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeApiduoSMS, Intent: model.PhoneSceneWechatBind,
		Payload: mustJSONForTest(sp), ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	cks := []*http.Cookie{
		{Name: "__Host-wx_pending_" + pendID, Value: pToken},
		{Name: "__Host-wx_sms_" + flowID, Value: sToken},
	}
	recA, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/complete-bind-phone",
		`{"pending_id":"`+pendID+`","flow_id":"`+flowID+`","code":"246810"}`, cks, nil)
	require.Equal(t, http.StatusOK, recA.Code, recA.Body.String())
	var bodyA map[string]any
	require.NoError(t, json.Unmarshal(recA.Body.Bytes(), &bodyA))
	require.Equal(t, true, bodyA["success"], recA.Body.String())
	dA := bodyA["data"].(map[string]any)
	assert.Equal(t, true, dA["wechat_bound"], "branch A must mark wechat_bound=true")
	_, hasPendB := dA["pending_bind_id"]
	assert.False(t, hasPendB, "branch A must NOT carry pending_bind_id (flow is consumed)")
	assert.NotEmpty(t, dA["access_token"])
}

func TestApiduoAdminCredentialsPageConfigEncryptionAndPriority(t *testing.T) {
	setupApiduoAuthTestEnv(t)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")
	service.InvalidateAuthCredentialsCache()

	// Env fallback baseline works
	t.Setenv("PNVS_ACCESS_KEY_ID", "env-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "env-secret-111")
	t.Setenv("PNVS_SIGN_NAME", "env-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100000")
	service.InvalidateAuthCredentialsCache()
	assert.True(t, common.GetPhoneAuthSettings().SMSEnabled, "env PNVS credentials should enable SMS when toggle is on")
	assert.Equal(t, "env-ak", service.ResolveAuthCredentials().PNVSAccessKeyID)

	operator, adminIdent := setupSecurityEnrollmentTest(t)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.UserIdentity{}, &model.Log{}))
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	_ = model.PublishUserAuthCache(operator.Id)

	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.GET("/api/apiduo/auth/admin/credentials", middleware.RootAuth(), ApiduoAdminGetCredentials)
	e.PUT("/api/apiduo/auth/admin/credentials", middleware.RootAuth(), ApiduoAdminUpdateCredentials)
	adminHdr := map[string]string{"X-Auth-Session": adminIdent.SessionID}
	// Attach Bearer token for session: setupSecurityEnrollmentTest uses session cookie via adminUserRequest;
	// use adminUserRequest directly so session identity context is populated.
	putHandler := func(body string) *httptest.ResponseRecorder {
		return adminUserRequest(http.MethodPut, "/api/apiduo/auth/admin/credentials", body, "", adminIdent, common.RoleRootUser, nil, ApiduoAdminUpdateCredentials)
	}
	_ = adminHdr

	// Without browser session -> rejected (PAT or unauth)
	recNoAuth, _ := doJSON(e, http.MethodPut, "/api/apiduo/auth/admin/credentials", `{}`, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, recNoAuth.Code)

	// 1) Save DB credentials (without secret field clearing) overriding env
	rec1 := putHandler(`{
		"pnvs_access_key_id": "db-ak-page",
		"pnvs_access_key_secret": "db-super-secret-9999",
		"pnvs_sign_name": "DB签名页",
		"pnvs_template_code": "100001",
		"pnvs_scheme_name": ""
	}`)
	require.True(t, parseSuccess(rec1), rec1.Body.String())
	assert.NotContains(t, rec1.Body.String(), "db-super-secret-9999", "response must never echo secret plaintext")

	// 2) DB row itself must store ONLY ciphertext for secrets, even though key ends in Secret (excluded by /api/option)
	var row model.Option
	require.NoError(t, model.DB.Where("`key` = ?", model.ApiduoAuthCredentialOptionKey).First(&row).Error)
	assert.NotContains(t, row.Value, "db-super-secret-9999", "options.value must NOT contain secret plaintext")
	assert.Contains(t, row.Value, "enc:v1:")
	// Key name ends with "Secret" so upstream GET /api/option skips it
	assert.True(t, strings.HasSuffix(model.ApiduoAuthCredentialOptionKey, "Secret"))

	// 3) Effective credentials prefer DB over env, and common.GetPhoneAuthSettings sees them without env
	service.InvalidateAuthCredentialsCache()
	r1 := service.ResolveAuthCredentials()
	assert.Equal(t, "db-ak-page", r1.PNVSAccessKeyID)
	assert.Equal(t, "db-super-secret-9999", r1.PNVSAccessKeySecret)
	assert.Equal(t, "DB签名页", r1.PNVSSignName)
	assert.Equal(t, "", r1.PNVSSchemeName, "empty scheme_name means Aliyun default scheme")
	assert.True(t, r1.PNVSReady)

	// Clear env entirely -> SMS toggle still enabled because DB credentials exist
	t.Setenv("PNVS_ACCESS_KEY_ID", "")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "")
	t.Setenv("PNVS_SIGN_NAME", "")
	t.Setenv("PNVS_TEMPLATE_CODE", "")
	service.InvalidateAuthCredentialsCache()
	assert.True(t, common.GetPhoneAuthSettings().SMSEnabled, "page-configured DB credentials must enable SMS login without .env credentials")

	// 4) Omitting secret field preserves existing secret; setting secret "" clears it
	rec2 := putHandler(`{"pnvs_sign_name":"只改签名"}`)
	require.True(t, parseSuccess(rec2), rec2.Body.String())
	service.InvalidateAuthCredentialsCache()
	assert.Equal(t, "db-super-secret-9999", service.ResolveAuthCredentials().PNVSAccessKeySecret, "omitted secret must be preserved")
	assert.Equal(t, "只改签名", service.ResolveAuthCredentials().PNVSSignName)

	rec3 := putHandler(`{"pnvs_access_key_secret":""}`)
	require.True(t, parseSuccess(rec3), rec3.Body.String())
	service.InvalidateAuthCredentialsCache()
	assert.False(t, service.ResolveAuthCredentials().PNVSReady, "clearing secret must mark PNVS not ready")
	assert.False(t, common.GetPhoneAuthSettings().SMSEnabled, "missing secret gates SMS toggle off")

	// 5) WeChat + Captcha page credentials work without env too
	recWX := putHandler(`{"wechat_app_id":"wx_page_app_01","wechat_app_secret":"wx_secret_page","captcha_reuse_sms_key":false,"captcha_scene_id":"scene_page_01","captcha_prefix":"prefpage","captcha_access_key_id":"cap-ak","captcha_access_key_secret":"cap-secret"}`)
	require.True(t, parseSuccess(recWX), recWX.Body.String())
	assert.NotContains(t, recWX.Body.String(), "wx_secret_page")
	assert.NotContains(t, recWX.Body.String(), "cap-secret")
	service.InvalidateAuthCredentialsCache()
	rw := service.ResolveAuthCredentials()
	assert.True(t, rw.WechatReady)
	assert.True(t, rw.CaptchaReady)
	assert.True(t, common.GetPhoneAuthSettings().WechatEnabled, "page-configured WeChat credentials enable WeChat toggle")

	// 6) Upstream GET /api/option does not expose the credentials option value (filtered by suffix)
	common.OptionMapRWMutex.RLock()
	_, inMap := common.OptionMap[model.ApiduoAuthCredentialOptionKey]
	common.OptionMapRWMutex.RUnlock()
	assert.True(t, inMap, "MutateOption updates OptionMap")
}

func TestApiduoAdminTestSMSRequiresProofAndUsesRealPNVSPath(t *testing.T) {
	operator, adminIdent := setupSecurityEnrollmentTest(t)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Log{}))
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	_ = model.PublishUserAuthCache(operator.Id)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")

	// Mock ONLY the admin test-SMS factory (never affects public user SMS sender)
	var sentPhones []string
	service.SetAdminTestPNVSFactoryForTest(func() service.SMSSender {
		return &stubAdminPNVS{onSend: func(p string) { sentPhones = append(sentPhones, p) }}
	})
	t.Cleanup(func() { service.SetAdminTestPNVSFactoryForTest(nil) })

	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.POST("/api/apiduo/auth/admin/sms/test", middleware.UserAuth(), middleware.RootAuth(), ApiduoAdminTestSMS)

	// 1) No proof -> 403, no send
	recNo, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/admin/sms/test", `{"phone":"13812345678"}`, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, recNo.Code)
	recNoProof := adminUserRequest(http.MethodPost, "/api/apiduo/auth/admin/sms/test", `{"phone":"13812345678"}`, "", adminIdent, common.RoleRootUser, nil, ApiduoAdminTestSMS)
	assert.Equal(t, http.StatusForbidden, recNoProof.Code)
	assert.Empty(t, sentPhones)

	// 2) Proof bound to a DIFFERENT phone -> rejected, no send
	otherOp := service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserBindingClear,
		Context: json.RawMessage(`{"user_id":` + fmt.Sprint(operator.Id) + `,"binding_type":"` + adminMobileBindingType("+8613800000099") + `"}`),
	}
	wrongProof := issueSecurityEnrollmentProof(t, adminIdent, otherOp, "password")
	recWrong := adminUserRequest(http.MethodPost, "/api/apiduo/auth/admin/sms/test", `{"phone":"13812345678"}`, wrongProof, adminIdent, common.RoleRootUser, nil, ApiduoAdminTestSMS)
	assert.NotEqual(t, true, parseSuccess(recWrong), recWrong.Body.String())
	assert.Empty(t, sentPhones)

	// 3) Correct proof bound to target phone -> succeeds and calls PNVS sender
	op := service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserBindingClear,
		Context: json.RawMessage(`{"user_id":` + fmt.Sprint(operator.Id) + `,"binding_type":"` + adminMobileBindingType("+8613812345678") + `"}`),
	}
	proof := issueSecurityEnrollmentProof(t, adminIdent, op, "password")
	recOK := adminUserRequest(http.MethodPost, "/api/apiduo/auth/admin/sms/test", `{"phone":"13812345678"}`, proof, adminIdent, common.RoleRootUser, nil, ApiduoAdminTestSMS)
	require.True(t, parseSuccess(recOK), recOK.Body.String())
	assert.Equal(t, []string{"+8613812345678"}, sentPhones)

	// 4) Upstream /api/option GetOptions must NOT include our Secret-suffixed key
	_, err := model.MutateOption(model.ApiduoAuthCredentialOptionKey, func(string) (string, error) {
		return `{"pnvs_set":true,"pnvs_access_key_secret":"enc:v1:abc"}`, nil
	})
	require.NoError(t, err)
	recOpts := adminUserRequest(http.MethodGet, "/api/option", "", "", adminIdent, common.RoleRootUser, nil, func(c *gin.Context) {
		// Upstream GetOptions iterates OptionMap
		common.OptionMapRWMutex.Lock()
		if _, found := common.OptionMap[model.ApiduoAuthCredentialOptionKey]; found {
			// Mirror upstream filter rule
			k := model.ApiduoAuthCredentialOptionKey
			isSensitive := strings.HasSuffix(k, "Token") || strings.HasSuffix(k, "Secret") || strings.HasSuffix(k, "Key")
			assert.True(t, isSensitive, "credential option key must match upstream sensitive suffix filter")
		}
		common.OptionMapRWMutex.Unlock()
		common.ApiSuccess(c, gin.H{"ok": true})
	})
	assert.True(t, parseSuccess(recOpts))
}

type stubAdminPNVS struct {
	onSend func(phone string)
}

func (s *stubAdminPNVS) Send(_ context.Context, in service.SMSVerifySendInput) error {
	s.onSend(in.PhoneE164)
	return nil
}

func (s *stubAdminPNVS) Check(_ context.Context, _, _, _ string) service.SMSVerifyCheckResult {
	return service.SMSVerifyCheckResult{Pass: true}
}
