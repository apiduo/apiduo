package service

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Credential source labels exposed to admins (never expose secret values).
const (
	CredSourceDB  = "db"
	CredSourceEnv = "env"
	CredSourceMix = "db+env"
	CredSourceOff = "none"
)

// ResolvedAuthCredentials holds the effective runtime credentials after merging
// database-stored settings (priority) with environment variable fallback.
type ResolvedAuthCredentials struct {
	// Effective values used by providers
	PNVSAccessKeyID     string
	PNVSAccessKeySecret string
	PNVSSignName        string
	PNVSTemplateCode    string
	PNVSTemplateParam   string
	PNVSSchemeName      string // empty = use Aliyun PNVS default scheme
	PNVSEndpoint        string

	CaptchaAccessKeyID     string
	CaptchaAccessKeySecret string
	CaptchaSceneID         string
	CaptchaPrefix          string
	CaptchaRegion          string
	CaptchaEndpoint        string

	WechatAppID     string
	WechatAppSecret string

	// Source & DB presence metadata for admin display
	DBConfigured        bool
	DBRevision          int64
	PNVSSource          string // db | env | db+env | none
	CaptchaAKSource     string // db | db_sms_reuse | env | none
	WechatSource        string // db | env | db+env | none
	SMSProvider        string // effective sms provider: aliyun_pnvs | volc
	SMSProviderSource  string
	SMSReady           bool // whether the selected provider's credentials are complete
	VolcAccessKeyID    string
	VolcAccessKeySecret string
	VolcSmsAccount     string
	VolcSignName       string
	VolcTemplateID     string
	VolcScene          string
	VolcEndpoint       string
	VolcReady          bool
	VolcSource         string
	PNVSReady           bool
	CaptchaReady        bool // sceneID + prefix + captcha AK all present
	CaptchaSceneOnly    bool // sceneID + prefix present (server AK readiness separate)
	WechatReady         bool
	CaptchaSceneIDValue string
	CaptchaPrefixValue  string
	CaptchaRegionValue  string
}

func maskCredTail(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return strings.Repeat("*", 4) + s[len(s)-4:]
}

var (
	authCredCacheMu    sync.Mutex
	authCredCacheVal   *ResolvedAuthCredentials
	authCredCacheExp   time.Time
	authCredCacheEnvFP string
)

const authCredCacheTTL = 5 * time.Second

func credentialEnvFingerprint() string {
	return strings.Join([]string{
		os.Getenv("PNVS_ACCESS_KEY_ID"), os.Getenv("PNVS_ACCESS_KEY_SECRET"),
		os.Getenv("PNVS_SIGN_NAME"), os.Getenv("PNVS_TEMPLATE_CODE"), os.Getenv("PNVS_SCHEME_NAME"),
		os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_ID"), os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_SECRET"),
		os.Getenv("ALIYUN_CAPTCHA_SCENE_ID"), os.Getenv("ALIYUN_CAPTCHA_PREFIX"),
		os.Getenv("WECHAT_OPEN_APP_ID"), os.Getenv("WECHAT_OPEN_APP_SECRET"),
		os.Getenv("VOLC_ACCESS_KEY_ID"), os.Getenv("VOLC_ACCESS_KEY_SECRET"),
		os.Getenv("VOLC_SMS_ACCOUNT"), os.Getenv("VOLC_SMS_SIGN"), os.Getenv("VOLC_SMS_TEMPLATE_ID"),
		os.Getenv("VOLC_SMS_SCENE"), os.Getenv("APIDUO_SMS_PROVIDER"),
	}, "|")
}

// InvalidateAuthCredentialsCache drops this instance's cached resolved credentials.
func InvalidateAuthCredentialsCache() {
	authCredCacheMu.Lock()
	authCredCacheVal = nil
	authCredCacheEnvFP = ""
	authCredCacheExp = time.Time{}
	authCredCacheMu.Unlock()
}

