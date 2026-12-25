# 站点清单与运维细节

`MEMORY.md` 只留硬约束，主机 IP / 路径 / 回滚命令这类手册信息放这里。新增站点也写这里。

## jieapi.com（core-1）

- 入口 nginx → `upstream jieapi_apiduo`：`127.0.0.1:3002` 主，`127.0.0.1:3003 backup`（同机 standby，
  `--profile local-standby`）。切流共 **3 处活引用**：本 upstream、`aapi.cn.conf` 的 `proxy_pass`、
  `cn.jieapi.com.conf` 的 upstream（后两者有真实流量，必须一起切）。`0.apiduo-canary.conf` 里
  `map $apiduo_split` 的 `"1"` 分支当前没有 `proxy_pass` 引用，是死配置。
- core-3 备节点已下线，`61.111.253.243:3003` 的 backup 已注释。
- 容器 `jieapi-apiduo` 跑后台任务（billing 出账、增长派生、保留期清理），`app.env` 在
  `/www/docker/apiduo/`。**`CRYPTO_SECRET` 与 `SESSION_SECRET` 不可换** —— 换了等于所有会话与密文作废。
- 升级**禁止 stop-then-up**。无 schema 变更可走 `deploy/jieapi/rolling.sh <tag>`；**带 schema 变更
  （新代码读新列）的版本不能先升备槽位**（slave 不迁移），顺序为「切流到旧版备槽 → 升主槽位跑迁移 →
  回切 → 升备槽位」。重建任何仍吃过流量的容器前先 `docker stop -t 240` 等长请求，
  直接 `up -d` 的默认 10 s 停机会杀掉在途长请求。
- 当前版本 `0.0.411`（2026-12-25 13:49，旧版备槽 3003（0.0.410）接流 → 主槽优雅停 116 s → 主槽 0.0.411 → 回切 → 备槽 0.0.411；备份 `/www/backup/jieapi-upgrade/schema-20261225-134505`（431M）；主备 healthy、autoheal running；镜像 `sha256:55e8ca57…`；无 schema 变更；报告 `docs/apiduo/oxlint-governance-0.0.410-0.0.411-rollout-2026-12-25.md`）。0.0.410（2026-12-25 13:31，主槽停 40 s；备份 `schema-20261225-132904`；镜像 `sha256:875b0a7a…`；含 oxlint WP1–WP4 + 并行 pricing 三个提交）；0.0.409（2026-12-25 12:19，旧版备槽 3003（0.0.408）接流 → 主槽优雅停 34 s → 主槽 0.0.409 → 回切 → 备槽 0.0.409；备份 `/www/backup/jieapi-upgrade/schema-20261225-121709`（431M）；主备 healthy、autoheal running；镜像 `sha256:d6f97996…`；无 schema 变更；报告 `docs/apiduo/model-lifecycle-0.0.408-0.0.409-rollout-2026-12-25.md`）。0.0.408（2026-12-25 11:57，主槽优雅停 302 s 触 `-t 300` 上限；备份 `schema-20261225-115032`）；0.0.407（2026-12-25 11:28，备份 `schema-20261225-112502`，主槽停 90 s）；0.0.406（2026-12-25 11:03，旧版备槽 3003 接流 → 主槽 0.0.406 → 回切 → 备槽 0.0.406；备份 `/www/backup/jieapi-upgrade/schema-20261225-105902`（431M）；主备 healthy、autoheal running；无 schema 变更；含 0.0.403 卡片排版 + 0.0.405 详情页性能 + 配置热更新修复 + 0.0.406 价格格高度修复；报告 `docs/apiduo/model-lifecycle-0.0.406-rollout-2026-12-25.md`）。0.0.404：2026-12-25 10:33（卡片排版对齐美化 + 红色动态 New/FREE）；0.0.401（2026-12-25 02:24，NEW 徽标重绘为单颗冰晶四芒星 + 暗色深蓝玻璃胶囊/亮色珍珠蓝；纯前端，无 schema；走旧版备槽接流 → 升主槽 → 回切 → 升备槽；主备 `0.0.401 healthy`、autoheal running）。报告 `docs/apiduo/model-lifecycle-0.0.401-rollout-2026-12-25.md`。0.0.400：2026-12-25 01:32（促销 `-20%` 票根 + 卡片 Apple 流体质感；报告 `docs/apiduo/model-lifecycle-0.0.400-rollout-2026-12-25.md`）。0.0.399：2026-12-25 00:42（NEW 全息镜面徽标 + 促销票券图标；报告 `docs/apiduo/model-lifecycle-0.0.399-rollout-2026-12-25.md`）。0.0.398：2026-12-24 22:51（自动下架改按 `listed_at` 起算 + `release_date` 补灌；报告 `docs/apiduo/model-lifecycle-0.0.398-rollout-2026-12-24.md`）。0.0.397：2026-12-24 21:50（模型生命周期与促销上线，带 schema 迁移；报告 `docs/apiduo/model-lifecycle-0.0.397-rollout-2026-12-24.md`）。0.0.391：2026-12-23 21:45（模型广场排序/下钻/折扣 + 品牌文案 + 最新上线排序兜底）。
  `rolling.sh`（2026-12-23 21:58 起）会同步切 `0.apiduo-canary.conf`、`aapi.cn.conf`、`cn.jieapi.com.conf` 三处上游，并在优雅停机前暂停 `autoheal`（`AUTOHEAL_CONTAINER_LABEL=all`，否则会把旧容器重启）、结束或异常退出时恢复；core-1 无 `docker compose` 子命令只有 `docker-compose`。
  升级记录 `docs/apiduo/jieapi-upgrade-0.0.391-2026-12-23.md`；0.0.385：`docs/apiduo/jieapi-upgrade-0.0.385-2026-12-23.md`；0.0.384：`docs/apiduo/jieapi-upgrade-0.0.384-2026-12-23.md`；0.0.383：`docs/apiduo/jieapi-upgrade-0.0.383-2026-12-22.md`
  0.0.313：`docs/apiduo/jieapi-upgrade-0.0.313-2026-12-17.md`；
  0.0.312：`docs/apiduo/jieapi-upgrade-0.0.312-2026-12-15.md`；
  0.0.302：`docs/apiduo/jieapi-upgrade-0.0.302-2026-12-14.md`；
  0.0.300：`docs/apiduo/jieapi-upgrade-0.0.300-2026-12-11.md`；
  0.0.297：`docs/apiduo/jieapi-upgrade-0.0.297-2026-12-11.md`）。
- **0.0.383 已上线**（2026-12-22 23:52）：ClickHouse logs 事件键迁移走在线 `log-migrate prepare`
  + 停写窗口接管，实测服务不可用 **5 分 14 秒**（23:46:25–23:51:39），升级报告
  `docs/apiduo/jieapi-upgrade-0.0.383-2026-12-22.md`（含窗口明细、影响面、经验）。
  在线准备 574 s（拷贝 406.5 s + 在线对账 143.9 s）；窗口内大头为优雅停 121 s（命中应用 120 s 上限）
  与 `MODIFY TTL` 132.5 s（等合并让锁）；对账仅一轮 42.3 s。nginx 维护开关：
  `extension/{jieapi.com,api.jieapi.com,aapi.cn,cn.jieapi.com,tasks.aapi.cn}/99-maintenance.conf`
  检测 `/www/wwwroot/.jieapi-maintenance.on` 存在即 503（逐请求，无需 reload；删除即恢复）。
  操作步骤与预演数据见 `docs/apiduo/jieapi-upgrade-0.0.383-prepare-finalize-2026-12-22.md`；
  0.0.313 → 0.0.382 原版迁移预演见 `docs/apiduo/jieapi-upgrade-rehearsal-0.0.382-2026-12-22.md`。
- **管理接口凭据在 jump**：`/root/.config/apiduo/pats.yml`（0600，由 auto-ansible 下发，勿手改）。
  jieapi.com 的 `jump-pat`（user 1，含 `channel:sensitive_write`）**只允许 jump 出口 IP** 调用，
  从本机或 core-1 直连会 403。改渠道用 `GET /api/channel/:id` → 改 `settings` → `PUT /api/channel/`，
  只提交 `id/name/type/models/group/settings` 即可（`Updates` 忽略零值，密钥与 base_url 不提交就保持不变）。
- 预演环境在 `/www/docker/apiduo-rehearsal/`：env 按目标版本派生（当前 `app-0382.env`；
  含开关版 `app-0382-migrate.env`），MySQL `jieapi_apiduo_rehearsal`、CH `new_api_logs_rehearsal`、
  Redis db9、`127.0.0.1:3005`；容器 `apiduo-rehearsal`（**必须 master + `UPDATE_TASK=false`**）。
  预演报告：`docs/apiduo/jieapi-upgrade-rehearsal-0.0.382-2026-12-22.md`（目标 0.0.382）。
