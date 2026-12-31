### 1. 总体裁决

**REJECT_REWORK**（架构主干可保留，须先修订本文档后复审，**不可按当前文本直接开工编码**）。

核心原因：① §4.2 的 90 天资产休眠闸可被「短信找回密码 → 普通密码登录」两步完全绕过（P0）；② `wechat_pending` 绑定确认、`dormant_wechat` 回跳、`dormant/verify` 的 `method="sms"` 设备确认均存在定位不到 flow 或缺失发码入口的状态机断点；③ `UpdateAuthFlowPayload` 不改 `expires_at`、handoff Hook 全量扫 Cookie 导致跨标签串号与默认 SMS Tab 下 Hook 不挂载、step-up 与锁序规范前后冲突，均会导致实现即返工。以下 P0/P1 修订并复审通过后可开工 P1。

---

### 2. 确认缺陷清单

#### P0-1 短信找回密码 + 密码登录完整绕过 90 天休眠闸
- **v3.1 位置**：§4.2（145–149 行）、§4.4 找回密码行（237 行）、§8.2（420 行）。
- **源码证据**：`LastVerifiedAt` 只在短信登录成功时刷新（v3.1 第 62 行定义）；密码重置后 v3.1 规定「不自动登录，前端跳回登录页」，而普通密码登录走 `setupLogin`（`controller/user.go:159-205`）直接调 `service.CreateLoginSessionAtAuthVersion` 建完整会话并写 Refresh Cookie，无任何 `last_verified_at` 或休眠检查。
- **攻击推演**：二次放号攻击者拿到停机 120 天号码（`VerifiedAt` 早已超过 24h、账号有密码未开 MFA、有资产）→ 直接短信登录被休眠闸挡住（要密码）→ 改用 `scene="password_reset"` 收码调 `password/reset-by-sms`，①②检查全部通过并重设密码（重置密码成功后 `auth_version` 自增只吊销旧会话，不阻止新密码登录）→ 调上游 `POST /api/user/login` 用新密码登录，**立刻获得完整会话**，§4.2 防二次放号形同虚设。
- **修复建议**：在 §4.4 找回密码规则加入第⓪条硬前置：凡 `now - identity.LastVerifiedAt > phone_dormant_days` 且账号名下有资产的账号，`password/reset-by-sms` **禁止仅凭短信重置**（与休眠闸同等强度：须先通过 `dormant/verify` 的密码/已绑微信证明，或走人工核验）；`password_reset` 成功不得视为刷新 `LastVerifiedAt` 的依据。同时在 §12 测试 6/15 增补该攻击链回归。

#### P1-1 `sms/send` 鉴权声明自相矛盾；`dormant/verify` 的 `method="sms"` 缺发码入口与中间态授权
- **v3.1 位置**：§4.1 第 119 行、§4.2 第 150 行、§4.3.3 第 218 行、§8.1 第 393–394 行、§8.2 第 407/414 行。
- **源码证据**：`middleware.GetSessionAuthIdentity`（`middleware/auth.go:170-183`）读取的是 `UserAuth`/`TryUserAuth` 写入的 `authIdentityContextKey` 及会话 context 值，未挂这两个中间件时 context 无 `id`（为 0），函数返回 `false`。而 §8.1 明确 `sms/send` 「不挂 `UserAuth`、也不挂 `TryUserAuth`」并声明 `accessTokenAnyRule`。
- **故障/攻击推演**：
  1. `bind`/`phone_rebind` 场景要求已登录会话才能发码，但路由按 §8.1 不挂鉴权中间件，handler 用 `GetSessionAuthIdentity` 永远拿不到会话，绑定/换绑短信全部发不出。
  2. `dormant/verify` 的 `method="sms"`（新设备微信确认）声明消费「专用 Purpose 的设备确认 flow / 新设备确认短信 flow」，但 `sms/send` scene 白名单只有 `{login, bind, phone_rebind, password_reset, wx_bind}`，§8.2 也无任何接口向用户已绑手机号发出这个专用 Purpose 的 flow，该分支**永远无法走通**。
  3. `wechat/handoff` 返回 `device_sms_required` 时（§8.2 413 行）未规定签发绑定 `user_id` 与 `auth_version` 的中间态 flow/Cookie；若无此中间态，`dormant/verify` 无法证明「短信是发给刚扫码出来的那个微信所属账号的手机」，会退化成通用短信核验 oracle。
