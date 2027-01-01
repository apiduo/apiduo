# 多站运行时与扩展机制评审

| 评审项 | 评分 | 判断 |
|---|---:|---|
| BFF 插件／运行时一般性 | **5/10** | 已能扩展模型目录、套餐和任务准备，结算、API 准入和租户上下文仍由核心代码控制。`bff/server/siteModules.mjs:6–32`、`bff/server/studioServer.mjs:72–85`、`bff/server/jobEngine.mjs:748–774` |
| Go 门面扩展性 | **3/10** | 能在固定 coding 门面内切换套餐皮肤，工作台路由和多量纲定价缺少扩展入口。`gateway/model/apiduo_site_profile.go:103–113,385–393`、`gateway/web/src/features/apiduo-coding-plan/lib/surface.ts:100–139` |

**首选路线 A：Go 统一 Entitlement／Ledger，Studio 保留独立 SPA 和异步 Job 编排。**

**最核心的判断：统一扣费、退差和窗口准入的权威写入方，才能让新增站点主要依赖配置；当前单容器实现解决的是交付拓扑。** `bff/server/apiPlanEngine.mjs:469–505,579–605`、`gateway/model/apiduo_site_pool_main.go:14–32`、`ops/studio-merged/README.md:9–36`

## 1. SiteModule 插件契约

### 已覆盖的扩展点

- **注册、套餐与赠额。** `SITE_MODULES` 静态合并文本、媒体注册表，按 `siteId` 取模块。`getPlans()` 和 `signupGift` 可覆盖旧 `pricing.mjs` 默认值，赠额支持积分、图片数、视频秒数和自定义单位。`bff/server/siteModules.mjs:1–32`
- **模型目录与能力元数据。** 文本站定义模型、上游 operation、路径和 token 价目，译桥目录声明 `src_char` 及工具白名单。媒体模型描述同步／异步、轮询路径、尺寸、参考图、视频分辨率和时长。`bff/server/sites/textSites.mjs:10–33,55–65,88–95`、`bff/server/sites/mediaSites.mjs:20–67`
- **目录来源。** `getCatalog()` 可使用上游目录、语音 provider 和运行时上下文。`staticCatalog`、`needsGatewayCatalog` 影响拉取行为，缓存已经按站划分。预约站返回空目录、空套餐和零赠额。`bff/server/studioServer.mjs:182–206`、`bff/server/sites/mediaSites.mjs:428–449`
- **任务准备。** `prepareJob()` 能校验输入、选工具、转换参数和生成可信预扣输入。译桥在服务端计算源字符数并写入 `holdUnits`。预约站还提供抛出 503 的钩子，但提交路由先查目录，空目录会先触发模型不存在。`bff/server/sites/textSites.mjs:97–119`、`bff/server/sites/mediaSites.mjs:435–439`、`bff/server/studioServer.mjs:1163–1194`
- **套餐权益参数。** 文本站可以定义到期天数、订阅记录及单位／档位配额；媒体积分包可区分主积分和有期限的赠送积分。`bff/server/sites/textSites.mjs:36–49,63–80`、`bff/server/sites/mediaSites.mjs:4–17`

### 代表性硬编码

| 位置 | 当前逻辑 | 应迁往 |
|---|---|---|
| `bff/server/studioServer.mjs:182–198,211–222` | `hub_future`／视频站各走目录分类及兜底，其他旧站走图片分支 | 目录适配器与目录降级策略 |
| `bff/server/studioServer.mjs:369–379,1183–1188` | 聚合站独享特定一口价处理，旧站以站点名决定允许模态 | `PricingSpec` 与统一模态准入 |
| `bff/server/studioServer.mjs:504–512,784–789` | 锁站时拒绝冲突请求，解锁后部分路由接受客户端站点提示或默认站 | 服务端租户解析 |
| `bff/server/studioServer.mjs:613–620,642–661,746` | 部分启动、对账和支付回调路径依赖锁站或默认站 | 按租户调度及按订单归属处理回调 |
| `bff/server/jobEngine.mjs:697,749–767` | 聚合站使用“未来点”，文本按一口价或实际 token 捕获，视频站按实际／声明时长调整池扣费 | 单位展示声明及可版本化结算策略 |
| `bff/server/jobEngine.mjs:857–905` | 聚合站分模态纯积分预扣，视频站持有 `video_ms`，其他模型走通用路径 | 可声明的预扣、量纲和替代规则 |

