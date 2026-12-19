# 模型调用契约

契约描述客户端如何调用一个模型。管理员维护模板引用和参数差异，`pkg/modelregistry` 生成有效参数、JSON Schema、示例和 MCP 参数预览。[Agent 操作手册](agent-model-plaza-api.md#3c-调用契约与补全工作流)提供可执行的读、预演、写和撤销示例。

## 模板和继承

| 模板 ID | 推导端点 | 提交与查询 |
|---|---|---|
| `images.generate@1` | `image-generation` | POST `/v1/images/generations`，异步用 POST `/async/v1/images/generations` 和 GET `/async/v1/images/generations/{id}` |
| `video.ark.create@1` | 模型自身声明 `openai-video`，路径为 `/v1/contents/generations/tasks` 或 `/api/v3/contents/generations/tasks` | POST `/v1/contents/generations/tasks` 和 GET `/v1/contents/generations/tasks/{id}` |
| `audio.speech@1` | 仅显式引用 | POST `/v1/audio/speech` |
| `tools.search@1` | `deepseek-tools-search` | POST `/v1/tools/search`，请求体不传模型名 |
| `tools.fetch@1` | `deepseek-tools-fetch` | POST `/v1/tools/fetch`，只传 `url` |
| `embeddings.create@1` | `embeddings` 声明或入站路由 | POST `/v1/embeddings`，示例用文本输入 |
| `rerank@1` | `jina-rerank` 声明或入站路由 | POST `/v1/rerank`，传 `query` 和非空文本数组 `documents` |
| `messages.create@1` | `anthropic` 原生入口 | POST `/v1/messages`，示例包含 `max_tokens` |
| `gemini.generate@1` | `gemini` 生成入口 | POST `/v1beta/models/{model}:generateContent`，模型名只在路径中 |
| `responses.create@1` | `openai-response`，忽略 compact | POST `/v1/responses`，示例用文本 `input` |
| `chat.completions@1` | 标准 Chat 声明、入站路由或过渡白名单 | POST `/v1/chat/completions`，传非空 `messages` |

模板以 `operation@version` 标识，按表中顺序推导各操作的最新版本。公开摘要的 `protocol_mode` 为 `native`。`evidence` 区分四种依据。

- `explicit` 来自本地或继承契约。`source` 分别为 `contract`、`alias`，其余推导项均为 `template`。
- `declared` 来自本模型的 `endpoints`。字符串和 `{path,method}` 要匹配标准入口，旧数组使用默认路径。
- `configured` 来自渠道类型、匹配当前模型的入站路由或固定工具路由。上游地址和其他模型的自定义路径不能作为依据。单独的 Jina 标签不推导 Rerank，普通 OpenAI 标签不推导 Messages 或 Responses；通用聚合渠道（NewAPI、Sub2API）返回的协议标签，以及显式声明但路径不匹配的端点，都不作为原生路由依据。
- `inferred` 仅用于过渡期 Chat 示例。要求 `openai`、精确名称、`kind=model` 或空、输出模态为空或含文本，排除向量能力、嵌入或重排名称、图片视频等专用模型和端点。未确认、转换或冲突的候选可在管理端查看。

搜索模板的完整 JSON 如下。

```json
{
  "id": "tools.search@1",
  "operation": "tools.search",
  "version": 1,
  "title": "Web search",
  "description": "Search the web without a model in the request body.",
  "endpoint_types": ["deepseek-tools-search"],
  "method": "POST",
  "path": "/v1/tools/search",
  "execution": "sync",
  "model_selector": "none",
  "response_kind": "search",
  "required": ["query"],
  "params": {
    "query": {"type": "string", "note": "Search terms to look up.", "example": "koi pond care"},
    "count": {"type": "integer", "min": 1, "note": "Requested number of results. Omit to use the upstream default."}
  }
}
```

主库表 `apiduo_model_contracts` 包含主键 `id`、唯一的 `model_id`（关联 `models.id`）、保存时的 `model_name`、`template`、规范 JSON 文本 `delta`、`revision` 和 Unix 秒时间戳 `created_at`、`updated_at`、`deleted_at`。`deleted_at` 为非空列，默认 0 表示生效，正数表示删除时间。仅主节点在注册路由时执行幂等迁移并在成功后刷新定价快照，旧记录按生效处理。其他节点照常注册路由，表结构就绪后随定价刷新加载契约。读取时联查当前模型名，过滤已删除的模型和契约。管理 API 中 `contract.delta` 是对象，历史空字符串按 `{}` 返回，不返回 `deleted_at`。

同一 `model_id` 首次保存的版本为 1，更新和删除后重建都会在上一版本上加一。删除保留原行、版本和创建时间，只写入删除和更新时间。此时读取返回 `contract:null`，恢复继承或端点推导。重建用 `expected_revision:0`，复用原行，替换模板与差异，清除删除标记并重置创建和更新时间。

只有 `name_rule=0` 的模型可写，规则行只读。单行存储按以下九条规则兼容多操作。

1. 本地契约优先于主模型继承。
2. 已保存契约固定模板版本，有新版时标 `outdated=true`。
3. 缺少明确多操作声明时，已保存或继承的契约独占投影。
4. 本模型明确声明多个操作且包含已保存操作时，覆盖仅作用于该操作。
5. 其余明确声明且可发布的操作按空差异推导。
6. 每个操作只返回一次。
7. 别名的本地契约整体替换继承的覆盖。
8. 别名补充操作只看自身声明，示例始终代入别名。
9. 新增渠道弱标签不会扩大已有显式契约的范围。

方舟视频推导还会检查模型自己的 `endpoints`。`{"openai-video":"/v1/contents/generations/tasks"}` 和 `{"openai-video":{"path":"/v1/contents/generations/tasks","method":"POST"}}` 均可推导。仅渠道支持 `openai-video`、旧数组只声明类型或配置 Sora 路径 `/v1/videos` 时，读取、定价摘要和 `gaps` 都不会自动选择方舟模板。`endpoint_types` 仍列出全部端点。具体模型可显式保存方舟契约，摘要按完整端点列表匹配 `endpoint_type`。

## 模型能力与限制

能力有支持、不支持、未知三态。`capabilities` 缺项表示未知。明确不支持时移除对应参数，强制使用会报 `PARAM_UNAVAILABLE`。未知时保留必填字段，采样参数等列入 `conditional`，隐藏未确认的工具、推理、格式和流式选项。`function_calling` 开放工具参数及 Chat 的 `tool_choice`、`parallel_tool_calls`，`reasoning` 开放 `reasoning_effort`，`json_mode` 或 `structured_output` 开放 Chat 的 JSON Object 模式。`streaming` 开放 `stream` 或 Gemini 的 `stream_operation`，流式请求与异步轮询相互独立。

`max_output_tokens > 0` 与模板、差异上限取最小值，适用于 Chat、Messages、Responses 和 Gemini 的 `generationConfig.maxOutputTokens`。网关上限 1073741823 不代表模型容量。模型上限不注入默认值，`context_length` 不限制数组或字符数。Chat 形状未知时只列条件参数 `max_tokens`，可通过差异选择 `max_completion_tokens`。两者同时必填或带默认值会报 `PARAM_CONFLICT`。

## 差异与校验

例如把搜索结果限制到五条并默认取三条，提交的 `delta` 如下。

```json
{"params":{"count":{"max":5,"default":3}}}
```

差异只接受 `params`、`limits`、`async`。省略 `delta`、传 `null` 或 `{}` 都表示无差异，存为 `{}`。`params` 中的参数类型为 `string`、`integer`、`number`、`boolean` 或 `array`。已有参数保留模板类型，允许收紧约束、追加必填、设置默认值和备注。扩展参数必须给类型。所有模板都保留只读参数名 `model`，即使是没有模型选择器的 `tools.search@1` 也不能添加它。`async` 在 `sync_or_async` 下默认关闭。

模板用 `item_type` 指定数组元素类型，可选 `string`、`integer`、`number`、`boolean`、`object`。未指定时默认为 `string`，扩展数组也遵循此默认值。图片 `image` 的元素是字符串，方舟 `content` 的元素是对象。默认值和枚举中的每个元素都要与 Schema 的 `items.type` 一致。`item_type`、`example`、`min_chars`、`min_items`、`properties` 仅供模板声明，差异中传入会返回 `DELTA_UNKNOWN_FIELD`。

模板可以使用 camelCase 和一层 `object`，子属性限无默认值的标量。差异可按原名收紧顶层字段，不能扩展对象、覆盖子属性或设置对象默认值。扩展名仍用小写 snake_case，不支持 `omit`。

预览、保存和读取使用同一套容量校验。按规范化后的 `delta` JSON 计算字节数，最多 32 KiB（32768 字节）。模板参数和扩展参数合计最多 64 个，覆盖同名参数只计一次。每个参数最多 256 个枚举值。超限时预览返回 HTTP 200 和 `data.valid=false`，PUT 返回 HTTP 400 和 `MODEL_CONTRACT_INVALID`，已存差异和版本保持不变。

| Issue.code | 触发条件 |
|---|---|
| `TEMPLATE_NOT_FOUND` | 模板 ID 未注册 |
| `DELTA_INVALID_JSON`、`DELTA_UNKNOWN_FIELD` | JSON 或字段类型错误、未知字段 |
| `DELTA_TOO_LARGE` | `delta` 的规范 JSON 超过 32768 字节 |
| `PARAM_LIMIT_EXCEEDED` | `params` 合并后超过 64 个参数 |
| `ENUM_TOO_LARGE` | `params.<name>.enum` 超过 256 个值 |
| `PARAM_NAME_INVALID`、`PARAM_READONLY` | 扩展名称不匹配 `^[a-z][a-z0-9_]{0,31}$` 或在任意模板中新增、覆盖只读的 `params.model` |
| `PARAM_TYPE_REQUIRED`、`PARAM_TYPE_INVALID`、`PARAM_TYPE_MISMATCH` | 扩展缺类型、未知类型、模板的 `item_type` 无效或用于非数组、改变模板类型 |
| `ENUM_NOT_SUBSET`、`ENUM_INVALID` | 枚举超出模板、为空、值或数组元素不符合约束。数值须有限，整数枚举值须为 ±(2^53−1) 以内的整数 |
| `RANGE_LOOSENS`、`RANGE_INVALID` | 放宽范围、上下限倒置、长度小于 1 或约束与类型不符。数值边界须有限，整数边界须为 ±(2^53−1) 以内的整数，区间至少包含一个整数 |
| `REQUIRED_NOT_LOOSENABLE` | 显式取消必填 |
| `DEFAULT_INVALID`、`NOTE_TOO_LONG` | 默认值或数组元素违反有效约束，或备注超过 280 字符。数值须有限，整数默认值须为 ±(2^53−1) 以内的整数 |
| `ASYNC_NOT_OVERRIDABLE`、`LIMIT_INVALID` | 改变固定执行模式或 `limits.max_prompt_chars` 超出 1–32000 |

`Effective` 带 `template_id`、`operation`、`title`、`endpoint_types`、`method`、`path`、`execution`、`async`、可选 `async_operation`、`response_kind`、排序后的 `required` 和 `params`。每个参数都有布尔 `required` 和 `source`（`template` 或 `override`）。提示词总上限与 `prompt.max_chars` 取小。Schema 采用 2020-12，允许扩展属性。

示例只含必填或带默认值的参数。仅当模板声明 `model` 时才填入模型名。其他参数优先使用有效默认值，模板示例只有在符合收紧后的约束和枚举时才会使用，否则取首个枚举值或生成符合约束的占位值。方舟 `content` 的空数组是占位符，调用时须填入实际内容对象。

`GET /api/pricing` 的 `data[].operation_contracts` 是 `ContractSummary` 数组。按上述九条规则合并。无匹配且无契约则省略。`endpoint_type` 为首个匹配的端点类型，无交集为空字符串。

摘要的 `method`、`path` 指向当前执行模式的提交入口。`model_selector` 为 `body`、`none` 或 `path`。Gemini 的普通与流式路径均已按单个路径段转义一次，调用方直接使用。若路径仍含 `{model}`，停用复制并检查 `MODEL_PATH_INVALID`。图片同步用 POST `/v1/images/generations`，`async:true` 时用 POST `/async/v1/images/generations`。模板只要声明了 `async_operation`，摘要就会包含其中的提交路由和 `poll` 查询路由，即使当前选用同步模式。图片轮询用 GET `/async/v1/images/generations/{id}`。搜索和语音摘要省略 `async_operation`。上面的搜索差异保存后，数组中对应项如下。

```json
{
  "template_id": "tools.search@1", "operation": "tools.search", "title": "Web search",
  "endpoint_type": "deepseek-tools-search", "method": "POST", "path": "/v1/tools/search",
  "async": false, "source": "contract", "required": ["query"],
  "model_selector": "none", "response_kind": "search", "evidence": "explicit", "protocol_mode": "native",
  "params": {
    "count": {"type":"integer","min":1,"max":5,"default":3,"required":false,"note":"Requested number of results. Omit to use the upstream default.","source":"override"},
    "query": {"type":"string","required":true,"note":"Search terms to look up.","source":"template"}
  },
  "example": {"count":3,"query":"koi pond care"}
}
```

## 管理接口与边界

| 管理员接口 | PAT | 用途 |
|---|---|---|
| GET `/api/apiduo/model-contracts/templates` | `model:read` | 已注册模板和版本 |
| GET `/api/apiduo/model-contracts` | `model:read` | 按 `model_id` 或 `model_name` 读取 |
| POST `/api/apiduo/model-contracts/preview` | `model:read` | 校验并生成投影，查看 `data.valid` 和 `data.errors` |
| PUT `/api/apiduo/model-contracts/:modelId` | `model:write` | 全量替换差异，`expected_revision` 为 0 表示仅新建，之后逐次加一 |
| DELETE `/api/apiduo/model-contracts/:modelId` | `model:write` | 标记删除，查询参数 `expected_revision` 为正数时检查版本，模型存在但无生效契约时幂等成功 |
| GET `/api/apiduo/model-authoring/gaps`、`/api/apiduo/model-authoring/guide` | `model:read` | 查缺失或过期契约，读取操作指南 |
| GET `/api/models/schema` | `model:read` | 目录补丁字段和枚举 |
| PATCH `/api/models/:id`、POST `/api/models/batch`、POST `/api/models/upsert` | `model:write` | 补元数据，批量支持按名和 `dry_run` |

`GET /api/apiduo/model-contracts?model_id=42&operation=chat.completions` 只切换读取视图。默认选本地契约、继承契约或首个推导项。`operations` 是全部公开摘要，`candidates` 和 `diagnostics` 解释未发布项。`selected_operation` 决定有效参数，`contract` 和 `override_operation` 始终指向本地记录。继承时 `contract:null`，主模型名见 `inherited_from`。`can_save_independently=false` 时不能单独保存第二份覆盖。

`GET /api/apiduo/model-authoring/gaps?view=operations` 按启用的精确主模型列出操作、证据、`needs_delta` 和元数据缺口，包括已保存、未分类的模型。`derived` 的 `needs_delta=false`，无需保存空差异。无 `view` 仍查 `missing` 和 `outdated`。预览的 `projections.request_example` 给出非流式方法、路径和请求体。模型上限与默认值冲突时预览 `valid=false`，PUT 返回 400 `MODEL_CONTRACT_INVALID`。存量冲突保留原始差异，读取给出 `blocker`，公开跳过该操作，操作缺口标 `conflict`。

预览请求只接受 `model_id`、`model_name`、`template`、`delta`。PUT 从路径取模型 ID，请求体只接受 `expected_revision`、`template`、`delta`。未知顶层字段、尾随 JSON 或解码错误均返回 HTTP 400，预览用 `DELTA_INVALID_JSON`，PUT 用 `INVALID_REQUEST`。

写入经过元数据事务和版本检查。冲突返回 HTTP 409、`MODEL_CONTRACT_CONFLICT` 和 `current_revision`，无生效契约时该值为 0。成功提交后刷新定价快照。`mcp_parameters` 展示必填、枚举、数值和长度约束、对象属性、默认值和备注。MCP 的 `models.list`、`buildPayload`、Playground 和实际 relay 校验仍使用各自现有逻辑。契约不改变选路、额度或价格，定价沿用原接口及 `option:write` 权限。

新增模板时，先核对路由、请求 DTO 和转发代码，再把 JSON 放入 `pkg/modelregistry/templates/<operation>@<version>.json`。新操作在 `registry.go` 指定优先级。异步模板要给出提交和轮询路由。保留旧版本以便读取已保存的引用，在 `registry_test.go` 补参数依据、顺序和投影测试，执行 `go test -count=1 ./pkg/modelregistry ./model ./controller`。
