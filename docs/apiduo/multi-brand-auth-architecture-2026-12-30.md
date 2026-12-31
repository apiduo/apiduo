# 多独立站（类 tokenduo.cn）认证与登录架构补充设计

> **⚠️ 已被 2026-12-31 总纲方案收敛与部分取代**：跨站免登已由本文手搓 `sso_ticket` 升级为标准 OAuth2 授权码 + PKCE（S256）OIDC OP（`/api/apiduo/oidc/*`），且本文部分代码事实（`site_branding`、Passkey 多 RP、备案与链路现状）已在 `docs/apiduo/auth-architecture-passport-2026-12-31.md` 中重新实测修正。请以总纲为准。
> 日期：2026-12-30
> 关联文档：`phone-wechat-auth-solution-2026-12-30.md`（单站手机号为主、微信为辅方案，本文取代并扩展其 §5.3 与 §7.5 的多站限制）、`coding-plan-domain-surface-design.md`（现有 `full`/`coding` 门面与 `APIDUO_CODING_HOSTS` 机制）。
> 结论适用前提：未来有 N 个类似 `tokenduo.cn` 的独立品牌域名（不同根域，如 `brand-a.cn`、`brand-b.com`、`tokenduo.cn`），共享底层账号或需要统一认证体验。

---

## 1. 结论先行

**能满足拓展性，但不能沿用「一个站点一个实例、各自直接对接微信/短信/Passkey」的做法，也不能指望浏览器跨根域共享 Cookie。**
面对 N 个不同根域的独立站，必须采用**「统一认证中心（Identity Hub）+ 各品牌站本地会话（RP / BFF 模式）」**：

1. **所有微信 OAuth、运营商取号、复杂短信核验只对接一个中心认证域**（例如 `auth.你的主域.com` 或未来独立出来的 `account.*` 中心认证站）。微信后台**永远只配这 1 个授权回调域**，不会随着站点数量撞到微信的名额上限。
2. **每个品牌站（如 `tokenduo.cn`）只持有自己域名下的 host-only 会话 Cookie**（`Domain` 不设置，绝不跨根域共享 Cookie，也不用 `Domain=.根域` 把会话暴露给同父域下不可控的其他子域）。用户在品牌 A 登录后跳到品牌 B，走一次中心域的**标准 OIDC 授权码 + PKCE 静默跳转（SSO）**，无感拿到品牌 B 自己本地的会话。
3. **中心认证域直接复用 apiduo 现有的认证、会话与计费底座**（或抽离成同源认证服务），不引入外部商业 IDaaS 也能做到 Auth0 / Authing 的多租户 SSO 效果；如果未来多个站背后连**用户库都不是同一个**，中心域就是一个独立 IdP（自建或 Casdoor/Logto），各站作为它的 OIDC Client。

**反过来，三种「看起来省事、实际撞墙」的做法必须明确排除**：
- ❌ 每个新站各自配一个微信开放平台网站应用或公众号：开放平台**每个账号最多申请 10 个网站应用**（超出需另开企业开放平台账号，新账号的 `unionid` 与旧账号**不互通**！直接造成同一用户在新老站 `unionid` 不同）；公众号网页授权域名**上限 2 个**。
- ❌ 多个站共用同一个 AppID 并让微信直接回调到不同根域：微信网站应用**授权回调域只能配 1 个**（每月最多改 5 次），微信强制校验 `redirect_uri` 域名与后台配置一致，配别的域直接报错。
- ❌ 期望用户在 `tokenduo.cn` 注册的 Passkey 能在 `brand-b.com` 直接刷：Passkey 绑定 RP ID，跨注册域共享的 Related Origin Requests（`/.well-known/webauthn`）浏览器端上限为 **5 个不同 eTLD+1 标签**，第 6 个站就不受支持了。跨品牌站正确做法是「去中心认证域用 Passkey，再 SSO 回来」，而不是跨域刷 Passkey。

---

## 2. 外部平台与浏览器的硬边界（已核实一手来源，作为设计公理）

