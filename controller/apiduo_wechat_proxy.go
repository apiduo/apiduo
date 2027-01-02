package controller

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ─────────────────────────────────────────────────────────────────────────────
// WeChat Central OAuth Proxy Handlers (hub + satellite in one codebase).
//
// Flow (situation B: satellites have their own DB/users and never hold AppSecret):
//   1. User on satellite https://sub.example.com clicks WeChat login -> local
//      /api/apiduo/auth/wechat/start mints local state in satellite DB, stores
//      CookieID in local auth_flows, sets __Host-wx_flow_<cookieID> cookie, and
//      returns redirect URL to hub /api/apiduo/auth/wechat/proxy/authorize.
//   2. Hub /proxy/authorize validates satellite `origin` against server-side
//      allowlist (WECHAT_PROXY_ALLOWED_ORIGINS / BrandSites), stores local hub
//      flow (5m) and redirects browser to open.weixin.qq.com/qrconnect with
//      redirect_uri = hub's single callback domain (/proxy/callback).
//   3. WeChat -> hub /proxy/callback: hub exchanges `code` for openid/unionid,
//      mints a 60s one-time ticket bound to (Origin, State, OpenID), and 302s
//      back to https://sub.example.com/api/apiduo/auth/wechat/proxy/land?ticket=...&state=...
//   4. Satellite /proxy/land redeems `ticket` SERVER-TO-SERVER via hub
//      /proxy/exchange (atomic consume in hub DB, origin match required), then
//      atomically consumes its local `state` to recover its own local CookieID,
//      mints the EXACT native handoff flow + cookie (__Host-auth_handoff_<id>),
//      and redirects to <origin>/console?wx_handoff=<id> — from here the existing
//      AuthHandoffBridge & handleHandoffLogin (bind phone, device check, login)
//      run unchanged on the satellite's own domain and database.
// ─────────────────────────────────────────────────────────────────────────────

type wxProxyHubFlowPayload struct {
	Origin          string `json:"origin"`
	State           string `json:"state"`
	Kind            string `json:"kind,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
}

type wxProxyTicketPayload struct {
	OpenID          string `json:"openid"`
	UnionID         string `json:"unionid"`
	AppID           string `json:"appid"`
	Origin          string `json:"origin"`
	State           string `json:"state"`
	Kind            string `json:"kind,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
}

type wxProxyLocalStatePayload struct {
	CookieID        string `json:"cookie_id"`
	Origin          string `json:"origin"`
	Intent          string `json:"intent"` // login | dormant_wechat | self_bind
	DeviceParentID  string `json:"device_parent_id,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
	UserID          int    `json:"user_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
}

func wxProxyLocalOriginForRequest(c *gin.Context) string {
	// Derive scheme://<host> from the actual request (never from query params).
	// Reverse proxies must pass X-Forwarded-Proto: https (standard in our nginx templates).
	scheme := "https"
	if strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	} else if c.Request.TLS == nil && strings.EqualFold(strings.Split(c.Request.Host, ":")[0], "127.0.0.1") {
		scheme = "http" // loopback tests only; non-loopback hosts always force https below
	} else if c.Request.TLS == nil {
		// Even behind plain http on private IPs, public origin must be https:
		// NormalizeWechatProxyOrigin rejects http for non-loopback hosts anyway.
		scheme = "https"
	}
	origin := scheme + "://" + strings.TrimSpace(c.Request.Host)
	if norm, err := service.NormalizeWechatProxyOrigin(origin, false); err == nil {
		return norm
	}
	// Fallback to https on default port for non-loopback hosts:
	origin = "https://" + strings.TrimSpace(c.Request.Host)
	if norm, err := service.NormalizeWechatProxyOrigin(origin, false); err == nil {
		return norm
	}
	return ""
}

