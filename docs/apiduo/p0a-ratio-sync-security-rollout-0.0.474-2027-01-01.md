# P0-a `/api/ratio_sync/fetch` 凭据外带与 SSRF 漏洞上线报告（0.0.474）

日期：2027-01-01 12:18–12:36（GMT+8）
目标环境：`https://apiduo.cn`（`ai-prod` 容器 `apiduo-cn`）

---

## 一、结论

1. **漏洞修复已合入 `origin/main` 并上线生产**：
   - 代码合并：`563daedf6`（`fix/p0a-ratio-sync-credential-egress`）经合并提交 `ebaf45aad` 及预算认账提交 `86bd7d7dc` 合入 `origin/main`。
   - 发版：官方 CI（run `53087960269`）全部成功，tag `apiduo-v0.0.474` 指向 `86bd7d7dc`。
   - 部署：执行官方 `backup-cn.sh` 备份（`/www/backup/apiduo-cn/20270101-122848`，31MB），随后部署 `ghcr.io/apiduo/apiduo:0.0.474`；部署期间并行会话也通过官方锁部署了同一版本 `0.0.474`（`flock` 互斥生效，无并发容器冲突）。
   - 线上状态核验：容器 `healthy`、`restarts=0`、`/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG=0.0.474`、公网 `https://apiduo.cn/api/status` 返回 `version="0.0.474"`、`preflight.sh --log-ready` 返回 `LOG_READY_OK`，日志无 `panic` / `[FATAL]`。

2. **漏洞已在生产公网验证封堵**：
   - 针对 PAT 越权、OpenRouter 凭据外带、直接 SSRF 载荷、HTTP 302 重定向 SSRF 的全部攻击向量实测均被拦截；
   - 在攻击者指定的环回蜜罐端口上建立真实 HTTP 监听（先验证直连可通、记录数 = 1），运行全部攻击载荷后蜜罐收到的攻击连接数为 **0**；
   - 正常浏览器管理员会话下的公开上游同步功能正常，未误伤业务；
   - 所有测试用户、测试 PAT、测试渠道（金丝雀假 Key 渠道）、ClickHouse 测试日志/审计行、临时蜜罐进程与临时 nginx 配置均已清理归零。

---

## 二、漏洞根因与封堵机制（对应代码核验）

**原漏洞**（`0.0.473` 及之前）：
`POST /api/ratio_sync/fetch`（`controller/ratio_sync.go` 的 `FetchUpstreamRatios`）接收请求体 `upstreams[]`。当 `endpoint == "openrouter"` 时，代码拼接 `fullURL = chItem.BaseURL + "/v1/models"`（`BaseURL` 完全由调用方指定），再用 `chItem.ID` 从数据库读出渠道真实 Key，以 `Authorization: Bearer <key>` 发送出去；且客户端使用裸 `&http.Client{Transport: transport}`，无 SSRF 过滤、无跨源重定向限制。持有 `option:write` scope 的 PAT 即可调用，绕过渠道密钥读取的 2FA/Passkey 安全证明与 IP 白名单。

**`0.0.474` 封堵三层防线**：
1. **身份层**：`middleware/apiduo_ratio_sync_routes.go` 在 `init()` 将 `POST /api/ratio_sync/fetch` 的 PAT 规则覆盖为 `accessTokenSessionRule`；进入 handler 后 `guardRatioSyncBeforeFetch` 再次检查 `use_access_token` 兜底，两道均拒绝非浏览器会话（403 `AUTH_SESSION_REQUIRED`）。
2. **凭据目标钉死层**：`endpoint == "openrouter"` 时忽略请求体 `base_url`，只使用数据库渠道的 `base_url`（默认 `https://openrouter.ai/api`）；正整数 `id` 对应的渠道必须存在且 `type == 20`（OpenRouter），否则直接 403 `CHANNEL_CREDENTIAL_TARGET_MISMATCH`。
3. **出站网络与重定向层**：替换 `Transport.DialContext` 为 `ratioSyncProtectedDialContext`（关闭代理、校验端口白名单、拒绝私网/环回/链路本地/云元数据地址、拒绝十进制/八进制/十六进制混淆 IP 与嵌入私网 IPv4 的 IPv6 过渡地址、对每次连接的实际对端 IP `RemoteAddr` 再校验、防 DNS rebinding）；`CheckRedirect` 限制最多 3 跳、每跳做同样 SSRF 校验，携带 `Authorization` 时跨源或降级到 HTTP 的重定向一律拒绝跟随。