| 限制项 | 官方/标准硬上限 | 对多独立站拓展的影响 | 架构规避手段 |
| --- | --- | --- | --- |
| 微信开放平台·网站应用授权回调域 | **1 个**域名（月改 5 次，仅域名模式/仅地址/兼容模式；`redirect_uri` 须与审核/配置一致） | 同一个网站应用 AppID 不能直接把回调指到 `tokenduo.cn` 和 `brand-b.com` 两个根域 | **只填中心认证域** `https://auth.example.com/api/auth/wechat/callback`，由中心域完成微信握手后通过 OIDC 分发回各站 |
| 微信开放平台·网站应用数量 | 官方规则：**一个开放平台账号最多申请 10 个网站应用**（微信客服官方回复确认上限 10 个，不建议靠多开账号扩容） | 超过 10 个站就得开多个开放平台主体，跨主体 `unionid` 完全不同，打破账号归并 | 只申请 **1 个「网站应用」**（身份锚点统一用它）+ 1 个认证服务号，所有品牌站共享这同一对 AppID 下的身份 |
| 公众号/服务号·网页授权域名 | **2 个**（每月改 5 次；微信官方社区及支付商户文档确认上限 2 个） | 无法给每个品牌根域配公众号网页授权 | 微信内 H5 授权**也在中心认证域发起和接收回调**，完成后跳回发起品牌站 |
| 微信 UnionID 机制 | 同一开放平台账号下的网站应用/公众号/小程序 `unionid` 相同；`openid` 随 AppID 不同而不同 | 只要全网只用一个开放平台主体下的 1 个网站应用 + 1 个服务号，`unionid` 天然统一 | 跨站用户归并认**手机号 E.164 为主键**、`unionid`（绑定固定 `union_namespace`）为辅；任何情况下不把不同开放平台的 `unionid` 混为一谈 |
| 浏览器 Cookie 同源策略 | 不同 eTLD+1（如 `tokenduo.cn` 与 `other.com`）之间 Cookie **绝不互通**；`Domain` 属性也不能跨根域 | 用户在 A 站登录后，B 站后端读不到 A 站的会话 Cookie（这正是安全设计，不是缺陷） | 用 **OIDC 授权码 + PKCE 跳转**（Auth0 / Keycloak / Logto / Casdoor 的标准 SSO 原理），每个站换取自己域下的本地会话 |
| WebAuthn / Passkey RP ID | 凭据绑定注册时的 `rpId`；Related Origin Requests（WebAuthn L3，2026-08 W3C 正式推荐）浏览器限制最多 **5 个不同 eTLD+1 标签** | 几十个不同根域的品牌站无法共享一把本地 Passkey；且本仓库 `passkey_credentials.UserID` 是单列唯一索引（`uniqueIndex;not null`），**一个 user 目前只能存 1 条 Passkey 记录** | 1) 跨站统一跳**中心认证域**做 Passkey 认证（用户在中心域注册一把 Passkey 即可通行全部 N 个品牌站！）；2) 若某品牌站确实要「本页直接弹 Passkey」，则按**每品牌站独立 RP ID 在本站单独注册**——但这需要先解除本仓库 `passkey_credentials.UserID` 的单列唯一索引并改表结构（见 §5.3） |
| 短信签名实名报备 | 签名来源须为企业全称/合规简称或注册商标，运营商报备 **5–10 个工作日**；不同品牌需要对应签名或统一企业签名 | 每个品牌单独申请短信签名不仅报备慢，且「一公司多签名」报备审核严、易被拒 | 短信通道建在中心认证层，统一用**主企业签名**（或阿里云 PNVS 免自备签名模板）；前端/短信内容通过合规变量表达业务场景（在模板报备允许的变量范围内），不为每个新站单独开短信通道 |
| 支付回调与回跳 | 支付网关的同步回跳 `return_url` / 异步通知 `notify_url` 由下单参数指定（须落在商户平台已登记/备案的域名或路径规则内） | 如果用户从 `brand-b.com` 下单，支付完成却跳回 `ServerAddress` 主站，会造成跳站困惑；异步回调若打在不同实例上，会出现「A 实例收款、B 库入账」 | 共享用户池的多站（同一实例）：同步回跳按**本次下单绑定的品牌站 origin**（存进订单 `attach`/元数据或订单表字段，白名单校验）拼 `return_url`；异步 `notify_url` 统一打中心域（或固定入口），由后端根据订单 ID 路由结算，**绝不按请求 Host 决定订单写哪个库** |

---

## 3. 对照当前仓库代码：现状能撑到哪一步、卡在哪里

当前仓库已经实现了「`full` / `coding` 门面 + 按 Host 识别」机制（`common/apiduo_surface.go`、`oauth/redirect_origin.go`、`controller/return_path.go`），但它本质上是为**「1 个主站 + 1 个 Coding 站」**设计的，直接外推到 N 个品牌站有 6 处明确卡点：

### 卡点 1：门面模型是「二值枚举」，不是「多租户/多站点配置」
- `common/apiduo_surface.go` 只定义了 `SurfaceFull = "full"` 和 `SurfaceCoding = "coding"` 两个值。
- `ApiduoSurfaceForHost(host)` 的逻辑是：命中 `APIDUO_CODING_HOSTS`（逗号分隔 Host 列表）就返回 `coding`，否则返回实例默认 `APIDUO_SURFACE`。
- **后果**：`APIDUO_CODING_HOSTS=tokenduo.cn,brand-b.com` 虽然能让两个站都进入 `coding` 壳，但它们是「同一门面配置下的两个别名」。
- **更正补充（2026-12-31 核实）**：「独立门面品牌」已经实现——option `coding_plan_setting.site_branding`（`{site_name, logo}`，`model.GetCodingPlanSiteBranding()`），`controller/misc.go` 在 coding Host 覆盖 `/api/status` 的 `system_name` / `logo`；**但它全实例只有一份**，`APIDUO_CODING_HOSTS` 里所有 coding 站会共用同一个站名与 Logo，且公开套餐列表、登录方式开关、支付配置也全是实例级共享。因此：**加 1 个与主站不同品牌的 coding 站没问题；同时开 2 个以上不同品牌的 coding 站，它们就会被迫同名同 Logo、同套餐。**

### 卡点 2：`APIDUO_CODING_PUBLIC_ORIGIN` 是全局单值，多站回跳会串站
- 实测 `CodingPublicOriginForRequest(c)`（`controller/apiduo_coding_surface.go`）第一行就是：
  `if origin := common.ApiduoCodingPublicOrigin(); origin != "" { return origin }`——**它只读一个全局环境变量 `APIDUO_CODING_PUBLIC_ORIGIN`**！
- 支付回跳 `paymentReturnPath(c, suffix)`（`controller/return_path.go:33`）和 OAuth `RedirectBaseForRequest(c)`（`oauth/redirect_origin.go:21`）在 `coding` 门面下都优先调它。
- **后果**：设了 `APIDUO_CODING_PUBLIC_ORIGIN=https://tokenduo.cn` 后，用户在 `brand-b.com` 付款成功，会被 302 跳回 `https://tokenduo.cn/console?pay=success`！`deploy/coding/README.md` 的「支付回跳与回调 URL 按请求 Host」只在「coding 侧只有 1 个独立 origin」时成立，对 2 个以上不同根域的 coding 站不成立（而且 `paymentCallbackBaseForRequest` 生成的异步 `notify_url` 也会用这一个 `APIDUO_CODING_PUBLIC_ORIGIN`）。
- **改造原则**：请求级 origin 解析必须改成「先查**白名单站点注册表**里当前 Host 对应的 `public_origin` → 再回落 `APIDUO_CODING_PUBLIC_ORIGIN` / `ServerAddress`」，**且白名单外的 Host 绝不回显到 `Location` 头或支付回调 URL**（防 Host 头注入把用户带到钓鱼站）。

