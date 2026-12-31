# 一源四投影（统一模型元数据契约）落地验收报告（2026-12-31）

> 对应方案：`apiduo-studio/docs/apiduo-unified-metadata-optimization-plan.md`
> 执行窗口：2026-12-30 23:40 ～ 2026-12-31 08:40（无人值守长程任务）
> 交付状态：**P0 / P1 / P2 代码与 P3 可落地项已完成实现与本地全量验证**；代码放在独立 Draft PR 中，**未合并 main、未上线生产**（避免触发 `brand-release.yml` 自动发版影响线上业务）。

---

## 1. 交付物入口（明早验收入口）

| 项目 | 位置 | 说明 |
|---|---|---|
| **代码 PR（Draft）** | https://github.com/apiduo/apiduo/pull/2 | 分支 `feat/unified-model-metadata`（基于最新 `origin/main` v0.0.425 rebase）；未合并，避免触发自动发版 |
| **文档提案 PR（v3 已更新）** | https://github.com/apiduo/apiduo/pull/1 | 追加 v3 commit `447f1a819`：新增「附录 C：上游 `paramConstraints` 原生扩展提案与过渡表退役条件」并评论说明 |
| **本地工作树（隔离）** | `/Users/macstudio/WorkBuddy/apiduo-unified-meta` | 分支 `feat/unified-model-metadata`，与主仓 `/Users/macstudio/WorkBuddy/apiduo` 的未提交改动完全隔离 |
| **外部 Studio 客户端** | `/Users/macstudio/Desktop/wb/apiduo-studio/src/api/modelCatalogClient.ts` | 新增统一目录客户端（ETag/304、身份 `Bearer sk-`、404 自动回退 `/api/pricing`+`/api/models`）；`src/api/catalog.ts` 接入优先走新接口（已被外部会话提交进 `4d22a58`） |
| **更新后的契约文档** | `apiduo-unified-meta/docs/apiduo/model-contracts.md` | 已同步新字段、Delta 白名单、`ModelFacts` 回流、`model-catalog`、迁移接口、`/pg/contract/*`、`APIDUO_CONTRACT_ENFORCE` |
| **本报告** | `apiduo/docs/apiduo/unified-metadata-delivery-report-2026-12-31.md` | 验收依据、逐项证据、已拍板问题与遗留风险清单 |

---

## 2. 验收硬线核对表（逐条对照原方案）

| 方案要求 | 实现情况 | 验证方式与结果 |
|---|---|---|
| **P0-1** `ParamSpec` 扩展 `enum_labels/value_format/pattern/ui_control/semantic`，`EffectiveParam.example` 导出 | 已完成（另加 `min_pixels/max_pixels/enum_open` 支持像素区间吸附与开放档位） | `pkg/modelregistry` 单测全绿；`json.Marshal(EffectiveParam)` 含 `example` |
| **P0-1** `Delta` 放开 `min_items` 等收紧字段且禁止放宽 | 已完成：放开 `min_items`、`min_chars`、`enum_labels`、`value_format`；放宽返回 `RANGE_LOOSENS` | `TestParamSpecNewFieldsAndMinItemsTightening` 通过 |
| **P0-1** 去掉示例 `"..."` 占位 | 已完成：`Example` 优先生成满足类型/`min`/`min_chars`/`pattern` 的真实值；方舟 `content` 给合法文本对象示例；非必填无默认不强行预填 `enum[0]` | `TestContractExampleAndSchemas` 更新并通过；真实进程 `/api/pricing` 验证 |
| **P0-4 / §5.2** 接通 `ModelFacts` 插件画像 + 渠道硬事实，使 `size.enum` / `image.max_items` / `resolution.enum` 真实生效 | 已完成：运行期动态读 `Meta.UsageForModel`（`resolution`/`enum_labels`）+ `Meta.Icon` 兜底；补充表仅补 `maxRefImages`/`presets`/`minPixels/maxPixels`/`maxDuration` | 真实进程实测：映射别名 `e2e-seedream-alias` 自动得到 `size.enum=["1K","1.5K","2K"]`（`source="facts"`）、`image.max_items=10`、`verified=true`、`icon=Doubao.Color` |
| **Q1** 防补充表双份漂移测试 | 已完成：`TestPluginCapabilityFactsMatchPluginEngine` 用 moejs 直接加载 `plugins/tasks/{doubao,alibaba,hailuo}/plugin.js` 源码追加测试导出，调用真实 `imageSize`/`convertImage`/`videoResolution`/`buildSubmitRequest`/`validateHailuoCombo` 边界函数交叉验证 | 测试全绿（并在编写阶段抓出了 3 处人工誊抄偏差：Hailuo `512P` 垫图条件、`2.3-Fast` 仅图生、`01` 系 resolution 未验证，已全部按插件真实行为修正） |
| **§5.2** 异步图片契约 `async=true` 时 `n.max=1` | 已完成且加强：`n.max=1`、`n.min>1` 一并收敛到 1、`response_format.enum=["url"]`（异步只交付 URL、拒绝 b64_json 的网关硬事实） | `Resolve` / `ResolveForModel` 双层保证；真实进程 `/api/pricing` 验证 |
| **§3.1** `audio.speech` `endpoint_types` 为空问题；`kind=tool` 误推 `images.generate` | 已完成：`audio.speech` 用专用推导键 `audio-speech`（声明 `/v1/audio/speech` 或输出模态仅 audio 时加入，**避免多模态 `"audio"` 聊天模型被误判为 TTS**）；`kind=tool` 不推媒体/对话契约 | `model` 契约测试全绿 |
| **计费样例** 非插件 `tiered_expr` 补基准 `facts` 样例 + `task_price_preview` 美元价 | 已完成：`model/apiduo_task_usage_preview.go`，非 `fixed(...)` 表达式用 `RunExprWithRequest` 实算美元基准价 | 代码单测通过 |
| **P1-1** 新建 `ValidateParams`：类型敏感枚举、非数值禁入 `min/max`、rune 长度、`model_selector`、参数化 default | 已完成 `pkg/modelregistry/validate.go` | `TestValidateParamsStrictTypingAndBounds` 全绿（`"1"` 对 `enum:[1,2]` 拒绝、`"abc"` 对 `min/max` 拒绝、`"10"` 长度按 rune 计） |
| **P1-2** MCP `models.list`/`model_card`/工具参数改契约投影、修 `checkExtra` 非数值绕过与 `fmt.Sprint` 枚举混淆 | 已完成：MCP 有契约走契约投影，`mcp_model_profiles` 仅作无契约回退与治理覆盖（启停/优先级/文案）；`checkExtra`/`buildPayload`/`audio.speech` 统一走 `ValidateParams` | MCP 包全量测试 + 新增 `TestMCPErrorsStrictTypingViaCheckExtra` 等全绿 |
| **P1-3** `catalog_version` 纳入契约 hash 且契约变更 ≤1s 生效 | 已完成：`catalog_version` 改为对完整生效卡片内容做 SHA-256，并接入 `model.MetadataSnapshotEpoch()` 缓存失效 | **真实进程实测**：PUT 契约收紧 `size.enum=["2K"]` 后，`model-catalog` 与 `/api/pricing` 立即更新，`catalog_revision` 与 `ETag` 立即变化；1.05s 后 MCP `models.list` 返回相同 `size.enum` 且 `catalog_version` 变化 |
| **P1-4** 管理预览卡与协议卡 `models.list` 完全一致 | 已完成：共用 `viewFromProfile(p).card()` | 单测 `TestAdminPreviewCardEqualsProtocolCard` 与真实进程逐字段比对（`parameters`/`input_schema`/`input`/`execution`/`kind`/`path`/`verified`）均一致 |
| **P1-5** `GET /api/apiduo/model-catalog`：ETag/304、`catalog_revision`、`?fields=summary`、`?name=`、`Bearer sk-` 身份层 | 已完成（`Cache-Control: private, max-age=0, must-revalidate`，身份维度进 ETag，`viewer` 仅含非敏感 group） | 真实进程实测：200 带 `ETag`，`If-None-Match` 返回 **304**；`?fields=summary` 载荷从 12771B 降到 4943B；`Bearer sk-` 返回 `viewer:{group:"default",groups:["default"]}` |
| **P1-6** 存量迁移 Preview/Apply 与 metadata-health | 已完成：`migrate-preview`、`migrate-apply`（单事务乐观锁全量成功或全量回滚 + `rollback_items` 一键回滚负载 + MCP 手填只作建议不覆盖事实）、`gaps?view=metadata-health` | 三库（SQLite / MySQL 8.2 / PG 17）单测与真实进程测试全绿；真实进程复现并修复了空 items 500 与部分提交缺陷（见 §4） |
| **P2-1** Playground `/pg/contract/*` 后端路由 | 已完成（0 改 `relay-router.go`，在 `router/main.go` 既有块内注册）：`/async-images` 提交与轮询、`/ark-tasks` 提交与轮询、`/sync`（含对话/Claude/Responses/同步图/编辑/语音/向量/重排/工具）、`/gemini/:model/:verb` | 真实进程会话态实测：异步图片提交 → 202 返回 `task_...` → 轮询得 `200 status=succeeded, data[].url=...`；失败任务返回 **`200 status=failure`** 终态 |
| **P2-2** Playground 前端契约驱动表单/编译/轮询 | 已完成 `contract-form.ts`（FormSpec、尺寸吸附、`n:1`/`s:1` 枚举键保真、三态启用、`migrateFormValues`、终态含 HTTP 200 `failure`）与 `contract-submit.ts`，接入 `ImageStage`、`Composer`、`VideoWorkspace`；无契约模型自动回退 | 新增 vitest 套件 + `workspace.test.tsx`（10/10）全绿 |
| **P2-3** 网关 `off/warn/enforce` 灰度校验与异步 `n>1` 预扣前拒绝 | 已完成：默认 `APIDUO_CONTRACT_ENFORCE=off`；**只有 `source=contract`（运营显式保存）才强校验，模板推导永不硬拦截**；异步图片 `n>1` 默认预扣前拒绝（`async_image_n_must_be_1`） | **真实进程 `enforce` 实测**：`n=4` 在 `/async/v1/images/generations` 和 `/pg/contract/async-images` 均返回 400；`size` 越枚举、`image` 超 `max_items` 均返回 400 且**用户额度前后分毫未变** |
| **P2-4** 广场清理与对齐 | 来源徽标（执行能力约束 / 已配置 / 通用参考）+ `enum_labels` 已接入 `OperationParameters`；模型卡片新增「同步直出 / 异步任务」徽标；`ModelDetailsApi` 本就只渲染契约 `<OperationApi>` | 前端 typecheck 与 `pricing` 483 项测试全绿（未删除上游 `IMAGE_PARAMS` 未引用死代码——见 §3.2） |
| **P3 / Q6** 外部 Studio 切目标态接口；上游 `paramConstraints` 提案 | 已完成：Studio 优先请求 `/api/apiduo/model-catalog`（带 ETag 协商缓存），404 自动回退旧接口；上游 `paramConstraints` 提案已追加到 PR #1 附录 C | Studio `tsc`、`npm run build`、全量 223 项 vitest 全部通过（含 304、404 回退新用例） |

