//go:build apiduo_bench

package model

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 60 万级 Gate 容量压测（隔离 MySQL + 真实 Redis，仅 apiduo_bench 构建标签下编译）：
//
//	TEST_MYSQL_DSN=... TEST_REDIS_ADDR=127.0.0.1:36479 go test -tags apiduo_bench -run TestCodingPlanGateScaleBench -v -count=1 ./model
//
// 覆盖 M1 Redis 内存、M2 整订阅重建包络、M3 准入热路径、M4 深查覆盖，以及过期残留恢复。

func benchEnvInt(key string, fallback int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func benchDurationStats(samples []time.Duration) (p50, p95, max time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(p float64) time.Duration {
		idx := int(float64(len(sorted)-1) * p)
		return sorted[idx]
	}
	return pick(0.5), pick(0.95), sorted[len(sorted)-1]
}

func benchHeapPeak(interval time.Duration) func() (peakAlloc, peakSys uint64) {
	stop, done := make(chan struct{}), make(chan struct{})
	var peakA, peakS uint64
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > peakA {
				peakA = ms.HeapAlloc
			}
			if ms.HeapSys > peakS {
				peakS = ms.HeapSys
			}
			select {
			case <-stop:
				return
			case <-time.After(interval):
			}
		}
	}()
	return func() (uint64, uint64) {
		close(stop)
		<-done
		return peakA, peakS
	}
}

func benchPingProbe(ctx context.Context, client *redis.Client, interval time.Duration) func() (maxLatency time.Duration, count int) {
	stop, done := make(chan struct{}), make(chan struct{})
	var maxLat time.Duration
	var n int
	go func() {
		defer close(done)
		for {
			start := time.Now()
			_ = client.Ping(ctx).Err()
			if elapsed := time.Since(start); elapsed > maxLat {
				maxLat = elapsed
			}
			n++
			select {
			case <-stop:
				return
			case <-time.After(interval):
			}
		}
	}()
	return func() (time.Duration, int) {
		close(stop)
		<-done
		return maxLat, n
	}
}

func benchRedisCommandCalls(ctx context.Context, client *redis.Client) int64 {
	info := client.Info(ctx, "commandstats").Val()
	var total int64
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "cmdstat_") {
			continue
		}
		idx := strings.Index(line, "calls=")
		if idx < 0 {
			continue
		}
		rest := line[idx+len("calls="):]
		if comma := strings.IndexByte(rest, ','); comma >= 0 {
			rest = rest[:comma]
		}
		if v, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil {
			total += v
		}
	}
	return total
}

func benchRedisUsedMemory(ctx context.Context, client *redis.Client) int64 {
	info := client.Info(ctx, "memory").Val()
	for _, line := range strings.Split(info, "\n") {
		if strings.HasPrefix(line, "used_memory:") {
			v, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "used_memory:")), 10, 64)
			return v
		}
	}
	return 0
}

func benchResetGateScenario(t *testing.T, db *gorm.DB, sid int) {
	t.Helper()
	require.NoError(t, db.Exec("DELETE FROM coding_it_coding_plan_reservations").Error)
	require.NoError(t, db.Exec("DELETE FROM coding_it_coding_plan_gate_checks").Error)
	require.NoError(t, db.Exec("DELETE FROM coding_it_coding_plan_gate_compensations").Error)
	require.NoError(t, db.Exec("DELETE FROM coding_it_subscription_pre_consume_records").Error)
	require.NoError(t, db.Exec("DELETE FROM coding_it_coding_plan_usage_events").Error)
	require.NoError(t, db.Exec("DELETE FROM coding_it_coding_plan_seat_usage").Error)
	require.NoError(t, common.RDB.FlushDB(context.Background()).Err())
	require.NoError(t, common.RDB.Set(context.Background(), codingPlanGateReadyKey(), "1", 0).Err())
	codingGateCursor.Store(0)
	codingGateFastCursor.Store(0)
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sid).
		Updates(map[string]any{"amount_used": 0, "amount_total": int64(1) << 45}).Error)
}