func init() {
	// Let common.GetPhoneAuthSettings consult unified DB+env credentials instead of
	// reading PNVS/WeChat env vars directly.
	common.SetPhoneCredentialReadinessHook(func() (bool, bool) {
		r := ResolveAuthCredentials()
		return r.SMSReady, r.WechatReady
	})
}

// ResolveAuthCredentials resolves effective credentials with DB > env precedence.
// Uses a short (5s) in-process cache so login/SMS hot paths do not query MySQL per request.
func ResolveAuthCredentials() *ResolvedAuthCredentials {
	envFP := credentialEnvFingerprint()
	authCredCacheMu.Lock()
	if authCredCacheVal != nil && authCredCacheEnvFP == envFP && time.Now().Before(authCredCacheExp) {
		c := authCredCacheVal
		authCredCacheMu.Unlock()
		return c
	}
	authCredCacheMu.Unlock()

	resolved := resolveAuthCredentialsUncached()

	authCredCacheMu.Lock()
	authCredCacheVal = resolved
	authCredCacheEnvFP = envFP
	authCredCacheExp = time.Now().Add(authCredCacheTTL)
	authCredCacheMu.Unlock()
	return resolved
}

func resolveAuthCredentialsUncached() *ResolvedAuthCredentials {
	r := &ResolvedAuthCredentials{}

	// 1. Environment baseline (fallback for fields not explicitly stored in DB)
	envPNVSAK := strings.TrimSpace(os.Getenv("PNVS_ACCESS_KEY_ID"))
	envPNVSSK := strings.TrimSpace(os.Getenv("PNVS_ACCESS_KEY_SECRET"))
	// Also accept standard Alibaba Cloud shared AK env names as last resort
	if envPNVSAK == "" {
		envPNVSAK = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID"))
	}
	if envPNVSSK == "" {
		envPNVSSK = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET"))
	}
	envPNVSSign := strings.TrimSpace(os.Getenv("PNVS_SIGN_NAME"))
	envPNVSTpl := strings.TrimSpace(os.Getenv("PNVS_TEMPLATE_CODE"))
	envPNVSTplParam := strings.TrimSpace(os.Getenv("PNVS_TEMPLATE_PARAM"))
	envPNVSScheme := strings.TrimSpace(os.Getenv("PNVS_SCHEME_NAME"))
	envPNVSEndpoint := strings.TrimSpace(os.Getenv("PNVS_ENDPOINT"))

	r.PNVSAccessKeyID = envPNVSAK
	r.PNVSAccessKeySecret = envPNVSSK
	r.PNVSSignName = envPNVSSign
	r.PNVSTemplateCode = envPNVSTpl
	r.PNVSTemplateParam = envPNVSTplParam
	r.PNVSSchemeName = envPNVSScheme
	r.PNVSEndpoint = envPNVSEndpoint
	pnvsHasDBField := false

	captchaReuseSMS := false
	captchaHasOwnAK := false
	captchaHasEnvAK := strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_ID")) != "" &&
		strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_SECRET")) != ""

	r.CaptchaAccessKeyID = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_ID"))
	r.CaptchaAccessKeySecret = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_ACCESS_KEY_SECRET"))
	r.CaptchaSceneID = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_SCENE_ID"))
	r.CaptchaPrefix = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_PREFIX"))
	r.CaptchaRegion = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_REGION"))
	r.CaptchaEndpoint = strings.TrimSpace(os.Getenv("ALIYUN_CAPTCHA_ENDPOINT"))

	r.SMSProvider = strings.TrimSpace(os.Getenv("APIDUO_SMS_PROVIDER"))
	r.VolcAccessKeyID = strings.TrimSpace(os.Getenv("VOLC_ACCESS_KEY_ID"))
	r.VolcAccessKeySecret = strings.TrimSpace(os.Getenv("VOLC_ACCESS_KEY_SECRET"))
	r.VolcSmsAccount = strings.TrimSpace(os.Getenv("VOLC_SMS_ACCOUNT"))
	r.VolcSignName = strings.TrimSpace(os.Getenv("VOLC_SMS_SIGN"))
	r.VolcTemplateID = strings.TrimSpace(os.Getenv("VOLC_SMS_TEMPLATE_ID"))
	r.VolcScene = strings.TrimSpace(os.Getenv("VOLC_SMS_SCENE"))
	r.VolcEndpoint = strings.TrimSpace(os.Getenv("VOLC_SMS_ENDPOINT"))

	r.WechatAppID = strings.TrimSpace(os.Getenv("WECHAT_OPEN_APP_ID"))
	r.WechatAppSecret = strings.TrimSpace(os.Getenv("WECHAT_OPEN_APP_SECRET"))
	wechatHasDBID, wechatHasDBSecret := false, false

	if model.DB != nil {
		if dbC, err := model.LoadAuthProviderCredentials(); err == nil && dbC != nil {
			r.DBConfigured = dbC.ConfiguredInDB
			r.DBRevision = dbC.Revision

			// Field-level DB > env merge for PNVS non-secret fields and AccessKeyID:
			// Only override env when DB explicitly holds a non-empty value, EXCEPT we track
			// whether a field came from DB so source label is accurate.
			// Note: for optional clearable fields (scheme_name), if DB row exists we use DB value
			// (allowing admin to clear a previously set scheme back to default).
			if dbC.ConfiguredInDB {
				if dbC.PNVSAccessKeyID != "" {
					r.PNVSAccessKeyID = dbC.PNVSAccessKeyID
					pnvsHasDBField = true
				}
				if dbC.PNVSAccessKeySecret != "" {
					r.PNVSAccessKeySecret = dbC.PNVSAccessKeySecret
					pnvsHasDBField = true
				}
				if dbC.PNVSSignName != "" {
					r.PNVSSignName = dbC.PNVSSignName
					pnvsHasDBField = true
				}
				if dbC.PNVSTemplateCode != "" {
					r.PNVSTemplateCode = dbC.PNVSTemplateCode
					pnvsHasDBField = true
				}
				if dbC.PNVSTemplateParam != "" {
					r.PNVSTemplateParam = dbC.PNVSTemplateParam
				}
				// SchemeName: once row exists, DB wins even when empty (so admin can clear back to default)
				r.PNVSSchemeName = dbC.PNVSSchemeName
				if dbC.PNVSEndpoint != "" {
					r.PNVSEndpoint = dbC.PNVSEndpoint
				}
			} else {
				if dbC.PNVSSchemeName != "" {
					r.PNVSSchemeName = dbC.PNVSSchemeName
				}
			}

			// Captcha fields
			captchaReuseSMS = dbC.CaptchaReuseSMSKey
			if dbC.CaptchaSceneID != "" {
				r.CaptchaSceneID = dbC.CaptchaSceneID
			}
			if dbC.CaptchaPrefix != "" {
				r.CaptchaPrefix = dbC.CaptchaPrefix
			}
			if dbC.CaptchaRegion != "" {
				r.CaptchaRegion = dbC.CaptchaRegion
			}
			if dbC.CaptchaEndpoint != "" {
				r.CaptchaEndpoint = dbC.CaptchaEndpoint
			}
			if dbC.CaptchaAccessKeyID != "" && dbC.CaptchaAccessKeySecret != "" {
				r.CaptchaAccessKeyID = dbC.CaptchaAccessKeyID
				r.CaptchaAccessKeySecret = dbC.CaptchaAccessKeySecret
				captchaHasOwnAK = true
			}

			// SMS provider selector & Volc fields (DB > env per field; SMSProvider if explicitly stored wins, including empty default to aliyun_pnvs when DB row exists):
			if dbC.SMSProvider != "" {
				r.SMSProvider = dbC.SMSProvider
			}
			if dbC.VolcAccessKeyID != "" {
				r.VolcAccessKeyID = dbC.VolcAccessKeyID
			}
			if dbC.VolcAccessKeySecret != "" {
				r.VolcAccessKeySecret = dbC.VolcAccessKeySecret
			}
			if dbC.VolcSmsAccount != "" {
				r.VolcSmsAccount = dbC.VolcSmsAccount
			}
			if dbC.VolcSignName != "" {
				r.VolcSignName = dbC.VolcSignName
			}
			if dbC.VolcTemplateID != "" {
				r.VolcTemplateID = dbC.VolcTemplateID
			}
			r.VolcScene = dbC.VolcScene
			if dbC.VolcEndpoint != "" {
				r.VolcEndpoint = dbC.VolcEndpoint
			}

			// WeChat fields
			if dbC.WechatAppID != "" {
				r.WechatAppID = dbC.WechatAppID
				wechatHasDBID = true
			}
			if dbC.WechatAppSecret != "" {
				r.WechatAppSecret = dbC.WechatAppSecret
				wechatHasDBSecret = true
			}
		} else if err != nil {
			// Decryption / DB error: never silently fall back to a different credential set
			// that might belong to a rotated key; log and continue with env baseline only.
			commonSafeLog("LoadAuthProviderCredentials failed: %v", err)
		}
	}

	// Captcha AK final precedence: dedicated DB AK > (reuse SMS AK if enabled) > env captcha AK > env PNVS AK
	switch {
	case captchaHasOwnAK:
		r.CaptchaAKSource = CredSourceDB
	case captchaReuseSMS && r.PNVSAccessKeyID != "" && r.PNVSAccessKeySecret != "":
		r.CaptchaAccessKeyID = r.PNVSAccessKeyID
		r.CaptchaAccessKeySecret = r.PNVSAccessKeySecret
		r.CaptchaAKSource = "db_sms_reuse"
	case captchaHasEnvAK:
		r.CaptchaAKSource = CredSourceEnv
	case strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID")) != "" && strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET")) != "":
		r.CaptchaAccessKeyID = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID"))
		r.CaptchaAccessKeySecret = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET"))
		r.CaptchaAKSource = CredSourceEnv
	default:
		r.CaptchaAKSource = CredSourceOff
	}

	// Apply PNVS defaults for endpoint/template param AFTER merge
	if r.PNVSTemplateParam == "" {
		r.PNVSTemplateParam = `{"code":"##code##"}`
	}
	if r.PNVSEndpoint == "" {
		r.PNVSEndpoint = "dypnsapi.aliyuncs.com"
	}
	if r.CaptchaRegion == "" {
		r.CaptchaRegion = "cn"
	}
	if r.CaptchaEndpoint == "" {
		r.CaptchaEndpoint = "captcha.cn-shanghai.aliyuncs.com"
	}

	// Sources & readiness
	pnvsFromEnv := envPNVSAK != "" && envPNVSSK != "" && envPNVSSign != "" && envPNVSTpl != ""
	pnvsCompleteNow := r.PNVSAccessKeyID != "" && r.PNVSAccessKeySecret != "" && r.PNVSSignName != "" && r.PNVSTemplateCode != ""
	r.PNVSReady = pnvsCompleteNow
	switch {
	case !pnvsCompleteNow:
		r.PNVSSource = CredSourceOff
	case pnvsHasDBField && pnvsFromEnv && r.PNVSAccessKeyID != envPNVSAK:
		r.PNVSSource = CredSourceDB
	case pnvsHasDBField && pnvsFromEnv:
		r.PNVSSource = CredSourceMix
	case pnvsHasDBField:
		r.PNVSSource = CredSourceDB
	default:
		r.PNVSSource = CredSourceEnv
	}

	r.CaptchaSceneIDValue = r.CaptchaSceneID
	r.CaptchaPrefixValue = r.CaptchaPrefix
	r.CaptchaRegionValue = r.CaptchaRegion
	r.CaptchaSceneOnly = r.CaptchaSceneID != "" && r.CaptchaPrefix != ""
	r.CaptchaReady = r.CaptchaSceneOnly && r.CaptchaAccessKeyID != "" && r.CaptchaAccessKeySecret != ""

	r.VolcReady = r.VolcAccessKeyID != "" && r.VolcAccessKeySecret != "" &&
		r.VolcSmsAccount != "" && r.VolcSignName != "" && r.VolcTemplateID != ""
	r.VolcSource = CredSourceDB
	if !r.VolcReady {
		r.VolcSource = CredSourceOff
	} else if model.DB == nil {
		r.VolcSource = CredSourceEnv
	}

	prov, provErr := NormalizeSMSProvider(r.SMSProvider)
	if provErr != nil {
		prov = SMSProviderAliyunPNVS
	}
	r.SMSProvider = prov
	if prov == SMSProviderVolc {
		r.SMSReady = r.VolcReady
		if r.VolcSource == CredSourceDB {
			r.SMSProviderSource = CredSourceDB
		} else {
			r.SMSProviderSource = CredSourceEnv
		}
	} else {
		r.SMSReady = r.PNVSReady
		r.SMSProviderSource = r.PNVSSource
	}

	r.WechatReady = r.WechatAppID != "" && r.WechatAppSecret != ""
	switch {
	case !r.WechatReady:
		r.WechatSource = CredSourceOff
	case wechatHasDBID && wechatHasDBSecret:
		r.WechatSource = CredSourceDB
	case (wechatHasDBID || wechatHasDBSecret) && strings.TrimSpace(os.Getenv("WECHAT_OPEN_APP_ID")) != "":
		r.WechatSource = CredSourceMix
	case wechatHasDBID || wechatHasDBSecret:
		r.WechatSource = CredSourceDB
	default:
		r.WechatSource = CredSourceEnv
	}
	return r
}

