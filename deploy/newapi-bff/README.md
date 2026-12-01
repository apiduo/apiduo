# newapi-bff.oneapis.cn（apps，apiduo canary）

2026-11-24 08:57 升级到 `0.0.226`（此前 `0.0.187`）。复盘见
`docs/apiduo/newapi-bff-upgrade-0.0.226-2026-11-24.md`。

## 现状

| 项 | 值 |
|---|---|
| 主机 | `apps` = 154.40.45.22（96C/126G/902G，宝塔 nginx 1.30.4） |
| 入场 | 本机只能经 jump 跳：`ssh jump` 后 `ssh apps`，脚本用 `ssh jump 'ssh apps bash -s' < script.sh` |
| 域名 | `newapi-bff.oneapis.cn`（BFF/控制台）、`workbuddy.oneapis.cn`（客户 API，`location /v1`） |
| 容器 | `apiduo-canary`，`127.0.0.1:3002:3000`，`restart=always`，**非 compose** |
| 目录 | `/www/docker/apiduo-canary/`（`apiduo.env`、`deploy.sh`、`data/`、`logs/`） |
| 数据 | MySQL `newapi-for-bff`（宿主 `host.docker.internal:3306`）、CH 容器 `newapi-for-bff-clickhouse`、Redis db0、Langfuse `https://langfuse.apiduo.cn` |
| 旁路 | `/api/user/token` → 3001（`newapi-legacy-bridge`，rc.40）；`/api/verify` 为「源 IP + UA」映射，默认走 3002 |
| 代理信任 | `apiduo.env` 里 `TRUSTED_PROXIES` **必须是 `192.168.144.1/32`**；现网仍为 `0.0.0.0/0,::/0`（漏洞态，见下节） |

## 升级步骤（无感滚动，2026-11-25 起）

`deploy.sh` 默认就是双槽位滚动：新版本先起在 3006 接流，旧容器优雅退出、主槽位重建完再切回 3002。

```bash
# 1) 备份（dump 约 126 s，1.4 GB gz；tasks 单表 2 GB）
TS=$(date +%Y%m%d-%H%M%S); B=/www/backup/apiduo-upgrade-$TS; mkdir -p $B
mysqldump -uroot -p<pass> --single-transaction --quick --default-character-set=utf8mb4 \
  --skip-lock-tables newapi-for-bff | gzip -1 > $B/mysql.sql.gz
cp -a /www/docker/apiduo-canary/{apiduo.env,deploy.sh} $B/
cp -a /www/server/panel/vhost/nginx/{newapi-bff,workbuddy}.oneapis.cn.conf $B/

# 2) 镜像：apps 直连 GHCR 正常，digest 必须与官方一致
docker pull ghcr.io/apiduo/apiduo:<tag>
docker images --digests | grep apiduo        # 与 core-1 上同 tag 的 digest 比对

# 3) 滚动更新（脚本内部：起 3006 → 切 nginx → 排空 75s → 优雅停旧 → 重建 3002 → 切回 → 停 3006）
cd /www/docker/apiduo-canary && ./deploy.sh <tag>
curl -s http://127.0.0.1:3002/api/status | grep -o '"version":"[^"]*"'

# 4) 断言：看切换窗口的 access log 是否零 5xx，不要只看探针
grep -h "$(date +%d/%b/%Y)" /www/wwwlogs/newapi-bff.oneapis.cn.log | awk '$9 >= 500' | tail
```

应急/回滚：`./deploy.sh <旧 tag> --cold`（停旧再起，有秒级中断，旧镜像仍在本地）。
库是增量迁移，老版本可直接跑在迁移后的库上（已在 0.0.187 → 0.0.226 上实测）。

2026-11-25 实测 0.0.226 → 0.0.228：探针 653 轮双域名检查零失败；旧容器优雅停止约 100 s
（`-t 150`，容器内置 `SHUTDOWN_TIMEOUT_SECONDS=120`）。

## 五个坑

1. **迁移只在 master 上跑**（`model/main.go`：`if !common.IsMasterNode { … return nil }`）。
   预演容器设 `NODE_TYPE=slave` 会"正常启动但不迁移"，看起来通过、其实什么都没验。
   预演用 master + `UPDATE_TASK=false`（关异步任务轮询，避免真去轮询上游）。
2. **3003 被 `newapi-for-tasks` 占用**（2026-10-20 起）。滚动槽位固定用 3006，
   起之前先 `ss -lntp` 判空；就绪断言要比对 `/api/status` 的版本号，不能只看 200
   —— 别的 new-api 实例也返回 200 和 `v1.0.0-rc.40` 版本头。
