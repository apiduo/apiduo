# tokenduo.cn 公网入口从 node-9（东京）迁到 ai-prod（香港）反代

> 2026-12-25 12:08–12:12 CST。纯入口/基础设施变更，不改代码、不改 core-4 应用与数据库。  
> 回滚：`python3 /root/tokenduo_dns.py set-a 64.81.112.2`（node-9 的 vhost 与证书原样保留）。

## 1. 背景与根因

- tokenduo.cn 无备案，core-4（110.42.51.144，宁波）不能直连；原方案是 node-9（64.81.112.2，东京）TLS 终结后回源 core-4（SNI 固定 `chatfire.cn` 绕备案过滤）。
- 用户反馈「日本有点慢」。实测（2026-12-25 12:07–12:08 CST）：

| 路径 | 实测 |
|---|---|
| node-9 → core-4（`SNI=chatfire.cn`, `Host: tokenduo.cn`） | 3 次里 2 次 TCP 建连 **7.29 s / 7.36 s**，1 次 0.10 s（建连重传） |
| jump（香港）→ node-9 公网 `/api/status` | conn 0.16 s / tls 0.22 s / total **0.35 s**（`--resolve` 直测 0.26–0.27 s） |
| ai-prod（香港 154.40.45.22）→ core-4 直测 | conn 0.064–0.085 s / total **0.21–0.27 s** |
| jump → ai-prod 新链路 `/api/status` | conn 0.005 s / tls 0.037 s / total **0.135–0.139 s** |
| ai-prod 本机经新 nginx `/api/status` | **0.132–0.134 s**（30/30 成功），`rt=0.093–0.096` |

- 结论：node-9→core-4 跨境链路有建连级抖动（7 s 级），且 ai-prod 在香港、到 core-4 稳定；复用 apiduo.cn 同机做前置反代即可，应用与数据零改动。

## 2. 变更（全部在 ai-prod，经 `ssh jump 'j sh ai-prod ...'`）

1. **证书**：`acme.sh --issue --server letsencrypt --dns dns_ali -d tokenduo.cn --keylength ec-256`（复用 `/root/.acme.sh/account.conf` 的 `SAVED_Ali_Key/Secret`，DNS-01），`--install-cert --ecc` 到 `/www/server/panel/vhost/cert/tokenduo.cn/{fullchain,privkey}.pem`，reloadcmd `/www/server/nginx/sbin/nginx -s reload`。新证书 CN=tokenduo.cn，Let's Encrypt YE1，2026-12-25 → 2027-03-25，下次续期 2027-02-23（acme.sh `--cron` 已在 root crontab）。core-4 原证书保留。
2. **TLS ticket key**：`/www/server/panel/vhost/nginx/tokenduo.cn-ticket.key`（`openssl rand 80`，600）。
3. **nginx vhost**（ai-prod `/www/server/panel/vhost/nginx/`）：
   - `tokenduo.cn.conf`：80，ACME webroot `/www/wwwroot/acme` + 301 → https。
   - `tokenduo.cn-ssl.conf`：443 TLS 终结（TLS1.2/1.3、X25519、AEAD 套件、`shared:TOKENDUO_TLS`、ticket key、`http2 on`）；`upstream tokenduo_core_4`（`110.42.51.144:443` keepalive 32）；`proxy_ssl_name chatfire.cn`（绕备案 SNI 过滤）、`proxy_ssl_verify off`、`Host: tokenduo.cn`、`X-Forwarded-For/Proto/Host`、WebSocket 透传、`proxy_buffering off`、超时 3600 s；出口即 154.40.45.22，不需要 `proxy_bind`。访问日志 `/www/wwwlogs/tokenduo.cn.log`（格式 `tokenduo_cn_perf`，带 `rt=`）。
   - `nginx -t` 通过后 `nginx -s reload`（原有 3 条 deprecation/conflicting-name warn 与改前一致）。
4. **DNS**：阿里云 `tokenduo.cn @ A 64.81.112.2 → 154.40.45.22`（TTL 600，record `2135577870922813440`），通过 ai-prod 上临时脚本 `/root/tokenduo_dns.py`（AliDNS RPC 签名，密钥只从 account.conf 读、不落盘不回显）调 `UpdateDomainRecord`。
5. **未改**：core-4（数据/应用/nginx/证书全部不动）、node-9（vhost/证书/续期保留作回滚）、应用 env。

