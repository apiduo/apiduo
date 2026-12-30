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
	ErrChannelKeyViewIPChanged     = errors.New("Channel key view is not allowed from a different IP than the sign-in session")
)

const (
	defaultChannelKeyWindowSec      = 300
	defaultChannelKeyDistinctLimit  = 10
	defaultChannelKeyTotalCallLimit = 15
	channelKeyQuotaRedisPrefix      = "security:channel_key_view:"
	channelKeyQuotaLuaScript        = `
local calls_key = KEYS[1]
local distinct_key = KEYS[2]
local now_ms = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local max_total = tonumber(ARGV[3])
local max_distinct = tonumber(ARGV[4])
local channel_id = ARGV[5]
local commit = ARGV[6] == "1"
local cutoff = now_ms - window_ms

redis.call("ZREMRANGEBYSCORE", calls_key, "-inf", cutoff)
redis.call("ZREMRANGEBYSCORE", distinct_key, "-inf", cutoff)

local total_count = redis.call("ZCARD", calls_key)
local distinct_count = redis.call("ZCARD", distinct_key)
local already_in_window = redis.call("ZSCORE", distinct_key, channel_id)

if total_count >= max_total then
    return {0, total_count, distinct_count}
end
if (not already_in_window) and distinct_count >= max_distinct then
    return {0, total_count, distinct_count}
end

if commit == "1" then
    redis.call("ZADD", calls_key, now_ms, tostring(now_ms) .. ":" .. channel_id .. ":" .. math.random())
    redis.call("ZADD", distinct_key, now_ms, channel_id)
    local ttl_sec = math.ceil(window_ms / 1000)
    redis.call("EXPIRE", calls_key, ttl_sec)
    redis.call("EXPIRE", distinct_key, ttl_sec)
end
return {1, total_count, distinct_count}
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

type localChannelKeyWindow struct {
	timestamps []int64
	channels   map[int]int64
}

var (
	localChannelKeyMu      sync.Mutex
	localChannelKeyWindows = make(map[int]*localChannelKeyWindow)
)

func pruneLocalChannelKeyWindow(w *localChannelKeyWindow, nowMs, cutoffMs int64) {
	keepStart := 0
	for keepStart < len(w.timestamps) && w.timestamps[keepStart] <= cutoffMs {
		keepStart++
	}
	w.timestamps = append([]int64(nil), w.timestamps[keepStart:]...)

	for chID, lastMs := range w.channels {
		if lastMs <= cutoffMs {
			delete(w.channels, chID)
		}
	}
}

func evalLocalChannelKeyQuota(userID, channelID int, cfg channelKeyGuardConfig, now time.Time, commit bool) (bool, error) {
	localChannelKeyMu.Lock()
	defer localChannelKeyMu.Unlock()

	nowMs := now.UnixMilli()
	cutoffMs := nowMs - int64(cfg.windowSec)*1000
	w, ok := localChannelKeyWindows[userID]
	if !ok {
		w = &localChannelKeyWindow{channels: make(map[int]int64)}
		localChannelKeyWindows[userID] = w
	}
	pruneLocalChannelKeyWindow(w, nowMs, cutoffMs)

	allowed := len(w.timestamps) < cfg.totalMax && (w.channels[channelID] > 0 || len(w.channels) < cfg.distinctMax)
	if !allowed || !commit {
		return allowed, nil
	}
	w.timestamps = append(w.timestamps, nowMs)
	w.channels[channelID] = nowMs
	return true, nil
}

func evalChannelKeyQuota(userID, channelID int, cfg channelKeyGuardConfig, now time.Time, commit bool) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		commitFlag := "0"
		if commit {
			commitFlag = "1"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		prefix := channelKeyQuotaRedisPrefix + strconv.Itoa(userID)
		res, err := common.RDB.Eval(ctx, channelKeyQuotaLuaScript, []string{prefix + ":calls", prefix + ":distinct"},
			now.UnixMilli(), cfg.windowSec*1000, cfg.totalMax, cfg.distinctMax, strconv.Itoa(channelID), commitFlag).Result()
		if err == nil {
			if arr, ok := res.([]any); ok && len(arr) > 0 {
				if flag, ok := arr[0].(int64); ok {
					return flag == 1, nil
				}
			}
		}
		// Redis unavailable: fall back to local in-process window so the guard never fails open.
	}
	return evalLocalChannelKeyQuota(userID, channelID, cfg, now, commit)
}

// CheckChannelKeyViewAllowed runs before proof consumption: returns (code, message)
// on rejection or ("", "") when the request may proceed to proof verification.
// CheckChannelKeyViewQuotaPrecheck runs before proof consumption so a throttled
// caller does not burn a valid TOTP/proof. IP checks run AFTER proof verification
// to avoid leaking session existence through distinct error codes.
func CheckChannelKeyViewQuotaPrecheck(userID, channelID int) (string, string) {
	if err := PeekChannelKeyViewQuota(userID, channelID); err != nil {
		return "CHANNEL_KEY_QUOTA_EXCEEDED", ErrChannelKeyViewQuotaExceeded.Error()
	}
	return "", ""
}

// CheckChannelKeyViewIPAfterProof runs after proof consumption; returns non-empty
// (code, message) if the current client IP does not match the login session IP.
func CheckChannelKeyViewIPAfterProof(sessionID, clientIP string) (string, string) {
	if err := ValidateChannelKeySessionIP(0, sessionID, clientIP); err != nil {
		return "CHANNEL_KEY_IP_MISMATCH", ErrChannelKeyViewIPChanged.Error()
	}
	return "", ""
}

// PeekChannelKeyViewQuota performs a read-only quota precheck before consuming a
// one-time proof, so a throttled user is not forced to burn another TOTP code.
func PeekChannelKeyViewQuota(userID, channelID int) error {
	allowed, err := evalChannelKeyQuota(userID, channelID, channelKeyGuardSettings(), time.Now(), false)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrChannelKeyViewQuotaExceeded
	}
	return nil
}

// CommitChannelKeyViewQuota records a successful channel key disclosure in the
// per-user sliding window.
func CommitChannelKeyViewQuota(userID, channelID int) {
	_, _ = evalChannelKeyQuota(userID, channelID, channelKeyGuardSettings(), time.Now(), true)
}

// ValidateChannelKeySessionIP rejects disclosure when a browser session was
// created from a different client IP (e.g. JWT replayed through Tor/proxy exits).
func ValidateChannelKeySessionIP(userID int, sessionID string, clientIP string) error {
	if !channelKeyGuardSettings().enforceIPChk {
		return nil
	}
	if sessionID == "" || clientIP == "" {
		return nil
	}
	if _, isPATSession := model.ParseAccessTokenSessionID(sessionID); isPATSession {
		// PAT credentials are bound by their own allow_ips list and scope checks.
		return nil
	}
	session, err := model.GetUserSessionCached(sessionID)
	if err != nil || session == nil {
		// Fail closed: if the session backing this step-up proof cannot be verified,
		// do not release channel credentials.
		return ErrChannelKeyViewIPChanged
	}
	sessionIP := session.IP
	if sessionIP == "" {
		return nil
	}
	parseAddr := func(raw string) netip.Addr {
		if addr, err := netip.ParseAddr(raw); err == nil {
			return addr.Unmap()
		}
		if addrPort, err := netip.ParseAddrPort(raw); err == nil {
			return addrPort.Addr().Unmap()
		}
		return netip.Addr{}
	}
	sa := parseAddr(sessionIP)
	ca := parseAddr(clientIP)
	if !sa.IsValid() || !ca.IsValid() {
		return nil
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
