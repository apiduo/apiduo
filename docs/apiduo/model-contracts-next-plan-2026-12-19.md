# 模型调用契约下一阶段优化方案：模板预建、关联正确性与对外/对内信息结构（2026-12-19）

> 基线：`2ef78a0bc` / `apiduo-v0.0.355`（工作区干净）。
> 参与方：Codex deep（只读，两轮：首轮 19m14s 产出第 1–7 章 4,834 行；续写 8m55s 追加第 8 章 1,775 行）+ 调度方（本会话）逐条核实与收敛。
> 用户命题：**预建常用北向模板，让新加模型的配置尽量简单；本质上是要让模型广场看起来很清晰、结构友好，无论对外（客户/开发者）还是对内（运营）。**
> 本轮**未改任何代码**。前半为调度方复核与收敛，后半为 Codex 原文（第 1–7 章 + 第 8 章连续拼接）。

## 0. 结论

**方向成立，但要把两件事分开：模板/契约是基础设施，验收对象是「对外广场的清晰」和「对内运营的清晰」。** Codex 方案给出的整体设计是自洽的：

1. **一次预建 7 个新模板**（加现有 4 个共 11 个）：`chat.completions@1`、`messages.create@1`、`responses.create@1`、`gemini.generate@1`、`embeddings.create@1`、`rerank@1`、`tools.fetch@1`。Chat 按协议形状拆成四个独立模板（不合并），Gemini 用 `model_selector:path` 表达路径里的 `{model}`，流式用 `stream_operation` 而非 `async`。
2. **不为 94 个 `openai` 标签直接发 Chat 契约**。`openai` 端点类型来自渠道默认规则，不证明该模型能执行 chat（OpenAI 兼容渠道上的 embedding/rerank 模型也会带 `openai`）。方案改为「`models.endpoints` 显式声明为主证据 + 渠道路由/Advanced Custom 路由证据兜底 + 能力三态收紧」，缺少证据就诚实显示「待确认/无文档」。
3. **`/v1/messages` 首发严格口径**（只按 `anthropic` 端点类型推导，生产 2 个模型）；OpenAI→Messages 的转换通道存在字段丢失（`thinking`、`top_k` 等），待保真度验证后再扩。
4. **能力收紧采用三态**（unknown/supported/unsupported），在 capabilities 填充率仅 23/101 的现实下：未知 ≠ 不支持，未证实的参数（`tools`、`reasoning_effort`、`response_format`）默认不展示、不生成示例。
5. **同轮切换广场 API 页**消费 `/api/pricing.operation_contracts`（路径、方法、参数表、四语言示例一起换），未声明时保留页面结构、不生成虚构请求。
6. **对内新增运营视角**（第 8 章）：列表加「调用方式 / 配置检查」状态列，抽屉按「基础资料 / 调用方式 / 定价 / 渠道与分组」重组，`gaps` 增加 `view=authoring` 完整度视图（`ready / needs_info / needs_review / blocked / unknown`，不用百分制），并用运营语言替掉模板 id / delta / revision。
7. **单次交付目标可度量**：对外清单 24 条 + 对内清单 24 条（第 8 章末尾），例如「新增普通 Chat 模型声明入口后无需保存 delta 即有文档」「同一模型可切换 Chat / Messages / Responses / Gemini，路径参数示例同步变化」「能力、用途、模态与标签不重复堆叠」。

**调度方需要用户拍板的只有三件事**（见 §1.3）：`openai` 存量如何从「待确认」过渡；是否接受第 1 迭代不做「确认不支持」的持久化；第 1 迭代是否只做自有文件内的展示调整（卡片/列表的上游文件改动单独核算合并预算）。

---

## 1. 调度方复核（逐条核实 + 收敛）

### 1.1 已核实的代码事实（均属实）

| 方案断言 | 核实结果 |
|---|---|
| 无 `models` 行也可能得到端点推导（第 2.2 节） | 属实：`model/pricing_default.go:84-108` 的 `initDefaultVendorMapping` 会为 ability 模型临时构造 `&Model{ModelName, VendorID, Status:1, NameRule:NameRuleExact}`（`Id=0`），随后同一 `metaMap` 进入 `attachModelContracts`；`Id=0` 无法保存 delta 但能推导 |
| Embedding 已有一条真实推导路径（第 2.2 节） | 属实：`relaykit/dto/channel_settings.go:420-421` 把 `/v1/embeddings` 映射为 `EndpointTypeEmbeddings`；`model/pricing.go:156-171` 的 `getPricingEndpointTypesForAbility` 对 Advanced Custom 读取 `SupportedEndpointTypesForModel` |
| 网关硬上限 `MaxInt32/2`（第 1.5.5 节） | 属实：`relay/helper/valid_request.go:125` `maxTokensLimit = math.MaxInt32 / 2`（1073741823），作用于 max_tokens/max_completion_tokens/max_output_tokens 等 |
| FIM 例外：`prefix`/`suffix` 存在时可省略 `messages`（第 1.6 节） | 属实：`relay/helper/valid_request.go:381-383` |
| `POST /v1/responses` 由协议插件路由注册（第 1.8 节） | 属实：`router/task-plugin-protocol-router.go:14-37` 从 `HostProtocols()` 注册，`openai_responses.create` → `RelayFormatOpenAIResponses`；HTTP 侧另有 `/v1/responses/compact` |
| OpenAI 渠道适配器处理 `RelayFormatClaude`（第 3.2 节） | 属实：`relay/channel/openai/adaptor.go:137,183,195`、`chat_via_responses.go:195,343,360` 均有 `RelayFormatClaude` 分支——`/v1/messages` 的可达面大于 `anthropic` 端点类型 |
| 前端 API tab 未消费契约（第 5.1 / 8.1.6 节） | 属实：`PricingModel`（`web/src/features/pricing/types.ts`）目前没有 `operation_contracts` 字段（全文 grep 无命中）；后端 `model/pricing.go:64` 已产出 `operation_contracts` |
| `model-details-api.tsx` 当前有 10 个 `APIDUO` 标记块（第 6.5 节） | 属实：`grep -c "APIDUO:.*BEGIN"` = 10（共 20 行 BEGIN/END） |
| 上游文件行数（第 6.5 节） | 与 `git diff --numstat 8542c9d… HEAD` 完全一致：`model/pricing.go` 147/72；`model-details-api.tsx` 59/451；`mock-stats.ts` 6/64；`types.ts` 141/23；`model-mutate-drawer.tsx` 12/23；`constants.ts` 0/18；`vendor-api.ts` 3/19 |
| `model-details.tsx` 仍保留 `knowledge_cutoff` / `parameter_count` 死字段（第 8.1.2 节相关） | 属实：`model-details.tsx:367,612`、`types.ts:90,92` 仍在（上一轮审查列为死字段但当时未清理），第 8 章「清除概览重复规格」可一并处理 |
| `model-catalog-meta.tsx` 已有三个可复用展示组件（第 8.1.3 节） | 属实：`ModelModalityFlow`(:24)、`ModelCapabilityChips`(:60)、`ModelContextLabel`(:101)、`ModelCatalogMeta`(:123)，且该文件不在上游基线（自有文件，可自由改） |

### 1.2 调度方的收敛意见（对抗审查）

1. **预算冲突必须显式拆账。** 第 6.4 节说核心功能对上游文件是「极小修改」，但第 8.4.4 节为了「对外清晰」列了 10+ 个上游基线文件（`model-card.tsx`、`pricing-columns.tsx`、`model-details.tsx`、`filters.ts`、`pricing-sidebar.tsx`、`models-columns.tsx`、`models-table.tsx`、`data-table-bulk-actions.tsx`、`model-mutate-drawer.tsx`、`pricing-table.tsx`）。两章不能同时宣称「四项预算零增长」。**建议：第 1 迭代的展示调整只落在自有文件（`model-catalog-meta.tsx`、新增的自有组件）与已有标记块的既有挂接点（`model-details-api.tsx`）；卡片/表格列重排、`filters.ts`、`pricing-sidebar.tsx` 等上游文件的改动单列为「B6a 预算评审批」，用 `markercheck -cost` 实测后再决定是否做、做多少。**
2. **对外「入口切换」应当是 URL 状态，不只是组件状态。** 第 8 章要求 API 页按 operation 切换；建议把当前选中的 operation 写进路由 search 参数（如 `?op=chat.completions`），并沿用 `features/pricing/lib/search-params.ts` 的 `textParam` 容错约定（enum 一律 `.catch(undefined)`，避免 TanStack Router `JSON.parse` 把 `?op=1` 变成数字导致整页错误边界——项目硬约束「零·二」）。这样 API 页链接可分享、可回到同一入口，也便于测试断言。
3. **「确认不支持」首版不落库是对的，但要在 UI 上说得清。** 第 8.3.18 节承认 `capabilities` 是正向 CSV，无法区分「未确认」与「确认不支持」。收敛：第 1 迭代只暴露「确认支持 / 暂不确认 / 当前操作不显示该参数」三个动作，不提供「永久确认不支持」；任何「删 capability / 写标签 / 空 delta」的伪确认都不做。负向能力字段（如 `unsupported_capabilities`）与三库迁移放到第 2 迭代单独立项。
4. **`openai` 存量的过渡口径是一个显式开关，默认要保守。** 严格证据下，101 个模型里 `endpoints` 全空 → 上线模板后大量模型会显示「调用文档待补充」。Codex 在第 2.4 节给了 `inferred`（渠道或历史兼容规则）「按有限白名单发布，或仅做建议」，但没有给默认值。**收敛：默认只做建议、不公开；另提供一次性的存量分类补全（B8）作为首批公开的前置条件**；是否启用「openai 类型 + kind=model + 无 embedding/rerank/图片/视频迹象 → inferred chat（带 `Example` 徽章）」作为过渡白名单，由用户拍板（见 §1.3）。
5. **单模板单 delta 的多操作过渡规则要写进文档和测试。** 第 2.10 节的处理（「精确模型有明确多操作声明时，显式 delta 只替换所属 operation，其余操作继续零 delta 推导」）是合理的兼容设计，但它和「别名整体替换继承」并存，容易出现第三种解释。要求：在 `model-contracts.md` 的兼容规则表里写清 9 条规则，并在 `model/apiduo_model_contract_test.go` 固化「双操作模型只给 images 存 delta → 仍返回 chat 推导项」的断言。
6. **第 8 章提到的 `view=authoring` 响应里不要把「公开价格」和「运营诊断」混在一个接口，也不要把定价权限放大。** 第 8.2.4 / 8.3.13 节已明确「不新增公开 `/api/models?view=authoring`」「`include_pricing` 需定价读取权限」——认可，复核时保留该约束。
7. **可顺便做但不阻塞的小项**：`gaps` 现有响应（无 `view` 参数）保持语义不变；`model-details.tsx` 的两个死字段（`knowledge_cutoff`、`parameter_count`）在 API 页切换那一批一起删（`types.ts` 同步删除可选字段，属上游文件但删行对预算有利）。
8. **我不同意的地方（唯一一条）**：第 6.1 节把 B3（统一操作候选与证据）估为「中高风险」并要求与 B2 同步上线，这没问题；但 **B2（7 模板）不能先于 B3 单独发布到生产**——模板注册即进入 `modelregistry` 列表并参与 `DeriveTemplate`，若 B3 的 `openai` 过滤没上线，会立刻把 94 个 `openai` 标签模型错误推导为 chat 契约。方案第 6.1 节末尾也写了「不能单独发布运行期推导」——我的复核意见是把它升级为硬性发布门禁：**B2 与 B3 必须同一发布单元（同一次部署）**，不能拆成两个版本号先后上。

### 1.3 需要用户拍板的三件事

| # | 决策 | 选项 | 调度方建议 |
|---|---|---|---|
| D1 | 94 个 `openai` 标签模型在首批模板上线后如何展示 | (a) 严格证据：未声明 `endpoints` 一律「待确认/无文档」，先做 B8 存量补全再公开；(b) 过渡白名单：`openai` + `kind=model` + 非 embedding/rerank/图片/视频迹象 → 以 `inferred` 级别公开 chat 文档（带 `Example` 徽章） | 若希望「上线当天广场就变清晰」，选 (b) 并把白名单规则写成可审计的纯函数 + 单测；若更重「不承诺未经确认的能力」，选 (a) 并排 B8 数据补全 |
| D2 | 「确认不支持」是否第 1 迭代落库 | (a) 不落库，仅「确认支持 / 暂不确认」；(b) 新增负向能力字段（上游 `model/model_meta.go` + 三库迁移） | 选 (a)，负向能力第 2 迭代立项 |
| D3 | 卡片/列表信息分层是否第 1 迭代做 | (a) 只做自有文件（`model-catalog-meta.tsx`）与 API tab 切换；(b) 同时改上游 `model-card.tsx` / `pricing-columns.tsx` 等，接受预算增长 | 选 (a) 第 1 迭代；上游文件改动作为 B6a 单列预算评审 |

---

## 2. Codex 原文

以下为 Codex deep 两轮只读输出的逐字拼接：第 1–7 章（首轮）接第 8 章（续写）。

# apiduo 模型调用契约下一阶段优化方案

**设计基线**　`2ef78a0bc` · `apiduo-v0.0.355` · 2026-12-19  
**设计范围**　操作模板、模型关联、参数派生、广场消费、模型管理与后续复用  
**实施约束**　兼容现有契约、零数据库结构迁移、不改变请求转发和计费行为

## 结论先行

1. **一次性补齐 7 个高价值操作模板，加上现有 4 个，共 11 个。** 当前常用北向入口已经足够稳定，值得提前建设。
2. Chat 应覆盖 `/v1/chat/completions`、`/v1/messages`、`/v1/responses` 和 Gemini `generateContent` 四种协议形态，各自拥有独立模板。
3. **优先解决模板关联正确性。** 生产的 94 个 `openai` 标签只能作为候选集合，直接全部发成 Chat 契约会制造错误的调用文档。
4. 复用 `models.endpoints` 作为明确的操作声明，结合已有渠道路由证据自动推导。保留 `apiduo_model_contracts` 存储人工指定版本和差异。当前无需新表或新列。
5. 模板描述协议形状，模型元数据决定适用能力，Delta 保存运营人员明确指定的例外。普通新增模型的目标是 **1 次元数据写入、0 次契约写入**，定价独立完成。
6. `/v1/messages` 首发采用严格覆盖策略。OpenAI 转换通道保留实际调用能力，待完成转换保真度验证后再扩大公开声明。
7. **必须在同一轮完成广场 API 页消费。** 切换操作时，路径、参数表、必填项和四种语言的请求示例一起切换。
8. 优先复用 `/api/pricing.operation_contracts`，暂时不新建公开 Registry 服务。MCP 和 Playground 先保留执行边界。
9. 最大风险是错误承诺模型能力以及历史单契约覆盖语义。模板 JSON 本身的开发成本很低。

---

# 1. 预建模板集合与参数设计

## 1.1 现有实现可以直接继承的部分

当前 Registry 已经具备这一轮扩展所需的大部分基础设施。

| 文件 | 已有能力 | 本轮处理 |
|---|---|---|
| `pkg/modelregistry/registry.go:16-80` | `Route`、`AsyncOperation`、`Template`、内嵌 JSON 注册 | 扩展路径选择器和流式路由 |
| `pkg/modelregistry/registry.go:116-178` | 模板列表、版本选择、端点匹配和单模板推导 | 增加多操作推导，统一排序 |
| `pkg/modelregistry/spec.go:19-166` | `ParamSpec`、`Delta`、严格解码、规范 JSON | 增加有限的模板表达能力 |
| `pkg/modelregistry/merge.go:44-208` | 合并、校验、必填、默认值、区间和容量限制 | 增加模型事实收紧 |
| `pkg/modelregistry/merge.go:212-305` | 数字、数组与元素类型、枚举有效性 | 补非空和有限对象校验 |
| `pkg/modelregistry/example.go:5-49` | 根据有效约束生成示例 | 增加路径选择器与非空集合处理 |
| `pkg/modelregistry/schema.go:3-62` | JSON Schema 2020-12、MCP 参数投影 | 补充新约束、保留现有投影 |
| `pkg/modelregistry/summary.go:3-31` | `ContractSummary`、`SummaryFor` | 增加选择器、协议模式和证据等级 |

继续保留已在 `0.0.355` 落地的严格解码、墓碑版本、数组元素校验、示例约束、容量控制和异步路由逻辑。

本方案以这些修复生效为前提。

## 1.2 最终模板清单

所有模板仍放在 `pkg/modelregistry/templates/`，文件名严格等于 `<id>.json`。

| 模板 ID | operation | endpoint_type | 北向路径 | execution | model_selector | 状态 |
|---|---|---|---|---|---|---|
| `images.generate@1` | `images.generate` | `image-generation` | `/v1/images/generations` | `sync_or_async` | `body` | 保留 |
| `video.ark.create@1` | `video.ark.create` | `openai-video`，需额外路径证据 | `/v1/contents/generations/tasks` | `async` | `body` | 保留 |
| `audio.speech@1` | `audio.speech` | 显式绑定 | `/v1/audio/speech` | `sync` | `body` | 保留 |
| `tools.search@1` | `tools.search` | `deepseek-tools-search` | `/v1/tools/search` | `sync` | `none` | 保留 |
| **`chat.completions@1`** | `chat.completions` | `openai` | `/v1/chat/completions` | `sync` | `body` | 新增 |
| **`messages.create@1`** | `messages.create` | `anthropic` | `/v1/messages` | `sync` | `body` | 新增 |
| **`responses.create@1`** | `responses.create` | `openai-response` | `/v1/responses` | `sync` | `body` | 新增 |
| **`gemini.generate@1`** | `gemini.generate` | `gemini` | `/v1beta/models/{model}:generateContent` | `sync` | `path` | 新增 |
| **`embeddings.create@1`** | `embeddings.create` | `embeddings` | `/v1/embeddings` | `sync` | `body` | 新增 |
| **`rerank@1`** | `rerank` | `jina-rerank` | `/v1/rerank` | `sync` | `body` | 新增 |
| **`tools.fetch@1`** | `tools.fetch` | `deepseek-tools-fetch` | `/v1/tools/fetch` | `sync` | `none` | 新增 |

上述提交入口均为 `POST`。

已有两个异步契约继续保留完整执行路径。

| operation | 提交入口 | 轮询入口 |
|---|---|---|
| `images.generate`，异步模式 | `POST /async/v1/images/generations` | `GET /async/v1/images/generations/{id}` |
| `video.ark.create` | `POST /v1/contents/generations/tasks` | `GET /v1/contents/generations/tasks/{id}` |

本轮不修改已有四个 `@1` 模板的参数语义。

## 1.3 为什么选择这七个新操作

生产测量数据已经证明多数模型集中在少量北向入口。

| 生产端点类型 | 模型数 | 当前契约 | 新模板 |
|---|---:|---|---|
| `openai` | 94 | 无 | `chat.completions@1` |
| `image-generation` | 13 | `images.generate` | 已覆盖 |
| `gemini` | 3 | 无 | `gemini.generate@1` |
| `openai-response` | 3 | 无 | `responses.create@1` |
| `anthropic` | 2 | 无 | `messages.create@1` |
| `deepseek-tools-search` | 1 | `tools.search` | 已覆盖 |
| `deepseek-tools-fetch` | 1 | 无 | `tools.fetch@1` |
| `embeddings` | 0 | 无 | `embeddings.create@1` |
| `jina-rerank` | 0 | 无 | `rerank@1` |

同一模型可以包含多个端点，不能对这些数字求和得到模型覆盖率。

Embedding 和 Rerank 虽然当前端点计数为零，仍值得预建。

原因有三个。

- `router/relay-router.go:160-178` 已经注册完整 HTTP 入口。
- 两者都有独立 DTO、校验函数和 adaptor。
- 普通 OpenAI-compatible 渠道恰好最容易把这两类模型归入 `openai`，提前准备模板可以解决下一次上架时的分类问题。

## 1.4 模板的设计原则

首版模板选择**常用、可解释、可以生成有效示例的参数子集**。

不追求完整复制供应商 API Reference。

例如 `relaykit/dto/openai_request.go:29-103` 的 `GeneralOpenAIRequest` 同时包含 OpenAI、OpenRouter、Qwen、Gemini、Ollama、xAI 等协议扩展。

直接从 DTO 反射生成公开参数表会造成以下问题。

- 模型无法兑现部分字段。
- 部分字段会被 adaptor 清除。
- 部分字段属于渠道策略或供应商扩展。
- 部分字段拥有联合类型或复杂嵌套结构。
- 公共定价响应重复携带大量低频参数。
- 前端默认值容易被误解为平台真实采用的默认值。

建议遵循以下准入规则。

| 准入条件 | 判断 |
|---|---|
| 存在确定北向路由 | 必须 |
| 存在 DTO、请求解析或明确的转发依据 | 必须 |
| 能准确区分请求体、路径、执行模式 | 必须 |
| 能表达真实参数类型 | 必须 |
| 能生成符合所声明约束的示例 | 必须 |
| 已确认所有模型都支持该参数 | 可通过模型事实收紧解决 |
| 供应商全部低频参数 | 不要求 |
| 计费参数、渠道鉴权、内部配置 | 排除 |

`additionalProperties:true` 保持不变。

未进入文档子集的字段可以继续由实际 relay 处理，契约不能因此变成新的请求拦截器。

---

## 1.5 Registry 最小表达能力扩展

### 1.5.1 增加 `model_selector:path`

当前 `registry.go:72-79` 只接受 `body` 和 `none`。

增加第三个值。

| selector | 请求体 `model` | 路径 `{model}` | 示例行为 |
|---|---|---|---|
| `body` | 必须存在，类型为 string，且必填 | 不允许 | 注入当前调用名 |
| `none` | 不允许 | 不允许 | 保持无模型名请求体 |
| `path` | 不允许 | 恰好一个 | 渲染路径，Body 不注入模型名 |

`model` 在三种选择器下始终属于保留字段。

`delta.params.model` 继续返回 `PARAM_READONLY`。

建议修改 `pkg/modelregistry/registry.go`。

```go
type Template struct {
    // 现有字段保留
    ModelSelector   string `json:"model_selector"`
    StreamOperation *Route `json:"stream_operation,omitempty"`
}
```

修改 `pkg/modelregistry/merge.go`。

```go
type Effective struct {
    // 现有字段保留
    ModelSelector   string `json:"model_selector"`
    StreamOperation *Route `json:"stream_operation,omitempty"`
}
```

修改 `pkg/modelregistry/summary.go`。

```go
type ContractSummary struct {
    // 现有字段保留
    ModelSelector   string   `json:"model_selector,omitempty"`
    ResponseKind    string   `json:"response_kind,omitempty"`
    StreamOperation *Route   `json:"stream_operation,omitempty"`
    Evidence        string   `json:"evidence,omitempty"`
    ProtocolMode    string   `json:"protocol_mode,omitempty"`
    Conditional     []string `json:"conditional,omitempty"`
}
```

`Evidence` 和 `ProtocolMode` 由模型关联层产生。

内嵌模板只描述北向形状，不静态声明所有渠道都属于原生协议。

### 1.5.2 区分流式请求与异步任务

沿用当前 `execution` 的三个值。

```text
sync
async
sync_or_async
```

`stream:true` 表示当前 HTTP 请求持续返回数据。

`async:true` 表示提交后得到任务标识，需要后续查询。

两者拥有不同的生命周期、客户端行为和响应处理方式。

因此不新增 `execution:stream`，也不把流式操作映射到 `async_operation`。

| 协议 | 非流式 | 流式 |
|---|---|---|
| Chat | 同一路径，省略 `stream` | Body `stream:true` |
| Messages | 同一路径，省略 `stream` | Body `stream:true` |
| Responses | 同一路径，省略 `stream` | Body `stream:true` |
| Gemini | `:generateContent` | `:streamGenerateContent?alt=sse` |

Gemini 使用同一个模板和独立的 `stream_operation`。

源码依据如下。

- `relaykit/dto/gemini.go:164-177` 的 `GeminiChatRequest.IsStream` 识别 `alt=sse` 和 `streamGenerateContent`。
- `relay/channel/gemini/adaptor.go:161-187` 选择对应的上游 action。
- `relaykit/dto/channel_settings.go:481-490` 已允许配置的 `generateContent` 路径匹配流式请求。

最后一项存在方向性。

配置 `generateContent` 可以匹配 `streamGenerateContent`，反方向不能直接假定成立。

### 1.5.3 路径渲染与示例生成

建议给 Registry 增加统一的请求投影函数。

```go
type RequestExample struct {
    Method string         `json:"method"`
    Path   string         `json:"path"`
    Body   map[string]any `json:"body"`
}

func RequestExampleFor(
    eff Effective,
    modelName string,
    stream bool,
) (RequestExample, []Issue)
```

保留现有函数。

```go
func Example(eff Effective, modelName string) map[string]any

func SummaryFor(
    eff Effective,
    modelName string,
) ContractSummary
```

实现时增加一个可返回错误的版本，供管理端与定价投影共用。

```go
func BuildSummary(
    eff Effective,
    modelName string,
) (ContractSummary, []Issue)
```

旧的 `SummaryFor` 保留兼容包装，所有涉及动态路径的生产调用迁到 `BuildSummary`。

约定如下。

- `Template.Path` 和 `Effective.Path` 保留路径模板。
- `ContractSummary.Path` 返回已经代入当前模型名的北向路径。
- `ContractSummary.StreamOperation.Path` 同样代入调用名。
- `Example` 继续返回请求 Body，维持现有 API 类型。
- `RequestExampleFor` 同时返回 Method、Path、Body。
- 管理端 preview 新增 `projections.request_example`。
- 广场直接使用已渲染的路径，避免二次编码。
- 别名一律使用别名自身，禁止把主模型名注入调用示例。

例如 Gemini 模型 `gemini-demo` 的投影为：

```json
{
  "method": "POST",
  "path": "/v1beta/models/gemini-demo:generateContent",
  "body": {
    "contents": [
      {
        "role": "user",
        "parts": [{"text": "Say hello."}]
      }
    ]
  }
}
```

路径必须采用单次、按路径段进行的转义。

还需要处理一个容易忽略的兼容性问题。

`middleware/distributor.go:749-771` 在已解析的 URL Path 中，从 `/models/` 后读取到第一个 `:`。

`relaykit/dto/channel_settings.go:492-513` 明确要求 `{model}` 对应单个路径段。

因此首版采用以下策略。

| 模型名情况 | 处理 |
|---|---|
| 普通 ASCII 调用名 | 正常渲染 |
| 空字符串、控制字符 | 拒绝生成路径 |
| `:` | 拒绝通用路径示例，防止模型名被提前截断 |
| `/`、反斜杠 | 标记为需要具体路径验证 |
| `.`、`..` | 拒绝生成路径 |
| `?`、`#`、空格、非 ASCII 字符 | 按路径段转义，并执行往返验证 |
| 已含 `%` 的模型名 | 将其作为字面量处理，避免重复解码 |

仅将 `/` 编码为 `%2F` 不能证明该模型经过 Gin 和渠道路径过滤后仍能成功匹配。

带供应商命名空间的 Gemini 模型应通过真实路由匹配测试确认，未确认前可展示模板说明，禁用可执行代码复制。

### 1.5.4 参数约束的最小扩展

目前 `ParamSpec` 不支持非空数组、非空字符串及顶层对象。

这会直接影响 `messages`、`contents`、`documents` 和 Gemini 的 `generationConfig`。

建议新增以下三个模板字段。

```go
type ParamSpec struct {
    // 现有字段保留
    MinChars   *int                 `json:"min_chars,omitempty"`
    MinItems   *int                 `json:"min_items,omitempty"`
    Properties map[string]ParamSpec `json:"properties,omitempty"`
}
```

`EffectiveParam` 对应增加相同的公开字段，子属性使用有效参数类型。

新增 `type:"object"`，但首版严格限定使用范围。

| 能力 | 首版规则 |
|---|---|
| `min_chars` | 仅 string，正整数，不能超过 max_chars |
| `min_items` | 仅 array，正整数，不能超过 max_items |
| `object` | 仅允许由已注册模板声明 |
| `properties` | 仅 object，可选一层具名属性 |
| 对象子属性 | 仅 string、integer、number、boolean |
| 对象递归 | 禁止 |
| 任意 JSON Schema | 禁止 |
| 对象类型 Delta 扩展 | 禁止 |
| 对象嵌套 Delta | 首版禁止 |
| 对象默认值 | 首版禁止 |
| 复杂 `array<object>` 内部结构 | 继续依靠 note、example 和真实 DTO 测试 |

对象首版只服务两个高价值场景。

- Chat `response_format.type`。
- Gemini `generationConfig` 的常用数值参数。

后续有真实需求再增加其他对象。

这里有一个必须处理的命名限制。

`pkg/modelregistry/merge.go` 中的 `paramName` 当前要求：

```text
^[a-z][a-z0-9_]{0,31}$
```

Gemini 原生字段存在 `generationConfig`、`maxOutputTokens`、`topP`。

建议为内嵌模板增加独立的字段名校验规则。

```text
模板字段      ^[a-z][A-Za-z0-9_]{0,63}$
Delta 扩展    ^[a-z][a-z0-9_]{0,31}$
```

Delta 只允许通过精确名称引用已存在的 camelCase 模板字段。

禁止利用这次扩展放宽任意自定义参数的命名限制。

`min_chars`、`min_items`、`properties` 首版仅允许内嵌模板声明，不加入 Delta JSON 白名单。

既有的 `item_type` 和 `example` 仍为模板专用字段。

### 1.5.5 数值限制与真实网关边界

`relay/helper/valid_request.go:122-135` 定义了：

```go
const maxTokensLimit = math.MaxInt32 / 2
```

其整数值为 `1073741823`。

以下字段受同一网关硬上限保护。

- `max_tokens`
- `max_completion_tokens`
- `max_output_tokens`
- `generationConfig.maxOutputTokens`

模板中声明该上限具有两个用途。

1. 禁止管理员将已知越界的默认值发布到公开示例。
2. 防止文档层的可填范围超过网关接受范围。