// startWechatViaProxy runs on a satellite instance.
func startWechatViaProxy(c *gin.Context, rawIntent, deviceID, parentPendingID string, bindIdentity *model.AuthSessionIdentity) {
	hubOrigin := service.WechatProxyTargetHubForLocal()
	if hubOrigin == "" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	if up := service.WechatProxyUpstreamOrigin(); up != "" {
		if !service.WechatProxyHubReady(c.Request.Context()) {
			writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
			return
		}
	} else {
		r := service.ResolveAuthCredentials()
		if r.WechatAppID == "" || r.WechatAppSecret == "" {
			writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
			return
		}
	}
	origin := wxProxyLocalOriginForRequest(c)
	if origin == "" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}

	intent := strings.TrimSpace(rawIntent)
	if intent == "" {
		intent = "login"
	}
	if intent != "login" && intent != "dormant_wechat" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid intent"))
		return
	}
	if intent == "dormant_wechat" {
		_, _, _, ok := getStepChallengeFromRequest(c, deviceID)
		if !ok {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
	}
	cookieID, err := randomCookieID()
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	pl := wxProxyLocalStatePayload{CookieID: cookieID, Origin: origin, Intent: intent, DeviceParentID: deviceID}
	stateToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   service.AuthFlowPurposeWechatProxyLocalState,
		Intent:    intent,
		Payload:   authMarshalJSON(pl),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_flow_"+cookieID, stateToken, 300, true)

	q := url.Values{}
	q.Set("origin", origin)
	q.Set("state", stateToken)
	writeAuthFlowSuccess(c, gin.H{
		"auth_url":   hubOrigin + "/api/apiduo/auth/wechat/proxy/authorize?" + q.Encode(),
		"wx_cid":     cookieID,
		"expires_in": 300,
	})
}

// ApiduoWechatProxyStatus returns non-sensitive hub readiness so satellites can
// auto-enable/disable the WeChat login button when AppID/AppSecret become ready.
func ApiduoWechatProxyStatus(c *gin.Context) {
	withSandboxContext(c)
	r := service.ResolveAuthCredentials()
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"hub_ready": r.WechatAppID != "" && r.WechatAppSecret != "",
		},
	})
}

// ApiduoWechatProxyAuthorize runs on the hub (step 2): validates origin allowlist
// and redirects to WeChat official QR connect with the hub's single callback URL.
func ApiduoWechatProxyAuthorize(c *gin.Context) {
	withSandboxContext(c)

	originRaw := c.Query("origin")
	stateRaw := strings.TrimSpace(c.Query("state"))
	if !service.WechatProxyOriginAllowed(originRaw) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "origin_not_allowed", "message": "Return origin is not allowed by this WeChat login hub"})
		return
	}
	origin, _ := service.NormalizeWechatProxyOrigin(originRaw, false)
	if len(stateRaw) < 16 || len(stateRaw) > 128 {
		writeWechatErrorHTML(c, "Invalid login state. Please start again from the original website.")
		return
	}
	r := service.ResolveAuthCredentials()
	if r.WechatAppID == "" || r.WechatAppSecret == "" {
		writeWechatErrorHTML(c, "WeChat login is not configured on the central hub yet.")
		return
	}
	callbackOrigin := service.WechatProxyHubCallbackOrigin(requestOriginForCallback(c))
	if callbackOrigin == "" {
		writeWechatErrorHTML(c, "Central callback origin is misconfigured.")
		return
	}

	kind := strings.TrimSpace(c.Query("kind"))
	parentPendingID := strings.TrimSpace(c.Query("parent_pending_id"))
	if kind != "" && kind != "self_bind" {
		writeWechatErrorHTML(c, "Invalid flow kind.")
		return
	}
	if kind == "self_bind" && !validCookieID(parentPendingID) {
		writeWechatErrorHTML(c, "Invalid pending binding identifier.")
		return
	}
	hubState, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   service.AuthFlowPurposeWechatProxyHubState,
		Intent:    "auth",
		Payload:   authMarshalJSON(wxProxyHubFlowPayload{Origin: origin, State: stateRaw, Kind: kind, ParentPendingID: parentPendingID}),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	q := url.Values{}
	q.Set("appid", r.WechatAppID)
	q.Set("redirect_uri", callbackOrigin+"/api/apiduo/auth/wechat/proxy/callback")
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_login")
	q.Set("state", hubState)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, "https://open.weixin.qq.com/connect/qrconnect?"+q.Encode()+"#wechat_redirect")
}

