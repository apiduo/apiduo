package controller

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newPolicySwitchEngine() *gin.Engine {
	e := newApiduoAuthEngine()
	e.POST("/api/apiduo/auth/wechat/pending/sms/send", ApiduoAuthWechatPendingSMSSend)
	return e
}

func seedWechatPendingForPolicyTest(t *testing.T, openID string) (string, string) {
	t.Helper()
	pendingID := "P" + common.GetRandomString(7)
	pp := wechatPendingPayload{
		Status: "awaiting_phone", OpenID: openID, AppID: "wxpolicytest",
		CookieID: pendingID,
	}
	tok, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind,
		Payload: mustJSONForTest(pp), ExpiresAt: time.Now().Add(10 * time.Minute),
	})
	require.NoError(t, err)
	return pendingID, tok
}

func TestApiduoPhoneAuthThreeSwitchesDefaultOffAnonymous(t *testing.T) {
	// Fresh struct defaults must have anonymous off and wechat bind-phone on.
	def := common.DefaultPhoneAuthSettings()
	assert.False(t, def.AnonymousPhoneLoginEnabled, "anonymous_phone_login_enabled must default to false")
	assert.True(t, def.WechatBindPhoneEnabled, "wechat_bind_phone_enabled must default to true")
	assert.True(t, def.SMSEnabled, "SMS service channel switch defaults on (still credential-gated)")

	db, _, _ := setupApiduoAuthTestEnv(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	// Seed stored settings with explicit anonymous=false (production target state).
	_, err := model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) {
		return `{"sms_enabled":true,"wechat_enabled":true,"wechat_bind_phone_enabled":true,"anonymous_phone_login_enabled":false,"mobile_register_enabled":true,"resend_cooldown_seconds":60,"daily_per_phone_limit":10,"daily_global_budget_count":2000,"dormant_days_threshold":90}`, nil
	})
	require.NoError(t, err)
	refreshPhoneAuthSettings()

	e := newPolicySwitchEngine()
	rec, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138000"}`, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "anonymous send must be refused with 403: "+rec.Body.String())
	assert.Contains(t, rec.Body.String(), "auth_method_disabled")
}

