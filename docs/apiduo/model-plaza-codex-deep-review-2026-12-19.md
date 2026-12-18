---
- 审查时间: 2026-12-19 01:22 – 01:38 (GMT+8)
- 工具: codex exec（codex-cli 0.178.0，`-p deep -s read-only`，gpt-6.3-astra + xhigh）
- 会话: `01a28a2d-a4d2-73e0-845e-dec0d7b8a377`，15m34s，exit 0；input 11,704,892（cached 11,373,972）/ output 39,999（reasoning 1,732）
- 只读保证: 只读沙箱 + 任务书禁止写操作；前后 `git status --short` 同为 20 项既有未提交改动，无新增/修改
- 仓库 HEAD: `ab4027a4c`（tag apiduo-v0.0.349）
- 审查范围: 模型广场（`web/src/features/pricing/`）、公开目录/用量/性能接口、模型元数据管理与场景片管理 API/界面、`/api/models*` 的 PAT 权限映射
- 背景文档: `model-plaza-audit-2026-11-25.md`、`plaza-scenes.md`、`agent-model-plaza-api.md`、`discount-plaza-e2e-2026-11-30.md`
- 输出: 「一、调度方核实」为对 Codex 结论逐条复核的结果；「二、Codex 审查原文」为 final message 逐字原文（未改一字）
---

## 一、调度方核实

### 1.1 总体结论

Codex 共给出 41 条发现（高 13 / 中 22 / 低 6）+ 产品建议 7 项 + 观察 6 项 + 明确不照搬 4 项 + 管理 API 专题。**抽查/逐条核对未发现虚构项**：所有被引用的文件、行号与代码行为均对得上。

核实结果：

| Codex 级别 | 条数 | 逐项核实属实 | 属实但严重度需修正 | 抽查部分属实 | 未逐条复核（标注为建议性/低风险） |
|---|---:|---:|---:|---:|---:|
| 高 | 13 | 12 | 1（#13 应降为中） | 0 | 0 |
| 中 | 22 | 14 | 0 | 5（#24 #28 #30 #31 #35） | 3（#25 #34 及 #17 理论项已读代码确认） |
| 低 | 6 | 3（#36 #37 #38） | 0 | 0 | 3（#39 #40 #41） |

**值得注意**：Codex 报告的 13 条高危里，有 4 条（#4 #5 #19 #20 #22 中的场景相关项）与调度方独立读代码时的发现重合；高 #7/#8/#9/#10/#11/#12 也都由调度方逐段读源码确认。整体可信度高。

### 1.2 逐条核实表

图例：✅ 属实（已读代码核对）｜⚠️ 属实但级别/范围需修正｜🔶 抽查属实（部分细节未逐行）｜➖ 未逐条复核（低风险/建议性）

#### 高（13）

| # | Codex 结论 | 核实 | 证据 / 备注 |
|---|---|---|---|
| 1 | `model:write` 可经删除接口改渠道；Root 受限 PAT 越过定价写权限 | ✅ | `controller/model_meta.go:207-221,230-251` 仅对 `remove_pricing` 判 `RoleRootUser`；`remove_from_channels` 无权限检查，`modelsRoute.Use(middleware.AdminAuth())` 未挂 Casbin `RequirePermission`（仅 `router/channel-router.go` 使用）；`model/model_meta.go:512-539` 改 `channels.models` + `UpdateAbilities` + `InitChannelCache`。PAT scope 映射 `DELETE /api/models/:id`→`model:write`，未区分副作用。 |
| 2 | 面板编辑模型会清空 `alias_of` | ✅ | `web/src/features/models/lib/model-form.ts` 全文无 `alias`（grep 无命中）；抽屉 `model-mutate-drawer.tsx:178` 调 `updateModel`→`api.ts:71-80` PUT `/api/models/`；`controller/model_meta.go:180-196` 走 `m.Update()`，`model/model_meta.go:443-445` `Select(... "alias_of" ...)` 写零值。 |
| 3 | PATCH 会覆盖他人刚提交的字段 | ✅ | `controller/model_meta_patch.go:40-53` 事务外 `DB.First(&mi)` → `ApplyPatch` → `mi.Update()`；`model_meta.go:407-445` 事务内 `lockForUpdate` 只取 `previous` 做校验，`Updates(mi)` 写事务外构造的整行。调度方独立发现重合。 |
| 4 | 场景两条写路径 + 跨实例丢更新 | ✅ | `plaza-settings-section.tsx:189-197` 走 `updateOptions.mutateAsync` → `api-apiduo-batch.ts:28` `PUT /api/option/batch`（不持有 `plazaSceneWriteMu`，也不走 `/api/models/scenes*`）；`model/plaza_scene.go:37` 的锁是进程内 mutex；多实例靠 `BumpSyncTopic` 异步（`service/node_sync.go` 3s）刷新本实例 `OptionMap`，read-modify-write 窗口内互相覆盖。 |
| 5 | 场景接口 DB 写失败仍可能返回成功 | ✅ | `model/option.go:335,340`：`DB.FirstOrCreate(&option, ...)` 与 `DB.Save(&option)` 的 `.Error` 均未检查，随后 `BumpSyncTopic` + `updateOptionMap`（返回 nil）。`savePlazaSceneSetting`（`model/plaza_scene.go:102-117`）全部经过 `UpdateOption`。注：是上游既有写法，非广场新引入；修在场景路径或一并修 `UpdateOption` 均可。 |
| 6 | 目录 / 价格 / 用量可见范围不一致 | ✅ | `controller/pricing.go:34-55` 按 `GetUserUsableGroups(userGroup)` 过滤；`controller/model_catalog.go:19-37`→`model/model_catalog.go:150-250` 用全量 abilities 聚合（不传用户分组，仅删 `meta.Status!=1`）；`model/model_usage.go:48-66` 全量日志聚合无分组/上架过滤。 |
| 7 | 登录客户直接刷新广场可能缓存匿名价 | ✅（静态） | `web/src/main.tsx:40-45` 在 router 创建前 `prefetchQuery(pricingQueryOptions)`；`web/src/lib/http-client.ts:124-133` 只在 store 有 `accessToken` 时加 Bearer；`controller/pricing.go:41-85` 使用 `userGroup` 与 `c.Get("id")` 生成折扣；`use-pricing-data.ts:22-26` 固定 key `['pricing']` + staleTime 5min；`routes/__root.tsx:55-65` 的 sid 订阅在 RootComponent 挂载后的 `useEffect`。**未做浏览器冷启动实测**，需网络录制确认。 |
| 8 | 详情分组价与卡片/真实计费倍率不一致 | ✅ | `model-details.tsx:1309,1336` `const ratio = props.groupRatio[group] || 1`（动态价 `groupRatioMultiplier: ratio`；静态分组表同样读 `props.groupRatio`），未用 `getDisplayGroupRatio`（`model-helpers.ts:42-89`，含个人折扣与零倍率保护）；`|| 1` 还会把合法 0 倍率改回 1。 |
| 9 | 未定价模型可能显示 `$75/M` | ✅ | `setting/ratio_setting/model_ratio.go:385-393` 查不到返回 `37.5, SelfUseModeEnabled`；`model/pricing.go:386-388` `modelRatio, _, _ := GetModelRatio(model)` 丢弃 ok；前端 `price.ts:53` `base = model.model_ratio * 2 * ratio` → 37.5×2=75。 |
| 10 | 删定价时插件覆盖价残留 | ✅ | `model/model_meta.go:567-571` 对 `values` 的每个 map 只 `delete(entries, name)`；`billing_setting.PluginBillingExprKey` = `pluginKey + "::" + model`（`tiered_billing.go:95-97`），不会命中；`replaceModelPricing`（`model_pricing_config.go:148-170`）才清插件键。 |
| 11 | 定价快照并发发布存在数据竞争 | ✅（静态） | `model/pricing.go:84-97` `GetPricing` 无锁读 `lastGetPricingTime`/`pricingMap`；`updatePricing` 在锁内整体重写 `pricingMap`、`vendorsList`、`supportedEndpointMap`；`GetVendors`/`GetSupportedEndpointMap` 同样无锁读。需 `-race` 运行取证。 |
| 12 | 自定义端点覆盖是全局的 | ✅ | `model/pricing.go:326-358` 遍历 `metaMap` 写全局 `supportedEndpointMap[k]`（key 为端点类型），不同模型互相覆盖，map 遍历顺序随机；数组形式在 `pricing.go:298-315` 的 `map[string]any` 解码中不生效（`ValidateModelEndpoints` 却允许数组）。 |
| 13 | 可复制代码示例存在解释器上下文转义风险 | ⚠️ 属实，建议降为「中」 | 已确认：`model-details-api.tsx` 将 `baseUrl`/`endpointPath`/`modelName` 直接插值到 shell/JS 字符串（`buildChatSample`、`buildEmbeddingSample`、`buildGeminiSample` 均如此）。但元数据由持有 `model:write` 的管理面维护；`ValidateModelEndpoints` 只要求路径以 `/` 开头（`model_metadata_sync.go:124`）。无外部不可信输入直接进入，前提是管理员恶意/被攻破 —— 严重度定「中」更合理（同类问题 #30 是「中」）。 |

#### 中（22）

