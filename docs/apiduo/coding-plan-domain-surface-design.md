# Coding Plan 独立域名与门面（Surface）设计

> 日期：2026-12-17。来源：用户提出「codingplan 后面可以单独配置个域名；1. 支持跟 apiduo 一起运营；2. 也要支持独立运营（codingplan 本身客群需要的功能更简单）」。
> 本文只回答「同一份 Coding Plan 如何同时支持联合运营与独立域名运营」；计费、窗口、令牌、并发等产品/引擎设计见 `coding-plan-codex-claude-design.md`。

## 0. 结论先行

- **域名是部署层的事，不是应用层的事**：应用不写死域名；一个实例（或一次请求）只认一个只读的「门面」配置 `surface ∈ {full, coding}`，取自环境变量，不进数据库。
- **同一份代码、同一个镜像、同一个前端 bundle**：`surface` 只决定「壳长什么样、哪些路由可达、支付完成回哪、默认落地是谁」。计费、订阅、令牌、窗口、渠道、接口一套，不 fork 前端或后端。
- 三种落地形态：

| 形态 | surface | 域名 | 数据 | 适用 |
|---|---|---|---|---|
| **联合运营**（已有雏形） | `full` | apiduo 域名 | 共用 apiduo 实例 | 现在：系统设置→扩展→Coding Plan、侧栏入口、`/coding-plan` + `/coding-plan/console` |
| **独立运营**（推荐默认） | `coding` | 自有域名 | 独立实例、独立库与渠道 | 客群简单：落地→登录→订阅→令牌→接入；无钱包、模型广场、Playground |
| **双域名同实例**（可选，P2） | 按 Host | 两个域名指向同一实例 | 共享账号/计划/渠道/支付 | 只有「独立门面 + 共用 apiduo 账号」是硬需求时才做；要动会话 Cookie，代价最高 |

- **推荐**：先把 `surface=coding` 的极简壳做出来（独立实例形态，随 P1「可卖」一起落地）；双域名同实例留到确有共享账号诉求时再做，不预先投入。

## 1. 第一性原理：三个概念分开

| 概念 | 回答什么 | 由谁决定 | 变化频率 |
|---|---|---|---|
| 实例（instance） | 一份进程 + 一份库 + 一套渠道与支付配置 | 部署 | 低 |
| 域名（origin） | 用户从哪个地址进来；支付回跳、邮件、文档里的绝对链接 | nginx + DNS + `server_address` | 低 |
| 门面（surface） | 同一实例对外的产品面：壳、可达路由、默认落地、支付回跳路径 | 实例级只读 env（可选 Host 映射） | 发布级 |

三条不变量（三种形态通用）：

1. **一套业务与接口**：数据模型（`SubscriptionPlan` / `UserSubscription` / `CodingPlanToken` / `CodingPlanReservation`）与接口（`/api/subscription/*`、`/api/apiduo/coding-*`、`/v1/*`）不因门面分叉。
2. **`surface` 不是权限边界**：鉴权仍由 `UserAuth` / `AdminAuth` / 角色 / PAT scope 承担；隐藏页面不等于授权。门面只决定「给谁看什么、点了往哪跳」，不改变任何接口的可访问性。
3. **门面不写进数据库**：它改的是整站路由表，放 admin 选项里一次误点就能把全站藏掉；且「同实例两个域名」按 Host 区分，DB 开关表达不了。

## 2. 两种运营形态对比

