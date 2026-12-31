# APIDUO / Token 矩阵统一认证架构总纲（Passport）

> 版本：**v3.2（Claude Code `kimi-k3.2-flash` × Codex 官方 `gpt-6.3-astra` × WorkBuddy 三方交叉复核后接口契约冻结版）**
> 日期：2026-12-31
> **P1 实现状态**：P1 代码已于 2026-12-31 落地实现（交付报告 `docs/apiduo/auth-passport-p1-delivery-2026-12-31.md`）。实现时迁移挂点进一步优化到 OWN `model/apiduo_coding_plan.go` 的 `EnsureCodingPlanSchema()` 内（上游 `migrateDB` 在 master 执行），因此上游合并预算增量从预估 `added+3` 进一步降为 **`files/blocks/added/deleted` 全部 +0**（实测 `494/2442/28396/8922` 不变）。
> 状态：定稿设计（**未改任何业务代码**）。本版冻结 P1 的数据模型、接口清单、状态机、事务锁序、前端契约与合并预算，作为 P1 编码唯一基线。
> 评审依据：本轮两家正式独立评审均判 `REJECT_REWORK`（主干保留，须修完 P0/P1 冻结契约后开工），全部问题已在本版闭环。裁决证据见 `docs/apiduo/auth-architecture-3way-review-v32-2026-12-31.md` 及 `docs/apiduo/reviews/2026-12-31/` 下原始报告。
> 适用范围：apiduo 仓库同库品牌独立站（`tokenduo.cn`、`jieapi.cn` 类，共用同一物理用户库与钱包）、跨库独立站（香港 `apiduo.cn`、core-1 等，P2 互通）、未来 Studio 多站点矩阵（P2/P3）。
> 取代关系：本版取代此前 v1/v2/v3/v3.1 全部版本及 `auth-login-methods-design.md`、`phone-wechat-auth-solution-2026-12-30.md`、`multi-brand-auth-architecture-2026-12-30.md`、`auth-architecture-review-2026-12-31.md` 中的冲突结论。
> 安全标准基线：**OWASP ASVS 5.0.0**（官方 CSV `req_id` 格式为 `V章节.小节.序号`）、OWASP Authentication / Session Management / MFA Cheat Sheets。

---

## 0. v3.2 相对 v3.1 的关键变更速览

1. **根治 P0 二次放号绕过链：彻底删除匿名短信找回密码端点 `POST /password/reset-by-sms` 与 `password_reset` 场景。**
   - 原因：匿名短信重置持久密码后，用户走上游 `POST /api/user/login`（`controller/user.go:63-108`）直接 `setupLogin` 签发会话，完全绕过只在自有短信登录流程里的 90 天休眠闸；且已开 MFA 账号的找回验证又缺落地端点。
   - 替代路径：手机号为主模型下，能接收当前绑定手机号短信的用户直接走 `sms/verify`（受新绑手机号 24h 限制与 90 天休眠闸保护）登录 → 登录后在会话内使用自有 `password/set-initial` 或上游改密接口设置/修改密码。已开 MFA 但丢失验证器的账号走人工身份核验（P1 不做匿名自助短信重置密码）。
2. **发码入口按鉴权域物理拆分为 4 个清晰端点**，彻底消除「`sms/send` 不挂鉴权却要求登录态」的矛盾（§8.2）：
   - `POST /sms/send`：纯匿名，仅发 `login` 场景验证码。
   - `POST /phone/sms/send`：挂 `UserAuth` + `accessTokenSessionRule` + handler 强制 `GetSessionAuthIdentity`（拒一切 PAT），仅允许 `scene="bind"` / `"phone_rebind"`。
   - `POST /wechat/pending/sms/send`：匿名 + 必须持有效 `pending_id` 与对应 `__Host-wx_pending_<pending_id>` Cookie，仅发 `wx_bind` 场景。
   - `POST /device/sms/send`：匿名 + 必须持有效 `device_id`（`step_challenge` flow）与对应 `__Host-device_<device_id>` Cookie，服务端查该 flow 绑定用户的已绑手机号发码（不接受客户端传手机号）。
3. **单属主认领复用上游现成的 `external_identity_claims` 表**（上游硬删除用户时自动调 `releaseAllExternalIdentitiesWithTx` 释放），`user_auth_identities` 存身份元数据，所有身份查找强制 `JOIN users` 过滤软删除与封禁状态，根治「硬删/软删后手机号被死行永久占用」（§3.2）。
4. **微信 pending 状态机闭环**：`wechat_pending` 严格 TTL ≤10 分钟（不依赖上游 `UpdateAuthFlowPayload` 改 `expires_at`，改用自有 `updateAuthFlowCASWithTx` 同步更新 `payload`/`expires_at`/`user_id`）；`GET /wechat/pending-bind?pending_id=` 与 `POST /wechat/bind/confirm {pending_id}` 显式传 `pending_id`；补齐 `intent="dormant_wechat"` 的 handoff 消费分支；分支 B 利用 `Path=/` 的 `__Host-wx_pending_` Cookie 跨 `/otp` 二验跳转存活，登录完成后凭「当前会话 + Cookie」确认绑定，无需挂钩上游二验回调。
5. **前端交接不串号、不漏挂载**：`<AuthHandoffBridge />` 作为独立组件挂在 `ApiduoSignIn` 根组件顶层（非默认不挂载的 Tab 内部）与 OWN `authenticated-surface-layout.tsx` 顶层；通过本标签 `sessionStorage.wx_cid` 只消费属于本标签的那笔交接；`hint` Cookie 统一加 `__Host-` 前缀；已登录态遇不同账号登录意图先弹 `switch_account_confirm`；多标签验收目标修正为「交接意图隔离、未经确认不静默切号、同站最终一个会话」（符合上游 `new_api_refresh` 单 Cookie + 跨标签 SID 广播模型）。
6. **统一事务锁序与 Redis fence 回滚恢复**：所有自有多表写事务锁序固定为 `users` → `user_sessions` → `auth_flows`（多 flow 按 `token_hash` 字典序升序消费）→ 业务子表，版本递增放事务末尾；严禁在外层已锁 `users` 的事务里调用开新连接的 `model.ConsumeAuthFlowWithAction`；事务回滚后由自有 `model` 文件同包调用上游私有 `publishCommittedUserAuthVersion` 立即清除残留 `auth_version` fence（避免默认 120s 内连普通密码登录都被 `GetUserCache` 拒绝）；`step-up/verify` 预领 grant 统一 `action` 常量格式，`context_hash` 绑定目标手机号规范化哈希而非易变的 `sms_flow_id`，并同时填 `AuthFlowCreate.UserId`/`SessionId` 列。
7. **step-up 完整支持 Passkey（0 上游块）**：有 Passkey 的用户复用上游 `/api/user/passkey/verify/begin|finish` 拿到绑定了一次性 nonce `ContextHash` 的上游 proof，再通过自有 `POST /step-up/exchange-proof` 调上游导出函数 `service.ConsumeOperationProof` 核销换发自有 `stepup_grant`；密码/2FA 用自有 `step-up/verify`（直接 `common.ValidatePasswordAndHash` / `service.VerifyTwoFactorCode`，不调上游 `VerifySecurityInput`）；仅无密码无 2FA 无 Passkey 的纯手机用户走独立 `Purpose="auth_stepup_sms"` 的 `step-up/sms/send`（独立 PNVS `SchemeName`，防 `DuplicatePolicy=1` 冲掉登录码）。
8. **前端三类响应严格分派**：`AuthBundle`/`LoginChallenge` 走 `handleLoginResult`；`next_step` 走自有状态机；`password/set-initial` 返回与上游一致的 `authRotationData(bundle) + has_password:true`，前端 axios 配置 `{ acceptAuthRotation: true, skipAuthRefresh: true }` 触发 `applyAuthRotation` 后拉取 `GET /api/user/self`，**严禁传给 `handleLoginResult`**。
9. **防刷与限流不污染上游桶**：匿名自有接口在自有 `package middleware` 文件调用私有 `rateLimitFactory(n, sec, 独立mark)`，会话内接口调用私有 `userRateLimitFactory(n, sec, 独立mark)`（置于 `UserAuth` 之后），**绝不裸挂上游 `CriticalRateLimit()`**（避免共享 20 次/20 分钟 `CT` 桶互相挤爆）；IPv6 统一归一化到 `/64`；短信模块 Preflight 强制要求 `common.RedisEnabled == true`，运行期 Redis 错误 fail-closed。
10. **P1 范围与上游改动**：P1 不做自研 OIDC OP、不做长期中心 SSO Cookie 与 `user_sso_sessions`、不做 `BrandRegistry` 后台编辑页（用静态 `APIDUO_BRAND_SITES_JSON` 环境变量，改配置滚动重启分钟级生效）。后端上游文件唯一改动为 `model/main.go` 第 484–489 行既有语句块内 +3 行迁移调用，预算四数字相对当前生效基线（`494/2440/28396/8922`）预期 **`files +0 / blocks +0 / added +3 / deleted +0`**。
11. **Cookie 凭据定位约定统一**：所有 `__Host-<类型>_<cookie_id>` Cookie 的**值直接存该 flow 的原始随机 token**（32 字节加密安全随机数 base64url 编码），`<cookie_id>` 是 8 位公开定位后缀。接口里的 `flow_id` / `handoff_id` / `pending_id` / `device_id` 字段指的都是这个 8 位 `cookie_id`，前端**永远接触不到也不需要持有** flow token 本体。后端处理时按 `cookie_id` 拼出 Cookie 名读到原始 token，直接传给 `GetAuthFlow(token, match)` 或自有 `consumeAuthFlowRowsWithTx`（内部用 `token` 算 `TokenHash` 定位行）——**彻底消除把 token 拼进 URL/请求体或 id.token 解析出错的问题**。

---

## 1. 架构总览与现状约束

### 1.1 中心认证域与库边界

- **中心回调域**：`passport.tokenduo.cn`（已备案 `苏ICP备2026109671号` 主体下子域，与 `tokenduo.cn` 同备案主体、同 core-4 国内直连后端与 `jieapi-master-cn` 库）。公网 DNS 将 `passport.tokenduo.cn` 解析到 core-4 `110.42.51.144`，nginx 配独立 vhost 反代本实例（HTTPS 证书齐全）。
- **微信后台唯一配置**：微信开放平台只申请 **1 个网站应用**，授权回调域仅填 **`passport.tokenduo.cn`**（仅域名模式），回调地址固定 `https://passport.tokenduo.cn/api/apiduo/auth/wechat/callback`。
- **同库品牌站（P1 重点，模式 A）**：`tokenduo.cn`、未来新开的连 core-4 `jieapi-master-cn` 库的站，共用 `users`、余额、Token Plan、API Key。手机号在本站直接登录/注册；微信经中心域回调后通过一次性票据 + 发起站 Cookie 回到发起站换取本站会话。注意：`passport.tokenduo.cn` 的回调端点与发起站后端共享同一个 MySQL 库，且所有实例必须配置**完全相同的 `SESSION_SECRET` 与 `APIDUO_PHONE_PEPPER`**（若中心回调由独立实例承载，`SESSION_SECRET` 一致是 `auth_flows` HMAC 跨实例可读的必要条件）。
- **跨库站（P2，模式 B）**：香港 `apiduo.cn`、core-1 `jieapi.com`、Studio 各站（物理用户库不同）在 P2 通过标准 OAuth2 授权码 + PKCE S256 对接 Passport，各库资产钱包独立、首次登录支持已验证手机号显式认领。P1 不实现 OIDC OP。

### 1.2 现网必须先修的存量问题（与认证安全直接相关）

1. **`tokenduo.cn` 当前 `turnstile_check: false`**：密码注册无防刷保护。自有短信登录不依赖上游 `TurnstileCheckEnabled` 开关，而是自有发码接口强制校验人机验证（§5.2）；同时后台开启上游注册防刷保护。
2. **`SESSION_SECRET` 必须显式配置且同库所有实例一致**：上游默认值为进程启动随机 UUID（`common/constants.go`），不显式固定会导致重启后 `auth_flows` 的 HMAC token 全部失效、多实例间微信 `state` 无法互认。P1 Preflight 强制检查非默认随机值。
3. **`SESSION_COOKIE_TRUSTED_URL` 与 Origin**：上游 `SessionCookieOriginGuard` 在 `!SessionCookieSecure`（nginx HTTP 回源且应用未感知 HTTPS）时直接放行，开启 `SessionCookieSecure` 时要求 Origin 在启动加载的白名单内。品牌站 Origin 须静态配入 `SESSION_COOKIE_TRUSTED_URL`（逗号分隔，启动加载——因此新站上线需改 env 并滚动重启，**P1 不承诺后台热改免重启**）。自有登录 POST 额外做自有 Origin 精确匹配校验（不依赖上游 guard 开启状态）。
4. **core-4 nginx `set_real_ip_from` 与真实 IP**：vhost 必须正确配置 `real_ip_header X-Forwarded-For` 与可信 `set_real_ip_from`，保证 `c.ClientIP()` 是真实客户端公网 IP 而非 nginx/前置代理 IP。同时对 `/api/apiduo/auth/` 路径的 nginx access log 使用只记 `$uri`（不记 `$request_uri` / query）的 `log_format`，防回跳参数进入访问日志。
5. **各站备案号**：按静态 `APIDUO_BRAND_SITES_JSON` 的 `icp_number` 配置渲染（后端白名单正则校验，只允许 `苏ICP备` 等省份前缀 + 数字 + 可选 `-数字` 的安全格式，由后端生成指向 `https://beian.miit.gov.cn` 的安全 `<a>` 链接，杜绝 HTML 注入与串号）。实施前先在 core-4 核对当前线上 `tokenduo.cn` 返回 `-2` 页脚的实际来源（nginx `sub_filter` 或容器内版本差异），统一到 BrandSite 配置，避免双处覆盖冲突。

### 1.3 全局限流、审计与合并纪律硬事实

- **上游 `CriticalRateLimit` 共享桶**：默认 20 次 / 1200 秒（20 分钟），key 为 `rateLimit:v2:ip:CT:<ClientIP>`，与密码登录 `/api/user/login` 共用。自有接口**一律使用自有独立 `mark`**（如 `ASMS`、`ASVS`、`AWXS`、`AWCB` 等），绝不使用 `"CT"` 或 `"GA"`。所有 `/api` 请求仍会经过全局 `GlobalAPIRateLimit`（`GA`）和 `AccessTokenAudit`（仅对携带合法 PAT 的请求包装响应审计，不赋予匿名 handler 身份——自有匿名 handler **绝不读取 `c.GetInt("id")` 等上下文身份**）。
- **PAT 测试规则**（`router/access_token_scope_test.go:129-175`）：
  - 所有 `/api/` 非豁免路由的 `route.Method + " " + route.Path` 必须在 `accessTokenRouteRules` 中**恰好声明 1 次**；已声明的 key 也必须是已注册的 `panel` 路由（即所有自有路由**无条件注册**，不受功能开关控制路由有无，开关在 handler 内拦截）。
  - 自有 `package middleware` 文件的 `init()` 直接写 `accessTokenRouteRules[key] = accessTokenSessionRule`（或 `accessTokenAnyRule`）有现成先例（`middleware/apiduo_announcement_routes.go:11-24`），初始化单线程无并发写问题，运行期**绝不写 map**。
  - `accessTokenRuleSession` 对 scoped PAT 与 legacy PAT 均在 `lookup.legacy` 放行前拒绝；`GetSessionAuthIdentity`（`middleware/auth.go:170-183`）对一切 PAT 请求返回 `false`。
