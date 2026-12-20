package model

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

// 重置与重建共用短期互斥。过期的持有者不得释放下一次重建的锁。
func holdCodingPlanGate(sid int) (string, error) {
	return holdCodingPlanGateContext(context.Background(), sid)
}

func holdCodingPlanGateContext(ctx context.Context, sid int) (string, error) {
	if err := codingPlanGateRedisReady(); err != nil {
		return "", err
	}
	owner := common.GetUUID()
	ok, err := common.RDB.SetNX(ctx, codingPlanGateHoldKey(sid), owner, time.Minute).Result()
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

func renewCodingPlanGateHold(ctx context.Context, sid int, owner string) error {
	ok, err := codingGateHoldRenewScript.Run(ctx, common.RDB, []string{codingPlanGateHoldKey(sid)}, owner, time.Minute.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if ok != 1 {
		return errors.New("Coding Plan gate hold expired")
	}
	return nil
}

func unholdCodingPlanGate(sid int, owner string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := codingGateUnholdScript.Run(ctx, common.RDB, []string{codingPlanGateHoldKey(sid)}, owner).Err(); err != nil {
		common.SysLog(common.LogText("Coding Plan gate unlock failed for subscription %d: %s", sid, err.Error()))
	}
}

type codingGateSnapshot struct {
	sub            UserSubscription
	seats          map[int]int
	now            int64
	durations      [2]int64
	recoveryEpoch  string
	legacyThrough  int64
	rebuiltApplied string
	rebuiltTotals  *codingGateTotals
}

func readCodingGateSnapshot(ctx context.Context, sid int) (codingGateSnapshot, error) {
	var g codingGateSnapshot
	if err := DB.WithContext(ctx).First(&g.sub, sid).Error; err != nil {
		return g, err
	}
	short, long := g.sub.CodingWindowSeconds()
	g.durations = [2]int64{short * 1000, long * 1000}
	var err error
	g.seats, err = g.sub.codingSeatLimits(DB.WithContext(ctx))
	if err != nil {
		return g, err
	}
	now, err := common.RDB.Time(ctx).Result()
	g.now = now.UnixMilli()
	return g, err
}

func (sub *UserSubscription) codingSeatLimits(db *gorm.DB) (map[int]int, error) {
	if sub.CodingTeamSeats <= 0 {
		return nil, nil
	}
	var seats []CodingPlanSeat
	if err := db.Select("id", "concurrency_limit").Where("user_subscription_id = ?", sub.Id).Find(&seats).Error; err != nil {
		return nil, err
	}
	limits := make(map[int]int, len(seats))
	for _, seat := range seats {
		limits[seat.Id] = seat.effectiveConcurrencyLimit(sub)
	}
	return limits, nil
}

type codingWindowTotal struct {
	Start  int64
	Amount int64
}

// 用分钟起始秒分组，避免各方言整数除法和舍入的差异。范围条件仍走 reserved_at 索引。
const codingBucketStartSQL = "reserved_at - (reserved_at % 60)"

// 与准入 Lua 保持一致，空闲尾期最多一天。
func codingWindowTTL(ms int64) time.Duration {
	return time.Duration(ms+min(ms, 86400000)) * time.Millisecond
}

// 稀疏页向前探测最多一周，遇到密集区按实际返回的最后一分钟继续。
func (g *codingGateSnapshot) bucketPage(ctx context.Context, first, last int64, size int, sparse bool) ([]codingWindowTotal, int64, error) {
	width := int64(size)
	if sparse {
		width = max(width, 7*1440)
	}
	end := min(last, first+width-1)
	rows, err := g.buckets(ctx, first*60, (end+1)*60, size)
	if len(rows) == size {
		end = codingWindowBucket(rows[len(rows)-1].Start)
	}
	return rows, end, err
}

func (g *codingGateSnapshot) buckets(ctx context.Context, from, to int64, limit int) ([]codingWindowTotal, error) {
	var rows []codingWindowTotal
	err := g.sub.windowRows(DB.WithContext(ctx)).Where("reserved_at >= ? AND reserved_at < ?", from, to).
		Select(codingBucketStartSQL + " AS start, " + codingBucketSum + " AS amount").
		Group(codingBucketStartSQL).Having(codingBucketSum + " > 0").Order("start").Limit(limit).Scan(&rows).Error
	return rows, err
}

// 分状态探测复合索引的首尾，避免 MIN/MAX 跨状态遍历历史记录。
func (g *codingGateSnapshot) bucketRange(ctx context.Context) (int64, int64, error) {
	var first, last int64
	for _, status := range []string{CodingReservationStatusReserved, CodingReservationStatusSettled} {
		query := DB.WithContext(ctx).Model(&CodingPlanReservation{}).Select("reserved_at").
			Where("user_subscription_id = ? AND window_generation = ? AND status = ? AND reserved_at >= ?", g.sub.Id, g.sub.CodingWindowGeneration, status, codingWindowFirstSecond(g.now-g.durations[1]))
		var bounds [2]int64
		for i, order := range []string{"reserved_at ASC", "reserved_at DESC"} {
			if err := query.Session(&gorm.Session{}).Order(order).Limit(1).Scan(&bounds[i]).Error; err != nil {
				return 0, 0, err
			}
		}
		if first == 0 || bounds[0] > 0 && bounds[0] < first {
			first = bounds[0]
		}
		last = max(last, bounds[1])
	}
	return codingWindowBucket(first), codingWindowBucket(last), nil
}

func (g *codingGateSnapshot) reservations() *gorm.DB {
	return DB.Select("id", "request_id", "seat_id").Where("user_subscription_id = ? AND status = ?", g.sub.Id, CodingReservationStatusReserved)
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
	_, err := rebuildCodingPlanGateState(context.Background(), sid, false)
	return err
}

func rebuildCodingPlanGateState(ctx context.Context, sid int, recoveryOnly bool) (bool, error) {
	owner, err := holdCodingPlanGateContext(ctx, sid)
	if err != nil {
		return false, err
	}
	defer unholdCodingPlanGate(sid, owner)
	g, err := readCodingGateSnapshot(ctx, sid)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, ErrCodingPlanSubscriptionMissing
	}
	if err != nil {
		return false, err
	}
	// 扫描后可能已经由管理员或另一节点完成恢复。
	if recoveryOnly && !g.sub.CodingGateRecovery {
		return false, nil
	}
	var legacy CodingPlanGateCompensation
	if g.sub.CodingGateRecovery {
		g.recoveryEpoch, err = common.RDB.Get(ctx, codingPlanGateReadyKey()).Result()
		if err != nil {
			return false, err
		}
		var epoch CodingPlanGateEpoch
		if err := DB.WithContext(ctx).First(&epoch, 1).Error; err != nil {
			return false, err
		}
		if epoch.Epoch != g.recoveryEpoch || epoch.Epoch == "" {
			return false, errCodingGateRebuilding
		}
		if err := legacyCodingGateEvents(DB.WithContext(ctx)).Where("user_subscription_id = ?", sid).Order("id DESC").Limit(1).Find(&legacy).Error; err != nil {
			return false, err
		}
		g.legacyThrough = legacy.Id
		if recoveryOnly && legacy.LastError == legacyRebuildRetry && legacy.NextRetryAt > common.GetTimestamp() {
			return false, nil
		}
	}
	if !g.sub.CodingEnabled && legacy.Id == 0 {
		if recoveryOnly {
			_, err := g.finishCodingPlanGateRecovery(ctx, owner)
			return false, err
		}
		return false, ErrCodingPlanSubscriptionMissing
	}
	err = g.rebuildLocked(ctx, owner)
	if err == nil {
		if !g.sub.CodingGateRecovery {
			return true, nil
		}
		var done bool
		done, err = g.finishCodingPlanGateRecovery(ctx, owner)
		if err == nil {
			return done, nil
		}
	}
	if legacy.Id > 0 {
		delay := [...]int64{30, 60, 120, 300}
		retry := legacyCodingGateEvents(DB.WithContext(ctx)).Where("id = ? AND attempts = ?", legacy.Id, legacy.Attempts).
			Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "next_retry_at": common.GetTimestamp() + delay[max(0, min(legacy.Attempts, len(delay)-1))], "last_error": legacyRebuildRetry})
		err = errors.Join(err, retry.Error)
	}
	return false, err
}

