# 用户表 / 登录身份 / 实名认证 数据模型三方评审汇总（2026-12-31）

参与方：Codex CLI（`gpt-6.3-astra`）、Claude Code（`claude-fable-5`）、WorkBuddy 主会话交叉核实。
原始报告：
- `docs/apiduo/auth-identity-table-review-codex-2026-12-31.md`
- `docs/apiduo/auth-identity-table-review-claude-2026-12-31.md`

评审时生产基线：apiduo.cn `0.0.426`（`7b03d748a`），`users = 115` 行，`user_auth_identities = 0` 行，`external_identity_claims` 中 `ap_mobile`/`ap_wx_open` 为 0 行（回滚清理后状态）。

## 一、三方一致结论（可直接拍板的部分）

1. **保留独立登录身份表，`users` 一行不加（方案 A）**
   - 网关 API 鉴权/计费热路径只读 `UserBase`（`model/user.go:117`、`model/user_cache.go:85`），手机号不在热路径上，塞进 `users` 没有性能收益。
   - `ToBaseUser` 和 `GetSelfUserById`（`user.go:531`）虽是列白名单不会自动泄露新列，但管理后台 `GetAllUsers`（`user.go:424`）/`SearchUsers`（`user.go:493`）只 `Omit` 密码和旧 access_token，新列会整行进入管理接口响应。
   - 改 `model/user.go` 增加上游合并面，当前该文件已有 18 处 `APIDUO:*:BEGIN` 标记，远超 `CONVENTIONS.md` 单文件 ≤3 块约束。
   - **0 上游文件、0 标记块改动**即可落地身份表重建（沿用 `MigrateApiduoAuthTables()`，挂在自有 `model/apiduo_coding_plan.go:601`）。

2. **未来登录方式不再往 `users` 加列，自研身份统一走一张身份表，并停止双写 `external_identity_claims`**
   - 上游 `external_identity_claims` 有 `UNIQUE(provider, user_id)`（`model/external_identity_claim.go:24`）和 `ClaimExternalIdentityWithTx` 的槽位校验：一个用户在同一 `provider` 下只能绑一个 subject。多品牌站微信 AppID1/AppID2（不同 openid）无法并存。
   - 上游 `HardDelete`（`deleteUserAuthenticationData`，`model/user.go:1046`）只清 `external_identity_claims`，不清自研 `user_auth_identities`；`CleanupOrphanUserAuthIdentities()` 全仓无生产调用点。硬删后手机号再注册会撞 `uk_uai_provider_subject` 永久报错。
   - 双写还用两套 provider 名（`mobile` vs `ap_mobile`），唯一归属应以自研身份表自己的唯一索引单表裁决。
   - 上游已有的 `github_id` 等 6 列、`user_oauth_bindings`（自定义 OAuth）、`external_identity_claims`（Telegram 等上游原生绑定）**原样保留、不迁移**。通用 OIDC/Google 若走上游自定义 OAuth 可继续用 `user_oauth_bindings`；自研 Apple/支付宝/多 AppID 微信/跨库 Passport 进自研身份表。
   - `HasAnyOtherLoginMethod`（`apiduo_user_identity.go:382`）改为注册表驱动：每个 provider 声明「能否独立登录」「当前是否启用」；排除本次解绑的具体行 ID；查库出错 fail-closed；不计入 TOTP/UnionID 关联。当前实现不看 OAuth/Passkey 是否启用且吞掉部分 DB error。