// ApiduoWechatProxyCallback runs on the hub (step 3): receives WeChat code on the
// single callback domain, exchanges for openid, stores one-time ticket and 302s
// back to the originating satellite origin.
func ApiduoWechatProxyCallback(c *gin.Context) {
	withSandboxContext(c)

	hubState := strings.TrimSpace(c.Query("state"))
	code := strings.TrimSpace(c.Query("code"))
	if hubState == "" || code == "" {
		writeWechatErrorHTML(c, "Missing callback parameters from WeChat. Please scan again.")
		return
	}
	match := model.AuthFlowMatch{Purpose: service.AuthFlowPurposeWechatProxyHubState, Intent: "auth"}
	flow, err := model.GetAuthFlow(hubState, match)
	if err != nil {
		writeWechatErrorHTML(c, "Login request expired. Please return to your site and scan again.")
		return
	}
	var pl wxProxyHubFlowPayload
	if common.Unmarshal([]byte(flow.Payload), &pl) != nil || !service.WechatProxyOriginAllowed(pl.Origin) {
		writeWechatErrorHTML(c, "Invalid origin for login flow.")
		return
	}

	ident, err := service.FetchWechatIdentity(c.Request.Context(), code)
	if err != nil || ident.OpenID == "" {
		writeWechatErrorHTML(c, "WeChat authorization failed. Please scan again.")
		return
	}

	// Atomically consume hubState once, then mint the 60s single-use ticket.
	var ticketToken string
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: hubState, Match: match}}); err != nil {
			return err
		}
		tp := wxProxyTicketPayload{
			OpenID: ident.OpenID, UnionID: ident.UnionID, AppID: ident.AppID,
			Origin: pl.Origin, State: pl.State,
			Kind: pl.Kind, ParentPendingID: pl.ParentPendingID,
		}
		t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose:   service.AuthFlowPurposeWechatProxyHubTicket,
			Intent:    "redeem",
			Payload:   authMarshalJSON(tp),
			ExpiresAt: time.Now().Add(60 * time.Second),
		})
		ticketToken = t
		return err
	})
	if err != nil {
		writeWechatErrorHTML(c, "Login session was already used. Please scan again.")
		return
	}
	q := url.Values{}
	q.Set("ticket", ticketToken)
	q.Set("state", pl.State)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, strings.TrimRight(pl.Origin, "/")+"/api/apiduo/auth/wechat/proxy/land?"+q.Encode())
}

// ApiduoWechatProxyExchange runs on the hub (step 4a, server-to-server POST):
// atomically consumes the ticket and returns openid/unionid bound to origin+state.
func ApiduoWechatProxyExchange(c *gin.Context) {

	var body struct {
		Ticket string `json:"ticket"`
		Origin string `json:"origin"`
	}
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &body); err != nil || body.Ticket == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid body"})
		return
	}
	originNorm, err := service.NormalizeWechatProxyOrigin(body.Origin, false)
	if err != nil || !service.WechatProxyOriginAllowed(originNorm) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return
	}
	consumed, err := model.ConsumeAuthFlow(body.Ticket, model.AuthFlowMatch{
		Purpose: service.AuthFlowPurposeWechatProxyHubTicket,
		Intent:  "redeem",
	})
	if err != nil {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "ticket_invalid", "message": "Ticket invalid, expired or already used"})
		return
	}
	var tp wxProxyTicketPayload
	if common.Unmarshal([]byte(consumed.Payload), &tp) != nil || tp.OpenID == "" || tp.Origin != originNorm {
		// Ticket is already burned above — mismatched origin never recovers it.
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "ticket_origin_mismatch", "message": "Ticket origin mismatch"})
		return
	}
	writeAuthFlowSuccess(c, gin.H{
		"openid":            tp.OpenID,
		"unionid":           tp.UnionID,
		"appid":             tp.AppID,
		"origin":            tp.Origin,
		"state":             tp.State,
		"kind":              tp.Kind,
		"parent_pending_id": tp.ParentPendingID,
	})
}

