package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func ApiduoAdminAuthConfigGet(c *gin.Context) {
	refreshPhoneAuthSettings()
	// Return RAW admin-configured toggles (not credential-masked settings). Otherwise
	// a round-trip GET -> form -> PUT would overwrite SMSEnabled=true with false when
	// credentials are absent (or sandbox is used), silently disabling the feature.
	cfg := common.GetPhoneAuthAdminSettings()
	sites, err := common.LoadBrandSites()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	credSnap := service.AdminCredentialSnapshot()
	writeAuthFlowSuccess(c, gin.H{
		"settings":           cfg,
		"brand_sites":        sites,
		"wechat_app_id":      credSnap["wechat_effective_app_id"],
		"wechat_secret_set":  credSnap["wechat_secret_set"],
		"pnvs_configured":    credSnap["pnvs_ready"],
		"captcha_configured": credSnap["captcha_ready"],
		"captcha_prefix_set": credSnap["captcha_effective_prefix"] != "",
		"sandbox_enabled":    common.AuthSandboxEnabled(),
		"pepper_configured":  credSnap["pepper_configured"],
		"host_auth_policies": service.CurrentHostAuthPolicies(),
		"credentials":        credSnap,
	})
}

func commonMaskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 6 {
		return "******"
	}
	return s[:3] + "****" + s[len(s)-3:]
}

func ApiduoAdminAuthConfigUpdate(c *gin.Context) {
	// Merge-patch semantics: start from stored raw settings (or defaults) and overlay fields
	// present in the request. Prevents old cached admin UI bundles from clobbering newly added
	// switches (e.g. anonymous_phone_login_enabled=false reverting to a default) on partial save.
	refreshPhoneAuthSettings()
	cfg := common.GetPhoneAuthAdminSettings()
	if raw := cfgRaw(); strings.TrimSpace(raw) != "" {
		_ = common.Unmarshal([]byte(raw), &cfg)
	}
	rawBody, ok := readStrictAuthRawBody(c)
	if !ok {
		return
	}
	var patch map[string]json.RawMessage
	if err := common.Unmarshal(rawBody, &patch); err != nil || len(patch) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid JSON object body"})
		return
	}
	if baseJSON, mErr := common.Marshal(cfg); mErr == nil {
		var merged map[string]json.RawMessage
		if common.Unmarshal(baseJSON, &merged) == nil {
			for k, v := range patch {
				merged[k] = v
			}
			if nb, mErr2 := common.Marshal(merged); mErr2 == nil {
				if uErr := common.Unmarshal(nb, &cfg); uErr != nil {
					common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid field type"))
					return
				}
			}
		}
	}
	if cfg.ResendCooldownSeconds < 10 || cfg.ResendCooldownSeconds > 600 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("resend_cooldown_seconds must be between 10 and 600"))
		return
	}
	if cfg.DailyPerPhoneLimit < 1 || cfg.DailyPerPhoneLimit > 200 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("daily_per_phone_limit must be between 1 and 200"))
		return
	}
	if cfg.DailyGlobalBudgetCount < 10 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("daily_global_budget_count must be >= 10"))
		return
	}
	if cfg.DormantDaysThreshold < 1 || cfg.DormantDaysThreshold > 3650 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("dormant_days_threshold must be between 1 and 3650"))
		return
	}
	normPrefixes, err := common.NormalizeBlockedPhonePrefixes(cfg.BlockVirtualPrefixes)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	cfg.BlockVirtualPrefixes = normPrefixes
	b, err := common.Marshal(cfg)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_, err = model.MutateOption(apiduoPhoneOptionKey, func(current string) (string, error) {
		return string(b), nil
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	refreshPhoneAuthSettings()

	// Optional hot per-host auth policy map (options["ApiduoHostAuthPolicies"]).
	// Accepted as {"host_auth_policies": { "jieapi.cn": {...}, "*.example.com": {...} }}.
	if rawPolicies, exists := patch["host_auth_policies"]; exists {
		compact := strings.TrimSpace(string(rawPolicies))
		if compact == "" || compact == "null" {
			compact = "{}"
		}
		var parsed map[string]service.HostAuthPolicy
		if err := common.Unmarshal([]byte(compact), &parsed); err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("host_auth_policies must be a JSON object map"))
			return
		}
		// Validate via service parser + normalize
		validBytes, mErr := common.Marshal(parsed)
		if mErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid host_auth_policies JSON"))
			return
		}
		validated, vErr := service.ParseHostAuthPolicies(string(validBytes))
		if vErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(vErr.Error()))
			return
		}
		outJSON, _ := common.Marshal(validated)
		_, mErr2 := model.MutateOption(service.HostAuthPoliciesOptionKey, func(cur string) (string, error) {
			return string(outJSON), nil
		})
		if mErr2 != nil {
			common.ApiError(c, mErr2)
			return
		}
	}

	savedFlat := map[string]any{}
	rawSettings, _ := common.Marshal(common.GetPhoneAuthAdminSettings())
	_ = common.Unmarshal(rawSettings, &savedFlat)
	savedFlat["host_auth_policies"] = service.CurrentHostAuthPolicies()
	writeAuthFlowSuccess(c, savedFlat)
}

