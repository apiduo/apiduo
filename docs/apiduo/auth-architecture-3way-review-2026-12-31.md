# 三方交叉复核报告：Claude Code × Codex × WorkBuddy（主调度源码仲裁）

> 日期：2026-12-31
> 评审对象：
> - 总纲 v2：`docs/apiduo/auth-architecture-passport-2026-12-31.md`（复核前版本，649 行）
> - 上一轮自审报告：`docs/apiduo/auth-architecture-review-2026-12-31.md`（172 行）
>
> 评审方式：三方**并行独立**只读评审（互不可见对方首轮结论）→ 主调度汇总全部指控 → **逐条回源码/官方规则做仲裁（不投票、不以多数决代替证据）**。
> - Claude Code：`claude -p`，模型 `claude-fable-5`（只读工具白名单）。
> - Codex CLI：`codex exec -p review -s read-only`，模型 `gpt-6.3-astra`（`service_tier=priority`，`xhigh` 推理）。
> - 原始报告全文归档：
>   - `docs/apiduo/reviews/2026-12-31/codex-independent-review.md`（27 项确认缺陷：5 P0 / 19 P1 / 3 P2）
>   - `docs/apiduo/reviews/2026-12-31/claude-independent-review.md`（对 Codex 27 项的独立仲裁 + 8 项 Claude 独立新发现 N1–N8）
>   - `docs/apiduo/reviews/2026-12-31/claude-round1-notes.md`（Claude 第一轮 12 分钟代理长连接挂死前的初步推理记录，部分观点在第二轮未展开，主调度一并核查了其中有价值项）

---

## 0. 执行摘要（结论先行）

**三方一致结论：核心架构方向成立，不需要推倒重来，但 v2 不能原样直接开工（`APPROVE_WITH_CHANGES`）。**

三方一致认可的主干设计（保留不动）：
1. **1 个固定中心认证回调域**（`passport.tokenduo.cn`，已备案主体同 `jieapi.cn`），微信网站应用全网只申请 1 个 AppID、授权回调域只配这 1 个域；
2. **同库站本地直连**（共用 `users`/钱包/订阅，各品牌站发自己的 host-only 会话 Cookie）+ **跨库站走标准 OAuth2/OIDC**（身份互通、资产严格隔离）的双模式拓扑；
3. **出口统一收敛到现有 `setupLogin`**，不自写会话 Cookie 签发逻辑（已由 Codex 源码核实：`setupLogin` 不要求密码非空、校验 `Status` 与 `AuthVersion`、2FA 返回 challenge 走前端 `handleLoginResult` → `/otp` 闭环可行）；
4. 手机号为主身份、微信绑定手机号归并、防刷与人机验证前置、预算熔断的安全目标。

**本次三方交叉复核的净价值（相比我上一轮自我复核）**：
- **新抓出 4 个会导致「写出来的功能直接坏掉/被打穿」的 P0 级实证问题**（详见 §1），其中两个（CSRF `text/plain` 绕过 JSON 解析、微信回跳 `/sign-in` 被上游守卫截走/参数剥离）是 Codex/Claude 各自发现一部分、**由我补全最后一环源码证据后才闭环证实**的。
- **纠正了我上一轮自我复核里的 7 处错误结论**（例如误读 `common/verification.go` 是「容量上限 10」、误读邀请 `InviteSelf` 会自动绑定、`AffCode` 碰撞概率口径写混、`UpdateUserOAuthBindingForSessionWithTx` 与会话绑定的以偏概全等）。
- **把 P1 范围砍掉了一半以上的非必要工程**：OIDC OP、`user_sso_sessions` 长期中心 SSO、跨库 `user_passport_links`、BrandRegistry 后台热编辑页、中心 Passkey RP 统一、PoW 自研降级，**全部移出 P1**。收敛后的 P1 真正做到后端上游文件**只改 1 处已有标记块内 4 行代码（blocks +0、deleted +0）**，前端**只改 OWN 文件**。

---

## 1. 主调度确认的 P0 级硬伤（不修复则实现即故障或真实可被打穿）

### [P0-Final-1] 匿名登录 POST 存在真实可利用的跨站表单 CSRF（`text/plain` 绕过）+ 票据未绑浏览器

- **来源**：Claude 独立新发现 N3 + 主调度补全解码器源码证据闭环。
- **源码铁证（三方均未抓全，主调度补齐）**：
  1. `common.DecodeJson`（`common/json.go:61-63`）底层调用 `kitutil.DecodeJson` → `json.NewDecoder(r).Decode(v)`（`relaykit/relayconvert/kitutil/json.go:36-38`）——**只解析第一个 JSON 值，绝不检查后面的尾部垃圾字节**（只有 `common.DecodeJsonBody`，`common/json.go:67-80` 才检查第二次 `Decode` 必须 `io.EOF`）。
  2. HTML `<form method="POST" enctype="text/plain">` 提交的请求体格式是 `input_name=value`（以 `=` 连接）。攻击者构造：
     ```html
     <form action="https://tokenduo.cn/api/apiduo/auth/sms/verify" method="POST" enctype="text/plain">
       <input type="hidden" name='{"flow_token":"ATTACKER_FLOW","code":"654321","pad":"' value='"}'>
     </form>
     ```
     浏览器实际发送的 body 是 `{"flow_token":"ATTACKER_FLOW","code":"654321","pad":"="}\r\n`（尾部多一个 `=`），**它是合法 JSON 且尾部内容被 `Decode` 忽略，解析完全成功**！而 `Content-Type` 是浏览器默认的 `text/plain`，**不触发 CORS 预检**，跨站表单可直接提交。
  3. `SessionCookieOriginGuard` **只挂在 `/api/user/auth/refresh` 和 `/api/user/auth/logout`**（`router/api-router.go:95,97`），登录 POST 不挂；且它在 `common.SessionCookieSecure == false` 时**直接放行**（`middleware/auth_origin.go:20-23`）。
  4. 我原方案 S1 `sms/verify` 是「纯 body 传 `flow_token` + `code`，不要求浏览器绑定 Cookie」，**只要攻击者把 flow_token 和 code 塞进表单让受害者浏览器跨站提交，受害者就会登录成攻击者账号（Login CSRF）**。
- **修复硬规则（三方共识 + 主调度定稿，0 上游块）**：
  - **所有匿名登录消费接口必须强制校验发起浏览器 HttpOnly Cookie**（`sms/send` 发码成功时种下 `__Host-sms_flow_<后缀>` Cookie；`wechat/complete` 校验 `__Host-wx_flow_<后缀>` Cookie；`SameSite=Lax` 保证跨站 POST 浏览器**根本不发送该 Cookie** → 跨站表单天然失效）。
  - 所有自有 POST handler 入口第一行强制：`mime.ParseMediaType(c.ContentType())` 必须等于 `application/json`（否则返回 **415**），并使用 `common.DecodeJsonBody`（强制 EOF，拒绝尾部垃圾字节）。
  - 额外校验请求 `Origin`（若有）：必须等于 Brand 白名单中当前请求 Host 对应的 canonical `public_origin`（**用静态白名单比对字符串，绝不依赖 `request.TLS`**，防 nginx 反代 HTTP 回源导致 scheme 判断错误）。

### [P0-Final-2] 微信回跳路径写 `/sign-in?wx_ticket=...` 会被上游路由守卫截走或剥离参数

- **来源**：Codex P1-11（提及 `/sign-in` 守卫）+ Claude P0-05 专段（提及守卫），主调度精读 `sign-in.tsx` 与 `surface.ts` 闭环证实。
- **源码铁证**：
  - `web/src/routes/(auth)/sign-in.tsx:20-24,43-49`：`searchSchema` **只声明了 `redirect` 字段**（TanStack Router 默认校验后会剥离未声明的 search 参数 `wx_ticket`）；且 `beforeLoad` 里先 `await resolveAuthentication()`，若 `auth.user` 已存在则**在组件渲染前直接 `throw redirect`** 跳去控制台！
  - 用户已完成一次登录（或同浏览器其他标签登录，根守卫 `__root.tsx` 会刷新登录态）后再点微信回跳，落 `/sign-in?wx_ticket=...` 时，组件 `ApiduoSignIn` **根本不会挂载**，票据丢失。
  - 同样，若另起新路径 `/auth-passport` 做中转页：① 不在 coding 门面白名单 `CODING_SURFACE_ALLOWED_EXACT/PREFIXES`（`web/src/features/apiduo-coding-plan/lib/surface.ts:86-113`）里，coding 门面根守卫会把它重定向回 `/`；② 新增 TanStack 文件路由会改动 **`web/src/routeTree.gen.ts`（上游跟踪的生成文件，当前与 `sync-base` 零 diff、0 标记块）**，一旦重新生成产生 diff 就会计入上游增删行预算。
  - 若按原方案让后端 callback/OIDC callback 直接调 `setupLogin` 返回 JSON 给浏览器顶级导航（原方案 A:504 的隐患），用户浏览器会直接展示一屏带 `access_token` 的裸 JSON，React 的 `handleLoginResult` 根本不会执行（Codex P0-05 实证）。
