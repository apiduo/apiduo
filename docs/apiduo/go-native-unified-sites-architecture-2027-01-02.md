# Go 原生统一多站架构与彻底去 Node 实施设计（v9 定稿）

日期：2027-01-02
状态：最终实施设计定稿（经 8 轮 Codex 对抗审查迭代闭环）
审查记录：`docs/apiduo/reviews/2027-01-02/codex-go-native-unify-review-1.md` 至 `codex-go-native-unify-review-6.md` 至 `codex-go-native-unify-review-7.md`、`codex-go-native-unify-review-8.md`

---

## 0. 目标与核心结论

用户定稿两个目标：

1. **彻底去 Node**：11 个独立 Node 工作台 BFF 的全部职责收归 Go 网关 `apiduo-cn`，11 个 Node 容器全部退役，线上运行时零 Node 进程，提升性能、方便维护、方便拓展。
2. **范式对齐**：`tokenplan.apiduo.cn`（CodingPlan 站）与 `workbuddy.apiduo.cn`（WorkBuddy 积分站）与这 11 个站使用同一套声明式 `SiteManifest` 模型、同一套校验与解析合同、同一个前端路由守卫与同一个管理接口族，提升一般性与拓展性。

核心结论：

- **一个 Go 二进制（`apiduo` 网关）托管全部**：单一 `web/dist` `embed.FS` 静态前端（工作台模块按路由懒加载）、`SiteManifest` 声明与快照、账号会话、套餐订阅池、多量纲工作台账本、订单收银、卡密与数据库状态机驱动的任务调度。
- **统一「声明与解析合同」，显式声明「账本适配器」**：套餐订阅池（`coding_window` / `site_credit_pool`）和多量纲批次账本（`multi_unit_ledger`）通过 `PoolAdapter` 接口统一访问，由 `SiteManifest.accounting.pool_backend` 绑定。
- **硬边界不让步**：
  - `tokenplan` 保持 `notify_only=true` 虚拟通知作用域，不写 `apiduo_site_profiles`，其 `user_subscriptions` 保持 `site_key=''`、`pool_kind=''`、`window_mode=''`。
  - 真实采购 API Key 只存服务器 `/www/data/apiduo-cn/.env`，不进 DB、不进 `options`、不进 Manifest、不经任何 API 读写。
  - 订阅类套餐价格唯一写源是 `subscription_plans` 表，Manifest 绝不存订阅价格双源。

---

## 1. 线上与代码盘点事实（2027-01-02 实测）

### 1.1 站点、进程与数据现状

| 类别 | 域名 | 当前后端进程 | 当前账本与 `site_key` 形态 |
|---|---|---|---|
| 开发者主站 | `apiduo.cn` | Go `apiduo-cn`（盘点时 `0.0.498`，持续被并行会话升级，发版前须重新核对） | Go `users.quota` + 订阅，`surface=full` |
| CodingPlan 站 | `tokenplan.apiduo.cn` | Go `apiduo-cn`（`127.0.0.1:39047`） | `user_subscriptions`：`site_key=''`, `coding_enabled=true`, `pool_kind=''`, `window_mode=''`（4 个活跃订阅行）；`tokenplan` 仅为 `notify_only` 虚拟通知作用域；套餐 `site_key='' AND coding_enabled=true` 共 5 个 |
| WorkBuddy 积分站 | `workbuddy.apiduo.cn` | Go `apiduo-cn`（`127.0.0.1:39047`） | `user_subscriptions`：`site_key='workbuddy'`, `window_mode='exempt'` 三池合并（`subscription`/`yearly`/`topup`）；套餐 id 69–77 共 9 个；`apiduo_site_profiles` 已有 `workbuddy`（`live_version=8`） |
| 网页工作台（11 站） | `image`/`video`/`future`/`write`/`audio`/`marketing`/`canvas`/`search`/`translate`/`music`/`3d` `.apiduo.cn` | 11 个独立 Node 容器（`127.0.0.1:39150–39160`） | 各自 SQLite `ledger.sqlite`（`user_version=7`）；canonical `site_key` 为 `site_image`、`site_video`、`hub_future`、`site_writing`、`site_audio`、`site_marketing`、`site_canvas`、`site_search`、`site_translate`、`site_music`、`site_model3d` |

- `tokenduo.cn` / `jieapi.cn` 在 `core-4` 容器 `jieapi-cn-apiduo`（独立库 `jieapi-master-cn`），不在本次 `ai-prod` 去 Node 范围内。
- 网关环境变量（compose `env_file` 指向 `/www/data/apiduo-cn/.env`；`/opt/apiduo-cn/.env` 只含 `APIDUO_IMAGE_TAG` 和 Redis 密码）：
  - `APIDUO_SURFACE=full`、`APIDUO_CODING_HOSTS=tokenplan.apiduo.cn`。
  - `SESSION_COOKIE_SECURE=true`、`SESSION_COOKIE_DOMAIN=.apiduo.cn`、`SESSION_COOKIE_TRUSTED_URL` 当前仅含 `https://apiduo.cn,https://tokenplan.apiduo.cn,https://workbuddy.apiduo.cn`。
  - `env_file` 只在 `docker compose up -d` 重建容器时读取，`docker restart` 不重读；正常发版脚本 `deploy-apiduo-cn.sh` 会重建容器。
- **11 站 SQLite 真实业务数据合计**：`users` 仅 image 站 1 行（BFF 本地 `id=4`，`external_id='262886'`，对应主库 `ap7636probe`（主库 `users.id=262886`）的影子映射——注意主库 `users.id=4` 是另一个账号 `probeplay1109`）、`quota_grants` 仅 image 2 行（源 id 10 `point` 500 分新手礼、源 id 11 `image_count`/`basic` 200 张新手礼，均 `amount_used=0, amount_held=0`）、`ledger_entries` 合计 7 行（image 3 条新手礼相关流水 + `music`/`3d` 各 2 条 `user_id=0, entry_type='rl_marker'` 限流行）；`orders=0`、`jobs=0`、`job_batches=0`、`holds=0`、`subscriptions=0`、`api_keys=0`、`api_subscriptions=0`、`api_request_logs=0`、`redeem_codes=0`、`launch_waitlist=0`、`canvas_projects=0`、`site_ops_announcements=0`、`entitlements=0`、`procurement_calls=0`；`site_ops_kv.config` 全为 `'{}'`。`site_ops_audit` 合计约 73 条。
- `image` 站 `data/assets/` 有 4 张归属无法确认的测试 jpg（约 732KB），只做离线归档，不开放公网在线 URL。
- 资源驻留：11 个 Node 容器各约 18.6–23.2 MiB（合计约 234 MiB RSS），`apiduo-cn` 约 61 MiB（`mem_limit: 2g`）。
- 主库当前活跃 `user_sessions` 共 **179 个**（全部 `login_method='password'`）。

### 1.2 已核实的网关代码事实（作为合同依据）

- `model/apiduo_site_pool.go` 合并池路径、`model/apiduo_site_pool_main.go` 回填与 `windowModeForNewSubscription` 对非空 `site_key` 的 `subscription/yearly/topup` 池强制写 `window_mode='exempt'` 和双 `1<<40` 哨兵——给 `tokenplan` 补非空 `site_key` 会打穿 5h/7d 窗口，严禁。
- PAT 路由 fail-closed：`middleware/auth.go` 的 `authHelper` 先查 `user.Role >= minRole`（对会话和 PAT 主体都生效），**仅当凭证为 PAT 时**调用 `enforceAccessTokenRoute` 查 `accessTokenRouteRules`（未声明 403 `ACCESS_TOKEN_ROUTE_UNDECLARED`；`accessTokenSessionRule` 拒绝一切 PAT；`accessTokenScopeRule("billing:write")` 要求该 scope）。`billing` 是网关静态 PAT 资源（管理级 `minRole=AdminUser`），Root 可授。
- 会话与登录：`service.CreateLoginSessionAtAuthVersion(userId, authVersion, loginMethod, ip, ua)` 创建 `user_sessions`（`login_method` 列 varchar(32)）并返回 `AuthBundle`（含 `AccessToken`、`RefreshToken` = `SID.secret`，本身不写 HTTP 响应）；`ValidateLoginSession(identity)` 不筛 `LoginMethod`；`RefreshLoginSession` 旋转 refresh secret；`RefreshTokenSID` 只解析 `sid`。
- MFA 登录流（`service/login_verification.go`、`controller/login_verification.go`，均为自有文件可直接改函数签名）：`StartLoginVerification(user, loginMethod, migration)` 把 `loginMethod` 存进 `loginFlowPayload.LoginMethod`；`RequireLoginVerification(token, factorMethod)` 校验的是**验证因子名**（如 `2fa`）；`CompleteLoginVerification(token, verification, factorMethod, ip, ua)` 用 `newLoginSession(..., verification.payload.LoginMethod, ...)` 建会话并 `issueAuthBundle` 签发原生 `AuthBundle`；控制器 `VerifyLogin` 调用后走 `completeVerifiedLoginResponse` 写响应。`controller.Login` 先执行 `requirePasswordLogin(c)` 全局密码开关、`ValidateAndFill` 密码校验，再进 `setupLogin`；`model.CheckPasswordLoginAllowed(userID)` 检查密码登录限制。
- Coding Key 鉴权（`sk-coding-`）：`middleware/auth.go` 中三处 Coding Key 前缀判断全部汇聚到 `authenticateCodingPlanToken` 函数。该函数先查 `IsCodingPlanEnabled()`，再调 `model.GetCodingPlanSubscriptionForToken`（要求 `subscription.CodingEnabled == true` 且 `user_id` 匹配；对非空 `SiteKey` 且 `EntitlementVersion>=1` 的个人非席位池进入 `resolveSitePoolContextForToken` 做同站活跃池回退并合并前缀与费率到 `CachedSitePools`）。鉴权成功后设置 `token_id=0`（真实 coding token id 存 `model.CodingPlanTokenContextKey`），日志表 `model.Log` 有独立列 `coding_token_id`。不按 `token.Protocols` 拦截端点。
- `enforceCodingPlanModelGate`（`Distribute` 选渠预扣前）：`codingplan.MatchPrefix` 对不带 `*` 的项做 `model == prefix` **精确匹配**，带尾 `*` 才前缀匹配；`/v1/tools/search` 的模型名在 `endpoint.Match` 设为 `"deepseek-search"` 后照常进 Gate。
- 计费表达式：token 用 `SiteCreditExpressionForRate`（`tiered_expr`，`BillingUnitToken`）；HTTP 按次价用 `tier("request", fixed(usd))`（`BillingUnit='request'`，禁与 `task_usage`/`fixed()` 混用于 chat）。`CreateUserSubscriptionFromPlanTx` 会冻结套餐模型费率进 `CodingModelRates`（条件 `site_key != '' && entitlement_version >= 1`），`subscription_plans.AllowWalletOverflow` 为 `*bool`。
- Key 签发模型层唯一汇聚：`model.CreateCodingPlanToken(userId, subscriptionId, seatId, name, expiresAt, protocols)`（`model/apiduo_coding_plan_token.go` 自有文件）。
- 支付：网关 `GetEpayClient()` 返回 `*epay.Client`，`PurchaseArgs.NotifyUrl` 支持逐单自定义 URL；`client.Verify(params)` 验签；网关现有 `EpayNotify` 同时支持 GET query 与 POST form，成功后返回纯文本 `"success"`，失败返回 `"fail"`。回调参数中 `out_trade_no` 是商户订单号、`trade_no` 是支付平台交易单号。`SubscriptionOrder` + `CompleteSubscriptionOrder` 处理订阅类订单。
- 订阅计划查询：落地页 `UserListPublicCodingPlans` 按 Host 过滤套餐（`FilterPublicPlansForHost`/`SitePlanVisibilityForHost`）。Go `main.go` 已 `//go:embed web/dist`，`web-router.go` 支持 `/static/` 404 与 SPA `index.html` 回退。

---

## 2. 统一声明模型 `SiteManifest`

### 2.1 设计原则：统一 Schema 与解析合同，各真源各归其位

`SiteManifest` 是所有站点的**统一公开描述与解析合同**（Go struct 在 `pkg/apiduo/sitemanifest/types.go`）。它不从零另建重复的价格/费率数据源，而是按字段类别绑定唯一真源（Single Source of Truth）：

| 字段类别 | 唯一写入源（SSoT） | 进入统一 Manifest 的方式 |
|---|---|---|
| 身份/路由/能力/账本绑定（`site_key`, `aliases`, `hosts`, `lifecycle`, `kind`, `capabilities`, `routing`, `access`, `accounting.pool_backend`, `pricing.hold_strategy`/`settle_strategy`） | 内置基线 JSON（`pkg/apiduo/sitemanifest/builtin/*.json` 随二进制发布）；非 `tokenplan` 站可写 `SiteProfile` 的 `ManifestOverrides` 草稿经 preflight 后发布 | 未发布站读物化内置基线；已发布站读物化在 `SiteProfileRevision.Doc` 中的完整声明快照（`ContentHash` 只哈希这份物化声明与固定引用） |
| 订阅类套餐（`plans.mode='coding_global'` 或 `'site_bound'`）的商品、价格、权益 | **`subscription_plans` 表**（`coding_global`：`site_key='' AND coding_enabled=true`；`site_bound`：`site_key=<canonical>`） | Manifest 只存 `mode` 与可选展示顺序 `ordered_plan_ids`；**Schema 校验拒绝此模式下出现 `static_plans`**；前台 `/plans` 与下单共用 `PlanResolver` 查表 |
| 客户端展示配置（品牌、Hero、单位、费率 `SiteModelRate`、Onboarding） | `tokenplan`：现有 `coding_plan_setting` 全局配置；`workbuddy`：现有 `SiteProfileDoc`（`Brand`/`Hero`/`Unit`/`Models`/`Onboarding`）；11 个 BFF 站：其自身 `SiteProfileDoc` 或内置基线 | Manifest 输出只读投影（单向生成，写入 Draft 时忽略或拒绝客户端写入投影字段），用 `resolved_from` 记录来源引用（如 `{source:"site_profile", id:N}` 或 `{source:"coding_plan_setting", version:...}`） |
| 工作台多量纲 SKU（`plans.mode='builtin_skus'`） | **已发布物化 Manifest 中的 `plans.static_plans`** | 仅此模式允许 `static_plans`；同时禁止在 `subscription_plans` 建同 SKU 商品。下单持 `expected_sku_revision`（`ContentHash` 或 SKU 哈希）核对，不一致返回 409 `PRICE_CHANGED` + 当前报价 |

- 物化快照不回溯漂移：发布时把当时的基线合并结果物化为完整 JSON 存 `SiteProfileRevision.Doc`；后续镜像升级改基线 JSON 不会改变已发布历史 revision。回滚取目标历史 revision 物化快照重发为新 revision，并重跑当前安全护栏（若涉及亏本仍需 `forceOverride=true` + 非空 `overrideReason`）。
- `tokenplan` 特例：拥有内置只读 `SiteManifest`（`site_key='tokenplan'`, `kind='coding_surface'`, `notify_only=true`, `lifecycle='active'`, `accounting.pool_backend='coding_window'`, `accounting.pool_key_column_value=''` 仅作只读说明「DB 列值是空串」）。**不建 `SiteProfile`、不允许写草稿/发布/绑套餐（保持 `ErrTokenPlanNotifyOnly`）**；套餐继续写 `subscription_plans`（`site_key=''`），品牌写 `coding_plan_setting`，Manifest 运行时投影生成；可达前端路由通过 `routing` 声明，默认等于现有 `surface.ts` 白名单映射集，后续只增不减。
- `workbuddy`：沿用现有 `apiduo_site_profiles` 行，`SiteProfileDoc` 增加可选 `ManifestOverrides` JSON 字段（只存 `routing`/`capabilities`/`pricing` 非价格字段等声明覆盖，不复制 `Doc.Models`/`Brand`）。套餐仍走 `subscription_plans.site_key='workbuddy'` 三池合并（`window_mode='exempt'`）。
- canonical 站点键不改名：保留 `site_image` 等、`hub_future`、`workbuddy`、`tokenplan`、`site_apiduo`；短名（如 `image`）只作非持久查询别名，preflight 校验不与其它 canonical 或 alias 冲突（大小写不敏感）。所有持久化只写 canonical `site_key`。

### 2.2 策略兼容矩阵（启动与 preflight 双 fail-fast）

| `accounting.pool_backend` | 合法 `hold_strategy` | 合法 `settle_strategy` | 站点示例 |
|---|---|---|---|
| `coding_window` | `gateway_pool` | `expr_actual` | `tokenplan`（`notify_only=true`） |
| `site_credit_pool` | `gateway_pool` | `expr_actual` | `workbuddy`、`site_translate`/`site_search` 订阅积分池 |
| `multi_unit_ledger` | `pool_or_point` | `pool_proportional` | 图片、音频、写作、营销、画布、搜索/翻译网页台、预约站 |
| `multi_unit_ledger` | `hub_points` | `hub_token_cogs` | `hub_future`（含一口价 `fixedPointsCharge` 分支） |
| `multi_unit_ledger` | `video_seconds_pool` | `video_actual_seconds` | `site_video` |
| `wallet_quota` | `gateway_pool` | `expr_actual` | 主站（首发不开放给工作台） |

- `lifecycle='prelaunch'` 强制 `capabilities.purchase=false`、`capabilities.online_pay=false`。
- `capabilities.developer_api=false` 时 API 站不得发售 API SKU、不得签发 API Key（已有 Key 调用行为见 §6）。

### 2.3 公开投影 DTO 与去 `siteID` 硬编码

- 对前端公开接口返回**显式构造的 `PublicManifestView` 白名单结构体**（字段：`site_key`, `hosts`, `public_origin`, `lifecycle`, `kind`, `notify_only`, `routing`, `capabilities`, `access`, 公开展示用 `pricing` 摘要（`unit_label`, `catalog_strategy`, `modality_tabs` 等前台展示与 `priceHint` 字段）、`studio_component_key`, `console_pool_view`, 公开版 `cross_gifts` 文案, `brand`, `hero`, `unit`, `onboarding`, `rates`, `waitlist`）。**绝不把内部 `SiteManifest` 序列化后靠 delete 字段脱敏**：内部 `upstream.env_key_suffix`、`accounting.pool_key_column_value`、成本底价（如 `videoSpec.baseUsdPerSec`、毛利倍率参数）一律不进 `PublicManifestView`（前台 `priceHint` 只暴露公开售价/积分单价，不暴露上游成本底价）。
- 核心代码（`model/`、`service/`、`controller/`、`pkg/studio*`、`web/src/features/studio/`）禁止出现 canonical 站点 ID 字面量做分支（唯一例外：内置基线 JSON 与常量声明文件、`model.TokenPlanNotifySiteKey` 既有常量引用）。新增 `TestNoSiteIDLiteralsInCore` 静态扫描锁死。前端组件映射只按 `StudioComponentKey`（`'image_studio'`/`'video_studio'`/`'hub_multi'`/`'canvas'` 等组件类型）懒加载，不按站点 ID 分支。

---

## 3. 身份认证、会话隔离与服务端 Host 访问矩阵

### 3.1 全局 Passport Cookie host-only 化 + 双向 `LoginMethod` 隔离

1. **原生 Passport 刷新 Cookie 改 host-only（去掉 `Domain`）**：
   - 修改 `service/auth_session.go` 中已有的 `/* APIDUO:coding-domain:BEGIN ... END */` 块：让 `WriteRefreshCookie`、`ClearRefreshCookie`、`writeSessionHintCookie` 写 Cookie 时 `Domain` **恒为空 `""`（host-only）**，同时额外下发过期 Cookie 指令清理历史父域 `Domain=.apiduo.cn` 的同名 Cookie（不新增标记块数，在原块内改赋值，预算同步）。
   - `/www/data/apiduo-cn/.env` 同步将 `SESSION_COOKIE_DOMAIN=` 设为空。`SESSION_COOKIE_TRUSTED_URL` **固定只含** `https://apiduo.cn,https://tokenplan.apiduo.cn,https://workbuddy.apiduo.cn`，**不加入 11 个工作台 Origin**。
   - 前端 `accessToken` 本来就存在内存 store 不落 `localStorage`，改 host-only Cookie 后各子域自然各自持有独立会话。
   - **存量会话一次性轮换**：在阶段 1 新代码生效、旧签发路径停止后，一次性吊销切换当时**全部存量活跃会话**（`UPDATE user_sessions SET status='revoked', revoked_at=<now>, revoked_reason='host_only_cookie_cutover' WHERE status='active' AND revoked_at=0`；179 仅为盘点参考值，不按 179 过滤）。尚未收到清理 Cookie 响应的浏览器可能继续携带旧父域 Cookie，但服务端会话已吊销，重放必 401。明确告知用户「为安全隔离升级需重新登录一次」。仍在运行的 11 个 Node BFF 使用自签 `studio_sid` 会话（不读 `new_api_refresh`），不受此操作影响。
2. **工作台会话双向 `LoginMethod` 强制隔离**：
   - 工作台会话落 `user_sessions.login_method = "st:" + siteKey`（`site_key` preflight 限制长度 ≤ 28 字符，保证 `"st:" + siteKey` 长度 ≤ 31 字符 < 32 列上限）。
   - **工作台侧（先校验 `LoginMethod` 再执行任何状态修改）**：
     - `StudioSessionAuth`（鉴权）：验签自有绑站 JWT access token（见第 3 点）并断言 `claims.sk == 当前Host的canonical site_key` → 用 `claims` 中的 `uid/sid/uv/sv` 构造 `service.AuthIdentity` 调 `service.ValidateLoginSession` → 断言返回的 `session.LoginMethod == "st:"+claims.sk` → 检查用户 `Status == common.UserStatusEnabled` → 写入上下文用户 ID。不挂网关 `UserAuth()`。
     - `POST /api/apiduo/studio/auth/refresh`：只读 `__Host-studio_refresh` Cookie（不读 `new_api_refresh`）→ 用 `service.RefreshTokenSID(raw)` 得 `sid` → 查 `model.GetUserSessionCached(sid)` **先检查 `session.LoginMethod == "st:"+当前Host的siteKey` 且 `session.Status == 'active'` 且未过期**（不满足直接 401 返回，绝不调用 `service.RefreshLoginSession`、不做任何写操作）→ 预检通过后才调 `service.RefreshLoginSession` 旋转 refresh secret → 下发本站 `__Host-studio_refresh` Cookie 与新签发的本站 access token。
     - `POST /api/apiduo/studio/auth/logout`：同样先按上述方式预检 `session.LoginMethod == "st:"+当前Host的siteKey` 再调 `service.RevokeByRefreshToken` 撤销，并下发 `__Host-studio_refresh` 过期 Cookie；绝不调用会清父域 Cookie 的 `service.ClearRefreshCookie`。
   - **原生 Passport 侧（拒绝一切 `st:` 会话，全部先校验再操作）**（`controller/auth_session.go` 与 `middleware/auth.go` 均为自有 Passport 文件，直接改函数体）：
     - `RefreshAuth`：在调 `service.RefreshLoginSession` 前，按 Cookie 中 refresh token 解析出的 `sid` 查会话，若 `strings.HasPrefix(LoginMethod, "st:")` 立即返回 401 错误（不旋转、不签发）。
     - `AuthLogout` 的两条撤销路径**各自按其实际使用的 SID 检查**：Cookie 撤销分支按 Cookie refresh token 的 `sid` 查会话检查 `st:` 拒绝；`Authorization: Bearer` 撤销分支在调 `model.RevokeUserSession` 前按该 Bearer 解析出的 `identity.SessionID` 查会话检查 `st:` 拒绝（不用 Cookie SID 代替 Bearer SID）。
     - `authenticateDashboardRequest`（网关 Dashboard `UserAuth`/`AdminAuth`/`RootAuth` 统一入口）：解析出 `identity.SessionID` 后查会话，若 `LoginMethod` 以 `st:` 开头则拒绝认证。因此 `st:` 会话无法用于主站任何 Dashboard 接口或管理接口。
     - 原生 MFA 完成响应出口 `completeVerifiedLoginResponse` 增加保护：若会话 `LoginMethod` 以 `st:` 开头则拒绝输出响应并撤销刚建会话。
3. **工作台自有 access token（HS256 JWT，域分离密钥）**：
   - 用 `golang-jwt/v5` 签发，密钥 `HMAC-SHA256(key=common.SessionSecret, msg="apiduo/studio/access/v1")`（与原生 `authSigningKey("access")` 完全不同，因此原生 `ParseDashboardAccessToken` 无法识别它，不会被当作主站 Dashboard JWT 接受）。
   - Claims：`iss="apiduo-studio"`, `aud="apiduo-studio-dashboard"`, `token_use="studio_access"`, `sub=userID`, `sid=session.SID`, `uv=userAuthVersion`, `sv=sessionVersion`, `sk=canonical site_key`, `exp=now+15min`, `nbf=now-5s`, `jti=uuid`。只存于浏览器内存（Zustand store），不落 `localStorage`。
