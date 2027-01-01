# 13 个独立站底层架构「一般性与可拓展性」联合复核报告

> 日期：2027-01-02
> 评审方式：主调度独立源码核查 + Codex 三路独立只读评审（A：`gpt-6.3-astra` 领域模型/账本/计价；B：`gpt-6.2-sol` 运行时/插件契约/扩展机制；A′：A 会话针对底层 `billingexpr` 引擎补充交叉复核）+ 主调度逐条源码复现裁决。
> 评审范围：`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`、11 个网页工作台站（`image/video/future/write/audio/marketing/canvas/search/translate/music/3d.apiduo.cn`）。`apiduo.cn` 主站（开发者 API 钱包）与 `tokenduo.cn`（core-4 独立机器独立库）作为兼容参照。
> 复核状态：**只读评审，未修改任何代码、配置或线上数据**。原始评审全文见同目录三份附录。

---

## 一、结论先行

**你的判断是对的：13 个站现在还不具备一般性与可拓展性。** 它们只是「共享了上游网关和统一账号登录」，底层计价、权益池、结算与站点声明是三套半独立的实现拼在一起的。

两位独立评审与主调度一致给出的现状评分：

| 维度 | 评分（1–10） | 一句话判断 |
|---|---|---|
| Go 网关侧（tokenplan + workbuddy） | **一般性 6 / 可拓展性 4**（门面扩展性 3） | 站点**配置发布与版本管理**已经很通用；但**账本、计价和池模型仍是 Coding Plan 专用**（只认 token 费率、只认三种 `pool_kind`、`surface` 只准 `coding`）。 |
| Node BFF 侧（11 个独立站） | **一般性 5 / 可拓展性 5** | **多量纲账本（按张/秒/字符/积分、多档池、积分补差、跨池分摊）其实很通用，甚至优于 Go 现有积分池**；但**插件契约只有半截**，运行时仍靠 `siteId === '...'` 分支判断价格和结算。 |
| 单容器合并方案 | **部署一般性（治标），不是领域统一** | 刚做好的「1 容器 + 11 个独立 BFF 子进程 + 各自 SQLite」解决的是**少运维 10 个容器**的问题，没有解决底层模型分裂。 |

### 三项核心裁决

1. **终局方向选路线 A**：**统一权益与账本权威放在 Go 网关侧**（吸收 BFF 已经验证过的「多量纲 Grant + 跨池分摊 + holds 冻结分配」模型），**11 个 BFF 退化为纯前端工作台 SPA + 异步任务编排器**（负责界面、工作流、调上游、把「交付了多少张/多少秒/多少 token」作为事实交给网关结算）。这样卡密、套餐、订单、开发者 Key、Gate 窗口准入和后台管理才有一套权威账本。
2. **路线顺序反对「现在就逐站迁账本」**：B 评审主张尽快逐站把 BFF 账本切到 Go；A′ 评审与主调度**共同裁定必须分三步走，先做 P0 再做迁移**。理由是当前 BFF 有 **3 个直接算错钱的代码缺陷**、Go 侧非 Coding 场景的原生资产模型尚未就绪、以及 `tokenplan` 的身份归属与 `exempt` 窗口绑定存在极高迁移陷阱。**在脏模型上搬账本，只会把特例和错误一起搬过去。**
3. **计价引擎不要重造**：Codex A 初版建议新写一套 `PricingSpec` 计算引擎；主调度在源码中核实后发现 **Go 网关底层 `pkg/billingexpr` 已经是通用计价表达式引擎**（支持 `u("seconds")`、`u("image_count")`、`param(...)`、`u("resolution")` 条件三元、`fixed()` 一口价与任务用量终态重算）。Codex A 交叉复核后**明确收回另造引擎的建议**，改为：**复用 `billingexpr` 做唯一求值器，`PricingSpec` 只作为声明/版本契约，外层补「资产绑定 + 池分配器 + 原生单位账本」。**

---

## 二、为什么现在没有一般性：七个维度的本质拆解

判断「两类站本质上是同一个业务还是两类不同业务」，要看七个维度：

