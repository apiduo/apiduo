# jieapi.com 升级 0.0.313 → 0.0.383（CH logs 事件键迁移，prepare + finalize）

> 2026-12-22 23:06–23:52 CST，core-1。
> 版本 0.0.383 = 0.0.382（126 提交）+ CH 日志迁移 prepare/finalize 补丁（`8e88e5ce0`）。
> 线上部署前先完成：apiduo.cn 0.0.383（23:04，healthy / preflight 44 OK）。

## 1. 结果

| 项 | 结果 |
|---|---|
| 版本 | 主备均 `0.0.383 (healthy)`，restarts=0 |
| 域名 | jieapi.com / api.jieapi.com / aapi.cn / cn.jieapi.com / tasks.aapi.cn → 200 / 0.0.383 |
| MySQL | 53 → **71 表**；tasks 17174 → 17191（升级期间新增）、options 129 |
| ClickHouse | `logs` 排序键已含 `cityHash64(...)` 事件键、26 列、TTL 180；`logs_order_backup` 保留旧表（旧排序键、26 列、TTL 180） |
| 行数 | 迁移后 FINAL：`logs − logs_order_backup` = 179（= 恢复流量后新写入行），迁移结束瞬间为 15 与 `INSERT INTO logs` 记录一致；`logs` 物理 37,393,520 vs FINAL 37,348,824（约 4.5 万条重复物理行，来自 delta 重拷窗口，merges 立即收敛、已为 0） |
| 探针 | `pricing`/`models` 200、`/v1/models` 伪 key 401、`/api/status` 200 |
| 应用日志 | 启动后 panic/fatal/unknown column = 0；CH `query_log` 迁移窗口内 Exception = 0 |
| 备份 | `/www/backup/jieapi-upgrade/rolling-383-20261222-230622/`（415 MB dump + compose + app.env + 三份 nginx + 两个容器 inspect + accesslog.offset 735335） |
| 镜像 | `ghcr.io/apiduo/apiduo:0.0.383` digest `sha256:5842545ce72020c83c9f12e329ecd46b52c32d6c263c440e466b981dd939ef91`（= CI 发布 digest），本地 ID `039ecc44ea33` |

## 2. 时间线（实测）

| 时刻 | 事件 | 耗时 |
|---|---|---|
| 23:06:22–23:07:13 | 备份（mysqldump + 配置 + inspect） | 51 s（415 MB） |
| 23:06:23–23:06:47 | core-1 `docker pull 0.0.383` | ~24 s |
| 23:35:51–23:45:25 | 在线 `log-migrate prepare`（不中断服务） | **574 s** |
| └ 拷贝 | `INSERT INTO logs_prepared_staging … SELECT … SETTINGS final=0` 37.34M 行 / 99.1 GiB 读 / 101.9 GiB 写 | 406.5 s |
| └ 在线事件键缺口校验 | `LEFT ANTI JOIN`（74.69M 行 / 196.9 GiB / 30.1 GiB 内存）missing=2989，表注释写 marker `apiduo-prepared:v1:<logs uuid>:1797953751:1797954302` | 143.9 s |
| 23:46:25 | nginx 维护开关 ON：5 域名 503（JSON 提示可重试）；停 autoheal | — |
| 23:46:27 | 停 standby（slave） | 0 s |
| 23:46:27–23:48:28 | 优雅停 master（`docker stop -t 240`，命中应用 120 s 上限） | **121 s** |
| 23:48:28 | compose tag → 0.0.383，`app.env` 加 `LOG_SQL_CLICKHOUSE_MIGRATE=true`，recreate 启动 master | — |
| 23:48:31–23:49:14 | MySQL 迁移（53→70 表）→ 进入 CH finalize：rename prepared→staging；delta 拷贝 `created_at ≥ verified_at − 2h` 52,513 行 / 86 MiB（0.2 s）；事件键对账 **一轮 42.3 s → 0 缺失**；`EXCHANGE TABLES`；rename staging→`logs_order_backup`；清 marker 注释 | 43 s |
| 23:49:14–23:51:26 | `ALTER TABLE logs MODIFY TTL toDateTime(created_at)+INTERVAL 180 DAY` **132.5 s**（等待新表后台合并让出表锁）；随后 readiness 通过、`/api/status` 返回 0.0.383 | 132.5 s |
| 23:51:27–23:51:37 | 去掉开关，recreate 重启 master（fast path） | 10 s |
| 23:51:37–23:51:39 | 起 standby 0.0.383 | 2 s |
| 23:51:39 | 维护开关 OFF；5 域名 200 / 0.0.383；23:51:40 起 autoheal | — |
| **服务不可用** | 23:46:25 → 23:51:39 | **5 分 14 秒（314 s）** |

