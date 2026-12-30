# 模型元数据对接生产级工作台：四项 P0 需求与「一源四投影」统一路线（提案评审 v2）

> 提案日期：2026-12-30（v2 修订版）
> 基线：`origin/main@497e3d27a` 与线上 `https://apiduo.cn`（v0.0.422，2026-12-30 23:50 实测）
> 状态：**仅提案评审，本 PR 不含任何代码、配置或表结构改动**。待维护者确认接口与事实回流方案后再拆实现 PR。
> 消费方：apiduo 自有四端（模型广场、官方 Playground、API 网关/文档、MCP）以及外部生产级创作工作台（Studio）。

---

## 修订记录（v2 相对 v1 的四处关键修订）

1. **修正路由前缀违规**：v1 提议的顶级路径 `GET /api/model-registry` **违反了 `docs/apiduo/CONVENTIONS.md`「新接口只落四个前缀（`/api/agent/*`、`/api/apiduo/*`、`/mcp`、`/v1/apiduo/*`）」的项目纪律**。v2 全部改为 **`GET /api/apiduo/model-catalog`**（仓库已有同前缀公开只读先例 `GET /api/apiduo/coding-plans/public`，见 `router/apiduo_routes.go:315`）。
2. **核心诉求从「聚合壳子」扩展到「填充真实能力内容」**：线上 119 条契约中 **101 条（84.9%）为模板推导**（`source="template"`），仅 18 条为运营显式契约；33 个 `images.generate` 模型里 `size`/`quality` 有 `enum` 的是 **0/33**、`image.max_items` 有值的是 **0/33**。原样聚合这些契约，表单仍然无法提供准确下拉框。因此新增 **P0-4（最核心）：把插件执行能力画像与渠道硬事实接入 `ModelFacts`，让 `ResolveForModel` 真正收紧参数，并把异步图片 `n.max` 收紧为 1**。
3. **修正计费样例描述精度**：原文「`billing_usage_examples` 线上全空」不准确。线上实测为：111 行中 **3 个原生命中插件画像的模型已有 examples**（`doubao-seedance-2-0-260128` 5 条、`doubao-seedream-5-0-pro-260628` 3 条、`doubao-seedream-5-0-flash-260915` 3 条）；**有 `billing_usage_schema` 但 `billing_usage_examples` 为空的共 20 个模型**（主要是 type 8001 高级异步任务模型如 `t2v`、`minimaxH3`、`hailuo-video` 等）。补样例只针对这部分空 examples 的模型。
4. **附上「一源四投影」统一路线（附录 B）**：说明本提案不是「只为某一个外部前端开的一次性接口」，而是 apiduo 自身四端（广场、Playground、API 网关/文档、MCP）消除元数据分叉的公共底座。

---

## 0. 一句话结论与线上体检数据

**`models` 主档 + `apiduo_model_contracts` 契约表 + `ResolveForModel` 的统一底座已经落地，但底座只建了一半：执行插件里真实生效的参数边界没有回流到契约层，`mcp/` 与 `relay/` 也尚未消费契约。**

线上实时体检（2026-12-30 23:50，`https://apiduo.cn` v0.0.422，`/api/pricing` 111 行、`/api/models` 111 行）：

| 指标 | 实测值 | 影响 |
|---|---|---|
| 公开契约总数与操作分布 | 119 条：`chat.completions`×65、`images.generate`×33、`video.ark.create`×17、`responses.create`×1、`gemini.generate`×1、`tools.search`×1、`tools.fetch`×1；`audio.speech`×0、`messages.create`×0 | `audio.speech` 模板 `endpoint_types: []`（空数组）导致 `DeriveTemplates` 按端点匹配在数学上永远推不出 TTS 契约 |
| 契约证据等级 | `contract`（运营显式确认）18 条（15.1%）；`template`（模板推导）101 条（84.9%） | 85% 的参数约束只是全局模板默认值，不是模型真实能力 |
| 图片 `size` / `quality` 枚举 | **0/33** 声明了 `enum`，**0/33** 声明了 `default` | Web 表单只能靠猜测或自由输入尺寸 |
| 图片 `image.max_items` | **0/33** 有值（插件里明明限制了 10 或 14 张） | 前端无法限制垫图张数，用户传超后在上游才报错 |
| 图片 `n.max` | **33/33 都是模板值 `128`**，其中 **17 个为 `async=true`** | 异步图片任务只存单个 `ResultURL`，传 `n>1` 会按 n 预扣只交 1 张（见 P0-4） |
| 生命周期词表 | 111/111 均为 `"sale"`；真实全集为 `pending / new / sale / warn / urgent / auto / retired`（`pkg/apiduo/lifecycle/lifecycle.go:9`） | 前端需明确 `pending` 与 `retired` 隐藏、`warn/urgent` 倒计时提示 |
| `tiered_expr` 计费 | 51/111 个模型为 `tiered_expr`；11 个 `price_missing=true` | 缺 `task_usage_billing` 标志，客户端无法区分两种差 100 万倍的 quota 换算分支 |