4. **工作台密码登录与 MFA 签发出口（同一 DB 事务内完成策略末次复核与版本串行化）**：
   - **密码策略共享同步对象（持久行必须存在，缺行拒绝签发）**：
     - 在阶段 1 部署迁移中先执行幂等初始化（`INSERT INTO options (key, value) ... ON CONFLICT (key) DO NOTHING` 或在事务内检查插入），**确保 `options` 表中密码登录全局开关持久行（键 `'PasswordLoginEnabled'`）必然存在**，并确保所有影响 `CheckPasswordLoginAllowed` 的策略配置键（如 `password_login_legacy_unbound_only` 对应持久键）均已在 `options` 表中落行。
     - 所有修改这些密码开关的写路径（后台 `MutateOption` 等）在事务内对对应 `options` 行执行 `FOR UPDATE` 锁读（或原子 UPDATE）后提交（与签发争用同一数据库行锁）。
     - 工作台无 MFA 与 MFA 的会话创建事务统一在 **`tx` 内**执行末次同步检查：① 锁读 `options` 中 `'PasswordLoginEnabled'` 持久行（`SELECT value FROM options WHERE key = 'PasswordLoginEnabled' FOR UPDATE`）——**若该行不存在（查询无记录）直接返回错误拒绝签发，绝不回落内存全局开关值**；② 锁读 `users` 行（`SELECT status, auth_version FROM users WHERE id=? FOR UPDATE`）断言 `status == common.UserStatusEnabled` 且 `auth_version` 等于预期值；③ 在同一 `tx` 内调用用户密码策略检查 `CheckPasswordLoginAllowedTx(tx, user.Id)`（带 `tx` 版本，确保与上述行锁在同一事务快照下判断 `password_login_legacy_unbound_only` 等规则；原生无 tx 版 `CheckPasswordLoginAllowed` 保留给原生登录用）。任一项不满足立即回滚事务（不消费 flow、不建 session）；全部通过才在同事务提交 session，事务提交成功后才下发本站凭据。

   - **`POST /api/apiduo/studio/auth/password-login`**（必须带精确本站 `Origin` + `CriticalRateLimit`）：
     - 进入时先执行 `requirePasswordLogin(c)` 快速失败检查（体验层预检，不是安全边界）；
     - 解析密码参数（支持 `common.PasswordLoginEncryptionEnabled` 时用 `common.DecryptPassword` 解密）并调 `model.User{Username, Password}.ValidateAndFill()` 校验密码与封禁（统一模糊报错防账号枚举），校验通过后执行 `model.CheckPasswordLoginAllowed(user.Id)`；
     - 调 `service.StartLoginVerification(user, "st:"+siteKey, nil)`：
       - **无挑战（`challenge == nil`）签发出口**：在 `model.DB.Transaction` 内按上述共享同步对象完成「锁读 `options` 密码开关行 + 用户 `auth_version`/`status` 断言 + `CheckPasswordLoginAllowedTx(tx, user.Id)`」末次复核后，创建 `login_method = "st:" + siteKey` 的 `user_sessions` 行（可直接在 `tx` 内构造会话或调用支持传入 `tx` 的会话创建助手）并提交。提交成功后**仅下发本站 `__Host-studio_refresh` Cookie 和绑 `site_key` 的本站 JWT access token**（绝不调用 `service.WriteRefreshCookie` 写 `new_api_refresh`，绝不向前端输出 `CreateLoginSession` 自带的原生 `AccessToken`）。
       - **有挑战（`challenge != nil`）分支**：返回 `{success:true, data: challenge}`（`no-store`）。前端提交 `{flow_token, method, code}` 到 `/api/apiduo/studio/auth/verify-login`（必须带精确本站 `Origin` + `CriticalRateLimit`）。
   - **MFA flow scope 三级校验 + 末次事务内复核出口**（`service/login_verification.go` 与 `controller/login_verification.go` 为自有文件，直接改函数签名并同步全部调用点）：
     - `matchLoginFlowScope(payloadLoginMethod, expectedLoginScope string) bool`：`expectedLoginScope == service.LoginScopeNative`（`"native"`）要求 `!strings.HasPrefix(payloadLoginMethod, "st:")`；`expectedLoginScope` 形如 `"studio:<siteKey>"` 要求 `payloadLoginMethod == "st:<siteKey>"`。
     - 修改 `service.RequireLoginVerification(token, factorMethod, expectedLoginScope string)`：解析 `flow.Payload` 后**第一步调用 `matchLoginFlowScope`**，不符返回 `ErrAuthFlowInvalid`（在任何验证码校验、因子消费或 flow 推进之前）。所有原生入口传 `expectedLoginScope = LoginScopeNative`。
     - 工作台 `verify-login` 步骤：
       1. 第 1 级：调 `service.RequireLoginVerification(flowToken, method, "studio:"+当前Host的siteKey)`（跨端/跨站 flow 立即在此失败，验证码未消费）。
       2. 第 2 级（验证前预检）：执行 `requirePasswordLogin(c)` 与 `model.CheckPasswordLoginAllowed(verification.State.UserID)`，通过后做因子的密码学校验（如 2FA 调 `model.GetTwoFAByUserId` + `service.VerifyTwoFactorCode` 校验 `code`，不消费 flow）。
       3. 第 3 级（消费事务内末次复核与建会话）：修改 `service.CompleteLoginVerification(token, verification, factorMethod, ip, userAgent, expectedLoginScope string)`——在其内部 `model.CreateUserSessionFromLoginFlow(token, session, callback)` 的 **`callback(tx, flow, state)` 事务回调里**（该事务将原子消费 flow 并创建 session）完成三件事后再提交：① 重新解析 `flow.Payload` 核对 `payload == verification.payload` 并执行 `matchLoginFlowScope(payload.LoginMethod, expectedLoginScope)`；② 若 `strings.HasPrefix(payload.LoginMethod, "st:")`（即工作台 scope），在 `tx` 内执行上述密码策略共享同步对象的末次复核（锁读 `options` 密码开关行确认开启、锁 `users` 行断言 `state.AuthVersion == 当前DB auth_version` 且 `status` 正常、在 `tx` 内调 `CheckPasswordLoginAllowedTx(tx, userID)` 通过）。任一项失败即返回错误使整个消费事务回滚（flow 未消费、session 未落库）。原生调用传 `LoginScopeNative` 时不走 `st:` 策略分支但照常核对 flow scope。
       4. 出口下发：`CompleteLoginVerification` 事务提交成功返回 `bundle` 后，断言会话 `LoginMethod == "st:"+siteKey`，**仅下发本站 `__Host-studio_refresh` Cookie 与绑 `site_key` 的本站 JWT access token**（丢弃 `bundle.AccessToken`，不调 `completeVerifiedLoginResponse`、不调 `WriteRefreshCookie`）。
   - **工作台 refresh Cookie 合同（全文唯一）**：工作台 refresh Cookie 固定使用 `__Host-studio_refresh`、`Path=/`、`Secure`、`HttpOnly`、`SameSite=Strict`，省略 `Domain`。服务端只在工作台认证路由读取，清除时使用同名、同 `Path=/` 的过期 Cookie。

### 3.2 全路由 `SiteAccessGuard`（默认拒绝、显式 Host 登记）

- 自有文件 `router/apiduo_site_guard.go` 定义 `ApiduoSiteHostGuard()`，在 `router/main.go` 的 `SetRouter` 最前面（所有 `Set*Router` 注册前）用一个 APIDUO 标记块挂 `router.Use(ApiduoSiteHostGuard())`，先于一切路由与 `NoRoute` 执行。
- 判定步骤：
  1. 规范化 `Host`（小写、去端口、去末尾 `.`，含非法字符 400）。`/panel`、`/stats` 及子路径**所有 Host 一律 404**。
  2. 站点注册表（内置 Manifest 声明的 `hosts` + DB 已发布 `SiteProfile.Hosts` + 环境变量 `APIDUO_CODING_HOSTS` 中的显式 Host）：查不到匹配的 Host → **在 API 与 SPA 回退前直接 404**（只有显式登记为主站的 Host 才走 `full` policy，绝不「未识别默认当主站放行」）。
  3. `full` policy（`site_apiduo`，`hosts=['apiduo.cn']`）：放行网关全部既有路由行为（含原生 Passport `UserAuth`/`RootAuth` 接口，`st:` 会话已被原生层拒绝）。
  4. `coding_compat` policy（`tokenplan`、`workbuddy` 及 `APIDUO_CODING_HOSTS` 中非空显式 Host）：
     - 放行**当前线上已放行的路由固件集合**（实施第 0 步导出当前线上路由清单固化为 `testdata/coding_compat_routes.json` 并用测试锁定）+ 显式列明的 `GET /api/apiduo/site-context`；基线之外新出现的 `/api/*` 路由默认 404（防未来网关新增主站敏感接口自动暴露）。
     - 继续用原生 Passport（host-only `new_api_refresh`）登录与调用。
  5. `studio` policy（11 个工作台 canonical 站点 Host）：
     - **写请求 Origin 强制**：所有非 GET/HEAD/OPTIONS 请求必须携带**非空且非 `"null"` 的 `Origin` 头**（不回退 `Referer`），规范化后严格等于 `https://<请求Host>`（非 443 端口带端口），否则 403 `SITE_ORIGIN_FORBIDDEN`。仅两个豁免：① 支付回调 `/api/apiduo/studio/pay/notify`（改走强制验签与主域 Host 检查）；② **已登记且只接受 Coding Key、完全不读取 Cookie 做鉴权的精确 `(method, route)` 纯 API Key 路由白名单**（如 `POST /v1/chat/completions`、`POST /v1/tools/search`、`GET /v1/models`——网关 `TokenAuth` 在这些路由只读 API Key 头不读 Cookie，因此无 Cookie CSRF 面）。**严禁仅凭请求头是否以 `Bearer sk-coding-` 开头就豁免 Origin**：所有 `/api/*` 业务路径（哪怕带 `sk-coding-` 头）一律要求精确 `Origin`（支付回调除外）。**不开凭据型跨源 CORS**。
     - **SPA 页面路径**：只允许 `Manifest.routing.allowedRoutes` 经 `path_map` 映射出的页面路径（含登录页 `/sign-in`）及打包静态资源路径（`/assets/...`、`/static/...`、静态扩展名文件），其它页面路径直接 404（`allowedRoutes` 不含 `admin`）。
     - **API 路径精确白名单（未列出的一律 404，未匹配 NoRoute 的 `/api/*` 也一律 404）**：
       - `GET /api/apiduo/site-context`（工作台前端唯一启动数据源，注入本地 `systemConfig` store 的公开品牌/版本信息，工作台 Host 不放行 `/api/status`）；
       - `POST /api/apiduo/studio/auth/password-login`、`POST /api/apiduo/studio/auth/verify-login`、`POST /api/apiduo/studio/auth/refresh`、`POST /api/apiduo/studio/auth/logout`、`GET /api/apiduo/studio/auth/me`；
       - §7.2 表中逐条列出的其它 `/api/apiduo/studio/*` 精确 `(method, path)`（按对应 `capabilities` 二次过滤，如 `canvas=false` 时 `/canvas/*` 拒绝）。
     - **显式拒绝**：工作台 Host 上所有 `/api/user/*`（含 `/api/user/login`、`/api/user/auth/*`）、`/api/status`、所有 `/api/apiduo/admin/*` 及白名单外一切 `/api/*` 一律返回 404 JSON。
     - **`/v1/*` 与 Coding Key 规则（唯一合同）**：
       - 不带 `Authorization: Bearer sk-coding-` 的请求访问工作台 Host 的 `/v1/*` 一律 404。
       - 已登记的 Coding API 路由收到 `sk-coding-` 后放行进入统一鉴权（`authenticateCodingPlanToken` 内的统一闸）。**工作台 Host 上 `scope_class == ''`（普通 Key）一律返回 403 `SITE_KEY_SCOPE_FORBIDDEN`**（没有任何普通 Key 白名单例外！）。
       - 工作台 Host 上 `scope_class == 'site_api'` 的 Key：先检查绑定站点的生效配置（静态规则存在、站点存在、`lifecycle == 'active'`、`capabilities.developer_api == true`，失败全 Host 403 `SITE_KEY_SCOPE_CLOSED` 含 `/v1/models`），**再要求工作台 Host 的 canonical `site_key` 等于 Key 的 `scope_site_key`**（在 `site_translate` Host 上拿 `site_search` 的 Key 返回 403 `SITE_KEY_HOST_MISMATCH`）。
       - 主站（`full` policy）及兼容 Host（`coding_compat` policy）上已登记的 Coding API 入口：对 `site_api` Key 继续按绑定站点自身的静态规则授权（绑定站 `developer_api` 开启且请求 `(method, route, model, protocol)` 匹配该站静态规则时允许调用——也就是说 API 客户从主域 `https://apiduo.cn/v1/...` 调用 `site_translate` Key 是支持的，只要统一闸的绑定站静态规则通过）。普通 `scope_class == ''` 的 Key 在主站/兼容 Host 按原生 Coding 规则运行。
       - `GET /v1/models`：统一校验 Key 持久绑定归属及 `token.Protocols`，返回该站声明模型与网关上架模型的交集，免选池和余额校验（但同样要求站点 `active` 且 `developer_api == true`）。
       - **主站 `full` policy 与 `coding_compat` policy 的 `/v1/*` 及其它路由可达性分别沿用各自政策**（不在本工作台规则里把主站 `/v1/*` 也限制成只允许少数路径——前句「非上述入口 404」仅适用于工作台 `studio` Host）。

---

## 4. 存储设计（主库 MySQL 13 张新表，只增不改）

### 4.1 通用规则与四桶守恒

1. 所有新表通过 GORM 模型迁移落在主库（支持 SQLite、MySQL、PostgreSQL 三库；生产用 MySQL）。只新增表和 `coding_plan_tokens` 的两个新列、`SiteProfileDoc` 的新增 JSON 字段，不删除/重命名任何已上线列。
2. 金额与数量全部用 **`int64`（SQL `bigint`）整数最小单位**（积分点数、张数、视频毫秒、字符数、人民币分 `amount_fen`、COGS 微美元 `supplier_cogs_micros`），不用浮点记账；汇率用整数 `fx_rate_ppm`（如 ¥7.3/USD 存 `7300000`）。计算带 `math.MaxInt64` 溢出保护，quota 转换使用网关 `common.QuotaRound` 等安全函数。
3. **多量纲 grant 四桶模型**：`T = amount_total`（授予总额）、`U = amount_used`（累计已核销：含正常消费与退款核销）、`H = amount_held`（活跃任务冻结）、`V = amount_revoked`（退款/争议锁定）。四列均为非负整数，**任何资金写入后必须保证 `0 ≤ U + H + V ≤ T`**。账面可用余额 `available = max(0, T - U - H - V)`（未处于 `reserve_blocked=true` 时的可预扣量）。
4. **布尔列三库绑定**：所有 `bool` 列（`reserve_blocked`、`cancel_requested`、`repair_pending` 等）在 SQL `WHERE` 中一律通过 GORM 参数绑定布尔值（如 `db.Where("reserve_blocked = ?", false)`，PostgreSQL 生成原生 `boolean = false`，MySQL/SQLite 自动转 `0`），**严禁在 SQL 字符串里写 `boolean_col = 0` 或 `= 1` 字面量**。

### 4.2 13 张物理表（固定 13 张，不增不减）

1. **`studio_sites`**：`site_key` varchar(64) PK、`kind` varchar(32) not null、`lifecycle` varchar(16) not null、`write_gate` varchar(16) not null default `'closed'`（`'closed'`/`'open'`，单向 `'closed'→'open'` 不可逆）、`write_opened_at` bigint not null default 0、`cutover_mode` varchar(32) not null default `'legacy_node'`（枚举仅 `'legacy_node'`/`'w1_stopped'`/`'cutover_rollback_in_progress'`/`'go_live'`，合法转换见 §10）、`cutover_proof_hash` varchar(64) not null default `''`、`cutover_proof_json` text not null default `'{}'`、`manifest_json` mediumtext not null、`manifest_hash` varchar(64) not null default `''`、`updated_at` bigint not null。
2. **`studio_grants`**：`id` bigint PK AI、`site_key` varchar(64) not null、`user_id` bigint not null（主库 `users.id`）、`unit_code` varchar(32) not null、`pool_tier` varchar(32) not null default `'general'`、`grant_type` varchar(24) not null、`source_type` varchar(32) not null、`order_id` bigint not null default 0、`amount_total` bigint not null、`amount_used` bigint not null default 0、`amount_held` bigint not null default 0、`amount_revoked` bigint not null default 0、`expires_at` bigint NULL、`status` varchar(16) not null default `'active'`（`'active'`/`'exhausted'`/`'expired'`/`'superseded'`——W1 回切撤销导入批次资格用 `'superseded'`，所有业务查询只选 `'active'`）、`reserve_blocked` bool not null default false、`import_batch_id` varchar(64) not null default `''`（导入批次 ID，关联具体某次 `source_sha256` 快照；运行时发放行为 `''`）、`legacy_uid` varchar(160) not null（非空业务唯一键：运行期发放 `'g:'+UUID`；新手礼 `'gift:<site_key>:<user_id>:<unit_code>:<pool_tier>'` 仅对运行时新手礼——**导入行使用含 `import_batch_id` 的迁移专用键 `'mig:'+import_batch_id+':quota_grants:'+源id`**；运行时发放填 `'g:'+UUID`）、`signup_gift_key` varchar(200) NULL（`*string` 可空列加唯一索引 `uq_sg_gift_key (signup_gift_key)`：**只有 `source_type='signup_gift'` 的新手礼批次填写该值** `'gift:<site_key>:<user_id>:<unit_code>:<pool_tier>'`，非新手礼为 SQL `NULL`（多 NULL 唯一合法）——**无论哪一轮导入或首次登录触发新手礼发放，所有新手礼共享同一个 `signup_gift_key`，被撤销的旧批次（`status='superseded'`）依然占用该键，新批次导入时同事务先插入新快照行并把同 `signup_gift_key` 的旧批次在同一事务标记为 `'superseded'` 并迁移占用到新行（或先在同一事务把旧行 `signup_gift_key` 置 NULL 释放占位、把旧行状态置 `'superseded'`、新行占用该 `signup_gift_key`）**——保证用户每轮只有唯一一份新手礼有效余额，绝不会因为重导多一份、也绝不会把用户已获得的正常新手礼丢失）新手礼固定 `'gift:<site_key>:<user_id>:<unit_code>:<pool_tier>'`；运行时普通发放 `'g:'+UUID`）、`created_at` bigint not null、`updated_at` bigint not null。唯一索引 `uq_sg_legacy_uid (legacy_uid)`；普通索引 `(site_key, user_id, unit_code, pool_tier, status, expires_at)`、`(order_id)`。`ref_type` 列属于 `studio_ledger_entries`，`studio_grants` 上不存在该列。

3. **`studio_holds`**：`id` bigint PK AI、`site_key` varchar(64) not null、`user_id` bigint not null、`request_id` varchar(64) not null、`idempotency_key` varchar(128) not null、`request_sha256` varchar(64) not null、`job_id` varchar(64) not null、`batch_index` int not null default 0、`status` varchar(24) not null（仅 `'reserved'`/`'settled'`/`'released'`）、`settle_seq` int not null default 0（持久终结序号：每次把 hold 从 `reserved` 推进为终态前在同一事务将该列加 1，分录幂等键包含 `settle_seq`，既与历史任何部分动作键区分，又保证同一终结事务重放/结果未知回查时键稳定不变——一次 hold 终结只推进一次 `settle_seq`）、`max_settle_at` bigint not null、`repair_pending` bool not null default false（持久账本修复分流标记，为 `true` 时不进入常规清扫或常规 Capture/Release）、`repair_reason` varchar(255) not null default `''`、`created_at` bigint not null、`settled_at` bigint NULL。唯一索引 `uq_sh_idem (site_key, user_id, idempotency_key)`、`uq_sh_job_batch (job_id, batch_index)`；索引 `(status, repair_pending, max_settle_at)`。

4. **`studio_hold_allocations`**：`hold_id` bigint、`grant_id` bigint、`reserved` bigint not null、`captured` bigint not null default 0、`released` bigint not null default 0，复合 PK `(hold_id, grant_id)`，索引 `(grant_id, hold_id)`。终态不变量：`captured + released = reserved`。
5. **`studio_ledger_entries`**（只追加，分录记录 `delta_available`、`delta_used`、`delta_revoked`）：
   - 列：`id` bigint PK AI、`idempotency_key` varchar(180) not null uniqueIndex、`site_key` varchar(64) not null、`user_id` bigint not null、`grant_id` bigint NULL、`delta_available` bigint not null default 0、`delta_used` bigint not null default 0、`delta_revoked` bigint not null default 0、`unit_code` varchar(32) not null、`pool_tier` varchar(32) not null、`entry_type` varchar(32) not null（闭式枚举：`grant_issue`、`purchase`、`redeem`、`compensation`、`hold_reserve`、`hold_capture`、`hold_release`、`refund_lock`、`refund_settle`、`refund_unlock`、`repair_release`、`repair_capture`、`ledger_repair_open`、`ledger_repair_done`、`dispute_event`、`site_write_gate_open`、`import_superseded`、`migrate_snapshot`）、`ref_type` varchar(32) not null default `''`（期初固定 `'initial_grant'`；历史审计补记固定 `'migrate_audit'`）、`ref_id` varchar(128) not null default `''`、`note` varchar(255) not null default `''`、`extra_json` varchar(512) not null default `'{}'`、`created_at` bigint not null。
   - **期初与重放公式（唯一口径）**：顺序重放某 grant 的分录（按 `id ASC`）时，先定位**最后一条 `ref_type='initial_grant'` 的期初分录**，从其 `extra_json` 读基线四元组 `{t,u0,h0,v0}`，然后只累加 `id` 大于该基线分录的后续变动分录（固定 T 不变），公式为：
     **`T = t`、`U = u0 + Σdelta_used`、`V = v0 + Σdelta_revoked`、`H = h0 - Σ(delta_available + delta_used + delta_revoked)`**（Σ 范围仅为基线分录之后的变动分录）。
     所有变动分录的三列取值严格按下表固定填写（不多写一种口径）：

     | `entry_type` | `(delta_available, delta_used, delta_revoked)` | 推导出的 `(ΔU, ΔV, ΔH)` | 对应实际桶变化 |
     |---|---|---|---|
     | `hold_reserve` | `(-r, 0, 0)`（r=预扣量） | `(0, 0, +r)` | `H += r` ✓ |
     | `hold_capture`（含 `repair_capture`） | `(0, +c, 0)`（c=本次捕获量） | `(+c, 0, -c)` | `U += c, H -= c` ✓ |
     | `hold_release`（含 `repair_release`） | `(+r, 0, 0)`（r=本次释放量） | `(0, 0, -r)` | `H -= r` ✓ |
     | `refund_lock` | `(-v, 0, +v)`（v=本次锁定量） | `(0, +v, 0)` | `V += v` ✓ |
     | `refund_settle` | `(0, +v, -v)`（v=本次核销锁定量） | `(+v, -v, 0)` | `U += v, V -= v` ✓ |
     | `refund_unlock` | `(+v, 0, -v)`（v=本次解锁量） | `(0, -v, 0)` | `V -= v` ✓ |

     **纯审计/事件分录**（`grant_issue` 期初行本身、`migrate_snapshot`、`dispute_event`、`ledger_repair_open`、`ledger_repair_done`、`import_superseded`、`site_write_gate_open`）的三列 `delta_*` **全部写 0 且绝不计入上述 Σ**（它们通过 `entry_type` 识别跳过，期初基线只读 `initial_grant` 的 `extra_json`），因此对任意一次 Capture（写一行 `hold_capture(+c)`，若部分交付再写一行 `hold_release(+release_i)`），两项合并推导出的 `(ΔU, ΔV, ΔH)` 恰好为 `(+c, 0, -(c+release_i)) = (+c, 0, -rem_i)`，与实际桶更新 `U += capture_i, H -= (capture_i + release_i) = H -= rem_i` 100% 精确相等！所有常规终结分录的 `idempotency_key` 统一采用 §5.2 规定的 `'settle_capture:'+holdID+':'+seq+':'+grantID` 与 `'settle_release:'+holdID+':'+seq+':'+grantID`（`seq` 为 `studio_holds.settle_seq` 在终态事务中递增后的值，同一事务重放时键固定不变，与历史任何部分动作键不冲突）。限流不写本表。

6. **`studio_orders`**（工作台多量纲支付订单；订阅套餐走网关 `SubscriptionOrder`）：
   - 列：`id` bigint PK AI、`trade_no` varchar(64) not null uniqueIndex、`site_key` varchar(64) not null、`user_id` bigint not null、`sku_code` varchar(128) not null、`sku_title` varchar(255) not null、`sku_snapshot_json` mediumtext not null、`amount_fen` bigint not null、`currency` varchar(8) not null default `'CNY'`、`payment_method` varchar(32) not null default `'epay'`、`payment_provider` varchar(32) not null default `'epay'`、`merchant_id` varchar(64) not null、`epay_config_version` varchar(64) not null（下单时与 `merchant_id` 一起从实际签名 `client.Config` 冻结后落库）、`channel_trade_no` varchar(128) NULL（`*string`，未支付为 SQL `NULL`）、`status` varchar(32) not null（枚举 `'pending'`/`'success'`/`'closed'`/`'refund_freezing'`/`'refund_pending'`/`'refunding'`/`'refunded'`）、`refund_exec_mode` varchar(16) not null default `''`（**退款执行方式，事务 A 冻结至该操作退役，任何路径不得在途修改**：`'channel'` = 自动渠道退款 / `'offline'` = 人工线下退款）、`refund_send_token` varchar(64) not null default `''`（发送/线下执行权登记令牌：领取发送权或线下执行权时在同事务写入 UUID，用于审计追踪本次执行归属——真正的防双发互斥由状态机「进入 `refunding` 后禁止取消重开」保证，详见 §7.3-C-4 规则，不依赖执行者内存不暂停假设）、

