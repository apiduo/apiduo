# 三层定时巡检上线与 apiduo P0 安全对抗代码落地记录（2026-12-30）

## 一、交付总览

| 交付项 | 状态 | 位置 / 影响范围 |
|---|---|---|
| 第 2 项：三层定时巡检 + 企业微信告警 | **已上线运行**（cron 自动触发已验证） | 堡垒机 `jump`：`/opt/apiduo-sec-watch/`、`/usr/local/sbin/apiduo-sec-watch-run.sh`；源码同步入库 `deploy/security-watch/` |
| 第 3 项 P0-1：渠道 Key 防批量拖库保护 | **本地代码完成，测试全过**（未 push、未发生产） | `service/apiduo_channel_key_guard.go` + 中间件挂接 |
| 第 3 项 P0-2：OAuth Discovery SSRF 强制防护 | **本地代码完成，测试全过**（未 push、未发生产） | `service/apiduo_protected_url_fetch.go` + `controller/custom_oauth.go` 挂接 |
| 第 3 项 P0-3：日志写库前密钥强脱敏 | **本地代码完成，测试全过**（未 push、未发生产） | `model/apiduo_log_secret_redact.go` + 自有文件 `model/log_final.go` 挂接 |

---

## 二、三层定时巡检上线明细（已在 jump 生效）

### 1. 企业微信告警通道
- 复用现有 `APIDUO_ALERT_WECOM_KEY`（从 `ai-prod:/etc/apiduo-cn-alert.env` 读取复制到 `jump:/etc/apiduo-sec-watch.env`，文件权限 `0600`，密钥未写入任何仓库文件或报告）。
- 连通测试消息、上线通知消息均发送成功（企业微信 API 返回 `errcode=0, errmsg=ok`）。

### 2. 定时任务（jump `crontab -l` 当前生效）
```cron
#apiduo-sec-watch: sec-watch layer 1 audit (every 5 min)
*/5 * * * * /usr/local/sbin/apiduo-sec-watch-run.sh audit
#apiduo-sec-watch: sec-watch layer 2 external port probe (every 15 min)
*/15 * * * * /usr/local/sbin/apiduo-sec-watch-run.sh ports
#apiduo-sec-watch: sec-watch layer 3 full fleet deep baseline (daily 03:30 CST)
30 3 * * * /usr/local/sbin/apiduo-sec-watch-run.sh deep
```

### 3. 防误报设计与实测验证
- **审计与超管基线（`audit`）**：
  - 基线：4 个业务库 `role>=10` 超管清单（`core-4` 3 套库 + `core-1` 1 套库）、ClickHouse 后门字典/外部映射库/开放 `::/0` 账号（基线全为 0，一旦非 0 立即 CRITICAL）。
  - 阈值：非可信网段（默认放行 `117.88.0.0/16` 办公段、`47.238.246.16` 堡垒机及内网网段，可在 `config.json` 的 `trusted_admin_cidrs` 配置）来源 IP 取渠道 Key **≥1 次即 CRITICAL**；同一 IP 10 分钟内取不同渠道 ≥8 个或总次数 ≥15 次（即使可信段内也告警）；批量查看 Token Key 超阈值；二次验证 10 分钟失败 ≥12 次告警。
  - 告警冷却：CRITICAL 30 分钟、HIGH 1 小时（按告警指纹去重，避免刷屏）。
- **外部端口探测（`ports`）**：
  - 从**不在白名单内的海外机器**（`node-1`、`node-7`）发起 TCP connect 探测全部 21 个公网 IP × 83 个端口。
  - **按探测源 IP 分开维护基线**（因机房 ACL 对不同来源线路策略不同）。
  - **连续两轮确认**（间隔 15 分钟，共需两次独立探测均见新端口）才发告警，排除单次 SYN 丢包/瞬时抖动误报。
- **每日深度基线（`deep`）**：
  - 覆盖 21 台主机（含 jump），每项采集超时限制在 10 秒内，10 并发执行，全量一轮约 6 秒。
  - 比对 SSH 公钥指纹（任何新增/删除公钥直接 CRITICAL）、非回环监听端口、Docker 特权/`docker.sock` 挂载/非回环端口映射、nginx `proxy_pass` 指向 `8123/9000/3306/6379` 等数据库端口、ClickHouse 字典与外部引擎对象、`ld.so.preload`、可疑进程与 cron。
- **实测结果**：
  - 三种模式首次真实运行 **0 误报**；之后 cron 已自动触发（`19:40`、`19:45`、`19:50`、`19:55` 日志确认），执行耗时 `audit` 约 3s、`ports` 约 39s、`deep` 约 6s。
  - 阳性告警演练（dry-run）验证：当非可信 IP 在 10 分钟内拉取 12 个不同渠道 Key 时，规则正确触发 CRITICAL，且冷却窗口正确抑制重复告警。
