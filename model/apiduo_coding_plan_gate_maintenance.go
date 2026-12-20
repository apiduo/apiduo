package model

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

// 重置与重建共用短期互斥。过期的持有者不得释放下一次重建的锁。
func holdCodingPlanGate(sid int) (string, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return "", err
	}
	owner := common.GetUUID()
	ok, err := common.RDB.SetNX(context.Background(), codingPlanGateHoldKey(sid), owner, time.Minute).Result()
	if err == nil && !ok {
		return "", errCodingGateRebuilding
	}
	if err != nil {
		return "", newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return owner, nil
}

var codingGateUnholdScript = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`)

// 慢订阅重建/大重建期间按 owner 续期 hold，避免扫描被存储抖动拖长后锁过期误判。
var codingGateHoldRenewScript = redis.NewScript(`if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end redis.call('PEXPIRE',KEYS[1],ARGV[2]) return 1`)

func renewCodingPlanGateHold(sid int, owner string) error {
	ok, err := codingGateHoldRenewScript.Run(context.Background(), common.RDB, []string{codingPlanGateHoldKey(sid)}, owner, time.Minute.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if ok != 1 {
		return errors.New("Coding Plan gate hold expired")
	}
	return nil
}

func unholdCodingPlanGate(sid int, owner string) {
	if err := codingGateUnholdScript.Run(context.Background(), common.RDB, []string{codingPlanGateHoldKey(sid)}, owner).Err(); err != nil {
		common.SysLog(common.LogText("Coding Plan gate unlock failed for subscription %d: %s", sid, err.Error()))
	}
}

type codingGateSnapshot struct {
	sub       UserSubscription
	seats     map[int]int
	now       int64
	durations [2]int64
}

func readCodingGateSnapshot(ctx context.Context, sid int) (codingGateSnapshot, error) {
	var g codingGateSnapshot
	if err := DB.WithContext(ctx).First(&g.sub, sid).Error; err != nil {
		return g, err
	}
	short, long := g.sub.CodingWindowSeconds()
	g.durations = [2]int64{short * 1000, long * 1000}
	if g.sub.CodingTeamSeats > 0 {
		var seats []CodingPlanSeat
		if err := DB.WithContext(ctx).Select("id", "concurrency_limit").Where("user_subscription_id = ?", sid).Find(&seats).Error; err != nil {
			return g, err
		}
		g.seats = make(map[int]int, len(seats))
		for _, seat := range seats {
			g.seats[seat.Id] = seat.effectiveConcurrencyLimit(&g.sub)
		}
	}
	now, err := common.RDB.Time(ctx).Result()
	g.now = now.UnixMilli()
	return g, err
}

func (g *codingGateSnapshot) windowAmount(r *CodingPlanReservation, window int) int64 {
	if r.WindowGeneration != g.sub.CodingWindowGeneration || r.ReservedAt*1000 <= g.now-g.durations[window] {
		return 0
	}
	if r.Status == CodingReservationStatusReserved {
		return max(0, r.ReservedQuota)
	}
	return max(0, r.SettledQuota)
}

// 补齐扫描期间提交的预扣。并发不重做准入，窗口只为首次写入的成员累加额度。
var codingGateCatchUpScript = redis.NewScript(codingWindowEnsure + `
if redis.call('GET',KEYS[1]) ~= ARGV[1] then return redis.error_reply('gate hold expired') end
for i=1,2 do
  local amount = tonumber(ARGV[3+i])
  if amount > 0 then
    local z, h, used = KEYS[2*i], KEYS[2*i+1], KEYS[5+i]
    ensureWindow(z, h, used, ARGV[2], ARGV[3], ARGV[3+i], tonumber(ARGV[5+i])*2)
  end
end
for i=8,#KEYS do
  redis.call('ZADD',KEYS[i],'NX',ARGV[8],ARGV[2])
  redis.call('PEXPIRE',KEYS[i],tonumber(ARGV[9])*4)