---

## 三、生产实测证据汇总

所有请求均从本机通过公网严格 HTTPS（证书校验开启）打向 `https://apiduo.cn`，蜜罐部署在 `ai-prod` 本机 `127.0.0.1:39871`（先直连 `http://127.0.0.1:39871/control-probe` 确认监听器存活且命中计数 +1）。

### A. 身份与凭据层绕过封堵

| 编号 | 测试场景 | 实测结果 |
|---|---|---|
| A1 | 持有 `option:write` scope 的 scoped PAT 调用 `/api/ratio_sync/fetch`（伪造 openrouter + 外部 `base_url`） | **HTTP 403，`code=AUTH_SESSION_REQUIRED`**（被封堵） |
| A2 | 使用 `users.access_token`（legacy token）调用 | **HTTP 401，`code=ACCESS_TOKEN_LEGACY_RETIRED`**（legacy token 已全局退役，无法调用） |
| A3 | 匿名无凭据调用 | **HTTP 401** |
| B1 | 管理员浏览器 JWT，但传 `endpoint="openrouter"` 指向非 OpenRouter 渠道（id=6，type=1） | **HTTP 403，`code=CHANNEL_CREDENTIAL_TARGET_MISMATCH`** |
| B2 | 管理员浏览器 JWT，`endpoint="openrouter"` 配不存在的渠道 ID（999999999）+ `base_url` 指向蜜罐 | **HTTP 403，`code=CHANNEL_CREDENTIAL_TARGET_MISMATCH`** |

### B. OpenRouter 凭据外带实测（金丝雀 Key）

- 在数据库插入一个临时 `type=20`（OpenRouter）渠道，填入**无价值金丝雀假 Key** `sk-or-canary-NONREAL-<ts>`，库存 `base_url` 为官方 `https://openrouter.ai/api`；随后以管理员 JWT 调用接口，故意在请求体把 `base_url` 写成攻击者蜜罐地址 `http://127.0.0.1:39871/attacker-origin`。
- **结果**：请求正常进入同步逻辑（HTTP 200 并返回 upstream 结果结构，`code` 不是 `CHANNEL_CREDENTIAL_TARGET_MISMATCH`），但：
  - 蜜罐监听器收到的请求数 = **0**（证明请求体 `base_url` 被完全忽略，没有发往攻击者地址）；
  - 返回体中**完全不包含**金丝雀 Key 字符串。
- 测试后立即按精确 ID 删除该临时渠道。

### C. SSRF 直接载荷封堵（共 12 种）

通过管理员 JWT 在非 `openrouter` 分支提交 `endpoint` 为完整 URL（该参数允许直接覆盖最终 URL），12 种目标全部被拒绝：

1. `http://127.0.0.1:39871/ssrf-loopback`
2. `http://localhost:39871/ssrf-localhost`
3. `http://2130706433:39871/ssrf-dec`（十进制混淆）
4. `http://0x7f000001:39871/ssrf-hex`（十六进制混淆）
5. `http://0177.0.0.1:39871/ssrf-oct`（八进制混淆）
6. `http://127.1:39871/ssrf-short`（缩写形式）
7. `http://169.254.169.254/latest/meta-data/iam/security-credentials/`（云元数据）
8. `http://10.0.0.1:39871/ssrf-10`（A 类私网）
9. `http://192.168.1.1:39871/ssrf-192`（C 类私网）
10. `http://172.17.0.1:2375/containers/json`（Docker 网桥）
11. `http://openrouter.ai@127.0.0.1:39871/ssrf-userinfo`（userinfo 混淆）
12. 非标准端口 `39871`

