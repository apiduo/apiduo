# 模型广场的场景片：怎么配、能配到什么程度

场景片是模型广场标题下面那一行：`全部 49 / 写代码 45 / 聊天 45 / …`。

## 两种来源

| 来源 | 在哪 | 能不能改 |
|---|---|---|
| 内置场景（11 个，含 `video`） | `web/src/features/pricing/lib/plaza.ts` 与 `setting/console_setting/builtin_scenes.go` | 可改名、换图标、隐藏和排序。除 `all` 外均可覆盖条件 |
| 自定义场景 | `/api/models/scenes` 的 `raw.scenes` | 可增删、编辑条件和调整顺序 |

内置 id 是 URL 契约：`?scene=code`。自定义场景的 `id` 同样是 URL 值，**一旦分享出去就不要改**。

## 配置格式

存的是对象：`scenes` 是场景本身，`order` 是整行的展示顺序。老版本存的是纯数组（只有 scenes），
读取时两种都认。

```json
{
  "scenes": [
    {
      "id": "long-ctx",
      "label": "超长上下文",
      "icon": "sparkles",
      "conditions": [
        { "field": "context_length", "op": "gte", "value": 100000 }
      ]
    },
    {
      "id": "open-weight",
      "label": "开源权重",
      "icon": "wrench",
      "conditions": [{ "field": "license", "op": "eq", "value": "open" }]
    },
    { "id": "audio", "label": "音频", "enabled": false }
  ],
  "order": ["all", "code", "chat", "long", "reason", "vision", "image", "video", "audio", "new", "tool", "long-ctx", "open-weight"]
}
```

- `conditions` 之间是 **AND**。
- **`all` 恒真**，不接受非空条件，读取时忽略历史条件。其余内置场景传非空 `conditions` 可以替换默认条件，传空数组恢复默认。PATCH 省略该字段时保留已有条件。
- `enabled` 省略即开启；`false` 用来隐藏（对内置场景同样有效）。
- **`order` 是整行顺序，含内置场景**。列表里没提到的 id 不会消失，只是排到后面；换顺序不会丢筛选。
- `icon` 是图标名（见下表），空 = 无图标；不认识的名字会退回内置默认，不影响保存。
- **空 `conditions` 只对内置场景有意义**（改名/隐藏）。新 id 却没有条件时，前端会整条忽略 —— 不会变成「匹配一切」的片子。

### 图标名

`grid` `code` `message` `file-text` `brain` `eye` `image` `video` `audio` `sparkles` `wrench`

内置场景的默认图标：全部=grid、写代码=code、聊天=message、长文档=file-text、推理任务=brain、
看图=eye、出图=image、生视频=video、音频=audio、上新=sparkles、工具/API=wrench。

## 可用的字段与算子（白名单）

| field | op | value | 含义 |
|---|---|---|---|
| `kind` | `eq` | `model` / `tool` / `file` | 商品类型 |
| `license` | `eq` | `open` / `closed` | 权重是否可下载 |
| `capabilities` | `has` | 能力枚举 | `vision`、`reasoning`、`function_calling`… |
| `input_modalities` | `has` | `text` / `image` / `audio` / `video` / `file` | 输入模态 |
| `output_modalities` | `has` | 同上 | 输出模态 |
| `tags` | `has` | 任意标签 | 对应 `models.tags` |
| `context_length` | `gte` / `lte` | 数字 | 上下文长度 |
| `release_days` | `lte` | 数字 | 发布至今不超过 N 天 |

字段、算子和枚举值由 `GET /api/models/scenes/schema` 提供。保存时拒绝未知枚举和非有限数值。`has` 与 `eq` 匹配时忽略大小写，`tags` 按逗号分隔后的完整标签匹配。`release_days` 按服务器本地日历日计算，今天为 0，未来日期不匹配。天数差直接和阈值比较，夏令时切换不影响结果。

## 怎么改

**后台 → 系统设置 → 拓展 → 模型广场**（`/system-settings/site/plaza`）。横幅背景图与场景片在同页配置、共用一个保存按钮；旧地址 `plaza-scenes` / `plaza-banner` 会自动跳到这里。

apiduo 自建的后台页面统一挂在「拓展」组（`web/src/components/layout/config/system-settings.config.ts`
按 `marks.ts` 登记表筛出），场景编辑器也按这条规矩归到这里，不再占用上游的「控制台内容」。

页面上半部分是顶部横幅（浅色/深色背景图 URL 与预览），下半部分是场景片：把内置场景整排列出来（开关 + id + 显示名 + 图标 + 条件入口），自定义场景是卡片：id、显示名、条件行（字段 / 算子 / 值）。

