package controller

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const (
	apiduoPhoneOptionKey = "ApiduoPhoneAuthSettings"
	phoneMaxBodyBytes    = 16 * 1024
	phoneDormantDaysDef  = 90
)

var (
	cookieIDPattern           = regexp.MustCompile(`^[A-Za-z0-9]{8}$`)
	errAuthFlowBad            = errors.New("Authentication flow expired or invalid. Please start again.")
	errResponseAlreadyWritten = errors.New("response already written")
)

// decodeSMSFlowPayload unmarshals a stored SMS flow payload and decrypts its phone number
// into the in-memory-only PhoneE164 field. Use this at EVERY read site of SMS flow payloads.
func decodeSMSFlowPayload(raw string) (smsFlowPayload, error) {
	var p smsFlowPayload
	if common.Unmarshal([]byte(raw), &p) != nil {
		return p, errAuthFlowBad
	}
	phoneE164, err := model.DecryptAuthFlowSecret(p.PhoneCipher)
	if err != nil || phoneE164 == "" {
		return p, errAuthFlowBad
	}
	p.PhoneE164 = phoneE164
	return p, nil
}

func recordSMSFlowFailedAttempt(rawToken string, match model.AuthFlowMatch, currentPayload string, maxAttempts int) (int, bool) {
	cur := currentPayload
	for range 4 {
		var p smsFlowPayload
		if common.Unmarshal([]byte(cur), &p) != nil {
			return maxAttempts, true
		}
		p.FailedAttempts++
		if p.FailedAttempts >= maxAttempts {
			return p.FailedAttempts, true
		}
		nb, _ := common.Marshal(p)
		ok, err := model.UpdateAuthFlowPayload(rawToken, match, cur, string(nb))
		if err == nil && ok {
			return p.FailedAttempts, false
		}
		f2, err := model.GetAuthFlow(rawToken, match)
		if err != nil || f2 == nil {
			return maxAttempts, true
		}
		cur = f2.Payload
	}
	return maxAttempts, true
}

func randomCookieID() (string, error) {
	for range 4 {
		s := common.GetRandomString(8)
		if validCookieID(s) {
			return s, nil
		}
	}
	return "", errors.New("failed to generate cookie id")
}

func validCookieID(s string) bool {
	return cookieIDPattern.MatchString(s)
}

func isPlainHTTPLoopbackRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.TLS != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https") {
		return false
	}
	h := common.NormalizeRequestHostname(c.Request.Host)
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// apiduoAuthCookieWireName maps __Host- cookies to a non-prefixed local name ONLY on
// plain-HTTP loopback requests (browsers refuse to store __Host- cookies without Secure).
// On HTTPS / production this always returns the original __Host- name unchanged.
func apiduoAuthCookieWireName(c *gin.Context, name string) string {
	if strings.HasPrefix(name, "__Host-") && isPlainHTTPLoopbackRequest(c) {
		return "ap_local_" + strings.TrimPrefix(name, "__Host-")
	}
	return name
}

func setApiduoAuthCookie(c *gin.Context, name, value string, maxAge int, httpOnly bool) {
	secure := !isPlainHTTPLoopbackRequest(c)
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     apiduoAuthCookieWireName(c, name),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   secure,
		HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode,
	})
}

func readApiduoCookie(c *gin.Context, name string) string {
	v, err := c.Cookie(apiduoAuthCookieWireName(c, name))
	if err != nil {
		return ""
	}
	return v
}

func strictAuthJSON(c *gin.Context, dst any) bool {
	withSandboxContext(c)
	ct := c.GetHeader("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"success": false, "message": "Content-Type must be application/json"})
		return false
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, phoneMaxBodyBytes)
	if err := common.DecodeJsonBody(c.Request.Body, dst); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return false
	}
	return true
}

func checkAuthOrigin(c *gin.Context) bool {
	origin := strings.TrimRight(strings.TrimSpace(c.GetHeader("Origin")), "/")
	if origin == "" {
		return true
	}
	allowed := common.TrustedBrandOriginSet()
	if allowed[origin] {
		return true
	}
	if site := common.FindBrandSiteByHost(c.Request.Host); site != nil && site.PublicOrigin == origin {
		return true
	}
	if origin == "https://passport.tokenduo.cn" {
		return true
	}
	// Same-origin requests (Origin host:port equals request Host) are always same-site.
	if u, err := url.Parse(origin); err == nil && strings.EqualFold(u.Host, c.Request.Host) {
		return true
	}
	return false
}

