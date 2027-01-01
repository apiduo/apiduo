# 火山引擎普通 SendSms 接入与 0.0.495 上线报告（2027-01-01）

## 1. 背景与根因

企业火山引擎账号（账号 ID `2125210063`，南京具身之道科技有限公司）控制台「新增模版」只开放「国内验证码 / 国内营销短信 / 国内通知短信」，**不再开放新建 `CN_OTP` 模板**。原有 `service/apiduo_sms_volc.go` 强制走 `SendSmsVerifyCode` / `CheckSmsVerifyCode`，要求 `ST_` 前缀且类型为 `CN_OTP` 的模板，导致已实名报备通过的国内验证码模板无法接入。

经用户确认采用**路线 B**：保持现有 `ST_` 云端验码逻辑不变，兼容普通 `SendSms` + apiduo 本地哈希验码。

## 2. 代码改动（commit `0424ad603`，tag `apiduo-v0.0.495`）

- 新增 OWN 文件 `service/apiduo_sms_volc_sendsms.go`：
  - `isVolcCloudVerifyTemplate`：`ST_` 前缀走原 `SendSmsVerifyCode` / `CheckSmsVerifyCode`（向后兼容）；其他前缀走 `sendViaOrdinarySMS` / `checkViaOrdinarySMS`。
  - `sendViaOrdinarySMS`：`crypto/rand` 生成 6 位验证码，`TemplateParam={"code":"..."}`，手机号去掉 `+86` 前缀；**先校验 `ResponseMetadata.Error` 再校验非空 `MessageID`**（实测火山业务报错时也返回非空 `MessageID`），发送成功后才写入本地验证码哈希。
  - 本地验码存储：仅存 `HMAC-SHA256(secret, code)`（`secret` 取 `common.CryptoSecret` / `common.SessionSecret`），key 为 `sha256(scene|phone)`，TTL 5 分钟、最多错误 5 次作废、验证通过一次性删除，Lua 脚本原子执行计数与消费。
  - 多副本一致性：Redis 启用（`common.RedisEnabled && common.RDB != nil`）时，写入或读取 Redis 失败**直接返回错误**（不消耗用户流程重试次数、不发送后丢码），**绝不静默降级进程内内存**（避免 A 实例发码、B 实例验不到）；仅在 Redis 未启用时才有界进程内缓存兜底。
- 修改 OWN 文件 `service/apiduo_sms_volc.go`：`Send` / `Check` 开头按 `isVolcCloudVerifyTemplate` 分流，原 `ST_` 分支逐字节未动。
- 更新 `controller/apiduo_auth_sms_agent.go` guide/schema 中 `template_id` 说明（明确支持 `ST_` 或一级模板 `S1T_`，非 `S3T_` 子文案）。
- 前端 `web/src/features/apiduo-auth/admin/credentials-config-cards.tsx` 标签/提示与 `web/src/i18n/apiduo/*.json`（7 语）同步更新为「`ST_` 或 `S1T_`」说明。
- 新增 `service/apiduo_sms_volc_sendsms_test.go`：覆盖普通 `SendSms` 参数与 HMAC 不落明文、错码/5 次作废/一次性消费/场景隔离、`ST_` 回归、Redis 故障拒绝降级内存、Redis 关闭时内存兜底对称验码。
- 合并面：`markercheck` 通过（遗留欠账 0，merge-budget 四数字未增长）。本地 `go test ./service/ -run 'TestVolc|TestSMS|TestPNVS'`、`go test ./controller/ -run 'TestSMS|TestAuth'`、`TestRelaySQLBudget`、前端 `bun run typecheck`（3075 文件 0 错误）均通过；GitHub Actions Release run `53154992905` 全绿（含镜像冒烟测试）。

## 3. 关键实测结论：TemplateID 必须传一级模板 ID（S1T_），不是子文案 ID（S3T_）

用子用户真实调用火山 `SendSms`（`Version=2020-01-01`）验证：