### 应进入 `capabilities` 的声明

- **站点状态、模态及入口。** 声明 `availability`、`modalities`、`routes`、`templateKey`。所有入口统一执行状态与模态校验，再调用目录或任务插件。现有 `allowedModalities` 检查位于 `prepareJob` 的 `else if`，同时有钩子的模块不会走该检查；空数组也不会触发模态拒绝。`bff/server/studioServer.mjs:1163–1188`
- **开发者 API 与 Key。** 声明 `developerApi.enabled`、端点、Key 发行权限及可用 scope，统一用于路由、Key 管理、套餐展示。当前 API 可用性来自 `API_SITE_CONFIGS`，独立于 SiteModule 注册表。`bff/server/apiPlanEngine.mjs:33–44`、`bff/server/studioServer.mjs:64–85,1497`
- **窗口与降级。** 声明滚动或豁免策略、短长窗长度和限额、限额单位、RPM、并发、溢出资格。套餐购买时固化对应版本，由公共引擎处理窗口记账和重试时间。Node 已保存这些套餐参数，Go 将豁免模式转换为 Gate 的窗口限值。`bff/server/apiPlanEngine.mjs:146–175,311–350`、`gateway/model/apiduo_site_pool_main.go:14–32`
- **计价与单位替代。** 声明允许量纲、单位精度、池档位顺序、积分补差费率、取整和部分交付策略。把固定价、按交付比例、按实测用量、有无积分补差做成可验证的参数。当前档位回退、`video_ms` 换算和积分补差集中在通用账本函数内。`bff/server/ledgerDb.mjs:411–451,486–517`
- **前端模板。** 声明 SPA 模板引用、可用路由和相应入口权限，由前端模板注册表解析；模板引用用于页面选择，后端权限仍由租户及能力策略决定。现有 Go 前端只用 `template_key` 作落地页二选一。`gateway/web/src/features/apiduo-coding-plan/landing/surface-home.tsx:40–55`

### 应保留或新增的插件钩子

1. **`getCatalog` 与 `prepareJob`。** 保留供应商目录适配、行业输入校验、服务端工具提示词和多步骤任务展开。给插件注入最小的只读目录、用户和 provider 接口，收窄当前直接传入 `ledger` 的边界。`bff/server/studioServer.mjs:194–196,1170–1179`、`bff/server/sites/textSites.mjs:1–6,97–119`
2. **`measureUsage`。** 将供应商回执归一为可信的交付量、实际毫秒、token 与其他计量。视频按实际时长、文本按实际 token 是两个已存在的样例。`bff/server/jobEngine.mjs:748–767`
3. **`estimateUsage` 与必要的 `computeSettlement`。** 给确实需要专门计算的产品提供版本化纯函数。估算返回标准量纲需求，结算返回各维度的建议捕获量。常规比例、费率与池顺序优先由 `PricingSpec` 表达，账本统一校验捕获上限、并发和幂等。`bff/server/jobEngine.mjs:865–905`、`bff/server/ledgerDb.mjs:489–517`
4. **单位替代的插件边界。** 内容怎样折算为计量值属于 `measureUsage`，额度池怎样排序、按什么价补差属于账本策略。这样同一站的网页任务和 API 请求能使用同一换算与取整规则。当前任务账本与 API 引擎各有定价入口。`bff/server/ledgerDb.mjs:417–449`、`bff/server/apiPlanEngine.mjs:635–644`

## 2. 多租户共库障碍

### 配置为什么会覆盖

