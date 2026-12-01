# 代理信任与客户端 IP（TRUSTED_PROXIES）

> 适用于所有 apiduo 部署。本文只讲判据、流程与反面案例；**各站的具体取值写在各自部署档**，
> 取值随拓扑变化，不能跨站照抄。配置语义见 `docs/authentication.md`「可信代理与 IP 限流」。

## 一、它回答的不是「谁可信」

`TRUSTED_PROXIES` 的语义是：**哪些直连对端有资格代表客户端声明来源地址**。

由此得到唯一正确的取值原则——恰好等于「代理链上每一跳的地址集合」：

| 偏差 | 后果 |
|---|---|
| 少写一跳 | 该跳被当成客户端，`ClientIP()` 塌缩成代理地址 |
| 多写一个 | 多一条伪造通道，谁能从该地址发包谁就能自称任意 IP |
| 写 `0.0.0.0/0` | 信任集合覆盖全体，等价于「客户端说了算」 |

令牌的 `allow_ips`、按 IP 的限流、审计日志、登录风控，全部依赖 `c.ClientIP()` 这一个值。

## 二、取值链路（gin v1.9.1，`context.go` / `gin.go`）

1. `remoteIP = c.RemoteIP()`：TCP 直连对端，**与请求头无关**。
2. 若 `remoteIP` 命中信任集合，才去读 `RemoteIPHeaders`（默认先 `X-Forwarded-For`，再 `X-Real-IP`）。
3. XFF 按逗号切分，**从右往左**返回第一个不在信任集合里的地址；若全部可信，直接返回最左一项。

第 3 步是全部风险的来源：`0.0.0.0/0` 让「第一个不可信地址」不存在，退化成正序取首元素，
而首元素完全由客户端写入。反向代理的 `$proxy_add_x_forwarded_for` 语义是「客户端自带的 XFF + 真实地址」，
所以伪造值天然在最左。

## 三、判定流程

### 第 1 步：确定谁在直连应用

容器部署时，这取决于端口映射方式，而不是 nginx 写在哪：

```bash
# 容器内看到的对端（bridge 网络会显示网桥网关）
pid=$(docker inspect -f '{{.State.Pid}}' <容器名>)
nsenter -t $pid -n timeout 8 tcpdump -i any -c 6 -nn 'tcp and dst port <容器端口>'

# 没有 tcpdump 时的替代：部署侧探针
bash preflight.sh --proxy-peer
```

### 第 2 步：按拓扑定值

| 拓扑 | 对端 | 正确值 |
|---|---|---|
| nginx 与应用同机、端口绑 `127.0.0.1`、bridge 网络 | 网桥网关（如 `192.168.144.1`） | 该网关 `/32` |
| 应用用 `--network host` | `127.0.0.1` | `127.0.0.1/32` |
| 反代在另一台内网机 | 该机内网地址 | 该地址 `/32` |
| 客户端直连、没有反代 | 客户端自身 | `none` |
| 前面还有七层代理/CDN | 仍是对端地址，但**必须先做源站 real_ip 还原**（见第五节） | 见第五节 |

**不要用网段代替 `/32`**：同一 docker 网络里的其他容器可以直接访问应用端口（已在 apps 上抓到
`192.168.144.2 → .4:3000` 的真实连接），写成 `/24` 等于把它们一起变成可信代理。

### 第 3 步：验证三连

用一个临时配了 `allow_ips` 的令牌：

1. 非白名单 IP 裸调 `/v1/models` → 403
2. 非白名单 IP + `X-Forwarded-For: <白名单IP>` → **仍 403**
3. 白名单 IP 正常调用 → 200

第 2 条是唯一能证明收口有效的一条；只测第 3 条会把「全放行」误判成「已修好」。

## 四、五类错误取值与症状

| 取值 | 症状 | 原因 |
|---|---|---|
| `0.0.0.0/0,::/0` | 白名单可从任意 IP 绕过 | 信任全集，取 XFF 首元素 |
| `127.0.0.1/32`（bridge 网络） | ClientIP 恒为网桥网关；白名单全拒、限流失真 | 回环不是对端 |
| `192.168.x.0/24` 及更宽 | 同网络容器可伪造 | 可信面覆盖了容器段 |
| `none` | 真实 IP 全丢，ClientIP 恒为对端 | 不采信任何转发头 |
| 未设置（默认私网） | 公网侧安全；**同私网/同 docker 网络可伪造** | 默认信任 RFC1918 |

默认值不是错误配置：nginx 用 `$proxy_add_x_forwarded_for` 把真实地址追加在末尾，gin 从右往左
遇到第一个不可信的公网地址就停下，伪造前缀被忽略（`middleware/trusted_proxies_test.go` 的
`...StopsAtPublicClientInForwardedChain` 锁的正是这个行为）。风险只在「谁能从私网直连应用」。

## 五、前置代理 / CDN：最容易漏的一步

站点前面多一层七层代理时，**两侧都要配**，缺一不可：

