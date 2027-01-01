package model

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/crypto/hkdf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SiteNotifyConfig holds per-site independent notification settings for pool expiry / low-balance alerts.
// Every independent site configures its own channels, thresholds, SMS templates and variable mappings.
type SiteNotifyConfig struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	SiteKey   string `json:"site_key" gorm:"type:varchar(64);not null;uniqueIndex"`
	Enabled   bool   `json:"enabled" gorm:"not null"` // site-level switch (defaults applied in defaultSiteNotifyConfig)
	UpdatedAt int64  `json:"updated_at"`
	CreatedAt int64  `json:"created_at"`

	// Rules
	ExpiryDaysJSON        string  `json:"-" gorm:"type:varchar(128);not null;default:'[7,1]'"`
	LowBalancePercent     float64 `json:"low_balance_percent" gorm:"not null;default:10"`      // <10% remaining triggers low-balance alert
	DailySmsLimitPerPhone int     `json:"daily_sms_limit_per_phone" gorm:"not null;default:5"` // per-phone SMS notification cap/day
	AllowSMS              bool    `json:"allow_sms" gorm:"not null"`
	AllowEmail            bool    `json:"allow_email" gorm:"not null"`
	AllowWebhook          bool    `json:"allow_webhook" gorm:"not null"`

	// SMS provider & credentials: "inherit" reuses platform SMS credentials (volc / aliyun_pnvs);
	// "volc" or "aliyun" uses site-specific override credentials below.
	SMSProvider    string `json:"sms_provider" gorm:"type:varchar(16);not null;default:'inherit'"`
	VolcSmsAccount string `json:"volc_sms_account" gorm:"type:varchar(64)"`
	VolcSignName   string `json:"volc_sign_name" gorm:"type:varchar(64)"`
	VolcAK         string `json:"volc_access_key_id" gorm:"type:varchar(128)"`
	VolcSKCipher   string `json:"-" gorm:"type:text"` // encrypted with pepper-derived key
	AliyunSignName string `json:"aliyun_sign_name" gorm:"type:varchar(64)"`
	AliyunAK       string `json:"aliyun_access_key_id" gorm:"type:varchar(128)"`
	AliyunSKCipher string `json:"-" gorm:"type:text"`

	// SMS templates per scene. TemplateParamMapping maps site semantic keys -> provider template variable names.
	// Example: {"days":"day_num","credits":"left_credits","expire_date":"exp_date","pool_name":"pack_name","site_name":"brand"}
	ExpiryTemplateID       string `json:"expiry_template_id" gorm:"type:varchar(64)"`
	ExpiryTemplateParamMap string `json:"expiry_template_param_map" gorm:"type:varchar(512)"` // JSON object
	LowTemplateID          string `json:"low_balance_template_id" gorm:"type:varchar(64)"`
	LowTemplateParamMap    string `json:"low_balance_template_param_map" gorm:"type:varchar(512)"` // JSON object

	// Fallback custom content overrides for email/notification (optional, empty = default localized text)
	CustomExpiryTitle string `json:"custom_expiry_title" gorm:"type:varchar(128)"`
	CustomExpiryBody  string `json:"custom_expiry_body" gorm:"type:varchar(512)"`
	CustomLowTitle    string `json:"custom_low_title" gorm:"type:varchar(128)"`
	CustomLowBody     string `json:"custom_low_body" gorm:"type:varchar(512)"`

	Revision int64 `json:"revision" gorm:"not null;default:1"`
}

func (SiteNotifyConfig) TableName() string { return "apiduo_site_notify_configs" }

// PublicSiteNotifyConfig is the redacted view safe to return from APIs (never exposes SK ciphertext).
type PublicSiteNotifyConfig struct {
	SiteKey                string            `json:"site_key"`
	Enabled                bool              `json:"enabled"`
	ExpiryDays             []int             `json:"expiry_days"`
	LowBalancePercent      float64           `json:"low_balance_percent"`
	DailySmsLimitPerPhone  int               `json:"daily_sms_limit_per_phone"`
	AllowSMS               bool              `json:"allow_sms"`
	AllowEmail             bool              `json:"allow_email"`
	AllowWebhook           bool              `json:"allow_webhook"`
	SMSProvider            string            `json:"sms_provider"`
	VolcSmsAccount         string            `json:"volc_sms_account,omitempty"`
	VolcSignName           string            `json:"volc_sign_name,omitempty"`
	VolcAK                 string            `json:"volc_access_key_id,omitempty"`
	VolcSKConfigured       bool              `json:"volc_sk_configured"`
	AliyunSignName         string            `json:"aliyun_sign_name,omitempty"`
	AliyunAK               string            `json:"aliyun_access_key_id,omitempty"`
	AliyunSKConfigured     bool              `json:"aliyun_sk_configured"`
	ExpiryTemplateID       string            `json:"expiry_template_id"`
	ExpiryTemplateParamMap map[string]string `json:"expiry_template_param_map"`
	LowTemplateID          string            `json:"low_balance_template_id"`
	LowTemplateParamMap    map[string]string `json:"low_balance_template_param_map"`
	CustomExpiryTitle      string            `json:"custom_expiry_title"`
	CustomExpiryBody       string            `json:"custom_expiry_body"`
	CustomLowTitle         string            `json:"custom_low_title"`
	CustomLowBody          string            `json:"custom_low_body"`
	Revision               int64             `json:"revision"`
}

