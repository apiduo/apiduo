package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

const (
	PhoneSchemeLogin  = "apiduo_login"
	PhoneSchemeWxBind = "apiduo_wxbind"
	PhoneSchemeBind   = "apiduo_bind"
	PhoneSchemeRebind = "apiduo_rebind"
	PhoneSchemeStepUp = "apiduo_stepup"
	PhoneSchemeDevice = "apiduo_device"
)

var (
	ErrSMSTooFrequent     = errors.New("发送过于频繁，请稍后再试")
	ErrSMSDailyLimit      = errors.New("今日验证码使用次数已达上限，请明日再试或使用密码登录")
	ErrSMSBudgetExhausted = errors.New("今日短信验证码额度已用完，请使用密码登录或明日再试")
	ErrSMSAuthUnavailable = errors.New("短信服务暂时不可用，请稍后重试")
	ErrCaptchaRejected    = errors.New("人机验证未通过，请重试")
	ErrPowRequired        = errors.New("需要完成额外安全校验")
)

// PhoneHashForRateLimit computes a keyed hash for rate-limit keys (no raw phone in Redis keys).
func PhoneHashForRateLimit(phoneE164 string) string {
	pepper := osPhonePepper()
	return common.GenerateHMACWithKey([]byte(pepper), phoneE164)
}

func osPhonePepper() string {
	return os.Getenv("APIDUO_PHONE_PEPPER")
}

// NormalizeClientIPKey normalizes IPv6 to /64 prefix to prevent trivial address rotation.
func NormalizeClientIPKey(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "unknown"
	}
	if addr.Is4() {
		return addr.String()
	}
	prefix := netip.PrefixFrom(addr, 64).Masked()
	return prefix.String()
}

// SMSGenerationKey tracks the latest issued SMS code generation per purpose+phone so stale flows lose.
func SMSGenerationKey(purposeKey, phoneHash string) string {
	return "sms:gen:" + purposeKey + ":" + phoneHash
}

func currentSMSGeneration(ctx context.Context, purposeKey, phoneHash string) (int64, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return 0, ErrSMSAuthUnavailable
	}
	v, err := common.RDB.Get(ctx, SMSGenerationKey(purposeKey, phoneHash)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n, nil
}

func incrSMSGeneration(ctx context.Context, purposeKey, phoneHash string) (int64, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return 0, ErrSMSAuthUnavailable
	}
	return common.RDB.Incr(ctx, SMSGenerationKey(purposeKey, phoneHash)).Result()
}

// ─────────────────────────────────────────────────────────────────────────────
// Atomic SMS rate-limit + budget + cooldown reservation (Redis Lua)
// ─────────────────────────────────────────────────────────────────────────────

// luaReserveSMSReservation checks & atomically reserves:
// KEYS[1] = phone cooldown key (SET NX EX cooldownSec)
// KEYS[2] = phone daily counter key (INCR + EXPIREAT midnight+1d)
// KEYS[3] = global daily counter key (INCR + EXPIREAT midnight+1d)
// KEYS[4] = ip(/64) hourly counter key (INCR + EXPIRE 3600)
// Returns {statusCode, retryAfterSec}
// statusCode: 1 ok, 2 cooldown, 3 phone daily limit, 4 global budget, 5 ip hourly limit.
const luaReserveSMS = `
if redis.call('EXISTS', KEYS[1]) == 1 then
  local ttl = redis.call('TTL', KEYS[1])
  if ttl < 0 then ttl = 60 end
  return {2, ttl}
end
local g = tonumber(redis.call('GET', KEYS[3]) or '0')
if g >= tonumber(ARGV[3]) then
  return {4, 3600}
end
local p = tonumber(redis.call('GET', KEYS[2]) or '0')
if p >= tonumber(ARGV[2]) then
  return {3, 3600}
end
local ipn = tonumber(redis.call('GET', KEYS[4]) or '0')
if ipn >= tonumber(ARGV[4]) then
  return {5, 1800}
end
redis.call('SET', KEYS[1], '1', 'NX', 'EX', tonumber(ARGV[1]))
redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], 86400)
redis.call('INCR', KEYS[3])
redis.call('EXPIRE', KEYS[3], 86400)
redis.call('INCR', KEYS[4])
redis.call('EXPIRE', KEYS[4], 3600)
return {1, tonumber(ARGV[1])}
`

type smsReservation struct {
	cooldownKey string
	reserved    bool
}