顶部有一条**实时预览**：就是广场价格表上方那排 chip，改名、隐藏、调顺序、加自定义场景都会立刻反映，不用保存就能看到最终效果。内置行按固定列宽排（开关 / id / 名称 / 图标 / 条件 / 排序），id 长短不一时右侧按钮不会左右跳；窄屏（<640px）自动折成两行（开关 + id + 名称 / 图标 + 条件 + 排序）。

内置场景的覆盖记录可以只改显示属性，也可以保留自定义条件。整份保存时，省略某个内置场景的覆盖记录会使它恢复默认。

字段、算子、值的下拉与后端白名单是同源的（`scene-config.ts` 的 `SCENE_FIELDS` ↔ Go 的 `plazaSceneFieldOps`），前端先校验一遍，保存时后端再校验一遍。

### 管理接口

管理员可用浏览器会话或 PAT，读需要 `model:read`，写需要 `model:write`。例子先查看生效场景，再隐藏内置音频场景。

```bash
curl -fsS "$BASE/api/models/scenes" -H "Authorization: Bearer $APIDUO_PAT" \
  | jq '.data.scenes[] | {id, label, enabled, matched}'
curl -fsS -X PATCH "$BASE/api/models/scenes/audio" \
  -H "Authorization: Bearer $APIDUO_PAT" -H 'Content-Type: application/json' \
  -d '{"enabled":false}'
```

| 方法与路径 | 用途 |
|---|---|
| `PUT /api/models/scenes` | 面板整份替换，直接提交上面的 JSON 对象。`scenes` 必填，空数组清空所有覆盖与自定义场景。`order` 省略或为空时恢复默认顺序 |
| `POST /api/models/scenes` | 创建自定义场景，至少一条条件 |
| `PATCH /api/models/scenes/:id`、`POST /api/models/scenes/batch` | 局部修改一条或多条，批量最多 24 项 |
| `PUT /api/models/scenes/order` | 将 `order` 中的 id 移到前面，其余按原相对顺序补尾 |
| `DELETE /api/models/scenes/:id` | 删除自定义场景或隐藏内置场景 |

整份替换从 GET 的 `data.raw` 开始编辑，提交时带上要保留的条件。保存后检查 `success`，成功响应的 `data.scenes` 是生效视图。`matched` 按全站公开目录中的可售模型统计，排除隐藏、内部名和无可用渠道的行。规则按实际命中的模型展开。别名和主模型都可售且主模型自身不是别名时只计主模型。计数包含无元数据的可售模型，不区分用户分组。

读：

```bash
curl -s "$BASE/api/models" | jq '.scenes'
```

`/api/models` 把解析后的场景一起下发（`scenes` 字段）；没配置时是 `null`，前端只用内置场景。

## 四条必须知道的限制

1. **最多 12 个场景、每个最多 8 个条件**，标签最长 32 字。手机宽度放不下更多。
2. **自定义标签不翻译**。内置标签走 7 语言文案表；自定义标签按写入的语言原样显示。
3. **0 命中的场景会变灰不可点**。先看 `GET /api/models/scenes` 里该场景的 `matched`，再核对客户可用分组。
4. **id 撞内置 = 改内置**（`all/code/chat/long/reason/vision/image/video/audio/new/tool`）：可以改名、隐藏、换条件。要一个并存的玩法，请换新 id；`all` 是恒真场景，不参与条件编辑。

## 判定实现在哪

- 后端校验/解析：`setting/console_setting/plaza_scenes.go`，判据 `plaza_scenes_test.go`
- agent 管理接口：`controller/model_scene.go` + `model/plaza_scene.go`（内置表
  `setting/console_setting/builtin_scenes.go`），路由 `/api/models/scenes*`，文档
  `agent-model-plaza-api.md` 的「3b 场景片」
- 前端合并/求值：`web/src/features/pricing/lib/plaza.ts` 的 `buildPlazaScenes`，判据 `__tests__/custom-scenes.test.ts`
- 场景片图标：`web/src/features/pricing/lib/scene-icons.ts`（名字 → lucide 组件 + 内置默认）
- 后台编辑器：`web/src/features/system-settings/site/plaza-settings-section.tsx`（横幅 + 统一保存）
  与 `plaza-scenes-editor.tsx` / `use-plaza-scenes-draft.ts`（场景表单），
  纯逻辑在 `scene-config.ts`（加载 / 序列化 / 校验），判据 `__tests__/scene-config.test.ts`
- 三处的字段表必须同步改：Go 的 `plazaSceneFieldOps`、广场的 `matchesCondition`、
  编辑器的 `SCENE_FIELDS`
