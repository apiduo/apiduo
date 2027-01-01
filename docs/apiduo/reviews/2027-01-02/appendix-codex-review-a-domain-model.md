# apiduo 13 个独立站架构复核报告

## 一、总体裁决

**一般性 6/10，可拓展性 4/10。建议建设 Unified Site Kernel，保留现有 Go Gate 与 BFF 任务执行引擎，逐步统一权益、计价与账本。**

Go 已具备较成熟的站点配置、订阅快照和积分池机制，BFF 已具备更一般的多量纲账本、分批冻结与交付结算。两者可以共享同一个领域模型。当前最大障碍是站点身份、计量单位、商品周期、窗口策略和交付渠道彼此耦合，新增业务仍需修改多个执行路径。单容器合并解决了部署编排，尚未解决领域模型分裂。

依据见 `gateway/model/apiduo_site_profile.go:137-155`、`gateway/model/apiduo_site_pool.go:410-639`、`bff/server/ledgerDb.mjs:411-571`、`ops/studio-merged/sites.json:16-28`。

---

**审查证据边界**

本次仅阅读指定目录的源码、配置及文档副本。以下三点影响结论精度。

- **TokenPlan 的真实存储语义需要修正。** 副本中的 `tokenplan` 是虚拟通知作用域，管理接口返回 `notify_only=true`，不允许创建普通 SiteProfile。其订阅归属条件为 `site_key='' AND coding_enabled=true`。不能直接依据页面模板将其视作 WorkBuddy 同构的非空 `site_key` 积分站。证据见 `gateway/controller/apiduo_site_profile.go:84-111,127-146`、`gateway/model/apiduo_site_notify.go:756-771`、`gateway/model/apiduo_site_credit_pack.go:24-29`。线上具体模板采用用户提供的事实，副本不足以独立确认。
- **Go 完整 Gate 与结算实现未被抽取。** 在 `gateway/` 内未找到 `SettleCodingPlanReservation`、`PreConsumeCodingPlanSubscription` 的函数定义及 Gate Lua 实现。可以确认窗口适配、预扣记录相关字段、鉴权与部分余额语义，无法独立证明完整 CAS 状态机及异常恢复行为。下文明确区分这一点。
- `tokenduo.cn` 和 `apiduo.cn` 主站作为兼容性参照，不计入本次十三站的合并范围。实际运行状态、SQLite 数据内容、线上热配置未进行验证。

## 二、现状抽象盘点

为便于定位，下文表格中的路径采用以下目录简称。

| 简称 | 实际目录 |
|---|---|
| `G/` | `gateway/model/` |
| `GC/` | `gateway/controller/` |
| `GW/` | `gateway/web/src/features/` |
| `B/` | `bff/server/` |
| `F/` | `bff/src/` |

### 2.1 Go 网关侧

| 类型 | 位置 | 现状 | 扩展新站的真实代价 |
|---|---|---|---|
| 已有一般性能力 | `G/apiduo_site_profile.go:26-53,669-774,904-978,1205-1291,1375-1427` | 站点草稿、版本、发布、乐观锁、快照、克隆、回滚 | 同类型品牌站可复用配置发布体系 |
| 已有一般性能力 | `G/apiduo_site_resolver.go:11-38,51-105` | Host 解析、品牌、登录能力、套餐、公开站点上下文 | 新 Host 可复用解析机制，仍需基础设施接入 |
| 已有一般性能力 | `G/apiduo_site_entitlement.go:62-143,230-264` | 站点模型目录、映射、购买时费率和模型范围快照 | 同一上游模型可在不同站点配置不同公开名称及费率 |
| 已有一般性能力 | `G/subscription.go:699-725,759-790` | 订单交付、用户锁、订阅实例化、权益快照、合池入口 | 已有商品交付框架可以继续使用 |
| 已有一般性能力 | `G/apiduo_site_pool_main.go:35-60`、`G/apiduo_site_pool.go:617-639` | 独立记录购买、合池、调整事件，保留订单与存续池的关联 | 可演进为统一权益发放事件 |
| 硬编码 | `gateway/common/apiduo_surface.go:16-35,90-105`、`G/apiduo_site_resolver.go:11-31` | Surface 只接受 `full/coding`，动态独立站固定映射 `coding` | 新增第三种门面需要修改解析及消费端 |
| 硬编码 | `G/apiduo_site_profile.go:57-65,378-393` | 模板只允许 `credits-v1`、`coding-classic`，强制设置 coding | 新模板不能直接通过配置发布 |
| 硬编码 | `G/apiduo_site_profile.go:170-240,323-346,594-607` | 四种 ecosystem 默认值、支持列表、引导操作矩阵 | 新客户端生态需要增加适配器、注册和校验 |
| 硬编码 | `GW/apiduo-sites/index.tsx:58-61,542-543`、`GW/apiduo-coding-plan/lib/site-context.ts:57,90-92` | 前端重复维护生态和模板枚举 | 新生态、新模板需要同步前端 |
| 硬编码 | `GW/apiduo-coding-plan/landing/surface-home.tsx:41-72`、`console/coding-plan-console.tsx:281,406-466`（同功能目录） | 通过模板名称选择页面和控制台组件 | 新模板需要页面派发及控制台适配 |
| 硬编码 | `G/apiduo_site_pool.go:27-95,978-1012` | 三种池类型同时决定合法值、扣费顺序和期限推断 | 第四种池需要修改多个函数 |
| 硬编码 | `G/apiduo_site_profile.go:1612-1653`、`G/apiduo_site_pool.go:1140-1152` | 站点套餐强制 Coding、永不重置、窗口豁免，期限由池类型决定 | 无法直接配置带滚动窗口的新站点订阅 |
| 结构性缺陷 | `G/apiduo_site_profile.go:88-113,472-485,545-586` | 站点只有一个 Q 换算常数，模型价格限定为 token 费率 | 原生张数、秒数、次数无法作为一等资产进入现有模型 |
| 结构性缺陷 | `G/apiduo_site_pool.go:420-489,550-609,795-821` | 同站同类型余额合并，单行同时承载余额、有效期、模型范围、费率 | 难以表达同池不同批次、不同价格合同和独立到期 |
| 结构性缺陷 | `G/redemption.go:136-187` | 兑换入口只表达用户与 quota 数量 | 新增站点套餐卡密需要新的权益履约路径 |

**判断**

Go 的站点配置层具备较好的一般性，但领域内核目前仍然是以 Coding Plan 为中心的订阅系统。其站点能力主要覆盖同一业务模型的多品牌经营。

### 2.2 BFF 侧

| 类型 | 位置 | 现状 | 扩展新站的真实代价 |
|---|---|---|---|
| 已有一般性能力 | `B/siteModules.mjs:6-33` | 注册表统一提供模块查找、套餐、新手礼包 | 现有插件接口可复用 |
| 已有一般性能力 | `B/sites/textSites.mjs:66-117,148-195,257-285`、`B/sites/mediaSites.mjs:428-449` | 模块提供目录、商品、参数准备、允许模态及预约行为 | 新垂直业务可以局部实现插件 |
| 已有一般性能力 | `B/ledgerDb.mjs:157-195,271-355` | 通用 grant 发放、礼包、原生单位、积分、有效期 | 新增部分计量单位不必修改表结构 |
| 已有一般性能力 | `B/ledgerDb.mjs:411-479` | 多批次冻结、余额条件更新、档位替代、FEFO、积分补差 | 已具备跨 grant 分摊的基础 |
| 已有一般性能力 | `B/ledgerDb.mjs:489-571` | 按分配明细捕获和释放、幂等标记、冻结期间到期处理 | 可复用为统一 Settlement 的基础语义 |
| 已有一般性能力 | `B/migrations/definitions.mjs:358-419,423-495` | 已引入 entitlements、grant_pools、窗口桶、holds、hold_allocations | 向规范化领域模型迁移已有基础 |
| 已有一般性能力 | `B/siteConfigStore.mjs:221-265,321-371,465-554,715-794` | 套餐、模型、折扣、首购、新客、单价覆盖与版本管理 | 已存在热配置能力 |
| 已有一般性能力 | `B/apiPlanEngine.mjs:138-217,440-607` | 独立 API 订阅、窗口、限流、加量包、冻结及冲正 | 可抽取通用 API 权益策略 |
| 已有一般性能力 | `B/p2Readiness.mjs:23-88,151-162` | 窗口影子比对、冻结守恒、权益镜像一致性检查 | 可作为账本迁移验收基础 |
| 结构性缺陷 | `B/studioServer.mjs:39-48,72-85,613-661` | 数据库、上游采购参数及定时任务仍有单站实例假设 | 新站仍需独立运行上下文 |
| 结构性缺陷 | `B/siteConfigStore.mjs:123-144,221-223` | 配置以库内单个 `config` 键保存，计算套餐时忽略 `siteId` 参数 | 直接共库会让站点共享经营配置 |
| 结构性缺陷 | `B/ledgerMirror.mjs:1-36,55-97`、`B/ledgerDb.mjs:489-500` | 新权益表和冻结表仍有镜像属性，结算读取旧 batch 分配数据 | 迁移时必须明确唯一账本权威 |
| 结构性缺陷 | `B/jobEngine.mjs:737-774,833-918` | 定价、抵扣、交付结算按站点和模态分支实施 | 新计费方式需要同时修改预扣与结算 |

