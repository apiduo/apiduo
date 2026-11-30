# Key 级模型映射：架构与产品设计

> 状态：设计稿（未实现）。目标：客户代码里写死的模型名保持稳定，换上游、换价目、换目录名都不需要客户改代码。
>
> 关键锚点：`middleware/distributor.go:74`（解析请求模型）、`:83-100`（model_limits 校验）、
> `:659`（写 `original_model`）、`relay/helper/model_mapped.go`（渠道映射）、
> `relay/common/relay_info.go:650`（`OriginModelName`）。

## 一、结论

映射放在 **token（API Key）** 上，是一张**客户名字 → 目录名字**的私有表；解析发生在
**渠道选择与计价之前**。目录名仍然是唯一的计费名与路由名，别名只在入口活一层。

不放在分组上：分组已经承担「渠道集合 + 价目表」两个语义，再塞进「客户命名习惯」会让一个组
同时是商务条款和接入约定；而且同一客户的生产/测试两个 key 常常要两套名字。

不改目录名（不加 `-official` 后缀）：后缀会同时污染广场、场景片、评测集和客户代码，而我们
只想解决客户代码不想动这一件事。

## 二、核心不变量

1. **解析在路由与计价之前**。别名必须换成目录名，后面所有环节（白名单、选渠道、定价、
   价格快照）只认目录名。
2. **授权检查针对解析后的目标**。否则 `model_limits=[deepseek]` 的 key 只要写
   `{"x":"gpt-4"}` 就能绕过白名单。
3. **不做多跳**。目标必须是目录里的真实模型，不能是另一个别名。链式映射会把「客户改名」
   变成一套私有路由语言，排查时无法从日志还原。
4. **账单与统计按目录名聚合**，别名只进日志与回包。否则每个客户一张映射表，报表里就会出现
   几十个「新模型」，收入和毛利全部碎片化。
5. **两端映射互不感知**：key 映射（客户名 → 目录名）在前，渠道映射（目录名 → 厂商名）在后，
   两张表不合并。

## 三、解析链路

```
客户端 model
   │  "my-chat"                 ← 客户写的，永远不变
   ▼
[Key 映射]  token.model_mapping
   │  "deepseek-chat"           ← 我们的目录名，计费名
   ├──────────────► model_limits 校验（针对目录名）
   ▼
[分组] token.group → group2model2channels[group][目录名]
   │
   ▼
[渠道映射] channels.model_mapping（已有）
   │  "deepseek-v3.2"           ← 厂商的真实叫法
   ▼
上游
```

三段名字各有归宿：

| 名字 | 存在哪 | 用途 |
|---|---|---|
| 请求名 `my-chat` | `c.Set("request_model", …)` + 日志 `request_model_name` | 回包 `model` 字段、客户排障 |
| 目录名 `deepseek-chat` | `modelRequest.Model`、`original_model`、`logs.model_name` | 白名单、选渠道、计价、报表 |
| 上游名 `deepseek-v3.2` | `info.UpstreamModelName`（已有） | 发给厂商 |

## 四、数据模型

`tokens` 表加两列，都是可空/有默认值，老 key 行为不变：

```sql
ALTER TABLE tokens ADD COLUMN model_mapping text;              -- {"my-chat":"deepseek-chat"}
ALTER TABLE tokens ADD COLUMN model_mapping_passthrough bool NOT NULL DEFAULT false;
```

- `model_mapping` 为空 = 功能未启用，走现有逻辑。
- `model_mapping_passthrough` 只在映射非空时有意义：未命中的名字是否按原名继续。
  **默认 false（严格）**：拼错一个字母就应该 400，而不是悄悄按另一个模型计费。

不做三态：空表 + false 就是「关」，不存在「未表态」。

约束：

- 键：`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`，大小写敏感，不允许空格与 `@` 前缀
  （`@` 是 `pkg/endpoint` 的合成路由名空间）。
- 值：必须是目录里存在的模型名（`models` 表 + 至少一条能力记录）。
- 上限：单 key ≤ 100 条、JSON ≤ 8 KB。token 行会被整表读取，不能当存储用。
- 保存时若键名恰好等于某个真实模型名，允许保存但返回 `warning`：该名字将按客户的映射解析。

## 五、接口与行为

### 5.1 写入

复用现有 key 的创建/更新接口（`controller/token.go`），字段随 `token` 一起提交：

```json
{
  "name": "acme-prod",
  "group": "standard",
  "model_mapping": { "my-chat": "deepseek-chat", "my-reason": "deepseek-reasoner" },
  "model_mapping_passthrough": false,
  "model_limits_enabled": true,
  "model_limits": "deepseek-chat,deepseek-reasoner"
}
```

校验顺序（写时）：

1. 结构 + 条数 + 体积；
2. 每个值在目录中存在（`model_limits` 开启时还要在允许集内）；
3. 值不指向另一个键（禁止多跳）；
4. 键不重复、不与 `@` 路由名冲突。

写时校验只是为了早报错；**运行时仍要再校验一次**，因为组、白名单、渠道都会在上线后变化。

### 5.2 请求解析

`getModelRequest` 之后、`model_limits` 校验之前插入一次解析：

| 情况 | 结果 |
|---|---|
| 命中映射 | `resolved = 目标`，`request_model = 原名` |
| 未命中 + 严格 | 400 `model_not_found`，不产生计费记录 |
| 未命中 + 透传 | `resolved = 原名`，`request_model = 原名` |

