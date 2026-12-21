package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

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
	codingGateBootstrapTTL   = 30 * time.Second
	codingGateBootstrapPage  = 500
	codingGateRecoveryBatch  = 20
	codingGateRecoveryCursor CodingMaintenanceCursor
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

// 正常维护复用 epoch 读取。只有存在未标记的旧事件时才写订阅，重建交给轮转队列。
func codingGateMaintenanceReady(ctx context.Context) (bool, error) {
	ready, err := common.RDB.Get(ctx, codingPlanGateReadyKey()).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	db := DB.WithContext(ctx)
	unmarked := legacyCodingGateEvents(db).Select("user_subscription_id").
		Joins("JOIN "+db.NamingStrategy.TableName("UserSubscription")+" AS s ON s.id = user_subscription_id").
		Where("s.coding_gate_recovery = ?", false)
	var state struct {
		Epoch  string
		Legacy bool
	}
	err = db.Model(&CodingPlanGateEpoch{}).Select("epoch, EXISTS (?) AS legacy", unmarked.Session(&gorm.Session{})).Where("id = ?", 1).Find(&state).Error
	if err != nil || state.Epoch == "" || state.Epoch != ready {
		return false, err
	}
	if state.Legacy {
		var ids []int
		if err := unmarked.Limit(200).Pluck("user_subscription_id", &ids).Error; err != nil {
			return false, err
		}
		q := db.Model(&UserSubscription{}).Where("id IN ? AND coding_gate_recovery = ?", ids, false).
			Where("id IN (?)", legacyCodingGateEvents(db).Select("user_subscription_id").Where("user_subscription_id IN ?", ids)).
			UpdateColumn("coding_gate_recovery", true)
		if q.Error != nil {
			return false, q.Error
		}
		common.SysLog(common.LogText("Coding Plan gate queued %d subscriptions with unsupported compensation", q.RowsAffected))
	}
	return true, nil
}

var errCodingBootstrapLost = errors.New("gate bootstrap lock lost")

