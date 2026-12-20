package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm/clause"
)

const codingGatePipelineLimit = 3000
const codingGateLargeBucketPage = 1250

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
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending {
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
		proceed, err := v.confirmGateDamage(ctx, &g, []int{check.RecheckId}, check.Phase)
		if err != nil || !proceed {
			return err
		}
		check.CursorId, check.RecheckId = check.RecheckId, 0
		check.RowsChecked++
		budget--
		if saved, err := check.checkpoint(check.Phase); err != nil || !saved {
			return err
		}
	}
	sparse := false
	for budget > 0 && ctx.Err() == nil {
		size := min(max(1, codingGateVerifyBatchRows), codingGatePipelineLimit/6, budget)
		var ids []int
		var count, next int
		var done bool
		if check.Phase == "scan" {
			var rows []CodingPlanReservation
			if err := g.reservations().WithContext(ctx).Where("id > ? AND id <= ?", check.CursorId, check.ThroughId).Order("id").Limit(size).Find(&rows).Error; err != nil {
				return err
			}
			count = len(rows)
			if count > 0 {
				next = rows[count-1].Id
			}
			done = count < size
			ids, _, err = v.checkMembers(ctx, &g, rows)
		} else {
			// buckets 阶段的 cursor/through/recheck 均为分钟编号。范围分页限制每次 SQL 的桶数。
			first := max(int64(check.CursorId+1), codingWindowFirstSecond(g.now-g.durations[1])/60)
			if int64(check.ThroughId)-first > codingPlanWindowCounterLimit {
				size = min(budget, codingGateLargeBucketPage, codingGatePipelineLimit/2)
			}
			rows, last, queryErr := g.bucketPage(ctx, first, int64(check.ThroughId), size, sparse)
			sparse = len(rows) < size/8
			if queryErr != nil {
				return queryErr
			}
			count, next, done = len(rows), int(last), int(last) >= check.ThroughId
			ids, _, err = v.checkBuckets(ctx, &g, rows)
		}
		if err != nil {
			return err
		}
		budget -= count
		v.RowsChecked += count
		v.Batches++
		if len(ids) > 0 {
			if len(ids) > budget || ctx.Err() != nil {
				check.RecheckId = ids[0]
				_, err = check.checkpoint("recheck_pending")
				return err
			}
			proceed, err := v.confirmGateDamage(ctx, &g, ids, check.Phase)
			if err != nil || !proceed {
				return err
			}
			budget -= len(ids)
		}
		check.CursorId = next
		check.RowsChecked += int64(count)
		if done && check.Phase == "scan" {
			first, last, err := g.bucketRange(ctx)
			if err != nil {
				return err
			}
			check.Phase = "buckets"
			check.CursorId = int(first) - 1
			check.ThroughId = int(last)
			if last == 0 {
				check.Phase = "final"
			}
		} else if done {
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
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	leases := make([][2]*redis.FloatCmd, len(rows))
	for i, r := range rows {
		id := codingGateMember(r.RequestId)
		leases[i][0] = pipe.ZScore(ctx, codingPlanConcurrencyKey(g.sub.Id), id)
		if g.seats[r.SeatId] > 0 {
			leases[i][1] = pipe.ZScore(ctx, codingPlanSeatConcurrencyKey(g.sub.Id, r.SeatId), id)
		}
	}
	if err := v.execCheck(ctx, pipe); err != nil {
		return nil, "", err
	}
	var ids []int
	for i, pair := range leases {
		for _, lease := range pair {
			if lease != nil && lease.Val() <= float64(g.now) {
				ids = append(ids, rows[i].Id)
				break
			}
		}
	}
	if len(ids) > 0 {
		return ids, "lease_missing", nil
	}
	return nil, "", nil
}

func (v *codingGateVerifier) checkBuckets(ctx context.Context, g *codingGateSnapshot, rows []codingWindowTotal) ([]int, string, error) {
	keys := codingPlanWindowAllKeys(g.sub.Id)
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	var fields [2][]string
	var scores [2]*redis.FloatSliceCmd
	var values [2]*redis.SliceCmd
	for w, ms := range g.durations {
		for _, row := range rows {
			b := codingWindowBucket(row.Start)
			if codingWindowCenter(b) > g.now-ms {
				fields[w] = append(fields[w], strconv.FormatInt(b, 10))
			}
		}
		if len(fields[w]) > 0 {
			scores[w] = pipe.ZMScore(ctx, keys[2*w], fields[w]...)
			values[w] = pipe.HMGet(ctx, keys[2*w+1], fields[w]...)
		}
	}
	var legacy [2][]*redis.FloatCmd
	if err := v.execCheck(ctx, pipe); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "unknown command") {
			return nil, "", err
		}
		// Redis 6.2 之前没有 ZMSCORE。
		for w, list := range fields {
			for _, id := range list {
				legacy[w] = append(legacy[w], pipe.ZScore(ctx, keys[2*w], id))
			}
		}
		if err := v.execCheck(ctx, pipe); err != nil {
			return nil, "", err
		}
	}
	var ids []int
	var reason string
	var pos [2]int
	for _, row := range rows {
		b := codingWindowBucket(row.Start)
		bad := ""
		for w, ms := range g.durations {
			if codingWindowCenter(b) <= g.now-ms {
				continue
			}
			i := pos[w]
			pos[w]++
			if err := values[w].Err(); err != nil {
				return nil, "", err
			}
			var score float64
			if legacy[w] != nil {
				score = legacy[w][i].Val()
			} else {
				score = scores[w].Val()[i]
			}
			raw, _ := values[w].Val()[i].(string)
			quota, version, _ := strings.Cut(raw, ":")
			amount, err := strconv.ParseInt(quota, 10, 64)
			rev, revErr := strconv.ParseInt(version, 10, 64)
			switch {
			case score != float64(codingWindowCenter(b)) || err != nil:
				bad = "window_member"
			case amount != row.Amount:
				bad = "window_value"
			case revErr != nil || rev < 0 || rev > g.sub.CodingWindowRev || version != strconv.FormatInt(rev, 10):
				bad = "window_rev"
			}
		}
		if bad != "" {
			ids = append(ids, int(b))
			reason = bad
		}
	}
	return ids, reason, nil
}

