# jieapi.cn（含 tokenduo.cn）滚动升级 0.0.393 → 0.0.394（首开限购改为仅限首次购买本计划）

> 2026-12-24 15:39–15:48 CST。目标版本 `0.0.394`（tag `apiduo-v0.0.394`，commit `13a00f8f1`，分支 `fix/first-purchase-per-plan`）。
> 镜像：`ghcr.io/apiduo/apiduo:0.0.394`，index digest `sha256:c410079a657e17a11f892edf17252f460f2e9037f9d5e1b9c2070aa6a071f8c0`
> （与 `ghcr.nju.edu.cn/apiduo/apiduo:0.0.394` 拉取 digest 一致），amd64 manifest digest
> `sha256:8985907e3d657c6688175b9a31a9cabda831e15680a1499f8f0f010b2a7aad8b`，镜像 ID
> `sha256:1119f43e8e472edd459708b6cfc986f61fceafa8701e0be38530a9e45ee45dc9`。

## 0. 变更内容（`13a00f8f1`）

**`first_purchase_only` 语义由「账号从未购买过任何套餐」改为「账号从未购买过本计划（同一 plan_id）」**：

- 判定：`hasPriorPlanPurchaseTx(tx, userId, planId)` 统计 `user_subscriptions(user_id, plan_id)` 任意状态
  （active/expired/cancelled、管理员绑定都算）或 `subscription_orders(user_id, plan_id, status=success)`；
  `pending/failed` 订单不算；购买其它档位不占用本档首开资格。
- 订阅创建事务内校验（订单回调、余额购买、管理员绑定共用）不变；易支付/官方直连、Stripe、Creem、Waffo Pancake
  下单前拦截改为按 `plan.Id` 判定。
- 用户侧套餐视图 `purchased_count` 改为按各首开计划分别判定（0/1）；控制台卡片/弹窗逻辑不变（`first_purchase_only` 固定终身 1 次）。
- 后台编辑页说明文案、7 语 i18n、类型注释、`tokenplan-admin-api.md` 同步更新；无 schema 变更，无配置变更
  （Lite id2 仍 `first_purchase_only=true`）。

正确性验证：Go `TestFirstPurchaseOnlyAllowsFirstPurchaseOfThisPlanOnly`、
`TestHasPriorPlanPurchaseCountsSamePlanOrdersAndAnyStatus`、
`TestAdminCodingPlanFirstPurchaseOnlyRoundTrip`、`TestUserListCodingPlansFirstPurchaseCountIsPerPlanHistory`、
`TestBalancePayFirstPurchaseOnlyScopedToThisPlan` 全过；前端 coding-plan + i18n 29 文件 458 例通过；oxfmt、`bun check`、markercheck 通过。

发布方式说明：本地 `main` 正被并行会话用于上游 rc.53 合并 WIP（未推送），本次改动在 `origin/main`（7dfb82c4e）上
建独立 worktree 分支完成并推送 tag `apiduo-v0.0.394`，由 tag 触发 `brand-release.yml` 发版（run 51536915742 success），
未推 `main`。

## 1. 升级时序（core-4，同实例覆盖 jieapi.cn / chatfire.cn / test.jieapi.cn / tokenduo.cn）

| 时刻 | 事件 |
|---|---|
| 15:38:14 | GitHub Release `apiduo-v0.0.394` 完成（镜像已推 GHCR） |
| 15:39:0x | `docker pull ghcr.nju.edu.cn/apiduo/apiduo:0.0.394`，digest 核对一致后 `docker tag` 为官方名 |
| 15:39:38–15:40:40 | 备份 `/www/backup/jieapi-cn-upgrade/394-20261224-153938`：`mysqldump --single-transaction` gzip 768M（`jieapi-master-cn`）、`docker-compose.yml`、`app.env`、`langfuse.env`、4 份 nginx vhost、3 容器 inspect、`status-3000-before.json`；停 `autoheal` |
| 15:40:48 | 起旧版 `0.0.393` 备槽位 `jieapi-cn-apiduo-standby`（`127.0.0.1:3002`），版本核对通过；4 份 vhost `3000→3002` + `nginx -t && -s reload`（脚本内一条公网 `/api/status` 回显在 reload 瞬间超时，未影响切换；随后人工复核本地/公网均 0.0.393） |
| 15:41:33 | 排空旧世代 worker：2 个滞留者 TERM，32 worker 全为 15:40:48 新进程 |
| 15:42:07–15:47:08 | `docker stop -t 330 jieapi-cn-apiduo`，**实际耗时 301 s**（再次命中 300 s 优雅停上限；期间流量走备槽 0.0.393） |
| 15:47:08–15:47:09 | compose 两处 tag `0.0.393→0.0.394`；`docker compose up -d --no-deps --pull never apiduo` 重建（4 s 内就绪），无迁移日志（无 schema 变更）；`/api/status` 0.0.394 |
| 15:47:13 | 4 份 vhost `3002→3000` + reload；本地与公网均 0.0.394（jieapi full、tokenduo coding） |
| 15:47:25 | 排空回切前旧世代 worker：2 个滞留者 TERM，32 worker 全为 15:47:13 新进程 |
| 15:47:44 | 停旧备槽 → 重建 `0.0.394` 并核对 `3002/api/status` → `docker stop -t 120` 停回 `Exited (0)`；`docker start autoheal` 恢复（healthy） |

