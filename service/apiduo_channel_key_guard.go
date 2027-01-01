package service

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"math/rand"
	"strings"
)

// Channel key view guard.
// OWASP ASVS v4.0.3 V2.10 (Weaker Authentication Flow) / V4.2 (Operation Level Access Control)
// and OWASP Cheat Sheet: Session Management / Credential Security.
//
// 2026-12-29 incident: a root account whose password + TOTP were compromised
// fetched 171 channel keys across 167 channels over proxy/Tor exits within half an
// hour. Per-channel one-time proofs did not cap volume, and JWTs were not bound to
// the IP that created the session. This guard adds:
//  1. Per-user sliding-window quota (not per-IP, so rotating proxies do not bypass it).
//  2. Session-IP consistency check for channel key disclosure (optional allowlist).
var (
	ErrChannelKeyViewQuotaExceeded = errors.New("Channel key view rate limit exceeded, please try again later")
	ErrChannelKeyViewIPChanged     = errors.New("Channel key view is not allowed from a different IP than the sign-in session. Sign in again from this network to continue.")
)

const (
	defaultChannelKeyWindowSec      = 300
	defaultChannelKeyDistinctLimit  = 10
	defaultChannelKeyTotalCallLimit = 15
	channelKeyQuotaRedisPrefix      = "security:channel_key_view:"
	channelKeyReservationContextKey = "channel_key_quota_reservation_token"

	// Read-only variant used by PeekChannelKeyViewQuota: never mutates fields or TTL.
	channelKeyQuotaPeekLua = `
local hash_key = KEYS[1]
local now_ms = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local channel_id = ARGV[5]
local items = redis.call("HGETALL", hash_key)
local cutoff = now_ms - window_ms
local seen_channels = {}
local total = 0
local distinct = 0
local i = 1
while i <= #items do
    local val = items[i + 1]
    local sep = string.find(val, ":", 1, true)
    if sep then
        local ts = tonumber(string.sub(val, 1, sep - 1)) or 0
        local ch = string.sub(val, sep + 1)
        if ts > cutoff then
            total = total + 1
            if not seen_channels[ch] then
                seen_channels[ch] = true
                distinct = distinct + 1
            end
        end
    end
    i = i + 2
end
if seen_channels[channel_id] ~= nil then
    return {1}
end
return {0}
`

	// Hash layout: field = reservation token, value = "<now_ms>:<channel_id>".
	// Checking and inserting a reservation happen in ONE atomic Lua invocation so
	// concurrent callers cannot all pass a read-only precheck before anyone commits
	// (closing the peek-then-commit TOCTOU race). Entries expire with the window,
	// so a crashed process never leaks permanent quota slots.
	channelKeyQuotaReserveLua = `
local hash_key = KEYS[1]
local now_ms = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local max_total = tonumber(ARGV[3])
local max_distinct = tonumber(ARGV[4])
local channel_id = ARGV[5]
local token = ARGV[6]

local items = redis.call("HGETALL", hash_key)
local cutoff = now_ms - window_ms
local expired = {}
local seen_channels = {}
local total = 0
local distinct = 0

local i = 1
while i <= #items do
    local field = items[i]
    local val = items[i + 1]
    local sep = string.find(val, ":", 1, true)
    local ts = 0
    local ch = ""
    if sep then
        ts = tonumber(string.sub(val, 1, sep - 1)) or 0
        ch = string.sub(val, sep + 1)
    end
    if ts <= cutoff then
        table.insert(expired, field)
    else
        total = total + 1
        if not seen_channels[ch] then
            seen_channels[ch] = true
            distinct = distinct + 1
        end
    end
    i = i + 2
end

if #expired > 0 then
    redis.call("HDEL", hash_key, unpack(expired))
end

local already_seen = seen_channels[channel_id] ~= nil
if total >= max_total or ((not already_seen) and distinct >= max_distinct) then
    return {0}
end

redis.call("HSET", hash_key, token, tostring(now_ms) .. ":" .. channel_id)
redis.call("EXPIRE", hash_key, math.ceil(window_ms / 1000) + 5)
return {1, total + 1, distinct + (already_seen and 0 or 1)}
`

	channelKeyQuotaReleaseLua = `
local removed = redis.call("HDEL", KEYS[1], ARGV[1])
return removed
`
)

type channelKeyGuardConfig struct {
	windowSec    int
	distinctMax  int
	totalMax     int
	enforceIPChk bool
}

func channelKeyGuardSettings() channelKeyGuardConfig {
	cfg := channelKeyGuardConfig{
		windowSec:    defaultChannelKeyWindowSec,
		distinctMax:  defaultChannelKeyDistinctLimit,
		totalMax:     defaultChannelKeyTotalCallLimit,
		enforceIPChk: true,
	}
	if v, err := strconv.Atoi(os.Getenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC")); err == nil && v > 0 {
		cfg.windowSec = v
	}
	if v, err := strconv.Atoi(os.Getenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT")); err == nil && v > 0 {
		cfg.distinctMax = v
	}
	if v, err := strconv.Atoi(os.Getenv("APIDUO_CHANNEL_KEY_CALL_LIMIT")); err == nil && v > 0 {
		cfg.totalMax = v
	}
	if v := os.Getenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED"); v == "false" || v == "0" {
		cfg.enforceIPChk = false
	}
	return cfg
}