3. **`username` 绝不用手机号（包括「只是初始默认值」）**
   - 保持现在的随机 `uXXXXXXXX`（9 位 ≤ `UserNameMaxLength=20`），语义是「可修改的密码登录别名」；不可变锚点永远是 `users.id`。
   - 代码证据：
     - 普通用户 `PUT /api/user/self`（`controller/user.go:886-896,942`）可改 `username`，`UpdateWithTx`（`model/user.go:833`）的 `authChanged` 不含 username（不递增 `auth_version`、无 step-up）；管理员 `EditWithTx`（`user.go:889`）同样覆盖。任何人都能抢注别人手机号形态的 username。
     - `username` 单列 `unique;index`（`user.go:81`）不区分软删，`CheckUserExistOrDeleted`（`user.go:295`）用 `Unscoped()` 拦截历史占用：一旦号码换绑/注销并二次放号，新机主永久无法用该号作 username。
     - username 会写入 Redis 用户缓存（`user_cache.go:26`）、登录审计（`controller/user.go:152`）、后台表格（`users-columns.tsx`）、个人主页 `@username`（`profile-header.tsx:130`），把需脱敏的 PII 扩散到非敏感链路。
   - 总纲 L77「防二次放号猜中密码用户名」方向部分成立但非主因（二次放号者本来就能走短信登录）。真正的风险是撞库（国内泄露库以手机号为键，把手机号公开成密码登录名等于公开用户名）、软删占坑、PII 外溢、自助改名抢占。
   - `display_name` 建议默认值也去手机号尾号（如 `User` + 随机后缀），手机号脱敏只在账号安全页展示。
   - 「手机号 + 密码登录」P1 不做；未来若做，应在登录查找层用手机号盲索引解析 `user_id` 再验密码，且先做账号维度限速，**不是把手机号塞进 `username`**。

4. **实名认证独立建表，绝不进 `users` 或登录身份表；本轮不提前建 KYC 表**
   - 登录标识可换绑、解绑、回收；实名主体有独立生命周期（审核流水、认证等级、防重、留存、企业主体与法定代表人区分）。微信/手机号解绑不影响实名。
   - 两张核心表（可扩展为三表：主体 + 用户关联 + 流水）：
     - 主体表：证件类型 + 国家 + 独立密钥 HMAC 盲索引（唯一）、姓名密文（AES-256-GCM）、证件号密文（默认**不存**，确有复核需求才存）、姓名/证件脱敏串、密钥版本。
     - 关联表：`user_id` 关联主体、`status`（`pending/verified/rejected/expired/revoked/released`）、`level`（二要素/三要素/人脸）、`verified_at`/`expires_at`、对应流水 ID。一个用户只保留一条当前有效关联（`UNIQUE(user_id)`）。
     - 流水表：只增不改，记录 `request_id`（幂等）、渠道、供应商业务号哈希/脱敏引用、方法、结果码、原因码，不存身份证/人脸原图。
   - 密文/PII 不进 `auth_flows.payload`（默认保留 24h 后才清理）、不进 `SysLog`、不进普通用户列表接口。
   - 一证允许多少账号属于**业务策略**，建议在事务内按 `subject_id` 统计有效关联控制（第一版个人 N=1；企业账号独立建模或按政策放宽），不用硬编码 `UNIQUE(subject_id)` 把未来企业多账号和注销释放策略卡死（这是 Claude 对 Codex 的合理修正）。
   - 盲索引密钥、加密密钥均与手机号限流 pepper 分域（HKDF/不同 env key 派生）。

5. **跨库 Passport 的 `sub` 绝不用手机号**
   - 中心站以稳定、不复用的主体标识（`users.id` 十进制串或中心 `passport_subjects` 生成的随机 subject）作为 `sub`；跨库 RP 按 `(iss, sub)` 查本地身份。
   - `phone_number` 只作为辅助 claim 用于用户显式认领，绝不按相同手机号自动合并两个库的账号资产。

## 二、双方有分歧的点与我的裁定