- **修复建议**：① `sms/send` 改为挂 `middleware.TryUserAuth()` 并声明 `accessTokenSessionRule`（`TryUserAuth` 遇 session 规则 PAT 时 `enforceAccessTokenRoute(..., false)` 返回 false 按匿名降级，`middleware/auth.go:125-128, 330-333`），handler 内对 `bind`/`phone_rebind` 强制 `GetSessionAuthIdentity` 校验会话且手机号发送目标按 scene 约束；`wx_bind` 严格校验 `__Host-wx_pending_*` Cookie 与未消费 `wechat_pending` flow 匹配。② 新增 `POST /api/apiduo/auth/dormant/sms/send`（匿名 + 校验 `__Host-dormant_<id>` Cookie 对应的 `dormant_step` 或设备确认中间态 flow，未消费未过期、绑定 `UserId` 与 `auth_version`）：服务端按该 `UserId` 查出已绑手机号调 PNVS 发码（写入指定 `Purpose="auth_device_sms"` 的 flow，绑定同一 `UserId`、目标 `subject_hash`、发起 Cookie 哈希与全局 `sms:gen` 代次，共享 60s 冷却与日限额），`dormant/verify` 的 `method="sms"` 消费它并校验 `UserId` 与中间态 flow 一致。同步将该端点加入 §8.2 与 §8.1 匿名规则列表（注意 §8.1 第 393 行匿名列表还漏了 `password/reset-by-sms`，须一并补全）。

#### P1-2 微信状态机三处断点：`UpdateAuthFlowPayload` 不改 `ExpiresAt`、`bind/confirm` 无法定位 flow、`dormant_wechat` 无分流分支
- **v3.1 位置**：§4.3.1 第 174–180 行、§4.3.2 第 197–208 行。
- **源码证据**：
  - `model/auth_flow.go:293-304`：`UpdateAuthFlowPayload` 仅执行 `.Where("consumed_at IS NULL AND expires_at > ? AND payload = ?", ...).Update("payload", payload)`，**既不更新 `expires_at`，也不更新 `user_id` 列**。
  - `model/auth_flow.go:127-142`：`AuthFlowMatch` 只拼 `purpose`/`provider`/`intent`/`user_id`/`session_id` 列条件，不能按 JSON `Payload` 字段查询。
- **故障推演**：
  1. 第 201 行声称用 `UpdateAuthFlowPayload` 「同时将该 flow 的 `ExpiresAt` 顺延至 `now+15min`」——静默无效，TTL 仍是初始 10min，用户找 TOTP 稍慢绑定意图即过期；且替换 Payload 若未原样回填原字段会丢字段。
  2. 分支 B 创建的 `wechat_pending` 处于未登录态（第 197 行），`auth_flows.user_id` 为 0，`expected_user_id` 只在 Payload JSON 里；第 203–204 行 `GET pending-bind` 与 `POST bind/confirm` 的 body 是 `{}`（无 `pending_id`），`AuthFlowMatch` 又查不了 Payload JSON，服务端**无法确定性地找到该消费哪条 `wechat_pending`**（扫多个 `__Host-wx_pending_*` Cookie 在多意图并发时有歧义，且文档未写）。
  3. `dormant/verify` 的 `method="wechat"`（第 148 行）发起 `intent="dormant_wechat"` 后回到 `redeem` → `POST /wechat/handoff`，但 §4.3.2 只定义了 `intent=="login"` 与 `"bind_current_session"` 分支，`wechat/handoff`（§8.2 413 行）**没有 `dormant_wechat` 分支**，休眠补验流程回跳后走不通或落入未绑微信建号逻辑。
  4. 分支 A 第 199–200 行先「原子消费 SMS flow」再进「同一 DB 事务建 user + identity + 消费 `wechat_pending`」：SMS flow 消费在事务外先提交，若后续建号唯一索引冲突回滚，短信 flow 已被白白烧毁。