- **合并标记纪律**：`markercheck` 统计 `git diff sync-base` 的增删行与所有 `BEGIN` 正则匹配数（含 `legacy-unmarked` 内嵌块）。`CONVENTIONS.md` 单文件 ≤3 块作为指引（存量超限文件不强加新块）。新接口只落 `/api/apiduo/*` 前缀。i18n 文案只进 `web/src/i18n/apiduo/*.json` 7 语言键一致（en value=key）。

---

## 2. 核心设计原则与安全不变量

1. **手机号（E.164，P1 限中国大陆 `+86` 11 位手机号）是唯一自然人主锚点**；微信是绑定到手机号主锚点后的快捷登录方式，不建无手机号纯微信小号。
2. **统一登录出口**：所有登录放行必须经上游 `setupLogin` 同等路径（自有 `package controller` 文件直接调用同包私有 `setupLogin(user, nil, c)` 或 `setupLoginAtAuthVersion(user, expectedAuthVersion, c)`），自动继承 `AuthVersion` 校验、TOTP/Passkey 二验 challenge、HttpOnly Refresh Cookie 写入和登录审计。调用前设置 `c.Set("login_method", "sms")` 或 `"wechat"`（已核实 `loginMethodFromContext` 优先读取该 context 值，`controller/user.go:112-115`；审计落库统一用 `"sms"` 或 `"password"`/`"wechat"` 等简短字符串，不使用超长自定义标签）。
3. **身份归并绝不合并两个 `users` 行**：微信首次登录未绑手机号时发短期 `wechat_pending` 意图引导验证手机号；若手机号已有账号 A，绝不立即写绑定、绝不绕过 A 的 MFA——必须先以手机号验证后调 `setupLogin(A)` 完整登录 A（含 MFA），再凭「A 的已登录会话 + 匹配 `pending_id` 的 `wx_pending` Cookie」由用户确认把微信追加绑定到 A。
4. **CSRF 四道防线**（上游 `common.DecodeJson` 不查 EOF 尾部垃圾，`<form enctype="text/plain">` 发 `{"x":1}=` 可被解析，故必须四重齐下）：
   - **带 body 的 POST/PUT**：强制 `mime.ParseMediaType(Content-Type) == "application/json"`（否则 415）+ 用 `common.DecodeJsonBody`（强制 EOF）+ body 大小上限（如 16KB，防超大 JSON DoS）。**无 body 的 DELETE 豁免 Content-Type 检查**，但强制 Origin 校验与 Root 会话鉴权（跨站 `fetch` DELETE 必触发预检）。
   - **Origin 精确匹配**：请求 `Origin` 头（非空时）必须等于 BrandSite 配置的 `public_origin` 或中心回调 origin 白名单（字符串精确匹配，不支持通配）。
   - **发起浏览器 `SameSite=Lax` + `HttpOnly` + `Secure` + `__Host-` Cookie 绑定**：所有匿名登录/绑定 flow 创建时生成 32 字节随机 token，Cookie 存原 token、DB 只存 HMAC `TokenHash`；消费时必须带对应 `__Host-` Cookie 读出的 token 去查 flow（攻击者无 Cookie 连 DB 行都定位不到）。跨站 `<form>` POST 浏览器不带 `Lax` Cookie。
   - **单次消费**：所有 flow/grant 通过 SQL 条件 `UPDATE ... SET consumed_at=? WHERE consumed_at IS NULL AND expires_at>?` 原子核销并断言 `RowsAffected==1`。
5. **二次放号防御不变量（全局适用）**：
   - 新换绑/新绑定的手机号 `VerifiedAt` 距今 **<24 小时**时，不允许仅凭该手机号完成纯手机 SMS step-up（防刚 SIM Swap 的号码立刻改绑锁死）。
   - **90 天休眠闸**：距 `user_auth_identities` `mobile` 行的 `LastVerifiedAt`（为 0 时回退 `VerifiedAt`，再为 0 回退 `users.created_at`）**超过 90 天**且账号有资产（`quota > 0` 或有效 Token Plan 订阅或有启用中的 API Key）时，**短信验证通过不直接签发登录会话**，必须先补验一个独立因子（账号密码或已绑定微信，补验失败计数限流）。**只有手机号本身的短信验证或成功补验独立因子后才刷新该 `mobile` 行的 `LastVerifiedAt`，单纯微信扫码登录绝不刷新手机号休眠计时器**（防长期只用微信把手机号休眠闸永久屏蔽后号码二次放号无人察觉）。
   - **密码登录不直接以手机号作为 username**：纯手机号自动建号生成独立随机 `username`（`u` + 8 位随机字符，长度 9 ≤ `UserNameMaxLength=20`）。攻击者即使拿到二次放号手机号，也无法仅凭手机号猜测账号密码登录用户名，抬高绕过密码登录的门槛。
   - **全局恢复不变量**：未来若新增任何凭手机号发起的凭据恢复路径，在变更凭据前必须满足同等休眠策略与 MFA 保证；恢复过程新建的任何临时凭据不得充当本次恢复要求的「独立因子」。
6. **QRLJacking（二维码钓鱼）防御**：`wx_start` flow TTL **5 分钟**、强绑发起浏览器 `__Host-wx_flow_<wx_cid>` Cookie；微信扫码页面前端展示明显提示「请勿扫描陌生人发来或聊天中收到的登录二维码，确认是您本人在本页面主动发起的登录」；**新设备首次微信登录有资产账号追加一次绑定手机号短信确认**（凭服务端 HMAC 签名且绑定 `user_id` 的 `__Host-known_dev` Cookie 识别可信设备，防止攻击者自种同名 Cookie 绕过）。

---

## 3. 数据模型与存储设计

### 3.1 复用 `auth_flows` 的规则

- 所有一次性 flow 存上游 `auth_flows` 表（`model/auth_flow.go`），不新建 flow 表。
- 字段映射：`Purpose`（`varchar(64)`）区分大类；**`Intent`（`varchar(16)`）直接拼进 SQL WHERE**（`model/auth_flow.go:132-134`）用于隔离场景；`UserId` 和 `SessionId` 列必须如实填入 `AuthFlowCreate`（`applyAuthFlowMatch` 在 `match.UserId != 0` / `match.SessionId != ""` 时拼进 SQL WHERE，只写 Payload JSON 不写列会导致按列 match 查不到！）；`TokenHash` 为上游 `authFlowTokenHash`（HMAC key 含 `common.SessionSecret`）。`AuthFlowMatch` 的 `UserId` 为 0 时不拼 `user_id` 条件（上游源码 `if match.UserId != 0`），因此匿名 flow（`UserId=0`）在 `AuthFlowMatch` 里保持 `UserId: 0` 即只按 `token_hash + purpose (+intent)` 匹配。
- **自有 `model` 文件提供的 helper（禁止在已锁 `users` 的外层业务事务内调用上游 `ConsumeAuthFlowWithAction`）**：
  - `ConsumeAuthFlowRowsWithTx(tx *gorm.DB, specs []AuthFlowConsumeSpec) error`（导出给 `controller` 包调用，`AuthFlowConsumeSpec` 含 `Token string; Match AuthFlowMatch`）：在函数内部先对每项算 `authFlowTokenHash(spec.Token)` 并按其字典序排序，依次执行条件 `UPDATE auth_flows SET consumed_at=? WHERE token_hash=? AND purpose=?` 并按非空 `Match` 字段拼接 `intent = ?`、`user_id = ?`、`session_id = ?`（`UserId` 仅 `>0` 时拼），统一追加 `AND consumed_at IS NULL AND expires_at > ?`，断言每条 `RowsAffected == 1`（任一为 0 返回 `ErrAuthFlowInvalid` 使整个事务回滚）。**函数内不访问 Redis、不调外部接口、不改 `Payload`**。
  - `GetAuthFlowPayloadString`（直接用上游 `GetAuthFlow` 返回结构体的 `Payload` 字符串字段——先核对 `AuthFlow` 结构体 `Payload` 的字段类型与 JSON tag，已核实为 `string` 类型 `json:"-"`）：用于预读校验 `action` / `context_hash` / `cookie_id`。
  - `UpdateAuthFlowCASWithTx(tx *gorm.DB, token string, match AuthFlowMatch, expectedPayload string, newPayload string, newExpiresAt *time.Time, newUserID *int) (bool, error)`：条件 `UPDATE auth_flows SET payload = ? [, expires_at = ?] [, user_id = ?] WHERE ... AND consumed_at IS NULL AND expires_at > now AND payload = ?`（修复上游 `UpdateAuthFlowPayload` 只改 `payload` 列的局限，`model/auth_flow.go:293-303`）。

### 3.2 身份表（两张表协同：复用上游认领表 + 自有元数据表）

1. **`external_identity_claims`（上游已建表，复用做单属主认领锁，0 迁移）**
   - 结构（`model/external_identity_claim.go:15-25`）：`Provider varchar(32)`、`Subject varchar(128)`、`UserId int`；双唯一索引 `(provider, subject)` 与 `(provider, user_id)`。
   - 上游硬删除用户（`HardDelete` → `deleteUserAuthenticationData` → `releaseAllExternalIdentitiesWithTx`）会**自动删除该用户所有 `external_identity_claims` 行**，天然解决硬删除后身份被死行占用的问题！
   - 自有命名空间（避开上游已有的 `"telegram"`）：
     - `Provider = "ap_mobile"`，`Subject` = **64 位小写十六进制** `hex(SHA256("mobile-subject-v1:" + e164))`。
     - `Provider = "ap_wx_open"`，`Subject` = **64 位小写十六进制** `hex(SHA256("wxopen-subject-v1:" + appid + ":" + openid))`。
     - **为什么存哈希而非原文**：64 位纯小写 hex 在 MySQL `utf8mb4_general_ci` / PG / SQLite 下**完全不受大小写不敏感 collation 影响**（微信 `openid` 含大小写，直接存原文进 CI 唯一索引会把大小写不同的 openid 折叠冲突！），同时索引里不存 PII 明文，长度固定 64 字符远小于 128。
   - 认领与释放：认领统一在业务事务里调上游导出函数 `model.ClaimExternalIdentityWithTx(tx, provider, subjectHash, userId)`（幂等，冲突返回 `ErrExternalIdentityAlreadyClaimed`）；解绑单个指定身份时在自有事务里精确 `tx.Where("provider = ? AND user_id = ?", provider, userId).Delete(&model.ExternalIdentityClaim{})`（不用上游按 userId 全量删的 `ReleaseExternalIdentityWithTx`，避免误删同 provider 其它记录或范围不清）。

2. **`user_auth_identities`（自有新表，存登录主锚点元数据）**
   - 结构体 `UserAuthIdentity` 放自有文件 `model/apiduo_user_identity.go`：
     - `Id int64` 主键（自增）
     - `UserId int`（`gorm:"not null;index:idx_uai_user_provider,unique"`）
     - `Provider string`（`gorm:"type:varchar(32);not null;index:idx_uai_user_provider,unique"`，取值 `"mobile"` / `"wechat_open"`）
     - `AppId string`（`gorm:"type:varchar(32);not null;default:''"`，微信 appid，手机号留空）
     - `Subject string`（`gorm:"type:varchar(128);not null"`，手机号 E.164 或微信 openid 原文，`json:"-"` 绝不序列化给前端）
     - `SubjectHash string`（`gorm:"type:char(64);not null;uniqueIndex:idx_uai_provider_subject,priority:2"`，64 位小写 hex，与对应 claim 的 `Subject` 完全相同：`mobile` 用 `mobile-subject-v1` 前缀哈希、`wechat_open` 用 `wxopen-subject-v1` 前缀哈希，一一对应）
     - `UnionId string`（`gorm:"type:varchar(64);not null;default:'';index"`，微信 unionid 辅助记录，登录匹配只认 `(Provider, AppId, SubjectHash)` 不盲信 unionid）
     - `VerifiedAt int64`（首次绑定验证时间）
     - `LastVerifiedAt int64`（最近一次该身份主认证成功时间）
     - `CreatedAt`, `UpdatedAt`（`time.Time`）
     - `Provider` 字段的 gorm tag 同时写联合唯一索引的 priority:1：`gorm:"type:varchar(32);not null;index:idx_uai_user_provider,priority:1,unique"` 会与 `idx_uai_user_provider` 冲突——**索引命名严格分开**：`UserId` 与 `Provider` 组成 `idx_uai_user_provider`（unique），`Provider` 与 `SubjectHash` 另起名为 **`uk_uai_provider_subject`**（`gorm:"not null;uniqueIndex:uk_uai_provider_subject,priority:1"` 于 `Provider`、`uniqueIndex:uk_uai_provider_subject,priority:2` 于 `SubjectHash`，`Provider` 可同时带普通 `index` 或不重复带，直接在 `UserId`/`Provider` 写 `uniqueIndex:idx_uai_user_provider` 并在 `Provider`/`SubjectHash` 写 `uniqueIndex:uk_uai_provider_subject`，一个字段多个 `;` 分隔 tag 是 GORM 原生支持的）。
   - **防死行与软删查询规则**：
     - 通过身份查用户**必须 `JOIN users` 过滤软删与封禁**：`tx.Table("user_auth_identities AS uai").Select("uai.*").Joins("JOIN users ON users.id = uai.user_id AND users.deleted_at IS NULL").Where("uai.provider = ? AND uai.subject_hash = ?", provider, hash)`（查微信时加 `uai.app_id = ?`），查到后再确认 `users.status == common.UserStatusEnabled`。
     - `external_identity_claims` 若被某 `user_id` 占用但 `users` 已软删/封禁：**不自动抢注到别的 user_id**（防冒领），提示联系管理员；管理员硬删除该用户自动释放全部 claim；低频维护任务清理 `uai` 中 `user_id` 在 `users`（`Unscoped`）已不存在的孤儿行。
   - **双写一致性铁律**：`uai` 与 `external_identity_claims` 的增删改**必须在同一个 `DB.Transaction` 内成对完成**，查询登录身份统一走 `uai JOIN users` 并核对对应 claim 存在。

### 3.3 可信设备 Cookie `__Host-known_dev`（防自种伪造）

- 值格式：`base64url(payloadJSON) + "." + base64url(sig)`，其中 `payloadJSON = {"uid": user_id, "exp": exp_unix, "rid": random16hex}`，`sig = HMAC-SHA256(deviceKey, base64url(payloadJSON))`。
- `deviceKey = HMAC-SHA256(APIDUO_PHONE_PEPPER, "trusted-device-key-v1")`（派生独立子密钥，不直接拿 pepper 做 HMAC key）。
- 校验：`subtle.ConstantTimeCompare` 比较签名、检查 `exp > now`、`payload.uid == 本次登录微信对应的 user_id`。
- Cookie 属性：`__Host-known_dev`（`Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=15552000` 即 180 天）。

### 3.4 迁移挂点（严格只在 master，零新增块）

