# `39111` 数据泄露全量取证：拉了什么、怎么拉的、怎么写进超管后门（2026-12-30）

> 取证时段：2026-12-30 18:20–18:40 CST。数据口径：ClickHouse `system.query_log` 自 **2026-08-11（`39111` 站点创建日）至 2026-12-30 18:12（止血封堵前）** 的 **全部** `interface=2`（HTTP）查询记录，共 39,947 条事件、去重后 **20,711 个独立查询 ID**，结合 nginx `39111` 实发字节数与 MySQL 当前表数据交叉核对。
> 报告不含明文密码。完整原始取证落盘在 `core-4:/root/forensic-backup-20261230-181210/`（含全部 HTTP 查询流水 TSV、后门 DDL、超管账号全量行与会话记录）。

---

## 一、如何拉的（攻击路径）

```
攻击者 / 分布式代理池（3,045 个不同公网 IP）
   │  HTTP 明文请求：
   │    GET  http://<core-4_IP>:39111/?user=default&password=<已泄露弱口令>&query=<SQL>
   │    POST http://<core-4_IP>:39111/            （Body 直接放 SQL，URL 可不带密码）
   ▼
宝塔 nginx 站点 10.0.0.0_39111（2026-08-11 10:04:56 创建，listen 39111，server_name 0.0.0.0）
   │  proxy_pass http://127.0.0.1:8123  （走宿主机 loopback 反代 ClickHouse HTTP）
   │  注意：因为是 nginx → 127.0.0.1 → docker-proxy loopback，完全绕过 iptables INPUT/DOCKER 链上的公网 IP 封禁！
   │       所以之前被列入 iptables 黑名单的 IP（如 103.173.154.234）也能通过 39111 成功拉到数据。
   ▼
ClickHouse default 用户（超级用户，access_management = 1）
   │  攻击者利用 CH 的外部表函数把 CH 当「内网跳板」：
   ├─ mysql('172.17.0.1:3306', '<MySQL库>', '<表或query>', 'root', '<MySQL root 密码>')   → 直接读写生产 MySQL（root 密码也已被泄露/掌握）
   ├─ 直接读 CH 内表：new_api_logs.logs、new_api_logs.audit_logs、system.query_log
   ├─ s3(...) / url(...) → 内网 MinIO（192.168.16.1:19000）文件与账单 Excel、外部 SSRF 探测
   ├─ file() / INTO OUTFILE / Executable 字典 → 本地文件读写与 shell 命令执行
   └─ redis() / postgresql() → 尝试探测内网 Redis 与 PG
```

**时间线（全量日志核对）**：
- `39111` 站点自 **2026-08-11 10:04:56** 创建，**当天 10:09–10:13（北京时间）就有外部 IP 经 `39111` 查询了 `new_api_logs.logs` 和 `SELECT 1`**。
- 8 月～10 月有少量探测与外部 `mysql()` 尝试（最早 `mysql()` 表函数外部调用记录为 **2026-10-26**）。
- **11 月 6 日起进入高频利用期**：11 月共 5,065 次外部 HTTP 查询事件（后门 `artex_d`/`ar3x_exec`/`px_cmd` 也在 11 月多次创建与执行 `id` 等命令）。
- **12 月 29 日凌晨～12 月 30 日 18:12 爆发式拖库**：12 月共 34,853 次外部 HTTP 查询事件；12-29 07:44 起大规模拉取渠道 Key、用户 Token、账单明细；12-30 07:54 起 `216.195.210.160` 和分布式代理池开始成片拉日志与账单，直到 18:12 止血切断。
- 注：`39111` 的宝塔 access log 只保留了最近 7 个日轮转文件（最早到 12-23），更早的拉取明细依靠 CH `system.query_log`（8-06 起完整保留）还原，CH 侧 SQL 与 `forwarded_for` 无遗漏。

**规模口径说明**：
- `result_rows` / `result_bytes` 是 CH 返回给客户端的结果行数/结果内存字节数（JSONEachRow 序列化后 HTTP 实际传输字节更大）。`QueryFinish` 为完整跑完，`ExceptionWhileProcessing` 也常已流式传出部分行。同一份数据会被不同 IP 重复拉，因此「累计返回行次」包含重复下载。
- 全历史经 `39111` 完整跑完的查询累计返回 **`result_bytes` ≈ 379.7 GB**。其中单个主控 IP `216.195.210.160` 一个 IP 就拉走 **3.10 亿行次、`result_bytes` 351 GB**（占绝对大头）。共有 **3,045 个不同公网来源 IP** 发起过查询。

