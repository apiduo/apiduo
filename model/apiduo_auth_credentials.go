package model

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"strings"

	"crypto/sha256"
	"github.com/QuantumNous/new-api/common"
	"golang.org/x/crypto/hkdf"
	"gorm.io/gorm"
)

// ApiduoAuthCredentialOptionKey stores apiduo login provider credentials in the
// upstream options table. It ends with "Secret" so upstream GET /api/option always
// excludes it from its response (controller/option.go filters *Secret / *Key).
const ApiduoAuthCredentialOptionKey = "ApiduoAuthProviderCredentialsSecret"

// Raw stored shape (in options.value). Secret fields hold AES-256-GCM ciphertext
// (prefixed with "enc:v1:"), never plaintext. Non-secret fields are plaintext.
type storedAuthCredentials struct {
	PNVSEnabledInDB        bool   `json:"pnvs_set"`
	PNVSAccessKeyID        string `json:"pnvs_access_key_id"`
	PNVSAccessKeySecret    string `json:"pnvs_access_key_secret"` // encrypted
	PNVSSignName           string `json:"pnvs_sign_name"`
	PNVSTemplateCode       string `json:"pnvs_template_code"`
	PNVSTemplateParam      string `json:"pnvs_template_param"`
	PNVSSchemeName         string `json:"pnvs_scheme_name"` // optional: empty -> PNVS default scheme
	PNVSEndpoint           string `json:"pnvs_endpoint"`
	CaptchaReuseSMSKey     bool   `json:"captcha_reuse_sms_key"`
	CaptchaAccessKeyID     string `json:"captcha_access_key_id"`
	CaptchaAccessKeySecret string `json:"captcha_access_key_secret"` // encrypted
	CaptchaSceneID         string `json:"captcha_scene_id"`
	CaptchaPrefix          string `json:"captcha_prefix"`
	CaptchaRegion          string `json:"captcha_region"`
	CaptchaEndpoint        string `json:"captcha_endpoint"`
	WechatAppID            string `json:"wechat_app_id"`
	WechatAppSecret        string `json:"wechat_app_secret"` // encrypted
	SMSProvider            string `json:"sms_provider"`      // "aliyun_pnvs" (default when empty) | "volc"
	VolcAccessKeyID        string `json:"volc_access_key_id"`
	VolcAccessKeySecret    string `json:"volc_access_key_secret"` // encrypted
	VolcSmsAccount         string `json:"volc_sms_account"`       // 消息组ID (子账号ID)
	VolcSignName           string `json:"volc_sign_name"`
	VolcTemplateID         string `json:"volc_template_id"`       // CN_OTP 模板ID (ST_...)
	VolcScene              string `json:"volc_scene"`             // 验证码场景（发码与验码必须一致）
	VolcEndpoint           string `json:"volc_endpoint"`          // optional override, default sms.volcengineapi.com
	Revision               int64  `json:"revision"`
}

// AuthProviderCredentials is the decrypted in-memory representation.
type AuthProviderCredentials struct {
	ConfiguredInDB         bool
	PNVSAccessKeyID        string
	PNVSAccessKeySecret    string
	PNVSSignName           string
	PNVSTemplateCode       string
	PNVSTemplateParam      string
	PNVSSchemeName         string
	PNVSEndpoint           string
	CaptchaReuseSMSKey     bool
	CaptchaAccessKeyID     string
	CaptchaAccessKeySecret string
	CaptchaSceneID         string
	CaptchaPrefix          string
	CaptchaRegion          string
	CaptchaEndpoint        string
	WechatAppID            string
	WechatAppSecret        string
	SMSProvider            string
	VolcAccessKeyID        string
	VolcAccessKeySecret    string
	VolcSmsAccount         string
	VolcSignName           string
	VolcTemplateID         string
	VolcScene              string
	VolcEndpoint           string
	Revision               int64
}

// AuthCredentialPatch describes an admin update. Secret fields:
// nil pointer = keep existing stored secret; pointer to "" = clear secret;
// pointer to non-empty = encrypt and replace. Non-secret string fields always overwrite
// when their pointer is non-nil.
type AuthCredentialPatch struct {
	PNVSAccessKeyID        *string
	PNVSAccessKeySecret    *string
	PNVSSignName           *string
	PNVSTemplateCode       *string
	PNVSTemplateParam      *string
	PNVSSchemeName         *string
	PNVSEndpoint           *string
	CaptchaReuseSMSKey     *bool
	CaptchaAccessKeyID     *string
	CaptchaAccessKeySecret *string
	CaptchaSceneID         *string
	CaptchaPrefix          *string
	CaptchaRegion          *string
	CaptchaEndpoint        *string
	WechatAppID            *string
	WechatAppSecret        *string
	SMSProvider            *string
	VolcAccessKeyID        *string
	VolcAccessKeySecret    *string
	VolcSmsAccount         *string
	VolcSignName           *string
	VolcTemplateID         *string
	VolcScene              *string
	VolcEndpoint           *string
}