| 维度 | Go 侧（tokenplan / workbuddy） | Node BFF 侧（11 个工作台） | 裁决：本质差异还是实现分叉？ |
|---|---|---|---|
| **1. 身份** | 网关 `users.id`，按 `site_key` 隔离订阅；父域 Cookie `.apiduo.cn` 共享登录 | 用网关 UID 作 `external_id` 在本地 `users` 表**再建一条本地自增 `id`**，按 `site_id` 发本地 Cookie | **实现分叉（可消除）**。自然人身份本应统一为网关 `(issuer, uid)`，本地自增 `id` 只是历史锁库产物。 |
| **2. 商品** | 一条 `SubscriptionPlan` 只发一种积分额度（月/年/加量包） | 一个 SKU 可同时发「180 秒基础池 + 30 秒高清池 + 5000 积分 + 新手礼包」 | **BFF 模型更一般（商品→多笔 Grant）**。Go 的「商品=单池」太窄，不能反把 BFF 月卡折算成单一积分。 |
| **3. 计量与计价** | 每百万 token 五个费率（`pin/pout/pcr/pcc/pcc1h`），乘 `Q` 折积分 | 按张（分清晰度）、按秒（分分辨率）、按字符、按次一口价、固定积分，还有成本护栏 | **本质差异在计量单位，但计价可统一为「表达式求值」**。 |
| **4. 权益池** | 一维枚举 `pool_kind`（`subscription/yearly/topup`）同时决定池类型、扣费顺序、有效期；一池只能扣一种积分 | 四个正交维度：`unit_code`（物理量纲：张/毫秒/字符/积分）× `pool_tier`（抵扣档位 basic/adv/flag）× `pool_kind/pool_group`（来源合同）× `pool_tier` 替代规则，支持一次请求跨多 grant 分配 | **Go 的 `pool_kind` 把四个正交维度焊死在一个枚举里**。这就是为什么 Go 表达不了「月度张数池 + 加量包秒数池」。 |
| **5. 窗口与准入** | Gate（Redis Lua + RPM + 并发 + 5h/7d 滚动窗口）；积分池用 `window_mode='exempt'` + `1<<40` 哨兵豁免 | 普通工作台无窗口；`search`/`translate` API 有 5h/7d 窗口 + RPM + 并发（存 SQLite） | **可以统一为显式的 `WindowPolicy`（`exempt` / `rolling`）与 `AdmissionPolicy`**，而不是按池名隐式绑定窗口。 |
| **6. 预扣与结算** | `AmountUsed` **已包含预扣**；只选一个订阅池；走 Coding 专用 CAS 结算 | `可用 = total - used - held`（预扣与消费分开记）；**跨多 grant 分配、部分交付按比例捕获、失败原路退回** | **状态机同构，字段口径不同**（直接混用字段会导致重复冻结！）。BFF 的部分交付与多池分摊能力应被 Go 吸收。 |
| **7. 卡密与 Key** | `Redeem` 只加全局 `users.quota` 钱包（不绑站点）；`sk-coding-*` 绑订阅和席位 | 卡密按 SKU 快照履约发放本站套餐（积分/张数/秒数）；`sk-tr-*`/`sk-sr-*` 只绑本站 API 池 | **凭证与商品履约可以统一为「卡密 = 商品履约来源，Key = 带 scope 的凭证」**。 |

### 最关键的结构洞察（第一性原理）

**现在阻碍一般性的根本原因是：代码把「进程」当成了租户边界，把「站点 ID 字符串」当成了业务策略，把「池类型枚举」当成了所有权益属性。**

- **进程当租户**：BFF 的 `STUDIO_LOCK_SITE_ID` 一锁，`site_instance_meta` 就把整个 SQLite 文件绑死在一个 `site_id` 上；`site_ops_kv` 主键只有 `k`，配置值存在固定键 `'config'` 下（`siteConfigStore.mjs:123-150`），一旦两个站共用一个库文件，B 站保存配置就会 `ON CONFLICT(k) DO UPDATE` 把 A 站的套餐价格、倍率全部覆盖。此外迁移表里有 7 处唯一索引缺 `site_id`（如 `uq_ent_legacy(legacy_source, legacy_id)`、`uq_holds_source_batch`、`site_ops_kv_history(k, revision)`、`idx_api_logs_idem`），合库必然主键/幂等键撞车。
- **站点 ID 当策略**：BFF 核心代码里有 **39 处 `siteId === 'hub_future'` / `'site_video'` 等硬编码分支**，分布在预扣估算（`jobEngine.mjs:857-905`）、结算比例（`jobEngine.mjs:749-768`）、目录兜底（`studioServer.mjs:182-222`）、交易号前缀（`studioServer.mjs:1121`）里。插件契约 `SiteModule` 只覆盖了「目录、商品、礼包、`prepareJob`」前半段，**结算退差规则、窗口策略、是否开放开发者 Key、前端路由白名单全都在主流程硬编码**。
- **门面二值硬壳**：Go 的 `surface` 只允许 `full | coding`，且 `SiteProfileDoc` 校验时强制 `Surface = "coding"`、`TemplateKey` 只放行 `credits-v1` / `coding-classic`（`model/apiduo_site_profile.go:378-393`）。而 `surface='coding'` 的前端路由白名单（`web/src/features/apiduo-coding-plan/lib/surface.ts:100-139`）只放行 `/`、`/console`、`/sign-in` 等十几个固定路径——**把 BFF 前端挂进 `surface='coding'`，`/pricing`、`/studio`、`/keys` 会被根守卫全部重定向回 `/`**。所以 Go 的 `coding` 门面**根本不是一个通用的独立站外壳**，只是一个「卖订阅 + 发 Key 的控制台壳」。

