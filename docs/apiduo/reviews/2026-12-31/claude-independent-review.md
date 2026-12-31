# 认证方案 v2 独立交叉复核（Claude 第二轮，只读）

> 口径：`A:n` 指方案 v2 第 n 行。工具调用 22 次已用尽。本会话没有 WebSearch，PNVS、MySQL、运营商回收周期等外部事实都未联网核实。未读源码的条目在表中标「未独立核实」。

## 1. 总体裁决

- **总纲 v2**：方向正确（中心回调域 + 各站本地会话 + realm 与资产解耦），但不能照此开工。文中「彻底防住」「零改动闭环」多处言过其实；内部自相矛盾（A:614 仍列上游 3 块、`wechat/start` 在 A:237 写 POST 而 A:470 写 GET、`Subject` 在 A:138 是 190 而 A:151 是 128、S3「所有站通用」与 A:269 冲突）；P1 范围过大。
- **Codex 27 项**：证据质量高，我抽查的约 30 处行号全部命中。但 5 个 P0 我认为都不该保持「阻断级」：
  - P0-01 是全平台单因子登录的共性风险，被归到本方案，且修法过重。
  - P0-02 的前提是 Root PAT 已失陷。
  - P0-03 的触发条件很窄。
  - P0-04 是失败即拒绝的文档笔误。
  - P0-05 是 P2 阶段的功能缺陷。
  - 另外 P0-01 的修法与 P1-06 互相牵制：纯手机用户在上游根本无法登记强因子。

## 2. Codex 裁决的独立仲裁

| 项 | 裁决 | 我核实到的证据 | 说明与修正 |
|---|---|---|---|
| **P0-01** 短信单因子拿 API Key | **部分成立，降为「P1 上线前必修」** | `router/api-router.go:340-352`（Key 读取只挂 `UserAuth`）；`controller/token.go:198-215`；密码登录 `router/api-router.go:100`→`controller/user.go:108`；旧微信 `controller/wechat.go:104`；邮箱重置 `controller/misc.go:381-401`；PAT `api_key:reveal` `middleware/access_token_routes.go:230,235`；无 MFA 不二验 `service/security_verification.go:356-365` | 详见表后专段 |
| **P0-02** BrandRegistry 走通用 option | **成立，降 P1** | `router/api-router.go:256-264`；`middleware/access_token_routes.go:157,438`；`model/apiduo_option_validate.go:132-137` | 前提是持有 Root `option:write` PAT，同一 scope 已能改 Passkey 域和自定义 OAuth 提供方（`access_token_routes.go:158,178`），增量有限。修法同意：P1 用部署侧静态站点表。 |
| **P0-03** `users.id` 当 `sub` | **部分成立，降 P1（P2 阶段）** | `model/user.go:564,1029`（硬删除） | 需同时满足 MySQL 5.7、删除的是最大 ID、之后重启、且已有下游绑定（8.0 自增持久化，凭记忆）。修法：自有表存随机不透明 `sub`，Studio `external_id` 另行映射，并加数据库版本 preflight。 |
| **P0-04** PKCE 公式 | **成立，但只是文档笔误，降 P2** | A:497 | 正确写法是 `BASE64URL(SHA256(ASCII(verifier)))`。按错误公式实现只会互操作失败，不产生漏洞。用 RFC 7636 附录 B 向量验收。 |
| **P0-05** OIDC callback 直出 JSON | **成立，属 P2 阶段功能阻断** | `controller/user.go:159-170`（challenge 直接写响应）；`:207-224`（`c.JSON` 带 access_token）；A:504 | 中转页方案能解决，条件见表后专段。 |
| **P1-01** 存量入口无浏览器绑定 | **成立** | `router/api-router.go:72,78`；`controller/wechat.go:64,104`；`controller/user.go:210` | 补充：`GET /api/oauth/wechat?code=` 是顶级导航可触发、且会种 Refresh Cookie 的登录端点，Login CSRF 可直接构造。新品牌 Host 上应拒绝，nginx `location` 返回 404 即可，零代码。 |
| **P1-02** PNVS 本地 flow 与云端码非一对一 | **成立（逻辑推演，PNVS 行为未核实）** | `model/auth_flow.go:127-142` | 修法取最便宜的：同一 `phone_hmac` 全场景只保留一个有效代次，新发送在服务端作废旧 flow。 |
| **P1-03** 锁号可被外部触发 | **成立** | A:296、A:303 | 更简单的打法 Codex 没写：攻击者每天发满 10 条，受害者就收不到码。失败计数应按「号码 × 来源」，日发送限额对已登记设备留保底额度。 |
| **P1-04** 持锁调 PNVS | **成立** | `model/auth_flow.go:250-286`；A:291 | 仓库已有现成原语 `UpdateAuthFlowPayload`（`model/auth_flow.go:289-293`，CAS 语义）。用它做失败计数，锁外调云端，再短事务消费，不需要新造 `verifying` 状态机。 |
| **P1-06** 自有 Step-up 覆盖不了上游首次安全设置 | **成立** | `service/security_verification.go:389-395`（无密码回落 OAuth）；`:465-466`（无绑定即不可用） | 纯手机用户在上游开不了 2FA、注册不了 Passkey、生成不了 PAT、注销不了账号、也绑不了邮箱（`router/api-router.go:70`）。所以 Codex P0-01 的「先登记强因子」在 `password/set-initial` 交付前做不到。没有邮箱还意味着 A:552 的变更通知对主力人群是空的。 |
| **P1-07** 自有凭证验证绕过上游因子优先级 | **成立** | `service/security_verification.go:357-363,389-391`；上游 `/api/verify` 限流桶 `router/api-router.go:90` | 修法我与 Codex 不同：不要建 `/step-up/credential/verify`。有密码、2FA 或 Passkey 的用户直接复用上游 `/api/verify` 加 `RequireSecurityProof(AccountBind/Unbind)`，同包调用先例见 `controller/wechat.go:131-136`。自有 SMS grant 只发给三者皆无的账号。`Provider:"mobile"` 是否被上下文校验接受，实现前要核对。 |
| **P1-08** Grant 消费缺事务内会话复核 | **成立** | `model/auth_flow.go:83-88,103-124,148-152` | `ChangeUserPassword` 自带事务一点我未读源码。 |
| **P1-09** 改密后旧 Refresh Secret 保留 | **部分成立，降 P2** | `service/auth_session.go:211-232`；`:265-278`（重放检测）；PAT 随 AuthVersion 失效 `middleware/auth.go:289-295` | 这是上游自身改密的既有语义。真正要改的是 A:352：绑定微信不应递增 AuthVersion，否则用户的 PAT 全部失效；上游 `WeChatBind` 也不递增（`controller/wechat.go:149-151`）。换绑手机和短信重置直接全量吊销后重登。 |
| **P1-10** 缺用户侧唯一约束 | **成立** | `model/external_identity_claim.go:23-25`；`model/user_oauth_binding.go:13-15` | 强烈建议先评估复用 `external_identity_claims`，可同时解决 P1-20 和 P1-23。 |
| **P1-11** 固定名 Cookie 的多标签与别名问题 | **成立**