### 卡点 3：跨根域 Cookie 与 `SESSION_COOKIE_DOMAIN` 假设不成立
- 代码已经支持 `SESSION_COOKIE_DOMAIN`（`common/session_cookie.go`），但强校验 **`APIDUO_CODING_HOSTS` 里的所有 Host 必须都在 `SESSION_COOKIE_DOMAIN` 之下**（`session_cookie.go:111`：`cookieDomainContains` 失败直接启动报错）。
- 这个校验本身是对的（防止配错域），但它意味着 `SESSION_COOKIE_DOMAIN` 方案**只适用于同一父域下的子域名**（如 `coding.apiduo.cn` 与 `tokenplan.apiduo.cn`），**对 `tokenduo.cn` 这类不同根域的站完全不适用**。
- **不要为了让跨根域共享 Cookie 去关掉这条校验**，那也做不到（浏览器物理上拒绝给 `other.com` 设置 `Domain=apiduo.cn` 的 Cookie）。跨根域 SSO 只能走重定向票据/授权码交换。

### 卡点 4：OAuth / 微信回调域与多站登录态衔接缺失
- `RedirectBaseForRequest` 对非 coding 域名一律返回 `ServerAddress`；若用 GitHub / OIDC 等第三方登录，回调会落回主站而不是发起站，登录完成后用户还得自己跳回 `brand-b.com` 且 `brand-b.com` 还没登录。
- 新微信方案若直接照搬上一轮单站版「回调后写当前域 Cookie」，只能支持 1 个回调域。要支持 N 个品牌站，必须把「微信回调终点」与「最终回到哪个品牌站」解耦——中间由**中心域的授权码（ticket/code）**接力，**绝对不允许把会话凭证放进跨域跳转 URL 里直接当 Cookie 用**。

### 卡点 5：Passkey 在「跨品牌站」与「多凭据存储」两层受限
- `service/passkey/service.go` 的 `originsForRPID` 只匹配 `host == domain` 或 `strings.HasSuffix(host, "."+domain)` 的 origin（**只支持同父域子域匹配，不支持跨根域 ROR**），前端 `passkey-domain-selector.tsx` 也只筛 `window.location.hostname.endsWith('.' + domain)`。
- `model/passkey.go` 的 `PasskeyCredential.UserID` 带 `uniqueIndex;not null`：一个账号全表只能有 **1 行** Passkey（即使不同 RP ID 也插不进去第二行）。所以「每个品牌站各自注册一把本域 Passkey」在当前表结构下最多只能存 1 个站。
- 结论：**多站 Passkey 统一放中心认证域**（中心域一个 `rpId`，N 个品牌站都跳中心域验，**不用改 `passkey_credentials` 表结构**，一个用户一把中心 Passkey 通行全站矩阵）。

### 卡点 6：同实例共享用户池 ≠ 数据隔离；独立实例共享认证需要明确边界
先区分你要的「很多独立站」属于哪一种业务形态（决定了中心认证怎么落）：

| 形态 | 定义 | 典型例子 | 认证中心怎么做 |
| --- | --- | --- | --- |
| **形态 I：同库多门面（推荐主力）** | N 个品牌域名解析到**同一个 apiduo 后端/同一个用户池**，只是不同品牌皮肤、落地页、默认分组或套餐视图 | `jieapi.cn`（full）与 `tokenduo.cn`（coding）共用 core-4 用户池；未来 5~20 个细分人群品牌站共享一套账号余额 | **不需要独立 IdP 进程**！后端仍在同一实例/集群，只是引入「**主认证域（Hub Origin）+ 跨子站一次性登录票据（Login Ticket SSO）**」模块，复用现有 `users` / `user_sessions` / `setupLogin` / `user_auth_identities` |
| **形态 II：独立实例 / 独立库多站** | 每个品牌站是独立部署实例（独立 MySQL、独立余额、独立渠道定价），但希望用户「在 A 站注册过，去 B 站能免注册/一键登录（或至少微信/手机身份互通）」 | 独立品牌加盟站、面向不同客群完全隔离财务与账号的运营站 | 需要一个**真正的中心化认证服务（IdP）**（如自建 Hub 服务 或 Casdoor/Logto），各独立实例作为 OIDC RP 接入；用户在 B 站首次 SSO 到达时按「已验证手机号 / unionid」建 B 站本地影子账号（JIT 或预绑定），**余额与订单仍各站独立**（避免跨站资金归属纠纷） |

**形态 I 是最省力也最推荐的演进方向**：一套用户池、一套余额，各品牌站只是「不同皮肤与入口」，运维、对账、用户找回成本最低。形态 II 只有在「独立法人/独立资金链路/独立故障域」硬要求时才采用。

---

## 4. 推荐架构：「1 个认证中心域 + N 个品牌站本地会话」

### 4.1 整体拓扑（标准 OIDC SSO / 一次性票据模式）