**判断**

BFF 的资产表达能力事实上比 Go 积分池更一般，但定价和运行时编排的抽象程度较低。它已经拥有统一账本所需的一部分重要基础设施，不应丢弃后重新实现。

### 2.3 BFF 硬编码特例清单

下表按扩展新站时实际需要搜索和修改的职责列出。

| 位置 | 硬编码行为 | 建议收敛方式 |
|---|---|---|
| `B/pricing.mjs:10-12,201-212` | image、video、future 三个固定 ID 分派商品与礼包 | `SiteSpec.catalog`、`signup_grants` |
| `B/pricing.mjs:55-105,108-155,161-199` | 图片、聚合、视频的静态 SKU，包括 `pt_`、`img_`、`hub_pt_`、`vid_pt_`、`vid_s` | 版本化 SKU 数据 |
| `B/sites/textSites.mjs:66-80,148-164,257-273` | 翻译、搜索、写作分别定义 SKU 和原生量纲 | 商品模板与 `GrantSpec[]` |
| `B/apiPlanEngine.mjs:25-51,68-106` | 仅两站具有 API 配置，按站生成默认订阅和加量包 SKU | `developer_api` 能力及 API 产品模板 |
| `B/developerApiRoutes.mjs:9-21,103-119` | 路径白名单及翻译、搜索端点分别判断站点 ID | `endpoint → operation → capability` |
| `F/App.tsx:124-128` | search、translate 特判开放 `/keys`、`/developers`、`/docs` | 从服务端能力生成路由 |
| `F/core/sites/siteRegistry.ts:161-193` | 普通路由白名单，canvas 与 aggregator 特例，禁止裸 Key 和钱包页 | 基于能力的统一路由策略 |
| `F/core/sites/types.ts:4-6`、`F/core/sites/siteWorkbench.ts:24-118,121-140` | SiteKind、SiteTemplate、工作台 surface 静态类型及映射 | 独立渲染器注册与功能组合 |
| `B/modelDiscovery.mjs:11-21,195-197` | 站点 ID 映射可发现模态，视频站特殊处理配额资格 | Catalog 的模态筛选和抵扣策略 |
| `B/studioServer.mjs:182-222,1090-1101` | 聚合站、视频站和默认图片站目录及模态兜底 | 显式 catalog provider，未注册拒绝 |
| `B/studioServer.mjs:1157-1190` | 任务准备优先走插件，未命中则按 Hub、Video、Image 分支 | 所有站点使用同一插件契约 |
| `B/studioServer.mjs:350-413` | 一口价、视频秒价、图片单价、字符单价分别注入 | 编译为 `PricingSpec` |
| `B/jobEngine.mjs:749-768,833-918` | hub、video、图片、原生单位、固定积分分别估算和结算 | `MeterSpec + PricingSpec + SettlementPolicy` |
| `B/ledgerDb.mjs:172-195,323-350,417-456,561-564` | 张数、视频毫秒、积分、字符、次数、档位及展示单位写死 | UnitRegistry 和显式替代关系 |
| `B/ledgerMirror.mjs:11-31` | 通过 `sub:`、`topup`、空字符串及 grant 来源推断池类型 | 显式 pool class 和 grant provenance |
| `B/studioServer.mjs:710,1121`、`bff/server.mjs:41-53` | slug 别名表、交易号站点前缀 | SiteRegistry 与独立订单编号 |
| `B/sites/mediaSites.mjs:428-449` | music、model3d 固定注册预约模块 | `lifecycle=prelaunch` 与 waitlist 能力 |
| `ops/studio-merged/sites.json:17-27` | 每站配置固定 ID、slug、目录、端口 | 从统一站点注册信息生成部署清单 |

这里需要区分两类硬编码。

`tr_`、`sr_` 等 SKU 前缀本身主要是历史命名，只要作为不透明标识保留，代价较小。`siteId === ...` 参与价格、扣费、路由和准入判断则属于业务耦合，应该优先清除。

### 2.4 新增模板或池类型究竟需要改多少处

以下为当前副本可见的**最少独立修改职责**，不是对完整生产仓库的精确文件统计。

| 扩展目标 | 至少涉及 | 证据 |
|---|---:|---|
| 新增现有生态、已有模板的积分站 | 配置及基础设施接入，核心代码可为零 | `G/apiduo_site_profile.go:904-978,1164-1198` |
| 新增客户端生态 | 至少 5 个职责 | `G/apiduo_site_profile.go:57-61,170-240,594-607`、`GW/apiduo-sites/index.tsx:58-61`、`GW/apiduo-coding-plan/lib/site-context.ts:57` |
| 新增 `image-studio-v1` 模板，仍沿用 coding 壳 | 至少 4 个职责，另加组件实现 | `G/apiduo_site_profile.go:385-393`、`GW/apiduo-sites/index.tsx:542-543`、`GW/apiduo-coding-plan/landing/surface-home.tsx:46-56`、`GW/apiduo-coding-plan/console/coding-plan-console.tsx:281,406-466` |
| 新增独立 Studio Surface | 在模板之外至少再增加 3 个职责 | `gateway/common/apiduo_surface.go:16-35,90-105`、`G/apiduo_site_resolver.go:11-31`、`GW/apiduo-coding-plan/landing/surface-home.tsx:64-72` |
| 新增第四种 Go 池 | 至少 9 个职责 | `G/apiduo_site_pool.go:27-95,550-597,987-1077`、`G/apiduo_site_pool_main.go:125-167,206-243`、`G/apiduo_site_profile.go:1631-1650`、`GW/apiduo-sites/api.ts:217`、`GW/apiduo-sites/index.tsx:805-858`、`GW/apiduo-coding-plan/landing/credits-site-landing.tsx:220-248` |
| 增加原生张数订阅 | 上述池修改仍不够，还需资产单位、分配、报价、结算与账单 | `G/subscription.go:343-375`、`G/apiduo_site_entitlement.go:267-348`、`B/ledgerDb.mjs:411-571` |

最值得治理的是最后一项。**一旦增加一种计量单位就需要增加一种 `pool_kind`，说明池模型缺失独立的资产维度。**

---

## 三、本质同构与本质差异分析

### 3.1 七个维度逐一对比

| 维度 | Go 客户端订阅站 | Node 工作台站 | 架构裁决 |
|---|---|---|---|
| 身份与租户 | 网关用户、Host、site_key、绑定订阅 | 网关 UID 映射 external_id，再建立站内 UID 与会话 | 身份同构，账户作用域需要独立 |
| 商品 | SubscriptionPlan，站点积分包、月池、年池 | SKU，可同时包含积分和多个原生配额 | 同构为商品发放一组权益 |
| 计量与定价 | 百万 token 五项费率，转换为 quota | 张、秒、字符、次、固定积分、实际 token 成本 | 计量不同，定价过程可统一 |
| 权益池与窗口 | 按订阅池类型选池，站点积分池豁免窗口 | 按 grant、单位、档位分摊，API 另有窗口 | 同构为资产资格、分配与准入策略 |
| 冻结与结算 | Coding 绑定订阅预扣，支持 Gate 准入 | 多 grant 冻结，按批次交付捕获和退款 | 状态机同构，交付生命周期不同 |
| 卡密 | 用户全局 quota 充值 | 站点商品快照履约 | 兑换载体同构，资产归属不同 |
| Key | Coding 专用令牌绑定订阅和席位 | API 专用令牌绑定站点用户，普通工作台走会话 | 凭证可以统一描述，授权范围不能互通 |

下面逐项展开。

### 3.2 身份与租户

**同一个自然人可以共享身份，但不能隐式共享余额、套餐、限流及模型授权。**

Go 侧已有用户级主体与站点级权益分离的基础。

- `G/apiduo_site_entitlement.go:145-223` 按 Host 和 `site_key` 过滤套餐、用户订阅。
- `G/apiduo_site_pool.go:682-693` 按 `user_id + site_key` 查询个人池。
- `docs/workbuddy-apiduo-cn-rollout-2026-12-31.md:6,10` 记录主站及客户端站共享账号库和父域 Cookie 配置。

BFF 侧采取另一种实现。

- `B/studioServer.mjs:697-706` 使用网关用户 ID 作为 `externalId`，在本站建立本地用户。
- `B/ledgerDb.mjs:124-140` 按站点和 external_id 查找用户。
- `B/migrations/definitions.mjs:45-50` 已有 `identity_realm`，但唯一性仍是 `(site_id, external_id)`。
- `B/studioServer.mjs:427-450,504-523` 使用独立 HttpOnly Cookie、站点会话及锁站逻辑。
- `B/studioServer.mjs:879-924` 跨站票据消费后在目标站建立用户与本站权益。

**结构性缺口**是身份签发域没有真正进入唯一键。未来把独立网关或独立数据库纳入同一身份体系，两个来源相同的数值 UID 不能直接视为同一个人。

建议采用以下映射。