- **正常运维变更后需重建基线**：例如你自己新增了超管账号、开放了正式新端口后，在 `jump` 执行对应模式的 `--rebaseline` 命令即可更新基线（命令见 `deploy/security-watch/README.md`）。

---

## 三、apiduo P0 代码改造设计细节（本地已完成）

### 1. 渠道 Key 防批量拖库保护（`channel-key-guard`）
**落点与执行顺序**（严格遵守「proof 验证优先于会话存在性/IP 报错，避免侧信道枚举」原则）：
1. `SecureVerificationRequired`（`middleware/secure_verification.go`）在**消费一次性 proof 前**调用 `service.CheckChannelKeyViewQuotaPrecheck`：
   - 只读检查当前 `user_id` 滑动窗口配额是否已超限（Redis Lua 原子脚本计数，Redis 不可用时回退进程内内存窗口，**绝不因 Redis 故障而放开限制**）。
   - 超限返回 **HTTP 429 `code=CHANNEL_KEY_QUOTA_EXCEEDED`**，**不消费用户的 proof**（用户不需要重新算 TOTP）。
2. 上游原逻辑 `RequireSecurityProof` 照常验证 proof 真伪、单次消费、scope 与 `channel_id` 绑定（防重放返回 `SECURITY_PROOF_CONSUMED`）。
3. proof 通过后再调用 `service.CheckChannelKeyViewIPAfterProof` 做**会话 IP 一致性校验**：
   - 查询会话表（`model.GetUserSessionCached`）获取登录时 IP，与当前请求 `c.ClientIP()` 比对（`ClientIP` 已受项目 `TRUSTED_PROXIES` 可信代理配置保护，内网 nginx 反代下取真实客户端 IP）；
   - 允许同一 IPv4 `/24` 子网（兼容运营商 NAT 正常抖动）或 IPv6 `/64` 前缀；**跨网段（如切到 Tor 出口或境外代理）直接返回 HTTP 403 `CHANNEL_KEY_IP_MISMATCH`**；
   - PAT（`pat:` session）由 PAT 自身的 `allow_ips` 列表和 scope 控制，跳过会话 IP 比对。
4. handler 成功返回 HTTP 200 后（`defer` 中判断 `c.Writer.Status() == http.StatusOK`）调用 `CommitChannelKeyViewQuota` 记入用户配额。

**默认配额与可调环境变量**（无需改 `options` 表，不污染全局配置）：
| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `APIDUO_CHANNEL_KEY_QUOTA_WINDOW_SEC` | `300`（5 分钟） | 滑动窗口长度（秒） |
| `APIDUO_CHANNEL_KEY_DISTINCT_LIMIT` | `10` | 窗口内最多查看的不同渠道数 |
| `APIDUO_CHANNEL_KEY_CALL_LIMIT` | `15` | 窗口内最大取 Key 成功次数 |
| `APIDUO_CHANNEL_KEY_IP_BIND_ENABLED` | `true` | 设为 `"false"` 可临时关闭会话 IP 一致性检查（保留配额） |

> 注：用户日常在前端点 1~2 个渠道查看 Key 完全不受影响；单窗口 10 个不同渠道的限额对正常人工运维绰绰有余，但能彻底阻断 12-29 那种半小时脚本拉完 167 个渠道的拖 Key 行为。

### 2. OAuth Discovery SSRF 强制防护（`admin-url-ssrf-guard`）
- **位置**：`controller/custom_oauth.go` 的 `FetchCustomOAuthDiscovery` 改调 `controller/apiduo_oauth_discovery_guard.go` 的 `fetchDiscoveryURLSafe`，底层使用 `service.FetchProtectedAdminHTTPResponse`。
- **与普通 SSRF 保护 client 的关键区别**：即使后台设置里关闭了 `fetch_setting.enable_ssrf_protection`（全局 SSRF 开关），**本接口仍强制启用严格防护**（超管填 discovery URL 属于服务端代探测场景，必须默认防内网）。
- **防护内容**：
  - URL 解析阶段：仅允许 `http`/`https`，禁止 URL 内嵌用户名密码（`user:pass@host`）防混淆绕过；
  - 端口限制：默认允许 `80, 443, 8080, 8443`（跟随 `fetch_setting.AllowedPorts` 中配置的端口列表）；
  - 拨号阶段：复用 `protectedFetchDialer`，**在 TCP connect 前解析域名并逐个检查目标 IP**（覆盖 RFC1918 私网、`127.0.0.0/8` 回环、`169.254.0.0/16` 云元数据链路本地地址、`0.0.0.0/8`、CGNAT `100.64.0.0/10`、IPv6 ULA/本地链路及 IPv4-mapped IPv6），防 DNS rebinding 攻击；
  - 重定向逐跳检查：`CheckRedirect` 对每一个 30x 跳转目标重新执行端口/IP 规则校验（防「公网正常页面 302 跳到 `http://169.254.169.254/...` 或 `http://127.0.0.1:8123/`」），最多 5 跳；
  - 响应体上限：最多读取 `2 MiB`，超限返回 `ErrProtectedFetchTooLarge`；超时 15 秒；
  - 错误脱敏：被拦截返回 HTTP 403 `OIDC_DISCOVERY_URL_BLOCKED`（文案 `"This Discovery URL is not allowed for security reasons"`），普通连接失败返回原有 `"Unable to connect to OIDC server..."` 固定文案——**均不泄露内网 IP、端口或 URL 路径**（符合项目现有 `network_error_test.go` 的安全契约）。
  - 特殊场景逃生门：如企业内部自建 IdP 必须使用内网 IP，可显式设置环境变量 `APIDUO_OIDC_DISCOVERY_ALLOW_PRIVATE_IP=true`（默认关闭，绝不受全局开关影响）。

