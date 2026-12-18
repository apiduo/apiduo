# 用户 API Key 风控与审计 · 解决方案

> 日期：2026-12-17
> 来源：Codex 只读梳理初稿 + 逐项代码核对与纠偏（引用位置以函数名为锚，不写行号）
> 状态：方案稿，不含代码改动

---

## 0. 结论先行

1. **先止损再画像。** 盗刷的损失 = key 可用窗口 × 单位时间烧钱速率 × 扩散面。P0 只做三件事：**缩短可用窗口**（一次性展示、可轮换、默认有效期）、**压住烧钱速率**（token 级费用窗口 + 并发闸门）、**切断扩散**（IP 绑定 + 立即冻结）。检测、评分、画像放 P1/P2。
2. **认证前必须有一道 IP 闸门。** 现状 `/v1` 在 `TokenAuth` 失败时直接 401，**没有任何前置限流**，且每次未知 key 都查一次主库（`GetTokenByKey` Redis miss → `DB.Where(key = ?)`），并发一条 `SysLog`。这既是撞库入口也是 DB 放大器，属于 P0。
3. **不要新建 48 列的全量调用事件表。** 每次调用在 `logs` 里已有 `request_id / token_id / ip / quota / channel / other`；全量双写 ClickHouse 是写放大且口径分叉。正确做法是 **`logs.other` 增加风控摘要**，只把「非放行决策 + 状态变更 + 告警」写单独的小表。
4. **自动冻结只由高置信、低误伤规则触发；评分不做自动封禁。** 「总分 ≥ 70 自动冻结」不可解释、易误伤、易被绕过。评分只用于排序和告警，冻结靠硬条件（费用硬上限、同 key 多地并发、IP 白名单拒绝后持续重试等）。
5. **风控不能成为新的单点。** 限流与判定一律 fail-open（Redis 故障放行 + 告警）；只有「冻结状态」要求强一致读取（写库 + `invalidateTokenCacheForMutation` 即时失效）。未配置预算/规则的 token 在热路径上必须 0 次额外 Redis 往返。

---

## 1. 现状核对：已有防线与真实缺口

### 1.1 已有能力（已读代码确认）

| 领域 | 已有 | 位置 |
|---|---|---|
| 推理令牌模型 | 额度、过期、模型白名单、IP 白名单、分组、模型映射 | `model/token.go` `Token` |
| 令牌状态 | 1 启用 / 2 禁用 / 3 过期 / 4 耗尽 | `common/constants.go` `TokenStatus*` |
| 令牌鉴权 | `TokenAuth`：状态、过期、额度、IP CIDR、用户状态、分组、模型限制写入 context | `middleware/auth.go` `TokenAuth` |
| 令牌缓存 | Redis 存令牌元数据（不含明文），key = `token:<HMAC(key)>`；变更前 `invalidateTokenCacheForMutation` 设 fence | `model/token_cache.go` |
| 令牌管理审计 | 建/改/删/批量删，**取明文 key** 记为 `token.key_view` / `token.key_view_batch` | `middleware/audit.go` `TokenOperationAudit` |
| 用户限流 | 全局 API / 关键接口 / 用户关键接口固定窗口限流，Redis Lua + 内存兜底 | `middleware/rate-limit.go` |
| 用户请求限流 | `ModelRequestRateLimit`：**按用户**（命中分组专属配置时按用户:分组）统计总请求数与成功数，受总开关控制 | `middleware/model-rate-limit.go` |
| 面板 PAT | 只存 SHA-256 指纹、scope、过期、AuthVersion、IP/CIDR 白名单（128 条上限） | `model/user_access_token.go`、`model/user_access_token_ip.go` |
| 面板审计 | 管理写操作兜底 + 权限拒绝聚合/熔断 + PAT 请求审计；`TokenRef` 只存指纹；ClickHouse 有 `audit_logs` | `middleware/audit.go`、`middleware/apiduo_audit_denied.go`、`model/audit_log.go` |
| 消费日志 | `logs`：`token_id`、`token_name`、`ip`、`request_id`、`upstream_request_id`、`quota`、`other`；异步 writer 可落 CH | `model/log.go` `Log` |
| 异步任务 | 提交预扣、任务表、终态 CAS、差额结算/退款 | `relay/relay_task.go`、`service/task_billing.go` |

### 1.2 七处硬缺口（带证据）

