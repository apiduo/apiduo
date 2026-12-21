# Token Plan / Gate 千订阅容量与 ClickHouse 压测（2026-12-21）

测试目标：补齐复核遗留的「1,000 订阅整库恢复」「ClickHouse 高并发写入」两项验收，并把生产 Redis 调至 512 MiB 模板。全部压测在隔离容器执行（独立库，结束即删），未使用生产库造数。

## 一、生产 Redis 调整

| 项 | 调整前 | 调整后 |
|---|---|---|
| 容器内存限制 | 256 MiB | 768 MiB |
| `maxmemory` | 192 MiB | 512 MiB |
| 策略 | `noeviction` | `noeviction`（不变） |
| AOF | 开启 | 开启（不变） |

- 线上文件：`/opt/apiduo-cn/docker-compose.apiduo-cn.yml`（仅改 `mem_limit` 与 `--maxmemory` 两处，`docker compose config -q` 通过）。
- 变更前备份：`/www/backup/apiduo-cn/redis-pre-512mb-20261221-095456/`（compose 原件 + Redis 数据目录 31 MiB）。
- 执行：`docker compose -f docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn-redis`，容器 `healthy`，29 个 key 从持久化恢复，应用 `/api/status success=true`（0.0.363）。
- 同步新版 `/opt/apiduo-cn/preflight.sh`（备份 `preflight.sh.bak-20261221`）并运行：**OK=21 WARN=0 FAIL=0**。第 11 节：`used_memory=1843136 maxmemory=536870912 policy=noeviction 使用率 0%`。

## 二、千订阅容量压测

### 环境与方法

- 代码：`model/apiduo_coding_plan_gate_multisub_bench_test.go`（`-tags apiduo_bench`，`TestCodingPlanGateMultiSubBench`）。
- 隔离容器：MySQL 8.2（1 GiB 限额，关闭 performance_schema 与 binlog）；Redis 8.12.2（768 MiB 限额、512 MiB `maxmemory`、AOF 开启、`noeviction`）。
- 规模：**1,000 订阅 × 1,440 个分钟桶**（均匀分布在长窗内），共 **1,440,000 行**已结算 reservation；7d（604,800 s）与 366d（31,622,400 s）两个场景各一套独立环境，并行执行。
- 恢复口径与生产一致：`FlushDB` 模拟整库丢失 → `EnsureCodingPlanGateRecoveryState` 引导 → `RecoverCodingPlanGateSubscriptions` **每 30 秒 20 订阅**，共 50 轮；恢复期间 4 个 worker 每 100 ms 持续执行 `PreConsume` + `Refund`（覆盖已恢复/未恢复订阅）。
- 在恢复进度到 60% 时并发触发一次 `BGREWRITEAOF`；每 500 ms 采样 Redis `INFO`，每 15 s 采样 `docker stats`。

### 结果

| 指标 | 7d | 366d |
|---|---:|---:|
| 订阅 / 每订阅桶 / 总行 | 1,000 / 1,440 / 1,440,000 | 1,000 / 1,440 / 1,440,000 |
| 引导（标恢复 + 发布 ready） | 362 ms（3 页） | 333 ms（3 页） |
| 恢复总耗时（50 轮 × 30 s） | **24m 31s** | **24m 31s** |
| 单轮 20 订阅重建耗时 | 0.76–1.03 s | 1.16–1.58 s |
| 首个成功准入 | 26.5 s | 26.5 s |
| 准入成功 / 503 / 其他 | 24,054 / 25,900 / 5 | 24,070 / 25,915 / 5 |
| 成功准入 p50 / p95 / p99 | 16.56 / 21.98 / 25.92 ms | 16.39 / 22.08 / 26.55 ms |
| 503 响应 p50 / p95 / p99 | 4.40 / 9.29 / 11.48 ms | 4.31 / 9.32 / 11.49 ms |
| Redis `used_memory` 峰值 | **106.2 MiB** | **96.9 MiB** |
| Redis 进程 RSS 峰值 | 115.0 MiB | 105.5 MiB |
| `evicted_keys` / OOM 错误 | 0 / 0 | 0 / 0 |
| AOF 重写（恢复中途） | 205 ms，`ok`，22.3 MB | 204 ms，`ok`，21.9 MB |
| 容器内存峰值（Redis / MySQL） | 106 / 439 MiB | 97 / 429 MiB |
| 容器 CPU 峰值（Redis / MySQL） | 11% / 75% | 13% / 91% |

