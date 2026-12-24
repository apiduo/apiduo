# jieapi.cn（含 tokenduo.cn）滚动升级 0.0.391 → 0.0.393（Token Plan 新价 + 首开限购）

> 2026-12-24 15:10–15:18 CST。目标版本 `0.0.393`（`0.0.392` 已发布但未部署，二者差异仅首开限购提交）。
> 镜像：`ghcr.io/apiduo/apiduo:0.0.393`，index digest `sha256:c74dc59aff8d74f50bf984e8f1c9f565cb47adad1343bb4f65d1d7e3113c4656`
> （与 `ghcr.nju.edu.cn/apiduo/apiduo:0.0.393` 拉取 digest 一致），amd64 manifest digest
> `sha256:4a1731027492b2dd91bc59cc62d85638668a2c697df5ff22a9bb00906d8307c0`，镜像 ID
> `sha256:ab15d80fdc83285d62002d3b30f526de231f8d6e1f5813b74124e89a7316a352`。
> 变更提交：
> - `42bf29874` feat(coding-plan): 额度价值基准改为 ¥20=1x（Lite ×2.5 / Pro ×10 / Max ×50 / Ultra ×250 / Team ×500）；
> - `e3ebe30be` feat(coding-plan): 首开限购 `first_purchase_only`（每账号终身 1 次，用于 Lite 单 SKU 首开 ¥50）；
> - `9162c1c21` feat(coding-plan): WorkBuddy 接入深链模板改为后台可配（此前本地未推提交，随本次镜像带上）。

## 1. 升级时序（core-4，同实例覆盖 jieapi.cn / chatfire.cn / test.jieapi.cn / tokenduo.cn）

| 时刻 | 事件 |
|---|---|
| 15:09:09 | `docker pull ghcr.nju.edu.cn/apiduo/apiduo:0.0.393`，digest 与官方一致；`docker tag` 为官方名 |
| 15:10:07–15:11:10 | 备份 `/www/backup/jieapi-cn-upgrade/393-20261224-151007`：`mysqldump --single-transaction` gzip 768M（`jieapi-master-cn`）、`docker-compose.yml`、`app.env`、`langfuse.env`、4 份 nginx vhost、3 容器 inspect、`status-3000-before.json`；停 `autoheal` |
| 15:11:13 | 起旧版 `0.0.391` 备槽位 `jieapi-cn-apiduo-standby`（`127.0.0.1:3002`），版本核对通过 |
| 15:11:15 | 4 份 vhost（`jieapi.cn.conf`、`chatfire.cn.conf`、`test.jieapi.cn.conf`、`tokenduo.cn-ssl.conf`）`3000→3002` + `nginx -t && -s reload`；本地与公网 `/api/status` 均 200 / 0.0.391（jieapi full、tokenduo coding） |
| 15:11:24 | 排空旧世代 worker：2 个滞留者 TERM，32 worker 全为 15:11:15 新进程 |
| 15:11:47–15:16:47 | `docker stop -t 330 jieapi-cn-apiduo`，**实际耗时 300 s**（命中应用 300 s 优雅停上限后退出；期间流量走备槽 0.0.391） |
| 15:16:48–15:16:49 | compose 两处 tag `0.0.391→0.0.393`；`docker compose up -d --no-deps --pull never apiduo` 重建就绪（4 s）；master 迁移日志出现，`subscription_plans.first_purchase_only` 列新增成功（`tinyint(1) DEFAULT 0`）；`/api/status` 0.0.393 |
| 15:16:55 | 4 份 vhost `3002→3000` + reload；本地与公网均 0.0.393（jieapi full、tokenduo coding） |
| 15:17:10 | 排空回切前旧世代 worker：2 个滞留者 TERM，32 worker 全为 15:16:55 新进程 |
| 15:17:30–15:17:35 | 停旧备槽 → 重建 `0.0.393` 并核对 `3002/api/status` → `docker stop -t 120` 停回 `Exited (0)`；`docker start autoheal` 恢复 healthy（AUTOHEAL 每 5 s 巡检） |

终态：`jieapi-cn-apiduo` 0.0.393 running（`0.0.0.0:3000->3000`），`jieapi-cn-apiduo-standby` 0.0.393 `Exited (0)`，
`autoheal` healthy；4 份 vhost 均回 `127.0.0.1:3000`；nginx 32 worker 单一世代（15:16:55）。

## 2. 升级后 Token Plan 配置（管理接口）

改前备份表 `subscription_plans_bak_20261224_144323_pricing`（7 行，12-24 14:43 建，改价前原值）；
`first_purchase_only` 列随 0.0.393 master 启动 AutoMigrate 新增。

先经 `DELETE /api/apiduo/admin/coding/plans/8` 删除临时创建的 `Lite 首月特价`（15:01，从未售出），
再经 `PUT /api/apiduo/admin/coding/plans/2`（15:19:43，`coding_version` 更新为 `v1798096783109936165`）：
Lite 单 SKU `9.9 / ¥50 / 5h ¥5 / 周 ¥50`，`first_purchase_only=true`，`max_purchase_per_user=1`，
副标题 `新客首开 · ¥9.9 享 ¥50 额度，每账号限购 1 次`。

