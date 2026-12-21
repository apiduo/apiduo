# apiduo.cn 生产部署手册

> 2026-11-12 整理。目标：明天上线前，任何一个人拿到这份文档 + 一台机器，能把站点重建起来；
> 出故障时能在 5 分钟内退回去。

## 一、现状

| 项 | 值 |
|---|---|
| 主机 | `ai-prod` = 210.121.44.245（IDC 托管，47G 内存 / 64 核 / 929G 盘） |
| 入口 | `https://apiduo.cn`（裸域，控制台与 `/api` `/v1` 同源），nginx 在宿主机 |
| 应用 | 容器 `apiduo-cn`，`127.0.0.1:39047 → 3000`，当前 `0.0.119` |
| 主库 | 容器 `apiduo-cn-mysql`（mysql 8.2，库 `apiduo_cn`），2.2G |
| 日志库 | 容器 `apiduo-cn-clickhouse`（25.8，库 `apiduo_cn_logs`），TTL 360 天 |
| Redis | 专用容器 `apiduo-cn-redis`（`redis:8-alpine`，仅 `apiduo-cn_default` 内网，无宿主端口）；`--appendonly yes`、入库模板容器 768 MiB、`--maxmemory 512mb`、`noeviction`；数据 `/www/data/apiduo-cn/redis`；密码在 compose 插值文件 `/opt/apiduo-cn/.env` 的 `APIDUO_REDIS_PASSWORD`，容器 env 的 `REDIS_CONN_STRING=redis://:<pass>@apiduo-cn-redis:6379/0` |
| Token Plan 域名 | `https://tokenplan.apiduo.cn`（形态 B 同实例双域名：`APIDUO_CODING_HOSTS=tokenplan.apiduo.cn`、`APIDUO_CODING_PUBLIC_ORIGIN`、共享 Cookie `SESSION_COOKIE_DOMAIN=.apiduo.cn`；vhost `tokenplan.apiduo.cn{,-ssl}.conf` 复用 `127.0.0.1:39047`，证书 acme.sh Let's Encrypt ECC） |
| 编排 | `/opt/apiduo-cn/docker-compose.apiduo-cn.yml`（本目录同名文件是入库版） |
| 应用密钥 | `/www/data/apiduo-cn/.env`（600） |
| 数据目录 | `/www/data/apiduo-cn/{mysql,clickhouse,data}` |
| 备份 | `/www/backup/apiduo-cn/<时间戳>/`，每日 04:20，保留 14 天 |
| 配置副本 | `/opt/apiduo-cn/nginx/*.conf`（安装到 `/www/server/panel/vhost/nginx/`） |

资源占用：入库模板容器限额 6+6+2+0.75=14.75 GiB，实测整机用 16/47G；磁盘用 17%。

## 二、上线前自检

```bash
ssh ai-prod 'bash /opt/apiduo-cn/preflight.sh'
```

15 节检查，`FAIL` 必须清零。重点看三项：

1. **`/api/status` 的 `success` 字段**，不是 HTTP 200。`/api/status` 恒 200，
   只有 `success=true` 才说明 DB 连上、迁移跑完。
2. **`/api/setup` 的 `status` 必须是 `true`**。`status=false` 表示既没有 setup 记录
   也没有 root 用户，`POST /api/setup` 对所有人开放，可被直接创建 root 接管站点。
   注意别只看 `root_init`：空库（危险）和已初始化（正常）都会返回 `false`，
   这个字段单独用会给出假绿灯。
3. **备份新鲜度 ≤ 26h**。cron 静默失败是常态，别靠"应该跑了"判断。

## ClickHouse 日志表迁移门禁与运维

新装直接建带事件键的 `ReplacingMergeTree` 和独立的 `audit_logs`，无需授权。引擎、完整排序键、两表必要列和日志 TTL 均符合配置，且没有 `logs_replacing_staging` 时，主节点只读检查后启动，不抢锁、不改表。非主节点只读校验两表和迁移状态。旧引擎、旧排序键升级和交换后恢复默认拒绝启动。仅实际交换要求 Atomic 库。迁移者必须共享同一主库，MySQL 用专用连接的会话锁，PostgreSQL 用事务锁，SQLite 仅进程内互斥。

**迁移或恢复必须安排停写维护窗口。** `EXCHANGE` 只交换表名，已经 `PrepareBatch` 的请求仍可能在最后一次补偿后才发送到旧表。锁只约束迁移者，不能排空写入者。

使用 PostgreSQL 时，迁移连接的 `idle_in_transaction_session_timeout` 和 PgBouncer 的 `idle_transaction_timeout` 必须为 0 或大于预计迁移总耗时。应用在持锁事务内定期保活，在删表、交换、补偿、改名等关键步骤前复核持锁状态。发现失锁后会中止后续步骤，保留现场。已经发出的 ClickHouse 操作可能继续执行，重试前须核对在途查询和实际表状态。集合校验禁用查询结果缓存并要求超限报错，保留 profile 的资源上限，维护前确认权限、内存和磁盘余量。

**spool 处置。** 每个实例独占目录。出现 `log writer spool gap` 后，已落盘的待投递记录会留待重放，marker 冻结，后续批次继续落盘但不确认。轮转只限制单文件大小，目录总量会持续增长。preflight 第 7 节即使看到近期新日志也会告警。检查磁盘余量，修复写入器或数据库问题后安排重启重放，确认积压清零。禁止手改 marker 或删除 spool。磁盘追加和入库同时失败时，部分记录可能只在内存中，先恢复磁盘或数据库并确认排空，再安排停机。

1. 冻结自动发布和扩缩容，逐机用 `docker ps` 与编排清单核实所有写入者。摘除流量、暂停新任务，等在途请求结束，保留投递进程直到第 14 节 outbox pending=0。确认单实例后执行 `docker stop -t 150 apiduo-cn`，多副本逐台停。应用先关 HTTP（默认最多 120 秒），再排空日志写入器。入库 Compose 的 `stop_grace_period` 为 150 秒，操作前请核对实际 Compose、`SHUTDOWN_TIMEOUT_SECONDS` 和队列规模。长请求或积压可能需要更长时间，停机参数要同步调整。
2. 停机后容器必须为 `exited exit=0`，确认没有进程被拉起。非零退出（如 137 强杀）保持停流，先核对 spool、outbox、关停日志与在途写入。主库 pending 必须为 0。逐个检查各实例的独立 `LOG_WRITER_SPOOL_DIR`，marker 的 file 应是最后一个 JSONL 文件，offset 等于文件字节数，且没有更新的待投递文件。未写过日志的空目录可跳过。检查失败或仍有积压时禁止迁移、手改 marker 或删除 spool。发生过内存队列裁剪时，本进程冻结确认位置，须先在原库安全重放并核账。

   ```bash
   docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' apiduo-cn
   docker exec apiduo-cn-mysql sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -BN "$MYSQL_DATABASE" -e "SELECT count(*) FROM task_billing_log_outbox WHERE delivered_at=0"'
   spool=/www/data/apiduo-cn/data/log_spool/apiduo-cn
   cat "$spool/logspool.offset"
   stat -c '%n %s' "$spool"/logspool-*.jsonl
   docker exec apiduo-cn-clickhouse clickhouse-client -q "SELECT count() FROM system.processes WHERE query_kind='Insert' AND positionCaseInsensitive(query,'logs')>0"
   ```

