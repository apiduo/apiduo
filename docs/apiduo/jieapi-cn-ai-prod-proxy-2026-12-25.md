# jieapi.cn 公网入口从 node-9（东京）迁到 ai-prod（香港）反代

> 2026-12-25 12:14–12:17 CST。与同日 tokenduo.cn 迁移（`tokenduo-cn-ai-prod-proxy-2026-12-25.md`）同一批变更：
> 入口前置从 node-9 换成 ai-prod（`154.40.45.22`），同时把 node-9 http 级的 ARTEX guard 在 ai-prod 上按 vhost 补回。
> 回滚：`python3 /root/aliyun_dns.py jieapi.cn set-a 64.81.112.2`（node-9 配置与证书原样保留）。

## 1. 背景与根因

- jieapi.cn 无备案，原链路：浏览器 → node-9（64.81.112.2，东京，TLS 终结）→ core-4（110.42.51.144:443，SNI 固定 `chatfire.cn`、`Host: jieapi.cn`）→ 127.0.0.1:3000。
- 用户反馈「回国网络好点」；实测（2026-12-25 12:14 CST）：

| 路径 | 实测 |
|---|---|
| jump（香港 47.238.246.16）→ node-9 公网 jieapi.cn `/api/status` | conn 0.051 s / tls 0.107 s / total **0.267–0.584 s** |
| node-9 本机 → core-4（`SNI=chatfire.cn`, `Host: jieapi.cn`） | conn 0.11 s / **tls 0.98–1.00 s** / total **1.19–1.56 s**（TLS 握手 ~1 s） |
| jump → ai-prod 新链路 `/api/status` | conn 0.005 s / tls 0.038 s / total **0.139–0.142 s** |
| ai-prod 本机经新 nginx `/api/status` | **0.131–0.137 s**（30/30 成功），`rt=0.09–0.10` |

- 结论：node-9→core-4 的跨境 TLS 握手接近 1 s，是 jieapi.cn 体感慢的主因；迁到 ai-prod 后稳定 0.14 s 级。

## 2. 变更

### 2.1 ai-prod

1. **证书**：`acme.sh --issue --server letsencrypt --dns dns_ali -d jieapi.cn --keylength ec-256`（首次 finalize 遇 LE 临时失败，重试成功）；`--install-cert --ecc` 到 `/www/server/panel/vhost/cert/jieapi.cn/{fullchain,privkey}.pem`，reloadcmd `/www/server/nginx/sbin/nginx -s reload`。新证书 CN=jieapi.cn，Let's Encrypt YE1，2026-12-25 → 2027-03-25，下次续期 2027-02-23（acme.sh `--cron` 每 6 h 已在 root crontab）。
2. **TLS ticket key**：`/www/server/panel/vhost/nginx/jieapi.cn-ticket.key`（`openssl rand 80`，600）。
3. **nginx vhost**：
   - `jieapi.cn.conf`（80）：ACME webroot `/www/wwwroot/acme` + 301；原样迁移 node-9 的 deny 名单（ARTEX operator 4 IP + probe-18 18 IP）。
   - `jieapi.cn-ssl.conf`（443）：TLS 终结（TLS1.2/1.3、X25519、AEAD 套件、`shared:JIEAPI_CN_TLS`、ticket key、`http2 on`、`ssl_buffer_size 16k`）；`upstream jieapi_cn_core_4`（`110.42.51.144:443` keepalive 32）；`proxy_ssl_name chatfire.cn`、`proxy_ssl_verify off`、`Host: jieapi.cn`、`X-Real-IP`/`X-Forwarded-*`、WebSocket 透传、`proxy_buffering off`、`proxy_request_buffering off`、`proxy_hide_header Alt-Svc`、connect 10s / read+send 3600s；`client_max_body_size 200m`；`access_log /www/wwwlogs/jieapi.cn.log jieapi_cn_perf buffer=64k flush=5s`（带 `rt=`）；`access_by_lua_file /www/server/nginx/lib/lua/artex_guard.lua;`。出口 IP 即 `154.40.45.22`，无需 `proxy_bind`。
   - `nginx -t` 通过后 `nginx -s reload`。
4. **ARTEX guard 复制**：node-9 原在 http 级挂 `access_by_lua_file /www/server/nginx/lib/lua/artex_guard.lua`（全局，覆盖 jieapi.cn 与 tokenduo.cn，历史拦截 91 次，最近 2026-12-24 05:44，`/www/wwwlogs/artex-block.log`）。ai-prod 有 lua 模块（`--add-module=lua_nginx_module` + `lua_package_path` 已有）；复制同一份脚本到 `/www/server/nginx/lib/lua/artex_guard.lua`（md5 `8a2eeb57ce0b0130132801357010d8aa` 与 node-9 一致），在 ai-prod 的 `jieapi.cn-ssl.conf` 与 `tokenduo.cn-ssl.conf` 的 server 块内各加一行；`/www/wwwlogs/artex-block.log` 预建为 `www:www`（worker 用户 www）。
5. **DNS 工具**：新增通用 `/root/aliyun_dns.py <domain> list|set-a <ip>`（600，密钥只从 `/root/.acme.sh/account.conf` 读，不落盘不回显）。

