package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetTokenGuardState() {
	memTokenGuardMu.Lock()
	memTokenGuard = make(map[string]*memTokenGuardEntry, 32)
	memTokenGuardMu.Unlock()
}

func setupTokenGuardTestEnv(t *testing.T) (*gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	prevDB := model.DB
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret

	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}))
	model.DB = db
	model.EnsureUserIdentityHardDeleteHook(db)

	mr := miniredis.RunT(t)
	common.RedisEnabled = true
	common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.CryptoSecret = "token-guard-test-crypto-secret"

	resetTokenGuardState()

	t.Setenv("APIDUO_TOKEN_PREAUTH_SHIELD_ENABLED", "true")
	t.Setenv("APIDUO_TOKEN_FAIL_MAX_PER_IP", "5")
	t.Setenv("APIDUO_TOKEN_FAIL_WINDOW_SEC", "300")
	t.Setenv("APIDUO_TOKEN_BAN_SEC", "900")
	t.Setenv("APIDUO_TOKEN_IP_RATE_MAX_PER_MIN", "10000") // isolate ban logic from per-minute burst

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		if prevRDB != nil {
			_ = prevRDB.Close()
		}
		resetTokenGuardState()
		sqlDB, e := db.DB()
		if e == nil {
			_ = sqlDB.Close()
		}
	})
	return db, mr
}

func buildTokenAuthTestRouter(tokenHandler gin.HandlerFunc) *gin.Engine {
	router := gin.New()
	router.Use(I18n())
	router.GET("/v1/models", tokenHandler)
	router.POST("/v1/chat/completions", tokenHandler)
	// Non-token routes must never be affected by token ban:
	router.GET("/api/user/self", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return router
}

func TestP0bIngressIPFailureBanBlocksAttackButAllowsCachedNATKey(t *testing.T) {
	db, _ := setupTokenGuardTestEnv(t)

	// Seed a legitimate valid token in DB (will be cached in Redis after first lookup).
	legitKey := "legitimate-shared-nat-token-001"
	validTok := &model.Token{UserId: 77, Key: legitKey, Status: common.TokenStatusEnabled, RemainQuota: 100000}
	require.NoError(t, db.Create(validTok).Error)

	authCalls := 0
	tokenHandler := func(c *gin.Context) {
		authCalls++
		// Mirror TokenAuth stripped-key lookup:
		k := strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")), "sk-")
		tok, err := model.GetTokenByKey(k, false)
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if tok.Status != common.TokenStatusEnabled {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": []string{"ok"}})
	}

	// Minimal stub for TokenAuth logging/cache usage:
	router := gin.New()
	router.Use(I18n())
	router.GET("/v1/models", tokenHandler)

	const attackerIP = "203.0.113.66:4444"
	// 1. First 5 invalid attempts from attacker IP reach TokenAuth (401).
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer sk-guessed-invalid-key-%d", i))
		req.RemoteAddr = attackerIP
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	}
	require.Equal(t, 5, authCalls, "first 5 failures must reach TokenAuth and increment ban counter")

	// 2. 6th+ random guesses from attacker IP are rejected at ingress with 401, never reaching TokenAuth.
	before := authCalls
	for i := 0; i < 20; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer sk-random-guess-%d", i+100))
		req.RemoteAddr = attackerIP
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code, "banned IP gets uniform 401 (not 429)")
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	}
	assert.Equal(t, before, authCalls, "banned IP's subsequent invalid requests must NOT reach TokenAuth")

	// 3. NAT neighbor sharing the exact same IP with a VALID token still passes (200).
	//    Prime its positive cache once from a different IP so it is warm in Redis.
	wWarm := httptest.NewRecorder()
	rWarm := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rWarm.Header.Set("Authorization", "Bearer sk-"+legitKey)
	rWarm.RemoteAddr = "198.51.100.20:5555"
	router.ServeHTTP(wWarm, rWarm)
	require.Equal(t, http.StatusOK, wWarm.Code)

	wNat := httptest.NewRecorder()
	rNat := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rNat.Header.Set("Authorization", "Bearer sk-"+legitKey)
	rNat.RemoteAddr = attackerIP
	router.ServeHTTP(wNat, rNat)
	assert.Equal(t, http.StatusOK, wNat.Code, "valid token from same banned NAT IP must still pass")

	// 4. Non-token routes (/api/user/self) from the banned IP are NOT affected by token ban.
	router.GET("/api/user/self", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	wOther := httptest.NewRecorder()
	rOther := httptest.NewRequest(http.MethodGet, "/api/user/self", nil)
	rOther.RemoteAddr = attackerIP
	router.ServeHTTP(wOther, rOther)
	assert.Equal(t, http.StatusOK, wOther.Code)
}

