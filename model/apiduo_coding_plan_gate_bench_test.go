//go:build apiduo_bench

package model

import (
	"context"
	"fmt"
	"os"
	"os/exec"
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

type benchRedisMemory struct {
	used, rss, highWater, pending int64
	fragmentation                 string
}

func readBenchRedisMemory(ctx context.Context, client *redis.Client) (benchRedisMemory, error) {
	info, err := client.Info(ctx, "memory").Result()
	if err != nil {
		return benchRedisMemory{}, err
	}
	var m benchRedisMemory
	for line := range strings.SplitSeq(info, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), ":")
		var field *int64
		switch k {
		case "used_memory":
			field = &m.used
		case "used_memory_rss":
			field = &m.rss
		case "used_memory_peak":
			field = &m.highWater
		case "lazyfree_pending_objects":
			field = &m.pending
		case "mem_fragmentation_ratio":
			m.fragmentation = v
			continue
		default:
			continue
		}
		*field, err = strconv.ParseInt(v, 10, 64)
		if err != nil {
			return m, err
		}
	}
	return m, nil
}

func benchMemorySnapshot(t *testing.T, phase string) benchRedisMemory {
	t.Helper()
	m, err := readBenchRedisMemory(t.Context(), common.RDB)
	require.NoError(t, err)
	require.Positive(t, m.used)
	require.Positive(t, m.rss)
	var rss int64
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 1 {
			pages, _ := strconv.ParseInt(fields[1], 10, 64)
			rss = pages * int64(os.Getpagesize())
		}
	} else if raw, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output(); err == nil {
		kib, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		rss = kib * 1024
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("BENCH memory phase=%s used_memory=%d used_memory_rss=%d mem_fragmentation_ratio=%s lazyfree_pending_objects=%d go_rss=%d go_sys=%d", phase, m.used, m.rss, m.fragmentation, m.pending, rss, mem.Sys)
	return m
}

func benchGateRebuild(t *testing.T, sid int, phase string) benchRedisMemory {
	t.Helper()
	ctx, client := t.Context(), common.RDB
	runtime.GC()
	before := benchMemorySnapshot(t, phase+"_before")
	var msBefore, msAfter runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	stopHeap := benchHeapPeak(15 * time.Millisecond)
	stopPing := benchPingProbe(ctx, client, 5*time.Millisecond)
	stop, done := make(chan struct{}), make(chan struct{})
	peak := before
	var sampleErr error
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				m, err := readBenchRedisMemory(ctx, client)
				if err != nil {
					sampleErr = err
					return
				}
				peak.used = max(peak.used, m.used)
				peak.rss = max(peak.rss, m.rss)
			}
		}
	}()
	start := time.Now()
	err := RebuildCodingPlanGateState(sid)
	duration := time.Since(start)
	pingMax, pings := stopPing()
	alloc, sys := stopHeap()
	runtime.ReadMemStats(&msAfter)
	after := benchMemorySnapshot(t, phase+"_swap")
	// INFO 中 RSS 刷新可能晚于 EXEC；继续采样异步释放初期。
	time.Sleep(300 * time.Millisecond)
	close(stop)
	<-done
	require.NoError(t, err)
	require.NoError(t, sampleErr)
	require.Equal(t, time.Duration(-2), client.PTTL(ctx, codingPlanGateHoldKey(sid)).Val())
	t.Logf("BENCH M2 phase=%s duration=%s peak_used=%d peak_rss=%d server_used_memory_peak=%d heap_before=%d peak_heapalloc=%d heap_sys_peak=%d heap_after=%d total_alloc_delta=%d ping_max=%s ping_n=%d", phase, duration, max(peak.used, after.used), max(peak.rss, after.rss), after.highWater, msBefore.HeapAlloc, alloc, sys, msAfter.HeapAlloc, msAfter.TotalAlloc-msBefore.TotalAlloc, pingMax, pings)
	return benchMemorySnapshot(t, phase+"_300ms")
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

