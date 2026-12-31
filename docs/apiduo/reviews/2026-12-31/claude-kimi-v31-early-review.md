### 1. 总体裁决
**`APPROVE_WITH_CHANGES`**。主干方向（`passport.tokenduo.cn` 单一回调域 + `__Host-` 发起 Cookie 防 Login CSRF + 先完整登录含 MFA 再确认绑微信 + 密码初始设置复用上游会话推进）成立，源码引用大体准确。但 v3.1 新改的逻辑存在 **5 组 P1 闭环/并发缺陷**（`sms/send` 鉴权中间件与 scene 要求互斥、休眠与新设备短信/微信补验无闭环、`UpdateAuthFlowPayload` 无法顺延 `ExpiresAt`、换绑回滚重试悖论与锁序倒挂、`phone/bind` 和短信重置漏写原子消费短信 flow）。上述均为**文档级修订**，改完 P1 后即可开工 P1 编码，无需推翻架构重做。

### 2. 确认缺陷清单

#### P1-1 `sms/send` 声明不挂任何鉴权中间件，与 `bind`/`phone_rebind` 必须登录会话互斥
- **位置**：§4.1（第 119 行）vs §8.1（第 393 行把 `sms/send` 列入“不挂 `UserAuth`、也不挂 `TryUserAuth`”）。
- **证据**：`middleware/auth.go:170-183`：`GetSessionAuthIdentity` 读取 `GetAuthIdentity(c)` 或 `c.GetInt("id")`/`session_id` 等上下文，这些值由鉴权中间件写入；未挂时恒为空并返回 `false`。
- **推演**：handler 若校验登录态，则所有正常用户发绑定/换绑码 100% 失败；若因上下文为空而放行，匿名者可随意发起 `bind`/`phone_rebind` flow。且发码时未把会话 `UserId`/`SessionId` 写进 `auth_sms` flow，消费端无法核对“给谁发的码”。
- **修复**：`sms/send` 改挂 `TryUserAuth()`（保留 `accessTokenAnyRule`），或 handler 内显式校验浏览器会话。明确规定：`scene ∈ {bind, phone_rebind}` 时强制 `GetSessionAuthIdentity(c)` 为 true（拒一切 PAT），并把 `UserId`/`SessionId` 写入 `auth_flows` 列，`phone/bind`、`phone/rebind` 在 `AuthFlowMatch` 中一并匹配 `UserId`/`SessionId`。

#### P1-2 休眠/新设备 `method="sms"` 无发码 scene 与闭环；`dormant_wechat` 在 handoff 无分支
- **位置**：§4.1 第 119/123/124 行；§4.2 第 146–150 行；§4.3.2 第 194–206 行；§4.3.3 第 218 行；§8.2 第 414 行。
- **证据**：`model/auth_flow.go:132-134`（`Intent` 非空即拼 SQL `WHERE`）；`model/auth_flow.go:51`（`Intent` 为 `varchar(16)`）；`controller/user.go:165-169`（challenge 直接返回）。
- **推演**：
  1. 新设备微信登录返回 `device_sms_required`（第 218 行）时，前端调哪个发码接口、传什么 `scene`/`Purpose`/`Intent` 完全未定义。`sms/send` 写死 `Purpose="auth_sms"` 且 scene 白名单无 `device_confirm`，而第 150 行又说要消费“专用 Purpose”的设备确认 flow，流程无法闭合（人机验证 `captcha_param` 如何过也未交代）。
  2. `wechat/start` 允许 `intent="dormant_wechat"`（第 148 行），但回调统一走 `redeem` → 302 `/console` → `POST /wechat/handoff`（第 168/177/179 行）。§4.3.2 只定义了 `login` 和 `bind_current_session` 两种 intent 分支，`dormant_wechat` 落入未定义分支，可能被误当成“未绑微信首登”去引导绑手机号，休眠补验断链。
  3. 第 124 行“每个消费端点硬编码固定单一 `Intent`”对承接多种 flow 的 `dormant/verify` 不可执行。
- **修复**：补专用端点 `POST /auth/dormant/sms/send`（校验 `__Host-dormant_` 或设备确认 Cookie + 人机验证，向目标账号已绑手机号发码，写 `Purpose="auth_device_sms"`、`Intent="device_sms"`（9 字符 ≤16）、Payload 绑定目标 `user_id` 与中间态 flow ID）；在 §4.3.2 增加 `intent=="dormant_wechat"` 分支：核对 `__Host-dormant_` Cookie 与 `dormant_step` 匹配 → 扫出的 `openid` 属于该 `user_id` → 原子消费 `dormant_step` → `setupLogin`；将 §4.1 规则改为“按 (端点, method) 映射固定的 `(Purpose, Intent)` 白名单”。

