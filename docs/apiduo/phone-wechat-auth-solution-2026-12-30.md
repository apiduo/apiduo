# 注册登录拓展方案：以手机号为主、微信为辅（重安全）

> **⚠️ 已被 2026-12-31 总纲方案收敛与部分取代**：最新架构、多站/跨库 Passport OIDC、现网备案与代码核查勘误、合并块数约束（单上游文件 ≤3 块）请以 `docs/apiduo/auth-architecture-passport-2026-12-31.md` 为准；本文保留用于查阅单站身份表、短信防刷与基础安全设计细节（如与本总纲冲突，以总纲为准）。
> 状态：历史方案评审稿（未改业务代码）
> 日期：2026-12-30
> 基线：本地 `HEAD`（上游同步基线 `0143253591179419b6a1a374ee8e350018dd6c66`）
> 替代关系：取代 `docs/apiduo/auth-login-methods-design.md`（2026-11-30 设计稿）。旧稿方向对，但部分前提已被当前代码推翻，见 §3。
> 安全基线：OWASP ASVS **5.0.0**（2025-05-30 发布，当前最新稳定版；条款编号已按官方 CSV 逐条核对）+ OWASP Authentication / Session Management / Multifactor Authentication Cheat Sheets。

---

## 1. 结论与核心决策

**一句话方案**：以 `user_auth_identities` 统一外部身份表承载「手机号（E.164）」和「微信（unionid/openid）」，手机号是唯一可作主键归并身份的标识，微信只做「已验证归属后的登录快捷方式」；所有登录出口只调 `setupLogin`，所有绑定/换绑/合并走 step-up proof + `AuthFlow` 一次性状态 + 单事务锁序。

六条不可妥协的决策：

1. **手机号为主 ≠ 裸短信打天下**：默认主路径是「手机号 + 短信验证码」，但必须同时提供 Passkey / TOTP 作为更强第二因子，并在高敏操作（创建 API Key、提现/充值退款、换绑手机、注销）强制 step-up。SMS 是 PSTN 信道，存在 SIM swap、二次放号与短信劫持风险（ASVS `v5.0.0-6.6.1`）。
2. **微信不做独立新账号的起点，做「绑定后一键回登」**：PC 微信扫码或微信内网页授权成功后，已绑定 `user_auth_identities` 的直接 `setupLogin`；未绑定的返回短期 `next_ticket`（5 min、一次性）进入「验证手机号」页——有手机号则绑定/归并到对应账号，无手机号才允许（且受 `RegisterEnabled` 约束）创建新号。这样从根上消灭「微信建一个号、手机号又建一个号」的双账号问题，也避免无手机号空号薅注册赠送额度。
3. **绝不自动合并账号（不迁余额、不迁令牌、不迁订阅）**：手机号已属于另一账号时，默认**拒绝绑定并提示换号或走人工申诉**；唯一例外是「微信首次登录后引导验证手机号，且该手机号已有账号」——此时明确告知用户「将绑定到手机号 `138****8000` 对应的已有账号」，经用户确认后把**微信身份绑到该手机号账号**（不是把两个账号的数据合并），绑定前要求完成一次 step-up 或旧号证明。任何「两个已有 user 合并成一个」的需求一律人工工单处理。
4. **验证码状态不复用 `common/verification.go`**：该文件实际是**进程内 map、容量 10**，多实例下完全不共享（详见 §3 发现 F1）。新短信验证码采用 `auth_flows`（数据库，天然跨实例、HMAC token、行锁、CAS 一次性消费）+ Redis 仅做**原子限流计数**；若后续做运营商「一键登录」，必须满足「无 Redis 不退化为单机内存限流」的硬约束。
5. **只在新代码里写新逻辑，上游文件改动压到最小并精确预算**：路由统一挂 `router/apiduo_routes.go` 的 `apiduoModules`（该文件是 apiduo 自有文件，不占上游合并面）；匿名新路由必须在 `router/access_token_scope_test.go` 的 `accessTokenExemptRoutes` 或 `middleware` 的 `accessTokenRouteRules` 显式声明，否则 CI 测试直接失败。merge-budget 是**只降不升的硬上限**（当前 `485 / 2429 / 28287 / 8902`），上调四项数字必须逐条写理由。
6. **先卡资质与外部依赖关键路径，代码并行**：微信开放平台「网站应用」审核 1–7 个工作日（开发者资质认证另需时间）；传统短信服务的企业资质 + 签名运营商实名报备需 **5–10 个工作日且无时效承诺**。不想等报备可先用**阿里云号码认证·短信认证（PNVS `SendSmsVerifyCode` / `CheckSmsVerifyCode`）**——免自备签名/模板/资质报备、支持个人实名、当天可用、平台托管验证码生成与核验，天然规避自研验证码存储的一批坑（见 §6.4）。

---

## 2. 市面成熟方案参考与选型取舍

| 参考对象 | 它的核心做法 | 值得借鉴 | 本项目不照搬的部分 |
| --- | --- | --- | --- |
| **Authing / Logto / Clerk**（身份云） | 「用户（User）」与「身份标识（Identity / Identifier）」分离；一个用户挂多个 identity；第三方首次登录触发 **Account Linking（询问绑定 / 字段匹配）**；MFA 与 Step-up 独立于登录方式 | `user_identities` 模型、微信「询问绑定」而非「同昵称/同邮箱自动合并」、factor 生命周期与登录方式解耦 | 不引入外部 IDaaS（会增加用户数据出境/第三方依赖与计费耦合，且要重写 `setupLogin` 与配额/分组体系） |
| **阿里云 / 腾讯云 PNVS + 融合认证** | App/H5 走运营商网关「一键登录/本机号码校验」，失败回退短信；Web 端用「短信认证」托管发码、验码、防暴破 | 短信认证优先用云厂商托管核验（`CheckSmsVerifyCode` 自带失败次数上限与一次性核销）；H5 一键登录仅在蜂窝网络可用，必须保留短信兜底 | Web PC 浏览器无法可靠做运营商取号（依赖本机流量网关，Wi-Fi 下必失败），所以 PC 不承诺「一键免输手机号」 |
| **微信生态标准实践**（微信官方文档 + Authing 微信方案） | 网站应用 `snsapi_login` 扫码（支持 PC 微信快速登录与内嵌 `wxLogin.js`）、公众号网页授权（`snsapi_base`/`snsapi_userinfo`）、小程序 `getPhoneNumber`；多应用靠 `unionid` 归并 | PC 优先开放平台网站应用扫码（内嵌二维码体验好），微信内 H5 走服务号网页授权；`openid` 按应用隔离、`unionid` 跨应用唯一 | 不采用「关注公众号回复 6 位码」作为主路径（体验差、转化漏斗长），现有 `controller/wechat.go` 仅保留兼容 |
| **NIST SP 800-63B / OWASP ASVS 5.0** | PSTN SMS 属受限认证信道，须告知风险并提供非 PSTN 替代；OTP 一次性、限时、限次、绑定原始认证请求；找回密码不得绕过已启用的 MFA | 绑定/找回/敏感操作不因「能收短信」而跳过 TOTP/Passkey；短信只证明「此刻持有该 SIM」，不证明「长期是本人」 | 不做「短信验证码直接关闭 2FA / 直接重置密码并自动登录」 |

---

## 3. 当前代码库核查结果与旧稿勘误（全部基于本仓库源码核实）

### 3.1 可以直接复用的现成底座（比 11-30 时更强）

| 底座 | 位置 | 能直接拿什么用 |
| --- | --- | --- |
| 唯一登录出口 | `controller/user.go` `setupLogin` / `setupLoginAtAuthVersion` / `writeLoginResponse` | 自动走 `service.StartLoginVerification`（TOTP / Passkey 二验）→ `CreateLoginSession(AtAuthVersion)` → HttpOnly Refresh Cookie（`SameSite=Strict`）+ `recordLoginAudit` |
| 通用一次性凭证流 | `model/auth_flow.go` `AuthFlow` / `CreateAuthFlow` / `GetAuthFlow` / `ConsumeAuthFlow` / `ConsumeAuthFlowWithAction` | 256-bit 随机 token、DB 只存 HMAC、行级锁（`FOR UPDATE` + no-op write 兼容 SQLite）、支持 `Intent` / `SessionId` / `UserId` 精确匹配与消费回调同事务提交 |
| 邮件绑定完整范本 | `model/email_binding.go` + `service/email_binding.go` | 「重发保留原 deadline 与失败计数」「失败次数递增必须提交事务、结果作为返回值带出」「消费 flow 与写绑定同事务」——**直接照抄这套模式写 `phone_binding.go`**，不要写进 `auth_flow.go`（避免上游文件冲突） |
| Step-up proof | `service/security_verification.go` `RequireSecurityProof` / `ConsumeOperationProof` / `VerifySecurityInput` | proof 绑定 `AuthSessionIdentity` + `Scope` + `ContextHash`（HMAC），单次消费，支持 TOTP / Passkey / Password / OAuth |
| 会话失效与并发保护 | `model/account_security.go` `ChangeUserPassword`、`model/user_auth_cache.go` `IncrementUserAuthVersionWithTx`、`service.AdvanceCurrentSessionToUserVersion` | 绑定/换绑后 `AuthVersion+1` 使其它设备会话全部失效，再用 `AdvanceCurrentSessionToUserVersion` 把**当前会话**推进到新版本并轮换 token（`controller/user.go` 改密码就是这么做的），用户无感保持登录 |
| 密码哈希 | `common/account_password.go` | 默认已是 **argon2id**（可通过环境变量切 bcrypt）。低熵 6 位验证码哈希用 `HashAccountPassword`（argon2id）比纯 SHA256 抗离线爆破强得多，与 `email_binding.go` 一致 |

### 3.2 新核查出的安全缺口与事实（影响方案设计）

> 以下均为仓库代码事实，不是猜测。

- **F1（高危，影响邮箱也影响任何想复用它的短信逻辑）**：`common/verification.go` 的 `verificationMap` 是 `sync.Mutex` 保护的单机 `map[string]verificationValue`，且 `verificationMapMaxSize = 10`！超过 10 个 key 触发 `removeExpiredPairs()`（只删过期项，未满 10 分钟仍留着），意味着**第 11 个并发注册者会把整个 map 撑到无限大**；更致命的是多副本部署时 A 实例发码、B 实例验码必失败。记忆与旧稿写的「验证码 Redis 5min 一次性」**与代码不符**（10 分钟、进程内）。手机号体系**绝不调用 `RegisterVerificationCodeWithKey`**。存量邮箱验证码迁移到 Redis/DB 单列为可选修复项（见 §12）。
- **F2（注册入口解耦已完成）**：旧稿 §2 说的「`self_use_mode` 隐藏注册」**当前已解决**。`web/src/features/apiduo-login/sign-up-guard.tsx` 与 `web/src/features/auth/lib/registration-availability.ts`（均为 apiduo 自有文件）已明确 `self_use_mode_enabled` 不参与判定，注册可用性 = `register_enabled !== false && (password_register_enabled !== false || hasOAuthProvider(status))`。
  - **新注意点**：接入手机号登录/注册后，必须同步更新 `registration-availability.ts`（自有文件，改起来零合并成本）和 `sign-up-guard.tsx`（自有文件）的 `hasOAuthProvider` / `any` / `password` 分支，让「只开手机验证码注册、关掉密码注册」能正常显示手机注册表单；同时 `PasswordRegisterEnabled` 的语义要在后端明确：**它只控制「用户名+密码」注册，还是控制所有自建渠道注册**？建议保持现有 `RegisterEnabled` 为总闸，新增独立的 `MobileRegisterEnabled`（默认关），不与 `PasswordRegisterEnabled` 做 AND，避免重蹈「开了 A 忘了开 B」的配置事故。
- **F3（OAuth `state` 只防跨站回调，不绑发起浏览器 → Login CSRF 风险）**：`controller/oauth.go` 的 `GenerateOAuthCode` 在匿名 `login` intent 下不记录任何浏览器绑定凭证；回调 `HandleOAuth` 对 `login` intent 不校验 `SessionId`，前端 `routes/oauth/$provider.tsx` 拿到 URL 中的 `state` 后直接 `api.get('/api/oauth/'+provider)` 换取会话，且 `search.redirect`（URL 查询参数里的 redirect）优先级高于 `sessionStorage` 里存的 `oauth_login_redirect`。
  - 攻击场景：攻击者自己走完 GitHub/微信授权拿到回调链接 `https://apiduo.cn/oauth/wechat_open?code=...&state=...`（或先拿 state 再诱导受害者访问），在未过期前发给受害者点击，受害者的浏览器就会登录成**攻击者的账号**（Login CSRF），受害者后续充值、填写的 Key 都进了攻击者账号。
  - 旧稿 §7.2 写的「`state` 存 Redis 10 分钟绑定来源 IP 段」既不防这个（扫码时手机和 PC 的 IP 本来就不同），也没绑浏览器。
  - **正确做法（本方案强制）**：
    1. 发起登录时 `POST /api/auth/wechat/qr/start`（或 `wechat/qr/status` 轮询流程）在服务端生成一次性 `flow_token`（存 `auth_flows`），同时下发一个 **HttpOnly Cookie `new_api_oauth_flow`**（`Path=/api/auth/wechat`，`Secure` 跟随生产配置，`SameSite=Lax`——必须是 `Lax` 而不是 `Strict`，因为微信授权回调是跨站顶级导航 GET，`Strict` 会导致 Cookie 不带回；或 `SameSite=None; Secure` 若做跨站嵌入，本站推荐 `Lax`）。
    2. Cookie 的值是另一个 256-bit 随机 secret，DB `AuthFlow.Payload` 里只存它的 SHA-256/HMAC 摘要。
    3. 微信回调**不签发会话**，只消费微信 `code`（防 code 重放）并把验证后的微信身份写入 `AuthFlow.Payload` 标记 `authorized`，然后 302 到前端无凭证页面 `/sign-in/wechat/callback?flow=<公开非秘密ID>`。
    4. 前端拿着 `flow` + 浏览器自动携带的 `new_api_oauth_flow` Cookie，调用 `POST /api/auth/wechat/complete`（走 `middleware.SessionCookieOriginGuard()` 校验 Origin 为可信站点），服务端校验「`flow` 存在且未过期 + Cookie secret 与 flow 内摘要匹配 + flow 未被消费」后，原子消费 flow 并调用 `setupLogin` 或返回 `next_ticket` 去绑手机号。
    - 这样：**攻击者把链接发给受害者，受害者浏览器没有攻击者发起时的 `new_api_oauth_flow` Cookie，complete 必然 403**；而跨站 `<form>` POST 伪造则被 Origin Guard 拦截（`v5.0.0-3.5.1` / `3.5.3`）。
    - 若用 `wxLogin.js` 内嵌 iframe（`self_redirect: true`），回调发生在 iframe 内，同源页面读取 `window.name` 或轮询 `POST /api/auth/wechat/qr/poll`（带 `new_api_oauth_flow` Cookie + Origin 校验）完成登录——**扫码登录天然需要「发起浏览器 vs 手机微信」跨设备协同，Cookie 绑定发起浏览器正好完美适配**。
- **F4（纯手机/纯新微信用户会被 step-up 卡死）**：`service/security_verification.go` 的 `securityVerificationPolicy` 对绑定/改密/建 Token 等 scope，在无 2FA、无 Passkey 时只给两个兜底方法：`state.HasPassword` → `password`，否则 → `oauth`。而 `verificationOAuthProviders(user)` **只遍历 `oauth.GetAllProviders()` 和 `user_oauth_bindings`，根本不看 `users.wechat_id` 列**（看 `security_verification.go:489-508` 的 switch 只有 github/discord/oidc/linux_do/telegram 五种，连旧 `wechat_id` 都没列进去）。
  - 后果：一个「纯手机号注册、未设密码、未开 2FA/Passkey」的用户，或者「绑定了新微信身份的用户」，在创建 API Key（若开启 step-up）、绑定微信、换绑手机、设置密码时，step-up 方法列表为空或全 `Available=false`，**直接被锁死在账号安全页**。
  - **必须配套解决**（本方案将其列为 P1 阻断项）：
    1. 新增 `VerificationMethodSMS = "sms"`，加入 `securityVerificationPolicy`：当用户绑定了已验证手机号时，对 `account.binding.bind` / `account.binding.unbind` / `account.password.set` / `access_token.generate` / `access_token.update` / `access_token.revoke` 开放 `sms` 方法（**但注意 §5.5 的限制：换绑手机号、找回密码、关闭 2FA 不允许用「当前手机号短信」作为唯一 step-up，以防 SIM swap 一锅端；这类高敏操作若已开 TOTP/Passkey 则强制用 TOTP/Passkey，未开则要求旧手机验证 + 新手机验证，并触发 24h 安全冷静期保护**）。
    2. 纯短信 step-up 的流程：用户请求 proof（`method=sms`）→ 服务端用 `AccountBindingContext` 扩展示例或新内部 context 生成绑定该次操作 `ContextHash` 的短信验证码（`AuthFlow` purpose=`sms_step_up`，payload 里存 `context_hash` 与 `auth_version`，TTL 5 min）→ 用户输码 → 服务端调 `CompleteSecurityVerification(identity, binding, "sms")` 签发一次性 `proof_token` → 后续业务接口 `RequireSecurityProof` 原样消费。**复用现有 `VerificationScopeAccountBind` / `VerificationScopeAccountUnbind` 常量，不新增 `VerificationScope*` 常量**（原因见 F8），因此不会触发 `TestAccessTokenVerificationScopesAreAllListed` 的目录改动，且自动继承现有的 PAT 拒绝策略。
    3. `verificationOAuthProviders` 对微信的补齐：要么不改 `verificationOAuthProviders`（新微信走 `user_auth_identities` 表，上面方案 2 已让纯手机/微信用户有 `sms` 或 `password` 可用），要么在 `security_verification.go` 里以 `APIDUO:phone-wechat-auth` 标记补一个查询分支。**推荐只做方案 2（加 `sms` 方法）**，改动点集中在自有文件 + `security_verification.go` 少量 switch case，不碰 OAuth provider 抽象。
- **F5（旧 `users.wechat_id` 无 DB 唯一索引，且 `WeChatAuth` 建号非原子）**：
  - `model/user.go` 里 `WeChatId` 的 tag 只有 `gorm:"column:wechat_id;index"`（普通索引，非 unique）；`UpdateUserBindColumnForSessionWithTx` 靠「先 count 再 update」防并发，**两个并发绑定同一 `wechat_id` 可以双双通过 count**。
  - `controller/wechat.go` 的 `WeChatAuth` 建号时只检查 `common.RegisterEnabled`，**没检查 `WeChatAuthEnabled` 之外的注册渠道开关、没走 `withNormalizedEmailLock` 之外的并发 username 保护**（`"wechat_" + GetMaxUserId()+1` 在并发下可撞唯一索引报错），且**旧 `WeChatAuth` 完全不支持 `intent=bind` 时绑定到正确会话以外的合并逻辑**（它的 `WeChatBind` 则要求 step-up proof，但 context 里把一次性 `code` 放进 `AccountBindingContext` 且 `BindVerificationOperation` 对 `"wechat"` 做了特判——这是现有能跑的逻辑，不要破坏）。
  - 本方案的新微信身份（`wechat_open` / `wechat_mp` / `wechat_mini`）**一律写 `user_auth_identities`，不写 `users.wechat_id`**，靠数据库 `UNIQUE(provider, subject)` 与 `UNIQUE(provider, app_id, subject)` 硬约束兜底。存量 `users.wechat_id` 做一次性**幂等回填**进 `user_auth_identities`（provider=`wechat_legacy_mp_code`，subject=`wechat_id`，冲突行记录审计报告不强行覆盖），保留旧列只读兼容，避免动 `userBindColumns` 和上游 `AccountLoginMethods`。
- **F6（`TurnstileCheck` 的三个细节不能直接裸用）**：`middleware/turnstile-check.go` 实测：
  1. token 只从 `c.Query("turnstile")` 读（POST JSON body 里的 `turnstile` 字段它不读）；
  2. `TurnstileCheckEnabled=false` 时**直接放行**；
  3. `siteverify` 响应只解析 `success bool`，**不校验 `hostname` 与 `action` / `cdata`**（`v5.0.0-6.8.1` 精神：防跨站点/跨应用票据混用）。
  - 处理：发码限流封装成**自有中间件 `PhoneSMSRiskMiddleware`**（放在 `middleware/apiduo_sms_risk.go` 新文件），读 body 或 header `X-Turnstile-Token`，调统一 `service.VerifyTurnstileToken(ctx, token, remoteIP, expectedAction, expectedHostname)`，校验 `success && action == "sms_send" && hostname ∈ 允许站点集合`，并且**对发码接口强制要求人机校验开启**（管理员开了手机登录却没配 Turnstile/图形验证码时，后台给出显著红色告警，生产环境允许配置降级为云厂商 PNVS 自带风控，但必须在后台显式确认风险）。登录接口可继续沿用上游 `TurnstileCheck()` 不动，新接口走自有强化版。
- **F7（`TRUSTED_PROXIES` 默认值与 IP 限流）**：项目支持 `TRUSTED_PROXIES`（`middleware/trusted_proxies.go`），但未设置时默认信任回环 + RFC1918/ULA 全部私网段并打 warning。若容器端口映射为 `0.0.0.0:3000:3000` 或同 docker 网络内有其他容器可直连 apiduo，攻击者可伪造 `X-Forwarded-For` 绕过 IP 限流（`v5.0.0-15.3.4`）。
  - 上线前置检查：生产 `.env` 显式配置 `TRUSTED_PROXIES` 为实际 nginx 出口 IP/CIDR（宿主机 nginx 走 docker 网关时填网关 IP，如 `172.18.0.1/32`，**不能照抄文档示例的 `127.0.0.1` 导致丢真实 IP**，也不能填 `none` 除非确认直连），容器端口只绑 `127.0.0.1`。
