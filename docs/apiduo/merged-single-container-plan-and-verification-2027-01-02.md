# 单容器合并方案（Go 网关 + 11 个独立站 BFF）实施与验证说明

> 状态：**实施脚本已就绪，隔离旁路验证 57/57 全部通过（基于网关 0.0.495 / 0.0.496 两轮实测），尚未执行生产切换。**
> 服务器已预构建合并镜像：`apiduo-merged:0.0.495-m2fcb457`、`0.0.496-m2fcb457`、`0.0.497-m2fcb457`（若切换前并行会话再次升级网关，先执行 `deploy-merged.sh <版本>` 构建对应合并镜像，或在非生产时段确认版本一致后直接 cutover）。
> 日期：2027-01-02
> 位置：本地 `/Users/macstudio/WorkBuddy/studio-merged/`；服务器 `ai-prod` 的 `/opt/apiduo-merged/`。

---

## 1. 合并目标与架构

把 `tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`（本来就在 `apiduo-cn` 容器内）与 **11 个网页工作台独立站**（原本 11 个 Node BFF 容器）合并进 **一个 Docker 容器**。

**核心设计原则**：只合并部署单元，不合并账本和密钥。

```
公网域名 ──► 宿主机 nginx (443) ──► 127.0.0.1:39047 ──► 容器内 merged-router (0.0.0.0:3000)
                                                          │
                             按 Host 头分流（保留原始 Host / 追加 XFF / SSE 不缓冲 / 支持 WebSocket）
                                                          │
                 ┌────────────────────┬───────────────────┴──────────────────────────┐
                 ▼                    ▼                                             ▼
        apiduo.cn / tokenplan    workbuddy.apiduo.cn                      11 个独立站域名
                 └────────────────────┴───────────────────┬──────────────────────────┘
                                                          ▼
                                           Go 网关子进程 127.0.0.1:13000
                                           （镜像官方 /new-api，连原生产 MySQL/Redis/ClickHouse）

                 11 个 Node 子进程（每个以 uid=10001 运行，各自独立 127.0.0.1:13101..13111）
                   ├─ 各自读取自己挂载的只读 /run/studio-env/<site>.env
                   ├─ 各自 11 把专属 STUDIO_UPSTREAM_API_KEY / SESSION_SECRET / ADMIN_TOKEN
                   └─ 各自打开原宿主机 /opt/<site>-studio/data（挂载到 /data/studios/<dir>）下的原 SQLite
```

### 为什么不用「单进程 `boundMode='multi'`」
源码审查确认：`studioServer.mjs` 中定时任务、`apiPlanEngine` 的 `upstreamApiKey` 与部分管理接口仍写 `lockSiteId || defaultSiteId`（单站假设），直接改多站单进程会破坏「11 个子账号采购隔离」并导致定时任务只对首站执行。
**方案 1 通过「1 个容器内 11 个各自锁站、各自独立 env 和 SQLite 的子进程」解决了全部三类问题，且代码零侵入。**

---

## 2. 关键配置兼容细节（已在脚本中自动处理）

1. **11 份独立 `.env`**：
   - 原 `/opt/<dir>/.env` 只读挂载到 `/run/studio-env/<dir>.env`（不在 compose `environment` 中出现，避免污染容器全局 env）。
   - `merged-supervisor` 为每个子进程单独读取对应 `.env`，强制覆盖 `HOST=127.0.0.1`、`PORT=131xx`、`DEFAULT_SITE_ID`、`STUDIO_LOCK_SITE_ID`、`STUDIO_DATA_DIR`、`STUDIO_UPSTREAM_BASE_URL=http://127.0.0.1:13000`、`STUDIO_PUBLIC_BASE_URL=https://<正式域名>`。
   - 子进程以 `uid=10001` 运行（与旧容器完全一致），回滚回旧容器时文件属主不会冲突。
2. **`TRUSTED_PROXIES`**：
   - 生产原为 `172.30.12.1/32`（仅信宿主机网关，不信回环）。合并后流量经 `router(127.0.0.1:3000) → Go(127.0.0.1:13000)`，`supervisor` 自动给 Go 子进程注入 `TRUSTED_PROXIES=172.30.12.1/32,127.0.0.1/32`，确保真实客户端 IP 不被变成 `127.0.0.1`。
3. **`SESSION_COOKIE_TRUSTED_URL`**：
   - BFF 调网关登出/刷新时 `Origin` 为 `https://<站域名>`，而请求 URL 的 Host 是 `127.0.0.1:13000`。网关 `SessionCookieOriginGuard` 要求 Origin 与 Host 同源或在 `SESSION_COOKIE_TRUSTED_URL` 中。
   - `supervisor` 自动把 11 个 BFF 正式域名追加进 Go 子进程的 `SESSION_COOKIE_TRUSTED_URL`（保留原有 `apiduo.cn`/`tokenplan`/`workbuddy` 值）。
