package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type cacheQuotaResult int

const (
	cacheQuotaInsufficient cacheQuotaResult = iota
	cacheQuotaOK
	cacheQuotaMiss
)

const userQuotaReserveScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
local quota = tonumber(redis.call('HGET', KEYS[1], 'Quota'))
if quota == nil or quota < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'Quota', -tonumber(ARGV[1]))
return 1`

const userQuotaDeltaScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'Quota', ARGV[1])
return 1`

const tokenQuotaReserveScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
local remain = tonumber(redis.call('HGET', KEYS[1], 'RemainQuota'))
if remain == nil or remain < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', -tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

const tokenQuotaDeltaScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', -tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

func quotaResultFromLua(result int, err error) (cacheQuotaResult, error) {
	if err != nil {
		return cacheQuotaMiss, err
	}
	switch result {
	case 1:
		return cacheQuotaOK, nil
	case 0:
		return cacheQuotaInsufficient, nil
	default:
		return cacheQuotaMiss, nil
	}
}

func cacheTryReserveUserQuota(userID int, amount int64) (cacheQuotaResult, error) {
	// APIDUO:wallet-sync:BEGIN
	result, err := common.RDB.Eval(context.Background(), tokenQuotaEpochGuard+userQuotaReserveScript+tokenQuotaRemember,
		[]string{getUserCacheKey(userID)}, amount, userID, userCacheSchemaVersion, tokenQuotaBoot, tokenQuotaOperation()).Int()
	// APIDUO:wallet-sync:END
	return quotaResultFromLua(result, err)
}

func cacheApplyUserQuotaDelta(userID int, delta int64) (cacheQuotaResult, error) {
	// APIDUO:wallet-sync:BEGIN
	result, err := common.RDB.Eval(context.Background(), tokenQuotaEpochGuard+userQuotaDeltaScript+tokenQuotaRemember,
		[]string{getUserCacheKey(userID)}, delta, userID, userCacheSchemaVersion, tokenQuotaBoot, tokenQuotaOperation()).Int()
	// APIDUO:wallet-sync:END
	return quotaResultFromLua(result, err)
}

func cacheTryReserveTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	// APIDUO:token-quota-epoch:BEGIN
	result, err := common.RDB.Eval(context.Background(), tokenQuotaEpochGuard+tokenQuotaReserveScript+tokenQuotaRemember,
		[]string{getTokenCacheKey(key)}, amount, id, common.GetTimestamp(), quotaEpoch(id), tokenQuotaOperation()).Int()
	// APIDUO:token-quota-epoch:END
	return quotaResultFromLua(result, err)
}

func cacheApplyTokenQuotaDelta(id int, key string, delta int64) (cacheQuotaResult, error) {
	// APIDUO:token-quota-epoch:BEGIN
	result, err := common.RDB.Eval(context.Background(), tokenQuotaEpochGuard+tokenQuotaDeltaScript+tokenQuotaRemember,
		[]string{getTokenCacheKey(key)}, delta, id, common.GetTimestamp(), quotaEpoch(id), tokenQuotaOperation()).Int()
	// APIDUO:token-quota-epoch:END
	return quotaResultFromLua(result, err)
}