// ApiduoWechatProxyLand runs on the satellite (step 4b): receives browser redirect
// from hub, redeems ticket server-to-server, consumes local state, and bridges into
// the exact native handoff flow on the satellite's own domain.
func ApiduoWechatProxyLand(c *gin.Context) {
	withSandboxContext(c)
	if service.WechatProxyTargetHubForLocal() == "" {
		writeWechatErrorHTML(c, "WeChat proxy is not enabled on this instance.")
		return
	}
	ticket := strings.TrimSpace(c.Query("ticket"))
	stateRaw := strings.TrimSpace(c.Query("state"))
	if ticket == "" || stateRaw == "" {
		writeWechatErrorHTML(c, "Missing login ticket. Please start sign-in again from your site.")
		return
	}
	origin := wxProxyLocalOriginForRequest(c)
	if origin == "" {
		writeWechatErrorHTML(c, "Invalid request origin.")
		return
	}
	// 1) Pre-read local state flow (do NOT burn hub ticket if local session is already invalid).
	readMatch := model.AuthFlowMatch{Purpose: service.AuthFlowPurposeWechatProxyLocalState}
	flow, err := model.GetAuthFlow(stateRaw, readMatch)
	if err != nil {
		writeWechatErrorHTML(c, "Local login session expired. Please start again from your site.")
		return
	}
	var lp wxProxyLocalStatePayload
	if common.Unmarshal([]byte(flow.Payload), &lp) != nil || !validCookieID(lp.CookieID) || lp.Origin != origin ||
		(lp.Intent != "login" && lp.Intent != "dormant_wechat" && lp.Intent != "self_bind") {
		writeWechatErrorHTML(c, "Local login state mismatch.")
		return
	}
	// 2) Verify browser cookie set in step 1 on this satellite domain (login-CSRF defense).
	cookieVal := readApiduoCookie(c, "__Host-wx_flow_"+lp.CookieID)
	if cookieVal == "" || !subtleHexEqual(hexSHA256(cookieVal), hexSHA256(stateRaw)) || cookieVal != stateRaw {
		writeWechatErrorHTML(c, "Browser session check failed. Please finish sign-in in the same browser where you started.")
		return
	}

	// 3) Server-to-server redeem on hub: consumes the one-time hub ticket atomically.
	res, err := service.ExchangeWechatProxyTicket(c.Request.Context(), service.WechatProxyTargetHubForLocal(), ticket, origin)
	if err != nil || res.OpenID == "" || res.AppID == "" || res.Origin != origin || res.State != stateRaw {
		writeWechatErrorHTML(c, "Login ticket verification failed or expired. Please start again from your site.")
		return
	}

	// 4) Atomically consume local state flow to bind one hub ticket to one local flow.
	consumeMatch := model.AuthFlowMatch{Purpose: service.AuthFlowPurposeWechatProxyLocalState, Intent: lp.Intent}
	if _, err := model.ConsumeAuthFlow(stateRaw, consumeMatch); err != nil {
		writeWechatErrorHTML(c, "Local login session was already used. Please start again from your site.")
		return
	}

	if lp.Intent == "self_bind" {
		completeSelfBindViaProxyLand(c, origin, lp, res)
		return
	}

	handoffToken, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeAuthHandoff,
		Intent:  lp.Intent,
		Payload: authMarshalJSON(handoffPayload{
			OpenID: res.OpenID, UnionID: res.UnionID, AppID: res.AppID, CookieID: lp.CookieID,
			DeviceParentID: lp.DeviceParentID,
		}),
		ExpiresAt: time.Now().Add(120 * time.Second),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	setApiduoAuthCookie(c, "__Host-auth_handoff_"+lp.CookieID, handoffToken, 120, true)
	setApiduoAuthCookie(c, "__Host-auth_handoff_hint_"+lp.CookieID, lp.CookieID, 120, false)
	setApiduoAuthCookie(c, "__Host-wx_flow_"+lp.CookieID, "", -1, true)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, origin+"/console?wx_handoff="+url.QueryEscape(lp.CookieID))
}