4. **端口映射与容器名不变**：
   - 合并容器名仍为 `apiduo-cn`，宿主端口仍为 `127.0.0.1:39047` 映射容器 `3000`（由 `merged-router` 监听），所以 `tokenplan` / `workbuddy` / `apiduo.cn` 的 nginx 配置**一行都不用改**。
   - 镜像使用 `ENTRYPOINT ["/opt/merged/merged-supervisor"]` 替代原 `/new-api`，`WORKDIR` 仍为 `/data`。
5. **资源上限与优雅停机**：
   - 内存上限从 `2g` 上调至 `4g`（Go `GOMEMLIMIT=1536MiB` + 11 个 Node 进程约 400–600MB，足够宽裕）。
   - 健康检查改为 `wget -q -O - http://127.0.0.1:3000/merged-healthz | grep -q '"ok":true'`，要求 Go + 11 个 BFF **12/12 全部健康**。
   - `stop_grace_period: 120s`；`STOPSIGNAL SIGTERM`；`supervisor` 收到 SIGTERM 先停 router 排空在途请求，再并发停 11 个 BFF 与 Go 网关。

---

## 3. 旁路验证结论（2027-01-01 23:40 – 2027-01-02 00:05）

验证脚本 `verify/verify-merged.py` 通过以下机制保证对生产零影响：
- 11 个生产 SQLite 用只读连接执行 `VACUUM INTO` 快照到 `/tmp` 临时目录（**从不以读写方式挂载生产 DB**）。
- 启动独立的临时 `mysql:8.2` 和 `redis:8-alpine`（独立 bridge 网络，不映射任何宿主端口），只导入渠道/模型定价/站点档案和 11 个子账号的 `users`/`tokens` 行；在**临时库**给子账号充足额度；删除临时库中的支付密钥选项。
- Go 网关使用随机临时 `SESSION_SECRET`，绝不污染生产 Redis 会话。
- 验证结束自动销毁临时容器、网络、临时目录（含 `.env` 副本）。

**验证结果（`apiduo-merged:0.0.495-m2fcb457` 及 `0.0.496-m2fcb457`）：57/57 PASS**
- `merged-healthz`：12/12 后端健康。
- Go 域名分流：`apiduo.cn` / `tokenplan.apiduo.cn` / `workbuddy.apiduo.cn` 的 `/api/status` 全部 `success=true`。
- 安全边界：`/panel`、`/stats`、`/panel/admin` 全部 404；未知 `Host` 返回 421 拒绝路由。
- 11 个 BFF 域名分流：`/healthz` 返回的 `siteId` 与 `sites.json` 11/11 精确匹配。
- 套餐与目录：`/api/plans` 返回各站精确套餐（如 `image` 7 个 `pt_*`/`img_*`、`search` 11 个 `sr_sub_*`/`sr_topup_*`、预约站 `music`/`3d` 0 套餐）。
- 管理密钥隔离：11 个站的 `x-studio-admin` 各自返回 200；拿 video 的 admin token 请求 image 站返回 403。
- **P2 浸泡时钟完整保留**：11 站的 `cleanSince`（20:22–20:48 时段）与生产数据库逐站 100% 一致，`allConsistent=true`。
- 11 把采购子账号 Key 隔离：`supervisor` 启动日志中 11 个子进程的 `upstream-key-sha256` 指纹与 11 份 `.env` 指纹 **11/11 精确匹配且互不相同**。
- 会话与认证链路：BFF 注册 → 经同容器 Go `/api/user/register` + `/api/user/login` 成功颁发 `studio_sid`；登出成功；同一网关账号在 image 与 video 两站会话独立、账本独立。
- **真实出图链路**：image 站从内部 Go 拉到 28 个上游模型，提交 Seedream 任务到达 `status=done, delivered=1`。
- **计费隔离证明**：上述真实调用的 8200 quota 消耗只写入临时 MySQL（对应子账号 uid 262741），**生产 11 个子账号 `quota` 与 `used_quota` 前后逐行比对 100% 不变**。
- **SSE 流式透传**：经 router 请求 `/v1/chat/completions`（`stream:true`）增量收到多个 SSE `data:` 帧，无整体缓冲。
- 进程权限与故障自愈：11 个 BFF 子进程 `Uid` 全部为 `10001`；`kill -9` 强杀 image BFF 后 **1.53 秒**自动恢复，期间 Go 网关 `tokenplan` 请求持续 200。

---

## 4. 正式切换（需用户明确批准后执行）

### 前置条件
- 检查并行会话部署锁：`fuser /var/lock/apiduo-cn-deploy.lock`（脚本内部也会持同一把锁）。
- 确认合并镜像 tag 对应的网关基底与当前生产一致（如当前是 `0.0.496`，使用 `apiduo-merged:0.0.496-m2fcb457`）。

### 切换步骤
在 `ai-prod` 上执行（会自动备份 nginx 配置与 compose 到 `/opt/apiduo-merged/backups/cutover-<时间戳>/`）：