| 议题 | Codex | Claude | 裁定 |
|---|---|---|---|
| 新表名 / 迁移方式 | 新建 `user_identities` 并存旧表 | 新建 `user_identities`，幂等回填后切读，不长期双读 | **新建 `user_identities`**，旧表 `user_auth_identities` 留作回滚观察一个版本，不双写。生产 0 行时无需回填，非生产有数据按脚本一次性转换并清掉 `ap_mobile`/`ap_wx_open` claim |
| 唯一键命名空间列 | `namespace_hash` + `slot_hash`（varchar 全哈希） | 显式 `provider` + `namespace`（varchar）+ `subject_hash` | **采纳 Claude 的显式 `provider` + `namespace`**。namespace 是受控短标识（`''` 手机、`AppID` 微信、`TeamID` Apple、配置 key 的 Passport issuer），运维可读且不需要额外哈希列；`subject_hash` 用 HMAC。两条唯一键：`UNIQUE(provider, namespace, subject_hash)` 与 `UNIQUE(user_id, provider, namespace)` |
| `slot` 语义 | 抽象 `slot_hash` | `(user_id, provider, namespace)` | 对手机/微信/OIDC 而言 `(user_id, provider, namespace)` 本身就是槽位（手机 namespace=`''` → 每用户 1 个手机号；微信 namespace=AppID → 每用户每 AppID 1 个），无需 `slot_hash` |
| 手机号密文与脱敏列 | AES-GCM 信封加密（DEK+KEK/KMS）+ `masked_value` 脱敏列 | 单密钥 AES-256-GCM（`APIDUO_IDENTITY_ENC_KEY` + key_version）+ 不存脱敏列，用时解密打码 | **采纳单密钥 AES-256-GCM + `key_version`，不上 KMS 复杂度；保留 `subject_masked` 脱敏列**。理由：7 处展示/判断脱敏时免解密；AAD 绑定 `provider|namespace|user_id` 防密文搬移；所有 provider 都存 `subject_cipher` 便于未来盲索引密钥轮换重算 HMAC |
| 手机号解绑 | 保留，但剩余登录方式必须可靠 | 自助 `phone/unbind` 下线，只留换绑；admin 可解绑 | **拍板前需产品确认（见第四节分歧点）**。技术上若保留解绑，剩余登录能力必须注册表精确计算，且 P1 不允许只剩微信作为唯一登录方式（微信登录含新设备短信验证依赖手机号） |
| 微信 UnionID | 独立 `wechat_union` 关联行 + `parent_id` | `link_key`（HMAC(unionid)，非唯一索引） | **简化为行内 `union_id_hash` 列 + 普通索引（不加唯一约束）**。UnionID 只做「提示同平台已有绑定关系」的关联信号，不自动合并账号、不单独作登录凭证；避免多一层 parent 行状态机 |
| 软删身份占用 | 软删保留占用，硬删同事务清理 | 软删保留 180 天后释放 | 第一版保守：**软删保留占用**（防注销再注册薅新人额度），提供管理员释放通道；硬删必须同事务删自研身份行（用自有 `User.BeforeDelete` hook 或 `cleanup` 兜底 + 每日清扫接上 `CleanupOrphan...`） |
| 实名一人几户约束 | `UNIQUE(subject_id)` + `UNIQUE(user_id)` | 代码计数控制，不加 `UNIQUE(subject_id)` | 采纳 Claude：**代码在事务内控制有效关联数**，DB 只加 `UNIQUE(user_id)` 保证一个账号一条有效实名档案 |

### 目标表 GORM Schema（裁定版）

