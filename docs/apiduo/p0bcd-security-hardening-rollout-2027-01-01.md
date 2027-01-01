# P0-b / P0-c / P0-d 安全对抗加固上线与预发隔离 E2E 报告（2027-01-01）

- **上线目标**：`https://apiduo.cn`（`ai-prod` `154.40.45.22`，容器 `apiduo-cn`）
- **代码合并**：P0-b/c/d 先以带 `[skip release]` 的 merge 提交（`2e46ceeaf`）合入 `origin/main`，并叠加 `sec-watch` 审计规则更新（`3bba34dc4`）。
- **发版顺序（按用户要求「先线上 E2E 再正式发版」）**：
  1. 在 `ai-prod` 本地基于合并后干净源码（仅写入临时 `VERSION=0.0.477-rc1` 于构建上下文，不入 git）构建预发布候选镜像 `apiduo-p0bcd-candidate:rc1`。
  2. 使用**完全隔离的数据基础设施**启动候选容器（容器名 `apiduo-cn-p0bcd-cand`，仅绑定宿主机回环 `127.0.0.1:39048`），线上正式容器与正式数据库零接触。
  3. 候选环境线上攻防 E2E 全部通过后销毁候选环境、DROP 临时库并清理临时镜像，随后推正式 Git tag **`apiduo-v0.0.477`** 触发官方 `Release (apiduo)` `MODE=tag` 流水线构建发布。

---

## 一、三项修复内容与设计边界

### 1. P0-b：`/v1` 认证前防刷与无效 Key 负缓存
- **负缓存**（自有文件 `model/apiduo_token_negative_cache.go` + `model/apiduo_token_state.go` 的 `readLiveToken`）：
  - 只对 `gorm.ErrRecordNotFound`（不存在的 Key）做负缓存，默认 TTL **30 秒**（Redis + 有界本地内存双层）；
  - 注册 GORM Create/Update/Delete 回调，新 Key 创建或变更时**立即清除**负缓存标记（攻击者预先探测某 Key 为负不会导致用户新建后等待 TTL）；
  - 禁用/欠费/过期但存在的 Key **不写负缓存**（充值或启用后即时恢复）。
- **认证前 IP 防刷**（`middleware/apiduo_security_ingress.go`，经 `middleware/i18n.go` 在全局中间件链挂载，先于所有 `TokenAuth`）：
  - 仅作用于 `TokenAuth` 保护的推理路径（`/v1*`、`/v1beta*`、`/mj/*`、`/api/usage/token/` 等），不影响网页会话登录与后台 `/api/user/*`；
  - 按 IP 统计 **401 凭证失败次数**，默认 5 分钟满 **40 次**封禁 **15 分钟**（可用 `APIDUO_TOKEN_FAIL_*` 环境变量调整），同时有单 IP 每分钟准入速率兜底；
  - **不泄露封禁信号**：封禁 IP 的未知 Key 请求返回与正常 TokenAuth **完全一致的 401 `Invalid token`**（不返回 429），且不再进入 `TokenAuth`、不查库、不写错误日志；
  - **NAT 邻居防误伤**：被封 IP 上的请求若携带热缓存中经验证的有效 Key（`model.IsEnabledTokenCacheHit`，严格校验缓存 MAC + `QuotaEpoch`，只读缓存不查 DB），**照常放行**。

### 2. P0-c：`/api/uptime/status` 缓存、合并回源与强制 SSRF
- 自有文件 `controller/apiduo_uptime_guard.go` 通过 `init()` 注册到全局中间件直接应答，上游 handler 不再执行，原响应 JSON 结构完全兼容。
- **防放大**：按 `UptimeKumaGroups` 配置内容哈希缓存 **30 秒**，`singleflight` 合并并发回源，最多 4 个分组并发槽位。
- **强制 SSRF**：只允许多个 Web 端口（默认 80/443/8080/8443）、禁 `userinfo`、拦截私网/回环/链路本地/云元数据 `169.254.169.254`/非标准数字 IP（十进制/八进制/十六进制）/IPv6 过渡地址内嵌私网，校验所有 DNS 解析结果并核对 TCP 连接真实对端 IP（防 DNS rebinding），逐跳重定向重新校验；`slug` 白名单字符（禁 `../` 与 `?` 注入）；单上游响应上限 **2 MiB**，超时不泄露内网 host/port。逃生门 `APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM` 默认关闭。

