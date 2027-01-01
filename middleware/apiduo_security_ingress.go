package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// P0-b authentication-stuffing shield for inference API token endpoints.
// Mounted globally via middleware.I18n() (before all router groups / TokenAuth).
//
// Why it never locks out legitimate users sharing a NAT IP:
//   - A blocked IP is refused ONLY when its candidate token is not known as a
//     currently enabled token. Known-valid tokens bypass the IP ban entirely.
//   - Only HTTP 401 credential failures (invalid key) increment the ban counter;
//     business 403/429 responses never do.
//   - Redis / cache errors fail open to an in-memory bounded limiter.
//
// Companion negative-cache for non-existent keys lives in model/apiduo_token_state.go
// (readLiveToken) and absorbs random sk- brute-force probes that do not repeat.

const securityGuardContextFlag = "apiduo_security_ingress_done"

func tokenFailWindowSec() int64 {
	return int64(common.GetEnvOrDefault("APIDUO_TOKEN_FAIL_WINDOW_SEC", 300))
}
func tokenFailMaxPerIP() int64 {
	return int64(common.GetEnvOrDefault("APIDUO_TOKEN_FAIL_MAX_PER_IP", 40))
}
func tokenBanSec() int64 {
	return int64(common.GetEnvOrDefault("APIDUO_TOKEN_BAN_SEC", 900))
}
func tokenIPRateMaxPerMin() int64 {
	return int64(common.GetEnvOrDefault("APIDUO_TOKEN_IP_RATE_MAX_PER_MIN", 1200))
}

func tokenPreAuthShieldEnabled() bool {
	return common.GetEnvOrDefaultBool("APIDUO_TOKEN_PREAUTH_SHIELD_ENABLED", true)
}

// isTokenProtectedPath matches routes guarded by TokenAuth / TokenAuthReadOnly.
// Dashboard /api/user/* login & session routes are deliberately excluded so web
// console sessions and login rate limiters are unaffected.
func isTokenProtectedPath(path string) bool {
	if path == "/v1" || strings.HasPrefix(path, "/v1/") ||
		strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/v1beta/openai/") ||
		strings.HasPrefix(path, "/mj/") {
		return true
	}
	switch path {
	case "/api/usage/token/", "/api/log/token":
		return true
	}
	return false
}

// extractCandidateToken mirrors TokenAuth key extraction (and strips the sk-
// prefix because tokens.key stores the stripped key in this fork).
func extractCandidateToken(c *gin.Context) string {
	key := c.Request.Header.Get("Authorization")
	if strings.HasPrefix(key, "Bearer ") || strings.HasPrefix(key, "bearer ") {
		key = strings.TrimSpace(key[7:])
	}
	if strings.Contains(c.Request.URL.Path, "/v1/messages") || strings.Contains(c.Request.URL.Path, "/v1/models") {
		if ak := c.Request.Header.Get("x-api-key"); ak != "" {
			key = ak
		}
	}
	if c.Request.URL.Path == "/v1/models" || strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") ||
		strings.HasPrefix(c.Request.URL.Path, "/v1beta/openai/models") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		if sk := c.Query("key"); sk != "" {
			key = sk
		}
		if xg := c.Request.Header.Get("x-goog-api-key"); xg != "" {
			key = xg
		}
	}
	if key == "" || key == "midjourney-proxy" {
		key = c.Request.Header.Get("mj-api-secret")
		if strings.HasPrefix(key, "Bearer ") || strings.HasPrefix(key, "bearer ") {
			key = strings.TrimSpace(key[7:])
		}
	}
	return strings.TrimPrefix(strings.TrimSpace(key), "sk-")
}

func tokenGuardRedisKey(prefix, raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return "security:token_guard:" + prefix + ":" + hex.EncodeToString(sum[:16])
}

func tokenGuardRedisTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 200*time.Millisecond)
}

// isTokenCachedPositive checks ONLY the hot token cache (Redis token hash or
// in-memory negative cache), NEVER the database. This is what makes banning an
// attacking IP cost 1 O(1) cache lookup per request instead of a MySQL query,
// while still letting genuine customers sharing the same NAT IP pass when their
// token is warm in cache.
func isTokenKnownValid(tokenKey string) bool {
	if tokenKey == "" || len(tokenKey) > 64 {
		return false
	}
	return model.IsEnabledTokenCacheHit(tokenKey)
}

// --- Bounded in-memory fallback when Redis is disabled/unavailable -----------

type memTokenGuardEntry struct {
	count       int64
	windowStart int64
	bannedUntil int64
}

var (
	memTokenGuardMu sync.Mutex
	memTokenGuard   = make(map[string]*memTokenGuardEntry, 1024)
)

func memTokenGuardCleanupLocked(now int64) {
	if len(memTokenGuard) < 20000 {
		return
	}
	for k, v := range memTokenGuard {
		if v.bannedUntil <= now && now-v.windowStart > 300 {
			delete(memTokenGuard, k)
		}
	}
}

func checkIPTokenBan(ip string) bool {
	now := time.Now().Unix()
	banKey := tokenGuardRedisKey("ipban", ip)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := tokenGuardRedisTimeout()
		n, err := common.RDB.Exists(ctx, banKey).Result()
		cancel()
		if err == nil {
			return n > 0
		}
	}
	memTokenGuardMu.Lock()
	defer memTokenGuardMu.Unlock()
	e := memTokenGuard["ban:"+banKey]
	return e != nil && e.bannedUntil > now
}

