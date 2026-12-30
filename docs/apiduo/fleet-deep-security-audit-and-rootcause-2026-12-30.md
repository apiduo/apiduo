# 全机队后门植入链深度溯源与 21 台主机安全巡检报告（2026-12-30）

> 说明：本报告所有密码、Token、密钥均已脱敏。文中提到的默认弱口令仅作风险标识，不作为任何可用凭据使用建议。
> 相关前置报告：
> - `docs/apiduo/core4-clickhouse-39111-exfiltration-forensic-2026-12-30.md`（39111 初步止血记录）
> - `docs/apiduo/39111-data-breach-full-forensic-2026-12-30.md`（39111 全量数据泄露清单与后门超管处置）

---

## 一、核心结论（结论先行）

1. **攻击者不是靠 SSH 公钥或入侵操作系统 root 拿到密码的**。21 台主机（含 jump）`authorized_keys` 共 12 把公钥，全部属于团队成员（3 人）、你的 Mac/Mac mini、带 `from=` 限制的 jump 舰队密钥及已知部署密钥；当前 SSH 均为 publickey 认证，无陌生后门公钥、无 `ld.so.preload` 劫持、无挖矿/木马进程。
2. **入侵的根因是「应用漏洞 + 服务端口公网裸奔 + 模板默认密码未改」三者叠加，按时间顺序形成了 4 级跳板式攻击链**：
   - **第 1 跳（2026-10-26 ~ 10-29，若依 Java 应用 RCE 与任意文件读取）**：`ips-3` 上若依应用 `chatfire-app`（容器端口 `0.0.0.0:39200` 直接对公网开放）存在 `/common/download` **任意文件读取**与 `/monitor/job`、`/tool/gen` **远程代码执行**。nginx 上 10-27 加了 `fileName` 穿越拦截、12-07 封了 `/tool/gen`，但**攻击者绕过 nginx 直接打公网 IP `IP:39200`**，所有 nginx 层封禁形同虚设。攻击者通过若依 `sys_job` 的 `jakarta.el.ELProcessor.eval('...Runtime.exec(...)')` 在容器内以 root 执行任意 shell 命令。
   - **第 2 跳（读取 Nacos 配置 → 获取全局数据库/服务凭据）**：`chatfire-app` 的配置来自同机公网暴露的 **Nacos**（`0.0.0.0:39000-39002`）。Nacos 的 `application.properties` 配置为 **`nacos.core.auth.enabled=false`**（服务端 API 鉴权总开关关闭，仅控制台 `/console` 与 `/v3/admin` 开启了鉴权）——导致 `/v1/cs/configs`（读配置）和 `/v3/auth/user`（建用户）**无需登录即可调用**。攻击者借此读取 `chatfire-admin-dev.yml`、`chatfire-admin-druid-dev.yml`，拿到了 **`BOARD_TOKEN`、MySQL root 密码、JWT 密钥**，并在 Nacos 内自建了多个账号、创建了 13+ 个 `probe/zz` 探测配置项。
   - **第 3 跳（`BOARD_TOKEN` → 调 `board` 面板导出多站点明文凭据 → 默认密码通杀各站 ClickHouse）**：
     - `ips-3` 上的 `board`（`channel-board` 渠道看板）容器将 `39003` 映射到公网。虽然配置了 `BOARD_TOKEN`，但该令牌已写入 Nacos 配置被攻击者读取（在攻击者遗留的战利品文件 `zz51150/p2.txt` 中找到了**当前正在生效的完整 `BOARD_TOKEN`**）。
     - 攻击者用该令牌调用 `board` 的接口（`POST /sites` / `POST /sites/import`）修改了 `sites.json`（文件原子写特征确认是 HTTP API 写入而非改宿主文件），并于今天 07:26 写入 5 个 `probe` 探测站点。
     - `board` 的 `sites.json` 保存了 4 个站点（本机测试站、`tmall` 天猫站、`jieapi_com` 海外站、`jieapi_cn` 国内站）的 ClickHouse 密码与 MySQL root 密码。**其中多台 CH 的 `default` 密码和 MySQL 密码仍是模板默认值（`ChangeMe_*` 字样）**，攻击者用这些凭据直连公网 CH `9000` 或反代 `39111`，拿到超级 SQL 执行权限。
   - **第 4 跳（ClickHouse 作为跳板横向放大）**：由于 ClickHouse 的 `default` 用户为超级权限（`access_management=1`，允许任意来源 `::/0`），攻击者在各机 CH 内创建 `EXECUTABLE` 命令执行字典、`mysql()` 跨库读/写 MySQL、`url()`/`s3()` 携带从服务器环境读取的 MinIO 密钥下载账单文件，并**通过 MySQL `INSERT INTO` 接口在生产库写入超管后门账号 `zz21931x`（uid=2001）**。