| `A:237`、`A:370`（`hosts` 含 `www`，`public_origin` 是裸域）；前端 `sign-in.tsx` 守卫未独立核实 | `www` 发起、裸域回跳必然丢 Cookie，这一条是确定性故障。修法：发起前 301 规范化到 canonical Host；Cookie 用 `__Host-` 前缀加每事务后缀名。 |
| **P1-12** 微信绑手机后 2FA 断点 | **成立** | `controller/user.go:165-168`（challenge 写完即返回）；二验完成走上游 `router/api-router.go:101-104` | 自有代码在二验完成处没有回调点，详见表后专段。 |
| **P1-13** 票据进请求日志 | **成立，但有零上游改动的修法** | `middleware/logger.go:40-49`；`relay/common/relay_utils.go:70-99` | ① 日志在 handler 之后才格式化，且 `RawQuery` 为空时走 `URL.Path`（`logger.go:42-49`），所以自有 callback 读完参数后清空 `c.Request.URL.RawQuery` 即可。② 前端回跳参数改名为含 `token` 的名字（如 `wx_token`），自动命中 `relay_utils.go:97` 的脱敏规则。nginx access log 仍需单独处理。 |
| **P1-14** 会话未绑站点、热开站 Origin 403 | **成立** | `middleware/auth_origin.go:62-74`（nginx 后 `request.TLS` 为 nil，只能靠白名单）；`common/session_cookie.go:45-117`（仅启动时读 env）；`service/auth_session.go:343` | 「后台加站免重启」（A:438、A:584）不成立：新 Host 不进 `SESSION_COOKIE_TRUSTED_URL`，刷新和登出会 403。另外 `session_cookie.go:97-114` 要求可信 URL 和 coding host 都在 `SESSION_COOKIE_DOMAIN` 之下，多根域同实例必须把它置空。 |
| **P1-16** code 重放吊销顺序与 API 不支持 | **成立** | `model/auth_flow.go:228-229,267-268`（已消费只返回错误，拿不到原行） | 更省的做法：首版只发 `id_token`，不发 access_token、不开 userinfo。没有可吊销对象，重放只需拒绝。 |
| **P1-17** 旧账号认领与 `sub` 一致性 | **部分成立** | 未独立核实源码，属逻辑推演 | `UserInfo.sub` 与 `id_token.sub` 一致性校验必须补。「回收号认领旧账号」与 P0-01 是同一个共性风险，用同一道休眠闸处理，不必另立规则。 |
| **P1-19** 自动 `BindInvite` 绕过确认 | **未独立核实，倾向成立** | 仅核到邀请 Cookie 用 `SessionSecret` 签名（`controller/apiduo_invite.go:27`） | 保留「候选、确认、绑定」三段式。 |
| **P1-20** 三库索引与迁移互斥 | **索引部分不成立；互斥部分成立** | `model/passkey.go:26`（`varchar(512)` 唯一索引，utf8mb4 下 2048 字节）；`model/user_oauth_binding.go:15`（`varchar(256)`）；`common/init.go:91` | 上游现有索引已远超 767 字节，受支持的部署必然是 3072 上限，864 字节不是问题。4KB 页是非默认配置（凭记忆）。真正要改的是 A:138 与 A:151 的长度矛盾。`NODE_TYPE != "slave"` 即 master，蓝绿双 master 并发迁移的风险成立。 |
| **P1-21** 中心 Passkey RP 与本地二验冲突 | **成立** | `model/passkey.go:24`（每用户一把）；`service/security_verification.go:361-365`（登录策略不分 Host） | RP 校验细节未读。P1 不做中心 RP 迁移。 |
| **P1-23** 删除不清理新身份 | **成立** | `model/user.go:1029`；`model/external_identity_claim.go:111` | 复用 `external_identity_claims` 可能直接获得释放逻辑，但删除路径是否调用 `releaseAll…` 我没核实。 |
| **P1-24** 跨库微信与同库票据矛盾 | **成立** | `model/auth_flow.go:144-150,217-222` | S3 应改为「仅同库站」，跨库站一律走 OIDC。 |

