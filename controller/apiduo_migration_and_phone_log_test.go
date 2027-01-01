package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func createMigrationUser(t *testing.T, passwordPlain string) (*model.User, model.AuthSessionIdentity) {
	t.Helper()
	hashed, err := common.HashAccountPassword(passwordPlain)
	require.NoError(t, err)
	u := &model.User{
		Username:    "legacypw_" + common.GetRandomString(6),
		Password:    hashed,
		AffCode:     strings.ToUpper(common.GetRandomString(10)),
		DisplayName: "User ABCD",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		Quota:       5000,
	}
	require.NoError(t, model.DB.Create(u).Error)
	sess := &model.UserSession{
		SID:             "sid_" + common.GetRandomString(16),
		UserID:          u.Id,
		Version:         1,
		UserAuthVersion: 1,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     common.GetRandomString(32),
		LoginMethod:     "password",
		CreatedAt:       time.Now().Unix(),
		LastActiveAt:    time.Now().Unix(),
		ExpiresAt:       time.Now().Add(24 * time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(sess).Error)
	return u, model.AuthSessionIdentity{
		UserID: u.Id, SessionID: sess.SID, UserAuthVersion: 1, SessionVersion: 1,
	}
}

func sessionCtx(c *gin.Context, ident model.AuthSessionIdentity) {
	c.Set("id", ident.UserID)
	c.Set("use_access_token", false)
	c.Set("session_id", ident.SessionID)
	c.Set("auth_version", ident.UserAuthVersion)
	c.Set("session_version", ident.SessionVersion)
}

func makeBindGrant(t *testing.T, ident model.AuthSessionIdentity, action, phone string) string {
	t.Helper()
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   model.AuthFlowPurposeStepUpGrant,
		UserId:    ident.UserID,
		SessionId: ident.SessionID,
		Payload: authMarshalJSON(stepUpGrantPayload{
			Action: action, ContextHash: stepUpContextHash(action, phone, ident.UserID), Method: "password",
			UserAuthVersion: ident.UserAuthVersion, SessionVersion: ident.SessionVersion,
		}),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	return token
}

func callSessionSMSAndBind(t *testing.T, sendScene, phone string, bindPath string, ident model.AuthSessionIdentity, sender *mockSMSSenderForTest) *httptest.ResponseRecorder {
	t.Helper()
	rc := httptest.NewRecorder()
	gc, _ := gin.CreateTestContext(rc)
	gc.Request = httptest.NewRequest(http.MethodPost, "/api/apiduo/auth/phone/sms/send", bytes.NewBufferString(`{"phone":"`+phone+`","scene":"`+sendScene+`"}`))
	gc.Request.Header.Set("Content-Type", "application/json")
	gc.Request.Host = "localhost"
	gc.Request.Header.Set("Origin", "http://localhost")
	sessionCtx(gc, ident)
	ApiduoAuthPhoneSMSSend(gc)
	require.Equal(t, http.StatusOK, rc.Code, "send session sms failed: "+rc.Body.String())

	var sendBody struct {
		Data struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rc.Body.Bytes(), &sendBody))
	require.NotEmpty(t, sendBody.Data.FlowID)

	action := "phone.bind"
	if bindPath == "/api/apiduo/auth/phone/rebind" {
		action = "phone.rebind"
	}
	phoneE164, err := model.NormalizePhoneE164(phone)
	require.NoError(t, err)
	grant := makeBindGrant(t, ident, action, phoneE164)
	// Extract HttpOnly Cookie token from send response Set-Cookie header:
	var smsCookie *http.Cookie
	for _, c := range rc.Result().Cookies() {
		if strings.HasSuffix(c.Name, "sms_flow_"+sendBody.Data.FlowID) {
			smsCookie = c
		}
	}
	require.NotNil(t, smsCookie, "Set-Cookie for sms_flow missing in: %v", rc.Header().Values("Set-Cookie"))

	rcb := httptest.NewRecorder()
	gcb, _ := gin.CreateTestContext(rcb)
	gcb.Request = httptest.NewRequest(http.MethodPost, bindPath, bytes.NewBufferString(`{"grant_token":"`+grant+`","flow_id":"`+sendBody.Data.FlowID+`","code":"246810"}`))
	gcb.Request.Header.Set("Content-Type", "application/json")
	gcb.Request.Host = "localhost"
	gcb.Request.Header.Set("Origin", "http://localhost")
	gcb.Request.AddCookie(smsCookie)
	sessionCtx(gcb, ident)
	_ = sender
	if bindPath == "/api/apiduo/auth/phone/rebind" {
		ApiduoAuthPhoneRebind(gcb)
	} else {
		ApiduoAuthPhoneBind(gcb)
	}
	return rcb
}