- **修复硬规则（主调度设计，0 上游文件、0 `routeTree.gen.ts` 改动、URL 零票据）**：
  ```
  中心域微信 callback（仅 passport.tokenduo.cn）
    → 校验 state + 微信 code 换 openid → 原子消费 wechat_oauth flow
    → 签发 60s 一次性交接 ticket（存中心库 auth_flows，Purpose="login_handoff"，
       Payload 含 {origin_host, wx_cookie_hash, openid/unionid, return_to, candidate_invite}）
    → 302 回发起站后端接口：GET https://<发起站 canonical origin>/api/apiduo/auth/login/redeem?login_token=<ticket>

  发起站后端 GET .../login/redeem（顶级导航 GET，SameSite=Lax 的 wx_flow Cookie 正常携带）
    → 校验本站 __Host-wx_flow_<suffix> Cookie 哈希 == ticket 里的 wx_cookie_hash（不符直接 403）
    → 原子消费该 ticket（防重放）
    → 在发起站写短期 HttpOnly Cookie __Host-auth_handoff_<suffix>（值=新生成的一次性 handoff_secret，
       Max-Age=120，Path=/api/apiduo/auth，Secure，SameSite=Lax），并在 DB 写对应 handoff 记录
    → 302 到发起站 /console（coding 门面默认已登录落地页；若未登录态访问，上游根守卫自然带去 /sign-in）

  前端自有组件（ApiduoSignIn / 根布局自有 Hook）挂载且无登录态时：
    → 静默调一次同域 POST /api/apiduo/auth/login/handoff（body={}，Content-Type: application/json，自动携 handoff Cookie）
    → 后端消费 handoff（一次性）→ 绑定手机号/建号流程（见下）→ 调 setupLogin(user, nil, c)
    → 前端拿响应调 handleLoginResult(data, redirect)：bundle 直接进控制台；challenge 自动跳 /otp 二验
  ```
  **为什么这个结构同时解掉 5 个难题**：
  - URL 参数名带 `token`（`login_token`），自动命中 `relay/common/relay_utils.go:97` 的 `strings.Contains(normalized, "token")` 日志脱敏；且 `redeem` handler 消费后立即 302，最终落地页 URL 完全干净；
  - 后端 callback 额外顺手 `c.Request.URL.RawQuery = ""`（利用 Gin logger 请求结束后才格式化日志的特性，`middleware/logger.go:41-48` 在 `RawQuery==""` 时只记 `URL.Path`，Claude 核实有效）；
  - 不新增前端路由文件，`routeTree.gen.ts` 保持零改动；
  - 不经 `/sign-in` 的已登录守卫截胡（已登录用户落到 `/console` 直接成功；需要绑微信的走已登录安全页确认流程）；
  - 2FA challenge 与 bundle 都通过标准 XHR JSON 返回给前端 React Hook，绝无裸 JSON 页面。

### [P0-Final-3] 纯手机用户无法完成任何上游首次安全升级（无密码/无 2FA/无 Passkey 被上游策略锁死）

- **来源**：Codex P1-06 + Claude P1-06（三方一致确认，我复核证据属实）。
- **源码铁证**：
  - `service/security_verification.go:385-395`：当用户 `HasTwoFA=false && HasPasskey=false && HasPassword=false` 时，`securityVerificationPolicy` fallback 给 `methods = ["oauth"]`。
  - `service/security_verification.go:465` 起的 `GetVerificationRequirements` / `verificationOAuthProviders`：只查**上游认识的 OAuth 绑定**（`user_oauth_bindings` 或 `users` 的 OAuth 列），自有 `user_auth_identities` 的手机号和新微信不在其中 → `OAuthProviders` 为空 → `oauth` 标记 `Available=false`。
  - 上游已有明确测试用例断言此行为：`controller/security_enrollment_test.go:656-669`（`passwordless account without providers is unavailable`）。
  - 后果：纯手机号新用户**开不了 TOTP、注册不了 Passkey、生成不了控制台 PAT、改不了密码、注销不了账号、也绑不了邮箱**（这些都消费上游 `proof`）。而且 Claude 发现：`service/account_security.go:47-56` 的 `NotifyAccountSecurityChange` 在用户没有邮箱时**直接返回 `nil` 静默跳过**——纯手机用户连安全变更通知都收不到！
- **为什么「自有 stepup_grant」不能替代全部上游 proof**：上游改密、开关 2FA、生成 PAT、删 Passkey 等 handler 内部硬编码调 `middleware.RequireSecurityProof` → `service.ConsumeOperationProof` → `RequireVerificationMethod` 查上游 `securityVerificationPolicy`，自有 grant 喂不进去；而上游 `security_verification.go` **已经 4 个 apiduo 块（超限）**，绝对不能再为它加块。
- **修复硬规则（三方共识收敛版）**：
  1. **P1 必须交付自有 `POST /api/apiduo/auth/password/set-initial`**：纯手机用户通过自有 `sms` step-up 验证后，调用导出函数 `model.ChangeUserPassword(identity, user, true)`（`model/account_security.go:21`，内部强制 `firstPassword == (current.Password=="")`，且自己开启独立 `DB.Transaction`）。
  2. 用户设置初始密码后，`state.HasPassword` 变为 `true` → 上游 `securityVerificationPolicy` 的 fallback 自动变成 **`password`（可用）**！用户即可通过上游现成 `/api/verify` + `password` proof 去开 2FA、注册 Passkey、生成 PAT、绑邮箱、注销——**一行上游代码都不用改，彻底解锁整个上游安全体系**！
  3. 前端在手机号首次登录后展示非阻塞但醒目的「设置登录密码 / 绑定微信以开启完整账户保护」引导卡（这也是二次放号防护的根基）。
  4. 自有绑定/换绑手机、绑定/解绑微信等**自有接口**统一使用自有 `stepup_grant`（详见 §2 设计），不上游 proof 混用。

### [P0-Final-4]（跨库阶段 P2 阻断，P1 不做）跨库回调直接返回 JSON + 票据跨库/跨域误用

- **来源**：Codex P0-05、P1-24、Claude P0-05/P1-24（三方一致）。
- **问题**：原方案 S3 写「所有站通用」（中心签 ticket 回发起站消费 `auth_flows`），但 `auth_flows.TokenHash` 的 HMAC 依赖各实例 `common.SessionSecret`（`model/auth_flow.go:144-150`），且 `auth_flows` 存各自物理 MySQL 库。跨库站（如香港 ai-prod 的 `apiduo.cn`）在本地发起扫码、中心域拿 state 去中心库查——**两边根本不在同一个数据库，跨库票据直连必失败**。
- **修复硬规则**：
  - **S3 微信直连回跳只用于同库站**（共享同一个 MySQL `auth_flows` 表且 `SESSION_SECRET` 相同的实例组，如 `tokenduo.cn` + `jieapi.cn` + `passport.tokenduo.cn` 同连 core-4 `jieapi-master-cn` 库）。
  - **跨库站（P2 阶段）一律走标准 OIDC 授权码 + PKCE S256**：跨库站在本地 `POST /api/apiduo/auth/oidc-client/start` 存本地 PKCE/state 事务，整页跳中心域 `/api/apiduo/oidc/authorize`（中心域内部完成手机号或微信认证，中心域微信回调就在中心域自己库里消费，完全闭环），最后把一次性 OIDC `code` 302 回跨库站 → 跨库站**后端 HTTPS 调 `/token` 换 `id_token`** → 验证签名/nonce/aud → 创建绑定本站 Cookie 的本地交接票据 → 走上面 P0-Final-2 的**前端 handoff 中转**调 `setupLogin` 建本地会话。`code`/`ticket` 永不跨库共享 DB。

