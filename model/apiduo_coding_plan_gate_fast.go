package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

var (
	codingGateFastBatch      = 200
	codingGateFastLeaseLimit = 1000
	codingGateFastCursor     codingGateScan
)

type CodingPlanGateFastStats struct {
	CodingPlanGateReconcileStats
	ReservedRows int
}

// 快检不推进深查进度。只有确认损坏后的整订阅重建才重置进度。
func ReconcileCodingPlanGateFastState(limit int) (stats CodingPlanGateFastStats, first error) {
	return ReconcileCodingPlanGateFastStateContext(context.Background(), limit)
}

func ReconcileCodingPlanGateFastStateContext(parent context.Context, limit int) (stats CodingPlanGateFastStats, first error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	defer func() {
		stats.ReservedRows = stats.RowsChecked
		stats.Duration = time.Since(started)
		stats.TimedOut = ctx.Err() != nil
		if stats.TimedOut && errors.Is(first, context.DeadlineExceeded) {
			first = nil
		}
	}()
	stats.RebuildReasons = make(map[string]int)
	if limit <= 0 {
		limit = codingGateFastBatch
	}
	if !codingGateFastCursor.mu.TryLock() {
		stats.Busy++
		return stats, nil
	}
	defer codingGateFastCursor.mu.Unlock()
	ids, err := codingGateFastCursor.candidates(ctx, limit)
	if err != nil || len(ids) == 0 {
		return stats, err
	}
	if err := codingPlanGateRedisReady(); err != nil {
		stats.Failures++
		return stats, err
	}
	v := codingGateVerifier{CodingPlanGateReconcileStats: &stats.CodingPlanGateReconcileStats, maintenance: parent}
	if err := DB.WithContext(ctx).Model(&CodingPlanGateCompensation{}).Select("COALESCE(MAX(id), 0)").Scan(&v.compensationCursor).Error; err != nil {
		return stats, err
	}
	for _, sid := range ids {
		if ctx.Err() != nil {
			break
		}
		stats.CheckedCandidates++
		err := v.checkFastSubscription(ctx, sid)
		if err != nil && !(errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil) {
			stats.Failures++
			if first == nil {
				first = fmt.Errorf("subscription %d: %w", sid, err)
			}
		}
		codingGateFastCursor.advance(sid)
	}
	return stats, first
}

func (v *codingGateVerifier) checkFastSubscription(ctx context.Context, sid int) error {
	busy, err := common.RDB.Exists(ctx, codingPlanGateHoldKey(sid)).Result()
	if err != nil {
		return err
	}
	if busy > 0 {
		v.Busy++
		return nil
	}
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return err
	}
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending {
		v.Busy++
		return nil
	}
	reason, missing, err := v.inspectFastGate(ctx, &g, nil, false)
	if err != nil || reason == "" || ctx.Err() != nil {
		return err
	}

	owner, err := holdCodingPlanGate(sid)
	if err == errCodingGateRebuilding {
		v.Busy++
		return nil
	}
	if err != nil {
		return err
	}
	defer unholdCodingPlanGate(sid, owner)
	current, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return err
	}
	if current.sub.CodingGateRecovery || current.sub.CodingResetPending || g.sub.CodingWindowGeneration != current.sub.CodingWindowGeneration || g.durations != current.durations {
		return nil
	}
	// 租约只复核仍在途的异常行；窗口和积压则须重新判断整个订阅的当前预期。
	reason, _, err = v.inspectFastGate(ctx, &current, missing, true)
	if err != nil || reason == "" {
		return err
	}
	return v.rebuild(ctx, &current, owner, reason)
}

func (v *codingGateVerifier) inspectFastGate(ctx context.Context, g *codingGateSnapshot, suspects []int, recheck bool) (string, []int, error) {
	sid := g.sub.Id
	query := DB.WithContext(ctx).Select("id", "request_id", "seat_id", "window_generation", "reserved_at", "reserved_quota").
		Where("user_subscription_id = ? AND status = ?", sid, CodingReservationStatusReserved)
	if len(suspects) > 0 {
		query = query.Where("id IN ?", suspects)
	}
	var rows []CodingPlanReservation
	if err := query.Limit(codingGateFastLeaseLimit + 1).Find(&rows).Error; err != nil {
		return "", nil, err
	}
	if recheck {
		v.RecheckedRows += len(rows)
	} else {
		v.RowsChecked += len(rows)
	}
	if len(rows) > codingGateFastLeaseLimit {
		return "reserved_backlog", nil, nil
	}
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	var missing []int
	var latest int64
	for batch := range slices.Chunk(rows, codingGatePipelineLimit/2) {
		leases := make([][2]*redis.FloatCmd, len(batch))
		for i, r := range batch {
			member := codingGateMember(r.RequestId)
			leases[i][0] = pipe.ZScore(ctx, codingPlanConcurrencyKey(sid), member)
			if g.seats[r.SeatId] > 0 {
				leases[i][1] = pipe.ZScore(ctx, codingPlanSeatConcurrencyKey(sid, r.SeatId), member)
			}
			if r.WindowGeneration == g.sub.CodingWindowGeneration && r.ReservedQuota > 0 {
				latest = max(latest, r.ReservedAt)
			}
		}
		if err := v.execCheck(ctx, pipe); err != nil {
			return "", nil, err
		}
		for i, pair := range leases {
			for _, lease := range pair {
				if lease != nil && lease.Val() <= float64(g.now) {
					missing = append(missing, batch[i].Id)
					break
				}
			}
		}
	}
	if len(missing) > 0 {
		return "lease_missing", missing, nil
	}
	if len(suspects) > 0 {
		return "", nil, nil
	}

	reason, err := v.checkFastWindows(ctx, g, latest)
	return reason, nil, err
}

// 短窗内有正金额记录则长窗也应存在。每窗最多查询一条已结算记录。
func (v *codingGateVerifier) checkFastWindows(ctx context.Context, g *codingGateSnapshot, latest int64) (string, error) {
	sid := g.sub.Id
	keys := codingPlanWindowAllKeys(sid)
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	var ttls [2][3]*redis.DurationCmd
	for w, duration := range g.durations {
		cutoff := codingWindowFirstSecond(g.now-duration) - 1
		if latest <= cutoff {
			var settled CodingPlanReservation
			err := DB.WithContext(ctx).Select("reserved_at").
				Where("user_subscription_id = ? AND status = ? AND window_generation = ?", sid, CodingReservationStatusSettled, g.sub.CodingWindowGeneration).
				Where("reserved_at > ? AND settled_quota > 0", cutoff).Limit(1).Find(&settled).Error
			if err != nil {
				return "", err
			}
			if settled.ReservedAt == 0 {
				continue
			}
			latest = settled.ReservedAt
		}
		ttls[w] = [3]*redis.DurationCmd{pipe.PTTL(ctx, keys[2*w]), pipe.PTTL(ctx, keys[2*w+1]), pipe.PTTL(ctx, keys[4+w])}
	}
	tombTTL := pipe.PTTL(ctx, codingPlanWindowZeroKey(sid))
	if err := v.execCheck(ctx, pipe); err != nil {
		return "", err
	}
	if tombTTL.Val() == -1 {
		return "tomb_ttl", nil
	}
	for _, ttl := range ttls {
		if ttl[0] == nil {
			continue
		}
		if ttl[0].Val() <= 0 || ttl[1].Val() <= 0 {
			return "window_missing", nil
		}
		// -2 表示缺失，交给深查有界修复；-1 表示永久键。
		if ttl[2].Val() == -1 {
			return "counter_ttl", nil
		}
	}
	return "", nil
}
