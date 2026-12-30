package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestSecurityRed2QuotaReleaseAfterRedisRecovery(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevEnabled, prevClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = prevEnabled, prevClient
		client.Close()
		localChannelKeyMu.Lock()
		delete(localChannelKeyReservations, 987654321)
		localChannelKeyMu.Unlock()
	})
	const uid = 987654321
	cfg := channelKeyGuardConfig{windowSec: 60, totalMax: 2, distinctMax: 2}
	now := time.Now()

	mr.SetError("ERR simulated redis outage")
	ok, err := evalChannelKeyQuotaReserve(uid, 1, cfg, now, "tok-local")
	require.NoError(t, err)
	require.True(t, ok)

	mr.SetError("")
	require.NoError(t, client.Ping(context.Background()).Err())
	releaseChannelKeyQuotaToken(uid, "tok-local")

	localChannelKeyMu.Lock()
	left := len(localChannelKeyReservations[uid])
	localChannelKeyMu.Unlock()
	require.Zero(t, left, "local fallback slot must be released after Redis recovers")
}

func TestSecurityRed2PeekDoesNotExtendRedisTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevEnabled, prevClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = prevEnabled, prevClient
		client.Close()
	})
	t.Setenv("APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC", "60")
	t.Setenv("APIDUO_CHANNEL_KEY_CALL_LIMIT", "2")
	t.Setenv("APIDUO_CHANNEL_KEY_DISTINCT_LIMIT", "1")
	const uid = 987654322
	key := channelKeyQuotaRedisPrefix + "987654322:reservations"
	ok, err := evalChannelKeyQuotaReserve(uid, 1, channelKeyGuardSettings(), time.Now(), "existing")
	require.NoError(t, err)
	require.True(t, ok)
	mr.FastForward(5 * time.Second)
	before := mr.TTL(key)
	require.NoError(t, PeekChannelKeyViewQuota(uid, 1))
	require.Equal(t, before, mr.TTL(key))
}

func TestSecurityRed2IPBindingFailClosedOnMissingData(t *testing.T) {
	t.Setenv("APIDUO_CHANNEL_KEY_IP_BIND_ENABLED", "true")
	prev := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = prev }()
	require.ErrorIs(t, ValidateChannelKeySessionIP(0, "", "1.2.3.4"), ErrChannelKeyViewIPChanged)
	require.ErrorIs(t, ValidateChannelKeySessionIP(0, "sid-x", ""), ErrChannelKeyViewIPChanged)
	require.NoError(t, ValidateChannelKeySessionIP(0, "pat:12", ""))
}

func TestSecurityRed2ProtectedFetchBlocksIPv6TransitionAndTrailingDot(t *testing.T) {
	blocked := []string{
		"http://[::127.0.0.1]/",
		"http://[::7f00:1]/",
		"http://[0:0:0:0:0:0:7f00:1]/",
		"http://[64:ff9b:1::7f00:1]/",
		"http://[64:ff9b:1::a9fe:a9fe]/latest/meta-data/",
		"http://[2002:7f00:1::]/",
		"http://[2002:a9fe:a9fe::]/latest/meta-data/",
		"http://127.0.0.1./",
		"http://169.254.169.254./latest/meta-data/",
	}
	for _, u := range blocked {
		_, err := FetchProtectedAdminHTTPResponse(context.Background(), u, time.Second, 1024)
		require.ErrorIs(t, err, ErrProtectedFetchBlockedURL, u)
	}
}