---

## P0-1：公开聚合只读接口 `GET /api/apiduo/model-catalog`（合规前缀，一次返回目录 + 契约 + 价格）

### 现状与问题

1. `operation_contracts` 只挂在 `/api/pricing`（`model/pricing.go` 调 `attachModelContracts`），`/api/models` 的 `ModelCatalogEntry` 不含契约。
2. 客户端只能并发拉两次接口再自己 join：
   - 两个接口的进程内缓存各自 1 分钟但独立计时，运营刚改完契约时可能读到不同步快照。
   - `/api/models` 的 `price`（`ModelPriceView`）只覆盖 `QuotaType == 0 && !PriceMissing` 的行（`model/model_lifecycle.go:415`），按次模型和 `tiered_expr` 模型在 `/api/models` 中 `price` 为空。

### 接口定义

- **路径**：**`GET /api/apiduo/model-catalog`**（位于 `CONVENTIONS.md` 允许的 `/api/apiduo/*` 前缀内）。
- **鉴权与缓存头**：
  - 挂载 `middleware.HeaderNavModuleAuth("pricing")`，与 `/api/pricing` 保持完全一致的模块开关与匿名/登录访问语义（参照同前缀匿名只读先例 `GET /api/apiduo/coding-plans/public`，`router/apiduo_routes.go:315`）。
  - **不挂 `middleware.DisableCache()`**，而由接口自身设置 `Cache-Control: private, max-age=0, must-revalidate` 以支持 `ETag` 与 `304`（原因见 P0-2）。
- **过滤口径**：严格复用 `GetPricing`（`controller/pricing.go:46`）的过滤链路：
  `GetUserUsableGroups` → `filterPricingByUsableGroups`（`controller/pricing.go:21`，内部已逐元素值拷贝） → `publicPlazaPricing`（隐藏 `pending/retired`，附 `lifecycle/promo/price`） → 按 `model_name` 关联 `model.GetModelCatalog()`。
- **支持 `?fields=summary` 瘦身（可选）**：列表卡片只返回主档摘要 + 价格 + 轻量操作摘要（`operation/path/async/model_selector/task_usage_billing/verified`），不带完整 `params` 树；详情/调试台再按 `?name=xxx` 拉完整契约。比当前一次性下载 257KB `/api/pricing` 更省带宽。

### 顶层响应形状

```json
{
  "success": true,
  "schema_version": 1,
  "catalog_revision": "a1b2c3d4e5f60718",
  "now": 1798630000,
  "vendors": [{ "id": 1, "name": "OpenAI", "icon": "..." }],
  "group_ratio": { "default": 1 },
  "usable_group": { "default": "Default group" },
  "data": [
    {
      "model_name": "doubao-seedream-5-0-pro-260628",
      "quota_type": 1,
      "model_price": 0.04,
      "operation_contracts": [],
      "kind": "model",
      "vendor_name": "ByteDance",
      "input_modalities": ["text", "image"],
      "output_modalities": ["image"],
      "lifecycle": { "state": "sale" }
    }
  ]
}
```

每行内嵌值拷贝后的 `model.Pricing` 字段，再平级附加目录字段：

| 字段 | 来源 | 说明 |
|---|---|---|
| `Pricing` 全部现有字段 | 裁剪后的 `Pricing` 行（值拷贝） | 原样保留，不破坏字段语义 |
| `kind` | `ModelCatalogEntry.Kind` | `kind="tool"`（水印、超分等工具）可由客户端或公开契约层过滤出普通生成模型池（配合 P0-4 的契约约束） |
| `vendor_name` / `icon` | `ModelCatalogEntry`（`icon` 若为空可从插件 `Meta.Icon` 兜底） | 消除客户端二次查表 |
| `input_modalities` / `output_modalities` / `capabilities` | `ModelCatalogEntry` | 原数组透传 |
| `release_date` / `sunset_date` / `license` / `alias_of` / `context_length` / `max_output_tokens` | `ModelCatalogEntry` | 展示与参数提示 |

> **红线**：`model.GetPricing()` 返回跨用户共享的缓存切片（`model/pricing.go:142`），只能读、值拷贝后写新结构，**严禁原地修改共享缓存元素**。

### 最小落点

| 文件 | 改动 | 上游合并面 |
|---|---|---|
| `model/model_registry.go`（新文件，自有） | `type ModelCatalogPublicEntry struct`（内嵌 `Pricing` + 目录字段）+ 纯函数 `BuildModelCatalogPublicRows(pricing []Pricing, catalog []ModelCatalogEntry)` | 0（全新自有文件） |
| `controller/model_registry.go`（新文件，自有） | `GetModelCatalogPublic(c *gin.Context)`：分组裁剪、`publicPlazaPricing`、合并目录、`catalog_revision`/`ETag`/304、`?fields=summary` | 0（全新自有文件） |
| `router/apiduo_routes.go`（自有） | 新增 `registerApiduoModelCatalogPublic` 并向 `apiduoModules` 末尾追加一项：`g.GET("/apiduo/model-catalog", middleware.HeaderNavModuleAuth("pricing"), controller.GetModelCatalogPublic)` | 0（自有文件，仅末尾追加避免对齐 diff） |

