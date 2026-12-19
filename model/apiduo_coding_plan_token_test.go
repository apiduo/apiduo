package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCodingPlanTestSubscription(t *testing.T, userId int, overrides map[string]any) UserSubscription {
	t.Helper()
	sub := UserSubscription{
		UserId:                 userId,
		PlanId:                 1,
		AmountTotal:            120,
		AmountUsed:             0,
		StartTime:              common.GetTimestamp() - 60,
		EndTime:                common.GetTimestamp() + 3600,
		Status:                 "active",
		AllowWalletOverflow:    false,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       2,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(&sub).Error)
	if len(overrides) > 0 {
		require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(overrides).Error)
		require.NoError(t, DB.First(&sub, sub.Id).Error)
	}
	return sub
}

func TestGenerateCodingPlanTokenKey(t *testing.T) {
	plaintext, hash, prefix, err := GenerateCodingPlanTokenKey()
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(plaintext, "sk-coding-"))
	assert.Len(t, plaintext, len(CodingPlanTokenKeyPrefix)+codingPlanTokenRandomLength)
	assert.Equal(t, HashCodingPlanToken(plaintext), hash)
	assert.NotEqual(t, plaintext, hash)
	assert.Len(t, hash, 64)
	assert.Equal(t, plaintext[:len(CodingPlanTokenKeyPrefix)+codingPlanTokenPrefixVisibleLength], prefix)
	assert.True(t, strings.HasPrefix(prefix, "sk-coding-"))
	assert.NotContains(t, hash, plaintext)
	assert.True(t, IsCodingPlanTokenKey(plaintext))
	assert.False(t, IsCodingPlanTokenKey("sk-abc123"))

	otherPlaintext, otherHash, _, err := GenerateCodingPlanTokenKey()
	require.NoError(t, err)
	assert.NotEqual(t, plaintext, otherPlaintext)
	assert.NotEqual(t, hash, otherHash)
}

func TestCreateCodingPlanTokenLifecycle(t *testing.T) {
	truncateTables(t)
	sub := newCodingPlanTestSubscription(t, 601, nil)

	first, plaintext, err := CreateCodingPlanToken(601, 0, 0, "  Laptop  ", 0, nil)
	require.NoError(t, err)
	assert.Equal(t, "Laptop", first.Name)
	assert.Equal(t, sub.Id, first.UserSubscriptionId)
	assert.Equal(t, CodingPlanTokenStatusActive, first.Status)
	assert.Equal(t, EncodeCodingStringList([]string{"/v1/messages", "/v1/responses", "/v1/chat/completions"}), first.Protocols, "空协议列表授予网关全部编码协议")
	assert.True(t, strings.HasPrefix(plaintext, "sk-coding-"))
	assert.Equal(t, HashCodingPlanToken(plaintext), first.TokenHash, "库里只存摘要")
	assert.NotEqual(t, plaintext, first.TokenHash)
	assert.True(t, strings.HasPrefix(first.TokenPrefix, "sk-coding-"))
	assert.NotEqual(t, plaintext, first.TokenPrefix)

	var stored CodingPlanToken
	require.NoError(t, DB.First(&stored, first.Id).Error)
	assert.NotContains(t, stored.TokenHash, plaintext, "明文不得落库")

	byHash, err := GetCodingPlanTokenByHash(HashCodingPlanToken(plaintext))
	require.NoError(t, err)
	assert.Equal(t, first.Id, byHash.Id)
	_, err = GetCodingPlanTokenByHash("not-a-real-hash")
	assert.ErrorIs(t, err, ErrCodingPlanTokenNotFound)

	narrowed, _, err := CreateCodingPlanToken(601, sub.Id, 0, "CI", 0, []string{"/v1/messages", " /v1/messages "})
	require.NoError(t, err)
	assert.Equal(t, EncodeCodingStringList([]string{"/v1/messages"}), narrowed.Protocols, "协议列表规范化并去重")

	_, _, err = CreateCodingPlanToken(601, sub.Id, 0, "Third", 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token limit reached")

	// 吊销后不占用令牌上限。
	revoked, err := RevokeCodingPlanToken(601, narrowed.Id)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanTokenStatusRevoked, revoked.Status)
	assert.Greater(t, revoked.RevokedAt, int64(0))
	assert.Equal(t, 2, revoked.Version)

	again, _, err := CreateCodingPlanToken(601, sub.Id, 0, "Third", 0, nil)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanTokenStatusActive, again.Status)

	tokens, err := ListCodingPlanTokensByUser(601)
	require.NoError(t, err)
	require.Len(t, tokens, 3)
	assert.Equal(t, again.Id, tokens[0].Id, "新的在前")

	other, err := ListCodingPlanTokensByUser(602)
	require.NoError(t, err)
	assert.Empty(t, other, "只能看到自己的令牌")
}

