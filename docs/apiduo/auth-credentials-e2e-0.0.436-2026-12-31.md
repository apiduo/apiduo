# 线上前后端端到端测试报告（0.0.436，2026-12-31 17:35–18:05）

## 1. 结论
对生产环境 `https://apiduo.cn`（版本 **`0.0.436`**）完成了接口级与 Playwright 真浏览器双维度端到端验证。
- **所有功能与安全断言全部通过**（接口套件 **29/29 PASS**；浏览器套件 **14 项有效功能断言全部 PASS**）。
- 测试结束后已关闭临时沙箱、删除全部测试账号与测试凭据、恢复原有开关值。
- 最终生产状态：`preflight.sh` **OK=44 WARN=0 FAIL=0**；容器 `healthy`、`restarts=0`、`OOM=false`；公网与 loopback 均 `sandbox_mode:false`、`auth_methods:["password"]`；`users=115`（与测试前完全一致）、`user_identities=0`、凭据配置行数 `0`。

## 2. 测试隔离方式（不干扰公网真实用户）
- 通过本地 TCP 隧道 `127.0.0.1:39049` 转发到生产容器 `127.0.0.1:39047`，浏览器与脚本以 `Host: 127.0.0.1:39049` 访问：
  - 沙箱只在 loopback Host 请求上激活（`APIDUO_AUTH_SANDBOX=1` 临时开启），**公网 `https://apiduo.cn` 访问者 `sandbox_mode` 始终为 `false`**（已实测验证）。
  - 测试期间临时将数据库 `sms_enabled` 开关置 `true`（页面开关是沙箱生效的前提），但因 PNVS 凭据未配真实值，公网登录页在测试全程保持隐藏手机登录入口（B2 单独专门测试了「页面配凭据后公网入口实时变化」并及时复原）。

## 3. A 套件：后端接口级 E2E（29 项全过）
1. **沙箱隔离与开关语义**：
   - 公网 `sandbox_mode:false` 且 `auth_methods` 不含 `mobile`；loopback `sandbox_mode:true`。
   - 即使把 `sms_enabled` 开关置 `true`，公网真实域名依然因 PNVS 凭据缺失而不开放 `mobile` 登录（沙箱开关不外溢）。
2. **短信风控与安全**：
   - 错误验证码拒绝且不签发 `access_token`。
   - 手机号自动注册建号成功，`username` 为随机 `uXXXXXXXX`（非手机号）。
   - 落库核查：`user_identities` 仅含脱敏串（`+86137****xxxx`）+ AES-GCM 密文，无任何手机号明文；**`external_identity_claims` 写入数为 0**（无双写）。
3. **解绑与换绑策略**：
   - 自助 `/phone/unbind` 返回 **403**。
   - 新绑手机号（<24h）发起 `wechat.bind` 短信二次验证被 **24h 冷却拦截**（400）。
   - 微信自助绑定未持 `wechat.bind` step-up grant 被拒。
   - 首次设置密码（`password.set_initial`）豁免 24h 冷却，通过短信 step-up 设置密码成功。
4. **90 天休眠闸防绕过**（账号 >200 天未活跃且有额度资产）：
   - 同一手机号短信登录触发 `dormant_verify`，不签发 `access_token`。
   - `methods` 含 `password`、**不含 `sms`**。
   - 对该休眠挑战调 `device/sms/send` 被拒；即便提供有效短信 flow 调 `device/verify(method=sms)` 仍被拒。
   - 改用独立密码因子 `device/verify(method=password)` 验证通过并获得登录态。
5. **微信扫码链路（契约显式分支）**：
   - 模拟扫码页 → `callback` → `redeem` 完整 302 链路正常，返回 `wx_handoff`。
   - 首次微信 handoff 要求 `verify_phone_for_wechat`；绑定新手机号走分支 A：响应带 `access_token` 且显式含 **`wechat_bound:true`、不含 `pending_bind_id`**。
   - 库中同一账号同时存在 `mobile` 与 `wechat_open` 两条 `user_identities` 行，且 `external_identity_claims` 为 0。
   - 再次用同一微信扫码直接登录同一 `user_id`，不再要求补手机号。
6. **超管换绑/解绑（公网 HTTPS + 密码 proof）**：
   - Root 密码登录 → `phone/prepare` → `/api/verify` 获取 `X-Security-Proof` → 换绑手机号成功 → 按行 ID 强制解绑成功。

