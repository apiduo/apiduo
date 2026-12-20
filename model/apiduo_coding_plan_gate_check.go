package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm/clause"
)

const codingGatePipelineLimit = 3000

var (
	codingGateVerifyBatchRows    = 500
	codingGateVerifyTickRows     = 100000
	codingGateVerifyTickDuration = 2 * time.Second
)

type CodingPlanGateCheck struct {
	UserSubscriptionId int `gorm:"primaryKey;autoIncrement:false"`
	CursorId           int
	ThroughId          int
	RecheckId          int
	Phase              string `gorm:"size:16"`
	Generation         int
	ShortSeconds       int64
	LongSeconds        int64
	RowsChecked        int64
	LastResult         string `gorm:"size:32"`
	RoundStartedAt     int64
	LastCheckedAt      int64
	LastCompletedAt    int64
	UpdatedAt          int64 `gorm:"autoUpdateTime:nano"`
}

// Commands 统计校验 pipeline 与清理 Lua 的命令，不包含锁、TIME 及重建写回。
type CodingPlanGateReconcileStats struct {
	CheckedCandidates, RowsChecked, RecheckedRows, Batches          int
	Commands, MaxPipelineCommands, Pruned, Busy, Failures, Rebuilds int
	RebuildReasons                                                  map[string]int
	Duration                                                        time.Duration
	TimedOut                                                        bool
}

type codingGateVerifier struct {
	*CodingPlanGateReconcileStats
	through            int
	compensationCursor int64
}

func (g *codingGateSnapshot) newGateCheck() CodingPlanGateCheck {
	return CodingPlanGateCheck{
		UserSubscriptionId: g.sub.Id,
		Phase:              "scan",
		Generation:         g.sub.CodingWindowGeneration,
		ShortSeconds:       g.durations[0] / 1000,
		LongSeconds:        g.durations[1] / 1000,
	}
}

func (g *codingGateSnapshot) completeGateCheck(result string) error {
	check := g.newGateCheck()
	check.LastResult = result
	check.LastCheckedAt = common.GetTimestamp()
	check.LastCompletedAt = check.LastCheckedAt
	return DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&check).Error
}

// 校验不持有跨批锁。并发重建已重置进度时，旧批次不得写回游标。
func (c *CodingPlanGateCheck) checkpoint(result string) (bool, error) {
	c.LastCheckedAt = common.GetTimestamp()
	c.LastResult = result
	if c.UpdatedAt == 0 {
		q := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(c)
		return q.RowsAffected == 1, q.Error
	}
	q := DB.Where("updated_at = ?", c.UpdatedAt).Select("*").Updates(c)
	return q.RowsAffected == 1, q.Error
}

func ReconcileCodingPlanGateState(limit int) (int, error) {
	stats, err := ReconcileCodingPlanGateStateWithStats(limit)
	return stats.Rebuilds, err
}

func ReconcileCodingPlanGateStateWithStats(limit int) (stats CodingPlanGateReconcileStats, first error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), codingGateVerifyTickDuration)
	defer cancel()
	defer func() {
		stats.Duration = time.Since(started)
		stats.TimedOut = ctx.Err() != nil
		if errors.Is(first, context.DeadlineExceeded) && stats.TimedOut {
			first = nil
		}
	}()
	stats.RebuildReasons = make(map[string]int)
	if ctx.Err() != nil || codingGateVerifyTickRows <= 0 {
		return stats, nil
	}
	if limit <= 0 {
		limit = 50
	}
	start := codingGateCursor.Load()
	ids, err := codingGateCandidates(ctx, start, limit)
	if err == nil && len(ids) == 0 && start != 0 {
		ids, err = codingGateCandidates(ctx, 0, limit)
	}
	if err != nil || len(ids) == 0 {
		return stats, err
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return stats, err
	}
	// 给新一轮固定上界，持续写入的订阅也能进入 final。新记录仍计入当轮汇总。
	verifier := codingGateVerifier{CodingPlanGateReconcileStats: &stats}
	db := DB.WithContext(ctx)
	if err := db.Model(&CodingPlanReservation{}).Select("COALESCE(MAX(id), 0)").Scan(&verifier.through).Error; err != nil {
		return stats, err
	}
	if err := db.Model(&CodingPlanGateCompensation{}).Select("COALESCE(MAX(id), 0)").Scan(&verifier.compensationCursor).Error; err != nil {
		return stats, err
	}
	for i, sid := range ids {
		remaining := codingGateVerifyTickRows - stats.RowsChecked - stats.RecheckedRows
		if remaining <= 0 || ctx.Err() != nil {
			break
		}
		// 每个候选至少分配一批，未使用的份额交给后面的订阅。
		share := min(remaining, max(codingGateVerifyBatchRows, remaining/(len(ids)-i)))
		stats.CheckedCandidates++
		err := verifier.verifySubscription(ctx, sid, share)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
			err = nil
		}
		if err != nil {
			stats.Failures++
			if first == nil {
				first = fmt.Errorf("subscription %d: %w", sid, err)
			}
		}
		if i == len(ids)-1 && len(ids) < limit {
			codingGateCursor.Store(0)
		} else {
			codingGateCursor.Store(int64(sid))
		}
	}
	return stats, first
}