`dispute_external_id` varchar(128) NULL（只存当前 open 争议的 `external_dispute_id`，关闭时置 SQL `NULL`，历史争议号在 `dispute_history_json` 查重）、`dispute_status` varchar(24) not null default `'none'`（枚举 `'none'`/`'open'`/`'closed_recovered'`/`'closed_refunded'`/`'closed_revoked'`）、`dispute_locked_grants_json` text not null default `'[]'`（**当前 open 争议唯一持有的 V 锁定归属**，`[{"grant_id":G,"locked":N}]`）、`dispute_channel_net_fen` bigint not null default 0（当前渠道确认争议净额分值）、`dispute_meta_json` text not null default `'{}'`（`{"lock_phase":"pending"|"locked"|"repair_wait"|"closed", "transferred_from_op_id":"...", "recovered_amount_by_unit":{...}, "remaining_shortfall_by_unit":{...}}`——`lock_phase` 只允许这 4 个值）、`dispute_history_json` mediumtext not null default `'[]'`（所有已关闭/历史争议项完整记录，含 `{external_dispute_id, channel_net_fen, result, voucher, closed_at}`，供旧争议号重放查重与幂等核对）、`active_refund_op_id` varchar(64) NULL（当前活动退款操作号）、`refund_client_request_id` varchar(128) not null default `''`、`refund_request_sha256` varchar(64) not null default `''`、`refund_mode` varchar(24) not null default `''`、`refund_authorized_max_fen` bigint not null default 0、`refund_amount_fen` bigint not null default 0、`refund_voucher` varchar(255) not null default `''`、`refund_voucher_uid` varchar(128) NULL（**跨订单全局唯一凭证占用键**（`*string`，加唯一索引 `uq_so_refund_voucher_uid (refund_voucher_uid)`，未占用为 SQL `NULL`）：`channel` 存 `'ch:' + 商户号 + ':' + 官方退款交易单号`，`offline` 存 `'off:' + 规范化银行/平台流水号 + ':' + 实退分值`；由退款终结事务在订单锁内写入并与终态同事务提交，数据库唯一索引跨订单保证同一资金凭证绝不核销两笔退款）、`refund_reason` varchar(255) not null default `''`、`refund_reason_code` varchar(64) not null default `''`、`refund_shortfall_json` text not null default `'{}'`（活动退款明细 `{"op_id":..,"grant_ids":[..],"locked_grants":[..],"repair_waiting":bool}`——合并更新时保留 `grant_ids` 与既有 `locked_grants`）、`refund_history_json` mediumtext not null default `'[]'`、`submit_attempt_count` int not null default 0（当前活动操作的发送尝试计数，新建活动操作重置为 0）、`import_batch_id` varchar(64) not null default `''`（订单本身与导入批次无关，固定为 `''`；批次隔离在 `studio_grants.import_batch_id`）、`idempotency_key` varchar(128) not null、`created_at` bigint not null、`paid_at` bigint NULL、`updated_at` bigint not null。
   - 唯一索引：`uq_so_idem (site_key, user_id, idempotency_key)`、`uq_so_channel_trade (payment_provider, channel_trade_no)`、`uq_so_open_dispute (dispute_external_id)`、`uq_so_refund_voucher_uid (refund_voucher_uid)`（三个可空列多 NULL 在三库均合法）；普通索引 `idx_so_active_refund_op (active_refund_op_id)`、`idx_so_dispute_scan (dispute_status, active_refund_op_id)`、`idx_so_refund_scan (status, refund_exec_mode)`。

7. **`studio_redeem_codes`**：`id` bigint PK AI、`code_hash` varchar(64) uniqueIndex not null、`code_prefix` varchar(16) not null、`site_key` varchar(64) not null、`sku_code` varchar(128) not null、`sku_title` varchar(255) not null、`payload_json` text not null（`unitQuotas`/`pointPacks` 快照）、`status` varchar(16) not null default `'unused'`（`unused`/`redeemed`/`disabled`）、`redeemed_by` bigint not null default 0、`redeemed_at` bigint NULL、`order_id` bigint not null default 0、`actual_paid_fen` bigint NULL（`*int64`，卡密实收回款分）、`batch_no` varchar(64) not null default `''`、`created_by` varchar(64) not null default `''`、`created_at` bigint not null、`expires_at` bigint NULL。
8. **`studio_jobs`**：`job_id` varchar(64) PK、`site_key` varchar(64) not null、`user_id` bigint not null、`model` varchar(128) not null、`model_key` varchar(128) not null、`modality` varchar(32) not null、`tool_key` varchar(64) not null default `''`、`request_sha256` varchar(64) not null（整单规范化摘要）、`prompt` text、`params_json` mediumtext not null（已剥离前端 `pointCostOverride`/`__chainSteps`）、`refs_json` mediumtext not null、`count` int not null、`status` varchar(24) not null（枚举 `queued`/`running`/`done`/`partial`/`error`/`cancelled`）、`idem_key` varchar(128) not null、`pool_backend` varchar(32) not null、`pricing_snapshot_json` mediumtext not null、`created_at` bigint not null、`updated_at` bigint not null、`finished_at` bigint NULL。唯一索引 `uq_sj_idem (site_key, user_id, idem_key)`；索引 `(site_key, user_id, created_at)`。
9. **`studio_job_batches`**：`id` bigint PK AI、`job_id` varchar(64) not null、`batch_index` int not null、`status` varchar(32) not null（枚举 `'pending'`/`'submitting'`/`'awaiting_confirmation'`/`'polling'`/`'done'`/`'error'`/`'cancelled'`）、`cancel_requested` bool not null default false、`cancel_deadline` bigint not null default 0、`submit_started_at` bigint not null default 0、`fence_token` bigint not null default 0、`operation_id` varchar(64) not null、`gateway_request_id` varchar(64) not null default `''`、`request_sha256` varchar(64) not null、`submit_path` varchar(255) not null、`poll_path` varchar(255) not null default `''`、`submit_body_json` mediumtext not null、`model_meta_json` mediumtext not null、`pool_units_reserved` bigint not null default 0、`hold_id` bigint not null default 0、`upstream_task_id` varchar(128) not null default `''`、`outputs_json` mediumtext not null default `'[]'`、`delivered` int not null default 0、`requested_count` int not null default 1、`next_poll_at` bigint not null default 0、`attempt` int not null default 0、`lease_owner` varchar(64) not null default `''`、`lease_until` bigint not null default 0、`error` varchar(512) not null default `''`、`settled_at` bigint NULL、`created_at` bigint not null、`updated_at` bigint not null。唯一索引 `uq_sjb (job_id, batch_index)`、`uq_sjb_op (operation_id)`；调度索引 `idx_sjb_due (status, next_poll_at, lease_until)`。
10. **`studio_procurement_calls`**（采购成本台账）：`id` bigint PK AI、`operation_id` varchar(64) not null uniqueIndex、`site_key` varchar(64) not null、`job_id` varchar(64) not null、`batch_index` int not null、`attempt` int not null default 0、`gateway_request_id` varchar(64) not null default `''`、`upstream_task_id` varchar(128) not null default `''`、`endpoint` varchar(128) not null、`model` varchar(128) not null、`provider_id` varchar(64) not null default `''`、`status` varchar(24) not null default `'submitted'`（`submitted`/`confirmed`/`succeeded`/`failed`/`unknown`/`reconciled`）、`gw_quota_delta` bigint not null default 0（采购子账号内部 quota 变化）、`supplier_cogs_micros` bigint not null default 0（外部供应商美元微单位成本）、`cogs_state` varchar(16) not null default `'pending'`（`estimated`/`verified`/`pending`）、`fx_rate_ppm` bigint not null default 7300000、`created_at` bigint not null、`updated_at` bigint not null。索引 `(site_key, created_at)`、`(gateway_request_id)`。
11. **`studio_canvas_projects`**：`id` varchar(64) PK、`site_key` varchar(64) not null、`user_id` bigint not null、`title` varchar(255) not null、`graph_json` mediumtext not null、`revision` bigint not null default 1、`status` varchar(16) not null default `'active'`（`active`/`deleted`）、`created_at` bigint not null、`updated_at` bigint not null。索引 `(site_key, user_id, updated_at)`。
12. **`studio_waitlist`**：`id` bigint PK AI、`site_key` varchar(64) not null、`email_hash` varchar(64) not null（HMAC-SHA256 域分离盲索引）、`email_enc` text not null（AES-GCM 加密）、`ip_hash` varchar(64) not null、`created_at` bigint not null。唯一索引 `uq_sw_site_email (site_key, email_hash)`。
13. **`studio_assets`**：`id` varchar(64) PK（UUID）、`site_key` varchar(64) not null、`user_id` bigint not null、`storage_path` varchar(255) not null、`mime` varchar(64) not null、`size_bytes` bigint not null、`sha256` varchar(64) not null、**`visibility` varchar(16) not null default `'quarantined'`（物理枚举闭式仅三个值：`'private'`、`'public'`、`'quarantined'`——新上传素材由服务端直接写 `'private'`，任务产出预占位写 `'quarantined'`）**、`source_kind` varchar(32) not null（`'upload'`/`'job_output'`）、`source_id` varchar(64) not null default `''`、`job_batch_db_id` bigint not null default 0（任务产出绑定 `studio_job_batches.id`，上传素材为 0）、`created_at` bigint not null。索引 `(site_key, user_id, created_at)`、`(job_batch_db_id)`。

热配置历史复用 `SiteProfileRevision`；不建 `studio_kv`、`studio_sso_tickets`、`studio_payment_orders` 或其它第 14 张表。

---

### 4.3 素材存储、SSRF 边界、原子发布与读取

1. **受控文件根与权限**：所有文件读写使用 Go 标准库 `os.OpenRoot("/data/studio-assets")` 返回的 `*os.Root`（内核级拒绝 `..` 越界与越界符号链接）执行 `Open`/`OpenFile`/`Rename`。存储根目录**绝不挂载到任何静态文件服务器或 nginx `root`/`alias`**。所有下载走 `/api/apiduo/studio/assets/:id` 鉴权接口。
2. **上传素材**：解码校验（真实 MIME 限 `image/jpeg`、`image/png`、`image/webp`、`video/mp4`、`audio/mpeg`、`audio/wav`、`audio/ogg`，拒绝 SVG/HTML；图片解码像素 ≤50MP，大小上限同下）通过后写入 `<site_key>/<asset_uuid>.<ext>` 并插入 `studio_assets`（`source_kind='upload'`, `job_batch_db_id=0`, `visibility='private'`, `user_id=当前用户`）。
3. **产物下载与 SSRF 网络边界（工作台下载与网关前置抓取转存共用同一传输策略）**：
   - **禁用代理**：`http.Transport` 显式 `Proxy = nil`（禁用 `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` 环境代理）。
   - **origin 精确白名单**：环境变量 `APIDUO_STUDIO_ASSET_ALLOWED_ORIGINS` 列出受信来源 origin。初始 `result_url` 及**每一跳重定向（最多 2 跳，`CheckRedirect` 内强制校验）** 的 URL 必须精确匹配某个白名单 origin 的 `scheme`（`https`，或显式 `internal:` 回环的 `http`）、`host`、`port` 且无 userinfo。不在白名单的上游厂商原始 URL 不得直接下载。
   - **目的 IP 闭式分类**（`netip.Addr` 判断）：
     - 公网来源 origin（默认）：解析域名后逐个 `ip.Unmap()`（处理 IPv4-mapped IPv6），要求每个 IP 满足全球可达单播策略：检查代码内置**版本化的 IANA Special-Purpose Address Registry 完整非全球用途地址分类表 `nonGlobalIPPrefixesV1`**（静态闭式列表，附来源注释，不含开放式「等」省略：IPv4 `0.0.0.0/8`, `10.0.0.0/8`, `100.64.0.0/10`, `127.0.0.0/8`, `169.254.0.0/16`, `172.16.0.0/12`, `192.0.0.0/24`, `192.0.0.170/31`, `192.0.2.0/24`, `192.31.196.0/24`, `192.52.193.0/24`, `192.88.99.0/24`, `192.175.48.0/24`, `192.168.0.0/16`, `198.18.0.0/15`, `198.51.100.0/24`, `203.0.113.0/24`, `224.0.0.0/4`, `240.0.0.0/4`；IPv6 `::/128`, `::1/128`, `::ffff:0:0/96`（先 Unmap 判 IPv4）, `64:ff9b:1::/48`, `100::/64`, `2001::/23` 中的非全球子段闭式枚举（含 `2001:2::/48`, `2001:db8::/32`, `2001:10::/28` 等）, `2002::/16`, `5f00::/16`, `fc00::/7`, `fe80::/10`, `ff00::/8`），并要求 `IsGlobalUnicast() && !IsPrivate() && !IsLoopback() && !IsLinkLocalUnicast() && !IsLinkLocalMulticast() && !IsMulticast() && !IsUnspecified()`。**解析结果中只要有一个 IP 不满足即整批拒绝连接**。
     - 非公网目的地址：仅当 origin 以 `internal:` 前缀显式登记且登记项为**精确单个 IP 与端口**（如 `internal:http://127.0.0.1:3000`，**禁止 CIDR 网段**）时允许，实际拨号 IP 与端口必须与登记值完全一致。
   - **TCP 与 TLS 绑定**：`DialContext` 只使用已校验通过的 IP 建立 TCP 连接，随后在该连接上做 TLS 握手（`tls.Config{ServerName: 原URL主机名}` 严格校验证书），防 DNS rebinding。
   - **零凭据与限额**：所有请求（含每跳）不带 Cookie、`Authorization`、API Key 等任何凭据，禁用 CookieJar；流式 `io.LimitReader` 边读边限字节（图片 ≤50MB、视频 ≤500MB、音频 ≤100MB），超时（图片 60s、视频 180s），真实 MIME 解码与像素校验。
   - **网关前置抓取转存**：网关原生「终态转存」若先抓取上游厂商临时原始 URL 再产出受信 `result_url`，**该前置抓取函数必须使用同一个共享的安全下载 `http.Client` / 拨号器执行完全相同的 SSRF 边界**（同一文件内封装 `NewSafeAssetFetcher()` 供两处调用）。未经此共享安全抓取器验证的上游来源产物源标记为「未验证不得启用」，在 `preflight` 中拒绝上线该模型自动交付配置（网页端或 API 直返不落工作台账本时不受此限，但凡要把产物落进 `studio_assets` 必须走受控下载）。
4. **任务产物的唯一原子发布协议（占位行 + 最终路径就位 + 单事务发布）**：
   - 步骤 ①（下载与暂存）：先把产物下载校验后写入 `os.Root` 内的 `.staging/<job_id>/<batch_id>/<asset_uuid>.tmp`。
   - 步骤 ②（持久占位行）：在短事务 `tx0` 中（按先 `studio_job_batches` 后 `studio_assets` 顺序锁 batch 行并断言仍非终态 `settled_at IS NULL`）插入 `studio_assets` **占位行**（`id=asset_uuid`、`site_key`、`user_id`、`job_batch_db_id=batch.id`、`source_kind='job_output'`、`storage_path=<最终相对路径>`、`mime`/`size_bytes`/`sha256` 填实算值、`visibility='quarantined'`）并提交。**这一步在磁盘上 `studio_assets` 主表里持久建立了 `asset_id → batch_id` 映射，同时 `visibility='quarantined'` 保证读取接口 404**。
   - 步骤 ③（文件就位）：通过 `os.Root.Rename` 把暂存文件移动到最终路径 `<site_key>/<asset_uuid>.<ext>`。此时 `studio_assets` 中该行仍是 `visibility='quarantined'`，读取接口依然 404。
   - 步骤 ④（最终发布事务 `CommitDelivery`，唯一发布事务所有者）：
     - 按统一锁顺序先锁 `studio_job_batches`（`FOR UPDATE`），再锁 `studio_holds`，再按 `grant_id ASC` 锁关联 `studio_grants`；随后锁预插入的 `studio_assets` 行（`id=asset_uuid` 且 `visibility='quarantined'`）——锁 `studio_assets` 排在 `grants` 之后，同样在固定相对顺序内不与其它路径形成环（其它路径不持 `grants` 后再去拿 batch/hold；`CommitDelivery`/`AbortBatch`/`ReleaseTx` 内部统一固定顺序 `batch → hold → grants → assets`）。
     - 拿齐全部行锁后，调用 `DBRealtimeClockUnix(tx)` 读取数据库实时钟（向下取整秒，见 §5.3）得 `nowDB` 做**唯一截止裁决**：必须满足 `nowDB < hold.max_settle_at`，若 `batch.cancel_requested` 为 true 还必须 `nowDB < batch.cancel_deadline`（`cancel_deadline > 0`）。**截止前获准进入并提交了 `CommitDelivery` 事务的发布允许在截止时刻之后完成 commit 而有效**（因为它在锁内以 `< deadline` 裁决获准且后续清扫拿不到 batch 锁无法并发改它）；裁决时刻 `nowDB >= 截止` 则直接回滚，拒绝发布。
     - 断言 `batch.fence_token == 当前worker的fence`、`batch.settled_at IS NULL`、`hold.status == 'reserved'` 且阶段允许：**同步 `submitting`** 必须满足 `batch.gateway_request_id != ''`（已持久化确切网关回执）；**异步 `polling`**。
     - 同一事务内：CAS 更新 batch（`status='done'`, `delivered=...`, `settled_at=nowDB`, `fence_token=fence_token+1`, `outputs_json=<含 asset 下载URL的JSON>`，`WHERE id=? AND fence_token=? AND settled_at IS NULL`）→ 调 `CaptureTx` 结算 hold → **把已存在的 `studio_assets` 占位行 `visibility` 从 `'quarantined'` 更新为 `'private'`**（不插新行）。提交事务后产物才对用户可见。
   - **提交结果未知（commit 网络超时/断连）**：绝不删文件、不盲目重跑。开新只读事务读权威主库（非只读副本）查 batch、hold 和该 `asset_id` 行：**只有同时满足** `batch.status=='done' && batch.settled_at != nil`、`batch.outputs_json` 中确实包含该 `asset_id`（正式引用！）、`studio_assets.visibility` 已为 `'private'`（正式发布态，不只是占位行存在）、且关联 `hold.status == 'settled'` 时，才判定已提交成功；否则若 `batch.settled_at IS NULL`（未提交）交由清理器处理；若重读 DB 也失败则不动文件交清理器 24h 后裁决。
   - **孤儿文件清理器（与 `CommitDelivery` 争用同一 batch 行锁）**：开启短事务，先按 `id` 锁对应 `studio_job_batches` 行（通过持久 `studio_assets.job_batch_db_id` 查出 `batch_id`），再锁 `studio_assets` 行，在锁内复查全部三个条件：
     ① 磁盘文件修改时间距今 **超过 24 小时**；
     ② `studio_assets` 该行仍为 `visibility == 'quarantined'`（**即尚无正式引用**，已发布为 `private`/`public` 的正式引用一律不碰）；
     ③ 关联 `studio_job_batches` 已无发布资格（`batch.settled_at IS NOT NULL` 或关联 hold `status != 'reserved'`）。
     三项全满足时，在**持有 batch 行锁期间**将文件 `os.Root.Rename` 移入 `.quarantine/` 并提交事务（与 `CommitDelivery` 严格互斥串行，清理认领后不可能再被合法发布引用）。`.quarantine/` 保留 7 天后物理删除。
5. **资产读取接口（`GET /api/apiduo/studio/assets/:id`，GET 与 Range 同一鉴权）**：
   - 查 `studio_assets`，不存在返回 404；强制 `record.site_key == 当前Host的canonical site_key`（公私一致）。
   - **先检查 `record.visibility` 必须是 `'private'` 或 `'public'`**（若为 `'quarantined'` 直接 404）。
   - 若 `record.job_batch_db_id > 0`：查关联 batch 必须 `status='done' AND settled_at IS NOT NULL` 且关联 `studio_holds.status == 'settled'`（已释放或已退款批次的产物永远没有读取路径）。链式下游输入也调同一个校验函数。
   - 若 `visibility == 'private'`：要求已通过 `StudioSessionAuth` 且 `record.user_id == currentUserId`（或主站 RootAdmin），否则 404。
   - 用 `os.Root.Open` 打开文件，`http.ServeContent` 提供 Range，带 `X-Content-Type-Options: nosniff` 与 `Cache-Control: private, no-store`（私有）/ `public, max-age=3600`（公开）。

---

## 5. 多量纲账本与任务执行状态机

### 5.1 接口、锁顺序、写闸硬栅栏与事务所有者

`pkg/studioaccount/adapter.go`：所有写方法第一参数为 `tx *gorm.DB`（必须非空，由唯一业务事务所有者传入，**内部严禁另开 `model.DB.Transaction` 嵌套事务**）：

```go
type PoolAdapter interface {
    Kind() string // multi_unit_ledger
    Summary(ctx context.Context, tx *gorm.DB, q QueryContext) ([]UnitBalanceView, error)
    ReserveTx(tx *gorm.DB, q QueryContext, req ReserveRequest) (*HoldHandle, error)
    CaptureTx(tx *gorm.DB, q QueryContext, holdID int64, req CaptureRequest) (*SettleReceipt, error)
    ReleaseTx(tx *gorm.DB, q QueryContext, holdID int64, reason string) (*SettleReceipt, error)
    GrantTx(tx *gorm.DB, q QueryContext, req GrantRequest) (*GrantReceipt, error)
}
```

- **全局统一加锁顺序（所有事务一律按此顺序单调获取行锁或条件更新，禁止反向拿锁）**：
  层级从高到低为：
  1. `apiduo_site_profiles`（配置修订权威行，先于 `studio_sites`）→ `studio_sites`（多站按 `site_key` 字典序）；
  2. `studio_orders` / `studio_redeem_codes`（按 `id`）；
  3. `studio_job_batches`（按 `id` 升序）；
  4. `studio_holds`（按 `id` 升序）；
  5. `studio_grants`（按 `id` 升序）；
  6. `studio_hold_allocations`、`studio_assets`、`studio_ledger_entries`（同层表按主键排序）。
  - 规则：**只要保持上述序号单调递增（允许跳层，如 `orders(2) → holds(4) → grants(5)` 合法，`orders(2) → batches(3) → holds(4) → grants(5)` 合法），就是合法单向加锁**；严禁出现序号回退（如 `grants(5) → holds(4)`、`holds(4) → orders(2)`、`grants(5) → batches(3)`）。
  - **需要低层锁的外部操作（清扫、账本修复）**必须由调用方先退出/结束当前事务，再在新事务里按单调顺序独立执行，**绝不把正在持有 `orders` 或 `grants` 锁的事务嵌套调用进一个内部要锁 `batches` 的清扫函数里**（因为清扫函数在调用方未锁 `batches` 时如果内部锁 `batches(3)`，对持有 `orders(2)` 的调用方来说 `2→3` 其实单调合法，但若调用方已锁 `grants(5)` 则 `5→3` 逆序——统一规定：**清扫与修复只从独立新事务入口调用，业务事务内部绝不直接调用它们，而是回滚当前事务后由外层循环触发独立清扫/修复事务再重试业务事务**）。

- **数据层写入硬栅栏 `assertSiteWriteAllowedTx`**：
  - `write_gate` 单向 `'closed' → 'open'`。内存维护 `atomic` 快照：内存已是 `'open'` 直接放行不加行锁（无热点）；内存为 `'closed'` 时在 `tx` 内 `SELECT ... FROM studio_sites WHERE site_key=? FOR UPDATE` 复查 DB（防开闸瞬间并发绕过）。
  - **要求 `write_gate == 'open'` 的业务写动作**（目标站按实际受影响站点判定；一笔操作影响多站时按 `site_key` 字典序逐一检查，任一未开整笔回滚）：`ReserveTx`、普通资产 `GrantTx`（购买/赠送/补偿入账）、卡密兑换、后台创建/生成卡密、画布新建/修改/删除、用户上传素材、创建支付订单、支付履约发放 `FulfillPaidOrder`、创建或吊销本站 API Key、API 订阅权益发放（`CreateUserSubscriptionFromPlanTx` 对受 `write_gate` 管理站点）、原生订阅创建支付单与履约。跨站赠送时对「主订单站」与「全部赠送目标站」都检查 `write_gate == 'open'`，创建可付款订单前也先检查全部目标赠送站已 `'open'`。
  - **不受 `write_gate='closed'` 阻断的专用收口白名单（只允许以下函数调用）**：`CaptureTx`（已建任务正常结算）、`ReleaseTx`（退还冻结）、到期清扫收口、退款与争议的锁定/解锁/核销状态推进（只调整 `U`/`V` 归属，不增加用户可用资产）以及本文定义的账本修复收口（只平账不增发可用资产）。
- **原生订阅「下单创建支付单 + 支付回调履约」双入口检查**：
  - `affectedSiteKeysForPlan(planSnapshot)`：从同一份套餐冻结快照提取「订单目标站（`plan.site_key` 非空时）∪ 套餐声明的全部跨站赠送目标站」去重按字典序排序。
  - 入口 1（创建 `SubscriptionOrder` 前）：对排序后的全部受影响站点逐一检查写闸（受 `write_gate` 管理的站要求 `write_gate=='open'` 且 `lifecycle=='active'`），任一不满足拒绝创建可付款订单。
  - 入口 2（`CompleteSubscriptionOrder` 履约）：在事务中**先于锁 `subscription_orders` 订单行**，先按字典序对全部 `affectedSiteKeysForPlan` 完成 `studio_sites` 行锁定与 `write_gate` 检查（与全局锁序 `sites → orders` 一致），再锁订单行履约（若关闸返回错误让支付平台稍后重试），并断言生成的池 `coding_enabled=true, entitlement_version>=1, window_mode='exempt'`（挂在 `model/subscription.go` 既有 APIDUO 标记块内并同步预算）。
- **唯一事务所有者**：`CreateJob`（插 job + 全部 batch + 逐 batch `ReserveTx` 同一事务）、`CommitDelivery`（§4.3 步骤 ④ 同一事务）、`AbortBatch`（batch 终态 CAS + 级联取消后续 pending 步 + 各 `ReleaseTx` 同一事务）、`Redeem`（卡密 CAS + `GrantTx` 同一事务）、`FulfillPaidOrder`（订单 CAS + `GrantTx` 含跨站赠送同一事务）。

### 5.2 Reserve / Capture / Release / Grant 精确算法与三库重试

- **ReserveTx**（在 `tx` 内执行）：
  1. 校验 `take` 为正整数且在上界内；`idempotency_key` 非空（从业务幂等键派生，如整单键 `K` 的第 `b` 个批次用 `K + ":b:" + b`，保证同次重试稳定、不同 batch 互异）；计算 `requestSHA = sha256(canonicalJSON(...))`。
  2. 查 `studio_holds WHERE site_key=? AND user_id=? AND idempotency_key=?`：命中且 `request_sha256` 相同直接返回既有 `HoldHandle`；命中但摘要不同返回 `ErrIdempotencyConflict`（409）。
  3. 固定入口时间 `now`（本次函数内不变）。查候选 `studio_grants`（条件：`site_key`, `user_id`, `unit_code`, `pool_tier` 匹配、`status='active'`、**`reserve_blocked = ?`（GORM 参数绑定 `false`）**、`(expires_at IS NULL OR expires_at > ?)`、**候选谓词 `amount_total - amount_used - amount_held - amount_revoked > ?`** 绑定 `0`（即 `T-U-H-V > 0`）），按池优先级与 FEFO（先到期优先、永不过期最后、`id` 升序）计算分摊。若快照总可分配量 < 需求量返回哨兵 `ErrInsufficientInSnapshot`（供外层重验）。
  4. 按 `grant_id ASC` 执行原子条件 UPDATE（**条件 UPDATE 谓词为 `T-U-H-V >= take`**）：
     `UPDATE studio_grants SET amount_held = amount_held + ?, updated_at = ? WHERE id = ? AND site_key = ? AND user_id = ? AND unit_code = ? AND pool_tier = ? AND status = 'active' AND reserve_blocked = ? AND (expires_at IS NULL OR expires_at > ?) AND amount_total - amount_used - amount_held - amount_revoked >= ?`
     其中 `reserve_blocked` 参数绑定 `false`。要求每条 `RowsAffected == 1`，为 0 返回可重试哨兵 `errAllocationRace` 回滚。
  5. 插入 `studio_holds`（`status='reserved'`, `repair_pending=false`, `request_sha256`, `max_settle_at`）、`studio_hold_allocations`（`reserved=take, captured=0, released=0`），写 `hold_reserve` 分录（`delta_available=-take, delta_used=0, delta_revoked=0`, `idempotency_key='reserve:'+holdID+':'+grantID`）。