func siteNotifyAESKey() ([]byte, error) {
	pepper := strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER"))
	if pepper == "" {
		return nil, ErrIdentityCryptoNotConfig
	}
	r := hkdf.New(sha256.New, []byte(pepper), []byte("apiduo-cred-kdf-salt-v1"), []byte("apiduo-site-notify-aes"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

func encryptSiteNotifySecret(plaintext string) (string, error) {
	if strings.TrimSpace(plaintext) == "" {
		return "", nil
	}
	key, err := siteNotifyAESKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), []byte("site-notify|sk|"))
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptSiteNotifySecret(ciphertext string) (string, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if ciphertext == "" {
		return "", nil
	}
	if !strings.HasPrefix(ciphertext, "enc:v1:") {
		return "", errors.New("site notify secret is not encrypted")
	}
	key, err := siteNotifyAESKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ciphertext, "enc:v1:"))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("site notify ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("site-notify|sk|"))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// SiteNotifyConfigPatch accepts partial updates; expected_revision=0 skips optimistic check.
type SiteNotifyConfigPatch struct {
	Enabled                *bool             `json:"enabled"`
	ExpiryDays             []int             `json:"expiry_days"`
	LowBalancePercent      *float64          `json:"low_balance_percent"`
	DailySmsLimitPerPhone  *int              `json:"daily_sms_limit_per_phone"`
	AllowSMS               *bool             `json:"allow_sms"`
	AllowEmail             *bool             `json:"allow_email"`
	AllowWebhook           *bool             `json:"allow_webhook"`
	SMSProvider            *string           `json:"sms_provider"` // inherit | volc | aliyun
	VolcSmsAccount         *string           `json:"volc_sms_account"`
	VolcSignName           *string           `json:"volc_sign_name"`
	VolcAK                 *string           `json:"volc_access_key_id"`
	VolcSK                 *string           `json:"volc_access_key_secret"` // nil = keep, "" = clear, non-empty = encrypt & set
	AliyunSignName         *string           `json:"aliyun_sign_name"`
	AliyunAK               *string           `json:"aliyun_access_key_id"`
	AliyunSK               *string           `json:"aliyun_access_key_secret"`
	ExpiryTemplateID       *string           `json:"expiry_template_id"`
	ExpiryTemplateParamMap map[string]string `json:"expiry_template_param_map"`
	LowTemplateID          *string           `json:"low_balance_template_id"`
	LowTemplateParamMap    map[string]string `json:"low_balance_template_param_map"`
	CustomExpiryTitle      *string           `json:"custom_expiry_title"`
	CustomExpiryBody       *string           `json:"custom_expiry_body"`
	CustomLowTitle         *string           `json:"custom_low_title"`
	CustomLowBody          *string           `json:"custom_low_body"`
	ExpectedRevision       *int64            `json:"expected_revision"`
}

func EnsureSiteNotifyTables() error {
	if DB == nil {
		return nil
	}
	return DB.AutoMigrate(&SiteNotifyConfig{})
}

func defaultSiteNotifyConfig(siteKey string) *SiteNotifyConfig {
	return &SiteNotifyConfig{
		SiteKey:               siteKey,
		Enabled:               true, // enabled by default for existing sites, only active rules that are configured will actually send
		ExpiryDaysJSON:        `[7,1]`,
		LowBalancePercent:     10,
		DailySmsLimitPerPhone: 5,
		AllowSMS:              true,
		AllowEmail:            true,
		AllowWebhook:          true,
		SMSProvider:           "inherit",
		Revision:              0,
	}
}

func (c *SiteNotifyConfig) toPublic() *PublicSiteNotifyConfig {
	days := ParseExpiryDaysList(c.ExpiryDaysJSON)
	if len(days) == 0 {
		days = []int{7, 1}
	}
	return &PublicSiteNotifyConfig{
		SiteKey:                c.SiteKey,
		Enabled:                c.Enabled,
		ExpiryDays:             days,
		LowBalancePercent:      c.LowBalancePercent,
		DailySmsLimitPerPhone:  c.DailySmsLimitPerPhone,
		AllowSMS:               c.AllowSMS,
		AllowEmail:             c.AllowEmail,
		AllowWebhook:           c.AllowWebhook,
		SMSProvider:            c.SMSProvider,
		VolcSmsAccount:         c.VolcSmsAccount,
		VolcSignName:           c.VolcSignName,
		VolcAK:                 maskAK(c.VolcAK),
		VolcSKConfigured:       strings.TrimSpace(c.VolcSKCipher) != "",
		AliyunSignName:         c.AliyunSignName,
		AliyunAK:               maskAK(c.AliyunAK),
		AliyunSKConfigured:     strings.TrimSpace(c.AliyunSKCipher) != "",
		ExpiryTemplateID:       c.ExpiryTemplateID,
		ExpiryTemplateParamMap: parseParamMap(c.ExpiryTemplateParamMap),
		LowTemplateID:          c.LowTemplateID,
		LowTemplateParamMap:    parseParamMap(c.LowTemplateParamMap),
		CustomExpiryTitle:      c.CustomExpiryTitle,
		CustomExpiryBody:       c.CustomExpiryBody,
		CustomLowTitle:         c.CustomLowTitle,
		CustomLowBody:          c.CustomLowBody,
		Revision:               c.Revision,
	}
}

func maskAK(ak string) string {
	if ak == "" {
		return ""
	}
	if len(ak) <= 6 {
		return "****"
	}
	return ak[:3] + "****" + ak[len(ak)-3:]
}

func parseParamMap(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = common.Unmarshal([]byte(raw), &out)
	return out
}

// ParseExpiryDaysList parses and normalizes expiry reminder day thresholds (sorted descending: e.g. [7,3,1]).
func ParseExpiryDaysList(raw string) []int {
	var list []int
	if err := common.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	return normalizeExpiryDays(list)
}

func normalizeExpiryDays(in []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, d := range in {
		if d >= 1 && d <= 365 && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	if len(out) > 10 {
		out = out[:10] // bitmap supports up to 30 stages safely
	}
	return out
}

// ExpiryStageBit maps a threshold position in the configured ExpiryDays list to a stable bitmask bit:
// for [7,1] -> 7d is bit0 (1), 1d is bit1 (2) (backward compatible with existing online values).
func ExpiryStageBit(daysIndex int, thresholdDays int) int {
	if daysIndex == 0 {
		return 1
	}
	if thresholdDays == 1 && daysIndex == 1 {
		return 2
	}
	return 1 << min(daysIndex, 25)
}

// LoadSiteNotifyConfig returns site config (never nil; defaults applied when row missing).
func LoadSiteNotifyConfig(siteKey string) *SiteNotifyConfig {
	siteKey = NormalizeNotifyScopeSiteKey(siteKey)
	if siteKey == "" || DB == nil {
		return defaultSiteNotifyConfig(siteKey)
	}
	_ = EnsureSiteNotifyTables()
	var row SiteNotifyConfig
	if err := DB.Where("site_key = ?", siteKey).First(&row).Error; err == nil {
		return normalizeLoadedSiteNotifyConfig(&row)
	}
	if IsTokenPlanNotifyScope(siteKey) {
		return defaultGatewaySurfaceNotifyConfig(TokenPlanNotifySiteKey)
	}
	return defaultSiteNotifyConfig(siteKey)
}

func normalizeLoadedSiteNotifyConfig(c *SiteNotifyConfig) *SiteNotifyConfig {
	if c.SMSProvider == "" {
		c.SMSProvider = "inherit"
	}
	if c.LowBalancePercent <= 0 || c.LowBalancePercent > 100 {
		c.LowBalancePercent = 10
	}
	if c.DailySmsLimitPerPhone <= 0 {
		c.DailySmsLimitPerPhone = 5
	}
	if c.Revision <= 0 {
		c.Revision = 1
	}
	return c
}

// GetSiteNotifyConfigPublic returns redacted config and ensures table exists.
func GetSiteNotifyConfigPublic(siteKey string) *PublicSiteNotifyConfig {
	_ = EnsureSiteNotifyTables()
	return LoadSiteNotifyConfig(siteKey).toPublic()
}

// SaveSiteNotifyConfig applies patch with optimistic locking on revision.
var ErrSiteNotifyRevisionConflict = errors.New("site notify config revision conflict")

func SaveSiteNotifyConfig(siteKey string, patch SiteNotifyConfigPatch) (*PublicSiteNotifyConfig, error) {
	siteKey = NormalizeNotifyScopeSiteKey(siteKey)
	if siteKey == "" {
		return nil, errors.New("site_key required")
	}
	if err := EnsureSiteNotifyTables(); err != nil {
		return nil, err
	}
	// Validate secrets before entering tx
	needsEncrypt := (patch.VolcSK != nil && strings.TrimSpace(*patch.VolcSK) != "") || (patch.AliyunSK != nil && strings.TrimSpace(*patch.AliyunSK) != "")
	if needsEncrypt {
		if _, err := siteNotifyAESKey(); err != nil {
			return nil, err
		}
	}
	var out *PublicSiteNotifyConfig
	err := DB.Transaction(func(tx *gorm.DB) error {
		row := SiteNotifyConfig{}
		err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if IsTokenPlanNotifyScope(siteKey) {
				siteKey = TokenPlanNotifySiteKey
				row = *defaultGatewaySurfaceNotifyConfig(siteKey)
			} else {
				row = *defaultSiteNotifyConfig(siteKey)
			}
			row.CreatedAt = common.GetTimestamp()
		} else if err != nil {
			return err
		} else {
			row = *normalizeLoadedSiteNotifyConfig(&row)
			if patch.ExpectedRevision != nil && *patch.ExpectedRevision != row.Revision {
				return ErrSiteNotifyRevisionConflict
			}
		}
		if patch.Enabled != nil {
			row.Enabled = *patch.Enabled
		}
		if patch.ExpiryDays != nil {
			days := normalizeExpiryDays(patch.ExpiryDays)
			if len(days) == 0 {
				return errors.New("expiry_days must contain at least one integer between 1 and 365")
			}
			b, _ := common.Marshal(days)
			row.ExpiryDaysJSON = string(b)
		}
		if patch.LowBalancePercent != nil {
			if *patch.LowBalancePercent <= 0 || *patch.LowBalancePercent > 90 {
				return errors.New("low_balance_percent must be in (0, 90]")
			}
			row.LowBalancePercent = *patch.LowBalancePercent
		}
		if patch.DailySmsLimitPerPhone != nil {
			if *patch.DailySmsLimitPerPhone < 1 || *patch.DailySmsLimitPerPhone > 50 {
				return errors.New("daily_sms_limit_per_phone must be in [1, 50]")
			}
			row.DailySmsLimitPerPhone = *patch.DailySmsLimitPerPhone
		}
		if patch.AllowSMS != nil {
			row.AllowSMS = *patch.AllowSMS
		}
		if patch.AllowEmail != nil {
			row.AllowEmail = *patch.AllowEmail
		}
		if patch.AllowWebhook != nil {
			row.AllowWebhook = *patch.AllowWebhook
		}
		if patch.SMSProvider != nil {
			p := strings.TrimSpace(*patch.SMSProvider)
			if p != "inherit" && p != "volc" && p != "aliyun" {
				return errors.New("sms_provider must be inherit, volc or aliyun")
			}
			row.SMSProvider = p
		}
		if patch.VolcSmsAccount != nil {
			row.VolcSmsAccount = strings.TrimSpace(*patch.VolcSmsAccount)
		}
		if patch.VolcSignName != nil {
			row.VolcSignName = strings.TrimSpace(*patch.VolcSignName)
		}
		if patch.VolcAK != nil {
			row.VolcAK = strings.TrimSpace(*patch.VolcAK)
		}
		if patch.VolcSK != nil {
			enc, e := encryptSiteNotifySecret(*patch.VolcSK)
			if e != nil {
				return e
			}
			row.VolcSKCipher = enc
		}
		if patch.AliyunSignName != nil {
			row.AliyunSignName = strings.TrimSpace(*patch.AliyunSignName)
		}
		if patch.AliyunAK != nil {
			row.AliyunAK = strings.TrimSpace(*patch.AliyunAK)
		}
		if patch.AliyunSK != nil {
			enc, e := encryptSiteNotifySecret(*patch.AliyunSK)
			if e != nil {
				return e
			}
			row.AliyunSKCipher = enc
		}
		if patch.ExpiryTemplateID != nil {
			row.ExpiryTemplateID = strings.TrimSpace(*patch.ExpiryTemplateID)
		}
		if patch.ExpiryTemplateParamMap != nil {
			b, _ := common.Marshal(patch.ExpiryTemplateParamMap)
			row.ExpiryTemplateParamMap = string(b)
		}
		if patch.LowTemplateID != nil {
			row.LowTemplateID = strings.TrimSpace(*patch.LowTemplateID)
		}
		if patch.LowTemplateParamMap != nil {
			b, _ := common.Marshal(patch.LowTemplateParamMap)
			row.LowTemplateParamMap = string(b)
		}
		if patch.CustomExpiryTitle != nil {
			row.CustomExpiryTitle = strings.TrimSpace(*patch.CustomExpiryTitle)
		}
		if patch.CustomExpiryBody != nil {
			row.CustomExpiryBody = strings.TrimSpace(*patch.CustomExpiryBody)
		}
		if patch.CustomLowTitle != nil {
			row.CustomLowTitle = strings.TrimSpace(*patch.CustomLowTitle)
		}
		if patch.CustomLowBody != nil {
			row.CustomLowBody = strings.TrimSpace(*patch.CustomLowBody)
		}
		now := common.GetTimestamp()
		row.UpdatedAt = now
		// Every successful write strictly increments revision (new row: default 0 -> 1; subsequent -> 2, 3...).
		// Never reset revision on create, otherwise the 1st write returns 1 and a duplicate write with
		// expected_revision=1 would wrongly pass the optimistic lock check.
		if row.Revision <= 0 {
			row.Revision = 0
		}
		row.Revision++
		if row.ID == 0 {
			// Use explicit field selection on INSERT so boolean fields with gorm:"default:true"
			// (AllowEmail, AllowWebhook) persist an explicit false instead of GORM substituting the default true.
			if err := tx.Select("*").Create(&row).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
		}
		out = row.toPublic()
		return nil
	})
	return out, err
}

// ResolvedSiteSMSCredentials resolves effective SMS sending credentials for a site (inherit platform or site override).
type ResolvedSiteSMSCredentials struct {
	Provider     string // "volc" or "aliyun"
	AccessKeyID  string
	AccessKeySec string
	SignName     string
	SmsAccount   string // volc only
	Endpoint     string
	FromInherit  bool
}

func (r *ResolvedSiteSMSCredentials) ValidForNotify() bool {
	if r == nil {
		return false
	}
	if r.Provider == "volc" {
		return r.AccessKeyID != "" && r.AccessKeySec != "" && r.SignName != "" && r.SmsAccount != ""
	}
	if r.Provider == "aliyun" {
		return r.AccessKeyID != "" && r.AccessKeySec != "" && r.SignName != ""
	}
	return false
}

// ResolveSiteSMSCredentials resolves effective credentials for a site notification config.
func ResolveSiteSMSCredentials(cfg *SiteNotifyConfig) (*ResolvedSiteSMSCredentials, error) {
	if cfg == nil || !cfg.AllowSMS {
		return nil, nil
	}
	// Platform credentials from model (already decrypted)
	platformVolc, platformAliyun := platformSMSCredentials()
	provider := cfg.SMSProvider
	if provider == "" || provider == "inherit" {
		// Prefer whichever platform provider is ready
		if platformVolc != nil && platformVolc.AccessKeyID != "" && platformVolc.AccessKeySec != "" {
			if cfg.ExpiryTemplateID != "" || cfg.LowTemplateID != "" {
				// Only inherit account/sign if site did not override sign
				v := *platformVolc
				v.FromInherit = true
				if cfg.VolcSignName != "" {
					v.SignName = cfg.VolcSignName
				}
				if cfg.VolcSmsAccount != "" {
					v.SmsAccount = cfg.VolcSmsAccount
				}
				return &v, nil
			}
		}
		if platformAliyun != nil && platformAliyun.AccessKeyID != "" && platformAliyun.AccessKeySec != "" {
			a := *platformAliyun
			a.FromInherit = true
			if cfg.AliyunSignName != "" {
				a.SignName = cfg.AliyunSignName
			}
			return &a, nil
		}
		// Fallback: if site explicit provider was requested, use it even if inherit found nothing
		if provider == "inherit" {
			return nil, nil
		}
	}
	switch provider {
	case "volc":
		sk, err := decryptSiteNotifySecret(cfg.VolcSKCipher)
		if err != nil {
			return nil, err
		}
		if sk == "" && cfg.VolcAK != "" {
			sk = platformVolcSecretIfMatch(platformVolc, cfg.VolcAK)
		}
		return &ResolvedSiteSMSCredentials{
			Provider: "volc", AccessKeyID: cfg.VolcAK, AccessKeySec: sk,
			SignName: cfg.VolcSignName, SmsAccount: cfg.VolcSmsAccount, FromInherit: false,
		}, nil
	case "aliyun":
		sk, err := decryptSiteNotifySecret(cfg.AliyunSKCipher)
		if err != nil {
			return nil, err
		}
		return &ResolvedSiteSMSCredentials{
			Provider: "aliyun", AccessKeyID: cfg.AliyunAK, AccessKeySec: sk,
			SignName: cfg.AliyunSignName, FromInherit: false,
		}, nil
	}
	return nil, nil
}

func platformSMSCredentials() (*ResolvedSiteSMSCredentials, *ResolvedSiteSMSCredentials) {
	pick := func(dbVal, envKey string) string {
		if s := strings.TrimSpace(dbVal); s != "" {
			return s
		}
		return strings.TrimSpace(os.Getenv(envKey))
	}
	dbC, err := LoadAuthProviderCredentials()
	var volcAK, volcSK, volcSign, volcAcct, volcEp string
	var aliAK, aliSK, aliSign string
	if err == nil && dbC != nil {
		volcAK, volcSK, volcSign, volcAcct, volcEp = dbC.VolcAccessKeyID, dbC.VolcAccessKeySecret, dbC.VolcSignName, dbC.VolcSmsAccount, dbC.VolcEndpoint
		aliAK, aliSK, aliSign = dbC.PNVSAccessKeyID, dbC.PNVSAccessKeySecret, dbC.PNVSSignName
	}
	volc := &ResolvedSiteSMSCredentials{
		Provider:     "volc",
		AccessKeyID:  pick(volcAK, "VOLC_ACCESS_KEY_ID"),
		AccessKeySec: pick(volcSK, "VOLC_ACCESS_KEY_SECRET"),
		SignName:     pick(volcSign, "VOLC_SMS_SIGN"),
		SmsAccount:   pick(volcAcct, "VOLC_SMS_ACCOUNT"),
		Endpoint:     pick(volcEp, "VOLC_SMS_ENDPOINT"),
	}
	if volc.Endpoint == "" {
		volc.Endpoint = "sms.volcengineapi.com"
	}
	aliyun := &ResolvedSiteSMSCredentials{
		Provider:     "aliyun",
		AccessKeyID:  pick(aliAK, "ALIBABA_CLOUD_ACCESS_KEY_ID"),
		AccessKeySec: pick(aliSK, "ALIBABA_CLOUD_ACCESS_KEY_SECRET"),
		SignName:     pick(aliSign, "ALIYUN_SMS_SIGN_NAME"),
		Endpoint:     "dysmsapi.aliyuncs.com",
	}
	if aliyun.AccessKeyID == "" {
		// PNVS dedicated env names used by apiduo
		aliyun.AccessKeyID = strings.TrimSpace(os.Getenv("PNVS_ACCESS_KEY_ID"))
		aliyun.AccessKeySec = strings.TrimSpace(os.Getenv("PNVS_ACCESS_KEY_SECRET"))
	}
	return volc, aliyun
}

func platformVolcSecretIfMatch(v *ResolvedSiteSMSCredentials, ak string) string {
	if v != nil && v.AccessKeyID == ak {
		return v.AccessKeySec
	}
	return ""
}

// SiteUserRemindPref lets an end user opt out of reminders for a specific independent site.
type SiteUserRemindPref struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	SiteKey   string `json:"site_key" gorm:"type:varchar(64);not null;uniqueIndex:idx_site_user_remind,priority:1"`
	UserId    int    `json:"user_id" gorm:"not null;uniqueIndex:idx_site_user_remind,priority:2"`
	RemindOff bool   `json:"remind_off" gorm:"not null;default:false"`
	UpdatedAt int64  `json:"updated_at"`
}

func (SiteUserRemindPref) TableName() string { return "apiduo_site_user_remind_prefs" }

func EnsureSiteUserRemindPrefTables() error {
	if DB == nil {
		return nil
	}
	return DB.AutoMigrate(&SiteUserRemindPref{})
}

func IsUserSiteRemindDisabled(userId int, siteKey string) bool {
	siteKey = NormalizeNotifyScopeSiteKey(siteKey)
	if userId <= 0 || siteKey == "" || DB == nil {
		return false
	}
	if err := EnsureSiteUserRemindPrefTables(); err != nil {
		return false
	}
	var row SiteUserRemindPref
	if err := DB.Select("remind_off").Where("site_key = ? AND user_id = ?", siteKey, userId).First(&row).Error; err != nil {
		return false
	}
	return row.RemindOff
}

func SetUserSiteRemindDisabled(userId int, siteKey string, disabled bool) error {
	siteKey = NormalizeNotifyScopeSiteKey(siteKey)
	if userId <= 0 || siteKey == "" {
		return errors.New("invalid user or site_key")
	}
	if err := EnsureSiteUserRemindPrefTables(); err != nil {
		return err
	}
	now := common.GetTimestamp()
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "site_key"}, {Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"remind_off", "updated_at"}),
	}).Create(&SiteUserRemindPref{SiteKey: siteKey, UserId: userId, RemindOff: disabled, UpdatedAt: now}).Error
}

