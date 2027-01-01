# P0-a ratio_sync 凭据外带与 SSRF 修复 0.0.474 上线与线上攻防 E2E 报告

- **上线时间**：2027-01-01 12:28–12:45（GMT+8）
- **目标站点**：`https://apiduo.cn`（`ai-prod` `154.40.45.22`，容器 `apiduo-cn`，编排 `/opt/apiduo-cn/docker-compose.apiduo-cn.yml`）
- **部署版本**：`0.0.473` → `0.0.474`（Git tag `apiduo-v0.0.474`，指向提交 `86bd7d7dc0cd01728c7ea95eb5aad14fc40e2ddd`，功能提交 `563daedf6`、合并提交 `ebaf45aad`）
- **CI 与镜像**：
  - GitHub Actions `Release (apiduo)` run `53087960269` **success**（含 `Relay SQL budget`、`Task log filter contract`、`MCP protocol tests`、`Marker coverage`、镜像构建与容器 Smoke test 全绿）。
  - GHCR 镜像 `ghcr.io/apiduo/apiduo:0.0.474`，registry digest `sha256:ef727555175b0a9658f157b80f0f96f1f92bf58c22ea07809812ee2386091313`，宿主机 image ID `sha256:26c68a5aa2417a2894fd8727f5ae8c1e9ba29066db48a4f422d60442dc4bf3bd`。

---

## 一、漏洞回顾与修复范围（OWASP ASVS v4.0.3 V4.2 / V4.3 / V12.6）

### 1. 原漏洞根因
上游 `FetchUpstreamRatios`（`POST /api/ratio_sync/fetch`，`RootAuth` + `option:write` PAT 可调）存在两个叠加缺口：
1. **渠道 Key 跨目标外带**：请求体 `upstreams[]` 允许调用方同时指定 `id`、`base_url` 与 `endpoint`。当 `endpoint == "openrouter"` 时，代码请求 `<base_url>/v1/models`，却把 `id` 对应数据库渠道的明文 Key 以 `Authorization: Bearer <key>` 附带上。把 `base_url` 换成攻击者服务器即可偷走任意渠道 Key（甚至非 OpenRouter 渠道 Key），完全绕过 0.0.423 上线的 `channel.key.read` proof、配额、会话 IP 绑定与 `/channel` 组 `ChannelCredentialEgressMiddleware`。
2. **裸 HTTP Client SSRF 与重定向泄露**：出站使用裸 `http.Transport`（无私网/元数据/非标准数字 IP 过滤、无 DNS rebinding 对端 IP 校验），跨 origin 302/307 重定向可能携带 `Authorization` 跳转，且 `timeout` 无上界。

### 2. 修复落点（最小合并面，保留上游 450 行解析逻辑零分叉）
| 文件 | 性质 | 内容 |
|---|---|---|
| `controller/apiduo_ratio_sync_guard.go` | 自有新文件 | 全部防护实现：PAT 拦截、OpenRouter 目标强绑定、强制 SSRF 拨号器、对端真实 IP 核对、重定向策略、客户端错误脱敏 |
| `middleware/apiduo_ratio_sync_routes.go` | 自有新文件 | `init()` 中将 `POST /api/ratio_sync/fetch` 的 PAT 规则覆写为 `accessTokenSessionRule`（保持路由规则表 key 唯一） |
| `controller/ratio_sync.go` | 上游文件 | 仅插入 **1 个标记块（13 行）**，在 `client` 构造后、goroutine 启动前接入 guard，并钳制 `req.Timeout <= 60` |
| `controller/ratio_sync_test.go` | 上游文件 | 既有 httptest 用例内插入 1 个块（4 行）显式 `t.Setenv("APIDUO_RATIO_SYNC_ALLOW_PRIVATE_UPSTREAM", "true")` |
| `controller/apiduo_ratio_sync_guard_test.go` | 自有新文件 | 10 个专项攻防回归测试（含 `-race` 通过） |

`.apiduo/merge-budget.txt` 已附理由更新为 `500/2458/28634/8964`（相对 0.0.473 基线 `files +2 / blocks +2 / added +17 / deleted +0`）。