- `model.InitDB` 在非 master 节点直接返回不执行 `migrateDB()`（`model/main.go:219-231`，由 `common.IsMasterNode` 即 `NODE_TYPE != "slave"` 控制，`common/init.go:91`）。
- 在自有 `model/apiduo_user_identity.go` 提供导出函数 `MigrateApiduoAuthTables() error`：内部调用 `DB.AutoMigrate(&UserAuthIdentity{})`（`external_identity_claims` 上游已迁移）。
- **上游唯一改动点**：`model/main.go` 第 484–489 行**语句级** `/* APIDUO:coding-plan:BEGIN */` 块（包裹 `EnsureCodingPlanSchema()` 的那个块，**不是** 438–450 行 `AutoMigrate(...)` 参数列表内的块）的 `END` 之前，以相同缩进追加 **3 行**：
  ```go
  		if err := MigrateApiduoAuthTables(); err != nil {
  			return err
  		}
  ```
  三库兼容 SQLite / MySQL 8 / PostgreSQL 17；联合唯一索引 `(provider varchar(32), subject_hash char(64))` 在 `utf8mb4` 下字节长度 `(32+64)*4 = 384` 字节，远低于 InnoDB 3072 上限。

---

## 4. 详细认证流程设计（P1 冻结版）

### 4.1 手机号短信验证码登录 / 自动注册（`login` 场景，本站直连）

**① 发码：`POST /api/apiduo/auth/sms/send`（纯匿名，自有 IP 限流 `ASMS`）**
- 请求 JSON：`{"phone": "13800138000", "captcha_param": "...", "invite_code": ""}`（`scene` 后端固定写 `"login"`，不接受客户端传 scene；`invite_code` 可选、仅当用户主动填写时携带，≤32 字符字母数字）。
- 处理顺序：
  1. 校验 Content-Type `application/json`、Origin 白名单、`phone` 规范化为 E.164（大陆 `1[3-9]\d{9}` → `+86...`，非法格式返回统一 400）、人机验证（§5.2，含受控降级 PoW）通过。
  2. 检查全站日预算熔断与单手机号日发送上限（默认 10 条/天），并用 Redis `SET sms:cooldown:<phone_hash> 1 NX EX 60` **原子预占 60 秒全局冷却键**（所有发码入口共用此键，不按 `SchemeName` 分桶；预占失败直接返回 429 `resend_after`，**不调云端**）。若后续云端发码失败则删除该冷却键恢复用户重发。
  3. 调 PNVS `SendSmsVerifyCode`（参数见 §5.1，`SchemeName="apiduo_login"`，超时 4s），云端非 `Success=true` 则释放刚预占的冷却键并返回通用失败。
  4. 云端发码成功后：Redis `INCR sms:gen:login:<phone_hash>` 得 `gen`，累计日发送预算；生成 8 位字母数字 `cookie_id` 并调 `model.CreateAuthFlow`（`Purpose="auth_sms"`, `Intent="login"`, `UserId=0`, `SessionId=""`, TTL 5min），`Payload` JSON 存 `{phone_e164, subject_hash, gen, failed_attempts:0, cookie_id, invite_code}`（**不存验证码明文**）。
  5. 种 Cookie `__Host-sms_flow_<cookie_id>=<原始flowToken>`（`Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=300`），返回 `{flow_id: "<cookie_id>", resend_after: 60, expires_in: 300}`。

**② 验码登录：`POST /api/apiduo/auth/sms/verify`（纯匿名，自有 IP 限流 `ASVS`）**
- 请求 JSON：`{"flow_id": "<cookie_id>", "code": "123456"}`。
- 步骤：
  1. 读 Cookie `__Host-sms_flow_<flow_id>` 得 token → `GetAuthFlow(token, {Purpose:"auth_sms", Intent:"login"})` 校验未消费未过期、`Payload.cookie_id == flow_id`；事务外读 Redis `sms:gen:login:<phone_hash>` 等于 `flow.gen`（不等直接返回通用失效提示，不调云端）。同时检查 `号×来源IP(/64)` 是否处于 2h 封禁期。
  2. **本地 CAS 递增尝试计数**：用 `model.UpdateAuthFlowPayload(token, {Purpose:"auth_sms", Intent:"login"}, expected, next)` 将 `failed_attempts+1`（并发冲突重读最多 2 次；原值 ≥5 时直接作废 flow 返回通用失败）。该 CAS 独立提交，后续失败不回滚。
  3. **事务外**调 PNVS `CheckSmsVerifyCode`（`SchemeName="apiduo_login"`、`PhoneNumber`（11 位号码）、`CountryCode="86"`、`VerifyCode`，超时 4s）。**仅当 `resp.Success == true && resp.Model.VerifyResult == "PASS"` 视为通过**。
     - 非 `PASS`：Redis 累计 `号×IP(/64)` 失败滑窗（1h 满 15 次封该来源 IP 对该号 2h）+ 响应时延补齐到 150ms 均匀区间防时序侧信道，返回统一「验证码错误或已失效」。
     - 网络超时：提示「网络繁忙请重试」（额度已扣 1 次，剩余次数内可重试）。
  4. 云端 `PASS` 后：事务外**再读一次 Redis `sms:gen:login:<phone_hash>` 确认仍等于 `flow.gen`**（若期间又发了新码则作废本 flow 并提示重新获取最新验证码）。
  5. 查手机号归属（`uai JOIN users` 过滤软删启用，`Provider="mobile"`，`SubjectHash` 匹配）：
     - **情形 A：已存在账号 U**：
       - 判 **90 天休眠闸**（`LastVerifiedAt`/`VerifiedAt`/`created_at` 距今 >90 天且有资产）：命中则在统一锁序事务内（先 `lockForUpdate` 锁 `users` 行 → `consumeAuthFlowRowsWithTx` 消费 SMS flow 并断言成功）同时创建 `step_challenge`（`Purpose="step_challenge"`, `Intent="dormant"`, `UserId=U.Id` 写列, TTL 10min，Payload `{kind:"dormant", auth_version:U.AuthVersion, failed_attempts:0, resume_pending_id:"", cookie_id}`），种 `__Host-device_<device_id>` Cookie（值为该 `step_challenge` 原始 token），返回 `{next_step:"dormant_verify", device_id, phone_masked, methods: 可用补验方式列表}`（前端原地渲染 `DeviceVerifyCard`）。
       - 未命中休眠闸：在 `DB.Transaction` 内：**先 `lockForUpdate` 锁 `users` 行（校验启用与 `AuthVersion`）→ `consumeAuthFlowRowsWithTx` 消费 SMS flow（`Intent="login"`）→ 更新 `uai("mobile").LastVerifiedAt=now`**。提交后调 `setupLogin(user, nil, c)`（`c.Set("login_method", "sms")`）。
     - **情形 B：手机号未注册**：
       - 校验注册开关：`common.RegisterEnabled` 与品牌 `mobile_register_enabled` 开启，且非自用模式（`!common.SelfUseModeEnabled`）。未开放返回「该手机号尚未注册，当前暂未开放手机号注册」（只在用户已通过云端短信验证后才返回此业务提示，发码阶段不泄露手机号是否已注册）。
       - 在单个 `DB.Transaction` 内：按 `token_hash` 消费 SMS flow → `createPhoneUserWithTx` 创建用户（`username`/`aff_code` 碰撞在事务外预生成或在事务内重试）→ `ClaimExternalIdentityWithTx(tx, "ap_mobile", mobileHash, user.Id)` + 插 `uai("mobile")`（`VerifiedAt=LastVerifiedAt=now`）。若 `ClaimExternalIdentityWithTx` 返回 `ErrExternalIdentityAlreadyClaimed`（并发另一请求刚为同手机号建了账号）→ **事务回滚，重查刚创建的账号 U，改走「情形 A 登录事务」消费该 SMS flow 完成登录**（SMS flow 因回滚未被消费，可直接核销使用）。
       - 提交成功后 `user.FinishInsert(inviterId)`（`inviterId` 仅在用户主动填邀请码且解析有效时传，默认 0）+ `model.PublishUserAuthCache(user.Id)` → `setupLogin(user, nil, c)`。
  6. **统一回滚恢复规则（凡云端 PASS 后进入 DB 事务失败回滚且重查兜底也未成功）**：事务外立即条件 UPDATE 将本地 SMS flow `consumed_at` 作废（绝不二次使用已 PASS 过的 flow）→ 删冷却键 `sms:cooldown:<phone_hash>` 让用户可立即重发 → 调 `model.RecoverUserAuthFence(userId)`（若本事务推进过 `auth_version`）→ 返回业务错误码 `retry_send_code`（前端提示「操作冲突，请重新获取验证码」并解除倒计时禁用）。

- **`createPhoneUserWithTx` 初始化字段清单**（对齐上游 `InsertWithTx` 除 AffCode 外的全部语义）：
  - `Username = "u" + 8位随机小写字母数字`（长度 9，预查唯一）、`DisplayName = "用户" + 手机尾号4位`。
  - `Password = ""`、`Email = ""`（`Email` 在 `model/user.go:88` 仅普通非唯一索引 `gorm:"index"`，`ensureEmailAvailableWithTx` 对空串直接放行，多用户空串完全安全）。
  - `Role = common.RoleCommonUser`、`Status = common.UserStatusEnabled`、`Group = "default"`、`Quota = common.QuotaForNewUser`（**必赋**，与上游赠送额度及 `FinishInsert` 的赠送日志保持一致）、`AffCode = 10位62进制随机串`（预查唯一，插入撞唯一索引时外层有界重试）、`user.SetSetting(dto.UserSetting{})`。

### 4.2 微信扫码登录（普通 `intent="login"`）完整链路

**① 发起：`POST /api/apiduo/auth/wechat/start`（匿名，自有 IP 限流 `AWXS`）**
- 请求 JSON 只允许 `intent ∈ {"login", "dormant_wechat"}`（主动绑定走 §4.4 独立 `/wechat/bind/start`）。`intent="dormant_wechat"` 时必须带 `device_id` 且通过 `__Host-device_<device_id>` Cookie 校验 `step_challenge` 有效未过期，并在 Payload 记录 `device_parent_id: device_id`。
- 生成 `cookie_id`（8 位字母数字）并调 `CreateAuthFlow`：`Purpose="wx_start"`, `Intent=intent`, TTL 5min，Payload `{origin: 发起站BrandSite.public_origin（按请求Host从白名单查出，严禁直接用请求Origin头）, cookie_id, biz_kind: intent, device_parent_id}`。`state` 直接使用返回的 `flowToken` 本体（高熵随机 base64url 字符串，符合微信 `state` 字符集要求）。
- 种 `__Host-wx_flow_<cookie_id>=<flowToken>` Cookie（`Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=300`，种在当前发起品牌站域下）。
- 返回 `{auth_url: "https://open.weixin.qq.com/connect/qrconnect?appid=<appid>&redirect_uri=" + url.QueryEscape("https://passport.tokenduo.cn/api/apiduo/auth/wechat/callback") + "&response_type=code&scope=snsapi_login&state=" + url.QueryEscape(flowToken) + "#wechat_redirect", wx_cid: cookie_id, expires_in: 300}`。
- 前端把 `wx_cid` 写入本标签 `sessionStorage.setItem("wx_cid", cookie_id)`，然后整页 `window.location.href = auth_url` 跳转。

**② 中心域回调：`GET /api/apiduo/auth/wechat/callback?code=...&state=...`（部署在中心域实例，与发起站同库）**
- 校验 `state`（即 `wx_start` flowToken）存在对应 `Purpose="wx_start"` 未消费未过期 flow，取出 `Payload`。
- 调微信 `sns/oauth2/access_token`（`appid`/`secret`/`code`/`grant_type=authorization_code`，超时 5s），检查 `errcode` 为空或 0，拿到 `openid`/`unionid`。失败返回静态友好 HTML 错误页。
- 在**同一短事务**内：按 `token_hash` 消费 `wx_start` flow（断言 `RowsAffected==1`）→ 创建中心一次性交换票据 `auth_flows`（`Purpose="wx_exchange_ticket"`, `Intent="exchange"`, TTL **60 秒**，Payload 存 `{origin, openid, unionid, appid, biz_kind: Payload.biz_kind, cookie_id: 原发起cookie_id, verifier_sha256: hex(SHA256(原wx_start flowToken)), device_parent_id, parent_pending_id}`）。
- 中心域**不写任何登录会话 Cookie**，返回 `302 Location: {origin}/api/apiduo/auth/wechat/redeem?tid=<exchangeFlowToken>`（`origin` 严格来自 DB Payload 白名单值，防开放重定向）。

**③ 发起站核销：`GET /api/apiduo/auth/wechat/redeem?tid=...`（普通登录/休眠补验入口；主动绑定入口见 §4.4）**
- 按 `tid` 读 `wx_exchange_ticket`（`Purpose="wx_exchange_ticket"`, `Intent="exchange"`）预检未消费未过期，取出 `Payload.cookie_id` 与 `origin`。**校验当前请求 Host 对应的 BrandSite `public_origin` 与 `Payload.origin` 完全一致**（在 `brand-b.com` 发起的票据绝不能被拿去 `tokenduo.cn` 兑换）。
- 读发起站 Cookie `__Host-wx_flow_<cookie_id>`，计算 `hex(SHA256(cookieVal))` 与 `Payload.verifier_sha256` 用 `subtle.ConstantTimeCompare` 比较：**不等则返回友好 HTML 错误页且不消费票据**（Login CSRF 票据注入彻底无效）。
- 相等则在短事务内消费 `wx_exchange_ticket`（断言 `RowsAffected==1`）→ 创建本站交接 flow `auth_local_handoff`（`Purpose="auth_local_handoff"`, `Intent` 存 `biz_kind`（`"login"` 或 `"dormant_wechat"`）, TTL **120 秒**，Payload 存 `{openid, unionid, appid, cookie_id: 新handoff cookie_id, device_parent_id}`）→ 种：
  - `__Host-auth_handoff_<cookie_id>=<原始handoffToken>`（`HttpOnly; Path=/; Secure; SameSite=Lax; Max-Age=120`）
  - `__Host-auth_handoff_hint_<cookie_id>=<cookie_id>`（**非 HttpOnly**、`Path=/; Secure; SameSite=Lax; Max-Age=120`）
- 同时下发 `Max-Age=0` 清除已用完的 `__Host-wx_flow_<cookie_id>` Cookie，**302 跳转到 `{origin}/console`**（无 query 票据）。