// UserRemindDisabledSet batch-loads disabled user_ids for a set of users on a site.
func UserRemindDisabledSet(siteKey string, userIds []int) map[int]bool {
	siteKey = NormalizeNotifyScopeSiteKey(siteKey)
	out := map[int]bool{}
	if len(userIds) == 0 || siteKey == "" || DB == nil {
		return out
	}
	if err := EnsureSiteUserRemindPrefTables(); err != nil {
		return out
	}
	var rows []SiteUserRemindPref
	if err := DB.Select("user_id").Where("site_key = ? AND user_id IN ? AND remind_off = ?", siteKey, compactUniqueInts(userIds), true).Find(&rows).Error; err == nil {
		for _, r := range rows {
			out[r.UserId] = true
		}
	}
	return out
}

// SitePoolExpiryAlert is one claimed expiry reminder for a pool with a specific configured threshold (in days).
type SitePoolExpiryAlert struct {
	Sub      UserSubscription
	PoolKind string
	Days     int // configured threshold that triggered this alert (e.g. 7, 3, 1)
	RemQuota int64
}

func siteNotifyLowBalanceRatio(cfg *SiteNotifyConfig) float64 {
	ratio := cfg.LowBalancePercent / 100.0
	if ratio <= 0 || ratio > 1 {
		return 0.10
	}
	return ratio
}

