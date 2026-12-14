# 模型广场的场景片：怎么配、能配到什么程度

场景片是模型广场标题下面那一行：`全部 49 / 写代码 45 / 聊天 45 / …`。

## 两种来源

| 来源 | 在哪 | 能不能改 |
|---|---|---|
| 内置场景（10 个） | `web/src/features/pricing/lib/plaza.ts` 的 `PLAZA_SCENES`，每个是一条判定函数 | 只能**改名**或**隐藏**；判定逻辑不开放（改它要发版） |
| 自定义场景 | 后台选项 `console_setting.plaza_scenes`（JSON 数组字符串） | 增删、条件、顺序、标签全可配，**不用发版** |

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
- **内置场景也能换条件**：id 撞内置时，带 `conditions` 就用你的，不带就用代码里的默认（见下表）。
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

不在表里的字段/算子**保存时会被拒**（`field "price" is not allowed`），不做表达式求值。

## 怎么改

**后台 → 系统设置 → 拓展 → 模型广场**（`/system-settings/site/plaza`）。横幅背景图与场景片在同页配置、共用一个保存按钮；旧地址 `plaza-scenes` / `plaza-banner` 会自动跳到这里。

apiduo 自建的后台页面统一挂在「拓展」组（`web/src/components/layout/config/system-settings.config.ts`
按 `marks.ts` 登记表筛出），场景编辑器也按这条规矩归到这里，不再占用上游的「控制台内容」。

页面上半部分是顶部横幅（浅色/深色背景图 URL 与预览），下半部分是场景片：把内置场景整排列出来（开关 + id + 显示名 + 图标 + 条件入口），自定义场景是卡片：id、显示名、条件行（字段 / 算子 / 值）。

顶部有一条**实时预览**：就是广场价格表上方那排 chip，改名、隐藏、调顺序、加自定义场景都会立刻反映，不用保存就能看到最终效果。内置行按固定列宽排（开关 / id / 名称 / 图标 / 条件 / 排序），id 长短不一时右侧按钮不会左右跳；窄屏（<640px）自动折成两行（开关 + id + 名称 / 图标 + 条件 + 排序）。

只有真正的改动会被写进配置：没改名的内置场景不落库，隐藏的和改名的才落。

字段、算子、值的下拉与后端白名单是同源的（`scene-config.ts` 的 `SCENE_FIELDS` ↔ Go 的 `plazaSceneFieldOps`），前端先校验一遍，保存时后端再校验一遍。

也可以用管理接口直接写（root 会话）：

```bash
curl -s -X PUT "$BASE/api/option/" \
  -H 'Content-Type: application/json' -b cookie.txt \
  -d '{"key":"console_setting.plaza_scenes","value":"[{\"id\":\"open-weight\",...}]"}'
```

注意 `value` 是**字符串**（里面再套一层 JSON）。保存时会走 `ValidatePlazaScenes`，报错直接返回原因，不会写坏。

读：

```bash
curl -s "$BASE/api/models" | jq '.scenes'
```

`/api/models` 把解析后的场景一起下发（`scenes` 字段）；没配置时是 `null`，前端只用内置场景。

## 四条必须知道的限制

1. **最多 12 个场景、每个最多 8 个条件**，标签最长 32 字。手机宽度放不下更多。
2. **自定义标签不翻译**。内置标签走 7 语言文案表；自定义标签按写入的语言原样显示。
3. **0 命中的场景会变灰不可点**（上一轮改的）。条件写错时症状就是这个 —— 先看 `/api/models` 里该场景的计数。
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
