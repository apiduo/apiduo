# P0-f / P0-g / P0-e 安全加固上线报告（2027-01-01）

## 1. 范围与背景

继 P0-a（`ratio_sync` 凭据外带，0.0.474）和 P0-b/c/d（`/v1` 认证前防刷与负缓存、`/api/uptime/status` SSRF 与缓存、Turnstile hostname 与 Header 传输，0.0.477）之后，本轮按「先合 `origin/main`（`[skip release]`）→ 隔离候选容器做线上 E2E → E2E 通过后正式发版」的纪律落地最后三项加固：

- **P0-f（高敏信任锚二次验证，防持久化后门）**：针对 12-29「Root 会话 + TOTP 失陷」场景，封堵被盗会话或 `option:write` PAT 篡改信任锚实现长期控制的路径。
- **P0-g（代理池分布式扫 Key 令牌桶）**：补足 P0-b 对「大量 IP × 少量随机 Key」分布式慢速喷洒的盲区。
- **P0-e（OAuth/OIDC token 交换与 userinfo 出站 SSRF 与跨源 307 防泄密）**：`oauth/generic.go` 与 `oauth/oidc.go` 原先使用裸 `http.Client`，token 端点收 `client_secret`、userinfo 端点带 `Authorization`，存在盲 SSRF 与跨源重定向泄露风险。

## 2. 设计与合并预算

- 代码合并提交：`b66a37cab`（merge into main，带 `[skip release]`，先合入未触发发版）。
- 正式 tag：`apiduo-v0.0.479`。
- `.apiduo/merge-budget.txt` 更新为 **`502/2466/28702/8971`**（基线 `502/2462/28690/8967`，`files +0 / blocks +4 / added +12 / deleted +4`），已附理由，`markercheck` 通过（0 遗留欠账）。
- 上游文件仅 `oauth/generic.go`、`oauth/oidc.go` 各加 2 个小块（各 1→3 块，满足 ≤3 约束），在 `client.Do(req)` 处改调 `doProtectedOAuthHTTPRequest(&client, req)`。
- `controller/option.go`、`controller/custom_oauth.go`、`router/api-router.go`、`router/apiduo_routes.go`、`web/src/lib/http-client.ts` 等已超 3 块或不想膨胀的上游文件 **0 改动**：
  - 信任锚预检在 `middleware/SecurityIngressGuard`（挂在 `I18n()` 内、所有路由前）执行；
  - `POST /api/apiduo/security/trust-stepup` 通过自有 `init()` 追加到 `apiduoModules` 注册表；
  - 前端 axios 拦截器由挂载在自有 `AuthenticatedSurfaceLayout` 上的 `TrustStepUpBridge` 动态注册/注销。

### 2.1 P0-f 信任锚二次验证细则

- **触发条件（仅在值真正变化时触发）**：
  - `ServerAddress`、`WeChatServerAddress`；
  - GitHub / LinuxDO / 微信 / Telegram OAuth 凭据与开关；
  - `oidc.*` 全部字段；
  - `PasswordLoginEnabled`、`PasswordRegisterEnabled`、`RegisterEnabled`、`TurnstileCheckEnabled`、`TurnstileSecretKey`；
  - SMTP 服务器/端口/账号/Token/发件人/`SMTPInsecureSkipVerify`；
  - 支付收款地址与密钥（易支付、Stripe、Creem、Waffo 等）与 `OfficialPayment*`；
  - 自定义 OAuth Provider 的新增/修改/删除（`/discovery` 探测与 GET 读取不拦）。
- **PAT 隔离**：
  - PAT（含 `option:write`）仍可正常修改普通业务配置（符合 CONVENTIONS「给 Agent 管」原则）；
  - PAT 修改信任锚返回 403 `TRUST_STEPUP_PAT_FORBIDDEN`；
  - PAT 不能调用签发接口获取 step-up token。
- **令牌特性**：
  - 支持 2FA（TOTP/备份码）与当前密码两种方式（密码按开关支持 RSA/AES 加密传输）；
  - 5 分钟 TTL，绑定用户 ID、`SessionID`、`UserAuthVersion`、`SessionVersion` 及精确变更内容哈希（`kind` + `payload_hash`）；
  - 单次核销：Redis `SET NX` 占用 + 成功后写 `used` 键、业务失败自动释放占用（避免用户因参数校验失败白做一次二次验证）；无 Redis 时降级进程内有界内存表。
  - 留空不回显的密钥字段（`Token`/`Secret`/`Key` 结尾）视为「保留原密钥」，不误触发弹窗。