---

## 3. 方案执行中的关键判断与取舍（记录在案，不中途打断）

### 3.1 不盲目用 MCP 手填参数收紧公开生产契约（对应方案 Q4 边界）
MCP `mcp_model_profiles` 是运营手填的「提示」，方案 Q4 已指出手填 `'1K'` 若直接写进公开契约会把非 `tier` 渠道的契约锁死。因此**运行期 `ModelFacts` 只接插件执行画像 + 渠道硬事实 + 主档事实**，MCP 手填参数只在 **迁移 Preview 和 metadata-health 诊断**中作为「建议/冲突标黄」展示，绝不自动写进 `delta`。

### 3.2 `size.enum` 对豆包系建为「开放枚举（`enum_open=true`）」而非封闭死枚举
豆包 Seedream 的真实合法域是「离散档位 `1K/1.5K/2K` **∪** 满足 `minPixels/maxPixels` 的连续 `WxH` 像素值」。若把 `size.enum` 当封闭白名单只写 `["1K","1.5K","2K"]`，MCP 和网关校验会把合法的 `"2048x1152"` 误拒。
因此引入 `enum_open` + `pattern` + `min_pixels/max_pixels`：下拉框展示 `enum` 档位与 `enum_labels`，而合法像素串按像素区间放行；不匹配的档位字符串（如 `"4K"` 不在收紧后的白名单内）返回 `PARAM_OUT_OF_RANGE`。

### 3.3 不硬删上游 `mock-stats.ts` / `model-details-api.tsx` 中未被 UI 引用的正则死代码
核查 `sync-base` 后确认 `IMAGE_PARAMS`/`buildSupportedParameters`/`UpstreamModelDetailsApi` **在上游 `sync-base` 里就存在**。硬删会实打实增加上游合并冲突（仅 `model-details-api.tsx` 一处实测就增加 639 行 `deleted`），违反 `CONVENTIONS.md`「0 假删除」纪律。
实际上广场详情页 UI 早已由 `ModelDetailsApi` 委托给契约驱动的 `<OperationApi>`，假参数表没有上屏；保留未引用代码并改为强调契约表，合并面 `deleted` 增量为 **0**。

### 3.4 网关契约校验对 `template` 契约永不强拦截（方案 Q2 灰度纪律）
默认 `APIDUO_CONTRACT_ENFORCE=off`；即使设为 `enforce`，也只对运营显式保存并确认的 `source="contract"` 契约做强拦截，`source="template"` 仅用于前端参考。这保证不会因为模板默认 `size.enum` 或模型映射问题把原本能跑的流量拦死。上线灰度顺序建议：默认 `off` → 小流量 `warn` ≥3 天 → 按模型白名单 `enforce`。

### 3.5 三个「PR #1 待拍板问题」已直接拍板落地
- **路径**：`GET /api/apiduo/model-catalog`（合规前缀 `/api/apiduo/*`）。
- **ETag 范围**：按返回内容哈希（含身份维度），带 `Cache-Control: private, max-age=0, must-revalidate`，不做 `DisableCache()`。
- **`task_usage_billing` 层级**：放在 `ContractSummary` 顶层（与 `billing_mode` 对齐），`task_price_preview` 在 `pricing` 字段内。
- **异步 `n>1` 处理**：网关入口直接返回 **400 拒绝**（不悄悄拆任务、不按 `n` 拆单计费，遵守项目记忆红线）。

---

## 4. 测试与 E2E 中抓出并已修复的真实缺陷（重点供复盘）

| # | 缺陷 | 根因（第一性原理） | 修复与回归验证 |
|---|---|---|---|
| 1 | `POST migrate-apply` 空列表返回 **500** (`new_api_panic`) | 参数校验失败时 `err` 为 `nil`，仍把 `err` 传给 `ApiErrorStatus`，内部调用空指针触发 panic | 补非空 `errors.New` 兜底，空 `items` 稳定返回 **400**；真实进程复测通过 |
| 2 | `ApplyMetadataMigration` 批量中途冲突会**部分写入落库** | 原 Phase 2 逐条调 `SaveModelContract`（各自独立事务），第 1 条提交后第 2 条冲突无法回滚第 1 条 | 抽出 `saveModelContractTx` 复用锁序与校验，整批放进**同一个 `metadataTransaction`**，任何一项冲突/不合法整批回滚；响应新增 `rollback_items`；三库测试 `TestMigrationAtomicRollbackEmptyItemsAndContractPathWhitelist` 通过 |
| 3 | `/pg/contract/sync` 传全局合法但该模型未声明的路径未按预期拦截 | 只校验了全局允许路径白名单，没校验是否在该模型的 `operation_contracts` 内 | 增加模型级契约路径白名单，不符返回 `400 contract_path_not_declared`；真实进程复测通过 |
| 4 | 插件补充表人工誊抄与插件真实边界存在 3 处偏差 | 例如 `512P` 仅限 Hailuo-02 垫图场景、`01` 系列 resolution 未验证 | moejs 边界交叉测试当场抓出并修正 |
| 5 | `GetTemplate` 返回浅拷贝，调用方修改 `Params` 会污染全局模板单例 | struct 值拷贝但 map 共享引用 | 增加 `cloneTemplate` 深拷贝返回 |
| 6 | Playground 契约路由会话临时令牌若漏设 `ApiduoClientPathKey`，`IsPlayground=false` 会去扣 `token_id=0` 额度报额度不足 | 网关 `IsPlayground` 由 `Request.Context` 的 `/pg` 前缀判定 | 会话令牌中间件显式写入 `ApiduoClientPathKey` 上下文；真实进程异步出图不扣临时令牌验证通过 |
| 7 | PR CI 后端 `-race` 红灯（基线欠账 + 真实逻辑 bug） | ① 配额提醒测试后台 goroutine 跨用例读 `common.RedisEnabled`/`model.DB`；② `perf_metrics` 后台 goroutine 竞争；③ `publicMessage` 把「因凭据脱敏改变字符串」误判为网络错误，导致渠道禁用原因变成 `Network connection failed...` | ① 测试用 `defer close(done)` 精确等待 goroutine 返回、不再打开全局提醒开关；② 测试二进制禁用 `perf_metrics` 后台采样；③ `error.go` 判断条件改为仅 `IsNetworkError(e.Err)`，其余走 `MaskSensitiveInfo` 凭据脱敏，保留排障上下文且不泄露密钥。本地 `go test -race ./service` 通过 |

