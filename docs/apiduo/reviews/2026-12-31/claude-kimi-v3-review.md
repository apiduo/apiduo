## 1. 总体裁决

**`APPROVE_WITH_CHANGES`**

核心拓扑（单中心回调域 + 同库本地 `setupLogin` + 登录后确认绑微信 + 0 上游块预算）成立，迁移挂点、PAT 测试机制、`ChangeUserPassword`/`AdvanceCurrentSessionToUserVersion` 底层调用顺序均与源码核对无误。但 v3 修订新引入了若干流程断裂（60s grant 与短信耗时冲突、`dormant_step` 无消费接口、跨 scene 共用 `auth_sms` 无边界校验、`password/set-initial` 正文与注释自相矛盾）及一处安全控制可自种 Cookie 绕过的缺陷。P1 主干可按修订后的文档开工，但下列 P1 项必须先落进文档与接口表再写对应模块。

## 2. 确认缺陷清单

### P1-1 `__Host-known_dev` 未签名，攻击者自种即可绕过「新设备微信登录补短信码」
- **位置**：§4.2 第 3 点（L148）、§4.3.3 措施 3（L216）。
- **源码/文档证据**：L148 仅写「`__Host-known_dev` 长期标记 Cookie，按账号哈希记录已信任设备」，L216 仅写「无对应 `__Host-known_dev` Cookie」，全文未规定服务端 HMAC 签名或 DB 设备登记。QRLJacking 场景中，登录会话落在**发起扫码的攻击者浏览器**（v3 L212 自己亦承认 Cookie 本就在攻击者浏览器）。
- **触发后果**：攻击者在钓鱼扫码前用 `document.cookie` 或代理自种一个符合格式的 `__Host-known_dev`（账号哈希可由公开/泄露信息推算甚至直接省略判断），即可跳过默认开启的短信二验；若目标未开 TOTP，`setupLogin` 直接发出完整会话（对照 `controller/user.go:165-168` 仅对 challenge 提前 return）。且 §8.2 也没有该补验短信的提交接口（见 P1-4）。
- **修复建议**：文中明确 `__Host-known_dev` 值为 `base64url(HMAC-SHA256(独立serverKey, user_id|device_id|exp))` 或由服务端查 `user_trusted_devices` 表的随机设备 ID，严禁自签；并在 §8.2 补设备确认接口。

### P1-2 固定名称 `__Host-auth_handoff` 多标签互相覆盖，导致串号登录/票据误消费
- **位置**：§4.3.1 ③④（L172–178）。
- **证据**：L173 固定名 `__Host-auth_handoff`、L174 固定名 `auth_handoff_hint=1`（不含定位符）、L177 前端仅凭 `hint=1` 提交 body `{}`。对照上游浏览器只按 Cookie 名存值，后一次 `redeem` 的 `Set-Cookie` 必然覆盖前一次。
- **触发后果**：标签 A、B 先后 `redeem` 成功后，A 种 tokenA 被 B 的 tokenB 覆盖；两个标签的 Hook 都携 tokenB 请求 `wechat/handoff`，先到者消费成功使其中一个标签登录成另一个标签的账号，后到者面对已清除的 Cookie 失败——正是 3way 复核要消除的 Login CSRF/串号变种。
- **修复建议**：Cookie 改为 `__Host-auth_handoff_<cookie_id>`，提示 Cookie 改为 `auth_handoff_hint=<cookie_id>`（非秘密），Hook 按 `<cookie_id>` 定位并消费；清除时也只清对应后缀 Cookie。

