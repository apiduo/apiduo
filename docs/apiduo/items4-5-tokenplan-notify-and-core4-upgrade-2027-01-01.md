# 第 4、5 项上线报告：Token Plan 通知纳管 + core-4 升级到 0.0.489（2027-01-01）

## 1. 总览
- **第 4 项（`tokenplan.apiduo.cn` 纳入统一通知配置与用户提醒开关）**：发版 **`0.0.489`**（提交 `816f15c73`，GitHub Actions run `53131416796` 全绿），已部署 `ai-prod` `apiduo-cn`（服务 `apiduo.cn`、`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`）。部署后 `preflight.sh` `OK=44 WARN=0 FAIL=0`。
- **第 5 项（`core-4` 从 `0.0.416` 升级到 `0.0.489`）**：已完成生产隔离副本预演与正式切换，`tokenduo.cn`（`surface=coding`）与 `jieapi.cn`（`surface=full`）当前均运行 **`0.0.489`**。

## 2. 第 4 项设计要点与实现（保持存量窗口订阅零变更）
调研确认积分站档案（`SiteProfile`）发布流会强制把绑定套餐改成 `entitlement_version=1`（纯积分池、清除 5h/7d 窗口限制），且代码明确规定 `APIDUO_CODING_HOSTS` 静态域名不可被积分档案认领。因此未将 `tokenplan` 强行塞进积分档案，而是引入**「仅通知」门面作用域（`TokenPlanNotifySiteKey = "tokenplan"`）**：

- **零计费/套餐改动**：`user_subscriptions.site_key` 保持 `''`、`entitlement_version` 保持 `0`、5h/7d 窗口与 Gate 完全不动；不创建积分套餐绑定，不修改前端皮肤。后端显式拦截对 `tokenplan` 的 draft/preflight/publish/rollback/enabled/plans 调用（HTTP 400 `TOKENPLAN_NOTIFY_ONLY`）。
- **默认关闭防误发**：`tokenplan` 通知配置在数据库中无记录时，`LoadSiteNotifyConfig` 返回 `Enabled=false`（其他真实积分站仍保持原有默认开启规则），必须由管理员在后台显式开启并保存后才定时发送提醒。
- **查询映射**：`model/apiduo_gateway_notify_scope.go` 提供 `ScopeClaimSitePoolExpiryAlerts` / `ScopeClaimSitePoolLowBalanceAlerts` / `ScopePreviewSitePoolReminders`，对 `tokenplan` 映射到 `user_subscriptions.site_key = '' AND coding_enabled = true` 的订阅查询，提醒闩锁（`expiry_remind_stage` / `low_balance_reminded`）写入 `apiduo_site_subscription_pool_meta`（`site_key='tokenplan'`），完全复用既有的 `SiteUserRemindPref` 用户开关。
- **文案与链接准确**：窗口订阅提醒文案按真实美元额度展示（`$xx.xx`，`QuotaPerUnit` 换算），池名显示「Token Plan 订阅」而非「加量包池」，控制台链接指向 `APIDUO_CODING_PUBLIC_ORIGIN`（`https://tokenplan.apiduo.cn/console`）。
- **接口与前端**：
  - 站点矩阵 `GET /api/apiduo/admin/sites` 追加只读条目 `tokenplan`（`kind='gateway_surface'`, `notify_only=true`）。后台 `/sites` 页面显示该条目，点「配置」进入仅通知配置视图（`GatewaySurfaceNotifyView`），不展示积分套餐/皮肤/发布按钮。
  - `GET/PUT /api/apiduo/coding-plan/remind-pref` 在 `site_key` 为空且请求 Host 属于 coding 门面时自动落到 `tokenplan`（修复了此前报 `site_key required` 的问题）。
  - Token Plan 控制台（`tokenplan.apiduo.cn/console` 等静态门面）在有活跃订阅时展示 `TokenPlanRemindSwitchCard`（`data-testid="token-plan-remind-switch-card"`），用户可自行开关个人提醒；复用现有 7 语词条，零新增 i18n 键，合并预算零增长。

## 3. 第 5 项升级过程与证据（`core-4`：`0.0.416` → `0.0.489`）
### 3.1 预演（完全隔离环境，零生产写入）
- **副本资源**：在 `core-4` 创建临时 MySQL 库 `jieapi_rehearsal_485`（89 张业务表全量结构 + 除 11.29GB `billing_statement_lines` 历史账单明细外的全量真实数据）、独立 ClickHouse 库 `new_api_logs_rehearsal_485`、独立 Redis **db13**，预演容器 `jieapi-rehearsal-485` 绑定 `127.0.0.1:3015`，`NODE_TYPE=master`。
- **副作用隔离**：预演库内关闭 Turnstile/自动测试/SMTP，环境变量设 `CHANNEL_UPDATE_FREQUENCY=0`、`CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_ENABLED=false`、`SITE_POOL_REMIND_TASK_ENABLED=false`，确保不触发 Codex 凭证自动刷新等外呼任务。
- **迁移与回归结果**：
  - `0.0.487` 与最终 `0.0.489` 迁移均 6 秒左右完成，无报错；CH `logs` / `audit_logs` 自动建表成功。
  - 密码双格式兼容验证：bcrypt 老用户密码登录 HTTP 200；argon2id（`$argon2id$v=19$m=19456,t=2,p=1`）密码注册+登录 HTTP 200。
  - 老 `sk-` Key（48 位完整 Key）直接请求 `/v1/models` 返回 HTTP 200（33 个模型可用）。
  - 真实推理 `glm-5.3-flash` 返回 HTTP 200 与模型内容，用户额度精确扣减（`used_quota=9`）、`tokens` 余额同步扣减，ClickHouse 副本库落库 `type=2` 日志；**生产 ClickHouse `new_api_logs` 中预演用户记录数为 0**。
  - 用户/令牌/渠道/订阅/日志/出账（`GET /api/billing/statements?period=2026-10` 返回冻结账单）等管理 API 全部 HTTP 200。

