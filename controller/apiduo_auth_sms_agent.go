package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Agent-operable SMS channel configuration endpoints (mounted under /api/apiduo/admin/auth/sms-config).
// These complement the session-only /api/apiduo/auth/admin/credentials UI endpoints with:
// - machine-readable guide & schema
// - scoped PAT support (user:read / user:write, still requiring AdminAuth role >= admin)
// - optimistic concurrency via expected_revision (409 conflict returns current_revision)
// - dry_run preview returning exact diff and projected readiness without persisting.

func currentCredentialRevision() int64 {
	if model.DB == nil {
		return 0
	}
	if snap, err := model.LoadAuthProviderCredentials(); err == nil && snap != nil {
		return snap.Revision
	}
	return 0
}

func smsConfigAgentStatusSnapshot() map[string]any {
	snap := service.AdminCredentialSnapshot()
	c := common.GetPhoneAuthSettings()
	switches := common.GetPhoneAuthAdminSettings()
	return map[string]any{
		"sms_provider":        snap["sms_provider"],
		"sms_ready":           snap["sms_ready"],
		"sms_provider_source": snap["sms_provider_source"],
		"aliyun_pnvs": map[string]any{
			"ready":     snap["pnvs_ready"],
			"source":    snap["pnvs_source"],
			"ak_masked": snap["pnvs_effective_ak_id_masked"],
		},
		"volc": map[string]any{
			"ready":     snap["volc_ready"],
			"source":    snap["volc_source"],
			"ak_masked": snap["volc_effective_ak_id_masked"],
			"sign":      snap["volc_effective_sign_name"],
			"template":  snap["volc_effective_template_id"],
		},
		"runtime": map[string]any{
			"sms_channel_available":     c.SMSEnabled,
			"wechat_enabled":            c.WechatEnabled,
			"wechat_bind_phone_enabled": switches.WechatBindPhoneEnabled,
			"anonymous_phone_login":     switches.AnonymousPhoneLoginEnabled,
		},
		"revision": currentCredentialRevision(),
	}
}

func ApiduoAgentGetSMSConfigGuide(c *gin.Context) {
	writeAuthFlowSuccess(c, gin.H{
		"resource": "sms_channel_config",
		"endpoints": gin.H{
			"guide":   "GET /api/apiduo/admin/auth/sms-config/guide",
			"schema":  "GET /api/apiduo/admin/auth/sms-config/schema",
			"get":     "GET /api/apiduo/admin/auth/sms-config",
			"preview": "POST /api/apiduo/admin/auth/sms-config/preview",
			"update":  "PUT /api/apiduo/admin/auth/sms-config (supports dry_run:true and expected_revision)",
		},
		"permissions": gin.H{
			"required_user_role": "AdminAuth (role >= common.RoleAdminUser, Root for production secrets changes recommended)",
			"pat_scopes": gin.H{
				"read":  "user:read",
				"write": "user:write",
			},
			"session_auth_also_supported": true,
		},
		"workflow": []string{
			"1. GET /api/apiduo/admin/auth/sms-config/guide and /schema to inspect field rules.",
			"2. GET /api/apiduo/admin/auth/sms-config to read current non-secret values and revision (secret values are never returned; *_set booleans tell whether secrets exist).",
			"3. POST /api/apiduo/admin/auth/sms-config/preview with desired patch to validate fields and see projected readiness/diff without writing.",
			"4. PUT /api/apiduo/admin/auth/sms-config with expected_revision from step 2 to commit; on HTTP 409 re-read and retry. Omit secret fields to preserve stored secrets; set secret to \"\" to clear.",
			"5. Switch sms_provider between aliyun_pnvs and volc freely: already-issued SMS codes are always verified by the original provider recorded on their flow.",
		},
		"rules": []string{
			"sms_provider must be 'aliyun_pnvs' or 'volc' (empty string resets to default 'aliyun_pnvs').",
			"aliyun_pnvs ready requires access_key_id, access_key_secret, sign_name, template_code.",
			"volc ready requires access_key_id, access_key_secret, sms_account, sign_name, template_id; scene defaults to 'APIDUO' when empty (max 64 chars). template_id may be a legacy CN_OTP ST_ template (Volc cloud verify) or a domestic verification S1T_ level-1 template ID (ordinary SendSms with local hashed code check; do NOT use S3T_ sub-copy ID).",
			"Runtime SMS availability additionally requires the PhoneAuthSettings sms_enabled switch to be on (emergency master switch).",
			"Rate limits, per-phone daily limits and global daily SMS budget are shared across providers (cooldown keys do NOT split per provider).",
		},
		"error_codes": gin.H{
			"revision_conflict": "HTTP 409 with code='revision_conflict' and current_revision in data",
			"invalid_provider":  "HTTP 400 with code='invalid_provider'",
			"invalid_field":     "HTTP 400 with code='invalid_field'",
			"pepper_missing":    "HTTP 400 with code='pepper_missing' when APIDUO_PHONE_PEPPER is missing on server",
		},
		"example_put": gin.H{
			"expected_revision": 12,
			"sms_provider":      "volc",
			"volc": gin.H{
				"access_key_id":     "AKLT...",
				"access_key_secret": "your-secret",
				"sms_account":       "sms-group-id",
				"sign_name":         "API Duo",
				"template_id":       "ST_xxxx",
				"scene":             "APIDUO",
			},
		},
	})
}

