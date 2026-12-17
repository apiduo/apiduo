package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanTokenLastUsedThrottle(t *testing.T) {
	truncateTables(t)

	token := &CodingPlanToken{
		UserId:             1,
		UserSubscriptionId: 1,
		Name:               "laptop",
		TokenHash:          "hash-last-used-throttle",
		TokenPrefix:        "sk-coding-test",
		Status:             CodingPlanTokenStatusActive,
		Version:            1,
		CreatedAt:          100,
		UpdatedAt:          100,
	}
	require.NoError(t, DB.Create(token).Error)

	now := int64(1000)
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, now))
	var stored CodingPlanToken
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.EqualValues(t, now, stored.LastUsedAt, "首次使用必须写入 last_used_at")
	firstUpdatedAt := stored.UpdatedAt

	// 60 秒内的请求被节流：不再写库。
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, now+30))
	stored = CodingPlanToken{}
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.EqualValues(t, now, stored.LastUsedAt, "60 秒节流窗口内不得重复写 last_used_at")
	assert.Equal(t, firstUpdatedAt, stored.UpdatedAt, "60 秒节流窗口内不得重复写 updated_at")

	// 恰好等于 now-60 的边界允许更新。
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, now+61))
	stored = CodingPlanToken{}
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.EqualValues(t, now+61, stored.LastUsedAt, "超过节流窗口必须刷新 last_used_at")

	// 时钟回拨时允许纠正明显领先的时间。
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, 5000))
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, 4000))
	stored = CodingPlanToken{}
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.EqualValues(t, 4000, stored.LastUsedAt)
	require.NoError(t, CodingPlanTokenLastUsed(token.Id, 4030))
	stored = CodingPlanToken{}
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.EqualValues(t, 4000, stored.LastUsedAt)

	// 不存在的令牌 id 是 no-op。
	require.NoError(t, CodingPlanTokenLastUsed(999999, now+1000))
}
