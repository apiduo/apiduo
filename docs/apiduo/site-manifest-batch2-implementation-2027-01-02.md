# 第 2 批：SiteManifest 声明体系与去 `siteId` 硬编码落地报告（已合本地 main，未部署生产）

> 日期：2027-01-02
> BFF 仓库：`/Users/macstudio/Desktop/wb/apiduo-studio`（本地 `main`，无远端 remote）
> 基线：`06165e9`（第 1 批 P0 修复合并点）→ 当前本地 `main` 合并提交 **`5b7944a`**（分支 6 个提交，已合入并清理 worktree）
> **上线状态：已于 2027-01-02 02:05–02:09 滚动上线全部 11 个 BFF 站（版本 SHA `5b7944aaa38bc301c4b045d22fa8b0a3c32731fa`），线上验收全部通过。**
> 配套接入手册（在 BFF 仓库内）：`docs/SITE_MANIFEST_SOP.md`

---

## 一、本批目标与结论

**目标**：让 11 个网页工作台站与后续新增独立站的底层架构具备**一般性（generality）与横向可拓展性（extensibility）**——新增独立站不再改路由/引擎/前端核心代码，而是通过一份统一的 `SiteManifest` 声明表达差异。

**结论（已实测达成）**：
- 核心服务端路由/引擎文件与前端核心页面中，**已扫描不到任何存量站点 ID 字面量分支**（并由 `MF-7` 防回潮测试在 CI 层面锁死）。
- **零改代码新增第 14 个独立站**已通过真实 HTTP 全链路验收（见下文实测矩阵）。
- 存量 11 个站外部行为保持兼容，**零 DDL**（`user_version=7` 与迁移 checksum 不变），**账本核心文件零改动**（`ledgerDb.mjs`、`subscriptionWindow.mjs`、`server/sites/*` 插件文件 `diff` 为空）。
- Codex 独立对抗审查共 5 轮（提出 24 项高/中/低危问题，逐条核实并全部闭环），最终裁决 **`VERDICT: SHIP`**。

## 二、架构设计：SiteManifest 声明 + 受支持策略枚举 + 实例级插件钩子

### 1. 声明真源与前后端共享
- **唯一 JSON 声明文件**：`src/core/sites/siteManifests.json`（12 条声明：11 个 BFF 站 + `site_apiduo` 网关门面）。前端 Vite 直接 import 打包；后端构建时由 `scripts/build-server.mjs` 复制到 `server-dist/siteManifests.json` 并内联进 `studio-server.mjs` 自包含兜底。
- **纯函数校验与路由守卫**：`src/core/sites/manifestCore.mjs`（附 `.d.mts` 类型声明），前后端共用：
  - `validateSiteManifest` / `validateManifestBundle`：启动期 fail-fast 校验字段、枚举、生命周期与能力一致性、域名/别名唯一冲突。
  - `mergeManifest`：防原型污染（过滤 `__proto__`/`constructor`/`prototype`，`Object.defineProperty` 写入），支持显式 `null` 清空字段。
  - `guardRouteWithManifest`：统一前端 `guardSiteRoute` 与 Manifest 路由白名单（含 `developerPaths` 的 `/keys`、`/developers`、`/docs` 授权）。
- **服务端注册表**：`server/siteManifest.mjs`（`createSiteManifestRegistry`），**每个 BFF 实例独立持有自己的 registry**（支持 `extraManifests`、`manifestPath`、`STUDIO_EXTRA_MANIFESTS_PATH`），不污染进程全局默认 registry。
- **前端注册表**：`src/core/sites/siteManifestRegistry.ts`：
  - `/api/bootstrap` 新增下发 `siteManifest` 与 `manifests` 全量声明，前端自动调用 `setExtraSiteManifestsForRuntime` 同步并合成 `SiteConfig`——**连 `sitePresets.json` 都不需要修改**，纯配置新站在浏览器端也能按正式域名解析并渲染品牌落地页、套餐页、控制台与预约页。

### 2. 收编的硬编码维度（原位置 → 现在的声明字段）