// 只复查异常行。锁内重新读取配置及有效行，避免将已提交的退款、调整或结算当成损坏。
func (v *codingGateVerifier) confirmGateDamage(ctx context.Context, before *codingGateSnapshot, ids []int, phase string) (bool, error) {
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
	var reason string
	v.RecheckedRows += len(ids)
	if phase == "scan" {
		var rows []CodingPlanReservation
		if err := g.reservations().WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return false, err
		}
		_, reason, err = v.checkMembers(ctx, &g, rows)
	} else {
		starts := make([]int64, len(ids))
		for i, b := range ids {
			starts[i] = int64(b) * 60
		}
		var rows []codingWindowTotal
		if err := g.sub.windowRows(DB.WithContext(ctx)).Where("reserved_at >= ? AND reserved_at < ? AND ("+codingBucketStartSQL+") IN ?", starts[0], starts[len(starts)-1]+60, starts).
			Select(codingBucketStartSQL + " AS start, " + codingBucketSum + " AS amount").Group(codingBucketStartSQL).Having(codingBucketSum + " > 0").Scan(&rows).Error; err != nil {
			return false, err
		}
		_, reason, err = v.checkBuckets(ctx, &g, rows)
	}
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
	// 大窗整订阅重建可能超过校验预算，持久标记后由下一轮恢复队列独占处理。
	if g.durations[1] > codingPlanWindowCounterLimit*60000 {
		count, err := common.RDB.ZCard(ctx, codingPlanWindowLongZSetKey(sid)).Result()
		v.Commands++
		if err != nil {
			return err
		}
		if count == 0 {
			first, last, err := g.bucketRange(ctx)
			if err != nil {
				return err
			}
			count = last - first
		}
		if count > codingPlanWindowCounterLimit {
			v.RebuildReasons["queued_"+reason]++
			return DB.WithContext(ctx).Model(&UserSubscription{}).Where("id = ? AND coding_window_generation = ?", sid, g.sub.CodingWindowGeneration).UpdateColumn("coding_gate_recovery", true).Error
		}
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
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending {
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
	if cmd.Val() == "CREDIT_EXPIRED" {
		pending, queryErr := pendingCodingWindowCredit(DB.WithContext(ctx), sid)
		if queryErr != nil {
			return queryErr
		}
		if pending {
			return v.rebuild(ctx, &g, owner, "credit_expired")
		}
		cmd = codingPlanPruneWindowsScript.Run(ctx, common.RDB, keys, g.durations[0], g.durations[1], codingGatePruneBatch, owner, 1)
		v.Commands++
	}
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
	// 活跃信用可能已在 DB 入账但尚未同步，待其清除后再核对。孤儿信用到期由上一段剪枝。
	v.Commands += 2
	inflight, err := common.RDB.HLen(ctx, codingPlanInflightQuotaKey(sid)).Result()
	if err != nil {
		return err
	}
	if n, err := common.RDB.ZCard(ctx, codingPlanInflightExpireKey(sid)).Result(); err != nil {
		return err
	} else if n != inflight {
		return v.rebuild(ctx, &g, owner, "inflight_mismatch")
	} else if n > 0 {
		v.Busy++
		_, err = c.checkpoint("inflight_pending")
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

// 以清理脚本的 TIME 为准重新汇总，避免跨轮累加已改变的金额。
func (v *codingGateVerifier) checkGateTotals(ctx context.Context, g *codingGateSnapshot, owner string) (bool, error) {
	sid := g.sub.Id
	short, long := codingWindowFirstSecond(g.now-g.durations[0]), codingWindowFirstSecond(g.now-g.durations[1])
	var totals struct{ ShortCount, LongCount, ShortUsed, LongUsed int64 }
	active := g.sub.windowRows(DB.WithContext(ctx)).Where("reserved_at >= ?", long).
		Select(codingBucketStartSQL + " AS bucket_start, " + codingBucketSum + " AS amount").Group(codingBucketStartSQL)
	err := DB.WithContext(ctx).Table("(?) AS active", active).Where("amount > 0").Select(`
        COUNT(CASE WHEN bucket_start >= ? THEN 1 END) AS short_count, COUNT(*) AS long_count,
        COALESCE(SUM(CASE WHEN bucket_start >= ? THEN amount ELSE 0 END),0) AS short_used,
        COALESCE(SUM(amount),0) AS long_used`, short, short).Scan(&totals).Error
	if err != nil {
		return false, err
	}
	counts := [2]int64{totals.ShortCount, totals.LongCount}
	used := [2]int64{totals.ShortUsed, totals.LongUsed}
	var groups []struct {
		SeatId int
		Leases int64
	}
	if err := g.reservations().WithContext(ctx).Model(&CodingPlanReservation{}).Select("seat_id,COUNT(*) AS leases").Group("seat_id").Scan(&groups).Error; err != nil {
		return false, err
	}
	seats := make(map[int]int64, len(groups))
	var leases int64
	for _, row := range groups {
		leases += row.Leases
		seats[row.SeatId] = row.Leases
	}
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	keys := codingPlanWindowAllKeys(sid)
	var cards, lens [2]*redis.IntCmd
	var counters [2]*redis.StringCmd
	ttls := make([]*redis.DurationCmd, len(keys))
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
