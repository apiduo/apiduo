package model

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"golang.org/x/crypto/hkdf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AuthIdentityProviderMobile     = "mobile"
	AuthIdentityProviderWechatOpen = "wechat_open"

	PhoneSceneLogin       = "login"
	PhoneSceneBind        = "bind"
	PhoneScenePhoneRebind = "phone_rebind"
	PhoneSceneWechatBind  = "wx_bind"
	PhoneSceneStepUp      = "stepup"
	PhoneSceneDeviceSMS   = "device_sms"

	AuthFlowPurposeApiduoSMS      = "auth_sms"
	AuthFlowPurposeStepUpSMS      = "auth_stepup_sms"
	AuthFlowPurposeDeviceSMS      = "auth_device_sms"
	AuthFlowPurposeStepUpGrant    = "auth_stepup_grant"
	AuthFlowPurposePasskeyNonce   = "auth_pk_nonce"
	AuthFlowPurposeWechatStart    = "wx_start"
	AuthFlowPurposeWechatExchange = "wx_exchange_ticket"
	AuthFlowPurposeAuthHandoff    = "auth_local_handoff"
	AuthFlowPurposeWechatPending  = "wechat_pending"
	AuthFlowPurposeStepChallenge  = "step_challenge"
	AuthFlowPurposePoWChallenge   = "auth_pow"

	identityBlindKeyVersion = 1
	identityCipherKeyVer    = 1
)

var (
	ErrMobileAlreadyBound      = errors.New("phone number is already bound to another account")
	ErrWechatAlreadyBound      = errors.New("wechat identity is already bound to another account")
	ErrPhoneIdentityNotFound   = errors.New("phone identity is not bound to this account")
	ErrPhoneNewlyBoundCooldown = errors.New("phone number must be bound for 24 hours before this action")
	ErrLastLoginMethodRemain   = errors.New("add another login method before removing this one")
	ErrInvalidPhoneNumber      = errors.New("invalid phone number")
	ErrPhoneUnbindDisabled     = errors.New("Self-service phone unbinding is disabled. You can change your phone number instead.")
	ErrIdentityCryptoNotConfig = errors.New("APIDUO_PHONE_PEPPER is required for identity storage")
)