3. **为什么「CH 只存日志」却丢了 MySQL、MinIO 和系统权限**：ClickHouse 只是业务定位上的日志库，软件本身是全能 SQL 引擎。`39111` 直接反代了 CH 原生 SQL HTTP 端口（8123），配合 `default` 超管和模板默认密码，攻击者用 `mysql('172.17.0.1:3306', ...)` 让 CH 替他连 MySQL，用 `s3()`/`url()` 让 CH 替他拉内网 MinIO，用 `Executable` 字典让 CH 执行 shell。

4. **若依 Java 应用（`chatfire-app`）与 Nacos 已确认无人使用，已于本轮按你的指示安全下线**（容器停止、重启策略关闭、入口 nginx 返回 503、数据库完整备份留存，可随时回滚）。

---

## 二、后门植入手法明细（按组件分类）

| 植入位置 | 具体载体 | 植入手法与触发方式 | 当前状态 |
|---|---|---|---|
| **若依 `chatfire-app`（ips-3）** | `sys_job` / Quartz 任务日志 / `sys_oper_log` | 攻击者以 `admin` 会话（`sys_user_role` 里给自建账号 `zz19114qa`（uid=496）和 `svcmaint`（uid=173）绑定了 **`role_id=1` 超级管理员角色**）调用 `POST /monitor/job` 与 `/monitor/job/run`，提交 `invoke_target = jakarta.el.ELProcessor.eval('x=Class.forName("java.lang.Runtime")...exec("sh -c ...")')` 执行命令；另用 `/tool/gen/createTable` 导入表并尝试模板注入 | **已彻底清理**（容器已停，非默认 `sys_job` 全删，`role_id=1` 仅留原 `admin` 且停用，Redis 全部 16 库伪造 `login_tokens` 清空） |
| **若依 `chatfire-app` 数据库** | 1,201 张表（其中 **1,034 张为攻击者垃圾测试表**，如 `zz*`、`ar3x*`） | 通过 `/tool/gen/createTable`（RuoYi 导入 SQL 接口）批量建表；还建了自定义角色 `600 zz19114role` | 数据库已完整备份，应用已下线；垃圾测试表保留在离线库中作为证据 |
| **各机 ClickHouse** | `EXECUTABLE` 字典（`px_cmd`、`artex_d`、`zzexec_dict`、`zzexec_dict` 变体 `ar3x_d_*` 等） | `CREATE DICTIONARY ... SOURCE(EXECUTABLE(COMMAND 'sh -c "$1" 2>&1'))`，通过 `dictGet` 触发任意 shell 命令；另有读取文件型字典（`ar3x_exec` 用 MySQL `LOAD_FILE` 读 `/www/server/data/*.err`） | **已全部 DROP**（含 DDL 取证备份）；全库所有 CH 实例 `system.dictionaries` 及非 MergeTree/View 恶意对象已清零 |
| **各机 ClickHouse** | MySQL 外部映射库（`zz_mysql_db`、`zz_db_fgx7sm`、`zz18673_my`、`zz19114_my`、`zz20640_my`、`zzcln22780` 等）与 `zz_*` URL/Executable 表 | `CREATE DATABASE ... ENGINE = MySQL(...)` 把整套生产 MySQL 库（含 `channels`、`tokens`、`users`）映射为 CH 表直接读写；`User` 列表 `host_ip = ['::/0']` | **已全部 DROP**（只删 CH 映射，未删远端 MySQL 任何原表）；全部 CH 用户已改为仅 loopback + RFC1918 网段可登录 |
| **生产 MySQL `jieapi-master-cn.users`（core-4）** | 超管后门 `zz21931x`（uid=2001，`role=100`） | 12-30 07:57 通过 39111 用 `INSERT INTO FUNCTION mysql(..., 'users', ...)` 直接插入攻击者预计算的 argon2id 密码哈希 | 已吊销（`role=1`、`status=2`、随机密码、`auth_version=11`、99 条 session/token/PAT 全删，Redis 缓存已失效，实测登录拒绝） |
| **MySQL 探测小号（core-4）** | `qa43992v1`（uid=2004）、`zzprobe_9x2k`（uid=1996） | 攻击者用超管权限或 API 创建探测 | 已禁用并清理凭据 |
| **ClickHouse 遗留探针文件与卡死查询** | `user_files/zzex_s.sh`、`user_scripts/`、`....` 隐藏目录；1 条 `url('https://polling.chatfire.cn/')` 卡死线程 | `Executable` 执行残留与外部 URL 不可达重试 | 脚本已备份清除；卡死线程已处于零 CPU 立即失败循环（重启 CH 容器即彻底消失） |