func TestP0bIngressShieldDisabledByEnvSwitch(t *testing.T) {
	db, _ := setupTokenGuardTestEnv(t)
	_ = db
	t.Setenv("APIDUO_TOKEN_PREAUTH_SHIELD_ENABLED", "false")

	calls := 0
	router := buildTokenAuthTestRouter(func(c *gin.Context) {
		calls++
		c.AbortWithStatus(http.StatusUnauthorized)
	})

	for i := 0; i < 12; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer sk-bad")
		req.RemoteAddr = "203.0.113.99:1234"
		router.ServeHTTP(w, req)
	}
	assert.Equal(t, 12, calls, "when disabled via env, all requests pass through to TokenAuth")
}

func TestP0bIngressPerIPBurstLimitTriggersUnderFlood(t *testing.T) {
	_, _ = setupTokenGuardTestEnv(t)
	t.Setenv("APIDUO_TOKEN_IP_RATE_MAX_PER_MIN", "10")
	t.Setenv("APIDUO_TOKEN_FAIL_MAX_PER_IP", "1000") // isolate burst limiter

	router := buildTokenAuthTestRouter(func(c *gin.Context) {
		c.AbortWithStatus(http.StatusUnauthorized)
	})

	got429 := 0
	for i := 0; i < 25; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer sk-burst-probe")
		req.RemoteAddr = "198.51.100.88:7777"
		router.ServeHTTP(w, req)
		if w.Code == http.StatusTooManyRequests {
			got429++
		}
	}
	assert.Greater(t, got429, 0, "extreme request flood from single IP must be rate-limited with 429")
}

func TestP0dStripTurnstileQueryParamBeforeLogging(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(I18n())
	var observedQuery, contextToken string
	router.GET("/api/verification", func(c *gin.Context) {
		observedQuery = c.Request.URL.RawQuery
		v, _ := c.Get(turnstileTokenContextKey)
		contextToken, _ = v.(string)
		// Simulate downstream handler logging full request URI (like access logs):
		c.JSON(http.StatusOK, gin.H{"uri": c.Request.RequestURI})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/verification?email=a%40b.com&turnstile=super-secret-cf-token&foo=bar", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, "super-secret-cf-token", contextToken)
	assert.NotContains(t, observedQuery, "super-secret-cf-token", "turnstile token must be scrubbed from RawQuery early")
	assert.Contains(t, observedQuery, "email=a%40b.com")
	assert.Contains(t, observedQuery, "foo=bar")
	assert.NotContains(t, w.Body.String(), "super-secret-cf-token")
}

func TestP0gGlobalUnknownKeyBudgetBlocksDistributedSprayWhileValidKeysPass(t *testing.T) {
	db, mr := setupTokenGuardTestEnv(t)
	defer mr.Close()
	// Raise per-IP limits high to simulate many source IPs (distributed spray).
	t.Setenv("APIDUO_TOKEN_FAIL_MAX_PER_IP", "100000")
	t.Setenv("APIDUO_TOKEN_IP_RATE_MAX_PER_MIN", "100000")
	t.Setenv("APIDUO_UNKNOWN_TOKEN_GLOBAL_PER_SEC", "25")

	// Insert a real token and warm its cache.
	require.NoError(t, db.Create(&model.Token{
		UserId: 1, Key: "valid-hot-key-p0g", Name: "hot", Status: common.TokenStatusEnabled,
		RemainQuota: 100000, CreatedTime: common.GetTimestamp(), AccessedTime: common.GetTimestamp(),
	}).Error)
	// Warm cache via readLiveToken
	_, err := model.GetTokenByKey("valid-hot-key-p0g", false)
	require.NoError(t, err)

	tokenAuthCalled := 0
	router := gin.New()
	router.Use(SecurityIngressGuard())
	router.GET("/v1/models", func(c *gin.Context) {
		tokenAuthCalled++
		if extractCandidateToken(c) == "valid-hot-key-p0g" {
			c.JSON(http.StatusOK, gin.H{"ok": true})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid"})
	})

	// 1. 20 distinct random keys from distinct IPs -> all pass global budget (<=25) -> reach TokenAuth stub (401).
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1000", i+1)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer sk-spray-random-%d", i))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	}
	assert.Equal(t, 20, tokenAuthCalled)

	// 2. Next 100 requests with NEW random keys from NEW IPs in the same second -> blocked globally with 429 Retry-After (no DB, no TokenAuth).
	blocked := 0
	for i := 20; i < 120; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:2000", i%250+1)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer sk-spray-random-%d", i))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == http.StatusTooManyRequests {
			blocked++
			assert.NotEmpty(t, w.Header().Get("Retry-After"))
		}
	}
	assert.Greater(t, blocked, 80, "global unknown-key budget must throttle distributed proxy spray")
	assert.Equal(t, 25, tokenAuthCalled, "throttled requests must NOT reach TokenAuth / MySQL (total reaching TokenAuth capped at budget 25)")

	// 3. Valid known token from ANY IP in the same second still returns 200 (not rate-limited).
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:3000", i+1)
		req.Header.Set("Authorization", "Bearer valid-hot-key-p0g")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, "warm valid key must never be throttled by unknown-key flood")
	}
}