**缺口 1：认证前没有 IP 闸门，无效 key 直打主库。**
`router/relay-router.go` 的 `/v1` 链路是 `TokenAuth → ModelRequestRateLimit → Distribute`，`GlobalAPIRateLimit` 只挂在 `/api`。`TokenAuth` 调 `ValidateUserToken`，失败时 `GetTokenByKey` 每次查 DB 并打一条 `SysLog`。→ 猜解 key、撞库、刷 401 均不受任何限流；每次尝试都有主库查询成本。

**缺口 2：明文 key 可反复取回。**
`POST /api/token/:id/key`（`controller.GetTokenKey`）与 `POST /api/token/batch/keys`（`controller.GetTokenKeysBatch`）随时返回完整 key；`tokens.key` 明文落库。`token.key_view` 审计是事后追责，不是止血。批量取 key 尤其放大泄露面。

**缺口 3：token 级预算与并发是空白。**
`docs/apiduo/user-inflight-and-token-rate-limit-2026-11-21.md` 仍是设计稿：`Token` 无 `ConcurrencyLimit`，仓库无令牌在途闸门。`ModelRequestRateLimit` 既不是 token 级也不是模型级；`CodingConcurrencyLimit` 只是订阅套餐字段（`model/subscription.go`）。异步侧 `Task` 表无 `token_id` 列（只在 `PrivateData` JSON 里），无法按 token 统计未终态任务。

**缺口 4：风控所需的 IP 证据会被用户关掉。**
`logs.ip` 写入受 `shouldRecordIP` 控制，取决于用户 `record_ip_log` 偏好（`relaykit/dto/user_settings.go`，nil=开启）。用户一关，消费/错误日志 IP 全空 → 任何依赖 `logs.ip` 的事后溯源与离线画像都会失效。安全侧事件必须独立记录来源 IP。

**缺口 5：拒绝路径不落任何可聚合记录。**
401（无效 key）、403（IP/分组/模型越权）、429 限流都不进 `logs`，也不进 `audit_logs`（`apiduo_audit_denied.go` 只覆盖「已认证但权限不足」的管理面探测）。失败率、探测率、无效 key 数这些最有价值的盗刷信号目前**没有任何数据源**。

**缺口 6：审计与消费日志分属不同表/不同库，缺少关联层。**
`audit_logs` 管操作审计（有 `token_ref` 指纹），`logs` 管消费事实（有 `token_id`、`request_id`），`tokens` 在主库；`AuditTokenLabels` 只能按指纹批量回查主库。要做「一把 key 的全链路时间线」，目前没有统一 key 可 join，只能靠 `request_id` 人工拼。

**缺口 7：没有处置状态机。**
只有 `Status=2` 硬禁用：无原因、无期限、无操作者、无自动解冻、无「轮换中 grace」。冻结后用户只能看到「令牌无效」，无法区分过期/冻结/额度耗尽。

---

## 2. 威胁模型：攻击路径 → 由哪一层拦

| 类型 | 路径 | 现有防线 | 真正缺的拦截层 |
|---|---|---|---|
| 滥用-A 超额/高价模型集中刷 | 合法 key 调高 `n`、`max_tokens`、时长/分辨率，短时间打高价模型 | 额度、模型限制、用户 RPM | token 级费用窗口 + 参数成本预估 + 并发 |
| 滥用-B 脚本化/窗口边界突发 | 循环请求、固定窗口边界双倍突发、切模型/切端点 | 用户固定窗口 | token 级滑动/令牌桶、端点维度计数 |
| 滥用-C 并发打爆 | 同 key 大量并行流式/长请求/异步任务 | 无 | token 在途租约（同步）+ 未终态任务数（异步） |
| 滥用-D 批量注册套利 | 多账号各建 key，同 IP/设备/支付方式共同刷 | 注册/登录限流 | IP↔user↔token 关联计数（主要靠 P2 画像） |
| 滥用-E 探测 | 枚举模型、端点、畸形参数、反复失败 | TokenAuth、管理面熔断 | 失败分类预算 + 失败率规则（缺口 5） |
| 盗刷-1 凭证泄露（库/备份/日志） | 明文 `tokens.key` 被读走或批量取 key 接口被滥用 | 脱敏展示、view 审计 | 一次性展示、轮换、默认有效期、hash 化 |
| 盗刷-2 异地/异常 IP | key 复制到第三方服务器/住宅代理 | `AllowIps`（开启才有用） | 可信 IP 画像、新 IP 规则、同 key 多地并发 |
| 盗刷-3 转卖/多人共享 | 同 key 多 IP/UA/时段并发，掩盖真实使用者 | 事后日志 | 单 key IP 集合、并发 IP 数、UA 数规则 |
| 盗刷-4 撞库/探测 key 是否存在 | 大量随机 key 打 `/v1`，看 401/403/429/时延 | 无（缺口 1） | 认证前 IP 限流 + 无效 key 计数 + 统一错误形态 |

