# P1 表结构 Expand、分钟桶与逐笔采购对账上线报告（2027-01-01）

> 依据：`docs/apiduo/table-schema-generality-review-2027-01-01.md` 第八章 P1 路线图（第 1–7、9 项）。
> 结论：**BFF 侧 8 项 P1 改造全部落地并上线至 11 站**，线上 11 站全部运行提交 `bc05d791fe05ea5279290a7817c2ba718e7f21fd`（本地 `main` 合并提交 `8d2c46b`），`PRAGMA user_version = 7`、`schema_migrations` 7 行完整、`integrity_check = ok`、锁站身份绑定 `site_instance_meta` 全部正确，跨版本回滚（N → N-1 → N）实测无损。
> **网关侧 P1 第 8 项（`pool_kind`/`window_mode` 上主表）本轮刻意未并行改代码**：并行发版会话持续改动同一积分池计费热路径并在一小时内多次发版（本时段网关已达 `0.0.484`）；同时只读核查线上 `apiduo_cn.user_subscriptions` 仅 **4 行**（`site_key<>''` 为 **0 行**），既有 `idx_user_sub_active(user_id,status,end_time)` 已覆盖，`EXPLAIN` 走 `user_id` 索引无 filesort，当前无性能瓶颈证据。建议待积分池发版收敛后在独立窗口实施。

---

## 一、落地范围与关键设计（全部 Expand-only，零 DROP、零停写旧列）

### 1. 统一迁移框架 `server/migrations/`（P1 #1）
- 新增 `server/migrations/definitions.mjs`（`0001`–`0007` 不可变迁移定义）与 `server/migrations/runner.mjs`：
  - 建表优先 → 按 `PRAGMA table_info` 精准补增量列（**彻底替代 4 个业务模块里的 `try { ALTER TABLE } catch {}` 与散装 `CREATE TABLE`**）→ 建索引 → 同事务执行 `post(db)` 数据回填 → 写 `schema_migrations(module, version, name, checksum, compat_floor, app_build, applied_at)` 并同步 `PRAGMA user_version`。
  - **从 4 个业务文件删除了这些散装 DDL**：`ledgerDb.mjs`、`apiPlanEngine.mjs`（含启动全表 `UPDATE api_window_usage` 对齐 SQL，已移入 `0002` 的 `post`）、`siteConfigStore.mjs`、`studioServer.mjs`（`auth_sessions`）。
  - **统一建表**：所有站（含非 API 站）都建相同的 32 张表（11 站 SQLite 表数统一收敛到 32），新站不再按模块组合出不同 schema。
  - **fail-fast 启动检查**：
    1. 已执行迁移 `checksum` 被篡改 → `SCHEMA_CHECKSUM_MISMATCH` 拒绝启动；
    2. 数据库 `max(version) >` 当前代码最高迁移版本（拿旧代码去开新库）→ `SCHEMA_MIGRATION_TOO_NEW` 拒绝启动；
    3. `compat_floor >` 当前代码版本（非兼容回滚）→ `SCHEMA_COMPAT_FLOOR_EXCEEDED` 拒绝启动（P1 全程 `compat_floor=1`，保证 N-1 可回滚）；
    4. 库身份绑定：`site_instance_meta(bound_site_id, bound_mode)` 首次启动写入 `STUDIO_LOCK_SITE_ID`，后续进程携带不同 `lockSiteId` 打开同一 SQLite 立即抛 `STUDIO_SITE_DB_MISMATCH` 拒绝启动（防运维挂错数据卷串库；兼容 `sites` 表含 11 行预置目录的真实结构）；
    5. 热查询 `EXPLAIN QUERY PLAN` 断言（`verifyHotQueryPlans`）：6 条核心热 SQL 若缺索引或出现全表 `SCAN api_request_logs` / `SCAN api_window_usage` 立即拒绝启动。

