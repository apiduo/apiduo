# P2 切读就绪门禁上线报告与首轮混合负载实测（BFF 2fcb457）

- 时间：2027-01-01 20:20–20:47（GMT+8）
- 范围：11 个独立 BFF 站（代码均部署在独立容器，网关未改动）
- 当前版本：11 站全部运行本地提交 `2fcb457db76cd36849f5106e6171dc971dfeae82`（本地 `main` merge `2fcb457`），`user_version=7`、`migrationVersion=7`、`schemaVersion=22t-core-1`。
- 网关状态：`apiduo.cn` 运行 `0.0.490`（`.env` 的 `APIDUO_IMAGE_TAG=0.0.490`），`tokenduo.cn`（`core-4` `jieapi-cn-apiduo`）运行 `0.0.489`，两者使用完全独立的数据库（`apiduo_cn` vs `core-4` 本机 `jieapi-master-cn`），不存在共库 schema 漂移风险。

## 一、本轮做了什么

按纪律，P2（切读新表并停止写旧表/旧列）必须等双写满 7–9 天且一致性零差异后才能人工启动，**本轮没有做任何切读或停写开关**。本轮交付的是一套**纯只读的 P2 切读就绪门禁与浸泡观测器**，把「什么时候允许启动 P2」变成可机器核验的事实：

1. **新模块 `server/p2Readiness.mjs`**：
   - 检查 9 项客观一致性条件（全过才 `allConsistent=true`）：
     1) SQLite `PRAGMA integrity_check === 'ok'`；
     2) `PRAGMA user_version` 与 `schema_migrations` 最大版本一致且 ≥ 7；
     3) **分钟桶 `api_window_buckets` vs 旧表 `api_window_usage`**：对所有活跃订阅及近 9 天有窗口事件的订阅做长短窗净额精确比对；
     4) **`holds`/`hold_allocations` vs `job_batches.alloc_json`**：逐批比对 `reserved/captured/released`，并校验 `SUM(quota_grants.amount_held) == SUM(hold_allocations 未清净额)`；
     5) **`entitlements` vs `api_subscriptions`**：活跃订阅零缺失、`pool_group`/窗口/RPM/并发字段零偏差；
     6) **`entitlements` vs 网页 `subscriptions`**：活跃网页会员零缺失；
     7) **`grant_pools` 归属**：所有活跃 `quota_grants` 必须挂在有效的 `grant_pool_id` 上；
     8) **`orders.amount_fen` 整数分**：全表 `amount_fen == round(amount_cny*100)` 且非空；
     9) **`redeem_codes.code_hash`**：全部非空且为 64 位 hex。
   - **连续无差错浸泡时钟**：首次全绿开始计时；任何一次检查出现差异立即将 `cleanSince` 清零重计；检查器停机超过 30 分钟（无观测期）也保守重计。默认浸泡要求 **7 天**（连续无差错满 7 天才 `ready=true`）。
   - **只读承诺**：除在 `site_ops_kv` 写一条观测键 `p2_soak_state_v1` 外，对业务表 **0 写入**（单测专门断言各业务表行数前后完全不变）；返回 `mode="observe_only_no_cutover"`、`p2ActionsEnabled=false` 恒为假，**没有任何代码路径会执行切读**。
2. **管理接口与后台巡检**：
   - `GET https://<站域名>/api/admin/ops/p2-readiness`（Header `x-studio-admin`，可选 `?soakDays=7`）。
   - 已挂载到 `/api/admin/ops/guide` 索引；后台每 5 分钟随账本不变量巡检自动执行一次并记录 soak 状态，发现漂移输出 `[p2-readiness] consistency drift detected` 告警日志。
3. **影子桶自清理加固**（`server/maintenance.mjs`）：每小时 TTL 自动分批（≤500 行短事务）删除「超过 2 分钟且对应分钟无任何 `short` 源行」的孤儿桶，防源表 TTL 或人工清理后桶残留。

## 二、门禁上线后立即抓到并已修复的真实 Bug（证明门禁有效）