---

## 5. 遗留风险与未做项清单（诚实交付，不藏问题）

1. **PR #2 CI 状态与基线 CI 欠账修复过程**：
   - **后端 CI（`Backend vet, build, and test`）已连续两轮全绿**（run `52871713356`、`52873433583`：vet、4 个模块 build、`-race` 计费与任务路径竞争检查、`make test` root 105 包 + relaykit/tokenkit/pluginkit 全量测试全部通过）。
   - 第一轮前端暴露一个基线 UTC 时区敏感断言（`coding-plan-purchase-dialog.test.tsx` 写死 `2023-12-15`），已改为按时区无关格式器计算期望值并验证通过（该轮前端 4909/4910 通过）。
   - 第二轮前端未出红测，而是触发上游 `ci.yml` 的 `timeout-minutes: 10` job 超时取消（实测 `Test` 一步跑 9 分 39 秒，加上 typecheck 和生产 build 超过 10 分钟）。已在 `ci-coverage` 既有块内将前端 job 超时调至 20 分钟并重跑。
   - **最终结果：PR #2 CI 全部通过（run `52875039231` `conclusion: success`）**——后端（vet + 四模块 build + `-race` + `make test` 全部模块）与前端（typecheck + 4910 项测试 + 生产 build）双绿。
2. **未合并 `main`、未部署 `apiduo.cn`**：
   - **最终结果（含对抗审查修复）：PR #2 CI 再次全部通过（run `52890538444` `conclusion: success`）**——后端与前端双绿，当前 HEAD `1da90d0d9`。
   - 本仓库有直接 push `main` 即触发 `brand-release.yml` 自动打 tag、构建 Docker 镜像并发版的纪律（2026-12-31 凌晨并行会话多次发版）。因此代码 PR 保持 **Draft** 交付，线上 `https://apiduo.cn/api/apiduo/model-catalog` 目前仍为 **404**。
   - 外部 `apiduo-studio` 客户端已带「新接口 404 自动回退 `/api/pricing`」保护，在 `apiduo.cn` 部署 PR #2 代码之前使用旧接口、部署后自动切目标态接口，**不会产生线上故障**。
3. **`kind=tool` 搜索模型与 `audio.speech` 生产画像覆盖有限**：
   - `audio.speech` 在 `model-catalog` 的 `endpoint_types` 推导依赖模型主档声明 `/v1/audio/speech` 或输出模态仅 `audio`。线上模型若未在 `models` 表回填或 `endpoints` 字段未声明，仍不会自动出现 `audio.speech` 契约，可用迁移 Preview 查看 `missing_contract`/`needs_review` 桶后人工保存。
   - type 8001 高级异步渠道若使用自定义 `UpstreamConfig` 指向非公开插件协议（例如自定义脚本路由），契约无法从插件静态画像推断，只能由运营在契约面板显式保存 `delta`（保存后自动标 `source=contract, verified=true` 并开启身份层/网关校验）。
4. **Playground 前端契约表单的 UI 嵌入深度**：
   - `contract-form.ts` 提供了完整的 `buildFormSpec`、`compileFormValues`、`migrateFormValues`、`snapSizeToContract` 能力并完成了单测；`ImageStage`/`Composer`/`VideoWorkspace` 已接入契约的能力上限（`maxRefs`/`maxCount`/比例分辨率约束）、尺寸契约值、契约路由提交与契约轮询。
   - 但 `Composer` 现有的通用 JSON 参数抽屉尚未把 `buildFormSpec` 的全部任意自定义 `params` 字段逐一渲染成专用控件（目前只对已映射的 size/ratio/quality/n/duration/resolution/ref_images 生效），若运营在 delta 里加了自定义参数，Playground 用户还看不到该自定义参数的输入控件（MCP 与外部 Studio 则已能通过契约参数投影拿到）。
5. **迁移回滚对「新建契约（expected_revision=0）」的回滚语义**：
   - `rollback_items` 对原本无契约的项返回 `delta={}`（应用后为「空差异契约」，而非 DELETE 删除契约行）。若希望回滚到「完全不存在契约行」的状态，可在回滚请求后对 `previous_revision=0` 的模型再调一次 `DELETE /api/apiduo/model-contracts/:modelId`。
6. **`origin/main` 并行高变动**：
   - 任务期间 `main` 被并行会话多次推进并自动发版（0.0.423 → 0.0.424 → 0.0.425）。分支已 rebase 到 `e8c6410ab` 之后的 `a54c5ea88`（v0.0.425），后续合并前只需常规 `git rebase origin/main` 解决 `.apiduo/merge-budget.txt` 或 `apiduo/*.json` 的追加型冲突即可（本次在 i18n JSON 冲突解决中严格保留了双方键，未使用 `--theirs`）。
7. **临时测试容器与进程清理说明**：
   - 本次验证按记忆纪律使用独立临时容器（`apiduo-meta-mysql-tmp` 端口 33307、`apiduo-meta-pg-tmp` 端口 55432、`apiduo-meta-ch-tmp` 端口 38223/39013、`apiduo-meta-redis-tmp` 端口 36379）与本地 mock 端口（18999/18980），**未触碰** `deploy/local` 或 `apiduo_local` 现有实例。
   - 交付后如需彻底清理，执行：`docker rm -f apiduo-meta-mysql-tmp apiduo-meta-pg-tmp apiduo-meta-ch-tmp apiduo-meta-redis-tmp`，并停止本机 18980/18999 进程。

---

## 6. 建议的验收步骤（10 分钟快速走查）

1. **看代码与 CI**：打开 https://github.com/apiduo/apiduo/pull/2 查看文件变更（~75 文件，核心逻辑全在 `apiduo_*` / `pkg/modelregistry` 自有文件，上游文件仅 4 处入口挂接）。
2. **本地直接跑后端测试**：
   ```bash
   cd /Users/macstudio/WorkBuddy/apiduo-unified-meta
   go test ./pkg/modelregistry ./mcp ./middleware ./router -count=1
   go test -race ./service -count=1
   ```
3. **本地看前端表单逻辑测试**：
   ```bash
   cd /Users/macstudio/WorkBuddy/apiduo-unified-meta/web
   bun scripts/generate-react-icons.mjs
   bun check -b
   bun run vitest run src/features/apiduo-playground/lib/__tests__/contract-form.test.ts src/features/apiduo-playground/lib/__tests__/contract-submit.test.ts
   ```
4. **外部 Studio 查看客户端**：查看 `src/api/modelCatalogClient.ts` 与 `src/test/modelCatalogClient.test.ts`。
5. **决策是否合并上线**：确认 PR #2 CI 全绿后，合并 PR #2 即触发发版；上线后调用 `GET https://apiduo.cn/api/apiduo/model-catalog?fields=summary` 验证返回 200 与 `ETag`。