**该数值不能作为模型实际最大输出能力展示。**

优先显示 `models.max_output_tokens` 和显式 Delta 提供的更小限制。

模型限制未知时，前端显示「模型限制未声明」，必要时在详细约束中展示网关硬上限。

建议通过跨包测试调用现有 `helper.ExceedsMaxTokensLimit` 核对模板边界，不让 Registry 依赖整个 relay 层。

采样范围、正整数下限等部分限制属于目录推荐形状，必须在说明和测试中区分 DTO 校验与目录政策。

---

## 1.6 `chat.completions@1`

**文件**　`pkg/modelregistry/templates/chat.completions@1.json`

### 参数证据

| 参数 | 源码依据 |
|---|---|
| `model`、`messages` | `relaykit/dto/openai_request.go:29-31` |
| `messages[].role/content` | `relaykit/dto/openai_request.go:497-514` |
| `stream` | `relaykit/dto/openai_request.go:35` |
| `max_tokens`、`max_completion_tokens` | `relaykit/dto/openai_request.go:37-38,470-476` |
| `reasoning_effort` | `relaykit/dto/openai_request.go:39` |
| 推理级别 | `relaykit/relayconvert/reasoning/intent.go:13-22,124-137` |
| `temperature`、`top_p` | `relaykit/dto/openai_request.go:41-42` |
| `response_format` | `relaykit/dto/openai_request.go:15-25,52` |
| `tools` | `relaykit/dto/openai_request.go:56,415-441` |
| 请求校验 | `relay/helper/valid_request.go:338-396` |
| 上游字段适配 | `relay/channel/openai/adaptor.go:422-443` |

### 完整模板 JSON

```json
{
  "id": "chat.completions@1",
  "operation": "chat.completions",
  "version": 1,
  "title": "Chat completions",
  "description": "Generate a response from an ordered conversation.",
  "endpoint_types": ["openai"],
  "method": "POST",
  "path": "/v1/chat/completions",
  "execution": "sync",
  "model_selector": "body",
  "response_kind": "chat",
  "required": ["model", "messages"],
  "params": {
    "model": {
      "type": "string",
      "note": "Model name from the catalog."
    },
    "messages": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Ordered chat messages with role and content.",
      "example": [
        {
          "role": "user",
          "content": "Say hello."
        }
      ]
    },
    "max_tokens": {
      "type": "integer",
      "min": 1,
      "max": 1073741823,
      "note": "Output token limit for the legacy chat shape."
    },
    "max_completion_tokens": {
      "type": "integer",
      "min": 1,
      "max": 1073741823,
      "note": "Completion token limit including reasoning tokens."
    },
    "temperature": {
      "type": "number",
      "note": "Sampling temperature when supported."
    },
    "top_p": {
      "type": "number",
      "min": 0,
      "max": 1,
      "note": "Nucleus sampling probability when supported."
    },
    "stream": {
      "type": "boolean",
      "note": "Request a streaming response."
    },
    "tools": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Function tools available to the model."
    },
    "reasoning_effort": {
      "type": "string",
      "enum": [
        "none",
        "minimal",
        "low",
        "medium",
        "high",
        "xhigh",
        "max"
      ],
      "note": "Reasoning effort level supported by this model."
    },
    "response_format": {
      "type": "object",
      "properties": {
        "type": {
          "type": "string",
          "required": true,
          "enum": ["json_object"],
          "note": "Request JSON object output."
        }
      },
      "note": "JSON object mode when supported."
    }
  }
}
```

### 设计说明

模板共有 10 个顶层参数，实际投影会进一步收紧。

`messages` 使用真实的对象数组示例，避免生成不能用于普通对话的空数组。

`GetAndValidateTextRequest` 在 `prefix` 或 `suffix` 存在时允许省略 `messages`，这是 FIM 请求的例外。

首版 Chat 契约只覆盖普通消息对话，暂不描述 FIM。

`temperature` 不直接照搬广场静态表中的 `0 ~ 2`。

仓库处理多个协议转换与供应商，DTO 为 `*float64`，当前入口没有把该区间作为统一上限执行。

`top_p` 的 `0–1` 是概率参数的目录约束。

`reasoning_effort` 的七个枚举值来自仓库的 `ParseEffort`，表示网关认识的推理级别集合。

该集合必须按模型收紧。缺少具体级别证据时，不应将七个值全部显示为模型已支持。

`response_format` 首次只描述 JSON Object 模式。结构化输出需要额外的 schema 对象，延后处理。

首版不加入以下字段。

```text
n
stop
seed
frequency_penalty
presence_penalty
logprobs
top_logprobs
logit_bias
tool_choice
parallel_tool_calls
stream_options
store
service_tier
metadata
user
```

这些字段有各自的联合类型、供应商限制、策略开关或低频兼容性问题，后续可以通过新版模板扩展。

### 默认请求示例

```json
{
  "model": "demo-chat",
  "messages": [
    {
      "role": "user",
      "content": "Say hello."
    }
  ]
}
```

明确不默认填写 `temperature:1`、`stream:false`、`max_tokens:4096`。

首先保证最小可用请求形状，减少示例替客户选择推理和采样策略的情况。

---

## 1.7 `messages.create@1`

**文件**　`pkg/modelregistry/templates/messages.create@1.json`

### 参数证据

| 参数 | 源码依据 |
|---|---|
| `model`、`messages`、`system` | `relaykit/dto/claude.go:228-233` |
| 消息结构 | `relaykit/dto/claude.go:136-142` |
| `max_tokens`、`stop_sequences` | `relaykit/dto/claude.go:237-239` |
| `temperature`、`top_p`、`top_k` | `relaykit/dto/claude.go:240-242` |
| `stream`、`tools` | `relaykit/dto/claude.go:243-244` |
| 工具结构 | `relaykit/dto/claude.go:190-201` |
| 原生校验 | `relay/helper/valid_request.go:315-336` |
| 默认输出数量处理 | `relay/channel/claude/adaptor.go:36-52` |
| 消息入口 | `router/relay-router.go:122-124` |

### 完整模板 JSON

```json
{
  "id": "messages.create@1",
  "operation": "messages.create",
  "version": 1,
  "title": "Messages",
  "description": "Generate an assistant message using the Anthropic Messages protocol.",
  "endpoint_types": ["anthropic"],
  "method": "POST",
  "path": "/v1/messages",
  "execution": "sync",
  "model_selector": "body",
  "response_kind": "message",
  "required": ["model", "messages", "max_tokens"],
  "params": {
    "model": {
      "type": "string",
      "note": "Model name from the catalog."
    },
    "messages": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "User and assistant messages with role and content.",
      "example": [
        {
          "role": "user",
          "content": "Say hello."
        }
      ]
    },
    "max_tokens": {
      "type": "integer",
      "min": 1,
      "max": 1073741823,
      "note": "Maximum number of tokens to generate.",
      "example": 1024
    },
    "system": {
      "type": "string",
      "note": "System instructions for the conversation."
    },
    "temperature": {
      "type": "number",
      "note": "Sampling temperature when supported."
    },
    "top_p": {
      "type": "number",
      "min": 0,
      "max": 1,
      "note": "Nucleus sampling probability when supported."
    },
    "stop_sequences": {
      "type": "array",
      "item_type": "string",
      "min_items": 1,
      "note": "Sequences that stop generation."
    },
    "stream": {
      "type": "boolean",
      "note": "Request a streaming response."
    },
    "tools": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Tools with a name and input_schema."
    }
  }
}
```

### 设计说明

Messages 协议采用顶层 `system` 字段。

不能复用 Chat 的 `messages:[{"role":"system"}]` 示例。

`system` 的原始 DTO 是 `any`，支持文本和内容块。

首版契约提供最常见的 string 形态，不承诺完整的内容块联合类型。

`max_tokens` 的必填规则属于目录推荐协议形状。

实际网关校验函数要求 `model` 和非空 `messages`，并对最大 token 数进行上界检查。

`claude.Adaptor.ConvertClaudeRequest` 对缺失和零值会采用模型设置中的默认最大输出。

为了兼容原生 Messages 客户端和不同转发目标，公开模板明确填写 `max_tokens`。

示例使用 `1024`，不设置 `default:1024`。

二者具有不同语义。

- `example` 只用于生成调用示例。
- `default` 影响有效契约和后续消费者对缺省值的理解。

当模型最大输出为 512 时，示例生成器将示例值收紧到有效区间。

首版暂不声明 `thinking`、`top_k`、`tool_choice`、`cache_control`、`output_config`。

这些字段是后续原生协议增强模板的候选。

---

## 1.8 `responses.create@1`

**文件**　`pkg/modelregistry/templates/responses.create@1.json`

### 路由证据

`POST /v1/responses` 的注册需要沿宿主协议链路查找。

```text
pkg/jsplugin/routing.go:90
    HostProtocols()
        ↓
router/task-plugin-protocol-router.go:13-35
    taskPluginProtocolHandlers("openai_responses", "create")
        ↓
controller.RelayTaskPluginEndpoint
        ↓
普通模型回落 RelayFormatOpenAIResponses
```

`GET /v1/responses/:id` 的注册位于同一路由文件的 `openai_responses.retrieve` 分支。

单独存在查询入口不能证明所有 Responses 普通模型都支持后台任务创建。

### 参数证据

| 参数 | 源码依据 |
|---|---|
| `model`、`input` | `relaykit/dto/openai_request.go:1063-1066` |
| `instructions` | `relaykit/dto/openai_request.go:1071,1164-1170` |
| `max_output_tokens` | `relaykit/dto/openai_request.go:1072` |
| `stream`、`temperature`、`top_p` | `relaykit/dto/openai_request.go:1096-1102` |
| `tools` | `relaykit/dto/openai_request.go:1101,1210-1216` |
| `input` 字符串和数组 | `relaykit/dto/openai_request.go:1244-1290` |
| 必填与上界 | `relay/helper/valid_request.go:137-153` |
| OpenAI 转发 | `relay/channel/openai/adaptor.go:681-746` |
| Codex 差异 | `relay/channel/codex/adaptor.go:55-110` |

### 完整模板 JSON

```json
{
  "id": "responses.create@1",
  "operation": "responses.create",
  "version": 1,
  "title": "Create a response",
  "description": "Generate a response using the OpenAI Responses protocol.",
  "endpoint_types": ["openai-response"],
  "method": "POST",
  "path": "/v1/responses",
  "execution": "sync",
  "model_selector": "body",
  "response_kind": "response",
  "required": ["model", "input"],
  "params": {
    "model": {
      "type": "string",
      "note": "Model name from the catalog."
    },
    "input": {
      "type": "string",
      "min_chars": 1,
      "note": "Text input. The protocol also accepts structured input items.",
      "example": "Say hello."
    },
    "instructions": {
      "type": "string",
      "note": "Instructions for the model."
    },
    "max_output_tokens": {
      "type": "integer",
      "min": 1,
      "max": 1073741823,
      "note": "Maximum number of output tokens when supported."
    },
    "temperature": {
      "type": "number",
      "note": "Sampling temperature when supported."
    },
    "top_p": {
      "type": "number",
      "min": 0,
      "max": 1,
      "note": "Nucleus sampling probability when supported."
    },
    "stream": {
      "type": "boolean",
      "note": "Request a streaming response."
    },
    "tools": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Tools available to the model in Responses format."
    }
  }
}
```

### 设计说明

`input` 当前为 `json.RawMessage`。

首版模板提供普通文本输入子集，明确提示协议还支持结构化输入。

这样可以维持现有 Schema 和 Delta 的简单类型体系。

暂不引入 `oneOf` 联合类型编辑能力。

这里需要额外关注 Codex 渠道。

`relay/channel/codex/adaptor.go:93-108` 会：

- 补齐缺失的 `instructions`。
- 强制普通 Responses 请求 `store:false`。
- 清除 `max_output_tokens`。
- 清除 `temperature`。
- 清除部分 penalty 字段。

因此 `openai-response` 端点匹配成功，只能证明该模型拥有 Responses 形状的候选入口。

如果供给全部经过 Codex adaptor，派生层应隐藏 `max_output_tokens` 和 `temperature`。

存在混合渠道时按可兑现能力交集展示，或者标记为条件参数。

首版不声明以下参数。

```text
background
previous_response_id
conversation
store
service_tier
reasoning
text
include
```

`reasoning` 是对象形状，可在后续覆盖实际使用情况后增加。

`previous_response_id` 涉及跨请求的状态持有和渠道亲和，不能仅凭 DTO 中存在该字段就宣称可用。

---

## 1.9 `gemini.generate@1`

**文件**　`pkg/modelregistry/templates/gemini.generate@1.json`

### 参数证据

| 参数 | 源码依据 |
|---|---|
| 模型名位于路径 | `middleware/distributor.go:479-486,749-771` |
| `contents`、`generationConfig`、`tools` | `relaykit/dto/gemini.go:14-24` |
| `contents[].role/parts` | `relaykit/dto/gemini.go:385-388` |
| `parts[].text` | `relaykit/dto/gemini.go:338-339` |
| `generationConfig` 子属性 | `relaykit/dto/gemini.go:408-417` |
| 流式判定 | `relaykit/dto/gemini.go:164-177` |
| 必填与输出限制 | `relay/helper/valid_request.go:399-417` |
| 上游 action | `relay/channel/gemini/adaptor.go:161-187` |
| 北向入口 | `router/relay-router.go:228-242` |

### 完整模板 JSON

```json
{
  "id": "gemini.generate@1",
  "operation": "gemini.generate",
  "version": 1,
  "title": "Generate content",
  "description": "Generate content using the Gemini native request format.",
  "endpoint_types": ["gemini"],
  "method": "POST",
  "path": "/v1beta/models/{model}:generateContent",
  "execution": "sync",
  "stream_operation": {
    "method": "POST",
    "path": "/v1beta/models/{model}:streamGenerateContent?alt=sse"
  },
  "model_selector": "path",
  "response_kind": "gemini_content",
  "required": ["contents"],
  "params": {
    "contents": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Conversation contents with role and parts.",
      "example": [
        {
          "role": "user",
          "parts": [
            {
              "text": "Say hello."
            }
          ]
        }
      ]
    },
    "generationConfig": {
      "type": "object",
      "note": "Generation settings supported by this model.",
      "properties": {
        "temperature": {
          "type": "number",
          "note": "Sampling temperature when supported."
        },
        "topP": {
          "type": "number",
          "min": 0,
          "max": 1,
          "note": "Nucleus sampling probability when supported."
        },
        "maxOutputTokens": {
          "type": "integer",
          "min": 1,
          "max": 1073741823,
          "note": "Maximum number of output tokens."
        }
      }
    },
    "tools": {
      "type": "array",
      "item_type": "object",
      "min_items": 1,
      "note": "Tools in Gemini format, including functionDeclarations."
    }
  }
}
```

### 设计说明

Gemini 的第一个示例 Body 应只有 `contents`。

```json
{
  "contents": [
    {
      "role": "user",
      "parts": [{"text": "Say hello."}]
    }
  ]
}
```

禁止添加以下字段。

```json
{
  "model": "gemini-demo",
  "stream": true,
  "max_output_tokens": 1024
}
```

它们不属于这个模板定义的原生顶层形状。

Gemini 的 `systemInstruction` 为 `*GeminiChatContent`，其中还涉及 `parts` 数组。

首版单层对象能力无法完整表达，暂时不展示该字段。

后续扩展时保持 Gemini 原生 camelCase wire name。

### Gemini 的另一个推导风险

`relay/channel/gemini/adaptor.go:161-187` 会区分：

```text
imagen...            → predict
text-embedding...    → embedContent
embedding...         → embedContent
gemini-embedding...  → embedContent
其他                  → generateContent
```

因此 `gemini` 渠道标签同样不能直接覆盖所有模型。

Embedding、Imagen、视频等模型必须先经过操作分类过滤。

---

## 1.10 `embeddings.create@1`

**文件**　`pkg/modelregistry/templates/embeddings.create@1.json`

```json
{
  "id": "embeddings.create@1",
  "operation": "embeddings.create",
  "version": 1,
  "title": "Create embeddings",
  "description": "Create an embedding vector from text input.",
  "endpoint_types": ["embeddings"],
  "method": "POST",
  "path": "/v1/embeddings",
  "execution": "sync",
  "model_selector": "body",
  "response_kind": "embeddings",
  "required": ["model", "input"],
  "params": {
    "model": {"type":"string","note":"Model name from the catalog."},
    "input": {"type":"string","min_chars":1,"note":"Text to embed. The protocol also accepts an array of texts.","example":"A small koi pond."},
    "dimensions": {"type":"integer","min":1,"note":"Output vector dimensions when supported."}
  }
}
```

| 参数 | 必填 | 类型 | 约束 | 示例 |
|---|---|---|---|---|
| `model` | 是 | string | 只读选择器 | 当前模型名 |
| `input` | 是 | string | `min_chars=1` | `"A small koi pond."` |
| `dimensions` | 否 | integer | `min=1`，模型相关 | 不主动填写 |

源码依据如下。

- `relaykit/dto/embedding.go:22-33` 的 `EmbeddingRequest`。
- `relaykit/dto/embedding.go:79-96` 的 `ParseInput` 支持字符串和字符串数组。
- `relay/helper/valid_request.go:102-120` 检查输入。
- `relay/channel/openai/adaptor.go:450-452` 直接返回请求对象。
- `relay/channel/gemini/adaptor.go:210-263` 对部分模型转换输出维度。
- `relay/channel/jina/adaptor.go:78-80` 清除 `EncodingFormat`。

`encoding_format` 存在于 DTO，但首版不声明通用 `float/base64` 枚举。

`dimensions` 只作为条件参数。默认情况下不假定所有向量模型都支持调整维度。

对于特定模型，可以显式收紧。

```json
{
  "params": {
    "dimensions": {
      "enum": [256, 512, 1024]
    }
  }
}
```

以上数值仅为配置示例，不代表生产某个模型的实际能力。

---

## 1.11 `rerank@1`

**文件**　`pkg/modelregistry/templates/rerank@1.json`

```json
{
  "id": "rerank@1",
  "operation": "rerank",
  "version": 1,
  "title": "Rerank documents",
  "description": "Rank documents by relevance to a query.",
  "endpoint_types": ["jina-rerank"],
  "method": "POST",
  "path": "/v1/rerank",
  "execution": "sync",
  "model_selector": "body",
  "response_kind": "rerank",
  "required": ["model", "query", "documents"],
  "params": {
    "model": {"type":"string","note":"Model name from the catalog."},
    "query": {"type":"string","min_chars":1,"note":"Query used to rank documents.","example":"What is the capital of France?"},
    "documents": {"type":"array","item_type":"string","min_items":1,"note":"Documents to rank.","example":["Paris is the capital of France."]},
    "top_n": {"type":"integer","min":1,"note":"Maximum number of ranked documents to return."},
    "return_documents": {"type":"boolean","note":"Include the original documents in the results."}
  }
}
```

| 参数 | 必填 | 类型 | 约束 |
|---|---|---|---|
| `model` | 是 | string | 只读 |
| `query` | 是 | string | 非空 |
| `documents` | 是 | array | `item_type=string`、`min_items=1` |
| `top_n` | 否 | integer | `min=1` |
| `return_documents` | 否 | boolean | 保留显式 false |

源码依据如下。

- `relaykit/dto/rerank.go:11-19` 的 `RerankRequest`。
- `relay/helper/valid_request.go:85-100` 检查 query 非空和 documents 非空。
- `relay/rerank_handler.go:21-70` 的 `RerankHelper`。
- `relay/channel/jina/adaptor.go:46-51,74-76`。
- `relay/channel/openai/adaptor.go:446-448`。

原始 `Documents` 类型为 `[]any`。

首版只声明文本数组，避免将供应商特有对象结构当成通用约定。

不添加没有来源依据的 `top_n<=100`、`documents.max_items=1000`。

另有一处需要在消费批次处理的现有配置差异。

`web/src/features/models/constants.ts:149` 的 `ENDPOINT_TEMPLATES` 将 `jina-rerank` 写为 `/rerank`。

实际北向路径为 `/v1/rerank`，与 `common/endpoint_defaults.go` 和 `router/relay-router.go` 一致。

新增操作预设应直接使用后端模板提供的路径。

---

## 1.12 `tools.fetch@1`

**文件**　`pkg/modelregistry/templates/tools.fetch@1.json`

```json
{
  "id": "tools.fetch@1",
  "operation": "tools.fetch",
  "version": 1,
  "title": "Fetch a web page",
  "description": "Fetch a public web page without a model in the request body.",
  "endpoint_types": ["deepseek-tools-fetch"],
  "method": "POST",
  "path": "/v1/tools/fetch",
  "execution": "sync",
  "model_selector": "none",
  "response_kind": "fetch",
  "required": ["url"],
  "params": {
    "url": {
      "type": "string",
      "min_chars": 1,
      "note": "Absolute HTTP or HTTPS URL of a public web page.",
      "example": "https://example.com/"
    }
  }
}
```

| 参数 | 必填 | 类型 | 约束 |
|---|---|---|---|
| `url` | 是 | string | 非空，示例为 HTTP(S) 绝对地址 |

源码依据如下。

- `pkg/endpoint/registry.go:66-85` 注册固定路由名 `deepseek-fetch`。
- `middleware/distributor.go:510-519` 根据路径选择固定路由名。
- `relaykit/dto/deepseek_tools_request.go:10-18` 保留原始 JSON。
- `relay/helper/valid_request.go:177-195` 读取原始 Body。
- `mcp/protocol_tools.go:318-351` 实际构建 `{"url": raw}`。

这里必须区分 MCP 参数和 HTTP 参数。

`mcp/protocol_tools.go` 中 `max_chars` 的 `500–200000` 是 MCP 返回内容截断策略。

实际请求没有把它发送给 `/v1/tools/fetch`。

因此不将 `max_chars` 放进 HTTP 模板，也不声称当前 relay 已经强制校验 URL 格式。

---

## 1.13 Registry 校验与兼容性

继续保留当前全部 Issue。

```text
TEMPLATE_NOT_FOUND
DELTA_INVALID_JSON
DELTA_UNKNOWN_FIELD
DELTA_TOO_LARGE
PARAM_LIMIT_EXCEEDED
ENUM_TOO_LARGE
PARAM_NAME_INVALID
PARAM_READONLY
PARAM_TYPE_REQUIRED
PARAM_TYPE_INVALID
PARAM_TYPE_MISMATCH
ENUM_NOT_SUBSET
ENUM_INVALID
RANGE_LOOSENS
RANGE_INVALID
REQUIRED_NOT_LOOSENABLE
DEFAULT_INVALID
NOTE_TOO_LONG
ASYNC_NOT_OVERRIDABLE
LIMIT_INVALID
```

保留现有约束。

| 项目 | 上限 |
|---|---:|
| 规范 Delta JSON | 32 KiB |
| 合并后顶层参数 | 64 |
| 单参数枚举值 | 256 |
| 备注字符 | 280 |
| `limits.max_prompt_chars` | 32000 |
| 整数安全范围 | ±(2^53−1) |

建议增加以下必要 Issue 或诊断。

| code | 用途 | 结果 |
|---|---|---|
| `MODEL_SELECTOR_INVALID` | 模板选择器与路径或参数冲突 | 注册失败 |
| `MODEL_PATH_INVALID` | 当前模型名无法安全代入路径 | preview 无效，公开不生成可执行示例 |
| `STREAM_NOT_SUPPORTED` | 请求未声明的流式模式 | 不生成对应示例 |
| `PARAM_UNAVAILABLE` | Delta 要求当前明确不可用的参数 | 拒绝该契约修改 |
| `PARAM_CONFLICT` | 两个互斥参数被同时设置为必填或默认 | 拒绝该契约修改 |
| `MODEL_LIMIT_CONFLICT` | 模型限制与 Delta 无交集 | 拒绝修改或产生存量冲突诊断 |
| `ENDPOINT_PATH_MISMATCH` | 模型声明的路径与已知操作不一致 | 管理端诊断 |
| `OPERATION_UNCONFIRMED` | 只有弱关联证据 | 管理端建议 |
| `CAPABILITY_UNKNOWN` | 能力未登记 | 管理端提示 |
| `PROTOCOL_CONVERSION_LOSS` | 转换路径存在能力损失 | 管理端提示 |

建议将 `Issue` 与非阻断诊断分开。

```go
type Diagnostic struct {
    Code     string `json:"code"`
    Field    string `json:"field,omitempty"`
    Severity string `json:"severity"`
    Message  string `json:"message"`
}
```

缺少信息不应让整个模型契约变成无法读取的错误。

---

# 2. 模板推导与模型关联正确性

## 2.1 当前端点类型为什么不够

当前链路如下。

```text
abilities + channels
        ↓
GetAllEnableAbilityWithChannels
        ↓
getPricingEndpointTypesForAbility
        ↓
common.GetEndpointTypesByChannelType
或 AdvancedCustomConfig.SupportedEndpointTypesForModel
        ↓
合并 models.endpoints
        ↓
modelSupportEndpointTypes
        ↓
Pricing.SupportedEndpointTypes
        ↓
ContractEndpointTypes
        ↓
ContractDerivationTypes
        ↓
Registry 模板匹配
```

关键代码集中在：

- `model/pricing.go:144-171`
- `model/pricing.go:245-265`
- `model/pricing.go:317-409`
- `model/pricing.go:565-569`
- `model/apiduo_model_contract.go:262-291`
- `model/apiduo_model_contract.go:357-426`

当前的问题是，基础端点类型混合了不同来源的证据。

| 来源 | 准确程度 | 能否直接证明操作 |
|---|---|---|
| 固定无模型端点注册表 | 高 | 可以证明北向形状 |
| 模型明确声明的标准路径 | 高 | 可以证明运营声明 |
| 高级渠道匹配到具体入站路由 | 高 | 可以证明配置支持 |
| 专用协议渠道 | 中 | 需要排除其他模型用途 |
| 默认 OpenAI-compatible 渠道 | 低 | 无法证明是 Chat |
| 模型名称匹配 | 不稳定 | 适合推荐与诊断 |
| 带有文本输入输出模态 | 辅助信息 | 无法证明协议 |
| 历史请求成功 | 有时效性 | 只能证明特定请求曾经成功 |

尤其值得注意的是，`common/endpoint_type.go` 的默认分支会返回 `openai`。

图片模型又通过 `common/model.go:44-58` 的名称匹配在前面追加 `image-generation`。

因此：

```json
["image-generation", "openai"]
```

可能表示真实的双操作模型，也可能只是图片名称识别叠加了默认 OpenAI 类型。

必须保留这两种情况的区别。

## 2.2 两个需要修正的代码层面判断

### 判断一：缺少 models 行时仍可能得到端点推导

`attachModelContracts` 确实要求：

```go
meta := metaMap[entry.ModelName]
if meta == nil {
    continue
}
```

但实际 `updatePricing` 在调用它之前还执行：

```go
initDefaultVendorMapping(metaMap, vendorMap, enableAbilities)
```

`model/pricing_default.go:84-108` 为缺少主档的模型构造临时 `Model`。

```go
&Model{
    ModelName: modelName,
    VendorID:  vendorID,
    Status:    1,
    NameRule:  NameRuleExact,
}
```

这些对象没有持久化 ID。

所以需要区分：

| 状态 | 能否出现在定价 | 能否推导 | 能否保存 Delta |
|---|---|---|---|
| 精确主档 | 能 | 能 | 能 |
| 命中 name_rule | 能 | 能 | 不能 |
| 临时主档，`Id=0` | 能 | 有充分证据时能 | 不能 |
| 实际没有可售能力 | 通常不能 | 管理端仍可预览 | 有真实精确行时能 |

这意味着不需要为了显示确定无误的模板，强制所有模型先执行数据库回填。

正式运营管理仍应补齐精确主档。

### 判断二：Embedding 已经有一条真实的路由推导路径

普通渠道的 `common.GetEndpointTypesByChannelType` 没有直接分配 `EndpointTypeEmbeddings`。

但 `relaykit/dto/channel_settings.go:376-428` 已实现：

```go
case advancedCustomEndpointPathEmbeddings:
    return types.EndpointTypeEmbeddings, true
```

其路径常量是 `/v1/embeddings`。

`model/pricing.go:156-171` 会读取 Advanced Custom 和任务插件的 relay 配置。

所以应优先利用这条已有事实来源，不需要重新发明一套 Embedding 名称分类系统。

## 2.3 四种关联方案比较

| 方案 | 新模型成本 | 误判风险 | 数据迁移 | 合并面 | 结论 |
|---|---|---|---|---|---|
| A. `models.endpoints` 声明 | 每模型一次声明，可批量 | 低，依赖维护质量 | 无 | 小 | **主方案** |
| B. 渠道类型和名称规则 | 接近零 | 高，尤其聚合渠道 | 无 | 中 | 作为推荐 |
| C. 新增逐模型模板绑定字段或表 | 每模型至少一次配置 | 低 | 有 | 大 | 当前延后 |
| D. 渠道路由、abilities、历史使用 | 明确路由时为零 | 取决于证据质量 | 通常无 | 小至中 | **第一兜底** |

### 方案 A 的价值

现有 `model.Model.Endpoints` 已经是可编辑的结构化声明。

`model/model_patch.go` 中 `PatchableModelFields` 包含 `endpoints`。

`controller/model_meta_patch.go:226-255` 的 `/api/models/schema` 也已经发布格式。

无需新增字段即可表达：

```json
{
  "openai": "/v1/chat/completions",
  "anthropic": "/v1/messages",
  "openai-response": "/v1/responses"
}
```

同一模型可以声明多个操作。

### 方案 B 的限制

若新增如下规则：

```go
if strings.Contains(name, "embed") {
    return embeddings
}
```

短期可以覆盖一部分模型，长期会不断积累品牌名、别名和版本例外。

同一问题已经出现在前端 `PROFILE_BY_NAME` 与 `apiCategoryOf`。

移到后端仍然不能提高事实准确性。

建议保留少量名称规则用于 `gaps` 的候选推荐，禁止单独作为新 Chat 契约的公开依据。

