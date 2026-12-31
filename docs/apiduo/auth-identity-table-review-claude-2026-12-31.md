# 评审报告：apiduo 身份数据模型与「用户名是否以手机号为准」

## 1. 结论速览

1. **建表**：新建单表 `user_identities` 作为自研登录身份的唯一真源，`users` 一列不加（方案 A）。旧表 `user_auth_identities` 停用留空。
2. **停止双写 `external_identity_claims`**。它挡多 AppID，而且「硬删自动释放」在现实现里并不成立（见 Q1）。
3. **手机号放身份表**：`HMAC-SHA256` 盲索引 + `AES-256-GCM` 密文，不存明文，也不存脱敏串（展示时解密再打码）。
4. **实名**：独立三表，绝不进 `users` 或 `user_identities`；现在不建，功能开发时再建。
5. **username**：保持随机 `uXXXXXXXX`。反对 (a)(b)，赞成 (c) 的前半；「手机号 + 密码登录」现在不做。
6. **display_name**：趁 0 行，默认值去掉手机尾号。
7. **未来登录方式**：自研 provider(手机、微信开放平台、Apple、支付宝、跨库 Passport)一律进 `user_identities`；Google、通用 OAuth/OIDC 直接用上游 `user_oauth_bindings`。
8. **「手机号是自然人主锚点」这句话要改**：手机号是可回收的登录标识，自然人锚点是 KYC 主体，库内锚点是 `users.id`。自助 `phone/unbind` 下线，只留换绑。
9. **先修安全问题**：S1 为 P0；S2、硬删孤儿行、微信自助绑定缺 step-up 为 P1；S3 不可利用。
10. **上游改动**：0 文件、0 块，全部落在 `apiduo_*` 自有文件。

本次只读代码，没有运行任何东西。下列几项我没有核实：

- GORM `AfterDelete` 钩子在软删路径上是否带着 `Id` 触发（需三库实测）。
- 生产 MySQL 的版本。
- `router/apiduo_auth_routes.go` 里 admin 路由组挂的鉴权中间件。
- 前端是否暴露了改 username 的入口。
- `HasActiveExternalClaim` / `GetExternalClaimOwner` 是否还有调用点。

## 2. 四个问题逐一论证

### 疑点核实

**疑点 1：`(provider, user_id)` 唯一约束会挡第二个微信 AppID，属实。**

- `external_identity_claim.go:23-25` 定义了该唯一索引。
- `ClaimExternalIdentityWithTx` 用 `OnConflict DoNothing` 插入，第二个 openid 命中用户槽位冲突后不落行。
- 随后 `:50-53` 按 subject 查不到，返回 `ErrExternalIdentityAlreadyClaimed`，前端显示「已绑定到其它账号」，文案还是错的。
- 自研表自己的 `idx_uai_user_provider`(`apiduo_user_identity.go:60-61`)同样会挡。

各 provider 的 subject 作用域需要纠正一处：

| provider | subject 作用域 | namespace 应取 |
|---|---|---|
| 微信 openid | 按 AppID | AppID |
| 微信 unionid | 按开放平台账号 | 开放平台账号标识 |
| Apple `sub` | 按开发者 Team，不是按 client_id | Team ID |
| Google `sub` | 全局唯一 | 固定值 |
| 通用 OIDC | 按 issuer | issuer 的内部短 key |

**疑点 2：双写是不一致源，且文档声称的两个好处都不成立。**

- **「索引里不存 PII」不成立。** `MobileSubjectHash`(`:115-118`)是无密钥 SHA-256，前缀是公开常量。大陆手机号空间不到 10¹⁰，单卡 GPU 秒级穷举。
- **同一份可逆哈希散落三处**：`external_identity_claims.subject`、`uai.subject_hash`、`auth_flows.payload`(`apiduo_auth_common.go:333-334`，后者还带明文手机号)。
- **「硬删自动释放」不成立**，详见 Q1。

`Subject` 明文的读取点共 7 处，全部是手机号；微信 openid 明文没有任何读取方：