- **修复建议**：
  - 在自有 `model` 文件实现 CAS 更新函数，SQL 显式同时更新 `payload`、`expires_at`（分支 B 需要时）和 `user_id`（分支 B 查到账号 A 后可写 `UserId=A.Id`），`WHERE token_hash=? AND purpose='wechat_pending' AND consumed_at IS NULL AND payload=?` 并断言 `RowsAffected==1`；替换文档中对 `UpdateAuthFlowPayload` 顺延 `ExpiresAt` 的错误表述。
  - `GET /wechat/pending-bind` 改为接受查询参数 `pending_id`，`POST /wechat/bind/confirm` body 改为 `{pending_id}`；后端校验 `__Host-wx_pending_<pending_id>` Cookie 值等于该 flow token，并用 `UserId`（分支 B 已回填）或 Payload `expected_user_id` + `auth_version` 双重比对当前会话。
  - 在 §4.3.2 增加分支 4「`intent=="dormant_wechat"`」：回跳 `wechat/handoff` 时要求请求同时携带匹配的 `__Host-dormant_<dormant_id>` Cookie 且 `dormant_step` 未过期、`auth_version` 与当前 `user.AuthVersion` 一致，且扫出的 `openid/appid` 对应的 `wechat_open` identity 属于 `dormant_step.UserId`；满足则在同一短事务内原子消费 `auth_local_handoff`（若前序未消费）与 `dormant_step`、刷新 `last_verified_at`，提交后调 `setupLogin`；未绑微信时 `dormant_wechat` 绝不转入 `verify_phone_for_wechat` 建号流程。
  - 分支 A 把 SMS flow 消费移入建号同一事务（复用 §4.4 的私有 `consumeAuthFlowWithTx`）。

#### P1-3 微信 handoff Hook 跨标签扫 Cookie 串号、默认 SMS Tab 不挂载、已登录态无切号确认、验收 14 不可实现
- **v3.1 位置**：§4.3.1 第 176–180 行、§8.3 第 432–433 行、§12 第 554/563 行。
- **源码证据**：
  - `web/src/routes/_authenticated/route.tsx:10-27`：`beforeLoad` 中未登录（无内存 access token）即 `throw redirect({to:'/sign-in'})`，其 `component: AuthenticatedSurfaceLayout` 在跳转前**不会渲染**。
  - `web/src/features/auth/hooks/use-auth-redirect.ts:55-76` → `web/src/lib/auth-session.ts:132-141`：`handleLoginResult`/`applyAuthBundle` 直接覆盖全局唯一 auth store 并向所有标签页广播 `authenticated`；Refresh Cookie 同名同 Path（`controller/user.go:210`）全浏览器只有一份。
  - v3.1 第 432 行把 `handoff` 消费 Hook 放进 `WeChatLoginPanel`，又规定「手机号验证码 Tab 排第一且**默认选中**」。
- **故障推演**：
  1. 标签 1 已登录账号 X 停在 `/console`；标签 2 扫码登录账号 Y 回到 `/console` 种下 `hint` Cookie。按第 179 行「遍历所有 `auth_handoff_hint_*` 逐个 POST」，任一挂载了 Hook 的组件实例都会把两个 handoff 全消费并在自己的 React 树里调 `handleLoginResult` → **标签 1（账号 X）被静默切换成账号 Y**，两标签最终串成同一账号（受跨标签广播影响），完全无「当前已登录 X，是否切换为 Y」确认。
  2. 未登录回跳到 `/console` 被 `_authenticated` 守卫重定向到 `/sign-in`，`AuthenticatedSurfaceLayout` 不挂载；若 Hook 按 432 行写在 `WeChatLoginPanel` 内，默认选中 SMS Tab 导致面板不渲染，handoff 无人消费直至 120s 过期。
  3. 第 563 行验收要求「两个标签各自登录正确的账号不串号」违背单 Cookie 罐 + 单 Refresh Cookie + 单 Zustand store 模型，测试必然失败或逼出错误实现。