---

## 3. 总体方案：四道闸门 + 一条证据链

```
请求
 │
 ├─[闸门 0 · 认证前] IP/ASN 准入限流 + 无效 key 计数      （不碰 DB 的快速拒绝，Redis 固定窗口）
 │
 ├─ TokenAuth（既有：状态/过期/额度/IP/分组/模型）
 │
 ├─[闸门 1 · 状态与范围] token 状态机（冻结/轮换/撤销）+ 端点/模型/分组 scope
 │
 ├─[闸门 2 · 预算与并发] token 费用窗口 + RPM + 在途租约（同步）+ 未终态任务（异步）
 │       预估来自模型价格与请求参数；预占不替代账务，结算仍走 PrepareRequestBilling
 │
 ├─ Distribute → Relay → 上游 → 结算/退款（既有链路不动）
 │
 ├─[闸门 3 · 行为判定] 近实时窗口规则：shadow → throttle / challenge / freeze
 │       规则配置本地缓存 + 版本；判定在本地内存完成，Redis 只做计数
 │
 └─[证据链] audit_logs（管理动作） + logs.other 风控摘要 + risk_decisions（非放行决策）
             request_id 串联：logs ↔ risk_decisions ↔ audit_logs ↔ task
```

### 分阶段

| 阶段 | 目标 | 内容 | 是否改表 |
|---|---|---|---|
| **P0 止血** | 让泄露和失控立刻有上限 | ① 认证前 IP/无效 key 限流（缺口 1）② 收敛明文取回：下线/限权 `batch/keys`，`/:id/key` 加冷却+二次验证或改为创建时一次性展示（缺口 2）③ 冻结：原因/期限/操作者 + 即时缓存失效 ④ token 级 RPM + 费用窗口硬上限 + 在途并发闸门（先 shadow，白名单 enforce） | ①③④ 需小改表；② 仅接口/前端 |
| **P1 可观测与闭环** | 回答「哪把 key、从哪来、做了什么、花了多少、为何被拦」 | ① `logs.other` 写入 `risk` 摘要（不加列）② `risk_decisions` 小表只写非放行决策 ③ 拒绝/失败路径聚合计数（不写原始行）④ 用户侧 key 安全页 + 管理员检索时间线 ⑤ 轮换 + grace ⑥ 行为规则 shadow | `risk_decisions` 新表；token 安全字段 |
| **P2 自动化与画像** | 从阈值升级到画像与关联 | 离线画像（CH 聚合 token 的 IP/UA/模型分布、费用 P95、失败率）回灌阈值；Geo/ASN 异步补全；多账号关联；自动处置 + 人工审核队列 + 申诉 | 画像表 / CH 物化 |

---

## 4. 详细设计

### 4.1 闸门 0：认证前入口限流（P0，不改主链路语义）

- 挂载：`router/relay-router.go` 的 `/v1` 分组、`router/video-router.go`、`mcp/router.go`、`router/task-plugin-protocol-router.go`、`router/file-relay-router.go`，统一放在 `TokenAuth()` **之前**。
- 计数键（复用 `middleware/rate-limit.go` 的固定窗口 Lua + 内存兜底）：
  - `rl:preip:{ip}`：每 IP 每分钟请求数（宽容阈值，只挡异常）
  - `rl:preip:fail:{ip}`：认证失败计数（由 `TokenAuth` 失败分支回写）
  - `rl:prekey:{sha256(归一化key) 前 12 位}`：同一 key 的失败计数（防单 key 撞库）
- 认证失败路径：`TokenAuth` 返回 401 前不要写 `audit_logs`（会被灌爆，`apiduo_audit_denied.go` 的教训），只 `INCR` Redis 并采样写系统日志；每分钟由后台聚合器把「超阈值的 IP/key 前缀/次数」写成一条 `security` 审计事件。
- 统一错误形态：无效 key、已冻结、已过期在对外响应上保持同一错误码与文案（避免通过差异探测 key 是否存在）；详细原因只进审计。
- 性能：`rl:preip` 两个 Redis key 的准入在正常请求上只多 1 次 `EVALSHA`（与现有 `GlobalAPIRateLimit` 同量级）；可配置阈值，默认阈值应高于任何正常单 IP 用户。