| 位置 | 用途 |
|---|---|
| `apiduo_auth_stepup.go:121,131,134` | step-up 发码与脱敏 |
| `apiduo_auth_stepup.go:529,538,539` | 设备短信发码与脱敏 |
| `apiduo_auth_wechat.go:387` | 脱敏展示 |
| `apiduo_auth_sms.go:719-720` | 密码不得包含手机号 |
| `apiduo_auth_sms.go:744` | `/me` 脱敏 |

改法是把这 7 处换成 `identity.DecryptSubject()`。不需要、也不应该在 `users` 上加手机号列。

**疑点 3：解绑与「主锚点」自相矛盾。**

`ApiduoAuthPhoneUnbind`(`apiduo_auth_sms.go:555-605`)只要求还有别的登录方式。走「绑手机建号 → 设密码 → 解绑」就得到无手机号账号，总纲 §2.1「不建无手机号小号」被绕过。

如果 `username = 手机号`，后果更糟：

- 解绑或换绑后 username 要么残留旧号，要么必须改名。
- username 唯一索引(`user.go:81`)把软删行也算在内。上游自己就按这个语义处理：`CheckUserExistOrDeleted` 用 `Unscoped`(`user.go:287-309`)，提示「已存在或已被删除」。
- 结果是注销过的手机号被二次放号后，新机主永远注册不了。

**疑点 4：五个概念必须拆开。**

| 概念 | 性质 | 载体 |
|---|---|---|
| 登录标识 | 多对一、可变、可回收 | `user_identities` 行、username、email |
| 库内锚点 | 不可变、不作凭据 | `users.id` |
| 显示名 | 不唯一、可随意改、不参与查找 | `display_name` |
| 登录用户名 | 唯一、用户可改的密码登录别名 | `users.username` |
| 自然人实名 | 一人一主体、强敏感、与登录解耦 | KYC 表 |

混为一谈的具体 bug：

- **PII 外溢**：username 会进 Redis 用户缓存和请求上下文(`user_cache.go:26,49`)，也会进登录审计(`controller/user.go:152`)和管理审计参数(`:707,794,977`)。手机号一旦当 username，就散落到这些地方。
- **抢占**：`UpdateSelf` 允许用户自助改 username，只校验 `max=20`(`controller/user.go:886-896,942`)。任何人都能把 username 改成别人的手机号，之后按 `username=手机号` 建号会撞唯一索引。
- **串号**：用手机号当跨站 subject，二次放号后新机主继承旧机主在其它站的账号。

### Q1：建不建表，手机号放哪

**选 A：独立身份表，`users` 不动。**

- **手机号没有热路径读需求。** 转发链路只读 `UserBase` 缓存，手机号只在登录和换绑时读，冗余到 `users` 没有性能收益。
- **加列的泄露面在管理端。** `ToBaseUser`(`user.go:117-131`)、`GetSelfUserById`(`:531-537`)、`buildSelfUserData`(`controller/user.go:516-548`)都是显式白名单，新列不会从这三处漏。但 `GetAllUsers` / `SearchUsers` / `GetUserById(false)` 只 `Omit` 两列(`user.go:424,493,516`)，新列会随整行进管理列表 JSON。
- **加列要占上游 1 块，换不到任何东西。** 回滚本身兼容(旧二进制忽略多余列)，但没有理由付这个合并成本。

**「硬删自动释放」为什么不成立：**

- `deleteUserAuthenticationData`(`user.go:1046-1063`)只删 claim，不删 `user_auth_identities`。
- `CleanupOrphanUserAuthIdentities` 全仓库没有调用点。
- 硬删后同号再注册：claim 成功，但 `tx.Create` 撞 `uk_uai_provider_subject`，返回 `ErrMobileAlreadyBound` 并提示重发。这个号永久注册不了。
- 软删(用户自助注销)同样永久占号：claim 行指向已删用户，文档 §3.2 明确不自动释放。

### Q2：目标结构

**登录方式层：**

- **不再给 `users` 加列。** 上游已有的 `github_id` 等列和 `user_oauth_bindings` 原样保留，不迁移、不桥接写入。
- **`HasAnyOtherLoginMethod` 改成注册表驱动。** 每个 provider 声明「能否独立登录」和「当前是否启用」，未知 provider 不计数(fail-closed)。
- **现实现的两个漏判**(`apiduo_user_identity.go:382-421`)：
  - 旧 OAuth 列和 passkey 不看是否启用，只剩一个已停用的 GitHub 绑定也能解绑手机，把自己锁死。上游同类函数是按启用快照判的(`account_security.go:62-113`)。
  - passkey 与 `user_oauth_bindings` 的查询错误被吞掉。
