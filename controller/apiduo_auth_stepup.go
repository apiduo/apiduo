package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type stepUpGrantPayload struct {
	Action          string `json:"action"`
	ContextHash     string `json:"context_hash"`
	Method          string `json:"method"`
	UserAuthVersion int64  `json:"user_auth_version"`
	SessionVersion  int64  `json:"session_version"`
}

var validStepUpActions = map[string]bool{
	"phone.bind":           true,
	"phone.rebind":         true,
	"wechat.bind":          true,
	"wechat.unbind":        true,
	"password.set_initial": true,
}

func stepUpContextHash(action, phoneE164 string, userID int) string {
	if action == "phone.rebind" {
		e164, err := model.NormalizePhoneE164(phoneE164)
		if err != nil {
			return ""
		}
		return common.GenerateHMACWithKey([]byte("stepup-context"), "phone.rebind\x00"+e164)
	}
	return common.GenerateHMACWithKey([]byte("stepup-context"), action+"\x00"+strconv.Itoa(userID))
}

func decryptStepUpPassword(password, encrypted, keyID string) (string, error) {
	if common.PasswordLoginEncryptionEnabled {
		if encrypted == "" || keyID == "" {
			return "", errors.New("encrypted password required")
		}
		return common.DecryptPassword(encrypted, keyID)
	}
	return password, nil
}

// issueStepUpGrant writes a 5min stepup_grant flow bound to session columns and action/context_hash.
func issueStepUpGrant(identity model.AuthSessionIdentity, action, contextHash, method string) (string, error) {
	p := stepUpGrantPayload{
		Action:          action,
		ContextHash:     contextHash,
		Method:          method,
		UserAuthVersion: identity.UserAuthVersion,
		SessionVersion:  identity.SessionVersion,
	}
	pb, err := common.Marshal(p)
	if err != nil {
		return "", err
	}
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose:   model.AuthFlowPurposeStepUpGrant,
		UserId:    identity.UserID,
		SessionId: identity.SessionID,
		Payload:   string(pb),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	return token, err
}

// ─────────────────────────────────────────────────────────────────────────────
// Step-up SMS send (pure phone users only)
// ─────────────────────────────────────────────────────────────────────────────

// phoneStepUpCooldownExempt reports whether the user may use SMS step-up despite the
// 24h new-phone binding cooling period: ONLY for pure phone users (no password, no 2FA)
// setting their initial password (otherwise they can never bootstrap credentials).
func phoneStepUpCooldownExempt(userID int, action string) bool {
	if action != "password.set_initial" {
		return false
	}
	st, err := model.GetUserVerificationState(userID)
	return err == nil && st != nil && !st.HasPassword && !st.HasTwoFA
}

func stepUpSMSCookieName(flowID string) string {
	return "__Host-st_sms_" + flowID
}

func ApiduoAuthStepUpSMSSend(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	// Allow empty-body JSON `{}` for backward compatibility, defaulting to generic check.
	if c.Request.ContentLength > 0 {
		if !strictAuthJSON(c, &req) {
			return
		}
	}
	if !validStepUpActions[req.Action] {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid action"))
		return
	}
	uai, err := model.GetUserMobileIdentity(identity.UserID)
	if err != nil || uai == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("No phone number bound"))
		return
	}
	if time.Now().Unix()-uai.VerifiedAt < 24*3600 && !phoneStepUpCooldownExempt(identity.UserID, req.Action) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(model.ErrPhoneNewlyBoundCooldown.Error()))
		return
	}
	phoneE164, err := model.IdentityPhoneE164(uai)
	if err != nil || phoneE164 == "" {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Bound phone cannot be read"))
		return
	}
	cookieID, _, err := sendSMSFlowForScene(c, phoneE164, model.PhoneSceneStepUp, "__Host-st_sms_", smsFlowPayload{
		RequesterUserID:  identity.UserID,
		RequesterSession: identity.SessionID,
	})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	resp := gin.H{
		"flow_id":      cookieID,
		"phone_masked": uai.SubjectMasked,
		"resend_after": smsResendCooldownSeconds(),
	}
	for k, v := range sandboxDebugFields(c, phoneE164, service.PhoneSchemeStepUp) {
		resp[k] = v
	}
	writeAuthFlowSuccess(c, resp)
}