- **F8（两个会被 CI 卡住的「隐藏测试契约」）**：
  1. `router/access_token_scope_test.go` 的 `TestAccessTokenRouteRulesCoverEveryDashboardRoute` 遍历**所有已注册的 `/api/*` 与 `/pg/*` 路由**：
     - 不在 `accessTokenExemptRoutes`（匿名豁免名单）里的路由，必须在 `middleware.AccessTokenRouteRule` 里**恰好声明 1 次**（在自有文件里 `init()` 写 `accessTokenRouteRules["POST /api/..."] = accessTokenSessionRule` 即可，无需改上游 `access_token_routes.go`，因为都在 `package middleware`）。
     - 在 `accessTokenExemptRoutes` 里的每一条又**必须真实已注册**（`assert.True(registered[key])`），所以路由开关不能在注册层面「关掉就不注册」导致 exempt 断言失败——**路由永远注册，功能开关在 handler 里判断**（与现有 `/api/user/login` 一致）。
     - 修改 `accessTokenExemptRoutes` 需要改上游文件 `router/access_token_scope_test.go`（一个 `APIDUO:phone-wechat-auth` 块，约 +12 行、1 块）。
  2. `TestAccessTokenVerificationScopesAreAllListed` 用 **AST 扫描 `service/*.go` 里所有名字以 `VerificationScope` 开头的常量**，要求每个都在 `service.AccessTokenVerificationScope` 表里有条目，否则测试失败。
     - **规避**：手机号 step-up 复用现有 `VerificationScopeAccountBind` / `VerificationScopeAccountUnbind` 常量，**不要新增 `VerificationScopeSMS*` 常量**；手机号 step-up 的内部 flow purpose 常量放在 `model/` 或自有 `service/phone_step_up.go` 且命名为 `phoneStepUpPurpose` / `PhoneAuthFlowPurposeSMS`（不以 `VerificationScope` 开头）。
  3. `markercheck` 标记正则实测为 `APIDUO:([a-z0-9-]+):(BEGIN|END)`：**feature 名只能小写字母、数字、连字符**（不能带下划线！）。本方案统一用 `APIDUO:phone-wechat-auth:BEGIN` / `END`。

### 3.3 旧设计稿其他需要修正的结论

| 旧稿结论 | 修正后结论 |
| --- | --- |
| 「`users.email` 无唯一约束，永远不能作为合并依据」 | 半过时：`Email` tag 确实只有普通 `index`，但模型层已实现 `withNormalizedEmailLock`（PG advisory lock / MySQL gap lock）+ `EnsureEmailAvailable` / `prepareForInsert` 在事务内强制唯一（`model/user_update_test.go` 有专门测试）。即便如此，**本方案仍禁止按 email 自动合并/归并账号**，因为 OAuth `oauthUser.Email` 未区分 provider 是否 verified（`findOrCreateOAuthUser` 目前只检查 `EnsureEmailAvailable` 冲突报错，不查 `email_verified` claim） |
| 「登录未命中返回 `need_register` 不自动建号，默认关自动注册」 | 对「输错一位手机号就建空号」的担忧成立，但市面主流（运营商一键登录、阿里云融合认证、Logto）通行做法是「**验证手机号成功 = 该号码的真实持有人**，未注册则自动建号并登录」。**推荐默认开启「手机号验证通过即登录/自动注册」**（受 `RegisterEnabled && MobileRegisterEnabled` 约束），理由：① 用户已经用短信证明了该号码归他控制，不存在「替别人注册」；② 输错号码只会登进一个属于自己的新空号，切回原号登录即可，无安全后果；③ 少一步跳转转化率显著更高。若开启注册赠送额度（`QuotaForNewUser`），靠 §6 防刷与 §7 同设备/同支付账户限领防薅，而不是靠「手动点注册」防薅（多一步挡不住脚本） |
| 「微信未命中 → 直接建无手机号新号 → 登录后引导绑手机」 | **不采纳**，与「以手机号为主」目标冲突。改为「微信首次登录 → 绑定手机号（或显式选择创建纯微信账号，默认关闭）」，见 §5.3 |
| 「微信新用户强制绑手机号，unionid 未绑定时手机号已存在 → 走合并」 | 旧稿 §8.1 与 §13.4 自相矛盾（§8.1 表格写「不自动合并」，§13.4 又写「走合并而不是新建」）。本方案统一为：**不做双 user 数据合并**；微信未绑定时去验证手机号 → 手机号无账号则建号并绑定微信 → 手机号已有账号则提示「将登录到手机号 `138****8000` 对应的账号」，经用户确认后**把当前微信 identity 追加绑定到该账号上并登录该账号**（复用 `setupLogin` + 2FA 检查），原手机号账号的余额/Key/订阅原封不动，微信侧不产生第二个 user |

---

## 4. 目标账号体系与身份模型

### 4.1 概念分层（第一性原理：把「人」「凭证」「会话」分开）

- **账号（Account）**：`users` 表一行，承载 `id`、`quota`、`group`、`role`、`status`、订阅、API Token。一个自然人尽量只有一个 `users.id`。
- **身份标识 / 外部身份（Identity）**：证明「你是这个账号」的外部凭据锚点。分两类：
  1. **主身份（可独立登录 & 可跨 provider 归并）**：手机号（E.164，如 `+8613800138000`）。一个账号**最多绑定 1 个当前有效手机号**（避免多手机号同时可找回导致的安全面扩大；历史旧号进解绑历史表，不保留登录权）。
  2. **附属身份（仅登录快捷方式，不可作为账号唯一锚点）**：微信 `wechat_open`（网站应用 openid + unionid）、`wechat_mp`（公众号 openid + unionid）、`wechat_mini`（小程序 openid + unionid）、旧 `wechat_legacy`（现有 `wechat_id`）。
     - **查询优先级**：先按 `(provider, app_id, openid)` 精确查；未命中且存在 `unionid` 时，按 `unionid` 查该开放平台下**已绑定到具体 user 且状态正常**的记录做「同主体跨端识别」，但注意：**跨端自动匹配只能用于「该 unionid 已明确属于某 user」的情况，不能因为 unionid 相同就把两个不同 user 合并**。由于绑定关系建在 `user_id` 上，查询方式统一为 `identities` 表先命中 `(provider, app_id, subject)` → 拿 `user_id`；若只命中 `unionid`（例如首次在公众号登录，之前在网站应用绑过），且该 `unionid` 在库中**只对应唯一一个 `user_id`** 且该 user 状态正常，可直接识别为该 user 并补写当前端的 `openid` 行（这是 Authing/微信生态的标准 unionid 归并，安全前提是 unionid 由微信服务端下发且只认同一开放平台主体）。
- **会话（Session）**：完全复用现有 `user_sessions` + `AuthVersion` + Refresh Cookie 机制。

### 4.2 数据表设计（3 张新表 + 复用 `auth_flows`，不新增 `users` 列）

全部放在自有文件 `model/user_auth_identity.go`，用 `TableName()` 指定表名。字段使用 `gorm` tag 明确类型与索引，**三库（SQLite / MySQL / PG）通用**，索引名显式指定（避免 MySQL 64 字符索引名超长或 GORM 默认命名歧义）。

#### 表 1：`user_auth_identities`（外部身份绑定表）

```go
type UserAuthIdentity struct {
    Id             int64          `gorm:"primaryKey;autoIncrement"`
    UserId         int            `gorm:"not null;index:idx_uai_user"`
    Provider       string         `gorm:"type:varchar(32);not null;uniqueIndex:uk_uai_provider_app_sub,priority:1"` // mobile | wechat_open | wechat_mp | wechat_mini | wechat_legacy
    AppId          string         `gorm:"type:varchar(64);not null;default:'';uniqueIndex:uk_uai_provider_app_sub,priority:2"` // 手机号固定 ''；微信为对应 AppID（防不同 appid 下 openid 碰撞，遵循 v5.0.0-6.8.1 命名空间隔离）
    Subject        string         `gorm:"type:varchar(191);not null;uniqueIndex:uk_uai_provider_app_sub,priority:3"` // 手机号 E.164（COLLATE 二进制！见下）或 openid；wechat_legacy 为原 wechat_id
    UnionId        string         `gorm:"type:varchar(64);not null;default:'';index:idx_uai_union"` // 微信 unionid（可空字符串，非 NULL，避免 MySQL 唯一/查询歧义）
    UnionNamespace string         `gorm:"type:varchar(64);not null;default:'';index:idx_uai_union_ns"` // 开放平台主体命名空间（如 open_platform 账号标识或主网站应用 AppID），防跨开放平台主体 unionid 串号
    VerifiedAt     int64          `gorm:"not null;default:0"`    // 最近一次完成该身份验证的时间（unix 秒）
    CreatedAt      int64          `gorm:"autoCreateTime"`
    UpdatedAt      int64          `gorm:"autoUpdateTime"`
    UnboundAt      int64          `gorm:"not null;default:0;index:idx_uai_unbound"` // 0=生效中；>0=已解绑/换绑历史
}
```

**关键约束与细节（对抗审查重点）**：

1. **「生效中唯一」怎么保证三库一致？**
   - 直接给 `(provider, app_id, subject)` 建普通唯一索引会导致解绑后旧 `subject` 行占位、无法重新绑定或二次放号后新用户无法注册。
   - 方案：加一列 `ActiveKey string`（`type:varchar(64)`）：生效中写入固定值 `"active"`，解绑时写成 `"retired:" + strconv.FormatInt(id, 36)`（每行唯一且非 `"active"`）。
   - 唯一索引建在 `(provider, app_id, subject, active_key)` 四列上（长度：`32 + 64 + 191 + 32` 字符，若 MySQL 用 `utf8mb4` 则 `319 * 4 = 1276` 字节，接近 InnoDB 3072 字节上限内很安全；**建议显式指定 `ActiveKey` 为 `varchar(16)`**——生效为 `"active"`（6 字节），退役为 `"r" + base36(id)` 最多约 14 字符——并把 `Subject` 定为 `varchar(128)`（openid 最长 28 字符，E.164 最长 16 字符，128 绰绰有余），总索引字节数 `(32+64+128+16)*4 = 960` 字节，完全安全）。
   - 同时加 CHECK 约束（应用层强制 + GORM tag）：`Subject` 不能为空字符串（空字符串唯一索引会冲突）；手机号 provider 下 `AppId` 必须为 `''`。
2. **字符集排序规则陷阱（与项目 `tokens.group` 踩坑同源）**：MySQL 默认 `utf8mb4_general_ci` / `0900_ai_ci` 是**大小写不敏感**的！微信 `openid`/`unionid` **区分大小写**（含 `-`、`_` 和大小写字母）。如果 collation 不敏感，两个仅大小写不同的 openid 会被唯一索引判为重复、或被查询串号！
   - 处理：GORM tag 在 MySQL 下显式指定列 collation 为 **`utf8mb4_bin`**（或用 `type:varchar(128) collate:utf8mb4_bin`；更稳妥写法：应用层建表后执行幂等的 dialect-specific `ALTER`/迁移保证 MySQL 列 collation 为 `utf8mb4_bin`，PG 的 varchar 默认就是 case-sensitive，SQLite 默认 BINARY）。方案评审时将「MySQL 列 collation 必须大小写敏感」列入迁移验收用例。
3. **一个账号最多一个生效手机号**：应用层在事务内锁 `users` 行（`lockForUpdate`）后查询 `provider='mobile' AND user_id=? AND active_key='active'`，存在则报错（换绑走专门的 rebind 事务把旧行置 `UnboundAt`/`ActiveKey` 再插新行）。不依赖部分唯一索引（MySQL 不支持 partial index，这样写三库完全统一）。
4. **手机号敏感信息保护**：
   - `Subject` 存 E.164 明文（如 `+8613800138000`）用于精确等值查询，**不对列表/日志接口暴露完整值**，序列化 `json:"-"`（`Subject` 和 `UnionId` 都打 `json:"-"` 或仅内部使用，对外 DTO 单独定义 `MaskedPhone: "138****8000"`、`Provider: "mobile"`）。
   - 需要后台支持按手机号查用户时，管理员接口单独提供受权限与审计保护的查询（不回显完整号给非授权角色，Root 审计可见）。

#### 表 2：`user_phone_history`（手机号换绑/解绑审计与二次放号保护，可选但强烈建议）

也可以直接复用 `user_auth_identities` 里 `active_key != 'active'` 的历史行 + `AuditLog` 表，**不单独建第二张表**，减少迁移面。历史查询条件：`user_id = ? AND provider = 'mobile' ORDER BY id DESC`。审计事件额外写 `user.binding_bind` / `user.binding_unbind` / `user.binding_rebind` 到现有审计表（复用 `recordUserSecurityAudit`）。

#### 表 3：`sms_send_records`（短信发送与成本控制账本，自有表）

为什么限流已有 Redis 还要落 SQL 表？**因为 Redis 重启/清库后日限额和成本熔断就失忆了，而短信是真金白银**。本表只记元数据，**绝不记验证码明文或可逆密文**：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `Id` | bigint PK | |
| `PhoneHash` | `char(64)` | `HMAC-SHA256(sms_audit_key, E.164手机号)`，用于按号统计日/月发送量而不额外存一份明文手机号（或保留明文仅限运维排障，权衡后推荐只存 hash + 掩码串 `phone_masked`） |
| `PhoneMasked` | `varchar(24)` | 如 `138****8000`（前三后四，号段中间打码） |
| `Scene` | `varchar(24)` | `login` / `bind` / `rebind_old` / `rebind_new` / `step_up` / `password_reset` |
| `Provider` | `varchar(24)` | `aliyun_pnvs` / `aliyun_dysms` / `tencent_sms` / `mock` |
| `RequestId` | `varchar(64)` | 云厂商返回的 `RequestId` / `MessageId`（`out_id` 可传内部 flow ID 便于对账，**不要传手机号**） |
| `ClientIPHash` | `char(64)` | `HMAC(ip)` 用于审计聚类（不存明文 IP 进业务表，登录日志已有 IP 按 `RecordsIP` 三态处理） |
| `Status` | `varchar(24)` | `accepted`（云厂商受理，已计费口径）/ `failed`（明确失败未计费） |
| `CostMicros` | bigint | 估算单次成本（微元），便于后台看当日累计消耗 |
| `CreatedAt` | bigint | 建 `idx_sms_created`（`created_at`）索引，供「全局日发送量熔断」和 30 天清理任务使用 |

表 3 的行清理：复用现有后台定时任务框架（或直接由维护 leader / cron 每天清理 30 天前记录），**不占用生产 `system_tasks` 的 Coding 维护租约逻辑**。

#### 复用 `auth_flows` 承载验证码与挑战状态（不改 `auth_flows` 表结构！）

`model/auth_flow.go` 的 `Purpose` 是 `type:varchar(32)` 普通字符串列，新增字符串值**不需要改表结构**；但 `AuthFlowPurpose*` 常量集中在 `model/auth_flow.go` 的 const 块里，我们**不去改那个 const 块**，而是在自有 `model/phone_auth_flow.go` 里定义：

```go
const (
    PhoneFlowPurposeLoginOTP   = "phone_login_otp"   // 登录/注册通用验证码（≤32字符）
    PhoneFlowPurposeBindOTP    = "phone_bind_otp"    // 已登录绑定/换绑（区分 scene）
    PhoneFlowPurposeStepUpOTP  = "phone_step_up_otp" // step-up 短信验证
    PhoneFlowPurposeWeChatAuth = "wechat_qr_flow"     // 微信扫码会话
    PhoneFlowPurposeWeChatLink = "wechat_next_ticket" // 微信授权后待绑手机凭证
)
```
（最长 `"wechat_next_ticket"` = 19 字符，远低于 `varchar(32)` 上限。）

**为什么不存 Redis 而是存 DB `auth_flows`？**
- 验证码是**安全凭证**，不是缓存。存 DB 行锁 + `ConsumedAt` CAS 天然支持跨实例强一致、天然做到「错 5 次后即使输对也作废」且失败计数与消费原子提交（`email_binding.go` 已经趟平了三库锁与 SQLite no-op write 的坑）。
- Redis 在这里只承担**高频、允许最终一致的计数器职责**：60s 重发冷却、单号/单 IP 小时与日发送配额、全局日熔断计数、人机校验风控分桶。Redis 挂了怎么办？**fail-closed（发码接口返回 503 或降级到 DB 计数兜底）**——考虑到生产已强制 `MEMORY_CACHE_ENABLED=true` 且 Redis 承担 Coding Gate，建议生产把「手机登录发码」配置为 **Redis 不可用时 fail-closed 并告警**（避免多实例各自计数把短信预算放大 N 倍），同时保留密码/Passkey/GitHub 登录不受影响。
- 哈希算法：与 `email_binding.go` 一致使用 `common.HashAccountPassword(code)`（argon2id）+ `common.ValidatePasswordAndHash(code, hash)` 校验，天然带随机盐、抗彩虹表、自带时序安全比较，满足 ASVS `v5.0.0-6.5.2`（低熵秘密必须用带随机盐的抗暴力哈希存储）。**注意**：argon2id 单次约几十毫秒 CPU，5 次失败限制 + IP/设备限流在验码接口同样开启，避免攻击者用大量假码打 CPU 耗尽（argon2id DoS）——所以**校验接口必须先过「flow 有效 + 剩余次数 > 0 + IP 频率限制」再跑 argon2id 比对**。

---

## 5. 核心流程设计

### 5.1 手机号验证码登录 / 自动注册（主路径，默认可一键开通）

```
[前端：手机号 + 国家码(默认+86) + 协议勾选] 
  │ 1. 点击「获取验证码」
  │    先无感执行 Turnstile（action='sms_send'，若 Turnstile 被判风险返回非交互 challenge 或图形验证码兜底）
  ▼
POST /api/auth/phone/code
  Body: { "phone": "+8613800138000", "scene": "login", "turnstile_token": "...", "aff": "可选邀请码" }
  │ 服务端顺序（严格按序，省钱优先）：
  │ ① 参数与格式校验：libphonenumber 解析（见 §8.3），转 E.164；非支持国家码按开关拒绝；拒绝虚拟运营商高危号段可选配置
  │ ② 轻量 IP 预检（不花钱的拒绝最先做）：单 IP 分钟级频率（防脚本每秒扫号）
  │ ③ 人机校验：强制校验 Turnstile token（success + action + hostname），未通过直接 400，不调短信商
  │ ④ 原子多维限流（单个 Redis Lua 脚本一次完成判定+计数，避免 check-then-incr 并发超发）：
  │     - 单号冷却：60s（返回 retry_after，且冷却内不重复发短信——注意 §5.2 重发码策略）
  │     - 单号配额：5 条/小时、10 条/24h
  │     - 单 IP 配额：10 条/小时、30 条/24h（比旧稿 20/h、100/天 收紧，防机房代理池；正常办公 NAT 可由管理员调）
  │     - 全站熔断：默认 2000 条/24h 或「当日短信预算上限 ¥200」（以先到者为准，可在后台调）
  │     - 设备指纹/cdata 限流（可选）：Turnstile cdata 绑定匿名设备 cookie hash
  │ ⑤ 查库生成 flow：AuthFlow{ Purpose: phone_login_otp, Provider: "mobile", Intent: scene(login), Payload: 加密/摘要元数据, ExpiresAt: now+5min }
  │     - 若 5 分钟内已有未消费且未锁定 flow：重发策略（见 §5.2），生成新码并覆盖 payload 里的 code_hash（旧码立即失效！），failed_attempts 保留不清零、expires_at 保持首次生成时间不顺延（或最多顺延一次），防止无限续命爆破。
  │ ⑥ 调用短信 Provider 发送（超时 8s，连接池复用，禁止 http.DefaultClient 每次新建）
  │     - 发送明确失败（非超时未知态）→ 删除该 flow 并回滚冷却 key（Lua 释放 cooldown，但保留小时配额或返还配额视厂商「失败不计费」语义；推荐失败不计费的明确错误码才返还配额）
  │     - 超时/网络未知态 → 保留 cooldown 防重发轰炸，提示「如未收到请 60 秒后重试」
  │ ⑦ 落 sms_send_records（status=accepted，写 RequestId），写安全审计计数（不记明文号码与验证码）
  ▼
返回统一响应（防枚举！）：{ success: true, data: { flow_token, expires_at, cooldown: 60, resend_at } }
  │ 无论该手机号是否已注册，响应结构、文案、状态码完全一致（v5.0.0-6.3.8）
  │ 前端显示倒计时与「未注册手机号验证通过后将自动创建账号」固定提示（固定文案不构成枚举泄露）
  ▼
[用户输入 6 位码 + 勾选用户协议/隐私政策（未勾选前端禁用提交，后端校验 agreed=true）]
  │
  ▼
POST /api/auth/phone/verify
  Body: { "flow_token": "...", "code": "123456", "agreed": true, "aff": "..." }
  │ 服务端：
  │ ① 必须 agreed == true，否则拒绝（合规：不能默认勾选，不能替用户同意）
  │ ② 行锁打开 flow（purpose=phone_login_otp, consumed_at IS NULL, expires_at > now）：
  │     - 不存在/过期/已消费 → 统一错误「验证码错误或已过期」（HTTP 400，code=SMS_CODE_INVALID）
  │     - failed_attempts >= 5 → 标记 consumed_at，返回「错误次数过多，请重新获取」
  │     - argon2id 校验失败 → failed_attempts++ 并【提交事务】，返回统一错误（照抄 email_binding.go 的 verificationError 模式）
  │     - 校验成功 → 在同一事务内完成下面第 ③ 步
  │ ③ 锁序（全局固定顺序，严禁死锁）：
  │     先锁手机号所有权：MySQL 下对 uk 索引对应行 SELECT ... FOR UPDATE（记录存在时直接锁行；不存在时用 PG advisory lock on hashtext('mobile:'+e164) / MySQL GET_LOCK 短临界区 或 依赖唯一索引冲突重试），禁止锁顺序交叉。
  │     推荐统一模式（最稳、跨三库无歧义）：
  │       - 查 (provider='mobile', app_id='', subject=e164, active_key='active') 的 identity：
  │         a) 已存在 → 锁 user 行（lockForUpdate），检查 user.Status == enabled、user.DeletedAt 为空；将 flow.consumed_at=now 同事务提交；提交后走 setupLogin(user)（若 user 开了 2FA/Passkey，setupLogin 自动要求二验，短信绝不绕过 MFA！）。
  │         b) 不存在 → 检查 common.RegisterEnabled && MobileRegisterEnabled（若不满足，返回「该手机号尚未绑定账号，且当前未开放注册」——注意：此提示仅在「短信验证已经通过」之后返回，因此不构成对未验证者的号码枚举泄露，已验证者本就有权知道自己的号是否注册！）
  │            → 生成唯一 username：优先随机安全串 `"u_" + base32(6字节随机)`（如 `u_k7f3m9q2`，撞库概率忽略，且比手机号好——**username 绝不能包含完整手机号**，否则 `users.username` 在多处日志/榜单/后台明文泄露手机号！）→ 事务内 `user.InsertWithTx(tx, inviterId)`（自带密码空、邮箱空检查、QuotaForNewUser、默认 Setting）+ 插入 `user_auth_identities` → 同事务写「注册奖励发放去重标记」（见 §7.4 防刷）→ 提交后调用 `user.FinalizeOAuthUserCreation(inviterId)`（注意：它内部会初始化侧边栏、写系统日志、发放邀请奖励 `QuotaForInvitee`/`QuotaForInviter`——**复用它能保证邀请奖励口径与现有 OAuth 完全一致**，但邀请奖励需按 §7.4 加防刷门控）→ `setupLogin(&user, nil, c)`。
  │ ④ 记录登录审计：`c.Set("login_method", "phone_sms")`，让 `recordLoginAudit` / `loginMethodFromContext` 记录为 `phone_sms` 而不是 `unknown`！
  ▼
响应与现有密码登录 100% 一致：直接登录成功包（access_token/session/user + HttpOnly refresh cookie）或 2FA challenge（require_verification=true, flow_token...）→ 前端复用 `handleLoginResult` 零改动接入！
```

