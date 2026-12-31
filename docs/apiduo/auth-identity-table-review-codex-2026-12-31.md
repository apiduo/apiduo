# apiduo 用户身份与实名认证数据模型评审

## 一、结论速览

**拍板采用方案 A，保留独立登录身份表，重新设计其唯一约束和敏感数据存储，`users` 不增加任何列。**

| 决策项 | 最终结论 |
|---|---|
| 账号唯一锚点 | 本库 `users.id`，跨库使用 Passport 签发的稳定 `sub` |
| 手机号 | 放独立身份表，E.164 规范化后使用密文存储、HMAC 盲索引查询 |
| `username` | 保留独立随机用户名，反对完整手机号、手机号尾号作为默认用户名 |
| `display_name` | 可修改昵称，默认建议 `User` 加随机后缀，手机号脱敏仅在安全页面展示 |
| 手机号 + 密码 | P1 不开放，未来有明确需求时增加独立登录标识解析层 |
| 微信、Apple、Google、支付宝、Passport | 统一进入带身份命名空间的登录身份表 |
| 上游 `external_identity_claims` | 保留上游用途，自研身份停止双写 |
| 实名认证 | 独立实名主体、账号关联、认证流水三张表，按需上线 |
| 手机号解绑 | 允许，但必须保留真正可用的独立登录方式 |
| 迁移方式 | 建新表、切换读写、保留旧表作为回滚边界，不改现有 `users` |
| 上游合并成本 | 核心模型重建可以做到新增上游文件改动为 0 |
| 上线优先级 | 先修休眠验证与身份生命周期问题，再扩大短信和微信登录开放范围 |

**我建议修改 Passport 总纲中“手机号是唯一自然人主锚点”这句话。** 手机号适合做中国大陆业务的首选注册入口、联系渠道和可验证登录标识，无法承担永久自然人身份的职责。

---

# 二、四个问题逐一论证

## Q1：要不要新建表？手机号到底放哪？

### 1.1 先拆开五个概念

从身份系统的第一性原理看，这五个概念具有不同的唯一性、生命周期、可变性和安全边界。

| 概念 | 推荐载体 | 是否唯一 | 是否允许变化 | 实际职责 |
|---|---|---|---|---|
| 数据库账号锚点 | `users.id` | 本库唯一 | 不允许 | 用户资产、权限、订单、API Key、订阅归属 |
| 登录标识 Identifier | `user_identities` | 身份命名空间内唯一 | 允许绑定、换绑、解绑 | 通过外部身份定位账号 |
| 登录用户名 Username | `users.username` | 本库唯一 | 保留上游现有修改语义 | 密码登录名、兼容上游展示与管理 |
| 展示昵称 Display Name | `users.display_name` | 不要求 | 允许 | 个人资料、页面展示 |
| 实名身份 KYC Identity | 独立 KYC 表 | 按证件和业务规则约束 | 需要受控重新认证 | 证明自然人或组织身份 |

此外还有一个独立概念，**凭据 Credential**。密码哈希、Passkey、TOTP 密钥属于凭据，不能与登录标识混淆。

手机号能够被运营商回收，微信可以解绑，Apple 账号可以迁移，邮箱可以变更，企业管理员可以交接。账号持有的资产和交易记录不能随这些标识转移。

建议将整个模型理解为：

```text
                       users
                ┌──────────────────┐
                │ id = 115         │
                │ username = u...  │
                │ display_name     │
                │ password         │
                │ auth_version     │
                │ 资产、角色、权限   │
                └────────┬─────────┘
                         │
          ┌──────────────┼───────────────────┐
          │              │                   │
          ▼              ▼                   ▼
   user_identities    上游认证体系         user_kyc_links
   ┌──────────────┐   ┌──────────────┐       │
   │ mobile       │   │ GitHub       │       ▼
   │ wechat A     │   │ Discord      │   kyc_subjects
   │ wechat B     │   │ OAuthBinding │       │
   │ Apple        │   │ Passkey      │       ▼
   │ Google       │   │ TOTP         │   kyc_verifications
   │ Passport     │   └──────────────┘
   └──────────────┘

   auth_flows 负责一次性验证过程
   user_sessions 负责登录会话
   审计系统负责记录操作事件
```

登录身份可以从零个扩展到多个。实名状态也有自己独立的生命周期。

**一个没有手机号、通过 Apple 注册、有 Passkey、已经完成个人实名认证的用户，在目标模型里应当完全合法。**

如果这种状态在数据库结构上无法表示，就说明模型提前把当前业务政策固化成了永久数据约束。

---

### 1.2 三个方案的取舍

| 评估维度 | A 独立身份表 | B `users` 加手机号列 | C 手机号双存 |
|---|---|---|---|
| 手机号精确查询 | 唯一索引一次查询 | 唯一索引一次查询 | 唯一索引一次查询 |
| 用户详情读取 | 按需额外查询 | 直接读取 | 直接读取 |
| 多 OAuth 扩展 | 优 | 差 | 优 |
| 无手机号账号 | 天然支持 | 依赖 NULL 语义 | 支持 |
| 换绑与解绑 | 独立事务 | 修改主用户记录 | 双处同步 |
| 敏感信息隔离 | 优 | 差 | 一般 |
| Redis 缓存兼容 | 无影响 | 需要审查 | 需要审查 |
| 上游合并成本 | 最低 | 高 | 高 |
| 数据一致性负担 | 一份归属 | 一份归属 | 两份归属 |
| 推荐程度 | **采用** | 拒绝 | 拒绝 |

我反对 B、C 的核心原因有三个。

**第一，手机号没有进入网关热路径的必要。**

apiduo 的高频业务是 API 请求鉴权、渠道分发、配额检查等。它们需要用户 ID、状态、分组和权限，通常不需要手机号。

需要手机号的业务主要是：

- 短信登录；
- 绑定和换绑；
- 账号安全验证；
- 手机号脱敏展示；
- 客服精确查询。

这些都属于低频管理面操作。为了节约一次索引查询，让所有用户对象长期携带手机号，没有收益上的合理性。

**第二，独立身份表的查询成本已经足够低。**

当前代码已经使用身份索引查归属，再按主键读取用户。

见 `model/apiduo_user_identity.go:272-289`、`controller/apiduo_auth_sms.go:240-250`。

目标查询可以直接写成：

```sql
SELECT i.user_id, i.id, i.verified_at, i.last_verified_at
FROM user_identities AS i
JOIN users AS u ON u.id = i.user_id
WHERE i.namespace_hash = ?
  AND i.subject_hash = ?
  AND u.deleted_at IS NULL
  AND u.status = ?;
```

这是一次身份唯一索引定位和一次用户主键关联。115 个账号的规模完全没有必要为这个查询引入冗余列。将来用户规模增长，也应先依据真实查询计划和延迟决定是否优化。

**第三，`users` 是上游高冲突、高传播范围的数据结构。**

当前 `model/user.go:79-115` 已经包含用户资料、六类外部身份字段、资产、设置、权限、认证版本等大量职责。

继续增加手机号、实名状态、认证渠道，会让 apiduo 的身份业务持续耦合上游最大的公共数据结构。

### 1.3 核实 `User`、Redis 和前端缓存的真实传播路径

这里有两处需要纠正背景中的假设。

#### 新增 `User` 字段不会自动进入所有缓存和接口

| 路径 | 实际代码 | 新增 `mobile` 字段的影响 |
|---|---|---|
| `GetAllUsers` | `model/user.go:403-435` | `Unscoped()`，只排除密码和管理令牌，新增字段可能被读取 |
| `SearchUsers` | `model/user.go:438-505` | 同样只排除两个字段，直接返回用户对象列表 |
| `GetUserById` | `model/user.go:507-519` | 全量查询或排除两个字段 |
| `GetSelfUserById` | `model/user.go:523-540` | 显式字段白名单，不会自动查询新字段 |
| `ToBaseUser` | `model/user.go:117-130` | 显式构造 `UserBase`，不会自动复制新字段 |
| Redis 用户缓存 | `model/user_cache.go:16-41,85-100` | 有独立结构体、缓存版本、MAC |
| Redis 写入 | `model/user_auth_cache.go:48-88` | Lua `HSET` 明确枚举字段 |
| 登录响应 | `controller/user.go:159-224` | 调用 `buildSelfUserData` |
| 用户自身资料 | `controller/user.go:489-546` | 手动构造响应字段白名单 |

因此，`User` 上加一列并使用 `json:"-"`，技术上可以避免一部分直接 JSON 泄露。它仍会扩大数据库查询、内存对象、未来 DTO 修改和维护的敏感信息接触面。

另外，假如为了所谓高频读取，再把手机号塞进 `UserBase`，就要同步处理 Redis Lua 写入、读取、MAC 计算、缓存版本、滚动升级期间的新旧节点兼容。

这进一步削弱了方案 C 的价值。

#### 当前前端主认证链没有发现将完整 `user` 持久化到 localStorage

核实结果如下。

- `web/src/lib/auth-session.ts:132-141` 调用 `auth.setBundle(bundle)`。
- `web/src/stores/auth-store.ts:86-118` 使用普通 Zustand 内存状态保存 `bundle.user`。
- `web/src/lib/auth-session-sync.ts:9-10,55-56` 使用 localStorage 做跨标签页事件同步，写入后立即移除。
- `web/src/lib/frontend-cache.ts:5-12` 确实保留了 `user`、`uid` 旧键，但这是清理缓存时的保留名单。

在本次核对的 `web/src` 主认证路径中，**没有找到完整用户对象通过 `localStorage.setItem('user', ...)` 持久化的实现**。

这不影响最终选型。用户名已经进入 Redis、管理后台、用户资料、登录审计和前端内存状态，将完整手机号作为用户名依然会明显扩大传播范围。

---

## Q2：面向未来多登录方式和实名认证，目标表结构是什么？

### 2.1 现有身份表确实有两个独立的多 AppID 冲突点

上游 `external_identity_claims` 的定义位于 `model/external_identity_claim.go:21-25`：

```text
UNIQUE(provider, subject)
UNIQUE(provider, user_id)
```

`ClaimExternalIdentityWithTx` 在 `model/external_identity_claim.go:37-67` 还会显式核实：

- 当前 subject 是否属于该用户；
- 当前用户在此 provider 下认领的 subject 是否相同。

自研 `user_auth_identities` 在 `model/apiduo_user_identity.go:58-69` 又定义了：

```text
UNIQUE(user_id, provider)
UNIQUE(provider, subject_hash)
```

微信的哈希计算已经包含 AppID。

见 `model/apiduo_user_identity.go:120-123`。

假设用户 115 在两个品牌站绑定同一个微信：

| user_id | provider | AppID | OpenID | UnionID |
|---:|---|---|---|---|
| 115 | wechat_open | app-A | open-A | union-X |
| 115 | wechat_open | app-B | open-B | union-X |