**④ 前端 `<AuthHandoffBridge />` 与 `POST /api/apiduo/auth/wechat/handoff`**
- 前端触发：只检查本标签 `sessionStorage.getItem("wx_cid")`（格式 `^[A-Za-z0-9]{8}$`）；若存在，向 `POST /wechat/handoff` 提交 `{handoff_id: wx_cid, confirm_switch: false, current_sid: useAuthStore.getState().auth.session?.sid || ""}`。
- **重试保护**：只有收到后端明确成功或终态业务响应（非网络错误/非 5xx）后才 `sessionStorage.removeItem("wx_cid")`；网络超时保留 `wx_cid` 并展示「点击继续完成登录」按钮。
- 后端 `handoff` 逻辑（纯匿名路由，声明 `accessTokenAnyRule`）：
  1. 读 `__Host-auth_handoff_<handoff_id>` Cookie 得原始 token，预检 `auth_local_handoff` flow（未消费未过期，`Payload.cookie_id == handoff_id`）。
  2. 按 `flow.Intent` 分流：

  **分支 1：`Intent == "login"`（普通微信登录）**
  - 查微信是否已绑定账号 U（`uai JOIN users` 过滤软删启用，`Provider="wechat_open"`, `AppId=appid`, `SubjectHash` 匹配，且 `ap_wx_open` claim 归属同一 `UserId`）：
  - **已绑定账号 U**：
    - **新设备 QRLJacking 闸**：若 `U` 绑定了手机号且 `U` 有资产，且当前请求无有效 `__Host-known_dev`（或验签后 `uid != U.Id`）：
      - 在统一事务内（先锁 `users` → 消费 `auth_local_handoff`）创建 `step_challenge`（`Purpose="step_challenge"`, `Intent="device_sms"`, `UserId=U.Id`, TTL 10min，Payload `{kind:"device_sms", auth_version:U.AuthVersion, failed_attempts:0, cookie_id}`），种 `__Host-device_<device_id>` Cookie，返回 `{next_step:"device_sms_required", device_id, phone_masked: 脱敏手机号}`。后续走 §4.5 `device/verify` 完成确认并登录。
    - 否则在事务内（锁 `users` → 消费 `auth_local_handoff`）仅更新 **`wechat_open` 行的 `LastVerifiedAt`**（**绝不刷新 `mobile` 行的 `LastVerifiedAt`**，理由见 §2 第 5 点休眠计时器保护）。提交后 `setupLogin(U, nil, c)`（`login_method="wechat"`）。
  - **未绑定账号**：
    - 事务内消费 `auth_local_handoff` → 创建 `wechat_pending`（`Purpose="wechat_pending"`, `Intent="bind_phone"`, `UserId=0`, TTL **10 分钟（600s）**），`Payload` 存 `{status:"awaiting_phone", openid, unionid, appid, cookie_id}`，种 `__Host-wx_pending_<pending_id>=<原始pendingToken>`（`HttpOnly; Path=/; Secure; SameSite=Lax; Max-Age=600`）。
    - 返回 `{next_step:"verify_phone_for_wechat", pending_id, expires_in:600}`。前端把 `pending_id` 存入 `sessionStorage["active_wx_pending_id"]` 并由 `<AuthHandoffBridge />` 渲染 `PhoneVerifyForWechatCard`。

  **分支 2：`Intent == "dormant_wechat"`（休眠闸选微信补验）**
  - 读 Cookie `__Host-device_<device_parent_id>` 并预检父 `step_challenge`（`Intent="dormant"`，未消费未过期，`UserId` 有效，`auth_version` 与当前用户一致）。
  - 校验扫出的 `(appid, openid)` 对应的 `wechat_open` 身份归属的 `user_id` **等于 `step_challenge.UserId`**（必须是该账号已绑定的微信，候选其它微信一律拒绝且不消费父 `step_challenge`）。
  - 匹配通过则在统一事务内（锁 `users` → 按 `token_hash` 升序消费 `auth_local_handoff` 与 `step_challenge` → 更新 `mobile` 行 `LastVerifiedAt=now`）提交 → 签发签名 `__Host-known_dev` → 若 `step_challenge` 的 `resume_pending_id` 非空则种一次性非敏感 Cookie `wx_resume_pid=<resume_pending_id>`（`Path=/; Secure; SameSite=Lax; Max-Age=600`）→ 调用 `setupLogin(user, nil, c)`。
  - 前端 `AuthHandoffBridge` 在登录态变为已登录时统一检查 `wx_resume_pid` Cookie：有则读出其值、下发过期清掉该 Cookie、清 `sessionStorage.resume_pending_id`，并据此弹微信绑定确认卡（对 `/otp` 二验跳转同样有效）。

**切号保护（`login` 分支调 `setupLogin` 之前执行）**：若 `handoff` body 里 `current_sid != ""` 且 `confirm_switch == false`，后端检查该 `current_sid` 对应的用户会话仍有效且其 `user_id != 本次将登录的 user_id` → **不消费 `auth_local_handoff`**，返回 `{next_step:"switch_account_confirm", handoff_id}`；前端弹确认框，用户点确认后重发 `{handoff_id, confirm_switch:true, current_sid}` 后端才消费 handoff 并调 `setupLogin`。

### 4.3 微信未绑手机号后的补验与归并（`wechat_pending` 状态机）

`wechat_pending` 状态：`awaiting_phone → awaiting_login → awaiting_confirmation → consumed`（或取消/过期）。
- **① 发验证码**：`POST /wechat/pending/sms/send`（匿名，限流 `AWPS`）body `{pending_id, captcha_param}`：读 `__Host-wx_pending_<pending_id>` Cookie 得 token，查 `wechat_pending`（`Purpose="wechat_pending"`, `Intent="bind_phone"`）确认未消费未过期、`Payload.cookie_id == pending_id`、状态为 `awaiting_phone` → 人机验证 + 共享全局 60s 冷却/日限额 → PNVS `SchemeName="apiduo_wxbind"` → 写 SMS flow（`Purpose="auth_sms"`, `Intent="wx_bind"`, TTL 5min，Payload 含 `phone_e164, subject_hash, gen: INCR sms:gen:wxbind:<hash>, failed_attempts:0, parent_pending_id: pending_id, cookie_id`）→ 种 `__Host-wx_sms_<cookie_id>` Cookie（值为 SMS flow 原始 token）。返回 `{flow_id: cookie_id, resend_after: 60}`。
- **② 提交验证**：`POST /wechat/complete-bind-phone`（匿名，限流 `AWVB`）body `{pending_id, flow_id, code}`：
  - 校验 `wechat_pending` Cookie 与状态 `awaiting_phone`；按 `Purpose="auth_sms", Intent="wx_bind"` 读 `flow_id` 对应的 SMS flow（通过 `__Host-wx_sms_<flow_id>` Cookie 读 token）并核对 `Payload.parent_pending_id == pending_id`、Redis `sms:gen:wxbind` 代次一致。
  - CAS 递增 SMS flow `failed_attempts`（≥5 作废）→ 事务外调 PNVS `CheckSmsVerifyCode`（`SchemeName="apiduo_wxbind"`）得 `PASS` → 查手机号是否已有账号：
  - **分支 A：手机号未注册** → 在单一 `DB.Transaction` 内（无旧 `users` 行，先按 `token_hash` 升序消费 SMS flow 和 `wechat_pending` flow → `createPhoneUserWithTx` 建用户 → `ClaimExternalIdentityWithTx` 写 `ap_mobile` 和 `ap_wx_open` 两条 claim + 插两条 `uai`）一次提交。若 `ap_wx_open` 已被其它账号并发认领或手机号被并发注册（claim 冲突）→ 事务回滚并按 §9.3 作废已 PASS 的 SMS flow + 释放冷却；随后**重查一次当前微信 openid 是否已被并发绑定**（若已被绑定到刚才那个手机号对应账号则转为正常微信登录路径，否则返回明确提示重试）。提交成功后 `FinishInsert(0)` + `PublishUserAuthCache` → `setupLogin(newUser)`。
  - **分支 B：手机号已有账号 A**：
    1. 在一个短事务内：消费 `wx_bind` SMS flow（断言 `RowsAffected==1`）并用自有 `UpdateAuthFlowCASWithTx` 更新 `wechat_pending` 的 `user_id` 列为 `A.Id`、`expires_at` 为 `min(原expires_at, now+10min)`、Payload 更新为 `{status:"awaiting_login", openid, unionid, appid, expected_user_id: A.Id, auth_version: A.AuthVersion, cookie_id}`（原字段全保留）。下发更新后的 `Max-Age` 刷新 `__Host-wx_pending_` Cookie。
    2. 前端把 `pending_id` 存入 `sessionStorage["resume_pending_id"]`（跨 `/otp` 跳转持久保留）。
    3. 检查账号 A 是否命中 **90 天休眠闸**：若命中，则创建 `step_challenge`（`Intent="dormant"`, `UserId=A.Id`, `Payload` 记 `resume_pending_id: pending_id`）并种 `__Host-device_` Cookie，返回 `{next_step:"dormant_verify", device_id}`；用户完成 `device/verify` 补验后登录 A（`device/verify` 同样支持通过 `wx_resume_pid` Cookie 透传 `resume_pending_id`）。
    4. 未命中休眠闸则**直接调 `setupLogin(A, nil, c)`（`c.Set("login_method", "sms")`）**：A 有 TOTP/Passkey 二验要求时上游返回 challenge，前端 `handleLoginResult` 自动跳 `/otp`（Cookie 与 `sessionStorage` 均保留）；A 无 MFA 直接登录成功。
    5. 用户完整登录 A 后（`authStore` 变为已登录态），前端 `<AuthHandoffBridge />` 检测到已登录且 `sessionStorage["resume_pending_id"]`（或 `wx_resume_pid` Cookie）存在 → 自动调 `GET /wechat/pending-bind?pending_id=<id>`（挂 `UserAuth`）→ 后端校验当前会话 `identity.UserID == flow.Payload.expected_user_id`、`identity.UserAuthVersion == flow.Payload.auth_version`、Cookie `__Host-wx_pending_<pending_id>` 匹配、状态 ∈ `{"awaiting_login","awaiting_confirmation"}` 未过期 → 用自有 `UpdateAuthFlowCASWithTx` 将状态置为 `"awaiting_confirmation"` 并返回 `{pending_id, phone_masked}` → 前端弹确认卡「将微信绑定到当前账号（`138****8000`）？」→ 用户点确认调 `POST /wechat/bind/confirm {pending_id}`。
    - **取消**：用户点取消调 `POST /wechat/pending-cancel` 作废 `wechat_pending` flow 并清 Cookie 与 `sessionStorage.resume_pending_id`（用户已通过手机号+MFA 合法登录的会话保持有效，不受影响）。

### 4.4 主动绑定微信（已登录安全中心发起）与解绑

- **发起**：`POST /wechat/bind/start`（`UserAuth` + `GetSessionAuthIdentity`）→ 创建 `wechat_pending`（`Purpose="wechat_pending"`, `Intent="bind_phone"`, `UserId = identity.UserID` 写列, TTL 10min，`Payload` 存 `{status:"awaiting_confirmation", expected_user_id: identity.UserID, auth_version: identity.UserAuthVersion, cookie_id}`）→ 种 `__Host-wx_pending_<pending_id>` Cookie → 创建 `wx_start` flow（`Purpose="wx_start"`, `Intent="self_bind"`, `UserId`/`SessionId` 列写当前会话，TTL 5min，Payload 存 `{origin, cookie_id: wx_cookie_id, parent_pending_id: pending_id}`）并种 `__Host-wx_flow_<wx_cookie_id>` → 返回 `{auth_url, pending_id, wx_cid}`（前端存 `sessionStorage["active_wx_bind_pending_id"] = pending_id` 与 `sessionStorage["wx_cid"]`？**注意**：主动绑定回跳走 `/wechat/bind/redeem`，不经过 `handoff`，所以**不要写 `sessionStorage["wx_cid"]`** 以免 `<AuthHandoffBridge />` 去调匿名 `handoff`！只写 `active_wx_bind_pending_id` 即可）。
- **回跳**：中心域 `callback` 按通用 `wx_start` 逻辑消费 `wx_start` 并建 `wx_exchange_ticket`（Payload 带上 `biz_kind="self_bind"` 和 `parent_pending_id`）→ 中心域根据 `biz_kind == "self_bind"` **302 到 `{origin}/api/apiduo/auth/wechat/bind/redeem?tid=...`**，其它回 `{origin}/api/apiduo/auth/wechat/redeem?tid=...`。
- **主动绑定核销 `GET /wechat/bind/redeem?tid=...`**：校验当前 Host `origin` 一致 + `__Host-wx_flow_<cookie_id>` 的 `SHA256` 匹配 → 事务内消费 `wx_exchange_ticket` 并用 `UpdateAuthFlowCASWithTx` 把 `{openid, unionid, appid}` 合并写入 `parent_pending_id` 对应的 `wechat_pending` Payload（保持 `status:"awaiting_confirmation"`，校验该 `wechat_pending` 未过期未消费；若已过期返回友好过期页）→ 下发 `Max-Age=0` 清 `__Host-wx_flow_` → 302 到 `{origin}/security`（干净 URL）。
- **确认绑定 `POST /wechat/bind/confirm`**（`UserAuth` + `GetSessionAuthIdentity`）body `{pending_id}`：
  - 前端在安全页加载或收到 `active_wx_bind_pending_id` 时先调 `GET /wechat/pending-bind?pending_id=...`：后端校验会话 `UserId`/`AuthVersion` 匹配、`Payload.expected_user_id == identity.UserID`、Cookie `__Host-wx_pending_<pending_id>` 匹配、状态为 `awaiting_confirmation` 且 `openid` 已非空，返回脱敏提示供用户确认（若 `openid` 仍为空说明扫码回跳未完成，前端提示「等待扫码回调…」轮询重试）。
  - 用户点确认后 `bind/confirm` 在统一事务内：`ValidateAuthSessionWithTx(tx, identity)`（锁 `users`→`user_sessions`）→ 复核 `flow` 未消费、`Payload.expected_user_id == identity.UserID`、`Payload.auth_version == identity.UserAuthVersion`、Cookie token 对应行一致 → `consumeAuthFlowRowsWithTx` 消费 `wechat_pending` → `ClaimExternalIdentityWithTx(tx, "ap_wx_open", wxHash, identity.UserID)`（若该微信已绑其它账号返回冲突提示「该微信已绑定其他账号，请先在原账号解绑」）+ 插 `uai("wechat_open")`（`VerifiedAt=LastVerifiedAt=now`）→ 提交后 `PublishUserAuthCache` → 清 `__Host-wx_pending_` Cookie → 返回 `{success:true}`（**绑定微信不递增 `AuthVersion`**，不影响现有 PAT/会话；写审计日志）。
- **解绑微信 `POST /wechat/unbind`**：已登录会话 + `stepup_grant`（`action="wechat.unbind"`）→ 事务内 `ValidateAuthSessionWithTx` → 消费 grant → 检查解绑后剩余登录方式（`Password != ""` 或存在 `mobile` claim 或有上游已启用的 OAuth 绑定）否则拒绝 → 删 `uai("wechat_open")` 和 `ap_wx_open` claim → **最后** `IncrementUserAuthVersionWithTx` → 提交后 `PublishUserAuthCache` + `RevokeAllUserSessions` 全量踢下线重登。

### 4.5 休眠闸与新设备确认统一处理（`step_challenge`）