> 注意：不要复用 `router/apiduo_routes.go:264` 的 `registerApiduoModelCatalog`（整组挂了 `middleware.AdminAuth()`），也不要往 `router/api-router.go` 插块。

---

## P0-2：真实内容版本 `catalog_revision` + `ETag`/304 协商缓存（消除盲刷 257KB）

### 现状与问题

- `controller/pricing.go:92` 的 `"pricing_version"` 仍是硬编码常量 `"a42d372ccf0b5dd13ecf71203521f9d2"`，改价格/改契约后不变。
- `middleware.DisableCache()`（`middleware/disable-cache.go:5`）下发 `Cache-Control: no-store`，浏览器在 `no-store` 下即使收到 `ETag` 也不会发 `If-None-Match`。因此**新接口绝不能挂 `DisableCache()`，必须在 handler 中设置 `Cache-Control: private, max-age=0, must-revalidate`**。
- `model/model_catalog.go` 里的 `modelCatalogEpoch` 是进程内本地计数，多实例间不共享，不宜单独当 ETag。

### 最小改法

1. 下发新字段 `catalog_revision`（保留旧 `pricing_version` 不动兼容现有广场前端）。
2. 取值算法：对**当前请求按调用者 `usable_group` 裁剪后的公开响应核心负载**（`data` + `vendors` + `group_ratio`，`data` 已按 `model_name` 稳定排序）做 `json.Marshal` 后计算 SHA-256 前 16 位十六进制。
   - 匿名用户间共享同一 hash；不同身份分组的用户得到各自 hash，防越权比较。
   - 111 行数据计算一次 SHA-256 耗时 < 2ms，简单可靠、跨实例一致。
3. `ETag` 与 `304`（仅在新接口启用，`/api/pricing` 行为完全不动）：
   - 响应头写 `ETag: "catalog-<revision>"` 与 `Cache-Control: private, max-age=0, must-revalidate`；
   - 请求头 `If-None-Match` 包含该值时返回 `304 Not Modified`（空 body）。

### 验收断言

- 修改任意模型价格或契约 delta 后 `catalog_revision` 必变；内容不变连续两次拉取 `catalog_revision` 必相等。
- 携带匹配 `If-None-Match` 返回 304；不同 `usable_group` 用户 ETag 不同。

---

## P0-3：计费契约语义透明化（`task_usage_billing` + `task_price_preview` + 非插件空示例补齐）

### 现状与问题（精确版）

**问题 1：`tiered_expr` 换算分支差 100 万倍，公开 JSON 看不出来。**
- `pkg/billingexpr/settle.go:12` 的 `quotaConversion`：
  - `snap.TaskUsageBilling == true`（异步任务，`relay/relay_task.go:401` 写死 `TaskUsageBilling: true`）：`quota = exprOutput × QuotaPerUnit`（表达式系数单位是**美元**，`0.01` = $0.01/秒）。
  - 非任务路径（`relay/helper/price.go` 的 tiered helper）：`quota = exprOutput / 1_000_000 × QuotaPerUnit`（系数单位是 **$/1M tokens**，`DefaultExprVersion = 1` 见 `pkg/billingexpr/compile.go:19`）。
- 线上 `t2v` 带 `model_ratio: 37.5`（易被误当成 $75/1M tokens），实际表达式是按秒美元计费；只看 JSON 不知道走哪条分支。

**问题 2：部分任务模型的 `billing_usage_examples` 为空（已核准精确口径）。**
- 线上实测 111 行中：3 个原生命中插件画像的模型**已有** `billing_usage_examples`（`doubao-seedance-2-0-260128`、`doubao-seedream-5-0-pro-260628`、`doubao-seedream-5-0-flash-260915`）；**20 个模型**有 `billing_usage_schema` 但 `billing_usage_examples` 为空（如 `t2v`、`minimaxH3`、`hailuo-video`、`seedance25` 等高级异步任务模型）。
- 根因在 `model/pricing.go:501-510` 的 `// APIDUO:task-usage-facts:BEGIN ... END` 块：它只给空 schema 补了 `billing_setting.AdvancedAsyncUsageSchema()`，**没有补 examples**。
- 另有 `u("factor")` 来自渠道 `Billing.Factors`（公开接口不下发），客户端无法预知 `factor` 实际倍率。

### 建议字段（纯增量、向后兼容、不改计费）

**A. 契约级 `task_usage_billing`（推荐主口径，放 `ContractSummary`）**

