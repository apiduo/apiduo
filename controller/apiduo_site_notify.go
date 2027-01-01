package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetSiteNotifyConfigHandler GET /api/apiduo/admin/sites/:site_key/notify-config
func GetSiteNotifyConfigHandler(c *gin.Context) {
	siteKey := strings.TrimSpace(c.Param("site_key"))
	if siteKey == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("site_key required"), gin.H{"code": "SITE_INVALID_REQUEST"})
		return
	}
	if err := model.EnsureSiteNotifyTables(); err != nil {
		siteAdminError(c, err)
		return
	}
	cfg := model.GetSiteNotifyConfigPublic(siteKey)
	common.ApiSuccess(c, gin.H{
		"config":              cfg,
		"revision":            cfg.Revision,
		"sms_capabilities":    service.SiteSMSCapabilities(),
		"variable_dictionary": service.SiteNotifyVariableDictionary(),
	})
}

// SaveSiteNotifyConfigHandler PUT /api/apiduo/admin/sites/:site_key/notify-config
func SaveSiteNotifyConfigHandler(c *gin.Context) {
	siteKey := strings.TrimSpace(c.Param("site_key"))
	var patch model.SiteNotifyConfigPatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "SITE_INVALID_REQUEST"})
		return
	}
	cfg, err := model.SaveSiteNotifyConfig(siteKey, patch)
	if err != nil {
		if errors.Is(err, model.ErrSiteNotifyRevisionConflict) {
			cur := model.GetSiteNotifyConfigPublic(siteKey)
			common.ApiErrorStatus(c, http.StatusConflict, err, gin.H{
				"code": "SITE_REVISION_CONFLICT", "current_revision": cur.Revision, "current_lock_revision": cur.Revision,
			})
			return
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "SITE_INVALID_REQUEST"})
		return
	}
	common.ApiSuccess(c, gin.H{"config": cfg, "revision": cfg.Revision, "ok": true})
}

type siteNotifyTestRequest struct {
	Phone           string `json:"phone"`            // E.164 or mainland 11-digit mobile; empty -> use user_id's bound phone
	UserId          int    `json:"user_id"`          // optional user whose bound phone to use
	Scene           string `json:"scene"`            // expiry | low_balance
	DryRun          bool   `json:"dry_run"`          // preview payload without sending SMS
	OverrideDays    int    `json:"override_days"`    // optional test value for days variable
	OverrideCredits string `json:"override_credits"` // optional test value for credits variable
}

// TestSiteNotifySMSHandler POST /api/apiduo/admin/sites/:site_key/notify-config/test-sms
func TestSiteNotifySMSHandler(c *gin.Context) {
	siteKey := strings.TrimSpace(c.Param("site_key"))
	var req siteNotifyTestRequest
	_ = c.ShouldBindJSON(&req)
	if req.Scene != "low_balance" {
		req.Scene = "expiry"
	}

	phone := strings.TrimSpace(req.Phone)
	if phone == "" && req.UserId > 0 {
		phone = service.LookupBoundUserPhoneForAdmin(req.UserId)
	}
	if phone == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("provide phone or user_id with a bound mobile"), gin.H{"code": "SITE_INVALID_REQUEST"})
		return
	}
	masked := phone
	if len(phone) >= 7 {
		masked = phone[:3] + "****" + phone[len(phone)-4:]
	}

	cfg := model.LoadSiteNotifyConfig(siteKey)
	cred, _ := model.ResolveSiteSMSCredentials(cfg)
	templateID := cfg.ExpiryTemplateID
	rawMap := cfg.ExpiryTemplateParamMap
	if req.Scene == "low_balance" {
		templateID = cfg.LowTemplateID
		rawMap = cfg.LowTemplateParamMap
	}
	if templateID == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("template_id is not configured for this scene"), gin.H{"code": "SITE_NOTIFY_TEMPLATE_MISSING"})
		return
	}

	varMap := map[string]string{}
	_ = common.Unmarshal([]byte(rawMap), &varMap)
	preview := service.BuildSiteNotifyPreviewParams(service.SiteNotifyPreviewVarsInput{
		SiteKey: siteKey, PoolKind: model.CreditPoolKindTopup, Days: req.OverrideDays, Credits: req.OverrideCredits, Scene: req.Scene,
	}, varMap)

	if req.DryRun {
		common.ApiSuccess(c, gin.H{
			"dry_run": true, "phone_masked": masked, "provider": service.CredProviderName(cred),
			"template_id": templateID, "template_param": preview,
			"credentials_ready": cred != nil && cred.ValidForNotify(),
		})
		return
	}
	if cred == nil || !cred.ValidForNotify() {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("site SMS credentials incomplete (set site SMS credentials or configure platform SMS)"), gin.H{"code": "SITE_NOTIFY_SMS_NOT_READY"})
		return
	}
	sendCtx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	if err := service.SendSiteNotifyTestSMS(sendCtx, cred, templateID, preview, phone); err != nil {
		common.ApiErrorStatus(c, http.StatusBadGateway, err, gin.H{"code": "SITE_NOTIFY_SMS_SEND_FAILED"})
		return
	}
	common.ApiSuccess(c, gin.H{"sent": true, "phone_masked": masked, "template_id": templateID, "template_param": preview})
}

// GetUserSiteRemindPref GET /api/apiduo/coding-plan/remind-pref?site_key=...
func GetUserSiteRemindPref(c *gin.Context) {
	siteKey := model.NormalizeNotifyScopeSiteKey(c.Query("site_key"))
	if siteKey == "" {
		if doc := model.FindPublishedSiteByHost(c.Request.Host); doc != nil {
			siteKey = doc.SiteKey
		} else if common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
			siteKey = model.TokenPlanNotifySiteKey
		}
	}
	siteKey = model.NormalizeNotifyScopeSiteKey(siteKey)
	disabled := model.IsUserSiteRemindDisabled(c.GetInt("id"), siteKey)
	common.ApiSuccess(c, gin.H{"site_key": siteKey, "remind_enabled": !disabled})
}

// PutUserSiteRemindPref PUT /api/apiduo/coding-plan/remind-pref
func PutUserSiteRemindPref(c *gin.Context) {
	var req struct {
		SiteKey       string `json:"site_key"`
		RemindEnabled *bool  `json:"remind_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.RemindEnabled == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	siteKey := model.NormalizeNotifyScopeSiteKey(req.SiteKey)
	if siteKey == "" {
		if doc := model.FindPublishedSiteByHost(c.Request.Host); doc != nil {
			siteKey = doc.SiteKey
		} else if common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
			siteKey = model.TokenPlanNotifySiteKey
		}
	}
	if siteKey == "" {
		common.ApiErrorT(c, "site_key required")
		return
	}
	siteKey = model.NormalizeNotifyScopeSiteKey(siteKey)
	if err := model.SetUserSiteRemindDisabled(c.GetInt("id"), siteKey, !*req.RemindEnabled); err != nil {
		common.ApiErrorT(c, "Failed to update reminder preference")
		return
	}
	common.ApiSuccess(c, gin.H{"site_key": siteKey, "remind_enabled": *req.RemindEnabled})
}
