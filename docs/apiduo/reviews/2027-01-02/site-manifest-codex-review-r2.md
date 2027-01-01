VERDICT: FIX_REQUIRED

- **中危｜插件套餐在运行时丢失（`server/studioServer.mjs:149`）**。仅通过 `options.extraModules` 注册插件，并由 `getPlans()` 提供唯一 SKU 时，启动校验通过，但 `GET /api/plans` 和 `POST /api/pay/order` 的套餐来源仍走全局 `plansForSiteExt`。开启支付后，已登录用户购买该 SKU 会收到 `INVALID_SKU`。让运行时套餐解析和启动校验共用实例级模块查找。
- **中危｜实例新增站能发现模型，却无法上架（`server/studioServer.mjs:429`）**。通过 `extraManifests` 新增站点后，后台发现列表使用实例 registry，提交上架校验时却未将它传给 `synthesizeModelInfoForSite`。默认 registry 查不到该站，合成阶段会拒绝已发现的模型。给校验回调传入同一个实例 registry，并覆盖从发现到上架的回归测试。
- **中危｜API 静态套餐仍可绕过成本检查（`src/core/sites/manifestCore.mjs:157`）**。声明售价 `1` 元、发放 `1_000_000` 积分的 API 套餐，并设置 `_upstreamCostRatio: -1`，成本估算会变为负数，启动校验放行。对成本率做有限正数校验，并由服务端给出保守下限。
- **中危｜生成模态限制可因配置缺项而失效（`src/core/sites/manifestCore.mjs:121`）**。`access: { allowAllModalities: false }` 能通过校验。无插件白名单的站点若有多模态目录，`POST /api/jobs` 命中目录模型后会跳过模态限制，因为 `checkModalities` 只处理数组。要求未显式开启全模态的站点提供 `allowedModalities` 数组。
- **中危｜API handler 启动校验与运行时注册不一致（`server/studioServer.mjs:213`）**。声明 `/v1/custom` 的 handler 为 `constructor` 时，启动校验会把继承的 `Object` 构造函数当成已注册处理器，运行时注册却过滤该名称，持有效 Key 请求该端点会返回 `501 ENDPOINT_HANDLER_NOT_IMPLEMENTED`。让启动校验与运行时注册共用自有属性和保留名称检查。