### 3. 日志写库前密钥强脱敏（`log-secret-redact`）
- **位置**：`model/log_final.go` 的 `normalizeLogTextFields(log)` 末尾增加 `log.Content = RedactLogSecrets(log.Content)`。
- **覆盖面**：`writeLogWithAdmission` 是所有日志写入（SQL / ClickHouse 直写 / 异步 outbox 入队）的必经收口，因此无论是错误日志（`LogTypeError`）还是含上游报错文本的日志，落库前都会脱敏。只处理 `Content` 字段，**绝不修改 `Other`（计费/管理元数据 JSON）或计费数值字段**。
- **脱敏正则规则**（在 `model/apiduo_log_secret_redact.go`）：
  - `Authorization: Bearer <token>` → `Bearer ***`
  - `sk-...`、`sk-proj-...`、`ark-...`（长度 ≥16/20 字符防误伤短前缀） → `sk-***` / `ark-***`
  - AWS `AKIA[0-9A-Z]{16}`、阿里云 `LTAI...`、Google `AIza...`、GitHub `gh[pousr]_...`
  - URL query 中的 `key=`、`api_key=`、`access_token=`、`client_secret=`、`secret=`、`password=`、`token=`
  - JSON 字符串内的 `"password"`, `"api_key"`, `"apiKey"`, `"client_secret"`, `"access_token"`, `"secret_key"` 字段值
  - PEM 私钥块（`-----BEGIN ... PRIVATE KEY-----...`）
- **性能与幂等**：
  - 先做不含正则的纯子串快速预筛（无上述任何关键字直接原样返回，零开销）；
  - 幂等：已脱敏的文本再次脱敏结果不变（可安全多次执行）；
  - 不误伤正常报错：普通 `429 rate limit`、`model_not_found`、余额不足、中文报错文本测试均原样保留。

### 4. i18n（7 语一致性）
- 严格遵守项目硬约束：**未修改 `web/src/i18n/locales/*.json`**（操作中发现结构后立即用 `git checkout HEAD` 完整还原，已核实 `git status` 无 `locales/` 改动）。
- 全部 3 条新增英文文案写入 `web/src/i18n/apiduo/{en,zh,zh-TW,fr,ru,ja,vi}.json` 的 `translation` 字段（en value == key，其余 6 种语言对应翻译）。
- Vitest 测试 `src/i18n/__tests__/apiduo-locales.test.ts` **32 个用例全部通过**。
- 注：`apiduo/*.json` 历史存量本身存在少量各语言非对称旧键（与本次无关）；本次新增的 3 个键已人工核验 7 个文件全部一致。

---

## 四、OWASP ASVS 符合性与测试记录

### 参考标准
- **OWASP ASVS v4.0.3**：
  - **V2.10.1 / V2.10.4**（Weaker Authentication Flows / Rate limiting）：限制攻击者暴力或批量滥用已认证的敏感操作。
  - **V2.10.2 / V2.9.2**（Credential stuffing / Session binding）：敏感凭证读取绑定原会话网络位置，防止窃取的 JWT 在异地代理/Tor 出口重放。
  - **V4.1.3 / V4.2.1 / V4.2.2**（Operation Level Access Control / Deny by default）：超管取渠道 Key 操作执行服务端强制配额与拒绝策略，即使持有效会话亦受配额约束。
  - **V4.3.1 / V4.3.2**（Unintended Information Disclosure）：日志持久化前清除密钥、密码与私钥，避免在日志库或审计库中留存可用凭据；拦截响应不泄露内部 IP 与端口。
  - **V12.6.1 / V12.6.2**（URL Fetch / SSRF Protection）：对服务端获取外部 URL 强制校验协议、域名/IP、重定向与响应大小，防 SSRF 及云元数据窃取。