## 4. B 套件：Playwright 真浏览器前端 E2E
### 4.1 后台凭据卡片（公网真实后台 `https://apiduo.cn/system-settings/site/phone-auth`）
- **保存与持久化**：真实填写短信 AK、Secret、签名名称、模板 CODE，点「保存短信凭据」→ Secret 密码框在保存后立即清空（不残留明文于 DOM）；刷新整页后 AK 输入框显示脱敏提示（`当前已保存：****0436（留空保持不变）`）、签名输入框值仍为原保存值。
- **卡片互不覆盖**：单独修改并保存「微信凭据」卡片的 AppID/AppSecret 后，刷新页面确认微信 AppID 保存成功、**短信卡片字段未被覆盖清空**。
- **徽章与开关联动**：页面填入凭据后徽章变为「已就绪 · 当前生效来源：后台页面配置」。
- **测试短信二次验证**：填写测试手机号点「发送测试短信」，弹出超管本人安全验证弹窗（要求输入密码，提示语含脱敏目标手机号 `+86138****8000`）。

### 4.2 公网真实用户端表现（凭据配了但 AK 无效时）
- 在后台打开短信登录开关并保存后，**公网匿名访问者**打开 `https://apiduo.cn/sign-in` **立即看到手机号 + 短信验证码登录界面**（无需重启服务）。
- 输入手机号点击「发送验证码」：后端向阿里云发起真实签名调用，阿里云因假 AK 拒签，后端按设计返回 HTTP 503 和统一脱敏提示「**短信服务暂时不可用，请稍后重试**」。前端优雅展示错误提示，**无白屏、无 JS 异常、不向用户泄露阿里云错误码或内部配置**。测试结束后立即清空凭据并关闭短信开关，公网恢复纯密码登录。

### 4.3 沙箱内 Passport 用户端全流程（通过 loopback 隧道）
- **手机验证码登录**：手机号发码后沙箱验证码自动填入，点「登录 / 注册」成功进入控制台概览。
- **安全与访问页**：在 SPA 内导航到「安全与访问」，「手机号与微信登录」卡片显示「已绑手机: +86xxx\*\*\*\*xxxx」；点击「管理」打开弹窗：
  - 明确显示提示文案「**手机号不可解绑，仅支持换绑。**」；
  - 提供「更换手机号」入口与 24h 新绑冷却说明；
  - **不存在任何解绑手机号按钮**。
- **微信扫码 → 补手机号 → 登录**：
  - 点击「微信登录 → 微信扫码登录」跳转沙箱模拟确认页 → 提交后走真实 callback/redeem → 弹出「验证手机号以继续」弹窗 → 填手机号、发码、确认 → 自动建号并跳转 `/dashboard/overview`。
  - 登录完成后**0 个多余 4xx 请求**（未再出现 `/wechat/pending-bind` 轮询 400）、**无「会话已过期」误报 toast**，`sessionStorage` 无残留脏 pending_id。

## 5. 收尾清理核对
- 删除的测试账号 ID：`394, 395, 396, 397`（A 套件末尾已自清）、`398–405`（B 套件及安全页验证账号），含其会话、票据、令牌、日志、`user_identities` 关联行。
- 删除测试 `options` 键 `ApiduoAuthProviderCredentialsSecret`。
- 恢复 `ApiduoPhoneAuthSettings` 为测试前值：`sms_enabled:false`（其他参数原值不变）。
- 从 `/www/data/apiduo-cn/.env` 移除 `APIDUO_AUTH_SANDBOX=1` 并仅重启应用容器（`docker compose up -d --no-deps apiduo-cn`）。本机 SSH 隧道已关闭。
- 最终核验：`users=115`、`user_identities=0`、凭据 option=0、`users.max(id)` 跳号属正常自增行为；preflight 44/44 全绿；正式重启后公网所有业务响应正常，无 5xx。

## 6. 备注
- loopback HTTP 环境下浏览器整页刷新掉回登录页是因为 Refresh Cookie 标记了 `Secure=true` 且域为 `.apiduo.cn`，浏览器拒绝在非 HTTPS loopback 上写入。公网 `https://apiduo.cn` 刷新会话已单独验证正常保持（非产品缺陷）。
- 测试脚本目录：`/tmp/cred-full-e2e/`；截图与 B 套件结果 JSON 存于 `docs/apiduo/e2e-frontend-0.0.436/`。
