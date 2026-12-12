# jieapi.com / jieapi.cn 升级 0.0.297 → 0.0.300

> 2026-12-11 21:09–21:21 CST。发布只含 3 个任务/转存修复，**无数据库迁移、无新增环境变量**。
> 两站均使用「备槽位接流 → 主槽位重建 → 回切」的滚动方式；core-1 窗口 5xx 只有上游 503，
> core-4 窗口 **0 条 5xx**。

## 0. 结论

| 站点 | 结果 | 停止耗时 | 重建到就绪 | 窗口 5xx |
|---|---|---|---|---|
| jieapi.com | 主备均 0.0.300，四域名 200 / 0.0.300 | 30 s | 3 s | 仅 503（上游饱和，常态） |
| jieapi.cn | 主槽位 0.0.300（备槽位升完停回），两域名 200 / 0.0.300 | 86 s | 2 s | **0** |

镜像 `ghcr.io/apiduo/apiduo:0.0.300`，digest `sha256:1d45e778…`；core-4 走
`ghcr.nju.edu.cn` 拉取后 digest 与官方一致再 retag。

## 1. 变更范围（3 个提交，8 文件 +102/−11）

| 提交 | 内容 |
|---|---|
| `7bdb89577` | 转存预算 10 s → 45 s，覆盖跨境下载（MPS COS 实测 13 s）；本地 worker 转存改独立协程，不占 8 槽吞吐 |
| `780b923ea` | 同步桥先转存再渲染，200 直接返回存储地址；后台轮询仍异步 |
| `67e696c3a` | 失败原因不再把「上游返回非 JSON（HTTP 403）」整段吞成 `HTML error page (HTTP 200)` |

`model/main.go` 无差异、`model/*.go` 无 gorm 字段变化、`.env.example` 无变化 ⇒ 无需预演迁移。

## 2. core-1（jieapi.com）

1. 21:09 备份：`/www/backup/jieapi-upgrade/rolling-300-20261211-210913/`（413 MB / 52 s）+ compose + 三份 nginx；
2. 拉 0.0.300，compose tag 更新，**先升备槽位**（3003）——因为本次无 schema 变更，新代码在旧库上安全；
3. 21:12:01 备槽位 0.0.300 就绪（3 s），nginx 四处切 3003（主站 upstream down、1% map、
   `aapi.cn`、`cn.jieapi.com`）；
4. 排空 90 s（近 120 行短请求落 3002 从 61 降到 0）；
5. `docker stop -t 240` 主槽位，**30 s** 退出；`up -d --no-deps apiduo` 重建，3 s 到 0.0.300；
6. 本地探针 200/200/200/401，回切 3002；对外四域名 200 / 0.0.300。
7. 窗口内 5xx：21:12–21:14 的 20 条 **503**（上游饱和，与升级无关），无 502/500。

## 3. core-4（jieapi.cn / chatfire.cn）

1. 21:14 备份：`/www/backup/jieapi-cn-upgrade/300-20261211-211414/`（760 MB / 63 s）+ 三份 nginx；
2. nju 拉镜像、digest 校验、retag；compose tag 更新；
3. 21:17:32 起备槽位 0.0.300（2 s），nginx 三处切 3002（`jieapi.cn` / `chatfire.cn` / `test.jieapi.cn`）；
4. 等 15 s 后 `docker stop -t 120` 主槽位，**86 s** 退出（等完长连接）；重建 2 s 到 0.0.300；
5. 本地探针通过后回切 3000；等旧 worker 退出（约 2 min）后优雅停备槽位，恢复原状态；
6. 窗口 21:17:30–21:21:20 内 `jieapi.cn` 与 `chatfire.cn` **0 条 5xx**。

## 4. 回滚

两站都保留 0.0.297 镜像：

```bash
# core-1
cd /www/docker/apiduo && sed -i 's#:0.0.300#:0.0.297#' docker-compose.yml && docker-compose up -d --no-deps apiduo
# core-4
cd /www/docker/apiduo-cn && sed -i 's#:0.0.300#:0.0.297#' docker-compose.yml && docker-compose up -d --no-deps apiduo
```

本次无迁移，回滚无数据约束。

## 5. 观察

- core-1 在 21:20 有一条 502（`/v1/chat/completions`，1.6 s），发生在回切 6 分钟后；同类 502 在
  21:05、21:10（升级前）也有，属上游偶发，与升级无关。
- core-1 回切后旧 worker 仍在约 20 s 内把少量长请求留在 3003，属 reload 的正常收尾；
  3003 已是新版本，不影响结果。
- 磁盘：core-1 84%（余 576 G，Langfuse 持续增长）；core-4 80%（余 186 G）。