#### 为什么「验证通过后」才区分「登录老号 / 注册新号 / 未开放注册」不违反防枚举？
- ASVS `v5.0.0-6.3.8` 要求的是**未通过认证的挑战响应不能泄露账号是否存在**。
- 发码接口：响应完全统一（且对「格式合法但未注册/已封禁」号码一视同仁地走限流与发码逻辑；**已封禁用户手机号发码也不单独报错**，发码照发或同样返回成功但 verify 时拒绝，避免发码接口变成「封号状态查询器」。具体建议：封禁号正常限流，可以不发短信直接返回统一成功——既防枚举又省短信费，推荐这种「静默吞掉」策略）。
- 验码接口：**只有出示了正确 6 位验证码的人**，才证明了他持有这张 SIM 卡，此时告知他「这个号已注册，为你登录」或「这个号未注册，正在为你创建」不存在隐私泄露。这一原则写进代码注释，防止后续有人把 `verify` 改成统一报错导致体验崩坏。

#### §5.2 重发验证码策略（细节决定安全）
- 6 位数字 = 10^6 空间（熵 ~19.93 bits，满足 `v5.0.0-6.5.4` ≥20 bits 临界，建议直接生成 **`crypto/rand` 6 位纯数字 `000000–999999`** 并用拒绝采样消除模偏差，不要用 UUID 截断！`common.GenerateVerificationCode` 用的是 `uuid` 去横线截断——**那是 hex 字符（0-9a-f），传给短信模板若要求纯数字会被拒或混乱，必须自己用 `crypto/rand` 生成 6 位纯数字**）。
  - 精确熵值：6 位纯数字 log2(1,000,000) = 19.93 bits，ASVS 原文括号里明确写 "(typically 4 random alphanumeric characters or 6 random digits is sufficient)"，即官方明确认可 6 位数字 OTP 配合防爆破限流使用。
- TTL = **5 分钟（300s）**（≤ `v5.0.0-6.5.5` 的 10 分钟上限，业界标准 5 min）。
- 60 秒内重发：直接返回 `retry_after`（429 或 200 + cooldown，前端倒计时禁用按钮），不重发短信。
- 60 秒后重发：**作废旧码（覆盖 code_hash），重置本次有效验证窗口但累计失败次数在同一「手机号+场景+1小时窗口」内不清零**（例如同一号码 1 小时内最多允许累计输错 15 次，超过锁该号码验证码登录 1 小时，防「反复发新码重置 5 次机会」攻击——这是旧稿「错 5 次即焚」的绕过漏洞，必须补上！）。

### 5.3 微信登录流程（辅路径，PC 扫码 + 微信内 H5）

#### 形态选型矩阵（按实际资质与场景）

| 场景 | 推荐方案 | 资质要求 | 能拿 unionid | 备注 |
| --- | --- | --- | --- | --- |
| **PC 网页** | 微信开放平台「网站应用」`qrconnect`（推荐 `wxLogin.js` 内嵌二维码，`self_redirect: true`，或用后端 302 跳转整页授权） | 企业主体开发者资质认证（300 元/年）+ 网站应用审核通过（1–7 工作日）+ ICP 备案域名 + 配置授权回调域 | ✅ 有（完成 `userinfo` 授权时返回） | 微信 3.9.11+ Win / 4.0.0+ Mac 支持「快速登录」（免扫码，桌面微信确认）；Chrome 142+ 内嵌 iframe 需 `allow="local-network-access"`（用官方 `wxLogin.js` 新版或显式加属性），建议优先整页 302 跳转最稳，或内嵌 iframe + 轮询 |
| **手机微信内打开 H5** | 认证服务号网页授权 `snsapi_base`（静默拿 openid，无弹窗）或 `snsapi_userinfo` | 认证服务号（300 元/年）+ 绑定到同一微信开放平台账号 | ✅ 有（前提：公众号已绑定到同一开放平台账号且用户已关注或接口返回 unionid——注意 `snsapi_base` 只有在用户**已关注**该公众号时才稳定返回 unionid！未关注时 `snsapi_base` 可能只返回 openid！因此若依赖 unionid 归并，微信内首次未命中 openid 时仍需手机号验证，不能强依赖 unionid） | 移动端在微信里无法扫自己的屏幕码，**微信内默认主界面就应该是「手机号登录」，微信一键授权作为顶部/底部快捷入口** |
| 公众号扫码回复码（现有 `WeChatAuth`） | 保留现状放「其他登录方式」折叠区 | 无额外要求 | ❌ | 不作为主推；它的 `wechat_id` 通过幂等回填进 identities 后仍可正常登录 |
| 小程序 / 未来 App | `wx.login` + `getPhoneNumber`（小程序一键授权手机号） | 已认证小程序 + 开放平台绑定 | ✅ | 当前 Web 项目非目标，但 identities 表已预留 `wechat_mini` 和手机号字段，未来直接加 endpoint 即可 |

#### PC 微信扫码安全时序（解决 F3 Login CSRF 与跨设备问题）

```
1. 前端进入「微信登录」Tab：
   POST /api/auth/wechat/qr/start   （带 SessionCookieOriginGuard + DisableCache + 独立 RateLimit）
   → 服务端生成两个 32 字节随机数：flowToken（公开给前端）和 browserSecret（写 Cookie）
   → 写 auth_flows: Purpose="wechat_qr_flow", Provider="wechat_open", Intent="login",
      Payload = { "browser_hash": HMAC(browserSecret), "origin_host": c.Request.Host, "redirect": sanitizeRedirect(req.Redirect), "state": "internal_wechat_state" }
      （TTL 5 分钟；注意内部 state 直接用随机串或与 flowToken 分离的独立随机串，存 HMAC 或精确匹配）
   → 响应 Set-Cookie: new_api_wx_flow=<browserSecret>; Path=/api/auth/wechat; HttpOnly; Secure(prod); SameSite=Lax; Max-Age=300
   → 返回 { flow_token, authorize_url, expires_in: 300 }
     其中 authorize_url = https://open.weixin.qq.com/connect/qrconnect?appid=...&redirect_uri=<urlencoded固定回调地址>&response_type=code&scope=snsapi_login&state=<内部state>#wechat_redirect
     （redirect_uri 只由服务端固定配置生成，绝不接受前端传入任意域名；callback 域名为后台配置的 ServerAddress / APIDUO_CODING_PUBLIC_ORIGIN，遵循 oauth/redirect_origin.go 防 Host 头污染原则）

2. 用户扫码并在手机微信点确认 → 微信 302 到：
   GET /api/auth/wechat/callback?code=...&state=...
   （注意：这是浏览器顶级导航，SameSite=Lax 的 new_api_wx_flow 会随请求带上）
   → 服务端按 (purpose=wechat_qr_flow, provider) 查未消费 flow（先查 state 匹配且未过期，state 字段放 Payload，索引查询后应用层筛选或 Provider 字段存 state 前 32 字符？——直接把微信回调 state 存进 AuthFlow.TokenHash 或单独列不可改表，最简单：AuthFlow.Purpose="wechat_qr_flow" 查询未过期记录不可全表扫！→ 解决：把 state 放进 AuthFlow.Provider 字段（varchar(64)，够放 43 字符 base64url state！）或把内部 state 直接设为 flowToken（43 字符，同时放 Cookie 的是 browserSecret）！
     【最优做法】：state 就用 flowToken（本身已是 256-bit 高熵随机串），查询时直接利用现有 token_hash 索引 O(1) 定位 AuthFlow（token_hash = HMAC(flowToken), purpose="wechat_qr_flow"）！然后比对 Cookie 里的 browserSecret 与 Payload.browser_hash！完全不需要新增列、不需要扫表！
   → 校验 flow 未过期、未消费，且 Cookie browserSecret 匹配（若不匹配 → 直接返回 403 HTML 错误页「登录会话不匹配，请在原浏览器重新发起登录」，不消费 flow，防攻击者用受害者链接烧掉攻击者自己的 flow）
   → 服务端用 code + AppID + AppSecret 请求 https://api.weixin.qq.com/sns/oauth2/access_token（超时 5s，校验 errcode；access_token 与 refresh_token 【绝不入库、绝不记日志】，只用来调一次 https://api.weixin.qq.com/sns/userinfo 拿 openid / unionid / nickname，用完即弃）
   → 将 { openid, unionid, nickname_sanitized, authorized_at } 写入 AuthFlow.Payload（加 `code_used=true` 或标记 `wechat_authorized`），保留 flow 未消费状态给 complete 步骤（因为 AuthFlow 消费是一次性的，若这里直接 ConsumeAuthFlow 那 complete 就没东西消费了——所以这里只做「校验 + 更新 Payload 写入 verified_wechat_identity」，并设置 `auth_write_deadline`；真正的消费在 complete 里做 CAS）
   → 302 跳转到前端页面（不带 code、不带 token、不带 openid！）：
     `https://<前端域>/sign-in/wechat/callback?flow=<flowToken>`  （Referrer-Policy: no-referrer，防止 flow 经 Referer 外泄给第三方图片/CDN）

3. 前端 `/sign-in/wechat/callback` 页面加载：
   → 立即用 history.replaceState 抹掉地址栏里的 ?flow=...（防浏览器历史残留与截图泄露）
   → 调用 POST /api/auth/wechat/complete  Body: { "flow_token": flowToken }（浏览器自动带 new_api_wx_flow Cookie；走 SessionCookieOriginGuard）
   → 服务端在单个事务内：
     - 校验 Cookie browserSecret 匹配 Payload.browser_hash
     - ConsumeAuthFlow(flowToken, {Purpose: wechat_qr_flow, ...}) 原子消费（失败即 403/400）
     - 查 user_auth_identities（provider='wechat_open', app_id=配置的AppID, subject=openid, active_key='active'）：
       a) 命中 → 取 user_id，检查 user.Status==enabled，事务提交后 setupLogin(user)（若有 TOTP/Passkey 照常要求二验），登录审计 method="wechat_open"
       b) 未命中但 unionid != "" → 查 union_id=unionid 且 union_namespace=当前开放平台命名空间 的生效记录：若全部指向同一个 user_id → 事务内补插当前 (wechat_open, app_id, openid) 行绑定到该 user → 同样走 setupLogin(user)
       c) 未命中（新微信）：
          - 检查注册开关：若 `!common.RegisterEnabled || !WeChatRegisterEnabled`（默认策略：未绑定微信不允许直接建无手机号账号）→ 直接返回「该微信尚未绑定手机号，请先使用手机号登录后在账号安全中绑定微信」+ 前端提供「输入手机号验证并自动绑定该微信」入口（用 next_ticket）
          - 若开启「微信新用户引导绑手机号」（推荐默认开）→ 创建 `PhoneFlowPurposeWeChatLink` flow（TTL 10 分钟，payload 存 `{provider, app_id, subject, union_id, union_namespace}`，**不含 Cookie secret**，而是绑定 `next_ticket` 本身作为一次性凭证），返回：
            `{ success: true, data: { next_step: "bind_phone", next_ticket: "...", expires_in: 600, suggested_display_name: "微信用户" } }`
            前端跳转到「微信绑定手机号」页：用户输入手机号 → 收短信验证码（scene='wechat_bind'，复用 §5.1 发码限流）→ 提交 `POST /api/auth/wechat/complete-phone { next_ticket, flow_token(短信), code, agreed: true }`
            → 后端在同一事务内原子消费短信 flow + 消费 next_ticket flow，然后按以下三分支处理：
              - 手机号无账号：`RegisterEnabled && MobileRegisterEnabled` 允许时，建 user + 写手机号 identity + 写微信 identity（一次事务全部落库，绝不出现「有微信没手机号」或「有手机号没微信」的半成品账号），提交后 setupLogin（新用户无 2FA 直接进）
              - 手机号已有账号 A：检查 A 是否已绑定其他微信（同 provider 已有 identity）→ 若是，提示「该手机号账号已绑定其他微信，请先在账号安全中解绑」（不静默覆盖别人的微信绑定！）；若未绑定微信，**返回需要确认的证明或直接在「本人刚刚用短信证明了手机号 + 刚刚用微信授权证明了微信」双因素当场齐备的前提下，把微信 identity 绑定到 A 上并调用 setupLogin(A)（若 A 有 2FA/Passkey，setupLogin 会拦住要二验，安全！）**
                - 对抗审查：「攻击者拿到了受害者的手机号短信，能把攻击者自己的微信绑到受害者账号上吗？」→ 这个场景下攻击者已经能直接用手机号短信登录受害者账号了（除非受害者开了 2FA，而绑上攻击者微信后攻击者依然过不了受害者的 2FA，因为 setupLogin 会触发 2FA）。**但是**：绑定微信这个动作本身在已有账号上属于「新增持久登录凭证」，如果受害者没开 2FA，攻击者有了受害者手机短信就能登进去——所以核心防线是**手机号本身不能被轻易攻破（防刷、防二次放号、高敏操作 step-up）**，微信绑定本身不比「直接短信登录」授予更多权限。
                - 再加一道防呆确认：前端展示「手机号 `138****8000` 已有账号，继续将把当前微信绑定到该账号并登录」，用户点确认后才执行绑定，避免误操作。
              - 手机号已属于账号 A 且用户其实是在「已登录状态 B」下扫码绑定：见 §5.4 绑定流程（绑定流程绝不走这个匿名入口，走独立的已认证绑定接口）。

4. 二维码超时/取消/关页面：
   - 前端在 `/sign-in` 的微信面板里用 `POST /api/auth/wechat/qr/poll`（带 Cookie，1.5s~2s 间隔，带指数退避上限 3s，页面 `document.hidden` 时暂停轮询）查询状态：
     `pending`（待扫码）/ `scanned_or_authorized`（已授权待跳转，或直接让前端跳到 callback 页）/ `expired`（提示刷新二维码）
   - 如果采用「整页跳转 302 授权」模式，PC 端直接走完整页跳转更简单、少维护一套轮询状态机；**首版建议用整页 302 跳转（与现有 GitHub 登录交互一致，前端只需加一个按钮！），二期再上内嵌二维码面板提升体验**。这是一个能省 2 天工作量且更稳的取舍。
```

> **首版强烈建议用「整页跳转 302 + 回调后前端 complete」而非自绘二维码轮询**：因为整页跳转下用户就在同一个浏览器里，Cookie 的 `Lax` 与流程闭环天然成立，不用处理「二维码页面轮询拿到凭证 vs 回调页跳转」的状态竞争，也天然避开了 Chrome 142 本地网络访问权限弹窗和 iframe 跨域 `postMessage` 的坑。体验与 GitHub/Discord 登录完全一致。

### 5.4 绑定、换绑、解绑（账号安全页）

**统一前提**：
- 必须 `middleware.UserAuth()` + `GetSessionAuthIdentity(c)`（**只接受浏览器登录会话，拒绝 PAT / legacy access_token**；在 handler 第一行校验 `c.GetBool("access_token_legacy")` 为 false 且 `GetSessionAuthIdentity` 为 true，双保险，不依赖 `accessTokenRouteRules` 对 legacy token 的豁免）。
- 必须持有有效 step-up proof（`Scope = VerificationScopeAccountBind` 或 `VerificationScopeAccountUnbind`，`Context` 绑定具体目标）。
  - 注意现有 `AccountBindingContext` 只有 `{provider, email, code}` 字段，且 `BindVerificationOperation` 对 `AccountBind` 严格检查字段个数（`len(fields)`，对自定义 OAuth 要求 `len(fields)==1` 只有 `provider`！见 `security_verification.go:211`）！
  - **这是一个现成的坑**：`BindVerificationOperation` 的 `VerificationScopeAccountBind` 分支里：
    - `"email"` 要求 `len(fields)==2`（provider, email）；
    - `"wechat"` 要求 `len(fields)==2`（provider, code）；
    - 其它 provider（走 default）要求 `len(fields)==1`（**只能有 `provider` 字段**，多传一个 `phone` 字段会直接报 `ErrVerificationContextInvalid`！）。
  - **处理**：扩展 `AccountBindingContext` 增加 `Phone string \`json:"phone,omitempty"\`` 字段，并在 `BindVerificationOperation` 的 `case "mobile":` 分支要求 `len(fields)==2 && context.Phone == 规范化E164`（对 `provider` 为 `"mobile"` 特判，与 `"email"` 模式完全对称；旧调用方不带 `phone` 字段时 JSON 反序列化后 `fields` map 的 key 数依然是 1，只要 default 分支保持 `case "mobile"` 单独判断 `len(fields)==2`，就不影响现有任何调用！）。
  - 解绑 `VerificationScopeAccountUnbind` 的 context 是 `{provider_id: int}`，要求 `provider_id > 0`。新身份在 `user_auth_identities` 表里的主键就是 `id`（>0），**但前端不能把 `user_identities.id` 与旧 `user_oauth_bindings.provider_id` 传混**——设计独立的绑定列表接口 `GET /api/auth/identities` 返回 `{identity_id, provider, masked_value, is_primary, bound_at}`，解绑手机号/新微信时证明 context 用一个专门的自有 proof 或直接复用 `AccountUnbind` 但在业务侧把 `provider_id` 映射为 `-identity_id`？不行，`AccountUnbind` 校验 `ProviderID <= 0` 报错！
  - **干净的解法**：`BindVerificationOperation` 在自有标记块里为 `AccountUnbind` 增加可选支持 `binding_key`？又会碰 `len(fields)==1`。
  - **最干净、零侵入上游校验逻辑的解法**：手机号/新微信的解绑不使用旧的 `UnbindUserOAuth` 入口，而是走我们自己的接口 `POST /api/auth/identities/unbind`，其 step-up proof 用 `Scope = VerificationScopeAccountUnbind` 配合……还是要过 `BindVerificationOperation`。
  - 重新看 `security_verification.go:216-221`：`case VerificationScopeAccountUnbind` 要求 `len(fields) != 1` 报错、`ProviderID <= 0` 报错。如果我们要解绑 `user_auth_identities` 里 `id = 123` 的行，传 `{"provider_id": 123}` 是完全合法的（只要 `id` 就是这张新表的主键 `Id`）！**只要「新表的身份解绑」传它在新表里的自增主键 `Id` 作为 `provider_id`，并在我们自己的解绑 handler 里只按 `id = ? AND user_id = ?` 查 `user_auth_identities`（绝不调用旧表的 `UnbindUserOAuth`）**，就完全合法、context 精确绑定到那一行、零改动 `AccountUnbind` 校验逻辑！（前端两个列表分开展示，或者接口里用 `kind: "legacy_oauth" | "identity"` 区分，永不混传。）手机号换绑本身就是 bind 操作，用 `AccountBind` + `{provider:"mobile", phone:e164}` 即可，不需要 unbind proof。

**各操作规则表**：

