# 模型调用契约 + Agent 管理 API：Codex deep 复核与调度方核实（2026-12-19）

> 范围：`git diff 9e9cf4bbd..HEAD`（`8e07f68c9`、`65f107814`，已发版 `apiduo-v0.0.353` / `0.0.354` 并部署生产）。
> Codex deep 只读运行 8m24s（4.67M in / 20.8k out，thread `01a28bf5…`）。本轮**未改代码**。报告前半为调度方逐条核实，后半为 Codex 原文。

## 0. 结论

**两个提交保留，不建议回滚；但应先修 2 个 P0 再进入下一轮消费开发（广场 API tab / MCP / Playground 改读契约）。** 我逐条核实了 Codex 的 2 个 P0 与 9 个 P1：**全部属实**（1 条需注明前提：视频模板推导误伤在生产暂无对象，属潜在问题）。无新增 PAT 越权，无 relay 计费路径受影响。

## 1. 核实结果（逐条）

### P0（确认真实，建议热修）

| # | 问题 | 核实 | 备注 |
|---|---|---|---|
| P0-1 | 契约删除后物理删行，重建时 `revision` 从 1 重来 → 持有旧 `revision=1` 的客户端 PUT/DELETE 可能覆盖/删掉新契约（ABA） | 属实：`SaveModelContract` 在 `current.Id==0` 时 `Revision=current.Revision+1=1` 并 `tx.Create`；`DeleteModelContract` 直接 `tx.Delete` | 修法：删除改为墓碑（保留行与版本），重建时新版本 = 墓碑版本 + 1，且仅 `expected_revision=0` 允许新建；旧版本号自动 409。需加列与三库验证 |
| P0-2 | 写接口外层 JSON 宽松解码：`batch` 用 `ShouldBindJSON`、`PUT upsert/preview` 用 `DecodeJsonBody`，未知字段静默忽略 → `dryRun`（应为 `dry_run`）被忽略变成实写；PUT 忽掉顶层 `params` 被当成 `delta:{}` 清空已有覆盖 | 属实：gin 默认 binding 不拒绝未知字段；`common.DecodeJsonBody` 也不拒绝 | 修法：新增 `common.DecodeJsonStrict`（`DisallowUnknownFields` + 单值 EOF），用于 batch / upsert / preview / PUT contract；顺带把 `pkg/modelregistry` 的 stdlib json 换成 common 封装（AGENTS §JSON 规范） |

### P1（确认，建议同批修）

| # | 问题 | 核实 | 我的判断 |
|---|---|---|---|
| P1-1 | 前端回填再保存丢合法 delta：`note:""` 被丢（清掉的模板备注复活）、`default:""` 被丢、带逗号/非字符串枚举（`[1,2]`、`[true,false]`）被拆改类型、数组 default 编辑后变字符串 | 属实：`contractDraft` 用 falsy 判断 `if (saved.note)`，`contractDelta` 用 `value !== ''` 过滤；模板无 enum 的参数不渲染 enum 输入但回填仍在拆分 | 修法：保留原始 delta 与「字段是否被改」标记，未改字段原样回传；enum 保留类型/支持 JSON 输入；数组 default 走 JSON 解析 |
| P1-2 | `Example` 可能违反自己生成的 Schema：`prompt.max_chars=5` 仍用模板 example；`voice.enum=["nova"]` 仍输出 `"alloy"`；必填扩展整数 `min=1` 输出占位 `0`；必填字符串 `max_chars=1` 输出 `"..."` | 属实：`resolveParam` 无条件复制模板 `example`，`Example` 不校验 `p.accepts`，占位值不看约束 | 修法：example 仅当 `accepts(example)` 才用；否则 enum[0] → 按约束生成合法占位（整型取 ceil(min) 等、字符串按 max_chars 截断） |
| P1-3 | 数组元素类型不校验：`content.default=["plain text"]`、`image.default=[1,false]` 通过校验，但 Schema 声明 `items.type=object/string`，自相矛盾 | 属实：`accepts` 对 array 只查长度；`schema.go` 对 `content` 硬编码 itemType=object | 修法：模板参数引入 `item_type`，校验与 Schema 共用；去掉 `schema.go` 里按 `operation == "video.ark.create" && name == "content"` 的硬编码分支 |
| P1-4 | `tools.search@1` 未声明 `model`，delta 可把 `model` 当扩展参数加入（`required:true,type:integer`），绕过「`model` 只读」，且 `Example` 仍往示例注入字符串模型名 | 属实：`PARAM_READONLY` 判断带 `exists` 条件 | 修法：任何 delta 出现 `model` 一律 `PARAM_READONLY`；`Example` 的 model 注入只在模板声明了 `model` 时生效 |
| P1-5 | 整数参数可保存无解区间（`min=1.1,max=1.9`）；超 2^53 的整数 default 经 float64 静默失真 | 属实：`invalidRange` 只查 `min<=max`；`any` 解码为 float64 | 修法：整数边界要求为整数且 `ceil(min)<=floor(max)`；整数绝对值上限 2^53，超出报 `RANGE_INVALID`/`DEFAULT_INVALID` |
| P1-6 | 按名写入有两段竞态：`upsert`/`batch model_names` 先查名再按 ID `Patch`，中间被改名会改到别人的模型；并发 `create_if_missing` 后者得到「Model name already exists」而非落为更新 | 属实：`UpsertModelMeta` 先 `GetModelByName` 再 `m.Patch`（事务内 `*mi = current` 覆盖为新名字）；`validateUniqueName` 在事务内但 controller 先判存在 | 修法：`Patch` 带期望名（锁行后比对，名字变了返回冲突）；`UpsertModelMeta` 的存在性判断与创建/更新放入同一 `metadataTransaction`，重名冲突回退按名更新 |
| P1-7 | `registerApiduoModelContract` 在每个节点都执行 `EnsureModelContractSchema()`（AutoMigrate），违反「迁移只在 master」约定；slave 可能无 DDL 权限 | 属实：`router/apiduo_routes.go` 无条件调用；`common.IsMasterNode` 缺省 true、`NODE_TYPE=slave` 为 false。注：`mcp.Register` 也有同类既有模式，不在本次两提交内 | 修法：仅 `common.IsMasterNode` 时迁移；非主节点跳过（表由主节点建，`attachModelContracts` 已用 `HasTable` 容错） |
| P1-8 | delta 无总大小上限，而列类型是 `text`（MySQL 65,535 字节上限）→ preview 通过、MySQL 保存才炸并落泛化 500；upsert 新建未校验 `model_name` ≤128（`models.model_name size:128`，超长 MySQL 报 1406 → 泛化 500） | 属实：`Delta` 无长度校验；`column Delta text`；`UpsertModelMeta` 只 TrimSpace 未限长 | 修法：共用校验路径加规范 JSON 字节上限（建议 32 KiB）与参数数/枚举数上限，返回 Issue；upsert 加 128 字符上限 |
| P1-9 | ① `SummaryFor` 在 `async:true` 时仍给同步 `path=/v1/images/generations` 且不带 `async_operation`，客户端按摘要调会错；② `openai-video` 端点类型同时覆盖 Sora `/v1/videos`（`ChannelTypeSora` → openai-video）与方舟 `content` 形状，`DeriveTemplate` 一律推导 `video.ark.create@1` | ① 属实（`SummaryFor` 复制 `eff.Path`）；② 属实但**生产当前无任何 openai-video 模型**（生产 `gaps` 14 条 = 1 × tools.search + 13 × images.generate；模型 `endpoints` 扫描 0 条含 video/contents），属潜在误伤 | ① 修法：摘要 `path` 随执行模式（async 用 async 提交路径）并补 `poll` 字段；② 修法：视频模板改为显式引用（`endpoint_types: []`，与 `audio.speech@1` 一致），或在 `endpoints` 明确声明 `/contents/generations/tasks` 路径时才自动推导 |