#### P1-3 分支 B 用 `UpdateAuthFlowPayload` 顺延 `ExpiresAt` 无效，跨休眠后绑定意图断链
- **位置**：§4.3.2 第 197、201 行；§4.2 第 146 行；§8.2 第 414 行。
- **证据**：`model/auth_flow.go:297-299`：
  ```go
  result := applyAuthFlowMatch(DB.Model(&AuthFlow{}), token, match).
      Where("consumed_at IS NULL AND expires_at > ? AND payload = ?", time.Now(), expected).
      Update("payload", payload)
  ```
  只更新 `payload` 列；过期判定在 `model/auth_flow.go:231` 和 `:255`（`expires_at > now`）。
- **推演**：`wechat_pending` 的 `expires_at` 绝不会被顺延，仍是初始 10min。用户找 TOTP 硬件或先走休眠闸（`dormant_step` 自身也是 10min，`dormant/verify` 验证成功后才去确认绑定），一旦总耗时超过初始 10min，意图 flow 过期，`pending-bind`/`bind/confirm` 永久失败。此外 `dormant_step` Payload（第 146 行）未存 `pending_id`，§8.2 `dormant/verify` 返回说明也未携带 `pending_bind` 提示，前端休眠补验登录后不知道该弹绑定确认卡；`__Host-wx_pending_` Cookie 的 `Max-Age` 未规定，若按 10min 下发会更早失效。
- **修复**：在自有 `model` 文件写带 `tx` 的 CAS 函数，同时更新 `payload` 与 `expires_at`（或直接一开始给 `wechat_pending` 设 15–20min TTL 并同步 `ExpiresAt`）；`__Host-wx_pending_<id>` Cookie `Max-Age` ≥ 剩余 flow 寿命；`dormant_step` Payload 记录可选 `pending_id`，`dormant/verify` 成功响应显式带 `has_pending_wechat_bind: true`。

#### P1-4 换绑手机号回滚重试承诺自相矛盾，事务锁序 AB-BA 倒挂，Redis fence 不受回滚保护
- **位置**：§4.4 第 235 行；§4.4 第 238 行；§5.3 第 291、295–297 行。
- **证据**：
  - `model/auth_flow.go:111,118`：`ValidateAuthSessionWithTx` 先 `lockForUpdate` 锁 `users` 再锁 `user_sessions`。
  - `model/auth_flow.go:254-256, 276-278`：`ConsumeAuthFlowWithAction` 先 `UPDATE auth_flows` 拿 flow 行锁，再在 action 内执行回调（§4.4 第 238 行与 §5.3 第 296 行正是在 action 内调 `ValidateAuthSessionWithTx` 锁 `users`）。
  - `model/user_auth_cache.go:200`（事务内写 `SetUserAuthVersionFence`）与 `model/user_cache.go:137-139`（`floor > user.AuthVersion` 直接返回 `ErrUserAuthCachePending`）。
- **推演**：
  1. **职责冲突**：第 235 行步骤①写 `phone/rebind` 内部校验密码/2FA 并“签发 `stepup_grant`”再于步骤③消费（自己签自己消费，多此一举），而前置列、§5.3 和 §8.2 均要求客户端先调 `step-up/verify` 拿 grant。
  2. **重试悖论**：`context_hash` 绑定 `sms_flow_id`。云端 PASS 后若 DB 回滚（并发会话被吊销导致 `ValidateAuthSessionWithTx` 失败，或新手机号被并发请求抢占触发唯一索引冲突），只要重发新码就会生成新 `sms_flow_id`，旧 grant 的 `context_hash` 立即不匹配，“step-up 已回滚无需重验”必然失效；若云端 PASS 已使码作废（见待验证 1），原码也不能再用。
  3. **AB-BA 死锁**：同一用户的 `phone/rebind`（先 `users` 后 `auth_flows`）与并发 `password/set-initial`（先 `auth_flows` 后 `users`）互相等锁，MySQL 1213 回滚一方。
  4. **栅栏残留**：事务提交阶段失败回滚时，事务内已写入的 Redis auth_version fence 不会回滚，导致 `GetUserCache` 在 fence TTL 内持续报 `ErrUserAuthCachePending`。