// seedBenchReservations 按 60 RPM 的规模铺满两窗，边界预留 120 秒，避免造数和测量耗时改变有效行数。
func seedBenchReservations(t *testing.T, sub UserSubscription, n int) time.Duration {
	t.Helper()
	now := common.GetTimestamp()
	start := time.Now()
	const batch = 1000
	short, long := sub.CodingWindowSeconds()
	shortN := int64(n) * short / long
	longOnly := int64(n) - shortN
	rows := make([]CodingPlanReservation, 0, batch)
	for i := 0; i < n; i++ {
		reservedAt := now - long + 120 + int64(i)*(long-short-120)/longOnly
		if int64(i) >= longOnly {
			reservedAt = now - short + 120 + (int64(i)-longOnly)*(short-120)/shortN
		}
		rows = append(rows, CodingPlanReservation{
			RequestId:          fmt.Sprintf("bench-%016d-%016d", sub.Id, i),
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

	// 批量造数后刷新测试表统计，避免首轮分页沿用空表执行计划。
	require.NoError(t, DB.Exec("ANALYZE TABLE coding_it_coding_plan_reservations").Error)

	// ---------- M2 重建包络（同时得到后续热路径/校验的 Redis 状态） ----------
	before := benchMemorySnapshot(t, "empty")
	first := benchGateRebuild(t, sub.Id, "first")
	benchGateRebuild(t, sub.Id, "overwrite")
	require.Eventually(t, func() bool {
		m, err := readBenchRedisMemory(ctx, client)
		return err == nil && m.pending == 0
	}, 10*time.Second, 50*time.Millisecond)
	if n >= 100000 {
		time.Sleep(5 * time.Second)
	}
	after := benchMemorySnapshot(t, "after_free")
	if n >= 100000 && os.Getenv("APIDUO_BENCH_PURGE") == "1" {
		start := time.Now()
		err := client.Do(ctx, "MEMORY", "PURGE").Err()
		t.Logf("BENCH purge duration=%s err=%v", time.Since(start), err)
		time.Sleep(300 * time.Millisecond)
		benchMemorySnapshot(t, "after_purge")
	}

	// ---------- M1 Redis 内存 ----------
	keys := codingPlanWindowAllKeys(sub.Id)
	var windowMem int64
	for _, key := range keys {
		usage, err := client.MemoryUsage(ctx, key, 0).Result()
		if err == redis.Nil {
			continue
		}
		require.NoError(t, err)
		windowMem += usage
		encoding, err := client.ObjectEncoding(ctx, key).Result()
		require.NoError(t, err)
		ttl, err := client.PTTL(ctx, key).Result()
		require.NoError(t, err)
		require.Positive(t, ttl)
		t.Logf("BENCH M1 key=%s bytes=%d encoding=%s ttl=%s", key, usage, encoding, ttl)
	}
	short, long := sub.CodingWindowSeconds()
	for w, count := range []int64{int64(n) * short / long, int64(n)} {
		require.Equal(t, count, client.ZCard(ctx, keys[2*w]).Val())
		require.Equal(t, count, client.HLen(ctx, keys[2*w+1]).Val())
		require.Equal(t, strconv.FormatInt(count*5, 10), client.Get(ctx, keys[4+w]).Val())
	}
	t.Logf("BENCH M1 rows=%d first_delta=%d overwrite_delta=%d window_bytes=%d short_card=%d long_card=%d short_used=%s long_used=%s", n, first.used-before.used, after.used-before.used, windowMem, client.ZCard(ctx, keys[0]).Val(), client.ZCard(ctx, keys[2]).Val(), client.Get(ctx, keys[4]).Val(), client.Get(ctx, keys[5]).Val())

	if n == 604800 {
		// Redis 7 默认分配器下，39 字符成员的六键基线为 149 MB。
		require.Less(t, windowMem, int64(120_000_000))
		require.Less(t, after.used-before.used, int64(120_000_000))
	}
	// ---------- 快检耗时 ----------
	fastStart := time.Now()
	fastStats, fastErr := ReconcileCodingPlanGateFastState(0)
	t.Logf("BENCH fast rows=%d err=%v wall=%s measured=%s candidates=%d reserved=%d commands=%d peak_pipeline=%d rebuilt=%d busy=%d",
		n, fastErr, time.Since(fastStart), fastStats.Duration, fastStats.CheckedCandidates, fastStats.ReservedRows, fastStats.Commands, fastStats.MaxPipelineCommands, fastStats.Rebuilds, fastStats.Busy)

	require.NoError(t, fastErr)
	require.Zero(t, fastStats.Rebuilds)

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
		require.Zero(t, stats.Rebuilds)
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

	require.Equal(t, "clean", check.LastResult)
	require.Equal(t, n, totalRows)

	// ---------- M3 准入热路径（60万成员之上） ----------
	preLatencies, settleLatencies := make([]time.Duration, 0, 50), make([]time.Duration, 0, 50)
	callsBefore := benchRedisCommandCalls(ctx, client)
	for i := range cap(preLatencies) {
		req := admissionRequest(sub, fmt.Sprintf("hot-%016d-%018d", n, i), 5)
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
			member := codingGateMember(fmt.Sprintf("residue-%014d-%016d", sub.Id, i))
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
	require.NoError(t, pruneErr)
	require.EqualValues(t, codingGatePruneBatch, pruneRes[1])
	require.EqualValues(t, n-codingGatePruneBatch, client.ZCard(ctx, longZ).Val())

	stopPing := benchPingProbe(ctx, client, 5*time.Millisecond)
	req := admissionRequest(sub, fmt.Sprintf("bench-residue-admit-%d", n), 5)
	start := time.Now()
	_, admitErr := PreConsumeCodingPlanSubscription(req)
	residueAdmitDur := time.Since(start)
	pingMax, pingCount := stopPing()
	t.Logf("BENCH residue admission err=%v duration=%s ping_max=%s ping_n=%d long_card_after=%d short_card_after=%d",
		admitErr, residueAdmitDur, pingMax, pingCount, client.ZCard(ctx, longZ).Val(), client.ZCard(ctx, codingPlanWindowShortZSetKey(sub.Id)).Val())
	require.NoError(t, admitErr)
	require.EqualValues(t, 1, client.ZCard(ctx, longZ).Val())
	require.EqualValues(t, 1, client.HLen(ctx, longH).Val())
	require.Equal(t, "5", client.Get(ctx, longUsed).Val())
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