// AdminCredentialSnapshot builds a redacted view of stored (DB) + effective (DB merged with env)
// credentials for the admin settings page. Never returns any Secret plaintext.
func AdminCredentialSnapshot() map[string]any {
	r := ResolveAuthCredentials()

	// Raw DB-stored view for form initialization (separate from env fallback so saving one
	// card does not silently copy unrelated .env secrets into the database).
	var dbConfigured bool
	var dbPNVSAKMasked, dbPNVSSign, dbPNVSTpl, dbPNVSScheme, dbPNVSTplParam string
	var dbPNVSSecretSet bool
	var dbCaptchaReuse = true
	var dbCaptchaAKMasked, dbCaptchaSceneID, dbCaptchaPrefix, dbCaptchaRegion string
	var dbCaptchaAKSet, dbCaptchaSecretSet bool
	var dbWechatAppID string
	var dbWechatSecretSet bool
	var dbSMSProvider = SMSProviderAliyunPNVS
	var dbVolcAKMasked, dbVolcAccount, dbVolcSign, dbVolcTpl, dbVolcScene string
	var dbVolcSecretSet bool

	if model.DB != nil {
		if snap, err := model.LoadAuthProviderCredentials(); err == nil && snap != nil && snap.ConfiguredInDB {
			dbConfigured = true
			dbPNVSAKMasked = maskCredTail(snap.PNVSAccessKeyID)
			dbPNVSSign = snap.PNVSSignName
			dbPNVSTpl = snap.PNVSTemplateCode
			dbPNVSScheme = snap.PNVSSchemeName
			dbPNVSTplParam = snap.PNVSTemplateParam
			dbPNVSSecretSet = snap.PNVSAccessKeySecret != ""
			dbCaptchaReuse = snap.CaptchaReuseSMSKey
			dbCaptchaAKMasked = maskCredTail(snap.CaptchaAccessKeyID)
			dbCaptchaAKSet = snap.CaptchaAccessKeyID != ""
			dbCaptchaSecretSet = snap.CaptchaAccessKeySecret != ""
			dbCaptchaSceneID = snap.CaptchaSceneID
			dbCaptchaPrefix = snap.CaptchaPrefix
			dbCaptchaRegion = snap.CaptchaRegion
			dbWechatAppID = snap.WechatAppID
			dbWechatSecretSet = snap.WechatAppSecret != ""
			if snap.SMSProvider != "" {
				if p, err := NormalizeSMSProvider(snap.SMSProvider); err == nil {
					dbSMSProvider = p
				}
			}
			dbVolcAKMasked = maskCredTail(snap.VolcAccessKeyID)
			dbVolcSecretSet = snap.VolcAccessKeySecret != ""
			dbVolcAccount = snap.VolcSmsAccount
			dbVolcSign = snap.VolcSignName
			dbVolcTpl = snap.VolcTemplateID
			dbVolcScene = snap.VolcScene
		}
	}

	return map[string]any{
		"db_configured":     dbConfigured,
		"revision":          r.DBRevision,
		"pepper_configured": strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER")) != "",

		// DB-stored fields (form bindings)
		"db_pnvs_access_key_id_masked": dbPNVSAKMasked,
		"db_pnvs_secret_set":           dbPNVSSecretSet,
		"db_pnvs_sign_name":            dbPNVSSign,
		"db_pnvs_template_code":        dbPNVSTpl,
		"db_pnvs_template_param":       dbPNVSTplParam,
		"db_pnvs_scheme_name":          dbPNVSScheme,

		"captcha_db_reuse_sms_key":        dbCaptchaReuse,
		"captcha_db_access_key_id_masked": dbCaptchaAKMasked,
		"captcha_db_access_key_id_set":    dbCaptchaAKSet,
		"captcha_db_secret_set":           dbCaptchaSecretSet,
		"captcha_db_scene_id":             dbCaptchaSceneID,
		"captcha_db_prefix":               dbCaptchaPrefix,
		"captcha_db_region":               dbCaptchaRegion,

		"db_wechat_app_id":     dbWechatAppID,
		"db_wechat_secret_set": dbWechatSecretSet,

		// Effective runtime view (DB merged with env fallback) for status badges
		"pnvs_ready":                   r.PNVSReady,
		"pnvs_source":                  r.PNVSSource,
		"pnvs_effective_ak_id_masked":  maskCredTail(r.PNVSAccessKeyID),
		"pnvs_effective_sign_name":     r.PNVSSignName,
		"pnvs_effective_template_code": r.PNVSTemplateCode,

		"captcha_ready":              r.CaptchaReady,
		"captcha_scene_only":         r.CaptchaSceneOnly,
		"captcha_ak_source":          r.CaptchaAKSource,
		"captcha_effective_scene_id": r.CaptchaSceneID,
		"captcha_effective_prefix":   r.CaptchaPrefix,

		"wechat_ready":            r.WechatReady,
		"wechat_source":           r.WechatSource,
		"wechat_effective_app_id": r.WechatAppID,

		"sms_provider":              r.SMSProvider,
		"sms_ready":                 r.SMSReady,
		"sms_provider_source":       r.SMSProviderSource,
		"db_sms_provider":           dbSMSProvider,
		"db_volc_ak_id_masked":      dbVolcAKMasked,
		"db_volc_secret_set":        dbVolcSecretSet,
		"db_volc_sms_account":       dbVolcAccount,
		"db_volc_sign_name":         dbVolcSign,
		"db_volc_template_id":       dbVolcTpl,
		"db_volc_scene":             dbVolcScene,
		"volc_ready":                r.VolcReady,
		"volc_source":               r.VolcSource,
		"volc_effective_ak_id_masked": maskCredTail(r.VolcAccessKeyID),
		"volc_effective_sign_name":  r.VolcSignName,
		"volc_effective_template_id": r.VolcTemplateID,
	}
}

