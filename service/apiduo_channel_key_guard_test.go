package service

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelKeyGuardTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedisEnabled })

	localChannelKeyMu.Lock()
	localChannelKeyReservations = make(map[int]map[string]localChannelKeyReservation)
	localChannelKeyMu.Unlock()

	t.Setenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC", "300")
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "5")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "8")
	t.Setenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED", "true")
}

func newGuardTestGinContext() *gin.Context {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/channel/1/key", nil)
	c.Set("id", 101)
	return c
}

func TestChannelKeyGuardQuotaDistinctAndTotalLimits(t *testing.T) {
	setupChannelKeyGuardTest(t)

	// Pure read-only peek must not leave reservations behind
	for i := 0; i < 20; i++ {
		require.NoError(t, PeekChannelKeyViewQuota(101, 1))
	}

	// First 5 distinct channels acquire and keep slots -> 5 total, 5 distinct
	for ch := 1; ch <= 5; ch++ {
		c := newGuardTestGinContext()
		code, _ := CheckChannelKeyViewQuotaPrecheck(c, 101, ch)
		require.Empty(t, code)
		FinalizeChannelKeyViewQuota(c, true)
	}

	// 6th distinct channel rejected even though total calls (5) < call limit (8)
	err := PeekChannelKeyViewQuota(101, 6)
	require.ErrorIs(t, err, ErrChannelKeyViewQuotaExceeded)
	c6 := newGuardTestGinContext()
	code, msg := CheckChannelKeyViewQuotaPrecheck(c6, 101, 6)
	assert.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", code)
	assert.Contains(t, msg, "later")
	assert.Empty(t, c6.GetString(channelKeyReservationContextKey), "rejected reservation must not set handle")

	// Repeatedly fetching an already-counted channel is allowed up to total call limit (8)
	for i := 0; i < 3; i++ {
		c := newGuardTestGinContext()
		code, _ := CheckChannelKeyViewQuotaPrecheck(c, 101, 1)
		require.Empty(t, code)
		FinalizeChannelKeyViewQuota(c, true)
	}
	c9 := newGuardTestGinContext()
	code9, _ := CheckChannelKeyViewQuotaPrecheck(c9, 101, 1)
	assert.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", code9, "9th total call must be rejected even for existing channel")

	// Different user has independent quota
	cOther := newGuardTestGinContext()
	codeOther, _ := CheckChannelKeyViewQuotaPrecheck(cOther, 102, 6)
	assert.Empty(t, codeOther)
	FinalizeChannelKeyViewQuota(cOther, false)
}

func TestChannelKeyGuardQuotaConcurrentAtomicity(t *testing.T) {
	// Exercise BOTH in-memory and real Redis (when available) under 120 goroutines
	for _, mode := range []string{"local", "redis"} {
		t.Run(mode, func(t *testing.T) {
			setupChannelKeyGuardTest(t)
			if mode == "redis" {
				mr := miniredis.RunT(t)
				prevRDB := common.RDB
				common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
				common.RedisEnabled = true
				t.Cleanup(func() { common.RDB = prevRDB })
			}
			t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "40")
			t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "40")

			var wg sync.WaitGroup
			var mu sync.Mutex
			committed := 0
			
			for i := 0; i < 120; i++ {
				wg.Add(1)
				go func(ch int) {
					defer wg.Done()
					c := newGuardTestGinContext()
					code, _ := CheckChannelKeyViewQuotaPrecheck(c, 555, ch%40+1)
					if code == "" {
						mu.Lock()
						committed++
						mu.Unlock()
						FinalizeChannelKeyViewQuota(c, true)
					}
				}(i)
			}
			wg.Wait()
			assert.Equal(t, 40, committed, mode+" atomic quota must never exceed totalMax under concurrency")

		})
	}
}

func TestChannelKeyGuardQuotaWindowExpiry(t *testing.T) {
	setupChannelKeyGuardTest(t)
	localChannelKeyMu.Lock()
	localChannelKeyReservations = make(map[int]map[string]localChannelKeyReservation)
	localChannelKeyMu.Unlock()

	cfg := channelKeyGuardSettings()
	now := time.Now()
	allowed, _ := reserveLocalChannelKeyQuota(999, 1, cfg, now, "t1")
	assert.True(t, allowed)
	// Fill 4 more distinct
	for ch := 2; ch <= 5; ch++ {
		allowed, _ = reserveLocalChannelKeyQuota(999, ch, cfg, now, "t"+strconv.Itoa(ch))
		assert.True(t, allowed)
	}
	// 6th distinct blocked
	allowed, _ = reserveLocalChannelKeyQuota(999, 6, cfg, now, "t6")
	assert.False(t, allowed)

	// Advance past window (300s + 1s): old entries pruned
	future := now.Add(301 * time.Second)
	allowed, _ = reserveLocalChannelKeyQuota(999, 3, cfg, future, "t-new")
	assert.True(t, allowed)
	allowed, _ = reserveLocalChannelKeyQuota(999, 6, cfg, future, "t6-new")
	assert.True(t, allowed, "after window expiry distinct quota must reset")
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

func TestChannelKeyGuardRedisLuaSlidingWindow(t *testing.T) {
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
	})

	if addr := os.Getenv("TEST_REDIS_ADDR"); addr != "" {
		opt, err := redis.ParseURL(addr)
		require.NoError(t, err)
		common.RDB = redis.NewClient(opt)
	} else {
		mr := miniredis.RunT(t)
		common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	}
	common.RedisEnabled = true
	defer common.RDB.Close()
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "3")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "5")

	uid := 982341
	ctx := t.Context()
	key := channelKeyQuotaRedisPrefix + strconv.Itoa(uid) + ":reservations"
	common.RDB.Del(ctx, key)
	t.Cleanup(func() { common.RDB.Del(context.Background(), key) })

	// 3 distinct channels succeed
	for chID := 1; chID <= 3; chID++ {
		c := newGuardTestGinContext()
		code, _ := CheckChannelKeyViewQuotaPrecheck(c, uid, chID)
		require.Empty(t, code)
		FinalizeChannelKeyViewQuota(c, true)
	}
	card, err := common.RDB.HLen(ctx, key).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 3, card, "Redis hash must store committed reservation entries")

	// 4th distinct blocked even though total (3) < totalMax (5)
	c4 := newGuardTestGinContext()
	code4, _ := CheckChannelKeyViewQuotaPrecheck(c4, uid, 4)
	require.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", code4)

	// Existing channels can fill up to total = 5
	for i := 0; i < 2; i++ {
		c := newGuardTestGinContext()
		code, _ := CheckChannelKeyViewQuotaPrecheck(c, uid, 1)
		require.Empty(t, code)
		FinalizeChannelKeyViewQuota(c, true)
	}
	cSameFull := newGuardTestGinContext()
	codeSame, _ := CheckChannelKeyViewQuotaPrecheck(cSameFull, uid, 1)
	require.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", codeSame)
}