func cfgRaw() string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap[apiduoPhoneOptionKey]
}

func readStrictAuthRawBody(c *gin.Context) ([]byte, bool) {
	ct := c.GetHeader("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"success": false, "message": "Content-Type must be application/json"})
		return nil, false
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, phoneMaxBodyBytes))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid body"})
		return nil, false
	}
	return raw, true
}

// adminMobileBindingType encodes a phone blind-index prefix into BindingType.
// Upstream AdminUserBindingContext requires len(BindingType) <= 32, so "m_" + 28 hex chars = 30 chars.
func adminMobileBindingType(phoneE164 string) string {
	h := model.MobileSubjectHash(phoneE164)
	return "m_" + h[:28]
}

func adminIdentityBindingType(id int64) string {
	s := strconv.FormatInt(id, 10)
	return "i" + s
}

// ApiduoAdminAuthIdentityDelete removes one specific identity row by primary key.
// Root browser session + upstream security proof bound to (target user, identity row).
// Policy: super admin may unbind a phone; may NOT leave a user with zero enabled login methods
// for WeChat removal (phone removal is allowed as an explicit admin recovery action).
func ApiduoAdminAuthIdentityDelete(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return
	}
	id64, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id64 <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid identity id"))
		return
	}
	row, err := model.FindUserIdentityByID(id64)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if row == nil {
		writeAuthFlowSuccess(c, gin.H{"deleted": true})
		return
	}
	targetUserID := row.UserId
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserBindingClear, service.AdminUserBindingContext{
		UserID: targetUserID, BindingType: adminIdentityBindingType(row.Id),
	})
	if authorization == nil {
		return
	}
	var removedProvider string
	err = model.RunAuthTxWithFenceRecovery(targetUserID, func(tx *gorm.DB) error {
		var locked model.UserIdentity
		if err := tx.Where("id = ?", id64).First(&locked).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		removedProvider = locked.Provider
		if locked.Provider == model.AuthIdentityProviderWechatOpen {
			has, err := model.HasOtherLoginMethodExcluding(tx, targetUserID, locked.Id, model.EnabledLoginMethodsSnapshot())
			if err != nil {
				return err
			}
			if !has {
				return model.ErrLastLoginMethod
			}
		}
		if err := model.DeleteUserIdentityByIDWithTx(tx, targetUserID, locked.Id); err != nil {
			return err
		}
		_, err = model.IncrementUserAuthVersionWithTx(tx, targetUserID)
		return err
	})
	if err != nil {
		if errors.Is(err, model.ErrLastLoginMethod) {
			common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrLastLoginMethod)
			return
		}
		common.ApiError(c, err)
		return
	}
	_ = model.PublishUserAuthCache(targetUserID)
	_, _ = model.RevokeAllUserSessions(targetUserID, "admin_identity_unbind")
	params := map[string]any{
		"admin_user_id":       identity.UserID,
		"identity_id":         id64,
		"provider":            removedProvider,
		"verification_method": authorization.Method,
	}
	if row.SubjectMasked != "" {
		params["subject_masked"] = row.SubjectMasked
	}
	recordManageAuditFor(c, targetUserID, "admin.auth_identity_unbind", params)
	writeAuthFlowSuccess(c, gin.H{"deleted": true})
}