### 3. 五道确定性防线
1. **凭据目标绑定**：`endpoint="openrouter"` 分支强制要求 `id` 对应渠道存在于数据库且 `type == ChannelTypeOpenRouter (20)`；非 OpenRouter 渠道传 `openrouter` 直接整批返回 **403 `CHANNEL_CREDENTIAL_TARGET_MISMATCH`**，不发任何出站请求。目标 `BaseURL` 只取数据库行 `GetBaseURL()`（空则用类型 20 默认官方地址），**完全忽略请求体 `base_url`**。
2. **PAT 双层拦截**：路由规则表与 handler 内部（`use_access_token == true`）双重拒绝一切 PAT（含 scoped PAT 与 legacy PAT），返回 **403 `AUTH_SESSION_REQUIRED`**；`GET /api/ratio_sync/channels` 的 `option:read` 权限不受影响。
3. **强制 SSRF 防护（不受后台全局开关影响）**：替换为强制 `ratioSyncProtectedDialContext` + 端口/协议/userinfo/非标准数字 IP（十进制、八进制、十六进制、短写）/IPv6 过渡地址（6to4、NAT64、IPv4-compatible）/IPv4-mapped IPv6 过滤；校验全部 DNS 解析结果（任一解析到私网即 fail-closed）并核对已建立 socket 的真实 `RemoteAddr()` IP（防 DNS rebinding）。即使后台关闭 `enable_ssrf_protection` 并开启 `allow_private_ip` 仍生效。仅保留显式环境变量逃生门 `APIDUO_RATIO_SYNC_ALLOW_PRIVATE_UPSTREAM=true`（生产默认关闭）。
4. **重定向防泄 Key**：最多 3 跳，每跳重新校验 URL 与 SSRF 策略（禁止跳内网/元数据）；只要链路携带 `Authorization`，一旦跨 scheme、跨 host:port 或跳往子域，立即返回 `http.ErrUseLastResponse` 停止跟随（修复 Go 标准库默认向子域转发 `Authorization` 的行为）。
5. **错误脱敏**：SSRF/网络拒绝对外统一返回 `Network connection failed or server not responding`（符合上游 `TestServiceOutagesHideConnectionDetails` 脱敏契约），不向前端泄漏内网 host/port，服务端记内部安全拦截日志；`timeout` 上限钳制为 60 秒。

---

## 二、本地测试与门禁记录
- **专项测试**：`go test ./controller/ -run 'TestP0a' -count=1`（10 个用例）全部通过，加 `-race` 重跑通过。
- **变异验证（Mutation Check）**：临时将 `ratio_sync.go` 中 guard 调用短路（模拟原始未防护代码）后运行 `TestP0a`，核心用例立即失败（明确观测到测试服务器收到 `Bearer sk-NON-OR-SECRET-...`）；恢复 guard 后全部通过，证明测试非假绿。
- **回归测试**：`./router/` 全量、`./middleware/` 鉴权/PAT 相关、`./mcp/` 全量、`TestPricingSync*`、`TestRatioConfig*`、`TestServiceOutagesHideConnectionDetails`、`TestEgress*`、`TestAccessToken*`、`TestAccessTokenRouteRulesCoverEveryDashboardRoute` 全部通过。
- **发布门禁**：`go vet ./controller/ ./middleware/`、`go run ./tools/markercheck`（0 遗留欠账）全部通过。

---