- **前端体验**：`TrustStepUpBridge` 捕获 403 `TRUST_STEPUP_REQUIRED`，弹出二次验证对话框（2FA/密码切换 + 变更字段列表），验证通过后自动携带 `X-Trust-StepUp-Token` 重试原请求；串行队列避免并发弹窗重叠。

### 2.2 P0-g 未知 Key 令牌桶细则

- 仅对**未命中正缓存（warm cache）的未知 Key**生效：
  - 单 IP 未知 Key 速率上限默认 **30 次/分钟**（环境变量 `APIDUO_TOKEN_IP_RATE_MAX_PER_MIN` 可调），超出返回 429 + `Retry-After`；
  - 全局未知 Key 预算默认 **80 次/秒**（`APIDUO_UNKNOWN_TOKEN_GLOBAL_PER_SEC` 可调），超出返回 429 + `Retry-After`，不进入 `TokenAuth`、不查 MySQL、不写消费日志；
  - 已知有效 Key（正缓存命中）完全不受上述两道速率限制影响，正常生产高并发流量不受影响。
- 原 5 分钟 40 次 401 失败封禁与负缓存保留不变。

### 2.3 P0-e OAuth 出站保护细则

- 每次连接前强制校验 scheme（http/https）、禁止 userinfo、限制 Web 端口（默认 80/443/8080/8443，与企业 OIDC `fetch_setting.AllowedPorts` 对齐）、拦截私网/回环/链路本地/云元数据、非标准数字 IP（十进制/十六进制/八进制/短写）、IPv6 过渡段（6to4/NAT64/IPv4 兼容）内嵌私网；
- 域名解析全部 IP 校验（任一私网 IP 直接 fail-closed）并直接拨号校验后的 IP、核对已连接 socket 对端 IP；
- 不使用环境代理（`Proxy: nil`）；
- 重定向最多 3 跳且逐跳过 SSRF 校验；**只要跨 origin、跨子域或 HTTPS 降级 HTTP，立即 `ErrUseLastResponse` 停止跟随**，杜绝 307 重放 POST body 里的 `client_secret` 或转发 `Authorization`。
- 自建内网 OIDC 如确有需要，只能显式设置 `APIDUO_OAUTH_ALLOW_PRIVATE_UPSTREAM=true`（默认关闭）。

## 3. 测试与发版前线上隔离 E2E 证据

### 3.1 单元与门禁测试（全部通过）

- Go 新增专项：
  - `service/apiduo_trust_stepup_test.go`（PAT 身份禁签禁用、context 哈希稳定性）
  - `middleware/apiduo_trust_stepup_test.go`（普通 option 放行、未变化值放行、留空密钥不误判、PAT 普通可改信任锚禁改、单次核销、篡改 payload 拒绝、业务失败释放占用、批量与自定义 OAuth 保护）
  - `middleware/apiduo_security_ingress_test.go::TestP0g*`（分布式多 IP 扫 Key 超全局阈值被 429 截断且不到达 TokenAuth，热缓存合法 Key 不受影响）
  - `oauth/apiduo_outbound_guard_test.go`（14 种 SSRF 载荷零 TCP 拨号、跨源 307 不泄露 client_secret 与 Bearer、同源重定向正常完成、OIDC 同样受保护）
- **变异测试**：临时关闭信任锚 guard、全局令牌桶、OAuth URL 预检或 `oauthSameOrigin` 时，对应测试立即失败；恢复后全绿。
- `-race`：P0-a/b/c/d/f/g/e 专项测试全部通过。
- 发版门禁：`TestRelaySQLBudget`、`TestTaskLogFilter`、`TestAccessTokenRouteRulesCoverEveryDashboardRoute`、`TestAccessTokenVerificationScopesAreAllListed`、`./mcp` 全部通过；`go vet` 通过。
- 前端 vitest：`trust-stepup.test.ts` 4/4、`turnstile-header-transport.test.ts`、`email-delivery.test.tsx` 全部通过；`tsc -b` 0 错误。

### 3.2 正式发版前隔离候选环境线上 E2E