### P1-3 换绑手机号 `stepup_grant` 60s TTL 与 `context_hash` 约束导致流程高概率超时必死
- **位置**：§4.4 换绑行（L233）、§5.3（L286、L289、L292–295）。
- **证据**：L289 规定 `context_hash` 绑定「目标新手机号哈希」，即签发 grant 时就必须已知新手机号；L233/L416 换绑又必须同时提交 `stepup_grant` 与新手机号短信码。而短信 flow TTL 为 300s（L122），短信送达+用户切应用查看+输入 6 位码常态超过 60s；grant 过期后 `ConsumeAuthFlowWithAction` 在 `model/auth_flow.go:255,270-271` 直接命中 `expires_at > now` 失败并返回 `ErrAuthFlowExpired`（业务失败不恢复 grant，L295）。
- **触发后果**：用户按「先拿 grant → 再发/输新号短信码」操作，绝大多数超过 60s 即失败重验；纯手机用户（step-up 本身也是短信，L284）需连收两条短信，60s 内几乎不可能完成。
- **修复建议**：`stepup_grant` TTL 提至 **300s**（仍为一次性 + 绑定 SessionID/AuthVersion/SessionVersion + `action`/`context_hash`），或改为换绑请求先收齐 `sms_flow_id+sms_code` 与 step-up 凭证再统一校验，并删除「60s 内完成下一步」的隐含假设。

### P1-4 二次放号「休眠闸」与微信新设备短信确认在 §8.2 接口表中无消费接口
- **位置**：§4.2（L144–148）对照 §8.2（L399–421）。
- **证据**：L144 规定创建 10min `dormant_step` flow 要求补验密码/微信，L147 辅助核验放行，但 §8.2 全部 21 个接口中没有任何提交休眠密码核验或消费 `dormant_step` 的接口；`wechat/start`（L404）的 `intent` 仅定义了 `login` 与 `bind_current_session`（L192、L204），无休眠补验微信的 `intent`。§8.2 L403 虽写 `sms/verify`「返回休眠闸继续验证需求」，后续链路悬空。
- **触发后果**：满足「90 天未登录 + 有资产」条件的真实老用户短信验证通过后被永久卡在中间页，无法登录；QRLJacking 新设备短信确认同样无接口落地。
- **修复建议**：§8.2 增加 `POST /api/apiduo/auth/dormant/verify`（消费 `dormant_step` + 校验密码，事务内 `ValidateAuthSession` 类校验改用 `UserId/AuthVersion` 绑定，通过后刷新 `last_verified_at` 并 `setupLogin`），并给 `wechat_oauth.intent` 与 `wechat/handoff` 增加 `dormant_wechat` / `device_sms_required` 分支及对应消费端点。

### P1-5 SMS flow 跨 scene 共用 `Purpose="auth_sms"` 但接口层未校验 `scene`，且 `scene` 枚举自相矛盾、step-up 短信 Purpose 未定义
- **位置**：§4.1（L118、L122、L126–131）、§4.3.2（L196）、§5.3（L284）、§8.2（L402–403、L414–415、L419）。
- **源码证据**：`model.AuthFlowMatch`（`model/auth_flow.go:74-80`）只有 `Purpose/Provider/Intent/UserId/SessionId` 字段，`GetAuthFlow`/`UpdateAuthFlowPayload`/`ConsumeAuthFlowWithAction` 全部经 `applyAuthFlowMatch`（`model/auth_flow.go:127-141`）拼条件，**无法按 JSON Payload 里的 `scene` 过滤**；`ConsumeAuthFlowWithAction` 仅按 `token_hash + purpose + 可选列` 原子更新（L254–256）。
- **触发后果**：
  1. v3 只校验 `Purpose:"auth_sms"`，未要求各消费端点强校验 `Payload.scene`：`scene="bind"` 发码 flow 可被拿去 `sms/verify`（L131 只写了 `scene=="login"` 分支，`bind` 分支未定义）或 `password/reset-by-sms`；反之 `login` flow 可拿去 `phone/bind`、`complete-bind-phone`。`password/reset-by-sms` 若接受 `login` scene flow，24h 冷静期/MFA 拦截之外的绑定验证码也可直接改密（反之亦然）。
  2. `scene` 枚举不一致：L118 写 `scene ∈ {login, bind}`，L196 却用 `scene="wx_bind"`。
  3. 明文验证码「先 `UpdateAuthFlowPayload` 递增 `failed_attempts`（L127）→ 云端 PASS 后再 `ConsumeAuthFlowWithAction`（L129）」本身方向正确（`UpdateAuthFlowPayload` 条件更新见 `model/auth_flow.go:297-303`），但并发两个正确码请求会都拿到 PASS、仅一个消费成功，且递增计数时若未在同一 `action` 内复核 `consumed_at` 与 `gen`（Redis 查询放在消费事务 action 内，L129，会在 DB 写事务持锁期间做外部 Redis I/O），徒增锁占用；另外云端 `SchemeName` 全局固定 + `DuplicatePolicy=1`（L255–256）意味着若 `step-up/sms/send` 也走 PNVS 同 `SchemeName` 而不共享 `sms:gen` 代次/独立 Purpose，会与登录码在云端互相覆盖。