### 2. API 热路径索引与 `INDEXED BY` 配对（P1 #2）
- 迁移 `0002` 新增索引：
  - `idx_api_logs_rpm_v2(site_id, user_id, created_at)`、`idx_api_logs_recent_v2(site_id, user_id, id DESC)`、`idx_api_logs_running_v2(site_id, user_id, created_at) WHERE status='running'`、`idx_api_logs_key_v2(key_id, site_id, user_id, id DESC)`、`idx_jobs_active_v2(created_at) WHERE status IN ('queued','running')`；
  - **压测后额外补的 2 个关键部分索引**（评审报告漏掉）：`idx_api_win_sub_short_time(sub_id, created_at) WHERE window_type='short'` 与 `idx_api_win_sub_long_time(sub_id, created_at) WHERE window_type='long'`。
- **为什么必须补这 2 个索引**：20 万行多用户倾斜实测，报告列的 5 个索引完全没覆盖 `api_window_usage`（窗口 SUM 依旧 7.8ms 全表/宽索引扫）；加部分索引并配 `INDEXED BY`（**SQL 内插字面量 `'short'`/`'long'`**，不能用 `?` 绑定否则 SQLite 无法证明部分索引谓词满足而报 `no query solution`）后 planner 100% 命中。
- `apiPlanEngine.mjs` 固定 5 条热查询（RPM COUNT、RPM MIN、并发 COUNT、最近 20 条用户记录、最近 20 条 Key 记录）已加 `INDEXED BY`；`ledgerDb.mjs` 增加 `stmt` 语句缓存（上限 1024 条），消除每次请求重复 `db.prepare` 编译开销。

### 3. 分钟桶 `api_window_buckets` 影子双写与精确毫秒窗口（P1 #4）
- 迁移 `0004` 建 `api_window_buckets(sub_id, bucket_ms, amount, PRIMARY KEY(sub_id, bucket_ms)) WITHOUT ROWID`，并从 `api_window_usage WHERE window_type='short'` 回填历史桶（**关键防翻倍修正**：每笔准入在 `api_window_usage` 写 short/long 两行，但桶只存一份额度序列供长短两窗共用，所以只取 `'short'` 行聚合；增量写入 `mirror.recordApiWindowRow` 也只在 `windowType==='short'` 时累加桶）。
- **读路径**：`windowUsageAndRetry` 用 `mirror.windowStatsPrecise`（左边界段精查 + 完整分钟桶求和 + 右未完成分钟段精查，三段严格互斥覆盖 `(cutoff, now]`，与旧逐行 `SUM` 数学严格等价）；`rows` 采用**惰性 getter**（`mirror.windowRetryRows` 走部分覆盖索引逐时刻 `GROUP BY`），仅在窗口打满需要算 429 `Retry-After` 时冷路径精查一次，因此 `used` 和 `Retry-After` **100% 与旧逐行算法严格一致**。
- **双写与回滚**：`api_window_usage` 继续双写（回滚 N-1 后旧代码读旧表零漏算）；`api_request_logs` 双写 `entitlement_id`、`window_bucket_ms`、`window_amount`（结算后更新为实扣 `charged`）、`lease_until`（请求执行中 `created_at + 180s`，结算/孤儿回收置 NULL）。并发准入保持原 180s 口径不变。
- **后台自动影子比对**：每 5 分钟对所有出现在 `api_window_usage` 的 `sub_id` 执行 `compareWindowShadow`（长窗、短窗桶算净额 vs 旧表净额），结果写 `site_ops_kv['window_bucket_shadow_check']`（`checkedSubs`、`mismatches`）。