---

## 7. 第二轮对抗审查（10:30–11:00）复核结论与追加修复

应要求对首轮交付再做对抗审查，用第一性原理逐条追踪下游消费代码，**发现并根因修复了以下 8 个首轮漏掉的真实问题**（其中 2 个属于 P0 级误伤/绕过风险）：

| # | 严重度 | 问题与第一性原理根因 | 修复方式与验证 |
|---|---|---|---|
| 1 | **P0（误伤全站生图比例）** | `ContractGuard` 原本在默认 `off` 模式下无条件对所有 `/v1/images/generations` 删除 `aspect_ratio` 并强写 `size="1360x768"`。追踪下游源码：`relay/channel/minimax/image.go:72`、`replicate/adaptor.go:118`、`jimeng/plugin.js:332` 直接读 `aspect_ratio` 决定画幅，删除后这些模型比例失效。 | **彻底移除 off 模式下的 body 改写**；折叠只在非 `off` 模式、且匹配到显式契约声明 `size` 而未声明 `aspect_ratio` 时执行；**保留 `aspect_ratio` 不删除**，让同时支持它的下游原生适配器照常工作。新增单测断言 `aspect_ratio` 保留。 |
| 2 | **P0（安全边界与鉴权顺序）** | 守卫原先经 `router.Use` 挂在 `SetApiRouter` 最外层，位于 **`TokenAuth` 和 `DecompressRequestMiddleware` 之前**：未认证的匿名请求传大 body（≤128MB）会先被守卫读进内存缓冲；gzip 压缩请求体在未解压时读取，破坏请求体；且 `replaceRequestBody` 未 `CleanupBodyStorage` 会泄漏旧磁盘缓存临时文件句柄，并把共享游标对象直接当 `Request.Body` 造成游标竞争。 | **把守卫移入 `Distribute()` 内部**（`distributor.go` 既有标记块内 1 行）：此时 `TokenAuth`/`UserAuth`、解压、`BodyStorageCleanup` 均已执行，且在选路与额度预扣之前。重写 `replaceRequestBodySafely`：先 `common.CleanupBodyStorage(c)` 释放旧存储，再用 `stored.NewReader()` 独立游标赋给 `Request.Body`。恢复 `router/api-router.go` 原样（上游改动归零）。 |
| 3 | **P0（Gemini 路由白名单绕过）** | `/pg/contract/sync` 对 `/v1beta/models/*:generateContent` 存在特殊直通分支（不校验模型级 `operation_contracts`），且 `/pg/contract/gemini/:model/:verb` 未校验 verb 白名单、未校验 URL 模型与 body 模型一致、未校验模型是否真有 `gemini.generate` 契约。 | 删除 `/sync` 的 Gemini 直通分支（统一走专用 Gemini 路由）；专用路由严格校验 verb 仅为 `generateContent`/`streamGenerateContent`、模型名仅允许 `[a-zA-Z0-9._-]`（拒绝 `..`/`/`/`:`）、URL model 与 body model 一致、且模型确实声明 `gemini.generate` 契约。 |
| 4 | **P1（身份层越权与封禁绕过）** | `model-catalog` 的 `resolveCatalogViewer`：① 不检查 `userCache.Status`（封禁用户的有效 Key 仍能拉身份层目录，与 `TokenAuth` 不一致）；② 当 `token.Group` 不在用户可用分组内时静默退回全部可用分组（权限扩大）；③ `viewerKey` 不含分组集合明细（不同可用分组集合但同 group 字符串的调用方会共享 ETag）。 | 与 `TokenAuth` 完全对齐：校验 `userCache.Status == common.UserStatusEnabled`（封禁拒绝 401）；`token.Group` 不在用户可用分组内直接拒绝；支持 `token.Group="auto"` 限定到已配置倍率的分组；`viewerKey` 绑定 `userGroup + 排序后的全部可用分组列表`。新增测试覆盖封禁用户、越权 group、跨身份 If-None-Match 不返回 304。 |
| 5 | **P1（身份层 N+1 SQL 查询风暴）** | `BuildUnifiedModelCatalog` 在带 `sk-` 身份访问时，对每个模型单独调 `GetModelByName`（SQL 1）+ `GetModelContract`（SQL 2）+ 可能的 `AliasOf` 继承查询（SQL 3），100 个模型产生 200–300 次 SQL。 | 在 `BuildUnifiedModelCatalog` 开头一次性批量预取 `Model` 列表和 `ListModelContracts()` 构建 map，身份层分组重算全程 **0 次循环内 SQL**。 |
| 6 | **P1（MCP 治理上限被契约覆盖丢失）** | `applyContractToView` 直接用契约的 `image.max_items` 和 `prompt.max_chars` 覆盖了 MCP 治理画像的 `max_ref_images` / `max_prompt_chars`（当契约未声明 `image` 参数或 `max_items` 时，返回 `nil` 导致治理上限彻底丢失，MCP 放开超限调用）。且修改 `v.Params` 后未同步 `v.ContractSummary.Params`，导致卡片 `parameters` 与 `input_schema` 约束不一致。 | 治理上限与契约上限**取更小值（取严不放宽）**，并同步写回 `v.Params` 与 `v.ContractSummary.Params`，保证卡片 `parameters`、卡片 `input_schema`、出站 `ValidateParams` 三者约束完全一致。新增 `TestMCPGovernanceCapsNeverLoosenedByContract` 验证。 |
| 7 | **P1（视频契约「界面选 A、实发 B」）** | `video-workspace.tsx` 在契约路径下把 `resolution` 硬取为 `resParam.enum[0]`（用户选 1080p 实发 enum[0]=480p/720p），且 `duration` 越界时取 `allowedDur[0]` 未通知用户，卡片显示的还是原值。 | 新增纯函数 `resolveVideoContractParams` + `pickBestAllowedValue`（精确匹配 → 大小写无关匹配 → 数值最近清晰度档），提交前同步更新任务卡片的 `durationSeconds`/`resolution` 并通过 `toast.info` 明示调整原因。`ratio` 同样按契约 `enum` 收敛。 |
| 8 | **P1（默认隐藏 `stream` 误导客户端）** | 主档未填 `streaming` capability 时，`narrow.go` 会把 `stream` 参数从 `params` 里删掉（线上快照实测 65 个 `chat.completions` 契约中 16 个缺 `stream`），使外部 Studio/Playground 误以为模型不支持流式。 | 将 `stream` 从未知能力隐藏列表移到 `conditional`（保留参数并标注条件性），同步保留流式示例生成能力。 |
| 9 | **P2（MCP 未映射参数静默丢弃 & Ark 轮询多余 Distribute）** | ① MCP `buildPayloadFromContract` 对 `in.Size`/`in.Quality` 在契约无对应参数时 `key == ""` 静默丢弃（用户以为设了参数实际没生效）；② `/pg/contract/ark-tasks/:task_id` 轮询链多余挂载 `Distribute()`，客户端若给 GET 带 `Content-Type: application/json` 会因空 body 解析失败被误拒 400。 | ① 未支持的 `size`/`quality` 显式返回 `CodeParamNotDeclared` 错误，绝不静默吞参；② Ark 轮询改为直接调用 `controller.ApiduoArkTaskFetch`（只按 `userID + taskID` 归属查询），移除 `Distribute`。 |

### 对抗审查中查证为「无问题」的疑点（排除误报）
- **Playground 会话临时令牌白嫖/欠费**：`IsPlayground` 仅豁免 `PreConsumeTokenQuota`（令牌维度的额度统计），`BillingSession` 钱包预扣与结算对用户钱包照常执行，与官方 `/pg` 完全一致。
- **分组越权**：`Distribute` 对 `isPlaygroundRequest`（由 `ApiduoClientPathKey` 的 `/pg` 前缀判定）请求体里的 `group` 参数强制走 `playgroundGroupAllowed(userGroup, group)` 校验，非用户可用分组返回 403，临时令牌不会越权放大分组。
- **外部 Studio 跨用户缓存串号**：Studio `catalogCacheKey` 已包含 `shortHash(token)` 身份摘要，不同 Token 缓存隔离；304 复用缓存也是基于同 token 的缓存键。仅建议保持现状。
- **`task_price_preview` 单位**：`relay_task.go:398` 中 `quota = cost * common.QuotaPerUnit`，确认表达式 `cost` 单位即美元，单位换算正确。
- **任务查询越权**：`ApiduoImageAsyncTaskFetch` 与 `ApiduoArkTaskFetch` 内部均调用 `model.GetScopedTask(c, c.GetInt("id"), taskID)`（按 `user_id` 隔离），无跨用户读任务问题。

