# 用 Codex（或任何 agent）管理模型广场

广场的内容（描述、能力、模态、上下文、许可、kind、发布日期）都在 `models` 表里，
管理面是一组 HTTP 接口。Codex 只要有 shell，就能用 `curl` 驱动；换成 MCP 也一样。

## 0. 准备：一个能写模型的 PAT

面板 → 个人设置 → 访问令牌 → 新建，勾 **`model:read` + `model:write`**。
- 需要限制来源就把「允许的地址」填上出口 IP（空 = 不限制）。
- `model:write` 能改目录，等于能改客户看到的价格说明，别给长期令牌。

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

返回 `{updated:[...], failed:[{id, model_name, error}]}`。**失败不清空其他行**，按 failed 重试即可。

**不要用 `PUT /api/models/`**：那是整体更新，没传的字段会被写成空值。它还在，是给面板表单用的。

## 3b. 场景片（chips）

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
`matched` 是当前命中的模型数）；`raw` 是库里原样的 `{scenes, order}`，要精确改覆盖行时看它。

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

- **内置 11 个 id 固定**：`all/code/chat/long/reason/vision/image/audio/new/tool`。改内置用 PATCH，不要 POST 同名 id。
- `DELETE /api/models/scenes/:id` 对自定义场景是删除，对内置场景是**隐藏**（返回 `hidden:true`），定义删不掉。
- 自定义场景必须至少一条条件；0 条件的自定义场景广场不渲染（读接口会在 `warning` 里说明）。
- `matched: 0` 的片子在广场上会置灰，改条件前先读一次命中数。
- label 最长 32 字，最多 12 个场景、每个最多 8 条条件。
- 内置场景的 `label` 是英文源串（`Audio` 而不是「音频」），前端按语言翻译；API 写入同名英文串等价于「没改名」。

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
| `alias_of` | 只能指向一个已存在的**主**模型，不能自指、不能链式 |
| `vendor_id` | 必须是 `vendors` 表里的真实 id，内置负 id 是展示用，写进去会报错 |

## 6. 校验改动

```bash
# 广场看到的目录（公开接口，最能代表客户视角）
curl -s "$APIDUO_BASE/api/models" | jq '.data[] | select(.model_name=="acme-pro")'
# 价格与分组（另一个接口，别把它和目录混了）
curl -s "$APIDUO_BASE/api/pricing" | jq '.data[] | select(.model_name=="acme-pro")'
```

改完刷新一次面板的模型广场页：目录接口带 `Cache-Control: no-store`，不会拿到旧数据。
