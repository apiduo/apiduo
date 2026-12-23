# jieapi.com / jieapi.cn 滚动升级 0.0.385 → 0.0.391（模型广场排序/下钻/折扣 + 品牌文案）

> 2026-12-23 21:36–21:52 CST。两站均无 schema 迁移、无新增环境变量。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.391`，digest `sha256:5025e8f5e92231f5a6bf9e5a49d21a381465b905f202525299647dd407f8a65c`，
> 镜像 ID `sha256:5a32473fc4ddde928c10bb077dadbb63a0422be7d95bb8617e1b26f7f7b6ee87`（core-1 官方拉取 / core-4 nju 镜像源 / ai-prod 三方一致）。
> 变更内容：页面标题与品牌兜底名统一（0.0.386/0.0.387 `be1939a90`、`fd9bad4af`）、模型广场默认排序/卡片下钻/单折扣徽标及 deep 复核修复（`f9388b4e7`）、
> 渠道映射小写归一化（`109ce1071`/`245655b92`）、「最新上线」排序兜底（`32221318a`）。

## 1. jieapi.com（core-1）

| 时刻 | 事件 |
|---|---|
| 21:36:45 | 备份 `/www/backup/jieapi-upgrade/rolling-20261223-213645`（mysqldump gzip 430M + compose + 4 份 nginx conf + 容器 inspect） |
| 21:37:40 | 备槽位 `jieapi-apiduo-standby`（3003）重建 0.0.391，4 s 就绪 healthy |
| 21:37:52 | 三处 nginx 上游同时切到 3003 并 reload：`0.apiduo-canary.conf`（primary down + map "1"→3003）、`aapi.cn.conf`（proxy_pass 3003）、`cn.jieapi.com.conf`（upstream 3003）；`tasks.aapi.cn.conf` 本就直指 3003。三域名 200 / 0.0.391 |
| 21:39:27 | 终止 2 个滞留旧世代 nginx worker（持到 3002 的 keepalive 连接），32 worker 全为新进程，canary 落点 3003 |
| 21:39:31–21:40:50 | `docker stop -t 330 jieapi-apiduo`，优雅停 79 s。**期间 autoheal（`AUTOHEAL_CONTAINER_LABEL=all`）在 21:40:40 判定容器 unhealthy 并重启旧 0.0.385 容器**（21:40:50.955 启动）；流量在备槽 3003，无用户影响 |
| 21:44:28 | 停 autoheal 后再次 `docker stop -t 330`（立即退出 rc=0）→ `docker-compose up -d --pull never apiduo` 重建 0.0.391，4 s 就绪（21:44:31）。注：core-1 没有 `docker compose` 子命令，只有独立 `docker-compose` v2.27.1 |
| 21:45:00–21:45:03 | 主槽位 healthy；三处 nginx 回切 3002 + reload，jieapi.com/aapi.cn/cn.jieapi.com 均 200 / 0.0.391 |
| 21:45:31 | 回切前旧 worker 清零（2 个滞留者 TERM），canary 落点 3002；`docker start autoheal` 恢复（healthy） |

终态：`jieapi-apiduo` 与 `jieapi-apiduo-standby` 均 `0.0.391 healthy`，`autoheal` running；五域名 `/api/status` 200 / 0.0.391。
`jieapi.com/api/pricing` 340 模型；`system_name=接JieAPI`、`coding_plan_enabled=true`。

窗口 21:37:30–21:46:10 请求统计：

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.com.log` | 1,208 | 200×1122、400×7、401×9、404×2、409×1、451×1、**503×64**（全部 `/v1/chat/completions` 59 + `/v1beta/models/gemini-4-argon:generateContent` 5，应用层渠道错误透传，窗口前 65 分钟基线 698 条同量级）、**504×2**、**502×0** |
| `aapi.cn.log` | 51 | 200×49、302×1、400×1，0×5xx |
| `cn.jieapi.com.log` | 15 | 200×15 |
| `tasks.aapi.cn.log` | 2 | 200×2 |

`jieapi.com.error.log` 窗口内 `no live upstreams / connect() failed / upstream prematurely closed` = 0；主备应用日志 panic/fatal = 0。