// seedBenchReservations 均匀铺满 7 天长窗（默认 1 条/秒，等于 60 RPM）。
func seedBenchReservations(t *testing.T, sub UserSubscription, n int) time.Duration {
	t.Helper()
	now := common.GetTimestamp()
	start := time.Now()
	const batch = 1000
	rows := make([]CodingPlanReservation, 0, batch)
	for i := 0; i < n; i++ {
		reservedAt := now - codingplanLongWindowForBench + int64(i)*codingplanLongWindowForBench/int64(n)
		rows = append(rows, CodingPlanReservation{
			RequestId:          fmt.Sprintf("bench-%d-%08d-0000000000000000", sub.Id, i),
			UserId:             sub.UserId,
			UserSubscriptionId: sub.Id,
			Status:             CodingReservationStatusSettled,
			ReservedAt:         reservedAt,
			SettledAt:          reservedAt + 1,
			ReservedQuota:      5,
			SettledQuota:       5,
			UpdatedAt:          now,
			ModelName:          "claude-sonnet-4-5",
		})
		if len(rows) == batch {
			require.NoError(t, DB.CreateInBatches(rows, batch).Error)
			rows = rows[:0]
		}
	}
	if len(rows) > 0 {
		require.NoError(t, DB.CreateInBatches(rows, len(rows)).Error)
	}
	return time.Since(start)
}

const codingplanLongWindowForBench int64 = 604800

func TestCodingPlanGateScaleBench(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN")) == "" || strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
		t.Skip("TEST_MYSQL_DSN and TEST_REDIS_ADDR are required")
	}
	rows := benchEnvInt("APIDUO_BENCH_ROWS", 604800)
	db := openCodingPlanMatrixDB(t, "mysql")
	migrateCodingPlanMatrixTables(t, db)
	fx := seedCodingPlanMatrixAdmission(t, db)
	sub := fx.sub
	require.NoError(t, db.Model(&sub).Updates(map[string]any{
		"coding_window_5h_quota":   int64(1) << 45,
		"coding_window_week_quota": int64(1) << 45,
		"coding_concurrency_limit": 100,
		"coding_rpm_limit":         0,
		"coding_team_seats":        0,
	}).Error)
	require.NoError(t, db.First(&sub, sub.Id).Error)

	for _, n := range []int{1000, rows} {
		if n > rows {
			continue
		}
		n := n
		t.Run(fmt.Sprintf("rows_%d", n), func(t *testing.T) {
			runCodingGateScaleScenario(t, sub, n)
		})
	}
}