func TestFirstBindKeepsSessionAndRebindRevokesAllSessions(t *testing.T) {
	_, mr, sender := setupApiduoAuthTestEnv(t)
	_ = mr
	setPhoneAuthTestFlags(t, true, true, false) // anonymous SMS login OFF, but phone binding MUST work!
	sender.pass = true
	sender.lastCode = "246810"
	sender.err = nil

	u, ident := createMigrationUser(t, "LegacyPass!2026")
	// Second session for same user:
	otherSess := &model.UserSession{
		SID: "sid_other_" + common.GetRandomString(10), UserID: u.Id, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: "rh2", LoginMethod: "password",
		CreatedAt: time.Now().Unix(), LastActiveAt: time.Now().Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(otherSess).Error)

	recBind := callSessionSMSAndBind(t, "bind", "13911112222", "/api/apiduo/auth/phone/bind", ident, sender)
	require.Equal(t, http.StatusOK, recBind.Code, recBind.Body.String())
	assert.Contains(t, recBind.Body.String(), `"next_step":"bound_continue"`, recBind.Body.String())
	assert.Contains(t, recBind.Body.String(), `"access_token":"`)

	// Verify current session stays active with bumped auth_version, other session revoked:
	uAfter, _ := model.GetUserById(u.Id, true)
	assert.Equal(t, int64(2), uAfter.AuthVersion)
	var curSess model.UserSession
	require.NoError(t, model.DB.Where("sid = ?", ident.SessionID).First(&curSess).Error)
	assert.Equal(t, model.UserSessionStatusActive, curSess.Status)
	assert.Equal(t, int64(2), curSess.UserAuthVersion)
	assert.Equal(t, int64(2), curSess.Version)

	var oth model.UserSession
	require.NoError(t, model.DB.Where("sid = ?", otherSess.SID).First(&oth).Error)
	assert.Equal(t, model.UserSessionStatusRevoked, oth.Status, "other sessions must be revoked when phone changes")

	// Display name updated to masked phone (not raw phone):
	var uFresh model.User
	require.NoError(t, model.DB.Select("id, display_name, username").First(&uFresh, u.Id).Error)
	assert.Equal(t, "139****2222", uFresh.DisplayName)
	assert.NotContains(t, uFresh.Username, "13911112222")

	// Now Rebind phone (backdate verified_at past 24h cooldown for step-up/bind):
	require.NoError(t, model.DB.Model(&model.UserIdentity{}).Where("user_id = ? AND provider = ?", u.Id, model.AuthIdentityProviderMobile).
		Update("verified_at", time.Now().Add(-48*time.Hour).Unix()).Error)
	ident2 := model.AuthSessionIdentity{
		UserID: u.Id, SessionID: curSess.SID, UserAuthVersion: curSess.UserAuthVersion, SessionVersion: curSess.Version,
	}
	recRebind := callSessionSMSAndBind(t, "phone_rebind", "13911113333", "/api/apiduo/auth/phone/rebind", ident2, sender)
	require.Equal(t, http.StatusOK, recRebind.Code, recRebind.Body.String())
	assert.Contains(t, recRebind.Body.String(), `"next_step":"relogin_required"`, "rebinding existing phone must still force re-login")

	activeCnt, err := model.CountActiveUserSessions(u.Id, time.Now().Unix())
	require.NoError(t, err)
	assert.Equal(t, int64(0), activeCnt, "all sessions revoked after rebind")
}