func brandPublicOriginForRequest(c *gin.Context) string {
	if c != nil && c.Request != nil {
		if withSandboxContext(c) || common.IsSandboxHostAllowed(c.Request.Host) {
			return requestOriginForCallback(c)
		}
		if site := common.FindBrandSiteByHost(c.Request.Host); site != nil {
			return strings.TrimRight(site.PublicOrigin, "/")
		}
		host := common.NormalizeRequestHostname(c.Request.Host)
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return requestOriginForCallback(c)
		}
		if common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
			if o := strings.TrimRight(common.ApiduoCodingPublicOrigin(), "/"); o != "" {
				return o
			}
		}
	}
	return "https://passport.tokenduo.cn"
}

func requireSessionIdentity(c *gin.Context) (model.AuthSessionIdentity, bool) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required"))
		return model.AuthSessionIdentity{}, false
	}
	if _, isPATSession := model.ParseAccessTokenSessionID(identity.SessionID); isPATSession {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required"))
		return model.AuthSessionIdentity{}, false
	}
	return model.AuthSessionIdentity(identity), true
}

// withSandboxContext attaches sandbox capability to the request context only when
// the server has APIDUO_AUTH_SANDBOX=1 AND the request Host is loopback (or explicitly
// listed in APIDUO_AUTH_SANDBOX_HOSTS).
func withSandboxContext(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if common.IsSandboxHostAllowed(c.Request.Host) {
		if !service.IsAuthSandboxContext(c.Request.Context()) {
			c.Request = c.Request.WithContext(service.WithAuthSandbox(c.Request.Context()))
		}
		return true
	}
	return false
}

func requestOriginForCallback(c *gin.Context) string {
	scheme := "https"
	if c.Request.TLS == nil {
		scheme = "http"
	}
	if proto := c.GetHeader("X-Forwarded-Proto"); proto == "https" || proto == "http" {
		scheme = proto
	}
	return scheme + "://" + c.Request.Host
}

func writeAuthFlowError(c *gin.Context, err error) {
	if err == nil || errors.Is(err, errResponseAlreadyWritten) {
		return
	}
	if errors.Is(err, model.ErrAuthFlowInvalid) || errors.Is(err, model.ErrAuthFlowExpired) || errors.Is(err, model.ErrAuthFlowConsumed) || errors.Is(err, errAuthFlowBad) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "auth_flow_invalid", "message": "Authentication session expired. Please try again."})
		return
	}
	if errors.Is(err, service.ErrSMSTooFrequent) {
		c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "code": "too_frequent", "message": err.Error()})
		return
	}
	if errors.Is(err, service.ErrSMSDailyLimit) || errors.Is(err, service.ErrSMSBudgetExhausted) || errors.Is(err, service.ErrWechatBindSMSQuota) {
		c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "code": "sms_limit_exceeded", "message": err.Error()})
		return
	}
	if errors.Is(err, service.ErrPhonePrefixBlocked) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "phone_prefix_blocked", "message": err.Error()})
		return
	}
	if errors.Is(err, service.ErrPhoneSceneDisabled) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "auth_method_disabled", "message": err.Error()})
		return
	}
	if errors.Is(err, service.ErrSMSAuthUnavailable) {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage(err.Error()))
		return
	}
	if errors.Is(err, model.ErrMobileAlreadyBound) || errors.Is(err, model.ErrWechatAlreadyBound) || errors.Is(err, model.ErrExternalIdentityAlreadyClaimed) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage(err.Error()))
		return
	}
	if errors.Is(err, model.ErrLastLoginMethod) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Add another login method before unlinking this account."))
		return
	}
	if errors.Is(err, service.ErrPowRequired) {
		c.JSON(http.StatusOK, gin.H{"success": false, "code": "pow_required", "message": err.Error()})
		return
	}
	if errors.Is(err, service.ErrCaptchaRejected) {
		c.JSON(http.StatusOK, gin.H{"success": false, "code": "captcha_rejected", "message": err.Error()})
		return
	}
	common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
}

func writeAuthFlowSuccess(c *gin.Context, data any) {
	setAuthNoStore(c)
	common.ApiSuccess(c, data)
}

// ─────────────────────────────────────────────────────────────────────────────
// PhoneAuth runtime settings (persisted under own option key via model.MutateOption)
// ─────────────────────────────────────────────────────────────────────────────

