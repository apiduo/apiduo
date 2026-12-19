# 模型调用契约

契约描述客户端如何调用一个模型。管理员维护模板引用和参数差异，`pkg/modelregistry` 生成有效参数、JSON Schema、示例和 MCP 参数预览。[Agent 操作手册](agent-model-plaza-api.md#3c-调用契约与补全工作流)提供可执行的读、预演、写和撤销示例。

## 模板和继承

| 模板 ID | 推导端点 | 提交与查询 |
|---|---|---|
| `images.generate@1` | `image-generation` | POST `/v1/images/generations`，异步用 POST `/async/v1/images/generations` 和 GET `/async/v1/images/generations/{id}` |
| `video.ark.create@1` | 模型自身声明 `openai-video`，路径含 `/contents/generations/tasks` | POST `/v1/contents/generations/tasks` 和 GET `/v1/contents/generations/tasks/{id}` |
| `audio.speech@1` | 仅显式引用 | POST `/v1/audio/speech` |
| `tools.search@1` | `deepseek-tools-search` | POST `/v1/tools/search`，请求体不传模型名 |

模板以 `operation@version` 标识。搜索模板的完整 JSON 如下。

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

先看本模型的契约，再看 `alias_of` 主模型的契约，最后用元数据端点与渠道缓存端点的并集按表中顺序推导。只允许 `name_rule=0` 保存契约。规则行可推导模板。别名使用主模型契约时 `contract` 仍为 `null`，`inherited_from` 给出主模型名，示例注入别名。已有契约固定版本，有新版时 `outdated=true`；`gaps` 的 `outdated` 条目指向该操作的最新版本并带出已保存差异，作为升级建议。

方舟视频推导还会检查模型自己的 `endpoints`。`{"openai-video":"/v1/contents/generations/tasks"}` 和 `{"openai-video":{"path":"/v1/contents/generations/tasks","method":"POST"}}` 均可推导。仅渠道支持 `openai-video`、旧数组只声明类型或配置 Sora 路径 `/v1/videos` 时，读取、定价摘要和 `gaps` 都不会自动选择方舟模板。`endpoint_types` 仍列出全部端点。具体模型可显式保存方舟契约，摘要按完整端点列表匹配 `endpoint_type`。

## 差异与校验

例如把搜索结果限制到五条并默认取三条，提交的 `delta` 如下。

```json
{"params":{"count":{"max":5,"default":3}}}
```

差异只接受 `params`、`limits`、`async`。省略 `delta`、传 `null` 或 `{}` 都表示无差异，存为 `{}`。`params` 中的参数类型为 `string`、`integer`、`number`、`boolean` 或 `array`。已有参数保留模板类型，允许收紧约束、追加必填、设置默认值和备注。扩展参数必须给类型。所有模板都保留只读参数名 `model`，即使是没有模型选择器的 `tools.search@1` 也不能添加它。`async` 在 `sync_or_async` 下默认关闭。

模板用 `item_type` 指定数组元素类型，可选 `string`、`integer`、`number`、`boolean`、`object`。未指定时默认为 `string`，扩展数组也遵循此默认值。图片 `image` 的元素是字符串，方舟 `content` 的元素是对象。默认值和枚举中的每个元素都要与 Schema 的 `items.type` 一致。`item_type` 和 `example` 仅供模板声明，差异中传入会返回 `DELTA_UNKNOWN_FIELD`。

预览、保存和读取使用同一套容量校验。按规范化后的 `delta` JSON 计算字节数，最多 32 KiB（32768 字节）。模板参数和扩展参数合计最多 64 个，覆盖同名参数只计一次。每个参数最多 256 个枚举值。超限时预览返回 HTTP 200 和 `data.valid=false`，PUT 返回 HTTP 400 和 `MODEL_CONTRACT_INVALID`，已存差异和版本保持不变。

| Issue.code | 触发条件 |
|---|---|
| `TEMPLATE_NOT_FOUND` | 模板 ID 未注册 |
| `DELTA_INVALID_JSON`、`DELTA_UNKNOWN_FIELD` | JSON 或字段类型错误、未知字段 |
| `DELTA_TOO_LARGE` | `delta` 的规范 JSON 超过 32768 字节 |
| `PARAM_LIMIT_EXCEEDED` | `params` 合并后超过 64 个参数 |
| `ENUM_TOO_LARGE` | `params.<name>.enum` 超过 256 个值 |
| `PARAM_NAME_INVALID`、`PARAM_READONLY` | 名称不匹配 `^[a-z][a-z0-9_]{0,31}$` 或在任意模板中新增、覆盖只读的 `params.model` |
| `PARAM_TYPE_REQUIRED`、`PARAM_TYPE_INVALID`、`PARAM_TYPE_MISMATCH` | 扩展缺类型、未知类型、模板的 `item_type` 无效或用于非数组、改变模板类型 |
| `ENUM_NOT_SUBSET`、`ENUM_INVALID` | 枚举超出模板、为空、值或数组元素不符合约束。数值须有限，整数枚举值须为 ±(2^53−1) 以内的整数 |
| `RANGE_LOOSENS`、`RANGE_INVALID` | 放宽范围、上下限倒置、长度小于 1 或约束与类型不符。数值边界须有限，整数边界须为 ±(2^53−1) 以内的整数，区间至少包含一个整数 |
| `REQUIRED_NOT_LOOSENABLE` | 显式取消必填 |
| `DEFAULT_INVALID`、`NOTE_TOO_LONG` | 默认值或数组元素违反有效约束，或备注超过 280 字符。数值须有限，整数默认值须为 ±(2^53−1) 以内的整数 |
| `ASYNC_NOT_OVERRIDABLE`、`LIMIT_INVALID` | 改变固定执行模式或 `limits.max_prompt_chars` 超出 1–32000 |

`Effective` 带 `template_id`、`operation`、`title`、`endpoint_types`、`method`、`path`、`execution`、`async`、可选 `async_operation`、`response_kind`、排序后的 `required` 和 `params`。每个参数都有布尔 `required` 和 `source`（`template` 或 `override`）。提示词总上限与 `prompt.max_chars` 取小。Schema 采用 2020-12，允许扩展属性。

示例只含必填或带默认值的参数。仅当模板声明 `model` 时才填入模型名。其他参数优先使用有效默认值，模板示例只有在符合收紧后的约束和枚举时才会使用，否则取首个枚举值或生成符合约束的占位值。方舟 `content` 的空数组是占位符，调用时须填入实际内容对象。

`GET /api/pricing` 的 `data[].operation_contracts` 是 `ContractSummary` 数组。显式契约或继承只产生一项，否则每个匹配操作各一项。无匹配且无契约则省略。`endpoint_type` 为首个匹配的端点类型，无交集为空字符串。

摘要的 `method`、`path` 指向当前执行模式的提交入口。图片同步用 POST `/v1/images/generations`，`async:true` 时用 POST `/async/v1/images/generations`。模板只要声明了 `async_operation`，摘要就会包含其中的提交路由和 `poll` 查询路由，即使当前选用同步模式。图片轮询用 GET `/async/v1/images/generations/{id}`。搜索和语音摘要省略 `async_operation`。上面的搜索差异保存后，数组中对应项如下。

```json
{
  "template_id": "tools.search@1", "operation": "tools.search", "title": "Web search",
  "endpoint_type": "deepseek-tools-search", "method": "POST", "path": "/v1/tools/search",
  "async": false, "source": "contract", "required": ["query"],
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

预览请求只接受 `model_id`、`model_name`、`template`、`delta`。PUT 从路径取模型 ID，请求体只接受 `expected_revision`、`template`、`delta`。未知顶层字段、尾随 JSON 或解码错误均返回 HTTP 400，预览用 `DELTA_INVALID_JSON`，PUT 用 `INVALID_REQUEST`。

写入经过元数据事务和版本检查。冲突返回 HTTP 409、`MODEL_CONTRACT_CONFLICT` 和 `current_revision`，无生效契约时该值为 0。成功提交后刷新定价快照。`mcp_parameters` 仅展示 `required`、枚举、数值上下限、默认值和备注。MCP 的 `models.list`、`buildPayload`、Playground 和实际 relay 校验仍使用各自现有逻辑。契约不改变选路、额度或价格，定价沿用原接口及 `option:write` 权限。

新增模板时，先核对路由、请求 DTO 和转发代码，再把 JSON 放入 `pkg/modelregistry/templates/<operation>@<version>.json`。新操作在 `registry.go` 指定优先级。异步模板要给出提交和轮询路由。保留旧版本以便读取已保存的引用，在 `registry_test.go` 补参数依据、顺序和投影测试，执行 `go test -count=1 ./pkg/modelregistry ./model ./controller`。
