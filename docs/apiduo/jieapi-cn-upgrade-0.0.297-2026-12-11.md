# jieapi.cn 生产升级：0.0.228 → 0.0.297

> 2026-12-11 16:10–16:17 CST，core-4。使用 compose 里既有的 `local-standby` 槽位（:3002）
> 做「旧版接管 → 主槽位重建并迁移 → 回切」，窗口内 182 个请求只有 **1 条 502**。

## 0. 结论

1. 主槽位 `jieapi-cn-apiduo` 与备槽位 `jieapi-cn-apiduo-standby` 均为 `0.0.297`；
   `jieapi.cn`、`chatfire.cn`（同实例）对外 200、版本头 `0.0.297`。
2. 迁移与 jieapi.com 同口径：`models` 13→22 列、`tokens` 19→21 列；表数 57 不变（无新表）；
   两条 `database migration started`，无 panic。
3. 主槽位优雅停止 **89 s**（等完 2 条长连接），重建到就绪 **3 s**。
4. 窗口（16:12:29–16:14:01）内 jieapi.cn 100 请求 + chatfire.cn 82 请求，**仅 1 条 502**
   （16:12:41，旧 worker 在停机瞬间发出的请求）。上次 0.0.226 无备槽升级是 6 s / 22 条。
5. **文档修正**：`ops-hosts.md` 原写「jieapi.cn 没有备节点」，实际 compose 里一直有
   `apiduo-standby`（`profiles: ["local-standby"]`，127.0.0.1:3002，NODE_TYPE=slave）。本次已用它。

## 1. 前置

| 项 | 值 |
|---|---|
| 升级前版本 | 0.0.228（8 天） |
| DB | `jieapi-master-cn`，57 表 / 11.2 GB；users 1887 / tokens 1694 / channels 156 / tasks 33 / options 116 |
| MySQL | 9.0.1（与 jieapi.com 同版本） |
| 镜像 | 直连 GHCR 慢，走 `ghcr.nju.edu.cn/apiduo/apiduo:0.0.297`，digest `sha256:8ac293a2…` 与官方一致后再 `docker tag` |
| 备份 | `/www/backup/jieapi-cn-upgrade/297-20261211-161019/`：`mysql.sql.gz` 760 MB（64 s）、compose、nginx、容器 inspect |

迁移面核对：`0.0.228..0.0.297` 的 `model/main.go` 只有一行空行差异；字段变化只有
`models` +9、`tokens` +2，与 jieapi.com 已在 MySQL 9.0.1 上验证过的完全一致，因此未做全量预演。

## 2. 时间线

| 时刻 | 动作 | 结果 |
|---|---|---|
| 16:10:19 | mysqldump | 760 MB / 64 s |
| 16:11:36 | nju 镜像校验 + 重打官方 tag | digest 与官方一致 |
| 16:12:06 | `docker start jieapi-cn-apiduo-standby`（0.0.228，slave） | 6 s 就绪，`/api/pricing` 200 |
| 16:12:12 | nginx 三处 `3000→3002`（jieapi.cn / chatfire.cn / test.jieapi.cn）+ reload | 对外 200 / 0.0.228 |
| 16:12:29 | `docker stop -t 120 jieapi-cn-apiduo` | 89 s，等完 2 条长连接 |
| 16:13:58 | `up -d --no-deps apiduo`（0.0.297） | 16:14:01 就绪（3 s） |
| 16:14:07 | nginx 回切 `3002→3000` + reload | 对外 200 / 0.0.297 |
| 16:16:07 | 旧 worker（Dec 9 起）最后一条长连接结束退出 | 后才升级备槽位 |
| 16:16:07–16:16:45 | 备槽位升 0.0.297（先 `stop -t 120` 再 up） | 就绪 |
| 16:17 | 停备槽位，恢复原状态 | 仅主槽位运行 |

## 3. 迁移与冒烟

| 项 | 结果 |
|---|---|
| 表数 | 57（不变；含 `_bak_`、`checkins` 等历史表，AutoMigrate 不碰） |
| `models` / `tokens` | 22 / 21 列 |
| 新表 | 无（0.0.297 已删除价格历史功能） |
| 迁移日志 | `database migration started` ×2，无 panic |
| `/api/status` `/api/pricing` `/api/models` | 200 |
| `/v1/models`（伪 key） | 401 |
| ClickHouse | 15 分钟 443 行，`max(created_at)` 实时 |
| 任务 | 无非终态残留 |

## 4. 窗口影响

- 16:12:29–16:14:01 共 182 个请求（jieapi.cn 100 + chatfire.cn 82）。
- **1 条 502**：16:12:41 `POST /v1/chat/completions`，来自 `104.238.221.50`（Go-http-client），
  是旧 worker 在 SIGTERM 后、进程退出前发出的请求，nginx 回了 502 页面（161 B）。
- 16:13–16:15 两个站点无 502。16:16 的 6 条 500 是上游 `minimax-m3` 渠道 407 账号欠费
  （`no usable account` → 无可用渠道），与升级无关。

## 5. 回滚

```bash
cd /www/docker/apiduo-cn
sed -i 's#ghcr.io/apiduo/apiduo:0.0.297#ghcr.io/apiduo/apiduo:0.0.228#' docker-compose.yml
docker stop -t 120 jieapi-cn-apiduo && docker-compose up -d --no-deps apiduo
```

0.0.228 镜像仍在本地；迁移为纯加列，旧版本已验证兼容。

## 6. 遗留

1. nginx 仍是单上游 `127.0.0.1:3000`，没有 `backup`。备槽位只在升级窗口手动启用；
   要做故障自动接管需另配 upstream（本次未动）。
2. 备槽位已停回（`Exited`），compose 的 `local-standby` 段保留，下次升级可直接复用。
3. 备份保留到确认稳定后：`/www/backup/jieapi-cn-upgrade/297-20261211-161019/`（760 MB）。
4. 升级后磁盘 80%（余 185 G），镜像与备份各占约 0.3 / 0.76 GB。