### 4. 统一权益与池分组镜像 `entitlements` + `grant_pools`（P1 #3）
- `entitlements`（迁移 `0003` 新增 `uq_ent_legacy(legacy_source, legacy_id)` 部分唯一索引与 `uq_ent_trade_no(order_trade_no)` 唯一索引）：
  - `api_subscriptions` 写入与热改同步时同事务 UPSERT 到 `entitlements`（`kind='api_plan'`, `window_mode='rolling'`, `legacy_source='api_subscriptions'`）；热改覆盖字段单独写 `effective_overrides_json`，不改原始购买快照 `plan_snapshot_json`。
  - `subscriptions`（网页月卡）写入时同步写入 `entitlements`（`kind='web_pass'`, `window_mode='exempt'`, `legacy_source='subscriptions'`）。旧表全部保留原逻辑读与写，回滚无损。
- `grant_pools` 与 `quota_grants.grant_pool_id` / `entitlement_id`：所有 `addGrant`/`issuePoolGrant` 自动创建/关联 `grant_pools`（`pool_kind` 按 `pool_group` 前缀及 `grant_type`/`source_type` 区分 subscription/topup/gift/general，不把 `pool_group=''` 一律当 gift），并把对应订阅权益 `entitlement_id` 写到 `quota_grants` 上。

### 5. 结构化冻结 `holds` 与 `hold_allocations`（P1 #5）
- 迁移 `0005` 建 `holds`（`UNIQUE(source_kind, source_id, batch_index)`，统一用 `source_kind='job'`, `source_id=jobId` 与 `job_batches.job_id` 1:1 对应）与 `hold_allocations`（`CHECK` 约束由代码保证 `reserved >= captured+released`，迁移回填存量在途未结算 `job_batches.alloc_json`）。
- `estimateAndHoldBatch` 在冻结事务内：① 配额扣减改为带余额与未过期守卫的条件 UPDATE（`WHERE ... amount_total - amount_used - amount_held >= take`，`changes !== 1` 抛 409 整批回滚）；② 同步写 `holds(status='reserved')` 与 `hold_allocations(reserved)`。
- `settleBatch` 在结算事务内以 UPSERT 绝对值写入 `captured`/`released` 并把 `holds` 置 `captured`/`released` + `settled_at`；`finalizeOrphanApiBatches` 同步收尾孤儿 hold 与 `api_request_logs` 新列。
- 与 `job_batches.alloc_json` 双写并存，回滚 N-1 无感。

### 6. 采购调用明细 `procurement_calls` 与真实逐笔对账（P1 #6）
- `server/procurementStore.mjs` + `jobEngine.mjs` + `apiPlanEngine.mjs`：
  - **只记录发往本站模型网关（`baseForBatch === upstreamBaseUrl`）的模型采购 POST 调用**：TTS 与文本/搜索每次重试（`attempt=1..3`）、异步图片/视频提交（记录 `gateway_request_id` 响应头 `x-oneapi-request-id` 和 `upstream_task_id`）、API 站翻译分段（`source_id=hold.requestId`, `batch_index=inputIdx`）与搜索/AI 快答（`step_index=0` 检索、`1` 总结）。
  - **刻意排除**避免误报：GET 轮询请求（不产生模型计费行）、图片/视频结果下载转存、外部非本站网关 TTS（豆包直连 audios.1task.cn 等）。
  - 估算成本回写：批次结算时把成功调用行的 `est_cogs_microusd` 平摊批次实际估算 COGS，失败重试行成本置 0；`procurement_calls` 写入任何异常均被 try/catch 隔离，绝不阻断业务。