---

## 8. 第三轮深度复核（第一性原理 + 对抗审查）结论与追加根因修复（11:10–12:45）

针对 `1da90d0d9`（第二轮对抗审查后的 HEAD）再次进行全链路源码级复核。**结论：第二轮 CI 虽全绿，但仍存在 20+ 个会导致「误杀合法请求 / 静默丢参 / 计费状态不一致 / 吞掉数据库错误 / 测试假覆盖」的真实缺陷**，其中多项已通过最小复现测试实测复现，并在 moejs 真实插件执行引擎上交叉验证。

### 8.1 本轮确认并已根因修复的缺陷清单

| # | 严重度 | 缺陷与第一性原理根因（均已实测/读码证实） | 修复与回归验证 |
|---|---|---|---|
| 1 | **P0（豆包档位 `1K/2K` 被全量误杀）** | `ValidateParams` 先放行 `enum` 命中，随后又对 `"1K"` 执行像素正则 `^\d+x\d+$` 报 `PARAM_PATTERN_MISMATCH`。实测 `"1K"`、`"1.5K"`、`"2K"` 全部被拒。同理 `size.default="1K"` 触发 `MODEL_LIMIT_CONFLICT` 导致整个契约解析失败。 | 引入 `EffectiveParam.acceptsEffectiveValue` / `AcceptsValue` 作为**唯一值域判定入口**（`EnumOpen=true` 时枚举成员为合法预设，不再要求匹配自由值 pattern）；`merge.go` / `narrow.go` / `validate.go` / `example.go` 全部收口到该方法，且 `p.accepts` 内部统一非开放枚举的成员检查。`schema.go` 保持标准 JSON Schema `anyOf` 表达开放枚举。 |
| 2 | **P0（MCP 契约三方不一致 + 合法像素尺寸被拒）** | `mcp/service.go` 的 `ParamSpec` 缺少 `EnumOpen` / `MinPixels` / `MaxPixels` 等字段，转换时直接丢弃；同时 `effectiveParamFromMCPParamSpec` 把 `Source` 硬编码成 `"template"`。实测卡片 `input_schema` 变成「封闭 `enum` + 像素 `pattern`」双重矛盾约束，合法的 `1360x768`（不在档位枚举内）被 MCP 拒绝。 | `ParamSpec` 补全 `EnumOpen` / `MinPixels` / `MaxPixels` / `MaxAspectRatio` / `MinSidePixels` / `MaxSidePixels` / `UIControl` / `Example`；重写 `applyContractToView` 让卡片 `parameters`、`input_schema`、出站 `ValidateParams` 全部派生自同一个合并后的 `mergedSummary.Params`，治理上限仍取 `min` 不放宽。 |
| 3 | **P0（MCP 静默丢参 / 用默认值顶替用户输入）** | 当契约不含 `n` 参数而调用方传 `n=2` 时，`buildPayloadFromContract` 跳过写入后又经 `ApplyDefaults:true` 填入默认 `n=1` 发出（实测复现）；调用方传参考图而契约无 `image` 时参考图被静默丢弃（实测复现），但卡片 `max_reference_images` 仍显示治理上限（如 3）。`audio.speech` 的 `instructions` 等未声明字段也未经拦截直发上游。 | 契约无 `n` 而传 `n`、无参考图参数而传参考图时，均显式返回 `CodeParamNotDeclared` / `CodeRefImagesUnsupported`；契约无参考图参数时 `MaxRefImages` 如实为 `0`。`audio.speech` 契约路径按契约声明的语义键组装 payload，未声明的 `voice/format/speed/instructions` 一律显式报错拒绝；契约事实推导出的 `min_items>=1` 参考图数组自动标 `Required`。 |
| 4 | **P1（插件补充表像素/比例约束与真实 JS 执行器不符）** | 补充表定义了 `AspectRatioLimit`（4/8/16）、`UnsupportedFields`、`MinRefImages` 但 `mergeImageProfilesIntoFacts` 从未消费；像素比例硬编码写死 `16:1`（阿里系 4:1 / 8:1 限制形同虚设）；legacy t2i 在插件里限制的是「每边 512..1440」而非「面积 >= 262144」；`wan2.5-t2i-preview`、`wan2.6-t2i` 画像缺失或偏差；`wan2.5-i2i-preview` 的 `maxPixels` 写错（插件 `legacy_edit` 为 `1280*1280`）；混合画像交集时 `minPixels=0` 会覆盖非零下限。 | `EffectiveParam` / `ModelFacts` 增加 `MaxAspectRatio` / `SideBounds`（与 `PixelBounds` 同时取严求交集，含 `w*h` int64 溢出保护），支持面积+单边+长宽比联合约束；重写 `mergeImageProfilesIntoFacts` 消费 `AspectRatioLimit` / `UnsupportedFields` / `MinRefImages`（仅当所有候选均为纯图生图时要求参考图）；修正补充表各行参数（补 `wan2.5-t2i-preview`、`wan2.6-t2i` 缺失项）。**新增 moejs 交叉测试 `TestImageContractNeverRejectsPluginAcceptedRequests`**：直接运行真实 `decodeRequest` + `convertImage` / `buildSubmitRequest` 全链路对比数千组合，实测 **0 例误杀（over=0）**。 |
| 5 | **P1（`model-catalog` 泄露广场隐藏模型 & 空数组变 `null`）** | 未调用 `/api/pricing` 的 `IsModelHiddenFromPlaza` 过滤，实测已退役隐藏模型仍通过新接口返回；过滤后为空时 `var out []UnifiedCatalogItem` 序列化为 `"items":null`，外部 Studio `modelCatalogClient` 遇 `!Array.isArray(body.items)` 直接抛 `bad_catalog` 异常；匿名请求也输出了 `viewer` 块；价格视图未使用 `PublicLifecycleViews` 导致活动价缺失。 | 模型层统一用 `IsModelHiddenFromPlaza` 过滤并接入 `PublicLifecycleViews`（补齐 `price` 视图、`supported_endpoint_types` 透传），空结果固定返回 `[]`；匿名访客省略 `viewer`；Studio `modelCatalogClient` 优先消费原生 `supported_endpoint_types` 并承接 `task_price_preview` / `task_usage_billing`（修改位于 Studio 工作区，未替外部会话提交，见 §8.3）。 |
| 6 | **P1（`model-catalog` 与 `TokenAuth` 身份语义多处偏差）** | ① `token.Group=="auto"` 过滤不到分组时回退为全量可用分组（权限放大）；② 不校验令牌 IP 白名单与废弃分组倍率；③ 不支持小写 `bearer sk-...`；④ DB 错误也返回 `401` 而非 `500`；⑤ `tokenGroupOf` 死代码残留；⑥ 非 `auto` 令牌 `Group` 错误时错误信息无区分。 | 与 `TokenAuth` 逐项对齐：`auto` 按 `GetUserAutoGroup` / `FilterUserTokenAutoGroups` 精确收敛（不回退全量）、非 auto 分组检查 `ContainsGroupRatio` 废弃状态、校验 IP CIDR、兼容大小写 `bearer`、区分 `ErrDatabase` 返回 500、移除死代码、`viewerKey` 纳入令牌分组维度。 |
| 7 | **P1（批量迁移 Apply 吞掉底层 DB/事务错误返回假成功）** | `ApplyMetadataMigration` 末尾 `if err != nil { ...; err = nil }` 将**所有**事务错误（断连、磁盘满、commit 失败）无条件吞成 `err=nil`。实测关闭数据库连接池后调用，返回 `applied=[], conflicts=[], validation=[], err=<nil>`，控制器随即返回 **HTTP 200 `{"count":0}`** 假成功。 | 引入专用哨兵 `metadataBatchPreflightError` 仅用于业务预检/写入冲突与模型数据校验失败（映射 409/400），底层 DB/事务错误原样返回非 `nil`（控制器映射 **500**）；成功提交后调用 `RefreshPricing()`；提前批量校验 `model_id` 存在性。新增 `TestMigrationDBErrorNotSwallowedAndHealthBucketsConsistent`。 |
| 8 | **P1（`metadata-health` 计数翻倍、键与桶名不一致、偏离方案定义）** | 同一个模型同时 `report.Buckets[canonBucket]++` 和 `report.Buckets[bucket]++`（计数翻倍，实测 `needs_review:1, placeholder_or_stale:1`）；`items[].bucket` 写 `needs_review` 而 `buckets` 键却是 `placeholder_or_stale`；`canonicalHealthBucket` 映射出的四桶并不是方案 §3.3 定义的 `ready` / `needs_facts` / `needs_review` / `misclassified`；分页 `offset` 逻辑错误。 | 按原方案 §3.3 重实现 `classifyMetadataHealth` 四桶判定，`buckets` 与 `items[].bucket` 完全同源、总数无翻倍、`offset`/`limit` 分页正确，`model-contracts.md` 已同步。 |
| 9 | **P0/P1（Playground `/pg/contract/*` 与生产链路割裂）** | ① `/pg/contract/sync` 直接 `PlaygroundImage` / `Relay`，绕过了生产插件协议链（`RouteTaskPluginEndpoint`/`PrepareTaskPluginEndpoint`/`RelayTaskPluginEndpoint`）、同步桥 `ApiduoSyncBridgeServe` 与 `ModelRequestRateLimit`；② 临时令牌在 `Distribute` **之前**注入（`UsingGroup` 未解析），而 `RelayTask` 异步提交根本不会调 `setupPlaygroundRelay`；③ `/pg/contract/async-images` 未挂 `ApiduoTaskActionHeaderBridge` 和 `ModelRequestRateLimit`；④ `playgroundContractSessionToken` 手动 `io.ReadAll` body 后未保证下游 `Request.Body` 可读，且未在插件选路前剥离 `group`（`RouteTaskPluginEndpoint` 在 `Distribute` 内部提前调 `SelectChannelForRequest` 读 `UsingGroup`）。 | 重写 `router/apiduo_playground_contract.go` 与 `controller/apiduo_playground_contract.go`：`/sync` 在路径白名单 + 模型 `operation_contracts` 白名单后，走 `ModelRequestRateLimit`、对 `/responses`/`/images/generations`/`/images/edits` 走 `RouteTaskPluginEndpoint`+`PrepareTaskPluginEndpoint`，并在 `PlaygroundContractSync` 中统一走 `RelayTaskPluginEndpoint`（包含 `ApiduoSyncBridgeServe` 同步桥与插件协议桥）；`/async-images` 与 `/ark-tasks` 补全与生产静态提交路由完全同形的中间件链；会话 `group` 在选路前校验可用性、写入 `UsingGroup`/`TokenGroup` 并从 JSON body 剥离（不污染上游）；临时令牌在 `Distribute` 选定渠道与分组后、以 `UsingGroup` 创建。 |
| 10 | **P1（守卫 `off` 模式读取影响共享游标、`/pg` 下校验失效、折叠制造误拒）** | ① `peekRequestBody` 用 `io.ReadAll` 读共享 storage 并 `Seek(0)`，而 `getModelFromRequest` 设的 `c.Request.Body` 是共享游标 `storage`；② `contractTargetForRequest` 用 `clientPath`（`/pg/contract/sync`）查表导致 `/pg` 下 `enforce` 模式完全不生效；③ `selector=body` 时路由解析出的 `modelRequest.Model` 未回填校验 map（如默认 `dall-e` 模型），误报 `model is required`；④ `aspect_ratio` 折叠在 `warn` 模式也会改写请求体，且不看 `size` 约束（封闭枚举 `"1K"` 时强塞 `"1360x768"` 制造校验失败）；⑤ `fmt.Sscanf("%f")` 接受 `"16:9abc"` 尾随垃圾。 | 守卫改用 `common.GetBodyStorage(c).Bytes()`（不触碰共享游标）；统一用改写后的 `URL.Path` 映射 `opTarget`，并区分同步/异步 `targetPath` 选择对应契约；`selector=body` 缺 `model` 时用已解析的 `modelRequest.Model` 补齐；`warn` 模式绝不修改 body；`foldAspectRatio` 仅在 `enforce` + `source=contract` 下且结果满足 `size` 约束（`sizeParam.AcceptsValue`）时生成并保留 `aspect_ratio`；`parseRatioParts` 改用 `strings.Cut` + `strconv.ParseFloat` 严格解析。 |
| 11 | **P1（前端 `model_selector='path'` Gemini 契约被前端路由到死路径）** | 前端 `resolvePlaygroundRoute` 把 `model_selector='path'` 指向 `/pg/contract/sync`，而第二轮后端修复已禁止 `/sync` 处理 Gemini——前后端互相矛盾，Gemini 契约经前端调用 100% 400。 | `resolvePlaygroundRoute` 对 `model_selector='path'` 返回专用 `/pg/contract/gemini/<model>/<verb>` 路由（接收 `modelName` 参数），新增单测锁定。 |
| 12 | **P1（视频契约轮询重复挂载、账本结算丢失、终态误判）** | `video-workspace.tsx` 提交后 `patchTask(localId, {id: submitted.taskId})` 修改 React 本地主键 `task.id`：本地账本键（`ledger.billingByKey[task.id]`）随之改变导致轮询旧闭包与新键错配、账单归属丢失；`applySnapshot` 不写回 `requestId`；`phase === 'succeeded' || urls.length > 0` 在 `succeeded` 但 `urls` 为空时判成功并记录 0 产物；`404` 后未停止重试。 | 新增独立 `remoteTaskId` 字段，保持本地账本主键 `task.id` 恒定不变，`pollUrl` 携带远端任务 ID，`index.tsx` 挂载条件同步支持 `task.pollUrl`；`applySnapshot` 写回 `requestId`；终态判断要求 `succeeded` 必须带产物 URL（无产物 URL 判失败并给出明确错误），错误信息支持多层 `error.message` 提取；`404` 置 `pollingPaused` 停止重试；`videoResolutions` 按契约 `resolution.enum` 过滤。 |
| 13 | **P2（前端表单/尺寸吸附/广场展示细节）** | ① `submitImageByContract` 无条件传 `size`（即使契约无 `size` 参数）与 `response_format`（不看契约枚举是否只允许 `b64_json`）、自定义 `extra` 不校验白名单直传；② `image-stage.tsx` 比例 `auto` 仍强塞 `size`、非 tier 契约的 `count` 越上限未归位、自定义契约参数无 UI 输入；③ `capabilities.ts` 把 `2K` 和 `4K` 都映射到 `2048`、像素枚举用 `sizeFor` 舍入值反推比例导致漏配；④ `migrateFieldValues` 对 `minItems` 判断写反（长度不足时保留非法短数组），忽略 `enum_open`；⑤ 广场参数表 `enum_labels` 只显示标签值不显示键名、来源列未区分 `contract`（已配置）；⑥ i18n 新增键在 `zh-TW`（多了 `Configured`）和 `ja`（多了 `Source`）不一致。 | 提交编译器按语义键查找 wire 键、只发送契约声明的参数、`response_format` 尊重枚举白名单；`auto` 比例不强塞 `size`（除非 `size.required`）；`sizeFromContract` 对 `value_format=tier` 直接吸附契约档位字符串；渲染时归位 `count`；`ImageStage` 增加契约自定义参数 JSON 输入区（提示可填键名）；`capabilities.ts` 按枚举真实 `w/h` 比例匹配；修正 `minItems` 迁移与 `enum_open` 保留；来源标签区分 `contract` 已配置、标签显示 `value: label`；清理跨语言多余 overlay 键并保证 7 语言新增键集合严格一致。 |
| 14 | **P1（测试治理假修复掩盖生产数据竞争）** | 第一轮 CI 修复时：① `quota_notify_gate_test.go` **手写了一份生产函数的私有副本**测试它自己（丢掉对真实生产函数的覆盖）；② `funding_test.go` 用 `time.Sleep(150ms)` 赌后台 goroutine 已跑完（第三轮实测 `-race` 仍抓到与后续 `TestCodingPlanExtraRefundOnce` 和 `TestRefundTaskQuota_Subscription` 的 `DATA RACE`）；③ `TestProbeRedactsKeyFromResponseSnippet` 把对 `chat` 端点的强断言放宽成「不泄露即可」。 | ① 用自有钩子 `quotaNotifyAsyncWrap`（`service/apiduo_quota_notify_hook.go` 定义，在 `quota.go` **既有** `APIDUO:quota-notify-gate` 块内原地包装闭包，默认恒等返回、0 新增标记块）在测试侧 `wg.Add(1)` 同步注册、`defer wg.Done()` 精确回收，**测试真实生产函数**；② 在自有测试守卫文件 `init()` 中默认关闭 `service` 测试二进制的 `common.QuotaRemindEnabled`（仅 `TestQuotaNotify*` 专项在隔离上下文中临时开启并精确 `wg.Wait()`），移除 `funding_test.go` 的 `time.Sleep(150ms)`；③ 恢复并强化 `TestProbeRedactsKeyFromResponseSnippet`：用 mock server 阻塞非 chat 端点直到 chat 的 401 触发取消，确定性断言 `chat` 状态为 `auth_failed` 且含 `[REDACTED]`、`Incorrect API key provided`，其余端点 `skipped` 且无泄露，连续 5 次 `-race` 通过。 |