### 3. P0-d：Turnstile `hostname` 校验与 token 传输脱敏
- **hostname 强校验**（`middleware/turnstile-check.go` + 自有 `middleware/apiduo_turnstile_guard.go`）：
  - Cloudflare 返回 `hostname` 必须属于受信集合；受信集合**仅取自数据库 Root 配置的 `ServerAddress` 主机名 + 显式环境变量 `APIDUO_TURNSTILE_ALLOWED_HOSTNAMES`**。
  - **绝不信任 `Host` 或 `X-Forwarded-Host` 请求头**（攻防测试中实测这两个头可伪造，已在测试中堵死）；仅当 `ServerAddress` 未配置时兼容回退到 `c.Request.Host`。
  - 生产密钥（`0x4AAAA...`）若缺少 `hostname` 字段也拒绝（仅公开测试密钥/测试桩允许）。
- **token 传输脱离 URL**：
  - 后端按优先级读取 `X-Turnstile-Token` Header → 已剥离到 context 的 query token → JSON body `turnstile` 字段（并从下游 body 移除）→ 原始 query 兜底；在最早期同时清理 `Request.URL.RawQuery` 和 `Request.RequestURI`。
  - 前端在 `web/src/lib/http-client.ts` 统一 axios 拦截器中把 `params.turnstile` 和 URL 中的 `?turnstile=` 转写到 `X-Turnstile-Token` Header，业务调用文件零改动，nginx access log 不再记录明文 Turnstile token。

### 4. sec-watch 巡检联动
- 仓库 `deploy/security-watch/watch.py` 新增对 `ai-prod` ClickHouse `apiduo_cn_logs.audit_logs` 中 `ratio_sync.credential_target_blocked`（CRITICAL）与 `ratio_sync.fetch_blocked`（HIGH）的 5 分钟巡检。
- 已同步部署至堡垒机 `jump:/opt/apiduo-sec-watch/watch.py` 与 `config.json`（原文件均已备份 `.bak-pre-ratiosync`），`--dry-run` 实测无误报、耗时 4.5 秒。

---

## 二、候选环境隔离线上 E2E（正式发版前执行，13/13 通过）

### 隔离方式（生产正式库零触碰）
- **临时 MySQL 库**：`apiduo_p0bcd_e2e`（候选容器自建表与后台任务，不占用生产 `system_task_locks` leader）。
- **临时 ClickHouse 库**：`apiduo_p0bcd_logs`。
- **独立 Redis 逻辑库**：DB **15**（生产使用 DB 0，已事先核实仅 `db0` 有键）。
- **网络**：候选容器仅映射 `127.0.0.1:39048`，不经 nginx 暴露。
- **Turnstile 桩**：独立临时 sidecar 容器（`python:3.12-alpine` 跑自签 HTTPS 服务），候选容器以 `--add-host challenges.cloudflare.com:<sidecar_ip>` 指向它并通过 `SSL_CERT_FILE` 信任该证书，实现真实 TLS + HTTPS POST `siteverify` 验证。

