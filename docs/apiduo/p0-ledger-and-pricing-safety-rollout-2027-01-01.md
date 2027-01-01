# P0 账务与计费安全修复上线报告（BFF 11 站 + 网关 `0.0.483`）

- **上线日期**：2027-01-01
- **最终线上版本**：
  - **11 个网页工作台 BFF**（`image/future/video/translate/search/write/marketing/canvas/audio/music/3d.apiduo.cn`）：全部运行统一构建 commit **`25c945f73735eb1812708ad5d7bd0980ca6659ee`**（本地仓库 `/Users/macstudio/Desktop/wb/apiduo-studio` 的 `main`），容器 `/healthz` 返回 `build="25c945f7..."`、`schemaVersion="22t-core-1"`，`healthy` 全部通过。
  - **网关 `apiduo.cn`**：运行官方 CI 发布镜像 **`ghcr.io/apiduo/apiduo:0.0.483`**（合并提交 `f76d3d6aa` 起构建，完整包含 `0.0.481` 与后续 `ModelPriceNotConfigured` 修正），`/opt/apiduo-cn/.env` 已固化 `APIDUO_IMAGE_TAG=0.0.483`，preflight `LOG_READY_OK`。
- **变更约束遵守情况**：
  - BFF：**零 DDL 结构破坏**（未 `DROP` 任何列/表，未引入任何新订单状态枚举或新存储编码格式），旧表结构完全保留，回滚镜像不会因 schema 或数据编码崩溃。卡密主键 `redeem_codes.code` 保持明文查询存储（与回滚版 100% 兼容），仅从幂等键与接口响应中彻底剔除明文。
  - 网关：**不碰 Gate Lua、不改 Gate 锁/结算意图时序、不改 `coding_*` 错误码不被 remap 改写红线、不改 reservation 索引**。合并预算增量认账通过 `markercheck`（遗留欠账 0 文件 / 0 行）。

---

## 一、已修复的问题与根因（全部经对抗审查验证）

### A. BFF 工作台（`apiduo-studio`）

1. **同步 API 伪任务重启重放上游采购**（原 P0 之首）：
   - 改动：`apiPlanEngine.mjs` 不再往 `jobs` 表插入 `api_sync` 伪任务行；`job_batches` 继续作为冻结（Hold）载体写入，并在 `settleApi` 同一事务内通过 `markBatchTerminal` 一次性写入终态（`done`/`error`）、`delivered_count`、`settled_at` 与实际扣减退款明细 `result_json`。
   - 防护：`jobEngine.mjs` 的 `recoverUnfinished` 和 `cancelJob` 永久排除/拒绝 `api_sync`；`studioServer.mjs` 的网页任务列表和 `/api/admin/stats` 的 `jobs` 统计同步排除伪任务；`/api/jobs` 拒绝前端伪造 `toolKey='api_sync'`（保留值保护）。
   - **启动与周期孤儿对账**：`finalizeOrphanApiBatches` 启动时执行一次，并每 5 分钟周期运行（`unref` 定时器），只处理**超过 25 分钟租约**的 `running` API 记录/残留旧 `api_sync` 任务（25 分钟 > 50 段批量翻译最坏约 19 分钟执行时长，绝不误杀健康重叠进程刚发起的请求），采用预分块 O(N) 批量查询；**已结算批次绝不重复释放**，未结算批次 100% 释放冻结且**绝不重新 POST 上游**。非 API 站无 `api_request_logs` 表也能安全运行。
2. **释放冻结后额度卡在 `exhausted` 永久不可用**：
   - `settleBatch` 状态规则改为：`revoked` 优先保留 → 过期判 `expired` → 剩余可用 `<= 0` 判 `exhausted` → 否则恢复为 `'active'`。启动时执行一次性幂等修复 SQL 把存量误标 `exhausted` 的可用批次恢复为 `active`。
   - 所有选池/汇总查询（FEFO、积分、`getSummary`、视频池、后台 `poolAvailability`）补上 `AND (expires_at IS NULL OR expires_at > ?)`，不再选中未被 sweep 的过期 `active` 批次。
3. **翻译/搜索多订阅滚动窗口互相串算与退款冲正时间错位**：
   - 窗口统计改为 `computeWindowStatsForSub` 按 `sub_id` + 各自 `window_short_seconds`/`window_long_seconds` 独立计算；选池循环中每个候选订阅只比它自己的窗口用量与上限。面板返回每个订阅自身的 `windowShortUsed`/`windowLongUsed`/`windowShortRemaining` 等字段，主视图 `window` 取 FEFO 主订阅（最早到期且有余额）的真实窗口。
   - 退款负数行 `created_at` 写**原准入时刻**，使正负同步滑出窗口；启动时一次性幂等 UPDATE 将历史 `:refund` 负数行时间也对齐到原请求时间（带 `EXISTS` 保护不写 NULL）。
   - `Retry-After` 改为按各时间戳净额累计计算滑出时间，长窗超限返回长窗秒数、多订阅取最早可准入订阅的时间；单请求超过窗口硬上限仍保持既有 `429 WINDOW_QUOTA_EXCEEDED` 契约。