func renewCodingGateBootstrap(ctx context.Context, client *redis.Client, owner string, ttl time.Duration) error {
	ok, err := codingGateHoldRenewScript.Run(ctx, client, []string{codingGateBootstrapKey}, owner, ttl.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if ok != 1 {
		return errCodingBootstrapLost
	}
	return nil
}

// EnsureCodingPlanGateRecoveryState 先持久化受影响的订阅，再开放无状态订阅。
func EnsureCodingPlanGateRecoveryState() (int, error) {
	return EnsureCodingPlanGateRecoveryStateContext(context.Background())
}

func EnsureCodingPlanGateRecoveryStateContext(parent context.Context) (count int, result error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	client, ttl := common.RDB, codingGateBootstrapTTL
	ready := codingPlanGateReadyKey()
	if matched, err := codingGateMaintenanceReady(ctx); err != nil || matched {
		return 0, err
	}
	owner := common.GetUUID()
	ok, err := client.SetNX(ctx, codingGateBootstrapKey, owner, ttl).Result()
	if err != nil || !ok {
		return 0, err
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(ttl / 3)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := renewCodingGateBootstrap(ctx, client, owner, ttl); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	defer func() {
		if cause := context.Cause(ctx); cause != nil {
			result = cause
		}
		cancel(nil)
		<-stopped
		unlock, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := codingGateUnholdScript.Run(unlock, client, []string{codingGateBootstrapKey}, owner).Err(); err != nil {
			common.SysLog(common.LogText("Coding Plan gate bootstrap unlock failed: %s", err.Error()))
		}
	}()
	if matched, err := codingGateMaintenanceReady(ctx); err != nil || matched {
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
	pageSize := codingGateBootstrapPage
	started := time.Now()
	marked, after := 0, 0
	for pageNo := 1; ; pageNo++ {
		var page []UserSubscription
		var ids []int
		err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var epoch CodingPlanGateEpoch
			if err := lockForUpdate(tx).First(&epoch, 1).Error; err != nil {
				return err
			}
			if epoch.Epoch != owner {
				return errCodingBootstrapLost
			}
			if err := lockForUpdate(tx).Select("id", "coding_window_generation", "coding_window_rev", "coding_window_short_seconds", "coding_window_long_seconds", "coding_gate_recovery").
				Where("id > ? AND coding_enabled = ?", after, true).Order("id").Limit(pageSize).Find(&page).Error; err != nil || len(page) == 0 {
				return err
			}
			busy, err := codingGateActiveSubscriptions(tx, page, now.UnixMilli(), false)
			if err != nil {
				return err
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
			if len(ids) > 0 {
				if err := renewCodingGateBootstrap(ctx, client, owner, ttl); err != nil {
					return err
				}
				if err := tx.Model(&UserSubscription{}).Where("id IN ?", ids).UpdateColumn("coding_gate_recovery", true).Error; err != nil {
					return err
				}
			}
			return renewCodingGateBootstrap(ctx, client, owner, ttl)
		})
		if err != nil {
			return marked, err
		}
		marked += len(ids)
		if len(page) > 0 {
			after = page[len(page)-1].Id
		}
		if pageNo == 1 || pageNo%10 == 0 || len(page) < pageSize {
			common.SysLog(common.LogText("Coding Plan gate bootstrap page=%d through=%d marked=%d elapsed=%s", pageNo, after, marked, time.Since(started)))
		}
		if len(page) < pageSize {
			break
		}
	}
	var current CodingPlanGateEpoch
	if err := DB.WithContext(ctx).First(&current, 1).Error; err != nil {
		return marked, err
	}
	if current.Epoch != owner {
		return marked, errCodingBootstrapLost
	}
	common.SysLog(common.LogText("Coding Plan gate recovery marked %d subscriptions", marked))
	err = codingGatePublishReadyScript.Run(ctx, common.RDB, []string{codingGateBootstrapKey, ready}, owner).Err()
	return marked, err
}

const legacyRebuildRetry = "Coding Plan legacy rebuild pending"

// 持有行锁时复核 hold 和重建开始时的 epoch，旧快照即使还带着同一把锁也不能清掉新标记。
func (g *codingGateSnapshot) finishCodingPlanGateRecovery(ctx context.Context, owner string) (bool, error) {
	sid, epoch := g.sub.Id, g.recoveryEpoch
	var cleared bool
	var resolved int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		sub := tx.Model(&UserSubscription{}).Where("id = ? AND coding_gate_recovery = ?", sid, true)
		if g.rebuiltTotals != nil {
			sub = sub.Where("coding_window_generation = ? AND coding_window_rev = ?", g.sub.CodingWindowGeneration, g.sub.CodingWindowRev)
		}
		newer := legacyCodingGateEvents(tx).Where("user_subscription_id = ? AND id > ?", sid, g.legacyThrough).Select("1")
		q := sub.Where("NOT EXISTS (?)", newer).UpdateColumn("coding_gate_recovery", false)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return errCodingGateRebuilding
		}
		if g.legacyThrough > 0 {
			q = legacyCodingGateEvents(tx).Where("user_subscription_id = ? AND id <= ?", sid, g.legacyThrough).
				Updates(map[string]any{"resolved_at": common.GetTimestamp(), "claim_until": 0, "next_retry_at": 0, "last_error": "Rebuilt from SQL, epoch " + epoch + ", applied " + g.rebuiltApplied})
			if q.Error != nil {
				return q.Error
			}
			resolved = q.RowsAffected
			if resolved == 0 {
				return errCodingGateRebuilding
			}
		}
		var published CodingPlanGateEpoch
		if err := tx.First(&published, 1).Error; err != nil {
			return err
		}
		if published.Epoch != epoch {
			return errCodingGateRebuilding
		}
		hold := codingPlanGateHoldKey(sid)
		current, err := common.RDB.MGet(ctx, hold, codingPlanGateReadyKey(), hold+":generation", codingGateAppliedKey(sid), codingPlanWindowFloorKey(sid)).Result()
		if err != nil {
			return err
		}
		if current[0] != owner || current[1] != epoch {
			return errors.New("Coding Plan gate hold expired")
		}
		if g.rebuiltTotals != nil && (current[2] != strconv.Itoa(g.sub.CodingWindowGeneration) || current[3] != g.rebuiltApplied || current[4] != strconv.FormatInt(g.sub.CodingWindowRev, 10)) {
			return errCodingGateRebuilding
		}
		if g.sub.CodingEnabled || g.legacyThrough > 0 {
			if g.rebuiltTotals == nil {
				return errCodingGateRebuilding
			}
			// 上面的条件更新已锁住订阅。重建期间可能又有席位从无帽改为有帽。
			var latest UserSubscription
			if err := tx.Select("id", "coding_team_seats", "coding_concurrency_limit", "coding_seat_concurrency_limit").First(&latest, sid).Error; err != nil {
				return err
			}
			seats, err := latest.codingSeatLimits(tx)
			if err != nil {
				return err
			}
			if !maps.Equal(seats, g.seats) {
				return errCodingGateRebuilding
			}

			now, err := common.RDB.Time(ctx).Result()
			if err != nil {
				return err
			}
			g.now = now.UnixMilli()
			v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
			match, err := v.checkGateTotals(ctx, g, owner, g.rebuiltTotals)
			if err != nil {
				return err
			}
			if !match {
				return errCodingGateRebuilding
			}
		}
		cleared = true
		return nil
	})
	if err == nil && resolved > 0 {
		common.SysLog(common.LogText("Coding Plan gate recovered subscription %d epoch=%s applied=%s resolved=%d through=%d", sid, epoch, g.rebuiltApplied, resolved, g.legacyThrough))
	}
	return cleared && err == nil, err
}