3. 做发布前备份。日常备份只含日志表 DDL。旧键表后台合并可能在停写后继续折叠同秒事件。先记下表名和 UUID，在维护窗口对旧键源表暂停合并（如 `SYSTEM STOP MERGES apiduo_cn_logs.logs`），确认在途合并结束。恢复时按 UUID 确认旧表是否已交换到 staging。保存两表 DDL，在受限目录分别导出 logs 和已有 staging 的原始物理快照，核对各自的 `count() SETTINGS final=0` 与文件行数，随版本长期归档。失败时保留原快照并另存现场，禁止覆盖。交换留下的 `logs_order_backup`、`logs_mergetree_backup` 继承原表 TTL，不能代替永久备份。

   ```bash
   umask 077
   snapshot="/www/backup/apiduo-cn/pre-logs-$(date +%Y%m%d-%H%M%S).jsonl"
   docker exec apiduo-cn-clickhouse clickhouse-client -q 'SELECT * FROM apiduo_cn_logs.logs SETTINGS final=0 FORMAT JSONEachRow' > "$snapshot" && wc -l "$snapshot"
   ```

4. 仅在唯一主实例临时注入 `LOG_SQL_CLICKHOUSE_MIGRATE=true`，禁止在共享配置、滚动发布或多个副本中启用。以下命令在同一维护 Bash 会话中执行。预先将 `VERSION` 设为核准的具体版本号。入库模板需要 `.env`、`.env.db`，应用另读 `/www/data/apiduo-cn/.env`。若现网沿用 `deploy-apiduo-cn.sh` 的单文件插值配置，按实际参数构造数组，必须核实解析出的应用镜像，写死 `:latest` 时先固定到核准版本。记录并核对拉取的镜像 ID。临时覆盖禁用自动重启，迁移失败只执行一次。

   ```bash
   set -euo pipefail
   cd /opt/apiduo-cn
   exec 200>/var/lock/apiduo-cn-deploy.lock
   flock -n 200
   export APIDUO_IMAGE_TAG="${VERSION:?请先设置核准版本}"
   [[ "$VERSION" != latest ]]
   image="ghcr.io/apiduo/apiduo:$VERSION"
   compose=(docker compose --env-file .env --env-file .env.db -f docker-compose.apiduo-cn.yml)
   "${compose[@]}" config -q
   "${compose[@]}" config --images apiduo-cn | grep -Fx "$image"
   docker pull "$image"
   image_id="$(docker image inspect -f '{{.Id}}' "$image")"
   echo "$image_id"
   "${compose[@]}" -f - up -d --pull never --no-deps --force-recreate apiduo-cn <<'YAML'
   services:
     apiduo-cn:
       restart: "no"
       environment:
         LOG_SQL_CLICKHOUSE_MIGRATE: "true"
   YAML
   test "$(docker inspect -f '{{.Image}} {{.HostConfig.RestartPolicy.Name}}' apiduo-cn)" = "$image_id no"
   ```

5. **失败时保持停流，保留退出容器、staging 和快照。** 锁忙、表身份变化、备份冲突、补偿未收敛都需人工核查后再重试。若提示 `events missing from logs`，说明 staging 含独有事件，禁止删除。逐项比对原始快照与两表内同秒同请求的消费、失败和退款事件，先保全并核对缺失事件，再决定如何恢复。**只要 staging 存在就禁止按旧版回滚流程启动旧镜像。**
6. **成功后**核实启动日志、`/api/status` 的 `success=true` 和第 15 节，确认 staging 消失、目标 TTL 正确并完成核账。按 UUID 找到此前暂停合并的旧表，对其当前表名执行 `SYSTEM START MERGES`，勿在新 logs 上遗留停合并状态。移除临时覆盖，用相同镜像重建并恢复常规重启策略。再次检查运行版本、健康状态、preflight 和写入器，确认无积压后再启动其余副本、恢复流量。

   ```bash
   test "$(docker image inspect -f '{{.Id}}' "$image")" = "$image_id"
   "${compose[@]}" up -d --pull never --no-deps --force-recreate apiduo-cn
   test "$(docker inspect -f '{{.Image}} {{.HostConfig.RestartPolicy.Name}}' apiduo-cn)" = "$image_id unless-stopped"
   docker exec apiduo-cn sh -c 'test -z "${LOG_SQL_CLICKHOUSE_MIGRATE:-}"'
   bash /opt/apiduo-cn/preflight.sh
   flock -u 200
   ```

**preflight 第 15 节** 检查引擎、完整排序键、staging、行数、非法 UTF-8 和两张备份表。引擎或键不符、残留 staging、plain 小于 FINAL 都要停下核查。仅在引擎和完整排序键通过、无 staging 且 plain 大于 FINAL 时，才可在低峰确认磁盘和内存余量后执行 `OPTIMIZE TABLE apiduo_cn_logs.logs FINAL`。平时计费读取已使用 FINAL。旧版非法 UTF-8 会阻塞有效 spool 记录的自动重放，应用退回同步写入。保留原始字节、spool 和 marker，人工比对已落库事件与待重放记录，排除重复入账风险并处理非法行后再重启，确认 marker 追平。备份表存在本身无需处理。

## 二·四、ClickHouse 内存预算（Code: 241 的根因）

配置在 `/www/data/apiduo-cn/clickhouse-config/config.d/zz-apiduo-cn.xml`（宿主机挂进容器，
`/etc/clickhouse-server/config.d`）。两个数必须一起看：

| 设置 | 值 | 说明 |
|---|---|---|
| `max_server_memory_usage` | 10G | 进程总上限。**比对的是 RSS，不是 `MemoryTracking`** |
| 容器 `mem_limit` | 12G | `docker-compose.apiduo-cn.yml` 的 ClickHouse 服务；容器内服务端上限 10G，留 2G 给容器/系统开销 |
| 单查询 `max_memory_usage` | 4G | 在 `users.d/zz-apiduo-cn.xml`，只防单条查询 |

> 2026-12-21 线上压测再次触发 `Code: 241`（RSS 3.54G / 旧上限 5G，容器 6G），已扩容到
> 服务端 10G（`10737418240`）、容器 12G；空闲 RSS 约 3.3G，查询余量约 6.5G（重启后 RSS 可降到
> 约 0.9G，运行中因 allocator / page cache 驻留回升到约 3G，余量按 3.3G 估算）。

关键事实：这个上限比的是**进程 RSS**。空闲 RSS 就有 3.3G（分配器驻留 + page cache，
`SYSTEM DROP MARK CACHE` 只能回收约 0.14G），设 4G 时实际只剩 0.6G 给查询 ——
一条 63.7 万行的账单聚合（实测要 500~700MB）就能顶到上限，随后**任何**查询都会被
拒成 `Code: 241 (total) memory limit exceeded`，包括一次几十毫秒的 `count()`。
2026-11-23 账单页「已删除用户查不到账单」的间歇故障就是这么来的。

改这个值**不需要重启**：

