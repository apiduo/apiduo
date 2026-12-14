# jieapi.com / jieapi.cn 升级 0.0.300 → 0.0.302

> 2026-12-14 10:58–11:18 CST。0.0.302 = 0.0.301（20 项缺陷修复）+ 1 个定价搜索修复，
> **无数据库迁移、无新增环境变量**。两站滚动完成：jieapi.com 窗口内无部署相关 5xx，
> jieapi.cn 只有停机瞬间 2 条 502。

## 0. 结论

| 站点 | 版本 | 停主槽位 | 重建到就绪 | 窗口 5xx |
|---|---|---|---|---|
| jieapi.com | 主备均 0.0.302，四域名 200 / 0.0.302 | 89 s | 7 s | 仅上游 503（站点常态），无部署相关 502/500 |
| jieapi.cn | 主槽位 0.0.302（备槽升完停回），两域名 200 / 0.0.302 | 120 s（到超时） | 2 s | 2 条 502（11:15:03 停机瞬间），无其它 |

镜像 `ghcr.io/apiduo/apiduo:0.0.302`，digest `sha256:0d288f53…`。

## 1. 变更范围（0.0.300 → 0.0.302，118 文件 +6403/−1386）

- `c1efeb557`（0.0.301）修 20 项：本地异步图片预扣与资金来源、token 重算保留冻结倍率、
  失败任务先于用量结算返回、退款分段幂等、轮询按渠道与凭据分批（消除跨渠道串号）、
  广场 group 出站剥离、S3 缓存键纳入 Prefix 与预签名 TTL、前端若干健壮性修复。
- `dfecca59f`（0.0.302）定价页数字搜索不再整页报错；分享链接的搜索词不再被空状态覆盖。
- `fdb1e327b` 是 `[skip release]` 的部署脚本改动，不在镜像里。
- `model/main.go`、gorm 字段、`.env.example` 均无变化 ⇒ 无迁移、无需预演。

## 2. core-1（jieapi.com）

1. 10:58 备份：`/www/backup/jieapi-upgrade/rolling-302-20261214-105837/`（413 MB / 55 s）；
2. **首次执行时 compose 的 sed 模式沿用了上一版（只匹配 `:0.0.297`），tag 没改**，备槽位
   「Running」未重建；脚本在版本校验处退出，生产未受任何影响（主槽位仍 0.0.300、流量仍在 3002）。
   修正为按当前 tag 匹配后重跑；
3. 11:03:51 备槽位 0.0.302（3 s），nginx 四处切 3003；
4. 排空 30 s，`docker stop -t 240` **89 s**，重建 **7 s** 到 0.0.302；
5. 本地探针 200/200/200/401，回切 3002；四域名 200 / 0.0.302。
6. 窗口内 503 为上游饱和；11:04–11:05 的 3 条 502 与 10:31（升级前）同类，属上游偶发。

## 3. core-4（jieapi.cn / chatfire.cn）

1. 镜像获取：直连 GHCR 两次都卡在最后一层（download complete 后无进展）；
   nju 仍不同步。改为 **core-1 `docker save | gzip` → 经 jump `ssh` 管道 → core-4 `docker load`**，
   约 1 分钟完成，导入的 tag 为 `ghcr.io/apiduo/apiduo:0.0.302`；
2. 11:10 备份：`/www/backup/jieapi-cn-upgrade/302-20261214-111003/`（761 MB / 63 s）；
3. 11:12:45 备槽位 0.0.302（3 s），三处 nginx 切 3002；
4. 等 15 s 后 `docker stop -t 120`，**120 s 到超时**（有长请求），重建 **2 s**；
5. 回切 3000 后脚本在「等待旧 worker 退出」循环里因 `set -o pipefail` + `grep` 无匹配
   （退出码 1）提前退出，**备槽位没停**；手动 `docker stop` 停回，恢复原状态；
6. 窗口 5xx：11:15:03 两条 502（停机瞬间的旧连接），11:13–11:14 的 500 全部是上游渠道
   379/407 的 503「all accounts unavailable」；chatfire.cn 窗口 0 条。

## 4. 需要运营处理的上游故障（与本次升级无关）

`kimi-k3.1-pro` 的三个渠道 **654 / 266 / 520 全部返回 503「No available account」**，
重试耗尽后网关回 502：

- ClickHouse 里同类错误：**升级前（10:30–11:03）353 条，升级后 352 条**，故障早于升级；
- 11:16–11:18 每分钟 502 分别为 34 / 142 / 43 条，全部是 `/v1/chat/completions`；
- 影响面：该模型的调用方持续失败，需要补账号或临时下线该模型/渠道。

## 5. 回滚

两站保留 0.0.300 镜像；无迁移约束：

```bash
# core-1
cd /www/docker/apiduo && sed -i 's#:0.0.302#:0.0.300#' docker-compose.yml && docker-compose up -d --no-deps apiduo
# core-4
cd /www/docker/apiduo-cn && sed -i 's#:0.0.302#:0.0.300#' docker-compose.yml && docker-compose up -d --no-deps apiduo
```

## 6. 两个流程教训

1. **升级脚本不要硬编码上一版的 tag**：`sed` 模式必须匹配当前 compose 里的实际版本，
   并在改完后 `grep` 断言。本次 core-1 因此空转了一次（无影响）。
2. **`set -euo pipefail` 与 `grep -c` 组合会提前退出**：`n=$(ps ... | grep "shutting down" | wc -l)`
   在无匹配时管道返回 1，整个脚本静默退出。应写成 `| grep ... || true` 或在赋值后 `|| n=0`。
   core-4 的备槽位因此没被自动停止。