### P2 中值得顺手做的（Codex 原文 §4 共 24 条，挑 8 条）

- `controller/apiduo_model_contract.go:159-205` `gaps` 循环：`found && !row.Outdated()` 已跳过，但 `ContractEndpointTypes` 在判断前先算（可提前）——微优化。
- `model/apiduo_model_contract.go:307-325` `attachModelContracts`：运行期 `ListModelContracts` 临时失败时会把整份快照的 `OperationContracts` 清空（现在 `HasTable` 只是跳过未建表）——可改为失败时保留上一快照的投影。
- `controller/apiduo_model_contract.go:45-58` GET/preview 用原始 `model_name`，upsert 会 TrimSpace——统一 trim。
- `controller/model_meta_patch.go:108-112,163-165` 失败项 `id:0` 因 `omitempty` 消失——对 Agent 对应输入有影响。
- `web/.../model-contract-panel.tsx:117-119` 保存后只失效 `['model-contract', model.id]`，未失效 `['pricing']`（缓存 5 分钟）。
- `web/.../model-catalog-fields.tsx:233` `name_rule != 0` 的规则行也显示可保存面板（PUT 必 400 `MODEL_NOT_CONCRETE`）——规则行应只读。
- `web/.../model-contract-panel.tsx:89-93` 别名继承时初始草稿只取自身 `contract?.delta`（`null`），首次保存会整体替换继承——应提示。
- `.apiduo/merge-budget.txt` 注释写「唯一的上游文件变更 model/pricing.go」，实际还包括 `model-mutate-drawer.tsx`（1 行，既有块内）；四个数字正确。

### 我另行核实无问题的点

- `pkg/modelregistry` 三态（`required`/`note`/`default`）编解码自洽；`numeric(nil)` 不 panic。
- `ValidatePatch` 哨兵错误回滚事务不会触发 `BumpSyncTopic`，gorm 不把回调哨兵错误当 SQL 错误打印。
- `liveContracts()` 的 join + 软删、改名跟随、别名继承、`GetModelByName` 的 Go 字符串精确比较（防 MySQL 大小写不敏感误配）均正确。
- 8 条 PAT scope 与路由逐一对应；`/api/pricing` 101 行中 14 行带 `operation_contracts`，实测响应 60.9KB，契约占 17.6KB（26%），可接受。
- `markercheck` exit 0；`-cost` `377/1440/18922/6718`；生产 `apiduo-v0.0.354` 健康（无 error 日志）。

## 2. 建议处理顺序

1. **P0-1 + P0-2 + P1-4 + P1-2 + P1-3 + P1-5**（`pkg/modelregistry` + `model` + `controller` 解码层，一个 Codex 会话；含三库与既有测试回归）。
2. **P1-1 + P2 前端三条**（delta 无损往返 / 规则行只读 / 别名继承提示 / pricing 失效，一个前端 Codex 会话）。
3. **P1-6、P1-7、P1-8、P1-9** 可随后一批（P1-7/8 小改；P1-6 改 `Patch` 签名需动 `model_patch.go` 与调用点；P1-9 改模板 JSON 与摘要投影，注意更新两份文档）。
4. 修完再进入下一轮消费端切换（广场 API tab / MCP `models.list` / Playground）。

---

# 附录：Codex deep 复核原文（逐字）

## 1. 总评