在 `pkg/modelregistry/summary.go:16` 的 `ContractSummary` 增加 `TaskUsageBilling bool \`json:"task_usage_billing,omitempty"\``：
- 判定规则：该 operation 为异步媒体任务契约（如 `video.ark.create` 或 `async == true` 的任务型契约）时为 `true`；`chat.completions` 等非任务接口为 `false`（缺省 `omitempty`）。
- 放契约级比放模型行级更精确，因为同一模型可能同时有 chat（非任务）和视频（任务）两个契约。

**B. `model/pricing.go` 的 `APIDUO:task-usage-facts` 现有标记块内补派生字段（不新开块）**

| 字段 | 类型 | 计算口径 |
|---|---|---|
| `task_price_preview`（新增可选对象） | `{ "usd": number, "basis_facts": map[string]any, "note": string }` | 当 `BillingMode == tiered_expr` 时，按表达式 `UsedUsageKeys` 构造基准 `basis_facts`（如 `count:1, factor:1, seconds:5`），用 `billingexpr.RunExprWithRequest`（`pkg/billingexpr/run.go:30`）**实跑真实表达式**得基准美元值 `usd`。`note` 固定说明「基准参考价（factor=1），不含渠道 Billing.Factors 动态倍率与分组折扣」。执行失败则省略，不伪造 `0`。 |
| `billing_usage_examples` | 现有 `[]jsplugin.UsageExample` | 仅当**插件未提供 examples** 且 `BillingUsageSchema` 非空时，用上面的 `basis_facts` 填充 `{label: "参考用量（基准）", facts: basis_facts}`。**严禁给 `UsageExample`（`pluginkit/meta.go:453`，仅 `{Label, Facts}`）添加 `cost` 字段**（会被 `validateUsageExamples` 拒绝）。 |

### 为什么符合计费纪律

- 全部是只读派生投影，不新增数据库列、不改变 `quotaConversion`、不碰预扣/结算/退款路径，不触碰 `.agents/rules/billing.md` 的任何安全不变量。
- `task_price_preview.usd` 由网关同源 `billingexpr` 引擎实算，与真实结算同一公式。

---

## P0-4（核心项）：接通 `ModelFacts` 能力事实，让契约从「模板壳子」变成「真实边界」

### 现状与根因（源码逐行核实）

1. **执行插件里写死了精确能力边界，契约层完全没读到**：
   - 例如 `plugins/tasks/doubao/plugin.js` 的 `IMAGE_MODELS`（第 27–110 行）明确定义了每个模型的 `presets`（`["1K","1.5K","2K"]` 等）、`minPixels`/`maxPixels`、`maxReferenceImages`（10 或 14 张），并在提交前真实拦截（如 `plugin.js:579` `if (images.length > profile.maxReferenceImages) throw ...`）；`VIDEO_MODELS` 定义了 `resolutions` 与 `maxDuration`。
   - 但契约构建时喂给 `ResolveForModel` 的 `contractModelFacts`（`model/apiduo_contract_facts.go:5`）**只填了 `Kind / Capabilities / Modalities / ContextLength / MaxOutputTokens` 和 `ParameterSupport` 里一个 Codex 特例**（共 18 行），既不查插件画像也不查渠道异步形态。
   - `ModelFacts`（`pkg/modelregistry/facts.go:13`）已有 `AllowedEnums map[string][]any` 与 `ParameterSupport map[string]Availability` 收紧机制，`model/apiduo_model_contract.go:149-153` 每次构建契约都在调用 `ResolveForModel(tpl, delta, facts)`——**收紧管道早就通到契约里了，只是 `facts` 源头没开水龙头**。
2. **delta 对数组/字符串长度下限收紧受限**：
   - `pkg/modelregistry/merge.go:158-160` 把 `MinItems` / `MinChars` / `Properties` 列为 `Template-only parameter field`（返回 `DELTA_UNKNOWN_FIELD`），因此运营无法通过 delta 收紧 `min_items`（例如工具型参数 `image.min_items=1`）；而 `MaxItems` 允许 delta 写，但线上没有事实来源去自动填它。
3. **异步图片 `n.max` 与交付/扣费不对等（资金红线）**：
   - 线上 33 个 `images.generate` 契约（含 17 个 `async=true`）`n.max` 全部是模板默认 `128`。
   - 但异步图片任务结果落库为单个 `PrivateData.ResultURL`（`service/apiduo_image_task_artifact.go:21` 注释明确写明任务链路结果已被降维成单个 `ResultURL`），轮询成功响应 `data` 只放 1 个 `{url}`（`controller/apiduo_image_async.go`）；而预扣 `image_count` 按请求 `n` 计算（`pkg/billingexpr/run.go:56-71`）。
   - 后果：向异步入口传 `n=4` 会**按 4 张预扣、只交付 1 张**，且任务状态为 `Success` 不触发失败退款。此外上游 Duck 等图片渠道本身对 `n=2` 也可能只回 1 张（`relay/channel/advancedcustom/apiduo_image_response.go:276` 注释实证："Upstreams fold n: duck answers n=2 with one image"）。

