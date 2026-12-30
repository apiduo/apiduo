package service

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelKeyGuardTest(t *testing.T) {
	t.Helper()
	prevRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedisEnabled })

	// Clean local window state
	localChannelKeyMu.Lock()
	localChannelKeyWindows = make(map[int]*localChannelKeyWindow)
	localChannelKeyMu.Unlock()

	t.Setenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC", "300")
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "5")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "8")
	t.Setenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED", "true")
}

func TestChannelKeyGuardQuotaDistinctAndTotalLimits(t *testing.T) {
	setupChannelKeyGuardTest(t)

	// Peek must not consume quota
	for i := 0; i < 20; i++ {
		require.NoError(t, PeekChannelKeyViewQuota(101, 1))
	}

	// First 5 distinct channels allowed
	for ch := 1; ch <= 5; ch++ {
		require.NoError(t, PeekChannelKeyViewQuota(101, ch))
		CommitChannelKeyViewQuota(101, ch)
	}

	// 6th distinct channel rejected even though total calls (5) < call limit (8)
	err := PeekChannelKeyViewQuota(101, 6)
	require.ErrorIs(t, err, ErrChannelKeyViewQuotaExceeded)
	code, msg := CheckChannelKeyViewQuotaPrecheck(101, 6)
	assert.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", code)
	assert.Contains(t, msg, "later")

	// Repeatedly fetching an already-counted channel is allowed up to total call limit
	// Currently calls = 5, totalMax = 8 -> 3 more calls to channel 1 allowed
	for i := 0; i < 3; i++ {
		require.NoError(t, PeekChannelKeyViewQuota(101, 1))
		CommitChannelKeyViewQuota(101, 1)
	}
	// 9th call (total_count = 8) must be rejected even for an existing channel
	require.ErrorIs(t, PeekChannelKeyViewQuota(101, 1), ErrChannelKeyViewQuotaExceeded)

	// Different user has independent quota (cannot bypass by switching accounts)
	require.NoError(t, PeekChannelKeyViewQuota(102, 6))
}

func TestChannelKeyGuardQuotaConcurrentAtomicity(t *testing.T) {
	setupChannelKeyGuardTest(t)
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "40")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "40")

	var wg sync.WaitGroup
	var mu sync.Mutex
	committed := 0

	for i := 0; i < 120; i++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			allowed, err := evalChannelKeyQuota(555, ch%40+1, channelKeyGuardSettings(), time.Now(), true)
			if err == nil && allowed {
				mu.Lock()
				committed++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	assert.Equal(t, 40, committed, "atomic quota must never exceed totalMax under concurrency")
}

func TestChannelKeyGuardSessionIPBinding(t *testing.T) {
	setupChannelKeyGuardTest(t)
	prevRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = prevRedisEnabled }()

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sessions.db")), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	require.NoError(t, db.AutoMigrate(&model.UserSession{}))

	// Browser session created from office IP 117.88.13.61
	sess := &model.UserSession{
		SID: "sid-office-1", UserID: 1, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, LoginMethod: "password",
		IP: "117.88.13.61", ExpiresAt: time.Now().Add(time.Hour).Unix(), LastActiveAt: time.Now().Unix(),
	}
	require.NoError(t, db.Create(sess).Error)

	// Same IP -> allowed
	require.NoError(t, ValidateChannelKeySessionIP(1, "sid-office-1", "117.88.13.61"))
	// Same /24 (carrier NAT drift) -> allowed
	require.NoError(t, ValidateChannelKeySessionIP(1, "sid-office-1", "117.88.13.99"))
	// Foreign proxy / Tor exit -> rejected
	require.ErrorIs(t, ValidateChannelKeySessionIP(1, "sid-office-1", "37.114.50.18"), ErrChannelKeyViewIPChanged)
	// Different country IP -> rejected
	require.ErrorIs(t, ValidateChannelKeySessionIP(1, "sid-office-1", "204.76.203.144"), ErrChannelKeyViewIPChanged)

	// Missing/deleted session -> fail closed
	require.ErrorIs(t, ValidateChannelKeySessionIP(1, "sid-nonexistent", "37.114.50.18"), ErrChannelKeyViewIPChanged)

	// Escape hatch env switch (documented operator override) -> disabled check
	t.Setenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED", "false")
	require.NoError(t, ValidateChannelKeySessionIP(1, "sid-office-1", "37.114.50.18"))
}

func TestChannelKeyGuardQuotaWindowExpiry(t *testing.T) {
	setupChannelKeyGuardTest(t)
	t.Setenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC", "60")
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "2")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "5")

	cfg := channelKeyGuardSettings()
	now := time.Now()
	for ch := 1; ch <= 2; ch++ {
		ok, err := evalChannelKeyQuota(999, ch, cfg, now, true)
		require.NoError(t, err)
		assert.True(t, ok)
	}
	// Now full in the same window
	ok, err := evalChannelKeyQuota(999, 3, cfg, now.Add(30*time.Second), true)
	require.NoError(t, err)
	assert.False(t, ok)

	// After window slides past old entries, quota opens up again (new timestamps move in window)
	// Simulate by advancing time beyond window while still seeing fresh entries:
	ok, err = evalChannelKeyQuota(999, 3, cfg, now.Add(61*time.Second), true)
	require.NoError(t, err)
	assert.True(t, ok, "sliding window must expire entries older than windowSec")
}
