# apiduo.cn（ai-prod）0.0.391 → 0.0.394 上线记录

> 2026-12-24 16:12 CST。目标主机 ai-prod（`154.40.45.22`），单实例容器 `apiduo-cn`（`127.0.0.1:39047 → 3000`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.394`，index digest `sha256:c410079a657e17a11f892edf17252f460f2e9037f9d5e1b9c2070aa6a071f8c0`，
> 本地 image ID `sha256:1119f43e8e472edd459708b6cfc986f61fceafa8701e0be38530a9e45ee45dc9`（与 core-4 0.0.394 一致）。
> 说明：`ops-hosts.md` 之前记的「当前 0.0.387」已过时，部署前实际运行版本为 `0.0.391`（Up 20 hours healthy）。

## 1. 本次包含的变更

- `42bf29874`（0.0.392）：前端「额度价值 ×N」基准由 ¥10=1x 改为 **¥20=1x**（`web/.../lib/value.ts`）。
- `e3ebe30be`（0.0.393）：Token Plan 首开限购字段 `first_purchase_only`（`subscription_plans` 新列，AutoMigrate；
  `HasPriorSubscriptionPurchase`、订阅事务内校验、易支付/官方直连/Stripe/Creem/Waffo Pancake 下单前拦截、
  后台编辑开关、7 语 i18n、用户侧 `purchased_count` 0/1）。
- `9162c1c21`（0.0.393）：WorkBuddy 接入深链模板改为后台可配（`coding_plan_setting.workbuddy_link`）。
- `13a00f8f1`（0.0.394）：`first_purchase_only` 改为仅限首次购买**本计划**（按 `plan_id` 判定，购买其它档位不影响）。
- 上线后（16:18）经 apiduo.cn 管理接口 `PUT /api/apiduo/admin/coding/plans/:id` 同步 Token Plan 商业条款到 0.0.394 口径（与 tokenduo.cn 一致，模型/协议/并发/席位不动）：
  - Lite（id4）9.9 / ¥50（25,000,000 raw），5h ¥5（2,500,000）/ 周 ¥50（25,000,000），`first_purchase_only=true`、`max_purchase_per_user=1`，副标题「新客首开 · ¥9.9 享 ¥50 额度，每账号限购 1 次」；
  - Pro（id7）49 / ¥200（100,000,000，窗口=总额度）；Max（id8）199 / ¥1,000（500,000,000）；Ultra（id15）999 / ¥5,000（2,500,000,000，副标题改 ¥5,000）；Team（id9）1,999 / ¥10,000（5,000,000,000，5h/周各 1,250,000,000＝25%，10 席）。
  - 各档 `coding_models` 保留 apiduo.cn 自有 15 个模型（未覆盖为 tokenduo 的列表）；停用的 Starter 首月特价（id11）未动。
  - 回滚：如需恢复同步前配置，用该报告同目录的 `tp_apiduo_before.json`（同步前 admin/plans 响应）；DB 级可回滚 `pre-0.0.394-…` 快照。

## 2. 部署前状态与备份

- preflight：`OK=44 WARN=0 FAIL=0`；`apiduo-cn` 0.0.391 healthy；`SHUTDOWN_TIMEOUT_SECONDS=60`；`subscription_plans` 无 `first_purchase_only` 列。
- 自建快照 `/www/backup/apiduo-cn/pre-0.0.394-20261224-161224/`（权限 600）：
  `docker-compose.apiduo-cn.yml`、`deploy-apiduo-cn.sh`、`app.env`（来自 `/www/data/apiduo-cn/.env`）、
  `compose.env`（`/opt/apiduo-cn/.env`）、`inspect-apiduo-cn.json`、`status-before.json`、
  `mysql.sql.gz`（28 MB，`apiduo_cn` 整库 `--single-transaction` 逻辑备份，sha256 `1f2695686c6d4459be117d849f8bd80073bd756d017aa4e0dbaa3ed7f2607299`）。
- 另有当日例行完整备份 `/www/backup/apiduo-cn/20261224-042001/`（mysql 28.9 MB + data + CH 结构/billing）。

## 3. 上线过程

| 时刻（CST） | 步骤 |
|---|---|
| 16:12:34 | `deploy-apiduo-cn.sh 0.0.394` 启动（持部署锁） |
| 16:12:3x–16:12:5x | `docker pull`（各层增量，Digest 与 core-4 一致）；`apiduo-cn-redis` 已运行、未重启 |
| 16:12:53 | `docker compose up -d --no-deps apiduo-cn` 重建旧容器并启动新容器（单实例重创，断流约 2–3 s） |
| 16:12:53–16:12:54 | 启动日志：surface=full、MySQL 迁移（AutoMigrate 新增 `first_purchase_only tinyint(1) DEFAULT 0`）、ClickHouse logs 校验、Redis enabled、`New API 0.0.394 started` |
| 16:12:55 | 脚本健康检查通过 `version=0.0.394`（**总耗时 21 s**，含镜像拉取） |
| 16:13:51 | 容器 `healthy`，`restarts=0`；preflight 复跑 `OK=44 WARN=0 FAIL=0` |

## 4. 上线后验证

- 容器：`apiduo-cn | ghcr.io/apiduo/apiduo:0.0.394 | Up healthy`，`restarts=0`，`SHUTDOWN_TIMEOUT_SECONDS=60`，`APIDUO_SURFACE=full`。
- 状态：本地 39047、`https://apiduo.cn/api/status`（full）、`https://tokenplan.apiduo.cn/api/status`（coding，origin `https://tokenplan.apiduo.cn`）均为 `0.0.394`。
- 首页：`https://apiduo.cn/`、`https://tokenplan.apiduo.cn/` 均 200（~0.13 s）。
- 迁移：`SHOW COLUMNS FROM subscription_plans LIKE 'first_purchase_only'` → `tinyint(1) YES DEFAULT 0`；
  套餐数据未变（id4 Lite 9.9/¥20、id7 Pro 160/¥400、id8 Max 500/¥2,000、id15 Ultra 2,000/¥15,000、id9 Team 5,000/¥20,000，`first_purchase_only=0`；id11 Starter 仍 disabled）。