- **CaptureTx / ReleaseTx（常规终态结算）**（在调用者事务 `tx` 内执行）：
  - **锁发现与顺序**：业务事务在锁 `grants` 之前，先无锁查出该 hold 涉及的 `batch_id`/`grant_id` 关联键，再按 §5.1 单调顺序依次锁关联 `studio_job_batches`（若调用方尚未锁 batch，则在未锁 grants 前先锁）、`studio_holds`（`FOR UPDATE`）、`studio_grants`（按 `grant_id ASC` `FOR UPDATE`），最后锁 `studio_hold_allocations`（`grant_id ASC`）。**核对其它同 grant 上的未结 hold 时只用聚合只读查询（`SELECT SUM(...)`）或按升序先收集全部需锁 hold ID 再一次性按升序锁定**，**绝不使用锁前缓存的快照做归属判断，也绝不按逆序逐个锁其它 hold 的 allocations 造成 AB-BA 死锁**。
  1. 读已加锁的 `studio_holds` 当前状态：
     - 若 `status != 'reserved'`：若是目标终态且核对持久终态回执（`captured` 总和与本次请求一致）则幂等返回原结果（提交结果未知时外层同样按此回查持久终态与回执核对桶、allocation 和分录）；若是另一终态返回 `ErrHoldAlreadyClosed` 回滚。
     - 若 `repair_pending` 参数绑定 `true`（即列值为真）→ 返回 `ErrHoldInRepair` 回滚，交修复 worker。
  2. **锁后权威归属核对**：基于已锁定 grants 行的当前数据库值 `H = grants.amount_held` 与刚查的 allocations 当前值（加上本事务此前的写入），查询该 grant 上**所有 `status='reserved'`（无论 `repair_pending` 真假）的未结 holds 的 `SUM(reserved - captured - released)`** 得 `H_other_all`（其中包含本 hold 的 `rem_self`），并核对自己在本 hold 上的 allocation 行存在、唯一、每条 `reserved >= 0 && captured >= 0 && released >= 0 && captured + released <= reserved` 且 `rem_i = reserved - captured - released >= 0`：
     - **必须同时满足**：① 本 hold 预扣归属清单完整（本 hold 预期的所有 grant allocation 行齐全）；② 每条 `rem_i >= 0`；③ 对每个涉及的 grant，`H == Σ(全部未结 reserved holds 在该 grant 上的剩余 allocation 之和)`（H 总量守恒，无无主 H、无漏记冻结）。
     - 任一不满足 → **立即回滚事务退出常规结算（不改任何桶和 allocation）**，由外层在不持有锁的新事务中触发 §5.3 的独立修复分流/修复流程。
  3. 归属核对通过后计算本次终结分配（只在 `rem_i` 上）：
     - Release：`capture_i = 0`, `release_i = rem_i`；
     - Capture：`0 <= capture_i <= rem_i`（由 `CaptureRequest` 规则算出），`release_i = rem_i - capture_i`（保证 `capture_i + release_i = rem_i`）。
     - 计算后再次断言锁内 `amount_held - (capture_i + release_i)` 结果等于「其它未结 holds 在该 grant 上的剩余冻结之和」（恒等非负且精确保护其它 hold 的 H）。
  4. 持久化 hold 终态与终结序号（同一事务内一次完成）：
     `UPDATE studio_holds SET status=?, settled_at=?, settle_seq=settle_seq+1 WHERE id=? AND status='reserved' AND repair_pending = ?`（末参数绑定 `false`），要求 `RowsAffected == 1`，并读取新的 `settle_seq` 值 `seq`。
  5. 更新 `studio_grants`：`amount_used += capture_i`、`amount_held -= (capture_i + release_i)`（`WHERE id=? AND amount_held >= (capture_i + release_i)`，`RowsAffected==1`）；累加更新 `allocations`（`captured += capture_i, released += release_i`，终态 `captured+released=reserved`）。
  6. 写平衡分录（幂等键含 `settle_seq`，与任何历史动作键完全隔离，本次终结重放时同键一致）：
     - 若 `capture_i > 0`：`entry_type='hold_capture'`、`(delta_available=0, delta_used=+capture_i, delta_revoked=0)`、`idempotency_key = 'settle_capture:' + holdID + ':' + seq + ':' + grantID`；
     - 若 `release_i > 0`（Release 模式必写）：`entry_type='hold_release'`、`(delta_available=+release_i, delta_used=0, delta_revoked=0)`、`idempotency_key = 'settle_release:' + holdID + ':' + seq + ':' + grantID`。
     由于每次终结合法分配 `capture_i + release_i = rem_i`（完整终结剩余未结额），重放公式代入后精确得到 `U += capture_i, H -= (capture_i + release_i) = H -= rem_i`。

- **GrantTx**：校验发放数量非负整数且上界内，插入 `studio_grants`（四桶 `T=amount, U=0, H=0, V=0`）+ 同一事务写唯一 `ref_type='initial_grant'` 期初分录（`extra_json` 存 `{"t":amount,"u0":0,"h0":0,"v0":0}`）。新手礼用固定 `legacy_uid='gift:<site_key>:<user_id>:<unit_code>:<pool_tier>'`，唯一索引保证同一用户同一礼包绝不重发。
- **整业务事务重放 `runBusinessTxWithRetry`**：遇到 `errAllocationRace`、`ErrInsufficientInSnapshot`、MySQL 死锁/锁超时/序列化错误（1213/1205/40001）、PG 40001/40P01、SQLite `SQLITE_BUSY`/`SQLITE_BUSY_SNAPSHOT` 时，**回滚当前事务并新开完整事务从头执行整个业务函数 `fn`**（不是只重跑 `ReserveTx`）。最多 4 次尝试（退避带抖动 `10ms/30ms/80ms/150ms`）。
  - 只有在一个干净无竞争执行中第 3 步确认候选总量 < 需求（重验快照仍不足）时才返回 `ErrInsufficientBalance`（402/403）；重试耗尽全为锁冲突返回 `ErrTemporaryBusy`（503 `LEDGER_TEMPORARILY_BUSY`，客户端可用同一幂等键安全重试）。
  - 遇到业务唯一索引冲突（如 `uq_sj_idem`）或 commit 结果未知时：按业务主键（如 `(site_key, user_id, idem_key)`）重开只读事务读取已提交的 job 及其 batches 与 holds，核对 `request_sha256` 相同则返回既有完整结果，不同返回 409；确认不存在才重新从头跑事务。

### 5.3 跨系统任务状态机、实时钟裁决与清扫/账本修复

数据库实时钟统一函数 `model.DBRealtimeClockUnix(tx)`（秒级向下取整）：
- PostgreSQL：`SELECT floor(EXTRACT(EPOCH FROM clock_timestamp()))::bigint`（实时钟，非事务起始 `NOW()`，且 `floor` 防止 `::bigint` 四舍五入提前进位）。
- MySQL：`SELECT FLOOR(UNIX_TIMESTAMP(SYSDATE(3)))`（`SYSDATE(3)` 为实时执行时刻）。
- SQLite：`SELECT CAST(strftime('%s', 'now') AS INTEGER)`（原生向下取整）。

批次状态 `studio_job_batches.status`：`pending` / `submitting` / `awaiting_confirmation` / `polling` / `done` / `error` / `cancelled`。取消标志用独立布尔列 `cancel_requested`（SQL 中同样参数绑定布尔 `true`/`false`）。调度扫描集合恒为 `status IN ('pending','submitting','awaiting_confirmation','polling') AND next_poll_at <= ? AND (lease_until = 0 OR lease_until < ?)`（参数绑定数值）。

1. **领取与 fencing**：CAS `UPDATE studio_job_batches SET lease_owner=?, lease_until=?, fence_token=fence_token+1, updated_at=? WHERE id=? AND (lease_until=0 OR lease_until<?)`。之后所有 worker 写回 SQL 带 `WHERE id=? AND fence_token=? AND settled_at IS NULL`（推进状态时 `fence_token` 再自增）。旧租约 worker 一旦 `RowsAffected==0` 立即停止写操作。
2. **状态流转**：
   - `pending`：`cancel_requested=true` → `AbortBatch` 全额释放置 `cancelled`；流水线前序未成功 → `AbortBatch`；否则短事务（锁 batch → 锁 hold 按序）置 `status='submitting'`、`submit_started_at=now`、`next_poll_at=now+60`、`lease_until=now+120`、`operation_id`（首次生成后不变）、`fence_token++`，写 `studio_procurement_calls(status='submitted')` 并提交。随后获取该采购账号「未落 `gateway_request_id` 提交并发度=1」锁再发 loopback HTTP。
   - `submitting`：
     - 拿到 HTTP 响应：第一件事短事务（带当前 `fence_token` CAS）把响应头 `common.RequestIdKey` 的值写入 `gateway_request_id`（成功后释放提交锁）。
       - 有 `upstream_task_id` → 写 `upstream_task_id` 转 `polling`（若 `cancel_requested` 按取消规则处理）。
       - 同步拿到完整产物 → 走 §4.3 流程发布（要求 `gateway_request_id` 已落库）。
       - 明确 4xx/5xx 拒绝或失败 → 按精确 `gateway_request_id` 查网关 `logs` 确认是否已扣费未退；确认无净扣费（本地拒绝或已全额退款）则 `AbortBatch` 退款，否则转 `awaiting_confirmation`。
     - 响应丢失（超时/断连/读不到响应）或进程失联（`lease_until` 过期仍在 `submitting` 被调度器接管）：状态 CAS 转 `awaiting_confirmation`（接管者用新 `fence_token`），不重发 POST。
   - `awaiting_confirmation`：
     - **有精确落库的 `gateway_request_id`**：按 `request_id` 精确查 `logs` 与 `tasks`（`SubmissionRequest` 匹配 `gateway_request_id`）——查到对应已建任务则补写精确 `upstream_task_id` 转 `polling`；查到已全额退款或任务终态失败且已退款则 `AbortBatch`；未决则继续对账直到硬截止。
     - **无精确 `gateway_request_id`（响应完全丢失）**：**禁止**用时间窗/模型/采购账号候选去猜测一个任务 ID 补写给用户！时间窗候选只写入 `studio_procurement_calls`（`status='unknown'`、`cogs_state='pending'`）供平台侧成本对账。保持未知态直到 `holds.max_settle_at` 硬截止，由到期收口统一释放用户 hold 并终止交付。
   - `polling`：按间隔轮询精确 `upstream_task_id`；终态成功 → 下载产物 + `CommitDelivery`；确认终态失败且网关已全额退采购费 → `AbortBatch`。
3. **用户取消与硬截止（统一以拿齐锁后的实时钟裁决）**：
   - 取消接口（本人会话）：按序先锁 batch 再锁 hold，`DBRealtimeClockUnix` 取 `nowDB`：
     - 若 `status == 'pending'` 且 hold 仍 `reserved` → 同事务 CAS `status='cancelled'`、`cancel_requested = ?`（绑定 `true`）、`settled_at=nowDB` + `ReleaseTx` 全额释放。
     - 若 `status IN ('submitting','awaiting_confirmation','polling')` → CAS 首次写入 `cancel_requested = ?`（`true`）与 `cancel_deadline = min(nowDB + 120, hold.max_settle_at)`，`WHERE id=? AND cancel_requested = ?`（`false` 绑定）保证幂等，保留原执行阶段 `status`。
   - **统一裁决规则（发布与清扫用同一个判据——锁后实时钟，不以「当前提交时刻是否已过点」判定）**：
     - `CommitDelivery` 拿齐全部所需 batch → hold → grants 行锁后读 `nowDB`，按 `nowDB < max_settle_at`（取消的还须 `nowDB < cancel_deadline`）裁决；**只要在锁内以 `< deadline` 通过裁决，该发布在事务提交后即有效（哪怕 commit 完成时墙钟已过 deadline）**。
     - 到期/取消截止清扫（`AbortBatch`）同样拿齐 batch → hold → grants 锁后读 `nowDB`，判定条件为 `nowDB >= hold.max_settle_at` 或（`cancel_requested=true` 且 `nowDB >= cancel_deadline`）。若锁后 `nowDB` 仍 `< deadline` 则不执行到期退款退出（让已在进行中的发布有机会先完成或下一轮再扫）；拿到锁时 release 条件满足即在同一事务释放。
     - 明确失败（已确认上游失败且已全额退采购费）可凭确定性证据随时提前 `AbortBatch` 收口（不必等 deadline）。
     - 取消接口的 CAS SQL 写为 `... SET cancel_requested = ?, cancel_deadline = ? WHERE id = ? AND cancel_requested = ?`，三个布尔/数值占位全部参数绑定 `true`/`false`，不用 `=0`/`=1` 字面量。
4. **到期清扫与账本修复（持久 `repair_id`、同事务核平全部或保持分流）**：
   - **`repair_id` 分配与复用规则（杜绝跨轮碰撞）**：每次新登记的异常生成全局唯一随机 `repair_id`（`'rp_' + UUID`）。
     - 同一个未结异常**在持有相关 grant 锁的登记事务内**先检查是否已有覆盖同一目标（同一 `hold_id` 或同一异常来源标记）的**未结**修复项（`repair_pending=true` 的 hold，或未结 `ledger_repair_open` 台账——即存在该 `repair_id` 的 open 分录但不存在 `'ledger_repair_done:'+repair_id` 分录）：若已存在未结项则**复用该 `repair_id`**（只往 `extra_json` 合并补充最新证据，不新建第二条未结项）；只有此前异常已结案（存在 `ledger_repair_done:<旧repair_id>`）或尚无未结项时，**同一组 grant 再次发生异常必须分配新的随机 `repair_id`**（绝不复用上一轮已完成的旧 `repair_id`）。
   - **常规到期清扫候选扫描**（每 15 秒）：初筛 `studio_holds.status='reserved' AND repair_pending = ?`（绑定 `false`），满足「`max_settle_at <= ?`（硬截止已到）或（关联 batch `cancel_requested = ?`（绑定 `true`）且 `cancel_deadline > 0` 且 `cancel_deadline <= ?`）」。
     - 对每个候选：开启独立清扫事务，先无锁发现关联键后按 `orders（若涉退款）→ batches → holds → grants` 顺序锁行，最后锁 allocations，用锁后 `DBRealtimeClockUnix` 复核截止仍满足且未终态：
       - 归属核对通过（满足 §5.2 的完整清单、`rem>=0` 与 `H == Σ(全部未结 reserved holds 剩余)`）：执行 `AbortBatch`（对 A 类非终态 batch 同事务 CAS 置终态 `cancelled`/`error` + `settled_at` + 级联取消后续 `pending` 步，对 hold 执行 §5.2 `ReleaseTx` 释放 `rem_i`；B 类 batch 已终态/缺失则仅对 hold 执行 `ReleaseTx`）。
       - 归属核对不通过：执行**分流标记**（见下）。
   - **分流标记（保留全部原始证据）**：
     - 有 hold 实体：在新事务（锁 hold 与相关 grants）中原样保留 `status='reserved'`、所有 `allocations` 和 `grants.amount_held`（H）不变，仅 CAS 写 `repair_pending = ?`（绑定 `true`）、`repair_reason`，写 `ledger_repair_open` 事件分录（`idempotency_key='ledger_repair_open:'+repair_id`、`ref_id=repair_id`、`extra_json` 存 `{repair_id, hold_id, grant_ids, reason}`），关联未发布资产置 `'quarantined'`。若该 hold 关联的是非终态 batch，batch 保持原状由修复收口时处理（常规清扫因 `repair_pending=true` 不再命中该 hold）。
     - 无 hold 的孤儿 H 台账：按上述 `repair_id` 规则分配或复用未结 `repair_id`，写 `ledger_repair_open`（`extra_json` 存 `{repair_id, hold_id:0, grant_ids:[...], reason}`，`idempotency_key='ledger_repair_open:'+repair_id`），在持有同一组 `grants` 锁的登记事务中设 `reserve_blocked = ?`（`true`）。
     - **退款/争议业务预检遇异常 H 的统一入口**：退款事务 B 和争议补锁预检都同时检查 `max_settle_at`（硬截止）与 `cancel_deadline`（取消截止），把两者都纳入到期判定：遇到到期 hold 时结束当前事务后调独立清扫；遇孤儿 H（`H > 0` 与未结 allocation 不符）时回滚当前业务事务，在新事务中按 `orders（若挂退款） → grants` 顺序先锁订单复核当前操作状态（若为争议无订单退款阶段则只锁 grants 与更新 `dispute_meta_json.lock_phase='repair_wait'` 并记录全部关联 `repair_ids` 列表），再锁 `grants` 登记（或复用）修复台账、合并保留原有 JSON 字段（如 `grant_ids` 与 `locked_grants`）、设 `reserve_blocked=true`。
   - **统一修复 worker（同时消费 `repair_pending=true` 的 hold 与未结 `ledger_repair_open` 台账）**：
     - 对每个未结 `repair_id`：先核查外部确定性证据（按 `operation_id`/`gateway_request_id` 查网关任务与 `logs`、核实上游终态与退款记录）。**Hold 修复完成的硬性前提（全部满足才结案，任何一部分仍无法核对就保持 `repair_pending=true` 或台账未结与原值分流，绝不先关 hold 后补 allocation！）**：
       ① 该修复涉及的全部剩余 allocations（该 hold 的所有 `reserved-captured-released > 0` 的行，及无 hold 台账中受影响的全部异常冻结行）**每一项都已找到可验证的归属和处理依据**（即每一项都能精确确定应释放、应捕获还是保留给其它合法 hold）；
       ② 拟执行扣减后，同 grant 上**其它正常未结 holds 所需的 `amount_held` 被足额保留**（即扣减后新的 `H` 严格等于剩余正常未结 holds 在该 grant 的剩余 allocation 总和 + 确认保留给其它项的冻结额，绝不少扣别人的 H）；
       ③ 证据明确（非猜测）。
     - 满足前提后开启**修复收口事务**，严格按单调顺序锁：先锁关联 `studio_orders`（若涉及退款单）→ 再锁全部关联 `studio_job_batches`（按 `id ASC`，包括该 hold 关联的非终态 batch）→ 再锁全部涉及 `studio_holds`（按 `id` 排序）→ 再按 `grant_id ASC` 锁 `studio_grants` → 最后锁 `studio_hold_allocations`（按 `(hold_id, grant_id)` 排序）：
       1. 在持全部锁下重算并再次断言上述①②③成立（锁内最新状态复核，不复用锁前计算结果）；
       2. 同一事务内精确更新 `studio_grants`（释放可释放部分到可用，即 `H -= rel_i`；若证据表明部分已真实交付需捕获则 `U += cap_i, H -= cap_i`）、按证据更新涉及 hold 的 `allocations`（把本 hold 的 allocation 更新至真实已分配值使 `captured+released=reserved`；对其它未涉及的正常 hold 的 allocations 绝不改动）、写入平衡分录：
          - 释放分录：`entry_type='repair_release'`、`(delta_available=+rel_i, 0, 0)`、`idempotency_key = 'repair_move:' + repair_id + ':' + grantID + ':release'`；
          - 捕获分录（若同 grant 同次修复既有捕获又有释放也互不碰撞，因为键里含 `entry_type`）：`entry_type='repair_capture'`、`(delta_available=0, delta_used=+cap_i, delta_revoked=0)`、`idempotency_key = 'repair_move:' + repair_id + ':' + grantID + ':capture'`。
          验证：`repair_release` 分录 `(+r,0,0)` 与 `repair_capture` 分录 `(0,+c,0)` 代入重放公式分别得到 `ΔH=-r` 和 `ΔU=+c, ΔH=-c`，与实际桶变化完全一致。
       3. **有关联非终态 batch 时在同一事务按证据收口 batch 并清除旧发布资格**：将关联 `status NOT IN ('done','error','cancelled')` 的 batch CAS 置为终态（`status='cancelled'` 或 `'error'`、`settled_at = nowDB`、`lease_until=0`、`next_poll_at=0`），保证此后任何 `CommitDelivery` 发布 CAS（要求 `status` 在执行中枚举且 `settled_at IS NULL`）永远无法再发布这批产物（清除发布资格），已存在的 `quarantined` 占位资产继续保持不可读；
       4. 关闭修复对象：将目标 `studio_holds` 更新为终态（`status='released'` 或 `'settled'`、`settled_at=nowDB`、`repair_pending = ?` 绑定 `false`、`settle_seq` 不变因为修复键独立）；写入**唯一完成事件分录** `entry_type='ledger_repair_done'`（三列 `delta_*` 全 0，`idempotency_key='ledger_repair_done:'+repair_id` 唯一索引保证只插入一次）；
       5. **结案与解冻在同一组 `grant` 锁下复核**：在本事务（或需要同时锁 `studio_orders` 时在已按 `orders → grants` 顺序锁好的同一事务内）调用 `maybeReleaseReserveBlockTx` 重新检查三条件（其中未结修复判定为：不存在以该 grant 为受影响 grant 的未结 `ledger_repair_open`——本项 `ledger_repair_done:<repair_id>` 刚在同一事务插入，查询已排除本项——且不存在 `repair_pending=true` 的关联 hold；同时无活动退款且无 `open` 争议），满足则复位 `reserve_blocked=false`。
     - **修复后的自动恢复**：
       - 退款事务 B 下一轮自动看到相关 H 已平、未结修复消失而继续推进；
       - 处于 `dispute_meta_json.lock_phase = 'repair_wait'` 的争议：争议收口 worker 每轮检查该争议记录的**全部关联 `repair_ids`**（`dispute_meta_json` 存 `repair_ids` 数组，不是单个——一次异常可能同时涉及多个修复项），**只有当这些关联未结修复全部存在对应的 `ledger_repair_done:<repair_id>` 完成记录后**，才把 `lock_phase` 从 `'repair_wait'` 更新回 `'pending'` 重算（不再只看单个 repair_id）。
   - **验收断言**：① 常规到期扫描（`repair_pending=false`）在分流后不返回已分流 hold；② 修复 worker 处理后未结修复计数（`repair_open` 无对应 `ledger_repair_done` + `repair_pending=true` hold 数）归零，且分录重放等于当前桶值、`H` 与其它活跃 hold 一致。

## 6. 开发者 API 站（`site_translate` / `site_search`）合同

### 6.1 已核实的代码事实与池约束

- `TokenAuth` 对 `sk-coding-` 全部汇聚到 `authenticateCodingPlanToken`；先查全局 `IsCodingPlanEnabled()`，再查 `GetCodingPlanSubscriptionForToken`（**要求 `subscription.CodingEnabled == true` 且属本人**，不满足返回 403）。
- `resolveSitePoolContextForToken` 对非空 `site_key` 且 `entitlement_version>=1` 的个人非席位池，查询条件只筛 `user_id`、`site_key`、`coding_enabled=1`、`status='active'`、`end_time>now`、`coding_team_seats=0`（**不筛 `window_mode` 与 `entitlement_version>=1` 本身**），并在同站活跃池间回退、合并前缀与费率到 `CachedSitePools`。
- coding Key 鉴权把通用 `token_id` 设为 `0`，消费日志记 `coding_token_id`；模型 Gate `MatchPrefix` 不带 `*` 为精确相等；`enforceCodingPlanModelGate` 在 `Distribute` 选渠预扣前执行；`/v1/tools/search` 模型名为 `"deepseek-search"` 且同样过 Gate。

### 6.2 Key 持久 `scope_class` 与唯一授权闸（选池前先静态检查，按动作分流）

1. **持久身份列**：`coding_plan_tokens` 只增迁移新增 `scope_class` varchar(24) not null default `''`（仅允许 `''` 或 `'site_api'`；其它非空值为未知非法）与 `scope_site_key` varchar(64) not null default `''`。存量行默认 `''`。
2. **模型层单点强制签发与不可变更新**：
   - 所有 `CodingPlanToken` 创建汇聚到 `model.CreateCodingPlanToken(userId, subscriptionId, seatId, name, expiresAt, protocols)`。在该函数**创建事务内**读取目标 `subscription` 与 `userId`：
     - 判断 `subscription.SiteKey` 是否属于内置静态 API 站集合（`'site_translate'`、`'site_search'`）：若属于，**该 Key 只有同时满足以下全部条件才允许签发并强制打 `scope_class='site_api'`、`scope_site_key=subscription.SiteKey`，任一不满足直接返回错误拒绝创建（绝不漏成 `scope_class=''`）**：① 绑定站点当前 `lifecycle == 'active'` 且 `capabilities.developer_api == true`；② `subscription.UserId == userId`（本人池）且 `subscription.SiteKey` 与 `token` 请求归属一致；③ `subscription.CodingEnabled == true`、`EntitlementVersion >= 1`、`WindowMode == WindowModeExempt`、`Status == 'active'` 且 `EndTime > now`、`CodingTeamSeats == 0` 且 `seatId == 0`；④ 请求方传入的 `protocols` 非空且全部是该站允许的协议子集（如翻译站仅允许 `openai_chat`）。
     - 若 `subscription.SiteKey` 不属于静态 API 站集合：写 `scope_class = ''`、`scope_site_key = ''`（普通 Coding Key）。
   - 模型层更新 `CodingPlanToken` 的 SQL UPDATE 字段白名单严格只含 `name`、`expires_at`、`status`、`revoked_at`、`last_used_at`、`version` 等允许字段，**绝不包含 `scope_class`、`scope_site_key`、`user_subscription_id`**。
   - **存量 Key 盘点与回填（启用统一授权闸前的强制前置迁移步骤）**：阶段 1/2 新代码部署启用闸的同时执行一次幂等迁移任务：查询所有 `coding_plan_tokens` 关联 `user_subscriptions.site_key IN ('site_translate','site_search')` 的 Key——由于上线前实测 `api_keys=0` 且 API 站尚未发 Key，预期数量为 0；若盘点发现任何非零存量行，对满足上述全部合格条件者回填 `scope_class='site_api', scope_site_key=<其池site_key>`，对不满足者**直接置 `status='revoked'` 停用**（写迁移审计日志）。启用授权前断言「不存在绑定 API 站池但 `scope_class != 'site_api'` 的 active Key」，测试中也固定该不变量。