设定：
- **中心认证域（Auth Hub Origin）**：`https://auth.yourdomain.com`（或者指定一个主力域名，如 `https://apiduo.cn`，建议用专用子域 `auth.*` 以便未来独立扩容或换肤时用户感知稳定；**这个域名一旦选定不再更换**，因为它要配进微信后台、短信签名说明和回调白名单）。
- **品牌站（Brand Sites）**：`tokenduo.cn`、`brand-a.com`、`brand-b.cn` ……（每个都是独立 HTTPS origin）。
- **数据关系**：
  - 形态 I（同库多门面）：所有品牌站后端就是同一组 apiduo 实例（或共享同一主库），`auth.yourdomain.com` 只是这组实例上的一个特殊 `surface=auth`（或主 `full` 域专司认证跳转）。
  - 形态 II（独立库多站）：`auth.yourdomain.com` 是独立认证服务（可与某主站共进程但独立用户认证库），各品牌站实例只调它的 OIDC 端点。

#### 场景 A：用户第一次访问 `tokenduo.cn`，用手机号/微信登录
```
1. 用户在 https://tokenduo.cn/sign-in 点击「手机号登录」
   → tokenduo.cn 直接渲染手机号输入框（无需跳转！手机号+短信不依赖域名，可在本站 API 直接完成，
     后端做完短信验证后签发 tokenduo.cn 自己的 host-only Cookie —— 这是形态 I 同库模式最快路径）
   （若是微信扫码 / Passkey / 首次跨站 SSO）：
2. 浏览器跳到中心认证域：
   https://auth.yourdomain.com/oauth/authorize
     ?client_id=tokenduo-web
     &redirect_uri=https%3A%2F%2Ftokenduo.cn%2Fapi%2Fauth%2Fcallback
     &response_type=code
     &code_challenge=...&code_challenge_method=S256   (PKCE S256，强制)
     &state=...                                       (tokenduo.cn 生成的一次性 state)
     &login_hint_method=wechat                        (可选：直达微信扫码，少点一次)
3. 中心认证域：
   - 用户已完成中心会话？→ 直接跳过登录界面发授权码（无感 SSO！）
   - 未完成？→ 走中心域登录页：手机号 OTP / 微信扫码（redirect_uri 固定为 https://auth.yourdomain.com/...）/ 中心域 Passkey
   - 无论哪种方式登录成功，只调中心域的 setupLogin 签发中心域会话 Cookie
   - 生成一次性、60 秒 TTL、绑定 client_id + redirect_uri + code_challenge 的 OIDC authorization_code
4. 中心域 302 回跳：https://tokenduo.cn/api/auth/callback?code=...&state=...
5. tokenduo.cn 后端校验 state（防 Login CSRF），用 code + 本地保存的 code_verifier 去中心域 token 端点换 token（后端对后端 HTTPS）
   → 验证 ID Token 签名（RS256/EdDSA，JWKS 公钥）+ iss + aud(client_id) + exp
   → 取出 sub / 已验证手机号（phone_number + phone_number_verified）
   → 在 tokenduo.cn 的本地用户库（形态 I 即同一 users 表；形态 II 即本站影子 user 表）定位或创建本地 user
   → 调用本站 setupLogin 流程签发 tokenduo.cn 的 host-only 会话 Cookie（HttpOnly; Secure; SameSite=Lax）
   → 302 到 https://tokenduo.cn/console
```

**为什么形态 I（同库多站）可以连步骤 2~5 的完整 OAuth 服务器都省掉，用一个更轻的「跨站登录票据（SSO Ticket）」？**
- 因为各站后端是同一组实例、同一个数据库、同一套 `SessionSecret`（或专用 SSO 签名密钥）。把中心域发一次性 `AuthFlow`（purpose=`cross_site_sso`，TTL **60 秒**，`Payload` 里只存 `{target_user_id, auth_version, target_origin, redirect_path}`）发过去即可：
  1. 用户在 `tokenduo.cn`（或已登录中心域）点去 `brand-b.com` 或从 `brand-b.com` 发起登录；
  2. 中心域验证完身份后生成 `sso_ticket`（32 字节随机数，DB 只存 HMAC），302 到 `https://brand-b.com/api/auth/sso/consume?t=<ticket>&state=<browser_nonce>`；
  3. `brand-b.com` 后端用**与 Cookie 匹配的 `state` + `browser_nonce`** 调本机/内部接口（或直接同进程函数）原子消费 `sso_ticket`，查出 `target_user_id`，**在 `brand-b.com` 响应里写 `brand-b.com` 自己的 host-only Refresh Cookie 并走 `setupLogin` 等价流程**，然后 302 到干净的 `/console`。
- **关键安全约束（票据防劫持与防 Login CSRF）**：
  - `sso_ticket` **60 秒有效、只能消费一次**（DB `ConsumeAuthFlow` CAS）；
  - 票据里绑死 `target_origin`（必须是配置白名单里的站点 origin，发起方传来的 `return_to` 必须在白名单内精确匹配 scheme+host，禁止通配符）；
  - 发起站（目标品牌站）在跳转去中心域之前，先在**自己的域下**写一个 HttpOnly Cookie `new_api_sso_state`（`SameSite=Lax`）并在中心域 flow payload 里存它的 HMAC；消费票据时必须同时校验 `t` 和 `brand-b.com` 域下带回来的 `new_api_sso_state` Cookie（以及 Origin/Referer 检查）。
  - 这样即使攻击者把自己的 SSO 链接发给受害者（Login CSRF），受害者浏览器没有发起时写入的 `new_api_sso_state`，消费必失败；URL 中的 ticket 即使被日志记录或截图，60 秒且一次性 + Cookie 绑定使其无法被他人重放。
  - **绝不在 URL 里传 Refresh Token 或 Access Token**，只传一次性消费即焚的 ticket。