### 方案 C 的限制

当前已经有 `apiduo_model_contracts.template`。

再新增 `models.operation_contracts` 字段，容易产生两个争夺优先级的绑定来源。

若未来需要每模型、每操作独立存储多个 Delta，则确实需要扩充存储。

现在生产只存在 14 项模板投影，尚未证明这种复杂度有足够收益。

### 方案 D 的限制

`model/ability.go:18-40` 的 `AbilityWithChannel` 提供：

```text
group
model
channel_id
enabled
priority
weight
channel_type
```

其中没有普通 OpenAI-compatible 渠道逐模型的实际能力声明。

`model/channel_constraint.go:169-200` 对普通渠道的请求路径过滤也大多直接放行。

因此普通渠道能被选中，仍然不能证明被选模型能够正确执行目标操作。

历史日志更不能作为实时契约依据。

建议 D 只使用已有的明确路由配置与确定性协议证据。

---

## 2.4 推荐的统一关联设计

增加一个自有文件。

```text
model/apiduo_contract_candidates.go
```

负责整理模型声明和渠道证据。

`pkg/modelregistry` 继续负责模板约束和投影，保持与 GORM、渠道缓存、管理 API 解耦。

### 证据结构

```go
type ContractCandidate struct {
    Operation    string
    TemplateID   string
    EndpointType string
    Evidence     string
    ProtocolMode string
    Route        modelregistry.Route
    Publishable  bool
    Diagnostics  []modelregistry.Diagnostic
}
```

```go
type ContractEndpointEvidence struct {
    DeclaredEndpoints map[string]modelregistry.Route
    SupportedTypes    []string
    ConfiguredRoutes  []ContractRouteEvidence
    ChannelTypes      []int
}
```

```go
type ContractRouteEvidence struct {
    EndpointType string
    IncomingPath string
    Native       bool
    Converter    string
}
```

这些结构只在进程内使用，不落数据库。

公开响应不包含渠道 ID、渠道名称、上游地址或转换器配置原文。

### 建议证据级别

| evidence | 来源 | 公开行为 |
|---|---|---|
| `explicit` | 已保存模板引用 | 展示人工配置 |
| `declared` | 当前模型声明准确路径 | 展示模型声明 |
| `configured` | 真实入站路由匹配 | 展示配置支持 |
| `inferred` | 渠道或历史兼容规则 | 按有限白名单发布，或仅做建议 |
| `unknown` | 无法分类 | 不生成契约 |
| `conflict` | 声明与已知配置冲突 | 管理端提示，禁止错误示例 |

首版暂不使用 `verified`。

没有独立的运行验证记录和验证版本时，不应把推导结果标成已验证。

## 2.5 控制定价快照的改动范围

当前 `updatePricing` 已经持有构建关联证据需要的大部分输入。

```go
enableAbilities
advancedCustomConfigs
metaMap
pricingMap
```

优先直接传递这些输入。

建议在 `model/pricing.go` 的 `APIDUO:plaza-pricing-publish` 既有标记块内修改调用。

```go
evidence := buildContractEvidence(
    enableAbilities,
    advancedCustomConfigs,
)

attachModelContracts(pricingMap, metaMap, evidence)
```

通过现有 `pricingSnapshot` 保存只读、已经清除敏感内容的证据索引。

```go
type pricingSnapshot struct {
    // 已有字段
    contracts map[string]ContractEndpointEvidence
}
```

建议新增以下函数。

```go
func buildContractEvidence(
    abilities []AbilityWithChannel,
    configs map[int]*dto.AdvancedCustomConfig,
) map[string]ContractEndpointEvidence
```

```go
func ContractEvidenceFor(
    modelName string,
) ContractEndpointEvidence
```

`ContractEvidenceFor` 通过已发布的快照读取，供管理端 GET、preview、gaps 使用。

构建快照与读取快照的调用路径必须分开。

这是当前架构中的重要锁约束。

`model/pricing.go:104-119` 和 `model/pricing_refresh.go:6-15` 已经在进入 `updatePricing` 时持有定价和端点锁。

因此 `attachModelContracts` 内禁止调用：

```text
GetPricing()
GetModelSupportEndpointTypes()
GetModelCatalog()
RefreshPricing()
ContractEvidenceFor()
```

构建阶段只使用传入参数。

不要新增逐模型渠道查询、模型查询、日志查询。

原有导出函数可保留兼容包装。

```go
func AttachModelContracts(
    entries []Pricing,
    metaMap map[string]*Model,
)
```

它可以使用空渠道证据走兼容逻辑，避免破坏当前外部测试和调用点。

## 2.6 标准路径映射与证据优先级

`common/endpoint_defaults.go` 已经拥有主要默认路径。

`pkg/endpoint/registry.go` 已经拥有无模型名端点的注册信息。

建议在测试中对所有具备默认路径的新模板做一致性检查。

```go
info, ok := common.GetDefaultEndpointInfo(endpointType)
```

要求标准模板的 method 和 path 与仓库默认入口一致。

运行期的路径解析遵循以下顺序。

1. 读取当前模型自己的 `models.endpoints`。
2. 解析字符串和 `{path,method}` 对象两种已有格式。
3. 兼容历史数组，使用已知标准默认路径。
4. 查找匹配当前模型和当前入站路径的高级渠道路由。
5. 结合现有默认端点映射补齐缺失信息。
6. 处理已保存契约、别名、任务型入口等特殊情况。
7. 对未知路径返回诊断，禁止套用其他模型的全局自定义路径。

特别注意 `model/pricing.go:333-379`。

当前 `supportedEndpointMap` 按端点类型构造共享 Map，同一个 key 出现冲突时保留按模型名排序的第一个路径。

所以新契约消费链路绝不能从全局 `supported_endpoint[type]` 反推每个模型自己的真实路径。

### 对自定义路径的处理

假设存在：

```json
{
  "openai": "/custom/chat"
}
```

该声明只能证明运营人员配置了一个路径。

它无法独立证明 Gin 已注册 `/custom/chat` 或该路径接受 Chat DTO。

建议规则如下。

- 已知标准路径直接匹配。
- 已知且经过验证的北向兼容别名映射回对应操作。
- 普通自定义路径要求额外的路由与请求形状依据。
- 不把渠道 `UpstreamPath` 当作公开客户端路径。
- 证据不足时只展示端点信息和未确认状态。

首版不引入通用 URL 模板语言。

## 2.7 每种操作的自动推导规则

| 操作 | 可自动发布依据 | 不充分依据 |
|---|---|---|
| `images.generate` | 保留现有 `image-generation` 推导，增加明确图片路由支持 | 仅 `vision` |
| `video.ark.create` | 当前模型声明 Ark `/contents/generations/tasks` 路径 | 单独 `openai-video` |
| `audio.speech` | 已保存明确模板 | `audio` 输入或输出 |
| `tools.search` | `pkg/endpoint` 固定路由名与对应端点 | 名字包含 search |
| `tools.fetch` | `pkg/endpoint` 固定路由名与对应端点 | 名字包含 fetch |
| `chat.completions` | 明确标准 Chat 声明或匹配的 Chat 入站路由 | 孤立 `openai` |
| `messages.create` | 严格 Anthropic 入口证据 | 任意普通 OpenAI 渠道 |
| `responses.create` | 明确 Responses 声明、具体 Responses 路由或专用响应渠道 | `openai`、`openai-response-compact` |
| `gemini.generate` | 明确生成路径或匹配的原生生成路由 | 单独 Gemini 渠道标签 |
| `embeddings.create` | 声明 `/v1/embeddings`、匹配该路由，或能力与已知兼容供给共同确认 | 名字含 embedding |
| `rerank` | 明确 `/v1/rerank` 路由或已确认的 Rerank 专用供给 | 名字含 rerank、单独 Jina 标签 |

Jina 尤其值得单独说明。

`relay/channel/jina/adaptor.go:46-51` 同时处理 Rerank 和 Embeddings。

而 `common/endpoint_type.go` 对 Jina 渠道统一返回 `jina-rerank`。

所以即便是已有的专用端点枚举，也存在渠道粒度过粗的问题。

## 2.8 `ContractEndpointTypes` 与 `ContractDerivationTypes`

保留 `ContractEndpointTypes` 的当前职责。

```go
func (m *Model) ContractEndpointTypes(
    supported []constant.EndpointType,
) []string
```

继续返回声明端点与缓存端点的排序去重并集。

它适合：

- 管理端展示。
- 兼容现有 API。
- 显式契约的 `endpoint_type` 匹配。
- 操作候选的输入集合。

保留 `ContractDerivationTypes` 现有 Ark 视频筛选。

```go
func (m *Model) ContractDerivationTypes(
    types []string,
) []string
```

在新增候选函数中执行更完整的模型级判断。

```go
func (m *Model) ContractCandidates(
    evidence ContractEndpointEvidence,
) []ContractCandidate
```

这样可以避免把所有业务规则塞进字符串数组过滤函数。

建议处理顺序：

```text
ContractEndpointTypes
    ↓
ContractDerivationTypes
    ↓
解析当前模型的端点路径
    ↓
识别固定路由、显式声明和高级渠道入站路由
    ↓
排除与 kind / 模态 / 能力明确冲突的推导
    ↓
得到可发布 operation 集合和待确认候选
```

`kind=tool`、`kind=file` 默认不能推导 Chat。

`capabilities` 明确含 `embeddings`，且没有独立 Chat 证据时，也不推导 Chat。

仅支持图片输出的传统图片模型不能因默认 `openai` 标签自动获得 Chat 文档。

## 2.9 多操作推导与顺序

当前 `pkg/modelregistry/registry.go` 有两份 operation 顺序列表。

- `loadTemplates`
- `allTemplates`

需要合并成一份稳定顺序。

```go
var operationOrder = []string{
    "images.generate",
    "video.ark.create",
    "audio.speech",
    "tools.search",
    "tools.fetch",
    "embeddings.create",
    "rerank",
    "messages.create",
    "gemini.generate",
    "responses.create",
    "chat.completions",
}
```

顺序设计有三个目标。

- 现有四项的相对顺序保持稳定。
- 专用操作优先于通用 Chat。
- 新增操作必须显式注册优先级。

当前使用 `slices.Index` 排序时，未登记操作会得到 `-1`。

新增模板后不应让遗漏登记的操作意外跑到优先级第一。

建议在启动加载时验证所有 operation 均已登记，否则明确失败。

增加以下函数。

```go
func DeriveTemplates(
    endpointTypes []string,
) []Template
```

它只接受已经在模型层筛选完成的可推导端点。

```go
func DeriveTemplate(
    endpointTypes []string,
) (Template, bool)
```

保留为 `DeriveTemplates` 的首项兼容包装。

`Template.MatchingEndpoint` 继续负责单个模板与类型集合相交。

模型用途、渠道证据、路径冲突判断不进入该函数。

### 必须覆盖的多操作案例

| 输入 | 正确投影 |
|---|---|
| 明确声明 Chat 和 Images | `images.generate`、`chat.completions` |
| 只有图片证据，额外带默认 `openai` | `images.generate` |
| 明确声明 Chat 和 Anthropic | `messages.create`、`chat.completions`，Messages 还需满足覆盖政策 |
| 明确声明 Gemini 和 Chat | `gemini.generate`、`chat.completions` |
| 只有 Responses 专用入口 | `responses.create` |
| 明确声明 Embeddings，渠道默认返回 `openai` | `embeddings.create` |
| 明确声明 Rerank，渠道默认返回 `openai` | `rerank` |
| Ark 路径 | `video.ark.create` |
| Sora `/v1/videos` | 不推导 Ark |
| 无端点的普通未知模型 | 无契约，进入待确认列表 |

这里必须同时支持真实的 Chat + Image 双操作，以及图片模型的默认 OpenAI 标签误判保护。

---

## 2.10 解决当前单行契约与多操作的关系

当前表结构：

```text
apiduo_model_contracts
    model_id UNIQUE
    template
    delta
    revision
    deleted_at
```

`model/apiduo_model_contract.go:319-354` 当前管理端读取只返回一个模板。

`model/apiduo_model_contract.go:397-409` 当前定价投影遇到显式契约或继承契约后直接 `continue`。

因此真实多操作支持需要处理一个关键场景。

```text
模型原本同时拥有 Chat 和 Images
        ↓
管理员只为 Images 配置 n.max=4
        ↓
Chat 契约是否消失
```

**推荐保留现有单行存储，采用一个显式覆盖加多个推导操作的过渡设计。**

### 兼容规则

1. 本地显式契约优先于继承契约。
2. 已保存契约固定模板版本。
3. 没有明确多操作证据时，保留旧版显式契约独占行为。
4. 当精确模型拥有明确的多操作声明，且包含已保存契约所属操作时，显式覆盖只替换该操作。
5. 其他经过明确声明的操作继续使用零 Delta 推导。
6. 同一个 operation 最多返回一次。
7. 别名拥有本地契约时，继续整体替换主模型继承的覆盖。
8. 别名补充的其他操作必须来自别名自身的明确操作声明。
9. 不因普通渠道新增弱标签而自动扩大已有显式契约范围。

示例：

```json
{
  "endpoints": {
    "openai": "/v1/chat/completions",
    "image-generation": "/v1/images/generations"
  }
}
```

保存：

```json
{
  "expected_revision": 0,
  "template": "images.generate@1",
  "delta": {
    "params": {
      "n": {"max": 4}
    }
  }
}
```

预期：

```json
[
  {
    "operation": "images.generate",
    "source": "contract",
    "template_id": "images.generate@1"
  },
  {
    "operation": "chat.completions",
    "source": "template",
    "template_id": "chat.completions@1"
  }
]
```

### 明确当前过渡设计的限制

一个模型仍然只能保存一份人工 Delta。

如果同时要求：

```text
images.generate.n.max = 4
chat.completions.temperature.max = 1.2
```

当前表不能独立维护两份覆盖。

管理端必须告知用户替换后会影响哪个已保存契约，要求明确确认。

不允许后台 Agent 通过连续两次 PUT 假装保存了两份 Delta。

等实际出现多操作独立覆盖需求，再设计复合唯一键或独立操作覆盖表。

## 2.11 管理 API 的兼容扩展

保留现有 `ContractView` 全部字段。

增加以下字段。

```go
type ContractView struct {
    // 原字段不变
    Operations  []modelregistry.ContractSummary `json:"operations,omitempty"`
    Candidates  []ContractCandidateView         `json:"candidates,omitempty"`
    Diagnostics []modelregistry.Diagnostic      `json:"diagnostics,omitempty"`
}
```

旧字段 `template_id`、`effective`、`json_schema`、`example` 继续代表当前主选择项。

增加可选查询：

```http
GET /api/apiduo/model-contracts?model_id=42&operation=chat.completions
```

新参数只用于选择读取视图。

不新增写路由，不更改现有 `PUT`、`DELETE` 的版本行为。

`GET /api/apiduo/model-contracts?model_id=42` 继续优先返回：

```text
本地契约 → 主模型继承契约 → 排序后的首个可推导操作
```

查询指定 operation 时，`contract` 仍然应准确反映本模型已保存的那一行。

额外给出：

```json
{
  "selected_operation": "chat.completions",
  "override_operation": "images.generate",
  "can_save_independently": false
}
```

防止编辑器把另一个 operation 的 Delta 套进当前模板。

## 2.12 101 个现有模型升级后的结果

现有生产事实如下。

```text
可售模型                         101
models.endpoints 已明确填写         0
当前图片契约                       13
当前搜索契约                        1
当前 Chat 契约                      0
```

建议分两步上线。

### 第一步：代码上线，不执行生产回填

预期行为：

| 操作 | 预期 |
|---|---|
| 图片 | 原 13 个继续存在 |
| 搜索 | 原 1 个继续存在 |
| Fetch | 固定路由匹配后应增加 1 个 |
| Chat | 只发布有明确渠道路由证据的部分 |
| Messages | 已有 2 个类型候选，需核对真实供给 |
| Responses | 已有 3 个类型候选，需核对真实供给 |
| Gemini | 已有 3 个类型候选，需排除非生成用途 |
| Embeddings | 已有明确路由证据才发布 |
| Rerank | 已有明确路由证据才发布 |

旧 14 项的兼容性是硬性验收指标。

只要固定 Fetch 的生产记录确实对应 `deepseek-fetch`，无其他冲突，新增后应有至少 15 项操作投影。

不能仅根据已有统计承诺升级后必然出现 94 个 Chat 契约。

### 第二步：批量补齐明确的操作声明

将 101 个模型按实际用途划分为：

```text
普通对话
推理对话
多模态对话
图片生成
视频生成
语音生成
向量
重排
固定工具
待确认
```

对已经确认的对话模型批量设置：

```json
{
  "model_names": ["demo-chat-a", "demo-chat-b"],
  "dry_run": true,
  "patch": {
    "endpoints": {
      "openai": "/v1/chat/completions"
    }
  }
}
```

需要多个协议的单独成组。

```json
{
  "model_names": ["demo-dual-a", "demo-dual-b"],
  "dry_run": true,
  "patch": {
    "endpoints": {
      "openai": "/v1/chat/completions",
      "anthropic": "/v1/messages"
    }
  }
}
```

目前所有生产模型的 `endpoints` 为空，首次补齐具有较低的数据合并成本。

今后 `endpoints` 已存在内容时，必须做完整对象合并和差异预览。

`model/model_patch.go` 当前对 `endpoints` 是整列替换，没有深度合并功能。

不能使用同一份批量补丁覆盖不同模型原有的自定义路径。

---

# 3. `/v1/messages` 覆盖政策

## 3.1 Chat 确实应当包含 Messages

从用户角度，以下四个入口都可以用于对话。

```text
POST /v1/chat/completions
POST /v1/messages
POST /v1/responses
POST /v1beta/models/{model}:generateContent
```

从契约角度，它们拥有四种不同的请求形状。

```text
对话能力
├── chat.completions
│   └── model + messages
├── messages.create
│   └── model + messages + max_tokens + system?
├── responses.create
│   └── model + input + instructions?
└── gemini.generate
    └── path.model + contents + generationConfig?
```

同一个模型可以实现其中一个或多个操作。

广场可以把它们归入「对话」类别，但不能合并参数表。

## 3.2 当前真实的 OpenAI 转换路径

`relay/channel/openai/adaptor.go:62-95` 已经实现：

```go
func (a *Adaptor) ConvertClaudeRequest(
    c *gin.Context,
    info *relaycommon.RelayInfo,
    request *dto.ClaudeRequest,
) (any, error)
```

内部调用：

```go
service.ConvertRequest(
    c,
    info,
    types.RelayFormatOpenAI,
    request,
)
```

`relay/channel/openai/adaptor.go:183-186` 对 Claude 和 Gemini 格式还会构造 `/v1/chat/completions` 上游 URL。

实际转换链路包括：

```text
/v1/messages
    ↓
RelayFormatClaude
    ↓
ClaudeHelper
    ↓
ConvertClaudeRequest
    ↓
ClaudeMessagesRequestToOpenAIChat
    ↓
ConvertOpenAIRequest
    ↓
OpenAI-compatible upstream
```

另有通过 Responses 进行转发的情况。

`relay/claude_handler.go:77-100` 根据全局策略、透传设置和 `ShouldChatCompletionsUseResponsesGlobal` 选择不同分支。

不能只核对一个转换器。

## 3.3 字段保真度

仓库实际转换实现位于：

```text
relaykit/relayconvert/internal/claude_messages/
    to_oai_chat_req.go
    to_oai_responses_req.go
```

不是旧架构中的 `relay/converter/`。

| Messages 字段 | 转 Chat | 转 Responses | 公开策略 |
|---|---|---|---|
| `model` | 映射 | 映射 | 基础字段 |
| `messages` | 转换消息结构 | 转换 input items | 基础字段 |
| `max_tokens` | 转 max_tokens，后续可能再转换 | 转 max_output_tokens | 按协议限制 |
| `system` | 转 system 消息 | 转 instructions | 仅公开普通文本子集 |
| `temperature` | 复制，后续可能移除 | 复制，后续可能移除 | 条件支持 |
| `top_p` | 复制 | 复制 | 条件支持 |
| `top_k` | 当前转换器会复制 | 当前构造逻辑没有等价映射 | 暂不公开 |
| `stop_sequences` | 转 stop | 需单独核实目标行为 | 保守处理 |
| `tools` | 转 function tools | 转 Responses tools | 仅确认后公开 |
| `thinking` | 经 reasoning 意图转换 | 经 reasoning 意图转换 | 不承诺原生等价 |
| `cache_control` | 部分路径保留或处理 | 依目标处理 | 不公开通用承诺 |
| `tool_choice` | 需按转换器核实 | 有专门映射 | 暂不公开 |

具体证据：

- `to_oai_chat_req.go:29-45` 复制温度、最大 token、TopP、TopK 和 Stream。
- `to_oai_chat_req.go:46-95` 解析和重新渲染推理意图。
- `to_oai_chat_req.go:98-117` 转换 Stop 和 Tools。
- `to_oai_chat_req.go:119-155` 转换 System。
- `to_oai_responses_req.go:18-79` 重新构造 Responses 请求和最大输出字段。
- `relay/channel/openai/adaptor.go:422-443` 根据映射后的模型和推理级别删除部分采样字段。

因此不能笼统说 `top_k` 和 `thinking` 一定丢失。

更准确的判断是，字段可能被转换、忽略、清除或失去原有语义，具体取决于目标协议和最终 adaptor。

## 3.4 首发选择严格模式

| 策略 | 覆盖条件 | 优点 | 风险 |
|---|---|---|---|
| Strict | 已有 Anthropic 北向端点证据，且通过供给核对 | 文档可信 | 覆盖数量较少 |
| Lenient | 所有 Chat 模型默认具备 Messages | 覆盖多 | 混合渠道、透传、字段损失容易导致错误承诺 |
| Explicit converted | 管理员明确声明兼容 Messages，并完成转换条件检查 | 可逐渐扩展 | 需要额外运营验证 |

**第一轮发布 Strict。**

推荐条件：

```text
具有 anthropic 北向入口证据
AND 模型用途允许消息生成
AND 已知渠道没有明确拒绝该协议
AND 没有与当前路径直接冲突的配置
```

允许证据来源包括：

- 明确的 Anthropic 专用渠道。
- 匹配 `/v1/messages` 的 Advanced Custom 入站路由。
- 确认支持该入口的协议配置。
- 经运营确认的专用声明，且实际供给与声明一致。

`ChannelTypeNewAPI`、`ChannelTypeSub2API` 返回多个协议类型，应作为多协议候选继续核对。

不能仅凭它们返回 `anthropic` 就标注 `native`。

## 3.5 区分原生与转换

公开契约增加 `protocol_mode`。

```text
native
converted
mixed
unknown
```

| 值 | 含义 |
|---|---|
| `native` | 已知适用供给均不需要跨协议转换 |
| `converted` | 已知适用供给均依赖协议转换 |
| `mixed` | 同一模型存在多种协议实现方式 |
| `unknown` | 当前信息不足以判断 |

已有可直接复用的依据：

```go
func (r AdvancedCustomRoute) IsNative() bool
```

位于 `relaykit/dto/channel_settings.go:298-305`。

该函数只能说明配置中的 converter 情况。

如果全局请求改写、插件处理或其他策略可能改变实际执行方式，应降级为 `unknown` 或 `mixed`。

示例：

```json
{
  "template_id": "messages.create@1",
  "operation": "messages.create",
  "endpoint_type": "anthropic",
  "method": "POST",
  "path": "/v1/messages",
  "source": "template",
  "evidence": "configured",
  "protocol_mode": "converted",
  "conditional": ["temperature", "top_p"]
}
```

`source` 继续表示模板来自显式契约、别名还是自动推导。

`protocol_mode` 表示实际协议处理方式。

不能复用同一个字段混合这两个概念。

## 3.6 扩大 Messages 覆盖前的验收条件

Lenient 模式至少需要满足：

1. 标准文本请求经过目标转换器成功。
2. 多轮对话中的 role 顺序保持正确。
3. `system` 普通文本正确传递。
4. 非流式响应可以还原 Anthropic Messages 信封。
5. 流式事件顺序和终止状态正确。
6. 工具调用与工具结果往返转换正确。
7. 明确哪些推理、缓存、采样控制字段不保证保真。
8. 透传模式不会把 Claude Body 直接发送给仅接受 OpenAI Chat 的上游。
9. 重试候选中的其他渠道也能兑现声明。
10. 存在协议级失败时不会被静默降级为无条件支持。

测试优先使用本地 mock upstream 和现有转换测试框架。

无需为增加文档覆盖而请求生产模型。

---

# 4. 新模型配置成本与能力派生

## 4.1 新增模型理想工作流

模板完成后，普通新模型的配置成本可以压缩到以下程度。

| 工作 | 标准模型 | 特殊模型 |
|---|---:|---:|
| 渠道已有可售能力 | 必须 | 必须 |
| 创建精确模型行 | 0 或 1 次 | 0 或 1 次 |
| 设置北向操作与元数据 | 1 次，可与创建合并 | 1 次 |
| 契约预览 | 可选读取 | 建议 1 次 |
| 保存 Delta | **0 次** | 通常 1 次 |
| 设置或确认价格 | 独立一次，已有价格时无需修改 | 独立处理 |
| 手写参数表 | 0 | 0 |
| 手写示例代码 | 0 | 0 |

这就是提前准备模板最大的实际收益。

模板随代码版本维护，模型上架只需要补充事实和例外。

## 4.2 普通 Chat 模型一次完成

复用现有接口：

```http
POST /api/models/upsert
```

示意请求：

```json
{
  "model_name": "demo-chat",
  "create_if_missing": true,
  "patch": {
    "status": 1,
    "kind": "model",
    "description": "General-purpose conversational model.",
    "endpoints": {
      "openai": "/v1/chat/completions"
    },
    "input_modalities": ["text"],
    "output_modalities": ["text"],
    "capabilities": [
      "streaming",
      "function_calling",
      "system_prompt"
    ],
    "context_length": 131072,
    "max_output_tokens": 8192,
    "license": "closed"
  }
}
```

以上模型及数值均为示意数据。

由系统自动产生：

```text
chat.completions@1
    model                       必填
    messages                    必填
    max_tokens                  可选，最大 8192
    temperature                 条件支持
    top_p                       条件支持
    stream                      可选
    tools                       可选
```

不生成：

```text
reasoning_effort
response_format
max_completion_tokens
```

前提是该模型没有其他确认过的输出参数形状，采用传统 Chat 文档子集。

无需调用：

```http
PUT /api/apiduo/model-contracts/:modelId
```

此时 `contract:null` 是正常结果。

`contract:null` 与 `effective:null` 需要在管理界面明确区分。

## 4.3 其他新模型所需的最小声明

### Embedding

```json
{
  "model_name": "demo-embedding",
  "create_if_missing": true,
  "patch": {
    "status": 1,
    "kind": "model",
    "endpoints": {
      "embeddings": "/v1/embeddings"
    },
    "input_modalities": ["text"],
    "capabilities": ["embeddings"]
  }
}
```

自动推导 `embeddings.create@1`。

当前 `allowedModelModalities` 没有 `vector`。

因此不要填写 `output_modalities:["vector"]`，也不要用 `text` 代替向量输出。

### Rerank

```json
{
  "model_name": "demo-rerank",
  "create_if_missing": true,
  "patch": {
    "status": 1,
    "kind": "model",
    "endpoints": {
      "jina-rerank": "/v1/rerank"
    },
    "input_modalities": ["text"]
  }
}
```

`allowedModelCapabilities` 当前没有 `rerank` 枚举。

依靠端点声明即可，不需要先扩展能力词表。

### 多协议对话模型

```json
{
  "model_name": "demo-multimodal",
  "create_if_missing": true,
  "patch": {
    "status": 1,
    "kind": "model",
    "endpoints": {
      "openai": "/v1/chat/completions",
      "anthropic": "/v1/messages"
    },
    "input_modalities": ["text", "image"],
    "output_modalities": ["text"],
    "capabilities": [
      "vision",
      "streaming",
      "function_calling",
      "system_prompt"
    ]
  }
}
```

经过真实入口证据核对后，可同时生成 Chat 和 Messages 文档。

其中 `vision` 表示理解图片的能力。

不能据此推导 `/v1/images/generations`。

## 4.4 已有模型主档字段如何参与收紧

`model/model_meta.go:41-80,268-318` 已有下列字段和枚举。

```text
context_length
max_output_tokens
input_modalities
output_modalities
capabilities
kind
license
release_date
alias_of
endpoints
```

当前允许的 `capabilities`：

```text
function_calling
streaming
vision
json_mode
structured_output
reasoning
system_prompt
web_search
code_interpreter
caching
embeddings
```

建议生成如下映射。

| 模型事实 | 影响操作 | 派生结果 |
|---|---|---|
| `function_calling` | Chat、Messages、Responses、Gemini | 允许展示各协议 `tools` |
| `reasoning` | Chat | 允许进一步判断 `reasoning_effort` |
| `streaming` | 三种 Body 流式协议、Gemini | 开放流式参数或流式路径 |
| `json_mode` | Chat | 可显示受限 `response_format` |
| `structured_output` | Chat、Responses | 首版显示能力标签，暂不生成完整 schema 参数 |
| `vision` | 对话模型 | 增加多模态输入提示 |
| `system_prompt` | Messages、Responses、Chat | 显示对应系统指令形态 |
| `embeddings` | Embeddings | 操作分类的强辅助证据 |
| `input_modalities:image` | 对话、图片等 | 表示能接收图片，不单独决定操作 |
| `output_modalities:image` | Images 等 | 支持图片生成分类，仍需协议证据 |
| `context_length` | 对话 | 显示上下文容量 |
| `max_output_tokens` | 对话 | 收紧相应最大输出字段 |
| `kind:tool` | Tools | 排除普通 Chat 推导 |
| `kind:file` | 文件入口 | 不推导模型生成操作 |
| `license`、`vendor_id`、`release_date` | 无 | 仅用于目录信息 |
| `tags` | 无直接影响 | 仅用于推荐和人工分类 |