**建议保留两个提交，先热修再进入下一轮 Agent 批量写入和契约消费开发，不建议整体回滚。** 本轮发现 2 个 P0、9 个 P1，主要风险集中在乐观锁版本复用、错误请求意外写入、前端全量保存丢失已有约束，以及生成的调用示例与有效契约不一致。未发现新增 PAT 越权或直接影响现有 relay 计费的路径。

复核基线确认如下。

| 项目 | 实际结果 |
|---|---|
| HEAD | `65f107814` |
| 提交 | `8e07f68c9`、`65f107814` |
| `git diff --shortstat 9e9cf4bbd..HEAD` | `41 files changed, 4465 insertions(+), 27 deletions(-)` |
| `git diff --check 9e9cf4bbd..HEAD` | exit 0 |
| markercheck | 通过 |
| markercheck -cost | 通过，`377 / 1440 / 18922 / 6718` |
| 前端 Delta 转换 | 使用真实模板和仓库 TS 函数执行，复现下述数据丢失问题 |
| 仓库改动 | 无，复核后 tracked changes 为 0 |

**验证限制**：当前执行环境为只读沙箱，`go run ./tools/markercheck` 创建 Go 临时构建目录时返回 `operation not permitted`。改用本机 Go 构建缓存中已有的 `github.com/QuantumNous/new-api/tools/markercheck` 可执行文件完成检查。Go 测试、完整 Vitest、真实三库及升级迁移没有重新执行，以下会区分代码确认与实测结果。

---

## 2. 必须修（P0）

### P0-1　删除再新建会复用 revision，旧客户端可以覆盖新契约

**位置**：`model/apiduo_model_contract.go:160-175,200-207`

**触发条件**

| 顺序 | 操作 | 结果 |
|---|---|---|
| 1 | Agent A 读取契约 | `revision=1` |
| 2 | 管理员 B 删除契约，携带版本 1 | 删除成功 |
| 3 | B 为同一 `model_id` 重新创建另一份契约 | `revision=1` |
| 4 | A 提交旧草稿，携带 `expected_revision=1` | 通过检查，覆盖 B 的新契约 |

旧客户端执行 DELETE 同样可以误删新契约。

**原因**：DELETE 物理删除记录，新建时 `current.Revision` 又回到 0。更新 SQL 虽然检查 `id` 和 `revision`，其中的 `id` 来自本次事务重新查询的记录，无法识别客户端读取时的旧记录。

这是实际的 ABA 并发问题。进程互斥锁、数据库行锁、唯一索引均无法消除这个问题。

**最小修复**

- 保留删除后的版本历史，使同一 `model_id` 的版本跨删除和重建保持递增；或者增加不可复用的契约实例标识，更新和删除同时校验实例标识与版本。
- 保留 `expected_revision=0` 仅用于创建的语义。
- 在 `model/apiduo_model_contract_test.go:45` 的版本测试中增加「读取 → 删除 → 重建 → 旧 PUT/DELETE」两个回归用例，均应返回冲突。

### P0-2　请求外层静默忽略未知字段，预演可能变成实写，PUT 可能清空差异

**位置**：`controller/model_meta_patch.go:80-85,93-105,167-179`、`controller/apiduo_model_contract.go:83-89,122-133,264-275`、`common/json.go:67-79`

**触发条件一**

Agent 使用常见的 camelCase 字段发送批量请求。

```json
{
  "model_names": ["demo-a", "demo-b"],
  "patch": {"status": 0},
  "dryRun": true
}
```

`ShouldBindJSON` 默认忽略未知字段，`dryRun` 无法匹配 `dry_run`，最终 `req.DryRun == false`，实际执行 `mi.Patch`。

**触发条件二**

已有契约包含多个覆盖项，客户端误将 `params` 放在请求顶层。

```json
{
  "expected_revision": 3,
  "template": "images.generate@1",
  "params": {"n": {"max": 4}}
}
```

`common.DecodeJsonBody` 接受该请求，`req.Delta` 缺失，随后规范化成 `{}`，原契约的全部覆盖项被替换。

类似地，向 upsert 传入不受支持的 `dry_run:true` 也不会阻止写入。

**后果**：Agent 在自认为只读预演时批量修改数据，或收到成功响应却清空了原有约束。Delta 内部的严格检查覆盖不到这些错误。

**最小修复**

- 对这些具有写入语义的请求结构实施外层严格解码，拒绝未知字段、额外 JSON 值及不合法的控制字段。
- 对 PUT 只接受约定字段。如果同时保留请求体里的模型标识，应检查其与路径是否一致。
- 保留文档允许的省略 `delta`、`delta:null`、`delta:{}`。
- 增加 `dryRun` 拼错、`dry_run:null`、顶层 `params`、upsert 携带 `dry_run` 的回归测试，验证返回失败且数据库内容不变。

---

## 3. 建议修（P1）

### P1-1　前端回填再保存无法无损保留合法 Delta

**位置**：`web/src/features/models/components/drawers/model-contract-delta.ts:25-43,65-105`、`model-contract-fields.tsx:24-31,68-101`

**触发条件**：通过 Agent API 保存合法差异后，管理员打开抽屉，只改其他字段或者直接保存。

我使用 Node 24 直接导入仓库里的 `contractDraft`、`contractDelta`，配合四个真实模板执行往返转换，得到以下结果。

| 已保存内容 | 转换后的实际内容 | 后果 |
|---|---|---|
| `n.note:""` | 字段消失 | 被清除的模板备注重新出现 |
| `size.default:""` | 字段消失 | 丢失合法空字符串默认值 |
| `quality.enum:["a,b"," c ",""]` | `["a","b","c"]` | 枚举内容被改变 |
| `n.enum:[1,2]` | `["1","2"]` | 数值变字符串，后端拒绝 |
| `watermark.enum:[true,false]` | `["true","false"]` | 布尔值变字符串，后端拒绝 |
| `content.default:[{"type":"text","text":"1"}]` | 未编辑时保留 | 正常 |
| 编辑上述数组默认值 | JSON 文本字符串 | 后端拒绝数组默认值 |