- **0.0.382 起 CH `logs` 表需要重建**（排序列加入 `event_key` hash）：启动时若未设
  `LOG_SQL_CLICKHOUSE_MIGRATE=true` 会 FATAL 退出；迁移要求停掉所有写入实例、排空 spool/outbox，
  预演 5.03M 行 43 s、生产 37.3M 行估 6–10 分钟，旧表保留为 `logs_order_backup`（约 +55–100 GiB）。
  不能沿用无感滚动，需要短暂维护窗口（详见该预演报告 §5）。
- **零调用分组清理（2026-12-23 18:46–18:50）**：按 12 月 CH `new_api_logs.logs` 按 `group` 统计（本月有调用：codex 3,039,519 / azure 2,175,588 / cn 1,871,421 / openai 1,388,704 / default 1,031,682 / auto 706,287（全 type=5 错误）/ volcengine 512,627 / ccmax-无注入 106,113 / ccmax 90,024 / vertex2 67,604 / gemini 26,135 / enterprise 23,852 / zhipu 23,426 / vertex 16,388 / kimi 14,020 / grok 5,088 / 空 4,677 / google 4,192 / banana 863 / multimodal 610 / pool 285 / tencent 184 / kiro 138 / ccmax-无注入蒸馏 73 / anthropic 3 / rw 2），经 jump PAT `PUT /api/option/` 删除 8 个零调用分组：公共请求组 `aws`、`alibailian`、`deepseek-v3.*`、`gemini-cli`、`fireworks`、`runware`，僵尸项 `tasks`（无渠道/能力/令牌/代码引用），遗留用户组 `tier-cn-0.35`（唯一用户 148 kaqijiang 最后一次调用 2026-10-31）。结果 `GroupRatio` 40→32、`UserUsableGroups` 30→24、`AutoGroups` 12→11（去 alibailian）、`GroupGroupRatio` 7→6（去 tier-cn-0.35）、`TopupGroupRatio` 保持 `{}`。附带清理：删 `abilities` 76 行（alibailian 29 / aws 32 / fireworks 4 / gemini-cli 11，均 enabled=0；总数 2873→2797），11 条停用渠道 group 去已删组名：4/7/8 `cn,alibailian`→`cn`、22 `anthropic,enterprise,aws`→`anthropic,enterprise`、152/198 `enterprise,anthropic,aws`→`enterprise,anthropic`、171 `aws`→空、49/123 `gemini-cli,google`→`google`、166/199 `fireworks,cn`→`cn`；操作前断言 0 启用渠道/0 启用能力引用被删组。保留：`tier-cn-0.4`（用户 9/19/49/6 等本月有调用）、`tier-cn-0.27`（用户 34 withgpt 本月 842,626 次）、`tier-google-1.5`（用户 15 kevinhong 257）、`tier-cc-1.2`（用户 304 jeffzhu1122 22）、`user-chenwi`（用户 2 本月 649）、`user-a37836323`（用户 7 本月 1,055,766 次，GroupGroupRatio volcengine 0.49）、`pool`（285）、`coding`（当日新开 Token Plan，0 调用）。残留：3 个 token 的 `auto_groups` 快照含被删名（5245 `["gemini","google","gemini-cli"]`、5424 `["codex","openai","ccmax","gemini-cli"]`、5689 停用 `["deepseek-v3.*","cn"]`，运行时由 FilterUserTokenAutoGroups 自动过滤，未改）；被删组下 305 个令牌（alibailian 115 / deepseek-v3.* 90 / aws 70 / gemini-cli 18 / fireworks 10 / runware 2）未动，使用时返回 group deprecated。备份表 `options_bak_20261223_groupclean`（137）/`channels_bak_20261223_groupclean`（266）/`abilities_bak_20261223_groupclean`（2873）与 `/www/backup/jieapi-group-clean-20261223/{group_options_before.tsv,group_snapshot_before.json}`（本地 `/tmp/jieapi_com_group_before.json`）。验证（跨 60s SYNC）：`/api/pricing` group_ratio/usable_group 均 24、auto_groups 11、`/api/group/` 32、公开 coding plans 5 档/21 模型、status 0.0.385；两槽 3002/3003 均 200；18:45–18:50 5xx 22 条（基线 18:15–18:45 每 5 分钟 19–107 条）且 0×403；应用日志无 option 错误/panic。回滚：5 个 option 按 tsv 原值经 PAT PUT 回，`channels`/`abilities` 从 bak 表恢复。

## core-1 的 Langfuse（可观测性）

- 单机栈：`langfuse-web` / `langfuse-worker` / `langfuse-clickhouse`（8123）/ `langfuse-postgres` /
  `langfuse-redis`，web 在 `127.0.0.1:3100`；数据目录 `/www/docker/langfuse/`，env 在
  `/www/docker/apiduo-langfuse*.env`。
- 事件在 ClickHouse `langfuse.events_full`（原始负载）与 `events_core`（索引），**均按
  `toYYYYMM(start_time)` 分区**；`traces`/`observations` 在 v4 基本为空。S3 事件桶
  `langfuse-event` 从 **2026-12-01** 起才有对象（此前只进 CH）；媒体走 `oss.s3ai.cn` 的
  `langfuse-media` 桶（本地 MinIO 另留有同名历史目录 238 MB）。
- **按月清理**：`ALTER TABLE langfuse.events_full DROP PARTITION '202611'`。单分区 >50 GB 会被
  `max_table_size_to_drop` 拦下，需临时 `touch /var/lib/clickhouse/flags/force_drop_table`
  并在删完后立即移除（语句级 `SETTINGS max_table_size_to_drop=0` 在 26.8 上不生效）。
  S3 侧按前缀删：`otel/apiduo-platform/YYYY/MM/`。
- **容量**：2026-12 单月 `events_full` 已约 700 GiB（1,089 万行）、`events_core` 8.3 GiB，
  增长约 50 GB/天，项目 `retention_days` 为空（未启用自动保留）。不设保留策略约两周就会吃满磁盘。
- **2026-12-17 内存上调 + 合并限流（修「该请求未记录追踪」批量丢 trace）**：`langfuse-clickhouse` 容器
  `mem_limit` 8g → **12g**（`memswap_limit` 24g，`docker update --memory 12g --memory-swap 24g`
  在线生效 + compose 同步改，防 recreate 回退）；`config.d/01-memory.xml`：`max_server_memory_usage`
  6 → 10 GiB（被 0.8 比例夹到 ~9.6 GiB），**`merges_mutations_memory_usage_soft_limit`=2 GiB、
  `background_pool_size`=2、`background_merges_mutations_concurrency_ratio`=1**（合并并发 32→2，
  并把三个 `number_of_free_entries_in_pool_to_*` 降到 1，否则 sanityCheck 拒绝启动），
  `ALTER TABLE langfuse.events_full MODIFY SETTING max_bytes_to_merge_at_max_space_in_pool = 1GiB`
  （表级持久生效）。备份在 `/www/docker/langfuse/backup-20261217-langfuse-mem/`。
  根因：worker 写 `events_full` 报 `(total) memory limit exceeded ... maximum: 6.00 GiB`
  并 `non-retryable` 整批丢弃（日志从 12-16 18:31Z 起每小时 65–394 次），日志页有 trace_id 但
  Langfuse 无此 trace，前端即显示「该请求未记录追踪（not_found）」。后台合并（未限时 18 并发吃
  8.8 GiB）是内存大头；限流后峰值 ~4.9 GiB、稳态 2–3 GiB、OOM 归零（8g 容器也够用，12g 仅作上限）。
  注意：`config.d/01-memory.xml` 改后必须 `docker restart langfuse-clickhouse`（重启 ~2–10s），
  期间 worker 可能有零星 batch 丢弃。

## jieapi.cn（core-4）