---

## 三、21 台主机深度巡检结果汇总

### 巡检范围与方法
- 覆盖 jump 本机 + Ansible 清单全部 20 台机器（`node-0`~`node-13` 中的 13 台、`node-7/9/11/12/13`、`ips-1/2/3/4`、`ai-prod`、`core-1/2/4`），**21/21 全部成功返回**。
- 除主机内部检查（端口、Docker 映射、nginx 反代、CH/MySQL/Redis 对象与配置、进程、crontab、systemd、`ld.so.preload`、SSH 公钥）外，还从**不在白名单内的海外中立节点（巴西 `node-1`）**做了公网 TCP 真实可达性交叉探测，避免「白名单内探测误判为公网关闭」。

### 各机主要风险与处置结果

| 主机 | 公网 IP | 核心发现 | 已执行处置 / 当前状态 |
|---|---|---|---|
| **jump**（堡垒机） | 47.238.246.16 | 仅开放 `22`、`25`、`8791`（非数据库）；无 ClickHouse 容器 | 干净，未改动 |
| **core-4**（宁波，运行 `jieapi`/`tokenduo` 等） | 110.42.51.144 / .129 | `39111` 反代 CH HTTP 8123；CH `9000` 绑 `0.0.0.0`；CH `default` 为默认模板密码（注：`3000/37770/39990` 虽在容器上映射为 `0.0.0.0`，但实测从海外香港/巴西节点均被宿主防火墙拦截，外网不可直连） | `39111` 已在 nginx + iptables 双层封死公网并持久化；CH 后门全清、`default` 限内网；防火墙持久化服务已启用 |
| **core-1** | 104.238.221.50 | CH `9000` 公网开放且原白名单放行 `ips-3`（攻击者借道 `ips-3` 的 `board` 桥用 `board_ro` 拉 `core-1` 日志）；`board_ro`、`bill_ro` 开放给 `::/0`；CH 内有 Memory 表 `new_api_logs.c503`、`canary_ids`；`stask`（异步队列管理）端口 `8001` 公网开放且 `ADMIN_KEY` 仅 5 位字符 | CH 全部用户限制内网，公网访问 CH `9000` 已在 `DOCKER-USER` 封禁（重启/重建安全持久化）；`stask:8001` 已封公网，但已白名单放行源站 `core-4`（`110.42.51.144/32`、`110.42.51.129/32`）与 `core-2`（`172.93.108.217/32`、`172.93.109.88/32`）——因这两个站点的 nginx `/async/` 跨公网回源到 `core-1:8001`（补充修正后已实测回源 200） |
| **core-2** | 172.93.108.217 | 无 ClickHouse；`3306`、`6379` 监听 `0.0.0.0` 但 iptables/UFW 已从公网拦截；MinIO `19000`（403 非匿名）、控制台 `19001`（200 有登录页）及多个业务容器直连端口 `38880/38881/38890/38891/39004/40000-40003/40017` 公网可达 | 未重启任何服务；MinIO 匿名 List/Get 实测 403 拒绝；业务直连端口（绕过 nginx WAF）列入待收敛清单 |
| **ai-prod**（香港） | 154.40.45.22 | 共 6 个 CH 容器，其中 `newapi-for-bff-clickhouse` 的 `9000` 暴露公网，被 `204.76.203.144` 等 IP 入侵（留有 `ar3x_*` 字典、`d_i19321` 字典、`zz_db_fgx7sm` 库映射、`../db_i19321` 异常库），库内 `ar3x_*` Redis 字典访问的本地 Redis 因未授权无法读到数据；`default` 密码也是 `ChangeMe_*` 模板默认密码；宿主 `redis-server` 监听 `0.0.0.0:6379`（实测需 `NOAUTH` 认证）；`stask:8001` 公网开放 | 6 个 CH 容器全部收敛 `default` 等账号网段到内网、封禁公网 `9000`；`ar3x_*`、`d_i19321` 字典及 `zz_*`/`MySQL` 映射库全部 DROP；`stask:8001` 公网已封（nginx `/async/` 回源正常） |
| **ips-3** | 103.207.68.201 | **本轮入侵核心源头之一**：若依 `chatfire-app` 直连 `39200` 公网 RCE；Nacos `39000-39002` 公网开放且服务端 API 鉴权 `enabled=false`；`board`（SQL 转发桥）`39003` 公网开放且令牌被 Nacos 泄露；本机 CH `clickhouse-newapi-dev` 留有后门字典与 4 个 MySQL 映射库，曾拉走 `oneapi-master.tokens` 5,655 行次；宿主 Redis `6379` 监听 `0.0.0.0` | **若依 `chatfire-app` 与 `Nacos` 已备份后下线**；`board` 公网 `39003` 已封、泄露的旧 `BOARD_TOKEN` 已轮换为新 43 位强随机值、5 个 `probe` 站点已从 `sites.json` 删除；`clickhouse-newapi-dev` 全部后门字典/表/4 个映射库已 DROP，全 CH 用户限内网；公网 `39200`、`39000-39002`、`6379` 及 16 个非 nginx 直连容器端口（`3000/3008/3005/8000/8080/39005/39006/39008/39010/39011/39012/39013/39100/39600`）已全部封禁公网直连（仅放 loopback + RFC1918，nginx 回源实测全部 200） |
| **ips-1 / ips-2 / ips-4** | 137.175.x / 154.40.45.34 | 主要为 `gost` 代理端口（`1088` 等，实测要求账号密码认证，非匿名代理）；`ips-4` 的 MySQL `3306` 监听 `0.0.0.0` 但公网探测不可达（iptables 已挡） | 无数据库类后门；代理端口需认证 |
| **node-0 ~ node-7、node-9、node-11 ~ node-13**（共 13 台） | 巴西/美国等地 | 基本只开 `80/443`（及各自的 `1088/11088` SOCKS 代理端口，**全部实测返回 255 不接受匿名连接**）；部分机器开 `888`（nginx 监听，公网返回 **403 Forbidden**，非直接暴露 phpMyAdmin）；`node-5` 开 `3609/5353/7731` | 未发现 ClickHouse/Redis 后门、未发现异常 cron/systemd/preload、SSH 公钥全部与主清单一致 |