「其他」为 5 次 MySQL 1213 死锁（并发预扣写 `subscription_pre_consume_records` 的固有竞争，0.01%）。

### 结论

1. **512 MiB Redis 容量充裕**：千订阅 × 1,440 桶仅占约 100 MiB（20%）。按实测桶均成本推算：约 4,700 个 1,440 桶订阅；7d 满桶（10,080 桶/订阅，约 1.88 MB/订阅）约 270 个订阅；366d 满桶（527,040 桶/订阅，约 42 MB/订阅）约 12 个订阅。销售约束应按每订阅窗口桶数核算，而非只数订阅数。
2. **恢复时间下界由调度决定**：1,000 订阅 ≈ ⌈1000/20⌉ × 30 s = 25 分钟；实际纯重建总耗时仅约 45–70 s（7d/366d）。默认的 `20 订阅 / 30 s` 是为数据库负载与 hold 留的保守值，若要缩短恢复窗口可单独评估提高批量或缩短周期。
3. **恢复期间未恢复订阅按设计快速 503**（p50 4.4 ms），已恢复订阅正常准入；总成功率 48% 是恢复持续 24.5 分钟时的预期比例，不是故障。恢复期间 4 并发准入下成功延迟 p99 未超过 27 ms。
4. AOF 重写与恢复叠加无失败、无淘汰、无 OOM；Redis/MySQL 资源占用均远低于容器上限。
5. 引导阶段锁 1,000 个订阅并发布新 ready 仅 0.33–0.36 s，期间所有准入 fail-closed。

## 三、ClickHouse 日志写入压测

### 环境与方法

- 代码：`model/apiduo_ch_log_bench_test.go`（`-tags apiduo_bench`，`TestClickHouseLogWriteBench`）。
- 隔离容器：ClickHouse 25.8.33.6，`--memory=6g`，`max_server_memory_usage=5 GiB`、单查询 `max_memory_usage=4 GiB`、`max_concurrent_queries=200`、`background_pool_size=16`、`async_insert=0`（与生产一致）；`logs` 表经真实迁移为 `ReplacingMergeTree`、TTL 360 天、`ORDER BY (created_at, request_id)`。
- 同时跑三条真实路径：
  1. 任务日志 outbox 逐条同步写：`deliverTaskLog`（查重 SELECT + INSERT + 写后可见性 COUNT）。
  2. 消费日志批量原生写：`clickHouseLogInserter.Insert`（与 log writer 相同实现），5,000 行/批。
  3. 并发日志聚合查询：`count() + sum(quota) WHERE user_id = ? AND created_at >= ?`。
- 后台每秒采样 `MemoryTracking`、`logs` 活跃 parts、`system.merges`、`Query` 并发与 `system.errors`。

### 结果

| 指标 | 场景 1（贴近生产） | 场景 2（3 倍并发） |
|---|---:|---:|
| 单条 outbox 并发 / 查询并发 / 批量节奏 | 16 / 2 / 5,000 行每 2 s | 48 / 4 / 5,000 行每 1 s |
| 持续时长 | 30 s | 20 s |
| 单条写入成功 / 错误 / 吞吐 | 12,221 / 0 / **407 条/s** | 7,158 / 0 / **358 条/s** |
| 单条延迟 p50 / p95 / p99 | 33.4 / 63.6 / 94.9 ms | 105.5 / 269.0 / 606.4 ms |
| 批量写入行数 / 速率 / 错误 | 70,000 / **2,333 行/s** / 0 | 90,000 / **4,500 行/s** / 0 |
| 批量单批延迟 p50 / p95 | 24.8 ms / 1.62 s | 32.2 ms / 873 ms |
| 聚合查询次数 / 速率 / 错误 | 2,966 / 99 次/s / 0 | 1,168 / 58 次/s / 0 |
| 查询延迟 p50 / p95 / p99 | 16.6 / 37.4 / 60.2 ms | 49.4 / 163.1 / 286.7 ms |
| 内存 `MemoryTracking` 峰值 | 1.31 GiB | 1.75 GiB |
| 容器内存峰值（cgroup） | 1.93 GiB | 1.93 GiB |
| `logs` 活跃 parts 峰值 | 14 | 37 |
| 后台 merge 峰值 / 并发查询峰值 | 3 / 19 | 3 / 53 |
| CPU 峰值 | 335% | 328% |
| `TOO_MANY_PARTS` / 内存超限 / 写入错误 | 0 / 0 / 0 | 0 / 0 / 0 |