---

## 2. Codex 27 项 + Claude 新发现的逐项仲裁总表

定级口径：**P0 = 阻断 P1 同库上线**；**P1 = 所属阶段上线前必修**（标注阶段）；**P2 = 改进项**。

| 编号 | 指控摘要 | Codex 定级 | Claude 裁决 | 主调度最终定级与裁定（含核实补充） |
| --- | --- | --- | --- | --- |
| C-P0-01 | 短信单因子直接拿完整 Key，二次放号 24h 换绑冷静期无效 | P0 | 部分成立（属全平台单因子共性，但短信增量是「凭据易主」），降 P1 | **P1（必修）成立**。核实：密码登录/旧微信登录拿到会话后同样只需 `UserAuth` 就能调 `POST /api/token/:id/key` 返回 `GetFullKey()`（`router/api-router.go:347`、`controller/token.go:214`），Codex 定为「本方案特有 P0」确实不公允。但**手机号会被运营商回收给陌生人**是短信独有的风险，24h 冷静期只防换绑防不了「直接登录」。**采用 Claude 的「休眠闸」最小防线**（见 §3.2）。 |
| C-P0-02 | BrandRegistry 存通用 `options` 表被 `PUT /api/option/` Root PAT 绕过 | P0 | 成立（前提是 Root PAT 已失陷），降 P1 | **P1 采纳更彻底修法：不进 `options` 表**。核实：`controller/option.go:216` 的 `default` 只拦合规键和插件实例键，`model/option.go:348` `UpdateOption` 直接 `Save` 任意键，`OptionKeyWritable` 对 `OptionMap` 已有键放行。虽然需要 Root PAT（本就能改 Passkey 域），但把**认证信任根配置放进可被通用设置接口写的面**没必要。**P1 站点信任白名单用部署侧环境变量/挂载 JSON（如 `APIDUO_BRAND_SITES_JSON`），代码不可被任何 API 修改**。 |
| C-P0-03 | `sub = strconv.Itoa(users.id)` 硬删除后可能复用，违反 OIDC sub 永久不重分配 | P0 | 部分成立（条件窄，降 P1，P2 阶段） | **P1（P2 跨库阶段必修）成立**。核实：`HardDeleteUserById` 走 `tx.Unscoped().Delete(user)`（`model/user.go:1029`），`AGENTS.md:101` 明写支持 MySQL >= 5.7.8（5.7 重启后自增值按 `MAX(id)+1` 重算）。OIDC Core §2 要求 `sub` 对 issuer 永久不可重分配。**修正：新增 `passport_subjects(user_id, subject_random UNIQUE)` 生成不可复用随机 sub；Studio 的 `external_id` 与 OIDC `sub` 解耦单独映射**（放弃之前用 `users.id` 兼任 `sub` 的偷懒设计）。 |
| C-P0-04 | PKCE 公式写成 `S256(base64url(code_verifier))` | P0 | 成立但是笔误（互操作失败非安全洞），降 P2 | **确认笔误，立即修正文档**。正确公式为 `BASE64URL-ENCODE(SHA256(ASCII(code_verifier)))`（RFC 7636 §4.6）。虽然按错公式实现只会认证失败不会泄露，但照抄必 100% 调不通，P2 实施时附 RFC 7636 Appendix B 测试向量做单元测试。 |
| C-P0-05 | 后端 OIDC 回调直接 `setupLogin` 返回 JSON，浏览器顶级导航看不到前端处理 | P0 | 成立，属 P2 阶段阻断 | **成立（P1 用 P0-Final-2 的 handoff 模式预防，P2 OIDC 强制复用同一模式）**。统一规则：**任何后端登录回调都不直接向前端页面输出 `setupLogin` JSON，一律 302 到发起站后端 redeem 种一次性 handoff Cookie 再跳白名单页**。 |
| C-P1-01 | 新链路防 Login CSRF，但旧 `/api/oauth/wechat`（GET）与 `/api/oauth/:provider`（GET）在所有 Host 仍裸露无浏览器绑定登录 | P1 | 成立，nginx 屏蔽零代码 | **P1（必修）**。核实：`router/api-router.go:67,78` 的 `GET /api/oauth/wechat`（`controller/wechat.go:59`）直接收 query `code` 调 `setupLogin` 写 Cookie，**顶级导航 GET 即可触发 Login CSRF，且 `SameSite=Lax` Cookie 不影响它种新 Cookie**。**修复：在新品牌站（如 `tokenduo.cn`）与 `passport.tokenduo.cn` 的 nginx vhost 中显式 `return 404` 屏蔽 `/api/oauth/wechat`、匿名 `GET /api/oauth/*` 登录回调（保留绑定态）**，后端 handler 同时校验 Host 白名单兜底。 |
| C-P1-02 | PNVS 同一 SchemeName 下云端只保留最新码，但本地多个 flow 并存未作废旧 flow，旧 flow 可拿新码验证 | P1 | 成立，取最便宜的单代次作废 | **P1（必修）**。核实：本地 `auth_flows` 与云端 PNVS 无强绑定。采纳**单手机号当前发送代次（generation）机制**：Redis 原子记录 `sms:gen:<phone_hmac>`，每发一次新码（成功提交云端后）`INCR` 代次并写入新 flow Payload；旧 flow 代次 < 当前代次时**在调云端核验之前直接判失效**（防旧请求触发云端核验）。 |
| C-P1-03 | 单号 1h 错 15 次全局锁 2h 可被攻击者主动触发，把纯手机用户锁死在门外 | P1 | 成立，补「刷满日限额让受害者收不到码」 | **P1（必修）**。改为**双维度失败计数**：单 flow 错 5 次作废不变；「号码 × 来源 IP（IPv6 /64）」1h 错 15 次**只封该来源 IP 对该号码的尝试 2h**，不全局锁死号码。已登录会话（如安全中心发码）与持有已验证设备 Cookie 的请求走独立发送配额桶，不被匿名流量挤爆。 |
| C-P1-04 | 在数据库事务/行锁内调用 PNVS 云端接口，持锁等网络，外部结果与本地提交不可原子 | P1 | 成立，用现成 `UpdateAuthFlowPayload` CAS 放锁外 | **P1（必修）**。核实：`model/auth_flow.go:245` `ConsumeAuthFlowWithAction` 用条件 UPDATE 抢占（不用 `lockForUpdate`），SQLite 写锁全局串行。改为三段短操作：① 本地短事务校验 flow 未过期未作废并 `UPDATE` 递增尝试次数（提交释放锁）→ ② **事务外**调 `CheckSmsVerifyCode`（3s 超时）→ ③ 若 `PASS`，短事务用 `ConsumeAuthFlowWithAction` 原子消费并再次复核代次有效（防并发双验）。 |
| C-P1-05 | 人机验证（验证码 2.0 ¥0.005/次）费用独立失控，短信预算熔断管不到它 | P1 | 部分认同（PoW 非万能替代） | **P1（必修）**。核实官方计费规则：人机验证发起核验即计费（含风险拦截）。修法：① 人机核验接口前先过 IP/设备粗限流；② 人机验证设置**独立日预算与熔断**（如默认 ¥50/天）；③ 降级 PoW 定位为「附加摩擦」而非等价验证码，触发降级时同步收紧发送配额。 |
| C-P1-06 | 自有 stepup 无法覆盖上游纯手机用户首次安全设置 | P1 | 成立 | **P1（必修）**：即 P0-Final-3，交付 `password/set-initial` 解锁上游全部能力。 |
| C-P1-07 | 自有凭证验证绕过上游因子优先级（有 2FA 却允许短信/备用码降级） | P1 | 成立，不要另建凭证验证器 | **P1（必修）**。采用统一服务端策略函数 `allowedStepUpMethods(userState)`：**有 TOTP 只允许 TOTP；无 TOTP 有密码只允许密码；三者皆无（纯手机）才允许短信（发往当前绑定手机号）**。不开放「有 MFA 时用短信降级换绑/找回」。密码校验支持 `common.PasswordLoginEncryptionEnabled`（`common.DecryptPassword`）。 |
| C-P1-08 | grant 消费缺事务内会话版本复核；`ChangeUserPassword`/`CreateAuthFlow` 自带事务不能嵌进 `ConsumeAuthFlowWithAction` 假称同事务 | P1 | 成立 | **P1（必修）**。核实：`model.CreateAuthFlow` 用全局 `DB`（`model/auth_flow.go:148`），`ChangeUserPassword` 自带 `DB.Transaction`（`model/account_security.go:22`），嵌进外层事务 action 里会独立提交/回滚不了！改为：grant Payload 存**完整 `AuthSessionIdentity`（含 `SessionVersion`）**；消费用 `ConsumeAuthFlowWithAction`（其内部 action 只调 `model.ValidateAuthSessionWithTx(tx, identity)` 复核会话未吊销未过期，**先提交消费**）→ 提交后再调业务函数；业务失败不恢复 grant（与上游 `service/security_verification.go:551` 注释明确的「先消费、失败重新授权」语义完全一致）。 |
| C-P1-09 | 改密/换绑推进会话版本保留旧 Refresh Secret（`refresh_hash` 不变） | P1 | 部分成立（上游改密既有语义），降 P2；强调绑微信别递增 AuthVersion | **按场景区分处理**：核实 `AdvanceCurrentSessionToUserVersion` 只改 `version`/`user_auth_version` 不改 `refresh_hash`（`model/user_session.go:692-702`）。决定：**换绑手机号、短信找回密码 → 直接吊销全部会话（`RevokeAllUserSessions`）并返回「请重新登录」，最干净零风险**；**绑定/解绑微信 → 不递增 `AuthVersion`**（避免用户所有 `AuthVersion` 绑定的 PAT 失效——`middleware/auth.go:293` 核实，上游 `WeChatBind` 也不递增）；**首次设密 `set-initial` → 走 `ChangeUserPassword` 后按上游顺序 `PublishUserAuthCache` → `AdvanceCurrentSessionToUserVersion` 保当前会话**（返回 `authRotationData`，**绝不调 `WriteRefreshCookie`**）。 |
| C-P1-10 | 身份表只有外部主体唯一，缺用户侧唯一约束，一个 user 可并发绑两个手机号/微信 | P1 | 成立 | **P1（必修）**。在自有 `user_auth_identities` 表加**双唯一索引**（照抄上游 `model/external_identity_claim.go:23-25` 的双唯一模式）：① `(provider, app_id, subject_hash)` 唯一；② `(user_id, provider, app_id)` 唯一。换绑在同一事务内先删/更新旧槽位行再写新行。 |
| C-P1-11 | 固定名称 Cookie `wx_flow` 多标签互相覆盖、`www` 与裸域 host-only Cookie 不互通 | P1 | 成立 | **P1（必修）**。① nginx 层将 `www.<brand>` 301 规范化到 canonical Host（登录/认证接口只认 canonical Host）；② 浏览器关联 Cookie 名改为 **`__Host-wx_flow_<flow短ID>`**（`__Host-` 前缀强制无 Domain、`Path=/`、Secure），每个登录事务独立 Cookie 名（上限 8 个，超出删最旧），并发多标签互不覆盖；`redeem` 的 URL 或路径里携带 `flow_id` 用于定位对应 Cookie。 |
| C-P1-12 | 微信绑已有手机账号 A 且 A 开 2FA：`setupLogin` 发出 challenge 后流程结束，二验完成后无人写微信绑定 | P1 | 成立（中转页解决不了，需登录后补提交） | **P1（必修）**。核实 `controller/user.go:165-168`（challenge 直接 `ApiSuccess` return）与上游二验 handler（`router/api-router.go:101-102`）无回调点。**统一两段式「登录后绑定」状态机**：微信手机号匹配到已有账号 A 时，先生成 10min `wechat_bind_intent`（绑定目标 `user_id`、openid、unionid、浏览器 Cookie 哈希）→ 让用户走 A 的正常登录（手机号验证码 + 如有 2FA 走 `/otp`）→ **登录完全建立会话后**，前端安全确认卡调 `POST /api/apiduo/auth/wechat/bind/confirm` 消费 `bind_intent`（事务内校验 `ValidateAuthSessionWithTx` 且 `intent.UserId == 当前会话 UserID`）写入绑定。**绝不写入绑定早于 2FA 完成，也不让任何用户丢失绑定**。 |
| C-P1-13 | `code`/`state`/`wx_ticket` 会进 Gin 访问日志（`SanitizeURLForLog` 不含它们） | P1 | 成立，给出 0 上游改动修法 | **P1（必修）**。核实：`middleware/logger.go:40-49` 只对 `/api/oauth/` 和 `/oauth/` 前缀去 query，其它路径调 `SanitizeURLForLog`（`relay/common/relay_utils.go:70-99` 确实不含 `code`/`state`/`ticket`）。采用 P0-Final-2 的方案 + Claude 技巧：**URL 参数一律命名含 `token`（如 `login_token`）**（自动命中脱敏 `strings.Contains(normalized, "token")`）+ callback handler 首行读完参数后执行 `c.Request.URL.RawQuery = ""`（logger 在 handler 返回后才执行，触发第 47 行 `URL.Path` 干净分支）+ **nginx 认证回调 location 配置不记录 query 的 log_format**。 |
| C-P1-14 | `SessionCookieOriginGuard` 热开站 origin 不在静态 `SESSION_COOKIE_TRUSTED_URL` 里导致 refresh/logout 403；会话未绑 site | P1 | 成立，「免重启开站」不成立 | **P1（必修，撤回「热开站免重启」承诺）**。核实：`auth_origin.go:62-74` 在 nginx HTTP 回源时 `request.TLS==nil` 导致 `requestOrigin` scheme 为 `http`，`https` Origin 只能命中启动时从 env 读的 `SessionCookieTrustedURLs`（`common/session_cookie.go:45-117`）。因此：**P1 所有品牌 origin 必须预登记在 `SESSION_COOKIE_TRUSTED_URL`，`SESSION_COOKIE_SECURE=true`，`SESSION_COOKIE_DOMAIN` 留空（host-only）**；新增品牌站流程 = 更新静态 `APIDUO_BRAND_SITES_JSON` + 更新 `SESSION_COOKIE_TRUSTED_URL` + 滚动重启实例（分钟级，如实写明，不吹热加载）。同根父子域如要共享 Cookie 需显式配置 `SESSION_COOKIE_DOMAIN`，跨根域保持 host-only。 |
| C-P1-15 | 中心 SSO 会话独立表缺登出联动、`auth_time/amr` 与跨库吊销传播 | P1 | 成立（N6 补充签发时机） | **P1 推迟到 P2（P1 不做中心长期 SSO 免登）**。P1 同库站微信/手机号登录本来就是一站一会话，无需中心 SSO Cookie；P2 实现 OIDC SSO 时按共识补齐：`user_sso_sessions` 只在**完整登录（含二验）结束后的会话态请求**中签发，存 `auth_time`/`amr` 且不随免登刷新，`AuthVersion` 变更校验中心库。 |
| C-P1-16 | OIDC code 重放吊销顺序反了（先吊销后验 PKCE 会被恶意拒绝服务吊销合法授权）；现有 API 拿不到已消费行 | P1 | 成立，建议首版极简只发 id_token（主调度修正：标准库需 access_token） | **P1（P2 OIDC 阶段必修）**。核实：`GetAuthFlow`/`ConsumeAuthFlowWithAction` 对已消费行直接返回 `ErrAuthFlowConsumed` 不返回原记录（`model/auth_flow.go:228,267`）。修正设计：自写 code 兑换逻辑，**先完整验证 client_id + redirect_uri + PKCE verifier（用 `BASE64URL(SHA256(ASCII(verifier)))`）全部正确，再检查 `consumed_at`**；若已消费，吊销关联 `grant_id` 的 access_token（先**提交**吊销事务再返回错误，避免回滚）；首次消费与签发记录同事务提交。token 响应正常包含标准短期 `access_token`（否则标准 `oauth2` 库报 missing access_token），但自有客户端只消费 `id_token` 不调 userinfo。 |
| C-P1-17 | 跨库旧账号认领仍可被二次放号接管；缺 `UserInfo.sub == id_token.sub` 一致性校验 | P1 | 部分成立（认领并入休眠闸） | **P1（P2 跨库阶段必修）**。认领已有本地账号必须验证**原账号的独立凭证**（原账号密码或 TOTP，而非「中心短信一遍 + 本站同号短信又一遍」这种同源证明）；若只走休眠闸路径认领，必须叠加休眠闸规则并如实记录残余风险。客户端强制校验 `id_token` 签名/`iss`/`aud`/`exp`/`nonce`，若调 userinfo 必须核对 `userinfo.sub == id_token.sub`（OIDC Core §5.3.2）。 |
| C-P1-18 | `user_promo_entitlements` 首购核销表没有接入实际下单/支付事务，形同虚设 | P1 | 成立 | **P1（必修，裁剪原则）**：核实购买守卫 `controller/apiduo_coding_plan_purchase_guard.go:12-25` 与 `model/subscription.go:580-598` 只按 `userId + plan.Id` 查 `HasPriorPlanPurchase`。**P1 不建不落空的 `user_promo_entitlements` 表**：首购优惠仍走现有 `HasPriorPlanPurchase`；若业务要求「同手机号跨账号限购」，必须把手机号主体检查写进 `HasPriorPlanPurchase` 的上游事务点（单独申报上游块预算后再上线该优惠），在此之前**新渠道不叠加额外的手机号维度首购减免承诺**。 |
| C-P1-19 | 自动调用 `BindInvite` 绕过现有用户主动确认；误读 `InviteSelf` 与 `BindInvite` 返回值 | P1 | 倾向成立（保留三段式） | **P1（必修）**。我上一轮确实误读了！核实源码：`controller/apiduo_invite.go:86` 的 `UserInviteSelf` 只返回 `candidate`（候选人）；前端卡片 `coding-plan-invite-card.tsx:113-137` 弹窗让用户「Confirm invitation / Skip for now」主动确认；`model.BindInvite` 签名是 `(string, error)`（返回邀请人昵称与 error，`model/apiduo_invite.go:408`），**没有 `already_bound` 返回值**！且 `Invite` Cookie 是同 Host Cookie，回到发起站后仍可读取（不必然丢）。**修复**：保留「touch 候选 Cookie → 用户确认 → 主动 `bind`」三阶段，flow 里只透传候选码供回原站恢复候选状态，**登录流程绝不自动调用 `BindInvite`**。`users.aff_code`（老邀请）与 Token Plan `invite` 分开处理；若显式传 `InviterId` 需在 `tx.Create` 前赋给 `user.InviterId` 字段（`FinishInsert(inviterId)` 只发奖励日志不写该列）。 |
| C-P1-20 | 三库索引兼容（864B 超 4KB 页 767B）与 master 迁移非分布式互斥 | P1 | 部分反驳（上游已有 varchar(512) 唯一索引 2048B，证明线上是 3072 上限）；互斥成立 | **部分成立，按证据仲裁**：**索引 767 字节顾虑不成立**（上游 `PasskeyCredential.CredentialID` 就是 `varchar(512) uniqueIndex` = 2048B，`model/passkey.go:26`，线上库已存在该表，证明支持的是 16KB 页/3072B 上限）。但**主调度发现 Codex/Claude 都漏掉的更大隐患：MySQL 默认 `utf8mb4_general_ci` 不区分大小写**——openid 大小写敏感、手机号唯一哈希若被 collation 折叠或比较会出歧义！修复：唯一索引列统一用 **`subject_hash char(64)`（`SHA-256(provider|app_id|subject)` 的 hex，纯小写 16 进制无大小写歧义）**，索引总长 `24+64+64=152` 字符（最大 608B），原值 `subject` 存普通列复核，双保险彻底免疫 collation 差异！另外 `A:138` 与 `A:151` 的 `Subject` 长度 190 vs 128 矛盾统一为 128。迁移互斥：`common/init.go:91` 的 master 仅看 `NODE_TYPE != "slave"`，蓝绿双实例部署时须保证只有一个 `master` 或串行执行迁移后再扩容。 |
| C-P1-21 | 中心 Passkey RP 与品牌站本地 `setupLogin` 二验冲突，纯 Passkey MFA 用户被锁死 | P1 | 成立（登录策略不看 Host） | **P1（必修）：P1 砍掉「中心统一 Passkey RP」**。核实：`service/security_verification.go:361-365` 登录策略只看 `state.HasPasskey` 不看当前域名；`BuildLoginWebAuthn`（`service/passkey/service.go:110-115`）按 `credentialRPID` 过滤 origin，若凭据 RP 是 `passport.tokenduo.cn`，浏览器在 `tokenduo.cn` 页面根本无法调起该 RP 的 WebAuthn（同源策略 SecurityError）。**P1 不动 Passkey 注册/登录域，保持存量 Passkey 原 RP 使用**；若用户在 A 站绑了 Passkey 去 B 站登录触发二验，提供「回常用登录域验证」入口（P2 通过中心 OIDC SSO 完成 Passkey 验证后签发回站 code 天然解决）。 |
| C-P1-22 | 密码恢复策略不一致：上游邮箱找回 `/api/user/reset` 不查 MFA 直接重置密码；弱口令检查缺失 | P1 | 成立（属会话强制下线非直接绕过 2FA） | **P1（必修）**：新品牌站若有邮箱找回入口，与短信找回共享同一套「已开 2FA 强制 MFA 或人工恢复」策略；在自有密码设置/找回入口强制密码强度（复用 `common.HashAccountPassword` 校验 + 本地常见弱口令字典黑名单，不依赖外部在线 HIBP 服务）。 |
| C-P1-23 | 用户软删/硬删不清新身份表，手机号被永久占用 | P1 | 成立（建议复用 external_identity_claims，主调度补充其软删也不释放） | **P1（必修）**。核实：上游 `releaseAllExternalIdentitiesWithTx` **只在硬删除 `HardDelete` 调用（`model/user.go:1047`），软删除 `user.go:965-995` 不调用**！且 `external_identity_claims` 是上游表无手机号元数据，故仍用自有 `user_auth_identities` 表。生命周期规则：**软删除期间保留占用（防恶意注销重注册抢号），硬删除后由自有定时清理任务清理「指向已不存在或软删超 30 天 `users` 行」的孤儿身份记录释放手机号**（0 上游块，不动 `user.go` 已满 3 块的删除函数）；所有按 identity 查用户处必须联查 `users.status=enabled AND deleted_at IS NULL` 双保险。 |
| C-P1-24 | 跨库微信入口 S3「所有站通用」与禁止跨库共享 `auth_flows` 自相矛盾 | P1 | 成立 | **成立，已在 P0-Final-4 修正**：S3 仅同库站；跨库一律 OIDC 且微信扫码发生在中心域内部。 |
| — | 主调度新增补充（双方部分提及但未展开的细节） | — | — | 见 §2.1 补充清单。 |