- 统一存 `Purpose="step_challenge"`，`Intent` 列 ∈ `{"dormant", "device_sms"}`，`UserId` 列 = 目标账号 ID，`__Host-device_<device_id>` Cookie 值 = 该 flow 的原始 token。
- **`POST /device/sms/send`**（匿名，限流 `ADSM`）body `{device_id, captcha_param}`：校验 `__Host-device_<device_id>` 与 `step_challenge` flow（未消费未过期）→ 服务端查 `UserId` 绑定的 `mobile` 手机号（查不到返回错误）→ 人机验证 + 全局冷却/日限额 → PNVS `SchemeName="apiduo_device"` 发码 → 写 `auth_flows`（`Purpose="auth_device_sms"`, `Intent="device_sms"`, `UserId` 列 = `step_challenge.UserId`, TTL 5min，Payload 含 `phone_e164, gen, failed_attempts:0, parent_device_id: device_id, cookie_id`）→ 种 `__Host-dev_sms_<device_id>` Cookie（值为该 SMS flow token）。返回 `{resend_after:60, phone_masked}`。
- **`POST /device/verify`**（匿名，限流 `ADVR`）body `{device_id, method: "sms"|"password", code?, password?, password_encrypted?, encryption_key_id?}`：
  - 校验 `step_challenge` flow 未消费未过期、`auth_version` 与用户当前 `AuthVersion` 一致、Cookie 匹配。
  - `method="password"`：事务外校验密码哈希（支持加密字段解密）→ 错则 CAS 递增 `step_challenge` 的 `failed_attempts`（满 5 次作废 flow 并在 Redis 记 `user_id` 维度 2h 补验退避）并返回通用失败。
  - `method="sms"`：读 `__Host-dev_sms_<device_id>` Cookie 校验 SMS flow（`Purpose="auth_device_sms"`, `Intent="device_sms"`, `UserId` 列 == `step_challenge.UserId`, `parent_device_id == device_id`）→ CAS 递增其 `failed_attempts`（≥5 作废）→ 云端 `CheckSmsVerifyCode`（`SchemeName="apiduo_device"`）得 `PASS`。
  - 通过后进入**同一 `DB.Transaction`**：`lockForUpdate` 锁 `users`（校验启用与 `AuthVersion`）→ 按 `token_hash` 升序 `ConsumeAuthFlowRowsWithTx` 核销 `step_challenge`（及若 `method="sms"` 一并核销 `auth_device_sms`）→ 更新 `uai("mobile").LastVerifiedAt = now` → 提交后 `PublishUserAuthCache` → 签发签名 `__Host-known_dev` Cookie（180 天）→ 若 `step_challenge` Payload 有 `resume_pending_id` 则种一次性 Cookie `wx_resume_pid`（`Max-Age=600`）→ 调 `setupLogin(user, nil, c)`（`login_method` 按 `"sms"` 或 `"password"` 简短值设置）。
- **`method="wechat"`（休眠补验微信）**：前端直接调 `wechat/start {intent:"dormant_wechat", device_id}`（把返回的 `wx_cid` 写入本标签 `sessionStorage["wx_cid"]`），回跳后走 §4.2 分支 2 闭环。

### 4.6 绑定、换绑、解绑手机号与首次设密码（会话内，全部拒 PAT）

全部挂 `middleware.UserAuth()` + `accessTokenSessionRule`，handler 首行 `identity, ok := middleware.GetSessionAuthIdentity(c)`。

- **会话内发码 `POST /phone/sms/send`**：body `{phone, scene: "bind"|"phone_rebind", captcha_param}`。强制 `scene` 只能这两个值，服务端把 `identity.UserID` 写入 `AuthFlowCreate.UserId` 列、Payload 存 `requester_user_id`；PNVS `SchemeName` 分别为 `apiduo_bind` / `apiduo_rebind`，本地 `Intent` 分别为 `"bind"` / `"phone_rebind"`；共享全局手机号 60s 冷却与日限额。返回 `{flow_id, resend_after:60}`，种 `__Host-sms_flow_<cookie_id>` Cookie。

| 操作 | 请求体 | 固定执行流程（无分支歧义） |
| --- | --- | --- |
| **绑定手机号 `POST /phone/bind`**（仅当前 `uai` 无 `mobile` 记录的用户） | `{grant_token, flow_id, code}` | ① 预读 `grant` flow（`Purpose="auth_stepup_grant", UserId=identity.UserID, SessionId=identity.SessionID`）与 SMS flow（`Purpose="auth_sms", Intent="bind", UserId=identity.UserID` + Cookie `__Host-sms_flow_<flow_id>` + Redis `gen`）→ ② 事务外调 PNVS `CheckSmsVerifyCode`（`SchemeName="apiduo_bind"`）得 `PASS` → ③ **单个 `DB.Transaction`**：`ValidateAuthSessionWithTx(tx, identity)` → 按 `token_hash` 升序 `ConsumeAuthFlowRowsWithTx` 消费 `grant` 与 SMS flow（复核 Payload `action=="phone.bind"` 与 `context_hash` 匹配该手机号）→ `ClaimExternalIdentityWithTx("ap_mobile", ...)` + 插 `uai("mobile")` → **最后** `IncrementUserAuthVersionWithTx` → 提交后 `PublishUserAuthCache` + **`RevokeAllUserSessions`** 返回 `{next_step:"relogin_required"}`。回滚按 §9.3 作废 SMS flow + 清冷却 + `RecoverUserAuthFence` 并返回 `retry_send_code`。 |
| **换绑手机号 `POST /phone/rebind`** | `{grant_token, flow_id, code}` | 与 `phone/bind` 同构，差异：先从 `flow_id` 读 SMS flow 得目标 `newPhoneE164`，校验 `grant` 的 `action=="phone.rebind"` 且 `context_hash == hex(SHA256("phone.rebind\x00" + newPhoneE164))` → PNVS `SchemeName="apiduo_rebind"` 核验 → 事务内核销两 flow（`Intent="phone_rebind"`）并更新现有 `uai("mobile")` 行的 `Subject`/`SubjectHash`/`VerifiedAt=now`/`LastVerifiedAt=now` + 删除旧 `ap_mobile` claim 并 `ClaimExternalIdentityWithTx` 新 `ap_mobile` claim + `IncrementUserAuthVersionWithTx` → 提交后 `RevokeAllUserSessions` 强制全端重登。 |
| **初始设密码 `POST /password/set-initial`** | `{grant_token, password, password_encrypted?, encryption_key_id?}` | ① 事务外校验密码强度（≥8 位、top 3000 弱口令黑名单、不含手机号尾 6 位与连续重复字符）并解密 → ② 独立事务用 `model.ConsumeAuthFlowWithAction(grantToken, {Purpose:"auth_stepup_grant", UserId:identity.UserID, SessionId:identity.SessionID}, func(tx, flow) { 校验 ValidateAuthSessionWithTx(tx, identity) 与 Payload action=="password.set_initial" && context_hash 匹配 })` 消费 grant（外层未锁 `users`，无跨连接自死锁）→ ③ 调 `model.ChangeUserPassword(identity, &model.User{Password: pwd}, true)`（若回滚则 `RecoverUserAuthFence`）→ ④ `model.PublishUserAuthCache(identity.UserID)` → ⑤ `service.AdvanceCurrentSessionToUserVersion(identity, "password_set")`（**全程传同一个旧 `identity`**）→ ⑥ 返回 `data := authRotationData(bundle); data["has_password"] = true`。若③已成功但⑤失败：先 `RecoverUserAuthFence` 再明确返回「密码已设置成功，请重新登录」。 |
| **解绑手机号 `POST /phone/unbind`** | `{grant_token}` | 事务内 `ValidateAuthSessionWithTx` → 消费 grant（`action="phone.unbind"`）→ 检查剩余登录方式（密码非空或仍有微信/其它 OAuth）→ 删 `uai("mobile")` 与 `ap_mobile` claim → `IncrementUserAuthVersionWithTx` → 提交后 `RevokeAllUserSessions`。 |

- **改已有密码**：直接复用上游 `PUT /api/user/self` 密码分支（有密码用户上游 policy 自动提供 `password`/`two_fa`/`passkey` step-up 方法，前端有上游现成 `change-password-dialog.tsx`）。纯手机用户在完成一次 `password/set-initial` 后即可正常使用上游该弹窗。

### 4.7 自有 Step-up 重新认证（`stepup_grant`，0 上游 `security_verification.go` 改动）

- **因子决策表**（依据 `model.GetUserVerificationState(userId)` 与 `uai` 手机号绑定情况，读取 `HasTwoFA`/`HasPasskey`/`HasPassword` 真实状态）：
  | 用户状态 | 允许的 step-up `method` | 备注 |
  | --- | --- | --- |
  | `HasTwoFA == true` | `2fa`（TOTP 或备份码）、`passkey`（若 Passkey 开关启用） | **不允许降级用纯密码或纯短信**过换绑/解绑等高危操作（防 SIM Swap） |
  | `HasTwoFA == false` 且 `HasPasskey == true` | `passkey`、`password`（若 `HasPassword`） | — |
  | 仅 `HasPassword == true`（无 2FA 无 Passkey） | `password` | — |
  | 三者皆无（纯手机 `hasMobile`） | `sms` | **只发往服务端查到的当前绑定手机号**；且要求该手机号 `VerifiedAt` 距今 **≥24h**（新绑手机号 24h 内不允许仅凭短信做敏感 step-up） |

- **入口 1：`POST /step-up/verify`**（会话，限流 `userRateLimitFactory(20, 600, "ASUV")`）body `{action, target_phone?, method: "password"|"2fa"|"sms", code?, password?, password_encrypted?, encryption_key_id?}`：
  - `action` 枚举白名单：`"phone.bind"`, `"phone.rebind"`, `"phone.unbind"`, `"wechat.unbind"`, `"password.set_initial"`。
  - `context_hash` 计算：`action=="phone.rebind"` 时强制 `target_phone` 必填并规范化，`context_hash = hex(SHA256("phone.rebind\x00" + e164))`；其余 action 强制 `target_phone` 为空，`context_hash = hex(SHA256(action + "\x00" + strconv.Itoa(identity.UserID)))`。
  - `password` 验证：事务外 `model.GetUserById(identity.UserID, true)` + 解密（若 `PasswordLoginEncryptionEnabled`）+ `common.ValidatePasswordAndHash`。
  - `2fa` 验证：`model.GetTwoFAByUserId` + `service.VerifyTwoFactorCode`（自带 TOTP 时间窗防重放与失败锁定，错误提示「请输入验证器上最新显示的验证码」）。
  - `sms` 验证：先调 `POST /step-up/sms/send`（会话 + `userRateLimitFactory(10, 600, "ASUS")`）发码——写 `Purpose="auth_stepup_sms"`, `Intent="stepup"`, `UserId` 和 `SessionId` **列都写入当前会话值**，PNVS `SchemeName="apiduo_stepup"`，共享手机号全局冷却与日限额，种 `__Host-st_sms` Cookie；`step-up/verify` 带 `method="sms"` 时校验该 Cookie 与 flow 的 `UserId`/`SessionId` 列与当前会话一致 + PNVS `CheckSmsVerifyCode`（`SchemeName="apiduo_stepup"`）PASS，并在签发 grant 的同一事务里按统一锁序（`users` 无锁需求→按 `token_hash` 升序）核销 `auth_stepup_sms` flow（防重放）。
  - 签发 `stepup_grant`：`Purpose="auth_stepup_grant"`, `Intent=""`, `UserId=identity.UserID`, `SessionId=identity.SessionID`, TTL **300s（5 分钟）**，Payload `{action, context_hash, method, user_auth_version: identity.UserAuthVersion, session_version: identity.SessionVersion}`，返回 `{grant_token: 原始flowToken}`（前端直接持有并提交给业务接口，无需 Cookie）。
  - 业务接口消费 `grant_token` 时在统一 `DB.Transaction` 里先 `ValidateAuthSessionWithTx` 再按 `token_hash` + `Purpose` + `UserId` + `SessionId` 列条件核销（用 `consumeAuthFlowRowsWithTx` 原子 UPDATE，并在同事务内 SELECT Payload 核对 `action`、`context_hash`、`user_auth_version == identity.UserAuthVersion`、`session_version == identity.SessionVersion`——注意核对顺序：**先 `SELECT` 校验 Payload 内容再执行条件 UPDATE 消费**，或者先消费后校验不符则返回 error 回滚整事务，后者更省一次查询且失败回滚不消费，推荐后者）。

- **入口 2：Passkey Step-up 桥（`passkey-prepare` + `exchange-proof`，复用上游 WebAuthn 验证与 proof 签发）**
  - 已核实上游事实：`POST /api/user/passkey/verify/begin` 与 `/finish` 已存在（挂 `UserAuth`，`router/api-router.go:144-145`），内部调 `RequireVerificationMethod` 检查 policy 支持 `passkey`（上游 policy 对所有非 `Login`/`ChannelKeyRead` 等 scope 在 `HasPasskey` 时都返回 `passkey` 可用），验证 WebAuthn 签名后签发绑定 `(scope, ContextHash, UserID, SessionID, AuthVersion)` 的上游 `proof_token`。上游 `BindVerificationOperation` 支持 `Scope="account.binding.bind"` 且 `Context={"provider":"wechat","code":"<1~128位字符串>"}`（`service/security_verification.go:205-209`），`code` 完全由调用方指定并纳入 `ContextHash`。
  - 流程：
    1. 前端调 `POST /step-up/passkey-prepare {action, target_phone?}` → 后端校验 `action` 合法与 `HasPasskey` → 生成 32 hex 随机 `nonce`，写 `auth_flows`（`Purpose="auth_pk_nonce"`, `Intent=""`, `UserId`/`SessionId` 列写当前会话，TTL 3min，Payload `{nonce, action, context_hash}`）→ 返回 `{nonce, scope: "account.binding.bind", context: {provider: "wechat", code: nonce}}`。
    2. 前端用返回的 `scope` 和 `context` 调上游原生 `POST /api/user/passkey/verify/begin`（带会话 Bearer access token）→ 拿到 WebAuthn assertion options 完成指纹/人脸 → 调上游 `POST /api/user/passkey/verify/finish` → 拿到上游 `proof_token`。
    3. 前端调自有 `POST /step-up/exchange-proof {proof_token, nonce}` → 后端先按 `UserId`/`SessionId` 列出当前会话未消费未过期的 `auth_pk_nonce` flow（`GetAuthFlow` 无法按 UserId 单独列表时用 `DB.Where("user_id = ? AND session_id = ? AND purpose = ? AND consumed_at IS NULL AND expires_at > ?", ...).Find(&flows)` 在自有 `model` 文件写一个小查询函数），在内存匹配 `Payload.nonce == nonce` 的那条并取出原始业务 `action`/`context_hash` → 调用 `service.ConsumeOperationProof(proofToken, identity, service.VerificationOperation{Scope: "account.binding.bind", Context: json.RawMessage(构造的 {"provider":"wechat","code":nonce})})` 核销上游 proof（独立事务提交）→ 断言返回的 `authorization.Method == service.VerificationMethodPasskey`（防拿密码 proof 冒充！）→ 通过后在新事务里核销该条 `auth_pk_nonce` flow 并签发自有 `stepup_grant`（`method="passkey"`，`context_hash` 使用 `auth_pk_nonce` 里保存的真实业务目标哈希）。
    - 三层绑定（WebAuthn 真实签名 + 上游 proof `ContextHash` 含 nonce + 自有业务目标 `context_hash`），零上游文件改动，安全性完备。

---

## 5. 外部服务接入参数与风控细节

### 5.1 阿里云 PNVS「短信认证」