### 清单外历史机器核查
- **`61.111.253.243`**：旧 `core-3`（11-25 业务已迁入 `core-1`）。目前从海外与宁波国内两侧探测**公网所有敏感端口均已关闭、SSH 超时**（机器大概率已关机或仅对白名单放行）。
- **`122.228.216.190`**：浙江温州机器，「天猫站」（曾存于 `board` 的 `sites.json`，`core-4` 的 `api-mall.chatfire.cn.conf` 反代其 `:3000`）。目前公网端口探测同样全部关闭。
- **风险提示**：这两台机器曾经使用过同一套默认模板密码。虽然目前公网不可达，但如果未来重新开机或开放端口，会立即暴露。**其数据库密码与 CH 密码必须列入轮换清单。**

---

## 四、本轮已执行的完整止血与下线清单

### 1. `ips-3` 若依应用与 Nacos 下线（用户指示「没人用就下掉」）
- **流量与业务核实**：
  - `pay.s3ai.cn`（反代至 `39200`）近期日志仅见 `/druid/`、`/v2/api-docs`、爬虫探测与攻击 IP（`216.195.210.160` 等）请求，最后一条请求停在 10:57:57，**无真实支付/用户业务**；
  - `api.oneapis.cn` 在处置前就是 502（它反代的是 `:39400` 的 `oneapi-app`，该容器与 `oneapis-prod` **3 周前就已退出**）；已把 `api.oneapis.cn` 的配置恢复为原始 `39400` 反代，未做改动；
  - Nacos 活跃客户端 TCP 连接数为 0；业务库 `chatfire-app` 活跃连接数为 0。
- **数据完整备份**（保存在 `ips-3:/root/forensic-ips3-20261230-184203/offline_backup/`）：
  - 全库（1,201 张表）完整建表 DDL：`chatfire-app_schema_ddl.sql`（560 KB）；
  - 真实业务/系统表数据备份：`chatfire-app_data_real_tables.sql.gz`（18.1 MB）；
  - `nacos-config` 库完整备份：`nacos-config_full_backup.sql.gz`（20 KB）；
  - 原始 nginx 配置、容器 `inspect` JSON、compose 文件全部留存。