- `110.42.51.129`，容器 `jieapi-cn-apiduo`，目录 `/www/docker/apiduo-cn/`。
- **公网入口：2026-12-25 12:16 起走 ai-prod 前置（香港 `154.40.45.22`）**；node-9（东京 `64.81.112.2`）退为回滚备份（原配置与证书保留；2026-12-25 实测 node-9→core-4 TLS 握手 ~1.0 s、jump→node-9 总耗时 0.27–0.58 s，经 ai-prod 0.14 s）。
  - DNS：阿里云 `jieapi.cn @ A 154.40.45.22`（TTL 600，record id `2058091483181606912`，原值 `64.81.112.2`；`*` → 110.42.51.144、`www` → 103.207.68.201、`api.jieapi.cn` → 110.42.51.144 未动）。改 DNS 用 ai-prod 的 `python3 /root/aliyun_dns.py jieapi.cn list|set-a <ip>`。
  - ai-prod vhost：`/www/server/panel/vhost/nginx/jieapi.cn.conf`（80 ACME + 301，带 node-9 迁来的 ARTEX/probe-18 deny 名单）与 `jieapi.cn-ssl.conf`（443 TLS 终结；`upstream jieapi_cn_core_4` → `110.42.51.144:443` keepalive 32；`proxy_ssl_name chatfire.cn`、`Host: jieapi.cn`、X-Real-IP/XFF；`access_by_lua_file /www/server/nginx/lib/lua/artex_guard.lua`；日志 `/www/wwwlogs/jieapi.cn.log` 格式 `jieapi_cn_perf` 带 `rt=`）。ticket key `/www/server/panel/vhost/nginx/jieapi.cn-ticket.key`。
  - 证书（ai-prod）：acme.sh dns_ali 签 `jieapi.cn_ecc`（ECC，Let's Encrypt YE1，至 2027-03-25，下次续期 2027-02-23）→ `/www/server/panel/vhost/cert/jieapi.cn/{fullchain,privkey}.pem`，reloadcmd nginx -s reload。
  - **core-4 真实 IP 还原**：`extension/jieapi.cn/00-realip.conf` 增 `set_real_ip_from 154.40.45.22;`（备份 `.bak-add-aiprod-20261225`），core-4 已 reload；经 ai-prod 的请求在 `jieapi.cn.log` 还原为真实客户端 IP（实测 jump 47.238.246.16）。tokenduo.cn 的 core-4 vhost 原本就没有 realip 配置，行为与 node-9 时期一致（记代理 IP）。
  - **ARTEX guard**：原 node-9 在 http 级 `access_by_lua_file artex_guard.lua`（全局，覆盖 jieapi.cn 与 tokenduo.cn）；ai-prod 复制 `/www/server/nginx/lib/lua/artex_guard.lua`（md5 8a2eeb57…，与 node-9 同一份），在 ai-prod 的 `jieapi.cn-ssl.conf` 与 `tokenduo.cn-ssl.conf` 的 server 块内各加一行 `access_by_lua_file`；拦截写 `/www/wwwlogs/artex-block.log`（ai-prod，www:www）。实测 marker POST → 403 `content_blocked`，正常 POST → 401。
  - 验证：公网 DNS 223.5.5.5/119.29.29.29/8.8.8.8/alidns DoH 均 `154.40.45.22`；TLS1.3/HTTP2 证书 CN=jieapi.cn；jump→ai-prod `/api/status` 0.139–0.142 s（改前 0.27–0.58 s），ai-prod 本机 0.13 s；`/` 200、静态 JS 200、80→301、突发 20/20；`surface=full`、`version=0.0.408`；core-4 `jieapi.cn.error.log` 12:16 后无新增错误；ai-prod preflight 44 OK。报告 `docs/apiduo/jieapi-cn-ai-prod-proxy-2026-12-25.md`。
  - 回滚到 node-9：`python3 /root/aliyun_dns.py jieapi.cn set-a 64.81.112.2`（node-9 vhost/证书原样保留）；可选删 ai-prod `jieapi.cn.conf`、`jieapi.cn-ssl.conf`、`jieapi.cn-ticket.key` 并 reload；core-4 `00-realip.conf` 的 `154.40.45.22` 行可留可删。
- **坑 1：`/root/refresh.sh`（root crontab `*/30 * * * *`）会 `docker image prune -a -f`、`truncate` 全部 docker 容器日志并重建 autoheal**。
  新镜像加载后若在下一个 `:00/:30` 前还没被容器引用就会被删（2026-12-23 升 0.0.384 时 02:00 被删导致 `docker compose up` 转去
  GHCR 拉取挂起 4 分钟）；升级要么避开整点/半点完成引用，要么临时停掉该 cron。`docker logs` 也只留最近 ≤30 分钟。
- **坑 2：停备槽位前必须确认旧 nginx worker 已清零**（reload 后 `pgrep -f 'nginx: worker process'` 是否全是新批次）。
  `47.92.249.40`（ReactorNetty）的长连接会让旧 worker 存活数分钟仍转发旧上游；此时强停备槽会在 SIGKILL 瞬间产生一批 502
  （0.0.384 升级时 02:09:18 一秒 111 条）。要么等旧 worker 退出，要么先 kill 旧 worker 让客户端重连新 worker。
- 镜像加速源：`ghcr.nju.edu.cn/apiduo/apiduo:<tag>` 2026-12-23 实测可用且秒拉（digest 与官方一致，需比对 ID 后 `docker tag`）。
- **2026-12-23 08:42 已停用 `refresh.sh` 定时任务**：root crontab 中 `*/30` 那一行已注释（备份 `/root/crontab.bak-20261223-084242`），
  且 `/root/refresh.sh` 去掉了可执行位（644，cron 包装脚本 `[ -x ]` 会跳过）。恢复：恢复 crontab 备份并 `chmod 755 /root/refresh.sh`。
  影响：docker 容器日志不再每 30 分钟被 truncate（json 日志开始增长，`/var/lib/docker/containers/*/*-json.log`，注意磁盘），autoheal 不再被重建。
- 数据：MySQL `jieapi-master-cn`、Redis db8、ClickHouse `new_api_logs`（同机 `clickhouse` 容器）。
- nginx 单上游 `127.0.0.1:3000`。**compose 里其实有备槽位** `apiduo-standby`
  （`profiles: ["local-standby"]`，`127.0.0.1:3002`，`NODE_TYPE=slave`，容器
  `jieapi-cn-apiduo-standby`），平时停着；升级时启它接流即可避免重建窗口的批量 502。
  2026-11-24 升 0.0.226 时还不知道，用了 stop-then-up（6 s / 22 条）。
- **升级套路（2026-12-11 升 0.0.297 实测）**：备份 → 起旧版 standby → nginx 三处
  `3000→3002`（`jieapi.cn.conf`、`chatfire.cn.conf`、`test.jieapi.cn.conf`）→ 等旧 worker 退出 →
  `docker stop -t 120 jieapi-cn-apiduo` → `up -d --no-deps apiduo`（跑迁移）→ 回切 3000 →
  等旧 worker 退出 → 优雅停 standby 再升它 → 停回。窗口 182 请求 / **1 条 502**
  （旧 worker 在停机瞬间发出的请求）。`chatfire.cn` 与 `jieapi.cn` 共用该实例，必须一起切。
- **拉镜像**：该机直连 GHCR 只有 ~200KB/s，走 `ghcr.nju.edu.cn` 拉到本地再 `docker tag` 成官方名，
  **必须比对 digest** 才算同一镜像（0.0.297 实测 digest 与官方一致）。
- **升级容器**：2026-11-24 之前是 `docker run` 创建（无 compose 标签），`docker-compose up -d` 会报
  name conflict，需先 `stop -t 5` + `rm`；现已归 compose 管理。
- **自助注册（2026-12-23 11:47 开启）**：`RegisterEnabled=true`、`PasswordRegisterEnabled=true`（经 jump PAT `PUT /api/option/`，热加载生效）；`TurnstileCheckEnabled=false`（当前回归后是关的，注册无验证码）、`EmailVerificationEnabled=false`。
  注意是实例级开关：jieapi.cn（full）与 tokenduo.cn（coding，经 node-9）同一实例，两边都会出现「Sign up」入口。
  还需注意 jieapi.cn 无在线支付通道（`EpayId`/`PayAddress` 为空、`PayMethods=[]`）且 `QuotaForNewUser=0`，新注册用户无法自行付费购买 Token Plan。