错误文案必须**同时给出两个名字**，否则客户看到的是自己没写过的模型名：

| 场景 | HTTP | 文案 |
|---|---|---|
| 未映射、严格模式 | 400 | `model "my-chat" is not mapped on this key. This key maps 3 names; unmapped names are rejected.` |
| 目标已下架 | 400 | `model "my-chat" is mapped to "deepseek-chat", which is no longer available.` |
| 目标不在本组 | 503 | 沿用现有无可用渠道文案，追加 `(my-chat → deepseek-chat, group standard)` |
| 目标被白名单拦 | 403 | 现有文案追加 `requested as "my-chat"` |

### 5.3 回包

`model` 字段回**请求名**（`request_model`），不是目录名也不是上游名。客户发什么就看到什么，
这也是「名字稳定」承诺的一部分。

> 现状：`OriginModelName` 取自 `original_model`（`relay_info.go:650`），值等于路由用的名字。
> 接入本设计后它等于目录名，回包需要优先取 `request_model`。这一处要逐入口确认
> （chat / responses / images / video / realtime），不能只改构造器。

### 5.4 `GET /v1/models`

SDK 靠这个接口列模型，映射必须在这里体现，否则客户在 Cursor / Cherry Studio 里选不到自己的名字。

- 有映射 + 严格：只返回别名，`id` = 别名，`owned_by` = 目录模型的厂商。
- 有映射 + 透传：别名 ∪ 原目录，别名优先去重。
- 无映射：现状不变。
- `GET /v1/models/:model` 同样按别名解析，否则 SDK 探测会 404。

### 5.5 异步任务

任务记录里 `model_name`/`OriginModelName` 存目录名（计费要对），另存 `request_model` 供轮询回包。
`getTaskOriginModelName`（`distributor.go:640`）从任务回填用于白名单校验，必须回填目录名，
否则老任务在限额变化后会算错。

### 5.6 不生效的地方

- **Playground**：会话态、不走 key，别名不生效。这一点要写进帮助文案，否则客服会被问「为什么
  Playground 里没有我的名字」。
- **MCP**：`mcp_model_profiles` 有自己的一套 model id，第一期不接。真要接也在 MCP 入口做同样
  解析，不在 MCP 里复制第二张表。

## 六、与现有机制的关系

| 机制 | 关系 |
|---|---|
| `model_limits` | 校验解析后的目录名；别名不参与白名单匹配 |
| `group` | 不变。别名不改变渠道集合与倍率 |
| `channels.model_mapping` | 在其之前发生；两张表不合并（合并等于把渠道选择权交给客户） |
| 计费 / 价格快照 | 用目录名，快照里的 `ModelName` 即目录名，审计可复算 |
| 日志 | `logs.model_name` = 目录名；新增 `logs.request_model_name`（可空） |
| 用量 / 对账 / 毛利 | 一律按目录名聚合 |
| 重试 / 跨组重试 | 解析后的名字稳定，重试逻辑不变 |
| 上游错误透传 | 上游看到的永远是我们发的目录名（或渠道映射后的厂商名），与别名无关 |

## 七、后台与支持面

- key 编辑抽屉加「模型映射」区：表格（客户名 / 实际模型 / 当前单价 / 删除）、批量粘贴 JSON、
  严格模式开关、保存前校验。原型见 `assets/key-model-mapping-prototype.html`。
- key 列表加「映射 N 条」列，支持一眼判断该客户是否用了别名。
- 日志详情同时展示两个名字，并提供「按请求名筛选」——客户报障时给的是他自己的名字。
- 新增一条审计记录：谁改了映射（现有 key 审计已有字段，追加 diff）。

## 八、风险与取舍

1. **静默打到别的模型**：映射写错时按目标模型计费，客户不一定立刻发现。缓解：保存时校验目标
   存在、前端在每一行显示目标单价、日志双名。
2. **名字遮蔽**：客户把 `deepseek` 映射到 `deepseek-chat`，我们后续上架同名模型时他仍拿到旧映射。
   这是稳定性的代价，作为特性保留，保存时提示。
3. **转售**：客户可能把别名当私有模型名对外卖，日志里只看请求名无法判断真实模型。缓解：双名日志，
   运营侧按 `request_model_name` 聚合能看出异常。
4. **严格模式的支持成本**：客户新增模型忘了配映射会 400。文案里给出「本 key 已映射的 N 个名字」
   和保存页链接，把这次 400 变成一次自助修复。

## 九、分期

- **P0**：两列 + 解析 + 错误文案 + 日志双名 + `/v1/models` + key 表单 + 校验单测。
- **P1**：异步任务双名 + 批量导入 + 别名命中统计（哪个别名最常用，用于判断客户依赖）。
- **P2**：改映射的影响面分析（这条映射最近 30 天命中了多少请求）。大概率不需要。

## 十、验收判据

1. 同一 key 发 `model=my-chat` 与 `model=deepseek-chat`，命中同一渠道、同一价格；日志
   `model_name` 都是 `deepseek-chat`，`request_model_name` 分别是 `my-chat` 与空。
2. 开白名单只允许 `deepseek-chat`，把 `my-chat` 映射到 `gpt-4` → 403，文案同时出现两个名字。
3. 严格模式下未映射的名字 → 400，且不产生计费与日志计费行。
4. `/v1/models` 返回别名，用别名能完成一次 chat 与非流式/流式各一次。
5. 修改映射后无需重启，新请求立即生效（token 缓存随更新失效）。
6. 回包 `model` 字段等于客户请求时写的名字。