---

## 三、复核中发现的 4 个现有生产级缺陷（与是否合并容器无关，源码已复现确认）

这是本次拉 Codex 复核最有价值的意外收获。Codex A 从代码中发现，主调度逐行在真实仓库复现确认（当前 `video` 站线上未配置 `site_ops_kv` 覆盖，跑的是源码默认套餐，因此**暂未造成存量套餐算错钱**，但运营一旦在 `/admin` 改价格或导入配置就会踩雷）：

| # | 级别 | 位置 | 问题与影响 | 触发路径 |
|---|---|---|---|---|
| **1** | **P0（资金护栏失效）** | BFF `server/siteConfigStore.mjs:693-695` | `videoQuotas` 在 SKU 中单位是**秒**（如 `{basic:180, adv:30}`），发放时 `ledgerDb.mjs:336` 乘 1000 存为 `video_ms`；但毛利护栏计算时写了 `(qty / 1000) * 每秒成本`，把秒当毫秒再除千，**预估最坏成本被缩小 1000 倍**。以 59 元视频轻享月卡为例，真实最坏成本约 ¥22.90（毛利约 61%），护栏算出的成本仅 **¥0.02（毛利 99.96%）**。视频月卡毛利护栏形同虚设。 | 运营在 `/admin` 调低视频月卡价格或加大秒数配额 → 护栏误判高毛利放行 → 卖一单亏一单。 |
| **2** | **P0（护栏绕过）** | BFF `server/siteConfigStore.mjs:536`（约 539 行） | 拦截条件写成 `if (blockers.length && !forceOverride && !replace)`：当 `replace=true`（整份配置导入）时，即使 blockers 非空且未传 `forceOverride`，也**直接跳过抛错**放行亏本套餐，违背「补贴必须 `forceOverride`+`overrideReason`」的硬约束。 | `POST /api/admin/site-config` 带 `replace: true` 导入亏本配置 → 直接保存生效。 |
| **3** | **P0（预扣与实收不一致）** | BFF `server/jobEngine.mjs:897`、`272-275`、`764` | 视频时长在三个环节读了不同口径：预扣 `seconds = Number(params.duration || defaultDuration)` 用原始输入（如传 3 秒就冻 3 秒）；`buildBodyForModel` 发给上游时做枚举归一（不在 `durations=[5,10]` 里回退到 5 秒，实际生成 5 秒）；结算时 `declaredSec` 又读回原始 `params_json.duration`（3 秒）！**用户花 3 秒额度拿走 5 秒视频**，积分补差也只按 3 秒补。 | 向 `video` 站提交 `duration=3`（或任何非 `durations` 枚举值）的视频任务。 |
| **4** | **P0 / P1（跨渠道扣池绕过窗口 + 模态校验旁路）** | BFF `ledgerDb.mjs:450-456` vs `apiPlanEngine.mjs:501-545`；`studioServer.mjs:1175` | **P0 资金/准入部分**：`search`/`translate` 用户网页端生成扣积分时不带 `creditGrantFilter`（不过滤 `pool_group`），可能把「API 订阅池」里的积分用掉，却不执行 API 的 5h/7d 窗口记账，绕过 API 套餐窗口限制；同时 API 兜底逻辑把 `pool_group=''` 当「赠送积分」，但普通付费积分包也发在空组（`ledgerDb.mjs:315-321`），导致付费积分被当作赠品优先兜底。**P1 部分**：`studioServer.mjs:1175` 是 `if (typeof siteMod.prepareJob === 'function') {...} else if (allowedModalities)`，模块一旦实现了 `prepareJob` 钩子，`allowedModalities` 模态白名单就被跳过。 | `search`/`translate` 用户同时拥有 API 订阅池和普通积分 → 用网页工作台生成 → 抽走 API 订阅额度且不占窗口。 |