- **当前版本 `0.0.411`**（2026-12-25 13:51–13:55，`/tmp/core4_upgrade_0399.sh 0.0.411`：`ghcr.nju.edu.cn` 拉取后 image ID 一致再 tag；备份 `/www/backup/jieapi-cn-upgrade/0.0.411-20261225-135119`（mysql 768M）；旧版备槽 3002（0.0.410）接流 → 主槽优雅停 61 s → 主槽 0.0.411 就绪 13:53:54 → 回切 3000（公网 0.0.411 13:53:59）→ 备槽升 0.0.411 后停回 `Exited (0)`，autoheal 恢复；无 schema；镜像 `sha256:55e8ca57…`；报告 `docs/apiduo/oxlint-governance-0.0.410-0.0.411-rollout-2026-12-25.md`）。0.0.410（2026-12-25 13:36–13:38，备份 `0.0.410-20261225-133419`，主槽停 61 s，镜像 `sha256:875b0a7a…`，含 oxlint WP1–WP4 + 并行 pricing）；0.0.409（2026-12-25 12:24–12:26，`/tmp/core4_upgrade_0399.sh 0.0.409`：`ghcr.nju.edu.cn` 拉取后 image ID 一致再 tag；备份 `/www/backup/jieapi-cn-upgrade/0.0.409-20261225-122209`（mysql 768M）；旧版备槽 3002（0.0.408）接流 → 主槽优雅停 60 s → 主槽 0.0.409 就绪 12:24:48 → 回切 3000（公网 0.0.409 12:24:52）→ 备槽升 0.0.409 后停回 `Exited (0)`，autoheal 恢复；无 schema；镜像 `sha256:d6f97996…`；报告 `docs/apiduo/model-lifecycle-0.0.408-0.0.409-rollout-2026-12-25.md`）。0.0.408（2026-12-25 12:02–12:04，备份 `0.0.408-20261225-120008`，主槽停 61 s）；0.0.407（2026-12-25 11:15–11:19，`/tmp/core4_upgrade_0407.sh 0.0.407`：`ghcr.nju.edu.cn` 拉取后比对 digest `sha256:1450e047…` 与官方一致再 tag；备份 `/www/backup/jieapi-cn-upgrade/0.0.407-20261225-111540`（mysql 768M）；旧版备槽 3002（0.0.406）接流 → 主槽优雅停 61 s → 主槽 0.0.407 就绪 → 回切 3000（公网 0.0.407）→ 备槽升 0.0.407 后停回 `Exited (0)`，autoheal 恢复；无 schema 变更；0.0.407 是详情页二轮性能优化 `51ad19260`（纯前端：表格出口裁剪、ErrorState 按需加载、语言包 preload、趋势图随性能组件加载；线上实测资源 42→38、传输 894→785KB gz）；窗口内 jieapi.cn 242 请求，仅 3×5xx（/v1/chat/completions：1×504 切流前应用超时 + 2×502 单客户端切 reload/停备槽瞬间））。0.0.406（2026-12-25 11:06–11:10，`/tmp/core4_upgrade_0399.sh 0.0.406`：`ghcr.nju.edu.cn` 拉取后比对 image ID 一致再 tag 官方名；备份 `/www/backup/jieapi-cn-upgrade/0.0.406-20261225-110612`（mysql 768M）；旧版备槽 3002（0.0.405）接流 → 主槽优雅停 61 s → 主槽 0.0.406 就绪 → 回切 3000（公网 0.0.406）→ 备槽升 0.0.406 后停回 `Exited (0)`，autoheal 恢复；无 schema 变更；报告 `docs/apiduo/model-lifecycle-0.0.406-rollout-2026-12-25.md`）。0.0.405（2026-12-25 10:41–10:45，`/tmp/core4_upgrade_0405.sh 0.0.405`：`ghcr.nju.edu.cn` 拉取后比对 digest 一致再 tag 官方名；备份 `/www/backup/jieapi-cn-upgrade/0.0.405-20261225-104136`（mysql 768M）；旧版备槽 0.0.404 接流 3002 → 主槽优雅停 60 s → 主槽 0.0.405 就绪 → 回切 3000（公网 0.0.405）→ 备槽升 0.0.405 后停回 `Exited (0)`，autoheal 恢复；无 schema 变更；0.0.405 是详情页性能优化 `845dbce08`（纯前端：去掉 VChart/KaTeX/CodeMirror 首屏加载 + index.html 内联首屏预取）。0.0.403/0.0.404 为同日 10:15/10:35 另一次发布（卡片排版 + 红色 New/FREE 标识等），由并行会话部署，无单独报告）。0.0.402：2026-12-25 10:16，standby 接流无维护窗口；主槽 0.0.402 运行、备槽 0.0.402 `Exited (0)`；优雅停 60 s，报告 `docs/apiduo/coding-plan-model-order-0.0.402-rollout-2026-12-25.md`。0.0.401：`docs/apiduo/model-lifecycle-0.0.401-rollout-2026-12-25.md`。0.0.400：2026-12-25 01:30（无 schema，优雅停 61 s，报告 `docs/apiduo/model-lifecycle-0.0.400-rollout-2026-12-25.md`）。0.0.399：2026-12-25 00:46（无 schema，优雅停 61 s，报告 `docs/apiduo/model-lifecycle-0.0.399-rollout-2026-12-25.md`）。0.0.398：2026-12-24 23:13（无 schema，优雅停 60 s，报告 `docs/apiduo/model-lifecycle-0.0.398-rollout-2026-12-24.md`）。0.0.397：2026-12-24 21:44（含 schema 迁移，优雅停 52 s，报告 `docs/apiduo/model-lifecycle-0.0.397-rollout-2026-12-24.md`）。
- **0.0.396**（2026-12-24 17:12，standby 接流无维护窗口；主槽 0.0.396 运行、备槽 0.0.396 `Exited (0)`；升级前需停 `autoheal` 再起回。**app.env 已设 `SHUTDOWN_TIMEOUT_SECONDS=60`**（0.0.395/0.0.396 主槽优雅停均 **60 s**；每次强制停都会留 `/data/log_spool/log-gap-*.pending`，目前 **6 条**未核对、`logReplayBlocked=true` 阻止日志清理/重放），
  报告 `docs/apiduo/jieapi-cn-upgrade-0.0.396-2026-12-24.md`；0.0.395：`docs/apiduo/jieapi-cn-apiduo-upgrade-0.0.395-2026-12-24.md`；0.0.394：`docs/apiduo/jieapi-cn-upgrade-0.0.394-2026-12-24.md`；0.0.393：`docs/apiduo/jieapi-cn-upgrade-0.0.393-2026-12-24.md`。
- **0.0.383 上线**（2026-12-23 00:00）：CH logs 事件键迁移（在线 prepare 134 s + 窗口 finalize 54 s），
  服务不可用 2 分 49 秒（23:57:04–23:59:53），报告 `docs/apiduo/jieapi-cn-upgrade-0.0.383-2026-12-23.md`。
  nginx 维护开关已装在 `extension/{jieapi.cn,chatfire.cn,test.jieapi.cn}/99-maintenance.conf`
  （检测 `/www/wwwroot/.jieapi-maintenance.on` → 503，逐请求）；停服务前先清掉 `shutting down` 的旧
  nginx worker（12-20 起卡着两个、挂 47.92.249.40 客户端 2000+ 连接，旧配置会绕过维护页）。
- 备份与回滚：`/www/backup/jieapi-cn-upgrade/`，报告
  `docs/apiduo/jieapi-cn-upgrade-0.0.383-2026-12-23.md`（当前版本 0.0.383）、
  `docs/apiduo/jieapi-upgrade-0.0.313-2026-12-17.md`、
  `docs/apiduo/jieapi-upgrade-0.0.312-2026-12-15.md`、
  `docs/apiduo/jieapi-upgrade-0.0.302-2026-12-14.md`、
  `docs/apiduo/jieapi-upgrade-0.0.300-2026-12-11.md`、
  `docs/apiduo/jieapi-cn-upgrade-0.0.297-2026-12-11.md`、
  `docs/apiduo/jieapi-cn-upgrade-0.0.226-2026-11-24.md`，部署档 `deploy/jieapi-cn/`。