| 操作 | 接口路径（前缀 `/api/auth`） | 鉴权与前置证明 | 事务与并发保护 | 安全副作用 |
| --- | --- | --- | --- | --- |
| 查看我的登录方式 | `GET /api/auth/identities` | 登录会话（拒绝 PAT） | 聚合读旧列（password 非空、github/discord/oidc/linuxdo/telegram/wechat_id、passkey count、2fa status）+ 新表 `active_key='active'` 行 | 只返回掩码（`138****8000`）与 provider 名称，绝不返回 openid/完整手机号 |
| 绑定手机号（当前无手机号） | `POST /api/auth/phone/bind/start` → 发码(scene=`bind`)<br>`POST /api/auth/phone/bind` | 登录会话 + `RequireSecurityProof`（`AccountBind`，context `{provider:"mobile", phone:e164}`）+ 短信验证码 flow | 锁 user 行 + 手机号所有权锁；确认无他人占用且本人无手机号后插 `mobile` identity；消费 proof 由 `RequireSecurityProof` 完成（注意 `ConsumeOperationProof` 在业务前消费、业务失败不退回——与现有语义一致） | `IncrementUserAuthVersionWithTx` + 事务后 `PublishUserAuthCache` + `AdvanceCurrentSessionToUserVersion` 保当前会话 + 邮件/微信通知（若绑了邮箱发 `NotifyAccountSecurityChange`） |
| 换绑手机号 | `POST /api/auth/phone/rebind/start` → 分别发旧号码(scene=`rebind_old`)与新号码(scene=`rebind_new`)<br>`POST /api/auth/phone/rebind` | 登录会话 + step-up proof（优先强制 TOTP/Passkey；未开 TOTP/Passkey 时允许「当前密码」或「旧手机号短信」作为 step-up）+ **新手机号验证码必填**；旧手机号验证码：当 step-up 用了 TOTP/Passkey/密码时可选（因为旧号可能已停机收不到！强制旧号可收短信是客服工单头号来源——成熟产品都是「有强二验则免旧号短信，无强二验则必须旧号短信」） | 单事务：锁 user 行 → 旧 `mobile` identity 置 `active_key='r...', unbound_at=now` → 校验新手机号未被任何 `active` 行占用（唯一索引兜底）→ 插入新 `mobile` identity → `IncrementUserAuthVersionWithTx` | 旧手机号**立即失去登录能力**；保留历史行供审计；`AdvanceCurrentSessionToUserVersion` 保当前会话，踢掉其它全部设备；向旧邮箱（如有）发安全变更通知；记录安全审计 `user.phone_rebound` |
| 绑定微信（新 `wechat_open` 等） | `POST /api/oauth/state`（复用或自有 start）→ 微信授权回调带 Cookie secret 校验 → `POST /api/auth/wechat/bind/complete` | 登录会话（`GetSessionAuthIdentity`，bind flow 的 `UserId`/`SessionId` 必须等于当前会话）+ step-up proof（`AccountBind`，context `{provider:"wechat_open"}` 走 default 分支 `len(fields)==1` 完美兼容，**不需要改 `BindVerificationOperation`**！） | 回调后校验 proof `ValidateFlowAuthorization`（未消费，因为跨外部跳转不能提前消费——照抄 `controller/oauth.go:188-201` 的 `oauthFlowPayload.Authorization` 模式！它先把 `*AuthFlowAuthorization` 存在 flow payload 里，回调后先 `ValidateFlowAuthorization` 再在 `ConsumeAuthFlowWithAction` 里消费 action！但注意现有 `ConsumeOperationProof` 是一次性的，现有 `GenerateOAuthCode` 里 `RequireSecurityProof(c, ...)` 内部已经消费了 proof 并返回 `*AuthFlowAuthorization` 存进 flow——直接照抄这个模式，零坑！）<br>插入 `wechat_open` identity 前检查：(provider,app_id,subject) 未被他人绑定（唯一索引 `uk` 硬保证） | **默认不自动 `AuthVersion+1` 踢掉其它设备？**——绑定微信等于新增一个登录入口，安全上应当 `IncrementUserAuthVersionWithTx` + 保当前会话 + 通知邮箱（与密码变更同级，防「攻击者短暂拿到未锁屏电脑绑上自己的微信长期潜伏」——step-up 已拦一道，踢其他会话更稳）。解绑微信同理 `AuthVersion+1` + 保当前会话。 |
| 解绑手机号 / 解绑微信 | `POST /api/auth/identities/unbind` Body `{identity_id}` | 登录会话 + step-up proof（`AccountUnbind` context `{provider_id: identity_id}`） | **「最后一个可用登录方式」保护必须在同一事务内完成**：锁 user 行后统计当前仍然可用的登录方式——`Password != "" && PasswordLoginEnabled`、有效 Passkey（`PasskeySettings.Enabled`）且 count>0、有效其他 OAuth 列（对应 provider `IsEnabled()`）、生效中的其他 identity（手机号/微信，且其登录开关当前开启）——若去掉目标后一个都不剩，返回 `ErrLastLoginMethod` 拒绝解绑！ | `AuthVersion+1` + 保当前会话 + 邮件/站内安全通知 + 审计 |
| 旧 `users.wechat_id` 解绑/兼容 | 保留现有上游入口不动，或引导用户在现有页面解绑 | 现有逻辑 | **需要修补**：如果给旧 `UnbindUserOAuth` / 上游解绑逻辑判断「剩余登录方式」时，用户解绑了最后一个旧 OAuth 但还有绑定中的新手机号，会不会误报 `ErrLastLoginMethod`？ | **会！** 上游 `AccountLoginMethods` 不知道 `user_auth_identities` 表。所以凡涉及解绑旧 OAuth 时「最后一个登录方式」判断的函数，需要检查其调用点。若上游 `UnbindAccountOAuth`（`service/`）调用 `model.UnbindUserOAuthForSession`，则需在该函数里以 `APIDUO:phone-wechat-auth` 标记加一行查询 `CountActiveUserIdentitiesWithTx(tx, userId) > 0` 计入 `hasLogin`（同时尊重 `MobileLoginEnabled` / 微信开关）。同样管理员清除绑定 `AdminClearUserBinding` 也要同步。**这是必须列入改造清单的共享逻辑（预计 2 处标记块）。** |

### 5.5 找回密码与二次放号（手机号为主后必须重构的两块）

#### A. 找回密码（短信不绕过 MFA，ASVS `v5.0.0-6.4.3`）
- 现有邮箱找回密码（`controller/misc.go` `ResetPassword`）的问题：
  1. 用 `common.ConsumeCodeWithKey`（单机 map，F1 问题）；
  2. **重置后把新生成的 12 位明文密码直接放在 HTTP JSON `data` 里返回给请求者**（`c.JSON(... "data": password)`）——谁拿到重置链接谁就当场拿到可用明文密码并直接登录（即使开没开 2FA？重置密码后未自动登录，但攻击者拿到密码走密码登录即可，若用户开了 2FA 密码登录还会要 2FA——这点现有 `setupLogin` 保住了底线；但把密码放响应体依然违反 OWASP 最佳实践，理想是发邮件给用户自己设置的链接）。
- **新手机号找回密码设计**：
  1. `POST /api/auth/phone/password/reset/code`：scene=`password_reset`，走与登录完全相同的发码限流与 Turnstile，**响应永远统一成功**（不透露手机号是否注册）。
  2. `POST /api/auth/phone/password/reset/verify`：验证短信码（不在此步直接发新密码！），验证通过后把短信 flow 消费并换发一个 `reset_ticket`（`auth_flows` purpose=`phone_pwd_reset`，TTL 10 min，绑定 E.164 手机号 hash 与当时的 `auth_version`）。
  3. `POST /api/auth/phone/password/reset/confirm`：提交 `{reset_ticket, new_password}`（用户自己输入新密码，走 `common.ValidateNewAccountPassword` 密码强度策略，前端用现有密码加密传输或 HTTPS 直传按 `PasswordLoginEncryptionEnabled` 处理），**不调用 `setupLogin` 自动登录**（而是重置成功后跳登录页提示重新登录——防 CSRF 与防重置链接劫持自动登录；如果用户已开 TOTP/Passkey，检查其是否满足恢复策略）。
     - **若该账号已启用 TOTP 或 Passkey**：仅短信验证码**不允许直接重置密码/关闭 MFA**（`v5.0.0-6.4.3`）。处理：重置确认前要求再完成一次 TOTP/Passkey 验证，或者走「重置申请提交后，需通过原绑定邮箱确认链接 / 人工申诉，且在重置后保持 2FA 开启、24 小时内新密码不能用于高敏操作」。
     - **推荐简洁可落地的规则**：账号有 TOTP/Passkey 时，短信重置密码流程提示「您的账号已开启二次验证，请输入验证器代码完成重置」（复用 `VerifyTwoFactorCode` / Passkey assertion，放到重置确认一步），没有 2FA 的纯手机用户才允许凭短信验证码直接重置密码。
  4. 重置密码成功事务内：`IncrementUserAuthVersionWithTx` + 更新 password hash + `RevokeAllUserSessions(userId, "phone_password_reset")`（与现有 `ResetUserPasswordByEmail` 一致，踢全部会话）+ 邮件安全通知（若有邮箱）。

#### B. 二次放号（运营商回收号码重新售出）——手机号登录无法消除的固有风险
威胁：张三注销手机号 138xxxx，半年后运营商卖给李四。李四用短信验证码登录张三的旧 apiduo 账号 → 看到张三的余额、API Key、对话记录、甚至能用张三的 Key 消费。

**分层缓解（参考支付宝/银行 App 的「号码换人」处理，做适合网关场景的轻量版）**：
1. **高敏操作分级，不让「单短信」拿到全部资产**：
   - 登录后默认可做：日常浏览、查看模型广场、普通对话/ playground。
   - **查看/创建 API Key 明文、提取密钥、提现/转账、修改绑定手机/邮箱、关闭 2FA**：必须 step-up（TOTP/Passkey/密码；未设这些的用户引导设置密码或 Passkey，或对未设密码且非新设备的短信登录允许「首次绑定后 7 天内的可信会话」……太复杂，简化为：**高敏 step-up 允许短信仅当该手机号已绑定超过 24 小时且本次登录非新号码首次绑定**？——不够，二次放号半年后手机号早就绑定超过 24 小时了！）。
   - **真正有效且简单的规则**：对「手机号验证码直接登录」的会话，在 `user_sessions` 或 flow 派生的会话标记中记录 `amr`（认证方法，`login_method="phone_sms"`）。高敏操作（查看完整 Key、绑定新手机/换绑、关闭 MFA）**不能只用同一次登录的短信再验一次**（那只是同一个因子的重复，不构成第二因子！），必须用**不同于本次登录因子**的证明：TOTP、Passkey、密码、或已绑定的微信扫码确认！
   - 这正好对应 ASVS `v5.0.0-6.3.3`（MFA = 两个独立因子）与 `securityVerificationPolicy` 已有的设计哲学（看现有 `VerificationScopeChannelKeyRead` 只开放 2FA/Passkey，连密码都不给！）。**沿用这一哲学**：
     - `sms` step-up 方法只用于**非资产导出类**的低中敏操作（如普通资料修改确认）；
     - 对「换绑手机号」：允许「旧手机号短信 + 新手机号短信」（证明你仍持有旧号，二次放号的新号主**收不到旧号已停用前的短信？错！二次放号后旧号就在新号主手里！**）。⚠️ **关键洞察**：二次放号后，「旧手机号短信」和「新号主本人」是同一个人！所以**二次放号场景下，「验证当前绑定手机号」完全不能证明你是原账号主人！**
     - **因此规则必须定为**：
       - **换绑手机号 / 找回密码 / 关闭 2FA / 解绑全部 OAuth**：如果账号已设置密码 → step-up 允许用密码；如果账号已开 TOTP/Passkey → 强制用 TOTP/Passkey；如果账号**既无密码、也无 TOTP/Passkey、只有手机号**（纯手机号自动注册用户）→ 换绑/重置时除了新号短信外，必须满足其一：① 在**常用可信设备**上操作（该设备已有登录超过 7 天的活跃会话 Cookie / 长期设备凭证），且换绑后进入 **24 小时安全观察期**（观察期内新手机号不能用来找回密码、不能解绑其他 OAuth、不能查看完整 Key，并向旧邮箱（如有）发送通知）；② 或者走人工申诉通道（提供历史充值订单号/发票信息/常用 IP 等，管理员后台核验解绑，管理员操作本身已要求 step-up 并写审计）。
       - 这条规则会稍微影响纯手机用户换绑的顺滑度，但它是**唯一能防住「二次放号接管资产」的技术手段**（NIST 800-63B 与各大银行皆如此）。如果业务上觉得太重，**默认折中方案**（推荐，适合 API 网关）：
         - 纯手机用户换绑手机：要求 **「当前登录会话已持续 ≥ 24 小时」**（`session.CreatedAt <= now-24h`，新登录的会话立刻换绑直接拒绝，提示 24 小时后再试）**或者** 密码/TOTP 任一证明；换绑成功后 24 小时内该手机号不能作为密码找回凭证（`phone_bound_at` 在 `VerifiedAt` 字段有记录，`VerifiedAt` 设为绑定时间，密码找回检查 `time.Now().Unix() - identity.VerifiedAt >= 86400`！）。
         - 仅这一条「**新换绑手机号 24 小时内不可用于找回密码**」+「**新登录会话 24 小时内不可无密码换绑手机号**」，就能以极低成本干掉 95% 的二次放号与盗号即时变现风险，而普通用户几乎无感知（普通人不会刚登录就换绑手机号、也不会刚换完手机号 1 分钟内就忘密码找回）。**强烈推荐采用这个 24 小时双保险规则。**
2. 申诉与「这不是我的账号」入口：登录后或登录页提供申诉链接，提交人工客服/工单；管理员在用户管理里提供「清除手机号绑定」（需管理员自身 step-up + 记录审计 + 强制目标用户下次登录重验）。

---

## 6. 防刷、限流与成本控制（短信安全的核心战场）

### 6.1 六层防线（任何一层单独都不能省）

| 层 | 控制点 | 默认参数（生产推荐） | 存储与原子性 |
| --- | --- | --- | --- |
| L0 前置硬开关 | 功能总开关 `MobileLoginEnabled`、渠道开关、Redis 可用性 | Redis 不可用时**拒绝发码（503）**并触发告警（绝不退化为单机内存计数） | 配置快照读取加 `OptionMapRWMutex.RLock()` |
| L1 人机校验 | 阿里云/Cloudflare Turnstile（action=`sms_send`，校验 hostname）或国内备选极验/顶象 | **强制开启**（发码接口不复用「Turnstile 关了就裸奔」的上游中间件，写自有 `PhoneSMSTurnstileGuard`）；被云厂商风控判定可疑的号码强制要求图形滑块（阿里云 PNVS 自带/自接入验证码） | 一次性 token，siteverify 超时 4s，失败 fail-closed（Turnstile 服务超时按「拒绝发码」处理，防止攻击者用 DoS Turnstile 来绕过防刷——**这是经典攻击，必须 fail-closed**） |
| L2 单号码维度 | 冷却、小时限额、日限额、失败锁定 | 冷却 **60s**；**5 条/h**；**10 条/24h**；同号 1h 内累计验错 **15 次**锁 1h | Redis Lua 原子 INCR + EXPIRE（按自然日 `24h` 固定窗口或滑动窗口均可，脚本一次完成多 key 检查+递增） |
| L3 来源维度（IP / 设备） | IP 小时/日发送限额、设备指纹 cookie 限额 | 单 IP **10 条/h、30 条/24h**（企业 NAT 可在后台调大）；单匿名设备 cookie（HttpOnly 随机 ID，不用指纹追踪技术）**5 条/h、10 条/24h** | Redis Lua；IP 取自 `c.ClientIP()` 且生产强制显式 `TRUSTED_PROXIES`（F7）；IPv6 按 `/64` 前缀聚合计数（防 IPv6 海量地址轮换绕过 `/128` 限流——**细节关键**！） |
| L4 号码段与内容风控 | 国际号码默认关、高风险号段拦截、模板变量严格校验 | 默认只允许 `+86`（海外用户走现有 OAuth/邮箱；若开国际短信单独加白名单国家码，因国际短信单价高 10 倍且盗刷重灾区——国际短信盗刷（IRSF）一晚上可刷掉数万元！）；模板只传 `${code}` 数字，不拼接任何用户输入字符串 | 配置化国家码白名单 + 号段黑名单 |
| L5 全站成本熔断与告警 | 全局日发送上限、金额预算上限、同比/环比异常自动熔断 | 默认 **2000 条/天** 且 **日消耗 ≤ ¥120**（按单价 0.06 元估算），可在后台修改；达到 50%/80% 预算时发企业微信告警（复用现有企业微信 webhook 告警通道），达到 100% **自动暂停发码 2 小时并告警**，用户侧提示「短信服务繁忙，请稍后再试或使用微信/密码登录」，**保留密码/Passkey/OAuth 登录不中断** | Redis 计数 + 异步落 `sms_send_records` 对账（SQL 定时每分钟汇总兜底校正 Redis） |

### 6.2 常见短信攻击手法与针对性防御（对抗审查清单）

1. **轰炸指定手机号（骚扰别人/短信轰炸）**：攻击者拿受害者的手机号反复调用你的发码接口，让受害者收到一堆【apiduo】验证码，损害品牌甚至引发投诉导致签名被运营商关停。
   - 防御：Turnstile 强制前置 + 单号 60s 冷却 + 单号日上限 10 条 + 同号短时间被不同 IP 请求时不放大发送（注意：**限流拦截时返回 429 给攻击者，绝不能再给受害者补发短信**）。另外提供「拒收保护」：同一号码当日收到 3 条未验证的验证码后，后续发码要求更高等级的人机验证（滑块/图形验证码）或直接冷却 1 小时。
2. **盗刷短信（利用接口给攻击者控制的号码池刷短信赚「接码平台」返利，或攻击竞争对手使其破产）**：特点是大量不同手机号、代理池 IP、脚本绕过简单前端 JS 校验。
   - 防御：Turnstile（校验 action+hostname）+ IP /64 聚合限流 + 单设备限额 + 全站日金额熔断 + 接入云厂商号码风险识别（阿里云 PNVS 自带空号/停机/高风险号码识别与防刷，见 §6.4）+ **新注册账号赠送额度/邀请奖励延迟或条件发放**（见 §7.4）。
3. **爆破 6 位验证码（拿到 `flow_token` 后跑 000000–999999）**：
   - 防御：单 flow 最多错 5 次即作废；单号码 1h 窗口累计错 15 次锁 1h（防重发码洗白失败计数）；验码接口单独 IP 限流（如 30 次/5min/IP）+ Turnstile（连续错 3 次后要求重新过人机验证，或者直接把 flow 作废强制重新发码——**最简单有效：错满 5 次必须重新收短信才能再试**，攻击者烧的是自己的接码成本，且每发一条码都受 L2/L3/L5 限制，5 次机会在 10^6 空间下成功率仅 `5/1,000,000 = 0.0005%`）。
4. **手机号枚举（探测哪些手机号是本站大客户/真实用户）**：
   - 防御：发码接口响应、状态码、耗时恒定化（对「封禁/未注册/已注册」统一走「生成 flow + 入队/调发码」同一路径——特别是**密码学耗时恒定**：对不存在的账号也生成同规格 flow，不提前返回；封禁号码静默返回成功不真发短信——注意这会有极轻微的时序差，所以发码响应**在拿到 flow 落库后固定最小响应时间或统一异步下发短信**：「先生成 flow 落库、立即返回 200，短信通过异步队列/worker 发送」，这是成熟验证码中台的标准架构！）。
   - **推荐采用「异步入队发短信」架构**（利用项目已有 Redis / 内存队列或 DB outbox，更稳妥用**进程内 bounded worker pool + 启动恢复**？不，进程内队列重启会丢码导致用户收不到！用 **Redis List + `BLPOP` 消费者**（带重试与死信记录）或直接**同步调用但统一 200 且不区分注册状态**）。权衡：同步调用阿里云 PNVS 延迟通常 200–600ms，在「号码未注册/已注册」两条分支上都会真实调用短信接口（已注册发、未注册也照发——因为未注册登录场景本来就要给未注册号发码！），只有「已封禁号码」需要静默，封禁态不是高价值枚举目标，为防时序差可在封禁分支也 sleep 到与正常请求 P50 相当或直接照常发一条模板（不推荐浪费钱，加固定 jitter sleep 300–500ms 即可）。因此**同步发码 + 统一 200 + 封禁分支随机延迟 300–600ms 返回统一 200** 最简单可靠，不引入丢码队列。
5. **重放与跨场景混用**：
   - 登录用的验证码**绝不能**被拿去换绑手机或重置密码（`v5.0.0-6.6.2` 要求 OOB code 绑定原始认证请求）！
   - 实现：`AuthFlow.Purpose` 严格区分 `phone_login_otp`（登录/注册）/ `phone_bind_otp`（绑手机，且 payload 绑定 `UserId + SessionId + auth_version`）/ `phone_step_up_otp`（payload 绑定 `context_hash` + `auth_version`）/ `phone_pwd_reset`（重置密码）。每个接口消费时 `AuthFlowMatch` 精确指定 `Purpose` 以及 `UserId`/`SessionId`（对绑定类），且 payload 里记录 `phone`（E.164），verify 接口校验提交的手机号与 flow 内绑定的一致（或者 verify 只传 `flow_token + code`，手机号从 flow payload 里取，**前端 verify 不传手机号或传了也必须等于 flow 里的手机号**——**推荐 verify 只传 `flow_token + code`**，手机号从服务端 flow 取，彻底杜绝「A 手机收码、提交时改成 B 手机」的参数篡改漏洞！）。
   - 同理，换绑新号码的 flow 在发码时就把 `new_phone` 写进 flow payload，确认接口从 flow 取新手机号，不让客户端在 confirm 时重新传 `new_phone`（这是 `model/email_binding.go` 已有的 `state.Email != email` 校验所防的同一类漏洞，用「confirm 根本不接收号码参数」做得更绝）。

### 6.3 Redis Key 设计与 Lua 原子脚本规范