- `site_ops_kv` 的主键只有 `k`。配置键的实际字符串是 **`config`**，发布内容存在 `value_json`，版本存在 `revision`。`bff/server/migrations/definitions.mjs:215–220`、`bff/server/siteConfigStore.mjs:123–150`
- 配置保存写入 `('config', ...)`，冲突处理是 `ON CONFLICT(k) DO UPDATE`。A 站保存后，B 站用同样的键读取 A 的覆盖配置，随后 B 的保存又覆盖同一行。`getConfig()` 把这份共享 JSON 合入默认值。`bff/server/siteConfigStore.mjs:139–150,543–555`
- `bumpRevision(siteId)` 把站点写入审计记录，却从同一行读写版本及快照。历史表也只约束 `UNIQUE(k, revision)`。因此即使审计能够按站查看，配置值和版本链依然共享。`bff/server/siteConfigStore.mjs:123–136`、`bff/server/migrations/definitions.mjs:559–566`
- 库身份由 `site_instance_meta.id=1` 保存。传入的 `boundSiteId` 和现存绑定不一致会关闭连接并拒绝启动；`boundMode='multi'` 只影响初始化写入的模式值。当前 BFF 解锁时仍可能把默认站传给账本。`bff/server/ledgerDb.mjs:29–55`、`bff/server/studioServer.mjs:41–42`

### 缺少 `site_id` 的唯一约束

下表包含显式唯一索引与表内 `UNIQUE`。所有行号均指 `bff/server/migrations/definitions.mjs`。

| 现有约束 | 行号 | 共库处理 |
|---|---:|---|
| `ledger_entries.idempotency_key` | 73 | 业务重放键按租户隔离，查重 SQL 同步改造 |
| `orders.trade_no`、`orders.idempotency_key` | 87、95 | 业务幂等键按站；支付单号按支付渠道协议保持可全局定位 |
| `jobs.idempotency_key` | 134 | 用站点与调用方约束幂等命名空间 |
| `job_batches(job_id, batch_index)` | 160 | `job_id` 为全局主键时保留，迁移旧任务及子表引用时统一映射 |
| `api_keys.key_hash` | 258 | 可保留全局唯一；凭据解析后仍需校验目标租户和 scope |
| `api_subscriptions.order_trade_no` | 284 | 继承订单标识约定，迁移时校验对应站点 |
| `api_request_logs.request_id` | 301 | 全局生成可保留；历史导入先验证唯一 |
| `idx_api_logs_idem(user_id, idem_key)` | 322 | 若改用全局用户 ID，必须显式加入 `site_id` |
| `uq_ent_legacy(legacy_source, legacy_id)` | 395 | 加 `site_id`，否则多个原库的同名表、本地 ID 会碰撞 |
| `uq_ent_trade_no(order_trade_no)` | 396 | 继承全局订单约定；若订单按渠道隔离，使用同一渠道命名空间 |
| `uq_holds_source_batch(source_kind, source_id, batch_index)` | 474 | 若来源 ID 按租户分配则加 `site_id`，并同步所有查找和写入 |
| `uq_proc_gw_req(gateway_request_id)` | 535 | 先验证上游 ID 的唯一性范围；多上游时把上游命名空间纳入 |
| `site_ops_kv_history(k, revision)` | 566 | 加 `site_id`，与配置当前表从属同一个版本域 |

`site_ops_kv(k)` 还需要改主键；它是 `PRIMARY KEY`，所以不会出现在 `UNIQUE` 搜索结果里。已有按站隔离的例子包括用户外部 ID、预约邮箱、余额维度和卡密哈希，可沿用这些命名空间。`bff/server/migrations/definitions.mjs:50,213–220,409,558`

### BFF 多租户单进程／共享数据库的最小清单

