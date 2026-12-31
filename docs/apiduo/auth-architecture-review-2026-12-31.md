# 注册登录总纲方案对抗性复核报告（2026-12-31）

> **后续评审说明（2026-12-31）**：本文是对初稿的第二轮自审报告。随后已拉取 **Claude Code 与 Codex 进行独立三方交叉复核**，发现本文亦有若干误读（如 `common/verification.go` 是「超 10 触发清理过期」而非硬容量上限 10、`BindInvite` 返回 `(name, err)` 且无自动绑定、`AffCode` 累积碰撞率与单次撞码率口径混淆、`InsertWithTx` 硬编码覆盖 4 位 `AffCode`、跨站 2FA 回调断点与 Cookie 覆盖、`text/plain` 表单利用 `common.DecodeJson` 不查 EOF 尾部垃圾进行 CSRF 等）。
> **最新实施请以总纲 v3（`docs/apiduo/auth-architecture-passport-2026-12-31.md`）与三方交叉复核报告（`docs/apiduo/auth-architecture-3way-review-2026-12-31.md`）为准。**

> 复核对象：`docs/apiduo/auth-architecture-passport-2026-12-31.md`（初稿）  
> 复核方法：逐条回源码查证（含直接运行 `go run ./tools/markercheck` 与 `go run ./tools/markercheck -cost`）、调取阿里云/微信/OWASP 官方文档原文，不以既有记忆或文档自述为证据。  
> 复核结论：**架构主骨架（中心认证域 `passport.tokenduo.cn` + 同库本地直连 / 跨库标准 OIDC 双模式 + BrandRegistry）成立，予以保留；但初稿中有 12 处具体实现断言存在错误或安全隐患，已全部修正进总纲修订版。** 本文记录每处问题的证据与修订后的正确做法。

---

## 一、P0 级问题（若不修正，实现后会产生 Login CSRF 漏洞、上线即失败或随机事故）

### P0-1  Login CSRF 结论改错方向：上游匿名 OAuth `state` 只绑数据库、不绑浏览器，确实存在 Login CSRF

- **初稿写的**：「勘误 A：上游匿名 OAuth `state` 没有 Login CSRF 漏洞（`HandleOAuth` 已做 `auth_flows` 原子一次性消费）」。
- **复核反证（铁证）**：
  - `controller/oauth.go` `GenerateOAuthCode`：对匿名 `login` 请求（`Intent == "login"`），`userID = 0, sessionID = ""`，只把随机 `state` 作为 `TokenHash` 写进 `auth_flows`；它**没有写任何浏览器 Cookie**（该 handler 内没有任何 `http.SetCookie` / `WriteRefreshCookie`）。
  - 前端 `web/src/routes/oauth/$provider.tsx`（第 117–216 行）：当 `mode === 'login'`（整页跳转或普通打开回调页）时，**直接把 URL 里的 `code` 和 `state` 发 `GET /api/oauth/${provider}`**，不检查 `sessionStorage` 里是否有该 `state` 的发起记录（`consumeOAuthLoginRedirect(state)` 只在登录成功后的第 224 行用来决定跳哪个落地页，**缺了它照样登录成功**）。
  - 因此：攻击者在自己浏览器发起 `POST /api/oauth/state` 拿到 `state_A` 并去微信/GitHub 扫码拿到回调链接 `https://目标站/oauth/github?code=CODE_attacker&state=state_A`（**不打开**，`code` 10 分钟有效且尚未消费），通过钓鱼链接/二维码发给受害者打开 → 受害者的 `/oauth/github` 页面带着 `state_A` 调后端 → 后端查到 `state_A` 存在且未消费 → **用攻击者的 code 换取攻击者身份并给受害者写入攻击者账号的 Cookie/Token**（攻击随后还能看到受害者在「自己账号」里创建的 API Key 或充值）。这正符合 OWASP Authentication Cheat Sheet 与 RFC 9700 §4.7.1 定义的 Login CSRF。
- **修订后的正确设计**：
  - **本方案自有的微信扫码登录、中心 SSO 回跳登录全部强制绑定发起浏览器**：
    1. 发起登录（`POST /api/apiduo/auth/wechat/start` 或站点 OIDC 客户端发起）时，在**发起站域**写入 `HttpOnly; Secure; SameSite=Lax; Path=/` 的 `wx_flow`（或 `sso_flow`）Cookie（32 字节随机值），并在 `auth_flows.Payload` 里保存该 Cookie 值的 **SHA-256 哈希**；
    2. 微信回调只发生在中心域、且只产出一次性 `ticket`（60s TTL）+ 302 回发起站后端消费端点（**或**前端携带 Cookie 调 `POST` 消费接口）；
    3. 消费端点强制读取当前请求浏览器 Cookie `wx_flow` / `sso_flow`，校验 `SHA-256(cookie) == flow.Payload 里的哈希`，不匹配直接 403 且不消费 flow。
    - 因 Cookie `Path=/` 且 `SameSite=Lax`（顶级 302 导航会携带），浏览器跳转回来一定带得上；攻击者在 A 浏览器发起生成的 `state/ticket`，到受害者 B 浏览器里没有对应的 `wx_flow` Cookie（或值不匹配），直接失败。
  - **跨库标准 OIDC 客户端同理**：在 `POST` 发起端点写 host-only `sso_flow` Cookie 并保存其哈希到本地 `auth_flows`（`Purpose="oidc_client_state"`），回调消费时必须匹配 Cookie 哈希；不能单纯信任 `state` 参数本身。
  - **上游已有 OAuth（GitHub/OIDC/自定义 OAuth）的 Login CSRF 风险**：属于上游存量缺陷（不在本次手机号/微信主链路使用范围，建议默认不在新品牌站开启上游裸 OAuth 登录；若未来要修，需在 `GenerateOAuthCode` 写发起 Cookie 并在 `HandleOAuth` 校验，单独评估预算）。本文同时把前稿互相矛盾的结论统一更正为：**「上游一次性消费防的是重放，不能替代浏览器绑定来防 Login CSRF」**。