| # | Codex 结论 | 核实 | 证据 / 备注 |
|---|---|---|---|
| 14 | 改元数据后 React Query 目录缓存未失效 | ✅ | grep `model-catalog`：仅 `plaza-settings-section.tsx:197` 做 invalidate；`model-mutate-drawer.tsx:196-199`、`model-actions.ts`、`sync-wizard-dialog.tsx` 均未失效 `model-catalog`；`use-pricing-data.ts:45-53` catalog staleTime 5min，`use-pricing-data.ts:159-175` 优先用 catalog 字段。 |
| 15 | 回填元数据可能让隐藏模型重新上架 | ✅ | `model/model_catalog.go:294-331` 只 `Pluck("model_name")` 查同名，不看 `name_rule`；新建行 `Status:1`（默认 `NameRuleExact=0`）；`resolveModelMetadata`（`model_meta.go:104-128`）exact 优先于 prefix → 可见；且未调 `RefreshPricing`/`BumpSyncTopic`。 |
| 16 | 同类匹配规则无稳定优先顺序 | ✅ | `FillModelSquareStates`（`model_meta.go:137`）`DB.Find(&metadata)` 无排序；`SearchModels`（`model_meta.go:712`）`Order("models.id DESC")`；`resolveModelMetadata` 同规则内「first match」→ 两处可能选中不同行。 |
| 17 | 并发创建/重命名仍可产生重复有效行 | ✅（理论） | `controller/model_meta.go:121-130,180-189` 重名检查在 `Insert/Update` 事务外；`model/model_meta.go:41` 唯一索引 `(model_name, deleted_at)`，未删行 `deleted_at` 为 NULL，PG/SQLite/MySQL 均允许 NULL 重复；事务内不再查重。 |
| 18 | 定价选项首次并发初始化可覆盖 | ✅（窄窗口） | `model/model_pricing_config.go:725-765` `mutateModelPricingOptions`：`readModelPricingMaps(lockForUpdate(tx))` 在行不存在时锁不到行 → `OnConflict DoNothing` 插默认行 → 未重读，直接用读到的旧 `values` 继续 `mutate` + `Update`。 |
| 19 | 场景 `matched` 与真实广场口径不同 | ✅ | `controller/model_scene.go:23-31` 全 `models` 表无过滤（含 `status=0`、无渠道元数据行、前缀规则按 1 行计）；前端 `sceneCount(allModels, scene)` 在 pricing∩catalog 且别名折叠后的集合上算（`use-pricing-data.ts:96-125`、`index.tsx:185`）。调度方独立发现重合。 |
| 20 | 场景条件判定前后端四处分叉 | ✅ | 已核实 4 点：`containsCSVValue` 大小写敏感（`plaza_scene.go:598-608`）vs 前端 `toLowerCase`（`plaza.ts:235-254`）；`time.ParseInLocation(..., time.Local)`（`plaza_scene.go:561`）vs `Date.parse`(UTC)（`plaza.ts:70-76`）；生产容器 `TZ=Asia/Shanghai`（`deploy/prod/docker-compose.apiduo-cn.yml:44,72`）使差异落在本地 00:00–08:00；`time.Duration(limit)*24*time.Hour`（`plaza_scene.go:566`）会截断小数；`validatePlazaSceneCondition`（`plaza_scenes.go:247-271`）未校验 capabilities/modalities 枚举。调度方独立发现重合。 |
| 21 | `all` 场景可写入条件但筛选恒真 | ✅ | `use-filters.ts:280-283` `scene.id !== 'all' ? scene.matches : undefined`；`applyPlazaScenePatch`（`plaza_scene.go:171-175`）对 `all` 不禁止写 conditions；`EffectivePlazaScenes` 会用 override 条件算 matched，前端 `buildPlazaScenes` 也会替换 `all` 的 matches（`plaza.ts:306-320`）→ 计数与点击结果不一致。 |
| 22 | 部分排序不保留既有尾部顺序 | ✅ | `SetPlazaSceneOrder`（`plaza_scene.go:302-315`）`scenes, _ := CurrentPlazaSceneSetting()` 丢弃旧 order；`normalizePlazaSceneOrder`（L319-359）用内置出厂顺序 + 存储顺序补尾，与文档「其余按原相对顺序」不符。另：前端对自定义场景按 legacy `scene.order` 排序（`plaza.ts:324-327`），后端仅在顶层 `order` 存在时排序。调度方独立发现重合。 |
| 23 | 价格筛选/排序/卡片不同报价 | ✅ | `filters.ts:173-201` `getSortPrice` 调 `withBasePricing`/`getCardExamplePrice(..., {tokenUnit:'M'})`/`getDynamicPricingSummary(model, {tokenUnit:'M'})` 未传分组、折扣；`filterByPriceBand`（L205-230）用同一函数。边界：`medium: >1 && <=10`，`high: >10`，而标签写 `≥$10/M`（`filters.ts:218-226` 附近）；`free: price===0` 只看输入单价。 |
| 24 | 阶梯明细/缓存价格格式化数值偏差 | 🔶 | 已确认 `dynamic-pricing-breakdown.tsx:199-203` 非 task 分支 `symbol + (value*rate).toFixed(4)`（未走统一货币格式化）；`price.ts:17-37` `stripTrailingZeros` 删除逗号后 `parseFloat`（逗号小数 locale 如 `0,125`→`125`）。`rate` 语义与充值折算是否真不一致未逐行验证。 |
| 25 | 任务计费单位/附加费摘要可能遗漏 | ➖ | 合理，未逐行复核（涉及 `dynamic-price.ts:124-135,323-356,467-506,611-630`）。 |
| 26 | 对比「只看差异」可能隐藏价格差异 | ✅ | `compare-dialog.tsx:103-113` 价格 `compare` 键仅 `[quota_type, model_ratio, completion_ratio, model_price, billing_expr]`，不含分组/折扣/任务变体；`use-filters.ts:506-518` 对比超 4 个 `slice(0,4)` 静默截断。 |
| 27 | 能力/协议筛选选中态不亮；两组共享 OR | ✅ | `pricing-sidebar.tsx:554-571` `modalitySections` 传 `values={selected}` 但**未传 `multi`** → `FilterSection.props.multi` 为假（L178-197）→ `selected=[]`、`isActive` 走 `props.value === value`（undefined）恒 false；`onChange` 走 `!props.multi` 分支仍能触发 toggle（行为对、状态不亮）。`caps` 同时供 `capabilities` 与 `protocol` 两个 section（L543-565）→ OR 混合、reset 互清。 |
| 28 | 分享链接与 URL 状态两套解析 | 🔶 | 已确认 `use-filters.ts:118-127` `readUrlText` 与 `search-params.ts` 的 zod schema 是两套：`page` 用 `Number()` 且仅 `>=1`（`1.5` 通过），schema 用 `z.coerce.number().int().min(1)`；`readPricingFilterQuery` 对无法解释的对象直接 `String(parsed)`。分享链接 memo 依赖 `modelName`、后台 `z.string().catch('')` 未逐行看。 |
| 29 | 表格分页的每页行数选择器无效 | ✅ | `pricing-table.tsx:46-63` `pagination.pageSize` 固定 `DEFAULT_PRICING_PAGE_SIZE`，`setPagination`（L63-72）只取 `next.pageIndex`；共享分页组件 `pagination.tsx:119-138` 仍渲染 Rows per page `Select` → `table.setPageSize` 被吞。 |
| 30 | 部分 API 示例与端点协议不匹配 | 🔶 | 已确认：`model-details-api.tsx:415` `endpointType === 'embeddings' \|\| endpointType === 'jina-rerank'` 共用 `buildEmbeddingSample`（Rerank 示例缺 `query/documents`）；`buildGeminiSample`（L221-269）：cURL `curl '${url}'` 单引号包 `$NEW_API_KEY`（shell 不展开）、JS `fetch('${url}')` 字面量 `$NEW_API_KEY`、Python/TS SDK 未传网关 base URL。Responses compact / 搜索抓取 / 自定义 method 未逐行。 |
| 31 | 性能页异常桶计为事故；24h 口径 | 🔶 | 已确认 `model-details-performance.tsx:85-103` `incidents: success_rate < 100 ? 1 : 0`、`toGroupUptimeSeries` 同；后端「向后找 7 天最近 24 样本」与读屏 `30 day uptime` 未逐行验证。正面确认：性能主路径用真实 `/api/perf-metrics*`。 |
| 32 | 热度统计口径问题 | ✅ | `model/model_usage.go:48-66` 未过滤 `type=LogTypeConsume`、`Limit(500)`、`total` 为 top500 之和、无别名归并；前端 `use-pricing-data.ts:80-85,175-179` 按 `model_name` 精确匹配（折叠后的别名流量丢失）。另：缓存单槽 + 持锁执行 DB 查询（`model_usage.go:40-47`）属实。 |
| 33 | 管理端定价查询被 HTTP 去重合并 | ✅ | `web/src/features/model-pricing/api.ts:111-118` 以 `URLSearchParams` 作 `params`；`http-client.ts:44-45` key 用 `JSON.stringify(config.params)` → `{}` → 不同 `names` 的 in-flight GET 命中同一 Promise。 |
| 34 | 自动化批量写入缺稳定部分失败/重试边界 | ➖ | 结论为设计/建议性，与代码一致：模型批量逐条提交（`model_meta_patch.go:76-122`），场景批量整体保存失败时 `failed` 中无具体 id（`plaza_scene.go:384-386`）；`model-actions.ts:89-183` 批量启停 `Promise.all` 多请求。 |
| 35 | 上游同步重定向/缓存加固 | ➖ | 抽查：`controller/model_sync.go:86-112` `newHTTPClient` 未设 `CheckRedirect`；`SYNC_UPSTREAM_BASE` 为运维环境变量，无调用方可控 URL（无 SSRF 入口），结论合理。未逐行看 body 缓存时机。 |

#### 低（6）

| # | Codex 结论 | 核实 | 证据 / 备注 |
|---|---|---|---|
| 36 | 模型管理 schema 与实际校验漂移 | ✅ | `controller/model_meta_patch.go:135-167` `tags`/`endpoints` 落入 `default: string`（实际 `patchCSV` 接受数组或逗号串，`endpoints` 还会被 `splitTrimmed` 按逗号拆分）；`ValidateMetadataValues`（`model_metadata_sync.go:99-106`）不校验 `SyncOfficial`。 |
| 37 | `alias_of` 可指向不存在的主模型（文档写必须存在） | ✅ | `validateModelAlias`（`model/model_meta.go:333-338`）：`ErrRecordNotFound → return nil`；`docs/apiduo/agent-model-plaza-api.md:136` 写「只能指向一个已存在的主模型」。 |
| 38 | 内置场景只改图标/条件后会失去本地化 | ✅ | `applyPlazaScenePatch`（`plaza_scene.go:146-151`）首次落库种子行写 `Label: builtin.Label`；`buildPlazaScenes`（`plaza.ts:303-312`）任何非空 override.label → `translated: true` → 跳过翻译；`scene-config.ts:181` 编辑器反而把等于英文源串的视为未改名。属实。 |
| 39 | 搜索索引与端点筛选缺口 | ➖ | 合理，未逐行复核（`filters.ts:379-416`、`constants.ts`）。 |
| 40 | 场景草稿保存期间可丢后续编辑 | ➖ | 合理，未逐行复核。 |
| 41 | 前端公开定价 DTO 类型与响应不一致 | ➖ | 未逐行复核（低风险类型问题）。 |

### 1.3 调度方补充

- **#20 时区分叉的落点已明确**：生产容器 `TZ=Asia/Shanghai`（`deploy/prod/docker-compose.apiduo-cn.yml:44,72`、`docker-compose.yml:45`）。后端本地零点、前端 UTC 零点 → 北京时间 00:00–08:00 期间「今天发布」的模型 `New` 场景两边计数不同。
- **#13 级别**：建议从「高」降为「中」（前提是 `model:write` 仅授予可信管理方；这与 #1 的权限收敛一起看）。
- **#19 补充证据**：`GetModelCatalog` 在 `meta.Status != 1` 时直接 `delete(entries, name)`（`model_catalog.go:221-224`），而 `EffectivePlazaScenes` 的 `matched` 仍计数这些隐藏行；别名在目录中被折叠（`use-pricing-data.ts:96-112`）但 `matched` 按行各算一次。运营用 `matched` 判断「这个片子还有没有模型」会系统性偏高。
- **#22 补充**：除尾部顺序丢失外，前端对自定义场景按 legacy `scene.order` 排序（`plaza.ts:324-327`），前端 `buildPlazaScenes` 在无显式 `order` 场景下按 `order` 字段排；后端 `EffectivePlazaScenes` 无 `order` 时按存储序 → 同一配置两侧顺序可能不同。
- **#5 修复位置**：`UpdateOption` 未检查 DB 错误是上游既有写法；场景路径的修复最小做法是在 `savePlazaSceneSetting` 直接做事务 + 检查错误（参考 `UpdateOptionsBulk` L421-436），不必等上游改 `UpdateOption`。
- **既有文档漂移**（顺带确认）：`docs/apiduo/plaza-scenes.md:9` 写「内置场景（10 个）」（实际 11 个，含 `video`），且 `:86-91` 仍保留「直接写 option」的示例，与现行 `/api/models/scenes*` 契约冲突；`docs/apiduo/model-plaza-audit-2026-11-25.md` 仍提到已移除的能力矩阵视图（`plaza-view-toggle.tsx:30-36` 注释已说明移除）。

### 1.4 只做三件事（调度方意见）

与 Codex 排序一致，并附依赖关系：

1. **权限与删除副作用收敛（#1 + #10）**——`remove_from_channels` 校验渠道写权限与对应 scope；`remove_pricing` 校验 Root + `option:write`；删定价改走 `replaceModelPricing(values, name, PricingValues{})` 清插件键。**这是唯一涉及越权与渠道可用性的问题，先做。**
2. **统一客户有效报价与身份缓存（#7 + #8 + #9 + #23/#26 + 产品 1）**——详情分组价改走 `getDisplayGroupRatio`；未定价模型显式标「未配置」；预取价格按登录态区分 key 或等身份恢复；价格档/排序复用同一有效价。**影响付费判断与费用争议。**
3. **元数据与场景写一致性（#2 + #3 + #4 + #5 + #14 + #19 + #20 + #22）**——面板普通编辑改 PATCH；PATCH 进事务内合并；场景面板并入 `/api/models/scenes*`；`savePlazaSceneSetting` 事务化并查错；保存后失效 `model-catalog`；`matched` 改用目录同源集合；统一条件求值口径；排序保留既有尾部顺序。

紧随其后：**#29/#27/#30/#33** 这类「控件坏了/示例跑不通」的小修（每个都是小时级），以及 #15/#16/#17/#18 的并发/规则一致性。

---

## 二、Codex 审查原文

# 模型广场与管理 API 深度审查（2026-12-19）

## 总体判断

**广场的功能完整度已经足够，下一轮最值得投入的是报价可信度、管理写入安全，以及从选型到首次调用的成功率。** 搜索、多选分面、场景、别名归并、表达式价格、对比和性能数据都有实质实现，但这些功能之间存在多处口径分叉。

目前最严重的问题是，普通模型管理权限可以产生渠道配置变更，管理面板保存元数据会丢失别名，场景写入存在跨实例覆盖和数据库写失败仍可能报成功的风险。客户侧则存在分组折扣与详情价格不一致、未定价模型显示具体价格、部分 API 示例无法直接使用等问题，已经影响商业可信度。

我同意 11 月审计关于继续采用客户端筛选、暂缓收藏和拒绝上游渠道竞价的总体判断。不过，**折扣、任务计费和多实例部署已经改变了部分判断的前提**，需要重新审视。

本次基于工作区源码、已有测试和设计文档进行只读审查，仓库 HEAD 为 `ab4027a4c`。没有修改文件，没有运行构建、测试、数据库操作或实际请求。以下区分静态代码可确定的问题和需要运行环境验证的风险。

---

## 一、代码正确性 / 一致性 / 安全

为便于阅读，以下前端路径使用三个缩写。

- `P/` = `web/src/features/pricing/`
- `M/` = `web/src/features/models/`
- `S/` = `web/src/features/system-settings/site/`

### 高严重级别

### [高] 1. `model:write` 可以修改渠道，Root 的受限 PAT 可以越过定价写权限

- **位置**：`router/api-router.go:463-489`、`middleware/access_token_routes.go:352-380`、`controller/model_meta.go:199-250`、`model/model_meta.go:474-589`、`router/channel-router.go:73`。
- **现状**：单条和批量删除统一要求 `model:write`。请求可以指定 `remove_from_channels`，服务端随后修改渠道的 `models` 字段并重建 abilities。该分支没有检查 `authz.ChannelWrite`。`remove_pricing` 检查了 Root 角色，但没有继续检查 PAT 的 `option:write`。
- **影响**：授予 Agent 模型目录编辑权限，同时授予了它从全部渠道移除模型的能力。即便通过 Casbin 限制了某管理员的渠道写权限，这条路径仍然缺少对应检查。Root 签发的受限模型管理 PAT 也能触及定价删除。
- **最小修复**：保留当前路由和默认删除语义。根据请求实际副作用追加权限检查，渠道移除同时验证渠道写权限及 PAT scope，定价移除同时验证 Root 和定价写 scope。在单删、批删两条路径复用同一组检查。

`service/access_token_scope.go:84-87` 对模型编辑权限的说明只有模型、厂商及上游同步。`service/authz/resources_channel.go:39-41` 已经把渠道模型和路由规则列为独立权限。

这符合 [OWASP ASVS 5.0.0 V8](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x17-V8-Authorization.md) 中 8.2.1、8.2.3、8.3.1 的审查重点。

**建议把这一项作为发布阻断问题。**

### [高] 2. 管理面板编辑模型描述，会静默清空 `alias_of`

- **位置**：`M/types.ts:18-47`、`M/lib/model-form.ts:13-39,95-154`、`M/components/drawers/model-mutate-drawer.tsx:167-180`、`M/api.ts:70-78`、`controller/model_meta.go:139-196`、`model/model_meta.go:443-445`。
- **现状**：后端模型有 `AliasOf`，PATCH 也允许修改。前端模型表单没有这个字段，加载和提交的转换函数均未保留它。抽屉编辑时使用整体 PUT，后端通过 `Select(..., "alias_of", ...)` 显式写入零值。
- **影响**：Agent 建立的模型别名，只要被运营在面板里修改一次描述、标签、许可等字段，就会解除归并。客户可能看到重复模型，原有别名分享链也可能改变落点。
- **最小修复**：普通编辑改用现有 PATCH，只提交脏字段。保留 PUT 处理明确需要整体替换或改名的操作。表单增加只读或可编辑的别名关系展示，显式解除别名才发送空值。

我对后端实际写入字段和前端提交字段做了静态集合比较，结果为：