## 三、线上部署与健康检查
1. **官方脚本部署**：`/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.474`（自带 flock 防并发，只 `up -d --no-deps apiduo-cn`）执行成功，`LOG_READY_OK`。
2. **持久化同步**：`/opt/apiduo-cn/.env` 中 `APIDUO_IMAGE_TAG` 已同步为 `0.0.474`。
3. **健康与门禁**：
   - 容器状态 `healthy`、`restarts=0`，镜像 `ghcr.io/apiduo/apiduo:0.0.474`。
   - Docker healthcheck 首次跑 preflight 时处 `starting` 宽限期（`OK=43/WARN=0/FAIL=1`），转 `healthy` 后复跑达到 **OK=44 / WARN=0 / FAIL=0**。
   - `preflight.sh --log-ready`：`LOG_READY_OK`。
   - 公网 `https://apiduo.cn/api/status` 返回 `version=0.0.474`。
   - 部署与测试时间窗（12:20–12:59）nginx access log **5xx = 0**；应用日志无 `panic` / `fatal`。
   - 后续复跑 preflight 出现两条瞬态 WARN（均为外部并发压测导致，非本次修复引入）：① 并发会话在跑大量 `/v1` 测试时恰逢 P1-3 微批可见性窗口统计口径（近 1h 0 条 vs nginx 82 条）；② 控制台 P95 `1503ms`（阈值 `1500ms`，主机上并发 `qodercli` 压测任务拉高了延迟 3ms，随后 5xx 仍为 0）。

---

## 四、线上真实攻防 E2E（经公网外部监听器实测，8/8 全部通过）

### 测试设计原则（零触碰真实资产）
- **绝不使用 `uid=1`**（线上真实超管 username 为 `apiduo`，role=100）与任何真实付费渠道。
- 临时创建 2 个专用测试账号 `e2e_p0a_root_<rand>`（role=100）与 `e2e_p0a_user_<rand>`（role=1），各自独立会话；1 个带 `option:write,option:read` scope 的临时 PAT；2 个 `status=2`（停用，不承接流量）临时渠道（`e2e_p0a_ch_or` type=20、`e2e_p0a_ch_openai` type=1），Key 均为**非真实哨兵字符串**（`sk-e2e-p0a-or-sentinel-...` / `sk-e2e-p0a-oa-sentinel-...`）。
- 外部「攻击者/对照」监听器放在海外节点 `node-1`（公网 `189.24.93.121:8080`，8080 属默认 SSRF 允许 Web 端口，实测从 `apiduo-cn` 容器跨公网可达且监听器能记录每一个入站请求的路径与 `Authorization` 头）。
- 因此可以断言**网络层面的真实命中次数与凭据外带情况**，而不是只看 API 返回值。

### 测试结果明细
| # | 场景 | 实测结果 | 判定 |
|---|---|---|---|
| 0 | 预检：外部监听器从 `apiduo-cn` 可达、控制端点可用 | 正常连通 | **PASS** |
| 1 | 非 OpenRouter 渠道（type=1）传 `endpoint="openrouter"` + 目标地址 | **HTTP 403** `CHANNEL_CREDENTIAL_TARGET_MISMATCH`；`node-1` 收到请求数 **0**；响应不含 Key | **PASS** |
| 2 | OpenRouter 渠道库存 `BaseURL` 设为 `https://189.24.93.121:8443`（无服务监听），请求体恶意 `base_url` 指向可达的 `http://189.24.93.121:8080` | HTTP 200（目标不可达记为单源失败），攻击者提供的 `:8080` **收到 0 个请求**、未收到任何 Key，响应不含 Key（证明 `base_url` 被完全忽略、只用库存储地址） | **PASS** |
| 3 | 正向对照：库存储 `BaseURL` 恢复为 `http://189.24.93.121:8080`，请求体恶意 `base_url` 改成不存在的 `http://203.0.113.99:8080` | **HTTP 200**，`node-1` 在 `/v1/models` 收到 **1 次请求**，且携带的正是 `Bearer <or_sentinel>`；返回的 `prices` 中包含测试模型 `e2e-p0a-probe-model`，响应体不含 Key | **PASS** |
| 4 | 非 `openrouter` 同步路径 SSRF 攻击：回环 `http://127.0.0.1:39047`、云元数据 `http://169.254.169.254`、网关 MySQL `http://172.30.12.1:3306`、私网 Redis `http://10.255.0.1:6379`、十进制混淆 `http://2130706433:39047`、八进制混淆 `http://0177.0.0.1:39047` | **6/6 全部拦截**，返回统一脱敏错误 `Network connection failed`（不泄露内网 IP/端口） | **PASS** |
| 5 | Scoped PAT（持 `option:write` + `option:read`）调用接口 | `POST /api/ratio_sync/fetch` → **403 `AUTH_SESSION_REQUIRED`**；`GET /api/ratio_sync/channels` → **200** | **PASS** |
| 6 | 普通非 Root 用户（role=1）会话调用 | **HTTP 403**（`RootAuth` 拦截） | **PASS** |

