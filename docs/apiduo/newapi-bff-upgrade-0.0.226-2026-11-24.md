# newapi-bff.oneapis.cn 升级：0.0.187 → 0.0.226

> 2026-11-24 08:44–09:00 CST。主机 `apps`（154.40.45.22）。
> 计划是零停机（warm 3003 先跑迁移再切流量），**实际因端口冲突退化成秒级停起**：
> 3003 被 `newapi-for-tasks` 占用，nginx 在 08:57:04–08:57:41 指向了那台实例。
> 该窗口内两域名**没有任何用户请求**（只有我自己的 4 条探测），无实际影响，但流程必须记下来。

## 0. 结论

| 项 | 结果 |
|---|---|
| 线上版本 | `0.0.226`（image `sha256:fcc4d74e…`，id `53667afbe066`，与官方 digest 一致） |
| MySQL | 50 张实表 → **53 张**（+ `billing_statements` / `billing_statement_lines` / `billing_statement_exports`） |
| 计费明细列 | `billing_statement_lines.endpoint` = `varchar(191)` |
| 启动耗时 | 1096 ms（含主库 + 日志库迁移） |
| 中断 | 旧容器停止 → 新容器就绪约 **3.6 s**；期间 nginx 指向 3003（错的实例），返回 301 |
| 用户影响 | 窗口 08:56:45–08:58:05 两域名 0 条用户请求、0 个 5xx |
| 回滚 | 副本库上实测：`0.0.187` 1.06 s 起，`/api/billing/*` 404，53 张表不丢 |
| 数据 | 用户 222 / 渠道 40 / 令牌 411 / 任务 96,167 / CH 87,685 行 |

## 1. 站点事实

| 项 | 值 |
|---|---|
| 主机 | `apps` = 154.40.45.22，96C/126G/902G 裸机，宝塔 nginx 1.30.4 |
| 域名 | `newapi-bff.oneapis.cn`（BFF/控制台）、`workbuddy.oneapis.cn`（客户 API，`/v1` → 3002） |
| 容器 | `apiduo-canary`，`127.0.0.1:3002:3000`，`restart=always`，**非 compose**（`docker run` + `deploy.sh <tag>`） |
| 数据 | MySQL `newapi-for-bff`（宿主，2026.2 MB，其中 `tasks` 2.0 GB / 18.4 万行）、CH 容器 `newapi-for-bff-clickhouse`（db `new_api_logs`）、Redis db0 |
| BFF 旁路 | `/api/user/token` → 3001（`newapi-legacy-bridge`，rc.40）；`/api/verify` 按「源 IP + UA」映射，默认 → `newapi_apiduo_pool`(3002) |
| 环境 | `MEMORY_CACHE_ENABLED=true`、`UPDATE_TASK=true`、`TRUSTED_PROXIES=0.0.0.0/0`、`SESSION_COOKIE_SECURE` 未设 |

## 2. 关键代码事实（本次踩到的）

**迁移只在 master 上跑**：`model/main.go:215` 在 `InitDB()` 里 `if !common.IsMasterNode { … return nil }`。
第一次预演把副本容器设成 `NODE_TYPE=slave`，结果 0.5 s 起来、版本对、路由全在，但**表仍是 50 张、一条迁移日志都没有**——
看起来"预演通过"，实际什么都没验证。所以预演容器必须是 master；为防它真的去轮询任务，用
`UPDATE_TASK=false` 关掉异步任务轮询（`asyncTaskPollHandler.Enabled()` 依赖它）。

`0.0.187 → 0.0.226` 的 schema 变化只有 `AutoMigrate` 里新增的 3 张 billing 表，主库没有对
`tasks`（2 GB）/`logs` 的 ALTER，所以迁移是秒级，不是分钟级。

## 3. 预演（副本库，零影响）

- 副本：`newapi-for-bff-r226`（1.4 GB gz 恢复 204.5 s）、CH `new_api_logs_rehearsal`（`CREATE TABLE AS`）、Redis db14、端口 3099。
- 启动 **1.59 s** 到 `/api/status` 200；表 50 → **53**；`endpoint` = `varchar(191)`。
- 冒烟：`/api/status` 200、`/api/pricing` 200、`/api/billing/statements` 401（路由存在）、`/v1/models` 401、
  `POST /async/v1/images/generations`（带 model）401（0.0.187 在这里是 SPA HTML）。
- 回滚：`0.0.187` 在 53 张表的副本上 1.06 s 起，`/api/billing/statements` 404，表数不变、无 error 日志。

## 4. 正式切换（实际发生的）

1. 备份 `/www/backup/apiduo-upgrade-20261124/`：`mysql.sql.gz`（1.4 GB，dump 125.8 s，gzip 校验通过）、
   `apiduo.env`、`deploy.sh`、三份 nginx conf、`old-container-inspect.json`、`old-images.txt`、
   `rowcounts.txt`、`ch-ddl.sql`、`rollback-run.sh`。
