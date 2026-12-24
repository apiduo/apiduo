# 模型生命周期与促销 0.0.397 上线记录（三站）

> 2026-12-24 21:34–21:50 CST。发布 tag `apiduo-v0.0.397`（commit `89600d6a2`，Release run `51595777817`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.397`，index digest `sha256:f5d3818936d7a23d41dc84d4033af6bddee74f0b4faa0828ecd22a93cc63c3e4`，
> 本地 image ID `sha256:a45eb41ef12919595387a56e6bdc96d3f40c59c397adf055e5b0f75f1c19dd3e`（ai-prod / core-4 nju 镜像 / core-1 三方一致）。

## 发布内容

- `5f5fdfb0e feat(model-lifecycle)`：模型生命周期与促销全链路（服务端 `lifecycle`/`promo`/`price` 下发、后台活动/配置 API、闲置巡检与 coding 保护、广场徽标/促销位/外围动效、运营后台配置卡与「生命周期与促销」管理页）。
- 并入 main 的生产线提交：`82279d48a` 首开限购改为仅限首次购买本计划（按 plan_id）、`2f850fb66` 落地页首开优惠高亮与套餐卡排版对齐（i18n 冲突保留两边键）。
- main 同时包含 new-api v1.0.0-rc.53 上游合并 `256053efb` 与复核修复 `07ba37bc2`（本次首次进入生产）。
- `89600d6a2`：`TestRelaySQLBudget` 夹具补齐 pricing 快照读取的 `models`/`vendors` 表。
- 三站 schema（master 启动时 AutoMigrate）：`models` 新增 5 列（`last_used_at` / `auto_retire_pinned` / `new_promo_kind` / `new_promo_factor` / `new_promo_days`）、新表 `promotions`、`subscription_plans.first_purchase_only`。

## 1. apiduo.cn（ai-prod）

| 时刻 | 事件 |
|---|---|
| 21:39:37 | 备份 `/www/backup/apiduo-cn/pre-0.0.397-20261224-213937/`（compose / deploy 脚本 / app.env / compose.env / inspect / status-before / mysql.sql.gz 28M） |
| 21:40:2x | `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.397`：`docker pull ghcr.io/apiduo/apiduo:0.0.397` → `docker compose up -d --no-deps apiduo-cn` |
| 21:40:24 | 新容器 started（master 执行迁移） |
| 21:40:28 | health check 通过，`version 0.0.397`；随后 healthy、restarts=0 |
| 21:40:55 | `models` 5 列 + `promotions` 表已落库；options 默认 `model_lifecycle_setting` 未写（走代码默认值） |

窗口 21:39:30–21:43:00：`apiduo.cn.log` 无请求；`tokenplan.apiduo.cn.log` 2×200 + **2×502**（重建 2 秒空窗，同 0.0.396 口径）；应用日志 panic/fatal 0。

## 2. jieapi.cn（core-4，含 tokenduo.cn / chatfire.cn / test.jieapi.cn）

| 时刻 | 事件 |
|---|---|
| 21:40:58 | 备份 `/www/backup/jieapi-cn-upgrade/397-20261224-214058/`（mysql.sql.gz + compose + app.env + langfuse.env + 4 份 vhost + inspect×3 + status-before） |
| 21:41:xx | `ghcr.nju.edu.cn/apiduo/apiduo:0.0.397` 拉取，image ID 与 ai-prod 一致 → `docker tag` 为官方名；停 autoheal |
| 21:42:0x | 起旧版 0.0.396 备槽（3002）；21:42:14 四份 vhost（jieapi.cn / tokenduo.cn-ssl / chatfire.cn / test.jieapi.cn）`3000→3002` 并 reload；公网仍 0.0.396 可用 |
| 21:42:36–21:43:28 | `docker stop -t 120 jieapi-cn-apiduo`：优雅停 **52 s**（`SHUTDOWN_TIMEOUT_SECONDS=60`） |
| 21:43:29–21:43:31 | compose 两处 tag → 0.0.397；新主槽 started（master 迁移）并返回 `version 0.0.397` |
| 21:43:31–21:43:37 | 四份 vhost `3002→3000` reload；公网 jieapi.cn / tokenduo.cn 0.0.397 |
| 21:43:37–21:44:04 | 备槽重建 0.0.397 验证后停回 `Exited (0)`；autoheal 恢复 |

终态：主槽 `jieapi-cn-apiduo` 0.0.397 running、备槽 `jieapi-cn-apiduo-standby` `Exited (0)` 0.0.397、autoheal running；nginx 4 份 vhost 均 `127.0.0.1:3000`；32 worker 单世代。

窗口 21:42:00–21:44:30：

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.cn.log` | 662 | 200×650、401×1、403×9、499×2，**0×5xx** |
| `tokenduo.cn.log` | 1 | 200×1 |
| `chatfire.cn.log` | 1,711 | 200×1621、410×4、499×1、**502×85**（全部来自 47.92.249.40；窗口前 20:30–21:40 同源 894 条，既有应用层脉冲） |
| `test.jieapi.cn.log` | 0 | — |