```bash
# 改完 config.d 里的 <max_server_memory_usage>，然后
docker exec apiduo-cn-clickhouse sh -c 'exec clickhouse-client --user="$CLICKHOUSE_USER" --password="$CLICKHOUSE_PASSWORD" -q "SYSTEM RELOAD CONFIG"'
# 验证
docker exec apiduo-cn-clickhouse sh -c 'exec clickhouse-client --user="$CLICKHOUSE_USER" --password="$CLICKHOUSE_PASSWORD" -q "SELECT value FROM system.server_settings WHERE name = '"'"'max_server_memory_usage'"'"'"'
```

`system.server_settings.changeable_without_restart` 会告诉你哪些能热改。要动之前先
`cp -a` 备份，`ls zz-apiduo-cn.xml.bak-*` 里留着历次改动的原件。

### 系统日志表（`system.*_log`，2026-12-21 治理后）

`config.d/zz-apiduo-cn.xml` 是 TTL 与采集周期的唯一真相来源，启动时若与表定义不一致
会重建表；改完配置后要用 `ALTER TABLE system.<t> MODIFY TTL ...` 把已有表对齐（同在
一个会话里先 `SET materialize_ttl_after_modify = 0`，避免重写旧 part 触发长时间 mutation）。
TTL 可用 `SYSTEM RELOAD CONFIG` 后热对齐，但采集周期（`collect_interval_milliseconds`
与 `asynchronous_metrics_update_period_s`）只在启动时读入，需 `docker restart apiduo-cn-clickhouse`。

| 表 | TTL | 采集周期 | 说明 |
|---|---|---|---|
| `text_log` | 30 天 | — | `level=information`；旧上限 5G 时后台 merge 失败刷出约 3.85 万条/小时 `Code: 241` Error，导致 10 天膨胀到 3.97M 行 / 2.03 GiB，已 `TRUNCATE` 并随扩容停止 |
| `metric_log` | 14 天 | 10s（默认 1s，表内 `collect_interval_milliseconds`） | 实测 10 天 86 万行 / 224 MiB；降频后行数约 1/10 |
| `asynchronous_metric_log` | 7 天 | 30s（顶层 `asynchronous_metrics_update_period_s`，默认 1s） | 实测 10 天 10.7 亿行 / 577 MiB；表内 `collect_interval_milliseconds` 实测无效，须改顶层周期；降频后约 1/30 |
| `query_log` / `error_log` | 365 天 | — | 慢查询与错误，保留一年 |
| `trace_log` / `part_log` / `processors_profile_log` / `query_metric_log` | 90 / 180 天 | — | 量极小 |

排查入口：`preflight.sh` 第 12 节检查服务端上限（≥8 GiB）、容器 `mem_limit` 大于服务端上限、
RSS 占比（≥70% WARN、≥85% FAIL）、`system` 库分区占用（≥1 GiB WARN、≥4 GiB FAIL）与近 24h
`Code: 241` 计数；第 13 节扫描应用近 24h 日志中的 `task_submission_orphan_risk` 与
`CRITICAL Coding Plan` 风险标记（任务上游已受理但追加预扣失败/落库失败/非 Coding 结算失败
返回 500，或结算重试耗尽），出现 WARN 时需按日志上下文人工核账。

```bash
# 清理系统日志表（只影响 CH 自身诊断数据，不动业务库 apiduo_cn_logs）
docker exec apiduo-cn-clickhouse sh -c 'exec clickhouse-client --user="$CLICKHOUSE_USER" --password="$CLICKHOUSE_PASSWORD" -q "TRUNCATE TABLE system.text_log"'
```

### 定时巡检与告警（`/opt/apiduo-cn/alert-check.sh`）

- cron（root）：`*/10 * * * * /opt/apiduo-cn/alert-check.sh >/dev/null 2>&1`。脚本每次重新执行
  `preflight.sh`，把结果写入 `/www/wwwlogs/apiduo-cn/preflight-alert.log`。任一 `FAIL`、第 7 节 spool 积压、
  第 15 节旧版非法 UTF-8、第 13 节写入器降级或重放失败，以及第 12/13/14 节其他风险
  WARN 时告警（ClickHouse 内存/系统表、任务孤儿/`CRITICAL Coding Plan`/维护无 leader/易支付订阅回调失败
  `epay_subscription_notify_failed` 风险日志、入口 5xx 与 P95 延迟、任务日志 outbox 积压、Coding Plan 维护 leader），同一告警 6 小时内去重，恢复后
  发一条恢复通知。注意脚本先用 `sed` 去掉 preflight 的 ANSI 颜色再按 `^  .*WARN ` 匹配 ——
  preflight 的 `WARN` 后紧跟 `ESC[0m`，不去色直接 grep 会一条也匹配不到。
- 第 14 节（业务指标，近 10 分钟窗口）：
  - **入口 5xx / P95**：读 `/www/wwwlogs/apiduo.cn.log` 与 `tokenplan.apiduo.cn.log`。`rt=` 由 vhost 的
    `log_format apiduo_cn_perf` / `apiduo_tp_perf` 写在 combined 末尾（重载 nginx 后生效；旧行没有
    `rt=`，不参与 P95）。P95 只统计非 `/v1/`、非 `/static/` 的控制台/API 请求（`/v1/` 耗时由上游模型
    与流式输出决定）；样本 <20 不判定延迟。阈值：5xx ≥5 条 WARN、≥15 条或（≥5 条且占比 ≥10%）FAIL；
    P95 ≥1500ms WARN、≥3000ms FAIL。
  - **任务日志 outbox**：`task_billing_log_outbox` 里 `delivered_at=0` 的行数（封顶 1000）、最老行龄
    （`FORCE INDEX idx_tbl_retention` 取最小 id，避免 filesort）与到期未投递数（`idx_tbl_due` 覆盖索引，
    封顶 1000）；三条子查询都不扫 30d 已投递历史。pending ≥100 或最老 ≥120s WARN；
    pending ≥1000 或最老 ≥600s FAIL。
  - **维护 leader**：`system_task_locks` 中 `type='coding_plan_maintenance'` 的 `locked_until` 必须大于
    数据库当前时间（租约 TTL 90s、每 20s 续期）；过期即 FAIL。
- 告警出口配置在 `/etc/apiduo-cn-alert.env`（root 600）：
  - `APIDUO_ALERT_WECOM_KEY=...`：企业微信群机器人 key。**当前值仍与 `linear-agent` 的
    `WECOM_BOT_KEY` 相同（2026-12-21 核对哈希一致）**，告警与 Linear 机器人共用同一个群机器人，
    互抢 20 条/分钟配额。隔离步骤（无需改代码/重启）：在企业微信新建一个只放运维的群 → 添加群机器人
    → 复制 webhook 里的 key → 覆盖写入 `/etc/apiduo-cn-alert.env`（root 600，
    `APIDUO_ALERT_WECOM_KEY=<新key>`），下次 cron 自动生效。
  - `APIDUO_ALERT_WEBHOOK=...`：通用 webhook，POST `{"text": "[apiduo-cn] ..."}`（与
    `check-dashboard-freshness.sh` / `clickhouse-kit/check-tables.sh` 的 `APIDUO_ALERT_WEBHOOK` 同格式）。