// pickSitePoolExpiryThreshold is the single source of truth for choosing which configured expiry
// threshold applies to a pool. thresholds must be normalized descending; it scans from the smallest
// (most urgent) unsent threshold toward larger ones.
func pickSitePoolExpiryThreshold(thresholds []int, endTime, now int64, mask int) (int, int) {
	for i := len(thresholds) - 1; i >= 0; i-- {
		d := thresholds[i]
		bit := ExpiryStageBit(i, d)
		if endTime <= now+int64(d)*86400 && (mask&bit) == 0 {
			return d, bit
		}
	}
	return 0, 0
}

func sitePoolEffectiveRemindMask(m SiteSubscriptionPoolMeta, endTime int64) int {
	if m.ExpiryRemindEndTime != endTime {
		return 0
	}
	return m.ExpiryRemindStage
}

// SitePoolRemindPreviewItem is a read-only view of one alert that the reminder engine would currently claim.
type SitePoolRemindPreviewItem struct {
	Sub      UserSubscription
	PoolKind string
	Kind     string // "expiry" or "low_balance"
	Stage    string // expiry_<days>d (threshold in days) or "low_balance"
	Days     int    // threshold days for expiry items (0 for low_balance)
	Bit      int    // stage bitmask bit for expiry items (0 for low_balance)
	RemQuota int64
}