### 8.2 第三轮复核中查证为「无问题 / 基线既有」的疑点（排除误报）

1. **`publicMessage` 脱敏改动（`relaykit/types/error.go`）无回退、是正确修复**：`e.Err` 为真实网络错误（`*url.Error` 等）或包含 `networkDiagnostic` 时仍整体替换为 `NetworkErrorMessage`；非网络错误（如上游 401 `Incorrect API key provided: sk-...`）走 `MaskSensitiveInfo`（内部已含 `MaskCredentialTokens`），既脱敏凭据又保留厂商错误语义，恢复上一轮的修复后所有安全测试通过。`channel_endpoint_probe_test.go` 与 `model_lifecycle_test.go` 中针对 `origin/main` 基线既有代码（`v0.0.414` 引入 `shared-*` 前缀、`probeUpstreamEndpoints` 401 取消兄弟请求）的断言修正是对齐既有基线行为，非掩盖本 PR 缺陷（其中 probe 测试本轮已进一步用可控时序恢复为更强的确定性断言）。
2. **Playground 钱包/订阅计费未被 `IsPlayground` 豁免**：核查 `service/billing_session.go` 与 `service/quota.go`，`IsPlayground` 仅跳过令牌额度调整（`PreConsumeTokenQuota` / `SettleTokenDelta` / `tokenPrepaid`），用户钱包 `WalletFunding` 与订阅 `SubscriptionFunding` 的预扣和结算照常执行；任务退款屏障对 `PrivateData.TokenId > 0` 才退令牌，会话临时令牌 `TokenId=0` 不会误退到某张真实令牌上。
3. **外部 Studio 目录客户端代码仍在版本控制中**：Studio 仓库 `4d22a58` 是祖先提交，当前分支 HEAD 为并行会话推进的 `607886f`，`modelCatalogClient.ts` 与 `catalog.ts` 的优先调用仍在且未被覆盖（报告 §1 中仅写 commit `4d22a58` 易让人误以为是当前 HEAD，特此补充说明）。
4. **报告 §5.7 中的临时容器已不存在**：实测 `docker ps` 中已无 `apiduo-meta-*-tmp` 容器及 18980/18999 本地进程，仅剩用户既有的 `apiduo-local-*` / `local-*` 常驻服务（未触碰）。