| 参数 | 定案值 | 依据与纪律 |
| --- | --- | --- |
| `PhoneNumber` / `CountryCode` | 11 位大陆手机号（官方示例为 `186****0000` 11 位号码，不传 `+86` 前缀）/ `"86"` | 仅支持大陆号码；字段名以官方 Go SDK `dypnsapi-20170525` 结构体为准 |
| `SignName` | **env `PNVS_SIGN_NAME`**（必填） | 起步期使用平台赠送签名（显示赠送服务商名称，非自有品牌名）；P1.5 企业签名报备通过后切自有签名 |
| `TemplateCode` | **env `PNVS_TEMPLATE_CODE`**（必填） | 与赠送签名配套的赠送模板 CODE |
| `TemplateParam` | **`{"code":"##code##","min":"5"}`** | **铁律**：官方 `CheckSmsVerifyCode` 文档明确只有 `{"code":"##code##",...}` 是 API 动态生成码可被平台核验；传固定数字（如 `{"code":"123456"}`）阿里云**无法校验**！若所选赠送模板没有 `min` 变量则按模板实际占位符只传 `{"code":"##code##"}`（上线前用真实号码实测一条确认模板变量匹配） |
| `SchemeName` | 6 个固定常量（均 ≤20 字符）：`apiduo_login` / `apiduo_wxbind` / `apiduo_bind` / `apiduo_rebind` / `apiduo_stepup` / `apiduo_device` | 核验接口 `SchemeName` 必须与发送时**完全相同**；各方案云端码互相独立，不会跨方案 `DuplicatePolicy=1` 冲码；本地 `Purpose`/`Intent` 再隔离一层防跨接口混用 |
| `CodeLength` / `CodeType` | `6` / `1`（纯数字） | `CaseAuthPolicy` 默认 1 |
| `DuplicatePolicy` | **`1`**（重发覆盖旧码） | 60s 全局冷却必须在调 PNVS 之前用 Redis `SET NX` 原子预占，防刷发送冲掉用户手上旧码 |
| `ReturnVerifyCode` | **`false`** | 官方默认是 `true` 会返回明文验证码，必须显式关闭 |
| `ValidTime` | `300`（5 分钟，与本地 flow TTL 一致） | 防云端/本地有效期错位 |
| 超时 | 发码 4s、核验 4s（使用 `context.WithTimeout`） | 控制协程与连接占用 |

- **RAM 最小权限**：只授权 `dypns:SendSmsVerifyCode` 和 `dypns:CheckSmsVerifyCode`（注意 RAM Action 前缀是 **`dypns:`**，不是接口域 `dypnsapi`），AK 只写服务器 `.env`（`PNVS_ACCESS_KEY_ID` / `PNVS_ACCESS_KEY_SECRET`），不入库、不进代码仓库或 `.env.example` 真值、不进日志。阿里云控制台设消费告警。
- **计费认知**：PNVS 短信认证**核验接口免费**，费用按运营商回执成功的短信发送计收——因此防刷重心在**发码前的频控与预算熔断**，而不是等核验端拦截。

### 5.2 人机验证：阿里云验证码 2.0（国内默认）

- **RAM 权限**：Action 是 **`yundun-afs:VerifyCaptcha`**（不是 `VerifyIntelligentCaptcha`），只给这一条最小权限。`SceneId` 由服务端 env 固定传入（不信任客户端 `SceneId`），前端只传回调拿到的 `CaptchaVerifyParam`。
- **通过判定**：必须同时满足 `Success == true`、`Result.VerifyResult == true`、**`Result.VerifyCode == "T001"`**。
  - `T002`（超单租户默认 1000 QPS 自动容灾放行，此时平台**不具备防护能力**）和 `T005`（测试模式）**一律不视为真人通过**，转入下方 PoW 降级流程并立即告警。
  - 拦截码（`F008`/`F018` 重放、`F019` 超 90s 未提交、`F014` 超 20min 初始化过期、`F012` SceneId 不符等）一律拒绝并要求重新验证。
- **本地防重放**：取响应中的 **`Result.CertifyID`**（官方字段名是 `CertifyID`），前端初始化禁止传自定义 `UserCertifyId`（否则平台原样返回该自定义值，攻击者可碰撞占位），后端 `SET captcha:cid:<CertifyID> 1 NX EX 3600` 原子去重。
- **降级策略（不盲目 Fail-Closed 变 DoS，也不 Fail-Open 裸奔）**：
  - 超时 1.5s + 重试 1 次（总预算 ≤3.5s）；网络持续异常或收到 `T002`/`T005` 时，要求客户端额外完成服务端签发的 **SHA-256 PoW 挑战**（`SHA256(challenge || nonce)` 前 20 bit 全 0，约 2–4 秒本地计算，`challenge` 存 `auth_flows` TTL 5min 一次性原子消费且绑定来源 IP），同时该 IP 发码限额收紧至 1/3 并立即发企业微信告警。
  - 若短信通道 PNVS 自身故障不可用：直接 fail-closed 503，绝不无验证码放行登录。

### 5.3 防刷六层与预算熔断（所有键不带品牌站 ID，全站矩阵共享）

1. 人机验证（§5.2）。
2. 手机号全局冷却 `sms:cooldown:<phoneHash>`（Redis `SET NX EX 60` 预占，跨全部 6 个发码入口共享）+ 单手机号日发送上限 10 条/天（原子 Lua 计数）。
3. 来源 IP 限流：IPv6 先经 `netip.Addr` 掩码归一化为 `/64`（IPv4 原样）再拼 key；自有 `rateLimitFactory` 限制每分钟请求速率 + Redis 滑窗限制单 IP(/64) 每小时发码条数（默认 20 条/小时）。
4. 防爆破：单 SMS flow `failed_attempts` CAS 满 5 次作废 + `手机号×来源IP(/64)` 1h 错 15 次只封该来源对该号验证 2h（不全局锁手机号）；`step_challenge` 密码补验满 5 次作废并按 `user_id` 退避 2h。
5. **全站日预算熔断**：Redis 原子日累计发送条数，达到阈值（默认 2000 条或估算 ¥100/天，env 可调）立即熔断所有匿名发码接口返回 429，页面提示改用密码登录，并触发企业微信 webhook 告警。同时监控「发码/验码成功率」，异常刷量 IP 段自动提升 PoW 难度。
6. **审计与脱敏**：只记脱敏手机号 `138****8000`、哈希前 12 位、IP、UA、结果码；**绝不记验证码明文、`openid` 原文、flow token、`access_token`、AK/SK**；`user_auth_identities` 的 `Subject` 字段标 `json:"-"` 防误序列化。

---

## 6. 微信生态、多品牌与 Passkey 边界

1. **微信生态三端扩展（P2，预留架构位）**：
   - P1 只上 PC 网站应用扫码（`qrconnect`），它要求回调域已备案。
   - P2 加微信内置浏览器 H5：若有认证服务号，`snsapi_base` 静默授权网页授权域名只配 `passport.tokenduo.cn` 一个（公众号授权域名上限 2 个的限制通过全部回中心域再跳回品牌站化解）；无服务号时微信内置浏览器默认展示手机号验证码登录。
2. **多品牌扩展方式（P1 静态配置，分钟级上线）**：
   - 环境变量 `APIDUO_BRAND_SITES_JSON`（静态 JSON 数组，启动解析并强校验，非法配置启动报错 fail-fast）：
     ```json
     [
       {"hosts":["tokenduo.cn"],"public_origin":"https://tokenduo.cn","site_name":"Tokenduo","logo":"","surface":"coding","icp_number":"苏ICP备2026109671号-2","auth_methods":["mobile","wechat"],"mobile_register_enabled":true,"password_login_enabled":false,"plan_ids":[]},
       {"hosts":["jieapi.cn"],"public_origin":"https://jieapi.cn","site_name":"JieAPI","logo":"","surface":"full","icp_number":"苏ICP备2026109671号-1","auth_methods":["password","mobile","wechat"],"mobile_register_enabled":true,"password_login_enabled":true,"plan_ids":[]}
     ]
     ```
   - 按请求 `Host`（去端口小写）精确匹配 `hosts`；`public_origin` 的 Host 必须 ∈ `hosts`（防误配成其它域名导致回跳钓鱼）。
   - **回跳 origin 落点（0 上游文件改动）**：`CodingPublicOriginForRequest`（OWN `controller/apiduo_coding_surface.go`）、`RedirectBaseForRequest`（OWN `oauth/redirect_origin.go`）内部先查 BrandSites 命中返回 `public_origin`，未命中走原有 env 逻辑（存量 100% 兼容）。支付回跳与登录回跳全部只从 `BrandSites.public_origin` 取，**绝不直接拼请求 `Host` 头**。
   - 品牌名/Logo/备案号展示：自有 `/api/apiduo/auth/site-config` 按 Host 返回 `site_name`、`logo`、`icp_number` 等公开展示字段，登录页与安全页自有组件优先读它；同时后台把全实例的 `coding_plan_setting.site_branding` 修正为合理默认值，避免 coding 站显示「接JieAPI」。
   - 新站上线流程：ICP 备案（同主体新增网站备案）→ DNS 解析 → nginx vhost（含 `set_real_ip_from` 与 access log query 脱敏）→ `APIDUO_BRAND_SITES_JSON` 和 `SESSION_COOKIE_TRUSTED_URL` 加该 Origin 并滚动重启 → 微信后台**无需改动**。诚实说明：因 `SESSION_COOKIE_TRUSTED_URL` 只在启动加载，**新开不同根域站需要改一次 env 并滚动重启（分钟级）**，不宣称「后台填表免重启」。
3. **旧 OAuth 入口隔离**：上游 `/api/oauth/:provider` 与 `/oauth/:provider` 是动态通配路由（含匿名 `state` 未绑浏览器 Cookie 的 Login CSRF 问题），**P1 品牌站默认关闭所有上游 OAuth 提供商开关**（GitHub/OIDC/自定义 OAuth 均不启用），前端只展示 `BrandSite.auth_methods` 白名单方式，**不靠 nginx 枚举静态 provider 名称做拦截**。未来若需在品牌站开上游 OAuth，先修上游 `GenerateOAuthCode` 绑定浏览器 Cookie（单独立项）。
4. **Passkey 边界**：`PasskeyCredential.UserId` 是单列唯一索引（每用户 1 条 Passkey），RP ID 绑定注册时域名。P1 保持各站 Passkey 在原注册域名使用（如主站 `jieapi.cn` 的 Passkey 继续在 `jieapi.cn` 用），**P1 不做「所有品牌站通用 Passkey」迁移承诺**。未来 P2 若统一中心 RP，须评估凭据重录，届时单独立项。

---

## 7. 前端集成与响应契约（冻结）

### 7.1 登录页布局与交互

- 自有目录 `web/src/features/apiduo-login/`（OWN 文件）直接改造，**不动上游 `user-auth-form.tsx` 与 `routeTree.gen.ts`**。
- 登录方式 Tab 按当前 BrandSite 的 `auth_methods`（来自 `/api/apiduo/auth/site-config`）排序：**`mobile`（手机号验证码）默认第一 Tab**，其次 `wechat`（微信扫码入口），`password`（密码登录）仅在该站 `password_login_enabled == true` 时展示。
- 手机号 Tab：手机号输入框 + 阿里云验证码 2.0 组件 + 6 位验证码框（60s 倒计时）+「登录 / 未注册自动创建账号」按钮 + 《用户协议》《隐私政策》展示（按合规开关）+ 简短 SMS 安全提示。收到 `dormant_verify` 指令时原地切换到对应的补验卡片（不丢 flow Cookie）。
- 微信 Tab：PC 点击「微信扫码登录」调 `POST /wechat/start {intent:"login"}` 拿 `auth_url`，存 `sessionStorage.wx_cid` 后整页跳转；页面上附 QRLJacking 防钓鱼提示文案。

### 7.2 `<AuthHandoffBridge />` 组件职责与挂载

- 挂载位置：**`web/src/features/apiduo-login/index.tsx` 的 `ApiduoSignIn` 根组件 JSX 顶层**（绝不放进 `WeChatLoginPanel` 或某个默认不激活的 Tab 内）+ **OWN `authenticated-surface-layout.tsx`（或同为 OWN 的 `coding-shell.tsx`，实施时确认全局所有已登录壳均挂载一次）根节点**。
- 只处理两类触发源（不遍历扫全部 hint Cookie）：
  - 本标签 `sessionStorage.getItem("wx_cid")`（普通微信登录/休眠微信补验回跳）：调 `POST /wechat/handoff`。
  - 已登录态下的 `sessionStorage.getItem("resume_pending_id")`（分支 B 二验完成后）或一次性 Cookie `wx_resume_pid`（休眠补验完成后）：调 `GET /wechat/pending-bind?pending_id=...` 并弹绑定确认卡。
- 用 React Portal / 全局 Modal 统一渲染所有非登录 `next_step` 界面（保证在 `/sign-in`、`/console` 或任何已登录页都有界面承载）：
  - `loading` / `error_retry`：正在交接 / 交接未完成点击重试（保留 `sessionStorage.wx_cid`）。
  - `verify_phone_for_wechat`：`PhoneVerifyForWechatCard`（调 `/wechat/pending/sms/send` 与 `/wechat/complete-bind-phone`）。
  - `dormant_verify` / `device_sms_required`：`DeviceVerifyCard`（调 `/device/sms/send` 与 `/device/verify`，或发起 `dormant_wechat` 扫码）。
  - `switch_account_confirm`：切号确认对话框（确认后带 `confirm_switch:true` 重调 `handoff`，取消则忽略该 handoff 并保留当前会话）。
  - 微信绑定确认卡：调 `POST /wechat/bind/confirm` 或 `POST /wechat/pending-cancel`。
  - `relogin_required`（换绑/绑定/解绑成功后）：清理前端 `authStore` 并跳 `/sign-in` 提示「账号安全信息已变更，请重新登录」。

### 7.3 三类后端响应与前端处理契约（严格对照，禁止混用）

| 响应类型 | 后端返回 JSON `data` 结构 | 前端处理方式 |
| --- | --- | --- |
| **登录结果**（`sms/verify`、`wechat/handoff`、`device/verify` 直接通过时） | `setupLogin` 原生产物：`{access_token, token_type, access_expires_at, session, user}`（`AuthBundle`）或 `{require_verification:true, flow_token, expires_at, methods}`（`LoginChallenge`） | 调 `useAuthRedirect().handleLoginResult(resp.data, redirectPath)`——自动 `applyAuthBundle` 跳落地页，或存 pending 跳 `/otp` 二验（登录接口请求**不要**传 `acceptAuthRotation`） |
| **业务中间态** | `{next_step: "verify_phone_for_wechat" \| "dormant_verify" \| "device_sms_required" \| "switch_account_confirm" \| "relogin_required", ...}` | **绝不传给 `handleLoginResult`**（`isAuthBundle` 和 `isLoginChallenge` 均 false 会抛 `Login failed`），由 `<AuthHandoffBridge />` 状态机渲染 |
| **会话内凭证轮换**（`password/set-initial` 成功） | `authRotationData(bundle)` + `has_password:true`：`{access_token, token_type, access_expires_at, session, has_password}`（`session.current == true`，无 `user` 字段） | 请求 axios 配置传 **`{ acceptAuthRotation: true, skipAuthRefresh: true, skipErrorHandler: true }`**（已核实上游 `web/src/lib/http-client.ts:75` 拦截器认 `response.config.acceptAuthRotation` 并自动调 `applyAuthRotation`）→ 成功后前端再调 `GET /api/user/self` 刷新 `auth.user.has_password`。**严禁调 `handleLoginResult`**，后端也不调 `WriteRefreshCookie`（`bundle.RefreshToken` 为空） |

---

## 8. 接口清单、PAT 规则与限流矩阵

### 8.1 PAT 声明规则与路由注册