- **反向缺口**：上游 `UnbindUserOAuthForSession` 不认识自研身份，「手机 + 自定义 OAuth」用户解绑不了 OAuth。这是可用性问题，方向是 fail-closed，不值得为它改上游。

**多 AppID 与 UnionID：**

- 登录只按 `(provider, namespace=AppID, openid)` 匹配。
- unionid 存 HMAC 到 `link_key`(非唯一索引)。
- 只在两个 AppID 被配置为同一开放平台账号时，才把新 openid 自动挂到同一用户；其余情况走手机号验证。

**实名层：**

- 不进 `users`，也不进 `user_identities`。登录身份可解绑、可回收，实名不可以。
- 一证几户用代码在事务内数行数控制(第一版 N=1)，不用数据库唯一约束。
- 注销后关联置 `released`、不占名额，主体与流水保留。留存期限需法务确认，我没有依据给数字。
- 证件号默认只存 HMAC 和脱敏串，密文列可空。人脸只存供应商流水号。
- 实名的 HMAC 密钥与手机号 pepper 分开。
- 明文不进 `auth_flows`、审计、`SysLog`、管理列表接口。

### Q3：username 是否以手机号为准

| 含义 | 结论 |
|---|---|
| (a) username 就是完整手机号 | 反对 |
| (b) 仅初始默认为手机号或尾号，可改 | 反对 |
| (c) username 保持随机，display_name 另设 | 赞成；其中「手机号 + 密码登录」暂不做 |

- **(b) 为什么也不行**：默认值就是大多数人的终值，(a) 的问题全部保留，还多出抢占。
- **总纲 L77 结论成立，理由写偏了。** 拿到二次放号号码的人走的是短信登录，不需要猜 username。真正成立的理由有三条：
  - **撞库**：国内泄露库以手机号为键，`username=手机号` 等于把用户名公开。上游密码登录只有按 IP 的共享限流桶(文档 L55)，我没看到按账号的锁定。邮箱登录(`user.go:1077-1079`)已有同类风险，但手机号空间更小、泄露库更全。
  - **生命周期**：号码可回收，却被塞进一个含软删行的唯一列。
  - **PII 外溢**：见上。
- **软删核实**：`ValidateAndFill` 的 `DB.Where("username = ?").First`(`user.go:1076`)因 `DeletedAt` 字段自动带软删过滤，已删账号登不了。唯一索引仍含软删行，占坑属实。
- **「手机号 + 密码登录」若将来要做**，前置条件是按账号限速，并禁止 username 取手机号形态。后者要动上游 `UpdateSelf`，或用 `User` 更新钩子(未验证)。
- **跨库 Passport**：`sub` 用中心库 `users.id` 的十进制串。手机号只作 `phone_number` claim，用于一次性显式认领，不作关联键。
- **客服按手机号找人**：自有 `POST /api/apiduo/admin/users/by-phone`，按盲索引精确查，返回 `user_id` 和打码号，不改 `SearchUsers`。

## 3. 推荐 schema

```go
// model/apiduo_user_identity.go
type UserIdentity struct {
	Id             int64     `json:"id" gorm:"primaryKey"`
	UserId         int       `json:"user_id" gorm:"not null;uniqueIndex:uk_uid_user_slot,priority:1"`
	Provider       string    `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:uk_uid_subject,priority:1;uniqueIndex:uk_uid_user_slot,priority:2"`
	Namespace      string    `json:"namespace" gorm:"type:varchar(64);not null;default:'';uniqueIndex:uk_uid_subject,priority:2;uniqueIndex:uk_uid_user_slot,priority:3"`
	SubjectHash    string    `json:"-" gorm:"type:char(64);not null;uniqueIndex:uk_uid_subject,priority:3"`
	SubjectCipher  string    `json:"-" gorm:"type:varchar(512);not null;default:''"` // base64(nonce|ct|tag)
	KeyVersion     int       `json:"-" gorm:"not null;default:1"`
	LinkKey        string    `json:"-" gorm:"type:char(64);not null;default:'';index:idx_uid_link"` // HMAC(unionid)
	VerifiedAt     int64     `json:"verified_at" gorm:"not null;default:0"`
	LastVerifiedAt int64     `json:"last_verified_at" gorm:"not null;default:0"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}
```

