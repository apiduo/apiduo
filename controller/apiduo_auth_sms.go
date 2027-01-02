package controller

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ─────────────────────────────────────────────────────────────────────────────
// Public site-config & PoW challenge
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthSiteConfig(c *gin.Context) {
	withSandboxContext(c)
	site := common.FindBrandSiteByHost(c.Request.Host)
	cfg := common.DefaultPhoneAuthSettings()
	refreshPhoneAuthSettings()
	cfg = common.GetPhoneAuthSettings()

	authMethods := []string{"wechat", "mobile", "password"}
	siteName := ""
	logo := ""
	icp := ""
	mobileReg := cfg.MobileRegisterEnabled && common.RegisterEnabled && !operation_setting.SelfUseModeEnabled
	passwordLogin := common.PasswordLoginEnabled
	passwordReg := common.PasswordRegisterEnabled
	if site != nil {
		authMethods = site.AuthMethods
		siteName = site.SiteName
		logo = site.Logo
		icp = site.ICPNumber
		mobileReg = site.MobileRegisterEnabled && mobileReg
		passwordLogin = site.PasswordLoginEnabled
	}

	wechatAvailable := wechatAvailableForRequest(c)
	anonymousSMSAvailable := anonymousPhoneLoginAvailableForRequest(c)

	// Hot per-host policy (options.ApiduoHostAuthPolicies) overrides login methods &
	// registration switches for matching hosts with zero container restarts.
	captchaSceneID, captchaPrefix, captchaRegion := service.CaptchaPublicConfig()
	sandboxMode := service.IsAuthSandboxContext(c.Request.Context())
	captchaEnabled := captchaSceneID != "" && !sandboxMode
	if pol, ok := service.ResolveHostAuthPolicy(c.Request.Host); ok {
		authMethods = []string{}
		if pol.PasswordLogin && common.PasswordLoginEnabled {
			authMethods = append(authMethods, "password")
		}
		if pol.MobileLogin || pol.MobileRegister {
			if smsAvailableForRequest(c) {
				authMethods = append(authMethods, "mobile")
			}
		}
		if pol.WechatLogin && wechatAvailable {
			authMethods = append(authMethods, "wechat")
		}
		passwordLogin = pol.PasswordLogin && common.PasswordLoginEnabled
		passwordReg = pol.PasswordRegister && common.RegisterEnabled && !operation_setting.SelfUseModeEnabled
		mobileReg = pol.MobileRegister && common.RegisterEnabled && !operation_setting.SelfUseModeEnabled && smsAvailableForRequest(c)
		writeAuthFlowSuccess(c, gin.H{
			"site_name":                 siteName,
			"logo":                      logo,
			"icp_number":                icp,
			"auth_methods":              authMethods,
			"mobile_register_enabled":   mobileReg,
			"password_login_enabled":    passwordLogin,
			"password_register_enabled": passwordReg,
			"wechat_bind_phone_enabled": refreshAndGetWechatBindPhoneEnabled(),
			"captcha_scene_id":          func() string { id, _, _ := service.CaptchaPublicConfig(); return id }(),
			"captcha_prefix":            func() string { _, p, _ := service.CaptchaPublicConfig(); return p }(),
			"captcha_region":            func() string { _, _, r := service.CaptchaPublicConfig(); return r }(),
			"captcha_enabled": func() bool {
				id, _, _ := service.CaptchaPublicConfig()
				return id != "" && !service.IsAuthSandboxContext(c.Request.Context())
			}(),
			"sandbox_mode":                      service.IsAuthSandboxContext(c.Request.Context()),
			"resend_cooldown":                   smsResendCooldownSeconds(),
			"passkey_enabled":                   system_setting.PasskeySettingsSnapshot().Enabled,
			"legacy_password_migration_enabled": cfg.LegacyPasswordMigrationEnabled,
		})
		return
	}

	if !anonymousSMSAvailable {
		authMethods = filterStrings(authMethods, "mobile")
	}
	if !wechatAvailable {
		authMethods = filterStrings(authMethods, "wechat")
	}
	if !passwordLogin {
		authMethods = filterStrings(authMethods, "password")
	}
	if len(authMethods) == 0 && !anonymousSMSAvailable {
		authMethods = []string{}
	}
	passwordReg = passwordReg && !service.PhonePasswordRegisterForbidden(c.Request.Host)
	writeAuthFlowSuccess(c, gin.H{
		"site_name":                         siteName,
		"logo":                              logo,
		"icp_number":                        icp,
		"auth_methods":                      authMethods,
		"mobile_register_enabled":           mobileReg && anonymousSMSAvailable,
		"password_login_enabled":            passwordLogin,
		"password_register_enabled":         passwordReg,
		"wechat_bind_phone_enabled":         refreshAndGetWechatBindPhoneEnabled(),
		"captcha_scene_id":                  captchaSceneID,
		"captcha_prefix":                    captchaPrefix,
		"captcha_region":                    captchaRegion,
		"captcha_enabled":                   captchaEnabled,
		"sandbox_mode":                      sandboxMode,
		"resend_cooldown":                   smsResendCooldownSeconds(),
		"passkey_enabled":                   system_setting.PasskeySettingsSnapshot().Enabled,
		"legacy_password_migration_enabled": cfg.LegacyPasswordMigrationEnabled,
	})
}

