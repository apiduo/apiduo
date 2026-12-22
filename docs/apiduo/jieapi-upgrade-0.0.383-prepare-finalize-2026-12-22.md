# 0.0.383 补丁：ClickHouse logs 事件键迁移 prepare / finalize

> 2026-12-22，基于 `95d1ae272`（0.0.382）。已随 `apiduo-v0.0.383` 发布（commit `8e88e5ce0`，
> 镜像 `ghcr.io/apiduo/apiduo:0.0.383`），**尚未部署到线上**。
> 目标：把 0.0.313 → 0.0.382/0.0.383 的 CH 全量重建从 15–25 分钟维护窗口压缩到
> 分钟级：线上服务运行期间先把旧 `logs` 拷入影子表 `logs_prepared_staging`，
> 停写窗口只做增量补齐、事件键对账与原子换表。

## 1. 代码改动

| 文件 | 内容 |
|---|---|
| `main.go` | `log-migrate` 子命令分流（APIDUO 标记块 `log-migrate-cli`，+1 block / +5 lines） |
| `log_migrate_cli.go`（新） | `new-api log-migrate <prepare\|status>`，只加载 env、开主库/CH，不启 HTTP、任务、日志写入器 |
| `model/log_final_cli.go`（新） | `InitClickHouseLogMigrationCLI`：只读打开 `SQL_DSN` 与 ClickHouse `LOG_SQL_DSN`；CLI 进程单独把 `read_timeout` 提到 4h（不改变应用/服务端设置） |
| `model/log_final_prepare.go`（新） | prepare、影子表标记、事件键覆盖校验、增量补齐、状态输出 |
| `model/log_final.go` | `upgradeClickHouseLogEngine` 接管已准备快照；TTL 策略抽成 helper 并纳入 prepared 表；预备表进入过滤/引导保护名单 |
| `model/log_final_prepare_test.go`（新） | 真实 ClickHouse 集成测试与单测（见 §4） |
| `common/log_text.zh-CN.json` | 新日志行的中文文案 |
| `.apiduo/merge-budget.txt` | 预算更新为 443 / 2196 / 24223 / 8421 |

### 1.1 prepare 阶段（线上运行，不影响接流）

1. 持 `apiduo_clickhouse_log_migration:<db>` MySQL 跨进程锁（与正式迁移同一把锁，
   避免与另一次迁移并发；进程退出自动释放）。
2. 校验 session filters、TTL 策略（`LOG_SQL_CLICKHOUSE_TTL_DAYS` 必须与原表一致或更大）、
   无 `logs_order_backup`/`logs_mergetree_backup`/官方 staging、数据库引擎为 Atomic。
3. `ensureClickHouseLogColumns`：给旧 `logs` 补常量默认值的新列（元数据操作，旧版命名列读写
   兼容；与原迁移在拷贝前做的补列完全一致），保证新旧表事件键哈希同列集可比。
   注意：这会让线上旧表多出 `coding_*`（及缺失时的 `use_time_ms`）列；即使放弃迁移也无副作用。
4. 创建影子表 `logs_prepared_staging`（新排序键、26 列、**不设 TTL**）。
5. 单条 `INSERT INTO logs_prepared_staging (...) SELECT <26 列> FROM logs SETTINGS final = 0, ...`
   全量拷贝（不读 `FINAL`，保住旧键表尚未合并的同秒事件）。
6. 在线核验：`clickHouseLogEventsMissing(prepared, logs)` 统计缺口。允许上限 50,000 条
   （拷贝/校验期间线上持续写入的尾部 + 延迟结算事件）；超过则报错，不写标记，重跑 prepare
   会删表重拷。
7. 通过后在表注释写入标记
   `apiduo-prepared:v1:<logs UUID>:<prepared_at>:<verified_at>`。
   标记绑定源表 UUID；`logs` 被重建后旧快照不会被误用。
8. 幂等：已存在带合法标记的 prepared 表时直接返回 `already complete`；无标记（中断残留）
   且结构合法时自动删表重拷；结构异常直接拒绝。

