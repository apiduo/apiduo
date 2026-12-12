# jieapi.com 升级预演：0.0.250 → 0.0.296

> 后续发布的 **0.0.297 已删除价格历史表**（`3d6ddbc7c`）。若以 0.0.297 为目标版本，
> 以 `jieapi-upgrade-rehearsal-0.0.297-2026-12-11.md` 为准：表数 53 → 53，其余结论相同。

> 2026-12-11 13:39–13:56 CST，全程在 core-1。生产容器、nginx、生产库零改动；
> 预演实例连 MySQL `jieapi_apiduo_rehearsal`、CH `new_api_logs_rehearsal`、Redis db9，
> 端口 3005，`NODE_TYPE=master` + `UPDATE_TASK=false`，未发出任何上游请求。

> **适用范围（2026-12-11 14:00 补）**：`model_price_histories` 的建表与读写代码已在下一版删除，
> 线上已建的表保留、不 DROP。因此 §0.1 与 §4.1 的「53 → 54 表 / 新表 `model_price_histories`」
> 只对 0.0.296 成立：生产仍是 0.0.250（53 表），直接升到带删除的版本是 **53 → 53**；
> 先升 0.0.296 再往后升才是 **54 → 54**。本文其余结论（22/21 列、回滚、冒烟）不受影响。

## 0. 结论

1. **迁移纯增量**：MySQL 53 → 54 表（新增 `model_price_histories`）；`models` 13 → 22 列、
   `tokens` 19 → 21 列；既有列零变更；ClickHouse 无 DDL。
2. **启动 2 秒完成**（含迁移），两条 `database migration started`（业务库 + 日志库），无 error / panic。
3. **冒烟全绿**：`/api/pricing`、`/api/models`、`/api/models-usage` 200；`/v1/models`、
   `/v1/chat/completions`、`/api/billing/statements`、`/api/announcements` 均 401 JSON；首页 200。
4. **回滚成立**：0.0.250 在已迁移库上 2 秒起，探针一致；54 表与 22/21 列原样保留，旧版本不删新结构。
5. **上线前一件必办**：4 个 `advanced_async` 渠道仍带 `billing.mode`，升级后保存会被拒；
   运行时计费不受影响（§6.1）。

## 1. 预演环境

| 依赖 | 生产 | 预演 |
|---|---|---|
| MySQL | `jieapi-master` | `jieapi_apiduo_rehearsal`（全量副本，含 `billing_statement_lines` 1,344 万行） |
| ClickHouse | `new_api_logs` | `new_api_logs_rehearsal`（历史数据停在 2026-11-24，本次零写入） |
| Redis | db8 | db9 |
| 端口 | 3002 | 3005（127.0.0.1） |
| 角色 | master | master（迁移只在 master 跑，见 MEMORY 二十一） |
| 数据卷 | `/www/docker/apiduo/{data,logs}` | `/www/docker/apiduo-rehearsal/{data296,logs296}` |
| 环境文件 | `app.env` | `app-0296.env`：只改三个连接串，追加 `NODE_TYPE=master` / `UPDATE_TASK=false` / `NODE_NAME` |
| 资源 | 12C/12G | 4C/4G |

镜像 `ghcr.io/apiduo/apiduo:0.0.296`，digest `sha256:1a211a98…`，构建于 2026-12-10T10:48Z。

## 2. 时间线

| 时刻 | 动作 | 结果 |
|---|---|---|
| 13:39:15 | `mysqldump --single-transaction` 生产库 | 413 MB gz，54 s，`gzip -t` 通过 |
| 13:40:09 | 基线快照 | users 5404 / tokens 6064 / channels 251 / tasks 11928 / options 125 |
| 13:44:34 | 重建预演库并恢复（复用同一 dump） | 10 min 15 s |
| 13:54:49 | 恢复校验 | 53 表，五行与基线逐项相等 |
| 13:55:50 | 启动 0.0.296 | 13:55:52 就绪，54 表 |
| 13:56:21 | 以 0.0.250 回滚启动 | 13:56:23 就绪，探针全绿 |
| 13:56:24 | 停止预演容器 | `Exited (0)`，镜像保留 0.0.296 |