4. **加量包续购合并过期额度 / 合并赠送批次**：
   - 加量包合并只选 `grant_type = 'paid_point'` 且未过期的批次；首充赠送批次（`bonus_point`）独立保留自己的有效期不被拉长。`allowOverflow=false` 保持原有禁止接力契约。
5. **首充活动防刷与兼容（完全跨版本安全）**：
   - 超过 30 分钟的僵尸 pending 订单不再阻塞首充资格（靠 `created_at > now - 30min` 时间窗判断，不引入 `'closed'` 状态值，迟到回调在回滚后也能正常入账）。
   - **API 套餐首充加赠直接烘焙进 `apiPlanSnapshot.points`**（`points = 主积分 + 首充加赠积分`），任何版本（含回滚旧镜像）回调都按原逻辑直接发放到订阅池，100% 可消费、零字段解析。
   - **原子认领前置**：`completeOnlinePaymentOrder` 在 CAS `pending → paid` 成功后、调用发放 Hook 前原子 `INSERT OR IGNORE` 到 `site_ops_gift_flags`；若未抢到首充资格（多笔超 30 分钟 pending 订单都付款或重放），从发放快照中扣减首充加赠字段（或过滤 `firstPurchase: true` 赠送项），确保首充加赠全局**只发一次**，本金照常入账。百分比首充对 API 套餐按 `p.points` 计算，`firstPurchaseApplied` 只在真实产生赠送时置真。
6. **卡密明文不泄露 + 跨版本回滚无损**：
   - `redeem_codes.code` 保持明文主键查询（旧镜像回滚后仍可查询未用卡密），但订单 `idempotency_key`、`userMarkerKey` 改用卡密的 SHA-256 短哈希（查询时同时兼容历史明文标记）；`used_count` 用带 `status='active' AND used_count < max_uses` 的原子 CAS 更新防超发；重复兑换在 CAS 前抛业务 `409 CODE_ALREADY_REDEEMED_BY_USER`（不撞 SQLite UNIQUE 500）。
   - `/api/plans/redeem` 返回剔除 `idempotency_key`/`payment_payload_json`/`provider_trade_no` 并保留原 snake_case 与 camelCase 兼容字段；`/api/ledger/summary` 的 `getOrders` 只查安全字段列表。
7. **发布漂移可观测与 `healthz` 版本号**：
   - `scripts/build-server.mjs` 自动生成 `server-dist/build-info.json`（写入 git commit SHA），容器内 `/healthz` 直接读取该文件返回 `build`（无需环境变量，镜像自包含）与 `schemaVersion`、`modules`，锁站模式返回 `lockSiteId`。
   - **已修复现场部署漂移**：此前 9 站容器虽然重建过，但镜像里 `server-dist` 还是 10:24 旧代码（缺 `pool_group`）。本次 11 站全部同步上传最新 `server-dist/` 与 `dist/` 并构建运行，`11/11` 站 SQLite `quota_grants` 均已具备 `pool_group` 列，容器 `build` 全部一致为 `25c945f...`，各站采购子账号 Key 绑定核对无误（uid 262741–262751）。

### B. 网关（Coding Plan / WorkBuddy 积分池，版本 `0.0.483`）

1. **积分池缺费率 fail-closed 且返回非重试 4xx**：
   - `service/apiduo_site_pricing.go` 的 `ApplySiteCreditBillingForRequest` 对 token 计费请求严格使用**所选池自己的冻结费率**生成快照，费率表为空或该模型无费率返回 `-1` 拒绝预扣（绝不静默按目录美元价扣积分池，也绝不借用另一池的费率）。
   - `service/billing.go` 的负预扣值保护分支错误码改为网关原生 `ErrorCodeModelPriceNotConfigured`（`quota_saturation_test.go` 同步更新断言并认账 markercheck 预算），避免被 remap-hardening 目录改写成可重试的 500 `internal_error`。
   - 席位/团队绑定订阅不跨池切换但同样执行自身费率校验；目录 `UsePrice=true` 或已有 `EstimatedBillingUnit='request'` 的按次计费请求、图片/异步任务请求保留原按次计价（不被误伤，且图片请求保持优先扣月付订阅池的既定契约）。