// ListActiveSitePoolSiteKeys returns distinct site_key values that have at least one active, non-expired site pool.
func ListActiveSitePoolSiteKeys(ctx context.Context) ([]string, error) {
	now := GetDBTimestamp()
	var siteKeys []string
	err := DB.WithContext(ctx).Model(&UserSubscription{}).
		Where("site_key <> '' AND coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now).
		Distinct("site_key").Pluck("site_key", &siteKeys).Error
	if err != nil {
		return siteKeys, err
	}
	// Include the Token Plan facade notification scope when legacy window subscriptions exist.
	var winCnt int64
	if cErr := DB.WithContext(ctx).Model(&UserSubscription{}).
		Where("site_key = '' AND coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now).
		Limit(1).Count(&winCnt).Error; cErr == nil && winCnt > 0 {
		siteKeys = append(siteKeys, TokenPlanNotifySiteKey)
	}
	return siteKeys, nil
}

// PreviewSitePoolRemindersForSite evaluates the exact same rules and masks as the reminder engine for ONE
// site without mutating any latch. A pool produces at most ONE expiry item (matching the real claim).
func PreviewSitePoolRemindersForSite(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]SitePoolRemindPreviewItem, error) {
	out := []SitePoolRemindPreviewItem{}
	siteKey = strings.TrimSpace(siteKey)
	if cfg == nil || !cfg.Enabled || siteKey == "" || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	now := GetDBTimestamp()
	thresholds := ParseExpiryDaysList(cfg.ExpiryDaysJSON)
	maxDays := 0
	if len(thresholds) > 0 {
		maxDays = thresholds[0]
	}
	ratio := siteNotifyLowBalanceRatio(cfg)

	query := DB.WithContext(ctx).
		Where("site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0",
			siteKey, true, "active", now)
	if maxDays > 0 {
		query = query.Where("end_time <= ? OR amount_total - amount_used < ? * amount_total", now+int64(maxDays)*86400, ratio)
	} else {
		query = query.Where("amount_total - amount_used < ? * amount_total", ratio)
	}
	var pools []UserSubscription
	if err := query.Order("end_time asc, id asc").Limit(limit * 4).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	ids := make([]int, 0, len(pools))
	for _, s := range pools {
		ids = append(ids, s.Id)
	}
	var metas []SiteSubscriptionPoolMeta
	if err := DB.WithContext(ctx).Where("user_subscription_id IN ?", ids).Find(&metas).Error; err != nil {
		return out, err
	}
	metaMap := map[int]SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}
	disabledUsers := UserRemindDisabledSet(siteKey, userIDsOfSubs(pools))

	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] || s.AmountTotal <= s.AmountUsed {
			continue
		}
		kind := kinds[s.Id]
		m := metaMap[s.Id]
		rem := max(s.AmountTotal-s.AmountUsed, 0)
		if len(thresholds) > 0 {
			mask := sitePoolEffectiveRemindMask(m, s.EndTime)
			if days, bit := pickSitePoolExpiryThreshold(thresholds, s.EndTime, now, mask); days > 0 && bit > 0 {
				out = append(out, SitePoolRemindPreviewItem{
					Sub: s, PoolKind: kind, Kind: "expiry",
					Stage: fmt.Sprintf("expiry_%dd", days), Days: days, Bit: bit, RemQuota: rem,
				})
			}
		}
		if len(out) >= limit {
			break
		}
		if !m.LowBalanceReminded && float64(rem) < ratio*float64(s.AmountTotal) {
			out = append(out, SitePoolRemindPreviewItem{
				Sub: s, PoolKind: kind, Kind: "low_balance", Stage: "low_balance", RemQuota: rem,
			})
		}
	}
	return out, nil
}