func recordIPTokenFailure(ip string) {
	now := time.Now().Unix()
	windowSec := tokenFailWindowSec()
	maxFail := tokenFailMaxPerIP()
	banSec := tokenBanSec()
	failKey := tokenGuardRedisKey("ipfail", ip)
	banKey := tokenGuardRedisKey("ipban", ip)

	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := tokenGuardRedisTimeout()
		pipe := common.RDB.TxPipeline()
		incr := pipe.Incr(ctx, failKey)
		pipe.Expire(ctx, failKey, time.Duration(windowSec)*time.Second)
		_, err := pipe.Exec(ctx)
		cancel()
		if err == nil && incr.Val() >= maxFail {
			ctx2, cancel2 := tokenGuardRedisTimeout()
			_ = common.RDB.Set(ctx2, banKey, "1", time.Duration(banSec)*time.Second).Err()
			cancel2()
			common.SysLog(common.LogText("[token-guard] IP temporarily restricted from unknown-key token auth after repeated invalid keys (window=%ds)", windowSec))
		}
		return
	}

	memTokenGuardMu.Lock()
	defer memTokenGuardMu.Unlock()
	memTokenGuardCleanupLocked(now)
	k := "fail:" + failKey
	e := memTokenGuard[k]
	if e == nil || now-e.windowStart >= windowSec {
		e = &memTokenGuardEntry{windowStart: now}
		memTokenGuard[k] = e
	}
	e.count++
	if e.count >= maxFail {
		memTokenGuard["ban:"+banKey] = &memTokenGuardEntry{bannedUntil: now + banSec}
		common.SysLog(common.LogText("[token-guard] IP temporarily restricted from unknown-key token auth (in-memory fallback)"))
	}
}

func checkIPTokenBurst(ip string) bool {
	maxPerMin := tokenIPRateMaxPerMin()
	key := tokenGuardRedisKey("ipreq", ip)
	now := time.Now().Unix()

	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := tokenGuardRedisTimeout()
		allowed, _, _, err := redisFixedWindowTake(ctx, key, int(maxPerMin), 60)
		cancel()
		if err == nil {
			return allowed
		}
	}
	memTokenGuardMu.Lock()
	defer memTokenGuardMu.Unlock()
	k := "req:" + key
	e := memTokenGuard[k]
	if e == nil || now-e.windowStart >= 60 {
		e = &memTokenGuardEntry{windowStart: now}
		memTokenGuard[k] = e
	}
	e.count++
	return e.count <= maxPerMin
}

// Guarded uptime status handler registry (registered from controller own-file
// init(), invoked here before route matching so the unguarded upstream handler
// is never executed and router/api-router.go needs zero edits).
var guardedUptimeStatusHandler atomic.Value // func(*gin.Context)

func RegisterGuardedUptimeStatusHandler(h gin.HandlerFunc) {
	if h != nil {
		guardedUptimeStatusHandler.Store(h)
	}
}

// SecurityIngressGuard runs once before router groups (mounted from I18n()).
func SecurityIngressGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetBool(securityGuardContextFlag) {
			c.Next()
			return
		}
		c.Set(securityGuardContextFlag, true)

		// P0-d companion: scrub ?turnstile= from URL.RawQuery as early as possible.
		StripTurnstileQueryParam(c)

		path := c.Request.URL.Path

		if c.Request.Method == http.MethodGet && (path == "/api/uptime/status" || path == "/api/uptime/status/") {
			if h, ok := guardedUptimeStatusHandler.Load().(func(*gin.Context)); ok && h != nil {
				h(c)
				c.Abort()
				return
			}
		}
		if !tokenPreAuthShieldEnabled() || !isTokenProtectedPath(path) {
			c.Next()
			return
		}

		candidateKey := extractCandidateToken(c)
		// Dashboard PATs (nap_) and JWTs (eyJ...) do not authenticate against tokens.key.
		if strings.HasPrefix(candidateKey, "nap_") || strings.HasPrefix(candidateKey, "eyJ") {
			c.Next()
			return
		}

		ip := c.ClientIP()
		if ip == "" {
			ip = "unknown"
		}

		if !checkIPTokenBurst(ip) {
			// Check if it's a known-valid key before rejecting (NAT neighbors).
			if !isTokenKnownValid(candidateKey) {
				abortTokenAuthMessage(c, http.StatusTooManyRequests, "Too many requests, please retry later")
				return
			}
		}

		// Known-negative key (already confirmed non-existent within TTL): reject immediately
		// without touching TokenAuth (zero DB query, zero per-request log write).
		if model.IsTokenNegativeCached(candidateKey) {
			abortTokenAuthMessage(c, http.StatusUnauthorized, common.TranslateMessage(c, i18n.MsgTokenInvalid))
			return
		}

		if checkIPTokenBan(ip) {
			if !isTokenKnownValid(candidateKey) {
				// Return the same 401 shape as TokenAuth for unknown/invalid tokens
				// (not 429) so scanners get zero feedback distinguishing "banned IP"
				// from "wrong key", and NO database query occurs here.
				abortTokenAuthMessage(c, http.StatusUnauthorized, common.TranslateMessage(c, i18n.MsgTokenInvalid))
				return
			}
			// Legitimate valid key from a shared IP under attack: let TokenAuth run
			// normally, and do NOT count its 401s toward the ban extension.
			c.Next()
			return
		}

		c.Next()
		if c.Writer.Status() == http.StatusUnauthorized {
			recordIPTokenFailure(ip)
		}
	}
}