另外注意一个统一时的**极高危陷阱（不是现有线上 bug，但迁移时极易引爆）**：
- **`tokenplan` 的真实存储语义不是非空 `site_key` 站**：生产 MySQL 实测 `tokenplan.apiduo.cn` 在 `apiduo_site_profiles` 表里**没有记录**，它是代码里的虚拟通知作用域（`notify_only=true`，管理接口拒绝给它创建普通 SiteProfile），它的订阅归属条件是 **`site_key = '' AND coding_enabled = true`**（生产 `subscription_plans` 表中 Lite/Pro/Max/Team/Ultra 等套餐 `site_key` 全部为空、`pool_kind` 为空）。
- 而 Go 代码里一旦订阅变成「非空 `site_key` 站点订阅」，新建/合池会命中 `WindowModeExempt`（`window_mode='exempt'`，窗口上限写成哨兵 `1<<40`）。**如果为了让 `tokenplan` 和其他站「看起来一致」而批量给它的存量订阅/套餐补非空 `site_key`，会把存量 5h/7d 窗口订阅直接变成无窗口套餐，打穿 Gate！**

---

## 四、目标一般性架构（让 13 站 + 未来 50 站共用一套底座）

目标不是「让所有站扣同一种积分」——那会抹掉业务差异；而是**一套统一的领域契约 + 一个账本权威 + 多种交付适配器**。

```
                    Site Registry（站点注册中心，DB 版本化发布）
          域名 / 生命周期(draft,prelaunch,active) / 品牌 / 能力 capabilities / Manifest
                                  │
                                  ▼
             SiteContext（每个请求、事务、后台任务显式携带 site_id，不依赖进程）
                                  │
          ┌───────────────────────┼───────────────────────┐
          ▼                       ▼                       ▼
   Coding 门户壳（原 coding）   Studio 门户壳（新 surface=studio）  API 开发者壳
   （tokenplan / workbuddy）   （独立 SPA：/ /pricing /studio /keys） （search/translate 复用同一 SPA）
          │                       │                       │
          │            网页 Session / SSO                  │  sk-sr-* / sk-tr-* / sk-coding-*
          └───────────────────────┼───────────────────────┘
                                  ▼
                Unified Entitlement & Ledger Kernel（Go 网关侧权威）
        ┌──────────────────────────────────────────────────────────────┐
        │ Catalog：模型公开名→目标名、规格 variant_id（分辨率等）、计量配置   │
        │ Pricing ：复用 billingexpr 求值（不另造引擎），版本化冻结快照         │
        │ Product ：SKU → GrantSpec[]（一个商品发多种单位、多种有效期权益）      │
        │ Pool    ：资产池（unit_code × tier × class），显式优先级与档位替代    │
        │ SpendPolicy：扣池策略（原生池先用、积分补差；API 组禁网页扣等）         │
        │ WindowPolicy：exempt / rolling（时长、限额）显式声明                │
        │ Reservation：预扣（分配落 hold_allocations）→ 终态 CAS 捕获/释放     │
        │ Ledger  ：按资产记账的追加式流水，单请求单一结算权威                  │
        └──────────────────────────┬───────────────────────────────────┘
                                   │ 预扣 / 结算 / 释放 / 查终态（幂等 API）
                                   ▼
                 Studio Runtime（前端 SPA + 异步 Job 编排器，无本地资金权威）
                 负责：工作台 UI、画布/海报链、调上游、上报交付事实 delivery_facts
                 采购隔离：执行层使用各站采购 Profile（子账号 Key）调网关上游，与用户零售账本解耦
```

### 核心模型正交化（消灭「加一种业务就加一个 `pool_kind`」）

Codex 评审最到位的一点：**一个池的属性必须拆成互相正交的字段，不能塞进一个枚举**。