对比：未打补丁的 0.0.382 原版预演估算维护窗口 **15–25 分钟**；本次实测 5 分 14 秒。
窗口内大块：优雅停 121 s（应用上限 120 s）+ TTL ALTER 132.5 s + 对账 42.3 s。

## 3. 影响面（access log，`/www/wwwlogs/apiduo-canary.log`）

窗口 23:46:20–23:51:45：

| 来源 | 503（维护页） | 其他 5xx |
|---|---|---|
| canary（jieapi.com / api.jieapi.com / aapi.cn / cn.jieapi.com 等） | 2,283 | 504 × 6（约 60 s 超时）、502 × 4 |
| cn.jieapi.com.log | 5 | — |
| aapi.cn.log | 9 | — |

- 503 是 nginx 直接返回的 JSON 维护提示（`Service temporarily unavailable for maintenance, please retry shortly.`），客户端可重试。
- 4 条 502 是在途请求被截断：1 条 23:46:33（gemini 图片生成 89.8 s，恰在停机瞬间）、3 条 23:48:27（226.8 / 145.6 / 141.3 s，超过应用 120 s 优雅关闭上限被强杀）。
- 6 条 504 是维护开始前已在途、nginx 读超时 60 s 的流式请求（基线时段同分钟也有 1–3 条 504/502，属站点常态）。
- 恢复后（23:51:45–23:52:26）访问日志 200 × 49，无 5xx；23:52–23:54 四域名探针全绿。
- 维护开关：在 `/www/server/panel/vhost/nginx/extension/{jieapi.com,api.jieapi.com,aapi.cn,cn.jieapi.com,tasks.aapi.cn}/99-maintenance.conf` 安装 `if (-f /www/wwwroot/.jieapi-maintenance.on) { return 503 ... }`；存在该文件即降级，删除即恢复（逐请求判断，无需 reload）。本次已删除，开关文件保留供后续复用。

## 4. 与预演差异 / 经验

- prepare 实测 9 分 34 秒（预演估算 5–20 分钟），其中拷贝 6 分 47 秒（202608 大分区 content 不可压缩，读取 99 GiB），在线对账 2 分 24 秒（占 30 GiB 内存）。
- finalize 实测 178 s：对账仅 **一轮 42.3 s** 即 0 缺失（prepare 的 missing=2989 全被 delta 2h 拷贝覆盖；delta 只 5.2 万行 0.2 s）；大头是 `MODIFY TTL` 132.5 s（等待合并释放锁，预演时未出现）。
- 优雅停 master 用满 120 s（`SHUTDOWN_TIMEOUT_SECONDS` 未设，默认 120 s）；若需减少截断，可在 `app.env` 设 `SHUTDOWN_TIMEOUT_SECONDS=300` + `stop -t 360`（未改，待确认）。
- 停机前 nginx 已切维护页，但旧 worker/已有 keepalive 连接的在途长请求仍会跑到 master，被优雅关停/超时截断（本次 4 条 502 + 6 条 504）。

## 5. 回滚

- EXCHANGE 前任何失败：旧 `logs` 仍在（仅多了几个默认列），`logs_prepared_staging`/`logs_replacing_staging` 保留，可重跑（带 `LOG_SQL_CLICKHOUSE_MIGRATE=true`）。
- EXCHANGE 后：`logs_order_backup` 保留旧排序键旧数据（TTL 180）。回滚应用镜像改 compose tag 回 0.0.313 即可（旧版不校验排序键，读新表兼容；但旧版无 FINAL 的列表/账单查询在物理重复未合并前有风险）。
- MySQL 回退需用 23:06 备份（升级不可逆，旧版 0.0.313 对新列兼容可不回退）。
- 维护开关：`rm /www/wwwroot/.jieapi-maintenance.on` 立即恢复；`autoheal` 已重启。

## 6. 残留

- `/www/docker/apiduo/app.env.bak-0.0.383-<ts>`、`docker-compose.yml.bak-0.0.383-<ts>`（同目录）。
- 预演遗留 `new_api_logs_rehearsal` 数据库（含其 `logs_prepared_staging` 无）不动。
- core-1 CH `logs_order_backup`（旧表 37.3M 行 / 54.8 GiB）保留待观察，确认无回溯需求后再清。
- core-4（jieapi.cn）：镜像已就位（同上 ID）、备份已做（`/www/backup/jieapi-cn-upgrade/383-20261222-230629/`），在线 prepare 已启动，窗口待执行。