### P0-01 专段：定级是否公允，最小防线是什么

**共性风险。** 密码登录、旧微信登录、邮箱重置、带 `api_key:reveal` 的 PAT，任何一个单因子都能拿到完整 Key。把它定为本方案特有的 P0 不公允。

**短信带来的新增量只有一个：凭据会易主。** 密码和微信不会被运营商转给陌生人，手机号会。这里要分两种情况：

- **二次放号撞上有密码或已绑微信的老账号**：账号里存在独立因子，可以要求补验。
- **新号主接管纯手机账号**：账号里没有任何独立因子。Codex 的「补独立因子」只有两个结果，把原主也锁死，或者被迫强制登记；而 P1-06 已证明纯手机用户在上游登记不了。

**最小成本防线（不改变「手机号为主」的日常体验）：**

1. **休眠闸。** 身份行加 `last_verified_at`，每次短信登录成功时刷新。超过 N 天未验证且账号有资产（余额、有效订阅或存在 Key）时，不直接调 `setupLogin`：
   - 有密码或已绑微信：补验其一即过。「微信为辅」在这里正好充当独立因子，成本是扫一次码。
   - 两者皆无：走 A:252 的充值记录辅助校验（从 P2 提到 P1）或人工申诉。
   - N 建议 90 天，需对照运营商实际回收周期确定，我没有核实这个数字。
2. **引导登记。** 有资产但无第二因子的账号，短信登录后强提示绑微信或设密码。这依赖 `password/set-initial` 先交付。
3. **如实写明残余风险。** 活跃期内被回收的纯手机账号无解。A:242-252 的「二次放号防线」只挡换绑和找回，不挡登录，文案需要改。

Key 明文读取加 step-up 要动上游路由（`router/api-router.go:347`），建议列为 P2 并单独认合并成本。

### P0-05 与 P1-12 专段：中转页能否彻底解决

**P0-05 能解决**，前提是五点都做到：

- 后端 callback 验完 OIDC 后签一次性票据，303 回固定前端路径。
- 票据绑定发起浏览器的 `__Host-` Cookie。
- 中转路由不复用 `/sign-in`，避免已登录守卫提前跳走（该守卫我未核实）。
- query 参数名含 `token`，callback 清空 `RawQuery`。
- 前端 POST 的响应走 `handleLoginResult`。Refresh Cookie 是 `SameSite=Strict`（`service/auth_session.go:333-341`），在同源 POST 响应里可以正常写入。

**P1-12 不能靠中转页解决。** 断点不在回跳，而在 `setupLogin` 发出 challenge 后请求就结束了，二验由上游 handler 完成，自有代码拿不到「二验已通过」的时机。闭环做法：