3. **统一授权闸三段执行（`authenticateCodingPlanToken` 内）**：
   - **第 ① 段（在 `GetCodingPlanSubscriptionForToken` 选池解析之前）**——`token` 查库与 `acceptCodingPlanTokenStatus` 后立即执行：
     - `token.ScopeClass != "" && token.ScopeClass != "site_api"` → 立即 403 `SITE_KEY_SCOPE_INVALID` 并 `c.Abort()`（未知非空 scope 拒绝）。
     - `token.ScopeClass == "site_api"`：
       - 静态与生效配置检查：`ScopeSiteKey` 非空且存在于静态表 `BuiltinAPIAllowedScope`、当前站点注册表存在该站、生效 Manifest `lifecycle == 'active'` 且 `capabilities.developer_api == true`；**任一不满足立即 403 `SITE_KEY_SCOPE_CLOSED` 并中止**（在选池前执行，全 Host 一致，含 `/v1/models`）。
       - 路径入口检查：`c.Request.URL.Path` 必须是已登记接受 Coding Key 的路由（模型/工具 API 与 `/v1/models`），非已登记入口返回 403。
       - **Host 与绑定站归属核对（消除 §3.2 冲突）**：若当前请求 Host 属于工作台 `studio` Host：要求该工作台 Host 的 canonical `site_key` **等于 `token.ScopeSiteKey`**（不相等返回 403 `SITE_KEY_HOST_MISMATCH`；普通 `scope_class=''` Key 到达此处若 Host 为工作台 `studio` Host 则一律返回 403 `SITE_KEY_SCOPE_FORBIDDEN`——在①段开头对 `scope_class==''` 也加一句判断：`if token.ScopeClass == "" && isStudioSurfaceHost(c) { abort 403; return }`，保证普通 Key 在工作台 Host 的 `/v1/*` 任何路径都拒绝）。若当前请求 Host 为主站 `full` 或 `coding_compat` 已登记入口：不做 Host==绑定站限制，继续按绑定站静态规则授权。
       - **`GET /v1/models` 只读独立分流**：若方法为 GET 且路径为 `/v1/models`，此处校验 `token.Protocols` 非空且均为合法已知协议（不需要查池、不查余额），通过后直接返回（或写入过滤标记放行到模型列表 handler，用中间件包装 JSON 响应把 `data` 过滤为 `BuiltinAPIAllowedScope` 声明模型 ∩ 网关上架模型的交集并按 `Protocols` 过滤）——**严禁走到后面②段的选池和余额检查**。
   - **第 ② 段（仅业务执行请求：选池与合格池收窄）**：对非 `/v1/models` 的请求，执行 `model.GetCodingPlanSubscriptionForToken`（若报错对 `site_api` 返回 403），然后本守卫**忽略其默认回退选择**，直接 SQL 查询 `token.UserId` 在 `token.ScopeSiteKey` 下满足 `coding_enabled=true AND window_mode='exempt' AND entitlement_version>=1 AND status='active' AND end_time>now AND coding_team_seats=0` 的同站池集合，按池优先级与预估成本可覆盖性选出本次实际扣费池 `chosenPool`（无合格可用池返回 403 `SITE_KEY_POOL_UNAVAILABLE`），覆写 `CodingPlanSubscriptionContextKey` 与 `CachedSitePools`（仅含该合格池子集）并重算冻结 `TieredBillingSnapshot` 费率快照，断言 `chosenPool.SiteKey == token.ScopeSiteKey`；套餐 `AllowWalletOverflow` 恒 false，全程禁止钱包溢出与其它站池回退。
   - **第 ③ 段（仅业务执行请求：路由/模型/协议精确校验）**：校验 `(method, c.FullPath(), 规范化模型名)` 精确命中 `BuiltinAPIAllowedScope`（`site_translate`：`POST /v1/chat/completions` + 静态精确模型名列表，`site_search`：`POST /v1/tools/search` + 精确 `"deepseek-search"`）且推导出的协议标识（`openai_chat`/`tools_search`）在 `token.Protocols` 内，不符返回 403 `SITE_KEY_SCOPE_FORBIDDEN`；后续网关原生 `enforceCodingPlanModelGate` 继续执行。
4. **普通 `scope_class=''` Key 在工作台 Host 规则（唯一口径）**：**普通 `scope_class=''` 的 Key 在 11 个工作台 `studio` Host 的 `/v1/*` 路径上一律返回 403 `SITE_KEY_SCOPE_FORBIDDEN`，没有任何白名单例外**。普通 Key 要调模型请使用主站 `apiduo.cn`、`tokenplan.apiduo.cn` 或 `workbuddy.apiduo.cn`（`loopback` 采购请求用普通网关 `sk-*` 且 `Host` 固定 `apiduo.cn`，走 `full` policy 不受影响）。工作台 Host 的 `/v1/*` 仅对符合本站 `scope_site_key` 且通过全部闸的 `site_api` Key 开放。

### 6.3 SKU、端点计费与专项发布门禁

- **API SKU 落库参数**：`site_key = 本站 canonical`、`coding_enabled=true`、`entitlement_version=1`、`pool_kind`（`subscription`/`topup`）、`window_mode='exempt'`、`coding_team_seats=0`、`allow_wallet_overflow = false`、`coding_model_prefixes` 写**精确模型名 JSON 数组（不带 `*`，全站 SKU 统一集合避免合并放大）**、非零 `coding_rpm_limit` 与 `coding_concurrency_limit`、`coding_window_5h_quota` 和 `coding_window_week_quota` 设为 `1<<40` 哨兵。套餐详情与文档明确标注「豁免 5h/7d 滚动窗口，按量扣积分，受 RPM/并发上限约束」。
- **翻译计费**：`POST /v1/chat/completions` 走 `SiteCreditExpressionForRate` token 计费（`BillingUnitToken`），冻结费率来自池 `CodingModelRates`（购买时 `snapshotModelRatesForPlanJSON` 从站点费率表冻结）。禁用 `task_usage`/`u("src_char")`/`fixed()` 混用。展示积分 = `quota / Q`（`Q = QuotaPerCredit`，整数 `quota` 用 `common.QuotaRound` 先确定，再由服务端统一函数格式化）。
- **搜索计费（唯一分支）**：`POST /v1/tools/search` 按 HTTP `fixed()` 请求价（`BillingUnit='request'`）结算。每次实扣内部 `quota` = 网关计费 session 算出的 `priceData.Quota`（`fixed()` USD 价经网关既有换算得到），消耗积分 = `actualQuota / Q`。前台 `priceHint` 由服务端读取**同一个价格解析函数**计算后返回（前端不写死价格）。
  - **发布门禁**：必须实测确认 `tools.search` 的 `fixed()` 价格解析优先级（`pkg/endpoint` `Spec.Price` 种子价 vs 后台模型定价），实测「成功一次后 `logs.quota`、站点池 `amount_used` 增量与前台展示积分一致；失败全额退回池；无窗口桶写入；`users.quota` 零变化」。**未通过前 `site_search` 的 `developer_api=false`、SKU 停售、Key 签发关闭，任何 Host 下 `site_search` Key 统一返回 403 `SITE_KEY_SCOPE_CLOSED`**（网页工作台版搜索用本站 `multi_unit_ledger` 账本不受影响）。
- **RPM 与并发验收门禁**：验证豁免窗口池请求经过统一准入 `acquireCodingPlanAdmission`（或等价频控）且 `CodingRPMLimit`/`CodingConcurrencyLimit` 独立生效。实测 `coding_rpm_limit=30` 第 31 次 429、`coding_concurrency_limit=3` 第 4 个并发被拒，请求完成/断连后租约正确释放。若实测有路径绕过，在站点池准入钩子补齐后才允许开启。
- **首发关闭**：按源字符套餐、AI 快答对外收费编排、跨池抵扣、带 5h/7d 窗口的 API 套餐。

### 6.4 开发者控制台接口（`StudioSessionAuth`，PAT `accessTokenSessionRule`）

- `GET /overview`、`GET /logs`：`developer_api=true` 且 `write_gate='open'` 时开放；先从 `coding_plan_tokens` 查 `user_id=当前用户` 且关联 `user_subscriptions.site_key=当前站` 的 Key ID 列表，日志查询强制 `WHERE user_id=? AND coding_token_id IN (<ids>)`（无 Key 直接返回空集，分页 `limit<=100`）。
- `GET /keys`：只返回 `id/name/status/created_at/expires_at/last_used_at`（不回显 Key 字符串或前缀片段）。
- `POST /keys`：仅 `developer_api=true` 且 `write_gate='open'` 且本人持有本站合格池；参数 `name`（≤64）、`user_subscription_id`（可选，默认解析本人本站当前合格池；指定则校验属于本人且满足全部合格池条件）→ 调 `model.CreateCodingPlanToken`（模型层自动打 `scope_class='site_api'`），`protocols` 由服务端固定传本站允许协议列表（如 `['openai_chat']`），明文 Key 仅本次响应返回一次且不写日志。
- `DELETE /keys/:id`：校验 Token 属本人且其绑定池 `site_key == 本站` 后调吊销函数置 `status='revoked'`。

---

## 7. HTTP 接口、前端 SPA、支付与权限

### 7.1 前端架构（并入网关 `web/src/features/studio`）

- 使用单一 `web/dist`（`main.go` 已 `//go:embed web/dist`，**不改 `main.go` embed、`Dockerfile` 构建结构、`router/web-router.go`**）。工作台组件迁入 `web/src/features/studio/` 并全部 `React.lazy` 分包（运行时 npm 依赖已核对 0 缺口，不需新增 `dependencies`）。组件分发只按 `StudioComponentKey` 映射懒加载组件，不出现站点 ID 分支。
- 路由跳转改 TanStack Router `useNavigate`/`Link`（新增自有 `web/src/routes/studio-workbench.tsx` 等文件，不占上游路由文件标记块）。
- API 请求统一收口到 `web/src/features/studio/api/client.ts`：base 固定 `/api/apiduo`，只调用 `/api/apiduo/site-context` 与 `/api/apiduo/studio/*`（及主站后台 `/api/apiduo/admin/sites/*`）。移除 BFF 的 `X-Studio-Auth`、`studio_sid`、`?siteId=` 参数（`site_key` 由服务端从 Host 判定，前端不传 `siteId` 改归属）。不再调 `/api/status`、`/api/user/*`（工作台 Host）。
- **登录态（工作台 Host）**：只调用 `/api/apiduo/studio/auth/*`（`password-login`/`verify-login`/`refresh`/`logout`/`me`），登录弹窗/页在工作台 Host 上渲染本站品牌并支持 `challenge` 二次验证输入。登录回跳只允许本站 `routing` 内相对路径。`tokenplan`/`workbuddy` Host 保持原生登录流程。
- **路由守卫泛化**：`tokenplan`/`workbuddy`（`coding_compat`）可达路由 = 现有 `surface.ts` 白名单 ∪ `Manifest.routing` 声明的额外允许路由（保证 `tokenplan` 可达路由**只增不减**）；工作台 `studio` Host 使用 `Manifest.routing.allowedRoutes` + `path_map`（不含 `admin`）。通用认证/法务/安全设置页在 Manifest 外按公共白名单放行。
- **i18n**：文案统一进 `web/src/i18n/apiduo/{en,zh,zh-TW,fr,ru,ja,vi}.json`（en 为 key，7 语键齐，`useMcpCopy` 自动 `mcp.` 前缀的约定保持一致）。
- **性能与缓存隔离**：主站入口 JS chunk 构建体积增幅 < 2%（CI 门禁）；Query cache 与 store 键含 `site_key`；退出或切换账号时执行 `queryClient.clear()` 并清理本地用户态缓存，写 E2E 测试断言旧账号私有数据在界面与内存均不可见。
- **管理工作台**：统一在主站 `https://apiduo.cn` 运营后台（`AdminConsolePage` 按下拉选择的 `:site_key` 调 `/api/apiduo/admin/sites/:site_key/*`，操作高敏功能时弹出密码/2FA 获取 `X-Security-Proof`）。工作台 `allowedRoutes` 不含 `admin`，工作台域名访问 `/admin` 返回 404。原 BFF `STUDIO_ADMIN_TOKEN`/`x-studio-admin` 彻底废弃。

### 7.2 工作台 API 表（`/api/apiduo/studio/*`，注册进 `apiduoModules`）

路由在 `router/apiduo_studio_routes.go` 注册（经 `apiduoModules` 切片挂接，不动 `router/api-router.go`）；PAT 规则在 `middleware/apiduo_studio_routes.go` `init()` 中逐 `(method, fullPath)` 精确声明。非 GET 请求的 Origin 校验统一由 `SiteAccessGuard` 执行（**不挂载依赖全局 `SessionCookieTrustedURLs` 的 `SessionCookieOriginGuard`**——因为全局可信源只含主站/tokenplan/workbuddy，挂上会误杀工作台会话路由）：`SiteAccessGuard` 对 `studio` Host 的所有非 GET/HEAD/OPTIONS 请求（除支付回调与 `sk-coding-*` API 请求外）强制校验 `Origin` 严格等于服务端解析出的**本站 canonical `public_origin`**（`https://<规范化Host>`，缺失/`null`/兄弟域一律 403 `SITE_ORIGIN_FORBIDDEN`）；原生 Passport 路由继续使用其原生可信 Origin 列表。

| 方法 | 精确 Path 模板 | 鉴权与 PAT 规则 | 说明 |
|---|---|---|---|
| GET | `/api/apiduo/site-context`（既有扩展） | 匿名只读；PAT `accessTokenAnyRule`（既有） | 返回 `PublicManifestView` + 公开公告 + 前端启动所需通用版本字段；未命中站点 `site_key=null` |
| POST | `/api/apiduo/studio/auth/password-login` | 匿名（精确本站 `Origin`）+ `CriticalRateLimit`；PAT `accessTokenSessionRule` | 见 §3.1 |
| POST | `/api/apiduo/studio/auth/verify-login` | 匿名（精确本站 `Origin`）+ `CriticalRateLimit`；PAT `accessTokenSessionRule` | MFA flow 完成（三级 scope + 密码策略复核），仅发本站凭据 |
| POST | `/api/apiduo/studio/auth/refresh` | `__Host-studio_refresh` Cookie + 精确本站 `Origin` + `CriticalRateLimit`；PAT `accessTokenSessionRule` | 先验 `LoginMethod` 再旋转 |
| POST | `/api/apiduo/studio/auth/logout` | Cookie + 精确本站 `Origin`；PAT `accessTokenSessionRule` | 只撤本站会话并清本站 Cookie |
| GET | `/api/apiduo/studio/auth/me` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 当前用户信息 |
| GET | `/api/apiduo/studio/ledger/summary` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 按 `(unit_code, pool_tier)` 分组返回，绝不跨量纲相加 |
| GET | `/api/apiduo/studio/plans` | 匿名只读；PAT `accessTokenAnyRule` | `PlanResolver` 从唯一真源读，附 `price_revision` |
| GET | `/api/apiduo/studio/models` | 匿名只读；PAT `accessTokenAnyRule` | 模态与上架过滤后的目录与同源 `priceHint` |
| GET | `/api/apiduo/studio/announcements` | 匿名只读；PAT `accessTokenAnyRule` | 只返回本站公告 |
| POST | `/api/apiduo/studio/jobs` | `StudioSessionAuth`；PAT `accessTokenSessionRule`；`CriticalRateLimit` | 强制模态白名单、剥离 `pointCostOverride`/`__chainSteps`、需 `Idempotency-Key` 与 `expected_price_revision`（价格高于前端确认价且 revision 变化返回 409） |
| GET | `/api/apiduo/studio/jobs` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 强制 `site_key`+`user_id` 过滤 |
| GET | `/api/apiduo/studio/jobs/:job_id` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 非本人返回 404 |
| POST | `/api/apiduo/studio/jobs/:job_id/cancel` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | §5.3 取消流程 |
| GET | `/api/apiduo/studio/assets/:id` | 私有需本人 `StudioSessionAuth`（PAT `accessTokenSessionRule`）；公开按 §4.3 | Range 支持，`site_key` + 已结算交付校验 |
| POST | `/api/apiduo/studio/assets/upload` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | `write_gate='open'` 才允许；写 `studio_assets`（`private`） |
| POST | `/api/apiduo/studio/plans/redeem` | `StudioSessionAuth`；PAT `accessTokenSessionRule`；`CriticalRateLimit` | `write_gate='open'`；卡密哈希 CAS + 同事务 `GrantTx` |
| POST | `/api/apiduo/studio/pay/order` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | `purchase && online_pay && write_gate=='open'`；校验 `expected_sku_revision` |
| GET | `/api/apiduo/studio/pay/order/:trade_no` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 强制本人订单 |
| GET/POST/PUT/DELETE | `/api/apiduo/studio/canvas/projects` 及 `/:id`（PUT/DELETE/GET 参数形式精确对应） | `StudioSessionAuth`；PAT `accessTokenSessionRule`；`capabilities.canvas` | `write_gate='open'` 才允许写；全部强制 `site_key`+`user_id`；PUT 带 `expected_revision` |
| POST | `/api/apiduo/studio/waitlist` | 匿名（精确本站 `Origin`）+ Redis IP 限流；PAT `accessTokenSessionRule` | `capabilities.waitlist`；邮箱加密 + HMAC 盲索引去重 |
| GET | `/api/apiduo/studio/developer/overview`、`/logs` | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 见 §6.4 |
| GET/POST/DELETE | `/api/apiduo/studio/developer/keys` 及 `/keys/:id`（按 method 精确声明） | `StudioSessionAuth`；PAT `accessTokenSessionRule` | 见 §6.4；写需 `write_gate='open'` |
| GET、POST | `/api/apiduo/studio/pay/notify`（同时注册 GET 与 POST） | 支付验签通道（无会话、豁免 Origin，强制回调主域 Host） | 见 §7.3-B |

### 7.3 支付、退款与争议

**A. 下单（`POST /api/apiduo/studio/pay/order`）**：
- 校验 `capabilities.purchase && capabilities.online_pay`、`write_gate`（订单站与 `crossGifts` 全部目标赠送站均为 `'open'`）与 `expected_sku_revision`（不一致 409 `PRICE_CHANGED`）。
- 取签名 client `client := GetEpayClient()`（非 nil），**同时从 `client.Config` 计算并冻结 `merchant_id = client.Config.PartnerID` 和 `epay_config_version`（`PayAddress`、签名方式与密钥/公钥指纹的哈希前 16 位）**；将两值写入 `studio_orders`（`status='pending'`、`channel_trade_no=NULL`）提交落库后，才向用户提供 `client.Purchase` 生成的支付参数。
- `NotifyUrl` 固定 `url.Parse(strings.TrimRight(system_setting.ServerAddress, "/") + "/api/apiduo/studio/pay/notify")`；`ReturnUrl` 为该站 `PublicOrigin + routing.path_map["console"]`（仅展示回跳，不作发货依据）。`ServiceTradeNo` 用 `trade_no`。

**B. 支付回调（专用 `/api/apiduo/studio/pay/notify`，同时支持 GET 与 POST）**：
- 挂 64KB body 上限，不挂 Cookie/CSRF 中间件；强制 `c.Request.Host` 属于主站回调域白名单，否则返回纯文本 `"fail"`。
- 参数解析与网关 `EpayNotify` 完全一致（GET 读 `URL.Query()`，POST 读 `PostForm`）。
- **验签与核对顺序**：
  1. `isEpayWebhookEnabled()` 开启；用未受信的 `params["out_trade_no"]` 只读查 `studio_orders` 候选行（查不到/为空返回 `"fail"`）。
  2. 按订单冻结的 `merchant_id` 与 `epay_config_version` 从验签配置环（当前配置 + 按换密钥政策保留的旧配置）选择 `*epay.Client`（要求 `client.Config.PartnerID == order.MerchantID`），找不到返回 `"fail"`。
  3. `verifyInfo, err := client.Verify(params)` 必须 `err == nil && verifyInfo.VerifyStatus`；`params["pid"] == order.MerchantID`；`params["money"]` 用 `decimal` 解析转分精确等于 `order.AmountFen`（单币种 CNY）。
  4. **验签后的平台交易号 `params["trade_no"]` 必须是非空字符串（`strings.TrimSpace(params["trade_no"]) != ""`）**；为空直接 `"fail"`。记 `verifiedChannelTxn = strings.TrimSpace(params["trade_no"])`、`paidFen` = 精确分值。
  5. **统一已履约判定函数 `isAlreadyFulfilledCallback(order, verifiedChannelTxn string, paidFen int64) bool`**（锁外与锁内调用**同一个函数、同一组参数**）：返回 `order.Status != "pending" && order.ChannelTradeNo != nil && *order.ChannelTradeNo != "" && *order.ChannelTradeNo == verifiedChannelTxn && order.AmountFen == paidFen`。
     - 锁外若 `isAlreadyFulfilledCallback` 为 true → 直接返回 `"success"`。
     - 若 `verifyInfo.TradeStatus != epay.StatusTradeSuccess` → 返回 `"success"`（确认收到非成功事件，不发货）。
  6. **履约事务 `FulfillPaidOrder`**（锁顺序先站点后订单，且**先锁订单判定已履约再做写闸拒绝**）：
     - 按字典序锁订单站与全部赠送站对应的 `studio_sites` 行（只读记录当前 `write_gate` 状态，此时**不立即因 `write_gate=='closed'` 退出**）；
     - 再 `FOR UPDATE` 锁 `studio_orders` 订单行 → **第一动作在锁内调用同一个 `isAlreadyFulfilledCallback(order, verifiedChannelTxn, paidFen)`**：若命中返回 true，直接提交只读事务并应答 `"success"`（即使此时站点已处于维护/closed 状态也不影响已履约订单的幂等确认，绝不误返回 `"fail"`！）；
     - 未命中已履约判定 → 要求 `order.Status == "pending"` 且订单冻结站与全部赠送站当前 `write_gate` 均为 `'open'`（新履约才执行写闸拒绝，不满足返回错误让支付平台稍后重试或告警）→ 执行 `WHERE id=? AND status='pending'` CAS 更新 `status='success'`、`channel_trade_no=verifiedChannelTxn`、`paid_at`（同时校验 `uq_so_channel_trade` 无其它订单占用同一 `verifiedChannelTxn`）→ 同事务 `GrantTx` 按快照发 `unitQuotas`/`pointPacks` 及 `crossGifts`（全部发到 `order.user_id` 对应站）→ 提交后写纯文本 `"success"`。任何错误写 `"fail"`。
- **换密钥规则**：换密钥前先关 `onlinePay` 停新单，按渠道核实旧配置下全部订单（含待付款）、退款与争议终态；仍可能收到旧通知时保留旧验签配置环至法定争议期结束。本地 `pending` TTL 不视为未收款证明。

**C. 退款与争议状态机（唯一执行合同：执行方式终身冻结、线下领取权与取消互斥、逐量纲精确缺口）**

**C-0. 冻结执行方式与凭证唯一约束**：
- `refund_exec_mode` 在**事务 A 冻结**为 `'channel'` 或 `'offline'`（默认 `'offline'`）后，**直到该操作退役前任何接口和代码都不得修改它的值**（删除「未进入 `refunding` 前改方式」等一切在途改方式表述）。
- **`'offline'`（人工线下退款，首期唯一开启方式）**：无任何自动发送者，但人工线下转账与人工取消之间同样存在人工窗口，故采用**线下执行权领取闸**：Root 准备线下转账前必须先调 `POST .../refund/claim-offline`（§7.4 新增明确接口，Proof 绑定 `{site_key, trade_no, active_refund_op_id, action:'claim_offline'}`）**在订单锁内把该操作登记为「已领取线下执行权」并将 `status` 从 `'refund_pending'` CAS 推进到 `'refunding'`**（同时写 `refund_send_token = 随机UUID` 持久记录领取令牌）。一旦进入 `'refunding'`，**`refund/cancel` 一律返回 409 拒绝取消**！Root 完成线下转账后，凭真实银行/平台转账凭证调用 `refund/confirm` 走成功终结；若线下确认不可再执行（如银行原路退回失败终态凭证）则凭可核验不可执行结果走失败终结（保持归属移交规则）。
- **`'channel'`（自动渠道退款，首期关闭，实测渠道支持幂等 `out_refund_no` 与官方不可逆终态查单后才开启）**：
  - 自动发送器只领取 `'refund_pending'` 且 `refund_exec_mode = 'channel'` 的订单，用同一订单锁 CAS `refund_pending → refunding`（递增 `submit_attempt_count`、写 `refund_send_token`）领取唯一发送资格后提交再调用渠道接口（15s 超时）。
  - **进入 `'refunding'` 后 `refund/cancel` 一律 409**（和 offline 领取后完全一样：只有未领取发送权的 `'refund_freezing'`/`'refund_pending'` 才可取消）。失败终结（结束活动退款阶段）只接受**渠道官方查单返回的明确不可逆失败终态**（匹配冻结商户号、原渠道交易/退款请求号 `out_refund_no`、币种和金额——`out_refund_no` 是该操作不可复用的终态单号，一旦官方终态失败便不可能再成功打款）；渠道无单、处理中、超时一律保持 `'refunding'` 原操作和 `V` 不动并继续对账，绝不取消重开。

