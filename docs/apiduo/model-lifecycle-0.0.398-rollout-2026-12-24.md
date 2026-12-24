# 模型生命周期 0.0.398 上线记录（三站）

> 2026-12-24 22:36–23:18 CST。发布 tag `apiduo-v0.0.398`（commit `e470f7ab1`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.398`，本地 image ID `sha256:bde179959eded364be8dedcb8bf69ea0168a58a26e64c7323a4dc99ee5b1645a`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 发布内容

- 自动下架规则基准由官方发布日期 `release_date` 改为平台上架时间 `listed_at`（`models.created_time`）：上架未满 `UNUSED_DAYS` 不进入自动规则，之后取 `max(listed_at, last_used_at)` 起算 30 天预告 + 7 天宽限。`release_date` 只保留用于待上架、NEW（14 天）、上新促销（默认 7 天 8 折）与广场发布日展示。
- 后台生命周期列表「上架日 / 下架日」改展示 `listed_at`，接口行增 `listed_at`；方案文档同步更新；补单元测试（`TestAutoRetire*`）。
- 规则切换后补灌剩余 `release_date`（models.dev 官方规格 / 人工核验，仅填原为空的行）：jieapi.com +14（90→104 / 335），jieapi.cn +9（42→51 / 81），apiduo.cn +29（15→44 / 102）。

## 升级过程

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 22:42:3x `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.398`，拉镜像 + 单实例重创，`version 0.0.398`，容器 running/healthy、restarts=0 |
| jieapi.com（core-1） | 22:42:41–22:43:33 备份 `schema-20261224-2242*`（mysqldump 431M）；旧版备槽 3003 接流 → 主槽优雅停 301 s（达到 `-t 300` 上限）→ 22:49:12 主槽 0.0.398 → 22:49:40 healthy → 22:49:44 回切（公网 0.0.398）→ 22:51:52 备槽 0.0.398；autoheal 恢复 |
| jieapi.cn（core-4） | 首次 `docker pull ghcr.io` 挂起 17 分钟无进展，终止后改从 `ghcr.nju.edu.cn/apiduo/apiduo:0.0.398` 拉取并 tag（digest 与官方一致）；23:11:05 四份 vhost 切旧备槽 3002 → 主槽停 60 s → 23:12:24 主槽 0.0.398 → 23:12:29 回切（公网 0.0.398）→ 23:13:37 备槽 0.0.398 `Exited (0)`；autoheal 恢复 |

公网 `/api/status` 三站均为 `0.0.398`。

## release_date 补灌后状态（admin `/api/apiduo/admin/model-lifecycle/models`）

| 站点 | 补灌前 release 覆盖 | 补灌后 | new | sale | auto | retired | hidden |
| --- | --- | --- | --- | --- | --- | --- | --- |
| jieapi.com | 90/335 | 104/335 | 8 | 327 | 0 | 0 | 0 |
| jieapi.cn | 42/81 | 51/81 | 7 | 74 | 0 | 0 | 0 |
| apiduo.cn | 15/102 | 44/102 | 3 | 99 | 0 | 0 | 0 |

- 补灌后新进入 NEW 的模型：jieapi.com `claude-opus-5-6`、`claude-sonnet-5-6`、`gemini-helium`、`deepseek-flash`、`deepseek-v4-flash`、`deepseek-v4.1-flash-1214`、`minimax-m4-highspeed`、`gpt-6.3-astra`；jieapi.cn `kimi-k3.2-flash`、`deepseek-flash`、`deepseek-v4-flash`、`deepseek-v4.1-flash-1214`、`minimax-m4-highspeed`（另原有 `hy4-flash`、`hy4.1-flash`）；apiduo.cn `deepseek-v4-1-flash-1214`、`deepseek-v4.1-flash-1214`、`sensenova-6-9-flash`。
- 其中处于上新 7 天内、自动带 `new_model` 8 折促销的模型：jieapi.com `claude-opus-5-6`、`claude-sonnet-5-6`（至 12-28 00:00）、`gemini-helium`（至 12-25 00:00）；jieapi.cn `kimi-k3.2-flash`（至 12-29 00:00），以及原有 `hy4-flash`、`hy4.1-flash`（至 12-31 00:00）。公网 `/api/models` 实测 `promo.source=new_model, factor=0.8`。
- 三站 `auto=0 / retired=0 / hidden=0`；模型平台最早上架为 2026-12-09（apiduo.cn），全部上架不足 30 天，新规则下自动下架最早于 2027-01-08 进入预告期。
- 回滚：应用回 `0.0.397` 即可；`release_date` 补灌为数据修正，无需回滚。