- 所有路由**无条件注册**在 `/api/apiduo/auth` 组下（自有 `router/apiduo_auth_routes.go` 提供 `registerApiduoAuthRoutes(apiRouter)`，挂到 OWN `router/apiduo_routes.go` 的注册函数体中——0 改动上游 `router/api-router.go` 与 `router/main.go`）。继承上游 `/api` 全局 `GlobalAPIRateLimit` 与 `AccessTokenAudit`，匿名 handler 不读取上下文身份字段。
- 在自有 `middleware/apiduo_auth_routes.go` 的 `init()` 中直接为下表**全部 29 个端点**写 `accessTokenRouteRules["METHOD /api/apiduo/auth/..."]`：匿名接口写 `accessTokenAnyRule`、会话与 Root 管理接口写 `accessTokenSessionRule`（Root 管理路由挂 `middleware.RootAuth()` 并额外强制 Cookie 会话 `GetSessionAuthIdentity`）。声明 key 与下方 Gin 注册路径字面完全一致。
- 新增 OWN 测试文件 `router/apiduo_auth_scope_test.go` 断言：所有自有路由均被声明一次；会话接口带 scoped PAT / legacy PAT 均 403；Root 管理接口普通用户 403、PAT 403。

### 8.2 P1 完整接口矩阵（冻结版，与 §8.1 PAT 声明一一对应）