| 正交字段 | 含义 | 例子 |
|---|---|---|
| `unit_code` / `asset_code` | 用户资产是什么物理量纲 | `credit`（积分）、`image_count`（张）、`video_ms`（毫秒）、`src_char`（字符）、`call_std`（次） |
| `pool_class` | 这笔钱/额度从哪来的（合同类型） | `subscription`（月付）、`yearly`（年付）、`topup`（加量包）、`gift`（赠送/新手礼包）、`purchase`（一次性买断包） |
| `tier` | 抵扣档位（高级模型可允许向下兼容低档池？反向不行） | `basic`（基础池）、`adv`（高清/进阶池）、`flag`（旗舰池）、`*`（通配） |
| `validity_policy` | 有效期与结转规则 | 31 天到期作废、365 天滚动、永久有效、续费 `max(now, end)+N` 顺延 |
| `priority` + `ordering` | 先扣谁、同优先级怎么排 | 月池(10) → 年池(20) → 加量包(30)；同组内 FEFO（先到期先扣） |
| `allocation_mode` | 一次请求能不能拆多个池 | `split_grants`（允许跨 grant 分摊）或 `single_fit`（必须单池能负担） |
| `fallback_policy` | 扣完主量纲后用什么补 | 原生池不足按每张 N 积分补差；无补差则拒绝准入 |
| `WindowPolicy` | 受不受时间窗限流 | `exempt`（无窗口）或 `rolling`（5h 窗口 X、7d 窗口 Y） |
| `channel_scope` / `SpendPolicy` | 哪条渠道能扣这个池 | 仅 API 可用 / 网页与 API 共享但共享窗口 / 仅网页可用 |

现有 Go 的 `pool_kind` 不用删，保留为兼容旧数据的 `legacy_pool_kind` 视图，新模型按上述正交字段读写。

### 计价层：复用 `billingexpr`（Codex 交叉复核修正后的最小方案）

不要重写计价引擎。在 `SiteModelRate`（以及订阅快照 `SubscriptionModelRate`）上新增可选字段：

```go
BillingExpr  string `json:"billing_expr,omitempty"`   // 为空时回退现有五项 token 费率拼接（存量零影响）
ExprMode     string `json:"expr_mode,omitempty"`      // token | task_usage
OutputAsset  string `json:"output_asset,omitempty"`   // 表达式结果代表哪种资产：credit / image_count / video_ms
MeterProfile string `json:"meter_profile,omitempty"`  // 预估与实测用量字段映射声明
```

接入时必须守住的 **5 个边界**（Codex A′ 交叉复核确认）：

1. **百万倍换算陷阱（最高优先）**：现有 `SiteCreditExpressionForRate` 预扣快照在预扣时写死了 `rawCost / 1_000_000 * QuotaPerUnit`（token 模式）。而 `task_usage` 模式在 `billingexpr` 里是 `exprOutput × QuotaPerUnit × GroupRatio`（不除百万）。**直接拿现有站点预扣快照函数去跑 `u("seconds")` 表达式，预扣金额会差 100 万倍！** 必须新增按 `ExprMode` 分支的快照构造器，并在发布期强制用样例 `Quote` 算一遍预扣与终态比对方可发布。
2. **原生资产与积分分开入账**：`billingexpr` 的结果只是「数值」，不能直接扔进美元 quota 换算。包一层 `RatedAmount{asset_code, amount_atoms, snapshot_id}`：`output_asset=credit` 走积分与 Gate，`output_asset=image_count` 直接进张数池，杜绝「张数先折成美元再折回张数」的精度丢失。
3. **一个表达式只管一种计价，混合扣池由 `SpendPolicy` 负责**：「10 张图原生池剩 6 张、剩 4 张按 25 积分/张补差」是**分配策略**问题（`PoolAllocator` 复用 BFF `ledgerDb.mjs` 的多 grant 分配逻辑），不要试图用一个表达式同时输出两种单位。
4. **统一 CanonicalSpec（规格规范化前置）**：`param(...)` 是请求参数，`u(...)` 是交付计量事实。视频时长、分辨率必须在**预扣之前**规范化成 `CanonicalSpec`，冻结、发给上游、结算全部读同一份，彻底消灭上面缺陷 #3。
5. **`fixed()` 与 `TaskUsageBilling` 不兼容**：`billingexpr` 源码规定 `TaskUsageBilling=true` 时禁用 `fixed()`（任务一口价直接写常量表达式或 `fixed` 只在普通请求用）；`tier()` 只是记档位名，设一口价要用 `fixed()`。这些写进发布期表达式编译预检（校验失败拒绝发布）。