// ApiduoAdminUserMobileRebind lets a super admin bind or change a target user's phone number
// directly (no SMS code to the user's old phone needed, e.g. lost phone / SIM swap recovery),
// protected by super admin step-up proof bound to (target user, new phone blind index).
// Sets VerifiedAt=now (starts 24h cooling for SMS-only step-up), bumps auth_version and
// revokes ALL target user sessions.
func ApiduoAdminUserMobileRebind(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return
	}
	targetUserID, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetUserID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid user id"))
		return
	}
	var req struct {
		Phone    string `json:"phone"`
		Provider string `json:"provider"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" {
		if _, pErr := service.NormalizeSMSProvider(provider); pErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid sms provider (aliyun_pnvs or volc)"))
			return
		}
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	target, err := model.GetUserById(targetUserID, false)
	if err != nil || target == nil || target.Status != common.UserStatusEnabled {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Target user is unavailable"))
		return
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserBindingClear, service.AdminUserBindingContext{
		UserID: targetUserID, BindingType: adminMobileBindingType(phoneE164),
	})
	if authorization == nil {
		return
	}
	var replaced bool
	err = model.RunAuthTxWithFenceRecovery(targetUserID, func(tx *gorm.DB) error {
		locked, err := model.LockUserForUpdateTx(tx, targetUserID)
		if err != nil || locked.Status != common.UserStatusEnabled {
			return model.ErrAccountBindingChanged
		}
		// Refuse assigning a phone number owned by a different live account.
		hash := model.MobileSubjectHash(phoneE164)
		var other model.UserIdentity
		err = tx.Where("provider = ? AND namespace = '' AND subject_hash = ? AND user_id <> ?",
			model.AuthIdentityProviderMobile, hash, targetUserID).First(&other).Error
		if err == nil {
			return model.ErrMobileAlreadyBound
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		replaced, err = model.PutAdminMobileWithTx(tx, targetUserID, phoneE164)
		return err
	})
	if err != nil {
		if errors.Is(err, model.ErrMobileAlreadyBound) {
			common.ApiErrorStatus(c, http.StatusConflict, model.ErrMobileAlreadyBound)
			return
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Phone number changed by another operation; please retry"))
		return
	}
	_ = model.PublishUserAuthCache(targetUserID)
	_, _ = model.RevokeAllUserSessions(targetUserID, "admin_phone_rebound")
	action := "admin.phone_bind"
	if replaced {
		action = "admin.phone_rebind"
	}
	recordManageAuditFor(c, targetUserID, action, map[string]any{
		"admin_user_id":       identity.UserID,
		"phone_masked":        model.MaskPhoneE164(phoneE164),
		"replaced_existing":   replaced,
		"verification_method": authorization.Method,
	})
	common.SysLog(common.LogText("admin updated user phone binding: admin_uid=%d target_uid=%d phone=%s replaced=%t",
		identity.UserID, targetUserID, model.MaskPhoneE164(phoneE164), replaced))
	writeAuthFlowSuccess(c, gin.H{
		"ok":           true,
		"replaced":     replaced,
		"phone_masked": model.MaskPhoneE164(phoneE164),
		"self_changed": targetUserID == identity.UserID,
		"next_step":    map[bool]string{true: "relogin_required", false: "done"}[targetUserID == identity.UserID],
	})
}

// ApiduoAdminLookupUserByMobile resolves an exact phone number to a user summary for support/admin.
// POST body (never URL query string, avoiding phone numbers in access logs).
func ApiduoAdminLookupUserByMobile(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	var req struct {
		Phone string `json:"phone"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	norm, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	row, err := model.FindUserByMobileExact(norm)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if row == nil {
		writeAuthFlowSuccess(c, gin.H{"found": false, "phone_masked": model.MaskPhoneE164(norm)})
		return
	}
	u, err := model.GetUserById(row.UserId, false)
	if err != nil || u == nil {
		writeAuthFlowSuccess(c, gin.H{"found": false, "phone_masked": model.MaskPhoneE164(norm)})
		return
	}
	recordManageAuditFor(c, u.Id, "admin.phone_lookup", map[string]any{"phone_masked": row.SubjectMasked})
	writeAuthFlowSuccess(c, gin.H{
		"found":        true,
		"user_id":      u.Id,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"status":       u.Status,
		"phone_masked": row.SubjectMasked,
		"identity_id":  row.Id,
		"verified_at":  row.VerifiedAt,
	})
}

