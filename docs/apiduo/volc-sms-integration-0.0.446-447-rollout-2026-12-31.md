# 火山引擎短信验码接入上线报告（0.0.446 / 0.0.447，2026-12-31）

## 1. 结论与线上最终状态

- **线上运行版本**：`ghcr.io/apiduo/apiduo:0.0.447`（功能主体在 `0.0.446`，`0.0.447` 补了下拉框闭合时显示中文标签的 `items` 属性；两者均已合入 `origin/main` 祖先链，并保留此前全部并行工作）。
- 生产 `preflight.sh` **OK=44 WARN=0 FAIL=0**，容器 `healthy`、`restarts=0`、`OOM=false`。
- 测试结束后：测试前 `users` 均为 **115**，测试后仍为 **115**，`user_identities=0`，临时超管与测试会话全部按精确 ID 清理；`ApiduoPhoneAuthSettings` 保持三开关目标值（`sms_enabled:true, wechat_enabled:true, wechat_bind_phone_enabled:true, anonymous_phone_login_enabled:false`）。
- 上线测试曾临时写入空值的 `ApiduoAuthProviderCredentialsSecret` 占位行已在验证后删除（`COUNT(*)=0`），未遗留任何测试凭据。
- **阿里云 PNVS 和火山凭据均未在生产持久保存**（生产仍待配置真实凭据；本次验证火山接口真实连通性使用的是测试专用临时 AK 与临时选项行，用完即删）。

## 2. 新增能力与架构设计

### 2.1 火山短信验码客户端（`service/apiduo_sms_volc.go`）
- 接口：`POST https://sms.volcengineapi.com/?Action=SendSmsVerifyCode&Version=2020-01-01` 与 `CheckSmsVerifyCode`（JSON Body，云端生成 6 位验证码并免费核验）。
- 签名：按官方 `volc-sdk-golang/base` 算法自实现 `HMAC-SHA256` V4 签名（不引入额外 SDK 依赖；`SignedHeaders=content-type;host;x-content-sha256;x-date`，Service=`volcSMS`，Region=`cn-north-1`）。
  - 单测内使用官方 `base.GetSignRequest` 生成的**黄金向量逐字节比对通过**（`X-Date`、`X-Content-Sha256`、`Authorization` 完全一致）。
- 验码结果语义映射：
  - `Result="0"` → `Pass=true`；
  - `Result="1"`（错误，未超次数）→ `Pass=false, Err=nil`，正常计入本地 5 次错码保护；
  - `Result="2"`（过期或超次数）→ `Pass=false, Err=nil, Code="EXPIRED"`；
  - `ResponseMetadata.Error`（如 `RE:0004` 签名错误、`RE:0007` IP 白名单拦截、`InvalidAccessKey`）或网络/HTTP 非 200 → `Err != nil`，走**瞬态服务异常分支，不消耗用户尝试次数**。
- 发码参数：`CodeType=6`（6 位数字）、`ExpireTime=300`（5 分钟）、`TryCount=5`（与本地 5 次上限对齐，避免云端 3 次先用尽导致提示困惑）；`Scene` 为火山验码主键之一，发码与验码统一使用配置的 `volc_scene`（留空默认 `APIDUO`）。

### 2.2 双渠道并存与平滑切换（不串验、不翻倍限流）
- 凭据加密存储于既有 `ApiduoAuthProviderCredentialsSecret` option 行（键名以 `Secret` 结尾，上游 `GET /api/option` 自动过滤；Secret 字段全部 AES-256-GCM 加密为 `enc:v1:...`），新增字段：
  - `sms_provider`：`aliyun_pnvs`（默认）或 `volc`；
  - `volc_access_key_id` / `volc_access_key_secret`（加密）/ `volc_sms_account`（消息组 ID）/ `volc_sign_name` / `volc_template_id` / `volc_scene`；
  - 同时支持环境变量兜底：`APIDUO_SMS_PROVIDER`、`VOLC_ACCESS_KEY_ID`、`VOLC_ACCESS_KEY_SECRET`、`VOLC_SMS_ACCOUNT`、`VOLC_SMS_SIGN`、`VOLC_SMS_TEMPLATE_ID`、`VOLC_SMS_SCENE`。