---

## 五、分阶段演进路线（推荐顺序：P0 → P1 → P2）

两位评审对终局（统一账本权威在 Go）没有分歧，分歧只在「先搬账本还是先整模型」。**主调度裁决：先整模型、再统一账本，分三阶段推进，每一步都可独立回滚、不动存量合同。**

### 第 0 阶段（先做，1–2 天）：修掉 4 个现有 P0 资金/准入缺陷
> 无论以后做不做统一架构，这 4 个都是当前生产代码里的真洞，先补洞是最高 ROI 的事。

- 修 `siteConfigStore.mjs` 视频成本护栏单位（去掉错误 `/1000`，统一汇率常量 `DEFAULT_USD_CNY` 与 `pricing.mjs` 的 7.3/7.2 不一致问题）；去掉 `replace` 绕过 `forceOverride` 的豁免（整份导入同样必须过亏本拦截）。
- 修 `jobEngine.mjs` 视频时长在预扣前归一化（生成 `CanonicalSpec` 写回 `effectiveParams` 并落库 `params_json`，预扣、发上游、结算三处全用归一后的值）。
- 明确并收紧 `search`/`translate` 网页端对 API 订阅池的消费规则（建议默认**网页工作台禁止扣 `sub:` 池，或扣时必须同时记 API 窗口**；同时把「赠送积分」与「付费积分空组」用显式来源字段区分开）；修复 `prepareJob` 存在时跳过 `allowedModalities` 的分支结构。
- **验收**：补针对 1000 倍成本、`replace` 拦截、`duration=3` 三处一致、跨池扣减的回归测试；11 站跑全量 `server` 测试 + vitest。

### 第 1 阶段（P0 架构收敛，约 1 周）：统一站点声明（SiteManifest），去 `siteId` 硬编码，不动账本归属
这一阶段让 13 个站在**声明层**先变成同一个物种，账本仍在原地（Go 的留 Go，BFF 的留 BFF），**零资金迁移风险**。

1. **建统一 `SiteManifest` 规范与注册表**（扩展 Go 的 `SiteProfileDoc` 或建版本化 Manifest 注册接口，支持 `legacy_aliases` 映射 `site_image`/`hub_future` 等旧 ID）：
   - 统一必填：`site_id`（不可变内部键）、`site_key`（业务标识）、`legacy_ids[]`（兼容 BFF 下划线旧 ID 与 Go 短横线命名差异）、`hosts[]`、`lifecycle`（`prelaunch` 预约 / `active` 正式）、`surface_kind`（`coding_portal` / `studio` / `developer_portal`）、`template_key`。
   - 能力声明 `capabilities`：`web_generate`、`developer_api`（含 `endpoints`、`key_prefix`、允许发放的 Key scope）、`canvas`、`checkout`、`redeem`、`signup_gift`、`modalities[]`。前端路由（`/keys` 是否可见、`siteRegistry.ts` 路由白名单）和后端准入**全部从同一份 `capabilities` 读取**，替换掉 `isApiPlanSite`、`App.tsx:124` 的 `site.id === 'site_search' || 'site_translate'` 硬编码。
2. **收编 BFF 的 39 处 `siteId` 分支**：
   - 静态 SKU、礼包、档位替代、成本上限全部移入版本化配置（商品 `GrantSpec[]` 驱动）；
   - `SiteModule` 插件契约补全钩子：`getCatalog`、`prepareJob`、`estimateUsage`、`measureUsage`（从上游回执提取真实交付张数/秒数/token）、`collectDeliveryFacts`；**结算比例与退差公式、池分配、账本扣减全部收回公共引擎，插件不再碰价格计算**。
   - `isApiPlanSite` 改为判断 `capabilities.developerApi.enabled`；API 套餐生成改为按 `SiteManifest` 声明的 Key 前缀、端点、默认窗口模板生成。
3. **给 BFF 去「单库单站锁死」**（为后续多租户打基础）：
   - `site_ops_kv` 主键改 `(site_id, k)`，`site_ops_kv_history` 改 `(site_id, k, revision)`；修复 7 处缺 `site_id` 的唯一索引（新建迁移版本，Expand 不破坏旧表）；
   - 所有定时任务（对账、P2 浸泡、备份、巡检）改为遍历启用站点集合执行，而不是只看 `lockSiteId || defaultSiteId`。
   - 这一步完成后，**11 个 BFF 才能安全地从「11 个锁站子进程」演进成「1 个多租户 BFF 运行时 + 按站点分片的 worker 池」**。