type localChannelKeyReservation struct {
	channelID int
	atMs      int64
}

var (
	localChannelKeyMu           sync.Mutex
	localChannelKeyReservations = make(map[int]map[string]localChannelKeyReservation)
)

// ResetLocalChannelKeyQuota clears in-memory channel key view reservations (used by tests that
// recreate user IDs across runs so a previous run's local window never leaks into the next).
func ResetLocalChannelKeyQuota() {
	localChannelKeyMu.Lock()
	localChannelKeyReservations = make(map[int]map[string]localChannelKeyReservation)
	localChannelKeyMu.Unlock()
}

func pruneLocalChannelKeyReservations(entries map[string]localChannelKeyReservation, cutoffMs int64) {
	for token, r := range entries {
		if r.atMs <= cutoffMs {
			delete(entries, token)
		}
	}
}

func localChannelKeyCounts(entries map[string]localChannelKeyReservation, channelID int) (int, int, bool) {
	seen := make(map[int]struct{}, len(entries))
	for _, r := range entries {
		seen[r.channelID] = struct{}{}
	}
	_, already := seen[channelID]
	return len(entries), len(seen), already
}

func reserveLocalChannelKeyQuota(userID, channelID int, cfg channelKeyGuardConfig, now time.Time, token string) (bool, error) {
	localChannelKeyMu.Lock()
	defer localChannelKeyMu.Unlock()
	entries := localChannelKeyReservations[userID]
	if entries == nil {
		entries = make(map[string]localChannelKeyReservation)
		localChannelKeyReservations[userID] = entries
	}
	nowMs := now.UnixMilli()
	pruneLocalChannelKeyReservations(entries, nowMs-int64(cfg.windowSec)*1000)
	total, distinct, already := localChannelKeyCounts(entries, channelID)
	if total >= cfg.totalMax || (!already && distinct >= cfg.distinctMax) {
		return false, nil
	}
	entries[token] = localChannelKeyReservation{channelID: channelID, atMs: nowMs}
	return true, nil
}

func releaseLocalChannelKeyQuota(userID int, token string) {
	localChannelKeyMu.Lock()
	defer localChannelKeyMu.Unlock()
	if entries, ok := localChannelKeyReservations[userID]; ok {
		delete(entries, token)
	}
}

func reserveChannelKeyQuotaToken() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.Itoa(rand.Intn(1<<30))
}

func evalChannelKeyQuotaReserve(userID, channelID int, cfg channelKeyGuardConfig, now time.Time, token string) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		key := channelKeyQuotaRedisPrefix + strconv.Itoa(userID) + ":reservations"
		res, err := common.RDB.Eval(ctx, channelKeyQuotaReserveLua, []string{key},
			now.UnixMilli(), cfg.windowSec*1000, cfg.totalMax, cfg.distinctMax, strconv.Itoa(channelID), token).Result()
		if err == nil {
			if arr, ok := res.([]any); ok && len(arr) >= 1 {
				if flag, ok := arr[0].(int64); ok {
					return flag == 1, nil
				}
			}
		}
		common.SysError(common.LogText("channel key view quota Redis reserve failed, falling back to local window: %s", err.Error()))
	}
	return reserveLocalChannelKeyQuota(userID, channelID, cfg, now, token)
}

func releaseChannelKeyQuotaToken(userID int, token string) {
	if userID <= 0 || token == "" {
		return
	}
	// Always release the local slot idempotently first: a reservation that fell
	// back to local memory during a Redis blip must not leak after Redis recovers.
	releaseLocalChannelKeyQuota(userID, token)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		key := channelKeyQuotaRedisPrefix + strconv.Itoa(userID) + ":reservations"
		err := common.RDB.Eval(ctx, channelKeyQuotaReleaseLua, []string{key}, token).Err()
		cancel()
		if err != nil {
			common.SysError(common.LogText("channel key view quota Redis release failed: %s", err.Error()))
		}
	}
}

// CheckChannelKeyViewQuotaPrecheck atomically reserves a window slot BEFORE
// proof consumption so a throttled caller does not burn a TOTP/proof and concurrent
// callers cannot over-run the quota. The reservation token is kept in gin.Context.
func CheckChannelKeyViewQuotaPrecheck(c *gin.Context, userID, channelID int) (string, string) {
	token := reserveChannelKeyQuotaToken()
	allowed, err := evalChannelKeyQuotaReserve(userID, channelID, channelKeyGuardSettings(), time.Now(), token)
	if err != nil || !allowed {
		return "CHANNEL_KEY_QUOTA_EXCEEDED", ErrChannelKeyViewQuotaExceeded.Error()
	}
	c.Set(channelKeyReservationContextKey, strconv.Itoa(userID)+":"+token)
	return "", ""
}