- **修复**：统一为客户端先 `POST /step-up/verify`（携带 `sms_flow_id` 绑定 `context_hash`）取 grant，`phone/rebind` 只消费；所有事务统一固定加锁顺序（建议先按固定次序原子消费 flow 行：`stepup_grant` → `auth_sms`，再 `ValidateAuthSessionWithTx` 锁 `users`），并把 `IncrementUserAuthVersionWithTx` 放在事务内所有易错业务写之后最后执行；删除“回滚后无需重验 step-up/原码可直接重试”的承诺，改为“云端 PASS 后若事务回滚或响应超时，前端提示重新发码并重新 step-up”。

#### P1-5 `phone/bind` 与 `password/reset-by-sms` 事务漏写原子消费短信 flow，存在并发重放
- **位置**：§4.4 第 234 行、第 237 行（对比第 124/131 行及第 519 行 `V6.5.1`）。
- **证据**：`model/auth_flow.go:228-233`（`GetAuthFlow` 只是读检查）；只有 `model/auth_flow.go:254-256` 的条件 `UPDATE ... SET consumed_at` 才是原子认领。
- **推演**：第 234、237 行的事务步骤只写了“校验占用/更新密码哈希 + 写库 + 递增 AuthVersion”，未要求在事务内条件消费 `auth_sms` flow。两个并发请求携带同一 `flow_id` 与正确短信码同时调 PNVS `CheckSmsVerifyCode`（均 PASS），两个事务都能提交（密码被后提交者覆盖或触发并发绑定冲突）。
- **修复**：在第 234、237 行明确写入：“在改 `users`/identity 之前，先在事务内用 `consumeAuthFlowWithTx` 按 `Purpose:"auth_sms", Intent:"bind"`（或 `"password_reset"`）+ `consumed_at IS NULL AND expires_at > ?` 执行 `UPDATE` 并断言 `RowsAffected==1`”（且排在锁 `users` 之前，与 P1-4 锁序一致）。

#### P2-1 `AccessTokenAudit` 对匿名路由照样生效；用户级限流误用 IP 限流工厂
- **位置**：§8.1 第 393、398 行。
- **证据**：`router/api-router.go:22-24, 34` 在 `registerApiduoRoutes` 前全局挂了 `AccessTokenAudit()` 和 `GlobalAPIRateLimit()`，`router/apiduo_routes.go:57-58` 注释也要求继承；`middleware/audit.go:278-295` 只凭 `Authorization` 头携带有效 PAT 就开启审计包装，与路由是否挂 `UserAuth` 无关。`middleware/rate-limit.go:164-175` 的 `rateLimitFactory` 按 IP 限流，按用户 ID 的是 `userRateLimitFactory`（`rate-limit.go:229-237`）。
- **推演**：携带他人/自己的合法 PAT 调匿名 `sms/verify`，该操作会被记进该 PAT 用户的 access_token 审计，违背文档“避免携带 PAT 触发 `AccessTokenAudit`”的承诺（但不产生越权会话）。step-up 用户级限流若直接用 `rateLimitFactory` 实际只限了 IP。
- **修复**：删去“不挂鉴权即不触发 `AccessTokenAudit`”表述，明确 handler 绝不读 `c.GetInt("id")` 等身份上下文；用户级限流改用同包 `userRateLimitFactory` 配独立 mark 前缀。

#### P2-2 hint Cookie 可被兄弟子域注入干扰；`/console` 收到下一步指令无 UI，已登录态会被静默切号
- **位置**：§4.3.1 第 176–181 行；§8.3 第 432–433 行。
- **证据**：`auth_handoff_hint_` 无 `__Host-` 前缀；`web/src/features/apiduo-coding-plan/standalone/authenticated-surface-layout.tsx:27` 只被安排触发 Hook；绑手机号 UI 只写在 `apiduo-login` 的 `WeChatLoginPanel`；`controller/user.go:210` `setupLogin` 成功直接 `WriteRefreshCookie` 覆盖当前会话 Cookie。
- **推演**：伪造 hint 不会接管账号（秘密 Cookie 是 `__Host-` 且值不可猜），但兄弟子域可用 `Domain=tokenduo.cn` 写同名 hint Cookie 或 JS 写伪 hint，若前端循环遇错中断会造成合法 handoff 登录失败。已登录 `/console` 收到 `verify_phone_for_wechat`/`device_sms_required` 时无表单承载；已登录 B 在 `/console` 消费了 A 的 `intent="login"` handoff 会无提示地把浏览器切成 A。
- **修复**：hint 改名为 `__Host-auth_handoff_hint_<cookie_id>`（禁 Domain Cookie），校验 `cookie_id` 匹配 `^[A-Za-z0-9]{8}$` 且逐个独立 `try/catch` 消费；把下一步表单抽成共享组件挂到 `AuthenticatedSurfaceLayout` 的 Hook 落点；已登录会话收到 `intent="login"` 他人账号登录结果前返回 `switch_account_confirm` 由用户显式确认。