- **修复建议**：① `wechat/start` 返回 `wx_cid`（即 `cookie_id`），发起标签页把它存入 **`sessionStorage`**（仅本标签可见）；redeem 的 hint Cookie 值改为 `cookie_id` 本身，Hook **只消费 `cookie_id` 等于本标签 `sessionStorage.wx_cid` 的那一个 handoff**，绝不遍历扫全部 Cookie。② Hook 无条件挂在 `ApiduoSignIn` 根组件和 `AuthenticatedSurfaceLayout`（位于 layout 顶层、不受 Tab 切换影响），移出 `WeChatLoginPanel`；已登录用户调用 `handleLoginResult` 前若目标 `user_id`（bundle 内）或当前会话与 handoff 归属不同，先弹确认「切换账号？」，取消则丢弃 bundle 仅保留原会话。③ 验收 14 改为「两标签的 flow/Cookie 互不覆盖，各自仅消费本标签 `sessionStorage` 绑定的 handoff；后确认切换的标签按用户确认切换，未确认标签不被静默改号」。

#### P1-4 `phone/rebind` step-up 双口径冲突、`context_hash` 绑 `sms_flow_id` 重发即失效、锁序不一致与 grant 列绑定漏写
- **v3.1 位置**：§4.4 第 235 行、§5.3 第 290–296 行、§4.4 第 238 行、§8.2 第 422 行。
- **源码证据**：
  - `model/auth_flow.go:148-174`：每次 `sms/send` 新建 flow 行、生成新随机 token 与新 `cookie_id`，重发码必然产生新 `sms_flow_id`。
  - `model/auth_flow.go:103-124`：`ValidateAuthSessionWithTx` 先 `lockForUpdate` 锁 `users`（111 行）再锁 `user_sessions`（118 行）；而 `ConsumeAuthFlowWithAction`（`model/auth_flow.go:250-256`）**先 `UPDATE auth_flows` 拿 flow 行锁**再进 `action`。
  - `model/auth_flow.go:250`：`ConsumeAuthFlowWithAction` 用全局 `DB.Transaction`（新连接独立事务），不是调用方的 `tx`。
- **故障/死锁推演**：
  1. §4.4 要求一次提交密码/2FA 到 `/phone/rebind` 内部现签现销 grant；§5.3 和 §8.2 又要求先调 `/step-up/verify` 预领 `stepup_grant`。用户预领 grant 后重发了一次新号短信，旧 grant 的 `context_hash`（绑 `sms_flow_id`）立即不匹配失效。另外 `action` 一处写 `"phone.rebind"`（235 行）一处写 `"phone_rebind"`（290 行），字符串不一致直接导致复核失败。
  2. §4.4 rebind 事务内顺序为 `users` → `user_sessions` → `auth_flows`；而 §5.3 与 `password/set-initial` 用 `ConsumeAuthFlowWithAction` 在 `action` 内调 `ValidateAuthSessionWithTx`，顺序为 `auth_flows` → `users` → `user_sessions`。当两条路径涉及同一用户会话与 grant/flow 行时构成反向加锁序，存在数据库 AB-BA 死锁面。尤其禁止在外层已锁 `users` 的事务内调用全局 `DB.Transaction` 版 `ConsumeAuthFlowWithAction` 再锁同一 `users` 行——那是**跨连接自死锁**直到 `innodb_lock_wait_timeout`（§4.4 避开它是对的，但理由「嵌套事务」表述不精确，且自身锁序要与全局统一）。
  3. §5.3 第 288–295 行只在 Payload 里存 `AuthSessionIdentity`，没要求写 `AuthFlowCreate.UserId`/`SessionId` 列，而消费 `match` 却传了 `UserId` 和 `SessionId`（`model/auth_flow.go:135-140` 会拼进 WHERE），列默认 0/空串将永远查不到 grant。