- **逐笔对账（不注入任何新密钥）**：用各站 `.env` 已有的 `STUDIO_UPSTREAM_API_KEY` 调网关 `GET /api/log/token`（网关已对该接口做 `logs FINAL` 去重，实测返回 `user_id` 即本采购子账号 uid）。匹配规则：
  1. `logs.request_id` == `procurement_calls.gateway_request_id`（精确匹配）；
  2. 或 `logs.request_id` / `logs.other.task_id` == `procurement_calls.upstream_task_id`（覆盖异步任务退款 `request_id='task_refund:...'` 的关联行）；
  3. 净额口径按 CH 真实符号：`type=2` 取 `+abs(quota)`、`type=6` 退款取 `-abs(quota)`（线上实测退款行 `quota` 为正数 1250–25000）、`type=5` 渠道重试错误行不计扣费。
  - 输出三类差账清单（网关有扣费但无 BFF 锚点 `gatewayUnmatched`、BFF 已全额退款但网关仍有净扣费 `refundedWithCost`、BFF 成功但网关无净扣费 `successNoCharge`）。
  - 触发方式：管理接口 `POST /api/admin/ops/procurement/reconcile` 立即执行（结果缓存到 `site_ops_kv['procurement_reconcile_last']` 供 GET 查询），以及后台**每 15 分钟自动增量执行**（有采购记录时才拉取，失败静默告警不阻断业务）。

### 7. 整数分、首充标记与配置历史（P1 #7）
- `orders` 加 `amount_fen`、`actual_paid_fen`、`expires_at`、`first_purchase_applied`（双写）。**刻意未建报告草稿中的 `uq_orders_first_active` 唯一索引**：P0 已定「不引入 `'closed'` 订单状态以保护回滚」契约，超 30 分钟历史 pending 单若留在 `status='pending'` 会永久占用该唯一索引导致用户无法再享首充；首充防重继续由已验证的 `site_ops_gift_flags` 原子认领负责。
- `redeem_codes` 加 `code_hash`（SHA-256 hex）双写，`redeemCode` 支持 `code_hash` 或明文 `code` 查找，**主键明文 `code` 保留不删**，保证回滚 N-1 后未使用卡密照常可兑。
- `site_ops_kv_history`：`bumpRevision` 同事务写入完整 `value_json` 快照（保留最近 500 个 revision）；管理接口支持列表、按版本读取、带 `preview` 和 `expected_revision` 乐观锁的回滚。

### 8. 自动 TTL、账本巡检与在线备份（P1 #9）
- 后台每 5 分钟执行 `runGovernanceTick`，其中：
  - 每小时跑一次 `runRetentionCleanup`（单批 ≤500 行短事务）：清理 9 天前 `api_window_buckets`/`api_window_usage`（支持 `WITHOUT ROWID` 主键删除）、过期 30 分钟 `sso_tickets`、过期 1 天 `auth_sessions`、90 天前终态 `api_request_logs`（24h 后清空终态行 `idem_key` 释放索引）、终态超 30 天批次的 `submit_body_json`/`images_json` 大字段、已 reconcile 且超 180 天的 `procurement_calls`；裁剪 `site_ops_audit` 只留最近 500 条；`ledger_entries`/`orders`/`schema_migrations` 财务凭证**永不硬删**。
  - 每 5 分钟跑 `checkLedgerInvariants`（超扣 `used+held>total`、`exhausted` 误标、`hold_allocations` 与 `amount_held` 恒等式核对），异常打 `[ledger-invariant]` 告警日志。
  - 在线备份：每日 04:00–05:00 本地窗口自动对数据目录 `backups/` 执行 `VACUUM INTO` + 只读副本 `PRAGMA integrity_check`（保留最近 7 份），也可通过 `POST /api/admin/ops/maintenance` 手动触发。

---

## 二、对评审报告草稿的 4 处必要修正记录
1. 部分窗口索引缺失 → 补 `(sub_id, created_at) WHERE window_type='short'/'long'` + `INDEXED BY`（`?` 绑定参数对部分索引不可用，必须字面量）。
2. `api_window_buckets` 只按 `sub_id` 聚合一份 → 只在 `'short'` 行写桶，否则 short/long 双写导致桶金额翻倍。
3. `sites` 表实际存了 11 行预置站点目录，不能当单站库身份依据 → 改用 `site_instance_meta` 表绑定。
4. 不建 `uq_orders_first_active`（与 P0 回滚安全契约冲突）；`windowStatsPrecise` 桶只负责毫秒精确 `used`，`Retry-After` 用惰性 `windowRetryRows` 保证 0 误差。