### 实测结果（13/13 PASS）
| 编号 | 测试场景 | 候选环境实测结果 | 判定 |
|---|---|---|---|
| P0-d-1 | Cloudflare 返回 `hostname=evil.example.com` 的跨站 token，经 `X-Turnstile-Token` 调用登录 | 返回 `"Turnstile verification failed, please refresh and try again!"`，未进入登录逻辑 | **PASS** |
| P0-d-2 | 伪造 `Host: evil.example.com` + `X-Forwarded-Host: evil.example.com` 重放跨站 token | 同样被 Turnstile hostname 校验拒绝 | **PASS** |
| P0-d-3 | 设置 `ServerAddress=https://apiduo.cn` 后，`hostname=apiduo.cn` 的 token 经 `X-Turnstile-Token` 调用登录 | 通过 Turnstile（返回正常的账号密码错误而非 Turnstile 失败） | **PASS** |
| P0-d-4 | 兼容路径 `?turnstile=` query token（经 context 剥离） | 通过 Turnstile 校验（未被识别为空 token，未失败） | **PASS** |
| P0-d-5 | JSON body 中携带 `"turnstile"` 字段 | 通过 Turnstile 校验且 token 从下游 body 移除 | **PASS** |
| P0-c-1 | 匿名连续 40 次请求 `/api/uptime/status` | 全部 HTTP 200 `success:true`，总耗时 **0.067s** | **PASS** |
| P0-c-2 | `UptimeKumaGroups` 设为 `169.254.169.254`、`127.0.0.1:39047`、`10.0.0.1:3306`、十进制 `2130706433` | 4 个目标全部返回空 monitors、响应不泄露内网 IP、后端不向内网拨号 | **PASS** |
| P0-b-1 | 合法 API Key 请求 `/v1/models` | **HTTP 200** | **PASS** |
| P0-b-2 | 同一个不存在的 Key 连续请求 30 次 | 30/30 全部统一 **HTTP 401**，总耗时 **0.103s**（负缓存吸收） | **PASS** |
| P0-b-3 | 单 IP 连续 55 个随机 Key 暴力猜解后，再发未知 Key + 热缓存合法 Key | 暴力请求全 401；封禁后未知 Key 仍返回统一 **401**（不给 429 区分反馈），同一 IP 下热缓存合法 Key 返回 **200**（NAT 不误伤） | **PASS** |
| P0-b-4 | 被封 IP 访问非 Token 端点 `/api/status` | **HTTP 200** 正常 | **PASS** |
| P0-a 回归 1 | 合并后镜像中非 OpenRouter 渠道传 `endpoint="openrouter"` | **HTTP 403 `CHANNEL_CREDENTIAL_TARGET_MISMATCH`** | **PASS** |
| P0-a 回归 2 | 合并后镜像中 `option:write` PAT 调 `/api/ratio_sync/fetch` | **HTTP 403 `AUTH_SESSION_REQUIRED`** | **PASS** |

### 候选环境销毁核验
- `docker rm -f` 删除候选容器与 TLS 桩 sidecar，`docker ps` 检查 `p0bcd` 容器为 **0**；
- MySQL `DROP DATABASE IF EXISTS apiduo_p0bcd_e2e` 后查询 `apiduo_p0bcd%` 为 **0**；
- ClickHouse `DROP DATABASE IF EXISTS apiduo_p0bcd_logs` 后查询为 **0**；
- Redis 仅对 DB **15** 执行 `FLUSHDB`（复核 DB15 keys=0），**生产 DB0 键数完好未动**；
- 删除候选镜像 `apiduo-p0bcd-candidate:rc1`、临时构建目录 `/tmp/p0bcd-rc-build`、TLS 临时目录与全部临时脚本。

---

## 三、合并预算与本地门禁记录
- `.apiduo/merge-budget.txt` 更新为 **`502/2462/28683/8967`**（相对基线 `500/2458/28634/8964` 增量 `+2/+4/+49/+3`，附理由）。未向任何已超 3 块的上游文件新增标记块（`auth.go` / `api-router.go` / `relay-router.go` 零改动）。
- `go run ./tools/markercheck` 通过（0 遗留欠账）；`go vet` 通过。
- 本地 `TestRelaySQLBudget`、Turnstile `auth_email_test.go` 13 场景、`TestServiceOutagesHideConnectionDetails`、`middleware/` 全量、P0-a/b/c/d 专项（含 `-race`）与变异验证全部通过；前端 vitest 15/15 通过、`tsc -b` 0 错误。
