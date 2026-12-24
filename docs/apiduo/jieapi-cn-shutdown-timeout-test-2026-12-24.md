# jieapi.cn（core-4）SHUTDOWN_TIMEOUT_SECONDS 60s 实测（2026-12-24 15:57–16:08）

> 目的：验证把 `SHUTDOWN_TIMEOUT_SECONDS` 从 300 降短后，主槽优雅停能否按新预算结束、是否引入切换期 5xx。
> 结论：**60 秒生效**（主槽/备槽实测均 60 s 退出，rc=0），切换相关 5xx 为 0；但停机仍必然撞上截止时间，
> 每次都会写一条 `log-gap-*.pending`，且当前已有 4 条待人工核对（见 §5）。
> 当前状态：`/www/docker/apiduo-cn/app.env` 已保留 `SHUTDOWN_TIMEOUT_SECONDS=60`（备份
> `/www/backup/jieapi-cn-upgrade/shutdown60-20261224-155751/app.env.orig` 为原 300）；主/备容器 env 均为 60。

## 1. 为什么 300 s 总是跑满（根因）

- `main.go` 收到 SIGTERM 后执行 `srv.Shutdown(ctx)`，等待**所有活跃 HTTP handler 返回**；仅当 ctx 超时后才走
  `RecordForcedLogShutdown()` 并继续收尾。
- core-4 的 `/v1/chat/completions` 有大量长请求：从旧主槽 `0.0.393` 日志看单请求常见 2–6 分钟（最长 10 分钟上游超时 600 s）；
  15:42:07 发 SIGTERM 后到 15:46:00 仍有 33 条请求在旧进程内陆续完成（GIN 完成日志，均来自 `47.92.249.40`）。
  切流到备槽并排空旧 nginx worker 后，nginx 侧到旧主槽的新连接为 0，但旧进程里已受理的长请求不会立即中止，
  所以 `srv.Shutdown` 等不到 activeConn 归零，300 s 必然超时。
- 超时会触发 `RecordForcedLogShutdown()` 写 `/data/log_spool/log-gap-*.pending`（日志提示 "blocks billing and cleanup"）；
  0.0.393 / 0.0.394 两次升级各留一条，本次测试又新增一条。

## 2. 测试时序（core-4，同实例覆盖 jieapi.cn / chatfire.cn / test.jieapi.cn / tokenduo.cn）

| 时刻 | 事件 |
|---|---|
| 15:57:51 | 备份 `/www/backup/jieapi-cn-upgrade/shutdown60-20261224-155751`（app.env、compose、4 份 vhost、容器 inspect）；`app.env` `SHUTDOWN_TIMEOUT_SECONDS: 300 → 60`；停 `autoheal` |
| 15:57:57 | `--force-recreate` 备槽 `jieapi-cn-apiduo-standby`（0.0.394，env=60）；4 份 vhost `3000→3002` + reload（15:57:58）；公网 tokenduo.cn/jieapi.cn 均 0.0.394 |
| 15:58:11–15:58:32 | 排空旧世代 nginx worker（2 个滞留 TERM）；`ss` 复核 nginx→3000 连接数为 0 |
| 15:58:53–16:01:54 | **第一次尝试踩坑**：当时运行中的主槽容器仍是旧 env（300）——改 `app.env` 不会影响已运行容器；`docker stop -t 180` 在 180 s 被 docker SIGKILL（Exited 137），未测到 60 s 逻辑。期间流量在备槽，公网正常 |
| 16:02:01–16:02:07 | `--force-recreate` 主槽（0.0.394，env=60）；16:02:12 4 份 vhost 切回 3000 + reload；16:02:29 排空旧 worker（2 个滞留 TERM）；让真实流量在 3000 上跑了约 2 分钟积累在途长请求 |
| 16:04:25 | 再次切备槽 3002 + reload；16:04:36 排空旧 worker（1 个滞留 TERM） |
| **16:04:57–16:05:57** | **正式测试**：`docker stop -t 120 jieapi-cn-apiduo`，**耗时 60 s**，rc=0，Exited (0)。日志：`received signal: terminated, shutting down...` 16:04:57 → `Log gap [/data/log_spool/log-gap-08fef4…] blocks billing and cleanup` 16:05:57 → `server forced to shutdown: context deadline exceeded` 16:05:57 → `server exited` 16:05:57 |
| 16:06:04 | 启动主槽（env=60）；4 份 vhost 切回 3000 + reload；16:06:26 排空旧 worker（2 个滞留 TERM） |
| **16:06:55–16:07:55** | 停备槽（env=60）：`docker stop -t 120 jieapi-cn-apiduo-standby`，**耗时 60 s**，rc=0，`Exited (0)`；`docker start autoheal` 恢复（healthy） |

