# Token Plan 独立域名部署（形态 A / B）

本目录是 Coding Plan / Token Plan 独立门面的部署模板与运维手册。两种形态共用同一份镜像、同一套代码，域名都不写死在应用里：

| 形态 | 适用 | 门面判定 | 账号/数据 | 模板 |
|---|---|---|---|---|
| **A 独立实例** | 独立品牌、独立渠道/支付/库、独立故障边界 | 实例级 `APIDUO_SURFACE=coding` | 独立库/Redis/渠道/支付/账号池 | `a-standalone/` |
| **B 同实例双域名** | 共用主站账号、库、渠道、支付，只在第二个域名提供独立门面 | 按请求 Host 命中 `APIDUO_CODING_HOSTS` | 与主站同一套数据与账号 | `b-dual-host/` |

> 环境变量解析与校验在启动时 fail-fast（`common/apiduo_surface.go`、`common/session_cookie.go`），配置错误不会静默回退。
> 模板里的 `coding.example.com` / `main.example.com`、证书路径、数据库口令、镜像 tag 均为占位，上线前替换。

## 通用前置

1. **DNS 与 TLS**：域名 A/CNAME 指向入口机；用 acme.sh HTTP-01 或控制台证书，vhost 内保留 `/.well-known/acme-challenge/` 放行，TLS 1.2/1.3。
2. **端口只绑回环**：容器端口只暴露 `127.0.0.1:3000`（形态 A 模板已固定；形态 B 沿用主站现状），公网只能经 nginx 访问，否则客户端可自填 Host 头。
3. **透传 Host**：所有 vhost 必须 `proxy_set_header Host $host`，同时透传 `X-Real-IP` / `X-Forwarded-For` / `X-Forwarded-Proto` / `X-Forwarded-Host`；`location /` 关闭 `proxy_buffering`（SSE 流式必需），`/static/` 可开缓冲并长缓存。
4. **换域名零代码**：改 DNS/TLS、nginx `server_name`、相关 env、系统设置 `server_address` 与第三方后台回调登记即可。

---

## 形态 A：独立实例 + 独立域名

模板：`a-standalone/docker-compose.yml`、`a-standalone/app.env.example`、`a-standalone/nginx/coding.example.com.conf`。

### 1. 启动实例

```bash
cd /www/docker/apiduo-coding
cp app.env.example app.env && chmod 600 app.env   # 填 DSN / Redis / ClickHouse / 密钥
docker compose up -d
docker compose ps                                  # 等待 healthy
```

必需 env：

- `APIDUO_SURFACE=coding`
- `APIDUO_CODING_PUBLIC_ORIGIN=https://coding.example.com`（接入命令/文档里的 Base URL；支付回跳与 OAuth 也按它生成）
- `SESSION_COOKIE_SECURE=true` + `SESSION_COOKIE_TRUSTED_URL=https://coding.example.com`
- 独立库：`SQL_DSN`、`REDIS_CONN_STRING`、`LOG_SQL_DSN` 与主站隔离；`SESSION_SECRET`、`CRYPTO_SECRET` 随机生成后固定，不要轮换已有实例的值。

### 2. nginx

把 `a-standalone/nginx/coding.example.com.conf` 放到 nginx 配置目录，替换域名、证书与日志路径，`nginx -t && nginx -s reload`。

> **首次部署先在未初始化前限制访问**：`/setup` 在空库时对所有人开放（`/api/setup` 匿名可创建 root）。
> 上完 nginx 后任何人都可能在管理员之前访问 `/setup` 接管站点。请先完成下一步创建 root，
> 再开放公网入口；或在创建 root 前让 nginx 只允许管理员 IP（`allow <管理IP>; deny all;`）
> /仅走 SSH 隧道，确认 `/api/setup` 返回 `status=true` 后再放开。

### 3. 首启与配置

1. 浏览器访问 `https://coding.example.com/setup` 创建 root（`SESSION_COOKIE_SECURE=true` 必须走 https）。
   如果此时站点还不能公开，先临时用 SSH 隧道访问本机 `127.0.0.1:3000`（容器只绑回环），
   或按上面的 nginx 白名单只放管理员 IP；创建完成后立刻再验证 `/api/setup` 的 `status` 为 `true`。