#### 场景 B：用户已登录 `apiduo.cn`，打开 `tokenduo.cn` 或新站 `brand-c.com`
- **首选体验（无感单点登录）**：`brand-c.com` 发现本地无会话且开启 `sso_auto_try` 时，前端静默整页跳转中心域 `/api/auth/sso/authorize?client=brand-c...`（或隐藏 iframe 不行——第三方 Cookie 已被现代浏览器禁用，**不要用隐藏 iframe + 第三方 Cookie 做 SSO**，那是 2015 年的老方案，2026 年 Safari/Firefox/Chrome 已全部封杀第三方 Cookie，必须走**顶级页面重定向跳转**！）。中心域检查自己的 host-only 会话 Cookie（因为用户访问过中心域，Cookie 是发给中心域自己的第一方 Cookie，浏览器一定带！），有会话则直接发 ticket 跳回 `brand-c.com` → 自动登录，全程无感 2 次 302（约 200~400ms）。
- **注意域名跳转对用户可见 URL 的影响**：中心域登录页会短暂闪过地址栏 `auth.*`，这是 Auth0（`*.auth0.com`）、Authing（`*.authing.cn`）、Clerk 的标准体验，安全且可信。
- **微信内 H5 体验**：微信内若跳转中心域用服务号 `snsapi_base` 静默授权，中心域拿到微信身份 → 发 ticket 跳回 `brand-c.com` → `brand-c.com` 登录成功；如果微信身份尚未绑手机号，在**中心域统一完成手机号绑定**后再发 ticket 回品牌站——这样所有品牌站永远接收「已带完整身份（已验证手机号或已确认 user_id）」的登录结果，**每个品牌站不需要各自实现一套「微信未绑手机号引导页」**！这就是把复杂逻辑收拢到中心域的最大红利。

---

## 5. 身份、会话与数据模型在多站下的扩展

### 5.1 身份表 `user_auth_identities` 是否需要加 `site_id`？——不加！

用第一性原理想清楚：**如果多个品牌站共享账号，那么身份属于「人（User）」，不属于「站点（Site）」**。
- 同一个手机号 `+8613800138000` 在 `tokenduo.cn` 和 `brand-b.com` 必须是同一个人，所以 `user_auth_identities` 里 `mobile` 全局唯一（一张表、一个全局唯一约束），**不要加 `site_id` 到唯一键里**（否则同一手机号在 A 站建 user 1、B 站建 user 2，又退化回一人多号）。
- 微信身份同理：全网只用一个微信开放平台网站应用 AppID + 一个服务号，`openid`/`unionid` 在全网就是同一组值，与用户在哪个品牌站点的登录按钮无关。因此 `(provider, app_id, subject)` 全局唯一即可支撑无限个品牌站。
- 需要记录「这个 user 是从哪个品牌站拉新来的 / 主要活跃在哪个站」时，加在**用户注册来源字段或独立的归因表**（如 `users.reg_surface` 或 `user_brand_attribution(user_id, brand_key, first_seen_at, last_login_at)`），与登录凭据解耦。

### 5.2 会话表 `user_sessions` 的多站表达

- 每个品牌站登录后都会签发自己的 Refresh Cookie（值里含 `SID`），对应 `user_sessions` 里的一行独立 session（`SID` 不同）。
- 这样**天然支持细粒度的「按站会话管理」**：用户可以在安全页看到「在 tokenduo.cn 登录的会话（Chrome/Mac）」「在 brand-b.com 登录的会话」，也可以只吊销其中一台站的会话，互不影响。
- 建议在 `user_sessions` 或登录审计的 `extra` 中记录 `surface` / `brand_host`（可选列，若不想改上游表结构就放现有字段或审计日志 params 里）：用户改密码或换绑手机触发 `AuthVersion+1` 时，**所有品牌站下的会话全部同时失效**（因为它们共享同一个 `user.AuthVersion`！）——这正是中心化账号 + 本地会话架构的天然安全优势：**改一次密码，全品牌矩阵所有站的所有设备瞬间强制下线**。
- 登出（Logout）：默认「退出当前站」（清当前域 Cookie + 吊销当前 SID），如果中心域也提供了「退出全部站」入口，跳中心域执行 `RevokeAllUserSessions`（或 AuthVersion+1）后中心域与各站会话均失效。注意：由于跨站无法直接清对方域的 Cookie，中心域登出只能吊销中心会话（阻止未来 SSO）+ 吊销全局会话表中的 SID（各站 refresh/access token 校验时因 `user_sessions` 状态变为 revoked / `AuthVersion` 不匹配而失效，**存量 access token 在缓存校验层也会因 `ValidateLoginSession` 检查 session status 而失效**——这正是本仓库 `ValidateLoginSession` 已实现的机制）。

### 5.3 Passkey 的明确取舍（不要再为多站去改 WebAuthn 底层）

