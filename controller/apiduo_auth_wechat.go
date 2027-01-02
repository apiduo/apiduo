package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type wechatStartPayload struct {
	Origin          string `json:"origin"`
	CookieID        string `json:"cookie_id"`
	BizKind         string `json:"biz_kind"` // login | dormant_wechat | self_bind
	DeviceParentID  string `json:"device_parent_id,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
}

type wechatTicketPayload struct {
	Origin          string `json:"origin"`
	OpenID          string `json:"openid"`
	UnionID         string `json:"unionid"`
	AppID           string `json:"appid"`
	BizKind         string `json:"biz_kind"`
	CookieID        string `json:"cookie_id"`
	VerifierSHA256  string `json:"verifier_sha256"`
	DeviceParentID  string `json:"device_parent_id,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
}

type handoffPayload struct {
	OpenID         string `json:"openid"`
	UnionID        string `json:"unionid"`
	AppID          string `json:"appid"`
	CookieID       string `json:"cookie_id"`
	DeviceParentID string `json:"device_parent_id,omitempty"`
}

type wechatPendingPayload struct {
	Status         string `json:"status"`                // awaiting_phone | awaiting_login | awaiting_confirmation
	OriginKind     string `json:"origin_kind,omitempty"` // phone_merge | self_bind
	OpenID         string `json:"openid,omitempty"`
	UnionID        string `json:"unionid,omitempty"`
	AppID          string `json:"appid,omitempty"`
	ExpectedUserID int    `json:"expected_user_id,omitempty"`
	AuthVersion    int64  `json:"auth_version,omitempty"`
	CookieID       string `json:"cookie_id"`
}

func buildWechatAuthURL(c *gin.Context, state string) string {
	withSandboxContext(c)
	if service.IsAuthSandboxContext(c.Request.Context()) {
		return strings.TrimRight(requestOriginForCallback(c), "/") + "/api/apiduo/auth/wechat/sandbox-qr?state=" + url.QueryEscape(state)
	}
	appID := service.WechatAppIDFromEnv()
	q := url.Values{}
	q.Set("appid", appID)
	q.Set("redirect_uri", service.WechatRedirectURIForContext(c.Request.Context(), requestOriginForCallback(c)))
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_login")
	q.Set("state", state)
	return "https://open.weixin.qq.com/connect/qrconnect?" + q.Encode() + "#wechat_redirect"
}

// ApiduoAuthWechatSandboxQR renders a local mock QR-confirm page that mints a one-time
// WeChat authorization code and redirects to the REAL /wechat/callback handler, so the
// entire ticket -> redeem -> handoff pipeline executes unchanged.
func ApiduoAuthWechatSandboxQR(c *gin.Context) {
	if !withSandboxContext(c) {
		c.Status(http.StatusNotFound)
		return
	}
	state := strings.TrimSpace(c.Query("state"))
	if state == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	if _, err := model.GetAuthFlow(state, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatStart}); err != nil {
		writeWechatErrorHTML(c, "Sandbox QR session expired. Please return to the login page and start again.")
		return
	}
	openIDParam := strings.TrimSpace(c.Query("openid"))
	if len(openIDParam) > 64 || strings.ContainsAny(openIDParam, "<>'\"` \t\r\n") {
		openIDParam = ""
	}
	if strings.TrimSpace(c.Query("confirm")) == "1" {
		code := service.MintSandboxWechatCode(openIDParam)
		callbackURL := strings.TrimRight(requestOriginForCallback(c), "/") + "/api/apiduo/auth/wechat/callback?state=" + url.QueryEscape(state) + "&code=" + url.QueryEscape(code)
		c.Redirect(http.StatusFound, callbackURL)
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.String(http.StatusOK, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>WeChat Sandbox Login</title></head><body style="margin:0;font-family:system-ui,-apple-system,sans-serif;background:#f3f4f6;display:flex;align-items:center;justify-content:center;min-height:100vh"><div style="background:#fff;border-radius:16px;padding:32px;max-width:400px;width:90%;box-shadow:0 10px 30px rgba(0,0,0,.08)"><div style="text-align:center"><div style="display:inline-block;padding:4px 10px;border-radius:999px;background:#fef3c7;color:#92400e;font-size:12px;font-weight:600;margin-bottom:14px">SANDBOX 联调模式 · 非真实微信</div><h2 style="margin:0 0 8px;font-size:20px">模拟微信扫码登录</h2></div><p style="color:#6b7280;font-size:13px;line-height:1.6;margin:0 0 16px">此页代替微信官方确认页，点击确认后会走完整的真实回调、票据与登录交接链路。</p><form method="GET" action="/api/apiduo/auth/wechat/sandbox-qr" style="margin:0"><input type="hidden" name="state" value="`+htmlEscapeText(state)+`"><input type="hidden" name="confirm" value="1"><label style="display:block;font-size:12px;color:#4b5563;margin-bottom:6px">模拟微信 OpenID（留空=随机新微信；填相同值=同一个微信再次扫码）</label><input name="openid" value="`+htmlEscapeText(openIDParam)+`" placeholder="例如：wx_test_user_001" style="box-sizing:border-box;width:100%;padding:10px 12px;border:1px solid #d1d5db;border-radius:8px;font-size:14px;margin-bottom:16px"><button type="submit" style="width:100%;background:#16a34a;color:#fff;border:none;padding:12px 16px;border-radius:10px;font-weight:600;font-size:15px;cursor:pointer">确认以该微信身份继续</button></form></div></body></html>`)
}

func writeWechatErrorHTML(c *gin.Context, message string) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.String(http.StatusOK, `<!doctype html><html><head><meta charset="utf-8"><title>WeChat Login</title></head><body style="font-family:system-ui,-apple-system,sans-serif;padding:48px;text-align:center;color:#333"><h3>WeChat sign-in incomplete</h3><p>`+htmlEscapeText(message)+`</p><p style="color:#888;font-size:13px">Please close this page and start again from the original website.</p></body></html>`)
}

func htmlEscapeText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func ApiduoAuthWechatStart(c *gin.Context) {
	withSandboxContext(c)
	refreshPhoneAuthSettings()
	if !wechatAvailableForRequest(c) {
		writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
		return
	}
	if !service.WechatProxyEnabledForHost(c.Request.Host) && service.WechatAppIDForContext(c.Request.Context()) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("WeChat login is not configured"))
		return
	}
	var req struct {
		Intent   string `json:"intent"`
		DeviceID string `json:"device_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if service.WechatProxyEnabledForHost(c.Request.Host) {
		startWechatViaProxy(c, req.Intent, req.DeviceID, "", nil)
		return
	}
	if req.Intent == "" {
		req.Intent = "login"
	}
	if req.Intent != "login" && req.Intent != "dormant_wechat" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid intent"))
		return
	}
	if req.Intent == "dormant_wechat" {
		_, _, _, ok := getStepChallengeFromRequest(c, req.DeviceID)
		if !ok {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
	}
	origin := brandPublicOriginForRequest(c)
	cookieID, err := randomCookieID()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pl := wechatStartPayload{Origin: origin, CookieID: cookieID, BizKind: req.Intent, DeviceParentID: req.DeviceID}
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeWechatStart, Intent: req.Intent,
		Payload: authMarshalJSON(pl), ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_flow_"+cookieID, token, 300, true)
	writeAuthFlowSuccess(c, gin.H{"auth_url": buildWechatAuthURL(c, token), "wx_cid": cookieID, "expires_in": 300})
}

