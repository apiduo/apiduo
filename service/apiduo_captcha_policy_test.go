package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubCaptchaVerifier struct {
	pass  bool
	code  string
	err   error
	cid   string
	calls int
}

func (s *stubCaptchaVerifier) VerifyIntelligentCaptcha(ctx context.Context, param, sceneID string) (bool, string, string, error) {
	s.calls++
	return s.pass, s.code, s.cid, s.err
}

func TestCaptchaNeverFallsBackToPowOnBusinessRejection(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRDB, prevRedis := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	defer func() {
		common.RDB, common.RedisEnabled = prevRDB, prevRedis
	}()

	// 1) SceneId configured + F002 (missing/empty captcha param) + valid PoW supplied -> must STILL reject, not PoW fallback!
	t.Setenv("ALIYUN_CAPTCHA_SCENE_ID", "scene-1")
	t.Setenv("APIDUO_PHONE_PEPPER", "pepper-32-bytes-long-for-pow-test!!")
	stub := &stubCaptchaVerifier{pass: false, code: "F002"}
	orig := defaultCaptchaVerifier
	defaultCaptchaVerifier = stub
	defer func() { defaultCaptchaVerifier = orig }()

	// Solve a valid PoW for client IP to prove that even a valid PoW cannot bypass F002.
	token, diff, err := IssuePoWForDegraded("127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, ipPowDifficultyTightened(), diff)
	powNonce := findPoWNonceForTest(token, diff)
	require.NotEmpty(t, powNonce)
	require.NoError(t, verifyPoWFallback(context.Background(), token, powNonce, "127.0.0.1", diff))

	// Fresh PoW for F002 attempt
	token2, diff2, _ := IssuePoWForDegraded("127.0.0.1")
	powNonce2 := findPoWNonceForTest(token2, diff2)
	err = VerifyActionCaptcha(context.Background(), "", token2, powNonce2, "127.0.0.1")
	assert.True(t, errors.Is(err, ErrCaptchaRejected), "F002 business rejection must never fall back to PoW, got %v", err)

	// 2) Explicit T001 passes once and dedups CertifyID.
	stub = &stubCaptchaVerifier{pass: true, code: "T001", cid: "cert-abc-1"}
	defaultCaptchaVerifier = stub
	assert.NoError(t, VerifyActionCaptcha(context.Background(), "param1", "", "", "127.0.0.1"))
	// Replay same CertifyID rejected
	assert.True(t, errors.Is(
		VerifyActionCaptcha(context.Background(), "param1-replay", "", "", "127.0.0.1"),
		ErrCaptchaRejected,
	))

	// 3) T005 (console test mode) DOES trigger PoW fallback (requires valid PoW at issued difficulty).
	stub = &stubCaptchaVerifier{pass: false, code: "T005"}
	defaultCaptchaVerifier = stub
	token3, diff3, _ := IssuePoWForDegraded("127.0.0.1")
	powNonce3 := findPoWNonceForTest(token3, diff3)
	assert.NoError(t, VerifyActionCaptcha(context.Background(), "param-t005", token3, powNonce3, "127.0.0.1"))
}

func findPoWNonceForTest(token string, bits int) string {
	for i := 0; i < 20000000; i++ {
		nonce := string(rune('a'+i%26)) + string(rune('0'+i%10)) + string(rune('A'+i%26)) + itoaForTest(i)
		raw := decodeTokenRawForTest(token)
		d := sha256SumForTest(raw + ":" + nonce)
		if hasLeadingZeroBits(d[:], bits) {
			return nonce
		}
	}
	return ""
}

func itoaForTest(n int) string { return strconv.Itoa(n) }

func decodeTokenRawForTest(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return ""
	}
	b, _ := base64.RawURLEncoding.DecodeString(parts[0])
	return string(b)
}

func sha256SumForTest(s string) [32]byte {
	return sha256.Sum256([]byte(s))
}