### P0-2  上游文件块数核查严重失真（`security_verification.go` 已 4 块，不是 1 块；`legacy-unmarked` 不豁免成本）

- **初稿写的**：`security_verification.go` 现有 1 块可再加 2 块；`access_token_scope_test.go` 在 `legacy-unmarked` 内「不计成本」；`model/main.go` 往已有块里加行不计块；`section-registry.tsx` 块数待确认（实际计划加 1 块登记设置页）。
- **复核反证（运行 `go run ./tools/markercheck -cost` 与 `go run ./tools/markercheck` 实测）**：
  - `service/security_verification.go` **已有 4 个 `APIDUO:agent-key:BEGIN` 块**（第 33、117、437、468 行附近共 4 处独立块，前面 grep 只匹配到了文本而没数全量）——**早已超过 `CONVENTIONS.md`「≤3 块」上限，一块都不能再加！**
  - 实测各上游文件当前真实块数 / added / deleted：
    - `section-registry.tsx`：**14 块** / 88 added / 25 deleted（同样已超 3 块上限）。
    - `model/main.go`：**26 块** / 192 added / 19 deleted。
    - `router/access_token_scope_test.go`：**6 块** / 29 added / 0 deleted。
    - `router/main.go`：**5 块**；`controller/misc.go`：**3 块**（已满）；`controller/user.go`：**3 块**（已满）。
  - `tools/markercheck/main.go` 源码实证：`countBlocks` 是纯正则 `APIDUO:([a-z0-9-]+):(BEGIN|END)` 统计所有 `BEGIN`（包括嵌套在 `legacy-unmarked` 内部的），成本统计按 `git diff -U0 <sync-base>` 的 `+`/`-` 行计算——`legacy-unmarked` **只豁免「无标记新增行欠账」检查**（且 baseline 只允许下降），**不豁免四数字预算**。
  - 另外，自有文件 `model/apiduo_user_domain_*.go` 中若加无注释新块：自有文件不在成本统计内，但如果往上游文件写未闭合或嵌套错误标记，`markedLines` 会报错（标记栈严格按 `feature` 名称配对，内层 `BEGIN` 配外层 `END` 直接报错退出）。所以**往 `model/main.go` 的已有块里加行不会增加 `blocks`，但会增加 `added`（`added` 预算也锁定只降不升）**。
- **修订后的正确设计（把上游文件改动压缩到真正的最小必要集合，并给出实测预算）**：
  1. **`service/security_verification.go`：0 改动！**（改用 §三 P1-2 的「自有 SMS Step-up Grant」方案，不再往里面加 `sms` 方法或 `case "mobile":`）。
  2. **`model/account_security.go`：0 改动！**（解绑手机号/解绑微信走自有接口和自有事务检查；上游 `UnbindUserOAuthForSession` 只服务旧的 `user_oauth_bindings` 解绑，不接管新微信身份表）。
  3. **`router/access_token_scope_test.go`：0 改动！**（改用自有 `middleware/apiduo_auth_routes.go` 在 `package middleware` 内用 `init()` 往 `accessTokenRouteRules` 写规则，见 P1-4，测试全部走 `panel` 分支且断言恰好声明 1 次，无需加 `exempt`）。
  4. **`model/main.go`：1 个插入点加 4 行调用（放在文件内已有的 `APIDUO:coding-plan` 迁移块尾，`blocks` 增量 = 0，`added` 增量 +4，`deleted` 增量 = 0）**。
     - 已核实 `model/main.go` 的 `InitDB` 只在 `common.IsMasterNode == true` 时才调用 `migrateDB()`（第 215 行 `if !common.IsMasterNode { ... return nil }`），所以在 `migrateDB()` 内已有标记块里追加 `if err := MigrateApiduoAuth(DB); err != nil { return err }` **天然满足「迁移只在 master 执行」红线**，不需要在 handler 里做 `IsMasterNode` 判断，也不会有并发建表冲突。
  5. **后台设置页登记（`section-registry.tsx` + `marks.ts`）与「≤3 块」红线存在字面冲突（实测核实）**：
     - 项目长期硬约束（MEMORY）写「后台设置页须在 `site/section-registry.tsx` + `apiduo-marks/marks.ts` 登记」；而 `CONVENTIONS.md` 写「单个上游文件的 apiduo 块不超过 3 个，现有超限文件不允许再往上加；新增必须先注册表化」。
     - 实测：`section-registry.tsx` 已有 **14 块**（含 `APIDUO:dynamic-nav` 那块，它只是静态渲染 `<NavAppsSection />` 普通数组项，**不是**可动态注册新 section 的运行时注册表）；`web/src/hooks/use-sidebar-data.ts` 也已 **13 块**。而 `CONVENTIONS.md` 提到的「apiduo-marks/marks.ts」实际路径为 **`web/src/features/apiduo-marks/marks.ts`**（**OWN 自有文件**，0 合并成本），其中 `APIDUO_SETTINGS_SECTIONS` 集合与 `marks.test.ts` / `call-sites.test.ts` 配套测试检查来源标记一致性。
     - 因此给出两个明确选项供拍板（不隐瞒冲突）：
       - **选项 A（一致性最好，接受 +1 块预算）**：按现有另外 7 个 apiduo 设置页的完全相同模式，在 `section-registry.tsx` 数组末尾加 1 个 `APIDUO:auth-passport:BEGIN/END` 块（外加顶部 import 块——注意 Go/TS import 必须在文件顶部，放在已有的某个 import 标记块**内部**加一行 import，这样 import 只增加 `added` 不增加 `blocks`；数组项单独 1 个块 → `blocks` 净增 1），同时在自有文件 `marks.ts` 的 `APIDUO_SETTINGS_SECTIONS` 和 `APIDUO_SETTINGS_SECTION_ICONS` 中补 `'auth-passport'`（`marks.ts` 是自有文件不计成本）。在 `.apiduo/merge-budget.txt` 注释说明「因项目设置页登记硬约束与 section-registry 现有超限历史冲突，按既有 apiduo 设置页惯例 +1 块」。
       - **选项 B（严格 0 上游块增量，不动 `section-registry.tsx`）**：做成自有独立路由页 `web/src/routes/_authenticated/auth-passport/index.tsx`（纯新增 OWN 文件 + `routeTree.gen.ts` 自动生成），侧边栏入口通过后台 `NavApps`（自定义侧边栏入口，已支持本站内绝对地址或应用链接，无需改已 13 块的 `use-sidebar-data.ts`）或直接在前端导航的自有扩展点挂入；同时在 `marks.ts` 或页面角标处保留 apiduo 来源标识。
  - **预算变化重算**：真正碰的上游文件仅 `model/main.go`（块内追加 4 行，`files` 不增因为 26 块说明它已在 489 个 files 里，`blocks` 不变，`added +4`，`deleted` 不增），外加视 `dynamic-nav` 机制而定的设置页挂接点（若 0 上游改动则连 `section-registry.tsx` 都不用碰）→ **预期 `files` +0、`blocks` +0、`added` +4、`deleted` +0**（实施后以实测 `go run ./tools/markercheck -cost` 为准更新预算；注意 `added` 也是只降不升，+4 需按规则在 `.apiduo/merge-budget.txt` 注释里写明理由——或者把迁移调用也放在上游块**已预留的列表元素位置**，不可免地至少 +2 行 `added`，但完全可以控制在 ≤5 行内）。