func runCodingGateScaleScenario(t *testing.T, sub UserSubscription, n int) {
	ctx, client := context.Background(), common.RDB
	benchResetGateScenario(t, DB, sub.Id)
	t.Logf("BENCH seed start rows=%d", n)
	seedDur := seedBenchReservations(t, sub, n)
	t.Logf("BENCH seed rows=%d duration=%s", n, seedDur)

	// ---------- M2 重建包络（同时得到后续热路径/校验的 Redis 状态） ----------
	usedBefore := benchRedisUsedMemory(ctx, client)
	runtime.GC()
	var msBefore runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	stopHeap := benchHeapPeak(15 * time.Millisecond)
	stopPing := benchPingProbe(ctx, client, 5*time.Millisecond)
	rebuildStart := time.Now()
	rebuildErr := RebuildCodingPlanGateState(sub.Id)
	rebuildDur := time.Since(rebuildStart)
	pingMax, pingCount := stopPing()
	peakAlloc, peakSys := stopHeap()
	var msAfter runtime.MemStats
	runtime.ReadMemStats(&msAfter)
	usedAfter := benchRedisUsedMemory(ctx, client)
	holdRemain := client.PTTL(ctx, codingPlanGateHoldKey(sub.Id)).Val()
	t.Logf("BENCH M2 rebuild rows=%d err=%v duration=%s heap_before=%dMB peak_heapalloc=%dMB heap_sys_peak=%dMB heap_after=%dMB total_alloc_delta=%dMB ping_max=%s ping_n=%d hold_ttl_after=%s",
		n, rebuildErr, rebuildDur, msBefore.HeapAlloc>>20, peakAlloc>>20, peakSys>>20, msAfter.HeapAlloc>>20, (msAfter.TotalAlloc-msBefore.TotalAlloc)>>20, pingMax, pingCount, holdRemain)
	require.NoError(t, rebuildErr)

	// 第二次重建（目标键已存在，覆盖旧值与释放旧内存）：观测交换旧键时的阻塞。
	runtime.GC()
	var msOverwriteBefore runtime.MemStats
	runtime.ReadMemStats(&msOverwriteBefore)
	stopHeap2 := benchHeapPeak(15 * time.Millisecond)
	stopPing2 := benchPingProbe(ctx, client, 5*time.Millisecond)
	overwriteStart := time.Now()
	overwriteErr := RebuildCodingPlanGateState(sub.Id)
	overwriteDur := time.Since(overwriteStart)
	pingMax2, pingCount2 := stopPing2()
	peakAlloc2, peakSys2 := stopHeap2()
	var msOverwriteAfter runtime.MemStats
	runtime.ReadMemStats(&msOverwriteAfter)
	t.Logf("BENCH M2 rebuild_overwrite rows=%d err=%v duration=%s peak_heapalloc=%dMB heap_sys_peak=%dMB ping_max=%s ping_n=%d",
		n, overwriteErr, overwriteDur, peakAlloc2>>20, peakSys2>>20, pingMax2, pingCount2)
	require.NoError(t, overwriteErr)

	// ---------- M1 Redis 内存 ----------
	windowKeys := codingPlanWindowAllKeys(sub.Id)
	var windowMem int64
	parts := make([]string, 0, len(windowKeys)+2)
	for _, key := range windowKeys {
		usage := client.MemoryUsage(ctx, key, 0).Val()
		windowMem += usage
		parts = append(parts, fmt.Sprintf("%s=%dKB(ttl=%s)", key[strings.LastIndex(key, ":"):], usage>>10, client.PTTL(ctx, key).Val().Truncate(time.Second)))
	}
	leaseKey := codingPlanConcurrencyKey(sub.Id)
	leaseMem := client.MemoryUsage(ctx, leaseKey, 0).Val()
	windowMem += leaseMem
	parts = append(parts, fmt.Sprintf("lease=%dKB", leaseMem>>10))
	t.Logf("BENCH M1 redis used_memory_before=%dMB after=%dMB delta=%dMB window_total=%dMB short_card=%d short_hlen=%d long_card=%d long_hlen=%d short_used=%s long_used=%s keys=[%s]",
		usedBefore>>20, usedAfter>>20, (usedAfter-usedBefore)>>20, windowMem>>20,
		client.ZCard(ctx, windowKeys[0]).Val(), client.HLen(ctx, windowKeys[1]).Val(),
		client.ZCard(ctx, windowKeys[2]).Val(), client.HLen(ctx, windowKeys[3]).Val(),
		client.Get(ctx, windowKeys[4]).Val(), client.Get(ctx, windowKeys[5]).Val(), strings.Join(parts, " "))

	// ---------- 快检耗时 ----------
	fastStart := time.Now()
	fastStats, fastErr := ReconcileCodingPlanGateFastState(0)
	t.Logf("BENCH fast rows=%d err=%v wall=%s measured=%s candidates=%d reserved=%d commands=%d peak_pipeline=%d rebuilt=%d busy=%d",
		n, fastErr, time.Since(fastStart), fastStats.Duration, fastStats.CheckedCandidates, fastStats.ReservedRows, fastStats.Commands, fastStats.MaxPipelineCommands, fastStats.Rebuilds, fastStats.Busy)

	// ---------- M4 深查覆盖（连续调用模拟多轮维护） ----------
	tickCap := n/5000*2 + 30
	tickDurations := make([]time.Duration, 0, tickCap)
	var totalRows, totalCommands, maxPipeline, timedOut, maxBatches int
	deepStart := time.Now()
	var check CodingPlanGateCheck
	completedTicks := 0
	for i := 0; i < tickCap; i++ {
		tickStart := time.Now()
		stats, err := ReconcileCodingPlanGateStateWithStats(50)
		require.NoError(t, err)
		tickDurations = append(tickDurations, time.Since(tickStart))
		totalRows += stats.RowsChecked
		totalCommands += stats.Commands
		maxPipeline = max(maxPipeline, stats.MaxPipelineCommands)
		maxBatches = max(maxBatches, stats.Batches)
		if stats.TimedOut {
			timedOut++
		}
		check = CodingPlanGateCheck{}
		require.NoError(t, DB.Where("user_subscription_id = ?", sub.Id).Limit(1).Find(&check).Error)
		completedTicks = i + 1
		if check.LastResult == "clean" && check.RoundStartedAt == 0 && check.LastCompletedAt > 0 {
			break
		}
	}
	deepWall := time.Since(deepStart)
	p50, p95, pmax := benchDurationStats(tickDurations)
	t.Logf("BENCH M4 deep rows=%d ticks=%d wall=%s tick_p50=%s tick_p95=%s tick_max=%s total_rows=%d total_commands=%d peak_pipeline=%d max_batches_per_tick=%d timed_out=%d result=%s rows_checked=%d",
		n, completedTicks, deepWall, p50, p95, pmax, totalRows, totalCommands, maxPipeline, maxBatches, timedOut, check.LastResult, check.RowsChecked)

	// ---------- M3 准入热路径（60万成员之上） ----------
	preLatencies, settleLatencies := make([]time.Duration, 0, 12), make([]time.Duration, 0, 12)
	callsBefore := benchRedisCommandCalls(ctx, client)
	for i := 0; i < 12; i++ {
		req := admissionRequest(sub, fmt.Sprintf("bench-hot-%d-%d", n, i), 5)
		start := time.Now()
		_, err := PreConsumeCodingPlanSubscription(req)
		require.NoError(t, err)
		reqDone := time.Now()
		require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
		preLatencies = append(preLatencies, reqDone.Sub(start))
		settleLatencies = append(settleLatencies, time.Since(reqDone))
	}
	callsAfter := benchRedisCommandCalls(ctx, client)
	preP50, preP95, preMax := benchDurationStats(preLatencies)
	setP50, setP95, setMax := benchDurationStats(settleLatencies)
	t.Logf("BENCH M3 hot rows=%d samples=%d pre_p50=%s pre_p95=%s pre_max=%s settle_p50=%s settle_p95=%s settle_max=%s redis_calls_per_request=%.1f",
		n, len(preLatencies), preP50, preP95, preMax, setP50, setP95, setMax, float64(callsAfter-callsBefore)/float64(len(preLatencies)*2))

	// ---------- 过期残留场景（仅在最大规模下执行） ----------
	if n >= 100000 {
		runCodingGateResidueScenario(t, sub, n)
	}
}