第一次恢复在约 60% 时被人工中止（误判速率），随后用同一 dump 完整重跑；
最终数据为全量副本，未做任何裁剪。

## 3. 变更范围（0.0.250 → 0.0.296）

76 个提交，1,660 文件，+72,884 / −25,184。主要面：

| 类别 | 内容 |
|---|---|
| 图片链路 | 渠道级编排（生图 + 后续步骤一次请求）、8K 档位、超分按像素计价、产物转存按日期分区 |
| 8001 | 同步桥（`advanced_async.sync_bridge`）、MPS 超分内置驱动、方舟任务协议内置模板 |
| 计费 | 高级异步计价统一到模型表达式；输入 token 按上游口径（缓存不再算两遍） |
| 广场/定价 | 版面改版、价格变更历史（新表）、场景片与筛选、Key 级模型映射 |
| 公告 | 公告中心全链路；旧「系统公告」改手动导入，`site/notice` 菜单移除 |
| MCP | search / fetch / audio 工具 |
| 前端 | 927 文件移除版权头、登录页注册入口可辨识度 |

## 4. 迁移差异

### 4.1 MySQL

| 对象 | 变化 |
|---|---|
| 表数 | 53 → 54 |
| 新表 | `model_price_histories`（id / model_name / price_hash / comparable / snapshot / effective_at / created_at，索引 `(model_name, effective_at)`） |
| `models` | +9 列：`context_length`、`max_output_tokens`、`input_modalities`、`output_modalities`、`capabilities`、`release_date`、`kind`、`license`、`alias_of`（13 → 22） |
| `tokens` | +2 列：`model_mapping`（text, NULL）、`model_mapping_passthrough`（not null default false）（19 → 21） |
| `vendors` | 不变（8 列） |
| 既有列 | 零变更（无类型、默认值、可空性调整） |

数据影响：233 行 `models` 因 `kind` 有默认值被回填为 `model`，与原「空 = model」语义等价；
`model_price_histories` 启动后 0 行，首次保存价格类 option 才写入。

### 4.2 ClickHouse

无 DDL。预演实例本次零日志写入（`max(created_at)` 仍是 2026-11-24）。

### 4.3 环境变量

生产 `app.env` 与派生文件键集合差异只有 `NODE_TYPE` / `UPDATE_TASK` / `NODE_NAME`，
**无新增必填项**。

## 5. 冒烟结果（0.0.296，零成本）

| 探针 | 结果 |
|---|---|
| `/api/status` | 200，`version=0.0.296`，`system_name=接JieAPI` |
| `/api/pricing` / `/api/models` / `/api/models-usage` | 200 |
| `/v1/models`（伪 key） | 401 JSON（本地拒绝，未出网） |
| `/v1/chat/completions`（伪 key） | 401 JSON |
| `/api/billing/statements` | 401 JSON（路由存在） |
| `/api/announcements` | 401 JSON（路由存在） |
| `/`（`Host: jieapi.com`） | 200 HTML |
| 迁移日志 | `database migration started` ×2，无 error/panic |
| 启动告警 | 仅两条既有项：`TRUSTED_PROXIES` 未设、1 个令牌限制来源 IP |
| 后台任务 | 只有 `batch update enabled with interval 5s`；`UPDATE_TASK=false` 未启动任务轮询 |
| 生产隔离 | 预演 CH 零新行；options 125 行不变；生产 3002/3003 仍 0.0.250 |

## 6. 升级风险清单

### 6.1 `advanced_async.billing.mode` 残留会让渠道保存被拒（必办）

4 个渠道的 `settings.advanced_async.billing` 仍带 `mode`：

| id | 名称 | 状态 | mode |
|---|---|---|---|
| 618 | hailuo-image-异步 | 启用 | per_call |
| 619 | jimeng-image-异步 | 启用 | per_call |
| 620 | aivideomaker-minimaxH3 | 禁用 | per_call |
| 627 | aivideoapi | 启用 | per_second |