func TestChannelKeyGuardReservationRollbackAndFailClosed(t *testing.T) {
	t.Run("business failure and panic release reservation", func(t *testing.T) {
		setupChannelKeyGuardTest(t)
		// t.Setenv limits: distinct=5, total=8
		// Simulate 20 failed attempts with real middleware defer semantics:
		for i := 0; i < 20; i++ {
			c := newGuardTestGinContext()
			code, _ := CheckChannelKeyViewQuotaPrecheck(c, 101, 1)
			require.Empty(t, code)
			// Simulate non-200 or success:false outcome
			FinalizeChannelKeyViewQuota(c, false)
		}
		// All slots returned -> can still acquire full limit of 8
		okCount := 0
		for i := 0; i < 12; i++ {
			c := newGuardTestGinContext()
			code, _ := CheckChannelKeyViewQuotaPrecheck(c, 101, 1)
			if code == "" {
				okCount++
				FinalizeChannelKeyViewQuota(c, true)
			}
		}
		assert.Equal(t, 8, okCount, "failed disclosures must not leak reservation slots")
	})

	t.Run("Redis unreachable falls back to fail-closed local window", func(t *testing.T) {
		setupChannelKeyGuardTest(t)
		prevRDB := common.RDB
		// Closed Redis client simulates network outage
		dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 50 * time.Millisecond, ReadTimeout: 50 * time.Millisecond})
		_ = dead.Close()
		common.RDB = dead
		common.RedisEnabled = true
		t.Cleanup(func() { common.RDB = prevRDB; common.RedisEnabled = false })

		okCount := 0
		for i := 0; i < 12; i++ {
			c := newGuardTestGinContext()
			code, _ := CheckChannelKeyViewQuotaPrecheck(c, 777, 1)
			if code == "" {
				okCount++
				FinalizeChannelKeyViewQuota(c, true)
			}
		}
		assert.Equal(t, 8, okCount, "when Redis is down the guard MUST fail closed to local window limits, never fail open")
	})

	t.Run("corrupted Redis hash entries do not break guard", func(t *testing.T) {
		setupChannelKeyGuardTest(t)
		mr := miniredis.RunT(t)
		prevRDB := common.RDB
		common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
		common.RedisEnabled = true
		t.Cleanup(func() { common.RDB = prevRDB })

		ctx := t.Context()
		uid := 777
		key := channelKeyQuotaRedisPrefix + strconv.Itoa(uid) + ":reservations"
		require.NoError(t, common.RDB.HSet(ctx, key, "bad1", "not-a-number:abc", "bad2", "").Err())

		c := newGuardTestGinContext()
		code, _ := CheckChannelKeyViewQuotaPrecheck(c, uid, 1)
		assert.Empty(t, code, "malformed hash values must be cleaned or ignored without blocking valid admin")
		FinalizeChannelKeyViewQuota(c, true)
	})

	t.Run("PAT session prefix skips session-IP binding but still counts quota", func(t *testing.T) {
		setupChannelKeyGuardTest(t)
		// PAT session ID format is "pat:<id>"; ValidateChannelKeySessionIP skips it explicitly
		require.NoError(t, ValidateChannelKeySessionIP(0, "pat:42", "203.0.113.99"))
		// Quota is per userID regardless of session type -> PAT cannot bypass quota
		t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "3")
		c1 := newGuardTestGinContext()
		code1, _ := CheckChannelKeyViewQuotaPrecheck(c1, 101, 1)
		require.Empty(t, code1)
		FinalizeChannelKeyViewQuota(c1, true)
		c2 := newGuardTestGinContext()
		code2, _ := CheckChannelKeyViewQuotaPrecheck(c2, 101, 1)
		require.Empty(t, code2)
		FinalizeChannelKeyViewQuota(c2, true)
		c3 := newGuardTestGinContext()
		code3, _ := CheckChannelKeyViewQuotaPrecheck(c3, 101, 1)
		require.Empty(t, code3)
		FinalizeChannelKeyViewQuota(c3, true)
		c4 := newGuardTestGinContext()
		code4, _ := CheckChannelKeyViewQuotaPrecheck(c4, 101, 1)
		require.Equal(t, "CHANNEL_KEY_QUOTA_EXCEEDED", code4)
	})
}