- **修复建议**：
  - 统一为 `/step-up/verify` 预领 grant（删除 §4.4「一次提交原始密码/2FA 内部现签」分支），`action` 常量统一为 `"phone.rebind"`；`context_hash` 绑定**目标手机号规范化哈希**（如 `SHA256("phone.rebind\x00"+target_phone_e164)`），不要绑 `sms_flow_id`，重发同号新码不废 grant。
  - 统一全局限锁顺序为 `users` → `user_sessions` → `auth_flows`：在自有业务事务内先 `ValidateAuthSessionWithTx(tx, ...)`，再用自有私有 `consumeAuthFlowWithTx(tx, ...)` 做条件 `UPDATE auth_flows` 核销（`password/set-initial` 改为在同一事务内完成会话校验、grant 核销与密码更新，或显式保持「先独立提交 grant 消费、再调 `ChangeUserPassword`」但去掉 action 里的会话重锁并在文档写明锁序边界）。所有 grant flow 创建时同时填 `AuthFlowCreate.UserId = current.UserID`、`SessionId = current.SessionID`。

#### P1-5 密码找回 MFA 承诺无落地端点、reset 未要求同事务消费 SMS flow、`dormant/verify` 密码无防暴破、枚举检查顺序未锁定
- **v3.1 位置**：§4.4 第 237 行、§4.2 第 147 行、§8.2 第 420 行。
- **源码证据**：上游二验凭证 `RequireLoginVerification`（`service/login_verification.go:91-93`）硬编码查 `Purpose = AuthFlowPurposeLoginVerification`，只能核销登录二验 flow，不能拿来给密码重置补 TOTP。
- **故障推演**：
  1. §4.4 说已开 2FA/Passkey 账号「必须额外通过 TOTP」才能短信重置密码，但 §8.2 没有任何提交 TOTP 重置密码的端点或专用 flow Purpose，开发者无从下手；`dormant_step` 的 `method="password"` 没定义失败计数（`AuthFlow` 无该列，Payload 未列 `failed_attempts`），单 flow 10 分钟内可无限试密码，配合代理池绕过 IP 限流，通过后直接刷新 `last_verified_at` 并发会话。
  2. §4.4 重置密码只写「在短事务内更新密码哈希 + `IncrementUserAuthVersionWithTx`」，漏写在该事务内原子核销 `Intent="password_reset"` 的 SMS flow；若沿用 `sms/verify` 的事先消费模式或云端 PASS 后事务回滚，重放/重试边界模糊。
  3. 24h 冷静期与 MFA 拒绝错误文案不同，若实现时把账号查询和这两条检查放在 PNVS 核验之前（图省事先挡无效账号），任何人无需收短信即可探测某手机号是否已绑定及是否开启 MFA。
- **修复建议**：① P1 明确改为：「已启用 2FA 或 Passkey 的账号不支持短信自助重置密码，提示通过已登录会话改密或走人工身份核验」，删除悬空的「额外通过 TOTP」表述（或正式在 §8.2 增加 reset-MFA 端点与 Purpose，二选一，推荐前者缩小 P1 面）。② 密码哈希更新、`IncrementUserAuthVersionWithTx`、条件 SQL 消费 `Intent="password_reset"` SMS flow 三者放在同一 `DB.Transaction` 并断言 flow `RowsAffected==1`，提交后再 `PublishUserAuthCache` + `RevokeAllUserSessions`。③ 为 `dormant_step` Payload 增加 `failed_attempts`，每次密码校验失败先用 CAS（`payload=expected` 更新或自有行锁 UPDATE）递增计数（独立提交不回滚），`>=5` 作废 flow 并按 `user_id` 维度在 Redis 记 2h 限制（Redis 错误 fail-closed 拒绝）。④ 明确规定：先本地校验 flow/Cookie/`gen` → PNVS 核验 PASS → 事务内核销 flow → 在核销后（或核销同事务回滚重试保护下）才做身份归属、24h 冷静期与 MFA 判断；手机号是否已绑定不得影响 `sms/send` 响应与耗时（§11 `V6.3.8` 已承诺固定下界耗时，在接口章节同步约束）。