func ApiduoAuthWechatCallback(c *gin.Context) {
	withSandboxContext(c)
	if service.WechatProxyEnabledForHost(c.Request.Host) {
		writeWechatErrorHTML(c, "This domain uses central WeChat sign-in; please start from the website login page.")
		return
	}
	if !wechatAvailableForRequest(c) {
		writeWechatErrorHTML(c, "WeChat login is currently disabled on this site.")
		return
	}
	state := strings.TrimSpace(c.Query("state"))
	code := strings.TrimSpace(c.Query("code"))
	if state == "" || code == "" {
		writeWechatErrorHTML(c, "Missing callback parameters. Please scan again.")
		return
	}
	flow, err := model.GetAuthFlow(state, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatStart})
	if err != nil {
		writeWechatErrorHTML(c, "Login request expired. Please return to the website and scan again.")
		return
	}
	var startPl wechatStartPayload
	if common.Unmarshal([]byte(flow.Payload), &startPl) != nil || startPl.Origin == "" {
		writeWechatErrorHTML(c, "Invalid login request state.")
		return
	}
	ident, err := service.FetchWechatIdentity(c.Request.Context(), code)
	if err != nil || ident.OpenID == "" {
		writeWechatErrorHTML(c, "WeChat authorization failed. Please scan again.")
		return
	}
	ticketToken := ""
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{
			{Token: state, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatStart}},
		}); err != nil {
			return err
		}
		tp := wechatTicketPayload{
			Origin: startPl.Origin, OpenID: ident.OpenID, UnionID: ident.UnionID, AppID: ident.AppID,
			BizKind: startPl.BizKind, CookieID: startPl.CookieID, VerifierSHA256: hexSHA256(state),
			DeviceParentID: startPl.DeviceParentID, ParentPendingID: startPl.ParentPendingID,
		}
		t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeWechatExchange, Intent: "exchange",
			Payload: authMarshalJSON(tp), ExpiresAt: time.Now().Add(60 * time.Second),
		})
		ticketToken = t
		return err
	})
	if err != nil {
		writeWechatErrorHTML(c, "Login state changed. Please scan again.")
		return
	}
	origin := strings.TrimRight(startPl.Origin, "/")
	redeemPath := "/api/apiduo/auth/wechat/redeem"
	if startPl.BizKind == "self_bind" {
		redeemPath = "/api/apiduo/auth/wechat/bind/redeem"
	}
	c.Redirect(http.StatusFound, origin+redeemPath+"?tid="+url.QueryEscape(ticketToken))
}