| 维度 | 联合运营（`full`） | 独立运营（`coding`） |
|---|---|---|
| 域名 | apiduo 主域名 | 自有域名（如 `coding.example.com`） |
| 壳 | apiduo 全站壳（侧栏 + 顶栏） | 极简壳（顶栏 + 内容 + 页脚），无侧栏/命令面板/通知铃铛 |
| 落地页 | `/coding-plan`（公开） | `/` |
| 控制台 | `/coding-plan/console` | `/console` |
| 入口 | 侧栏 Personal → Coding Plan；系统设置→扩展→Coding Plan | 落地页 CTA；登录后默认 `/console` |
| 账号 | apiduo 账号 | 本实例账号（独立实例） |
| 支付 | 钱包余额 + 网关 | 网关直付（独立实例可不开放余额充值） |
| 数据 | 与 apiduo 同库 | 独立库、独立渠道、独立支付配置 |
| 管理入口 | 系统设置全部 | 仅直链 `/system-settings/site/coding-plan`（root） |
| 外露功能 | 全站 | 仅第 2.1 节清单 |

### 2.1 独立门面的最小闭环

对齐设计稿 §13.4 的转化指标「支付 → 首次成功调用 < 5 分钟」：

```text
看价（/ 落地页）
  → 注册/登录
  → 选档下单（网关直付）
  → 控制台看订阅余量 + 建令牌（明文只出一次）+ 复制接入命令
  → 首次调用成功
```

**允许（coding 门面白名单）**：

| 路径 | 说明 |
|---|---|
| `/` | 深色落地页：价值主张、三档定价（相对锚定 + 周期）、模型墙、信任区、FAQ |
| `/docs`（P2） | 接入文档：Claude Code / Codex CLI / Cursor 一图流 |
| `/sign-in` `/sign-up` `/forgot-password` `/reset-password` `/oauth/*` | 登录注册与第三方登录 |
| `/console` | 我的订阅（月 / 5h / 周 / 并发快照与余量）、令牌 CRUD、接入命令、用量 |
| `/security` | 改密、2FA、会话管理 |
| `/privacy-policy` `/user-agreement` | 法务页 |
| `/setup` | 全新实例首启初始化 root（不放行则独立实例无法初始化） |
| `/403` `/404` `/500`、error 组件 | 错误页 |

**拦截（coding 门面下重定向 `/`）**：`/wallet`、`/playground`、`/pricing`（单模型价目表）、`/dashboard/*`、`/chats`、`/keys`、`/usage-logs/*`、`/billing`、`/task-plugins`、`/rankings`、`/about`、`/connect/*`、`/announcements`、`/users`、`/channels`、`/models/*`、`/system-settings/*`（只放行 `site/coding-plan`）等全站页面。

**管理面**：独立门面不渲染任何管理入口；root 登录后直链 `/system-settings/site/coding-plan` 可达（配置档位 + 全局开关）。运营数据页（P2 控制台「运营」Tab）同一例外。

## 3. 门面配置模型

### 3.1 环境变量（新文件 `common/apiduo_surface.go`，纯读 env，无 DB）

| 变量 | 取值 | 说明 |
|---|---|---|
| `APIDUO_SURFACE` | `full`（缺省）\| `coding` | 实例默认门面。非法值启动失败（fail fast），不静默回退 |
| `APIDUO_CODING_HOSTS` | 逗号分隔 host，可选 | 仅双域名同实例用：`ForHost(r.Host)` 命中即 coding，否则回落到 `APIDUO_SURFACE` |
| `APIDUO_CODING_PUBLIC_ORIGIN` | 绝对 http(s) origin，可选 | 独立域名与 `server_address` 不同时，用于令牌接入命令/文档片段/付款回跳；缺省取 `server_address`，再缺省取请求 Host |

### 3.2 应用内曝光

- `GET /api/status` 增加 `surface` 与 `coding_public_origin`。落点：`controller/misc.go` 的 `data["login_theme"]` 同位置（map 字面量之后单独赋值，不动上游字面量对齐）。加 `APIDUO:coding-surface` 标记块。
- 前端 `useSurface()` 读 `/api/status` 的同一查询缓存（`ensureStatus`），**不新增请求**；未加载或字段缺失一律按 `full`（现网行为零变化）。

### 3.3 支付回跳