| TemplateID | 结果 |
| --- | --- |
| `S3T_1y2pbc4ex4zya`（控制台子文案 ID） | HTTP 200，`ResponseMetadata.Error.Code = RE:0005`（模板错误），且同时返回了非空 `MessageID` |
| `S1T_1y2pbc4ex4zk2`（一级模板 ID） | HTTP 200，无 `Error`，返回有效 `MessageID: 09deb48a-d814-443b-8343-7d7f12864505` |

`Sign` 传签名文本 `南京具身之道科技`（非签名 ID），`SmsAccount` 传消息组 ID `8c04c10d`。

## 4. IAM 子用户与线上配置

- 火山 IAM 新建子用户 **`apiduo-sms`**：仅「编程访问」（未开控制台登录），附加系统策略 `VolcSMSFullAccess`（火山预设短信策略中唯一含写权限的策略）。AK ID 尾号 `5Yjg`。
- 凭据通过 Agent 配置接口写入生产：
  - `POST /api/apiduo/admin/auth/sms-config/preview`（dry_run 校验）→ `PUT /api/apiduo/admin/auth/sms-config`（`expected_revision: 0` → 提交后 `revision: 1`）。
  - 落库位置：`options` 表键 `ApiduoAuthProviderCredentialsSecret` 中 `volc_access_key_secret` 为 `enc:v1:` AES-256-GCM 密文（HKDF-SHA256 由 `APIDUO_PHONE_PEPPER` 派生，AAD `cred|volc_secret|`），无明文泄漏。
  - 生效值：`sms_provider="volc"`（来源 `db`）、`volc.sms_account="8c04c10d"`、`volc.sign_name="南京具身之道科技"`、`volc.template_id="S1T_1y2pbc4ex4zk2"`、`volc.scene="APIDUO"`、`volc.ready=true`。
- 安全开关红线：
  - `anonymous_phone_login_enabled` **保持 `false` 未改动**（`/api/apiduo/auth/sms/send` 匿名发码实测仍返回 `403 auth_method_disabled`）。
  - 公网 `site-config` 的 `mobile_register_enabled` 仍为 `false`。
  - 当前已可用的短信场景（受总开关 `sms_enabled=true` 和 `sms_channel_available=true` 放行）：微信扫码后绑定手机（`wechat_bind_phone_enabled=true`）、已登录用户绑定手机 / 换绑手机号（`phone` / `phone_rebind`）、安全二次验证（`step_up`）、新设备短信验证（`device_sms`）。

## 5. 部署与线上端到端验证（ai-prod `0.0.495`）

1. 部署：`ai-prod` `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.495`（先备份 `.env` 为 `.env.bak-0.0.495-*`），部署后同步 `.env` 的 `APIDUO_IMAGE_TAG=0.0.495`。
2. 容器状态：`ghcr.io/apiduo/apiduo:0.0.495`，`healthy`，`RestartCount=0`；公网 `https://apiduo.cn/api/status` 返回 `version=0.0.495`。
3. 线上验证（使用生产落库配置）：
   - 从生产 MySQL 读取 `enc:v1:` 密文并用线上容器 `APIDUO_PHONE_PEPPER` 精确解密还原 AK/SK 成功。
   - 用解密出的生产凭据向 `13057477620` 调用 `SendSms` 成功，返回 `RequestId=20270101230448FCD8CDEBC657FA93E7B2`、`MessageID=9e3a27ff-6ff4-4661-a2d7-30195e52638b`。
   - 在生产 Redis 用隔离临时 key 实测同款 Lua 验码脚本：只存 HMAC 不存明文、错码返回 `MISMATCH(0)`、正确码返回 `PASS(1)` 并立即删除、重放返回 `EXPIRED(-1)`；测试后无残留 key。
4. 回归与巡检：`preflight.sh` 结果 **OK=44 / WARN=0 / FAIL=0**，入口近 10 分钟 234 请求 5xx 为 0。
5. 清理：临时 scoped PAT（id=207）已从 `user_access_tokens` 删除；凭据 CSV、临时 Python/Go 验证二进制、本地临时 worktree 与分支均已删除；浏览器 AK/SK 展示页已关闭。
