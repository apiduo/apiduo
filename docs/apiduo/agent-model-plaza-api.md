# 用 Codex（或任何 agent）管理模型广场

广场的内容（描述、能力、模态、上下文、许可、kind、发布日期）都在 `models` 表里，
管理面是一组 HTTP 接口。Codex 只要有 shell，就能用 `curl` 驱动；换成 MCP 也一样。

## 0. 准备：一个能写模型的 PAT

面板 → 个人设置 → 访问令牌 → 新建，勾 **`model:read` + `model:write`**。
- 需要限制来源就把「允许的地址」填上出口 IP（空 = 不限制）。
- 普通删除只需 `model:write`。单删和批删的 `remove_from_channels=true` 还要求账号有渠道写权限、PAT 有 `channel:write`。`remove_pricing=true` 还要求 Root 角色、PAT 有 `option:write`，会同时移除该模型的插件覆盖价。浏览器会话只检查账号权限和角色。

```bash
export APIDUO_BASE=https://your-site
export APIDUO_PAT=nap_xxx
curl -s -H "Authorization: Bearer $APIDUO_PAT" "$APIDUO_BASE/api/models/schema" | jq .
```

## 1. 先读 schema，别猜枚举

`GET /api/models/schema` 返回可改字段、每个字段的类型与枚举值、批量上限和示例。
新加能力/改枚举都只改这一处，agent 拿到的永远是最新的。

## 2. 读现状

```bash
# 分页列表（管理视图，含 id 与全部元数据）
curl -s -H "Authorization: Bearer $APIDUO_PAT" \
  "$APIDUO_BASE/api/models/?p=0&page_size=100" | jq '.data.items[] | {id, model_name, license, kind}'

# 按名字找
curl -s -H "Authorization: Bearer $APIDUO_PAT" \
  "$APIDUO_BASE/api/models/search?keyword=deepseek" | jq '.data.items[] | {id, model_name}'
```

## 3. 写：只传要改的字段

```bash
# 单条
curl -s -X PATCH "$APIDUO_BASE/api/models/42" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"license":"open","kind":"model"}'

# 批量打标（≤200 条，逐条校验，失败项单独返回）
curl -s -X POST "$APIDUO_BASE/api/models/batch" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"ids":[7,8,9],"patch":{"kind":"tool"}}'
```

批量请求成功时，`data` 包含 `updated`、`failed`、`dry_run`。**逐项检查 `failed`**，根据错误重新查名或修正输入后再重试，已成功的行不受影响。

`PUT /api/models/` 用于整体更新，没传的字段会被写成空值。PATCH 的 `tags` 接受逗号串或字符串数组，`endpoints` 接受 JSON 对象（例如 `{"openai":"/v1/chat/completions"}`）或其 JSON 字符串，不能传数组。

## 3b. 场景片（chips）

公开接口 `GET /api/models` 的顶层字段 `today` 是响应时服务器本地日期（`YYYY-MM-DD`，生产环境为 Asia/Shanghai）。广场用它与 `release_date` 计算日历日差。当天为 0，未来日期不匹配，内置上新场景、NEW 徽章和上新条均包含第 45 天。旧服务未返回该字段时，前端仍按客户端当前时间计算。

价格表上方那排快捷筛选就是场景片。它和模型目录不是同一份数据：存的是
`console_setting.plaza_scenes`（JSON），控制台、`/api/models` 和下面这组接口读同一个值。

```bash
# 读：内置默认 + 运营覆盖合并后的结果，带实时命中数
curl -s -H "Authorization: Bearer $APIDUO_PAT" "$APIDUO_BASE/api/models/scenes" \
  | jq '.data.scenes[] | {id, label, enabled, matched, overridden}'

# 契约：字段 / 算子 / 可选值 / 图标 / 内置 11 个场景的默认条件
curl -s -H "Authorization: Bearer $APIDUO_PAT" "$APIDUO_BASE/api/models/scenes/schema" | jq .
```

`GET /api/models/scenes` 的 `scenes` 是**合并后**的视图（`builtin` 标出是否内置，`overridden` 标出是否被配置覆盖，
`matched` 按全站可售目录折叠别名后统计，不按某个用户的分组过滤）。`raw` 是存储配置的 `{scenes, order}` 视图，要精确改覆盖行时看它。