统一 key 前缀：`auth:sms:v1:`（不带敏感明文手机号——手机号在 Redis key 里会以明文出现在 `KEYS`/`SCAN`/`MONITOR` 里！**对 key 中的手机号做 HMAC-SHA256 取前 16 字节 hex 作为索引 hash**，即 `phoneKeyID = hex(hmac_sha256(key, e164))[:24]`，TTL 到期自动清理，Redis 运维导出的慢日志里也看不到用户手机号！）。
- 冷却：`auth:sms:v1:cd:<ph>[:<scene_group>]`，`SET key 1 NX EX 60`（注意：`login` 场景一个冷却键，`bind` 类按场景区分或统一按号码冷却——**推荐按号码统一冷却**，因为攻击者可以轮流用 `login` / `register` / `rebind` / `password_reset` 四个 scene 绕过「按 scene 的 60s 冷却」各发一条，1 分钟给受害者发 4 条短信！**冷却和单号小时/日限额必须按手机号全局共享，绝不按 scene 分开计数**！scene 只影响验证码的用途隔离，不影响限流桶共享——这是防刷最容易被绕过的细节，单独加粗！）。
- 计数 key（Lua 一次检查全部通过后再统一 INCR，任一超限则**全部不递增**并返回第一个超限项的 `retry_after` TTL）：
  - `auth:sms:v1:ph:h:<ph>`（3600s 窗口，limit 5）
  - `auth:sms:v1:ph:d:<ph>`（86400s 窗口，limit 10）
  - `auth:sms:v1:ip:h:<ip_bucket>`（3600s，limit 10）
  - `auth:sms:v1:ip:d:<ip_bucket>`（86400s，limit 30）
  - `auth:sms:v1:dev:d:<device_id>`（86400s，limit 10）
  - `auth:sms:v1:global:d`（86400s，limit 2000，或配置金额预算折算的条数）
  - 注意：项目 `middleware/rate-limit.go` 已有 `redisFixedWindowScript` 是固定窗口，存在窗口边界瞬间 2 倍突刺（代码注释已明确承认）。对普通接口可接受，对「短信日预算熔断」建议**用 `EXPIREAT` 对齐到「当日 24:00（北京时间）+ 随机小偏移」或直接用滑动窗口 ZSET**（短信量小，单 IP 每天几十条，ZSET `ZREMRANGEBYSCORE` + `ZCARD` + `ZADD` 成本极低，几微秒），这样**没有窗口边界双倍超发问题**。方案里短信配额 Lua 用 ZSET 滑动窗口（按时间戳 score 清理 `now - windowMs` 之前的成员），比 INCR 固定窗口更精准，且 Redis 7.4 性能毫无压力。

### 6.4 短信服务商选型（强烈建议：用「云厂商托管核验」替代自存验证码）

这是本方案相比旧稿最重要的成本与安全优化点之一：

| 维度 | 方案 S1：阿里云号码认证·「短信认证」（PNVS）【推荐起步】 | 方案 S2：传统短信服务 `dysmsapi`（阿里云 / 腾讯云）自建发码+自存验证码 |
| --- | --- | --- |
| 接口 | `SendSmsVerifyCode`（发送）+ `CheckSmsVerifyCode`（核验），endpoint `dypnsapi.aliyuncs.com` | `SendSms`（dysmsapi）/ 腾讯云 `SendSms`，自己生成码、自己存 hash、自己核销 |
| 签名与模板 | **平台赠送签名 + 5 类预置模板**（登录注册、修改绑定手机、重置密码、绑定新手机、验证绑定手机），**无需自己申请签名/模板/企业资质报备** | 需企业实名资质 + 签名（企业全称/简称含地域或注册商标）+ 运营商实名报备 **平均 5–10 个工作日，不承诺时效**；2025 年后「已备案网站/公众号/APP名」来源签名已基本不支持新增 |
| 资质门槛 | **支持个人实名阿里云账号** | 必须企业主体（个人自用签名无法过实名报备） |
| 验证码生命周期 | 平台托管生成、`CheckSmsVerifyCode` 核验返回 `Model.VerifyResult` / `Matched` 与 `reachFailedCountThreshold`（核验免费）；支持 `Interval`（重发间隔）、`ValidTime`（有效期）、`CodeType`（纯数字位数）、`DuplicateCheck`（防重复提交）、`EarlyWarn`（防刷预警） | 完全自己写（用本文 §5.1 的 `auth_flows` + argon2id 方案也很扎实，但要自己维护） |
| 防刷能力 | 平台侧内置号码风控、盗刷监控、回填率统计、防暴策略；开发者仍需自己做前置 Turnstile 与 IP 限流 | 依赖云厂商基础防盗刷监控 + 完全依赖自研前置风控 |
| 地域限制 | **仅支持中国大陆 `+86` 手机号** | 支持国内 + 国际/港澳台（国际需额外开通且贵） |
| 价格（官方公开参考，以实时官网为准） | 约 **0.06 元/次**起（发送成功才计费，套餐包/量大阶梯降至 ~0.04 元；核验免费） | 约 **0.045 元/条**起（量大阶梯更低），失败不计费 |
| 后续扩展 | 只能发验证码，不能发自定义通知（如「您的账号在异地登录」） | 可扩展「登录异常安全通知短信」等自定义通知模板 |

**落地建议（适配器模式，两个都支持，随时切换）**：
- 抽象接口放在自有包 `service/smsauth/`（新目录、新文件，零上游合并面）：
  ```go
  type Provider interface {
      Name() string
      // Send 发送验证码；若 provider 托管核验（PNVS），localCode 为空字符串，由平台生成并下发。
      Send(ctx context.Context, phoneE164, scene, localCode string) (sendRef string, err error)
      // Verify 校验验证码。托管模式调用 CheckSmsVerifyCode 并处理 OutId/requestId 关联；自管模式回调本地 codeHash 比对。
      Verify(ctx context.Context, phoneE164, scene, inputCode, sendRef, localHash string) (ok bool, retryable bool, err error)
  }
  ```
- **重要细节（若用 PNVS 托管核验）**：
  - 若本地不再持有 `localHash`，怎么保证「错 5 次锁定」与「跨场景隔离（登录码不能用于重置密码）」？
    - PNVS 按 `PhoneNumber + 场景对应 TemplateCode` 区分模板：它**预置了 5 类模板**（登录注册、修改绑定、重置密码、绑定新手机、验证绑定），发码时按我们的 `scene` 映射到对应的预置 `TemplateCode`！所以「修改绑定」的短信码和「登录注册」的短信码在平台侧就是两个不同模板，天然做到场景隔离（但官方说明不同模板下发的验证码在同一号码下后发的会不会覆盖先发的？PNVS 文档建议测试验证：为保险起见，**限制同一号码同一时刻只允许一个活跃验证码**——60s 重发冷却已经保证了 60s 内只有一个码有效，5 分钟 TTL 内重发新码后旧码作废也符合预期！）。
    - 本地 `auth_flows` 的 `Payload` 仍然存：`phone_e164`、`scene`、`send_ref`（`OutId` 传我们的 `flow_token` 的 HMAC 或随机 request ID，**不要把手机号放进 `OutId`**）、`expires_at`、`failed_attempts`。每次用户提交 code，先检查本地 `failed_attempts < 5` 且未过期，再调 `CheckSmsVerifyCode`；返回失败则本地 `failed_attempts++` 提交事务；返回成功则本地消费 flow（`consumed_at` CAS）后再执行登录/绑定。**本地依然掌握「一次性消费」与「5 次锁定」的最终裁决权**，云厂商只是「验证码生成与真伪 oracle」，这样即使云厂商侧某次核验非幂等，我们本地 `ConsumeAuthFlow` CAS 也保证了验证码只能用一次！
  - `ReturnVerifyCode` 参数**永远设为 false**（这个参数是给测试回显明文码用的，生产开了等于把验证码直接吐给调用方）。
  - 阿里云 AccessKey：用专用 RAM 子账号，权限策略**仅允许 `dypns:SendSmsVerifyCode` 和 `dypns:CheckSmsVerifyCode` 两个 Action**（最小权限），严禁用主账号 AK，严禁写进数据库 option 明文或 Git！
- **凭据存放纪律**（对齐项目与用户级红线）：
  - `ALIBABA_CLOUD_ACCESS_KEY_ID` / `ALIBABA_CLOUD_ACCESS_KEY_SECRET`（或项目专用 `SMS_ACCESS_KEY_ID` / `SMS_SECRET_KEY`）以及微信 `AppSecret` 从**环境变量或服务器 `.env`** 读取。
  - 如果运营要求后台页面填 AppSecret：可以参考现有 `option` 表做法但需**密文存储 + 接口脱敏回显（只返回 `has_secret: true` 与后 4 位掩码）+ `AdminAuth`/Root 权限 + `model.MutateOption` 写入**。注意 `controller/option.go` 与 `model/option.go` 是上游文件，往 `OptionMap` 里加新 key 需要在上游文件加标记块；**更推荐直接通过环境变量注入敏感密钥，option 表只存非敏感开关与签名/AppID/模板 Code**，这样完全不碰 `model/option.go` 的大 switch，零冲突、密钥也不会落 SQL 数据库备份。后台页面只展示「密钥是否已从环境变量加载：`已配置 / 未配置`」，密钥修改走改 `.env` 重启容器（符合 12-Factor，最安全）。

---

## 7. 业务与增长侧联动（防止新入口冲击计费与邀请体系）

1. **注册赠送额度（`QuotaForNewUser`）与邀请奖励（`QuotaForInvitee` / `QuotaForInviter`）防薅**：
   - 现状：`user.InsertWithTx` 无条件把 `user.Quota = common.QuotaForNewUser`；`FinalizeOAuthUserCreation` 在支付合规确认后给被邀请人和邀请人加额度并 `inviteUser(inviterId)`。
   - 手机号一键自动注册把「批量建号」的成本降到了「接码平台一条码几分钱」，如果 `QuotaForNewUser` 或邀请返佣较高，黑产会批量接码刷号薅 API 额度。
   - **控制手段**（做成后台可配开关）：
     - **新注册赠送额度按「身份等级」发放**：手机号验证注册正常发；微信未绑手机号不建号（本方案默认已强制绑手机号，所以天然解决了微信小号薅羊毛）；若允许纯邮箱/OAuth 老路径注册，维持原策略不动。
     - **邀请返利门控（重点）**：邀请人奖励 `QuotaForInviter` 不在「被邀请人注册成功那一刻」立即发放，改为**满足激活条件后发放**——例如「被邀请人完成首次充值」或「被邀请人累计真实调用消费达到阈值 / 账号存活满 24 小时且无异常」。`FinalizeOAuthUserCreation` 是上游函数，直接改它影响全站邀请策略；**推荐新增手机号注册自己的 finalize 包装**（在自有 service 文件里写 `finalizePhoneUserCreation(user, inviterId)`：只做侧边栏初始化——或者直接调用 `user.FinalizeOAuthUserCreation` 但在注册前根据 `PhoneInviteRewardHoldEnabled` 传 `inviterId = 0` 做 `InsertWithTx(tx, 0)`，然后在自己的事务/后置逻辑里把 `InviterId` 写入但不立即发奖励，写入待结算邀请记录表或复用现有邀请记录）。**如果求快，P1 最稳妥做法是：手机自动注册时默认 `inviterId` 照常记录 `users.inviter_id`（归属关系不丢），但调用一个参数控制奖励延后**——为了不改动上游 `FinalizeOAuthUserCreation` 签名，可以复制其 20 行逻辑到自有 `service/phone_user_finalize.go`（自有文件不占合并面！），把「侧边栏初始化 + 新用户赠送日志 + 邀请奖励发放条件」写清楚。推荐这个做法。
2. **用户名生成与展示**：
   - `users.username` 有唯一索引且 `validate:"max=20"`，且多处日志/审计直接展示 `username`。
   - 手机号注册用户：自动生成 `"u" + 9 位小写字母数字随机串`（总长 10 字符，撞唯一索引时最多重试 3 次重新生成，**绝不 `GetMaxUserId()+1` 竞态自增**）；`DisplayName` 默认设为 `"用户" + 手机尾号4位`（如 `"用户8000"`，友好且不泄露完整号码，用户可后台自改）。
   - 绑定手机号后**不修改**用户原有 `username`（老用户可能用 username 登录，绝不许因绑手机号改掉老用户名导致密码登录失败！）。老用户想用 `138xxxx` 加密码登录？旧稿非目标是不做「手机号+密码」体系——本方案建议支持 `Login` 的 `username` 输入框在手机号登录开启时**兼容输入手机号**？**不建议 P1 做**：会改动上游 `ValidateAndFill` 与账号枚举错误口径。保持密码登录只认 username，手机号用户走验证码 tab，简单清晰。
3. **绑定手机号与合规实名制**：
   - 国内提供生成式 AI / 深度合成类服务通常要求用户真实身份信息认证（《网络安全法》第 24 条等），手机号短信验证是目前 Web 端最轻量的基础手段。注意：**短信验证证明的是「号码使用权」，不等于完整的实名身份证核验**（若业务需要严格实名，需另接运营商三要素/人脸核身，本期不做，但在隐私政策里准确表述，别宣传成「已完成实名认证」）。
4. **邀请码 `aff` 参数安全**：
   - 匿名发码接口不接收/不使用 `aff`（防攻击者把别人的邀请关系通过恶意发码绑死）。
   - `aff` 只在最终 `POST /api/auth/phone/verify` 建号时提交（或者存前端 sessionStorage，建号时提交），服务端校验 `len(aff) <= 32` 并通过 `model.GetUserIdByAffCode(aff)` 查询，查不到或 `inviterId == 自己`（建号时自己还没 id，不存在自邀，但要防同手机号反复换绑刷邀请——每次建号都是新号码，防刷靠 §7.1 与设备限领）。
5. **多站门面（apiduo.cn vs jieapi.com vs coding 域）与 Cookie 域共享**：
   - 代码里有 `APIDUO:coding-domain` 与 `common.SessionCookieDomain`（共享 Cookie Domain）以及 `RedirectBaseForRequest`（按请求 Host 选择门面 origin）。
   - **微信授权回调域限制**：微信网站应用**只能配置 1 个授权回调域名**（每月最多改 5 次），且 `redirect_uri` 必须严格匹配该域名！
     - 如果 `apiduo.cn` 和 `jieapi.com` 都要开微信扫码登录，**不能让 `redirect_uri` 各用各的域**（未在微信后台登记的那个域会直接报 `redirect_uri 参数错误`）。
     - 方案：在微信开放平台后台配置的**唯一授权回调域**（例如 `apiduo.cn`）作为微信专用回调入口 `https://apiduo.cn/api/auth/wechat/callback`。若用户在 `jieapi.com` 点微信登录，要么提示跳转主站登录，要么使用微信的跨域回跳（复杂且涉及 Cookie 跨站 `SameSite=None`，不推荐一期做）。**建议一期微信扫码登录只在主站域名开启，其它门面隐藏微信按钮或点击后跳主站登录页**（`/api/status` 按 Host 返回 `wechat_open_login: true/false`）。手机号验证码登录不受域名限制，各门面均可正常使用（发码不依赖回调域）。

---

## 8. 接口契约、配置与代码落点

### 8.1 接口一览（前缀统一 `/api/auth`，避开 `/api/oauth/:provider` 通配符与 `/api/user/:id`）

> 为什么用 `/api/auth/*` 而不复用 `/api/oauth/:provider` 或 `/api/user/*`？
> - `/api/oauth/:provider` 已注册通配符，虽然 Gin 支持静态路由优先于通配符（`wechat` 静态路由在 `:provider` 之前注册就行），但微信回调 URL、绑定、complete 混进去会让上游 `controller/oauth.go` 成为改动重灾区。
> - `/api/user/:id` 是管理员路由组，静态子路径容易冲突。
> - 全部走 `router/apiduo_routes.go` 的 `apiduoModules` 新增 `{"phone-wechat-auth", registerApiduoPhoneWechatAuth}`（`router/apiduo_routes.go` 是 **apiduo 自有文件**，往 `apiduoModules` 切片加一行**不占上游合并预算**，markercheck 实测确认它不在 `sync-base` 中）。
> - `/api/auth` 前缀已核查无任何现有路由占用。

| 方法 | 路径 | 鉴权 / 中间件 | 说明 | PAT 规则处理（必做，否则 CI 红） |
| --- | --- | --- | --- | --- |
| POST | `/api/auth/phone/code` | 匿名；`DisableCache` + `AnonymousRequestBodyLimit` + 自有 `SMSRateLimitGuard`（内部强制 Turnstile + 六层限流 + Origin/Sec-Fetch 检查） | 发手机验证码 `{phone, scene, turnstile_token}` | 加入 `accessTokenExemptRoutes`（或更省事：**在 `accessTokenRouteRules` 声明 `accessTokenAnyRule`**！这样不用改上游测试文件 `access_token_scope_test.go`！理由：`accessTokenAnyRule` 允许带合法 PAT 的请求通过，而 handler 本身不依赖 PAT 身份、只按 body 手机号发码，带不带 PAT 语义完全安全，与 `/api/pricing`、`/api/models` 用 `accessTokenAnyRule` 的既有先例一致！且声明代码放在自有文件 `middleware/apiduo_phone_auth_routes.go` 的 `init()` 里，**对上游测试文件 0 改动**！） |
| POST | `/api/auth/phone/verify` | 匿名；`DisableCache` + `AnonymousRequestBodyLimit` + 专用验码限流 + Origin/Content-Type 校验 | 手机号验证码登录/自动注册，返回与 `Login` 完全一致的包（或 2FA challenge） | 同上：`accessTokenAnyRule`（handler 不读 PAT 身份） |
| POST | `/api/auth/phone/password/reset/code` | 同 `phone/code`（scene 固定 `password_reset`，客户端传了别的 scene 也强制覆盖） | 找回密码发码 | `accessTokenAnyRule` |
| POST | `/api/auth/phone/password/reset/confirm` | 匿名；`DisableCache` + 限流 + Origin 校验 | `{reset_ticket, new_password, twofa_code?}` 重置密码 | `accessTokenAnyRule` |
| GET | `/api/auth/identities` | `UserAuth` + `SessionOnlyGuard`（拒绝一切 PAT 与 legacy token，见下）+ `DisableCache` | 列出当前用户登录方式（含掩码手机号、绑定时间） | 声明 `accessTokenScopeRule("account_security:read")`？**不，我们要拒绝 PAT**：声明 `accessTokenSessionRule`（`enforceAccessTokenRoute` 对 scoped PAT 会返回 `AUTH_SESSION_REQUIRED`），同时 handler 里用 `GetSessionAuthIdentity` + 检查 `access_token_legacy` 拒掉 legacy token，双保险！ |
| POST | `/api/auth/phone/bind/start` | `UserAuth` + 会话专属 Guard + `UserCriticalRateLimit` + `SMSRiskGuard` | 已登录绑定/换绑发码（校验 step-up proof 或先校验会话再发码——**推荐发码时只要求有效会话+限流，confirm 时再校验 step-up proof + 短信码**，避免 proof 10 分钟过期导致用户收码后 proof 失效！） | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |
| POST | `/api/auth/phone/bind` | 同上 + `RequireSecurityProof`（`AccountBind`, `{provider:"mobile", phone}`） | 确认绑定手机号 | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |
| POST | `/api/auth/phone/rebind` | 同 `phone/bind`（context 校验新手机号，另校验旧号/密码/TOTP 策略） | 确认换绑手机号 | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |
| POST | `/api/auth/identities/unbind` | `UserAuth` + 会话专属 Guard + `RequireSecurityProof`（`AccountUnbind`, `{provider_id: identity_id}`） | 解绑手机号或微信（含最后登录方式保护） | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |
| POST | `/api/auth/wechat/qr/start` | 匿名（或 `TryUserAuth` 区分登录/绑定——**推荐登录和绑定分两个明确端点，不要靠 `TryUserAuth` 猜意图**，防 CSRF 与身份混淆！登录用 `qr/start`，绑定用 `wechat/bind/start`）+ Origin 校验 + 限流 | 生成微信扫码授权 URL + 下发 HttpOnly `new_api_wx_flow` Cookie | `accessTokenAnyRule`（匿名发起登录；handler 不读取/沿用任何 PAT 身份） |
| GET | `/api/auth/wechat/callback` | 匿名（浏览器顶级导航 GET，由 Cookie `new_api_wx_flow` + `state` 保护）+ `DisableCache` | 微信回调：换 openid/unionid → 写 flow → 302 到前端 `/sign-in/wechat/callback?flow=...` | 加入 `accessTokenExemptRoutes`（因为是 GET 浏览器跳转且带 Cookie，若声明 `accessTokenSessionRule` 则用户浏览器若恰好带 Authorization 头会被拦？普通导航不带 Authorization 头，但保险起见走 `accessTokenExemptRoutes` 或用 `POST`？微信只支持 GET 回调，所以 callback 必须 `GET`，它用 Cookie 鉴权属于「Browser session cookie endpoints」，和现有 `/api/user/auth/refresh` 一样——但 refresh 是 POST。直接把它放进 `accessTokenExemptRoutes`，一个 `APIDUO:phone-wechat-auth` 块包 1~2 行即可，或声明 `accessTokenAnyRule`：因为 callback 消费的是 Cookie secret 而非 Authorization 头，即使请求带 PAT 也不影响其安全性，**声明 `accessTokenAnyRule` 照样零改上游测试文件**！就用 `accessTokenAnyRule`！） |
| POST | `/api/auth/wechat/complete` | 匿名（凭 `flow_token` + HttpOnly Cookie `new_api_wx_flow` + `SessionCookieOriginGuard`） | 消费微信 flow，返回登录结果或 `{next_step:"bind_phone", next_ticket}` | 声明 `accessTokenAnyRule` |
| POST | `/api/auth/wechat/complete-phone` | 匿名（凭 `next_ticket` + 短信 `flow_token`+`code` + `agreed`）+ 限流 + Origin 校验 | 微信首次登录后绑定手机号（建号并双绑 / 绑定到已有手机号账号并登录） | 声明 `accessTokenAnyRule` |
| POST | `/api/auth/wechat/bind/start` | `UserAuth` + 会话专属 Guard + `RequireSecurityProof`（`AccountBind`, `{provider:"wechat_open"}`）+ Origin 校验 | 已登录用户发起绑定微信（生成授权 URL + Cookie） | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |
| POST | `/api/auth/wechat/bind/complete` | `UserAuth` + 会话专属 Guard + Origin 校验 | 前端回调后携 `flow_token` 完成绑定（复用 `oauthFlowPayload.Authorization` 验证与消费模式） | 声明 `accessTokenSessionRule` + handler `GetSessionAuthIdentity` |

