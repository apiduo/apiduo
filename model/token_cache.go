package model

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
)

func (token Token) cacheMAC() (string, error) {
	key := getTokenCacheKey(token.Key)
	token.Key = ""
	token.RemainQuota = 0
	token.UsedQuota = 0
	token.AccessedTime = 0
	if token.AllowIps != nil && *token.AllowIps == "" {
		token.AllowIps = nil
	}
	return authCacheMAC(key, struct {
		Token          Token
		AutoGroups     string
		CacheExpiresAt int64
		// APIDUO:token-quota-epoch:BEGIN
		QuotaEpoch string
	}{token, token.AutoGroups, token.CacheExpiresAt, token.QuotaEpoch})
	// APIDUO:token-quota-epoch:END
}

func getTokenCacheKey(key string) string {
	return fmt.Sprintf("token:%s", common.GenerateHMAC(key))
}

// The fence uses the cache key as its hash tag so cacheInitToken's script
// reads both keys from one slot on sharded Redis.
func getTokenCacheFenceKey(key string) string {
	return fmt.Sprintf("token:fence:{%s}", getTokenCacheKey(key))
}

func tokenCacheTTLSeconds() int {
	ttl := common.RedisKeyCacheSeconds()
	if ttl <= 0 {
		return 60
	}
	return ttl
}

// APIDUO:token-publication:BEGIN
// 删除时的短期退避仅减少冷读；即使提前过期，发布前也必须核对主库并持有有效票据。
// APIDUO:token-publication:END
const tokenCacheFenceSeconds = 10

// APIDUO:token-publication:BEGIN
// 先禁止水合，再同时撤销缓存与已签发的发布票据。
// APIDUO:token-publication:END
func invalidateTokenCacheForMutation(key string) error {
	if !common.RedisEnabled || key == "" {
		return nil
	}
	ctx := context.Background()
	err := common.RDB.Set(ctx, getTokenCacheFenceKey(key), 1, time.Duration(tokenCacheFenceSeconds)*time.Second).Err()
	if err != nil {
		return err
	}
	// APIDUO:token-publication:BEGIN
	return common.RDB.Del(ctx, getTokenCacheKey(key), tokenPublishKey(key)).Err()
	// APIDUO:token-publication:END
}

// cacheInitToken publishes database metadata when the hash is cold or fails
// verification. Existing quota counters survive repairs because pre-consume
// can update Redis before the database catches up; counters that are no
// longer integers are replaced from the snapshot.
// Returns 0 when fenced, 1 after initialization, or 2 for an existing hash.
func cacheInitToken(token Token) (int, error) {
	// APIDUO:token-publication:BEGIN
	if !common.RedisEnabled {
		return 0, nil
	}
	guard := tokenStateLock(token.Id)
	if !guard.TryLock() {
		return 0, nil
	}
	defer guard.Unlock()
	return hydrateTokenLocked(token.Id, token.Key, &token)
}