### 4.2 闸门 1：Key 生命周期与最小权限

**状态机**（不推翻现有 `Status`，用「计算后的有效状态」）：

```
active ──(到期)→ expired
active ──(费用硬上限/高置信规则/管理员)→ frozen ──(到期自动/人工/二次验证)→ active
active ──(管理员/用户)→ revoked
frozen → revoked
active ──(轮换请求)→ rotation_required（旧 key 进入 grace，默认 5–15 分钟）→ revoked
```

- 存字段（新表 `token_security`，避免给高频读的 `tokens` 行加宽）：
  `token_id, key_version, frozen_until, freeze_reason, frozen_by, rotation_required_at, rotated_from_version, last_used_ip, last_used_ua_hash, last_used_country, risk_level, updated_at`。
- 冻结生效：写库后必须调用 `invalidateTokenCacheForMutation(token.Key)`（现有的 fence 机制），下次请求回源 DB 读到冻结态；缓存里的 `Status` 不可信超过一个 TTL。
- **一次性展示与轮换（P0 先收敛、P1 做完整）**：
  - P0：`POST /api/token/batch/keys` 下线或仅 root；`/:id/key` 增加冷却（如同一 key 24h 内只能查看一次）与二次验证/告警通知；新建 key 默认带过期时间（如 90 天，永不过期需显式选择并记录）。
  - P1：`key_hash = SHA-256(归一化后的 key)` 唯一索引（归一化必须先做：`TokenAuth` 会去 `Bearer`/`sk-` 前缀并按 `-` 切第一段，hash 必须和查询用同一归一化函数）；`GetTokenByKey` 先查 `key_hash`，过渡期兼容旧明文列，认证成功后回填；Redis 缓存键 `token:<HMAC(key)>` 不变；`GetTokenKey` / `GetTokenKeysBatch` 改为不可取回明文（只能轮换）。迁移必须改为「新增列 → 双写 → 双读 → 停写明文」，不能直接删列（`Token.Key` 被缓存 MAC、导出、model mapping、前端复制等多处使用）。
- 作用域（复用现有字段优先，缺的才加）：`ModelLimits`（已有）、`Group`/`AutoGroups`（已有）、`AllowIps`（已有，语义参考 `user_access_token_ip.go`：空=不限，解析失败=拒绝而不是放行）、**端点 scope**（新增，按 `relay` 的 format / 路由前缀划分：chat、messages、images、videos、audio、files、mcp、realtime）、流式/异步开关、单请求 `max_tokens` / 张数 / 时长上限。

### 4.3 闸门 2：Token 级预算与并发（P0 核心）

这是把「损失速率」从「用户级总量」压到「单 key 每秒可花的钱」。

- **先预估再预占**：`PrepareRequestBilling` 已有估算、定价、预扣链路（`relay/request_billing.go`）。风控在其之前用同一份估价结果做预算判定，**风控只读估价，不改账务**。
- 三类窗口（Redis，token 维度，仅当该 token 配置了预算才执行——未配置走短路 0 往返）：
  - `rpm`：每分钟请求数（固定窗口或令牌桶，边界突发接受度与现有限流一致）。
  - `quota`：每分钟/每小时费用窗口，键 `risk:tok:{token_id}:q:{window}`，`INCRBY estimated_quota`，`TTL = window`。硬上限直接 429；软上限触发降速（P1）。
  - `inflight`：同步在途租约（ZSET，Lua 原子：清理过期 → `ZCARD` → `< limit` 则 `ZADD now+ttl request_id`；释放 `ZREM`；TTL `max(60s, 模型 P99×2)` 上限 15 分钟，见 `docs/apiduo/user-inflight-and-token-rate-limit-2026-11-21.md` 的完整判定）。`ConcurrencyLimit` 默认 0 = 不限，上限 1000。
