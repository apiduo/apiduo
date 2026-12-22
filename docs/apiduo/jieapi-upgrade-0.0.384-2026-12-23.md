# 0.0.383 → 0.0.384（`/api/log/token` ClickHouse Code 241 回归修复）上线记录

> 2026-12-23 01:21–02:10 CST。
> 0.0.384 = 0.0.383 + `fix(logs): 限制 ClickHouse 令牌日志候选范围并保留 FINAL 去重语义`（`2aa7f2e11`）。
> 发布流水线 `release` run 51125455029，tag `apiduo-v0.0.384`，镜像 `ghcr.io/apiduo/apiduo:0.0.384`
> digest `sha256:ad4e72f40cd99c8821b8d47acd7f10d179b34639903c733119b0501cbcd929fd`，本地 ID `884baf18e23e`（三站一致）。

## 0. 背景（0.0.383 引入的回归）

- 0.0.383 起 `GetLogByTokenId` 的 SQL 为 `SELECT * FROM logs AS logs FINAL WHERE token_id = ?
  ORDER BY created_at desc, request_id desc, cityHash64(…事件字段…) desc LIMIT 1000`。
- 该形态在应用 `shortLogRead` 的 `max_memory_usage=512000000` 预算下稳定报 ClickHouse Code 241
  （`Query memory limit exceeded … maximum: 488.28 MiB`）；接口 HTTP 仍返回 200，响应体 `success:false`，
  访问日志与常规 5xx 监控看不到。jieapi.com 升级后 23:54–00:31 共 21 次调用 21 次失败（19 个 token，单一客户端 `74.0.48.94`）。
- jieapi.cn 同代码，升级后无该接口调用（0 次 / 0 条 241）。
- CH 服务端内存未收紧：`max_memory_usage=48 GiB`、`max_server_memory_usage=112 GiB`、容器 128 GiB；
  488 MiB 是应用给用户侧短查询的预算。
- 升级前（无 FINAL、无事件哈希排序）同接口 ~28 次/小时、68–116 ms、179–268 MB，正常。

## 1. 修复方案（codex deep 实现 + 两轮独立对抗审查）

`model/log_final.go::recentTokenLogs`（`model/log.go::GetLogByTokenId` 调用）：

1. 探测：`SELECT created_at, request_id FROM logs WHERE token_id = ? ORDER BY created_at DESC, request_id DESC
   LIMIT 1 BY created_at, request_id LIMIT 1 OFFSET ?`（`OFFSET limit-1`，排序与去重键前缀完整匹配，走有序读取）。
2. 首次明细：外层保留显式 `FINAL`、`WHERE token_id = ?`、三段降序与 `LIMIT`；`PREWHERE (created_at, request_id) IN
   (SELECT created_at, request_id … 同排序 LIMIT 1 BY … LIMIT ?)` 且展开下界 `created_at >= ? AND (created_at > ? OR
   request_id >= ?)`。候选集至多 `limit` 个不同 `(created_at, request_id)`，同键物理版本整组进入 `FINAL`。
3. 首次明细不足 `limit`：用同一条有界 SQL 重新探测+读取一次（防删除/碰撞/并发）；仍不足才按完整候选集
   `PREWHERE (created_at, request_id) IN (SELECT created_at, request_id FROM logs WHERE token_id = ?)` 兜底。
   任何阶段不满页都不返回部分结果，不拼接两个快照。
4. 查询设置：`final=0`（仅外层 SQL 显式 FINAL）、`enable_shared_storage_snapshot_in_query=1`（子查询与外层同快照）、
   `max_final_threads=1`、`optimize_read_in_order=1`；`max_memory_usage=512000000`、`max_execution_time=10`、
   `max_threads=2`、各 overflow=throw 不变。非 ClickHouse 库路径不变（`id desc`）。
5. `limit == 0` 提前返回空。

未采纳「用 `LIMIT 1 BY` 直接替代 FINAL」：本地复现同排序键、非哈希字段（`username`）不同的重放记录时，`FINAL`
返回最新版本（`w2/w3`），`LIMIT 1 BY` 返回 `w1/w2`，无法证明等价。

### 验证（本地 + 生产只读）

