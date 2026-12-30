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