const credentialCipherPrefix = "enc:v1:"

func credentialAESKey() ([]byte, error) {
	pepper := strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER"))
	if pepper == "" {
		return nil, ErrIdentityCryptoNotConfig
	}
	r := hkdf.New(sha256.New, []byte(pepper), []byte("apiduo-cred-kdf-salt-v1"), []byte("apiduo-credentials-aes-key"))
	out := make([]byte, 32)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

func encryptCredentialField(field, plaintext string) (string, error) {
	if strings.TrimSpace(plaintext) == "" {
		return "", nil
	}
	key, err := credentialAESKey()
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
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), []byte("cred|"+field+"|"))
	return credentialCipherPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptCredentialField(field, stored string) (string, error) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, credentialCipherPrefix) {
		return "", errors.New("credential secret is not encrypted")
	}
	key, err := credentialAESKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, credentialCipherPrefix))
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
		return "", errors.New("credential ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("cred|"+field+"|"))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func readStoredAuthCredentials(tx *gorm.DB) (storedAuthCredentials, error) {
	var row Option
	var st storedAuthCredentials
	err := tx.Where(&Option{Key: ApiduoAuthCredentialOptionKey}).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if strings.TrimSpace(row.Value) != "" {
		if err := common.Unmarshal([]byte(row.Value), &st); err != nil {
			return st, err
		}
		st.PNVSEnabledInDB = true
	}
	return st, nil
}

// LoadAuthProviderCredentials reads credentials directly from the options table and
// decrypts secrets. Direct DB read ensures other instances see admin credential updates
// immediately (or within a short cache TTL) rather than waiting for OptionMap sync.
func LoadAuthProviderCredentials() (*AuthProviderCredentials, error) {
	if DB == nil {
		return nil, errors.New("database not initialized")
	}
	st, err := readStoredAuthCredentials(DB)
	if err != nil {
		return nil, err
	}
	return st.toDecrypted()
}

func (st storedAuthCredentials) toDecrypted() (*AuthProviderCredentials, error) {
	c := &AuthProviderCredentials{
		ConfiguredInDB:     st.PNVSEnabledInDB,
		PNVSAccessKeyID:    strings.TrimSpace(st.PNVSAccessKeyID),
		PNVSSignName:       strings.TrimSpace(st.PNVSSignName),
		PNVSTemplateCode:   strings.TrimSpace(st.PNVSTemplateCode),
		PNVSTemplateParam:  strings.TrimSpace(st.PNVSTemplateParam),
		PNVSSchemeName:     strings.TrimSpace(st.PNVSSchemeName),
		PNVSEndpoint:       strings.TrimSpace(st.PNVSEndpoint),
		CaptchaReuseSMSKey: st.CaptchaReuseSMSKey,
		CaptchaAccessKeyID: strings.TrimSpace(st.CaptchaAccessKeyID),
		CaptchaSceneID:     strings.TrimSpace(st.CaptchaSceneID),
		CaptchaPrefix:      strings.TrimSpace(st.CaptchaPrefix),
		CaptchaRegion:      strings.TrimSpace(st.CaptchaRegion),
		CaptchaEndpoint:    strings.TrimSpace(st.CaptchaEndpoint),
		WechatAppID:        strings.TrimSpace(st.WechatAppID),
		SMSProvider:        strings.TrimSpace(st.SMSProvider),
		VolcAccessKeyID:    strings.TrimSpace(st.VolcAccessKeyID),
		VolcSmsAccount:     strings.TrimSpace(st.VolcSmsAccount),
		VolcSignName:       strings.TrimSpace(st.VolcSignName),
		VolcTemplateID:     strings.TrimSpace(st.VolcTemplateID),
		VolcScene:          strings.TrimSpace(st.VolcScene),
		VolcEndpoint:       strings.TrimSpace(st.VolcEndpoint),
		Revision:           st.Revision,
	}
	var err error
	if c.PNVSAccessKeySecret, err = decryptCredentialField("pnvs_secret", st.PNVSAccessKeySecret); err != nil {
		return nil, err
	}
	if c.CaptchaAccessKeySecret, err = decryptCredentialField("captcha_secret", st.CaptchaAccessKeySecret); err != nil {
		return nil, err
	}
	if c.WechatAppSecret, err = decryptCredentialField("wechat_secret", st.WechatAppSecret); err != nil {
		return nil, err
	}
	if c.VolcAccessKeySecret, err = decryptCredentialField("volc_secret", st.VolcAccessKeySecret); err != nil {
		return nil, err
	}
	return c, nil
}

func applySecretPatch(field, currentCipher string, patch *string) (string, error) {
	if patch == nil {
		return currentCipher, nil
	}
	return encryptCredentialField(field, strings.TrimSpace(*patch))
}

func applyStrPatch(cur string, patch *string) string {
	if patch == nil {
		return cur
	}
	return strings.TrimSpace(*patch)
}