| 需求 | 推荐做法 | 是否要改 `passkey_credentials` 表 |
| --- | --- | --- |
| 用户在任一品牌站点「Passkey 登录」 | 若当前品牌站没有匹配本域 RP ID 的凭据，自动跳转**中心认证域**调 `LoginPasskeyBegin`（RP ID = 中心域或主父域，如 `auth.yourdomain.com` 的父域 `yourdomain.com`），验证通过后发 `sso_ticket` 回品牌站登录 | **否**（最推荐，零表结构变更，用户只需录一把 Passkey） |
| 少数同父域子站（如 `a.apiduo.cn` / `b.apiduo.cn`）想直接用主域 Passkey | 现有 `passkey.rp_id` 配父域 `apiduo.cn` 已支持（`originsForRPID` 支持子域匹配） | 否 |
| 坚持要求「不跳转，就在 `tokenduo.cn` 本页弹 Passkey 登录框」且与 `brand-b.com` 各自独立一把 Passkey | 需满足：① 在 `tokenduo.cn` 单独注册 `rpId=tokenduo.cn` 的 Passkey；② 修改 `model/passkey.go` 去掉 `UserID` 单列唯一索引改为 `uniqueIndex:(user_id, rp_id, credential_id)` 联合索引（并保留 `credential_id` 全局唯一），同步修改 `GetPasskeyByUserID`（现在单数查询）为按 `userID + rpID` 查询；③ 每站分别录入 Passkey | **是**，涉及上游模型、查询与 UI 三处改动，**首版不建议做**（中心域 Passkey 跳转已完全覆盖安全登录诉求，站内首选手机号 OTP 本身就很轻） |

---

## 6. 多站配置模型：把「二值门面」升级为「品牌站点注册表（Brand Registry）」

为了支持 N 个站各自有品牌、皮肤、落地页与开关，同时不把站点配置塞进会导致全站误操作的裸 `OptionMap` 大开关，建议采用**「代码/配置即数据」的 Brand 注册表**（形态 I 推荐）：

### 6.1 配置结构（自有文件 `common/brand_sites.go` 或配置表）

可以先用一份受版本控制/环境变量指定的 JSON（或独立 DB 表 `brand_sites` + 内存缓存热加载），例如：

```json
[
  {
    "key": "tokenduo",
    "hosts": ["tokenduo.cn"],
    "public_origin": "https://tokenduo.cn",
    "surface": "coding",
    "brand": {
      "name": "Tokenduo",
      "logo_url": "/brands/tokenduo/logo.svg",
      "login_theme": "coding-dark",
      "slogan_key": "..."
    },
    "auth": {
      "allow_local_phone_login": true,
      "allow_local_password_login": true,
      "enable_sso_from_hub": true,
      "default_login_method": "phone",
      "register_enabled": true
    },
    "routing": {
      "default_group": "coding",
      "landing_path": "/",
      "console_path": "/console",
      "plan_filter_tag": "coding"
    }
  },
  {
    "key": "brand-b",
    "hosts": ["brand-b.com", "www.brand-b.com"],
    "public_origin": "https://brand-b.com",
    "surface": "coding",
    "brand": { "name": "Brand B", "login_theme": "light-clean" },
    "auth": {
      "allow_local_phone_login": true,
      "allow_local_password_login": false,
      "enable_sso_from_hub": true
    }
  }
]
```

**安全与工程红线（结合仓库历史踩坑）**：
1. **Host → 配置的映射只查精确规范化后的 hostname**（小写、去端口、去末尾点），配置加载时校验：
   - 同一 hostname 不能出现在两个 brand 条目里（启动报错 fail-fast）；
   - `public_origin` 必须是合法 `https://<hostname>` 且 hostname 在该 brand 的 `hosts` 列表里（**杜绝把回跳 origin 配到外部钓鱼域**）；
   - 所有参与登录跳转、支付回跳的 origin 一律来自这个白名单 map，**绝不直接拼接 `c.Request.Host` 生成回跳 URL**（防 Host 头攻击）。
2. **三个面按品牌键（`brand.key`）读取配置，而不是再塞一个全局 `surface` env**：
   - 前端品牌壳：扩展 `useSurface()` 为 `useBrandSite()`（读 `/api/status` 或 `/api/auth/capabilities` 里按当前请求 Host 算出的 `{brand_key, brand_name, logo_url, login_theme, auth_methods}`）。
     - 注意：**`/api/status` 和 `/api/auth/capabilities` 必须按请求 Host 动态返回对应品牌的信息，并加 `Vary: Host` 或 `Cache-Control: no-store` / 私有缓存键含 Host**（现有项目 `status` 若走前端 React Query 缓存，key 里要包含 host，或者按当前域名隔离 localStorage/query cache，否则从 `tokenduo.cn` 切到另一个同浏览器打开的 `brand-b.com` 可能读到缓存的品牌名！虽然跨域 localStorage 不共享，React Query 内存缓存也不跨 tab 共享，但仍要留意 CDN/代理缓存必须 `Vary: Host` 或不缓存 HTML/API）。
   - 后端回跳与回调：改造 `CodingPublicOriginForRequest(c)` 和 `RedirectBaseForRequest(c)`，优先查当前 Host 在 `BrandRegistry` 中的 `public_origin`（命中则返回），未命中再按现有 `APIDUO_CODING_PUBLIC_ORIGIN` / `ServerAddress` 逻辑兜底——这样存量配置零回归，新站加一行配置即可。
   - 支付回跳 `paymentReturnPath`：同样基于白名单 Brand origin 拼 `/console`，**并且下单时把发起站 `brand_key` 写进订单元数据**，支付网关异步回调 `notify_url` 统一用固定中心/主站地址（避免不同支付渠道对回调域名数量的限制，也方便统一验签），入账成功后用户浏览器同步回跳再回对应 `brand.public_origin`。