另外，模板没有预定义 enum 的参数不会渲染 enum 编辑框，但回填逻辑仍会对已保存的 enum 做逗号拆分，用户甚至看不到被改变的内容。

**最小修复**

保留原始 Delta 和字段修改状态。未修改的字段直接保留原始 JSON 值，仅对确实编辑过的字段做转换。区分「未设置」「显式空值」「恢复继承」。数组默认值使用 JSON 解析并检查数组类型，非字符串枚举保留元素类型。

现有 `model-contract-delta.test.ts:77-93` 的往返用例缺少这些组合。

### P1-2　`Example` 可能违反自己生成的 JSON Schema

**位置**：`pkg/modelregistry/example.go:9-25`、`pkg/modelregistry/merge.go:172-185`

**触发条件**

| 合法差异 | 当前生成的示例 | 违反约束 |
|---|---|---|
| `prompt.max_chars=5` | `"A serene koi pond at sunset."` | 超长 |
| `voice.enum=["nova"]` | `"alloy"` | 不在枚举内 |
| `count.required=true` | `0` | 模板 `min=1` |
| 扩展参数 `seed` 必填、整数、`min=1` | `0` | 小于最小值 |
| 必填字符串扩展 `max_chars=1` | `"..."` | 超长 |

后端只校验合并后的 default，没有校验模板 example 与收紧后的范围、枚举是否兼容。数值和字符串兜底也没有使用有效约束。

**后果**：preview 返回 `valid:true`，公开 `/api/pricing` 同时给出不能通过自身 Schema 的示例。下一轮直接消费示例的 Agent 或调试页会重复生成错误请求。

**最小修复**：仅在模板 example 满足有效约束时使用，否则优先选择合法枚举值，再生成满足类型、上下限和长度的占位值。增加「生成的 Example 必须符合有效参数约束」的测试，保留文档明确约定的方舟空数组占位。

### P1-3　数组元素类型校验缺失，Schema 和默认值可以互相矛盾

**位置**：`pkg/modelregistry/merge.go:181-185,248-250`、`pkg/modelregistry/schema.go:7-13`

**触发条件**

```json
{"params":{"content":{"default":["plain text"]}}}
```

对于 `video.ark.create@1`，`accepts` 只检查是否为数组以及长度。这个默认值可以通过校验，但生成的 Schema 要求 `items.type=object`。

反过来，`images.generate@1` 的 `image.default=[1,false]` 也能通过，而 Schema 声明元素为字符串。数组形式的 enum 存在同样问题。

**后果**：出现有效契约、Schema、示例、MCP 投影互相冲突的情况。

**最小修复**：在模板参数结构声明 `item_type`，由合并校验和 Schema 共用。方舟 `content` 声明 object，图片引用声明 string。扩展数组也应明确元素类型的默认规则。这里值得消除按操作名写死的分支，因为它已经造成实际行为分叉。

### P1-4　`tools.search` 可以通过扩展参数重新引入只读的 `model`

**位置**：`pkg/modelregistry/merge.go:99-115`、`pkg/modelregistry/example.go:9-13`、`pkg/modelregistry/templates/tools.search@1.json:11-16`

**触发条件**

```json
{
  "params": {
    "model": {"type":"integer","required":true}
  }
}
```

`PARAM_READONLY` 的判断附带 `exists`。搜索模板没有声明 `model`，因此它会被当作扩展参数接受。

`Example` 又对名为 `model` 的参数无条件注入字符串模型名。

**后果**：无 model 的搜索协议被改成必传 model，甚至可以同时生成整数 Schema 和字符串示例。前端已经禁止这类扩展，Agent API 仍然接受。

这与 `docs/apiduo/model-contracts.md:12`、`agent-model-plaza-api.md:174` 存在实质冲突。

**最小修复**：将 `model` 设为所有模板的保留参数名，凡是 `override && name == "model"` 都拒绝。增加无 model 模板的扩展测试。

### P1-5　整数约束允许无解区间，大整数还会静默失真

**位置**：`pkg/modelregistry/spec.go:22-29,67-76`、`pkg/modelregistry/merge.go:191-203,218-231,242-244`

**触发条件**

```json
{
  "params": {
    "duration": {"required":true,"min":1.1,"max":1.9}
  }
}
```

`duration` 是整数，区间中没有任何整数，但上下界顺序合法，当前可以通过 `Resolve`。

另一个边界是扩展整数参数的 `default=9007199254740993`。默认 JSON 解码到 `any` 时走 `float64`，规范化存储可能变成 `9007199254740992`。`math.Trunc` 无法识别已经发生的精度丢失。

**后果**：保存不可满足的必填参数，或者无提示改变 Agent 提交的整数。

**最小修复**：整数同时存在上下界时检查 `ceil(min) <= floor(max)`；明确支持的整数精度范围，拒绝无法无损表达的整数，或在解析阶段保留精确数字表示。

### P1-6　按名称写入存在查询和更新之间的竞态

**位置**：`controller/apiduo_model_contract.go:275-295`、`controller/model_meta_patch.go:135-175`、`model/model_patch.go:65-76`

**触发条件**

1. Agent 按名称 `demo-a` 查询，得到 ID 42。
2. 另一个管理员把 ID 42 改名为 `demo-b`。
3. Agent 进入 `mi.Patch`，按 ID 42 锁定最新记录。
4. 代码用 `*mi = current` 替换原状态，继续更新 `demo-b`。