func (v *codingGateVerifier) verifySubscription(ctx context.Context, sid, budget int) error {
	var check CodingPlanGateCheck
	if err := DB.WithContext(ctx).Where("user_subscription_id = ?", sid).Limit(1).Find(&check).Error; err != nil {
		return err
	}
	if check.Phase == "final" {
		return v.finishGateCheck(ctx, &check)
	}
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return err
	}
	if g.sub.CodingGateRecovery {
		return nil
	}
	if check.RoundStartedAt == 0 || !check.matches(&g) {
		next := g.newGateCheck()
		next.UpdatedAt, next.LastCompletedAt = check.UpdatedAt, check.LastCompletedAt
		next.RoundStartedAt = common.GetTimestamp()
		next.ThroughId = v.through
		check = next
	}
	if check.RecheckId > 0 {
		proceed, err := v.confirmGateDamage(ctx, &g, []int{check.RecheckId})
		if err != nil || !proceed {
			return err
		}
		check.CursorId, check.RecheckId = check.RecheckId, 0
		check.RowsChecked++
		budget--
		if saved, err := check.checkpoint("scan"); err != nil || !saved {
			return err
		}
	}
	for budget > 0 && ctx.Err() == nil {
		// 两层租约 + 两窗各两条命令。即使调大批量也不能突破硬上限。
		size := min(max(1, codingGateVerifyBatchRows), codingGatePipelineLimit/6, budget)
		var rows []CodingPlanReservation
		if err := g.reservations().WithContext(ctx).Where("id > ? AND id <= ?", check.CursorId, check.ThroughId).Order("id").Limit(size).Find(&rows).Error; err != nil {
			return err
		}
		budget -= len(rows)
		v.RowsChecked += len(rows)
		v.Batches++
		ids, _, err := v.checkMembers(ctx, &g, rows)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			if len(ids) > codingGateVerifyTickRows-v.RowsChecked-v.RecheckedRows || ctx.Err() != nil {
				// 只推进到首个疑点之前。即使每轮只容一行，下一轮也能直接复核。
				check.RecheckId = ids[0]
				for _, r := range rows {
					if r.Id == check.RecheckId {
						break
					}
					check.CursorId = r.Id
					check.RowsChecked++
				}
				_, err = check.checkpoint("recheck_pending")
				return err
			}
			proceed, err := v.confirmGateDamage(ctx, &g, ids)
			if err != nil || !proceed {
				return err
			}
			budget -= len(ids)
		}
		if len(rows) > 0 {
			check.CursorId = rows[len(rows)-1].Id
		}
		check.RowsChecked += int64(len(rows))
		if len(rows) < size {
			check.Phase = "final"
		}
		saved, err := check.checkpoint(check.Phase)
		if err != nil || !saved {
			return err
		}
		if check.Phase == "final" {
			return v.finishGateCheck(ctx, &check)
		}
	}
	return nil
}

func (c *CodingPlanGateCheck) matches(g *codingGateSnapshot) bool {
	return c.Generation == g.sub.CodingWindowGeneration && c.ShortSeconds*1000 == g.durations[0] && c.LongSeconds*1000 == g.durations[1]
}

func (v *codingGateVerifier) execCheck(ctx context.Context, pipe redis.Pipeliner) error {
	n := pipe.Len()
	if n > codingGatePipelineLimit {
		return errors.New("Coding Plan gate pipeline limit exceeded")
	}
	v.Commands += n
	v.MaxPipelineCommands = max(v.MaxPipelineCommands, n)
	cmds, err := pipe.Exec(ctx)
	if !errors.Is(err, redis.Nil) {
		return err
	}
	for _, cmd := range cmds {
		if err := cmd.Err(); err != nil && !errors.Is(err, redis.Nil) {
			return err
		}
	}
	return nil
}

