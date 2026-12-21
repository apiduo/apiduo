//go:build apiduo_bench

package model

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// ClickHouse 日志库写入压测（独立 25.8 实例，仅 apiduo_bench 构建标签）：
//
//	TEST_CLICKHOUSE_DSN=clickhouse://default:@127.0.0.1:39010 \
//	  APIDUO_CHBENCH_SECONDS=30 APIDUO_CHBENCH_SINGLE_WORKERS=16 \
//	  go test -tags apiduo_bench -run TestClickHouseLogWriteBench -v -count=1 ./model
//
// 同时覆盖三条真实路径：
//   1. 任务日志 outbox 逐条同步写入（deliverTaskLog：查重 + INSERT + 写后可见性确认）
//   2. 消费日志批量原生写入（clickHouseLogInserter.Insert，与 log writer 同实现，5000 行/批）
//   3. 写入期间并发执行用户日志聚合查询
// 并采样 ClickHouse 的 MemoryTracking、logs 活跃 parts、merge 与 system.errors 计数。

type chBenchLatency struct {
	mu    sync.Mutex
	vals  []time.Duration
	limit int
}

func (l *chBenchLatency) add(d time.Duration) {
	l.mu.Lock()
	if len(l.vals) < l.limit {
		l.vals = append(l.vals, d)
	}
	l.mu.Unlock()
}

func (l *chBenchLatency) percentiles() (p50, p95, p99 time.Duration, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n = len(l.vals)
	if n == 0 {
		return 0, 0, 0, 0
	}
	sorted := append([]time.Duration(nil), l.vals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(p float64) time.Duration {
		idx := int(float64(n)*p+0.999999) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return sorted[idx]
	}
	return pick(0.5), pick(0.95), pick(0.99), n
}

type chBenchMonitor struct {
	mu              sync.Mutex
	memPeak         int64
	partsPeak       int64
	mergesPeak      int64
	queriesPeak     int64
	osRSSPeak       int64
	samples         int
	lastSampleError string
	stop            chan struct{}
	done            chan struct{}
	once            sync.Once
}

func (m *chBenchMonitor) start(conn clickhouse.Conn, database string) {
	m.stop, m.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(m.done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			m.sample(conn, database)
			select {
			case <-m.stop:
				return
			case <-tick.C:
			}
		}
	}()
}

func (m *chBenchMonitor) stopAndWait() {
	m.once.Do(func() {
		if m.stop != nil {
			close(m.stop)
			<-m.done
		}
	})
}

func (m *chBenchMonitor) sample(conn clickhouse.Conn, database string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	scalar := func(query string) int64 {
		var v int64
		if err := conn.QueryRow(ctx, query).Scan(&v); err != nil {
			m.mu.Lock()
			m.lastSampleError = err.Error()
			m.mu.Unlock()
			return 0
		}
		return v
	}
	// database 由测试内部生成（chbench_<unixnano>），已确认只含字母数字下划线。
	mem := scalar("SELECT toInt64(value) FROM system.metrics WHERE metric = 'MemoryTracking'")
	parts := scalar("SELECT toInt64(count()) FROM system.parts WHERE database = '" + database + "' AND table = 'logs' AND active")
	merges := scalar("SELECT toInt64(count()) FROM system.merges WHERE database = '" + database + "'")
	queries := scalar("SELECT toInt64(value) FROM system.metrics WHERE metric = 'Query'")
	rss := scalar("SELECT toInt64(value) FROM system.asynchronous_metrics WHERE metric = 'CGroupMemoryUsed'")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples++
	if mem > m.memPeak {
		m.memPeak = mem
	}
	if parts > m.partsPeak {
		m.partsPeak = parts
	}
	if merges > m.mergesPeak {
		m.mergesPeak = merges
	}
	if queries > m.queriesPeak {
		m.queriesPeak = queries
	}
	if rss > m.osRSSPeak {
		m.osRSSPeak = rss
	}
}