### P0-3  阿里云 PNVS 短信接口参数与能力多处写错（直接照做会发送失败或泄密）

- **初稿写的**：「支持 5 类场景模板、可用品牌签名；用 PNVS 托管核验时把 `flow_id` 与 `biz_id` 绑定核验即可；单价约 0.045–0.06 元/次核验」。
- **阿里云官方文档原文核查结果**（`SendSmsVerifyCode` 2026-11-13 更新版、`CheckSmsVerifyCode`）：
  1. **不支持自定义签名**：`SignName` 字段说明原文「**暂不支持使用自定义签名，请使用系统赠送的签名**」「系统赠送签名必须搭配系统赠送模板使用」（赠送签名示例名称为服务商名如「恒创联众」，**短信里显示的不是你的品牌名**，用户收到短信看到陌生公司签名可能不敢输码或投诉！这是 PNVS 免费免报备的最大体验代价，必须在方案里明确告知）。
  2. **默认 `ReturnVerifyCode=true` 会在 HTTP 响应里返回明文验证码**：`ReturnVerifyCode` 默认 `true`，返回 `Model.VerifyCode` 明文。**生产代码必须显式传 `ReturnVerifyCode: false`**，否则 API 响应日志/APM 链路会留下明文验证码！
  3. **`DuplicatePolicy` 默认 `1`（覆盖旧码）且「同场景」由 `SchemeName` 界定**：默认情况下 60s 内重发同一号码同一 `SchemeName` 的验证码，**旧验证码立即失效**（`DuplicatePolicy=1`）！如果多实例并发或攻击者拿受害者手机号在你的登录口刷发送，会把受害者刚收到准备输入的验证码刷失效（DoS 受害者登录）。**我们的 60s 分布式冷却桶（L2）必须在调用 PNVS 之前原子占位通过，且 `SchemeName` 固定一个值（不要按 scene 拆不同 SchemeName 绕过云侧间隔与覆盖语义）**；本地验码仍按我们的 `flow_token` 绑定具体那一次发送（记录 `BizId`/`OutId`），并用自有验证码核验或校验 `OutId` 一致性——注意：**`CheckSmsVerifyCode` 只校验「手机号 + 验证码 + SchemeName」三元组是否匹配当前云端有效码，它不校验 `flow_token` 也不强制 `OutId`**！
     - 这是一个关键安全细节：如果只用 `CheckSmsVerifyCode(phone, code, scheme)` 而不在本地绑定「本次发送的 `flow_token` + 失败次数计数」，攻击者可以给受害者发 100 次码（每次都调接口刷），然后拿**一个截获/社工来的最新验证码**去对**自己创建的 flow** 进行 `CheckSmsVerifyCode` 核验，只要号码对就能通过！
     - **正确做法**：每次调用 `SendSmsVerifyCode` 时在本地写一条 `auth_flows`（`Purpose="sms_verify"`, `TokenHash=HMAC(flow_token)`, `Payload` 记录 `phone_hmac`、发送时返回的 `Model.BizId` 或 `RequestId`、本地 `failed_attempts`、`scene`）。验证时**先用本地 `flow_token` 锁定行并检查 `failed_attempts < 5` 与 60s/5min 过期**，再调 `CheckSmsVerifyCode(PhoneNumber, VerifyCode, SchemeName)` 判断 `Model.VerifyResult == "PASS"`，**无论云端结果如何都在本地原子累加 `failed_attempts`（≥5 本地作废）**。同时传 `OutId = flow_token 的非敏感哈希前缀` 便于云端对账追踪。注意 `DuplicatePolicy=1` 下重发会使旧码失效，因此**前端每次点击「重新发送」必须替换本地保存的最新 `flow_token`**，服务端也应支持「旧 flow_token 核验时提示验证码已刷新」的明确错误码。
  4. **仅支持国内号码**：`CountryCode` 目前仅支持 `86`（国内号）。国际手机号直接走传统国际短信通道（P2 以后）或不开放国际号，首版限制 `+86` 是正确且必须的。
  5. **计费与单价**：官方原文「**仅收取短信发送费用（按运营商回执状态计费，短信提交成功但运营商回执失败时不计费），核验服务免费**」。单价需按 PNVS 控制台「短信认证」当前阶梯资费为准（不是按「核验次数」收费！初稿写「核验约 0.06 元/次」口径不准，应写「按发送回执成功计费」）。

