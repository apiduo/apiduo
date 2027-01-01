# 4 组双写新旧数据一致性线上全量核对报告（11 站）

- 核对时间：2027-01-01 20:57–21:15（GMT+8）
- 核对范围：11 个独立 BFF 站（`translate` / `search` / `image` / `future` / `video` / `write` / `marketing` / `canvas` / `audio` / `music` / `3d`）
- 线上 BFF 版本：`2fcb457db76cd36849f5106e6171dc971dfeae82`（`user_version=7`）；网关 `apiduo.cn` 版本 `0.0.490`（未改动）
- 结论：**11/11 站在非空真实业务数据下，4 组双写逐字段 SQL 核对全部 0 差异通过；测试现场已全部精确清理，11 站逐表行数 100% 还原至测试前基线。**

## 一、核对方法论：独立裁判，不让运动员自证

为杜绝「用业务层自己的 mirror 函数去核对它自己写的表」造成的假阳性，本轮在服务器 `/tmp` 编写了一个**纯 SQL + `crypto` 的独立核对器**（`runStrictVerifier`），**不 import 也不调用 `ledgerDb` / `apiPlanEngine` / `ledgerMirror` 的任何函数**：

1. 先以只读模式（`readOnly: true`）打开 11 个生产库跑核对。
2. **故障注入负向自证（在隔离副本上，绝不污染线上库）**：用 `VACUUM INTO` 在容器内导出临时一致性副本，向副本中分别注入 4 类脏数据（桶金额错误、缺失对应 entitlement、`amount_held` 与 `hold_allocations` 不等、订单 `amount_fen` 错误与卡密 `code_hash` 错误），核对器准确报出全部 4 组共 7 类错误码（`SUB_TOTAL_MISMATCH`、`BUCKET_VALUE_MISMATCH`、`API_SUB_ENT_COUNT`、`GRANT_HELD_NEQ_HA_OPEN`、`GRANT_POOL_ID_NULL`、`ORDER_FEN_MISMATCH`、`CODE_HASH_VALUE_MISMATCH`）。证明核对器对 4 组差异均具备真实检出力。测试副本与脚本用后立即删除。

### 4 组核对口径明细

| 分组 | 核对内容（全部用独立 SQL 逐行比对） |
| --- | --- |
| **G1 分钟桶双写**<br>`api_window_buckets` ↔ `api_window_usage` | ① 按 `sub_id` 全周期净额守恒（桶总额 == `window_type='short'` 源行总额）；② 每个桶行的 `amount` 精确等于该分钟内所有 `'short'` 源行（含退款负数行）之和；③ 每个有 `'short'` 源行的分钟必须存在对应净额相等的桶行；④ 同一请求（含 `:refund` 归并）`'short'` 与 `'long'` 净额严格对称 |
| **G2 权益双写**<br>`entitlements` ↔ `api_subscriptions` / `subscriptions` | ① 每条 `api_subscriptions` 恰好 1 条对应 `legacy_source='api_subscriptions'` 的 entitlement，且 12 个字段（`status`/`sku_code`/`pool_group`/长短窗上限与秒数/`rpm_limit`/`concurrency_limit`/`allow_overflow`/`expire_at` 等）逐字段相等；② 每条网页 `subscriptions` 恰好 1 条对应 `subscriptions` entitlement；③ 反向孤儿 `entitlements` 为 0；④ `pool_group LIKE 'sub:%'` 的 `quota_grants.entitlement_id` 必须指向相同 `pool_group` 的有效权益 |
| **G3 冻结分配双写**<br>`holds`/`hold_allocations` ↔ `job_batches.alloc_json` 与 `quota_grants.amount_held` | ① 每条含非零 `alloc` 的 `job_batches` 恰好 1 条 `holds`，`hold_allocations` 的 `reserved`/`captured`/`released` 与 `alloc_json` 逐项一致（无漏行、无多余行）；② 已结算批次满足 `reserved == captured + released` 且 `holds.settled_at` 非空；③ 按 `grant_id` 汇总 `hold_allocations` 未清净额（`reserved-captured-released`），与**每一条** `quota_grants.amount_held` 全量相等（含未结算在途态）；④ 无孤儿 `holds` / `hold_allocations`，无负数 `amount_held`/`amount_used` |
| **G4 池归属与标量列双写**<br>`grant_pools`/`pool_group`、`orders.amount_fen`、`redeem_codes.code_hash` | ① 每条 `quota_grants.grant_pool_id` 指向存在且 `pool_kind`、`scope_key`、`unit_code`、`pool_tier`、`user_id`、`site_id` 与 `pool_group`/`grant_type` 规则完全一致的 `grant_pools`；② 无无主的孤儿 `grant_pools`；③ 全表 `orders` 满足 `amount_fen == round(amount_cny*100)` 且 `actual_paid_fen == round(coalesce(actual_paid_cny,amount_cny)*100)` 非空；④ 全表 `redeem_codes.code_hash` 等于去空格去连字符转大写后的 16 位卡密 SHA-256 hex |