func hexSHA256(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func subtleHexEqual(a, b string) bool {
	if len(a) != len(b) || a == "" {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func redeemTicketForOrigin(c *gin.Context) (*wechatTicketPayload, bool) {
	withSandboxContext(c)
	tid := strings.TrimSpace(c.Query("tid"))
	if tid == "" || len(tid) > 200 {
		writeWechatErrorHTML(c, "Missing ticket. Please start sign-in again.")
		return nil, false
	}
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatExchange, Intent: "exchange"}
	flow, err := model.GetAuthFlow(tid, match)
	if err != nil {
		writeWechatErrorHTML(c, "Ticket expired or already used. Please scan again.")
		return nil, false
	}
	var pl wechatTicketPayload
	if common.Unmarshal([]byte(flow.Payload), &pl) != nil || !validCookieID(pl.CookieID) {
		writeWechatErrorHTML(c, "Invalid ticket payload.")
		return nil, false
	}
	if brandPublicOriginForRequest(c) != strings.TrimRight(pl.Origin, "/") {
		writeWechatErrorHTML(c, "Origin site mismatch; cross-site redemption blocked.")
		return nil, false
	}
	cookieVal := readApiduoCookie(c, "__Host-wx_flow_"+pl.CookieID)
	if cookieVal == "" || !subtleHexEqual(hexSHA256(cookieVal), pl.VerifierSHA256) {
		writeWechatErrorHTML(c, "Browser session check failed. Please finish sign-in in the same browser where you started.")
		return nil, false
	}
	if err := model.ConsumeAuthFlowRowsWithTx(model.DB, []model.AuthFlowConsumeSpec{{Token: tid, Match: match}}); err != nil {
		writeWechatErrorHTML(c, "Ticket already consumed. Please scan again.")
		return nil, false
	}
	return &pl, true
}

func ApiduoAuthWechatRedeem(c *gin.Context) {
	pl, ok := redeemTicketForOrigin(c)
	if !ok {
		return
	}
	if pl.BizKind == "self_bind" {
		writeWechatErrorHTML(c, "Please complete binding from account security settings.")
		return
	}
	// Handoff CookieID equals pl.CookieID (which equals wx_cid stored by the initiating tab),
	// so both sessionStorage['wx_cid'] and URL ?wx_handoff=<id> point at the same flow.
	cookieID := pl.CookieID
	hp := handoffPayload{OpenID: pl.OpenID, UnionID: pl.UnionID, AppID: pl.AppID, CookieID: cookieID, DeviceParentID: pl.DeviceParentID}
	handoffToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeAuthHandoff, Intent: pl.BizKind,
		Payload: authMarshalJSON(hp), ExpiresAt: time.Now().Add(120 * time.Second),
	})
	if err != nil {
		writeWechatErrorHTML(c, "Failed to create login handoff.")
		return
	}
	setApiduoAuthCookie(c, "__Host-auth_handoff_"+cookieID, handoffToken, 120, true)
	setApiduoAuthCookie(c, "__Host-auth_handoff_hint_"+cookieID, cookieID, 120, false)
	setApiduoAuthCookie(c, "__Host-wx_flow_"+pl.CookieID, "", -1, true)
	target := strings.TrimRight(pl.Origin, "/") + "/console?wx_handoff=" + url.QueryEscape(cookieID)
	c.Redirect(http.StatusFound, target)
}

