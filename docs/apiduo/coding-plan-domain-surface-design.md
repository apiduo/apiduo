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

## 12. 控制台信息架构与独立视觉（2026-12-18 落地）

> 需求：用户先要求「优化下页面布局 可以参考成熟产品比如智谱」，随后明确「独立页面为啥不炫酷一些 风格可以跟 apiduo 完全不一样」。本节记录落地形态。

### 12.1 信息架构（两个门面共用 `CodingPlanConsole`）

| 分栏 | 内容 | 说明 |
|---|---|---|
| 套餐概览 | 套餐状态条（名称 / 生效徽标 / 有效期 / 快照说明）+ 四张同权额度卡（月额度、短窗口、长窗口、并发上限）+ 重置条（仅 `reset_total > 0`）+ 协议/模型标签 | 用量 ≥90% 进度条转警示红；并发 ≤12 时画槽位格；空态给占位卡并直接接在售套餐 |
| API 令牌 | 令牌表（名称+创建时间 / 掩码 / 状态 / 协议 / 最近使用 / 操作）；「创建令牌」弹窗（只有令牌名称；多订阅时多一个订阅选择）；一次性明文弹窗；吊销确认 | 创建时不再让用户选协议：留空由服务端按订阅快照授予全部支持协议；最近使用与创建时间精确到分钟 |
| 接入指南 | Base URL 置顶可复制；Claude Code / Codex CLI 两张命令卡各自可复制；支持协议路径；`sk-coding-` 使用提示 | Base URL 取 `coding_public_origin` |
| 套餐与续费 | 在售档位卡片网格（价格 / 周期 / 月额度 / 双窗口 / 并发 / 令牌 / 重置 / 协议 / 模型 / 立即订阅） | 第二个档位高亮推荐；限购展示计数 |

- **联合门面（full）：分栏放在 apiduo 侧边栏，采用与「系统设置」同一套钻取视图（Vercel/Cloudflare drill-in）**。从侧栏「Token Plan」入口进入 `/coding-plan/console` 后，侧边栏整列换成该工作区的上下文导航：顶部「← 返回控制台」（`SidebarViewHeader`，指向 `/dashboard/overview`），下方一组四个分栏（套餐概览 / API 令牌 / 接入指南 / 套餐与续费），由 `CodingPlanSidebarNav` 自绘；**顶栏主导航（主页 / 控制台 / 模型广场 …）保持原样**，随时可以回到主控制台。侧栏常驻（`≥768px`）；`<768px` 收成抽屉（顶栏 Toggle Sidebar 打开后仍是同一组导航），页面内显示横向可滚兜底分栏条 `.cs-fallback-tabs`。
- **独立门面（coding）：同样有左侧霓虹导航**（`CodingShellSidebar`，`standalone/coding-shell-sidebar.tsx`）。桌面端（`≥1024px`）在极简壳内左侧常驻 252px 霓虹侧栏：顶部品牌区（点击回落地页 `/`），`TOKEN PLAN` 分组四个分栏（套餐概览 / API 令牌 / 接入指南 / 套餐与续费），`个人` 分组放「安全与访问」；`<1024px` 侧栏收成左侧抽屉，由玻璃顶栏左端的菜单按钮呼出（点导航项 / 遮罩 / Esc 关闭）。顶栏左侧展示当前页标题（`Token Plan` / `安全与访问`），右侧保留 LIVE、语言切换与头像菜单。此前独立门面放在顶栏的胶囊分栏（`CodingPlanTopTabs`）已移除，页面内兜底分栏也不再显示。
- 分栏状态写入 `?tab=overview|tokens|guide|plans`（overview 省略），侧栏 / 顶栏 / 兜底条与页面共用 `lib/console-tab.ts`（`useSyncExternalStore` + 自定义事件，刷新 / 前进后退保持）；侧栏项是真实 `<a href>`（新标签页可直开），普通左键拦截走 `setCodingPlanTab` 无刷新切换。
- 上一轮「顶栏导航位替换为四个分栏 + 隐藏主导航侧栏」的做法已废弃：它让用户无法从页面回到主控制台，也丢掉了全站导航；分栏回到侧边栏后，顶栏「控制台」与侧栏「返回控制台」两个出口都在。
- 页头与内容列同宽对齐：`SectionPageLayout` 页头在控制台根节点之外，由 CSS `main:has(.cs-console-root) > div:first-child { max-width: 1312px; margin-inline: auto; padding-inline: 12px/16px }` 让标题与 80rem 内容列左缘对齐（否则宽屏下标题贴主区左缘、内容居中会错位 60px+）。
- 含两类门面：coding 门面 `/console`、full 门面 `/coding-plan/console`。

