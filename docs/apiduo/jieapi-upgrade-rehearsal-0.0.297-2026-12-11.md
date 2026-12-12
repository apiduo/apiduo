# jieapi.com 升级预演（复演）：0.0.250 → 0.0.297

> 2026-12-11 15:13–15:29 CST，core-1。0.0.297 = 0.0.296 + 1 个提交
> （`3d6ddbc7c feat(pricing): 下线模型价格历史表`，35 文件 / −919 +87）。
> 生产容器、nginx、生产库零改动；隔离环境与 0.0.296 预演相同。

## 0. 结论

1. **0.0.297 不再创建 `model_price_histories`**：MySQL **53 → 53 表**；`models` 13→22、
   `tokens` 19→21 两处加列仍生效；ClickHouse 无 DDL。
2. 启动 **2–4 秒**（含迁移），两条 `database migration started`，无 error / panic。
3. 冒烟全绿；`/api/models` 已不再返回 `price_changed_at` / `price_change_percent`。
4. 回滚成立：0.0.250 在迁移过的库上 3 秒起，探针一致，53 表与 22/21 列保留。
5. 0.0.296 报告里的「`advanced_async.billing.mode` 残留」事项**已于 2026-12-11 15:58–16:00
   用 jump 站点 PAT 清理完毕**（四条 PUT 成功，回读仅 `mode` 消失），见生产报告 §8。

## 1. 环境与镜像

- 依赖同 0.0.296 预演：MySQL `jieapi_apiduo_rehearsal`、CH `new_api_logs_rehearsal`、
  Redis db9、`127.0.0.1:3005`，`NODE_TYPE=master` + `UPDATE_TASK=false`，env `app-0296.env`。
- 镜像 `ghcr.io/apiduo/apiduo@sha256:8ac293a2…`，拉取即时（层与 0.0.296 复用）。

## 2. 时间线

| 时刻 | 动作 | 结果 |
|---|---|---|
| 15:13:35 | `mysqldump --single-transaction` | 413 MB gz，58 s |
| 15:14:33 | 基线快照 | users 5414 / tokens 6066 / channels 253 / tasks 11951 / options 125 |
| 15:14:35 | 重建预演库并恢复 | 10 min 23 s |
| 15:24:58 | 恢复校验 | 53 表；users/tokens/channels/options 逐项相等；tasks 差 1（活库漂移，§5） |
| 15:28:13 | 启动 0.0.297 | 15:28:17 就绪 |
| 15:28:34 | 以 0.0.250 回滚启动 | 15:28:37 就绪 |
| 15:28:48 | 停止预演容器 | `Exited (0)`，镜像保留 0.0.297 |

## 3. 迁移差异（相对生产 0.0.250）

| 项 | 0.0.296 | 0.0.297 |
|---|---|---|
| 表数 | 53 → 54 | **53 → 53** |
| 新表 | `model_price_histories` | **无**（代码已删，线上表保留不 DROP 的约定只对已升级过的库有意义） |
| `models` | +9 列（13→22） | 同（13→22） |
| `tokens` | +2 列（19→21） | 同（19→21） |
| `vendors` | 不变（8 列） | 不变（8 列） |
| ClickHouse | 无 DDL | 无 DDL |

行为差异：广场卡片不再有「降价」徽标，ticker 只保留上新；`/api/models` 的
`price_changed_at` / `price_change_percent` 两个字段消失（前端同版本已删，无兼容问题）。

## 4. 冒烟结果（0.0.297，零成本）

| 探针 | 结果 |
|---|---|
| `/api/status` | 200，`version=0.0.297`，`system_name=接JieAPI` |
| `/api/pricing` / `/api/models` / `/api/models-usage` | 200 |
| `/v1/models` / `/v1/chat/completions`（伪 key） | 401 JSON（本地拒绝） |
| `/api/billing/statements` / `/api/announcements` | 401 JSON（路由存在） |
| `/`（`Host: jieapi.com`） | 200 HTML |
| catalog 字段 | 响应中无 `price_changed_at` / `price_change_percent` |
| 迁移日志 | `database migration started` ×2，无 error/panic |
| 后台任务 | 只有 `batch update enabled with interval 5s`；未启动任务轮询 |
| 预演 CH | `max(created_at)` 仍为 2026-11-24，零新写入 |

## 5. 快照一致性说明

dump 期间生产是活库，基线读取时 `tasks` 比副本多 1 行。核对方式：副本
`max(created_at)=2026-12-11 15:12:35`，生产在该时刻之后新增的 5 条任务都不在副本内，
差值完全由快照边界解释，**不是恢复截断**。其余四张表逐项相等。

## 6. 正式升级

```bash
cd /www/docker/apiduo
./rolling.sh --check                  # 主备 0.0.250、spool 已消费、map 指向 3002
DRAIN_SECONDS=75 ./rolling.sh 0.0.297
```

回滚（已验证）：

```bash
cd /www/docker/apiduo
sed -i 's#ghcr.io/apiduo/apiduo:0.0.297#ghcr.io/apiduo/apiduo:0.0.250#' docker-compose.yml
docker-compose up -d apiduo
```

## 7. 残留

| 项 | 位置 | 处置 |
|---|---|---|
| 快照 | `/www/backup/jieapi-upgrade/rehearsal-297-20261211-151335/mysql.sql.gz`（413 MB） | 保留到正式升级后 |
| 预演库 | MySQL `jieapi_apiduo_rehearsal`（6.6 GB，53 表，已含两处加列） | 保留 |
| 预演容器 | `apiduo-rehearsal`（0.0.297，`Exited (0)`，127.0.0.1:3005） | `docker start` 可做 UI 走查 |
| 镜像 | `ghcr.io/apiduo/apiduo:0.0.297` | 保留 |
| 磁盘 | `/` 90%，余 365 G | 升级只需约 0.5 G 临时空间，充足；但需留意 CH 日志增长 |