批量按名写入的窗口更长，因为先统一查名称，再逐条开启事务。

两个并发 `create_if_missing:true` 也可能同时查到不存在，后提交方得到重复名称错误，未实现完整的并发 upsert 语义。

**后果**：按名称维护的脚本可能更新另一个当前名称的模型，或者收到本应可以完成的并发创建失败。

**最小修复**：按名称写入时保留期望名称，在锁定记录后再次做大小写精确比对。upsert 的存在性判断和创建或更新放进同一个 `metadataTransaction`，复用现有事务内校验逻辑。

### P1-7　多节点都会调用 AutoMigrate，违反主节点迁移边界

**位置**：`router/apiduo_routes.go:270-277`、`model/apiduo_model_contract.go:36-40`

**依据**：`model/main.go:215-227`、`docs/apiduo/model-metadata-joint-diagnosis-2026-12-19.md:3071-3080`

**触发条件**：多节点同时升级，或者非主节点使用没有 DDL 权限的数据库账号启动。

`SetApiRouter` 会在每个节点执行，而 `EnsureModelContractSchema()` 只检查 `DB == nil`，没有判断 `common.IsMasterNode`。

**后果**：多个节点可能同时参与建表、建索引或结构调整；非主节点也会尝试迁移。`65f107814` 的 `HasTable` 修复解决了建表前定价查询，未解决这个职责问题。

**最小修复**：仅主节点执行迁移。其他节点检查表是否就绪，并通过已有缓存刷新或同步机制在建表后加载。保留契约表不可用时基础网关继续运行的行为。

还需要补真实三库的新建、升级、重复启动及非主节点启动验证。

### P1-8　契约 Delta 没有整体容量上限，存在三库行为差异和公开响应放大

**位置**：`model/apiduo_model_contract.go:19,150-175,350-360`、`pkg/modelregistry/spec.go:22-32`、`pkg/modelregistry/merge.go:175-185`

**触发条件**：设置很大的字符串 default、数组 default、大量枚举值或大量扩展参数。当前只有备注、部分单参数约束有上限，没有限制规范化后的 Delta 总字节数。