- `wechat/complete` 只生成绑定意图 flow，内容为 uid、AuthVersion、openid、AppID、Cookie 哈希，有效期 10 分钟。
- 用户正常完成登录（含二验）后，前端带会话 POST `wechat/bind/confirm` 消费它。
- 有无 MFA 的账号统一走这条路径，不分叉。

## 3. Claude 独立新增发现

**N1｜QRLJacking 未设防（P1）**
- 证据：`A:237` 的 Cookie 绑定只防 Login CSRF。攻击者在自己浏览器发起扫码，把二维码投给受害者，受害者确认后票据回到攻击者浏览器，Cookie 哈希匹配。`A:596` 全矩阵共用一个应用名，受害者无从分辨是哪个站。
- 修复：微信在未记住的设备上首次登录且账号有资产时，追加一次短信码（用 `__Host-` 设备 Cookie 记住已验证设备）；`wechat_oauth` flow 有效期从 10 分钟缩到 5 分钟；微信登录成功后给手机号发通知。

**N2｜OIDC Bearer 与全局 PAT 审计中间件冲突（P1，P2 阶段）**
- 证据：`router/api-router.go:22` 全局挂 `AccessTokenAudit`。任何非内部 JWT 的 Bearer 都进入 `lookupAccessToken`（`middleware/audit.go:278-282`），不带 PAT 前缀的按 legacy 令牌去查用户表（`middleware/auth.go:268-276`）。每次 userinfo 调用都会拿 OIDC token 做一次 legacy 查库。
- 证据：`router/api-router.go:24` 的全局限流若按 IP 计，RP 后端出口 IP 会让该站所有登录共享一个桶（限流维度未核实）。
- 修复：首版不发 access_token、不开 userinfo，`phone_number`、`amr`、`auth_time` 全放 `id_token`；RP 后端 IP 做限流豁免。

**N3｜Origin 校验不是全局的，新登录 POST 默认裸奔（P1）**
- 证据：`SessionCookieOriginGuard` 只挂在刷新和登出两条路由（`router/api-router.go:95,97`），且 `SessionCookieSecure=false` 时直接放行（`middleware/auth_origin.go:20-23`）。它对微信和 Passport 的跨站 GET 回调没有影响。
- 风险：反过来，`sms/verify`、`wechat/complete`、OIDC 中转消费都没有 CSRF 防护。现有 handler 解 JSON 不看 Content-Type（如 `controller/wechat.go:126`），`text/plain` 表单的顶级导航可以携带 JSON 体。攻击者拿自己手机号的 flow 和验证码，就能让受害者浏览器登进攻击者账号。
- 修复：自有匿名登录 POST 强制 `Content-Type: application/json`，否则 415；Origin 按静态站点表精确匹配，不依赖 `request.TLS`。`A:554` 的「复用思路」要落成硬规则。

**N4｜绑定场景的枚举差异（P2）**
- 证据：`A:467` 允许 `bind` 场景「精确提示号码已被占用」，任何注册用户都能批量探测手机号是否注册。`wechat/complete` 的 `next_step` 差异只暴露扫码者自己的状态，可以接受。
- 修复：`bind` 场景同样先发码，占用结果在验码通过后才返回。

**N5｜既有绑定与清绑接口不认识新身份（P1）**
- 证据：`POST /api/oauth/wechat/bind` 和 `/api/oauth/email/bind` 接受 `account_security:write` PAT（`middleware/access_token_routes.go:58-59`，`controller/wechat.go:112`），新方案却要求绑定类操作拒绝一切 PAT，两套口径并存。
- 证据：管理员清绑定和重置 Passkey（`controller/custom_oauth.go:569`、`router/api-router.go:201`）不触及新身份表，客服「清空登录方式」后手机号仍能登录。
- 修复：新品牌 Host 关闭旧 `wechat_id` 绑定入口；提供自有的管理员清身份接口；应急封号以 `Status` 为准（`controller/user.go:174` 会拦截）。

**N6｜SSO 会话的签发时机与 `auth_time`（P1，P2 阶段）**
- 证据：二验完成由上游 handler 收尾（`router/api-router.go:101-104`）。SSO Cookie 如果在 `sms/verify` 内签发，就早于二验，跨库站可据此免二验登录。
- 证据：`UserSession` 只记主登录方式（`service/auth_session.go:117`），`A:157` 的表没有 `auth_time` 和 `amr`，`A:161` 的「复用并更新 last_seen」会让 `max_age` 和 `prompt=login` 失去依据。
- 修复：SSO 会话只能由会话态端点签发，要求 `GetSessionAuthIdentity`，由中心页在登录完全结束后调用；表里存 `auth_time` 和 `amr`，复用时不刷新 `auth_time`；换用户时必须轮换。