## 3. 验证（12:09–12:12 CST）

- DNS：223.5.5.5 / 119.29.29.29 / 8.8.8.8 / dns.google DoH 均解析 `154.40.45.22`（alidns DoH 首次读到缓存旧值，TTL 过后一致）。
- 公网 TLS：`Connected to tokenduo.cn (154.40.45.22) port 443`，TLS1.3 / `TLS_AES_256_GCM_SHA384` / HTTP/2，证书 `CN=tokenduo.cn` SAN 匹配、issuer Let's Encrypt YE1、有效期至 2027-03-25。
- 业务：`/api/status` → `surface=coding`、`coding_public_origin=https://tokenduo.cn`、`coding_plan_enabled=true`、`version=0.0.408`；`/` 200（4839 B）、`/coding-plan` 200、`/static/js/index.784b1b3c55.js` 200（231,680 B）；`http://` 80 → 301；带 `Origin: https://tokenduo.cn` 的 `POST /api/user/login` 返回正常业务错误（Origin 校验通过，非 403）；安全头（HSTS/X-Frame-Options/nosniff）透传。
- 稳定性：ai-prod 本机突发 30/30 200；jump 公网突发 20/20 200；ai-prod `tokenduo.cn.error.log` 0 行；core-4 日志大量 `154.40.45.22 ... 200`。
- ACME 备用路径：ai-prod 80 端口 `/.well-known/acme-challenge/` 实测 200（放临时文件、取回后已删）。
- 回归：ai-prod `/opt/apiduo-cn/preflight.sh` → `OK=44 WARN=0 FAIL=0`。
- 客户端 IP：core-4 访问日志与 GIN 日志记 `154.40.45.22`，与改造前记 `64.81.112.228` 行为一致（真实客户端 IP 保留在 `X-Forwarded-For`，应用侧未采信）；如需让应用看到真实 IP，需在 core-4 `TRUSTED_PROXIES` 里信任 154.40.45.22 与 64.81.112.228，属另一独立变更，本次未动。

## 4. 回滚

1. `python3 /root/tokenduo_dns.py set-a 64.81.112.2`（等 TTL 600 或按需刷新本地缓存）→ 回到 node-9 前置（配置与证书都在，cron 续期照常）。
2. 可选清理 ai-prod：`rm /www/server/panel/vhost/nginx/tokenduo.cn.conf /www/server/panel/vhost/nginx/tokenduo.cn-ssl.conf /www/server/panel/vhost/nginx/tokenduo.cn-ticket.key && /www/server/nginx/sbin/nginx -s reload`；acme.sh 侧 `./acme.sh --remove -d tokenduo.cn --ecc`。
3. 本次无数据库/应用状态变更，无需数据恢复。

## 5. 备注

- node-9 虽不再接新流量，其 acme.sh cron 仍会为 tokenduo.cn 续期（无成本）；如需彻底停用可注释其 crontab。
- 后续监控看 ai-prod `/www/wwwlogs/tokenduo.cn.log` 的 `rt=` 与 `5xx`，core-4 看 `154.40.45.22` 来源的状态码。
- **补充（12:16，随 jieapi.cn 迁移一并处理）**：node-9 原在 http 级挂 `access_by_lua_file artex_guard.lua`（POST/PUT/PATCH JSON 命中 ARTEX 提示词 marker 返回 403 `content_blocked`），tokenduo 迁到 ai-prod 后失去该保护。已将同一份脚本（md5 `8a2eeb57…`）复制到 ai-prod `/www/server/nginx/lib/lua/artex_guard.lua`，在 ai-prod `tokenduo.cn-ssl.conf` server 块内加 `access_by_lua_file`，marker POST 实测 403 并记 `/www/wwwlogs/artex-block.log`。详见 `jieapi-cn-ai-prod-proxy-2026-12-25.md`。
- 另：core-4 的 tokenduo.cn vhost 无 realip 配置（node-9 时期即记代理 IP `64.81.112.228`，现记 `154.40.45.22`），本次未改动该行为。