- **Token Plan（Coding Plan）已开启**（2026-12-23 11:16–11:19，对齐 jieapi.com）：
  - 备份：`subscription_plans_bak_20261223_tokenplan`（1 行）、`options_bak_20261223_tokenplan`（116）、`channels_bak_20261223_tokenplan`（162）、`abilities_bak_20261223_tokenplan`（1987）。
  - 合规确认：`payment_setting.compliance_confirmed=true`、`compliance_terms_version=v1`、`at=1797995769`、`by=1`、`ip=47.238.246.16`（PAT 不能走 `POST /api/option/payment_compliance`，按 12-18 先例 SQL 写 options，`SYNC_FREQUENCY=60` 热加载生效）。
  - 设置：`display_name=Token Plan`、`display_currency={"mode":"CNY","rate":1}`、`common_model_prefixes=["qwen3*","qwen4*","glm-5*","deepseek-v4*","kimi-k3*","minimax-m*"]`；`enabled=true`。
  - 套餐（`subscription_plans`）：id 2 Lite（9.9/10M/5h 1M/并发2）、id 3 Starter 首月特价（59/110M/5h 11M/并发4/reset 1，草稿 enabled=0/coding_enabled=0）、id 4 Pro（160/200M/并发8）、id 5 Max（500/1B/并发16）、id 6 Ultra（2000/7.5B/并发64）、id 7 Team（5000/10B/5h+wk 各 2.5B/并发32/10 席位/3 令牌）；上架 5 档 sort 40/20/10/8/5；`allow_wallet_overflow=0`（Starter 残留 1）。与 jieapi.com 逐字段一致（除 id/version）。
  - 渠道：`coding` 分组加在 379 wb2api（`cn,kimi,zhipu,lite,coding`）、380 wb2api（`kimi,cn,zhipu,coding`）、402 xhx（`cn,coding`）、406 tokenrhythm-pool（`cn,kimi,volcengine,lite,zhipu,coding`）；abilities `coding` 57 行 / 38 模型（379=21、380=4、402=8、406=24）。密钥哈希/模型/优先级/setting 与备份一致。
  - `GroupRatio` 增 `"coding":1`（21→22 键）；`/api/pricing` 匿名 `group_ratio/usable_group` 均不含 coding（普通令牌不可选）。
  - 邀请返利：`enabled=true, shadow=false, rate_bp_by_plan={3:1000,4:1000,5:500,7:200}, cap_fen_by_plan={5:2500,7:2000}, coupon_face_fen_by_plan={3:300,4:800}`（按 jieapi.cn 新 plan id 重映射；改前默认映射是旧 id 11/7/8/9）。
  - 验证：readiness `ready=true`；公开计划 5 档 + 26 模型（model_details 26）；`/api/status` `coding_plan_enabled=true`、`coding_plan_display_currency={"mode":"CNY","rate":1}`；浏览器 `/coding-plan` 截图价卡正常。**未做真实付费下单/转发调用**。
  - **支付通道（2026-12-23 11:51 从 jieapi.com 同步）**：易支付 6 键经 DB HEX UPSERT（全程不回显密钥）：`EpayId=1931`、`EpayKey`（32 位，MD5 与 core-1 一致 `cf634f80…`）、`PayAddress=https://api.dulupay.com`、`PayMethods=[支付宝 alipay, 微信 wxpay]`、`payment_setting.amount_discount={"1000":0.99,"10000":0.98,"100000":0.96}`、`payment_setting.amount_options=[]`；`MinTopUp=1`、`Price=1` 原已一致；`ServerAddress=https://jieapi.cn`（回调基址，保持本站）。`TopupGroupRatio` 本站原 `{"svip":1,"vip":1}` 未动（与 com 空对象等效）。备份 `options_bak_20261223_payment` 与 `/www/backup/jieapi-cn-upgrade/payment-20261223/options_before.tsv`。热加载后 `/api/user/topup/info`（PAT）：`enable_online_topup=true`、`pay_methods=[alipay,wxpay]`、`discount={1000:0.99,10000:0.98,100000:0.96}`、`amount_options=[]`；10 个支付相关键 MD5 与 core-1 完全一致。**未实际下外部订单**。
  - 2026-12-23 11:59 按用户要求去掉充值折扣：`payment_setting.amount_discount` 改为 `{}`（经 PAT `PUT /api/option/`，热加载立即生效；`/api/user/topup/info` discount={}、amount_options=[]、在线支付仍 alipay/wxpay）。jieapi.com 仍保留 0.99/0.98/0.96 折扣，未动。
  - **零调用分组清理（2026-12-23 18:16–18:23）**：按 12 月至今 CH `new_api_logs.logs` 按 `group` 统计（本月有调用：cn 8,561,302 / volcengine 4,544,091 / auto 2,115,393 / OpenSource 274,406 / alibailian 181,022 / lite 15,752 / zhipu 15,049 / global 13,447 / kimi 2,944 / pool 575 / default 18），经 PAT `PUT /api/option/` 删除 9 个零调用分组配置：`multimodal`、`tencent`、`kimi-vip`、`vip`、`svip`、`tier-cn-0.35`、`tier-cn-0.43`、`tier-cn-0.45`、`user-molica2026`；结果 `GroupRatio` 22→13、`UserUsableGroups` 13→10、`AutoGroups` 7→6（去 tencent）、`GroupGroupRatio` 7→3、`TopupGroupRatio` → `{}`；并删 `abilities` 中 `kimi-vip` 29 行（全部 enabled=0）+ 4 条停用渠道（83/149/154/155，status 2/3）的 `group` 去 `kimi-vip`（83/154/155 变空，149 剩 `kimi`）。保留：`coding`（当日新开 Token Plan，0 调用因尚未有流量）、`tier-cn-0.4`（5 个用户组成员中 236/108/102 本月仍有 452,226 条调用，走 cn 0.4 折扣）、`pool`（本月 575）、`global`（本月 1–12 日 13,447 次，当前渠道全停用）。备份表 `options_bak_20261223_groupclean`（134 行）/`channels_bak_20261223_groupclean`（163）/`abilities_bak_20261223_groupclean`（2052）与 `/www/backup/jieapi-cn-group-clean-20261223/`（`group_options_before.tsv`、`group_snapshot_before.json`）。生效并跨 60s SYNC 复核：`/api/pricing` group_ratio/usable_group 均 10 键、auto_groups 6 组，`/api/group/` 13 键，公开 coding plans 仍 5 档。未动 tokens 中旧 group 值（multimodal 6 / tencent 10 / kimi-vip 6 / vip 6 / svip 1 = 29 个令牌，本月均 0 调用，现请求会返回 group deprecated）与仅存在于停用渠道/能力的历史组名（KimiGlmMinimax/FlashSale/CodingPlan 及大小写旧标签）。回滚：5 个 option 按 tsv 原值经 PAT PUT 回，`channels`/`abilities` 从对应 bak 表恢复。
  - **kimi-k3.2-flash 元数据补齐（2026-12-23 22:44）**：该模型此前只在 pricing/abilities（vendor_id=10），`models` 无 exact 行（`/api/models` 无 description/context/modalities、`listed_at=0`）。按 Moonshot 官方文档写入：`vendor_id=10`（Moonshot）、`description=kimi-k3.2-flash 多模态对话模型，支持文本、图片与视频输入、流式输出与工具调用，适合高吞吐日常任务。`、`tags=国产,推理`、`context_length=1000000`、`max_output_tokens=1048576`、`input_modalities=text,image,video`、`output_modalities=text`、`capabilities=streaming,function_calling,system_prompt,json_mode,reasoning,vision`、`kind=model`、`status=1`（release_date/license 沿用全表 NULL 约定）。备份表 `models_bak_20261223_kimi32`（78 行，无该模型）；单事务插入 `models.id=128`（`created_time=1798037051`，alive 78→79）。验证：`https://jieapi.cn/api/models` 该模型已带完整元数据与 `listed_at=1798037051`；`/api/pricing` 条目不变（81 行，vendor_id=10、ratio 37.5、enable_groups 5 组）；仍缺元数据的只剩 `kimi-k3.1-pro-highspeed`、`minimax-m2.5`（本次未动）。回滚：`DELETE FROM models WHERE id=128`（或从备份表恢复）。

## tokenduo.cn（Token Plan 独立站，同 core-4 jieapi.cn 实例）

- **形态**：同 jieapi.cn 实例按 Host 切 `coding` 门面（`APIDUO_SURFACE` 默认 full 不变）。2026-12-23 11:00–11:04 配置。
- **应用 env**（`/www/docker/apiduo-cn/app.env`，备份 `/www/backup/tokenduo-cn-site-20261223-105954`）追加：
  `APIDUO_CODING_HOSTS=tokenduo.cn`、`APIDUO_CODING_PUBLIC_ORIGIN=https://tokenduo.cn`。
  生效方式：起备槽（新 env）→ 三 vhost 切 3002 → 停主槽 `stop -t 330`（实测 0s）→ `up -d --no-deps --pull never apiduo`（2s 就绪）→ 切回 3000 → 等旧 worker 45s 退出 → 停回备槽；无业务中断。
  注意 `coding_public_origin` 是实例级，jieapi.cn 的 `/api/status` 现也返回 `https://tokenduo.cn`（surface 仍 full）；未设 `SESSION_COOKIE_DOMAIN`，tokenduo.cn 为 host-only Cookie，需在该域单独登录（与 jieapi.cn 不共享登录态）。