### 代码级审计前置结论
- 审计了 `estimateAndHoldBatch` 与 `settleBatch`：pool 段按精确 `pool_tier` 选满即止，credit 段只消费剩余 `creditLeft`，**同一 `grantId` 在单次 `alloc` 中不会重复出现**（已用内存库验证），因此 `hold_allocations` 按 `(hold_id, grant_id)` 幂等覆盖写入与 `amount_held` 结算语义一致，无需改动生产镜像代码。
- `api_subscriptions` / `subscriptions` 的全部写入口（`fulfillOrderInTx`、`syncSubscriptionLimits`、`insertWebSubscriptionRow`）均已在同事务内双写 `entitlements`（`syncSubscriptionLimits` 的热改双写由本地 `p1-api-plan.test.mjs` 覆盖，本轮线上**未热改任何生产套餐价格**，避免影响真实用户报价）。

## 二、真实负载覆盖矩阵（全部在公网/回环真实接口执行）

| 覆盖场景 | 触发方式与结果 | 覆盖的分组与关键字段 |
| --- | --- | --- |
| API 订阅开通与窗口退差退款 | 翻译站发卡 `tr_sub_29`（`actualPaidCny=23.47`）→ 去连字符输入兑换 → 建 `sk-tr-*` → 公网 `/v1/translate` 长文翻译 200 | G1/G2/G3/G4：`pool_group='sub:<orderId>'`、订阅池冻结 `reserved=61` → 实扣 `captured=53` → **退差 `released=8`**，窗口写入 `-8` 负数行且 `created_at` 精确等于原准入时刻（`1798808493173`），桶净额 `61-8=53` 精确等于实扣 |
| 加量包合并顺延与 `topup` 池 | 翻译站与搜索站各连续兑换 2 次 `tr_topup_19` / `sr_topup_19` | G2/G4：两次购买合并到同一个 `pool_group='topup'` 池，`grant_pools` 的 `pool_kind='topup'`、`scope_key='topup'` 精确一致 |
| 搜索 API 与自定义卡 | 搜索站 `sr_sub_29` + 公网 `/v1/search` 200，`procurement/reconcile` `matched=1` | G1/G2/G3：搜索 API 窗口与冻结扣减双写一致 |
| 网页成功生成（多模态） | `image`、`future`（未来点）、`marketing`（一口价）、`canvas`、`audio`（TTS 源字符池）各跑 2 笔任务：1 笔跑完至 `done`，1 笔提交后立刻取消 | G3/G4：覆盖 `captured=reserved, released=0` 与取消路径全额释放（`captured=0, released=reserved`）；同时产生 `image_count`、`src_char`、`video_ms`、`call_std` 多量纲池 grant |
| 网页失败全额退款 | 写作站 1 笔任务上游返回失败 → 终态 `failed` 全额退差（`releaseOnly`） | G3：`captured=0, released=全部预扣`，`quota_grants.amount_used` 与 `amount_held` 精确回落 |
| 视频任务冻结与立即取消 | 视频站提交 `hailuo-video` 5s 任务（含 `video_ms` 池抵扣）后立即调 `/api/jobs/:id/cancel`（HTTP 200） | G3：取消释放后 `amount_held=0`、`hold_allocations` 闭合、`quota_grants.status` 恢复 `active` |
| **跨 grant 多行分配 + 在途冻结中核对** | 写作站第二测试账号预发 `src_char` `basic=20` + `adv=500` 两档池，提交约 375 源字符长文（`maxTokens=3000`）任务，在任务**仍在运行、尚未结算**时立即跑独立核对器 | G3：**在途状态 `amount_held=1200`、`holds.status='reserved'`、`settled_at IS NULL` 时核对 `ok=true`**；单批 `alloc` 横跨 2 个不同 `grantId`（`26` 与 `24`），`hold_allocations` 正确生成 **2 行**（多行按 grant 汇总与 `amount_held` 守恒）；该批终态 `done` 后再次核对 `ok=true` |
| 防重 marker 订单与非整数分金额 | 每次卡密兑换同时产生主订单（`amountCny=39.99, actualPaidCny=18.63` → `amount_fen=3999, actual_paid_fen=1863`）与防重 marker 订单（`0` 分） | G4：全部非空主订单与 marker 订单 `amount_fen`/`actual_paid_fen` 零偏差（验证 `2fcb457` 修复彻底生效） |
| 客服补偿幂等重放 | `/api/admin/grant-compensation` 用同一 `idempotencyKey` 连调 2 次 | G4：重放不产生第二笔额度或重复池关联 |
| 预约站（`music`、`3d`） | 发卡 `recordSubscription=true` 自定义卡密并兑换（无连字符输入）+ 客服补偿池 | G2/G4：两站均产生非空 `subscriptions`/`entitlements`/`orders`/`quota_grants`/`grant_pools` 且核对通过 |