// SaveAuthProviderCredentials atomically merges the patch into the stored row via
// MutateOption (row lock + sync topic bump), encrypting any new secrets. Returns decrypted result.
func SaveAuthProviderCredentials(patch AuthCredentialPatch) (*AuthProviderCredentials, error) {
	// Validate that encryption is possible before starting transaction if a secret is being set.
	if (patch.PNVSAccessKeySecret != nil && strings.TrimSpace(*patch.PNVSAccessKeySecret) != "") ||
		(patch.CaptchaAccessKeySecret != nil && strings.TrimSpace(*patch.CaptchaAccessKeySecret) != "") ||
		(patch.WechatAppSecret != nil && strings.TrimSpace(*patch.WechatAppSecret) != "") ||
		(patch.VolcAccessKeySecret != nil && strings.TrimSpace(*patch.VolcAccessKeySecret) != "") {
		if _, err := credentialAESKey(); err != nil {
			return nil, ErrIdentityCryptoNotConfig
		}
	}

	var saved *AuthProviderCredentials
	_, err := MutateOption(ApiduoAuthCredentialOptionKey, func(cur string) (string, error) {
		var st storedAuthCredentials
		if strings.TrimSpace(cur) != "" {
			if err := common.Unmarshal([]byte(cur), &st); err != nil {
				return "", err
			}
		}
		// Validate that any existing secrets we intend to preserve can be decrypted;
		// otherwise surface the configuration error instead of writing a half-broken row.
		if _, err := st.toDecrypted(); err != nil {
			return "", err
		}

		st.PNVSEnabledInDB = true
		st.PNVSAccessKeyID = applyStrPatch(st.PNVSAccessKeyID, patch.PNVSAccessKeyID)
		var err error
		if st.PNVSAccessKeySecret, err = applySecretPatch("pnvs_secret", st.PNVSAccessKeySecret, patch.PNVSAccessKeySecret); err != nil {
			return "", err
		}
		st.PNVSSignName = applyStrPatch(st.PNVSSignName, patch.PNVSSignName)
		st.PNVSTemplateCode = applyStrPatch(st.PNVSTemplateCode, patch.PNVSTemplateCode)
		st.PNVSTemplateParam = applyStrPatch(st.PNVSTemplateParam, patch.PNVSTemplateParam)
		st.PNVSSchemeName = applyStrPatch(st.PNVSSchemeName, patch.PNVSSchemeName)
		st.PNVSEndpoint = applyStrPatch(st.PNVSEndpoint, patch.PNVSEndpoint)

		if patch.CaptchaReuseSMSKey != nil {
			st.CaptchaReuseSMSKey = *patch.CaptchaReuseSMSKey
		}
		st.CaptchaAccessKeyID = applyStrPatch(st.CaptchaAccessKeyID, patch.CaptchaAccessKeyID)
		if st.CaptchaAccessKeySecret, err = applySecretPatch("captcha_secret", st.CaptchaAccessKeySecret, patch.CaptchaAccessKeySecret); err != nil {
			return "", err
		}
		st.CaptchaSceneID = applyStrPatch(st.CaptchaSceneID, patch.CaptchaSceneID)
		st.CaptchaPrefix = applyStrPatch(st.CaptchaPrefix, patch.CaptchaPrefix)
		st.CaptchaRegion = applyStrPatch(st.CaptchaRegion, patch.CaptchaRegion)
		st.CaptchaEndpoint = applyStrPatch(st.CaptchaEndpoint, patch.CaptchaEndpoint)

		st.WechatAppID = applyStrPatch(st.WechatAppID, patch.WechatAppID)
		if st.WechatAppSecret, err = applySecretPatch("wechat_secret", st.WechatAppSecret, patch.WechatAppSecret); err != nil {
			return "", err
		}
		st.SMSProvider = applyStrPatch(st.SMSProvider, patch.SMSProvider)
		st.VolcAccessKeyID = applyStrPatch(st.VolcAccessKeyID, patch.VolcAccessKeyID)
		if st.VolcAccessKeySecret, err = applySecretPatch("volc_secret", st.VolcAccessKeySecret, patch.VolcAccessKeySecret); err != nil {
			return "", err
		}
		st.VolcSmsAccount = applyStrPatch(st.VolcSmsAccount, patch.VolcSmsAccount)
		st.VolcSignName = applyStrPatch(st.VolcSignName, patch.VolcSignName)
		st.VolcTemplateID = applyStrPatch(st.VolcTemplateID, patch.VolcTemplateID)
		st.VolcScene = applyStrPatch(st.VolcScene, patch.VolcScene)
		st.VolcEndpoint = applyStrPatch(st.VolcEndpoint, patch.VolcEndpoint)

		st.Revision++
		saved, err = st.toDecrypted()
		if err != nil {
			return "", err
		}
		b, err := common.Marshal(st)
		return string(b), err
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}
