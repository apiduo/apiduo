# 网关 P1 站点积分池主表化上线报告（0.0.490）

- 上线时间：2027-01-01 20:13（GMT+8）
- 上线实例：`apiduo.cn`（容器 `apiduo-cn`，镜像 `ghcr.io/apiduo/apiduo:0.0.490`）
- 合并提交：`437589a55`（`merge(sites): P1 pool_kind/window_mode 主表双写、发放流水表与选池收敛合入 main`）
- 发版 tag：`apiduo-v0.0.490`（CI Run `53136044661`，全部步骤通过，含 SQL 预算 / 任务筛选 / MCP / markercheck / 镜像冒烟）
- 状态：已上线、已固化 `.env`、线上实测通过。

## 一、上线范围与改动摘要

本轮将网关 P1 第 8 项（站点积分池 `pool_kind` / `window_mode` 落主表与选池收敛）合入 `main` 并发布 `0.0.490`：

1. **主表标量列**：`subscription_plans`、`user_subscriptions` 各新增 `pool_kind varchar(32) NOT NULL DEFAULT ''` 与 `window_mode varchar(24) NOT NULL DEFAULT ''`。非站点订阅/套餐保持空串，逻辑零变化。
2. **双写与幂等回填**：
   - `SetSitePlanPoolKindTx` / `setSubscriptionPoolKindTx` 在写 `apiduo_site_*_pool_meta` 的同一事务内双写主表。
   - `CreateUserSubscriptionFromPlanTx` 在 struct 上直接写入 `PoolKind` 与 `WindowMode`（站点池恒为 `exempt`）；`MergeSiteEntitlementPoolTx` 首次建池与合并分支均写 `pool_kind` / `window_mode`。
   - 启动期 `EnsureSiteProfileSchema()` → `ensureSitePoolTables()` → `ensureSitePoolMainSchemaOnce()` 在 `model.InitDB()` 内同步执行（早于 HTTP 监听），幂等补齐列、建表、建索引并只回填 `pool_kind=''` 且 `site_key<>''` 的行（绝不覆盖并发新写值）。
3. **读路径主表优先**：`PoolKindsForUserSubscriptions`、`PoolKindsForPlans`、`PoolKindOfPlan`、`PoolKindOfSubscription`、`poolKindOfPlanTx`、`poolKindOfSubscriptionTx` 与合并候选过滤均先读主表 `pool_kind`；主表值合法时 **0 次 `pool_meta` SELECT**。
4. **发放溯源表 `apiduo_site_pool_grants`**：购买（`purchase`）、合并（`merge`）、后台调池（`admin_adjust`）均同事务写入不可变流水，`event_key` 唯一约束幂等（`uq_sp_grant_event`）。合并事件挂在最终承接池 `target.Id` 上，记录被删除临时行来源 `src:<subId>`、订单号/`trade_no`、前后额度与冻结费率快照，解决「合并删除临时订阅行后订单→池断链」。
5. **选池收敛与窗口翻译**：
   - 鉴权 `resolveSitePoolContextForToken` 把本请求已加载的活跃池存入 `UserSubscription.CachedSitePools`（`gorm:"-"` 非持久化，仅单请求复用，不跨请求缓存）；`ApplySiteCreditBillingForRequest` 复用时再按当前时间/status/席位过滤，查空自动回源。资金并发仍由 Gate 锁行保证。
   - `EffectiveWindowLimits` 统一按 `window_mode` 返回窗口上限：`exempt` 恒返回双 `1<<40` 哨兵，Lua 与 Gate 代码零改动。
   - 管理后台两个窗口输入框 Label 明确标注「当前积分池免滚动窗，仅存档」，避免运营误解。
6. **上游合并面**：新字段放进 `model/subscription.go` 既有 `APIDUO:coding-plan` 块，订单上下文放进既有 `APIDUO:order-plan-snapshot` 块；`markercheck` 新增文件/块/删除行均为 0，仅 `added` +12 行并已认账至 `.apiduo/merge-budget.txt`（28784）。

## 二、上线前测试证据

- 本地（worktree）：
  - `go vet ./model/ ./service/` 通过；`markercheck` 0 欠账。
  - 站点池/三池/加量包/年池/调池、tokenplan 通知作用域与提醒回归全部通过；`service` 新增缓存复用与选池 0 meta 测试通过。
  - CI 门禁四项（`router/TestRelaySQLBudget`、`controller/TestTaskLogFilter`、`mcp` 全量、`markercheck`）推送前本地全绿，CI 上也全部通过。
  - 前端改动仅 2 处中文 Label 文案，`apiduo-sites/index.tsx` 无类型错误。