// ApiduoAdminListUserIdentities returns masked login identity bindings for a target user (Root only).
// Never returns ciphertext, subject_hash, or plaintext identifiers.
func ApiduoAdminListUserIdentities(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	uid, err := strconv.Atoi(c.Param("id"))
	if err != nil || uid <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid user id"))
		return
	}
	u, err := model.GetUserById(uid, false)
	if err != nil || u == nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("User not found"))
		return
	}
	rows, err := model.ListUserIdentities(uid)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	vs, _ := model.GetUserVerificationState(uid)
	hasPassword := vs != nil && vs.HasPassword
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{
			"id":               r.Id,
			"provider":         r.Provider,
			"namespace":        r.Namespace,
			"masked":           r.SubjectMasked,
			"verified_at":      r.VerifiedAt,
			"last_verified_at": r.LastVerifiedAt,
		})
	}
	writeAuthFlowSuccess(c, gin.H{
		"user": gin.H{
			"id":           u.Id,
			"username":     u.Username,
			"display_name": u.DisplayName,
			"status":       u.Status,
			"has_password": hasPassword,
		},
		"identities": items,
	})
}

// ApiduoAdminPreparePhoneRebind returns the exact proof context (binding_type) for a
// target phone so the frontend can request a proof bound to that exact phone via
// BindVerificationOperation. No state is mutated. The binding_type is only a short
// blind-index prefix (not reversible to the phone number).
func ApiduoAdminPreparePhoneRebind(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	uid, err := strconv.Atoi(c.Param("id"))
	if err != nil || uid <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid user id"))
		return
	}
	var req struct {
		Phone    string `json:"phone"`
		Provider string `json:"provider"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" {
		if _, pErr := service.NormalizeSMSProvider(provider); pErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid sms provider (aliyun_pnvs or volc)"))
			return
		}
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	writeAuthFlowSuccess(c, gin.H{
		"user_id":      uid,
		"binding_type": adminMobileBindingType(phoneE164),
		"phone_e164":   phoneE164,
		"phone_masked": model.MaskPhoneE164(phoneE164),
	})
}

// ApiduoAdminPrepareIdentityUnbind returns proof context binding_type for unbinding
// one specific identity row.
func ApiduoAdminPrepareIdentityUnbind(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	id64, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id64 <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid identity id"))
		return
	}
	row, err := model.FindUserIdentityByID(id64)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if row == nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Identity not found"))
		return
	}
	writeAuthFlowSuccess(c, gin.H{
		"user_id":      row.UserId,
		"identity_id":  row.Id,
		"provider":     row.Provider,
		"masked":       row.SubjectMasked,
		"binding_type": adminIdentityBindingType(row.Id),
	})
}

// ApiduoAdminGetCredentials returns redacted credential settings for the admin page.
func ApiduoAdminGetCredentials(c *gin.Context) {
	if _, ok := requireSessionIdentity(c); !ok {
		return
	}
	service.InvalidateAuthCredentialsCache()
	writeAuthFlowSuccess(c, service.AdminCredentialSnapshot())
}

// ApiduoAdminUpdateCredentials saves page-configured credentials (DB priority, env fallback).
// Secrets are AES-256-GCM encrypted before writing options table; secret fields left empty
// in the form are omitted (nil) by the client to keep existing stored secrets.
func ApiduoAdminUpdateCredentials(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return
	}
	var in service.UpdateAuthCredentialsInput
	if !strictAuthJSON(c, &in) {
		return
	}
	resolved, err := service.SaveAuthCredentials(in)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	recordManageAuditFor(c, identity.UserID, "admin.auth_credentials_update", map[string]any{
		"revision":      resolved.DBRevision,
		"sms_provider":  resolved.SMSProvider,
		"sms_ready":     resolved.SMSReady,
		"pnvs_source":   resolved.PNVSSource,
		"pnvs_ready":    resolved.PNVSReady,
		"wechat_ready":  resolved.WechatReady,
		"captcha_ready": resolved.CaptchaReady,
	})
	service.InvalidateAuthCredentialsCache()
	writeAuthFlowSuccess(c, service.AdminCredentialSnapshot())
}

// ApiduoAdminTestSMS sends a real verification SMS through configured PNVS credentials
// (bypassing sandbox sender even on loopback) to verify AK/sign/template from the admin UI.
// Protected by Root browser session + super admin X-Security-Proof bound to (admin self, phone blind index).
func ApiduoAdminTestSMS(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Origin not allowed"})
		return
	}
	var req struct {
		Phone    string `json:"phone"`
		Provider string `json:"provider"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" {
		if _, pErr := service.NormalizeSMSProvider(provider); pErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid sms provider (aliyun_pnvs or volc)"))
			return
		}
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserBindingClear, service.AdminUserBindingContext{
		UserID: identity.UserID, BindingType: adminMobileBindingType(phoneE164),
	})
	if authorization == nil {
		return
	}

	// Per-phone 60s test-send cooldown to prevent accidental budget burn from repeated clicks.
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	if common.RedisEnabled && common.RDB != nil {
		coolKey := "sms:testcool:" + model.MobileSubjectHash(phoneE164)
		okSet, rErr := common.RDB.SetNX(ctx, coolKey, "1", 60*time.Second).Result()
		if rErr == nil && !okSet {
			common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Please wait 60 seconds before sending another test SMS to this number"))
			return
		}
	}

	// Force real provider client from resolved credentials (explicitly NOT sandbox sender).
	sender := service.NewSenderForAdminTestByProvider(provider)
	err = sender.Send(ctx, service.SMSVerifySendInput{
		PhoneE164:  phoneE164,
		SchemeName: "apiduo_admin_test",
	})
	usedProvider := provider
	if usedProvider == "" {
		usedProvider = service.ActiveSMSProviderForNewSend()
	}
	usedProviderLabel := service.SMSProviderLabel(usedProvider)
	if err != nil {
		recordManageAuditFor(c, identity.UserID, "admin.sms_test_send", map[string]any{
			"phone_masked": model.MaskPhoneE164(phoneE164),
			"provider":     usedProvider,
			"ok":           false,
			"error":        err.Error(),
			"method":       authorization.Method,
		})
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	recordManageAuditFor(c, identity.UserID, "admin.sms_test_send", map[string]any{
		"phone_masked": model.MaskPhoneE164(phoneE164),
		"provider":     usedProvider,
		"ok":           true,
		"method":       authorization.Method,
	})
	writeAuthFlowSuccess(c, gin.H{
		"sent":         true,
		"provider":     usedProvider,
		"phone_masked": model.MaskPhoneE164(phoneE164),
		"message":      "Test SMS sent via " + usedProviderLabel,
	})
}

// ApiduoAdminPrepareTestSMS returns proof context binding_type for sending a test SMS
// to a specific phone number (so proof is cryptographically bound to that number).
func ApiduoAdminPrepareTestSMS(c *gin.Context) {
	identity, ok := requireSessionIdentity(c)
	if !ok {
		return
	}
	var req struct {
		Phone    string `json:"phone"`
		Provider string `json:"provider"`
	}
	if !strictAuthJSON(c, &req) {
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" {
		if _, pErr := service.NormalizeSMSProvider(provider); pErr != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid sms provider (aliyun_pnvs or volc)"))
			return
		}
	}
	phoneE164, err := model.NormalizePhoneE164(req.Phone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid phone number format"))
		return
	}
	writeAuthFlowSuccess(c, gin.H{
		"user_id":      identity.UserID,
		"phone_e164":   phoneE164,
		"phone_masked": model.MaskPhoneE164(phoneE164),
		"binding_type": adminMobileBindingType(phoneE164),
	})
}
