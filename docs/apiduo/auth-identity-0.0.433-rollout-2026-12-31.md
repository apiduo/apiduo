# apiduo.cn 0.0.433（Passport user_identities 独立身份表 + 安全缺口修复 + 超管换绑/禁自助解绑）生产部署与 E2E 报告

- 日期：2026-12-31（UTC+8）
- 实例：`ai-prod`（`154.40.45.22`）容器 `apiduo-cn`，对外 `https://apiduo.cn`（与 `tokenplan.apiduo.cn` 同实例）
- 最终线上版本：**`0.0.433`**（GitHub Release `apiduo-v0.0.433` → commit **`a2fd5fc56`**，镜像 ID `sha256:07c2145299f51e2e02c49107b4979576da3dce6d5b1cad0d91e5d50fc1d6bf44`）
- 合并上游标记：零上游业务文件改动、零标记块新增；`markercheck -cost` 实测 `495/2451/28474/8960` 与上游 0.0.431 热修后一致。

## 1. 版本与主干整合

发版期间存在 3 个并行会话的独立热修分支同时指向 `main` 竞争 tag：
- `0.0.428`（易支付/计费保证金热修 `a0511d046`）：已合入 `main`（合并提交 `b104fb1b3`）。
- `0.0.431`（Coding Plan 正差额结算行锁饿死热修 `013ed352b`）：已合入 `main`（合并提交 `a2fd5fc56`）。
- Passport 身份模型与解绑策略重构：`f69cfbffb` + 迁移修复 `edd289e21` + 微信分支契约显式化 `e4d96806f`。

**最终 `main`（`a2fd5fc56`）是唯一包含上述全部改动的单一真源**，线上运行的 `0.0.433` 同时包含全部三方成果，不存在热修分支互相覆盖丢失的问题。

## 2. 本次上线的功能与安全变更

1. **独立身份表 `user_identities`**：
   - `users` 表结构零改动、`username` 继续为随机 `uXXXXXXXX`。
   - 两组唯一索引：`UNIQUE(provider, namespace, subject_hash)` 与 `UNIQUE(user_id, provider, namespace)`，支持同一账号绑定多个品牌站微信 AppID。
   - 存 HKDF(`APIDUO_PHONE_PEPPER` 派生子密钥) 的 `HMAC-SHA256` 盲索引 + `AES-256-GCM` 密文 + `subject_masked` 脱敏串；`auth_flows.payload` 里的手机号也改存密文。
   - 停止双写上游 `external_identity_claims`（新表自带唯一索引裁决单属主）。硬删除用户同事务级联清理身份行，master 每 10 分钟清扫孤儿行。
2. **解绑与超管权限（按用户拍板）**：
   - 普通用户**禁止自助解绑手机号**（`/phone/unbind` 返回 403，前端移除解绑按钮），仅支持换绑；新手机号 `<24h` 不可仅凭该手机做敏感 step-up（首设密码受限豁免）。
   - 微信自助绑定须先通过 `wechat.bind` step-up 一次性 grant（密码/2FA/Passkey）；解绑微信须保留启用中的独立登录方式，微信不得作为唯一登录方式。
   - **超管（Root）**可在后台「手机号与微信登录 → 超管：管理用户手机号与登录身份」卡片完成本人安全验证（上游 `SecureVerificationDialog` + `X-Security-Proof` 精确绑定目标用户与手机号盲索引）后直接换绑/分配手机号或按行强制解绑身份；变更后递增 `auth_version`、撤销目标用户全部会话并记脱敏审计。
3. **已上线安全缺口修复**：
   - **P0 休眠闸短信绕过**：`dormant` 挑战禁止 `device/sms/send` 和 `device/verify(sms)`（直接拒绝、不调 PNVS），`methods` 不再兜底 `sms`；风险查询 DB 出错 fail-closed。前端无独立因子时提示联系管理员并禁用确认。
   - **P1 微信补绑休眠挑战 fail-open**：休眠挑战创建并入主事务，失败整体回滚，不再落入 `setupLogin`。
4. **线上浏览器 E2E 实测后追加修复（`e4d96806f`）**：
   - 分支 A（新手机号直接建号并绑定微信）与分支 B（手机号已有老账号 A，需登录 A 后确认绑定）原先响应同构，导致分支 A 登录成功后前端拿已消费的 `pending_id` 反复请求 `/pending-bind`（400）并弹出「Authentication session expired」误导 toast。
   - 后端响应显式携带 `wechat_bound: true`（分支 A）或 `pending_bind_id`（分支 B）；前端只按显式标记恢复绑定确认；`runHandoff` 在发请求前立即清除 URL（含嵌套 `redirect` 参数）及 `sessionStorage` 中的 `wx_handoff` 触发参数，杜绝一次性票据重复消费。

## 3. 迁移事故与恢复记录（诚实归档）

首次部署 `0.0.429`（`b104fb1b3`）时容器启动 FATAL 重启：
- **原因**：`MigrateApiduoAuthTables()` 对废弃旧表结构体 `legacyUserAuthIdentity`（未写 `type:varchar` tag）执行了 `AutoMigrate`，GORM 生成 `ALTER TABLE user_auth_identities MODIFY COLUMN provider longtext`，而 `provider` 列带索引，MySQL 报 `1170 BLOB/TEXT column used in key specification` 拒绝执行导致启动退出。
- **处置**：MySQL 直接拒绝了该 DDL，旧表结构**零破坏**。立即在约 5 秒内切回 `0.0.428` 恢复健康。随后提交 `edd289e21` 改为只 `AutoMigrate` 新表 `user_identities`、旧表仅 `HasTable` 时读取，新装不再创建旧表，并补充回归测试（`TestApiduoAuthMigrationNeverAutoMigratesLegacyTable`）。

