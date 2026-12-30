# 模型元数据对接 Studio 的三项 P0 需求（提案评审）

> 提案日期：2026-12-30
> 基线：`origin/main@b45806f3f`（apiduo v0.0.421）与线上 `https://apiduo.cn`（2026-12-30 实测）
> 状态：**仅提案，不改代码、不改表、不改任何计费逻辑**。待维护者确认接口形状后再提实现 PR。
> 消费方：Studio 工作台（多源接入层 `src/core/registry/`）。目的：客户端只凭公开只读接口就能正确路由、正确失效缓存、正确估算上游成本。

---

## 0. 为什么需要这三项（一句话）

外部创作工作台现在必须**并行拉两次** `/api/pricing` 和 `/api/models` 再按 `model_name` 拼、**无法判断目录何时变化**（`pricing_version` 是写死的常量）、**看不懂阶梯计费的价格单位**（`tiered_expr` 在任务结算与非任务结算下换算相差 100 万倍，而客户端只看 JSON 不知道当前模型走哪条结算路径）。

三项 P0 全部只读、向后兼容、不动现有字段语义，合计预估 **约 180–250 行 Go（含测试）**。

---

## P0-1：公开聚合只读接口 `GET /api/model-registry`（一次返回目录 + 契约 + 价格）

### 现状与问题

1. `operation_contracts` 只挂在 `/api/pricing` 上（`model/pricing.go:597` 调 `attachModelContracts`），`/api/models` 的 `ModelCatalogEntry`（`model/model_catalog.go:24`）**不含契约**。
2. 客户端只能并发拉两个接口再自己 join，存在两个问题：
   - `/api/pricing` 服务端快照 TTL 为 1 分钟（`model/pricing.go:99` `fresh()`），而 `/api/models` 目录缓存 TTL 也是 1 分钟但**独立计时**（`model/model_catalog.go:89` `modelCatalogCacheTTL`）。运营刚改完契约时，两个请求可能拿到**不同步的快照**。
   - `/api/models` 的 `price`（`ModelPriceView`）只覆盖 `QuotaType == 0 && !PriceMissing` 的行（`model/model_lifecycle.go:415`），按次模型（`quota_type=1`）和 `tiered_expr` 模型在 `/api/models` 里 `price` 为空，客户端必须回 `/api/pricing` 找计费字段。

### 接口定义（新增，不破坏 `/api/pricing` 与 `/api/models`）

- **路径**：`GET /api/model-registry`（或接受维护者指定路径，下文统一用此名）
- **鉴权与缓存**：与 `/api/pricing` 完全一致 —— `middleware.DisableCache()` + `middleware.HeaderNavModuleAuth("pricing")`（默认匿名可读；站点若开启 pricing 需登录则走同样的 401/403 语义）。
- **过滤口径**：严格复用 `GetPricing` 的过滤链路 —— `GetUserUsableGroups` → `filterPricingByUsableGroups` → `publicPlazaPricing`（隐藏 `pending/retired`、附 `lifecycle/promo/price`），按 `model_name` 关联 `model.GetModelCatalog()` 的目录字段。
- **顶层响应**：

```json
{
  "success": true,
  "schema_version": 1,
  "catalog_revision": "ep-1842",
  "now": 1798630000,
  "vendors": [{ "id": 1, "name": "OpenAI", "icon": "..." }],
  "group_ratio": { "default": 1 },
  "usable_group": { "default": "Default group" },
  "data": [ /* ModelRegistryEntry[]，见下 */ ]
}
```

- **每行 `ModelRegistryEntry`**：直接内嵌 `model.Pricing`（值拷贝，不修改共享缓存），再平级附加目录字段与契约版本字段：

| 字段 | 来源 | 说明 |
|---|---|---|
| `model_name` 及 `Pricing` 全部现有字段 | `filterPricingByUsableGroups` + `publicPlazaPricing` 后的行 | `description/tags/operation_contracts/quota_type/model_price/model_ratio/completion_ratio/billing_mode/billing_expr/price_missing/price/lifecycle/...` 原样保留 |
| `kind` | `ModelCatalogEntry.Kind`（空时省略，语义同现有「缺省为 model」） | 客户端用来把 `kind="tool"`（水印、超分）排除在普通生成池外 |
| `vendor_name` | `ModelCatalogEntry.VendorName` | 避免客户端再用 `vendor_id` 二次查表 |
| `icon`（若 pricing 为空） | `ModelCatalogEntry.Icon` 补齐 | pricing 已有 `Icon` 字段，非空优先 |
| `input_modalities` / `output_modalities` | `ModelCatalogEntry` | 原数组透传 |
| `capabilities` | `ModelCatalogEntry` | LLM 能力枚举原数组透传 |
| `release_date` / `sunset_date` / `license` / `alias_of` | `ModelCatalogEntry`（`alias_of` 以 pricing 为准兜底） | 生命周期与别名展示 |
| `context_length` / `max_output_tokens` | `ModelCatalogEntry` | 文本工具参数提示 |