### 2.1 主调度在交叉复核中额外发现并核实的新增项

1. **`InsertWithTx` 内部硬编码覆盖 `AffCode`（4 位）与 `Quota`**：
   - 前几轮（含 Codex）只说「4 位碰撞」，但 `model/user.go:753-754` 实锤：`InsertWithTx` **内部直接写 `user.AffCode = common.GetRandomString(4)`**！即使你在调用前把 `user.AffCode` 设成 10 位，传进 `InsertWithTx` 也会被覆盖成 4 位！
   - 另关于碰撞概率口径，Codex 纠正得对：我之前写的「5000 用户碰撞率 57%」是「1 万个不同码累积至少碰撞一次」的历史概率，**单次新用户注册的撞码率**在 N=62^4≈1477 万空间下，`n=5000` 时单次撞码率约为 `5000/14776336 ≈ 0.034%`（若 MySQL collation 大小写不敏感变成 36^4≈168 万空间则升到 **0.3%**，且历史累积碰撞率超 99%）。无论哪种口径，高频自动注册下 4 位无重试都是隐患。
   - **正确做法（0 上游块）**：在自有 `model` 包文件中写专用建号函数，直接 `tx.Create(user)`（或调私有 `user.prepareForInsert(tx)`，同包可调用），自己赋 10 位 `AffCode`（`utf8mb4` 索引下 10 位 62 进制碰撞率忽略不计，并对 1062/23505 唯一冲突做有界重试 5 次）与 `user.InviterId`、`Role=common.RoleCommonUser`、`Status=common.UserStatusEnabled`、`AuthVersion`（`InitializeUserAuthVersions` 在 master 跑过，新行 GORM 默认 1——同包调用 `prepareForInsert` 最稳妥），事务内同时写 `user_auth_identities` 与 flow 消费，提交后再调 `user.FinishInsert(inviterId)` 与 `model.PublishUserAuthCache`。