#### P2-1 PAT 路由测试与 `AccessTokenAudit` 代码断言偏差
- **v3.1 位置**：§8.1 第 387–395 行。
- **源码证据**：
  - `router/access_token_scope_test.go:129-175` 全文只有 4 组断言：豁免路由均已注册（147–149）、每个非豁免 `/api/`、`/pg/` 路由在 `accessTokenRouteRules` 中恰好声明 1 次（155–157）、声明的键必须都在 `panel` 中（158–160）、`channelPermissionRoutes` 与 `accessTokenHelperRoutes` 的规则 Kind/Scope（162–174）。**不存在** `accessTokenRouteRuleTargetsExist` 函数，也不检查路由是否挂鉴权中间件或参数命名风格（Gin `FullPath` 字面匹配即可，`:user_id` 与 `:id` 因 Method 不同不冲突）。
  - `router/api-router.go:20-24, 34` 在 `apiRouter` 上全局 `Use(middleware.AccessTokenAudit())` 后才调 `registerApiduoRoutes(apiRouter)`；`middleware/audit.go:276-298` 对携带有效 PAT 的请求无论路由挂不挂 `UserAuth` 都会执行 `beginAccessTokenAudit`（包装 `c.Writer` 并缓冲响应体记审计）。
- **结论与修复**：v3.1 的核心结论正确——匿名请求不经过 `authHelper`（`middleware/auth.go:79`）/`TryUserAuth`（`:125`）就不会触发 `enforceAccessTokenRoute`，`init()` 单线程写 map 也安全（运行期 `AccessTokenRouteRule` 在 `middleware/access_token_routes.go:504` 无锁读 map，故运行期绝不可写）。但「避免触发 `AccessTokenAudit` 全局审计包装」的说法错误，应改为「`AccessTokenAudit` 仍会包裹审计，但不拦截匿名请求也不赋予身份」。另外 §8.1 规则声明清单须与 §8.2 的 **全部 24 个端点逐一对应**（目前漏列 `password/reset-by-sms`，admin 两个接口只在「等」里，路径参数名 `:user_id`/`:id` 必须与 Gin 注册字符串一字不差）。

#### P2-2 `password/set-initial` 返回值与前端契约细节不全
- **v3.1 位置**：§4.4 第 238–240 行。
- **源码证据**：`authRotationData` 只含 `access_token`/`token_type`/`access_expires_at`/`session`（`controller/auth_session.go:184-194`），**没有 `user` 字段**；`isAuthBundle` 强制要求 `isAuthUser(value.user)`（`web/src/lib/auth-session.ts:113-118`），传给 `handleLoginResult` 会走 `!isLoginChallenge` 分支抛 `Login failed`（`use-auth-redirect.ts:95-96`）。上游改密返回还额外带 `has_password: true`（`controller/user.go:932-934`）；前端靠 axios 配置 `acceptAuthRotation: true` 触发 `applyAuthRotation`（`web/src/lib/http-client.ts:75-77`、`auth-session.ts:122-167`），后者复用内存旧 `auth.user`（163 行）。
- **修复建议**：保留返回 `authRotationData(bundle)`，补充 `data["has_password"] = true`，明确**禁止**对它调 `handleLoginResult`；规定前端请求必须带 `{acceptAuthRotation: true, singleUseAuthorization: true}`（`session.current` 由 `issueAuthBundle(..., true)`（`service/auth_session.go:231`）满足，校验可通过），成功后主动调用 `refreshProfile` 刷新内存 `user.has_password` 及权限字段。文档第 240 行「前端需按上游改密后的方式同步」应直接写明这一点。