- 现状：`controller/return_path.go` 的 `paymentReturnPath(suffix)` 恒为 `server_address + suffix`，订阅支付的 Stripe success/cancel 与 Epay 回跳全部去 `/wallet?pay=...`。
- 改：`paymentReturnPath` 按当前请求的门面返回：coding → `/console`，full → `/wallet`（查询串原样保留：`pay=success|pending|fail`）。落点 `return_path.go` 一块标记。
- 控制台需处理 `?pay=` 查询：提示支付结果并刷新当前订阅（full 门面由 `/wallet` 页面处理，现状不动）。
- 登录后默认跳转：coding 门面默认 `/console`；full 门面维持现状。

### 3.4 匿名公共计划列表（落地页前置项）

- **缺口**：`GET /api/apiduo/coding-plans` 现挂在 `UserAuth()` 下，未登录访客看不到档位 → 两个门面的公开落地页都无法渲染定价。
- 建议新增匿名只读接口 `GET /api/apiduo/coding-plans/public`（或 `/api/apiduo/coding-plan/public-plans`，二选一后写进 §8.22.1）：只返回公开字段（id/title/subtitle/price/currency/total/协议/模型前缀/窗口/并发/令牌上限）；全局开关关闭或支付合规未确认返回空列表；复用现有匿名限流中间件，不新造口径；不在 PAT scope 表内（匿名路由）。
- 原 `UserAuth()` 下的列表保留给控制台/其他已登录场景。

## 4. 前端落点（同一 bundle）

| 文件 | 改动 | 归属 |
|---|---|---|
| `features/apiduo-coding-plan/lib/surface.ts` | `useSurface()`、`codingPlanPath(surface, 'landing' \| 'console')`：full → `/coding-plan`、`/coding-plan/console`；coding → `/`、`/console` | 新 |
| `routes/__root.tsx` | `beforeLoad` 内加一块守卫：coding 门面且 `location.pathname` 不在白名单 → `redirect({ to: '/' })`（唯一总闸） | 上游，标记块 |
| `routes/index.tsx` | `surface === 'coding'` 渲染 `CodingPlanLanding`，否则 `Home` | 上游，标记块 |
| `routes/_authenticated/route.tsx` | coding 门面：`component` 换 `CodingStandaloneLayout` 而不是 `AuthenticatedLayout`（`beforeLoad` 的登录校验共用） | 上游，标记块 |
| `routes/_authenticated/console.tsx` | `/console`：full 门面重定向 `/coding-plan/console`；coding 渲染 `CodingPlanConsole` | 新，自有 |
| `routes/_authenticated/coding-plan/console.tsx` | coding 门面重定向 `/console` | 已有，小改 |
| `features/apiduo-coding-plan/standalone/coding-shell.tsx` | 极简壳：顶栏（品牌 / 文档 / 语言 / 主题 / 登录或头像菜单）+ 内容 + 页脚；无侧栏、无命令面板、无通知铃铛、无公告弹窗 | 新 |
| `features/apiduo-coding-plan/landing/`（P1） | 深色落地页组件，从 HTML 原型迁入；`/`（coding）与 `/coding-plan`（full）共用 | 新 |
| `features/apiduo-coding-plan/console/coding-plan-console.tsx` | 处理 `?pay=` 查询；补「令牌 / 接入 / 用量」Tab（P1） | 已有，扩 |
| `routes/__tests__/surface-guard.test.ts`（新） | 遍历 `routeTree`：coding 白名单外的页面必须被守卫拦截；full 门面行为不变 | 新 |

- `routeTree.gen.ts` 用 `@tanstack/router-generator` 重新生成（`autoCodeSplitting`），不手改。
- 全站页面组件不改：仍在 bundle 里，但被守卫挡住；生产 code-splitting 下未访问的 chunk 不会下载。
- `/setup` 保持原样（root `beforeLoad` 白名单放行）。

## 5. 后端落点与合并面

