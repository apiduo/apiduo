# jieapi.cn core-4 升级 0.0.415 → 0.0.416（2026-12-28）

## 内容

`cf4a9c8b6 perf(trace): full 模式详情两段读取 + 导出预热 LRU 缓存 + 可配超时`（tag `apiduo-v0.0.416`）。
详细设计与审查修复记录见 `docs/apiduo/langfuse-trace.md` §25–§26。

- 后端：`GET /api/apiduo/trace/detail/:trace_id/meta`（无 io，~1 KB）与 `/io`（`basic,io,metadata`，默认 30s 超时）；
  导出成功后写进程内按字节 LRU（`LANGFUSE_LOCAL_CACHE_BYTES`，默认 64 MiB，键 `lower(traceID)+requestID`）；
  `LANGFUSE_IO_FETCH_TIMEOUT_SECONDS`（默认 30）；`rawObservation.Input/Output` 改 `json.RawMessage`；
  `content_flag` 三态；`stripped` 清空正文；`ApplySettings` 相同配置不重建缓存（防 60s `SyncOptions` 清空）；
  exporter 恒用 live 路由、退役 worker 排空后退出；`/meta`、`/io` 登记 `log:read` PAT 作用域。
- 前端：抽屉先 `/meta` 画指标、`/io` 并发加载正文；缓存键含 `host|export_host|project_id|user:session|trace:request`；
  404 回退旧全量接口并共享在途请求；关闭抽屉释放组件 state；新增文案 `Loading request and response…`（7 语）。
- 依赖：无新增环境变量为强制项（全部有默认值）；core-4 此前已加 `LANGFUSE_TIMEOUT_SECONDS=10`（保留）。

## 部署

- 镜像：`ghcr.io/apiduo/apiduo:0.0.416`，ID `sha256:6a4d4c65773ab41803bbbe3f7950cddc7335e014c3539af5ef62eb4d601e61fe`
  （core-1 官方拉取与 core-4 载入一致；nju 镜像源当晚极慢，改为 `core-1 docker save | gzip -1` → jump → core-4 `docker load`）。
- 备份：`/www/backup/jieapi-cn-upgrade/0.0.416-20261228-232301`（mysql dump 769M、compose/env/vhost）。
- 流程：`/tmp/core4_upgrade_0407.sh 0.0.416`（旧备槽接流 → 停 autoheal → 主槽优雅停 1s → 新主槽起迁移 →
  回切 3000 → 升备槽后停回 → 恢复 autoheal）。23:24:41 主槽就绪 0.0.416，23:24:46 公网 0.0.416；窗口内
  jieapi.cn / tokenduo.cn / chatfire.cn 访问日志 5xx 均为 0。

## 部署后验证（23:25–23:28）

| 检查 | 结果 |
|---|---|
| `/api/status` 版本 / 容器 | 0.0.416；`jieapi-cn-apiduo` Up；autoheal healthy；`LANGFUSE_TIMEOUT_SECONDS=10`、`body_mode=headtail` |
| 刚导出的 span（23:25:17 create，trace `7ceb5b…`，req `202612281525177626167738268d9d6ZoMCVkNR`） | `/meta` GIN 3.4ms（625 B，`input/output=""`、`content_flag=sampled`）；`/io` 3.3ms（864 B，167/38 字节）→ 导出预热 LRU 命中 |
| 跨 `SyncOptions(60s)` 周期后同一 span（23:26:01，日志有 `syncing options from database`） | `/meta` 1.67ms、`/io` 1.0ms → `sameSettings` 生效，缓存未被周期同步清空 |
| 历史 headtail span（23:15 前，未进本地缓存） | GIN `/meta` 237ms、`/io` 1.18s（Langfuse 路径正常，无 502） |
| 内存 | 容器约 85 MiB（缓存上限 64 MiB 估算预算内） |
| 导出日志 | 部署后无 `[apiduo-trace] export failed` |
| PAT | jump 的 jieapi.cn root PAT 调 `/meta`、`/io` 均 200（`log:read` 作用域声明生效） |