终态：`jieapi-cn-apiduo` 0.0.394 running（env=60）、`jieapi-cn-apiduo-standby` 0.0.394 `Exited (0)`（env=60）、
`autoheal` healthy；4 份 vhost 均 `127.0.0.1:3000`；nginx 32 worker 单一世代（16:06:04）；
公网 `jieapi.cn`/`tokenduo.cn` `/api/status` 均 0.0.394（full/coding，`coding_plan_enabled=true`）。

## 3. 窗口请求统计（15:57:30–16:08:30 CST）

| 日志 | 请求数 | 状态分布 |
|---|---|---|
| `jieapi.cn.log` | 1,523 | 200×1,444、301×1、401×13、403×41、404×1、499×22、**500×1** |
| `tokenduo.cn.log` | 14 | 200×14，**0×5xx** |
| `chatfire.cn.log` | 8,710 | 200×8,510、400×2、401×1、410×23、499×5、**502×169** |
| `test.jieapi.cn.log` | 0 | — |

- `jieapi.cn` 的 500（16:00:32 `POST /v1/chat/completions`）为应用层渠道错误（当时由备槽 3002 提供服务）；
- `chatfire.cn` 的 169 条 502 全部是 `47.92.249.40` 的 `POST /v1/chat/completions`，集中在 **15:57:41–15:58:26**
  （其中 134 条在 15:57:58 reload 之前），与 14:42/15:34 等时段的既有应用层 502 脉冲同形态；
- 三份 nginx error log 窗口内 upstream 失败均为 **0**；切换点 15:57:58 / 16:02:12 / 16:04:25 / 16:06:04 前后无 5xx；
  主槽应用日志 panic/fatal = 0。

## 4. 结论

1. `SHUTDOWN_TIMEOUT_SECONDS=60` 能按预算结束：主槽 60 s、备槽 60 s 退出（300→60 节省 240 s），`docker stop` rc=0。
2. 不到 60 s 不结束的原因不是连接未切走，而是旧进程内已受理的长请求（常见 2–6 分钟，最长 10 分钟）仍在跑；
   即使把超时降到更小（如 30 s），也只会更早强制退出，**仍会产生 `log-gap-*.pending`**，并多截断 30–60 s 内本可完成的
   孤立请求结算/日志（15:42 那次 60 s 后到 300 s 之间还有 18 条请求完成）。**建议保留 60**，不再往下压。
3. 回滚：`app.env` 改回 `SHUTDOWN_TIMEOUT_SECONDS=300`（备份 `shutdown60-20261224-155751/app.env.orig`），
   下次按备槽流程 recreate 两个容器即可生效。

## 5. 待处理（重要）

本次与今天两次升级共留下 4 个未核销 log gap（容器 `/data/log_spool/`）：

| 文件 | 时间 | 来源 |
|---|---|---|
| `log-gap-af0b66d39a394c57847a38aea60f7045.pending` | 15:16 | 0.0.393 升级强制停（300 s） |
| `log-gap-shutdown-9268fcd44d704a0bbd611bcb9be211f8.pending` | 15:16 | 0.0.393 升级 log writer shutdown guard |
| `log-gap-2cae195048c94e89bc8cd5feb443f856.pending` | 15:47 | 0.0.394 升级强制停（300 s） |
| `log-gap-08fef4aaa6be438c8f3c746911bc4420.pending` | 16:05 | 本次 60 s 实测强制停 |

主槽 16:06:03 启动日志逐条打印 `Unresolved log gap … blocks billing and cleanup`，进程 `logReplayBlocked=true`
（日志清理/重放相关守卫会拒绝）。按提示需人工核对在途结算后把文件改名为 `*.pending.resolved` 再重启才会清除；
**本次未擅自改名**，待确认核对口径后处理。
（第一次踩坑被 SIGKILL 的 16:01:54 那次未生成 gap；`logspool` 目录回放 `replayed=0`，无残留旧 spool 文件。）