2. 登录后直链 `https://coding.example.com/system-settings/site/coding-plan`：
   - 打开「启用 Coding Plan」总开关；
   - 配置显示名（Token Plan / Coding Plan / Agent Plan 任意）、独立页面显示币种（跟随站点 / USD / CNY / 自定义）、独立门面品牌（站点名称 + Logo URL，仅 coding 门面生效）；
   - 新建并配置套餐（价格、月/短窗/长窗额度、窗口时长、并发、令牌数、重置次数、协议与模型白名单），打开「启用 Coding Plan」与「上架」。
3. 系统设置：
   - `server_address` 设为 `https://coding.example.com`（支付回跳、OAuth 回调、邮件链接都以此为准）；
   - 确认支付合规条款；配置支付渠道与回调（若网关要求单独的回调域名，可在 `CustomCallbackAddress` 指定，默认取 `server_address`）；
   - 配置渠道（`coding` 分组）与模型价格；确认 `coding` 渠道组可用。
4. 第三方后台登记：
   - 支付回调（示例）：支付宝 `https://coding.example.com/api/subscription/alipay/notify` 与 `/api/user/alipay/notify`；微信 `https://coding.example.com/api/subscription/wechat/notify` 与 `/api/user/wechat/notify`；Epay `https://coding.example.com/api/subscription/epay/notify` 与 `/api/user/epay/notify`（以实际启用的渠道为准）；
   - OAuth 登录：每个启用的提供商登记 `https://coding.example.com/oauth/<provider>`。

### 4. 验收

```bash
curl -fsS https://coding.example.com/api/status | jq '.data | {surface, coding_public_origin, coding_plan_display_name, system_name}'
# 期望 surface="coding"、coding_public_origin="https://coding.example.com"
curl -fsS https://coding.example.com/api/apiduo/coding-plans/public | jq '.data | {enabled, display_name, plans: [.plans[] | {title, price_amount, currency}]}'
```

- 匿名访问 `https://coding.example.com/` 看到落地页与公开档位，CTA 进 `/sign-in?redirect=%2Fconsole`；
- 未登录访问 `/console` 跳登录；登录后落 `/console`；
- 直接访问 `/wallet`、`/dashboard/overview`、`/pricing` 等被重定向回 `/`；`/security` 可达；
- 非管理员访问 `/system-settings/site/coding-plan` 被拦截；
- 完成一笔测试支付，回跳 `https://coding.example.com/console?pay=success` 并出现成功提示；
- 顶栏/侧栏品牌与 favicon 显示独立门面品牌（若配置），控制台与落地页按配置的展示币种显示。

### 5. 换域名（零代码）

1. 新域名准备 DNS 与证书，更新 nginx `server_name` 和证书路径；
2. 更新 env：`APIDUO_CODING_PUBLIC_ORIGIN=https://new.example.com`、`SESSION_COOKIE_TRUSTED_URL=https://new.example.com`，重启；
3. 系统设置 `server_address` 改为新域名；
4. 第三方后台更新支付回调与 OAuth 回调登记；
5. 复跑上面的验收命令与一笔支付/登录。

### 6. 回滚

恢复旧 nginx 配置与 env → 重启容器 → 恢复 `server_address` 与第三方回调登记。数据在独立库里，回滚不动数据。

---

## 形态 B：同实例双域名

模板：`b-dual-host/env.append.example`、`b-dual-host/nginx/main.example.com.conf`、`b-dual-host/nginx/coding.example.com.conf`。

### 1. 环境变量（追加到主站 app.env）

```dotenv
APIDUO_SURFACE=full
APIDUO_CODING_HOSTS=coding.example.com
APIDUO_CODING_PUBLIC_ORIGIN=https://coding.example.com
SESSION_COOKIE_SECURE=true
SESSION_COOKIE_DOMAIN=.example.com
SESSION_COOKIE_TRUSTED_URL=https://main.example.com,https://coding.example.com
```