第二次绑定会发生以下结果。

| 检查 | 结果 |
|---|---|
| `wechat_open` 下的 subject hash | 不同，可以区分 |
| 自研表 `(user_id, provider)` | **冲突** |
| 上游表 `(ap_wx_open, subject)` | 不同，可以区分 |
| 上游表 `(ap_wx_open, user_id)` | **冲突** |

**即使两个 OpenID 对应完全相同的 UnionID，也会冲突。** 当前 UnionID 没有参与身份归属判定。

而且多 AppID 绝非只改两个唯一索引就能完成。

现有单应用相关代码还包括：

- `service/apiduo_auth_risk.go:602-605,619-643`，从单套环境变量读取微信 AppID 和 Secret。
- `controller/apiduo_auth_wechat.go:116-159`，启动微信流程。
- `controller/apiduo_auth_wechat.go:162-200`，回调交换身份。
- `model/apiduo_user_identity.go:292-306`，按用户和 provider 取第一行。
- `model/apiduo_user_identity.go:372-378`，按用户和 provider 删除。
- `controller/apiduo_auth_sms.go:738-750`，用一个布尔值表示全部微信绑定。

未来需要把应用配置选择、回调验证、绑定查询、精确解绑、前端展示一起改成支持命名空间。

### 2.2 provider 太粗，需要增加身份命名空间

provider 表示认证技术或身份提供方类型，namespace 表示该身份标识实际具有唯一性的范围。

建议把它们分开。

| Provider | 身份命名空间输入 | Subject | 用户侧唯一策略 |
|---|---|---|---|
| `mobile` | 固定全局手机号命名空间 | 规范化 E.164 | 每账号一个当前手机号 |
| `wechat_open` | 具体 AppID | OpenID | 每账号每 AppID 一个 |
| `wechat_union` | 微信开放平台账号 | UnionID | 每账号每开放平台账号一个关联标识 |
| `oidc` | 经验证的 issuer | ID Token `sub` | 每账号每 issuer 默认一个 |
| `apple` | Apple issuer 与受信任开发团队范围 | Apple 用户标识 | 每账号每受信任身份范围一个 |
| `alipay` | 对应产品实际定义的标识作用域 | 官方返回的稳定用户标识 | 按已验证的作用域约束 |
| `passport` | Passport issuer | Passport 签发的 `sub` | 每账号每中心身份域一个 |
| 自定义 OAuth | 不可变的 provider 实例标识 | 经验证的外部用户 ID | 每实例默认一个 |

这里有一个重要细节需要纠正。

**Apple 的 `sub` 不能一概理解为“每个 client_id 各有一个”。**