### P0-4  阿里云验证码 2.0「Fail-Closed 超时拒绝」会制造拒绝服务漏洞；另有 `T002` 自动放行陷阱

- **初稿写的**：「阿里云验证码 2.0 服务超时/5xx 时 Fail-Closed 拒绝发送」「校验 `action`/`hostname`」「RAM 权限给 `VerifyIntelligentCaptcha`」。
- **官方文档核查结果**：
  1. **接口层面异常（HTTP 5xx/超时/DNS 失败）官方明确建议 Fail-Open（默认放行）**，原因正是防止验证码服务故障成为业务单点；但**初稿的 Fail-Closed 会带来反向风险：攻击者只要想办法打高网络丢包或触发 5xx（或并发打爆 1000 QPS），就能进入容灾态**。
  2. **更危险的是云端 `T002` 容灾放行码**：阿里云单租户验证码默认支持 **1000 QPS**，**超过阈值会进入 `VerifyResult=true, VerifyCode="T002"` 的自动通过容灾态**（此时实际上毫无防护能力）！如果不专门检查 `VerifyCode == "T002"`，代码看到 `VerifyResult=true` 就会放行——**黑产用脚本把 QPS 顶到 1000+ 就能批量绕过验证码刷短信**！同理 `T005` 是「控制台开启测试模式验证通过」（生产若忘关测试模式会全员放行）。
  3. **RAM 权限 Action 名写错**：`VerifyIntelligentCaptcha` 接口对应的 RAM 权限 Action 是 **`yundun-afs:VerifyCaptcha`**（不是 `yundun-afs:VerifyIntelligentCaptcha`）；且官方建议授权策略最小化为该 Action，而非直接绑 `AliyunYundunAFSFullAccess` 全权限策略。
  4. **参数与防重放机制**：`SceneId` 应由服务端按业务场景显式传入（校验 `VerifyCode != "F012"`，防前端篡改场景 ID 拿低风控场景 token 来过短信发送）；`CaptchaVerifyParam` **严禁修改**，且同一笔只能提交一次（重复提交报 `F008` / V3 下 `F018`）；V3 架构行为验证与业务验签间隔超 **90 秒**或未发起行为验证报 `F019`；前端初始化超 **20 分钟**无记录报 `F014`。**校验成功返回的 `CertifyId` 必须在本地 Redis `SET NX EX 600` 做二次去重**（双保险，防 V2/V3 差异或网络重试导致的重放）。
  5. **正确的容灾折中策略（既不是盲目 Fail-Closed 也不是盲目 Fail-Open）**：
     - 正常响应且 `VerifyResult == true`：仅当 `VerifyCode == "T001"`（真正校验通过）时算强验证通过；`VerifyCode == "T002"`（QPS 超阈值容灾自动放行）或 `"T005"`（测试模式）时，**降级进入「加强业务限流模式」**（单 IP 发码限额立即收紧至 1/4、必须二次滑块或要求图形验证码，不直接全量放行也不全站封死）。
     - 正常响应且 `VerifyResult == false`（`F001`/`F008`/`F018` 等）：一律拦截，记风控日志（且**不消耗本地短信发送冷却以外的任何配额**，返回 400 让人机验证重新弹）。
     - 网络异常 / HTTP 5xx（调用层异常）：执行 **1 次短超时（总预算 ≤1.5s）内重试**；仍失败时**绝不裸放行**，而是进入「降级防刷模式」——要求**额外的本地滑块/计算 PoW（工作量证明，如 3 秒 CPU 哈希挑战）或严格 IP+设备配额减半**后才允许发送，同时立即发企业微信告警通知运维。这样既能挡住「打挂验证码服务绕过验证」的攻击，又不会把正常用户彻底锁死在门外。

---

## 二、P1 级问题（架构内部隐藏耦合、上线后引发大面积客诉或功能失效）

### P1-1  中心 SSO 会话每次跳转新建 `user_sessions` 行，会撞上「24h 签发 100 次 / 活跃 50 条」硬上限，把正常用户锁死

- **初稿写的**：中心 SSO 免登成功时调 `service.CreateLoginSessionAtAuthVersion` 建一个 `login_method="sso_hub"` 的会话行，并把它作为 `__Host-apiduo_sso` 引用的 session。
- **复核反证**：
  - `service/auth_session.go` `createLoginSession`（第 75–88 行）每次调用都检查：`activeCount >= common.UserSessionActiveLimit`（默认 **50**，env `USER_SESSION_ACTIVE_LIMIT`）→ 返回 `ErrUserSessionLimit`；`issuanceCount >= common.UserSessionIssuanceLimit`（默认 **100 / 24h**，env `USER_SESSION_ISSUANCE_LIMIT`）→ 返回 `ErrUserSessionIssuanceLimit`。
  - 更糟的是 SSO 用户不会删这个 `sso_hub` session（它是给 SSO Cookie 引用的，不能标 consumed），用户在 10 个品牌站之间来回跳 50 次，或者一天在跨库站来回登录 100 次后，**整个账号连正常登录都会被拒绝**（返回 409 `AUTH_SESSION_LIMIT` 或 429 `AUTH_SESSION_ISSUANCE_LIMIT`）！
  - 另外 `DeleteExpiredUserSessions` / `DeleteOldRevokedUserSessions` 会清理过期行，但 `auth_flows` 存的是 `SessionId`（软引用），SSO Cookie 设 7 天而 `user_sessions.ExpiresAt` 是 `LoginSessionTTL`（30 天，`service/auth_token.go`）→ 30 天后 session 自然过期，与 7d TTL 对齐没问题，但**堆积的 active session 计数**才是炸弹。