```go
type UserIdentity struct {
    Id             int64  `json:"id" gorm:"primaryKey"`
    UserId         int    `json:"user_id" gorm:"not null;uniqueIndex:uk_uid_user_slot,priority:1"`
    Provider       string `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:uk_uid_subject,priority:1;uniqueIndex:uk_uid_user_slot,priority:2"` // mobile | wechat_open | apple | alipay | passport
    Namespace      string `json:"namespace" gorm:"type:varchar(64);not null;default:'';uniqueIndex:uk_uid_subject,priority:2;uniqueIndex:uk_uid_user_slot,priority:3"` // '' / AppID / TeamID / issuer_key
    SubjectHash    string `json:"-" gorm:"type:char(64);not null;uniqueIndex:uk_uid_subject,priority:3"` // HMAC-SHA256(K_idx, version \x00 provider \x00 namespace \x00 subject)
    SubjectCipher  string `json:"-" gorm:"type:varchar(512);not null;default:''"`                       // base64(nonce|ct|tag), AES-256-GCM
    SubjectMasked  string `json:"-" gorm:"type:varchar(64);not null;default:''"`                        // 展示用脱敏串，如 +86138****8000
    KeyVersion     int    `json:"-" gorm:"not null;default:1"`                                         // 加密密钥版本
    UnionIdHash    string `json:"-" gorm:"type:char(64);not null;default:'';index:idx_uid_union"`       // 仅微信关联提示，不唯一、不单独登录
    VerifiedAt     int64  `json:"verified_at" gorm:"not null;default:0"`
    LastVerifiedAt int64  `json:"last_verified_at" gorm:"not null;default:0"`
    CreatedAt      time.Time `json:"created_at"`
    UpdatedAt      time.Time `json:"updated_at"`
}
```
三库兼容说明：最长复合索引字节数 `(32+64+64)*4 = 640`（< 767 旧行限制）；PG 索引名全 schema 唯一故统一 `uk_uid_` 前缀；无 boolean default / JSON 列 / 部分唯一索引；`SubjectHash` 是 64 位 hex 不受 MySQL 大小写排序规则影响；错误判定用 `errors.Is(err, gorm.ErrDuplicatedKey)`（已确认 `model/database_error.go:60` 开启 `TranslateError: true`）。

## 三、评审中额外挖出的已上线安全缺口（已逐行核实代码）

以下问题在 **0.0.426 现网代码**里已经存在，与改不改表无关，建议先于模型重构独立热修：

| 级别 | 位置 | 问题（已核实） | 最小修复 |
|---|---|---|---|
| **P0** | `controller/apiduo_auth_stepup.go:505-641`（`ApiduoAuthDeviceSMSSend` 与 `ApiduoAuthDeviceVerify` `case "sms"`） | 两处都不检查 `chp.Kind` / `chFlow.Intent`。任何触发 `kind="dormant"` 休眠挑战的账号（哪怕有密码、绑了微信），攻击者直接调 `POST /device/sms/send` 就能绕过 `methods` 给同一手机号发码，再用 `method="sms"` 调 `device/verify` 过关，并在 L642 刷新 `TouchMobileLastVerified` 重置 90 天计时。**90 天「必须独立因子」闸被完全架空。** 另外 `availableStepChallengeMethods`（`apiduo_auth_sms.go:153`）对无密码/无微信的 `dormant` 仍兜底返回 `sms` | `device/sms/send` 与 `device/verify` 的 `sms` 分支强制要求 `chFlow.Intent == PhoneSceneDeviceSMS`（或 `chp.Kind == "device_sms"`），`dormant` 直接拒绝短信分支；`availableStepChallengeMethods` 对 `dormant` 不兜底 `sms`（无独立因子提示联系人工/管理员恢复）。补回归测试：有密码的休眠账号用 sms 调 `device/sms/send` 和 `device/verify` 必须失败 |
| **P1** | `controller/apiduo_auth_wechat.go:653-673`（`complete-bind-phone` 老账号分支） | `shouldEnforceDormantGate` 为真时，`randomCookieID()` error 被忽略，`CreateAuthFlow` 返回 error 时 `if err == nil` 不进入直接落到 L672 `setupLogin(userA)`（fail-open）。此时事务已把 `pending.ExpectedUserID` 改成 `userA.Id` 且浏览器持有 `__Host-wx_pending_<id>`，可接着调 `bind/confirm` 绕过休眠闸甚至 MFA 风险策略完成绑定 | 改为 fail-closed：创建挑战失败即返回错误（或把建 `step_challenge` flow 放进上面同一事务，与 `apiduo_auth_sms.go:260-275` 一致）；`randomCookieID` error 必须处理 |
| **P1** | `controller/apiduo_auth_wechat.go` `ApiduoAuthWechatBindConfirm`（`wechat/bind/confirm`）+ `validStepUpActions`（`apiduo_auth_stepup.go:27-33`） | 会话内自助绑定微信（`bind/start` → `bind/confirm`）不要求 step-up（`validStepUpActions` 无 `wechat.bind`），只要劫持浏览器会话即可给受害者账号挂上攻击者微信作为长期登录方式。而换绑手机、解绑手机都有 grant | 自助绑定路径要求 `wechat.bind` step-up grant（密码/已有 Passkey/2FA；纯手机新绑受 24h 规则约束）；补绑手机流程那条已完成短信验证的分支可豁免 |
| P2 | `controller/apiduo_auth_admin.go:103-125`（`ApiduoAdminAuthIdentityDelete`） | 事务外按 `id` 查行、事务内按 `(user_id, provider)` 删除：多 AppID 后可能删错行 | 事务内重读锁定并按行 `id` + `user_id` 精确删除。路由组已挂 `middleware.RootAuth()`（`router/apiduo_auth_routes.go`），Claude 担心的角色层级缺失不成立 |
| P2 | `model/apiduo_user_identity.go:490-510`（`UserHasAssets`） | 查订阅/Token 的 DB error 被当作「无资产」返回 false（fail-open） | 返回 `(bool, error)`，查询失败按有风险处理（不放行休眠直通） |
| 清理 | `controller/apiduo_auth_stepup.go:652`、`controller/apiduo_auth_wechat.go:473` | `wx_resume_pid` 非 HttpOnly Cookie 前端无任何读取方（前端用 `sessionStorage.resume_pending_id`）。S3 跨用户串绑不成立：`pending_id` 只作定位符，真 token 在 HttpOnly `__Host-wx_pending_<id>`，`bind/confirm` 严格校验 `ExpectedUserID == identity.UserID` 与 `AuthVersion` | 删除两处无用 Cookie 写入 |

另注：`mobile/subject_hash` 当前是**无密钥普通 SHA-256**（`MobileSubjectHash` 固定前缀 + E.164，`model/apiduo_user_identity.go:115`）。大陆手机号空间约 10¹⁰ 且号段公开，数据库只读泄露即可秒级彩虹表反查全部手机号。改 HMAC（复用 `APIDUO_PHONE_PEPPER` 经 HKDF 派生独立索引子密钥，或新 env）+ AES-GCM 密文是必要的。同时 `auth_flows.payload`（`controller/apiduo_auth_common.go:333`）目前明文存 `phone_e164` 和 `subject_hash`，改造时应改为存密文或临时引用。

## 四、唯一需要产品拍板的点

**「手机号是主锚点」与「允许解绑手机号」互相矛盾：**
- 总纲写「手机号是自然人主锚点、不建无手机号账号」，但代码允许「手机注册 → 设密码 → `phone/unbind` 解绑手机号」，得到纯密码账号；`user_auth_identities` 也没有手机号了。
- 选择 1（Claude 倾向，贴合「主锚点」定位）：**手机号是必选锚点，只能换绑不能自助解绑**（后台管理员可强制解绑）。未来开放 Apple/Google 无手机号注册时再引入 `phone_required` 策略开关。
- 选择 2（Codex 倾向，更通用）：手机号只是登录方式之一，允许解绑，但前提是存在**其它可独立完成的登录方式**（密码 + 已启用 Passkey/已启用 OAuth 等，不能把 TOTP 当登录入口，P1 不建议只剩微信）。
- 跨库站注意：同一个 MySQL 库的所有品牌站必须同一版本同时切到新表，不能 A 站读旧表、B 站写新表。