- **权重（按成本，不按请求数）**：普通文本按预估输入 token；流式按 `max_tokens`；图片按 `n`×尺寸/质量单价；视频按时长/分辨率；异步按提交时的预估上限预占。权重只影响预算与 inflight 计数，不进入结算。
- **重试幂等**：同一 `request_id`、同一用户请求内部的渠道重试（`RetryTimes`）不重复计费用窗口、不重复占租约；只对 `attempt` 记账。渠道切换失败由渠道侧（5xx/timeout）承担，不计入用户探测预算。
- **失败分类计数**：
  - 计探测预算：`auth_invalid`、`ip_denied`、`scope_denied`、`model_not_found`、`parameter_invalid`、`billing_rejected`。
  - 不计用户预算：`upstream_5xx`、`timeout`、`client_cancelled`（但要释放 inflight 并退款）。
- **异步任务**：
  - 提交时占「未终态任务计数」+ 任务预估费用；终态（CAS 结算/退款）释放。
  - 前提：`Task` 表加 `TokenId` 列 + `(token_id, status)` 联合索引，回填未终态任务（`docs/apiduo/user-inflight-and-token-rate-limit-2026-11-21.md` §8）。没有这列之前，异步侧只能做提交速率，做不了按 token 的未终态并发。
  - 任务轮询（GET）：按 token/IP 限流，不计入调用 RPM 与费用窗口（避免正常轮询被误伤）。
- **释放路径**：所有占位用 `defer`/统一钩子释放：正常返回、SSE 结束、客户端断连、panic、渠道重试；进程崩溃靠 TTL 回收 + 启动时对账告警。

### 4.4 闸门 3：行为风控与处置

**判定顺序（硬失败永远先于风控）：**
`认证 → 状态/过期 → IP 白名单 → 分组/模型/端点 scope → 参数上限 → 硬预算/并发 → 行为规则 → 放行`。
硬失败的 token 不允许被风险引擎「放行」。

**实时规则（P1 全部先 shadow）——只列真正有区分度、可解释的：**

| 规则 id | 维度 | 条件（示例，需 shadow 校准） | 默认动作 |
|---|---|---|---|
| R-IP-SPREAD | token | 10 分钟内活跃 IP 数 ≥ 5 | shadow → 通知 |
| R-IP-CONC | token | 同一 token 2 分钟内来自 ≥ 2 个不同国家/ASN 并发 | throttle |
| R-IP-NEW | token | token 首次从新国家/新 ASN 使用，且同时调高价模型 | 通知 → challenge（P2） |
| R-IP-DENY | token/IP | `AllowIps` 拒绝后 5 分钟内持续重试 ≥ 20 次 | throttle → 自动短冻结 |
| R-COST-BURST | token | 1 分钟费用 > 该 token 7 日 P95 的 5 倍（或绝对硬上限） | throttle / freeze（硬上限） |
| R-QUOTA-HARD | token | 费用窗口达到配置硬上限 | 429（确定性，不是规则） |
| R-FAIL-PROBE | token/IP | 5 分钟内失败率 > 80% 且涉及 ≥ 5 个不同模型/端点 | throttle |
| R-USER-FANOUT | user | 同一用户 10 分钟内新建 ≥ N 个 key 并立即高频调用 | 告警（批量注册信号） |
| R-SHARE-IP | IP | 同一 IP 1 分钟内出现 ≥ N 个不同用户且均调用成功 | 告警 / 降低新用户初始额度（P2） |
| R-INVALID-KEY | IP | 每分钟无效 key 尝试 > 阈值（闸门 0 的聚合结果） | 闸门 0 直接 429 |

- **阈值配置**：`risk_rules` 表 + 本地缓存（带 `version`），发布即刷新；每条记录 `rule_id, version, mode(shadow|enforce), scope, condition, threshold, action, ttl_seconds`。
- **动作分级**：
  - L0 观察：写 `risk_decisions`，不改响应（shadow）。
  - L1 降速：临时收紧该 token 的 RPM/并发/单请求上限（TTL 生效，到期自动恢复）。
  - L2 挑战（P2）：控制台重新登录/MFA 后解除；只在有现成验证能力的路径做，不要新造一套验证码系统。
  - L3 冻结：短 TTL（默认 30 分钟）自动冻结 + 通知；用户可在控制台看到原因并自助轮换（轮换即新 key、旧 key 进入 grace 后撤销）。
  - L4 人工：永久撤销全部 token、封禁用户、扩大冻结到关联账户，必须管理员操作并写审计。
- **不做总分自动封禁**：如需评分，只用于告警排序/运营队列优先级；自动冻结条件必须是上表中可逐条解释的硬规则。
- **误伤控制**：新规则默认 shadow ≥ 1 周；企业 NAT/CI 出口/固定代理支持带到期时间的白名单；优先降速与通知，冻结保持短 TTL；每个规则记录 `observed` 与 `threshold`，方便事后解释「为什么被拦」。

