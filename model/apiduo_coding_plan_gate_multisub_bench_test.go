//go:build apiduo_bench

package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// 千订阅容量压测（隔离 MySQL + 真实 Redis，仅 apiduo_bench 构建标签下编译）：
//
//	TEST_MYSQL_DSN=... TEST_REDIS_ADDR=127.0.0.1:36397 \
//	  APIDUO_MSUB_SCENARIO=7d APIDUO_MSUB_COUNT=1000 APIDUO_MSUB_BUCKETS=1440 \
//	  go test -tags apiduo_bench -run TestCodingPlanGateMultiSubBench -v -count=1 ./model
//
// 覆盖：千订阅建窗内存、模拟 Redis 整库丢失后的 bootstrap/ready 发布、
// 30 秒 20 订阅的生产恢复调度、持续准入 503 占比与首/全恢复时间、
// BGREWRITEAOF 与恢复叠加、Redis/OOM/淘汰指标。

type msubAdmissionStats struct {
	mu           sync.Mutex
	ok, unavail  atomic.Int64
	other        atomic.Int64
	refundErr    atomic.Int64
	okLat        []time.Duration
	unavailLat   []time.Duration
	errorSamples []string
	firstSuccess time.Time
	lastSuccess  time.Time
	firstUnavail time.Time
}

func (s *msubAdmissionStats) recordLatency(d time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		if len(s.okLat) < 60000 {
			s.okLat = append(s.okLat, d)
		}
		now := time.Now()
		if s.firstSuccess.IsZero() {
			s.firstSuccess = now
		}
		s.lastSuccess = now
		return
	}
	if s.firstUnavail.IsZero() {
		s.firstUnavail = time.Now()
	}
	if len(s.unavailLat) < 20000 {
		s.unavailLat = append(s.unavailLat, d)
	}
}

func (s *msubAdmissionStats) recordError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.errorSamples) < 8 {
		s.errorSamples = append(s.errorSamples, err.Error())
	}
}

func msubPercentiles(samples []time.Duration) (p50, p95, p99 time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(p float64) time.Duration {
		idx := int(float64(len(sorted))*p+0.999999) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sorted) {
			idx = len(sorted) - 1
		}
		return sorted[idx]
	}
	return pick(0.5), pick(0.95), pick(0.99)
}

func msubParseRedisInfo(raw string) map[string]string {
	out := make(map[string]string)
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if ok {
			out[k] = v
		}
	}
	return out
}

type msubRedisSampler struct {
	mu              sync.Mutex
	usedPeak        int64
	rssPeak         int64
	hwmPeak         int64
	lastUsed        int64
	maxMemory       int64
	evicted         int64
	rejected        int64
	totalErrReplies int64
	oomErrors       int64
	aofEnabled      bool
	aofRewritePeak  int
	aofRewriteFails int
	samples         int
	lastErr         string
	stop            chan struct{}
	done            chan struct{}
	stopOnce        sync.Once
}

func (s *msubRedisSampler) start(client *redis.Client) {
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(s.done)
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			s.sample(client)
			select {
			case <-s.stop:
				return
			case <-tick.C:
			}
		}
	}()
}