```bash
# 隐藏一个内置场景（不删定义；DELETE 内置 id 也是这个效果）
curl -s -X PATCH "$APIDUO_BASE/api/models/scenes/audio" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"enabled":false}'

# 改名 / 换图标
curl -s -X PATCH "$APIDUO_BASE/api/models/scenes/code" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"label":"写代码","icon":"code"}'

# 换条件；传 [] 表示「回到内置默认条件」（只对内置场景有意义）
curl -s -X PATCH "$APIDUO_BASE/api/models/scenes/long" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"conditions":[{"field":"kind","op":"eq","value":"model"},{"field":"context_length","op":"gte","value":200000}]}'

# 新建自定义场景（id 不能撞内置；至少一条条件）
curl -s -X POST "$APIDUO_BASE/api/models/scenes" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"id":"open-weight","label":"开源权重","icon":"sparkles","conditions":[{"field":"license","op":"eq","value":"open"}]}'

# 排序：只传要挪到前面的 id，其余按原相对顺序补在后面
curl -s -X PUT "$APIDUO_BASE/api/models/scenes/order" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"order":["all","tool","code"]}'

# 一次改多个（≤24）
curl -s -X POST "$APIDUO_BASE/api/models/scenes/batch" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"items":[{"id":"audio","patch":{"enabled":false}},{"id":"new","patch":{"enabled":false}}]}'
```

规则：

- **内置 11 个 id 固定**，包括 `all/code/chat/long/reason/vision/image/video/audio/new/tool`。改内置用 PATCH，不要 POST 同名 id。`all` 恒真，不能设置非空条件。
- `DELETE /api/models/scenes/:id` 对自定义场景是删除，对内置场景是**隐藏**（返回 `hidden:true`），定义删不掉。
- 自定义场景必须至少一条条件；0 条件的自定义场景广场不渲染（读接口会在 `warning` 里说明）。
- `matched: 0` 的片子在广场上会置灰，改条件前先读一次命中数。
- label 最长 32 字，最多 12 个场景、每个最多 8 条条件。
- 内置场景的 `label` 是英文源串（`Audio` 而不是「音频」），前端按语言翻译；API 写入同名英文串等价于「没改名」。

### 整份替换

面板保存整份场景草稿用 `PUT /api/models/scenes`，PAT 需要 `model:write`。请求体与 GET 的 `data.raw` 同形。下面的例子切换顺序，同时保留已有覆盖行、自定义场景和条件。

```bash
curl -fsS -H "Authorization: Bearer $APIDUO_PAT" "$APIDUO_BASE/api/models/scenes" |
  jq -e '.data.raw | select(.scenes | type == "array") | .order = ["all","video","code"]' |
  curl -fsS -X PUT "$APIDUO_BASE/api/models/scenes" \
    -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
    --data-binary @- | jq '{success, message, data: .data.raw}'
```

`scenes` 必填，最多 12 条存储记录。`[]` 清空覆盖和自定义场景，11 个内置定义仍在。`order` 可省略或传空数组，表示恢复默认顺序。`order` 里的未知 id 会被拒绝，未列出的 id 自动补在后面。响应含生效的 `data.scenes`、`data.order` 和存储视图 `data.raw`。

整份替换会覆盖提交前其他人保存的内容。要保留的条件必须随草稿一起提交。只改个别字段或把部分场景移到前面时，优先用 PATCH 或 `PUT /api/models/scenes/order`。

## 3c. 调用契约与补全工作流

先看 `GET /api/apiduo/model-authoring/guide` 的 `workflow`、`endpoints` 和示例。管理接口都需要管理员身份。PAT 访问 GET 和 **POST preview** 用 `model:read`，保存或删除契约、批量补丁（包括 `dry_run`）和 upsert 用 `model:write`。

先查 `GET /api/apiduo/model-authoring/gaps?view=operations`，按操作看 `state`、`evidence` 和 `needs_delta`。`derived` 且 `needs_delta=false` 时无需写入空差异。先补齐已确认的端点、能力和输出上限，确有参数收紧需求再预览和保存。该视图保留已有契约的主模型，未分类时返回 `operations:[]` 和确认入口的提示。可用 `template` 按操作名或完整 ID 筛选，分页规则同旧接口。

每个具体模型（`name_rule=0`）可保存一个带版本号的模板 ID 和差异 `delta`。读取按本模型、别名指向的主模型、端点推导的顺序选择。`data.contract` 只代表本模型的记录，继承时为 `null`，此时看 `template_source` 和 `inherited_from`。端点无匹配时也可显式选模板。`missing` 本身不影响调用。