- **修订后的正确设计**：**中心 SSO 会话状态不复用 `user_sessions` 表，单独建一张轻量自有表 `user_sso_sessions`**（与 `auth_flows` 解耦）：
  ```go
  type UserSSOSession struct {
      SID             string `gorm:"type:varchar(64);primaryKey"` // uuid
      UserId          int    `gorm:"not null;index:idx_sso_user_status"`
      TokenHash       string `gorm:"type:char(64);not null;uniqueIndex"` // HMAC(SessionSecret, cookieSecret)
      UserAuthVersion int64  `gorm:"not null"` // 创建时的 user.AuthVersion
      IP              string `gorm:"type:varchar(64)"`
      UserAgent       string `gorm:"type:varchar(512)"`
      CreatedAt       time.Time
      LastSeenAt      time.Time
      ExpiresAt       time.Time `gorm:"index"` // 7 天绝对过期（滚动空闲 2 天，Redis 记录节流更新）
      RevokedAt       *time.Time
  }
  ```
  - 优点：① 不污染 `user_sessions` 的活跃数/签发数配额，不挤爆用户正常设备登录；② `AuthVersion+1` 或 `RevokeAllUserSessions` 时只需批量把该用户 `user_sso_sessions` 标 `RevokedAt`（或校验 `UserAuthVersion == user.AuthVersion` 自动全部失效）；③ 校验时读表（可带 30s Redis 缓存 + deny tombstone）验证 `TokenHash`、`ExpiresAt`、`RevokedAt IS NULL`、`UserAuthVersion == user.AuthVersion`、`user.Status == enabled`，**完全不需要旋转 refresh secret，也不会撞 `RefreshHash` 重放检测**。这同时消除了初稿中「`auth_flows` 存 7 天 session 被 `DeleteExpiredAuthFlows` 清理」和「`user_sessions` 计数挤爆」两个隐患。
  - 注：`auth_flows` 的 `ExpiresAt` 虽不会被 `DeleteExpiredAuthFlows` 提前删掉（它只删 `expires_at < now-24h` 的行），但 SSO session 有效期若存 `auth_flows` 会挤占 `token_hash` 唯一索引空间且语义不符，独立表最干净（表极小，1 用户同时仅 1–3 个 SSO session，同浏览器重复登录直接复用/旋转已有 SSO session 而非新建）。

### P1-2  纯手机用户 Step-up 不改上游：改用「自有 SMS Step-up Grant」，不污染上游 `sms` method 名

- **初稿写的**：给 `security_verification.go` 加 2 个块让 `RequireVerificationMethod` 认可 `"sms"`。
- **复核结论**：因 `security_verification.go` 已有 4 块严禁再加，改用**完全在自有文件实现的二次验证票据（SMS Step-up Grant）**，且**只有自有敏感接口消费它**，与上游 `security_proof` 彻底分离：
  - 自有发短信接口 `POST /api/apiduo/auth/step-up/sms/send`：要求登录会话（拒绝 PAT），校验当前目标操作 scope 允许使用短信二次验证（白名单：`phone.bind`、`phone.rebind`、`wechat.bind`、`password.set_first`、`password.reset_by_sms`；**禁止用于关闭 2FA、删除 Passkey、查看渠道 Key**——这些是硬编码红线，**不受后台任何开关影响**），发送短信码并生成 `flow_token`。
  - 自有验码接口 `POST /api/apiduo/auth/step-up/sms/verify`：入参 `{flow_token, code, action, action_context}`。验证短信码正确后，返回一次性 **`stepup_grant`（60s–120s 有效）**——它对应 `auth_flows` 一行 `Purpose="sms_stepup_grant"`，Payload 绑定 `{user_id, session_id, user_auth_version, action, context_hash, verified_method: "sms"}`。
  - 自有敏感执行接口消费 `stepup_grant`：用 `ConsumeAuthFlowWithAction` 在**同一事务内**完成：校验 `user_id/session_id/user_auth_version/action/context_hash` 全匹配 + 执行业务变更（写 `user_auth_identities` 等）+ 标记 `consumed_at`。
  - **与上游改密码/开 2FA 流程衔接**：
    - 纯手机用户「首次设置密码」：走自有 `POST /api/apiduo/auth/password/set-initial`（消费 `action="password.set_first"` 的 `stepup_grant`），内部调 `model.ChangeUserPassword(identity, &model.User{Id: uid, Password: newPwd}, true)`（源码已确认：`firstPassword=true` 时 model 层校验 `current.Password == ""` 并在事务内自增 `AuthVersion` + 哈希密码，不检查 proof 类型！）→ 成功后调 `model.PublishUserAuthCache(uid)` + `service.AdvanceCurrentSessionToUserVersion(identity, "password_changed")` → 返回 `authRotationData(bundle)`（`access_token/token_type/access_expires_at/session`，与前端 `AuthTokenRotation` 结构完全匹配！注意 `bundle.RefreshToken` 在这里是空串所以**不要**调 `WriteRefreshCookie`——现有 Refresh Cookie 旋转由前端下次 refresh 自动完成；源码 `controller/user.go` 改密码成功分支也正是只返回 `authRotationData(bundle)` 而不重设 Refresh Cookie！）。
    - 已有密码的用户改密码：继续走上游 `PUT /api/user/self` + `password` / `2fa` proof，不改一行上游代码。
    - 若用户已开 2FA/Passkey，自有 step-up 发码接口直接拒绝发送（返回 `use_2fa_or_passkey`），强制其用 `service.VerifySecurityInput`（`2fa`/`passkey`）走上游标准 `proof_token` 提交自有接口（自有接口同时兼容接受上游 `proof_token` 或自有 `stepup_grant`，两种凭证校验互斥清晰）。

### P1-3  `AffCode` 只有 4 位且带唯一索引，用户上万后自动建号随机撞码失败；且手机号建号易漏邀请绑定与 `AuthVersion` 初始化

