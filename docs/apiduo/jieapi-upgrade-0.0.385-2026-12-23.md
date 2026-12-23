# 0.0.384 → 0.0.385（日志列表/统计/导出计数 Code 241 回归修复 + SHUTDOWN_TIMEOUT_SECONDS=300）上线记录

> 2026-12-23 09:29–09:43 CST。
> 0.0.385 = 0.0.384 + `fix: 修复 ClickHouse 日志查询跨月归并超限并加强分页及分区校验`（`e18a58598`）
> + 早前本地对齐 `9f5bc3cb8`、停用 refresh.sh `e4a0a68c0`。release run 51219487416，tag `apiduo-v0.0.385`，
> 镜像 digest `sha256:4005606658ebdbdce48fa470ba2952d8a1c5abf198834da7ec807bed0e17493a`，ID `cd70f262a818`（三站一致）。

## 0. 背景

0.0.383 事件键 `FINAL` 排序上线后，`/api/log/token` 于 0.0.384 修复；夜间生产观测到同一原因导致
`/api/log/self`（`GetUserLogs` 的 `count(*) … FINAL`）对 user 6139（空用户，`probe749x`）报 56 次
ClickHouse Code 241（HTTP 200 但 `success:false`「Failed to query logs」）。独立审查确认
`GetAllLogs` / `GetUserLogs` / `SumLogStats` / `CountLogsForExport` 同样叠加 `FINAL`，存在同类风险。

## 1. 修复方案（codex deep 实现 + 三轮独立对抗审查）

- `model/log_final.go`：
  - `logSearchSettings()`：`final=0`、`enable_shared_storage_snapshot_in_query=1`、`max_final_threads=1`、
    `max_block_size=1024`、`do_not_merge_across_partitions_select_final=1`、
    `optimize_move_to_prewhere_if_final=0`、`use_query_condition_cache=0`、`max_bytes_before_external_sort=48MB`。
  - `planClickHouseLogWindows`：① 业务条件物理窄列判空（`SELECT count() FROM (SELECT 1 … LIMIT 4097)`）→ 0 直接返回空；
    ≤4096 候选加排序键前缀 `PREWHERE (created_at, request_id) IN`；② 仅带时间条件的月份探测（覆盖范围内全部实际月份，
    含无命中月份），`stride` 合并到 ≤24 段，首尾区间开放；`matched` 外层保留显式 `FINAL` + 原过滤 + 三段排序。
  - `clickHouseLogWindows.aggregate`：`WITH matched AS (…) SELECT ifNull((SELECT count()/sum(quota) FROM matched WHERE 段),0)+…`
    标量子查询共享快照逐段精确聚合。
  - `clickHouseLogPage`：各段精确计数 `arrayCumSum` 定位目标区间与段内 `local_offset`；仅排序键 + `_part/_part_offset`
    物理位置取 `LIMIT/OFFSET`；按位置 `PREWHERE` 回读本页宽列并 `page_present` 标记校验完整性；空页由
    `RIGHT JOIN (SELECT 1) anchor` 带回 `exact_total`。
  - 分区键常量 `toYYYYMM(toDateTime(created_at))`，`clickHouseLogTable.ready()` 增加 `PartitionKey` 校验，已有事件键但
    分区键不标准的 `logs` 启动/迁移均拒绝（防 `do_not_merge_across_partitions_select_final` 拆散同键版本）。
- `model/log.go`：`GetAllLogs`、`GetUserLogs` 接入 `clickHouseLogPage`，`CountLogsForExport` 接入分段聚合
  （保留 800MB/20s 预算与 `max_bytes_before_external_group_by` 溢写）。非 ClickHouse 分支保持原 SQL 行为。
- `model/apiduo_log_stats.go`：`SumLogStats` 的 quota 聚合接入分段；RPM/TPM 原逻辑不变（限最近 60s）。
- `model/apiduo_task_billing_log_clickhouse_test.go`：测试 DSN 隔离校验升级为 `clickhouse.ParseDSN` 最终地址检查：
  拒绝 `hosts`/`alt_hosts`、多地址、非回环地址、显式 `http_proxy`。
- 保留 0.0.384 `recentTokenLogs`（`/api/log/token`）实现不回退。
- 测试：`TestClickHouseLogSearch`（14 子用例）、`TestClickHouseLogSearchSparseMonths`（5 个月背景、目标仅命中 1 月
  >4096 行，断言分段 5/3/3/3 与逐行/逐值一致）、`TestClickHouseLogSearchAnchor`（id=0、空页、回读缺失报
  `incomplete ClickHouse log page`）、`TestClickHouseLogSearchPartitionMismatch`、`model/log_search_handler_test.go`
  （Gin handler：fast_count、时间范围、用户隔离、百万偏移）；`.apiduo/merge-budget.txt` 追加实测预算
  （443 files / 2197 blocks / 24248 added / 8435 deleted）。