- **OWASP Cheat Sheet Series**：
  - `Session Management Cheat Sheet`（会话与来源绑定，防会话劫持后的跨位置滥用）。
  - `Server Side Request Forgery Prevention Cheat Sheet`（应用层白名单协议/端口 + 网络层拨号 IP 校验 + 禁跳转绕过 + 限制响应大小）。
  - `Authentication Cheat Sheet`（不向未通过验证者返回可区分账户/会话状态的差异信息）。
- 注：本项目代码仓库统一采用 `ASVS` 表述时以 **v4.0.3**（最新稳定 4.x 版）需求编号标注，未声称「全量 ASVS 合规认证」，仅声明本次涉及项满足上述控制点。

### 已执行的验证
| 测试范围 | 命令 / 结果 |
|---|---|
| 新增：取 Key 配额（单窗口不同渠道数、总次数、窗口滑动过期、Redis 不可用降级） | `go test ./service/ -run "TestChannelKeyGuard..."` **PASS** |
| 新增：并发原子性（120 并发抢 40 配额，实际放行严格等于 40，无超发） | **PASS**，且 `go test -race` **PASS（无数据竞争）** |
| 新增：会话 IP 绑定（同 IP、同 /24 允许；跨网段/Tor 拒绝；session 不存在 fail-closed；环境变量开关） | **PASS** |
| 新增：SSRF（12 种私网/元数据/非 HTTP 协议/带凭据 URL/非标准端口字面量全拦截；302 跳云元数据、302 跳 127.0.0.1、302 跳内网 LAN 全拦截；DNS rebinding 到 127.0.0.1 拦截；超限响应拒绝；错误文案不含 IP/端口） | `go test ./service/ -run "TestProtectedAdminURL..."` **PASS**（且在 `EnableSSRFProtection=false` 下强制生效） |
| 新增：日志密钥脱敏（9 类 token 格式脱敏、正常错误文案零误伤、幂等性、只改 `Content` 不改 `Other` JSON） | `go test ./model/ -run "TestRedactLogSecrets..."` **PASS** |
| 新增：端到端路由集成（`RootAuth → SecureVerificationRequired → GetChannelKey`：正常 5 次 200；外国 IP 拦截不返 Key；超配额返 429 且不烧新 proof；同 proof 重放仍返 `SECURITY_PROOF_CONSUMED`；审计日志不含明文 Key） | `go test ./controller/ -run TestChannelKeyGuardEndToEndRouteProtection` **PASS** |
| 既有：`service` 全包测试 | **PASS（20.3s）** |
| 既有：`middleware` 全包测试 | **PASS（2.1s）** |
| 既有：`controller` 全包测试 | **PASS（72.1s）** |
| 既有：`model` 全包测试 | **除 `TestLifecycleCodingProtection` 外全部 PASS**。已用 `git stash` 隔离本次改动验证：`TestLifecycleCodingProtection` 在未修改的基线代码上同样失败（本地 `subscription_plans` 测试数据/前缀残留导致 `coding_model_prefixes` JSON 解析报 `invalid character 'i'`），与本次改动无关。 |
| 前端：`apiduo-locales.test.ts`（32 用例）、`channel-key-disclosure.test.tsx`（3 用例） | **PASS** |
| 合并门禁：`go run ./tools/markercheck` 与 `-cost` | **退出码 0**（标记块覆盖检查通过，遗留欠账 0 行；合并面预算 `489/2432/28306/8915`，变更理由已写入 `.apiduo/merge-budget.txt`） |

---

## 五、上线前注意事项与未完成的纵深防御（未在本次 P0 内）

1. **代码未 push、未发生产**：按你的惯例（未明确说「push/发版」不推送），本次改动保留在本地工作区。如需发版，走 `brand-release.yml` 流程并遵循项目部署约束（例如 `jieapi.com` 禁 stop-then-up、迁移只在 master、CH 表迁移开关窗口要求等）。
2. **上线后用户感知提醒**：
   - 部署重启后，`APIDUO_CHANNEL_KEY_IP_BIND_ENABLED` 默认为 `true`：正常管理员在自己办公网络查看渠道 Key 不受影响；若管理员在手机热点与 WiFi 之间切换（跨运营商出口 IP 变化）后查看渠道 Key，可能被要求重新登录会话（同一 `/24` 内切换不受影响）。
   - 若某组织内部使用内网自建 OIDC 且必须通过 discovery 探测私网地址，需要在容器环境变量中显式设置 `APIDUO_OIDC_DISCOVERY_ALLOW_PRIVATE_IP=true` 才能访问（生产公网环境建议保持默认 `false`）。