func ApiduoAuthWechatHandoff(c *gin.Context) {
	// CurrentSID (client-supplied) cannot be trusted to detect an active account switch;
	// resolve the real live session identity server-side and only prompt to switch when the
	// browser already holds an authenticated session for a DIFFERENT user.
	sessIdentity, hasSession := middleware.GetSessionAuthIdentity(c)
	if hasSession && c.GetBool("use_access_token") {
		hasSession = false
	}
	var req struct {
		HandoffID     string `json:"handoff_id"`
		ConfirmSwitch bool   `json:"confirm_switch"`
		CurrentSID    string `json:"current_sid"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if !validCookieID(req.HandoffID) {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	rawToken := readApiduoCookie(c, "__Host-auth_handoff_"+req.HandoffID)
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeAuthHandoff}
	flow, err := model.GetAuthFlow(rawToken, match)
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	var hp handoffPayload
	if common.Unmarshal([]byte(flow.Payload), &hp) != nil || hp.CookieID != req.HandoffID {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	currentSID := ""
	if hasSession {
		currentSID = sessIdentity.SessionID
	}
	switch flow.Intent {
	case "dormant_wechat":
		handleHandoffDormantWechat(c, rawToken, hp)
	case "login":
		handleHandoffLogin(c, rawToken, match, req.ConfirmSwitch, currentSID, hp)
	default:
		writeAuthFlowError(c, errAuthFlowBad)
	}
}

func handleHandoffLogin(c *gin.Context, rawToken string, match model.AuthFlowMatch, confirmSwitch bool, currentSID string, hp handoffPayload) {
	subjectHash := model.WechatSubjectHash(hp.AppID, hp.OpenID)
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderWechatOpen, hp.AppID, subjectHash)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if uai != nil {
		user, err := model.GetUserById(uai.UserId, false)
		if err != nil || user.Status != common.UserStatusEnabled {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Account is unavailable"))
			return
		}
		if currentSID != "" && !confirmSwitch {
			if sess, err := model.GetUserSessionCached(currentSID); err == nil && sess != nil &&
				sess.UserID != user.Id && sess.Status == model.UserSessionStatusActive && sess.RevokedAt == 0 && sess.ExpiresAt > time.Now().Unix() {
				writeAuthFlowSuccess(c, gin.H{"next_step": "switch_account_confirm", "handoff_id": hp.CookieID})
				return
			}
		}
		cfg := common.GetPhoneAuthSettings()
		mobileRow, mErr := model.GetUserMobileIdentity(user.Id)
		if mErr != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		hasAssets, aErr := model.UserHasAssets(user.Id)
		if aErr != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		if cfg.NewDeviceSMSRequired && mobileRow != nil && hasAssets &&
			!service.VerifyTrustedDeviceCookie(readApiduoCookie(c, "__Host-known_dev"), user.Id) {
			deviceCookieID, rErr := randomCookieID()
			if rErr != nil {
				writeAuthFlowError(c, errAuthFlowBad)
				return
			}
			var challengeToken string
			txErr := model.DB.Transaction(func(tx *gorm.DB) error {
				if _, err := model.LockUserForUpdateTx(tx, user.Id); err != nil {
					return err
				}
				if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
					return err
				}
				ch := stepChallengePayload{Kind: model.PhoneSceneDeviceSMS, AuthVersion: user.AuthVersion, CookieID: deviceCookieID}
				t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
					Purpose: model.AuthFlowPurposeStepChallenge, Intent: model.PhoneSceneDeviceSMS, UserId: user.Id,
					Payload: authMarshalJSON(ch), ExpiresAt: time.Now().Add(10 * time.Minute),
				})
				challengeToken = t
				return err
			})
			if txErr != nil {
				writeAuthFlowError(c, errAuthFlowBad)
				return
			}
			setApiduoAuthCookie(c, "__Host-device_"+deviceCookieID, challengeToken, 600, true)
			setApiduoAuthCookie(c, "__Host-auth_handoff_"+hp.CookieID, "", -1, true)
			writeAuthFlowSuccess(c, gin.H{"next_step": "device_sms_required", "device_id": deviceCookieID, "phone_masked": mobileRow.SubjectMasked})
			return
		}
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			if _, err := model.LockUserForUpdateTx(tx, user.Id); err != nil {
				return err
			}
			if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
				return err
			}
			return model.TouchUserIdentityLastVerified(tx, uai.Id, time.Now().Unix())
		})
		if txErr != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		setApiduoAuthCookie(c, "__Host-auth_handoff_"+hp.CookieID, "", -1, true)
		c.Set("login_method", "wechat")
		setupLogin(user, nil, c)
		return
	}

	// Brand-new WeChat (never bound): if post-WeChat phone binding is disabled, fail explicitly
	// instead of trapping the user in an unusable phone-verification modal.
	if !wechatBindPhoneAvailableForRequest(c) {
		model.MarkAuthFlowConsumedBestEffort(rawToken, match.Purpose)
		setApiduoAuthCookie(c, "__Host-auth_handoff_"+hp.CookieID, "", -1, true)
		writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
		return
	}
	pendingID, err := randomCookieID()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pp := wechatPendingPayload{Status: "awaiting_phone", OpenID: hp.OpenID, UnionID: hp.UnionID, AppID: hp.AppID, CookieID: pendingID}
	var pendingToken string
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
			return err
		}
		t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind,
			Payload: authMarshalJSON(pp), ExpiresAt: time.Now().Add(10 * time.Minute),
		})
		pendingToken = t
		return err
	})
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_pending_"+pendingID, pendingToken, 600, true)
	setApiduoAuthCookie(c, "__Host-auth_handoff_"+hp.CookieID, "", -1, true)
	writeAuthFlowSuccess(c, gin.H{"next_step": "verify_phone_for_wechat", "pending_id": pendingID, "expires_in": 600})
}

func handleHandoffDormantWechat(c *gin.Context, rawToken string, hp handoffPayload) {
	chToken, chFlow, chp, ok := getStepChallengeFromRequest(c, hp.DeviceParentID)
	if !ok || chFlow.Intent != "dormant" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	subjectHash := model.WechatSubjectHash(hp.AppID, hp.OpenID)
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderWechatOpen, hp.AppID, subjectHash)
	if err != nil || uai == nil || uai.UserId != chFlow.UserId {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Scanned WeChat does not belong to this account"))
		return
	}
	user, err := model.GetUserById(chFlow.UserId, false)
	if err != nil || user.Status != common.UserStatusEnabled || user.AuthVersion != chp.AuthVersion {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockUserForUpdateTx(tx, user.Id)
		if err != nil || locked.AuthVersion != chp.AuthVersion {
			return errAuthFlowBad
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{
			{Token: rawToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeAuthHandoff}},
			{Token: chToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepChallenge, Intent: "dormant"}},
		}); err != nil {
			return err
		}
		return model.TouchMobileLastVerified(tx, user.Id, time.Now().Unix())
	})
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	setApiduoAuthCookie(c, "__Host-device_"+hp.DeviceParentID, "", -1, true)
	setApiduoAuthCookie(c, "__Host-known_dev", service.SignTrustedDeviceCookie(user.Id), 180*24*3600, true)
	c.Set("login_method", "wechat")
	setupLogin(user, nil, c)
}

func getWechatPending(c *gin.Context, pendingID string) (string, *model.AuthFlow, wechatPendingPayload, bool) {
	if !validCookieID(pendingID) {
		return "", nil, wechatPendingPayload{}, false
	}
	token := readApiduoCookie(c, "__Host-wx_pending_"+pendingID)
	if token == "" {
		return "", nil, wechatPendingPayload{}, false
	}
	flow, err := model.GetAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind})
	if err != nil {
		return "", nil, wechatPendingPayload{}, false
	}
	var p wechatPendingPayload
	if common.Unmarshal([]byte(flow.Payload), &p) != nil || p.CookieID != pendingID {
		return "", nil, wechatPendingPayload{}, false
	}
	return token, flow, p, true
}

func ApiduoAuthWechatPendingSMSSend(c *gin.Context) {
	// Order of checks (fail-closed, leak-free):
	// 1) Admin switch policy -> 403 auth_method_disabled
	// 2) Pending ticket + HttpOnly Cookie authenticity -> 400 auth_flow_invalid (no SMS, no info leak)
	// 3) SMS channel runtime readiness (PNVS credentials) -> 503 ErrSMSAuthUnavailable
	admin := common.GetPhoneAuthAdminSettings()
	refreshPhoneAuthSettings()
	if !admin.SMSEnabled || !admin.WechatBindPhoneEnabled {
		writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
		return
	}
	var req struct {
		PendingID    string `json:"pending_id"`
		Phone        string `json:"phone"`
		CaptchaParam string `json:"captcha_param"`
		PowToken     string `json:"pow_token"`
		PowNonce     string `json:"pow_nonce"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	_, _, pp, ok := getWechatPending(c, req.PendingID)
	if !ok || pp.Status != "awaiting_phone" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	if !smsAvailableForRequest(c) {
		writeAuthFlowError(c, service.ErrSMSAuthUnavailable)
		return
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	if err := service.VerifyActionCaptcha(c.Request.Context(), req.CaptchaParam, req.PowToken, req.PowNonce, c.ClientIP()); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	flowID, _, err := sendSMSFlowForScene(c, phoneE164, model.PhoneSceneWechatBind, "__Host-wx_sms_", smsFlowPayload{
		ParentPendingID: req.PendingID,
	})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	resp := gin.H{"flow_id": flowID, "resend_after": smsResendCooldownSeconds(), "expires_in": 300}
	for k, v := range sandboxDebugFields(c, phoneE164, service.PhoneSchemeWxBind) {
		resp[k] = v
	}
	writeAuthFlowSuccess(c, resp)
}

// setupLoginWithExtraData runs upstream setupLogin and merges extra fields into its JSON data
// object (or error data) before sending to the client. Keeps response shape consistent with
// upstream bundle/challenge contracts while letting the client distinguish branch A (new phone
// account, wechat already bound & pending consumed) from branch B (existing account A, pending
// still awaiting post-login confirmation).
func setupLoginWithExtraData(user *model.User, extra map[string]any, c *gin.Context) {
	origWriter := c.Writer
	cw := &captureAuthResponseWriter{ResponseWriter: origWriter}
	c.Writer = cw
	setupLogin(user, nil, c)
	c.Writer = origWriter

	raw := []byte(cw.body.String())
	if cw.status == 0 || (cw.status >= 200 && cw.status < 300) {
		var obj map[string]any
		if err := common.Unmarshal(raw, &obj); err == nil {
			if dataMap, ok := obj["data"].(map[string]any); ok {
				for k, v := range extra {
					dataMap[k] = v
				}
				if nb, err := common.Marshal(obj); err == nil {
					raw = nb
				}
			}
		}
	}
	// origWriter.Header() already holds headers written by setupLogin (Set-Cookie, no-store).
	// Remove any captured Content-Length since body length changed.
	origWriter.Header().Del("Content-Length")
	if origWriter.Header().Get("Content-Type") == "" {
		origWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	status := cw.status
	if status == 0 {
		status = http.StatusOK
	}
	origWriter.WriteHeader(status)
	_, _ = origWriter.Write(raw)
}

type captureAuthResponseWriter struct {
	gin.ResponseWriter
	body   strings.Builder
	status int
}

func (w *captureAuthResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *captureAuthResponseWriter) WriteHeaderNow() {}

func (w *captureAuthResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

func (w *captureAuthResponseWriter) WriteString(s string) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.WriteString(s)
}

func (w *captureAuthResponseWriter) Flush() {}

func ApiduoAuthWechatCompleteBindPhone(c *gin.Context) {
	if err := enforceSMSIntentPolicy(c, model.PhoneSceneWechatBind); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	var req struct {
		PendingID string `json:"pending_id"`
		FlowID    string `json:"flow_id"`
		Code      string `json:"code"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	pendingToken, _, pp, ok := getWechatPending(c, req.PendingID)
	if !ok || pp.Status != "awaiting_phone" || !validCookieID(req.FlowID) {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	smsToken := readApiduoCookie(c, "__Host-wx_sms_"+req.FlowID)
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeApiduoSMS, Intent: model.PhoneSceneWechatBind}
	p, err := verifySMSFlowShared(c, smsToken, match, "__Host-wx_sms_", req.FlowID, req.Code)
	if err != nil || p.ParentPendingID != req.PendingID {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", p.SubjectHash)
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}

	if uai == nil {
		// New phone number anchored to a verified WeChat identity: governed by global
		// mobile_register_enabled (and anonymous_phone_login_enabled does NOT block it).
		if !isMobileRegistrationAllowed(common.FindBrandSiteByHost(c.Request.Host)) {
			model.MarkAuthFlowConsumedBestEffort(smsToken, model.AuthFlowPurposeApiduoSMS)
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Mobile registration is currently disabled"))
			return
		}
		var newUser *model.User
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{
				{Token: smsToken, Match: match},
				{Token: pendingToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind}},
			}); err != nil {
				return err
			}
			u, err := model.CreatePhoneUserWithTx(tx, p.PhoneE164)
			if err != nil {
				return err
			}
			if _, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderMobile, "", p.PhoneE164, ""); err != nil {
				return err
			}
			if _, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderWechatOpen, pp.AppID, pp.OpenID, pp.UnionID); err != nil {
				return err
			}
			newUser = u
			return nil
		})
		if err != nil {
			handleSMSPassThenRollback(smsToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, 0)
			if errors.Is(err, model.ErrWechatAlreadyBound) || errors.Is(err, model.ErrMobileAlreadyBound) {
				common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This WeChat is already bound to another account"))
				return
			}
			respondRetrySendCode(c)
			return
		}
		newUser.FinishInsert(0)
		_ = model.PublishUserAuthCache(newUser.Id)
		setApiduoAuthCookie(c, "__Host-wx_pending_"+req.PendingID, "", -1, true)
		setApiduoAuthCookie(c, "__Host-wx_sms_"+req.FlowID, "", -1, true)
		setApiduoAuthCookie(c, "__Host-known_dev", service.SignTrustedDeviceCookie(newUser.Id), 180*24*3600, true)
		c.Set("login_method", "wechat")
		setupLoginWithExtraData(newUser, map[string]any{
			"wechat_bound": true,
		}, c)
		return
	}

	userA, err := model.GetUserById(uai.UserId, false)
	if err != nil || userA.Status != common.UserStatusEnabled {
		handleSMSPassThenRollback(smsToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, 0)
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	updatedPP := wechatPendingPayload{
		Status: "awaiting_login", OriginKind: "phone_merge", OpenID: pp.OpenID, UnionID: pp.UnionID, AppID: pp.AppID,
		ExpectedUserID: userA.Id, AuthVersion: userA.AuthVersion, CookieID: req.PendingID,
	}
	newExpires := time.Now().Add(10 * time.Minute)
	needDormant := shouldEnforceDormantGate(uai, userA)
	deviceCookieID := ""
	var deviceToken string
	if needDormant {
		var rErr error
		deviceCookieID, rErr = randomCookieID()
		if rErr != nil {
			handleSMSPassThenRollback(smsToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, userA.Id)
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
	}
	txErr := model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockUserForUpdateTx(tx, userA.Id)
		if err != nil || locked.AuthVersion != userA.AuthVersion {
			return errAuthFlowBad
		}
		curM, err := model.GetUserMobileIdentityWithTx(tx, userA.Id)
		if err != nil || curM == nil || curM.SubjectHash != uai.SubjectHash {
			return errAuthFlowBad
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: smsToken, Match: match}}); err != nil {
			return err
		}
		curFlow, err := model.GetAuthFlowWithTx(tx, pendingToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind})
		if err != nil {
			return errAuthFlowBad
		}
		ok, err := model.UpdateAuthFlowCASWithTx(tx, pendingToken,
			model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind},
			curFlow.Payload, authMarshalJSON(updatedPP), &newExpires, &userA.Id)
		if err != nil || !ok {
			return errAuthFlowBad
		}
		if needDormant {
			ch := stepChallengePayload{Kind: "dormant", AuthVersion: userA.AuthVersion, ResumePendingID: req.PendingID, CookieID: deviceCookieID}
			t, _, cErr := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
				Purpose: model.AuthFlowPurposeStepChallenge, Intent: "dormant", UserId: userA.Id,
				Payload: authMarshalJSON(ch), ExpiresAt: time.Now().Add(10 * time.Minute),
			})
			if cErr != nil {
				return cErr
			}
			deviceToken = t
		}
		return nil
	})
	if txErr != nil {
		handleSMSPassThenRollback(smsToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, userA.Id)
		respondRetrySendCode(c)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_pending_"+req.PendingID, pendingToken, 600, true)
	setApiduoAuthCookie(c, "__Host-wx_sms_"+req.FlowID, "", -1, true)

	if needDormant {
		setApiduoAuthCookie(c, "__Host-device_"+deviceCookieID, deviceToken, 600, true)
		writeAuthFlowSuccess(c, gin.H{
			"next_step": "dormant_verify", "device_id": deviceCookieID,
			"phone_masked": model.MaskPhoneE164(p.PhoneE164), "methods": availableStepChallengeMethods(userA.Id, "dormant"),
		})
		return
	}
	c.Set("login_method", "sms")
	// Branch B (existing account A): pending flow remains unconsumed (awaiting_login) so
	// client must explicitly use this pending_bind_id after A's session is established.
	setupLoginWithExtraData(userA, map[string]any{
		"pending_bind_id": req.PendingID,
	}, c)
}

func ApiduoAuthWechatPendingBind(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	pendingID := strings.TrimSpace(c.Query("pending_id"))
	pendingToken, flow, pp, ok := getWechatPending(c, pendingID)
	if !ok {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	if pp.ExpectedUserID != identity.UserID || pp.AuthVersion != identity.UserAuthVersion {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Binding request does not match current signed-in account"))
		return
	}
	if flow.UserId != 0 && flow.UserId != identity.UserID {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Binding request mismatch"))
		return
	}
	if pp.OpenID == "" || pp.AppID == "" {
		writeAuthFlowSuccess(c, gin.H{"pending_id": pendingID, "ready": false, "message": "Waiting for WeChat callback"})
		return
	}
	if pp.Status == "awaiting_login" {
		pp.Status = "awaiting_confirmation"
		_ = model.UpdateAuthFlowPayloadSimple(pendingToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind}, flow.Payload, authMarshalJSON(pp))
	}
	writeAuthFlowSuccess(c, gin.H{"pending_id": pendingID, "ready": true, "status": "awaiting_confirmation"})
}

func ApiduoAuthWechatPendingCancel(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		PendingID string `json:"pending_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	token, _, pp, ok := getWechatPending(c, req.PendingID)
	if !ok {
		writeAuthFlowSuccess(c, gin.H{"cancelled": true})
		return
	}
	if pp.ExpectedUserID != 0 && pp.ExpectedUserID != identity.UserID {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Forbidden"))
		return
	}
	_ = model.ConsumeAuthFlowRowsWithTx(model.DB, []model.AuthFlowConsumeSpec{{
		Token: token, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind},
	}})
	setApiduoAuthCookie(c, "__Host-wx_pending_"+req.PendingID, "", -1, true)
	writeAuthFlowSuccess(c, gin.H{"cancelled": true})
}

func ApiduoAuthWechatBindConfirm(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		PendingID string `json:"pending_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	_, _, ppPre, ok := getWechatPending(c, req.PendingID)
	if !ok || ppPre.ExpectedUserID != identity.UserID || ppPre.OpenID == "" {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Please complete WeChat scan and sign in to the target account first"))
		return
	}
	txErr := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		token := readApiduoCookie(c, "__Host-wx_pending_"+req.PendingID)
		match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind}
		flow, err := model.GetAuthFlowWithTx(tx, token, match)
		if err != nil {
			return errAuthFlowBad
		}
		var pp wechatPendingPayload
		if common.Unmarshal([]byte(flow.Payload), &pp) != nil || pp.Status != "awaiting_confirmation" ||
			pp.ExpectedUserID != identity.UserID || pp.AuthVersion != identity.UserAuthVersion || pp.OpenID == "" {
			return errAuthFlowBad
		}
		// Self-service bind requires OriginKind="self_bind" (only minted by bind/start after
		// consuming a wechat.bind grant) AND matching SessionID recorded on flow.
		if pp.OriginKind == "phone_merge" {
			if pp.AuthVersion != identity.UserAuthVersion {
				return errAuthFlowBad
			}
		} else if pp.OriginKind == "self_bind" {
			if flow.SessionId != identity.SessionID || flow.UserId != identity.UserID {
				return errAuthFlowBad
			}
		} else {
			return errAuthFlowBad
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: token, Match: match}}); err != nil {
			return err
		}
		_, err = model.PutUserIdentityWithTx(tx, identity.UserID, model.AuthIdentityProviderWechatOpen, pp.AppID, pp.OpenID, pp.UnionID)
		return err
	})
	if txErr != nil {
		if errors.Is(txErr, model.ErrWechatAlreadyBound) {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This WeChat is already bound to another account. Please unbind it there first."))
			return
		}
		writeAuthFlowError(c, txErr)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_pending_"+req.PendingID, "", -1, true)
	_ = model.PublishUserAuthCache(identity.UserID)
	writeAuthFlowSuccess(c, gin.H{"bound": true})
}

func ApiduoAuthWechatBindStart(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	withSandboxContext(c)
	if !service.WechatProxyEnabledForHost(c.Request.Host) && service.WechatAppIDForContext(c.Request.Context()) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("WeChat login is not configured"))
		return
	}
	var req struct {
		GrantToken string `json:"grant_token"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if service.WechatProxyEnabledForHost(c.Request.Host) {
		startSelfWechatBindViaProxy(c, identity, req.GrantToken)
		return
	}
	// Require a one-time wechat.bind step-up grant (consumed at bind/start so a hijacked
	// session cannot bind an attacker WeChat without password/2FA/Passkey verification).
	gm := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID}
	gf, err := model.GetAuthFlow(req.GrantToken, gm)
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	var gp stepUpGrantPayload
	if common.Unmarshal([]byte(gf.Payload), &gp) != nil || gp.Action != "wechat.bind" ||
		gp.ContextHash != stepUpContextHash("wechat.bind", "", identity.UserID) ||
		gp.UserAuthVersion != identity.UserAuthVersion || gp.SessionVersion != identity.SessionVersion {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	origin := brandPublicOriginForRequest(c)
	pendingID, err := randomCookieID()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	wxCookieID, err := randomCookieID()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pp := wechatPendingPayload{
		Status: "awaiting_confirmation", OriginKind: "self_bind", ExpectedUserID: identity.UserID, AuthVersion: identity.UserAuthVersion, CookieID: pendingID,
	}
	var pendingToken string
	var wxStartToken string
	err = model.RunAuthTxWithFenceRecovery(identity.UserID, func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: req.GrantToken, Match: gm}}); err != nil {
			return err
		}
		t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind,
			UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: authMarshalJSON(pp), ExpiresAt: time.Now().Add(10 * time.Minute),
		})
		pendingToken = t
		if err != nil {
			return err
		}
		wsp := wechatStartPayload{Origin: origin, CookieID: wxCookieID, BizKind: "self_bind", ParentPendingID: pendingID}
		wt, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeWechatStart, Intent: "self_bind",
			UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: authMarshalJSON(wsp), ExpiresAt: time.Now().Add(5 * time.Minute),
		})
		wxStartToken = wt
		return err
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_pending_"+pendingID, pendingToken, 600, true)
	setApiduoAuthCookie(c, "__Host-wx_flow_"+wxCookieID, wxStartToken, 300, true)
	writeAuthFlowSuccess(c, gin.H{"auth_url": buildWechatAuthURL(c, wxStartToken), "pending_id": pendingID, "wx_cid": wxCookieID, "expires_in": 600})
}

