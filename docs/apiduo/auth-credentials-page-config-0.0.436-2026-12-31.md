# 登录凭据后台页面配置上线报告（0.0.436，2026-12-31）

## 1. 结论
- `https://apiduo.cn` 已升级至 **`0.0.436`**（commit `1a1ea3a13`，Release `apiduo-v0.0.436`）。
- 短信（阿里云 PNVS）、人机验证（阿里云验证码 2.0）、微信网站应用三类凭据已支持**后台页面直接配置，保存后立即生效，无需改 `.env`、无需重启容器**。
- **保留在 `.env` 的项目**：`APIDUO_PHONE_PEPPER`（HMAC 盲索引与 AES 加密的根密钥，不入库、不可在页面改）与 `APIDUO_AUTH_SANDBOX`（联调沙箱开关，维持 loopback 限定）。

## 2. 改动要点（0 上游文件 / 0 标记块增量）
- **凭据优先级**：`service.ResolveAuthCredentials()` 按字段合并「数据库（页面配置） > 环境变量 `.env` 兜底」；`common.GetPhoneAuthSettings()` 的就绪判断改走统一凭据层（通过 `common.SetPhoneCredentialReadinessHook` 注入，消除 import cycle）。内存缓存 5s 且随环境指纹变化失效；DB 读取直接走 MySQL 主库，不依赖 `OptionMap` 同步延迟。
- **加密落库与脱敏读取**（`model/apiduo_auth_credentials.go`）：
  - 存储于 `options` 表，键名 `ApiduoAuthProviderCredentialsSecret`（以 `Secret` 结尾，上游 `GET /api/option` 按敏感后缀自动跳过）。
  - Secret 值使用 `HKDF(APIDUO_PHONE_PEPPER)` 派生密钥 + `AES-256-GCM`（按字段绑定 AAD）加密，落库格式 `enc:v1:...`；非密钥字段（AppID、AccessKeyID、签名、模板 Code、SceneId、Prefix）明文存储以便页面回显编辑。
  - 接口永不回显 Secret 明文；前端 Secret 框留空表示「保持原值」，显式传 `""` 才清除。
- **PNVS SchemeName 修正**：阿里云官方文档中 `SchemeName` 为可选（不填走「默认方案」），而旧代码硬编码传 `apiduo_login` 等内部名称，在仅开通默认方案时会报方案不存在。现改为「页面可配 PNVS 方案名称，留空则调用阿里云时不传 `SchemeName` 参数（走默认方案）」，站内风控/频控桶仍按业务场景独立隔离。
- **人机验证降级一致性**：`SceneId` 与 `Prefix` 配齐才下发给浏览器渲染滑块；服务端 AK 未配齐（或只填了 SceneId 未填 Prefix）时继续走 PoW 计算兜底，不会出现滑块弹出后无法验证的死锁。支持勾选「复用短信 AccessKey」。
- **超管测试短信接口**：
  - `POST /api/apiduo/auth/admin/sms/test/prepare`（返回目标手机号与 `binding_type` 盲索引前缀）
  - `POST /api/apiduo/auth/admin/sms/test`（Root 浏览器会话 + `X-Security-Proof` 绑定 `(超管本人 user_id, 目标手机号盲索引)` + 单号 60s 冷却 + 脱敏审计）。即使本机开了沙箱也强制走真实 PNVS 通道。
  - 新增路由均已登记 session-only PAT 规则。

## 3. 线上验证结果
- **接口级 E2E**（全程未开启 `APIDUO_AUTH_SANDBOX`）：
  - 基线（`.env` 无 PNVS/微信凭据）：公网 `site-config` 只返回 `auth_methods:["password"]`。
  - 页面写入测试 AK → 返回 JSON 无明文 Secret、`GET /api/option/` 列表中无该 option 键。
  - 开启 `sms_enabled` 后，公网 `site-config` **无需重启容器立即包含 `mobile`**；清空页面凭据后恢复为 `["password"]`。
  - 超管测试短信：无 `X-Security-Proof` 返回 403 且不发短信；携带密码 proof 调用后服务端成功解密库中 Secret 并对阿里云 `SendSmsVerifyCode` 发起签名请求（阿里云正确返回假 AK 无效错误，证明加解密与签名链路闭环）。
  - 直接读取数据库 `options.value` 验证密文：`pnvs_access_key_secret` 为 `enc:v1:...` 格式，无任何明文 Secret。
- **Playwright 真浏览器**：后台「手机号与微信登录」页三张凭据卡片正常渲染；点击「发送测试短信」弹出超管本人二次验证框（密码 / 2FA / Passkey）。截图 `e2e-credentials-0.0.436/01-credentials-cards-and-verify.png`。
- **清理与生产健康**：
  - 测试写入的 option 行、测试 `system_tasks` 行、临时 Root 账号及关联数据已全部精确删除；`users=115`（与基线一致），凭据 option 行数为 **0**（当前凭据完全由你在页面上配置）。
  - 最终状态：`preflight.sh` **OK=44 WARN=0 FAIL=0**；容器 `healthy`、`restarts=0`、`OOM=false`；`sandbox_mode=false`；上线后 nginx 访问日志 142 个请求 **5xx=0**。

## 4. 使用说明（用户后续操作路径）
1. 打开 `https://apiduo.cn/system-settings/site/phone-auth`。
2. 在「阿里云短信（PNVS）凭据」卡片填入赠送签名名称、模板 CODE、AccessKey ID / Secret，点「保存短信凭据」。
   - 如果未在阿里云号码认证控制台创建自定义方案，**「PNVS 方案名称」保持留空**（使用默认方案）。
   - 点「发送测试短信」输入自己的手机号并完成超管密码验证，收到验证码即证明短信链路已打通。
3. 上方「启用短信手机号登录」开关打开（默认开）并点页面顶部「保存手机与微信设置」保存开关状态；登录页立即出现「手机验证码登录」。
4. 微信网站应用审核通过后，在「微信开放平台（网站应用）凭据」卡片填 AppID / AppSecret（回调域填 `passport.tokenduo.cn`），打开「启用微信登录」开关即可。
5. 人机验证可选配：阿里云验证码 2.0 控制台创建场景后，把 SceneId 和 Prefix 填入即可（默认复用短信 AK）。不配时系统使用内置 PoW 防刷。