---

## 二、拉走了什么数据（逐项精确结论）

| 数据类别 | 拉取方式与对象 | 累计返回行次（含重复） | 返回结果量 | 泄露程度判定 |
|---|---|---:|---:|---|
| **① 上游渠道 Key 池 `channels.key`** | `mysql()` 直读 5 套库（`jieapi-master-cn`、`jieapi-master-cn-shadow`、`oneapis`、`ffire`、`official`）的 `channels` 表，典型 SQL 明确选 `id, type, name, base_url, models, key, status` 或直接 `SELECT *`；单次全表返回 162 行 / 21.4 MB | channels 相关累计 **~2 万行次**（总 channels 查询 132+71+72+81+39+22+21+81+... 次） | channels 结果量合计 **~1.2 GB** | **完全泄露**。5 套库全表被反复整库拉走（含多 key 大池与 3 个备份表）。与 12-29 上游 2.6 万把独立 key 被拖走完全吻合 |
| **② 用户 API Key `tokens.key`** | `SELECT id, user_id, name, key, status, unlimited_quota, remain_quota` 及 `SELECT *` 拉取 `jieapi-master-cn` / `ffire` / `official` / `oneapis` / `shadow` 的 `tokens` 表 | 明确含 `key` 列且非空返回：**28,228 行次** | ~6.6 MB | **高度泄露**。`jieapi-master-cn` 全库才 1,807 个 token、`ffire` 1,002 个、`oneapis` 67 个，累计返回 2.8 万行次说明整表多轮拉空。另外超管后门还调了 `token.key_view_batch` 接口看 Key |
| **③ 用户账户 `users`** | `SELECT id, username, role, access_token, status`（明确拉 `access_token` 面板令牌！）、`access_token, email, quota, group` 以及 `SELECT *`（含密码哈希、`access_token`） | **~18 万行次**（`SELECT *` 全字段多次按 500/1000 分页拉全 4 页） | **~43 MB** | **完全泄露**。`users.access_token`（旧版面板访问令牌）、用户名、邮箱、余额/用量、argon2/bcrypt 密码哈希均已被拉走 |
| **④ 消费调用日志（最大宗）** | (a) CH `new_api_logs.logs` 直接 `SELECT * FROM new_api_logs.logs WHERE created_at >= ...` 按时间窗拉；(b) 借 CH `mysql()` 分页拉 MySQL 历史库 `official-logs.logs` | CH `logs`：**83,260,571 行次**（525 个 IP 参与）；MySQL `official-logs.logs`：子查询 **148,584,854 行次** + 直接表 **45,406,490 行次**（共 **~1.94 亿行次**） | CH `logs`：**148 GB** `result_bytes`；MySQL 历史 `logs`：**206 GB** `result_bytes` | **基本全部泄露**。CH `logs` 拉取时间窗从 **2026-08-04 00:00 UTC 一直到 12-30**（含 `username`、`token_name`、`model_name`、`ip`、`quota`、`content` 错误内容等）。MySQL `official-logs.logs` 全表 1.459 亿行（时间跨度 **2026-05-03 15:20 至 2026-12-06 06:15**）被**整表搬走 1 遍以上**（累计 1.33 倍行数） |
| **⑤ 后台审计日志 `audit_logs`** | 直接拉 CH `new_api_logs.audit_logs` | **722,011 行次**（214 次成功查询，141 个源 IP） | ~1.2 GB | **完全泄露**（表总量仅 17.3 万行，被拉超 4 倍；含历史后台登录/改配 IP 与操作内容） |
| **⑥ 账单明细与月结账单 Excel** | (a) `mysql()` 拉 `jieapi-master-cn.billing_statement_lines`；(b) `s3(...)`/`url(...)` 拉内网 MinIO `19000/bill/statements/2026-10/...xlsx` | 账单明细行表：**52,939,463 行次**（表总量 2,353 万行，被拉 **2.25 遍**） | 账单明细行：**21.4 GB**；MinIO 文件共 118 个不同对象 URL（累计下载 12.34 MB） | **基本全部泄露**。`billing_statement_lines` 全表 2,353 万行被整表拉走。MinIO 侧确认下载了 2026-10 汇总账单 `summary-2026-10.xlsx`（131 KB）与约 115 个用户个人月结账单 `user-<uid>-<code>.xlsx`（33–66 KB），另有 1 个 `files/texts/*.crdownload` 文件（8.4 MB） |
| **⑦ 配额与性能统计、订单与套餐数据** | `mysql()` 拉 `quota_data`、`perf_metrics`、`top_ups`、`redemptions`、`options`、`coding_plan_*`、`subscription_pre_consume_records`、`system_tasks` 等 | `quota_data` 约 **250 万行次**、`perf_metrics` 约 **120 万行次**、`options` ~4,000 行次、`top_ups` ~1,076 行次、`redemptions` 少量、`coding_plan_usage_events` ~14.7 万行次、`coding_plan_reservations` ~7.4 万行次、`subscription_pre_consume_records` ~9.2 万行次 | 合计 ~1 GB | **大部分泄露**（含充值订单金额/支付方式/订单号、兑换码、套餐预扣与用户用量、系统 options 配置） |
| **⑧ MySQL 账号密码哈希表 `mysql.user` 与 `information_schema`** | `mysql('172.17.0.1:3306', 'mysql', 'user', ...)` 尝试读 MySQL 用户表，及 `information_schema.tables/columns` 摸表结构 | `mysql.user`：64 次查询，其中 27 次返回数据（共 215 行次；其余 36 次失败） | ~1 MB | **部分泄露**（部分查询成功返回了 `mysql.user` 部分列，需视为 MySQL 口令哈希同样泄露） |