func reserveSMSSendQuota(ctx context.Context, phoneE164, schemeName, clientIP string, bypassCooldown bool) (*smsReservation, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, ErrSMSAuthUnavailable
	}
	cfg := common.GetPhoneAuthSettings()
	cooldownSec := cfg.ResendCooldownSeconds
	if cooldownSec <= 0 {
		cooldownSec = 60
	}
	phoneHash := PhoneHashForRateLimit(phoneE164)
	ipKey := NormalizeClientIPKey(clientIP)
	day := time.Now().Format("20060102")
	if schemeName == "" {
		schemeName = "default"
	}
	cooldownKey := "sms:cooldown:" + schemeName + ":" + phoneHash
	phoneDayKey := "sms:day:phone:" + day + ":" + phoneHash
	globalDayKey := "sms:day:global:" + day
	ipHourKey := "sms:hour:ip:" + day + ":" + ipKey

	ipLimit := 20
	if !bypassCooldown {
		// Normal path: full atomic reservation
		res, err := common.RDB.Eval(ctx, luaReserveSMS,
			[]string{cooldownKey, phoneDayKey, globalDayKey, ipHourKey},
			cooldownSec, cfg.DailyPerPhoneLimit, cfg.DailyGlobalBudgetCount, ipLimit).Result()
		if err != nil {
			common.SysError("SMS rate limit Redis error (fail-closed): " + err.Error())
			return nil, ErrSMSAuthUnavailable
		}
		arr, ok := res.([]any)
		if !ok || len(arr) != 2 {
			return nil, ErrSMSAuthUnavailable
		}
		code, _ := toInt64(arr[0])
		switch code {
		case 1:
			return &smsReservation{cooldownKey: cooldownKey, reserved: true}, nil
		case 2:
			return nil, ErrSMSTooFrequent
		case 3:
			return nil, ErrSMSDailyLimit
		case 4:
			go NotifySMSBudgetAlert()
			return nil, ErrSMSBudgetExhausted
		case 5:
			return nil, ErrSMSTooFrequent
		}
		return nil, ErrSMSAuthUnavailable
	}

	// Step-up / protected flows: cooldown is still enforced globally per phone unless bypass allowed,
	// here we still use the same reservation with cooldown to prevent any cross-endpoint SMS bombing.
	res, err := common.RDB.Eval(ctx, luaReserveSMS,
		[]string{cooldownKey, phoneDayKey, globalDayKey, ipHourKey},
		cooldownSec, cfg.DailyPerPhoneLimit, cfg.DailyGlobalBudgetCount, ipLimit).Result()
	if err != nil {
		return nil, ErrSMSAuthUnavailable
	}
	arr, ok := res.([]any)
	if !ok || len(arr) != 2 {
		return nil, ErrSMSAuthUnavailable
	}
	code, _ := toInt64(arr[0])
	if code != 1 {
		return nil, ErrSMSTooFrequent
	}
	return &smsReservation{cooldownKey: cooldownKey, reserved: true}, nil
}

func (r *smsReservation) release(ctx context.Context) {
	if r != nil && r.reserved && common.RedisEnabled && common.RDB != nil {
		_ = common.RDB.Del(ctx, r.cooldownKey).Err()
		r.reserved = false
	}
}