## 4.5 必须采用三态能力语义

生产数据中：

```text
capabilities        23 / 101
input/output        74 / 101
context_length      22 / 101
max_output_tokens    0 / 101
```

因此不能使用简单的二值判断。

```go
if !hasCapability("function_calling") {
    forbidTools()
}
```

已填写 `capabilities` 的模型也未必完成了所有能力登记。

建议内部使用：

```go
type Availability uint8

const (
    AvailabilityUnknown Availability = iota
    AvailabilitySupported
    AvailabilityUnsupported
)
```

| 状态 | 含义 | 公开参数表 | 管理预览 |
|---|---|---|---|
| `supported` | 明确支持 | 展示 | 展示依据 |
| `unsupported` | 已知不支持 | 移除 | 显示原因 |
| `unknown` | 未确认 | 按参数风险分级处理 | 提示补全 |

缺少能力词条默认是 `unknown`。

当前元数据没有提供明确的 `false` 能力集合和完整性标志。

不能把部分 CSV 列表自动解释为完整否定声明。

### 公开展示政策

| 参数类别 | 未知时默认行为 |
|---|---|
| 协议必填项 | 保留 |
| 基础采样参数 | 可保留，标记条件支持 |
| 输出 token 参数 | 展示一种推荐调用形状，或标记待确认 |
| 流式 | 无明确依据时不生成流式示例 |
| `tools` | 暂不展示，允许运营确认 |
| `reasoning_effort` | 暂不展示 |
| `response_format` | 暂不展示 |
| 模态扩展 | 暂不生成具体多模态示例 |
| 供应商特殊字段 | 仅显式声明 |

未展示字段不能被实际 relay 自动拒绝。

缺少数据时前端应显示：

> 仅列出已登记的常用参数，其他能力尚未确认。

通过该机制，可以在 23% 的能力填充率下安全上线，而不需要等待所有运营数据补齐。

## 4.6 Registry 与模型层的职责

建议新增：

```text
pkg/modelregistry/facts.go
pkg/modelregistry/narrow.go
model/apiduo_contract_facts.go
```

纯 Registry 输入结构：

```go
type ModelFacts struct {
    Kind             string
    Capabilities     []string
    InputModalities  []string
    OutputModalities []string
    ContextLength    int
    MaxOutputTokens  int
    TokenShape       string
    ParameterSupport map[string]Availability
    AllowedEnums     map[string][]any
}
```

模型层负责转换：

```go
func contractModelFacts(
    m *Model,
    candidate ContractCandidate,
) modelregistry.ModelFacts
```

Registry 增加模型专用解析入口：

```go
func ResolveForModel(
    tpl Template,
    delta Delta,
    facts ModelFacts,
) (
    *Effective,
    []Issue,
    []Diagnostic,
)
```

已有 `Resolve(tpl, delta)` 保留，继续用于：

- 模板加载。
- 原始模板预览。
- 通用 Delta 校验。
- 与模型事实无关的测试。
- 现有四种模板兼容路径。

模型事实不由 `gaps` 临时生成并保存。

`gaps` 是发现和解释缺口的管理接口，不能成为正常读取正确性的前置条件。

## 4.7 合并顺序

建议采用以下顺序。

```text
已注册模板
    ↓
检查模型和操作是否存在明确冲突
    ↓
整理参数的 supported / unsupported / unknown
    ↓
选择输出参数形状
    ↓
将模型数值限制与平台上限取交集
    ↓
校验并合并人工 Delta
    ↓
重新校验必填、默认值、枚举、互斥关系
    ↓
生成 Effective
    ↓
生成 Schema、Example、Summary、MCP 预览
```

数值约束遵循：

```text
effective_min = max(template_min, model_min, delta_min)
effective_max = min(template_max, model_max, delta_max)
```

缺失约束不参与取值。

枚举遵循：

```text
effective_enum = template_enum ∩ model_enum ∩ delta_enum
```

未声明的枚举集合视为未知。

明确声明的空交集必须报错。

实现时不直接修改 `ListTemplates()` 返回的嵌套 Map。

当前 `registry.go:137-138` 已经注明嵌套模板数据只读。

必须新建当前模型的参数 Map，必要时复制 Enum、Properties 和指针值。

避免一个模型的 `max_output_tokens=8192` 污染下一模型的模板。

## 4.8 Chat 两种输出参数的取舍

这是本轮最值得单独设计的细节之一。

现有源码已经提供：

```go
dto.GetOpenAIChatCapabilities(
    modelName,
    reasoningEffort,
)
```

位置：

```text
relaykit/dto/openai_request.go:322-384
```

返回：

```go
type OpenAIChatCapabilities struct {
    UseMaxCompletionTokens bool
    UseDeveloperRole       bool
    SupportsTemperature    bool
    SupportsTopP           bool
    SupportsLogProbs       bool
}
```

`relay/channel/openai/adaptor.go:422-443` 直接使用这些判断。

应当复用该能力判断，避免在 Registry 再写 GPT、O 系列名称正则。

但必须保持两个前提。

- 该函数使用映射后的上游模型名。
- 采样支持与最终 `reasoningEffort` 有关。

目录名和真实上游模型名不一致时，不能直接把目录名判断当成确定事实。

建议内部定义：

```text
legacy       → max_tokens
completion   → max_completion_tokens
unknown      → 未确认
```

| 证据 | 公开行为 |
|---|---|
| 确认使用 legacy | 只展示 `max_tokens` |
| 确认使用 completion | 只展示 `max_completion_tokens` |
| 普通 Chat，缺少进一步信息 | `max_tokens` 作为条件参数 |
| 已登记 reasoning，但映射未知 | 不自动认定只能使用 completion |
| 混合渠道，形状不同 | 只展示已确认的共同形状，或待确认 |
| 人工 Delta 明确指定一种形状 | 采用该形状，检查与路由事实冲突 |

Chat 的 `max_tokens` 和 `max_completion_tokens` 默认均可省略。

不要因为加入 Chat 模板就把其中一个强制设为必填。

不要同时生成两个字段的默认值。

当运营明确设置了其中之一必填或默认时，另一项应从最小示例中排除。

遇到两个字段同时必填、同时存在非空默认值时，返回 `PARAM_CONFLICT`。

## 4.9 能力收紧与人工 Delta 的关系

建议在现有 Delta 中增加一个可选、只允许收紧的字段。

```go
type Delta struct {
    Params map[string]ParamSpec `json:"params,omitempty"`
    Limits *Limits              `json:"limits,omitempty"`
    Async  *bool                `json:"async,omitempty"`
    Omit   []string             `json:"omit,omitempty"`
}
```

使用场景：

```json
{
  "omit": [
    "temperature",
    "top_p",
    "max_tokens"
  ],
  "params": {
    "max_completion_tokens": {
      "max": 8192
    },
    "reasoning_effort": {
      "enum": ["low", "medium", "high"]
    }
  }
}
```

这表示明确的模型例外。

规则如下。

1. `omit` 只能引用当前模板已声明的可选参数。
2. 禁止隐藏 `model`。
3. 禁止隐藏模板必填参数。
4. 禁止隐藏已被本次 Delta 设为必填的字段。
5. 同名参数不能同时出现在 `omit` 和 `params`。
6. `omit` 排序去重后再进行 canonical JSON 编码。
7. 参数总数上限按隐藏前计算，防止借此绕过 64 个参数上限。
8. 不允许用户通过 `omit` 清除已知网关限制。
9. `omit` 只作用于契约投影，不改变实际 relay 行为。

该扩展需要同时修改：

```text
pkg/modelregistry/spec.go
pkg/modelregistry/merge.go
web/src/features/models/api-contracts.ts
web/src/features/models/components/drawers/model-contract-delta.ts
web/src/features/models/components/drawers/model-contract-fields.tsx
```

**如果希望第一批改动更小，可以把 `omit` 延后到能力派生批次。**

它不应成为七个模板全部注册的前置依赖。

考虑回滚兼容，建议首发只允许七个新操作保存 `omit`，已有四个模板继续使用原 Delta 格式。

## 4.10 模型限制变更后的冲突

假设已保存：

```json
{
  "params": {
    "max_tokens": {
      "max": 8192,
      "default": 4096
    }
  }
}
```

后来模型主档修改为：

```json
{
  "max_output_tokens": 2048
}
```

最终默认值已经超过模型实际限制。

系统必须能够识别该冲突。

| 场景 | 行为 |
|---|---|
| 新契约 preview | `valid:false` |
| 新契约 PUT | HTTP 400，`MODEL_CONTRACT_INVALID` |
| 读取存量契约 | 保留原始 Delta，给出冲突诊断 |
| 广场 | 不发布矛盾默认值和不可执行示例 |
| gaps | 标记 `conflict`，建议调整 Delta |
| 自动写回数据库 | 禁止 |

当前 `row.resolve()` 在无模型上下文中执行。

需要增加：

```go
func (row ModelContract) resolveForModel(
    facts modelregistry.ModelFacts,
) (
    *modelregistry.Effective,
    modelregistry.Delta,
    []modelregistry.Diagnostic,
    error,
)
```

所有管理端与公开投影必须调用同一合并逻辑。

保存时使用事务内锁定的模型行重新计算，避免预览后元数据变化导致错误保存。

## 4.11 `context_length` 和 `max_output_tokens` 的边界

| 字段 | 正确用途 | 禁止操作 |
|---|---|---|
| `context_length` | 上下文容量展示 | 直接转成 `messages.max_items` |
| `context_length` | 说明输入输出共享上下文约束 | 直接转成 `prompt.max_chars` |
| `max_output_tokens` | 收紧相应输出 token 参数 | 作为请求默认值自动注入 |
| `max_output_tokens=0` | 未登记 | 宣称最大输出为零 |

上下文长度涉及 tokenizer、历史消息、工具 schema、多模态以及推理 token。

本轮不通过静态元数据生成动态 token 预算计算器。

## 4.12 回填接口与操作流程

继续复用：

```http
GET  /api/models/schema
POST /api/models/backfill
POST /api/models/upsert
POST /api/models/batch
PATCH /api/models/:id
```

`model/model_catalog.go` 的 `BackfillModelMeta` 已经保留：

- 从可售能力列表读取模型名。
- 跳过内部 `@` 路由名称。
- 保留命中的名称规则。
- 保留已软删除名称。
- 已存在的主档不重复创建。
- 新增后刷新定价。

当前生产主档已经完整，无需为了本轮升级重复执行 backfill。

新增模型时：

- 单模型优先 `upsert`。
- 大量缺失行使用 `backfill`。
- 相同分类模型分组后使用 `batch`。
- 不同能力、端点和限制分别使用独立补丁。

当前 `upsert` 新建时未传 `status` 会保持 0。

需要直接上架的模型应明确传 `status:1`。

`batch` 支持最多 200 项，且 `dry_run` 会真实执行事务内校验并回滚。

`upsert` 没有 `dry_run` 参数，不能复制 batch 的请求格式。

## 4.13 扩展 authoring gaps

当前 `controller/apiduo_model_contract.go:152-221` 只检查模型是否缺少保存契约或引用版本过旧。

它通过 `Select("id", "model_name", "endpoints")` 获取部分字段。

增加能力派生后，这三个字段不够。

建议增加查询模式：

```http
GET /api/apiduo/model-authoring/gaps?view=operations
```

旧请求保持当前语义。

新模式返回：

```json
{
  "model_id": 42,
  "model_name": "demo-chat",
  "operations": [
    {
      "operation": "chat.completions",
      "template_id": "chat.completions@1",
      "state": "derived",
      "evidence": "declared",
      "needs_delta": false
    }
  ],
  "gaps": [
    {
      "field": "max_output_tokens",
      "severity": "unknown",
      "hint": "Confirm the maximum output token count."
    }
  ]
}
```

建议状态：

| state | 含义 |
|---|---|
| `derived` | 自动推导成功，无需保存 |
| `explicit` | 已保存人工覆盖 |
| `inherited` | 有效别名继承 |
| `outdated` | 已保存模板存在更新版本 |
| `unclassified` | 无法判断模型用途 |
| `conflict` | 模型事实和契约冲突 |
| `missing_metadata` | 需要补齐主档或关键事实 |

重点是让 Agent 学会识别 `needs_delta:false`。

不鼓励为了清空 gaps 列表给所有模型写入 `{}`。

否则会人为固定模板版本，失去新版本模板自动覆盖的收益。

`guide` 和 `/api/models/schema` 应同步更新操作流程。

---

# 5. 消费端切换：让统一契约真正生效

## 5.1 当前广场 API 页的问题

`web/src/features/pricing/components/model-details-api.tsx` 存在两条独立的数据链。

```text
代码示例
    supported_endpoint_types
        ↓
    endpointMap
        ↓
    api-samples.ts
        ↓
    手写 sampleBody
```

```text
参数表
    model_name
        ↓
    PROFILE_BY_NAME
        ↓
    apiCategoryOf
        ↓
    五套静态参数数组
```

实际代码位置：

| 文件 | 位置 | 职责 |
|---|---|---|
| `model-details-api.tsx` | 63-118 | 端点选择与示例生成 |
| `model-details-api.tsx` | 186-267 | 参数表与 `Example` 徽章 |
| `model-details-api.tsx` | 271-305 | 默认值和范围显示 |
| `model-details-api.tsx` | 367-380 | API tab 组合 |
| `lib/mock-stats.ts` | 500-749 | 五套静态参数 |
| `lib/mock-stats.ts` | 759-784 | `apiCategoryOf` 和 `buildSupportedParameters` |
| `lib/api-samples.ts` | 12-54 | 按端点写死请求 Body |

当前切换端点只会改变代码示例。

参数表继续按模型名返回同一套数组。

例如一个模型同时拥有 Chat、Messages 与 Responses，当前页面无法准确展示三套参数。

这是本轮必须彻底消除的分叉。

## 5.2 继续使用 `/api/pricing.operation_contracts`

现有 `model.Pricing` 已经包含：

```go
OperationContracts []modelregistry.ContractSummary
    `json:"operation_contracts,omitempty"`
```

位置为 `model/pricing.go:62-65`。

前端 `usePricingData` 在构建模型时保留：

```ts
return {
  ...model,
  // 目录和定价补充字段
}
```

因此不需要额外网络请求。

首版只需要扩展 TypeScript 类型，并在 API tab 消费摘要。

建议新增自有类型文件：

```text
web/src/lib/operation-contracts.ts
```

示意：

```ts
export type OperationParam = {
  type:
    | 'string'
    | 'integer'
    | 'number'
    | 'boolean'
    | 'array'
    | 'object'
  item_type?: string
  required: boolean
  source: 'template' | 'override'
  min?: number
  max?: number
  min_chars?: number
  max_chars?: number
  min_items?: number
  max_items?: number
  enum?: unknown[]
  default?: unknown
  note?: string
  properties?: Record<string, OperationParam>
}
```

```ts
export type OperationContractSummary = {
  template_id: string
  operation: string
  title: string
  endpoint_type: string
  method: string
  path: string
  async: boolean
  model_selector?: 'body' | 'path' | 'none'
  response_kind?: string
  source: 'template' | 'contract' | 'alias'
  evidence?: 'explicit' | 'declared' | 'configured' | 'inferred'
  protocol_mode?: 'native' | 'converted' | 'mixed' | 'unknown'
  conditional?: string[]
  required: string[]
  params: Record<string, OperationParam>
  example: Record<string, unknown>
  stream_operation?: OperationRoute
  async_operation?: OperationRoute & {
    poll: OperationRoute
  }
}
```

在 `web/src/features/pricing/types.ts` 的 `PricingModel` 既有 `APIDUO:plaza` 块中增加：

```ts
operation_contracts?: OperationContractSummary[]
```

管理端 `api-contracts.ts` 与公共类型复用基础参数、Route 类型。

不要让 pricing feature 依赖 models feature 的管理员 API 实现。

## 5.3 前端统一消费模型

建议新增：

```text
web/src/features/pricing/lib/operation-docs.ts
```

定义：

```ts
export type OperationView = {
  key: string
  operation: string
  endpointType: string
  method: string
  path: string
  contract: OperationContractSummary
  canCopy: boolean
  warnings: string[]
}
```

对外集中提供：

```ts
export function operationViews(
  model: PricingModel
): OperationView[]

export function parameterRows(
  view: OperationView,
  locale: string
): OperationParameterRow[]

export function requestExample(
  view: OperationView,
  stream: boolean
): OperationRequestExample | undefined
```

核心要求：

```text
选中的 operation
    ├── Method + Path
    ├── 请求参数表
    ├── 默认值、范围、枚举
    ├── HTTP Body
    ├── cURL
    ├── Python
    ├── JavaScript
    ├── TypeScript
    └── 异步轮询地址 / 流式入口
```

所有内容共享同一个选择状态。

推荐复用现有 `CodeSamplesSection` 内的切换结构，将参数表移入当前操作的展示范围。

如果最终 JSX 超出合理维护范围，再将操作内容组合成自有组件。

不需要修改 `model-details.tsx` 的父级 API tab 注册方式。

### 选择键

当前前端以 `endpointType` 为选择键。

以后应该使用：

```text
operation
```

或：

```text
operation + execution variant
```

原因是同一个 endpoint type 未来可能对应不同模板。

典型例子就是 `openai-video` 下的 Ark 与 Sora。

切换语言不能重置选中的 operation。

切换模型后，如果此前 operation 不存在，则稳定回落到该模型的第一项。

## 5.4 有契约与无契约的展示政策

| 状态 | 参数表 | 示例 | 徽章 |
|---|---|---|---|
| 已保存契约 | 有效参数 | 有效 Example | `Configured` |
| 主模型继承 | 继承后有效参数 | 使用别名 | `Inherited` |
| 模型明确声明 | 自动收紧参数 | 有效 Example | `Declared` |
| 渠道路由确认 | 配置支持参数 | 有效 Example | `Configured route` |
| 兼容推导 | 已有有限文档 | 标记示例性质 | `Example` |
| 无契约 | 显示未声明 | 不生成虚构 Body | `Not documented` |
| 契约冲突 | 显示不可用原因 | 禁止复制错误请求 | `Needs review` |

建议随模型逐步撤销旧的 `Example` 徽章。

具体规则：

- 纯推断的协议文档保留 `Example`。
- 明确人工配置使用 `Configured`。
- 已声明的自动模板使用 `Declared`。
- 代码片段仍然标明是调用示例。
- 所有情况都不能宣称经过真实供应商运行验证，除非后续有相应验证记录。

### 无契约模型

页面显示：

> 当前模型尚未声明可用的调用参数。

可以列出已知北向端点名称。

只有确定得到合法目标路径时才展示路径。

保留鉴权与限流说明。

禁止以下回退：

```text
未知模型 → 默认 COMMON_CHAT_PARAMS
未知图片模型 → 默认 size=1024x1024
未知视频模型 → 默认 prompt + duration
自定义 POST 端点 → 默认 {model}
```

旧服务端不返回 `operation_contracts` 时，新前端应优雅进入该状态。

不能造成详情页崩溃。

## 5.5 替换 `api-samples.ts` 手写 Body

保留现有代码生成器的价值。

- 四种语言输出。
- 现有 Base URL 选择。
- cURL shell 参数转义。
- HTTP Method 白名单。
- HTTP/HTTPS 地址校验。
- 环境变量凭据占位。
- Anthropic 与 Gemini 的特殊 Header。

移除 `sampleBody` 对协议参数的独立定义。

建议保留函数名 `buildSample`，更新输入为：

```ts
type SampleContext = {
  baseUrl: string
  method: string
  path: string
  endpointType: string
  modelSelector: 'body' | 'path' | 'none'
  body?: Record<string, unknown>
  responseKind?: string
  stream?: boolean
}
```

请求体来源：

```ts
const body = contract.example
```

不再根据 `modelName` 和端点名称重新构造。

### 三种典型输出

**Chat**

```json
{
  "model": "demo-chat",
  "messages": [
    {"role":"user","content":"Say hello."}
  ]
}
```

**Messages**

```json
{
  "model": "demo-chat",
  "max_tokens": 1024,
  "messages": [
    {"role":"user","content":"Say hello."}
  ]
}
```

**Fetch**

```json
{
  "url": "https://example.com/"
}
```

当图片模型 Delta 包含：

```json
{
  "params": {
    "size": {
      "enum": ["768x768"],
      "default": "768x768"
    }
  }
}
```

四种语言示例必须统一显示 `768x768`。

### Python 示例生成需要额外处理

当前 `api-samples.ts` 将 JSON 直接嵌入：

```text
json.dumps(${data})
```

现有示例主要由字符串和数字组成。

契约开始允许布尔默认值和复杂数组后，直接嵌入 JSON 会产生 Python 无法识别的 `true`、`false` 和 `null`。

应改为发送可靠转义后的原始 JSON 字节，或使用 `json.loads` 解析嵌入的 JSON 文本。

测试必须包含：

```json
{
  "return_documents": false,
  "top_n": 1
}
```

还需要覆盖单双引号、反斜杠、换行、Unicode 和对象数组。

### 异步与二进制响应

对于 `async:true` 的模板：

- 示例使用摘要中的实际提交地址。
- 展示轮询路径。
- `{id}` 作为任务标识占位。
- 不假设每个异步协议返回相同的任务响应字段。

对于 `response_kind:audio`：

- cURL 可提供保存二进制响应的行为。
- Python 使用二进制读取方式。
- JavaScript/TypeScript 使用二进制响应处理。
- 不统一调用 `.text()` 或 UTF-8 解码。

方舟 `content:[]` 目前是既有模板明确允许的占位。

在获得真实内容项前，应展示「需要填写内容」提示，禁止把该占位作为可直接成功调用的示例。

## 5.6 API 参数表如何呈现

继续使用项目共享组件。

| 需求 | 复用组件 |
|---|---|
| 操作及语言切换 | `@/components/ui/tabs` |
| 参数表 | `@/components/data-table` 的 `StaticDataTable` |
| 代码高亮 | `@/components/ai-elements/code-block` |
| 复制 | `CodeBlockCopyButton` |
| 参数状态 | `Badge`、`StatusBadge` |
| 管理端提示 | `Alert` |
| 重置与覆盖确认 | `ConfirmDialog` |

这些组件已在现有 API 页和契约编辑面板中使用。

没有引入新 UI 库的必要。

参数行建议显示：

| 参数 | 类型 | 必填 | 默认 / 约束 | 说明 |
|---|---|---|---|---|
| `model` | string | 是 | 当前模型名 | 模型调用标识 |
| `messages` | object[] | 是 | 至少 1 项 | 按顺序排列的对话消息 |
| `max_tokens` | integer | 否 | 1–8192 | 最大输出 token 数 |
| `stream` | boolean | 否 | 未声明 | 是否使用流式响应 |
| `tools` | object[] | 否 | 至少 1 项 | 可调用的函数工具 |

展示要求：

- `false` 必须显示。
- `0` 必须显示。
- 空字符串应显示为 `""`。
- 数组及对象使用 JSON 序列化。
- 默认值、枚举与范围可以同时显示。
- 类型数组使用 `string[]`、`object[]`。
- 单层对象属性可以作为子行展示，使用 `generationConfig.maxOutputTokens`。
- 路径选择器独立标明「模型名位于 URL」。
- `none` 选择器禁止展示虚构的 Body `model` 行。
- 条件参数带有解释，不显示成无条件能力。

现有 `ParamRangeCell` 的优先返回逻辑会使默认值、区间、枚举中的部分信息无法同时显示。

建议由 `operation-docs.ts` 统一生成显示项，用现有表格单元格渲染。

## 5.7 国际化设计

现有模板的 `note` 是英文源字符串。

首版建议继续沿用这一约定。

内嵌模板的已知说明使用英文原文作为 i18n key。

例如：

```json
{
  "Ordered chat messages with role and content.": "按顺序排列的对话消息，每条包含角色和内容。",
  "Maximum number of tokens to generate.": "最多生成的 Token 数量。",
  "Request a streaming response.": "请求流式响应。",
  "Tools with a name and input_schema.": "包含名称和输入结构的工具列表。",
  "Absolute HTTP or HTTPS URL of a public web page.": "公开网页的 HTTP 或 HTTPS 绝对地址。"
}
```

新增操作标题、说明、状态和警告全部补齐七种语言。

```text
web/src/i18n/locales/en.json
web/src/i18n/locales/zh.json
web/src/i18n/locales/zh-TW.json
web/src/i18n/locales/fr.json
web/src/i18n/locales/ru.json
web/src/i18n/locales/ja.json
web/src/i18n/locales/vi.json
```

建议增加自有翻译映射模块：

```text
web/src/lib/operation-contract-labels.ts
```

使用可提取的 `t('English source')` 字面量，或项目现有静态提取机制。

运营人员自定义 `note` 保持原文。

自定义文本作为普通 React 文本渲染，不作为任意 i18next 指令解释。

数字展示遵循 `web/AGENTS.md`。

- 普通数字使用 `@/lib/format`。
- 金额使用 `@/lib/currency`。
- 语言先通过 `toIntlLocale`。
- JSON 示例中的原始数字保持机器可读格式。

## 5.8 静态参数表退出计划

现有五套静态数组全部位于上游基线文件：

```text
web/src/features/pricing/lib/mock-stats.ts
```

建议分两阶段处理。

### 第一阶段：停止生产消费

`model-details-api.tsx` 不再导入：

```ts
buildSupportedParameters
SupportedParameter
```

改用自有 `operation-docs.ts`。

同时让 `api-samples.ts` 停止按端点手写 Body。

完成后，广场实际参数表和请求示例已经统一。

### 第二阶段：物理删除

确认以下标识没有业务调用：

```text
COMMON_CHAT_PARAMS
REASONING_PARAMS
EMBEDDING_PARAMS
IMAGE_PARAMS
VIDEO_PARAMS
ApiCategory
apiCategoryOf
buildSupportedParameters
SupportedParameter
```

删除 `mock-stats.ts:477-784` 中专属于 API 参数的部分。

保留其他仍然被性能、应用和图表页面使用的逻辑。

`PROFILE_BY_NAME` 如果仍有其他调用，不能顺手删除。

物理删除会增加较多上游删除行预算。

建议在有对应预算回收或上游同步机会时单独处理。

## 5.9 管理端契约编辑器

现有文件全部具备独立扩展条件。

```text
web/src/features/models/api-contracts.ts
web/src/features/models/components/drawers/model-contract-panel.tsx
web/src/features/models/components/drawers/model-contract-fields.tsx
web/src/features/models/components/drawers/model-contract-preview.tsx
web/src/features/models/components/drawers/model-contract-delta.ts
```

建议将操作流程调整为：

```text
当前模型
    ↓
已声明操作
    ├── Chat           模板自动生效
    ├── Messages       协议转换
    └── Images         当前人工覆盖
    ↓
选择操作
    ↓
查看实际有效参数与能力缺口
    ↓
仅有例外时编辑 Delta
```

### 面板具体改动

1. 打开时优先展示当前模型可用的操作。
2. 未匹配模型展示「尚未确认操作」，不得默认选中第一项图片模板并允许直接保存。
3. 模板列表按操作分组，最新版本优先，旧版用于兼容与升级。
4. 显示 `template / override / alias` 来源。
5. 模型元数据导致的收紧单独显示依据。
6. 对象参数只读展示子字段，首版不提供任意嵌套编辑器。
7. `max_prompt_chars` 只在模板存在 `prompt` 字符串时展示。
8. `async` 只在 `sync_or_async` 下展示。
9. 已保存其他 operation 覆盖时，显示替换影响。
10. 规则行保持只读。
11. 有未保存契约草稿时，关闭抽屉或切换操作先确认。
12. Preview 同时展示 Method、实际 Path、Body 和 Schema。

现有 `model-contract-panel.tsx` 已经在保存后失效：

```text
['model-contract', modelId]
['pricing']
```

继续保留。

元数据变化也会影响派生参数，因此模型元数据保存、同步、批量补全和别名变更后，应同时失效相关 `model-contract` 查询。

`web/src/features/models/vendor-api.ts:80-86` 当前的 `invalidateVendorData` 已统一失效 `vendors`、`models`、`pricing`、`model-catalog`。

可在其既有块内补充 `model-contract` 前缀失效。

失效时避免自动重新挂载覆盖尚未确认的编辑草稿。

## 5.10 让新模型配置真正一次完成

当前模型抽屉存在一个直接影响配置效率的流程。

`model-mutate-drawer.tsx:212-219` 中 `handleFillEndpointTemplate` 会执行：

```ts
form.setValue(
  'endpoints',
  JSON.stringify({ [key]: template }, null, 2)
)
```

这会整体替换当前端点对象。

新增多协议模型时应改为：

```text
读取原 endpoints
    ↓
校验并解析为对象
    ↓
追加所选 operation 的标准端点
    ↓
同名且路径不同则请求确认
    ↓
更新表单草稿
```

建议将模板选项从 `GET /api/apiduo/model-contracts/templates` 的标准入口生成。

新增模型尚未拥有 ID 时，也能使用操作预设。

填写 Chat、Messages 和 Responses 三个入口后，一次保存模型元数据即可。

避免运营人员先保存模型，重新打开抽屉，再逐项维护每一种协议。

历史端点模板仍可保留给尚未具备契约的自定义操作。

## 5.11 MCP 复用策略

当前 MCP 的真实实现包括：

```text
mcp/protocol_tools.go
mcp/protocol_model.go
mcp/catalog.go
```

`protocol_model.go:32-55` 从 `ModelProfile` 加载参数。

`protocol_model.go:59-97` 的 `modelView.card()` 输出 `models.list` 模型卡。

`mcp/catalog.go:75-84` 使用模型 ID 和 profile version 生成目录版本。

Registry 的 `MCPParameters` 当前只是一个有限投影。

它不包含完整的 HTTP 请求语义，也没有覆盖 MCP 执行器的参数转换逻辑。

建议本轮只提供可复用的只读对照能力。