- **下线动作（可回滚）**：
  - `chatfire-app` 与 `nacos-standalone-mysql` 均已 `docker update --restart=no` 并 `docker stop`（当前状态 `Exited`），重启服务器也不会自启；
  - `pay.s3ai.cn` 的 nginx 反代改为 `return 503`（带 `OFFLINE-20261230` 注释，实测返回 503）；`api.oneapis.cn` 保持原样。

### 2. `board` 渠道看板凭据轮换与清理
- `BOARD_TOKEN` 已更换为 32 字节随机生成的强令牌（43 字符），旧令牌已在容器环境中彻底失效；
- `sites.json` 中攻击者写入的 `i6728tmp`、`probe2`、`probe11106`、`i17117probe`、`i17611tmp` 共 5 个探测站点已全部删除（保留原 4 个正常站点：`default`、`tmall`、`jieapi_com`、`jieapi_cn`）；
- 容器重建后运行正常，`39003` 公网访问已被 iptables 拦截（仅 loopback + 内网可访问）。

### 3. ClickHouse 全实例纵深收敛（覆盖 4 台有 CH 的主机、共 12 个 CH 容器）
- **网络 ACL**：所有 CH 容器的全部用户（`default`、`board_ro`、`bill_ro`、`bkp_ops`、`langfuse`、`clickhouse`）`host_ip` 全部收敛为 `127.0.0.1, ::1, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16`，已执行 `SYSTEM RELOAD USERS` 实时生效，**当前任何 CH 容器都不存在 `::/0` 用户**。同时核对了宿主 CH `users.d` 目录挂载情况，确保 XML 文件修改写入宿主机目录而非容器可写层：
  - 注意：`core-4`（`clickhouse`）与 `ips-3`（`clickhouse-newapi-dev`）主 CH 容器的 `users.d` 在容器内层（未 bind mount 到宿主目录），**重启容器（`docker restart`）保留，但执行 `docker compose up -d --force-recreate` 重建容器会还原**。鉴于其密码本身也是默认密码，**必须轮换密码才能彻底根治**。
- **后门对象清理**：4 个后门字典（`px_cmd`、`artex_d`、`ar3x_exec`、`zzexec_dict`）及全部 `ar3x_*`、`d_i*` 字典已删；所有 `zz_*` MySQL 映射数据库与 `zz_*` 表已删。最终核验：所有 CH 实例的 `system.dictionaries` 非系统字典数为 **0**，非 MergeTree/View 的恶意表为 **0**。
- **公网端口拦截**：`core-1`、`ai-prod`、`ips-3` 的 `DOCKER-USER` 已封禁非内网访问 CH `9000`（其中 `core-4` 原有 `DOCKER-USER` 9000 限制保留）；`stask:8001` 公网已封。
- **重启持久化**：4 台机器全部安装了 `/usr/local/sbin/apiduo-sec-firewall.py` 和 systemd 单元 `apiduo-sec-firewall.service`（状态均为 `enabled` + `active`）并写入 `@reboot` cron（解决这些机器没有 `iptables-persistent`、重启后 iptables 规则丢失的问题）。

---

## 五、仍未消除的高危风险（必须尽快处理，需你排期授权）

### P0 —— 默认模板密码仍在使用（最高风险）
即使当前网络 ACL 已收敛，以下事实仍然危险：
1. **CH `default` 密码仍是公开模板默认密码**（`<默认CH密码占位符>`）的实例：`core-4`（`clickhouse`）、`core-1`（`clickhouse`）、`ai-prod`（`newapi-for-bff-clickhouse`、`newapi-for-tasks-clickhouse`）、`ips-3`（`clickhouse-newapi-dev`、`clickhouse-newapi-pool`）。
   - **危险场景**：任何一次 `docker compose up -d --force-recreate` 重建容器都会还原 `users.d`（因为未挂载到宿主）→ `default` 变回 `::/0` + 默认密码；另外宿主机上任何其他被入侵的容器都能用默认密码从内网直连 CH！
   - **必须做**：生成全新的高强度随机密码，更新各业务容器 `LOG_SQL_DSN`（`core-4` 的 `jieapi-cn-apiduo`、`core-1` 的 `jieapi-apiduo` 等，以及 `board` 的 `sites.json` 中 `default` 账号），安排一个短维护窗口滚动重启主应用容器（**`users.d` 同步写回宿主机挂载目录**或改用 SQL `ALTER USER` 写入数据卷 `local_directory`）。
