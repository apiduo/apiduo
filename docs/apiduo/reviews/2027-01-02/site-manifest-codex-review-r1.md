VERDICT: FIX_REQUIRED

审查范围为 `06165e9`（`main`）至 `602293e`（`HEAD`）。结论以提交内容为准。工作树已有三处未提交修改，本次审查未写入文件。

## 高危

1. **视频站在网关目录故障时，把 1080P 按基础秒池或 25 积分/秒结算。** `server/studioServer.mjs:295`、`server/pricing.mjs:268`、`server/jobEngine.mjs:898`。网关目录为空或拉取失败且无可用缓存时，`main` 会生成 `768P / basic / 19 积分每秒` 和 `1080P / adv / 54 积分每秒` 两个独立规格。`HEAD` 只返回一个无固定分辨率的模型，仍允许请求 1080P，但统一使用 `basic` 和 25 积分/秒。用户可用基础秒池消耗高清算力，积分补差也会少收，同时 768P 补差涨价且首帧入口从 `maxRefs: 1` 变成 `0`。最小修复是让 `video` 目录策略继续用原合成条目调用 `classifyVideoModels`。

## 中危

1. **图片站和聚合站的故障兜底目录也发生回归。** `server/studioServer.mjs:294`、`server/studioServer.mjs:302`。触发条件同上。图片站丢失 `nano-banana-2`。聚合站的 Seedream 从 30 未来点/张变为实际按 25 未来点/张预扣，目录却显示 `30 积分/张`，并丢失 `supportsRefs`。最小修复是按目录策略保留三套原兜底规格，避免共用一条图片规格。
2. **插件明确返回 `[]` 时，空目录被旧缓存或通用模型替代。** `server/studioServer.mjs:259`、`server/studioServer.mjs:283`。`main` 有独立的插件分支，直接缓存并返回 `[]`，后面的 `if (list.length)` 只管内置分类器。`HEAD` 有旧缓存时返回旧模型，无缓存时营销和画布得到通用图片，翻译、搜索和写作得到通用 GLM 文本，音频得到未缓存的 `[]`。音乐和 3D 的 `static_empty` 仍缓存空数组。这六个存量插件目前正常返回固定非空目录，故障条件是插件主动清空目录。最小修复是恢复 `getCatalog` 返回值优先级，将显式空目录与异常区分。
3. **预约站支付和生成的状态码改变，且支付错误优先级影响其他站。** `server/studioServer.mjs:1200`、`server/studioServer.mjs:1260`。音乐和 3D 在 `main` 开启收银、已登录且 SKU 不存在时返回 `400 INVALID_SKU`，`getPlanForPurchase` 本身返回 `null`。全局收银关闭时则先返回 `503 ONLINE_PAY_DISABLED`。`HEAD` 两种情况都先给 `403 PURCHASE_NOT_ENABLED`。其他站全局收银关闭时，也会先解析请求体和站点，可能先返回请求体错误或站点不匹配。预约站用目录外模型提交任务也从 `400 MODEL_NOT_IN_SITE_CATALOG` 改为 `503 SITE_IN_PRELAUNCH`。`main` 的预约站测试只覆盖空目录、赠额和预约，新测试断言的是新站的新状态码。最小修复是保留存量站的对外状态码与判断顺序，同时维持不可下单、不可生成的硬闸。
4. **静态 API 套餐的毛利校验漏算实际发放的 `points`。** `src/core/sites/manifestCore.mjs:123`、`server/siteConfigStore.mjs:935`、`server/apiPlanEngine.mjs:166`。声明只有 `points`、没有 `pointPacks` 的 `subscription` 或 `topup` 时，校验器把积分成本算成零，购买快照和入账仍按 `points` 发放。低价高额度的配置因此能通过启动并上架。最小修复是复用现有套餐经济性计算，按实际发放字段校验 `staticPlans`。
5. **新站可以通过校验，却在提交任务时出错或算错账。** `src/core/sites/manifestCore.mjs:98`、`src/core/sites/manifestCore.mjs:106`、`server/studioServer.mjs:1282`、`server/jobEngine.mjs:757`。省略 `access` 能通过校验，但已上架模型的请求会在读取 `declaredMf.access.allowAllModalities` 时返回 500。两个计费策略也只分别校验枚举，允许字符池预扣配上 `hub_token_cogs`。字符池覆盖全部预扣时，文本结算会把池扣减设为零，积分扣减也为零。最小修复是补齐或要求 `access`，并校验预扣与结算策略的兼容组合。
6. **API 路由提前接管未声明路径，并用错注册表校验新站。** `server/developerApiRoutes.mjs:31`、`server/developerApiRoutes.mjs:37`、`server/developerApiRoutes.mjs:71`。只读桩验证中，图片站的未声明 `/v1/*` 在 `main` 对 `GET` 和 `OPTIONS` 都返回 `false` 交给后续路由。`HEAD` 分别接管为 `404 API_SITE_NOT_ENABLED` 和 `204`。另外，只通过实例 `extraManifests` 注册的 API 站，显式传本站 `?siteId=` 会被进程级 `isApiPlanSite` 拒绝。MF-5 使用锁站且未传该参数。最小修复是先用实例注册表判断路径归属，再用同一实例解析和校验站点。
7. **`site_apiduo` 门面被误当作 BFF API 站。** `server/studioServer.mjs:111`、`server/apiPlanEngine.mjs:150`、`src/core/sites/siteManifests.json:735`。门面正确声明 `gateway_quota`、`developerApi: true`、`apiPlan: null`。BFF 的 `getApiPlanEngine` 只检查能力位，随后构造器抛错。多站实例上的 `GET /api/plans?siteId=site_apiduo` 从原本的无原生套餐变成 500，指定该站为实例默认站还会在启动初始化时出错。最小修复是用实例注册表的 `isApiPlanSite` 作为原生引擎入口条件。
8. **后台模型发现仍依赖站点 ID 白名单。** `server/modelDiscovery.mjs:11`、`server/modelDiscovery.mjs:35`、`server/modelDiscovery.mjs:97`、`server/studioServer.mjs:382`。纯配置新增的站即使声明支持 `text`，运营后台也找不到该站的网关候选，已配置的发现模型同样无法合成。MF-4/MF-6 的静态目录绕过了这条路径。最小修复是用实例 Manifest 的发现模态策略驱动候选和合成两处，保留存量站原有发现范围。