- 公开目录 `https://tokenplan.apiduo.cn/api/apiduo/coding-plans/public` 正常返回 5 档卡片（数据结构无回归）。
- 应用日志：无 panic/fatal/error；窗口内 nginx error log（apiduo.cn / tokenplan.apiduo.cn）无条目。
- 访问日志 16:12–16:20：`apiduo.cn.log` 1 请求 200、`tokenplan.apiduo.cn.log` 2 请求 200，**0×5xx**（低流量，样本小）。

## 5. 回滚

单实例回滚（短断流）：在 `/opt/apiduo-cn/.env` 写 `APIDUO_IMAGE_TAG=0.0.391` 后
`cd /opt/apiduo-cn && docker compose -f docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn`
（或 `APIDUO_IMAGE_TAG=0.0.391` 环境变量覆盖）。新增列可空、旧版本可忽略；如需彻底回退配置可用快照目录内 `app.env`/`compose.env`/`docker-compose.apiduo-cn.yml` 覆盖还原。

## 6. 待关注

- 本次未调整 apiduo.cn 的 Token Plan 配置：新展示基准 ¥20=1x 下，现有档位卡片倍率变为 Lite ×1、Pro ×20、Max ×100、Ultra ×750、Team ×1000（tokenduo.cn 的新定价是 tokenplan 实例的另一套数据，未同步到 apiduo.cn）。
- apiduo.cn 为单实例（无 standby），每次发版均有 2–3 s 重建断流；`SHUTDOWN_TIMEOUT_SECONDS=60` 与 core-4 一致。