**第 1 阶段完成后，新增第 14 个「普通类型站」（如复用图片工作台模板的新品牌站）只需要：发一份 Manifest + 配 SKU 与价格 + 配域名证书和上游采购凭证，零代码、零新 SQLite 库文件。**

### 第 2 阶段（P1 契约与引擎统一 + 影子对账，约 1–2 周）：Go 侧具备原生资产账本能力
1. **扩展 Go 账本与池模型**：新建统一的 `entitlements` / `grants` / `holds` / `hold_allocations`（吸收 BFF 成熟的多量纲与跨池分摊模型，与现有 `subscription_plans`/`user_subscriptions` 并存，绝不把张数/秒数硬塞进 `user_subscriptions.amount_total`）。
2. **接通 `billingexpr` 通用计价**：`SiteModelRate` 增加可选 `billing_expr` / `expr_mode` / `output_asset`，实现按模式区分的预扣快照构造器（修好百万倍换算陷阱），购买时把费率/表达式/计量版本快照冻结到订阅或商品实例上，**合池时禁止不同费率快照互相覆盖**（去掉 `pool.go` 里重复 `TargetID` 用后写费率覆盖的逻辑，按快照版本保留批次）。
3. **开放「Studio 门户壳」能力**：Go 前端门面不再强制只有 `coding`，新增 `surface='studio'`（或直接让 Studio 前端 SPA 作为独立静态应用部署、网关只做 `/api/*` 和 SSO），使其支持 `/`、`/pricing`、`/studio`、`/keys`（按 `capabilities` 放行）以及工作台的 `/api/jobs`、`/api/canvas/projects` 远程账本代理。
4. **影子对账（Shadow Pricing & Shadow Ledger）**：在 BFF 真实跑的时候，把同一笔请求的预扣和终态异步发给 Go 新引擎做**纯只读影子计算**（不落真实扣费），跑 1–2 周比对两套结果在积分/张数/秒数/窗口净额上的差异，除已确认修正的缺陷外差异必须为 0。

### 第 3 阶段（P2 逐站迁移账本权威，约 2–3 周）：按风险从低到高切账权
切换原则：**任意时刻一笔请求只有一个结算权威**，切换前处理或隔离在途 holds，切换后新账本产生的增量通过事件回放对账（绝不靠恢复旧 SQLite 快照回滚已写入的资金）。

建议迁移顺序（Codex A 建议顺序，主调度认可）：
1. `music` / `model3d`（预约站，无资金，只验证 Manifest、生命周期、统一登录与 waitlist）。
2. 选一个低交易量普通工作台验证全流程（卡密、积分、SKU、Job 远程预扣/结算、后台运营报表）。
3. `image` / `video`（验证多档位张数/毫秒池、积分补差、部分交付按比例退差、原生量纲展示）。
4. `future`（多模态积分混合计价）及 `writing` / `audio` / `marketing` / `canvas`。
5. `search` / `translate` 最后迁（双轨 `sk-sr-*`/`sk-tr-*`、5h/7d 窗口与加量包顺延最复杂，需与 Go Gate 准入对齐后一次切净）。
6. **`workbuddy` 和 `tokenplan` 最后且只做接口适配、不改存量数据归属**：`workbuddy` 已经是 Go 账本；`tokenplan` **永远保留 `site_key=''` 的历史归属选择器（legacy ownership selector）与 Gate 窗口合同**，不碰它的非空 `site_key` 化。

### 关于刚做好的「单容器合并」怎么处理

两份评审和主调度的一致看法：
- **它能跑、隔离安全（57/57 验证已过），作为「降低运维容器数量」的过渡手段是有价值的**，但它每增加一站就要加一个内部端口、一个进程、一份独立 `.env` 和一份独立 SQLite，**本质上是把 11 套部署压缩进了 1 个容器，并没有减少租户隔离的运行时复杂度**。
- **建议**：
  - 如果你现在的首要痛点是「11 个容器发版麻烦、怕漏站」，它可以先上（作为过渡拓扑）。
  - 如果决定投入「一般性与可拓展性」改造，**不必急着切这个 11 子进程版本上线**——因为在第 1 阶段完成 BFF 多租户化（去 `site_ops_kv` 冲突、任务按站跑、Key 按站解析）之后，更干净的过渡形态是 **「1 个 Go 网关 + 1 个支持多租户的 BFF 进程（或按模态分 2–3 个 worker 进程）」**。到那时，切容器只是少部署一个服务，最终在第 3 阶段 BFF 退化为共享 SPA + 共享 worker 池后，新站上线连这个 BFF 容器都不用动。

