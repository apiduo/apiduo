package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Volc ordinary SMS mode (SendSms + local HMAC-verified code store).
//
// When VolcTemplateID starts with "ST_" (legacy cloud-managed CN_OTP template),
// we keep using SendSmsVerifyCode / CheckSmsVerifyCode unchanged.
// For console domestic verification templates (SendSms TemplateID is the S1T_ level-1
// template ID, NOT the S3T_ sub-copy ID — verified live: S3T_ returns RE:0005),
// Volc has closed new CN_OTP template creation, so we generate a 6-digit code
// ourselves, send via ordinary SendSms with TemplateParam={"code": "..."}, and store
// ONLY an HMAC hash in Redis with 5-minute TTL and max 5 verification attempts.

const (
	volcLocalCodeTTL         = 5 * time.Minute
	volcLocalCodeMaxTries    = 5
	volcLocalCodeRedisPrefix = "apiduo:sms:volc_local:v1:"
)

// isVolcCloudVerifyTemplate reports whether templateID is a legacy ST_ CN_OTP template.
func isVolcCloudVerifyTemplate(templateID string) bool {
	return strings.HasPrefix(strings.TrimSpace(templateID), "ST_")
}

type volcSendSMSRequest struct {
	SmsAccount    string `json:"SmsAccount"`
	Sign          string `json:"Sign"`
	TemplateID    string `json:"TemplateID"`
	PhoneNumbers  string `json:"PhoneNumbers"`
	TemplateParam string `json:"TemplateParam"`
}

func (s *volcSMSSender) sendViaOrdinarySMS(ctx context.Context, in SMSVerifySendInput) error {
	if err := s.Ready(); err != nil {
		return err
	}
	code, err := generate6DigitSecureCode()
	if err != nil {
		return err
	}
	paramBytes, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return err
	}
	phone := phoneNumberDigits(in.PhoneE164)
	body := volcSendSMSRequest{
		SmsAccount:    s.smsAccount,
		Sign:          s.sign,
		TemplateID:    strings.TrimSpace(s.templateID),
		PhoneNumbers:  phone,
		TemplateParam: string(paramBytes),
	}

	raw, status, err := volcCallAPI(ctx, s.cred, s.endpoint, "SendSms", body)
	if err != nil {
		return fmt.Errorf("volc send network error: %w", err)
	}
	if status != 200 {
		return fmt.Errorf("Volc 发送失败 (HTTP %d)", status)
	}
	if meta, mErr := volcParseResponseMeta(raw); mErr == nil && meta != nil {
		commonSafeLog("Volc SendSms failed code=%s msg=%s", meta.Code, meta.Message)
		return fmt.Errorf("Volc 发送失败 (%s: %s)", meta.Code, meta.Message)
	}
	var out struct {
		Result json.RawMessage `json:"Result"`
	}
	if uErr := json.Unmarshal(raw, &out); uErr != nil || len(out.Result) == 0 {
		return errors.New("Volc 发送返回异常")
	}
	var resObj struct {
		MessageID json.RawMessage `json:"MessageID"`
	}
	if json.Unmarshal(out.Result, &resObj) != nil || len(resObj.MessageID) == 0 {
		return errors.New("Volc 发送未返回 MessageID")
	}
	var ids []string
	if json.Unmarshal(resObj.MessageID, &ids) == nil && len(ids) > 0 && ids[0] != "" {
		// Persist local code ONLY after Volc confirmed send success.
		if err := storeVolcLocalCode(ctx, s.sceneForScheme(in.SchemeName), phone, code); err != nil {
			return err
		}
		return nil
	}
	return errors.New("Volc 发送未成功（MessageID 为空）")
}

func (s *volcSMSSender) checkViaOrdinarySMS(ctx context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult {
	if err := s.Ready(); err != nil {
		return SMSVerifyCheckResult{Err: err}
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return SMSVerifyCheckResult{Pass: false, Code: "EMPTY"}
	}
	scene := s.sceneForScheme(schemeName)
	phone := phoneNumberDigits(phoneE164)
	pass, codeResult, err := verifyVolcLocalCode(ctx, scene, phone, code)
	if err != nil {
		// Store failure returns Err -> caller's upstream handler does not burn user attempts
		// (or retries transiently); never return Err from user code mismatch.
		return SMSVerifyCheckResult{Err: err}
	}
	return SMSVerifyCheckResult{Pass: pass, Code: codeResult}
}

func generate6DigitSecureCode() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	v := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) % 1000000
	return fmt.Sprintf("%06d", v), nil
}