**C-1. 统一字段、阶段与解冻唯一入口**：
- `lock_phase`（存于 `dispute_meta_json.lock_phase`）唯一允许 4 个值：**`'pending'`、`'locked'`、`'repair_wait'`、`'closed'`**。修复完成恢复：争议遇到关联未结修复时把 `lock_phase` 置为 `'repair_wait'` 并在 `dispute_meta_json.repair_ids` 记录全部关联修复 ID 数组；争议 worker 每轮检查 `repair_ids` 中**全部** ID 均已有 `ledger_repair_done:<repair_id>` 完成分录后才将 `lock_phase` 置回 `'pending'` 重算。所有关闭分支原子写 `lock_phase = 'closed'`、`dispute_locked_grants_json = '[]'`、`dispute_external_id = NULL`。
- `dispute_locked_grants_json` 只记录本争议**当前实际持有的未核销 V**（由同事务实际 `V` 增加或同事务移交且未核销的 V 构成；在订单锁内合并移交后**一律把 `lock_phase` 置回 `'pending'` 重算目标**，不在移交旧值上叠加不清算的估算值——重算逻辑按 `remainingQty[unit]` 扣除实持 V 后补增量，天然不会多锁）。
- `maybeReleaseReserveBlockTx(tx, orderID, grants)`（唯一可写 `reserve_blocked=false` 的函数）：在持有相关 `studio_grants` 锁（若调用方还持有 `studio_orders` 锁则顺序须为 `orders → grants`）下复核三条件 AND：① `order.active_refund_op_id IS NULL`；② `order.dispute_status != 'open'`；③ 无关联未结修复冻结（无 `repair_pending=true` 的关联 holds，且这些 grant 不出现在任何无 `ledger_repair_done:<repair_id>` 完成分录的 `ledger_repair_open` 台账 `grant_ids` 中）。三项全满足才写 `reserve_blocked = ?`（绑定 `false`）。需要订单锁的解冻统一放在已按 `orders → grants` 顺序锁好两者的业务/修复事务内执行（若只有 grant 锁则新开按 `orders → grants` 排序的事务执行解冻）。

**C-2. 发起主动退款（事务 A）**：
- 参数 `{client_request_id, refund_mode('proportional'|'full_compensated'), exec_mode('offline'|'channel', 默认 'offline')}`。Proof Context 绑定 `{site_key, trade_no, client_request_id, refund_mode, exec_mode, max_refund_amount_fen}`。
- 锁订单行 `FOR UPDATE`：历史 `client_request_id` 命中按摘要核对幂等返回；已有活动 `active_refund_op_id`（同键幂等返回，否则 409）；`dispute_status == 'open'` 返回 409 `DISPUTE_OPEN`；要求 `status == 'success'` 且 `0 < max_refund_amount_fen <= order.AmountFen` 且 `exec_mode` 合法（`exec_mode='channel'` 还需该站 channel 门禁已开，否则强制 `'offline'` 或拒绝——**事务 A 内一旦决定即写入冻结不再改**）。
- CAS 写：`status='refund_freezing'`、`active_refund_op_id=opID`、`refund_exec_mode`、`refund_client_request_id`、`refund_request_sha256`、`refund_mode`、`refund_authorized_max_fen=max_refund_amount_fen`、`refund_amount_fen=0`、`submit_attempt_count=0`，将本订单发放（含跨站赠送）grants 设 `reserve_blocked=true`（参数绑定），`refund_shortfall_json` 写 `{"op_id":opID,"grant_ids":[...],"locked_grants":[],"repair_waiting":false}`。提交事务 A。

**C-3. 事务 B（预检到期含双截止、锁序单调、修复合并保留原 JSON）**：
- 后台每 5s 扫描 `status='refund_freezing' AND active_refund_op_id IS NOT NULL`：
  1. **无锁预检**：按订单 `grant_ids` 查关联 `status='reserved'` 的 holds：
     - 存在 `repair_pending=true` 或关联 `ledger_repair_open` 未结台账 → 返回等修复完成后自动恢复；
     - 存在**硬截止（`max_settle_at`）或取消截止（`cancel_deadline`）已到**的 `reserved` hold → 结束预检（当前未开事务无锁），调用独立清扫事务处理（清扫内部自己按 `orders → batches → holds → grants` 顺序锁行），返回等下轮；
     - 存在未到期活跃 `reserved` hold → 返回等下轮。
  2. **事务 B（按 `orders(2) → holds(4) → grants(5)` 单调递增锁序加锁）**：锁订单断言 `status == 'refund_freezing' AND active_refund_op_id == opID` → 锁关联 holds → 按 `id ASC` 锁 `grants` → 锁后复查无未结 `reserved` holds，并核对各 grant `H == Σ(全部未结 reserved holds 剩余)`：
     - 若遇孤儿 H（`H > 0` 或 H 与 allocations 不守恒）→ **回滚事务 B**，在不持任何锁的新事务中**先锁 `studio_orders`（第 2 层）复核 `status='refund_freezing' AND active_refund_op_id=opID` 仍成立 → 再锁相关 `studio_grants`（第 5 层）**，合并更新 `refund_shortfall_json`（**用 JSON 合并保留原 `op_id`、`grant_ids`、已有 `locked_grants` 等全部字段，只把 `"repair_waiting"` 字段置 `true`**），并在同一组 grant 锁下登记（或复用未结）`ledger_repair_open` 修复项（`extra_json` 存 `{repair_id, grant_ids}`），设 `reserve_blocked = ?`（`true`）。提交后返回，待修复完成由下一轮事务 B 自动恢复。
     - 正常 `H == 0`：计算每行 `v_i = min(授权可收回上限_i, T_i - U_i - H_i - V_i)` 执行条件 UPDATE（`reserve_blocked = ?` 绑 `true`、`amount_held = 0`、`T-U-V >= v_i`）锁入 `V`；按 `refund_mode` 算 `actual_refund_fen`：
       - `proportional`：要求单 `unit_code`（设该订单 SKU 原始发放总面值为 `S_total`、本次收回面值为 `Σv_i`），**计算采用精确有理数判断实退值与上限，现金实退分值向下取整到分** `actual_refund_fen = floor(order.AmountFen * Σv_i / S_total)`；
       - `full_compensated`：`actual_refund_fen = min(order.refund_authorized_max_fen, order.AmountFen)`。
     - 若多量纲比例、`actual_refund_fen <= 0` 或 `actual_refund_fen > order.refund_authorized_max_fen` → **回滚事务 B**，在新事务中调 `terminateActiveRefundTx(outcome="failed", reasonCode=对应原因码, voucher="")` 终结本次活动（持久记录 `reason_code`），不重开同键死循环。
     - 正常则写 `refund_lock` 分录、把 `locked_grants` 合并写入 `refund_shortfall_json`（保留 `grant_ids`），CAS 更新 `status='refund_pending', refund_amount_fen=actual_refund_fen`（`WHERE id=? AND status='refund_freezing' AND active_refund_op_id=?`）。提交事务 B。

**C-4. 取消、领取线下执行权、人工确认与官方成功/失败互斥**：
- 所有取消与领取（`refund/cancel`、`refund/claim-offline`、自动发送器领取 `refund_pending → refunding`）**都在同一订单行锁（`FOR UPDATE`）及匹配 `active_refund_op_id` 条件下执行 CAS**，因此严格互斥（取消先提交则发送者/领取者拿不到 `refund_pending` 条件；领取先提交则取消立即被拒）：
  - `'channel'`：仅 `refund_freezing`/`refund_pending`（未领取发送权）可取消；进入 `'refunding'` 后取消一律 409。`channel` 的自动失败终结只接受**匹配冻结商户、原渠道交易/退款操作号与币种的官方不可逆失败终态凭证**（由后台查单核对或 Root 提交官方失败凭证后服务端官方查单复核），渠道无单、处理中、超时保留原操作与 V。
  - `'offline'`：仅 `'refund_freezing'`/`'refund_pending'`（**尚未领取线下执行权**）可取消（参数绑定 `refund_exec_mode='offline'`）；`refund/claim-offline` 在订单锁内将 `status` CAS `'refund_pending' → 'refunding'` 并写 `refund_send_token`；进入 `'refunding'`（已领取线下执行权）后取消一律返回 409！
- **成功终结 `outcome == 'refunded'`（自动与人工共用统一前置）**：
  - `terminateActiveRefundTx` 中仅接受 `status IN ('refund_pending', 'refunding')`（不允许 `'refund_freezing'`）；并要求 `refund_amount_fen > 0`、`refund_authorized_max_fen > 0`、`refund_amount_fen <= refund_authorized_max_fen`、`locked_grants` 非空、凭证非空；
  - 凭证与执行方式匹配校验：对 `'offline'`（仅限已在 `refunding` 领取了线下执行权的单，凭 `refund_send_token` 非空与 Root 提交的实转凭证 `voucher`）：要求凭证非空且 `refund_voucher_uid`（`'off:' + 规范化流水号 + ':' + 实退分值`）在订单锁内查询**未被任何其它订单占用**，在终结同一事务写入 `refund_voucher_uid` 靠 `uq_so_refund_voucher_uid` 跨订单串行化唯一约束兜底（冲突则整事务回滚拒绝）；对 `'channel'`（无论自动回调确认还是人工确认）：必须核对**官方成功结果匹配该操作**（冻结商户 `pid`、原退款操作号 `out_refund_no`、渠道官方退款交易号、实退金额 `refund_amount_fen`、币种），并写 `refund_voucher_uid = 'ch:' + merchant_id + ':' + 官方退款交易号`（同样由唯一索引跨订单串行化占用）。

**C-5. 统一终结函数 `terminateActiveRefundTx(tx, orderID, opID, outcome, reasonCode, voucher)`**：
- 前提：调用者已在 `tx` 内按 `orders → grants` 顺序锁住订单行（后续 grant 按 `id ASC` 锁）。核对 `order.active_refund_op_id == opID` 非空相等，不等直接返回不修改任何数据。
- **`outcome == "refunded"`**：执行 C-4 的成功前置校验（拒绝 `refund_freezing`，校验凭证与 `refund_voucher_uid` 唯一占用写入）→ CAS `status = 'refunded'`，对本操作 `locked_grants` 执行 `U += v, V -= v`（写 `refund_settle` 分录 `(0, +v, -v)`，幂等键 `'refund_settle:' + opID + ':' + grantID`）。
  - 写 `refund_history_json`（`result='refunded'`）、`active_refund_op_id = NULL`、`refund_shortfall_json = '{}'`；
  - **随后处理争议抵扣（在订单锁内）**：若 `dispute_status == 'open'`：按 `uncoveredFen = max(0, order.dispute_channel_net_fen - 已确认现金退款累计额)` 计算（其中 `已确认现金退款累计额` = `refund_history_json` 中所有 `result='refunded'` 的 `refund_amount_fen` 之和——**刚刚已把本次结果追加进 `refund_history_json`，因此 `proportional` 比例退款成功单也按其实退金额计入累计已退现金，绝不会误当整单全退！**）：
    - 若 `uncoveredFen == 0`：释放本争议实际持有的剩余 V（写 `refund_unlock` 分录，幂等键 `'dispute_release_zero:' + currentDisputeID + ':' + grantID`）并原子关闭争议为 ``closed_refunded`（`lock_phase='closed'`、清归属、归档 `dispute_history_json`）；
    - 若 `uncoveredFen > 0`：**保持 `dispute_status = 'open'`**，把 `dispute_meta_json.lock_phase` 写为 **`'pending'`**（无论之前是 `pending` 还是 `locked`，统一回 `pending` 重算目标并补差额；不把未锁差额写进 `dispute_locked_grants_json`）。
  - 调用 `maybeReleaseReserveBlockTx`（因仍有 open 争议时保持 `reserve_blocked=true`）。
- **`outcome == "failed"`**：CAS `status = 'success'` 并写 `refund_reason_code`：
  - 若 `dispute_status == 'open'`：把本操作 `refund_shortfall_json.locked_grants` 按 `grant_id` 合并到 `dispute_locked_grants_json`（同一事务 V 归属转移，写一条 `dispute_event` 0 delta 审计分录），**合并后 `lock_phase` 一律置为 `'pending'` 让 worker 重算**（`dispute_locked_grants_json` 里的实持 V 会在重算补锁时被作为 `alreadyLocked` 抵扣）；退役退款（`active_refund_op_id=NULL`、写 `refund_history_json` `result='failed'`、清 `refund_shortfall_json`）；调 `maybeReleaseReserveBlockTx`（保持 `reserve_blocked=true`）。
  - 若无 open 争议：解锁本操作 `locked_grants` 的 V（写 `refund_unlock` 分录，幂等键 `'refund_unlock:' + opID + ':' + grantID`），退役退款写历史，调 `maybeReleaseReserveBlockTx`。

**C-6. 争议登记与逐量纲精确目标/补锁/裁定合同**：
- **争议历史与计数口径**：`refund_history_json` 中 `result='refunded'` 的项均携带其真实 `refund_amount_fen`（`proportional` 退的实退额原样记入，`status='refunded'` 本身不代表整单全退）。已退现金累计额 = `refund_history_json` 中全部 `result='refunded'` 的 `refund_amount_fen` 之和（订单最多一次成功主动退款，因此最多一项，逻辑通用无歧义）。
- **争议目标量的逐量纲精确定义与取整余差归属（杜绝正数净额折成 0 零件直接关单）**：
  - 登记或计算目标时，在订单锁内以 `uncoveredFen = max(0, dispute_channel_net_fen - 已确认现金退款累计额)` 为输入（含 `proportional` 成功单）。
  - 若 `uncoveredFen == 0`：释放本争议实际持有剩余 V 后关闭为 `closed_refunded`。
  - 若 `uncoveredFen > 0`：按冻结订单 `sku_snapshot_json` 逐量纲计算目标量。若 SKU 未声明各量纲明确的单价权重导致多量纲现金比例无法唯一折算（`ratio_undetermined = true`），则不自动锁定或关单，保持 `open` 并置 `lock_phase = 'locked'` 等待人工核定（`needs_manual_recovery = true`，计入 `invariants`）。
  - **单量纲或权重明确可折算的目标量唯一公式（防正数净额被向下取整成零件抹零）**：对每个量纲 `u`，设冻结快照授予总量为 `grantedQtyTotal[u]`、分摊到该量纲的目标分值份额为 `shareFen[u]`（单量纲时 `shareFen[u] = uncoveredFen`；权重明确多量纲时按快照权重分配并令余数计入最大权重项使 `ΣshareFen = uncoveredFen`），应付目标量统一按向上取整计算 **`targetQty[u] = ceilDiv(grantedQtyTotal[u] * shareFen[u], order.AmountFen)`**（补锁 worker 与裁定处使用**完全相同**的 `targetQty` 公式，全文无第二个「目标」定义）。原子计量单位不可分割，`ceilDiv` 向上取整保覆盖计价规则公示于 SKU 退款说明；补锁与裁定都以同一 `targetQty` 为基准，多锁的部分在裁定同事务全部释放。

- **争议登记入口（`POST .../dispute`，Proof Context `{site_key, trade_no, external_dispute_id, channel_net_fen}`）**：
  - 锁订单行 `FOR UPDATE`：先查 `dispute_history_json` 按稳定 `external_dispute_id` 查重（历史已关闭号同参幂等返回历史结果、不同参 409，绝不重开）；若当前 `dispute_status == 'open'` 且 `external_dispute_id` 不同返回 409 `DISPUTE_ALREADY_OPEN`。
  - 其余情况按 C-6 开头规则处理：先算 `uncoveredFen = max(0, channel_net_fen - 已退现金累计)`，`uncoveredFen == 0` 时写关闭记录 `closed_refunded` 不扣用户额度；`uncoveredFen > 0` 时开启 open 争议（写 `dispute_external_id`、`dispute_channel_net_fen`、`dispute_status='open'`、`dispute_locked_grants_json='[]'`、`lock_phase='pending'`）。若在途退款 `active_refund_op_id != NULL` 则不改 `order.status` 不动在途退款；若无活动退款则把本订单发放批次 `reserve_blocked` 设 `true` 交 worker 补锁。

- **补锁 worker（`dispute_status='open' AND active_refund_op_id IS NULL`）**：按 `lock_phase` 处理（锁订单行 `FOR UPDATE` 复核当前争议号与状态）：
  - `lock_phase == 'repair_wait'`：检查 `dispute_meta_json.repair_ids` 中全部 ID 是否均已有 `ledger_repair_done:<repair_id>` 分录——全部完成才回 `'pending'` 重算，否则退出等下轮。
  - `lock_phase == 'pending'`：先在订单锁内算 `uncoveredFen`：若 `== 0` 释放争议实持剩余 V 后关为 `closed_refunded`；若 `> 0` 且无取整/比例障碍，计算各量纲目标量 `targetQty[u] = ceilDiv(grantedQtyTotal[u] * uncoveredFen, order.AmountFen)` 与累计已核销量 `recoveredQty[u]`（存于 `dispute_meta_json.recovered_amount_by_unit`，初始 0）：
    - 统一按公式 **`remainingQty[u] = max(0, targetQty[u] - recoveredQty[u])`** 计算每个量纲尚缺的总量；扣除争议当前实持 V（`dispute_locked_grants_json` 在该量纲上的合计 `alreadyLockedQty[u]`），得到本次需要补锁的增量 `toLockQty[u] = max(0, remainingQty[u] - alreadyLockedQty[u])`（注意单位一致性：`remainingQty` 与 `alreadyLocked` 与 `locked_grants.locked` 均以该 `unit_code` 的最小单位数量计，而 V 锁的就是同一 `unit_code` 的数量单位，所以直接同单位相减，不混现金分值！）。
    - 无锁预检到期 H（含 `cancel_deadline`）与孤儿 H：遇到期 hold 退出去调独立清扫；遇孤儿 H 回滚业务事务在新事务（锁订单 → 锁 grants）登记修复并把 `lock_phase` 置 `'repair_wait'` 记录 `repair_ids`（合并保留 JSON 其它字段）；遇未到期活跃 H 退出等下轮。
    - H=0 干净时开补锁事务（锁 `orders` → 锁 `grants` 按 `id ASC`）：对 `toLockQty[u] > 0` 的量纲，在 `T-U-H-V` 可用面内分配实际新增锁定量 `added_i`（执行 `V += added_i` + 写 `refund_lock` 分录 `(delta_available=-added_i, 0, +added_i)`，幂等键为 `'dispute_lock:' + external_dispute_id + ':' + lock_seq + ':' + grantID`——`lock_seq` 为本事务在订单锁内递增后写入 `dispute_meta_json.lock_seq` 的持久序号，同事务提交，未提交则 `lock_seq` 随事务回滚故重试同序号、已提交后新补锁用新序号）。更新 `dispute_locked_grants_json` 反映本次实际增加后的**争议实持总 V**（原实持 + 新增）。
    - **阶段推进**：**完成当轮补锁评估后，无论足额还是部分覆盖，一律将 `lock_phase` 写入 `'locked'`**（消除了之前「全量补锁成功反而漏写 `locked`」的缺口！），并在 `dispute_meta_json` 记录 `covered_qty_by_unit` 与 `remaining_shortfall_by_unit`（实际缺口）。

- **争议裁定 `POST .../disputes/resolve`**（Proof Context 绑定 `{site_key, trade_no, external_dispute_id, resolution_id, resolution, channel_net_fen}`——`resolution_id` 由调用方每次裁定生成并纳入 Proof，区分提交轮次）：
  - 锁订单行 `FOR UPDATE`，核对 `order.dispute_external_id == external_dispute_id && order.dispute_status == 'open'`（否则幂等返回已关闭状态或 409）：
    - **同轮重试幂等**：查 `dispute_meta_json.last_resolution_id`——若 `== 本次resolution_id`：进一步核对请求参数规范化摘要 `sha256(canonicalJSON(resolution, channel_net_fen))` 是否等于已存的 `last_resolution_digest`——相等则是同一轮裁定的重试，直接返回已提交的裁定结果（不重复执行核销或解锁）；**摘要不同则是同键异参冲突，返回 409 `IDEMPOTENCY_CONFLICT`，拒绝执行任何写入**。
    - **新一轮裁定（不同 `resolution_id`）**：写 `last_resolution_id = 本次resolution_id` 并绑定请求摘要 `last_resolution_digest`，后续分录幂等键全部包含三元组 `(external_dispute_id, resolution_id, grant_id)`：
      - **`resolution == 'chargeback_reversed'`（撤销）**：释放当前争议实持的全部 V（`V -= locked` + `refund_unlock` 分录，幂等键 `'dispute_unlock:' + external_dispute_id + ':' + resolution_id + ':' + grantID`），原子写 `dispute_status='closed_revoked'`、`lock_phase='closed'`、`dispute_locked_grants_json='[]'`、`dispute_external_id=NULL`、归档 `dispute_history_json`（`result='closed_revoked'`），调 `maybeReleaseReserveBlockTx`。
      - **`resolution == 'chargeback_upheld'`（成立）**：
        - 锁内以 `channel_net_fen` 更新确认净额，先算 `uncoveredFen`：若 `uncoveredFen == 0` → 释放本争议实持剩余 V 后关闭为 `closed_refunded`。
        - 若 `uncoveredFen > 0`：按统一公式计算各量纲应付目标整数单位量 `targetQty[u] = ceilDiv(grantedQtyTotal[u] * shareFen[u], order.AmountFen)`（与上方补锁使用的公式完全相同，原子计量单位向上取整保覆盖规则在 SKU 退款说明中公示），并按 `remainingQty[u] = max(0, targetQty[u] - recoveredQty[u])` 计算本轮剩余应付量（累计已核销量 `recoveredQty[u]` 存于 `dispute_meta_json.recovered_amount_by_unit`，只累加历史实际核销的 `cap` 值，从未把未核销量计入其中）。
          - 对争议实持 `dispute_locked_grants_json` 各行所属量纲分配本轮实际核销量 `cap_i = min(该量纲剩余未分配 due, locked_i)`（按行顺序依次消耗该量纲 `remainingQty[u]` 配额）：执行 `U += cap_i, V -= cap_i` + `refund_settle` 分录 `(0, +cap_i, -cap_i)`（幂等键含三元组 `'dispute_settle:' + external_dispute_id + ':' + resolution_id + ':' + grantID`）；
          - 同一事务释放所有多锁未核销的 V 差额（`locked_i - cap_i` 执行 `V -= (locked_i - cap_i)` + `refund_unlock` 分录 `'dispute_unlock_extra:' + external_dispute_id + ':' + resolution_id + ':' + grantID`）；
          - 同事务累加 `recoveredQty[u] += 本轮实际核销量` 写回 `dispute_meta_json.recovered_amount_by_unit`，`dispute_locked_grants_json` 清空为 `[]`（本轮持有的 V 已全部核销或释放），并按最新 `recoveredQty` 重算剩余 `remainingQtyAfter[u] = max(0, targetQty[u] - recoveredQtyAfter[u])`：
          - **仅当「逐量纲剩余量 `remainingQty[u]` 全部为 0」且「对应未覆盖分值残差为 0（因 `targetQty` 已用 `ceilDiv` 足额覆盖，只要 `remainingQty` 全 0 即视为覆盖，并记录取整结清说明）」时**，写 `dispute_status = 'closed_recovered'`、`lock_phase = 'closed'`、`dispute_locked_grants_json = '[]'`、`dispute_external_id = NULL`、归档 `dispute_history_json`（`result='closed_recovered'`），调 `maybeReleaseReserveBlockTx`；
            - **否则（`remainingQtyAfter` 任一大于 0 或折算仍不确定）**：保持 `dispute_status = 'open'`，将 `dispute_meta_json.lock_phase` 置为 `'pending'`（补锁 worker 下一轮根据最新 `recoveredQty` 算 `remainingQty` 自动补差额；若账面无可锁余额则标记 `needs_manual_recovery = true` 进入人工追偿对账并计入 `invariants`，**绝不关闭成已收回**），写一条 `dispute_event` 0 delta 审计分录记录本轮裁定核销结果。

**C-7. 换密钥**：与 §7.3-B 规则完全一致。

### 7.4 管理接口与权限唯一冻结表



`RootAuth()` 机制：先查 `user.Role >= RootUser`，仅当凭证为 PAT 时再查 `accessTokenRouteRules`。管理接口**只在主站 `https://apiduo.cn`（`full` policy）开放**（工作台 `studio` Host 的 `SiteAccessGuard` 对 `/api/apiduo/admin/*` 一律 404）。**管理目标站点只取路径参数 `:site_key`**，handler 内核对被操作对象（订单、grant、Key 等）的 `site_key` 列等于该 `:site_key`（不一致 404），绝不从 Host 或 body 推断。