| operation | 对应 MCP kind | 当前建议 |
|---|---|---|
| `images.generate` | `image` | 可以比较范围 |
| `video.ark.create` | `video` | 可以比较参数 |
| `audio.speech` | `audio` | 可以比较 voice、speed 等 |
| `tools.search` | `search` | 可以比较 count |
| `tools.fetch` | `fetch` | 只复用 HTTP URL 说明 |
| Chat、Messages、Responses | 无对应已注册生成工具 | 不自动注册 |
| Embeddings、Rerank | 无对应已注册工具 | 不自动注册 |

后续若接入 MCP，需要明确：

- `enabled` 和 `priority` 继续来自 MCP。
- `models.list` 公开参数必须与 `buildPayload` 实际执行一致。
- 契约版本变化必须参与 MCP 缓存失效。
- MCP 自有参数保留，例如 Fetch 的输出截断。
- 不自动开启模型 profile。
- 不自动改变现有 MCP 都能接受的请求。

本轮不直接替换 `models.list.parameters`。

## 5.12 Playground 复用策略

`web/src/features/apiduo-playground/v2/capabilities.ts:108-198` 当前维护图片模型能力规则。

第一轮可以设计一个只读适配器。

```ts
export function imageLimitsFromContract(
  contract: OperationContractSummary
): Partial<ModelImageCapability>
```

可复用字段：

```text
params.n.max
params.image.max_items
params.prompt.max_chars
params.size.enum
params.quality.enum
async
async_operation
```

但只有明确约束才允许影响现有交互。

尤其不能把图片模板中的平台上限 `n.max=128` 当作某个供应商实际可选 128 张。

第一轮建议只做参数对照测试和接口预留。

Playground 真实控件接管应另起一批，在模型级约束覆盖率和协议差异足够明确后进行。

---

# 6. 实施批次、迁移、合并预算与验证

## 6.1 推荐实施顺序

| 批次 | 工作 | 主要文件 | 依赖 | 估计规模 | 主要验证 | 风险 |
|---|---|---|---|---:|---|---|
| B0 | 固化现有契约回归与分类矩阵 | Registry、model、controller 已有测试 | 无 | 100–180 行 | 旧四模板、单行覆盖、别名 | 低 |
| B1 | 路径选择器、流式路由、有限参数扩展 | `pkg/modelregistry` | B0 | 250–400 行 | Schema、Example、选择器 | 低 |
| B2 | 七个完整模板 | `templates/*.json`、Registry 测试 | B1 | 350–550 行 | DTO 对照和最小请求 | 低 |
| B3 | 统一操作候选与证据 | `model/apiduo_contract_candidates.go`、定价挂接 | B2 | 300–500 行 | 多协议、误判、兼容性 | 中高 |
| B4 | 模型能力派生、可选省略、冲突诊断 | `facts.go`、`narrow.go`、model | B3 | 300–500 行 | 能力三态、上限和互斥 | 中 |
| B5 | 管理 API 与 gaps 扩展 | `controller/apiduo_model_contract.go` | B3、B4 | 180–320 行 | API、三库、版本兼容 | 中 |
| B6 | 广场 API 页消费和示例切换 | pricing 自有模块、极少上游挂接 | B2–B5 | 300–500 行 | 四语言、多操作和降级 | 中 |
| B7 | 管理面板与端点预设 | models 自有模块 | B4、B5 | 250–420 行 | 多端点编辑、草稿、冲突 | 中 |
| B8 | 生产只读分类与分组补全 | 现有管理 API | B6、B7 | 数据工作 | 覆盖率、错误关联、回滚 | 中高 |
| B9 | MCP、Playground 对照 | 自有测试或适配模块 | B8 | 100–200 行 | 投影差异 | 低 |
| B10 | 静态参数源码清理 | `mock-stats.ts` | B6 验收 | 删除约 300 行 | 构建、预算 | 合并风险高 |

规模为设计估计，含主要测试，不包括七语翻译文本。

完整核心工作量预计约 2000–3300 行。

建议拆成 4 个功能提交或独立审查单元。

```text
一、Registry 表达能力与七个模板
二、操作关联、能力派生与管理 API
三、广场消费
四、管理配置效率与存量补全
```

不建议在模板注册后单独发布运行期推导，尤其不能在 `openai` 过滤未完成时上线所有新模板。

## 6.2 哪些工作可以完全放在 Registry

| 功能 | 纯 Registry | 数据库支持 | 生产数据 |
|---|---|---|---|
| 七个模板 JSON | 是 | 无 | 无 |
| 选择器扩展 | 是 | 无 | 无 |
| Gemini 路径示例 | 是 | 无 | 无 |
| 有限对象与非空约束 | 是 | 无 | 无 |
| Schema 和 MCP 参数投影 | 是 | 无 | 无 |
| 多模板排序 | 是 | 无 | 无 |
| 模型事实纯函数收紧 | 是 | 无 | 运行期输入 |
| 操作证据收集 | 否 | 复用现有查询 | 渠道配置 |
| 模型关联 | 否 | 读取现有字段 | 需要部分确认 |
| 精确主档补全 | 否 | 已有写接口 | 需要 |
| 价格设置 | 否 | 已有定价配置 | 独立处理 |

B1 和 B2 可以做到零数据库、零 relay 行为改动。

但它们仍会影响模板注册、启动和现有自动推导，因此需要自动化回归，不能把模板注册称为完全没有发布风险。

## 6.3 数据库迁移与存量兼容

### 本轮数据库结构变化

```text
新增表                    0
新增列                    0
修改唯一索引              0
调整主键                  0
新增 AutoMigrate          0
新增后台迁移任务          0
修改价格表                0
```

保留当前：

```text
uk_apiduo_model_contract_model
model_id UNIQUE
template varchar(64)
delta text
revision bigint
deleted_at bigint
```

七个新模板引用均符合现有 `template` 长度。

新增 `omit` 仍存储在原始 Delta JSON 中。

### 当前存量兼容要求

- 不修改四个旧模板的 ID 和语义。
- 不批量更新现有 `template`。
- 不自动修改 `revision`。
- 不重建已有契约行。
- 不改变墓碑重建规则。
- 不删除已经绑定的旧版模板。
- 不自动写入 101 份空 Delta。
- 不改变规则行只能查看和预览的约束。

### 重要回滚兼容性

旧版本 `0.0.355` 的 Registry 不认识新增模板 ID，也不认识 `omit`。

因此数据库即便没有新增列，仍然存在数据格式向后兼容问题。

建议上线顺序：

```text
新版本全节点部署
    ↓
确认所有节点都认识新模板和 Delta 格式
    ↓
开放新模板写入
    ↓
分组补充模型端点
    ↓
允许人工 Delta
```

灰度期间可以先开放预览和零 Delta 推导。

禁止新旧节点混跑时立即大规模写入旧版无法读取的契约。

### 未来真正需要多 Delta 时

建议另行设计：

```text
(model_id, operation) UNIQUE
```

届时需要：

- 存量 operation 由 template ID 拆出。
- 每个操作独立 revision 与墓碑。
- 明确删除一个操作和删除整份模型契约的语义。
- 兼容当前不带 operation 的写入口。
- 三库新建、升级、双次启动与唯一性验证。

本轮暂不承担该迁移成本。

## 6.4 文件归属与上游合并面

实际读取 `.apiduo/sync-base`，结果为：

```text
8542c9d6490b4330fe18160930f81ae7428bc777
```

以下归属依据该 Git tree 的实际文件清单判断。

### 后端文件

| 文件 | 上游基线存在 | 操作 | 用途 |
|---|---|---|---|
| `pkg/modelregistry/registry.go` | 否 | 修改 | 操作顺序、选择器、多模板 |
| `pkg/modelregistry/spec.go` | 否 | 修改 | 有限约束和 Delta 字段 |
| `pkg/modelregistry/merge.go` | 否 | 修改 | 合并和约束校验 |
| `pkg/modelregistry/schema.go` | 否 | 修改 | Schema 投影 |
| `pkg/modelregistry/example.go` | 否 | 修改 | 示例生成 |
| `pkg/modelregistry/summary.go` | 否 | 修改 | 公开摘要 |
| `pkg/modelregistry/facts.go` | 否 | 新增 | 模型事实类型 |
| `pkg/modelregistry/narrow.go` | 否 | 新增 | 派生收紧 |
| `pkg/modelregistry/request_example.go` | 否 | 新增 | Method、Path、Body |
| `pkg/modelregistry/registry_test.go` | 否 | 修改 | Registry 回归 |
| `pkg/modelregistry/templates/chat.completions@1.json` | 否 | 新增 | Chat |
| `pkg/modelregistry/templates/messages.create@1.json` | 否 | 新增 | Messages |
| `pkg/modelregistry/templates/responses.create@1.json` | 否 | 新增 | Responses |
| `pkg/modelregistry/templates/gemini.generate@1.json` | 否 | 新增 | Gemini |
| `pkg/modelregistry/templates/embeddings.create@1.json` | 否 | 新增 | Embeddings |
| `pkg/modelregistry/templates/rerank@1.json` | 否 | 新增 | Rerank |
| `pkg/modelregistry/templates/tools.fetch@1.json` | 否 | 新增 | Fetch |
| `model/apiduo_model_contract.go` | 否 | 修改 | 统一解析与投影 |
| `model/apiduo_contract_candidates.go` | 否 | 新增 | 操作关联证据 |
| `model/apiduo_contract_facts.go` | 否 | 新增 | 模型事实转换 |
| `model/apiduo_model_contract_test.go` | 否 | 修改 | 关联、别名与投影 |
| `controller/apiduo_model_contract.go` | 否 | 修改 | 管理 API 和 gaps |
| `controller/apiduo_model_contract_test.go` | 否 | 修改 | 管理端三库回归 |
| `controller/model_meta_patch.go` | 否 | 修改 | schema、workflow 说明 |
| `model/model_patch.go` | 否 | 原则上不改 | 复用已有写接口 |
| `model/model_catalog.go` | 否 | 不改 | 复用现有目录与回填 |
| `router/apiduo_routes.go` | 否 | 不改 | 无新增路由 |
| `model/pricing.go` | **是** | 极小修改 | 传入渠道证据、保存只读快照 |
| `model/model_meta.go` | **是** | 不改 | 现有字段足够 |
| `model/model_metadata_sync.go` | **是** | 不改 | 不扩展同步字段 |
| `model/pricing_default.go` | **是** | 不改 | 保留临时主档 |
| `controller/pricing.go` | **是** | 不改 | 延用定价响应 |
| `common/endpoint_type.go` | **是** | 不改 | 避免影响其他消费者 |
| `common/endpoint_defaults.go` | **是** | 不改 | 现有标准路径足够 |
| `relaykit/dto/channel_settings.go` | **是** | 不改 | 复用已有路由判断 |
| `relaykit/dto/openai_request.go` | **是** | 不改 | 复用已有能力判断 |

### 前端文件

| 文件 | 上游基线存在 | 操作 | 用途 |
|---|---|---|---|
| `web/src/lib/operation-contracts.ts` | 否 | 新增 | 公共只读类型 |
| `web/src/lib/operation-contract-labels.ts` | 否 | 新增 | 说明翻译 |
| `web/src/features/pricing/lib/operation-docs.ts` | 否 | 新增 | 操作视图和参数投影 |
| `web/src/features/pricing/lib/api-samples.ts` | 否 | 修改 | 消费 Example |
| `web/src/features/pricing/components/operation-notice.tsx` | 否 | 新增 | 来源、能力与降级提示 |
| `web/src/features/pricing/__tests__/model-details-api.test.ts` | 否 | 修改 | API 页与四语言回归 |
| `web/src/features/pricing/__tests__/operation-docs.test.ts` | 否 | 新增 | 纯投影行为 |
| `web/src/features/models/api-contracts.ts` | 否 | 修改 | 管理 API 类型 |
| `web/src/features/models/components/drawers/model-contract-panel.tsx` | 否 | 修改 | 多操作查看和覆盖提示 |
| `web/src/features/models/components/drawers/model-contract-fields.tsx` | 否 | 修改 | 条件字段与 omit |
| `web/src/features/models/components/drawers/model-contract-preview.tsx` | 否 | 修改 | 真实请求预览 |
| `web/src/features/models/components/drawers/model-contract-delta.ts` | 否 | 修改 | 差异无损往返 |
| `web/src/features/models/components/drawers/model-catalog-fields.tsx` | 否 | 修改 | 端点预设接入 |
| `web/src/features/models/components/drawers/model-endpoint-presets.ts` | 否 | 新增 | 模板转端点预设 |
| `web/src/features/models/__tests__/api-contracts.test.ts` | 否 | 修改 | API 兼容 |
| `web/src/features/models/__tests__/model-contract-panel.test.tsx` | 否 | 修改 | 契约 UI |
| `web/src/features/models/__tests__/model-contract-delta.test.ts` | 否 | 修改 | 差异编辑 |
| `web/src/features/pricing/types.ts` | **是** | 极小修改 | 增加可选摘要字段 |
| `web/src/features/pricing/components/model-details-api.tsx` | **是** | 修改 | 统一切换状态和消费 |
| `web/src/features/models/components/drawers/model-mutate-drawer.tsx` | **是** | 极小修改 | 端点预设、草稿保护 |
| `web/src/features/models/vendor-api.ts` | **是** | 极小修改 | 失效相关查询 |
| `web/src/features/pricing/lib/mock-stats.ts` | **是** | 首版不改 | 延后物理删除 |
| `web/src/features/pricing/hooks/use-pricing-data.ts` | **是** | 不改 | `...model` 已透传 |
| `web/src/features/pricing/components/model-details.tsx` | **是** | 不改 | 父级接口保持稳定 |
| `web/src/features/models/constants.ts` | **是** | 首选不改 | 新增操作通过后端模板生成预设 |
| `web/src/i18n/locales/*.json` | **是** | 七语修改 | `markercheck` 跳过 JSON |
| `web/src/i18n/static-keys.ts` | **是** | 尽量不改 | 使用自有可提取翻译模块 |

所有新增文件都放在自有路径。

本轮无需新增 Markdown、README 或插件目录文档。

## 6.5 `.apiduo/merge-budget.txt` 影响

当前预算文件最后四项实际为：

```text
files   377
blocks  1440
added   18922
deleted 6718
```

`tools/markercheck/main.go:417-431` 分别检查四项是否超额。

一项预算下降不能自动抵消另一项增长。

`tools/markercheck/main.go:542-595` 通过基线文件存在性、格式过滤和 Git diff 计算合并面。

`tools/markercheck/main.go:766-790` 还会通过 upstream 历史判断删除行归属。

因此不能仅凭 `git diff --stat` 猜测最终预算。

### 当前相关文件的实际基线差异

通过 `git diff --numstat <sync-base> HEAD` 核对：

| 上游文件 | 当前新增行 | 当前删除行 |
|---|---:|---:|
| `model/pricing.go` | 147 | 72 |
| `web/src/features/pricing/components/model-details-api.tsx` | 59 | 451 |
| `web/src/features/pricing/lib/mock-stats.ts` | 6 | 64 |
| `web/src/features/pricing/types.ts` | 141 | 23 |
| `web/src/features/models/components/drawers/model-mutate-drawer.tsx` | 12 | 23 |
| `web/src/features/models/constants.ts` | 0 | 18 |
| `web/src/features/models/vendor-api.ts` | 3 | 19 |

这些数字是 Git 原始行数，最终以 markercheck 输出为准。

### 预计增量

| 功能 | files | blocks | added | deleted |
|---|---:|---:|---:|---:|
| Registry 与七个模板 | 0 | 0 | 0 | 0 |
| 自有模型和管理逻辑 | 0 | 0 | 0 | 0 |
| 定价证据挂接 | 0 | 0 | +2～5 | 0 |
| `PricingModel` 类型 | 0 | 0 | +1～2 | 0 |
| API tab 收拢现有挂接 | 0 | −2～−4 | −8～−22 | +10～30 |
| 模型管理预设与失效 | 0 | 0～+1 | +3～10 | +1～5 |
| 七语 JSON | 0 | 0 | 0 | 0 |
| 静态数组物理删除，独立批次 | 0 | −1 | 约 −3 | 约 +300 |

以上是设计范围估算，不是已运行 markercheck 的结果。

API tab 当前已有 10 个 `APIDUO` 标记块。

应将相关逻辑收拢，不能借新增契约功能继续增加散落的块。

### 推荐预算控制方案

第一选择是复用已有 JSX 和表格结构，将数据准备、翻译、示例生成放进自有文件。

对修改过的上游文件，核对其与基线之间的版权头差异，保持和恢复完整上游原始归属信息，禁止删改受保护标识。

本次核对发现，`model-details-api.tsx`、`pricing/types.ts` 等文件与基线存在原始文件头差异。这部分是否能回收预算，应在实际改动时由 Git 和 markercheck 核实。

主交付批次目标：

```text
Δfiles   = 0
Δblocks  ≤ 0
Δadded   ≤ 0
Δdeleted ≤ 0
```

不能保证仅靠上述估计一定达到四项零增长。

若直接修改 API 页导致 `deleted` 仍然增加，则优先调整挂接方式，保留上游原有展示组件并由自有适配层提供数据。

静态数组物理删除不作为功能上线的阻塞条件。

不主动上调 `.apiduo/merge-budget.txt`，也不使用新增未标记行规避预算。

---

## 6.6 公共定价响应体积

这是决定是否需要独立 Registry 详情接口的关键依据。

上一轮评审记录的生产数据为：

```text
/api/pricing 总体积约 60.9 KB
14 项契约约占 17.6 KB
```

本次使用上述 Chat 参数形状，在内存中构造 94 个八字符模型名的模拟摘要，并使用 Ruby `Zlib.gzip` 计算压缩体积。

未读取生产响应。

### 实际模拟结果

| 每个模型显示的参数 | 单行 JSON | 94 行未压缩 | 94 行 gzip |
|---|---:|---:|---:|
| 5 个 | 1147 B | 107913 B | 1416 B |
| 6 个 | 1260 B | 118535 B | 1463 B |
| 9 个 | 1901 B | 178789 B | 2040 B |

九参数模拟包含推理枚举、工具、受限 JSON Object 参数、条件字段列表和来源字段。

这是重复度较高的模拟数据。

真实生产环境还会包含：

- 不同模型名长度。
- 不同模板。
- 用户自定义备注。
- 差异化枚举。
- 不同默认值。
- 别名投影。
- 渠道兼容性诊断。

真实 gzip 结果可能明显更大。

`router/api-router.go:20` 已挂载 gzip 中间件。即便网络传输成本较低，仍然存在服务器序列化、反压缩、浏览器 JSON 解析和缓存内存成本。

### 体积控制建议

| 项目 | 建议首版目标 |
|---|---:|
| 普通 Chat 单项摘要 | ≤ 2 KiB |
| 复杂契约单项摘要 | 预警阈值 8 KiB |
| 101 模型的契约总增量 | 目标 ≤ 256 KiB 未压缩 |
| 101 模型的 gzip 增量 | 目标 ≤ 32 KiB |
| 完整 JSON Schema | 不进入 pricing |
| 完整 MCPParameters | 不进入 pricing |
| 全部模板列表 | 不进入 pricing |
| diagnostics 明细 | 管理端提供 |
| 供应商完整参数文档 | 不进入 pricing |

这些是本轮建议的工程目标，不是仓库现有硬限制。

现有 32 KiB Delta 能合法产生超过 8 KiB 的单项摘要。

首版应先测量和预警，不得直接截断合法的参数集合或悄悄修改已保存契约。

### 何时拆详情接口

满足以下任一情况再启动独立方案。

- 可售模型数量增长到数百或上千。
- 未压缩契约数据持续超过预定预算。
- 多操作、多版本、复杂对象显著增加摘要成本。
- 前端和其他消费者开始需要完整 Schema。
- `pricing` 的解析或刷新性能成为实际瓶颈。

后续可选择在现有自有 `controller/model_catalog.go` 上增加详情查询形式，但新接口设计需要重新核对项目接口前缀约定和身份裁剪。

当前不需要同时建设模板字典协议、ETag 和第二套公开缓存。

## 6.7 测试矩阵

### A. Registry 单元测试

优先扩展 `pkg/modelregistry/registry_test.go`。

| 测试 | 必须断言 |
|---|---|
| 新七模板注册 | ID、operation、version、文件名一致 |
| 旧四模板 | ID、路径、默认执行模式保持 |
| 最新版本 | 新版存在时旧模板仍然可读 |
| 默认端点 | 与实际标准入口一致 |
| 注册顺序 | 多操作稳定排序 |
| 未知操作 | 未登记顺序明确拒绝 |
| body selector | 必填 string model |
| none selector | 无 model 参数及示例 |
| path selector | 路径准确，Body 无 model |
| 非法占位 | 重复、缺失、未知占位被拒 |
| Gemini 流式 | 路径与 Body 正确 |
| 非流式操作 | 不会被标为 async |
| 非空数组 | 拒绝空 defaults 和空枚举成员 |
| 数组元素 | 消息对象和文本数组严格区分 |
| 对象属性 | 数值、枚举、类型正确 |
| camelCase | 模板合法，未知扩展仍受原规则约束 |
| 零值 | `0`、`false`、空字符串保持 |
| Delta 容量 | 32 KiB、64 参数、256 枚举边界 |
| omit | 必填保护、冲突、规范化、重复 |
| 模型限额 | 上界交集、冲突、示例重新计算 |
| 并发解析 | 不跨模型污染模板 Map |

当前 `TestContractTemplates` 在第 30 行附近固定总模板数为 4。

`controller/apiduo_model_contract_test.go:141` 也固定了列表长度。

更新时应验证必要 ID 集合、已注册版本与真实优先级，避免再把正常的模板扩展变成测试失败。

### B. 模型关联与定价集成测试

扩展 `model/apiduo_model_contract_test.go`。

| 输入矩阵 | 预期 |
|---|---|
| 普通 OpenAI 渠道，无模型证据 | 不自动发布 Chat |
| 普通 OpenAI，明确 Chat path | Chat |
| 普通 OpenAI，明确 Embeddings | Embeddings，无误推 Chat |
| 普通 OpenAI，明确 Rerank | Rerank |
| 图片名称附带默认 OpenAI | 保留 Images |
| 明确图片和 Chat 两个操作 | 两项 |
| Chat 与 Responses | 两项 |
| Gemini 生成路由 | Gemini |
| Gemini embedding | 不误推生成 |
| Jina embedding | 不误推 Rerank |
| 固定搜索和读取工具 | 各返回正确无模型 Body |
| Sora 端点 | 不误推 Ark |
| Ark 两种已有路径 | 保留推导 |
| 同模型两种渠道配置 | 条件或交集正确 |
| 显式图片 Delta 和明确 Chat | 两项，Delta 只影响图片 |
| alias 覆盖 | 引用当前别名 |
| 名称规则 | 只读推导 |
| 无主档临时 Model | 无显式写入 |
| 主模型改名与软删除 | 不错误继承 |
| 契约表尚未就绪 | 定价基础功能仍可用 |

保留 `TestModelContractAliasAndEndpoints`、`TestModelContractVideoDerivation`、墓碑、并发和旧记录兼容测试。

已有 `model/pricing_endpoint_test.go` 可以作为真实渠道配置 fixture 的参考。

### C. 管理 API 与三数据库

继续使用 `controller/apiduo_model_contract_test.go` 中的真实三库入口：

```text
SQLite
TEST_MYSQL_DSN
TEST_POSTGRES_DSN
```

至少覆盖：

1. 11 个模板列表。
2. 模型无 Delta 时返回有效推导。
3. 单模型多操作视图。
4. 按 operation 查询。
5. preview 与 GET、pricing 投影一致。
6. 保存 Delta 使用最新锁定模型数据校验。
7. 元数据修改后重新派生。
8. `expected_revision` 并发冲突。
9. DELETE 后恢复正确推导。
10. 旧版本固定引用。
11. `gaps?view=operations` 的完整分页与筛选。
12. batch dry-run 无数据库持久化。
13. upsert 完整对象与部分字段更新。
14. 不同数据库的大小写、名称、CSV、JSON 文本处理。
15. `model:read` 与 `model:write` 原有访问边界保持。

建议运行：

```bash
go test -count=1 ./pkg/modelregistry
```

```bash
go test -count=1 ./model \
  -run 'Test(ModelContract|AttachModelContracts|PricingAdvancedCustom|PricingModelMetadata)'
```

```bash
go test -count=1 ./controller \
  -run 'TestModelContract'
```

```bash
go test -count=1 ./router ./middleware \
  -run 'Test.*ModelContract'
```

```bash
go test -race -count=1 ./pkg/modelregistry ./model \
  -run 'Test.*Contract'
```

完整回归：

```bash
go test -count=1 ./pkg/modelregistry ./model ./controller
```

真实三库必须使用隔离测试库。

测试 DSN 必须来自环境变量，拒绝在源码或报告中写入真实凭据。

必须记录版本、实际测试结果及是否出现 `SKIP`。

虽然本轮不改表，关联查询、事务内主档读取和批量回填行为仍需三库验证。

本轮不改变独立日志数据库查询，不增加 ClickHouse 依赖。

### D. DTO 与路由对照测试

建议集中放在现有 controller 契约测试中，避免 Registry 引入宿主 relay 依赖。

对七个模板的最小请求：

- 根据实际模板调用 `RequestExampleFor`。
- 创建 `httptest` 请求。
- 使用真实路径对应的 RelayFormat。
- 进入现有请求解析和校验函数。
- 验证解析后的类型、model、核心字段和执行模式。
- 验证最大 token 边界与实际校验一致。

重点覆盖：

```text
Chat → GeneralOpenAIRequest
Messages → ClaudeRequest
Responses → OpenAIResponsesRequest
Gemini → GeminiChatRequest
Embeddings → EmbeddingRequest
Rerank → RerankRequest
Fetch → DeepSeekToolsRequest
```

Fetch 还必须检查原始 Body 确实携带 URL。

Gemini 还必须通过真实分发路径解析模型名，防止 DTO 成功掩盖路径问题。

Responses 需要额外确认 `/v1/responses` 宿主协议路由注册结果。

所有测试在本地执行，不产生实际供应商调用和扣费。

### E. 前端测试

| 文件 | 重点 |
|---|---|
| `pricing/__tests__/model-details-api.test.ts` | 多操作切换、示例与表格同步、无契约降级 |
| `pricing/__tests__/operation-docs.test.ts` | 类型、范围、枚举、默认值、排序 |
| `models/__tests__/model-contract-panel.test.tsx` | 模板选择、冲突、覆盖提示、只读 |
| `models/__tests__/model-contract-delta.test.ts` | omit、对象只读、数组和空值 |
| `models/__tests__/api-contracts.test.ts` | API 增量字段与旧响应兼容 |

现有 `model-details-api.test.ts` 中的安保性行为继续保留。

- 特殊模型名正确编码。
- GET 不构造虚假 Chat Body。
- Method 白名单。
- 拒绝非 HTTP(S) Base URL。
- 凭据使用环境变量。
- Shell 引号转义。
- Rerank、Embedding、Fetch 请求形状准确。

更新测试时将示例数据来源改成后端投影 fixture。

增加：

- 同一模型 Chat 切换 Messages 后必填项更新。
- 切换 Gemini 后 Body 不含 model。
- 异步图片切换到正确提交地址。
- Python 示例含 false、true 和对象数组时语法有效。
- 旧版无契约模型不出现虚构参数。
- 未知参数状态不显示「已验证」。
- 七语切换和数字格式。
- 移动端长路径、长枚举、键盘焦点和复制按钮。

建议命令：

```bash
cd web
bun run test src/features/pricing/__tests__/model-details-api.test.ts
bun run test src/features/pricing/__tests__/operation-docs.test.ts
bun run test src/features/models/__tests__/model-contract-panel.test.tsx
bun run test src/features/models/__tests__/model-contract-delta.test.ts
bun run test src/features/models/__tests__/api-contracts.test.ts
bun check -b
bun run lint
bun run format:check
bun run build
```

最后执行：

```bash
git diff --check
go run ./tools/markercheck
go run ./tools/markercheck -cost
```

## 6.8 生产只读验收方案

以下是未来实施后的验收步骤，本次没有连接生产。

先保存升级前后的匿名或同一访问身份的统计口径。

```text
GET /api/pricing
GET /api/models
GET /api/apiduo/model-contracts/templates
GET /api/apiduo/model-authoring/gaps
GET /api/apiduo/model-authoring/gaps?view=operations
```

统计操作覆盖：

```bash
curl -fsS "$APIDUO_BASE/api/pricing" |
  jq '
    [.data[].operation_contracts[]?]
    | group_by(.operation)
    | map({
        operation: .[0].operation,
        count: length
      })
  '
```

统计模型覆盖：

```bash
curl -fsS "$APIDUO_BASE/api/pricing" |
  jq '
    .data as $models
    | {
        total: ($models | length),
        covered: (
          [$models[] | select(
            (.operation_contracts // [] | length) > 0
          )] | length
        ),
        multi_operation: (
          [$models[] | select(
            (.operation_contracts // [] | length) > 1
          )] | length
        )
      }
  '
```

重点排查错误分类：

```text
tool/file 模型是否出现 Chat
明确 embedding 模型是否出现 Chat
图片模型是否仅因 openai 标签获得 Chat
Gemini 请求 Body 是否包含 model
Fetch/Search 是否包含 model
Sora 是否被误归 Ark
Messages 是否都具有真实支持依据
异步图片提交路径与 poll 是否对应
```

建议验收指标如下。

| 指标 | 目标 |
|---|---|
| 可售模型数量 | 与同口径升级前一致 |
| 原 13 个图片操作 | 全部保留 |
| 原搜索操作 | 保留 |
| Fetch 固定入口 | 正确生成 |
| 已确认 Chat 模型 | 100% 有 Chat 契约 |
| 已确认 Messages 入口 | 100% 有独立 Messages 契约 |
| 仅因默认 `openai` 误推 Chat | 0 |
| Gemini Body 错误注入 model | 0 |
| Sora 误推 Ark | 0 |
| 非空示例违反已声明 Schema | 0 |
| 人工空 Delta 批量写入 | 0 |
| 改变现有价格和计费行为 | 0 |

模型覆盖率还应同时发布分母。