nginx error log upstream 失败 0；应用日志 panic/fatal 0。`/data/log_spool` 新增 1 条 `log-gap-shutdown-a232d6ae…`（累计 **7 条** pending，未改动）。

## 3. jieapi.com（core-1）

带 schema 变更，按 ops-hosts 约定顺序：旧版备槽接流 → 升主槽跑迁移 → 回切 → 升备槽（不使用先升备槽的 `rolling.sh` 顺序）。

| 时刻 | 事件 |
|---|---|
| 21:44:27–21:45:19 | 备份 `/www/backup/jieapi-upgrade/schema-20261224-214427/`（mysqldump gzip 430M + compose + 3 份 nginx conf + inspect×2） |
| 21:45:19–21:45:22 | 拉取 `ghcr.io/apiduo/apiduo:0.0.397` |
| 21:45:22–21:45:25 | 主槽 3002 置 down + `0.apiduo-canary.conf` 灰度 map → 3003 + `aapi.cn.conf` / `cn.jieapi.com.conf` 切 3003，reload；公网 0.0.391 正常，旧版备槽 3003 承接流量 |
| 21:45:55 | 停 autoheal |
| 21:45:55–21:47:22 | `docker stop -t 300 jieapi-apiduo`：优雅停 **87 s** |
| 21:47:23–21:47:25 | compose tag → 0.0.397；新主槽 started（master 迁移：`models` +5 列 / `promotions` / `subscription_plans.first_purchase_only`），`version 0.0.397` |
| 21:47:53 | 主槽 healthy（restarts=0） |
| 21:47:53–21:47:57 | 三处 nginx 回切 3002 reload；公网 jieapi.com / api.jieapi.com / aapi.cn / cn.jieapi.com / tasks.aapi.cn 均 0.0.397 |
| 21:47:57–21:50:04 | 备槽重建 0.0.397 就绪（healthy） |
| 21:50:05 | autoheal 恢复 |

终态：`jieapi-apiduo` 与 `jieapi-apiduo-standby` 均 0.0.397 healthy、restarts=0、autoheal running；三处 nginx 上游回落 3002（无 down 残留）。

窗口 21:45:15–21:50:15（`jieapi.com.log`）：

| 状态 | 数量 | 说明 |
|---|---:|---|
| 200 | 599 | — |
| 400 / 401 / 403 / 429 | 4 / 4 / 1 / 2 | 常规 |
| 503 | 27 | `/v1beta/models/gemini-4-*:generateContent` 与 `/v1/messages` 应用层渠道错误（日常基线 60+/5min） |
| 502 | 1 | 21:50:02 `gemini-3.1-flash-image-preview`（应用层返回 502，nginx error log upstream=0） |
| 504 | 1 | 21:48:51 `POST /v1/chat/completions` 应用层超时 |

`aapi.cn.log` 4×200 + 2×302、`cn.jieapi.com.log` 30×200、`tasks.aapi.cn.log` 0；`jieapi.com.error.log` 窗口内 `no live upstreams / connect() failed / upstream prematurely closed` = **0**；应用日志 panic/fatal 0。

## 上线后实测（三站）