**注意 / 待改进**：`deploy/jieapi/rolling.sh` 只切 `0.apiduo-canary.conf`，未切 `aapi.cn.conf` 与 `cn.jieapi.com.conf` 的直连 3002，也未停 autoheal
（本次手工补齐后才做到 0×502；上次 0.0.385 窗口 `jieapi.com` 有 12×502、aapi.cn 1、cn.jieapi.com 3）。
**已于 2026-12-23 21:58 补进 `deploy/jieapi/rolling.sh` 并同步 core-1 `/www/docker/apiduo/rolling.sh`**：`primary_down/up` 同步切/回切三处上游 conf（失败即 die）、备份三份 conf、
停机前 `stop_autoheal` 并在结束或异常退出（EXIT trap）恢复、`--check` 输出 aapi/cn 上游与 autoheal 状态；用 core-1 真实配置副本验证切换↔回切逐字节一致，`--check` 通过。

## 2. jieapi.cn（core-4）

| 时刻 | 事件 |
|---|---|
| 21:46:03 | `ghcr.nju.edu.cn/apiduo/apiduo:0.0.391` 拉取并核对 digest 后 `docker tag` 为官方名；备份 `/www/backup/jieapi-cn-upgrade/391-20261223-214603`（mysql gzip 768M + compose + app.env + 3 份 nginx conf + inspect） |
| 21:47:20 | 停 autoheal（实例同样运行 `willfarrell/autoheal`） |
| 21:47:25 | 起旧版 0.0.385 备槽位 `jieapi-cn-apiduo-standby`（3002），4 s 就绪 |
| 21:47:28 | 三份 nginx（`jieapi.cn.conf`、`chatfire.cn.conf`、`test.jieapi.cn.conf`）`3000→3002` + reload；`jieapi.cn` 200 / 0.0.385，`chatfire.cn` 410 |
| 21:48:26 | 旧世代 worker 清零（1 个滞留 TERM）；32 worker 全为新进程 |
| 21:48:34–21:49:32 | `docker stop -t 330 jieapi-cn-apiduo`，优雅停 58 s；compose 两处 tag → 0.0.391；`docker compose up -d --no-deps --pull never apiduo` → 21:49:34 就绪（4 s） |
| 21:49:42–21:50:28 | 三份 nginx 回切 `3002→3000` + reload；`jieapi.cn` 200 / 0.0.391；旧 worker 清零（1 个滞留 TERM） |
| 21:51:46–21:51:48 | 停备槽（旧 0.0.385）→ 重建 0.0.391（4 s 就绪）→ `docker stop -t 120` 停回 `Exited (0)` |
| 21:51:5x | `docker start autoheal` 恢复（healthy） |

终态：`jieapi-cn-apiduo` 运行 `0.0.391`，`jieapi-cn-apiduo-standby` `Exited (0)` / `0.0.391`，`autoheal` healthy；
三份 nginx 均回 `127.0.0.1:3000`。`jieapi.cn` `/api/status` 0.0.391 / surface full / coding_plan_enabled=true；
`/api/pricing` success 78 模型；`/pricing` 200。`chatfire.cn` 仍为 410 关停页。

窗口 21:47:20–21:52:00 请求统计：

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.cn.log` | 586 | 200×559、401×5、403×21、404×1，**0×5xx** |
| `chatfire.cn.log` | 743 | 200×729、401×1、410×13（关停页），**0×5xx** |
| `test.jieapi.cn.log` | 0 | — |

nginx error log 无上游失败；主/备应用日志 panic/fatal = 0。

## 3. 经验

1. **autoheal 会打断优雅停机**：core-1 / core-4 的 `autoheal` 均为 `AUTOHEAL_CONTAINER_LABEL=all`、5 s 巡检，容器进入 stopping
   后健康检查失败会触发 `docker restart`（旧镜像容器被拉起）。滚动窗口必须先 `docker stop autoheal`，结束后 `docker start autoheal`。
2. core-1 只有 `docker-compose`（v2.27.1 独立二进制），无 `docker compose` 子命令；core-4 两者皆可。
3. 回切前需确认旧世代 nginx worker 清零（`kill -TERM` 滞留者），否则停备槽位会出 502。
4. 两站 `SHUTDOWN_TIMEOUT_SECONDS=300` 已生效：core-1 两次优雅停分别 79 s / 0 s，core-4 58 s，均未触发截断。
5. 本次两站窗口均 0×502；`jieapi.com` 的 503/504 为应用层渠道错误与长请求，与基线一致。