- **nginx**：`/www/server/panel/vhost/nginx/tokenduo.cn.conf`（80：ACME webroot `/www/wwwroot/acme` + 301）与 `tokenduo.cn-ssl.conf`（443 http2 → `127.0.0.1:3000`，日志 `/www/wwwlogs/tokenduo.cn.log`）；维护开关 `extension/tokenduo.cn/99-maintenance.conf` 复用 `/www/wwwroot/.jieapi-maintenance.on`。
- **证书**：`/www/server/panel/vhost/cert/tokenduo.cn/{fullchain,privkey}.pem`，acme.sh `--server letsencrypt --dns dns_ali -d tokenduo.cn --keylength ec-256`（`/root/.acme.sh/tokenduo.cn_ecc/`，自动续期 cron 已带 reload）。
- **公网入口：2026-12-25 12:09 起改走 ai-prod 前置（香港 `154.40.45.22`，即 apiduo.cn 那台）**；node-9（东京 `64.81.112.2`）因回源慢退为回滚备份（实测 node-9→core-4 偶发 7.3 s TCP 建连、jump 公网 `/api/status` 总耗时 ~0.27 s，经 ai-prod ~0.14 s；ai-prod→core-4 稳定 0.13 s）。
  - DNS：阿里云 `tokenduo.cn @ A 154.40.45.22`（TTL 600，record id `2135577870922813440`，原值 `64.81.112.2`）。改 DNS 用 ai-prod 上 `/root/tokenduo_dns.py list | set-a <ip>`（从 `/root/.acme.sh/account.conf` 的 `SAVED_Ali_Key/Secret` 签名调 Alidns API，脚本自身不含密钥，600）。
  - ai-prod vhost：`/www/server/panel/vhost/nginx/tokenduo.cn.conf`（80：ACME webroot `/www/wwwroot/acme` + 301）与 `tokenduo.cn-ssl.conf`（443 TLS 终结；`upstream tokenduo_core_4` → `110.42.51.144:443` keepalive 32；`proxy_ssl_name chatfire.cn` 绕开备案 SNI 过滤、`proxy_ssl_verify off`、`Host: tokenduo.cn`；出口 IP 即 `154.40.45.22`，无需 `proxy_bind`；access log `/www/wwwlogs/tokenduo.cn.log` 格式 `tokenduo_cn_perf` 带 `rt=`）。ticket key `/www/server/panel/vhost/nginx/tokenduo.cn-ticket.key`（80 B，600）。
  - 证书（ai-prod）：acme.sh **dns_ali（DNS-01）** 单独签发 `tokenduo.cn_ecc`（2026-12-25 12:09，Let's Encrypt YE1，至 2027-03-25），`--install-cert` 到 `/www/server/panel/vhost/cert/tokenduo.cn/{fullchain,privkey}.pem`，reloadcmd `/www/server/nginx/sbin/nginx -s reload`，下次续期 2027-02-23（acme.sh `--cron` 已在 root crontab 每 6 h）。core-4 上原证书（至 2027-03-23）保留备用；ai-prod 80 端口 HTTP-01 webroot 路径实测 200 可作备用签发方式。
  - 回源链路与验证：浏览器 → ai-prod(SNI tokenduo.cn，TLS1.3/HTTP2，证书 CN=tokenduo.cn) → core-4(SNI chatfire.cn, Host tokenduo.cn) → 应用 `APIDUO_CODING_HOSTS=tokenduo.cn` 命中 coding 门面。公网实测 `/api/status` 200 `surface=coding, coding_public_origin=https://tokenduo.cn, version=0.0.408, coding_plan_enabled=true`；首页/`/coding-plan`/静态 JS 200、80→301、带 Origin 的登录探针正常、突发 30/30；core-4 访问日志与 GIN 日志的客户端 IP 记 `154.40.45.22`（与旧链路记 `64.81.112.228` 行为一致：真实客户端 IP 留在 XFF、应用未采信）；ai-prod `preflight.sh` 44 OK。ai-prod 的 `tokenduo.cn-ssl.conf` 已补 `access_by_lua_file /www/server/nginx/lib/lua/artex_guard.lua`（12:16 与 jieapi.cn 一起补，原 node-9 http 级 guard 对 tokenduo 同样生效），marker POST 实测 403 `content_blocked`。
  - 回滚到 node-9：`python3 /root/tokenduo_dns.py set-a 64.81.112.2` 等 TTL 600 生效即可（node-9 的 vhost/证书仍在）；再删 ai-prod `tokenduo.cn.conf`、`tokenduo.cn-ssl.conf`、`tokenduo.cn-ticket.key` 并 `nginx -s reload`。
- **旧入口（2026-12-23 11:26 – 2026-12-25 12:09，保留作回滚）node-9 前置**：core-4 属国内 IP 且 tokenduo.cn 无备案，运营商对 `Host: tokenduo.cn` / `SNI=tokenduo.cn` 做备案过滤（80 返回 `Server: Apache 301 http://183.136.132.24`、443 ClientHello 后 RST）。
  - node-9（`64.81.112.2`，`~/.ssh/config` Host node-9）：`/www/server/panel/vhost/nginx/tokenduo.cn.conf`（`upstream tokenduo_core_4` → `110.42.51.144:443` keepalive 32；80 ACME webroot `/www/wwwroot/acme` + 301；443 TLS 终结后 `proxy_pass https://tokenduo_core_4`，`proxy_bind 64.81.112.228`，`proxy_ssl_name chatfire.cn` 绕开 SNI 过滤，`Host: tokenduo.cn` / `X-Forwarded-Host: tokenduo.cn`，日志 `/www/wwwlogs/tokenduo.cn.log`）。仿 `jieapi.cn.conf`。
  - 证书：node-9 用 acme.sh `--server letsencrypt --dns dns_ali -d tokenduo.cn --keylength ec-256` 签发（`/root/.acme.sh/tokenduo.cn_ecc`，24:00 cron `--cron` 自动续期，install-cert reloadcmd nginx -t && reload），安装到 node-9 `/www/server/panel/vhost/cert/tokenduo.cn/{fullchain,privkey}.pem`（600）。core-4 上 11:04 申请的证书与 vhost 保留作备用（直连备案未放通，仅本机/回源可用）。
- **Token Plan 当前配置（2026-12-24 15:19 管理接口，0.0.393 额度价值基线 ¥20=1x）**：在售 5 档——Lite id2 9.9/¥50（25,000,000 raw，5h/周 ¥5/¥50，并发2，`first_purchase_only=true`：仅限账号首次购买本计划（Lite 档）——该计划历史无订阅/成功订单才可买，买过其它档位不影响，终身 1 次）、Pro id4 49/¥200（100M）、Max id5 199/¥1,000（500M）、Ultra id6 999/¥5,000（2.5B，副标题已改 ¥5,000）、Team id7 1,999/¥10,000（5B，5h/周各 1.25B=25%，10 席）；Pro/Max/Ultra 窗口=总额度，并发/令牌/限购未动。临时 `Lite 首月特价` id8 已删除。改价前备份表 `subscription_plans_bak_20261224_144323_pricing`（7 行）；报告 `docs/apiduo/jieapi-cn-upgrade-0.0.393-2026-12-24.md`，落地页截图 `docs/apiduo/e2e-0.0.393/`。
- 回滚（整站下线）：DNS A 记录删掉或 `set-a 64.81.112.2`；ai-prod 删 `tokenduo.cn.conf`、`tokenduo.cn-ssl.conf`、`tokenduo.cn-ticket.key` 并 reload（或 node-9 删 vhost 并 reload）；core-4 停用域名删两份 vhost 并 reload；撤销 env 去掉两行并滚动重建；恢复备份 app.env/compose。

## newapi-bff.oneapis.cn（apps）

- `154.40.45.22`，容器 `apiduo-canary` 绑 `127.0.0.1:3002`。**非 compose**：`docker run` +
  `/www/docker/apiduo-canary/deploy.sh <tag>`，升级前必须 `stop` + `rm`。
- 数据：MySQL `newapi-for-bff`（宿主，`tasks` 单表 2GB）、CH 容器 `newapi-for-bff-clickhouse`、
  Redis db0。
- 域名：客户 API 是 `workbuddy.oneapis.cn`（`location /v1` → 3002），控制台是 `newapi-bff.oneapis.cn`，
  **切流量必须两个域名一起切**。
- 端口：**3003 被 `newapi-for-tasks` 占用**（calciumion/new-api，2026-10-20 起）。预热/预演用 3005+，
  先 `ss -lntp` 判空。就绪断言必须比对 `/api/status` 的**版本号** —— 那台别的实例同样回 200
  （版本头 `v1.0.0-rc.40`），只看 200 会被骗过去。
- 日志不在 `docker logs`：`--log-dir /app/logs` 写文件，启动告警/迁移/慢 SQL 读
  `/www/docker/apiduo-canary/logs/oneapi-*.log`。