> **关于跨站 CSRF 的最后一道保险**：`/api/auth` 不挂全局 `CORS()`（`CORS()` 配的是 `AllowAllOrigins=true` + `AllowCredentials=true`——虽然浏览器规范禁止 `*` 与 credentials 同时生效，但 gin-contrib/cors 的行为不要依赖），统一在所有改变状态的 `/api/auth/*` 路由上挂 **`middleware.SessionCookieOriginGuard()` 的强化版自有中间件 `AuthOriginAndContentTypeGuard`**（自有文件）：
> - 强制要求 `Content-Type: application/json`（拒绝 `text/plain` 简单请求——因为 `common.DecodeJson` 直接 `json.NewDecoder` 不检查 Content-Type，跨站 `<form enctype="text/plain">` 构造 `{"a":1,"b":"` 之类的 payload 可以发出 `text/plain` 请求而不触发预检！**强制检查 `Content-Type` 以 `application/json` 开头后，跨站 form 无法伪造 JSON Content-Type 而不触发 CORS preflight，而 `/api/auth` 不返回 CORS 放行头，preflight 必败**——这是 `v5.0.0-3.5.2` 的标准防线！）；
> - 对带 Cookie 的请求执行与 `SessionCookieOriginGuard` 等价的 Origin/Referer 白名单检查（**且在 `SESSION_COOKIE_SECURE=false` 的本地开发环境只对 localhost 放行，生产强制要求 `SESSION_COOKIE_SECURE=true`**——注意上游 `SessionCookieOriginGuard` 在 `SessionCookieSecure=false` 时直接跳过校验，我们的自有 guard 不依赖这个开关，直接检查 Origin ∈ 本站 origin 或 `SessionCookieTrustedURLs`，这样 staging/测试环境也有 CSRF 防护）。

### 8.2 配置项设计（非敏感进 Option，敏感凭据走 env）

**非敏感配置**（放 `option` 表 + 内存读取封装在自有文件 `setting/system_setting/phone_wechat_auth.go` 或 `service/phoneauth/settings.go`，通过 `model.MutateOption` 更新）：
- 手机号：`MobileLoginEnabled`（默认 false）、`MobileRegisterEnabled`（默认 false，需 `RegisterEnabled` 同时开才生效）、`MobileAutoRegister`（推荐默认 true——配合 `MobileRegisterEnabled`）、`SMSProvider`（`aliyun_pnvs` / `aliyun_dysms` / `tencent_sms`）、`SmsSignName`、`SmsTemplateLogin`、`SmsTemplateBind`、`SmsTemplateReset`（PNVS 模式下对应赠送模板 code，自动预填官方默认模板 code 或后台下拉说明）、`SmsAllowedCountryCodes`（默认 `["86"]`）、`SmsDailyBudgetLimit`（默认 2000 条）、`SmsDailyBudgetAmountFen`（默认 12000 分 = ¥120）、`SmsRateLimitProfile`（默认参数 JSON 或分项数字）。
- 微信：`WeChatOpenLoginEnabled`（默认 false）、`WeChatOpenRegisterEnabled`（未绑手机微信是否允许直接建号，**默认 false**，即新微信必须绑手机）、`WeChatOpenAppID`（非敏感）、`WeChatOpenCallbackDomain`（默认取 `ServerAddress`，校验非空且为合法 https origin）、`WeChatMPAppID`（公众号网页授权预留）、`WeChatUnionNamespace`（填开放平台主账号下任意一个已认证 AppID 或自定义固定串如 `"openplatform:apiduo"`，用于隔离不同开放平台主体的 unionid）。
- Turnstile 强化：`SMSForceTurnstile`（默认 true：开启手机登录时必须 `TurnstileCheckEnabled=true` 且 secret 非空，否则后台显示错误且发码接口拒绝服务）。
- 敏感凭据（**只从环境变量读**，在后台显示脱敏状态）：
  - `SMS_ACCESS_KEY_ID` / `SMS_ACCESS_KEY_SECRET`（阿里云 RAM 专用 AK，复用标准名 `ALIBABA_CLOUD_ACCESS_KEY_ID` / `ALIBABA_CLOUD_ACCESS_KEY_SECRET` 亦可，推荐显式支持标准名）
  - `WECHAT_OPEN_APP_SECRET`（微信网站应用 AppSecret）
  - 手机号 HMAC 索引/审计密钥：`AUTH_PHONE_INDEX_KEY`（可选，默认从 `common.SessionSecret` 经 HKDF 派生独立用途密钥，**不要直接拿 SessionSecret 原文做 HMAC**，用 `hkdf` 或 `HMAC(SessionSecret, "phone-index-v1")` 派生）。

### 8.3 手机号解析与规范化（不要自己写正则 `^1[3-9]\d{9}$` 打天下）

- 引入 `github.com/nyaruka/phonenumbers`（Go 版 Google libphonenumber 移植，纯 Go、无 CGO、维护活跃；**当前 `go.mod` 没有该依赖**，新增依赖需在方案通过后 `go get` 更新 `go.mod`/`go.sum`；若不想加依赖，P1 仅做 `+86` 大陆手机号可用严格正则 `^1[3-9]\d{9}$` 并预留接口，等有国际号码需求再引库——**推荐 P1 直接引 `phonenumbers`，成熟方案的标准做法，避免国家码/前导 0 处理踩坑**）。
- 处理规则：用户输入去空格/横线/括号（只允许这些分隔符，发现字母直接拒绝，防 `tel:`/`+` 混淆与注入）；默认地区 `CN`；解析后必须 `IsValidNumber` 为 true，输出 `.E164`（如 `+8613800138000`）作为 `Subject`；存原始国家码不另外建列（E.164 已含国家码）。
- 中国大陆号码额外校验 `CountryCode() == 86` 且 national number 长度 11 位，防止把固定电话（区号+座机）当手机号发验证码。

### 8.4 代码文件清单与上游合并面预算（关键：把钱花在刀刃上）

> 实测结论：`router/apiduo_routes.go`、`web/src/features/apiduo-login/index.tsx`、`web/src/features/apiduo-login/sign-up-guard.tsx`、`web/src/features/auth/lib/registration-availability.ts`、`web/src/i18n/apiduo/*.json` **都是 apiduo 自有文件（不在 sync-base 0143253 中）**，修改它们**不计入 `.apiduo/merge-budget.txt` 四项指标**！

#### A. 纯新增文件（零上游合并面，不需要标记块）

**后端**：
- `model/user_auth_identity.go` — `UserAuthIdentity` struct、`TableName`、查询/绑定/换绑/解绑/最后登录方式统计（`CountOtherUsableLoginMethodsWithTx`）等 model 方法。
- `model/phone_auth_flow.go` — 5 个 flow purpose 常量 + `CreatePhoneOTPFlow` / `LockPhoneOTPFlowWithTx` / `CompletePhoneOTPWithTx`（照抄 `email_binding.go` 的失败计数提交模式）+ `SMSFlowState` struct。
- `model/sms_send_record.go` — `SmsSendRecord` struct 与写入/按日统计查询。
- `service/smsauth/provider.go` — `Provider` 接口、`SendResult`、错误分类（明确失败可返还配额 vs 超时未知不可立即重试）、手机号格式化工具接口。
- `service/smsauth/aliyun_pnvs.go` — 阿里云 PNVS `SendSmsVerifyCode` / `CheckSmsVerifyCode` 适配（HTTP 签名直接手写 RPC V1 HMAC-SHA1 签名或用阿里云官方 Go SDK `alibabacloud_dypnsapi20170525`——**推荐用官方 SDK 或手写最小 RPC 签名**：手写 RPC 签名仅约 60 行标准库代码，不用拉入阿里云 Tea 全家桶十几个传递依赖！**手写最小阿里云 RPC 客户端（`dypnsapi.aliyuncs.com`，Action=`SendSmsVerifyCode` / `CheckSmsVerifyCode`，Version=`2017-05-25`）** 更轻量、供应链风险最小，单测 mock HTTP server 容易）。
- `service/smsauth/aliyun_sms.go`（可选 P2）/ `service/smsauth/tencent.go`（可选 P2）/ `service/smsauth/mock.go`（仅 `!production` 或测试 build tag / 显式 `SMS_MOCK_ENABLED=true` 在非生产环境启用，生产环境代码里硬编码拒绝 `mock` provider 启动发码，防线上误配 mock 导致万能码！）。
- `service/phoneauth/ratelimit.go` — Redis ZSET 滑动窗口原子 Lua（冷却 + 号/h + 号/d + IP/h + IP/d + 设备/d + 全局预算），key 手机号 HMAC 化，IPv6 `/64` 归并；Redis 不可用 fail-closed。
- `service/phoneauth/turnstile.go` — 强化版 Turnstile 校验（`action` + `hostname` 校验、fail-closed、超时 4s）。
- `service/phoneauth/login.go` — 编排：发码、验码登录/注册、建号事务（username 随机生成重试、`InsertWithTx`、`user_auth_identities` 写入、事务后自有 `finalizePhoneUserCreation` 含侧边栏初始化与邀请奖励门控）。
- `service/phoneauth/bind.go` — 绑定、换绑（24h 双保险规则）、解绑（最后登录方式检查）、微信绑手机号（`next_ticket` 消费 + 三分支）。
- `service/phoneauth/stepup.go` — `sms` step-up 发码与核验（生成 `SecurityProof`，复用 `CompleteSecurityVerification`）。
- `service/phoneauth/wechat_open.go` — 微信 `access_token` / `userinfo` HTTP 客户端（固定 `api.weixin.qq.com` host，防 SSRF，禁止跟随重定向到外部域——**注意 `v5.0.0-15.3.2`：后端外呼默认禁止跟随 30x 重定向！`http.Client{CheckRedirect: func(...) error { return http.ErrUseLastResponse }}` + 超时 5s + 响应体 `io.LimitReader` 限制 64KB**，防异常上游响应撑爆内存）、`next_ticket` 管理。
- `controller/apiduo_phone_auth.go` — 手机号全部 HTTP handler（统一 `setAuthNoStore` / `Cache-Control: no-store`、统一错误码）。
- `controller/apiduo_wechat_open.go` — 微信 start / callback / complete / bind handler（callback 输出极简 HTML + 302，设置 `Referrer-Policy: no-referrer`）。
- `middleware/apiduo_phone_auth.go` — `PhoneSessionOnlyGuard`（要求真实登录会话，拒绝一切 PAT 包括 legacy）、`AuthJSONOriginGuard`（强制 JSON Content-Type + Origin/Referer 白名单 + `Sec-Fetch-Site` 检查，非安全方法校验 `Sec-Fetch-Site ∈ {same-origin, none}`，老浏览器无 `Sec-Fetch-*` 时回退 Origin/Referer 严格相等校验）。
- `middleware/apiduo_phone_auth_routes.go` — `func init()` 中向 `accessTokenRouteRules` 登记上表全部路由的规则（同包私有 map 可直接写，与 `middleware/apiduo_mcp_routes.go` 现有做法完全一致）。
- `router/apiduo_phone_auth.go` — `func registerApiduoPhoneWechatAuth(g *gin.RouterGroup)` 注册全部路由。
- `service/notify/...` 或复用 `service.NotifyAccountSecurityChange` 与现有企业微信告警：不需要新文件。

**前端**：
- `web/src/features/auth/phone/` 目录（自有新目录）：
  - `api.ts`（调用 `/api/auth/phone/*`，处理 `handleLoginResult`）
  - `phone-code-form.tsx`（登录/注册一体表单：国家码选择器 + 手机号 + 验证码 + 60s 倒计时 + Turnstile widget `action='sms_send'` + 协议勾选 + 「未注册将自动创建账号」提示 + 密码/微信切换入口）
  - `phone-bind-panel.tsx` / `phone-rebind-dialog.tsx`（账号安全页绑定/换绑手机）
  - `phone-password-reset.tsx`（手机号找回密码）
- `web/src/features/auth/wechat/` 目录（自有新目录）：
  - `wechat-sign-in-button.tsx`（微信扫码登录按钮，调 `/api/auth/wechat/qr/start` 后 `window.location.href = authorize_url`）
  - `wechat-callback-page.tsx`（路由 `/sign-in/wechat/callback` 页面组件：抹 URL flow → 调 complete → 登录成功走 `handleLoginResult`；若返回 `next_step: "bind_phone"` 渲染手机号绑定引导，内嵌 `phone-code-form` 的绑定模式）
  - `wechat-bind-panel.tsx`（账号安全页绑定/解绑微信，复用现有 `openOAuthPopup` 或整页跳转模式——**绑定场景推荐 `openOAuthPopup` 或后端整页回调后落回设置页**，为简单一致可用整页跳转：`bind/start` 返回 `authorize_url` 后 `window.location.href` 跳转，微信回调统一回 `/sign-in/wechat/callback?flow=...`，前端 complete 时若 flow 的 intent 是 `bind`，服务端直接完成绑定并返回 `{bound: true}`，前端 toast「绑定成功」并跳回 `/console/personal`！**登录和绑定共用一个回调页 URL 与后端 callback 路由，靠 flow 内的 `intent` 字段分流**，这样微信后台只需配 1 个回调地址就能同时支持登录和绑定！——这个设计大幅简化微信后台配置，强烈推荐！）

#### B. 必须改动的上游文件（精确控制块数与行数，包在 `APIDUO:phone-wechat-auth` 标记块内）

| 上游文件 | 改动内容 | 预计新增块 | 预计新增行 | 为什么不可替代（预算上调理由） |
| --- | --- | --- | --- | --- |
| `model/main.go` | 在 `migrateDB()` 现有 AutoMigrate 调用后加一个 `if err := EnsureUserAuthIdentitySchema(); err != nil { ... }`（`EnsureUserAuthIdentitySchema` 写在自有文件 `model/user_auth_identity.go` 里，内部调 `DB.AutoMigrate(&UserAuthIdentity{}, &SmsSendRecord{})` + MySQL `utf8mb4_bin` collation 幂等校正 + 存量 `users.wechat_id` 幂等回填开关）。只在 master 节点执行（`model/main.go` 现有 `if !common.IsMasterNode { return nil }` 已保证） | 1 | 5 | 表结构迁移只能挂在启动迁移链里 |
| `controller/user.go` | `loginMethodFromContext` 无需改！因为我们所有新登录 handler 在调 `setupLogin` 前 `c.Set("login_method", "phone_sms")` / `"wechat_open"`，而 `loginMethodFromContext` 第一行就读 `c.GetString("login_method")`（`user.go` 里已有此逻辑）！**因此 `controller/user.go` 零改动！** | 0 | 0 | — |
| `service/security_verification.go` | ① `VerificationMethodSMS = "sms"` 常量（1 块，不以 `VerificationScope` 开头，不触发 AST 目录测试）；② 在 `securityVerificationPolicy` 的 `switch scope` **结束之后、`options := make(...)` 循环之前**纯插入 1 个标记块：「若 scope 属于允许短信证明的集合（`AccountBind`/`PasswordSet`/`AccessToken*` 等，排除高敏 `AccountUnbind`/关闭 2FA）且用户绑定了已验证手机号（调自有 `HasActiveMobileIdentity(userID)` 轻量查询——注意 policy 当前只收 `state` 结构体，在块内通过 context 或把 `policy` 调用处查一次结果传入？更干净：`policy` 不改签名，改用 `state` 已有的 `UserID` 字段直接调 `model.CountActiveMobileIdentity(state.UserID)`！`UserVerificationState` 本来就有 `UserID` 字段！）且 `methods` 中尚未含 `two_fa`/`passkey` 可用项时，`methods = append(methods, VerificationMethodSMS)`」——原有 `methods` 里即使 fallback 出了 `"oauth"` 也无妨，`GetVerificationRequirements` 会自动把无 OAuth 绑定的 `"oauth"` 标为不可用，而 `"sms"` 在下方循环里默认生成 `Available:true`，从而通过 `RequireVerificationMethod`！③ `AccountBindingContext` 加 `Phone` 字段（1 块）+ `AccountBind` case 加 `"mobile"` 分支（1 块）。`VerificationInput` 与 `VerifySecurityInput` 不动（短信 step-up 走自有 `/api/auth/step-up/sms/code` 与 `/verify` 调 `CompleteSecurityVerification`；已核实 `service/auth_token.go` 的 `IssueSecurityProof` 对 `method` 只校验非空、无硬编码白名单，故 `auth_token.go` 也零改动）。**完全不需要改 `model/login_verification.go` 和 `service/auth_token.go`！** | 4 | ~32 | Step-up 方法枚举、策略判断与 proof Context 归一化逻辑集中在此文件，属不可替代挂点 |
| `model/account_security.go` | 用户解绑旧 OAuth 时「最后一个登录方式」判断在 `UnbindUserOAuthForSession`（本文件第 86–108 行），在 `if !hasLogin {` 块内 `return ErrLastLoginMethod` 之前纯插入 3 行：`if hasActiveUserIdentityWithTx(tx, current.Id) { return nil }`（实际删除前需先 `tx.Delete(&binding)`，所以写成 `if !hasLogin && hasActiveUserIdentityWithTx(tx, current.Id) { hasLogin = true }` 放在 `if !hasLogin {` **之前**，不改上游任何行） | 1 | ~3 | 防止「只有手机号登录的用户解绑旧 GitHub 后误报 `ErrLastLoginMethod`」（`UnbindUserOAuthForSession` 已锁 user 行，同事务统计无并发问题） |
| `web/src/features/system-settings/site/section-registry.tsx` | 1 个 import 标记块（2 行）+ 1 个 `SITE_SECTIONS` 数组项标记块（`{ id: 'phone-wechat-auth', titleKey: 'Phone & WeChat Sign-in', build: () => <PhoneWechatAuthSection /> }`，6 行） | 2 | ~8 | 遵守项目「设置页须在 `site/section-registry.tsx` 与 `marks.ts` 登记」硬约束 |
| `middleware/access_token_routes.go` | **不需要改**！在自有 `middleware/apiduo_phone_auth_routes.go` 的 `init()` 写 `accessTokenRouteRules[...] = ...` 即可（同 package，私有变量可直接赋值，且 `access_token_scope_test.go` 检查 `declared[key] == 1` 时 `AccessTokenRouteRuleKeys()` 返回的正是这个 map 的 keys，完全兼容！） | 0 | 0 | — |
| `router/access_token_scope_test.go` | **不需要改**！因为没有任何路由放进 `accessTokenExemptRoutes`（全部非 exempt 路由都在 `accessTokenRouteRules` 里恰好声明 1 次；handler 内部自己再校验会话/PAT） | 0 | 0 | — |
| `controller/option.go` / `model/option.go` | 后台「认证设置」读取/保存新配置：**复用 `option` 表但自己写 Root 专用接口** `GET/PUT /api/auth/admin/settings`（放在 `/api/auth/admin/*` 下，`middleware.RootAuth()` + `accessTokenSessionRule`），内部用 `model.MutateOption` 写 option 表 + 更新自有 settings 缓存，**完全不碰 `model/option.go` 的 OptionMap 大 switch 与 `controller/option.go`！** | 0 | 0 | 避免上游 option 文件合并冲突 |
| `controller/misc.go`（`/api/status`） | `/api/status` 需下发公开非敏感开关给前端渲染入口（`mobile_login_enabled`、`mobile_register_enabled`、`wechat_open_login_enabled`）。**替代方案（零改 misc.go）**：提供公开 `GET /api/auth/capabilities` 返回 `{mobile_login, mobile_register, auto_register, wechat_open_login, password_login, turnstile_site_key, sms_cooldown}`，前端自有登录组件用这个接口（React Query `staleTime: 30s`），**不改上游 `controller/misc.go`**！ | 0 | 0 | 彻底避开 `/api/status` 合并冲突 |
| 前端 `web/src/features/auth/sign-in/components/user-auth-form.tsx`（上游文件） | 如果直接改它挂手机 tab 会产生上游冲突。**替代方案**：自有 `web/src/features/apiduo-login/index.tsx`（apiduo 自有文件）当前渲染 `<UserAuthForm redirectTo={redirect} />`。改为在 `apiduo-login/` 下新建自有组件 `ApiduoAuthPanel`（内部根据 `capabilities` 渲染 Tabs：`手机登录`（自有 `PhoneCodeForm`）/ `账号密码`（**直接复用渲染现有 `<UserAuthForm redirectTo={redirect} />`，一行包进来不修改它**）+ 底部第三方图标行渲染 `<WeChatSignInButton />` 和现有 OAuth 按钮），让 `apiduo-login/index.tsx` 改一行引用 `<ApiduoAuthPanel>`（它自有，0 预算）；非 `apiduo-login` 皮肤的默认 `/sign-in` 页面若要支持手机登录，才需在 `user-auth-form.tsx` 加一个 `APIDUO` 块（估 1 块 ~15 行），**或者首版手机登录只在 `ApiduoSignIn` 皮肤开启**（先确认站点用的哪个皮肤——`ApiduoSignIn` 是 apiduo 站点当前使用的登录组件，所以默认皮肤那处可以二期再做或只做最小挂点）。 | 0（首版只改自有 `apiduo-login`）或 1 | 0 或 ~15 | — |

