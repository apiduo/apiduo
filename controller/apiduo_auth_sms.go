package controller

import (
	"errors"
	"net/http"
	"os"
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

	authMethods := []string{"mobile", "wechat", "password"}
	siteName := ""
	logo := ""
	icp := ""
	// Keep site-config consistent with isMobileRegistrationAllowed: self-use mode or
	// globally disabled registration must not advertise automatic account creation.
	mobileReg := cfg.MobileRegisterEnabled && common.RegisterEnabled && !operation_setting.SelfUseModeEnabled
	passwordLogin := common.PasswordLoginEnabled
	if site != nil {
		authMethods = site.AuthMethods
		siteName = site.SiteName
		logo = site.Logo
		icp = site.ICPNumber
		mobileReg = site.MobileRegisterEnabled && mobileReg
		passwordLogin = site.PasswordLoginEnabled
	}
	smsAvailable := smsAvailableForRequest(c)
	wechatAvailable := wechatAvailableForRequest(c)
	if !smsAvailable {
		authMethods = filterStrings(authMethods, "mobile")
	}
	if !wechatAvailable {
		authMethods = filterStrings(authMethods, "wechat")
	}
	if !passwordLogin {
		authMethods = filterStrings(authMethods, "password")
	}
	if len(authMethods) == 0 && !smsAvailable {
		authMethods = []string{}
	}
	captchaSceneID := strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_SCENE_ID"))
	sandboxMode := service.IsAuthSandboxContext(c.Request.Context())
	captchaEnabled := captchaSceneID != "" && !sandboxMode
	writeAuthFlowSuccess(c, gin.H{
		"site_name":               siteName,
		"logo":                    logo,
		"icp_number":              icp,
		"auth_methods":            authMethods,
		"mobile_register_enabled": mobileReg && smsAvailable,
		"password_login_enabled":  passwordLogin,
		"captcha_scene_id":        captchaSceneID,
		"captcha_prefix":          strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_PREFIX")),
		"captcha_region":          strings.TrimSpace(common.GetEnvOrDefaultString("ALIYUN_CAPTCHA_REGION", "cn")),
		"captcha_enabled":         captchaEnabled,
		"sandbox_mode":            sandboxMode,
		"resend_cooldown":         smsResendCooldownSeconds(),
		"passkey_enabled":         system_setting.PasskeySettingsSnapshot().Enabled,
	})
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

func mobileLastActiveUnix(uai *model.UserAuthIdentity, user *model.User) int64 {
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

func shouldEnforceDormantGate(uai *model.UserAuthIdentity, user *model.User) bool {
	if user == nil {
		return false
	}
	refreshPhoneAuthSettings()
	days := common.GetPhoneAuthSettings().DormantDaysThreshold
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	if mobileLastActiveUnix(uai, user) >= cutoff {
		return false
	}
	return model.UserHasAssets(user.Id)
}

func availableStepChallengeMethods(userID int, kind string) []string {
	methods := []string{}
	st, err := model.GetUserVerificationState(userID)
	if err == nil && st != nil {
		if st.HasPassword {
			methods = append(methods, "password")
		}
		if kind == "dormant" {
			if w, _ := model.GetUserAuthIdentityByUser(userID, model.AuthIdentityProviderWechatOpen); w != nil {
				methods = append(methods, "wechat")
			}
		}
	}
	if kind == "device_sms" || len(methods) == 0 {
		methods = append(methods, "sms")
	}
	return methods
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
	if brandSite != nil {
		hasMobile := false
		for _, m := range brandSite.AuthMethods {
			if m == "mobile" {
				hasMobile = true
			}
		}
		if !hasMobile {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("SMS login is not enabled on this site"))
			return
		}
	}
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
	rawToken := readApiduoCookie(c, "__Host-sms_flow_"+req.FlowID)
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeApiduoSMS, Intent: model.PhoneSceneLogin}
	p, err := verifySMSFlowShared(c, rawToken, match, "__Host-sms_flow_", req.FlowID, req.Code)
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	brandSite := common.FindBrandSiteByHost(c.Request.Host)
	uai, err := model.FindUserAuthIdentityBySubject(model.AuthIdentityProviderMobile, p.SubjectHash, "")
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
		// Normal login for existing phone user
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			locked, err := model.LockUserForUpdateTx(tx, user.Id)
			if err != nil || locked.Status != common.UserStatusEnabled {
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
	if !isMobileRegistrationAllowed(brandSite) {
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
		row := &model.UserAuthIdentity{
			UserId:      u.Id,
			Provider:    model.AuthIdentityProviderMobile,
			Subject:     p.PhoneE164,
			SubjectHash: p.SubjectHash,
		}
		if err := model.PutUserAuthIdentityWithTx(tx, row); err != nil {
			return err
		}
		newUser = u
		return nil
	})
	if txErr != nil {
		// Concurrent request may have just registered this phone; retry lookup once.
		if existing, _ := model.FindUserAuthIdentityBySubject(model.AuthIdentityProviderMobile, p.SubjectHash, ""); existing != nil {
			if user, err := model.GetUserById(existing.UserId, false); err == nil && user.Status == common.UserStatusEnabled {
				retryTx := model.DB.Transaction(func(tx *gorm.DB) error {
					if _, err := model.LockUserForUpdateTx(tx, user.Id); err != nil {
						return err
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
	var p smsFlowPayload
	if common.Unmarshal([]byte(smsFlow.Payload), &p) != nil || p.RequesterUserID != identity.UserID {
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
	res := service.CheckSMSVerificationCode(c.Request.Context(), p.PhoneE164, req.Code, p.SchemeName)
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
		if err := model.BindOrReplaceMobileWithTx(tx, identity, p.PhoneE164, allowReplace); err != nil {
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
	_ = model.PublishUserAuthCache(identity.UserID)
	_, _ = model.RevokeAllUserSessions(identity.UserID, "phone_changed")
	setApiduoAuthCookie(c, "__Host-sms_flow_"+req.FlowID, "", -1, true)
	service.ClearRefreshCookie(c)
	writeAuthFlowSuccess(c, gin.H{"next_step": "relogin_required"})
}

func ApiduoAuthPhoneUnbind(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		GrantToken string `json:"grant_token"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	expectedCtx := stepUpContextHash("phone.unbind", "", identity.UserID)
	err := model.RunAuthTxWithFenceRecovery(identity.UserID, func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		gf, err := model.GetAuthFlowWithTx(tx, req.GrantToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID})
		if err != nil {
			return errAuthFlowBad
		}
		var gp stepUpGrantPayload
		if common.Unmarshal([]byte(gf.Payload), &gp) != nil || gp.Action != "phone.unbind" || gp.ContextHash != expectedCtx {
			return errAuthFlowBad
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{
			Token: req.GrantToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID},
		}}); err != nil {
			return err
		}
		has, err := model.HasAnyOtherLoginMethod(tx, identity.UserID, model.AuthIdentityProviderMobile)
		if err != nil {
			return err
		}
		if !has {
			return model.ErrLastLoginMethod
		}
		if err := model.DeleteUserAuthIdentityWithTx(tx, identity.UserID, model.AuthIdentityProviderMobile); err != nil {
			return err
		}
		_, err = model.IncrementUserAuthVersionWithTx(tx, identity.UserID)
		return err
	})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	_ = model.PublishUserAuthCache(identity.UserID)
	_, _ = model.RevokeAllUserSessions(identity.UserID, "phone_unbound")
	service.ClearRefreshCookie(c)
	writeAuthFlowSuccess(c, gin.H{"next_step": "relogin_required"})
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
	if m, _ := model.GetUserAuthIdentityByUser(userID, model.AuthIdentityProviderMobile); m != nil && len(m.Subject) >= 8 {
		if strings.Contains(lower, m.Subject[len(m.Subject)-8:]) {
			return errors.New("Password must not contain your phone number")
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
	rows, err := model.ListUserAuthIdentities(identity.UserID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var phoneMasked string
	var phoneVerifiedAt, phoneLastVerifiedAt int64
	wechatBound := false
	for _, r := range rows {
		switch r.Provider {
		case model.AuthIdentityProviderMobile:
			phoneMasked = model.MaskPhoneE164(r.Subject)
			phoneVerifiedAt = r.VerifiedAt
			phoneLastVerifiedAt = r.LastVerifiedAt
		case model.AuthIdentityProviderWechatOpen:
			wechatBound = true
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
	writeAuthFlowSuccess(c, gin.H{
		"user_id":                identity.UserID,
		"phone_masked":           phoneMasked,
		"has_phone":              phoneMasked != "",
		"phone_verified_at":      phoneVerifiedAt,
		"phone_last_verified_at": phoneLastVerifiedAt,
		"phone_newly_bound":      phoneVerifiedAt > 0 && time.Now().Unix()-phoneVerifiedAt < 24*3600,
		"wechat_bound":           wechatBound,
		"wechat_enabled":         wechatAvailableForRequest(c),
		"sms_enabled":            smsAvailableForRequest(c),
		"passkey_enabled":        system_setting.PasskeySettingsSnapshot().Enabled,
		"has_password":           hasPassword,
		"has_2fa":                hasTwoFA,
		"has_passkey":            hasPasskey,
		"step_up_methods":        stepUpMethods,
		"password_encryption":    common.PasswordLoginEncryptionEnabled,
	})
}

// ApiduoAuthWechatUnbindAndPhoneUnbind handled in separate files.