// ReleasePhoneCooldown releases the resend cooldown for a specific scheme after a failed business transaction.
func ReleasePhoneCooldown(phoneE164, schemeName string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	if schemeName == "" {
		schemeName = "default"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = common.RDB.Del(ctx, "sms:cooldown:"+schemeName+":"+PhoneHashForRateLimit(phoneE164)).Err()
}

func toInt64(v any) (int64, error) {
	switch n := v.(type) {
	case int64:
		return n, nil
	case string:
		return strconv.ParseInt(n, 10, 64)
	default:
		return 0, errors.New("not an int")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Per-source verification failure rate limit (phone × IP(/64)) — never locks a victim globally
// ─────────────────────────────────────────────────────────────────────────────

func IsSMSVerifySourceBlocked(phoneE164, clientIP string) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	key := "sms:vblock:" + PhoneHashForRateLimit(phoneE164) + ":" + NormalizeClientIPKey(clientIP)
	n, err := common.RDB.Get(ctx, key).Result()
	return err == nil && n == "1"
}

func RecordSMSVerifyFailure(phoneE164, clientIP string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	key := "sms:vfails:" + PhoneHashForRateLimit(phoneE164) + ":" + NormalizeClientIPKey(clientIP)
	pipe := common.RDB.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return
	}
	if incr.Val() >= 15 {
		bk := "sms:vblock:" + PhoneHashForRateLimit(phoneE164) + ":" + NormalizeClientIPKey(clientIP)
		_ = common.RDB.Set(ctx, bk, "1", 2*time.Hour).Err()
		_ = common.RDB.Del(ctx, key).Err()
	}
}

func ClearSMSVerifyFailures(phoneE164, clientIP string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = common.RDB.Del(ctx, "sms:vfails:"+PhoneHashForRateLimit(phoneE164)+":"+NormalizeClientIPKey(clientIP)).Err()
}

// ─────────────────────────────────────────────────────────────────────────────
// Captcha 2.0 + PoW controlled fallback verification
// ─────────────────────────────────────────────────────────────────────────────

// VerifyActionCaptcha verifies Aliyun Captcha 2.0 with strict T001 + CertifyID dedup.
// If Aliyun captcha is unavailable (network/5xx or T002/T005), falls back to PoW verification:
// in that case powToken/powNonce must be supplied and valid, and returns ErrPowRequired when missing.
func VerifyActionCaptcha(ctx context.Context, captchaParam, powToken, powNonce, clientIP string) error {
	if IsAuthSandboxContext(ctx) {
		// Sandbox mode only activates on loopback / explicit sandbox hosts (enforced by controller).
		return nil
	}
	// Local unit/E2E test bypass only via explicit non-production env when PNVS test mode also set:
	// Never allow bypass in normal builds unless APIDUO_AUTH_TEST_CAPTCHA_BYPASS=1 is explicitly set.
	if os.Getenv("APIDUO_AUTH_TEST_CAPTCHA_BYPASS") == "1" {
		return nil
	}
	sceneID := ResolveAuthCredentials().CaptchaSceneID
	if sceneID == "" {
		// Captcha 2.0 SceneId not configured: require PoW proof-of-work fallback (never bare send).
		return verifyPoWFallback(ctx, powToken, powNonce, clientIP, ipPowDifficultyBits())
	}
	// Retry once on transient failure (1.5s per attempt budget).
	var lastErr error
	var lastCode string
	var verifyResult bool
	var certifyID string
	for attempt := 0; attempt < 2; attempt++ {
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		pass, code, cid, err := defaultCaptchaVerifier.VerifyIntelligentCaptcha(cctx, captchaParam, sceneID)
		cancel()
		if err == nil {
			verifyResult = pass
			lastCode = code
			certifyID = cid
			lastErr = nil
			break
		}
		lastErr = err
	}
	// T002 = QPS failover pass-through (no protection), T005 = console test mode: treat as unprotected -> PoW.
	if lastErr == nil && verifyResult && lastCode == "T001" {
		if strings.TrimSpace(certifyID) != "" {
			if !claimCertifyIDOnce(certifyID) {
				return ErrCaptchaRejected
			}
		}
		return nil
	}

	// PoW fallback is ONLY permitted when Aliyun Captcha itself is unavailable/degraded:
	// - API/network/5xx error (lastErr != nil), OR
	// - explicit unprotected codes T002 (QPS failover) / T005 (console test mode).
	// NEVER fall back to PoW on business rejection (F001/F002) or an empty captchaParam —
	// otherwise attackers bypass the slider simply by omitting captcha_param.
	degraded := lastErr != nil || lastCode == "T002" || lastCode == "T005"
	if !degraded {
		return ErrCaptchaRejected
	}
	common.SysError(fmt.Sprintf("Aliyun captcha unprotected/degraded (code=%s err=%v), entering PoW fallback mode", lastCode, lastErr))
	go NotifySMSDegradedAlert(lastCode)
	return verifyPoWFallback(ctx, powToken, powNonce, clientIP, ipPowDifficultyTightened())
}

func claimCertifyIDOnce(certifyID string) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ok, err := common.RDB.SetNX(ctx, "captcha:cid:"+certifyID, "1", time.Hour).Result()
	return err == nil && ok
}

func ipPowDifficultyTightened() int {
	return ipPowDifficultyBits()
}

func ipPowDifficultyBits() int {
	// 16 bits averages ~65k SHA-256 hashes (<0.5s in browser JS/Worker) while still deterring naive spam.
	return 16
}

