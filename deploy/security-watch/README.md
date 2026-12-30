# apiduo-sec-watch（三层定时安全巡检）

部署位置：堡垒机 `jump`（仓库内不记录其公网 IP，部署时以实际堡垒机为准），运行路径 `/opt/apiduo-sec-watch/`，凭据文件 `/etc/apiduo-sec-watch.env`（`0600`，不入库）。

## 三层任务（由 `crontab` 调度）

| 模式 | Cron | 内容 |
|---|---|---|
| `audit` | `*/5 * * * *` | 审计异常取渠道 Key、批量查看 Token Key、二次验证连续失败、超管（`role>=10`）账号基线、CH 后门字典/外部映射库/公网开放用户、CH HTTP 外部 `X-Forwarded-For` 查询、OAuth discovery 内网探测 |
| `ports` | `*/15 * * * *` | 从非白名单海外节点（`node-1`/`node-7`）并发探测全部公网 IP 的 83 个端口；**按探测源 IP 分别维护基线**，**连续两轮确认**新开放端口才告警（防偶发 SYN 抖动误报） |
| `deep` | `30 3 * * *` | 并发采集 21 台主机（含 jump）SSH `authorized_keys` 指纹、非回环监听端口、Docker 非回环映射/特权或 `docker.sock` 挂载、nginx `proxy_pass` 指向数据库端口、CH 用户/字典/外部引擎对象、`ld.so.preload`、可疑进程与 cron，与基线做 diff |

## 部署

1. 将 `watch.py`、`config.json.example` 放到堡垒机 `/opt/apiduo-sec-watch/`，并把 `config.json.example` 复制为 `config.json` 后按实际环境修改（`fleet_hosts`、探测源、库名、可信管理网段等）。
2. 在 `/etc/apiduo-sec-watch.env`（`0600`）写入 `APIDUO_ALERT_WECOM_KEY=<企业微信机器人 key>`。
3. 将 `run.sh` 安装为 `/usr/local/sbin/apiduo-sec-watch-run.sh`（`0755`），crontab 按上表三个模式分别调用 `apiduo-sec-watch-run.sh audit|ports|deep`。
4. 首次运行后用 `--rebaseline` 固化各模式基线。

## 运维操作

```bash
# 查看定时任务与日志
crontab -l | grep sec-watch
tail -f /var/log/apiduo-sec-watch-{audit,ports,deep}.log

# 手动执行一次（不触发企业微信推送）
python3 /opt/apiduo-sec-watch/watch.py audit --dry-run

# 正常业务变更（如新增管理员、新开端口）后重建基线，避免误报：
python3 /opt/apiduo-sec-watch/watch.py audit --rebaseline
python3 /opt/apiduo-sec-watch/watch.py ports --rebaseline
python3 /opt/apiduo-sec-watch/watch.py deep --rebaseline

# 更新脚本后先 dry-run 验证，再正式运行：
python3 /opt/apiduo-sec-watch/watch.py deep --dry-run
```

注意：所有任务带 `flock` 防堆积，`state.json` 更新采用文件锁合并写入（审计、端口、深度任务并发运行互不覆盖状态）。同一告警指纹在冷却窗口内（HIGH 1h、CRITICAL 30m）只推送一次。