`GET /api/apiduo/model-contracts?model_id=42&operation=chat.completions` 的 `operations[]` 与定价摘要一致，`candidates[]` 包含未发布的候选。`selected_operation` 只切换当前读取项。`override_operation` 是已保存的本地操作，`can_save_independently=false` 时不得把它的差异套到另一个操作。单行覆盖会被替换，先确认意图。明确声明多个入口且包含已保存操作时，其余明确声明的操作继续推导。

GET 和 preview 按 `model_name` 查找时会去掉首尾空白。仅当模型自己的 `endpoints` 为 `openai-video` 声明了 `/v1/contents/generations/tasks` 或 `/api/v3/contents/generations/tasks` 路径（字符串或对象的 `path`）时，才会自动推导 `video.ark.create@1`。仅渠道支持、旧类型数组或 Sora 的 `/v1/videos` 均不足以推导。已核实支持方舟协议的具体模型仍可显式保存该模板。

```bash
auth=(-H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json')
contracts="$APIDUO_BASE/api/apiduo/model-contracts"
authoring="$APIDUO_BASE/api/apiduo/model-authoring"
curl -fsS "${auth[@]}" "$authoring/guide" | jq .data
curl -fsS "${auth[@]}" "$contracts/templates" | jq '.data.templates[] | {id,required,params}'
curl -fsS "${auth[@]}" "$authoring/gaps?view=operations&limit=20&offset=0&template=images.generate" | jq .data

# 选择一条已核实支持图片生成的模型，示例 ID 为 42
id=42
current=$(curl -fsS "${auth[@]}" "$contracts?model_id=$id&operation=images.generate") || exit 1
echo "$current" | jq '.data | {operations,selected_operation,override_operation,can_save_independently,diagnostics,contract,effective}'
# 名称含 / 时也可以用查询参数
curl -fsS "${auth[@]}" -G "$contracts" --data-urlencode 'model_name=demo/a' | jq .data

# PUT 整体替换 delta。基于当前图片契约构造草稿，保留其他已经保存的覆盖项
draft=$(jq -ce --argjson id "$id" '
  .data | select(.model_id == $id and .template_id == "images.generate@1" and .template_source != "alias" and .can_save_independently)
  | {model_id,template:.template_id,delta:(.contract.delta // {})}
  | .delta.params.n.max = 4' <<<"$current") || exit 1
preview=$(curl -fsS "${auth[@]}" "$contracts/preview" -d "$draft") || exit 1
echo "$preview" | jq '.data | {valid,errors,effective,projections}'
jq -e '.data.valid == true' <<<"$preview" >/dev/null || exit 1
```

核实 `projections.request_example` 的非流式 `method/path/body` 和 `effective` 后再保存。上限冲突时预览 `valid=false`，PUT 返回 400 `MODEL_CONTRACT_INVALID`。存量冲突可从 `diagnostics` 和 `gaps?view=operations` 的 `conflict` 找到，保留原始差异供修正，定价摘要跳过该操作。预览请求只接受 `model_id`、`model_name`、`template`、`delta`。PUT 只接受 `expected_revision`、`template`、`delta`，模型 ID 放在路径中。`params` 必须放在 `delta` 内。未知顶层字段、尾随 JSON 和解码错误均返回 HTTP 400，预览用 `DELTA_INVALID_JSON`，PUT 用 `INVALID_REQUEST`。

首次新建和删除后重建都传 `expected_revision:0`，已有生效契约时传刚读到的版本。同一 `model_id` 的 `revision` 从 1 开始，更新或重建时在上次保存的版本上加一，不会因删除而回退。

```bash
rev=$(jq -er '.data.contract.revision // 0' <<<"$current") || exit 1
payload=$(jq -c --argjson rev "$rev" 'del(.model_id) | .expected_revision = $rev' <<<"$draft")
curl -sS "${auth[@]}" -X PUT "$contracts/$id" -d "$payload" | jq .
```

只有想撤销整条覆盖时才执行以下删除。重读并确认版本。DELETE 保留版本记录，删除后 `contract:null`，恢复继承或端点推导。模型存在但没有生效契约时重复删除仍成功。省略 `expected_revision` 或传 0 会跳过删除版本校验。

PUT 或 DELETE 版本冲突时返回 HTTP 409 和 `MODEL_CONTRACT_CONFLICT`，不会改动已存契约。`current_revision` 是生效版本，无生效契约时为 0。例如版本 1 删除后重建为版本 2，继续用版本 1 更新或删除都会收到 `current_revision:2`。先重读、合并变更并再次预览。