- **复核反证（源码 `model/user.go`）**：
  1. `User.AffCode` 声明 `gorm:"type:varchar(32);column:aff_code;uniqueIndex"`（**有唯一索引**），但 `Insert` / `InsertWithTx` 里写的是 `user.AffCode = common.GetRandomString(4)`，字符集 `lo.AlphanumericCharset`（62 个字符）→ 空间仅 `62^4 = 14,776,336`。
     - 按生日悖论精确计算：**有 5,000 个用户时，全表已发生至少一次碰撞的概率为 57.08%；有 10,000 个用户时为 96.61%**；到 50,000 用户时几乎必然有大量重码。一旦发生碰撞，`tx.Create(user)` 直接返回 `Error 1062: Duplicate entry ... for key 'aff_code'`（`UNIQUE constraint failed`），**用户注册接口直接报 500 失败，且没有任何重试**！黑产批量注册 1 万个手机号小号后，还会把正常用户的注册全部拖入撞码失败（低成本拒绝服务攻击）。
     - 自有建号函数**不能直接裸调 `InsertWithTx` 不处理撞码**！必须在自有事务外层做**有限次重试（如最多 5 次）**，检测到唯一键冲突（需区分是 `aff_code` 冲突还是 `username` / `phone` 冲突：重试前回查目标手机号 identity 是否已被别人抢先绑定——若是手机号冲突返回业务错，若手机号未被占且确认是 `aff_code`/`username` 冲突则换随机 `AffCode`/后缀重试）。更彻底的做法是：在自有 `tx.Create(user)` 前**自行给 `user.AffCode` 赋一个 8 位以上随机串并校验唯一性**，并在**事务内**执行 `tx.Create`（此时 `InsertWithTx` 会覆盖 `AffCode`，所以绕过 `InsertWithTx` 的覆盖行，或在自有函数里直接写 user 创建逻辑并复用 `model.FinishInsert(inviterId)` 完成后置初始化——`FinishInsert` 是导出方法，已核实存在！）。
  2. **调用 `InsertWithTx` 的隐藏副作用**：`InsertWithTx` 设置 `user.Quota = common.QuotaForNewUser`（所有注册方式共享全局赠送额度），但不自动写手机号 identity（需我们在同一事务写 `user_auth_identities`），也不自增/初始化 `AuthVersion` 缓存——建号后调 `user.FinishInsert(inviterId)`（它会初始化侧边栏配置、发新用户赠送日志、按 `QuotaForInvitee/QuotaForInviter` 发邀请奖励）后必须调 `model.PublishUserAuthCache(user.Id)`，确保 Redis 中 `AuthVersion` 与 DB 一致。
  3. **邀请返利（Token Plan 邀请奖励 `ApiduoInviteBinding`）是两套独立体系**：
     - 系统自带 `users.aff_code`（`InviterId`）与 Token Plan 专属邀请码（8 位码，`ApiduoInviteCode` + `ApiduoInviteBinding`，Cookie `inviteCookieName` 签名追踪）是**两套表**！
     - Token Plan 邀请绑定靠：前端调 `GET /api/user/coding-plan/invite/touch` 种签名 Cookie → 用户登录后调 `GET /api/user/coding-plan/invite/self`（内部用 `cookie.Code` 调 `model.BindInvite`）。**如果用户在跨站 OIDC 跳转链路上，种 Cookie 的站和最终登录回跳的站不是同一个域，`inviteCookieName`（host-only，`Path=/`）不会跟过去** → 跨站推广邀请关系丢失！
     - 修订：**同库品牌站之间**共享推广 Cookie 会丢怎么办？同根域品牌站若没设 `SESSION_COOKIE_DOMAIN` 就是 host-only，邀请 Cookie 也是 host-only → **跨品牌站跳转时把邀请码编码进 OAuth 的 `state` / `login_hint` 关联 flow payload**（Auth Hub 在 flow 创建时读取发起站传来的受信 `invite_code`（经 `model.InviteCandidate` 校验有效），存进 OIDC code payload 或同库 `auth_flows`，发起站消费登录时顺手调内部绑定逻辑完成 `BindInvite`），跨站跳转 100% 不丢邀请归因；且仍保留前端回跳后调 `invite/self` 的幂等兼容（`BindInvite` 本身幂等：`already_bound` 直接返回原邀请人）。

### P1-4  PAT 路由声明与测试兼容：用 `package middleware` 自有文件加锁写 `accessTokenRouteRules` 即可 0 改测试文件

- **复核发现**：
  - 初稿建议往 `router/access_token_scope_test.go` 的 `accessTokenExemptRoutes` 加豁免（实测会 +1 块、+N 行 `added`），完全没必要。
  - `middleware/auth.go` `enforceAccessTokenRoute` 逻辑顺序：`declared && rule.kind == accessTokenRuleSession` 排在 `case lookup.legacy: return true` **前面**！也就是说，只要把路由声明为 `accessTokenSessionRule`（在 `package middleware` 自有文件里直接写 `accessTokenRouteRules[key] = accessTokenSessionRule`），**连 legacy PAT 也会被拦下返回 403 `AUTH_SESSION_REQUIRED`**！这正好满足账号绑定/改密/换绑「绝不允许用 API Token 操作」的安全要求，比 `RequireVerificationMethod` 里的 `access_token` 分支检查更彻底。
  - 并发安全：项目已有先例 `middleware/apiduo_announcement_routes.go` 在 `init()` 里直接写 `accessTokenRouteRules`（`init()` 在程序启动单线程阶段执行，不存在 data race；`AccessTokenRouteRuleKeys()` 在运行期遍历 `accessTokenRouteRules` 也不加锁，但 map 启动后不再写入就安全）。所以**只在 `init()` 中写 `accessTokenRouteRules`（绝不在运行期动态写）**，配合 `accessTokenSessionRule`（需登录会话的接口）和 `accessTokenAnyRule`（匿名接口）即可通过 `TestAccessTokenRouteRulesCoverEveryDashboardRoute` 的全部断言（`panel[key]` 恰好声明 1 次、`declared` 全部已注册）。
  - **注意**：`TestAccessTokenRouteRulesCoverEveryDashboardRoute` 里 `newAccessTokenScopeTestEngine` 只调了 `SetApiRouter` 等，`router/apiduo_routes.go` 的 `registerApiduoRoutes(apiRouter)` 在 `SetApiRouter` 内被调用，因此所有挂在 `registerApiduoRoutes` 下的路由都会被测试枚举到——只要在 `package middleware` 自有文件的 `init()` 里**按完全相同的全路径字符串（包括 `:id` 参数名和 Gin 实际生成的 FullPath，如 `/api/apiduo/auth/...`）**登记，就严丝合缝通过，0 改测试文件。