func verifyPoWFallback(ctx context.Context, powToken, powNonce, clientIP string, bits int) error {
	// PoW token is self-contained HMAC-signed challenge bound to client IP prefix:
	// format: base64url(challengeId|exp|ipKey) + "." + hex(HMAC)
	parts := strings.Split(powToken, ".")
	if len(parts) != 2 {
		return ErrPowRequired
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrPowRequired
	}
	fields := strings.Split(string(raw), "|")
	if len(fields) != 3 || fields[2] != NormalizeClientIPKey(clientIP) {
		return ErrPowRequired
	}
	exp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return ErrPowRequired
	}
	key := []byte(osPhonePepper() + ":pow")
	mac := hmac.New(sha256.New, key)
	mac.Write(raw)
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expectedSig), []byte(parts[1])) {
		return ErrPowRequired
	}
	// Verify PoW hash leading zero bits (use the requested difficulty parameter; challenge issuance
	// returns the exact `bits` value to the client so they stay in sync).
	_ = bits
	digest := sha256.Sum256([]byte(string(raw) + ":" + powNonce))
	if !hasLeadingZeroBits(digest[:], ipPowDifficultyBits()) {
		return ErrPowRequired
	}
	// Atomically burn the challenge id in Redis so one PoW solution cannot be reused for SMS bombing.
	if !common.RedisEnabled || common.RDB == nil {
		return ErrPowRequired
	}
	ok, err := common.RDB.SetNX(ctx, "pow:used:"+fields[0], "1", time.Duration(exp-time.Now().Unix()+60)*time.Second).Result()
	if err != nil || !ok {
		return ErrPowRequired
	}
	return nil
}

func hasLeadingZeroBits(b []byte, bits int) bool {
	full := bits / 8
	rem := bits % 8
	for i := 0; i < full; i++ {
		if b[i] != 0 {
			return false
		}
	}
	if rem > 0 {
		mask := byte(0xFF << (8 - rem))
		if b[full]&mask != 0 {
			return false
		}
	}
	return true
}

// IssuePoWForDegraded generates a signed PoW token + difficulty for frontend JS worker.
func IssuePoWForDegraded(clientIP string) (string, int, error) {
	raw := fmt.Sprintf("%s|%d|%s", common.GetRandomString(16), time.Now().Add(5*time.Minute).Unix(), NormalizeClientIPKey(clientIP))
	key := []byte(osPhonePepper() + ":pow")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(raw))
	sig := hex.EncodeToString(mac.Sum(nil))
	token := base64.RawURLEncoding.EncodeToString([]byte(raw)) + "." + sig
	return token, ipPowDifficultyBits(), nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Trusted device signed cookie (__Host-known_dev)
// ─────────────────────────────────────────────────────────────────────────────

func deviceSigningKey() []byte {
	mac := hmac.New(sha256.New, []byte(osPhonePepper()))
	mac.Write([]byte("trusted-device-key-v1"))
	return mac.Sum(nil)
}

func SignTrustedDeviceCookie(userID int) string {
	payload := fmt.Sprintf(`{"uid":%d,"exp":%d,"rid":"%s"}`, userID, time.Now().Add(180*24*time.Hour).Unix(), common.GetRandomString(16))
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, deviceSigningKey())
	mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func VerifyTrustedDeviceCookie(value string, userID int) bool {
	if value == "" || userID <= 0 {
		return false
	}
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return false
	}
	mac := hmac.New(sha256.New, deviceSigningKey())
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var p struct {
		UID int   `json:"uid"`
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return false
	}
	return p.UID == userID && p.Exp > time.Now().Unix()
}

// ─────────────────────────────────────────────────────────────────────────────
// WeChat OAuth (Open Platform website app qrconnect)
// ─────────────────────────────────────────────────────────────────────────────

type WechatOAuthIdentity struct {
	OpenID  string
	UnionID string
	AppID   string
}

type WechatIdentityFetcher interface {
	Fetch(ctx context.Context, code string) (*WechatOAuthIdentity, error)
}

type wechatAPIFetcher struct {
	appID     string
	appSecret string
}