## 低危与说明

- **处理器名可指向引擎内部方法。** `server/developerApiRoutes.mjs:142`、`server/studioServer.mjs:130`。提交会在验 Key 后直接调用匹配到的函数。`reserveApi` 和 `createKey` 收到的是路由包装参数，缺少或错配用户标识，进入各自查询后通常报错。当前没有证据表明普通请求能控制 handler 名或借此成功建钥。配置误填仍会暴露内部调用面，插件同名方法还会覆盖引擎方法。应将内置业务 handler 纳入白名单，插件 handler 放在独立命名空间，并在加载时拒绝未知名称和保留路径。
- **合并存在对象级原型污染和空值覆盖缺陷。** `src/core/sites/manifestCore.mjs:209`、`server/siteManifest.mjs:74`。对象展开和 `structuredClone` 本身不会触发原型 setter，但后续 `out[k] = …` 会使 `__proto__` 改写合并结果的原型。`constructor: {...}` 会遮蔽该对象的 `constructor`，未见这段代码直接改写全局 `Object.prototype`。另外，嵌套字段显式传 `null` 会保留旧值，与注释所述清空语义相反。应递归拒绝危险键，索引使用自有属性查询，并区分 `null` 与缺省。
- **前端新增了三个存量站的 `/canvas` 入口。** `src/core/sites/siteManifests.json:280`、`src/core/sites/siteManifests.json:486`、`src/core/sites/siteManifests.json:562`。只读守卫对照确认音频、搜索、写作由拒绝变为放行，即使三站的 `capabilities.canvas` 都是 `false`。若要维持存量导航契约，移除这三条白名单项。
- **`/api/image-models` 改为从实例默认站取目录。** `server/studioServer.mjs:336`、`server/studioServer.mjs:1179`。`DEFAULT_SITE_ID=site_video` 时，原来返回图片站目录，现在过滤视频站目录得到空数组。`server/studioServer.mjs:67` 也把 `options.defaultSiteId` 提到了环境变量前。建议分别保留原图片目录选择规则和默认值优先级。
- **静态套餐同名 SKU 会整项覆盖。** `server/studioServer.mjs:145`、`server/apiPlanEngine.mjs:159`。插件套餐或内置基础套餐覆盖 `staticPlans`，合并结果再覆盖 API 模板。同名 `tr_sub_29` 的静态声明会替换 `translate` 模板整项，省略 `apiPlanKind` 会失去 API 订阅属性。`main` 已有基础套餐优先于 API 模板的顺序，静态声明是新增的覆盖来源。建议拒绝未明确声明的同名冲突。
- **自定义币种没有贯穿预扣。** `server/jobEngine.mjs:855`、`server/jobEngine.mjs:864`、`server/jobEngine.mjs:906`、`server/jobEngine.mjs:919`。非默认币种的新站命中这些分支时，余额不足错误和冻结流水仍写“积分”，退款流水则可能使用 Manifest 币种。应统一从同一计价策略读取币种。

## 已核实无问题项

- 存量 11 站的预扣策略与旧站点分支对应。聚合站仍使用未来点，视频站仍使用视频秒池，其余站仍使用原生池或积分。已知存量任务的普通预扣、固定价、退款和取消路径未因 `unitLabel` 取值改变。视频结算条件从父任务模态改为批次模态，对存量视频单任务等价。视频兜底规格回归见高危项。
- 逐站对照了入口模态。翻译和写作为 `text`，搜索为 `search/fetch/text`，音频为 `tts`，音乐和 3D 预约插件为 `[]`。营销和画布的模块均无 `allowedModalities`，Manifest 也不限制，原先执行 `prepareJob` 的图像、文本、视频和流水线入口仍放行。翻译润色及搜索流水线按入口模型检查，插件生成的后续步骤不会被入口白名单二次拦截。图片、视频和聚合的 Manifest 规则与原准入一致。
- `server/sites/*.mjs` 仅音频模块提供 `modalitiesMeta`，两版均优先返回 TTS 标签。其余站的 `modalities` 与原分支相同。
- 图片站的 `POST /v1/translate` 和 `GET /v1/models` 两版均为 `404 API_SITE_NOT_ENABLED`。已声明业务端点的成功、缺处理器、错站及异常响应均有显式返回。
- `site_apiduo` 前端仍走门面路由，音乐站保留原有预约工作台和 `/pricing` 直达。`?site=image` 仍解析为 `site_image`。无 Host 命中、无参数且未传默认站的前端根路径仍返回聚合矩阵。带默认站时仍进入该站，内置 BFF 默认仍为图片站。
- `git diff --check main..HEAD` 退出码为 0。`ledgerDb.mjs`、`subscriptionWindow.mjs` 和迁移目录的 diff 为空，最高迁移版本仍为 `7`。只读 Node 检查输出 `bundle: true sites: 12`，并核实了视频旧兜底的分池和定价、三处画布路由变化以及公开 API 的接管差异。本次未重跑会写入临时数据库的全量测试。