// runCodingGateResidueScenario 模拟用户停用超过长窗时长后回来：Redis 还留着大量已过期成员，
// 主库已没有当前有效的窗口成员。
func runCodingGateResidueScenario(t *testing.T, sub UserSubscription, n int) {
	ctx, client := context.Background(), common.RDB
	require.NoError(t, DB.Exec("DELETE FROM coding_it_coding_plan_reservations").Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_coding_plan_gate_checks").Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_coding_plan_gate_compensations").Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_subscription_pre_consume_records").Error)
	require.NoError(t, client.FlushDB(ctx).Err())
	require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "1", 0).Err())
	codingGateCursor.Store(0)
	codingGateFastCursor.Store(0)

	nowMs, err := client.Time(ctx).Result()
	require.NoError(t, err)
	expiredScore := float64(nowMs.UnixMilli() - (codingplanLongWindowForBench+3600)*1000)
	longZ, longH, longUsed := codingPlanWindowLongZSetKey(sub.Id), codingPlanWindowLongQuotaKey(sub.Id), codingPlanWindowLongUsedKey(sub.Id)
	seedStart := time.Now()
	const chunk = 500
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		pipe := client.Pipeline()
		zs := make([]*redis.Z, 0, end-start)
		fields := make([]any, 0, (end-start)*2)
		for i := start; i < end; i++ {
			member := fmt.Sprintf("residue-%d-%08d-0000000000000000", sub.Id, i)
			zs = append(zs, &redis.Z{Score: expiredScore, Member: member})
			fields = append(fields, member, "5")
		}
		pipe.ZAdd(ctx, longZ, zs...)
		pipe.HSet(ctx, longH, fields...)
		if _, err := pipe.Exec(ctx); err != nil {
			require.NoError(t, err)
		}
	}
	require.NoError(t, client.Set(ctx, longUsed, int64(n)*5, 0).Err())
	require.NoError(t, client.PExpire(ctx, longZ, 24*time.Hour).Err())
	require.NoError(t, client.PExpire(ctx, longH, 24*time.Hour).Err())
	require.NoError(t, client.PExpire(ctx, longUsed, 24*time.Hour).Err())
	t.Logf("BENCH residue seed rows=%d duration=%s long_card=%d long_hlen=%d", n, time.Since(seedStart), client.ZCard(ctx, longZ).Val(), client.HLen(ctx, longH).Val())

	// 维护 prune 单次脚本耗时（当前 maintenanceLimit = codingGatePruneBatch）。
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	pruneStart := time.Now()
	pruneRes, pruneErr := codingPlanPruneWindowsScript.Run(ctx, client, append(codingPlanWindowAllKeys(sub.Id), codingPlanGateHoldKey(sub.Id)),
		int64(codingplanLongWindowForBench)*1000, int64(codingplanLongWindowForBench)*1000, int64(codingGatePruneBatch), owner).Int64Slice()
	t.Logf("BENCH residue prune batch=%d err=%v duration=%s result=%v long_card_after_prune=%d", codingGatePruneBatch, pruneErr, time.Since(pruneStart), pruneRes, client.ZCard(ctx, longZ).Val())
	unholdCodingPlanGate(sub.Id, owner)
	// 重新灌回被 prune 掉的成员，保持后续准入残留场景为全量残留。
	// （prune 只删了 codingGatePruneBatch 条，直接补回同样数量即可。）

	stopPing := benchPingProbe(ctx, client, 5*time.Millisecond)
	req := admissionRequest(sub, fmt.Sprintf("bench-residue-admit-%d", n), 5)
	start := time.Now()
	_, admitErr := PreConsumeCodingPlanSubscription(req)
	residueAdmitDur := time.Since(start)
	pingMax, pingCount := stopPing()
	t.Logf("BENCH residue admission err=%v duration=%s ping_max=%s ping_n=%d long_card_after=%d short_card_after=%d",
		admitErr, residueAdmitDur, pingMax, pingCount, client.ZCard(ctx, longZ).Val(), client.ZCard(ctx, codingPlanWindowShortZSetKey(sub.Id)).Val())
	require.NoError(t, admitErr)
	require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
}