> **重要实现红线**：`model.GetPricing()` 返回的是**跨用户共享的缓存切片**（`model/pricing.go:142`）。构造 `ModelRegistryEntry` 时必须逐元素**值拷贝**到新 slice（参照现有 `filterPricingByUsableGroups` 的写法，它天然完成了拷贝），再填 `Kind/InputModalities/...`，**禁止**把目录字段写回共享缓存行。

### 最小落点（预估 70–95 行 + 测试 60 行）

| 文件 | 改动 | 上游合并面 |
|---|---|---|
| `model/model_registry.go`（新文件，自有） | `type ModelRegistryEntry struct`（内嵌 `Pricing` + 目录字段）；`func BuildModelRegistryRows(pricing []Pricing, catalog []ModelCatalogEntry) []ModelRegistryEntry`（纯函数，按 `model_name` 关联，不改输入） | 0（全新自有文件） |
| `controller/model_registry.go`（新文件，自有） | `func GetModelRegistry(c *gin.Context)`：复制 `GetPricing` 的用户分组裁剪 + `publicPlazaPricing`，合并 `model.GetModelCatalog()`，附 `catalog_revision`（见 P0-2） | 0（全新自有文件） |
| `router/apiduo_routes.go`（自有） | 新增 `registerApiduoModelRegistryPublic` 函数并往 `apiduoModules` 加一行 `{"model-registry-public", registerApiduoModelRegistryPublic}`：`g.GET("/model-registry", middleware.DisableCache(), middleware.HeaderNavModuleAuth("pricing"), controller.GetModelRegistry)` | 0（自有文件） |

> 注意：不要复用 `router/apiduo_routes.go` 里现有的 `registerApiduoModelCatalog`（`router/apiduo_routes.go:264`），因为那一组挂了 `middleware.AdminAuth()`；也不要往 `router/api-router.go` 加标记块。

---

## P0-2：真实内容版本 `catalog_revision` + 可选 `304` 协商缓存

### 现状与问题

- `controller/pricing.go:92` 写死 `"pricing_version": "a42d372ccf0b5dd13ecf71203521f9d2"`，改模型价格、改契约、改分组后它都不变。
- 所有公开目录接口都挂了 `middleware.DisableCache()`（`middleware/disable-cache.go:5` 强制下发 `Cache-Control: no-store, no-cache...`），因此即使发 `ETag` 浏览器也不会做协商缓存。外部工作台目前只能固定 5 分钟盲刷 250KB 的 `/api/pricing`。
- 仓库里已经有现成的单调递增失效计数器：`model/model_catalog.go:170` `invalidateModelCatalogCache()` 每次被 `InvalidatePricingCache` / `RefreshPricing` 调用都会执行 `modelCatalogEpoch++`（渠道、分组、价格、元数据、vendor 写入都会走到这里），但它是私有的且**进程内本地计数**（多实例部署时各实例各自递增）。

### 最小改法

1. **新增公开版本字段 `catalog_revision`（字符串）**，保留旧 `pricing_version` 不动以兼容老前端。
2. 取值算法（跨实例一致，不依赖单实例内存计数器）：对**当前请求裁剪后的公开负载**的稳定摘要取短 hash（SHA-256 前 16 位）：
   - `pricing`（已按调用者 `usableGroup` 过滤后的切片，按 `model_name` 排序）+ `vendors` + `group_ratio`（已按 `usableGroup` 裁剪）。
   - 因为内容里已经包含了 `operation_contracts`、`model_price`、`billing_expr`、`enable_groups`、`lifecycle/promo`，任何模型/契约/价格/可见性变化都会改变 hash；匿名用户之间共享同一个 hash，**不同身份组的用户拿到各自对应的 hash**（防越权比较）。
   - 性能：hash 放在「已过滤后的响应 DTO」上计算即可；若担心每请求序列化开销，可在 `pricingSnapshot` 上缓存「全局未过滤条目摘要」再拼调用者 `usableGroup` 名的 hash，但首版建议直接对裁剪后 DTO 算一次 `json.Marshal` 的 SHA-256（111 行约 250KB，耗时 < 2ms），简单且绝无脏 hash 风险。