2. **逐池独立估值精确选池，消除费率拼盘错扣**：
   - 之前系统用统一估值比较各池余额、用合并费率对象兜底，可能导致「月付池 20 积分够付却被按加量包 40 积分估值跳过」或「DB 查询失败时拿多个池拼起来的费率对象扣单一池」。
   - 现改为：`loadActivePersonalPools` 显式区分查询错误（出错直接返回 `-1` 拒绝）与空结果；按 `subscription → yearly → topup` + FEFO 排序后，**逐个候选池用其自身的 `BuildSiteCreditBillingSnapshot` 计算预估额度并判断余额是否覆盖**；解析目标 `target_id` 时严格区分精确 TargetID、通配匹配与 Alias 别名优先级，消除别名与目标名撞车错价；选池后把 `OriginModelName`/`BillingModelName` 固定为该池对应的精确 target，保证预扣、路由、结算 1:1 一致。所有池余额耗尽时保留真实池行交 Gate 返回原生额度耗尽错误码（不混作价格错误）。
3. **池类型回退与调池审计修正**：
   - `PoolKindOfSubscription` 缺 `pool_meta` 行时查出真实订阅行的 `site_key`/`plan_id` 再回退（不再构造空 `SiteKey` 假对象导致全部误判为 `topup`）；新增事务内连接复用的 `poolKindOfSubscriptionTx` 供 `AdjustSitePoolQuota` 使用（避免在锁内通过全局 `DB` 另开连接导致单连接自锁）。
   - `AdjustSitePoolQuota` 强制要求非空 `idempotency_key`（防重凭据不可为空）；审计字段 `DeltaQuota` 记录**真实变动量** `newTotal - sub.AmountTotal`（当扣减被下限 1 哨兵钳制时审计数字与实际余额变动一致）。

---

## 二、复审与测试证据

- **异构对抗复审**：经过 Codex 独立会话两轮深度审查（第一轮 24 项、第二轮 18 项，逐条回代码甄别真伪后修复；第三轮 Codex 触发账号额度上限，按规则不重试，转用非流式 `claude-fable-5` 完成终审，发现并修复「多笔超 30 分钟 pending 首充单均支付导致重复加赠」等最后问题）。
- **本地自动化测试**：
  - BFF：`npm run test:server` **58/58 通过**（原 51 个测试文件零修改 + 新增 `server/tests/p0-ledger-safety.test.mjs` 7 个 E2E 测试，覆盖伪任务隔离、多订阅确定性窗口隔离、跨版本卡密无明文泄露、锁站 `healthz` 站点名、旧孤儿与重叠新请求区分回收、API 首充入账与成本统计、多笔超时 pending 首充只发一次）；前端 `vitest` **261/261 通过**、`tsc --noEmit` 0 错。
  - 网关：新增 `model/apiduo_site_pool_safety_test.go`、`service/apiduo_site_pricing_safety_test.go`；`service`/`model` 相关 Gate 与计费测试全 PASS、`-race` 通过、`TestRelaySQLBudget`/`TestTaskLogFilter` 通过、`markercheck` 0 欠账。
- **线上真实环境 E2E 结果（网关 `0.0.483` + 11 站 `25c945f`）**：
  - 网关隔离测试池（已精确清理）：
    - 缺目标模型费率快照：`HTTP 404 model_not_found`（日志内部原因明确记录 `site credit pricing not configured or pre-consume quota negative: -1`，非上游映射拦截），**积分池 `amount_used` 变化为 0（零扣费）**；
    - 配置正常费率快照：真实调用模型返回 `HTTP 200` 译文回复，按快照扣费正常（两次测试分别扣 28 / 749 quota 与实际输出 token 成正比）。
  - BFF 翻译站线上全链路（测试后已清理，残留 `users=0 orders=0 api_batches=0`）：
    - 发卡 → 兑换（返回 200 且不泄露卡密）→ 二次兑换返回 `409` → 数据库所有 `idempotency_key` 不含明文卡密；
    - 卡密购买 API 订阅 `tr_sub_29` → 创建 `sk-tr-*` Key → 调用 `POST /v1/translate` 返回 200 英文译文（`"The sun is shining brightly today, perfect for going out for a walk."`）；
    - 结算后 `jobs` 表 `api_sync` 伪任务数为 **0**、未终结 API 批次为 **0**、`amount_held` 冻结为 **0**；
    - **执行 `docker restart apiduo-translate-studio` 真实重启容器后**，`healthz.build = 25c945f...`、`amount_held = 0`、未终结批次 = **0**、伪任务 = **0**（0 重放验证通过）。

## 三、运维留档与回滚信息

- BFF 上线前全量 SQLite 与代码备份位于 `ai-prod:/opt/studio-ops/backups/pre-p0-ledger-20270101-165654` 与 `.../pre-p0-ledger-20270101-165723`（含 11 站 `.sqlite` 一致性备份和原 `dist/`、`server-dist/`）。
- 网关上线前执行了官方 `backup-cn.sh`（31MB MySQL/CH 备份），带锁 `deploy-apiduo-cn.sh` 完成部署。
- 临时 worktree `/Users/macstudio/WorkBuddy/apiduo-p0fix` 与 `/Users/macstudio/WorkBuddy/apiduo-studio-p0fix` 已清理；对应分支保留在本地 git（远端 `origin/main` 已含网关全部提交）。
