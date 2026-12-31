package model

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