- 备份与回滚：`/www/backup/apiduo-upgrade-20261124/`（含 `rollback-run.sh`），报告
  `docs/apiduo/newapi-bff-upgrade-0.0.226-2026-11-24.md`，部署档 `deploy/newapi-bff/`。

## apiduo.cn（ai-prod）

- 当前版本 `0.0.411`（2026-12-25 13:45，`/tmp/aiprod_upgrade_0406.sh 0.0.411`：备份 `pre-0.0.411-20261225-134434` → 单实例重创 21 s，13:45:02 done `version=0.0.411`，healthy / preflight 44 OK / 镜像 `sha256:55e8ca57…` 与 core-1/core-4 一致；无 schema；报告 `docs/apiduo/oxlint-governance-0.0.410-0.0.411-rollout-2026-12-25.md`）。0.0.410（2026-12-25 13:29，备份 `pre-0.0.410-20261225-132837`，单实例重创 18 s，镜像 `sha256:875b0a7a…`，含 oxlint WP1–WP4 + 并行 pricing）；0.0.409（2026-12-25 12:17，`/tmp/aiprod_upgrade_0406.sh 0.0.409`：备份 `pre-0.0.409-20261225-121639` → 单实例重创 20 s，12:17:06 done `version=0.0.409`，healthy / preflight 44 OK / restarts=0 / 镜像 `sha256:d6f97996…` 与 core-1/core-4 一致；无 schema；报告 `docs/apiduo/model-lifecycle-0.0.408-0.0.409-rollout-2026-12-25.md`）。0.0.408（2026-12-25 11:50，备份 `pre-0.0.408-20261225-115006`，18 s）；0.0.407（2026-12-25 11:20，`/tmp/aiprod_upgrade.sh 0.0.407`：备份 `pre-0.0.407-20261225-111932` → 单实例重创，version 0.0.407 healthy / preflight 44 OK / 镜像 digest `sha256:1450e047…` 与 core-4 一致；同 core-4 均为详情页二轮性能优化 `51ad19260`，纯前端）。0.0.406（2026-12-25 10:58，`/tmp/aiprod_upgrade_0406.sh 0.0.406`：备份 `pre-0.0.406-20261225-105831`（mysql dump + compose/env/inspect）→ `deploy-apiduo-cn.sh 0.0.406` 单实例重创 20 s，10:58:58 done `version=0.0.406`，healthy / preflight 44 OK / 镜像 `sha256:d335b70c…` 与 core-1/core-4 一致；报告 `docs/apiduo/model-lifecycle-0.0.406-rollout-2026-12-25.md`）。0.0.405（2026-12-25 10:46，`/tmp/aiprod_upgrade.sh 0.0.405`：备份 `pre-0.0.405-20261225-104621`（mysql dump + compose/env/inspect）→ `deploy-apiduo-cn.sh 0.0.405` 单实例重创；无 schema；health 通过；同 core-4 同镜像 `sha256:46c66024…`，即详情页性能优化 `845dbce08`，纯前端）。0.0.403/0.0.404 为同日 10:15/10:25 另一次发布（卡片排版 + 红色 New/FREE 标识等，由并行会话部署）。0.0.402：2026-12-25 10:12，备份 `pre-0.0.402-20261225-101234`，单实例重创 16 s，10:12:56 healthy / preflight 44 OK；报告 `docs/apiduo/coding-plan-model-order-0.0.402-rollout-2026-12-25.md`。0.0.401：`docs/apiduo/model-lifecycle-0.0.401-rollout-2026-12-25.md`。0.0.400：2026-12-25 01:26（无 schema，报告 `docs/apiduo/model-lifecycle-0.0.400-rollout-2026-12-25.md`）。0.0.399：2026-12-25 00:32（无 schema，报告 `docs/apiduo/model-lifecycle-0.0.399-rollout-2026-12-25.md`）。0.0.398：2026-12-24 22:42（无 schema，报告 `docs/apiduo/model-lifecycle-0.0.398-rollout-2026-12-24.md`）。0.0.397：2026-12-24 21:40（含 schema 迁移，报告 `docs/apiduo/model-lifecycle-0.0.397-rollout-2026-12-24.md`）。
- 0.0.396（2026-12-24 17:07，`/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.396`，单实例重创 36 s（含拉镜像），断流约 2 秒（窗口内 3×502 落在此空窗）；备份 `/www/backup/apiduo-cn/pre-0.0.396-20261224-170627/`，报告 `docs/apiduo/apiduo-cn-upgrade-0.0.396-2026-12-24.md`；healthcheck healthy、restarts=0、preflight 44 OK；`SHUTDOWN_TIMEOUT_SECONDS=60`。0.0.396 为 0.0.395 + 页脚年份常量 lint 修复；core-4 已于 17:12 升至 0.0.396（两站版本统一，镜像 ID 均 `sha256:6969a830…`）。0.0.395 记录见 `docs/apiduo/jieapi-cn-apiduo-upgrade-0.0.395-2026-12-24.md`。0.0.394：`docs/apiduo/apiduo-cn-upgrade-0.0.394-2026-12-24.md`）。品牌文案 New API → API DUO，页脚署名链接与关于页项目仓库指向 `github.com/apiduo/apiduo`；静态 `<title>` 与 `/api/status` 仍为 Apiduo）。0.0.394 记录见 `docs/apiduo/apiduo-cn-upgrade-0.0.394-2026-12-24.md`。
- 入口 `https://apiduo.cn`，容器 `apiduo-cn`（`127.0.0.1:39047 → 3000`）；编排
  `/opt/apiduo-cn/docker-compose.apiduo-cn.yml`，应用 env `/www/data/apiduo-cn/.env`（600）。
- **Redis：专用容器 `apiduo-cn-redis`（`redis:8-alpine`）**，2026-12-18 12:46 容器化。
  只挂 `apiduo-cn_default` 网络、不映射宿主端口；`--appendonly yes --maxmemory 192mb
  --maxmemory-policy noeviction`，`mem_limit 256m`，数据目录 `/www/data/apiduo-cn/redis`（uid 999）。
  密码在 compose 插值文件 `/opt/apiduo-cn/.env` 的 `APIDUO_REDIS_PASSWORD`；应用 env
  `/www/data/apiduo-cn/.env` 的 `REDIS_CONN_STRING=redis://:<pass>@apiduo-cn-redis:6379/0`。
  `deploy-apiduo-cn.sh` 在 `up -d --no-deps apiduo-cn` 前会先
  `up -d --no-deps apiduo-cn-redis` 并等 `redis-cli ping` 返回 PONG（`--no-deps` 不拉起依赖，
  Redis 不就绪时应用启动会直接 FatalLog 退出）。运行中的 Redis 不会因发版重启。
- 历史：此前 apiduo.cn 从上线起就没配过 `REDIS_CONN_STRING`（所有 `.env.bak*` 都没有），
  Coding Plan 准入闸门 fail-closed 返回 503 `coding_gate_unavailable`。12:40 曾临时接入同机宿主
  `/www/server/redis` db8（`host.docker.internal:6379/8`），12:46 改为上面的专用容器并清空宿主 db8、
  移除 compose 的 `extra_hosts`。宿主 Redis 现仍由 `apiduo-canary`/`newapi-legacy-bridge`（db0）与
  `newapi-for-tasks`（db3）使用，未受影响。
  备份：`/www/data/apiduo-cn/.env.bak-redis-ct-20261218-124627`、
  `/opt/apiduo-cn/docker-compose.apiduo-cn.yml.bak-redis-ct-20261218-124627`、
  `/opt/apiduo-cn/.env.bak-redis-ct-20261218-124627`、`/opt/apiduo-cn/deploy-apiduo-cn.sh.bak-redis-ct-20261218-124627`。