func refreshPhoneAuthSettings() {
	// Reload synchronously from OptionMap without any detached background poller reading globals.
	common.ReloadPhoneAuthSettingsFromOptions()
}

// ─────────────────────────────────────────────────────────────────────────────
// Preflight checks
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoPhoneAuthPreflight() error {
	cfg := common.GetPhoneAuthSettings()
	if !cfg.SMSEnabled && !cfg.WechatEnabled {
		return nil
	}
	if strings.TrimSpace(common.SessionSecret) == "" {
		return errors.New("SESSION_SECRET must be explicitly configured")
	}
	if strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER")) == "" {
		return errors.New("APIDUO_PHONE_PEPPER is required when phone or WeChat login is enabled")
	}
	if cfg.SMSEnabled {
		if !common.RedisEnabled || common.RDB == nil {
			return errors.New("SMS login requires REDIS_CONN_STRING (Redis enabled)")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := common.RDB.Ping(ctx).Err()
		cancel()
		if err != nil {
			return errors.New("SMS login Redis ping failed")
		}
		if strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER")) == "" {
			return errors.New("APIDUO_PHONE_PEPPER is required when SMS login is enabled")
		}
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// SMS send orchestration shared by all send endpoints (SQL Intent + SchemeName isolation)
// ─────────────────────────────────────────────────────────────────────────────

type smsFlowPayload struct {
	// PhoneCipher stores AES-256-GCM(base64) of E.164 so plaintext phone numbers never
	// sit in auth_flows.payload. PhoneE164 is in-memory only (`json:"-"`).
	PhoneCipher      string `json:"phone_cipher,omitempty"`
	PhoneE164        string `json:"-"`
	SubjectHash      string `json:"subject_hash"`
	Gen              int64  `json:"gen"`
	FailedAttempts   int    `json:"failed_attempts"`
	CookieID         string `json:"cookie_id"`
	PurposeKey       string `json:"purpose_key"`
	SchemeName       string `json:"scheme_name"`
	SMSProvider      string `json:"sms_provider,omitempty"`
	ParentPendingID  string `json:"parent_pending_id,omitempty"`
	ParentDeviceID   string `json:"parent_device_id,omitempty"`
	RequesterUserID  int    `json:"requester_user_id,omitempty"`
	RequesterSession string `json:"requester_session,omitempty"`
	InviteCode       string `json:"invite_code,omitempty"`
}

func purposeKeyForSMSIntent(intent string) (dbPurpose, scheme, genPurpose string) {
	switch intent {
	case model.PhoneSceneLogin:
		return model.AuthFlowPurposeApiduoSMS, service.PhoneSchemeLogin, "login"
	case model.PhoneSceneWechatBind:
		return model.AuthFlowPurposeApiduoSMS, service.PhoneSchemeWxBind, "wxbind"
	case model.PhoneSceneBind:
		return model.AuthFlowPurposeApiduoSMS, service.PhoneSchemeBind, "bind"
	case model.PhoneScenePhoneRebind:
		return model.AuthFlowPurposeApiduoSMS, service.PhoneSchemeRebind, "rebind"
	case model.PhoneSceneStepUp:
		return model.AuthFlowPurposeStepUpSMS, service.PhoneSchemeStepUp, "stepup"
	case model.PhoneSceneDeviceSMS:
		return model.AuthFlowPurposeDeviceSMS, service.PhoneSchemeDevice, "device"
	}
	return model.AuthFlowPurposeApiduoSMS, service.PhoneSchemeLogin, "login"
}

func schemeForIntent(intent string) string {
	_, scheme, _ := purposeKeyForSMSIntent(intent)
	return scheme
}

func sendSMSFlowForScene(c *gin.Context, phoneE164, intent, cookiePrefix string, meta smsFlowPayload) (string, string, error) {
	withSandboxContext(c)
	refreshPhoneAuthSettings()
	if err := enforceSMSIntentPolicy(c, intent); err != nil {
		return "", "", err
	}
	if service.IsPhonePrefixBlocked(phoneE164, common.GetPhoneAuthAdminSettings().BlockVirtualPrefixes) {
		return "", "", service.ErrPhonePrefixBlocked
	}
	dbPurpose, scheme, genPurpose := purposeKeyForSMSIntent(intent)
	ctx := c.Request.Context()

	// Per-WeChat-pending anti-abuse: one WeChat QR login may trigger at most 3 SMS sends total
	// (across ANY phone numbers tried) with per-pending cooldown, so a scanner cannot rotate
	// phone numbers for 10 minutes under a single WeChat identity.
	var releasePending func()
	if intent == model.PhoneSceneWechatBind && meta.ParentPendingID != "" {
		rel, err := service.ReserveWechatPendingBindSMS(ctx, meta.ParentPendingID, 3)
		if err != nil {
			return "", "", err
		}
		releasePending = rel
	}
	releaseAll := func() {
		if releasePending != nil {
			releasePending()
		}
	}

	clientIP := c.ClientIP()
	release, err := service.ReserveSMSQuota(ctx, phoneE164, scheme, clientIP)
	if err != nil {
		releaseAll()
		return "", "", err
	}
	releaseFailed := func() {
		release()
		releaseAll()
	}
	smsProvider := service.ActiveSMSProviderForNewSend()
	if err = service.SendSMSViaProvider(ctx, smsProvider, phoneE164, scheme); err != nil {
		releaseFailed()
		return "", "", service.ErrSMSAuthUnavailable
	}
	gen, err := service.IncrSMSGeneration(ctx, genPurpose, phoneE164)
	if err != nil {
		releaseFailed()
		return "", "", service.ErrSMSAuthUnavailable
	}
	cookieID, err := randomCookieID()
	if err != nil {
		releaseFailed()
		return "", "", err
	}
	cipherPhone, err := model.EncryptAuthFlowSecret(phoneE164)
	if err != nil {
		releaseFailed()
		return "", "", err
	}
	meta.PhoneCipher = cipherPhone
	meta.SubjectHash = model.MobileSubjectHash(phoneE164)
	meta.Gen = gen
	meta.FailedAttempts = 0
	meta.CookieID = cookieID
	meta.PurposeKey = genPurpose
	meta.SchemeName = scheme
	meta.SMSProvider = smsProvider
	payloadBytes, err := common.Marshal(meta)
	if err != nil {
		release()
		return "", "", err
	}
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   dbPurpose,
		Intent:    intent,
		UserId:    meta.RequesterUserID,
		SessionId: meta.RequesterSession,
		Payload:   string(payloadBytes),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		release()
		return "", "", err
	}
	if cookiePrefix != "" {
		setApiduoAuthCookie(c, cookiePrefix+cookieID, token, 300, true)
	}
	return cookieID, token, nil
}