```bash
rev=$(curl -fsS "${auth[@]}" "$contracts?model_id=$id" | jq -er '.data.contract.revision | select(. > 0)') || exit 1
curl -sS "${auth[@]}" -X DELETE "$contracts/$id?expected_revision=$rev" | jq .
```

- 不带 `view` 的 `gaps` 只检查契约，目录元数据缺项要另查 `GET /api/models/`。对已启用、未删除的具体主模型，按 ID 升序返回可推导但未保存的 `missing` 或已有新版的 `outdated`。`endpoint_types` 保留完整的端点列表。`outdated` 条目的 `template_id` 与 `suggested_request.template` 指向该操作的最新版本，`suggested_request.delta` 是已保存差异，预览确认后带当前 `expected_revision` 覆盖保存即可升级。`template` 接受操作名或完整 ID（两者都按建议的目标模板匹配）。默认每页 50，范围 1–200。按 `total` 继续翻页。
- PUT 整体替换差异，省略 `delta`、传 `null` 或 `{}` 都会清空覆盖项。枚举取非空子集，范围只能缩小，允许新增必填、默认值和备注。扩展参数须带 `type`。所有模板都保留只读参数名 `model`，包括没有模型选择器的 `tools.search@1`，不能新增或覆盖。价格和额度不进契约。[设计与逐项错误码](model-contracts.md)列出完整规则。
- `preview` 成功时 `data.projections` 包含 `json_schema`、`example` 和 `mcp_parameters`。有效性以 `data.valid` 为准。预览和读取都不提交上游请求。
- 规范化后的 `delta` JSON 最多 32 KiB（32768 字节，`DELTA_TOO_LARGE`）。模板和扩展参数合并去重后最多 64 个（`PARAM_LIMIT_EXCEEDED`），每个参数最多 256 个枚举值（`ENUM_TOO_LARGE`）。超限时查看预览的 `data.errors[]`，PUT 会返回 HTTP 400 和 `MODEL_CONTRACT_INVALID`，原契约保持不变。
- `GET /api/pricing` 的 `data[].operation_contracts[]` 用 `method` 和 `path` 给出当前模式的提交入口。图片同步用 `/v1/images/generations`，异步用 `/async/v1/images/generations`。支持异步的模板在两种模式下都会给出 `async_operation` 的提交路由和 `async_operation.poll` 的轮询路由。搜索和语音省略该字段。

### 按名称批量预演与创建

```bash
curl -sS "${auth[@]}" "$APIDUO_BASE/api/models/batch" \
  -d '{"model_names":["demo-a","demo-b"],"patch":{"kind":"model","license":"closed"},"dry_run":true}' | jq .
curl -sS "${auth[@]}" "$APIDUO_BASE/api/models/upsert" \
  -d '{"model_name":"demo-a","create_if_missing":true,"patch":{"status":1,"kind":"model","license":"closed"}}' | jq .
```

批量和 upsert 都拒绝未知顶层字段和尾随 JSON。`dry_run` 只用于批量，`create_if_missing` 只用于 upsert。两者省略时默认为 `false`，传入时只接受 JSON 布尔值。`dryRun`、`null` 和字符串 `"true"` 等错误会返回 HTTP 200、`success:false`，不写入数据。upsert 的解码错误码为 `MODEL_UPSERT_INVALID`。

批量可混传 `ids`、`model_names`，合并去重后最多 200 项，未匹配的名称也计入上限。ID 和名称指向同一行时保留名称校验。按名预演和写入都会在锁行后精确复核名称，已改名的行会跳过并报告原 ID 和请求名称。`dry_run:true` 的 `updated` 是通过校验的 ID，逐条验证后回滚。确认后将 `dry_run` 改为 `false` 再提交。

`data.failed[]` 始终有 `id`、`model_name` 和 `error` 三个字段。查不到名称对应的 ID 时用 0，未知名称用空字符串。以下示例包含三种失败项。

```json
[
  {"id":0,"model_name":"gone","error":"model not found"},
  {"id":0,"model_name":"","error":"invalid model id"},
  {"id":42,"model_name":"demo-a","error":"model name changed; look up the model again"}
]
```