func publishTokenCache(token Token, ticket string) (int, error) {
	// APIDUO:token-publication:END
	if !common.RedisEnabled {
		return 0, nil
	}
	allowIps := ""
	if token.AllowIps != nil {
		allowIps = *token.AllowIps
	}
	cacheKey := getTokenCacheKey(token.Key)
	var existing Token
	readErr := common.RedisHGetObj(cacheKey, &existing)
	if readErr != nil {
		// Decoding stops at the first unreadable field, before CacheMAC.
		existing.CacheMAC, _ = common.RDB.HGet(context.Background(), cacheKey, "CacheMAC").Result()
	}
	existing.Key = token.Key
	existingMAC, macErr := existing.cacheMAC()
	repair := readErr != nil || macErr != nil || !validAuthCacheMAC(existingMAC, existing.CacheMAC, existing.CacheExpiresAt)
	// APIDUO:token-quota-epoch:BEGIN
	token.QuotaEpoch = quotaEpoch(token.Id)
	// APIDUO:token-quota-epoch:END
	token.CacheExpiresAt = time.Now().Add(time.Duration(tokenCacheTTLSeconds()) * time.Second).UnixMilli()
	mac, err := token.cacheMAC()
	if err != nil {
		return 0, err
	}
	const script = `
if redis.call('EXISTS', KEYS[2]) == 1 then
  return 0
end
local exists = redis.call('EXISTS', KEYS[1])
if exists == 1 and (ARGV[21] ~= 'true' or (redis.call('HGET', KEYS[1], 'CacheMAC') or '') ~= ARGV[22]) then
  redis.call('EXPIRE', KEYS[1], ARGV[18])
  return 2
end
redis.call('HDEL', KEYS[1], 'DeletedAt')
redis.call('HSET', KEYS[1],
  'Id', ARGV[1], 'UserId', ARGV[2], 'Status', ARGV[3], 'Name', ARGV[4],
  'CreatedTime', ARGV[5], 'ExpiredTime', ARGV[7],
  'UnlimitedQuota', ARGV[8], 'ModelLimitsEnabled', ARGV[9], 'ModelLimits', ARGV[10],
  'AllowIps', ARGV[11], 'Group', ARGV[12], 'CrossGroupRetry', ARGV[13],
  'AutoGroups', ARGV[14], 'AllowUserQuotaQuery', ARGV[17],
  'CacheExpiresAt', ARGV[19], 'CacheMAC', ARGV[20])
-- // APIDUO:token-publication:BEGIN
redis.call('HSET', KEYS[1], 'ModelMapping', ARGV[24], 'ModelMappingPassthrough', ARGV[25], 'QuotaEpoch', ARGV[26])
-- // APIDUO:token-publication:END
for _, counter in ipairs({{'AccessedTime', ARGV[6]}, {'RemainQuota', ARGV[15]}, {'UsedQuota', ARGV[16]}}) do
  if not string.match(redis.call('HGET', KEYS[1], counter[1]) or '', '^-?%d+$') then
    redis.call('HSET', KEYS[1], counter[1], counter[2])
  end
end
redis.call('EXPIRE', KEYS[1], ARGV[18])
if exists == 1 then
  return 2
end
return 1`

	// APIDUO:token-publication:BEGIN
	const guard = `
if redis.call('GET',KEYS[3]) ~= ARGV[23] then return 0 end
redis.call('DEL',KEYS[3])
if redis.call('HGET',KEYS[1],'QuotaEpoch') ~= ARGV[26] then redis.call('DEL',KEYS[1]) end
`
	return common.RDB.Eval(context.Background(), guard+script, []string{
		cacheKey, getTokenCacheFenceKey(token.Key), tokenPublishKey(token.Key),
		// APIDUO:token-publication:END
	},
		token.Id, token.UserId, token.Status, token.Name,
		token.CreatedTime, token.AccessedTime, token.ExpiredTime,
		strconv.FormatBool(token.UnlimitedQuota), strconv.FormatBool(token.ModelLimitsEnabled),
		token.ModelLimits, allowIps, token.Group, strconv.FormatBool(token.CrossGroupRetry),
		token.AutoGroups, token.RemainQuota, token.UsedQuota,
		strconv.FormatBool(token.AllowUserQuotaQuery),
		tokenCacheTTLSeconds(),
		// APIDUO:token-publication:BEGIN
		token.CacheExpiresAt, mac, strconv.FormatBool(repair), existing.CacheMAC, ticket,
		token.ModelMapping, strconv.FormatBool(token.ModelMappingPassthrough), token.QuotaEpoch,
	// APIDUO:token-publication:END
	).Int()
}

// cacheGetTokenByKey 从缓存读取 token；不完整的哈希（如仅有配额字段）会被拒绝。
func cacheGetTokenByKey(key string) (*Token, error) {
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	var token Token
	if err := common.RedisHGetObj(getTokenCacheKey(key), &token); err != nil {
		return nil, err
	}
	if token.Id <= 0 {
		return nil, fmt.Errorf("token cache is incomplete")
	}
	// APIDUO:token-quota-epoch:BEGIN
	if token.QuotaEpoch != quotaEpoch(token.Id) {
		return nil, fmt.Errorf("token quota requires calibration")
	}
	// APIDUO:token-quota-epoch:END
	token.Key = key
	mac, err := token.cacheMAC()
	if err != nil || !validAuthCacheMAC(mac, token.CacheMAC, token.CacheExpiresAt) {
		return nil, fmt.Errorf("token cache integrity check failed")
	}
	return &token, nil
}