```text
selectedUnsent = ["updated_time", "alias_of"]
```

`updated_time` 由服务端生成，`alias_of` 是真实的业务字段丢失。

### [高] 3. PATCH 仍可能覆盖其他操作者刚刚提交的字段

- **位置**：`controller/model_meta_patch.go:40-53,105-122`、`model/model_patch.go:46-52`、`model/model_meta.go:407-458`、`model/model_metadata_sync.go:19-39`。
- **现状**：PATCH 先在事务外 `First` 读取整行，在内存中合并补丁，再调用 `Model.Update()`。`Update` 会加锁重新读取 `previous`，但最终写入的仍然是事务外构造的完整 `mi`。
- **影响**：两次修改即使涉及不同字段，也可能互相覆盖。已有元数据事务锁和数据库锚点没有覆盖最初的读取与合并过程。

例如，两个操作者同时读取同一行。

| 操作 | description | license |
|---|---|---|
| 初始状态 | 旧描述 | 空 |
| A 提交 PATCH | 新描述 | 空 |
| B 基于旧快照提交 PATCH | 旧描述 | open |
| 最终可能结果 | **旧描述** | open |

- **最小修复**：在 `metadataTransaction` 内锁定并读取最新行，然后执行 `ApplyPatch`、合并校验和更新。普通 PATCH 只写实际变更列。整体 PUT 增加版本冲突保护，参考 `MetadataRecordVersion` 和已有定价接口的 `expected_version`。

这对 Agent 管理尤其重要。脚本和运营面板并行工作很容易触发该问题。

### [高] 4. 场景配置仍有两条写路径，且跨实例会丢更新

- **位置**：`model/plaza_scene.go:37,76-117,203-215,237-259,302-314,364-387`、`S/plaza-settings-section.tsx:174-197`、`S/use-plaza-scenes-draft.ts:16,169-189`、`web/src/features/system-settings/api-apiduo-batch.ts:22-30`。
- **现状**：专用场景接口通过进程内 `plazaSceneWriteMu` 串行化，从运行时配置读取当前值，再整体写回。面板则把完整场景 JSON 放入 `PUT /api/option/batch`，没有走 `/api/models/scenes*`。
- **影响**：已经与本轮明确的场景写入约束冲突。两个实例分别修改不同场景时，后写实例可以使用旧配置覆盖前一实例的结果。即使单实例，面板整体保存与 Agent PATCH 也没有共享同一个合并锁。
- **最小修复**：将场景管理收敛到专用接口。服务端事务内读取并锁住实际 option 记录，在最新值上合并、校验、保存，提交后更新运行时状态。为整份草稿提供版本或内容哈希，冲突返回 409。

已有跨节点同步不能解决这个问题。

`main.go:134-149` 注册了 Options 和 Models 同步，`service/node_sync.go:121-123` 的节点同步周期为 3 秒。它能让各节点最终加载最新存储结果，无法恢复已经被覆盖的更新。

### [高] 5. 场景接口可能在数据库未写成功时仍返回成功

- **位置**：`model/plaza_scene.go:102-117`、`model/option.go:316-343`、`controller/model_scene.go:180-225`。
- **现状**：场景专用接口最终调用 `UpdateOption`。其中 `DB.FirstOrCreate(...)` 和 `DB.Save(...)` 的 `.Error` 都没有检查，随后执行 `BumpSyncTopic` 和 `updateOptionMap`。
- **影响**：数据库写入失败时，只要内存配置更新成功，接口仍可能给出成功结果。本节点即时回读也可能成功，重启或跨节点读取后配置消失。对于自动化管理，这类假成功比明确失败更难排查。
- **最小修复**：检查每一次持久化操作的错误，事务提交成功后才发布缓存和同步事件。增加数据库写失败注入测试，断言存储、内存、返回结果一致。

这里已有可参考实现，`model/option.go:421-446` 的批量设置保存会检查事务内写入错误。

### [高] 6. 公开目录、价格表和用量接口的可见范围不一致

- **位置**：`controller/pricing.go:16-55`、`controller/model_catalog.go:19-37`、`model/model_catalog.go:156-203`、`model/model_usage.go:48-67`、`controller/perf_metrics.go:17-32,66-89`。
- **现状**：
  - `/api/pricing` 按用户可用分组过滤模型与 `enable_groups`。
  - `/api/models` 返回所有启用渠道聚合出来的模型及对应分组名称。
  - `/api/models-usage` 直接从日志按模型聚合，未与可见目录、用户可用分组或当前上架状态取交集。
  - 性能接口已经使用 `usablePerfMetricGroups` 限制分组。
- **影响**：即使客户在页面看不到某个私有分组的模型，也可能通过公开目录发现其名称、能力和分组信息。用量接口还可能暴露已下架模型、历史模型名及全站调用量。这里确认的是元数据和经营数据暴露，未发现由此直接取得模型调用权限。
- **最小修复**：复用现有可用分组解析，在 Controller 层对共享目录快照做只读投影。用量接口只返回允许公开的模型及统计口径。明确哪些经营指标确实允许匿名访问。

`M/components/model-square-status.tsx:22-26` 已经向运营承诺，模型仅对有对应分组权限的用户可见。公开接口应与该承诺一致。

### [高] 7. 已登录客户直接刷新广场，可能看到匿名价格

- **位置**：`web/src/main.tsx:40-45`、`web/src/routes/__root.tsx:55-65,139-164`、`web/src/stores/auth-store.ts:89-100`、`web/src/lib/http-client.ts:153-157`、`P/hooks/use-pricing-data.ts:22-38`、`controller/pricing.go:41-85`。
- **现状**：入口在身份恢复之前预取 `/api/pricing`，注释认定价格与会话无关。但这个接口实际上返回用户分组覆盖倍率、可用分组、自动分组和个人折扣。React Query 使用固定的 `['pricing']`，新鲜期 5 分钟。
- **影响**：持有有效刷新 Cookie 的客户直接打开 `/pricing` 时，首次请求可能没有 Bearer 身份，匿名响应成功后被缓存。Root 组件的 SID 变更订阅在组件挂载后建立，无法确保覆盖此前的启动过程。由此可能出现登录后刷新反而丢失折扣或可用模型的现象。
- **最小修复**：存在登录提示时，先完成身份恢复再请求个性化价目表。价格查询键带非敏感的身份或会话区分信息，匿名预取不能被已登录查询直接复用。保留公开目录的并行加载能力。

这是静态分析发现的真实时序风险，尚未通过浏览器网络录制复现，建议单独做冷启动回归。

### [高] 8. 卡片、详情分组价和真实计费使用不同倍率

- **位置**：`relay/helper/price.go:74-94`、`P/lib/model-helpers.ts:27-89`、`P/lib/price.ts:162-223`、`P/components/model-details.tsx:1307-1319,1332-1335,1495-1514,1539`。
- **现状**：真实计费先取分组倍率，再应用个人折扣覆盖。卡片和表格的主价格使用 `getDisplayGroupRatio`，已经支持个人折扣。详情分组表却直接使用 `props.groupRatio`，动态分组价还使用 `props.groupRatio[group] || 1`。
- **影响**：详情分组价遗漏个人折扣，且合法的零倍率会在动态价格路径被替换为 1。

以基础输入价 `$10/M` 为例，下表为按代码推导的结果。

| 场景 | 卡片应显示 | 详情分组价可能显示 |
|---|---:|---:|
| 分组倍率 1，个人倍率 0.8 | $8 | $10 |
| 分组倍率 0.4，个人倍率 0.6 | $6 | $4 |
| 动态表达式，分组倍率 0 | $0 | $10 |

第二种情况尤其危险，详情页会低报客户实际支付的价格。

- **最小修复**：详情每个分组复用 `getDisplayGroupRatio(model, group)`，统一处理个人折扣与零倍率。基础价格区仍可保留明确标注的未乘倍率价格。所有有效数值回退使用零值安全的判断。

`docs/apiduo/discount-plaza-e2e-2026-11-30.md` 已验证卡片折扣和扣费，但其验证矩阵没有覆盖这里的详情分组表。

### [高] 9. 未配置价格的模型可能被展示成 `$75/M`

- **位置**：`model/pricing.go:386-395`、`setting/ratio_setting/model_ratio.go:385-393`、`P/lib/price.ts:45-56`、`relay/helper/price.go:132-143`、`controller/model.go:201-212,252-261`。
- **现状**：获取旧倍率时，公开定价构建代码丢弃了 `GetModelRatio` 的成功标志。找不到倍率时函数返回 `37.5`，是否有效取决于 `SelfUseModeEnabled`。前端按 `model_ratio × 2` 计算输入单价。
- **影响**：一个有启用渠道、没有普通模型有效定价、也没有可用表达式的模型，可能在广场上显示 `$75/M`。正常用户调用时却可能得到未配置定价错误，`/v1/models` 的过滤逻辑也可能不列出它。
- **最小修复**：由服务端明确区分已定价、允许使用默认倍率、未定价、任务计费不兼容等状态。公开 DTO 保留兼容字段并新增可判断的状态，前端统一显示未配置或暂不可用，排除价格排序和价格档。

`P/components/model-price-cell.tsx:189-195` 的有限数值检查无法识别本例，因为 `37.5` 本身是有效数值。

### [高] 10. 删除模型定价时，任务插件覆盖价格可能残留

- **位置**：`model/model_meta.go:552-573`、`model/model_pricing_config.go:69-73,128-170`、`setting/billing_setting/tiered_billing.go:96-103,120-130`。
- **现状**：删除定价对每个定价 map 执行 `delete(entries, name)`。普通模型按模型名存储，插件覆盖表达式按 `pluginKey::model` 复合键存储。
- **影响**：管理员勾选“同时删除价格”后，普通定价被移除，插件价格仍有可能保留。若渠道继续提供该模型或后续重新开启，旧覆盖价格会被优先解析。
- **最小修复**：在现有定价事务内复用 `replaceModelPricing(values, name, PricingValues{})` 的清理逻辑，保留其他模型及其他插件绑定。

`controller/model_management_test.go:1433-1492` 的删除定价测试已经覆盖多种倍率、按次价格、表达式和回滚，但该 fixture 没有覆盖插件复合键。

### [高] 11. 定价缓存并发发布不完整，存在数据竞争

- **位置**：`model/pricing.go:84-116,248-256,328-359,367-375,491-514`、`model/pricing_refresh.go:6-15`。
- **现状**：`GetPricing` 的快速路径无锁读取 `lastGetPricingTime`、`pricingMap`，`GetVendors` 和 `GetSupportedEndpointMap` 也直接读取共享变量。刷新过程中逐步重建并填充全局 vendor 切片、endpoint map 和 pricing 切片。
- **影响**：管理操作触发刷新时，客户读请求可能观察到中间快照、不同版本的数据，或产生 Go 数据竞争。全局 endpoint map 边构建边被读取还存在并发 map 访问风险。
- **最小修复**：在局部变量完成一份包含价格、厂商、端点的完整快照，再通过同一把读写锁或原子指针发布。一次请求持有同一份快照。刷新失败继续使用上次完整结果，并记录错误。

`model/model_catalog.go:95-147` 已经有缓存失效代次保护，可以借鉴。这里还需要后续运行 Race Detector 才能给出运行时证据。

### [高] 12. 自定义端点覆盖是全局的，可以污染其他模型的接入说明

- **位置**：`model/model_metadata_sync.go:111-155`、`model/pricing.go:298-315,328-365`、`controller/pricing.go:81`、`P/components/model-details-api.tsx:445-477`。
- **现状**：模型元数据允许定义自有端点和路径，但 `supportedEndpointMap` 仅以端点类型为键。遍历不同模型时，同类型自定义配置直接覆盖全局路径与方法。
- **影响**：给模型 A 配置专属的 `openai` 路径，模型 B 的 API 示例也可能使用该路径。多个模型都覆盖同一类型时，Go map 遍历顺序还可能使结果在刷新后变化。被隐藏模型的端点也在状态过滤之前参与全局构建。
- **最小修复**：保留现有全局端点表作为默认值，增加模型级端点覆盖数据，渲染时按当前模型解析。服务端在生成公开响应时过滤不可见模型的覆盖配置。

另一个契约问题是，`ValidateModelEndpoints` 接受字符串数组和对象两种格式，而 `model/pricing.go:303-315` 在合并配置时只解码为对象。数组形式可以通过保存校验，却不会在这里提供额外端点。

### [高] 13. 公开的可复制代码示例存在解释器上下文转义风险

- **位置**：`P/components/model-details-api.tsx:67-139,143-218,274-333,336-405`、`model/model_metadata_sync.go:111-155`、`controller/model_meta.go:107-130`。
- **现状**：模型名、Base URL、端点路径被直接插入 Shell、Python 和 JavaScript 示例。部分 cURL URL 没有引用保护，JSON 正文套在 Shell 单引号中，SDK 示例多处直接插入字符串。服务端对路径主要检查是否以 `/` 开头。
- **影响**：含特殊字符的合法元数据可能生成不可执行代码。若元数据来源被污染，或具备模型编辑权限的主体滥用该能力，复制到客户终端执行的内容可能改变原本的命令语义。风险发生在客户执行示例时。
- **最小修复**：按 URL、Shell 参数、JSON、Python 字符串、JavaScript 字符串分别编码。限制自定义端点路径的合法结构，无法安全生成时只展示请求结构。补充包含引号、换行、空格等输入的静态生成测试。

描述和标签的 React 文本渲染与这里属于不同的输出场景。对应安全要求可参考 [OWASP ASVS 5.0.0 V1](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x10-V1-Encoding-and-Sanitization.md) 的 1.1.2、1.2.2、1.2.3、1.2.5。

---

### 中严重级别

### [中] 14. 元数据修改后，React Query 的目录缓存仍可能覆盖新数据

