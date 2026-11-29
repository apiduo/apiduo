# jieapi.cn（core-4）升级：0.0.121 → 0.0.226

> 2026-11-24 08:26–08:35 CST。单节点站点，跨 **225 个提交 / 106 个版本**，
> 本次先在生产库副本上预演（含回滚），再切生产。切换窗口 6.0 s，**22 条 502**，无数据问题。

## 0. 结论

| 项 | 结果 |
|---|---|
| 线上版本 | `0.0.226`，`system_name=接JieAPI`，`X-New-Api-Version: 0.0.226` |
| MySQL | 41 张实表 → **53 张**（+12），无表丢失、无列删除、options 未变 |
| ClickHouse | `logs` 增 `use_time_ms Int32 DEFAULT 0`（元数据级，秒级完成） |
| 计费明细列 | `billing_statement_lines.endpoint` = `varchar(191)`（不是 64） |
| 切换代价 | 08:32:15–08:32:20 共 **22 条 502**（重建窗口），其余全部 200 |
| 回滚 | 已在副本上实测：`0.0.121` 在新库上 1 s 起、读路径全通、新表保留 |
| 出账 | `billing_statements` 为空；今晚 00:10 起对 **2026-10** 自动补账（18 个用户 / 937 万行） |

## 1. 这个站点是什么

| 项 | 值 |
|---|---|
| 主机 | `core-4`（110.42.51.129），125 GB RAM，902 GB 盘（余 243 GB） |
| 域名 | `jieapi.cn`（`all.jieapi.cn` 另配，转发到火山/阿里上游，与本应用无关） |
| 入口 | nginx `server_name jieapi.cn` → `proxy_pass http://127.0.0.1:3000`（**单上游，无备节点**） |
| 容器 | `jieapi-cn-apiduo`，`/www/docker/apiduo-cn/docker-compose.yml` |
| 数据 | MySQL `jieapi-master-cn`（148.6 MB / 1887 用户）、Redis db8、ClickHouse `new_api_logs`（23.5 M 行 / 1.35 GiB） |
| 资源 | `GOMAXPROCS=20`、`GOMEMLIMIT=16GiB`、`SQL_MAX_OPEN_CONNS=1024`、`MEMORY_CACHE_ENABLED=true`、`LOG_WRITER_ASYNC=true` |

## 2. 预演（生产库副本，零影响）

- 副本库 `jieapi-master-cn-r226`（11.7 MB gz 恢复 5 s，44 表含 3 张 `*_bak_*`）、
  CH `new_api_logs_rehearsal`（`CREATE TABLE AS`，空表）、Redis db9、端口 3099。
- 启动 **1 s** 到 200（应用自报 `ready in 362 ms`），两次 `database migration started`（主库 + 日志库）。
- 表 44 → **56**（= 53 实表 + 3 张备份表）；新增 12 表：
  `billing_statements` / `billing_statement_lines` / `billing_statement_exports`、
  `change_events` / `channel_costs` / `ops_incidents` / `ops_shifts`、
  `growth_batches` / `growth_touches` / `growth_user_board`、
  `mcp_idempotency` / `mcp_settings`。
- 冒烟：`/api/status` 200、`/api/pricing` 200、`/v1/models` 401、`/api/billing/{statements,statement,issue}` 401（路由存在）、
  `POST /async/v1/images/generations`（带 `model`）401 —— 旧版这里是 SPA HTML。
- 回滚：`0.0.121` 在 56 表的库上 1 s 起，`/api/pricing` 200、`/v1/models` 401、`/api/billing/statements` **404**，
  用户 1887 行不变。

## 3. 正式升级

1. 备份 `/www/backup/jieapi-cn-upgrade/pre-0226-20261124-082634/`：
   `mysql.sql.gz`（11.7 MB，1 s）、`docker-compose.yml`、`app.env`、`langfuse.env`、
   `jieapi.cn.conf`、`all.jieapi.cn.conf`、`old-image.txt`、`old-container-env.json`、
   `rowcounts.txt`、`ch-logs-ddl.sql`、`rollback-run.sh`。
2. 镜像：GHCR 直连在本机只有 ~200 KB/s，420 s 拉不完；改用 `ghcr.nju.edu.cn` 秒级拉取，
   digest 与 core-1 官方拉取一致（`sha256:fcc4d74e…`，image id `53667afbe066`），再 `docker tag` 成官方名。
3. 切换：旧容器是 `docker run` 起的（无 compose 标签），`docker-compose up -d` 会报
   `Conflict. The container name is already in use` ⇒ 先 `docker stop -t 5` + `docker rm`，再 `docker-compose up -d`。
   切换耗时 **6.0 s**（08:32:14 → 08:32:20），现在容器由 compose 管理（`restart=always`、双网络保持）。

## 4. 升级后实测

| 探针 | 结果 |
|---|---|
| `https://jieapi.cn/api/status` | 200，`0.0.226`，`接JieAPI` |
| `X-New-Api-Version` | `0.0.226` |
| 启动告警 | 仅已知三条：`TRUSTED_PROXIES` ×2、`SESSION_COOKIE_SECURE`、1 个令牌限制来源 IP |
| 慢 SQL | 1 条：`apiduo_growth.go:251` 增长聚合 211 ms（启动时一次） |
| 日志写入 | `log writer enabled` + `memory cache enabled`；CH 08:32 后持续写入 |
| 后台任务 | `system task runner started: runner=jieapi-cn-master-…` |
| nginx 08:33:30 之后 | 全 200，无 5xx |
| RSS | 128 MiB / 125 GB |

