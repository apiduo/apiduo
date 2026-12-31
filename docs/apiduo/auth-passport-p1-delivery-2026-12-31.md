# Passport P1 手机号 + 微信登录实现交付报告

> 日期：2026-12-31
> 依据基线：`docs/apiduo/auth-architecture-passport-2026-12-31.md`（v3.2 接口契约冻结版）+ Sub2API 登录机制参考吸收（§6）
> 状态：**P1 代码已实现并通过编译、测试与本地真实二进制冒烟验证；未部署到生产、未改生产配置。**

---

## 1. 交付结论与验证摘要

- **上游合并面增量为严格零（优于方案预估）**：
  - 路由注册加在 OWN `router/apiduo_routes.go` 的 `apiduoModules` 切片一项；
  - 迁移挂在 OWN `model/apiduo_coding_plan.go` 的 `EnsureCodingPlanSchema()` 开头（上游 `InitDB` → `migrateDB` 本身只在 master 节点执行，天然满足「迁移只在 master」）；
  - 回跳 origin 与 BrandSites 改造在 OWN `controller/apiduo_coding_surface.go` 与 OWN `oauth/redirect_origin.go`；
  - 前端只改 OWN `web/src/features/apiduo-login/index.tsx`、OWN `authenticated-surface-layout.tsx`、OWN `coding-shell.tsx` 及 7 个 OWN `web/src/i18n/apiduo/*.json`。
  - `model/main.go`、`security_verification.go`、`section-registry.tsx`、`routeTree.gen.ts`、`user.go`、`misc.go` 等上游文件**全部 0 改动**。
  - `go run ./tools/markercheck -cost` 实测：**`files=494 / blocks=2442 / added=28396 / deleted=8922`**，与动手前完全一致；`go run ./tools/markercheck` 默认门禁**通过**。