#### P2-3 预算基线数字与迁移行数错误、建号漏赋 `Quota`、Redis 强依赖与 `gen` TOCTOU 收尾
- **v3.1 位置**：§9.1–9.2（447–465 行）、§2.2（81 行）、§4.1（128–131 行）、§5.2（277 行）。
- **源码证据**：
  - `.apiduo/merge-budget.txt:1778-1781` 文件末尾生效预算为 `files=494 / blocks=2440 / added=28378 / deleted=8921`，不是 v3.1 写的 `489/2432/28306/8915`。第 448–451 行代码块实际是 **3 行** Go 代码（`if ... {` / `return err` / `}`），`added` 增量为 +3 而非 +4。`model/main.go:438-450`（`AutoMigrate` 参数列表内）与 `:484-489`（语句块级 `/* APIDUO:coding-plan:BEGIN */`）位置核实无误，挂点选 484–489 块内正确。
  - `model/user.go:632-643` `prepareForInsert` 只做邮箱可用性与密码哈希，**不赋 `Quota`**；`User.Quota` gorm tag `default:0`（`model/user.go:97`）。§2.2 自建 `tx.Create` 绕过了 `InsertWithTx` 的 `Quota = common.QuotaForNewUser`（`model/user.go:751-754`），正文列举覆写字段时漏了 `Quota`。
  - `rateLimitFactory` 在 `common.RedisEnabled == false` 时退化为单实例内存限流（`middleware/rate-limit.go:164-175`），而手机号冷却与 `sms:gen` 只能跑在 Redis；`sms/verify` 步骤 1 查完 `gen` 后步骤 3 云端核验耗时可长达 3s，消费 `action` 内又不复核 `gen`（第 131 行），新码在此期间发出并改代次后旧 flow 仍可能被消费。
- **修复建议**：更新 §9.2 基线为 `494/2440/28378/8921`，说明只追加 3 行代码（如加一行空行/注释凑 4 行亦须注明口径）；§2.2 显式赋 `user.Quota = common.QuotaForNewUser`（并核对 `common/init.go:91` 的 `NODE_TYPE` 判断与实际 master 判定一致）；§7.2 Preflight 增加「启用短信模块必须 `common.RedisEnabled == true` 且 Redis 连接可用」，Redis 运行期报错时 `sms/send`/`sms/verify` 一律 fail-closed；`sms/verify` 在 PNVS 返回 PASS 后、进入消费事务前再做一次 `GET sms:gen` 比对（Redis 网络调用放在事务外）。

---

### 3. 已核实无误的关键点