func ApiduoAgentGetSMSConfigSchema(c *gin.Context) {
	strProp := func(desc string) gin.H {
		return gin.H{"type": "string", "maxLength": 256, "description": desc}
	}
	writeAuthFlowSuccess(c, gin.H{
		"type":                 "object",
		"additionalProperties": false,
		"properties": gin.H{
			"expected_revision": gin.H{"type": "integer", "description": "Optimistic lock: current revision from GET. Omit only for first-time setup."},
			"dry_run":           gin.H{"type": "boolean", "description": "When true, validate and return diff without persisting."},
			"sms_provider":      gin.H{"type": "string", "enum": []string{"aliyun_pnvs", "volc"}, "description": "Default SMS provider for new sends."},
			"aliyun_pnvs": gin.H{
				"type": "object",
				"properties": gin.H{
					"access_key_id":     strProp("Aliyun PNVS AccessKey ID"),
					"access_key_secret": strProp("Aliyun PNVS AccessKey Secret (omit to keep, empty to clear)"),
					"sign_name":         strProp("Aliyun PNVS gift sign name"),
					"template_code":     strProp("Aliyun PNVS template code, e.g. 100001"),
					"scheme_name":       gin.H{"type": "string", "maxLength": 20, "description": "Optional PNVS SchemeName (empty = default scheme)"},
				},
			},
			"volc": gin.H{
				"type": "object",
				"properties": gin.H{
					"access_key_id":     strProp("Volc AccessKey ID (AKLT...)"),
					"access_key_secret": strProp("Volc Secret AccessKey (omit to keep, empty to clear)"),
					"sms_account":       strProp("Volc SMS message group ID (SmsAccount)"),
					"sign_name":         strProp("Approved Volc SMS sign name"),
					"template_id":       strProp("Volc template ID: ST_... (CN_OTP cloud verify) or S1T_... (level-1 template ID for ordinary SendSms, not S3T_)"),
					"scene":             gin.H{"type": "string", "maxLength": 64, "description": "Verification Scene shared by send & check; defaults to APIDUO"},
				},
			},
		},
	})
}

type smsAgentProviderFields struct {
	AccessKeyID     *string `json:"access_key_id"`
	AccessKeySecret *string `json:"access_key_secret"`
	SignName        *string `json:"sign_name"`
	SmsAccount      *string `json:"sms_account"`
	TemplateID      *string `json:"template_id"`
	TemplateCode    *string `json:"template_code"`
	SchemeName      *string `json:"scheme_name"`
	Scene           *string `json:"scene"`
}

type smsAgentUpdateBody struct {
	ExpectedRevision *int64                  `json:"expected_revision"`
	DryRun           bool                    `json:"dry_run"`
	SMSProvider      *string                 `json:"sms_provider"`
	AliyunPNVS       *smsAgentProviderFields `json:"aliyun_pnvs"`
	Volc             *smsAgentProviderFields `json:"volc"`
}

func decodeSMSAgentBody(c *gin.Context) (*smsAgentUpdateBody, bool) {
	ct := c.GetHeader("Content-Type")
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || mt != "application/json" {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"success": false, "code": "unsupported_media_type", "message": "Content-Type must be application/json"})
		return nil, false
	}
	if !checkAuthOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "origin_forbidden", "message": "Origin not allowed"})
		return nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, phoneMaxBodyBytes))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "invalid_json", "message": "Invalid request body"})
		return nil, false
	}
	// Disallow unknown top-level keys for Agent safety.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var body smsAgentUpdateBody
	if err := dec.Decode(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "invalid_json", "message": err.Error()})
		return nil, false
	}
	return &body, true
}

func buildPatchFromAgentBody(in *smsAgentUpdateBody) service.UpdateAuthCredentialsInput {
	out := service.UpdateAuthCredentialsInput{
		SMSProvider: in.SMSProvider,
	}
	if in.AliyunPNVS != nil {
		p := in.AliyunPNVS
		out.PNVSAccessKeyID = p.AccessKeyID
		out.PNVSAccessKeySecret = p.AccessKeySecret
		out.PNVSSignName = p.SignName
		out.PNVSTemplateCode = p.TemplateCode
		out.PNVSSchemeName = p.SchemeName
	}
	if in.Volc != nil {
		v := in.Volc
		out.VolcAccessKeyID = v.AccessKeyID
		out.VolcAccessKeySecret = v.AccessKeySecret
		out.VolcSmsAccount = v.SmsAccount
		out.VolcSignName = v.SignName
		out.VolcTemplateID = v.TemplateID
		out.VolcScene = v.Scene
	}
	return out
}