### 3.2 正式切换与回滚预案
- **备份**（均通过 `gzip -t` 完整性校验，保存于 `core-4`）：
  - 全库备份（含 2353 万行账单明细）：`/www/backup/jieapi-cn-upgrade/pre-20270101-191229/mysql.sql.gz`（906 MB，升级前 19:12 完成，零错误）。
  - 全业务表快照（不含账单明细）：`/www/backup/jieapi-cn-upgrade/inc-20270101-193528/business_tables.sql.gz`（29 MB，19:35 完成）。
  - 切换后最新关键表快照（用户/令牌/订阅/订单/渠道/Options 等 13 张表）：`/www/backup/jieapi-cn-upgrade/final-20270101-193601/critical_tables_full.sql.gz`（4.2 MB）。
  - 旧配置：`docker-compose.yml`（原 `0.0.416`）、`app.env`、nginx vhost 均已备份。
- **生产 `app.env` 变更**：仅追加一行持久化的 `APIDUO_PHONE_PEPPER`（`openssl rand -hex 32` 生成，64 字节），其余配置、`.env` 变量、Redis db8、CH `new_api_logs` 库名保持不变。
- **切换步骤与耗时**：
  - 开启已有 nginx 维护开关 `/www/wwwroot/.jieapi-maintenance.on`（切换瞬间请求返回结构化 503），执行 `docker-compose up -d --no-deps apiduo`（未使用 stop-then-up）。
  - 镜像通过 `ghcr.nju.edu.cn` 拉取，digest 与 `ghcr.io` 官方 digest **完全一致**（`sha256:129ab7f9e6aabfe53acf8bb387be4cf67781d9fdb752fe77ad42285309c82958`）。
  - 从执行 `docker-compose up -d` 到新容器内 `0.0.489` 就绪共 **约 14 秒**；随后删除维护标记文件恢复接流。
  - 生产 ClickHouse `logs` 表此前已具备新版 `ReplacingMergeTree` 排序键与 180 天 TTL 及全部必需列，启动时走 **fast-path 秒过**，无需重写 4900 万行日志，未设置 `LOG_SQL_CLICKHOUSE_MIGRATE`。

### 3.3 切换后线上验证
- `tokenduo.cn` 与 `jieapi.cn` 的 `/api/status` 均返回 `version=0.0.489`，`surface` 分别为 `coding` 和 `full`。
- 切换后生产流量正常：ClickHouse `new_api_logs.logs` 近 2 分钟持续写入约 **650–750 条**真实消费日志，审计 outbox 与任务计费 outbox 未投递（pending）均为 **0**，`log_spool` 读写 offset 实时追平文件末尾。
- 线上端到端测试（临时账号用后已删，`users` 残留为 0）：
  - `tokenduo.cn` 落地页按钮修复（第 2 项）首次生效：未登录全页仅 1 个带 `redirect` 的登录链接，Hero 为「立即订阅 + 快速开始」，点 Lite「立即订阅」→ 登录 → 自动弹出 Lite 购买弹窗（含支付金额与方式）。
  - `jieapi.cn` 主站修复（第 3 项）生效：登录后首屏无重复 `/dashboard`、主按钮为 `/keys`，顶栏「文档」指向 `https://docs.newapi.pro` 而非空壳 `/docs`，手机端抽屉 DOM 中仅 1 个 `/dashboard`。
  - **P0 安全加固生效验证**：仅带会话 Cookie、不带 `Authorization: Bearer` 请求 `/api/user/self` 返回 **HTTP 401**（旧版 `0.0.416` 的 Cookie 裸调路径已被关闭）。
  - 第 4 项在 `apiduo.cn` / `tokenplan.apiduo.cn`（`0.0.489`）线上验证通过：管理员列表含 `tokenplan` 只读条目、默认 `enabled=false`、乐观锁 409、发布被拒 400、用户在 `tokenplan.apiduo.cn/console` 点击提醒开关后数据库 `apiduo_site_user_remind_prefs` 中写入 `site_key='tokenplan', remind_off=1`，恢复与清理后孤儿记录为 0。

### 3.4 预演清理
预演容器 `jieapi-rehearsal-485` 已删除，副本 MySQL 库 `jieapi_rehearsal_485` 与 ClickHouse 库 `new_api_logs_rehearsal_485` 已 DROP，Redis db13 已 FLUSHDB，`/tmp/core4-rehearsal-485` 与临时脚本已全部删除。生产维护开关文件确认不存在。

## 4. 运维备注
- 本次附带发现 `core-4` 的 MySQL `billing_statement_lines` 表体积达 11.29 GB（占库体积 98%），为月度出账从 ClickHouse 逐行复制的 2026-10 与 2026-11 月账单明细，无 TTL 自动清理机制；后续如需控制 MySQL 体积，需单独制定账单归档策略（本次未做任何数据删除）。
- 回滚方式（如后续发现非预期问题）：维护模式开启 → 还原备份的 `docker-compose.yml`（镜像 `0.0.416`）→ `docker-compose up -d --no-deps apiduo` → 关闭维护模式。注意新版新增的表/列对旧版向下兼容（均为新增列/新增表，未删除旧列）。
