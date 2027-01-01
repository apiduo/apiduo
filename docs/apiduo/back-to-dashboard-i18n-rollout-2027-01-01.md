# 「返回控制台 → 返回仪表板」翻译去重上线与全链路 E2E 报告（0.0.482，2027-01-01）

## 1. 改动内容
- 用户确认将 Token Plan 控制台侧栏「← 返回控制台」改为「← 返回仪表板」（解决顶栏「控制台」与侧栏「返回控制台」字面撞车且同指 `/dashboard` 的问题）。
- 提交 `8da505491`（推 `origin/main` 触发自动发版 `apiduo-v0.0.482`，GitHub Actions run `53116659664` 全绿）。
- 仅修改 apiduo 自有 i18n 覆盖层（上游 `web/src/i18n/locales/*.json` 零改动，合并预算 `merge-budget.txt` 零增长，`markercheck` 通过）：
  - `web/src/i18n/apiduo/zh.json`：新增 `"Back to Dashboard": "返回仪表板"`
  - `web/src/i18n/apiduo/zh-TW.json`：新增 `"Back to Dashboard": "返回儀表板"`
  - `web/src/i18n/apiduo/vi.json`：新增 `"Back to Dashboard": "Quay lại Dashboard"`（上游越南语把 Dashboard 和 Console 都译成了 `Bảng điều khiển`，一并消除同类撞车；其余 5 语上游译文本就不与 Console 撞车，保持原样）
- 新增回归测试 `web/src/i18n/__tests__/back-to-dashboard-label.test.ts`。
- 本版本同时包含并行会话已发版但未部署到 `apiduo.cn` 的 `0.0.481`（站点积分池计费安全 P0：缺费率 fail-closed、逐池独立估值选池、池类型回退与调池审计修正）。
- 备注：`src/i18n/__tests__/apiduo-locales.test.ts` 在基线 `origin/main` 上原本就有 3 条历史欠账失败（`en.json` 旧有的 `mcp.*` 带前缀键及 14 个与上游同值的冗余英文键），本次未新增任何该类失败。

## 2. 部署
- 目标：`ai-prod` 容器 `apiduo-cn`（服务 `apiduo.cn`、`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`）。
- 流程：部署前核验线上为 `0.0.480` 且无并发部署 → 备份 `.env`（`.env.bak-before-0.0.482`）→ 更新 `APIDUO_IMAGE_TAG=0.0.482` → `./deploy-apiduo-cn.sh 0.0.482`（内部 `up -d --no-deps apiduo-cn`）。
- 结果：容器 `healthy`，内置日志就绪检查 `LOG_READY_OK`，`preflight.sh` `OK=43 WARN=1 FAIL=0`（WARN 经核查为近 1 小时外部未鉴权 `POST /v1` 返回 403/429 未计费所致，日志链路正常，本次真实扣费测试已证实 ClickHouse 实时落库正常）。

## 3. 线上前后端端到端测试（真实生产环境，16/16 PASS）
测试使用临时创建的两个账号（普通管理员 `role=10` 与普通用户 `role=1`）及临时发放后销毁的订阅池/Key，不改动任何在售套餐价格或真实用户数据。

| 编号 | 验证项 | 结果 |
|---|---|---|
| 0 | `https://apiduo.cn/api/status` 返回 `0.0.482` | PASS |
| B1 | 管理员浏览器表单登录 `apiduo.cn/sign-in` HTTP 200，拿到有效 `access_token` | PASS |
| B2 | 管理员调后端 API 给测试用户发放月付池(69) + 2 次加量包(72)：正确形成 2 个独立池（月付池 20,000 积分、加量包池合并 12,000 积分），`site_pools` 汇总与优先级排序正确 | PASS |
| F1 | 普通用户访问 `/sign-in?redirect=%2Fcoding-plan%2Fconsole` 登录后精确回跳到 Token Plan 控制台 | PASS |
| F2 | **本次改动**：Token Plan 控制台侧栏返回键显示为「返回仪表板」，页面不再出现「返回控制台」 | PASS |
| F3 | 点击侧栏「返回仪表板」真实跳转至 `/dashboard/overview` | PASS |
| F4 | 超管账号进入系统设置（`/system-settings/site/coding-plan`），侧栏返回键同样显示「返回仪表板」（普通管理员被守卫拦至 `/403` 属预期权限控制） | PASS |
| F5 | 积分站控制台展示积分池余额总览；UI 点击「到期与余额提醒」开关与后端 `remind-pref` 双向同步（`true → false`） | PASS |
| B3 | 用户 API 创建 `sk-coding` Key（`POST /api/apiduo/coding-plan/tokens`）返回有效 `sk-` 明文 Key | PASS |
| E1 | 用该 `sk-coding` Key 分别在 `apiduo.cn` 与 `workbuddy.apiduo.cn` 发起真实 `/v1/chat/completions` 推理均 HTTP 200，且**只扣月付池（delta 633 quota）而不动加量包池（delta 0）** | PASS |
| E2 | 上述 2 次推理请求在数秒内全部落库 ClickHouse `logs`（`type=2` 计费日志 count=2），日志链路正常 | PASS |
| E3 | `GET /api/apiduo/coding-plan/pool-balances` 返回 200 `success:true` | PASS |
| E4 | Studio 独立站（image、future）`/api/bootstrap` 正常响应（不受网关重启影响） | PASS |
| F6 | 全程浏览器无未捕获 JS 异常 | PASS |
| Z | **0 残留清理**：测试用户、`user_sessions`、`user_subscriptions`、池 meta、Key、`remind_prefs` 及 ClickHouse `logs`/`audit_logs` 中本次测试记录全部清零（核验为 0）。顺带发现生产库存在历史遗留的孤儿记录（`apiduo_site_subscription_pool_meta` 1 行、`apiduo_site_user_remind_prefs` 5 行，非本次产生，未做处理） | PASS |