2. **`common/verification.go` 是「超 10 触发清理过期项」，不是「容量上限 10」**（Codex 核实 `common/verification.go:23-25,36-45`）：纠正我上一轮的描述。「进程内 map、多实例不共享、TTL 10min」依然成立，所以新短信验证码继续禁用它是正确的，只是理由表述要准确。
3. **`common.SessionSecret` 默认是进程级随机 UUID（Claude N7，极其重要的运维隐患）**：
   - `common/constants.go:39`：`var SessionSecret = uuid.New().String()`，只有显式设置环境变量 `SESSION_SECRET` 才会覆盖（`common/init.go:52-60`）。
   - 如果没显式配 `SESSION_SECRET`，每次进程重启、或同库多个实例之间，`auth_flows` 的 HMAC 哈希、JWT 签名全部不一致——**微信在 A 实例发起写了 flow，回调被负载均衡到 B 实例直接查不到 state！重启一下服务，在途登录流程全部失效！**
   - **P1 Preflight 强制检查**：同库共享 `auth_flows` 的所有实例必须显式配置相同的 `SESSION_SECRET`；手机号 `subject_hash` 的哈希 pepper **用独立的 `APIDUO_PHONE_PEPPER`**（不复用 `SessionSecret`，防止未来运维轮换会话密钥导致手机号查询哈希全变）。登录审计 `login_method` 必须显式 `c.Set("login_method", "sms")` / `"wechat"`（否则 `loginMethodFromContext` 对自有路径全部记为 `"unknown"`，`controller/user.go:133`）。