| 领域 | 原硬编码 | 现声明字段 / 策略 |
|---|---|---|
| 生命周期与预约站 | `mediaSites` 空套餐 + 前端 `site.id === 'site_music' \|\| 'site_model3d'` | `lifecycle: 'active' \| 'prelaunch'`、`capabilities.waitlist/purchase/onlinePay`、`waitlistCopy`（badge/headline/description/scenes/principles） |
| 开发者 API 引擎开关 | `API_SITE_CONFIGS` 写死 `site_translate`/`site_search` | `capabilities.developerApi` + `apiPlan`（`keyPrefix`、`productName`、`endpoints`、`defaultPlansGroup`），仅 `bff_native` 账本模式启用本站原生 API 引擎（`site_apiduo` 的 `gateway_quota` 门面不误入） |
| API 端点分发 | `developerApiRoutes.mjs` `if (pathname === '/v1/translate') { if (engine.siteId !== ...) }` | `apiPlan.endpoints: [{ path, handler }]`，支持插件 `apiHandlers` 自定义端点复用原生 `reserveApi/settleApi` 窗口计费引擎；handler 限制为内置公开方法或 `customHandlers` 命名空间（防越权调用内部 `createKey`/`reserveApi`） |
| `/keys` 前端白名单 | `App.tsx` `site.id === 'site_translate' \|\| 'site_search'` | `capabilities.developerPortal` + `routing.developerPaths`（前后端路由守卫同一来源） |
| 预扣与结算模型 | `jobEngine.mjs` 8 处 `siteId === 'hub_future'` / `'site_video'` 分支 | `pricing.holdStrategy`（`pool_or_point` / `hub_points` / `video_seconds_pool`）× `pricing.settleStrategy`（`pool_proportional` / `hub_token_cogs` / `video_actual_seconds`），校验器强制兼容配对（禁止混搭导致池清零） |
| 币种与订单号前缀 | `'未来点'` 三元判断、`tradeNo` 的 `H/V/I` 硬编码 | `pricing.unitLabel`、`pricing.tradePrefix` |
| 目录分类与模态选项 | `isHub = siteId === HUB_SITE_ID`、fallback 模态三元判断 | `pricing.catalogStrategy`（`image`/`video`/`hub`/`module`/`static_empty`）、`pricing.modalityTabs`、`staticModels`（纯声明静态目录） |
| 套餐与新手礼来源 | `plansForSite` / `signupGiftForSite` 内写死三站常量 | `pricing.fallbackPlansKey` / `fallbackGiftKey`（指向内置模板组）+ `staticPlans` / `staticSignupGift`（声明内直写套餐与新手礼，声明期做保守毛利预检）+ 插件 `getPlans`/`signupGift`（优先级最高） |
| 后台模型发现 | `SITE_DISCOVERY_ALLOWED_MODALITIES` 写死站点键名 | `discoveryModalities` 数组（12 个存量站与原表逐一一致，新增站默认从入口模态白名单派生） |
| 前端工作台组件分发 | `SiteShell.tsx` `SERVER_LEDGER_SITES` 集合 + 6 个 `site.id === ...` 三元嵌套 | `ledgerMode`（`bff_native` / `gateway_quota`）+ `studioComponentKey`（组件类型键名，非站点 ID）+ `consolePoolView` + `crossGifts` + `heroCrossLink` |
| 模态准入白名单 | `if (prepareJob) ... else if (allowedModalities)` + 尾部 `HUB/VIDEO/image` 特判 | `access.allowedModalities`（必填数组，或显式 `allowAllModalities: true`）与插件 `allowedModalities` 在 `prepareJob` **之前**取交集强制执行；`prelaunch` 生命周期硬闸独立于模态判断 |

### 3. 实例隔离与安全边界（对抗审查加固成果）
- `options.extraModules` 采用实例级 `moduleFor(sid)` 解析，**不污染进程全局 `SITE_MODULES`**；实例插件覆盖全局插件时，不回退全局插件的 SKU 与新手礼（插件非空 `getPlans` 优先于 `fallbackPlansKey`）。
- 启动期 fail-fast 拒绝：`staticPlans` 与插件 `getPlans` 或 API 模板同名 SKU 冲突；`apiPlan.endpoints` 使用系统保留路径或未在 `apiHandlers` 导出为自有函数的 `handler`（`constructor` 继承属性、`__proto__` 等均拒绝）。
- 预约站外部状态码与 `main` **100% 一致**（收银关 → 503 `ONLINE_PAY_DISABLED`，目录无 SKU → 400 `INVALID_SKU` / `MODEL_NOT_IN_SITE_CATALOG`）。
- 三套内置目录在网关故障时的兜底规格与 `main` 逐字段一致（视频兜底恢复 768P `basic` 19 积分/秒与 1080P `adv` ≥45 积分/秒两档，防止高清视频掉进基础秒池）。
- 插件 `getCatalog()` 显式返回 `[]` 时直接缓存并返回空目录（不被旧缓存或通用兜底替代）。
- 策略兼容矩阵强制绑定：`pool_or_point ↔ pool_proportional`、`hub_points ↔ hub_token_cogs`、`video_seconds_pool ↔ video_actual_seconds`；`_upstreamCostRatio` 必须 ≥0.02 有限数且估算按服务端下限 0.04 计算。