---

## 三、测试与性能证据

### 本地自动化测试
- 服务端：`npm run test:server`（先打包 `server-dist` 再跑全部 `server/tests/*.test.mjs`）**74/74 通过**（原 58 项零修改零回归 + 新增 16 项）：
  - `p1-migrations-ops.test.mjs`（7 项）：全新库与人为去列漂移旧库迁移后 schema 完全一致、二次执行幂等；checksum 篡改、未来版本降级、坏 SQL 整体回滚（不留半截表）全部 fail-fast；库身份换绑拒绝；`grant_pools`/`hold_allocations` 守恒；配置历史；在线备份 `integrity_check` 与 TTL 不删凭证；缺索引启动拒绝。
  - `p1-api-plan.test.mjs`（3 项）：400 组随机跨分钟边界含负数退款下分钟桶 `used` 与旧 SQL 100% 相等、压满窗口时惰性 `Retry-After` 与旧算法秒数严格相等；`reserveApi`/`settleBatch` 双写列、grant_pool 关联与 `EXPLAIN` 无全表 SCAN；端到端 `handleSearch` + `procurement_calls` 记录响应头 `x-oneapi-request-id` + mock `/api/log/token` 对账回填 `gw_quota=375`。
  - `p1-job-procurement.test.mjs`（5 项）：无 `procurement` 零影响；429 重试记录 2 条不同 attempt 且只摊成功成本；异步任务 `upstream_task_id` 在首次轮询前落库；外部 TTS 不记录、本站 TTS 记录；网络异常全额退款与直出图只记 1 条。
  - `p1-rollback-compat.test.mjs`（1 项）：**真实跨版本往返**——新代码建库迁移到 `user_version=7` → 未修改的 `25c945f` 旧代码直接读写该库（明文卡密兑换成功、扣费结算精确、网页月卡发放）→ 再切回新代码（`user_version` 仍为 7、余额精确 1300 守恒、二次兑卡 409、治理接口全部 200）。
- 前端：`vitest run` **261/261 通过**、`tsc --noEmit` **0 错误**。

### 20 万行多用户倾斜压测（本地 SQLite，含 200,000 行 `api_request_logs` + 400,000 行 `api_window_usage`）
- 完整迁移 `1..7` 耗时：**720.4ms**；二次幂等启动耗时：**0.3ms**。
- 热 SQL P50 / P95（`INDEXED BY` 锁定）：
  - RPM COUNT：`0.001ms / 0.001ms`（覆盖索引，无临时 B-tree）
  - 并发 COUNT：`0.001ms / 0.001ms`（部分覆盖索引）
  - 用户最近 20 条：`0.010ms / 0.012ms`（无临时 B-tree）
  - Key 最近 20 条：`0.008ms / 0.009ms`（无临时 B-tree）
  - 分钟桶窗口求和：`0.003ms / 0.003ms`（`WITHOUT ROWID` 主键范围扫）
  - 对比迁移前同数据全表扫 6–8ms/条，单请求准入的 4 条基础查询总耗时从 **~30ms 降到 <0.05ms**。