// ClaimSitePoolExpiryAlertsForSite claims due, un-notified expiry thresholds for pools of ONE site according to its
// SiteNotifyConfig (Enabled + ExpiryDays list). A pool produces at most ONE alert per call; its threshold is the
// tightest entered threshold not yet sent for the current end_time.
// Backward compatibility: [7,1] maps to bit0=1(7d) and bit1=2(1d); additional thresholds use bits 2..24.
func ClaimSitePoolExpiryAlertsForSite(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]SitePoolExpiryAlert, error) {
	out := []SitePoolExpiryAlert{}
	if cfg == nil || !cfg.Enabled || strings.TrimSpace(siteKey) == "" || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	thresholds := ParseExpiryDaysList(cfg.ExpiryDaysJSON)
	if len(thresholds) == 0 {
		return out, nil
	}
	maxDays := thresholds[0] // normalized descending
	now := GetDBTimestamp()
	cutoff := now + int64(maxDays)*86400
	var pools []UserSubscription
	if err := DB.WithContext(ctx).
		Where("site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND end_time <= ? AND amount_total > amount_used AND coding_team_seats = 0",
			siteKey, true, "active", now, cutoff).
		Order("end_time asc, id asc").Limit(limit * 2).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	ids := make([]int, 0, len(pools))
	for _, s := range pools {
		ids = append(ids, s.Id)
	}
	var metas []SiteSubscriptionPoolMeta
	_ = DB.WithContext(ctx).Where("user_subscription_id IN ?", ids).Find(&metas).Error
	metaMap := map[int]SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}
	disabledUsers := UserRemindDisabledSet(siteKey, userIDsOfSubs(pools))

	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] {
			continue
		}
		kind := kinds[s.Id]
		m := metaMap[s.Id]
		mask := sitePoolEffectiveRemindMask(m, s.EndTime)
		// thresholds is sorted descending (largest days first). Scan from the END (smallest days = most
		// urgent) toward 0 and pick the FIRST unsent entered threshold so 12h-remaining sends 1d, not 7d.
		pickDays, bestBit := pickSitePoolExpiryThreshold(thresholds, s.EndTime, now, mask)
		if pickDays <= 0 || bestBit == 0 {
			continue
		}
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			lNow := time.Now().Unix()
			if locked.EndTime <= lNow || locked.AmountTotal <= locked.AmountUsed {
				return nil
			}
			// Re-verify picked threshold still applies on locked row
			lMask := 0
			var mRow SiteSubscriptionPoolMeta
			err := tx.Where("user_subscription_id = ?", s.Id).First(&mRow).Error
			if err == nil {
				lMask = sitePoolEffectiveRemindMask(mRow, locked.EndTime)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			chosenDays, chosenBit := pickSitePoolExpiryThreshold(thresholds, locked.EndTime, lNow, lMask)
			if chosenBit == 0 {
				return nil
			}
			newMask := lMask | chosenBit
			if err == gorm.ErrRecordNotFound || mRow.UserSubscriptionId == 0 {
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId:  locked.Id,
					SiteKey:             locked.SiteKey,
					PoolKind:            kind,
					ExpiryRemindStage:   newMask,
					ExpiryRemindEndTime: locked.EndTime,
					UpdatedAt:           common.GetTimestamp(),
				})
				if cr.Error != nil {
					return cr.Error
				}
				if cr.RowsAffected == 0 {
					return nil
				}
			} else {
				if uErr := tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", s.Id).
					Updates(map[string]any{
						"expiry_remind_stage":    newMask,
						"expiry_remind_end_time": locked.EndTime,
						"updated_at":             common.GetTimestamp(),
					}).Error; uErr != nil {
					return uErr
				}
			}
			pickDays = chosenDays
			s = locked
			claimed = true
			return nil
		})
		if err == nil && claimed {
			out = append(out, SitePoolExpiryAlert{Sub: s, PoolKind: kind, Days: pickDays, RemQuota: max(s.AmountTotal-s.AmountUsed, 0)})
		}
	}
	return out, nil
}