不修改 `logs` 排序键/数据、不切换流量。中断不续传：重跑 prepare 从零重拷（5M 行约 20s）。

### 1.2 finalize 阶段（维护窗口，单实例带开关启动）

沿用原约束：`LOG_SQL_CLICKHOUSE_MIGRATE=true` 且只有一个实例。

`upgradeClickHouseLogEngine` 在 `logs` 仍为旧键、不存在官方 staging、存在带合法标记的
`logs_prepared_staging` 时走**接管**分支：

1. 备份表不存在、Atomic 引擎、`ensureClickHouseLogColumns`（通常是 no-op）。
2. `RENAME TABLE logs_prepared_staging TO logs_replacing_staging`（沿用官方 staging 名，
   中途崩溃时启动保护的语义不变）。
3. 校验 staging 结构（事件键、26 列、无 TTL）、标记与源 UUID 一致。
4. 增量补齐 `created_at >= verified_at - 2h` 的行（正常写入尾部），
   然后**按事件键全量对账** `staging \ logs`：每轮取缺失键（上限 1000），
   `INSERT ... SELECT ... WHERE (排序键) IN ? LIMIT 1 BY 排序键` 修复，最多 10 轮；
   收敛到 0 才继续。迟到落库、`created_at` 早于窗口的任务结算/重放日志由这一步兜底。
5. `snapshot.requireUnchanged` + `current.requireUnchanged` + `checkLock` → `EXCHANGE TABLES`。
6. 核对交换后的 UUID/元数据 → `RENAME staging TO logs_order_backup`。
   跳过原路径的第二次全量复制（停写且对账已收敛时只会制造物理重复行）。
7. `migrateClickHouseLogDBLocked` 已有后续步骤继续生效：`verifyClickHouseLogReadiness`、
   TTL 同步到 `LOG_SQL_CLICKHOUSE_TTL_DAYS`、audit_logs 校验。
8. 清理新 `logs` 的 prepared 标记注释（best-effort）。

保留的原有路径：
- 无 prepared 表：原全量迁移路径不变（无开关仍 FATAL 并提示设置开关）。
- 官方 staging 存在但无标记：原「子集校验收敛/重建 staging」逻辑不变。
- prepared 表存在但缺标记 / UUID 不符：拒绝自动接管并提示重跑 prepare。
- 两张表同时存在：拒绝并提示人工恢复。
- EXCHANGE 后崩溃（`logs` 已新键、staging 为旧表）：原恢复路径（suspend TTL →
  reconcile 全量补齐 → 改名 backup）继续可用；测试覆盖。
- RENAME 后、EXCHANGE 前崩溃：staging 带合法标记，下次带开关启动继续走接管分支。

## 2. 使用方式

前置：新镜像（预计按 0.0.383 发布）在 core-1；`app.env` 的
`LOG_SQL_CLICKHOUSE_TTL_DAYS=180` 保持不变；线上仍是 0.0.313 主备正常接流。

### 2.1 在线准备（不占维护窗口）

```bash
# 只读查看当前状态（logs / staging / prepared / backup / TTL）
docker run --rm --network jieapi-master_new-api-network \
  --add-host host.docker.internal:host-gateway \
  --env-file /www/docker/apiduo/app.env \
  --entrypoint /new-api ghcr.io/apiduo/apiduo:0.0.383 log-migrate status

# 在线预拷贝（低峰执行；会读全表并写一份约 55 GiB 的影子表）
docker run --rm --network jieapi-master_new-api-network \
  --add-host host.docker.internal:host-gateway \
  --env-file /www/docker/apiduo/app.env \
  --entrypoint /new-api ghcr.io/apiduo/apiduo:0.0.383 log-migrate prepare
```

成功标志：输出 `prepared snapshot ready: missing=N events will be reconciled at finalize`；
`status` 里 `logs_prepared_staging` 与旧 `logs` 行数基本一致（旧表持续写入会有少量落后）、
comment 带 `apiduo-prepared:v1:<uuid>:...`。

