# `apiduo.cn` 部署与前后端端到端测试报告（0.0.470 → 线上当前运行 0.0.473）

日期：2027-01-01 11:25–12:16（GMT+8）
目标环境：`https://apiduo.cn`（`ai-prod` 容器 `apiduo-cn`）

---

## 一、最终结论

1. **部署与线上版本**：
   - 部署过程全程使用官方脚本 `/opt/apiduo-cn/backup-cn.sh`（部署前备份，31MB）与带锁脚本 `deploy-apiduo-cn.sh <version>`（自动校验 `LOG_READY_OK`），并持久化 `/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG`。
   - 本次基于 `origin/main` 构建并发布了修复版本 **`0.0.470`**（CI run `53084143677` 全绿，tag `apiduo-v0.0.470` → commit `d9fc24c35`）。
   - 测试期间并行会话连续发布 `0.0.471` / `0.0.472` / `0.0.473`，我最终按最新 `origin/main`（`aaed37e2b`）部署并核验了 **`0.0.473`**。
   - 最终线上状态：容器镜像 `ghcr.io/apiduo/apiduo:0.0.473`（digest `sha256:549afc77…`）、`healthy`、`restarts=0`、preflight `LOG_READY_OK`、`/api/status` 返回 `version="0.0.473"`；11 个 Studio BFF 独立站容器均 `healthy`、未受影响。
2. **测试结论（在最终线上版本 `0.0.473` 上完成）**：
   - 后端公网 API E2E：**25 / 25 全 PASS**。
   - 前端真实浏览器 Playwright E2E：**13 / 13 全 PASS**（严格 TLS 证书校验 `ignoreHTTPSErrors=false`、零未捕获 JS 异常）。
   - 源码单测与门禁：`-race` 新增通知回归测试全 PASS，`controller` / `service` / `router` 广谱回归全 PASS，`markercheck` 0 欠账（纯 OWN 文件，零上游合并面增量）。
   - 清理核验：MySQL 与 ClickHouse 测试用户、测试订阅、测试池元数据、测试 PAT、测试站点配置/草稿、测试日志与测试审计行**全部清零**；账务 `settlement_pending=0`。

---

## 二、第一性原理诊断与根因修复

### 1. 为什么没有直接拿本地工作区构建部署
- 本地主仓 `/Users/macstudio/WorkBuddy/apiduo` 处于历史回退态（HEAD `3c3128f53`，工作区 87 文件净删约 1.02 万行，删掉了 `site-matrix`、火山短信、按 Host 站点上下文等线上已运行功能）。
- 若按「部署本地目录」的惯性动作构建，会造成严重线上回退事故。因此从独立干净 worktree `/Users/macstudio/WorkBuddy/apiduo-verify` 固定 `origin/main` 提交执行验证、修复与构建。

### 2. 线上 `0.0.469` 真实存在的三处缺陷（复现坐实 → 根因 → 根治）

#### 缺陷 A：提醒「预览」与真实发送规则脱节（`0.0.468` 引入）
- **线上复现证据**：站点 `notify-config.enabled=false` 且用户已通过 `remind-pref` 退订的情况下，`GET /api/apiduo/admin/site-pools/remind/preview` 仍返回 **3 条**待提醒项，并把 2 天/5 天到期一律标成 `expiry_7d`。
- **根因**：预览处理器另写了一套硬编码判断（写死 `1d`/`7d`、写死全局 `10%` 低余额比例、漏掉站点 `enabled` 与用户退订过滤），未与发送引擎共用规则真源。
- **根治**：在 `model/apiduo_site_notify.go` 抽出单一真源 `PreviewSitePoolRemindersForSite` 与阈值选择函数 `pickSitePoolExpiryThreshold`，让预览与真实认领 `ClaimSitePoolExpiryAlertsForSite` 共用同一套阈值、位掩码与退订过滤；预览为纯只读（不改 `expiry_remind_stage` / `low_balance_reminded`）；`stage` 返回真实档位 `expiry_<days>d` 或 `low_balance`；支持 `site_key` 参数过滤预览与 `POST /site-pools/remind?site_key=...` 单站立即执行（`dry_run=true` 同样支持）。

#### 缺陷 B：首次保存时「回退邮件 / 回退 Webhook」开关关不掉（GORM 默认值陷阱）
- **根因**：`SiteNotifyConfig` 的 `AllowEmail` / `AllowWebhook` 带有 `gorm:"default:true"` 标签。GORM 在 `INSERT` 时发现布尔零值 `false`，会直接改写 struct 字段并用默认值 `true` 覆盖（实测连 `Select("*").Create` 都无法阻止，落库 SQL 参数里已是 `true`）。
- **影响**：管理员在 `/sites` 后台首次取消「回退邮件通知」，保存成功后数据库里仍是 `true`。
- **根治**：去掉这 4 个布尔字段上的 GORM `default` 标签，默认值统一由 Go 侧 `defaultSiteNotifyConfig` 提供。线上 E2E（A3、UI-7）已验证 `false/false/false` 首次保存与回读均为 `false`。

