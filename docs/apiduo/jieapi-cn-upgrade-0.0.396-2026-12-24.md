# core-4 0.0.395 → 0.0.396 上线记录（与 apiduo.cn 版本统一）

> 2026-12-24 17:09–17:14 CST。目标 core-4：jieapi.cn / chatfire.cn / tokenduo.cn / test.jieapi.cn 同实例。
> 0.0.396 = 0.0.395（`7ca7fac73`）+ `71f257f57`（页脚版权年份改模块级常量，消除唯一 react purity lint 报错）。
> 镜像 index digest `sha256:28927acef5557562a788a52fcece94a450f2d434e9c3e27a2087256cfa8c21c3`，
> 本地 image ID `sha256:6969a8302a599735dc9c4040293a972e77893d754ba1c464952ad3bf69efd01e`（core-4 / ai-prod 一致）。

## 时序

| 时刻（CST） | 步骤 |
|---|---|
| 17:08:47 | nju 镜像拉取 0.0.396，ID `6969a830…`，tag 为 `ghcr.io/apiduo/apiduo:0.0.396` |
| 17:09:5x | 备份 `/www/backup/jieapi-cn-upgrade/396-20261224-170946/`（mysql 768M + app.env/compose/4 份 vhost/inspect），停 `autoheal` |
| 17:10:56 | 旧版 0.0.395 备槽（3002）启动；4 份 vhost 切 3002 并 reload |
| 17:11:09 | 排空旧 worker：2 个滞留 TERM 清零；32 worker 新世代（17:10:56） |
| 17:11:31–17:12:31 | `docker stop -t 120 jieapi-cn-apiduo`：**60 s** 退出（`SHUTDOWN_TIMEOUT_SECONDS=60`） |
| 17:12:31–17:12:33 | 重建主槽 0.0.396（compose 两处 `image:` 均改为 0.0.396，无迁移） |
| 17:12:35 | 4 份 vhost 切回 3000 并 reload；公网 jieapi.cn / tokenduo.cn 均 0.0.396 |
| 17:12:48 | 排空回切旧 worker：2 个滞留 TERM 清零；32 worker 单世代（17:12:35） |
| 17:13:xx–17:14 | 备槽升 0.0.396 验证后停回（`Exited (0)`），`autoheal` 恢复 healthy |

## 验证

- 终态：主槽 `jieapi-cn-apiduo` 0.0.396 running（ID `6969a830…`），备槽 0.0.396 `Exited (0)`，autoheal healthy；32 worker 单世代。
- 公网：jieapi.cn `0.0.396 full`、tokenduo.cn `0.0.396 coding`、chatfire.cn 410（关停页，预期）；apiduo.cn / tokenplan.apiduo.cn 同镜像 0.0.396。
- 窗口（17:10:30–17:14:30）访问日志：
  - jieapi.cn 196 请求，5xx 1 条（17:10:43 `504 POST /v1/chat/completions`，切流前的应用层超时）；499×30 为客户端取消；
  - tokenduo.cn 5 请求全 200；chatfire.cn 3,648 请求 0×5xx（10×410 关停页、1×401、5×499）；test.jieapi.cn 0；
  - 三份 nginx error log upstream 失败 0；应用日志 panic/fatal 0。
- `/data/log_spool` 未核销 log gap 现 **6 条**（本次 60 s 强制停新增 `log-gap-093139ba…`）；`logReplayBlocked=true`，待人工核对后处理，未改动。

## 回滚

compose 两处 `image:` 改回 `0.0.395` 后按同流程滚动（备槽 0.0.396 → 切 3002 → 停主槽 → 起 0.0.395 → 回切）；备份目录 `396-20261224-170946`（app.env/compose/4 份 vhost）。无 schema 变化。

## 当前版本一致性（2026-12-24 17:14 起）

| 站点 | 版本 | 镜像 ID |
|---|---|---|
| apiduo.cn / tokenplan.apiduo.cn（ai-prod） | 0.0.396 | `sha256:6969a830…` |
| jieapi.cn / tokenduo.cn / chatfire.cn / test.jieapi.cn（core-4） | 0.0.396 | `sha256:6969a830…` |