- **`SubjectHash`** = `HMAC-SHA256(K_idx, provider \x00 namespace \x00 subject)`。`K_idx` 从 `APIDUO_PHONE_PEPPER` 派生独立子密钥，与限流哈希(`service/apiduo_auth_risk.go:46-49`)分域。
- **`SubjectCipher`** 用 AES-256-GCM，密钥是新环境变量(如 `$APIDUO_IDENTITY_ENC_KEY`)，AAD 取 `provider|namespace`。所有 provider 都存，用途是 pepper 轮换时重算盲索引。
- **`Namespace`** 取值：手机 `''`、微信 AppID、Apple Team ID、Passport issuer 的内部短 key。只放内部受控的 ASCII 短值，不放 URL。
- **两条唯一约束的语义**：`uk_uid_subject` 保证外部身份全局单属主；`uk_uid_user_slot` 保证每账号每槽位一个。
- **三库兼容**：
  - 最长索引 `(32+64+64)×4 = 640` 字节，低于旧行格式的 767 上限。
  - PostgreSQL 的索引名在 schema 内全局唯一，所以用了 `uid_` 前缀。
  - 没有布尔默认值，没有 JSON 类型。
- **保护范围要说清**：HMAC 加密文只防「只泄露数据库」；应用机被拿下，密钥和库一起丢。

实名三表(现在不建)：

```go
type KycSubject struct { // 证件主体
	Id           int64  `gorm:"primaryKey"`
	SubjectType  string `gorm:"type:varchar(16);not null;uniqueIndex:uk_kyc_subject,priority:1"` // person|enterprise
	IdType       string `gorm:"type:varchar(16);not null;uniqueIndex:uk_kyc_subject,priority:2"`
	IdHash       string `gorm:"type:char(64);not null;uniqueIndex:uk_kyc_subject,priority:3"` // HMAC，独立密钥
	NameCipher   string `gorm:"type:varchar(512);not null"`
	IdCipher     string `gorm:"type:varchar(512);not null;default:''"` // 默认不存
	NameMasked   string `gorm:"type:varchar(64);not null"`
	IdMasked     string `gorm:"type:varchar(32);not null"`
	KeyVersion   int    `gorm:"not null;default:1"`
	CreatedAt    int64
}
type UserKycLink struct { // 用户↔主体，一用户一行
	Id         int64  `gorm:"primaryKey"`
	UserId     int    `gorm:"not null;uniqueIndex:uk_kyc_link_user"`
	SubjectId  int64  `gorm:"not null;index:idx_kyc_link_subject"`
	Status     string `gorm:"type:varchar(16);not null"` // pending|verified|rejected|expired|released
	Level      int    `gorm:"not null;default:0"`        // 2要素/3要素/人脸
	VerifiedAt int64
	ExpiresAt  int64
	UpdatedAt  int64
}
type KycVerification struct { // 只增流水
	Id         int64  `gorm:"primaryKey"`
	UserId     int    `gorm:"not null;index:idx_kyc_ver_user"`
	SubjectId  int64  `gorm:"not null;default:0"`
	Channel    string `gorm:"type:varchar(32);not null"`
	VendorRef  string `gorm:"type:varchar(128);not null;default:''"`
	Result     string `gorm:"type:varchar(16);not null"`
	ReasonCode string `gorm:"type:varchar(64);not null;default:''"`
	CreatedAt  int64
}
```

## 4. 迁移与代码改动清单

**迁移(全部在自有文件，上游 0 文件 0 块)：**