## 4. 线上端到端测试结果

### 4.1 接口级 E2E（loopback 沙箱内 + 公网 HTTPS 超管测试）

全部通过（共 36 项接口断言）：

- **隔离与加密**：loopback `sandbox_mode=true`、公网 `sandbox_mode=false`；`text/plain` 请求 415；手机号登录自动建号 `username` 不含手机号；DB 中 `subject_masked` 为脱敏串、`subject_cipher` 非明文、`auth_flows.payload` 不含明文手机号、`external_identity_claims` 为 0 行。
- **手机号策略**：自助 `phone/unbind` 返回 403（密码登录后依然 403）；新绑 `<24h` 手机号 `wechat.bind` 短信 step-up 被 24h 冷却拦截（400）；首设密码豁免生效且设密后上游密码登录可用。
- **微信接口全链路**：扫码 → callback → redeem → handoff → 补手机号自动建号（同一账号同时有 `mobile` 与 `wechat_open` 两行 `user_identities`，`external_identity_claims` 为 0）→ 二次扫码直登。
- **休眠闸安全回归**：构造 `LastVerifiedAt` 在 200 天前且有资产/密码的账号 → 短信验证只返回 `dormant_verify` 不签发 token；`methods` 只含 `password` 不含 `sms`；攻击者调 `device/sms/send` 和 `device/verify(method=sms)` 均被拒绝；用正确密码作为独立因子验证通过。
- **超管公网 HTTPS 接口（14 项全过）**：临时 Root 登录 → 无 `X-Security-Proof` 返回 403；错误密码 proof 拒绝；正确密码 proof 换绑手机号成功；proof 重放拒绝；目标用户旧会话在超管换绑后被强制失效；超管按行 ID 强制解绑手机号成功且 DB 行清零。

### 4.2 真浏览器 E2E（Playwright + Chrome）

截图归档在 `docs/apiduo/e2e-passport-0.0.429/`：

- 公网 `https://apiduo.cn/sign-in` 未开启沙箱时不显示短信登录入口（`01-public-signin.png`）。
- 临时 Root 在公网密码登录正常；后台 `/system-settings/site/phone-auth` 正常渲染不被路由守卫重定向；「超管：管理用户手机号与登录身份」卡片完整显示（`02-admin-super-card-clean.png`，顶栏版本 `0.0.433`）。
- loopback 沙箱前端手机登录：填手机号 → 发送验证码 → 沙箱码自动回填 → 登录进入控制台（`03`–`05` 截图）。
- loopback 沙箱前端微信全链路：微信 Tab → 扫码确认页 → 自动弹出「验证手机号以继续」→ 发码 → 确认后登录跳转 `/dashboard/overview`，**登录后 0 个非 refresh 的 4xx/5xx 响应、0 个会话过期 toast、`resume_pending_id` 为 null**（`11-wechat-final-clean-dashboard.png`）。
- 公网 HTTPS 下会话持久化验证：密码登录后刷新页面保持登录，`POST /api/user/auth/refresh` 用 Cookie 换 token 返回 200。

## 5. 测试收尾与最终线上状态

- **沙箱已彻底关闭**：从 `/www/data/apiduo-cn/.env` 删除 `APIDUO_AUTH_SANDBOX` 并仅重启 `apiduo-cn`；公网和 loopback 的 `site-config` 均实测 `sandbox_mode: false`、`auth_methods: ["password"]`，容器内无 `APIDUO_AUTH_SANDBOX` 环境变量。`APIDUO_PHONE_PEPPER` 保留。
- **测试数据已精确清理**：只删除了本次测试创建的 17 个账号（删除前逐行核对 `id`、随机 `uXXXXXXXX` 用户名或临时 `tmp_ui_root_01994` 名），关联清理 `user_identities`/`user_sessions`/`auth_flows`/`tokens`/`user_access_tokens`/`logs` 等。最终 `users = 115`、`user_identities = 0`、`external_identity_claims` 中 `ap_*` 为 0、`apiduo_model_contracts = 20` 行完好（其他并行会话测试账号未受影响）。
- **临时资源回收**：本地 SSH `-L 18099` 隧道已关闭；服务器临时测试脚本保留在 `/tmp` 未影响服务。
- **健康终态**：
  - 公网 `/api/status`：`version="0.0.433"`，`success=true`。
  - 容器：`healthy`、`restarts=0`、`oom_killed=false`；MySQL/Redis/ClickHouse 未重启。
  - `preflight.sh`：**`OK=44 WARN=0 FAIL=0`**。
  - Nginx access log（16:00 至 16:07）：228 个请求，**5xx = 0**。

## 6. 运维注意（回滚须知）

新表 `user_identities` 在正式开启手机/微信登录后会写入绑定关系。若回滚到 `0.0.430` 之前的版本（只读 `user_auth_identities` 旧表），旧二进制将看不到新表绑定。因此**回滚旧版前必须先关闭短信与微信登录开关**（且 `0.0.430` 起已兼容读取新表）。当前沙箱关闭且 PNVS/微信凭据未配置，公网默认仅密码登录，不受影响。