```text
已确认操作模型数 / 已分类模型数
已分类模型数 / 可售模型数
有有效契约模型数 / 可售模型数
```

避免通过错误推导提高表面覆盖率。

## 6.9 回滚设计

建议增加一个自有运行期开关。

```text
APIDUO_CONTRACT_DERIVATION=legacy|strict
```

这是建议新增的配置，当前仓库没有该开关。

| 模式 | 行为 |
|---|---|
| `legacy` | 保留原四模板的自动推导政策，新版已保存引用仍可正常读取 |
| `strict` | 启用新操作、证据筛选与能力派生 |

前端也可以通过构建版本回退至未消费新契约的版本。

不同问题采用不同回滚方式。

| 故障 | 回滚 |
|---|---|
| Chat 误推 | 切换 legacy，保留模型元数据 |
| Messages 转换错误 | 停止该类候选公开发布 |
| Gemini 路径错误 | 禁止该操作示例复制，保留 Body 说明 |
| pricing 响应过大 | 缩小新操作投影范围，保留旧契约 |
| 模型元数据错误 | 使用补全前保存的字段快照逐项恢复 |
| 新 Delta 在旧版本不可读 | 先恢复兼容版本代码，再处理新引用 |
| 某份显式契约错误 | 使用当前 revision 定向修复或撤销 |
| 契约查询短暂失败 | 基础定价继续工作，记录诊断并重试刷新 |

严禁通过直接删除契约表、清空所有 Delta 或重置 revision 实现回滚。

生产回填前必须保留原始 `endpoints`、能力、模态等字段的可恢复数据。

---

# 7. 对抗审查与明确不做的事项

## 7.1 反对意见一：94 个 Chat 模型增加后，公共定价接口会非常大

**判断：风险成立，当前规模可以控制。**

实际模拟显示全部 94 个模型拥有 Chat 摘要时，未压缩约增加 105–175 KiB。

重复模板的压缩效果较好，但无法消除应用内存与 JSON 解析成本。

处理方案：

- 每个操作只维护常用参数子集。
- pricing 不输出完整 Schema。
- pricing 不输出全部模板历史。
- pricing 不输出管理诊断细节。
- 不输出重复的四语言完整代码。
- 增加未压缩和压缩后的实际监控。
- 超过预定预算再拆模型详情。

首版没有充分理由增加另一套公开服务和缓存架构。

## 7.2 反对意见二：模板提供了很多模型根本不支持的参数

**判断：这是本方案最重要的正确性风险。**

真实反例已经存在。

- OpenAI adaptor 会清除部分 `temperature`、`top_p`、`logprobs`。
- Codex adaptor 会清除 `max_output_tokens` 和 `temperature`。
- Jina adaptor 会清除 `encoding_format`。
- Gemini 原生协议和 OpenAI 请求的最大输出字段形状不同。
- Claude 转换并非每个控制字段都有等价语义。

处理方案：

- 操作模板只描述有限北向形状。
- 能力字段采用支持、未知、不支持三态。
- 高风险可选参数默认隐藏，待确认后开放。
- 条件支持字段明确标识。
- 不给采样参数添加未经确认的默认值。
- 不因为 DTO 出现参数就声称供应商支持。
- 多渠道采用共同可兑现的能力范围。

## 7.3 反对意见三：能力只有 23% 填充，隐藏功能会让 API 文档显得贫瘠

**判断：会发生，属于过渡期真实成本。**

处理方案：

- 保留最小协议示例。
- 保留可解释的基础参数。
- 对未知能力展示未确认提示。
- 在管理端展示候选能力。
- 批量更新相同能力的模型。
- 允许人工 Delta 确认明确的例外。
- 模型能力为空不等于实际请求被禁用。

不要为了界面看起来丰富，继续公开五套模拟参数表。

## 7.4 反对意见四：`model_selector:path` 会破坏原有 model 只读不变量

**判断：扩展不当确实会破坏。**

处理方案：

- `model` 永远是保留字段。
- `path` 模式禁止 Body `model`。
- `{model}` 只出现一次。
- 示例路径与 Body 分开投影。
- 别名按真实调用名渲染。
- 明确处理斜杠、冒号、编码和异常名称。
- 管理 preview 与公开摘要调用相同路径渲染函数。
- 不修改现有 `none` 模式。

## 7.5 反对意见五：所有 OpenAI 模型都能做 Messages 转换，严格政策浪费现有能力

**判断：转换能力值得利用，直接全量声明的依据不足。**

网关可以接受 `/v1/messages`，具体模型通过目标渠道完成正确转换还受到多种因素影响。

- 最大输出字段形状。
- 系统指令转换。
- 工具调用格式。
- 推理意图转换。
- 请求透传。
- 渠道参数覆盖。
- 供应商限制。
- 重试候选是否具备相同能力。

严格政策不会关闭任何已有 relay 能力。

后续可以按真实转换测试逐步开放 `converted` 类型的 Messages 契约。

## 7.6 反对意见六：直接用 `models.endpoints` 会污染现有端点和定价行为

**判断：存在实际耦合，需要明确控制。**

`models.endpoints` 已经参与：

- `model/pricing.go` 标准端点和自定义路径合并。
- `model/model_pricing_conversion.go:295-320` 的价格转换判断。
- `model/model_metadata_sync.go` 的官方元数据同步字段。
- MCP 端点建议。
- 其他读取 `GetModelSupportEndpointTypes` 的消费者。

特别是图片与视频声明可能影响价格转换预览对套餐和结算类型的识别。

因此操作补全必须：

1. 只填写真实已支持的北向入口。
2. 保留原有自定义路径。
3. 不写入仅供契约使用的伪端点 key。
4. 不借机执行价格转换。
5. 在测试中确认既有价格配置、报价和结算行为保持。
6. 对官方同步可能覆盖的 `endpoints` 做差异提示。

如果后续发现运营声明与上游元数据同步频繁争夺 `endpoints`，再考虑独立操作绑定数据结构。

## 7.7 反对意见七：一行只能保存一个 Delta，早晚要重构

**判断：长期可能需要，当前没有必要提前迁移。**

本方案先覆盖：

```text
零人工差异 + 多个推导操作
一份人工差异 + 多个明确声明的其他操作
```

这已经解决大部分模型运营场景。

不能解决的部分是同模型两个以上操作分别拥有独立的人工覆盖。

管理界面应明确暴露这个限制。

建议以实际数据触发下一次设计。

```text
存在真实的多操作独立覆盖需求
或
多次出现运营为了修改第二个操作而覆盖第一个操作
或
MCP/Playground 需要同时维护相互独立的操作策略
```

届时再进行多操作存储迁移。

## 7.8 反对意见八：Schema 只声明子集，会误导 Agent 以为其他合法形状都不允许

**判断：需要在协议层明确说明文档范围。**

建议为新投影增加可选说明：

```json
{
  "schema_scope": "documented_subset"
}
```

其含义是：

- 描述当前网关建议使用的请求形状。
- 参数可能存在额外合法形态。
- 示例通过该文档子集校验。
- 不代表对供应商完整请求协议的穷举。
- 不作为实际 relay 的强制输入 Schema。

`additionalProperties:true` 只能允许其他字段。

它无法表示 `input:string` 同时还接受 `input:array`。

因此联合类型尚未覆盖的参数必须在 note 和 API 文案中说明。

当未来将 Schema 用于强制校验或动态表单提交时，再增加必要的联合类型能力。

## 7.9 反对意见九：公共契约会泄露渠道信息

**判断：只要证据层与公开投影分离，可以避免。**

禁止从候选证据对象直接序列化公共响应。

公开层只允许出现：

```text
template_id
operation
endpoint_type
method
path
execution information
source
evidence
protocol_mode
documented parameters
example
```

禁止出现：

```text
channel_id
channel_name
upstream_path
upstream_model_name
base_url
converter 配置原文
routing weight
priority
channel credentials
管理端备注
```

人工 `note` 和 `default` 当前会进入公开摘要，管理端应明确提醒运营人员这些字段可以被公开读取。

## 7.10 反对意见十：派生逻辑会和真实 relay 再次形成两套判断

**判断：应尽可能压缩重复业务逻辑。**

优先复用以下现有能力：

```text
common.GetDefaultEndpointInfo
pkg/endpoint.Lookup
pkg/endpoint.Match
AdvancedCustomConfig.MatchPathForModel
AdvancedCustomConfig.SupportedEndpointTypesForModel
AdvancedCustomRoute.IsNative
dto.GetOpenAIChatCapabilities
helper.ExceedsMaxTokensLimit
```

Registry 负责将经过确认的事实组合成文档。

它不能自行重建以下系统：

- 渠道选择器。
- 模型名映射链。
- 重试候选计算。
- 上游请求适配器。
- 计费量估算。
- 权限检查。

无法从静态快照确认的事实降为条件支持或未知。

不要让公开定价刷新执行一次完整的请求分发。

---

## 7.11 明确不做

| 不做事项 | 原因 |
|---|---|
| 给全部 94 个 OpenAI 标签直接发 Chat 契约 | 存在明显误推 |
| 给全部 Chat 模型直接开放 Messages 文档 | 转换能力缺少统一保证 |
| 新增 `models.operation_contracts` JSON 列 | 与现有绑定重复 |
| 现在迁移 `(model_id, operation)` 唯一索引 | 缺少实际独立多覆盖需求 |
| 给全部模型保存空 Delta | 人为固定模板版本 |
| 用名称正则作为正式操作关联依据 | 不能证明协议 |
| 扩大 `common/endpoint_type.go` 的默认匹配 | 影响其他既有消费者 |
| 修改 `SupportedEndpointTypes` 全局语义 | 兼容性影响过大 |
| 将完整 JSON Schema 放进 `/api/pricing` | 响应放大 |
| 建设通用 OpenAPI 编辑平台 | 超出当前目标 |
| 支持任意递归 Schema、任意 `oneOf` | 当前消费者不需要 |
| 将每个供应商扩展都写入公共模板 | 参数膨胀 |
| 自动将模板 default 应用到真实请求 | 改变执行与计费行为 |
| 在 relay 入口强制校验 Registry Schema | 现阶段模板只覆盖文档子集 |
| 将上下文 token 数转换成字符串字符上限 | 单位及语义不同 |
| 将 `vision` 自动视为图像生成能力 | 输入和输出能力不同 |
| 将音频输入自动视为 TTS | 协议方向不同 |
| 把 MCP `max_chars` 当成 Fetch HTTP 字段 | 实际请求不发送 |
| 将 `stream` 和任务 `async` 合并 | 生命周期不同 |
| 自动修改 MCP `enabled`、`priority` | 超出契约职责 |
| 直接替换 MCP `buildPayload` | 需要独立执行一致性验收 |
| 直接替换 Playground 图片控件 | 存量模型限制证据不足 |
| 自动读取生产调用日志作为契约真源 | 时效性、隐私和语义不足 |
| 修改价格、模型倍率、配额和结算 | 本轮无需求 |
| 为删除静态数组主动调高合并预算 | 可独立延后清理 |

### 暂不预建的操作

| 操作 | 暂缓原因 |
|---|---|
| `/v1/completions` | 与普通消息对话形状不同，当前没有明确覆盖需求 |
| `/v1/responses/compact` | 独立的上下文压缩协议 |
| `/v1/alpha/search` | 与固定无模型 Search 不同 |
| `/v1/audio/transcriptions` | multipart 文件输入 |
| `/v1/audio/translations` | multipart 文件输入 |
| `/v1/images/edits` | 图片编辑、文件和 multipart 兼容 |
| `/v1/videos` | Sora 形状需单独确认 |
| `/v1/moderations` | 专门输入与默认模型逻辑 |
| `/v1/files` | 文件用途、上传和生命周期 |
| Gemini `embedContent` | 独立 Gemini 向量协议 |
| Gemini `batchEmbedContents` | 批量请求结构 |
| Responses retrieve | 状态型查询，不能按创建模型重新推导 |
| WebSocket / Realtime | 长连接交互协议 |

后续优先级可以根据真实模型上架需求调整。

---

# 最终推荐的实施决策

## 第一项，把协议模板做完整

一次预建：

```text
chat.completions@1
messages.create@1
responses.create@1
gemini.generate@1
embeddings.create@1
rerank@1
tools.fetch@1
```

加上现有的 Images、Ark Video、Speech、Search，共 11 个可维护操作。

## 第二项，把新增模型的工作压到一次元数据配置

```text
新增模型的可售渠道
        ↓
确认价格
        ↓
选择一个或多个北向入口
        ↓
填写模型能力与已知限制
        ↓
自动匹配模板
        ↓
自动生成参数表、Schema 和请求示例
        ↓
特殊情况才保存 Delta
```

运营人员日常最需要填写的字段收敛为：

```text
model_name
status
kind
endpoints
input_modalities
output_modalities
capabilities
context_length
max_output_tokens
```

说明、标签、厂商、许可和发布日期继续作为选型信息补充。

## 第三项，让广场 API 页成为第一位真实消费者

以这些可观察行为作为本轮完成标准：

- 新增普通 Chat 模型，声明入口后无需保存 Delta 即有文档。
- 同一模型可以切换 Chat、Messages、Responses 或 Gemini。
- 切换入口时，参数表和四语言示例同步变化。
- 修改模型最大输出限制后，文档中的对应约束自动变化。
- 修改图片 Delta 后，用户实际复制到的示例同步变化。
- 无法确认操作时，页面诚实显示未声明。
- 原 13 个图片契约、搜索契约、Ark 推导规则和别名继承全部保持。
- 不引入新表，不修改实际请求转发和计费链路。

---

**本次只读核查记录**

已核对 HEAD、指定设计文档、历史复核、Registry 全部 Go 文件与四个模板、模型及控制器实现、真实 DTO、渠道适配和转换路径、广场 API 页、契约编辑面板及相关测试。

实际执行的主要核查命令及结果如下。

```text
git rev-parse --short=9 HEAD
2ef78a0bc

cat .apiduo/sync-base
8542c9d6490b4330fe18160930f81ae7428bc777

tail -4 .apiduo/merge-budget.txt
files   377
blocks  1440
added   18922
deleted 6718

git diff --no-ext-diff --name-only HEAD | wc -l
0
```

文件归属通过 `git ls-tree -r --name-only <sync-base>` 核对。摘要体积通过内存合成数据与 `Zlib.gzip` 计算。

本次没有修改文件、提交或推送，没有访问生产或执行数据库写入。生产覆盖数据采用题目提供的测量结果。Go、Vitest、真实三库、markercheck 和生产升级验收均属于后续实施验证，本文中的合并预算增量及升级覆盖预测尚未经过实际实现验证。

---

# 8. 信息架构：对外广场与对内运营的「清晰、结构友好」

**本章调整前七章的交付优先级。模型调用契约是基础设施，最终验收对象是客户看到的模型广场，以及运营人员每天使用的模型管理界面。**

对外，客户应该能够迅速完成「找模型 → 比能力 → 看价格 → 复制调用示例」。

对内，运营应该能够迅速完成「发现缺口 → 补齐资料 → 确认调用方式 → 核对价格 → 检查对外效果」。

同一个模型的资料只维护一次，两端根据各自的使用目的展示不同的信息层级。

建议把本轮产品目标收敛为三个结果：

- **一张卡片看懂一个模型。**
- **一个详情页完成选型与接入。**
- **一个管理抽屉完成配置与验收。**

本章继续以 `2ef78a0bc`、`0.0.355` 为代码基线。为便于阅读，下文使用以下路径缩写。

| 缩写 | 实际目录 |
|---|---|
| `P/` | `web/src/features/pricing/` |
| `M/` | `web/src/features/models/` |
| `MP/` | `web/src/features/model-pricing/` |
| `PG/` | `web/src/features/apiduo-playground/` |
| `D/` | `web/src/features/models/components/drawers/` |

代码现状均附对应位置。以下布局、状态名称、接口扩展和验收阈值属于本轮设计建议。

---

## 8.1 「清晰、结构友好」的可验收标准

### 8.1.1 对外广场的核心判断

用户进入模型广场时，首先需要回答四个问题。

| 客户问题 | 应直接看到的信息 | 最大操作成本 |
|---|---|---|
| 这个模型能干什么？ | 用途、输入输出模态、关键能力 | 卡片直接看到 |
| 调用一次多少钱？ | 计费方式、价格、单位、适用分组或价格口径 | 卡片直接看到 |
| 能处理多长的内容？ | 上下文和最大输出，缺失时明确未知 | 卡片或详情概览 |
| 我现有的客户端能接吗？ | Chat、Messages、Responses、Gemini 等实际入口 | 卡片摘要，点击一次进入 API |
| 具体怎么调用？ | 实际路径、必填参数、可复制示例 | API 页面直接看到 |
| 这个模型稳定吗？ | 有时间范围的性能和成功率 | 查看性能页 |

建议采用一个简单的产品验收方法。

随机选择普通对话、推理、多模态、图片、工具、缺资料模型各若干个，向没有参与开发的使用者展示卡片 5 秒。

使用者应能正确回答：

1. 模型主要用途。
2. 输入输出类型。
3. 主要价格和计量单位。
4. 上下文大小，或该信息尚未提供。
5. 至少一个已确认的接入方式，或尚未提供调用文档。

建议以至少 5 名使用者、每人 10 张混合卡片进行验收，四项以上判断正确的卡片占比达到 90%。

这是产品可用性目标。DOM 自动化测试负责检查信息是否具备正确展示条件，不能代替真实的 5 秒识别测试。

### 8.1.2 当前卡片已经具备什么，还缺什么

现有卡片已经拥有相当完整的展示组件，优化重点应放在信息优先级和字段归类。

| 区域 | 当前展示 | 主要问题 | 代码依据 |
|---|---|---|---|
| 标题 | 图标、模型名、工具 API 标记、New | 普通模型缺少直接的用途分类 | `P/components/model-card.tsx:324-359` |
| 标题副行 | 厂商、许可、模态、上下文、流量占比、别名 | 六种不同性质的信息挤在同一行 | `model-card.tsx:360-413` |
| 描述 | 最多两行 | 缺失时没有结构化用途作为补充 | `model-card.tsx:439-444` |
| 能力 | `capabilities` 前四项，剩余 `+N` | 按存储顺序，未优先显示有区分度的能力 | `P/components/model-catalog-meta.tsx:60-98` |
| 标签 | 前两项与 `+N` | 未与能力、模态、用途去重 | `model-card.tsx:446-464` |
| 价格 | Token、按次、动态区间、缓存、折扣等 | 价格语义完整，但复杂条件影响扫描效率 | `model-card.tsx:120-319,467-485` |
| 分组 | 第一组和剩余数量 | 第一组不一定是卡片展示价格所依据的分组 | `model-card.tsx:487-510` |
| 端点 | 前两个 `supported_endpoint_types` | `openai` 等内部类型难以直接解释实际调用入口 | `model-card.tsx:512-532` |
| 性能 | 成功率、趋势、延迟、吞吐 | 需要区分有数据、无数据和时间范围 | `P/components/model-perf-badge.tsx:27-114` |
| 操作 | 对比、复制、详情、接入 | 已具备直接接入路径，值得保留 | `model-card.tsx:414-436,535-562` |

**最值得调整的是标题副行。**

当前 `vendor_name`、`license`、模态、上下文、热度、别名都用相近字号和视觉权重展示。

客户判断模型是否适用时，模态和上下文通常比流量占比、别名数量更重要。

建议把它们分成三层。

```text
身份信息    模型名、厂商、用途
选型信息    输入输出模态、上下文、关键能力
辅助信息    许可、发布时间、别名、热度
```

热度与别名可以继续展示，但应移至概览或折叠信息。

价格区、复制模型名、详情和接入按钮继续保持固定位置。

### 8.1.3 当前元数据组件存在的展示差异

`P/components/model-catalog-meta.tsx` 已经拆分出三个可复用组件。

- `ModelModalityFlow`，第 24–54 行。
- `ModelCapabilityChips`，第 60–98 行。
- `ModelContextLabel`，第 101–116 行。

当前三者在数据为空时分别返回 `null`。

完整的 `ModelCatalogMeta` 在第 123–160 行还包含 `max_output_tokens`，但卡片直接组合的是前三个子组件，实际卡片没有直接显示最大输出。

结合当前生产填充率：

| 字段 | 已填写 | 未填写 |
|---|---:|---:|
| 描述 | 74 | 27 |
| 输入输出模态 | 74 | 27 |
| 能力 | 23 | 78 |
| 上下文 | 22 | 79 |
| 最大输出 | 0 | 101 |
| 厂商 | 53 | 48 |
| 发布日期 | 7 | 94 |

如果直接把所有缺失字段替换成「暂无资料」，广场会出现大量重复提示。

建议只为影响选型的核心字段保留稳定位置。

| 缺失信息 | 对外展示 |
|---|---|
| 描述 | 允许不显示，优先使用已确认用途 |
| 输入输出模态 | 适用模型显示「模态待确认」 |
| 上下文 | 对话模型显示「上下文未声明」或 `—` |
| 最大输出 | 概览保留位置，显示 `—` |
| 能力 | 不虚构能力，必要时合并为一条「部分规格待确认」 |
| 许可 | 缺失时不显示徽章 |
| 发布日期 | 缺失时不展示 |
| 价格 | 固定价格区显示「价格未配置」 |
| API 契约 | 固定接入区显示「调用文档待补充」 |

工具、文件、图片等不适用上下文的商品直接省略对应指标，不能把不适用描述为资料缺失。

### 8.1.4 卡片与列表应该是同一份信息的两种密度

`P/components/pricing-table.tsx:72-100` 实际通过 `usePricingColumns` 构建列。

需要重点调整的文件是 `P/components/pricing-columns.tsx`。

当前真实列定义如下。

| 当前列 | 代码位置 | 建议 |
|---|---|---|
| 模型 | `pricing-columns.tsx:51-73` | 增加用途副标题 |
| 输入 → 输出 | `:75-82` | 保留，与卡片同源 |
| 上下文 | `:84-100` | 保留，缺失语义统一 |
| Type | `:102-114` | 明确叫「计费方式」 |
| Price | `:116-128` | 保留，标清单位 |
| Cached | `:130-139` | 保留，作为辅助价格 |
| 厂商 | `:141-167` | 可并入模型列副行 |
| 标签 | `:169-191` | 降为可选列 |
| 端点 | `:193-215` | 改为已确认调用入口 |
| 分组 | `:217-235` | 保留，优先显示当前选择 |

当前列表没有独立的模型能力列，用户在卡片模式看到的 `reasoning`、`vision`、`function_calling`，切换列表后无法直接横向比较。

建议用「关键能力」替代默认标签列。

现有表格已支持最小宽度与局部横向滚动，见 `P/components/pricing-table.tsx:109-136`。无需重新实现表格容器。

### 8.1.5 详情页三个 Tab 的职责边界

当前 `P/components/model-details.tsx:1611-1621,1690-1777` 已经定义三个正确的一级入口。

| Tab | 当前内容 | 推荐职责 |
|---|---|---|
| `overview` | 性能概要、价格、分组价格、模型元数据、相似模型 | 判断是否适合、多少钱 |
| `performance` | 真实指标、分组表现、趋势、可用性 | 判断运行质量与稳定性 |
| `api` | 代码示例、鉴权、静态参数表、限流说明 | 完成开发接入 |

保留三个 Tab，不新增顶层「规格」「计费」「文档」「能力」等平行入口。

当前 `overview` 内部已经存在可直接消除的重复信息。

| 事实 | 第一处 | 第二处 |
|---|---|---|
| 上下文 | `model-details.tsx:378-386` | `:575-583` |
| 最大输出 | `:388-396` | `:585-593` |
| 输入输出模态 | `:398-417` | `:499-522` |
| 模型能力 | `:467-498` | `:595-609` |
| 厂商 | `:676-680` | `:536-542` |
| 计费方式 | `:695` | `:544-548` |
| 性能概要 | `:275-308` | `model-details-performance.tsx:128-165` |
| 接口类型 | `model-details.tsx:558-564` | `model-details-api.tsx:85-105,132-147` |

目前概览没有重复展示完整请求参数表，重复主要发生在概览内部，以及概览的端点标签和 API 页的入口切换器之间。

还有两个容易被忽略的口径差异。

**第一，数值格式。**

`model-details.tsx:221-230` 的 `formatCatalogTokenCount` 与 `P/lib/catalog.ts:56-61` 的 `formatContext` 使用不同精度。

同一上下文可能在不同位置呈现 `131.1K` 和 `131K`。

建议保留一套紧凑格式，悬停或展开时显示完整整数与单位。

**第二，能力名称。**

`model-details.tsx:194-206` 自行维护 `CAPABILITY_LABEL_KEYS`，同时 `P/lib/catalog.ts:13-25` 已有 `CAPABILITY_LABEL`。

其中 `caching` 分别呈现为 `Prompt caching` 与 `Caching`。

建议统一使用 `P/lib/catalog.ts` 中的词表，在需要解释语义时增加单独说明。

### 8.1.6 当前 API 页哪些是真实数据，哪些是推测

| 信息 | 当前来源 | 判断 |
|---|---|---|
| 模型名 | `PricingModel.model_name` | 真实目录数据 |
| Base URL | `useStatus` 与页面 origin | 真实站点配置或回退 |
| 端点类型 | `supported_endpoint_types` | 真实系统输出，包含推导成分 |
| 请求路径 | 全局 `endpointMap[type]` | 可能与模型自己的路径不一致 |
| 参数名称 | `buildSupportedParameters` | 静态分类 |
| 参数类型、默认、范围 | 五套静态数组 | 未经过逐模型确认 |
| 示例 Body | `api-samples.ts` 手工构造 | 示例数据 |
| 鉴权说明 | 已有协议说明 | 通用操作指南 |
| 限流说明 | 按用户组与令牌策略描述 | 通用操作指南，无虚构限额 |
| 已生成契约 | `/api/pricing.operation_contracts` | 后端已有，当前 API 页未消费 |

代码依据：

- `P/components/model-details-api.tsx:69-118,186-206,312-361,367-380`
- `P/lib/mock-stats.ts:500-749,759-784`
- `P/lib/api-samples.ts:12-55,61-101`
- `model/pricing.go:62-65`
- `pkg/modelregistry/summary.go:3-31`

目前参数表说明称其依据登记的模型能力推断，见 `model-details-api.tsx:262-266`。

实际 `apiCategoryOf` 通过 `PROFILE_BY_NAME(model.model_name)` 和正则选择类别，见 `mock-stats.ts:759-767`。

因此即使已有 `Example` 徽章，也不能让客户确信当前显示的参数适用于所选入口。

### 8.1.7 对外可检查的验收标准

| 编号 | 验收行为 |
|---|---|
| E01 | 一张卡片只有一个模型主标题，复制得到完整调用名 |
| E02 | 真实双操作模型可直接看到两种用途或接入方式 |
| E03 | 对话模型上下文未知时仍保留规格位置 |
| E04 | 固定工具不出现上下文和模型输出 Token 占位 |
| E05 | 能力与标签不重复显示相同语义 |
| E06 | 卡片、表格、概览采用相同的模型能力和模态来源 |
| E07 | 相同价格条件下，卡片与表格的价格、单位一致 |
| E08 | 价格未配置、合法免费、动态定价三种状态可以区分 |
| E09 | 概览页的上下文、最大输出、模态、能力各展示一次 |
| E10 | API 页切换操作后，路径、参数表、请求体同时更新 |
| E11 | 无契约时保留 API 页面结构，不出现虚构 Chat 请求 |
| E12 | 360px 移动端下，无整页横向溢出，核心信息无需鼠标悬停 |

---

### 8.1.8 对内运营的核心判断

运营人员进入模型管理时，应该立即知道：

- 哪些模型已经展示给客户。
- 哪些模型有渠道但没有独立主档。
- 哪些模型缺少价格。
- 哪些模型的调用文档尚未确认。
- 哪些模型缺少影响选型的资料。
- 哪些问题可以批量处理。
- 哪些问题需要人工判断或更高权限。

当前已有多个可直接复用的状态来源。

| 信息 | 现有实现 |
|---|---|
| 主档是否存在 | `controller/model_meta.go:304-317` 的 `HasMetadata` |
| 是否配置过渠道 | `model/model_meta.go:208-221` |
| 是否存在启用渠道 | `model/model_meta.go:648-657` |
| 广场实际展示状态 | `model/model_meta.go:133-205` |
| 规则命中模型与分组 | `controller/model_meta.go:326-383` |
| 定价配置 | `MP/api.ts:107-130` |
| 契约来源和版本 | `model/apiduo_model_contract.go:246-260,319-354` |
| 缺少或过期契约 | `controller/apiduo_model_contract.go:152-221` |

这些状态目前散落在不同页面和不同接口中。

运营最缺的是一份按具体模型组织、能够直接操作的检查结果。

### 8.1.9 当前模型管理表格的调整方向

`M/components/models-columns.tsx` 已定义完整管理列。

实际默认显隐由 `M/components/models-table.tsx:168-194` 决定。

| 当前列 | 现有作用 | 建议 |
|---|---|---|
| `model_name` | 模型、厂商、匹配规则或缺主档提示 | 保留 |
| `pricing` | 查看与编辑价格 | 保留，增加配置状态 |
| `square_state` | 实际广场展示结果 | 保留 |
| `connections` | 可用渠道、分组数量 | 保留，增加异常原因 |
| `tags` | 自由分类 | 默认隐藏或并入资料详情 |
| `sync_official` | 是否允许同步 | 默认隐藏，保留筛选 |
| `status` | 是否允许展示 | 保持默认隐藏，保留策略筛选 |
| `endpoints` | 显式 JSON 声明 | 保留为高级列 |
| `description` | 描述 | 保持可选列 |
| `id`、时间戳 | 排查与审计 | 保持可选列 |

代码依据为 `models-columns.tsx:78-129,130-227,228-280,281-362`。

建议新增两个核心状态列，并增强现有价格列。