func smsAvailableForRequest(c *gin.Context) bool {
	withSandboxContext(c)
	if service.IsAuthSandboxContext(c.Request.Context()) {
		return common.GetPhoneAuthAdminSettings().SMSEnabled
	}
	return common.GetPhoneAuthSettings().SMSEnabled
}

func wechatAvailableForRequest(c *gin.Context) bool {
	withSandboxContext(c)
	if service.IsAuthSandboxContext(c.Request.Context()) {
		return common.GetPhoneAuthAdminSettings().WechatEnabled
	}
	if pol, ok := service.ResolveHostAuthPolicy(c.Request.Host); ok {
		if !pol.WechatLogin {
			return false
		}
		// WeChat explicitly enabled in hot policy for this host:
		if up := service.WechatProxyUpstreamOrigin(); up != "" {
			return service.WechatProxyHubReady(c.Request.Context())
		}
		r := service.ResolveAuthCredentials()
		return r.WechatAppID != "" && r.WechatAppSecret != ""
	}
	if service.WechatProxyEnabledForHost(c.Request.Host) {
		if !common.GetPhoneAuthAdminSettings().WechatEnabled {
			return false
		}
		// Only surface the WeChat button once the hub actually holds AppID+AppSecret.
		// As soon as you store credentials on the hub, all satellites light up within 30s.
		if up := service.WechatProxyUpstreamOrigin(); up != "" {
			return service.WechatProxyHubReady(c.Request.Context())
		}
		r := service.ResolveAuthCredentials()
		return r.WechatAppID != "" && r.WechatAppSecret != ""
	}
	return common.GetPhoneAuthSettings().WechatEnabled && service.ResolveAuthCredentials().WechatAppID != ""
}

