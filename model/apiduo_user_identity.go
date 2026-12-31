package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AuthIdentityProviderMobile     = "mobile"
	AuthIdentityProviderWechatOpen = "wechat_open"

	externalClaimProviderMobile     = "ap_mobile"
	externalClaimProviderWechatOpen = "ap_wx_open"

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
)

var (
	ErrMobileAlreadyBound      = errors.New("phone number is already bound to another account")
	ErrWechatAlreadyBound      = errors.New("wechat identity is already bound to another account")
	ErrPhoneIdentityNotFound   = errors.New("phone identity is not bound to this account")
	ErrPhoneNewlyBoundCooldown = errors.New("phone number must be bound for 24 hours before this action")
	ErrLastLoginMethodRemain   = errors.New("add another login method before removing this one")
	ErrInvalidPhoneNumber      = errors.New("invalid phone number")
)

// UserAuthIdentity stores display/verification metadata for phone and WeChat identities.
// Single-owner uniqueness is enforced in external_identity_claims via ClaimExternalIdentityWithTx,
// which upstream HardDelete releases automatically.
type UserAuthIdentity struct {
	Id             int64     `json:"id" gorm:"primaryKey"`
	UserId         int       `json:"user_id" gorm:"not null;uniqueIndex:idx_uai_user_provider,priority:1"`
	Provider       string    `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:idx_uai_user_provider,priority:2;uniqueIndex:uk_uai_provider_subject,priority:1"`
	AppId          string    `json:"app_id" gorm:"type:varchar(32);not null;default:''"`
	Subject        string    `json:"-" gorm:"type:varchar(128);not null"`
	SubjectHash    string    `json:"-" gorm:"type:char(64);not null;uniqueIndex:uk_uai_provider_subject,priority:2"`
	UnionId        string    `json:"-" gorm:"type:varchar(64);not null;default:''"`
	VerifiedAt     int64     `json:"verified_at" gorm:"not null;default:0"`
	LastVerifiedAt int64     `json:"last_verified_at" gorm:"not null;default:0"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (UserAuthIdentity) TableName() string {
	return "user_auth_identities"
}

// MigrateApiduoAuthTables runs on master node only (called from migrateDB).
func MigrateApiduoAuthTables() error {
	return DB.AutoMigrate(&UserAuthIdentity{})
}

// NormalizePhoneE164 normalizes a mainland China mobile number to +86E164 form.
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

// MaskPhoneE164 renders +86138****8000 for safe display and audit logs.
func MaskPhoneE164(e164 string) string {
	if strings.HasPrefix(e164, "+86") && len(e164) == 14 {
		return "+86" + e164[3:6] + "****" + e164[10:]
	}
	if len(e164) >= 7 {
		return e164[:3] + "****" + e164[len(e164)-4:]
	}
	return "****"
}

func MobileSubjectHash(e164 string) string {
	sum := sha256.Sum256([]byte("mobile-subject-v1:" + e164))
	return hex.EncodeToString(sum[:])
}

func WechatSubjectHash(appID, openID string) string {
	sum := sha256.Sum256([]byte("wxopen-subject-v1:" + appID + ":" + openID))
	return hex.EncodeToString(sum[:])
}

func externalClaimProviderForIdentity(provider string) string {
	if provider == AuthIdentityProviderMobile {
		return externalClaimProviderMobile
	}
	return externalClaimProviderWechatOpen
}

// AuthFlowConsumeSpec identifies a flow token and its SQL match conditions.
type AuthFlowConsumeSpec struct {
	Token string
	Match AuthFlowMatch
}

// ConsumeAuthFlowRowsWithTx atomically marks flows consumed in ascending token_hash order
// inside the caller's transaction, without calling Redis or external services.
func ConsumeAuthFlowRowsWithTx(tx *gorm.DB, specs []AuthFlowConsumeSpec) error {
	type item struct {
		hash  string
		match AuthFlowMatch
	}
	items := make([]item, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		if strings.TrimSpace(s.Token) == "" || strings.TrimSpace(s.Match.Purpose) == "" {
			return ErrAuthFlowInvalid
		}
		h := authFlowTokenHash(s.Token)
		if seen[h] {
			return ErrAuthFlowInvalid
		}
		seen[h] = true
		items = append(items, item{hash: h, match: s.Match})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].hash < items[j].hash })
	now := time.Now()
	for _, it := range items {
		q := tx.Model(&AuthFlow{}).
			Where("token_hash = ? AND purpose = ?", it.hash, it.match.Purpose).
			Where("consumed_at IS NULL AND expires_at > ?", now)
		if it.match.Provider != "" {
			q = q.Where("provider = ?", it.match.Provider)
		}
		if it.match.Intent != "" {
			q = q.Where("intent = ?", it.match.Intent)
		}
		if it.match.UserId != 0 {
			q = q.Where("user_id = ?", it.match.UserId)
		}
		if it.match.SessionId != "" {
			q = q.Where("session_id = ?", it.match.SessionId)
		}
		res := q.Update("consumed_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAuthFlowInvalid
		}
	}
	return nil
}

// UpdateAuthFlowCASWithTx atomically updates payload and optionally expires_at / user_id
// when the existing payload still matches expectedPayload.
func UpdateAuthFlowCASWithTx(tx *gorm.DB, token string, match AuthFlowMatch, expectedPayload, newPayload string, newExpiresAt *time.Time, newUserID *int) (bool, error) {
	if token == "" || newPayload == expectedPayload && newExpiresAt == nil && newUserID == nil {
		return false, ErrAuthFlowInvalid
	}
	updates := map[string]any{"payload": newPayload}
	if newExpiresAt != nil {
		updates["expires_at"] = *newExpiresAt
	}
	if newUserID != nil {
		updates["user_id"] = *newUserID
	}
	q := applyAuthFlowMatch(tx.Model(&AuthFlow{}), token, match).
		Where("consumed_at IS NULL AND expires_at > ? AND payload = ?", time.Now(), expectedPayload)
	res := q.Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// MarkAuthFlowConsumedBestEffort invalidates a local flow after an irreversible upstream step
// (such as PNVS PASS) when the follow-up DB transaction rolls back.
func MarkAuthFlowConsumedBestEffort(token, purpose string) {
	if token == "" || purpose == "" {
		return
	}
	now := time.Now()
	DB.Model(&AuthFlow{}).Where("token_hash = ? AND purpose = ? AND consumed_at IS NULL", authFlowTokenHash(token), purpose).
		Update("consumed_at", now)
}

// RecoverUserAuthFence clears pending Redis auth_version fences left behind by a rolled-back
// transaction. It delegates to upstream publishCommittedUserAuthVersion (same package) so only
// fences <= the durable committed auth_version are removed, never newer concurrent fences.
func RecoverUserAuthFence(userId int) {
	if userId <= 0 || !common.RedisEnabled || common.RDB == nil {
		return
	}
	// 1. Read durable committed auth_version straight from DB (outside any transaction).
	var ver int64
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		_ = DB.Unscoped().Model(&User{}).Where("id = ?", userId).Pluck("auth_version", &ver).Error
	} else {
		// Shared row lock waits for any concurrent uncommitted IncrementUserAuthVersionWithTx
		// transaction to commit or roll back before we read auth_version, eliminating the race
		// of clearing another in-flight transaction's fence.
		_ = DB.Unscoped().Clauses(clause.Locking{Strength: "SHARE"}).Model(&User{}).
			Where("id = ?", userId).Select("auth_version").Row().Scan(&ver)
	}
	if ver <= 0 {
		return
	}
	// 2. Lua script atomically deletes ONLY a pending fence whose value is strictly greater than
	//    the durable committed auth_version we just read from DB AND whose Redis committed floor is
	//    still <= that durable value. This never touches a fence that belongs to a concurrently
	//    committed higher version (because DB would then already reflect >= that version).
	const rollbackFenceScript = `
local committedFloor = tonumber(redis.call('GET', KEYS[2]) or '0')
if committedFloor > tonumber(ARGV[1]) then
  return 0
end
local pending = tonumber(redis.call('GET', KEYS[1]) or '0')
if pending > tonumber(ARGV[1]) then
  redis.call('DEL', KEYS[1])
  return 1
end
return 0`
	_ = common.RDB.Eval(context.Background(), rollbackFenceScript,
		[]string{getUserAuthFenceKey(userId), getUserAuthVersionKey(userId)}, ver,
	).Err()
	_ = PublishUserAuthCache(userId)
}

// RunAuthTxWithFenceRecovery wraps a transaction that may bump user auth_version and repairs
// Redis pending fences on rollback.
func RunAuthTxWithFenceRecovery(userId int, fn func(tx *gorm.DB) error) error {
	err := DB.Transaction(fn)
	if err != nil {
		RecoverUserAuthFence(userId)
	}
	return err
}

// FindUserAuthIdentityBySubject looks up an active identity joined with a non-deleted user.
func FindUserAuthIdentityBySubject(provider, subjectHash, appID string) (*UserAuthIdentity, error) {
	var rows []UserAuthIdentity
	q := DB.Table("user_auth_identities AS uai").
		Select("uai.*").
		Joins("JOIN users ON users.id = uai.user_id AND users.deleted_at IS NULL").
		Where("uai.provider = ? AND uai.subject_hash = ?", provider, subjectHash).
		Limit(2)
	if appID != "" {
		q = q.Where("uai.app_id = ?", appID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

func GetUserAuthIdentityByUser(userID int, provider string) (*UserAuthIdentity, error) {
	return getUserAuthIdentityByUserTx(DB, userID, provider)
}

func getUserAuthIdentityByUserTx(tx *gorm.DB, userID int, provider string) (*UserAuthIdentity, error) {
	var row UserAuthIdentity
	err := tx.Where("user_id = ? AND provider = ?", userID, provider).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func ListUserAuthIdentities(userID int) ([]UserAuthIdentity, error) {
	var rows []UserAuthIdentity
	err := DB.Where("user_id = ?", userID).Order("id asc").Find(&rows).Error
	return rows, err
}

// HasActiveExternalClaim verifies the upstream claim row matches ownership.
func HasActiveExternalClaim(tx *gorm.DB, provider, subjectHash string, userID int) (bool, error) {
	var count int64
	err := tx.Model(&ExternalIdentityClaim{}).
		Where("provider = ? AND subject = ? AND user_id = ?", provider, subjectHash, userID).
		Count(&count).Error
	return count > 0, err
}

// UserHasAnyExternalClaim checks whether external_identity_claims holds a row for the identity,
// protecting against rebinding a claim that points to a soft-deleted user.
func GetExternalClaimOwner(provider, subjectHash string) (int, error) {
	var claim ExternalIdentityClaim
	err := DB.Where("provider = ? AND subject = ?", provider, subjectHash).First(&claim).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return claim.UserId, nil
}

// PutUserAuthIdentityWithTx inserts a new identity row and claims external_identity_claims
// in the same transaction.
func PutUserAuthIdentityWithTx(tx *gorm.DB, row *UserAuthIdentity) error {
	if row.UserId <= 0 || row.SubjectHash == "" {
		return errors.New("invalid identity row")
	}
	claimProvider := externalClaimProviderForIdentity(row.Provider)
	if err := ClaimExternalIdentityWithTx(tx, claimProvider, row.SubjectHash, row.UserId); err != nil {
		if errors.Is(err, ErrExternalIdentityAlreadyClaimed) {
			if row.Provider == AuthIdentityProviderMobile {
				return ErrMobileAlreadyBound
			}
			return ErrWechatAlreadyBound
		}
		return err
	}
	now := time.Now()
	if row.VerifiedAt == 0 {
		row.VerifiedAt = now.Unix()
	}
	if row.LastVerifiedAt == 0 {
		row.LastVerifiedAt = row.VerifiedAt
	}
	if err := tx.Create(row).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(err.Error(), "1062") || strings.Contains(err.Error(), "23505") {
			if row.Provider == AuthIdentityProviderMobile {
				return ErrMobileAlreadyBound
			}
			return ErrWechatAlreadyBound
		}
		return err
	}
	return nil
}

func DeleteUserAuthIdentityWithTx(tx *gorm.DB, userID int, provider string) error {
	claimProvider := externalClaimProviderForIdentity(provider)
	if err := tx.Where("user_id = ? AND provider = ?", userID, provider).Delete(&UserAuthIdentity{}).Error; err != nil {
		return err
	}
	return tx.Where("user_id = ? AND provider = ?", userID, claimProvider).Delete(&ExternalIdentityClaim{}).Error
}

// HasAnyOtherLoginMethod checks if the user retains at least one way to sign in after removing
// excludeProvider. Considers password, our bound identities, and legacy OAuth identity columns.
func HasAnyOtherLoginMethod(tx *gorm.DB, userID int, excludeProvider string) (bool, error) {
	var user User
	if err := tx.Select("id", "password", "github_id", "discord_id", "oidc_id", "wechat_id", "telegram_id", "linux_do_id").First(&user, userID).Error; err != nil {
		return false, err
	}
	if user.Password != "" && common.PasswordLoginEnabled {
		return true, nil
	}
	var pkCount int64
	if err := tx.Model(&PasskeyCredential{}).Where("user_id = ?", userID).Count(&pkCount).Error; err == nil && pkCount > 0 {
		return true, nil
	}
	if excludeProvider != AuthIdentityProviderMobile {
		var c int64
		if err := tx.Model(&UserAuthIdentity{}).Where("user_id = ? AND provider = ?", userID, AuthIdentityProviderMobile).Count(&c).Error; err != nil {
			return false, err
		}
		if c > 0 {
			return true, nil
		}
	}
	if excludeProvider != AuthIdentityProviderWechatOpen {
		var c int64
		if err := tx.Model(&UserAuthIdentity{}).Where("user_id = ? AND provider = ?", userID, AuthIdentityProviderWechatOpen).Count(&c).Error; err != nil {
			return false, err
		}
		if c > 0 {
			return true, nil
		}
	}
	// Legacy OAuth bindings on user_oauth_bindings (custom providers).
	var bindingCount int64
	if err := tx.Table("user_oauth_bindings").Where("user_id = ?", userID).Count(&bindingCount).Error; err == nil && bindingCount > 0 {
		return true, nil
	}
	if user.GitHubId != "" || user.OidcId != "" || user.LinuxDOId != "" || user.DiscordId != "" || user.TelegramId != "" || user.WeChatId != "" {
		return true, nil
	}
	return false, nil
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

// CreatePhoneUserWithTx creates a password-less phone-anchored user without calling upstream
// InsertWithTx (which overwrites AffCode with 4 characters). Caller must run FinishInsert after commit.
func CreatePhoneUserWithTx(tx *gorm.DB, phoneE164 string) (*User, error) {
	username, err := generateUniqueUsernameTx(tx)
	if err != nil {
		return nil, err
	}
	affCode, err := generateUniqueAffCodeTx(tx)
	if err != nil {
		return nil, err
	}
	phoneMaskedTail := phoneE164
	if len(phoneE164) >= 4 {
		phoneMaskedTail = phoneE164[len(phoneE164)-4:]
	}
	displayName := "User " + phoneMaskedTail
	if len(displayName) > 20 {
		displayName = displayName[:20]
	}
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
	if err := tx.Create(user).Error; err != nil {
		return nil, err
	}
	return user, nil
}

// UserHasAssets reports whether the user holds quota, an active subscription, or an enabled API token.
// Used by the 90-day dormant-account protection gate.
func UserHasAssets(userID int) bool {
	var user User
	if err := DB.Select("id", "quota").First(&user, userID).Error; err != nil {
		return false
	}
	if user.Quota > 0 {
		return true
	}
	var subCount int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", time.Now().Unix()).
		Count(&subCount).Error; err == nil && subCount > 0 {
		return true
	}
	var tokenCount int64
	if err := DB.Model(&Token{}).
		Where("user_id = ? AND status = ?", userID, common.TokenStatusEnabled).
		Count(&tokenCount).Error; err == nil && tokenCount > 0 {
		return true
	}
	return false
}

// TouchMobileLastVerified updates LastVerifiedAt on the user's phone identity inside tx.
func TouchMobileLastVerified(tx *gorm.DB, userID int, nowUnix int64) error {
	return tx.Model(&UserAuthIdentity{}).
		Where("user_id = ? AND provider = ?", userID, AuthIdentityProviderMobile).
		Update("last_verified_at", nowUnix).Error
}

func TouchIdentityLastVerified(tx *gorm.DB, userID int, provider string, nowUnix int64) error {
	return tx.Model(&UserAuthIdentity{}).
		Where("user_id = ? AND provider = ?", userID, provider).
		Update("last_verified_at", nowUnix).Error
}

// CleanupOrphanUserAuthIdentities removes rows whose users no longer exist at all (Unscoped).
func CleanupOrphanUserAuthIdentities() (int64, error) {
	res := DB.Exec("DELETE FROM user_auth_identities WHERE user_id NOT IN (SELECT id FROM users)")
	return res.RowsAffected, res.Error
}

// BindPhoneToUserWithTx replaces or creates a mobile identity and increments auth_version last.
func BindOrReplaceMobileWithTx(tx *gorm.DB, identity AuthSessionIdentity, phoneE164 string, allowReplace bool) error {
	if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
		return err
	}
	existing, err := getUserAuthIdentityByUserTx(tx, identity.UserID, AuthIdentityProviderMobile)
	if err != nil {
		return err
	}
	hash := MobileSubjectHash(phoneE164)
	if existing != nil && !allowReplace {
		return ErrMobileAlreadyBound
	}
	if existing != nil {
		// Remove old claim then claim new one inside the same transaction.
		if err := tx.Where("user_id = ? AND provider = ?", identity.UserID, externalClaimProviderMobile).
			Delete(&ExternalIdentityClaim{}).Error; err != nil {
			return err
		}
		if err := ClaimExternalIdentityWithTx(tx, externalClaimProviderMobile, hash, identity.UserID); err != nil {
			if errors.Is(err, ErrExternalIdentityAlreadyClaimed) {
				return ErrMobileAlreadyBound
			}
			return err
		}
		now := time.Now().Unix()
		if err := tx.Model(&UserAuthIdentity{}).Where("id = ?", existing.Id).Updates(map[string]any{
			"subject":          phoneE164,
			"subject_hash":     hash,
			"verified_at":      now,
			"last_verified_at": now,
		}).Error; err != nil {
			return fmt.Errorf("update mobile identity: %w", err)
		}
	} else {
		row := &UserAuthIdentity{
			UserId:      identity.UserID,
			Provider:    AuthIdentityProviderMobile,
			Subject:     phoneE164,
			SubjectHash: hash,
		}
		if err := PutUserAuthIdentityWithTx(tx, row); err != nil {
			return err
		}
	}
	_, err = IncrementUserAuthVersionWithTx(tx, identity.UserID)
	return err
}

// AuthFlowTokenHashForToken exposes the HMAC token hash for internal session-scoped listing.
func AuthFlowTokenHashForToken(token string) string {
	return authFlowTokenHash(token)
}

// ListActiveSessionFlows returns unconsumed, unexpired flows for a user+session+purpose.
func ListActiveSessionFlows(userID int, sessionID, purpose string) ([]AuthFlow, error) {
	var rows []AuthFlow
	err := DB.Where("user_id = ? AND session_id = ? AND purpose = ? AND consumed_at IS NULL AND expires_at > ?",
		userID, sessionID, purpose, time.Now()).Order("id desc").Limit(32).Find(&rows).Error
	return rows, err
}

// LockUserForUpdateTx locks the users row FOR UPDATE in the caller's transaction.
func LockUserForUpdateTx(tx *gorm.DB, userID int) (*User, error) {
	var user User
	if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// CreateAuthFlowWithTx creates an auth_flow row inside the caller's transaction.
func CreateAuthFlowWithTx(tx *gorm.DB, input AuthFlowCreate) (string, *AuthFlow, error) {
	return createAuthFlowWithTx(tx, input)
}

// RevokeAllSessionsAfterCommit revokes all user sessions with the given reason.
func RevokeAllSessionsAfterCommit(userID int, reason string) {
	_, _ = RevokeAllUserSessions(userID, reason)
}

func UpdateAuthFlowPayloadSimple(token string, match AuthFlowMatch, expected, next string) bool {
	ok, _ := UpdateAuthFlowPayload(token, match, expected, next)
	return ok
}

// GetAuthFlowWithTx reads a flow using the caller's transaction handle (never spawns a separate DB connection).
func GetAuthFlowWithTx(tx *gorm.DB, token string, match AuthFlowMatch) (*AuthFlow, error) {
	if token == "" || match.Purpose == "" {
		return nil, ErrAuthFlowInvalid
	}
	var flow AuthFlow
	if err := applyAuthFlowMatch(tx, token, match).First(&flow).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAuthFlowInvalid
		}
		return nil, err
	}
	if flow.ConsumedAt != nil || !flow.ExpiresAt.After(time.Now()) {
		return nil, ErrAuthFlowInvalid
	}
	return &flow, nil
}