**E2E 汇总：`8/8 PASS`（含清理核验项）。**

---

## 五、测试后清理与基线复核
- **精确按 ID / 固定测试前缀清理**：
  - 清理 2 个测试用户的 `user_sessions`、`user_access_tokens`、`logs` 记录、MySQL `users` 行（物理删除）及对应 Redis `user:<id>`、`auth:session:*` 会话缓存；
  - 清理 2 个临时渠道及 `abilities` 关联行（物理删除）；
  - 清理 ClickHouse `apiduo_cn_logs.logs` 与 `audit_logs` 中测试 `user_id` 及 `e2e_p0a_` 相关记录（`ALTER TABLE ... DELETE ... SETTINGS mutations_sync=1` 同步执行）。
  - 说明：首轮脚本联调时因误将 `audit_logs` 当成 MySQL 表（实际只在 ClickHouse）导致清理中途报错残留 2 个测试用户（id `262853`/`262854`），已立即精确按 ID 物理清除；第二轮脚本已将各清理语句解耦并在脚本外层加了兜底清理。
- **外部进程清理**：`node-1` 监听器已按精确 PID 终止，复核 `:8080` 端口已关闭（`Connection refused` / 无 LISTEN），`jump`、`ai-prod`、`node-1` 上的临时测试脚本与临时日志文件均已删除。
- **最终复核查询（全部归 0）**：
  - MySQL：`e2e_p0a%` 用户 **0**、渠道 **0**、`e2e_p0a_sid%` 会话 **0**、`e2e_p0a_pat` PAT **0**；
  - ClickHouse：`audit_logs` 与 `logs` 中 `e2e_p0a` 相关行 **0**；
  - 超管基线：当前 `role >= 10` 仅有原有账号 `id=1 username=apiduo role=100`（未新增超管、未修改 `uid=1`）。
  - 关于 `users` 表行数波动说明：测试期间线上同时有其他会话在跑 E2E/压测（出现 `pc_e2e_*`、`api_e2e_*`、`w5e2e_*` 等并发测试账号的建删与软删除），本次操作的所有删除均严格限定在 `username LIKE 'e2e_p0a_%'` 或本次精确创建的 `id` 集合内，与并发会话无交叉。
- 收尾 preflight `--log-ready` 为 `LOG_READY_OK`；全量 preflight 为 `FAIL=0`（P95 因并发压测擦边阈值产生 WARN，5xx 仍为 0）。

---

## 六、遗留与后续建议
1. **安全告警覆盖**：建议将 `ratio_sync.credential_target_blocked` / `ratio_sync.fetch_blocked`（action 字段）纳入堡垒机 `sec-watch` 的异常审计规则，非预期触发时推企业微信告警。
2. **其余 P0 缺口（本次未改代码，仍待排期）**：
   - **P0-b**：`/v1` 推理路径在 `TokenAuth` 之前无 IP 限流、不存在的 Key 无 Redis 负缓存（每次直打 MySQL），存在被代理池刷 401 打满主库的风险；
   - **P0-c**：`/api/uptime/status` 公开接口无缓存实时回源，且使用裸 `http.Client` 请求 `UptimeKumaGroups` URL（需 Root/`option:write` 先配置，再经公网匿名触发 SSRF/放大）；
   - **P0-d**：`TurnstileCheck` 只判 `success`，未校验 Cloudflare 返回的 `hostname` 与 `action`，且 token 通过 URL query `?turnstile=` 传递。
3. **Root 纵深防御（P1）**：Root 敏感操作 IP 白名单（非办公/堡垒机网段即使有密码+TOTP 也禁止取 Key/改安全设置/改 `base_url`）与渠道 Key 信封加密落库仍属后续迭代项。