| 新展示列 | 示例 |
|---|---|
| 调用方式 | `Chat · Messages`、`自动匹配`、`需确认` |
| 配置检查 | `已齐备`、`缺 2 项资料`、`1 项需处理` |
| 定价，增强原列 | `已配置`、`部分未配置`、`未配置`、`无查看权限` |

能力未确认、模态缺失、上下文缺失归入「配置检查」展开项。

不建议把每个元数据字段都增加为独立状态列。

### 8.1.10 必须保留「展示状态」与「配置状态」的独立性

`model/model_meta.go:160-175` 当前根据元数据政策和可用渠道计算：

```text
visible
hidden
unavailable
partial
```

`M/components/model-square-status.tsx:21-55` 已正确解释这些状态。

例如：

| 广场状态 | 配置检查 | 含义 |
|---|---|---|
| 已展示 | 已齐备 | 已正常提供选型资料与接入说明 |
| 已展示 | 缺少价格 | 当前能在广场看到，但价格仍待配置 |
| 已展示 | 文档待确认 | 当前有可用供给，调用说明不完整 |
| 已隐藏 | 已齐备 | 运营主动隐藏 |
| 无可用渠道 | 资料已齐 | 供给缺口 |
| 部分展示 | 存在缺口 | 匹配规则下不同具体模型状态不同 |

**不能把 `ready` 直接写回 `status`，也不能用完整度评分自动上下架。**

`D/model-mutate-drawer.tsx:528-550` 已明确提示广场展示政策不会改变 API 访问权限，本轮保留该边界。

### 8.1.11 当前编辑抽屉的心智负担

现在的抽屉顶层分为元数据、定价、渠道与分组，见 `D/model-mutate-drawer.tsx:230-276`。

元数据页内部顺序大致是：

```text
基本信息
    模型名、描述、图标、厂商、标签
选型字段
    上下文、输出、模态、能力、日期、类型、许可
模型调用契约
匹配规则
端点配置
状态与同步
```

代码位置：

- `D/model-mutate-drawer.tsx:295-419,421-576`
- `D/model-catalog-fields.tsx:35-227,230-234`
- `D/model-contract-panel.tsx:297-358`

这里存在四个影响操作效率的结构问题。

1. `kind` 在选型字段后半部分出现，运营已经浏览了可能完全不适用的 Token、模态和能力表单。
2. 端点声明排在调用契约之后，运营需要在两个分离区域理解同一个北向操作。
3. 新建模型尚无 ID 时不显示契约面板，首次上架前缺少调用形状预览。
4. 模板 ID、revision、参数覆盖和 JSON 扩展直接面向运营，基础配置与高级例外混在一起。

当前 `D/model-contract-panel.tsx:37-76,165-191` 直接显示模板版本、继承关系及模板 ID。

`D/model-contract-fields.tsx:167-230` 将模板参数、扩展 JSON、提示词限制和异步开关放在同一编辑区域。

这些能力应该保留，但默认界面需要转换为运营语言和渐进展开。

### 8.1.12 对内可检查的验收标准

| 编号 | 验收行为 |
|---|---|
| I01 | 列表无需打开抽屉即可判断展示状态、定价状态、调用入口和资料缺口 |
| I02 | 点击「缺 2 项」能看到两个具体缺口和处理入口 |
| I03 | 点击缺口后一次进入对应抽屉分区并定位字段 |
| I04 | 新增普通 Chat 模型不要求填写模板 ID 或 Delta |
| I05 | 新增第二个入口不会清除第一个入口 |
| I06 | 自动匹配且无需额外限制的模型显示正常状态 |
| I07 | 已保存覆盖、别名继承、自动匹配三种来源可区分 |
| I08 | 缺主档的可售模型能直接进入建档流程 |
| I09 | 批量操作明确显示成功、失败、跳过与待复核数量 |
| I10 | 无定价权限的运营仍可完成资料与入口配置 |
| I11 | 无定价权限、请求失败、真实未配置不会混为同一状态 |
| I12 | 保存后可以直接检查对外预览，未保存的其他分区草稿受到保护 |

---

## 8.2 单一真源：对外与对内读同一份事实

### 8.2.1 当前事实的分散点

| 数据来源 | 拥有的信息 | 当前可能出现的不一致 |
|---|---|---|
| `model/model_meta.go:40-86` | 主档、描述、模态、能力、上下文等 | 后台填写后，API 参数表仍然按名称推断 |
| `model/model_catalog.go:174-249` | 可售目录与选型字段 | 目录中的端点类型包含渠道推导结果 |
| `model/pricing.go:317-409,530-569` | 定价快照、端点类型、价格缺失、操作摘要 | 端点类型与真实操作支持范围不同 |
| `model/apiduo_model_contract.go:319-426` | 有效调用契约 | 显式单项与多操作推导需要统一 |
| `P/lib/mock-stats.ts:500-784` | 静态参数分类 | 与后台 Delta、模型能力可能矛盾 |
| `P/lib/api-samples.ts:12-55` | 手写请求体 | 与实际默认值、枚举、执行方式可能矛盾 |
| `mcp/protocol_model.go:32-97` | MCP profile 和可调用参数 | 与 HTTP 契约独立维护 |
| `PG/v2/capabilities.ts:108-194` | 图片尺寸、张数、参考图限制 | 名称规则与后台图片契约可能不同 |
| `MP/pricing.ts:53-116` | 管理端有效定价展示 | 与面向具体客户的分组或折扣价格口径不同 |
| `P/components/model-details.tsx:194-230` | 详情页本地词表和格式化 | 与列表和卡片现有词表重复 |

建议将每个事实的维护归属和展示归属明确分开。

### 8.2.2 每个事实的唯一归属

| 事实 | 唯一维护来源 | 对外读取 | 对内读取 |
|---|---|---|---|
| 模型调用名 | `models.model_name` 与实际能力名称 | `PricingModel.model_name` | 精确主档与渠道行 |
| 模型类型 | `models.kind` | 目录 | 主档 |
| 模型描述 | `models.description` | 目录 | 主档 |
| 厂商 | `vendor_id` 与厂商记录 | 厂商展示投影 | 厂商关联配置 |
| 别名 | `models.alias_of` | 聚合后的别名 | 别名关系及覆盖来源 |
| 输入输出模态 | `input_modalities`、`output_modalities` | 目录 | 主档枚举 |
| 模型能力 | `capabilities` 与明确能力证据 | 已确认能力 | 已确认、未知、明确不支持 |
| 上下文 | `context_length` | 目录 | 主档 |
| 最大输出 | `max_output_tokens` | 目录与有效参数限制 | 主档及收紧依据 |
| 运营标签 | `models.tags` | 用途补充和搜索 | 自由分类编辑 |
| 支持入口 | 模型端点声明与渠道路由证据 | 操作摘要 | 操作候选和证据 |
| 请求参数 | Registry 有效契约 | `operation_contracts.params` | 有效契约与人工差异 |
| 参数默认值 | 模板及合法 Delta | `params.default` | 参数限制编辑器 |
| 请求示例 | `modelregistry.Example` 与请求投影 | 四语言生成器 | 同一请求示例 |
| 异步执行 | 有效契约与执行路由 | 提交与轮询地址 | 执行方式选择 |
| 基础定价 | 现有定价配置及有效价格解析 | pricing | 定价管理 |
| 分组及个人价格 | 实际身份与定价规则 | 当前用户价格 | 按权限查看 |
| 广场展示结果 | `FillModelSquareStates` 等现有状态计算 | 可见目录 | `square_state` |
| 性能表现 | 性能统计接口 | 性能摘要与趋势 | 只读参考 |
| MCP 开启和优先级 | `mcp_model_profiles` | 不进入普通 HTTP 文档 | MCP 管理 |
| Playground 交互选项 | 已确认模型限制与页面交互策略 | 调试控件 | 不作为模型真源 |

对应的主要实现依据为 `model/model_meta.go:40-86,133-205`、`model/model_catalog.go:216-243`、`model/model_pricing_config.go:173-225,252-343`、`pkg/modelregistry/example.go:5-49`、`pkg/modelregistry/summary.go:3-31`。

### 8.2.3 建立统一的模型事实投影

建议在模型层组装一份只读的有效事实，再分别输出面向客户和运营的视图。

```text
              模型主档 models
                    │
        ┌───────────┼───────────┐
        │           │           │
    渠道与分组    契约与模板    定价配置
        │           │           │
        └───────────┼───────────┘
                    │
               有效模型事实
                    │
        ┌───────────┴───────────┐
        │                       │
     对外展示                    对内运营
        │                       │
  当前身份可见范围           全部管理候选
  有效价格及单位             定价检查状态
  已确认调用入口             已声明和待确认入口
  已确认能力                 能力缺口
  参数与调用示例             来源、冲突、修复动作
```

建议复用前七章的 `ContractCandidates` 和 `ResolveForModel`。

新增自有文件 `model/apiduo_model_authoring.go`，负责把已解析事实转换为运营检查结果。

不允许在 React 列表、React 抽屉、Agent gaps 三处分别维护完整度计算规则。

### 8.2.4 接口选择

推荐保持现有接口边界。

| 场景 | 数据来源 |
|---|---|
| 公开广场 | `GET /api/pricing` |
| 公开选型资料 | `GET /api/models` |
| 公开调用文档 | `pricing.data[].operation_contracts` |
| 管理列表 | `GET /api/models/`、`GET /api/models/search` |
| 管理检查 | `GET /api/apiduo/model-authoring/gaps?view=authoring` |
| 单模型主档 | `GET /api/models/:id` |
| 操作与参数 | `GET /api/apiduo/model-contracts?model_id=...` |
| 管理定价 | `GET /api/option/model_pricing` |
| 供应商定价异常 | `GET /api/option/model_pricing/issues` |

当前公开目录和管理列表虽然路径相似，实际权限和职责不同。

- `/api/models` 位于 `router/api-router.go:36-45`，受广场模块访问政策控制。
- `/api/models/`、`/api/models/search` 位于 `router/api-router.go:463-473`，使用管理员权限。
- 契约与 gaps 位于 `router/apiduo_routes.go:270-291`。
- 管理定价位于 `router/api-router.go:254-270`，使用 `RootAuth()`。

**不建议在公开 `/api/models` 增加一个可返回运营诊断的 `view=authoring`。**

应在既有管理员 gaps 上扩展视图参数。

公开页面无需访问任何管理员接口。

### 8.2.5 前端数据如何统一

当前 `P/hooks/use-pricing-data.ts:82-190` 已按 `model_name` 合并：

- `pricing.data`
- `catalog.data`
- `vendors`
- `usage`
- 分组倍率和个人折扣

其中第 149–150 行的 `...model` 已保留后端新增字段。

建议新增自有模块 `P/lib/model-display.ts`，只负责展示信息整理。

| 展示结构 | 内容 |
|---|---|
| `identity` | 名称、厂商、类型、许可、别名 |
| `useCases` | 从有效 operation 映射的用途 |
| `modalities` | 输入输出及未知状态 |
| `capabilities` | 排序、去重、分组后的能力 |
| `limits` | 上下文、最大输出、适用性 |
| `operations` | 可展示入口及其调用形状 |
| `pricingState` | 已配置、部分缺少、未配置 |
| `displayTags` | 去除重复语义后的运营标签 |
| `documentationState` | 完整、部分、未声明 |

保持 `P/lib/price.ts:101-160`、`P/lib/dynamic-price.ts:199-204` 和 `P/lib/plugin-pricing.ts:57-88` 的真实价格处理职责。

卡片、列表、概览和对比页均使用相同的展示结构。

### 8.2.6 价格口径必须统一解释

当前 `P/lib/model-helpers.ts:39-93` 的 `getDisplayGroupRatio` 会在没有特定分组时计算当前用户能够获得的最低有效倍率。

而 `P/components/model-details.tsx:745-768` 的 `PriceSection` 明确使用基础倍率 `1`。

`P/index.tsx:238-268` 给卡片和列表传入 `selectedGroup`，但第 424–440 行打开详情抽屉时没有传递相同的选择条件。

因此客户可能看到：

```text
卡片                 ¥1.20 / 1M
详情基础价           ¥2.00 / 1M
详情某分组           ¥1.20 / 1M
```

三个值可能都正确，但客户容易理解为价格发生变化。

建议调整为：

```text
您的价格             ¥1.20 / 1M
适用分组             standard
基础价格             ¥2.00 / 1M
其他分组与供应方     展开查看
```

未选择具体分组时标注「当前可用最低价」或对应条件下的价格区间。

选择分组后标注「当前分组价」。

基础价格、分组价格、个人折扣不得混用标签。

`controller/pricing.go:16-44,46-73` 已经执行身份分组过滤与折扣投影，管理端也不能用完整定价配置代替某个客户实际可见的价格。

### 8.2.7 筛选、统计与展示必须同源

如果卡片显示「已确认支持 Messages」，侧栏筛选就必须能够找到这张卡片。

当前存在四个需要一起考虑的消费点。

| 位置 | 当前行为 |
|---|---|
| `P/components/pricing-sidebar.tsx:293-307` | 按 `supported_endpoint_types` 计数 |
| `P/lib/filters.ts:141-152` | 按端点类型筛选 |
| `P/lib/filters.ts:399-429` | 搜索模型能力和全局端点信息 |
| `P/index.tsx:190-193` | 使用全局 `endpointMap` 的 key 数量作为首页端点统计 |

建议将「已提供调用文档的入口」统一从 `operation_contracts` 读取。

保留旧端点类型筛选的 URL 兼容性，明确区分渠道协议候选和已确认入口。

首页统计按当前可见模型的 operation 去重计算。

Gemini 的不同模型路径、同一图片操作的同步和异步入口，不能无意中被统计为大量不同协议。

现有场景筛选 `P/lib/plaza.ts:202-253` 继续使用原始结构化事实。

卡片为了减少视觉重复而隐藏的标签，仍然可以用于搜索和已有场景规则，不修改数据库原始标签。

---

## 8.3 呈现层的具体结构

### 8.3.1 对外模型卡片

建议沿用现有卡片尺寸、网格、颜色和组件体系。

单卡的信息顺序固定为：

```text
┌──────────────────────────────────────────┐
│ [图标] demo-reasoner           [对比][复制] │
│        示例厂商 · 对话 · 开放权重           │
│                                          │
│ 文本 + 图片 → 文本        上下文 128K       │
│ [推理] [视觉] [函数调用] [+2]              │
│                                          │
│ 适合复杂推理、代码分析与多轮对话。           │
│                                          │
│ ┌──────────────────────────────────────┐ │
│ │ 按 Token 计费 · 当前可用最低价          │ │
│ │ 输入 ¥1.20       输出 ¥4.80 / 1M      │ │
│ │ 缓存读取 ¥0.30 / 1M                  │ │
│ └──────────────────────────────────────┘ │
│                                          │
│ 接入  Chat · Messages · Responses        │
│ 状态  99.8%                     详情  接入 │
└──────────────────────────────────────────┘
```

以上模型、价格和性能数字均为布局示例。

#### 卡片信息优先级

| 层级 | 信息 | 展示规则 |
|---|---|---|
| P0 | 模型名、用途、价格、单位 | 始终保留 |
| P0 | 输入输出、上下文 | 适用模型保留 |
| P1 | 推理、视觉、函数调用等关键能力 | 最多三至四项 |
| P1 | 已确认接入方式 | 最多三个，其他折叠 |
| P2 | 描述 | 最多两行 |
| P2 | 厂商、许可、New | 紧凑展示 |
| P3 | 标签、流量占比、别名、完整分组 | 详情或折叠展示 |

现有 `P/components/model-card.tsx:325-326,467-485,535-564` 已有内容区、价格区和底部操作区的分层结构，可以增量调整。

不需要重新设计整张卡片。

#### 特殊商品的卡片

| 商品类型 | 主要规格 | 价格 | 接入 |
|---|---|---|---|
| Chat | 上下文、输出、模态、推理 | 输入、输出、缓存 | Chat / Messages 等 |
| 图片 | 文生图、参考图、已确认尺寸或张数 | 每张或实际计费单位 | Images |
| 视频 | 已确认的时长、分辨率、执行方式 | 每秒、每次或任务价格 | 对应视频操作 |
| Embeddings | 输入类型、已确认向量维度 | 实际 Token 或调用价格 | Embeddings |
| Rerank | 查询与文档输入 | 实际定价单位 | Rerank |
| 语音 | 音色、格式等已确认限制 | 实际定价单位 | Speech |
| 固定工具 | 搜索、网页读取等用途 | 每次调用等 | Search / Fetch |

不能把所有商品都套进 Chat 规格框架。

当前 `model-card.tsx:346-353,385-386,446` 已对 `kind=tool` 做部分区分，应进一步按操作形状处理适用指标。

### 8.3.2 能力、模态、协议与标签如何去重

`P/lib/catalog.ts:27-54` 已经定义 `PROTOCOL_CAPABILITIES`、`CAPABILITY_ORDER` 和 `isProtocolCapability`。

直接复用这一分类，扩展到卡片、详情页和管理预览。

建议区分四类展示字段。

| 类别 | 示例 | 数据依据 |
|---|---|---|
| 用途 | 对话、图像生成、向量、重排 | 有效 operation |
| 模态 | 文本、图片、音频、视频 | input/output modalities |
| 能力 | 推理、视觉、联网搜索、代码执行 | capabilities |
| 调用特性 | 函数调用、JSON、流式、系统指令 | 能力与当前操作有效参数 |

去重顺序：

```text
结构化用途
    ↓
结构化模态
    ↓
已确认能力
    ↓
当前操作的调用特性
    ↓
剩余运营标签
```

例如模型具有：

```json
{
  "tags": "视觉,推理,多模态,代码,vision",
  "input_modalities": ["text", "image"],
  "output_modalities": ["text"],
  "capabilities": ["vision", "reasoning", "function_calling"]
}
```

建议最终展示：

```text
用途       对话
模态       文本 + 图片 → 文本
能力       推理、视觉、函数调用
标签       代码
```

「多模态」已由明确的输入输出说明覆盖，可以在卡片层隐藏。

标签去重应采用维护过的等价词映射，不能依靠任意关键词包含关系删除原始意义。

`vision` 与 `images.generate` 不能去重，因为它们分别表达理解图片与生成图片。

同样，`reasoning` 和 `reasoning_effort` 分别表达模型能力与可设置参数。

### 8.3.3 对外列表与对比页

建议列表默认列顺序调整为：

```text
模型 / 厂商
用途
输入 → 输出
上下文
关键能力
计费方式
输入 / 输出或按次价格
缓存
调用入口
分组
```

可选列：

```text
完整标签
发布日期
最大输出
许可
完整端点类型
```

`P/components/compare-dialog.tsx:139-207` 已经包含上下文、最大输出、模态、能力、端点和分组比较。

应将其中端点行更新为相同的操作展示投影，并按同一规则区分未知与不适用。

对比页面的最佳值计算继续排除未知值，避免把缺失上下文当成零参与比较。

### 8.3.4 对外详情页 Overview

建议的信息顺序：

```text
模型标题、厂商、用途、许可
模型描述

① 核心规格
   输入输出模态 / 上下文 / 最大输出 / 已确认能力

② 价格
   当前身份价格 / 基础价格 / 分组与供应方明细

③ 可用接入方式
   Chat · Messages · Responses     [查看调用文档]

④ 其他信息
   发布日期 / 别名 / 补充标签 / 适用分组

⑤ 相似模型
```

现有 `ModelBackendQuickStats`、`ModelBackendSignalsSection`、`ModelBackendProviderSection` 在 `P/components/model-details.tsx:632-639` 组合渲染。

调整为各自拥有互不重复的字段集合。

- `QuickStats` 保留定量指标。
- `SignalsSection` 保留模态和能力。
- `ProviderSection` 保留辅助信息。
- `ModelHeader` 保留身份、许可和复制操作。
- `OverviewSummaryGrid` 压缩为简短性能摘要或链接。

`knowledge_cutoff` 和 `parameter_count` 虽有前端渲染入口，见 `model-details.tsx:367,419-426,612-618`，当前 `model/model_catalog.go:226-242` 没有相应公开赋值来源。

首版不主动展示无数据来源的参数规模、知识截止日期，也不将它们纳入运营必填检查。

### 8.3.5 对外详情页 Performance

继续复用 `P/components/model-details-performance.tsx:80-117,143-255`。

其现有数据来自 `getPerfMetrics(model_name, 24)`。

重点保留：

- TPS。
- 平均延迟。
- 成功率。
- 分组表现。
- TTFT 趋势。
- 24 小时可用性。

建议将当前第 120–125 行统一的无数据展示细分为：

| 状态 | 展示 |
|---|---|
| 正在加载 | 固定结构的加载占位 |
| 尚无请求记录 | 该时间范围暂无性能数据 |
| 请求失败 | 暂时无法读取，允许重试 |
| 有有效记录 | 展示真实数值和时间范围 |

卡片最近成功率采样可能覆盖过去七天内最多 24 个有请求的小时，见 `P/components/model-perf-badge.tsx:61-66`。

详情页则使用实际最近 24 小时统计。

两者可以保留不同观察窗口，但必须标清范围，不能让客户误以为两张图应该完全一致。

### 8.3.6 对外详情页 API

这是本轮最优先完成的用户可见改动。

建议布局：

```text
API 接入

[ Chat ] [ Messages ] [ Responses ] [ Gemini ]

POST  /v1/messages                         [复制路径]
协议  Anthropic Messages
方式  同步 · 支持流式
说明  当前入口通过协议转换提供，部分高级字段受限

鉴权
x-api-key: $NEW_API_KEY

请求参数
┌────────────────┬──────────┬──────────┬──────────┐
│ 参数           │ 类型     │ 约束     │ 说明     │
├────────────────┴──────────┴──────────┴──────────┤
│ 必填参数                                         │
│ model            string      当前模型    调用名    │
│ messages         object[]    ≥ 1 项      对话消息  │
│ max_tokens       integer     1–8192      最大输出  │
├─────────────────────────────────────────────────┤
│ 可选参数                                         │
│ system           string                 系统指令  │
│ stream           boolean                流式输出  │
├─────────────────────────────────────────────────┤
│ 条件支持                                         │
│ temperature      number                 查看说明  │
└─────────────────────────────────────────────────┘

调用示例
[cURL] [Python] [JavaScript] [TypeScript]   [复制代码]

响应与轮询说明（按操作展示）
限流说明
```

组件职责建议如下。

| 组件 | 职责 |
|---|---|
| `ModelDetailsApi` | 管理当前 operation、示例语言和执行方式 |
| `OperationSelector` | 选择北向入口 |
| `OperationRoute` | 当前方法、实际路径、模型名位置 |
| `OperationParameters` | 必填、可选、条件参数分组 |
| `OperationSamples` | 四语言和复制 |
| `OperationNotice` | 未声明、协议转换、占位与能力限制 |
| `AuthSection` | 只解释当前入口需要的请求头 |
| `RateLimitsSection` | 保留通用分组与令牌策略说明 |

目前 `P/components/model-details-api.tsx:98-105` 将入口选择状态放在 `CodeSamplesSection` 内。

建议将其提升到 `ModelDetailsApi` 或同级自有操作组件，使参数表和代码示例共享状态。

已有 `Tabs`、`StaticDataTable`、`CodeBlock` 和 `CodeBlockCopyButton` 的使用位置见 `model-details-api.tsx:13-22,132-168,206-261`。

不重新实现代码编辑器、复制组件或通用表格。

#### 操作切换行为

| 操作 | 示例请求体 | 模型名位置 |
|---|---|---|
| Chat | `model + messages` | Body |
| Messages | `model + messages + max_tokens` | Body |
| Responses | `model + input` | Body |
| Gemini | `contents` | Path |
| Images | `model + prompt + 有效默认值` | Body |
| Search | `query` | 固定入口 |
| Fetch | `url` | 固定入口 |

切换时必须保持已选代码语言。

切换模型时不得残留上一模型的参数和调用地址。

建议在 `P/lib/search-params.ts:52-55` 的详情搜索结构上增加可选 `operation`。

可分享链接示意：

```text
/pricing/demo-chat?tab=api&operation=messages.create
```

现有 `P/components/model-details.tsx:1865-1875` 已支持将 Tab 写回 URL。

需要同步处理第 1625–1634 行的 `useModelShareUrl`，确保切换入口后复制链接包含最新查询参数。

#### 未声明状态

```text
API 接入

调用入口       尚未确认
请求参数       当前模型尚未提供经过确认的参数说明
调用示例       暂无可复制示例

鉴权与限流     查看网关通用说明
```

已确认部分操作、其他操作仍未确认时，优先展示已有可用文档。

禁止为了补满切换器而生成未经确认的入口。

已声明路径但暂无参数形状时，可以展示路径及说明，禁用代码复制。

`Example` 徽章继续用于兼容推导或示意内容。模板登记、明确配置、实际运行验证三个概念不能混淆。

### 8.3.7 对内管理列表

建议默认视图如下：

```text
模型管理

[全部] [待处理] [资料不全] [入口待确认] [价格缺失]

搜索模型…      厂商 ▾   广场状态 ▾   配置检查 ▾

模型             广场状态   调用方式          定价        配置检查       操作
────────────────────────────────────────────────────────────────────────
demo-chat        已展示     Chat · Messages   已配置      已齐备         编辑
demo-reasoner    已展示     Chat              已配置      缺 2 项资料    补全
demo-image       已展示     Images            未配置      1 项待处理     配置价格
demo-new         已展示     需确认            已配置      缺少主档       建档
demo-video       无渠道     Ark Video         已配置      渠道不可用     查看渠道
demo-tool        已展示     Fetch             已配置      已齐备         编辑
```

当前列表使用服务端分页和服务端过滤，见 `M/components/models-table.tsx:105-150,168-194`。

新增「待处理」等过滤必须先在服务端计算全部候选，再过滤、统计、分页。

不能只请求当前页的 10 或 20 个模型，在前端过滤后显示成全站缺口。

已有类似实现可以参考 `controller/model_meta.go:44-76` 对 `square_state` 的处理顺序。

### 8.3.8 运营需要哪种完整度指标

**建议使用状态徽标和可解释的缺口数量，不设置统一百分制分数。**

普通 Chat、图片、文件和固定工具的适用字段差异很大。

一个缺失价格的模型，即使填写了 99% 的描述信息，也不能被认定为商业配置已齐备。

一个固定工具没有上下文、最大输出和开源许可，可能已经完整。

建议使用以下总体状态。

| 内部值 | 运营文案 | 判定 |
|---|---|---|
| `ready` | 已齐备 | 适用的必要检查全部完成，无阻断与待确认项 |
| `needs_info` | 资料待补 | 已有基本调用方式，仍缺少适用的选型事实 |
| `needs_review` | 需确认 | 操作、能力、限制或继承关系有待判断 |
| `blocked` | 有待处理项 | 有会影响上架准备、价格或文档可靠性的关键缺口 |
| `unknown` | 检查未完成 | 权限不足或依赖数据暂时不可用 |

允许在抽屉内显示分项进度。

```text
基础资料       4 / 5
模型规格       3 / 5
调用方式       2 / 2
定价检查       已配置
渠道供给       已启用
```

分母根据模型类型与实际操作计算。

可选资料缺少可以只生成 `info`，不阻止 `ready`。

### 8.3.9 模型类型对应的资料检查规则

| 检查项 | 对话 | 图片 | 视频 | 向量 / 重排 | 固定工具 |
|---|---|---|---|---|---|
| 具体调用身份 | 必需 | 必需 | 必需 | 必需 | 必需 |
| 可用渠道 | 必需 | 必需 | 必需 | 必需 | 必需 |
| 有效价格 | 必需 | 必需 | 必需 | 必需 | 必需 |
| 可解释的北向入口 | 必需 | 必需 | 必需 | 必需 | 必需 |
| 描述 | 建议 | 建议 | 建议 | 建议 | 建议 |
| 输入输出模态 | 建议 | 建议 | 建议 | 适用部分 | 不适用 |
| 上下文 | 建议 | 不适用 | 不适用 | 有依据时填写 | 不适用 |
| 最大输出 Token | 建议 | 不适用 | 不适用 | 不适用 | 不适用 |
| 能力确认 | 按协议 | 按用途 | 按用途 | 按用途 | 按工具 |
| 数量、尺寸、时长限制 | 不适用 | 按协议 | 按协议 | 不适用 | 按工具 |
| 许可 | 可选 | 可选 | 可选 | 可选 | 不适用 |
| 发布时间 | 可选 | 可选 | 可选 | 可选 | 可选 |
| 人工 Delta | 有例外才需要 | 有例外才需要 | 有例外才需要 | 有例外才需要 | 有例外才需要 |

这里的「必需」用于运营准备检查，不改变当前网关对可售模型和实际请求的判定。

来源字段与现有支持范围见 `model/model_meta.go:40-86,270-305`、`pkg/modelregistry/spec.go:19-65`。

### 8.3.10 重新组织模型编辑抽屉

建议调整为四个面向业务的分区。

```text
┌────────────────────────────────────────────────────────┐
│ demo-chat                         已展示 · 缺 2 项资料  │
│                                                        │
│ [基础资料] [调用方式] [定价] [渠道与分组]               │
│                                                        │
│ 待补充                                                  │
│ ⚠ 最大输出 Token 未填写                       [去填写] │
│ ⚠ Messages 入口需要确认                       [去确认] │
│                                                        │
│ ────────────────────────────────────────────────────── │
│                                                        │
│              当前分区内容                              │
│                                                        │
│ ────────────────────────────────────────────────────── │
│ 预览对外效果                      关闭   保存当前修改   │
└────────────────────────────────────────────────────────┘
```

现有三 Tab 容器位于 `D/model-mutate-drawer.tsx:246-276`，分区入口来自 `M/components/models-dialogs.tsx:26-36`。

#### ① 基础资料

按运营的填写顺序组织：

```text
商品身份
    模型名 / 商品类型 / 厂商 / 别名

客户看到的介绍
    图标 / 一句话描述 / 标签

模型规格
    输入模态 / 输出模态
    上下文 / 最大输出
    模型能力 / 调用特性

其他资料
    许可 / 发布日期

高级设置
    匹配规则 / 展示策略 / 同步策略
```