end
return 'OK'
`)

func (g *codingGateSnapshot) reservations() *gorm.DB {
	return DB.Select("id", "request_id", "seat_id", "status", "window_generation", "reserved_at", "reserved_quota", "settled_quota").
		Where("user_subscription_id = ?", g.sub.Id).
		Where("status = ? OR (status = ? AND reserved_at > ? AND window_generation = ?)", CodingReservationStatusReserved, CodingReservationStatusSettled, (g.now-g.durations[1])/1000, g.sub.CodingWindowGeneration)
}

func RebuildCodingPlanGate(subID int) error {
	return CodingPlanAudit(nil).RebuildCodingPlanGate(subID)
}

func (audit CodingPlanAudit) RebuildCodingPlanGate(subID int) error {
	var sub UserSubscription
	err := DB.Select("id").Where("id = ? AND coding_enabled = ?", subID, true).First(&sub).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrCodingPlanSubscriptionMissing
	}
	if err != nil {
		return err
	}
	if err := RebuildCodingPlanGateState(subID); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return audit.enqueue(tx, 0, "coding_plan.gate_rebuild", map[string]any{"user_subscription_id": subID})
	})
}

func RebuildCodingPlanGateState(sid int) error {
	_, err := rebuildCodingPlanGateState(sid, false)
	return err
}

func rebuildCodingPlanGateState(sid int, recoveryOnly bool) (bool, error) {
	owner, err := holdCodingPlanGate(sid)
	if err != nil {
		return false, err
	}
	defer unholdCodingPlanGate(sid, owner)
	g, err := readCodingGateSnapshot(context.Background(), sid)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !g.sub.CodingEnabled) {
		return false, ErrCodingPlanSubscriptionMissing
	}
	if err != nil {
		return false, err
	}
	// 扫描后可能已经由管理员或另一节点完成恢复。
	if recoveryOnly && !g.sub.CodingGateRecovery {
		return false, nil
	}
	if err := g.rebuildLocked(owner); err != nil {
		return false, err
	}
	if g.sub.CodingGateRecovery {
		return finishCodingPlanGateRecovery(sid, owner)
	}
	return true, nil
}

func (g *codingGateSnapshot) rebuildLocked(owner string) error {
	sid := g.sub.Id
	keys := codingPlanWindowAllKeys(sid)
	hold := codingPlanGateHoldKey(sid)
	ctx := context.Background()
	const pageSize = 1000
	const shadowTTL = time.Hour
	lastRenew := time.Now()
	shadow := func(key string) string { return key + ":rebuild:" + owner }
	windowShadow := make([]string, len(keys))
	for i, key := range keys {
		windowShadow[i] = shadow(key)
	}
	var windowCounts [2]int64
	leaseKeys := []string{codingPlanConcurrencyKey(sid)}
	for id := range g.seats {
		leaseKeys = append(leaseKeys, codingPlanSeatConcurrencyKey(sid, id))
	}
	leaseShadow := make([]string, len(leaseKeys))
	leaseIndex := make(map[string]int, len(leaseKeys))
	for i, key := range leaseKeys {
		leaseShadow[i] = shadow(key)
		leaseIndex[key] = i
	}
	leaseCounts := make([]int64, len(leaseKeys))
	swapped := false
	legacyCleanup := false
	defer func() {
		if swapped {
			return
		}
		stale := append([]string{}, windowShadow...)
		stale = append(stale, leaseShadow...)
		if err := common.RDB.Unlink(ctx, stale...).Err(); err != nil {
			common.SysLog(common.LogText("Coding Plan gate rebuild shadow cleanup failed for subscription %d: %s", sid, err.Error()))
		}
	}()

	var maxID int
	var used [2]int64
	expiry := g.now + codingPlanConcurrencyLeaseMillis
	var rows []CodingPlanReservation
	for {
		if err := g.reservations().Where("id > ?", maxID).Order("id").Limit(pageSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		// 逐页写入影子键：每次 pipeline 只带一页，避免把 60 万成员一次性塞进 Go 堆与单个 EXEC。
		var scores [2][]*redis.Z
		var quotas [2][]any
		leaseMembers := make([][]*redis.Z, len(leaseKeys))
		for i := range rows {
			r := &rows[i]
			maxID = r.Id
			member := codingGateMember(r.RequestId)
			if r.Status == CodingReservationStatusReserved {
				seatID := 0
				if g.seats[r.SeatId] > 0 {
					seatID = r.SeatId
				}
				for _, key := range codingPlanConcurrencyKeys(sid, seatID) {
					idx := leaseIndex[key]
					leaseMembers[idx] = append(leaseMembers[idx], &redis.Z{Member: member, Score: float64(expiry)})
				}
			}
			for w := range 2 {
				amount := g.windowAmount(r, w)
				if amount == 0 {
					continue
				}
				if amount > math.MaxInt64-used[w] {
					return errors.New("Coding Plan window quota overflow")
				}
				if scores[w] == nil {
					scores[w] = make([]*redis.Z, 0, len(rows))
					quotas[w] = make([]any, 0, 2*len(rows))
				}
				used[w] += amount
				scores[w] = append(scores[w], &redis.Z{Member: member, Score: float64(r.ReservedAt * 1000)})
				quotas[w] = append(quotas[w], member, amount)
			}
		}
		pipe := common.RDB.Pipeline()
		for w := range 2 {
			if len(scores[w]) == 0 {
				continue
			}
			pipe.ZAdd(ctx, windowShadow[2*w], scores[w]...)
			pipe.HSet(ctx, windowShadow[2*w+1], quotas[w]...)
			pipe.PExpire(ctx, windowShadow[2*w], shadowTTL)
			pipe.PExpire(ctx, windowShadow[2*w+1], shadowTTL)
			windowCounts[w] += int64(len(scores[w]))
		}
		for idx, members := range leaseMembers {
			if len(members) == 0 {
				continue
			}
			pipe.ZAdd(ctx, leaseShadow[idx], members...)
			pipe.PExpire(ctx, leaseShadow[idx], shadowTTL)
			leaseCounts[idx] += int64(len(members))
		}
		_, err := pipe.Exec(ctx)
		_ = pipe.Close()
		if err != nil {
			return err
		}
		if time.Since(lastRenew) > 5*time.Second {
			if err := renewCodingPlanGateHold(sid, owner); err != nil {
				return err
			}
			lastRenew = time.Now()
		}
		if len(rows) < pageSize {
			break
		}
	}
	err := common.RDB.Watch(ctx, func(tx *redis.Tx) error {
		if current, err := tx.Get(ctx, hold).Result(); err != nil || current != owner {
			return errors.New("Coding Plan gate hold expired")
		}
		// 成员碰撞或影子键丢失时绝不能把折叠后的集合与全额计数器一起发布。
		for w, count := range windowCounts {
			if count == 0 {
				continue
			}
			card, err := tx.ZCard(ctx, windowShadow[2*w]).Result()
			if err != nil {
				return err
			}
			fields, err := tx.HLen(ctx, windowShadow[2*w+1]).Result()
			if err != nil {
				return err
			}
			if card != count || fields != count {
				return errors.New("Coding Plan window shadow count mismatch")
			}
		}
		for i, count := range leaseCounts {
			if count == 0 {
				continue
			}
			card, err := tx.ZCard(ctx, leaseShadow[i]).Result()
			if err != nil {
				return err
			}
			if card != count {
				return errors.New("Coding Plan lease shadow count mismatch")
			}
		}
		pipe := tx.TxPipeline()
		defer pipe.Close()
		// 指针交换（RENAME）替代原子重建大键：阻塞只来自释放旧值，不再与成员总数成正比。
		for w, ms := range g.durations {
			ttl := time.Duration(2*ms) * time.Millisecond
			for slot := range 2 {
				idx := 2*w + slot
				// UNLINK 让旧值异步释放，交换本身不再随旧成员数阻塞。
				pipe.Unlink(ctx, keys[idx])
				if windowCounts[w] > 0 {
					pipe.Rename(ctx, windowShadow[idx], keys[idx])
					pipe.PExpire(ctx, keys[idx], ttl)
				}
			}
			pipe.Set(ctx, keys[4+w], used[w], ttl)
		}
		for i, key := range leaseKeys {
			pipe.Unlink(ctx, key)
			if leaseCounts[i] > 0 {
				pipe.Rename(ctx, leaseShadow[i], key)
				pipe.PExpire(ctx, key, time.Duration(codingPlanConcurrencyLeaseMillis*4)*time.Millisecond)
			}
		}
		if g.sub.CodingGateRecovery {
			// 仅交换成功时回收旧布局。RPM 独立迁移，不能随窗口一起丢弃。
			legacy := make([]string, 0, len(keys)+len(leaseKeys))
			for _, key := range slices.Concat(keys, leaseKeys) {
				if old := strings.Replace(key, ":v2:", ":v1:", 1); old != key {
					legacy = append(legacy, old)
				}
			}
			if len(legacy) > 0 {
				legacyCleanup = true
				pipe.Unlink(ctx, legacy...)
			}
		}
		_, err := pipe.Exec(ctx)
		return err
	}, slices.Concat([]string{hold}, windowShadow[:4], leaseShadow)...)
	if err != nil {
		return err
	}
	swapped = true
	for {
		if err := g.reservations().Where("id > ?", maxID).Order("id").Limit(pageSize).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			r := &rows[i]
			maxID = r.Id
			addKeys := append([]string{hold}, keys...)
			if r.Status == CodingReservationStatusReserved {
				seatID := 0
				if g.seats[r.SeatId] > 0 {
					seatID = r.SeatId
				}
				addKeys = append(addKeys, codingPlanConcurrencyKeys(sid, seatID)...)
			}
			if err := codingGateCatchUpScript.Run(ctx, common.RDB, addKeys, owner, codingGateMember(r.RequestId), r.ReservedAt*1000, g.windowAmount(r, 0), g.windowAmount(r, 1), g.durations[0], g.durations[1], expiry, codingPlanConcurrencyLeaseMillis).Err(); err != nil {
				return err
			}
		}
		if time.Since(lastRenew) > 5*time.Second {
			if err := renewCodingPlanGateHold(sid, owner); err != nil {
				return err
			}
			lastRenew = time.Now()
		}
		if len(rows) < pageSize {
			break
		}
	}
	released := max(windowCounts[0], windowCounts[1])
	for _, count := range leaseCounts {
		released = max(released, count)
	}
	purgeCodingGateRedisFragmentation(released, legacyCleanup)
	// Redis 已完成替换和补写，进度写入失败不能让管理端漏记成功重建的审计。
	if err := g.completeGateCheck("rebuilt"); err != nil {
		common.SysLog(common.LogText("Coding Plan gate rebuild checkpoint failed for subscription %d: %s", sid, err.Error()))
	}
	return nil
}

// 重建释放大旧键后，jemalloc 可能长期持有 RSS。仅对大规模重建做全局节流的
// best-effort MEMORY PURGE（非 jemalloc/受限环境返回错误可忽略）。
const (
	codingGatePurgeMinMembers     int64 = 10000
	codingGatePurgeThrottleMillis int64 = 1000
)

var codingGatePurgeThrottleScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return 0 end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
return 1
`)