### 8.3 生产基线既有隐患记录（不在本 PR 扩范围修改，供后续立项）

- **`common.QuotaRemindEnabled` 非原子热更新数据竞争**：`model/option.go:525` 在热更新配置时直接写 `common.QuotaRemindEnabled`（普通 `bool` 全局变量），而 `model/quota_reminder.go:51` 与 `service/user_notify.go` 的后台异步 goroutine 无锁读取它。这是 `origin/main` 已存在的竞争点，本轮未改 `common` 字段类型以免触发全仓类型迁移；后续建议改为 `atomic.Bool` 或走配置快照。

### 8.4 本轮验证与交付状态

- **本地后端门禁**：`go vet ./...`（4 模块）、`go build ./...`、`go test -race ./service -count=3`、`-race` 模型任务/计费路径、`make test`（root / relaykit / tokenkit / pluginkit 全量）全绿；`go run ./tools/markercheck` 与 `-cost` 预算检查通过（494 文件 / 2445 块 / 28422 added / 8927 deleted，均已写入预算文件并附书面理由）。
- **本地前端门禁**：`bun check -b`（3010 文件零类型错误）、全量 `vitest run`、`rsbuild build` 通过；`modelregistry` / `model` / `mcp` / `middleware` / `router` / `controller` 包全量测试通过（含 MySQL 8.2 / PostgreSQL 17 三库矩阵测试项在具备环境变量时执行）。
- **外部 Studio**：`src/api/modelCatalogClient.ts` 与 `src/types.ts` 的字段承接增强保留在 `/Users/macstudio/Desktop/wb/apiduo-studio` 工作区（未替并行会话 commit），`tsc --noEmit` 与 `modelCatalogClient.test.ts` 通过；不部署后端时 Studio 继续走既有 `/api/pricing` 回退路径，互不影响。
- **分支重整与合并纪律**：12:45 并行会话将 Passport P1（`8076c02e3`）推入 `origin/main`，本分支已通过单次 squash 合并重整到 `8076c02e3` 之上并解净全部 9 处追加型冲突（路由、7 语 i18n、预算文件，预算按新基线实测更新为 `495/2449/28438/8945` 并通过 `markercheck`），代码 HEAD 为 `e15d4cb7a`，补记本报告 CI 引用后的最新提交 HEAD 为 **`320bb4e51`**（旧历史保存在本地 `backup/unified-meta-before-r3-rebase`）。对应 PR #2 最新远端 CI run **`52904285418`** 已 **全部通过（`conclusion: success`）**——后端 vet/四模块 build/`-race` 计费与任务路径/`make test` 全模块测试（6m16s）与前端 typecheck/4915 项测试/生产 build 双绿（本地同版本前端全量 4915 项测试与生产 build 亦已通过，外部 Studio `tsc` + 228 项测试通过）。PR #2 仍保持 **Draft**，**未合并 `main`、未部署 `apiduo.cn`**（注意：`brand-release.yml` 只检查 `head_commit.message` 是否含 `[skip release]`，直接 merge 本 PR 的 merge commit 若不含该标记会触发发版，故继续保持 Draft 待人工决策）。

---

## 9. 第四轮复核（针对第三轮重写代码的定向对抗审查）

第三轮修复重写了 `ValidateParams`/`AcceptsValue`、网关守卫、Playground 契约路由链、MCP 契约编译与迁移事务。本轮针对这些**新写入代码本身**做独立审查，并用最小复现测试逐条证实或排除。**结论：又确认并根因修复了 6 组真实缺陷（含 2 个会静默篡改或丢弃用户请求参数的问题），另有 5 项疑似问题经测试证伪排除。** 本轮全部改动均落在 OWN 文件内，`markercheck` 上游合并面预算保持 `495/2449/28438/8945` **零增长**。

### 9.1 本轮确认并已修复的真实缺陷