### Bug 1：卡密防重 marker 订单漏写 `amount_fen`（已在 `2fcb457` 修复上线）
- **现象**：首轮真实卡密兑换测试后，4 个产生卡密订单的站全部在门禁报 `orders_amount_fen` 不一致。
- **根因**：`ledgerDb.mjs` `grantPackage` 在写主订单（已双写）后，还会额外插一条 `source='marker'`、`amount_cny=0` 的防重复兑换标记订单，这条 INSERT 漏调了 `mirror.syncOrderMoneyColumns`。
- **影响面**：主订单金额正确（不影响实付入账与对账），但 marker 行 `amount_fen` 为 NULL，会使基于 `amount_fen` 的统计/未来切读漏算或判脏。
- **修复**：marker INSERT 同事务调用 `syncOrderMoneyColumns`；并在启动一致性事务里补一条幂等 UPDATE 回填所有 `amount_fen IS NULL OR actual_paid_fen IS NULL` 的历史订单（纯 UPDATE，零 DDL，`user_version` 保持 7）。
- **回归测试**：新增 `P2-RDY-5`（卡密兑换后主订单与 marker 订单 `amount_fen` 全部非空且等于分值、门禁 `allConsistent=true`）。

### 插曲：首轮测试桶差异
- 门禁首跑在 `translate` 报 `subId=5` 桶比源表多 2 分，核实是 18:23 人工清理灰度测试行时删了 `api_window_usage` 而漏删 `api_window_buckets` 的人工清理残留（非代码写入漂移）。部署自清理后自动清除归零。

## 三、真实混合负载测试与清理结果

在清理前真实跑通全链路（用精确测试用户 ID 追踪）：
1. **翻译 API 站**：发卡 `tr_sub_29` 兑换 → 建 `sk-tr-*` → 公网 `POST https://translate.apiduo.cn/v1/translate` 返回 **200**，`procurement/reconcile` 对账 `matched=1`（源表/桶同步）。
2. **图像网页站**：发卡 `pt_29` 兑换 → 提交 `doubao-seedream-5-0-flash-260915` 生图任务 → 终态 `done`（`delivered_count=1`），`holds.status='captured'`、`hold_allocations(reserved=1, captured=1, released=0)`，`procurement_calls` 记录 `x-oneapi-request-id` 并对账回填 **`gw_quota=8200`（`matched=1`）**。
3. **搜索网页站**：发卡 `sr_sub_29` 兑换 → 提交 `deepseek-search` 任务 → 终态 `done`，`holds`/`hold_allocations` 精确捕获，对账回填 **`gw_quota=375`（`matched=1`）**。
4. **音频 TTS 站**：发卡 `au_p29` 兑换 → 提交 TTS 任务 → 终态 `done`，`holds`/`hold_allocations` 精确捕获（`reserved=13, captured=13`）。`procurement_calls` 为 0 属**符合预期**：本站 `TTS_DOUBAO_BASE_URL=https://audios.1task.cn` 是外部独立 TTS 服务，不经 `apiduo-cn` 网关扣费，按规则排除出网关对账。

**清理情况**：所有 `mixt_*` / `mixw_*` / `p1can*` 测试用户及其关联的 `jobs`/`job_batches`/`api_request_logs`/`api_window_usage`/`api_window_buckets`/`holds`/`hold_allocations`/`procurement_calls`/`orders`/`redeem_codes`（本次新发且已核销的测试卡密）/`quota_grants`/`entitlements`/`grant_pools`/`ledger_entries` 已按精确 ID / 精确哈希清理归零。
- 保留未动：图像站 `ap7636probe`（uid 4）为 15:45 由外部探测创建的用户，非本会话测试产物，其账本镜像一致。

## 四、测试与最终线上状态

- **本地测试**：服务端 **79/79 全过**（新增 5 个 P2 就绪门禁测试覆盖：浸泡满 7 天才 ready、差异立即清零 soak、孤儿桶清理不误删有源行桶、marker 订单双写、HTTP 接口）；`tsc` 0 错；前端 `vitest` **261/261**。
- **部署备份**：本轮部署前完整代码与 SQLite 在线一致性备份位于 `ai-prod:/opt/studio-ops/backups/pre-p2-ready-20270101-202100`（11 站全量 `integrity_check=ok`）。
- **11 站公网终检**（`https://<域名>/api/admin/ops/p2-readiness`）：**11/11 `allConsistent=true`、账本不变量 `invOk=true`、无差异项**；`ready=false`（符合预期，7 天浸泡时钟正在运行中），`mode=observe_only_no_cutover`。
- 在上线后 7 天（约 **2027-01-08 21:00**）若持续全绿，`GET /api/admin/ops/p2-readiness` 会返回 `ready=true`，届时再经人工确认后才可制定 P2 切读方案（切读仍需单独发版，不可自动执行）。

## 五、回滚方式

- 门禁代码零 DDL、零业务表写入（仅 `site_ops_kv` 多两条观测键与 1 处 `orders` 金额列幂等补齐），直接回滚旧 BFF `dist/`、`server-dist/` 包即可（上一版本 `56a8db4` 代码备份在 `/opt/studio-ops/backups/pre-p2-ready-20270101-202100`）。