新表使用 `gorm:"type:text"`。MySQL `TEXT` 上限为 65,535 字节，详见 [MySQL 官方字符串类型定义](https://dev.mysql.com/doc/refman/8.4/en/string-type-syntax.html)。SQLite 和 PostgreSQL 可以容纳远大于这个长度的文本。

**后果**

- preview 可以通过，MySQL 保存时可能报错，严格模式下会落入契约泛化 500。
- 大 default 可能同时进入 `params` 和 `example`。
- 主模型的大契约还会复制投影到多个继承别名，放大公开响应和快照成本。

**最小修复**：在 preview 和保存共用的校验路径，按规范 JSON 字节数设置跨库统一上限，并限制参数数量或枚举规模。返回明确的校验 Issue，避免依赖数据库截断或拒绝。

另应对 upsert 新建的 `model_name` 执行与 `models.model_name` 一致的 128 字符上限校验，见 `model/model_meta.go:41`。

### P1-9　公开投影存在错误的执行路径和过度推导

**位置**：`pkg/modelregistry/summary.go:17-25`、`pkg/modelregistry/templates/images.generate@1.json:9-14`、`pkg/modelregistry/templates/video.ark.create@1.json:7-18`、`model/apiduo_model_contract.go:363-375`

有两种独立触发方式。

**异步图片契约**

当 `delta.async=true` 时，`SummaryFor` 仍然复制 `eff.Path`，结果相当于：

```json
{
  "path": "/v1/images/generations",
  "async": true
}
```

实际异步入口为 `/async/v1/images/generations`，见 `pkg/endpoint/async.go:31-58`。摘要没有携带 `async_operation` 和轮询地址，客户端无法仅凭摘要得到正确的异步调用方法。

**视频自动推导**

`common/endpoint_type.go:43-44` 会为 Sora 渠道生成 `openai-video`。当前 Registry 直接将所有 `openai-video` 推导成方舟 `content` 协议，而仓库同时存在 `/v1/videos` 的 `model + prompt` 调用形态，见 `middleware/distributor.go:438-447`。

已确认这条推导链会发布方舟形态。具体部署中的 Sora 渠道是否也接受方舟请求，**待核实**，不能仅凭端点类型作保证。

**后果**：公开契约可能把同步入口标记为异步，或给非方舟视频模型提供错误参数说明。

**最小修复**：摘要提供与执行模式一致的提交路径和必要的异步路由信息；方舟模板仅在具备明确的方舟协议依据时自动推导，证据不足时保留显式指定能力。

---

## 4. 可做可不做（P2）/ 工程规范

以下每条均有具体落点，未按纯个人风格计入。

- `model/apiduo_model_contract.go:319-325`、`model/pricing.go:565-569`：契约查询临时失败后仍会发布整份无契约的新快照，建议区分首次未建表和运行期读取失败，避免短暂丢失所有契约。
- `model/apiduo_model_contract.go:28-33,109-115`：数据库中的空字符串能通过 `DecodeDelta`，但转成非 nil 的空 `RawMessage` 后无法正常编码，建议读取时统一规范化为 `{}`；正常保存流程不会产生该行。
- `controller/apiduo_model_contract.go:45-58,275`：GET/preview 按原始名称查找，upsert 会 `TrimSpace`，同一带空白的名称在三个入口语义不同。
- `controller/apiduo_model_contract.go:159-205`：`gaps` 每页全量读取候选模型和契约，已是最新契约的行也先解析端点，至少可以先判断 `found && !row.Outdated()`。
- `controller/apiduo_model_contract.go:225,253`：guide 声称可以查缺失 metadata，并笼统宣称新接口使用真实错误状态码，实际上 gaps 只查契约，upsert 仍返回 HTTP 200 业务错误。
- `controller/model_meta_patch.go:108-112,163-165`：非法 ID 0 的失败项因 `omitempty` 丢失 `id`，空模型名称也会丢失 `model_name`，影响 Agent 精确对应输入。
- `controller/model_meta_patch.go:24-40`：错误前缀白名单目前覆盖主要校验分支，长期建议改成类型化校验错误，避免未来文案变化改变错误分类。
- `web/src/features/models/components/drawers/model-contract-panel.tsx:89-93`：继承别名的初始草稿只取 `contract?.delta`，不会展示主模型已收紧的实际差异，首次保存本地覆盖时应明确提示继承将被整体替换。
- `web/src/features/models/components/drawers/model-catalog-fields.tsx:233`：所有有 ID 的规则行都会显示可保存的契约面板，但非具体模型的 PUT 必然收到 `MODEL_NOT_CONCRETE`，建议仅允许查看和预览。
- `web/src/features/models/components/drawers/model-mutate-drawer.tsx:189-203,220-227`：关闭抽屉和保存元数据时只检查 metadata/pricing 的 dirty 状态，未保存的契约草稿可以被直接丢弃。
- `web/src/features/models/components/drawers/model-contract-panel.tsx:117-119`：保存只失效当前契约查询，未失效 `pricing` 查询；`web/src/features/pricing/hooks/use-pricing-data.ts:24-29` 将其缓存五分钟，后续消费契约时容易读旧值。
- `web/src/features/models/components/drawers/model-contract-delta.ts:70-76,131-137`：纯空白经 `Number()` 转成 0，已实测；建议对 bounds 和 promptLimit 先 trim，并区分空输入和非法输入。
- `web/src/features/models/components/drawers/model-contract-preview.tsx:58-63`：七语已经都有 `Valid contract`，统一使用该 key 即可，`en-US` 当前只会出现英文措辞差异。
- `web/src/features/models/components/drawers/model-contract-preview.tsx:21-25`：Issue 的 message、hint 直接渲染后端英文，新增的 28 个翻译 key 没覆盖这些用户可见的校验说明。
- `pkg/modelregistry/spec.go:49,68,182`、`pkg/modelregistry/registry_test.go:35,164` 附近：根模块直接使用标准库 JSON 编解码，违反 `AGENTS.md:88-96`，严格解码能力应在公共封装中提供，不能直接换成宽松的 `common.DecodeJson`。
- `router/apiduo_routes.go:261-266`：新建 `/api/models/upsert` 超出 `docs/apiduo/CONVENTIONS.md:43-52` 约定的四个前缀，建议明确记录接口例外，避免后续继续扩散。
- `pkg/modelregistry/registry_test.go:28-44`：把模板总数固定为 4、每个 `@1` 都固定为 latest，新增正常版本也会打破测试，建议分开验证已有版本兼容性和实际最新版本。
- `controller/apiduo_model_contract_test.go:62-72,239-250`：已有条件式三库测试，但缺少显式 NULL 别名、已有契约再软删主模型、跨进程并发创建、旧版本数据库升级，以及提交失败后的快照一致性用例。
- `.apiduo/merge-budget.txt:696-702`：注释称唯一上游变更为 `model/pricing.go`，实际还有 `model-mutate-drawer.tsx`，预算数字正确，说明文字不准确。

---

## 5. 我核实过没问题的点

### ① Delta 的后端三态处理基本自洽

`pkg/modelregistry/spec.go:37-54,123-163`、`merge.go:125-170`

| 输入 | 当前后端行为 | 判断 |
|---|---|---|
| 省略 `required` | 继承 | 正确 |
| 模板必填参数显式 `required:false` | `REQUIRED_NOT_LOOSENABLE` | 正确 |
| 可选参数显式 `required:false` | 保留显式 false | 正确 |
| `note:""` | 清除原备注，规范化仍保留空字符串 | 正确 |
| `default:null` | `DEFAULT_INVALID` | 正确 |
| `type:""` | `PARAM_TYPE_INVALID` | 正确 |
| 合法 `default:0`、`default:false` | 保留类型和值 | 正确 |
| 非整数 default 用于整数参数 | 拒绝通常可表示的小数 | 正确 |

`numeric(nil)` 的 `Kind()` 返回 `reflect.Invalid`，字符串返回 `reflect.String`，都不会进入 `Convert`。数组检查也有短路保护，没有发现这一处的 panic。

### ② 基础收紧规则成立

`pkg/modelregistry/merge.go:114-185,191-204`

- 模板没有 min/max/enum 时允许新增约束，符合收紧语义。
- 已有 enum 只能取非空子集。
- `max_items` 限数组，`max_chars` 限字符串，数值区间限整数或数字。
- 新增参数只给 `required:true` 而没有类型会返回 `PARAM_TYPE_REQUIRED`。
- 收紧后会重新校验继承的默认值。
- `limits.max_prompt_chars` 与 `prompt.max_chars` 取较小值。

### ③ 正常创建、更新和删除版本语义一致

`model/apiduo_model_contract.go:140-213`

| 当前记录 | 请求版本 | 结果 |
|---|---:|---|
| 不存在 | 0 | 新建为 1 |
| 不存在 | 正数 | 409，当前版本 0 |
| 已存在 | 0 | 409 |
| 已存在 | 正确版本 | 更新并递增 |
| 已存在 | 错误版本 | 409 |
| DELETE，契约不存在，模型存在 | 任意非负值 | 幂等成功 |
| DELETE，模型不存在 | 任意合法值 | 404 |

这些行为与当前文档及测试一致。P0-1 是跨删除重建的额外生命周期问题。

### ④ SQLite 锁与 dry-run 回滚逻辑成立

`model/model_metadata_sync.go:22-43`、`model/model_patch.go:55-83`

`metadataTransaction` 有进程级 `metadataMutationMu`，进入事务后还会先写入或检查 `metadata_sync_lock` 锚点。SQLite 虽然跳过 `FOR UPDATE`，仍有事务写操作、同进程互斥和数据库唯一约束保护。

`ValidatePatch` 真正执行合并、校验和 UPDATE 后返回哨兵错误，外层事务回滚，`BumpSyncTopic` 不执行。检查本机 GORM v1.25.12 的 `finisher_api.go:620-659`，事务回调返回的哨兵错误本身不会作为 SQL 执行错误打印。

`ApplyPatch` 或 `updateModelTx` 提前失败同样回滚。

### ⑤ 别名继承、软删除和名称精确匹配逻辑正常

`model/apiduo_model_contract.go:58-95,269-305,327-359`

- `liveContracts` 以 `Model` 为查询模型，GORM 会应用模型软删条件。
- 联查使用当前 `models.model_name`，正常改名后可以得到新名称。
- `model/model_meta.go:478-481` 同事务更新指向旧名称的别名。
- 继承路径读主模型契约，`contract` 保持 null，示例使用别名本身。
- `byName` 来自全量有效契约查询，不依赖主模型是否有渠道。
- `m.ModelName != name` 和 `row.ModelName == m.AliasOf` 可隔离数据库大小写不敏感比较带来的错误匹配。

三库 SQL 结构静态检查未见明显方言错误，实际执行结果仍待三库验证。

### ⑥ PAT scope 与八条实际注册路由一致

`router/apiduo_routes.go:261-289`、`middleware/apiduo_model_contract_routes.go:3-12`

| 路由 | Scope | 核对 |
|---|---|---|
| GET `/api/apiduo/model-contracts/templates` | `model:read` | ✓ |
| GET `/api/apiduo/model-contracts` | `model:read` | ✓ |
| POST `/api/apiduo/model-contracts/preview` | `model:read` | ✓ |
| PUT `/api/apiduo/model-contracts/:modelId` | `model:write` | ✓ |
| DELETE `/api/apiduo/model-contracts/:modelId` | `model:write` | ✓ |
| GET `/api/apiduo/model-authoring/gaps` | `model:read` | ✓ |
| GET `/api/apiduo/model-authoring/guide` | `model:read` | ✓ |
| POST `/api/models/upsert` | `model:write` | ✓ |

本机 Gin v1.9.1 的 `joinPaths` 在相对路径为空时直接返回组路径，GET 无尾斜杠匹配正确。

`middleware/auth.go:55-82,324-349` 同时执行管理员角色和 scoped PAT 校验。preview 不写模型、不发上游请求，使用 `model:read` 合理。

权限复核依据为 [OWASP ASVS 5.0.0 V8，8.2.1–8.2.3](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x17-V8-Authorization.md) 和 [Authorization Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。本次为静态核对，未重新执行鉴权集成测试。

### ⑦ 批量上限、dry-run 成功项和 upsert 创建校验正常

`controller/model_meta_patch.go:113-185`、`model/model_meta.go:370-402`

- IDs 和名称各自去重，名称映射 ID 后再次去重。
- 未匹配的名称也计入 200 项上限，超过上限时尚未开始更新。
- 只有 `Patch` 或 `ValidatePatch` 返回 nil 的 ID 进入 `updated`。
- `*mi = current` 在 `ApplyPatch` 前执行，已查到模型的常规校验失败可携带模型名。
- upsert 创建复用了 `Insert()` 的枚举、日期、别名图、名称重复、vendor、端点、状态校验。
- `Insert()` 在 GORM Create 后显式写回 `status` 和 `sync_official`，不会因 `gorm:"default:1"` 把传入的零值永久变为 1。

新建未传 `status` 时保持 0，与 Agent 手册一致。

### ⑧ 定价投影未发现新增锁重入，公开体积当前可接受

`model/pricing_refresh.go:6-15`、`model/pricing.go:62-65,565-569`、`model/apiduo_model_contract.go:307-378`

`attachModelContracts` 使用传入的快照和数据库查询，没有再次调用 `GetModelSupportEndpointTypes`、`GetPricing` 或 `RefreshPricing`。当前调用链没有发现新增的直接死锁。

`OperationContracts` 的 nil 和空 slice 均由 `omitempty` 省略。

我用真实模板按 `ContractSummary` 字段重建 JSON，模拟 101 个八字符模型名，各挂一个无额外差异的同类契约。

| 契约 | 单模型未压缩增量 | 101 个模型未压缩增量 |
|---|---:|---:|
| tools.search | 529 B | 52.2 KiB |
| audio.speech | 946 B | 93.3 KiB |
| video.ark.create | 1,089 B | 107.4 KiB |
| images.generate | 1,222 B | 120.5 KiB |

同模板重复数据的 gzip 模拟增量约 0.6–1.6 KiB。实际混合模板、不同参数、不同名称的生产响应会更大，这里是结构估算，未请求生产接口。

**判断**：101 个模型的规模暂时可以保留 `/api/pricing` 摘要。先解决 P1-8 的容量限制和 P1-9 的投影准确性，完整 Schema、详细示例和版本化消费接口仍适合后续独立 Registry。

### ⑨ 前端 mutation、冲突恢复和表单隔离基本正确

`model-contract-panel.tsx:97-128,145-169,188-191,233-258,279-329`

- `mutation.mutate()` 会建立新的 mutation，编辑与切换模板时也主动 `reset()`，没有确认旧预览在下一次保存失败后继续残留。
- 成功 toast 在 invalidate 之前触发，编辑器 remount 不会销毁全局 toast。
- `Reload` 实际调用 `detail.refetch()`。
- `dataUpdatedAt` 变化确实会重建草稿，且已关闭窗口聚焦和网络重连自动刷新，当前主要发生在主动保存、重载之后。
- `initial` 优先选择已保存的 `contract.template`，其次是 `detail.template_id`。
- `form=""` 与 `type="button"` 隔离了契约输入和外层元数据提交。
- Axios 400/409 原始响应能到达 mutation.error，`requireServerSuccess` 另外处理 HTTP 200 的业务失败，两个路径各有作用。

七语实际比较均新增 28 个相同 key，未发现缺译 key、空值或插值占位符不匹配。

### ⑩ 文档与接口抽查

已核对超过五处，其中搜索模板 JSON 直接与内嵌文件比较，结果为 `true`；搜索摘要按代码字段重建后比较也为 `true`。

| 文档位置 | 对照代码 | 结果 |
|---|---|---|
| `model-contracts.md:9-12` | 四个模板文件 | 路径和端点类型一致，视频推导准确性见 P1-9 |
| `model-contracts.md:17-35` | `tools.search@1.json` | JSON 一致 |
| `model-contracts.md:37-39` | `model/apiduo_model_contract.go:14-34,269-305` | 表结构、对象形式 Delta、继承顺序一致 |
| `model-contracts.md:65-78` | `summary.go:17-26` 及投影入口 | 搜索摘要一致 |
| `model-contracts.md:84-91` | 路由和 PAT 规则 | 一致 |
| `agent-model-plaza-api.md:148-163` | preview、PUT | 请求结构、版本 0 语义一致 |
| `agent-model-plaza-api.md:166-170` | DELETE | 省略或传 0 跳过版本检查，一致 |
| `agent-model-plaza-api.md:173` | `controller/apiduo_model_contract.go:150-218` | 分页、最新版本建议、过滤字段一致 |
| `agent-model-plaza-api.md:174` | `merge.go:106` | `model` 只读存在搜索模板例外，见 P1-4 |
| `agent-model-plaza-api.md:186-196` | 各管理 handler | HTTP 200 业务失败、400/404/409/500 的主要区别已讲清 |

`gaps.total` 在过滤模板之后递增，分页只控制 `items`，没有提前停止扫描。因此 total 是完整匹配数量，代价是每页都要做全量计算。

---

## 6. 明确误报 / 不要改的地方

1. **不要删除 `GetModelByName` 的 Go 字符串精确比较。** MySQL 的常见不区分大小写排序规则下，这个比较有实际作用。

2. **不要把 `expected_revision=0` 改成无条件更新。** 当前 PUT 的仅创建语义正确，另行解决删除重建的版本复用即可。

3. **不要把所有数据库唯一键错误都认定为正常并发时的 409。** `tx.Create` 真正返回 driver 错误时，现有代码确实会进入泛化 500，但正常调用先经过元数据事务锚点和模型行锁。没有证据证明两个正常保存请求必然撞到唯一索引。若增加兜底映射，应同时覆盖三种驱动并重新读取当前版本。

4. **不要因为 SQLite 不发 `FOR UPDATE` 就认定乐观锁无效。** 当前已有额外串行化机制，同进程并发测试也存在；跨进程锁竞争及 `SQLITE_BUSY` 的映射仍待实测。

5. **不要直接修改 `SummaryFor` 的 `EndpointTypes[0]` 来修公开 `endpoint_type`。** `model/apiduo_model_contract.go:359,374` 在显式契约和自动推导两个分支都覆盖成实际匹配结果，无交集确实会变成空字符串。

6. **不要把 `common.RawMessage(nil)` 和 `common.RawMessage("")` 混为一谈。** 前者输出 `null`，后者是非 nil 的零长度 JSON，存在编码错误风险；正常保存空 Delta 已规范化成 `{}`。

7. **不要把切换模板清空草稿直接定性为回归。** `model-contract-panel.test.tsx:211-235` 明确锁定了当前行为。可以增加未保存提示，避免将不兼容的参数自动带入其他模板。

8. **不要把禁止冲突后继续修改模板认定为权限问题。** 当前冲突后要求重新读取版本，Reload 按钮位于禁用的 fieldset 外，可正常恢复。后续若需要保留冲突草稿，应单独设计合并交互。

9. **不要把 guide 中的示例字符串直接认定为注入漏洞。** 当前内容是固定 JSON 字符串，未发现执行、HTML 拼接或不安全渲染路径。`modelPatchError` 也未找到能稳定透出 SQL 或内部路径的现有 driver 错误分支。

10. **不要为这两个提交新增 APIDUO 标记块。** 对照 `8542c9d6490b4330fe18160930f81ae7428bc777`，实际上游变更仅为 `model/pricing.go` 和 `model-mutate-drawer.tsx`，均在既有块内；`model-catalog-fields.tsx` 属于自有文件。实际检查输出为：

```text
标记块覆盖检查通过（遗留欠账 88 个文件 / 1292 行）
markercheck exit=0

合计：上游文件 377 个，标记块 1440 个，新增 18922 行，删除上游 6718 行
markercheck -cost exit=0
```

`router/access_token_scope_test.go:128-173` 也会检查实际注册路由与 scope 表的双向覆盖，但不能单独证明每个 scope 值正确；本次新增的 `middleware/apiduo_model_contract_routes_test.go` 和 `controller/apiduo_model_contract_test.go:280-310` 对此提供了额外覆盖。

本轮没有修改任何仓库文件。