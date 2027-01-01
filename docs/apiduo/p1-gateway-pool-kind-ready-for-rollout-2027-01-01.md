# 网关 P1 第 8 项（`pool_kind`/`window_mode` 主表化与选池收敛）就绪报告（2027-01-01）

> 状态：**代码已完成并通过三库与基准测试，分支已推送 `origin/feat/p1-pool-kind-main`（HEAD `affccc645`，已合入含 `0.0.489` 的最新 `origin/main` 且零冲突）。**
> **刻意未合入 `main`、未部署线上网关**：并行发版会话在本时段持续高频发版并切换线上容器（`0.0.487` → `0.0.488`（19:28）→ `0.0.489`（19:40，含 `core-4` 同步升级至 `0.0.489`））。为避免「两个会话相互覆盖生产网关容器」的竞态，本次将改动保存在独立分支待并行发版窗口结束后一键合入上线。
> 补充进展：评审报告中原列的 `core-4`（`tokenduo.cn`）高风险升级已由并行会话在 19:35 按隔离预演方案成功完成并升至 `0.0.489`（详见 `docs/apiduo/items4-5-tokenplan-notify-and-core4-upgrade-2027-01-01.md`）。

---

## 一、分支与改动范围
- 远端分支：`feat/p1-pool-kind-main`（https://github.com/apiduo/apiduo/tree/feat/p1-pool-kind-main）
- 合并状态：已 merge 最新 `origin/main`（`d025912ce`，对应线上 `0.0.489`），合并后 `markercheck` 0 欠账、相关测试全部通过。
- 预算变化：`.apiduo/merge-budget.txt` 中 `files=504`（+0）、`blocks=2482`（+0）、`deleted=9003`（+0）、`added 28772→28784`（+12 行，已在注释写明理由）。所有新字段全部放进 `model/subscription.go` **既有** `APIDUO:coding-plan` 块内，订单上下文 2 行加在既有 `APIDUO:order-plan-snapshot` 块内。

## 二、实现内容（全部 Expand + 双写，默认回滚无损）
1. **主表新增 4 个标量列（默认 `''`）**
   - `subscription_plans.pool_kind` / `window_mode`（`varchar(32)` / `varchar(24)`，`NOT NULL DEFAULT ''`）
   - `user_subscriptions.pool_kind` / `window_mode`
   - 非站点主站订阅与套餐（`site_key=''` 或 `entitlement_version=0`）保持 `pool_kind=''`、`window_mode=''` 完全不变。
2. **同事务双写与幂等回填**
   - `SetSitePlanPoolKindTx` / `setSubscriptionPoolKindTx` 在写 meta 表的同一事务内更新主表 `pool_kind` 与 `window_mode='exempt'`。
   - 新建订阅 `CreateUserSubscriptionFromPlanTx` 在结构体中直接落 `PoolKind` / `WindowMode`；站点套餐保存 `UpsertSiteCodingPlanWithLock` 直接落 `out.PoolKind` / `out.WindowMode`。
   - `EnsureSiteProfileSchema` 通过 `ensureSitePoolMainSchema` 按 `HasColumn` 补列、分页（每批 500）仅回填 `pool_kind=''` 且 `site_key<>''` 的行（绝不覆盖并发已写入值），并建复合索引 `idx_us_site_pool_active(user_id, site_key, pool_kind, status, end_time)`。
3. **读路径主表优先，meta 兜底（0 meta 查询）**
   - `PoolKindsForUserSubscriptions`、`PoolKindsForPlans`、`poolKindsOfPlansTx`、`poolKindOfPlanTx`、`poolKindOfSubscriptionTx`、`PoolKindOfSubscription` 及 `MergeSiteEntitlementPoolTx` 候选过滤全部改为：**`pool_kind` 在主表非空（合法值 subscription/yearly/topup）时直接使用，0 次 `*_pool_meta` SELECT**；为空时才查 meta / plan 回退。
   - 对抗审查结论：全仓 `SiteSubscriptionPoolMeta` / `SitePlanPoolMeta` 其余写入点均为提醒闩锁（`expiry_remind_stage`、`low_balance_reminded`）懒创建，不修改已有池的 `pool_kind`，不会与主表双写冲突。已实测合并后 `0.0.489` 新增的 `tokenplan` 通知作用域（`meta.site_key='tokenplan'` 提醒行）与主表读取完全兼容（`TestTokenPlanNotifyScope*` 全过）。
4. **不可变发放溯源表 `apiduo_site_pool_grants`**
   - 解决「续费/合并把临时 `user_subscriptions` 行删掉并合并进目标池，导致订单找不到最终承接池」的溯源断链问题。
   - 三类事件同事务落库，按 `event_key` 唯一键 `ON CONFLICT DO NOTHING` 幂等：
     - `purchase`：`event_key='purchase:sub:<id>'`，记录 `order_id`/`trade_no`（由 `CompleteSubscriptionOrder` 通过事务 context 注入）、`delta_quota`、初始 `end_time` 与冻结 `model_rates`/`quota_per_credit`/`pool_kind` JSON 快照。
     - `merge`：`event_key='merge:target:<targetId>:src:<临时id>'`，`user_subscription_id` 指向**合并后存活的目标池**，记录合并前后 `amount_total` 与 `end_time`、订单 ID/流水号。
     - `admin_adjust`：`event_key='admin_adjust:<idempotency_key>'`，同时记录 `requested_delta_quota`（请求扣减意图）与 `delta_quota`（真实生效变动，含下限 1 钳制时的实际差值）。