func userIDsOfSubs(subs []UserSubscription) []int {
	ids := make([]int, 0, len(subs))
	for _, s := range subs {
		ids = append(ids, s.UserId)
	}
	return ids
}

// ClaimSitePoolLowBalanceAlertsForSite claims pools of ONE site whose remaining ratio falls below the site's
// configured LowBalancePercent/100, respecting per-user opt-out and low_balance_reminded latch (rearmed on recharge).
func ClaimSitePoolLowBalanceAlertsForSite(ctx context.Context, siteKey string, cfg *SiteNotifyConfig, limit int) ([]PoolLowBalanceItem, error) {
	out := []PoolLowBalanceItem{}
	if cfg == nil || !cfg.Enabled || strings.TrimSpace(siteKey) == "" || limit <= 0 || DB == nil {
		return out, nil
	}
	if err := EnsureSitePoolStatsSchema(); err != nil {
		return out, err
	}
	ratio := siteNotifyLowBalanceRatio(cfg)
	now := GetDBTimestamp()
	_ = DB.WithContext(ctx).Exec(`
		UPDATE apiduo_site_subscription_pool_meta SET low_balance_reminded = 0, updated_at = ?
		WHERE user_subscription_id IN (
			SELECT id FROM (SELECT us.id FROM user_subscriptions us
				JOIN apiduo_site_subscription_pool_meta m ON m.user_subscription_id = us.id
				WHERE us.site_key = ? AND us.status = 'active' AND us.end_time > ? AND us.amount_total > 0
				AND us.amount_total - us.amount_used >= ? * us.amount_total AND m.low_balance_reminded = 1 LIMIT ?) t
		)`, common.GetTimestamp(), siteKey, now, ratio, limit).Error

	var pools []UserSubscription
	if err := DB.WithContext(ctx).
		Where("site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0",
			siteKey, true, "active", now).
		Where("amount_total - amount_used < ? * amount_total", ratio).
		Order("end_time asc").Limit(limit).Find(&pools).Error; err != nil {
		return out, err
	}
	if len(pools) == 0 {
		return out, nil
	}
	kinds := PoolKindsForUserSubscriptions(pools)
	disabledUsers := UserRemindDisabledSet(siteKey, userIDsOfSubs(pools))
	for _, s := range pools {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		if disabledUsers[s.UserId] {
			continue
		}
		kind := kinds[s.Id]
		claimed := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := lockForUpdate(tx).Where("id = ? AND status = ?", s.Id, "active").First(&locked).Error; err != nil {
				return err
			}
			if locked.AmountTotal <= 0 || float64(locked.AmountTotal-locked.AmountUsed) >= ratio*float64(locked.AmountTotal) {
				return nil
			}
			var mRow SiteSubscriptionPoolMeta
			qErr := tx.Where("user_subscription_id = ?", s.Id).First(&mRow).Error
			if qErr == gorm.ErrRecordNotFound {
				cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSubscriptionPoolMeta{
					UserSubscriptionId: locked.Id, SiteKey: locked.SiteKey, PoolKind: kind,
					LowBalanceReminded: true, UpdatedAt: common.GetTimestamp(),
				})
				if cr.Error != nil {
					return cr.Error
				}
				if cr.RowsAffected == 0 {
					return nil
				}
			} else if qErr != nil {
				return qErr
			} else if !mRow.LowBalanceReminded {
				if uErr := tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", s.Id).
					Update("low_balance_reminded", true).Error; uErr != nil {
					return uErr
				}
			} else {
				return nil
			}
			s = locked
			claimed = true
			return nil
		})
		if err == nil && claimed {
			out = append(out, PoolLowBalanceItem{Sub: s, PoolKind: kind, RemQuota: max(s.AmountTotal-s.AmountUsed, 0)})
		}
	}
	return out, nil
}