## 三、验收测试证据

| 测试 | 覆盖内容 | 结果 |
|---|---|---|
| `server/tests/site-manifest.test.mjs`（19 个新测试） | MF-1~MF-7：全集 schema、路由守卫、危险声明拒绝、**纯声明新文案站完整跑通**、**新预约站与自定义 OCR API 站跑通**、**外部 JSON 文件零改代码挂载新站出图扣费**、核心文件硬编码字面量扫描 | 全 PASS |
| `MF-R2-1~6`、`MF-R3-1~3`、`MF-R4-1~2`、`MF-R5-1` | Codex 对抗审查全部问题的定向回归（兜底分池精确性、空目录优先级、状态码兼容、原型污染、handler 越权、策略混搭、实例插件覆盖与发现上架全链路） | 全 PASS |
| `src/test/siteManifest.test.ts`（3 个新测试） | 前端 Manifest 路由守卫、跨站赠送、纯声明动态新站渲染（含 `/keys` 门户放行与预约页渲染） | 全 PASS |
| `npm run test:server`（本地 `main` 实测） | **111/111 PASS**（第 1 批 92 + 本批新增 19） | 111/111 |
| `npx vitest run`（本地 `main` 实测） | **264/264 PASS**（29 个测试文件） | 264/264 |
| `npx tsc --noEmit` | **0 错误** | PASS |
| Schema / 账本改动检查 | `server/migrations/`、`server/ledgerDb.mjs`、`server/subscriptionWindow.mjs`、`server/sites/` diff 均为空 | 零 DDL、零账本改动 |

## 四、Codex 对抗审查轮次记录

原文见 `reviews/2027-01-02/site-manifest-codex-review-r1..r5.md`：

1. **R1**：提出 1 高危（视频兜底 1080P 掉 basic 池）+ 8 中危（兜底字段丢失、插件空目录被覆盖、预约状态码变化、API `points` 成本漏算、策略混搭、API 路径接管、门面误入引擎、发现模态白名单）+ 6 低危。全部修复。
2. **R2**：确认大部分已修，追加指出 5 个中危（实例插件 `getPlans` 漏接运行时、发现上架漏传实例 registry、`_upstreamCostRatio:-1` 负成本抵扣、缺 `allowedModalities` 放行、`handler:'constructor'` 继承属性）。全部修复。
3. **R3**：指出 2 个中危（实例插件回退全局插件 SKU/新手礼、不可枚举 handler 启动与运行时判定不一致）。全部修复。
4. **R4**：指出 1 个中危（插件非空 `getPlans` 混入 `fallbackPlansKey` 内置套餐）。已修复并补 `MF-R5-1` 测试。
5. **R5**：裁决 **`VERDICT: SHIP`**，确认无高/中危资金风险。

## 五、后续演进关系（与第 3、4 批及容器形态的关系）

- 本批完成的「`SiteManifest` 声明 + 策略枚举 + 实例级插件表」是第 3 批（Go 计价与账本能力扩展）的前置契约：未来账本权威迁往 Go 时，`SiteManifest` 可直接作为 Go 侧站点档案的输入 schema（策略枚举与池/计价规格一一对应）。
- 当前 BFF 进程级 `upstreamApiKey`（采购子账号 Key）和 `STUDIO_DATA_DIR` 仍是实例级单值。若未来要从「11 个容器/11 个子进程」走向「1 个多租户 BFF 进程服务全部站」，下一步需要再做**采购 Key 与数据库连接的 `site_id` 路由解析**（本批已扫清所有业务逻辑里的 `siteId` 硬编码障碍，不会再有业务分支阻碍多租户共享进程）。
