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
	FinalState         string `gorm:"type:text"`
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
	FinalPages                                                      int
	MaxHold                                                         time.Duration
}

type codingGateVerifier struct {
	*CodingPlanGateReconcileStats
	through            int
	compensationCursor int64
	maintenance        context.Context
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

func (g *codingGateSnapshot) completeGateCheck(ctx context.Context, result string) error {
	check := g.newGateCheck()
	check.LastResult = result
	check.LastCheckedAt = common.GetTimestamp()
	check.LastCompletedAt = check.LastCheckedAt
	return DB.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&check).Error
}

// 校验不持有跨批锁。并发重建已重置进度时，旧批次不得写回游标。
func (c *CodingPlanGateCheck) checkpoint(result string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.LastCheckedAt = common.GetTimestamp()
	c.LastResult = result
	if c.UpdatedAt == 0 {
		q := DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(c)
		return q.RowsAffected == 1, q.Error
	}
	q := DB.WithContext(ctx).Where("updated_at = ?", c.UpdatedAt).Select("*").Updates(c)
	return q.RowsAffected == 1, q.Error
}

func ReconcileCodingPlanGateState(limit int) (int, error) {
	stats, err := ReconcileCodingPlanGateStateWithStats(limit)
	return stats.Rebuilds, err
}

func ReconcileCodingPlanGateStateWithStats(limit int) (stats CodingPlanGateReconcileStats, first error) {
	return ReconcileCodingPlanGateStateWithStatsContext(context.Background(), limit)
}

func ReconcileCodingPlanGateStateWithStatsContext(parent context.Context, limit int) (stats CodingPlanGateReconcileStats, first error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, codingGateVerifyTickDuration)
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
	if !codingGateCursor.mu.TryLock() {
		stats.Busy++
		return stats, nil
	}
	defer codingGateCursor.mu.Unlock()
	ids, err := codingGateCursor.candidates(ctx, limit)
	if err != nil || len(ids) == 0 {
		return stats, err
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return stats, err
	}
	// 给新一轮固定上界，持续写入的订阅也能进入 final。新记录仍计入当轮汇总。
	verifier := codingGateVerifier{CodingPlanGateReconcileStats: &stats, maintenance: parent}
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
		codingGateCursor.advance(sid)
	}
	return stats, first
}

// During scan/buckets FinalState stores only an interrupted page. The
// transition to final clears it before starting the independent aggregation.
type gateScanPage struct {
	Width  int
	Rev    int64
	Dense  *codingGateMinute
	Stalls int
}

func (c *CodingPlanGateCheck) interruptPage(page gateScanPage, cause error) error {
	page.Stalls++
	if page.Stalls == 3 {
		common.SysLog(common.LogText("Coding Plan check stalled for subscription %d phase=%s cursor=%d recheck=%d", c.UserSubscriptionId, c.Phase, c.CursorId, c.RecheckId))
	}
	data, err := common.Marshal(page)
	if err != nil {
		return err
	}
	c.FinalState = string(data)
	_, err = c.checkpoint("page_pending")
	return errors.Join(cause, err)
}