// UserIdentity is the single source of truth for apiduo-owned login identities
// (phone, multi-AppID WeChat open platform, and future OAuth/Passport identities).
// Ownership is enforced directly by its two unique indexes; it does NOT dual-write
// upstream external_identity_claims (whose UNIQUE(provider, user_id) blocks binding
// multiple WeChat AppIDs to one account).
//
// Subject is stored as an HMAC-SHA256 blind index for exact lookup, AES-256-GCM
// ciphertext for server-side SMS delivery, and a masked string for UI display.
type UserIdentity struct {
	Id             int64     `json:"id" gorm:"primaryKey"`
	UserId         int       `json:"user_id" gorm:"not null;uniqueIndex:uk_uid_user_slot,priority:1"`
	Provider       string    `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:uk_uid_subject,priority:1;uniqueIndex:uk_uid_user_slot,priority:2"`
	Namespace      string    `json:"namespace" gorm:"type:varchar(64);not null;default:'';uniqueIndex:uk_uid_subject,priority:2;uniqueIndex:uk_uid_user_slot,priority:3"`
	SubjectHash    string    `json:"-" gorm:"type:char(64);not null;uniqueIndex:uk_uid_subject,priority:3"`
	SubjectCipher  string    `json:"-" gorm:"type:varchar(512);not null;default:''"`
	SubjectMasked  string    `json:"-" gorm:"type:varchar(64);not null;default:''"`
	KeyVersion     int       `json:"-" gorm:"not null;default:1"`
	UnionIdHash    string    `json:"-" gorm:"type:char(64);not null;default:'';index:idx_uid_union"`
	VerifiedAt     int64     `json:"verified_at" gorm:"not null;default:0"`
	LastVerifiedAt int64     `json:"last_verified_at" gorm:"not null;default:0"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (UserIdentity) TableName() string {
	return "user_identities"
}

type legacyUserAuthIdentity struct {
	Id             int64
	UserId         int
	Provider       string
	AppId          string
	Subject        string
	SubjectHash    string
	UnionId        string
	VerifiedAt     int64
	LastVerifiedAt int64
}

func (legacyUserAuthIdentity) TableName() string {
	return "user_auth_identities"
}

var apiduoIdentityJanitorOnce sync.Once

// MigrateApiduoAuthTables runs on master node only (called via EnsureCodingPlanSchema).
// It creates user_identities, registers the hard-delete cascade callback on this DB
// handle, backfills any legacy user_auth_identities rows idempotently, and starts a
// low-frequency janitor for orphan rows left by raw SQL deletes.
func MigrateApiduoAuthTables() error {
	if commonKeyCol == "" {
		initCol()
	}
	// Never AutoMigrate legacy user_auth_identities: the live table has indexed
	// varchar(32) columns and untagged struct fields would trigger MODIFY COLUMN
	// longtext -> MySQL 1170 error aborting startup. Only read it when present.
	if err := DB.AutoMigrate(&UserIdentity{}); err != nil {
		return err
	}
	EnsureUserIdentityHardDeleteHook(DB)
	if err := migrateLegacyUserIdentities(); err != nil {
		return err
	}
	_, _ = CleanupOrphanUserIdentities()
	apiduoIdentityJanitorOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(10 * time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				if common.IsMasterNode && DB != nil {
					_, _ = CleanupOrphanUserIdentities()
				}
			}
		}()
	})
	return nil
}

// EnsureUserIdentityHardDeleteHook registers the hard-delete callback on a specific
// *gorm.DB handle (also called by tests that replace model.DB).
func EnsureUserIdentityHardDeleteHook(db *gorm.DB) {
	if db != nil {
		if commonKeyCol == "" {
			initCol()
		}
		registerUserIdentityHardDeleteCleanup(db)
		registerUserUsernamePhoneGuard(db)
	}
}

var ErrUsernameCannotBePhone = errors.New("username cannot be set to a phone number")

// registerUserUsernamePhoneGuard prevents setting users.username to a mainland phone number
// (plaintext phone numbers must live only in user_identities encrypted/blind-indexed columns).
func registerUserUsernamePhoneGuard(db *gorm.DB) {
	const name = "apiduo_guard_username_phone"
	_ = db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "users" {
			return
		}
		if v, ok := tx.Statement.Dest.(*User); ok && v != nil && looksLikeMainlandPhone(v.Username) {
			_ = tx.AddError(ErrUsernameCannotBePhone)
		}
	})
	_ = db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		var candidate string
		switch dest := tx.Statement.Dest.(type) {
		case *User:
			if dest != nil {
				candidate = dest.Username
			}
		case map[string]any:
			if u, ok := dest["username"].(string); ok {
				candidate = u
			}
		}
		if candidate != "" && looksLikeMainlandPhone(candidate) {
			_ = tx.AddError(ErrUsernameCannotBePhone)
		}
	})
}

func looksLikeMainlandPhone(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "+86")
	if len(s) != 11 || s[0] != '1' {
		return false
	}
	if s[1] < '3' || s[1] > '9' {
		return false
	}
	for i := 2; i < 11; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func registerUserIdentityHardDeleteCleanup(db *gorm.DB) {
	// Runs AFTER users DELETE inside the SAME GORM transaction (so rolling back users
	// rolls back identity cleanup too). Unscoped == true distinguishes hard delete
	// (tx.Unscoped().Delete) from GORM soft delete (which updates deleted_at only).
	// GORM populates primary-key WHERE inside gorm:delete, so reading clauses here
	// also captures the exact primary keys that were just deleted.
	_ = db.Callback().Delete().After("gorm:delete").Register("apiduo:user_identity_hard_delete", func(tx *gorm.DB) {
		if tx.Statement == nil || !tx.Statement.Unscoped || tx.Statement.Schema == nil || tx.Statement.Schema.Table != "users" {
			return
		}
		if tx.Error != nil {
			return
		}
		ids := userIDsFromStatement(tx)
		if len(ids) == 0 {
			// Fallback: Dest primary key struct (covers custom WHERE like username=... without ids).
			var fallbackIDs []int
			if destIDs, ok := idsFromDest(tx.Statement.Dest); ok {
				fallbackIDs = destIDs
			}
			if len(fallbackIDs) == 0 {
				// Unconditioned or non-ID condition: clean any orphans left behind safely.
				_ = tx.Exec("DELETE FROM user_identities WHERE user_id NOT IN (SELECT id FROM users)").Error
				return
			}
			ids = fallbackIDs
		}
		_ = tx.Session(&gorm.Session{NewDB: true}).Unscoped().
			Where("user_id IN ?", ids).
			Delete(&UserIdentity{}).Error
	})
}

func idsFromDest(dest any) ([]int, bool) {
	switch v := dest.(type) {
	case *User:
		if v != nil && v.Id > 0 {
			return []int{v.Id}, true
		}
	case User:
		if v.Id > 0 {
			return []int{v.Id}, true
		}
	}
	return nil, false
}

func userIDsFromStatement(tx *gorm.DB) []int {
	var ids []int
	wc, ok := tx.Statement.Clauses["WHERE"]
	if !ok {
		return nil
	}
	where, ok := wc.Expression.(clause.Where)
	if !ok {
		return nil
	}
	for _, expr := range where.Exprs {
		collectIDsFromExpr(expr, &ids)
	}
	return ids
}

func collectIDsFromExpr(expr clause.Expression, out *[]int) {
	switch e := expr.(type) {
	case clause.Eq:
		if columnName(e.Column) != "id" {
			return
		}
		if n, ok := toInt(e.Value); ok {
			*out = append(*out, n)
		}
	case clause.IN:
		if columnName(e.Column) != "id" {
			return
		}
		for _, v := range e.Values {
			if n, ok := toInt(v); ok {
				*out = append(*out, n)
			}
		}
	case clause.AndConditions:
		for _, sub := range e.Exprs {
			collectIDsFromExpr(sub, out)
		}
	}
}

func columnName(c any) string {
	switch v := c.(type) {
	case clause.Column:
		return v.Name
	case string:
		return v
	}
	return ""
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	case uint:
		return int(n), true
	}
	return 0, false
}

func migrateLegacyUserIdentities() error {
	var rows []legacyUserAuthIdentity
	if !DB.Migrator().HasTable("user_auth_identities") {
		return nil
	}
	if err := DB.Table("user_auth_identities").Order("id asc").Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		subject := r.Subject
		namespace := ""
		switch r.Provider {
		case AuthIdentityProviderMobile:
			var err error
			subject, err = NormalizePhoneE164(r.Subject)
			if err != nil {
				return fmt.Errorf("invalid legacy mobile identity id %d", r.Id)
			}
		case AuthIdentityProviderWechatOpen:
			namespace = strings.TrimSpace(r.AppId)
			if namespace == "" {
				namespace = strings.TrimSpace(os.Getenv("WECHAT_OPEN_APP_ID"))
			}
			if namespace == "" || subject == "" {
				continue
			}
		default:
			continue
		}
		var cnt int64
		if err := DB.Unscoped().Model(&User{}).Where("id = ?", r.UserId).Count(&cnt).Error; err != nil {
			return err
		}
		if cnt == 0 {
			continue
		}
		err := DB.Transaction(func(tx *gorm.DB) error {
			row, err := buildNewUserIdentity(r.UserId, r.Provider, namespace, subject, r.UnionId)
			if err != nil {
				return err
			}
			if r.VerifiedAt > 0 {
				row.VerifiedAt = r.VerifiedAt
			}
			if r.LastVerifiedAt > 0 {
				row.LastVerifiedAt = r.LastVerifiedAt
			}
			var exists int64
			if err := tx.Model(&UserIdentity{}).
				Where("user_id = ? AND provider = ? AND namespace = ?", row.UserId, row.Provider, row.Namespace).
				Count(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				if err := tx.Create(row).Error; err != nil {
					if errors.Is(err, gorm.ErrDuplicatedKey) {
						return fmt.Errorf("legacy identity conflicts with existing owner (provider=%s)", r.Provider)
					}
					return err
				}
			}
			return tx.Where("user_id = ?", r.UserId).Where("provider IN ?", []string{"ap_mobile", "ap_wx_open"}).
				Delete(&ExternalIdentityClaim{}).Error
		})
		if err != nil {
			return err
		}
	}
	return DB.Where("provider IN ?", []string{"ap_mobile", "ap_wx_open"}).Delete(&ExternalIdentityClaim{}).Error
}

// ─────────────────────────────────────────────────────────────────────────────
// Identity cryptography: HMAC blind index (separate domain from rate limiting) + AES-256-GCM
// ─────────────────────────────────────────────────────────────────────────────

func deriveIdentitySubKey(purpose string) ([]byte, error) {
	pepper := strings.TrimSpace(os.Getenv("APIDUO_PHONE_PEPPER"))
	if pepper == "" {
		return nil, ErrIdentityCryptoNotConfig
	}
	r := hkdf.New(sha256.New, []byte(pepper), []byte("apiduo-identity-kdf-salt-v1"), []byte("apiduo-identity:"+purpose))
	out := make([]byte, 32)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// IdentitySubjectHash computes HMAC-SHA256(K_blind, version|provider|namespace|subject).
// Requires APIDUO_PHONE_PEPPER; returns empty string when unconfigured (never uses
// an unkeyed hash of a low-entropy phone number).
func IdentitySubjectHash(provider, namespace, subject string) string {
	key, err := deriveIdentitySubKey("blind-index")
	if err != nil {
		return ""
	}
	msg := fmt.Sprintf("v%d\x00%s\x00%s\x00%s", identityBlindKeyVersion, provider, namespace, subject)
	return common.GenerateHMACWithKey(key, msg)
}

func MobileSubjectHash(e164 string) string {
	return IdentitySubjectHash(AuthIdentityProviderMobile, "", e164)
}

func WechatSubjectHash(appID, openID string) string {
	return IdentitySubjectHash(AuthIdentityProviderWechatOpen, appID, openID)
}

func wechatUnionHash(appID, unionID string) string {
	if unionID == "" {
		return ""
	}
	key, err := deriveIdentitySubKey("union-index")
	if err != nil {
		return ""
	}
	return common.GenerateHMACWithKey(key, "u1\x00"+appID+"\x00"+unionID)
}

func encryptIdentitySubject(provider, namespace string, subject string) (string, error) {
	key, err := deriveIdentitySubKey("aes-gcm")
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
	aad := []byte("v1|" + provider + "|" + namespace + "|")
	sealed := gcm.Seal(nonce, nonce, []byte(subject), aad)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptIdentitySubject returns plaintext for authorized server-side operations
// (sending SMS to a bound phone). Never log or serialize the result.
func DecryptIdentitySubject(row *UserIdentity) (string, error) {
	if row == nil || row.SubjectCipher == "" {
		return "", errors.New("identity ciphertext is empty")
	}
	key, err := deriveIdentitySubKey("aes-gcm")
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(row.SubjectCipher)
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
		return "", errors.New("identity ciphertext too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	aad := []byte("v1|" + row.Provider + "|" + row.Namespace + "|")
	pt, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// EncryptAuthFlowSecret encrypts a transient secret (e.g. SMS flow phone) for auth_flows.payload.
func EncryptAuthFlowSecret(plaintext string) (string, error) {
	if strings.TrimSpace(plaintext) == "" {
		return "", nil
	}
	return encryptIdentitySecretWithAAD("flow-secret", plaintext)
}

func DecryptAuthFlowSecret(ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	return decryptIdentitySecretWithAAD("flow-secret", ciphertext)
}

func encryptIdentitySecretWithAAD(aadTag, plaintext string) (string, error) {
	key, err := deriveIdentitySubKey("aes-gcm")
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
	return base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plaintext), []byte("v1|"+aadTag+"|"))), nil
}

func decryptIdentitySecretWithAAD(aadTag, ciphertext string) (string, error) {
	key, err := deriveIdentitySubKey("aes-gcm")
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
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
		return "", errors.New("ciphertext too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, []byte("v1|"+aadTag+"|"))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func IdentityPhoneE164(row *UserIdentity) (string, error) {
	if row == nil {
		return "", ErrPhoneIdentityNotFound
	}
	pt, err := DecryptIdentitySubject(row)
	if err != nil {
		return "", err
	}
	return NormalizePhoneE164(pt)
}

func maskIdentitySubject(provider, subject string) string {
	if provider == AuthIdentityProviderMobile {
		return MaskPhoneE164(subject)
	}
	if len(subject) <= 4 {
		return "****"
	}
	return "****" + subject[len(subject)-4:]
}

func buildNewUserIdentity(userID int, provider, namespace, subject, unionID string) (*UserIdentity, error) {
	if subject == "" || userID <= 0 {
		return nil, errors.New("invalid identity subject")
	}
	cipherText, err := encryptIdentitySubject(provider, namespace, subject)
	if err != nil {
		return nil, err
	}
	h := IdentitySubjectHash(provider, namespace, subject)
	if h == "" {
		return nil, ErrIdentityCryptoNotConfig
	}
	now := time.Now().Unix()
	uh := ""
	if provider == AuthIdentityProviderWechatOpen && unionID != "" {
		uh = wechatUnionHash(namespace, unionID)
	}
	return &UserIdentity{
		UserId:         userID,
		Provider:       provider,
		Namespace:      namespace,
		SubjectHash:    h,
		SubjectCipher:  cipherText,
		SubjectMasked:  maskIdentitySubject(provider, subject),
		KeyVersion:     identityCipherKeyVer,
		UnionIdHash:    uh,
		VerifiedAt:     now,
		LastVerifiedAt: now,
	}, nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Normalization & masking
// ─────────────────────────────────────────────────────────────────────────────

func NormalizePhoneE164(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	if strings.HasPrefix(s, "+86") {
		s = s[3:]
	} else if strings.HasPrefix(s, "0086") {
		s = s[4:]
	} else if strings.HasPrefix(s, "86") && len(s) == 13 {
		s = s[2:]
	}
	if len(s) != 11 || s[0] != '1' || s[1] < '3' || s[1] > '9' {
		return "", ErrInvalidPhoneNumber
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", ErrInvalidPhoneNumber
		}
	}
	return "+86" + s, nil
}

func MaskPhoneE164(e164 string) string {
	if strings.HasPrefix(e164, "+86") && len(e164) == 14 {
		return "+86" + e164[3:6] + "****" + e164[10:]
	}
	if len(e164) >= 7 {
		return e164[:3] + "****" + e164[len(e164)-4:]
	}
	return "****"
}

// ─────────────────────────────────────────────────────────────────────────────
// Identity queries & mutations
// ─────────────────────────────────────────────────────────────────────────────

func FindUserIdentityBySubject(provider, namespace, subjectHash string) (*UserIdentity, error) {
	if subjectHash == "" {
		return nil, nil
	}
	var row UserIdentity
	q := DB.Table("user_identities AS ui").
		Select("ui.*").
		Joins("JOIN users ON users.id = ui.user_id AND users.deleted_at IS NULL").
		Where("ui.provider = ? AND ui.namespace = ? AND ui.subject_hash = ?", provider, namespace, subjectHash).
		Limit(1)
	err := q.Find(&row).Error
	if err != nil {
		return nil, err
	}
	if row.Id == 0 {
		return nil, nil
	}
	return &row, nil
}

func GetUserMobileIdentity(userID int) (*UserIdentity, error) {
	return getUserIdentitySlotTx(DB, userID, AuthIdentityProviderMobile, "")
}

func GetUserMobileIdentityWithTx(tx *gorm.DB, userID int) (*UserIdentity, error) {
	return getUserIdentitySlotTx(tx, userID, AuthIdentityProviderMobile, "")
}

func getUserIdentitySlotTx(tx *gorm.DB, userID int, provider, namespace string) (*UserIdentity, error) {
	var row UserIdentity
	err := tx.Where("user_id = ? AND provider = ? AND namespace = ?", userID, provider, namespace).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func ListUserIdentities(userID int) ([]UserIdentity, error) {
	var rows []UserIdentity
	err := DB.Where("user_id = ?", userID).Order("id asc").Find(&rows).Error
	return rows, err
}

func ListUserIdentitiesByProvider(userID int, provider string) ([]UserIdentity, error) {
	var rows []UserIdentity
	err := DB.Where("user_id = ? AND provider = ?", userID, provider).Order("id asc").Find(&rows).Error
	return rows, err
}

func FindUserIdentityByID(id int64) (*UserIdentity, error) {
	var row UserIdentity
	if err := DB.First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// PutUserIdentityWithTx inserts or updates a binding slot in user_identities ONLY
// (never writes upstream external_identity_claims). Single authority = this table's
// unique indexes (provider, namespace, subject_hash) and (user_id, provider, namespace).
func PutUserIdentityWithTx(tx *gorm.DB, userID int, provider, namespace, subject, unionID string) (*UserIdentity, error) {
	if userID <= 0 || provider == "" || subject == "" {
		return nil, errors.New("invalid identity parameters")
	}
	if provider == AuthIdentityProviderMobile {
		norm, err := NormalizePhoneE164(subject)
		if err != nil {
			return nil, err
		}
		subject = norm
		namespace = ""
	}
	existingSlot, err := getUserIdentitySlotTx(tx, userID, provider, namespace)
	if err != nil {
		return nil, err
	}
	row, err := buildNewUserIdentity(userID, provider, namespace, subject, unionID)
	if err != nil {
		return nil, err
	}
	if existingSlot != nil {
		row.VerifiedAt = time.Now().Unix()
		res := tx.Model(&UserIdentity{}).Where("id = ? AND user_id = ?", existingSlot.Id, userID).Updates(map[string]any{
			"subject_hash":     row.SubjectHash,
			"subject_cipher":   row.SubjectCipher,
			"subject_masked":   row.SubjectMasked,
			"key_version":      row.KeyVersion,
			"union_id_hash":    row.UnionIdHash,
			"verified_at":      row.VerifiedAt,
			"last_verified_at": row.LastVerifiedAt,
		})
		if res.Error != nil {
			return nil, mapIdentityUniqueErr(res.Error, provider)
		}
		row.Id = existingSlot.Id
		return row, nil
	}
	if err := tx.Create(row).Error; err != nil {
		return nil, mapIdentityUniqueErr(err, provider)
	}
	return row, nil
}

func mapIdentityUniqueErr(err error, provider string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		if provider == AuthIdentityProviderWechatOpen {
			return ErrWechatAlreadyBound
		}
		return ErrMobileAlreadyBound
	}
	return err
}

func DeleteUserIdentityByIDWithTx(tx *gorm.DB, userID int, id int64) error {
	return tx.Where("id = ? AND user_id = ?", id, userID).Delete(&UserIdentity{}).Error
}

// HasOtherLoginMethodExcluding reports whether the user retains an enabled, independent
// sign-in method after excluding identity row excludeIdentityID.
// P1 rule: WeChat alone never counts as the sole remaining method (new-device WeChat
// verification depends on phone SMS). DB errors are returned (fail-closed).
func HasOtherLoginMethodExcluding(tx *gorm.DB, userID int, excludeIdentityID int64, enabled AccountLoginMethods) (bool, error) {
	var user User
	if err := tx.Unscoped().Select("id", "password", "github_id", "discord_id", "oidc_id", "wechat_id", "telegram_id", "linux_do_id", "deleted_at").First(&user, userID).Error; err != nil {
		return false, err
	}
	if enabled.Password && user.Password != "" {
		return true, nil
	}
	if enabled.Passkey {
		var pkCount int64
		if err := tx.Model(&PasskeyCredential{}).Where("user_id = ?", userID).Count(&pkCount).Error; err != nil {
			return false, err
		}
		if pkCount > 0 {
			return true, nil
		}
	}
	if enabled.WeChat && user.WeChatId != "" {
		return true, nil
	}
	columns := map[string]string{
		"github_id": user.GitHubId, "discord_id": user.DiscordId,
		"oidc_id": user.OidcId, "linux_do_id": user.LinuxDOId, "telegram_id": user.TelegramId,
	}
	for _, col := range enabled.OAuthColumns {
		if columns[col] != "" {
			return true, nil
		}
	}
	if len(enabled.CustomProviderIDs) > 0 {
		var c int64
		if err := tx.Model(&UserOAuthBinding{}).Where("user_id = ? AND provider_id IN ?", userID, enabled.CustomProviderIDs).Count(&c).Error; err != nil {
			return false, err
		}
		if c > 0 {
			return true, nil
		}
	}

	var rows []UserIdentity
	q := tx.Where("user_id = ?", userID)
	if excludeIdentityID > 0 {
		q = q.Where("id <> ?", excludeIdentityID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return false, err
	}
	smsOn := common.GetPhoneAuthSettings().SMSEnabled || common.AuthSandboxEnabled()
	for _, r := range rows {
		if r.Provider == AuthIdentityProviderMobile && smsOn {
			return true, nil
		}
	}
	return false, nil
}

// EnabledLoginMethodsSnapshot returns enabled upstream login mechanisms without
// touching oauth package (avoids model -> oauth import cycle).
func EnabledLoginMethodsSnapshot() AccountLoginMethods {
	m := AccountLoginMethods{
		Password: common.PasswordLoginEnabled,
		Passkey:  system_setting.PasskeySettingsSnapshot().Enabled,
		WeChat:   common.WeChatAuthEnabled,
	}
	if common.GitHubOAuthEnabled {
		m.OAuthColumns = append(m.OAuthColumns, "github_id")
	}
	if common.LinuxDOOAuthEnabled {
		m.OAuthColumns = append(m.OAuthColumns, "linux_do_id")
	}
	if common.TelegramOAuthEnabled {
		m.OAuthColumns = append(m.OAuthColumns, "telegram_id")
	}
	if system_setting.GetDiscordSettings().Enabled {
		m.OAuthColumns = append(m.OAuthColumns, "discord_id")
	}
	if system_setting.GetOIDCSettings().Enabled {
		m.OAuthColumns = append(m.OAuthColumns, "oidc_id")
	}
	if enabled, err := GetEnabledCustomOAuthProviders(); err == nil {
		for _, p := range enabled {
			m.CustomProviderIDs = append(m.CustomProviderIDs, p.Id)
		}
	}
	return m
}

func generateUniqueUsernameTx(tx *gorm.DB) (string, error) {
	for range 8 {
		u := "u" + strings.ToLower(common.GetRandomString(8))
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("username = ?", u).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return u, nil
		}
	}
	return "", errors.New("failed to allocate unique username")
}

func generateUniqueAffCodeTx(tx *gorm.DB) (string, error) {
	for range 12 {
		code := common.GetRandomString(10)
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("aff_code = ?", code).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return code, nil
		}
	}
	return "", errors.New("failed to allocate unique aff code")
}

// phoneUsernameCandidates returns ordered username candidates for a phone registration:
// plain 11-digit phone first, then "p"+phone (12 chars), then opaque random aliases.
func phoneUsernameCandidates(digits string, tx *gorm.DB) []string {
	candidates := make([]string, 0, 8)
	for _, primary := range []string{digits, "p" + digits} {
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("username = ?", primary).Count(&count).Error; err == nil && count == 0 {
			candidates = append(candidates, primary)
		}
	}
	for range 8 {
		u := "u" + strings.ToLower(common.GetRandomString(8))
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("username = ?", u).Count(&count).Error; err == nil && count == 0 {
			candidates = append(candidates, u)
		}
	}
	return candidates
}

// CreatePhoneUserWithTx creates a password-less phone-anchored user without calling upstream
// InsertWithTx (which overwrites AffCode with 4 characters). Caller must run FinishInsert after commit.
// username uses the 11-digit phone number when available (fallback to p<phone> / random alias if taken);
// display_name is the masked phone number.
func CreatePhoneUserWithTx(tx *gorm.DB, phoneE164 string) (*User, error) {
	norm, err := NormalizePhoneE164(phoneE164)
	if err != nil {
		return nil, err
	}
	digits := strings.TrimPrefix(norm, "+86")
	affCode, err := generateUniqueAffCodeTx(tx)
	if err != nil {
		return nil, err
	}
	displayName := strings.TrimPrefix(MaskPhoneE164(norm), "+86")
	if len(displayName) > 20 {
		displayName = displayName[:20]
	}

	// Run each candidate insert in its own transaction scope: GORM uses a savepoint when
	// tx is already inside a transaction and rolls back only that scope on error, keeping
	// the outer transaction valid for the next candidate (MySQL / PostgreSQL / SQLite).
	candidates := phoneUsernameCandidates(digits, tx)
	var lastErr error
	for _, username := range candidates {
		user := &User{
			Username:    username,
			Password:    "",
			DisplayName: displayName,
			Role:        common.RoleCommonUser,
			Status:      common.UserStatusEnabled,
			Email:       "",
			Quota:       common.QuotaForNewUser,
			Group:       "default",
			AffCode:     affCode,
		}
		user.SetSetting(dto.UserSetting{})
		err := tx.Transaction(func(inner *gorm.DB) error {
			return inner.Create(user).Error
		})
		if err == nil {
			return user, nil
		}
		if !isDuplicateKeyError(err) {
			return nil, err
		}
		lastErr = err
		// Refresh aff_code in case the collision was on aff_code rather than username.
		if affCode, err = generateUniqueAffCodeTx(tx); err != nil {
			return nil, err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("failed to create phone user")
}

// UserHasAssets reports whether the user holds quota, an active subscription, or an enabled API token.
// Database errors are returned so risk checks never fail-open on DB faults.
func UserHasAssets(userID int) (bool, error) {
	var user User
	if err := DB.Select("id", "quota").First(&user, userID).Error; err != nil {
		return false, err
	}
	if user.Quota > 0 {
		return true, nil
	}
	var subCount int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", time.Now().Unix()).
		Count(&subCount).Error; err != nil {
		return false, err
	}
	if subCount > 0 {
		return true, nil
	}
	var tokenCount int64
	if err := DB.Model(&Token{}).
		Where("user_id = ? AND status = ?", userID, common.TokenStatusEnabled).
		Count(&tokenCount).Error; err != nil {
		return false, err
	}
	return tokenCount > 0, nil
}

func TouchMobileLastVerified(tx *gorm.DB, userID int, nowUnix int64) error {
	return tx.Model(&UserIdentity{}).
		Where("user_id = ? AND provider = ?", userID, AuthIdentityProviderMobile).
		Update("last_verified_at", nowUnix).Error
}

func TouchUserIdentityLastVerified(tx *gorm.DB, id int64, nowUnix int64) error {
	return tx.Model(&UserIdentity{}).Where("id = ?", id).Update("last_verified_at", nowUnix).Error
}

func BindOrReplaceMobileWithTx(tx *gorm.DB, userID int, phoneE164 string, allowReplace bool) error {
	existing, err := getUserIdentitySlotTx(tx, userID, AuthIdentityProviderMobile, "")
	if err != nil {
		return err
	}
	if existing != nil && !allowReplace {
		return ErrMobileAlreadyBound
	}
	if _, err := PutUserIdentityWithTx(tx, userID, AuthIdentityProviderMobile, "", phoneE164, ""); err != nil {
		return err
	}
	_, err = IncrementUserAuthVersionWithTx(tx, userID)
	return err
}

// PutAdminMobileWithTx sets or replaces a user's mobile for super admin, increments auth_version.
func PutAdminMobileWithTx(tx *gorm.DB, targetUserID int, phoneE164 string) (bool, error) {
	existing, err := getUserIdentitySlotTx(tx, targetUserID, AuthIdentityProviderMobile, "")
	if err != nil {
		return false, err
	}
	now := time.Now().Unix()
	row, err := PutUserIdentityWithTx(tx, targetUserID, AuthIdentityProviderMobile, "", phoneE164, "")
	if err != nil {
		return false, err
	}
	if err := tx.Model(&UserIdentity{}).Where("id = ?", row.Id).Updates(map[string]any{
		"verified_at": now, "last_verified_at": now,
	}).Error; err != nil {
		return false, err
	}
	if _, err := IncrementUserAuthVersionWithTx(tx, targetUserID); err != nil {
		return false, err
	}
	return existing != nil, nil
}

func FindUserByMobileExact(phoneE164 string) (*UserIdentity, error) {
	norm, err := NormalizePhoneE164(trimDigitsOnly(phoneE164))
	if err != nil {
		return nil, err
	}
	return FindUserIdentityBySubject(AuthIdentityProviderMobile, "", MobileSubjectHash(norm))
}

func trimDigitsOnly(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

// CleanupOrphanUserIdentities removes identity rows whose users no longer exist at all
// (Unscoped), plus legacy ap_mobile/ap_wx_open claim leftovers.
// Bounded keyset batches (1,000 rows per batch, max 10s per run) and a 24h age guard so the
// janitor never does full-table `NOT IN` scans and never races brand-new registrations.
func CleanupOrphanUserIdentities() (int64, error) {
	cutoff := time.Now().Add(-24 * time.Hour)
	deadline := time.Now().Add(10 * time.Second)
	var lastID int64
	var totalDeleted int64
	for batch := 0; batch < 200; batch++ {
		type candidate struct {
			Id     int64
			UserId int
		}
		var rows []candidate
		if err := DB.Model(&UserIdentity{}).Select("id, user_id").
			Where("id > ? AND created_at < ?", lastID, cutoff).
			Order("id ASC").Limit(1000).Scan(&rows).Error; err != nil {
			return totalDeleted, err
		}
		if len(rows) == 0 {
			break
		}
		userIDs := make([]int, 0, len(rows))
		for _, r := range rows {
			userIDs = append(userIDs, r.UserId)
		}
		var existing []int
		if err := DB.Model(&User{}).Where("id IN ?", userIDs).Pluck("id", &existing).Error; err != nil {
			return totalDeleted, err
		}
		existsSet := make(map[int]bool, len(existing))
		for _, id := range existing {
			existsSet[id] = true
		}
		orphanPKs := make([]int64, 0)
		for _, r := range rows {
			if !existsSet[r.UserId] {
				orphanPKs = append(orphanPKs, r.Id)
			}
		}
		if len(orphanPKs) > 0 {
			res := DB.Where("id IN ?", orphanPKs).Delete(&UserIdentity{})
			if res.Error != nil {
				return totalDeleted, res.Error
			}
			totalDeleted += res.RowsAffected
		}
		lastID = rows[len(rows)-1].Id
		if len(rows) < 1000 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Legacy external_identity_claims leftovers (batched keyset so table growth never causes full scans).
	legacyCutoff := cutoff
	var lastClaimID int64
	for batch := 0; batch < 20; batch++ {
		var ids []int64
		if err := DB.Model(&ExternalIdentityClaim{}).
			Where("id > ? AND created_at < ? AND provider IN ?", lastClaimID, legacyCutoff, []string{"ap_mobile", "ap_wx_open"}).
			Order("id ASC").Limit(1000).Pluck("id", &ids).Error; err != nil {
			break
		}
		if len(ids) == 0 {
			break
		}
		if err := DB.Where("id IN ?", ids).Delete(&ExternalIdentityClaim{}).Error; err != nil {
			break
		}
		lastClaimID = ids[len(ids)-1]
		if len(ids) < 1000 || time.Now().After(deadline) {
			break
		}
	}
	return totalDeleted, nil
}

// FindUserIDByMobileKeyword resolves an admin keyword to a user ID iff it is a valid phone bound to an account.
func FindUserIDByMobileKeyword(keyword string) (int, bool, error) {
	norm, err := NormalizePhoneE164(keyword)
	if err != nil {
		return 0, false, nil
	}
	idn, err := FindUserIdentityBySubject(AuthIdentityProviderMobile, "", MobileSubjectHash(norm))
	if err != nil {
		return 0, true, err
	}
	if idn == nil {
		return 0, true, nil
	}
	return idn.UserId, true, nil
}

// HasMobileOrWechatIdentity reports whether the user already bound a mobile phone or WeChat
// identity. DB errors are returned so callers can fail closed when enforcing password retirement.
func HasMobileOrWechatIdentity(userID int) (bool, error) {
	return hasMobileOrWechatIdentityWithDB(DB, userID)
}

func hasMobileOrWechatIdentityWithDB(db *gorm.DB, userID int) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	var cnt int64
	err := db.Model(&UserIdentity{}).
		Where("user_id = ? AND provider IN ?", userID, []string{AuthIdentityProviderMobile, AuthIdentityProviderWechatOpen}).
		Limit(1).Count(&cnt).Error
	return cnt > 0, err
}

// BatchMobileMaskedByUserIDs resolves user_id -> masked phone (+86XXX****XXXX) in one index query.
// Used to enrich log list pages without storing plaintext phones in logs.
func BatchMobileMaskedByUserIDs(userIDs []int) (map[int]string, error) {
	out := make(map[int]string, len(userIDs))
	if len(userIDs) == 0 || DB == nil {
		return out, nil
	}
	uniq := make(map[int]struct{}, len(userIDs))
	clean := make([]int, 0, len(userIDs))
	for _, id := range userIDs {
		if id > 0 {
			if _, ok := uniq[id]; !ok {
				uniq[id] = struct{}{}
				clean = append(clean, id)
			}
		}
	}
	if len(clean) == 0 {
		return out, nil
	}
	var rows []struct {
		UserID        int    `gorm:"column:user_id"`
		SubjectMasked string `gorm:"column:subject_masked"`
	}
	if err := DB.Model(&UserIdentity{}).
		Select("user_id, subject_masked").
		Where("provider = ? AND user_id IN ?", AuthIdentityProviderMobile, clean).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.SubjectMasked != "" {
			out[r.UserID] = r.SubjectMasked
		}
	}
	return out, nil
}

// TouchDefaultDisplayNameIfGeneric updates display_name to the masked phone ONLY when the
// user still has an auto-generated generic name (empty or "User XXXX"), never clobbering a
// user-chosen nickname. Called when an account first binds a phone number.
func TouchDefaultDisplayNameIfGeneric(userID int, phoneE164 string) {
	if userID <= 0 || phoneE164 == "" {
		return
	}
	maskedShort := strings.TrimPrefix(MaskPhoneE164(phoneE164), "+86")
	if len(maskedShort) > 20 {
		maskedShort = maskedShort[:20]
	}
	DB.Model(&User{}).
		Where("id = ? AND (display_name = '' OR display_name LIKE 'User %')", userID).
		Update("display_name", maskedShort)
	// Invalidate user cache entry so UI sees updated display_name quickly.
	_ = invalidateUserCache(userID)
}

var ErrPasswordLoginMigrated = errors.New("Password sign-in is retired for this account; sign in with your phone number or WeChat")

// CheckPasswordLoginAllowed enforces legacy password retirement ONLY after password
// verification has already succeeded (never called pre-auth, so account enumeration is impossible).
// Allowed when legacy unbound-only switch is off, or the account has neither a mobile nor a WeChat identity yet.
func CheckPasswordLoginAllowed(userID int) error {
	_, unboundOnly := common.GetPhoneAuthMigrationFlags()
	if !unboundOnly {
		return nil
	}
	bound, err := HasMobileOrWechatIdentity(userID)
	if err != nil {
		// Fail closed on DB error (do not allow password bypass during DB trouble).
		return err
	}
	if bound {
		return ErrPasswordLoginMigrated
	}
	return nil
}