### 4.5 证据链：审计、日志与取证

**三层分工（不合并、不双写全量）：**

| 层 | 存什么 | 现状 | 本次方案 |
|---|---|---|---|
| `audit_logs`（CH/日志库） | 管理操作、登录、安全事件、PAT 请求、**token 生命周期动作** | 已有，含 `token_ref`/`request_id`/`ip`/`ua`/`other` | 新增 action：`token.frozen/unfrozen/rotated/revoked/scope_changed/budget_changed`、`risk.rule_hit`（聚合后的超阈值摘要）、`risk.invalid_key_throttled`；继续只存指纹与 `token_hint`，绝不存明文 |
| `logs`（CH/日志库） | 每次调用的消费/错误事实：`request_id`、`token_id`、`ip`、`quota`、tokens、channel | 已有 | `logs.other` 增加 `risk` 摘要：`{decision, rule_ids, score, inflight}`；**不新增列**，CH/MySQL/PG 方言一致 |
| `risk_decisions`（新，小表，仅异常） | 非放行决策与状态变更：`event_time, request_id, user_id, token_id, ip, ip_prefix, route, model, decision, rule_ids, observed, threshold, action, expires_at` | 无 | 只在 `decision != allow` 或状态变化时写；按天/月分区，保留期长于 `logs`；对 `request_id`、`token_id` 建索引/跳数索引 |

- **关联键**：`request_id` 是唯一贯穿 `logs` ↔ `risk_decisions` ↔ `audit_logs` 的键（`model/log.go` 已有 `idx_logs_request_id`；`AuditLog` 已有 `RequestId` 字段）。`token_ref`（指纹）只用于面板 PAT；推理 key 用 `token_id` + 轮换版本，不落 key 本身。
- **IP 独立记录**：`risk_decisions` 与安全审计的 IP 直接取 `c.ClientIP()`，**不受用户 `record_ip_log` 偏好影响**（缺口 4）；对外展示与导出时可只给前缀/地区（隐私取舍见 §10）。
- **用户侧自查（P1）**：令牌详情页显示：状态/原因/到期、最近使用 IP/时间、近 24h 调用与费用、命中的风控事件（只读）、一键轮换/冻结；不暴露渠道名、上游错误原文、其他用户的关联信息。
- **管理员侧取证（P1）**：按 `token_id / user_id / request_id / ip / 时间 / 规则 id` 检索 `risk_decisions`；从一条决策跳到同 `request_id` 的 `logs`（成本）与 `audit_logs`（操作）；导出脱敏证据；管理员每次查看/导出同样写审计。

---

## 5. 数据模型（最小新增集合）

```text
token_security                     -- 每 token 一行（低频更新，不挤占 tokens 热行）
  token_id PK, key_version, engine_status(enabled|frozen|revoked|rotation_required),
  frozen_until, freeze_reason, frozen_by, rotation_required_at,
  last_used_ip, last_used_ua_hash, last_used_country, risk_level, updated_at

risk_rules                         -- 规则配置（后台可改、本地缓存）
  rule_id, version, name, enabled, mode(shadow|enforce), scope,
  condition_json, threshold_json, action, ttl_seconds, updated_by, updated_at

risk_decisions                     -- 非放行决策（生产落 CH；本地测试落主库）
  event_time, request_id, user_id, token_id, ip, ip_prefix, route, model,
  decision(throttle|challenge|freeze|deny), rule_ids, observed, threshold,
  action, expires_at
  -- index: (token_id, event_time), (request_id)
```

- `tokens` 表只考虑加一个 `ConcurrencyLimit`（若采纳 2026-11-21 设计稿）或完全放到 `token_security`，避免大行反复写。
- 预算值（RPM/费用/并发）建议直接放 `token_security`（或 `tokens` 的可空列），未配置=不限，保持现有用户行为不变。
- 所有新增表/列必须兼容 SQLite / MySQL / PostgreSQL（`model/main.go` 迁移）；`risk_decisions` 的 CH 表在日志库初始化处单独 DDL。

### 关键接口（骨架，不写实现）