1. `MigrateApiduoAuthTables()`(已挂在 `model/apiduo_coding_plan.go:601`)追加 `AutoMigrate(&UserIdentity{})`。
2. 同函数内做幂等回填：把 `user_auth_identities` 的行重算 HMAC、加密后写入新表，再删掉 `external_identity_claims` 里 `ap_mobile` / `ap_wx_open` 的行。不要依赖「生产 0 行」，沙箱和测试库有数据；上线前执行 `SELECT COUNT(*)` 留证。
3. 旧表保留不删，下个版本再处理。
4. 按 `AGENTS.md`，schema 变更须在真实 SQLite、MySQL、PostgreSQL 上各做一次全新库和一次升级库验证，启动两遍确认幂等。

**回滚代价：** 新版本绑定的手机号对 0.0.426 不可见，回滚后同号会再建一个账号。回滚时必须先在后台关闭短信和微信登录开关。

**`model/apiduo_user_identity.go`：**

| 函数 | 改动 |
|---|---|
| `MobileSubjectHash` / `WechatSubjectHash` | 合并为带密钥的 `IdentitySubjectHash` |
| `FindUserAuthIdentityBySubject` | 按 `(provider, namespace, hash)` 查 |
| `PutUserAuthIdentityWithTx` | 去掉 claim 调用；重复键判断改 `errors.Is(err, gorm.ErrDuplicatedKey)`，替换 `:361` 的字符串匹配(`database_error.go:60` grep 显示已开 `TranslateError`，未读上下文) |
| `DeleteUserAuthIdentityWithTx` | 按行 id 删 |
| `BindOrReplaceMobileWithTx` | 原地更新 hash、密文、`verified_at` |
| `HasAnyOtherLoginMethod` | 按 Q2 重写 |
| `TouchMobileLastVerified` / `TouchIdentityLastVerified` | 换表 |
| `CreatePhoneUserWithTx` `:462-469` | `display_name` 改为不含手机尾号 |
| `HasActiveExternalClaim` / `GetExternalClaimOwner` | 确认无调用点后删除 |
| `ErrLastLoginMethodRemain` | 删除，控制器实际用的是上游 `ErrLastLoginMethod` |

**生命周期：**

- 硬删：删除该用户的身份行。
- 软删：保留 180 天后释放，防「注销再注册」刷新人额度。
- 实现用自有文件里的 `User` 删除钩子(待三库验证)，加每日清扫兜底，把现成的 `CleanupOrphanUserAuthIdentities` 接上。

**控制器：**

| 文件 | 位置 |
|---|---|
| `apiduo_auth_sms.go` | `mobileLastActiveUnix`、`ApiduoAuthSMSVerify`(`:240,330-336,344`)、`validateStrongPasswordForUser`(`:719`)、`ApiduoAuthMe`(`:733-750`，微信改为返回列表) |
| `apiduo_auth_sms.go` | `ApiduoAuthPhoneUnbind` 自助入口下线，只留管理员解绑 |
| `apiduo_auth_stepup.go` | `:112-134`、`:206,257-261`、`:520-539` 改为解密取号 |
| `apiduo_auth_wechat.go` | `:341-342,361,387`、`:442-443`、`:558,582-591`、`:748,767-770`；`ApiduoAuthWechatUnbind` 需指定行 |
| `apiduo_auth_admin.go` | `ApiduoAdminAuthIdentityDelete` 换表；新增 by-phone 查询 |
| `apiduo_auth_common.go` | `smsFlowPayload`(`:333-334,402-403`)的 hash 换新算法 |
| `controller/apiduo_auth_test.go:62` | 测试夹具换表 |

**前端：** `account-security-dialog.tsx:51,291` 和 `api.ts:452-454` 去掉解绑手机入口；`/me` 的微信字段改列表。

### 安全问题与优先级

| 编号 | 结论 | 优先级 |
|---|---|---|
| S1 | 属实 | P0，独立热修，先于模型改造 |
| S2 | 属实 | P1 |
| S3 | 不可利用 | 清理即可 |
| 新增 A | 微信自助绑定无 step-up | P1 |
| 新增 B | 管理员解绑无层级校验 | P2 |

**S1：休眠闸可被完全绕过。**