| 方法 | 精确 Path | 角色与 PAT 规则（冻结值） | Proof Context / 说明 |
|---|---|---|---|
| GET | `/api/apiduo/admin/sites` | `RootAuth()`；PAT `site:read`（既有） | 全部站点统一视图（含 `write_gate`、`cutover_mode`、`write_opened_at`） |
| GET | `/api/apiduo/admin/sites/:site_key` | `RootAuth()`；PAT `site:read`（既有） | Manifest 视图与 `ContentHash` |
| PUT | `/api/apiduo/admin/sites/:site_key/draft` | `RootAuth()`；PAT `site:write`（既有） | `expected_lock_revision` 409；`tokenplan` 拒绝 |
| POST | `/api/apiduo/admin/sites/:site_key/preflight` | `RootAuth()`；PAT `site:read`（既有） | 只读预检（毛利、策略矩阵、SKU 冲突、SSRF 来源等） |
| POST | `/api/apiduo/admin/sites/:site_key/publish` | `RootAuth()`；PAT `site:write`（既有） | 发布物化不可变 revision（强制重跑 preflight） |
| POST | `/api/apiduo/admin/sites/:site_key/rollback` | `RootAuth()`；PAT `site:write`（既有） | 按历史物化快照重发新 revision，重跑护栏 |
| GET | `/api/apiduo/admin/site-matrix/guide`、`/schema`、`/health` | `RootAuth()`；PAT `site:read`（既有） | 扩展含全部新字段；`health` 不含 Key 或前缀片段 |
| POST | `/api/apiduo/admin/sites/:site_key/redeem-codes` | `RootAuth()`；PAT `accessTokenScopeRule("billing:write")` | 生成卡密（哈希存库返一次明文），受目标站 `write_gate` 约束（未开闸拒建） |
| POST | `/api/apiduo/admin/sites/:site_key/grant-compensation` | `RootAuth()`；PAT `accessTokenScopeRule("billing:write")` | 补偿（`idempotency_key`、`reason`、`unitQuotas`），受 `write_gate` 约束 |
| GET | `/api/apiduo/admin/sites/:site_key/stats`、`/invariants` | `RootAuth()`；PAT `site:read` | 统计（卡密实收与在线营收分开列示）/不变量与修复项巡检 |
| POST | `/api/apiduo/admin/sites/:site_key/procurement/reconcile` | `RootAuth()`；PAT `site:write` | 触发采购对账（只更新对账字段） |
| POST | `/api/apiduo/admin/sites/:site_key/write-gate/open` | **`RootAuth()`；PAT `accessTokenSessionRule`（拒 PAT）+ 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioWriteGate`） | Proof Context 固定为 `{site_key, cutover_proof_hash, expected_lock_revision}`（执行逻辑见 §10） |
| POST | `/api/apiduo/admin/sites/:site_key/orders/:trade_no/refund` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioRefund`） | Proof Context 固定 `{site_key, trade_no, client_request_id, refund_mode, exec_mode, max_refund_amount_fen}`；实退不超上限（`exec_mode` 默认 `'offline'`） |
| POST | `/api/apiduo/admin/sites/:site_key/orders/:trade_no/refund/confirm` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioRefund`） | Proof Context `{site_key, trade_no, active_refund_op_id, action:'confirm', voucher_or_reason}`；仅能从 `'refund_pending'`/`'refunding'` 确认成功（不能跳 `refund_freezing`） |
| POST | `/api/apiduo/admin/sites/:site_key/orders/:trade_no/refund/cancel` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioRefund`） | Proof Context `{site_key, trade_no, active_refund_op_id, action:'cancel', voucher_or_reason}`；**仅未领取执行权的 `'refund_freezing'`/`'refund_pending'` 可取消；进入 `'refunding'` 一律 409（无「无单证明取消」例外）** |
| POST | `/api/apiduo/admin/sites/:site_key/orders/:trade_no/refund/claim-offline` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioRefund`） | Proof Context `{site_key, trade_no, active_refund_op_id, action:'claim_offline'}`；`offline` 操作在订单锁内领取线下执行权 `refund_pending→refunding`，领取后禁取消 |
| POST | `/api/apiduo/admin/sites/:site_key/orders/:trade_no/dispute` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioDispute`） | Proof Context `{site_key, trade_no, external_dispute_id, channel_net_fen}` |
| POST | `/api/apiduo/admin/sites/:site_key/disputes/resolve` | **`RootAuth()`；PAT `accessTokenSessionRule` + 精确主站 Origin + `RequireSecurityProof`**（scope `VerificationScopeStudioDispute`） | Proof Context `{site_key, trade_no, external_dispute_id, resolution, channel_net_fen}` |

- `RequireSecurityProof` 为网关现成中间件/函数（`middleware.RequireSecurityProof` 校验 `X-Security-Proof` 头，按 `AuthIdentity` 绑定、过期检查与单次消费）。在 `service` 验证 scope 常量与策略注册表中新增上述 3 个 scope（`VerificationScopeStudioWriteGate`、`VerificationScopeStudioRefund`、`VerificationScopeStudioDispute`），允许的验证因子与 Root 超管敏感操作同级。测试覆盖：无 proof 拒、过期拒、重放拒、改任一 Context 参数（如金额或 `refund_mode` 或 `cutover_proof_hash`）拒、PAT 即使带有效 proof 仍因 `accessTokenSessionRule` 拒。

---

## 8. 任务上游执行器、调度公平与故障测试矩阵

### 8.1 受约束 loopback 客户端

- 专用 `http.Client`：`Transport.Proxy = nil`（禁环境代理）；`DialContext` 强制拨 `127.0.0.1:<网关容器内端口（默认 3000）>`；`CheckRedirect` 返回 `http.ErrUseLastResponse`（禁跟随重定向）。
- 目标 path 只允许服务端常量白名单（启动时与 `router` 实际注册路由核对存在性，不存在则 fail-fast）：
  - 图片生成仅 `POST /v1/images/generations` 与 `POST /async/v1/images/generations`（绝不加 `async:true` 私参）；
  - 视频创建与轮询路径按 `SetVideoRouter` 实际注册的标准模型端点写进 `allowedVideoSubmitPaths`/`allowedVideoPollPaths` 常量白名单（实施第 0 步导出路由表固定，不按模型名硬编码 `endpoint_type`）；
  - `POST /v1/chat/completions`（文本/写作/翻译）；`POST /v1/tools/search`（搜索内部调用）。
- loopback 请求的 `Host` **固定设为 `apiduo.cn`**（主站 `full` policy，因此不会触发工作台 Host 的 `/v1` 限制；同时普通采购 `sk-*` 是普通网关 `sk` token，走网关常规渠道计费，不受 `site_api` 限制）。Headers 只带 `Authorization: Bearer <本站采购子账号 sk-*（从 /www/data/apiduo-cn/.env 读）>` 与 `Content-Type: application/json`，不携带任何用户 Cookie、PAT 或用户 Authorization。超时：异步提交 30s、同步图片 180s、同步文本 120s。
- 启动与每 60s 校验该 env Key 解析出的 `user_id` 属于预配置的采购子账号 uid 白名单（262741–262751 与站的对应关系在环境配置核对），不匹配立即熔断该站任务提交并告警。
- 采购子账号 `sk-*` 只存 `/www/data/apiduo-cn/.env`（`APIDUO_STUDIO_UPSTREAM_KEY_<SUFFIX>`），不进 DB/Manifest/日志/API，连前缀片段也不回显；配额补给只走网关 `POST /api/user/manage`，不 SQL 改 `users.quota`。

### 8.2 队列容量、用户公平与三本账 COGS

- **准入容量检查在 `ReserveTx` 冻结之前**：每站 `max_queued_jobs_per_site`（默认 200）、`max_inflight_jobs_per_user`（默认 5）。`CreateJob` 事务开头统计该站 `jobs.status IN ('queued','running')` 数与该用户非终态 job 数，超限直接 429 `STUDIO_QUEUE_FULL`（零冻结）。
- **公平调度**：调度器按「用户轮转 + 同用户按创建先后」挑选候选 `pending` 批次，避免单一大户独占；全局执行 worker 并发上限固定（如 32），`pool_backend` 与 `pricing_snapshot_json` 在 `CreateJob` 时冻结，重试绝不改换账本或单价。
- **采购账号余量熔断**：每 30s 缓存查询采购账号剩余内部 `quota`，低于阈值时新任务在 `ReserveTx` 前返回 503 `UPSTREAM_CAPACITY_UNAVAILABLE`（不冻结用户钱），已 `pending` 批次退避等待（仍受 `max_settle_at` 硬上限约束，超时自动全额退用户）。
- **三本账分开不相加**：用户侧扣费（`studio_ledger_entries` 的 `U` 桶）、采购子账号内部 quota 变动（`gw_quota_delta`）、外部供应商真实 COGS（`supplier_cogs_micros` 附 `cogs_state` 与 `fx_rate_ppm`）。主库 MySQL 与日志库 ClickHouse 不跨库 JOIN、不跨库事务：对账 worker 分别用日志 model 适配器按 `request_id`/`gateway_request_id` 拉取实际扣费写回 `gw_quota_delta`（未查到保持 `pending` 不当 0）。毛利 = 用户实收人民币（在线成功实收 + 卡密 `actual_paid_fen` 实收 − 已退款）− 外部供应商 COGS 折算人民币（内部采购 quota 划拨不重复计入现金 COGS）。

### 8.3 故障注入测试矩阵（全部必过）

1. `submitting` 落库后、发 HTTP 前 kill → 新 worker 接管转 `awaiting_confirmation`（不重发）；若未落 `gateway_request_id`，按硬截止 `max_settle_at` 由锁后实时钟裁决释放 hold，产物不可读。
2. 上游已返回响应但 worker 在写 `gateway_request_id` 前 crash → 接管后 `gateway_request_id` 为空，保持未知态绝不反查猜配任务 ID 给用户，到 `max_settle_at` 释放 hold 并终止交付，`studio_procurement_calls` 记成本待平台对账。断言用户永远看不到该任务产物，且冻结额度在截止后释放。
3. 租约过期后旧 worker 带旧 `fence_token` 写回或发布 → 全部 `RowsAffected=0` 失效。
4. 截止边界：测试两个场景——① 发布事务拿齐锁后读 `nowDB` 时 `nowDB == deadline`（已到点）→ 发布回滚失败，清扫随后释放成功；② 发布事务拿锁读到 `nowDB < deadline`（截止前获准）→ 即使提交时墙钟已过点也提交成功可见，并发清扫拿不到 batch 锁无法中途退款（单胜者互斥）。
5. `CommitDelivery` 与 `AbortBatch` 并发 50 轮 → 同一 hold 只有一个胜者：要么 `done` + hold `settled` + 资产可读，要么终态退款 + hold `released` + 资产 GET/Range/链式引用全部 404。
6. 提交 commit 结果未知 → 重读主库核对 batch `done` + `outputs_json` 包含该 `asset_id` + 资产 `visibility='private'` + hold `settled` 才算成功，绝不只看 `studio_assets` 占位行存在就误判成功；清理器与 `CommitDelivery` 争用同一 batch 锁，只隔离仍为 `quarantined` 的文件，永不误隔离已发布文件。
7. B 类修复分流验收：构造 allocations 损坏的孤儿 hold → 常规到期清扫一轮后常规扫描（`repair_pending=false`）结果为空、但 hold 头与 allocation 证据原样保留未删且 `repair_pending=true`、`repair_open` 计数增加；修复 worker 核实证据后完成事务，断言 `repair_open` 计数归零、`U+H+V<=T` 成立、重放公式匹配，且被阻塞的退款事务 B 自动恢复推进。

---

## 9. 旧 SQLite 32 个表对象逐名映射与白名单导入

线上 `image` 站 `SELECT name FROM sqlite_master WHERE type='table' ORDER BY name` 实测正好 32 个对象（30 张业务/迁移表 + `schema_migrations` + SQLite 内部 `sqlite_sequence`），逐名列出（`image` 行数为实测值）：

| # | 精确表名 | `image` 行数 | 处置 | 规则 |
|---|---|---|---|---|
| 1 | `api_keys` | 0 | 废弃 | 新 Key 用 `coding_plan_tokens`。非 0 → 阻断 apply |
| 2 | `api_request_logs` | 0 | 退役 | 改用网关 `logs`。非 0 → 仅离线归档 |
| 3 | `api_subscriptions` | 0 | 废弃 | 新订阅走 `subscription_plans`/`user_subscriptions`。非 0 → 阻断 apply |
| 4 | `api_window_buckets` | 0 | 退役 | `exempt` 池无窗口桶。非 0 → 阻断 apply |
| 5 | `api_window_usage` | 0 | 退役 | 同上，非 0 阻断 apply |
| 6 | `auth_sessions` | 1 | 退役 | 旧 `studio_sid` 会话作废，不迁移 |
| 7 | `canvas_project_revisions` | 0 | 不迁历史表 | 非 0 → 阻断 apply 人工核对（首发不做多版本表） |
| 8 | `canvas_projects` | 0 | 未授权非 0 阻断 | 实测 0；任何非 0 默认阻断，仅经确认的精确白名单才允许导入并做 `external_id` 归属映射 |
| 9 | `entitlements` | 0 | 废弃 | 非 0 → 阻断 apply |
| 10 | `grant_pools` | 2 | 废弃汇总表 | 不导入（由 `studio_grants` 实时聚合，避免双写漂移） |
| 11 | `hold_allocations` | 0 | 模式由新表承接 | 非 0 → 阻断 apply（切流前所有 hold 须先在源端终态） |
| 12 | `holds` | 0 | 模式由新表承接 | 非 0 → 阻断 apply（须源端清零 `reserved`） |
| 13 | `job_batches` | 0 | 模式由新表承接 | 非 0 → 阻断 apply（在途任务须源端跑完或取消退款） |
| 14 | `jobs` | 0 | 模式由新表承接 | 非 0 → 阻断 apply |
| 15 | `launch_waitlist` | 0 | 默认阻断非 0 | 非 0 默认阻断，只有显式列入白名单才按加密+盲索引导入 `studio_waitlist` |
| 16 | `ledger_entries` | 3 | 3 条非 rl_marker 补记历史审计行；4 条 `rl_marker` 仅留原库备份 | 3 条写入 `studio_ledger_entries`：`entry_type='migrate_snapshot'`、`ref_type='migrate_audit'`、`idempotency_key='ledger:migrate:<site_key>:ledger_entries:<源id>'`，**`delta_available=delta_used=delta_revoked=0` 三列全 0 不参与重放**（余额由每条导入 grant 对应的 `initial_grant` 期初分录承载，绝不二次累加余额）；原库 `user_id=0` 的 `rl_marker` **绝不删除**也不导入；其它 `user_id=0` 记录阻断 apply |
| 17 | `orders` | 0 | 不导入 `studio_orders` | 源 `orders` 非 0 一律阻断 apply（若有待支付单先源端收口排空再复核快照为 0）；历史终态订单只离线归档到备份 JSON，绝不写入在线可履约/可退款的新订单表 `studio_orders` |
| 18 | `procurement_calls` | 0 | 仅离线归档 | 非 0 打包归档供平台核对，不混入在线表 |
| 19 | `quota_grants` | 2 | 白名单严格导入 `studio_grants` | 当前精确白名单：image 站源 id=10（`point` 500 新手礼）与 id=11（`image_count`/`basic` 200 张新手礼，`source_type='signup_gift'`, `amount_used=0, amount_held=0`）。`user_id` 由 BFF 影子 `users.external_id='262886'` 解析为整数 `262886` 并核对主库 `users.id=262886` 存在（严禁写 BFF 本地自增 id=4）。每行设：`import_batch_id = <本次接管独立批次ID>`、`legacy_uid = 'mig:' + import_batch_id + ':quota_grants:' + 源id`（含本轮独立批次号，即使源哈希与旧轮相同也不撞旧 `superseded` 行的唯一键）、`signup_gift_key = 'gift:site_image:262886:point:general'`（或 `image_count:basic`——新手礼共享可空唯一键，插入新行前在同一事务先确认/清除已撤销旧行的 `signup_gift_key` 占位：标准做法是回切撤销时已将旧行 `signup_gift_key` 清空并置 `superseded`；导入事务的安全网也会先清掉任何将被 `superseded` 的旧行礼包键，绝不出现「先插新行后清旧键」的瞬态冲突）。不在精确白名单内的任何 `quota_grants` 行、或 `external_id` 映射不到主库有效用户 → 一律阻断 apply（绝不静默跳过） |
| 20 | `redeem_codes` | 0 | 非 0 阻断 | 非 0 阻断 apply 由人工作废重发 |
| 21 | `schema_migrations` | 7 | 不迁移 | 仅随原库归档 |
| 22 | `site_instance_meta` | 1 | 不迁移 | 仅随原库归档 |
| 23 | `site_ops_announcements` | 0 | 非 0 阻断 | 非 0 阻断，先人工把公告写入 Manifest/站点配置并发布 |
| 24 | `site_ops_audit` | 3（全站约 73） | 只离线归档 | 打包为 `audit-history.json` 存备份目录 |
| 25 | `site_ops_gift_flags` | 0 | 废弃（新手礼幂等由 `studio_grants.legacy_uid` 承担） | 非 0 须列入精确白名单核对，否则阻断 |
| 26 | `site_ops_kv` | 4 | 不迁移（仅归档） | 前提 `k='config'` 的 `value_json` 解析后必须为 `{}`（若非空先人工合并进草稿并 preflight 通过再复核快照，否则阻断）；运行态键只归档 |
| 27 | `site_ops_kv_history` | 0 | 废弃 | 非 0 只打包离线归档 |
| 28 | `sites` | 11（全矩阵种子） | 不导入（仅归档核对） | 核对 `brand_json` 关键展示字段与 Go 内置基线一致并输出报告，在线用 `SiteManifest` |
| 29 | `sqlite_sequence` | 9（内部自增序列） | 不迁移 | SQLite 引擎内部表，随原库文件归档 |
| 30 | `sso_tickets` | 0 | 废弃 | 不做自造 SSO 票据，非 0 自然过期失效 |
| 31 | `subscriptions` | 0 | 废弃 | 非 0 阻断 apply |
| 32 | `users`（BFF 影子表） | 1（`id=4`, `external_id='262886'`） | 不导入影子表，仅用于映射 | 若出现 `external_id != '262886'` 的其它行 → 阻断 apply 人工审核 |

另外 `PRAGMA user_version` 是数据库头元数据（非表对象），导入前校验必须等于 `7`。

**统一非零规则（与上表配合，唯一解释）**：
1. 待支付 `orders`、非终态 `jobs`/`job_batches`、`status='reserved'` 的 `holds`：必须先在源端收口结清归零，再重新做最终一致性快照与 `source_sha256`，否则一律阻断 apply。
2. 除上述明确导入/归档规则（image 站 2 条新手礼 grant、3 条新手礼审计流水、`grant_pools`/`sites` 等表的非业务种子行）之外的任何表非 0：默认阻断 apply，只有显式列入代码内置白名单且经离线签名配置确认的精确行才允许处理；**绝不把任何终态历史订单导入 `studio_orders`**。
3. 导入器幂等与源哈希绑定：先冻结源端新写（nginx 维护 + `docker update --restart=no <c> && docker stop <c>` 确认进程退出）→ 备份含 `-wal`/`-shm` 的一致快照并用 Python `sqlite3` 做 `backup()` 导出 `ledger-final.sqlite`（`PRAGMA integrity_check == 'ok'`）→ 对 32 个表对象规范化导出 JSON 算 `source_sha256` → `dry-run` 与 `apply` 必须传入**同一个备份文件路径且计算出的 `source_sha256` 等于 `--expected-source-sha256`**，否则拒绝执行。`apply` 连续跑两次第二次新增为 0。对账执行**逐行核对（每行 `T/U/H/V/unit_code/pool_tier/user_id` 与源一致）+ 分组汇总核对**。
4. **导入器写库与多轮导入（含 W1 回切后二次导入、中断回切恢复 W1）事务规则**：
   - **独立持久 `import_batch_id` 分配（与源哈希解耦）**：**每次接管尝试在持有站点排他 `flock` 与切流排他事务开始时生成一个全新随机批次 ID `import_batch_id = 'ib_' + UUID`**，并立即持久写入该轮的接管工作记录（存于 `studio_sites.cutover_proof_json.current_import_batch_id` 并在未写 `w1_stopped` 前同步持久保存到离线接管状态文件 `/var/lib/apiduo-cutover/<site_key>/current-import.json`，内含 `{site_key, import_batch_id, source_sha256, status:'in_progress'}`）。`import_batch_id` **不再由 `source_sha256` 派生**——因此即使源 SQLite 哈希完全没变，只要上一轮批次已撤销（`superseded`），新一轮接管也会分配**新的 `import_batch_id`**，绝不撞已撤销行的 `legacy_uid`！**同轮重试（`source_sha256` 相同且接管状态文件仍是同一轮 `in_progress`）复用该已持久化的 `import_batch_id`**；一旦进入下一轮接管（上一批次已撤销或新的停 Node 周期），强制生成新 `import_batch_id` 并覆盖持久记录。
   - 每行导入的 `studio_grants` 写入 `import_batch_id = <本轮ID>`、`legacy_uid = 'mig:' + import_batch_id + ':quota_grants:' + 源id`；新手礼写共享唯一键 `signup_gift_key`（非新手礼为 SQL `NULL`）。
   - **导入器允许的数据库前驱状态（两个，按模式严格区分）**：
     - **正常接管模式（`legacy_node`）**：导入事务内锁 `studio_sites` 行并校验 `cutover_mode = 'legacy_node' AND write_gate = 'closed' AND write_opened_at = 0`（且 `write_gate` 绑定参数 `'closed'`），同时运维脚本确认源 Node 已停（`Running=false`）。
     - **中断回切恢复 W1 模式（`cutover_rollback_in_progress`）**：导入器允许在 `cutover_mode = 'cutover_rollback_in_progress' AND write_gate = 'closed' AND write_opened_at = 0` 下执行，但**必须额外满足**：① 调用方持有该站点排他 `flock` 并传入对应的排他会话凭证；② 导入事务内核验 Go 侧该站**零业务增量**（`studio_orders`/`studio_jobs`/`studio_holds` 零新增、`status='active'` 的非导入数据为零——若上一轮导入批次尚未撤销则先在同一事务按零消耗规则撤销：所有上一轮 `import_batch_id` 且 `status='active'` 的导入行核验 `amount_used=0 AND amount_held=0` 后置 `status='superseded'`、`signup_gift_key=NULL` 并写 `import_superseded` 审计分录；**若发现任何一行已被消耗 `amount_used>0` 或 `amount_held>0` 则立即回滚拒绝**）；③ 运维侧已确认**源 Node 处于停止状态**（`Running=false`）且源写入已冻结（nginx 维护或直连不可用）并基于最新源库生成最新一致性快照与 `source_sha256`。
     - 除上述两个合法前驱外（如 `cutover_mode='w1_stopped'` 或 `'go_live'`），导入器一律拒绝执行写库（防止覆盖 W1 或 W2 在线账本）。
   - **导入写入事务（两模式共用）**：在锁 `studio_sites` 后按 `grants` 顺序：安全网撤销任何遗留的上一轮 `active` 导入行（核验 `amount_used=0 AND amount_held=0` 后置 `status='superseded'` 并清空 `signup_gift_key`——**先撤销并清旧行礼包键，再插入新行**，严格杜绝唯一键瞬态冲突；若上一轮已被消费则报错回滚）→ 插入本轮 `studio_grants` 行（`status='active'`、新手礼带共享 `signup_gift_key`）并为每条向 `studio_ledger_entries` 写唯一一条 `ref_type='initial_grant'`、`entry_type='grant_issue'` 期初分录（`idempotency_key='initial_grant:'+新grantID`、`ref_id=str(新grantID)`、`extra_json` 存 `{t,u0,h0,v0}`）→ 写 `migrate_snapshot`（`ref_type='migrate_audit'`、三列 `delta_*` 全 0）历史说明分录。重放按 `grant_id`（`ref_id`）过滤各自 grant 的分录，各 grant 行 `id` 唯一互不串账。
   - 同轮重试（`import_batch_id` 与 `source_sha256` 均相同）核对已存在的该 `import_batch_id` 的 `active` grants 期初与源快照逐项完全一致后幂等返回（不重复插入）。导入完成后在离线接管状态文件与 `studio_sites.cutover_proof_json` 更新 `active_import_batch_id = 本轮import_batch_id`、`source_sha256` 与逐行/分组对账结果。

---

## 10. 生产切流、排他控制与 W1/W2 持久状态机

### 10.1 `cutover_mode` 排他状态机（唯一四态五边转换图，消除歧义）

`studio_sites.cutover_mode` 枚举四值：`'legacy_node'`、`'w1_stopped'`、`'cutover_rollback_in_progress'`、`'go_live'`。`write_gate`：`'closed'`/`'open'`（只单向 `'closed'→'open'`）。`write_opened_at` 首次开闸后 >0 永不清零。

**合法转换边（全系统仅以下 5 条有向边，全部由带前驱 `WHERE` 条件的 CAS 执行）**：
1. `legacy_node` → `w1_stopped`（前提：`cutover_mode='legacy_node' AND write_gate='closed' AND write_opened_at=0`，且已完成停 Node、导入对账、nginx 切到 Go 与接管证明落盘）；
2. `w1_stopped` → `cutover_rollback_in_progress`（**回切开闩**，前提：`cutover_mode='w1_stopped' AND write_opened_at=0`）；
3. `cutover_rollback_in_progress` → `legacy_node`（**完成回切收尾**，前提：`cutover_mode='cutover_rollback_in_progress' AND write_opened_at=0`，且已恢复 nginx 指向源 Node、源容器启动、源库核验完好并完成导入批次资格撤销）；
4. `cutover_rollback_in_progress` → `w1_stopped`（**中断回切恢复 W1**，仅当回切在中途失败、且 Go 库该站仍为**零业务增量**、旧导入批次已被同事务撤销后，重新切 nginx 到 Go 并生成新的 `takeover-proof`（绑定当前最新核验）之后，凭新 `cutover_proof_hash` CAS 回到 `'w1_stopped'`）；
5. `w1_stopped` → `go_live`（**开闸**，前提：`cutover_mode='w1_stopped' AND write_gate='closed' AND write_opened_at=0 AND cutover_proof_hash=<本次证明哈希>`，同时写 `write_gate='open'`、`write_opened_at=now`）。

- **关于「中断回切」的统一裁决**：允许按第 4 条边在「零业务增量且重新取得有效接管证明后」恢复 W1，**不限制只能完成回切到 Node**——但一旦回切开闩成功并已把旧导入批次 `status` 置为 `'superseded'`，恢复 W1 时必须先用 `status='active'` 的当前有效批次重新对账（必要时重新跑导入或核对仍存在有效批次），`takeover-proof` 里绑定的 `import_batch_id` 必须是当前有效批次，否则开闸拒绝。
- **任何写 `legacy_node` 或 `w1_stopped` 的 SQL 一律强制带 `AND write_opened_at = 0`**（`write_opened_at > 0` 永不可回旧态）。`'go_live'` 没有任何代码路径改出。开闸 CAS 与回切开闩 CAS 都带 `WHERE cutover_mode='w1_stopped'`，**数据库同一行 CAS 保证二者最多只有一个成功**（回切先赢则开闸 409 失败；开闸先赢则回切开闩 `RowsAffected=0`，回切脚本在改 nginx/启 Node 之前立即中止退出）。
- 所有运维切流/回切/导入脚本全程持有宿主机排他文件锁 `flock /var/lock/apiduo-site-cutover-<site_key>.lock`；卡在 `'cutover_rollback_in_progress'` 时系统 fail-closed（HTTP 开闸因非 `'w1_stopped'` 拒绝），只能由运维脚本在文件锁内按第 3 条（完成回切）或第 4 条（重新验证后恢复 W1）收口。

### 10.2 接管证明、W1 导入与 W2 开闸/回切执行步骤