---

## 三、不仅「拉」还「写」：攻击者写入生产 MySQL 的改动（重点）

攻击者利用 `mysql()` 的写能力（`INSERT INTO FUNCTION mysql(...)` 和 MySQL 引擎字典/表）尝试过写库：

1. **写入了 Root 超管后门账号 `zz21931x`（uid = 2001）**（**已于本次取证中彻底清除权限**）：
   - 写入 SQL 时间：`2026-12-30 07:57:09`（CH 日志 UTC `2026-12-29 23:57:09`），来源 IP `37.45.2.21`，`wrows = 1` 成功执行：
     `INSERT INTO FUNCTION mysql('172.17.0.1:3306', 'jieapi-master-cn', 'users', 'root', '***') (...) SELECT 'zz21931x', '<argon2id密码哈希>', ..., role=100, status=1, ...`。
   - 后续实际使用情况（审计日志铁证）：
     - **07:57 ～ 15:21 期间，从 99 个不同的海外代理 IP 登录成功 99 次**（建立 99 条 `user_sessions` 会话记录，无 API Token/PAT）。
     - **偷看渠道 Key**：在 08:07、11:00、11:09–11:10、13:17 多次调用 `POST /api/channel/:id/key`（成功绕过/完成了 `user.security_verify` 安全验证：11:09:32 日志 `Completed security verification`）。
     - **偷看用户 API Key**：15:18:47 `token.key_view_batch`（批量获取用户令牌 Key）、15:18:49 `token.key_view`。
     - **SSRF 内网探测**：15:19:55–15:21:02 高频调用 `POST /api/custom-oauth-provider/discovery`（探测内网 OAuth 地址）。
     - **自建自删测试渠道**：09:16–10:52 创建并反复更新 4 个名为 `zz-ssrf-*` 的临时渠道（ID 439、440、441、442，指向内网做 SSRF 测试），**攻击者自己在 09:48–10:52 已全部 `channel.delete` 删掉**，核对当前 MySQL `channels` 表已无任何 `zz-ssrf-*` 残留（全库渠道 ID 最大 438）。
     - **其他小改动**：08:10 `user.update` 修改了测试用户 ID 1979（`qa1331798566057`）；09:45 创建 2 张小额兑换码 `qa27615`（¥0.0002，09:45 后已于 10:15 自己 `redemption.delete` 删除）；15:14:37 用超管创建了普通用户 `qa43992v1`（uid=2004，额度 0、未使用）；02:01 另有探针普通用户 `zzprobe_9x2k`（uid=1996）。