func TestPasswordLoginRetirementSwitchWithoutEnumeration(t *testing.T) {
	setupApiduoAuthTestEnv(t)
	setPhoneAuthTestFlags(t, true, true, true)

	uUnbound, _ := createMigrationUser(t, "LegacyPass!2026")
	uBound, _ := createMigrationUser(t, "LegacyPass!2026")
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := model.PutUserIdentityWithTx(tx, uBound.Id, model.AuthIdentityProviderMobile, "", "+8613800998877", "")
		return err
	}))

	engine := gin.New()
	engine.POST("/api/user/login", func(c *gin.Context) { Login(c) })
	postLogin := func(username, pwd string) *httptest.ResponseRecorder {
		rec, _ := doJSON(engine, http.MethodPost, "/api/user/login",
			`{"username":"`+username+`","password":"`+pwd+`"}`, nil, map[string]string{"Origin": "http://example.com", "Host": "example.com"})
		return rec
	}

	// 1) Default (switch off): both can password login:
	setMigrationSwitches(t, false, false)
	rec := postLogin(uBound.Username, "LegacyPass!2026")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"success":true`)

	// 2) Enable retirement switch:
	setMigrationSwitches(t, true, true)

	// Unbound legacy user can still password-login (boat ticket to bind phone):
	recU := postLogin(uUnbound.Username, "LegacyPass!2026")
	require.Equal(t, http.StatusOK, recU.Code, recU.Body.String())
	assert.Contains(t, recU.Body.String(), `"access_token"`, "unbound account must still get token with password so it can bind phone")

	// Bound user with CORRECT password -> 403 PASSWORD_LOGIN_MIGRATED, no session token issued:
	recB := postLogin(uBound.Username, "LegacyPass!2026")
	require.Equal(t, http.StatusForbidden, recB.Code, recB.Body.String())
	assert.Contains(t, recB.Body.String(), "PASSWORD_LOGIN_MIGRATED")
	assert.NotContains(t, recB.Body.String(), "access_token")

	// Bound user with WRONG password -> generic wrong-password error (no PASSWORD_LOGIN_MIGRATED leak):
	recBW := postLogin(uBound.Username, "WrongPassword!123")
	assert.NotContains(t, recBW.Body.String(), "PASSWORD_LOGIN_MIGRATED", "must not leak migration status when password is wrong")

	// Nonexistent username -> also no PASSWORD_LOGIN_MIGRATED:
	recNX := postLogin("nonexistent_user_9999", "WrongPassword!123")
	assert.NotContains(t, recNX.Body.String(), "PASSWORD_LOGIN_MIGRATED")

	// 3) Bound user CAN still sign in via phone SMS (when anonymous SMS login is ON):
	eSMS := newApiduoAuthEngine()
	recS, ckS := doJSON(eSMS, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800998877"}`, nil, map[string]string{"Origin": "http://example.com", "Host": "example.com"})
	require.Equal(t, http.StatusOK, recS.Code, recS.Body.String())
	var sBody struct {
		Data struct{ FlowID string `json:"flow_id"` } `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recS.Body.Bytes(), &sBody))
	recV, _ := doJSON(eSMS, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+sBody.Data.FlowID+`","code":"246810"}`, ckS, map[string]string{"Origin": "http://example.com", "Host": "example.com"})
	require.Equal(t, http.StatusOK, recV.Code, recV.Body.String())
	assert.Contains(t, recV.Body.String(), `"access_token"`, "phone SMS login must remain open for bound users")
}

func setMigrationSwitches(t *testing.T, legacyMig, pwUnboundOnly bool) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}))
	_, err := model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) {
		c := common.DefaultPhoneAuthSettings()
		if cur != "" {
			_ = common.Unmarshal([]byte(cur), &c)
		}
		c.SMSEnabled = true
		c.WechatEnabled = true
		c.WechatBindPhoneEnabled = true
		c.AnonymousPhoneLoginEnabled = true
		c.LegacyPasswordMigrationEnabled = legacyMig
		c.PasswordLoginLegacyUnboundOnly = pwUnboundOnly
		b, mErr := common.Marshal(c)
		return string(b), mErr
	})
	require.NoError(t, err)
	refreshPhoneAuthSettings()
}