func TestApiduoAnonymousSwitchOffRejectsExistingFlowsButKeepsWechatBind(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	// Start with anonymous ON to mint a real login SMS flow.
	setPhoneAuthTestFlags(t, true, true, true)
	e := newPolicySwitchEngine()

	recSend, cookies := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138001"}`, nil, nil)
	require.Equal(t, http.StatusOK, recSend.Code, recSend.Body.String())
	var sent struct {
		Data struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recSend.Body.Bytes(), &sent))
	require.NotEmpty(t, sent.Data.FlowID)
	assert.Equal(t, 1, sender.sendCount)

	// Turn anonymous OFF mid-flight (wechat_bind_phone stays ON).
	setPhoneAuthTestFlags(t, true, true, false)

	// 1) New anonymous send refused and does NOT send SMS.
	recBlocked, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138002"}`, nil, nil)
	assert.Equal(t, http.StatusForbidden, recBlocked.Code)
	assert.Equal(t, 1, sender.sendCount, "no SMS may be sent when anonymous switch is off")

	// 2) Previously issued anonymous login flow is ALSO rejected at verify time.
	recVer, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		fmt.Sprintf(`{"flow_id":%q,"code":"246810"}`, sent.Data.FlowID), cookies, nil)
	assert.Equal(t, http.StatusForbidden, recVer.Code, recVer.Body.String())
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", model.MobileSubjectHash("+8613800138001"))
	require.NoError(t, err)
	assert.Nil(t, uai, "blocked anonymous verify must NOT create an account")

	// 3) Site-config does not advertise mobile tab or mobile_register_enabled.
	recSite, _ := doJSON(e, http.MethodGet, "/api/apiduo/auth/site-config", "", nil, nil)
	require.Equal(t, http.StatusOK, recSite.Code)
	assert.NotContains(t, recSite.Body.String(), `"mobile"`)
	assert.Contains(t, recSite.Body.String(), `"mobile_register_enabled":false`)

	// 4) WeChat pending phone binding STILL works (independent switch ON).
	pendingID, pToken := seedWechatPendingForPolicyTest(t, "oPolicyWX_A")
	wxCookies := []*http.Cookie{{Name: "__Host-wx_pending_" + pendingID, Value: pToken}}
	recWXSend, wxSMSCookies := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		fmt.Sprintf(`{"pending_id":%q,"phone":"13900139001"}`, pendingID), wxCookies, nil)
	require.Equal(t, http.StatusOK, recWXSend.Code, recWXSend.Body.String())
	var wxSent struct {
		Data struct {
			FlowID string `json:"flow_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recWXSend.Body.Bytes(), &wxSent))

	allCookies := append([]*http.Cookie{}, wxCookies...)
	allCookies = append(allCookies, wxSMSCookies...)
	recCB, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/complete-bind-phone",
		fmt.Sprintf(`{"pending_id":%q,"flow_id":%q,"code":"246810"}`, pendingID, wxSent.Data.FlowID), allCookies, nil)
	require.Equal(t, http.StatusOK, recCB.Code, recCB.Body.String())
	assert.Contains(t, recCB.Body.String(), `"wechat_bound":true`)
	assert.Contains(t, recCB.Body.String(), `"access_token"`)
}

func TestApiduoWechatBindPhoneSwitchOffBlocksPendingSMSAndForgedCookie(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	// anonymous OFF, wechat_bind_phone OFF, sms_enabled ON:
	setPhoneAuthTestFlags(t, true, false, false)
	e := newPolicySwitchEngine()

	pendingID, pToken := seedWechatPendingForPolicyTest(t, "oPolicyWX_B")
	cks := []*http.Cookie{{Name: "__Host-wx_pending_" + pendingID, Value: pToken}}
	rec, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		fmt.Sprintf(`{"pending_id":%q,"phone":"13900139009"}`, pendingID), cks, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, 0, sender.sendCount)

	// Without pending cookie (anonymous caller trying pending endpoint directly):
	recAnon, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		`{"pending_id":"Forged12","phone":"13900139009"}`, nil, nil)
	assert.NotEqual(t, http.StatusOK, recAnon.Code)
	assert.Equal(t, 0, sender.sendCount)
}

func TestApiduoWechatPendingSMSQuotaPerTicketAndPhonePrefixBlock(t *testing.T) {
	db, mr, sender := setupApiduoAuthTestEnv(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	setPhoneAuthTestFlags(t, true, true, false)
	// Block 170/171 prefixes as well.
	_, err := model.MutateOption(apiduoPhoneOptionKey, func(cur string) (string, error) {
		var c common.PhoneAuthSettings
		_ = common.Unmarshal([]byte(cur), &c)
		c.BlockVirtualPrefixes = []string{"170", "171"}
		b, _ := common.Marshal(c)
		return string(b), nil
	})
	require.NoError(t, err)
	refreshPhoneAuthSettings()
	e := newPolicySwitchEngine()

	// 1) Blocked prefix 170 on WeChat bind: refused with 400 phone_prefix_blocked, 0 SMS sent.
	p1, tk1 := seedWechatPendingForPolicyTest(t, "oPolicyWX_C1")
	cks1 := []*http.Cookie{{Name: "__Host-wx_pending_" + p1, Value: tk1}}
	rec170, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		fmt.Sprintf(`{"pending_id":%q,"phone":"17012345678"}`, p1), cks1, nil)
	assert.Equal(t, http.StatusBadRequest, rec170.Code, rec170.Body.String())
	assert.Contains(t, rec170.Body.String(), "phone_prefix_blocked")
	assert.Equal(t, 0, sender.sendCount, "blocked prefix must not send SMS")

	// 2) Per-ticket cap of 3 SMS messages across DIFFERENT phone numbers:
	// clear cooldown key between sends to prove the cap itself (not cooldown) stops the 4th send.
	phones := []string{"13800138101", "13800138102", "13800138103", "13800138104"}
	for i, ph := range phones {
		mr.Del("sms:wxpend:cd:" + p1)
		// Also bypass global cooldown/IP for clean unit boundary of ticket quota.
		mr.Del("sms:cooldown:" + service.PhoneSchemeWxBind + ":" + PhoneHashForLimitTest(ph))
		recS, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
			fmt.Sprintf(`{"pending_id":%q,"phone":%q}`, p1, ph), cks1, nil)
		if i < 3 {
			require.Equal(t, http.StatusOK, recS.Code, fmt.Sprintf("send #%d should succeed: %s", i+1, recS.Body.String()))
		} else {
			assert.Equal(t, http.StatusTooManyRequests, recS.Code, "4th send on same pending ticket must be capped")
			assert.Contains(t, recS.Body.String(), "sms_limit_exceeded")
		}
	}
	assert.Equal(t, 3, sender.sendCount, "only 3 real SMS calls must happen per WeChat pending ticket")

	// A DIFFERENT pending ticket is not penalized by ticket #1's quota (global IP hourly still applies).
	p2, tk2 := seedWechatPendingForPolicyTest(t, "oPolicyWX_C2")
	cks2 := []*http.Cookie{{Name: "__Host-wx_pending_" + p2, Value: tk2}}
	recOther, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		fmt.Sprintf(`{"pending_id":%q,"phone":"13800138105"}`, p2), cks2, nil)
	assert.Equal(t, http.StatusOK, recOther.Code, recOther.Body.String())
}

func PhoneHashForLimitTest(ph string) string {
	return service.PhoneHashForRateLimit("+86" + ph)
}

func TestApiduoSMSMasterSwitchCutsAllSMSIncludingWechatBind(t *testing.T) {
	_, _, sender := setupApiduoAuthTestEnv(t)
	// Master SMS off, both sub-switches on:
	setPhoneAuthTestFlags(t, false, true, true)
	e := newPolicySwitchEngine()

	p, tk := seedWechatPendingForPolicyTest(t, "oPolicyWX_Master")
	rec, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/wechat/pending/sms/send",
		fmt.Sprintf(`{"pending_id":%q,"phone":"13800138999"}`, p),
		[]*http.Cookie{{Name: "__Host-wx_pending_" + p, Value: tk}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "SMS master off must refuse bind SMS too")

	rec2, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13800138999"}`, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec2.Code)
	assert.Equal(t, 0, sender.sendCount)
}