2. **其他 MySQL 写尝试均失败或未生效**：
   - 尝试 `ALTER TABLE ... UPDATE password=... WHERE 1=0`（语法不支持，err=62 未执行）、`UPDATE quota=quota WHERE id=1979`（err=62 未执行）；
   - 6 条 `INSERT INTO FUNCTION mysql(..., 'users')` 中另外 5 条全是 `SELECT ... FROM numbers(0)`（**空集插入，实际写入行数 `wrows=0`**，仅用于测试 INSERT 权限是否通）。
3. **MySQL 系统库改动**：11-19 12:58 曾通过字典执行 `DELETE FROM mysql.ar3x_w2 ... ar3x_my`（清理攻击者自己建立的测试标记表，非业务表）。
4. **CH 后门命令执行记录**：攻击者实际执行成功的 shell 命令主要是 `id`、`id; hostname; pwd`、`id; hostname; ip addr ...`（查看容器身份与内网网段）以及通过 `ar3x_exec`（MySQL `LOAD_FILE`）读取 `/www/server/data/rbm-CHtj6dG6.err` 日志文件内容。CH 容器非特权（`Privileged=false`，无 `docker.sock` 挂载，只挂载了自己的数据卷），因此 shell 权限局限于 CH 容器内，不能直接执行宿主机 Docker 操作。

### 本次取证已一并完成的清理与验证（针对写入后门）
- **uid=2001 `zz21931x`**：已备份整行与 99 个会话记录后，执行事务更新为 `role=1`、`status=2`（禁用）、密码改为随机不可登录占位串、`access_token=NULL`、`auth_version` 从 1 提到 **11**、`remark` 标注封禁原因；删除其全部 `tokens`、`user_access_tokens`（PAT）、`user_sessions`（99 条）。
- **Redis 鉴权缓存同步失效**：按源码 `model/user_cache.go` 与 `model/user_auth_cache.go` 核对真实键格式后，删除缓存哈希 `user:2001` 并写入版本底线 `auth:user:version:{user:2001} = 11`（其余 2004、1996 同步处理）。
- **附带探针普通账号**：禁用 `qa43992v1`（uid=2004）与 `zzprobe_9x2k`（uid=1996）（设 `status=2`、作废密码、提 `auth_version`、删 token/session）。
- **全库超管审计**：遍历全部 MySQL 业务库 `role >= 10` 的账号，除既有超管（`uid=1 chatfire` 等）外无任何异常超管；用随机错误密码请求 `POST /api/user/login`（账号 `zz21931x`）实测返回 `{"success": false}`。

---

## 四、谁拉的（来源画像）

- **头号数据窃取源 `216.195.210.160`**（美国加州圣何塞，AS138997 Eons Data Communications）：拉走全量结果量的约 92%，既拉 MySQL 全表又拉 CH 日志，还用超管后门登录操作后台。
- **分布式代理下载池（约 2,800+ 个不同公网 IP）**：国家集中在巴西、土耳其、东南亚、中东、美国等，每个 IP 只发 1–2 个请求下载几百 MB 的 `new_api_logs.logs` 或 MinIO 账单 Excel，同时那 99 个超管会话也来自同一批代理池——属于**有组织的「代理池分布式拉数据 + 超管后台盗取 Key」团伙**，封单个 IP 完全无效。
- **独立脚本源 `103.15.34.35`**（东京 AS5065，`Go-http-client/1.1`）：今天 00:03–00:25 专门用 `base64Encode(key)` 拉取 `channels.key` 大 key 池（含单行超过 8,000 字符的多 key 池）。
- **受影响机器 `103.207.68.201`**（香港，在 jump 自家 SSH 资产清单里的 `ips-3`）：该机器既从 MinIO `19094` 拉 `files`，也通过 `39111` 拉了 `channels` 的 `SELECT *`（21 MB 全表含 key）！**需立即排查这台自家香港机器（`ips-3`）是否跑着被控的第三方程序或被同一团伙控制**。另外自有 `ai-prod`（154.40.45.22）在 04:39 跑过 `INSERT ... FROM numbers(0)` 权限测试——说明攻击者当时可能也在从 `ai-prod` 或借其出口测试（或对应用户自定义脚本），建议同样核查 `ai-prod` 上的可疑进程/脚本。

---