`D/model-catalog-fields.tsx:91-148` 当前使用 `TagInput` 输入结构化模态与能力。

建议改为枚举多选或分组勾选，选项来自 `GET /api/models/schema`。

该接口已通过 `controller/model_meta_patch.go:226-249` 输出合法能力、模态、kind 和 license 枚举。

自由标签保留 `TagInput`。

运营不应手动记忆 `function_calling` 和 `structured_output` 的拼写。

#### ② 调用方式

将目前分散的端点声明和契约面板合并到同一分区。

```text
此模型支持哪些调用方式？

☑ OpenAI Chat       POST /v1/chat/completions    已声明
☑ Claude Messages   POST /v1/messages            需确认
☐ OpenAI Responses  POST /v1/responses
☐ Gemini 原生       POST /v1beta/models/...

当前操作  OpenAI Chat

参数说明                                      自动匹配
    model                     必填
    messages                  必填
    max_tokens                最大 8192
    stream                    支持
    tools                     需确认

[查看客户调用示例]

▸ 为这个模型设置特殊限制
▸ 高级配置与版本信息
```

「声明调用入口」修改模型元数据中的 `endpoints`。

「设置特殊限制」才修改 `apiduo_model_contracts`。

界面要明确告诉运营这两个动作分别会保存什么。

### 8.3.11 工程词转换成运营语言

| 当前概念 | 默认运营文案 | 高级信息 |
|---|---|---|
| `Operation contract` | 调用方式与参数 | 调用契约 |
| `Template` | 标准调用格式 | `chat.completions@1` |
| `Delta` | 本模型的特殊限制 | 原始差异 JSON |
| `Revision` | 保存版本 | `revision=7` |
| `template_source=template` | 自动匹配 | 推导证据 |
| `template_source=contract` | 已单独配置 | 模板与差异 |
| `template_source=alias` | 继承自主模型 | `inherited_from` |
| `outdated=true` | 有新格式可用 | 当前版本与建议版本 |
| `required` | 调用时必须填写 | Schema required |
| `enum` | 允许的取值 | 原始枚举 |
| `max_items` | 最多可传几项 | 数组约束 |
| `async` | 提交后查询结果 | 提交与轮询地址 |
| `Reset overrides` | 恢复标准配置 | DELETE 与版本检查 |
| `Valid contract` | 参数配置校验通过 | 完整校验结果 |
| `JSON schema` | 开发者数据结构 | 完整机器可读结构 |

`D/model-contract-preview.tsx:51-112` 当前展示参数表、Example、MCP parameters 和 JSON schema。

建议默认只展开客户看到的参数表与请求示例。

MCP 投影、完整 Schema、版本信息和原始 Delta 放入「高级配置」。

### 8.3.12 操作声明和参数收紧的交互

运营选择 `OpenAI Chat` 后，系统自动提供：

- 北向路径。
- 模型名位置。
- 必填项。
- 已确认可选参数。
- 参数说明。
- 生成的调用示例。

普通模型无需点击「保存契约」。

特殊模型才展开差异编辑。

例如：

```text
为这个图片模型设置特殊限制

参数               标准范围          当前模型          来源
生成张数           1–128             1–4              人工设置
输出格式           URL / Base64      URL              人工设置
参考图数量         未声明             最多 3 张         人工设置
提示词长度         4000              4000             标准格式

[恢复标准配置]             [预览客户文档] [保存特殊限制]
```

当 `model_id` 仍不存在时允许选择入口预设和查看模板示例。

明确标注「保存基础资料后可设置特殊限制」。

当前 `D/model-contract-panel.tsx:315-318` 在没有匹配项时会选择模板列表第一项，对应测试位于 `M/__tests__/model-contract-panel.test.tsx:212-236`。

本轮建议有意调整该交互，默认进入「请选择调用方式」状态，避免未知模型打开即出现图片或其他无关参数。

同时保留三项约束。

1. 规则行只能查看和预览。
2. 别名首次创建本地覆盖前说明继承变化。
3. 已存在另一个操作的人工覆盖时，明确说明当前单行存储限制，禁止静默替换。

#### ③ 定价

继续复用 `ModelPricingPanel`，见 `D/model-mutate-drawer.tsx:612-662`。

定价分区顶部只增加状态摘要。

```text
定价状态       已配置 / 部分缺失 / 未配置 / 无权限
计费方式       Token / 按次 / 动态
基础价格       当前有效价格
供应方价格     已配置 2 项，待处理 1 项
```

现有 `model/model_pricing_config.go:368-392` 已定义供应方价格的 `unconfigured`、`incompatible`、`stale` 三类问题。

直接复用现有定价检查语义。

不得根据某个数值是否等于零判断价格是否配置，也不能只检查数据库是否存在人工价格覆盖。

#### ④ 渠道与分组

保留 `M/components/model-connections.tsx:11-80` 现有渠道、分组、端点和规则匹配列表。

建议增加「调用方式核对」。

```text
入口              模型声明          渠道证据          检查结果
Chat              已声明            匹配路由          一致
Messages          已声明            转换路径          需确认
Responses         未声明            存在候选          可补充
```

只显示管理权限允许查看的配置依据。

不要把内部渠道名称、上游地址、转换器详情和路由策略直接带入对外页面。

---

### 8.3.13 缺口视图扩展设计

现有 `GET /api/apiduo/model-authoring/gaps` 适合查找缺少人工契约和模板升级建议。

`controller/apiduo_model_contract.go:159-165` 当前只选择：

```text
status = 1
name_rule = exact
alias_of 为空
```

且只读取 `id`、`model_name`、`endpoints`。

第 178–180 行会跳过已经保存最新模板的模型。

第 196–201 行会跳过完全无法推导模板的模型。

第 210–218 行使用 `missing` 表示尚未保存单模型 Delta。

这与运营需要处理的缺口集合存在明显差异。

一个自动推导完全正确的模型可能出现在当前 missing 列表。

一个没有任何可用调用说明的模型反而可能不在列表中。

建议保留旧接口语义，新增：

```http
GET /api/apiduo/model-authoring/gaps?view=authoring
```

支持以下可选参数。

| 参数 | 用途 |
|---|---|
| `model_id` | 单模型检查 |
| `model_name` | 包含尚未建档的渠道模型 |
| `state` | `ready / needs_info / needs_review / blocked / unknown` |
| `severity` | `blocker / warn / info` |
| `code` | 只筛特定缺口 |
| `operation` | 只查看指定操作 |
| `square_state` | 复用当前广场状态 |
| `kind` | 模型、工具、文件 |
| `keyword` | 名称搜索 |
| `limit`、`offset` | 沿用当前分页上限 |
| `include_pricing` | 有对应定价读取权限时附加完整价格检查 |

### 8.3.14 示例响应

以下为建议的管理员扩展响应，示例身份拥有模型和定价读取权限。

```json
{
  "success": true,
  "data": {
    "view": "authoring",
    "total": 1,
    "limit": 50,
    "offset": 0,
    "summary": {
      "models": 1,
      "ready": 0,
      "needs_info": 0,
      "needs_review": 0,
      "blocked": 1,
      "unknown": 0
    },
    "items": [
      {
        "model_id": 42,
        "model_name": "demo-reasoner",
        "kind": "model",
        "has_metadata": true,
        "square_state": "visible",
        "state": "blocked",
        "checks": {
          "channel": "available",
          "pricing": "missing",
          "metadata": "incomplete",
          "operations": "partial",
          "capabilities": "unconfirmed"
        },
        "operations": [
          {
            "operation": "chat.completions",
            "template_id": "chat.completions@1",
            "state": "declared",
            "evidence": "declared",
            "needs_delta": false
          },
          {
            "operation": "messages.create",
            "state": "needs_review",
            "protocol_mode": "converted",
            "needs_delta": false
          }
        ],
        "gap_counts": {
          "blocker": 1,
          "warn": 2,
          "info": 1
        },
        "gaps": [
          {
            "code": "PRICE_MISSING",
            "severity": "blocker",
            "field": "pricing",
            "action": "open_pricing"
          },
          {
            "code": "OPERATION_UNCONFIRMED",
            "severity": "warn",
            "operation": "messages.create",
            "field": "endpoints",
            "action": "review_operation"
          },
          {
            "code": "CAPABILITY_UNKNOWN",
            "severity": "warn",
            "field": "capabilities.reasoning",
            "action": "review_capability"
          },
          {
            "code": "MAX_OUTPUT_UNKNOWN",
            "severity": "info",
            "field": "max_output_tokens",
            "action": "edit_metadata"
          }
        ]
      }
    ]
  }
}
```

单模型和列表使用相同的检查结果结构。

列表默认只展示摘要和数量，抽屉根据需要展示详细原因、建议值及引用依据。

`action` 必须是前端认识的有限动作枚举，不能由服务端返回任意可执行请求地址。

### 8.3.15 缺口严重级别与修复动作

| 严重级别 | code | 运营文案 | 建议动作 |
|---|---|---|---|
| `blocker` | `NO_AVAILABLE_CHANNEL` | 当前无可用渠道 | 查看渠道 |
| `blocker` | `PRICE_MISSING` | 尚未配置有效价格 | 配置价格 |
| `blocker` | `CONTRACT_INVALID` | 调用参数存在冲突 | 修正限制 |
| `blocker` | `NO_DOCUMENTED_OPERATION` | 尚未确认任何调用入口 | 选择调用方式 |
| `warn` | `METADATA_MISSING` | 缺少独立主档 | 建立主档 |
| `warn` | `OPERATION_UNCONFIRMED` | 部分入口需要确认 | 核对入口 |
| `warn` | `ENDPOINT_PATH_MISMATCH` | 声明路径与协议不符 | 核对路径 |
| `warn` | `CAPABILITY_UNKNOWN` | 关键能力待确认 | 编辑能力 |
| `warn` | `MODALITY_MISSING` | 输入或输出类型缺失 | 补充模态 |
| `warn` | `PRICING_PARTIAL` | 部分供应方价格缺失 | 查看定价异常 |
| `warn` | `MODEL_LIMIT_CONFLICT` | 模型限制与文档不一致 | 对照限制 |
| `info` | `DESCRIPTION_MISSING` | 可补充一句话描述 | 编辑介绍 |
| `info` | `CONTEXT_UNKNOWN` | 上下文未登记 | 补充规格 |
| `info` | `MAX_OUTPUT_UNKNOWN` | 最大输出未登记 | 补充规格 |
| `info` | `TEMPLATE_OUTDATED` | 有新版调用格式 | 预览升级 |
| `info` | `LICENSE_UNKNOWN` | 许可证信息未登记 | 补充许可 |

具体严重度由模型用途和影响范围决定。

只有一个操作出现冲突且仍有其他有效入口时，可以把模型整体降为 `needs_review`，同时阻止错误操作文档发布。

没有独立主档但已通过规则完整提供资料的模型，不应被无条件判为阻断。

无适用渠道但明确主动隐藏的历史模型，可以通过运营筛选排除，不占用默认待处理列表。

### 8.3.16 缺口候选集合与权限

建议复用以下已有数据来源。

- `model.SearchModelsWithChannels`，`model/model_meta.go:223-253`。
- `model.GetConfiguredModelChannels`，`model/model_meta.go:208-221`。
- `model.GetModelConnections`，`model/model_meta.go:648-657`。
- `model.FillModelSquareStates`，`model/model_meta.go:133-205`。
- `model.ListModelContracts`，`model/apiduo_model_contract.go:89-96`。
- `model.GetModelPricingSnapshot`，`model/model_pricing_config.go:252-343`。
- `model.GetModelPricingIssues`，`model/model_pricing_config.go:382-429`。

候选集合必须覆盖精确主档、可售但尚未建档的模型、别名与规则命中的具体模型。

规则行本身展示聚合状态，不直接复制为可保存契约的模型。

内部 `@` 路由名按照 `model/model_catalog.go:253-281` 的现有边界排除。

权限方面需要显式区分：

- 当前 gaps 使用 `model:read`，见 `middleware/apiduo_model_contract_routes.go:9`。
- 当前模型价格配置读取使用 `option:read`，见 `middleware/access_token_routes.go:158-162`。
- 管理定价路由还处于 `RootAuth()` 下，见 `router/api-router.go:254-270`。
- 前端管理列表已通过 `MP/api.ts:107-130` 限制价格配置查询。

新增完整定价检查必须保留相同的服务器权限边界。

没有权限时返回 `checks.pricing:"restricted"`，不允许通过 gaps 间接获得内部定价配置或供应商明细。

页面显示「定价待有权限人员确认」，不误报「价格未配置」，也不宣称所有检查已完成。

### 8.3.17 缺口面板的交互

列表层增加「待补全」视图。

```text
模型配置检查

需要处理  12       需确认  18       资料待补  35

[全部问题] [价格] [调用入口] [能力] [基础资料]

□ demo-a       缺少价格          [配置价格]
□ demo-b       调用方式未确认     [声明为 OpenAI Chat]
□ demo-c       缺少上下文        [填写]
□ demo-d       尚未建档          [建立主档]

已选 3 项       [批量补充资料] [预览影响]
```

以上数量为交互示意。

抽屉层增加单模型检查面板。

```text
配置检查                                       3 项

需要处理
  尚未配置价格                              [去配置]

需要确认
  已发现 Chat 候选入口                      [确认入口]
  是否支持推理                              [去确认]

已完成
  已有可用渠道
  已填写输入输出模态
  已生成基础调用示例
```

点击处理按钮应切换对应分区，并将焦点移动到目标字段。

现有 `M/components/dialogs/missing-models-dialog.tsx:43-61,104-135` 已具备缺模型列表、打开建档抽屉和同步入口。

建议复用其交互与现有 `Dialog`、`StatusBadge`、`LoadingState`、`ErrorState`。

原 `/api/models/missing` 只比较启用模型名与已存在的元数据名称，见 `model/missing_models.go:4-29`。

因此不能继续把该接口返回空列表解释为「所有模型配置完整」。

### 8.3.18 「确认不支持」需要真实的存储语义

这是前七章三态能力设计在运营界面落地时需要补充的约束。

当前 `model.Model.Capabilities` 是 CSV 字符串，见 `model/model_meta.go:52`。

合法能力列表只有正向枚举，见同文件第 278–282 行。

所以当前存储无法区分：

```text
尚未确认 reasoning
已明确确认不支持 reasoning
```

两者都表现为 `capabilities` 不含 `reasoning`。

建议首版提供以下动作。

| 操作 | 持久化行为 |
|---|---|
| 确认支持推理 | 合并写入 `capabilities:reasoning` |
| 暂不确认 | 不写入，保留待确认 |
| 当前操作不提供推理参数 | 在支持 `omit` 后隐藏 `reasoning_effort` |
| 确认整个模型不支持推理 | 首版不提供该持久化动作 |

如果运营必须永久记录「确认不支持」，再增加独立的负向能力存储与校验，例如后续设计 `unsupported_capabilities`。

此时需要数据库三库验证，并检查正向、负向能力互斥。

首版不得通过删除正向 capability、写入自由标签或添加一个空 Delta 来模拟完成确认。

### 8.3.19 批量补全与新增模型的完整流程

#### 增加一个普通模型

```text
1. 在渠道配置中加入调用名
2. 模型管理列表发现该模型
3. 选择「建立主档」
4. 填写用途、模态、能力、描述
5. 确认一个或多个调用入口
6. 保存元数据
7. 检查定价与渠道
8. 查看客户预览
9. 确认广场展示策略
```

当前 `M/lib/model-form.ts:50-75` 对新建表单默认设置 `status:true`。

而 `model/model_patch.go:100-160` 的按名 upsert 在缺省创建情况下保留零值状态。

两条入口的默认行为不同。

建议新增模型流程明确显示「保存后是否允许展示」，操作者能够在保存前确认，避免依赖不同接口的隐式默认值。

对于已经存在可售渠道的临时模型，还应提示「该模型可能已经能够在广场展示」。

#### 批量补充已有模型

1. 从缺口列表选择具有共同用途的模型。
2. 展示所选模型当前值与准备写入的新值。
3. 对不同原始值分组处理。
4. 调用 `POST /api/models/batch`，传 `dry_run:true`。
5. 显示预演成功、失败、冲突和覆盖影响。
6. 运营确认后提交实际修改。
7. 检查 `data.updated`、`data.failed`。
8. 刷新模型、目录、定价和契约检查。
9. 展示补全前后缺口变化，只保留未完成项。

`controller/model_meta_patch.go:82-102,157-218` 已支持最多 200 项、名称和 ID 去重、逐行失败以及 dry-run。

需要特别注意 `model/model_patch.go:193-222` 对 `endpoints`、`capabilities` 和模态都是字段整体替换。

因此「批量增加 Chat 入口」不能直接给所有模型覆盖同一个端点对象。

应按合并后的目标对象分组，或者逐个提交保留原值的补丁。

预演与实际提交之间也不能假设数据永久不变。发现主档发生变更时重新读取和确认影响。

#### 回填缺失主档

`POST /api/models/backfill` 当前返回 `created` 和 `skipped`。

`model/model_catalog.go:284-325` 会跳过已有主档、命中规则及保留的软删除名称，并为新增记录写入默认展示和同步状态。

因此：

- 「回填全部缺失主档」与「为当前选中模型建档」必须使用不同动作。
- 前者可以调用 backfill。
- 后者使用按名 upsert，不应触发全站回填。
- 回填成功后重新查询检查结果，不能把 `created` 数量直接当成已完成配置数量。

#### 保存后的完成确认

建议统一呈现：

```text
本次处理 20 个模型

成功保存        18
保存失败         2
已达到齐备状态   12
仍需确认         4
仍缺资料         2

[查看剩余问题] [查看对外效果]
```

成功保存与配置齐备必须分别统计。

现有契约保存后失效逻辑位于 `D/model-contract-panel.tsx:118-130`，元数据失效入口位于 `M/vendor-api.ts:80-86`，定价失效位于 `MP/api.ts:133-143`。

新增检查查询应统一加入相关失效链路。

### 8.3.20 对外效果预览

管理抽屉建议提供两个预览入口。

| 预览 | 内容 |
|---|---|
| 广场卡片预览 | 用途、模态、能力、上下文和价格状态 |
| 调用文档预览 | 实际入口、有效参数表和请求示例 |

优先复用广场的展示数据结构及组件。

草稿预览必须标明「尚未保存」。

涉及真实价格、渠道供给、别名继承和权限过滤的最终预览必须依据保存后的服务器结果。

现有 `controller/apiduo_model_contract.go:84-118` 的 preview 请求只接受模型 ID 或名称、模板和 Delta。

因此，尚未保存的元数据变更不能直接假定已经进入服务端契约预览。

首版采用「保存基础资料 → 重新解析 → 查看最终文档」即可。

不为实时预览新增跨价格、选路、元数据和契约的通用模拟执行接口。

---

## 8.4 与 11 模板、证据体系及消费切换的关系与优先级调整

### 8.4.1 调整 B0–B10 的产品优先级

| 原批次 | 对外清晰度 | 对内清晰度 | 调整后安排 |
|---|---|---|---|
| B0 旧行为回归 | 保护已有正确文档 | 保护已有配置 | 必须先做 |
| B1 Registry 扩展 | 支持真实路径与参数 | 支持可靠预览 | 优先实现必要子集 |
| B2 七个模板 | 扩大文档覆盖 | 减少重复配置 | 先四个对话入口，随后补剩余三个 |
| B3 操作证据 | 避免错误展示 | 给出确认依据 | 第一迭代必需 |
| B4 能力收紧 | 提高参数可信度 | 减少人工 Delta | 基础三态优先，复杂限制后置 |
| B5 管理 API 与 gaps | 间接改善资料质量 | 直接提供检查清单 | 拆出最小入口检查，与 B6 同步 |
| B6 广场消费 | **用户最直接感知** | 提供对外预览 | 提前至第一迭代 |
| B7 管理编辑器 | 提升后续文档准确性 | **运营最直接感知** | 提前端点选择和简化编辑 |
| B8 存量分类 | 决定实际覆盖数量 | 清理历史资料 | 首批展示前完成必要分类 |
| B9 MCP / Playground | 当前收益有限 | 降低长期维护成本 | 后置 |
| B10 静态源码清理 | 停止引用后无额外用户收益 | 无直接影响 | 独立维护批次 |

本章新增两项跨批次交付：

- **B6a，广场展示信息整理。** 卡片、表格、概览、价格口径与能力去重。
- **B7a，运营配置检查。** 列表状态、单模型缺口、批量预演与完成确认。

### 8.4.2 一个迭代内让用户看到广场明显变清晰

建议第一迭代按以下顺序实施。

| 顺序 | 最小交付 | 用户能直接感知的变化 |
|---|---|---|
| 1 | 卡片用途、模态、上下文、能力重新分层 | 一眼看出主要用途 |
| 2 | 清除概览重复规格，区分基础价与分组价 | 详情信息更短，更容易比较 |
| 3 | Chat、Messages、Responses、Gemini 四个模板及必要推导规则 | 常用接入协议具有真实请求形状 |
| 4 | API 页统一入口切换与四语言示例 | 选择哪个入口就显示对应参数 |
| 5 | 保留已有四种操作，补充未声明与未配置状态 | 图片、工具、未知模型均有合理展示 |
| 6 | 管理抽屉支持追加入口、自动匹配、查看客户文档 | 新模型无需直接编辑模板 JSON |
| 7 | 最小缺口检查与首批已确认模型补全 | 上线后有真实可用的模型文档 |

第一迭代需要同时完成最小的运营确认流程。

如果只发布四个模板和 API 页，而生产 101 个模型的 `endpoints` 仍全部为空，严格证据政策下可能有相当一部分模型仍显示「调用文档待补充」。

应在正式上线前通过只读分类确定首批对话模型和协议，再执行经过确认的数据补全。

该数据工作不需要给所有模型建立独立 Delta。

### 8.4.3 第二迭代完善运营效率

建议集中完成：

1. `embeddings.create@1`、`rerank@1`、`tools.fetch@1`。
2. 统一的 `view=authoring` 完整度检查。
3. 定价、供给、文档和资料四类缺口。
4. 列表状态筛选和批量操作。
5. 特殊参数限制、`omit` 和冲突处理。
6. 管理抽屉对外效果预览。
7. 其他现有模型的分组补全与数据复核。

其中 `tools.fetch@1` 实现成本很小，如果第一迭代时间允许，可以直接提前，保持两个固定工具的接入体验一致。

### 8.4.4 合并面与实施范围补充

按 `.apiduo/sync-base` 的 Git tree 核对，本章扩大的展示范围涉及额外上游文件。

| 文件 | 上游基线 | 建议处理 |
|---|---|---|
| `P/components/model-card.tsx` | 是 | 在现有整文件 `APIDUO:plaza` 块内精简 |
| `P/components/model-catalog-meta.tsx` | 否 | 承担主要规格和能力展示扩展 |
| `P/components/pricing-columns.tsx` | 是 | 在现有整文件块内调整列 |
| `P/components/pricing-table.tsx` | 是 | 尽量不改 |
| `P/components/model-details.tsx` | 是 | 收敛重复字段与价格口径 |
| `P/components/model-details-api.tsx` | 是 | 保留最小消费挂接 |
| `P/components/model-details-performance.tsx` | 是 | 状态细分可后置 |
| `P/components/compare-dialog.tsx` | 否 | 复用展示投影 |
| `P/lib/catalog.ts` | 否 | 复用能力词表与格式 |
| `P/lib/search-params.ts` | 否 | 增加可选 operation |
| `P/lib/filters.ts` | 是 | 保留旧过滤兼容，按需调整 |
| `P/components/pricing-sidebar.tsx` | 是 | 统一入口统计时处理 |
| `M/components/models-columns.tsx` | 是 | 状态列使用自有组件挂接 |
| `M/components/models-table.tsx` | 是 | 检查结果和筛选挂接 |
| `M/components/data-table-bulk-actions.tsx` | 是 | 增加批量补全入口 |
| `D/model-mutate-drawer.tsx` | 是 | 分区与草稿保护挂接 |
| `D/model-catalog-fields.tsx` | 否 | 主要资料表单实现 |
| `D/model-contract-*.tsx` | 否 | 操作和参数编辑实现 |
| `controller/apiduo_model_contract.go` | 否 | 扩展 authoring gaps |
| `model/apiduo_model_authoring.go` | 否，新文件 | 统一运营检查规则 |

前七章中针对核心契约功能的零增长预算目标仍保留。

本章增加的广场概览去重、管理表格和抽屉分区属于额外合并面，不能直接沿用原预算估算并宣称零增长。

建议将展示调整和运营调整分别核算，优先在自有文件落地，使用 `go run ./tools/markercheck -cost` 实测后决定拆批。

### 8.4.5 本轮明确不做

- 不重新设计整个广场的视觉风格、配色、导航或页面外壳。
- 不把卡片堆成完整的模型技术规格书。
- 不让客户直接阅读模板版本、Delta、revision 或渠道配置。
- 不让运营人员为了普通上架手写 JSON。
- 不引入统一百分制完整度评分。
- 不根据完整度自动上下架。
- 不要求每个模型都填写所有能力和所有元数据。
- 不将图片、工具、文件、向量模型按 Chat 的字段要求检查。
- 不将缺失能力自动解释为不支持。
- 不把定价权限扩展给普通模型管理员。
- 不新增包含所有模型、价格、权限、Schema 和渠道的大型注册中心接口。
- 不为了前端展示修改实际 relay、计费、渠道选择及请求验证。
- 不在本轮接管 MCP 与 Playground 的执行行为。
- 不为追求覆盖率写入大量没有实际差异的空契约。

### 8.4.6 验证依据与测试落点

优先扩展现有回归测试。

| 测试文件 | 本轮新增验收重点 |
|---|---|
| `P/__tests__/model-cards.test.tsx:82-188,294-356,380-514,955-1003` | 信息层级、能力去重、价格缺失与免费区分 |
| `P/__tests__/model-details-api.test.ts:12-137` | 操作切换、参数同步、四语言示例、无契约 |
| `P/__tests__/plaza-layout.test.tsx:40-75,206-236` | 首页统计、搜索、分页和布局 |
| `M/__tests__/model-listing.test.tsx:194-332,368-493,708-790` | 配置状态列、移动端、筛选以及权限 |
| `M/__tests__/metadata-editing.test.tsx:61-220,443-537` | 无主档模型、独立定价、保存与草稿 |
| `M/__tests__/model-contract-panel.test.tsx:212-238,299-300` | 未匹配模板状态、下拉选择、失效与预览 |
| `controller/apiduo_model_contract_test.go:62-141,528-587` | 缺口接口、三数据库、版本兼容 |
| `model/apiduo_model_contract_test.go:167-258` | 别名、双操作、视频推导与兼容行为 |

本章完成时实际只读核查结果：

```text
git rev-parse --short=9 HEAD
2ef78a0bc

git diff --no-ext-diff --name-only HEAD | wc -l
0
```

未修改工作区文件，未连接生产，未运行提交或发布操作。

本章给出的界面、检查状态及扩展响应均为设计目标，尚未执行 Vitest、浏览器布局测试、三库集成验证或真实用户可用性测试。

## 对外 / 对内清晰度验收清单

| 对外广场 · 客户与开发者 | 对内管理 · 运营 |
|---|---|
| □ 5 秒内能判断模型用途与主要价格 | □ 打开列表即可判断模型是否展示及是否配齐 |
| □ 模型名称完整可复制 | □ 可区分主档、渠道临时行、别名和匹配规则 |
| □ 输入输出模态具有明确方向和可访问名称 | □ 模态来自合法枚举，无需手写英文标识 |
| □ 对话模型上下文有值或明确显示未声明 | □ 缺上下文与最大输出能够直接定位到字段 |
| □ 工具和图片不出现无意义的 Chat 规格 | □ 不适用字段不计入资料缺口 |
| □ 能力、用途、模态与标签没有重复堆叠 | □ 模型能力与协议调用特性分组填写 |
| □ 卡片、表格、详情和对比的事实一致 | □ 管理预览直接复用客户展示数据 |
| □ 价格始终带有正确计量单位 | □ 能区分已有价格、缺少价格和部分供应方缺价 |
| □ 基础价、当前分组价和最低可用价标识清楚 | □ 无价格权限时不误报未配置 |
| □ 未配置价格与合法免费价格明确区分 | □ 价格数据读取失败时显示检查失败 |
| □ Overview 内同一规格只展示一次 | □ 同一模型事实只有一个主要编辑入口 |
| □ Performance 使用真实统计并标明时间范围 | □ 供给不可用时可以查看具体渠道原因 |
| □ API 页按实际 operation 切换入口 | □ 运营可以勾选或追加多个已确认的调用入口 |
| □ 切换操作后路径、鉴权、参数与示例同步 | □ 添加第二个入口不会覆盖第一个入口 |
| □ Messages 和 Chat 分别呈现各自请求形状 | □ 原生、转换和待确认入口可以区分 |
| □ Gemini 模型名在路径中，Body 无虚构 model | □ 操作预览展示真实方法、路径与 Body |
| □ Search 和 Fetch 不出现请求体 model | □ 固定工具无需配置 Chat 参数 |
| □ 参数分为必填、可选和条件支持 | □ 标准调用格式自动生效，无需保存空 Delta |
| □ 四种语言使用同一份有效请求示例 | □ 特殊限制能够预览、保存和恢复 |
| □ 缺少契约时保留页面结构且不生成错误请求 | □ 无法推导操作的模型进入待确认列表 |
| □ 异步图片展示正确的提交地址和轮询地址 | □ 契约冲突、版本升级及继承影响均有提示 |
| □ API 链接可分享并恢复当前操作 | □ 单模型缺口可一键跳转到对应分区 |
| □ 手机屏幕下无需横向滚动整个页面 | □ 手机端能查看配置检查结果并打开处理入口 |
| □ 价格、契约或性能加载失败时其他区域仍可用 | □ 批量补全支持预演、逐项失败和失败重试 |
| □ 不向客户暴露内部渠道及运营诊断 | □ 保存成功后重新检查，明确剩余缺口和对外效果 |