1. **建立唯一的租户解析入口。** 用可信入口传递的 Host 和已发布域名映射得到 `TenantContext`，把请求头、查询和请求体的站点值当作一致性校验。会话到跨站账号映射、后台和回调都要分别校验权限。当前普通请求可由客户端指定站，`requireUser()` 会按目标站创建本地用户并尝试发赠额。`bff/server/studioServer.mjs:504–524,746,1273–1317`
2. **按租户注入凭据和依赖。** 把上游 Key、上游地址、支付及会话策略等从进程级配置移到按站解析的服务端引用。目录、API 引擎、Job worker 和对账任务都使用同一租户上下文；按站缓存引擎目前仍会复用进程级 Key。`bff/server/studioServer.mjs:72–85,142–176,661`
3. **给配置和运维状态加命名空间。** 当前配置表使用 `(site_id,k)`，历史使用 `(site_id,k,revision)`；配置保存、版本递增、审计与历史写入保持同一事务。同步检查 `window_bucket_shadow_check` 一类运维键的作用域。`bff/server/siteConfigStore.mjs:123–150,543–555`、`bff/server/studioServer.mjs:625–632`
4. **同步改唯一约束、查询和外键归属。** 重建有旧内联唯一约束的表时处理历史 ID 映射。点查、查重和状态变更要么显式带站，要么沿经过归属校验的全局父键访问。当前任务幂等查找和结算标记都存在仅按键查询的路径。`bff/server/studioServer.mjs:1196–1200`、`bff/server/ledgerDb.mjs:489–503`
5. **拆分数据库身份与站点登记。** 区分共享库身份、租户清单和原单站来源。导入按站记录映射，核对所有者、余额、已持有量、到期时间、未完成任务及退款标记，再开放写入。`bff/server/ledgerDb.mjs:37–55`、`bff/server/migrations/definitions.mjs:57–67,461–474`
6. **治理任务按租户执行。** 显式区分全库巡检与逐站的采购对账、任务恢复、指标和凭据选择；给每站设置并发上限与失败隔离。共用 SQLite 前验证峰值写锁等待和大站流量对其他站的影响。`bff/server/studioServer.mjs:613–632,642–661`、`bff/server/ledgerDb.mjs:29–35`
7. **以双租户数据验证。** 用相同幂等键、历史 ID、套餐编码和配置版本覆盖导入及重放，逐一验证会话、管理权限、跨 Host 请求、支付回调、取消与完成并发，以及各站上游采购归属。验收应比较两站独立余额和结算结果。`bff/server/studioServer.mjs:504–524,746–755,1196–1200`、`bff/server/jobEngine.mjs:739–774`

## 3. Go 门面的路由、模板和费率限制

### 挂载工作台会发生什么

| 工作台路由 | 交给 coding 门面后的结果 |
|---|---|
| `/` | 命中精确白名单。当前根页分发走 coding 落地页，按模板显示积分页或 Coding Plan 页。 |
| `/pricing` | 未命中精确项或前缀。按文件描述的根守卫行为回到 `/`。 |
| `/studio` | 未命中白名单。工作台入口及其子路径会被守卫拦回 `/`。 |
| `/keys` | 未命中白名单。独立 Key 页面无法通过该路径进入。 |

依据为 `gateway/web/src/features/apiduo-coding-plan/lib/surface.ts:95–139` 和 `gateway/web/src/features/apiduo-coding-plan/landing/surface-home.tsx:40–65`。以上判断针对由 Go 前端接管的页面路由。源码副本提供的是守卫规则和注释，本次未进行浏览器或 HTTP 实测。

入口层按 Host 把工作台域名交给独立 Studio SPA 时，由该 SPA 消费 `/pricing`、`/studio`、`/keys`，路由可用性不再取决于 coding 门面的白名单。这与合并容器现有按 Host 将工作台流量交给 BFF 的结构相容。`ops/studio-merged/README.md:15–31`

### TemplateKey 与 SiteModelRate