- **按 flow 绑定厂商验码**：发码时把当前厂商写入 `smsFlowPayload.sms_provider`（`json:"sms_provider,omitempty"`），所有验码入口（`/sms/verify`、`handlePhoneBindOrRebind`、`/step-up/verify`、`/device/verify`、`/wechat/complete-bind-phone`）统一走 `service.CheckSMSCodeForProvider(..., p.SMSProvider)` 按**发码时的原厂商**核验。管理员中途切换默认厂商，已发出的验证码不受影响（单测 `TestVolcAndPNVSSwitchPreservesFlowProviderForVerification` 覆盖）。
- **就绪闸联动**：`common.SetPhoneCredentialReadinessHook` 现返回 `r.SMSReady`（所选渠道的凭据完整度）。只有当前默认渠道配齐凭据，公网短信通道才算可用；切换到未配齐的渠道不会放开发出失败短信。
- **频控与预算跨厂商共享**：冷却键（`sms:cooldown:<内部场景>:<phoneHash>`）、单号日限、单 IP 小时限额、全局日预算均不含厂商标识，切厂商不会重置冷却或翻倍额度。

### 2.3 后台 UI（系统管理 → 手机号与微信登录）
- 顶部状态徽章改为按当前选中的短信渠道显示（火山 / PNVS）与就绪状态。
- 新增「**默认短信渠道（供应商选择）**」卡片：下拉选择阿里云 PNVS 短信认证 / 火山引擎短信验码并保存，附跨厂商切换说明；内置**测试短信区**（可选厂商 + 手机号，复用超管本人二次验证 `X-Security-Proof`，60 秒防连点冷却）。
- 新增「**火山引擎短信（凭据配置）**」卡片：AccessKey ID、Secret AccessKey（密码框，留空保留原值，勾选清除）、消息组 ID（SmsAccount）、短信签名、模板 ID（`ST_...`）、场景 Scene（选填），保存按钮独立不覆盖其他卡片。
- 7 语 i18n（`web/src/i18n/apiduo/*.json`）全部补齐且键集一致。

### 2.4 Agent / 自动化管理接口（符合项目「给机器管」设计规范）
前缀 `/api/apiduo/admin/auth/sms-config`（同时支持 Root/管理员浏览器会话与 **PAT**）：
- PAT 权限规则：读接口 `user:read`，写/预览接口 `user:write`（`middleware/apiduo_sms_provider_routes.go` 登记；所有路由另挂 `middleware.AdminAuth()` 强制要求用户角色 ≥ 管理员，普通用户即使持有带 `user:write` scope 的 PAT 也会因 `minRole` 被拒）。
- `GET /guide`：工作流、接口清单、规则、错误码与示例请求。
- `GET /schema`：JSON Schema 字段约束。
- `GET /`：当前非密配置（Secret 仅以 `secret_set` 布尔表示是否存在，永不返回明文）与 `revision`、就绪状态。
- `POST /preview` 或 `PUT` 带 `dry_run: true`：**预演校验**并返回 `changed` diff 与当前状态，不写库、不改 `revision`。
- `PUT /`：支持 `expected_revision` 乐观锁，冲突返回 **HTTP 409**（`code: revision_conflict` 及 `current_revision`），`DisallowUnknownFields` 严格拒绝未声明字段，审计日志记录 `sms_provider` 变更。

## 3. 验证记录