| 文件 | 改动 | 归属 |
|---|---|---|
| `common/apiduo_surface.go` | surface 解析：`SurfaceFromEnv`、`SurfaceForHost`、`CodingPublicOrigin` | 自有 |
| `controller/misc.go` | `APIDUO:coding-surface` 标记块：`data["surface"]`、`data["coding_public_origin"]` | 上游标记 |
| `controller/return_path.go` | `paymentReturnPath` 按门面返回 `/console` 或 `/wallet` | 上游标记 |
| `controller/apiduo_coding_plan.go` | 匿名公共计划列表 handler（复用公开视图） | 自有 |
| `router/apiduo_routes.go` | 匿名路由登记 + 限流中间件 | 自有 |
| `middleware/access_token_routes.go` | 匿名路由不进 PAT 表；需确认 `TestAccessTokenRouteRulesCoverEveryDashboardRoute` 口径（若它要求全部 panel 路由登记则登记为匿名规则，按测试实际约定） | 视测试而定 |

合并预算：新增上游标记约 4 块（misc.go、return_path.go、routes/index.tsx、routes/_authenticated/route.tsx）/ 约 +35 行；验收后更新 `.apiduo/merge-budget.txt`。

## 6. 部署形态

### 6.1 独立实例（独立运营推荐）

- 同镜像；新增env：`APIDUO_SURFACE=coding`。其余与普通实例一致：独立 `SQL_DSN` / Redis（可共用 CH）、独立渠道与支付配置。
- `server_address = https://<coding 域名>`（支付回跳、OAuth 回调、邮件链接都以它为准）；`SESSION_COOKIE_SECURE=true` + `SESSION_COOKIE_TRUSTED_URL=https://<coding 域名>`；第三方 OAuth 后台登记新回调地址。
- nginx：`server_name <coding 域名>` → 本实例端口；端口只绑 `127.0.0.1`。
- 首启：`/setup` 建 root → 直链 `/system-settings/site/coding-plan` 录档位并打开开关 → 配支付 → `/` 可看价可下单。
- **换域名零代码**：改 nginx + `server_address`（与可选 `APIDUO_CODING_PUBLIC_ORIGIN`）即可；应用无硬编码域名。
- 代价：账号、计划、渠道、支付配置与主站各一套；P2 可做「计划 JSON 导出/导入」减负。

### 6.2 双域名同实例（可选，P2）

- 同实例 + `APIDUO_CODING_HOSTS=coding.example.com`；nginx 第二个 vhost 指向同一 upstream，**必须透传 Host**，且实例端口不得公网直连（否则 Host 头可被客户端自填——只影响他自己的渲染，但仍是预期外输入）。
- 共享账号的前提是会话 Cookie 跨域：现状会话 Cookie 是 host-only（`common/session_cookie.go` 无 `Domain` 支持）。两条路：
  1. 两域各登录一次（零认证改动，但「共享账号」体验打折）；
  2. 给会话 Cookie 加 `Domain`（如 `.example.com`）——触达认证/CSRF，按仓库规则需 OWASP 对照与安全评审，**不建议 P1 做**。
- 现实约束：只有两个域名同属一个父域、且接受补 `Domain` 支持时才值得做；否则独立实例更干净。

## 7. 分期

- **P0（已完成）**：模块进系统设置→扩展、控制台 `/coding-plan/console`、侧栏入口——即 `full` 门面形态。本设计不改 P0 已落代码。
- **P1（可卖 + 独立门面）**：`APIDUO_SURFACE` + `/api/status` 字段；`useSurface()`；`__root` 守卫 + 极简壳 + `/console` 路由；`paymentReturnPath` 按门面；匿名公共计划列表；落地页组件（先在 `full` 的 `/coding-plan` 上线，coding 的 `/` 复用同一组件）。
- **P2（可选）**：`APIDUO_CODING_HOSTS` + Cookie `Domain`（含安全评审）；`coding_site` 品牌覆盖（仅双域名需要）；计划导出/导入；独立站 SEO/OG（按门面注入 title/meta）。

## 8. 验收

