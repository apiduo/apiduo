package controller

import (
	"errors"
	"net/http"
	"os"
	"strconv"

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
	writeAuthFlowSuccess(c, gin.H{
		"settings":           cfg,
		"brand_sites":        sites,
		"wechat_app_id":      commonMaskSecret(service.WechatAppIDFromEnv()),
		"wechat_secret_set":  os.Getenv("WECHAT_OPEN_APP_SECRET") != "",
		"pnvs_configured":    os.Getenv("PNVS_SIGN_NAME") != "" && os.Getenv("PNVS_ACCESS_KEY_ID") != "" && os.Getenv("PNVS_TEMPLATE_CODE") != "",
		"captcha_configured": service.CAPTCHAConfigured(),
		"captcha_prefix_set": os.Getenv("ALIYUN_CAPTCHA_PREFIX") != "",
		"sandbox_enabled":    common.AuthSandboxEnabled(),
		"pepper_configured":  os.Getenv("APIDUO_PHONE_PEPPER") != "",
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
	var cfg common.PhoneAuthSettings
	if !strictAuthJSON(c, &cfg) {
		return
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
	b, err := common.Marshal(cfg)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// Do not allow admin API to set SMSEnabled/WechatEnabled while sandbox holds them open artificially;
	// runtime credential gating still applies in GetPhoneAuthSettings.
	_, err = model.MutateOption(apiduoPhoneOptionKey, func(current string) (string, error) {
		return string(b), nil
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	refreshPhoneAuthSettings()
	writeAuthFlowSuccess(c, common.GetPhoneAuthAdminSettings())
}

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
	var row model.UserAuthIdentity
	if err := model.DB.First(&row, id64).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeAuthFlowSuccess(c, gin.H{"deleted": true})
			return
		}
		common.ApiError(c, err)
		return
	}
	targetUserID := row.UserId
	err = model.RunAuthTxWithFenceRecovery(targetUserID, func(tx *gorm.DB) error {
		has, err := model.HasAnyOtherLoginMethod(tx, targetUserID, row.Provider)
		if err != nil {
			return err
		}
		if !has {
			return model.ErrLastLoginMethod
		}
		if err := model.DeleteUserAuthIdentityWithTx(tx, targetUserID, row.Provider); err != nil {
			return err
		}
		_, err = model.IncrementUserAuthVersionWithTx(tx, targetUserID)
		return err
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_ = model.PublishUserAuthCache(targetUserID)
	_, _ = model.RevokeAllUserSessions(targetUserID, "admin_identity_unbind")
	recordManageAuditFor(c, targetUserID, "admin.auth_identity_unbind", map[string]any{
		"admin_user_id": identity.UserID,
		"provider":      row.Provider,
	})
	common.SysLog("admin unbound user identity: admin_uid=" + strconv.Itoa(identity.UserID) + " target_uid=" + strconv.Itoa(targetUserID) + " provider=" + row.Provider)
	writeAuthFlowSuccess(c, gin.H{"deleted": true})
}