- **修复建议**：
  - 统一 `scene ∈ {login, bind, wx_bind, password_reset, phone_rebind}`，并在每个消费端点写明「在 `ConsumeAuthFlowWithAction` 的 action 内反序列化 Payload 校验 `scene == 本端点要求值`（不符 return error 回滚消费）且校验 `Payload.gen` 仍在内存/预读比对（Redis 预检放在事务外，action 内只做 DB 校验与写库）」。
  - 明确 `step-up/sms` 使用独立 `Purpose="auth_stepup_sms"`（`AuthFlowMatch` 带 `UserId` + `SessionId`），并在 PNVS 层为 step-up 用独立 `SchemeName`（如 `apiduo_stepup`）避免 `DuplicatePolicy=1` 覆盖登录码。

### P1-6 `password/set-initial` 主文与注释对 `identity` 版本的要求自相矛盾（按主文写必失败）
- **位置**：§4.4 L236 表格 vs L238 注释。
- **源码证据**：
  - `model.ChangeUserPassword(identity AuthSessionIdentity, ...)`（`model/account_security.go:21,27,50`）第一步即调 `ValidateAuthSessionWithTx(tx, identity)`，后者要求 `user.AuthVersion == identity.UserAuthVersion` 且 `session.UserAuthVersion == identity.UserAuthVersion && session.Version == identity.SessionVersion`（`model/auth_flow.go:114,121`）。因此传给 `ChangeUserPassword` 的**必须是旧 `identity`**。
  - `service.AdvanceCurrentSessionToUserVersion`（`service/auth_session.go:200-224`）要求缓存 `user.AuthVersion > identity.UserAuthVersion`（L205，否则 `ErrLoginSessionRevoked`），并拿 `identity.SessionVersion`（旧值，改密不会变）和 `identity.UserAuthVersion`（旧值）去 CAS（`model/user_session.go:689-691`）。上游 `controller/user.go:917-927` 正是原封不动把同一个旧 `identity` 依次传给三者。
  - L236 括号却写「重新构造 `service.AuthIdentity`（携带更新后的 `UserAuthVersion` 或直接读最新缓存版本）」，照此传新 `UserAuthVersion` 必触发 L205 `ErrLoginSessionRevoked`（返回「密码已设置成功，请重新登录」，用户当前会话其实已被推版逻辑遗留半状态或失败）。L238 注释写的「保留旧版本」才是对的。另「`identity` 需转成 `model.AuthSessionIdentity`」属多余：`type AuthIdentity = model.AuthSessionIdentity` 是类型别名（`service/auth_token.go:41`）。
- **修复建议**：删除 L236「携带更新后的 `UserAuthVersion`」及「需转换四元组」字样，统一改为：「全程复用请求入口 `GetSessionAuthIdentity` 返回的**原始旧 `identity`** 依次传给 `ChangeUserPassword` → `PublishUserAuthCache(identity.UserID)`（签名见 `model/user_auth_cache.go:235`）→ `AdvanceCurrentSessionToUserVersion(identity, "password_set")` → `authRotationData(bundle)`（`controller/auth_session.go:184-194`，其中 `bundle.RefreshToken` 为空因 `issueAuthBundle` 第 4 参 rawRefreshToken 传 `""`，见 `service/auth_session.go:231,466`，禁止调 `WriteRefreshCookie`）」。

