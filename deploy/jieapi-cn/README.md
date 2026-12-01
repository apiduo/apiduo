# jieapi.cn 主站（core-4，apiduo 单节点）

2026-11-24 08:32 升级到 `0.0.226`。升级前是 `0.0.121`（2026-02 起未动），
本轮跨 225 个提交 / 106 个版本。复盘见 `docs/apiduo/jieapi-cn-upgrade-0.0.226-2026-11-24.md`。

## 现状

| 项 | 值 |
|---|---|
| 主机 | `core-4` @ 110.42.51.129，125 GB RAM / 902 GB 盘 |
| 入口 | nginx `server_name jieapi.cn` → `http://127.0.0.1:3000`，**单上游，无备节点**；2026-12-01 起前置七层反代 `64.81.112.31`（东京） |
| 容器 | `jieapi-cn-apiduo`，compose 项目 `apiduo-cn`（目录名），`restart=always` |
| 数据 | MySQL `jieapi-master-cn`（宿主 `127.0.0.1:3306`）、Redis db8（宿主 `6379`）、CH `new_api_logs`（容器 `clickhouse`） |
| 规模 | 1887 用户 / 41 张实表 / CH 2350 万行 / 峰值约 3400 请求每小时 |

## 升级步骤（单节点，有秒级中断）

```bash
cd /www/docker/apiduo-cn
# 1) 备份
TS=$(date +%Y%m%d-%H%M%S); D=/www/backup/jieapi-cn-upgrade/pre-$TS; mkdir -p $D
mysqldump ... jieapi-master-cn | gzip > $D/mysql.sql.gz
cp docker-compose.yml app.env langfuse.env $D/
cp /www/server/panel/vhost/nginx/jieapi.cn.conf $D/
# 2) 镜像（GHCR 直连很慢，用国内代理后核对 digest）
docker pull ghcr.nju.edu.cn/apiduo/apiduo:<tag>
docker tag  ghcr.nju.edu.cn/apiduo/apiduo:<tag> ghcr.io/apiduo/apiduo:<tag>
#    digest 必须与官方一致：core-1 上 docker inspect ghcr.io/apiduo/apiduo:<tag>
# 3) 切换
sed -i 's#apiduo:[0-9.]*#apiduo:<tag>#' docker-compose.yml
docker-compose config -q && docker-compose up -d apiduo
curl -s http://127.0.0.1:3000/api/status | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['version'])"
```

**第 4 步：入站真实 IP 还原（一次性，与本次升级一起做）。** 源站不加 `real_ip`，`$remote_addr`
与 `ClientIP()` 会恒为反代地址，令牌 `allow_ips` 失真。这一步在**仓库侧**执行，脚本经
`bash -s` 送进 core-4：

```bash
ssh jump "ssh core-4 bash -s -- 64.81.112.31" < apply-real-ip.sh
```

脚本幂等（已存在则只 reload），末尾会自动打印 reload 后最近 10 条请求的来源地址：
应是长尾分布；若仍是 `64.81.112.31`，说明边缘回源没带 `X-Forwarded-For`，
`real_ip` 无从还原，需改边缘或启用 PROXY protocol。通用判据见 `docs/apiduo/proxy-trust.md`。

## 四个坑

1. **旧容器不是 compose 起的**。2026-11-24 之前 `jieapi-cn-apiduo` 由 `docker run` 创建（无
   `com.docker.compose.*` 标签），直接 `docker-compose up -d` 会报
   `Conflict. The container name "/jieapi-cn-apiduo" is already in use`。必须先 `stop` + `rm`。
   现在容器已归 compose 管理，后续可直接 `up -d`。
2. **GHCR 直连拉不动**：本机到 ghcr.io 的 blob 只有约 200 KB/s，420 s 也拉不完 250 MB；
   `ghcr.nju.edu.cn` 秒级完成。装完务必比对 digest，镜像源只当传输通道。
3. **单节点没有 failover**：nginx 只有一个上游，重建期间 POST 必然 502（nginx 不对非幂等请求重试）。
   实测 0.0.121→0.0.226 的重建窗口 6.0 s、22 条 502。要零 502 只能先在 upstream 里把
   `127.0.0.1:3000` 标 `down` —— 但那样整站就没有后端了，等于换一种 502。**这个站没有零停机方案**。
4. **迁移只在 master 跑**：`NODE_TYPE=slave` 时 `InitDB()` 直接 return，预演用 slave 起永远看不到 AutoMigrate。
   预演必须 `NODE_TYPE=master`，且 `SQL_DSN`/`LOG_SQL_DSN`/`REDIS_CONN_STRING` 三处全部指向副本。

## 注意事项

- 容器端口仍是 `0.0.0.0:3000:3000`，应用可被公网直连，绕过 nginx 的 TLS/限流/RealIP。要收口就改
  `127.0.0.1:3000:3000`，需要一次重启。
- `SESSION_COOKIE_SECURE`、`TRUSTED_PROXIES` 均未设置，启动时各有告警，与 jieapi.com 同口径。
- **入站加七层反代后，源站必须还原真实 IP**。2026-12-01 入站改为经 `64.81.112.31`（东京，七层）
  转发，本机 `set_real_ip_from` 计数为 0，当天 49,233 次请求的 `$remote_addr` 全部记成该地址，
  `ClientIP()` 随之塌缩，令牌 `allow_ips` 与按 IP 的限流一起失真。修法：源站 nginx 加
  `set_real_ip_from 64.81.112.31;` + `real_ip_header X-Forwarded-For;` + `real_ip_recursive on;`，
  reload 后看访问日志的 `$remote_addr` 是否恢复成长尾分布；若不变说明边缘回源没带 XFF。
  通用判据与案例见 `docs/apiduo/proxy-trust.md` 第五节。
- 主机同时持有 `110.42.51.144`（eth0 主地址）与 `110.42.51.129`（secondary alias），
  白名单里两种地址都可能被用到。
- 出账：master 每天 00:10–06:00 对上一自然月出账，可用
  `POST /api/billing/issue?period=YYYY-MM` 手动补跑（管理员 + master）。