- 两个环境变量都未设置时只写本地日志与 `/opt/apiduo-cn/.alert-state`，不会静默丢弃告警；
  排障先看 `preflight-alert.log` 最后几行，再手动执行 `bash /opt/apiduo-cn/alert-check.sh` 复核。
- 已知：`check-dashboard-freshness.sh` 仍只走 `APIDUO_ALERT_WEBHOOK`；若要它也推企微，可在同一 cron
  环境或脚本内导出 webhook 转发。

## 二·五、盗刷追溯链路（出事后靠什么定位到人）

一条请求的 IP 能落到日志里，要下面五条同时成立（preflight 第 9 节把可自动判定的都查了）：

| 环节 | 判据 | 断了会怎样 |
|---|---|---|
| nginx 转发客户端地址 | `proxy_set_header X-Forwarded-For` | 所有请求记成代理地址 |
| 端口只绑回环 | `127.0.0.1:39047 → 3000` | 同网段主机可直连并伪造 XFF |
| 应用信任该代理 | `TRUSTED_PROXIES` 不写全放行 | 同上 |
| 日志开关 | `record_ip_log` 未表态 = 开 | 日志 IP 为空 |
| 保留期 | ClickHouse `logs` TTL 360 天 | 事后查不到 |

**不设 `TRUSTED_PROXIES` ≠ 不能追溯。** 默认只信回环 + 私网，而 nginx 用
`$proxy_add_x_forwarded_for` 把真实地址追加在末尾，gin 从右往左跳过可信代理，
取到的就是真实客户端；客户端自己塞的 XFF 前缀会被忽略（
`middleware/trusted_proxies_test.go` 的 `...StopsAtPublicClientInForwardedChain`
锁的就是这个行为）。

真正的缺口在私网侧：容器同时接在 `apiduo-obs_default` 与 `apiduo-langfuse_default`
上，这两个网络里的任何容器都能绕过 nginx 直连 `apiduo-cn:3000`，而默认信任整个
私网 —— 它可以把 `X-Forwarded-For` 写成任意地址，从而绕过 PAT 的 `allow_ips`
与按 IP 的限流。钉 `TRUSTED_PROXIES` 的价值在这里，不在公网侧。

只有当「容器看到的对端」也在私网里、且你要把信任面收窄时才需要显式钉。钉之前先测：

```bash
ssh ai-prod 'bash /opt/apiduo-cn/preflight.sh --proxy-peer'
```

- 采到 **回环** ⇒ 可以写 `TRUSTED_PROXIES=127.0.0.1/32`，比默认更窄且不影响 ClientIP。
- 采到 **网桥网关**（如 `172.18.0.1`）⇒ 写 `127.0.0.1/32` 会让 ClientIP 恒定成网关，
  日志与 `allow_ips` 一起失效；**正确值是该网关的 `/32`**，比默认值窄且不影响 ClientIP。
  不要写网段——同网络的其它容器能直连应用端口，写 `/24` 等于把它们变成可信代理。

改 `.env` 后必须 `up -d --force-recreate`，`docker restart` 不重读 `env_file`。

> 现网（2026-12-18 14:11 实测）：`--proxy-peer` 采到的对端是 `172.30.12.1`（docker-proxy
> 网桥网关，不是回环），`/www/data/apiduo-cn/.env` 已写 `TRUSTED_PROXIES=172.30.12.1/32`；
> 钉后 nginx 转发仍记真实客户端 IP，容器内 healthcheck 直连 127.0.0.1 不受影响。
> 换宿主 / 换网络后要重新采样。

判据、五类错误取值、前置代理（CDN/七层反代）场景与验证三连，统一见
**`docs/apiduo/proxy-trust.md`**。

## 二·六、Coding Plan 维护任务主拓扑与接管

多副本共用同一主库和 Redis，设置可区分的 `NODE_NAME`，保持时钟同步。新版实例（含 `NODE_TYPE=slave`）通过能力检查后可竞选，其他主节点任务仍遵守原角色配置。切版时先排空全部旧进程，再由 master 完成迁移及历史正补差回填，最后启动其余副本。旧写入者无法同步发布 `tasks.billing_pending_subscription_id`，禁止混跑。该列有单列索引 `idx_task_pending_sub`，大任务表应预留建索引时间和磁盘空间。

Redis 部署建议所有副本统一设置 `CODING_PLAN_REQUIRE_REDIS=true`，包括首次启动。启用 Redis 的节点会在主库登记 Gate epoch 行，初始空值不开放准入。未配置 Redis 的节点默认按该行是否存在判断部署模式，已有登记就不参与竞选。显式配置能覆盖空库首次登记前的时间差。纯 SQL 部署保留一位维护主节点，继续执行回收、归档、留存、资金重试和日志投递，跳过 Gate 恢复，Coding 准入关闭。曾启用 Redis 的集群整体转为纯 SQL 时，需在全部节点停用 Redis 后统一设置 `CODING_PLAN_REQUIRE_REDIS=false`。

主库 `system_task_locks` 中只有一个维护任期。持有者每 20 秒续租，TTL 为 90 秒，候选每 5 秒检查，临近到期按剩余秒数缩短等待。正常退出先停止 worker 再释放，通常 5 秒内接管。崩溃后从最后一次续租算约 90 秒，保守按 95 秒加数据库响应时间排障。接管后立即检查 Gate 引导状态并启动回收，恢复及补偿每 30 秒处理一次。首次引导未发布 ready 或 epoch 不符时准入返回 503。

协调器启动最多等待 1 秒，HTTP 不等引导完成。启用 Redis 时竞选及续租前用 750 毫秒超时执行 PING，缺少 ready 不影响竞选。探测失败时不抢租、不续租，5 秒后复查。连续两次探测失败或连续两轮初始化未能确认 ready 与 epoch 一致，会记录 `Coding Plan Redis capability lost`，取消任期、等待当前资金事务等收尾、释放租约并冷却 60 秒。单节点失联或全局 Redis 中断时，这组维护任务会暂停，未结意图及 outbox 保留，恢复后重新竞选。能力告警与无主告警分别按每分钟至多一次限频。

实例报告 `extra.coding_plan_maintenance` 中的 `last_redis_probe_at`、`last_gate_ready_at`、`last_gate_recovery_at`、`last_maintenance_at` 分别是本进程最近通过探测、确认引导就绪、成功执行恢复批次、维护轮次无错误完成的 Unix 秒，0 表示尚未成功。换主后结合当前持有者、恢复积压和这些时间的推进排查。正差额从意图提交到窗口同步期间会阻止该订阅新增准入和正向追加。持续 503 时检查预留和任务的 pending、Gate 补偿与恢复队列，禁止手动清标。

```sql
SELECT locked_by, task_id, updated_at, locked_until,
       locked_until - UNIX_TIMESTAMP() AS remaining_seconds
FROM system_task_locks WHERE type = 'coding_plan_maintenance';
```

在生产 MySQL 查看上面的租约，在各副本检查进程及日志。