```text
Identity(issuer, external_subject)
             │
             ├── SiteAccount(workbuddy)
             ├── SiteAccount(image)
             └── SiteAccount(translate)
                       ├── WebSession
                       └── DeveloperCredential
```

Cookie 域、SSO 和凭证类型属于认证层。权益归属必须由 `SiteAccount` 及授权范围决定。

### 3.3 商品与套餐

Go 当前把商品及实际权益分成了 `SubscriptionPlan` 和 `UserSubscription`，订单完成时创建订阅实例。

证据见 `G/subscription.go:587-729,742-790`。

BFF 的 SKU 可以一次发放多种资产。

- `B/pricing.mjs:56-84` 展示永久积分与限期赠分组合。
- `B/pricing.mjs:85-99` 展示多档张数月卡。
- `B/pricing.mjs:182-199` 展示多档秒数月卡及新手赠送。
- `B/ledgerDb.mjs:315-355` 按商品内容分别发放积分、张数、视频毫秒和任意原生配额。
- `B/apiPlanEngine.mjs:138-217` 额外支持 API 订阅和加量包。

这里存在一个重要业务事实。

**副本中的图片、视频月卡并不都天然附带通用积分。** 图片月卡主要发放张数，视频月卡主要发放秒数，积分包和新手赠送可另行存在。不能在迁移时把所有月卡统一解释成固定积分余额。

建议统一为：

```text
Product / SKU
    ├── MoneyPrice
    ├── PurchasePolicy
    └── GrantSpec[]
          ├── 一笔具有有效期的基础张数
          ├── 一笔具有有效期的进阶张数
          ├── 一笔永久积分
          └── 一项 API 准入权益
```

订阅周期只描述商品或合同的生命周期，资产类型由 `GrantSpec.unit_code` 独立决定。

### 3.4 计量与定价

#### Go 目前的站点费率注入只支持 token 维度

**结论明确，当前独立站注入路径只生成线性 token 表达式。**

`G/apiduo_site_profile.go:103-113` 的字段如下。

| 字段 | 实际语义 |
|---|---|
| `pin_credits` | 每百万未缓存输入 token 积分 |
| `pout_credits` | 每百万输出 token 积分 |
| `pcr_credits` | 每百万缓存读取 token 积分 |
| `pcc_credits` | 每百万缓存写入 token 积分 |
| `pcc1h_credits` | 每百万一小时缓存写入 token 积分 |
| `multiple` | 根据输入价格和锚点派生的展示倍率 |

`G/apiduo_site_entitlement.go:267-282` 生成的实际表达式为：

\[
C =
\frac{
pP_{in}+cP_{out}+crP_{cr}+ccP_{cc}+cc_{1h}P_{cc1h}
}{10^6}
\]

最终换算为站点内部 quota：

\[
Quota = Round(C \times Q)
\]

其中 Q 是每积分对应的内部 quota 数量。

进一步证据：

- `G/apiduo_site_profile.go:569-586` 要求至少输入或输出价格大于零，并对缓存价格补默认值。
- `G/apiduo_site_entitlement.go:285-348` 估价阶段只提供 prompt token，完成 token 为零，RequestInput 为空。
- `G/apiduo_site_entitlement.go:15-24,103-128` 冻结的订阅费率中没有 `multiple`，说明它不参与实际扣款。
- `G/apiduo_site_entitlement.go:328-330` 虽然判断了非 token BillingUnit，但本站表达式生成器没有生成这些计费形式。

因此，不能从底层出现 `tiered_expr` 或 BillingUnit 字段推导出当前 SiteModelRate 已支持任意量纲。底层表达式引擎本身的完整能力，副本不足以证明。

#### BFF 已体现多种真实的计价函数

| 计价方式 | 计算语义 | 代码位置 |
|---|---|---|
| 固定积分 | 直接冻结指定积分，按交付情况捕获 | `B/jobEngine.mjs:749-751,834-840` |
| 图片 | 每张积分 × 清晰度系数 × 数量 | `B/pricing.mjs:40-46,440-445`、`B/jobEngine.mjs:909-918` |
| 视频 | 按模型及分辨率确定单秒成本、积分和档位，再乘秒数 | `B/pricing.mjs:220-245`、`B/jobEngine.mjs:896-906` |
| 聚合站视频 | 由分辨率和实际成本函数折算未来点，允许运营覆盖秒价 | `B/pricing.mjs:429-438`、`B/jobEngine.mjs:869-875` |
| 聚合站文本 | 输入输出 token 成本、缓存成本及固定成本，折算未来点 | `B/pricing.mjs:449-464`、`B/jobEngine.mjs:757-761,876-885` |
| 翻译 | 源字符数 × 单价，或者一口价 | `B/apiPlanEngine.mjs:635-640,782-788,832-838` |
| 搜索 | 每次固定积分 | `B/apiPlanEngine.mjs:642-645,869-873` |
| 原生量纲 | 优先用对应单位，不足部分按积分补差 | `B/ledgerDb.mjs:423-470` |

BFF 本身已经存在混合计价雏形。`B/pricing.mjs:453,463` 的文本成本计算包含 token 费用和 `fixedUsd`，只是该组合目前存在于采购成本路径。

#### 毛利护栏也需要统一

Go 的 `G/apiduo_site_profile.go:1554-1584` 主要检查同类商品总价倒挂、单位售价倒挂。公开副本中没有看到等价的跨模型最坏成本计算。

BFF 则存在三个层次的成本机制。

1. 图片池、视频池设置可抵扣的成本上限。见 `B/pricing.mjs:14-38,227-233`。
2. 模型积分单价根据成本和目标毛利计算。见 `B/pricing.mjs:279-290`。
3. 后台模型和套餐保存时执行成本预检。见 `B/siteConfigStore.mjs:387-440,496-540`、`B/siteOpsRoutes.mjs:438-454`。

**发现一项可由源码直接确认的高严重度计算缺陷。**

`B/siteConfigStore.mjs:693-695` 对 `videoQuotas` 除以 1000 后再乘每秒成本。但 `B/pricing.mjs:182-195` 的 SKU 数量是秒，`B/ledgerDb.mjs:332-337` 在发放时才乘以 1000 转成毫秒。

以源码中的视频轻享月卡为例，按护栏自身使用的汇率 7.2 计算。

| 项目 | 计算 | 最坏成本 |
|---|---|---:|
| 基础池 | 180 秒 × 0.012 美元/秒 × 7.2 | ¥15.552 |
| 高清池 | 30 秒 × 0.034 美元/秒 × 7.2 | ¥7.344 |
| 正确合计 | 两项相加 | **¥22.896** |
| 当前护栏公式 | 正确合计 ÷ 1000 | **¥0.022896** |

按 ¥59 售价，正确的上述成本口径对应约 61.19% 毛利，现有公式接近 99.96%。

这里是静态公式复算，尚未核对生产热配置。

另有两处护栏一致性问题：

- `B/pricing.mjs:21` 与 `B/siteConfigStore.mjs:19` 分别使用 7.3、7.2。
- `B/siteConfigStore.mjs:503-539` 对新增 SKU 和整体替换的阻断条件不一致，`replace=true` 时不会进入最终抛错条件。

因此毛利护栏应纳入统一定价发布流程，且明确区分用户售价、实际采购成本、预计最坏成本和促销补贴。

### 3.5 权益池、扣减顺序与窗口

这是两套系统最值得互相借鉴的部分。

#### Go 的实际语义

`G/apiduo_site_pool.go:66-95,658-768` 描述的顺序可以概括为：

```text
同用户、同站点、个人有效订阅
             │
             ▼
subscription → yearly → topup
             │
             ▼
同类型先到期，再按 ID
             │
             ▼
优先选择模型允许且余额足够的单池
             │
             ▼
不足时进入候选回退，交给后续准入处理
```

需要特别注意：

- `SelectSitePoolFromCandidates` 返回一个订阅，未实现像 BFF 一样的一次请求跨多个 grant 分摊。
- 绑定团队席位的令牌保持原池。见 `G/apiduo_site_pool.go:662-665`。
- 合池时使用 `max(now, oldEnd)` 作为新期限基准，额度直接相加。候选还包括 expired 状态。见 `G/apiduo_site_pool.go:426-431,547-585`。
- 合池会合并模型权限，重复 TargetID 使用后写入的费率覆盖。见 `G/apiduo_site_pool.go:601-608,795-804`。

#### Go 窗口豁免

`G/apiduo_site_pool_main.go:14-33` 定义了：

- 空值，兼容传统计划。
- `exempt`，纯余额扣减。
- `rolling`，预留的滚动窗口模式。

但 `G/apiduo_site_profile.go:1629-1650`、`G/apiduo_site_pool.go:1147-1151` 会把当前站点积分合同设为 exempt。

豁免依赖兼容既有 Gate 的哨兵值：

```text
short_limit = long_limit = 1 << 40
```

证据见 `G/apiduo_site_credit_pack.go:15-21,45-53`。

因此，在目前实现中，增加非空 `site_key` 与启用窗口型订阅之间仍有结构性冲突。

#### BFF 的实际语义