#### 缺陷 C：`health` 接口 `notify_no_channel` 检查死代码
- **根因**：`AdminSiteMatrixHealth` 中该检查被插到了 `if siteKey == "" { continue` 的 `continue` 之后，永远不可达；且 `all_checks_pass` 在它之前就写入 `reasons`。
- **根治**：移到可达位置，并把 `all_checks_pass` 移到所有检查之后统一判定；补齐 `guide`/`schema`/`endpoints` 自描述说明。

---

## 三、改动文件清单（全部为 OWN 文件）

提交：`f1d1fe696`（分支 `fix/site-notify-preview-consistency`）→ 合并提交 `d9fc24c35` 进入 `origin/main` 并发版 `0.0.470`，现已包含在 `0.0.473` 中。

- `model/apiduo_site_notify.go`
- `controller/apiduo_site_pool_stats.go`
- `controller/apiduo_site_agent.go`
- `controller/apiduo_site_notify_preview_test.go`（新增）
- `service/apiduo_site_notify_preview_consistency_test.go`（新增）

---

## 四、线上 E2E 验证矩阵

### 后端 API E2E（25/25 全过，公网严格 TLS）
- **A 组（配置、PAT 权限、乐观锁与布尔开关）**：`site:read` 可读不可写（403 `ACCESS_TOKEN_SCOPE_DENIED`）；首次 `allow_email=false / allow_webhook=false` 落库与回读一致；`expected_revision` 匹配递增 1→2，旧版本重放返回 HTTP `409 SITE_REVISION_CONFLICT`（`current_revision` 正确）；自定义 `expiry_days` / `low_balance_percent` 生效。
- **B 组（预览与引擎一致性）**：`remind-pref` 用户自主退订生效；预览准确按自定义 `[3,1]` 输出 `expiry_3d`、按自定义 `30%` 阈值捞出 `low_balance`、关闭站点 0 项；预览后数据库闩锁 0 变更；`POST /remind?site_key=...` 只扫描目标站（`sites_scanned=1`、`sms_sent=0`），对无通知渠道测试用户安全回滚闩锁（`skipped_no_reach=2`），**全程未向任何外部手机号/邮箱发出真实短信或邮件**；`health` 正确返回 `notify_no_channel` 与 `notify_task` 心跳。
- **C 组（三池余额、独立扣费与跨域名不拦截）**：月付/年付/加量包三池余额与临期积分计算精确；官方接口创建 `sk-coding-*` 并在 `workbuddy.apiduo.cn`、`apiduo.cn`、`tokenplan.apiduo.cn` 三个 Host 调用 `/v1/chat/completions`（`deepseek-v4.1-flash-1214`）均 HTTP 200；扣费只扣订阅池，年付池与加量包池余额分文未动。

### 前端浏览器 Playwright E2E（13/13 全过，证据目录 `docs/apiduo/e2e-site-notify-0.0.473/`）
- 管理员通过真实登录页表单登录 → 进入 `/sites` → 选测试站 → 切到「到期与提醒通知」页签。
- UI 修改到期档位 `5, 2`、低余额 `22`、模板 ID 与变量映射 `days → remain_days` 并保存：真实 PUT 200 且落库一致。
- 点击「预览参数(不发)」：页面展示脱敏号码 `138****8000` 与映射后 JSON `{"remain_days":"7"}`。
- 模拟并发外部修改后，用未刷新页面点保存：页面收到 HTTP `409 SITE_REVISION_CONFLICT`；刷新页面后显示服务端最新值 `33`。
- 在 UI 关闭全部 3 个通知渠道开关并保存：返回配置 `allow_sms/email/webhook` 全为 `false`。
- 普通用户在 `https://workbuddy.apiduo.cn/coding-plan/console?tab=usage` 看到三池余额卡（合计 `61,000` 积分）、临期琥珀色提醒横幅（6 天后到期）；点击右上角「到期与余额提醒」Switch 关闭，真实发出 `PUT remind-pref` 并落库 `remind_enabled=false`，刷新页面后保持关闭，再次点击恢复 `true`。
- 管理员与用户页面 `pageerror` 均为 0。

---

## 五、边界说明与运维踩坑备忘

- **`p0a` 凭据外带安全修复（`fix/p0a-ratio-sync-credential-egress`）在本报告撰写时尚未合入 `origin/main`**，它仍在独立分支，由对应会话自行合入发布；本次未越权合并他人未完成评审的分支。
- `origin/main` 在我发 `0.0.470` 后由并行会话继续推到了 `0.0.473`（含 P1-3 日志可见性窗口、池扣减精度保底 1 quota 等提交），线上当前版本 `0.0.473` 同时包含双方改动并通过本次全部 E2E。
- **测试限流踩坑**：网关 `CriticalRateLimit`（`CT` 桶，默认 20 次 / 20 分钟）与 `POST /api/user/login` 及敏感 PUT 共享同一客户端 IP 桶；多轮自动化高频登录/写入会触发 429。测试需控制间隔、复用 JWT，并在测试间按测试出口 IP 清理 `rateLimit:v2:ip:CT:<ip>` 键恢复测试前状态。
- **清理纪律踩坑**：共享生产库自增 ID 区间会混入并行会话的新测试用户，**严禁按 ID 范围盲删**，必须按脚本自身创建的用户名前缀（如 `e2e0470%`）或精确 ID 集合删除；ClickHouse `audit_logs` 是普通 MergeTree，查询不要加 `FINAL`。