func chBenchErrText(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

func chBenchReadErrors(ctx context.Context, conn clickhouse.Conn) map[string]uint64 {
	out := make(map[string]uint64)
	rows, err := conn.Query(ctx, "SELECT name, value FROM system.errors")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var value uint64
		if err := rows.Scan(&name, &value); err == nil {
			out[name] = value
		}
	}
	return out
}

func TestClickHouseLogWriteBench(t *testing.T) {
	rawDSN := strings.TrimSpace(os.Getenv("TEST_CLICKHOUSE_DSN"))
	if rawDSN == "" {
		t.Skip("TEST_CLICKHOUSE_DSN is required")
	}
	seconds := benchEnvInt("APIDUO_CHBENCH_SECONDS", 30)
	singleWorkers := benchEnvInt("APIDUO_CHBENCH_SINGLE_WORKERS", 16)
	queryWorkers := benchEnvInt("APIDUO_CHBENCH_QUERY_WORKERS", 2)
	batchSize := benchEnvInt("APIDUO_CHBENCH_BATCH_SIZE", 5000)
	batchInterval := time.Duration(benchEnvInt("APIDUO_CHBENCH_BATCH_INTERVAL_MS", 0)) * time.Millisecond
	duration := time.Duration(seconds) * time.Second

	ctx := t.Context()
	admin, err := newClickHouseLogInserter(rawDSN)
	require.NoError(t, err)
	name := fmt.Sprintf("chbench_%d", time.Now().UnixNano())
	require.NoError(t, admin.conn.Exec(ctx, "CREATE DATABASE "+name))
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = admin.conn.Exec(dropCtx, "DROP DATABASE IF EXISTS "+name)
		_ = admin.Close()
	})
	target, err := url.Parse(rawDSN)
	require.NoError(t, err)
	target.Path = "/" + name
	targetDSN := target.String()

	// 日志库 GORM 连接（与生产 chooseDB 相同的驱动）。
	previousLogDB, previousType := LOG_DB, common.LogDatabaseType()
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousType)
		initCol()
	})
	require.NoError(t, os.Setenv("LOG_SQL_DSN", targetDSN))
	t.Cleanup(func() { _ = os.Unsetenv("LOG_SQL_DSN") })
	t.Setenv("LOG_SQL_CLICKHOUSE_TTL_DAYS", "360")
	logDB, typ, err := chooseDB("LOG_SQL_DSN", true)
	require.NoError(t, err)
	require.Equal(t, common.DatabaseTypeClickHouse, typ)
	sqlDB, err := logDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	common.SetLogDatabaseType(typ)
	initCol()
	LOG_DB = logDB
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, migrateClickHouseLogDB())

	var engine, version string
	require.NoError(t, logDB.Raw("SELECT engine FROM system.tables WHERE database=currentDatabase() AND name='logs'").Scan(&engine).Error)
	require.Equal(t, "ReplacingMergeTree", engine)
	require.NoError(t, admin.conn.QueryRow(ctx, "SELECT version()").Scan(&version))
	var tableDDL string
	require.NoError(t, logDB.Raw("SHOW CREATE TABLE logs").Scan(&tableDDL).Error)
	t.Logf("BENCH CH server=%s engine=%s hasTTL360=%t", version, engine, strings.Contains(tableDDL, "360"))

	baselineErrors := chBenchReadErrors(ctx, admin.conn)
	monitor := &chBenchMonitor{}
	monitor.start(admin.conn, name)
	defer monitor.stopAndWait()

	// 预热：确认连接与写入可用。
	warm := &Log{UserId: 990001, Username: "bench", Type: LogTypeConsume, CreatedAt: time.Now().Unix(), Content: "warmup", ModelName: "bench-model", Quota: 1, RequestId: "chbench-warmup"}
	require.NoError(t, logDB.Create(warm).Error)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// ---- 批量写入（消费日志 log writer 的原生批插入路径） ----
	var batchRows, batchBatches, batchErrs atomic.Int64
	batchLat := &chBenchLatency{limit: 20000}
	batchDone := make(chan struct{})
	go func() {
		defer close(batchDone)
		inserter, err := newClickHouseLogInserter(targetDSN)
		if err != nil {
			t.Logf("BENCH CH batch inserter error: %v", err)
			return
		}
		defer inserter.Close()
		now := time.Now().Unix()
		for seq := int64(0); runCtx.Err() == nil; seq++ {
			rows := make([]*Log, batchSize)
			for i := range rows {
				rows[i] = &Log{
					UserId:           6000 + int(seq+int64(i))%16,
					Username:         "batch-user",
					Type:             LogTypeConsume,
					CreatedAt:        now - (seq*int64(batchSize)+int64(i))%3300,
					Content:          "batch consumption log",
					ModelName:        "claude-sonnet-4-5",
					TokenName:        "bench-key",
					Group:            "default",
					Quota:            10,
					PromptTokens:     100,
					CompletionTokens: 50,
					RequestId:        fmt.Sprintf("chbench-batch-%d-%06d", seq, i),
					Other:            `{"bench":"batch"}`,
				}
			}
			begin := time.Now()
			err := inserter.Insert(runCtx, rows)
			batchLat.add(time.Since(begin))
			if err != nil {
				if runCtx.Err() != nil {
					return
				}
				batchErrs.Add(1)
				t.Logf("BENCH CH batch insert error after batches=%d: %v", batchBatches.Load(), err)
				return
			}
			batchBatches.Add(1)
			batchRows.Add(int64(len(rows)))
			if batchInterval > 0 {
				select {
				case <-runCtx.Done():
					return
				case <-time.After(batchInterval):
				}
			}
		}
	}()

	// ---- 单条同步写入（任务日志 outbox 的真实路径 deliverTaskLog） ----
	var singleOK, singleErr atomic.Int64
	singleLat := &chBenchLatency{limit: 60000}
	var singleErrLogs sync.Map
	var singleSeq atomic.Int64
	var singleWG sync.WaitGroup
	for w := 0; w < singleWorkers; w++ {
		singleWG.Add(1)
		go func(wid int) {
			defer singleWG.Done()
			now := time.Now().Unix()
			for runCtx.Err() == nil {
				seq := singleSeq.Add(1)
				key := fmt.Sprintf("chbench-single-%d-%06d", wid, seq)
				entry := &Log{
					UserId:    7000 + int(seq)%16,
					Username:  "outbox-user",
					Type:      LogTypeConsume,
					CreatedAt: now - int64(seq%120),
					Content:   "task consumption log",
					ModelName: "gpt-5-codex",
					TokenName: "bench-token",
					Group:     "coding",
					Quota:     25,
					RequestId: key,
					Other:     `{"task_sync":true}`,
				}
				begin := time.Now()
				err := deliverTaskLog(logDB.WithContext(runCtx), entry, key)
				singleLat.add(time.Since(begin))
				if err != nil {
					if runCtx.Err() != nil {
						return
					}
					singleErr.Add(1)
					if _, loaded := singleErrLogs.LoadOrStore(chBenchErrText(err.Error()), struct{}{}); !loaded {
						t.Logf("BENCH CH single write error: %v", err)
					}
					continue
				}
				singleOK.Add(1)
			}
		}(w)
	}

	// ---- 并发查询（按用户与时间聚合） ----
	var queryOK, queryErr atomic.Int64
	queryLat := &chBenchLatency{limit: 20000}
	var queryWG sync.WaitGroup
	for q := 0; q < queryWorkers; q++ {
		queryWG.Add(1)
		go func(qid int) {
			defer queryWG.Done()
			for runCtx.Err() == nil {
				userID := 6000 + (qid*7)%16
				since := time.Now().Unix() - 3600
				begin := time.Now()
				var row struct {
					Cnt   int64
					Quota int64
				}
				err := logDB.WithContext(runCtx).Raw("SELECT count() AS cnt, COALESCE(sum(quota), 0) AS quota FROM logs WHERE user_id = ? AND created_at >= ?", userID, since).Scan(&row).Error
				queryLat.add(time.Since(begin))
				if err != nil {
					if runCtx.Err() != nil {
						return
					}
					queryErr.Add(1)
					t.Logf("BENCH CH query error: %v", err)
					continue
				}
				queryOK.Add(1)
			}
		}(q)
	}

	time.Sleep(duration)
	cancel()
	<-batchDone
	singleWG.Wait()
	queryWG.Wait()
	monitor.stopAndWait()
	elapsed := duration.Seconds()

	finalErrors := chBenchReadErrors(context.Background(), admin.conn)
	deltaErrors := make(map[string]uint64)
	for name, value := range finalErrors {
		if base := baselineErrors[name]; value > base {
			deltaErrors[name] = value - base
		}
	}
	var liveParts, tableRows, tableBytes int64
	_ = admin.conn.QueryRow(context.Background(), "SELECT toInt64(count()), toInt64(COALESCE(sum(rows),0)), toInt64(COALESCE(sum(bytes_on_disk),0)) FROM system.parts WHERE database = '"+name+"' AND table = 'logs' AND active").Scan(&liveParts, &tableRows, &tableBytes)
	var errTexts []string
	singleErrLogs.Range(func(k, _ any) bool {
		errTexts = append(errTexts, fmt.Sprint(k))
		return true
	})

	memPeak, partsPeak, mergesPeak, queriesPeak, rssPeak, samples, sampleErr := func() (int64, int64, int64, int64, int64, int, string) {
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		return monitor.memPeak, monitor.partsPeak, monitor.mergesPeak, monitor.queriesPeak, monitor.osRSSPeak, monitor.samples, monitor.lastSampleError
	}()
	p50, p95, p99, n := singleLat.percentiles()
	bp50, bp95, bp99, bn := batchLat.percentiles()
	qp50, qp95, qp99, qn := queryLat.percentiles()

	t.Logf("BENCH CH RESULT duration=%ds single_workers=%d query_workers=%d batch_size=%d", seconds, singleWorkers, queryWorkers, batchSize)
	t.Logf("BENCH CH RESULT single_ok=%d single_err=%d single_tps=%.1f p50=%s p95=%s p99=%s samples=%d",
		singleOK.Load(), singleErr.Load(), float64(singleOK.Load())/elapsed, p50, p95, p99, n)
	t.Logf("BENCH CH RESULT batch_batches=%d batch_rows=%d batch_err=%d batch_tps=%.1f batch_p50=%s batch_p95=%s batch_p99=%s samples=%d",
		batchBatches.Load(), batchRows.Load(), batchErrs.Load(), float64(batchRows.Load())/elapsed, bp50, bp95, bp99, bn)
	t.Logf("BENCH CH RESULT query_ok=%d query_err=%d query_qps=%.1f p50=%s p95=%s p99=%s samples=%d",
		queryOK.Load(), queryErr.Load(), float64(queryOK.Load())/elapsed, qp50, qp95, qp99, qn)
	t.Logf("BENCH CH RESULT mem_tracking_peak=%d os_rss_peak=%d parts_active_peak=%d merges_peak=%d queries_peak=%d samples=%d sample_err=%s",
		memPeak, rssPeak, partsPeak, mergesPeak, queriesPeak, samples, sampleErr)
	t.Logf("BENCH CH RESULT table_active_parts_live=%d table_rows=%d table_bytes=%d", liveParts, tableRows, tableBytes)
	for name, value := range deltaErrors {
		t.Logf("BENCH CH RESULT system_error=%s delta=%d", name, value)
	}
	for _, s := range errTexts {
		t.Logf("BENCH CH error_sample=%s", s)
	}
}
