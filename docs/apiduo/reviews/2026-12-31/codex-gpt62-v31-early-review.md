### 1. 总体裁决

`APPROVE_WITH_CHANGES`

主干架构方向成立，身份表、`Intent` 隔离、统一 `setupLogin`、PAT 路由纪律和迁移挂点均有源码依据。但 v3.1 仍有 6 个 P1 级流程闭环或契约缺口，集中在 `sms/send` 鉴权模型、休眠/设备补验、换绑 step-up 生命周期、云端核验回滚和前端落点。无 P0；这些 P1 修订后可以开工。

---

### 2. 确认缺陷清单

#### P1-1 `sms/send` 的鉴权模型自相矛盾

**v3.1 位置与小节**  
§4.1、§8.1。

**源码证据**  
`middleware/auth.go:55-145` 显示标准入口只有 `UserAuth()` / `TryUserAuth()` / `authHelper()`。v3.1 又要求 `sms/send` 作为匿名路由“不挂 `UserAuth`、也不挂 `TryUserAuth`”。

**故障或攻击推演**  
§4.1 规定 `bind`、`phone_rebind` 必须已登录，`wx_bind` 必须有 `wx_pending` Cookie；但 §8.1 又把 `sms/send` 归为匿名接口且不挂任何鉴权中间件。实现者只能手工解析会话，容易漏掉“拒 PAT”和 `ValidateAuthSession`，或者把绑定/换绑发码误做成匿名可发。

**具体修复建议**  
拆成两个清晰入口，或保留单一路由但明确条件鉴权：

- `POST /api/apiduo/auth/sms/send`：仅 `login`、`password_reset`、`wx_bind`，匿名或 `wx_pending` Cookie 校验。
- `POST /api/apiduo/auth/sms/send-session`：仅 `bind`、`phone_rebind`，挂会话中间件并在 handler 内显式拒 PAT。

若坚持单一路由，必须在 §8.1 写明“`sms/send` 挂 `TryUserAuth`，公开 scene 忽略身份，受保护 scene 必须调用 `GetSessionAuthIdentity` 且 PAT 一律 403”。

---

#### P1-2 休眠补验与新设备短信确认缺少发码 scene 和端点

**v3.1 位置与小节**  
§4.1、§4.2 第 2/3 点、§4.3.3 第 3 点、§8.2。

**源码证据**  
`model/auth_flow.go:51` 的 `Intent` 为 `varchar(16)`，本身可存任意短字符串；`model/auth_flow.go:133-135` 的 `applyAuthFlowMatch` 已支持按 `Intent` 精确过滤。

**故障或攻击推演**  
§4.1 的 scene 枚举只有 `{login, bind, phone_rebind, password_reset, wx_bind}`，没有休眠补验或新设备确认专用 scene。§4.2 和 §4.3.3 又要求 `dormant/verify` 以 `method="sms"` 消费“专用设备确认 flow”，但 §8.2 没有对应发码端点。结果是新设备微信登录的 QRLJacking 缓解措施无法闭环，实现者可能复用 `login` scene，削弱用途隔离。

**具体修复建议**  
新增 `scene="device_confirm"` 或独立 `Purpose="auth_device_sms"`，并补一个发码端点：

- `POST /api/apiduo/auth/device/sms/send`
- 请求体只带 `dormant_id` 或 `device_flow_id`
- 服务端从 flow 中查出目标用户已绑手机号，绝不接受客户端传手机号
- `dormant/verify method="sms"` 只消费该专用 Purpose/Intent

---

#### P1-3 换绑路径的 step-up grant 生命周期描述不一致

**v3.1 位置与小节**  
§4.4 换绑行、§5.3、§8.2。

**源码证据**  
`model/auth_flow.go:83` 定义 `AuthSessionIdentity`；`model/auth_flow.go:250-300` 的 `ConsumeAuthFlowWithAction` 支持事务内消费。

**故障或攻击推演**  
§4.4 描述的是单请求内“先校验 step-up 凭证并签发 `stepup_grant` → 云端验新号短信 → 单事务消费两个 flow”。§5.3 和 §8.2 又定义了独立的 `/step-up/verify` 端点，语义变成“先拿 grant，再提交 `/phone/rebind`”。两种路径混写会导致：

- 前端不知道该一次提交还是两次提交；
- `context_hash` 绑定的 `sms_flow_id` 在重发验证码后是否失效不明确；
- grant 签发和消费可能被拆成两个事务，破坏“先收齐、后单事务原子核销”的设计目标。

**具体修复建议**  
明确二选一。建议保留 §4.4 的单请求模型：

- `/phone/rebind` 请求体同时带 `step_up_credential`、`sms_flow_id`、`sms_code`
- handler 内先验凭证并创建 `stepup_grant`，`context_hash` 绑定 `sms_flow_id`
- 云端验码通过后在同一事务内消费 SMS flow 和 grant
- `/step-up/verify` 仅保留给其他敏感操作，或在本场景删除

