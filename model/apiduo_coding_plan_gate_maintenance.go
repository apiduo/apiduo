package model

import (
	"context"
	"errors"
	"math"
	"slices"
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
	if err != nil || !ok {
		return "", newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return owner, nil
}

func unholdCodingPlanGate(sid int, owner string) {
	const release = `if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`
	if err := common.RDB.Eval(context.Background(), release, []string{codingPlanGateHoldKey(sid)}, owner).Err(); err != nil {
		common.SysLog(common.LogText("Coding Plan gate unlock failed for subscription %d: %s", sid, err.Error()))
	}
}

type codingGateSnapshot struct {
	sub       UserSubscription
	seats     map[int]int
	now       int64
	durations [2]int64
}

func readCodingGateSnapshot(sid int) (codingGateSnapshot, error) {
	var g codingGateSnapshot
	if err := DB.First(&g.sub, sid).Error; err != nil {
		return g, err
	}
	short, long := g.sub.CodingWindowSeconds()
	g.durations = [2]int64{short * 1000, long * 1000}
	if g.sub.CodingTeamSeats > 0 {
		var seats []CodingPlanSeat
		if err := DB.Select("id", "concurrency_limit").Where("user_subscription_id = ?", sid).Find(&seats).Error; err != nil {
			return g, err
		}
		g.seats = make(map[int]int, len(seats))
		for _, seat := range seats {
			g.seats[seat.Id] = seat.effectiveConcurrencyLimit(&g.sub)
		}
	}
	now, err := common.RDB.Time(context.Background()).Result()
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
const codingGateCatchUpScript = `
if redis.call('GET',KEYS[1]) ~= ARGV[1] then return redis.error_reply('gate hold expired') end
for i=1,2 do
  local amount = tonumber(ARGV[3+i])
  if amount > 0 then
    local z, h, used = KEYS[2*i], KEYS[2*i+1], KEYS[5+i]
    if redis.call('HSETNX',h,ARGV[2],ARGV[3+i]) == 1 then
      redis.call('INCRBY',used,ARGV[3+i])
    end
    redis.call('ZADD',z,'NX',ARGV[3],ARGV[2])
    local ttl = tonumber(ARGV[5+i])*2
    redis.call('PEXPIRE',z,ttl)
    redis.call('PEXPIRE',h,ttl)
    redis.call('PEXPIRE',used,ttl)
  end
end
for i=8,#KEYS do
  redis.call('ZADD',KEYS[i],'NX',ARGV[8],ARGV[2])
  redis.call('PEXPIRE',KEYS[i],tonumber(ARGV[9])*4)
end
return 'OK'
`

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

func RebuildCodingPlanGateState(subscriptionId int) error {
	sid := subscriptionId
	owner, err := holdCodingPlanGate(sid)
	if err != nil {
		return err
	}
	defer unholdCodingPlanGate(sid, owner)
	g, err := readCodingGateSnapshot(sid)
	if err != nil {
		return err
	}
	var rows []CodingPlanReservation
	query := g.reservations()
	if err := query.Find(&rows).Error; err != nil {
		return err
	}
	keys := codingPlanWindowAllKeys(sid)
	hold := codingPlanGateHoldKey(sid)
	ctx := context.Background()
	var maxID int
	var used [2]int64
	var scores [2][]*redis.Z
	var quotas [2][]any
	leases := map[string][]*redis.Z{codingPlanConcurrencyKey(sid): nil}
	for id := range g.seats {
		leases[codingPlanSeatConcurrencyKey(sid, id)] = nil
	}
	expiry := g.now + codingPlanConcurrencyLeaseMillis
	for i := range rows {
		r := &rows[i]
		maxID = max(maxID, r.Id)
		if r.Status == CodingReservationStatusReserved {
			seatID := 0
			if g.seats[r.SeatId] > 0 {
				seatID = r.SeatId
			}
			for _, key := range codingPlanConcurrencyKeys(sid, seatID) {
				leases[key] = append(leases[key], &redis.Z{Member: r.RequestId, Score: float64(expiry)})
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
			used[w] += amount
			scores[w] = append(scores[w], &redis.Z{Member: r.RequestId, Score: float64(r.ReservedAt * 1000)})
			quotas[w] = append(quotas[w], r.RequestId, amount)
		}
	}
	err = common.RDB.Watch(ctx, func(tx *redis.Tx) error {
		if current, err := tx.Get(ctx, hold).Result(); err != nil || current != owner {
			return errors.New("Coding Plan gate hold expired")
		}
		pipe := tx.TxPipeline()
		defer pipe.Close()
		pipe.Del(ctx, keys...)
		for w, ms := range g.durations {
			ttl := time.Duration(2*ms) * time.Millisecond
			if len(scores[w]) > 0 {
				// 大窗口拆分命令以限制单条命令参数个数，仍在同一次 EXEC 中替换。
				for chunk := range slices.Chunk(scores[w], 4096) {
					pipe.ZAdd(ctx, keys[w*2], chunk...)
				}
				for chunk := range slices.Chunk(quotas[w], 8192) {
					pipe.HSet(ctx, keys[w*2+1], chunk...)
				}
				pipe.PExpire(ctx, keys[w*2], ttl)
				pipe.PExpire(ctx, keys[w*2+1], ttl)
			}
			pipe.Set(ctx, keys[4+w], used[w], ttl)
		}
		for key, members := range leases {
			pipe.ZRemRangeByRank(ctx, key, 0, -1)
			if len(members) > 0 {
				pipe.ZAdd(ctx, key, members...)
				pipe.PExpire(ctx, key, time.Duration(codingPlanConcurrencyLeaseMillis*4)*time.Millisecond)
			}
		}
		_, err := pipe.Exec(ctx)
		return err
	}, hold)
	if err != nil {
		return err
	}
	var late []CodingPlanReservation
	if err := query.Where("id > ?", maxID).Find(&late).Error; err != nil {
		return err
	}
	for i := range late {
		r := &late[i]
		addKeys := append([]string{hold}, keys...)
		if r.Status == CodingReservationStatusReserved {
			seatID := 0
			if g.seats[r.SeatId] > 0 {
				seatID = r.SeatId
			}
			addKeys = append(addKeys, codingPlanConcurrencyKeys(sid, seatID)...)
		}
		if err := common.RDB.Eval(ctx, codingGateCatchUpScript, addKeys, owner, r.RequestId, r.ReservedAt*1000, g.windowAmount(r, 0), g.windowAmount(r, 1), g.durations[0], g.durations[1], expiry, codingPlanConcurrencyLeaseMillis).Err(); err != nil {
			return err
		}
	}
	return nil
}

func codingPlanGateNeedsRebuild(sid int) (bool, error) {
	g, err := readCodingGateSnapshot(sid)
	if err != nil {
		return false, err
	}
	var rows []CodingPlanReservation
	if err := g.reservations().Find(&rows).Error; err != nil {
		return false, err
	}
	ctx := context.Background()
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	keys := codingPlanWindowAllKeys(sid)
	var leases []*redis.FloatCmd
	type windowMember struct {
		amount int64
		value  *redis.StringCmd
		score  *redis.FloatCmd
	}
	var windows []windowMember
	var used [2]int64
	var counters [2]*redis.StringCmd
	for i := range rows {
		r := &rows[i]
		if r.Status == CodingReservationStatusReserved {
			leases = append(leases, pipe.ZScore(ctx, codingPlanConcurrencyKey(sid), r.RequestId))
			if g.seats[r.SeatId] > 0 {
				leases = append(leases, pipe.ZScore(ctx, codingPlanSeatConcurrencyKey(sid, r.SeatId), r.RequestId))
			}
		}
		for w := range 2 {
			amount := g.windowAmount(r, w)
			if amount == 0 {
				continue
			}
			if amount > math.MaxInt64-used[w] {
				return false, errors.New("Coding Plan window quota overflow")
			}
			used[w] += amount
			windows = append(windows, windowMember{amount, pipe.HGet(ctx, keys[w*2+1], r.RequestId), pipe.ZScore(ctx, keys[w*2], r.RequestId)})
		}
	}
	for w := range counters {
		counters[w] = pipe.Get(ctx, keys[4+w])
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	}
	for _, lease := range leases {
		if lease.Val() <= float64(g.now) {
			return true, nil
		}
	}
	for _, window := range windows {
		value, err := window.value.Int64()
		if err != nil || value != window.amount || window.score.Err() != nil {
			return true, nil
		}
	}
	for w, counter := range counters {
		value, err := counter.Int64()
		if (err != nil && !errors.Is(err, redis.Nil)) || value != used[w] {
			return true, nil
		}
	}
	return false, nil
}

// 轮转扫描起点，避免前一批长请求长期占据全部名额。
var codingGateCursor atomic.Int64

func codingGateCandidates(afterID int64, limit int) ([]int, error) {
	// Match EffectiveCodingWindowSeconds, allowing an extra hour only for the coarse DB scan.
	const active = `r.status = ? OR (r.status = ? AND r.window_generation = s.coding_window_generation
		AND r.reserved_at > ? - CASE
			WHEN COALESCE(NULLIF(s.coding_window_short_seconds, 0), ?) >= ?
			 AND COALESCE(NULLIF(s.coding_window_short_seconds, 0), ?) < s.coding_window_long_seconds
			 AND s.coding_window_long_seconds <= ? THEN s.coding_window_long_seconds
			ELSE ? END)`
	var ids []int
	err := DB.Table(DB.NamingStrategy.TableName("CodingPlanReservation")+" AS r").
		Joins("JOIN "+DB.NamingStrategy.TableName("UserSubscription")+" AS s ON s.id = r.user_subscription_id").
		Where("r.user_subscription_id > ?", afterID).
		Where(active, CodingReservationStatusReserved, CodingReservationStatusSettled, common.GetTimestamp()-3600,
			codingplan.DefaultWindowShortSeconds, codingplan.MinWindowSeconds, codingplan.DefaultWindowShortSeconds,
			codingplan.MaxWindowSeconds, codingplan.DefaultWindowLongSeconds).
		Distinct("r.user_subscription_id").Order("r.user_subscription_id").Limit(limit).Pluck("r.user_subscription_id", &ids).Error
	return ids, err
}

func ReconcileCodingPlanGateState(limit int) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	start := codingGateCursor.Load()
	ids, err := codingGateCandidates(start, limit)
	if err == nil && len(ids) == 0 && start != 0 {
		ids, err = codingGateCandidates(0, limit)
	}
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return 0, err
	}
	if len(ids) == limit {
		codingGateCursor.Store(int64(ids[len(ids)-1]))
	} else {
		codingGateCursor.Store(0)
	}
	return reconcileCodingGateIDs(ids)
}

func reconcileCodingGateIDs(ids []int) (int, error) {
	var count int
	var first error
	for _, sid := range ids {
		needed, err := codingPlanGateNeedsRebuild(sid)
		if err == nil && needed {
			err = RebuildCodingPlanGateState(sid)
			if err == nil {
				count++
			}
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return count, first
}
