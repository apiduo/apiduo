# 翻译 API 与搜索 API：Coding Plan 式订阅与接口接入指南

> 适用站点：`https://translate.apiduo.cn`（译桥 API）与 `https://search.apiduo.cn`（洞见 API）。  
> 两站按 Coding Plan 机制售卖 **API 订阅 Plan + 加量包**，同时保留在线网页 Playground 与原有网页字符池/次数池月卡双轨运营。

## 一、产品定位与双轨架构

翻译和搜索的核心交付物是**开发者可直接调用的 API**，网页工作台承担在线试用（Playground）角色：

- **双轨套餐并存（默认 Tab 为 API 订阅 Plan）**：
  1. **API 订阅 Plan（订阅池）**：按月售卖，给「月度积分额度 + 5h 滚动短窗 + 7d 滚动长窗 + RPM + 并发上限 + 购买快照」；
  2. **加量包（加量包池）**：豁免 5h/7d 滚动窗口，多次购买合并到同一池并顺延有效期；
  3. **原网页月卡 / 积分包**：继续保留在套餐页，按原生源字符池或次数池发放，供习惯按量购买额度包的用户使用。
- **一套账本、池隔离**：订阅积分、加量包积分、新手赠送积分都写入本站原生 `quota_grants` / `ledger_entries` 积分账本，通过 `pool_group` 字段区分（`sub:<orderId>` = 订阅池、`topup` = 加量包池、`''` = 赠送/通用积分池）。网页 Playground 与 API 调用扣同一个积分余额，分站利润报表无需改动即可核算收入、COGS 与礼包补贴。
- **账本严格独立**：两站各有独立容器、独立 SQLite、独立 `STUDIO_ADMIN_TOKEN` 和独立采购子账号（`studio_tr_prod` / `studio_sch_prod`）。API Key 也是本站专属、绝不跨站通用。

## 二、Coding Plan 准入与结算规则

| 机制 | 规则说明 | 开发者侧表现 |
|---|---|---|
| **专用 API Key** | 翻译站前缀 `sk-tr-`、搜索站前缀 `sk-sr-`。服务端仅存 SHA-256 哈希，明文仅在创建响应中返回一次 | 请求头 `Authorization: Bearer <key>` 或 `X-API-Key` |
| **跨站隔离** | Key 与 `site_id` 强绑定，拿翻译 Key 调搜索（或反之）一律拒绝 | HTTP 401 `INVALID_API_KEY` |
| **限流闸门** | 用户名下全部 Key 合计计算 60s 滑动 RPM 与并发请求数（取自套餐购买快照的最大限额） | 超限 HTTP 429 `RATE_LIMIT_RPM` / `CONCURRENCY_LIMIT`，带 `Retry-After` 头 |
| **选池顺序** | 1. 优先选「月剩余充足 且 5h/7d 窗口充足」的订阅池（按到期时间 FEFO 先进先出）；<br>2. 若订阅窗口或月额度不足且 `allowOverflow=true`，自动整体接力加量包池；<br>3. 若套餐 `allowOverflow=false` 且无订阅可用，不自动动加量包 | 响应 `usage.pool_used` 标明本次实际扣了 `subscription` / `topup` / `gift` 哪个池 |
| **窗口拦截** | 预扣即计入滚动窗口（防止高并发穿透窗口），单笔请求所需积分超过窗口剩余额度时直接拦截 | HTTP 429 `WINDOW_QUOTA_EXCEEDED` + `Retry-After`（下次最早窗口记录滑出的秒数） |
| **预扣与多退少补** | 翻译按源字符数×1.15 上界预扣积分，交付后按实际源字符数×模型当前热配单价结算；多余冻结即时释放 | 响应 `usage` 返回 `points_charged`（实扣）与 `points_refunded`（退回） |
| **失败全额退** | 上游报错、超时或空结果时，冻结积分 100% 原池退回，且同步冲正窗口用量（负数抵消记录） | HTTP 502/504 + 中文可读原因，额度与窗口用量零损失 |
| **购买快照** | 购买订阅时的积分总额、窗口额度、RPM、并发、有效期固化到 `api_subscriptions` 快照 | 后台改价/改窗口只影响新订单，不影响已购订阅 |
| **幂等防重** | 支持请求头 `Idempotency-Key`（按用户隔离），防止客户端重试导致重复执行和重复扣费 | 重复提交返回 409 `DUPLICATE_REQUEST` |

## 三、接口契约

### 1. `POST https://translate.apiduo.cn/v1/translate`
请求体 JSON：
- `text`（string）或 `texts`（string[]，1–50 段）二选一；
- `target_lang`（string，默认 `"英文"`）；
- `format`（可选）：`general` / `academic` / `legal` / `ecommerce`（对应服务端白名单术语/文风提示词模板，防注入）；
- `glossary`（可选 string，术语约定）；
- `model`（可选 string）：模型 id 或 modelKey（见 `GET /v1/models`），默认本站首个上架翻译模型。

响应核心字段：
- `data`：`[{ text: "<译文>", translated_text: "<译文>", target_lang }]`（批量时按原数组顺序返回）；
- `usage`：`{ source_chars, points_charged, points_refunded, pool_used }`；
- `request_id`：本次调用的唯一追溯 ID。