// persistUserQuotaDelta 把已在缓存侧预扣成功的增量落库；批量模式下入队，
// 直写模式下要求行存在（用户已删除时报错，交由调用方补偿缓存）。
func persistUserQuotaDelta(id int, delta int) error {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, delta)
		return nil
	}
	// APIDUO:ws-reserve:BEGIN
	db, receipt := trackedQuotaWrite()
	result := db.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", delta))
	// APIDUO:ws-reserve:END
	if result.Error != nil {
		// APIDUO:ws-reserve:BEGIN
		return receipt.outcome(result)
		// APIDUO:ws-reserve:END
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func persistTokenQuotaDelta(id int, delta int) error {
	// APIDUO:token-cache:BEGIN
	if delta == 0 {
		return nil
	}
	if common.BatchUpdateEnabled && !tokenBatchesClosing.Load() {
		// APIDUO:token-cache:END
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
		return nil
	}
	// APIDUO:ws-reserve:BEGIN
	db, receipt := trackedQuotaWrite()
	// APIDUO:ws-reserve:END
	// APIDUO:ws-reserve:BEGIN
	result := db.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]any{
			"remain_quota":  gorm.Expr("remain_quota + ?", delta),
			"used_quota":    gorm.Expr("used_quota - ?", delta),
			"accessed_time": common.GetTimestamp(),
		},
	)
	// APIDUO:ws-reserve:END
	if result.Error != nil {
		// APIDUO:ws-reserve:BEGIN
		return receipt.outcome(result)
		// APIDUO:ws-reserve:END
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func reserveUserQuotaDB(id int, quota int) (bool, error) {
	// APIDUO:ws-reserve:BEGIN
	db, receipt := trackedQuotaWrite()
	result := db.Model(&User{}).
		Where("id = ? AND quota >= ?", id, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	return result.Error == nil && result.RowsAffected == 1, receipt.outcome(result)
	// APIDUO:ws-reserve:END
}

func reserveTokenQuotaDB(id int, quota int) (bool, error) {
	// APIDUO:ws-reserve:BEGIN
	db, receipt := trackedQuotaWrite()
	result := db.Model(&Token{}).
		Where("id = ? AND remain_quota >= ?", id, quota).
		Updates(map[string]any{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		})
	return result.Error == nil && result.RowsAffected == 1, receipt.outcome(result)
	// APIDUO:ws-reserve:END
}

// TryReserveUserQuota atomically checks and deducts a user's wallet quota.
// 缓存命中时以缓存余额为准（避免批量模式下过期的数据库余额放大并发超扣）；
// Redis 异常或水合失败时降级为数据库条件更新，保证服务可用。
func TryReserveUserQuota(id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	// APIDUO:wallet-handoff:BEGIN
	guard := walletLock(id)
	guard.Lock()
	defer guard.Unlock()
	if err := walletReadyLocked(id); err != nil {
		if walletDBOnlyAllowed(id) && !errors.Is(err, ErrUserAuthCachePending) {
			return reserveUserQuotaDB(id, quota)
		}
		return false, err
	}
	if !common.RedisEnabled {
		if walletDelta(id) != 0 {
			if err := flushWalletLocked(context.Background(), id, 0, 0); err != nil {
				return false, err
			}
		}
		return reserveUserQuotaDB(id, quota)
	}
	// APIDUO:wallet-handoff:END
	result, err := cacheTryReserveUserQuota(id, int64(quota))
	if err == nil && result == cacheQuotaMiss {
		// APIDUO:wallet-handoff:BEGIN
		if _, hydrateErr := getUserCacheLocked(id); hydrateErr == nil {
			// APIDUO:wallet-handoff:END
			result, err = cacheTryReserveUserQuota(id, int64(quota))
		}
	}
	if err != nil || result == cacheQuotaMiss {
		// APIDUO:wallet-handoff:BEGIN
		walletRebuild.Store(id, walletDBOnly)
		if walletDelta(id) != 0 {
			return false, common.NewMessage("Conflict")
		}
		// APIDUO:wallet-handoff:END
		if err != nil {
			common.SysLog(common.LogText("user quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		return reserveUserQuotaDB(id, quota)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	if err = persistUserQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheApplyUserQuotaDelta(id, int64(quota))
		// APIDUO:wallet-sync:BEGIN
		if !errors.Is(err, gorm.ErrRecordNotFound) || compensateErr != nil || compensated != cacheQuotaOK {
			walletRebuild.Store(id, walletNeedsVerification)
		}
		// APIDUO:wallet-sync:END
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved user quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}

// TryReserveTokenQuota atomically checks and deducts a token quota. Unlimited
// tokens skip the balance check but still update remain/used accounting.
func TryReserveTokenQuota(id int, key string, quota int, unlimited bool) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	// APIDUO:token-cache:BEGIN
	if unlimited && id <= 0 {
		return true, nil
	}
	guard := tokenStateLock(id)
	guard.Lock()
	defer guard.Unlock()
	if err := reconcileTokenLocked(id); err != nil {
		return false, priorTokenBatchError(id, err)
	}
	if unlimited {
		err := applyTokenQuotaLocked(id, key, -quota)
		return err == nil, err
	}
	if !common.RedisEnabled || tokenBatchesClosing.Load() {
		if err := flushTokenQuotaLocked(context.Background(), id); err != nil {
			return false, priorTokenBatchError(id, err)
		}
		distrustTokenQuota(id)
		return reserveTokenQuotaDB(id, quota)
	}
	// APIDUO:token-cache:END

	result, err := cacheTryReserveTokenQuota(id, key, int64(quota))
	if err == nil && result == cacheQuotaMiss {
		// APIDUO:token-cache:BEGIN
		if _, hydrateErr := hydrateTokenLocked(id, key, nil); hydrateErr == nil {
			// APIDUO:token-cache:END
			result, err = cacheTryReserveTokenQuota(id, key, int64(quota))
		}
	}
	if err != nil || result == cacheQuotaMiss {
		// APIDUO:token-cache:BEGIN
		// 未执行和结果未知均须隔离旧代次；仅主库条件扣减可以决定降级请求是否成功。
		distrustTokenQuota(id)
		if err := flushTokenQuotaLocked(context.Background(), id); err != nil {
			return false, priorTokenBatchError(id, err)
		}
		// APIDUO:token-cache:END
		if err != nil {
			common.SysLog(common.LogText("token quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		return reserveTokenQuotaDB(id, quota)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	// APIDUO:billing-close:BEGIN
	if common.BatchUpdateEnabled && !tokenBatchesClosing.Load() {
		rememberTokenBatchLocked(id, key)
	}
	// APIDUO:billing-close:END
	if err = persistTokenQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheApplyTokenQuotaDelta(id, key, int64(quota))
		// APIDUO:token-cache:BEGIN
		if !errors.Is(err, gorm.ErrRecordNotFound) || compensateErr != nil || compensated != cacheQuotaOK {
			distrustTokenQuota(id)
		}
		// APIDUO:token-cache:END
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved token quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}