3. **P0 未覆盖项（仍需排期）**：
   - **上游渠道 Key 轮换（最高优先级）**：12-29 已被拖走的约 2.6 万个上游渠道 Key、以及 12-30 被 SQL 拉走的 `channels.key`/`tokens.key` 仍然处于泄露状态，代码防得再严也不能阻止对方直接使用已经到手的 Key 去上游盗刷。**尽快轮换上游 Key 和用户 Key 仍是第一要务**。
   - **数据库凭据轮换**：CH `default`（仍是默认模板密码且 `users.d` 在部分容器内层未挂载宿主目录）、MySQL `root`、`board_ro`、MinIO、Redis 密码仍需排期维护窗口轮换。
   - **渠道 Key 列加密（P1）**、**超管敏感操作 IP 白名单（P1）**：建议作为下一批 P1 排期开发。
   - **巡检「自动熔断」**：当前定时巡检按既定方案处于「只告警、不自动封」阶段；建议稳定运行 1~2 周、确认告警无噪声后，再开启对极高危信号（如新超管账号创建、CH 后门字典重现）的自动封禁联动。

---

## 追加：本地全链路 E2E（MySQL + ClickHouse + Redis + `bsk` 真实浏览器）与缺陷修复（2026-12-30 晚）

测试环境：`deploy/local`（MySQL 8.2 主库 + ClickHouse 26.7 日志库 + Redis 7 + 本地假上游回显密钥 + 真实公网 OIDC / HTTP 测试源），前端 `rsbuild` 重新打包嵌入二进制后，使用 `bsk` 驱动独立 Agent Window Chrome 执行真实 UI 交互。

### E2E 发现并当场修复的 3 个真实缺陷（单元测试此前全部漏检）

1. **SSRF 域名请求导致整个网关进程 panic（SIGSEGV）——P0 级崩溃缺陷**
   - **现象**：E2E 对 `http://<内网域名>/...` 调用 `/api/custom-oauth-provider/discovery` 时连接直接断开，`apiduo-local-app` 容器重启，Docker 日志出现 `panic: runtime error: invalid memory address or nil pointer dereference`。
   - **根因**：初版 `FetchProtectedAdminHTTPResponse` 复用了上游 `protectedFetchDialer`，将 `resolver` 传为测试钩子变量 `adminFetchResolverForTest`（生产为 `nil`）。纯 IP URL 在 `net.ParseIP` 分支提前返回未触发；只要传入域名，代码走到 `d.resolver.LookupIPAddr`（`protected_fetch_client.go:198`）即解引用空接口崩溃。原单测给该钩子赋了 mock 值，掩盖了生产 nil 路径。
   - **修复**：在自有文件 `service/apiduo_protected_url_fetch.go` 实现 `adminFetchDialer`：默认使用 `net.DefaultResolver`（钩子非空时才用钩子）；解析域名后逐个 `ValidateResolvedIP`（混合公私网答案含私网 IP 即整体 fail-closed），并直接连接已验证的 IP 防 DNS rebinding；策略拦截统一包装 `ErrProtectedFetchBlockedURL` 返回 403，且不向外泄露 host/IP；进程 panic 彻底消除。
   - **回归测试**：`TestProtectedAdminURLFetchDefaultResolverDoesNotPanic`（不设置任何测试钩子打 `localhost` 域名，断言不 panic 且按 SSRF 策略拦截）。

2. **Redis Lua 配额滑窗在真实 Redis 下 100% 不记账——防拖库线上形同虚设**
   - **现象**：后端 E2E 连取 16 次渠道 Key 全部返回 200，Redis ZSET 始终为空（ZCARD=0）。本地关闭 Redis 时单测全绿。
   - **根因**：Lua 脚本中写了 `local commit = ARGV[6] == "1"`（Lua 的 `==` 结果是 boolean `true/false`），随后判断 `if commit == "1" then`（拿 boolean 与字符串比较）永远为假，从不执行 `ZADD`。原单测只测了内存窗口函数 `evalLocalChannelKeyQuota`，没跑真实 Redis 的 Lua 脚本；同时 `CommitChannelKeyViewQuota` 用 `_, _ =` 吞掉了返回结果与错误，故障完全静默。
   - **修复**：改为 `local do_commit = ARGV[6] == "1"` 后直接 `if do_commit then`，`ZADD`/`ZREMRANGEBYSCORE` 参数显式 `tostring(...)`；Redis 脚本执行失败回退本地内存窗口时输出 `SysError` 告警日志，杜绝静默失效。
   - **回归测试**：新增 `TestChannelKeyGuardRedisLuaSlidingWindow`（支持 `TEST_REDIS_ADDR` 真实 Redis 与 miniredis，验证 distinct 上限、总上限与 Redis ZCARD 真实计数）。