// RecoverCodingPlanGateSubscriptions 按订阅轮转，失败项保留标记，下一圈再试。
func RecoverCodingPlanGateSubscriptions(limit int) (int, error) {
	return RecoverCodingPlanGateSubscriptionsContext(context.Background(), limit)
}

func RecoverCodingPlanGateSubscriptionsContext(ctx context.Context, limit int) (int, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	if ok, err := common.RDB.Exists(ctx, codingPlanGateReadyKey()).Result(); err != nil || ok == 0 {
		return 0, err
	}
	if limit <= 0 {
		limit = codingGateRecoveryBatch
	}
	ids, err := codingGateRecoveryCursor.subscriptionIDs(ctx, "coding_gate_recovery = ?", limit)
	if err != nil {
		return 0, err
	}
	var first error
	recovered := 0
	for _, sid := range ids {
		if ctx.Err() != nil {
			return recovered, ctx.Err()
		}
		done, err := rebuildCodingPlanGateState(ctx, sid, true)
		if err != nil && first == nil {
			first = fmt.Errorf("subscription %d: %w", sid, err)
		}
		if done {
			recovered++
		}
	}
	return recovered, first
}

// 恢复标记没有入队时间。只记录本任期连续观测到的首页订阅。
type CodingPlanQueueMonitor struct {
	recoveringSince map[int]int64
}

type CodingPlanQueueWatermarks struct {
	RebuildPending, RebuildVerification     int
	RebuildLimited                          bool
	OldestRebuildAge                        int64
	OldestRecoveryObserved                  int64
	Pending, Recovering                     int
	PendingLimited, RecoveryLimited         bool
	OldestPendingAge, OldestSubscriptionAge int64
}

func (m *CodingPlanQueueMonitor) Read(ctx context.Context) (CodingPlanQueueWatermarks, error) {
	const sample = 200
	var stats CodingPlanQueueWatermarks
	now := common.GetTimestamp()
	var pending []int64
	var recovering []struct {
		ID        int
		UpdatedAt int64
	}
	if err := DB.WithContext(ctx).Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Order("created_at").Limit(sample+1).Pluck("created_at", &pending).Error; err != nil {
		return stats, err
	}
	stats.Pending, stats.PendingLimited = len(pending), len(pending) > sample
	for _, at := range pending {
		if at > 0 {
			stats.OldestPendingAge = max(stats.OldestPendingAge, now-at)
		}
	}
	if err := DB.WithContext(ctx).Model(&UserSubscription{}).Select("id", "updated_at").Where("coding_gate_recovery = ?", true).Order("id").Limit(sample + 1).Find(&recovering).Error; err != nil {
		return stats, err
	}
	stats.Recovering, stats.RecoveryLimited = len(recovering), len(recovering) > sample
	current := make(map[int]int64, len(recovering))
	for _, sub := range recovering {
		since := m.recoveringSince[sub.ID]
		if since == 0 {
			since = now
		}
		current[sub.ID] = since
		stats.OldestRecoveryObserved = max(stats.OldestRecoveryObserved, now-since)
		if sub.UpdatedAt > 0 {
			stats.OldestSubscriptionAge = max(stats.OldestSubscriptionAge, now-sub.UpdatedAt)
		}
	}
	var rebuilds []CodingPlanGateRebuildOp
	if err := DB.WithContext(ctx).Select("state", "started_at").Where("state IN ?", []string{rebuildPending, rebuildVerification}).
		Order("started_at, id").Limit(sample + 1).Find(&rebuilds).Error; err != nil {
		return stats, err
	}
	stats.RebuildLimited = len(rebuilds) > sample
	for _, op := range rebuilds {
		if op.State == rebuildPending {
			stats.RebuildPending++
		} else {
			stats.RebuildVerification++
		}
		if op.StartedAt > 0 {
			stats.OldestRebuildAge = max(stats.OldestRebuildAge, now-op.StartedAt)
		}
	}
	m.recoveringSince = current
	return stats, nil
}