### 建议改法（Monotonic Narrowing：只收紧、不放宽）

1. **扩展 `ModelFacts` 支持数组上限收紧（`pkg/modelregistry/facts.go`，自有）**：
   - 新增可选字段 `MaxItems map[string]int`（以及可选 `MaxChars map[string]int`）。
   - 在 `ResolveForModel` / `merge.go` 的 facts 应用逻辑中，将 `facts.MaxItems[name]` 与现有 `p.MaxItems` 取较小值（`min`），绝不放大；同步允许 delta 对 `MinItems`/`MinChars` 在合法范围内做收紧（`max(base, patch)`，且不超 `max_items`/`max_chars`），供工具型模型声明必填输入数量。
2. **在 `model/apiduo_contract_facts.go`（自有文件）合成多路能力事实**：
   - **插件执行画像**：对任务插件模型调用现成的 `plugin.Meta.UsageForModel(model)`（`pluginkit/meta.go:418`）或 `UsageForModels` 读取已有的分辨率/布尔维度约束；对 `UsageSchema` 中尚未包含的执行参数（`maxReferenceImages`、`presets`、`minPixels/maxPixels`、`maxDuration`），在自有文件 `model/apiduo_plugin_capability_facts.go` 建过渡映射，并配 `TestCapabilityFactsMatchPluginEngine` 单测跑插件 JS 边界断言（声明 `maxRefImages: 10` 的模型传 11 张必须被拒、10 张通过），保证 CI 在插件改参数时报警。
   - **渠道与网关硬事实**：
     - **当契约 `async == true` 且 `operation == "images.generate"` 时，强制收紧 `params.n.max = 1`**（同步契约保持原上限或由渠道画像收紧）——这一步在契约构建/摘要阶段执行，**立即消除异步图片按 n 扣费只交 1 张的公开误导**。网关侧建议在异步图片提交入口对 `n > 1` 直接 400 拒绝且发生在预扣之前（详见 §2 问题 4）。
     - `type 8001` 高级异步渠道模型只暴露异步契约，不在同步路径承诺能力。
     - `kind == "tool"` 的模型（如 `super-resolution`、去水印）默认不派生通用 `images.generate` 模板契约，或必须有显式契约 override（避免 7 个工具混入普通生图池）。
3. **异构多渠道能力不一致时的「保守交集」原则**：
   - 同一北向模型挂多个渠道且能力不同时，公开契约的 `enum` 取**调用者可用分组下所有候选渠道能力的交集**（避免选到某个枚举值后随机路由到不支持它的渠道报 400），并在 `ContractSummary` 附加 `diagnostics` 提示 `channel_variance`。
4. **`audio.speech` 模板根因顺手修复**（模板小改，可单独小 PR）：
   - `pkg/modelregistry/templates/audio.speech@1.json` 中 `"endpoint_types": []` 改为对应的音频端点类型（实施时核对 `constant/` 中音频端点常量），让 TTS 契约可被正常推导（仍遵循原生路由 `evidence` 分发约束，不做无证据乱推）。

### 最小落点

| 文件 | 改动 | 上游合并面 |
|---|---|---|
| `pkg/modelregistry/facts.go` / `merge.go` / `summary.go`（自有） | `ModelFacts` 补 `MaxItems`；facts 收紧 `MaxItems`；异步 `images.generate` 的 `n.max` 收紧为 `1`；delta 允许合法收紧 `min_items` | 0（自有文件） |
| `model/apiduo_contract_facts.go`（自有） | `contractModelFacts` 接入插件画像、`image`/`n` 边界与网关硬事实 | 0（自有文件） |
| `model/apiduo_plugin_capability_facts.go`（新建自有过渡文件） | 补充 `UsageSchema` 未覆盖的执行约束映射 + 头部注明「P3 推上游插件 `paramConstraints` 后删除」+ 配套插件边界一致性测试 | 0（全新自有文件） |
| `pkg/modelregistry/templates/audio.speech@1.json`（自有） | 补正确 `endpoint_types`（单独小 PR 亦可） | 0（自有模板） |

---

## 1. 整体验收与兼容承诺

1. **向后兼容**：`/api/pricing` 与 `/api/models` 的现有字段、状态码、`DisableCache` 行为完全不变；新接口路径为 `/api/apiduo/model-catalog`，不冲突任何存量或 Admin 路由。契约 `enum` / `max_items` 收紧对客户端是安全行为（选项更准确），`n.max=1` 仅修正原本就被错误承诺的张数。
2. **无表结构变更（零数据库迁移）**：四项 P0 全部为现有表数据与内存配置的派生投影，不涉及 SQLite / MySQL / PostgreSQL 迁移，不新增列，不回写运营 `billing_setting` 配置。
3. **无敏感信息泄露**：响应与广场公开视图同源（经 `filterPricingByUsableGroups` + `publicPlazaPricing`），不暴露渠道 ID、`base_url`、上游密钥或 `Billing.Factors` 内部倍率表。