func (s *msubRedisSampler) sample(client *redis.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mem, err := client.Info(ctx, "memory").Result()
	if err != nil {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.mu.Unlock()
		return
	}
	stats, _ := client.Info(ctx, "stats").Result()
	persist, _ := client.Info(ctx, "persistence").Result()
	errStats, _ := client.Info(ctx, "errorstats").Result()
	m := msubParseRedisInfo(mem)
	st := msubParseRedisInfo(stats)
	pe := msubParseRedisInfo(persist)
	es := msubParseRedisInfo(errStats)
	toInt := func(v string) int64 {
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	var oom int64
	for k, v := range es {
		if strings.Contains(strings.ToUpper(k), "OOM") {
			oom += toInt(v)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.samples++
	s.lastUsed = toInt(m["used_memory"])
	if v := s.lastUsed; v > s.usedPeak {
		s.usedPeak = v
	}
	if v := toInt(m["used_memory_rss"]); v > s.rssPeak {
		s.rssPeak = v
	}
	if v := toInt(m["used_memory_peak"]); v > s.hwmPeak {
		s.hwmPeak = v
	}
	if v := toInt(m["maxmemory"]); v > 0 {
		s.maxMemory = v
	}
	if v := toInt(st["evicted_keys"]); v > s.evicted {
		s.evicted = v
	}
	if v := toInt(st["rejected_connections"]); v > s.rejected {
		s.rejected = v
	}
	if v := toInt(st["total_error_replies"]); v > s.totalErrReplies {
		s.totalErrReplies = v
	}
	if oom > s.oomErrors {
		s.oomErrors = oom
	}
	if pe["aof_enabled"] == "1" {
		s.aofEnabled = true
	}
	if v := int(toInt(pe["aof_rewrite_in_progress"])); v > s.aofRewritePeak {
		s.aofRewritePeak = v
	}
	if strings.Contains(pe["aof_last_bgrewrite_status"], "err") {
		s.aofRewriteFails++
	}
}

func (s *msubRedisSampler) snapshot() (usedPeak, rssPeak, hwmPeak, maxMemory, evicted, oom int64, aof bool, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usedPeak, s.rssPeak, s.hwmPeak, s.maxMemory, s.evicted, s.oomErrors, s.aofEnabled, s.lastErr
}

func (s *msubRedisSampler) stopAndWait() {
	s.stopOnce.Do(func() {
		if s.stop != nil {
			close(s.stop)
			<-s.done
		}
	})
}

func benchAofRewrite(t *testing.T, ctx context.Context, client *redis.Client, label string) (time.Duration, string) {
	t.Helper()
	start := time.Now()
	if err := client.Do(ctx, "BGREWRITEAOF").Err(); err != nil {
		t.Logf("BENCH MSUB aof=%s trigger_error=%v", label, err)
		return 0, err.Error()
	}
	for time.Since(start) < 180*time.Second {
		raw, err := client.Info(ctx, "persistence").Result()
		if err == nil {
			p := msubParseRedisInfo(raw)
			if p["aof_rewrite_in_progress"] == "0" {
				d := time.Since(start)
				t.Logf("BENCH MSUB aof=%s duration=%s status=%s current_size=%s base_size=%s", label, d, p["aof_last_bgrewrite_status"], p["aof_current_size"], p["aof_base_size"])
				return d, p["aof_last_bgrewrite_status"]
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("BENCH MSUB aof=%s timeout after 180s", label)
	return 0, "timeout"
}

func TestCodingPlanGateMultiSubBench(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN")) == "" || strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")) == "" {
		t.Skip("TEST_MYSQL_DSN and TEST_REDIS_ADDR are required")
	}
	scenario := os.Getenv("APIDUO_MSUB_SCENARIO")
	if scenario == "" {
		scenario = "7d"
	}
	long := int64(604800)
	switch scenario {
	case "7d":
	case "366d":
		long = benchYearSeconds
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
	count := benchEnvInt("APIDUO_MSUB_COUNT", 1000)
	buckets := benchEnvInt("APIDUO_MSUB_BUCKETS", 1440)
	workers := benchEnvInt("APIDUO_MSUB_WORKERS", 4)
	tickSeconds := benchEnvInt("APIDUO_MSUB_TICK_SECONDS", 30)
	workerDelayMs := benchEnvInt("APIDUO_MSUB_WORKER_DELAY_MS", 100)
	if count <= 0 || buckets <= 0 {
		t.Fatal("invalid count or buckets")
	}
	db := openCodingPlanMatrixDB(t, "mysql")
	migrateCodingPlanMatrixTables(t, db)
	fx := seedCodingPlanMatrixAdmission(t, db)
	ctx := t.Context()
	client := common.RDB
	require.NotNil(t, client)

	// ---- 订阅与历史行 ----
	now := GetDBTimestamp()
	subs := make([]UserSubscription, count)
	for i := range subs {
		subs[i] = UserSubscription{
			UserId:                   501,
			PlanId:                   fx.plan.Id,
			AmountTotal:              int64(1) << 40,
			StartTime:                now,
			EndTime:                  now + 365*24*3600,
			Status:                   "active",
			CodingEnabled:            true,
			CodingProtocols:          fx.plan.CodingProtocols,
			CodingModelPrefixes:      fx.plan.CodingModelPrefixes,
			CodingWindow5hQuota:      int64(1) << 40,
			CodingWindowWeekQuota:    int64(1) << 40,
			CodingConcurrencyLimit:   100,
			CodingTokenLimit:         4,
			CodingVersion:            "v1",
			CodingWindowShortSeconds: 18000,
			CodingWindowLongSeconds:  long,
			CodingWindowRev:          int64(buckets) * 2,
		}
	}
	seedStart := time.Now()
	require.NoError(t, db.CreateInBatches(&subs, 200).Error)
	for i := range subs {
		require.NotZero(t, subs[i].Id)
	}
	// 造数：每订阅 buckets 行已结算预约均匀分布在长窗内。每批 2000 行。
	const rowBatch = 2000
	rows := make([]CodingPlanReservation, 0, rowBatch)
	totalRows := 0
	for idx := range subs {
		sub := subs[idx]
		span := long - 240
		for i := 0; i < buckets; i++ {
			at := now - long + 120 + int64(i)*span/int64(buckets)
			rows = append(rows, CodingPlanReservation{
				RequestId:          fmt.Sprintf("msub-%d-%06d", sub.Id, i),
				UserId:             sub.UserId,
				UserSubscriptionId: sub.Id,
				Status:             CodingReservationStatusSettled,
				ReservedAt:         at,
				SettledAt:          at + 1,
				ReservedQuota:      1,
				SettledQuota:       1,
				UpdatedAt:          now,
				ModelName:          "claude-sonnet-4-5",
			})
			totalRows++
			if len(rows) == rowBatch {
				require.NoError(t, db.CreateInBatches(rows, rowBatch).Error)
				rows = rows[:0]
			}
		}
		if idx > 0 && idx%100 == 0 {
			t.Logf("BENCH MSUB seed progress=%d/%d rows=%d elapsed=%s", idx, count, totalRows, time.Since(seedStart))
		}
	}
	if len(rows) > 0 {
		require.NoError(t, db.CreateInBatches(rows, rowBatch).Error)
	}
	require.NoError(t, db.Exec("ANALYZE TABLE coding_it_coding_plan_reservations").Error)
	t.Logf("BENCH MSUB seeded scenario=%s subscriptions=%d buckets=%d rows=%d duration=%s", scenario, count, buckets, totalRows, time.Since(seedStart))

	// 模拟 Redis 整库丢失：清空全部键（含 ready 与窗口）。
	require.NoError(t, client.FlushDB(ctx).Err())
	codingGateCursor.Store(0)

	sampler := &msubRedisSampler{}
	sampler.start(client)
	defer sampler.stopAndWait()

	stats := &msubAdmissionStats{}
	admitCtx, cancelAdmit := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var counter atomic.Int64
	workerDelay := time.Duration(workerDelayMs) * time.Millisecond
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for n := 0; ; n++ {
				if admitCtx.Err() != nil {
					return
				}
				seq := counter.Add(1) - 1
				sub := subs[int(seq)%len(subs)]
				reqID := fmt.Sprintf("msub-adm-%d-%d-%d", wid, n, time.Now().UnixNano())
				start := time.Now()
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, reqID, 1))
				lat := time.Since(start)
				if err == nil {
					stats.ok.Add(1)
					stats.recordLatency(lat, true)
					if rerr := RefundCodingPlanSubscription(reqID); rerr != nil {
						stats.refundErr.Add(1)
						if stats.refundErr.Load() <= 5 {
							t.Logf("BENCH MSUB refund error req=%s: %v", reqID, rerr)
						}
					}
				} else {
					var gate *CodingPlanGateError
					if errors.As(err, &gate) && gate.Code == codingplan.CodeGateUnavailable {
						stats.unavail.Add(1)
						stats.recordLatency(lat, false)
					} else {
						stats.other.Add(1)
						stats.recordError(err)
					}
				}
				select {
				case <-admitCtx.Done():
					return
				case <-time.After(workerDelay):
				}
			}
		}(w)
	}

	// ---- 引导：标记恢复、发布 ready ----
	t0 := time.Now()
	marked, err := EnsureCodingPlanGateRecoveryStateContext(ctx)
	bootDur := time.Since(t0)
	require.NoError(t, err)
	readyAt := time.Since(t0)
	readyVal := client.Get(ctx, codingPlanGateReadyKey()).Val()
	t.Logf("BENCH MSUB bootstrap marked=%d duration=%s ready_value=%s ready_after=%s", marked, bootDur, readyVal, readyAt)

	// ---- 生产口径恢复循环：每 30 秒 20 个订阅 ----
	var aofDone chan string
	aofTriggered := false
	recoverStart := time.Now()
	rounds := 0
	next := time.Now().Add(time.Duration(tickSeconds) * time.Second)
	for {
		rounds++
		roundStart := time.Now()
		recovered, rerr := RecoverCodingPlanGateSubscriptionsContext(ctx, 0)
		roundDur := time.Since(roundStart)
		var remaining int64
		require.NoError(t, db.Model(&UserSubscription{}).Where("coding_enabled = ? AND coding_gate_recovery = ?", true, true).Count(&remaining).Error)
		t.Logf("BENCH MSUB round=%d recovered=%d remaining=%d round_duration=%s elapsed=%s err=%v", rounds, recovered, remaining, roundDur, time.Since(t0), rerr)
		if rerr != nil {
			// 继续下一轮，记录错误；不阻断整体压测。
			t.Logf("BENCH MSUB round_error=%v", rerr)
		}
		if remaining == 0 {
			break
		}
		if !aofTriggered && remaining <= int64(count*40/100) {
			aofTriggered = true
			aofDone = make(chan string, 1)
			go func() {
				d, status := benchAofRewrite(t, context.Background(), client, "mid_recovery")
				aofDone <- fmt.Sprintf("duration=%s status=%s", d, status)
			}()
		}
		if wait := time.Until(next); wait > 0 {
			time.Sleep(wait)
		} else {
			t.Logf("BENCH MSUB round_overrun_by=%s", -time.Until(next))
		}
		next = time.Now().Add(time.Duration(tickSeconds) * time.Second)
	}
	recoverTotal := time.Since(recoverStart)
	if aofDone != nil {
		select {
		case info := <-aofDone:
			t.Logf("BENCH MSUB aof_result=%s", info)
		case <-time.After(200 * time.Second):
			t.Logf("BENCH MSUB aof_result=timeout")
		}
	}

	// 恢复完成后继续成功流量一小段。
	time.Sleep(3 * time.Second)
	allOther := stats.other.Load()
	allRefund := stats.refundErr.Load()
	cancelAdmit()
	wg.Wait()
	sampler.stopAndWait()
	finalUsed, finalRSS, finalPeak, maxMem, evicted, oomErrors, aofEnabled, lastErr := sampler.snapshot()

	var remainingFinal int64
	require.NoError(t, db.Model(&UserSubscription{}).Where("coding_gate_recovery = ?", true).Count(&remainingFinal).Error)
	require.Zero(t, remainingFinal, "all subscriptions should recover")

	// 抽查窗口键可用。
	probe := 0
	step := max(1, count/10)
	for i := 0; i < count && probe < 10; i += step {
		sid := subs[i].Id
		ok, err := client.Exists(ctx, codingPlanWindowLongUsedKey(sid), codingPlanWindowLongQuotaKey(sid), codingPlanWindowLongZSetKey(sid)).Result()
		require.NoError(t, err)
		if ok == 3 {
			probe++
		}
	}
	require.Positive(t, probe, "recovered subscriptions should carry complete window keys")

	stats.mu.Lock()
	okLat := append([]time.Duration(nil), stats.okLat...)
	unavailLat := append([]time.Duration(nil), stats.unavailLat...)
	firstSuccess := stats.firstSuccess
	firstUnavail := stats.firstUnavail
	errSamples := append([]string(nil), stats.errorSamples...)
	stats.mu.Unlock()
	okP50, okP95, okP99 := msubPercentiles(okLat)
	unP50, unP95, unP99 := msubPercentiles(unavailLat)
	var firstSuccessAfter, firstUnavailAfter time.Duration
	if !firstSuccess.IsZero() && firstSuccess.After(t0) {
		firstSuccessAfter = firstSuccess.Sub(t0)
	}
	if !firstUnavail.IsZero() && firstUnavail.After(t0) {
		firstUnavailAfter = firstUnavail.Sub(t0)
	}
	okN, unavailN := stats.ok.Load(), stats.unavail.Load()
	var successRate float64
	if okN+unavailN > 0 {
		successRate = float64(okN) * 100 / float64(okN+unavailN)
	}
	t.Logf("BENCH MSUB RESULT scenario=%s subscriptions=%d buckets=%d rows=%d tick=%ds workers=%d", scenario, count, buckets, totalRows, tickSeconds, workers)
	t.Logf("BENCH MSUB RESULT bootstrap_marked=%d bootstrap_duration=%s ready_after=%s ready_value=%s rounds=%d recovery_total=%s first_success_after=%s",
		marked, bootDur, readyAt, readyVal, rounds, recoverTotal, firstSuccessAfter)
	t.Logf("BENCH MSUB RESULT admission_ok=%d admission_unavailable=%d admission_other=%d refund_errors=%d success_rate=%.2f%% first_unavailable_after=%s",
		okN, unavailN, allOther, allRefund, successRate, firstUnavailAfter)
	t.Logf("BENCH MSUB RESULT ok_latency_p50=%s ok_p95=%s ok_p99=%s samples=%d unavailable_p50=%s unavailable_p95=%s unavailable_p99=%s samples=%d",
		okP50, okP95, okP99, len(okLat), unP50, unP95, unP99, len(unavailLat))
	t.Logf("BENCH MSUB RESULT redis_used_peak=%d redis_rss_peak=%d redis_hwm_peak=%d maxmemory=%d aof_enabled=%t evicted_keys=%d oom_errors=%d last_err=%s",
		finalUsed, finalRSS, finalPeak, maxMem, aofEnabled, evicted, oomErrors, lastErr)
	for _, s := range errSamples {
		t.Logf("BENCH MSUB error_sample=%s", s)
	}
}