3. **可选 304 支持（建议做，单独加中间件）**：
   - 仅在新接口 `GET /api/model-registry`（或加在 `/api/pricing` 的新 query `?with_version=1` 下）支持，**不改动 `/api/pricing` 现有的 `DisableCache()` 行为**，避免影响现有广场缓存假设。
   - 新中间件顺序放在 handler 之前（或 handler 内部开头判断）：计算 `etag = "\"catalog-" + revision + "\""`，写入 `ETag` 头，并把 `Cache-Control` 设为 `private, max-age=0, must-revalidate`（覆盖 `DisableCache` 的 `no-store`，允许浏览器存储但每次必须回源验证）。
   - 若请求头 `If-None-Match` 包含该 `ETag`，返回 `c.Status(http.StatusNotModified)`（304，无 body）。

### 验收断言

- 修改任意模型的 `model_ratio` 或契约 delta 并保存后，下一次拉取的 `catalog_revision` **必须改变**；未修改时连续两次拉取 `catalog_revision` **必须相等**。
- 携带匹配的 `If-None-Match` 请求（若启用 304）返回 304；不同 `usable_group` 的登录用户不会共用同一个 ETag。

---

## P0-3：`operation_contracts` / 计费行补「任务结算模式 + 参考用量示例」，消除 `tiered_expr` 换算歧义

### 现状与问题（已对照源码与线上实测）

**问题 1：`tiered_expr` 的换算公式取决于运行时路径，但公开 JSON 看不出来。**

- `pkg/billingexpr/settle.go:12-20` 的 `quotaConversion` 有两条分支，结果相差 **1,000,000 倍**：
  - `snap.TaskUsageBilling == true`（异步任务路径，`relay/relay_task.go:401` 写死 `TaskUsageBilling: true`）：`quota = exprOutput × QuotaPerUnit`（表达式系数单位是 **美元**，`0.01` = $0.01/秒）。
  - 非任务路径（`relay/helper/price.go:464` `modelPriceHelperTiered`）：`quota = rawCost / 1_000_000 × QuotaPerUnit`（系数单位是 **$/1M tokens**）。
- 但客户端从 `/api/pricing` 只能看到 `model_ratio=37.5` 和 `billing_mode="tiered_expr"`，看不到 `TaskUsageBilling` 的值。比如线上 `t2v`（`model_ratio: 37.5` 看起来像 $75/1M tokens 的聊天模型）实际表达式是 `tier("base", u("seconds") * u("factor") * 0.01)`，走异步任务按 $0.01/秒收费。客户端如果套 v1 token 公式去估，成本会算错 6 个数量级，直接造成 SKU 定价穿仓或虚高。

**问题 2：非插件任务（type 8001 等）的 `billing_usage_examples` 全空。**

- `model/pricing.go:497` 只在找到任务 `plugin` 时从 `plugin.Meta.UsageForModel` 填 `BillingUsageExamples`。
- `model/pricing.go:506-509` 的 `APIDUO:task-usage-facts` 块只给 `BillingUsageSchema` 补了 `AdvancedAsyncUsageSchema()`，**没有补 `BillingUsageExamples`**。线上实测（`t2v`、`minimaxH3` 等）`billing_usage_schema` 有值，`billing_usage_examples` 全部缺失。
- 另外 `u("factor")` 来自渠道 `Billing.Factors`（见 `relaykit/dto/advanced_async_billing_factors.go`），公开接口不下发 factor 映射，客户端无法预知 `factor` 的实际值（可能是 1、2、3）。

### 建议补的字段（纯增量、向后兼容）

**A. 在 `ContractSummary`（`pkg/modelregistry/summary.go:16`）加两个只读提示字段（可选 `omitempty`）：**

| 字段 | 类型 | 含义 |
|---|---|---|
| `task_usage_billing` | `bool,omitempty` | 该 operation 提交后若触发 `tiered_expr` 结算，是否走 `TaskUsageBilling` 路径（对 `video.ark.create` 及异步媒体任务为 `true`）。若维护者认为放 `Pricing` 行更合适（见 B），可只放一处 |

**B. 在 `Pricing`（`model/pricing.go:35`）的 `APIDUO:task-usage-facts` 块内补三行派生字段（不写库、不改计费逻辑）：**