func ApiduoAuthWechatBindRedeem(c *gin.Context) {
	pl, ok := redeemTicketForOrigin(c)
	if !ok {
		return
	}
	if pl.BizKind != "self_bind" || pl.ParentPendingID == "" {
		writeWechatErrorHTML(c, "Binding request type mismatch.")
		return
	}
	token := readApiduoCookie(c, "__Host-wx_pending_"+pl.ParentPendingID)
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind}
	flow, err := model.GetAuthFlow(token, match)
	if err != nil {
		writeWechatErrorHTML(c, "Binding request expired. Please start again from security settings.")
		return
	}
	var pp wechatPendingPayload
	if common.Unmarshal([]byte(flow.Payload), &pp) != nil || pp.CookieID != pl.ParentPendingID || pp.Status != "awaiting_confirmation" {
		writeWechatErrorHTML(c, "Binding state changed. Please start again.")
		return
	}
	pp.OpenID = pl.OpenID
	pp.UnionID = pl.UnionID
	pp.AppID = pl.AppID
	okUpd := false
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		ok2, err := model.UpdateAuthFlowCASWithTx(tx, token, match, flow.Payload, authMarshalJSON(pp), nil, nil)
		okUpd = ok2
		return err
	})
	if err != nil || !okUpd {
		writeWechatErrorHTML(c, "Failed to update binding info.")
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_flow_"+pl.CookieID, "", -1, true)
	c.Redirect(http.StatusFound, strings.TrimRight(pl.Origin, "/")+"/security?wx_bind_done="+url.QueryEscape(pl.ParentPendingID))
}