2. 镜像：apps 直连 GHCR 速度正常，`docker pull 0.0.226` 一次成功，digest `sha256:fcc4d74e…` 与 core-1 官方一致。
3. **warm 3003 起不来**：`Bind for 127.0.0.1:3003 failed: port is already allocated`。
   占用者是 `newapi-for-tasks`（`calciumion/new-api:latest`，2026-10-20 起就在跑）。
   脚本的就绪探针随即被这台实例喂了 200（`X-New-Api-Version: v1.0.0-rc.40`），判断成"warm 已就绪"。
4. nginx 两个域名一起切到 3003（08:57:04）→ 实际打到了 `newapi-for-tasks`，`/api/status`、`/v1/models` 都 301。
5. 30 s 排空后停旧容器，`deploy.sh 0.0.226` 起正式容器（08:57:37，1096 ms 就绪），迁移在这一次真正执行（50 → 53）。
6. nginx 切回 3002（08:57:41），配置与备份**逐字节一致**；warm 容器（Created 状态）已删除。

窗口内访问日志逐条核对：

| 域名 | 08:56:45–08:58:05 |
|---|---|
| `newapi-bff.oneapis.cn` | 2×200（健康检查）、2×301（我的探测）、1×404 |
| `workbuddy.oneapis.cn` | 2×301（我的探测） |

当日 `workbuddy` 全站只有 5 条请求（其中 2 条 503 是渠道 #379 的既有上游噪声），BFF 595 条。
**没有任何用户请求落进错误窗口**。

## 5. 升级后实测

| 探针 | 结果 |
|---|---|
| `https://newapi-bff.oneapis.cn/api/status` | 200，`X-New-Api-Version: 0.0.226` |
| `/api/pricing` / `/api/billing/statements` / `/api/billing/issue` | 200 / 401 / 401（后两个路由存在） |
| `/v1/models`（BFF 与 `workbuddy` 各一次） | 401（无凭证，符合预期） |
| `/api/verify`（POST 空体）/ `/api/user/token` | 401 / 401（分别落到 3002 与 3001） |
| 登录接口（假账号） | HTTP 200 + `success:false`（业务错误走 200 的既有口径） |
| 首页 / 静态 chunk | 200 `text/html` / 200 |
| 真实调用 | `deepseek-v4-flash` 一次 200，`use_time_ms=23621`、`quota=1086`、CH `type=2` 行含 `ip` 与 `use_time_ms` |
| 迁移副作用 | 启动 sweep 把 **2026-09-11/12 的 11 条 stask 僵尸任务**标记失败（`quota=0`，无退款、无用户影响） |
| nginx 5xx（08:58 之后） | 两域名均 0 |
| 容器 | `restarts=0`，RSS 41 MB / 8 GiB |

探针用的临时令牌（`upgrade-probe-0226`，user 1）已删除；user 1 配额从 `…163705` 降为 `…162619`，
差额正好 1086，证明计费链路通。

## 6. 未动 / 建议

| 项 | 说明 |
|---|---|
| `SESSION_COOKIE_SECURE` 未设 | 0.0.226 启动即告警；开启需同时设 `SESSION_COOKIE_TRUSTED_URL=https://newapi-bff.oneapis.cn`。与 jieapi 同口径，未改。 |
| `TRUSTED_PROXIES=0.0.0.0/0` | 信任全部来源的转发头，可伪造 IP。nginx 已用 `X-Real-IP`，建议收敛到 `127.0.0.1` + docker 网段。 |
| `GOMEMLIMIT=16GiB` vs `--memory 8g` | 软上限大于 cgroup 硬上限，内存压力下 GC 不会提前介入。RSS 41 MB，当前无风险。 |
| `LOG_WRITER_ASYNC` 未设 | 走同步 `INSERT INTO logs`。实测这次真实请求总耗时 23.62 s vs `use_time_ms` 23.62 s，插库开销 <20 ms，未发现 6~7 s 级抖动，故不动。 |
| 端口规划 | **3003 已被 `newapi-for-tasks` 占用**。下次预热/预演用 3005+，且脚本必须先 `ss -lntp` 判空、再用 `/api/status` 的版本号做就绪断言（不能只看 200）。 |
| 回滚 | `/www/backup/apiduo-upgrade-20261124/rollback-run.sh`（`deploy.sh 0.0.187`，镜像已缓存）。 |

## 7. 教训

1. **就绪探针只看 200 是假绿灯**：3003 上的 `/api/status` 也返回 200，还带版本头 `v1.0.0-rc.40`。
   断言必须比对**期望版本号**，并先确认端口属于哪个容器。
2. **切换脚本要先校验"我起的容器"而不是"这个端口有人响应"**：`docker inspect <name>.State.Running`
   或 `docker ps` 里出现目标容器名，比 curl 更可靠。
3. `NODE_TYPE=slave` 不会迁移 —— 任何"预演迁移"的容器都必须 master。
4. 备份的 dump 是 1.4 GB（`tasks` 单表 2 GB），`--single-transaction` 125.8 s、恢复 204.5 s，
   在 902 GB 盘上无压力，但这台机器别指望"备份秒回"。