// completeSelfBindViaProxyLand finishes the OAuth round-trip for an already signed-in
// user linking a WeChat identity (intent="self_bind"). It ONLY stages OpenID/UnionID/AppID
// onto the unconsumed wx_pending flow after double-cookie + UserID/SessionID verification;
// the actual binding write still runs through native ApiduoAuthWechatBindConfirm which
// requires an authenticated browser session, SessionID match and explicit confirmation.
func completeSelfBindViaProxyLand(c *gin.Context, origin string, lp wxProxyLocalStatePayload, res *service.WechatProxyExchangeResult) {
	if !validCookieID(lp.ParentPendingID) || lp.UserID <= 0 || lp.SessionID == "" {
		writeWechatErrorHTML(c, "Invalid binding session.")
		return
	}
	if res.Kind != "self_bind" || res.ParentPendingID != lp.ParentPendingID {
		writeWechatErrorHTML(c, "Binding flow type mismatch.")
		return
	}
	// Double-cookie proof: browser must also hold the __Host-wx_pending_ cookie minted at bind/start.
	pendingToken := readApiduoCookie(c, "__Host-wx_pending_"+lp.ParentPendingID)
	if pendingToken == "" {
		writeWechatErrorHTML(c, "Binding session cookie missing. Please start again from security settings.")
		return
	}
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind}
	flow, err := model.GetAuthFlow(pendingToken, match)
	if err != nil {
		writeWechatErrorHTML(c, "Binding request expired. Please start again from security settings.")
		return
	}
	if flow.UserId != lp.UserID || flow.SessionId != lp.SessionID || flow.ConsumedAt != nil {
		writeWechatErrorHTML(c, "Binding session does not match the signed-in session.")
		return
	}
	var pp wechatPendingPayload
	if common.Unmarshal([]byte(flow.Payload), &pp) != nil || pp.CookieID != lp.ParentPendingID ||
		pp.Status != "awaiting_confirmation" || pp.OriginKind != "self_bind" ||
		pp.ExpectedUserID != lp.UserID {
		writeWechatErrorHTML(c, "Binding state changed. Please start again.")
		return
	}
	pp.OpenID = res.OpenID
	pp.UnionID = res.UnionID
	pp.AppID = res.AppID
	okUpd := false
	txErr := model.DB.Transaction(func(tx *gorm.DB) error {
		ok2, err := model.UpdateAuthFlowCASWithTx(tx, pendingToken, match, flow.Payload, authMarshalJSON(pp), nil, nil)
		okUpd = ok2
		return err
	})
	if txErr != nil || !okUpd {
		writeWechatErrorHTML(c, "Failed to stage binding info. Please start again.")
		return
	}
	setApiduoAuthCookie(c, "__Host-wx_flow_"+lp.CookieID, "", -1, true)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, origin+"/security?wx_bind_done="+url.QueryEscape(lp.ParentPendingID))
}

// startSelfWechatBindViaProxy mirrors ApiduoAuthWechatBindStart's step-up grant check
// and pending flow creation, but delegates the QR authorization round-trip to the
// central WeChat proxy hub instead of requiring local AppID/AppSecret.
func startSelfWechatBindViaProxy(c *gin.Context, identity model.AuthSessionIdentity, grantToken string) {
	// Check hub readiness / upstream reachability policy first (before consuming grant).
	if up := service.WechatProxyUpstreamOrigin(); up != "" {
		if !service.WechatProxyHubReady(c.Request.Context()) {
			writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
			return
		}
	} else {
		r := service.ResolveAuthCredentials()
		if r.WechatAppID == "" || r.WechatAppSecret == "" {
			writeAuthFlowError(c, service.ErrPhoneSceneDisabled)
			return
		}
	}
	origin := wxProxyLocalOriginForRequest(c)
	if origin == "" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	gm := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID}
	gf, err := model.GetAuthFlow(grantToken, gm)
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

	pendingID, err := randomCookieID()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pp := wechatPendingPayload{
		Status: "awaiting_confirmation", OriginKind: "self_bind", ExpectedUserID: identity.UserID,
		AuthVersion: identity.UserAuthVersion, CookieID: pendingID,
	}
	var pendingToken, stateToken string
	err = model.RunAuthTxWithFenceRecovery(identity.UserID, func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: grantToken, Match: gm}}); err != nil {
			return err
		}
		t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeWechatPending, Intent: model.PhoneSceneWechatBind,
			UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: authMarshalJSON(pp), ExpiresAt: time.Now().Add(10 * time.Minute),
		})
		if err != nil {
			return err
		}
		pendingToken = t

		pl := wxProxyLocalStatePayload{
			CookieID: pendingID, Origin: origin, Intent: "self_bind",
			ParentPendingID: pendingID, UserID: identity.UserID, SessionID: identity.SessionID,
		}
		st, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: service.AuthFlowPurposeWechatProxyLocalState, Intent: "self_bind",
			UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: authMarshalJSON(pl), ExpiresAt: time.Now().Add(10 * time.Minute),
		})
		if err != nil {
			return err
		}
		stateToken = st
		return nil
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}

	hubOrigin := service.WechatProxyTargetHubForLocal()
	q := url.Values{}
	q.Set("origin", origin)
	q.Set("state", stateToken)
	q.Set("kind", "self_bind")
	q.Set("parent_pending_id", pendingID)

	setApiduoAuthCookie(c, "__Host-wx_pending_"+pendingID, pendingToken, 600, true)
	setApiduoAuthCookie(c, "__Host-wx_flow_"+pendingID, stateToken, 600, true)
	writeAuthFlowSuccess(c, gin.H{
		"auth_url":   hubOrigin + "/api/apiduo/auth/wechat/proxy/authorize?" + q.Encode(),
		"pending_id": pendingID,
		"wx_cid":     pendingID,
		"expires_in": 600,
	})
}