`GET /api/apiduo/admin/model-lifecycle/settings`（jump PAT）：三站均为 `new_days=14, warn_days=30, urgent_days=7, unused_days=30, grace_days=7, auto_retire_mode=execute`，`idle_scan_at > 0`，`tracking_ready=true`（进程启动 2 分钟后首轮巡检已自动完成）。

| 站点 | `/api/pricing` 模型数 | 带 lifecycle / price / promo | 巡检结果 | 后台 summary |
|---|---:|---:|---|---|
| apiduo.cn | 111 | 111 / 67 / 0 | at 1798119747，2,816 次调用，活跃 17，更新 17，143 ms | sale 102、protected 26、hidden 0、retired 0 |
| jieapi.com | 344 | 344 / 305 / 0 | at 1798120163，8,619,953 次调用，活跃 201，更新 201，1,571 ms | sale 335、protected 35、hidden 0、retired 0 |
| jieapi.cn | 83 | 83 / 69 / **2** | at 1798119929，16,137,600 次调用，活跃 72，更新 72，4,490 ms | sale 79、new 2、protected 38、hidden 0、retired 0 |

- jieapi.cn 的 2 个 new 模型为 `hy4-flash` / `hy4.1-flash`（`release_date=2026-12-24`）：`lifecycle.state=new`、`promo={source:new_model, kind:discount, factor:0.8, label:"上新特惠", groups:null, ends_at:1798646400}`；`/pricing` 页面实测显示「NEW · 新模型」「上新特惠 剩余 7 天」与划线原价 ¥0.2 → ¥0.16。
- `/api/models` 与 `/api/pricing` 均带顶层 `now`；未命中活动的模型不返回 `promo`；非 token 计费/缺价不返回 `price`。
- 三站 `GET /api/apiduo/admin/model-lifecycle/promotions` 均为空（未创建任何活动）；无模型被自动下架（hidden=0 / retired=0）。
- 页面抽查：`/`、`/pricing` 在 apiduo.cn / jieapi.com / jieapi.cn 均 200，jieapi.com 广场 344 模型正常；jieapi.cn 广场 83 模型、新模型卡片徽标与促销位正常渲染。

## 回滚

- schema 只增不删（新增列/表），回滚应用镜像无需回滚数据库。
- apiduo.cn：`/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.396`（compose 读 `APIDUO_IMAGE_TAG`）；备份目录 `/www/backup/apiduo-cn/pre-0.0.397-20261224-213937/`。
- core-4：compose 两处 `image:` 改回 0.0.396 后按「旧备槽接流 → 停主槽 → 起 0.0.396 → 回切 → 升备槽」滚动；备份 `/www/backup/jieapi-cn-upgrade/397-20261224-214058/`。
- core-1：compose `image:` 改回 0.0.391 后按同顺序滚动（`0.0.391` 旧代码不读新列）；备份 `/www/backup/jieapi-upgrade/schema-20261224-214427/`。
- 生命周期功能级关停：`PUT /api/apiduo/admin/model-lifecycle/settings` 将 `auto_retire_mode` 切 `recommend`（仅推荐不下架）；清除 option `model_lifecycle_idle_scan_at` 可关闭自动分支；促销未配置、无活动生效。

## 经验

1. **main 与生产线分叉**：发版前 `origin/main` 已合入 rc.53 但缺少生产线 0.0.394/0.0.395 的 `13a00f8f1`（首开限购按本计划）与 `7ca7fac73`（落地页首开高亮）；本次先 cherry-pick 进 main（i18n 冲突保留两边键）再发版，避免回归。以后从 main 发版前需比对 `release/apiduo-*` 是否还有未合入提交。
2. **SQL 预算测试**：请求路径新增读取 pricing 快照（`IsModelRetired` / `CurrentPromo`）后，`TestRelaySQLBudget` 夹具因缺 `models`/`vendors` 表而在每次请求触发 `updatePricing` 失败并重试；补齐两张表后恢复 `4 reads + 5 writes` 预算（生产为分钟级快照缓存，不是每请求 SQL）。
3. core-1 带 schema 变更不能直接跑 `rolling.sh`（会先升备槽，slave 不迁移）；本次按「旧版备槽接流 → 主槽迁移 → 回切 → 升备槽」顺序执行，窗口 0 条 nginx upstream 失败。