### 实测（codex deep，宿主机 clickhouse-local / 本地 CH）

- 37.3M 行、12 月、96 part、目标用户仅单月 6,220 行：旧计划 241（would use 491.60 MiB）；新计划业务探测 82 ms /
  770 KiB、月份探测 257 ms、Count 4.75 s / 80.3 MiB、quota 4.63 s / 71 MiB、分页 4.88 s / 87.6 MiB，RowBinary `cmp=0`。
- 30 月、120 part、`stride=2` → 15 段：分页 4.49 s / 101.3 MiB，与 30 月小表旧 FINAL 逐字节一致。
- 独立复核（本机）：`gofmt`/`git diff --check`/`go build ./...`/`go vet ./model/ .`/`markercheck`（0 欠账）通过；
  `go test ./model/`（31.1 s）、`controller -run Log`（5.3 s）通过；本地 26.7.3.19（39000 与 9000 两实例）全量相关用例通过；
  临时 25.8 容器相关用例通过（exit 0，残留隔离库 0）。
- 生产只读（core-1）：user 6139 探测 84 ms 返回空；user 3507 新 quota 聚合 98746 = 旧 SQL，分页前 10 行与旧 SQL 逐行一致、
  `exact_total=235` = 旧 count；三站 `system.tables` 的 `logs.partition_key` 均为 `toYYYYMM(toDateTime(created_at))`。

## 2. 上线

| 站点 | 时刻 | 方式与结果 |
|---|---|---|
| apiduo.cn（ai-prod） | 09:37 | `deploy-apiduo-cn.sh 0.0.385`；`apiduo-cn healthy`，双域名 200 / 0.0.385 |
| jieapi.com（core-1） | 09:38:33–09:40:53 | rolling.sh（`STOP_TIMEOUT=330`，app.env 加 `SHUTDOWN_TIMEOUT_SECONDS=300`，备份 `app.env.bak-0.0.385-20261223-093829` 与 `rolling-20261223-093833` 415MB）。备槽→主槽均 0.0.385 healthy；主备容器内 `SHUTDOWN_TIMEOUT_SECONDS=300`。窗口 09:39:30–09:41:30 共 315 请求：274×200、12×301、15×400、401×3、405×1、202×1；`502×3`、`503×5` 全部为应用渠道错误透传（GIN 记录确认），`524×1` 长请求；无 nginx 级 502、无 241、无 panic |
| jieapi.cn（core-4） | 09:41:10–09:42:50 | 备份 `385-20261223-094104`；先起旧版 0.0.384 备槽接流、切 nginx 3000→3002 等旧 worker 37 s 清零；`docker stop -t 330` 主槽（0 s 退出）；`--pull never` 重建 0.0.385（2 s 就绪）；回切 3000 等旧 worker 30 s 自然退出（未需强杀）；备槽升 0.0.385 后停回。窗口 jieapi.cn 55 请求 0 5xx；chatfire 267 请求 0 5xx（6×410 关停页） |

- 升级后验证：全站九域名 200 / 0.0.385（chatfire 410）；core-1 主备 `healthy`、`restarts=0`，core-4 主槽 0.0.385 运行、
  备槽 `Exited (0)`，apiduo-cn `healthy`。
- core-1 升级后至 09:43：`/api/log/self`、`/api/log/stat`、`/api/log/` 返回 5–112 ms，应用日志 0 条 241/panic，
  CH 应用客户端 226 次查询 0 异常。core-4 升级后应用 0 条 241，CH 241 0。

## 3. 经验与遗留

1. 本轮在 core-4 未出现 0.0.384 时的 502：回切后等旧 worker 自然清零（30 s）再动备槽；`refresh.sh` cron 已停用，
   nju 镜像源秒拉且 digest 与官方一致。
2. 镜像 `0.0.385` 三站 ID 均为 `cd70f262a818`。
3. 保留观察：宽范围精确查询约 4–5 s；超过 24 个月按 `stride` 合并段；自定义非标准分区键的日志库将被启动拒绝（严格校验）。
4. 遗留未做：CH `logs_order_backup` 未清；Langfuse `retention_days` 未设；其它 `shortLogRead` 点本轮已全部覆盖；
   本地 `local-postgres-1` users 表被 codex 首轮误改未撤销（仅本地）。
5. 本地环境：`apiduo-local-clickhouse` 与 `local-clickhouse-1` 已对齐线上 26.7.3.19（`9f5bc3cb8`）；core-4 `refresh.sh`
   定时任务已停用（`e4a0a68c0`），docker 容器 json 日志不再自动 truncate。