// PhoneAuthStepUpMethods returns the allowed verification methods for an account so
// the frontend never offers buttons the server would reject with 403.
func PhoneAuthStepUpMethods(st *model.UserVerificationState, hasMobile bool) []string {
	passkeyEnabled := system_setting.PasskeySettingsSnapshot().Enabled
	var out []string
	switch {
	case st.HasTwoFA:
		out = append(out, "2fa")
		if st.HasPasskey && passkeyEnabled {
			out = append(out, "passkey")
		}
	case st.HasPasskey && passkeyEnabled:
		out = append(out, "passkey")
		if st.HasPassword {
			out = append(out, "password")
		}
	case st.HasPassword:
		out = append(out, "password")
		if st.HasPasskey {
			out = append(out, "passkey")
		}
	default:
		if hasMobile {
			out = append(out, "sms")
		}
	}
	return out
}

// ─────────────────────────────────────────────────────────────────────────────
// Step-up verify (password / 2fa / pure-phone sms)
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthStepUpVerify(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		Action            string `json:"action"`
		TargetPhone       string `json:"target_phone"`
		FlowID            string `json:"flow_id"`
		Method            string `json:"method"`
		Code              string `json:"code"`
		Password          string `json:"password"`
		PasswordEncrypted string `json:"password_encrypted"`
		EncryptionKeyID   string `json:"encryption_key_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if !validStepUpActions[req.Action] {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid action"))
		return
	}
	ctxHash := stepUpContextHash(req.Action, req.TargetPhone, identity.UserID)
	if ctxHash == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid target phone"))
		return
	}
	st, err := model.GetUserVerificationState(identity.UserID)
	if err != nil || st == nil {
		common.ApiError(c, err)
		return
	}
	passkeyEnabled := system_setting.PasskeySettingsSnapshot().Enabled
	hasMobileUAI, mErr := model.GetUserMobileIdentity(identity.UserID)
	if mErr != nil {
		common.ApiError(c, mErr)
		return
	}
	hasMobile := hasMobileUAI != nil

	allow := false
	for _, m := range PhoneAuthStepUpMethods(st, hasMobile) {
		if m == req.Method {
			allow = true
			break
		}
	}
	// Allow passkey prepare endpoint path (method checked at exchange-proof), and honor explicit spec rule:
	// when Passkey system toggle is off, password remains allowed for HasPasskey users if HasPassword.
	if req.Method == "passkey" && passkeyEnabled && st.HasPasskey {
		allow = true
	}
	if !allow {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Requested verification method is not allowed for this account"))
		return
	}

	switch req.Method {
	case "password":
		if service.IsStepChallengeBackoffActive(identity.UserID) {
			common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many failed attempts. Please try again later."))
			return
		}
		pwd, err := decryptStepUpPassword(req.Password, req.PasswordEncrypted, req.EncryptionKeyID)
		if err != nil || pwd == "" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Password verification failed"))
			return
		}
		u, err := model.GetUserById(identity.UserID, true)
		if err != nil || u.Password == "" || !common.ValidatePasswordAndHash(pwd, u.Password) {
			service.RecordStepUpCredentialFailure(identity.UserID)
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password verification failed"))
			return
		}
		service.ClearStepChallengeBackoff(identity.UserID)
	case "2fa":
		if service.IsStepChallengeBackoffActive(identity.UserID) {
			common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many failed attempts. Please try again later."))
			return
		}
		twoFA, err := model.GetTwoFAByUserId(identity.UserID)
		if err != nil || twoFA == nil || service.VerifyTwoFactorCode(twoFA, strings.TrimSpace(req.Code)) != nil {
			service.RecordStepUpCredentialFailure(identity.UserID)
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Invalid or already-used 2FA code. Please use the latest code shown on your authenticator."))
			return
		}
		service.ClearStepChallengeBackoff(identity.UserID)
	case "sms":
		if hasMobileUAI == nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("No phone number bound"))
			return
		}
		if time.Now().Unix()-hasMobileUAI.VerifiedAt < 24*3600 && !phoneStepUpCooldownExempt(identity.UserID, req.Action) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(model.ErrPhoneNewlyBoundCooldown.Error()))
			return
		}
		flowID := strings.TrimSpace(c.Query("flow_id"))
		if req.FlowID != "" {
			flowID = strings.TrimSpace(req.FlowID)
		}
		if !validCookieID(flowID) {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		smsToken := readApiduoCookie(c, stepUpSMSCookieName(flowID))
		match := model.AuthFlowMatch{
			Purpose: model.AuthFlowPurposeStepUpSMS, Intent: model.PhoneSceneStepUp,
			UserId: identity.UserID, SessionId: identity.SessionID,
		}
		flow, err := model.GetAuthFlow(smsToken, match)
		if err != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		p, pErr := decodeSMSFlowPayload(flow.Payload)
		if pErr != nil || p.CookieID != flowID || p.RequesterUserID != identity.UserID || p.RequesterSession != identity.SessionID || p.FailedAttempts >= 5 {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		boundNow, bErr := model.GetUserMobileIdentity(identity.UserID)
		if bErr != nil || boundNow == nil || boundNow.SubjectHash != model.MobileSubjectHash(p.PhoneE164) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Bound phone has changed; request a new code"))
			return
		}
		// Consume flow ONLY after cloud PASS in a transaction that also creates the grant.
		res := service.CheckSMSCodeForProvider(c.Request.Context(), p.PhoneE164, req.Code, p.SchemeName, p.SMSProvider)
		if res.Err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("SMS service unavailable"))
			return
		}
		if !res.Pass {
			service.RecordSMSVerifyFailure(p.PhoneE164, c.ClientIP())
			attempts, exhausted := recordSMSFlowFailedAttempt(smsToken, match, flow.Payload, 5)
			if exhausted || attempts >= 5 {
				model.MarkAuthFlowConsumedBestEffort(smsToken, model.AuthFlowPurposeStepUpSMS)
				setApiduoAuthCookie(c, stepUpSMSCookieName(flowID), "", -1, true)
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
		service.ClearSMSVerifyFailures(p.PhoneE164, c.ClientIP())
		var token string
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			if err := model.ConsumeAuthFlowRowsWithTx(tx, []model.AuthFlowConsumeSpec{{Token: smsToken, Match: match}}); err != nil {
				return err
			}
			gt, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
				Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID,
				Payload:   authMarshalJSON(stepUpGrantPayload{Action: req.Action, ContextHash: ctxHash, Method: "sms", UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}),
				ExpiresAt: time.Now().Add(5 * time.Minute),
			})
			token = gt
			return err
		})
		if err != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		setApiduoAuthCookie(c, stepUpSMSCookieName(flowID), "", -1, true)
		writeAuthFlowSuccess(c, gin.H{"grant_token": token, "expires_in": 300, "method": "sms"})
		return
	}

	token, err := issueStepUpGrant(identity, req.Action, ctxHash, req.Method)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAuthFlowSuccess(c, gin.H{"grant_token": token, "expires_in": 300, "method": req.Method})
}

func authMarshalJSON(v any) string {
	b, _ := common.Marshal(v)
	return string(b)
}

// ─────────────────────────────────────────────────────────────────────────────
// Passkey Step-up bridge (reuses upstream WebAuthn ceremony + ConsumeOperationProof)
// ─────────────────────────────────────────────────────────────────────────────

func ApiduoAuthPasskeyPrepare(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		Action      string `json:"action"`
		TargetPhone string `json:"target_phone"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if !validStepUpActions[req.Action] {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid action"))
		return
	}
	if !system_setting.PasskeySettingsSnapshot().Enabled {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Passkey authentication is disabled."))
		return
	}
	st, err := model.GetUserVerificationState(identity.UserID)
	if err != nil || st == nil || !st.HasPasskey {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("No Passkey is registered."))
		return
	}
	ctxHash := stepUpContextHash(req.Action, req.TargetPhone, identity.UserID)
	nonce := common.GetRandomString(32)
	_, _, err = model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposePasskeyNonce, UserId: identity.UserID, SessionId: identity.SessionID,
		Payload:   authMarshalJSON(map[string]any{"nonce": nonce, "action": req.Action, "context_hash": ctxHash}),
		ExpiresAt: time.Now().Add(3 * time.Minute),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAuthFlowSuccess(c, gin.H{
		"nonce":   nonce,
		"scope":   service.VerificationScopeAccountBind,
		"context": map[string]any{"provider": "wechat", "code": nonce},
	})
}