func (v *codingGateVerifier) checkMembers(ctx context.Context, g *codingGateSnapshot, rows []CodingPlanReservation) ([]int, string, error) {
	type member struct {
		leases [2]*redis.FloatCmd
		scores [2]*redis.FloatCmd
		quotas [2]*redis.StringCmd
	}
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	sid := g.sub.Id
	keys := codingPlanWindowAllKeys(sid)
	members := make([]member, len(rows))
	for i := range rows {
		r, m := &rows[i], &members[i]
		id := codingGateMember(r.RequestId)
		if r.Status == CodingReservationStatusReserved {
			m.leases[0] = pipe.ZScore(ctx, codingPlanConcurrencyKey(sid), id)
			if g.seats[r.SeatId] > 0 {
				m.leases[1] = pipe.ZScore(ctx, codingPlanSeatConcurrencyKey(sid, r.SeatId), id)
			}
		}
		for w := range 2 {
			if g.windowAmount(r, w) > 0 {
				m.quotas[w] = pipe.HGet(ctx, keys[w*2+1], id)
				m.scores[w] = pipe.ZScore(ctx, keys[w*2], id)
			}
		}
	}
	if err := v.execCheck(ctx, pipe); err != nil {
		return nil, "", err
	}
	var ids []int
	var reason string
	for i, m := range members {
		r := &rows[i]
		issue := ""
		for _, lease := range m.leases {
			if lease != nil && lease.Val() <= float64(g.now) {
				issue = "lease_missing"
				break
			}
		}
		for w, quota := range m.quotas {
			if quota == nil || issue != "" {
				continue
			}
			if quota.Err() != nil || m.scores[w].Err() != nil {
				issue = "window_member"
				break
			}
			if value, err := quota.Int64(); err != nil || value != g.windowAmount(r, w) {
				issue = "window_value"
			}
		}
		if issue != "" {
			if reason == "" {
				reason = issue
			}
			ids = append(ids, r.Id)
		}
	}
	return ids, reason, nil
}

// 只复查异常行。锁内重新读取配置及有效行，避免将已提交的退款、调整或结算当成损坏。
func (v *codingGateVerifier) confirmGateDamage(ctx context.Context, before *codingGateSnapshot, ids []int) (bool, error) {
	sid := before.sub.Id
	owner, err := holdCodingPlanGate(sid)
	if err == errCodingGateRebuilding {
		v.Busy++
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unholdCodingPlanGate(sid, owner)
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return false, err
	}
	if g.sub.CodingGateRecovery || before.sub.CodingWindowGeneration != g.sub.CodingWindowGeneration || before.durations != g.durations {
		return false, nil
	}
	var rows []CodingPlanReservation
	if err := g.reservations().WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return false, err
	}
	v.RecheckedRows += len(rows)
	_, reason, err := v.checkMembers(ctx, &g, rows)
	if err != nil || reason == "" {
		return err == nil, err
	}
	return false, v.rebuild(ctx, &g, owner, reason)
}