3. **日志脱敏漏掉非 `?` 前缀的 `secret_key=` / `password=` 内联键值与部分 AWS 临时 Key**
   - **现象**：真实假上游返回 401 在错误正文里夹带 `secret_key=SECKEY_...`、`password=...` 和 17 位含字母的 `AKIA...` 测试串，写入 ClickHouse 后这两段仍是明文（`sk-`、`Bearer`、query `api_key=` 已正确擦除为 `***`）。
   - **根因**：初版正则要求参数名前必须是 `?` 或 `&`，漏掉了上游错误消息里常见的 `; secret_key=xxx password=yyy` 形式；`containsSecretHint` 快路径也漏了 `secret`/`passwd` 等词；`AKIA` 限定死 16 位。
   - **修复**：键名分隔符扩展为 `? & 空白 引号 ( ; , {` 或行首，补齐 `secret_key`/`passwd`/`client_secret`/`refresh_token`/`access_key` 等名单，支持 `ASIA` 临时凭证与弹性长度（12–20 位）；快路径提示词同步补齐，保持幂等且不破坏 `Other` 字段。
   - **回归测试**：`TestRedactLogSecretsRealUpstreamErrorSamples` 直接用 E2E 抓到的真实上游报错原文断言 9 种密钥全部擦除、二次脱敏幂等。

### 其他顺手修正
- 业务失败不计配额：`common.ApiError` 在失败时也返回 HTTP 200（`success:false`）。`RecordChannelKeyViewIfOK` 改为读取同包 `AdminAuth` 写入的 `auditResponseWriter` 响应体校验 `success == true` 才记账，上游文件 `secure_verification.go` 零新增改动（merge-budget 保持 `489/2432/28306/8915`）。
- IP 不一致错误文案补充用户引导（`请从当前网络重新登录后再试`），避免换网络后在旧会话内反复烧一次性 proof；7 语 `apiduo/*.json` 同步更新。
- 超 2MiB 响应单独返回 502 `code=OIDC_DISCOVERY_RESPONSE_TOO_LARGE`（`Discovery response is too large (maximum 2 MiB)`），不再混同为网络连接失败。

### 最终验证结果（全部通过）
- **后端 + ClickHouse E2E**：渠道 Key（正常查看、无/错 proof、重放、上下文错绑、同 /24 漂移、跨网段 IP 403、10 个 distinct 后第 11 个 429、清窗口后复用被 429 的同一 proof 返回 200 实证「不烧 proof」、同渠道 15 次后第 16 次总上限 429、业务失败不计配额）全通过；SSRF（关闭全局 `enable_ssrf_protection` 并开启 `allow_private_ip` 后 10 种内网/元数据/编码载荷仍 403 且不泄 host/port、Google 公网真实拉取 200、公网 302 跳内网逐跳拦截 403、3MiB 响应返回明确 too large 拒绝）全通过；真实 chat 请求触发上游 401 后 ClickHouse `logs.content` 落库为 `sk-*** and AKIA*** ... api_key=***; auth_header Bearer ***; secret_key=***` 零明文泄露。
- **`bsk` Chrome 浏览器 E2E**（真实 TOTP 登录挑战 + 页面交互）：
  1. 登录输入密码后弹出「完成登录」挑战，输入 6 位 TOTP 登录成功。
  2. 系统设置 → 自定义 OAuth → 添加提供商：填 `http://127.0.0.1:8123/...` 点「自动发现」，网络面板 `#167 403 POST .../discovery`，界面弹出中文 toast「出于安全原因，该 Discovery 地址不被允许（已拦截内网或受限地址）」。
  3. 填公网 302 跳 `169.254.169.254` 地址点「自动发现」，网络面板 `#168 403`，同样拦截。
  4. 填 `https://accounts.google.com/.well-known/openid-configuration` 点「自动发现」，网络面板 `#169 200`，toast「OIDC 端点发现成功」，`authorization_endpoint` / `token_endpoint` / `user_info_endpoint` 三个输入框真实自动回填。
  5. 渠道页编辑 `sec-e2e-ch-00` →「显示密钥」→ 二次验证弹窗输 TOTP → `#281 200`，输入框回填真实 Key，toast「渠道密钥已解锁」。
  6. 预填 Redis 10 个其他 distinct 渠道后再点「显示密钥」→ `#289 429`，界面弹出中文 toast「查看渠道密钥过于频繁，请稍后再试」。
- **测试后清理**：本地测试渠道/Token、假上游容器、Redis 配额键、浏览器测试窗口全部清理；本地 `root` 2FA 与 `SelfUseModeEnabled` 已还原为测试前状态，`deploy/local` 应用由标准 compose 重新托管。