4. **上游 `model.CreateAuthFlow` 与 `model.UpdateAuthFlowPayload` 的事务边界**：
   - 在 `package model` 自有文件里可以直接调用私有的 `createAuthFlowWithTx(tx, ...)`（`model/auth_flow.go:152`），这样「建用户 + 消费建号 flow + 写 identity」才能放在同一个 `DB.Transaction` 里原子提交，绝不会出现「用户建了但 identity 没写上」的半状态！这是同包自有文件的最大优势。
5. **旧微信绑定入口 `/api/oauth/wechat/bind` 允许 PAT 且不认识新微信身份（Claude N5）**：
   - 新身份 `wechat_open` 存自有表，而上游 `/api/oauth/wechat/bind` 写的是 `users.wechat_id`（老中转服务）。两者必须并存但隔离：新品牌站隐藏旧绑定入口，自有解绑/绑定接口严格拒绝 PAT（挂 `UserAuth()` + 声明 `accessTokenSessionRule` + handler 内 `GetSessionAuthIdentity` 确认非 PAT）。管理员后台「清空用户绑定」只清 `users` 列不影响新表 → 提供自有的「管理员解绑手机号/微信（需 Root 会话 + 审计 + 验证目标用户）」接口，或接入自有管理操作。
6. **上游 `common/verification.go` 之外的一个细节：邀请码与首购防薅的诚实边界**：
   - Claude N4 提到 `bind` 场景「精确提示号码已被占用」会造成号码注册枚举。改为：`bind` 场景同样先发送验证码，只有在**验证通过后**才告知「该手机号已绑定其他账号」，未验证前统一返回「验证码已发送」（结合发送频率限制，外部无法低成本枚举）。

---

## 3. 修订后的架构核心机制（已合并进总纲 v3）

### 3.1 同库 P1 手机号登录/自动注册（最终版流程）

1. 用户访问 `https://tokenduo.cn/sign-in`（nginx 已将 `www.tokenduo.cn` 301 到裸域）。
2. 默认第一 Tab「手机号登录」：`POST /api/apiduo/auth/sms/send`（JSON Content-Type + Origin 白名单校验）。
   - 校验人机验证（阿里云验证码 2.0，`T001` 才放行；人机验证独立预算未熔断）→ 全局限流 + IP/IPv6 `/64` 限流 + **手机号跨 scene 共享 60s 冷却与单号日限额**。
   - 调阿里云 PNVS `SendSmsVerifyCode`（固定 `SchemeName`、`CodeLength=6`、`CodeType=1`、`DuplicatePolicy=1`、`ReturnVerifyCode=false`）。
   - 创建本地 `auth_flows`（`Purpose="auth_sms"`，TTL 5min，Payload 存 `{phone_masked, phone_subject_hash, gen, scene, failed_attempts:0, browser_hash}`），并 `INCR` Redis `sms:gen:<phone_hmac>` 使该手机号所有旧 SMS flow 的代次过期。
   - 种 `__Host-sms_flow_<flow短ID>` Cookie（HttpOnly, Secure, SameSite=Lax, Path=/api/apiduo/auth，值为随机 verifier），响应返回 `{flow_id, masked_phone, expires_at}`（不区分手机号是否已注册，统一话术防枚举）。
3. 用户输入 6 位验证码：`POST /api/apiduo/auth/sms/verify`（强制 JSON + Origin 白名单 + 携带匹配的 `__Host-sms_flow_<id>` Cookie 哈希）。
   - 本地短事务检查 flow 有效、`gen` 为当前代次、失败次数 <5；不持锁调 PNVS `CheckSmsVerifyCode`（3s 超时，看 `Model.VerifyResult == "PASS"`）。
   - 核验通过后短事务 `ConsumeAuthFlowWithAction` 原子消费（内层只 `ValidateAuthSession` 无需会话，核对代次仍最新）。
   - 查 `user_auth_identities`（`provider='mobile', app_id='', subject_hash`）：
     - **已存在 → 找到 `user_id`**：
       - **先过「二次放号休眠闸」（见 3.2）**，需要补验的走临时 `dormant_verify` flow（不直接签会话）；
       - 不需补验：调 `setupLogin`（前 `c.Set("login_method", "sms")`）→ 前端 `handleLoginResult` 处理 bundle 或 `/otp` 二验。
     - **不存在（新手机号）**：检查 `RegisterEnabled` 与 `MobileRegisterEnabled`（含 `self_use_mode` 按项目现行规则）：
       - 允许注册：一个 `DB.Transaction` 内：创建 `user`（10 位 `AffCode` 有界重试 + 显式 `Role/Status`）+ 写 `user_auth_identities`（`last_verified_at=now`）+ 原子消费 SMS flow；提交后 `user.FinishInsert(inviterId)` + `PublishUserAuthCache` → `setupLogin`。
       - 未开放自动注册：返回统一引导「该手机号尚未注册，请联系管理员或选择其他方式」。
   - 失败处理：PNVS 返回非 PASS 或超时时，短事务独立 `failed_attempts+1`（`>=5` 则标记 flow `consumed_at` 作废），并按 `号码 × IP/64` 累计 1h 窗口。

### 3.2 二次放号「休眠闸 + 引导强因子」最小防线（采纳 Claude 修正 Codex 的思路）

- 核心事实诚实写明：**活跃使用期内 SIM Swap/号码即时补卡无法靠纯短信自身防御**，因此：
  1. **活跃免打扰**：`user_auth_identities.last_verified_at` 记录最近一次短信验证通过时间。只要 90 天内有过短信验证，日常登录保持「输手机号→收码→进控制台」的丝滑体验。
  2. **休眠触发闸**：距 `last_verified_at` **超过 90 天**（可配）且账号有资产（`quota > 0` 或存在有效 Token Plan 订阅或存在 API Key）时，短信验证通过后**不直接调 `setupLogin`**：
     - 账号已设密码 → 提示补输登录密码（或微信扫码登录，若已绑微信）；任一通过即放行并刷新 `last_verified_at`。
     - 账号已绑微信但未设密码 → 引导微信扫码补验（微信不会二次放号）。
     - 纯手机无密码无微信 → 进入辅助核验（提示输入最近一次充值金额区间/订单号等历史信息辅助验证，或引导人工客服申诉），核验通过才放行并强制引导设置密码或绑微信。
  3. 新注册纯手机用户在获得资产后，安全中心与登录后 Banner 持续温和引导绑定微信或设置密码（绑定微信已证明与手机号同属一人且微信稳定性远高于手机号）。
