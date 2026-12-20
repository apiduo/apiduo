package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const codingGateBootstrapKey = "coding:v4:gate:bootstrap"

func codingLegacyWindowKeys(sid int) []string {
	var legacy []string
	for i, key := range codingPlanWindowAllKeys(sid) {
		if i < 6 {
			legacy = append(legacy, strings.Replace(key, ":v4:", ":v1:", 1), strings.Replace(key, ":v4:", ":v2:", 1))
		}
		legacy = append(legacy, strings.Replace(key, ":v4:", ":v3:", 1))
	}
	return append(legacy, fmt.Sprintf("coding:v3:window:short:rev:%d", sid), fmt.Sprintf("coding:v3:window:long:rev:%d", sid))
}

// v4 切换不可直接回滚。永久占住 v1/v2/v3 引导锁并撤销旧版准入。
// 切版前需排空旧进程，两个版本不能同时消费同一主库的补偿和恢复队列。
var codingGateFenceLegacyScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return redis.error_reply('gate bootstrap lock lost') end
redis.call('SET', KEYS[2], 'v4')
redis.call('SET', KEYS[4], 'v4')
redis.call('SET', KEYS[6], 'v4')
return redis.call('DEL', KEYS[3], KEYS[5], KEYS[7])
`)

var (
	codingGateRecoveryBatch  = 20
	codingGateRecoveryCursor atomic.Int64
)

// 锁过期或标记期间 Redis 再次丢失时，旧持有者不能发布 ready。
var codingGatePublishReadyScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return redis.error_reply('gate bootstrap lock lost') end
return redis.call('SET', KEYS[2], '1')
`)

// 全库丢失时，已退款或已重置至空的订阅没有活跃行，仍需挡住迟到的旧快照。
var codingGateRestoreFenceScript = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return redis.error_reply('gate bootstrap lock lost') end
for i=2,#KEYS,2 do
  local j=(i-2)/2*3+2
  local current=tonumber(redis.call('GET',KEYS[i]) or '0')
  if current<=tonumber(ARGV[j]) then
    redis.call('SET',KEYS[i],ARGV[j])
    redis.call('SET',KEYS[i+1],ARGV[j+1],'PX',ARGV[j+2])
  end
end
return 'OK'
`)

// EnsureCodingPlanGateRecoveryState 先持久化受影响的订阅，再开放无状态订阅。
func EnsureCodingPlanGateRecoveryState() (int, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	ctx := context.Background()
	ready := codingPlanGateReadyKey()
	if n, err := common.RDB.Exists(ctx, ready).Result(); err != nil || n != 0 {
		return 0, err
	}
	owner := common.GetUUID()
	ok, err := common.RDB.SetNX(ctx, codingGateBootstrapKey, owner, 30*time.Second).Result()
	if err != nil || !ok {
		return 0, err
	}
	defer func() {
		if err := codingGateUnholdScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey}, owner).Err(); err != nil {
			common.SysLog(common.LogText("Coding Plan gate bootstrap unlock failed: %s", err.Error()))
		}
	}()
	if n, err := common.RDB.Exists(ctx, ready).Result(); err != nil || n != 0 {
		return 0, err
	}
	if err := codingGateFenceLegacyScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey, "coding:v1:gate:bootstrap", "coding:v1:gate:ready", "coding:v2:gate:bootstrap", "coding:v2:gate:ready", "coding:v3:gate:bootstrap", "coding:v3:gate:ready"}, owner).Err(); err != nil {
		return 0, err
	}
	now, err := common.RDB.Time(ctx).Result()
	if err != nil {
		return 0, err
	}
	var ids []int
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := codingGateActiveSubscriptions(tx, now.Unix()).Where("s.coding_enabled = ?", true).
			Pluck("r.user_subscription_id", &ids).Error; err != nil {
			return err
		}
		for batch := range slices.Chunk(ids, 500) {
			if err := tx.Model(&UserSubscription{}).Where("id IN ?", batch).
				UpdateColumn("coding_gate_recovery", true).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for after := 0; ; {
		var idle []UserSubscription
		if err := DB.Select("id", "coding_window_generation", "coding_window_rev", "coding_window_short_seconds", "coding_window_long_seconds").
			Where("id > ? AND coding_enabled = ? AND coding_gate_recovery = ? AND (coding_window_generation > 0 OR coding_window_rev > 0)", after, true, false).
			Order("id").Limit(500).Find(&idle).Error; err != nil {
			return 0, err
		}
		if len(idle) == 0 {
			break
		}
		pipe := common.RDB.Pipeline()
		keys, args := []string{codingGateBootstrapKey}, []any{owner}
		for _, sub := range idle {
			_, long := sub.CodingWindowSeconds()
			keys = append(keys, codingPlanGateHoldKey(sub.Id)+":generation", codingPlanWindowFloorKey(sub.Id))
			args = append(args, sub.CodingWindowGeneration, sub.CodingWindowRev, codingWindowTTL(long*1000).Milliseconds())
			pipe.Unlink(ctx, codingLegacyWindowKeys(sub.Id)...)
			after = sub.Id
		}
		_, err := pipe.Exec(ctx)
		_ = pipe.Close()
		if err != nil {
			return 0, err
		}
		if err := codingGateRestoreFenceScript.Run(ctx, common.RDB, keys, args...).Err(); err != nil {
			return 0, err
		}
	}
	common.SysLog(common.LogText("Coding Plan gate recovery marked %d subscriptions", len(ids)))
	err = codingGatePublishReadyScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey, ready}, owner).Err()
	return len(ids), err
}

// 在更新持有行锁期间复核 hold。若 Redis 再次丢失，回滚清标，避免覆盖新一轮标记。
func finishCodingPlanGateRecovery(sid int, owner string) (bool, error) {
	var cleared bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&UserSubscription{}).Where("id = ? AND coding_gate_recovery = ?", sid, true).
			UpdateColumn("coding_gate_recovery", false)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		current, err := common.RDB.Get(context.Background(), codingPlanGateHoldKey(sid)).Result()
		if err != nil {
			return err
		}
		if current != owner {
			return errors.New("Coding Plan gate hold expired")
		}
		cleared = true
		return nil
	})
	return cleared && err == nil, err
}

// RecoverCodingPlanGateSubscriptions 按订阅轮转，失败项保留标记，下一圈再试。
func RecoverCodingPlanGateSubscriptions(limit int) (int, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	if limit <= 0 {
		limit = codingGateRecoveryBatch
	}
	start := codingGateRecoveryCursor.Load()
	var ids []int
	for {
		err := DB.Model(&UserSubscription{}).Where("coding_gate_recovery = ? AND id > ?", true, start).
			Order("id").Limit(limit).Pluck("id", &ids).Error
		if err != nil {
			return 0, err
		}
		if len(ids) > 0 || start == 0 {
			break
		}
		start = 0
	}
	var first error
	recovered := 0
	for _, sid := range ids {
		done, err := rebuildCodingPlanGateState(sid, true)
		if errors.Is(err, ErrCodingPlanSubscriptionMissing) {
			err = DB.Model(&UserSubscription{}).Where("id = ? AND coding_enabled = ? AND coding_gate_recovery = ?", sid, false, true).
				UpdateColumn("coding_gate_recovery", false).Error
		}
		if err != nil && first == nil {
			first = fmt.Errorf("subscription %d: %w", sid, err)
		}
		if done {
			recovered++
		}
		codingGateRecoveryCursor.Store(int64(sid))
	}
	if len(ids) < limit {
		codingGateRecoveryCursor.Store(0)
	}
	return recovered, first
}