终态：`jieapi-cn-apiduo` 0.0.394 running（`0.0.0.0:3000->3000`），`jieapi-cn-apiduo-standby` 0.0.394 `Exited (0)`，
`autoheal` healthy；4 份 vhost 均回 `127.0.0.1:3000`；nginx 32 worker 单一世代（15:47:13）。

## 2. 窗口请求统计（15:40:40–15:48:30 CST）

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.cn.log` | 1,300 | 200×1,234、401×6、403×28、404×1、429×1、499×28、**504×2（5xx 2）** |
| `tokenduo.cn.log` | 8 | **200×8，0×5xx** |
| `chatfire.cn.log` | 16,698 | 200×16,678、410×10、499×10，**0×5xx** |
| `test.jieapi.cn.log` | 0 | — |

- `jieapi.cn` 2 条 504 均为 `/v1/chat/completions` 应用层超时（15:44:38、15:47:05），切流点前后无 5xx；三份 nginx error log 窗口内 upstream 失败 0。
- 主槽应用日志（15:40:40 起）panic/fatal = 0；无迁移动作。

## 3. 升级后验证

- `GET /api/apiduo/coding-plans`（jieapi.cn，PAT，user 1）：Lite `first_purchase_only=true, purchased_count=0, max_purchase_per_user=1, total_amount=25000000, price_amount=9.9`；
  Pro/Max/Ultra/Team `purchased_count=0`。**升级前（旧口径）user 1 因历史 plan 1 成功订单 `purchased_count=1`，升级后为 0**，符合「买过其它档位不占用 Lite 首开资格」的新口径；
  prod `user_subscriptions` 无 plan 2（Lite）历史（全库仅 plan 1、plan 7 两条），无需数据迁移。
- 公网 `https://tokenduo.cn/api/status` = 0.0.394 / surface coding / `coding_plan_enabled=true`；`https://jieapi.cn/api/status` = 0.0.394 / surface full。
- 落地页套餐卡配置未变（仍 Lite ¥9.9 / ¥50、Pro ¥49 / ¥200、Max ¥199 / ¥1,000、Ultra ¥999 / ¥5,000、Team ¥1,999 / ¥10,000）。

## 4. 观察与注意

1. **连续两次升级（0.0.393、0.0.394）主槽 `docker stop -t 330` 都跑满 300 s**（此前 0.0.391 为 58 s）。期间流量在备槽，无用户影响；需排查是哪些长连接/长请求拖住优雅停，或评估下次缩短 `SHUTDOWN_TIMEOUT_SECONDS`。
2. 前向切换（`3000→3002`）脚本里公网 `/api/status` 回显会在 `nginx -s reload` 瞬间偶发超时，属预期竞争，不影响切换；关键判据用本地 `--resolve`/直连端口复核。
3. 每次 reload 后仍残留 2 个旧世代 worker，已主动 TERM 清理后再停备槽，未出现 502。

## 5. 回滚

1. `cd /www/docker/apiduo-cn`，compose 两处 image 改回 `ghcr.io/apiduo/apiduo:0.0.393`，按备槽流程滚动；
2. 4 份 nginx conf、`app.env`、`langfuse.env`、`docker-compose.yml` 从 `/www/backup/jieapi-cn-upgrade/394-20261224-153938/` 恢复；
3. 0.0.394 无 schema/配置变更，套餐配置与 0.0.393 相同，无需回滚数据。