- 三库与规模验证（`ai-prod` 独立回环端口临时 MySQL 8.2 / PostgreSQL 16 / Redis 7 容器，测完已销毁，未碰线上库）：
  - 新增 5 项 P1 测试（回填幂等、主表读 0 meta 查询、双写一致、购买/合并/调池流水溯源、窗口模式翻译）在 SQLite / MySQL / PostgreSQL **三库全部 PASS**；本地 `-race` 通过。
  - 既有站点池套件、`TestRelaySQLBudget` 全过。
  - Gate 代表矩阵（预扣隔离、席位并发、恢复重建，跨三库）全过。
  - `TestCodingPlanGateScaleBench` **604,800 行**规模基准 PASS（`rc=0`，`result=clean`）。
  - 已合并最新 `origin/main`（含 `0.0.489`）零冲突后再次验证。

## 三、部署过程与备份

1. 合并前确认 `origin/main` 自 `880677311`（19:53 文档提交）后无新代码推送，并行会话无在跑 CI，部署锁空闲。
2. 推送合并提交 `437589a55` 至 `main`（不带 `[skip release]`），CI 自动递增生成 `apiduo-v0.0.490` 并推送 GHCR 镜像（用时 5m38s）。
3. 部署前再次确认线上仍为 `0.0.489`、部署锁未被持有。
4. 执行官方 `/opt/apiduo-cn/backup-cn.sh`：
   - 退出码 `0`，备份目录 `/www/backup/apiduo-cn/20270101-201213`（31MB，MySQL + `/data` + ClickHouse 校验通过）。
   - 另存 `.env` 备份 `/opt/apiduo-cn/.env.bak-before-0.0.490`。
5. 执行官方带锁脚本 `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.490`：
   - 退出码 `0`，`preflight.sh --log-ready` 输出 `LOG_READY_OK`。
   - 手动固化 `/opt/apiduo-cn/.env` 中 `APIDUO_IMAGE_TAG=0.0.490`（防 compose 下次 up 回退版本）。
   - 未触碰 `apiduo-cn-mysql`、`apiduo-cn-clickhouse`、11 站 BFF 或其它业务容器。

## 四、线上实测结果（0.0.490）

| 检查项 | 实测结果 |
| --- | --- |
| 公网 `https://apiduo.cn/api/status` | `success: true`、`version: "0.0.490"`，容器状态 `healthy` |
| 新列落库 | `subscription_plans`、`user_subscriptions` 各含 `pool_kind varchar(32)`、`window_mode varchar(24)`，默认空串 |
| 新表与唯一索引 | `apiduo_site_pool_grants` 已建，含 `uq_sp_grant_event` 唯一索引 |
| 复合索引 | `user_subscriptions.idx_us_site_pool_active(user_id, site_key, pool_kind, status, end_time)` 已建 |
| 套餐回填 | 9 个站点套餐（id 69–77，`workbuddy`）全部精确回填：`subscription×3 / topup×3 / yearly×3`，`window_mode='exempt'`，与 `apiduo_site_plan_pool_meta` 一致 |
| 主站 Token Plan 订阅隔离 | `user_subscriptions` 4 行主站订阅（`site_key=''`）`pool_kind`/`window_mode` 保持 `''`，零误标 |
| 启动与运行日志 | 部署后近 5 分钟日志中 `panic` / `Unknown column` / `doesn't exist` / `fatal` 计数为 **0** |
| 真实模型调用与子账号扣费 | 用译桥子账号 Key（uid `262747`）调 `POST /v1/chat/completions` 返回 **200**（约 2.7s）；`users.used_quota` 增量：`262747` **+2**，11 个采购子账号外备用总池 `262731` 增量 **0** |

线上未新建测试用户、测试订单或测试订阅，无残留数据需要清理（仅产生一笔真实子账号 2 quota 的消费日志）。

## 五、回滚方案与注意事项

1. **回滚方式**：MySQL DDL 全部 Expand-only（新增可空/带默认值的列与新表，旧代码不感知新列但 GORM `SELECT *` 会自动忽略不存在于 struct 的列？——**注意**：旧代码 `SELECT *` 查出 `pool_kind` 列时，GORM 扫描到 `UserSubscription` struct 若无该字段会直接忽略，因此**回滚 N-1（`0.0.489`）安全**）。
   - 操作：`cd /opt/apiduo-cn && bash ./deploy-apiduo-cn.sh 0.0.489`，随后把 `/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG` 改回 `0.0.489`。
   - 新列与新表在回滚后留存不影响旧版本运行；切勿 DROP 列。
2. **后续观察项**：
   - 主表 `pool_kind` 优先读已生效，若未来有人绕过 `SetSitePlanPoolKindTx` / `setSubscriptionPoolKindTx` 直接 SQL 改 `apiduo_site_*_pool_meta.pool_kind`，主表不会自动同步（所有代码内写入点已核实走双写或只补闩锁不改 `pool_kind`）。
   - `apiduo_site_pool_grants` 自本次上线起只记录上线后发生的购买、合并与调池事件（历史购买流水不做猜测性回填）。
   - BFF 侧 P2（切读退役 `api_window_usage` 等旧表）仍需等双写满 7–9 天且影子比对 `mismatches=0` 后再做，与本次网关发版独立。