func TestUsernameCannotBeSetToPhoneAndDisplayNameSafe(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	_ = db
	u := &model.User{Username: "13812345678", Password: "hashed", DisplayName: "Phone Name", Status: 1}
	err := model.DB.Create(u).Error
	require.ErrorIs(t, err, model.ErrUsernameCannotBePhone, "creating user with raw phone username must be rejected")

	u2 := &model.User{Username: "+8613912345678", Password: "hashed", Status: 1}
	err2 := model.DB.Create(u2).Error
	require.ErrorIs(t, err2, model.ErrUsernameCannotBePhone)

	// Normal random username still works:
	u3 := &model.User{Username: "uAbCdEfGh", Password: "hashed", Status: 1, AffCode: "AFF1234567"}
	require.NoError(t, model.DB.Create(u3).Error)
	require.NoError(t, model.DB.Model(u3).Update("username", "uUpdated123").Error)
	require.ErrorIs(t, model.DB.Model(u3).Update("username", "13912345678").Error, model.ErrUsernameCannotBePhone)

	// Existing legacy user renamed via UpdateSelf-like path also blocked:
	require.ErrorIs(t, model.DB.Model(&model.User{}).Where("id = ?", u3.Id).Update("username", "13800001111").Error, model.ErrUsernameCannotBePhone)

	// CreatePhoneUserWithTx sets display_name to masked phone by default:
	var created *model.User
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		uu, err := model.CreatePhoneUserWithTx(tx, "+8613655558888")
		if err == nil {
			created = uu
		}
		return err
	}))
	require.NotNil(t, created)
	assert.Equal(t, "136****8888", created.DisplayName)
	assert.NotEqual(t, "13655558888", created.Username)
	_ = service.ErrSMSAuthUnavailable
}

func TestPasswordLoginRetirementBlocksMidChallengeAndPreservesWeChat(t *testing.T) {
	db, _, _ := setupApiduoAuthTestEnv(t)
	setPhoneAuthTestFlags(t, true, true, false)
	setMigrationSwitches(t, true, true)

	// User WITH enabled 2FA:
	u, _ := createMigrationUser(t, "LegacyPass!2026")
	require.NoError(t, db.Create(&model.TwoFA{UserId: u.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	// Bind phone AFTER password factor passed (or admin enables retirement mid-challenge):
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderMobile, "", "+8613700112233", "")
		return err
	}))

	// Step 1: password already verified -> StartLoginVerification returns MFA challenge (require_verification).
	// Then retire check must ALSO run on CompleteLoginVerification before issuing session!
	// Simulate Login with 2FA (before binding it would return challenge): if password retirement is ON and already bound,
	// StartLoginVerification blocks immediately at 403 (before MFA). Also verify CompleteLoginVerification defense-in-depth directly:
	challenge, err := service.StartLoginVerification(u, "password", nil)
	require.ErrorIs(t, err, model.ErrPasswordLoginMigrated)
	require.Nil(t, challenge)

	// Now simulate an outstanding login-verification flow minted BEFORE user bound phone:
	flowToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeLoginVerification,
		UserId:  u.Id,
		Payload: `{"auth_version":1,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	vf, err := service.RequireLoginVerification(flowToken, service.VerificationMethodTwoFA)
	require.NoError(t, err)

	// CompleteLoginVerification must refuse to create session for password-originated flow on retired account:
	_, _, err = service.CompleteLoginVerification(flowToken, vf, service.VerificationMethodTwoFA, "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrPasswordLoginMigrated, "outstanding password MFA flow must also be blocked once phone is bound")
	activeCnt, _ := model.CountActiveUserSessions(u.Id, time.Now().Unix())
	assert.Equal(t, int64(1), activeCnt, "no new user_sessions row created for blocked MFA flow (only the 1 fixture session exists)")

	// Non-password login methods (e.g. "wechat", "sms") MUST NOT be blocked by CheckPasswordLoginAllowed:
	u2, _ := createMigrationUser(t, "SomePass!123")
	chW, errW := service.StartLoginVerification(u2, "wechat", nil)
	// u2 has password set so StartLoginVerification checks verification methods; with no 2FA it returns nil challenge and nil error:
	require.NoError(t, errW)
	assert.Nil(t, chW)
}