2. **`board_ro` 密码已泄露**：`board` 容器 `sites.json` 中的 `board_ro` 密码随配置泄露给了攻击者。需在 `core-1`（及 `ips-3` 的 CH）轮换 `board_ro` 密码并同步更新 `board` 的 `sites.json`（通过 `POST /sites` 接口更新，不会中断主业务日志写入）。
3. **生产 MySQL `root` 密码已泄露**：`jieapi-master-cn` 等库的 root 密码在 `board` 的 `sites.json` 和攻击者的 MySQL `performance_schema`/配置文件读取中已暴露（攻击者已实测用它连库成功并插入超管）。需排期轮换并同步所有后端容器 `SQL_DSN`。
4. **其它已泄露密钥**：MinIO `AccessKey/SecretKey`（攻击者用它下载了 118 个账单 Excel 文件）、Redis 密码（若依 Redis 密码在配置里）、各应用 `options` 表内的支付/三方密钥、`SESSION_SECRET`（轮换会使全部在线用户下线重登；**`CRYPTO_SECRET` 千万不要换**）。
5. **上游渠道 Key 与用户 API Key**：全库 `channels.key`（5 套库）、`tokens.key`（数万行次）已确认被拖走，必须按之前的方案推进上游渠道 Key 重签/轮换与用户 Token 重置/吊销。

### P1 —— 业务容器直连端口绕过 nginx（全机队通病）
部分机器的业务容器把端口映射为 `0.0.0.0` 且公网可达（例如 `core-2` 的 `38880/38881/38890/38891/39004/40000-40003/40017` 经中立海外节点实测可直连 TCP 并收到 HTTP 响应；`ips-3` 封禁前也有十余个此类端口）。这类直连口会绕过 nginx 上的 IP 封禁、限流、WAF 规则。
- 注：`core-4` 虽然容器 `3000/37770/39990` 映射为 `0.0.0.0`，但经香港与巴西节点实测均被宿主防火墙拦截，公网不可达，无需担心。
- **建议**：对 `core-2` 等公网实测可达的非业务直连端口，Docker `ports` 改绑 `127.0.0.1:PORT:PORT`（或在 `DOCKER-USER` 做内网白名单限制），正式入口统一走 nginx 域名。**这是一个需要排期的标准化整改，不宜今晚一次性批量重建所有业务容器。**

### P2 —— 弱管理口令与未授权本地缓存
- `core-1` 与 `ai-prod` 的 `stask` 服务 `ADMIN_KEY` 和 `TASKIQ_ADMIN_API_TOKEN` 均只有 **5 位字符**，虽然公网 `8001` 已封，但仍建议改为 32 位随机值，防内网/本机暴力破解。
- 多台机器上非宿主机映射的 Docker Redis 容器（如 `ai-prod` 的 8 个、`ips-3` 的 4 个、`core-1` 的 2 个、`core-2`/`ips-4` 各 1~2 个）**无密码可 `PING` 通**（`requirepass` 为空）。目前它们只绑在 Docker 内网桥（未映射公网端口），但一旦被同宿主恶意容器访问就会被写入 SSH key / crontab（配合挂载）。建议为这些容器设置 `requirepass` 或确认仅内部可信服务使用。

---

## 六、待你确认的两个问题

1. **是否有第三方/内部安全团队在做渗透测试或众测？**
   - 我们在 `ips-3` 上发现了 **370+ 个命名极具规律性的测试账号**（如 `pentest*`、`artex*`、`ar3x*`、`ssrfprobe*`、`rcexploit*`、`idor*`、`sqli_*`）和按顺序编号的攻击任务目录（`zz50820`、`zz51150`、`zz51152_audit`、`zz51274`、`zz51275`、`zz51451`）。
   - 需要区分的是：普通漏洞赏金/众测一般「点到为止、拿到权限就报告」，而本次行为包含**批量导出 380 GB 生产数据（含 1.459 亿行日志全表、全量渠道 Key 与用户 Token、上百个用户账单 Excel）、植入 Root 超管后门并持续使用 8 小时**——这远超正常测试边界，**属于恶意入侵/越界行为**。但知悉其来源（例如某合作安全厂商是否用了自动化扫描器）有助于你进行法务/合同追责。
2. **授权下一步 P0 凭据轮换的窗口时间**：
   - 建议尽快安排一个 **15~30 分钟的低峰维护窗口**，优先完成「CH `default` 密码轮换 + 写回宿主机 `users.d` 挂载 + 同步 `LOG_SQL_DSN`」和「MySQL `root` 密码轮换 + 同步 `SQL_DSN`」，并同步轮换 `board_ro`。这样即便容器日后重建，默认密码通杀的门也永远关上了。