func ApiduoAuthExchangeProof(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		ProofToken string `json:"proof_token"`
		Nonce      string `json:"nonce"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	if req.ProofToken == "" || len(req.Nonce) < 16 {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	rows, err := model.ListActiveSessionFlows(identity.UserID, identity.SessionID, model.AuthFlowPurposePasskeyNonce)
	if err != nil || len(rows) == 0 {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	var matchedPayload struct {
		Nonce       string `json:"nonce"`
		Action      string `json:"action"`
		ContextHash string `json:"context_hash"`
	}
	for _, row := range rows {
		var item struct {
			Nonce       string `json:"nonce"`
			Action      string `json:"action"`
			ContextHash string `json:"context_hash"`
		}
		if common.Unmarshal([]byte(row.Payload), &item) == nil && item.Nonce == req.Nonce {
			matchedPayload = item
			break
		}
	}
	if matchedPayload.Action == "" {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	// Consume upstream proof via exported service.ConsumeOperationProof.
	proofCtx, _ := common.Marshal(map[string]any{"provider": "wechat", "code": req.Nonce})
	authz, err := service.ConsumeOperationProof(req.ProofToken, identity, service.VerificationOperation{
		Scope:   service.VerificationScopeAccountBind,
		Context: json.RawMessage(proofCtx),
	})
	if err != nil || authz == nil || authz.Method != service.VerificationMethodPasskey {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Passkey verification failed or proof was not issued by Passkey"))
		return
	}
	rows2, _ := model.ListActiveSessionFlows(identity.UserID, identity.SessionID, model.AuthFlowPurposePasskeyNonce)
	var targetID int64
	var grantToken string
	for _, row := range rows2 {
		var item map[string]any
		if common.Unmarshal([]byte(row.Payload), &item) == nil && item["nonce"] == req.Nonce {
			targetID = row.Id
			break
		}
	}
	if targetID == 0 {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Exec("UPDATE auth_flows SET consumed_at = ? WHERE id = ? AND consumed_at IS NULL", time.Now(), targetID)
		if res.Error != nil || res.RowsAffected != 1 {
			return errAuthFlowBad
		}
		gt, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
			Purpose: model.AuthFlowPurposeStepUpGrant, UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: authMarshalJSON(stepUpGrantPayload{
				Action: matchedPayload.Action, ContextHash: matchedPayload.ContextHash, Method: "passkey",
				UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion,
			}),
			ExpiresAt: time.Now().Add(5 * time.Minute),
		})
		grantToken = gt
		return err
	})
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	writeAuthFlowSuccess(c, gin.H{"grant_token": grantToken, "expires_in": 300, "method": "passkey"})
}

// ─────────────────────────────────────────────────────────────────────────────
// Dormant / device confirmation (step_challenge)
// ─────────────────────────────────────────────────────────────────────────────

func getStepChallengeFromRequest(c *gin.Context, deviceID string) (string, *model.AuthFlow, stepChallengePayload, bool) {
	if !validCookieID(deviceID) {
		return "", nil, stepChallengePayload{}, false
	}
	token := readApiduoCookie(c, "__Host-device_"+deviceID)
	if token == "" {
		return "", nil, stepChallengePayload{}, false
	}
	flow, err := model.GetAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepChallenge})
	if err != nil {
		return "", nil, stepChallengePayload{}, false
	}
	var p stepChallengePayload
	if common.Unmarshal([]byte(flow.Payload), &p) != nil || p.CookieID != deviceID {
		return "", nil, stepChallengePayload{}, false
	}
	return token, flow, p, true
}

func ApiduoAuthDeviceSMSSend(c *gin.Context) {
	var req struct {
		DeviceID     string `json:"device_id"`
		CaptchaParam string `json:"captcha_param"`
		PowToken     string `json:"pow_token"`
		PowNonce     string `json:"pow_nonce"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	_, chFlow, chp, ok := getStepChallengeFromRequest(c, req.DeviceID)
	// Only device_sms (new-device WeChat confirmation) may trigger a phone SMS;
	// dormant challenges MUST use an independent factor, never the same phone again.
	if !ok || chFlow.Intent != model.PhoneSceneDeviceSMS || chp.Kind != model.PhoneSceneDeviceSMS {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	m, err := model.GetUserMobileIdentity(chFlow.UserId)
	if err != nil || m == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("No bound phone number available"))
		return
	}
	phoneE164, err := model.IdentityPhoneE164(m)
	if err != nil || phoneE164 == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("No bound phone number available"))
		return
	}
	if err := service.VerifyActionCaptcha(c.Request.Context(), req.CaptchaParam, req.PowToken, req.PowNonce, c.ClientIP()); err != nil {
		writeAuthFlowError(c, err)
		return
	}
	_, token, err := sendSMSFlowForScene(c, phoneE164, model.PhoneSceneDeviceSMS, "", smsFlowPayload{
		ParentDeviceID:  req.DeviceID,
		RequesterUserID: chFlow.UserId,
	})
	if err != nil {
		writeAuthFlowError(c, err)
		return
	}
	setApiduoAuthCookie(c, "__Host-dev_sms_"+req.DeviceID, token, 300, true)
	resp := gin.H{"resend_after": smsResendCooldownSeconds(), "phone_masked": m.SubjectMasked}
	for k, v := range sandboxDebugFields(c, phoneE164, service.PhoneSchemeDevice) {
		resp[k] = v
	}
	writeAuthFlowSuccess(c, resp)
}