```bash
docker ps --filter name=apiduo-cn
docker logs --since 10m apiduo-cn 2>&1 | grep -E 'Coding Plan (maintenance|reaper|gate (initialization|recovered|recovery))'
```

连续 90 秒未观察到有效持有者会记录 `WARN Coding Plan maintenance has no leader`，之后每分钟至多一次。核对主库连通性、写权限、Redis 和旧持有者存活状态。需要手动接管时，确认另一副本健康，经审批排空并正常停止旧持有者。旧节点失联时等待到期，禁止手改锁行或并发拉起独立维护进程。复查新 `task_id`、`locked_until` 持续推进、`lease acquired` 日志和积压变化。实例报告的 `extra.coding_plan_maintenance` 为最近一次观测。

### 管理员重建 Gate 与审计核实

切版时由 master 先迁移主库表 `coding_plan_gate_rebuild_ops` 和补偿索引 `idx_cpgc_pending_age`。补偿历史表大时预留建索引时间和空间。排空旧写入者后再开放重建入口，避免旧实例绕过操作 ID。

管理员通过 `POST /api/apiduo/admin/coding/subscriptions/:id/gate/rebuild` 发起重建。请求体可省略。建议调用前生成并保存唯一的 `operation_id`，超时或响应丢失时由同一管理员针对同一订阅重发原 ID。首尾空白会被去掉，余下最多 64 个字符，只接受大小写英文字母、数字和 `._:-`。省略或留空时服务端生成 ID，若未收到响应，先按订阅查记录。可选 `reason` 最多 200 个字符。两字段都禁止填写密钥或凭据。

```json
{"operation_id":"gate-42-20261221-01","reason":"核对窗口恢复结果"}
```

成功响应的 `data` 示例为 `{"subscription_id":42,"rebuilt":true,"operation_id":"gate-42-20261221-01"}`。以响应体的 `success` 判断业务结果。同一 ID 只执行一次，其他订阅或操作者复用会被拒绝。

| 主库状态 | 含义和处理 |
|---|---|
| `pending` | 意图已提交，尚无确认结果。同 ID 返回正在处理。租约 60 秒，执行中每 10 秒续期。检查维护主节点及续期情况，勿抢跑第二次重建。 |
| `succeeded` | 重建成功，成功审计已入 outbox。同 ID 返回原成功结果。 |
| `failed` | 执行返回错误，失败审计已入 outbox。同 ID 返回原类错误。排除互斥占用或存储故障并核对实际状态后，再用新 ID 发起。 |
| `pending_verification` | 租约过期且没有提交结果，维护主节点已写入待核实审计。Redis 可能已完成交换。同 ID 只提示核实，后台不会重放这次操作。 |

在主库查看未决操作，时间均为 Unix 秒。示例订阅号为 42。第二条查询从意图快照提取原始事件号，在生产 MySQL 使用。SQLite 可用 `json_extract(payload, '$.event_id')`，PostgreSQL 可用 `payload::jsonb ->> 'event_id'`。

```sql
SELECT id, operation_id, user_subscription_id, state, lease_until,
       started_at, finished_at, updated_at, failure_summary
FROM coding_plan_gate_rebuild_ops
WHERE state IN ('pending', 'pending_verification')
ORDER BY id LIMIT 100;

SELECT operation_id, state, started_at, finished_at,
       JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_id')) AS event_id
FROM coding_plan_gate_rebuild_ops
WHERE user_subscription_id = 42 ORDER BY id DESC LIMIT 50;
```

用查得的事件号分别核对主库 outbox 和日志库审计。日志库可独立部署。投递前 `delivered_at=0`，已投递的 outbox 到期可被清理。意图快照用于还原请求，实际结果以状态和最终审计为准。

```sql
SELECT event_id, attempts, claim_until, delivered_at
FROM audit_outbox WHERE event_id = '<event_id>';

SELECT event_id, created_at, user_id, request_id, success, content
FROM audit_logs WHERE action = 'coding_plan.gate_rebuild'
  AND event_id = '<event_id>';
```

MySQL 日志库也可直接按订阅查最近七天的审计，包含引入操作 ID 前的记录。

```sql
SELECT event_id, created_at, user_id, request_id, success, content
FROM audit_logs
WHERE action = 'coding_plan.gate_rebuild'
  AND created_at >= UNIX_TIMESTAMP() - 604800
  AND JSON_UNQUOTE(JSON_EXTRACT(other, '$.op.params.user_subscription_id')) = '42'
ORDER BY created_at DESC, event_id DESC LIMIT 50;
```

遇到 `pending_verification` 时，先确认旧执行者已结束、订阅 hold 已释放。核对 Redis 的 `coding:v4:gate:ready` 与主库 `coding_plan_gate_epoches` 的 epoch，对照订阅窗口代际、版本、有效预留与结算记录，检查 Redis 短长窗用量、并发成员和未决补偿。确认仍需修复后带**新的** `operation_id` 重建，在原因中引用原 ID。保留旧行及审计，不手改状态或 Redis 键。

维护每轮最多核实 20 条过期意图。`rebuild_pending` 和 `rebuild_verification` 统计按开始时间从早到晚合取的最多 201 条，`rebuild_limited=true` 表示超过 200 条，`oldest_rebuild_age` 从操作开始计时。待核实行会保留，人工处理后也可在水位中看到。补偿的 `oldest_pending_age` 按最早有效 `created_at` 计算。到期重试和新事件分别记录 `due_retry`、`due_fresh`，各含至多一条超出批量的探测行，`retry_limited`、`fresh_limited` 独立标记超限。

## 二·七、Coding Plan 切版前置检查与遗留补偿

**切到 v4 前必须排空旧进程，包括后台 worker。** 旧版无法识别新信用格式、版本事件或 `execution_state`。v4 引导会封住 v1–v3 并撤销旧 ready。禁止混跑、手改引导锁或直接回退镜像。需要回退时先停流、核账，按经审批的一致性恢复方案处理主库和 Redis。

`preflight.sh` 第 10 节只读主库。无表或没有遗留记录显示 OK，查询失败显示 FAIL。非零显示 WARN，因为新版有自动恢复路径，但切版前必须安排排空和核账。能识别事件的旧版本可先停止接单并排尽队列。不支持该类型的旧消费者可能循环报错，不能让它带存量继续运行。

以下 SQL 在 MySQL 使用二进制比较，保留大小写和尾空格差异。PostgreSQL 和 SQLite 的标准项目表将两处 `CAST(kind AS BINARY)` 换成 `kind` 即可。时间为 Unix 秒，NULL 与空串分列统计。不同种类可能属于同一订阅，去重订阅总数以第一条查询为准。

```sql
SELECT COUNT(*) AS pending, COUNT(DISTINCT user_subscription_id) AS subscriptions,
       MIN(created_at) AS oldest, MAX(created_at) AS newest
FROM coding_plan_gate_compensations
WHERE resolved_at = 0 AND (kind IS NULL OR CAST(kind AS BINARY) NOT IN
('sync_window','release_all','release_concurrency','advance_revision','release_inflight','failed_admission'));

SELECT exact_kind, COUNT(*) AS pending
FROM (
  SELECT CAST(kind AS BINARY) AS exact_kind FROM coding_plan_gate_compensations
  WHERE resolved_at = 0
) AS events
WHERE exact_kind IS NULL OR exact_kind NOT IN
('sync_window','release_all','release_concurrency','advance_revision','release_inflight','failed_admission')
GROUP BY exact_kind;
```