func (g *codingGateSnapshot) rebuildLocked(ctx context.Context, owner string) error {
	sid := g.sub.Id
	keys := codingPlanWindowAllKeys(sid)
	// 等待持有订阅锁且刚通过准入的事务，不在分页扫描期间持有数据库锁。
	var snapshot UserSubscription
	if err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return lockForUpdate(tx).Select("id", "coding_window_rev", "coding_window_generation").First(&snapshot, sid).Error
	}); err != nil {
		return err
	}
	if snapshot.CodingWindowGeneration != g.sub.CodingWindowGeneration {
		return errCodingGateRebuilding
	}
	hold := codingPlanGateHoldKey(sid)
	const pageSize = 500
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
	var released int64
	defer func() {
		if swapped {
			return
		}
		stale := append([]string{}, windowShadow...)
		stale = append(stale, leaseShadow...)
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if err := common.RDB.Unlink(cleanup, stale...).Err(); err != nil {
			common.SysLog(common.LogText("Coding Plan gate rebuild shadow cleanup failed for subscription %d: %s", sid, err.Error()))
		}
	}()

	renew := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(lastRenew) < 2*time.Second {
			return nil
		}
		lastRenew = time.Now()
		return renewCodingPlanGateHold(ctx, sid, owner)
	}
	amounts := make(map[int64]int64)
	from := codingWindowFirstSecond(g.now - g.durations[1])
	first, last, err := g.bucketRange(ctx)
	if err != nil {
		return err
	}
	bucketSize := pageSize
	if last-first > codingPlanWindowCounterLimit {
		bucketSize = codingGateLargeBucketPage
	}
	sparse := false
	for first <= last && last > 0 {
		rows, end, err := g.bucketPage(ctx, first, last, bucketSize, sparse)
		first = end + 1
		sparse = len(rows) < bucketSize/8
		if err != nil {
			return err
		}
		for _, row := range rows {
			amounts[codingWindowBucket(row.Start)] = row.Amount
		}
		if err := renew(); err != nil {
			return err
		}
	}

	var maxID int
	expiry := g.now + codingPlanConcurrencyLeaseMillis
	for {
		var rows []CodingPlanReservation
		if err := g.reservations().WithContext(ctx).Where("id > ?", maxID).Order("id").Limit(pageSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		leaseMembers := make([][]*redis.Z, len(leaseKeys))
		for _, r := range rows {
			maxID = r.Id
			seat := 0
			if g.seats[r.SeatId] > 0 {
				seat = r.SeatId
			}
			member := &redis.Z{Member: codingGateMember(r.RequestId), Score: float64(expiry)}
			for _, key := range codingPlanConcurrencyKeys(sid, seat) {
				idx := leaseIndex[key]
				leaseMembers[idx] = append(leaseMembers[idx], member)
			}
		}
		pipe := common.RDB.Pipeline()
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
		if err := renew(); err != nil {
			return err
		}
	}
	// 按版本追平比仅按新增 id 更强，扫描期间的修改、归零和新增都用已提交的桶快照覆盖。
	// hold 阻止事件被消费清理。交换时连同空桶的版本下界一起发布。
	var latest UserSubscription
	if err := DB.WithContext(ctx).Select("coding_window_rev", "coding_window_generation").First(&latest, sid).Error; err != nil {
		return err
	}
	if latest.CodingWindowGeneration != snapshot.CodingWindowGeneration || g.legacyThrough > 0 && (latest.CodingWindowRev != snapshot.CodingWindowRev || latest.CodingWindowRev != g.sub.CodingWindowRev) {
		return errCodingGateRebuilding
	}
	for cursor := snapshot.CodingWindowRev; cursor < latest.CodingWindowRev; {
		var events []CodingPlanGateCompensation
		if err := DB.WithContext(ctx).Select("window_bucket", "window_rev", "window_sum").
			Where("user_subscription_id = ? AND window_rev > ? AND window_rev <= ? AND "+codingGateKindColumn()+" IN ? AND "+codingGateValidWindow, sid, cursor, latest.CodingWindowRev, []string{gateSyncWindow, gateReleaseAll}).
			Order("window_rev").Limit(pageSize).Find(&events).Error; err != nil {
			return err
		}
		for _, e := range events {
			cursor = e.WindowRev
			if e.WindowSum > 0 && e.WindowBucket >= from/60 {
				amounts[e.WindowBucket] = e.WindowSum
			} else {
				delete(amounts, e.WindowBucket)
			}
		}
		if len(events) < pageSize {
			break
		}
		if err := renew(); err != nil {
			return err
		}
	}
	var used [2]int64
	var latestCenter int64
	for w, ms := range g.durations {
		scores := make([]*redis.Z, 0, bucketSize)
		quotas := make([]any, 0, 2*bucketSize)
		suffix := ":" + strconv.FormatInt(latest.CodingWindowRev, 10)
		flush := func() error {
			if len(scores) == 0 {
				return nil
			}
			pipe := common.RDB.Pipeline()
			defer pipe.Close()
			pipe.ZAdd(ctx, windowShadow[2*w], scores...)
			pipe.HSet(ctx, windowShadow[2*w+1], quotas...)
			for _, idx := range []int{2 * w, 2*w + 1} {
				pipe.PExpire(ctx, windowShadow[idx], shadowTTL)
			}
			if _, err := pipe.Exec(ctx); err != nil {
				return err
			}
			windowCounts[w] += int64(len(scores))
			scores, quotas = scores[:0], quotas[:0]
			return renew()
		}
		for bucket, amount := range amounts {
			center := codingWindowCenter(bucket)
			if center <= g.now-ms {
				continue
			}
			if amount > math.MaxInt64-used[w] {
				return errors.New("Coding Plan window quota overflow")
			}
			latestCenter = max(latestCenter, center)
			used[w] += amount
			scores = append(scores, &redis.Z{Member: bucket, Score: float64(center)})
			quotas = append(quotas, bucket, strconv.FormatInt(amount, 10)+suffix)
			if len(scores) == bucketSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
	}
	g.rebuiltApplied = strconv.FormatInt(latest.CodingWindowRev, 10) + ":" + strconv.FormatInt(latestCenter, 10)
	err = common.RDB.Watch(ctx, func(tx *redis.Tx) error {
		if g.recoveryEpoch != "" {
			if ready, err := tx.Get(ctx, codingPlanGateReadyKey()).Result(); err != nil || ready != g.recoveryEpoch {
				return errCodingGateRebuilding
			}
		}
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
		// 按本次实际替换的旧键计数，首建无需等待 lazyfree。
		for _, idx := range []int{0, 2} {
			count, err := tx.ZCard(ctx, keys[idx]).Result()
			if err != nil {
				return err
			}
			released = max(released, count)
		}
		pipe := tx.TxPipeline()
		defer pipe.Close()
		// 指针交换（RENAME）替代原子重建大键：阻塞只来自释放旧值，不再与成员总数成正比。
		for w, ms := range g.durations {
			ttl := codingWindowTTL(ms)
			for _, idx := range []int{2 * w, 2*w + 1} {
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
		pipe.Unlink(ctx, keys[6:]...)
		pipe.Set(ctx, hold+":generation", snapshot.CodingWindowGeneration, 0)
		pipe.Set(ctx, codingGateAppliedKey(sid), g.rebuiltApplied, 0)
		pipe.Set(ctx, codingPlanWindowFloorKey(sid), latest.CodingWindowRev, codingWindowTTL(g.durations[1]))
		legacy := codingLegacyWindowKeys(sid)
		for _, key := range leaseKeys {
			legacy = append(legacy, strings.Replace(key, ":v2:", ":v1:", 1))
		}
		removed := pipe.Unlink(ctx, legacy...)
		_, err := pipe.Exec(ctx)
		legacyCleanup = removed.Val() > 0
		return err
	}, slices.Concat([]string{hold, codingPlanGateReadyKey()}, windowShadow[:6], leaseShadow)...)
	if err != nil {
		return err
	}
	swapped = true
	codingGateRebuilt.Add(1)
	if g.sub.CodingGateRecovery {
		totals := &codingGateTotals{codingGateFinal: codingGateFinal{Count: windowCounts, Used: used}, leases: leaseCounts[0], seats: make(map[int]int64)}
		for id := range g.seats {
			totals.seats[id] = leaseCounts[leaseIndex[codingPlanSeatConcurrencyKey(sid, id)]]
		}
		g.rebuiltTotals = totals
	}
	if g.legacyThrough > 0 {
		v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
		rows := make([]codingWindowTotal, 0, pageSize)
		remaining := len(amounts)
		for bucket, amount := range amounts {
			remaining--
			rows = append(rows, codingWindowTotal{Start: bucket * 60, Amount: amount})
			if len(rows) < pageSize && remaining > 0 {
				continue
			}
			if ids, _, err := v.checkBuckets(ctx, g, rows); err != nil {
				return err
			} else if len(ids) != 0 {
				return errors.New("Coding Plan legacy window verification failed")
			}
			if err := renew(); err != nil {
				return err
			}
			rows = rows[:0]
		}
	}
	purgeCodingGateRedisFragmentation(ctx, released, legacyCleanup)
	// Redis 已完成替换和补写，进度写入失败不能让管理端漏记成功重建的审计。
	if err := g.completeGateCheck(ctx, "rebuilt"); err != nil {
		common.SysLog(common.LogText("Coding Plan gate rebuild checkpoint failed for subscription %d: %s", sid, err.Error()))
	}
	return nil
}

// 重建释放大旧键后，jemalloc 可能长期持有 RSS。仅对大规模重建做全局节流的
// best-effort MEMORY PURGE（非 jemalloc/受限环境返回错误可忽略）。
const (
	codingGatePurgeMinMembers     int64 = 10000
	codingGatePurgeThrottleMillis int64 = 60000
)

var codingGatePurgeThrottleScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return 0 end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
return 1
`)

func purgeCodingGateRedisFragmentation(ctx context.Context, memberCount int64, legacyCleanup bool) {
	if memberCount < codingGatePurgeMinMembers && !legacyCleanup {
		return
	}
	if codingPlanGateRedisReady() != nil {
		return
	}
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