3. **两个域名都要切**：`workbuddy.oneapis.cn` 的 `location ^~ /v1` 和 BFF 的
   `newapi_apiduo_pool`(`upstream`) 都指 3002，只切一个等于只搬了一半流量。
   `/api/verify` 通过 `map` 默认指向 `newapi_apiduo_pool`，会跟着一起走。
4. **nginx -s reload 是异步的**：切完等 2 s 再断言；deploy.sh 固定排空 75 s 再停旧容器，
   让 SSE / 图片生成这类长请求自然结束。
5. **容器日志不在 `docker logs` 里**：`--log-dir /app/logs` 把日志写文件，
   启动告警/迁移/慢 SQL 都要读 `/www/docker/apiduo-canary/logs/oneapi-*.log`。

## 代理信任与令牌 IP 白名单（TRUSTED_PROXIES）

通用判据、五类错误取值、前置代理场景与验证流程见 **`docs/apiduo/proxy-trust.md`**。
本节只记本站的取值依据和操作步骤。

### 本站取值：192.168.144.1/32

现网 `apiduo.env` 仍是 `TRUSTED_PROXIES=0.0.0.0/0,::/0`（信任所有来源），令牌 `allow_ips`
可被任意客户端用 `X-Forwarded-For` 伪造。取值由本站拓扑决定，改动前先复核：

| 项 | 2026-12-01 实测 | 复核命令 |
|---|---|---|
| nginx → 容器对端 | `192.168.144.1`（docker 网关） | `pid=$(docker inspect -f '{{.State.Pid}}' apiduo-canary); nsenter -t $pid -n timeout 8 tcpdump -i any -c 6 -nn 'tcp and dst port 3000'` |
| 容器网络 | `newapi-for-bff-net` = `192.168.144.0/20`，另有 clickhouse `.2`、legacy-bridge `.3` | `docker network inspect newapi-for-bff-net --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{println}}{{end}}'` |
| 前置 CDN | 无。两域名都直解析 `154.40.45.22`，`set_real_ip_from` 计数为 0 | `getent ahostsv4 workbuddy.oneapis.cn`；`nginx -T \| grep -c set_real_ip_from` |

- **不要写 `127.0.0.1/32`**：bridge 网络下回环不是对端，`ClientIP()` 会塌缩成网关地址，
  白名单全拒、限流按单 IP、审计 IP 全错。
- **不要写 `/24`**：clickhouse `.2` / legacy-bridge `.3` 能直连 3000（已抓到真实连接），
  写网段等于把它们也变成可信代理。
- **不要用 `none`**：ClientIP 恒为网关地址，真实 IP 全丢。

### 落地顺序：先 nginx，后 env

**第一步（零中断，先做）**：`/www/server/panel/vhost/nginx/workbuddy.oneapis.cn.conf` 的
`location ^~ /v1`（唯一走 apiduo 的 location，`^~ /` 走 8000）把追加改为覆盖：

```nginx
# 改前
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
# 改后：覆盖而不是追加，客户端无法再自行声明来源
proxy_set_header X-Forwarded-For $remote_addr;
```

`nginx -t && nginx -s reload` 即生效，不断连接。改完之后即使 env 仍是 `0.0.0.0/0`，XFF 只有一项
且由 nginx 写死，伪造进不来。代价是丢掉客户端自报的代理链 —— 本机没有 CDN，无实际损失；
**将来若在前面加 CDN，必须补 `set_real_ip_from` 并把这行改回 append。**

**第二步（根因）**：`apiduo.env` 改成 `192.168.144.1/32` 后，用 `./deploy.sh <tag>` 走默认滚动即可：
新槽位起在 3006 时就带着新值接流，旧槽位排空 75 s 后停掉，客户入口无中断（`--cold` 才会停服）。
两个槽位读同一份 `apiduo.env`，不需要额外操作。改完 `check_proxy_trust` 应打印 `代理信任 OK`。

**网关漂移**：`newapi-for-bff-net` 一旦删除重建，subnet 可能重算，`192.168.144.1` 不再成立。
重建网络或迁移宿主后，先跑上面的抓包复核，再决定是否改值；部署脚本会在末尾比对并告警。

### 验证三连（每次改完必跑）

在 `apiduo.env` 生效后，用一个临时配了 `allow_ips` 的令牌：

1. 非白名单 IP 裸调 `/v1/models` → 403 `access_denied`
2. 非白名单 IP + `X-Forwarded-For: <白名单IP>` → **仍 403**（这一条能过就说明没修好）
3. 白名单 IP 正常调 → 200

验完删除临时令牌。注意白名单只按换行分隔（`model/token.go` 的 `GetIpLimits`），
`1.1.1.1, 2.2.2.2` 这种写法会变成一条无法解析的 CIDR，结果是全部 403。