若仍有 `set_window`、未知或空类型，保存统计和备份，确认旧实例全部退出后再启动新版。受影响订阅准入返回 503。维护主节点将其标为 `coding_gate_recovery`，每轮最多标记 200 个订阅。新版按主库重建并核验窗口、席位和版本，确认无新遗留事件后才按重建高水位结清。不要手工改 `resolved_at` 或删除补偿。

```bash
docker logs --since 30m apiduo-cn 2>&1 | grep -E 'Coding Plan gate (unsupported compensation|queued|recovered subscription .*resolved=|recovery failed)|Task billing log'
```

主节点接管后及每 10 分钟汇总存量，清零后不再打印该告警。复跑 SQL 确认清零并验证准入。若持续不降，核对订阅是否仍存在、主节点租约、Redis 容量及重建错误。没有对应订阅的孤立记录需人工核账。

异步任务首笔、差额和失败退款日志都在主库 `task_billing_log_outbox` 留存。首笔统计在插入任务时直接入账，批量更新开启时也如此。关闭消费日志会跳过首笔和正差额的日志，退款、必要的回退审计及统计仍保留。切版前排空旧写入者，确保独立 SQL 日志库已迁移可空列 `logs.task_event_key` 和唯一索引 `idx_logs_task_event`。ClickHouse 按前文“ClickHouse 日志表迁移门禁与运维”和 preflight 第 15 节核验，必须使用带完整 `cityHash64(...)` 事件键的 `ReplacingMergeTree`，禁止按旧双字段排序键准备新库。旧版同名 `release_all` 缺少完整窗口快照时，按第 10 节提示由新版从主库重建后核销，禁止手工重放。请求或轮询路径即时投递总预算 1 秒，后台重算只提交资金与 outbox，维护主节点的独立 worker 每 5 秒补投。排查 `Task billing log outbox pending` 时用下面的只读查询，按 `event_key` 对照 SQL 日志库 `logs.task_event_key`。ClickHouse 首笔按载荷 `initial_request_id` 查询原请求，差额和退款按 `event_key` 查询 `logs.request_id`。已投递行保留 30 天。未投递行不能清理。

```sql
SELECT event_key, created_at, attempts, next_retry_at, claim_until, last_error
FROM task_billing_log_outbox WHERE delivered_at = 0
ORDER BY next_retry_at, id LIMIT 20;
```

### 处理失联执行的预扣

执行失联超过两小时后，回收器将其标为 `uncertain`，保留预扣和并发槽。由管理员通过管理会话或管理员 PAT 处理。先以 `billing:read` 查询 `GET /api/apiduo/admin/coding/subscriptions/:id/uncertain-reservations?cursor=0&limit=50`。按 `next_cursor` 翻页，0 表示结束，每页最多 100 条。待结算项应优先恢复原结算。

确认上游已停止执行，按请求号、订阅和席位核对上游账单，保留原始凭证。使用 `billing:write` 调用 `POST /api/apiduo/admin/coding/subscriptions/:id/uncertain-reservations/:requestId/resolve`，提交 JSON 四个必填字段。请勿填写密钥、令牌或上游报文。

- `actual_quota` 是核实后的整数总用量，范围 0 至 2147483647。0 表示全额释放，可以据实补扣至超出席位预算。
- `expected_revision` 取列表中本次看到的 `revision`。
- `reason` 填处置理由（1 至 200 字），`evidence` 填消费或未消费的凭证说明（1 至 500 字）。审计事件 `coding_plan.uncertain_settle` 保存金额、版本、操作者及两段文本的长度与 SHA-256 摘要，原始证据应另行保管。

成功后预留转为 settled，按实际额计入有效窗口，Gate 同步后释放并发槽。Redis 暂不可用时由补偿队列重试。检查响应的 `success`、账本和窗口。重复、版本变化、执行恢复、关联任务或该用户仍有旧任务索引未回填等冲突返回 HTTP 409，重新查询并核对证据，禁止盲重试。返回超时先查列表和审计，迟到的同步结算不会覆盖已核销金额。

## 二·八、Coding Plan Redis 容量预算与验收

入库模板用 Redis 8、AOF 和 `noeviction`，容器 768 MiB，`maxmemory` 512 MiB。多出的 256 MiB 用于分配器、碎片、进程和 AOF 重写，仍要实测写时复制开销。旧上限 192 MiB 低于单个全年满桶订阅的历史覆盖重建峰值，其他业务和重建影子都不计时也只够约 107 个七天满桶订阅。

| 单订阅场景 | 历史基准（字节） | 换算 |
|---|---:|---:|
| 7 天，604,800 行，10,080 个分钟桶，稳态增量 | 1,865,440 | 1.78 MiB |
| 366 天，527,040 个分钟桶，稳态增量 | 99,949,368 | 95.32 MiB |
| 366 天覆盖重建，旧窗口与影子同时在内存 | 202,864,608 | 193.47 MiB 峰值 |

数据来自 `model/apiduo_coding_plan_gate_bench_test.go` 的规模基准，历史环境为 Redis 7.4.12、510 MiB、关闭 AOF/RDB。MiB 按字节除以 2²⁰，GiB 除以 2³⁰。2026-12-20 在隔离 Redis 8.12.2、768/512 MiB、AOF 开启的复测中，7 天与 366 天稳态增量分别为 859,376 和 42,329,672 B，覆盖重建服务端峰值分别为 4,344,712 和 87,760,032 B。不同版本、数据分布和并发会改变结果，预算仍取历史高值，开售前按目标规格复验。

- 仅稳态就需约 `1.78 × 七天满桶数 + 95.32 × 全年满桶数` MiB。1,000 个七天订阅约 1.74 GiB，1,000 个全年订阅约 93.1 GiB。两者均超出模板。
- 保守预算在上述稳态和其他业务高水位之上，每个并行全年重建再预留至少两倍峰值（约 387 MiB）。512 MiB 模板扣除一份预留仅余约 125 MiB，放一个全年满桶订阅后其他业务只剩约 30 MiB。售前以实测峰值和并行重建数核算，余量不足就限制销售、先扩容。
- 两倍峰值向上取整到 400 MiB，作为有限上限的最低检查线。维护主节点每 30 秒读取 `INFO memory`。低于下限或使用率 ≥60% 报 WARN，≥80% 报 CRITICAL。状态变化立即告警，同级每 10 分钟至多一次。`noeviction` 到顶会拒写，闸门可能返回 503。`maxmemory=0` 跳过比例告警，仍须检查容器上限。
- `preflight.sh` 第 11 节更严格。有限上限低于 400 MiB、使用率 ≥80% 或策略非 `noeviction` 均 FAIL。使用率 ≥60% 且低于 80%、无限制或读不到指标时 WARN。无法读数时不能据此确认容量。