### 2. `POST https://search.apiduo.cn/v1/search`
请求体 JSON：
- `query`（string，必填，≤1000 字）；
- `type`（string，默认 `"standard"`）：`standard` 返回搜索结果列表；`answer` 返回 AI 带来源引用快答；
- `count`（number，1–20，默认 8）。

### 3. 辅助端点
- `GET /v1/models`：**免 Key** 查询当前上架模型与各模型积分单价（实时反映本站热配改价）；
- `GET /v1/balance`：返回 `total_available_points`、`subscription_points`、`topup_points` 和窗口用量；
- `GET /v1/usage`：返回详细订阅列表、窗口配额与用量。

### 4. 网页控制台接口（Cookie 鉴权）
- `GET /api/developer/overview`：密钥列表、用量概览、最近 50 条调用日志一站拉取；
- `POST /api/developer/keys`：`{ "name": "后端生产" }` 创建 Key（响应 `plaintext` 只返回这一次）；
- `POST /api/developer/keys/:id`：`{ "action": "disable" | "enable" }` 启停；
- `DELETE /api/developer/keys/:id`：删除 Key；
- `GET /api/developer/logs`：调用明细。

## 四、前端页面入口

- `/developers` 或 `/docs`：API 文档页（cURL / Python / Node.js 示例、参数表、配额与错误码说明、在线 API 调试器）；
- `/keys`：API 密钥管理、订阅池/加量包池/窗口用量概览、调用日志；
- 顶栏右侧常驻「开发者 API」按钮直达文档页；
- 其它 9 个非 API 独立站的 `/keys` 继续按原有 `guardSiteRoute` 红线拦截重定向，不受影响。

## 五、运营配置（`/admin` 与 `/api/admin/site-config` 同源）

- `/api/plans` 默认 `pass` Tab 展示 `tr_sub_29`（¥29）、`tr_sub_89`（¥89）、`tr_sub_199`（¥199），`points` Tab 展示加量包（¥19 / ¥49）；搜索站对应 `sr_sub_29`（¥29）、`sr_sub_79`（¥79）、`sr_sub_199`（¥199）。
- 在 `/admin` →「套餐与定价」中可独立修改：售价、划线原价、上下架、**套餐总积分（`points`）、5h 窗口积分上限（`windowShortCredits`）、7d 窗口积分上限（`windowLongCredits`）、RPM（`rpmLimit`）、并发上限（`concurrencyLimit`）、是否允许接力加量包（`allowOverflow`）**。
- 在「模型上下架与单价」中修改模型积分单价，API 扣费点数会**实时同步按新单价计算**。
- 卡密售卖同样支持 API 套餐（发卡时固化 `apiPlanSnapshot`，兑换后积分直接进订阅池或合并加量包池）。

## 六、文件与部署说明

- 核心引擎：`server/apiPlanEngine.mjs`
- 路由分发：`server/developerApiRoutes.mjs`（公开 `/v1/*` 挂在 `http.createServer` 入口、`/api/developer/*` 挂在 `handleApi`）
- 账本改动：`server/ledgerDb.mjs`（新增 `quota_grants.pool_group` 列、`estimateAndHoldBatch.creditGrantFilter` 选池过滤、`entitlementHooks` 事务内统一入账钩子）
- 前端：`src/components/DeveloperPortalPage.tsx`、`src/App.tsx`、`src/components/SiteShell.tsx`
- 单元测试：`server/tests/developer-api.test.mjs`
- 只更新翻译站和搜索站时使用单站 compose `build` + `up -d --no-deps`（不动其它 9 站、不动 `.env` 与独立采购子账号 Key、不动网关 `apiduo-cn`）。

## 附：后台开关 5 小时 / 7 天窗口频控（无需改代码）

在 `/admin` →「套餐与定价」页签中，每个 API 订阅套餐卡片下方提供：

1. **「启用 5 小时窗口频控」复选开关**：
   - 默认勾选（开启 5h 频控）；**取消勾选即关闭 5 小时窗口频控**（底层 `windowShortCredits=0`），只保留月度总额度约束；
   - 「启用 7 天窗口频控」同理可独立开关；两者都关闭后前台卡片自动显示「不限滚动窗口（仅月度总额度）」并清理描述里的旧 5h 数字，避免误导；
   - `RPM 每分钟上限` 与 `并发数上限` 独立配置（填 `0` 即不限），与 5h/7d 窗口互不干扰。
2. **存量订阅同步选项**：默认只对新购订单生效（保护已购快照）；如需让**已购买该套餐的活跃用户**也立即取消 5h 频控，勾选底部的「同时把本次修改的窗口/RPM/并发配置应用到已购买的存量活跃订阅」再保存即可。

纯接口调用方式（带本站 `STUDIO_ADMIN_TOKEN`）：
- 只对新购生效：`PATCH/PUT /api/admin/site-config`，body `{ "patch": { "plans": { "tr_sub_29": { "windowShortCredits": 0 } } }, "expected_revision": N }`
- 同时应用到存量订阅：同上，额外加 `"syncExistingSubLimits": true`。
