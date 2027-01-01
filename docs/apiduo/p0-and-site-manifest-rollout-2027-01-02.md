# 第 1 批 P0 + 第 2 批 SiteManifest 11 站滚动上线报告（2027-01-02 02:09 完成）

> 状态：**11/11 站全部上线成功并通过线上验证。**
> 上线版本：BFF `main` 合并提交 **`5b7944aaa38bc301c4b045d22fa8b0a3c32731fa`**（含第 1 批 P0 护栏修复 `06165e9` + 第 2 批 SiteManifest 声明体系）。
> 线上备份根目录（ai-prod）：`/www/backup/studio-p0-manifest-20270102-020542`（目录权限 0700，含各站 `ledger.sqlite.bak` 在线备份、旧 `dist`/`server-dist` 压缩包、部署前 `baseline.json`）。

## 一、部署前验证与基线核对

- 在干净 detached worktree（`main` `5b7944a`）重新执行全量测试与生产构建：
  - `npm run test:server`：**111/111 PASS**
  - `npx vitest run`：**264/264 PASS**
  - `npm run build`（`STUDIO_BUILD_SHA=5b7944a...`）与 `npm run build:server`：成功生成 `dist/` 与 `server-dist/`（含 `siteManifests.json` 与正确的 `build-info.json`）。
- 上传 `ai-prod` 后 SHA256 双向一致，构建 tar 包解压后再次核对 `build-info.json`。
- 部署前确认：11 个旧容器全部运行 `2fcb457`（Node `v22.23.5`）、健康正常；11 站 `site_ops_kv` 均无 `promotions` 活动配置（无随时间窗口变化的动态折扣，套餐价与配额对比完全确定）；无并行 `docker compose` 部署在跑。

## 二、备份与滚动策略（零 `.env`/compose/Dockerfile 改动）

- 部署前对 11 站执行 Python `sqlite3.Connection.backup` 在线一致性快照（逐库 `PRAGMA integrity_check` 全为 `ok`、`user_version=7` 不变）+ `tar` 打包旧 `dist/`、`server-dist/`，并记录套餐（价格/积分包/三类配额/上下架）签名与 P2 `cleanSince` 基线。
- 分 5 个批次滚动（失败自动回滚单站并中止后续批次，全程未触发回滚）：
  1. `music-studio`、`model3d-studio`
  2. `image-studio`、`writing-studio`
  3. `audio-studio`、`marketing-studio`、`canvas-studio`
  4. `video-studio`、`future-studio`
  5. `search-studio`、`translate-studio`
- 每站仅替换宿主机 `/opt/<dir>/dist/` 与 `/opt/<dir>/server-dist/`，执行 `docker compose build <svc> && docker compose up -d --no-deps <svc>`。脚本自动核对：
  - `/healthz` 返回 `build === 5b7944aaa38bc301c4b045d22fa8b0a3c32731fa`；
  - `/api/plans` 核心套餐签名（SKU code、价格、积分包、imageQuotas、videoQuotas、unitQuotas）与部署前 **100% 一致**（11/11）；
  - `.env`、`docker-compose.yml`、`Dockerfile` 三个文件 SHA256 前后 **100% 不变**；
  - P2 `cleanSince` 与部署前基线 **逐毫秒一致**（11/11 未重置）。

## 三、上线后线上实测结果

| 验证项 | 结果 |
|---|---|
| 容器内 `/healthz` 版本 | 11/11 全部 `build=5b7944aa...`，`siteId` 与各自站点精确匹配（零串站） |
| 公网域名 HTTPS 可达性 | 11 个正式域名 `https://<域名>/healthz` 全部 **HTTP 200**（image / video / future / write / audio / marketing / canvas / search / translate / music / 3d） |
| 负配额冲成本线上拦截（`preview:true` 只读试算） | 11/11 全部返回 **400 `INVALID_QUOTA_VALUE`** |
| 跨站 admin token 隔离 | 11/11 使用其它站 admin token 访问本站管理接口全部 **403** |
| 开发者 API 开关隔离 | `developerApi=true` 仅 `search` / `translate` 两站，其余 9 站全部 `false` |
| `/api/bootstrap` 下发 `siteManifest` | 11/11 返回对应本站 `siteId` 的完整 Manifest 声明 |
| P2 浸泡时钟与一致性 | 11/11 `cleanSince` 保持原值未重置（仍在 2027-01-01 20:22–20:48 起算，预计 2027-01-08 20:22–20:48 满 7 天），`allConsistent` 未因升级报错 |

### 视频站成本护栏线上 `preview` 专项实测（全部走内存试算，正式库 `revision` 保持 1 未变、`vid_s59` 仍为 ¥59）
1. `forceOverride: true` 不传 `overrideReason` → **400 `OVERRIDE_REASON_REQUIRED`**。
2. `vid_s59` 改 ¥8（不传 `forceOverride`）→ **400 `MARGIN_GUARD_BLOCKED`**，报错信息明确写出：
   `售价 ¥8 低于预估最坏成本 ¥23.21（视频秒池按池内最高可抵扣模型每秒成本上限估算）`（证明千倍低估 bug 已在线上彻底消除）。
3. `replace: true` 整份导入 ¥8 亏本配置 → **400 `MARGIN_GUARD_BLOCKED`**（`replace` 绕过已堵死）。

## 四、回滚方式（如后续需要秒级回滚）

备份位于 `/www/backup/studio-p0-manifest-20270102-020542/<folder>/`：
1. 解压 `old-dist-and-server-dist.tar.gz` 覆盖回 `/opt/<folder>/` 的 `dist` 与 `server-dist`；
2. 在该目录执行 `docker compose build <svc> && docker compose up -d --no-deps <svc>`（本批零 DDL，旧代码 `2fcb457` 与当前 `user_version=7` 完全兼容，不需要回滚数据库）；
3. 用 `/healthz` 确认 `build` 回到 `2fcb457...`。

## 五、线上运营需注意的接口契约变化

- `forceOverride: true` 现在强制要求非空字符串 `overrideReason`，否则返回 `OVERRIDE_REASON_REQUIRED`（运营后台如做补贴调整请填写理由）。
- 网页端扣积分若扣到 API 订阅池（`sub:`），现在会同步占用 5h/7d 窗口并在结算/退款时同步纠偏（符合 API 订阅产品契约）。