**验收只能用独立临时 MySQL 和 Redis。** 夹具会清空所选 Redis 库并删除测试表，不得指向生产或共享开发实例。在仓库根目录设置 `TEST_MYSQL_DSN` 和 `TEST_REDIS_ADDR`，使用仅回环可达的临时实例。基准使用无密码 Redis 客户端。按生产资源和持久化选项启动，每个场景最好用全新实例隔离历史峰值。

```bash
(
set -euo pipefail
: "${TEST_MYSQL_DSN:?必须指定独立测试库}" "${TEST_REDIS_ADDR:?必须指定独立 Redis}"
export TEST_MYSQL_DSN TEST_REDIS_ADDR
for scenario in 7d 366d; do
  APIDUO_BENCH_SCENARIO="$scenario" APIDUO_BENCH_ROWS=604800 \
    go test -tags apiduo_bench -count=1 -timeout 30m -v ./model -run '^TestCodingPlanGateScaleBench$' | awk '
      { print }
      /^--- PASS: TestCodingPlanGateScaleBench / { passed=1 }
      /--- SKIP:/ { skipped=1 }
      END { if (!passed || skipped) exit 1 }'
done
)
```

读 `BENCH M1 overwrite_delta`、`memory phase=after_free` 和 `BENCH M2 phase=overwrite` 的 `duration`、`peak_used`、`server_used_memory_peak`。后者是服务端历史峰值，采样值可能漏掉瞬时尖峰。再叠加预计的其他业务与并发重建负载。验收要求稳态和重建峰值均低于 `maxmemory`，无新增 OOM、淘汰或容器 OOMKill，RSS 和容器内存也有余量。生产只读复核命令如下。

```bash
docker exec apiduo-cn-redis sh -c 'export REDISCLI_AUTH="$REDIS_PASSWORD"; redis-cli --raw INFO all' \
  | grep -E '^(used_memory|used_memory_peak|used_memory_rss|maxmemory|maxmemory_policy|evicted_keys|errorstat_OOM|aof_enabled):'
docker stats --no-stream apiduo-cn-redis
docker inspect -f '{{.State.OOMKilled}}' apiduo-cn-redis
```

扩容前先核对宿主机余量、备份与 AOF 状态，同步提高 compose 的 `mem_limit` 和 `--maxmemory`。单实例重建会中断服务，需审批、排空流量并安排维护窗口。有主从时先扩副本，确认追平后受控切换，逐台处理。单实例在部署目录先用 `docker compose --env-file .env --env-file .env.db -f docker-compose.apiduo-cn.yml config -q` 校验，不打印配置。成功后执行 `docker compose --env-file .env --env-file .env.db -f docker-compose.apiduo-cn.yml up -d --no-deps --force-recreate apiduo-cn-redis`，保持原数据挂载和密码。确认健康、AOF 加载完成、预检通过、维护主节点和 Gate 恢复正常后再放量。

## 三、发版（push main 自动发版）

```bash
git push origin main          # 触发 brand-release：patch 自增 → 构建 → 冒烟 → 推 GHCR + tag
gh release list -R apiduo/apiduo --limit 1   # 确认新版本号，别凭记忆
V=<version>
ssh ai-prod "docker pull ghcr.io/apiduo/apiduo:$V && cd /opt/apiduo-cn && APIDUO_IMAGE_TAG=$V docker compose -f docker-compose.apiduo-cn.yml up -d apiduo-cn"
ssh ai-prod 'curl -s --noproxy "*" http://127.0.0.1:39047/api/status | grep -o "\"version\": *\"[^\"]*\""'
```

**优先用锁脚本**：`deploy-apiduo-cn.sh` 把 pull / up / 健康检查包在一个
`flock` 里，并在启动前清掉上一次中断留下的半成品容器。

```bash
scp deploy/prod/deploy-apiduo-cn.sh ai-prod:/opt/apiduo-cn/
ssh ai-prod '/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.287'
```

为什么需要它：`docker compose up -d` 不是原子操作，先 Removed 旧容器再建新的。
两个 compose 同时跑时第二个会撞名（`Conflict: /<id>_apiduo-cn already in use`），
重试则可能停在「旧容器已删、新容器 Created 未 Start」——站点没有实例。
2026-12-02 升 0.0.287 时实测中断 1–2 分钟。手工执行时也要先 `docker ps` 确认
没有别的部署在跑，撞到 Conflict 先 `docker ps -a` 看有没有 `Created` 残留。

注意：`/opt/apiduo-cn/` 里**没有** `docker-compose.yml`，只有 `docker-compose.apiduo-cn.yml`，
所以必须带 `-f`，否则报 `no configuration file provided`。

坑：

- **必须先 `docker pull` 再 `up -d`**。compose 只看配置不看 digest，直接 up 不会拉新镜像，
  表现是"发了版但版本号没变"。线上曾因此白跑一轮。
- **`docker restart` 不重读 `env_file`**。改了 `.env` 必须
  `docker compose -f docker-compose.apiduo-cn.yml up -d --force-recreate apiduo-cn`。
- **镜像标签必须显式传**：compose 里是 `${APIDUO_IMAGE_TAG:-latest}`，而 `.env` 没有这个变量。
  不传就会落到 `:latest`，跑起来的可能不是你要的版本。
- 部署机偶尔卡在 `up -d` 的隐式 pull 十几分钟。手动 pull 会解开。
- commit message 里只要出现 `[skip release]`，整次发版被跳过。

## 四、回滚（三级，从快到慢）

**存在 `logs_replacing_staging` 时禁止启动旧镜像。** 保留两表与原始快照，按上文迁移门禁核对并恢复。

**Coding Plan v4 不可按本节直接降回旧版。** 跨版本恢复见二·七。

**第 1 级：回滚镜像（30 秒，首选）**

```bash
ssh ai-prod 'cd /opt/apiduo-cn && APIDUO_IMAGE_TAG=0.0.118 docker compose up -d apiduo-cn'
```

`APIDUO_IMAGE_TAG` 只在入库版 compose 里生效。线上现版写死 `:latest`，
回滚要临时改 `image:` 那一行为具体 tag，或把入库版 compose 换上去（推荐后者，一次性）。

回滚前确认 GHCR 上有该 tag：`gh release list -R apiduo/apiduo`。
注意**服务器本地只有 0.0.14 及更早的镜像**，0.0.115+ 的 tag 都得重新 pull。

**第 2 级：回滚配置**

`/opt/apiduo-cn/` 下有一串 `docker-compose.apiduo-cn.yml.bak-*`。
改坏了就 copy 回最新那个，再 `up -d`。

**第 3 级：回滚数据（有损，最后手段）**

见下一节。会丢最后一次备份之后的数据。

## 五、备份与恢复

```bash
ssh ai-prod '/opt/apiduo-cn/backup-cn.sh'              # 手动跑一次
ssh ai-prod 'ls -lh /www/backup/apiduo-cn/$(ls /www/backup/apiduo-cn | tail -1)/'
```

每个快照三个文件：

| 文件 | 内容 | 丢了会怎样 |
|---|---|---|
| `mysql.sql.gz` | 主库全量（渠道/令牌/用户/额度/价格） | 站点回空库，要重录几十个渠道密钥 |
| `data.tar.gz` | `/data` 里的业务文件（不含 logs） | 历史上传文件 404，业务能跑 |
| `clickhouse-schema.sql` | 日志表 DDL + TTL | 不影响业务，只影响追溯 |