```text
POST /api/token/                     -- 扩展入参：expires_at, max_rpm, max_quota_per_minute,
                                        max_concurrency, allowed_endpoints, allow_stream, allow_async
                                      -- 响应仅在创建时返回一次完整 key
POST /api/token/:id/rotate           -- 生成新版本 key，旧 key grace_until 后失效；响应只返回一次新明文
POST /api/token/:id/freeze           -- body: {reason_code, until}（用户可冻结自己的 key；管理员可冻结任意）
POST /api/token/:id/unfreeze         -- 管理员或二次验证后自助
GET  /api/token/:id/security         -- 状态、原因、到期、最近使用、预算配置
GET  /api/token/:id/risk-events      -- 用户自查（脱敏）
GET  /api/admin/token-risk/decisions -- 管理员检索（AdminAuth + 现有审计）
POST /api/admin/token-risk/decisions/:id/reverse  -- 撤销误判动作
```

错误码约定：`concurrency_limit_exceeded`、`quota_window_exceeded`、`token_frozen`、`token_ip_denied`（与现有限流/余额不足码分开，便于客户端区分「重试」与「换 key/联系客服」）。

---

## 6. 与现有模块的接入点（按改动面排序）

| 文件 / 函数 | 接入内容 | 注意 |
|---|---|---|
| `router/relay-router.go`、`router/video-router.go`、`mcp/router.go`、`router/task-plugin-protocol-router.go`、`router/file-relay-router.go` | 在 `TokenAuth()` 前挂闸门 0；在 `ModelRequestRateLimit()` 之后、`Distribute()` 前挂闸门 2 预算/并发 | 三条树各挂一次，只挂 `/v1` 会被 video/MCP/task 绕过（2026-11-21 设计稿已指出） |
| `middleware/auth.go` `TokenAuth` | IP allowlist 拒绝、状态/过期失败时回写闸门 0 的失败计数；冻结态判定优先于缓存 | 不改错误信封；对外不泄露「key 是否存在」 |
| `middleware/rate-limit.go` | 新增认证前 key 命名空间与 429 契约；复用固定窗口 Lua | 不改现有 `GlobalAPI/Critical` 行为 |
| 新中间件 `middleware/token-risk.go` | 闸门 2 预占 + 闸门 3 规则判定；`limit==0` 短路 | 默认路径 0 Redis 往返 |
| `relay/request_billing.go` `PrepareRequestBilling` | 暴露/复用估价结果给风控（只读） | 绝不改结算真源 |
| `relay/relay_task.go`、`service/task_billing.go` | 异步提交占位、终态释放、`task_id` 关联 | 必须 CAS 幂等；需 `tasks.token_id` 迁移 |
| `model/token.go`、`model/token_cache.go` | 状态机字段、轮换、hash 查找（P1）；写作后 `invalidateTokenCacheForMutation` | `Token.Key` 多个读取点，迁移分步 |
| `controller/token.go` `GetTokenKey`/`GetTokenKeysBatch`/`AddToken`/`UpdateToken` | 明文一次展示、轮换、冻结、预算入参 | 延续 `TokenOperationAudit` 与 i18n 文案约定 |
| `middleware/audit.go` `TokenOperationAudit` | 新动作埋点 | 复用现有 `auditResponseWriter` 成败判定 |
| `model/log.go` `Log` / `RecordConsumeLog` / `RecordErrorLog` | `other.risk` 摘要由 `service/log_info_generate.go` 附加 | 不新增列；`other` 已有 JSON 快照机制 |
| `model/audit_log.go` | 新 category/action 校验；`ValidAuditCategory` 白名单 | 审计表独立于 logs 的保留期 |
| `web/src/features/...` | 令牌创建/详情/安全页、审计页新增 risk 视图 | 文案走 `i18n/apiduo`；管理页入口按「扩展」注册约定 |

---

## 7. 权衡与边界

1. **性能**：默认路径（未配置预算）只多一次内存判断；配置了预算的 token 每请求多 1–2 次 Redis 往返（准入 + 释放），与现有 `ModelRequestRateLimit`（最多 6 次）同量级。Redis 必须设 10–20ms 短超时并 fail-open；否则限流器自己就是故障源。
2. **误伤**：企业 NAT 多用户共 IP、CI 轮换出口 IP、移动网络 IPv6 临时地址、代理/VPN、任务集中提交都会触发 IP 规则。所以：IP 维度规则只做降速/告警，冻结只看「token 维度高置信条件」；白名单必须带到期时间。
3. **一致性**：Redis 计数是控制面，不是账务；`logs` 是消费事实，`risk_decisions` 是决策事实，`tasks` 是异步状态真源。任何重复事件都要有幂等键（`request_id + event_type`）。
4. **ClickHouse 写入量**：全量调用事件不写新表；`logs.other` 只加固定几个小字段，随现有异步 writer 走（`LOG_WRITER_ASYNC=true` 是请求路径不写 CH 的前提）。非放行决策才写 `risk_decisions`，量级远低于调用量。
5. **隐私**：长期存储用 IP 前缀/地区，完整 IP 短期保留；UA 只留 hash + family；对外导出脱敏。
6. **风控引擎故障**：放行 + 告警，不拒绝；冻结状态要求从主库或强一致缓存读，不依赖长 TTL 本地缓存。

