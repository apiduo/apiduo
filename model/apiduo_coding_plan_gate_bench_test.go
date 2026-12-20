//go:build apiduo_bench

package model

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 60 万级 Gate 容量压测（隔离 MySQL + 真实 Redis，仅 apiduo_bench 构建标签下编译）：
//
//	TEST_MYSQL_DSN=... TEST_REDIS_ADDR=127.0.0.1:36479 go test -tags apiduo_bench -run TestCodingPlanGateScaleBench -v -count=1 ./model
//
// 覆盖 M1 Redis 内存、M2 整订阅重建包络、M3 准入热路径、M4 深查覆盖，以及过期残留恢复。

// APIDUO_BENCH_SCENARIO=366d 每分钟一行，sparse 每天一行。默认七天。
type benchGateProbe struct {
	logger.Interface
	sql, renew, purgeNanos atomic.Int64
}

func (p *benchGateProbe) Trace(_ context.Context, _ time.Time, _ func() (string, int64), _ error) {
	p.sql.Add(1)
}
func (p *benchGateProbe) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if cmd.Name() == "memory" {
		return context.WithValue(ctx, p, time.Now()), nil
	}
	return ctx, nil
}
func (p *benchGateProbe) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	if cmd.Err() != nil || len(cmd.Args()) < 2 {
		return nil
	}
	if cmd.Name() == "evalsha" && cmd.Args()[1] == codingGateHoldRenewScript.Hash() {
		p.renew.Add(1)
	}
	if cmd.Name() == "eval" && strings.Contains(fmt.Sprint(cmd.Args()[1]), "PEXPIRE',KEYS[1],ARGV[2]") {
		p.renew.Add(1)
	}
	if strings.EqualFold(cmd.Name(), "memory") && strings.EqualFold(fmt.Sprint(cmd.Args()[1]), "purge") {
		if start, ok := ctx.Value(p).(time.Time); ok {
			p.purgeNanos.Store(int64(time.Since(start)))
		}
	}
	return nil
}
func (*benchGateProbe) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*benchGateProbe) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func benchEnvInt(key string, fallback int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func benchDurationStats(samples []time.Duration) (p50, p95, p99 time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(p float64) time.Duration {
		idx := int(math.Ceil(float64(len(sorted))*p)) - 1
		return sorted[idx]
	}
	return pick(0.5), pick(0.95), pick(0.99)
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
	rss := benchGoRSS()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("BENCH memory phase=%s used_memory=%d used_memory_rss=%d mem_fragmentation_ratio=%s lazyfree_pending_objects=%d go_rss=%d go_sys=%d", phase, m.used, m.rss, m.fragmentation, m.pending, rss, mem.Sys)
	return m
}

func benchGoRSS() int64 {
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
	return rss
}

func benchGateRebuild(t *testing.T, sid int, phase string, probe *benchGateProbe) benchRedisMemory {
	t.Helper()
	baseSQL := probe.sql.Load()
	probe.renew.Store(0)
	probe.purgeNanos.Store(0)
	peakRSS := benchGoRSS()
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
		rssTicker := time.NewTicker(100 * time.Millisecond)
		defer rssTicker.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-rssTicker.C:
				peakRSS = max(peakRSS, benchGoRSS())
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
	t.Logf("BENCH rebuild phase=%s sql=%d hold_renewals=%d go_peak_rss=%d auto_purge=%s", phase, probe.sql.Load()-baseSQL, probe.renew.Load(), peakRSS, time.Duration(probe.purgeNanos.Load()))
	t.Logf("BENCH M2 phase=%s duration=%s peak_used=%d peak_rss=%d server_used_memory_peak=%d heap_before=%d peak_heapalloc=%d heap_sys_peak=%d heap_after=%d total_alloc_delta=%d ping_max=%s ping_n=%d", phase, duration, max(peak.used, after.used), max(peak.rss, after.rss), after.highWater, msBefore.HeapAlloc, max(alloc, msBefore.HeapAlloc, msAfter.HeapAlloc), max(sys, msBefore.HeapSys, msAfter.HeapSys), msAfter.HeapAlloc, msAfter.TotalAlloc-msBefore.TotalAlloc, pingMax, pings)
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

// seedBenchReservations 按 60 RPM 的规模铺满两窗，全量时每秒一行，其他规模保留两分钟的测量余量。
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
		if long == benchYearSeconds {
			reservedAt = (now+30)/60*60 - long + int64(i)*(long/int64(n))
			if n == 366 {
				reservedAt += 3600
			}
		} else if n == 604800 {
			reservedAt = (now+30)/60*60 - long + int64(i)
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
	if n == 604800 || long == benchYearSeconds && n == 527040 {
		// 将造数期间已滚出的整分钟移到末尾，保留每分钟的行数。跨界前留出测量时间。
		clock, err := common.RDB.Time(t.Context()).Result()
		require.NoError(t, err)
		if remain := 60 - (clock.Unix()+30)%60; remain < 20 || long == benchYearSeconds && remain < 40 {
			time.Sleep(time.Duration(remain+1) * time.Second)
			clock, err = common.RDB.Time(t.Context()).Result()
			require.NoError(t, err)
		}
		from := codingWindowFirstSecond(clock.UnixMilli() - long*1000)
		require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND reserved_at < ?", sub.Id, from).
			Updates(map[string]any{"reserved_at": gorm.Expr("reserved_at + ?", long), "settled_at": gorm.Expr("settled_at + ?", long)}).Error)
	}
	require.NoError(t, DB.Model(&sub).UpdateColumn("coding_window_rev", int64(n)*2).Error)
	return time.Since(start)
}

const benchYearSeconds int64 = 31622400

func TestCodingPlanGateScaleBench(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN")) == "" || strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
		t.Skip("TEST_MYSQL_DSN and TEST_REDIS_ADDR are required")
	}
	rows := benchEnvInt("APIDUO_BENCH_ROWS", 604800)
	long := int64(604800)
	switch os.Getenv("APIDUO_BENCH_SCENARIO") {
	case "366d":
		rows, long = 527040, benchYearSeconds
	case "sparse":
		rows, long = 366, benchYearSeconds
	case "", "7d":
	default:
		t.Fatal("unknown scenario")
	}
	db := openCodingPlanMatrixDB(t, "mysql")
	migrateCodingPlanMatrixTables(t, db)
	fx := seedCodingPlanMatrixAdmission(t, db)
	sub := fx.sub
	require.NoError(t, db.Model(&sub).Updates(map[string]any{
		"coding_window_5h_quota":      int64(1) << 45,
		"coding_window_week_quota":    int64(1) << 45,
		"coding_concurrency_limit":    100,
		"coding_rpm_limit":            0,
		"coding_window_short_seconds": 18000,
		"coding_window_long_seconds":  long,
		"coding_team_seats":           0,
	}).Error)
	require.NoError(t, db.First(&sub, sub.Id).Error)

	for _, n := range []int{1000, rows} {
		if n > rows || long == benchYearSeconds && n != rows {
			continue
		}
		t.Run(fmt.Sprintf("rows_%d", n), func(t *testing.T) {
			runCodingGateScaleScenario(t, sub, n)
		})
	}
}