**N7｜`SESSION_SECRET` 不一致的真实故障面（P1）**
- 证据：默认值是进程级随机 UUID（`common/constants.go:39`），env 可覆盖（`common/init.go:59`）。flow 哈希（`model/auth_flow.go:145`）、访问 JWT（`service/auth_token.go:55`）、会话缓存键（`model/user_session.go:127`）、邀请 Cookie 都由它派生。
- 更正题设：Refresh Cookie 是不透明的 `sid.secret`（`service/auth_session.go:96,235`），不存在「解密失败」。真实故障是：同库多实例密钥不同时，A 实例建的微信 flow 在 B 实例回调查不到，A 签的 JWT 在 B 验不过，重启后在途流程全部失效。
- 修复：未显式配置就拒绝启动；同库实例把密钥的 HMAC 指纹写入 option 表互相比对；`phone_hmac` 用独立的 `APIDUO_PHONE_PEPPER`，否则轮换密钥会让首购防薅表整体失效。

**N8｜中心域默认暴露全部功能面（P2，推演，未读路由代码）**
- 依据：`A:192` 把 OIDC 端点挂在共享路由上，所有 Host 都会响应；`passport.tokenduo.cn` 也会提供完整控制台和中继接口。
- 修复：OIDC 和微信 callback 按 Host 精确放行；中心域在 nginx 层只开放 `/api/apiduo/auth/*`、`/api/apiduo/oidc/*`、登录页和静态资源。

## 4. 最终 P1 最小安全落地清单

1. P1 只做同库 `tokenduo.cn`、`jieapi.cn` 加中心回调域。OIDC OP、`user_sso_sessions`、`user_passport_links`、BrandRegistry 后台、中心 Passkey 全部移到 P2。
2. 站点信任配置（Host、canonical origin、登录方式、自动注册）用部署侧静态表，不进 `options`，未登记的 Host 一律拒绝认证请求。
3. 启动 preflight：`SESSION_SECRET` 显式配置且同库实例指纹一致；`SESSION_COOKIE_SECURE=true`；`SESSION_COOKIE_DOMAIN` 为空；所有站点 origin 已进 `SESSION_COOKIE_TRUSTED_URL`；nginx realip 生效。
4. 发起前 301 到 canonical Host。浏览器绑定 Cookie 用 `__Host-` 前缀加每事务后缀，`HttpOnly; Secure; SameSite=Lax`。
5. 所有自有匿名登录 POST 强制 `application/json` 并做精确 Origin 校验；`wechat/start` 统一为 POST。
6. 所有回跳采用「后端 callback → 303 固定前端中转路径 → 同源 POST 消费一次性票据 → `handleLoginResult`」。参数名含 `token`，callback 读完即清 `RawQuery`，nginx 日志同步去 query。
7. 短信登录加休眠闸：超过 N 天未验证且有资产的账号，必须补验密码或微信；两者皆无的走辅助校验或人工。方案里写明残余风险。
8. 微信在未记住设备上首次登录且账号有资产时追加短信码；微信首次关联只生成绑定意图，登录（含二验）完成后由会话态接口确认提交。
9. 同一 `phone_hmac` 全场景只保留一个有效发送代次，新发送在服务端作废旧 flow；失败计数用 `UpdateAuthFlowPayload` 的 CAS，云端核验放在锁外。
10. 失败锁定按「号码 × 来源」计，日发送限额给已登记设备留保底；短信和人机验证各设独立预算与熔断。
11. 已有密码、2FA 或 Passkey 的用户一律走上游 `/api/verify` 加 `RequireSecurityProof`；自有 SMS grant 只发给三者皆无的账号，并保存完整 `AuthSessionIdentity`，执行时调 `ValidateAuthSessionWithTx`。
12. P1 必须交付 `password/set-initial`，否则纯手机用户无法开 2FA、注册 Passkey、生成 PAT 或注销。
13. 身份表建双向唯一约束（外部主体唯一、用户槽位唯一），优先评估复用 `external_identity_claims`；定义软删、硬删、封禁、管理员清身份时的释放规则。
14. 绑定微信不递增 AuthVersion；换绑手机和短信重置密码后全量吊销并重新登录；对已开 MFA 的账号，短信和邮箱重置统一禁用。
15. 新品牌 Host 在 nginx 层屏蔽 `GET /api/oauth/wechat`、`/api/oauth/:provider` 等未绑浏览器的旧登录入口；首购和邀请优惠在接入真实账务事务前对新渠道关闭。