Apple 官方明确说明，用户标识具有开发团队作用域，同一团队的应用可能共享用户标识，应用转让还有专门的标识迁移流程。`aud` 必须验证，但不能机械地将它当作所有 Apple 身份的唯一性边界。参见 [Apple 官方账号迁移说明](https://developer.apple.com/documentation/signinwithapple/bringing-new-apps-and-users-into-your-team)。

普通 OIDC 应遵守 `(iss, sub)` 身份语义。`aud`、`azp` 属于令牌接收方验证的一部分，不应随意扩大 subject 的唯一命名空间。不同客户端是否得到不同的 pairwise subject，由发行方的身份策略决定。参见 [OpenID Connect Core §5.7、§8](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability)。

如果在同一个 issuer 下确实需要一个本地账号绑定多个不同的 pairwise subject，将用户侧唯一槽位扩展到经过配置验证的 sector，外部归属仍然按照 `(iss, sub)` 保持唯一。

### 2.3 双表双写应该结束

现有设计的实际写入过程是：

```text
PutUserAuthIdentityWithTx
    ├── ClaimExternalIdentityWithTx
    │      └── external_identity_claims
    └── tx.Create
           └── user_auth_identities
```

见 `model/apiduo_user_identity.go:337-370`。

换绑在 `model/apiduo_user_identity.go:533-578`：

1. 校验会话；
2. 查现有手机号；
3. 删除旧 claim；
4. 创建新 claim；
5. 更新原身份行；
6. 增加 `auth_version`。

这里需要客观评价。

**同一个数据库事务内的双写和先删后插，本身不意味着存在已提交的中间空窗。** 只要事务正确回滚，旧 claim 可以恢复。

问题在于两张表都在表达同一份身份归属，且没有共享数据库约束保证两边永久一致。

实际代码也没有将上游 claim 作为登录时的必经权威检查。

- `FindUserAuthIdentityBySubject` 直接查询 `user_auth_identities` 并关联 `users`，见 `model/apiduo_user_identity.go:272-289`。
- `HasActiveExternalClaim`、`GetExternalClaimOwner` 分别定义于 `model/apiduo_user_identity.go:315-335`，本次未发现生产登录路径调用这两个函数。
- `externalClaimProviderForIdentity` 在 `model/apiduo_user_identity.go:125-130` 中将所有非手机号 provider 默认映射到微信。如果未来照现有模式增加 provider，存在错误归类的维护风险。

更关键的是硬删除。

`model/user.go:1026-1029,1046-1062` 确实会释放上游 claim、删除会话、Passkey、OAuth 绑定等数据，但没有删除 `user_auth_identities`。

自研的 `CleanupOrphanUserAuthIdentities` 定义于 `model/apiduo_user_identity.go:526-530`。本次仓库检索只找到定义，没有找到实际生产调用点。

因此总纲 `docs/apiduo/auth-architecture-passport-2026-12-31.md:96-103` 中关于硬删除天然解决身份占用的结论，只覆盖了上游 claim 表。

**自研身份表的唯一索引仍可能被孤儿记录占用。**

我的决定是：

- 保留上游 `external_identity_claims` 表和原有 Telegram 等逻辑；
- 保留上游 `user_oauth_bindings`；
- 自研新的 `user_identities` 自己承担唯一归属；
- 自研身份停止写入 `ap_mobile`、`ap_wx_open`；
- 用同事务删除和数据库唯一约束处理身份生命周期。

这样 apiduo 的手机号和微信各只有一个权威归属来源。

### 2.4 手机号/OpenID 明文实际被哪些地方使用？

核实结果如下。

| 文件及行号 | 当前用途 | 推荐调整 |
|---|---|---|
| `model/apiduo_user_identity.go:63-65` | 明文 `Subject`、`UnionId` | 删除明文列 |
| `controller/apiduo_auth_stepup.go:112-134` | 已绑手机号发送 step-up 短信 | 受控解密 |
| `controller/apiduo_auth_stepup.go:520-540` | 新设备验证短信 | 受控解密 |
| `controller/apiduo_auth_sms.go:719-720` | 检查密码是否包含手机号后八位 | 受控解密后在内存比较 |
| `controller/apiduo_auth_sms.go:741-746` | `/auth/me` 脱敏展示 | 直接读取脱敏列 |
| `controller/apiduo_auth_wechat.go:361-387` | 微信新设备页面展示脱敏手机号 | 直接读取脱敏列 |
| `controller/apiduo_auth_common.go:333-334,402-420` | 短信 flow 中保存完整手机号 | 使用短期加密载荷 |
| `controller/apiduo_auth_wechat.go:192-200,278,414,623-624` | 微信票据、handoff、pending 中保存 OpenID 和 UnionID | 尽早转为身份摘要或加密载荷 |

**持久化 OpenID 原文，目前没有发现像手机号发码那样必须反向取出的业务需求。** 已绑定微信登录主要使用 `WechatSubjectHash(appID, openID)` 查询。

手机号不同。只保留手机号哈希将无法向当前绑定手机号发送短信。

如果坚持把手机号移动到 `users.mobile`，确实可以由 step-up 查 `users` 取号，上述几个读点也能够改写。但这只是把可逆数据从一张表移到另一张，依旧需要解决加密、解密权限、缓存、查询和生命周期问题。

我的建议是将手机号加密后直接保留在独立身份表中。

另外，当前 `MobileSubjectHash` 是：

```go
sha256.Sum256([]byte("mobile-subject-v1:" + e164))
```

见 `model/apiduo_user_identity.go:115-118`。

这是带固定前缀的普通 SHA-256，并没有使用秘密密钥。手机号属于可预测、有限范围的标识，普通哈希不足以满足敏感身份标识的数据库泄露防护要求。

当前限流系统反而已经有合适的设计先例，`service/apiduo_auth_risk.go:45-48` 使用带 pepper 的 HMAC。

目标模型采用独立用途的 HMAC 密钥。身份查询、短信限流、实名查重分别使用不同的密钥域。

### 2.5 多微信 AppID 和 UnionID 怎么建模？

**OpenID 负责登录，UnionID 负责经过验证的同平台身份关联。**

微信不同应用的 OpenID 具有不同作用域。同一开放平台账号下的多个应用可以通过 UnionID 判断关联，且业务需要兼容回调没有 UnionID 的情况。参见[微信 UnionID 多应用身份说明](https://developer.cloud.tencent.com/article/2371501)。

推荐在统一身份表中区分两种记录。

```text
user_id = 115

wechat_open  | AppID-A      | HMAC(openid-A)  | login
wechat_open  | AppID-B      | HMAC(openid-B)  | login
wechat_union | OpenAccount-X| HMAC(unionid-X) | correlation
```

UnionID 关联行不具备独立登录资格。

绑定规则如下：

| 场景 | 处理 |
|---|---|
| AppID + OpenID 已存在 | 精确定位原账号 |
| OpenID 新，UnionID 已指向同一账号 | 用户完成原账号验证和明确绑定确认后追加 |
| OpenID 新，UnionID 已指向其他账号 | 拒绝自动绑定，进入账号归属处理 |
| 没有 UnionID | 仅按 AppID + OpenID 处理 |
| OpenID 归属和 UnionID 归属不一致 | 阻断自动操作，记录非敏感冲突审计 |
| 用户解绑 AppID-A | 仅删除 A 的登录身份 |
| 同一 UnionID 最后一个关联应用解绑 | 按策略同步释放关联行 |

在每条微信 OpenID 登录记录中保存对应 UnionID 关联行的 `parent_id`，可以准确判断是否还有其他应用在引用该关联。

我不建议仅凭 UnionID 命中就自动把另一个品牌站的微信身份追加到账户。尤其是涉及已有资产账号时，保留现有的登录、MFA、明确确认过程更稳妥。

### 2.6 如何与上游三套身份机制共存？

不建议现在把上游历史字段全部迁移到自研表。

| 现有机制 | 目标处理 |
|---|---|
| `users.github_id` 等历史字段 | 保留，作为上游登录来源 |
| `user_oauth_bindings` | 保留，已有自定义 OAuth 继续使用 |
| `external_identity_claims` | 保留上游自身的认领逻辑 |
| 自研 `user_identities` | 管理所有新增的 apiduo 身份 |

`model/user_oauth_binding.go:11-15` 的两组唯一约束已经支持按 `provider_id` 区分多个配置实例。对于确定只走上游 Generic OAuth 的提供方，可以沿用它。

**同一个逻辑身份提供方必须指定唯一的权威写入位置。**

例如将来 Google 既可以通过上游自定义 OAuth 接入，也可以通过 apiduo OIDC 接入。某个 issuer 如果已经由上游处理，就不能同时在新表开放第二套独立注册和绑定。

应由配置注册表维护：

```text
身份命名空间 → 所有权存储 → 验证适配器 → 是否启用 → 允许的用途
```

迁移提供方时，先检查同一身份是否指向不同本地账号，解决冲突后再切换权威存储。

### 2.7 `HasAnyOtherLoginMethod` 需要从枚举字段改成登录能力判定

现有 `model/apiduo_user_identity.go:382-421` 存在以下问题：

- 密码会检查 `PasswordLoginEnabled`；
- Passkey 只检查记录数量，未同步检查功能开关；
- 手机号、微信只检查记录是否存在；
- 自定义 OAuth 只检查绑定数量；
- 六个旧字段硬编码；
- 部分数据库查询失败被忽略；
- 排除的是整个 provider，无法表达只解绑某个微信 AppID。

上游实际上已经有一部分可以复用的思想。

`service/account_security.go:15-31` 遍历 `oauth.GetAllProviders()`，检查 `provider.IsEnabled()`，收集已启用的 OAuth 列和自定义 provider ID。

`model/account_security.go:60-112` 在事务中确认实际绑定情况。

建议在自有文件建立统一的登录能力计算服务：

```text
ResolveLoginCapabilities
    ├── Password
    ├── Passkey
    ├── EnabledLegacyOAuth
    ├── EnabledCustomOAuth
    └── ActiveApiduoIdentities
           └── 按注册表判断是否支持独立登录
```

伪代码：

```go
capabilities, err := ResolveLoginCapabilitiesWithTx(
    tx,
    userID,
    sitePolicy,
    excludedIdentityID,
)
if err != nil {
    return err
}
if !capabilities.CanSignIn {
    return model.ErrLastLoginMethod
}
```

必须满足以下条件：

1. 用户已实际登记该登录方式。
2. 该登录方式在目标站点已启用且配置完整。
3. 从剩余凭据出发能够完成整个登录过程。
4. 排除本次解绑的具体身份行。
5. TOTP、UnionID、仅用于验证的手机号等不能被自动计为独立登录入口。
6. 查库失败时拒绝解绑。
7. 在用户行锁保护下重新计算并完成删除。

尤其要注意新设备微信登录策略。

`controller/apiduo_auth_wechat.go:360-363` 当前把 `mobileRow != nil` 作为触发新设备短信验证的条件之一。

如果一个账号仅剩微信，解绑手机号后就可能改变新设备验证要求。我的决定是 **P1 不允许微信成为唯一剩余登录方式**。用户必须先建立密码、可独立使用的 Passkey 或其他经过批准的登录能力。

将来纯 OAuth 注册正式开放，再针对无手机号账号定义独立的新设备和恢复策略。

---

## Q3：“用户名以手机号为准”赞成还是反对？

**明确反对。三个含义分别裁决如下。**

| 方案 | 结论 | 理由 |
|---|---|---|
| (a) 完整手机号直接作为 `username` | **反对** | 传播敏感信息、更新语义冲突、二次放号及软删除占用 |
| (b) 初始用户名使用完整手机号或尾号 | **反对** | 初始值同样会进入历史记录，尾号唯一性不足 |
| (c) 独立随机用户名，展示名分离 | **赞成** | 与现有上游兼容，账号可独立于手机号长期存在 |
| (c) 同时开放手机号 + 密码登录 | **P1 不开放** | 尚无充分需求，增加身份解析和恢复策略复杂度 |

### 3.1 当前随机用户名的方向是正确的

`model/apiduo_user_identity.go:423-435`：

```go
u := "u" + strings.ToLower(common.GetRandomString(8))
```

`model/apiduo_user_identity.go:453-480` 创建用户时设置：

```go
Username:    username,
Password:    "",
DisplayName: displayName,
```

手机号注册用户初始没有密码。

用户名长度 9，符合 `model/user.go:20,81` 中的 `UserNameMaxLength = 20` 和 `validate:"max=20"`。

这里我建议保留随机用户名，允许未来将随机部分增加到 12 位。现阶段没有必要改动存量用户名。

随机生成后的查重只是预检查。最终仍应由 `users.username` 唯一约束裁决，发生随机名称冲突时重新分配，不能依赖先查后插绝对消除并发冲突。

### 3.2 完整手机号作为 username 对密码枚举的影响

`model/user.go:1066-1095` 的实际顺序是：

1. 去除输入两端空格；
2. 精确查询 username；
3. 如果未找到且包含 `@`，再查邮箱；
4. 用户不存在或密码为空时返回凭据错误；
5. 调用 `common.ValidatePasswordAndHash`；
6. 检查用户状态。

`controller/user.go:63-108` 大体使用统一的密码错误提示。

因此 Passport 总纲 L77 的理由，**方向成立，但安全收益被高估了**。

使用随机用户名的确可以减少仅凭电话号码定位密码登录账号的机会。但不能把 username 当成认证秘密，也不能依赖它的不可猜测性替代正常的密码安全机制。

| 登录标识 | 可预测性 | 公开和泄露机会 | 回收风险 |
|---|---|---|---|
| 电话号码 | 高 | 注册、联系人、业务记录 | 运营商二次放号 |
| 邮箱 | 中至高 | 公开联系方式、历史注册记录 | 邮箱回收、域名控制权变化 |
| 随机 username | 相对较低 | 用户页面、业务记录 | 可由系统制定不重用策略 |

完整手机号作为用户名并不会直接导致任何人仅凭手机号登录。密码和已启用的 MFA 仍然发挥作用。

但是它将可预测的联系方式直接暴露为密码登录标识，同时把手机号传播到原本只需要非敏感用户名的系统中。

此外，当前 `ValidateAndFill` 在不存在账号和存在密码哈希时执行的工作量不同，不能仅凭统一错误文字就宣称已经消除所有枚举差异。后续密码登录改造应统一失败语义、执行成本策略和账号/IP 两个维度的限流。

此项依据 [OWASP Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) 与 [ASVS V6 Authentication](https://github.com/OWASP/ASVS/blob/master/5.0/en/0x15-V6-Authentication.md) 的 V6.3.1、V6.3.4。

### 3.3 真正否决手机号用户名的是生命周期冲突

看一个具体场景。

```text
时间 T1
用户 A 拥有手机号 M
users.id = 115
username = M
mobile = M

时间 T2
用户 A 换绑到手机号 N

时间 T3
运营商将旧手机号 M 分配给用户 B
```

系统此时只有几种选择。

| 处理方式 | 后果 |
|---|---|
| A 的 username 保留 M | A 使用历史手机号登录，B 的手机号用户名无法注册，手机号与归属永久错位 |
| A 的 username 自动变成 N | 强制修改用户登录名，历史数据、上游展示和外部集成产生不一致 |
| A 的 username 改成随机值 | 换绑直接改变密码登录标识，增加客服和账号恢复成本 |
| 把旧 username M 转让给 B | 用户名历史归属发生变化，审计和按用户名关联的数据可能产生歧义 |

再考虑当前已经支持的解绑。

`controller/apiduo_auth_sms.go:555-605` 明确允许解绑手机号，解绑后增加认证版本、撤销会话并要求重新登录。

如果 username 必须等于手机号，那么用户解绑后 username 将失去业务定义。无论选择哪一种补救措施，都意味着需要重新设计上游用户名语义。

#### 软删除问题也已经确认

`model/user.go:81,106`：

```go
Username  string         `json:"username" gorm:"unique;index" validate:"max=20"`
DeletedAt gorm.DeletedAt `gorm:"index"`
```

`ValidateAndFill` 使用普通 GORM 查询，没有 `Unscoped()`。

因此默认会排除软删除用户。GORM 的[软删除说明](https://gorm.io/docs/delete.html#Soft-Delete)也明确了这一行为。

但是单列 `username` 唯一索引继续覆盖软删除行。

而且 `model/user.go:287-297` 的 `CheckUserExistOrDeleted` 主动使用 `Unscoped()` 检查历史用户名。

结果是：

- 旧用户软删除后不能经普通密码登录。
- 旧 username 仍占用唯一值。
- 新用户即使合法拥有该手机号，也不能使用相同 username 注册。
- 当前自研身份归属表若未释放，同样可能占用手机号。

这里要区分两个风险。

**软删除行继续占用 username 本身会造成注册冲突，不会自动让新号码持有人获得旧账号。** 账号接管风险来自把当前号码持有权直接当作旧账号归属证明，尤其是旧账号仍然活跃、保有资产、缺少独立验证因子时。

### 3.4 默认用户名用手机号尾号也不值得

手机号尾四位只有 10,000 种可能值，不适合作为唯一用户名。

即便改成尾四位加随机字符，也没有必要牺牲个人信息隔离。随机字符串已经解决唯一标识问题，尾号没有新增身份能力。

当前默认昵称 `User 8000` 比完整手机号作为用户名好得多。

但 `display_name` 也会进入大量业务界面，`138****8000` 更容易形成跨场景关联。因此我建议：

```text
默认 username      u4kj8mp2c
默认 display_name  User MP2C
账号安全页面        +86 138****8000
客服精确查询        输入已知完整手机号，在服务端计算盲索引
```

对于已有 `User 尾号` 的昵称，不做强制批量修改。

### 3.5 当前 username 能否修改？

**后端可以修改，前端标准个人资料请求类型目前没有直接暴露 username 修改字段。**

证据如下。

- `controller/user.go:874-896` 的 `UpdateSelf` 接收并复制 `user.Username`。
- `controller/user.go:942` 调用 `cleanUser.Update(false)`。
- `model/user.go:817-855` 使用 GORM 结构体更新，非空用户名可以参与更新。
- 更新认证版本的 `authChanged` 判定在 `model/user.go:833-836`，未包含用户名变化。
- 修改密码路径 `model/account_security.go:44-45` 也可以同时更新非空用户名。
- 管理员 `EditWithTx` 在 `model/user.go:888-893` 显式更新 `username`。
- 前端 `web/src/features/profile/types.ts:116-120` 的 `UpdateUserRequest` 只有昵称、密码和原密码字段。

因此当前不能把 username 宣称为不可变内部 ID。

我的方案保留上游的修改行为，**将其定义为可修改的密码登录别名**。真正不可变的本库账号锚点继续是 `users.id`。

这样既不需要改上游，又能避免把业务外键建立在可变字符串上。

### 3.6 前端与后台用户名的实际使用面

| 位置 | 使用方式 |
|---|---|
| `web/src/hooks/use-user-display.ts:24,34` | 昵称缺失时回退 username |
| `web/src/components/profile-dropdown.tsx:52` | 头像名称 |
| `web/src/features/profile/components/profile-header.tsx:65,130` | 头像和 `@username` |
| `web/src/features/apiduo-coding-plan/standalone/coding-shell.tsx:67,135` | 独立站用户展示 |
| `web/src/features/users/components/users-columns.tsx:78-110` | 后台用户列表主字段 |
| `web/src/features/users/components/users-mutate-drawer.tsx:319` | 管理员编辑用户名 |
| `web/src/features/users/components/dialogs/user-binding-dialog.tsx:346` | 用户绑定管理身份展示 |
| `web/src/features/users/coding/user-coding-detail-drawer.tsx:57-58` | Coding 用户详情 |
| `controller/user.go:138-152` | 登录审计记录用户名 |
| `model/user_auth_cache.go:84-88` | Redis 缓存用户名 |

把手机号作为 username 等于需要同时重新定义大量现有界面的敏感信息展示策略。

### 3.7 后台按手机号找人，不需要修改 `SearchUsers`

当前 `model/user.go:455-482` 搜索条件确实只有：

```sql
username LIKE ?
OR email LIKE ?
OR display_name LIKE ?
OR id = ?
```

`controller/user.go:376-402` 从 query string 接收关键字。

`web/src/features/users/components/users-table.tsx:139-148` 调用 `searchUsers`，`web/src/features/users/api.ts:54-76` 发送 GET 请求。

**建议增加独立的手机号精确查询接口。**

```http
POST /api/apiduo/admin/users/search
Content-Type: application/json

{
  "type": "mobile",
  "value": "$PHONE_E164"
}
```

服务端执行：

```text
验证管理员权限和操作范围
    → 校验并规范化手机号
    → 计算 HMAC 盲索引
    → 唯一索引查 user_id
    → 查询允许查看的用户摘要
    → 返回脱敏结果
    → 记录检索审计
```

返回示例：

```json
{
  "success": true,
  "data": {
    "id": 115,
    "username": "u4kj8mp2c",
    "display_name": "User MP2C",
    "phone_masked": "+86 138****8000",
    "status": 1
  }
}
```

使用 POST 可以避免手机号进入普通 URL 查询字符串、浏览器地址历史和默认访问日志。仍须关闭对应接口的请求体日志。

权限初期限定 Root 浏览器会话，后续需要客服角色时，单独增加精确查询能力授权和审计，不能直接继承普通用户列表的全部可见权限。

禁止按手机号模糊搜索、尾号批量检索、明文导出。

### 3.8 跨库 Passport 的 `sub` 用什么？

**采用稳定、不可重新分配、对外不透明的 Passport subject。**

同库站共享 `users.id` 即可，无须引入额外的跨库身份转换。

跨库站建议采用：

```text
中心 Passport

    users.id = 115
           │
           ▼
    持久化的 Passport 主体标识
           │
           ├── RP apiduo.cn    → pairwise sub A
           └── RP jieapi.com   → pairwise sub B


apiduo.cn 独立库

    namespace = 受信任 Passport issuer
    subject   = pairwise sub A
    user_id   = 832
```

P2 可以在中心端增加 `passport_subjects` 映射表，为 `(中心用户, sector)` 分配随机稳定 subject，撤销后禁止将旧 subject 重新分配给其他账号。

直接使用 `users.id` 的字符串形式，在保证发行方范围内永久不复用的前提下，可以满足基本 OIDC 唯一性要求。但会暴露中心站内部编号，增加跨站关联，也不利于未来数据库迁移。

我选择持久化随机 subject，代价是增加一张仅由 Passport 中心维护的映射表。

跨库 RP 始终按照 `(iss, sub)` 查询本地身份。严格验证签名、issuer、audience、有效期、nonce、state 和 PKCE S256。

`phone_number`、`phone_number_verified` 可以用于提示用户认领已有账号，不允许直接将手机号相同的两条资产账号自动合并。这个决策与 [OIDC Core 的稳定标识要求](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability)一致。

---

# 三、推荐 Schema

下面是建议的目标结构。代码为评审稿，没有写入仓库。

## 3.1 登录身份表 `user_identities`

我建议使用新表名，保留当前 `user_auth_identities` 作为迁移期间的旧表。

```go
package model

import "time"

type UserIdentity struct {
    ID int64 `json:"id" gorm:"primaryKey"`

    UserID int `json:"user_id" gorm:"not null;uniqueIndex:ux_uid_user_slot,priority:1"`

    Provider string `json:"provider" gorm:"type:varchar(32);not null"`

    NamespaceHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_uid_subject,priority:1"`

    SubjectHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_uid_subject,priority:2"`

    SlotHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_uid_user_slot,priority:2"`

    Kind string `json:"kind" gorm:"type:varchar(16);not null"`

    AppID string `json:"app_id,omitempty" gorm:"type:varchar(128);not null;default:''"`

    ParentID *int64 `json:"-" gorm:"index:idx_uid_parent"`

    SubjectCiphertext *string `json:"-" gorm:"type:text"`

    WrappedDEK *string `json:"-" gorm:"type:text"`

    KMSKeyVersion *string `json:"-" gorm:"type:varchar(128)"`

    BlindKeyVersion int `json:"-" gorm:"not null"`

    MaskedValue string `json:"-" gorm:"type:varchar(64);not null;default:''"`

    VerifiedAt int64 `json:"verified_at" gorm:"not null"`

    LastVerifiedAt int64 `json:"last_verified_at" gorm:"not null"`

    BindingVersion int64 `json:"-" gorm:"not null;default:1"`

    CreatedAt time.Time `json:"created_at"`
    UpdatedAt time.Time `json:"updated_at"`
}

func (UserIdentity) TableName() string {
    return "user_identities"
}
```

### 为什么使用两组唯一索引？

```text
ux_uid_subject
    UNIQUE(namespace_hash, subject_hash)

ux_uid_user_slot
    UNIQUE(user_id, slot_hash)
```

第一组负责**一个外部身份只能归属一个本地账号**。

第二组负责**一个账号在指定绑定位置只能有一个身份**。

这两个约束分别对应外部归属和用户侧业务策略，需要能够独立演进。

### NamespaceHash 与 SlotHash 有什么区别？

| 身份 | Namespace 输入 | Slot 输入 |
|---|---|---|
| 手机号 | `mobile/e164` | `mobile/primary` |
| 微信 A | `wechat_open/AppID-A` | `wechat_open/AppID-A` |
| 微信 B | `wechat_open/AppID-B` | `wechat_open/AppID-B` |
| 微信 UnionID | `wechat_union/Platform-X` | `wechat_union/Platform-X` |
| 普通 OIDC | `oidc/issuer` | `oidc/issuer` |
| 允许多个 sector 的 OIDC | `oidc/issuer` | `oidc/issuer/sector` |
| Passport | `oidc/passport-issuer` | `passport/中心实例` |

输入采用固定、版本化、无歧义的编码，不能使用未经验证的客户端字符串拼接。

`NamespaceHash` 和 `SlotHash` 可以用规范化配置的 SHA-256 摘要。它们用于表达配置范围，不承载手机号或证件号码。

`SubjectHash` 使用带密钥的 HMAC-SHA256。

```text
SubjectHash =
    HMAC-SHA256(
        identity_blind_key,
        编码版本 + 身份命名空间 + 规范化 Subject
    )
```

每类身份的格式必须有明确规则。

- 手机号统一 E.164 后再计算；
- OIDC issuer 按官方协议和配置严格匹配；
- OpenID、UnionID、OIDC sub 保留原始大小写及字节语义；
- 不对全部 provider 统一执行 `strings.ToLower`；
- 配置显示名、品牌名、可修改的后台标签不能作为 namespace。

通过固定长度的小写十六进制摘要消除 MySQL 大小写不敏感排序规则对外部标识的影响。

### 为什么增加 `BindingVersion`？

换绑需要证明当前验证流程仍对应最新绑定。

例如手机号 M 开始验证后，另一个会话将手机号换成 N，旧流程不能继续修改 N 对应的验证时间或身份状态。

`BindingVersion` 只在绑定关系变化时递增。普通验证通过更新 `LastVerifiedAt`，不改变绑定版本。

更新时应匹配用户、身份 ID、绑定版本和预期 subject 摘要，并在事务中重新确认归属。对绑定和换绑等真正改变版本的操作检查影响行数。

这是对现有 `users.auth_version` 的补充，两者职责不同。

### 是否需要给身份表增加 `DeletedAt`？

**不需要。身份表只存当前有效绑定。**

解绑时物理删除指定身份行，历史操作写入审计事件表。

软删除账号时默认保留身份占用，禁止登录；完成受控注销或明确释放后，再在事务中删除身份行。

原因是以下索引无法跨三库可靠表达仅活动记录唯一的约束：

```sql
UNIQUE(provider, subject_hash, deleted_at)
```

NULL 的唯一性语义会让这种设计产生额外问题。也不建议使用 PostgreSQL 专有的条件唯一索引作为三库统一方案。

若业务后来决定设置号码释放等待期，增加专门的保留记录或释放流程。当前不为尚未确定的政策预建复杂历史模型。

## 3.2 手机号加密方案

手机号记录同时保存三类数据。

| 列 | 作用 |
|---|---|
| `subject_hash` | 精确搜索、登录定位、唯一性约束 |
| `subject_ciphertext` | 授权发送短信、必要的本地安全校验 |
| `masked_value` | 账号安全页面展示 |

加密建议使用 AES-256-GCM 信封加密：

```text
规范化 E.164
    │
    ├── 独立 HMAC 密钥 → subject_hash
    │
    ├── 脱敏函数 → masked_value
    │
    └── 随机 DEK + 独立随机 nonce
                 │
                 ├── AES-GCM → subject_ciphertext
                 └── KMS 包装 → wrapped_dek
```

密文中包含明确版本、nonce、认证标签及密文内容，可以编码为 Base64 存入 `TEXT`。

AAD 应绑定不可变记录上下文，例如身份用途、用户 ID、命名空间、加密格式版本，防止不同记录之间的密文被错误替换。

对 OpenID 和 OIDC sub，如果长期没有反向读取需求，默认只保留盲索引。需要做身份重新索引或后续提供方迁移时，可以另行启用受控密文保存。

需要特别处理两个密钥生命周期问题：

- **KMS 包装密钥轮换**可以通过 DEK 重新包装完成，不要求改变手机号唯一索引。
- **盲索引密钥轮换**会改变 subject 摘要，必须使用受控重建、新旧索引并存、检查全量归属后切换的流程。没有可逆原文的外部身份需要重新验证或保留旧密钥查询能力。

`BlindKeyVersion` 不能直接加入唯一索引后就认为解决了轮换，否则同一手机号可能分别在不同密钥版本下通过唯一约束。

密钥分域、认证加密和轮换策略可按 [OWASP Cryptographic Storage Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Cryptographic_Storage_Cheat_Sheet.html) 实施。

---

## 3.3 实名认证采用三张独立表

我不建议只设计一张：

```text
user_realname_verifications
```

并把当前状态、身份证、认证流水、用户归属和失败历史全部塞进去。

因为实名系统至少有三个独立实体。

| 表 | 职责 |
|---|---|
| `kyc_subjects` | 被验证的自然人、企业或个体工商户主体 |
| `user_kyc_links` | 本地账号与实名主体的有效关联及当前认证结论 |
| `kyc_verifications` | 每一次认证申请及结果流水 |

三张表可以支持一人多次认证、认证升级、失败重试、证件变更、企业负责人变更和未来账号策略调整。

**现在只落实登录身份表。KYC 表在实名认证功能开发时再创建，避免提前固化尚未确定的供应商与数据留存要求。**

### 表一：`kyc_subjects`

```go
type KYCSubject struct {
    ID int64 `json:"-" gorm:"primaryKey"`

    SubjectType string `json:"-" gorm:"type:varchar(24);not null"`

    CountryCode string `json:"-" gorm:"type:char(2);not null"`

    DocumentType string `json:"-" gorm:"type:varchar(32);not null"`

    DocumentHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_kyc_document"`

    BlindKeyVersion int `json:"-" gorm:"not null"`

    LegalNameCiphertext string `json:"-" gorm:"type:text;not null"`

    DocumentCiphertext *string `json:"-" gorm:"type:text"`

    WrappedDEK string `json:"-" gorm:"type:text;not null"`

    KMSKeyVersion string `json:"-" gorm:"type:varchar(128);not null"`

    MaskedName string `json:"-" gorm:"type:varchar(128);not null"`

    MaskedDocument string `json:"-" gorm:"type:varchar(64);not null"`

    CreatedAt time.Time `json:"-"`
    UpdatedAt time.Time `json:"-"`
}

func (KYCSubject) TableName() string {
    return "kyc_subjects"
}
```

建议枚举：

```text
subject_type
    individual
    enterprise
    sole_proprietor

document_type
    cn_resident_id
    cn_uscc
    passport
    other_supported_document
```

证件盲索引必须覆盖证件作用域：

```text
HMAC-SHA256(
    kyc_document_blind_key,
    国家代码 + 证件类型 + 规范化证件号码
)
```

对于大陆身份证，执行严格的证件规范化和合法性校验，统一尾位 X 的表示。

不使用普通 SHA-256，不使用手机号的盲索引密钥，也不能将证件号拼入通用日志或唯一索引。

`DocumentCiphertext` 允许为空是有意设计。**如果业务只需要认证结论、脱敏展示和防重，默认不长期保存完整身份证号码。** 确有受控复核用途时再启用密文保存。

姓名和证件使用独立随机 nonce，分别绑定字段用途。

企业以统一社会信用代码等组织证件作为主体依据。企业法定代表人或经办人属于另一个自然人角色，不能把其身份证直接当作企业的唯一主体编号。

### 表二：`user_kyc_links`

```go
type UserKYCLink struct {
    ID int64 `json:"-" gorm:"primaryKey"`

    UserID int `json:"-" gorm:"not null;uniqueIndex:ux_ukl_user"`

    SubjectID int64 `json:"-" gorm:"not null;uniqueIndex:ux_ukl_subject"`

    Status string `json:"-" gorm:"type:varchar(16);not null"`

    AssuranceLevel int `json:"-" gorm:"not null"`

    Method string `json:"-" gorm:"type:varchar(32);not null"`

    VerificationID int64 `json:"-" gorm:"not null;uniqueIndex:ux_ukl_verification"`

    VerifiedAt int64 `json:"-" gorm:"not null"`

    ExpiresAt *int64 `json:"-"`

    RevokedAt *int64 `json:"-"`

    Version int64 `json:"-" gorm:"not null;default:1"`

    CreatedAt time.Time `json:"-"`
    UpdatedAt time.Time `json:"-"`
}

func (UserKYCLink) TableName() string {
    return "user_kyc_links"
}
```

### 身份证允许绑定几个账号？

**第一版采用同一物理用户库内，一个实名主体对应一个有效实名账号，一个账号对应一个当前实名主体。**

数据库直接建立：

```text
UNIQUE(user_id)
UNIQUE(subject_id)
```

这个政策适合现阶段希望抑制重复实名和多账号套利的业务。

代价是：

- 同一自然人不能同时实名多个独立个人账号；
- 企业应使用独立企业账号或后续组织成员模型；
- 个人账号与企业账号必须明确区分；
- 需要提供受控的实名迁移和申诉流程。

如果后续允许一个人认证多个账号，保留 `kyc_subjects.document_hash` 唯一，只调整 `user_kyc_links` 的主体侧约束和数量策略。一个身份证对应一个主体，与一个主体对应多少个业务账号，是两个独立决策。

跨库方面，这个约束只保证本库唯一。将来若政策要求整个站点矩阵内一人一户，应由 Passport 中心形成统一实名主体服务和认领规则，不能依赖几套独立数据库各自的唯一索引实现全球唯一。

### 软删除和注销如何处理？

| 场景 | 实名处理 |
|---|---|
| 用户暂时禁用 | 保留实名关联 |
| 用户软删除 | 保留关联和防重占用 |
| 认证过期 | 状态改为 expired，要求重新认证，保留主体占用 |
| 实名撤销 | 状态改为 revoked，停止对应权益 |
| 完成正式注销 | 按明确留存政策执行释放、去标识化或受控清除 |
| 用户硬删除 | 必须先完成 KYC 生命周期处理，禁止留下无归属敏感数据 |

不能用普通 `users.deleted_at` 自动决定身份证可否释放。

具体证件留存时间需要在实名认证上线前根据业务目的、适用地区和实际供应商要求确定。本次没有足够依据给出固定法定年限。技术上应支持到期清除和撤销密钥访问。

### 表三：`kyc_verifications`

```go
type KYCVerification struct {
    ID int64 `json:"-" gorm:"primaryKey"`

    UserID int `json:"-" gorm:"not null;index:idx_kv_user_created,priority:1"`

    SubjectID *int64 `json:"-" gorm:"index:idx_kv_subject"`

    RequestID string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:ux_kv_request"`

    Provider string `json:"-" gorm:"type:varchar(32);not null"`

    ProviderRefHash *string `json:"-" gorm:"type:char(64);uniqueIndex:ux_kv_provider_ref"`

    Method string `json:"-" gorm:"type:varchar(32);not null"`

    RequestedLevel int `json:"-" gorm:"not null"`

    AchievedLevel int `json:"-" gorm:"not null;default:0"`

    Status string `json:"-" gorm:"type:varchar(16);not null"`

    ReasonCode string `json:"-" gorm:"type:varchar(64);not null;default:''"`

    ReviewerUserID *int `json:"-"`

    CompletedAt *int64 `json:"-"`

    ExpiresAt *int64 `json:"-"`

    CreatedAt time.Time `json:"-" gorm:"index:idx_kv_user_created,priority:2"`

    UpdatedAt time.Time `json:"-"`
}

func (KYCVerification) TableName() string {
    return "kyc_verifications"
}
```

`ProviderRefHash` 的输入需要包含供应商和供应商业务实例，防止不同渠道的流水号互相冲突。

实名认证涉及异步供应商时，尚未验证成功的待核验资料使用短期专用加密载荷或供应商返回的受控引用。成功后才建立实名主体和有效关联，失败申请不能永久锁定身份证归属。

### 认证状态机

```text
              ┌───────────────┐
              │    pending    │
              └───────┬───────┘
                      │
          ┌───────────┼───────────┐
          ▼           ▼           ▼
      verified     rejected     expired
          │
          ├── 认证有效期届满 → expired
          ├── 人工撤销       → revoked
          └── 认证升级       → 新建 verification
```

认证等级与渠道分开：

| 建议内部等级 | 认证方式示例 | 说明 |
|---|---|---|
| 0 | 未认证 | 无有效实名结论 |
| 1 | 姓名 + 身份证二要素 | 核验身份资料一致性 |
| 2 | 运营商三要素 | 增加手机号与证件关系核验 |
| 3 | 受信任供应商人脸核身 | 满足业务定义的更高核验要求 |

等级是 apiduo 内部风险策略，不能直接宣称这些渠道具有普遍适用的等价法律效力或统一认证强度。

认证升级失败时，原来仍在有效期内的认证结论可以继续保留。不能用一次失败流水直接覆盖已经生效的实名状态。

手机号换绑还应触发对三要素认证关系的重新评估。姓名与身份证结论可以继续有效，旧手机号与证件的关联证明不能自动转移到新号码。

### `auth_flows` 和 KYC 的边界

当前 `model/auth_flow.go:44-57` 的 `auth_flows` 本来就承担一次性验证过程。

KYC 可以复用它保存：

```text
purpose
intent
user_id
session_id
verification_request_id
expires_at
consumed_at
```

不保存以下内容：

- 身份证原文；
- 姓名原文；
- 身份证照片；
- 人脸照片或生物识别模板；
- 供应商完整回调报文；
- 可重复使用的认证凭据。

`model/auth_flow.go:35,306-309` 还显示，当前默认清理保留期为 24 小时。即使 flow 已经过期或消费，也不等于数据库中的载荷已经立即消失。

实名认证的业务审计只记录操作主体、目标用户、流水 ID、渠道、结果、原因代码和时间。敏感资料通过专用访问服务获取，访问本身也需要审计。

普通用户列表不增加身份证、姓名甚至脱敏证件字段。需要显示实名状态时，另设受限的状态摘要接口。

---

## 3.4 三库兼容细节

以上结构按照 SQLite、MySQL 5.7.8+、PostgreSQL 9.6+ 的共同能力设计。

| 项目 | 处理方式 |
|---|---|
| 主键 | GORM `primaryKey` 自动生成 |
| 用户 ID | 与当前 `User.Id int` 保持一致 |
| 摘要 | `char(64)`，固定小写十六进制 |
| 密文 | `TEXT` 存编码后的密文封装 |
| 可选字段 | 指针表示 NULL |
| 时间 | 业务时间使用 Unix 秒，创建/更新使用 `time.Time` |
| 唯一约束 | 普通复合唯一索引，显式指定 priority |
| 索引命名 | 跨表不重名，控制长度 |
| 行锁 | 使用现有 `lockForUpdate(tx)` |
| SQLite 并发 | 不依赖 `FOR UPDATE`，结合条件写入和唯一索引处理竞争 |
| 证件状态 | 应用层枚举及状态转换校验 |
| Boolean | 不依赖跨库表现不一致的 `default:true` |
| 软删除 | 身份当前表不使用 `DeletedAt` |
| JSON | 业务载荷使用项目 `common.Marshal`、`common.Unmarshal` |

`char(64) + char(64)` 的复合索引即使按 utf8mb4 的每字符 4 字节计算，也比直接索引长 issuer 和长 subject 更容易兼容老版本 MySQL。

GORM 的复合索引及字段顺序参见 [Indexes](https://gorm.io/docs/indexes.html)，AutoMigrate 的行为参见 [Migration](https://gorm.io/docs/migration.html)。

---

# 四、Q4：从 0.0.426 迁移的具体步骤

## 4.1 当前是重建模型的最佳窗口

本地代码版本核实结果：

```text
git describe --tags --always
apiduo-v0.0.425-2-g7b03d748a
```

仓库部署报告 `docs/apiduo/auth-passport-0.0.426-rollout-2026-12-31.md:5-6` 将 `7b03d748a` 对应到 0.0.426。

报告 `:58-59` 还记录了测试数据清理后：

```text
users = 115
user_auth_identities = 0
```

这与提供的生产现状一致。这里核实的是仓库部署报告，未连接生产数据库。

迁移当时仍应重新检查行数。不能因为部署日是零行，就假设下次发布时所有物理库依然是零行。

## 4.2 不建议原表直接修改

当前表至少有这些需要改变的内容：

```text
idx_uai_user_provider
uk_uai_provider_subject
subject
subject_hash
union_id
app_id
```

直接原表修改涉及删除旧唯一索引、处理 NOT NULL 的明文列、修改哈希算法和重新建立归属约束。

GORM AutoMigrate 不会自动删除废弃列，也不保证自动消除所有旧唯一索引。SQLite 在部分结构修改下又可能需要重建表。

**建议直接创建新的 `user_identities`，现有表完全保留。**

对于一张目前没有业务数据的表，这是迁移和回滚成本最低的做法。

### 现有迁移挂点已经足够

当前调用链已核实：

```text
model/main.go:219-231
    common.IsMasterNode
        ↓
    migrateDB()

model/main.go:484-489
    EnsureCodingPlanSchema()

model/apiduo_coding_plan.go:600-603
    MigrateApiduoAuthTables()

model/apiduo_user_identity.go:76-79
    DB.AutoMigrate(&UserAuthIdentity{})
```

只修改自有文件中的迁移函数即可。

第一阶段建议：

```go
func MigrateApiduoAuthTables() error {
    return DB.AutoMigrate(
        &UserAuthIdentity{},
        &UserIdentity{},
    )
}
```

保留旧表模型用于过渡期兼容，生产代码切换后禁止继续通过旧表创建绑定。

未来正式上线实名服务时，再加入：

```go
func MigrateApiduoKYCTables() error {
    return DB.AutoMigrate(
        &KYCSubject{},
        &UserKYCLink{},
        &KYCVerification{},
    )
}
```

通过现有自有迁移挂点调用即可，不需要直接修改 `model/main.go`。

### 迁移前检查 SQL

建议每个独立物理用户库分别执行以下只读检查。

```sql
SELECT COUNT(*) AS total_users
FROM users;

SELECT COUNT(*) AS deleted_users
FROM users
WHERE deleted_at IS NOT NULL;

SELECT provider, COUNT(*) AS total
FROM user_auth_identities
GROUP BY provider;

SELECT provider, COUNT(*) AS total
FROM external_identity_claims
WHERE provider IN ('ap_mobile', 'ap_wx_open')
GROUP BY provider;
```

检查孤儿行：

```sql
SELECT COUNT(*) AS orphan_identity_count
FROM user_auth_identities AS i
LEFT JOIN users AS u ON u.id = i.user_id
WHERE u.id IS NULL;
```

检查旧身份与 claim 的一致性：

```sql
SELECT COUNT(*) AS missing_or_mismatched_claims
FROM user_auth_identities AS i
LEFT JOIN external_identity_claims AS c
  ON c.user_id = i.user_id
 AND c.subject = i.subject_hash
 AND c.provider = CASE i.provider
     WHEN 'mobile' THEN 'ap_mobile'
     WHEN 'wechat_open' THEN 'ap_wx_open'
 END
WHERE c.user_id IS NULL;
```

检查仍可能影响切换的旧流程：

```sql
SELECT purpose, intent, COUNT(*) AS total
FROM auth_flows
WHERE consumed_at IS NULL
  AND expires_at > CURRENT_TIMESTAMP
  AND purpose IN (
      'auth_sms',
      'auth_stepup_sms',
      'auth_device_sms',
      'auth_stepup_grant',
      'wx_start',
      'wx_exchange_ticket',
      'auth_local_handoff',
      'wechat_pending',
      'step_challenge'
  )
GROUP BY purpose, intent;
```

还应反向检查只有自研 claim、没有对应身份行的记录。全部检查只输出数量和内部记录 ID，不输出手机号、OpenID 或用户证件资料。

## 4.3 建议的发布顺序

| 阶段 | 操作 | 通过条件 |
|---|---|---|
| 1. 发布前 | 暂停自研身份注册、绑定和换绑写入，备份并检查旧表 | 确定各物理库的真实数据状态 |
| 2. Expand | master 创建 `user_identities` | 新表与两个唯一索引存在 |
| 3. 数据迁移 | 零行则跳过回填，有数据则受控转换 | 用户、身份、claim 三方核对通过 |
| 4. 切换准备 | 所有节点升级为支持新表的版本，旧 flow 失效或自然到期 | 不存在新旧权威写入并行 |
| 5. Cutover | 打开新表权威读写 | 绑定、登录、换绑、解绑回归通过 |
| 6. 观察 | 检查唯一冲突、孤儿、会话撤销、验证异常 | 旧表不再产生新增数据 |
| 7. Contract | 后续独立版本清理旧表及确属自研的历史 claim | 过回滚期，另行批准破坏性清理 |

**同一物理库的所有品牌站必须一起切换身份归属来源。**

不能让 A 实例继续读旧表、B 实例已经使用新表进行注册。两套独立唯一索引无法互相阻止重复账号。

切换期间，对合法绑定变化具有影响的上游硬删除入口也应一起纳入控制。

如果某个库已经产生旧身份记录，转换过程需要：

1. 保留原 `user_id`；
2. 对手机号重新规范化；
3. 计算新 HMAC；
4. 对手机号加密；
5. 生成 mask；
6. 对微信生成 AppID 命名空间及 UnionID 关联；
7. 保留原 `VerifiedAt` 和 `LastVerifiedAt`；
8. 校验没有跨账号归属冲突；
9. 完成后再切换。

不要从 115 个旧用户的 username、昵称、备注中猜测并自动回填手机号。

---

## 4.4 具体代码改动清单

### A. 身份模型与通用服务

| 文件 | 函数或结构 | 建议 |
|---|---|---|
| `model/apiduo_user_identity.go` | `UserAuthIdentity` | 迁移期保留旧模型，增加目标 `UserIdentity` |
| 同上 | `MigrateApiduoAuthTables` | 创建新身份表 |
| 同上 | `NormalizePhoneE164` | 第一阶段保留现有大陆手机号规则 |
| 同上 | `MobileSubjectHash` | 改用独立密钥 HMAC，明确版本 |
| 同上 | `WechatSubjectHash` | 统一 namespace 和 subject 计算 |
| 同上 | `externalClaimProviderForIdentity` | 新身份路径移除 |
| 同上 | `FindUserAuthIdentityBySubject` | 改为 `namespace_hash + subject_hash` 查询 |
| 同上 | `GetUserAuthIdentityByUser` | 改为按具体 slot 查询 |
| 同上 | `ListUserAuthIdentities` | 区分登录记录和关联记录，使用安全投影 |
| 同上 | `PutUserAuthIdentityWithTx` | 单表写入，依赖唯一索引 |
| 同上 | `DeleteUserAuthIdentityWithTx` | 按 `user_id + identity_id + binding_version` 删除 |
| 同上 | `BindOrReplaceMobileWithTx` | 单表换绑，同时更新密文、摘要、mask、验证时间和版本 |
| 同上 | `TouchMobileLastVerified` | 精确更新已验证的手机号身份行 |
| 同上 | `TouchIdentityLastVerified` | 按具体身份 ID 更新 |
| 同上 | `CreatePhoneUserWithTx` | 保留随机 username，默认昵称去手机号化 |
| 同上 | `HasAnyOtherLoginMethod` | 替换为统一登录能力判定 |
| 同上 | `CleanupOrphanUserAuthIdentities` | 保留为巡检与修复工具，不能充当正常删除机制 |
| 新增 `service/apiduo_identity_crypto.go` | 身份加密与盲索引服务 | 分离手机号、外部身份、KYC 密钥用途 |
| 新增 `service/apiduo_login_capabilities.go` | 登录方式注册表和能力快照 | 使用上游 provider 注册信息和站点配置 |

密钥操作如果涉及远程 KMS，不能在持有用户数据库行锁时等待远程网络调用。密文准备与外部身份验证应尽量在短事务外完成，事务中重新验证绑定版本和授权上下文。

### B. 短信登录、换绑和解绑

| 文件位置 | 修改重点 |
|---|---|
| `controller/apiduo_auth_sms.go:112-138` `mobileLastActiveUnix`、`shouldEnforceDormantGate` | 继续使用当前手机号身份的验证时间，明确异常处理 |
| `:140-157` `availableStepChallengeMethods` | 休眠验证只返回真正独立、可用的因子 |
| `:212-372` `ApiduoAuthSMSVerify` | 新盲索引查询、事务中重新确认身份归属、注册唯一冲突处理 |
| `:394-435` `ApiduoAuthPhoneSMSSend` | 短信流程载荷加密 |
| `:437-553` `ApiduoAuthPhoneBind`、`ApiduoAuthPhoneRebind`、`handlePhoneBindOrRebind` | 调用单表绑定事务，校验目标号码和当前版本 |
| `:555-605` `ApiduoAuthPhoneUnbind` | 按身份 ID 删除、检查剩余真实登录能力 |
| `:611-692` `ApiduoAuthPasswordSetInitial` | 明确首设密码的冷却例外和独立凭据保护 |
| `:694-725` `validateStrongPasswordForUser` | 受控解密手机号完成后八位比较 |
| `:728-779` `ApiduoAuthMe` | 安全 DTO 返回绑定列表、mask 和允许操作 |
| `controller/apiduo_auth_common.go:332-425` `smsFlowPayload`、`sendSMSFlowForScene` | 避免完整 E.164 进入数据库明文 payload |
| `:472-525` `verifySMSFlowShared` | 读取受保护载荷并验证对应身份版本 |

绑定、换绑、解绑仍然应保留当前认证版本提升、Redis 认证缓存发布和会话撤销机制。

现有 `model/auth_flow.go:103-125` 的 `ValidateAuthSessionWithTx` 已经具备用户和会话行锁、认证版本与会话状态的重新校验能力，继续复用。

### C. 微信、多 AppID 和 step-up

| 文件位置 | 修改重点 |
|---|---|
| `service/apiduo_auth_risk.go:602-643` | 单套 AppID 配置扩展为按受信任站点选择应用配置 |
| `controller/apiduo_auth_wechat.go:116-159` `ApiduoAuthWechatStart` | 启动流程绑定明确的应用配置 ID |
| `:162-214` `ApiduoAuthWechatCallback` | 按已保存的配置完成回调验证，不能由回调参数任意选应用 |
| `:340-405` `handleHandoffLogin` | 精确查 AppID + OpenID，检查当前账号登录能力 |
| `:436-475` `handleHandoffDormantWechat` | 只接受已绑定、属于目标用户的微信身份作为独立因子 |
| `:537-673` `ApiduoAuthWechatCompleteBindPhone` | 新账号事务写入手机号、微信及必要 UnionID 关联 |
| `:732-783` `ApiduoAuthWechatBindConfirm` | 重新计算事务内身份摘要，绑定确认与安全证明一致 |
| `:785-871` `ApiduoAuthWechatBindStart`、`ApiduoAuthWechatBindRedeem` | 保存、校验目标应用命名空间 |
| `:873-922` `ApiduoAuthWechatUnbind` | 接收具体 identity ID，按行解绑 |
| `controller/apiduo_auth_stepup.go:86-136` | 24 小时冷却判定、受控解密已绑号码 |
| `:142-167` `PhoneAuthStepUpMethods` | 依据实际可用因子生成策略 |
| `:173-340` `ApiduoAuthStepUpVerify` | 将验证证明绑定到目标身份、操作、用户及版本 |
| `:505-543` `ApiduoAuthDeviceSMSSend` | 严格区分新设备与休眠流程 |
| `:545-657` `ApiduoAuthDeviceVerify` | 依据挑战类型校验因子，精确刷新验证时间 |

新 provider 登录成功后继续调用现有 `setupLogin`，不另建会话签发逻辑。

`service/login_verification.go:45-72` 会重新检查启用状态、认证版本以及安全验证策略。

`controller/user.go:159-224` 已经提供完整登录响应、Refresh Cookie 和登录审计路径，值得直接复用。

### D. 管理后台与前端

| 文件 | 建议改动 |
|---|---|
| `controller/apiduo_auth_admin.go:89-139` | `ApiduoAdminAuthIdentityDelete` 在事务内按目标身份 ID 重新读取并删除 |
| `controller/apiduo_auth_admin.go` | 新增 `ApiduoAdminSearchUserByMobile` |
| `router/apiduo_auth_routes.go:12-64` | 注册手机号精确检索和身份详情接口 |
| `middleware/apiduo_auth_routes.go` | 为新增路由注册 session-only PAT 规则 |
| `web/src/features/apiduo-auth/api.ts` | 增加身份列表、安全操作和精确查询类型 |
| `web/src/features/apiduo-auth/security-entry-card.tsx:28-79` | 继续复用 `/auth/me` 摘要 |
| `web/src/features/apiduo-auth/account-security-dialog.tsx:286-304,347-350,533-553` | 从单个微信布尔值升级为具体绑定列表 |
| `web/src/features/apiduo-auth/admin/phone-auth-settings-section.tsx` | 初期可增加受限身份查询入口，无须改上游用户列表 |
| `web/src/features/apiduo-auth/handoff-bridge.tsx` | 处理多应用回调、休眠挑战与补绑结果 |

建议 `/api/apiduo/auth/me` 保留旧字段，兼容当前安全卡片，并新增数组。

```json
{
  "user_id": 115,
  "has_phone": true,
  "phone_masked": "+86 138****8000",
  "phone_newly_bound": false,
  "wechat_bound": true,
  "identities": [
    {
      "id": 31,
      "provider": "mobile",
      "masked": "+86 138****8000",
      "can_unbind": true
    },
    {
      "id": 32,
      "provider": "wechat_open",
      "app_label": "品牌站 A",
      "can_unbind": true
    },
    {
      "id": 33,
      "provider": "wechat_open",
      "app_label": "品牌站 B",
      "can_unbind": true
    }
  ]
}
```

不返回 OpenID、UnionID、subject hash、密文、KMS 信息。

`can_unbind` 只供前端展示。真正的解绑授权必须在服务端事务中重新判定。

---

## 4.5 本次核实中发现的高优先级问题

这些问题直接影响身份模型的可信性。以下结论是静态代码审查所得，没有对生产环境执行验证请求。

| 优先级 | 证据 | 问题及建议 |
|---|---|---|
| **P0** | `controller/apiduo_auth_sms.go:140-156`、`controller/apiduo_auth_stepup.go:486-502,505-529,576-642` | 休眠挑战与新设备挑战未统一执行严格的因子类型约束，休眠无独立因子时仍可能返回 SMS。建立按 intent 强制执行的服务端策略，休眠必须使用独立既有因子，无可用因子时进入受控恢复 |
| **P0** | `controller/apiduo_auth_wechat.go:655-672` | 需要休眠挑战时，创建挑战失败存在继续进入 `setupLogin` 的控制流。所有需要增强验证的分支在创建或持久化失败时必须终止登录 |
| **P1** | `model/apiduo_user_identity.go:490-510` | `UserHasAssets` 将多处查询失败处理为未发现资产。改为 `(bool, error)`，风险判断错误时停止本次自动放行 |
| **P1** | `model/user.go:1046-1062`、`model/apiduo_user_identity.go:526-530` | 上游硬删除没有同步清理自研身份，身份可能永久占用。增加同事务生命周期处理 |
| **P1** | `controller/apiduo_auth_admin.go:103-125` | 管理员事务外按身份 ID 读取，事务内却按用户和 provider 删除。多 AppID 后可能删除非目标记录，需事务内重读、锁定、精确删除 |
| **P1** | `controller/apiduo_auth_sms.go:240-310,342-359`、`model/apiduo_user_identity.go:514-523` | 身份查询和最终更新时间之间缺少具体绑定行的完整一致性校验。登录普通路径与并发注册重试应共享相同风险和归属判定 |
| **P1** | `controller/apiduo_auth_wechat.go:748-770` | 微信绑定摘要根据事务前 pending 计算，写入字段使用事务内重新读取的数据。应统一使用最终确认的身份数据和版本 |
| **P1** | `controller/apiduo_auth_common.go:402-420`、`model/auth_flow.go:54,306-309` | 手机号仍进入持久化的一次性流程明文，敏感数据清理范围不足 |

特别强调第一项。

当前手机号休眠闸的产品定义是：

> 超过 90 天且账号有资产时，需要补验一个独立因子。

同一手机号再次收到短信，不具备独立性。这个不变量应由服务端验证策略保证，不能依赖前端返回哪些按钮。

当前 `controller/apiduo_auth_test.go:317-355` 的测试确实检查了休眠账号首次返回 `dormant_verify`、没有立即返回 access token，但这个测试本身没有覆盖后续挑战的完整因子约束。

### 24 小时和 90 天的具体取舍

当前 `common/apiduo_brand_sites.go:200` 初始休眠阈值为 90 天，`controller/apiduo_auth_admin.go:67-70` 允许配置调整。

当前 `controller/apiduo_auth_stepup.go:83-92` 还有一个明确例外，未设置密码且没有 2FA 的用户，首次设置密码可豁免 24 小时冷却。这与总纲描述的绝对冷却要求存在差异。

目标策略建议：

| 操作 | 决策 |
|---|---|
| 新手机绑定后 24 小时内仅凭该号码换绑、解绑 | 拒绝 |
| 纯新注册手机号账号首次设置密码 | 可以保留明确、受限的初始化例外 |
| 已有账号刚换绑后仅凭新手机设置永久密码 | 拒绝 |
| 普通微信登录 | 不刷新手机号 `LastVerifiedAt` |
| 完成当前绑定手机的有效验证 | 按对应流程更新该身份的 `LastVerifiedAt` |
| 休眠手机号完成独立因子验证 | 整个验证成功后更新 |
| 仅使用密码完成不涉及手机号的验证 | 不刷新手机号验证时间 |
| 休眠且没有独立因子 | 受控恢复，不降级到重复短信 |
| 有资产或处理实名敏感资料的高风险操作 | 要求更强的独立认证能力 |

24 小时与 90 天都是业务风控阈值，无法消除号码回收、SIM 换卡或其他号码控制权变化的风险。

按照 [OWASP MFA Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html)，SMS 属于受限制的认证方式。高价值账号和敏感个人信息处理应尽早提供并要求更强的认证因素。

---

## 4.6 硬删除、软删除、解绑和换绑的完整生命周期

建议最终统一成以下规则。

| 操作 | `users` | 登录身份 | KYC | 会话 |
|---|---|---|---|---|
| 绑定手机 | 保持 ID、username | 新增身份 | 不自动认证 | 提升版本并按策略轮换 |
| 换绑手机 | 保持 ID、username | 原行更新，增加绑定版本 | 重评手机号相关认证 | 撤销旧会话 |
| 解绑手机 | 保持 ID、username | 删除指定有效身份 | 保留独立实名结论 | 撤销旧会话 |
| 微信解绑 | 保持 ID、username | 仅删除指定 AppID 身份 | 不变 | 撤销旧会话 |
| 用户禁用 | 更新状态 | 保留占用 | 保留 | 禁止新登录、撤销 |
| 用户软删除 | 设置 `deleted_at` | 保留占用，禁止登录 | 保留防重 | 撤销 |
| 正式注销 | 受控流程 | 根据注销政策释放 | 按留存政策处理 | 全部撤销 |
| 硬删除 | 删除用户行 | 同事务清理 | 先完成受控处理 | 清理所有认证数据 |

### 如何做到硬删除不改 `model/user.go`？

建议在自有 `model/apiduo_identity_lifecycle.go` 中为已有 `User` 类型提供 GORM 删除 hook。

当前 `model/user.go:1029` 使用：

```go
return tx.Unscoped().Delete(user).Error
```

这提供了无需直接改上游文件的接入机会。

示意：

```go
func (user *User) BeforeDelete(tx *gorm.DB) error {
    if !tx.Statement.Unscoped {
        return nil
    }
    if user.Id <= 0 {
        return ErrIdentityDeleteTargetRequired
    }

    if err := ensureKYCReleaseAllowedWithTx(tx, user.Id); err != nil {
        return err
    }

    return tx.Where("user_id = ?", user.Id).
        Delete(&UserIdentity{}).Error
}
```

这里的代码是接入方式示意，实际要区分 KYC 功能尚未建表的阶段，并正确处理现有测试中按条件执行的批量删除。

GORM 官方说明删除 hook 运行在当前事务中，返回错误可以终止操作，见 [GORM Hooks](https://gorm.io/docs/hooks.html)。

代价也需要写清楚：

- 它改变的是整个 `User` 类型的删除行为。
- 未来上游如果增加同名 hook，会产生方法冲突。
- 现有测试中存在 `DB.Unscoped().Delete(&User{}, userID)` 形式，无法简单假定接收者一定有 ID，必须覆盖实际各种删除入口。
- 直接 SQL 删除或者显式跳过 hook 的操作，需要另外保证生命周期一致性。

因此实施时我优先选择自有 hook 并配套完整回归。若该挂点不能可靠覆盖合法删除入口，宁可在上游 `deleteUserAuthenticationData` 引入一个明确的扩展调用，也不接受依赖定时清理维持身份唯一性。

考虑到 `model/user.go` 已经超过块数限制，后一方案需要先解决现有合并预算和挂点约束。

---

## 4.7 回滚兼容性

选择独立新表的一个直接收益，就是 `users` 的结构完全不变。

| 回滚目标 | 结构兼容性 | 业务风险 |
|---|---|---|
| 0.0.425 | 新表对旧程序不可见 | 无法使用新手机号和微信身份登录 |
| 0.0.426 | 原 `user_auth_identities` 结构仍保留 | 无法直接识别新表产生的绑定 |
| 支持新表的上一版程序 | 最佳 | 可以继续识别新身份 |

**数据库结构向后兼容，不能等同于认证业务可以无损降级。**

尤其是新注册用户可能没有密码、没有上游 OAuth 绑定，仅拥有新表里的手机身份。

如果直接回滚到 0.0.425，他们将失去可用登录入口。

建议发布时分两段：

- 在新表尚未产生新身份之前，可以按原二进制回滚。
- 新表开始接收真实注册和换绑之后，优先使用兼容新表的修复版本回滚。确需回到 0.0.426 时，先停身份写入，完成经过核验的逆向转换，并确认多 AppID 等新模型数据能够无损表示。

多 AppID 已经上线后，0.0.426 的旧唯一索引根本无法表示全部新身份。届时不能承诺无损逆迁移。

禁止在启动时自动 DROP 旧表，也不建议为回滚长期保留两张权威表同步写入。

---

## 4.8 上游合并预算评估

本次实际读取 `.apiduo/merge-budget.txt:1798-1801`：

```text
files    495
blocks   2446
added    28412
deleted  8940
```

`docs/apiduo/CONVENTIONS.md:115-120` 明确规定单个上游文件不超过 3 个标记块，历史超限文件不得继续添加。

本次执行：

```bash
rg -c 'APIDUO:.*:BEGIN' model/{user,main}.go
```

实际输出：

```text
model/main.go:26
model/user.go:18
```

这是源码标记出现次数，完整合并预算仍应以仓库 `markercheck` 为准。

两个文件都已经属于应当避免继续增加标记块的上游文件。

| 改造 | 推荐挂点 | 预计上游新增块 |
|---|---|---:|
| 新身份表和唯一索引 | `model/apiduo_user_identity.go` | 0 |
| master 自动迁移 | 现有 `MigrateApiduoAuthTables` | 0 |
| 加密、盲索引和登录能力 | 自有 model/service 文件 | 0 |
| 手机号与微信流程 | 现有 `controller/apiduo_auth_*.go` | 0 |
| 硬删除清理 | 自有生命周期 hook，需通过回归 | 0 |
| 客服手机号精确查询 | 自有 controller、router、middleware | 0 |
| 账号安全卡片 | `web/src/features/apiduo-auth/` | 0 |
| 手机号查询独立入口 | 现有自有管理页面 | 0 |
| 登录响应和用户缓存 | 保持现状 | 0 |
| 实名认证 | 新增自有 model/service/controller 和前端功能 | 0 |

核心模型重建的目标可以明确为：

```text
files    +0
blocks   +0
added    +0
deleted  +0
```

这是设计目标，没有实施后实测。

有一项需要单独区分。若要求上游的自定义 OAuth 解绑、Passkey 删除、管理员清理历史绑定也完全理解新身份表，必须同时考虑：

- `model/account_security.go:86-111`
- `model/passkey.go:273-304`
- `model/user.go:915-951`
- `controller/user.go:758-801`

这些路径有自己的事务和剩余登录能力规则。

自研 `HasAnyOtherLoginMethod` 改好后不会自动改变它们。

第一阶段可以保留上游的保守限制，防止错误放行。后续若要统一整个认证体系的解绑策略，需要专门评估公共扩展挂点，不能仅凭核心模型零上游改动就声称全部认证入口已经统一。

---

## 4.9 实施前必须通过的验证矩阵

当前已有的测试可以继续扩充：

- `controller/apiduo_auth_test.go:156`，短信注册和用途隔离。
- `:258`，初始密码设置。
- `:317`，休眠闸。
- `:357`，TOTP 策略。
- `:386`，微信绑定与 MFA。
- `:467`，事务回滚后的认证版本恢复。
- `:501`，新手机号冷却例外。
- `:559`，PAT 拒绝。
- `:584`，微信回调完整路径。
- `model/user_authentication_test.go:81`，硬删除认证数据。
- `router/apiduo_auth_scope_test.go:12`，路由权限声明。

建议增加的关键行为如下。

| 验收项 | 预期 |
|---|---|
| 相同手机号同时注册 | 一个有效账号归属，不产生重复账号 |
| 两用户并发绑定同一手机号 | 只有一个成功 |
| 手机号换绑失败 | 原手机号仍归属原账号 |
| 换绑后旧验证流程继续提交 | 拒绝 |
| 同用户绑定微信 AppID-A、B | 均成功 |
| 同 AppID 同 OpenID 绑定两个账号 | 拒绝 |
| 同 UnionID 关联不同本地账号 | 阻断自动合并 |
| 解绑微信 A | 微信 B 仍然有效 |
| OAuth 已禁用 | 不计为剩余可用登录方式 |
| 并发解绑最后两个登录方式 | 不允许清空所有可用入口 |
| 休眠 + 资产 | 只有独立既有因子通过后才允许继续登录 |
| 休眠 + 无独立因子 | 进入受控恢复 |
| 微信普通登录 | 不刷新手机号验证时间 |
| 风险判定或挑战创建失败 | 不自动放行 |
| 软删除 | 不能登录，身份占用符合保留策略 |
| 硬删除 | 身份同步清理，无孤儿 |
| 盲索引密钥轮换 | 不产生跨版本重复身份 |
| 修改用户名 | 不影响手机号、实名主体和资产归属 |
| 登录、自身资料、列表、Redis、流程载荷 | 无新增明文手机号和证件信息传播 |
| 实名审核回调重复提交 | 幂等处理，不重复生成有效主体关系 |
| 认证升级失败 | 保留尚有效的原认证结论 |

数据库需要按项目纪律分别验证：

- 真实 SQLite；
- 真实 MySQL；
- 真实 PostgreSQL；
- 空库首次启动；
- 0.0.426 代表性数据库升级；
- master 连续迁移两次；
- 非 master 不执行迁移；
- 旧索引和现有 115 个账号保持不变；
- 唯一约束、并发、回滚和生命周期实际生效。

后续实施阶段的验证命令包括：

```bash
go test ./controller -run '^TestApiduoAuth' -count=1

go test ./model -run 'TestHardDeleteUser|TestUserIdentity|TestKYC' -count=1

go test ./router -run 'TestApiduoAuthRoutes|TestAccessTokenRouteRules' -count=1

go run ./tools/markercheck -cost
```

三库应使用仓库实际测试配置分别运行迁移和数据库集成用例。

安全验收基线采用 [OWASP ASVS 5.0.0](https://owasp.org/www-project-application-security-verification-standard/) 的 V6.3.1、V6.3.4、V6.6.1，并结合 [Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[MFA](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html)、[OAuth2](https://cheatsheetseries.owasp.org/cheatsheets/OAuth2_Cheat_Sheet.html) 和 [CSRF Prevention](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html) 的适用控制进行回归。

**本次是严格只读评审。** 使用了 `git describe`、`git diff`、`rg`、`nl`、`sed` 等命令核实源码和部署报告。`git --no-optional-locks diff --stat HEAD -- model controller service router middleware web/src` 没有输出这些目录的已跟踪代码差异。未修改任何仓库文件，未执行数据库迁移、测试、构建或生产操作。以上 schema 属于待实施设计，未完成实际三库兼容验证，也不宣称已通过 OWASP 合规验收。

---

# 五、明确反对的三件事

## 第一，反对把手机号写进 `users.username`，哪怕只是默认值

这是最容易因为“方便用户记住账号”和“方便客服搜索”而做出的错误决策。

它会把一个需要换绑、解绑、回收和脱敏的联系方式，传播到权限管理、用户列表、审计记录、Redis、页面展示和跨站身份链路。

客服按手机号查询只需要一个受控的精确搜索接口。用户需要便捷登录，现有短信登录已经能够满足。两者都没有要求修改用户名的数据语义。

## 第二，反对继续按每个登录 provider 扩充 `users`，也反对自研身份长期双写 claim

当前已经存在六个历史身份字段、一张自定义 OAuth 表、一张上游 claim 表和一张自研身份表。

未来再做 Apple、Google、支付宝、多个微信 AppID、Passport，如果继续按 provider 加列或维护两套归属，后续每一次绑定、解绑、账号注销、合并上游都需要处理更多分支。

现在正好有零行迁移窗口，应直接确定：

**每个外部身份只有一个权威归属来源，数据库唯一约束负责最终裁决。**

## 第三，反对把实名认证当作手机号绑定的附属字段

尤其反对以下结构：

```text
users.mobile
users.real_name
users.id_card
users.is_verified
users.verified_at
```

以及将身份证号码塞进 `user_identities.subject`。

实名核验具有独立的业务生命周期、审核记录、认证等级、防重规则、敏感资料访问权限和留存要求。手机号换绑不应改变人的实名身份，企业管理员变更也不应改变企业主体。

**最终建议将 Passport 总纲的核心原则修改为以下表述：**

> `users.id` 是本库业务账号的永久锚点。手机号是中国大陆业务优先使用的可验证登录标识和联系渠道，允许受控绑定、换绑与解绑。外部登录身份按发行方及其有效作用域独立认领。跨库账号通过 Passport 的稳定 subject 建立关联。自然人和组织身份由独立的实名认证体系确认。所有身份变化均不得隐式转移账号资产或绕过既有认证要求。