| 字段 | 类型 | 计算口径 |
|---|---|---|
| `task_usage_billing` | `bool,omitempty` | `pricing.BillingMode == tiered_expr` 且该模型在该契约操作下走 `relay_task.go` 任务计费路径时为 `true`（若同时采纳契约级 A，两者保持一致或仅保留契约级）。 |
| `billing_usage_examples` | 现有 `[]jsplugin.UsageExample`（结构 `{label: string, facts: map[string]any}`，见 `pluginkit/meta.go:453`） | 当插件未提供 examples 且 `BillingUsageSchema` 非空时，按表达式实际使用的 `UsedUsageKeys` 补齐基准向量（`count:1, factor:1, seconds:5, tokens:1000000` 等）填入 `facts`。**严禁往 `UsageExample` 加 `cost` 字段**（结构只有 `label` 和 `facts`）。 |
| `task_price_preview`（新增可选对象） | `{ "usd": number, "basis_facts": map[string]any, "note": string }` | 用 `billingexpr.RunExprWithRequest` 把 `basis_facts` 代入真实表达式**实跑**得到的美元输出值。客户端不必自带表达式解析器就能算出基准美元价（如 `{usd: 0.05, basis_facts: {seconds:5, factor:1}}` 表示 5 秒基准 $0.05）。 |

> `task_price_preview.note` 固定写明「基准参考价，不含渠道 Billing.Factors 动态倍率与分组折扣」；若表达式执行失败（如依赖非常规 facts）则省略该字段，不伪造 `0`。

**C. `factor` 的不确定性在契约 `params` 或告警中可识别**（若已有 `conditional` 机制可表达则复用，不新增字段）：明确文档约定「公开接口不含渠道 `Billing.Factors` 的具体倍率；含 `u("factor")` 的表达式示例只代表 `factor=1` 的基准价，非实际上限」。

### 为什么这样改符合 apiduo 计费纪律

- 全部字段都是**派生只读投影**，不新增数据库列、不改变 `quotaConversion`、不碰预扣/结算/退款路径，不触碰 `.agents/rules/billing.md` 中的任何安全不变量。
- `task_price_preview.usd` 由 `billingexpr.RunExprWithRequest` 直接跑真实表达式得出，与网关结算使用同一引擎，不会出现「文档价格与实扣价格两套口径」；也不往 `UsageExample` 塞非法字段，避开 `validateUsageExamples` 校验。
- 客户端判断规则收敛为一条：`task_usage_billing === true` 时按 `exprOutput × QuotaPerUnit` 估算美元成本，否则按 v1 `/1e6` 规则；含 `factor` 时按参考下限展示并提示存在动态倍率。

### 最小落点预估

| 文件 | 改动 | 上游合并面 |
|---|---|---|
| `pkg/modelregistry/summary.go`（自有模板系统） | `ContractSummary` 加 `TaskUsageBilling bool \`json:"task_usage_billing,omitempty"\``（若采纳 A） | 0 |
| `model/pricing.go` 现有 `// APIDUO:task-usage-facts:BEGIN ... END` 块内 | 补 `task_usage_billing`、`task_price_preview` 赋值与空 examples 时的参考 facts 生成（放在标记块内部，**不新增块**） | 0（在现有自有块内消化） |
| `docs/apiduo/model-contracts.md` + `pkg/billingexpr/expr.md` | 补一段「`task_usage_billing` 与示例 `cost` 单位口径」说明 | 0（自有文档） |

---

## 1. 整体验收与兼容承诺

1. **向后兼容**：`/api/pricing` 与 `/api/models` 的现有字段、状态码、`DisableCache` 行为全部不变；新增端点失败时 Studio 自动回退到现有的「两接口并发拉取」模式。
2. **无表结构变更**：三项均不涉及 SQLite / MySQL / PostgreSQL 迁移，无三库迁移风险。
3. **无敏感信息泄露**：响应字段与现有公开广场完全同源（经过 `filterPricingByUsableGroups` 与 `publicPlazaPricing` 过滤），不暴露渠道 ID、渠道 base_url、上游密钥或 `Billing.Factors` 内部配置。

---

## 2. 需要维护者拍板的 3 个小问题

1. **聚合接口路径与命名**：用 `GET /api/model-registry` 还是沿用之前设计稿里的 `GET /api/models?view=registry`？
   - 建议 `GET /api/model-registry`：现有 `/models` 前缀下的子路径（如 `/models/backfill`、`/models/upsert`）在 `router/apiduo_routes.go` 里挂了 `AdminAuth()`，另开顶级路径 `/model-registry` 中间件链最干净，不会和管理端 `/models/:id` 路由冲突。
2. **304 协商缓存**：是只在新接口开 `ETag` + `private, max-age=0, must-revalidate`，还是 `/api/pricing` 也一起支持？
   - 建议先只在新接口开，不动 `/api/pricing` 现有缓存头。