准备窗口（按 5M 行 / 0.73 GiB 实测线性外推，生产 37.3M 行 / 54.8 GiB 且 202608 的
`content` 50 GiB 不可压缩、新排序键需要排序可能落盘外排）：**预计 5–20 分钟**，线上正常接流，
期间 CH CPU/IO 升高、磁盘额外占用约 55 GiB（core-1 余 1.4 TiB）。
若首次失败：直接重跑同一命令（残留无标记影子表会被自动删除重来）。
不建议 prepare 后拖太久再切（越久 finalize 增量越多）；临近窗口重跑：先
`DROP TABLE logs_prepared_staging` 再 prepare。

### 2.2 维护窗口 finalize（低峰，建议公告 ≤ 10 分钟，实测预期 2–5 分钟）

1. 窗口前：备份 MySQL（见既有升级流程）；确认 `app.env` 无
   `LOG_SQL_CLICKHOUSE_MIGRATE`（或为空）；确认主备 `log_spool` 已消费完；
   暂停 autoheal / 确保 compose 重启策略不会重启迁移容器并调大 start_period
   （迁移容器在 `/api/status` 就绪前可能不健康）。
2. 进维护：nginx 四域名切维护页（或接受短暂 5xx）；优雅停备槽位与主槽位
   （`docker stop -t 240`，应用自身上限 120s）。
3. `docker-compose.yml` 镜像 tag 改到 0.0.383；`app.env` 临时追加
   `LOG_SQL_CLICKHOUSE_MIGRATE=true`；只起主槽位：
   `docker-compose up -d --no-deps apiduo`。
   日志出现 `log table order upgraded from prepared snapshot; previous table kept as logs_order_backup`，
   `/api/status` 返回 0.0.383，探针 pricing/models 200、`/v1/models` 401。
4. 去掉（或置 false）`LOG_SQL_CLICKHOUSE_MIGRATE`，重启主槽位一次（fast path 秒级）。
5. 起备槽位 0.0.383（slave 只校验），确认双槽位 healthy、只有一个 master。
6. 撤维护页，核对四域名 200 / 0.0.383 与 access log 增量 5xx。

回滚：
- EXCHANGE 之前任何失败：旧 `logs` 仍在（仅多几个默认值列）、prepared/staging 保留可重试；
  可重新启动 0.0.313 接流（原版本不校验排序键）。
- EXCHANGE 之后崩溃：不要手工删表，带 `LOG_SQL_CLICKHOUSE_MIGRATE=true` 重启即走原恢复路径；
  应用层可回滚到 0.0.313（已验证旧版在新表可读，但无 FINAL 的查询在重复物理行合并前有风险）。

## 3. 预演结果（core-1 隔离环境，生产零改动）

环境：core-1 上用 0.0.382 预演遗留的 `new_api_logs_rehearsal.logs_order_backup`
（旧排序键 `(created_at, request_id)`、26 列、TTL 180、5,027,308 行 / 728 MiB）重建隔离库
`new_api_logs_prepare_rehearsal`，主库用预演 MySQL `jieapi_apiduo_rehearsal`、Redis db9，
二进制为工作区构建的 linux-amd64（`VERSION=0.0.383-rehearsal`，0.0.382 镜像挂载运行）。
生产 `jieapi-apiduo` 主备始终 `0.0.313 healthy`，核对 3002/3003 版本不变。