**上游合并面增量汇总（按推荐的「首版只挂 `ApiduoSignIn` 自有皮肤 + 自建 `/api/auth/admin/settings` + `/api/auth/capabilities`」方案）**：
- 上游文件数（files）：涉及 **4 个上游文件**——`model/main.go`、`service/security_verification.go`、`model/account_security.go`、`web/src/features/system-settings/site/section-registry.tsx`（`marks.ts` 是自有文件不计）= 当前 485 → 预计 **489**（若需在默认皮肤 `user-auth-form.tsx` 挂手机 Tab 再 +1 文件、+1 块 ~15 行）。
- 标记块数（blocks）：`model/main.go` 1 + `security_verification.go` 4 + `account_security.go` 1 + `section-registry.tsx` 2 = **8 块**（当前 2429 → 预计 **2437**）。
- 新增行（added）：约 **+50～60 行**（当前 28287 → 预计 **28347**）。
- 删除上游行（deleted）：**目标 0 行**（全部标记块均以纯插入方式加在完整语句/字段之后，不替换上游原有行；`securityVerificationPolicy` 的补充逻辑插在 fallback 之后，不碰原 `if` 行）。具体以实现后 `go run ./tools/markercheck -cost` 实际输出为准填写预算，此处为上限预估。

> **预算与 PAT 规则测试补充确认**：所有 `/api/auth/*` 路由的 `accessTokenRouteRules` 条目放在自有文件 `middleware/apiduo_phone_auth_routes.go` 的 `init()` 中赋值（同 `package middleware`，与 `middleware/apiduo_mcp_routes.go` 写法一致），handler 内部通过 `GetSessionAuthIdentity` / `PhoneSessionOnlyGuard` 自行拦截 PAT 与 legacy token；`access_token_scope_test.go` 的 `AccessTokenRouteRules` 恰好声明 1 次断言、exempt 名单断言、以及 `VerificationScope*` AST 目录断言均可全部满足且零改测试文件。

> **预算纪律落实**：`.apiduo/merge-budget.txt` 四个数字当前是 `485 / 2429 / 28287 / 8902`（2026-12-29），规则是只降不升，因此实施完成跑 `go run ./tools/markercheck -cost` 确认实际值后，必须人工在 `.apiduo/merge-budget.txt` 里追加注释说明上述 4 个上游文件（迁移挂点 `model/main.go`、step-up 策略与 proof 绑定 `service/security_verification.go`、解绑最后登录方式保护 `model/account_security.go`、设置页注册表 `site/section-registry.tsx`）的不可替代原因并填写四个新数字（不能直接盲跑 `-update` 把别的脏改动也吃进去——跑前先确认工作区只有本功能的标记改动，注意当前工作区有其他未提交文件如 `controller/channel_authz.go` 等，实施前注意隔离或确认它们是否已在上游基线内）。

#### C. 后台设置页与 i18n 红线

- **后台设置页红线（已核实文件归属）**：项目硬约束「后台设置页须在 `site/section-registry.tsx` + `apiduo-marks/marks.ts` 登记」。
  - 实测 `web/src/features/system-settings/site/section-registry.tsx` 是**上游文件**（现有 apiduo 的 Coding Plan、广场设置等 section 也都在里面用 `APIDUO:<feature>` 标记块注册），而 `web/src/features/apiduo-marks/marks.ts` 是**自有文件**（直接改，0 预算）。
  - 落法：新建自有 section 组件 `web/src/features/system-settings/site/phone-wechat-auth-section.tsx`（自有文件，通过自有接口 `GET/PUT /api/auth/admin/settings` 读写，不依赖 `SiteSettings` 透传字段——**这点很重要**：`section-registry.tsx` 的 `build(settings: SiteSettings)` 只传上游 `SiteSettings` 里已有的字段，如果把新配置塞进 `SiteSettings` 又要改上游 `types.ts` 和表单映射！让新 section 组件自己用 `useQuery` 拉 `/api/auth/admin/settings`，`build: () => <PhoneWechatAuthSection />` 忽略入参即可彻底绕开 `types.ts`）。
  - 在 `section-registry.tsx` 加 2 个标记块（import 1 块 + `SITE_SECTIONS` 数组项 1 块，共 ~8 行），在自有 `marks.ts` 按现有格式登记 `phone-wechat-auth` 对应关系。权限用 `RootAuth`（`minRole: RootUser`）。
- **i18n 红线**：所有 apiduo 新文案**只进 `web/src/i18n/apiduo/{en,zh,zh-TW,fr,ru,ja,vi}.json`**（这 7 个文件都是自有文件，`load-locale.ts` 在加载时合并 `apiduo/<lang>.json` 覆盖 `locales/<lang>.json`，普通 `t('English source key')` 就能直接读到 apiduo overlay 的翻译，**不需要 `useMcpCopy`**！`useMcpCopy` 只是给 `mcp.` 前缀用的；测试 `apiduo-locales.test.ts` 断言 7 语言键集合一致、en value = key，遵守即可）。**绝不往 `web/src/i18n/locales/*.json` 加新 key**。
- 后端返回前端的 Web 控制台消息：按 AGENTS.md 规范用 `common.NewMessage` / `common.ApiErrorT` / `common.ApiSuccessT`（英文源文本作 key，**且该 key 要加进 7 个 `web/src/i18n/apiduo/*.json`**，前端会翻译后端 message）。发给 AI 客户端或短信通知的文本不走 Web 控制台翻译（短信模板由云厂商固定报备）。

---

## 9. OWASP ASVS 5.0.0 条款映射（实施与验收对照表）

按项目 `AGENTS.md` 要求，凡涉及认证流程必须引用具体 ASVS 版本与需求 ID，并说明验证方式。

| 控制域 | ASVS 5.0.0 需求 ID | 本方案落地措施 | 验证测试 |
| --- | --- | --- | --- |
| 认证路径一致性与文档 | `v5.0.0-6.1.3`, `v5.0.0-6.3.4` | 本文档统一列出全部认证路径（密码、手机 OTP、微信、GitHub/OIDC 等）与强度；所有登录出口汇聚 `setupLogin` → `StartLoginVerification` → `CreateLoginSession(AtAuthVersion)`，保证 TOTP/Passkey 对所有新登录方式一视同仁 | 单测：手机号登录、微信登录对开启 2FA 用户均返回 `LoginChallenge`，不能直接拿到 access_token |
| 防暴力破解与防账号锁定滥用 | `v5.0.0-6.1.1`, `v5.0.0-6.3.1` | 文档化六层限流；锁定只锁「验证码 flow/号码登录尝试」不锁账号本身（避免攻击者故意输错 5 次把受害者手机号永久锁死无法登录——**防恶意锁定 DoS**：锁定仅持续 1h，且不影响密码/微信登录） | 限流矩阵测试（含并发 50 goroutine 同时请求同一号码，断言成功发送次数严格 ≤ 配额） |
| MFA 强度 | `v5.0.0-6.3.3` | 提供 TOTP 与 Passkey 作为非 SMS 强因子；L2 高敏操作强制 step-up；明确记录「SMS 单因子不作为唯一高敏凭证」的安全决策 | `StartLoginVerification` 回归 + step-up policy 单测 |
| 防用户枚举 | `v5.0.0-6.3.8` | 发码接口对未注册/已注册/封禁返回相同结构与消息（封禁静默分支带随机延迟）；仅在验证 OTP 通过后才区分登录/注册 | 对比已注册/未注册/封禁三种号码的 HTTP 状态码、响应体字段集合、近似耗时分布 |
| 找回密码不绕过 MFA | `v5.0.0-6.4.3` | 有 TOTP/Passkey 的账号短信重置密码时必须额外验证 TOTP/Passkey；重置后不自动登录；重置后 `AuthVersion+1` 且 `RevokeAllUserSessions` | 开启 2FA 账号无 twofa_code 重置返回 403/专用错误 |
| OTP 一次性 | `v5.0.0-6.5.1` | DB `auth_flows.consumed_at` + `ConsumeAuthFlow` / 行锁 CAS 原子消费，并发 20 个相同正确码请求只有 1 个成功 | 并发回放测试（三库矩阵：SQLite + 临时 MySQL + 临时 PG） |
| 低熵秘密存储 | `v5.0.0-6.5.2` | 自管验证码使用 `common.HashAccountPassword`（argon2id，随机盐）哈希后存 DB payload；Redis 与日志零明文码；`common/verification.go` 不被新代码引用 | 扫描 DB/Redis/日志断言不含明文测试码 `654321` |
| OTP CSPRNG 生成 | `v5.0.0-6.5.3` | `crypto/rand` 拒绝采样生成 6 位数字（不用 `math/rand`、不用 UUID 截取 hex） | 代码审查 + 字符集单测（10 万次抽样只含 `0-9` 且定长 6 位） |
| OTP 熵与有效期 | `v5.0.0-6.5.4`, `v5.0.0-6.5.5` | 6 位数字（ASVS 明确认可）；TTL 300s（<600s 上限）；过期后 `expires_at` 判失效 | 过期边界测试（用 `synctest` 或注入时钟推进 301s） |
| PSTN 风险告知与替代 | `v5.0.0-6.6.1` | 前端手机登录区固定展示「短信验证码存在被截获风险，建议开启二次验证或 Passkey」提示，并提供 Passkey/TOTP 入口与引导绑定 | UI 文案检查 + i18n 7 语测试 |
| OOB 绑定原始请求与防爆破 | `v5.0.0-6.6.2`, `v5.0.0-6.6.3` | `Purpose` + `UserId`/`SessionId` + `context_hash`/`phone` 全部绑定在 flow 内；confirm 接口不接收可替换的手机号参数；错 5 次锁 flow、1h 错 15 次锁号码 | 跨 scene 混用、跨 session 使用、篡改手机号、错 5 次后输对码等攻击用例 |
| 多 IdP 命名空间隔离 | `v5.0.0-6.8.1` | 唯一键为 `(provider, app_id, subject)`，微信标识绑定 `AppID` 与 `UnionNamespace`，openid 列强制大小写敏感 collation（`utf8mb4_bin`） | 构造两个不同 AppID 下相同 openid、同 AppID 仅大小写不同的 openid 测试不串号（MySQL 必测） |
| OAuth 防 CSRF 与回调安全 | `v5.0.0-10.2.1` | 微信虽不支持 PKCE，采用「`state`（flowToken）+ HttpOnly Cookie `new_api_wx_flow` 双因子绑定发起浏览器 + 一次性消费 + `SessionCookieOriginGuard` 保护的 POST complete」，杜绝 Login CSRF | Login CSRF 攻击复现测试：A 浏览器发起拿到回调链接，B 浏览器（无 A 的 flow Cookie）打开/提交 → 必须 403 且 B 不被登录 |
| Cookie 安全属性 | `v5.0.0-3.3.1`, `3.3.2`, `3.3.3`, `3.3.4` | 生产 `SESSION_COOKIE_SECURE=true`；`new_api_wx_flow` 设 `HttpOnly; Secure; SameSite=Lax; Path=/api/auth/wechat; Max-Age=300`（Lax 是跨站回调顶级导航所必需，且它本身不是会话凭证，只是流程绑定秘密，单独一个最小 Path 作用域——对应 `3.3.2` 按用途设置 SameSite；不共享给其它主机，无需 Domain；Refresh Cookie 沿用现有配置） | 断言 `Set-Cookie` 属性、生产配置启动自检告警 |
| CSRF 与 HTTP 方法 | `v5.0.0-3.5.1`, `3.5.2`, `3.5.3` | 状态变更一律 POST/PUT；自有 `AuthJSONOriginGuard` 强制 `Content-Type: application/json` + Origin/Referer/`Sec-Fetch-Site` 白名单；refresh/logout 保留上游 Guard | `text/plain` form POST 返回 415/403；恶意 Origin 返回 403；GET 访问状态变更端点返回 404/405 |
| 防开放重定向 | `v5.0.0-3.7.2` | 登录后跳转只接受同源路径：复用前端 `sanitizeAuthRedirect`（拒绝 `//`、反斜杠、跨 origin），后端 callback 302 的目标固定拼接本站前端路由 `/sign-in/wechat/callback`，redirect 目标存 flow 内并在 complete 后由前端经 `sanitizeAuthRedirect` 校验 | `redirect=https://evil.com`、`//evil.com`、`/\evil.com` 测试全部被归一化为默认页 |
| 真实客户端 IP | `v5.0.0-15.3.4` | 生产上线检查单强制显式配置 `TRUSTED_PROXIES` 为 nginx 真实出口 IP/CIDR，容器端口只绑 `127.0.0.1`；上线脚本检查 `TRUSTED_PROXIES` 非空非 `none`（同机 nginx 反代场景） | 伪造 `X-Forwarded-For` 从不同来源 IP 发请求测试限流不绕过 |
| 外呼安全（SSRF/重定向/超时） | `v5.0.0-15.3.2` | 微信与短信 HTTP client 固定域名常量、`Timeout` ≤5–8s、`CheckRedirect` 拒绝跳转、`io.LimitReader` 限制响应体大小、日志对 `access_token`/`code`/`secret` 脱敏 | mock server 返回 302 到内网地址，断言客户端不跟随 |
| 审计日志脱敏 | OWASP Authentication Cheat Sheet / 项目 AGENTS.md | 登录成功沿用 `recordLoginAudit`（`login_method` 为 `phone_sms`/`wechat_open`）；新增失败安全事件写审计表但只记掩码手机号、错误类别、provider RequestId，**严禁记录密码、短信码、微信 code、openid 完整串、access_token、refresh_token、session secret**；IP 记录尊重 `record_ip_log` 三态语义（`RecordsIP()`） | 审计表 `content`/`params`/`other` 全文检索敏感值断言为空 |

---

## 10. 前端交互与产品细节（提升转化率的成熟做法）

1. **登录页默认 Tab：手机号登录**（当 `mobile_login` 开启时排第一并默认选中；微信二维码/按钮紧随其后）。
2. **手机验证码表单**：
   - 输入框 `type="tel" inputMode="numeric" autoComplete="tel"`（验证码框 `inputMode="numeric" autoComplete="one-time-code"`，iOS 短信自动填充免手输！**注意安全性**：`autocomplete="one-time-code"` 是 Apple 官方推荐的安全标准，不影响安全，只用验证码自动填充）。
   - 手机号输入框允许粘贴、允许输入空格自动格式化（如 `138 0013 8000`），提交前规范化。
   - 发送按钮倒计时禁用，文案 `60s 后可重发`；收到 429 时读取响应里的 `retry_after` 校准倒计时（用户刷新页面后倒计时也不丢——发码接口或 capabilities 可返回当前号码剩余冷却，或者发码 429 时前端同步倒计时）。
   - 协议勾选：**默认不勾选**，旁边固定文案「登录即代表同意《用户协议》和《隐私政策》」（注意：文案写「勾选即代表同意」就必须真的勾选了才放行；后端强制校验 `agreed == true`，未勾选点击登录按钮给出明确提示而不是直接静默发码）。
3. **微信入口**：
   - PC 端：按钮文案「微信扫码登录」，点击整页跳转微信授权（页面顶部显示「正在跳转微信安全登录…」与「若长时间未跳转请点击这里」手动链接，防 `window.location` 被拦截后用户干等）。
   - 微信内置浏览器（通过 UA 含 `MicroMessenger` 判断，纯 UI 展示优化，安全判断不靠 UA）：若配置了公众号网页授权则显示「微信一键登录」，否则**默认直接展示手机号验证码登录**，不显示扫不了的二维码！
4. **2FA / Passkey 挑战页**：完全复用现有 `handleLoginResult` 与 `/sign-in` 的 2FA 验证组件，新登录方式不需要写任何新 2FA 页面。
5. **账号安全页（`/console/personal` 或现有安全设置 tab）**：
   - 「绑定手机号」卡片：显示 `138****8000（已验证）` 或「未绑定」；提供「绑定 / 更换」按钮，弹窗内嵌 step-up 验证（复用现有 `SecureVerification` 组件拉 `/api/verify/methods` 获取可用方法——加 `sms` 后前端 step-up 组件需能渲染短信验证码输入框，这是**前端唯一需要碰的上游 step-up UI 组件点**：`web/src/features/auth/secure-verification/` 下渲染 method 列表的地方加一个 `method === 'sms'` 分支，包 `APIDUO:phone-wechat-auth` 标记块，预计 1–2 块 ~20 行，需补进 §8.4 的预算估算！若不想到上游组件加分支，也可以在绑定弹窗里用**我们自己写的 step-up 验证弹窗**调 `/api/verify/methods` + `/api/verify`（TOTP/Passkey/Password 直接复用现有 `secure-verification/api.ts` 的 API 函数，不复制 UI 组件）+ 自有 `sms` 按钮调 `/api/auth/step-up/*`。**推荐后者：在自有 `phone-auth` 目录写 `PhoneStepUpDialog` 复用上游 `api.ts` 纯函数，0 上游 UI 组件改动！**）。
   - 「微信」卡片：显示「已绑定微信（昵称）」或「绑定微信」，解绑按钮在未满足其他登录方式时禁用并提示「至少保留一种登录方式」。

---

## 11. 分期实施计划与外部资质并行清单

### 11.0 第 0 天立刻启动的外部资质（最长关键路径，不写一行代码也要今天做）

| 事项 | 主体要求 | 周期预估 | 操作入口与注意事项 |
| --- | --- | --- | --- |
| **微信开放平台账号注册 + 开发者资质认证** | 企业主体（营业执照、对公银行账户/法人微信验证） | 账号注册即时；开发者资质认证审核 1–3 工作日（认证费 300 元/年） | `open.weixin.qq.com`。主体名称需与后续备案、业务资质尽量一致 |
| **创建「网站应用」并申请「微信登录」能力** | 已认证开放平台账号 + 已 ICP 备案域名（备案主体与开放平台主体一致通过率最高） | 官方口径 **1–7 个工作日**（复杂情况更久） | 提交应用官网（首页要有实质产品内容、用户协议、隐私政策、备案号页脚、联系方式，否则易驳回）；授权回调域先只填主站域名（如 `apiduo.cn`，每月最多改 5 次）；确认「微信登录」能力状态为已开通（注意新应用页面上「微信登录 限 100 次/天」字样需核实是审核未发布额度还是通用说明，网站应用审核通过后以平台实际配额为准，上线前用非管理员测试微信号实测确认无 100 次限制） |
| **短信通道二选一（或双保险）** | — | — | — |
| 路径 A（快，当天可用）：开通阿里云号码认证·「短信认证」 | **个人实名或企业实名阿里云账号均可** | **当天开通当天用**，无需等签名报备 | 号码认证服务控制台开通「短信认证」，领取赠送签名与 5 类预置模板 Code；创建**最小权限 RAM 用户**（仅授权 `dypns:SendSmsVerifyCode` 与 `dypns:CheckSmsVerifyCode`），生成 AK 写入服务器 `.env`；购买小额套餐包或开后付费（设阿里云账户级**消费限额/余额告警**防黑产刷穿云账户！） |
| 路径 B（长期品牌短信，可发自定义安全通知）：申请传统短信服务签名+模板 | **必须企业实名**（或他用企业资质+授权书） | 平台审核数小时 + **运营商实名报备平均 5–10 个工作日（建议预留 15 个工作日）** | 阿里云/腾讯云短信控制台；签名来源选「企事业单位全称或含地域的连续简称」（**不要**选已下线的「已备案网站/公众号名」），简称需连续不跳字（例：公司全称 `北京某某科技有限公司` → 简称含地域如 `北京某某科技`，注意长度 ≤18 字符）；提交后每天用移动/联通/电信三网测试号少量发送推动子端口报备验证；**即使控制台显示「报备成功」也不代表所有子端口就绪，上线初期必须监控 `PORT_NOT_REGISTERED` 错误码占比，必要时自动切换到路径 A 通道兜底**！ |

> **双通道自动降级（强烈推荐 P2 加，架构上很简单）**：`Provider` 配主备（例如主用 `aliyun_dysms` 品牌签名【apiduo】，当错误码属于 `PORT_NOT_REGISTERED` / 运营商拦截 / 通道超时率 > 30% 时，自动降级到 `aliyun_pnvs` 备用通道发码并告警运维），既保住了用户收到品牌短信的体验，又彻底解决运营商报备期间或局部通道故障导致的登录瘫痪。

### 11.1 代码分期（按依赖关系与可独立上线性划分）