### P2-1 `wechat/pending-bind` 鉴权描述在 §8.1 与 §8.2 冲突；匿名接口声明 `accessTokenSessionRule` 的机制基本属实但有附带行为
- **位置**：§8.1 L391 把 `wechat/pending-bind` 列入「匿名登录接口：路由不挂 `UserAuth`」；§8.2 L410 与 §4.3.2 L201 却写「登录会话（拒 PAT）」。
- **源码证据**：
  - `enforceAccessTokenRoute` 只在 `authHelper` 的 `useAccessToken` 分支（`middleware/auth.go:77-81`）或 `TryUserAuth` 的 PAT 分支（`middleware/auth.go:123-127`）调用；匿名请求确实不会触发规则拦截，声明 `accessTokenSessionRule` 能通过测试（`router/access_token_scope_test.go:137-160`，非豁免 `/api/` 路由均要求 `declared[key]==1`）。`accessTokenRuleSession` 分支在 `lookup.legacy` 之前（`middleware/auth.go:330-332`），登录态接口拒 legacy PAT 结论正确。
  - 但若匿名接口携带有效 PAT 访问，全局中间件 `AccessTokenAudit`（挂在 `/api` 根组，`router/api-router.go:22`；实现 `middleware/audit.go:276-297`）会把该请求记入该 PAT 用户的访问令牌审计并用 `auditResponseWriter` 包装响应（L305–306）。
- **修复建议**：把 `wechat/pending-bind` 从 §8.1 匿名列表移到登录会话列表；说明匿名接口**不要**挂 `TryUserAuth`（避免 PAT 被探测或混淆），仅靠 Cookie/Origin 防线。

### P2-2 匿名接口若挂 `CriticalRateLimit()` 会与 `/api/user/login` 共用 IP 桶（20 次 / 20 分钟）
- **位置**：§8.1 L395 仅泛写「统一加限流中间件」。
- **源码证据**：`CriticalRateLimit()` 固定使用 mark `"CT"`（`middleware/rate-limit.go:206-210`），Redis 键为 `rateLimit:v2:ip:CT:<ClientIP>`（L57–58、L122–128），内存键为 `"CT"+ClientIP`（L145）。默认阈值 `CriticalRateLimitNum=20`、`CriticalRateLimitDuration=20*60`（1200 秒）、默认开启（`common/init.go:139-141`、`common/constants.go:244-245`）。`/api/user/login`、`/register`、`/login/2fa`、`/login/verify` 全部挂同一个 `CriticalRateLimit()`（`router/api-router.go:98–102`）。
- **触发后果**：同一出口 IP（公司 NAT、校园网或攻击者共享代理池）在 20 分钟内发码/验码/扫码发起累计 20 次，即把密码登录一起限成 429（上游已有同类教训注释：`middleware/rate-limit.go:214-219` 的 refresh 独立限流说明）。
- **修复建议**：文档明确匿名认证接口**使用独立 mark 的 `rateLimitFactory`（如 `"APIDUO_SMS"`、`"APIDUO_WX"`）或每接口独立 mark**，不得裸挂 `CriticalRateLimit()`；`step-up/*` 用 `UserCriticalRateLimit` 时注意它同样吃 `CriticalRateLimitNum` 阈值（20/20min，`middleware/rate-limit.go:229-238`），需配用户级更宽阈值。