`B/ledgerDb.mjs:411-470` 实现更细的资产选择。

| 模型要求 | 可使用的配额顺序 |
|---|---|
| basic | basic → adv → flag → 通配池 |
| adv | adv → flag → 通配池 |
| flag | flag → 通配池 |

同档内按照有限到期优先、到期时间升序、ID 升序分配。允许一次请求跨多个 grant。

原生配额不足时，按缺口换算积分。积分自身再使用独立的 FEFO 排序，同到期时优惠积分具有更高优先级。

这意味着 `pool_tier` 和 `pool_kind` 是两条不同的轴：

- `pool_kind` 描述权益来源或合同类型。
- `pool_tier` 描述可抵扣的产品档位。
- `unit_code` 描述资产的物理量纲。
- `pool_group` 描述一组资产及其限制策略的归属。

这四者不能合并成一个枚举。

#### Search、Translate API 的特殊行为

`B/apiPlanEngine.mjs:440-545` 实际采用以下逻辑。

1. 计算有效订阅中的最大 RPM 和最大并发值，按用户、站点聚合所有 API Key。
2. 订阅按到期顺序查找能够独立负担本次预扣，且双窗口准入成功的池。
3. 根据 `allowOverflow` 决定是否使用 topup。
4. 存在窗口阻断且无法接力时返回 429。
5. 没有窗口阻断时才可能使用空组积分作为兜底，否则额度不足返回 402。
6. 订阅预扣立即记入短、长窗口。

这比简单的「订阅优先、加量包其次」包含更多语义。

**还有一个目前容易被低估的渠道差异。**

普通工作台提交经过：

`B/studioServer.mjs:1157-1209` → `B/jobEngine.mjs:833-918` → `B/ledgerDb.mjs:450-456`。

积分查询默认没有 `pool_group` 限制。

API 请求经过：

`B/apiPlanEngine.mjs:501-545` → 带 `creditGrantFilter` 的 `estimateAndHoldBatch` → 窗口记账。

因此，网页和 API 可以共享同站积分，但网页扣到 API 订阅组积分时，当前可见路径没有执行 API 的窗口记账。

这是否符合既定商品合同，需要业务确认。迁移必须先保留真实行为并显式建模，不能假设两个渠道的准入完全相同。

### 3.6 预扣、冻结、结算与退款

两侧都可以映射为资金状态机。

| 环节 | Go | BFF |
|---|---|---|
| 准入 | Coding 令牌、订阅、席位、模型和 Gate | 用户会话或 API Key、模型、配额、窗口和限流 |
| 预扣 | 使用订阅额度，`AmountUsed` 已包含预扣 | grant 的 `amount_held` 增加 |
| 分配 | 可见选池函数选择单一订阅 | 分配到多个 grant，记录 alloc |
| 成功 | 依赖 Coding 专用结算路径 | 将 held 转为 used |
| 部分交付 | 完整实现未提供 | 支持按比例、指定捕获量及实际用量结算 |
| 失败 | 存在退款、待结算记录语义 | 原分配释放，API 窗口同步冲正 |
| 幂等 | 可见请求记录与预扣机制 | batch settled_at、流水幂等标记及 API 状态 |

Go 证据见 `G/apiduo_site_pool_admin.go:63-80`、`G/subscription.go:1538-1555,1640-1646,1722-1729,1880-1917`。

BFF 证据见 `B/ledgerDb.mjs:73-89,411-479,489-571,593-602`、`B/jobEngine.mjs:737-798`、`B/apiPlanEngine.mjs:566-607`。

这里有三项重要区别。

**第一，余额字段语义不同。**

Go 管理逻辑明确说明 `AmountUsed` 已包含预扣，BFF 可用余额为：

```text
available = amount_total - amount_used - amount_held
```

直接复制字段会产生重复冻结或虚增余额。

**第二，部分交付退款不具有统一的比例公式。**

- 普通批次默认使用向下取整的交付比例。见 `B/ledgerDb.mjs:507-517`。
- 一口价使用四舍五入。见 `B/jobEngine.mjs:749-751`。
- 聚合站文本按实际 token 成本重新计算。见 `B/jobEngine.mjs:757-761`。
- 视频站原生秒池按实际时长比例捕获，但同时将积分补差设为全部捕获。见 `B/jobEngine.mjs:763-768`。

**第三，退款后的结果交付策略不同。**

网页任务取消后仍可能保留迟到的生成结果，见 `B/jobEngine.mjs:740-744`。API 若已超时退款，会拒绝后续成功交付，见 `B/apiPlanEngine.mjs:570-575`。

统一核心需要允许渠道定义交付政策。

### 3.7 卡密充值

Go 的 `G/redemption.go:136-187`：

```text
Redemption → 状态占用 → creditTopUpQuota(userId, quota)
```

`G/user.go:97-98` 有用户级 quota 字段。当前副本中的兑换入口没有站点商品、量纲、套餐、分池参数。最终钱包写入辅助函数未被抽取。

BFF 的 `B/ledgerDb.mjs:365-396`：

```text
RedeemCode
    → 校验站点、状态、可用次数
    → 读取商品权益快照
    → 生成订单
    → grantPackage
    → 发放各类 grant 或 API 订阅
```

`B/studioServer.mjs:87-92` 通过事务钩子处理 API 商品，`B/ledgerDb.mjs:315-316` 避免 API 额度被重复发放。

**统一方式是把兑换码抽象为一种商品履约来源。**

主站钱包充值码继续发放钱包资产；独立站兑换码只发放目标站点已冻结的商品权益。

### 3.8 Key 体系

| 凭证类型 | 主体 | 授权范围 | 实际扣费账户 |
|---|---|---|---|
| 主站开发者 Key | 网关用户 | 普通开发者 API | 全局钱包，作为业务背景参照 |
| Coding Key | 网关用户、绑定订阅，可含席位 | Coding 协议、模型及席位范围 | Coding 订阅池 |
| 翻译、搜索 API Key | BFF 站内用户 | 本站开放的开发者端点 | 本站 API 权益池 |
| Web Session | BFF 站内用户 | 工作台能力 | 本站原生权益 |

`gateway/middleware/auth.go:732-789,814-838` 明确 Coding 令牌与普通令牌属于不同的表和上下文，并检查订阅、席位及授权。

`B/apiPlanEngine.mjs:297-307` 同时通过前缀、密钥哈希、站点和状态验证 API 凭证。

`B/developerApiRoutes.mjs:149-166` 由站内登录会话管理开发者 Key。

统一时需要保留 `credential_kind`、`issuer`、`site_scope`、`account_scope`、`entitlement_binding`、`seat_binding` 和 `operation_scopes`。前缀只参与凭证识别，不能充当权益授权依据。

### 3.9 哪些差异必须保留

| 必须保留的领域差异 | 可以消除的历史实现分叉 |
|---|---|
| 张数、毫秒、积分、钱包 quota 等资产的单位和精度 | Go 与 BFF 不同的站点命名规则 |
| API 同步调用与生成任务异步交付 | 商品模板散落在多个模块 |
| 团队席位与个人权益的授权范围 | 使用站点 ID 选择计费函数 |
| 滚动窗口、额度上限、RPM、并发的独立约束 | 以特定池名称隐含窗口策略 |
| 实付货币、赠送权益和采购成本的财务口径 | 多套独立 SKU 命名和礼包派发入口 |
| 预约、可购买、可调用等生命周期状态 | 前端和后端分别维护能力白名单 |

上述差异分别可以在 `G/apiduo_site_pool.go:658-768`、`B/ledgerDb.mjs:315-479`、`B/apiPlanEngine.mjs:440-545`、`B/jobEngine.mjs:737-798`、`B/sites/mediaSites.mjs:428-449` 中定位。

---

## 四、目标统一领域模型

### 4.1 总体设计

建议采用 **一套领域契约、一个权益账本权威、多个交付适配器**。

```text
                          Site Registry
               域名 / 品牌 / 能力 / 生命周期
                               │
                         SiteContext
                               │
               Identity ─── SiteAccount
                               │
          ┌────────────────────┼────────────────────┐
          │                    │                    │
      Coding API          Developer API         Web Studio
      客户端适配器          开发者适配器          工作台适配器
          │                    │                    │
          └────────────────────┼────────────────────┘
                               │
                    Unified Site Kernel
          ┌──────────────────────────────────────────┐
          │ Catalog       模型、规格、渠道与授权       │
          │ Product       商品及权益发放合同           │
          │ Meter         标准化用量与交付事实         │
          │ Pricing       报价、冻结价格、实际计价     │
          │ Entitlement   权益与有效期                 │
          │ Pool          资产归属、排序、替代         │
          │ Admission     Gate、窗口、RPM、并发        │
          │ Reservation   预扣和分配                   │
          │ Settlement    捕获、释放、过期、冲正       │
          │ Ledger        追加式流水、对账             │
          └──────────────────────────────────────────┘
                               │
                ┌──────────────┴──────────────┐
                │                             │
            Go Relay / Gate             Node Job Engine
            流式与同步请求                异步、批次、工作流
```

目标模型保留 Go 专业的网关准入和 BFF 专业的工作台执行能力。核心负责决定用户可用什么、需要扣什么以及最终扣多少。