升级后任何保存动作都会返回：
`advanced_async.billing.mode is retired: price the model with a billing expression instead (u("seconds") reads the requested duration)`。

这是**保存期校验，不是运行期错误**。627 的三个模型
（`doubao-seedance-2-0-260128`、`wan3.0-video`、`minimax-h3`）已有 `billing_expr` 且
`billing_mode=tiered_expr`，实际计费在 0.0.250 就已经走表达式；升级不会改变扣费。
处置：升级后首次编辑这些渠道前，先从 settings 里删掉 `billing.mode`（其余字段保留）。
**2026-12-11 15:58–16:00 已用 jump 的站点 PAT 通过管理接口完成**：四条 PUT 均成功，
回读仅 `mode` 消失；见 `jieapi-upgrade-0.0.297-2026-12-11.md` §8。

### 6.2 保存表达式即生效

`GetBillingMode` 现在把非空 `billing_expr` 直接视为 `tiered_expr`。已核对生产：
140 个有表达式的模型**全部**都有 `billing_mode` 条目，本次升级零模型发生模式切换。
影响只在未来：运营只写表达式、不写 mode，保存即生效（设计如此）。

### 6.3 其余

- `models` / `tokens` 只加列，旧版本忽略新列，L1 回滚不受阻。
- 公告：`site/notice` 菜单移除、旧 URL 重定向到公告中心；旧系统公告需运营点「导入」，不自动改数据。
- 前端改动很大，升级后浏览器需强制刷新；控制台定价广场、公告中心、Key 映射页面结构变化。
- 输入 token 计费口径修正（`b9da4220e`）会让含缓存的请求费用较旧版本下降，对账时属预期差异。
- 5xx 窗口性质不变：长 chat 在切换点被中断，量级参照 0.0.250 那次（1,441 请求 / 17 条 5xx）。

## 7. 正式升级步骤单

前置（预演已实跑，全绿）：

```bash
cd /www/docker/apiduo
./rolling.sh --check
# 主/备槽位均 0.0.250；对外 200 / 0.0.250；1 条 3003 backup；
# map "1" 指向 3002；spool offset == size（已消费）
```

执行：

```bash
cd /www/docker/apiduo
DRAIN_SECONDS=75 ./rolling.sh 0.0.296
```

脚本自带：mysqldump（413 MB，约 1 分钟）→ 拉镜像 → 备槽位升 0.0.296 → 主槽位置 down（含 1% 灰度 map）
→ 排空 75 s → `stop -t 150` → 主槽位重建 → 回切。预计 5–6 分钟。

回滚（已验证）：

```bash
cd /www/docker/apiduo
sed -i 's#ghcr.io/apiduo/apiduo:0.0.296#ghcr.io/apiduo/apiduo:0.0.250#' docker-compose.yml
docker-compose up -d apiduo
```

0.0.250 镜像在本地，2 秒起；迁移过的库不需要回退数据。

## 8. 未覆盖

1. 真实 relay 200 流量与计费/日志写入（按零成本纪律，`/v1` 只验 401 路径）。
2. 登录后的控制台走查（需要密码/2FA）；建议升级后重点看定价广场、公告中心、Key 映射。
3. ClickHouse 写路径在并发下的表现（预演零请求）。

## 9. 残留与复用

| 项 | 位置 | 处置 |
|---|---|---|
| 生产库快照 | `/www/backup/jieapi-upgrade/rehearsal-296-20261211-133915/mysql.sql.gz`（413 MB） | 保留到正式升级后 |
| 预演库 | MySQL `jieapi_apiduo_rehearsal`（6.2 GB，54 表） | 保留，可直接复用 |
| 预演容器 | `apiduo-rehearsal`（0.0.296，`Exited (0)`，127.0.0.1:3005） | `docker start apiduo-rehearsal` 可做 UI 走查 |
| 环境文件 | `/www/docker/apiduo-rehearsal/app-0296.env`（600） | 保留 |
| 镜像 | `ghcr.io/apiduo/apiduo:0.0.296` | 保留，正式升级免拉取 |
| 磁盘 | `/` 88%，余 422 G | 足够 |