func (v *codingGateVerifier) verifySubscription(ctx context.Context, sid, budget int) error {
	var check CodingPlanGateCheck
	if err := DB.WithContext(ctx).Where("user_subscription_id = ?", sid).Limit(1).Find(&check).Error; err != nil {
		return err
	}
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return err
	}
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending {
		return nil
	}
	if check.Phase == "final" && check.matches(&g) {
		return v.finishGateCheck(ctx, &check, &g)
	}
	if check.RoundStartedAt == 0 || !check.matches(&g) {
		next := g.newGateCheck()
		next.UpdatedAt, next.LastCompletedAt = check.UpdatedAt, check.LastCompletedAt
		next.RoundStartedAt = common.GetTimestamp()
		next.ThroughId = v.through
		check = next
	}
	var page gateScanPage
	if check.FinalState != "" {
		if err := common.UnmarshalJsonStr(check.FinalState, &page); err != nil {
			return err
		}
	}
	if check.RecheckId > 0 && check.Phase == "buckets" && page.Stalls >= 2 {
		check.CursorId, check.RecheckId = check.RecheckId-1, 0
		page.Width = 1
		page.Dense = &codingGateMinute{}
	}
	if check.RecheckId > 0 {
		busy := v.Busy
		proceed, err := v.confirmGateDamage(ctx, &g, []int{check.RecheckId}, check.Phase, nil)
		if err != nil || !proceed {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || v.Busy != busy {
				return check.interruptPage(page, err)
			}
			return err
		}
		check.FinalState = ""
		page = gateScanPage{}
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
		var verified []codingWindowTotal
		if check.Phase == "scan" {
			if page.Width > 0 {
				size = min(size, page.Width)
			}
			var rows []CodingPlanReservation
			if err := g.reservations().WithContext(ctx).Where("id > ? AND id <= ?", check.CursorId, check.ThroughId).Order("id").Limit(size).Find(&rows).Error; err != nil {
				if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
					page.Width = max(1, size/2)
					return check.interruptPage(page, err)
				}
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
			if page.Width > 0 {
				size = min(size, page.Width)
			}
			last := first
			var rows []codingWindowTotal
			if m := page.Dense; m != nil {
				if m.Start != first*60 || page.Rev != g.sub.CodingWindowRev {
					*m = codingGateMinute{Start: first * 60, At: first * 60}
					page.Rev = g.sub.CodingWindowRev
				}
				complete, readErr := m.readPage(ctx, &g)
				if readErr != nil {
					if ctx.Err() != nil || errors.Is(readErr, context.DeadlineExceeded) {
						m.shrink()
						return check.interruptPage(page, readErr)
					}
					return readErr
				}
				if !complete {
					page.Stalls = 0
					return check.interruptPage(page, nil)
				}
				if m.Amount > 0 {
					rows = []codingWindowTotal{{Start: m.Start, Amount: m.Amount}}
					verified = rows
				}
			} else {
				var queryErr error
				rows, last, queryErr = g.bucketPage(ctx, first, int64(check.ThroughId), size, sparse && page.Width == 0)
				sparse = len(rows) < size/8
				if queryErr != nil {
					if ctx.Err() == nil && !errors.Is(queryErr, context.DeadlineExceeded) {
						return queryErr
					}
					width := min(size, int(check.ThroughId)-int(first)+1)
					page.Width = max(1, width/2)
					if width <= 1 {
						page.Dense = &codingGateMinute{}
					}
					return check.interruptPage(page, queryErr)
				}
			}
			count, next, done = len(rows), int(last), int(last) >= check.ThroughId
			ids, _, err = v.checkBuckets(ctx, &g, rows)
		}
		if err != nil {
			return err
		}
		check.FinalState = ""
		page = gateScanPage{}
		budget -= count
		v.RowsChecked += count
		v.Batches++
		if len(ids) > 0 {
			if len(ids) > budget || ctx.Err() != nil {
				check.RecheckId = ids[0]
				_, err = check.checkpoint("recheck_pending")
				return err
			}
			busy := v.Busy
			proceed, err := v.confirmGateDamage(ctx, &g, ids, check.Phase, verified)
			if err != nil || !proceed {
				if ctx.Err() != nil || err != nil || v.Busy != busy {
					check.RecheckId = ids[0]
					_, saveErr := check.checkpoint("recheck_pending")
					return errors.Join(err, saveErr)
				}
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
			current, err := readCodingGateSnapshot(ctx, sid)
			if err != nil {
				return err
			}
			if current.sub.CodingGateRecovery || current.sub.CodingResetPending || !check.matches(&current) {
				v.Busy++
				return nil
			}
			return v.finishGateCheck(ctx, &check, &current)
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

// 疑似异常的行或桶先在锁外重读。版本没有变化时才在短 hold 内复核 Redis。
func (v *codingGateVerifier) confirmGateDamage(ctx context.Context, before *codingGateSnapshot, ids []int, phase string, verified []codingWindowTotal) (bool, error) {
	sid := before.sub.Id
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return false, err
	}
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending || before.sub.CodingWindowGeneration != g.sub.CodingWindowGeneration || before.durations != g.durations {
		return false, nil
	}
	var members []CodingPlanReservation
	var buckets []codingWindowTotal
	if phase == "scan" {
		err = g.reservations().WithContext(ctx).Where("id IN ?", ids).Find(&members).Error
	} else if len(verified) > 0 {
		if g.sub.CodingWindowRev != before.sub.CodingWindowRev {
			v.Busy++
			return false, nil
		}
		buckets = verified
	} else {
		starts := make([]int64, len(ids))
		for i, b := range ids {
			starts[i] = int64(b) * 60
		}
		err = g.sub.windowRows(DB.WithContext(ctx)).Where("reserved_at >= ? AND reserved_at < ? AND ("+codingBucketStartSQL+") IN ?", starts[0], starts[len(starts)-1]+60, starts).
			Select(codingBucketStartSQL + " AS start, " + codingBucketSum + " AS amount").Group(codingBucketStartSQL).Having(codingBucketSum + " > 0").Scan(&buckets).Error
	}
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, codingGateCompareBudget)
	defer cancel()
	owner, err := holdCodingPlanGateContext(ctx, sid)
	if err == errCodingGateRebuilding {
		v.Busy++
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer v.releaseCheckHold(sid, owner, time.Now())
	current, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return false, err
	}
	if current.sub.CodingGateRecovery || current.sub.CodingResetPending || current.sub.CodingWindowGeneration != g.sub.CodingWindowGeneration || current.sub.CodingWindowRev != g.sub.CodingWindowRev || current.durations != g.durations {
		v.Busy++
		return false, nil
	}
	var reason string
	v.RecheckedRows += len(ids)
	if phase == "scan" {
		_, reason, err = v.checkMembers(ctx, &current, members)
	} else {
		_, reason, err = v.checkBuckets(ctx, &current, buckets)
	}
	if err != nil || reason == "" {
		return err == nil, err
	}
	return false, v.rebuild(ctx, &current, owner, reason)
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
	// 允许已确认的重建超过单次快检/深查预算，但不能超过当前维护任期。
	term := v.maintenance
	if term == nil {
		term = context.Background()
	}
	if err := g.rebuildLocked(term, owner); err != nil {
		return fmt.Errorf("%s: %w", reason, err)
	}
	v.Rebuilds++
	return nil
}

func (v *codingGateVerifier) finishGateCheck(ctx context.Context, c *CodingPlanGateCheck, before *codingGateSnapshot) error {
	if ctx.Err() != nil {
		return nil
	}
	totals, err := v.aggregateGate(ctx, c, before)
	if err != nil || totals == nil || ctx.Err() != nil {
		return err
	}
	result, err := v.compareGate(ctx, before, totals)
	if err != nil || result == "" {
		return err
	}
	if result == "clean" {
		next := before.newGateCheck()
		next.UpdatedAt = c.UpdatedAt
		next.LastCompletedAt = common.GetTimestamp()
		c = &next
	}
	_, err = c.checkpoint(result)
	return err
}

// 不在 hold 内等待检查点写入。释放后以原 updated_at 做 CAS，重建若抢先完成，旧结果自动作废。
func (v *codingGateVerifier) compareGate(ctx context.Context, before *codingGateSnapshot, totals *codingGateTotals) (string, error) {
	sid := before.sub.Id
	ctx, cancel := context.WithTimeout(ctx, codingGateCompareBudget)
	defer cancel()
	owner, err := holdCodingPlanGateContext(ctx, sid)
	if err == errCodingGateRebuilding {
		v.Busy++
		return "", nil
	}
	if err != nil {
		return "", err
	}
	started := time.Now()
	defer v.releaseCheckHold(sid, owner, started)
	g, err := readCodingGateSnapshot(ctx, sid)
	if err != nil {
		return "", err
	}
	if g.sub.CodingGateRecovery || g.sub.CodingResetPending || g.sub.CodingWindowGeneration != before.sub.CodingWindowGeneration || before.durations != g.durations || totals.Rev != g.sub.CodingWindowRev || !maps.Equal(before.seats, g.seats) {
		v.Busy++
		return "", nil
	}
	keys := append(codingPlanWindowAllKeys(sid), codingPlanGateHoldKey(sid))
	cmd := codingPlanPruneWindowsScript.Run(ctx, common.RDB, keys, g.durations[0], g.durations[1], codingGatePruneBatch, owner)
	v.Commands++
	if cmd.Val() == "CREDIT_EXPIRED" {
		pending, queryErr := pendingCodingWindowCredit(DB.WithContext(ctx), sid)
		if queryErr != nil {
			return "", queryErr
		}
		if pending {
			return "", v.rebuild(ctx, &g, owner, "credit_expired")
		}
		cmd = codingPlanPruneWindowsScript.Run(ctx, common.RDB, keys, g.durations[0], g.durations[1], codingGatePruneBatch, owner, 1)
		v.Commands++
	}
	if cmd.Err() != nil {
		return "", cmd.Err()
	}
	if cmd.Val() == "COUNTER_MISSING" {
		return "", v.rebuild(ctx, &g, owner, "counter_missing")
	}
	result, err := cmd.Int64Slice()
	if err != nil || len(result) != 6 {
		return "", errors.New("invalid Coding Plan gate prune response")
	}
	g.now = result[0]
	v.Pruned += int(result[1])
	if result[4] > 0 || result[5] > 0 {
		return "residue_pending", nil
	}
	// 活跃信用可能已在 DB 入账但尚未同步，待其清除后再核对。孤儿信用到期由上一段剪枝。
	v.Commands += 2
	inflight, err := common.RDB.HLen(ctx, codingPlanInflightQuotaKey(sid)).Result()
	if err != nil {
		return "", err
	}
	if n, err := common.RDB.ZCard(ctx, codingPlanInflightExpireKey(sid)).Result(); err != nil {
		return "", err
	} else if n != inflight {
		return "", v.rebuild(ctx, &g, owner, "inflight_mismatch")
	} else if n > 0 {
		v.Busy++
		return "inflight_pending", nil
	}
	if ctx.Err() != nil {
		return "", nil
	}
	if g.windowStarts() != totals.Start {
		v.Busy++
		return "", nil
	}
	matches, err := v.checkGateTotals(ctx, &g, owner, totals)
	if err != nil {
		return "", err
	}
	// hold 不阻止退款和结算提交，核对之后还要复核一次版本，不能把并发变化判成损坏。
	var latest UserSubscription
	if err := DB.WithContext(ctx).Select("id", "coding_gate_recovery", "coding_reset_pending", "coding_window_rev", "coding_window_generation").First(&latest, sid).Error; err != nil {
		return "", err
	}
	if latest.CodingWindowRev != totals.Rev || latest.CodingWindowGeneration != before.sub.CodingWindowGeneration || latest.CodingGateRecovery || latest.CodingResetPending {
		v.Busy++
		return "", nil
	}
	if !matches {
		return "", v.rebuild(ctx, &g, owner, "aggregate_mismatch")
	}
	return "clean", nil
}

func (v *codingGateVerifier) releaseCheckHold(sid int, owner string, started time.Time) {
	unholdCodingPlanGate(sid, owner)
	v.MaxHold = max(v.MaxHold, time.Since(started))
}

func (v *codingGateVerifier) checkGateTotals(ctx context.Context, g *codingGateSnapshot, owner string, totals *codingGateTotals) (bool, error) {
	sid := g.sub.Id
	counts, used, seats, leases := totals.Count, totals.Used, totals.seats, totals.leases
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
	if pipe.Len()+3 > codingGatePipelineLimit {
		if err := v.execCheck(ctx, pipe); err != nil {
			return false, err
		}
	}
	generation := pipe.Get(ctx, codingPlanGateHoldKey(sid)+":generation")
	applied := pipe.Get(ctx, codingGateAppliedKey(sid))
	hold := pipe.Get(ctx, codingPlanGateHoldKey(sid))
	if err := v.execCheck(ctx, pipe); err != nil {
		return false, err
	}
	if hold.Val() != owner {
		return false, errors.New("Coding Plan gate hold expired")
	}
	if generation.Val() != strconv.Itoa(g.sub.CodingWindowGeneration) && !(generation.Err() == redis.Nil && g.sub.CodingWindowGeneration == 0) {
		return false, nil
	}
	if applied.Err() != redis.Nil || g.sub.CodingWindowRev != 0 {
		rev, center, ok := strings.Cut(applied.Val(), ":")
		if _, err := strconv.ParseUint(center, 10, 64); !ok || err != nil || rev != strconv.FormatInt(g.sub.CodingWindowRev, 10) {
			return false, nil
		}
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