// TestCodingPlanGateBenchExplain 定位 60 万行下快检/深查/重建的 SQL 与单步耗时。
func TestCodingPlanGateBenchExplain(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN")) == "" || strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
		t.Skip("TEST_MYSQL_DSN and TEST_REDIS_ADDR are required")
	}
	n := benchEnvInt("APIDUO_BENCH_ROWS", 604800)
	ctx := context.Background()
	db := openCodingPlanMatrixDB(t, "mysql")
	migrateCodingPlanMatrixTables(t, db)
	fx := seedCodingPlanMatrixAdmission(t, db)
	sub := fx.sub
	require.NoError(t, db.First(&sub, sub.Id).Error)
	benchResetGateScenario(t, db, sub.Id)
	_ = seedBenchReservations(t, sub, n)
	require.NoError(t, RebuildCodingPlanGateState(sub.Id))
	client := common.RDB

	var indexes []map[string]any
	require.NoError(t, DB.Raw("SHOW INDEX FROM coding_it_coding_plan_reservations").Scan(&indexes).Error)
	idxSummary := map[string][]string{}
	for _, row := range indexes {
		key := fmt.Sprint(row["Key_name"])
		idxSummary[key] = append(idxSummary[key], fmt.Sprint(row["Column_name"]))
	}
	t.Logf("BENCH explain indexes=%v", idxSummary)

	g, err := readCodingGateSnapshot(ctx, sub.Id)
	require.NoError(t, err)

	start := time.Now()
	candidates, err := codingGateCandidates(ctx, 0, 200)
	t.Logf("BENCH explain candidates n=%d err=%v duration=%s", len(candidates), err, time.Since(start))
	require.NoError(t, err)

	start = time.Now()
	reason, missing, err := (&codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}).inspectFastGate(ctx, &g, nil, false)
	t.Logf("BENCH explain inspectFastGate reason=%q missing=%v err=%v duration=%s", reason, missing, err, time.Since(start))
	require.NoError(t, err)

	start = time.Now()
	fwReason, err := (&codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}).checkFastWindows(ctx, &g, 0)
	t.Logf("BENCH explain checkFastWindows reason=%q err=%v duration=%s", fwReason, err, time.Since(start))

	for _, cursor := range []int{0, n / 2, n - 600} {
		start = time.Now()
		var rows []CodingPlanReservation
		require.NoError(t, g.reservations().Where("id > ? AND id <= ?", cursor, n+10).Order("id").Limit(500).Find(&rows).Error)
		t.Logf("BENCH explain deep_batch cursor=%d rows=%d duration=%s", cursor, len(rows), time.Since(start))
	}

	cutoff := common.GetTimestamp() - 18000
	plan := func(label, sql string, args ...any) {
		var out []map[string]any
		require.NoError(t, DB.Raw("EXPLAIN "+sql, args...).Scan(&out).Error)
		b, _ := common.Marshal(out)
		t.Logf("BENCH explain plan %s: %s", label, string(b))
	}
	plan("deep_batch",
		"SELECT id, request_id, seat_id, status, window_generation, reserved_at, reserved_quota, settled_quota FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND (status = 'reserved' OR (status = 'settled' AND reserved_at > ? AND window_generation = 0)) AND id > ? AND id <= ? ORDER BY id LIMIT 500",
		sub.Id, cutoff, n/2, n+10)
	plan("fast_window_settled",
		"SELECT reserved_at FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND status = 'settled' AND window_generation = 0 AND reserved_at > ? AND settled_quota > 0 LIMIT 1",
		sub.Id, cutoff)
	// 快检在最新活跃成员存在时不会重新查 settled 的场景
	plan("fast_reserved",
		"SELECT id, request_id, seat_id, window_generation, reserved_at, reserved_quota FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND status = 'reserved' LIMIT 1001",
		sub.Id)

	// 重建时间构成：仅 DB 分页读取（无 Redis 写入）与完整重建对比
	start = time.Now()
	var maxID int
	var total int
	for {
		var rows []CodingPlanReservation
		require.NoError(t, g.reservations().Where("id > ?", maxID).Order("id").Limit(500).Find(&rows).Error)
		if len(rows) == 0 {
			break
		}
		maxID = rows[len(rows)-1].Id
		total += len(rows)
	}
	t.Logf("BENCH explain rebuild_db_scan rows=%d duration=%s", total, time.Since(start))
	_ = client
}