### 上线前仍需注意
- **本机 TUN / fake-ip 注意**：Mac 开 TUN 代理时域名 DNS 解析为 `198.18.0.0/15`（属于保留基准测试段），SSRF 域名拨号器会正确拒绝该保留段。线上 Linux 服务器无 TUN fake-ip，不受影响；若未来部署在 fake-ip 代理环境，需为合法 IdP 域名配置直连 DNS 或走显式代理白名单。
- **上游返回给客户端的 relay 错误体仍含裸密钥**：实测上游 401 正文中的裸 `sk-proj-...` 在 HTTP 响应回显给请求方时未被上游 `MaskSensitiveError` 擦除（落库 CH 已被本次 P0 擦除）。这属于 `relaykit` 错误脱敏范畴，未在本次改动中变更上游契约，建议后续单独评估处理。

---

## 二次充分性补强测试（2026-12-31 00:00–00:30）

针对首轮 E2E 未覆盖的深层对抗场景（并发 TOCTOU、磁盘旧 spool 重放、非标准编码 IP 解析差异、多层转义 JSON 密钥泄漏、Redis 故障回退、PAT 行为）做第二轮充分性测试。**再次发现并修复 4 个实质缺陷**：

### 1. 配额「预检（Peek）与记账（Commit）分离」存在并发 TOCTOU 竞态
- **风险**：首轮配额是 proof 前只读预检（不记账）、200 后才 Commit。攻击者若并发发出 50 个请求（各持有效 proof），50 个预检会在第一个 Commit 落 Redis 前同时通过，单次窗口放出数量远超 10/15。线上被拖 2.6 万 Key 正是短时间并发拉取的典型形态。
- **修复**：改为**原子占位配额**（`CheckChannelKeyViewQuotaPrecheck` 直接改 Gin 上下文签名但挂在自有函数内，上游 `secure_verification.go` 行数压回 13 行、merge-budget 零增长）。Redis 改用单脚本 `HSET` 哈希占位：脚本内部完成「清理过期项 → 统计总数与 distinct 数 → 判定是否超限 → 写入占位」，**检查和占用在同一个原子操作内完成**；请求结束后只有真正泄露了 Key（HTTP 200 且 `success:true`）才保留占位，业务失败或 panic 时由提前注册的 `defer` 自动释放占位归还配额；占位随窗口 TTL 过期，进程崩溃也不会永久卡死配额。
- **验证**：
  - 单测：120 个 goroutine 并发抢 40 个配额，在本地内存和真实 Redis 两种模式下都精确只放行 40 个（`-race` 通过）；连续 20 次业务失败归还占位后仍可完整取出 8 次配额；Redis 断开时 fail-closed 到本地窗口上限 8；Hash 里混入损坏值不影响正常管理员放行；PAT 前缀会话跳过 IP 绑定但仍严格计入用户配额。
  - 真实容器 60 路 HTTP 并发实测（60 个独立 proof，来自 `203.0.113.0/24` 内 60 个不同来源 IP 绕过上游按单 IP 的 `CriticalRateLimit`）：结果 200 成功 **14** 次（总上限 15），泄露的不同渠道 Key 去重后仅 **8** 个（distinct 上限 10），43 次被 `429 CHANNEL_KEY_QUOTA_EXCEEDED` 拒绝，3 次不存在的渠道返回 `success:false` 且占位全部归还（Redis 哈希剩余 `HLEN=14` 等于成功次数）。

### 2. ClickHouse 磁盘 spool 崩溃重放绕过脱敏
- **风险**：正常入队 `createLog` 会调 `normalizeLogTextFields` 脱敏，但进程崩溃重启后 `w.replay()` 与 `logFallback.drain()` 直接把磁盘旧 JSON 批量送进 `clickHouseLogInserter.Insert` 写 ClickHouse，不经过 `normalizeLogTextFields`。若升级前旧进程遗留了含明文密钥的 spool，升级后重放会把明文写进库。
- **修复**：在 `clickHouseLogInserter.Insert` 的 `batch.Append` 写入参数处对 `row.Content` 强制 `RedactLogSecrets`（物理 Insert 边界统一二次脱敏，幂等，覆盖正常写入、崩溃 spool 重放、fallback 重放全部路径，且在 ClickHouse 计算 `event_key` 哈希前完成）。`model/log_writer.go` 与 `model/log_final.go` 经 `markercheck -cost` 确认不计入上游合并预算。
- **验证**：在宿主机挂载目录往容器 `/data/log_spool/apiduo-local/` 放入一个旧版未脱敏 `.jsonl` 文件并设置确认 marker 指向前一文件，重启容器实测日志输出 `replayed=1`，ClickHouse 落库 `content` 为 `legacy replay upstream leak: sk-*** password=*** secret_key=***`，零明文残留。