func runCodingGateScaleScenario(t *testing.T, sub UserSubscription, n int) {
	ctx, client := context.Background(), common.RDB
	probe := &benchGateProbe{Interface: DB.Logger}
	DB.Logger = probe
	t.Cleanup(func() { DB.Logger = probe.Interface })
	client.AddHook(probe)
	benchResetGateScenario(t, DB, sub.Id)
	t.Logf("BENCH seed start rows=%d", n)
	seedDur := seedBenchReservations(t, sub, n)
	t.Logf("BENCH seed rows=%d duration=%s", n, seedDur)

	// 批量造数后刷新测试表统计，避免首轮分页沿用空表执行计划。
	require.NoError(t, DB.Exec("ANALYZE TABLE coding_it_coding_plan_reservations").Error)

	// ---------- M2 重建包络（同时得到后续热路径/校验的 Redis 状态） ----------
	before := benchMemorySnapshot(t, "empty")
	first := benchGateRebuild(t, sub.Id, "first", probe)
	benchGateRebuild(t, sub.Id, "overwrite", probe)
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
	var bucketCount [2]int64
	for w, count := range []int64{int64(n) * short / long, int64(n)} {
		duration := []int64{short, long}[w]
		require.NoError(t, sub.windowRows(DB).Where("reserved_at >= ?", codingWindowFirstSecond(codingAdmissionRedisNowMs(t)-duration*1000)).Select("COUNT(DISTINCT ("+codingBucketStartSQL+"))").Scan(&bucketCount[w]).Error)
		if n == 604800 {
			require.Equal(t, []int64{300, 10080}[w], bucketCount[w])
		}
		if long == benchYearSeconds {
			require.Equal(t, count, bucketCount[w])
		}
		var sum int64
		require.NoError(t, sub.windowRows(DB).Where("reserved_at >= ?", codingWindowFirstSecond(codingAdmissionRedisNowMs(t)-duration*1000)).Select(codingBucketSum).Scan(&sum).Error)
		require.Equal(t, count*5, sum)
		require.Equal(t, bucketCount[w], client.ZCard(ctx, keys[2*w]).Val())
		require.Equal(t, bucketCount[w], client.HLen(ctx, keys[2*w+1]).Val())
		require.Equal(t, strconv.FormatInt(count*5, 10), client.Get(ctx, keys[4+w]).Val())
	}
	t.Logf("BENCH M1 rows=%d first_delta=%d overwrite_delta=%d window_bytes=%d short_card=%d long_card=%d short_used=%s long_used=%s", n, first.used-before.used, after.used-before.used, windowMem, client.ZCard(ctx, keys[0]).Val(), client.ZCard(ctx, keys[2]).Val(), client.Get(ctx, keys[4]).Val(), client.Get(ctx, keys[5]).Val())

	if n == 604800 {
		// Redis 7 默认分配器下，v2 短成员基线增量为 109.32 MB。
		require.Less(t, windowMem, int64(10_000_000))
		require.Less(t, after.used-before.used, int64(10_000_000))
	}
	if long == benchYearSeconds && n == 527040 {
		require.Less(t, windowMem, int64(110_000_000))
	}
	var reads []time.Duration
	for range 50 {
		start := time.Now()
		usage, err := GetCodingPlanGateUsage(sub.Id, short, long)
		reads = append(reads, time.Since(start))
		require.NoError(t, err)
		require.Equal(t, int64(n)*short/long*5, usage.Window5hUsed)
		require.Equal(t, int64(n)*5, usage.WindowWeekUsed)
	}
	a, b, c := benchDurationStats(reads)
	t.Logf("BENCH active p50=%s p95=%s p99=%s", a, b, c)
	// ---------- 快检耗时 ----------
	sqlStart := probe.sql.Load()
	fastStart := time.Now()
	fastStats, fastErr := ReconcileCodingPlanGateFastState(0)
	t.Logf("BENCH fast rows=%d err=%v wall=%s measured=%s candidates=%d reserved=%d commands=%d peak_pipeline=%d rebuilt=%d busy=%d",
		n, fastErr, time.Since(fastStart), fastStats.Duration, fastStats.CheckedCandidates, fastStats.ReservedRows, fastStats.Commands, fastStats.MaxPipelineCommands, fastStats.Rebuilds, fastStats.Busy)

	t.Logf("BENCH fast sql=%d", probe.sql.Load()-sqlStart)
	require.NoError(t, fastErr)
	require.Zero(t, fastStats.Rebuilds)

	// ---------- M4 深查覆盖（连续调用模拟多轮维护） ----------
	tickCap := n/5000*2 + 30
	tickDurations := make([]time.Duration, 0, tickCap)
	var totalRows, totalCommands, maxPipeline, timedOut, maxBatches int
	sqlStart = probe.sql.Load()
	deepStart := time.Now()
	var check CodingPlanGateCheck
	completedTicks := 0
	for i := 0; i < tickCap; i++ {
		perTick := probe.sql.Load()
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
		t.Logf("BENCH tick=%d duration=%s rows=%d commands=%d max_pipe=%d sql=%d timeout=%v final_pages=%d max_hold=%s cursor=%d result=%s", i+1, stats.Duration, stats.RowsChecked, stats.Commands, stats.MaxPipelineCommands, probe.sql.Load()-perTick-1, stats.TimedOut, stats.FinalPages, stats.MaxHold, check.CursorId, check.LastResult)
		completedTicks = i + 1
		if check.LastResult == "clean" && check.RoundStartedAt == 0 && check.LastCompletedAt > 0 {
			break
		}
	}
	deepWall := time.Since(deepStart)
	t.Logf("BENCH deep sql=%d", probe.sql.Load()-sqlStart-int64(completedTicks))
	p50, p95, p99 := benchDurationStats(tickDurations)
	t.Logf("BENCH M4 deep rows=%d ticks=%d wall=%s tick_p50=%s tick_p95=%s tick_p99=%s tick_times=%v total_rows=%d total_commands=%d peak_pipeline=%d max_batches_per_tick=%d timed_out=%d result=%s rows_checked=%d",
		n, completedTicks, deepWall, p50, p95, p99, tickDurations, totalRows, totalCommands, maxPipeline, maxBatches, timedOut, check.LastResult, check.RowsChecked)

	require.Equal(t, "clean", check.LastResult)
	require.EqualValues(t, bucketCount[1], totalRows)
	require.LessOrEqual(t, maxPipeline, codingGatePipelineLimit)

	// ---------- M3 准入热路径（60万行之上） ----------
	preLatencies, settleLatencies := make([]time.Duration, 0, 50), make([]time.Duration, 0, 50)
	var preSQL, settleSQL int64
	callsBefore := benchRedisCommandCalls(ctx, client)
	for i := range cap(preLatencies) {
		req := admissionRequest(sub, fmt.Sprintf("hot-%016d-%018d", n, i), 5)
		sqlStart = probe.sql.Load()
		start := time.Now()
		_, err := PreConsumeCodingPlanSubscription(req)
		require.NoError(t, err)
		reqDone := time.Now()
		midSQL := probe.sql.Load()
		require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
		preSQL += midSQL - sqlStart
		settleSQL += probe.sql.Load() - midSQL
		preLatencies = append(preLatencies, reqDone.Sub(start))
		settleLatencies = append(settleLatencies, time.Since(reqDone))
	}
	callsAfter := benchRedisCommandCalls(ctx, client)
	preP50, preP95, preP99 := benchDurationStats(preLatencies)
	setP50, setP95, setP99 := benchDurationStats(settleLatencies)
	t.Logf("BENCH M3 hot rows=%d samples=%d pre_p50=%s pre_p95=%s pre_p99=%s settle_p50=%s settle_p95=%s settle_p99=%s redis_calls_per_phase=%.1f redis_calls_per_request=%.1f",
		n, len(preLatencies), preP50, preP95, preP99, setP50, setP95, setP99, float64(callsAfter-callsBefore)/float64(len(preLatencies)*2), float64(callsAfter-callsBefore)/float64(len(preLatencies)))

	t.Logf("BENCH M3 SQL pre=%.2f settle=%.2f", float64(preSQL)/float64(len(preLatencies)), float64(settleSQL)/float64(len(settleLatencies)))
	require.LessOrEqual(t, preSQL, int64(len(preLatencies)*10+1))
	require.LessOrEqual(t, settleSQL, int64(len(settleLatencies)*10))
	require.Less(t, callsAfter-callsBefore, int64(len(preLatencies)*62))
	if long == benchYearSeconds && n == 527040 {
		require.NoError(t, client.Del(ctx, keys[5]).Err())
		_, err := GetCodingPlanGateUsage(sub.Id, short, long)
		require.ErrorContains(t, err, "COUNTER_MISSING")
		require.False(t, codingUsageBudget(&sub, common.GetTimestamp()).GateAvailable)
		start := time.Now()
		queued := false
		for tick := 1; tick <= tickCap; tick++ {
			stats, err := ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			if stats.RebuildReasons["queued_counter_missing"] == 1 {
				t.Logf("BENCH counter_missing queued tick=%d wall=%s", tick, time.Since(start))
				queued = true
				break
			}
		}
		require.True(t, queued)
		start = time.Now()
		recovered, err := RecoverCodingPlanGateSubscriptions(1)
		require.NoError(t, err)
		require.Equal(t, 1, recovered)
		usage, err := GetCodingPlanGateUsage(sub.Id, short, long)
		require.NoError(t, err)
		var amount int64
		require.NoError(t, sub.windowRows(DB).Where("reserved_at >= ?", codingWindowFirstSecond(codingAdmissionRedisNowMs(t)-long*1000)).Select(codingBucketSum).Scan(&amount).Error)
		require.Equal(t, amount, usage.WindowWeekUsed)
		t.Logf("BENCH counter_missing recovered=%d wall=%s used=%d", recovered, time.Since(start), amount)
		if os.Getenv("APIDUO_BENCH_PURGE") == "1" {
			require.Eventually(t, func() bool {
				m, err := readBenchRedisMemory(ctx, client)
				return err == nil && m.pending == 0
			}, 10*time.Second, 50*time.Millisecond)
			time.Sleep(300 * time.Millisecond)
			benchMemorySnapshot(t, "throttled_before_purge")
			stopPing := benchPingProbe(ctx, client, time.Millisecond)
			start = time.Now()
			require.NoError(t, client.Do(ctx, "MEMORY", "PURGE").Err())
			duration := time.Since(start)
			maxPing, _ := stopPing()
			t.Logf("BENCH throttled_purge duration=%s ping_max=%s", duration, maxPing)
			time.Sleep(300 * time.Millisecond)
			benchMemorySnapshot(t, "throttled_after_purge")
		}
	}
	require.NoError(t, DB.Model(&CodingPlanGateCompensation{}).Where("resolved_at > 0").UpdateColumn("resolved_at", 1).Error)
	start := time.Now()
	pruned, err := PruneCodingPlanGateCompensations(0, 500)
	require.NoError(t, err)
	require.EqualValues(t, 2*len(preLatencies), pruned)
	t.Logf("BENCH event_prune count=%d duration=%s", pruned, time.Since(start))
	// ---------- 过期残留场景（仅在最大规模下执行） ----------
	if n >= 100000 {
		runCodingGateResidueScenario(t, sub, int(long/60))
	}
}