启动期校验：

- `APIDUO_CODING_HOSTS` 非空时**必须**配置 `APIDUO_CODING_PUBLIC_ORIGIN`；
- 配置 `SESSION_COOKIE_DOMAIN` 时**必须** `SESSION_COOKIE_SECURE=true`，且 `APIDUO_CODING_HOSTS` 与 `SESSION_COOKIE_TRUSTED_URL` 的每个 host 必须等于该 domain 或是其子域（例如 `.example.com` 覆盖 `main.example.com`、`coding.example.com`，不匹配 `evil-example.com`）；
- `SESSION_COOKIE_DOMAIN` 只应指向运营**完全控制**的父域，不能是公共后缀（如 `.com`）或共享托管域；不需要共享登录时可去掉该项（两个域名各自登录一次，其余门面/回跳/品牌仍正常）。

### 2. nginx

- 两个 vhost 均指向同一个 upstream（`127.0.0.1:3000`），各自配证书与 `server_name`，必须 `Host $host` 透传；应用端口不得公网直连。
- `location /static/` 与 `location /` 的配置与形态 A 相同（SSE 关缓冲）。

### 3. 行为说明

- **门面按请求 Host 判定**：`coding.example.com` → coding 门面（落地页 `/`、控制台 `/console`、独立侧栏、极简路由白名单）；其它 Host（`main.example.com` 及未配置的 Host）→ full 门面（`/coding-plan`、`/coding-plan/console`、整套控制台）。
- **支付回跳与回调 URL 按请求 Host**：
  - 在 coding Host 上发起订阅支付：return/cancel URL 与 Alipay/WeChat/Epay 的 notify/return 基址自动使用 `APIDUO_CODING_PUBLIC_ORIGIN`，回跳路径收敛为 `/console?pay=...`；订单回调回到同一实例；
  - 在 main Host 上发起支付：行为与改造前一致，回跳 `main` 域名 `/coding-plan/console?pay=...` 或 `/wallet...`；
  - 因此支付网关若做域名白名单，需同时登记 `main.example.com` 与 `coding.example.com`（或把回调基址 `CustomCallbackAddress` 配成一个网关认可的回调域名；注意 `CustomCallbackAddress` 仅用于 full 门面请求，coding 请求始终用 `APIDUO_CODING_PUBLIC_ORIGIN`）。
- **OAuth redirect_uri 按请求 Host**：coding Host 发起的登录/绑定使用 `APIDUO_CODING_PUBLIC_ORIGIN/oauth/<provider>`，main Host 使用 `server_address/oauth/<provider>`；各提供商后台需登记两个域名下的回调地址。仅允许单一回调地址的提供商请在能覆盖的域名上使用该登录方式。
- **跨子域登录（`SESSION_COOKIE_DOMAIN`）**：refresh cookie 与 `new_api_has_session` hint cookie 统一写入 `Domain=<domain>`，两个子域共享登录态（登出同样用同一 Domain 清除）；`Path`、`HttpOnly`、`Secure`、`SameSite=Strict` 保持不变。未设置时 Cookie 仍为 host-only。
- **独立门面品牌与展示配置**：系统设置 → Coding 套餐页的「独立门面品牌」（站点名称 / Logo URL）只覆盖 coding Host 的 `/api/status` 响应中的 `system_name` / `logo`，主站不变；留空继承全局。`display_name`、`display_currency` 同样只影响 Token Plan 落地页与控制台展示，结算仍为 USD/quota。
- **门面以外的页面/接口**：coding Host 上的 `/api/v1`、`/api/apiduo/*` 与主站共享同一后端与数据，门面不是权限边界，鉴权仍由服务端角色/路由承担。

### 4. 验收

```bash
# 主站 Host
curl -fsS -H 'Host: main.example.com' http://127.0.0.1:3000/api/status | jq '.data | {surface, system_name, logo}'
# 期望 surface="full"、system_name/logo 为全局品牌

# coding Host
curl -fsS -H 'Host: coding.example.com' http://127.0.0.1:3000/api/status | jq '.data | {surface, system_name, logo, coding_public_origin}'
# 期望 surface="coding"、system_name/logo 为独立门面品牌（若已配置）、coding_public_origin="https://coding.example.com"

# 未配置的 Host 不得进入 coding 门面
curl -fsS -H 'Host: evil.example.com' http://127.0.0.1:3000/api/status | jq '.data.surface'
# 期望 "full"
```