### 3. 已核实无误的关键点
1. **`password/set-initial` 旧 `identity` 链路成立**：`model/account_security.go:27,50` 校验旧会话并只递增 `users.auth_version`；`service/auth_session.go:205` 要求缓存新版本 > 旧 `identity.UserAuthVersion`，`:218-224` 用旧 `SessionVersion`/`UserAuthVersion` CAS；无 Redis 时 `PublishUserAuthCache` 返回 nil（`model/user_auth_cache.go:236-238`），`GetUserCache` 回源 DB 拿新值（`model/user_cache.go:125,136-153`）。注意 `authRotationData` 只含 token/session 不含 `user`（`controller/auth_session.go:184-193`）。
2. **`rateLimitFactory` 签名与 mark 隔离无误**：`middleware/rate-limit.go:164` 确为 `(maxRequestNum int, duration int64, mark string)`；现有 mark 为 `GW/GS/GA/CT/RF/DW/UP`（测试另有 `TEST` 等），`ASMS/AVFY/AWXS` 不碰撞，`CT` 共享桶风险属实。
3. **迁移挂点正确**：`model/main.go:484-489` 确为语句块级 `/* APIDUO:coding-plan:BEGIN */` 包裹 `EnsureCodingPlanSchema()`，在 `:489` END 前以相同缩进插入 4 行不触发重排，满足 `tools/markercheck/main.go:18` 标记块内新增规则。
4. **`auth_flows.Payload` 不外泄**：`model/auth_flow.go:54` 为 `json:"-"`，全仓无把 `auth_flows` 记录直接序列化给前端的接口；明文 `phone_e164` 存 Payload 不会经 JSON 接口暴露（仍须防自有 SQL 手写 DTO 带出）。
5. **避免嵌套事务方向正确**：`model/auth_flow.go:250` 的 `ConsumeAuthFlowWithAction` 自建 `DB.Transaction`，§4.4 自写接收 `tx` 的私有 `consumeAuthFlowWithTx` 复用条件 UPDATE 是必要的。
6. **PNVS 双 `SchemeName` 并存可接受**：`apiduo_stepup` 与 `apiduo_auth` 云端码互不作废，但登录接口固定传 `apiduo_auth` 核验，step-up 码无法冒充登录码，本地 `Purpose` 又再隔一层，爆破仍受 5 次/flow 与号×IP 限制。
7. **验证码 2.0 判定与 `CertifyID` 防重放逻辑正确**：只认 `T001`、拒 `T002`/`T005`、禁自定义 `UserCertifyId` + Redis `SET NX` 去重无明显漏洞。
8. **先登录再确认绑微信无 2FA 断点**：`controller/user.go:165-169` 证实 challenge 分支直接 `return` 不签会话，故先 `setupLogin` 完成 MFA 再凭会话调 `bind/confirm` 正确；`GetSessionAuthIdentity` 拒 PAT（`middleware/auth.go:170-183` 校验四元组）。

### 4. 待验证假设
1. **PNVS `CheckSmsVerifyCode` 返回 PASS 后云端是否立即作废该码**：官方文档未在本次只读预算内实测确认；若不作废，回滚后重试原码可用但窗口内防重放完全依赖本地原子消费（更凸显 P1-5 严重性）。建议用测试号码实测一次。
2. **类型别名与缓存回退细节**：`service.AuthIdentity` 是否为 `model.AuthSessionIdentity` 别名（`service/auth_token.go:41`），及 `cacheGetUserBase` 在无 Redis 时是否必然返回 error 走 DB 回退（`model/user_cache.go:117`），本次未打开对应行核对。
3. **`merge-budget.txt` 四个总量基线数字**（489/2432/28306/8915）：本次仅读到该文件前 40 行注释，尾部数值未逐项核对。
4. **新设备微信风控边界不一致**：§4.2 休眠闸只针对 >90 天不活跃账号，§4.3.3 第 3 条却写“新设备首次微信登录有资产账号时”一律 `device_sms_required`；活跃期内纯新设备微信登录是否都要短信确认需统一口径，否则 `dormant/verify` 的设备确认 flow 触发条件不明。