若必须两阶段，则接口表需明确 `/phone/rebind` 额外接收 `grant_token`，且 `context_hash` 绑定目标手机号哈希而非一次性 `sms_flow_id`，避免重发码后 grant 作废。

---

#### P1-4 云端 PASS 后本地事务回滚的重试语义未定义

**v3.1 位置与小节**  
§4.1 验证流程第 3 步、§4.4 换绑行。

**源码证据**  
`model/auth_flow.go:250-300` 的 `ConsumeAuthFlowWithAction` 在 action 失败时回滚整个事务，本地 flow 会恢复为未消费状态。

**故障或攻击推演**  
`CheckSmsVerifyCode` 可能在 `PASS` 后使云端验证码失效。若云端已 PASS，但本地事务因目标手机号被并发占用、会话刚好失效或数据库异常而回滚，会出现：

- 本地 `auth_flows` 仍可重试；
- 云端验证码已被消费；
- 用户重输同一码永远失败；
- 换绑流程表现为死锁。

v3.1 只对“网络超时”声明“码本身未变，重试安全”，没有定义 PASS 后回滚的语义。

**具体修复建议**  
在规范中显式规定恢复路径：

- 若 PNVS 官方确认 `CheckSmsVerifyCode` 是一次性消费，则云端 PASS 后本地事务一旦失败，立即把本地 flow 标记为 `consumed_at`，提示用户重新发码；
- 若云端不消费，则在文档中写明“PASS 可重试”并加入集成测试；
- 更稳妥的做法是切换到本地生成码的 `SmsProvider`，把验证码哈希也放进本地事务，彻底消除外部副作用。

---

#### P1-5 `/console` 已登录态的 handoff 下一步没有渲染界面

**v3.1 位置与小节**  
§4.3.1 第 ④ 步、§8.3。

**源码证据**  
v3.1 自己写明前端 Hook 同时挂在登录页和 `authenticated-surface-layout.tsx`，但没有为 `/console` 定义 `verify_phone_for_wechat`、`device_sms_required`、`dormant_verify` 或 2FA challenge 的渲染组件。

**故障或攻击推演**  
已登录用户在 `/console` 触发 `POST /wechat/handoff` 后，若后端返回 `next_step:"verify_phone_for_wechat"` 或 challenge，当前页面没有表单落点。用户会看到无响应或被错误跳转，流程中断。

**具体修复建议**  
在全局认证壳层增加一个 handoff 模态/overlay，统一处理：

- `verify_phone_for_wechat`
- `device_sms_required`
- `dormant_verify`
- `LoginChallenge`

或者后端在已登录态直接返回一个可跳转的安全中心 URL，由前端路由到能渲染这些状态的页面。

---

#### P1-6 微信绑定分支 B 与休眠补验的意图保留未闭环

**v3.1 位置与小节**  
§4.3.2 分支 B、§4.2 第 2 点、§8.2 `dormant/verify`。

**源码证据**  
§8.2 的 `dormant/verify` 请求体只写了 `{dormant_id, method, password}`，没有 `bind_intent_id` 或 `pending_id` 字段。

**故障或攻击推演**  
分支 B 说“休眠补验通过登录后再弹绑定确认”，但没有说明：

- 原 `wechat_pending` flow 如何跨 `dormant/verify` 保留；
- `bind_intent_id` 是否透传；
- `method="wechat"` 补验与最初的新微信绑定意图如何区分；
- 补验扫码的 openid 是否必须是用户已绑定的旧微信，而不是待绑定的候选微信。

实现时容易丢失待确认绑定，或把补验微信误当成待绑微信。

**具体修复建议**  
在 `dormant_step` Payload 中加入 `resume_pending_id`，并规定：

- `dormant/verify` 只消费 `dormant_step`，不消费 `wechat_pending`
- `method="wechat"` 仅接受用户已绑定的 `wechat_open` openid
- 补验成功并 `setupLogin` 后，`GET /wechat/pending-bind` 用当前会话 + `__Host-wx_pending_<id>` Cookie 找回原绑定意图
- 响应中返回 `resume_pending_id`，前端据此弹确认卡

---

#### P2-1 `auth_handoff_hint` Cookie 应使用 `__Host-` 前缀

**v3.1 位置与小节**  
§4.3.1 第 ③ 步。

**证据**  
RFC 6265 §5.2 的 Domain 属性允许子域为父域设置 Cookie；`__Host-` 前缀则强制无 Domain、Path=/、Secure。

**故障或攻击推演**  
`auth_handoff_hint_<id>` 未加 `__Host-`，若同父域下存在可控或 vulnerable 子域，攻击者可批量种植 hint Cookie，造成 Cookie Bomb 或诱导前端提交无效 handoff。虽然秘密 Cookie 仍受 `__Host-` 保护，不能直接伪造登录，但可干扰合法交接。

