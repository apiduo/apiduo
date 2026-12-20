package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
return redis.call('DEL', KEYS[3], KEYS[5], KEYS[7], KEYS[8])
`)

var (
	codingGateRecoveryBatch  = 20
	codingGateRecoveryCursor atomic.Int64
)

// 锁过期或标记期间 Redis 再次丢失时，旧持有者不能发布 ready。
var codingGatePublishReadyScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return redis.error_reply('gate bootstrap lock lost') end
return redis.call('SET', KEYS[2], ARGV[1])
`)

// 全库丢失时，已退款或已重置至空的订阅没有活跃行，仍需挡住迟到的旧快照。
var codingGateRestoreFenceScript = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return redis.error_reply('gate bootstrap lock lost') end
redis.call('SET',KEYS[2],ARGV[2])
redis.call('SET',KEYS[3],ARGV[3],'PX',ARGV[4])
redis.call('SET',KEYS[4],ARGV[3]..':0')
return redis.call('UNLINK',unpack(KEYS,5))
`)

// 主库只有 id=1，一轮 bootstrap 一个随机 epoch，旧快照无法预知下一轮的 ready。
type CodingPlanGateEpoch struct {
	Id    int    `gorm:"primaryKey;autoIncrement:false"`
	Epoch string `gorm:"size:32;not null"`
}

func codingGateEpochMatchesTx(tx *gorm.DB) (bool, error) {
	ready, err := common.RDB.Get(tx.Statement.Context, codingPlanGateReadyKey()).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var epoch CodingPlanGateEpoch
	err = tx.Where("id = ?", 1).Limit(1).Find(&epoch).Error
	return epoch.Epoch != "" && epoch.Epoch == ready, err
}

// EnsureCodingPlanGateRecoveryState 先持久化受影响的订阅，再开放无状态订阅。
func EnsureCodingPlanGateRecoveryState() (int, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ready := codingPlanGateReadyKey()
	if matched, err := codingGateEpochMatchesTx(DB.WithContext(ctx)); err != nil || matched {
		return 0, err
	}
	owner := common.GetUUID()
	ok, err := common.RDB.SetNX(ctx, codingGateBootstrapKey, owner, 30*time.Second).Result()
	if err != nil || !ok {
		return 0, err
	}
	defer func() {
		if err := codingGateUnholdScript.Run(context.Background(), common.RDB, []string{codingGateBootstrapKey}, owner).Err(); err != nil {
			common.SysLog(common.LogText("Coding Plan gate bootstrap unlock failed: %s", err.Error()))
		}
	}()
	if matched, err := codingGateEpochMatchesTx(DB.WithContext(ctx)); err != nil || matched {
		return 0, err
	}
	// 先持有 epoch 行再核对 Redis owner。失锁的旧节点不得覆盖后继者的 epoch。
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&CodingPlanGateEpoch{Id: 1, Epoch: owner}).Error; err != nil {
			return err
		}
		return codingGateFenceLegacyScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey, "coding:v1:gate:bootstrap", "coding:v1:gate:ready", "coding:v2:gate:bootstrap", "coding:v2:gate:ready", "coding:v3:gate:bootstrap", "coding:v3:gate:ready", ready}, owner).Err()
	})
	if err != nil {
		return 0, err
	}
	now, err := common.RDB.Time(ctx).Result()
	if err != nil {
		return 0, err
	}

	// ready 已撤销。每页的首次读锁住所有启用订阅（含 rev=0），等待已通过 Lua 的事务提交。
	const pageSize = 500
	marked, after := 0, 0
	for {
		var page []UserSubscription
		var ids []int
		err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := lockForUpdate(tx).Select("id", "coding_window_generation", "coding_window_rev", "coding_window_short_seconds", "coding_window_long_seconds", "coding_gate_recovery").
				Where("id > ? AND coding_enabled = ?", after, true).Order("id").Limit(pageSize).Find(&page).Error; err != nil || len(page) == 0 {
				return err
			}
			batch := make([]int, len(page))
			for i, sub := range page {
				batch[i] = sub.Id
			}
			var active, pending []int
			if err := codingGateActiveSubscriptions(tx, now.Unix()).Where("s.id IN ?", batch).Pluck("r.user_subscription_id", &active).Error; err != nil {
				return err
			}
			if err := tx.Model(&CodingPlanGateCompensation{}).Where("user_subscription_id IN ? AND resolved_at = 0 AND kind IN ?", batch, []string{gateSyncWindow, gateReleaseAll}).
				Distinct("user_subscription_id").Pluck("user_subscription_id", &pending).Error; err != nil {
				return err
			}
			busy := make(map[int]bool, len(active)+len(pending))
			for _, sid := range append(active, pending...) {
				busy[sid] = true
			}
			pipe := common.RDB.Pipeline()
			defer pipe.Close()
			for _, sub := range page {
				sid := sub.Id
				if busy[sid] || sub.CodingGateRecovery {
					ids = append(ids, sid)
					continue
				}
				if sub.CodingWindowRev == 0 && sub.CodingWindowGeneration == 0 {
					continue
				}
				_, long := sub.CodingWindowSeconds()
				hold := codingPlanGateHoldKey(sid)
				keys := []string{codingGateBootstrapKey, hold + ":generation", codingPlanWindowFloorKey(sid), codingGateAppliedKey(sid), codingPlanConcurrencyKey(sid)}
				keys = append(keys, codingPlanWindowAllKeys(sid)...)
				keys = append(keys, codingLegacyWindowKeys(sid)...)
				codingGateRestoreFenceScript.Eval(ctx, pipe, keys, owner, sub.CodingWindowGeneration, sub.CodingWindowRev, codingWindowTTL(long*1000).Milliseconds())
			}
			if pipe.Len() > 0 {
				if _, err := pipe.Exec(ctx); err != nil {
					return err
				}
			}
			if len(ids) == 0 {
				return nil
			}
			return tx.Model(&UserSubscription{}).Where("id IN ?", ids).UpdateColumn("coding_gate_recovery", true).Error
		})
		if err != nil {
			return marked, err
		}
		marked += len(ids)
		if len(page) < pageSize {
			break
		}
		after = page[len(page)-1].Id
	}
	common.SysLog(common.LogText("Coding Plan gate recovery marked %d subscriptions", marked))
	err = codingGatePublishReadyScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey, ready}, owner).Err()
	return marked, err
}

// 持有行锁时复核 hold 和重建开始时的 epoch，旧快照即使还带着同一把锁也不能清掉新标记。
func finishCodingPlanGateRecovery(sid int, owner, epoch string) (bool, error) {
	var cleared bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&UserSubscription{}).Where("id = ? AND coding_gate_recovery = ?", sid, true).
			UpdateColumn("coding_gate_recovery", false)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		var published CodingPlanGateEpoch
		if err := tx.First(&published, 1).Error; err != nil {
			return err
		}
		if published.Epoch != epoch {
			return errCodingGateRebuilding
		}
		current, err := common.RDB.MGet(context.Background(), codingPlanGateHoldKey(sid), codingPlanGateReadyKey()).Result()
		if err != nil {
			return err
		}
		if current[0] != owner || current[1] != epoch {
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