3. **与 `APIDUO_CODING_HOSTS` 的兼容**：`BrandRegistry` 非空时以 `BrandRegistry` 为准；为空时完全走现有 `APIDUO_SURFACE` / `APIDUO_CODING_HOSTS` 逻辑。这让现有 `tokenduo.cn` 生产实例平滑迁移（先把 `tokenduo.cn` 写成 `BrandRegistry` 第一条，行为与现在完全一致）。
4. **`SESSION_COOKIE_DOMAIN` 与 `SESSION_COOKIE_TRUSTED_URL` 在多品牌站下的约束**：
   - 各品牌站使用 **host-only Cookie**（`SESSION_COOKIE_DOMAIN` 留空），绝不设成跨根域；那么 `SESSION_COOKIE_TRUSTED_URL` 可以填多个不同根域（`common/session_cookie.go` 允许逗号分隔多个 URL，只在设置了 `SESSION_COOKIE_DOMAIN` 时才强校验包含关系）。
   - 我们的新认证接口用自有的 `AuthJSONOriginGuard` 时，Origin 白名单 = 「请求自身 Host 对应的 Origin」+「`BrandRegistry` 全部 `public_origin`」+「中心认证域 Origin」+ `SessionCookieTrustedURLs`——**所有列出的 origin 都必须是白名单静态配置值，不能用 `reflect Origin` 动态回显**。

### 6.2 短信限流在多站下要不要按站分开？——**不要！全局共享！**

- 前面单站方案已强调「冷却和小时/日配额按手机号全局共享、不按 scene 分开」。在多品牌站下同理，而且更重要：**如果按 `brand_key + phone` 分开计数，攻击者拿同一个受害者手机号在 20 个品牌站的登录页各发 1 条，受害者照样一分钟收到 20 条短信轰炸！**
- 因此短信的所有限流桶（冷却 60s、单号 5/h、10/d、IP 配额、设备配额、全站日预算熔断）的 Redis Key **只含手机号 HMAC / IP / 设备 ID / 全局，绝不包含 `brand_key`**！
- 审计记录（`sms_send_records`）里可以额外记一列 `brand_key`（`varchar(32)`），纯粹用于运营分析「哪个品牌站带来的登录多」，限流判断时不读它。

---

## 7. 如果未来要做「形态 II：独立库/独立实例也能统一登录」——接标准 OIDC，不重造轮子

形态 I（同一后端用户池 + 跨站一次性 SSO ticket）解决了 90% 的多品牌站诉求。但如果未来出现**真正独立的站实例（独立数据库）**，不要为它们再写一套私有 ticket 协议，直接让中心认证服务暴露标准 **OIDC Provider（OP）** 端点，各独立站作为标准 OIDC Relying Party（RP）接入：

- **为什么必须标准 OIDC + PKCE 而不是私有 URL 参数**：
  - 独立站后端拿到的不再是「裸 user_id」，而是经过非对称签名（RS256/ES256）的 **ID Token**（含 `iss`, `aud`, `exp`, `nonce`, `sub`, `phone_number`, `phone_number_verified`）；
  - PKCE S256 保证即使授权码 `code` 被浏览器历史/代理日志泄露，攻击者没有发起站生成的 `code_verifier` 也换不到 token（满足 ASVS `v5.0.0-10.2.1` 强制要求）；
  - `redirect_uri` 在中心 OP 后台**按 `client_id` 精确字符串白名单预注册**（ASVS `v5.0.0-10.4.1`），每个品牌站登记它自己的 `https://brand-x.com/api/auth/oidc/callback`——OIDC 的 redirect_uri 是按客户端注册的，**不受微信「一个 App 只能 1 个回调域」限制**！微信的 1 个回调域限制只发生在「中心 OP ↔ 微信」这一段，对「中心 OP ↔ 100 个品牌站」这一段完全不存在！这正是引入中心认证层的核心价值。
- **现成选项**：届时可以直接在中心部署一个 **Logto OSS**（自带 OIDC OP + TOTP/Passkey MFA + 阿里云短信连接器）或 **Casdoor**（国内连接器最全），也可以在 apiduo 里实现精简 OP。对比建议：
  - **只要跨站登录 + 身份源集中**：中心 Hub 用 apiduo 现有认证能力包一层精简 OIDC OP（只支持 authorization_code + PKCE + RS256 JWKS，约几百行代码，无外部 Node/PG 运维负担），或者部署 Casdoor/Logto 专司认证。
  - **账号库存放在哪里**：
    - 各独立站本地保留 `users` 行（存额度、Key、订阅），新增一张本地 `user_external_subjects`（或直接用现有 `user_oauth_bindings` 表！**看清楚了：各独立站接入中心 OIDC 时，可以直接用 apiduo 现成的 `GenericOAuthProvider` / OIDC provider，把中心 Hub 当成一个普通 OIDC 提供商！`user_oauth_bindings` 自动存 `provider_id + 中心sub` 唯一绑定，登录自动调现有 `setupLogin`！**）。
    - **但之前核查过的坑依然在**：现有 `oauth/generic.go` 的 `GetUserInfo` 只映射 `id/username/name/email`（或者 OIDC `oauth/oidc.go`，需确认是否映射 phone；前面 grep 整个 `oauth/` 无 `phone` 匹配），**不会自动把中心 ID Token 里的 `phone_number` 写成 apiduo 的可登录手机号**。
    - 解法（形态 II 接中心 OIDC 时）：
      1. 若各站允许「OIDC 快捷登录但独立本地账号」：开箱即用，零改代码，用户在 B 站第一次点「统一账号登录」授权后会得到 B 站一个新的本地 user（`sub` 绑定），之后在 B 站单独绑一次手机号即可。**无需改代码，直接后台「自定义 OAuth 提供商」填中心 Hub 的 OIDC discovery 地址就能跑！**
      2. 若各站要求「按手机号自动落到同一手机号对应的本地老账号上」：需要在 OIDC 用户映射处（`oauth/oidc.go` 或 `findOrCreateOAuthUser`）增加受控的 `phone_number` claim 读取（**仅当中心 OP 返回 `phone_number_verified == true` 且该 client 被授权读取手机号 scope 时才采信**，并用 `user_auth_identities` 查重，绝不自动合并两个已存在的本地 user）。改动约 30–50 行上游标记。