窗口内 502 明细：08:32:15–08:32:20 共 22 条（POST `/v1/chat/completions` 为主，1 条 GET `/v1/models`）。
另有 12 条 503 属于渠道 #379「all accounts are temporarily unavailable」的既有上游噪声（08:31–08:32 均有），与本升级无关。

## 5. 必须知道的行为变化

1. **公开异步图片入口开始生效**：`/async/v1/images/generations`（POST 且带 `model`）在 0.0.121 上落到
   SPA HTML，0.0.226 上进入任务转发链（无凭证 401）。此前按该别名配置的渠道升级后**真的能接单计费**。
2. **出账**：master 在 00:10–06:00 窗口内对上一自然月出账；0.0.226 新增
   `POST /api/billing/issue?period=YYYY-MM`（管理员、仅 master、与定时任务共用运行锁）。
   本站首次会对 **2026-10** 补账：937 万行 / 18 个用户，按 jieapi.com 实测（34 用户 / 503 万行 / 4m16s）外推 3–6 分钟。
3. **保留期**：`BILLING_RETENTION_MONTHS` 默认 6（含当月往前 6 个账期），早于 cutoff 的账单**整份删除**。
4. **增长运营派生表**：master 启动即算一次、之后每 30 分钟，只读 `quota_data`/`logs`，写 `user_growth_stats` 系列表。

## 6. 未决 / 建议

| 项 | 说明 |
|---|---|
| 端口暴露 | 容器仍是 `0.0.0.0:3000:3000`，公网可直接打应用（绕过 nginx 的 TLS/限流/RealIP）。建议改 `127.0.0.1:3000:3000`，需一次重启，未动。 |
| 配置缺口 | `SESSION_COOKIE_SECURE` 未设（HTTPS 站点下发非 Secure refresh cookie）；`TRUSTED_PROXIES` 未设（信任全部私网网段）。与 jieapi.com 同一口径，未改。 |
| 今晚出账 | 00:15 复核：`docker logs jieapi-cn-apiduo 2>&1 \| grep 'billing issued'`；`SELECT COUNT(*),SUM(requests) FROM billing_statements WHERE period='2026-10'`。 |
| 残留 | `/www/docker/apiduo-cn/app.env.rehearsal` 与 `jieapi-master-cn-shadow`（11-19 遗留，未迁移的副本）仍在，可删。 |

## 7. 新功能巡检（08:50–09:02，bsk 真实浏览器）

登录方式：站点 `RegisterEnabled=false` + `PasswordRegisterEnabled=false`，
**自助注册是关的**，用已有 root 会话进入。root 的「我的账单」本身就是客户投影
（导出文件名为 `BILL-2026-11-u1-draft-customer.xlsx`），所以客户侧账单路径已覆盖。

| 页面 | 接口 | 结果 |
|---|---|---|
| 账单 `/billing`「我的账单」 | `GET /api/billing/statement?period=2026-11` | 200，1.08 s；净费用 ¥158,149.5066 / 1,385,457 请求 / 25,270.29M token，标注「进行中（预估）」 |
| 账单「详情」 | `GET …/statement/lines?page_size=50` | 200，12 ms，按时间倒序，失败行单列（¥0.00） |
| 账单「全部用户」 | `GET …/statement/statements?period=2026-11` | 200，按金额倒序；与「我的账单」差 0.4 元（B3 舍入，已知） |
| 导出 | `GET …/statement/export?period=2026-11` | 200，**14.7 s**，79.5 MB / 1.38 M 行；随后签名下载 4.4 s |
| 增长 `/growth` | `/api/growth/overview`、`/alerts?status=open` | 200；本周消耗 $1966.55、周环比 +3.6%、触发 1696 / 已闭环 0；`growth_user_board` 1758 行 |
| 服务质量 `/service-health` | `/api/ops/{series,breakdown,clusters}` | 200；失败率 2.9%、14,480 请求、P95 33.8 s、错误聚类可读到渠道 #379 |
| 审计日志 | `/api/audit`、`/audit/token-options` | 200，事件行正常 |
| 任务日志 | `/api/task` | 200，今日无任务 ⇒ 空态文案正常（库里 33 个任务都早于今日） |
| MCP 接入 | `/api/token/:id/key` | 200，WorkBuddy/豆包/Trae/Cursor/Claude Code/VS Code 6 个客户端页签，`https://jieapi.cn/mcp` |

新接口 5xx：**0 条**（升级后累计 18 个调用）。控制台无 JS 异常，只有 Turnstile 的
`already been rendered` 警告（登录页组件常驻导致，非缺陷）。

两个外观层小问题（非阻断）：
1. 账单「汇总」表只按模型聚合，同一模型跨分组会出现两行同名（本例 `glm-5.3` 两行 ¥44,893 / ¥27,541），
   表格没有分组维度，容易被读成重复行。
2. 导出 1.38 M 行要 14.7 s，且同步等文件生成完才返回签名；比 jieapi.com 预演（12.7 万行 / 3.6 s）
   线性放大。前端只显示按钮 loading，没有进度提示。