- 浏览器访问 `https://coding.example.com/`：匿名落地页与公开档位、CTA `/sign-in?redirect=%2Fconsole`；登录后落 `/console`；主站 `https://main.example.com/` 保持原样。
- 登录后检查 Set-Cookie：配置了 `SESSION_COOKIE_DOMAIN` 时 refresh 与 hint cookie 都带 `Domain=example.com; Secure; SameSite=Strict`，在 `main` 登录后访问 `coding/console` 应免登录；不配置时各自独立登录。
- 在 `coding` 登录态打开 `/system-settings/site/coding-plan`，修改独立门面品牌 → `coding.example.com` 的品牌更新而 `main` 不变；清空后两者恢复一致。
- coding Host 发起一笔订阅支付：网关收到的 notify/return URL 为 `https://coding.example.com/...`，浏览器回跳 `https://coding.example.com/console?pay=success`。
- 用错误/未配置 Host 访问 API：仍按 full 门面处理，不跳转 coding，不生成 coding 回跳或 OAuth 回调地址。

### 5. 回滚

删除追加的 env（尤其 `APIDUO_CODING_HOSTS`、`APIDUO_CODING_PUBLIC_ORIGIN`、`SESSION_COOKIE_DOMAIN`）并重启；移除 coding vhost 或将其 `server_name` 改回主域名；已登录用户的 refresh cookie 会随 Domain/secure 属性变化在下一次刷新后重新登录。品牌配置可在管理页清空。

---

## 安全说明（OWASP 对照）

- **会话 Cookie**：`SESSION_COOKIE_DOMAIN` 是跨子域 SSO 的标准做法，但意味着该 Domain 下所有子域共享 refresh cookie 的发送范围。按 Session Management Cheat Sheet：必须 `Secure`（代码强制）、`HttpOnly`（refresh 保持）、`SameSite=Strict`（保持不变）、域名必须是运营完全控制且非公共后缀；不要把生产域名放在共享托管父域下。domain 匹配使用点边界（`cookieDomainContains`），`evil-example.com` 不会被当作 `example.com` 子域。
- **CSRF / Origin 校验**：refresh/logout 继续经过 `SessionCookieOriginGuard`（`SESSION_COOKIE_SECURE=true` 时强制 Origin/Referer 等于请求 origin 或 `SESSION_COOKIE_TRUSTED_URL` 中精确列出的 https origin），本次未放宽校验；`SESSION_COOKIE_TRUSTED_URL` 如列多个 origin，只能列实际受控域名。
- **OAuth**：`RedirectBaseForRequest` 只在请求 Host 命中 coding 门面时改用 `APIDUO_CODING_PUBLIC_ORIGIN`（其次 `server_address`），未配置的 Host 一律走 `server_address`，不信任任意 Host 头，避免开放重定向/回调投毒；state、PKCE、一次性消费逻辑未改动。
- **支付回跳**：回跳基址同样按门面由 `CodingPublicOriginForRequest`（已校验的 origin）或 `server_address` 得出，未知 Host 回落 full + `server_address`。
- **传输**：所有公网入口强制 HTTPS（vhost 80 跳 443，TLS 1.2+）；应用端口只绑回环。
- **品牌/展示配置**：仅影响 `/api/status` 展示字段与前端渲染，不参与鉴权/计费；URL 校验拒绝 `javascript:` 与协议相对 `//` 地址。

## 模板文件

```
deploy/coding/
├── README.md
├── a-standalone/
│   ├── docker-compose.yml
│   ├── app.env.example
│   └── nginx/coding.example.com.conf
└── b-dual-host/
    ├── env.append.example
    └── nginx/
        ├── main.example.com.conf
        └── coding.example.com.conf
```