### P2-3 `DELETE` 空 body 与强制 JSON Content-Type 的适用边界
- **位置**：§3 铁律总述（L97「所有自有认证接口强制」）与第 1 条（L99 仅写「POST 接口入口检查」）表述不一，§8.2 L421 存在 `DELETE /api/apiduo/auth/admin/identities/:id`。
- **证据**：`common.DecodeJsonBody`（`common/json.go:67-70`）首行 `decoder.Decode(v)` 遇空 body 立即返回 `io.EOF` 错误；若前端 DELETE 不带 body 也不带 `Content-Type: application/json` 会得 415/400。另外浏览器跨站 `fetch(..., {method:'DELETE'})` 本身必触发 CORS 预检，CSRF 风险与 POST `text/plain` 不同。
- **修复建议**：§3 明确「强制 `Content-Type: application/json` + `DecodeJsonBody` 仅适用于**有 body 的 POST/PUT**；DELETE 无 body 时豁免 Content-Type 与 JSON 解析，仅做 §3 Origin 白名单 + 会话/RootAuth 校验」，并统一删除「所有接口强制」歧义句。

### P2-4 其它细节偏差
1. **`wechat_pending` 10min TTL 跨 `/otp` 存活**：Cookie 名带 `__Host-` 前缀，浏览器强制要求 `Path=/`、无 `Domain`、`Secure`（v3 L102、L195 设计一致），因此跳 `/otp` **不会因 Path 丢 Cookie**（此点设计无误）。但 SMS 最长耗 5min + 用户找 TOTP/Passkey 硬件，10min 总额外余量偏紧，过期后 `bind/confirm` 失败。建议 `wechat_pending` 在确认 `expected_user_id` 进入 MFA 阶段时 CAS 顺延一次 TTL 至 15min，或前端对过期给出「重新发起绑定」明确提示。
2. **分支 B 手机号匹配已有账号 A 时绕过休眠闸**：§4.3.2 L199 直接 `setupLogin(A)` 未过 §4.2 休眠闸（`sms/verify` 路径 L133 却过了），建议保持一致先过休眠闸再 `setupLogin(A)`。
3. **验证码去重 `CertifyID`**：`docs/apiduo/reviews/2026-12-31/codex-independent-review.md:521` 已指出前端自定义 `UserCertifyId` 会透传至 `CertifyID`。v3 L273 未禁止前端传 `UserCertifyId` 就做 Redis `SET NX`，攻击者可提交大量相同自定义值制造碰撞。建议明确「前端初始化**禁止**传 `UserCertifyId`，或 Redis 去重仅在 `CertifyID` 为服务端颁发格式时启用」。

## 3. 已核实无误与未核实的疑点

**已核实无误（供存档，不必再改）**：
- `model/main.go:484-489` 确为语句块级 `/* APIDUO:coding-plan:BEGIN */`（L484）包裹 `EnsureCodingPlanSchema()`（L486）至 `END`（L489），而 L438–450 确为 `DB.AutoMigrate(...)` 参数列表内部（`// APIDUO:coding-plan:BEGIN`），挂点位置与「块内加 4 行、0 新块、0 删行」准确。
- `IsMasterNode = os.Getenv("NODE_TYPE") != "slave"`（`common/init.go:91`）准确；`prepareForInsert` 为 `model` 包私有方法（`model/user.go:632-643`），同包自有文件可调用（注意它不设置 `AuthVersion`，靠 `model/user.go:113` 的 `gorm:"default:1"` 建表默认值生效，自建 `tx.Create` 可行）；`FinishInsert` 导出签名正确（`model/user.go:741`）。
- `service.VerifyTwoFactorCode(twoFA, code)` 存在且处理 nil/未开启（`service/security_verification.go:667-669`）；`model.UpdateAuthFlowPayload` 全串 CAS（`model/auth_flow.go:293-303`）属实。
- 外部云参数（PNVS `ReturnVerifyCode`/`DuplicatePolicy`/`CodeType`、阿里云 `yundun-afs:VerifyCaptcha`、`T001/T002/T005`）与归档 Codex 核对结果一致（`docs/apiduo/reviews/2026-12-31/codex-independent-review.md:511-521`），本次只读评审未联网复核阿里云/微信官方 2026-12-31 最新页面原文，上线前建议以控制台当前文档再确认 `CountryCode` 格式与模板变量名。