### 12.1.1 从主页进入 Token Plan

- **联合门面（full）**：`/api/status` 新增 `coding_plan_enabled`（仍复用 `coding_plan_display_name` 块），前端 `status-query` 映射为 `systemConfig.codingPlanEnabled`。全局订阅套餐开关开启时，`useTopNavLinks` 在主导航「控制台」之后插入一项 —— 标题取配置的显示名（默认 `Token Plan`），**登录用户直达 `/coding-plan/console` 工作区，匿名访客先到 `/coding-plan` 落地页**（落地页 CTA 再引导登录/控制台）；开关关闭时不展示该入口。顶栏 `PublicHeader`（主页 / 落地页）与 `AppHeader`（控制台内页）共用这份链接列表，因此两处同时出现。
- **独立门面（coding）**：`/` 本身就是落地页，已登录的顶栏 / 侧栏品牌与 CTA 直达 `/console`；无需额外顶栏入口。

### 12.2 双主题视觉体系（`features/apiduo-coding-plan/standalone/coding-surface.css`）

同一套 `cs-*` 结构类按门面分流两套皮肤，**深色霓虹只属于独立门面**，嵌在 apiduo 控制台里的联合门面跟随主站明暗主题：

| 门面 | 根节点类 | 视觉 |
|---|---|---|
| coding（独立运营） | `.cs-surface` | 深空底 `#05060D` + 主渐变 `#7C5CFF → #4ED3FB → #47E27C`；极光/网格画布、玻璃顶栏（品牌渐变块 + `LIVE` 呼吸点 + 胶囊导航、无主题切换）、渐变描边状态条、四张额度卡各自色相辉光、渐变主按钮、深色弹窗 |
| full（联合运营） | `.cs-plain` | 不改任何主题变量，全部回落到 apiduo 的 `--card / --border / --primary / --muted / --success / --warning / --destructive`，随用户主题（浅色/深色）自动切换；卡片、标签、进度条、表格、状态徽标与 `Card`/`Badge`/`Table` 一致；主按钮回主色、无渐变无辉光 |

- `.cs-surface` 覆盖 Tailwind 主题变量让共享 `Button`、`Dialog`、`Table`、`Input`、`Checkbox` 自动换装，不 fork 组件；`.cs-plain` 的覆盖规则追加在文件尾部，按 CSS 级联覆盖掉霓虹声明（卸载层样式优先于 Tailwind utilities 层）。
- **弹窗在 body portal 里，不继承根节点主题类**：`CodingPlanTokensCard`、`CodingPlanPurchaseDialog`、重置确认框按 `useCodingSurface()` 决定是否把 `cs-surface cs-dialog` / `cs-btn-glow` / `cs-token-plaintext` 传给弹窗；full 门面走默认 Dialog 样式。
- 标题与主按钮位于 `SectionPageLayout` 头部（在控制台根节点之外），由 `CodingPlanConsole` 按门面决定是否加 `.cs-title` / `.cs-btn-glow`，不能靠祖先类作用。
- 落地页（`landing/coding-plan-landing.css`，`.cpl-root`）仍是极光深色系，独立门面 `/` 与 full 门面 `/coding-plan` 共用（这是营销页，不嵌在控制台壳里）。
- 上一轮「full 门面内嵌时自带深色画布 `.cs-console-root`」的做法已废弃：深色块嵌在白色 apiduo 外壳里与整体风格格格不入，根因是只换了颜色没按门面分流，现改为双主题。

### 12.3 验收