- 本地真实 CH 25.8 / 26.3：`TestGetLogByTokenIdClickHouse`、`...Retry`、`TestLogQueryTableForORMClickHouse`、`TestGetLogByTokenIdSQL`
  全部通过；`gofmt`/`git diff --check`/`go build ./...`/`go vet ./model/ .`/`markercheck`（0 欠账）/
  `go test ./model/ -count=1`（25.6s）/`go test ./controller/ -run Log -count=1`（5.3s）通过。
- 合成 37.3M 行 / 136 part（clickhouse-local）：原 SQL 报 241；新 SQL 集中样本 25.8 91 ms / 26.3 142 ms（峰值 28.65 / 41.19 MiB），
  全年分散 25.8 728 ms / 26.3 1,138 ms（峰值 158.64 / 292.87 MiB）；热点秒与目标 token 单秒 157 万行两种分布，
  上一版按秒候选均 241，新方案 25.8 286/117 ms、26.3 418/175 ms；RowBinary 多组对照 `cmp` 全 0。
- 生产 core-1 只读（26.7.3，512 MB / 10 s，同一 SQL）：

| token | 探测耗时 / 内存 | 明细耗时 / 内存（read_rows） | 结果 |
|---|---|---|---|
| 5341 | 23 ms / 4.4 MB | 176 ms / 55.6 MB（3.85M） | 1000 行，校验和与旧 FINAL 完全一致 |
| 5342 | 38 ms / 5.3 MB | 265 ms / 128.4 MB（14.82M） | 1000 行 |
| 5352 | 12 ms / 1.7 MB | 152 ms / 82.3 MB（16.63M） | 1000 行 |
| 6041（75 行，兜底） | 5 ms / 0.2 MB | 25 ms / 63.9 MB | 75 行 |

- 生产上线后实测：01:47:29/30 客户端 `74.0.48.94` 两次调用 GIN 200（366/216 ms），CH `query_log`
  `exception_code=0`、内存 108.8 / 115.7 MB；至 02:10 共 13 次 `GET /api/log/token` 全部 200，应用日志
  `clickhouse error 241` 0 条，CH 241 计数 0。

## 2. 上线时间线

### apiduo.cn（ai-prod）
- 01:43:3x `deploy-apiduo-cn.sh 0.0.384`：拉镜像 → 重建 `apiduo-cn` → 0.0.384（healthy，restarts=0）；
  `apiduo.cn` / `tokenplan.apiduo.cn` 200 / 0.0.384。

### jieapi.com（core-1，rolling.sh，无停机窗口）
- 01:43:53–01:44:43 备份 `/www/backup/jieapi-upgrade/rolling-20261223-014353`（415 MB dump + compose + nginx + inspect）。
- 01:44:43 备槽位升级 0.0.384 并就绪（3003）。
- 01:44:46 主槽位置 down + nginx reload，流量切到备槽位。
- 01:45:19 `docker stop -t 150 jieapi-apiduo`（实际约 100 s）→ 01:46:59 重建主槽位 0.0.384 → 01:47:02 就绪。
- 01:47:02 回切 3002。主备均 `0.0.384 healthy`，restarts=0；五域名 200 / 0.0.384。
- 影响（01:44:40–01:47:30，共 624 请求）：`502×2`（超过应用 120 s 优雅关闭上限的在途长请求 89 s / 201 s）、
  `503×2`（上游渠道错误）、`504×2`、`524×1`；无维护页；其余 200/3xx/4xx 正常。

### jieapi.cn（core-4，standby 接流）