---

## 2. 需要维护者拍板的 4 个问题

1. **新接口路径与形态**：确认采用 **`GET /api/apiduo/model-catalog`**（符合 `CONVENTIONS.md` 前缀纪律）并支持 `?fields=summary` / `?name=`？
   - 备选：若维护者认为公开广场级聚合更适合放在 `/api/pricing?view=model-catalog`（走 `HeaderNavModuleAuth("pricing")` 并单独开协商缓存），也可接受；推荐前者，接口职责更干净。
2. **304 协商缓存范围**：建议先只在 `/api/apiduo/model-catalog` 开 `ETag` + `private, max-age=0, must-revalidate`，`/api/pricing` 保持现状不动。是否同意？
3. **`task_usage_billing` 位置**：建议放契约级 `ContractSummary.task_usage_billing`（能区分同一模型的 chat 与视频契约），`task_price_preview` 放行级 `Pricing` 作为该模型任务计费的基准价预览。是否同意？
4. **异步图片 `n > 1` 的处理口径**：
   - 契约层收紧 `n.max = 1` 没有争议；网关提交入口对 `n > 1` 是「直接 `400` 拒绝（最干净、提示明确）」还是「自动拆成 N 个独立任务」？
   - 建议**直接 400 拒绝**（保持 1 请求 = 1 任务 = 1 产物，避免拆单改变 task 归属与退款粒度）。

---

## 附录 A：契约 ↔ Web 调试界面 / 工作台的结构体与枚举映射规范

> 目的：保证 apiduo 下发的 `operation_contracts` 在任何 Web 界面（自家 Playground、广场调试页、外部 Studio 工作台）中渲染出的控件、枚举值类型、必填校验和最终提交 JSON **完全一致**。

### A.1 消费端硬约束（客户端可按此实现）

1. **线协议只认 `EffectiveParam` 的实际导出字段**：
   - `type / item_type / enum / min / max / min_chars / max_chars / min_items / max_items / properties / default / required / note / source`。
   - **严禁依赖 `params[key].example`**：`pkg/modelregistry/merge.go:28` 的 `example` 是小写未导出字段，序列化时被丢弃，线上恒为 `undefined`（见 A.2 第 1 条修正建议）。
2. **枚举值类型保真**：`enum: [1, 2]` 提交给上游的必须是 JSON number，绝不能因为 HTML `<select>` 返回字符串就变成 `"2"`；客户端用「带类型前缀 DOM key（如 `n:1` / `s:1`）→ 原始 JSON 值」映射还原，并用严格相等做枚举域校验。
3. **可选参数「未启用」与「显式 `false` / `0`」分离（`{ enabled, value }`）**：
   - 沿用 apiduo 自家 playground `parameterEnabled` 的设计（`web/src/features/playground/lib/streaming/payload-builder.ts`）并推广到全部类型：可选参数默认 `enabled=false`（不发字段，交给上游默认值）；开启后即使值为 `false` 或 `0` 也原样发送。
   - 初始化只取 `spec.default`；非必填参数无 `default` 时**不得**擅自取 `enum[0]` 预填。
4. **参数三态分组**：严格区分 `required`（`required[]` ∪ `spec.required`）、`conditional`（列在 `conditional[]` 中的参数，归「条件支持」折叠区）、`optional`。conditional 参数不自动判必填。
5. **`object` 与 `array<object>` 不得静默丢弃**：有 `properties` 的递归展开或 JSON 编辑；无 `properties` 或 `item_type==='object'` 的（如 `messages`、`contents`）走带语法校验的 JSON 编辑器。
6. **白名单与清洗**：只发送契约 `params` 声明的键；`model_selector` 三态处理（`none` 绝不带 `model`，`path` 写入路径段）；所有出口强制删除 `callback_url`（网关 Ark Guard 会直接 400）。
7. **请求字段必须真能穿透 `ImageRequest.MarshalJSON`**：
   - `relaykit/dto/openai_image.go` 的 `MarshalJSON` 注释掉了 `Extra` 合并（`// 不能合并ExtraFields`）。因此**契约图片尺寸必须落在顶层 `size` 像素字符串（`WxH`）字段上**，而不是放未建模的顶层 `aspect_ratio`（除非渠道 adaptor 显式读 `Extra`）。画幅比例（`16:9` 等）是前端 UI 概念，提交前应结合档位折算为像素 `WxH` 写入 `size`。

### A.2 建议 apiduo 顺手修复的 2 个契约序列化细节（非阻塞，可单独小 PR）