func refreshAndGetWechatBindPhoneEnabled() bool {
	refreshPhoneAuthSettings()
	return common.GetPhoneAuthAdminSettings().WechatBindPhoneEnabled
}

func filterStrings(in []string, drop string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

func ApiduoAuthPowChallenge(c *gin.Context) {
	withSandboxContext(c)
	token, difficulty, err := service.IssuePoWForDegraded(c.ClientIP())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAuthFlowSuccess(c, gin.H{"pow_token": token, "difficulty": difficulty, "expires_in": 300, "pow_fallback_allowed": service.CAPTCHAConfigured()})
}

// ─────────────────────────────────────────────────────────────────────────────
// Dormant gate & step_challenge helper (shared with sms/verify, wechat handoff, complete-bind-phone)
// ─────────────────────────────────────────────────────────────────────────────

type stepChallengePayload struct {
	Kind            string `json:"kind"` // "dormant" or "device_sms"
	AuthVersion     int64  `json:"auth_version"`
	FailedAttempts  int    `json:"failed_attempts"`
	ResumePendingID string `json:"resume_pending_id,omitempty"`
	CookieID        string `json:"cookie_id"`
}

func mobileLastActiveUnix(uai *model.UserIdentity, user *model.User) int64 {
	if uai != nil {
		if uai.LastVerifiedAt > 0 {
			return uai.LastVerifiedAt
		}
		if uai.VerifiedAt > 0 {
			return uai.VerifiedAt
		}
	}
	if user != nil && user.CreatedAt > 0 {
		return user.CreatedAt
	}
	return time.Now().Unix()
}

// shouldEnforceDormantGate is fail-closed: DB errors while checking assets return enforced=true.
func shouldEnforceDormantGate(uai *model.UserIdentity, user *model.User) bool {
	if user == nil {
		return false
	}
	refreshPhoneAuthSettings()
	days := common.GetPhoneAuthSettings().DormantDaysThreshold
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	if mobileLastActiveUnix(uai, user) >= cutoff {
		return false
	}
	has, err := model.UserHasAssets(user.Id)
	if err != nil {
		return true
	}
	return has
}

// availableStepChallengeMethods returns ONLY independent factors for dormant challenges.
// SMS to the same phone is never an independent factor for a dormant account.
func availableStepChallengeMethods(userID int, kind string) []string {
	methods := []string{}
	st, err := model.GetUserVerificationState(userID)
	if err == nil && st != nil && st.HasPassword {
		methods = append(methods, "password")
	}
	if kind == "dormant" {
		if ws, err := model.ListUserIdentitiesByProvider(userID, model.AuthIdentityProviderWechatOpen); err == nil && len(ws) > 0 {
			methods = append(methods, "wechat")
		}
		return methods
	}
	// device_sms (new-device confirmation for WeChat login) is a possession proof of the bound phone.
	return append(methods, "sms")
}

// ─────────────────────────────────────────────────────────────────────────────
// SMS Login / Auto-register
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthSMSSend(c *gin.Context) {
	var req struct {
		Phone        string `json:"phone"`
		CaptchaParam string `json:"captcha_param"`
		PowToken     string `json:"pow_token"`
		PowNonce     string `json:"pow_nonce"`
		InviteCode   string `json:"invite_code"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	brandSite := common.FindBrandSiteByHost(c.Request.Host)
	if err := enforceSMSIntentPolicy(c, model.PhoneSceneLogin); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	if service.IsPhonePrefixBlocked(phoneE164, common.GetPhoneAuthAdminSettings().BlockVirtualPrefixes) {
		writeAuthFlowError(c, service.ErrPhonePrefixBlocked)
		return
	}
	_ = brandSite
	if err := service.VerifyActionCaptcha(c.Request.Context(), req.CaptchaParam, req.PowToken, req.PowNonce, c.ClientIP()); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	invite := strings.TrimSpace(req.InviteCode)
	if len(invite) > 32 {
		invite = ""
	}
	flowID, _, err := sendSMSFlowForScene(c, phoneE164, model.PhoneSceneLogin, "__Host-sms_flow_", smsFlowPayload{InviteCode: invite})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	resp := gin.H{"flow_id": flowID, "resend_after": smsResendCooldownSeconds(), "expires_in": 300}
	for k, v := range sandboxDebugFields(c, phoneE164, service.PhoneSchemeLogin) {
		resp[k] = v
	}
	writeAuthFlowSuccess(c, resp)
}

func ApiduoAuthSMSVerify(c *gin.Context) {
	start := time.Now()
	defer func() {
		// Timing jitter pad to blunt phone-number enumeration side-channels.
		elapsed := time.Since(start)
		if elapsed < 120*time.Millisecond {
			time.Sleep(120*time.Millisecond - elapsed)
		}
	}()
	var req struct {
		FlowID string `json:"flow_id"`
		Code   string `json:"code"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if !validCookieID(req.FlowID) {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	// Re-check anonymous switch at verify time: turning off anonymous_phone_login_enabled must
	// immediately refuse outstanding SMS flows too (not just new sends).
	if err := enforceSMSIntentPolicy(c, model.PhoneSceneLogin); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	rawToken := readApiduoCookie(c, "__Host-sms_flow_"+req.FlowID)
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeApiduoSMS, Intent: model.PhoneSceneLogin}
	p, err := verifySMSFlowShared(c, rawToken, match, "__Host-sms_flow_", req.FlowID, req.Code)
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	brandSite := common.FindBrandSiteByHost(c.Request.Host)
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", p.SubjectHash)
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	if uai != nil {
		user, err := model.GetUserById(uai.UserId, false)
		if err != nil || user.Status != common.UserStatusEnabled {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		if shouldEnforceDormantGate(uai, user) {
			// Create step_challenge in its own transaction without consuming SMS flow yet?
			// Consume SMS flow and create challenge together inside a tx.
			cookieID, err := randomCookieID()
			if err != nil {
				writeAuthFlowError(c, err)
				return
			}
			var deviceToken string
			txErr := model.DB.Transaction(func(tx *gorm.DB) error {
				if _, err := model.LockUserForUpdateTx(tx, user.Id); err != nil {
					return err
				}
				if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
					return err
				}
				pl := stepChallengePayload{Kind: "dormant", AuthVersion: user.AuthVersion, CookieID: cookieID}
				pb, _ := common.Marshal(pl)
				t, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
					Purpose: model.AuthFlowPurposeStepChallenge, Intent: "dormant", UserId: user.Id,
					Payload: string(pb), ExpiresAt: time.Now().Add(10 * time.Minute),
				})
				deviceToken = t
				return err
			})
			if txErr != nil {
				handleSMSPassThenRollback(rawToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, user.Id)
				respondRetrySendCode(c)
				return
			}
			setApiduoAuthCookie(c, "__Host-device_"+cookieID, deviceToken, 600, true)
			setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
			writeAuthFlowSuccess(c, gin.H{
				"next_step":    "dormant_verify",
				"device_id":    cookieID,
				"phone_masked": model.MaskPhoneE164(p.PhoneE164),
				"methods":      availableStepChallengeMethods(user.Id, "dormant"),
				"expires_in":   600,
			})
			return
		}
		// Normal login for existing phone user: re-verify mobile slot still owns this subject under lock.
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			locked, err := model.LockUserForUpdateTx(tx, user.Id)
			if err != nil || locked.Status != common.UserStatusEnabled {
				return errAuthFlowBad
			}
			curMobile, err := model.GetUserMobileIdentityWithTx(tx, user.Id)
			if err != nil || curMobile == nil || curMobile.SubjectHash != p.SubjectHash {
				return errAuthFlowBad
			}
			if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
				return err
			}
			return model.TouchMobileLastVerified(tx, user.Id, time.Now().Unix())
		})
		if txErr != nil {
			handleSMSPassThenRollback(rawToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, user.Id)
			respondRetrySendCode(c)
			return
		}
		setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
		c.Set("login_method", "sms")
		setupLogin(user, nil, c)
		return
	}

	// Phone not registered: check registration allowed (post-verification so no pre-check enumeration).
	if !isMobileRegistrationAllowedForRequest(c, brandSite) {
		model.MarkAuthFlowConsumedBestEffort(rawToken, model.AuthFlowPurposeApiduoSMS)
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Mobile registration is currently disabled"))
		return
	}
	// Atomic transaction: consume SMS flow + create user + claim identity.
	var newUser *model.User
	txErr := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
			return err
		}
		u, err := model.CreatePhoneUserWithTx(tx, p.PhoneE164)
		if err != nil {
			return err
		}
		if _, err := model.PutUserIdentityWithTx(tx, u.Id, model.AuthIdentityProviderMobile, "", p.PhoneE164, ""); err != nil {
			return err
		}
		newUser = u
		return nil
	})
	if txErr != nil {
		// Concurrent request may have just registered this phone; retry lookup once.
		if existing, _ := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", p.SubjectHash); existing != nil {
			if user, err := model.GetUserById(existing.UserId, false); err == nil && user.Status == common.UserStatusEnabled {
				retryTx := model.DB.Transaction(func(tx *gorm.DB) error {
					if _, err := model.LockUserForUpdateTx(tx, user.Id); err != nil {
						return err
					}
					curMobile, err := model.GetUserMobileIdentityWithTx(tx, user.Id)
					if err != nil || curMobile == nil || curMobile.SubjectHash != p.SubjectHash {
						return errAuthFlowBad
					}
					if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: rawToken, Match: match}}); err != nil {
						return err
					}
					return model.TouchMobileLastVerified(tx, user.Id, time.Now().Unix())
				})
				if retryTx == nil {
					setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
					c.Set("login_method", "sms")
					setupLogin(user, nil, c)
					return
				}
			}
		}
		handleSMSPassThenRollback(rawToken, model.AuthFlowPurposeApiduoSMS, p.PhoneE164, p.SchemeName, 0)
		respondRetrySendCode(c)
		return
	}
	inviterId := resolveAffInviteCodeID(p.InviteCode)
	newUser.FinishInsert(inviterId)
	_ = model.PublishUserAuthCache(newUser.Id)
	setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
	c.Set("login_method", "sms")
	setupLogin(newUser, nil, c)
}

