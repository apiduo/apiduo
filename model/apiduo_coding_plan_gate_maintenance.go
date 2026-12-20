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
	if err == nil && !ok {
		return "", errCodingGateRebuilding
	}
	if err != nil {
		return "", newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return owner, nil
}

var codingGateUnholdScript = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`)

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
	var maxID int
	var used [2]int64
	var scores [2][]*redis.Z
	var quotas [2][]any
	leases := map[string][]*redis.Z{codingPlanConcurrencyKey(sid): nil}
	for id := range g.seats {
		leases[codingPlanSeatConcurrencyKey(sid, id)] = nil
	}
	expiry := g.now + codingPlanConcurrencyLeaseMillis
	// 分页丢弃 DB 行，Redis 的原子替换仍只做一次 EXEC。
	const pageSize = 500
	var rows []CodingPlanReservation
	for {
		if err := g.reservations().Where("id > ?", maxID).Order("id").Limit(pageSize).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			r := &rows[i]
			maxID = r.Id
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
		if len(rows) < pageSize {
			break
		}
	}
	err := common.RDB.Watch(ctx, func(tx *redis.Tx) error {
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
			if err := codingGateCatchUpScript.Run(ctx, common.RDB, addKeys, owner, r.RequestId, r.ReservedAt*1000, g.windowAmount(r, 0), g.windowAmount(r, 1), g.durations[0], g.durations[1], expiry, codingPlanConcurrencyLeaseMillis).Err(); err != nil {
				return err
			}
		}
		if len(rows) < pageSize {
			break
		}
	}
	// Redis 已完成替换和补写，进度写入失败不能让管理端漏记成功重建的审计。
	if err := g.completeGateCheck("rebuilt"); err != nil {
		common.SysLog(common.LogText("Coding Plan gate rebuild checkpoint failed for subscription %d: %s", sid, err.Error()))
	}
	return nil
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

func codingGateCandidates(ctx context.Context, afterID int64, limit int) ([]int, error) {
	var ids []int
	err := codingGateActiveSubscriptions(DB.WithContext(ctx), common.GetTimestamp()-3600).
		Where("r.user_subscription_id > ? AND s.coding_gate_recovery = ?", afterID, false).
		Limit(limit).Pluck("r.user_subscription_id", &ids).Error
	if err != nil {
		return nil, err
	}
	// 即使最后一笔在两轮之间退款或过期，仍要完成已经开始的校验。
	var pending []int
	err = DB.WithContext(ctx).Table(DB.NamingStrategy.TableName("CodingPlanGateCheck")+" AS c").
		Joins("JOIN "+DB.NamingStrategy.TableName("UserSubscription")+" AS s ON s.id = c.user_subscription_id").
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