3. **`task_usage_billing` 放契约级还是模型行级**：若同一模型同时有 `chat.completions`（非任务）和 `video.ark.create`（任务）契约，放 `ContractSummary` 更精确。
   - 建议契约级为主（`ContractSummary.task_usage_billing`），模型行上的 `billing_usage_examples` 作为该模型任务用量的参考示例。

---

## 附录 A：契约 ↔ Web 调试界面 / 工作台的结构体与枚举映射规范

> 目的：保证 apiduo 下发的 `operation_contracts` 在任何 Web 界面（自家 Playground、广场调试页、Studio 工具台）中渲染出的控件、枚举值类型、必填校验和最终提交 JSON **完全一致**。

### A.1 消费端硬约束（客户端已按此实现）

1. **线协议只认 `EffectiveParam` 的实际导出字段**：
   - `type / item_type / enum / min / max / min_chars / max_chars / min_items / max_items / properties / default / required / note / source`。
   - **严禁读取 `params[key].example`**：`pkg/modelregistry/merge.go:28` 的 `example` 是小写未导出字段，序列化时会被丢弃，线上恒为 `undefined`（见 A.2 第 1 条修正建议）。
2. **枚举值类型保真**：
   - `enum: [1, 2]` 提交给上游的必须是 JSON number，绝不能因为 HTML `<select>` 返回字符串就变成 `"2"`；客户端采用「带类型前缀 DOM key（如 `n:1` / `s:1`）→ 原始 JSON 值」的映射还原，并用 `===` 严格相等做枚举域校验。
3. **可选参数「未启用」与「显式 false / 0」分离（`{ enabled, value }`）**：
   - 沿用 apiduo 自家 playground `parameterEnabled` 的设计思想（`web/src/features/playground/lib/streaming/payload-builder.ts:29`）并推广到全部参数类型：可选参数默认 `enabled=false`（不发字段，交由上游默认值处理）；开启后即使值为 `false` 或 `0` 也必须原样发送。
   - 初始化只取 `spec.default`；非必填参数无 `default` 时**不得**擅自取 `enum[0]` 预填。
4. **参数三态分组**：严格区分 `required`（`required[]` ∪ `spec.required`）、`conditional`（列在 `conditional[]` 中的参数，归「条件支持」折叠区并加提示）、`optional`。conditional 参数不自动判必填。
5. **`object` 与 `array<object>` 不得静默丢弃**：
   - 有 `properties` 的（如 `generationConfig`、`response_format`）按子 `ParamSpec` 递归展开或 JSON 编辑；无 `properties` 或 `item_type==='object'` 的（如 `messages`、`contents`、`tools`）走带语法校验的 JSON 编辑器。
6. **白名单与清洗**：只发送契约 `params` 声明的键；`model_selector` 三态处理（`none` 绝不带 `model`，`path` 写入路径段）；所有出口强制删除 `callback_url`（`ApiduoArkCallbackGuard` 会直接 400）。

### A.2 建议 apiduo 顺手修复的 2 个契约序列化问题（非 P0 阻塞，可并入 P0-3 或单独小 PR）

1. **建议给 `EffectiveParam` 增加导出的 `Example` 字段（`pkg/modelregistry/merge.go:13-29`）**：
   - 现状：模板 JSON 和 delta 里的 `ParamSpec.Example`（导出，`spec.go:31`）在合并时被存进了小写私有 `EffectiveParam.example`（`merge.go:166`），只在 `Example()` 函数里用于生成顶层 `ContractSummary.example` 骨架，**单参数上看不到 `example`**。
   - 影响：Web 调试界面无法把 `"example": "alloy"` 或 `"1024x1024"` 显示成输入框 `placeholder` / 示例提示，用户只能看 `note`。
   - 建议改法：给 `EffectiveParam` 加导出字段 `Example any \`json:"example,omitempty"\``，在 `merge.go` 构造 `EffectiveParam` 处赋 `Example: base.Example`（并在 delta 覆盖 `patch.Example` 时同步更新），仅加可选 JSON 字段，不影响 `Example()` 现有逻辑。
2. **文档明确 `ContractSummary.example` 中字符串占位符是 `"..."`**：
   - `pkg/modelregistry/example.go` 对无 example/default/enum 的 string 用 `strings.Repeat(".", n)` 生成占位符，且顶层 `example` 只包含 `required` 或带 `default` 的参数。
   - 建议 `docs/apiduo/model-contracts.md` 写明：「`example` 仅作请求体结构示例，其 `"..."` 为占位符，客户端不得直接作为默认提示词提交。」