### 线上 11 站真实环境验证
- 上线前备份：`/opt/studio-ops/backups/pre-p1-expand-20270101-180823`（11 站全部经 `VACUUM INTO` 在线一致性备份且 `PRAGMA integrity_check=ok`，并保留原 `dist/`、`server-dist/`）。
- 灰度：`translate` 与 `search` 两站先行升级，迁移全部一次通过（`uv=7`、`mig=7`、`integrity=ok`、锁站 `site_instance_meta` 与库内 `bound_site_id` 一致）。
- **线上真实逐笔对账闭环**：在翻译站发卡兑换 `tr_sub_29` 订阅 → 创建 `sk-tr-*` Key → 公网调用 `https://translate.apiduo.cn/v1/translate` 返回 200（译文「晨光洒满宁静的港湾。」扣 2 积分）→ BFF `procurement_calls` 记录 `gateway_request_id = 202701011010008568381668268d9d6XZ9sYueO`；调用对账接口后回填 **`gw_quota = 78`**，与直接查 ClickHouse `logs FINAL` 该 `request_id` 的 `type=2 quota=78`（另有一条 `type=5 quota=0` 渠道重试行）**完全一致**。
- 全量推广与耐久性：11 站公网 `/healthz` 全部返回 `build = bc05d79...`、`schemaVersion = 22t-core-1`、`migrationVersion = 7`；非 API 站 `/api/admin/ops/migrations` 鉴权正常（无 token 403、带 `STUDIO_ADMIN_TOKEN` 200）；对 `translate`、`search` 执行真实 `docker restart` 后 `build`/`migrationVersion` 不变、`openHolds=0`、`amount_held=0`、无重复迁移。
- 采购隔离核对：11 站 `.env` 未改动，实测网关 `tokens` 表中 Key 对应 uid 精确为 262741–262751（与各自站一致）。
- 测试数据清理：灰度测试在翻译站产生的 2 个 `p1canary_*`/`p1can2_*` 测试用户及其卡密、订单、积分 grant、API Key、session、`api_request_logs`、holds、entitlements、`procurement_calls` 全部按精确 ID/前缀删除清零（清理后 `users=0, orders=0, redeem_codes=0, procurement_calls=0, amount_held=0`）。

---

## 四、运维手册（新接口速查）
统一前缀：`https://<站域名>/api/admin/ops/...`，请求头 `x-studio-admin: <本站 STUDIO_ADMIN_TOKEN>`。
- `GET /api/admin/ops/guide`：完整接口清单。
- `GET /api/admin/ops/migrations`：`user_version`、`schema_migrations` 各版本 checksum、库大小、freelist 比例。
- `GET /api/admin/ops/invariants`：账本守恒与冻结一致性巡检结果。
- `GET /api/admin/ops/history`、`GET /history/:rev`、`POST /restore`（`{revision, expected_revision, preview:true|false}`）：配置历史查询与回滚。
- `GET/POST /api/admin/ops/procurement/reconcile`：查看/立即触发逐笔采购对账（返回三类差账清单）；`GET /procurement/calls?sourceKind=&sourceId=`：查询采购明细。
- `POST /api/admin/ops/maintenance`（`{action:'cleanup'|'backup'|'all'}`）：手动 TTL 清理或在线备份。

## 五、回滚方法
- 全部为 Expand 变更（`compat_floor=1`），直接把各站 `/opt/<folder>/server-dist` 与 `dist` 换回备份目录 `/opt/studio-ops/backups/pre-p1-expand-20270101-180823/<folder>/` 对应内容，执行 `docker compose build <svc> && docker compose up -d --no-deps <svc>` 即可，**无需回滚 SQLite 数据库**（旧代码忽略新增表与新增列，`api_window_usage`/`alloc_json`/`pool_group` 一直在双写）。
- 只有「从更高版本（>7）迁移库退回」才会触发新代码的 `SCHEMA_MIGRATION_TOO_NEW`，旧代码本身不检查该表，可随时启动。

## 六、后续建议（不在本轮范围）
1. P2（切读与退役旧表）须按原报告纪律，在分钟桶与 `hold_allocations` 双写满 **7–9 天观察期**（影子 `mismatches=0`）后再独立执行；届时窗口热路径的 `windowRetryRows` 冷路径可仍保留对账审计用途。
2. 网关侧 P1 第 8 项（`pool_kind` 主表化 + `apiduo_site_pool_grants` 发放流水表）待并行发版会话收敛后在干净窗口单独评审实施；`core-4`（`tokenduo.cn`）升级仍按报告高风险资金操作专项方案另行安排维护窗口。