- **Token Plan 独立域名 `tokenplan.apiduo.cn`**（形态 B 同实例双域名，2026-12-18 12:58 上线）：
  DNS 阿里云 A 记录 → `154.40.45.22`（RR `tokenplan`，TTL 600）；nginx 两文件
  `/www/server/panel/vhost/nginx/tokenplan.apiduo.cn.conf`（80 ACME+301）与
  `tokenplan.apiduo.cn-ssl.conf`（443，独立 upstream `apiduo_tp_llm` / zone `apiduo_tp_api` /
  map `$apiduo_tp_conn_upgrade` / TLS cache `APIDUO_TP_TLS` + ticket key，指向同一
  `127.0.0.1:39047`）；证书 `/www/server/panel/vhost/cert/tokenplan.apiduo.cn/{fullchain,privkey}.pem`
  （acme.sh webroot `/www/wwwroot/acme`，Let's Encrypt ECC，自动续期 reload nginx）。应用 env 追加
  `APIDUO_SURFACE=full`、`APIDUO_CODING_HOSTS=tokenplan.apiduo.cn`、
  `APIDUO_CODING_PUBLIC_ORIGIN=https://tokenplan.apiduo.cn`、`SESSION_COOKIE_DOMAIN=.apiduo.cn`，
  `SESSION_COOKIE_TRUSTED_URL=https://apiduo.cn,https://tokenplan.apiduo.cn`；
  env 备份 `/www/data/apiduo-cn/.env.bak-tokenplan-host-20261218-125759`。
  共享登录态靠 `SESSION_COOKIE_DOMAIN`；代码在写/清共享 Cookie 时同时下发不带 Domain 的过期指令
  清掉历史 host-only 副本（提交 `6bdae826c`，版本 0.0.319），避免浏览器先发旧 host-only
  refresh cookie 触发复用检测。验证：tokenplan Host `/api/status` 为 `surface=coding`、
  `coding_public_origin=https://tokenplan.apiduo.cn`；落地页 Base URL 显示
  `https://tokenplan.apiduo.cn/v1`（当前 Token Plan 未开售，页面显示「暂停销售」）；
  主站登录后访问 tokenplan Host `/console` 免登录进入独立门面控制台；未知 Host 仍回落 full。
  截图 `docs/apiduo/e2e-coding-surface-screens/tokenplan-domain/`（3 张，未跟踪）。
- **`TRUSTED_PROXIES=172.30.12.1/32`**（2026-12-18 14:11 钉死）：`--proxy-peer` 实测容器视角到
  3000 的对端是 `docker-proxy` 网桥网关 `172.30.12.1`（`[::ffff:ac1e:c01]`），不是回环；不钉时
  默认信任整个私网，同网络的 obs/langfuse 容器可绕过 nginx 伪造 XFF。写进
  `/www/data/apiduo-cn/.env` 后 `--force-recreate` 生效；钉后 nginx 转发仍记真实客户端 IP
  （GIN 日志 = nginx access log 的客户端地址），容器内 healthcheck 直连 127.0.0.1 不受影响。
  备份 `.env.bak-trusted-proxies-20261218-1412`。
- **ClickHouse 已归 compose 管理**（2026-12-18 14:13）：此前是 2026-12-11 `docker run` 起的无
  label 容器（无 healthcheck、无 mem_limit）。停旧容器后 `docker compose -f
  docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn-clickhouse` 重建：带 `healthcheck`
  （`clickhouse-client --password … -q 'SELECT 1'` 10s/5s/12）、`mem_limit 6g`（与
  `max_server_memory_usage=5G` 匹配）、`restart: unless-stopped`、`json-file 100m×3`；
  数据目录/配置挂载不变，logs 表 68 行完整。`docker compose up` 不再撞 `name already in use`。
- **preflight.sh**（`/opt/apiduo-cn/preflight.sh`，备份 `.bak-20261218-1405`、`.bak-20261218-1413`）：
  §3 最新备份只认 `YYYYMMDD-HHMMSS` 目录（手工 `pre-*` 目录不再顶掉）；§7 在「近 1 小时 0 条日志」
  时区分真低峰（spool 无积压且 nginx 无计费 `/v1` 转发 → OK）与链路断（spool 积压或有转发无日志 →
  WARN）；§9.3 对显式钉死的窄地址（单 /32 或 ≥/24）报 OK，过宽才 WARN；`--proxy-peer` 输出把
  v4-mapped IPv6 归一成 IPv4，并改掉与 README 矛盾的「保持未设置即可」提示；§8 期望容器数 3→4。
  2026-12-18 14:14 重跑：`OK=17 WARN=0 FAIL=0`。
- **Token Plan 当前配置（2026-12-24 16:18 管理接口同步，0.0.394 基准 ¥20=1x）**：在售 5 档——Lite id4 9.9/¥50（25,000,000 raw，5h/周 ¥5/¥50，`first_purchase_only=true` 仅限首次购买本计划）、Pro id7 49/¥200（100M）、Max id8 199/¥1,000（500M）、Ultra id15 999/¥5,000（2.5B，副标题改 ¥5,000）、Team id9 1,999/¥10,000（5B，5h/周各 1.25B=25%，10 席）；模型列表/协议/并发/席位未动（apiduo.cn 自有 15 个模型）。Starter 首月特价 id11 仍停用。同步前配置 `docs/apiduo/tp_apiduo_before.json`，报告 `docs/apiduo/apiduo-cn-upgrade-0.0.394-2026-12-24.md`。0.0.395 落地页对 `first_purchase_only` 档展示暖金「首开特惠」标签/暖金卡片/暖金副标题与按钮，并统一四卡排版（报告 `docs/apiduo/jieapi-cn-apiduo-upgrade-0.0.395-2026-12-24.md`，截图 `docs/apiduo/e2e-0.0.395/`）。
- 说明：`MEMORY_CACHE_ENABLED=true` 在 compose `environment` 与 `.env` 里都写了（有 Redis 时代码也会强制开）。
- `backup-cn.sh` 只备份 MySQL、/data 与 CH 表结构，不备份 Redis：Redis 里是限流、用户/会话缓存、
  Coding 窗口计数，丢了可从库重建（代价是当次窗口计数归零）。

## apiduo.cn 的 ClickHouse

- 配置在宿主机挂载目录 `/www/data/apiduo-cn/clickhouse-config/config.d/zz-apiduo-cn.xml`。
- 改 `max_server_memory_usage` 用 `SYSTEM RELOAD CONFIG` 热生效，**不要重启容器**；改前 `cp -a` 备份。
- 现为 5G（容器 6G）。原理与判据见 `MEMORY.md` 第十六节。
- 容器 `apiduo-cn-clickhouse` 自 2026-12-18 14:13 起由 compose 管理（此前是手工 `docker run`，
  无 healthcheck）。单独重建：`cd /opt/apiduo-cn && docker compose -f docker-compose.apiduo-cn.yml
  up -d --no-deps apiduo-cn-clickhouse`；数据在 `/www/data/apiduo-cn/clickhouse`，重建不动数据。

## apiduo.cn 的常驻渠道：zenmux gemini 图片

- 渠道 **49** `zenmux-gemini-banana-2.1`（type 58，`default` 组，公开名 `zenmux-banana-2.1` →
  `google/gemini-nano-banana-2.1`），上游 `https://zenmux.ai/api/vertex-ai`，按次 $0.05。
- `image_protocol.upstream=gemini` + `primary_endpoint=/v1/images/generations`，五条派生路由全空 upstream。
- **`artifact_storage` 2026-11-26 起已开**（`{"enabled": true}`）。0.0.230 修掉了「转存改写器跑在
  解码之前」的 chat 502；0.0.247 四入口复验：images 回 `images/<sha32>.png` + `size` 字段，
  chat/responses 回 84 字节 markdown 链接，gemini 入口仍回 inlineData 真 b64（`alignImageCarriers`
  在 gemini 回包路径传 `wantURL=false`）。产物落 `oss.s3ai.cn/cdn/apiduo/images/`。
  要关回去就 `JSON_REMOVE(settings, '$.artifact_storage')` 再插一条 `sync_channels` 任务。
- 计费走 zenmux 付费 key（存 `channels.key`）；**在 `default` 组意味着任何 default 令牌都能调用并消耗余额**，
  要限制就换到独立分组。
- 2026-11-25 建，同日清理后按用户要求重建；配置模板见 `.workbuddy/memory/2026-11-25.md`。

## jieapi.com Token Plan
- 2026-12-23 10:00 已对齐 apiduo 并开售（0.0.385，`jieapi-master`）：全局 enabled=true、display_currency CNY rate=1、common_model_prefixes 同 apiduo、6 档套餐 id 4/5/6/7/8/9（Lite/Starter 首月特价草稿/Pro/Max/Ultra/Team，字段与 apiduo 逐项一致）、coding 组渠道 530 xhx + 520 workbuddy2api wb（abilities coding 33 模型）、GroupRatio 加 coding:1、邀请返利 enabled=true/shadow=false（rate `{5:1000,6:1000,7:500,9:200}`、cap `{7:2500,9:2000}`、coupon `{5:300,6:800}`）。公开目录 21 个模型（apiduo 前缀在 jieapi 可达集合；无 qwen3.8-flash/kimi-k3-1-pro）。回滚：备份表 `*_bak_20261223_tokenplan`；关闭 = PUT settings {"enabled":false} + （可选）plans enabled=false + invite enabled=false/shadow=true + 渠道/GroupRatio 回退。详情见 2026-12-23 日志。