设计主要复用 `G/apiduo_site_profile.go:137-155`、`G/apiduo_site_pool_main.go:35-60`、`B/migrations/definitions.mjs:358-495`、`B/jobEngine.mjs:982-1032` 中已有机制。

### 4.2 SiteSpec 与身份

```text
SiteSpec {
  tenant_id          UUID
  site_id            UUID
  site_key           string
  legacy_aliases[]   { namespace, value }
  hosts[]            DNSName
  public_origin      URL

  lifecycle          draft | prelaunch | active | suspended
  surface_kind       coding_portal | studio | developer_portal
  template_key       RendererRef
  ecosystem          AdapterRef?
  channels[]         ChannelSpec
  capabilities[]     CapabilityRef

  identity_realm     IdentityIssuerRef
  session_policy     SessionPolicyRef
  catalog_revision   RevisionRef
  product_revision   RevisionRef
  pricing_revision   RevisionRef
  procurement_ref    CredentialRef
  ledger_partition   PartitionRef
  revision           int64
}
```

其中：

```text
ChannelSpec {
  kind               web_session | coding_key | developer_key
  operations[]       OperationRef
  credential_policy  PolicyRef
  admission_policy   PolicyRef
  spending_policy    PolicyRef
  delivery_policy    PolicyRef
}
```

`site_id` 使用不可变内部标识。`site_key` 用于人类经营管理，Host 用于访问，slug 用于展示，三者互不推导。

这是现状必须先处理的兼容性问题。

`G/apiduo_site_profile.go:253-262` 的站点名称校验只接受小写字母、数字和连字符。BFF 的 `site_image`、`hub_future`、`site_translate` 均含下划线，不能直接作为 Go site_key。

建议显式维护映射。

| 新站点标识 | 当前 Go 归属 | 当前 BFF 标识 | 收敛规则 |
|---|---|---|---|
| tokenplan | 空 site_key 的传统 Coding 范围 | 无 | 保留历史归属选择器 |
| workbuddy | workbuddy | 无 | 现有 Profile 映射 |
| image | 无 | site_image | 保留 legacy alias |
| future | 无 | hub_future | 保留 legacy alias |
| translate | 无 | site_translate | 保留 legacy alias |
| writing | 无 | site_writing | 域名对应 write |
| model3d | 无 | site_model3d | 域名对应 3d |

依据见 `ops/studio-merged/sites.json:9-27`、`F/core/sites/sitePresets.json:116,423,735,1010,1214,1420,1573,1790,1993,2198,2337`。

### 4.3 Catalog、Product 与 Entitlement

```text
CatalogEntry {
  site_id
  catalog_revision
  public_id
  target_id
  variant_id
  operation
  modality
  accepted_specs[]
  meter_spec_id
  pricing_spec_id
  allowed_channels[]
  eligible_pool_selectors[]
  execution_adapter
  enabled
}
```

这里必须保留 `variant_id`。

同一个视频 `target_id` 可以有多个分辨率及不同秒价。`B/pricing.mjs:227-243` 已使用模型名与分辨率组合形成规格键。

```text
ProductSpec {
  site_id
  sku_id
  sku_code
  revision
  sale_price_minor
  currency
  purchase_policy
  grants[]           GrantSpec
  activation_policy
  renewal_policy
}
```

```text
GrantSpec {
  asset_code
  amount_atoms
  pool_spec_id
  validity
  source_kind
  catalog_scope
  pricing_binding
}
```

```text
Entitlement {
  entitlement_id
  site_id
  account_id
  owner_kind         personal | team
  product_snapshot
  source_kind        purchase | redeem | signup | bonus | admin
  source_event_id
  valid_from
  valid_until
  status
  catalog_snapshot
  pricing_snapshot
  admission_snapshot
  overrides_revision
}
```

推荐统一关系：

```text
Order / Redeem / Gift
          │
          ▼
    Entitlement
          │ 1:N
          ▼
       Grant ────────── Pool
          │
          ▼
   LedgerEntry[]
```

一个 SKU 可以产生多个 Grant。一个逻辑 Pool 可以聚合多个不同发放批次。余额、到期和实际扣减分配保留到 Grant。

**禁止通过合池丢弃购买批次的费率及来源。**

现有 Go 的 `SitePoolGrant` 可作为迁移事件来源，BFF 的 `quota_grants` 可作为余额批次来源。依据见 `G/apiduo_site_pool_main.go:35-60`、`B/ledgerDb.mjs:157-167`。

### 4.4 MeterSpec 与 PricingSpec

#### 计量和资产必须分离

视频生成 5000 毫秒属于计量事实，可以抵扣 5000 毫秒配额，也可以折算为若干积分。二者不应共用一个字段。

```text
MeterSpec {
  meter_id
  revision
  dimensions[] {
    code
    base_unit
    source
    precision
    aggregation
    validation
  }
  estimate_strategy
  actual_strategy
  canonical_spec_schema
}
```

建议内置的计量维度如下。

| Meter | 基础单位 | 获得来源 |
|---|---|---|
| input_token | token | 实际上游用量 |
| output_token | token | 实际上游用量 |
| cache_read_token | token | 实际缓存用量 |
| cache_write_token | token | 实际缓存用量 |
| cache_write_1h_token | token | 实际缓存用量 |
| image_count | 张 | 实际交付数 |
| video_duration | 毫秒 | 规范化请求和实际交付时长 |
| source_char | 字符 | 服务端统一字符计数规则 |
| request_count | 次 | 成功请求或合同规定的调用单位 |
| batch_count | 批 | 实际任务批次 |

```text
PricingSpec {
  pricing_id
  revision
  output_asset
  binding_mode       purchase | request | explicit_override
  components[] {
    type             linear | fixed | tiered | spec_table
    meter
    rate_numerator
    rate_denominator
    conditions
    charge_scope     request | batch | item | duration
    rounding
  }
  minimum_charge
  maximum_charge
  rounding_scope
  refund_policy
  overrun_policy
  cost_policy_ref
  evaluator_version
  content_hash
}
```

#### Go 最小且正确的模型扩展

建议保留现有 `SiteModelRate` 字段和历史 JSON，增加一个可选、版本化的定价结构。

```text
SiteModelRate
  原有 public_id / target_id / token prices / multiple
  + variant_id
  + pricing_spec
  + meter_spec_ref
```

同步扩展 `SubscriptionModelRate` 和订单、订阅、请求定价快照。单独扩展管理后台的 DTO 不能完成这项改造。

现有代码需覆盖的关键位置：

| 模块 | 修改目标 |
|---|---|
| `G/apiduo_site_profile.go:103-113,545-586` | 根据 pricing 类型分别执行合法性校验 |
| `G/apiduo_site_entitlement.go:15-42,103-128` | 完整冻结计价规则及规格，避免只按 TargetID 索引 |
| `G/apiduo_site_entitlement.go:267-348` | 拆分计量、定价与内部 quota 换算 |
| `G/apiduo_site_pool.go:795-821` | 防止合池覆盖不同版本的费率合同 |
| `G/apiduo_site_resolver.go:67-77` | 对外提供真实计价单位、规格和展示价格 |
| `B/jobEngine.mjs:833-918` | 将特殊站点价格分支逐步编译成统一规则 |

建议统一的纯计算接口：

```text
Quote(pricing_snapshot, estimated_usage, canonical_spec)
    → estimated_charge

Price(pricing_snapshot, actual_usage, delivery_facts)
    → final_charge

Allocate(charge, eligible_grants, spending_policy)
    → allocations[]
```

例如，以下均为目标模型的规则示意。

| 场景 | PricingSpec 表达方式 |
|---|---|
| 每百万输入、输出 token | 五个 linear 分量，各自分母为 1,000,000 |
| 每次搜索 5 积分 | fixed，scope=request |
| 每张图片 25 积分 | linear，meter=image_count |
| 2K 图片消耗两倍 | spec_table 选择清晰度系数 2 |
| 视频 768P、1080P 不同秒价 | spec_table 选择价格，再乘 video_duration / 1000 |
| 每次调用 2 积分再加 token | fixed + linear token components |
| 每次生成套餐一口价 | fixed，明确 scope=request 或 batch |
| 纯原生张数扣减 | 输出资产为 image_count，积分作为缺口补差 |
| 翻译按千字符 | linear，meter=source_char，分母 1000 |

**计算精度要求**

统一使用整数最小资产单位和有理数或定点价格。明确单次、单批、单项、整单的舍入位置。相同快照与相同用量必须得出相同结果。

尤其不能把一次请求的固定费用伪装成输入 token 价格。否则零输入请求、缓存命中、重试、批次拆分及预扣倍率都会改变收费语义。

#### 成本与售价分离

增加独立的 `CostSpec`，记录采购价格、币种、汇率版本、成本单位和规格映射。

```text
CostPolicy {
  procurement_price_revision
  fx_revision
  max_cogs_by_tier
  minimum_margin
  worst_case_usage
  subsidy_policy
  override_audit
}
```

