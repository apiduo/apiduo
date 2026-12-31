package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoWFallbackEnforcesSignedDifficultyAndBurnsChallenge(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRDB, prevRedis := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	defer func() {
		common.RDB, common.RedisEnabled = prevRDB, prevRedis
	}()
	t.Setenv("APIDUO_PHONE_PEPPER", "test-pepper-pow-signed-bits-32-byte")
	t.Setenv("ALIYUN_CAPTCHA_SCENE_ID", "")
	serviceInvalidateForPoWTest()
	defer serviceInvalidateForPoWTest()

	// SceneId unset -> 20 bits issued.
	token, bits, err := IssuePoWForDegraded("203.0.113.9")
	require.NoError(t, err)
	assert.Equal(t, 20, bits)

	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[0])
	require.NoError(t, err)

	// Find a nonce that passes ONLY 16 bits (fails 20 bits) — must be REJECTED by verifier.
	var weakNonce string
	for i := 0; i < 2000000; i++ {
		n := strconv.Itoa(i)
		d := sha256.Sum256([]byte(string(raw) + ":" + n))
		if hasLeadingZeroBits(d[:], 16) && !hasLeadingZeroBits(d[:], 20) {
			weakNonce = n
			break
		}
	}
	require.NotEmpty(t, weakNonce)
	assert.ErrorIs(t, verifyPoWFallback(context.Background(), token, weakNonce, "203.0.113.9", 20), ErrPowRequired)

	// Valid 20-bit nonce passes once and is burned on replay.
	strongNonce := solveTestPoW(string(raw), 20)
	require.NotEmpty(t, strongNonce)
	assert.NoError(t, verifyPoWFallback(context.Background(), token, strongNonce, "203.0.113.9", 20))
	assert.ErrorIs(t, verifyPoWFallback(context.Background(), token, strongNonce, "203.0.113.9", 20), ErrPowRequired, "PoW replay must fail")

	// Tampered bits in payload must fail HMAC signature check.
	fields := strings.Split(string(raw), "|")
	tampered := fmt.Sprintf("%s|%s|%s|%d", fields[0], fields[1], fields[2], 16)
	tokTampered := base64.RawURLEncoding.EncodeToString([]byte(tampered)) + "." + strings.Split(token, ".")[1]
	assert.ErrorIs(t, verifyPoWFallback(context.Background(), tokTampered, strongNonce, "203.0.113.9", 16), ErrPowRequired)

	// SceneId configured -> tightened 22 bits issued.
	t.Setenv("ALIYUN_CAPTCHA_SCENE_ID", "scene-test-123")
	serviceInvalidateForPoWTest()
	_, bits2, err := IssuePoWForDegraded("203.0.113.9")
	require.NoError(t, err)
	assert.Equal(t, 22, bits2)

	// SceneId missing -> markPoWFallbackActive tightens IP hourly SMS limit 20 -> 5.
	mr.FlushAll()
	powStateCacheMu.Lock()
	powStateCacheExp = time.Time{}
	powStateCacheVal = false
	powStateCacheMu.Unlock()
	t.Setenv("ALIYUN_CAPTCHA_SCENE_ID", "")
	serviceInvalidateForPoWTest()
	assert.Equal(t, 20, SMSIPHourlyLimit(context.Background()), "before any PoW fallback event IP limit stays 20")
	markPoWFallbackActive(context.Background())
	assert.Equal(t, 5, SMSIPHourlyLimit(context.Background()), "PoW fallback mode must tighten IP hourly SMS cap to 5")
	_ = hmac.New(sha256.New, nil)
	_ = hex.EncodeToString
}

func serviceInvalidateForPoWTest() {
	InvalidateAuthCredentialsCache()
}

func solveTestPoW(raw string, bits int) string {
	for i := 0; i < 50000000; i++ {
		n := strconv.Itoa(i)
		d := sha256.Sum256([]byte(raw + ":" + n))
		if hasLeadingZeroBits(d[:], bits) {
			return n
		}
	}
	return ""
}

func TestReserveWechatPendingBindSMSQuotaAndRefund(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRDB, prevRedis := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	defer func() {
		common.RDB, common.RedisEnabled = prevRDB, prevRedis
	}()

	ctx := context.Background()
	rel, err := ReserveWechatPendingBindSMS(ctx, "PendQuota1", 3)
	require.NoError(t, err)
	// Immediate second send on same ticket hits cooldown.
	_, err2 := ReserveWechatPendingBindSMS(ctx, "PendQuota1", 3)
	assert.ErrorIs(t, err2, ErrSMSTooFrequent)
	// Release refunds counter so upstream send failure does NOT waste user's ticket quota.
	rel()

	// Simulate 3 successful sends separated by cooldown expiry.
	for i := 0; i < 3; i++ {
		mr.Del("sms:wxpend:cd:PendQuota1")
		rel, err := ReserveWechatPendingBindSMS(ctx, "PendQuota1", 3)
		require.NoError(t, err, "send %d", i+1)
		_ = rel
	}
	mr.Del("sms:wxpend:cd:PendQuota1")
	_, err = ReserveWechatPendingBindSMS(ctx, "PendQuota1", 3)
	assert.ErrorIs(t, err, ErrWechatBindSMSQuota)
}

func TestIsPhonePrefixBlockedAndNormalize(t *testing.T) {
	p, err := common.NormalizeBlockedPhonePrefixes([]string{"170, 171", "165;162", "170"})
	require.NoError(t, err)
	assert.Equal(t, []string{"162", "165", "170", "171"}, p)
	assert.True(t, IsPhonePrefixBlocked("+8617012345678", p))
	assert.True(t, IsPhonePrefixBlocked("+8616512345678", p))
	assert.False(t, IsPhonePrefixBlocked("+8613812345678", p))

	_, err = common.NormalizeBlockedPhonePrefixes([]string{"999"})
	assert.Error(t, err)
	_, err = common.NormalizeBlockedPhonePrefixes([]string{"12"})
	assert.Error(t, err)
}