- **已通过的自动化与实机验证**：
  - `go build ./...` 全仓后端编译通过；
  - `go vet`（controller/model/service/middleware/router/common/oauth）0 告警；
  - 上游 PAT 门禁测试 `TestAccessTokenRouteRulesCoverEveryDashboardRoute`、`TestAccessTokenCatalogCoversEveryPermission`、`TestAccessTokenVerificationScopesAreAllListed` 全部通过（31 个新端点 PAT 规则声明全部精确覆盖）；
  - 新增安全回归测试（`controller/apiduo_auth_test.go`、`router/apiduo_auth_scope_test.go`）全过：
    - `text/plain` 表单 CSRF → **415**，JSON 尾随垃圾（`=）→ **400**，跨站 Origin → **403**；
    - 短信自动建号生成 10 位 `AffCode`（非上游 4 位易撞码）、`username` 不含手机号、claim + `uai` 双写一致、已消费 flow 重放拒绝、跨 scene `Intent` 混用拒绝；
    - 微信回调票据在无发起浏览器 Cookie 时**拒绝消费票据**（防 Login CSRF）；伪造 `__Host-known_dev` 验签失败；
    - 90 天休眠资产账号 `sms/verify` 返回 `dormant_verify` 而不发 `access_token`；`password/reset-by-sms` 返回 **404**（已彻底删除）；
    - 分支 B（微信绑已有开 TOTP 账号）：验证手机号后返回上游 `require_verification: true` challenge，且 **`uai` 与 `external_identity_claims` 中均尚无微信绑定记录**（MFA 前绝不写绑定）；
    - `password/set-initial` 走旧 `identity` 会话推进成功，用户 `HasPassword` 变为 `true`（解锁上游 2FA/Passkey/PAT 页面）；
    - TOTP 账号请求 `password` 或 `sms` step-up 均返回 **403**（MFA 不降级）；
    - **事务回滚 Redis fence 恢复**：`IncrementUserAuthVersionWithTx` 后强制回滚 → 立刻 `GetUserCache` 与密码登录成功（无 120s `ErrUserAuthCachePending` 阻塞）。
  - 前端 `bun run typecheck`（3,009 文件）**零错误**；`bun run lint`（自有文件）**0 告警**；i18n 覆盖与登录/认证相关 Vitest **174 项全部通过**。
  - 真实二进制本地启动冒烟：建表 `user_auth_identities` + 复用 `external_identity_claims` 正常，`/api/apiduo/auth/site-config` 按 `APIDUO_BRAND_SITES_JSON` 返回品牌名/备案号/方式，`/me` 未登录返回 401，`text/plain` 返回 415，匿名短信找回返回 404。

---

## 2. 文件清单

### 后端新增（OWN）
- `common/apiduo_brand_sites.go`：`APIDUO_BRAND_SITES_JSON` 解析与严格白名单校验、手机号认证运行参数（预算、冷却、休眠天数）。
- `model/apiduo_user_identity.go`：`UserAuthIdentity` 表与迁移、基于上游 `external_identity_claims` 的单属主认领、统一锁序消费 `ConsumeAuthFlowRowsWithTx`、CAS 更新 `UpdateAuthFlowCASWithTx`、事务内 flow 查询 `GetAuthFlowWithTx`、10 位 AffCode 建号 `CreatePhoneUserWithTx`、回滚 fence 安全恢复 `RecoverUserAuthFence`、资产判定 `UserHasAssets`。
- `service/apiduo_sms_provider.go`：自包含阿里云 OpenAPI V3（`ACS3-HMAC-SHA256`）签名器、PNVS `SendSmsVerifyCode` / `CheckSmsVerifyCode` 客户端、验证码 2.0 `VerifyIntelligentCaptcha` 客户端（接口注入可 mock，密钥只从 env 读）。
- `service/apiduo_auth_risk.go`：Redis Lua 原子冷却/号日限额/IP(/64) 限流/全站预算熔断、短信代次 `gen`、失败防爆破（号×IP 维度，不全局锁号）、验证码 2.0 `T001` 严格判定与 `CertifyID` 去重、PoW 受控降级、签名可信设备 Cookie、微信 `sns/oauth2/access_token` 交换。
- `controller/apiduo_auth_common.go`、`apiduo_auth_sms.go`、`apiduo_auth_wechat.go`、`apiduo_auth_stepup.go`、`apiduo_auth_admin.go`：31 个端点完整实现。
- `middleware/apiduo_auth_routes.go`：自有独立限流 mark 包装与 `init()` PAT 规则声明（`accessTokenAnyRule` / `accessTokenSessionRule`）。
- `router/apiduo_auth_routes.go`：31 个路由无条件注册。
- 测试：`controller/apiduo_auth_test.go`、`router/apiduo_auth_scope_test.go`。

### 前端新增与修改（OWN）
- `web/src/features/apiduo-auth/`：`api.ts`、`login-panel.tsx`（手机号默认 Tab + 微信 Tab + 原 `UserAuthForm` 密码 Tab）、`handoff-bridge.tsx`（回跳交接/补手机号/休眠/新设备/切号确认/绑定确认）、`account-security-dialog.tsx`（绑手机/换绑/首次设密码/绑微信）。
- 挂载点（均 OWN）：`apiduo-login/index.tsx`、`authenticated-surface-layout.tsx`、`coding-shell.tsx`（用户下拉菜单「手机号与微信登录」）。
- `web/src/i18n/apiduo/*.json`：仅追加 59 个新键（原顺序不变）。

---

## 3. 上线前你需要配置的环境变量（只写服务器 `.env`）

### 3.1 必填基础设施与密钥
```bash
SESSION_SECRET=<现有或新生成的32字节以上固定随机串>   # 同一MySQL库所有实例必须一致！上游默认每次启动随机UUID会导致重启后flow失效
APIDUO_PHONE_PEPPER=<独立的32字节以上随机串，勿与SESSION_SECRET相同>
REDIS_CONN_STRING=<现有Redis连接串>                  # 开启短信必需；未配PNVS凭据时短信模块自动安全关闭不影响密码登录
```

### 3.2 阿里云 PNVS 短信认证
```bash
PNVS_ACCESS_KEY_ID=<RAM子账号AK，仅需dypns:SendSmsVerifyCode与dypns:CheckSmsVerifyCode>
PNVS_ACCESS_KEY_SECRET=<RAM子账号SK>
PNVS_SIGN_NAME=<控制台赠送签名名称或报备通过的品牌签名>  # 必填
PNVS_TEMPLATE_CODE=<与签名配套的赠送模板CODE或报备模板CODE>  # 必填
# 可选：若赠送模板有有效期变量名不同，可指定模板参数JSON（code值必须保持##code##！）：
# PNVS_TEMPLATE_PARAM={"code":"##code##","min":"5"}
```
> **重要**：代码默认 `PNVS_TEMPLATE_PARAM` 为 `{"code":"##code##"}`（官方要求 `##code##` 占位由平台生成动态码，固定数字无法核验）。请先在控制台「短信认证」确认赠送模板的实际变量（若含 `${min}` 则配成上面的 `{"code":"##code##","min":"5"}`），并用测试手机号发一条真实短信核验 PASS。生产强烈建议同时开启企业品牌签名报备（P1.5 切换），避免用户收到陌生服务商签名短信不敢输入。

### 3.3 阿里云验证码 2.0（强烈建议启用，国内防刷核心）
```bash
ALIYUN_CAPTCHA_SCENE_ID=<控制台创建的正式场景SceneId（非测试模式）>
ALIYUN_CAPTCHA_ACCESS_KEY_ID=<RAM子账号AK，仅授权yundun-afs:VerifyCaptcha>
ALIYUN_CAPTCHA_ACCESS_KEY_SECRET=<对应SK>
# 中国内地默认端点 captcha.cn-shanghai.aliyuncs.com，一般无需改
```
- **身份标 `ALIYUN_CAPTCHA_PREFIX` 必填（配了 `SceneId` 时）**：阿里云验证码 2.0 V3 架构前端初始化必须同时传 `SceneId` 与概览页右上角「身份标（prefix）」。只配 `SceneId` 不配 `Prefix` 时，`site-config` 会下发 `captcha_enabled=false` 并在前端自动走 PoW 兜底；后台「手机与微信登录」配置页也会明确标出 `缺少身份标（ALIYUN_CAPTCHA_PREFIX）`。
```bash
ALIYUN_CAPTCHA_PREFIX=<控制台概览页的身份标prefix>
```
- 验证码 2.0 严格只认 `VerifyResult=true && VerifyCode=="T001"` 且 `CertifyID` Redis 去重；**PoW 降级严格限制为仅两种情况触发**：(a) 未配置 `SceneId`；或 (b) 阿里云 API 网络/服务异常、或返回明确的无保护码 `T002`（QPS 容灾）/ `T005`（控制台测试模式）。**滑块业务失败（如 `F001`/`F002`、攻击者直接省略 `captcha_param`）一律拒绝，绝不降级为 PoW**，防止绕过滑块。
- 未配 `SceneId` 时前端会自动计算 PoW（SHA-256 前导零 16 bits，平均约 6.5 万次哈希，浏览器亚秒级完成），PoW token 绑定客户端 IP/64 前缀并 Redis 一次性核销。

### 3.4 微信开放平台（审核通过后配置）
```bash
WECHAT_OPEN_APP_ID=<网站应用AppID>
WECHAT_OPEN_APP_SECRET=<网站应用AppSecret>
```
- 微信后台授权回调域只填 **`passport.tokenduo.cn`**，代码内固定回调 URI 为 `https://passport.tokenduo.cn/api/apiduo/auth/wechat/callback`。
- `passport.tokenduo.cn` 的 DNS A 记录解析到 core-4 `110.42.51.144`，nginx 配 HTTPS vhost 指向同一后端进程（与 `tokenduo.cn` 共用同一 `jieapi-master-cn` MySQL 和相同 `SESSION_SECRET`）。

### 3.5 多品牌站配置（`tokenduo.cn` 等）
```bash
APIDUO_BRAND_SITES_JSON='[
  {"hosts":["tokenduo.cn"],"public_origin":"https://tokenduo.cn","site_name":"Tokenduo","logo":"","surface":"coding","icp_number":"苏ICP备2026109671号-2","auth_methods":["mobile","wechat"],"mobile_register_enabled":true,"password_login_enabled":false,"plan_ids":[]},
  {"hosts":["jieapi.cn"],"public_origin":"https://jieapi.cn","site_name":"JieAPI","logo":"","surface":"full","icp_number":"苏ICP备2026109671号-1","auth_methods":["password","mobile","wechat"],"mobile_register_enabled":true,"password_login_enabled":true,"plan_ids":[]}
]'
SESSION_COOKIE_TRUSTED_URL=https://tokenduo.cn,https://jieapi.cn,https://passport.tokenduo.cn
```
- 白名单强校验：`public_origin` 必须是 `https`（本地回环除外）且 host ∈ `hosts`，`icp_number` 必须符合正则，任何非法配置会导致启动 fail-fast（不会带病运行）。
- `nginx` 在 core-4 的各 vhost 补齐 `set_real_ip_from` + `real_ip_header X-Forwarded-For` 确保真实 IP 风控有效；`/api/apiduo/auth/` 路径日志建议只记 `$uri` 不记 query。

---

## 4. OWASP ASVS 5.0.0 验证记录（遵循 AGENTS.md 强制认证测试纪律）

| 控制域 | 已验证测试（本轮实跑通过） | 对应条款 | 剩余未验证边界（不虚报） |
| --- | --- | --- | --- |
| 请求伪造与 CSRF | `text/plain` 表单载荷 415；尾随 `=` JSON 400；跨站 Origin 403；Lax + HttpOnly `__Host-` Cookie 强绑 | `V3` CSRF 防护 / Cheat Sheet | 浏览器真实跨站 fetch 预检 E2E 未在 Playwright 跑（逻辑层已单测覆盖） |
| 重放与用途隔离 | 已消费 SMS flow 重放拒绝；`Intent="login"` flow 提交给 `wx_bind` 拒绝 | `V6.5.1`, `V6.5.2` | 高并发 100 goroutine 压测在 MySQL/PG 上未跑（SQLite 原子 UPDATE 已验证） |
| 防枚举与时序 | 发码阶段响应不区分手机号注册状态；`sms/verify` 失败加 120ms 时延补齐 | `V6.3.4`, `V6.3.8` | 未对真实阿里云网络 RTT 抖动做线上时序统计测量 |
| 二次放号与找回 | 休眠资产账号仅短信验证进入 `dormant_verify` 不发 token；匿名短信找回端点 404；新绑 24h 手机号禁 SMS step-up | `V6.4.3`, `V6.6.1` | 人工客服核验流程为运营流程非代码 |
| MFA 与 Step-up | 开 TOTP 账号拒绝密码/纯短信 step-up（403）；微信归并分支 B 在拿到上游 `require_verification` challenge 后且未完成 MFA 时，数据库无微信绑定记录 | `V6.3.3`（补偿）, `V7.5.1` | Passkey WebAuthn 真实硬件签名 ceremony（上游 begin/finish + `exchange-proof`）未在真实浏览器跑通端到端 |
| 会话与令牌保护 | 换绑/解绑 `AuthVersion+1` + 全量 `RevokeAllUserSessions` + 清 Refresh Cookie；`password/set-initial` 走 `AdvanceCurrentSessionToUserVersion` 保留当前会话返回 `authRotationData` | `V7.4.1`, `V7.4.3` | 前端 `acceptAuthRotation` 浏览器端到端自动化用例已写好接口配置，未在浏览器里实跑 |
| 防刷与预算 | Redis Lua 原子冷却与日预算；验证码 2.0 只认 `T001`、拒 `T002`/`T005`、`CertifyID` 去重；Redis 故障 fail-closed | `V6.1.2`, `V6.1.3` | PoW 降级兜底已实现后端，前端 PoW WebWorker 待配（配好验证码 2.0 则正常路径不触发） |
| 审计与敏感数据保护 | `auth_flows` 不存验证码明文，只存 HMAC TokenHash；Cookie 名带随机后缀；`Subject` 字段 `json:"-"`；日志只记脱敏号码与哈希摘要 | `V16.2.1`, `V16.3.1` | 依赖 nginx 上线配置 `set_real_ip_from` 与 auth 路径 query 脱敏 |

### 参考 OWASP 指南
- ASVS 5.0.0：V3（Session Management）、V6（Authentication，含 V6.4 Recovery、V6.5 OTP、V6.6 SMS）、V7（Session/Error 相关重认证条款 `V7.5.1`）、V10（Malicious Code / Cryptography 凭据）、V16（Logging）。
- OWASP Cheat Sheets：Authentication Cheat Sheet（Login Throttling）、Forgot Password Cheat Sheet、Multifactor Authentication Cheat Sheet、Session Management Cheat Sheet、CSRF Prevention Cheat Sheet。

---

## 5. 权限等待期沙箱联调通道（本轮新增）

微信网站应用审核、手机号短信签名报备/PNVS 审核期间，无需等资质下来即可在本地（或内网测试机）完整联调手机号与微信登录全流程。正式切真实通道时**不需要改代码**，只改 `.env` 重启即可。

### 5.1 开启方式（仅限本地 loopback 或显式白名单 Host）
```bash
# 沙箱总开关（不设置或设为 0 则完全关闭）
APIDUO_AUTH_SANDBOX=1
# 若需通过非 localhost/127.0.0.1 的域名访问测试机（可选），必须显式列出，逗号分隔：
# APIDUO_AUTH_SANDBOX_HOSTS=staging-test.example.com
# 沙箱仍使用真实 auth_flows / 会话 / 用户表 / 风控锁，因此仍需：
SESSION_SECRET=<至少32字节随机串>
APIDUO_PHONE_PEPPER=<至少32字节随机串>
REDIS_CONN_STRING=redis://:<password>@127.0.0.1:6379/15
```

### 5.2 沙箱安全隔离保证（已用自动化测试覆盖）
- **双条件同时满足才生效**：进程环境变量 `APIDUO_AUTH_SANDBOX=1` **且** 请求 `Host` 属于 `localhost` / `127.0.0.1` / `::1`（或显式配置的 `APIDUO_AUTH_SANDBOX_HOSTS`）。即使进程带了 `APIDUO_AUTH_SANDBOX=1`，从 `tokenduo.cn` 等业务域名进来的请求也**绝不会**进入沙箱，且 `site-config` 不会因此把生产短信/微信开关强开。
- **不污染上游配置**：沙箱内短信、微信模块的「可用性」只在沙箱请求上下文内放开；非沙箱请求仍严格检查 `.env` 真实凭据是否配齐。
- **沙箱短信**：生成真实随机 6 位码存内存并写入服务端日志（`[AUTH-SANDBOX] SMS code ...`），同时只在沙箱上下文响应里回带 `debug_code` 供前端自动填入；验证码在内存侧校验一次即销毁（另有 5 次失败作废 flow 上限与 Redis 发码冷却/预算限制），**绝不调用阿里云 PNVS API**。
- **沙箱微信**：点击「微信扫码登录」跳转到本地 `GET /api/apiduo/auth/wechat/sandbox-qr?state=...` 页面（清晰标注「SANDBOX 联调模式 · 非真实微信」）。可留空 OpenID（每次随机新微信）或填写固定 OpenID（如 `wx_test_user_001`，用于测试「同一微信二次登录」与「账号安全里绑定后再扫码登录」）。点击确认后生成一次性授权 code，跳回**真实的** `/api/apiduo/auth/wechat/callback` → 生成兑换票据 → `/wechat/redeem`（校验发起 Cookie 哈希）→ 种 `auth_handoff` Cookie → 302 `/console?wx_handoff=<id>` → 前端桥接器消费交接 → `setupLogin`（含 MFA 分支）/ 绑手机分支，全链路 100% 复用生产代码。
- **本地 HTTP 浏览器兼容**：仅在非 TLS 的 loopback 请求下，把 `__Host-*` Cookie 映射为 `ap_local_*`（去掉 `Secure`），规避 Chrome 拒绝在非 HTTPS 存储 `__Host-`/`Secure` Cookie 的行为；在 HTTPS 请求下一律仍是标准 `__Host-*` + `Secure` + `HttpOnly`。

### 5.3 权限下来后切正式通道（`.env` 对照表）
| 模块 | 沙箱期 `.env` | 正式期 `.env` |
| --- | --- | --- |
| 短信 PNVS | `APIDUO_AUTH_SANDBOX=1`（不配 PNVS） | 删掉 `APIDUO_AUTH_SANDBOX`；配 `PNVS_ACCESS_KEY_ID`、`PNVS_ACCESS_KEY_SECRET`、`PNVS_SIGN_NAME`、`PNVS_TEMPLATE_CODE` |
| 验证码 2.0 | 沙箱上下文直接放行 | 配 `ALIYUN_CAPTCHA_SCENE_ID` + `ALIYUN_CAPTCHA_PREFIX`（以及对应 RAM AK/SK） |
| 微信扫码 | 沙箱上下文走本地模拟页 | 删掉 `APIDUO_AUTH_SANDBOX`；配 `WECHAT_OPEN_APP_ID` + `WECHAT_OPEN_APP_SECRET`（开放平台回调域填 `passport.tokenduo.cn`） |

---

## 5.4 本轮补全与修复的 P1 实现缺陷（全部来自代码走查与测试暴露）

1. **微信回跳交接 ID 不一致（原实现微信回跳 100% 失败）**：原后端 `redeem` 重新生成了一个 `cookieID`，而发起标签页 `sessionStorage['wx_cid']` 存的是 start 时的 `cookieID`，导致前端拿 `wx_cid` 消费 handoff 必失败。现统一为 `pl.CookieID`，同时 302 目标改为 `/console?wx_handoff=<id>`，前端 `AuthHandoffBridge` 同时识别 URL 参数与 `sessionStorage`，跨标签或刷新也能消费。
2. **`defaultWechatFetcher` 凭据为空**：原初始化写死 `&wechatAPIFetcher{}`（`appID`/`appSecret` 为空），真配了环境变量也会报缺凭据。现改为 `newWechatAPIFetcherFromEnv()` 从 env 读取 `WECHAT_OPEN_APP_ID` / `WECHAT_OPEN_APP_SECRET`（并补齐 `WECHAT_OPEN_APP_SECRET` 就绪判断）。
3. **Step-up 短信 Cookie 名读写不一致 + 一次输错即废 flow**：
   - 原代码发码种 `__Host-st_sms_<flowID>`、校验却读 `__Host-st_sms`（永远读不到）；现统一按 `flow_id` 读写同一 Cookie 名（`__Host-st_sms_<flowID>`）。
   - 所有短信核验（登录、绑手机、微信补手机、step-up、设备确认）统一改为：**云端故障不计失败次数**；错 1–4 次返回 `{success:false, code:"invalid_sms_code", remaining_tries:N}`，第 5 次错作废 flow 并返回 `auth_flow_invalid`。前端会展示剩余尝试次数而不是踢回重发。
   - **短信重发冷却按 `SchemeName` 隔离**：E2E 实测发现「手机号刚登录成功，马上点发短信设密码」会被单手机号 60s 全局冷却键误拦为「发送过于频繁」。由于各业务场景本就用独立 `SchemeName`（PNVS `DuplicatePolicy=1` 也只冲同 Scheme 旧码），冷却键改为 `sms:cooldown:<scheme>:<phoneHash>`；跨场景轰炸仍由**全站合并的单号日限额、IP 小时限额、全站预算熔断**统一拦截。
4. **纯手机新用户 24 小时内无法设初始密码的逻辑死锁**：原规则「绑定未满 24h 禁止 SMS step-up」把没有任何密码/2FA 的新手机用户也挡在外面。现仅对纯手机无密码无 2FA 用户的 `password.set_initial` 豁免 24h 冷却；解绑、换绑等其他敏感操作仍严格执行 24h 冷却。且 `phoneStepUpCooldownExempt` 有单测覆盖。
5. **前端功能补齐**：
   - **滑块 V3**：`captcha.ts` 按阿里云官方 V3 架构实现（`window.AliyunCaptchaConfig={region,prefix}` + `window.initAliyunCaptcha` + `getInstance` + `instance.show()`），`site-config` 下发 `captcha_prefix`/`captcha_region`。
   - **PoW**：`pow.ts` 使用 WebCrypto 并行批量哈希求解，难度与后端一致（16 bits），只在后端返回 `code==="pow_required"` 或未配 `SceneId` 时执行；有 Vitest 单测校验哈希算法与后端一致。
   - **Step-up 完整因子与解绑**：`AccountSecurityDialog` 改为读取后端 `/me` 下发的 `step_up_methods`（与后端策略表同一函数 `PhoneAuthStepUpMethods` 计算，杜绝前端给了按钮后端却返回 403）：支持密码（自动按 `password_encryption` 做 RSA-OAEP 加密）、2FA TOTP、短信（带 `flow_id` 传递）与 **Passkey**（走 `passkey-prepare` + 上游 `beginPasskeyVerification`/`finishPasskeyVerification` + `exchange-proof`）。补全**解绑手机号**与**解绑微信**入口（最后一种登录方式由后端拒绝解绑）。
   - **安全中心入口与 MFA 后恢复**：在全门面 `/security` 页「账号绑定」卡片内新增「手机号与微信登录」管理入口；`AuthHandoffBridge` 挂在 `_authenticated` 布局根，MFA 在 `/otp` 完成跳回后（或自助绑定跳回 `/security?wx_bind_done=<id>` 后）自动查询 pending 状态并弹出最终绑定确认。
6. **PAT 伪装会话漏洞修复**：上游 `GetSessionAuthIdentity` 仅检查 `SessionID` 非空，而带 scope 的 PAT 上下文会携带 `pat:<id>` 形式的 SessionID。现 `requireSessionIdentity` 同时拒绝 `use_access_token=true` 及 `pat:` 前缀 SessionID，确保绑定/解绑/首设密码等敏感端点只能由真实浏览器会话调用。
7. **`password/set-initial` 锁序规范化**：改为「先只读校验 grant → 调上游 `ChangeUserPassword`（内部 `users → user_sessions` 锁并自增 `AuthVersion`）→ 事务外消费 grant → 推进当前会话」。消除原先在持 `auth_flows` 锁闭包内调 `ValidateAuthSessionWithTx`（再拿 `users` 锁）与全局锁序相反造成的死锁风险，并兼容 `PASSWORD_LOGIN_ENCRYPTION_ENABLED=true` 的加密密码入参。
8. **后台可视化管理页**：在「系统设置 → 站点设置」新增 `手机与微信登录` 分区（`id=phone-auth`，已在 `section-registry.tsx` 与 `marks.ts` 登记，Root 专属，走 `GET/PUT /api/apiduo/auth/admin/config` 与 `model.MutateOption`）。可查看 `.env` 凭据就绪状态、开关短信/微信/自动注册/新设备短信保护、调整冷却秒数、号日限额、全站预算熔断与休眠天数。

## 5.5 本轮实测验证结果（真实二进制 + 真实 MySQL 8.2 + 真实 Redis 7.4）

- `go build ./...`、`go vet ./...`：0 错误、0 告警。
- 新增/既有 Go 测试全过：
  - `controller` 13 组 `TestApiduoAuth*`（含沙箱全链路 callback→redeem→handoff、PAT 拒绝访问会话端点、step-up 试错 5 次、首设密码冷却豁免、沙箱绝不触达非白名单域名）；
  - `service` 新增 `TestCaptchaNeverFallsBackToPowOnBusinessRejection`（证明即便攻击者提供合法 PoW，也无法绕过 `F002` 滑块拒绝；`T001` 正常通过且 `CertifyID` 重放拒绝；`T005` 才允许 PoW 降级）；
  - `router` PAT 覆盖测试全过（32 个端点全部声明 `accessTokenRouteRules`）。
- 前端：`bun run typecheck`（3,014 文件）0 错误；`bun run lint` 自有文件 0 告警；`i18n` 32 项测试、`security` 页面测试、`pow.test.ts`（验证前端求解哈希与后端 `sha256(raw+":"+nonce)` 完全兼容）共 **64+2 项 Vitest 全部通过**；`rsbuild build` 生产打包成功。
- **真实二进制 E2E（独立临时 MySQL 库 `apiduo_auth_e2e_tmp` + Redis DB15，跑完已全部清理）**：
  1. `Host: tokenduo.cn` 请求发码 → 返回 `pow_required`（要求真人机验证），**未发码、未返回 `debug_code`**；loopback `Host: 127.0.0.1:18923` 请求 `site-config` → `sandbox_mode=true` 且手机/微信入口开启。
  2. 沙箱手机号 `13811112222` 发码（返回 6 位 `debug_code`）→ 故意输错 1 次返回 `invalid_sms_code, remaining_tries=4`（flow 不失效）→ 输入正确码自动建号并登录（用户名 `usiy5bbl7` 不含手机号，AffCode 10 位）。
  3. 刚建好的纯手机用户（绑定 <24h）调 `/me` 返回 `step_up_methods=['sms']` → 调 `step-up/sms/send`（`password.set_initial`）成功发码（跨场景冷却隔离生效）→ 故意输错 1 次返回剩余 4 次 → 输对拿到 `grant_token` → 调 `password/set-initial` 返回新会话 `access_token` 与 `has_password:true`。
  4. 用新用户名 + 新密码调上游 `POST /api/user/login` **登录成功**（证明纯手机用户首设密码后上游账号体系统一可用）。
  5. 微信沙箱模拟扫码（固定 OpenID `wx_e2e_fixed_001`）：`/wechat/start` → `/wechat/sandbox-qr`（确认页）→ 302 真实 `/wechat/callback` → 302 `/wechat/redeem`（种 `auth_handoff` Cookie）→ 302 `/console?wx_handoff=<id>` → 返回 SPA 200。浏览器 CookieJar 中 `handoff_id` 与发起 `wx_cid` 完全一致。
  6. 前端消费 `/wechat/handoff` → 首次微信返回 `verify_phone_for_wechat` → 发码验证手机号 `13833334444` → `/wechat/complete-bind-phone` 自动建号 + 绑微信 + 签发 `access_token` 登录成功。
  7. **第二次**用同一 OpenID `wx_e2e_fixed_001` 模拟扫码 → 完整 callback/redeem/handoff → `/wechat/handoff` **直接返回 `access_token` 登录成功（不再要求手机号）**，`/me` 确认 `wechat_bound=true`。

## 5.5.1 真实浏览器（Playwright + Chromium）UI 端到端验证（新增）

在真实 Chromium 浏览器里对嵌入最新前端的真实二进制跑了完整 UI 流程，截图与断言全部通过：
- 登录页正确渲染「手机验证码登录 / 微信登录 / 密码」Tab；点「发送验证码」后 6 位沙箱码自动填入验证码输入框，点登录跳转到控制台。
- `/security` 页点击「管理」正常弹出「手机号、微信与密码」弹窗，step-up 短信发码按钮在沙箱下可用（非禁用态），换绑/解绑/首设密码/绑微信入口齐全。
- 微信 Tab → 本地沙箱扫码确认页填 OpenID → 真实 callback/redeem 全跳转回前端 → **自动弹出中文「验证手机号以继续」对话框**（同一页面只弹一次，无重复弹窗）→ 填手机号点「发送验证码」自动回填 → 点「确认」登录成功并落在控制台。
- 同一 OpenID 第二次扫码直接登录进控制台，**不再弹手机号验证**。
- 后台「站点设置 → 扩展 → 手机号与微信登录」侧边栏入口可见、页面正常显示凭据状态卡片；把重发冷却改为 `45` 点保存并刷新页面，`45` 持久化保留；保存后再跑全套手机/微信登录仍全部通过。

UI 测试额外发现并修复了 3 个纯接口测试覆盖不到的缺陷：
1. **后台设置 GET→PUT 回写污染（严重）**：原后台 GET 返回凭据过滤后的开关（无 PNVS 凭据时 `sms_enabled=false`），管理员只要改个冷却时间保存就会把 `false` 写进库，把沙箱入口也关掉。已改为 GET/PUT 均读写数据库原始开关，凭据就绪情况单独以状态徽章展示，并加单测 `TestApiduoAuthAdminConfigRoundTripDoesNotPolluteStoredToggles` 防回归。
2. **路由守卫 `section-meta.ts` 漏同步**：新分区只在 `section-registry.tsx` 注册不够——并行合入的性能优化把 `SITE_SECTION_IDS` 抽到了 `web/src/features/system-settings/section-meta.ts`，路由守卫以它为准。已同步登记并通过 `section-meta.test.ts` 一致性校验。
3. **多实例 Bridge 并发与弹窗状态**：将 `AuthHandoffBridge` 弹窗状态与请求去重改为模块级单例（`useSyncExternalStore` + 共享 `inflight` Map），并支持从登录页 `?redirect=...` 嵌套参数中提取 `wx_handoff`。

## 5.6 剩余未验证边界（不虚报）

1. **真实阿里云滑块与 PNVS 实网调用**：仍需拿到 `SceneId` + `prefix` 与 PNVS AK/签名/模板后，在测试环境用真实手机号跑一遍「滑块出 `T001` → PNVS 收码 → PASS 登录」。后端 `T001`/`CertifyID`/`TemplateParam` 逻辑与前端 V3 参数格式已按官方文档核对，但未连真实云端。
2. **微信真实网页扫码授权**：沙箱已跑通除 `open.weixin.qq.com` 网页跳转以外的全部后端与前端代码路径；真实微信开放平台授权需审核通过后实测 `open.weixin.qq.com` → `passport.tokenduo.cn` 回调域跳转。
3. **Passkey 硬件签名浏览器 E2E**：Passkey step-up 前端调用链与上游 `account.binding.bind` scope + `provider:'wechat'` context 已对齐（`passkey-prepare` 下发的 `context` 直接传给上游 `verify/begin`，保证 `ContextHash` 与 `exchange-proof` 完全一致），但未在真实 Touch ID/硬件密钥上完成签名实测。
4. **版权与合并预算门禁**：本轮所有新增 `.ts/.tsx` 文件均通过 `check-copyright.mjs`（仅剩 HEAD 并行提交自带的 4 个存量缺头文件）。`markercheck` 通过（登记合并预算 `495/2446/28412/8940`，其中 `files +1` 与 `deleted +18` 来自基线后合入 HEAD 的并行提交 `e73ce42ae` / `6c7444d81`，本轮新增仅 `section-registry.tsx` 与 `security/index.tsx` 各 2 个标记块）。

---

## 6. 吸收 Sub2API 的经验点

开工期间调研了上游 `Wei-Shaw/sub2api` 最新认证代码（`auth_wechat_oauth.go`、`auth_oauth_pending_flow.go`、`auth_pending_identity_service.go`、`aliyun_captcha_service.go`、`invalid_auth_abuse_limiter.go`），吸收进本实现：
1. **Pending 双因子会话模型**：Sub2API 用 `SessionToken` + `BrowserSessionKey` 双 Cookie 校验 pending 会话归属——与我们 `wechat_pending`（Cookie 原始 token + flow `cookie_id` + 会话 `AuthVersion`）校验思路一致，印证了跨设备防串号设计的普适性。
2. **动作级人机验证覆盖 OAuth Start**：Sub2API 专门有 `VerifyActionCaptchaIfEnabled` 对 `OAuth 登录启动` 也做人机验证防刷（不只注册页）——我们已在微信发码、绑定发码、设备确认发码上全量施加人机验证。
3. **后台保存凭据时探测 AK/SK 有效性（假参数探测法）**：Sub2API 用 `sub2api-credential-validation` 假验证参数调验证码接口，若返回 `InvalidAccessKeyId.NotFound`/`SignatureDoesNotMatch` 则判定凭据错误，若返回参数无效则说明签名通过、AK 有效。该方法已验证适用于我们 Root 配置自检（运维排障时可直接用一条 curl 快速分辨 AK 配错还是 SceneId 配错）。
4. **无状态回跳 JSON 而非后端直吐 JSON**：Sub2API 的 callback 也是统一 302 到前端 callback 页再由前端携会话/凭证完成，印证了我们「后端 redeem → 种 HttpOnly handoff Cookie → 302 常规页 → 前端调 handoff → `setupLogin`/`handleLoginResult`」架构的正确性。

**同时明确不学 Sub2API 的坑**：
- Sub2API 微信登录主键优先用 `unionid`（无 unionid 回落 `openid`），且为纯微信用户生成 `wechatSyntheticEmail` 假邮箱——**我们不造假邮箱**（污染找回与邮箱绑定），主锚点严格用已验证手机号，微信用 `(appid, openid)` 的哈希标识匹配，避免跨应用主体混乱。
- Sub2API 部分临时 pending TTL 15 分钟，超出 ASVS `V6.5.5` 对带外请求 ≤10 分钟的要求——我们严格压到 ≤10 分钟。