- **full 门面零回归**：缺省 `surface=full`，现有测试与路由行为不变。
- **coding 门面**（`APIDUO_SURFACE=coding` 起实例）：
  - 匿名 `/` 可见落地页与价格（匿名公共计划接口）；开关关闭时显示不可售空态。
  - 未登录访问 `/console` → `/sign-in?redirect=/console`，登录后回 `/console`。
  - 直接输入 `/wallet`、`/playground`、`/pricing`、`/dashboard/overview`、`/usage-logs/common`、`/keys` → 重定向 `/`。
  - `/security`、`/privacy-policy`、`/user-agreement`、`/setup`、`/oauth/*` 可达；`/setup` 在全新库可完成初始化。
  - root 直链 `/system-settings/site/coding-plan` 可达且可保存；非 root 不可达。
  - 支付完成回跳 `/console?pay=success` 并提示、刷新订阅；`/v1/messages`、`/api/apiduo/coding-plan*` 不受门面影响。
  - 壳内无侧栏、无命令面板、无通知铃铛。
- **双域名**（若做）：两个 Host 分别得到对应门面；伪造 Host 只影响自己渲染；跨域会话行为与所选方案一致。

## 9. 待拍板

1. ~~独立运营首选「独立实例」还是「同实例双域名共享账号」？~~ **已定（2026-12-17）：先按方案 B（同实例 + 分组 + full 门面）起步，A 为演进目标，见 §11。**
2. 独立站品牌：沿用 apiduo 的 `system_name`/`logo`，还是独立品牌（独立实例直接在系统设置里配；同实例双域名需 `coding_site` 覆盖）。
3. 独立站是否需要单模型价格页（`/pricing` 只展示模型墙与价目、不按 token 售卖）？
4. 匿名公共计划接口路径：`/api/apiduo/coding-plans/public` 还是 `/api/apiduo/coding-plan/public-plans`（定一个后回写设计稿 §8.22.1）。

## 10. 追问：多实例成本与「分组区分」（Codex deep 咨询，2026-12-17）

> 全文见 `docs/apiduo/coding-plan-surface-codex-advice-2026-12-17.md`（含调度方对代码事实的核对）。

### 10.1 结论摘要

- **多实例贵不贵**：现有已跑两个独立实例（jieapi.com / jieapi.cn，同镜像、各自库/渠道/用户），新增一个 Coding Plan 实例的边际成本是「多一个运行目标 + 一套配置」，不是从零建体系；**不构成阻止独立运营的理由**。但首次接入（第二套库、支付/回调、OAuth 回调、渠道录入、备份监控）会拖慢上线，且独立实例无法省掉两套库/Redis/渠道/支付/用户池/对账的持续成本。
- **分组能做什么**：路由（`tokens.group` → `UsingGroup` → `channels.group` 过滤，即设计稿的 `group=coding` 渠道池）、计价（`GroupRatio` / `GroupGroupRatio` / 个人折扣覆盖；`preConsumedQuota` 已含 groupRatio ⇒ 会改变订阅额度消耗速度）、令牌准入（`UserUsableGroups` + `ContainsGroupRatio`）。
- **分组不能做什么**：独立域名、极简门面、独立控制台、隐藏钱包/广场/Playground（前端无任何按 group 的可见性机制，已核实）、独立账号池、独立故障边界、支付回跳。**分组是路由/计价/准入维度，替代不了「门面（页面形态）与域名」。**
- **Codex 推荐路径**：起点 **方案 B**（同实例 + `coding` 令牌/渠道分组，先验证需求），同时按方案 A 的 `surface` 约束设计接口与前端边界；一旦独立域名、独立门面、独立渠道/支付主体或独立账号池成为硬需求，直接切 **方案 A**（同镜像 `APIDUO_SURFACE=coding` 独立实例）。方案 C（同实例双域名）只有共享账号是硬需求、同父域可控、且愿处理 Cookie/CSRF/双 Host 回跳时才考虑。若只要「更简单入口」而暂不需要独立域名，**方案 D（同实例 + 分组 + 单域极简子站）**即可，但不算独立运营。