| Method | 完整 Path | 鉴权与 PAT 规则 | 限流（自有 mark） | 用途说明 |
| --- | --- | --- | --- | --- |
| GET | `/api/apiduo/auth/site-config` | 匿名（`accessTokenAnyRule`） | `rateLimitFactory(120, 60, "ACFG")` | 按 Host 返回品牌 `auth_methods`、`mobile_register_enabled`、`password_login_enabled`、人机验证 `SceneId`、品牌名/Logo/ICP 展示文本 |
| POST | `/api/apiduo/auth/sms/send` | 匿名（`accessTokenAnyRule`） | `rateLimitFactory(30, 600, "ASMS")` | 仅发 `login` 场景码（`Intent="login"`、`SchemeName="apiduo_login"`） |
| POST | `/api/apiduo/auth/sms/verify` | 匿名（`accessTokenAnyRule`） | `rateLimitFactory(60, 600, "ASVS")` | 消费 `Intent="login"` flow 登录/自动注册（含 90 天休眠闸） |
| POST | `/api/apiduo/auth/phone/sms/send` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(15, 600, "APSM")` | 会话内发码 `scene="bind"` 或 `"phone_rebind"`，列写当前 `UserId` |
| POST | `/api/apiduo/auth/wechat/pending/sms/send` | 匿名 + `wechat_pending` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(20, 600, "AWPS")` | 微信首登补手机号发码：`Intent="wx_bind"`、`SchemeName="apiduo_wxbind"` |
| POST | `/api/apiduo/auth/device/sms/send` | 匿名 + `device` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(20, 600, "ADSM")` | 休眠/设备确认发码：服务端定号码，`Purpose="auth_device_sms"`、`SchemeName="apiduo_device"` |
| POST | `/api/apiduo/auth/device/verify` | 匿名 + `device` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(40, 600, "ADVR")` | 消费 `step_challenge` 完成休眠密码补验或新设备短信确认并 `setupLogin` |
| POST | `/api/apiduo/auth/wechat/start` | 匿名（仅 `login` / `dormant_wechat`）（`accessTokenAnyRule`） | `rateLimitFactory(60, 600, "AWXS")` | 生成微信扫码 URL 与 `__Host-wx_flow_` Cookie |
| GET | `/api/apiduo/auth/wechat/callback` | 中心域回调（`accessTokenAnyRule`） | `rateLimitFactory(120, 60, "AWCB")` | 换 openid → 消费 `wx_start` → 按 `biz_kind` 302 回发起站 `redeem` 或 `bind/redeem` |
| GET | `/api/apiduo/auth/wechat/redeem` | 匿名 + `wx_flow` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(60, 600, "AWRD")` | 核销票据 → 种 `__Host-auth_handoff_` 与 hint → 302 `/console` |
| POST | `/api/apiduo/auth/wechat/handoff` | 匿名 + `auth_handoff` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(60, 600, "AWHO")` | 处理 `login` 与 `dormant_wechat` handoff（切号确认、新设备确认、补手机号引导） |
| POST | `/api/apiduo/auth/wechat/complete-bind-phone` | 匿名 + `wechat_pending` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(40, 600, "AWVB")` | 消费 `Intent="wx_bind"` SMS flow：新号建双身份并登录；已有账号 A 转登录 A 后再确认绑定 |
| GET | `/api/apiduo/auth/wechat/pending-bind` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(30, 600, "AWGB")` | 查询参数 `pending_id` 定位 + Cookie + 会话归属核验 → 返回待确认绑定信息 |
| POST | `/api/apiduo/auth/wechat/pending-cancel` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(30, 600, "AWPC")` | 取消待确认绑定，原子消费 `wechat_pending` 并清 Cookie |
| POST | `/api/apiduo/auth/wechat/bind/start` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "AWBS")` | 已登录主动绑定微信：建 `awaiting_confirmation` 的 `wechat_pending` 与 `wx_start`（`Intent="self_bind"`） |
| GET | `/api/apiduo/auth/wechat/bind/redeem` | 匿名 + `wx_flow` Cookie（`accessTokenAnyRule`） | `rateLimitFactory(60, 600, "AWBR")` | 主动绑定回跳核销票据并把 openid 写回原 `wechat_pending` → 302 `/security` |
| POST | `/api/apiduo/auth/wechat/bind/confirm` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "AWBC")` | 单事务校验会话 == `expected_user_id` + Cookie + 消费 `wechat_pending` + 写 claim/uai |
| POST | `/api/apiduo/auth/wechat/unbind` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "AWUB")` | 解绑微信（需 `stepup_grant` `action="wechat.unbind"` + 最后登录方式检查 + 全量踢会话） |
| POST | `/api/apiduo/auth/step-up/sms/send` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(10, 600, "ASUS")` | 纯手机 step-up 发码（仅发当前绑定手机号，`Purpose="auth_stepup_sms"`, `SchemeName="apiduo_stepup"`） |
| POST | `/api/apiduo/auth/step-up/verify` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "ASUV")` | 校验 `password`/`2fa`/纯手机 `sms` 签发 5min 一次性 `stepup_grant` |
| POST | `/api/apiduo/auth/step-up/passkey-prepare` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "ASPP")` | 为 Passkey 用户生成绑定 `action`/`context_hash` 的一次性 nonce 与上游 `scope`/`context` |
| POST | `/api/apiduo/auth/step-up/exchange-proof` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(20, 600, "ASEP")` | 用 `service.ConsumeOperationProof` 核销上游 Passkey proof 并签发自有 `stepup_grant` |
| POST | `/api/apiduo/auth/phone/bind` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(15, 600, "APBD")` | 给无手机号账号绑手机号 |
| POST | `/api/apiduo/auth/phone/rebind` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(15, 600, "APRB")` | 换绑手机号（全量吊销会话） |
| POST | `/api/apiduo/auth/phone/unbind` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(15, 600, "APUB")` | 解绑手机号（需 `stepup_grant` + 剩余登录方式检查） |
| POST | `/api/apiduo/auth/password/set-initial` | `UserAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(15, 600, "APSI")` | 首次设密码（返回 `authRotationData + has_password`） |
| GET | `/api/apiduo/auth/admin/config` | `RootAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(60, 600, "AAGC")` | 读取自有认证运行参数（不含 AK/SK 明文） |
| PUT | `/api/apiduo/auth/admin/config` | `RootAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(30, 600, "AAUC")` | 修改自有运行参数（存自有 option 键，用 `model.MutateOption` 写） |
| DELETE | `/api/apiduo/auth/admin/identities/:id` | `RootAuth` + `GetSessionAuthIdentity`（`accessTokenSessionRule`） | `userRateLimitFactory(30, 600, "AADI")` | 管理员强制解绑异常身份（无 body 豁免 Content-Type；写审计 + 释放 claim/uai + `AuthVersion+1`） |

**总计 29 个端点**，与 PAT 规则声明严格一一对应。`password/reset-by-sms` 已彻底移除。

### 8.3 代码落点与合并纪律

- **后端**：新增文件全部在 `router/`、`controller/`、`service/`、`model/`、`middleware/` 下以 `apiduo_auth_*.go` / `apiduo_user_identity.go` 命名（OWN 新文件，无标记块成本）。同包可直接用私有函数：`controller` 用 `setupLogin`/`setupLoginAtAuthVersion`/`authRotationData`；`middleware` 用 `rateLimitFactory`/`userRateLimitFactory`/`accessTokenRouteRules`；`model` 用 `lockForUpdate`/`publishCommittedUserAuthVersion`。路由挂到 OWN `router/apiduo_routes.go` 既有函数体内。
- **回跳 origin 修正**：只改 OWN `controller/apiduo_coding_surface.go` 与 OWN `oauth/redirect_origin.go`。
- **前端**：改造 OWN `web/src/features/apiduo-login/` 与 OWN `web/src/features/apiduo-coding-plan/standalone/authenticated-surface-layout.tsx`；安全中心绑定入口组件放新建 OWN 目录 `web/src/features/apiduo-auth/`，通过 OWN 布局或用户菜单自有入口挂载（实施时先核实安全页归属；若是上游文件且无现成 OWN 插槽，则挂载在 OWN `AuthenticatedSurfaceLayout` 的账户安全抽屉/面板内，不改上游 `security` 页面文件与 `routeTree.gen.ts`）。
- **i18n**：文案只进 `web/src/i18n/apiduo/*.json` 7 语言包（键集合一致，en value=key）。先读现有 apiduo i18n 加载器确认命名空间（是否自动加 `mcp.` 前缀），组件统一走对应 hook；后端 Web 消息用英文源文本并同步加入 7 个语言包。

---

## 9. 事务、锁序、缓存与恢复规范（实现必须逐条遵守）

### 9.1 全局锁序（防 AB-BA 死锁与跨连接自死锁）

- **上游既有事实**：
  - `ValidateAuthSessionWithTx(tx, identity)`（`model/auth_flow.go:111-118`）：`lockForUpdate` 锁 `users` → `lockForUpdate` 锁 `user_sessions`。
  - `IncrementUserAuthVersionWithTx(tx, userId)`（`model/user_auth_cache.go:195`）：`lockForUpdate` `users` 后**先写 Redis fence 再 `UPDATE users`**。
  - `ConsumeAuthFlowWithAction`（`model/auth_flow.go:250`）：自建全局 `DB.Transaction` 先 `UPDATE auth_flows` 拿 flow 行锁，再执行 action（若 action 内调 `ValidateAuthSessionWithTx` 则锁序为 `auth_flows` → `users` → `user_sessions`）。
  - 上游硬删除：`users`（版本推进）→ 子表（含 `auth_flows`）。
- **因此自有多表写事务统一锁序强制为**：
  1. `users`（`ValidateAuthSessionWithTx` 或显式 `lockForUpdate`）
  2. `user_sessions`（`ValidateAuthSessionWithTx` 自动完成）
  3. `auth_flows`（用 `ConsumeAuthFlowRowsWithTx(tx, ...)` **按 `token_hash` 字典序升序**依次条件 UPDATE 消费）
  4. 业务子表（`external_identity_claims`、`user_auth_identities` 等）
  5. 若需递增 `auth_version`：最后调 `IncrementUserAuthVersionWithTx(tx, userId)`。
- **例外（无旧 `users` 行可锁的新建账号分支 A）**：新用户 `users` 行尚不存在，锁序从第 3 步 `auth_flows`（按 `token_hash` 升序）开始，接着插入新 `users` → `claims`/`uai`；不与任何已存在 `users` 锁形成环。
- **铁律**：
  - **严禁**在已持有 `users` 行锁的外层 `DB.Transaction` 内调用 `model.ConsumeAuthFlowWithAction`（它开新连接事务先锁 flow 再锁同一 `users` 行，造成**跨连接自死锁**直到 `innodb_lock_wait_timeout`）。合并事务内核销一律用 `ConsumeAuthFlowRowsWithTx`。
  - 不在 DB 事务闭包内访问 Redis 或外部 HTTP（PNVS 核验、密码哈希计算、`VerifyTwoFactorCode` 校验全部在事务外提前完成），缩短持锁时间。

### 9.2 Redis `auth_version` fence 回滚恢复（防回滚后 120s 无法登录）

- 上游 `IncrementUserAuthVersionWithTx` 写 Redis fence 的 TTL = `cacheTTL + max(cacheTTL, 60)`（`SyncFrequency` 默认 60s 时为 **120 秒**）。事务回滚后 fence 残留，`GetUserCache`（含 `createLoginSession`）遇 `floor > user.AuthVersion` 返回 `ErrUserAuthCachePending`，**导致用户最长 120 秒连普通密码登录都被拒**（上游 `model/user_cache_auth_version_test.go:73-96` 专门断言了这一 fail-closed 行为）。
- **恢复函数（写在自有 `model/apiduo_user_identity.go`，同包调用上游私有函数）**：导出 `RecoverUserAuthFence(userId int)`：
  - 直读 DB（非缓存，`DB.Unscoped().Model(&User{}).Where("id = ?", userId).Pluck("auth_version", &ver)`）获取当前真实已提交的 `auth_version`（若用户已删除读不到则取 committed floor 版本）；
  - 同包调用上游私有 `publishCommittedUserAuthVersion(userId, ver)`（它原子提升 committed floor 并**只删除 `pending <= ver` 的 fence**，不会误删其它并发已提交事务写入的更高版本 fence）；
  - 调 `PublishUserAuthCache(userId)`。
  - **严禁直接 `DEL` fence key**。所有包含 `IncrementUserAuthVersionWithTx` 的自有事务外层统一包装 `runAuthTxWithFenceRecovery(userId, fn)`（检测 `DB.Transaction` 返回 error 时自动调 `RecoverUserAuthFence`）。

### 9.3 PNVS 核验与本地事务的一致性边界

- 官方文档未保证 `CheckSmsVerifyCode` 返回 `PASS` 后再次调用同码仍 `PASS`，因此**不依赖二次核验**：
  - 云端 PASS 后进入本地业务事务，本地 `consumed_at` 条件 UPDATE 成功即唯一消费。
  - 若云端 PASS 后本地事务回滚：立即条件 UPDATE 将本地 SMS flow `consumed_at` 作废 → 删除该手机号冷却键 → 若事务推进过版本则调 `RecoverUserAuthFence` → 返回 `retry_send_code` 让前端提示重新获取验证码。用户最多重收一次短信即可继续，绝不死锁。

### 9.4 启动 Preflight（自有检查，失败即拒绝启用短信/微信模块）

- 短信模块开启时：`common.RedisEnabled == true` 且 `PING` 成功（否则启动报错或禁用短信功能并打 FATAL 级日志）；`SESSION_SECRET` 已显式设置（非空且非默认随机）；`APIDUO_PHONE_PEPPER` 长度 ≥32 字节；`PNVS_SIGN_NAME`/`PNVS_TEMPLATE_CODE`/`PNVS_ACCESS_KEY_ID`/`PNVS_ACCESS_KEY_SECRET` 非空；验证码 2.0 `SceneId` 与 AK 配置非空。
- 微信模块开启时：`passport.tokenduo.cn` 中心回调地址固定常量 `WECHAT_REDIRECT_URI` 的 Host 等于配置的站点回调域，`WECHAT_OPEN_APP_ID`/`WECHAT_OPEN_APP_SECRET` 非空。

---

## 10. 跨库互通预留契约（P2 实现，P1 不做但架构不堵死）

1. **中心认证与资产隔离**：P2 在 `passport.tokenduo.cn` 实现标准 OIDC Provider，端点挂 `/api/apiduo/oidc/*`（`authorize`、`token`、`userinfo`、`jwks`、`.well-known/openid-configuration`）。带 path 的 issuer `https://passport.tokenduo.cn/api/apiduo/oidc` 按 OIDC Discovery 1.0 §4.1 拼接为 **`https://passport.tokenduo.cn/api/apiduo/oidc/.well-known/openid-configuration`**（去尾部 `/` 直接追加 `/.well-known/openid-configuration`）。
2. **强制安全约束**：仅授权码模式 + **强制 PKCE S256**（拒绝无 PKCE 或 `plain`）；机密客户端 Basic 认证；`redirect_uri` 精确全等匹配；code TTL 60s；已消费 code 重放时按签发批次吊销全部已签发 access token；`id_token` RS256 签名带 `kid`；**不用上游 `GenericOAuthProvider`**（无 PKCE 且回调存在 Login CSRF），跨库 apiduo 站复制部署自有 OIDC 客户端模块（PKCE S256 + `nonce` + Cookie 绑定 `state` + 自有 `user_passport_links` 映射表 + 首次验证本地密码认领旧账号）。
3. **中心免登 SSO Cookie（P2）**：单独建独立 SSO 会话表（**不每次免登新建 `user_sessions` 行**，避免撞 `UserSessionActiveLimit=50` / `UserSessionIssuanceLimit=100/24h` 挤爆正常登录），Cookie 用 `__Host-` + `SameSite=Lax; Path=/` 且不旋转 Refresh Secret。不同 `SESSION_SECRET` 的环境**绝不跨公网直连 MySQL 读写 `auth_flows`**，一律走 HTTPS OIDC。

---

## 11. OWASP ASVS 5.0.0 对照（精确编号 + 满足度如实标注）

> 依据官方 `OWASP_Application_Security_Verification_Standard_5.0.0_en.csv`（`req_id` 格式如 `V6.6.2`）。区分完全满足、部分满足（带补偿控制）与上游既有边界。

| ASVS 5.0.0 ID | 级别 | 要求摘要 | 本方案落地控制与满足度 |
| --- | --- | --- | --- |
| `V6.1.1` | L1 | 认证凭据安全通道传输与处理 | 全站 HTTPS、HttpOnly Secure Cookie、自有 POST 强制 JSON Content-Type + `DecodeJsonBody`（EOF）+ Origin 白名单 |
| `V6.1.2` / `V6.1.3` | L1 / L2 | 防自动化攻击与暴力破解 | 强制人机验证（只认 `T001`，`T002`/`T005` 降级 PoW）、独立 IP `/64` 限流 mark、手机号全局 60s 冷却、单 flow 5 次作废、号×IP 失败封禁、日预算熔断（部分满足：上游密码登录 `CT` 桶保留） |
| `V6.2.1` / `V6.2.4` | L1 | 密码最小长度与弱口令防护 | `password/set-initial` ≥8 位 + 弱口令黑名单 top 3000 + 手机号尾号拒绝 + `common.HashAccountPassword` |
| `V6.2.12` | L2 | 密码修改与恢复验证当前身份 | 删除匿名短信重置密码；首次设密要求会话 + `stepup_grant`；改密复用上游 `PUT /api/user/self` proof |
| `V6.3.3` | L2 | 多因子或等价强度认证组合 | **部分满足（明示例外与补偿）**：普通低资产账号允许手机号单因子登录（业务便捷性决策），以「90 天休眠资产账号强制独立第二因子 + 新设备微信补短信 + 新绑手机号 24h 限制敏感 step-up + 引导设密码/开 TOTP」作为补偿控制 |
| `V6.3.4` / `V6.3.8` | L2 | 防账户枚举 | `sms/send` 响应不区分已注册/未注册；`sms/verify` 先过本地 flow+Cookie+云端验证码后才返回账号相关业务分支；响应时延补齐 150ms 抖动窗口 |
| `V6.3.6` | L1 | 验证器绑定与更换安全 | 新绑手机号完成 PNVS 核验；绑定 flow 同时绑定目标手机号与当前会话 |
| `V6.4.1` / `V6.4.2` / `V6.4.3` | L1 / L2 | 恢复流程安全、不绕过 MFA | **P1 关闭匿名短信找回密码入口**，消除短信绕过 MFA 恢复路径；忘记密码仅允许已登录会话改密或人工核验 |
| `V6.5.1` / `V6.5.2` | L1 | 带外验证码单次使用与抗重放 | 本地 `auth_flows` 条件 UPDATE 断言 `RowsAffected==1` 单次核销；强绑发起 `__Host-` Cookie 与 SQL `Intent` 列；验证码不进 URL/日志 |
| `V6.5.5` | L2 | 带外认证请求有效期不超过 10 分钟 | SMS flow 5min、`step_challenge` 10min、`wechat_pending` 初始与延期均 ≤10min、handoff 120s、`wx_start` 5min |
| `V6.6.1` | L2 | SMS 认证因子风险管控 | **部分满足**：仅大陆已验证手机号、风险告知、提供密码/TOTP/Passkey 替代方式、90 天休眠补独立因子 |
| `V6.8.1` / `V6.8.4` | L1 / L2 | 服务端核验 OTP 与限制尝试 | PNVS 严格判断 `Model.VerifyResult=="PASS"`；本地 `failed_attempts` CAS 计数不依赖云端次数承诺 |
| `V7.1.1` / `V7.1.2` | L1 | 会话 Cookie 属性 | 自有秘密 Cookie 全用 `__Host-` + `HttpOnly` + `Secure` + `SameSite=Lax`；提示 Cookie 也加 `__Host-` 禁兄弟域注入 |
| `V7.3.1` / `V7.4.1` / `V7.4.3` | L1 / L2 | 注销与因子变更后会话失效 | 换绑手机、解绑身份执行 `IncrementUserAuthVersionWithTx` + `RevokeAllUserSessions`；首次设密用 `AdvanceCurrentSessionToUserVersion` 保当前会话踢其它设备 |
| `V7.5.1` | L2 | 敏感认证属性修改前重新认证 | 绑手机、换绑、解绑、首次设密全部强制 5min 一次性自有 `stepup_grant`（TOTP > Passkey > 密码 > 纯手机 SMS 严格策略，不降级绕过 MFA）+ 事务内 `ValidateAuthSessionWithTx` |
| `V9.1.2` / `V9.2.1` / `V9.2.2` | L1 / L2 | 输入类型长度校验 | 结构体校验 + `E.164` 正则 + `action`/`scene` 白名单 + body ≤16KB 限制 |
| `V10.1.2` / `V10.5.2` | L1 | 凭据不可猜测与保密 | 32 字节 `crypto/rand` token，DB 只存 HMAC-SHA256，原值仅在 HttpOnly Cookie 或一次性内存 |
| `V14.2.1` | L2 | 强制 HTTPS | HTTPS 与 HSTS（nginx `Strict-Transport-Security`） |
| `V16.2.1` / `V16.3.1` | L2 | 日志记录且不泄露敏感凭据 | 记录认证/绑定/风控事件（脱敏手机号、IP、UA、结果码），严禁记验证码明文/密码/openid 明文/token；nginx auth 路径日志不记 query |

**上游既有安全边界声明**：上游密码登录共享 `CT` 桶、上游匿名 OAuth 回调 `state` 未绑浏览器 Cookie 属存量行为；品牌站 P1 关闭上游 OAuth 入口、只开自有 `mobile`/`wechat` 与受保护密码登录，不在本文档宣称修复上游存量 OAuth 问题。

---

## 12. 分期计划与验收测试矩阵

### 12.1 外部并行准备（今天即可启动）

1. **微信开放平台**：开发者资质认证（300 元/年，主体与 `苏ICP备2026109671号` 备案主体一致或有授权书）→ 提审 1 个「网站应用」，官网填 `https://tokenduo.cn`（首页确保服务介绍、用户协议、隐私政策、ICP 备案链接与联系方式齐全）→ 授权回调域只填 **`passport.tokenduo.cn`**（审核 1–7 个工作日）。所有品牌站扫码时微信确认页统一显示这一个应用名称。
2. **阿里云**：开通 PNVS「短信认证」（获取赠送 `SignName` 与 `TemplateCode`，当天可发）+ 开通验证码 2.0（建正式非测试 `SceneId`）→ RAM 子账号只授权 `dypns:SendSmsVerifyCode`、`dypns:CheckSmsVerifyCode`、`yundun-afs:VerifyCaptcha` 三个 Action → AK 写服务器 `.env` 并配日消费告警。同步提交企业品牌自有短信签名报备（5–10 个工作日）供 P1.5 切换。

### 12.2 开发分期

- **P1（目标 7–10 人日含测试）**：静态 `APIDUO_BRAND_SITES_JSON` 与回跳 origin（OWN 文件）+ `user_auth_identities` 与 `external_identity_claims` 双写协同 + 4 路发码与验码 + 90 天休眠闸 + 签名 `__Host-known_dev` + 微信扫码登录/绑手机归并/主动绑定/解绑 + 自有 step-up（密码/2FA/SMS/Passkey 桥）+ `password/set-initial` + 防刷预算熔断与 PoW 降级 + `<AuthHandoffBridge />` 与登录页改造 + Preflight + 全量回归测试。
- **P1.5**：企业品牌短信签名切换；运营限额调优。
- **P2（按需，5–8 人日）**：自研标准 OIDC OP（强制 PKCE S256）+ 跨库站自有 OIDC 客户端适配与 `user_passport_links` 认领 + 公众号 `snsapi_base` 静默登录 + H5 运营商一键登录。

### 12.3 验收测试矩阵（覆盖本轮所有复核缺陷的回归）

1. **CSRF 与 JSON 解析绕过**：`enctype="text/plain"` form POST（body `{"phone":"...","code":"..."}=`）→ 返回 **415** 不发码；尾随垃圾 JSON 被 `DecodeJsonBody` 拒绝；跨站 Origin 403；无发起 `__Host-` Cookie 的匿名请求拒绝。
2. **Login CSRF（票据注入）**：攻击者发起微信扫码拿到回调 `redeem`/`tid` 后发给受害者浏览器 → 受害者无对应 `__Host-wx_flow_<id>` Cookie，拒绝且不消费票据；`origin` 不匹配的跨品牌站兑换请求拒绝。
3. **QRLJacking 与可信设备**：新设备微信登录有资产账号触发 `device_sms_required`；自种伪造 `__Host-known_dev` 验签失败仍需短信确认；仅微信扫码登录后 `mobile` 行 `LastVerifiedAt` **不被刷新**（90 天休眠闸计时器不旁路）。
4. **二次放号与休眠闸**：`LastVerifiedAt` 120 天前且有资产 → `sms/verify` 进 `dormant_verify` 不直接登录 → 密码或已绑微信补验通过才登录并刷新 `LastVerifiedAt`；休眠密码补验错 5 次作废并触发账号级退避；`password/reset-by-sms` 路径返回 404。
5. **微信归并与 MFA 闭环**：
   - 新微信 + 未注册手机号 → 分支 A 单事务建双身份并登录（2 条 claim + 2 条 uai 一致）。
   - 新微信 + 已注册手机号 A（开 TOTP）→ `complete-bind-phone` 后 `uai` **尚未**写微信绑定 → 走 `/otp` 完成 TOTP → 回到登录态后弹确认卡 → 确认才写绑定。
   - 未登录目标账号 A 或会话 `UserId != expected_user_id` 直接调 `bind/confirm` → 拒绝；并发两次 `bind/confirm` 仅 1 次成功。
   - 主动绑定 `self_bind` 完整链路：`bind/start` → 微信扫码 → `bind/redeem` → `/security` 弹确认 → `bind/confirm` 成功；全程不调匿名 `handoff`。
6. **场景隔离**：`Intent="login"` flow 提交给 `phone/bind`、`phone/rebind`、`complete-bind-phone`、`device/verify` 全拒；`auth_stepup_sms` 提交给 `sms/verify` 拒绝；A 会话发的 `bind` flow 拿到 B 会话消费因 `UserId` 列不匹配拒绝。
7. **三库并发与锁序测试（MySQL 8 / PG 17 / SQLite）**：同一账号并发执行 `set-initial`、消费 grant、绑定/换绑交叉并发 → 无 MySQL 1213 / PG 死锁、无跨连接自死锁、无残留重复身份；事务回滚后立即可正常密码登录和 `GetUserCache`（`RecoverUserAuthFence` 生效，无 120s `ErrUserAuthCachePending`）。
8. **PNVS 回滚恢复**：mock PNVS 核验 PASS 后制造 DB 唯一冲突回滚 → 本地 SMS flow 作废、冷却键清除、返回 `retry_send_code` → 立即重发新码一次成功。
9. **MFA 与 Step-up 防降级**：开 TOTP 账号请求密码/短信 step-up 被拒（只放行 `2fa`/`passkey`）；Passkey 桥走 `passkey-prepare` → 上游 `/passkey/verify/begin|finish` → `exchange-proof` 成功签发 grant，且校验返回 `Method=="passkey"`；grant 跨 `action`、跨 `user_id`、跨 `SessionId` 使用全拒。
10. **`password/set-initial` 端到端**：返回 `data` 含 `access_token`、`session.current=true`、`has_password:true` → 前端 `acceptAuthRotation:true` 自动应用轮换并刷新 profile → 随后可直接用上游 UI 开 TOTP、注册 Passkey、建 PAT、绑邮箱（纯手机解锁闭环）。已有密码再调返回密码状态冲突错误。
11. **限流与降级隔离**：刷 `sms/send` 到 429 后调上游 `/api/user/login` 不触发 `CT` 桶；人机验证返回 `T002` 或超时 → 触发 PoW 降级不裸放行；`T001` 相同 `CertifyID` 重放拒绝；无 Redis 启动短信模块 → Preflight 拦截。
12. **多标签交接**：标签 1 已登录 X，标签 2 扫码登录 Y → 标签 2 只处理自己 `sessionStorage.wx_cid` 对应交接；返回 `switch_account_confirm` 前不覆盖会话；确认切到 Y、取消保持 X；手机号 Tab 默认选中时 Hook 依然正常消费 handoff。
13. **生命周期释放**：自助解绑手机号/微信后立即可绑到新账号；硬删除用户后 `external_identity_claims` 被上游自动释放（手机号可立即注册新账号）且孤儿 `uai` 被清理；软删除用户不会被 `JOIN users` 查出直接登录。
14. **预算与门禁**：实施后跑 `go run ./tools/markercheck -cost` 更新 `.apiduo/merge-budget.txt`（当前生效基线为 **`494/2440/28396/8922`**，本方案预期 `files` 不变、`blocks` 不变、`added +3`、`deleted` 不变；实施前重新读取文件尾部生效值防止并行提交变动），门禁 `go run ./tools/markercheck` 通过；后端三库测试、前端测试、7 语 i18n 键一致性检查通过，PR 描述记录 ASVS 条款与测试证据。