func resolveAffInviteCodeID(code string) int {
	code = strings.TrimSpace(code)
	if code == "" {
		return 0
	}
	var u model.User
	if err := model.DB.Select("id", "status").Where("aff_code = ?", code).First(&u).Error; err != nil {
		return 0
	}
	if u.Status != common.UserStatusEnabled {
		return 0
	}
	return u.Id
}

// ─────────────────────────────────────────────────────────────────────────────
// Session-bound phone SMS send + bind / rebind / unbind
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthPhoneSMSSend(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		Phone        string `json:"phone"`
		Scene        string `json:"scene"`
		CaptchaParam string `json:"captcha_param"`
		PowToken     string `json:"pow_token"`
		PowNonce     string `json:"pow_nonce"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if req.Scene != model.PhoneSceneBind && req.Scene != model.PhoneScenePhoneRebind {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid scene"))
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
	flowID, _, err := sendSMSFlowForScene(c, phoneE164, req.Scene, "__Host-sms_flow_", smsFlowPayload{
		RequesterUserID:  identity.UserID,
		RequesterSession: identity.SessionID,
	})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	resp := gin.H{"flow_id": flowID, "resend_after": smsResendCooldownSeconds(), "expires_in": 300}
	for k, v := range sandboxDebugFields(c, phoneE164, schemeForIntent(req.Scene)) {
		resp[k] = v
	}
	writeAuthFlowSuccess(c, resp)
}

func ApiduoAuthPhoneBind(c *gin.Context) {
	handlePhoneBindOrRebind(c, false)
}

func ApiduoAuthPhoneRebind(c *gin.Context) {
	handlePhoneBindOrRebind(c, true)
}

func handlePhoneBindOrRebind(c *gin.Context, allowReplace bool) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		GrantToken string `json:"grant_token"`
		FlowID     string `json:"flow_id"`
		Code       string `json:"code"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if !validCookieID(req.FlowID) {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	intent := model.PhoneSceneBind
	if allowReplace {
		intent = model.PhoneScenePhoneRebind
	}
	dbPurpose, _, _ := purposeKeyForSMSIntent(intent)
	smsToken := readApiduoCookie(c, "__Host-sms_flow_"+req.FlowID)
	smsMatch := model.AuthFlowMatch{Purpose: dbPurpose, Intent: intent, UserId: identity.UserID}
	smsFlow, err := model.GetAuthFlow(smsToken, smsMatch)
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	p, pErr := decodeSMSFlowPayload(smsFlow.Payload)
	if pErr != nil || p.RequesterUserID != identity.UserID {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}

	// Pre-check grant context without consuming yet.
	expectedAction := "phone.bind"
	if allowReplace {
		expectedAction = "phone.rebind"
	}
	expectedCtx := stepUpContextHash(expectedAction, p.PhoneE164, identity.UserID)
	grantFlow, err := model.GetAuthFlow(req.GrantToken, model.AuthFlowMatch{
		Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID,
	})
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	var gp stepUpGrantPayload
	if common.Unmarshal([]byte(grantFlow.Payload), &gp) != nil || gp.Action != expectedAction || gp.ContextHash != expectedCtx ||
		gp.UserAuthVersion != identity.UserAuthVersion || gp.SessionVersion != identity.SessionVersion {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}

	// Cloud verify SMS code outside DB transaction; allow up to 5 attempts before consuming the flow.
	res := service.CheckSMSCodeForProvider(c.Request.Context(), p.PhoneE164, req.Code, p.SchemeName, p.SMSProvider)
	if res.Err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("SMS verification temporarily unavailable"))
		return
	}
	if !res.Pass {
		service.RecordSMSVerifyFailure(p.PhoneE164, c.ClientIP())
		attempts, exhausted := recordSMSFlowFailedAttempt(smsToken, smsMatch, smsFlow.Payload, 5)
		if exhausted || attempts >= 5 {
			model.MarkAuthFlowConsumedBestEffort(smsToken, dbPurpose)
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success":         false,
			"code":            "invalid_sms_code",
			"remaining_tries": max(0, 5-attempts),
			"message":         "Verification code incorrect",
		})
		return
	}

	txErr := model.RunAuthTxWithFenceRecovery(identity.UserID, func(tx *gorm.DB) error {
		// Unified lock order: users -> user_sessions (via ValidateAuthSessionWithTx) -> auth_flows (sorted by token_hash) -> identity tables.
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{
			{Token: req.GrantToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID}},
			{Token: smsToken, Match: smsMatch},
		}); err != nil {
			return err
		}
		if err := model.BindOrReplaceMobileWithTx(tx, identity.UserID, p.PhoneE164, allowReplace); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		handleSMSPassThenRollback(smsToken, dbPurpose, p.PhoneE164, p.SchemeName, identity.UserID)
		if errors.Is(txErr, model.ErrMobileAlreadyBound) {
			writeAuthFlowError(c, model.ErrMobileAlreadyBound)
			return
		}
		respondRetrySendCode(c)
		return
	}
	setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
	// First-time binding keeps the current session alive (so legacy users migrating to phone/WeChat
	// are not kicked out mid-flow); other sessions are revoked for security. Rebinding an existing
	// phone still revokes ALL sessions and forces re-login everywhere.
	if allowReplace {
		_ = model.PublishUserAuthCache(identity.UserID)
		_, _ = model.RevokeAllUserSessions(identity.UserID, "phone_changed")
		service.ClearRefreshCookie(c)
		writeAuthFlowSuccess(c, gin.H{"next_step": "relogin_required", "has_phone": true})
		return
	}
	model.TouchDefaultDisplayNameIfGeneric(identity.UserID, p.PhoneE164)
	_ = model.PublishUserAuthCache(identity.UserID)
	bundle, advErr := service.AdvanceCurrentSessionToUserVersion(identity, "phone_bound")
	if advErr != nil {
		model.RecoverUserAuthFence(identity.UserID)
		_, _ = model.RevokeAllUserSessions(identity.UserID, "phone_bound_recover")
		service.ClearRefreshCookie(c)
		writeAuthFlowSuccess(c, gin.H{"next_step": "relogin_required", "has_phone": true, "session_advanced": false})
		return
	}
	resp := authRotationData(bundle)
	resp["next_step"] = "bound_continue"
	resp["has_phone"] = true
	resp["session_advanced"] = true
	writeAuthFlowSuccess(c, resp)
}