func (v *codingGateVerifier) rebuild(ctx context.Context, g *codingGateSnapshot, owner, reason string) error {
	sid := g.sub.Id
	// hold 阻止补偿写 Redis，但不阻止结算或退款提交。给本轮新产生的待处理事件一次重放机会。
	if reason != "counter_missing" {
		var pending CodingPlanGateCompensation
		err := DB.WithContext(ctx).Select("id").Where("user_subscription_id = ? AND id > ? AND resolved_at = 0", sid, v.compensationCursor).Limit(1).Find(&pending).Error
		if err != nil {
			return err
		}
		if pending.Id != 0 {
			v.Busy++
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	v.RebuildReasons[reason]++
	if err := g.rebuildLocked(owner); err != nil {
		return fmt.Errorf("%s: %w", reason, err)
	}
	v.Rebuilds++
	return nil
}

func (v *codingGateVerifier) finishGateCheck(ctx context.Context, c *CodingPlanGateCheck) error {
	if ctx.Err() != nil {
		return nil
	}
	sid := c.UserSubscriptionId
	owner, err := holdCodingPlanGate(sid)
	if err == errCodingGateRebuilding {
		v.Busy++
		return nil
	}
	if err != nil {
		return err
	}
	defer unholdCodingPlanGate(sid, owner)
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return err
	}
	if g.sub.CodingGateRecovery {
		return nil
	}
	if !c.matches(&g) {
		next := g.newGateCheck()
		next.UpdatedAt, next.LastCompletedAt = c.UpdatedAt, c.LastCompletedAt
		_, err := next.checkpoint("snapshot_changed")
		return err
	}
	keys := append(codingPlanWindowAllKeys(sid), codingPlanGateHoldKey(sid))
	cmd := codingPlanPruneWindowsScript.Run(ctx, common.RDB, keys, g.durations[0], g.durations[1], codingGatePruneBatch, owner)
	v.Commands++
	if cmd.Err() != nil {
		return cmd.Err()
	}
	if cmd.Val() == "COUNTER_MISSING" {
		return v.rebuild(ctx, &g, owner, "counter_missing")
	}
	result, err := cmd.Int64Slice()
	if err != nil || len(result) != 6 {
		return errors.New("invalid Coding Plan gate prune response")
	}
	g.now = result[0]
	v.Pruned += int(result[1])
	if result[4] > 0 || result[5] > 0 {
		_, err = c.checkpoint("residue_pending")
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	matches, err := v.checkGateTotals(ctx, &g, owner)
	if err != nil {
		return err
	}
	if !matches {
		return v.rebuild(ctx, &g, owner, "aggregate_mismatch")
	}
	return g.completeGateCheck("clean")
}

// 以清理脚本的 Redis TIME 为准，一条 SQL 同时计算两窗及各席位租约，不跨批累加金额。
func (v *codingGateVerifier) checkGateTotals(ctx context.Context, g *codingGateSnapshot, owner string) (bool, error) {
	sid := g.sub.Id
	short, long := (g.now-g.durations[0])/1000, (g.now-g.durations[1])/1000
	active := g.reservations().Model(&CodingPlanReservation{}).Select(`seat_id, status, reserved_at,
 CASE WHEN window_generation = ? THEN
 CASE WHEN status = ? THEN reserved_quota ELSE settled_quota END ELSE 0 END AS amount`,
		g.sub.CodingWindowGeneration, CodingReservationStatusReserved)
	var totals []struct {
		SeatId                                             int
		Leases, ShortCount, LongCount, ShortUsed, LongUsed int64
	}
	err := DB.WithContext(ctx).Table("(?) AS active", active).Select(`seat_id,
 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END),0) AS leases,
 COALESCE(SUM(CASE WHEN reserved_at > ? AND amount > 0 THEN 1 ELSE 0 END),0) AS short_count,
 COALESCE(SUM(CASE WHEN reserved_at > ? AND amount > 0 THEN 1 ELSE 0 END),0) AS long_count,
 COALESCE(SUM(CASE WHEN reserved_at > ? AND amount > 0 THEN amount ELSE 0 END),0) AS short_used,
 COALESCE(SUM(CASE WHEN reserved_at > ? AND amount > 0 THEN amount ELSE 0 END),0) AS long_used`,
		CodingReservationStatusReserved, short, long, short, long).Group("seat_id").Scan(&totals).Error
	if err != nil {
		return false, err
	}
	var counts, used [2]int64
	var leases int64
	seats := make(map[int]int64, len(totals))
	for _, row := range totals {
		counts[0] += row.ShortCount
		counts[1] += row.LongCount
		if row.ShortUsed > math.MaxInt64-used[0] || row.LongUsed > math.MaxInt64-used[1] {
			return false, errors.New("Coding Plan window quota overflow")
		}
		used[0] += row.ShortUsed
		used[1] += row.LongUsed
		leases += row.Leases
		seats[row.SeatId] = row.Leases
	}
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	keys := codingPlanWindowAllKeys(sid)
	var cards, lens [2]*redis.IntCmd
	var counters [2]*redis.StringCmd
	var ttls [6]*redis.DurationCmd
	for w := range 2 {
		cards[w] = pipe.ZCard(ctx, keys[2*w])
		lens[w] = pipe.HLen(ctx, keys[2*w+1])
		counters[w] = pipe.Get(ctx, keys[4+w])
	}
	for i, key := range keys {
		ttls[i] = pipe.PTTL(ctx, key)
	}
	minScore := strconv.FormatInt(g.now+1, 10)
	subscription := pipe.ZCount(ctx, codingPlanConcurrencyKey(sid), minScore, "+inf")
	seatCounts := make(map[int]*redis.IntCmd)
	for id, limit := range g.seats {
		if limit <= 0 {
			continue
		}
		if pipe.Len() >= codingGatePipelineLimit-1 {
			if err := v.execCheck(ctx, pipe); err != nil {
				return false, err
			}
		}
		seatCounts[id] = pipe.ZCount(ctx, codingPlanSeatConcurrencyKey(sid, id), minScore, "+inf")
	}
	hold := pipe.Get(ctx, codingPlanGateHoldKey(sid))
	if err := v.execCheck(ctx, pipe); err != nil {
		return false, err
	}
	if hold.Val() != owner {
		return false, errors.New("Coding Plan gate hold expired")
	}
	for _, ttl := range ttls {
		if ttl.Val() == -1 {
			return false, nil
		}
	}
	for w, counter := range counters {
		value, err := counter.Int64()
		if err != nil && !(errors.Is(err, redis.Nil) && counts[w] == 0) {
			return false, nil
		}
		if value != used[w] || cards[w].Val() != counts[w] || lens[w].Val() != counts[w] {
			return false, nil
		}
	}
	for id, count := range seatCounts {
		if count.Val() != seats[id] {
			return false, nil
		}
	}
	return subscription.Val() == leases, nil
}