**具体修复建议**  
改为 `__Host-auth_handoff_hint_<cookie_id>`，保持非 HttpOnly 但强制无 Domain、Path=/、Secure，并由前端限制最多处理 8 个 hint。

---

#### P2-2 `dormant/verify method="password"` 缺少独立失败计数

**v3.1 位置与小节**  
§4.2 第 2 点、§8.2。

**故障或攻击推演**  
该端点匿名且只靠 IP 限流，没有像 SMS flow 一样的 `failed_attempts` 上限。SIM Swap 攻击者若已通过短信触发休眠闸，可在 10 分钟 TTL 内尝试暴力猜密码。

**具体修复建议**  
在 `dormant_step` Payload 中加入 `failed_attempts`，用 `UpdateAuthFlowPayload` CAS 递增，5 次失败即作废 flow，并叠加 IP/用户维度限流。

---

#### P2-3 `password/reset-by-sms` 的 MFA 后续端点未定义

**v3.1 位置与小节**  
§4.4 找回/重置密码行、§8.2。

**故障或攻击推演**  
策略上要求已开 2FA/Passkey 的账号“必须额外通过 TOTP 或人工核验”，但接口表只有 `password/reset-by-sms`，没有提交 TOTP 或进入人工流程的后续端点。实现者只能返回错误，无法形成可用的找回路径。

**具体修复建议**  
补充以下之一：

- `POST /api/apiduo/auth/password/reset/verify-mfa`
- 或在 `reset-by-sms` 中显式支持 `totp_code`，并把 MFA 结果绑定到同一个 reset flow
- 对 Passkey-only 用户明确返回人工申诉指引，不做静默失败

---

### 3. 已核实无误的关键点

- `AuthFlow.Intent` 字段真实存在，且 `applyAuthFlowMatch` 会把非空 `Intent` 拼进 SQL 条件，scene 隔离的技术基础成立。见 `model/auth_flow.go:51`、`model/auth_flow.go:133-135`。
- `UpdateAuthFlowPayload` 支持带 `expected` 的 CAS 更新，可用于 `failed_attempts` 原子递增。见 `model/auth_flow.go:293`。
- `ConsumeAuthFlowWithAction` 在同一事务内先原子标记 `consumed_at`，再执行 action，action 失败会整体回滚。见 `model/auth_flow.go:250-300`。
- `rateLimitFactory(maxRequestNum int, duration int64, mark string)` 签名与 v3.1 描述一致，`ASMS`、`AVFY`、`AWXS` 不与现有 `GW`、`GS`、`GA`、`CT`、`RF`、`UC:*`、`DW`、`UP` 冲突。见 `middleware/rate-limit.go:164-175`。
- `model/main.go:484-489` 的 `coding-plan` 迁移块确实是语句级挂点，追加 4 行调用不会新增标记块，合并预算 `files +0 / blocks +0 / added +4 / deleted +0` 成立。
- `controller/user.go:917-932` 的上游改密顺序与 §4.4 `password/set-initial` 的调用链一致，旧 `identity` 贯穿 `ChangeUserPassword` → `PublishUserAuthCache` → `AdvanceCurrentSessionToUserVersion` 是正确方向。
- `model/user_auth_cache.go:189-214` 确认 `IncrementUserAuthVersionWithTx` 只递增 `users.auth_version`，不改 `user_sessions.version`，与 `service/auth_session.go:200-224` 的 CAS 推进逻辑匹配。
- `model/user.go:753-754` 确认 `InsertWithTx` 会把 `AffCode` 覆写为 4 位随机串，v3.1 避开该陷阱的理由成立。
- `UserAuthIdentity` 的双唯一索引与 `SubjectHash` 设计能同时解决“同一用户同渠道唯一”和“大小写敏感 openid 判重”两个问题，方向正确。
- PAT 路由规则中 `accessTokenSessionRule` 对 legacy PAT 同样拒绝，配合 `GetSessionAuthIdentity` 可实现“绑定/换绑/解绑一律拒 PAT”。

---

### 4. 待验证假设

- PNVS `CheckSmsVerifyCode` 在返回 `PASS` 后是否会使该验证码失效，附件中无官方文档证据。需查阿里云 PNVS 官方接口说明或做集成测试，直接决定 P1-4 的修复方式。
- `GetUserCache` 在 `RedisEnabled=false` 时是否稳定回源数据库，附件未给出该函数实现。若其无 Redis 分支不是读库，`password/set-initial` 的第 ④ 步会失败。
- 全局 `AccessTokenAudit` 是否会包裹所有 `/api` 路由，还是仅在 `authHelper`/`TryUserAuth` 内触发，附件不足以完全确认；需查路由组装处。
- 阿里云验证码 2.0 的 `T001`/`T002`/`CertifyID` 语义需要以官方文档为准，附件只给了 v3.1 的转述，未附原始规范。
- 同父域是否存在可控子域决定了 P2-1 的实际可利用性；若所有子域均由同一运维面严格管控，该问题降级为纵深防御。