### P1-5  跨库 `auth_flows` 的 `TokenHash` 用 `common.SessionSecret` 签名：不同实例 `SessionSecret` 不同就不能跨库查表

- **复核发现**：`model/auth_flow.go` `authFlowTokenHash` 计算的是 `HMAC-SHA256("auth-flow-v1:"+common.SessionSecret, token)`。
  - 同库站点在同一实例或同 `SessionSecret` 的实例集群内消费 `auth_flows` 没问题（同一组后端进程 `SessionSecret` 一致）。
  - 但如果把 `passport.tokenduo.cn` 解析到 core-4 而希望它写 `user_auth_identities` / `auth_flows` 到 core-4 库后，让 **ai-prod（香港 `apiduo.cn`）实例直连 core-4 MySQL 消费 `ticket`**，一旦两边 `SESSION_SECRET` 环境变量不同（大概率不同！），ai-prod 算出的 HMAC 与 core-4 写入的 `TokenHash` 永远不等，消费直接报 `ErrAuthFlowInvalid`！
  - 另外跨库 MySQL 直连会打破数据库网络边界（把香港实例直接暴露连接国内主库，且 12-29 刚发生过入侵泄露事件，跨公网数据库连接是高危面）。
  - **修订铁律**：**跨库站绝不直连 Passport 主库的 MySQL 去消费 `auth_flows`**，一律走 **标准 HTTPS OIDC `/token` + `/userinfo` 后端接口**（code 由中心库校验并消费，跨库传输的只是短时一次性 `code` 和加密传输的 TLS）。同库站点若部署多个副本（如 core-4 主备槽并行），必须确保所有连接同一主库的 apiduo 容器配置**相同的 `SESSION_SECRET`**（运维 checklist 加一项）。

### P1-6  微信 `state` 长度与字符集、302 回跳路径与品牌皮肤参数规则

- 微信 `state` 参数限制 **≤128 字节**（社区与公众号规范一致；建议只用 `[A-Za-z0-9_-]` 字符，长度 ≤64 字节）。我们的 `model.CreateAuthFlow` 生成的 token 是 32 字节随机数的 `base64.RawURLEncoding`（43 字节，字符集 `A-Za-z0-9-_`），**完全符合微信要求**，直接用返回的 `token` 作为微信 `state` 即可，不要拼 JSON/路径到 `state` 里（回跳 origin、`aff`、`redirect_path` 全部存服务端 `auth_flows.Payload`）。
- 微信授权 URL 拼接**参数顺序**建议严格按官方文档顺序：`appid`、`redirect_uri`、`response_type=code`、`scope=snsapi_login`、`state`、`lang=cn#wechat_redirect`（微信历史上对 `redirect_uri` 编码和链接参数校验较严，按顺序拼最稳；`redirect_uri` 必须 `url.QueryEscape`）。
- 跨站微信回调最终 302 回发起站时：**不能跳到前端 SPA 路由 `/oauth/...` 让它再发 AJAX**（那样 302 顶层导航后还要前端 JS 跑一轮，且在 coding 纯净路由白名单里 `/oauth/...` 之外的自有路由可能被守卫重定向）。最稳链路是：
  - 微信回调中心域 `GET /api/apiduo/auth/wechat/callback` → 后端校验 code、换 openid、写中心库 `auth_flows`（存 `user_id` 或 `pending_bind` 状态、发起站 origin、`wx_flow` Cookie 哈希、`redirect_to` 白名单路径）→ **302 直接跳到发起站后端 API 路径** `https://<发起站 Host>/api/apiduo/auth/wechat/exchange?ticket=<token>`。
  - 发起站后端 `GET .../wechat/exchange` 在**后端响应里直接写本站 `Refresh Cookie` 和 `Session Hint Cookie`**（或在需绑手机/需 2FA 时不写 Cookie，302 带一次性 `flow_token` 跳到本站 `/sign-in` 前端继续走完绑定/二验）→ 若登录成功，302 到本站白名单相对路径（默认 `/console` 或 flow 里存的 `return_to` 经 `sanitizeAuthRedirect` 等价逻辑过滤只允许 `/` 开头的站内路径）。
  - **注意**：`setupLogin` 在需要 2FA 二验时返回的是 **HTTP 200 JSON `{success:true, data: <challenge>}`**，它不会自动写 Cookie（源码已核实）！因此在后端 `exchange` handler 里如果想直接给浏览器 302 免登进 `/console`，**不能直接无脑调 `setupLogin` 后 302**——`setupLogin` 可能只写了 JSON challenge！
  - **正确处理（既复用 `setupLogin` 二验语义又不破坏跳转）**：
    - 在 `exchange` 里先调 `service.StartLoginVerification(user, "wechat_open", nil)`（与 `setupLogin` 第一步完全相同的导出函数）：
      - 若返回 `challenge != nil`（用户开了 2FA/Passkey 需要二验）→ 302 跳本站 `/sign-in?verification_flow=<flow_token>`（前端 `ApiduoSignIn` 识别该参数直接进入二验输入界面，**不泄露完整 challenge 在 URL** 或只传 `flow_token`），二验完成后走现有 `completeVerifiedLoginResponse` 或前端登录态流程进入控制台。
      - 若返回 `challenge == nil`（无需二验）→ 调 `service.CreateLoginSessionAtAuthVersion(user.Id, user.AuthVersion, "wechat_open", ip, ua)` 签发会话 → 手动写 `service.WriteRefreshCookie`、更新 `LastLoginAt`、记审计（直接复用 `writeLoginResponse` 的 Cookie/审计部分，但不要用它返回 JSON 200——302 响应直接 `c.Redirect(302, returnTo)`，Cookie 会随 302 响应一起 `Set-Cookie` 写给浏览器，下次访问 `/console` 时已带 Cookie！这是标准登录跳转做法）。
    - 若坚持用 POST 消费（前端 `POST` 到 `exchange` 接口），那就可以**直接调 `setupLogin(user, nil, c)` 100% 原样返回**，前端拿到响应后统一走 `handleLoginResult`（它原生支持「需要 2FA challenge」与「直接登录成功」两种返回结构！）。
    - **结论（最简洁、零重复实现）**：微信中心回调先 302 到发起站前端一个轻量中转路由（例如挂在 coding 白名单允许的路径 `/sign-in` 上，带一次性查询参数 `?wx_ticket=...`，**注意 coding 壳路由白名单允许 `/sign-in`**），该页面挂载时自动发起**同域 `POST /api/apiduo/auth/wechat/complete`（body `{ticket}`）**，handler 里校验 `wx_flow` Cookie 后**直接调 `setupLogin(user, nil, c)`**！这样 100% 复用上游 `setupLogin` 的 2FA/会话/Cookie/审计全套逻辑，前端 100% 复用 `handleLoginResult`（成功存 access_token、遇 challenge 展示二验 UI），**没有任何手写会话 Cookie 或二验跳转的重复代码**。把这一点作为最终定稿写进总纲！