- 候选镜像：`apiduo-p0efg-candidate:rc1`（在 `ai-prod` 本地由合并提交 `b66a37cab` 源码构建，版本号 `0.0.479-rc1`）。
- 隔离环境：独立 MySQL 库 `apiduo_p0efg_e2e`、独立 ClickHouse 库 `apiduo_p0efg_logs`、独立 Redis DB14、仅绑定 `127.0.0.1:39049`。生产库与线上正式容器零接触。
- 结果：**17/17 全部通过**：
  - P0-f 12 项（PAT 普通配置 200、PAT 改信任锚 403 `TRUST_STEPUP_PAT_FORBIDDEN`、Root 无 token 403 `TRUST_STEPUP_REQUIRED`、错密码拒签、PAT 禁签、正确密码签发、篡改 payload 拒、正确变更落库、真重放拒绝、自定义 OAuth 创建拦截、批量含信任锚拦截、2FA 码签发成功）；
  - P0-g 1 项（单 IP 45 个随机 Key 触发 30 个 401 + 15 个 429 `Retry-After`）；
  - 回归 2 项（PAT 调 ratio_sync 403、匿名 `/api/status` 200）；
  - P0-e 真实回调 1 项（Root 经 step-up 创建指向容器回环 `127.0.0.1:39999` 的自定义 OAuth Provider，发起 OAuth 拿真实 `flow_token` 触发回调，确认进入 `ExchangeToken` 后返回脱敏错误，回环监听器收到 **0 次请求**、未泄露 `client_secret` 与内网 IP）。
  - 注：首轮 P0-e 验证曾因脚本未给 `oidc.client_id` 带 step-up 导致 OIDC 未启用，出现「监听器 0 命中」的假绿；已通过上述「真实自定义 OAuth 回调进入 ExchangeToken」方式完成严格复验。
- 测后彻底清理：候选容器与监听器容器删除，临时 MySQL/ClickHouse 库 DROP，Redis DB14 FLUSHDB（复核 keys=0，生产 DB0 正常未动），临时镜像与构建目录全部删除。

## 4. 正式部署与上线后复核

- **CI 构建**：GitHub Actions `Release (apiduo)` run `53103280041` **success**（含 `Relay SQL budget`、`Task log filter contract`、`MCP protocol tests`、`Marker coverage`、`Smoke test image` 全部通过）。tag `apiduo-v0.0.479`。
- **部署方式**：经 jump 在 `ai-prod` 执行官方 `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.479`，仅重建 `apiduo-cn`，自带 `LOG_READY_OK`；镜像 digest `sha256:a6e332e50540a5a67731960a40a03dd760f2be88d550a3f9ac3f5a83252fc304`；`/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG` 同步为 `0.0.479`。
- **上线后健康状态**：
  - 容器 `image=ghcr.io/apiduo/apiduo:0.0.479`，状态 `healthy`、`restarts=0`；公网 `/api/status` 返回 `version=0.0.479`；`LOG_READY_OK`。
  - 近 1500 行 nginx access log **5xx = 0**，容器日志无 `panic`/`fatal`。
  - preflight 为 `OK=42 / WARN=1 / FAIL=0`：唯一 WARN 为「近 10 分钟无匹配的非 /v1 非静态采样请求」，已核实为低峰期现象（站点今天下午每小时真实消费仅 4–14 笔，最后一笔消费发生在 13:40:31，早于 14:57 部署），非部署异常，5xx 为 0。
- **生产实测 P0-g 生效**：从宿主机向 `https://apiduo.cn/v1/models` 连发 36 个各不相同的随机 Key，精确返回 **30 个 401 + 6 个 429**（单 IP 未知 Key 速率阈值 30/min 生效，证明生产 Redis 与中间件链已生效）。
- **清理复核**：候选容器与回环监听器容器全部删除，临时 MySQL 库 `apiduo_p0efg_e2e` 与 ClickHouse 库 `apiduo_p0efg_logs` 已 DROP（残留查询为 0），Redis DB14 已 FLUSHDB（复核 keys=0，生产 DB0 未动），临时镜像与构建文件已全部删除。

## 5. 遗留建议（本轮未做）

- 站点 DNS 直连源站 `154.40.45.22`（未套 CDN/WAF 边缘层），源站 443 可被公网直连绕过前置 CDN 层；建议后续上 CDN 并配置安全组仅允许 CDN 回源段。
- `channels.key` 仍为明文存储；由于多 Key CAS（`WHERE key = ...`）与内存缓存耦合较重，不建议用裸 GORM 钩子硬上透明加密，后续应走独立密钥信封方案并灰度验证。