- 这避免了 Codex「只要有过一次资产就永久要求 MFA，且纯手机用户根本没地方设 MFA（P1-06）」的逻辑死结，同时切断了「号码被回收几个月后新号主凭短信直接登录搬走 API Key」的主要路径。

### 3.3 统一自有 Step-up Grant（自有接口专用，因子不降级）

- 签发入口：`POST /api/apiduo/auth/step-up/verify`（需有效登录会话 `UserAuth` 且拒绝 PAT）：
  - 请求 `{action, target, method, code, password, password_encrypted, encryption_key_id}`。
  - 服务端按 `allowedStepUpMethods` 强制校验允许的 method（有 2FA 只许 `2fa`；无 2FA 有密码只许 `password`；纯手机只许 `sms` 且发到已绑手机）；短信发码端点独立 `/step-up/sms/send`。
  - 校验通过后创建 `Purpose="auth_stepup_grant"` flow（TTL 60s），Payload 存：`{AuthSessionIdentity 完整四元组(含 SessionVersion), action, target_hash, method}`，返回 `grant_token`。
- 消费规则：各敏感接口（`phone/rebind`、`password/set-initial`、`wechat/unbind`、`phone/unbind`）接收 `grant_token` → `ConsumeAuthFlowWithAction` 原子消费（action 内调 `ValidateAuthSessionWithTx` 校验 `SessionVersion` 等未变）→ 校验 `action` 与 `target_hash` 与本次请求完全一致 → 提交后执行对应业务。
  - **换绑手机号 / 解绑手机号**：业务事务内重算「剩余可用登录方式」（密码 / 绑定微信 / 其它有效凭证，至少留 1 个；若 2FA 开启只算第二因子不算主登录）→ 更新 identity → `IncrementUserAuthVersionWithTx` → 提交后 `PublishUserAuthCache` + `RevokeAllUserSessions` → 前端重新登录（最彻底消除旧会话风险）。
  - **首次设密 `password/set-initial`**：校验当前用户确无密码（`firstPassword=true`）→ 调 `model.ChangeUserPassword(identity, user, true)` → `model.PublishUserAuthCache` → `service.AdvanceCurrentSessionToUserVersion`（保当前会话、踢其它设备）→ 返回 `authRotationData` 给前端按上游旋转接口处理（**不调 `WriteRefreshCookie`**）。
  - **绑定微信 `wechat/bind` / `wechat/bind/confirm`**：不递增 `AuthVersion`，只写 identity 并审计。

### 3.4 微信首次关联已有账号 A 的统一状态机（无 2FA 断点）

```
微信回调拿到 openid/unionid（中心域完成）
  → 生成一次性 login_handoff（带 wx 身份）
  → 发起站 POST /login/handoff 消费后判断：
      ├─ 微信 openid 已绑定 user A → 休眠闸检查 → setupLogin(A)（有 2FA 走 /otp）→ handleLoginResult
      └─ 微信未绑定任何账号 → 暂存 openid 到短时 HttpOnly Cookie 关联的 pending_wx 记录（10min）
            → 前端进入「微信首次登录，请验证手机号」页（本站即可完成短信验证）
            → 用户输入手机号并收码、输码验证（复用 SMS 流程，purpose 标记 intent=wx_bind）：
                 ├─ 手机号无账号 & 允许注册 → 同一 DB 事务建 user + mobile identity + wechat identity
                 │     → 提交后 FinishInsert + setupLogin → 完成（一步到位）
                 └─ 手机号已有账号 A → 不立即绑定！返回「验证通过，确认登录后关联微信」
                       → 调 setupLogin(A)（若 A 有 2FA，前端正常走 /otp 完成二验）
                       → 前端检测到「登录成功但存在 pending_wx」→ 弹出确认卡「将微信绑定到当前账号」
                       → 用户确认 → 调 POST /wechat/bind/confirm（需当前登录会话，不带 PAT）
                       → 后端消费 pending_wx flow（绑定 AuthVersion 与 UserID），写入 wechat identity → 完成
```

这个状态机：
- 覆盖了「无 2FA 直接建号绑定」和「有 2FA 先过 `/otp` 再确认绑定」所有分支，**没有任何上游代码改动需求**；
- 在手机号已有账号 A 时，强制用户先证明能登上 A（含 MFA），再绑定微信，彻底杜绝「只凭手机号短信就把自己的微信挂到有 2FA 的别人账号上」的旁路（对比：如果绑微信发生在登录 A 之前，攻击者拿到受害者手机号验证码就能给自己微信开后门，2FA 形同虚设——原方案正是踩了这个坑！）。

---

## 4. 上一轮自我复核报告（`auth-architecture-review-2026-12-31.md`）的错误修正清单

| 上一轮我写的结论 | 本次三方复核裁定 | 正确事实（已核实） |
| --- | --- | --- |
| `common/verification.go`「容量上限仅 10」 | 表述错误（核心结论仍对） | 超过 10 条时触发过期项清理，不是最多只能存 10 条；但仍是进程内 map、多实例不共享、TTL 10min，禁用其做新短信码的理由不变 |
| `AffCode`「5000 用户碰撞率 57%、1 万 96.61%」暗示单次注册撞码概率 | 概率口径混淆，Codex 纠正成立 | 57%/96.61% 是「该规模下历史至少出现过一对碰撞」的累积概率；5000 用户时单次撞码率约 0.034%（若 CI collation 则更高）。另外上游注册失败常返回 HTTP 200 `success=false` 而非 500（`controller/user.go:306-312`）。修复仍需自有 10 位 AffCode + 重试（因 `InsertWithTx` 硬编码 4 位） |
| 「`UserInviteSelf` 会自动消费、`BindInvite` 重复绑定返回 `already_bound` 成功类型」 | 误读源码，撤回（Codex P1-19 铁证） | `UserInviteSelf` 只返回候选 `candidate`；前端有确认弹窗需用户点击 `Confirm invitation` 才调 `BindInvite`；`BindInvite` 返回 `(name string, err error)`。新流程禁止自动 `BindInvite` |
| 「`UpdateUserOAuthBindingForSessionWithTx` 要求已有会话，所以写绑定必须先有会话」 | 以偏概全（Codex 指出 `CreateUserOAuthBindingWithTx` 本身不要求会话） | 正确区分两个函数：`CreateUserOAuthBindingWithTx` 不查会话，`UpdateUserOAuthBindingForSessionWithTx` 查会话；不过跨库映射仍用自有表更清晰，不依赖上游 `custom_oauth_providers` 预置数据 |
| 「PNVS `ReturnVerifyCode` 官方默认是 `true`」 | 官方文档仅示例值为 `true`，未明确写默认值（Codex 核实） | 表述修正为：官方示例为 `true`，**代码中必须显式传 `false`**，不依赖默认值 |
| 「校验超时/5xx 网络错误应 Fail-Closed 不放行」与后来改的「降级 PoW」摇摆 | 定级与定位明确 | 网络 5xx 不放任裸发，降级时叠加 PoW（仅作附加摩擦）+ 收紧配额 + 告警；`T002`/`T005` 严格拒绝当正常验证，走受限降级 |
| 「`aff` 邀请码跨站跳转 Cookie 会丢 → 登录时直接自动绑定 `BindInvite` 补偿」 | 错误且危险（既违背用户意愿又混淆两套邀请体系） | 同根域回原站 Cookie 不丢；Token Plan 邀请保留候选→用户确认→主动绑定三阶段；只透传候选码，不自动绑定 |

---

## 5. 最终 P1 最小可上线范围与合并预算（三方收敛后）

### 5.1 P1 做什么（只做同库「手机号为主 + 微信为辅」）

