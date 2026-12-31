# Passport 三开关解耦、短信防刷加固与微信优先策略上线报告（0.0.444 / 0.0.445，2026-12-31）

## 1. 结论与线上最终状态

- **线上运行版本**：`ghcr.io/apiduo/apiduo:0.0.444`（功能主体）→ 收尾热修至 **`0.0.445`**（仅补一句微信卡副标题的 7 语 i18n，消除界面英文残留）。
- 本次发版保留并包含并行会话已上线的 `0.0.441`（元数据修复）与 `0.0.443`（metadata-health 面板）提交内容，`tag` 指向提交在 `origin/main` 祖先链中，无回退他人代码。
- **修复了一处生产配置隐患**：`/opt/apiduo-cn/.env` 中钉死的 `APIDUO_IMAGE_TAG` 停留在旧值 `0.0.437`（实际容器为临时覆盖起的 `0.0.441`，一旦裸 `docker compose up` 会静默回退）。本次已同步钉为当前运行版本。
- **最终生产配置与数据核验**：
  - 容器 `healthy`、`restarts=0`、`OOM=false`；`/opt/apiduo-cn/preflight.sh` **OK=44 WARN=0 FAIL=0**。
  - `.env` **无** `APIDUO_AUTH_SANDBOX`；公网 `site-config`：`sandbox_mode:false`、`auth_methods:["password"]`、`mobile_register_enabled:false`、`wechat_bind_phone_enabled:true`。
  - `ApiduoPhoneAuthSettings`：`wechat_enabled:true`、`wechat_bind_phone_enabled:true`、`anonymous_phone_login_enabled:false`、`sms_enabled:true`（短信总闸，为微信补绑预留，受 PNVS 凭据就绪闸保护，未配凭据时公网依然无法发出任何短信）。
  - **用户数据零污染**：测试前后 `users` 均精确为 **115**，`user_identities` 保持 **0**，`external_identity_claims` 新增 **0**，全部临时测试账号与超管按精确 ID 删除。
  - 企业微信群机器人告警 key 已从服务器本地 `/etc/apiduo-cn-alert.env` 安全同步进应用 `.env`（不落代码、不在日志或文档打印明文）。

## 2. 三条开关语义与服务端强制位置

| 开关（Option `ApiduoPhoneAuthSettings`） | 默认值 | 服务端强制点 | 关闭时行为 |
|---|---|---|---|
| 微信扫码登录 `wechat_enabled` | `true` | `/wechat/start`、`/wechat/callback` | 返回 403 `auth_method_disabled`；已绑定微信的账号亦暂停扫码登录 |
| 微信登录后绑定/补绑手机号 `wechat_bind_phone_enabled` | `true`（独立开关，发码仍需 `sms_enabled` 开） | `/wechat/pending/sms/send`、`/wechat/complete-bind-phone`；handoff 对新微信直接拒绝 | 微信补绑发码与完成绑定返回 403；全新微信 handoff 明确拒绝而不卡死在补绑弹窗；已绑微信老账号仍可正常扫码登录 |
| 开放匿名手机号短信直接登录 `anonymous_phone_login_enabled` | **`false`** | `/sms/send`、`/sms/verify`（发码与验码两处均查） | `/sms/send` 与 `/sms/verify` 均返回 **403 `auth_method_disabled`**；**已发出的登录 flow 在验码时同样立即被拒**；登录页隐藏手机号 Tab、`mobile_register_enabled=false` |
| 短信服务总开关 `sms_enabled`（紧急止血） | `true` | `sendSMSFlowForScene` 及所有场景（含已登录换绑、step-up、设备验证、微信补绑） | 全量停止发送所有短信（保留会话身份登录能力）；公网真实环境另有 PNVS 凭据就绪闸硬兜底 |

- 保留已登录用户在安全页换绑/绑定手机号的能力（仍需会话 + step-up grant + 24h 新绑冷却），不受匿名开关影响。
- 超管后台 `PUT /api/apiduo/auth/admin/config` 改为**部分字段合并（merge-patch）**：旧缓存页面不带新字段保存时不会把 `anonymous_phone_login_enabled=false` 冲回默认值。
- `admin/config` 仍返回未按凭据掩码的原始开关（防止 GET→PUT 把开关写回 false）。

## 3. 防接码与成本加固细节

1. **微信补绑单票据限额**：每个微信 OAuth 后的 pending 票据累计最多发 **3 条**短信（换不同手机号同样累计），独立冷却；上游短信发送失败自动退还计数。根治「扫一次码 10 分钟内换号无限发码」漏洞。
2. **PoW 防作弊强化**：
   - 修复了原 `verifyPoWFallback` **忽略传入难度参数、写死 `ipPowDifficultyBits()`** 的 bug；
   - 难度 `bits` 写入 HMAC 签名载荷（`challengeId|exp|ipKey|bits`），客户端无法篡改难度；
   - 未配 SceneId 时默认 **20 bits**（原 16 bits 脚本 0.03s 可破）；已配 SceneId 进入降级时收紧至 **22 bits**；
   - PoW 兜底激活期间，单 IP（IPv6 按 /64）每小时短信额度从 **20 收紧至 5**（Redis 标记 + 15s 本地缓存，1h 过期）；
   - 前端 PoW 改为单分组纯 JS SHA-256 批量计算（避免 `crypto.subtle` 批量 Promise 开销，20 bits 平均约 0.3s、22 bits 约 1s；对前缀 >46 字节回退 WebCrypto），已与 Node `crypto` 逐组交叉验证。