用户侧计价只依赖冻结的 PricingSpec。成本变化触发新价格建议、护栏或下架，不应隐式改写在途任务的合同价格。

### 4.5 PoolSpec 与 WindowPolicy

```text
PoolSpec {
  pool_spec_id
  asset_code
  pool_class         subscription | topup | gift | general
  tier
  group_strategy
  eligibility
  priority
  ordering           fefo | fifo | explicit
  allocation_mode    single_fit | split_grants
  substitute_tiers[]
  fallback_policy
  validity_policy
  rollover_policy
  merge_policy
  window_policy_ref
  channel_scope[]
}
```

```text
WindowPolicy {
  policy_id
  mode               exempt | rolling | fixed_period
  windows[] {
    duration_ms
    limit_atoms
    asset_code
  }
  scope              account | entitlement | seat
  reserve_counts
  refund_time_basis
  overflow_policy
}
```

同时独立维护：

```text
AdmissionPolicy {
  rpm_limit
  concurrency_limit
  token_limit
  aggregation_scope
  aggregation_method
  lease_duration
  gate_adapter
}
```

以下字段全部需要互相正交。

| 业务问题 | 应由哪个字段回答 |
|---|---|
| 用户持有什么资产 | asset_code |
| 每项资产能抵扣什么 | eligibility、tier |
| 属于何种商品来源 | pool_class、source_kind |
| 一个月还是一年 | validity_policy |
| 到期是否结转 | rollover_policy |
| 多买是否延长 | merge_policy |
| 先扣哪个 | priority、ordering |
| 一次能否拆池 | allocation_mode |
| 是否受双窗口限制 | WindowPolicy |
| 是否受 RPM、并发限制 | AdmissionPolicy |
| 网页能否消费 API 积分 | channel_scope、spending_policy |

年付订阅可以表达为：

```text
pool_class = subscription
validity = 1 calendar year
priority = 20
```

月度张数订阅可以表达为：

```text
pool_class = subscription
asset_code = image_count
validity = 1 calendar month
tier = basic
priority = 10
```

今后不必增加 `monthly_image_subscription`、`yearly_video_subscription` 一类持续增长的复合枚举。

现有 Go 兼容实现仍可以保留三个 legacy pool_kind，内部转换为这些独立属性。

### 4.6 Reservation、Settlement 与账本

```text
Reservation {
  reservation_id
  site_id
  account_id
  channel
  credential_id
  entitlement_binding
  operation
  request_id
  idempotency_key
  payload_hash
  batch_index

  catalog_snapshot
  pricing_snapshot
  canonical_spec
  estimated_usage
  estimated_charges[]

  status
  version
  lease_until
  created_at
}
```

```text
ReservationAllocation {
  reservation_id
  grant_id
  entitlement_id
  asset_code
  tier
  reserved_atoms
  captured_atoms
  released_atoms
  expired_atoms
  window_event_id
}
```

```text
Settlement {
  settlement_id
  reservation_id
  settlement_key
  actual_usage
  delivery_facts
  final_charges[]
  reason
  settlement_status
  settled_at
}
```

建议采用以下状态机。

```text
            准入失败
Created ───────────────► Rejected
   │
   ▼
Reserved ──────────────► Released
   │
   ▼
Executing
   │
   ├────► Uncertain ─────► 对账与恢复
   │                           │
   ▼                           ▼
SettlementPending ◄────────────┘
   │
   ├────► Captured
   ├────► PartiallyCaptured
   └────► Released
```

核心约束：

1. 每个业务请求和批次只允许一次经济意义上的冻结。
2. 同一幂等键必须绑定相同请求内容。
3. 终态切换采用版本 CAS，捕获、释放、流水与窗口调整在同一权威事务中完成。
4. 每笔退款指向原 Grant，禁止重新选择最优池。
5. 冻结期间到期的未消费权益独立记为到期，不恢复为可用余额。
6. 不能把上游状态未知直接视为调用失败。
7. Gate 外部计数与数据库结算通过稳定事件 ID 和可重放的事务消息同步。

建议账本采用追加式事件，每项资产独立守恒。

```text
发放总额 + 已批准调整
  = 可用余额
  + 冻结余额
  + 已消费
  + 已过期
  + 已撤销
```

对于已经完成的冻结分配：

```text
reserved = captured + released_available + expired_on_release
```

对于在途冻结：

```text
reserved = open + captured + released_available + expired_on_release
```

这是对 `B/ledgerDb.mjs:507-546` 中到期退款语义的进一步规范化。现有实现将某些冻结期间到期的释放量并入 used，迁移时需要保留历史账务口径，同时在新流水中拆分真实消费与到期损失。

### 4.7 五类真实业务的覆盖矩阵

| 领域维度 | A. TokenPlan | B. WorkBuddy | C. Image / Video | D. Search / Translate | E. Music / Model3D |
|---|---|---|---|---|---|
| Surface | Coding Portal | Coding Portal | Studio | Studio + Developer Portal | Landing |
| Channel | Coding Key | Coding Key | Web Session | Web Session + Developer Key | Waitlist |
| 身份 | 网关用户及席位 | 网关用户 | 本站账户 | 本站账户 | 预约联系人 |
| 资产 | 传统订阅 quota | 本站 credit | point、image_count、video_ms | point、src_char、call_std | 无售卖资产 |
| 计价 | 兼容现有 Coding 规则 | token 五项费率 | 张数、清晰度、秒价、规格价 | 字符、每次、一口价 | 无 |
| 商品 | 窗口型订阅 | 月度、年度、加量包 | 配额月卡、积分包、礼包 | 原生月卡、API 订阅、加量包 | 无 |
| 窗口 | 保留传统 Gate | exempt | exempt | API 订阅 rolling，topup exempt | 无 |
| 分配 | 绑定订阅及席位规则 | 月→年→加量 | 原生档位→FEFO→积分补差 | API 单组准入与网页原生抵扣分别配置 | 禁止 |
| 结算 | 传统 Coding 适配器 | 传统 Coding 适配器 | 分批、按实际交付 | API 结果与实际字符、网页批次 | 无 |
| 能力 | coding、subscription | coding、credits、client_import | generate、assets、checkout | studio、developer_api、keys | waitlist |

现状映射依据：

- A：`G/apiduo_site_credit_pack.go:24-29`、`G/apiduo_site_notify.go:756-771`、`gateway/middleware/auth.go:762-789`。
- B：`G/apiduo_site_profile.go:1612-1653`、`G/apiduo_site_pool.go:658-768`。
- C：`B/pricing.mjs:85-105,182-199`、`B/jobEngine.mjs:896-918`。
- D：`B/apiPlanEngine.mjs:131-154,440-545`、`B/sites/textSites.mjs:66-117,148-195`。
- E：`B/sites/mediaSites.mjs:428-449`、`B/studioServer.mjs:939-950`。

其余工作台也可直接归入这个框架。

- Future 组合多模态计量，使用本站单一积分资产，见 `B/jobEngine.mjs:865-894`。
- Writing、Audio 采用字符计量及相应原生池，见 `B/sites/textSites.mjs:257-285`、`B/sites/mediaSites.mjs:297-330`。
- Marketing、Canvas 保留工作流与画布执行插件，见 `B/sites/mediaSites.mjs:159-189,443-446`。

预约站应由生命周期和能力声明直接拒绝购买、发 Key、发礼包和生成任务。现有空目录、空套餐以及 prepareJob 拒绝机制可以作为兼容适配器，避免未来因热配置新增 SKU 而意外打开售卖路径。

---

## 五、可拓展性路线图

### P0：统一站点声明和配置发布，保持现有账本权威

**优先级最高。该阶段不要求资金迁移。**

#### 需要调整的模块

| 模块 | 工作内容 |
|---|---|
| `G/apiduo_site_profile.go` | 扩展为版本化站点注册中心，增加站点别名、渠道、能力、生命周期及插件引用 |
| `G/apiduo_site_resolver.go` | 输出统一的公开 SiteContext |
| `B/siteModules.mjs` | 将注册方式从具体站点 ID 改为插件类型和配置引用 |
| `B/pricing.mjs` | 把静态 SKU、礼包、档位、成本参数提取为可版本化配置 |
| `B/apiPlanEngine.mjs` | 将固定 API 站点列表转换为能力声明 |
| `B/developerApiRoutes.mjs` | 端点注册和准入从 SiteContext 派生 |
| `F/App.tsx`、`F/core/sites/siteRegistry.ts` | 从统一能力声明生成路由 |
| `ops/studio-merged/sites.json` | 演进为统一站点注册信息的生成结果 |

插件接口建议控制在以下范围。

```text
SitePlugin {
  validateProfile()
  provideCatalog()
  prepareOperation()
  canonicalizeMeterInput()
  execute()
  collectDeliveryFacts()
}
```

扣款、窗口、余额和退款由核心统一负责。插件不直接修改账本余额。

#### P0 同时修复的关键问题