- 独立门面（`APIDUO_SURFACE=coding`）：左侧霓虹导航四栏 + 安全与访问、点击切换 `?tab=tokens` 与高亮同步、概览/令牌表/安全页正常；移动端 390px 下顶栏菜单呼出抽屉、`overflowX=false`，点分栏切换并自动关闭抽屉；截图 `docs/apiduo/e2e-coding-surface-screens/console-sidebar/03-coding-shell-sidebar-overview.png`、`04-coding-shell-sidebar-security.png`、`05-coding-shell-mobile-drawer.png`。
- 联合门面（`full`）：从侧栏进入 Token Plan 后侧栏显示「返回控制台 + TOKEN PLAN + 四个分栏」，顶栏主导航（主页 / 控制台 / 模型广场 …）原样保留；四栏切换 URL 与 `aria-current` 同步、概览与令牌表（页头与内容左缘 x 均为 272）正常；侧栏「返回控制台」与顶栏「控制台」都能回到 `/dashboard/overview` 并恢复全站侧栏；`390px` 视口下抽屉侧栏含同一组导航、页面内兜底分栏条显示且无横向溢出；截图同目录 `01-full-sidebar-overview.png`、`02-full-sidebar-tokens.png`。
- 自动化：`bun run typecheck` 0 错；`oxlint` 0 error / 0 warning；`coding-plan + layout + sidebar + i18n + routes` 14 个测试文件 120 用例通过（新增 `coding-plan-sidebar.test.tsx`：钻取视图注册 / 返回控制台 / `?tab=` 切换与高亮）；`go run ./tools/markercheck` 通过（预算已登记 `sidebar-view-registry.ts` / `app-sidebar.tsx` 两处挂接，撤销上一轮 `app-header.tsx` / `authenticated-layout.tsx`）。

## 13. 独立域名 A/B 形态落地（2026-12-18）

> 需求：用户确认「独立页面以后可以单独搞个域名」，随后要求把形态 A（独立实例 + 独立域名）与形态 B（同实例双域名）都实现。部署模板与操作手册见 `deploy/coding/README.md`。

### 13.1 形态 A（独立实例，已可用）

- 同镜像 + `APIDUO_SURFACE=coding` + 独立 `SQL_DSN`/Redis/ClickHouse/渠道/支付；`APIDUO_CODING_PUBLIC_ORIGIN=https://<coding 域名>`。
- `SESSION_COOKIE_SECURE=true` + `SESSION_COOKIE_TRUSTED_URL=https://<coding 域名>`；`server_address=https://<coding 域名>`（支付回跳、OAuth 回调、邮件链接的基址）。
- 模板：`deploy/coding/a-standalone/{docker-compose.yml,app.env.example,nginx/coding.example.com.conf}`；首启 `/setup` 后直链 `/system-settings/site/coding-plan` 配档位、显示名、展示币种、独立门面品牌。
- 换域名零代码：DNS/TLS + nginx + env（`APIDUO_CODING_PUBLIC_ORIGIN`、`SESSION_COOKIE_TRUSTED_URL`）+ `server_address` + 第三方回调登记。

### 13.2 形态 B（同实例双域名，缺口已补齐）

基础：`APIDUO_CODING_HOSTS=coding.example.com`（按请求 Host 命中 coding 门面，未知 Host 回落 full）+ `APIDUO_CODING_PUBLIC_ORIGIN=https://coding.example.com`。启动时校验：`APIDUO_CODING_HOSTS` 非空必须同时配置 `APIDUO_CODING_PUBLIC_ORIGIN`，否则 fail-fast。

本轮补齐：

1. **按请求 Host 的支付回跳与回调基址**（`controller/return_path.go`、`controller/apiduo_coding_plan.go` 及各支付入口）：
   - `paymentReturnPath(c, suffix)` 按请求 Host 命中门面判断：coding 请求把 `/wallet*`、`/coding-plan/console*` 改写为 `/console*`，基址取 `CodingPublicOriginForRequest(c)`（`APIDUO_CODING_PUBLIC_ORIGIN` → `server_address` → 请求 scheme+host）；其它请求沿用 `server_address` + 原路径（`c == nil` 的旧测试/后台调用按实例级门面兼容）。
   - `paymentCallbackBaseForRequest(c)`：coding 请求返回 coding 公开 origin；否则 `service.GetCallbackAddress()`（`CustomCallbackAddress` 或 `server_address`）。官方支付宝/微信订阅支付的 notify/return、Epay 订阅与钱包回调、Stripe/Creem/Waffo 等调用点全部改用请求感知基址；`subscriptionReturnPathForPlan(c, plan, status)` / `subscriptionOrderReturnPath(c, tradeNo, status)` 按请求 Host 返回对应域名与路径。
   - 不新增数据库列/表：支付回调落在哪个域名由发起支付时的请求 Host 推导出的 notify/return URL 决定，回调请求自身 Host 继续推导门面。
2. **OAuth redirect_uri 按请求 Host**（`oauth/redirect_origin.go` + `discord`/`oidc`/`generic`/`telegram`）：
   - `RedirectBaseForRequest(c)`：coding 门面请求优先 `APIDUO_CODING_PUBLIC_ORIGIN`，其次 `server_address`，再回落请求 scheme+host；其它请求（含未配置 Host）一律 `server_address`，绝不接受任意 Host 头。
   - Telegram flow 创建（`NewTelegramOAuthFlow(c)`）与 `ExchangeToken` 校验都按同一口径；前端仍用 `window.location.origin` 拼 `/oauth/<provider>`，因此各域名下 redirect_uri 与后端交换一致。