`system.errors` 仅出现压测收尾取消与采样超时导致的 `QUERY_WAS_CANCELLED_BY_CLIENT`（5 / 27）与 `NETWORK_ERROR`（场景 2 为 9），业务与查询调用方计数均为 0 错误；`ABORTED`（场景 1 为 1）来自采样查询 3 秒超时。

### 结论

1. **逐条同步插入是 ClickHouse 路径的主要瓶颈**：16 并发已到约 400 条/s；把并发提高 3 倍到 48，吞吐不升反降至 358 条/s，p99 从 95 ms 涨到 606 ms，同时把并发查询 p99 从 60 ms 推到 287 ms。该路径每次操作含 3 次往返，且 `async_insert=0` 下每条 INSERT 独立成 part 提交。
2. **批量原生写入能力充足**：5,000 行/批在 2.3k–4.5k 行/s 下零错误；当前 `LOG_WRITER_BATCH_SIZE=5000` 的消费日志路径有充足余量。
3. **5 GiB 服务上限内两场景均未接近内存红线**：峰值 cgroup 1.93 GiB、MemoryTracking 1.75 GiB，parts 峰值仅 37（阈值 1000 延迟 / 3000 拒绝），后台 merge 跟得上。
4. **生产运维提示**：采样时生产 `apiduo-cn-clickhouse` 的 `MergesMutationsMemoryTracking` 约 4.2 GiB、`MemoryTracking` 约 4.85 GiB（业务 `logs` 仅 1,757 行，系统表 `text_log` 389 万行、`MergeParts` 91），已接近 5 GiB `max_server_memory_usage`。写入高峰叠加后台 merge 时存在触发 `Code: 241` 拒查询的风险，建议清理/缩短系统日志保留、限制后台合并或为 CH 扩容，并在发版前复核。本次压测不复现该存量问题。
5. 若未来 Token Plan 任务日志峰值接近或超过 400 条/s，应将任务日志 outbox 的逐条投递改为批量，或评估 ClickHouse `async_insert`；当前 5 秒 100 条的后台 worker 与请求内即时投递（1 秒预算）在场景 1 的 p99 95 ms 下仍有充足余量。

## 四、复现命令

```bash
# 千订阅（独立 MySQL 8.2 + Redis 8，含 AOF；每场景约 26 分钟）
TEST_MYSQL_DSN='root@tcp(127.0.0.1:33397)/msub7?charset=utf8mb4&parseTime=true' \
TEST_REDIS_ADDR='127.0.0.1:36397' \
APIDUO_MSUB_SCENARIO=7d APIDUO_MSUB_COUNT=1000 APIDUO_MSUB_BUCKETS=1440 \
APIDUO_MSUB_TICK_SECONDS=30 APIDUO_MSUB_WORKERS=4 APIDUO_MSUB_WORKER_DELAY_MS=100 \
go test -v -tags apiduo_bench -timeout 75m -count=1 -run '^TestCodingPlanGateMultiSubBench$' ./model

# ClickHouse 混合写入（独立 25.8 容器：6g 限额、5G 服务上限、4G 单查询、async_insert=0）
TEST_CLICKHOUSE_DSN='clickhouse://default:@127.0.0.1:39010/default' \
APIDUO_CHBENCH_SECONDS=30 APIDUO_CHBENCH_SINGLE_WORKERS=16 APIDUO_CHBENCH_QUERY_WORKERS=2 \
APIDUO_CHBENCH_BATCH_SIZE=5000 APIDUO_CHBENCH_BATCH_INTERVAL_MS=2000 \
go test -tags apiduo_bench -count=1 -run '^TestClickHouseLogWriteBench$' -v ./model
```

## 五、边界与未做

- 千订阅场景为每订阅 1,440 个活跃分钟桶；7d/366d 两个窗口的「满桶」上限已按此前 604,800 行与 527,040 行基准成本换算，未再跑 1,000 × 满桶的 Redis 内存极限（512 MiB 明显不足，已给出换算上限）。
- 未覆盖多副本 leader 接管叠加恢复、真实进程强杀与服务重启（已由既有矩阵测试与本地 E2E 覆盖行为）。
- 压测使用本地 Docker 单机（4 vCPU / 8 GiB VM），绝对延迟受本机资源限制；结论取相对关系与容量量级。
- 生产应用版本仍为 0.0.363；本次只调整线上 Redis 与预检脚本，未发布本地新提交。
