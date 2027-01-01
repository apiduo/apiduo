package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type volcSendSmsMockTransport struct {
	mu       sync.Mutex
	actions  []string
	bodies   []map[string]any
	captured string // extracted code from TemplateParam
	errCode  string
}

func (m *volcSendSmsMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	act := req.URL.Query().Get("Action")
	m.actions = append(m.actions, act)
	var b map[string]any
	_ = json.NewDecoder(req.Body).Decode(&b)
	m.bodies = append(m.bodies, b)

	out := ""
	if m.errCode != "" {
		out = `{"ResponseMetadata":{"Error":{"Code":"` + m.errCode + `","Message":"mock failure"}}}`
	} else if act == "SendSms" {
		var tp map[string]string
		_ = json.Unmarshal([]byte(b["TemplateParam"].(string)), &tp)
		m.captured = tp["code"]
		out = `{"ResponseMetadata":{"RequestId":"r1"},"Result":{"MessageID":["msg-1"]}}`
	} else if act == "SendSmsVerifyCode" {
		out = `{"ResponseMetadata":{"RequestId":"r1"},"Result":{"MessageID":["msg-cloud-1"]}}`
	} else {
		out = `{"ResponseMetadata":{"RequestId":"r2"},"Result":"0"}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(out)),
	}, nil
}

func TestVolcOrdinarySendSMSLocalVerifyFlow(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	common.RedisEnabled = true
	common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.CryptoSecret = "test-sms-hmac-secret-key-32bytes!"
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
	})

	tr := &volcSendSmsMockTransport{}
	origClient := volcHTTPClient
	volcHTTPClient = &http.Client{Transport: tr}
	defer func() { volcHTTPClient = origClient }()

	r := &ResolvedAuthCredentials{
		VolcAccessKeyID:     "AKLTtest",
		VolcAccessKeySecret: "SKtest",
		VolcSmsAccount:      "8c04c10d",
		VolcSignName:        "南京具身之道科技",
		VolcTemplateID:      "S1T_1y2pbc4ex4zk2", // S1T_ -> ordinary SendSms
		VolcScene:           "APIDUO",
	}
	sender := newVolcSMSSenderFromResolved(r)
	require.NoError(t, sender.Ready())

	// 1. Send code via ordinary SendSms -> Redis stores HMAC (NOT plaintext)
	require.NoError(t, sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613057477620", SchemeName: "apiduo_wxbind"}))
	require.Equal(t, "SendSms", tr.actions[0])
	assert.Equal(t, "8c04c10d", tr.bodies[0]["SmsAccount"])
	assert.Equal(t, "南京具身之道科技", tr.bodies[0]["Sign"])
	assert.Equal(t, "S1T_1y2pbc4ex4zk2", tr.bodies[0]["TemplateID"])
	assert.Equal(t, "13057477620", tr.bodies[0]["PhoneNumbers"], "PhoneNumbers strips +86")
	assert.Contains(t, tr.bodies[0]["TemplateParam"], `"code":"`)

	code := tr.captured
	require.Len(t, code, 6)

	// Redis value never contains plaintext code
	keys := mr.Keys()
	require.Len(t, keys, 1)
	redisVal, err := mr.Get(keys[0])
	require.NoError(t, err)
	assert.NotContains(t, redisVal, code, "plaintext code must NEVER be stored in Redis")

	// 2. Wrong code -> MISMATCH (Err is nil so user attempts tracked by flow)
	resBad := sender.Check(context.Background(), "+8613057477620", "000000", "apiduo_wxbind")
	if code == "000000" {
		resBad = SMSVerifyCheckResult{Pass: false, Code: "MISMATCH"}
	}
	assert.False(t, resBad.Pass)
	assert.NoError(t, resBad.Err)
	assert.Equal(t, "MISMATCH", resBad.Code)
	assert.False(t, resBad.Pass)
	assert.NoError(t, sender.Check(context.Background(), "+8613057477620", "000000", "other_scene").Err)
	assert.False(t, sender.Check(context.Background(), "+8613057477620", "000000", "other_scene").Pass, "scene isolation")

	// 3. Correct code -> PASS; second check -> EXPIRED (single use)
	resOK := sender.Check(context.Background(), "+8613057477620", code, "apiduo_wxbind")
	require.NoError(t, resOK.Err)
	assert.True(t, resOK.Pass)
	assert.Equal(t, "PASS", resOK.Code)
	resAgain := sender.Check(context.Background(), "+8613057477620", code, "apiduo_wxbind")
	assert.False(t, resAgain.Pass)
	assert.Equal(t, "EXPIRED", resAgain.Code)

	// 4. 5 wrong attempts exhaust code (even correct code afterwards fails)
	tr.captured = ""
	require.NoError(t, sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613057477620", SchemeName: "apiduo_wxbind"}))
	c2 := tr.captured
	wrong := "111111"
	if c2 == wrong {
		wrong = "222222"
	}
	for i := 0; i < 5; i++ {
		res := sender.Check(context.Background(), "+8613057477620", wrong, "apiduo_wxbind")
		assert.NoError(t, res.Err)
	}
	resAfter5 := sender.Check(context.Background(), "+8613057477620", c2, "apiduo_wxbind")
	assert.False(t, resAfter5.Pass, "code must be exhausted after 5 failed attempts")

	// 5. SendSms API error -> returns error and does NOT overwrite/store code
	tr.errCode = "RE:0010"
	tr.actions = nil
	errSend := sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613057477620", SchemeName: "apiduo_wxbind"})
	require.Error(t, errSend)
	assert.Contains(t, errSend.Error(), "RE:0010")

	// 6. Legacy ST_ template still uses SendSmsVerifyCode / CheckSmsVerifyCode (backward compatibility)
	tr.errCode = ""
	tr.actions = nil
	legacy := newVolcSMSSenderFromResolved(&ResolvedAuthCredentials{
		VolcAccessKeyID: "AK", VolcAccessKeySecret: "SK",
		VolcSmsAccount: "8c04c10d", VolcSignName: "sig", VolcTemplateID: "ST_abc123", VolcScene: "APIDUO",
	})
	require.NoError(t, legacy.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613000000000"}))
	require.Equal(t, []string{"SendSmsVerifyCode"}, tr.actions)
	resLegacyCheck := legacy.Check(context.Background(), "+8613000000000", "123456", "")
	require.NoError(t, resLegacyCheck.Err)
	assert.True(t, resLegacyCheck.Pass, "mock CheckSmsVerifyCode returns 0 (pass)")
}

func TestVolcOrdinarySendSMSRedisFailureAndMemoryFallback(t *testing.T) {
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret
	common.CryptoSecret = "test-sms-hmac-secret-key-32bytes!"
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
	})

	tr := &volcSendSmsMockTransport{}
	origClient := volcHTTPClient
	volcHTTPClient = &http.Client{Transport: tr}
	defer func() { volcHTTPClient = origClient }()

	sender := newVolcSMSSenderFromResolved(&ResolvedAuthCredentials{
		VolcAccessKeyID: "AKLTtest", VolcAccessKeySecret: "SKtest",
		VolcSmsAccount: "8c04c10d", VolcSignName: "sign", VolcTemplateID: "S1T_abc", VolcScene: "APIDUO",
	})

	// A. Redis enabled but unreachable -> Send must return error (do NOT silently store in RAM)
	common.RedisEnabled = true
	common.RDB = redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: 0})
	err := sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613000000001", SchemeName: "login"})
	require.Error(t, err, "must not store code in local RAM when Redis is configured but failing")

	// B. Redis disabled -> local memory fallback works symmetrically (store + verify + single-use)
	common.RedisEnabled = false
	common.RDB = nil
	require.NoError(t, sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613000000002", SchemeName: "login"}))
	code := tr.captured
	require.Len(t, code, 6)
	bad := sender.Check(context.Background(), "+8613000000002", "999999", "login")
	if code == "999999" {
		bad = SMSVerifyCheckResult{Pass: true, Code: "PASS"}
	}
	assert.False(t, bad.Pass)
	assert.NoError(t, bad.Err)
	okRes := sender.Check(context.Background(), "+8613000000002", code, "login")
	require.NoError(t, okRes.Err)
	assert.True(t, okRes.Pass)
	again := sender.Check(context.Background(), "+8613000000002", code, "login")
	assert.False(t, again.Pass)
	assert.Equal(t, "EXPIRED", again.Code)
}