// Raw stored helpers for form initialization (so .env fallback values don't silently get
// copied into DB on unrelated saves unless admin edits them — they are shown separately as effective).
// UpdateAuthCredentialsInput mirrors the admin PUT payload.
type UpdateAuthCredentialsInput struct {
	PNVSAccessKeyID     *string `json:"pnvs_access_key_id"`
	PNVSAccessKeySecret *string `json:"pnvs_access_key_secret"`
	PNVSSignName        *string `json:"pnvs_sign_name"`
	PNVSTemplateCode    *string `json:"pnvs_template_code"`
	PNVSTemplateParam   *string `json:"pnvs_template_param"`
	PNVSSchemeName      *string `json:"pnvs_scheme_name"`

	CaptchaReuseSMSKey     *bool   `json:"captcha_reuse_sms_key"`
	CaptchaAccessKeyID     *string `json:"captcha_access_key_id"`
	CaptchaAccessKeySecret *string `json:"captcha_access_key_secret"`
	CaptchaSceneID         *string `json:"captcha_scene_id"`
	CaptchaPrefix          *string `json:"captcha_prefix"`
	CaptchaRegion          *string `json:"captcha_region"`

	WechatAppID     *string `json:"wechat_app_id"`
	WechatAppSecret *string `json:"wechat_app_secret"`

	SMSProvider         *string `json:"sms_provider"`
	VolcAccessKeyID     *string `json:"volc_access_key_id"`
	VolcAccessKeySecret *string `json:"volc_access_key_secret"`
	VolcSmsAccount      *string `json:"volc_sms_account"`
	VolcSignName        *string `json:"volc_sign_name"`
	VolcTemplateID      *string `json:"volc_template_id"`
	VolcScene           *string `json:"volc_scene"`
}