| 时刻 | 事件 |
|---|---|
| 01:58:18 | 镜像校验（ID `884baf18e23e`，与 core-1 一致）；备份 `/www/backup/jieapi-cn-upgrade/384-20261223-015818`（761 MB dump + compose + nginx + inspect） |
| 01:59:48 | 启动旧版备槽位 0.0.383（3002） |
| 02:00:01 | 三份 nginx（jieapi.cn / chatfire.cn / test.jieapi.cn）`3000→3002` + reload；外部 200 / 0.0.383 |
| 02:01:02 | 旧 nginx worker 全部退出（58 s） |
| 02:01:06 | `docker stop -t 240 jieapi-cn-apiduo` → **1 s** 退出 |
| 02:01–02:05 | compose tag → 0.0.384；`docker compose up` 卡住：**0.0.384 镜像被 `/root/refresh.sh` 的 `docker image prune -a -f`（`*/30` cron，02:00 触发）删掉**，compose 试图从 GHCR 拉取而挂起；02:05:12 终止 |
| 02:05:37 | 改走 `ghcr.nju.edu.cn/apiduo/apiduo:0.0.384`（命中缓存秒拉，digest 与官方一致，ID `884baf18e23e`）并 `docker tag` |
| 02:05:52 | `docker compose up -d --no-deps --pull never apiduo` → `Started`，**2 s 就绪 0.0.384** |
| 02:05:58 | nginx 回切 `3002→3000` + reload；`jieapi.cn` 200 / 0.0.384，`chatfire.cn` 410 |
| 02:07–02:09:19 | 停备槽位升级：当时仍有 2 个旧 nginx worker 持 keepalive 连接指向 3002，`docker stop -t 120` 等满 120 s 后强杀，02:09:18 这一瞬间产生 **111 条 502**（全部来自 `47.92.249.40` ReactorNetty，1 秒内，随后立即恢复 200） |
| 02:09:19 | 备槽位已重建为 0.0.384 并停回（`Exited (0)`）；主槽位 `0.0.384` 运行；nginx 三处均回 `3000`；旧 worker 清零 |

- 恢复后验证：`jieapi.cn` 200 / 0.0.384；`/api/pricing` 200；`/v1/models` 401（无 key）；`chatfire.cn` 410；
  02:09:15 之后 197 条请求中 85×200 + 111×502（02:09:18 那一秒）+ 1×410，02:09:40 起连续 200；应用日志无 panic/fatal；
  CH `new_api_logs.logs` 实时写入。
- 影响汇总：02:00–02:09:30 `jieapi.cn` 149 请求仅 1 条 504（02:00:50 上游超时）；`chatfire.cn` 6631 请求里 111 条 502 集中在 02:09:18 一秒。

## 3. 经验与待办

1. **core-4 的 `/root/refresh.sh`（`*/30 * * * *`）会 `docker image prune -a -f`、清空 docker 容器日志并重建 autoheal**。
   新镜像加载后若在下一个 `:00/:30` 之前还没被容器引用就会被删掉（本次 0.0.384 在 02:00 被删，导致 compose 挂起）。
   后续升级二选一：避开整点/半点前完成引用，或临时停掉该 cron / 注释 `docker image prune -a -f` 一行。
   同时它每 30 分钟清空 `*-json.log`，`docker logs` 只保留最近 ≤30 分钟。
2. **core-4 停备槽位前必须确认旧 nginx worker 已清零**（`pgrep -f 'nginx: worker process'` 与 reload 后的集合一致）。
   `47.92.249.40` 的 ReactorNetty 长连接会让旧 worker 在 reload 后存活数分钟仍转发到旧上游；此时强停备槽会
   在 SIGKILL 瞬间产生一批 502。本次未等够 75 s 就开始停备槽，造成 111 条 502。后续：等 worker 数量回到新批次
   （或直接 kill 旧 worker，让客户端重连到新 worker），再动备槽。
3. 遗留建议未做：core-1/core-4 `SHUTDOWN_TIMEOUT_SECONDS=300` 未设（本次 core-1 2 条 502 即 120 s 上限截断长请求）；
   CH `logs_order_backup` 未清理；Langfuse `retention_days` 未设。
4. 其它 `shortLogRead` 调用点（`GetAllLogs`、`GetUserLogs`、`SumLogStats`）同样叠加 `FINAL` + 事件哈希排序，
   存在同类内存风险（审查只读审计，未修改，线上尚未观测到 241）。
5. 本地测试环境事故（codex deep 首轮）：误用共享本地 Langfuse PostgreSQL（`local-postgres-1`，库 `postgres`）
   执行了 AutoMigrate，`public.users` 从 13 列变 38 列并加 `uni_users_username`、`password` 变 NOT NULL（原 1 行数据仍在）；
   本地 CH 残留测试库已由实现方清理。未影响任何线上环境。
