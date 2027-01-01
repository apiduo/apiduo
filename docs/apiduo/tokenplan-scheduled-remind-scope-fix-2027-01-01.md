# Token Plan 定时提醒全量扫描漏扫修复报告（2027-01-01）

## 1. 问题根因

线上验证第 4 项（`0.0.489` Token Plan 通知纳管）时发现：

`service/apiduo_site_pool_remind.go` 的 `runSitePoolRemind(ctx, onlySiteKey)` 在**全量模式**（后台 5 分钟定时任务 `site_pool_remind`、后台不带 `site_key` 手动执行）下，直接查询：
`WHERE site_key <> '' AND coding_enabled = 1 AND status = 'active' AND end_time > now GROUP BY site_key`。

而 Token Plan 门面作用域对应的订阅全部是 `user_subscriptions.site_key = ''`：
- 提醒预览接口（`AdminPreviewSitePoolReminders`）走的是 `model.ListActiveSitePoolSiteKeys(ctx)`——该函数会在存在窗口订阅时追加 `TokenPlanNotifySiteKey = "tokenplan"`；
- 但定时任务执行器 `runSitePoolRemind` 没有复用该枚举函数，候选 `siteKeys` 里**永远没有 `tokenplan`**。
- 原单测 `service/apiduo_tokenplan_notify_test.go` 只覆盖了 `RunSitePoolRemindForSite(ctx, model.TokenPlanNotifySiteKey)`（指定站点分支），未覆盖全量入口 `RunSitePoolRemindOnce`。

后果：即使运营在「站点矩阵 → Token Plan」把 `enabled` 改为 `true`，后台定时任务也永远不会给 Token Plan 用户发送到期/低额提醒（只有预览、手动带 `?site_key=tokenplan` 才会生效）。

## 2. 修复方案

仅修改 apiduo 自有文件 `service/apiduo_site_pool_remind.go` 的候选站点枚举分支：

- `onlySiteKey` 为 `tokenplan`（显式指定 Token Plan）：保持原逻辑，即使无活跃订阅也返回 `[tokenplan]`。
- `onlySiteKey == ""`（全量扫描）：改为直接复用 `model.ListActiveSitePoolSiteKeys(ctx)`，使**定时执行器与提醒预览共用同一份作用域键真源**，保证「预览能看到、调度器就必会扫」。
- 指定其他真实站点（`onlySiteKey != ""`）：行为完全不变。

不改动：`user_subscriptions.site_key`、积分权益版本、窗口、额度、模型倍率、`tokenplan` 默认 `enabled=false` 保护，也不碰定时任务默认开启状态。

上游合并面预算：**0 增长**（`504 / 2482 / 28784 / 9003` 完全不变，`markercheck` 通过）。

## 3. 单元测试

新增 `service/apiduo_tokenplan_scheduled_remind_test.go`（3 个测试函数，TDD 先红后绿）：

1. **`TestRunSitePoolRemindOnceIncludesTokenPlanScope`**
   - 修复前在 `0.0.490` 基线上运行失败：`res={SitesScanned:0 Expiry7dSent:0 ...}`、`uExpiry` 收到 0 条通知（精确复现线上漏扫）。
   - 修复后验证：
     - `RunSitePoolRemindOnce` 对窗口订阅真实投递 `expiry_7d` 提醒，文案含 `Token Plan 订阅`、`$50.00`（美元量纲而非积分）与 `https://tokenplan.apiduo.cn/console`；
     - 低余额窗口订阅（余量 4% < 10%）收到 `$8.00` 低额提醒；
     - 用户 `remind_off=1`（opt-out）与已过期订阅收到 0 条；
     - 闩锁 meta 写入 `site_key='tokenplan'`，订阅行 `site_key` 仍为 `''`、`entitlement_version` 仍为 `0`；
     - 立即二次全量扫描幂等不重发；
     - 运行时 `remind_off` 切换立即生效（opt-out 期间不领闩锁，重新 opt-in 后可正常补发）。
2. **`TestRunSitePoolRemindOnceTokenPlanDefaultOffAndNoWindowSubs`**
   - `tokenplan` 配置 `enabled=false`（默认/未开启态）时，即使订阅同时满足到期与低额阈值，全量扫描也发送 0 条且不写任何闩锁 meta；
   - 无活跃 `site_key=''` 窗口订阅时，`ListActiveSitePoolSiteKeys` 不返回 `tokenplan`。
3. **`TestRunSitePoolRemindOnceMixedCreditSiteAndTokenPlanIsolation`**
   - 同一用户同时持有真实积分站加量包池与 Token Plan 窗口订阅时，一次全量扫描分别收到 2 条独立通知：Token Plan 通知含美元与 `tokenplan.apiduo.cn` 链接、积分站通知含积分，互不串桶；两侧 meta `site_key` 各自独立。