var (
	ErrCredentialPepperMissing = errors.New("服务器未配置 APIDUO_PHONE_PEPPER，无法加密保存密钥，请联系部署管理员配置后重试")
	ErrCredentialFieldInvalid  = errors.New("凭据字段长度或格式不合法")
)

// SaveAuthCredentials validates input lengths and persists encrypted credentials via model layer.
func SaveAuthCredentials(in UpdateAuthCredentialsInput) (*ResolvedAuthCredentials, error) {
	fields := []*string{
		in.PNVSAccessKeyID, in.PNVSAccessKeySecret, in.PNVSSignName, in.PNVSTemplateCode,
		in.PNVSTemplateParam, in.PNVSSchemeName, in.CaptchaAccessKeyID, in.CaptchaAccessKeySecret,
		in.CaptchaSceneID, in.CaptchaPrefix, in.CaptchaRegion, in.WechatAppID, in.WechatAppSecret,
		in.SMSProvider, in.VolcAccessKeyID, in.VolcAccessKeySecret, in.VolcSmsAccount,
		in.VolcSignName, in.VolcTemplateID, in.VolcScene,
	}
	for _, f := range fields {
		if f != nil {
			if len(strings.TrimSpace(*f)) > 256 {
				return nil, ErrCredentialFieldInvalid
			}
		}
	}
	if in.SMSProvider != nil && strings.TrimSpace(*in.SMSProvider) != "" {
		if _, err := NormalizeSMSProvider(*in.SMSProvider); err != nil {
			return nil, err
		}
	}
	if in.VolcScene != nil && len(strings.TrimSpace(*in.VolcScene)) > 64 {
		return nil, errors.New("火山引擎验证码场景 Scene 长度不能超过 64 个字符")
	}
	if in.PNVSSchemeName != nil && len(strings.TrimSpace(*in.PNVSSchemeName)) > 20 {
		return nil, errors.New("PNVS 方案名称不能超过 20 个字符（留空则使用默认方案）")
	}
	// Pre-check pepper presence if any secret is being written
	if (in.PNVSAccessKeySecret != nil && strings.TrimSpace(*in.PNVSAccessKeySecret) != "") ||
		(in.CaptchaAccessKeySecret != nil && strings.TrimSpace(*in.CaptchaAccessKeySecret) != "") ||
		(in.WechatAppSecret != nil && strings.TrimSpace(*in.WechatAppSecret) != "") ||
		(in.VolcAccessKeySecret != nil && strings.TrimSpace(*in.VolcAccessKeySecret) != "") {
		if strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER")) == "" {
			return nil, ErrCredentialPepperMissing
		}
	}

	patch := model.AuthCredentialPatch{
		PNVSAccessKeyID:        trimPtr(in.PNVSAccessKeyID),
		PNVSAccessKeySecret:    trimPtr(in.PNVSAccessKeySecret),
		PNVSSignName:           trimPtr(in.PNVSSignName),
		PNVSTemplateCode:       trimPtr(in.PNVSTemplateCode),
		PNVSTemplateParam:      trimPtr(in.PNVSTemplateParam),
		PNVSSchemeName:         trimPtr(in.PNVSSchemeName),
		CaptchaReuseSMSKey:     in.CaptchaReuseSMSKey,
		CaptchaAccessKeyID:     trimPtr(in.CaptchaAccessKeyID),
		CaptchaAccessKeySecret: trimPtr(in.CaptchaAccessKeySecret),
		CaptchaSceneID:         trimPtr(in.CaptchaSceneID),
		CaptchaPrefix:          trimPtr(in.CaptchaPrefix),
		CaptchaRegion:          trimPtr(in.CaptchaRegion),
		WechatAppID:            trimPtr(in.WechatAppID),
		WechatAppSecret:        trimPtr(in.WechatAppSecret),
		SMSProvider:            trimPtr(in.SMSProvider),
		VolcAccessKeyID:        trimPtr(in.VolcAccessKeyID),
		VolcAccessKeySecret:    trimPtr(in.VolcAccessKeySecret),
		VolcSmsAccount:         trimPtr(in.VolcSmsAccount),
		VolcSignName:           trimPtr(in.VolcSignName),
		VolcTemplateID:         trimPtr(in.VolcTemplateID),
		VolcScene:              trimPtr(in.VolcScene),
	}
	if _, err := model.SaveAuthProviderCredentials(patch); err != nil {
		if errors.Is(err, model.ErrIdentityCryptoNotConfig) {
			return nil, ErrCredentialPepperMissing
		}
		return nil, err
	}
	InvalidateAuthCredentialsCache()
	return ResolveAuthCredentials(), nil
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	s := strings.TrimSpace(*p)
	return &s
}