---

## 三、P2 级完善项（体验、合规与文档自洽）

1. **ASVS 5.0.0 条款编号引用复核**：初稿在 §10 表里部分条款号写成了通配（如 `v5.0.0-6.2.1 ~ 6.2.x`、`v5.0.0-3.x`），不符合 `AGENTS.md`「Record the OWASP references (including the ASVS version and requirement IDs when used)」要求的精确引用。应从官方 CSV（已下载 `/tmp/asvs5.csv`）把对应的真实 ID 精确填入（如密码哈希、反自动化、凭据防爆破、会话 Cookie 属性、CSRF 防护、OAuth 客户端的具体 req_id）。下面我在修订总纲时一并核实填入。
2. **OIDC `PKCE` 与无 PKCE 客户端的处理**：初稿给 `require_pkce=false` 留了后门兼容 `GenericOAuthProvider`。RFC 9700 §2.1.1 明确机密客户端「SHOULD use PKCE」且公开客户端「MUST use PKCE」，允许无 PKCE 确实降低了抗 code 注入强度。
   - **修订**：Auth Hub OP **默认强制所有客户端使用 `code_challenge_method=S256`**（严格 RFC 9700）。跨库 apiduo 站（如 ai-prod 的 `apiduo.cn`）既然本来就要求「首次 SSO 按已验证手机号显式认领本地旧账号」这一上游 `GenericOAuthProvider` 不具备的能力，**客户端接入干脆走我们的自有 OIDC 客户端适配（约 1 个 Go 文件 + 1 个前端回调页，或跨库站把上游自定义 OAuth 的 callback 指向自有包装端点）**，原生支持 PKCE S256、`nonce` 与 `phone` claim 精确处理，**彻底不开 `require_pkce=false` 后门**。Studio BFF 使用标准 OIDC 库天然带 S256。这样 OP 代码里只有一套 PKCE 必检逻辑，简单且安全。
3. **跨库 `sub` 取值一致性**：初稿定 `sub = strconv.Itoa(Passport主库 user.Id)` 简单可用（第一方客户端机密后端交换，非公网公开）。补充：跨库客户端在本地落 `user_oauth_bindings` 时，`ProviderId` 是该跨库站后台建的自定义 OAuth provider 的自增 `Id`——如果跨库站用我们自己的 OIDC 客户端适配器，也可直接写一个保留 ProviderId 配置进 `user_oauth_bindings` 表（`ux_provider_userid(provider_id, provider_user_id)` 唯一索引直接生效，解绑管理列表 `GetUserOAuthBindingsByUserId` 也能直接查到！但上游解绑接口 `UnbindCustomOAuth` 会调 `service.UnbindAccountOAuth` → `UnbindUserOAuthForSession` 检查 `AccountLoginMethods.CustomProviderIDs`——我们解绑自己新身份体系时不调上游解绑接口，只用自有解绑接口并自行做 `AuthVersion` 轮换和手机号计数，就完全自洽）。
4. **PNVS 赠送签名用户信任提示**：因 PNVS 起步只能发「系统赠送签名」（如 `【恒创联众】` 等第三方服务商名），与 `tokenduo.cn` 品牌不一致，**首版上线手机号登录前应在管理后台如实配置提示，并在 P2 尽快并行申请阿里云传统短信服务的企业自定义签名报备（主体与备案主体一致，周期 5–10 个工作日）作为品牌通道切换过去**，PNVS 转为兜底通道。这是比「一味吹 PNVS 完美」更负责任的工程判断。
5. **`site_branding` / 页脚 `-2` 的来源核查**：上线 BrandRegistry 前，需要在 core-4 执行 `grep -rn "sub_filter" /www/server/panel/vhost/nginx/` 与检查容器内二进制，查清 `footer_html` 里 `-2` 是从哪来的，避免代码上线后新旧页脚逻辑叠加出现「页脚显示两个备案号」。

下面我立即验证 `dynamic-nav` 挂接机制（决定设置页能否 0 上游块登记）和从 ASVS CSV 提取精确条款 ID，然后一次性完成总纲修订。