// wechatBindPhoneAvailableForRequest: post-WeChat OAuth phone binding (independent
// wechat_bind_phone_enabled switch + SMS channel switch). Pending phone tickets are only minted
// after a verified WeChat OAuth handoff, so SMS gating here does not re-require AppSecret.
func wechatBindPhoneAvailableForRequest(c *gin.Context) bool {
	refreshPhoneAuthSettings()
	return common.GetPhoneAuthAdminSettings().WechatBindPhoneEnabled &&
		smsAvailableForRequest(c)
}

// anonymousPhoneLoginAvailableForRequest: anonymous /sms/send + /sms/verify direct phone login
// (requires SMS channel switch + anonymous_phone_login_enabled switch; default OFF).
// anonymousPhoneLoginAvailableForRequest reports whether /sms/send + /sms/verify with
// PhoneSceneLogin is allowed for this request Host. This covers BOTH anonymous phone
// login and phone-first registration (new phone numbers create an account at verify time).
func anonymousPhoneLoginAvailableForRequest(c *gin.Context) bool {
	refreshPhoneAuthSettings()
	if !smsAvailableForRequest(c) {
		return false
	}
	if pol, ok := service.ResolveHostAuthPolicy(c.Request.Host); ok {
		if pol.MobileLogin || pol.MobileRegister {
			return true
		}
		return false
	}
	hostAllowlisted := service.AnonymousPhoneAllowedForHost(c.Request.Host)
	if !common.GetPhoneAuthAdminSettings().AnonymousPhoneLoginEnabled && !hostAllowlisted {
		return false
	}
	if site := common.FindBrandSiteByHost(c.Request.Host); site != nil {
		for _, m := range site.AuthMethods {
			if m == "mobile" {
				return true
			}
		}
		return false
	}
	return true
}

// enforceSMSIntentPolicy validates server-side switch policy for a given SMS scene.
// Called BOTH at send time and at verify time (where applicable) so toggling a switch off
// immediately blocks new anonymous logins even for already-issued flows.
func enforceSMSIntentPolicy(c *gin.Context, intent string) error {
	admin := common.GetPhoneAuthAdminSettings()
	// Layer 1: admin feature switches (explicit policy refusal -> 403 auth_method_disabled).
	switch intent {
	case model.PhoneSceneLogin:
		if !admin.SMSEnabled || !anonymousPhoneLoginAvailableForRequest(c) {
			return service.ErrPhoneSceneDisabled
		}
	case model.PhoneSceneWechatBind:
		if !admin.SMSEnabled || !admin.WechatBindPhoneEnabled {
			return service.ErrPhoneSceneDisabled
		}
	case model.PhoneSceneBind, model.PhoneScenePhoneRebind, model.PhoneSceneStepUp, model.PhoneSceneDeviceSMS:
		if !admin.SMSEnabled {
			return service.ErrSMSAuthUnavailable
		}
	default:
		return service.ErrPhoneSceneDisabled
	}
	// Layer 2: effective SMS channel readiness (PNVS credentials / pepper) -> 503 unavailable.
	if !smsAvailableForRequest(c) {
		return service.ErrSMSAuthUnavailable
	}
	return nil
}

func smsResendCooldownSeconds() int {
	refreshPhoneAuthSettings()
	sec := common.GetPhoneAuthSettings().ResendCooldownSeconds
	if sec <= 0 {
		return 60
	}
	return sec
}

// sandboxDebugFields returns debug_code only for sandbox-enabled loopback/allowlisted hosts.
func sandboxDebugFields(c *gin.Context, phoneE164, scheme string) gin.H {
	if !withSandboxContext(c) {
		return nil
	}
	code := service.SandboxSMSDebugCode(phoneE164, scheme)
	if code == "" {
		return gin.H{"sandbox_mode": true}
	}
	return gin.H{"sandbox_mode": true, "debug_code": code}
}