```bash
cd /opt/apiduo-merged
# 1. 先核对当前生产网关版本（如 0.0.496）
docker inspect apiduo-cn --format '{{.Config.Image}}'

# 2. 如生产版本已高于已构建合并镜像，用合并专用升级脚本先构建对应版本
#    此命令若在生产未合并前运行会替换 apiduo-cn，因此首次合并请直接用下方 cutover（cutover 已用当前合并镜像）
# 3. 执行正式切换（持锁、自动备份、失败自动回滚）
python3 /opt/apiduo-merged/scripts/nginx-cutover.py cutover \
  --tag 0.0.496-m2fcb457 --gateway-version 0.0.496
```

### 预期停机窗口与顺序
顺序：`停 11 个独立 BFF（关库） → 重建合并 apiduo-cn（内含 11 BFF + Go） → 等 12/12 健康 → 改 11 个 nginx upstream 的 server 端口到 39047 → nginx -t && reload`。
- **11 个独立站**：约 25–45 秒不可用（两容器切换期间）。
- **`tokenplan` / `workbuddy` / `apiduo.cn`**：因重建 `apiduo-cn` 容器，与一次普通网关发版相当（约 15–30 秒）。
- 若合并容器未在 120 秒内通过 12/12 健康检查，或切换后公网 `https://<域名>/healthz` 验证失败，脚本**自动执行回滚**。

### 回滚命令（手动一键回滚，同样持锁并执行 `nginx -t`）
```bash
python3 /opt/apiduo-merged/scripts/nginx-cutover.py rollback \
  --gateway-tag 0.0.496
# 或指定某次 cutover 的完整 nginx 备份目录：
python3 /opt/apiduo-merged/scripts/nginx-cutover.py rollback \
  --from-backup /opt/apiduo-merged/backups/cutover-<时间戳> --gateway-tag 0.0.496
```
回滚顺序：`停合并 apiduo-cn` → `启动 11 个独立 BFF 容器并确认 11 个端口健康` → `还原 nginx upstream` → `用纯官方镜像重建 apiduo-cn`。独立容器的 `compose`、`.env`、数据目录全程原样保留，回滚零数据丢失。

---

## 5. 合并后的日常运维注意（重要）

1. **网关以后升版本不要直接跑旧的 `deploy-apiduo-cn.sh <版本>`**（它只会拉纯 Go 镜像覆盖合并容器，导致 11 个站全部失联）。改用：
   ```bash
   /opt/apiduo-merged/scripts/deploy-merged.sh <新版本号>
   ```
   它会复用持久化的 `/opt/apiduo-merged/overlay-cache`（含 Node 运行时、11 站共享前端和后端产物、router、supervisor）重新打出 `apiduo-merged:<版本>-m<sha>` 并自动通过合并 compose 上线。
2. **以后 BFF 代码更新**：只需替换 `/opt/apiduo-merged/overlay-cache/app/studio/{dist,server-dist}`（11 站代码一致），再执行 `deploy-merged.sh <当前网关版本>` 重建一次容器即可（停一个容器全部 11 站原子更新到同一版本，彻底消除以前 11 个目录逐个手工替换容易漏站的问题）。
3. **`preflight.sh` 注意事项**：
   - 现有 `preflight.sh` 绝大多数检查（DB、ClickHouse、Redis、内存策略、`/api/status`、`MEMORY_CACHE_ENABLED`、`REDIS_CONN_STRING`、`/api/setup` 等）直接兼容（因为 env 从 `/www/data/apiduo-cn/.env` 继承进主进程并透传给 Go 子进程）。
   - 例外：`--proxy-peer` 采样会同时看到回环 router 连接，属于预期现象（`TRUSTED_PROXIES` 已含 `127.0.0.1/32`）。compose 项目内运行容器数仍是 4（app/mysql/redis/clickhouse），检查项不变。
   - 11 个独立站的容器在正式合并后保持 `docker stop` 状态（不要 `docker rm`，保留作快速回滚）。若后续确认不再需要回滚，可手动清理其 compose 配置（数据目录继续保留）。
4. **P2 7 天浸泡时钟**：`cleanSince` 保持 **2027-01-01 20:22–20:48** 起算，切换合并不重置浸泡状态（数据文件原样挂载）。预计 **2027-01-08 20:22–20:48** 后满 7 天。

## 6. 文件清单

- `Dockerfile`：以 `ghcr.io/apiduo/apiduo:<tag>` 为底，叠加 `overlay/`。
- `cmd/merged-router/main.go` → `merged-router`：静态编译 Go 反向代理与 `merged-healthz`。
- `cmd/merged-supervisor/main.go` → `merged-supervisor`：静态编译 PID-1 子进程守护。
- `sites.json`：13 个域名分流表、11 个站的 ID/目录/内部端口映射。
- `compose/docker-compose.merged.override.yml`：生产叠加 compose 文件。
- `scripts/nginx-cutover.py`：正式切换与回滚（持部署锁、自动备份、失败自动回滚）。
- `scripts/deploy-merged.sh`：合并后网关版本升级专用脚本。
- `scripts/prepare-overlay.sh`：合并前生成 `overlay-cache`（提取 Node 二进制与 11 站共享产物）。
- `verify/verify-merged.py` + `verify/inspect-bff-procs.js`：隔离旁路验证脚本（57 项检查）。