1. **建议给 `EffectiveParam` 增加导出的 `Example` 字段（`pkg/modelregistry/merge.go`）**：
   - 模板 JSON 和 delta 里的 `ParamSpec.Example`（`pkg/modelregistry/spec.go`）合并时存进了小写私有 `EffectiveParam.example`，序列化被丢弃，Web 表单无法用它做输入框 `placeholder`。
   - 建议加 `Example any \`json:"example,omitempty"\`` 并在构造 `EffectiveParam` 时赋值（delta 覆盖时同步更新），纯增量可选字段。
2. **文档明确 `ContractSummary.example` 中字符串占位符 `"..."` 不可提交**：
   - `pkg/modelregistry/example.go` 对无 example/default/enum 的字符串用 `"..."` 占位生成顶层 `example`。建议在 `docs/apiduo/model-contracts.md` 写明：「`example` 仅作请求体结构示例，`"..."` 为占位符，客户端不得直接作为默认提示词提交。」

---

## 附录 B：「一源四投影」—— 为什么这不只是一个外部工作台的诉求，而是 apiduo 自身的统一底座

### B.1 核心思想

**四个场景共用一套元数据，指的不是共用同一个 HTTP 响应或同一张表，而是共用同一个解析函数的结果。**

```
Spec = ResolveForModel(template, delta, facts) + viewer(分组/权限) 裁剪

Spec ──▶ ToCatalogDoc       （模型广场：卡片、详情参数表、来源徽标）
     ──▶ ToFormSpec         （应用端：Playground / Studio 表单控件、组包编译器）
     ──▶ ToAPIValidator/Doc （API 端：请求示例、预扣前参数校验）
     ──▶ ToMCPCard          （MCP：models.list 的 parameters、tools 的 inputSchema）
```

目前 apiduo 内部存在明显的元数据分叉（源码已核实）：

| 端 | 当前参数/路由来源 | 问题 |
|---|---|---|
| 模型广场详情 | `operation_contracts`（已消费契约，最规范） | 但 `model-details-api.tsx` 仍残留旧名字正则 `buildSupportedParameters` 与死代码 |
| 官方 Playground（`/pg`） | `v2/capabilities.ts` 名字正则表（注释自述无 per-model schema）；写死 `IMAGE_SIZES`、`VIDEO_DURATIONS`；请求写死 `/pg/images/generations`（同步） | **线上 33 个生图模型中 17 个 `async=true`（走 `/async/v1/images/generations`），Playground 选到它们会因同步路径过滤报「无可用渠道」** |
| API 网关（`relay/`、`relaykit/`） | DTO binding + 渠道 adaptor + 插件校验（`modelregistry` 在 `relay/` 零引用） | 契约声明的 `required`/`enum`/`max_chars` 网关入口完全不拦 |
| MCP（`mcp/`） | 独立 `mcp_model_profiles` 表与 `mcp.ParamSpec`（`mcp/` 零引用 `modelregistry`；`MCPParameters()` 只在 Admin 预览接口用） | ① 自写校验有漏洞：`checkExtra` 非数值传 `min/max` 直接放行、`checkEnum` 用 `fmt.Sprint` 混淆数字 `1` 与字符串 `"1"`；② `catalog_version` 只哈希 `mcp_model_profiles` 的 ID/Version，**改了契约不改该表则 `catalog_version` 不变**，缓存客户端永远拿不到新契约 |

### B.2 随四项 P0 之后的 P1–P3 统一路线（供维护者规划参考，不要求在本提案一次做完）

1. **P1：MCP 元数据同源（MCP 复用契约投影）**
   - `models.list` 的 `parameters` 改由 `modelregistry.MCPParameters(effective)` 投影生成，`mcp_model_profiles` 只保留治理字段（`enabled/priority/summary` 等）；存量手填画像通过「迁移预览 + 人工确认」工具导入 delta（冲突标黄，绝不自动覆盖生效）。
   - MCP 工具入参校验改用统一的 `ValidateParams`（与契约同一套类型严格比较、`min/max` 类型不符即报错），执行路径保留 HTTP 回环 `/v1/*`（`CONVENTIONS.md` 计费纪律硬要求）。
   - `catalog_version` 纳入契约有效内容哈希（与 `catalog_revision` 同源），彻底解决改契约不改版本号的问题。
2. **P2：Playground 与 API 网关灰度接入契约**
   - **Playground 契约路由支持异步**：新增自有 `/pg` 下的契约路由组（如 `/pg/contract/images/submit` + `/pg/contract/images/:id`），复用现有 `ApiduoImageAsyncTaskFetch` 与 `UserAuth`，按契约 `async` / `async_operation` 选择同步或异步提交与轮询，根治「选 17 个异步生图模型必败」的线上故障。
   - Playground 参数面板用契约 `params` 渲染替代 `v2/capabilities.ts` 名字正则表，清理 `model-details-api.tsx` 死代码。
   - **API 网关契约校验灰度**：新建 `pkg/modelregistry/validate.go` 统一校验器，配置 `off → warn → enforce` 三档开关（默认 `off`）。`enforce` **只对 `source == "contract"`（运营显式保存确认的契约）开启**，模板推导契约永不硬拦截（防模型映射误杀）；校验拦截必须发生在**额度预扣之前**，保证 400 拒绝零扣费。