func TestCreateCodingPlanTokenRejectsInvalidRequests(t *testing.T) {
	truncateTables(t)
	sub := newCodingPlanTestSubscription(t, 611, nil)
	now := common.GetTimestamp()

	_, _, err := CreateCodingPlanToken(611, sub.Id, 0, "   ", 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name cannot be empty")

	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, strings.Repeat("长", 65), 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "64 characters")

	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, "Past", now-10, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be in the future")

	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, "Negative", -1, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be negative")

	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, "Unknown", 0, []string{"/v1/embeddings"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported coding protocol")

	// 协议由网关决定：订阅快照里历史遗留的协议列不再限制令牌，三条网关编码协议都可用。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).
		Update("coding_protocols", EncodeCodingStringList([]string{"/v1/messages"})).Error)
	gatewayWide, _, err := CreateCodingPlanToken(611, sub.Id, 0, "Gateway", 0, []string{"/v1/responses"})
	require.NoError(t, err)
	assert.Equal(t, EncodeCodingStringList([]string{"/v1/responses"}), gatewayWide.Protocols)

	_, _, err = CreateCodingPlanToken(612, 0, 0, "NoSub", 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription not found")

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).
		Updates(map[string]any{"end_time": now - 1}).Error)
	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, "Expired", 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).
		Updates(map[string]any{"end_time": now + 3600, "coding_enabled": false}).Error)
	_, _, err = CreateCodingPlanToken(611, sub.Id, 0, "Ordinary", 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription not found")
}

func TestUpdateAndRevokeCodingPlanToken(t *testing.T) {
	truncateTables(t)
	sub := newCodingPlanTestSubscription(t, 621, map[string]any{
		"coding_protocols": EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
	})

	token, _, err := CreateCodingPlanToken(621, sub.Id, 0, "Laptop", 0, []string{"/v1/messages"})
	require.NoError(t, err)

	name := "  Workstation  "
	expires := common.GetTimestamp() + 7200
	protocols := []string{"/v1/messages", "/v1/responses"}
	suspended := CodingPlanTokenStatusSuspended
	updated, err := UpdateCodingPlanToken(621, token.Id, CodingPlanTokenPatch{
		Name: &name, ExpiresAt: &expires, Protocols: &protocols, Status: &suspended,
	})
	require.NoError(t, err)
	assert.Equal(t, "Workstation", updated.Name)
	assert.EqualValues(t, expires, updated.ExpiresAt)
	assert.Equal(t, EncodeCodingStringList(protocols), updated.Protocols)
	assert.Equal(t, CodingPlanTokenStatusSuspended, updated.Status)
	assert.Equal(t, 2, updated.Version)

	badStatus := "revoked"
	_, err = UpdateCodingPlanToken(621, token.Id, CodingPlanTokenPatch{Status: &badStatus})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unsupported Coding Plan token status")

	notAllowed := []string{"/v1/embeddings"}
	_, err = UpdateCodingPlanToken(621, token.Id, CodingPlanTokenPatch{Protocols: &notAllowed})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported coding protocol")

	empty := []string{}
	reset, err := UpdateCodingPlanToken(621, token.Id, CodingPlanTokenPatch{Protocols: &empty})
	require.NoError(t, err)
	assert.Equal(t, EncodeCodingStringList([]string{"/v1/messages", "/v1/responses", "/v1/chat/completions"}), reset.Protocols, "空列表恢复网关全部编码协议")

	_, err = UpdateCodingPlanToken(622, token.Id, CodingPlanTokenPatch{Name: &name})
	assert.ErrorIs(t, err, ErrCodingPlanTokenNotFound, "不能改别人的令牌")

	revoked, err := RevokeCodingPlanToken(621, token.Id)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanTokenStatusRevoked, revoked.Status)
	assert.Greater(t, revoked.RevokedAt, int64(0))
	firstRevokedAt := revoked.RevokedAt

	again, err := RevokeCodingPlanToken(621, token.Id)
	require.NoError(t, err)
	assert.Equal(t, firstRevokedAt, again.RevokedAt, "重复吊销幂等，保留首次吊销时间")

	_, err = UpdateCodingPlanToken(621, token.Id, CodingPlanTokenPatch{Name: &name})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has been revoked")

	_, err = RevokeCodingPlanToken(622, token.Id)
	assert.ErrorIs(t, err, ErrCodingPlanTokenNotFound)

	_, err = UpdateCodingPlanToken(621, 999999, CodingPlanTokenPatch{Name: &name})
	assert.ErrorIs(t, err, ErrCodingPlanTokenNotFound)
}

func TestEffectiveCodingPlanTokenStatus(t *testing.T) {
	now := common.GetTimestamp()
	assert.Equal(t, CodingPlanTokenStatusExpired, EffectiveCodingPlanTokenStatus(&CodingPlanToken{
		Status: CodingPlanTokenStatusActive, ExpiresAt: now - 1,
	}, now))
	assert.Equal(t, CodingPlanTokenStatusActive, EffectiveCodingPlanTokenStatus(&CodingPlanToken{
		Status: CodingPlanTokenStatusActive, ExpiresAt: 0,
	}, now))
	assert.Equal(t, CodingPlanTokenStatusActive, EffectiveCodingPlanTokenStatus(&CodingPlanToken{
		Status: CodingPlanTokenStatusActive, ExpiresAt: now + 60,
	}, now))
	assert.Equal(t, CodingPlanTokenStatusRevoked, EffectiveCodingPlanTokenStatus(&CodingPlanToken{
		Status: CodingPlanTokenStatusRevoked, ExpiresAt: now - 1,
	}, now))
}