### 3. 非标准 IPv4 字面量跨解析器语义差异（八进制 `0177.0.0.1` 等）
- **风险**：`net.ParseIP` 只认十进制（把 `0177.0.0.1` 当公网 `177.0.0.1`），而 Linux libc `getaddrinfo` 把 `0177` 解释为八进制 `127` 即回环 `127.0.0.1`。若二进制以 `CGO_ENABLED=1` 编译就会绕过纯解析器校验连到回环（实测 `127.1`、`2130706433`、`0x7f000001` 在 Go `LookupIP` 里已被还原成 `127.0.0.1` 并正确拦截）。
- **修复**：在 `adminFetchDialer` 新增三层纵深：
  1. 非标准数值型 IP 字面量（八进制前导零、十六进制 `0x`、纯十进制整数、少于 4 段的点分数字）直接按 `ErrProtectedFetchBlockedURL` 拒绝，不交给 DNS 猜语义；
  2. 域名解析的每个候选 IP 做 `ValidateResolvedIP`（含私网 IP 即整体 fail-closed）；
  3. **TCP 连接建立后校验 `conn.RemoteAddr()` 的真实对端 IP**（必须属于允许集合且通过 `ValidateResolvedIP`），从物理 socket 层杜绝任何解析差异或重定向拨号偏离白名单。
- **验证**：新增 18 组进阶 SSRF 载荷单测（`[::]`、`0177.0.0.1`、`127.1`、阿里云 `100.100.100.200` 元数据、`[fe80::1]`、`[ff02::1]`、`[fc00::1]`、`[64:ff9b::7f00:1]` NAT64 映射、非允许端口 25/0/65536/99999、大小写 scheme 等）与 >5 跳无限重定向测试，全部通过。

### 4. 转义 JSON 与冒号分隔密码漏脱敏
- **风险**：上游常把 JSON 字符串嵌套在 `error.message` 里返回（如 `{"error":"{\"password\":\"RealPass\"}"}`），落库 `content` 内是 `\"password\":\"...\"`，原正则只匹配普通引号漏掉了反斜杠转义；`password: xxx` 冒号格式也未覆盖。
- **修复**：JSON 字段正则支持任意层数 `\\*` 反斜杠转义引号；新增高置信键名（`password`/`passwd`/`secret_key`/`client_secret`）冒号分隔匹配，刻意**排除**普通 `token:` 避免误伤 `token: invalid or expired` 这类正常日志文案。单测已覆盖双层嵌套转义与冒号格式，且验证 `token: invalid` 保持原文、二次脱敏幂等。

### 二次补强门禁结果
- `markercheck` 通过（欠账 0），`markercheck -cost` 保持 `489 / 2432 / 28306 / 8915`（上游合并面零增长）。
- `service`（含真实 Redis + `-race` 的全部 Key 守卫与 SSRF 测试）、`middleware` 全包、`controller` 全包、`model` 日志脱敏与 spool 重放测试（`-race`）全部 PASS。
- `service` 全包 `-race` 出现的 `TestQuotaNotifyGateSkipsWhenBalanceStaysAboveThreshold` 数据竞争，已用独立 `git worktree` 在干净基线 `497e3d27a` 上复现，确认为既有基线问题，与本次安全改动无关。

### 仍未覆盖的边界（明确声明，不做过度承诺）
- **真实外部 DNS 重绑定（同域名两次解析返回不同 IP 且 TTL=0）**：已由「解析+直拨已验证 IP + 拨后 RemoteAddr 复核」在原理上闭环，但未搭建自建权威 DNS 服务器做端到端攻击演示。
- **Passkey WebAuthn 实体验证**：本地 E2E 覆盖了 TOTP 与密码 proof，Passkey 走的是 `bsk` 浏览器 Virtual Authenticator 之外的物理密钥流程，未用硬件密钥实测（其 proof 消费后的 IP/配额走同一个 `SecureVerificationRequired` 中间件）。
- **多实例跨进程分布式配额一致性**：原子 Lua 在共享 Redis 下天然全局一致（单实例已测并发），未搭 3 副本网关共享同一 Redis 做跨副本压测。
- **生产环境 `TRUSTED_PROXIES` 配置核实**：IP 绑定依赖 `c.ClientIP()`。线上若 nginx 与应用直连网桥网关在 Docker 私网段内（默认可信），攻击者若能绕过 nginx 直连容器端口仍可伪造 XFF；需保持生产容器端口只绑回环、nginx 覆写 `X-Forwarded-For` 的真实链路可信。