---

## 8. 落地路线与选型建议（按「未来很多独立站」重新调整优先级）

既然已明确**未来会有很多像 `tokenduo.cn` 这样的独立站**，前序单站方案的实施顺序需要调整，把「多站可扩展的地基」前置到第一天，避免上线后再返工：

1. **身份模型不变，天然支持多站**：
   - `user_auth_identities` 按 `(provider, app_id, subject, active_key)` 全局唯一设计（**不绑站点**，手机号 E.164 与微信 unionid/openid 全网通用）。
   - 验证码限流桶**不带 brand 维度**，按手机号/IP/设备/全局共享。
   - 短信起步直接用**阿里云 PNVS 短信认证**（统一一套凭据和通道服务全网所有品牌站，不为每个品牌站单独报备签名，不受 2 个公众号域名限制）。
2. **第一天就把「微信回调只走中心域」定下来**：
   - 微信开放平台只申请 **1 个网站应用**，授权回调域只填 1 个中心认证域名（建议选一个稳定、不会废弃的主域名子域，如 `auth.apiduo.cn` 或主站固定域名，不要用临时测试域名！因为微信授权回调域每月只能改 5 次，且存量已发出的 state 绑定它）。
   - 回调完成后返回给「发起品牌站」时走一次性 ticket + 发起站 host-only Cookie 校验（§4.1），支持 N 个根域，无需每个新站去微信后台改配置。
3. **把「品牌站点注册表（BrandRegistry）」替代无限堆 `APIDUO_CODING_HOSTS`**：
   - P1 阶段先做最小结构：`hosts` / `public_origin` / `brand`（名称、logo、主题）/ `auth`（本站允许的登录方式）/ `routing`（门面类型）。
   - 同步修掉 `CodingPublicOriginForRequest` 和 `RedirectBaseForRequest` 的「多站共用一个 `APIDUO_CODING_PUBLIC_ORIGIN` 导致回跳串站」问题，改为按 Host 查 BrandRegistry 白名单 origin。
   - 这样新增一个独立站 = 买域名备案 → nginx 加 vhost 指到实例 → BrandRegistry 加一条记录，**微信后台、短信签名、开放平台应用都不用动**。
4. **Passkey 策略一句话定死**：所有跨品牌站共享的 Passkey 只在中心认证域做认证（RP ID 固定），品牌站本地主推高转化率的手机号 OTP；不做每品牌站各存一把 Passkey 的表改造。

### 新增一个品牌站的成本对比（架构落地后）

| 工作项 | 没有中心认证层（每个站独立对接） | 有中心认证层（推荐架构） |
| --- | --- | --- |
| 微信开放平台审核与配置 | 每站建 1 个网站应用、审 1–7 天、10 个名额很快耗尽、新开放平台主体 unionid 不互通；公众号网页授权 2 个域名直接卡死 | **0 操作**（微信永远只回调中心域，openid/unionid 全网一致） |
| 短信签名报备 | 每品牌单独签名报备 5–15 工作日、易被驳回 | **0 操作**（共享中心短信通道，限流全局共享防跨站轰炸） |
| Passkey 登录 | 每站单独 RP ID、跨 5 个域后浏览器不支持、本地表只能存 1 把 | **0 额外开发**（跳中心域刷一次 Passkey，ticket 回站） |
| 账号数据与余额 | 每站一个孤立账号池，同一人注册 N 次、充 N 份钱 | 形态 I：同一账号同一钱包，各站 local session；形态 II：OIDC SSO 一键互通 |
| 新增一个站的技术动作 | 改代码、配环境变量、配微信、报备短信（数天到数周） | 备案域名 + nginx vhost + BrandRegistry 加一条 JSON（**分钟级**） |

---

## 9. 仍需你明确的 3 个业务问题

1. **「独立站」之间要不要共享同一个用户和钱包余额？**
   - **共享**（用户在 tokenduo.cn 充的钱，去新站也能用；只换皮肤/入口/套餐包装）→ 走**形态 I（同库多门面 + 跨站一次性 SSO ticket）**，架构最简单，连独立 IdP 都不用建。
   - **不共享**（每个站是完全独立的财务主体、独立用户库、独立定价渠道，只想让用户「微信/手机号登录方便点」）→ 走**形态 II（中心认证 OP + 各站标准 OIDC 客户端）**，钱和配额各算各的，首次 SSO 在本站建影子用户。
2. **所有品牌站是否属于同一个企业主体（或同一集团）？**
   - 同一主体 → 1 个微信开放平台账号 + 1 个网站应用 + 1 个短信主签名即可全覆盖，完全没有额外合规成本。
   - 不同企业主体（比如品牌站分属不同公司，且要求微信扫码授权页面上显示各自公司的名字，而不是统一显示主公司的应用名）→ 微信扫码确认页上显示的是**微信网站应用审核时填写的应用名称**。如果要求每个品牌站扫码时都显示各自的品牌名，就需要每个品牌建独立网站应用（撞到 10 个/账号上限）或者申请微信第三方平台代开发资质；如果用户能接受授权页显示统一品牌（例如统一显示「XX 通行证 / 集团统一登录」），则只需 1 个网站应用即可，这也是很多集团公司（如字节系部分服务、阿里部分生态用统一账号中台授权页）的常见做法。
3. **中心认证域名选哪个？**
   - 建议尽早确定一个长期固定的认证域名（如 `auth.apiduo.cn` 或主站域名），配置 SSL、微信授权回调域、备案与 `SESSION_COOKIE_SECURE=true`，避免用短期域名后续迁移带来老用户重新登录。