5. **请求级选池缓存与 `EffectiveWindowLimits`（Lua 与 Gate 零改动）**
   - `resolveSitePoolContextForToken`（鉴权阶段已查出用户全部活跃池）将结果拷贝存入 `UserSubscription.CachedSitePools`（`gorm:"-" json:"-"` 非持久化字段，仅当前 HTTP 请求上下文传递，不做跨请求缓存）；`ApplySiteCreditBillingForRequest` 通过 `loadActivePersonalPoolsForRequest` 优先复用该列表（再次按 `site_key`/`status`/`end_time` 过滤，缺失时回退 DB），消除计费阶段重复的活跃池 `SELECT`；进入资金事务后仍由 Gate 实时锁行结算，并发安全不变。
   - `EffectiveWindowLimits(sub)` 统一按 `window_mode` 输出窗口上限：`exempt` 恒返回 `(CreditPackWindowQuotaSentinel, CreditPackWindowQuotaSentinel)`（双 `1<<40` 哨兵，绝不写 0），`rolling`/空按 `CodingWindow*Quota` 返回。Lua 脚本、Gate epoch 与 `coding_*` 错误码完全未动。
   - 后台站点表单标签更新说明：「当前积分池免滚动窗，仅存档」（避免运营看到填了 5h/7d 数字被静默忽略产生误解）。

## 三、测试证据
- **三库测试（临时 MySQL 8.2 + PostgreSQL 16 + Redis 7 容器，仅绑回环 127.0.0.1 独立端口，已销毁，零接触线上库）**：
  - 新增 `model/apiduo_site_pool_main_test.go` 5 个测试（schema 补列回填幂等、主表优先 0 次 meta 查询、双写一致、购买+合并+订单溯源+调池审计、window_mode 翻译）分别在 **SQLite、MySQL、PostgreSQL 三库下全部 PASS（5/5 × 3）**。
  - 既有站点池套件（`TestPureCreditPack*`、`TestDualPool*`、`TestThreePoolKinds*`、`TestYearlyPoolCycle*`、`TestPoolKindOfSubscriptionAndAdjustAuditSafety` 等）全部 PASS，本地 `-race` 通过。
- **Gate 与 SQL 预算**：
  - `TestPreConsumeCodingPlanOnlyTouchesBoundSubscription`、`TestCodingPlanSeatConcurrency`、`TestCodingPlanGateRecoveryMatrix`（含 `sqlite`/`mysql`/`postgres` 三子库）全部 PASS。
  - **`TestCodingPlanGateScaleBench`（604,800 行规模基准）PASS（exit 0）**：`rows=604800` 总耗时 196.02s，`result=clean`、无未解封卡死。
  - `router` 包 `TestRelaySQLBudget` PASS（with/without memory cache 预算均未增加）。
- **并行 `0.0.489` 新特性回归**：合并最新 `main` 后，`TestTokenPlanNotifyScopeDefaultsDisabledAndDoesNotTouchSubscriptions` 与 `TestTokenPlanNotifyScopeSweepDeliversUSDQuotaTextAndRespectsDefaultOff` 全部 PASS。
- `go vet` 通过、`markercheck` 欠账为 0。

## 四、一键上线步骤（待并行发版窗口结束后执行）
1. 在干净主仓或 worktree 中确认线上版本与 `origin/main` 对齐后，合并 `feat/p1-pool-kind-main`（去掉提交末尾 `[skip release]` 正常提交，CI `brand-release.yml` 会自动递增生成下一 tag `apiduo-v0.0.49x` 并推 GHCR 镜像）。
2. 等 CI `Release (apiduo)` 成功后，在 `ai-prod` 执行：
   - 运行 `/opt/apiduo-cn/backup-cn.sh` 做上线前 MySQL/文件/CH 备份；
   - 使用官方带锁脚本 `/opt/apiduo-cn/deploy-apiduo-cn.sh <新版本>`（内部持 `flock` 且执行 `up -d --no-deps apiduo-cn` 与 `preflight.sh`）；
   - 确认后核对 `/opt/apiduo-cn/.env` 中 `APIDUO_IMAGE_TAG=<新版本>` 已持久化（官方脚本只临时传环境变量，不自动改写 `.env`，需手动同步固化）。
3. 启动后首次 `EnsureSiteProfileSchema` 会自动建 `apiduo_site_pool_grants` 表与 `idx_us_site_pool_active` 索引并完成存量 `pool_kind` 回填（线上当前该表仅数行，毫秒级完成；`core-4` 若有升级需求亦按同样流程对齐版本）。

## 五、回滚安全性
- 全部为加可空默认值列（带默认 `''`）、加新表、加新索引，旧代码忽略新增列与新增表，`apiduo_site_*_pool_meta` 继续双写，因此**回滚 N-1 镜像无需还原数据库**，直接 `/opt/apiduo-cn/deploy-apiduo-cn.sh <上一版本>` 即可。