// runCodingGateResidueScenario 模拟用户停用超过长窗时长后回来：Redis 还留着大量已过期成员，
// 主库已没有当前有效的窗口成员。
func runCodingGateResidueScenario(t *testing.T, sub UserSubscription, n int) {
	ctx, client := context.Background(), common.RDB
	require.NoError(t, DB.Model(&sub).UpdateColumn("coding_window_generation", sub.CodingWindowGeneration+1).Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_coding_plan_gate_checks").Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_coding_plan_gate_compensations").Error)
	require.NoError(t, DB.Exec("DELETE FROM coding_it_subscription_pre_consume_records").Error)
	require.NoError(t, client.FlushDB(ctx).Err())
	require.NoError(t, client.Set(ctx, codingPlanGateReadyKey(), "1", 0).Err())
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sub.Id)+":generation", sub.CodingWindowGeneration, 0).Err())
	require.NoError(t, client.Set(ctx, codingGateAppliedKey(sub.Id), fmt.Sprintf("%d:0", sub.CodingWindowRev), 0).Err())
	codingGateCursor.Store(0)
	codingGateFastCursor.Store(0)

	nowMs, err := client.Time(ctx).Result()
	require.NoError(t, err)
	short, long := sub.CodingWindowSeconds()
	expiredBucket := codingWindowBucket(nowMs.Unix() - long - 3600)
	longZ, longH, longUsed := codingPlanWindowLongZSetKey(sub.Id), codingPlanWindowLongQuotaKey(sub.Id), codingPlanWindowLongUsedKey(sub.Id)
	seedStart := time.Now()
	const chunk = 500
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		pipe := client.Pipeline()
		zs := make([]*redis.Z, 0, end-start)
		fields := make([]any, 0, (end-start)*2)
		for i := start; i < end; i++ {
			bucket := expiredBucket - int64(i)
			member := strconv.FormatInt(bucket, 10)
			zs = append(zs, &redis.Z{Score: float64(codingWindowCenter(bucket)), Member: member})
			fields = append(fields, member, "5:1")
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

	// 模拟仍有活跃桶时的最大可读残留，验证批量读取和分次清理。
	if n == 527040 {
		mixed := sub.Id + 1
		z, h, u := codingPlanWindowLongZSetKey(mixed), codingPlanWindowLongQuotaKey(mixed), codingPlanWindowLongUsedKey(mixed)
		for i := 0; i < codingPlanWindowCounterLimit; i += chunk {
			zs := make([]*redis.Z, 0, chunk)
			fields := make([]any, 0, 2*chunk)
			for j := range chunk {
				bucket := expiredBucket - int64(i+j)
				zs = append(zs, &redis.Z{Score: float64(codingWindowCenter(bucket)), Member: bucket})
				fields = append(fields, bucket, "5:1")
			}
			require.NoError(t, client.ZAdd(ctx, z, zs...).Err())
			require.NoError(t, client.HSet(ctx, h, fields...).Err())
		}
		live := codingWindowBucket(nowMs.Unix())
		require.NoError(t, client.ZAdd(ctx, z, &redis.Z{Score: float64(codingWindowCenter(live)), Member: live}).Err())
		require.NoError(t, client.HSet(ctx, h, live, "7:2").Err())
		require.NoError(t, client.Set(ctx, u, codingPlanWindowCounterLimit*5+7, time.Hour).Err())
		start := time.Now()
		usage, err := GetCodingPlanGateUsage(mixed, short, long)
		require.NoError(t, err)
		require.EqualValues(t, 7, usage.WindowWeekUsed)
		read := time.Since(start)
		stopPing := benchPingProbe(ctx, client, time.Millisecond)
		start = time.Now()
		require.NoError(t, reserveCodingPlanWindows(mixed, "mixed", 5, 100, 100, short, long))
		reserve := time.Since(start)
		maxPing, _ := stopPing()
		require.EqualValues(t, 1, client.ZCard(ctx, z).Val())
		require.Equal(t, "12", client.Get(ctx, u).Val())
		t.Logf("BENCH mixed residue=%d read=%s reserve=%s ping_max=%s", codingPlanWindowCounterLimit, read, reserve, maxPing)
		require.NoError(t, client.Unlink(ctx, codingPlanWindowAllKeys(mixed)...).Err())
	}
	idle := time.Now()
	usage, err := GetCodingPlanGateUsage(sub.Id, short, long)
	require.NoError(t, err)
	require.Zero(t, usage.WindowWeekUsed)
	t.Logf("BENCH residue idle_read=%s used=%d", time.Since(idle), usage.WindowWeekUsed)
	// 维护 prune 单次脚本耗时（当前 maintenanceLimit = codingGatePruneBatch）。
	owner, err := holdCodingPlanGate(sub.Id)
	require.NoError(t, err)
	pruneStart := time.Now()
	pruneRes, pruneErr := codingPlanPruneWindowsScript.Run(ctx, client, append(codingPlanWindowAllKeys(sub.Id), codingPlanGateHoldKey(sub.Id)),
		short*1000, long*1000, int64(codingGatePruneBatch), owner).Int64Slice()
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
	var checkpoints int64
	require.NoError(t, DB.Model(&CodingPlanGateCheck{}).Where("user_subscription_id = ?", sub.Id).Count(&checkpoints).Error)
	require.Zero(t, checkpoints, "idle admission must not rebuild")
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
	probe := &gateSQLProbe{Interface: db.Logger}
	db.Logger = probe
	candidates, _, err := codingGateCandidates(ctx, 0, codingGateCandidatePage)
	db.Logger = probe.Interface
	t.Logf("BENCH explain candidates n=%d err=%v duration=%s", len(candidates), err, time.Since(start))
	require.NoError(t, err)

	start = time.Now()
	reason, missing, err := (&codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}).inspectFastGate(ctx, &g, nil, false)
	t.Logf("BENCH explain inspectFastGate reason=%q missing=%v err=%v duration=%s", reason, missing, err, time.Since(start))
	require.NoError(t, err)

	start = time.Now()
	fwReason, err := (&codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}).checkFastWindows(ctx, &g, 0)
	t.Logf("BENCH explain checkFastWindows reason=%q err=%v duration=%s", fwReason, err, time.Since(start))

	first, last, err := g.bucketRange(ctx)
	require.NoError(t, err)
	cutoff := codingWindowFirstSecond(g.now-g.durations[0]) - 1
	plan := func(label, sql string, args ...any) {
		var out []map[string]any
		require.NoError(t, DB.Raw("EXPLAIN "+sql, args...).Scan(&out).Error)
		b, _ := common.Marshal(out)
		t.Logf("BENCH explain plan %s: %s", label, string(b))
	}
	for i, sql := range probe.queries {
		plan(fmt.Sprintf("discovery_%d", i), sql)
	}
	plan("deep_batch",
		"SELECT "+codingBucketStartSQL+" AS start, "+codingBucketSum+" AS amount FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND window_generation = 0 AND status IN ('reserved','settled') AND reserved_at >= ? AND reserved_at < ? GROUP BY "+codingBucketStartSQL+" HAVING "+codingBucketSum+" > 0 ORDER BY start",
		sub.Id, first*60, (first+500)*60)
	plan("fast_window_settled",
		"SELECT reserved_at FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND status = 'settled' AND window_generation = 0 AND reserved_at > ? AND settled_quota > 0 LIMIT 1",
		sub.Id, cutoff)
	// 快检在最新活跃成员存在时不会重新查 settled 的场景
	plan("reservation_increase", "SELECT 1 FROM coding_it_coding_plan_reservations WHERE settlement_pending = ? AND user_subscription_id = ? AND settled_at = 0 AND ((status = 'reserved' AND settlement_delta > 0) OR (status = 'refunded' AND settlement_delta > -reserved_quota)) LIMIT 1", true, sub.Id)
	plan("task_increase", "SELECT 1 FROM coding_it_tasks WHERE billing_pending_subscription_id = ? AND billing_settle_pending = ? AND billing_pending_target > quota LIMIT 1", sub.Id, true)
	plan("fast_reserved",
		"SELECT id, request_id, seat_id, window_generation, reserved_at, reserved_quota FROM coding_it_coding_plan_reservations WHERE user_subscription_id = ? AND status = 'reserved' LIMIT 1001",
		sub.Id)

	// 重建时间构成：仅 DB 分页读取（无 Redis 写入）与完整重建对比
	start = time.Now()
	var total int
	for cursor := first; cursor <= last; cursor += 500 {
		rows, err := g.buckets(ctx, cursor*60, (cursor+500)*60, 500)
		require.NoError(t, err)
		total += len(rows)
	}
	t.Logf("BENCH explain rebuild_db_scan buckets=%d duration=%s", total, time.Since(start))
}