// ApiduoAuthPhoneUnbind: self-service phone unbinding is disabled by policy
// (phone is the account's primary anchor; users may only rebind). Route stays registered
// so older clients receive an explicit, non-ambiguous refusal.
func ApiduoAuthPhoneUnbind(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	_ = strictAuthJSON(c, &struct {
		GrantToken string `json:"grant_token"`
	}{})
	common.ApiErrorStatus(c, http.StatusForbidden, model.ErrPhoneUnbindDisabled)
}

// ─────────────────────────────────────────────────────────────────────────────
// password/set-initial
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthPasswordSetInitial(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		GrantToken        string `json:"grant_token"`
		Password          string `json:"password"`
		PasswordEncrypted string `json:"password_encrypted"`
		EncryptionKeyID   string `json:"encryption_key_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	pwd := req.Password
	if common.PasswordLoginEncryptionEnabled {
		if req.PasswordEncrypted == "" || req.EncryptionKeyID == "" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Encrypted password required"))
			return
		}
		var err error
		pwd, err = common.DecryptPassword(req.PasswordEncrypted, req.EncryptionKeyID)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid encrypted password"))
			return
		}
	}
	if err := validateStrongPasswordForUser(identity.UserID, pwd); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	expectedCtx := stepUpContextHash("password.set_initial", "", identity.UserID)
	grantMatch := model.AuthFlowMatch{
		Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID,
	}
	// Validate grant before running ChangeUserPassword (which manages its own user->session lock
	// and auth_version bump). Consume the grant independently AFTER successful password commit so
	// lock order users -> user_sessions -> auth_flows is never inverted.
	gf, err := model.GetAuthFlow(req.GrantToken, grantMatch)
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	var gp stepUpGrantPayload
	if common.Unmarshal([]byte(gf.Payload), &gp) != nil || gp.Action != "password.set_initial" ||
		gp.ContextHash != expectedCtx || gp.UserAuthVersion != identity.UserAuthVersion || gp.SessionVersion != identity.SessionVersion {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	// Re-validate the live session row version (test harnesses / cookie sessions included).
	if gf.SessionId != identity.SessionID {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	user := &model.User{Password: pwd}
	if err := model.ChangeUserPassword(identity, user, true); err != nil {
		model.RecoverUserAuthFence(identity.UserID)
		if errors.Is(err, model.ErrAccountPasswordState) {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Password has already been set. Use change password instead."))
			return
		}
		common.ApiError(c, err)
		return
	}
	// Password committed (auth_version incremented). Consume grant outside users lock.
	if _, err := model.ConsumeAuthFlow(req.GrantToken, grantMatch); err != nil {
		common.SysError("set-initial password grant consume failed after commit: " + err.Error())
	}
	_ = model.PublishUserAuthCache(identity.UserID)
	bundle, err := service.AdvanceCurrentSessionToUserVersion(identity, "password_set")
	if err != nil {
		model.RecoverUserAuthFence(identity.UserID)
		// Password IS set, but this session could not be advanced (e.g. concurrent session version drift).
		// Sign out cleanly so the user signs in with the new password.
		service.ClearRefreshCookie(c)
		writeAuthFlowSuccess(c, gin.H{"has_password": true, "next_step": "relogin_required"})
		return
	}
	data := authRotationData(bundle)
	data["has_password"] = true
	writeAuthFlowSuccess(c, data)
}

func validateStrongPasswordForUser(userID int, pwd string) error {
	if len(pwd) < 8 || len(pwd) > 128 {
		return errors.New("Password must be 8-128 characters long")
	}
	lower := strings.ToLower(pwd)
	weak := map[string]bool{
		"12345678": true, "123456789": true, "1234567890": true, "password": true, "password1": true,
		"qwertyui": true, "qwerty123": true, "11111111": true, "00000000": true, "abc12345": true,
		"iloveyou": true, "admin123": true, "admin8888": true, "passw0rd": true, "letmein123": true,
		"88888888": true, "66666666": true, "aaaaaaa1": true, "1q2w3e4r": true, "qazwsxedc": true,
	}
	if weak[lower] {
		return errors.New("Password is too common; choose a stronger password")
	}
	allSame := true
	for i := 1; i < len(pwd); i++ {
		if pwd[i] != pwd[0] {
			allSame = false
			break
		}
	}
	if allSame {
		return errors.New("Password cannot consist of repeated identical characters")
	}
	// Reject password equal to mobile suffix.
	if m, err := model.GetUserMobileIdentity(userID); err == nil && m != nil {
		if e164, derr := model.IdentityPhoneE164(m); derr == nil && len(e164) >= 8 {
			if strings.Contains(lower, e164[len(e164)-8:]) {
				return errors.New("Password must not contain your phone number")
			}
		}
	}
	return nil
}

// ApiduoAuthMe returns current session user's masked phone / wechat binding metadata.
func ApiduoAuthMe(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	rows, err := model.ListUserIdentities(identity.UserID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var phoneMasked string
	var phoneVerifiedAt, phoneLastVerifiedAt int64
	wechatBound := false
	type identitySummary struct {
		ID       int64  `json:"id"`
		Provider string `json:"provider"`
		Label    string `json:"label"`
	}
	identities := make([]identitySummary, 0, len(rows))
	for _, r := range rows {
		switch r.Provider {
		case model.AuthIdentityProviderMobile:
			phoneMasked = r.SubjectMasked
			phoneVerifiedAt = r.VerifiedAt
			phoneLastVerifiedAt = r.LastVerifiedAt
			identities = append(identities, identitySummary{ID: r.Id, Provider: r.Provider, Label: r.SubjectMasked})
		case model.AuthIdentityProviderWechatOpen:
			wechatBound = true
			identities = append(identities, identitySummary{ID: r.Id, Provider: r.Provider, Label: r.SubjectMasked})
		}
	}
	st, _ := model.GetUserVerificationState(identity.UserID)
	hasPassword := false
	hasTwoFA := false
	hasPasskey := false
	stepUpMethods := []string{"sms"}
	if st != nil {
		hasPassword = st.HasPassword
		hasTwoFA = st.HasTwoFA
		hasPasskey = st.HasPasskey
		stepUpMethods = PhoneAuthStepUpMethods(st, phoneMasked != "")
	}
	refreshPhoneAuthSettings()
	legacyMig, _ := common.GetPhoneAuthMigrationFlags()
	pwRetired := false
	if st != nil {
		pwRetired = legacyMig && (phoneMasked != "" || wechatBound)
	}
	meUser, _ := model.GetUserById(identity.UserID, false)
	displayName := ""
	if meUser != nil {
		displayName = meUser.DisplayName
	}
	writeAuthFlowSuccess(c, gin.H{
		"display_name":                  displayName,
		"needs_phone_binding_migration": legacyMig && phoneMasked == "",
		"password_login_retired":        pwRetired,
		"user_id":                       identity.UserID,
		"phone_masked":                  phoneMasked,
		"has_phone":                     phoneMasked != "",
		"phone_verified_at":             phoneVerifiedAt,
		"phone_last_verified_at":        phoneLastVerifiedAt,
		"phone_newly_bound":             phoneVerifiedAt > 0 && time.Now().Unix()-phoneVerifiedAt < 24*3600,
		"wechat_bound":                  wechatBound,
		"identities":                    identities,
		"phone_can_unbind":              false,
		"wechat_enabled":                wechatAvailableForRequest(c),
		"sms_enabled":                   smsAvailableForRequest(c),
		"passkey_enabled":               system_setting.PasskeySettingsSnapshot().Enabled,
		"has_password":                  hasPassword,
		"has_2fa":                       hasTwoFA,
		"has_passkey":                   hasPasskey,
		"step_up_methods":               stepUpMethods,
		"password_encryption":           common.PasswordLoginEncryptionEnabled,
	})
}

// ApiduoAuthWechatUnbindAndPhoneUnbind handled in separate files.