### 10.2 采用分组时必须配套的闸门（并入 P1 清单）

1. `coding` 分组只给 Coding Plan 令牌与 `coding` 渠道池用；不新增 `coding` 用户全局分组作为权益来源，不用 `UpgradeGroup` 开通权益。
2. Coding 令牌固定 `group=coding`：禁 `CrossGroupRetry`、禁 `AutoGroups`/`auto` 回落、禁空 group 降级；`coding` 渠道缺失时失败关闭，不回退默认组。
3. **订阅额度与组倍率解耦**：`coding` 组倍率必须为 1 或订阅计费分支显式忽略 `GroupRatio`/个人折扣（否则同一档位不同用户消耗速度不同、改倍率影响存量、退款对账无法还原）；若选择不解耦，必须购买时快照并全链路一致。
4. 协议与模型白名单只能靠 `UserSubscription` 快照校验，渠道分组不表达白名单。
5. 任务插件、固定渠道、重试等旁路路径也要继承 `coding` 分组约束（`ContextKeyTokenGroup` / `ContextKeyUsingGroup`）。
6. 独立门面能力（`surface`、匿名计划接口、`paymentReturnPath` 按门面）仍按 §3–§5 实现；方案 B/D 阶段可只启用 `full` 与子站形态。

### 10.3 对本文档的修订

- §0 的「独立运营（推荐默认）」改为**演进目标**而非起步形态；起步可按 Codex 建议在现有实例上先做「分组 + full 门面（已有 `/coding-plan` 落地与 `/coding-plan/console`）」，把 `surface=coding` 实例留作按下节触发条件启用。
- 方案 D（同实例 + 分组 + 单域极简子站）待拍板：若选它，`/coding-plan` 下使用独立的 `_standalone` 路由组（不套 `AuthenticatedLayout`），而不是实例级 `APIDUO_SURFACE`；`surface` 的 `coding` 值仍保留给独立实例。
- 切换触发条件（可观测）：需要独立支付主体或独立财务对账 / 渠道成本与故障响应需完全分离 / 主站发布或 Redis/DB/渠道波动已影响 Coding Plan / 需要独立账号池 / 主站页面明显干扰 Coding Plan 转化 / 需要独立品牌域名与支付后直达 `/console`。

## 11. 决策记录

### 2026-12-17：先按方案 B 起步

- 用户拍板：**先按 B**（同实例 + `coding` 令牌/渠道分组 + 现有 full 门面 `/coding-plan`、`/coding-plan/console`），不先起独立实例。A（独立实例 `APIDUO_SURFACE=coding`）保留为长期演进目标，触发条件见 §10.3。
- 据此：
  1. `surface` 环境变量、Host 映射、极简壳、`paymentReturnPath` 按门面、匿名公共计划接口等 A 型能力**暂缓**；§3–§6 保留为演进设计。
  2. §10.2 的六条分组闸门作为 P1 起步的必做项：Coding 令牌固定 `group=coding`（独立于 `users.group`，不用 `UpgradeGroup` 开通权益）、禁 `CrossGroupRetry`/`AutoGroups`/空组回落、`coding` 渠道组缺失时 fail closed、订阅额度与组倍率解耦（`coding` 组倍率必须为 1 或订阅计费忽略倍率）、白名单只靠订阅快照、旁路（固定渠道/任务插件）同样继承组约束。
  3. 第一个切片为**专用令牌生命周期**（`sk-coding-*` 生成/哈希/一次性明文/绑定订阅/令牌数上限/吊销/暂停/过期/收窄协议），随后是身份接入与分组约束、预扣闸门（协议、模型、5h、周、并发）、购买接线与结算退款。
  4. 方案 D（同实例 + 单域极简子站）与 §9 其余待拍板项（品牌、单模型价目页、匿名计划接口路径）**留待 B 验证后再定**。