func ApiduoAuthWechatUnbind(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		GrantToken string `json:"grant_token"`
		IdentityID int64  `json:"identity_id,omitempty"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	expectedCtx := stepUpContextHash("wechat.unbind", "", identity.UserID)
	err := model.RunAuthTxWithFenceRecovery(identity.UserID, func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		gm := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID}
		gf, err := model.GetAuthFlowWithTx(tx, req.GrantToken, gm)
		if err != nil {
			return errAuthFlowBad
		}
		var gp stepUpGrantPayload
		if common.Unmarshal([]byte(gf.Payload), &gp) != nil || gp.Action != "wechat.unbind" || gp.ContextHash != expectedCtx {
			return errAuthFlowBad
		}
		var targetID int64
		if req.IdentityID > 0 {
			var row model.UserIdentity
			if err := tx.Where("id = ? AND user_id = ? AND provider = ?", req.IdentityID, identity.UserID, model.AuthIdentityProviderWechatOpen).First(&row).Error; err != nil {
				return errAuthFlowBad
			}
			targetID = row.Id
		} else {
			var row model.UserIdentity
			if err := tx.Where("user_id = ? AND provider = ?", identity.UserID, model.AuthIdentityProviderWechatOpen).Order("id asc").First(&row).Error; err != nil {
				return model.ErrPhoneIdentityNotFound
			}
			targetID = row.Id
		}
		has, err := model.HasOtherLoginMethodExcluding(tx, identity.UserID, targetID, model.EnabledLoginMethodsSnapshot())
		if err != nil {
			return err
		}
		if !has {
			return model.ErrLastLoginMethod
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: req.GrantToken, Match: gm}}); err != nil {
			return err
		}
		if err := model.DeleteUserIdentityByIDWithTx(tx, identity.UserID, targetID); err != nil {
			return err
		}
		_, err = model.IncrementUserAuthVersionWithTx(tx, identity.UserID)
		return err
	})
	if err != nil {
		if errors.Is(err, model.ErrLastLoginMethod) {
			common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrLastLoginMethod)
			return
		}
		writeAuthFlowError(c, err)
		return
	}
	_ = model.PublishUserAuthCache(identity.UserID)
	_, _ = model.RevokeAllUserSessions(identity.UserID, "wechat_unbound")
	service.ClearRefreshCookie(c)
	writeAuthFlowSuccess(c, gin.H{"next_step": "relogin_required"})
}