### 2.2 core-4（真实 IP 还原，1 行）

- `jieapi.cn` vhost 走 `extension/jieapi.cn/00-realip.conf`（`real_ip_header X-Real-IP` + `set_real_ip_from` 只信任 node-9 IP）。前置换成 ai-prod 后必须信任 `154.40.45.22`，否则 access log / `allow_ips` / 风控只看到代理 IP。
- 已在 `00-realip.conf` 末尾追加 `set_real_ip_from 154.40.45.22;`（备份 `00-realip.conf.bak-add-aiprod-20261225`），`nginx -t` + `nginx -s reload`（无中断）。原 `64.81.112.2` / `64.81.112.228` 保留（回滚 + DNS TTL 过渡期由 node-9 进量的请求仍能还原）。
- tokenduo.cn 的 core-4 vhost 原本没有 realip 配置（node-9 时期即记代理 IP），本次未动。
- core-4 应用/容器/数据库零改动。

### 2.3 DNS

- 阿里云 `jieapi.cn @ A 64.81.112.2 → 154.40.45.22`（TTL 600，record `2058091483181606912`）；其余记录未动：`*` → 110.42.51.144、`www` → 103.207.68.201、`ali` → 47.101.71.16、`api/alias` 等。

## 3. 验证（12:15–12:17 CST）

- 预验证（`--resolve jieapi.cn:443:154.40.45.22`）：`/api/status` 200（`surface=full`、`version=0.0.408`）、`/` 200（4839 B）、`/static/js/index.784b1b3c55.js` 200（231,680 B）、80 → 301、HSTS 等安全头透传。
- Guard：`POST /v1/chat/completions` 普通 body → 401（过 guard 达应用）；带 `ARTEX_DATA` / `authorized penetration testing` → **403 `content_blocked`**，`artex-block.log` 记 `jieapi.cn /v1/chat/completions artex_data`；tokenduo.cn 同样 403 并记日志。
- 真实 IP：从 jump 经 ai-prod 发探针，core-4 `jieapi.cn.log` 记为 `47.238.246.16`（jump 公网 IP），证明 `set_real_ip_from 154.40.45.22` 生效。
- DNS 切换后：223.5.5.5 / 119.29.29.29 / 8.8.8.8 / alidns DoH / dns.google DoH 均返回 `154.40.45.22`（jump 本机 resolver 在 TTL 600 内仍走旧缓存 → node-9，旧链路继续可用）。
- 公网/直测 ai-prod：TLS1.3 `TLS_AES_256_GCM_SHA384`、X25519、HTTP/2，证书 `CN=jieapi.cn`、San 匹配、issuer Let's Encrypt YE1、有效期至 2027-03-25；jump→ai-prod `/api/status` 0.139–0.142 s；突发 20/20 200；ai-prod `jieapi.cn.error.log` 0 行。
- core-4：`jieapi.cn.log` 12:16 起持续落真实客户端 IP 的 200/401 请求；`jieapi.cn.error.log` 12:16 后无新增错误。
- 回归：ai-prod `/opt/apiduo-cn/preflight.sh` → `OK=44 WARN=0 FAIL=0`。
- 未做真实付费下单/带 key 的 `/v1` 推理调用（生产敏感）；由线上自然流量（12:16:44 起已见 `POST /v1/chat/completions 200` from `47.92.88.222`）确认转发正常。

## 4. 回滚

1. `python3 /root/aliyun_dns.py jieapi.cn set-a 64.81.112.2`（TTL 600；node-9 的 vhost/证书/续期 cron 都在）。
2. 可选清理 ai-prod：删 `jieapi.cn.conf`、`jieapi.cn-ssl.conf`、`jieapi.cn-ticket.key` 并 `nginx -s reload`；`acme.sh --remove -d jieapi.cn --ecc`。`artex_guard.lua` 与 `tokenduo.cn-ssl.conf` 里的 lua 行保留（tokenduo 仍需要）。
3. core-4 `extension/jieapi.cn/00-realip.conf` 的 `set_real_ip_from 154.40.45.22;` 可留（无该来源请求即无影响）或删除后 reload。
4. 本次无数据库/应用状态变更。

## 5. 备注

- node-9 的 `access.log` 长期未增长的原因已查明：node-9 nginx.conf 的 http 块有 `access_log off;`，jieapi.cn vhost 本身没写 `access_log`，因此 node-9 时期 jieapi.cn 访问日志实际未落盘（只有 core-4 侧日志 + artex-block.log）。迁到 ai-prod 后新增带 `rt=` 的独立访问日志。
- node-9 仍保留全局 `artex_guard.lua`（对其他仍在 node-9 的 vhost 继续生效），其 crontab 仍会为 jieapi.cn 续期旧证书（无害）。
- ai-prod 现承载 `tokenduo.cn` 与 `jieapi.cn` 两个反代 vhost，均带 `rt=` 日志；监控看 `/www/wwwlogs/{tokenduo.cn,jieapi.cn}.log` 的 `rt=` 与 `5xx`。