func ApiduoAgentGetSMSConfig(c *gin.Context) {
	service.InvalidateAuthCredentialsCache()
	snap := service.AdminCredentialSnapshot()
	writeAuthFlowSuccess(c, gin.H{
		"revision":     currentCredentialRevision(),
		"sms_provider": snap["sms_provider"],
		"aliyun_pnvs": gin.H{
			"access_key_id_masked": snap["db_pnvs_access_key_id_masked"],
			"secret_set":           snap["db_pnvs_secret_set"],
			"sign_name":            snap["db_pnvs_sign_name"],
			"template_code":        snap["db_pnvs_template_code"],
			"scheme_name":          snap["db_pnvs_scheme_name"],
			"ready":                snap["pnvs_ready"],
			"source":               snap["pnvs_source"],
		},
		"volc": gin.H{
			"access_key_id_masked": snap["db_volc_ak_id_masked"],
			"secret_set":           snap["db_volc_secret_set"],
			"sms_account":          snap["db_volc_sms_account"],
			"sign_name":            snap["db_volc_sign_name"],
			"template_id":          snap["db_volc_template_id"],
			"scene":                snap["db_volc_scene"],
			"ready":                snap["volc_ready"],
			"source":               snap["volc_source"],
		},
		"status": smsConfigAgentStatusSnapshot(),
	})
}

func applySMSConfigAgentPatch(c *gin.Context, isPreviewEndpoint bool) {
	in, ok := decodeSMSAgentBody(c)
	if !ok {
		return
	}
	curRev := currentCredentialRevision()
	if isPreviewEndpoint {
		in.DryRun = true
	}
	if in.ExpectedRevision != nil && *in.ExpectedRevision != curRev {
		c.JSON(http.StatusConflict, gin.H{
			"success":          false,
			"code":             "revision_conflict",
			"message":          "Configuration was modified by another writer; re-read and retry.",
			"current_revision": curRev,
		})
		return
	}
	patch := buildPatchFromAgentBody(in)
	// Validate provider + lengths + dry-run diff BEFORE any DB write (SaveAuthCredentials does validation before saving).
	patchCopy := patch
	if in.DryRun {
		// Validate field rules via a non-mutating validator:
		if msg, code := service.ValidateAuthCredentialsInputDryRun(patchCopy); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": code, "message": msg})
			return
		}
		before := smsConfigAgentStatusSnapshot()
		// Return dry-run preview with explicit changed field names and non-secret values:
		changed := gin.H{}
		if in.SMSProvider != nil {
			p, _ := service.NormalizeSMSProvider(*in.SMSProvider)
			changed["sms_provider"] = p
		}
		if in.AliyunPNVS != nil {
			p := in.AliyunPNVS
			changed["aliyun_pnvs"] = nonNilStrFields(map[string]*string{
				"access_key_id": p.AccessKeyID, "access_key_secret_set": boolPtrStr(p.AccessKeySecret != nil),
				"sign_name": p.SignName, "template_code": p.TemplateCode, "scheme_name": p.SchemeName,
			})
		}
		if in.Volc != nil {
			v := in.Volc
			changed["volc"] = nonNilStrFields(map[string]*string{
				"access_key_id": v.AccessKeyID, "access_key_secret_set": boolPtrStr(v.AccessKeySecret != nil),
				"sms_account": v.SmsAccount, "sign_name": v.SignName, "template_id": v.TemplateID, "scene": v.Scene,
			})
		}
		writeAuthFlowSuccess(c, gin.H{
			"dry_run":  true,
			"applied":  false,
			"revision": curRev,
			"changed":  changed,
			"before":   before,
			"message":  "Dry-run validated. Submit with dry_run omitted/false and matching expected_revision to apply.",
		})
		return
	}

	_, err := service.SaveAuthCredentials(patch)
	if err != nil {
		code := "invalid_field"
		if errors.Is(err, service.ErrCredentialPepperMissing) {
			code = "pepper_missing"
		} else if strings.Contains(err.Error(), "sms_provider") {
			code = "invalid_provider"
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": code, "message": err.Error()})
		return
	}
	service.InvalidateAuthCredentialsCache()
	writeAuthFlowSuccess(c, gin.H{
		"applied":  true,
		"dry_run":  false,
		"revision": currentCredentialRevision(),
		"status":   smsConfigAgentStatusSnapshot(),
	})
}

func boolPtrStr(b bool) *string {
	s := "false"
	if b {
		s = "true"
	}
	return &s
}

func nonNilStrFields(in map[string]*string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

func ApiduoAgentUpdateSMSConfig(c *gin.Context) {
	applySMSConfigAgentPatch(c, false)
}

func ApiduoAgentPreviewSMSConfig(c *gin.Context) {
	applySMSConfigAgentPatch(c, true)
}