func purgeCodingGateRedisFragmentation(memberCount int64, legacyCleanup bool) {
	if memberCount < codingGatePurgeMinMembers && !legacyCleanup {
		return
	}
	if codingPlanGateRedisReady() != nil {
		return
	}
	ctx := context.Background()
	ok, err := codingGatePurgeThrottleScript.Run(ctx, common.RDB, []string{codingPlanGatePurgeKey()}, codingGatePurgeThrottleMillis).Int()
	if err != nil || ok != 1 {
		return
	}
	// 交换时旧大键走 UNLINK 异步释放；待 lazyfree 完成后再 PURGE 才能真正归还脏页。
	deadline := time.Now().Add(2 * time.Second)
	for {
		info, infoErr := common.RDB.Info(ctx, "memory").Result()
		if infoErr != nil {
			break
		}
		line := ""
		for _, candidate := range strings.Split(info, "\n") {
			if strings.HasPrefix(strings.TrimSpace(candidate), "lazyfree_pending_objects:") {
				line = strings.TrimSpace(candidate)
				break
			}
		}
		if line == "" || line == "lazyfree_pending_objects:0" || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = common.RDB.Do(ctx, "MEMORY", "PURGE").Err()
}

// 轮转扫描起点，避免前一批长请求长期占据全部名额。
var codingGateCursor atomic.Int64

// 与 EffectiveCodingWindowSeconds 一致，只有周期校验粗筛额外放宽一小时。
func codingGateActiveSubscriptions(db *gorm.DB, now int64) *gorm.DB {
	const active = `r.status = ? OR (r.status = ? AND r.window_generation = s.coding_window_generation
		AND r.reserved_at > ? - CASE
			WHEN COALESCE(NULLIF(s.coding_window_short_seconds, 0), ?) >= ?
			 AND COALESCE(NULLIF(s.coding_window_short_seconds, 0), ?) < s.coding_window_long_seconds
			 AND s.coding_window_long_seconds <= ? THEN s.coding_window_long_seconds
			ELSE ? END)`
	return db.Table(db.NamingStrategy.TableName("CodingPlanReservation")+" AS r").
		Joins("JOIN "+db.NamingStrategy.TableName("UserSubscription")+" AS s ON s.id = r.user_subscription_id").
		Where(active, CodingReservationStatusReserved, CodingReservationStatusSettled, now,
			codingplan.DefaultWindowShortSeconds, codingplan.MinWindowSeconds, codingplan.DefaultWindowShortSeconds,
			codingplan.MaxWindowSeconds, codingplan.DefaultWindowLongSeconds).
		Distinct("r.user_subscription_id").Order("r.user_subscription_id")
}

// codingGateCandidates 按订阅 ID 轮转返回仍持有 Gate 状态的订阅。
//
// 候选发现按订阅分页，再用 (user_subscription_id, window_generation, status, reserved_at)
// 索引逐条探测：在途租约行按 status='reserved' 批量查，有效窗成员按当前代际与窗口下界
// LIMIT 1 探测。这样每轮成本只随订阅数增长，不再随有效 reservation 总量（单订阅可达
// 60 万行）增长。
func codingGateCandidates(ctx context.Context, afterID int64, limit int) ([]int, error) {
	if limit <= 0 {
		limit = 50
	}
	db := DB.WithContext(ctx)
	table := db.NamingStrategy.TableName("CodingPlanReservation")
	// 与周期校验粗筛一致：多留一小时余量，精确边界由快检/深查处理。
	coarseNow := common.GetTimestamp() - 3600
	const subscriptionPage = 200
	ids := make([]int, 0, limit)
	last := afterID
	for len(ids) < limit {
		var subs []UserSubscription
		if err := db.Select("id", "coding_window_generation", "coding_window_short_seconds", "coding_window_long_seconds").
			Where("id > ? AND coding_gate_recovery = ?", last, false).
			Order("id").Limit(subscriptionPage).Find(&subs).Error; err != nil {
			return nil, err
		}
		if len(subs) == 0 {
			break
		}
		last = int64(subs[len(subs)-1].Id)
		subIDs := make([]int, len(subs))
		for i := range subs {
			subIDs[i] = subs[i].Id
		}
		reserved := make(map[int]struct{}, len(subs))
		var withReserved []int
		if err := db.Raw("SELECT DISTINCT user_subscription_id FROM "+table+" WHERE user_subscription_id IN ? AND status = ?", subIDs, CodingReservationStatusReserved).
			Scan(&withReserved).Error; err != nil {
			return nil, err
		}
		for _, id := range withReserved {
			reserved[id] = struct{}{}
		}
		for i := range subs {
			if len(ids) >= limit {
				break
			}
			s := &subs[i]
			if _, ok := reserved[s.Id]; ok {
				ids = append(ids, s.Id)
				continue
			}
			_, longSeconds := s.CodingWindowSeconds()
			var hit []int
			if err := db.Raw("SELECT 1 FROM "+table+" WHERE user_subscription_id = ? AND window_generation = ? AND status = ? AND reserved_at > ? LIMIT 1",
				s.Id, s.CodingWindowGeneration, CodingReservationStatusSettled, coarseNow-longSeconds).Scan(&hit).Error; err != nil {
				return nil, err
			}
			if len(hit) > 0 {
				ids = append(ids, s.Id)
			}
		}
	}
	// 即使最后一笔在两轮之间退款或过期，仍要完成已经开始的校验。
	var pending []int
	err := db.Table(db.NamingStrategy.TableName("CodingPlanGateCheck")+" AS c").
		Joins("JOIN "+db.NamingStrategy.TableName("UserSubscription")+" AS s ON s.id = c.user_subscription_id").
		Where("c.user_subscription_id > ? AND c.round_started_at > 0 AND s.coding_gate_recovery = ?", afterID, false).
		Order("c.user_subscription_id").Limit(limit).Pluck("c.user_subscription_id", &pending).Error
	if len(pending) > 0 {
		ids = append(ids, pending...)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		ids = ids[:min(len(ids), limit)]
	}
	return ids, err
}