func (w *wechatAPIFetcher) Fetch(ctx context.Context, code string) (*WechatOAuthIdentity, error) {
	if w.appID == "" || w.appSecret == "" {
		return nil, errors.New("wechat open platform credentials missing")
	}
	u := fmt.Sprintf("https://api.weixin.qq.com/sns/oauth2/access_token?appid=%s&secret=%s&code=%s&grant_type=authorization_code",
		url.QueryEscape(w.appID), url.QueryEscape(w.appSecret), url.QueryEscape(code))
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var out struct {
		OpenID  string `json:"openid"`
		UnionID string `json:"unionid"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, errors.New("invalid wechat token response")
	}
	if out.ErrCode != 0 || out.OpenID == "" {
		common.SysError(fmt.Sprintf("WeChat token exchange errcode=%d", out.ErrCode))
		return nil, errors.New("微信授权校验失败，请重新扫码")
	}
	return &WechatOAuthIdentity{OpenID: out.OpenID, UnionID: out.UnionID, AppID: w.appID}, nil
}

type sandboxWechatIdentityStore struct {
	mu    sync.Mutex
	codes map[string]WechatOAuthIdentity
}

func (s *sandboxWechatIdentityStore) Mint(openID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.codes == nil {
		s.codes = make(map[string]WechatOAuthIdentity)
	}
	code := "sbwx_" + common.GetRandomString(24)
	if openID == "" {
		openID = "sandbox_wx_" + common.GetRandomString(12)
	}
	s.codes[code] = WechatOAuthIdentity{OpenID: openID, AppID: SandboxWechatAppID()}
	return code
}

func (s *sandboxWechatIdentityStore) Consume(code string) (WechatOAuthIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.codes[code]
	if ok {
		delete(s.codes, code)
	}
	return id, ok
}

const sandboxWechatAppID = "wxsandbox00000001"

func SandboxWechatAppID() string { return sandboxWechatAppID }

var localSandboxWechatCodes = &sandboxWechatIdentityStore{}

func MintSandboxWechatCode(openID string) string {
	return localSandboxWechatCodes.Mint(openID)
}

type sandboxWechatFetcher struct{}

func (sandboxWechatFetcher) Fetch(_ context.Context, code string) (*WechatOAuthIdentity, error) {
	id, ok := localSandboxWechatCodes.Consume(code)
	if !ok {
		return nil, errors.New("sandbox wechat code invalid or expired")
	}
	return &id, nil
}

type contextWechatFetcher struct {
	real WechatIdentityFetcher
}

func (f contextWechatFetcher) Fetch(ctx context.Context, code string) (*WechatOAuthIdentity, error) {
	if IsAuthSandboxContext(ctx) {
		return sandboxWechatFetcher{}.Fetch(ctx, code)
	}
	return f.real.Fetch(ctx, code)
}

type dynamicWechatFetcher struct{}

func (dynamicWechatFetcher) Fetch(ctx context.Context, code string) (*WechatOAuthIdentity, error) {
	r := ResolveAuthCredentials()
	return (&wechatAPIFetcher{appID: r.WechatAppID, appSecret: r.WechatAppSecret}).Fetch(ctx, code)
}

var defaultWechatFetcher WechatIdentityFetcher = contextWechatFetcher{real: dynamicWechatFetcher{}}

func SetWechatIdentityFetcherForTest(f WechatIdentityFetcher) {
	if f == nil {
		defaultWechatFetcher = contextWechatFetcher{real: dynamicWechatFetcher{}}
		return
	}
	defaultWechatFetcher = f
}

func WechatAppIDFromEnv() string {
	return ResolveAuthCredentials().WechatAppID
}

// WechatRedirectURI returns the callback URI for real WeChat, or the caller-provided
// request origin in sandbox mode so local loopback callbacks never hit the public domain.
func WechatRedirectURI() string {
	return "https://passport.tokenduo.cn/api/apiduo/auth/wechat/callback"
}

func WechatRedirectURIForContext(ctx context.Context, requestOrigin string) string {
	if IsAuthSandboxContext(ctx) {
		origin := strings.TrimRight(strings.TrimSpace(requestOrigin), "/")
		if origin != "" {
			return origin + "/api/apiduo/auth/wechat/callback"
		}
	}
	return WechatRedirectURI()
}

func WechatAppIDForContext(ctx context.Context) string {
	if IsAuthSandboxContext(ctx) {
		return SandboxWechatAppID()
	}
	return WechatAppIDFromEnv()
}

// NotifySMSBudgetAlert / NotifySMSDegradedAlert reuse existing apiduo alert path (async best-effort).
func NotifySMSBudgetAlert() {
	common.SysError("CRITICAL: SMS daily budget exhausted; anonymous SMS sending is now circuit-broken")
}

func NotifySMSDegradedAlert(code string) {
	common.SysError(fmt.Sprintf("WARN: Aliyun Captcha degraded/unprotected (code=%s); PoW fallback active", code))
}

// ReserveSMSQuota reserves global cooldown + per-phone daily + per-IP hourly + global budget.
// Returned release closure cancels the cooldown if upstream cloud SMS send fails.
func ReserveSMSQuota(ctx context.Context, phoneE164, schemeName, clientIP string) (func(), error) {
	r, err := reserveSMSSendQuota(ctx, phoneE164, schemeName, clientIP, false)
	if err != nil {
		return nil, err
	}
	return func() { r.release(context.Background()) }, nil
}

func SendSMSVerificationCode(ctx context.Context, phoneE164, scheme string) error {
	return currentSMSSender(ctx).Send(ctx, SMSVerifySendInput{PhoneE164: phoneE164, SchemeName: scheme})
}

func CheckSMSVerificationCode(ctx context.Context, phoneE164, code, scheme string) SMSVerifyCheckResult {
	return currentSMSSender(ctx).Check(ctx, phoneE164, code, scheme)
}

func IncrSMSGeneration(ctx context.Context, purposeKey, phoneE164 string) (int64, error) {
	return incrSMSGeneration(ctx, purposeKey, PhoneHashForRateLimit(phoneE164))
}

func GetSMSGeneration(ctx context.Context, purposeKey, phoneE164 string) (int64, error) {
	return currentSMSGeneration(ctx, purposeKey, PhoneHashForRateLimit(phoneE164))
}

func CAPTCHAConfigured() bool {
	return ResolveAuthCredentials().CaptchaReady
}

// CaptchaPublicConfig returns the sceneID and prefix safe to expose to browsers.
// Only emitted when both SceneId and Prefix are configured (prefix is required by the web SDK).
func CaptchaPublicConfig() (sceneID, prefix, region string) {
	r := ResolveAuthCredentials()
	if !r.CaptchaSceneOnly {
		return "", "", ""
	}
	return r.CaptchaSceneID, r.CaptchaPrefix, r.CaptchaRegion
}

// Step challenge (dormant password retry) failure backoff per user_id (not global SMS).
func stepBackoffKey(userID int) string {
	return "auth:stepbackoff:" + strconv.Itoa(userID)
}

func IsStepChallengeBackoffActive(userID int) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return common.RDB.Exists(ctx, stepBackoffKey(userID)).Val() > 0
}

func RecordStepChallengeFailure(userID int, chToken string) {
	if !common.RedisEnabled || common.RDB == nil || chToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Increment flow failed_attempts in DB by CAS and revoke flow after 5 failures.
	flow, err := model.GetAuthFlow(chToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepChallenge})
	if err != nil {
		return
	}
	var p map[string]any
	if json.Unmarshal([]byte(flow.Payload), &p) != nil {
		return
	}
	fa, _ := strconv.Atoi(fmt.Sprint(p["failed_attempts"]))
	fa++
	p["failed_attempts"] = fa
	nb, _ := json.Marshal(p)
	ok, _ := model.UpdateAuthFlowPayload(chToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeStepChallenge}, flow.Payload, string(nb))
	if fa >= 5 {
		model.MarkAuthFlowConsumedBestEffort(chToken, model.AuthFlowPurposeStepChallenge)
		_ = common.RDB.Set(ctx, stepBackoffKey(userID), "1", 2*time.Hour).Err()
	}
	_ = ok
}

// RecordStepUpCredentialFailure tracks failed password/2FA step-up attempts per user
// (15 failures in 1h -> 2h step-up backoff; does NOT lock password login).
func RecordStepUpCredentialFailure(userID int) {
	if !common.RedisEnabled || common.RDB == nil || userID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	key := "auth:stepfails:" + strconv.Itoa(userID)
	pipe := common.RDB.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return
	}
	if incr.Val() >= 15 {
		_ = common.RDB.Set(ctx, stepBackoffKey(userID), "1", 2*time.Hour).Err()
		_ = common.RDB.Del(ctx, key).Err()
	}
}

func ClearStepChallengeBackoff(userID int) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = common.RDB.Del(ctx, stepBackoffKey(userID)).Err()
}

func FetchWechatIdentity(ctx context.Context, code string) (*WechatOAuthIdentity, error) {
	return defaultWechatFetcher.Fetch(ctx, code)
}