upsert 去掉 `model_name` 首尾空白后要求 1–128 个 Unicode 字符，超长返回 HTTP 200、`success:false` 和 `MODEL_UPSERT_INVALID`，不写库。查名和写入在同一事务中完成，名称区分大小写。只有 `create_if_missing:true` 才会新建，并发创建同名模型时后续请求更新已建行。新建时想启用请显式传 `status:1`。检查 `data.action`（`created` 或 `updated`）和 `data.model`。

契约接口按 HTTP 400、404、409 区分请求错误、资源缺失和版本冲突。元数据 PATCH、batch、upsert 的请求级业务错误返回 HTTP 200 和 `success:false`。批量请求即使 `success:true` 也可能有单项失败。

| HTTP | 机器码或字段 | 处理 |
|---|---|---|
| 200 | `data.valid=false` | 预览校验失败，按 `data.errors[]` 的 `field`、`code`、`message`、`hint` 修改 |
| 200 | `MODEL_PATCH_INVALID`、`MODEL_UPSERT_INVALID`、`MODEL_NOT_FOUND` | 元数据接口沿用 `success:false`，检查补丁或创建选项 |
| 400 | `MODEL_ID_REQUIRED`、`INVALID_REQUEST`、`DELTA_INVALID_JSON` | 补模型标识，检查参数、版本和 JSON 类型 |
| 400 | `MODEL_CONTRACT_INVALID`、`MODEL_NOT_CONCRETE` | 查看顶层 `errors[]` 或选择具体模型 |
| 404 | `MODEL_NOT_FOUND`、`TEMPLATE_NOT_FOUND` | 重新查询模型或模板 |
| 409 | `MODEL_CONTRACT_CONFLICT` | 读 `current_revision` 并重新合并 |
| 500 | `INTERNAL_ERROR` | 保存现场，联系管理员查服务日志 |

## 4. 给 Codex 的一段话（可直接粘）

> 你在管理一个模型广场的目录。接口基址 `$APIDUO_BASE`，所有请求带
> `Authorization: Bearer $APIDUO_PAT`。
> 1) 先 `GET /api/models/schema` 看字段与枚举，不要凭记忆造值。
> 2) 用 `GET /api/models/?page_size=100` 拿全量（翻页到 items 为空为止），
>    用 `model_name` 建索引。
> 3) 只改需要的字段，用 `PATCH /api/models/:id`；同一批改动超过 3 条就改用
>    `POST /api/models/batch`（一次最多 200 个 id）。
> 4) 每条改完回读该行，确认字段生效、其他字段没变。
> 5) 不要改 `model_name`（它是路由键，改名会让调用方 404），不要删行，
>    不要碰没有让我改的字段。改动前列出计划，我确认后再写。
> 6) 场景片（价格表上方的 chip）不要写 `console_setting.plaza_scenes` 原始 JSON，
>    用 `/api/models/scenes`：读 `GET`、改 `PATCH /:id`、排序 `PUT /order`、
>    `DELETE` 内置 id 等于隐藏。改完看返回/回读的 `matched`，0 命中的片子广场会置灰。
>    字段与算子先看 `GET /api/models/scenes/schema`。

## 5. 硬约束（写错会直接影响客户）

| 字段 | 规则 |
|---|---|
| `capabilities` | 只能用 schema 里列出的值；`tools` 已删除（与 `function_calling` 同义） |
| `kind` | `model`（走模型调用）/ `tool`（搜索、去水印这类固定 API）/ `file`（上传用途）；工具不进能力分面与矩阵 |
| `license` | `open` / `closed` / 空。**空 = 没人标过，广场不显示徽章**，不要为了好看随便填 |
| `release_date` | `YYYY-MM-DD`；「上新」条只吃 45 天内的日期，别把批量导入日期填进去 |
| `alias_of` | 可先指向尚不存在的主模型。主模型未出现在可售目录时别名单独显示，双方都可售后自动折叠。不能自指、不能链式引用 |
| `vendor_id` | 必须是 `vendors` 表里的真实 id，内置负 id 是展示用，写进去会报错 |

## 6. 校验改动

```bash
# 广场看到的目录（公开接口，最能代表客户视角）
curl -s "$APIDUO_BASE/api/models" | jq '.data[] | select(.model_name=="acme-pro")'
# 价格与分组（另一个接口，别把它和目录混了）
curl -s "$APIDUO_BASE/api/pricing" | jq '.data[] | select(.model_name=="acme-pro")'
```

改完刷新一次面板的模型广场页：目录接口带 `Cache-Control: no-store`，不会拿到旧数据。