- 视频套餐成本单位混用。`B/siteConfigStore.mjs:693-695`
- 套餐新增和替换护栏逻辑不一致。`B/siteConfigStore.mjs:503-539`
- 视频请求规格在预扣和实际提交前采用不同的规范化流程。`B/jobEngine.mjs:272-281,896-905,1014-1016`
- 统一公开目录与真实订阅授权范围的校验。`GC/apiduo_coding_surface.go:66-77` 会合并公共模型前缀，而 `G/apiduo_site_entitlement.go:131-143` 对站点订阅只使用快照。
- 发布、回滚都执行同一套关键合同校验。`GC/apiduo_site_profile.go:258-289,302-313` 与 `G/apiduo_site_profile.go:1375-1427` 显示回滚路径没有复用完整发布预检。

#### 兼容、验证、回滚

- 保持现有 site_key、site_id、订单、Key、Cookie、SQLite 和 Gate。
- 对十三站分别生成「旧配置与新配置」差异报告，比较 Host、套餐、礼包、模型、可达路由、计量单位和启用能力。
- 预约站禁止售卖和生成，普通工作台禁止创建开发者 Key。
- 每站独立开关，可回退到旧的 preset 和模块注册表。
- 统一配置发布需保留 revision，调用方按已发布 revision 解析。

### P1：统一计量、报价、权益策略及结算契约

**这是决定未来新增业务是否需要改内核的阶段。**

#### Go 侧

1. 扩展 `SiteModelRate`、`SubscriptionModelRate` 和快照结构。
2. 引入 MeterSpec 和 PricingSpec。
3. 保留旧 token 表达式生成路径，作为 `legacy_token_v1` 适配器。
4. 将 `pool_kind` 与有效期、窗口、排序和单位解耦。
5. 保持 `EffectiveWindowLimits` 的历史哨兵转换。
6. 为新业务增加多 Grant 分配能力，旧 Coding 仍走原有单池语义。

对应 `G/apiduo_site_entitlement.go:103-128,267-348`、`G/apiduo_site_pool.go:550-609,727-768`、`G/apiduo_site_pool_main.go:14-33`。

#### BFF 侧

1. 将 `estimateHoldForBatch` 中的价格分支抽出。
2. 将 `settleBatch` 的比例、取整、实际用量、过期退款变成显式策略。
3. 把 `apiPlanEngine` 的窗口限制与 `pool_group` 选择改成统一政策求值。
4. 为所有预扣记录写入完整的计价版本、计量事实和分配快照。
5. 对每项 API 商品明确网页是否允许消费，是否共享滚动窗口。
6. 将采购成本从用户计价中独立出来。

对应 `B/jobEngine.mjs:737-774,833-918`、`B/apiPlanEngine.mjs:440-607`、`B/ledgerDb.mjs:411-571`。

#### 兼容方案

采用版本化适配：

```text
旧 Go 订阅           → legacy_coding_v1
已有积分站订阅        → site_credit_v1
历史工作台订单及任务   → studio_native_v1
新商品、新任务        → unified_v2
```

已有合同不自动升级。旧订单回调、旧在途任务和历史退款始终根据原快照执行。

#### 验证要求

先进行影子计算，禁止影子引擎实际扣款。

| 验证类型 | 必须覆盖的案例 |
|---|---|
| Token | 普通输入、输出、缓存读取、缓存写入、固定费用和零输入 |
| 图片 | 1K、1.5K、2K、4K，多批次和部分交付 |
| 视频 | 不同分辨率、允许时长、实际交付不足、原生池与积分混付 |
| 权益 | 月池、年池、加量包、礼包混合，余额恰好耗尽 |
| 时间 | 自然月、自然年、固定天数、窗口边界及冻结期间到期 |
| 并发 | 重复请求、同时购买、重复支付回调、取消与成功回调竞争 |
| API | 多订阅、窗口用尽、禁止接力、加量包、RPM、并发 |
| 回滚 | 在途请求跨计价版本、历史套餐下架、原订阅续购 |

验收要求是除已明确修正的缺陷以外，同一输入的资产分配、预扣、最终捕获、窗口净额及拒绝结果一致。

回滚时按站点、商品版本、请求版本切回旧求值器，已冻结的请求继续使用创建时的引擎版本。

### P2：统一账本权威，逐站迁移 SQLite 资金数据

**建议由网关侧吸收 BFF 的多量纲 Grant、Allocation、Entitlement 数据模型。保留 BFF 负责交付。**

不建议直接把 11 套 BFF 余额转换成 Go 的 `user_subscriptions.amount_total`。该结构无法完整表达多个单位、独立有效期、档位、冻结分配及 API 窗口。

目标存储职责如下。

| 领域 | 最终权威 |
|---|---|
| 用户身份、站点注册、商品版本 | 统一核心 |
| Entitlement、Pool、Grant | 统一核心 |
| Reservation、Allocation、Settlement | 统一核心 |
| 钱包及原生权益流水 | 统一核心，按资产分别记账 |
| Gate 实时计数及租约 | 网关 Gate，与核心对账 |
| 工作台任务、批次执行和产物 | BFF 或工作台执行服务 |
| 采购成本和调用对账 | 独立采购记录，与用户结算关联 |
| 本地 SQLite | 迁移期权威或只读历史，最终可保留非资金业务数据 |

#### 推荐迁移顺序

1. music、model3d 先验证站点注册、路由及生命周期，不涉及付费资金。
2. 选择一个普通原生量纲工作台验证完整账本迁移。
3. image、video 验证多档位、混合抵扣及部分交付。
4. future 验证多模态和实际成本计价。
5. search、translate 最后迁移双轨窗口型权益。
6. WorkBuddy 和传统 TokenPlan 继续以旧 Gate 适配器接入，完成结算语义验证后再考虑内部数据收敛。

具体普通工作台的先后次序应依据实际交易量和历史在途数据确定。副本没有生产交易分布，无法独立判断哪个站的资金迁移风险最低。

#### 数据切换方式

```text
旧 SQLite 权威写入
         │
         ├── 一致性快照
         ├── 增量事件同步
         └── 新账本只读影子计算
                     │
                     ▼
             按账户、单位、批次对账
                     │
                     ▼
            单站写入权切换与版本隔离
                     │
                     ▼
               统一账本权威写入
```

必须避免两个账本同时具备独立扣款和退款的决策权。

现有 `B/ledgerMirror.mjs:1-2` 已明确是结构化扩展双写。`B/p2Readiness.mjs:151-162` 的 checks 可以复用，但并不足以证明跨系统资金守恒。

切换前至少验证：

- 每站、每账户、每个 unit_code 的可用、已用、冻结、过期余额。
- 每个 Grant 的有效期、来源、档位和关联订单。
- API 订阅窗口净额、原始计时点和有效限制。
- 未完成任务与冻结分配一一对应。
- 兑换、首充、礼包等历史幂等标记完整。
- 用户实付金额与权益发放记录可追溯。
- 新旧系统用户、订单、订阅与任务 ID 映射无冲突。

**回滚必须区分两个阶段。**

- 新账本尚未接受实际写入时，可直接恢复旧读写路径。
- 新账本已产生实际资金事件后，需要先阻止新增写入，回放切换后的增量并对账，再转回旧权威。不能简单恢复旧 SQLite 快照。

### 5.1 现有单容器合并的准确评价

**部署层已经收敛，实例层及资金层依然分离。**

`docs/merged-single-container-plan-and-verification-2027-01-02.md:12-37` 明确描述了当前模式：

```text
一个容器
  ├── 一个 Go 网关进程
  ├── 十一个 Node BFF 子进程
  ├── 十一个独立 SQLite
  ├── 十一个独立采购与运行配置上下文
  └── 一层 Host 路由
```

配置证据见 `ops/studio-merged/sites.json:9-27`、`ops/studio-merged/compose/docker-compose.merged.override.yml:37-58`。

现阶段保持这些隔离是合理的，原因可以直接从源码找到。

| 仍然存在的单站假设 | 代码证据 |
|---|---|
| SQLite 数据库有实例绑定，错配会拒绝启动 | `B/ledgerDb.mjs:40-55` |
| 每个服务实例创建一个 ledger 与配置存储 | `B/studioServer.mjs:39-45` |
| API 引擎虽然按 siteId 缓存，却接收同一个实例级采购参数 | `B/studioServer.mjs:72-85` |
| 定时任务使用 lockSiteId 或 defaultSiteId | `B/studioServer.mjs:613-661` |
| 配置存储使用全库固定键 | `B/siteConfigStore.mjs:123-144` |
| 历史权益映射唯一键没有站点维度 | `B/migrations/definitions.mjs:395-396` |
| API 幂等索引只包含 user_id、idem_key | `B/migrations/definitions.mjs:322` |
| 冻结来源唯一键没有站点维度 | `B/migrations/definitions.mjs:474` |

所以，直接启用 `boundMode='multi'` 或把十一套 SQLite 合并为一个文件，都无法自动解决这些问题。

真正阻碍统一的根因是**进程被当成租户上下文、数据库文件被当成唯一性边界、站点名称被当成业务策略**。

目标应当让每个请求、后台任务、账本事务都携带明确的 SiteContext。

### 5.2 以后新增一个独立站的理想体验

假设未来增加一个使用现有图片工作台能力的新品牌站，管理端提交一份站点配置即可。

以下为目标配置示意，尚非当前系统可直接使用的配置格式。