- `TemplateKey` 只接受空值、`credits-v1` 和 `coding-classic`。空值归一为 `credits-v1`，`Surface` 随后被强制设为 `coding`。只添加一个模板值就发布自定义 SPA，目前过不了校验；已有两个模板也仅参与落地页分发。`gateway/model/apiduo_site_profile.go:63–64,385–393`、`gateway/web/src/features/apiduo-coding-plan/landing/surface-home.tsx:46–55`
- `SiteModelRate` 描述公开模型到上游目标的映射、启用状态、每百万 token 的输入、输出、缓存命中和两种缓存写入费率，以及展示倍率。它适合现有 token 费率快照，无法直接表达源字符、标准搜索次数、分辨率阶梯、按实际视频毫秒退差、池优先级或积分补差。`gateway/model/apiduo_site_profile.go:103–113`、`gateway/model/apiduo_site_entitlement.go:103,270,285`、`bff/server/sites/textSites.mjs:88–95`、`bff/server/jobEngine.mjs:763–774`
- 路线 A 可将现有 token 费率作为 `PricingSpec` 的一种输入，新增 Studio 专用的量纲和策略。Studio SPA 的模板与路由由工作台运行时选择，账本通过同一租户标识和已发布版本识别请求。这个拆分对应了现有代码分别承担的页面限制和计费职责。`gateway/web/src/features/apiduo-coding-plan/lib/surface.ts:95–139`、`gateway/model/apiduo_site_profile.go:103–113`

## 4. 统一底层路线选择

### 五个维度

| 维度 | A · Go 统一权益与账本 | B · Node 保留账本，Go 提供采购与转发 |
|---|---|---|
| **资金流与对账** | 同一笔产品消费在 Go 完成预扣、捕获和释放。供应商成本独立归集，以 `siteId + holdId + upstreamRequestId` 关联，按旧站迁移掉零售请求的采购钱包扣费路径。 | 继续核对 BFF 用户额度与 Go 子账号钱包两套结果，归因重试、部分交付、超时及上游已扣款的差额。 |
| **账号、卡密与后台** | 将已有网关身份扩为统一 SSO，账号统一而余额按站隔离。支付、卡密和人工发放进入同一权益写入流程，后台按角色授权站点。 | 可以复用网关登录，但卡密核销、权益发放、版本和审计仍需跨系统统一视图及权限。 |
| **Gate 与 API 窗口** | 使用同一准入语义和一份权威的窗口占用记录。按产品定义滚动、豁免和溢出，统一占用与退差。 | Node API 订阅继续持有自己的短长窗口，Go Gate 按上游账户准入。两侧窗口都可能产生限流，需解释各自余额、等待时间和退差。 |
| **迁移风险与周期** | 实施周期更长。需新增多量纲账本、远程幂等协议和恢复流程，并逐站迁移、核账。 | 短期可复用现有本地 SQLite 事务。走到真正共库还须完成第 2 节的隔离和迁移，特别是配置、身份、Key 和旧 ID。 |
| **20–50 站扩展** | 复用身份、SKU、支付、卡密、准入与结算；新站以清单和可复用插件接入。SPA 与 worker 按访问量、任务类型各自扩容。 | SiteManifest 可以降低新增 BFF 站点的部署成本；每站的采购钱包、Key、双系统审计和对账仍需运营。 |

对比基线来自现有登录代理与本地身份映射、事务内权益发放、采购记录以及两边的窗口处理。`bff/server/studioServer.mjs:87–92,515–524,698–699`、`bff/server/migrations/definitions.mjs:516–536`、`bff/server/apiPlanEngine.mjs:469–505,541–544,579–605`、`gateway/model/apiduo_site_pool_main.go:14–32`

### 推荐 A 的决定性依据