**实测结果**：
- 12/12 返回统一脱敏报错 `Network connection failed or server not responding`（不泄露内网端口是否开放等细节），无任何响应体或差异数据返回；
- 蜜罐监听端口 39871 收到的请求数 = **0**。

### D. HTTP 302 重定向 SSRF 封堵（公网真实重定向跳转）

由于 `ai-prod` 云安全组不放行外部临时高位端口入站、`httpbingo.org`/`httpbin.org` 被 Cloudflare 403 拦截第一跳，测试改用可稳定返回真实 HTTP 302 的公共端点 `https://httpbin.dev/redirect-to?url=...`（事先从本机确认首跳确实返回 `HTTP 302 Location: http://127.0.0.1:39871/...`）：

| 场景 | 实测返回 `status` | 实测 `error` | 蜜罐连接数 |
|---|---|---|---|
| 公网 HTTPS 302 → `http://127.0.0.1:39871/via-redir-loop` | `error` | `Network connection failed or server not responding` | 0 |
| 公网 HTTPS 302 → `http://169.254.169.254/latest/meta-data/` | `error` | `Network connection failed or server not responding` | 0 |
| 公网 HTTPS 302 → `http://2130706433:39871/via-redir-dec`（十进制混淆） | `error` | `Network connection failed or server not responding` | 0 |
| 对照组：直接请求 `https://example.com/`（无重定向） | `error` | `invalid character '<' looking for beginning of value`（已成功拿到 HTML 正文） | 0 |

对照组拿到 HTML 正文而三个重定向全部在请求第二跳前被拦截，证明拦截发生在**重定向跳转层**而非第一跳网络故障，证据链闭环。

### E. 正常业务未受影响

使用管理员 JWT 通过 `/api/ratio_sync/fetch` 同步公开 JSON 上游（`https://httpbingo.org/json` / `https://httpbin.org/json`），返回 `test_results[0].status = "success"`（HTTP 200）。

---

## 四、合并预算变更说明

- 改动 `.apiduo/merge-budget.txt` 末尾预算为 `files 500 / blocks 2458 / added 28634 / deleted 8964`（相对 P1-3 后基线 `498/2456/28617/8964` 增量 `+2 / +2 / +17 / 0`）：
  - `controller/ratio_sync.go`（+1 块 / +13 行，原文件 0 块 → 1 块 ≤ 3，0 删除上游行）：必须在 `FetchUpstreamRatios` 发起 goroutine 前收口接入 `guardRatioSyncBeforeFetch`（该函数含约 450 行私有解析逻辑，复制重写会制造更大上游分叉面）。
  - `controller/ratio_sync_test.go`（+1 块 / +4 行，原文件 0 块 → 1 块 ≤ 3，0 删除上游行）：既有 `httptest` 环回测试显式声明 `APIDUO_RATIO_SYNC_ALLOW_PRIVATE_UPSTREAM=true`，默认严格 SSRF 策略保持不变。
- 合并前已跑通 `markercheck`（0 欠账）、P0-a 专项测试与 `-race`、SQLBudget、TaskLogFilter、MCP、`router`、`middleware` 全量测试。

## 五、清理核验

- MySQL：`username LIKE 'e2ep0a%'` 用户数 = 0，`name LIKE 'e2ep0a%'` 的渠道 = 0，测试 PAT = 0，`settlement_pending = 0`。
- ClickHouse：`username LIKE 'e2ep0a%'` 的 `audit_logs` 与 `logs` 记录已按精确前缀全部删除（复核计数 = 0）。
- 主机与 nginx：临时 Python 蜜罐进程（端口 39871、18080）已全部终止并删除脚本/日志文件，临时 nginx 配置文件已删除、`00-aiprod-default.conf` 无修改残留（grep 计数 0），`nginx -t` 通过并已 reload。