// verifySMSFlowShared runs local flow + Cookie + generation check, CAS failed_attempts increment,
// PNVS cloud verification, and final pre-commit generation re-check.
// Returns verified payload on success. It never consumes the flow in DB (caller consumes inside its own business transaction).
func verifySMSFlowShared(c *gin.Context, rawToken string, match model.AuthFlowMatch, cookiePrefix, flowID, code string) (*smsFlowPayload, error) {
	if rawToken == "" || flowID == "" || strings.TrimSpace(code) == "" {
		return nil, errAuthFlowBad
	}
	if match.Intent == model.PhoneSceneStepUp {
		// step-up sms uses its own purpose
		match.Purpose = model.AuthFlowPurposeStepUpSMS
	}
	flow, err := model.GetAuthFlow(rawToken, match)
	if err != nil {
		return nil, errAuthFlowBad
	}
	var p smsFlowPayload
	if common.Unmarshal([]byte(flow.Payload), &p) != nil || p.CookieID != flowID || p.FailedAttempts >= 5 {
		if p.FailedAttempts >= 5 {
			model.MarkAuthFlowConsumedBestEffort(rawToken, match.Purpose)
		}
		return nil, errAuthFlowBad
	}
	phoneE164, err := model.DecryptAuthFlowSecret(p.PhoneCipher)
	if err != nil || phoneE164 == "" {
		return nil, errAuthFlowBad
	}
	clientIP := c.ClientIP()
	if service.IsSMSVerifySourceBlocked(phoneE164, clientIP) {
		return nil, service.ErrSMSTooFrequent
	}
	// Cloud verification first (3.5s timeout): transient cloud/network errors do NOT burn user attempts.
	cctx, cancel := context.WithTimeout(c.Request.Context(), 3500*time.Millisecond)
	res := service.CheckSMSCodeForProvider(cctx, phoneE164, code, p.SchemeName, p.SMSProvider)
	cancel()
	if res.Err != nil {
		return nil, common.NewMessage("SMS verification service temporarily unavailable. Please retry.")
	}
	if !res.Pass {
		service.RecordSMSVerifyFailure(phoneE164, clientIP)
		attempts, exhausted := recordSMSFlowFailedAttempt(rawToken, match, flow.Payload, 5)
		if exhausted || attempts >= 5 {
			model.MarkAuthFlowConsumedBestEffort(rawToken, match.Purpose)
			return nil, errAuthFlowBad
		}
		c.JSON(http.StatusOK, gin.H{
			"success":         false,
			"code":            "invalid_sms_code",
			"remaining_tries": max(0, 5-attempts),
			"message":         "Verification code incorrect",
		})
		return nil, errResponseAlreadyWritten
	}
	// Re-check generation right before business transaction to close the TOCTOU window.
	latestGen, err := service.GetSMSGeneration(context.Background(), p.PurposeKey, phoneE164)
	if err != nil || latestGen != p.Gen {
		model.MarkAuthFlowConsumedBestEffort(rawToken, match.Purpose)
		return nil, errAuthFlowBad
	}
	service.ClearSMSVerifyFailures(phoneE164, clientIP)
	p.PhoneE164 = phoneE164
	p.SubjectHash = model.MobileSubjectHash(phoneE164)
	return &p, nil
}

func handleSMSPassThenRollback(token, dbPurpose, phoneE164, schemeName string, userID int) {
	model.MarkAuthFlowConsumedBestEffort(token, dbPurpose)
	// Release cooldown for this specific scheme so user can immediately request a fresh code.
	service.ReleasePhoneCooldown(phoneE164, schemeName)
	if userID > 0 {
		model.RecoverUserAuthFence(userID)
	}
}

func respondRetrySendCode(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"code":    "retry_send_code",
		"message": "Operation conflicted with another request. Please request a new verification code.",
	})
}

// isMobileRegistrationAllowed reports automatic registration of NEW phone numbers.
// In WeChat-priority model, new phone numbers are anchored via WeChat sign-in + phone binding
// (PhoneSceneWechatBind branch A), which is allowed whenever WeChat-bind-phone is enabled.
// Pure password/anonymous paths cannot create new phone-only accounts when anonymous phone login is off.
func isMobileRegistrationAllowed(brandSite *common.BrandSite) bool {
	if !common.RegisterEnabled || operation_setting.SelfUseModeEnabled {
		return false
	}
	cfg := common.GetPhoneAuthSettings()
	if !cfg.MobileRegisterEnabled {
		return false
	}
	if brandSite != nil && !brandSite.MobileRegisterEnabled {
		return false
	}
	return true
}

func isMobileRegistrationAllowedForRequest(c *gin.Context, brandSite *common.BrandSite) bool {
	if !common.RegisterEnabled || operation_setting.SelfUseModeEnabled {
		return false
	}
	if pol, ok := service.ResolveHostAuthPolicy(c.Request.Host); ok {
		return pol.MobileRegister && smsAvailableForRequest(c)
	}
	if !isMobileRegistrationAllowed(brandSite) {
		return false
	}
	return anonymousPhoneLoginAvailableForRequest(c)
}