// ReleaseSitePoolExpiryAlertBit clears the specific threshold bit (for retry on delivery failure).
func ReleaseSitePoolExpiryAlertBit(cfg *SiteNotifyConfig, subId int, endTime int64, thresholdDays int) {
	if cfg == nil || subId <= 0 {
		return
	}
	thresholds := ParseExpiryDaysList(cfg.ExpiryDaysJSON)
	bit := 0
	for i, d := range thresholds {
		if d == thresholdDays {
			bit = ExpiryStageBit(i, d)
			break
		}
	}
	if bit == 0 {
		return
	}
	_ = DB.Model(&SiteSubscriptionPoolMeta{}).
		Where("user_subscription_id = ? AND expiry_remind_end_time = ?", subId, endTime).
		Update("expiry_remind_stage", gorm.Expr("expiry_remind_stage & ~?", bit)).Error
}

// ClickHouse-safe daily SMS send counter table for per-site, per-phone daily notification budget.
type SiteSmsNotifyDailyCount struct {
	ID        int64  `json:"id" gorm:"primaryKey"`
	SiteKey   string `json:"site_key" gorm:"type:varchar(64);not null;uniqueIndex:idx_sms_day_site_phone,priority:1"`
	PhoneHash string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:idx_sms_day_site_phone,priority:2"` // sha256(pepper|phone) never plaintext
	DayStart  int64  `json:"day_start" gorm:"not null;uniqueIndex:idx_sms_day_site_phone,priority:3"`
	Count     int    `json:"count" gorm:"not null;default:0"`
	UpdatedAt int64  `json:"updated_at"`
}

func (SiteSmsNotifyDailyCount) TableName() string { return "apiduo_site_sms_notify_daily" }

func EnsureSiteSmsNotifyDailyTable() error {
	if DB == nil {
		return nil
	}
	return DB.AutoMigrate(&SiteSmsNotifyDailyCount{})
}

// ClaimSiteSmsDailyQuota atomically increments today's send counter for phoneHash on siteKey, returning false if limit reached.
func ClaimSiteSmsDailyQuota(siteKey, phoneE164 string, limit int) (bool, error) {
	if limit <= 0 {
		limit = 5
	}
	if err := EnsureSiteSmsNotifyDailyTable(); err != nil {
		return false, err
	}
	sum := sha256.Sum256([]byte("site-notify-phone|" + siteKey + "|" + phoneE164))
	ph := fmt.Sprintf("%x", sum[:])
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	ok := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row SiteSmsNotifyDailyCount
		err := lockForUpdate(tx).Where("site_key = ? AND phone_hash = ? AND day_start = ?", siteKey, ph, dayStart).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			cr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteSmsNotifyDailyCount{
				SiteKey: siteKey, PhoneHash: ph, DayStart: dayStart, Count: 1, UpdatedAt: common.GetTimestamp(),
			})
			if cr.Error != nil {
				return cr.Error
			}
			ok = cr.RowsAffected > 0
			return nil
		}
		if err != nil {
			return err
		}
		if row.Count >= limit {
			ok = false
			return nil
		}
		row.Count++
		if err := tx.Model(&SiteSmsNotifyDailyCount{}).Where("id = ?", row.ID).Updates(map[string]any{"count": row.Count, "updated_at": common.GetTimestamp()}).Error; err != nil {
			return err
		}
		ok = true
		return nil
	})
	return ok, err
}
