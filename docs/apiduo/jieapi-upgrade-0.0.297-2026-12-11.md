# jieapi.com 生产升级：0.0.250 → 0.0.297

> 2026-12-11 15:36–15:42 CST，core-1。滚动方式：先把流量切到旧版备槽位，主槽位重建并执行迁移，
> 回切后再升级备槽位。全程未改生产数据卷与环境文件；nginx 三份配置在结束后与升级前**逐字节相同**。

## 0. 结论

1. 双槽位均为 `0.0.297`，`jieapi.com` / `api.jieapi.com` / `aapi.cn` / `cn.jieapi.com` 四个入口
   均 200 且版本头 `0.0.297`。
2. 迁移符合预演：**53 → 53 表**；`models` 13→22 列、`tokens` 19→21 列；未创建
   `model_price_histories`；两条 `database migration started`，无 error/panic。
3. 主槽位优雅停止耗时 **82 s**，重建到就绪 **4 s**；备槽位升级 15 s 到就绪。
4. **有一处可避免的影响**：15:41:07 有 **57 条 502**（57–135 s 的在途 chat/图片请求），
   全部落在 3003——备槽位是直接 `docker-compose up -d` 重建的，默认 10 s 停机杀掉了在途长请求。
   下次必须先 `docker stop -t 240` 再重建（已写入 MEMORY §十四）。
5. 窗口内其余状态码与基线同源：站点本身 502/524 是常态（基线 17.6 分钟内有 255 条 502、438 条 524）。
   升级后 15:42–15:48 仍有 6 条 502，全部是上游渠道不可用（channel 520/266/530 返回 503，
   网关映射为 502），与本次升级无关。

## 1. 时间线

| 时刻 | 动作 | 结果 |
|---|---|---|
| 15:36:25 | 备份开始 | compose + 三份 nginx + 两个容器 inspect |
| 15:37:20 | mysqldump | 413 MB gz / 55 s，`gzip -t` 通过 |
| 15:37:36 | nginx 三处切 3003，reload | 主站 upstream 置 down；aapi.cn、cn.jieapi.com 同步切 |
| 15:38:15 | 旧 worker 排空 | 近 120 行短请求落 3002 = 0（连续两次采样） |
| 15:38:35 | `docker stop -t 240 jieapi-apiduo` | **82 s** 优雅退出（等完在途请求） |
| 15:39:57 | `up -d --no-deps apiduo` | 容器重建 |
| 15:40:01 | 0.0.297 就绪 | 4 s；`/api/status` `/api/pricing` `/api/models` 200，`/v1/models` 401 |
| 15:40:10 | nginx 回切 3002，reload | 旧 worker 于 15:40:40 排空（短请求落 3003 = 0） |
| 15:40:56 | 重建备槽位 | **未先优雅停止 → 57 条在途长请求 502（15:41:07）** |
| 15:41:11 | 备槽位 0.0.297 就绪 | 15 s；随后 healthy |
| 15:42+ | 观察 | 仅 524（基线常态），无新增 502/500 |

## 2. 为什么没有按 rolling.sh 先升备槽位

0.0.297 的新代码会在启动后读取 `models` 的新增列（`context_length` 等）与 `tokens.model_mapping`。
备槽位是 slave，**不跑迁移**；若先升备槽位再切流，新代码会在主槽位执行迁移前查询不存在的列，
`/api/models` 等接口直接 500。

因此本次顺序改为：**切流到旧版备槽（0.0.250）→ 主槽位重建并迁移 → 回切 → 升级备槽位**。
旧代码对新列是兼容的（已由预演验证：0.0.250 在迁移后的库上探针全绿）。

## 3. 变更与迁移

| 项 | 结果 |
|---|---|
| 镜像 | `ghcr.io/apiduo/apiduo:0.0.297`，digest `sha256:8ac293a2…` |
| 表数 | 53（无增减） |
| `models` | 22 列（+9，与预演一致） |
| `tokens` | 21 列（+2，与预演一致） |
| `model_price_histories` | 不存在（0.0.297 已删除该功能） |
| ClickHouse | 无 DDL |
| 环境变量 | 未改 `app.env`；未新增必填项 |

## 4. 状态码统计

`/www/wwwlogs/apiduo-canary.log`：

| 状态 | 基线 15:20:00–15:37:36（17.6 min） | 窗口 15:37:36–15:42:00（4.4 min） |
|---|---|---|
| 200 | 4173 | 971 |
| 524 | 438 | 68 |
| 502 | 255 | 68（其中 **57 条集中在 15:41:07，落 3003**） |
| 429 | 209 | 57 |
| 403 | 160 | 95 |
| 500 | — | 7 |