3. **预算阈值与实时企业微信告警**：
   - 日预算达到 **70%** 推送一次提醒（每 6h 去重）；达到 **100% 熔断**推送 CRITICAL 告警（含当日已用条数与预算上限，每 2h 去重）；
   - 验证码降级/免验（T002/T005/网络异常）推送降级告警（每 2h 去重）；
   - 通过环境变量 `APIDUO_ALERT_WECOM_KEY` / `APIDUO_ALERT_WEBHOOK` 推送（生产已同步服务器现有 WECOM key）；未配置告警通道时打 SysError 日志兜底。
4. **号段拦截（可选，默认关闭/空）**：后台可填 3–7 位国家码后前缀（如 `170`、`1701234`），对所有用户发码场景（含匿名、微信补绑、换绑、step-up）统一拒绝 `phone_prefix_blocked`（400）；超管本人的测试短信不受限。默认留空不误伤任何正常手机号段。
5. **清理 SQL 小批化（压测发现的两个隐患一并修复）**：
   - `model/auth_flow.go` `DeleteExpiredAuthFlows`：由无 `LIMIT` 带 `OR` 的单事务 DELETE（50 万行实测删 35 万行耗时 15.3s）改为主键 keyset 每批 2,000 行、批间 20ms 休眠、单次最多 25s；
   - `CleanupOrphanUserIdentities`：改为 `id` keyset 每批 1,000 行 + **`created_at < 24h 前` 年龄保护**（不触碰新注册行、不再 `NOT IN` 全表扫），单次上限 10s；`external_identity_claims` 遗留清理同样小批化。
   - `model/auth_flow.go` 上游合并标记块按规范在 `.apiduo/merge-budget.txt` 显式说明理由（1 块 ≤3，签名与语义不变）。

## 4. 验证记录

### 4.1 本地门禁与单测（全绿）
- `go test ./router/ -run TestRelaySQLBudget` PASS；`go test ./controller/ -run 'TestTaskLogFilter|TestApiduo'` PASS；`go test ./mcp/` PASS。
- 新增单测：
  - `controller/apiduo_auth_policy_switches_test.go`（5 个用例：默认关匿名、中途关匿名使存量 flow 失效但微信补绑正常建号、关微信补绑拦截伪造请求、单票据 3 条上限与跨换号拦截、号段拦截、短信总闸切断全部短信）；
  - `service/apiduo_sms_antifraud_test.go`（PoW 签名难度拒绝弱解、防重放、防篡改 bits、PoW 模式 IP 限额 20→5、单票据配额与失败退还、前缀规范化）；
  - `model/apiduo_auth_cleanup_test.go`（2,500 行跨多批过期清理保留活跃票据；只删 >24h 孤儿身份保留真用户与新建行）。
- `bun run typecheck` 0 错误；`apiduo-auth` lint 0 告警；CI `markercheck` 通过；7 个 `apiduo` locale 文件键集完全一致。

### 4.2 生产接口级 E2E（`0.0.444`）
- **公网部分**：`PUT /admin/config` 保存三开关成功；公网 `site-config` 无 `mobile`、匿名发码/验码均 403 `auth_method_disabled`；无微信 Cookie 调补绑发码返回 400 `auth_flow_invalid`（不发短信）；部分 PUT 保留 `anonymous_phone_login_enabled=false`；非法前缀 400；匿名调 admin 接口 401。
- **沙箱部分（仅 loopback Host 生效，公网沙箱全程 false）**：沙箱同样遵守匿名关开关；开匿名发码→关匿名→验码返回 403 且不建账号；完整走通 微信 start → sandbox-qr → callback → redeem → handoff（返回 `verify_phone_for_wechat`）→ 170 号段拦截（400）→ 单 pending 前 3 条不同手机号发码成功、第 4 条 **429 `sms_limit_exceeded`** → `complete-bind-phone` 分支 A 返回 `wechat_bound:true` + `access_token`，`user_identities` 2 行（mobile + wechat_open）、上游 `external_identity_claims` 0 行 → 关 `wechat_bind_phone_enabled` 后新微信 handoff 返回 403。
- 清理复核：测试用户精确删除，`users` 前后 **115 == 115**，`user_identities` 归 **0**，`.env` 无沙箱变量，preflight **OK=44 WARN=0 FAIL=0**。

### 4.3 生产 Playwright 真浏览器 UI E2E（公网 HTTPS 后台页面，6/6 PASS）
截图与结果 JSON 存于 `docs/apiduo/e2e-0.0.444-445-three-switches/`：
- 临时超管通过真实公网 `/sign-in` 表单登录进入后台「手机号与微信登录」页；
- 页面展示「微信优先登录开关」三条卡片，初始微信补绑 `true`、匿名手机号 `false`；
- UI 点击匿名开关→保存→刷新页面持久化为 `true`（同时验证公网因未配 PNVS 凭据，即使开关打开调用 `/sms/send` 仍为 503，0 成本）→ UI 关闭保存并刷新保持 `false`；
- 全程 0 未捕获 JS `pageerror`。

## 5. 上线后建议（未自动执行，等凭据就绪）

1. 当前线上**尚未配置真实微信 AppID/AppSecret 与 PNVS 凭据**（后台凭据卡显示「未配置」），因此现阶段公网仍是纯密码登录；开关层已按目标就位：
   - 一旦在后台填入微信 AppID/AppSecret，`wechat_enabled=true` 立即生效，微信扫码入口自动出现在登录页**第一顺位**（`wechat_bind_phone_enabled=true` 时按钮文案为「微信扫码登录 / 注册」）；
   - 建议后续在后台补齐**阿里云验证码 2.0**（SceneId + Prefix + AK）后再考虑是否开启匿名手机号登录；**不开启匿名手机号登录也能用微信扫码 + 补绑手机号完整获客**，且短信费只花在已过真实微信授权的用户身上。