---

## 8. 验收指标与对抗用例

**上线观察指标**：令牌级 429 比例、shadow 命中率、自动冻结次数、人工解冻/误冻结率、无效 key 的 DB 查询次数（闸门 0 生效后应显著下降）、inflight 泄漏数、预估 vs 实际 quota 偏差、风控 P99 延迟增量、Redis 错误率、`risk_decisions` 写入延迟。

**对抗用例（每项都是测试用例，不只是指标）：**
- 盗刷：新 IP 调用；同 key 两地并发；1 分钟切 20 个 IP；IP allowlist 拒绝后持续重试；泄露 key 连续调高价图片/视频；泄露 key 轮换后旧 key 继续用；同 key 多 UA 并发。
- 滥用：多 key 同步刷同一模型；固定窗口边界突发；失败模型/端点探测；异步任务批量提交；高频任务轮询；渠道失败重试风暴不重复扣用户预算。
- 恢复与一致性：Redis 中途不可用（放行+告警）；预占后进程 kill（TTL 回收）；结算前崩溃（对账）；异步 worker 重复领取（CAS 只结算一次）；ClickHouse 不可写（请求不受阻，事件补写）；管理员冻结后缓存 TTL 内即时生效；三库迁移重复执行幂等。

---

## 9. 对 Codex 初稿的核对与纠偏

| 初稿说法 | 核对结果 | 处理 |
|---|---|---|
| PAT 接口是 `/api/user/access-token` 等 | 实际是 `/api/user/access_tokens`（`router/api-router.go`） | 更正 |
| `ModelRequestRateLimit`「按模型或分组配置限制」 | 主体是用户；分组专属配置时为「用户:分组」；无模型维度、无 token 维度；受 `ModelRequestRateLimitEnabled` 总开关 | 更正，列为缺口 |
| 「已有部分用户 inflight 和任务轮询机制」 | 令牌在途并发仍是 `docs/apiduo/user-inflight-and-token-rate-limit-2026-11-21.md` 设计稿，代码没有；`CodingConcurrencyLimit` 只是订阅套餐字段 | 更正，列为 P0 |
| 新增 48 字段 `token_risk_events` 承载全量调用事件 | 与 `logs` 双写、CH 写放大、口径分叉 | 改为 `logs.other.risk` 摘要 + `risk_decisions` 只写非放行决策 |
| 0–29/30–49/70+ 总分分档自动冻结 | 难解释、误伤不可控、易被绕过 | 改为高置信硬规则触发冻结；评分只做排序与告警 |
| 未提及明文取回接口、认证前无 IP 限流、`logs.ip` 受用户偏好影响 | 代码核实均存在（§1.2 缺口 2/1/4） | 补入 P0/P1 |

---

## 10. 待决策问题（需要产品/运维拍板）

1. 推理 key 是否允许永不过期？新建默认有效期定多久（建议 90 天）？
2. `POST /api/token/batch/keys` 是否直接下线？`/:id/key` 改为「仅创建/轮换时展示一次、之后不可再取回」是否可接受（会影响现有面板的复制按钮与客户习惯）？
3. 冻结是否允许用户自助解冻？还是必须轮换 key 或管理员操作？
4. 预算单位：quota（内部整数）还是 ¥/美元展示？默认 token RPM/费用/并发的初始值。
5. 费用硬上限是否计入「预估」而非「实际结算」？（必须计入预估，否则超限前已烧完；需接受预估偏高带来的少量误拒）
6. 异步任务 token 归属需要 `tasks.token_id` 迁移与未终态回填，窗口期内是否接受只看提交速率？
7. IP 地理/ASN 数据来源（本地库 vs 第三方）与隐私保留期；长期是否只存 IP 前缀？
8. 风控服务不可用时的默认策略确认：限流/判定 fail-open，冻结 fail-closed（读主库）——是否接受？