// ValidateAuthCredentialsInputDryRun runs the same validation rules as SaveAuthCredentials
// without writing anything to the database. Returns (message, errorCode) on failure.
func ValidateAuthCredentialsInputDryRun(in UpdateAuthCredentialsInput) (string, string) {
	fields := []*string{
		in.PNVSAccessKeyID, in.PNVSAccessKeySecret, in.PNVSSignName, in.PNVSTemplateCode,
		in.PNVSTemplateParam, in.PNVSSchemeName, in.CaptchaAccessKeyID, in.CaptchaAccessKeySecret,
		in.CaptchaSceneID, in.CaptchaPrefix, in.CaptchaRegion, in.WechatAppID, in.WechatAppSecret,
		in.SMSProvider, in.VolcAccessKeyID, in.VolcAccessKeySecret, in.VolcSmsAccount,
		in.VolcSignName, in.VolcTemplateID, in.VolcScene,
	}
	for _, f := range fields {
		if f != nil && len(strings.TrimSpace(*f)) > 256 {
			return ErrCredentialFieldInvalid.Error(), "invalid_field"
		}
	}
	if in.SMSProvider != nil && strings.TrimSpace(*in.SMSProvider) != "" {
		if _, err := NormalizeSMSProvider(*in.SMSProvider); err != nil {
			return err.Error(), "invalid_provider"
		}
	}
	if in.VolcScene != nil && len(strings.TrimSpace(*in.VolcScene)) > 64 {
		return "火山引擎验证码场景 Scene 长度不能超过 64 个字符", "invalid_field"
	}
	if in.PNVSSchemeName != nil && len(strings.TrimSpace(*in.PNVSSchemeName)) > 20 {
		return "PNVS 方案名称不能超过 20 个字符（留空则使用默认方案）", "invalid_field"
	}
	if (in.PNVSAccessKeySecret != nil && strings.TrimSpace(*in.PNVSAccessKeySecret) != "") ||
		(in.CaptchaAccessKeySecret != nil && strings.TrimSpace(*in.CaptchaAccessKeySecret) != "") ||
		(in.WechatAppSecret != nil && strings.TrimSpace(*in.WechatAppSecret) != "") ||
		(in.VolcAccessKeySecret != nil && strings.TrimSpace(*in.VolcAccessKeySecret) != "") {
		if strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER")) == "" {
			return ErrCredentialPepperMissing.Error(), "pepper_missing"
		}
	}
	return "", ""
}