最终在售 5 档（`/api/apiduo/coding-plans/public` 实测）：

| id | 档位 | 价格 | 月额度 | 5h / 周窗口 | 并发 | 额度价值倍率（基线 ¥20=1x） |
|---|---|---:|---:|---|---:|---:|
| 2 | Lite（首开限购） | ¥9.9 | ¥50（25,000,000） | ¥5 / ¥50 | 2 | ×2.5（省 80%） |
| 4 | Pro | ¥49 | ¥200（100,000,000） | ¥200 / ¥200 | 8 | ×10.0（省 76%） |
| 5 | Max | ¥199 | ¥1,000（500,000,000） | ¥1,000 / ¥1,000 | 16 | ×50.0（省 80%） |
| 6 | Ultra | ¥999 | ¥5,000（2,500,000,000） | ¥5,000 / ¥5,000 | 64 | ×250（省 80%） |
| 7 | Team | ¥1,999 | ¥10,000（5,000,000,000） | ¥1,250 / ¥1,250 | 32（10 席） | ×500（省 80%） |

（Team banner 数值按配置推导 ¥10,000/20=×500；落地页已实测渲染 Lite ×2.5 / Pro ×10.0 / Max ×50.0 / Ultra ×250，
截图 `docs/apiduo/e2e-0.0.393/tokenduo-landing-0.0.393.png`。）

首开限购口径：`first_purchase_only=true` 的计划仅限「账号历史上从无任何订阅或已支付订单」的账号购买
（不区分套餐；过期/取消/管理员绑定订阅都占用资格；pending 订单不占）。余额购买与订阅创建事务同库回滚校验；
易支付/官方直连、Stripe、Creem、Waffo Pancake 在创建订单前预检；用户侧视图对该类计划返回 `purchased_count=1`
（已用过）或 0，控制台卡片/弹窗按限购已满禁用。管理端套餐编辑页新增「仅限首次购买」开关。

验证：用户侧 `/api/apiduo/coding-plans`（PAT）返回 Lite `first_purchase_only=true, purchased_count=1, max_purchase_per_user=1`；
`first_purchase_only` 列 `tinyint(1) DEFAULT 0`。

## 3. 窗口请求统计（15:11:00–15:18:00 CST）

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.cn.log` | 595 | 200×541、401×6、403×26、404×1、499×15、500×2、502×2、504×2（5xx 6） |
| `tokenduo.cn.log` | 59 | **200×59，0×5xx** |
| `chatfire.cn.log` | 14,029 | 200×13,688、410×7、499×28、**502×306** |
| `test.jieapi.cn.log` | 0 | — |

- `jieapi.cn` 的 6 条 5xx 全部是应用层 `/v1/chat/completions` 渠道错误响应（502×2 在 15:11:02/15:11:08、504×2 在 15:11:14/15:16:39、500×2 在 15:11:39/15:11:58），4 次 upstream 切换点前后无 5xx；nginx error log 窗口内 upstream 失败 0。
- `chatfire.cn` 的 502 全部是 `POST /v1/chat/completions` 的应用层响应（客户端 `47.92.249.40` ReactorNetty，body 178 B），且窗口前已有同形态脉冲（14:42×126、14:43×118、14:44×164、14:51×62、14:59×116、15:00×155、15:06×230、15:07×193、15:10×218，15:11 为 304），窗口内 nginx error log 0 条上游失败；15:14/15:17 各仅 1 条。判定为渠道侧既有波动，与本次滚动无关。
- 主/备应用日志 panic/fatal = 0（新主容器自 15:16:48 起；备槽旧容器 15:17:30 重建后日志未保留）。

## 4. 经验与注意

1. **优雅停耗时 300 s**：本次 `docker stop` 命中 `SHUTDOWN_TIMEOUT_SECONDS=300` 上限（0.0.391 升级时为 58 s）。因流量已在备槽，无用户影响；下次升级备槽接流时间需按最长 300 s 预估，并先检查 `SHUTDOWN_TIMEOUT_SECONDS` 与长连接客户端（47.92.249.40 等）。
2. `chatfire.cn` 日志存在与升级无关的周期性应用层 502 脉冲，评估升级效果应以 nginx error log + 切换点前后秒级请求为准，不能只看 access log 5xx 总量。
3. 回切前仍会残留 2 个旧世代 nginx worker（15:11:24、15:17:10 各 TERM 2 个），需等或主动清理后再停备槽。
4. 0.0.393 启动迁移只新增一个可空布尔列（`first_purchase_only`），旧版本 `0.0.391` 二进制忽略该列，回滚安全。

## 5. 回滚

1. `cd /www/docker/apiduo-cn`，compose 两处 image 改回 `ghcr.io/apiduo/apiduo:0.0.391`，按同样备槽流程滚动；
2. 4 份 nginx conf、`app.env`、`langfuse.env`、`docker-compose.yml` 从 `/www/backup/jieapi-cn-upgrade/393-20261224-151007/` 恢复；
3. 套餐配置回滚：从 `subscription_plans_bak_20261224_144323_pricing` 恢复对应行（含 12-23 原价与 Lite ¥20 原额），
   或经管理接口按备份值逐档改回；`first_purchase_only` 列保留无副作用。
