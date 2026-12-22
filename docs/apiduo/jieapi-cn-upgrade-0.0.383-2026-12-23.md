# jieapi.cn（core-4）升级 0.0.313 → 0.0.383（CH logs prepare/finalize）

> 2026-12-22 23:53 – 2026-12-23 00:00 CST，core-4。
> 与 jieapi.com 同一版本（0.0.383 = 0.0.382 + CH 日志迁移 prepare/finalize 补丁 `8e88e5ce0`）；
> jieapi.com 升级记录见 `docs/apiduo/jieapi-upgrade-0.0.383-2026-12-22.md`。

## 1. 结果

| 项 | 结果 |
|---|---|
| 版本 | 主槽位与备槽位均 `0.0.383`；`jieapi.cn` 200 / 0.0.383；`chatfire.cn` 恢复为原来的 410 关停页（未变）；`test.jieapi.cn` 200 |
| MySQL | 57 → **75 表**（`jieapi-master-cn`） |
| ClickHouse | `new_api_logs.logs` 排序键已含事件键、26 列、TTL 180；旧表改名为 `logs_order_backup`（旧排序键、26 列、TTL 180）；`logs_mergetree_backup`（更早引擎升级遗留，21.35M 行）未动 |
| 行数 | FINAL：`logs 41,598,199 − logs_order_backup 41,598,192 = 7`，与迁移后 `INSERT INTO logs` 的 7 行一致（迁移完成到核对时新写入的日志）；物理行 `logs` 41,734,192 含约 13.6 万条 delta 重拷的重复物理行，待后台合并收敛 |
| 探针 | `/api/status` `/api/pricing` `/api/models` 200、`/v1/models` 伪 key 401；`/api/status` 经 nginx 200 0.0.383 |
| 应用日志 | 启动后 panic/fatal/unknown column = 0 |
| 备份 | `/www/backup/jieapi-cn-upgrade/383-20261222-230629/`（761 MB dump + compose + app.env + 三份 nginx + 容器 inspect） |
| 镜像 | `ghcr.io/apiduo/apiduo:0.0.383`，ID `039ecc44ea33`，与 core-1 镜像 ID 完全一致（core-1 从 GHCR 拉取后 `docker save | gzip` → jump → core-4 `docker load`；core-4 无可用 GHCR 加速源，直连拉取与 1ms.run/nju/daocloud 均不可用） |

## 2. 时间线（实测）

| 时刻 | 事件 | 耗时 |
|---|---|---|
| 23:06:29–23:07:42 | 备份（761 MB） | 73 s |
| 23:23:47–23:53:02 | 镜像经 jump 管道从 core-1 传至 core-4（~250 MB 压缩后，慢通道） | ~29 min（未占窗口） |
| 23:53:35–23:55:49 | 在线 `log-migrate prepare`（不中断服务） | **134 s** |
| └ 拷贝 | `INSERT INTO logs_prepared_staging … SELECT …` 41.59M 行 | 110 s |
| └ 在线事件键对账 | `LEFT ANTI JOIN`，missing=551，marker `apiduo-prepared:v1:06105fa9-…:1797954815:1797954949` | 24 s |
| 23:56:19 | 装 nginx 维护开关（`extension/{jieapi.cn,chatfire.cn,test.jieapi.cn}/99-maintenance.conf`）并 reload | 2 s |
| 23:57:04 | 维护 ON：jieapi.cn / chatfire.cn / test.jieapi.cn → 503；停 autoheal | — |
| 23:57:06 | 终止两个 12-20 起卡在 shutting down 的旧 nginx worker（持有 47.92.249.40 客户端 2037 条连接，旧配置无维护开关） | <1 s |
| 23:57:06–23:58:56 | 优雅停 master（`docker stop -t 240`） | **110 s** |
| 23:58:56 | compose 两处 tag → 0.0.383，`app.env` 加 `LOG_SQL_CLICKHOUSE_MIGRATE=true`，recreate 启动 | — |
| 23:59:07–23:59:50 | finalize：rename prepared→staging；delta 拷贝 `created_at ≥ verified_at − 2h` 141,900 行（0.3 s）；事件键对账 **一轮 22.4 s → 0 缺失**；`EXCHANGE`；rename→`logs_order_backup`；清 marker；`MODIFY TTL` 28.7 s；就绪 `/api/status` 0.0.383 | **54 s** |
| 23:59:51–23:59:52 | 去开关 fast-path 重启 master | 2 s |
| 23:59:52–23:59:53 | 起备槽位 0.0.383（`--profile local-standby`） | 2 s |
| 23:59:53 | 维护 OFF：jieapi.cn 200 / 0.0.383；23:59:54 起 autoheal | — |
| **服务不可用** | 23:57:04 → 23:59:53 | **2 分 49 秒（169 s）** |