本地验证结果：
- 新增测试连跑 3 次全通过；
- `go test ./service/ -count=1` 整包通过（约 24.1s）；
- `go vet ./service/` 通过；
- `go run ./tools/markercheck` 通过，合并预算零增长。

## 4. 提交与发布

- 代码提交：`10405d9fa`（`fix(notify): include Token Plan scope in full reminder sweep`），推 `main`。
- CI `brand-release.yml` 运行 `53142277666` 全部成功（含 markercheck、SQL 预算门禁、MCP 测试、镜像冒烟与 GHCR 推送），产出镜像 **`ghcr.io/apiduo/apiduo:0.0.491`**。
- 21:10 在 `ai-prod` 先执行 `backup-cn.sh`（备份编号 `20270101-211025`，31MB）后通过 `deploy-apiduo-cn.sh 0.0.491` 部署，并将 `/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG` 固化为 `0.0.491`。
- 部署时触发一次停机对账留痕（旧进程 `SHUTDOWN_TIMEOUT_SECONDS=60` 排空超时触发 `RecordForcedLogShutdown`）。已核查停机窗口 nginx 无任何推理请求、`subscription_pre_consume_records` 无未结算预扣、Redis 无 `settle_pending`，确认 0 资金风险后按规程改名为 `.pending.resolved` 并重启单容器刷新内存标记（该保守机制仅阻止历史日志清理、不阻断用户推理计费）。
- 21:16 并行会话将其 `0.0.492`（已合入 `10405d9fa`，包含本修复）部署到 `ai-prod`，当前线上运行 `0.0.492` 且 healthy，`preflight` 为 **`OK=44 WARN=0 FAIL=0`**，`/opt/apiduo-cn/.env` 为 `APIDUO_IMAGE_TAG=0.0.492`。
- `core-4`（`tokenduo.cn`/`jieapi.cn`）保持原版本未动（Token Plan 通知作用域此前在 `core-4` 默认 `enabled=false`，升级不影响任何自动提醒）。

## 5. 线上端到端验证（全量入口实测）

在 `ai-prod`（运行含本修复的版本）上执行线上实测（全程对存量 4 个窗口订阅零外发：测试期间临时设置 `tokenplan` 阈值 `expiry_days=[1]`、`low_balance_percent=5`，而 4 个存量订阅到期余量均在 15.7 天以上、余额比例 ≥64.7%）：

- 通过官方接口为 2 名新建测试用户发放窗口订阅（`site_key=''`、`entitlement_version=0`），其中 `u1` 未 opt-out、`u2` 显式 `remind_enabled=false`；
- **调用不带 `site_key` 的全量入口** `POST /api/apiduo/admin/site-pools/remind`（内部直接调用 `RunSitePoolRemindOnce`，与后台 5 分钟定时任务完全同源）：
  - 返回 HTTP 200，`res.sites_scanned=1`（成功扫到 `tokenplan` 作用域，修复前为 `0`）；
  - 只为 `u1` 发起提醒投递（`u1` 命中 1 次投递，`u2` opt-out 为 0 次投递）；
  - `u1` 的闩锁 meta 以 `site_key='tokenplan'` 建档；测试 webhook 因云安全组拦截公网 8080 入站 TCP 连接而超时未达，系统按设计**自动释放闩锁**（`expiry_remind_stage` 回到 `0`，保证下轮定时任务可重试）——同时验证了认领与失败释放两条路径；
  - 存量用户 meta/闩锁 `SUM(expiry_remind_stage)`、`SUM(low_balance_reminded)` 前后完全一致（全 `0`）；
  - 订阅行 `site_key` 仍为 `''`、`entitlement_version` 仍为 `0`。

测试后清理核对：
- 全部测试用户、订阅、token、session、meta、偏好行精确删除，残留 `0`、孤儿 meta `0`，原订阅总数保持 `4`；
- 临时 webhook 进程已终止、临时日志文件已删除；
- `tokenplan` 通知配置已恢复测试前基线：`enabled=0, expiry_days_json='[7,1]', low_balance_percent=10, allow_sms=1`。

## 6. 运营须知

修复合入后，后台定时任务确实会扫描 `tokenplan` 作用域，但**默认仍 `enabled=false` 不会给任何用户发提醒**。若需开启自动提醒：
1. 超管进入 `apiduo.cn` → 独立站矩阵 → `Token Plan` 行「配置」；
2. 配置到期提醒天数、低余额百分比与通知渠道（邮箱/Webhook；平台短信凭据未就绪时保持关闭 SMS）；
3. 打开「启用提醒」保存。用户在 `tokenplan.apiduo.cn` 控制台可随时自行关闭个人提醒。