## 五、处置建议（按紧急度）

已完成的止血（封 39111、清后门、禁超管后门账号）只能阻止继续拉，**已经拉走的数据收不回来**。建议按以下清单做轮换：

1. **立即排查两台自有机器 `ips-3`（103.207.68.201）与 `ai-prod`（154.40.45.22）**：它们都出现了非本机标准的 `channels` 拉取 / `mysql()` 写测试，必须确认机器本身是否被入侵（root 密码、crontab、`/tmp` 脚本、可疑进程）。
2. **上游渠道 Key 池（最高优先级）**：5 个库（`jieapi-master-cn`、shadow、`official`、`ffire`、`oneapis`）的全部 `channels.key` 都应视为已泄露。优先轮换余额大的平台 Key（火山、DeepSeek、Moonshot、硅基、智谱等），协调上游批量作废重置；同时排查这些泄露 Key 是否正在被拿去刷量。
3. **用户侧令牌与账号凭据**：
   - 用户 `sk-` 令牌（`tokens.key`）：评估全量重置或在公告引导用户重置 API Key（涉及 jieapi.cn / chatfire.cn / ffire / oneapis 多站）。
   - `users.access_token`（legacy 面板访问令牌）：把非空的 `access_token` 全部置 NULL 或轮换，阻断旧式令牌劫持。
   - 密码哈希已泄露：强制管理员改强密码并开启二次验证；公告提醒复用密码的用户修改密码。`uid=1 chatfire` 密码与会话密钥（`SESSION_SECRET`）必须尽快轮换（`CRYPTO_SECRET` 不能动）。
4. **基础设施密码轮换（需短维护窗口同步改容器 DSN）**：ClickHouse `default` 密码、MySQL `root` 密码、Redis 密码、MinIO 密钥。
5. **合规与客户沟通预案**：本次泄露包含用户邮箱、余额、充值记录、2026-05 至 12-30 的消费日志（模型、令牌名、IP、错误内容）与月度账单 Excel，需提前准备合规评估与客户答复口径。

---

## 六、追加调查：横向扩散与「CH 只是存日志的，为什么能丢这么多数据」

### 1. 为什么 ClickHouse 只是存日志，却能被拉走 MySQL、Redis、MinIO 数据？

ClickHouse 只是**在业务架构里**承担日志库角色，但 ClickHouse **软件本身是一个全功能 SQL 服务器**：
1. `39111` 不是访问业务 API，而是把 ClickHouse 原生的 SQL 执行端口（HTTP 8123）原样代理到公网——任何会写 SQL 的人都能让它执行任意 ClickHouse SQL（只要知道 CH 的 `default` 密码）。
2. CH 内置了外部数据源表函数 `mysql()`、`postgresql()`、`redis()`、`url()`、`s3()`、`file()` 和 `Executable` 命令执行引擎。其中 `mysql('172.17.0.1:3306', ...)` 是**由 ClickHouse 进程自己发起一个 MySQL 客户端连接去连目标 MySQL**——攻击者只要输入泄露/爆破拿到的 MySQL `root` 密码，CH 就成了访问生产 MySQL 的跳板，然后把结果原样返回给攻击者。
3. 同理 `url()`/`s3()` 让 CH 去请求内网 MinIO，`file()` 和 `Executable` 字典/表让 CH 读写本地文件与执行 shell 命令。因为 CH `default` 是超级管理员（`access_management=1`），这些权限全部开放。

### 2. 同类配置在其他机器上也存在，且已被同一批人横向利用（本次追加只读发现，尚未处置）

追查到 `core-4` 收到的攻击请求里有些 `User-Agent` 是 `ClickHouse/26.9.1` 与 `ClickHouse/26.7.5`、来源 IP 是自家 `ai-prod`（`154.40.45.22`）和 `ips-3`（`103.207.68.201`），进一步上机只读排查发现：