1. **`Intent` SQL 隔离与字段长度**：`AuthFlow.Intent` 为 `varchar(16)`（`model/auth_flow.go:51`），`applyAuthFlowMatch` 在 `Intent != ""` 时直接拼 `WHERE intent = ?`（`:132-134`）；5 个 scene 名最长 `password_reset` 为 14 字符，硬编码 `AuthFlowMatch.Intent` + Payload 内复核的防混用思路成立。
2. **`ConsumeAuthFlowWithAction` 原子性**：先写 `UPDATE auth_flows SET consumed_at=? WHERE ... consumed_at IS NULL AND expires_at > ?`（`model/auth_flow.go:253-256`），`RowsAffected != 1` 明确拒绝，`action` 返回 error 会回滚整个事务含消费（`:276-281`），单次消费语义可靠；`UpdateAuthFlowPayload` 的 `expected` 全串 CAS（`:297-303`）用于 `failed_attempts` 并发递增也成立。
3. **`setupLogin` 出口与审计 method**：`loginMethodFromContext` 优先读 `c.GetString("login_method")`（`controller/user.go:112-115`），`c.Set("login_method", "sms"/"wechat")` 生效；`setupLogin` 原生处理封禁状态、MFA challenge JSON 或 `WriteRefreshCookie` + 登录审计（`:159-224`）；coding 门面白名单确实放行 `/console`、`/otp`、`/security`（`web/src/features/apiduo-coding-plan/lib/surface.ts:85-109`，`/otp` 在 94 行）。
4. **PAT session 规则与 init 声明模式**：`accessTokenRuleSession` 判断在 `lookup.legacy` 放行之前，scoped PAT 与 legacy PAT 均被 403（`middleware/auth.go:330-333`）；自有 `middleware` 文件 `init()` 写 `accessTokenRouteRules` 有现成先例（`middleware/apiduo_announcement_routes.go:11-24`），保持路由无条件注册即可满足测试覆盖断言。
5. **限流工厂签名与桶隔离**：`rateLimitFactory(maxRequestNum int, duration int64, mark string)`（`middleware/rate-limit.go:164`）与 `userRateLimitFactory`（`:251`，key 取 `c.GetInt("id")`）签名与 v3.1 用法一致；独立 `mark` 与 `"CT"`（`:206-210`）/`"GA"`（`:199-204`）键隔离成立；Redis 开启但查询出错时返回 500 fail-closed（`:129-137`）。
6. **JSON/Origin/密码函数签名**：`common.DecodeJsonBody` 强制 EOF（`common/json.go:67-70`），`SessionCookieOriginGuard` 在 `!SessionCookieSecure` 时直接放行（`middleware/auth_origin.go:18-21`），`service.VerifyTwoFactorCode(twoFA, code)` 签名（`service/security_verification.go:667`）均与文档相符；`model.ChangeUserPassword` 自带 `DB.Transaction` 并用 `firstPassword != (current.Password == "")` 防重放改密状态（`model/account_security.go:21-57`）。
7. **`password/set-initial` 会话推进参数**：`AdvanceCurrentSessionToUserVersion` 确实要求缓存 `user.AuthVersion > identity.UserAuthVersion` 并用旧 `identity.SessionVersion`/`UserAuthVersion` 做 CAS 推进（`service/auth_session.go:200-224`），传旧 `identity` 并先 `PublishUserAuthCache` 的顺序正确。
8. **迁移挂点语法位置**：`model/main.go:438-450` 确为 `AutoMigrate` 参数列表、`:484-489` 为语句块级 `/* APIDUO:coding-plan:BEGIN */` 包裹 `EnsureCodingPlanSchema()`，在其 `END` 前加 `if err := MigrateApiduoAuthTables(); err != nil { return err }` 语法正确且不新增标记块、不使 `files` 增量。

---

### 4. 待验证假设

1. **回滚残留 Redis fence 的实际拦截后果**：`IncrementUserAuthVersionWithTx` 在事务提交前先调 `SetUserAuthVersionFence(userId, next)`（`model/user_auth_cache.go:195-205`），Lua 脚本写入带 TTL 的 `next`（`:145-156`）。事务回滚后该 pending fence 键不会因 DB 回滚而删除（只有后续 `publishCommittedUserAuthVersion`（`:162-182`）或 TTL 过期才清除）。需进一步读会话校验与 `GetUserCache` 读取 fence 的分支，确认残留 fence 是否会导致该用户存量会话在 `userAuthFenceTTLSeconds()` 内被误拒（fail-closed 误伤）或仅约束缓存回填。建议在 `phone/rebind` 等事务失败后补充按实际已提交 `auth_version` 重发布缓存的兜底逻辑。
2. **PNVS 云端 PASS 后是否立即作废该验证码**：v3.1 §11（519 行）括号注明「即使云端码仍在本地也已作废」，隐含 PNVS 码在 5min 内可重复验 PASS、单次性完全靠本地 `consumed_at`；若阿里云实际在首次 `PASS` 后即失效云端码，则 §4.4 本地事务回滚后用同一码重试会在 PNVS 失败而非成功。需用阿里云 PNVS 测试号码实测一次「PASS → 再 Check 同码」，并据此写明重试提示文案。
3. **MFA 二验完成后的最终登录审计 method 值**：`StartLoginVerification` 把 `loginMethod` 存入 `loginFlowPayload`（`service/login_verification.go:31,45-88`），但 `/otp` 完成 TOTP/Passkey 的上游 handler 最终写审计时是用 `payload.LoginMethod`（`"sms"`）还是方法名（`"2fa"`/`"passkey"`）未在本次预算内读完，影响 §12 第 3 条「审计 `login_method` 记录为 `"sms"`」的预期断言，实施前需核对上游 verify 完成 handler。