3. **跨子域会话 Cookie（可选 `SESSION_COOKIE_DOMAIN`）**：
   - `common/session_cookie.go` 解析并严格校验：可选前导点、小写域名、至少两级、仅合法标签、≤253 字符、拒绝 IP/localhost/端口/路径/通配符；配置该 env 必须 `SESSION_COOKIE_SECURE=true`；`APIDUO_CODING_HOSTS` 与 `SESSION_COOKIE_TRUSTED_URL` 的每个 host 必须等于该 domain 或为其子域（点边界，`evil-example.com` 不通过）。
   - `service/auth_session.go` 在 refresh cookie 与 `new_api_has_session` hint cookie 的写入/清除上同步 `Domain`，其余属性（`HttpOnly`、`Secure`、`SameSite=Strict`、Path、MaxAge）保持不变；未配置时维持 host-only。
   - 安全（OWASP Session Management / CSRF）：公共后缀与不受控父域禁止使用；`SessionCookieOriginGuard` 未放宽（同源或 `SESSION_COOKIE_TRUSTED_URL` 精确 https origin）；refresh 轮换/撤销逻辑未变。残余风险：same-site 子域共享 Cookie，需确保该父域下不存在不受控子域。
4. **独立门面品牌覆盖**：
   - `model/apiduo_coding_plan.go`：option `coding_plan_setting.site_branding`（JSON `{site_name, logo}`），`site_name` ≤40 字符，`logo` ≤1024 字符且空 / `http(s)://` / 单 `/` 开头（拒绝 `//` 协议相对地址），脏数据回落空。
   - 管理接口 `GET /api/apiduo/admin/coding/plans` 与 `PUT /api/apiduo/admin/coding/settings` 读写 `site_branding`；`/api/status` 在请求 Host 命中 coding 门面时用非空的 `site_name`/`logo` 覆盖 `system_name`/`logo`，full 门面与主站不受影响。
   - 前端配置页新增「独立门面品牌 / Standalone site branding」卡片（站点名称 + Logo URL，留空继承全局），7 语言 overlay 同步。
5. **模板与手册**：`deploy/coding/README.md`（A/B 接入手册、验收命令、换域名、回滚、安全清单）与 `deploy/coding/a-standalone/*`、`deploy/coding/b-dual-host/*`（compose/env/nginx 双 vhost 模板）。

### 13.3 形态 B 运维约束与残余风险

- 双域名必须处于同一可控父域才能共享 Cookie（如 `main.example.com` + `coding.example.com`，`SESSION_COOKIE_DOMAIN=.example.com`）；跨可注册域（`a.com` + `b.com`）无法共享登录态，只能各自登录或改用形态 A。
- 支付网关若做域名白名单：coding Host 发起支付的 notify/return URL 指向 `APIDUO_CODING_PUBLIC_ORIGIN`，需同时登记两个域名（或让网关接受两域名）；`CustomCallbackAddress` 只作用于 full 门面请求。
- OAuth 提供商后台需登记两个域名的 `/oauth/<provider>` 回调；只支持单一回调地址的提供商只能在一个域名启用该登录方式。
- 端口不得公网直连（仅 `127.0.0.1` 暴露给 nginx），否则 Host 头可被伪造（虽只影响自身渲染，仍属预期外输入）。

### 13.4 验收

- 自动化：`common`（surface、cookie domain 校验）、`service`（refresh/hint cookie Domain 属性）、`oauth`（RedirectBaseForRequest 多场景）、`model`（品牌配置校验/持久化）、`controller`（回跳与回调基址主机分流、管理设置、`/api/status` 按 Host 品牌覆盖）定向用例通过；前端 typecheck / oxlint / vitest（配置页品牌卡片 + i18n overlay）通过；`go run ./tools/markercheck` 通过。
- 手工（本地容器，见交付记录）：双 Host 下 `/api/status` 的 `surface` / `system_name` / `logo` / `coding_public_origin` 随 Host 切换；回跳与回调 URL 按 Host 输出 coding/full 两套；品牌保存后 coding Host 生效、main Host 不变；`SESSION_COOKIE_DOMAIN` 下 Set-Cookie 带 Domain 属性；形态 A 仍通过既有 E2E 回归。