func volcLocalCodeHMAC(secret, code string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func volcLocalCodeRedisKey(scene, phone string) string {
	h := sha256.Sum256([]byte(scene + "|" + phone))
	return volcLocalCodeRedisPrefix + hex.EncodeToString(h[:])
}

// Lua script for atomic verification attempt counting + one-time consumption.
// KEYS[1] = key
// ARGV[1] = code HMAC hex
// ARGV[2] = max tries (integer string)
// Returns:
//
//	 1 -> PASS (deleted)
//	 0 -> MISMATCH (attempts incremented)
//	-1 -> EXPIRED (missing or exhausted, key deleted)
const volcLocalCheckLua = `
local raw = redis.call("GET", KEYS[1])
if not raw then
  return -1
end
local parts = {}
for p in string.gmatch(raw, "([^|]+)") do
  table.insert(parts, p)
end
if #parts < 2 then
  redis.call("DEL", KEYS[1])
  return -1
end
local used = tonumber(parts[2]) or 0
if used >= tonumber(ARGV[2]) then
  redis.call("DEL", KEYS[1])
  return -1
end
if parts[1] == ARGV[1] then
  redis.call("DEL", KEYS[1])
  return 1
end
used = used + 1
local ttl = redis.call("TTL", KEYS[1])
if ttl <= 0 then ttl = 60 end
if used >= tonumber(ARGV[2]) then
  redis.call("DEL", KEYS[1])
  return -1
end
redis.call("SET", KEYS[1], parts[1] .. "|" .. tostring(used), "EX", ttl)
return 0
`

func storeVolcLocalCode(ctx context.Context, scene, phone, code string) error {
	secret := strings.TrimSpace(common.CryptoSecret)
	if secret == "" {
		secret = strings.TrimSpace(common.SessionSecret)
	}
	if secret == "" {
		return errors.New("server secret missing for SMS code hashing")
	}
	h := volcLocalCodeHMAC(secret, code)
	key := volcLocalCodeRedisKey(scene, phone)

	if common.RedisEnabled && common.RDB != nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := common.RDB.Set(cctx, key, h+"|0", volcLocalCodeTTL).Err(); err != nil {
			// Never silently fall back to per-instance memory when Redis is configured:
			// another replica could not verify a code stored only in this process's RAM.
			return errors.New("sms verification store temporarily unavailable")
		}
		return nil
	}
	storeLocalMemoryCode(key, h, time.Now().Add(volcLocalCodeTTL))
	return nil
}

func verifyVolcLocalCode(ctx context.Context, scene, phone, code string) (bool, string, error) {
	secret := strings.TrimSpace(common.CryptoSecret)
	if secret == "" {
		secret = strings.TrimSpace(common.SessionSecret)
	}
	h := volcLocalCodeHMAC(secret, code)
	key := volcLocalCodeRedisKey(scene, phone)

	if common.RedisEnabled && common.RDB != nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		val, err := common.RDB.Eval(cctx, volcLocalCheckLua, []string{key}, h, fmt.Sprint(volcLocalCodeMaxTries)).Int()
		if err == nil {
			switch val {
			case 1:
				return true, "PASS", nil
			case 0:
				return false, "MISMATCH", nil
			default:
				return false, "EXPIRED", nil
			}
		}
		// Redis transient failure: surface Err (does NOT burn user flow attempts).
		return false, "", errors.New("sms verification store temporarily unavailable")
	}

	return checkLocalMemoryCode(key, h, time.Now())
}

type localVolcCodeEntry struct {
	hash      string
	used      int
	expiresAt time.Time
}

var localVolcCodeStore = struct {
	sync.Mutex
	m map[string]localVolcCodeEntry
}{m: make(map[string]localVolcCodeEntry)}

func storeLocalMemoryCode(key, hash string, exp time.Time) {
	localVolcCodeStore.Lock()
	defer localVolcCodeStore.Unlock()
	if len(localVolcCodeStore.m) > 10000 {
		now := time.Now()
		for k, v := range localVolcCodeStore.m {
			if now.After(v.expiresAt) {
				delete(localVolcCodeStore.m, k)
			}
		}
	}
	localVolcCodeStore.m[key] = localVolcCodeEntry{hash: hash, used: 0, expiresAt: exp}
}

func checkLocalMemoryCode(key, hash string, now time.Time) (bool, string, error) {
	localVolcCodeStore.Lock()
	defer localVolcCodeStore.Unlock()
	e, ok := localVolcCodeStore.m[key]
	if !ok || now.After(e.expiresAt) || e.used >= volcLocalCodeMaxTries {
		delete(localVolcCodeStore.m, key)
		return false, "EXPIRED", nil
	}
	if hmac.Equal([]byte(e.hash), []byte(hash)) {
		delete(localVolcCodeStore.m, key)
		return true, "PASS", nil
	}
	e.used++
	if e.used >= volcLocalCodeMaxTries {
		delete(localVolcCodeStore.m, key)
		return false, "EXPIRED", nil
	}
	localVolcCodeStore.m[key] = e
	return false, "MISMATCH", nil
}