```yaml
site_key: new-image
hosts:
  - new-image.apiduo.cn

lifecycle: active
surface_kind: studio
template_key: image-studio-v1

channels:
  - web_session

capabilities:
  - image.generate
  - asset.library
  - checkout
  - redeem

plugins:
  operation: image-generation-v1
  catalog: image-catalog-v1
  settlement: delivered-items-v1

identity_realm: apiduo-primary

products:
  - image-monthly-v2
  - general-points-v1

pricing:
  policy: image-tiered-v2
  catalog_revision: 12

spending:
  policy: native-first-points-fallback-v1

signup:
  policy: image-starter-v1

procurement_ref: new-image-procurement
```

发布流程自动完成：

```text
配置校验
 → 域名和身份绑定
 → 插件能力检查
 → SKU 与计价编译
 → 成本及毛利预检
 → 权益策略模拟
 → 版本发布
 → 路由、前端及后台任务生效
```

达到「零业务代码、零新容器」需要满足以下边界条件。

- 已有对应渲染器、协议、计量器和执行插件。
- 采购凭证、身份和支付配置可以按站点引用。
- DNS、TLS、反代及可信 Origin 已具备自动化接入能力。
- 账本、缓存、队列、任务和幂等键具有明确站点隔离。
- 商品及计价规则可以被现有规则语言表达。
- 新站不要求新的基础设施隔离等级。

若新增全新客户端协议、全新生成工作流或全新计量方法，仍然需要开发插件。合理的验收标准是新增插件无需修改核心余额计算、冻结与退款代码。

---

## 六、最危险的 5 个陷阱

### 1. P0 / 极高：把 TokenPlan 普通化为非空 site_key，导致 Gate 合同发生变化

**触发路径**

```text
历史 TokenPlan 订阅
 → 批量补 site_key
 → 设置 entitlement_version
 → 命中站点积分包判断
 → windowModeForNewSubscription / 积分池合并
 → 原窗口合同被解释为 exempt
```

**证据**

- `GC/apiduo_site_profile.go:127-146`
- `G/apiduo_site_notify.go:756-771`
- `G/apiduo_site_credit_pack.go:24-29,45-53`
- `G/apiduo_site_pool.go:1140-1152`
- `G/apiduo_site_pool_main.go:14-33`

**后果**

历史窗口套餐可能变成纯余额套餐；反向迁移如果把 exempt 转成零窗口，又可能破坏现有 Gate 准入。`G/apiduo_site_pool_admin.go:74-76` 还提示 `amount_total=0` 具有特殊的无限额语义。

**修复**

站点身份和窗口模式分开迁移。TokenPlan 使用显式 legacy ownership selector，Gate 哨兵值留在兼容适配器内。完成完整 Gate 实现及并发恢复验证前，不修改存量订阅的授权归属和窗口合同。

### 2. P0 / 极高：单位换算、定价规格与实际提交规格不一致

**触发路径**

```text
视频套餐按秒定义
 → 成本护栏把数量当成毫秒
 → 低估最坏成本
 → 低毛利套餐通过价格检查
```

第二条实际路径：

```text
请求时长
 → 预扣按输入时长计算
 → 构建上游请求时才规范化为允许时长
 → 交付规格与冻结规格不一致
```

**证据**

- `B/pricing.mjs:182-195,398-416`
- `B/siteConfigStore.mjs:693-695`
- `B/ledgerDb.mjs:332-337,417-449`
- `B/jobEngine.mjs:272-281,896-905,1014-1016`

**后果**

出现千倍成本偏差、预扣不足、短交付仍按原补差积分收费等问题。

**修复**

先生成唯一的 `CanonicalSpec`，定价、冻结、上游提交和结算共同引用。资产单位显式携带 scale。成本护栏和用户定价共享相同的计量定义，并增加秒与毫秒的固定回归样例。

### 3. P0 / 极高：合库时丢失身份、幂等和配置作用域

**触发路径**

```text
多个独立 SQLite
 → 直接导入统一数据库
 → 本地 UID / 订阅 ID / 订单来源 ID 重叠
 → 不含 site_id 的映射或唯一键冲突
 → 权益关联错误、重复记录被误判或配置覆盖
```

**证据**

- `B/migrations/definitions.mjs:45-50,73,95,134,322,395-396,474`
- `B/ledgerMirror.mjs:64-83`
- `B/siteConfigStore.mjs:123-144`
- `B/ledgerDb.mjs:40-55`
- `B/studioServer.mjs:504-523`

**后果**

用户身份错绑、同一站点的配置覆盖其他站、某站发放事件被另一站历史事件误判为重复。

**修复**

保留 `(source_instance, site_id, legacy_type, legacy_id)` 显式映射。全局身份使用 `(issuer, external_subject)`，财务操作使用 `(site_id, account_id, business_namespace, idempotency_key)`。采购引用与后台任务也必须按站点解析。

### 4. P0 / 极高：统一扣池时丢掉渠道限制、价格合同和窗口归属

**触发路径**

```text
同一账户拥有普通积分、API 订阅及加量包
 → 核心只按 unit_code=point 和到期时间选择
 → API 订阅窗口策略未运行，或普通积分被错误限制
```

另一条路径是旧合同续费后费用口径改变。

```text
旧费率订阅
 → 同类新套餐合池
 → 按 TargetID 合并费率
 → 新费率覆盖旧费率
 → 原有余额按另一合同结算
```

**证据**

- `B/ledgerDb.mjs:450-456`
- `B/apiPlanEngine.mjs:469-545`
- `B/ledgerMirror.mjs:16-31`
- `G/apiduo_site_pool.go:601-608,795-804`
- `G/apiduo_site_entitlement.go:27-41`

尤其是 BFF 空 `pool_group` 不天然等于赠送积分。普通付费积分发放时也可使用空组，见 `B/ledgerDb.mjs:157-164,315-321`。API 兜底逻辑却按空组查询并命名为 gift，见 `B/apiPlanEngine.mjs:488-517`。

**后果**

出现错误窗口扣减、错误接力、付费积分被当成赠送权益、历史合同被重新定价。

**修复**

先确定渠道授权和合同资格，再选择同单位可用资产，最后按策略排序分摊。窗口事件必须绑定具体订阅与原始请求。不同定价版本保留独立批次，展示层允许聚合余额。

### 5. P0 / 极高：混淆预扣语义或同时运行两套结算权威

**触发路径**

```text
Go 已将预扣计入 AmountUsed
 → 新账本再次计入 held
 → 余额重复扣减
```

或者：

```text
BFF 已冻结并记录 batch
 → 网关也创建独立 Reservation
 → 上游超时
 → BFF 恢复任务退款
 → 网关迟到回调再次捕获或退款
```

**证据**

- `G/apiduo_site_pool_admin.go:63-80`
- `G/subscription.go:1538-1555,1722-1729`
- `B/ledgerDb.mjs:489-546,566-569,593-602,603-679`
- `B/jobEngine.mjs:737-774`
- `B/apiPlanEngine.mjs:566-607`

**后果**

重复扣费、重复退款、免费交付、窗口永久占用，或者已到期权益重新恢复可用。

**修复**

每个请求只设一个经济结算权威。执行引擎只提交交付事实，核心根据原冻结分配完成 CAS 捕获或释放。超时采用明确的 uncertain 状态与恢复机制。窗口退款沿用原预扣时间，保持 `B/ledgerDb.mjs:593-602` 已有的冲正语义。

---

## 复核验证记录

本次执行的只读命令及关键输出摘录如下。

```text
$ rg -c '"containerDir"' ops/studio-merged/sites.json
11
```

```text
$ rg -n 'SettleCodingPlanReservation|settlement_pending|func creditTopUpQuota|func PreConsumeCodingPlanSubscription|func EffectiveWindowLimits' gateway

gateway/model/apiduo_site_pool_admin.go:67: ... settlement_pending ...
gateway/model/apiduo_site_pool_main.go:25:func EffectiveWindowLimits(...)
```

```text
$ rg -n 'videoQuotas|computePlanEconomicsPure|DEFAULT_USD_CNY' bff/server/siteConfigStore.mjs

19:const DEFAULT_USD_CNY = 7.2
687:function computePlanEconomicsPure(plan) {
693:  const vq = plan.videoQuotas || {}
695:  ... (Number(qty || 0) / 1000) ...
```

```text
$ rg -n 'isApiPortalSite' bff/src/App.tsx

126:  const isApiPortalSite = site.id === 'site_translate' || site.id === 'site_search'
127:  if (isApiPortalSite && ...)
```

输出中省略了无关内容。本次没有写入文件、运行构建、运行测试、访问真实数据库、读取真实环境配置、发起网络请求或执行部署。

**最终建议的决策顺序是先立项 P0，把站点声明、计量规范及已经确认的成本计算缺陷处理掉；随后建设 P1 的统一报价和权益策略，最后在守恒验证通过后实施 P2 账本切换。** 当前最有价值的工程资产是 Go 的站点发布与 Gate 兼容机制，以及 BFF 的多量纲 Grant 和分配结算机制。统一工作应围绕这两部分展开。