| # | 严重度 | 缺陷与证据（均已测试复现或源码闭环证实） | 修复方案与回归测试 |
|---|---|---|---|
| 1 | **P1（回滚把「无契约」变成「永久钉死的显式契约」）** | 实测：原本无显式契约的模型（`GetModelContract=nil`、操作来源 `source="template"`）执行 `migrate-apply` 后，用其返回的 `rollback_items` 回滚；回滚后 `GetModelContract` **非空**，契约来源变成 `source="contract"`。根因：回滚项用 `delta={}` 覆盖，而 `saveModelContractTx` 对 `delta={}` 也会创建一条 `ModelContract` 行——后续插件/网关事实更新将无法再收紧该模型契约。 | `MetadataMigrationApplyItem` 新增 `restore_absent` 字段；`Apply` 生成 `rollback_items` 时若原模型无生效契约（nil 或墓碑）则标记 `RestoreAbsent: true`；回滚时在**同一事务内**调用抽取的 `deleteModelContractTx`（按 `expected_revision` 乐观锁软删除）恢复原「无显式契约」状态。回归测试 `TestMetadataMigrationRollbackRestoresAbsentContractState` 锁定回滚后 `GetModelContract()==nil` 且来源回到 `template`。 |
| 2 | **P1（MCP 静默丢弃用户提示词）** | 实测：契约中未声明 `prompt` 参数时调用方传 `Prompt: "cat in hat"`，`buildPayloadFromContract` 不报错，发出的 body 是 `{"model":"m-noprompt","n":1,"response_format":"url"}`——用户的提示词被完全丢弃，上游按默认值空跑且计费。 | `buildPayloadFromContract` 在 `strings.TrimSpace(in.Prompt) != "" && promptKey == ""` 时立即返回 `CodeParamNotDeclared` 错误；视频分支若契约既无 `content` 也无提示词参数时同样显式报错。回归测试 `TestMCPNeverSilentlyDropsPromptAndPreservesContentRoles` 锁定。 |
| 3 | **P1（MCP 静默改写首尾帧角色语义）** | 实测：`absorbUndeclaredParams` 的 `declared` 是硬编码的 7 键列表（不含 `content`），用户传方舟标准 `content` 数组（含 `role: "first_frame"`、`role: "last_frame"`）时先被 `parseArkContent` 拆成普通 URL 列表，随后 `buildPayloadFromContract` 调 `buildVideoContentParts` 把所有图一律重建成 `role: "reference_image"`——首尾帧图生视频被悄悄改成普通参考图生视频。 | 新增 `absorbArkContentPreservingRoles`，把用户显式传入的 `content` parts 原样保留在内部字段 `generateInput.ArkContentRaw`（`json:"-"` 不接受直接反序列化注入）；契约视频编译优先使用 `ArkContentRaw`，仅对**未写 `role`** 的 `image_url` 补默认 `"reference_image"`（遵循 `video_payload_test.go` 的上游约定），显式 `first_frame`/`last_frame` 一字不改地发往上游。 |
| 4 | **P1（守卫在插件协议桥下改写 body 不生效）** | 根因：生产插件路由链中 `PrepareTaskPluginEndpoint` 在 `Distribute` **之前**执行，把解码后的请求快照存入 `ContextKeyProtocolRequest` / `ContextKeyRouteRequest`；守卫在 `Distribute` 内部折叠 `aspect_ratio` → `size` 时只替换了 `BodyStorage`，插件桥 `ValidateRequestAndSetAction` 从 `ContextKeyProtocolRequest` 重新解码，发出的上游请求仍是旧 body（守卫白改）。 | `replaceRequestBodySafely` 后立即调用项目现成的 `middleware.RefreshTaskPluginRequest(c)`：它基于新 `BodyStorage` 重建 `RouteRequest` 与 `BodyText`，并在钉住协议端点时同步替换 `ProtocolRequestContext` 并置 `ContextKeyRequestRefreshed=true`，使 adaptor 在提交时用新快照重跑 `CallProtocolDecode`。回归测试 `TestRefreshTaskPluginRequestUpdatesRouteAndProtocolSnapshots` 验证 `ProtocolRequest.Body.value.size` 与 `RouteRequest` 均为改写后的值。 |
| 5 | **P1（自定义异步图片入口绕过 `n>1` 硬保护）** | 实测：高级异步渠道自定义入站路径（如 `/jimeng/v1/images/generations`）经 `ApiduoAsyncIncomingDispatcher` 重入到 `/v1/images/generations/async` 时，`ApiduoClientPathKey` 保存的是自定义原路径 `/jimeng/...`，守卫 `endpoint.LookupAsync(clientPath)` 返回 false，导致 `n=4` 直接放行（实测 `rejected=false`）。 | 抽出 `isAsyncImageSubmitRequest(c, clientPath)`：除了内置 `/async/v1/images/generations` 与 Playground 包装路径外，还检查 `clientPath` 是否被 `model.ApiduoAsyncIncomingProtocol` 声明为 `images` 协议且当前已改写至 `AsyncImageSubmitPath`（或当前 URL 本身在 `LookupAsync` 中），覆盖重入前后所有形态。 |
| 6 | **P2（守卫同步/异步契约混选、`ValidateParams` 对 `null` 漏检、Playground tools 路径必 400）** | ① 守卫按 `cand.Operation == "images.generate"` 匹配契约时不区分 `cand.Async`，会把 `n.max=1, response_format=["url"]` 的异步契约拿去卡同步 `/v1/images/generations` 的 `n=2, response_format="b64_json"`（实测报 2 个越界错误）；② 必填参数传显式 JSON `null`（如 `{"messages": null}`）时 `ValidateParams` 因 `v == nil` 分支直接 `continue` 静默放行（实测 `issues=[]`）；③ `/pg/contract/sync` 强制要求 body 带 `model`，导致 `model_selector="none"` 的 `tools.search` / `tools.fetch` 契约合法请求（`{"query":"koi"}`）100% 400 `model_required`；即使带了 `model`，后续 `ValidateParams` 也会报 `MODEL_FORBIDDEN`。 | ① 守卫匹配图片契约时强制要求 `cand.Async == isAsyncSubmit`；② `ValidateParams` 区分 `!present`（`PARAM_REQUIRED`）与显式 `v == nil`（必填报 `PARAM_INVALID_TYPE`，可选参数 `null` 保持向后兼容放行）；③ `/pg/contract/sync` 对 `pkg/endpoint.Match` 识别的固定路由名端点（`tools.search`/`tools.fetch`）改走路由模型（`deepseek-search`/`deepseek-fetch`）契约归属校验，并把 body 中的 `model` 字段剥离后再交下游 `Distribute` 与 relay（上游 `DeepSeekToolsHelper` 按 `OriginModelName` 组包，不依赖 body model）。 |

### 9.2 本轮审查并排除的疑似问题（查证后确认逻辑自洽，未误改）

- **疑似：`getJson` 返回 `res.data` 不是任务体导致前端 Ark 视频轮询卡死**：查证 `web/.../lib/request.ts`，`getJson<T>` 返回 `{data: <整个 JSON body>, status}`，因此 `res.data` 恰为 `ApiduoArkTaskFetch` 返回的任务对象本体，轮询解析正确，属误报。
- **疑似：`POST /v1/contents/generations/tasks` 不是注册路由**：查证 `router/apiduo_ark_task_alias.go:43-45` 确实静态注册了 `POST /v1/contents/generations/tasks`（走 `apiduoArkSubmitHandlers`），与 `relay-router.go` 无冲突，属误报。
- **疑似：`saveModelContractTx` 的 `deleted_at = ?` 条件导致更新恒失败**：查证 `DeletedAt` 是 `int64`（非空默认 `0`）而非 `sql.NullInt64`，`deleted_at = 0` 条件成立，已有契约可正常更新（实测 revision 1→2 成功）。
- **疑似：`PlaygroundContractSync` 的 `tokenTrusted=false` 影响计费**：查证 `tokenTrusted` 仅控制「信任额度旁路（预扣降为 0）」优化，不影响真实扣费金额；`IsPlayground=true` 在令牌额度预扣/结算/退款三处一致跳过令牌账本，只走钱包/订阅账本，不会误扣 `token_id=0`。
- **疑似：`Preview.rollback_payload.expected_revision` 是写前版本，直接拿它回滚会 409**：查证属实这是预期语义（`rollback_payload` 是**写前快照**，用于审计对照），真正的可执行回滚载荷由 `Apply` 返回的 `rollback_items`（携带写后 revision）提供；已在 `Preview.RollbackPayload` 中补充 `note` 说明，避免使用者误把写前快照当写后载荷直接提交。