15:42 之后 524 仍在（Cloudflare 长请求超时，基线常态）；15:43–15:48 有 6 条 502 与 1 条 503，
全部是上游渠道不可用（channel 520/266/530 报 503，网关映射为 502），应用日志可逐条对上，
与本次升级无关。`aapi.cn.log` 与 `cn.jieapi.com.log` 窗口内 5xx = 0。
本会话额外用 `--resolve` 对四个域名做过 `/api/status` 探针，均 200。

## 5. 下次必须改的两点

1. **重建仍吃过流量的槽位前先 `docker stop -t 240`**。`docker-compose up -d` 的默认 10 s 停机
   会杀掉在途长请求；本次 57 条 502 全部来自这一步。
2. **排空判据不能只看短请求**。旧 worker 会在 reload 后继续用旧配置分流数十秒；长请求在日志里
   表现为「切换后才完成」，只看 `<2 s` 的落点会误判已排空。

## 6. 回滚

```bash
cd /www/docker/apiduo
sed -i 's#ghcr.io/apiduo/apiduo:0.0.297#ghcr.io/apiduo/apiduo:0.0.250#' docker-compose.yml
docker-compose up -d --no-deps apiduo
docker stop -t 240 jieapi-apiduo   # 若在吃流量
```

迁移是纯增量的，0.0.250 在 0.0.297 迁移过的库上已验证可正常启动。

## 7. 残留

| 项 | 位置 |
|---|---|
| 升级备份 | `/www/backup/jieapi-upgrade/rolling-297-20261211-153625/`（413 MB + 三份 nginx + 容器 inspect） |
| 镜像 | 本地保留 `0.0.250`（回滚）与 `0.0.297`（运行） |
| nginx | 三份配置恢复为升级前哈希：`0322d0b7…` / `53580a17…` / `291c7508…` |
| 容器 | `jieapi-apiduo`、`jieapi-apiduo-standby` 均 `0.0.297 (healthy)`，restarts=0 |

## 8. 收尾：渠道 `advanced_async.billing.mode` 已清理（15:58–16:00）

用 jump 上的站点 PAT（`/root/.config/apiduo/pats.yml`，`jump-pat`，含 `channel:sensitive_write`，
`allow_ips` 仅 jump 出口）走管理接口处理，未改数据库：

- 对 618 / 619 / 620 / 627 逐个 `GET /api/channel/:id` → 删 `settings.advanced_async.billing.mode`
  → `PUT /api/channel/`（只提交 `id/name/type/models/group/settings`，密钥与 base_url 不提交）。
- 四条全部 `success=true`；回读与提交前对比：**除 `mode` 外整个 settings 完全一致**，
  `name/models/group/type` 未变，`status` 仍为 1/1/3/1，`duration_path` / `default_seconds` 保留。
- `PUT` 本身成功即证明此前「保存被拒」的问题已消除（旧配置会在校验阶段返回
  `advanced_async.billing.mode is retired`）。
- 调用面未受影响：PUT 只触发 `InitChannelCache` 与 channel 同步任务，不重启容器；
  操作期间（15:57–15:59）200 持续，500/502 的分钟级分布与 15:50 起基线一致（站点上游渠道常态）。

## 9. 上线后日志体检（15:40–16:01）

| 项 | 结果 |
|---|---|
| 应用 panic / fatal / unknown column | 0 |
| 日志写入 | `queued=0 pending=0 failed=0 fallback=0`；spool `offset == size`（15,171,004）已消费完 |
| ClickHouse | 消费日志 ~200 行/分钟，稳定；`max(created_at)` 实时 |
| 任务 | 近 1 小时 SUCCESS 24 / FAILURE 2 / 在途 2（15:57、16:01 创建），无积压 |
| 容器 | 双槽位 healthy，restarts=0 |

5xx 构成与基线同类，没有升级引入的新错误类型：

- **524 / 502**：站点常态（Cloudflare 长请求超时、上游 502 HTML），基线 17.6 分钟就有 438 / 255 条。
- **500（15:5x 有 108 条）**：全部是 `/v1/chat/completions` 的
  `No available channel for model minimax-m4 / kimi-k2.5`（渠道 266/520/530/653 账号全部冷却或禁用）。
  该错误类别升级前就存在（ClickHouse 里 15:12、15:25 各有一条同类；14:4x/14:5x 也有 500），
  本次只是上游账号集中冷却放大了数量，**不是 0.0.297 引入**。
- 4xx（401/403/429）数量下降是因为基线里有个高频 429 来源 `74.0.48.94`（17 分钟内 152 次）在
  15:45 后消失；总请求量下降约 10%，与升级无关。

唯一的升级自身影响仍是 §0.4 的 57 条 502（15:41 备槽位重建），之后未再出现落 3003 的 5xx。