- **位置**：`middleware/disable-cache.go:5-10`、`P/hooks/use-pricing-data.ts:22-60,159-175`、`M/components/drawers/model-mutate-drawer.tsx:196-200`、`M/vendor-api.ts:79-85`、`M/components/dialogs/sync-wizard-dialog.tsx:113-118`。
- **现状**：HTTP 层正确设置了 `no-store`。价格与目录在 React Query 中分别缓存 5 分钟，用量缓存 10 分钟。模型保存、启停、厂商操作和同步成功后主要失效 `models`、`vendors`、`pricing`，遗漏 `model-catalog`。合并时又优先采用目录中的描述、标签、能力等字段。
- **影响**：同一个后台标签页返回广场时，可能看到刚刚修改前的描述、能力、别名或发布日期。新上架模型还可能被旧目录过滤掉。`web/src/lib/query-client.ts:41` 关闭窗口聚焦自动刷新，持续打开页面时也不能把 5 分钟理解为必然刷新时间。
- **最小修复**：建立统一的广场数据失效入口。元数据、厂商、渠道可用性、同步与场景变更按影响范围失效目录和价格。外部 Agent 修改后，可利用现有同步版本提供轻量刷新信号。

### [中] 15. 回填元数据可能使隐藏模型重新上架

- **位置**：`controller/model_catalog.go:45-56`、`model/model_catalog.go:262-280,294-331`、`model/model_meta.go:104-128`、`model/missing_models.go:4-29`。
- **现状**：回填取启用渠道里的具体模型名，只检查是否已有同名记录，然后创建 `Status:1` 的精确匹配行。它没有检查模型是否已经被前缀、后缀、包含规则覆盖。精确匹配优先级最高。
- **影响**：例如已有一条隐藏某个模型族的前缀规则，回填会创建更高优先级的可见精确行。也可能丢失原来从规则继承的描述、厂商和能力。回填路径还没有显式调用 `RefreshPricing` 或 `BumpSyncTopic`。
- **最小修复**：回填前用 `resolveModelMetadata` 判断已有有效策略，默认跳过已被规则管理的模型。需要展开规则时，提供显式预览并继承原策略。成功后通知目录和价格缓存。

`model/model_meta_guards_test.go:29-68` 已经验证隐藏前缀和精确行覆盖的行为，适合在同一处补回填回归。

### [中] 16. 模型同类匹配规则缺少稳定的优先顺序

- **位置**：`model/model_meta.go:104-128,135-153,688-714`、`model/model_catalog.go:160,215`、`model/pricing.go:228-234`。
- **现状**：解析函数采用同类规则第一条命中即生效。目录通过 `SearchModels` 按 `id DESC` 加载，价格表与后台广场状态通过无显式排序的 `DB.Find` 加载。
- **影响**：两个前缀或包含规则同时匹配某模型时，目录、价格表、后台“已展示”状态可能选中不同记录。若其中一条隐藏、另一条可见，结果甚至会涉及上下架。
- **最小修复**：统一元数据加载及排序策略。兼容当前规则时可先统一 `id DESC`，后续再考虑是否增加显式优先级。管理页展示具体模型命中的规则。

### [中] 17. 并发创建和重命名仍存在重复有效模型的风险