- `ApiduoAuthDeviceSMSSend` 在 `apiduo_auth_stepup.go:515` 直接丢弃挑战载荷，不看 `Kind`。
- `ApiduoAuthDeviceVerify` 的 `case "sms"`(`:590-628`)同样不看，`:642` 还刷新 `LastVerifiedAt`。
- 有密码的账号也中招：攻击者直接调 `device/sms/send`，不必理会返回的 `methods`。
- **补丁**：两处加 `chFlow.Intent != model.PhoneSceneDeviceSMS` 即拒绝，写法参照 `apiduo_auth_wechat.go:438`。
- `availableStepChallengeMethods`(`apiduo_auth_sms.go:153`)对 `dormant` 不再兜底返回 `sms`。
- **代价**：只有手机号、无独立因子、有资产的休眠账号只能走人工核验。这正是休眠闸的本意，接受。

**S2：创建挑战失败时直接登录。**

- `apiduo_auth_wechat.go:658-672`，`CreateAuthFlow` 出错后落到 `:672` 的 `setupLogin`；`:656` 的随机 ID 错误也被忽略。
- **补丁**：出错即 `writeAuthFlowError` 并返回；把建挑战并入 `:627` 的事务，与 `apiduo_auth_sms.go:260-275` 一致。

**S3：`wx_resume_pid` 是死 Cookie，绑定链路不存在串绑。**

- `web/src` 里没有任何读取方，前端用的是 `sessionStorage.resume_pending_id`。
- `pending_id` 只是定位符，真正的 token 在 HttpOnly 的 `__Host-wx_pending_<id>` 里。
- `ExpectedUserID` 由服务端写入：来自短信验证通过的号主(`apiduo_auth_wechat.go:622-625`)或发起绑定的会话(`:802-804`)。
- `ApiduoAuthWechatPendingBind`(`:686-693`)和 `ApiduoAuthWechatBindConfirm`(`:744,760-761`)都校验用户与 `AuthVersion`，后者在事务内重读并消费。
- **处理**：删掉 `apiduo_auth_stepup.go:652` 和 `apiduo_auth_wechat.go:473` 两处写 Cookie。

**新增 A：微信自助绑定不需要再认证。**

- `validStepUpActions`(`apiduo_auth_stepup.go:27-33`)里没有 `wechat.bind`。
- `bind/start → bind/confirm` 只要会话。会话被劫持就能挂上攻击者的微信，成为长期登录方式。
- **补丁**：自助绑定路径的 `ApiduoAuthWechatBindConfirm` 要求 `wechat.bind` grant；补绑手机后的那条分支刚完成完整登录，可豁免。

**新增 B：`ApiduoAdminAuthIdentityDelete` 无层级校验。**

- 处理函数(`apiduo_auth_admin.go:89-139`)没有 `canManageTargetRole`，也没有 `requireAdminUserProof`。
- 上游同类操作两者都有(`controller/user.go:777-785`)。
- 路由组的中间件我没读，如果那里已限定 root 则降级。

### 对 Codex 四条主张的表态

| 主张 | 表态 | 修正 |
|---|---|---|
| 1 独立身份表、停双写 | 同意 | 不必并存读旧表，回填后直接切。硬删孤儿行、清理函数无调用点均已核实 |
| 2 两条唯一约束 + HMAC + 密文 + 脱敏串 | 部分同意 | 约束语义对，但 `namespace_hash` / `slot_hash` 是过度设计，用显式 `provider` + `namespace` 列，运维可读，注册表也要用。不存脱敏串。不上 KMS，单密钥加版本号够用 |
| 3 username 随机、反对手机号、POST 查号 | 同意 | 补充：`UpdateSelf` 可自助改 username，是 (b) 方案的抢占入口 |
| 4 实名三表、暂不建 | 部分同意 | 不要 `UNIQUE(subject_id)`，一证几户用代码控制，否则企业多账号和注销后重新实名都被卡死 |

## 5. 明确反对的三件事

1. **`username = 手机号`，包括「只是初始默认值」。** 它把可回收的标识塞进含软删行的唯一列，把手机号带进缓存与审计，还给撞库和抢占开了门。
2. **往 `users` 加 `mobile` 或实名列，或继续「每加一个登录方式加一列」。** 管理列表整行返回，新列默认外泄；合并成本换不到任何读性能。
3. **用手机号做跨库 Passport 的 `sub`，或按手机号 / unionid 自动合并账号。** 号码回收后就是跨站接管。关联键只能是 `users.id`，手机号只用于一次性的显式认领。