3. **P3：推上游收敛执行画像源头**
   - 推动上游插件体系在标准 `Meta` 中暴露机器可读 `paramConstraints`（`presets`、`maxReferenceImages`、`minPixels/maxPixels`、`maxDuration` 等），落地后删除 `model/apiduo_plugin_capability_facts.go` 中的过渡补充表，使插件执行边界与元数据 100% 同源、零誊抄。

### B.3 外部工作台的过渡与终态

- 在 apiduo 本路线落地前，外部工作台可使用「`/api/pricing` + `/api/models` 契约骨架」并在用户填写推理 Key 时可选调用 MCP `models.list` 作为**显式标注来源（`source: "mcp_profile"`）的补充层**，不静默混入契约。
- 待 `/api/apiduo/model-catalog` 上线后，外部工作台**删除所有跨接口拼接与 MCP 补元数据的过渡代码**，只消费 `/api/apiduo/model-catalog`（因为它与 MCP 本就同源，前端不再充当元数据调和者）。

---

## 附录 C：上游 `paramConstraints` 原生扩展提案（P3：逐步替代过渡补充表）

### C.1 动机

P0/P1 已在本仓落地执行能力画像回流（见 PR #2 `feat/unified-model-metadata`）。其中：

- **视频 `resolution.enum`、`enum_labels` 与模型图标**：已直接运行期调用插件 `Meta.UsageForModel(declared)` 与 `Meta.Icon` 读取，无静态誊抄。
- **插件 `UsageSchema` 未覆盖的执行边界**（`maxRefImages`、`size.presets`、`minPixels`/`maxPixels`、`maxDuration`）：目前由 `model/apiduo_plugin_capability_facts.go` 的过渡补充表提供，并配 `TestPluginCapabilityFactsMatchPluginEngine` 在 CI 中直接运行插件 JS 真实校验函数校验一致。

为让过渡补充表彻底退役（避免双份事实维护），向 QuantumNous/new-api 上游提出如下纯增量、向后兼容的 schema 扩展。

### C.2 建议契约（向后兼容、全部 `omitempty`）

在 `pluginkit` 的 `UsageFieldSchema`（或模型级 `Meta` 可选方法 `ModelParamConstraints(model string) map[string]ParamConstraint`）中增加可选约束描述：

```go
// ParamConstraint expresses executable input limits of a model for one parameter.
// All fields optional; absent fields mean "unconstrained / unknown" (never default to 0).
type ParamConstraint struct {
    Supported   *bool               `json:"supported,omitempty"`
    MaxItems    *int                `json:"max_items,omitempty"`
    MinItems    *int                `json:"min_items,omitempty"`
    Min         *float64            `json:"min,omitempty"`
    Max         *float64            `json:"max,omitempty"`
    Enum        []string            `json:"enum,omitempty"`
    Presets     []string            `json:"presets,omitempty"`      // e.g. size tiers ["1K","1.5K","2K"]
    ValueFormat string              `json:"value_format,omitempty"` // "pixels" | "tier" | "pixels_or_tier"
    MinPixels   *int64              `json:"min_pixels,omitempty"`
    MaxPixels   *int64              `json:"max_pixels,omitempty"`
    Pattern     string              `json:"pattern,omitempty"`
    EnumOpen    bool                `json:"enum_open,omitempty"`    // values outside enum allowed if pattern/pixel bounds match
}
```

例如 doubao 插件在声明图片模型能力时返回：

```json
{
  "image": {"supported": true, "max_items": 10},
  "size": {
    "presets": ["1K", "1.5K", "2K"],
    "value_format": "pixels_or_tier",
    "min_pixels": 3686400,
    "max_pixels": 8294400,
    "pattern": "^[1-9]\\d{2,4}x[1-9]\\d{2,4}$",
    "enum_open": true
  },
  "duration": {"min": 4, "max": 15}
}
```

### C.3 兼容与退役规则

1. 上游未声明 `paramConstraints` 时，宿主网关行为与现状完全一致（字段零值，`omitempty` 不序列化）。
2. apiduo 消费侧优先级：`paramConstraints`（上游原生声明）> 过渡补充表（仅补缺失字段）> 通用模板。两者存在时取更严值，不放宽任何一侧。
3. 过渡补充表的退役判据：上游 PR 合入并完成一次 apiduo 上游同步后，若全部相关模型在 `paramConstraints` 中声明了对应约束且 `TestPluginCapabilityFactsMatchPluginEngine` 验证通过，即删除 `model/apiduo_plugin_capability_facts.go` 中的静态数值表，仅保留动态聚合逻辑。