- **位置**：`controller/model_meta.go:121-130,180-189`、`model/model_meta.go:41,74,368-404`、`model/model_metadata_sync.go:19-39`。
- **现状**：模型重名检查发生在元数据事务之前。数据库唯一索引为 `(model_name, deleted_at)`，正常未删除记录的 `deleted_at` 为空。
- **影响**：两个并发创建请求可以同时通过重名检查。即使后续写入被串行化，第二次写入也没有在锁内重新检查。以 PostgreSQL 默认唯一约束语义为例，包含 NULL 的复合键不能保证两条有效记录互斥，见 [PostgreSQL 唯一约束文档](https://www.postgresql.org/docs/current/ddl-constraints.html)。
- **最小修复**：在已有元数据事务锚点内重新检查重名，创建、改名、回填及同步统一维护有效名称唯一性。数据库约束若要调整，必须分别验证三种数据库和历史数据迁移。

### [中] 18. 定价选项首次并发初始化存在旧快照覆盖风险

- **位置**：`model/model_pricing_config.go:99-125,651-680,725-765`。
- **现状**：定价变更先锁读现有 option 行，缺失的键从默认值构造，之后使用 `ON CONFLICT DO NOTHING` 补建。补建结束后直接使用先前读取的 `values` 进行版本检查和全量更新。
- **影响**：在尚未初始化相应定价键的数据库中，两个节点同时首写可能都基于默认快照计算。发生插入冲突的一方没有重新读取另一节点提交的值，有覆盖先前修改的可能。具体发生条件依赖数据库隔离级别，尤其应验证 PostgreSQL Read Committed 的行为，见 [PostgreSQL 事务隔离文档](https://www.postgresql.org/docs/current/transaction-iso.html)。
- **最小修复**：先确保所有定价行存在，再按稳定顺序锁读最终快照，并在其上执行版本判断。增加空配置库双节点并发首次保存测试。

正常已有定价行路径已经有事务和 `expected_version`，这一项针对首次初始化边界。

### [中] 19. 场景 `matched` 统计的对象与真实广场不同

- **位置**：`controller/model_scene.go:23-30,61-80`、`model/plaza_scene.go:399-489`、`P/hooks/use-pricing-data.ts:96-125`、`P/index.tsx:163-188`。
- **现状**：管理接口直接扫描 `models` 元数据表计算命中数。前端则在价格可用模型、可见目录交集及别名折叠后的行上计算。
- **影响**：

| 数据情况 | 管理接口 | 客户广场 |
|---|---|---|
| 有元数据，无启用渠道 | 可能计入 | 不展示 |
| 元数据已隐藏 | 仍可能计入 | 不展示 |
| 一个前缀规则匹配多款模型 | 按一条规则记录计算 | 按实际模型行计算 |
| 主模型及别名 | 分别计算 | 合并展示 |
| 有渠道，没有元数据 | 不计入 | 可进入广场 |
| 仅指定客户组可用 | 未按客户组区分 | 按用户可用范围过滤 |

- **最小修复**：命中计算改用与公开目录相同的具体模型集合与归并策略。管理接口明确提供统计范围，例如全站可售视角和指定客户组预览视角，保留现有 `matched` 字段兼容。

这是目前最影响 Agent 自主运营判断的问题之一。

### [中] 20. 场景字段和算子白名单基本一致，具体判定存在四处分叉

- **位置**：`setting/console_setting/plaza_scenes.go:81-90,239-271,296-317`、`model/plaza_scene.go:518-608`、`P/lib/plaza.ts:70-76,231-271`、`S/scene-config.ts:40-99`。

实际白名单如下。

| 字段 | 允许算子 | 核对结果 |
|---|---|---|
| `kind`、`license` | `eq` | 基本一致 |
| `capabilities`、输入输出模态、`tags` | `has` | 大小写处理有差异 |
| `context_length` | `gte`、`lte` | 缺失值被当作 0 |
| `release_days` | `lte` | 日期与数字处理有差异 |
| `neq`、`in`、`exists` | 不支持 | 未发现开放执行路径 |

- **现状**：
  1. Go 的 `containsCSVValue` 区分大小写，前端 `matchesCondition` 转小写比较。
  2. Go 用 `time.Local` 的当天零点，前端使用 `Date.parse(YYYY-MM-DD)` 的 UTC 语义。
  3. 数值校验允许浮点数，Go 的发布日期判定先转 `time.Duration(limit)`，小数部分被截断。
  4. 能力和模态的 schema 发布了枚举，但条件校验只要求非空字符串，未知枚举可以通过保存。
- **影响**：同一条配置在面板命中数与客户页面上可能不同。上海时区当天凌晨上新的模型尤其容易产生差异。
- **最小修复**：明确场景条件的大小写、日期时区、日期边界、未知值语义。日期阈值限定为有上限的整数，能力与模态使用现有枚举校验。用同一批固定输入分别验证 Go 和前端结果。

另需注意，`P/lib/filters.ts:482-487` 的普通标签筛选支持逗号、分号、竖线和空白分隔，而场景标签只按逗号拆分。

### [中] 21. `all` 场景可被写入条件，但点击后仍显示全部

- **位置**：`model/plaza_scene.go:171-175,430-434,496-506`、`P/lib/plaza.ts:296-320`、`P/hooks/use-filters.ts:280-283`、`S/plaza-scenes-editor.tsx:146-165`。
- **现状**：面板隐藏了 `all` 的条件编辑入口，专用 PATCH 仍可提交条件。后端和前端场景计数可以应用这些条件，但实际筛选逻辑明确跳过 `all`。
- **影响**：“全部”可能显示一个被过滤过的数字，点击后显示的模型数量却更多。Agent 还可能认为自己成功改变了默认场景规则。
- **最小修复**：服务端禁止向 `all` 写入非空条件。读取历史异常配置时将其固定解释为恒真，保留 id 和现有 URL。

### [中] 22. 场景部分排序没有保留既有尾部顺序

- **位置**：`model/plaza_scene.go:299-359`、`docs/apiduo/agent-model-plaza-api.md:91-94`、`model/plaza_scene_test.go:203-225`。
- **现状**：`SetPlazaSceneOrder` 读取当前状态时直接丢弃旧 `order`。未显式指定的场景按内置出厂顺序和自定义存储顺序补齐。
- **影响**：运营排好整行后，Agent 只想把一个场景挪到前面，可能顺带打乱其他场景。文档承诺的“其余按原相对顺序”无法满足。
- **最小修复**：以当前生效顺序作为补齐基础，先移除本次指定 id，再按请求顺序放到前面。测试加入已有非默认顺序的场景。

另有一处顺序差异，前端在 `P/lib/plaza.ts:324-327` 根据自定义场景的 `order` 排序，后端 `EffectivePlazaScenes` 未配置整行顺序时按存储次序遍历。

### [中] 23. 价格筛选、排序、卡片没有使用同一份实际报价

- **位置**：`P/lib/filters.ts:173-230,260-287`、`P/components/pricing-sidebar.tsx:316-328,439-455`、`P/components/model-card.tsx:84-110`、`P/hooks/use-filters.ts:400-444`。
- **现状**：`getSortPrice` 从表达式取原始 `entry.value`，旧倍率路径固定传入 1。它没有使用当前分组及个人折扣。卡片则应用实际显示倍率，并订阅动态计费时间。
- **影响**：基础输入价 `$2/M`、个人倍率 `0.4` 的模型，卡片显示 `$0.8/M`，却无法进入“≤$1/M”筛选。不同模型专属折扣还会造成价格排序反转。跨时段切价时，卡片更新了，筛选结果未必同步重算。
- **最小修复**：从现有价格解析逻辑提取可比较的数值结果，统一传入分组、折扣和同一计费时间。价格档明确使用折后 USD/1M 输入价，显示货币及充值折算单独处理。

另有三个边界问题。

| 检查项 | 当前行为 | 建议 |
|---|---|---|
| `$10/M` | 被归入中价，标签写高价 `≥$10/M` | 修改标签或边界并统一计数 |
| 输入单价为 0 | 归入 `Free models` | 标为免费输入，或确认所有适用费用都为 0 后再称免费模型 |
| 按次排序 | 可混入按张价格和不同规格任务样例总价 | 只对相同单位及相同规格排序 |

依据为 `P/lib/filters.ts:178-200,218-226`、`P/lib/dynamic-price.ts:304-319,641-671`。

### [中] 24. 动态阶梯价格表与缓存价格格式化会产生数值偏差

- **位置**：`P/components/dynamic-pricing-breakdown.tsx:185-210,285-298`、`P/lib/dynamic-price.ts:216-260`、`P/lib/price.ts:14-37`、`P/components/cached-price-cell.tsx:73-101,117-126`。
- **现状**：普通 token 的阶梯明细直接使用 `value * rate` 和 `toFixed(4)`。任务、按次和按张价格使用统一格式化函数。缓存单元格还对已经本地化的金额字符串执行 `stripTrailingZeros`，把逗号全部删除，再按小数点解析。
- **影响**：充值折算开启时，阶梯明细可能与卡片使用不同价格。小于四位小数精度的正数可能显示为 0。浏览器采用逗号小数格式时，诸如 `0,125` 的纯数字字符串会被解析成 `125`。
- **最小修复**：直接复用动态价格与货币格式化函数，只格式化一次。不要把已本地化的价格重新解析为数字。对低于显示精度的正数使用带边界含义的呈现。增加逗号小数、低价缓存和充值价回归。

`web/src/lib/currency.ts:267-279,302-335` 已经有非零金额和本地化处理，应该沿用。

### [中] 25. 任务计费单位和条件附加费在摘要中可能被遗漏

- **位置**：`P/lib/dynamic-price.ts:124-135,323-356,467-506,611-630`、`P/components/model-price-cell.tsx:117-145`、`P/components/model-card.tsx:121-150,190-215`。
- **现状**：任务 token 的价格单位固定为每百万 token，这是正确的。但混合出现按次与 token 项时，表格会把 token 后缀覆盖为页面当前的 `1K/1M`。任务表达式的固定附加费放入 `secondaryEntries`，卡片主要提取 primary 和缓存读取条目。
- **影响**：当一个模型的多计费变体同时包含按次与任务 token 时，切换到 `/1K` 可能改变标签而没有改变价格数值。带固定附加费的任务，摘要可能只展示用量单价，使客户低估最低费用。
- **最小修复**：以 `entry.unit`、`entry.variable` 和 schema 的单位作为最终依据。固定附加费存在时明确呈现“单价 + 每次附加费”。保留任务表达式现有计费口径。

现有 `P/__tests__/dynamic-price.test.ts:412-451` 已验证纯任务 token 单位，建议继续覆盖混合变体的实际组件渲染。

### [中] 26. 对比的“只看差异”可能隐藏实际价格差异

- **位置**：`P/components/compare-dialog.tsx:99-114,216-223`、`P/index.tsx:140-143,410-422`、`P/hooks/use-filters.ts:270-278,506-525`。
- **现状**：价格差异键仅包含 `quota_type`、`model_ratio`、`completion_ratio`、`model_price` 和 `billing_expr`。实际渲染还受到分组、个人折扣、任务变体等影响。
- **影响**：两款基础定价相同、专属折扣不同的模型，完整对比表能显示不同价格，勾选“只看差异”后价格行却可能消失。
- **最小修复**：比较统一解析后的价格条目，包括实际数值、单位、分组口径和适用条件。无法可靠比较时保留价格行，不评最优。

此外，对比浮条直接显示 URL 中的名称，而弹窗按实际模型集合过滤。重复、失效或不可见的名称可以占用四个名额。`P/components/compare-tray.tsx:26-29,50-53` 和 `P/index.tsx:140-143` 应使用同一份解析后的选中集合。

### [中] 27. 能力和模态筛选已生效，但选中状态可能始终不亮

- **位置**：`P/components/pricing-sidebar.tsx:178-203,255-261,567-585`、`P/hooks/use-filters.ts:528-543`。
- **现状**：能力、调用协议及模态通过 `values={selected}` 传入 `FilterSection`，但没有提供 `multi` 或单值 `value`。`isActive` 在非 multi 分支只比较 `props.value`。
- **影响**：点击后实际查询条件改变，按钮的视觉状态和 `aria-pressed` 却可能始终为 false。用户难以判断已选择哪些能力，键盘和读屏用户同样受影响。
- **最小修复**：分离“选中状态由数组决定”和“回调接收单个切换项”两种职责。不要直接补一个 `multi` 就结束，因为当前 multi 分支会回传完整 CSV，而外层回调期待单项。

`P/__tests__/capability-groups.test.tsx:98-137` 验证了分组位置和标题，尚需验证真实点击后的选中状态。

另一个产品语义问题是，能力和调用协议虽然在界面上分成两组，却共用 `caps` 数组及一次 OR 判定。选择视觉和函数调用时，只有其中一项的模型也能进入结果。重置其中一组还会清掉另一组。见 `P/lib/filters.ts:445-459`、`P/components/pricing-sidebar.tsx:543-584`。

### [中] 28. 分享链接和 URL 状态有两套解析逻辑

- **位置**：`P/lib/search-params.ts:12-55`、`P/hooks/use-filters.ts:109-159,227-254,287-305`、`P/components/model-details.tsx:1600-1611,1815-1838`、`web/src/routes/_authenticated/models/$section.tsx:12-30`。
- **现状**：
  - 路由 schema 可以丢弃对象和数组，地址栏读取函数却对解析值直接 `String(parsed)`。
  - `page` 在 schema 中要求正整数，手工读取只要求有限且不小于 1。
  - 详情分享 URL 只依赖 `modelName` 做 memo，切 tab 并不会使分享值重新生成。
  - 后台的 `filter`、`vFilter`、`dFilter` 仍是 `z.string().catch('')`，数字搜索会静默变空。
- **影响**：详情页从概览切到 API 再复制链接，可能仍分享概览。`?page=1.5` 可以进入列表状态。管理端的纯数字搜索外链无法准确还原。
- **最小修复**：将直接地址栏读取和路由 schema 收敛到同一套归一化逻辑，保留现有标量容错。分享链接依赖最新的 URL search 或点击时生成。后台文本参数复用同等的安全转换。

还应保留 URL hash。`P/hooks/use-filters.ts:299-303` 重建 URL 时只保留 pathname 和 query。

### [中] 29. 表格分页控件提供了无法持久生效的每页行数选择

- **位置**：`P/components/pricing-table.tsx:46-63,82-91,130`、`P/components/model-card-grid.tsx:39-49`、`P/constants.ts:171`、`web/src/components/data-table/core/pagination.tsx:119-142`。
- **现状**：表格使用固定 20 条的受控分页，分页更新只保留 `pageIndex`。共享分页组件仍然提供 10、20、30、40、50、100 条的选择器。卡片对超界页码做上限截断，表格没有同等明确的处理。
- **影响**：用户修改每页行数后，下一次渲染仍可能恢复为 20。超界分享链在两种视图中的表现也可能不同。
- **最小修复**：既然卡片和表格共享 `?page=`，本轮建议固定每页 20 条，隐藏无效的行数选择器。完整保留现有页码契约，统一正整数和超界规则。

`P/hooks/use-filters.ts:324-328,506-525` 还有一个相关问题，添加或移除对比模型也会重置页码。用户在第 3 页选模型时可能被送回第一页。

### [中] 30. 部分 API 示例与实际端点协议不匹配

- **位置**：`P/components/model-details-api.tsx:221-271,274-333,408-418,445-477`、`common/endpoint_defaults.go:22-33`、`relaykit/dto/rerank.go:11-13`、`middleware/auth.go:600-612`。
- **现状**：

| 端点 | 代码实际行为 | 问题 |
|---|---|---|
| Gemini cURL | 包含环境变量的 URL 使用单引号 | Shell 不展开变量 |
| Gemini JavaScript | URL 中保留 `$NEW_API_KEY` 字面量 | 不会读取环境变量 |
| Gemini Python / TS | 构造 SDK 客户端时未传网关地址 | 示例没有指定 apiduo 网关 |
| Jina Rerank | 复用 embedding 示例 | 缺少 `query`、`documents` |
| Responses Compact | 落入通用 chat 模板 | 请求体与端点不一致 |
| 搜索、抓取、自定义工具 | 未识别类型落入 chat 模板 | 请求语义可能完全错误 |
| 自定义 HTTP 方法 | 解析了 method，但没有传入示例生成上下文 | 实际仍按模板方法请求 |

- **影响**：用户点击“接入”，复制被标为可直接使用的示例，却可能认证失败、请求错误端点，或得到参数校验错误。
- **最小修复**：按已支持的端点协议白名单选择模板。Gemini 优先使用网关已有支持的 `x-goog-api-key` 请求头。缺少可靠模板的端点显示路径、方法、请求结构和相应文档入口，不自动回退到 chat。

### [中] 31. 性能页把异常时间桶数称为事故数，卡片的 24 小时口径也不稳定

- **位置**：`P/components/model-details-performance.tsx:85-103,144-180,255-270`、`P/components/model-details-uptime-sparkline.tsx:62-76`、`P/components/model-perf-badge.tsx:61-74`、`pkg/perf_metrics/metrics.go:212-244,285-307,339-342`。
- **现状**：
  - 详情将每一个成功率低于 100% 的时间桶记为一个 incident。
  - 卡片请求 24 小时数据，后端对指定模型会向前查找最多 7 天的非空小时，取最近 24 个样本，并根据首个样本时间调整汇总窗口。
  - 详情微型图的读屏标签硬编码为 `30 day uptime`。
- **影响**：持续 3 个时间桶的同一次故障可能被显示为 3 次事故。低流量模型的卡片和详情即使同时打开，也可能引用不同时间范围。客户可能据此做出错误的生产稳定性判断。
- **最小修复**：区分“最近 24 小时”和“最近 24 个有请求的小时”。成功率异常桶标为异常时段，只有真实事件聚合后才使用事故数。读屏标签与实际窗口一致。

值得肯定的是，当前性能主路径已经在使用真实接口。`model-details-performance.tsx:108-113` 和 `model-card-grid.tsx:70-78` 都不是随机性能生成器。

### [中] 32. 热度统计不等价于 7 天真实成功调用份额

- **位置**：`model/model_usage.go:21-67`、`model/log.go:301-324,365-398`、`P/hooks/use-pricing-data.ts:80-85,175-179`、`P/components/model-card.tsx:381-393`。
- **现状**：聚合没有限定 `LogTypeConsume`，`COUNT(*)` 会包含有模型名的其他日志。结果只取前 500 个模型，之后从这 500 行求和作为分母。前端折叠别名后没有把别名流量合并到主模型。
- **影响**：`calls` 不一定是成功调用次数。模型超过 500 或存在别名时，流量百分比不能准确表达所有模型的真实流量占比。纯按次任务与 token 模型直接放在一起排序也不具备相同含义。
- **最小修复**：将消费日志类型、统计窗口、模型集合、别名归并和分母定义为统一契约。客户文案明确写“近 7 天 Token 用量占比”。按次任务可单独提供请求量，避免跨计量单位混排。

还有一个可用性风险，`controller/model_usage.go:20-25` 支持 1–90 天任意窗口，`model/model_usage.go:24-45` 却只有一个按窗口覆盖的缓存槽，且持锁执行聚合查询。不同窗口请求会互相挤掉缓存。建议采用受限窗口集合或有界分窗口缓存，查询结果合并并发请求。

### [中] 33. 管理端定价查询可能被 HTTP 去重机制错误合并

- **位置**：`web/src/features/model-pricing/api.ts:111-129`、`web/src/lib/http-client.ts:40-55`、`M/components/models-table.tsx:157-166`、`web/src/features/model-pricing/model-pricing-panel.tsx:47,64-70`。
- **现状**：定价查询通过 `URLSearchParams` 传递多个 model 参数。公共 GET 去重键使用 `JSON.stringify(config.params)`，标准 `URLSearchParams` 直接序列化为 `{}`，不同模型查询可能得到同一个请求去重键。
- **影响**：表格价格请求未结束时打开单个模型的定价编辑器，两个请求可能错误复用同一个 Promise。抽屉无法找到正确的模型配置，或某个查询缓存被填入另一批模型的结果。
- **最小修复**：公共去重方法针对 `URLSearchParams` 使用保留重复键的稳定序列化结果。短期可在定价接口使用现成的 `disableDuplicate` 开关规避错误合并。

### [中] 34. 自动化批量写入缺少稳定的部分失败与重试边界

- **位置**：`controller/model_meta_patch.go:74-128`、`model/plaza_scene.go:364-387`、`controller/model_scene.go:260-279`、`M/lib/model-actions.ts:89-183`。
- **现状**：
  - 模型批量 PATCH 逐条提交，返回 `updated`、`failed`。
  - 场景批量 PATCH 先在内存合并，再整体保存。整体保存失败时返回无具体 id 的错误。
  - 面板批量启停仍然使用多个请求和 `Promise.all`。
- **影响**：场景批量保存失败时，Agent 无法单靠 `failed` 得到完整重试集合。面板某个请求出现网络异常时，其他请求可能已经成功，却无法稳定汇总结果。模型批量启停还会触发多次完整价格刷新。
- **最小修复**：保留现有返回结构，增加明确的批次提交状态、失败范围、可重试标志。批量模型操作拒绝或归并重复 id。面板优先使用现有 `/api/models/batch`，按失败项保留选择。

### [中] 35. 上游同步的 URL 来源受到限制，但重定向与缓存处理需要加固

- **位置**：`controller/model_sync.go:30-53,86-112,127-194,255-279`。
- **现状**：调用者只能提供白名单内的语言，基础地址由 `SYNC_UPSTREAM_BASE` 决定，存在超时、读取体积上限以及 ETag 缓存。HTTP Client 没有自定义重定向校验；响应体也在成功解码前写入缓存。
- **影响**：没有发现允许普通调用者直接指定任意目标 URL 的入口。剩余风险取决于配置源、DNS 和上游重定向的可信度。如果上游返回异常内容并带 ETag，异常内容也可能进入后续缓存复用。
- **最小修复**：按部署允许的目标校验重定向及实际连接目的地，限制跨来源跳转，验证响应成功后再原子替换缓存。保留可配置私有镜像的正常需求。

相关边界参考 [OWASP SSRF Prevention Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)。

---

### 低严重级别

### [低] 36. 模型管理 schema 与实际校验存在漂移

- **位置**：`controller/model_meta_patch.go:135-167`、`model/model_patch.go:15-33,81-96,147-169`、`model/model_metadata_sync.go:99-155`、`model/model_meta.go:290-322`。
- **现状**：`tags`、`endpoints` 在实际 PATCH 字段表中为 CSV，schema 默认描述成 string。`endpoints` 最终却必须是合法的端点 JSON。`sync_official` 在 schema 声明为 0/1，实际统一元数据校验没有检查该字段。部分字段仅有数据库长度限制，缺少一致的应用层校验。
- **影响**：Agent 按 schema 构造请求仍可能失败。`endpoints` 经 `patchCSV` 对逗号拆分和重组，也可能改变 JSON 字符串内容。
- **最小修复**：端点使用独立的 JSON 类型处理，明确是否接受对象、数组和编码后的 JSON 字符串。schema 发布实际枚举、长度、最小最大值及清空方式，能力枚举复用 `model.AllowedModelCapabilities()` 等已有函数。

### [低] 37. 别名允许指向尚未创建的主模型，文档与代码不一致

- **位置**：`model/model_meta.go:328-355`、`model/model_meta_guards_test.go:129-135`、`docs/apiduo/agent-model-plaza-api.md:136`。
- **现状**：主模型不存在时，后端明确允许先创建别名，测试也刻意覆盖了这一行为。文档写的是必须存在。
- **影响**：Agent 可能将拼错的主模型名称当作成功建立的别名，广场却继续展示独立卡片。
- **最小修复**：保留既有先建别名的能力，返回未解析别名警告。需要严格管理时提供可选的严格校验。优先修正文档契约。

### [低] 38. 内置场景仅修改图标或条件后，可能失去本地化

- **位置**：`model/plaza_scene.go:142-151`、`S/scene-config.ts:171-186,240-246`、`P/lib/plaza.ts:303-318`、`P/components/plaza-hero.tsx:194-198`。
- **现状**：保存内置覆盖时，未改名也会写入英文默认 label。广场只要发现非空覆盖 label，就标记 `translated:true`，随后跳过翻译。
- **影响**：运营只改了场景图标，部分中文页面的场景名称却可能变回英文。后台自身已经把等于英文默认串的覆盖视为未改名。
- **最小修复**：广场也采用相同判断。只有覆盖文案与内置英文源串不同时，才按运营自定义文本原样显示。

### [低] 39. 搜索索引与端点筛选仍有细小缺口

- **位置**：`P/components/search-bar.tsx:69-76`、`P/lib/filters.ts:379-416`、`P/constants.ts:72-82,110-124`、`P/components/pricing-sidebar.tsx:483-495`。
- **现状**：模型名、厂商、描述、别名、端点枚举、上下文、许可等已经进入搜索。能力只加入翻译后的标签或原值之一，端点只加入类型，没有加入请求路径和展示标签。侧栏又使用固定端点列表。
- **影响**：中文环境输入 `function_calling` 可能无法像输入本地化标签一样命中。输入 `/v1/responses` 也不保证命中。后端已有的 compact、搜索、抓取等端点可能无法在侧栏直接选择。
- **最小修复**：同时索引能力原值和本地化标签。端点分面以实际可见模型的 supported types 为集合，已有名称表作为翻译映射，新端点保留可读回退。

### [低] 40. 场景草稿在保存期间仍可能丢失后续编辑

- **位置**：`S/plaza-settings-section.tsx:144-149,174-197,327-335`、`S/use-plaza-scenes-draft.ts:38-50,186-189`、`S/plaza-scenes-editor.tsx:123-130,247-263`。
- **现状**：草稿有 dirty 快照及未保存提示，已做外部更新时的部分保护。但保存期间仍可继续编辑，成功后 `commitSaved` 会把发送时的旧行整体写回。横幅的 props 更新也会直接覆盖当前输入。
- **影响**：慢网络下，用户点击保存后继续输入，后续改动可能被成功回调覆盖。场景页也缺少与模型抽屉同等级的离开确认。
- **最小修复**：提交时冻结编辑，或者仅更新 baseline 并保留提交后的新草稿。增加离开确认和保存冲突提示。重复的“上移”“显示名称”等读屏标签应附带具体场景名称。

### [低] 41. 前端公开定价类型与实际响应结构不一致

- **位置**：`P/types.ts:40-65,225-237`、`controller/pricing.go:75-85`、`service/group.go:14-38`、`common/endpoint_defaults.go:16-21`、`P/index.tsx:430-439`。
- **现状**：前端把 `usable_group` 声明为包含 `desc`、`ratio` 的对象映射，实际返回 `map[string]string`。`supported_endpoint` 声明为字符串映射，实际为包含 `path`、`method` 的对象。`PricingModel.id` 必填，后端 `Pricing` 也没有提供相应 id。
- **影响**：当前不少组件只使用键名或通过强制类型转换暂时工作，后续开发容易直接读取不存在的属性。
- **最小修复**：修正前端 DTO 类型，去除重复强制转换。保留现有 API 返回结构。在接口解析层增加真实形状 fixture。

---

## 二、产品与体验（对标成熟产品 / 用户偏好）

### 值得做

我建议将客户的决策过程明确为四步。

**找得到 → 判断是否适用 → 看懂实际成本 → 调通首次请求。**

目前第一步完成度最高，最后两步仍有明显改善空间。

### 1. 建立贯穿卡片、表格、详情和对比的“我的实际价格”

**优先级 P0**

现在的客户需要自己理解基础价、分组倍率、个人折扣、充值折算、表达式条件和任务规格之间的关系。

`P/components/plaza-group-bar.tsx:28-33,67-70` 在全部分组下固定显示倍率 1，但 `P/lib/model-helpers.ts:71-88` 实际选择最低有效倍率。客户无法直接知道最低价来自哪个组。

建议在现有价格区直接回答以下问题。

| 客户关心的问题 | 建议展示 |
|---|---|
| 我现在看到的是哪个组的价格 | 指定组名，或最低可用价对应组名 |
| 我是否享有专属价 | 当前有效倍率、折扣或涨价提示 |
| 多少输入会进入下一档 | 明确阈值、下一档单价 |
| 缓存命中是否便宜 | 区分读取、写入、长效写入 |
| 视频、图片怎么计费 | 实际单位、固定附加费、规格条件 |
| 这笔费用能否直接比较 | 同单位、同条件时才提供排序 |

- **目标用户**：所有付费客户，尤其是企业 API 接入方。
- **价值**：降低报价误解、费用争议及售前解释成本。
- **成本**：中。优先复用已有价格解析、倍率和货币格式化逻辑。
- **定位冲突**：无。只展示客户可获得的价格。
- **对标**：[OpenRouter 模型定价结构](https://openrouter.ai/docs/guides/overview/models) 已将单价、条件覆盖和时段定价作为结构化信息提供。
- **落点**：`P/lib/dynamic-price.ts:299-399`、`P/lib/model-helpers.ts:42-89`、`P/components/model-price-cell.tsx`、`P/components/model-details.tsx:1106-1578`。

不建议为此在前端增加另一套金额估算引擎。

### 2. 把 API tab 变成首次接入的完整路径

**优先级 P0**

现状已有卡片“接入”按钮和多语言示例，但 `P/components/model-details-api.tsx:744-769` 对创建 Key 的指引仍然是纯文字。不同语言示例的认证方式也不一致。

建议按以下顺序组织页面。

1. 当前模型 ID、可用分组、协议。
2. 可复制的 Base URL 及完整请求地址。
3. 未登录显示登录并返回当前模型，已登录提供“创建 API Key”和“打开已有 Key”入口。
4. 默认展示该协议最小可用的 cURL。
5. 可选 Python、TypeScript、JavaScript。
6. 提供预期响应结构，以及常见 401、403、429 和未配置价格错误的诊断入口。

所有示例使用环境变量或占位符，不在分享 URL、剪贴板模板或日志中自动填入真实密钥。

- **目标用户**：首次接入的开发者、第三方客户端配置用户。
- **价值**：提高首次成功调用率，减少“有 Key 但用不了”的工单。
- **成本**：中。先覆盖已有明确契约的协议。
- **定位冲突**：无。
- **对标**：[Vercel AI Gateway 接入流程](https://vercel.com/ai-gateway) 将认证、脚本和首次运行连续组织；[Amazon Bedrock Playground](https://docs.aws.amazon.com/bedrock/latest/userguide/playgrounds.html) 提供控制台内的模型试用入口。
- **落点**：`P/index.tsx:125-138`、`P/components/model-details-api.tsx`、`web/src/routes/_authenticated/keys/index.tsx:18`、`web/src/routes/_authenticated/playground/index.tsx:11`。

这里已有 Key 和 Playground 页面，优先完成上下文传递。

### 3. 去掉随机限流数字，保留真实、可解释的能力信息

**优先级 P1**

这一点我不同意 11 月审计中的部分暂缓判断。

`docs/apiduo/model-plaza-audit-2026-11-25.md:75-87` 建议限流暂时保持示例标注。现在进一步阅读代码后，问题比“数据还不够完整”更具体。

| 信息 | 当前来源 | 可信度 |
|---|---|---|
| 24 小时性能 | `/api/perf-metrics*` | 真实，需修正时间口径 |
| 热度 | 日志聚合 | 真实，统计范围需修正 |
| 已登记能力 | 元数据表 | 运营维护 |
| 支持参数 | 模型名称匹配后选择固定模板 | 示例 |
| RPM / TPM / RPD | 模型名与分组名生成的确定性随机数 | 示例 |
| 应用排名 | mock 生成器 | 当前主详情页未挂载 |

代码依据为 `P/lib/mock-stats.ts:756-780,791-815`、`P/components/model-details-api.tsx:546-565,672-688`、`P/components/model-details.tsx:1688-1741`。

尤其是参数说明声称按已登记能力推导，`apiCategoryOf` 实际主要依赖模型名称映射。

建议：

- 删除带有具体随机数字的分组限流表。
- 已登录用户仅在能够准确取得有效限额时展示真实值。
- 无法确认时展示“由所属分组和令牌策略决定”，附对应查看入口。
- 参数表区分已登记能力、协议标准示例、未经验证参数。

成本收益很清楚，删除误导性数字成本低，立即改善信任。完整限流计算服务可以继续暂缓。

- **目标用户**：生产系统调用方、平台采购人员。
- **价值**：减少错误容量规划，避免客户将示例当成配额承诺。
- **成本**：低。后续精确限额查询属于中高成本。
- **定位冲突**：无。
- **对标**：[OpenRouter 的 supported_parameters](https://openrouter.ai/docs/guides/overview/models) 将支持的 API 参数作为明确的模型属性。
- **落点**：`P/components/model-details-api.tsx`、`P/lib/mock-stats.ts`。

### 4. 把“相似模型”升级成“当前场景可替换模型”

**优先级 P1**

`P/components/similar-models.tsx:18-39,55-67` 现有得分以同厂商加 4 分、能力交集加分、同类型加 1 分为主。

这可能导致同厂商但不兼容的模型排在可直接替换者之前。例如，用户在寻找图片输入能力时，同厂商的纯文本模型仍可能获得较高分数。

建议先做资格过滤，再进行现有排序。

- 商品类型一致。
- 当前使用的端点协议可兼容。
- 必须能力和输入输出模态满足条件。
- 指定分组可调用。
- 上下文满足当前筛选要求。
- 在合格集合中比较价格和可靠性。

同时给出推荐理由，例如“同协议、支持图片输入、上下文更长”。

- **目标用户**：正在迁移模型、降低成本或配置备用模型的开发者。
- **价值**：减少逐个打开详情及重复核对参数。
- **成本**：低至中。现有目录信息已经能完成大部分工作。
- **定位冲突**：无，推荐的是本站模型。
- **对标**：[OpenRouter 模型筛选](https://openrouter.ai/docs/guides/overview/models) 的能力和模态约束。
- **落点**：`P/components/similar-models.tsx`、`P/lib/catalog.ts`、`P/lib/filters.ts`。

### 5. 重新定义对比表的价格可比性

**优先级 P1**

现有四模型上限、差异视图和 Markdown 导出值得保留。`P/components/compare-dialog.tsx:60-82` 从实际渲染表格复制内容的做法也合理。

建议增加以下比较维度。

| 维度 | 处理方式 |
|---|---|
| 输入、输出、缓存读取 | 同单位时逐项展示并允许评优 |
| 固定按次、按张、按秒 | 分开成行 |
| 条件定价 | 展示第一档、阈值及其他档位入口 |
| 任务计费 | 仅相同规格可比较 |
| 兼容性 | 端点、输入输出模态、函数调用、结构化输出 |
| 性能 | 同时间窗口和足够样本时比较 |
| 当前分组 | 明确当前比较使用的价格口径 |

选择第五个模型时应有明确提示。当前 `use-filters.ts:506-518` 通过 `slice(0,4)` 截断，用户可能看不到操作反馈。

- **目标用户**：正在进行技术选型和费用评估的客户。
- **价值**：减少表格搬运和不同计费单位之间的误判。
- **成本**：中。
- **定位冲突**：无。继续拒绝同模型的上游渠道报价对比。
- **对标**：[OpenRouter 的模型单价及条件价格](https://openrouter.ai/docs/guides/overview/models)。
- **落点**：`P/components/compare-dialog.tsx`、`compare-tray.tsx`、`model-price-cell.tsx`。

### 6. 调整模型发现流程，优先保证筛选可解释

**优先级 P1**

当前默认按名称排序，见 `P/hooks/use-filters.ts:309`。在目录包含很多版本化模型、工具、媒体模型时，字母顺序并不总能帮助客户完成决策。

我建议保留名称排序的稳定默认，同时增加两个低成本改进。

- 搜索时优先精确模型名、别名、名称前缀，再展示描述和标签命中。
- 将已选分面显示为可逐个删除的条件，并明确能力与调用协议的组合语义。

`P/lib/filters.ts:35-53` 当前只是包含匹配，之后仍依赖统一排序，所以输入完整模型名也没有保证优先出现。

场景上的“写代码”目前由文本输出、函数调用和 JSON 能力共同推导，见 `P/lib/plaza.ts:80-87`。这些能力是编程适用性的代理信号，可以通过提示说明判据，避免被理解为已经完成编程能力评测。

- **目标用户**：已有目标模型名的开发者，以及第一次选型的客户。
- **价值**：减少搜索后再人工辨认模型的成本。
- **成本**：低。
- **定位冲突**：无。
- **对标**：[Hugging Face 模型元数据与发现](https://huggingface.co/docs/hub/model-cards)、[OpenRouter 能力筛选](https://openrouter.ai/docs/guides/overview/models)。
- **落点**：`P/lib/filters.ts`、`P/components/search-bar.tsx`、`pricing-sidebar.tsx`、`plaza-hero.tsx`。

### 7. 为运营提供发布前的真实客户视角预览

**优先级 P1**

现在场景编辑器预览主要展示场景片的文字、图标和顺序。`S/plaza-scenes-editor.tsx:73-84` 没有使用真实命中模型集合。

建议在现有页面增加只读预览：

- 当前草稿预计命中多少个可见模型。
- 新增、移除的模型名称。
- 0 命中、与其他场景完全重合、条件值异常提示。
- 可切换匿名客户和指定分组。
- 显示隐藏记录、别名归并、未定价等排除原因。
- 已发布的自定义场景 id 默认锁定，修改时明确提示分享链影响。

预览通过专用场景管理服务进行，不开放任意表达式执行，也不让调用方写入原始 option。

- **目标用户**：运营、客服、自动化 Agent。
- **价值**：降低场景误配置和意外上下架。
- **成本**：中。主要工作是建立与客户侧一致的统计集合。
- **定位冲突**：无。
- **对标**：[LiteLLM Audit Logs](https://docs.litellm.ai/docs/proxy/audit_logs) 的操作可追溯性，以及本仓库已有的同步预览机制。
- **落点**：`controller/model_scene.go`、`model/plaza_scene.go`、`S/plaza-settings-section.tsx`、`S/plaza-scenes-editor.tsx`。

继续放在现有“扩展 → 模型广场”页面。`S/section-registry.tsx:129-144`、`web/src/features/apiduo-marks/marks.ts:105-113,134-135` 已有登记，无需增加新的顶层菜单。

---

### 观察

| 方向 | 目标用户与预期价值 | 成本 | 定位 | 判断及市面参照 |
|---|---|---|---|---|
| 服务端筛选和分页 | 大型目录客户，降低首屏传输及计算 | 高 | 不冲突 | 继续暂缓。先测目录响应体积、表达式解析和移动端交互耗时。`P/hooks/use-pricing-data.ts:75-183` 当前需要全量完成合并，对比和分面也依赖全集。参考 [OpenRouter 模型 API](https://openrouter.ai/docs/guides/overview/models)。 |
| 收藏和最近使用 | 长期开发者，快速回到常用模型 | 低至中 | 不冲突 | 继续观察。先用现有可分享筛选和对比链接满足重复选型，不急于增加账户状态。`P/components/pricing-toolbar.tsx:183-194`、`compare-dialog.tsx:84-89`。 |
| 折扣筛选 | 已有专属折扣的客户，快速找到优惠模型 | 低 | 不冲突 | **重新评估**。11 月审计认为没有独立折扣体系，这个前提现已变化。`controller/pricing.go:58-85` 和 `P/lib/model-helpers.ts:177` 已有个人折扣数据。可在存在有效折扣时才显示。 |
| 使用量成本试算 | 高频调用方，按实际工作负载评估费用 | 中至高 | 不冲突 | 有价值，前提是复用真实表达式规则、任务用量和倍率。`P/lib/tier-expr.ts:269-345`、`P/lib/task-expr.ts:211-262` 已有基础能力。参考 [OpenRouter 条件定价](https://openrouter.ai/docs/guides/overview/models)。 |
| 性能参与排序 | 对延迟敏感的生产客户 | 中 | 不冲突 | 先解决窗口和样本不足，再引入 TTFT、成功率排序。`pkg/perf_metrics/metrics.go:212-342` 当前窗口并不完全统一。 |
| 元数据批量导入导出 | 运营和 Agent，跨环境批量维护 | 中 | 不冲突 | 先做只读导出和有差异预览的导入。现有管理列表和 PATCH 已能解决基本操作。参考 [Hugging Face 结构化模型元数据](https://huggingface.co/docs/hub/model-cards)。 |

关于分页，我不会仅凭旧审计中“几十到几百个模型”的描述判断当前线上规模。本次没有读取生产数据，也没有进行性能测量。

### 明确不应照搬

#### 1. 不做同一模型的上游供应商竞价

- **目标用户**：少数希望自行选择供应商的开发者。
- **潜在价值**：获得更多上游选择。
- **成本**：高。
- **定位冲突**：直接冲突。
- **对标**：[OpenRouter Provider Routing](https://openrouter.ai/docs/guides/routing/provider-selection)。

反过来，**当前代码已经需要检查这一边界**。

`model/pricing.go:19-26,449-489` 在特定任务模型上公开 `plugin_key`、`plugin_name`、图标和每个变体的表达式。`P/components/model-details.tsx:1120-1185` 会按插件名称生成价格 tab，卡片还会显示 provider 数量。

插件名称不必然等同于具体渠道或采购关系，但如果插件名称直接对应实际服务商，这已经提供了对外识别供应来源的线索。

建议公开端只展示客户确实能选择的协议、规格和有效价格。内部插件身份、不可由客户选择的计费变体及渠道信息留在管理面。若不同执行路径真实收费不同，必须先明确客户可预测的计价规则，再决定如何展示区间。

#### 2. 不做缺乏业务依据的综合排名

- **目标用户**：首次使用者。
- **潜在价值**：减少选择成本。
- **成本**：中至高。
- **定位冲突**：若将不透明排序包装成客观能力排名，会损害信任。
- **对标**：Hugging Face 的社区发现机制、OpenRouter 的流量和性能排序。

`P/lib/filters.ts:290-328` 已有名称、上下文、热度、最新等可解释排序。先让这些维度可靠，再评估是否需要综合排序。

#### 3. 不扩充为权重下载式模型卡

- **目标用户**：研究人员和自部署用户。
- **潜在价值**：了解模型训练和架构来源。
- **成本**：持续维护成本高。
- **定位冲突**：与 API 网关的核心购买路径关联较弱。
- **对标**：[Hugging Face Model Cards](https://huggingface.co/docs/hub/model-cards)。

`P/components/model-details.tsx:601-608` 已保留参数量的条件渲染，`model/model_catalog.go:22-48` 没有对应公开字段。没有必要为填满页面增加未经核实的数据。

`license` 未知时不显示徽章、旧数据默认 `kind=model` 的现有策略值得保留，见 `P/components/model-card.tsx:315-316,360-379`。

#### 4. 不急于恢复公开价格历史和价格变动 ticker

- **目标用户**：预算敏感客户、运营。
- **潜在价值**：理解价格走势和费用变化。
- **成本**：高，涉及完整的历史快照与个性化价格口径。
- **定位冲突**：公开展示未必冲突，但不完整的历史会误导客户。
- **对标**：成熟网关的价格变化和审计功能，可参考 [LiteLLM 的管理审计](https://docs.litellm.ai/docs/proxy/audit_logs)。

`docs/apiduo/model-plaza-audit-2026-11-25.md:6-10` 已经记录了 12 月 11 日下线原因。当前 `P/index.tsx:195-217`、`P/components/plaza-ticker.tsx:42-58` 只展示上新。

建议优先完善后台定价操作审计，等待有可靠历史来源后再评估客户侧功能。

---

## 三、管理 API / 运营效率专题

### 3.1 权限映射核对结果

我对路由注册和静态 PAT 授权表做了集合比较，也检查了独立注册的 backfill。

**结果为 21 条管理路由全部存在映射，未发现缺失规则。**

| 路由 | 当前权限 | 评审 |
|---|---|---|
| `GET /api/models` | `accessTokenAnyRule` + 导航访问策略 | 可保留，需收敛返回数据范围 |
| `GET /api/pricing` | `accessTokenAnyRule` + 导航访问策略 | 可保留，注意个性化缓存 |
| `GET /api/models-usage` | `model:read` + 导航访问策略 | 与匿名可访问语义存在差异 |
| `GET /api/models/`、`search`、`:id` | Admin + `model:read` | 映射完整 |
| `GET /api/models/schema`、`missing` | Admin + `model:read` | 映射完整 |
| `GET /api/models/sync_upstream/preview` | Admin + `model:read` | 映射完整 |
| `POST /api/models/`、`PUT /`、`PATCH /:id` | Admin + `model:write` | 映射完整 |
| `POST /api/models/batch`、`backfill`、`sync_upstream` | Admin + `model:write` | 映射完整 |
| 单删、批删 | Admin + `model:write` | **副作用权限不足** |
| `GET /api/models/scenes`、`scenes/schema` | Admin + `model:read` | 映射完整 |
| 场景创建、修改、删除、排序、批改 | Admin + `model:write` | 映射完整 |
| `/api/option/model_pricing*` | Root + `option:read/write` | 主路径权限边界合理 |

核实位置：

- `router/api-router.go:42-59,254-270,463-489`
- `router/apiduo_routes.go:46,257-261`
- `middleware/access_token_routes.go:46-50,158-162,352-380`
- `middleware/auth.go:55-102,105-150,321-347`

有三个容易误判的细节。

1. `AdminAuth` 同时检查用户角色和 PAT 授权。普通账户拿到一个同名 scope 也不能绕过管理员角色。
2. `enforceAccessTokenRoute` 对未声明的受限 PAT 路由默认拒绝，并不存在普遍的未声明即放行。
3. `TryUserAuth` 对 scope 不满足的 PAT 会退回匿名身份。公开广场开启且无登录要求时，`/api/models-usage` 的 `model:read` 无法阻止匿名读取。若统计信息确实需要保护，必须改变服务端真实访问策略。

### 3.2 模型 API 已经具备哪些原子能力

| 能力 | 当前实现 | 评价 |
|---|---|---|
| 单模型局部修改 | `PATCH /api/models/:id` | 已有，修复事务外读取 |
| 相同补丁批量修改 | `POST /api/models/batch`，上限 200 | 已有，逐条提交 |
| 按 id 批量删除 | `POST /api/models/delete`，上限 1000 | 已有，无需重复建设 |
| 仅修改上下架状态 | `PUT /api/models/?status_only=true` | 已有，注意未传状态的语义 |
| 单模型改名 | 全量 PUT | 会迁移别名引用，不会迁移渠道与定价 |
| 同步预览及提交 | `sync_upstream/preview` + `sync_upstream` | 版本保护较好 |
| 定价预览、转换、更新 | `/api/option/model_pricing*` | 已有版本保护 |
| 场景读、创建、修改、排序、删除、批改 | `/api/models/scenes*` | 基础完整，持久化与合并需修复 |

依据为 `controller/model_meta.go:139-250`、`controller/model_meta_patch.go:61-128`、`model/model_meta.go:451-459,474-490`、`controller/model_scene.go:43-52`、`controller/model_pricing_config.go:9-90`。

已有删除保护也值得保留：

- 删除渠道模型只允许精确匹配规则，防止删除整族模型。
- 删除主模型时，同事务解除别名对它的引用。
- 重命名主模型时，同事务迁移别名引用。
- `vendor_id=0` 允许未关联厂商，负数拒绝，正数校验已保存厂商是否存在。

核实于 `model/model_meta.go:431-455,500-504,540-550`、`model/vendor_management.go:35-49`。

### 3.3 建议补充的 Agent 能力

以下均为新增建议，不是当前已存在的字段或接口。

| 优先级 | 建议 | 目标用户与价值 | 成本 | 兼容性及参考 |
|---|---|---|---|---|
| P0 | 元数据和场景版本检查 | Agent、多管理员，避免旧快照覆盖 | 中 | 保留原有 URL，参考现有 `model/model_pricing_config.go:651-680` |
| P0 | 专用场景草稿提交及预览 | Agent、运营，统一面板与 API 行为 | 中 | 放在 `/api/models/scenes*`，与现有定位一致 |
| P1 | 按 id 提交不同字段的批量修改 | 运营批量补齐上下文、日期、描述 | 中 | 保留现有同补丁 batch，新增可选能力 |
| P1 | 批量操作 dry-run | 提交前确认变更和影响模型 | 中 | 参考 `controller/model_sync.go:317-410` |
| P1 | 按精确模型名解析管理记录 | Agent 减少分页和模糊搜索误选 | 低 | 区分完全同名、命中规则和别名 |
| P1 | 扩充 schema 的操作说明 | Agent 自动选择正确接口 | 低 | 参考 [OpenRouter 结构化模型 API](https://openrouter.ai/docs/guides/overview/models) |
| P2 | 带版本的元数据导出与差异导入 | 多机运营、迁移和恢复 | 中 | 参考 [LiteLLM 管理审计](https://docs.litellm.ai/docs/proxy/audit_logs)，排除渠道凭据与内部成本 |

建议 schema 继续公开以下信息。

- 字段类型、枚举、最大长度、空值和清空规则。
- PATCH 与整体 PUT 的区别。
- `name_rule` 四个数值的实际含义。
- `alias_of` 未解析时的行为。
- 各类操作的权限及副作用。
- 批量修改和批量删除不同的提交语义。
- `matched` 的统计范围。
- 可供客户端识别的稳定错误码和重试提示。

目前 `controller/model_meta_patch.go:135-194` 已有完整的 schema 发布入口，扩充这一处的成本明显低于另建 Agent 协议。

### 3.4 管理面板的批量能力没有充分利用已有 API

`M/components/data-table-bulk-actions.tsx:36-75,109-159,179-189,230-255` 已经支持批量厂商关联、显示、隐藏、复制名称和删除。

真正高频的广场运营操作仍主要依靠脚本：

- 批量设置 `kind`、`license`。
- 批量设置或调整标签。
- 批量添加能力、输入输出模态。
- 批量设置是否允许上游同步。
- 从某个场景反查并修正模型元数据。

其中最需要注意的是 **CSV 字段的替换语义**。

`model/model_patch.go:81-97` 会整体替换对应字段。若直接把现有 PATCH 接到“批量添加能力”按钮，可能覆盖此前能力。

推荐提供三种明确操作。

| 操作 | 语义 |
|---|---|
| 添加 | 只增加缺失项 |
| 移除 | 只删除指定项 |
| 替换 | 显式覆盖完整集合，提交前确认差异 |

模型管理仍放在现有元数据页面。场景运营预览放在已有扩展设置，二者通过带筛选条件的链接连接，避免复制一套模型管理 UI。

### 3.5 上游同步预览已经有较好的基础

这部分不建议重做。

- `controller/model_sync.go:309-314` 计算上游内容版本。
- `controller/model_sync.go:373,413-448` 校验来源版本，并以冲突状态拒绝变化。
- `model/model_metadata_sync.go:158-208` 校验选择、字段、同步开关及记录版本。
- `M/components/dialogs/sync-wizard-dialog.tsx:80-121,197-209` 已经传递来源和单记录版本。
- `model/model_metadata_sync.go:44` 的同步字段没有包含人工维护的上下文、模态、能力、许可和发布日期。

下一步最有价值的是在提交前补充业务影响预览。

例如：

> 本次涉及 18 条元数据，预计 2 个模型下架，3 个模型的端点说明发生变化，1 个场景将变成 0 命中。

此处数字仅示意界面表达，当前代码没有提供这组预测结果。

同步对 `name_rule`、`status` 和 `endpoints` 的修改应得到更显著的提示，因为它们会改变公开目录的呈现范围或接入说明。

### 3.6 有管理审计，但还不能完整回答“谁把这个模型改成了什么”

当前并非没有审计。

`middleware/auth.go:92-102` 会对管理员及 Root 写操作挂接兜底审计。`middleware/audit.go:109-179` 记录操作者、访问方式、方法、路由、路径参数、响应状态及成功标志。

以下操作已有更加具体的业务记录。

| 操作 | 证据 |
|---|---|
| 删除模型 | `controller/model_meta.go:226` |
| 批量删除 | `controller/model_meta.go:249` |
| 上游元数据同步 | `controller/model_sync.go:450` |
| 定价更新 | `controller/model_pricing_config.go:88` |

普通 PATCH、批量 PATCH 和场景变更主要依靠通用审计。通用审计无法完整提供字段差异，批量部分失败也可能只留下顶层成功状态。

建议在现有审计体系中增加业务事件。

- 操作者和认证方式。
- 受影响的模型 id、模型名或场景 id。
- 修改字段集合。
- 修改前后版本。
- 成功数、失败数和失败原因类别。
- 上下架、渠道移除、价格清理等重要副作用。

避免记录完整请求体、令牌、真实密钥和可能包含敏感内容的原始表达式。

实际产品可参考 [LiteLLM Audit Logs](https://docs.litellm.ai/docs/proxy/audit_logs) 对模型创建、修改、删除及操作者的追踪方式。

### 3.7 错误响应与草稿体验

`common/gin.go:279-296,318-330` 的普通错误帮助函数使用 HTTP 200 和 `success:false`。同步与定价接口已经对部分非法请求返回 400，对版本冲突返回 409。

对于 Agent，建议在保留兼容响应形状的基础上逐步统一：

| 错误 | 建议语义 |
|---|---|
| 字段错误 | 明确字段、允许值、错误码 |
| 枚举或数字范围错误 | 返回可接受范围 |
| 目标不存在 | 明确模型或场景 id |
| 版本冲突 | 409，提示重新读取 |
| 批量部分失败 | 顶层说明部分成功，列出完整失败集合 |
| 已提交但回读失败 | 明确提交已完成，避免盲目重试 |

最后一种值得特别指出，`controller/model_meta_patch.go:49-57` 在成功写入后仍调用 `enrichModels`，如果补充查询失败，调用方得到的可能是普通失败。场景创建和修改也有类似的写后回读过程。

管理抽屉本身在 `M/components/drawers/model-mutate-drawer.tsx:219-227,278-285,671-681` 已有关闭确认、读取错误和重试状态。`M/components/models-table.tsx:209-233` 也区分了错误、空列表和无搜索结果。建议场景页向这些已有交互对齐。

---

## 四、如果只做三件事

我的排序全部优先处理已经发现的正确性问题。现在继续堆发现功能的收益低于修复这些问题。

| 排名 | 工作项 | 核心原因 | 成本 |
|---|---|---|---|
| **1** | **收紧模型删除权限，修复删除定价残留** | 直接影响生产渠道可用性、最小权限与计费配置 | 中 |
| **2** | **统一客户有效报价与身份缓存** | 直接影响客户付款判断、商业信誉及费用争议 | 中至高 |
| **3** | **修复元数据和场景写入一致性** | 防止运营面板、Agent、多实例之间静默丢失数据 | 中至高 |

### 第一件事的验收标准

- 只有 `model:write` 的 PAT 不能移除渠道模型。
- 被禁止渠道写入的管理员不能通过模型删除间接修改渠道。
- Root 的受限 PAT 缺少对应定价写权限时不得删除价格。
- 删除定价同时清理普通价格及对应插件覆盖价，其他模型和插件不受影响。
- 任一数据库写入失败，整组重要副作用回滚。

对应问题 1、10。

### 第二件事的验收标准

同一个模型、同一客户、同一分组、同一计费条件下：

- 直接刷新与登录后跳转展示相同报价。
- 卡片、表格、对比、详情分组表的有效价格一致。
- 零倍率保持为零。
- 个人折扣和个人倍率高于组价的情况正确展示。
- 未配置价格不会伪装成正常报价。
- 价格档和排序使用同一有效价格。
- 时段表达式、缓存、按张、按秒、任务 token 和固定附加费分别有回归覆盖。

对应问题 7、8、9、23–26。价格快照的并发发布问题也应在这轮处理。

### 第三件事的验收标准

- 面板只改描述，别名、其他选型字段保持不变。
- 两个操作者 PATCH 不同字段，修改均保留。
- 两个实例修改不同场景，最终结果包含两次修改。
- 所有场景写入经过专用管理接口。
- 模拟数据库持久化失败，接口不能返回成功。
- 回填不改变原有隐藏规则。
- 场景命中数与指定客户范围的可见模型集合一致。
- 管理修改成功后，同一浏览器返回广场立即看到新值。

对应问题 2–5、14–16、19–22。

紧随其后的产品改进应是**修正接入示例并完成创建 Key 的闭环**。这项工作不需要等待广场整体改版。

---

## 五、核实记录

### 5.1 实际阅读的设计文档与约束

| 文件 | 核实内容 |
|---|---|
| `.agents/rules/billing.md` | 计费规则、表达式、计费安全约束 |
| `pkg/billingexpr/expr.md` | token 归一化、固定价、任务表达式、条件倍率、结算口径 |
| `docs/apiduo/model-plaza-audit-2026-11-25.md` | 既有功能、待观察项、价格历史下线说明 |
| `docs/apiduo/plaza-scenes.md` | 场景格式、条件、运营流程、旧配置兼容 |
| `docs/apiduo/agent-model-plaza-api.md` | Agent API、schema、批量与别名契约 |
| `docs/apiduo/discount-plaza-e2e-2026-11-30.md` | 已有折扣端到端验证范围 |

其中既有文档有三处需要按当前代码重新理解。

- 11 月审计提到的能力矩阵已经移除，当前仅有卡片和表格，见 `P/components/plaza-view-toggle.tsx:19-35`。
- 场景实际为 11 个内置定义，包含 `video`，见 `setting/console_setting/builtin_scenes.go:31-126`。部分文档仍写 10 个或列举时遗漏 `video`。
- `docs/apiduo/plaza-scenes.md` 仍包含直接修改 option 的旧示例，与专用场景接口的现行约束冲突。

### 5.2 实际检查的主要源码

| 范围 | 文件及主要检查点 |
|---|---|
| 广场入口、数据契约 | `P/index.tsx`、`api.ts`、`types.ts`、`constants.ts`、`hooks/use-pricing-data.ts` |
| URL、分享、筛选 | `P/hooks/use-filters.ts`、`lib/search-params.ts`、`model-route.ts`、`filters.ts`、`plaza.ts`、`catalog.ts` |
| 广场组件 | `P/components/plaza-hero.tsx`、`plaza-ticker.tsx`、`plaza-group-bar.tsx`、`plaza-view-toggle.tsx`、`search-bar.tsx`、`pricing-sidebar.tsx`、`pricing-toolbar.tsx` |
| 卡片与表格 | `P/components/model-card.tsx`、`model-card-grid.tsx`、`pricing-table.tsx`、`pricing-columns.tsx`、`model-catalog-meta.tsx`、`model-billing-mode-badge.tsx`、`modality-icon.tsx` |
| 对比与详情 | `P/components/compare-dialog.tsx`、`compare-tray.tsx`、`similar-models.tsx`、`model-details.tsx`、`model-details-api.tsx` |
| 性能与模拟数据 | `P/components/model-details-performance.tsx`、`model-details-charts.tsx`、`model-details-apps.tsx`、`model-details-uptime-sparkline.tsx`、`model-perf-badge.tsx`、`P/lib/mock-stats.ts` |
| 价格展示 | `P/components/model-price-cell.tsx`、`cached-price-cell.tsx`、`dynamic-pricing-breakdown.tsx`、`P/lib/price.ts`、`dynamic-price.ts`、`model-helpers.ts`、`discount-display.ts`、`cache-pricing.ts` |
| 表达式及异步任务 | `P/lib/billing-expr.ts`、`billing-expression/parser.ts`、`tier-expr.ts`、`task-expr.ts`、`async-usage.ts`、`task-price-display.ts`、`task-matrix-display.ts`、`plugin-pricing.ts`、`hooks/use-billing-time.ts` |
| 场景和横幅 | `P/lib/plaza-banner.ts`、`scene-icons.ts`、`S/plaza-settings-section.tsx`、`plaza-scenes-editor.tsx`、`scene-config.ts`、`use-plaza-scenes-draft.ts` |
| 公开后端 | `controller/model_catalog.go`、`model_usage.go`、`pricing.go`、`perf_metrics.go`、`model/model_catalog.go`、`model/model_usage.go`、`model/pricing.go`、`model/pricing_refresh.go` |
| 管理后端 | `controller/model.go`、`model_meta.go`、`model_meta_patch.go`、`model_sync.go`、`model_pricing_config.go`、`model_scene.go` |
| 数据和事务 | `model/model_meta.go`、`model/model_patch.go`、`model/model_metadata_sync.go`、`model/model_pricing_config.go`、`model/plaza_scene.go`、`model/option.go`、`model/vendor_management.go`、`model/missing_models.go` |
| 配置和真实计费 | `setting/console_setting/config.go`、`builtin_scenes.go`、`plaza_scenes.go`、`setting/ratio_setting/model_ratio.go`、`setting/billing_setting/tiered_billing.go`、`relay/helper/price.go`、`pkg/apiduo/discount/discount.go` |
| 模型管理面板 | `M/index.tsx`、`section-registry.tsx`、`api.ts`、`types.ts`、`vendor-api.ts`、`lib/model-form.ts`、`lib/model-actions.ts`、模型表格、列定义、状态、行操作、批量操作组件 |
| 管理弹窗与抽屉 | `M/components/dialogs/model-delete-dialog.tsx`、`sync-wizard-dialog.tsx`、`missing-models-dialog.tsx`、`drawers/model-mutate-drawer.tsx`、`model-catalog-fields.tsx` |
| 权限与审计 | `router/api-router.go`、`router/apiduo_routes.go`、`router/channel-router.go`、`middleware/auth.go`、`header_nav.go`、`access_token_routes.go`、`audit.go`、`service/access_token_scope.go`、`service/authz/resources_channel.go` |
| 跨模块路径 | `main.go`、`service/node_sync.go`、`pkg/perf_metrics/metrics.go`、`web/src/main.tsx`、`routes/__root.tsx`、`lib/http-client.ts`、`lib/auth-session.ts`、`lib/query-client.ts`、`lib/currency.ts`、`features/model-pricing/api.ts` |

上述包含完整阅读和针对相关分支的定位阅读，未宣称逐行审完所有无关展示代码。

### 5.3 既有测试与仍需要补充的回归

| 已检查测试 | 现有覆盖 | 建议补充 |
|---|---|---|
| `P/__tests__/filter-facets.test.ts:63-154` | 多选、许可、价格档、上下文边界 | 折扣后价格档、恰好 `$10/M`、零输入非零输出 |
| `P/__tests__/model-route.test.ts:29-81` | 精确、大小写、别名、前缀歧义 | 面板修改后别名归并、不同分组下的别名 |
| `P/__tests__/plaza-query.test.tsx:13-146` | URL 还原、清空、JSON 标量 | 小数页码、对象参数、对比保持页码、切 tab 后复制 |
| `P/__tests__/capability-groups.test.tsx:49-137` | 能力与协议分组及顺序 | 点击后的选中样式、读屏状态、分组重置 |
| `P/__tests__/dynamic-price.test.ts:100-473,650-826` | 混合计费、时间条件、任务单位、插件变体 | 折扣后的详情分组价、混合变体单位、固定附加费 |
| `P/__tests__/compare-dialog.test.tsx:35-81` | 表格复制、链接复制 | 折扣不同的差异行、无效模型、重复名称 |
| `model/model_catalog_test.go:33-220` | 可售集合、元数据缺失、缓存失效、回填 | 私有组隔离、规则回填、别名及重叠匹配 |
| `model/model_meta_guards_test.go:29-168` | 规则、日期、别名链、重命名、删除 | 面板 PUT 丢别名、并发 PATCH |
| `model/model_patch_test.go:10-51` | 内存合并、类型、未知字段 | 事务内并发修改、字段长度、状态枚举 |
| `model/plaza_scene_test.go:34-225` | 合并、条件、排序和部分异常 | 跨实例覆盖、持久化失败、旧顺序、大小写、日期 |
| `controller/model_management_test.go:483,1070,1297,1514` | 多数据库管理、同步、删除、共享插件定价 | 受限 PAT 副作用、插件覆盖价删除、首次并发初始化 |
| `S/__tests__/plaza-settings-section.test.tsx:169-220` | 场景单独保存、横幅联合保存、非法草稿 | 专用场景 API、版本冲突、保存期间继续编辑 |

### 5.4 只读检查执行记录

执行的主要命令包括：

```bash
git rev-parse --short HEAD

cat .agents/rules/billing.md
cat pkg/billingexpr/expr.md

cat docs/apiduo/model-plaza-audit-2026-11-25.md \
    docs/apiduo/plaza-scenes.md \
    docs/apiduo/agent-model-plaza-api.md

rg -n 'models|pricing|ModelScene|ModelMeta|ModelUsage' \
    router/api-router.go middleware/access_token_routes.go

rg -n 'models/backfill|BackfillModelMeta' router/

rg -n 'plaza_scenes|models/scenes' web/src/

rg -n 'dangerouslySetInnerHTML|eval\(|new Function|innerHTML|Markdown' \
    web/src/features/pricing web/src/features/models

nl -ba model/model_meta.go
nl -ba model/plaza_scene.go
nl -ba web/src/features/pricing/hooks/use-pricing-data.ts
```

关键实际输出及基于读取文本完成的集合核对结果：

```text
HEAD = ab4027a4c

managed routes = 21
declared PAT routes = 21
model:read = 8
model:write = 13
missing = []
extra = []

模型 PUT 后端显式写入、前端表单未提交的字段
["updated_time", "alias_of"]

场景面板当前写入接口
PUT /api/option/batch
```

在检查的广场和模型管理业务组件中，没有发现描述或标签通过 `dangerouslySetInnerHTML` 直接作为 HTML 注入的实现。计费表达式前端使用受限解析器，`P/lib/billing-expression/parser.ts:45-68,284-303` 有长度、词法数量和变量限制。场景条件也采用字段白名单，未发现任意脚本执行入口。这些结论仅覆盖本次检查的调用路径。

权限审查额外参考了 [OWASP ASVS 5.0.0](https://asvs.owasp.org/)、[Authorization Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)、[Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) 和 [Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。没有向外部服务提交仓库源码、私有数据或凭据。

**验证边界**：遵守本轮只读要求，未执行 `go test`、`-race`、Bun 测试、浏览器实测、数据库矩阵或线上请求。已有测试文件代表当前覆盖意图，不代表本次运行通过。跨实例竞争、冷启动身份恢复和数据库隔离级别相关问题仍需要后续专项复现。