func ApiduoAuthDeviceVerify(c *gin.Context) {
	var req struct {
		DeviceID          string `json:"device_id"`
		Method            string `json:"method"`
		Code              string `json:"code"`
		Password          string `json:"password"`
		PasswordEncrypted string `json:"password_encrypted"`
		EncryptionKeyID   string `json:"encryption_key_id"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	chToken, chFlow, chp, ok := getStepChallengeFromRequest(c, req.DeviceID)
	if !ok {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	u, err := model.GetUserById(chFlow.UserId, false)
	if err != nil || u.Status != common.UserStatusEnabled || u.AuthVersion != chp.AuthVersion {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	// Enforce per-user backoff on repeated password failures in Redis.
	if service.IsStepChallengeBackoffActive(u.Id) {
		common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many failed attempts. Please try again later."))
		return
	}
	isDormant := chFlow.Intent == "dormant" && chp.Kind == "dormant"
	isDeviceSMS := chFlow.Intent == model.PhoneSceneDeviceSMS && chp.Kind == model.PhoneSceneDeviceSMS
	if !isDormant && !isDeviceSMS {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}

	var specs []model.AuthFlowConsumeSpec
	specs = append(specs, model.AuthFlowConsumeSpec{Token: chToken, Match: model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepChallenge, Intent: chFlow.Intent}})

	switch req.Method {
	case "password":
		pwd, err := decryptStepUpPassword(req.Password, req.PasswordEncrypted, req.EncryptionKeyID)
		if err != nil || pwd == "" {
			service.RecordStepChallengeFailure(u.Id, chToken)
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password incorrect"))
			return
		}
		full, err := model.GetUserById(u.Id, true)
		if err != nil || full.Password == "" || !common.ValidatePasswordAndHash(pwd, full.Password) {
			service.RecordStepChallengeFailure(u.Id, chToken)
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password incorrect"))
			return
		}
	case "sms":
		if !isDeviceSMS {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("SMS verification is not allowed for dormant account recovery"))
			return
		}
		smsToken := readApiduoCookie(c, "__Host-dev_sms_"+req.DeviceID)
		if smsToken == "" {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		smsMatch := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeDeviceSMS, Intent: model.PhoneSceneDeviceSMS, UserId: chFlow.UserId}
		smsFlow, err := model.GetAuthFlow(smsToken, smsMatch)
		if err != nil {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		p, pErr := decodeSMSFlowPayload(smsFlow.Payload)
		if pErr != nil || p.ParentDeviceID != req.DeviceID {
			writeAuthFlowError(c, errAuthFlowBad)
			return
		}
		res := service.CheckSMSCodeForProvider(c.Request.Context(), p.PhoneE164, req.Code, p.SchemeName, p.SMSProvider)
		if res.Err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("SMS service unavailable"))
			return
		}
		if !res.Pass {
			service.RecordSMSVerifyFailure(p.PhoneE164, c.ClientIP())
			attempts, exhausted := recordSMSFlowFailedAttempt(smsToken, smsMatch, smsFlow.Payload, 5)
			if exhausted || attempts >= 5 {
				model.MarkAuthFlowConsumedBestEffort(smsToken, model.AuthFlowPurposeDeviceSMS)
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
		specs = append(specs, model.AuthFlowConsumeSpec{Token: smsToken, Match: smsMatch})
	default:
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid method"))
		return
	}

	err = model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockUserForUpdateTx(tx, u.Id)
		if err != nil || locked.Status != common.UserStatusEnabled || locked.AuthVersion != chp.AuthVersion {
			return errAuthFlowBad
		}
		if err := model.ConsumeAuthFlowRowsWithTx(tx, specs); err != nil {
			return err
		}
		return model.TouchMobileLastVerified(tx, u.Id, time.Now().Unix())
	})
	if err != nil {
		writeAuthFlowError(c, errAuthFlowBad)
		return
	}
	setApiduoAuthCookie(c, "__Host-device_"+req.DeviceID, "", -1, true)
	setApiduoAuthCookie(c, "__Host-dev_sms_"+req.DeviceID, "", -1, true)
	setApiduoAuthCookie(c, "__Host-known_dev", service.SignTrustedDeviceCookie(u.Id), 180*24*3600, true)
	service.ClearStepChallengeBackoff(u.Id)
	_ = model.PublishUserAuthCache(u.Id)
	c.Set("login_method", req.Method)
	setupLogin(u, nil, c)
}