**为什么 ClickHouse 不备数据**：日志是审计数据，不是恢复业务的最小集合；141 万行/天全量导出
的代价远大于收益，长期保留靠 CH 自己的 TTL（360 天）与磁盘冗余。真要异地长留，走对象存储。

**恢复 MySQL（已演练过，2026-11-12）**：

```bash
PASS=$(docker exec apiduo-cn-mysql printenv MYSQL_ROOT_PASSWORD)
docker exec -e MYSQL_PWD="$PASS" apiduo-cn-mysql mysql -uroot -e \
  'CREATE DATABASE IF NOT EXISTS apiduo_cn CHARACTER SET utf8mb4'
zcat /www/backup/apiduo-cn/<时间戳>/mysql.sql.gz \
  | docker exec -i -e MYSQL_PWD="$PASS" apiduo-cn-mysql mysql -uroot apiduo_cn
# 恢复后必须复查
curl -s --noproxy '*' http://127.0.0.1:39047/api/setup    # root_init 必须为 false
```

演练记录：2026-11-12 19:24 的备份导入临时库，41 表 / 14 渠道 / 54 令牌 / 42 用户，
与生产逐项相等。

**诚实边界**：备份在同机 `/www/backup`，只防误删/逻辑损坏，**不防磁盘或主机整体故障**。
异地副本是待办（见第八节）。

## 六、已知坑

1. **`apiduo-cn-mock` 是野容器**。7 天前手工 `docker run` 的 python mock（e2e 用的假上游），
   挂在 `apiduo-cn_default` 网络上。`docker compose down` 会因
   `network has active endpoints` 失败 —— 先 `docker stop apiduo-cn-mock`。
   正式上线前建议直接停掉；要留就先 `docker network connect` 到别的网络。
2. **`/opt/apiduo-cn/.env` 是 0 字节**。那是 compose 变量插值文件，不是应用 env；
   应用的 env 在 `/www/data/apiduo-cn/.env`。两份别混。
3. **不设 `TRUSTED_PROXIES` 是有意的**（2026-11-12 的结论）。当时只有「回环/网关」两个选项，
   设回环会让 ClientIP 变内网地址，令牌 `allow_ips` 白名单直接失效。
   现行做法：用 `preflight.sh --proxy-peer` 采到真实对端后钉成**该对端的 `/32`**，
   比默认私网更窄且不改变 ClientIP，见 `docs/apiduo/proxy-trust.md`。
4. **端口只能绑 `127.0.0.1`**。裸绑 `0.0.0.0` 后同私网主机可伪造 `X-Forwarded-For` 绕过白名单。
5. **healthcheck 里 CH 密码必须 `$$VAR`**。单引号会让变量不展开，CH 永远 unhealthy，
   进而卡死应用的 `depends_on`。
6. **CH 的 config.d 必须挂目录不能挂单文件**。单文件绑 inode，`sed -i` 换文件后容器里还是旧内容，
   且无任何报错。
7. **`LOG_SQL_DSN` 同一条串被两个解析器读**：native 认 `?database=`，GORM 只认路径段。
   写错会"日志页空白但库里有数据"。0.0.117 起启动会校验并直接报错。
8. **nginx 配置在 `http` 块内 include**，`limit_req_zone` / `ssl_session_cache` 的名字是全局的，
   必须带 `_cn` 后缀，否则与同机其他站点重名导致 `nginx -t` 失败。

## 七、安全面（已核查，2026-11-12）

- `/.env`、`/.git/config`、`/one-api.db` 之类路径返回的都是前端 `index.html`（SPA fallback），
  **不是文件泄漏**。
- 管理 API（`/api/channel/`、`/api/option/`、`/api/user/`）无鉴权访问全部 401，鉴权正常。
- `/api/setup` 无鉴权且暴露 `root_init`，属必需接口；**每次重建库后要复查它为 false**。
- 背景扫描噪音很大（`.git/config` 79 次、`.env` 37 次），均为扫描器，可忽略。

## 八、待办

- [ ] **异地备份**：同机备份不防盘坏。有 MinIO（`apiduo-langfuse-minio`），可每日上传一份
      `mysql.sql.gz`（62K，成本可忽略）。需要单独的桶与凭据。
- [x] **告警**：preflight + 风险日志已由 `alert-check.sh` 每 10 分钟巡检并推送企业微信群机器人
      （`/etc/apiduo-cn-alert.env`）；`check-dashboard-freshness.sh` 每 5 分钟。2026-12-21 起第 14 节
      并入入口 5xx/P95、任务日志 outbox 积压、Coding Plan 维护 leader，并修复 alert-check 因 ANSI 颜色
      匹配不到真实 WARN/FAIL 行的问题。
- [ ] **告警机器人独立**：`/etc/apiduo-cn-alert.env` 的 key 与 `linear-agent` 的 `WECOM_BOT_KEY`
      相同（哈希一致）。需人工在企微新建运维群机器人并把新 key 覆盖写入该文件，详见二·四。
- [x] **遗留 `sso-apiduo` 栈已下线（2026-12-21）**：`apiduo-sso-bff`（1.0.0，39082）与
      `apiduo-adapter`（1.2.0，39083）已 `docker compose stop`（Exited，重启策略 unless-stopped
      保证不会自启；数据与 compose 保留在 `/opt/sso-apiduo` 便于回滚）；旧域名
      `apiduo.1task.cn-ssl.conf` 的 `include apiduo-sso.inc` 已删除，`apiduo-sso.inc` 移出
      vhost 目录，备份在 `/root/nginx-retired-20261221-144622/`。旧域名 `/` 与 `/sso/*` 现回退到
      旧 New API 实例（39045，SPA 200）；`sso.1task.cn` 走 healthy 的 `sso-bff` 1.0.4（39070）
      不受影响。回滚：把备份的两个文件拷回 vhost 目录、`nginx -t && nginx -s reload`，
      `cd /opt/sso-apiduo && docker compose start`。
- [ ] **限流口径统一**：nginx 边缘 `600r/m/IP burst=120`，应用层 `600000/180s`，
      两者差三个数量级。上线前需按真实流量形态定一个口径（见第九节）。
- [ ] **Chrome/agent 握手 429**：`CRITICAL_RATE_LIMIT` 的 key 是 `"CT"+ClientIP`，
      登录 / refresh / 2FA / OAuth / agent 握手共用同一个计数器，会互相打满。

## 九、明天上线前需要拍板的两个数

1. **nginx 边缘限流**：现在 `600r/m/IP`（= 10 rps）。
   - 面向浏览器用户：够用（一屏请求约 30-50 个，`burst=120` 能接住）。
   - 面向 API/agent 客户端：单 IP 10 rps 极易打满，且 ClientIP 若被 NAT 聚合，
     整栋楼共享 600r/m。实测 20 万请求里已有 325 个 429。
2. **`CRITICAL_RATE_LIMIT=30/1800s`**：登录、refresh、2FA、agent 握手共用，
   平均 1 次/分钟。正常用户刷新几次控制台就可能被锁 30 分钟。