1. **W1 接管步骤（持站点 `flock` 运维脚本顺序执行）**：
   a. 冻结源 Node 写入：nginx 对该站非 GET/HEAD 返回 503，等 10s 排空，`docker update --restart=no <node_c> && docker stop <node_c>`，确认 `Running=false`。
   b. 备份生成最终快照 `ledger-final.sqlite`（`integrity_check='ok'`）并算 `source_sha256`、确定本次 `import_batch_id`；全量备份落 `/www/backup/studio-go-cutover-<ts>/<site>/`。
   c. 按 §9 第 4 条在本轮接管开始时在排他锁下生成独立 `import_batch_id`（`'ib_'+UUID`）并持久化到接管状态文件，执行导入器：导入事务内先锁 `studio_sites` 校验 `cutover_mode='legacy_node' AND write_gate='closed' AND write_opened_at=0`，先安全网撤销任何未消耗的上一轮残留 `active` 导入行（清其 `signup_gift_key`），再写入本轮 `studio_grants` 与 `legacy_uid='mig:'+import_batch_id+...` 及唯一 `initial_grant` 期初分录和 `migrate_snapshot`（delta 全 0）历史说明行；同轮重跑确认幂等 0 新增；做逐行+`status='active'` 分组汇总对账与源快照一致；把 `active_import_batch_id` 写入 `studio_sites.cutover_proof_json`（不改变 `cutover_mode`）。
   d. **切 nginx upstream 到 Go（`127.0.0.1:39047`）并 `nginx -t && nginx -s reload`**。
   e. **公网真实域名入口验证**：`curl --resolve <域名>:443:<公网IP>` 验证 `GET /api/apiduo/site-context` 返回本站 `site_key` 与 `surface_policy='studio'`，`POST /api/apiduo/studio/jobs` 无会话返回 Go JSON 结构错误码（区分旧 Node），`GET /api/apiduo/admin/sites` 返回 404。
   f. **生成接管证明文件并 CAS 写 `w1_stopped`**：写 `takeover-proof-<site_key>.json`（`{site_key, source_sha256, import_batch_id, gateway_version, git_commit, nginx_config_sha256, upstream_target:'127.0.0.1:39047', verified_at}`）算 `cutover_proof_hash`，在事务中（先锁 `apiduo_site_profiles` 再锁 `studio_sites`）执行 CAS：
      `UPDATE studio_sites SET cutover_mode='w1_stopped', cutover_proof_hash=?, cutover_proof_json=? , updated_at=? WHERE site_key=? AND cutover_mode='legacy_node' AND write_gate='closed' AND write_opened_at=0`（保留 `active_import_batch_id` 在 JSON 内，`RowsAffected==1`）。

2. **W1 只读验证与真实链路测试隔离**：
   - W1 期间 `write_gate='closed'`，`assertSiteWriteAllowedTx` 数据层拦截一切非白名单写。正式站只做只读与登录冒烟。
   - 真实生成测试只在隔离站 `site_smoke_test`（公网 ingress 444/404 拒绝，只开放宿主机回环 `127.0.0.1:39199`，独立测试采购 uid、支付沙箱 `onlinePay=false`、零 `crossGifts`）。

3. **W2 开闸（`POST /api/apiduo/admin/sites/:site_key/write-gate/open`）**：
   - 权限：Root 主站会话 + 精确主站 Origin + 拒 PAT + `X-Security-Proof`（Context 固定 **`{site_key, cutover_proof_hash, expected_lock_revision}`**）。
   - **统一锁序（发布、回滚、开闸全部一致）**：所有发布（`PublishSiteProfile`）、回滚（`Rollback`）和开闸事务均统一为**先锁 `apiduo_site_profiles` 行（按 `site_key` `FOR UPDATE`），再锁 `studio_sites` 行（`FOR UPDATE`）**（若 `PublishSiteProfile` 原本只在自身表事务内更新，在调用它之前先在外层事务锁 `apiduo_site_profiles` 行 `FOR UPDATE` 再执行发布逻辑，使其与开闸共享同一行锁串行化，确保开闸读到的 `lock_revision` 不会被并发发布插队改变）。
   - 开闸事务内锁齐两行后断言：
     - `studio_sites.cutover_mode == 'w1_stopped' AND write_gate == 'closed' AND write_opened_at == 0`；
     - `apiduo_site_profiles.lock_revision == expected_lock_revision`（请求 Proof Context 传入值）；
     - 磁盘 `takeover-proof-<site_key>.json` 存在、SHA-256 等于 `cutover_proof_hash`（也等于 `studio_sites.cutover_proof_hash`），文件内 `source_sha256`、`import_batch_id` 与当前 `active_import_batch_id` 对应批次一致、`upstream_target == '127.0.0.1:39047'`、`gateway_version` 等于当前 `common.Version`；
     - 数据库当前 `status='active'` 的导入批次（`import_batch_id = 当前有效批次`）行与 `source_sha256` 对应快照完整对账一致，且不存在其它未撤销的 `active` 导入批次。
     - 任一不符返回 **409**。通过后执行开闸 CAS（带 `cutover_mode='w1_stopped' AND write_gate='closed' AND write_opened_at=0 AND cutover_proof_hash=?`）写 `cutover_mode='go_live', write_gate='open', write_opened_at=now`，同事务写 `site_write_gate_open` 审计分录并提交，提交后刷新内存 `write_gate='open'` 缓存。**开闸事务提交即永久失去回切资格**。

4. **W1 回切与二次接管衔接**：
   - 持 `flock` 后第一步执行回切开闩 CAS（`w1_stopped → cutover_rollback_in_progress`，`AND write_opened_at=0`）；`RowsAffected==0` 立即退出不碰 nginx/Node。
   - 在持锁状态下开启短事务执行 §9 第 4 条的「撤销本轮导入批次在线资格」：核验 Go 零业务增量（导入行 `amount_used=0, amount_held=0`，无新建 orders/jobs/holds）后，将这些导入 `studio_grants` 置 `status='superseded'`、`signup_gift_key=NULL`，写 `import_superseded`（delta 全 0）审计分录并把撤销信息归档到 `studio_sites.cutover_proof_json.revoked_imports`（同时把 `active_import_batch_id` 从 `active` 列表移除置为已撤销）。**若发现导入批次已被消耗（存在 `amount_used>0` 或非零 `amount_held`），立即拒绝回切并中止脚本**（保持 Go 权威，绝不把已消耗资产弄丢！）。
   - 恢复 nginx 指向 `3915x` → reload → `docker update --restart=yes <node_c> && docker start <node_c>` → 公网 `/healthz` 200 与源库核验通过 → 执行收尾 CAS `cutover_mode` 写回 `'legacy_node'`（`AND write_opened_at=0`）。
   - **若回切中途失败需恢复 W1（严格按第 4 条边与导入器 `cutover_rollback_in_progress` 模式执行）**：① 持站点排他 `flock`（全程排他权不释放）；② 核验 `write_gate='closed'`、`write_opened_at=0` 且除待撤销的上一轮导入批次（尚未有消耗 `amount_used=0, amount_held=0`）外 Go 侧无其它真实用户业务增量；③ 确保源 Node 已停且源写入已冻结（若之前已重启源 Node 则先重新停掉 `docker stop <node_c>` 并重新确认 `Running=false`），基于最新源库生成最新一致性快照与最新 `source_sha256`；④ 运行导入器（在 `cutover_rollback_in_progress` 模式下分配新的独立 `import_batch_id`、同事务撤销任何未消耗的旧 `active` 导入行并写入最新快照的新 `active` 批次）并做完整对账一致；⑤ 切 nginx 指向 Go 并 reload、通过公网真实域名验证到达 Go；⑥ 生成绑定最新 `source_sha256` 与新 `import_batch_id` 的 `takeover-proof` 及新 `cutover_proof_hash`；⑦ 在事务中（先锁 `apiduo_site_profiles` 再锁 `studio_sites`）CAS `UPDATE studio_sites SET cutover_mode='w1_stopped', cutover_proof_hash=?, cutover_proof_json=? WHERE site_key=? AND cutover_mode='cutover_rollback_in_progress' AND write_gate='closed' AND write_opened_at=0`（前提：`cutover_proof_json` 已写入最新 `active_import_batch_id` 且有效批次对账一致）回到 `w1_stopped`。

5. **W2 之后的故障恢复**：只用维护开关暂停新任务提交（在途任务与支付回调继续结算入账）+ 回滚到兼容相同 `studio_*` schema 的上一 Go 镜像或向前修复；绝不回切旧 Node/SQLite。

---

### 10.3 分阶段实施与门禁

- **阶段 1**：统一 Manifest 合同 + `SiteAccessGuard` + 全局 Passport host-only（`SESSION_COOKIE_DOMAIN=` 置空、`SESSION_COOKIE_TRUSTED_URL` 仅主站/tokenplan/workbuddy）+ `st:` 会话原生侧全拦截 + MFA flow `expectedLoginScope` 三级校验与末次事务策略复核 + 工作台 `/studio/auth/*`。发版生效后一次性吊销当时全部存量活跃会话并通知用户重登一次（Node BFF 自有 `studio_sid` 不受影响）。门禁：三库单测、`TestCodingPlanGate*` 与 604,800 行基准零退化、`markercheck` 预算合规、双向隔离/MFA scope/末次策略并发改开关竞态测试通过。部署走 tag 构建与持锁 `deploy-apiduo-cn.sh`。
- **阶段 2**：账本、任务引擎、支付/退款/争议、开发者 API、前端 `studio` 模块全部上线（`cutover_mode='legacy_node'`, `write_gate='closed'`，11 站 nginx 仍指 Node）。门禁测试矩阵：
  - **三库版本**：SQLite WAL、MySQL 8.2（另测 8.0）、PostgreSQL（最低版与 16，测锁等待后 `floor` 实时钟）、ClickHouse 25.8；全新建表与旧版升级迁移连跑两次，多 NULL 唯一索引（`channel_trade_no`、`dispute_external_id`、`signup_gift_key`）行为一致，布尔列全部参数绑定。
  - **账本**：100 并发不超扣；Capture/Release 前核对 `H == Σ(全部未结hold剩余)`（构造 H 异常被改低场景验证拒绝常规扣减转修复）；`rem_i` 与对照表重放一致；`repair_pending` hold 与无 hold `ledger_repair_open` 台账两类修复载体都能被统一修复 worker 消费并用 `ledger_repair_done:<repair_id>` 唯一完成键结案；修复后 `maybeReleaseReserveBlockTx` 正确复位 `reserve_blocked`。
  - **退款与争议**：`offline` 模式从不进自动发送器；`channel` 模式赢 CAS 者发送一次、恢复者不补发、`refunding` 状态人工取消返回 409；成功终结拒绝 `refund_freezing` 或金额/凭证不匹配；`proportional`/`full_compensated` 金额错误回滚 B 后干净终结；移交争议 `locked_grants` 合并且不丢明细；**先退款部分金额后登记更大净额争议**（如退 30、争议净额 100）验证保持 `open` 并补锁 70 对应面值，不直接 `closed_refunded`；争议裁定不足时记录缺口保持 `open` 不关成 `closed_recovered`；旧 `external_dispute_id` 在关闭后重放查 `dispute_history_json` 幂等返回不重开；`lock_phase` 只用 `pending`/`locked`/`repair_wait`/`closed` 四值且修复完成回 `pending`。
  - **受限 Key 与通用签发**：API 站池在站点非 active、`developer_api=false`、本人池不合格或协议不合格时拒绝签发；存量 Key 迁移盘点无漏标；`scope_class` 非空非 `site_api` 拒绝；普通 `scope_class=''` 在工作台 `/v1/*` 一律 403；`site_api` 在工作台 Host 必须与 `scope_site_key` 相同，在主站/兼容 Host 按绑定站规则放行；`/v1/models` 免选池返回交集；策略变更与密码登录签发并发测试（改密码开关事务未提交前不签出会话）。
  - **W1 回切与二次导入**：模拟回切后源库变化（含新手礼被消费或新增）→ 旧导入行全部变 `superseded` 且 `signup_gift_key` 移交新行不冲突、旧账本分录不改写、新批次与最新 `source_sha256` 完整对账后才允许开闸；有消耗时拒绝回切。支付回调空 `trade_no` 拒绝、锁内先判已履约后查写闸（已履约遇关站仍回 `"success"`）。
- **阶段 3**：逐站按 §10.2 执行 `3d → music → audio → write → marketing → canvas → search → translate → video → future → image`（每站 W2 观察 30 分钟）。
- **阶段 4**：全部 W2 稳定 ≥72h 后移除 11 个已停容器（保留 `/opt/<site>-studio` 与镜像归档 30 天），产出零 Node 取证（容器列表、宿主机 `ps`、`ss -ltnp` 确认 39150–39160 零监听）；`user_domain_studio` 改直读主库 `studio_*`；归档 `/opt/apiduo-merged`；P2 浸泡时钟随 BFF 退役终结并写明数据依据。
- **留档证据**：每站 W2 生成 `cutover-evidence-<site_key>.json`（版本、迁移记录、`source_sha256`/`import_batch_id`、对账、接管证明、开闸回执、冒烟、容器/进程、错误日志）。

## 11. 工作量与排期估算

| 工作包 | 内容 | 预估规模 | 周期（全职） |
|---|---|---|---|
| WP1 统一 Manifest + `SiteAccessGuard` + 会话隔离与 Passport host-only 迁移 | Schema 与 14 站基线、物化快照、`full`/`coding_compat`/`studio` Host 矩阵、host-only 迁移与 `st:` 双向拦截、MFA flow 三级 scope、工作台 `/studio/auth/*` | ~4,200 Go + 3,000 测试 | 5–6 天 |
| WP2 前端 `studio` 迁移与主站统一管理台 | BFF 组件迁入懒加载、TanStack Router 与守卫、自有 `/studio/auth` 登录、`AdminConsolePage` 主站化与 `X-Security-Proof` 交互、7 语 `apiduo/*.json` | ~5,000 TS/TSX + 测试 | 6 天 |
| WP3 多量纲账本 + 资产发布/SSRF + 卡密/新手礼 | 13 表迁移、`ReserveTx/CaptureTx/ReleaseTx/GrantTx`（`rem_i` 分录与期初 `extra_json`）+ 整事务重放、`assertSiteWriteAllowedTx`、账本修复 worker、原子占位发布与 SSRF 客户端 | ~5,200 Go + 4,000 测试 | 7 天 |
| WP4 任务状态机 + loopback + 采购对账 | `prepareJob` 与价格对拍、DB 调度器（`submitting`/`fence_token`/`max_settle_at`/`cancel_requested`）、失联硬截止退款、三本账异步对账与容量公平 | ~4,200 Go + 3,500 测试 | 7 天 |
| WP5 开发者 API + 支付/退款/争议 + 用户业务域原生化 | `CodingPlanToken` `scope_class` 与 `authenticateCodingPlanToken` 内统一闸、epay 专用回调、§7.3-C 完整退款与单争议状态机、`user_domain_studio` 原生化 | ~4,000 Go + 3,500 测试 | 5–6 天 |
| WP6 白名单导入器 + 排他切流脚本 + 演练 | 32 对象导入器（`source_sha256`）、`cutover_mode` 排他与接管证明、回切与开闸互斥演练、取证脚本 | ~2,000 Python/Go + 脚本 | 3–4 天（切流与 72h 观察另计） |
| **合计** | | | **约 5–6 周单人全职；后端（WP3/4/5）与前端（WP2）并行可压至约 3.5 周开发 + 灰度观察期** |

---

## 12. 关键决策总表（与正文一致）

| 议题 | 最终定稿决策（详见对应章节） |
|---|---|
| `tokenplan` 与价格源 | `tokenplan` 只读 Manifest（`notify_only=true`），不改 `user_subscriptions` 列；订阅套餐只认 `subscription_plans`（禁 `static_plans`），工作台 SKU 只认物化 Manifest `static_plans`；`ContentHash` 只哈希物化声明；下单带版本核对 409。canonical 键沿用 `site_image`…/`hub_future`/`workbuddy`/`tokenplan` |
| 会话与密码同步边界 | 全局 `new_api_refresh` 改 host-only 并清旧父域 Cookie，`.env` `SESSION_COOKIE_DOMAIN=` 空、`SESSION_COOKIE_TRUSTED_URL` 仅主站/tokenplan/workbuddy；发版后吊销全部存量活跃会话。工作台 Cookie `__Host-studio_refresh`（`Path=/`、无 `Domain`）+ 自有 `site_key` JWT，`LoginMethod='st:<siteKey>'` 双向拦截，MFA flow 三级 scope 消费前拦截。**部署迁移先持久化 `options` 密码开关行，缺行拒绝签发**；无 MFA 与 MFA 均在会话创建同一 DB 事务内 `FOR UPDATE` 锁读该 `options` 行、锁 `users` 核对 `auth_version`/`status` 并在同 `tx` 复核 `CheckPasswordLoginAllowed` 后才提交，提交后才发本站凭据。工作台 `Origin` 由 `SiteAccessGuard` 对 canonical `public_origin` 校验（不挂原生 `SessionCookieOriginGuard`）；Origin 豁免仅限主站专用验签回调和已登记只接受 Coding Key、不读 Cookie 的精确 `(method, route)`（不看 Bearer 前缀字符串本身） |
| 受限 Key 与 Host | 未知 Host 404；工作台普通 `scope_class=''` 在 `/v1/*` 一律 403 无白名单；`site_api` 静态检查在选池前（关闭全 Host 403 `SITE_KEY_SCOPE_CLOSED` 含 `/v1/models`），`/v1/models` 免选池验 `Protocols` 返回交集；工作台 Host 要求 Host canonical == `scope_site_key`，主站/兼容 Host 按绑定站静态规则；`CreateCodingPlanToken` 四条件（active、developer_api、本人池合格、协议合格）齐才打标否则拒，更新白名单禁改身份列，存量盘点回填或停用 |
| 管理权限 | 只在主站 `https://apiduo.cn` 开放，目标取路径 `:site_key`；卡密/补偿 `RootAuth`+`billing:write`；退款/确认/取消/领取线下执行权/拒付/裁定/开闸 `RootAuth` + 拒 PAT + 精确主站 Origin + `X-Security-Proof`（与 §7.4 表逐字一致：退款含 `exec_mode`/`max_refund_amount_fen`，裁定含 `resolution_id`，开闸为 `{site_key, cutover_proof_hash, expected_lock_revision}`） |
| 账本锁序与归属核对 | 13 表；写方法传 `tx`；先无锁发现关联键再按单调递增层级（`profiles/sites(1)→orders(2)→batches(3)→holds(4)→grants(5)→allocations/assets/ledger(6)`，允许跳层）锁行，禁止核对查询逆序取锁；布尔参数绑定。Capture/Release 在持 grant 锁下按当前已提交+本事务写入核对预扣清单完整、`rem>=0` 及 `H == Σ(全部未结 reserved holds 剩余)`，不符回滚转修复；核对后按 `rem_i` 结算，`settle_seq` 递增写稳定终结键。期初 `initial_grant` 存 `extra_json`，重放取最后基线后按固定对照表累加 |
| 截止与修复闭环 | 常规到期扫描覆盖 `max_settle_at` 与关联 `cancel_deadline`；B 类不可核对保留 hold/allocation/H 原值并置 `repair_pending=true` 或写 `ledger_repair_open` 分流。修复 worker 同时消费两类载体（新异常随机新 `repair_id`、同未结异常在 grant 锁下复用）：只有全部剩余 allocation 有可验证归属且扣减后足额保留其它 hold 的 H 时才在**同一事务**更新 H、U、全部 allocation（不超额标平）、含 `repair_id/grant_id/entry_type` 的 `repair_release`/`repair_capture` 分录、关联非终态 batch 终态收口清除发布资格、`ledger_repair_done:<repair_id>` 完成事件并关 hold；部分无法核对保持分流。结案与解冻同组 grant 锁复核；争议 `repair_wait` 须全部关联 `repair_ids` 完成才回 `pending` |
| 资产与 SSRF | 三值 `visibility`；占位行先行、发布更新同行；commit 未知四条件回查；清理器持 batch 锁隔离仍 `quarantined` 文件。下载与前置转存共用禁代理、IANA 闭式地址表、`Unmap`、固定 IP 拨号 TLS 校验、`internal:` 精确 IP 端口、零凭据 |
| 退款与争议 | `exec_mode` 事务 A 冻结至退役不改方式。`channel` 仅未领取的 `refund_freezing`/`refund_pending` 可取消，`refunding` 取消 409，恢复不补发，失败终结只认官方不可逆失败终态；`offline` 通过 `claim-offline` 在订单锁内领取线下执行权进 `refunding`（领取后禁取消），凭实转凭证确认成功，`refund_voucher_uid` 跨订单唯一约束同事务占用防重。取消与领取共用同一订单锁。成功终结禁从 `refund_freezing` 且须正数实退/明细/凭证匹配（`channel` 须官方成功结果核验）。`uncoveredFen = max(0, channel_net_fen - 已确认现金退款累计)`（含 `proportional` 成功实退），`uncoveredFen=0` 才释放剩余 V 关 `closed_refunded`；目标量按 `ceilDiv` 防正数净额折成零件抹零，`remainingQty[u]=max(0,targetQty[u]-recoveredQty[u])` 扣实持 V 补锁增量，补锁评估完一律写 `locked`，移交/失败回 `pending`；裁定用 Proof 绑定的唯一 `resolution_id` 区分轮次（同轮重试返回已提交结果），`dispute_settle`/`dispute_unlock_extra` 键含 `(external_dispute_id, resolution_id, grant_id)`；裁定后 `remainingQty` 全 0 才 `closed_recovered`，否则保持 open 回 `pending`/人工追偿；`lock_phase` 仅四值、关闭原子清归属写 `closed`；旧争议号查 `dispute_history_json` 防重开；`dispute_locked_grants_json` 只记真实 V；`reserve_blocked` 仅由 `maybeReleaseReserveBlockTx` 三条件 AND 复位 |
| 切流回切与二次导入 | 每次接管在排他锁下分配独立随机 `import_batch_id` 并持久化（不由源哈希派生，源哈希相同的新轮也用新 ID；同轮重试复用）；导入行 `legacy_uid` 含 `import_batch_id`，新手礼用独立可空 `signup_gift_key`。回切零消耗核验后先撤旧批次置 `superseded` 清礼包键再让新行插入；导入器允许 `legacy_node` 和（持排他锁、零增量、源 Node 已停且最新快照对账前提下的）`cutover_rollback_in_progress`；中断恢复 W1 须重新快照导入新批次、对账、切 Go 验证、生成新接管证明后 CAS 回 `w1_stopped`（五边转换图全文一致）；开闸统一先锁 `apiduo_site_profiles` 再锁 `studio_sites` 校验有效批次对账 |

---

## 13. 红线自检清单（每个实施 PR 必过）

- [ ] `tokenplan` 的 `site_key`/`pool_kind`/`window_mode` 不变，`workbuddy` 三池不回归；价格单一真源；不 SQL 改 `users.quota`；不动 `ap7636probe`（uid 262886）与 `probeplay1109`（uid 4）；导入按 `external_id` 映射。
- [ ] 密码开关 `options` 持久行部署时先落库（缺行拒签发），所有开关与策略变更走同一行锁边界；工作台两条登录路径均在创建会话同一 `tx` 内锁读开关行与用户 `auth_version` 并在 `tx` 内复核密码策略后提交。Cookie `__Host-studio_refresh`（`Path=/`、无 `Domain`）与全局 Passport host-only 不混用。
- [ ] `SiteAccessGuard` Origin 豁免仅限主站验签回调和已登记纯 Coding Key 路由（精确 method+route，不看请求头前缀字符串），其余工作台写请求严格对 canonical `public_origin` 匹配；不挂原生 `SessionCookieOriginGuard`。
- [ ] `CreateCodingPlanToken` 四条件全合格才打 `site_api`，更新禁改身份列，存量盘点；工作台普通 Key 全拒，`site_api` 校验 Host==`scope_site_key`；静态检查在选池前；`/v1/models` 免选池。
- [ ] Capture/Release 持 grant 锁后核对 `H == Σ(全部未结 reserved holds 剩余)` 与 allocation 完整非负，`settle_seq` 稳定终结键，`rem_i` 全额结算；布尔参数绑定；锁序单调可跳层，清扫/修复从独立新事务跑。
- [ ] 修复只在全部 allocation 可归属且足额保留其它 hold 的 H 时同一事务更新 H/U/全部 allocations/batch 终态清除发布资格/带 entry_type 的 repair 分录/`ledger_repair_done` 并关 hold，部分不能核对保持分流；`repair_id` 未结复用已结不复用；`repair_wait` 全关联修复完成才回 `pending`。
- [ ] 退款 `exec_mode` 冻结不改；`channel` 进入 `refunding` 后取消 409 无「无单取消」例外；`offline` 领取线下执行权进 `refunding` 后取消 409；`refund_voucher_uid` 跨订单唯一约束同事务占用；成功终结禁 `refund_freezing` 且凭证匹配；取消与领取同一订单锁。
- [ ] 争议 `uncoveredFen` 含比例退款实退累计，为 0 才 `closed_refunded`；目标 `ceilDiv` 不抹零件为 0，`remainingQty` 扣实持 V 补锁、补锁完写 `locked`、移交回 `pending`；裁定按 `resolution_id` 分轮（重试幂等），键含 `resolution_id`，`remainingQty` 全 0 才 `closed_recovered` 否则保持 open；`lock_phase` 仅四值、关闭清归属；旧号查历史防重开；`reserve_blocked` 只由 `maybeReleaseReserveBlockTx` 三条件 AND 写。
- [ ] `import_batch_id` 每轮独立持久化（同哈希新轮也不同），撤销旧批次置 `superseded` 并清 `signup_gift_key` 后才插新行；导入器支持 `legacy_node` 与符合排他/零增量/源 Node 停止条件的 `cutover_rollback_in_progress`；中断恢复 W1 走「最新快照导入→对账→切 Go→新证明→CAS 回 `w1_stopped`」；开闸先锁 `apiduo_site_profiles` 再锁 `studio_sites` 并核验有效批次对账。
- [ ] 上游改动 ≤3 块/文件并同步 `.apiduo/merge-budget.txt`；提交带 `[skip release]`；部署持锁 `deploy-apiduo-cn.sh`；三库与 CH 测试、`TestCodingPlanGate*` 与 604,800 行基准通过。