- **适用站点**：`tokenduo.cn`（默认开启手机号 Tab，微信按配置开启）、`jieapi.cn`（如配置开启）、`passport.tokenduo.cn`（仅作微信回调与交接域，nginx 只放行认证相关路径与必要静态资源，不暴露控制台写接口）。
- **P1 必做清单**：
  1. 自有身份表 `user_auth_identities`（双唯一索引、`subject_hash` hex 索引、app_id/unionid/last_verified_at）+ 迁移挂载（`model/main.go` 既有 `APIDUO:coding-plan` 块内加 4 行，`blocks +0, deleted +0`）。
  2. 静态站点信任配置（env `APIDUO_BRAND_SITES_JSON`，不进 `options` 表，代码不可写）+ Host 精确白名单校验。
  3. 启动 Preflight：`SESSION_SECRET` 显式配置且多实例一致（指纹核对）、`APIDUO_PHONE_PEPPER` 配置、`SESSION_COOKIE_SECURE=true`、`SESSION_COOKIE_DOMAIN` 空（host-only）、`SESSION_COOKIE_TRUSTED_URL` 含全部 canonical HTTPS origin、nginx real_ip 生效。
  4. 阿里云 PNVS 短信接入（显式参数、单号当前代次 `gen`、锁外核验 CAS、失败计数独立提交、`号码 × IP` 失败限流）+ 阿里云验证码 2.0（RAM `yundun-afs:VerifyCaptcha`、只认 `T001`、本地 CertifyID 防重放辅助、独立日预算熔断）。
  5. 手机号登录/自动注册（10 位 `AffCode` 自建事务 + `FinishInsert` + `PublishUserAuthCache`）、休眠闸、设置初始密码 `password/set-initial`、绑定/换绑/解绑手机号、找回密码（遵守 MFA 优先与 24h 新绑冷静期）。
  6. 微信开放平台网站应用扫码（中心域回调、浏览器 `__Host-wx_flow_<id>` Cookie 绑定、后端 redeem + HttpOnly handoff Cookie + 前端 `POST /login/handoff` → `setupLogin` → `handleLoginResult`、首次绑手机号状态机、登录后 `wechat/bind/confirm`、解绑最后登录方式保护）。
  7. 前端 `ApiduoSignIn`（`web/src/features/apiduo-login/` OWN 目录）新增手机验证码 Tab 与 handoff 消费、微信绑手机确认组件；**不改 `user-auth-form.tsx`、不改 `sign-in.tsx`、不新增文件路由（`routeTree.gen.ts` 零改动）**。
  8. nginx vhost 配置：
     - 新品牌站与中心域屏蔽旧匿名 OAuth 登录入口（`GET /api/oauth/wechat`、匿名 `GET /api/oauth/:provider` 等）；
     - 认证回调路径 access log 去 query；
     - 配置 `real_ip_header` / `set_real_ip_from` 让后端拿到真实 IP。
  9. 文案只进 `web/src/i18n/apiduo/*.json`（7 语言键一致），不碰上游 `locales/*.json`。
  10. **PAT 规则声明**：在自有 `middleware` 文件的 `init()` 中写 `accessTokenRouteRules`：
      - 匿名登录端点：`accessTokenSessionRule`（不挂 `UserAuth` 或挂 `TryUserAuth`，匿名请求正常进 handler；测试枚举时恰好声明 1 次通过 `TestAccessTokenRouteRulesCoverEveryDashboardRoute`）。
      - 需登录会话的绑定/换绑/step-up/解绑端点：挂 `middleware.UserAuth()` + `accessTokenSessionRule`，handler 内用 `middleware.GetSessionAuthIdentity(c)` 强校验（拒绝 PAT 会话），**连带 legacy PAT 一并 403 拦截**（已核实 `enforceAccessTokenRoute` 中 `accessTokenRuleSession` 分支在 `lookup.legacy` 放行之前，`middleware/auth.go:326-329`）。
  11. 邀请与首购：邀请保留「候选 → 用户确认 → `BindInvite`」；首购沿用 `HasPriorPlanPurchase`，不建无人消费的 `user_promo_entitlements` 空表。

### 5.2 P1 明确推迟（防过度工程）

| 推迟项 | 移到 | 原因 |
| --- | --- | --- |
| 自研 OIDC Provider（authorize/token/jwks/userinfo/discovery） | P2 | 同库站登录完全不依赖 OP |
| 中心长期 SSO Cookie、`user_sso_sessions`、跨站免登 | P2 | P1 同库各站本地登录已闭环，微信票据只是 60s 一次性交接 |
| 跨库 `user_passport_links`、跨库 `passport_subjects`、跨库 OIDC 客户端、Studio 资产映射 | P2 | 和 OIDC OP 一起设计实施，避免提前固化错误映射 |
| `BrandRegistry` 后台可视化编辑页（`section-registry.tsx` 已 14 块） | P2 | P1 用 env 静态配置零上游改动，彻底绕开「14 块设置文件加块 vs 超限不加块」的两条红线冲突，也绕开通用 option 写入旁路 |
| 中心 Passkey RP 统一与存量迁移 | P3（重新评估） | 与每用户单 Passkey 唯一索引 + 本地二验冲突，P1 保持存量 RP 不动 |
| 公众号 `snsapi_base` 静默授权、小程序身份归集 | P2/P3 | 微信服务号资质到位再做 |
| 运营商一键登录、ASN/VPN 画像、自研 PoW 降级、跨库全网冻结 | P2/P3 | 非 P1 核心闭环 |

### 5.3 P1 合并预算影响（精确测算）

- **上游文件改动**：仅 `model/main.go` **1 个文件**——在 `migrateDB()` 内**已存在的** `/* APIDUO:coding-plan:BEGIN */`（第 438 行）块内部末尾追加 4 行 `MigrateApiduoAuthTables` 调用（不新增标记块、不删除任何上游行）。
- **前端上游文件改动**：**0**（只改 OWN 的 `web/src/features/apiduo-login/` 目录和 `web/src/i18n/apiduo/*.json`）。
- **预估成本增量**：
  - `files`：**+0**（489 → 489，`model/main.go` 已在 489 个文件列表内！）
  - `blocks`：**+0**（2432 → 2432）
  - `added`：**+4 左右**（28306 → ~28310，仅那 4 行迁移调用；其余全部是新增 OWN 文件，不计入 `sync-base` diff）
  - `deleted`：**+0**（8915 → 8915）
- 因此 `.apiduo/merge-budget.txt` 只需按规则微调 `added` 上限（附理由：在既有标记块内挂接自有表迁移）或保持预算机制允许余量（按仓库现行规则执行：跑完 `go run ./tools/markercheck -cost` 实测后按规矩填数字附理由）。`TestAccessTokenRouteRulesCoverEveryDashboardRoute` 与 PAT scope AST 测试通过自有 `init()` 规则声明满足（不新增 `VerificationScope*` 包级常量，规避 AST 测试）。

---

## 6. 三方复核流程记录与诚实声明（含工具运行状态）

本次评审过程完全透明，如实记录：
1. 第一次并行启动时，Claude Code 因默认加载环境注入的外部 MCP 配置导致初始化挂起（11 分钟仅消耗 1.15s CPU）；Codex 因脚本内使用了 shell `&` 被任务管理器清理。
2. 重新启动时：
   - Codex（`codex exec -p review -s read-only`，`gpt-6.3-astra`）一次跑通（约 11m39s，exit=0），产出 689 行完整评审报告。
   - Claude Code 第一轮深度阅读源码约 12 分钟、读完主流程代码后，在最后一次模型流式请求时遭遇本机代理 `7897` 长连接挂死（进程 0% CPU、无子进程、事件流停止）。主调度终止该挂死会话，提取了其已产生的 5.1 万字符思考记录作为背景，启动了一个**全新会话的 Claude 第二轮聚焦评审**（任务含独立核查 Codex 27 项 + 提出自身独立新发现 N1–N8，限工具 ≤22 次）。该会话在 9m59s 正常完成（exit=0），因 `--max-turns` 触及上限后输出的文本分两段写入会话 jsonl，主调度已从 `~/.claude/projects/.../*.jsonl` 完整还原全部 139 行报告。
3. Claude 在报告中诚实标注了其未独立核实/未联网核实项（例如 `P1-19` 邀请细节 Claude 未读源码标「倾向成立」，已由主调度与 Codex 源码交叉核实坐实；Claude 的 `P1-20` 索引反驳正确；Claude 的 `P1-16`「只发 id_token 不发 access_token」建议在标准 OIDC `oauth2` 客户端库下会因缺少 `access_token` 报错，主调度已在上表中修正为「响应含标准 access_token，但自有客户端只消费 id_token 不调 userinfo」）。
4. 三方全程未修改任何业务代码；评审后 `git status` 与评审前基线一致（仅新增本次方案与报告文档）。