## 3. 影响面（access log，轮转前 `jieapi.cn.log.1.gz`）

窗口 23:57:00–23:59:58：

| 日志 | 503（维护页） | 200 | 其他 |
|---|---|---|---|
| `jieapi.cn.log` | 107 | 8（维护前已在途的在途请求结束） | 403 × 1（鉴权拒绝，业务码） |
| `chatfire.cn.log` | 260 | 1,315（均为 47.92.249.40 在 23:57:00–23:57:16 清理旧 worker 前完成的在途/旧连接请求） | 499 × 5（客户端取消）、410 × 2（关停页原样） |

- 零 502 / 504：优雅停期间 nginx 已先返回 503，旧 worker 被及时清理后没有请求落到已停的 3000。
- 恢复后（23:59:53 起）日志全部 200（零星的 503 为上游渠道 503 透传，与应用日志 channel #430 503 对应，并非维护页）。
- 清理旧 worker 的影响：2037 条长连接被关闭，该客户端（ReactorNetty）随后走新 worker 收到 503 维护提示，恢复后正常。
- 维护开关文件 `/www/wwwroot/.jieapi-maintenance.on` 已删除。

## 4. 与 jieapi.com 对比

| 项 | jieapi.com | jieapi.cn |
|---|---|---|
| logs 行数 / 磁盘 | 37.34M / 54.8 GiB（202608 大分区 50 GiB 不可压缩） | 41.59M / 4.26 GiB |
| 在线 prepare | 574 s（拷贝 406.5 s + 对账 143.9 s） | 134 s（拷贝 110 s + 对账 24 s） |
| 窗口内对账 | 42.3 s（一轮 0 缺失） | 22.4 s（一轮 0 缺失） |
| `MODIFY TTL` | 132.5 s | 28.7 s |
| 优雅停 master | 121 s（命中 120 s 上限，3 条长请求被截断 502） | 110 s（未触发截断） |
| 服务不可用 | 5 分 14 秒 | 2 分 49 秒 |

结论：窗口时长 ≈ 优雅停（受在途长请求影响，上限 120 s）+ 对账一轮 + TTL 同步 + 两次实例重启。

## 5. 回滚与残留

- `logs_order_backup`（41.59M 行、旧排序键）与既有 `logs_mergetree_backup` 均保留。
- 回滚应用镜像改 compose tag 回 0.0.313 并 `up -d --force-recreate apiduo`；MySQL 需用 23:06 备份（一般不回退）。
- 备份：`/www/backup/jieapi-cn-upgrade/383-20261222-230629/`；同目录留有 `app.env.bak-0.0.383-<ts>`、`docker-compose.yml.bak-0.0.383-<ts>`。
- 备槽位 `jieapi-cn-apiduo-standby` 升到 0.0.383 后已停回（`Exited (0)`，compose profile `local-standby`，端口 3002），与升级前状态一致。
- nginx 维护开关保留在 extension 目录（三个域名），后续窗口可直接复用（touch / rm 文件即可）。