### 3.1 单元测试与 CI 门禁（全绿）
- 新增单测：
  - `TestVolcSignatureMatchesOfficialSDKGoldenVector`（官方 SDK 黄金向量字节级比对）；
  - `TestVolcSMSSenderSendCheckAndErrorSemantics`（手机号去 +86、Result=0/1/2 映射、ResponseMetadata.Error 与 RE:0004 不烧用户尝试次数）；
  - `TestVolcSMSReadyGatesPhoneSMSSwitch`（Volc 凭据就绪联动总 SMS 开关、切换回 PNVS 保留 Volc 配置、DB 内 Secret 为 `enc:v1:` 密文）；
  - `TestVolcAndPNVSSwitchPreservesFlowProviderForVerification`（跨厂商切默认渠道后老 flow 仍按原厂商验码通过、新 flow 按新厂商发码验码）；
  - `TestAgentSMSConfigGuideSchemaAndOptimisticConcurrency`（guide/schema、preview 不改 revision、409 乐观锁冲突、PUT 成功且响应不泄露明文 Secret）。
- CI 门禁：`go run ./tools/markercheck` PASS（顺手补齐了主干 `b4e4d703b` 提交 `AGENTS.md` 1 行文档导致的预算差 +1 并附说明）；`TestRelaySQLBudget`、Task 日志筛选、MCP 协议测试、PAT 路由覆盖测试全过；`bun run typecheck` 0 错误；`apiduo-auth` lint 0 告警。

### 3.2 生产接口级 E2E（0.0.446，15/15 PASS）
- `guide` / `schema` / `GET` 正常；`preview` 返回 `dry_run:true` 且不写库；过期 `expected_revision` 返回 409 `revision_conflict`；
- 写入临时 Volc 凭据后 `sms_provider=volc` 且 `sms_ready=true`，数据库中 Secret 为 `enc:v1:` 密文（无明文）；
- 公网 `site-config` 不受影响（仍 `sandbox_mode:false`，匿名手机号登录关闭，`/sms/send` 403）；
- **真实云端联通验证**：超管通过本人密码获取 `proof_token`，用测试假 AK 调测试短信接口 `provider=volc`，后端真实请求火山服务器并收到官方错误码 `InvalidAccessKey`（说明签名、URL、HTTP 请求格式全部被火山网关正确解析，卡在预期的 AK 鉴权环节），接口优雅返回 400，无内部 Secret 泄露；
- 切回 `aliyun_pnvs` 后火山 Secret 仍保留在 DB；匿名访问 Agent 接口返回 401；
- 最终 `users` 前后 **115 == 115**，凭据 option 恢复原始状态（0 行），临时用户彻底删除。

### 3.3 生产浏览器 UI E2E（Playwright，5/5 PASS）
- 临时超管真实表单登录公网后台 → 看到「默认短信渠道（供应商选择）」与「火山引擎短信（凭据配置）」两张新卡；
- 下拉选择「火山引擎短信验码」保存并刷新页面 → 持久化生效，「当前默认渠道」变为火山引擎、就绪徽章显示未配齐、顶部徽章同步联动；
- 再通过 UI 切回阿里云 PNVS → 恢复默认；全程 0 个未捕获 JS 错误。
- 随后清理测试写入的空凭据行，`options` 中凭据行恢复 `COUNT(*)=0`。

## 4. 下一步配置指引（用户填入真实凭据即可启用）

在火山引擎控制台准备好以下信息，然后在「手机号与微信登录 → 火山引擎短信（凭据配置）」页面填入保存（保存即生效，无需重启）：
1. **AccessKey ID / Secret AccessKey**：建议用仅授权火山短信权限的子账号密钥；
2. **消息组 ID（SmsAccount）**：短信控制台「消息组」列表里的子账号 ID；
3. **短信签名（Sign）**：消息组下已审核通过的自定义签名；
4. **验证码模板 ID（TemplateID）**：类型必须为 **`CN_OTP`**（验证码模板），模板变量只含 **`code`**（例如「您的验证码为 ${code}，5 分钟内有效。」）；
5. **Scene（选填）**：默认 `APIDUO` 即可（发码和验码会自动使用同一个值）。

保存后用「默认短信渠道」卡片里的测试短信功能（选「火山引擎短信」）向自己的手机发一条验证真实到达。确认收到后，把「默认短信服务商」切为「火山引擎短信验码」即可。
