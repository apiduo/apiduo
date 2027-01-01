# 0.0.492 上线报告：coding 门面隔离、弱网门面保持与 core-4 蓝绿零停机部署（2027-01-01）

## 1. 问题与根因
用户反馈访问 `tokenduo.cn` 有时在其它页面报错 `Oops! Something went wrong :')`，有时显示 `Apiduo` 或跳到其他域名。排查根因：
1. Go SPA 兜底对不存在的 `/static/*` 返回 `200 + index.html`：发版后旧标签页内存里还是旧 hash 的 chunk 名，去拉时拿到 HTML 当 JS 执行触发 `ChunkLoadError`，前端自动 reload 一次失败后停在 `GeneralError` 页。
2. 前端根路由守卫 `__root.tsx` 冷启动阻塞等 `/api/status`，失败或超时 `.catch(() => null)` 把 `surface` 判成 `full`：coding 门面白名单失效（`/pricing` 等全站页露出），且 `/` 渲染全站 `Home`。
3. `/api/status` 的 `server_address` 恒为实例全局 `system_setting.ServerAddress`（core-4 为 `https://jieapi.cn`），导致读取该字段的聊天跳转/API 示例等串主站域名。
4. `tokenduo.cn` 未配置 coding 门面品牌名，继承了 core-4 全局 `SystemName=接JieAPI`。

## 2. 代码改动（tag `apiduo-v0.0.492`，GitHub Actions 全绿）
- `router/web-router.go`：`/static/` 下文件不存在直接返回 `404` + `Cache-Control: no-store`，不再回退 `index.html`。
- `controller/misc.go` + 自有 `controller/apiduo_public_origin.go`：`/api/status` 在 coding 门面下将 `server_address` 下发为本站 `coding_public_origin`。
- `web/src/features/apiduo-coding-plan/lib/status-surface-fallback.ts`（自有）：`resolveSurfaceForGuard` 给 `/api/status` 设 2.5s 守卫超时；本地 `localStorage.status` 快照只预热 Zustand（不写入 React Query 缓存，避免 `staleTime` 拦截真实请求）；网络失败/超时回退本地快照的门面（`coding` 保持 `coding`）。
- `web/src/features/apiduo-coding-plan/lib/surface-guard-sync.tsx`（自有）：首次访问无快照且接口迟到返回 `coding` 时，自动把已渲染的非白名单路径重定向回 `/`。
- `web/src/features/apiduo-coding-plan/lib/surface.ts`：`currentCodingSurface()` 在 store 尚未同步接口结果时回退本 origin 的 `localStorage.status`，防 `/console` 冷启动误跳 `/coding-plan/console`。
- `markercheck` 四数字：`504/2482/28784/9003` → `505/2482/28789/9003`（`router/web-router.go` 首次入合并面 +1 文件 +5 行，blocks/deleted 零增长；已在 `.apiduo/merge-budget.txt` 记录理由）。

## 3. 运维配置变更
- **品牌名热配置（无需重启）**：core-4 `options` 表写入 `coding_plan_setting.site_branding = {"site_name":"Token多多","logo":""}`（仅作用于 coding 门面，`jieapi.cn` 主站品牌仍为「接JieAPI」，不影响 `site_key` 与套餐池）。改前该键不存在（已留档）。
- **nginx 静态防假 200（第 1 步已完成，双保险保留）**：core-4 的 `tokenduo.cn-ssl.conf`、`jieapi.cn.conf` 与 ai-prod 的 `tokenduo.cn-ssl.conf`、`jieapi.cn-ssl.conf`、`tokenplan.apiduo.cn-ssl.conf` 均保留 `/static/` Lua 守卫；ai-prod `/www/wwwcache/tokenduo_static` 已清除 85 个被污染的 HTML 缓存条目。
- 备份目录：
  - nginx 守卫改前备份：各 vhost 同目录 `.bak-static404-20270101`
  - core-4 蓝绿切换前 compose/nginx 备份：`/www/backup/jieapi-cn-bluegreen-20270101-212316`
  - ai-prod `.env` 备份：`/opt/apiduo-cn/.env.bak-0.0.492-20270101`（当前 `APIDUO_IMAGE_TAG=0.0.492`）

## 4. core-4 蓝绿零停机部署（用户明确要求不影响客户）
全程未开启维护页，nginx 平滑 reload 切流，旧容器走 `SIGTERM` 优雅停机排空在途 SSE：
1. 镜像分发：core-4 直连 GHCR 慢，从 ai-prod 通过 `docker save | gzip | docker load` 经堡垒机流式直传，core-4 与 ai-prod 镜像 ID 字节级一致（`sha256:41c2cd1c...`）。
2. 在线预加向下兼容 schema（主容器不停机）：MySQL 9.0.1 对 `subscription_plans` / `user_subscriptions` 各加 `pool_kind` / `window_mode`（仅 7 行 / 13 行），创建 `apiduo_site_pool_grants` 表与 `idx_us_site_pool_active` 索引。
3. 启动 `0.0.492` 到备用槽位 `apiduo-standby`（`127.0.0.1:3002`，`NODE_TYPE=slave`），健康检查 2s 通过后 nginx 全部 6 处 `proxy_pass` 平滑切到 `3002`。
4. 旧主容器 `docker kill --signal=SIGTERM`（Go 自身 60s 优雅停机预算），在途请求跑完自然退出（exit 0），随后 `docker compose up -d --no-deps apiduo` 2s 就绪。
5. nginx 平滑切回 `3000`；`3002` 保留继续排空在途连接（40s 后连接归零），再对其发 `SIGTERM` 自然退出（`exit_code=0`）。
- **零中断证据**：切换期间持续对 `tokenduo.cn` 与 `jieapi.cn` 压测探针 **1204 次请求 0 失败**（`fail=0`），版本全部 `0.0.492`；两个 vhost 在切换窗口 `502/503` 计数为 **0**。

## 5. 线上端到端复验（公网真实 Chromium）
- `tokenduo.cn`：`version=0.0.492`、`title=Token多多`、`surface=coding`、`server_address=https://tokenduo.cn`；访问 `/pricing`、`/console/token`、`/dashboard` 均留在本站落地页，无 `Oops`。
- 弱网/故障复测：访问过 `tokenduo.cn` 后人为将 `/api/status` 返回 503 再访问 `/pricing`，仍保持 coding 门面回 `/`，全站导航零泄露（`hasPricingSquare=false`）。
- `tokenplan.apiduo.cn`：`version=0.0.492`、`surface=coding`、`server_address=https://tokenplan.apiduo.cn`（此前为 `https://apiduo.cn`）。
- `jieapi.cn`：`version=0.0.492`、`title=接JieAPI`、`surface=full`、`server_address=https://jieapi.cn`，一切正常。
- 不存在的旧 chunk（如 `index.64824ef24d.js`）：公网直接返回 `404` + `no-store`。

## 6. 回滚
- 应用回滚：compose 中 `apiduo` 镜像改回 `0.0.489`，按上述蓝绿步骤（备槽 `3002` 先切流）滚动切换；新增的列/表/索引对 `0.0.489` 向下兼容，无需回滚 DDL。
- 品牌名回滚：删除 `options` 表中 `coding_plan_setting.site_branding` 键即恢复默认（即时生效）。
- nginx 回滚：恢复 `.bak-static404-20270101` 对应备份并 `nginx -t && nginx -s reload`（新版本后端本身已对缺失 `/static/` 返回 404，即使回滚 nginx 守卫也不会退回假 200）。