```nginx
# 代理侧（边缘）：把真实客户端带下去
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

# 源站侧（必须）：把边缘当成可信代理，还原 $remote_addr
set_real_ip_from <边缘IP>;
real_ip_header    X-Forwarded-For;
real_ip_recursive on;
```

只配代理侧、不配源站侧时：源站 nginx 的 `$remote_addr` 仍是边缘地址，它再追加一次，
apiduo 从右往左遇到的第一个「不可信地址」就是边缘 IP ⇒ **所有客户的 ClientIP 全部相同**。
此时白名单的表现取决于配置：没写这个 IP 就全员 403，写了它就全员放行。

判据很直接：访问日志里 `$remote_addr` 的分布出现**单一外部 IP 占绝大多数**，就是这一步漏了。

```bash
# 每天 top 来源，正常站点应是长尾；若一个外部 IP 占九成，必是缺 real_ip
grep -F "$(date +%d/%b/%Y)" /www/wwwlogs/<站点>.log | awk '{print $1}' | sort | uniq -c | sort -rn | head
```

### 案例：jieapi.cn（2026-12-01）

入站改为经 `64.81.112.31`（东京，七层反代）转发后，源站 core-4 的
`set_real_ip_from` 计数为 **0**，当日 49,233 次请求的 `$remote_addr` 全部记成该地址，
`ClientIP()` 随之为同一值。两张证书可佐证是两套 nginx：边缘 `notBefore=Dec 1 00:57:36`，
源站 `notBefore=Oct 16 10:51:24`。

修复：源站 nginx 增加 `set_real_ip_from 64.81.112.31;` + `real_ip_header X-Forwarded-For;` +
`real_ip_recursive on;`，`nginx -t && nginx -s reload` 后看访问日志的 `$remote_addr` 是否变成真实客户端。
**若字符不变，说明边缘回源没带 XFF**（四层转发或代理侧未设头），此时 `real_ip` 无从还原，
只能改边缘（补头或启用 PROXY protocol），或在白名单里接受「一个 IP 代表全部终端」。

## 六、变更纪律

1. **先备份**：`cp -a` 配置或 env，文件名带日期。
2. **两阶段**：能不停机就先改代理侧（覆盖式 XFF），再排窗口收口 env。
3. **改 env 必须重建容器**，`docker restart` 不重读 env；compose 用 `up -d --force-recreate`。
4. **网段重建后复核**：docker 网络删除重建可能重算 subnet，写死的网桥网关就失效了。
   重建网络或迁移宿主后，重跑第三节第 1 步。
5. **改完跑验证三连**，并把期望值写进部署脚本的自检（`deploy/newapi-bff/deploy.sh` 的
   `check_proxy_trust` 是参考实现）。

## 七、各站现状（2026-12-01）

| 站点 | 容器 | 直连对端 | 当前值 | 结论 |
|---|---|---|---|---|
| jieapi.com（core-1） | `jieapi-apiduo` | docker 网关 | 未设置 | 公网侧已实测安全（伪造 XFF / X-Real-IP 均 403）；私网侧仍可伪造 |
| jieapi.cn（core-4） | `jieapi-cn-apiduo` | `192.168.16.1` | 未设置 | **故障中**：入站经 64.81.112.31 后 ClientIP 全塌缩，需先补源站 real_ip |
| newapi-bff（apps） | `apiduo-canary` | `192.168.144.1` | `0.0.0.0/0,::/0` | **漏洞态**：白名单可按任意 IP 伪造；应收口为 `/32` |
| apiduo.cn（ai-prod） | `apiduo-cn` | 需用 `preflight.sh --proxy-peer` 采 | 未设置 | 端口绑回环挡住公网侧；私网侧残留 |

## 八、边界

- **四层转发不适用 real_ip**：边缘只做 TCP 转发时不产生 XFF，只能用 PROXY protocol
  （nginx `listen ... proxy_protocol` + 边缘 `proxy_protocol on`），或改造成七层。
- **IPv6 要单独看**：`::/0` 不是 `0.0.0.0/0` 的等价写法，容器常常没有 v6 入口，写了只是纸面授权。
- **多级代理**：信任集合必须覆盖每一跳，少一跳即塌缩，多一跳即多一条伪造通道。
- **宿主机即信任边界**：收口到 `/32` 只挡住「公网伪造」，挡不住宿主机进程和同网络的其它容器。
  端口只绑 `127.0.0.1` 与网络隔离，和本文是两件必须同时成立的事。

## 九、相关代码与文档

- 实现：`common/trusted_proxies.go`（三态解析与默认值）、`middleware/trusted_proxies.go`（启动告警与
  「令牌钉了 IP 但默认全信任私网」的检测）、`middleware/auth.go`（令牌 IP 校验点）
- 行为锁定：`middleware/trusted_proxies_test.go`、`model/user_access_token_ip_test.go`
- 配置语义：`docs/authentication.md`「可信代理与 IP 限流」
- 站点取值：`deploy/newapi-bff/README.md`、`deploy/prod/README.md`（apiduo.cn）、`deploy/jieapi-cn/README.md`