| 步骤 | 结果 |
|---|---|
| `log-migrate status` | 识别旧表 5,027,308 行、ready=false、TTL 180 |
| `log-migrate prepare` | **19s**（拷贝 11.6s + 一次事件键对账 3.3s + 补列/校验）；missing=0 |
| prepare 幂等 | 重复执行输出 already complete，不重建 |
| 模拟窗口写入 | 向旧表追加 2 行：1 行正常 `created_at=now`、1 行 `created_at=now-3d`（迟到结算） |
| finalize（带开关启动容器→就绪） | **10s**：delta 拷贝 2 行 0s；对账第 1 轮 3.3s 发现 1 条迟到事件 → 修复 → 第 2 轮 2.9s 收敛；EXCHANGE + RENAME + TTL 同步；日志 `log table order upgraded from prepared snapshot; previous table kept as logs_order_backup` |
| 数据守恒 | 新 `logs` FINAL = 5,027,310 = 旧 backup FINAL；2 条窗口期写入都在；TTL=180 保持；无 prepared/staging 残留；新表注释已清空 |
| 探针 | status 200（0.0.383-rehearsal）、pricing/models 200、`/v1/models` 伪 key 401 |
| 去开关重启（fast path） | **<1s** 就绪，无迁移日志 |
| 清理 | 删除预演容器、临时 env、隔离 CH 库；生产主备与磁盘不变 |

生产窗口估算：对账单轮按 5M 行 3.3s（读 14.7 GiB、热缓存）折算到 37.3M 行 /
重 `content` 极端的表数据，单轮约 30–120s，通常 2 轮；加 delta、EXCHANGE、TTL、
新版启动与 MySQL 迁移，**窗口约 2–5 分钟**（远低于原版 15–25 分钟）。实际值以
core-1 正式执行时观测为准。

## 4. 测试与验证

- 新增测试（`model/log_final_prepare_test.go`，真实 ClickHouse 26.3）：
  - 标记解析/非法值；旧 21 列表的列投影补齐与缺列拒绝；
  - 旧表（缺 5 个 coding 列、旧排序键、无 TTL）prepare → 清空/篡改标记的拒绝 →
    重跑 prepare 重建标记 → 窗口期写入（正常 + `created_at` 早于水位 + 重复事件）→
    带开关迁移接管：同秒同 request 两个不同事件都保留、迟到事件被对账补齐、
    重复事件只留一条逻辑行、backup 补列为 26、TTL 同步为 30、标记注释清理、fast path 幂等；
  - 拒绝场景：锁忙、staging 已存在、backup 已存在、logs 已就绪时 no-op、
    非法 prepared 表、staging 与 prepared 并存、标记属于其他源 UUID；
  - 崩溃恢复：RENAME 后崩溃续跑接管；EXCHANGE 后崩溃走原 reconcile 恢复并清标记。
- 命令与结果：
  - `gofmt -l`（改动文件）无输出；`go build ./...` 通过；`go vet ./model/ .` 通过。
  - `TEST_CLICKHOUSE_DSN=clickhouse://default:@127.0.0.1:19000/default go test ./model/ -count=1`
    通过（43.6s / 34.8s；其中一次全量跑出现既有 Midjourney 计时类用例超时，随后两次全量均通过）。
  - `go test . ./common/` 通过；`go run ./tools/markercheck -cost` 无超预算。
  - `log-migrate status` / `prepare` 在本地与 core-1 容器内均按预期运行。

## 5. 已知边界

- prepare 不做分片断点续传；中断重跑从零开始（只影响在线准备耗时）。
- finalize 仍保留一次全表事件键对账（必须停写后证明 `旧 logs ⊆ 新表`）；这是窗口的主要耗时。
- prepare 会给旧 `logs` 加列（常量默认值）；旧版 0.0.313 使用命名列读写不受影响。
- `LOG_SQL_CLICKHOUSE_TTL_DAYS` 必须与线上一致（生产为 180）；CLI 进程读超时设 4h 仅作用于
  prepare 工具本身，应用内 finalize 仍受 clickhouse-go 默认 300s 读超时约束（单条对账查询
  预计 30–120s，如超时会报错并保留 staging/旧表，可重试）。
- 已发布 `apiduo-v0.0.383`（镜像 `ghcr.io/apiduo/apiduo:0.0.383`，发布流水线含 Relay SQL 预算、
  任务日志筛选契约、MCP 测试、markercheck、镜像冒烟）；**尚未部署到线上**。