- **应把统一落在每笔消费的准入和结算上。** Node API 会在预扣时占用短长窗口，完成时按实际捕获退回窗口差额；Go 已有自己的窗口豁免及限额映射。把两个产品路径收敛到一个权威准入接口，可以保留各套餐规则，同时避免一次用户请求被两套窗口重复解释。`bff/server/apiPlanEngine.mjs:541–544,579–605`、`gateway/model/apiduo_site_pool_main.go:14–32`
- **A 需要移植真正的多量纲账本。** Go 现有模型和快照针对积分／token 体系；Studio 还需处理到期 grant、池档位、混合积分补差、逐笔 holds 和分量捕获。仅把 BFF 请求改成调用现有 token 余额接口，会丢失这些权益语义。`gateway/model/apiduo_site_profile.go:103–113`、`bff/server/ledgerDb.mjs:411–449,489–517`
- **主要迁移风险是事务跨进程。** 当前 BFF 将批次结算与终态写入放在同一 SQLite 事务，远程后必须处理 Go 成功而 worker 未收到响应、重试期间取消、以及租约回收后迟到完成。上线门槛应包括持久化意图、同键重试、查询权威终态和终态冲突处理。`bff/server/jobEngine.mjs:6,739–744,770–784`、`bff/server/apiPlanEngine.mjs:568–576`

### A 的实施顺序

1. **先定契约。** 定义 `PricingSpec` 版本、整数计量单位、grant／hold 数据模型，以及 `Reserve`、`Capture`、`Release`、`GetHold`。预扣固化价格与计量规则；同一请求重放返回可核对的结果，捕获与释放争用同一终态。`bff/server/ledgerDb.mjs:411–451,489–517`
2. **接入身份与准入。** Studio 使用网关 SSO 建立各域会话；Go 从可信调用身份及已发布租户校验操作归属。现有 token 规则先以兼容策略接入统一准入，再接 Studio 窗口和 Key scope。`bff/server/studioServer.mjs:515–524,698–699`、`gateway/model/apiduo_site_pool_main.go:14–32`
3. **以影子结果核账。** 用旧站流水重算预扣、捕获、释放、窗口和到期。影子计算只比较结果，正式迁移按站设置写入切换点，同时保留旧引用及可重复导入的来源标识。`bff/server/migrations/definitions.mjs:395–396,461–474`、`bff/server/apiPlanEngine.mjs:579–605`
4. **逐站切权威写入方。** 先处理或明确归属进行中的 holds，再切新写入；用 Job 持久化请求 ID 与 Go 终态对账。采购路径随站点切换调整，防止同一调用既做新的产品扣费又扣原子账号钱包。`bff/server/jobEngine.mjs:739–784`、`bff/server/migrations/definitions.mjs:516–536`
5. **按验收门槛安排节奏。** 首站至少覆盖成功、失败、取消、超时重试、短长窗口及重复发放。随后用视频站验证部分交付和 `video_ms`，再迁更复杂的聚合站。现有副本不足以估算人周，周期取决于历史权益盘点和故障注入结果。`bff/server/jobEngine.mjs:749–774,865–905`、`bff/server/apiPlanEngine.mjs:568–605`

## 5. 单容器合并与第 14 站

### 当前方案的位置

- **适合作为部署合并和迁移基线。** 一个入口按 Host 分流，保留 11 份 env、锁站身份、SQLite 和子账号 Key。这个做法绕开了默认站定时任务与进程级 Key 的问题，避免在第一次拓扑切换时同时迁账。README 记录隔离旁路 **57/57**、尚未生产切换。本次评审只核对了记录。`ops/studio-merged/README.md:1–5,15–36,42–44`
- **扩容成本依然随站数增长。** 当前清单每站需要 `id`、`slug`、`containerDir`、`host` 和固定端口，进程仍有各自的 env、SQLite 与生命周期。容器健康检查要求 Go 与全部 BFF 都健康，一个站故障可影响整容器的健康判定，重启或发布也共享部署边界。`ops/studio-merged/sites.json:2–28`、`ops/studio-merged/README.md:25–31,51–57`
- **作为 A 的第 0 步使用。** 把现有 Host 映射作为逐站切换点，先在隔离流量中让试点 Studio worker 使用 Go 账本。对已完成迁移的站，由通用 SPA 和共享 worker 按租户清单接管；SQLite 可按历史查询和回滚需求留存，财务写入切到 Go。`ops/studio-merged/README.md:15–36`、`bff/server/jobEngine.mjs:739–784`