---

## 六、理想目标：以后建第 14 个独立站的标准契约（SiteManifest 草案）

当 P0、P1 落地后，运营新建一个「复用已有工作台能力」的站（例如一个新的图片/写作品牌站），只需要提交一份版本化清单并通过发布预检，**零代码、零新增进程、零新增 SQLite**：

```yaml
schemaVersion: 1
siteKey: new-write
legacyAliases: []                 # 旧库迁移时才填，如 site_image / hub_future
hosts:
  canonical: write2.apiduo.cn
lifecycle: active                 # draft | prelaunch（预约站）| active

surface:
  kind: studio                    # coding_portal | studio | developer_portal
  templateKey: writing-studio-v1  # 前端已注册的 SPA 模板引用
  routes: [/, /pricing, /studio]  # 前端路由白名单由模板+能力共同决定

capabilities:
  modalities: [text]              # 允许模态，服务端强制校验（无 prepareJob 旁路）
  webGenerate: true
  canvas: false
  checkout: true
  redeem: true
  developerApi:
    enabled: false                # true 时才开放 /keys 和 key_prefix
    # keyPrefix: sk-xxx-

identity:
  issuer: apiduo-primary          # 统一网关身份，不建本地自增身份
  session: sso-cookie             # 统一 SSO，或本站 OAuth client

commerce:
  catalogRef: writing-models-v1
  products: [wr-monthly-basic, wr-points-pack]
  pricingPolicyRef: billingexpr-preset-v1
  signupGiftPolicyRef: new-user-default-v1
  spendPolicyRef: native-first-credit-fallback

procurementProfileRef: write-procurement-sub   # 服务端凭据引用（子账号 Key 不入前端）

# 只有全新协议、全新计量方法或全新生成工作流时才需要开发插件（插件接口只处理输入输出与交付事实，不碰账本）
plugins:
  catalog: text-catalog-v1
  prepareOperation: text-workbench-v1
  measureUsage: text-usage-v1
```

**发布时的自动门禁（全部通过才允许上线，相当于把现在的 P0 护栏前置成「准入即正确」）**：
1. 域名唯一性、Host 与 `surface_kind` 兼容、TLS 与可信 Origin 配置就绪。
2. `templateKey` 与前端组件注册表匹配，`routes` 与前端路由契约匹配。
3. 所有 `SKU` 的 `GrantSpec` 计量单位（`unit_code`）在计量注册表中存在，且 `pricing` 表达式通过 `billingexpr` 编译、变量白名单和**「预估预扣 == 终态同用量结算」样例自检**（强制拦截百万倍换算类错误）。
4. 成本毛利护栏用与账本完全一致的原生单位定义计算，且**不存在 `replace` 绕过**。
5. `capabilities` 一致性：预约站（`prelaunch`）强制不可售、不可生成、不可发 Key；未开 `developerApi` 的站强制拒绝任何创建 Key 请求（不依赖前端隐藏）。

---

## 七、附录索引

- 附录 A（领域模型、计价与账本深度评审，`gpt-6.3-astra`，含完整行号证据表与统一模型字段）：
  `docs/apiduo/reviews/2027-01-02/appendix-codex-review-a-domain-model.md`
- 附录 A′（针对底层 `billingexpr` 引擎的交叉复核修正与 4 项缺陷定级）：
  `docs/apiduo/reviews/2027-01-02/appendix-codex-review-a2-cross-check.md`
- 附录 B（BFF 插件契约、多租户共库障碍、Go 门面路由与路线 A/B 比较，`gpt-6.2-sol`）：
  `docs/apiduo/reviews/2027-01-02/appendix-codex-review-b-runtime-extensibility.md`

（注：Codex A 首轮因上下文接近 225 万 tokens 长时间推理一次超时，Codex B 首轮同样原因超时；B 改用精简聚焦任务书换 `gpt-6.2-sol` 3 分 21 秒完成，A 完成首轮后 resume 交叉复核 1 分钟内完成。所有评审全程只读，基线无文件写入。）