## 三、核对结果统计（清理前非空峰值）

11 站**全部** `totalErrors = 0`、`byGroup = {}`（4 组全部零差异）：

| 站点 | 窗口订阅数 / 桶行 | API 订阅 / 网页订阅 | 有分配的批次数 / hold_allocations 行 | quota_grants / grant_pools | orders / 卡密 |
| --- | --- | --- | --- | --- | --- |
| translate | 1 / 非空 | 1 / 0 | 1 / 1 | 13 / 12 | 9 / 4 |
| search | 1 / 非空 | 1 / 0 | 1 / 1 | 13 / 12 | 9 / 4 |
| image | — | — | 2 / 2 | 15 / 12 | 5 / 2 |
| future | — | — / 1 | 2 / 2 | 11 / 9 | 5 / 2 |
| video | — | — | 1 / 1 | 11 / 10 | 3 / 1 |
| write | — | — / 1 | 3 / 4（含跨 2 grant） | 18 / 15 | 7 / 3 |
| marketing | — | — | 2 / 2 | 12 / 10 | 5 / 2 |
| canvas | — | — | 2 / 2 | 11 / 10 | 3 / 1 |
| audio | — | — / 1 | 2 / 2 | 14 / 10 | 5 / 2 |
| music | — | — / 1 | — | 5 / 5 | 3 / 2 |
| 3d | — | — / 1 | — | 5 / 4 | 3 / 1 |

**交叉验证**：
- 窗口层验证到正数预扣 + 负数退差冲正混合场景；
- 权益层验证了 `api_plan` 与 `web_pass` 两种 entitlement 与非空池关联；
- 冻结层验证了 `reserved`（在途）、`captured`、`released`（部分释放/全额释放）、跨多 grant 多行分配；
- 池与标量层验证了 `subscription`、`topup`、`gift`、`general` 四类 `pool_kind`、小数金额精确到分和 SHA-256 卡密哈希。

## 四、测试数据清理与现场还原（100% 还原基线）

- 所有测试用户均为 `dwv_*` 前缀，测试卡密均为本次新建（测试前 11 站 `redeem_codes` 行数基线为 0）。
- 清理过程发现并**即时修正**了一个清理脚本误伤：清理脚本最后一条「删除无对应 `users` 行的孤儿 `ledger_entries`」把 `music` 与 `3d` 两站测试前就存在的各 2 行**预约限流标记**（`id=1,2`，`user_id=0`，`entry_type='rl_marker'`，`idempotency_key='waitlist-rl:...'`）误删了。发现后立刻从 **20:21 在线一致性备份**（`/opt/studio-ops/backups/pre-p2-ready-20270101-202100`）中读取这 4 行原始完整字段（含原始 `id`、原始 `idempotency_key`、原始 `created_at`）原样 `INSERT OR IGNORE` 恢复。
- **恢复后复核**：11 站共 17 张表（`users`/`orders`/`redeem_codes`/`quota_grants`/`subscriptions`/`api_subscriptions`/`api_window_usage`/`api_window_buckets`/`api_request_logs`/`jobs`/`job_batches`/`holds`/`hold_allocations`/`entitlements`/`grant_pools`/`ledger_entries`/`api_keys`）的行数**与测试前基线快照逐表相等（diffs = {}）**。原非测试用户 `ap7636probe`（uid 4，image 站）及其额度与池完好保留。
- 容器内临时核对器 `/tmp/verify4.cjs`、宿主机 `/tmp/verify4/` 与 `/tmp/dwv_run_info.json` 已全部删除。

## 五、最终线上状态与 P2 观察时钟说明

- 公网 `https://<域名>/api/admin/ops/p2-readiness` 终检：**11/11 站 `allConsistent=true`、`invOk=true`、差异项 `[]`**，网关 `apiduo.cn` 仍为 `0.0.490`。
- **P2 浸泡时钟提醒**：本轮测试及人工 SQL 清理过程中，部分站点因「人工 SQL 直接增删源表/镜像表」的中间过渡态被后台 5 分钟周期巡检捕捉到短暂差异（或间隔超 30 分钟无全绿观测），按设计将 `cleanSince` 重算为最新干净时刻（当前 `cleanSoakDays` 约在 `0.013–0.032` 天之间，即 20–46 分钟干净时长）。
  - 这意味着 7 天浸泡期从本轮清理完成时刻重新起算，最早满足 `ready=true` 的时间约为 **2027-01-08 21:15**（期间不再用裸 SQL 手改业务表即可自然累积）。
  - 再次强调：`ready=true` 也不会触发任何自动切读，P2 切读仍需人工评估后独立发版。