### 第 14 个站的理想接入步骤

1. **发布 `SiteManifest`。** 登记域名、品牌、模板、路由和已登记插件，绑定稳定的租户 ID。用清单自动派生 Host 路由。当前 `sites.json` 已有域名与 ID 映射，可作为登记的起点。`ops/studio-merged/sites.json:16–28`
2. **绑定已版本化的产品策略。** 选择模型目录、SKU、`PricingSpec`、窗口、Key scopes、身份及支付配置。复用既有垂直能力时只填配置；有新供应商协议或新计量时注册对应插件并通过契约验证。`bff/server/siteModules.mjs:6–32`、`bff/server/studioServer.mjs:194–196,1170–1190`
3. **绑定域名入口和运行时，完成站级验收后启用。** 复用 SPA 和 worker 池，验证 Host、会话、卡密／购买、预扣与退差、API 窗口及跨站隔离。通用站使用共享 worker 队列和 Go 账本分区键，无需为每个站分配端口、Node 子进程和独立 SQLite。`ops/studio-merged/README.md:15–31`、`bff/server/apiPlanEngine.mjs:469–505,579–605`

### SiteManifest 字段草案

以下是路线 A 的建议契约。它将现有清单的 Host 映射、SiteModule 的目录与任务扩展点、以及套餐／窗口策略关联到同一站点版本。`ops/studio-merged/sites.json:16–28`、`bff/server/siteModules.mjs:6–32`、`bff/server/apiPlanEngine.mjs:146–175`

```yaml
schemaVersion: 1
siteId: site_example
hosts:
  canonical: example.example.com
  aliases: []
brandRef: studio-example
status: draft

frontend:
  runtime: studio-spa
  templateKey: studio-workbench
  routes: ["/", "/pricing", "/studio", "/keys"]

capabilities:
  modalities: [text]
  developerApi:
    enabled: true
    endpoints: ["/v1/chat/completions"]
    keyScopes: [studio.invoke]
  units: [point, src_char]
  windowPolicyRef: studio-rolling-v1
  unitFallbackPolicyRef: src-char-to-points-v1

plugins:
  catalog: text-catalog-v1
  prepareJob: text-workbench-v1
  measureUsage: text-usage-v1

commerce:
  catalogRef: studio-text-models-v1
  skuSetRef: studio-text-skus-v1
  pricingSpecRef: studio-text-pricing-v1
  signupGiftPolicyRef: studio-text-welcome-v1
  paymentProfileRef: studio-payments-v1

identity:
  ssoClientRef: studio-example
  adminRoleRef: studio-example-admin

execution:
  workerPoolRef: studio-text-workers
  upstreamProfileRef: gateway-text
```

发布校验应检查域名唯一、模板与路由匹配、插件和策略版本可解析、开放 Key 的站点具备相应入口、SKU 使用的量纲均有完整计价规则。凭据通过服务端引用解析。这样一个常规新站的验收可以集中在域名、产品规则和权限，无需逐站验证一套新账本实现。`bff/server/studioServer.mjs:72–85,142–176,1163–1190`、`gateway/model/apiduo_site_profile.go:378–393`

**核查记录。** 在 `/tmp/site-arch-review` 使用 `rg --files`、`rg -n` 和分段 `sed`，全程只读。唯一约束检索实际命中 `idx_api_logs_idem`、`uq_ent_legacy`、`uq_ent_trade_no`、`uq_holds_source_batch` 和 `uq_proc_gw_req` 等定义；配置检索命中 `ON CONFLICT(k)`；Go 门面校验命中 `in.Surface = common.SurfaceCoding`。评分与路线是基于源码的评审判断，生产性能、切流结果与迁移周期仍需实测。`bff/server/migrations/definitions.mjs:322,395–396,474,535`、`bff/server/siteConfigStore.mjs:545–546`、`gateway/model/apiduo_site_profile.go:393`