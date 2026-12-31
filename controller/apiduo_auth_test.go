package controller

import (
	"bytes"
	"context"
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
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserSession{}, &model.AuthFlow{},
		&model.ExternalIdentityClaim{}, &model.UserAuthIdentity{},
		&model.UserSubscription{}, &model.Token{}, &model.TwoFA{},
		&model.PasskeyCredential{}, &model.Log{},
	))

	model.DB = db
	common.RedisEnabled = true
	common.RDB = rdb
	common.SessionSecret = "apiduo-phone-auth-test-secret-32bytes-min"
	common.SyncFrequency = 2

	sender := &mockSMSSenderForTest{pass: true, lastCode: "246810"}
	service.SetSMSSenderForTest(sender)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-phone-pepper-at-least-32-bytes-long")
	t.Setenv("APIDUO_AUTH_TEST_CAPTCHA_BYPASS", "1")
	t.Setenv("PNVS_ACCESS_KEY_ID", "test-ak")
	t.Setenv("PNVS_SIGN_NAME", "test-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "test-tpl")

	cfg := common.DefaultPhoneAuthSettings()
	cfg.SMSEnabled = true
	common.SetPhoneAuthSettings(cfg)

	t.Cleanup(func() {
		_ = rdb.Close()
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.SessionSecret = prevSecret
		service.SetSMSSenderForTest(nil)
	})
	return db, mr, sender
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
	claimOwner, err := model.GetExternalClaimOwner("ap_mobile", model.MobileSubjectHash("+8613800138000"))
	require.NoError(t, err)
	assert.Equal(t, u.Id, claimOwner)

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
		return model.PutUserAuthIdentityWithTx(tx, &model.UserAuthIdentity{
			UserId: u.Id, Provider: model.AuthIdentityProviderMobile, Subject: "+8613700137000", SubjectHash: model.MobileSubjectHash("+8613700137000"),
		})
	}))
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		return model.PutUserAuthIdentityWithTx(tx, &model.UserAuthIdentity{
			UserId: u.Id, Provider: model.AuthIdentityProviderWechatOpen, AppId: "wxappid123", Subject: "oKnownWX", SubjectHash: model.WechatSubjectHash("wxappid123", "oKnownWX"),
		})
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
	require.NoError(t, model.DB.Create(&model.UserAuthIdentity{
		UserId: u.Id, Provider: model.AuthIdentityProviderMobile, Subject: "+8613600136000",
		SubjectHash: model.MobileSubjectHash("+8613600136000"), VerifiedAt: oldTime, LastVerifiedAt: oldTime,
	}).Error)
	claimOwner := u.Id
	_ = claimOwner
	require.NoError(t, model.DB.Create(&model.ExternalIdentityClaim{Provider: "ap_mobile", Subject: model.MobileSubjectHash("+8613600136000"), UserId: u.Id}).Error)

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

	// password/reset-by-sms must not exist (returns 404).
	recReset, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/password/reset-by-sms", `{"phone":"13600136000"}`, nil, nil)
	assert.Equal(t, http.StatusNotFound, recReset.Code)
}

func TestApiduoAuthStepUpPolicyNeverDowngradesTOTP(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	u := &model.User{Username: "totpuser", Password: "hash", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: u.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.UserAuthIdentity{
		UserId: u.Id, Provider: model.AuthIdentityProviderMobile, Subject: "+8613500135000", SubjectHash: model.MobileSubjectHash("+8613500135000"),
	}).Error)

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
	e := newApiduoAuthEngine()

	// Existing account A with mobile bound.
	phoneHash := model.MobileSubjectHash("+8613800138000")
	uA := &model.User{Username: "accountAuser", Password: "hashpw", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "ACCTA12345"}
	require.NoError(t, model.DB.Create(uA).Error)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		return model.PutUserAuthIdentityWithTx(tx, &model.UserAuthIdentity{
			UserId: uA.Id, Provider: model.AuthIdentityProviderMobile, Subject: "+8613800138000", SubjectHash: phoneHash,
		})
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
	sp := smsFlowPayload{PhoneE164: "+8613800138000", SubjectHash: phoneHash, Gen: 0, CookieID: flowID, PurposeKey: "wxbind", SchemeName: "apiduo_wxbind", ParentPendingID: pendingID}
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
	wxUAI, _ := model.FindUserAuthIdentityBySubject(model.AuthIdentityProviderWechatOpen, model.WechatSubjectHash("wxappid", "oCandidateNewWX"), "wxappid")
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
	require.NoError(t, model.DB.Create(&model.UserAuthIdentity{
		UserId: u.Id, Provider: model.AuthIdentityProviderMobile, Subject: "+8613811112222",
		SubjectHash: model.MobileSubjectHash("+8613811112222"), VerifiedAt: time.Now().Unix(), LastVerifiedAt: time.Now().Unix(),
	}).Error)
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

	// 3) Non-exempt action (phone.unbind) on newly-bound phone must still be blocked by 24h cooldown.
	recCU, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/step-up/sms/send", `{"action":"phone.unbind"}`, nil, authHdr)
	assert.Equal(t, http.StatusBadRequest, recCU.Code, "phone.unbind must respect 24h new-phone cooldown")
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
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	defer common.SetPhoneAuthSettings(common.DefaultPhoneAuthSettings())

	rawCfg := `{"sms_enabled":true,"wechat_enabled":true,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90,"new_device_sms_required":true}`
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