| 阶段 | 内容 | 依赖外部资质？ | 出口判据（验收标准） |
| --- | --- | --- | --- |
| **P0：安全前置补齐**（0.5–1 天） | ① 生产 `.env` 核查/固化 `SESSION_COOKIE_SECURE=true`、`TRUSTED_PROXIES` 显式配置、`MEMORY_CACHE_ENABLED=true`、Redis 正常；② 确认 `Turnstile` 站点密钥已配置且前后端域名匹配；③ 备份数据库（迁移前快照），确认迁移只在 master 执行（`model/main.go` 已内置 `IsMasterNode` 保护）；④ 修不修 `common/verification.go` 单机 map 问题：**建议顺手把邮箱验证码也迁到 Redis/DB 或至少修容量与多实例问题**（独立 PR，不阻塞本方案） | 否 | 预检脚本全绿；伪造 `X-Forwarded-For` 不影响 `ClientIP()`；生产短信 mock 开关强制失效 |
| **P1：手机号验证码登录/注册 + 绑定/换绑 + 基础安全页**（4–6 人日） | 建 2 张新表 + 回填开关；阿里云 PNVS（或自管码）Provider；六层 Redis Lua 限流 + Turnstile 强制校验；手机号登录/自动注册（走 `setupLogin`）；绑定/换绑手机（step-up proof + 24h 双保险 + `AdvanceCurrentSessionToUserVersion` 保当前会话）；`sms` step-up 方法与纯手机用户防锁死适配；`AuthJSONOriginGuard` + PAT 路由规则 init 登记；`ApiduoSignIn` 默认手机 Tab + `registration-availability.ts` 与 `sign-up-guard.tsx` 接入 `mobile_register`；账号安全页绑定面板；自有后台「手机号/微信登录设置」section 并登记 registry/marks；7 语 `apiduo/*.json` 文案；完整单测/三库测试 | 仅需阿里云 PNVS（当天可开，联调前就能好）；先用非生产 mock 单测并行开发 | 见 §12 验收清单中手机部分全部通过；`go run ./tools/markercheck` 与 `-cost` 在核准预算内通过；`router/access_token_scope_test.go` 全绿；`apiduo-locales.test.ts` 全绿 |
| **P2：手机号找回密码 + 微信开放平台扫码登录**（微信资质到位后 3–4 人日，不含等待时间） | 手机号找回密码（有 2FA 强制二验、不自动登录、踢全会话）；微信网站应用 `qrconnect`（整页 302 + `new_api_wx_flow` Cookie + 回调 + 前端 complete 消 Login CSRF）；新微信引导绑手机号（`next_ticket` + 三分支建号/绑定/登录）；已登录用户绑定/解绑微信；`user_auth_identities` 幂等回填存量 `users.wechat_id`；unionid 同命名空间跨端补绑（若后续接公众号 H5）；防 Login CSRF 攻击测试 | 手机号找回不依赖；微信需开放平台网站应用审核通过 + 回调域配置完成 | 见 §12 微信部分全部通过；A 发起 B 浏览器打开回调不能登录；跨 AppID 同 openid 不串号 |
| **P3：体验增强与加固（按需）**（3–5 人日） | 运营商 H5 一键登录（微信外手机浏览器蜂窝网络下，用阿里云 PNVS `GetAuthToken` + `GetPhoneWithToken` 做 H5 本机号码一键登录，Wi-Fi/取号失败无感回落短信验证码）；公众号 `snsapi_base` 微信内静默授权（配合 unionid）；PC 内嵌 `wxLogin.js` 二维码面板（若想要页内扫码不跳转）；主备短信通道自动切换；被动式风险提醒（异地/新设备登录邮件通知）；Apple 登录（iOS App 需要时） | 按对应能力申请 | 弱网/Wi-Fi/蜂窝切换下 100% 可回退短信登录，不出现死循环或重复建号 |

**为什么 P1 不引入外部 IDaaS（Authing/Logto/Supabase Auth）也不做独立身份微服务？**
- 本项目认证与 `AuthVersion`、会话表、`Quota`、分组、邀请返利、PAT scope、Coding Plan Gate 深度耦合，引入外部 IdP 只是把「身份验证」外包出去，账号落库、绑定、会话签发、额度发放照样得自己写桥接层，反而多一层网络故障点与数据合规面（手机号属于敏感个人信息，境内业务存境外 SaaS 还涉及跨境合规问题）。**基于现有 `AuthFlow` + `setupLogin` + `security_verification` 自建身份扩展层，是本仓库成本最低、回归面最小、可控性最强的路线。**

---

## 12. 测试矩阵与验收判据（上线前必须全绿）

### 12.1 功能与并发（三库矩阵：SQLite + 临时 MySQL 8 + 临时 PG 17；用独立临时容器，不动 `deploy/local`/`apiduo_local`）

1. **手机号注册/登录闭环**：
   - 新手机号发码 → 验码（`agreed=true`）→ 建号成功（`users` 与 `user_auth_identities` 同事务落库，`username` 不含手机号）→ 登录态可用 → 自动创建默认 Token（若 `GenerateDefaultToken` 开启——注意确认新手机注册是否也需要默认 Token，逻辑与 `Register` 保持一致）。
   - 老手机号发码 → 验码 → 直接登录原账号，**不新建 user**。
   - 并发 10 个请求拿**同一个正确验证码**同时验码 → **恰好 1 个成功**，其余 9 个返回已失效（绝不出现 10 个并发各自查到 `consumed_at IS NULL` 然后都建号或都登录的问题）。
   - 并发 10 个请求用**同一个手机号不同验证码 flow（极限模拟）**或同一 flow 建号 → 唯一索引 `uk` 兜底，只有 1 个手机号 identity 生效，`users` 不产生垃圾孤儿行（建号与 identity 插入必须在同一 DB 事务，插入 identity 撞唯一键时整个 user 插入回滚！）。
2. **2FA 不被绕过**：账号开启 TOTP 后，手机号验证码登录、微信扫码登录均返回 challenge，直接调用 session 接口未带二验 flow 不能拿 token；完成 TOTP 后正常登录。
3. **绑定 / 换绑 / 解绑**：
   - 绑定手机号后，**当前设备会话依然有效且 token 正常轮换**，**另一台设备的旧会话立即 401**（验证 `AuthVersion+1` + `AdvanceCurrentSessionToUserVersion` 配合正确）。
   - 换绑成功后：旧手机号发码验码 → 提示未注册（若允许自动注册，注意：**旧手机号被换绑释放后，原主之外的任何人拿到旧号能注册新号，但不能登进换绑前的账号**——测试验证旧号登录进的是新号或提示未注册，**绝不能登回原账号**！）。
   - 换绑 24h 规则：绑定不足 24h 的新手机号用于找回密码 → 拒绝；新登录（会话不足 24h）且无密码/TOTP 的用户立即换绑 → 拒绝并提示需等待或验证密码。
   - 解绑保护：账号只有手机号一种登录方式时解绑手机号 → 返回 `ErrLastLoginMethod`；账号只有「已关闭的全局密码登录开关下的密码」+ 手机号时，解绑手机号按 `PasswordLoginEnabled` 实时判断（开关关了就不能把密码算作可用登录方式，测试覆盖 `security_account_test.go` 里已有的 `disabled password` 场景）。
4. **微信流程**：
   - 已绑微信扫码 → 直接登录对应 user（不经过手机号页）。
   - 未绑微信扫码 → 返回 `next_step=bind_phone`，不创建任何 `users` 行 → 输手机号验证码：① 手机号无账号且允许注册 → 一个 user 同时有 mobile + wechat identity；② 手机号已有账号 A 且 A 未绑其他 `wechat_open` → 微信绑到 A 并登录 A（若 A 有 2FA 则进入 2FA 挑战）；③ A 已绑其他微信 → 拒绝并提示去账号安全页处理。
   - `next_ticket` 只能使用一次，过期（10 min）失效。
   - 同一微信换 `openid`（模拟另一个 AppID 下 `wechat_mp` 同 `unionid` 同 `UnionNamespace`）→ 正确归并到同一 `user_id` 并补写新行；不同 `UnionNamespace` 下相同 `unionid` → **不**归并。
5. **MySQL 大小写敏感测试**：插入 `Subject="AbC_openid"` 与 `"abc_openid"` 两个不同微信身份 → 必须能同时存在且各自查到各自的 user（证明 collation 校正生效）。

### 12.2 安全负向测试（攻击者视角）

- **Login CSRF**：浏览器 A `qr/start` 拿 Cookie → 完成微信授权拿到 `callback?code&state` URL（或 flow）→ 用干净 Cookie 罐的浏览器 B 请求 `complete`（带 A 的 flow_token，无 A 的 Cookie）→ **必须 403，B 的 Cookie 不被写入会话**。
- **CSRF（跨站请求伪造）**：从 `Origin: https://evil.com` POST `/api/auth/phone/verify`（带合法会话 Cookie）→ 403；`Content-Type: text/plain` POST → 415 或 403；`Sec-Fetch-Site: cross-site` → 403。
- **PAT / legacy token 调用绑定解绑**：用带 `account_security:write` scope 的 PAT、不带 scope 的 PAT、以及 `users.access_token` legacy token 分别调 `GET /api/auth/identities`、`phone/bind`、`identities/unbind`、`wechat/bind/start` → **全部 401/403**（`AUTH_SESSION_REQUIRED`）。
- **短信轰炸与刷量**：并发 100 请求同一号码 → 只有 1 条真正调用 provider mock（其余 429 冷却中），mock 计数器严格为 1；切换不同 `scene`（login / password_reset）并发请求同一号码 → **仍然总共只发 1 条**（验证号码级共享冷却未被 scene 绕过）；伪造 `X-Forwarded-For` 轮换 IP → IP 限流不被绕过（`TRUSTED_PROXIES=none` 测试）。
- **验证码跨场景 / 跨会话重放**：`scene=login` 拿到的码用于 `phone/bind` 或 `password/reset` → 失败；用户 A 会话下生成的 bind flow，用用户 B 的会话 Cookie 去 confirm → 失败。
- **爆破锁定**：同一 flow 错 5 次（第 5 次就是正确码也失败！）→ 第 6 次输正确码 → 失败；反复重发新码 → 1h 内累计错 15 次后，即使新发的码正确也拒绝登录（锁定 1h）。
- **敏感信息泄露检查**：遍历上述所有成功与失败响应体、服务端日志输出、数据库 `auth_flows.payload`（自管码模式下应为 argon2id 哈希）、`audit_logs` 表内容、ClickHouse `logs` → 全文 grep 测试验证码、完整手机号（除明确授权的查询场景外）、微信 `code` / `access_token` → **零命中**。确认 `TurnstileCheckEnabled=false` 时发码接口依然拒绝（强制防刷不被全局开关关掉）。
- **mock 通道生产禁用**：生产环境变量（如 `ENV=production` 或显式生产判定）下配置 `SMS_PROVIDER=mock` → 服务启动拒绝或发码返回 503 并打 CRITICAL 告警，绝不发出固定码 `123456` 让人登录。

---

## 13. 上线与回滚方案（贴合 apiduo 部署纪律）

1. **迁移纪律**：新表 `user_auth_identities`、`sms_send_records` 结构简单、无外键依赖大表，首次创建在 MySQL 上是毫秒级 `CREATE TABLE`；存量 `users.wechat_id` 回填采用**幂等 `INSERT ... ON CONFLICT DO NOTHING`（GORM `clause.OnConflict{DoNothing: true}`）分批（每批 500 行）**在 master 迁移阶段执行（若 `users` 表几十万行，微信已绑用户通常不多，几千行内 <1s；若超过 10 万行，回填放到后台异步分批任务，登录查询时对新未回填的 `wechat_id` 做 lazy fallback 查一次旧列——**首版回填放后台异步懒加载兜底最稳，不拖慢启动迁移**）。
2. **发布顺序**（遵守硬约束：apiduo.cn `up -d --no-deps apiduo-cn`；迁移只在 master；jieapi.com 禁 stop-then-up）：
   - Step 1：先部署「功能开关全关」的新版本（`MobileLoginEnabled=false`、`WeChatOpenLoginEnabled=false`）。开关关闭时所有新接口返回 404/403 业务禁用，前端不渲染入口，零外部影响；master 自动建好 3 张新表（空表，无风险）。
   - Step 2：配置服务器 `.env`（RAM AK / 微信 AppSecret），后台开启手机号登录（先开给内部测试白名单？——**加一个运营友好的灰度开关 `MobileLoginAllowlistPhones` 仅限管理员后台配置的测试号码列表，非空时只有列表内手机号能发码/登录**，用于生产灰度验证真实短信送达率与三网报备情况，验证通过后清空列表全量开放！这个开关成本极低、上线安全感极强，强烈推荐加上）。
   - Step 3：观察 24 小时灰度指标：短信发送成功率（按三网分开看）、平均到达时长（云厂商回执）、`PORT_NOT_REGISTERED` / 拦截错误率、发码限流拦截率、登录成功率、单用户建号分布。稳定后清空灰度白名单全量开放。
   - Step 4：微信开放平台 AppID/Secret 审核到位后，配授权回调域 → 用管理员测试微信号灰度验证 `WeChatOpenLoginEnabled` → 全量。
3. **判据与回滚**：
   - 发布判据沿用项目纪律：观察 nginx access log 增量 5xx（新路由 4xx 限流是预期业务响应，但 5xx 必须无异常增长）、短信通道错误码分布、Redis 内存增量（短信限流 key 量级极小：100 万 key × ~80B ≈ 80MB，且都有 TTL 自动过期；注意生产 Redis `maxmemory 512mb` 已配，前缀 `auth:sms:v1:*` 监控占用不超过 20MB 为正常）。
   - **回滚开关优先于回滚代码**：线上若遇短信被刷、通道故障或异常，后台**关闭 `MobileLoginEnabled` 即可秒级止血**（密码、微信、GitHub 登录完全不受影响），不需要紧急回滚容器。代码回滚也安全：新表独立存在不影响旧代码运行（旧代码不读新表），回滚版本不执行 drop table（保留用户已绑定的数据，下次再上线开关打开数据还在）。
4. **CH `logs` 表 0.0.382 大迁移无关性**：本方案新表都在**主业务库（MySQL/PG/SQLite）**，不往 ClickHouse `logs` 表加列（登录审计继续走现有 `RecordLoginLog` 与审计表字段，不新增 CH 列），因此**不触发** `LOG_SQL_CLICKHOUSE_MIGRATE` 重建表的维护窗口要求。

---

## 14. 对抗审查：这套方案最可能在哪里出问题（Top 10 残余风险）

1. **纯手机用户的 step-up 死锁**（F4）：开发时只加了登录、忘了改 `securityVerificationPolicy` / 忘记让用户能拿到绑定手机的 proof，导致用户绑不了微信、设不了密码。**防呆**：P1 测试里专门加一个「无密码、无 2FA、无 Passkey、仅绑定手机号」用户，跑通「设置密码」「绑定微信」「换绑手机」全流程自动化测试。
2. **手机号当作 username 或日志泄露**：为了省事把 `username` 设为 `13800138000` 或 `user_13800138000` → 后台用户列表、邀请榜、审计日志到处泄露手机号。**强制**：username 随机串 + 单测断言所有新注册用户的 `username` 不包含手机号数字串。
3. **冷却按 scene 分开导致 1 分钟发 4 条**：实现限流时图方便把 scene 拼进冷却 key → 攻击者并发打 4 个 scene 接口瞬间发 4 条。**强制**：冷却 key 只含手机号 HMAC，单测覆盖跨 scene 并发共享冷却。
4. **重发码重置失败次数绕过 5 次爆破限制**：每次 `Send` 新建一条 flow，旧 flow 还能用，或者新 flow `failed_attempts=0` → 攻击者每小时发 10 个码获得 50 次猜码机会（概率升到 `50/10^6`，配合号池放大）。**强制**：同号 1h 滑动窗口维度的累计失败计数放 Redis（key 只随自然过期衰减，**重发码绝不清零**），与单 flow 的 5 次限制双重并行。
5. **`AuthFlow.Payload` 里存敏感信息**：把 `browserSecret` 明文或微信 `access_token` 存进 `auth_flows.payload`（DB 备份/SQL 注入一旦泄露就能伪造 flow）。**强制**：Cookie secret 只存 HMAC 摘要；微信 `access_token` 用完即弃不落库。
6. **微信回调 302 跳转时泄露 flow_token 到第三方**：回调跳前端页时若页面上有微信 `wxLogin.js` 以外的第三方统计脚本，`Referer` 默认会带完整 query（含 `?flow=`）→ 第三方拿到 flow。虽然 `flow` 还需要配对的 HttpOnly Cookie 才能消费（已经不怕外泄，纵深防御依然要做好），仍在 callback 响应头加 `Referrer-Policy: no-referrer` 并在前端页面加载第一时间 `history.replaceState` 清除 query。
7. **Session 共享 Cookie 与多门面冲突**：`SessionCookieDomain` 配了 `.apiduo.cn` 时，A 子域与 B 子域的 `new_api_wx_flow` Cookie 如果 name/path 相同会互相覆盖。**强制**：`new_api_wx_flow` 不设置 `Domain`（保持 **host-only** cookie），`Path=/api/auth/wechat`，各门面互不干扰。
8. **阿里云 PNVS 多 scene 模板互相顶掉验证码**：如果 PNVS 底层按手机号而不是「手机号+模板」存最新验证码，用户同时点了「登录」又切到「找回密码」发码会导致前一个失效，报错文案困惑。**缓解**：前端同一时刻只展示一个发码入口；后端 `phone/code` 支持幂等语义——同号冷却内若重复请求同一场景且原 flow 未过期，不重新发短信，直接返回原 flow 的 `flow_token` 与剩余有效期（**这就是「60s 冷却内重复点击不发新短信、复用原 flow」策略**，既防轰炸又避免顶码！）。
9. **合并上游时误覆盖自有登录壳**：`apiduo-login/index.tsx` 虽是自有文件，但 `UserAuthForm` 是上游组件，上游升级可能改动它的 props 或内部 OAuth 行为。**强制**：`ApiduoAuthPanel` 只把 `<UserAuthForm redirectTo={redirect} />` 当黑盒子组件嵌进「密码登录」Tab，不 fork 它的内部代码；每次合并上游后跑一遍密码登录 + GitHub 登录冒烟测试。
10. **企业微信告警轰炸**：异常发码触发熔断时若在每次请求都打企业微信告警，几千次拦截会把运维群刷屏。**强制**：告警按「事件类型 + 小时窗口」在 Redis 去重（`SET alert:sms:bruteforce NX EX 3600` 成功才发一条告警），并附带当前统计摘要。

---

## 15. 需要你拍板的 6 个业务决策（给出推荐默认值，不阻塞开发）

1. **未注册手机号验证通过后**：推荐 **自动建号并登录**（开关 `MobileAutoRegister` 默认开，受 `RegisterEnabled` + `MobileRegisterEnabled` 双重总控），还是坚持手动再点一次「注册」？（推荐自动，市面主流做法，体验好；防薅靠 §6 限流与 §7 邀请奖励门控。）
2. **首次微信扫码（未绑定手机号）**：推荐 **必须验证手机号**（手机号有账号则绑到该账号登录；无账号则建号并同时绑定微信和手机号），还是允许「跳过绑手机号直接建纯微信小号」？（推荐必须绑手机号，与「以手机号为主」完全一致；开关 `WeChatOpenAllowWithoutPhone` 默认 false。）
3. **短信通道起步选择**：推荐 **先用阿里云号码认证·短信认证（PNVS）当天上线**（若后续要品牌签名【apiduo】短信，再并行申请传统短信企业签名报备，好了之后加主备切换）。你当前是否已有企业主体阿里云账号，还是个人实名账号？（这决定传统签名能不能办，PNVS 两者都能办。）
4. **换绑手机的 24 小时保护强度**：推荐折中版（「新登录会话未满 24h 且无密码/TOTP 不可换绑」+「新换绑手机号 24h 内不可用于找回密码」），还是更严格版（无密码/TOTP 一律需旧手机或人工）？（推荐折中版，防二次放号且不卡正常用户。）
5. **微信开放平台账号与备案域名**：是否已经有「已认证的企业微信开放平台账号」和「主体一致、已 ICP 备案的域名」？如果有且已经建过审核通过的网站应用，P2 微信扫码**不用等审核**，P1 做完后 1–2 天就能接着上微信。
6. **非 `ApiduoSignIn` 默认皮肤是否同步上手机登录**：首版推荐先只改 apiduo 自有的 `ApiduoSignIn`（apiduo.cn / jieapi 系站点在用的登录壳），默认上游皮肤 `user-auth-form.tsx` 暂不动以保持接近零合并面；若后续要同步到默认皮肤再补一个小标记块即可。

---

## 附：主要参考资料（官方一手来源）

- OWASP ASVS 5.0.0（2025-05-30 稳定版）官方 CSV 与站点：https://asvs.owasp.org/ 、https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/docs_en/OWASP_Application_Security_Verification_Standard_5.0.0_en.csv
- OWASP Cheat Sheets：Authentication / Session Management / Multifactor Authentication
- 微信开放平台官方文档：
  - 网站应用授权登录（含 `qrconnect`、`wxLogin.js`、快速登录、Chrome 142 `local-network-access` 说明）：https://developers.weixin.qq.com/doc/oplatform/developers/dev/auth/web
  - 网站应用配置（1 个授权回调域、每月最多改 5 次、审核 1–7 工作日、绑定关系与 UnionID）：https://developers.weixin.qq.com/doc/oplatform/developers/product/webapp
- 阿里云官方文档：
  - 短信认证（PNVS）个人开发者接入（免资质/签名/模板，仅 +86，`SendSmsVerifyCode`/`CheckSmsVerifyCode`，`ReturnVerifyCode` 注意事项）：https://help.aliyun.com/zh/document_detail/3000317.html
  - 短信服务与短信认证服务选型指南（0.045 元 vs 0.06 元定价参考、5 类预置模板、核验免费）：https://help.aliyun.com/zh/sms/product-overview/selection-guide-for-short-message-service-and-sms-verification-service
  - 阿里云短信发送 FAQ / 签名实名制报备（5–10 个工作日、签名来源规范、三网少量多次验证、`PORT_NOT_REGISTERED`）：https://help.aliyun.com/document_detail/109092.html 、https://help.aliyun.com/zh/sms/developer-reference/api-error-codes
  - 阿里云号码认证（融合认证 / H5 一键登录 `GetPhoneWithToken` / `VerifyPhoneWithToken`）：https://www.aliyun.com/product/pnvs 、https://api.aliyun.com/product/Dypnsapi
- Authing 微信生态与账号绑定方案参考（OpenID/UnionID 机制、询问绑定 vs 字段匹配）：https://docs.authing.com/v2/guides/wechat-ecosystem/ 、https://docs.pre.authing.cn/v2/guides/connections/account-binding.html
- 本仓库代码事实来源（核查于 2026-12-30）：`controller/user.go`、`controller/oauth.go`、`controller/wechat.go`、`model/auth_flow.go`、`model/email_binding.go`、`model/account_security.go`、`model/user.go`、`model/login_verification.go`、`model/user_auth_cache.go`、`service/security_verification.go`、`service/login_verification.go`、`service/access_token_scope.go`、`service/auth_session.go`、`common/verification.go`、`middleware/auth_origin.go`、`middleware/turnstile-check.go`、`middleware/rate-limit.go`、`middleware/trusted_proxies.go`、`router/apiduo_routes.go`、`router/access_token_scope_test.go`、`tools/markercheck/main.go`、`web/src/features/apiduo-login/`、`web/src/features/auth/lib/`、`web/src/i18n/load-locale.ts`。