- **`ai-prod` 上的 `newapi-for-bff-clickhouse`**（`0.0.0.0:9000` 直接映射公网，`default` 允许 `::/0`）：
  - 被外部 IP `204.76.203.144`（12-29 全天）、`216.195.210.160`（12-30 全天）直连利用，并在 `ai-prod` 本地通过 HTTP 访问 `39111` 等接口（4 次重复来自 Python/客户端连接池复用）；
  - 该 CH 内留有后门字典 `ar3x_d_*`、`artex_d` 等，建有 MySQL 映射库 `zz_db_fgx7sm`（映射本机生产 MySQL **`newapi-for-tasks`** 全库：channels、logs、users 等）、一个数据库名为 `../db_i19321` 的异常库；
  - 攻击者通过它读了本机 MySQL `performance_schema` 大量性能/错误日志（含 `error_log`），拉了 `newapi-for-tasks.system_tasks` / `tasks` 等数据；未发现拉空 `channels`/`tokens` 的记录（主要探测与拉 `system_tasks`、读 `performance_schema`）。
- **`ips-3` 上的 `clickhouse-newapi-dev`**（`0.0.0.0:9000` 映射公网；iptables 拦了非 `172.16/12` 访问 9000，但本机被控容器可经内网访问）：
  - 留有后门字典 `d_i19321`、`zz*` MySQL 映射库（`zz18673_my` 直接映射 MySQL 系统库 `mysql` 的权限表）；
  - **成功拉走过本机生产库 `oneapi-master.tokens` 表的 `id, user_id, key, status, remain_quota, used_quota`**（共 5,655 行次，12-21 与 12-30 均有 `SELECT *` / `SELECT key` 完整返回）；
  - 还拉了本机 MySQL `performance_schema`、`information_schema` 全量表结构列信息。
- **`ips-3` 上的 Java 应用 `chatfire-app`（`api.oneapis.cn` 后端，若依/RuoYi 框架，端口 `0.0.0.0:39200` 直接对公网开放）正被实时 RCE 控制中**：
  - 18:15–18:36 排查期间实时观察到，容器内 Java 进程正在以 **root** 身份执行攻击者脚本 `/www/wwwroot/backend/upload/zz51275/scan.sh`，并发十几个 `awk` 扫描 `/www/wwwroot/backend/logs/sys-user*.log`、`sys-info*.log`、`sys-error*.log`（每个文件约 600 MB），提取 **数据库口令（`jdbc:`/`password=`）、JWT（`eyJ`）、API Key（`sk-`、`ark-`、`AKIA`、`LTAI`）、`Authorization`/`Bearer`/`api_key`、`secret`/`token`** 到 `/www/wwwroot/backend/upload/zz51275/scan_out/` 目录；
  - 同一上传目录还有 `zz50820`、`zz51150`、`zz51152_audit`、`zz51163`、`zz51274`、`zz51451`（按顺序编号的任务目录），里面有对 `core-4` `39111`、`6379` 的内网连通测试脚本（`t1.sh`）、对 `users.access_token` 的尝试（`matrix.txt`）和 MySQL 测试；
  - **触发路径（高置信判断）**：nginx `api.oneapis.cn.conf` 里明明早在 `2026-12-07` 就加了 `# SECURITY-BLOCK-TOOLGEN` 拦截 `/tool/gen/` 与 `/ai/tool/gen/`（若依代码生成接口，历史上已被扫过并封过），但 nginx 日志里 18:15–18:26 **没有任何**对应 POST 请求——说明攻击者**完全绕过了 nginx，直接打容器映射在 `0.0.0.0:39200` 的公网端口**（若依 `/tool/gen` 或定时任务 RCE），所以封在 nginx 上根本没拦住。

### 3. 立即建议（待用户确认范围后执行）

- 第 3 项属于**正在发生的入侵行为**，强烈建议立即（无需重启服务，热生效）：
  - 在 `ips-3` 上通过 iptables `DOCKER-USER`（及 `INPUT`）将容器端口 **`39200`（`chatfire-app`）与 `9000`（ClickHouse）限制为仅 `127.0.0.1` 与内网网段**，阻断公网绕过 nginx 的访问；
  - 终止 `chatfire-app` 容器内正在运行的恶意 `scan.sh` / `awk` 进程，备份 `zz*` 目录取证后清除，并清理若依定时任务表里的恶意 `sys_job` 记录（防止应用重启后自动重跑）；
  - 收敛 `ai-prod` `newapi-for-bff-clickhouse` 与 `ips-3` `clickhouse-newapi-dev` 的 `default` 用户网络范围为 loopback + 内网，并在 `DOCKER-USER` 拒绝外部访问这两台机器的 CH `9000`。