// CheckChannelKeyViewIPAfterProof runs after proof verification; returns non-empty
// (code, message) if the current client IP does not match the login session IP.
func CheckChannelKeyViewIPAfterProof(sessionID, clientIP string) (string, string) {
	if err := ValidateChannelKeySessionIP(0, sessionID, clientIP); err != nil {
		return "CHANNEL_KEY_IP_MISMATCH", ErrChannelKeyViewIPChanged.Error()
	}
	return "", ""
}

// FinalizeChannelKeyViewQuota keeps the reservation when a key was actually
// disclosed (HTTP 200 + success:true) and releases it otherwise.
func FinalizeChannelKeyViewQuota(c *gin.Context, disclosed bool) {
	handle := c.GetString(channelKeyReservationContextKey)
	if handle == "" {
		return
	}
	c.Set(channelKeyReservationContextKey, "")
	if disclosed {
		return
	}
	uidStr, token, ok := strings.Cut(handle, ":")
	if !ok {
		return
	}
	uid, err := strconv.Atoi(uidStr)
	if err != nil {
		return
	}
	releaseChannelKeyQuotaToken(uid, token)
}

// PeekChannelKeyViewQuota is a read-only check used by tests/diagnostics; runtime
// enforcement uses atomic CheckChannelKeyViewQuotaPrecheck instead. It never
// inserts temporary entries or extends the Redis key TTL.
func PeekChannelKeyViewQuota(userID, channelID int) error {
	if userID <= 0 {
		return ErrChannelKeyViewQuotaExceeded
	}
	cfg := channelKeyGuardSettings()
	nowMs := time.Now().UnixMilli()
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		key := channelKeyQuotaRedisPrefix + strconv.Itoa(userID) + ":reservations"
		res, err := common.RDB.Eval(ctx, channelKeyQuotaPeekLua, []string{key}, nowMs, cfg.windowSec*1000, 0, 0, strconv.Itoa(channelID)).Result()
		cancel()
		if err == nil {
			if arr, ok := res.([]any); ok && len(arr) >= 1 {
				if flag, ok := arr[0].(int64); ok && flag == 1 {
					return nil
				}
			}
			return ErrChannelKeyViewQuotaExceeded
		}
		common.SysError(common.LogText("channel key view quota Redis peek failed, checking local window: %s", err.Error()))
	}
	cutoffMs := nowMs - int64(cfg.windowSec)*1000
	localChannelKeyMu.Lock()
	activeTotal := 0
	seen := make(map[int]struct{})
	if live, ok := localChannelKeyReservations[userID]; ok {
		for _, r := range live {
			if r.atMs > cutoffMs {
				activeTotal++
				seen[r.channelID] = struct{}{}
			}
		}
	}
	localChannelKeyMu.Unlock()
	_, already := seen[channelID]
	distinct := len(seen)
	if activeTotal >= cfg.totalMax || (!already && distinct >= cfg.distinctMax) {
		return ErrChannelKeyViewQuotaExceeded
	}
	return nil
}

// ValidateChannelKeySessionIP rejects disclosure when a browser session was
// ValidateChannelKeySessionIP rejects disclosure when a browser session was
// created from a different client IP (e.g. JWT replayed through Tor/proxy exits).
func ValidateChannelKeySessionIP(userID int, sessionID string, clientIP string) error {
	if !channelKeyGuardSettings().enforceIPChk {
		return nil
	}
	if _, isPATSession := model.ParseAccessTokenSessionID(sessionID); isPATSession {
		// PAT credentials are bound by their own allow_ips list and scope checks.
		return nil
	}
	// Browser sessions must fail closed when any binding input is missing.
	if sessionID == "" || clientIP == "" {
		return ErrChannelKeyViewIPChanged
	}
	session, err := model.GetUserSessionCached(sessionID)
	if err != nil || session == nil {
		// Fail closed: if the session backing this step-up proof cannot be verified,
		// do not release channel credentials.
		return ErrChannelKeyViewIPChanged
	}
	parseAddr := func(raw string) netip.Addr {
		if addr, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil {
			return addr.Unmap()
		}
		if addrPort, err := netip.ParseAddrPort(strings.TrimSpace(raw)); err == nil {
			return addrPort.Addr().Unmap()
		}
		return netip.Addr{}
	}
	sa := parseAddr(session.IP)
	ca := parseAddr(clientIP)
	if !sa.IsValid() || !ca.IsValid() {
		return ErrChannelKeyViewIPChanged
	}
	if sa == ca {
		return nil
	}
	// Allow carrier NAT / dynamic-ISP drift within the same IPv4 /24 subnet (or
	// IPv6 /64 prefix). Block cross-network replay (e.g. a session created in an
	// office IP used via foreign proxy / Tor exits).
	if sa.Is4() && ca.Is4() {
		sb, cb := sa.As4(), ca.As4()
		if sb[0] == cb[0] && sb[1] == cb[1] && sb[2] == cb[2] {
			return nil
		}
	} else if !sa.Is4() && !ca.Is4() {
		if netip.PrefixFrom(sa, 64).Masked() == netip.PrefixFrom(ca, 64).Masked() {
			return nil
		}
	}
	return ErrChannelKeyViewIPChanged
}
