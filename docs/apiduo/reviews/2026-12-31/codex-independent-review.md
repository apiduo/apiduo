### 1. 总体裁决

**`APPROVE_WITH_CHANGES`（需先修订安全边界和关键状态机，再开工 P1）**

中心认证域、同库直连、跨库 OIDC、独立资产账本这四项核心架构可以保留，无需推倒重来。但 v2 仍然把手机号控制权赋予了过高的账号控制权限，并低估了现有 API Key、通用配置接口、Passkey 和会话机制的隐藏耦合。上一轮复核对 PAT 路由、OAuth 浏览器绑定、PNVS 基本参数的判断大体正确，关于自有 Step-up 完全闭环、邀请归因、会话安全旋转以及 OIDC 前端衔接的结论则需要实质性修正。

本次独立评审确认 **27 项缺陷，包含 P0 5 项、P1 19 项、P2 3 项**。其中 P0-04、P0-05 属于跨库 OIDC 阶段的实施阻断项，不要求提前实现 OIDC 才能启动同库 P1。

**评审基线与证据范围**

- 当前仓库 HEAD 为 `e8655afb9`，`.apiduo/sync-base` 为 `0143253591179419b6a1a374ee8e350018dd6c66`。
- 全文阅读主方案 649 行、复核报告 172 行，并核对相关后端、前端、测试、迁移、合并预算和 Studio 设计。
- 下文 **A** 指 `docs/apiduo/auth-architecture-passport-2026-12-31.md`，**R** 指 `docs/apiduo/auth-architecture-review-2026-12-31.md`。文档定位均使用当前工作区实际行号。
- 外部安全标准依据 [OWASP ASVS 5.0.0 官方要求 CSV](https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/docs_en/OWASP_Application_Security_Verification_Standard_5.0.0_en.csv)、[Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[MFA Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html)。
- 全程只读，未修改或创建仓库文件，未部署，未向生产服务发送请求。以下是设计与源码审查结论，没有把尚未实现的功能描述成已经通过运行时测试。

---

### 2. 确认缺陷清单（按严重度排序）

#### P0（阻断实施）

##### [P0-01] 短信单因子登录直接获得完整资产权限，二次放号保护实际上没有成立

- **文档位置**：A:235、247–252、337–338、582。规定「日常登录：短信码可以直接登录」，将新设备 API Key 查看与资产保护推迟到 P3。
- **证据**：
  - `service/security_verification.go:356–366`，登录策略只在已有 TOTP 或 Passkey 时追加二验。
  - `router/api-router.go:339–352`，普通 `UserAuth()` 会话即可进入 API Key 创建、完整密钥读取、批量密钥读取接口。
  - `controller/token.go:198–215`，读取接口直接返回 `token.GetFullKey()`。
  - `router/apiduo_routes.go:331–345`、`controller/apiduo_coding_plan.go:609–624`，普通登录用户可以创建套餐令牌，响应包含 `view.Plaintext = plaintext`。
  - ASVS `6.3.3`、`6.3.4`、`6.6.1`、`7.5.1` 要求认证强度、各路径一致性和敏感属性变更的重新认证。[OWASP MFA 指南的短信章节](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html#sms-messages-and-phone-calls)明确限制短信在高价值应用中的使用。
- **攻击场景 / 故障场景**：原用户长期使用已充值账号，没有启用 MFA，手机号被运营商回收。新号主持有短信验证码，正常走 S1 即获得原用户的完整会话。此时无需换绑、无需找回密码、无需生成 PAT，就能获取原 API Key 或创建消耗付费套餐的令牌。24 小时换绑冷静期对此没有任何保护作用。
- **具体修复建议**：P1 必须定义短信认证所能授予的权限。最小合并面方案是在签发完整会话前判断账户风险，已有资产、已有 API Key、管理员、异常新设备等场景必须补已有独立因子，未满足条件时只发短时受限的继续认证 flow，不能调用 `setupLogin` 签发完整会话。纯手机新用户在首次获得可消费资产权限之前完成独立强因子登记。若坚持短信单因子访问完整账号，必须明确接受二次放号接管风险，不能宣称已经解决。

##### [P0-02] BrandRegistry 使用通用 option 存储，会被现有设置接口绕过专用 Step-up 与 PAT 禁令

- **文档位置**：A:364、417–422、449–454。配置保存在 `apiduo.brand_sites`，专用管理接口要求 Root 浏览器会话加 Step-up。
- **证据**：
  - `router/api-router.go:255–266`，现有 `PUT /api/option/`、`PUT /api/option/batch` 使用 `RootAuth()`。
  - `middleware/access_token_routes.go:157,438`，两个接口均声明 `accessTokenScopeRule("option:write")`，允许具有对应权限的 Root PAT。
  - `controller/option.go:209–225,433–444`，只有特定配置键进入专用处理，其余调用 `model.UpdateOption`。
  - `model/option.go:319–359`，通用更新通过校验后直接保存配置。
  - `model/apiduo_option_validate.go:127–143`，批量写入允许 `OptionMap` 已存在的键，非扩展键的专项校验默认放行。
  - `model/option_mutate.go:71–74`、`model/option.go:472–474`，`MutateOption` 成功后会把键放入 `OptionMap`。
- **攻击场景 / 故障场景**：管理员通过专用接口初始化品牌配置后，持有现有 Root `option:write` PAT 的自动化进程仍可通过通用设置接口更新同一键，绕过专用管理接口的浏览器会话限制、Step-up 和配置审批。该键控制受信域名、认证方式、回跳地址时，影响已经扩展到认证信任边界。
- **具体修复建议**：P1 使用部署侧固定站点白名单，或者使用独立自有表，认证信任配置不进入通用 `options` 写入面。如继续使用 option，必须同时封闭单键、批量和其他配置写入口，在自有校验层将该键标记为专用写入，再由专用事务接口维护。域名归属和 OIDC 客户端白名单最好与可编辑品牌展示配置分离。

##### [P0-03] 直接使用可复用的 `users.id` 作为永久 OIDC `sub`，存在跨账号资产误关联风险

- **文档位置**：A:210–224、498、557，认为 `strconv.Itoa(user.Id)` 天然稳定且不可重新分配。
- **证据**：
  - `model/user.go:79–81`，用户主键为整数 `Id`。
  - `controller/user.go:951–971`，管理员删除用户实际调用 `model.HardDeleteUserById(id)`。
  - `model/user.go:1004–1029`，执行 `tx.Unscoped().Delete(user)`。
  - `model/apiduo_user_domain_studio.go:275–283,304–321`，Studio 按该数字字符串关联外部用户。
  - [OIDC Core 1.0 §2、§5.7](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability)要求同一 issuer 下的 `sub` 永不重新分配。
  - [MySQL 官方 AUTO_INCREMENT 文档](https://dev.mysql.com/doc/refman/8.0/en/innodb-auto-increment-handling.html)明确说明 MySQL 5.7 及以前重启后会根据表中最大值重新初始化自增计数器。
- **攻击场景 / 故障场景**：在支持范围内的 MySQL 5.7 环境，最大 ID 的用户已经关联跨库钱包或 Studio 资产，随后在中心库被物理删除。数据库重启后，如果该 ID 被新账号复用，中心发出的 `iss + sub` 将与旧账号一致。旧 RP 绑定或 Studio 聚合映射仍然存在时，会把新身份关联到旧资产。
- **具体修复建议**：新增永久主体映射 `passport_subjects`，使用独立随机不可复用的主体标识，注销后保留不可恢复使用的墓碑。Studio 所需数字 `external_id` 单独映射到运营主库 ID，不要求 OIDC `sub` 兼任运营数据库主键。若业务必须使用纯数字 `sub`，也必须建立永不回收、永不重新归属的持久化数字主体分配机制，并覆盖删除与恢复场景。

##### [P0-04] PKCE S256 校验公式写错，按字面实现无法与标准客户端互操作

- **文档位置**：A:497，`S256(base64url(code_verifier)) == code_challenge`。
- **证据**：[RFC 7636 §4.2、§4.6](https://www.rfc-editor.org/rfc/rfc7636.html#section-4.6)规定输入是原始 `code_verifier` 的 ASCII 字节，先 SHA-256，再对摘要执行无填充 Base64URL。
- **故障场景**：标准客户端已经生成合法 verifier 并计算 challenge。服务端再对 verifier 编码一次后计算摘要，双方输入不同，正常授权码交换会被拒绝。
- **具体修复建议**：将方案中的公式直接替换为 `BASE64URL-ENCODE(SHA256(ASCII(code_verifier)))`。验证 verifier 长度为 43–128、字符集符合 RFC，拒绝缺失、非法和 `plain`。使用 RFC 7636 Appendix B 官方测试向量做互操作验收。

##### [P0-05] OIDC 后端顶级回调直接返回登录 JSON，前端根本接不到 `handleLoginResult`

- **文档位置**：A:502–505，浏览器整页跳转到后端 callback，后端调用 `setupLogin` 返回 JSON，再由前端处理二验。
- **证据**：
  - `controller/user.go:159–170`，`setupLogin` 返回类型为 `void`，遇 challenge 直接 `common.ApiSuccess(c, challenge)`。
  - `controller/user.go:207–224`，成功时直接 `c.JSON(http.StatusOK, ...)`。
  - `web/src/features/auth/hooks/use-auth-redirect.ts:83–109`，`handleLoginResult` 是 React Hook 返回的前端函数，必须由正在运行的前端代码调用。
  - `web/src/stores/auth-store.ts:94–104`，内存 access token 依靠 `setBundle` 写入。
- **故障场景**：用户完成 Passport 登录，浏览器顶级导航到 RP 后端 callback。成功时浏览器展示包含 access token 的 JSON，二验时展示 challenge JSON。原 SPA 页面已经被导航替换，无法自动执行 React Hook，更不会进入 OTP 页面。
- **具体修复建议**：统一采用微信方案最终选定的两段式回跳。后端 callback 完成 OIDC 验证后，创建绑定浏览器及目标站点的一次性本地交接票据，303 回本站前端中转页。中转页同域 POST 消费票据，后端再调用 `setupLogin`，前端执行 `handleLoginResult(response.data.data, redirect)`。不得把完整 bundle 或 challenge 放进 URL。

---

#### P1（上线前必须修复）

##### [P1-01] 新链路防 Login CSRF，存量登录入口仍可绕过统一浏览器绑定策略

- **文档位置**：A:26、47–50、152；R:25。保留旧 OAuth、旧微信入口，仅建议新站默认关闭裸 OAuth。
- **证据**：
  - `controller/oauth.go:64–85,121–140`，匿名登录 state 没有绑定浏览器会话。
  - `controller/oauth.go:179–203,280–288`，只有绑定和验证意图检查发起身份，匿名登录直接消费 state。
  - `web/src/routes/oauth/$provider.tsx:196–225`，浏览器发起记录在登录成功后才用于决定落地页。
  - `controller/wechat.go:59–104`，旧微信接口直接接受 query 中的 code，完成登录或创建用户。
  - `router/api-router.go:67–78`，上述路径仍对所有 Host 注册。
  - [RFC 9700 §4.7.1](https://www.rfc-editor.org/rfc/rfc9700.html#section-4.7.1)、ASVS `10.1.2`。
- **场景**：同库主站保留可用的旧 OAuth 或微信认证路径。新品牌站只隐藏旧登录按钮，但后端仍然能够处理旧回调。攻击者关联的有效登录事务被其他浏览器接收时，旧链路没有新方案要求的浏览器绑定。
- **修复**：以服务端 Host 和认证方法白名单控制所有入口。P1 无法修复的旧匿名登录方式应在新站入口层明确拒绝。需要保留的入口补齐发起浏览器绑定。继续审查 `/api/user/login/verify`、`/login/2fa` 等最终签发路径，不能只保护第一阶段。

##### [P1-02] PNVS 本地 flow 与云端验证码没有形成一对一绑定

- **文档位置**：A:282、289–296、551；R:59–61。全场景固定 `SchemeName`，每条本地 flow 独立计数。
- **证据**：
  - [SendSmsVerifyCode 官方参数](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-sendsmsverifycode)规定 `DuplicatePolicy=1` 覆盖旧验证码。
  - [CheckSmsVerifyCode 官方参数](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-checksmsverifycode)没有 `BizId` 核验参数，`OutId` 为可选外部流水号，没有承诺它具备强事务绑定语义。
  - `model/auth_flow.go:127–140` 仅匹配本地记录。
  - ASVS `6.6.2` 明确要求验证码不能用于前一次或后一次认证请求。
- **场景**：同一手机号依次发起登录和敏感操作验证，两条本地 flow 均在有效期，云端只保留最新验证码。旧 flow 的本地 action 与原请求仍然一致，但云端接受的已经是另一次发送生成的验证码。前端覆盖 `flow_token` 无法撤销服务器上旧的 flow。
- **修复**：维护 `(phone_hmac, channel, scheme)` 的唯一当前发送代次，发送、重发、核验均校验该代次。新发送成功后旧 flow 必须由服务器作废，不能依赖前端替换。使用独立场景 SchemeName 时仍应共享本地手机号冷却桶。若 PNVS 无法满足交易绑定保证，改用自生成验证码和本地 HMAC 校验，PNVS 仅负责投递。

##### [P1-03] 短信失败锁定策略允许外部请求长期阻断纯手机账号登录

- **文档位置**：A:295–296、303、545，单号一小时错误 15 次后锁定两小时。
- **证据**：A:235、467–468 明确发送和登录核验是匿名入口。ASVS `6.1.1` 要求防止恶意账户锁定。[OWASP Forgot Password 指南](https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html)明确提醒避免因找回流程造成账号拒绝服务。
- **场景**：在方案允许的每小时 5 次发送范围内，多个未通过的匿名验证事务就可以累积到 15 次。有效用户随后收到正确验证码，也会因为手机号全局锁定而无法登录。纯手机账号没有其他可用认证路径。
- **修复**：保留单 flow 尝试上限，同时区分手机号、请求来源、浏览器和风险等级。全局失败阈值触发强化验证、异常来源封禁和渐进退避，避免无条件禁止所有来源的正确验证。为已绑定独立强因子的用户保留恢复通道。

##### [P1-04] 在数据库事务持锁期间调用 PNVS，外部调用和数据库更新不具备原子性

- **文档位置**：A:291–296，明确要求先锁 flow 行，再调用云端核验。
- **证据**：
  - `model/locking.go:17–24`，SQLite 不提供 `FOR UPDATE`。
  - `model/auth_flow.go:250–256`，已有实现专门采用第一次写入抢占，规避 SQLite 读锁升级问题。
  - `model/email_binding.go:101–149`，现有邮件验证事务只进行本地校验，没有在锁内等待第三方核验。
  - [SQLite 官方事务说明](https://www.sqlite.org/lang_transaction.html#read_transactions_versus_write_transactions)指出同一时刻只能有一个写事务。
- **场景**：PNVS 调用延迟增加时，MySQL、PG 的连接和行锁持续占用。SQLite 若先写后请求，其他写入也会排队。云端核验成功但数据库提交失败时，云端结果无法随数据库回滚。
- **修复**：采用短事务抢占 `pending → verifying`，提交后调用 PNVS，再以请求代次和租约执行第二次短事务，原子完成成功消费、失败计数或授权发放。对网络超时和结果未知单独建状态，禁止盲目重复核验或自动把不确定结果视为成功。

##### [P1-05] 人机验证码的费用可能独立失控，短信熔断不能覆盖这笔费用

- **文档位置**：A:302–307、602–603；R:69–76。验证码放在第一层，预算仅对短信发送量计数。
- **证据**：[阿里云验证码 2.0 官方计费说明](https://help.aliyun.com/zh/captcha/captcha2-0/billing)说明客户端风险验证请求以验证次数计费，存在风险的请求通常也计费。中国内地按量单价为 ¥0.005/次。[服务端接入说明](https://help.aliyun.com/zh/captcha/captcha2-0/user-guide/server-access)明确区分 `T001`、`T002`、`T005` 与重复请求 `F008`、`F018`。
- **场景**：大量请求完成人机风险咨询，但没有进入短信发送步骤。短信熔断计数保持很低，验证码费用仍持续增长。按文档单价计算，100 万次计费验证约 ¥5,000。另一个问题是首次核验已被云端处理但响应丢失时，重试同一参数可能得到重放错误。
- **修复**：在验证码初始化及业务验证前增加低成本请求限流，验证码和短信分别配置预算、告警、对账和熔断。`T005` 作为生产配置错误处理，`T002` 进入明确受限的备用验证流程。网络重试不得假设首次请求没有被处理。PoW 只能作为附加限制，不能视为已验证的人机防护等价替代。

##### [P1-06] 自有 Step-up 无法覆盖上游纯手机用户的首次安全设置

- **文档位置**：A:329–348、356–358、473–477；R:107–117。
- **证据**：
  - `service/security_verification.go:370–395`，无 TOTP、Passkey、密码时回退到 `VerificationMethodOAuth`。
  - `service/security_verification.go:457–466,477–514`，没有已启用的上游 OAuth 绑定就不可用，新自有身份表不在查询范围。
  - `controller/security_enrollment_test.go:656–669` 已有明确用例 `passwordless account without providers is unavailable`。
  - `controller/twofa.go:23,63`、`controller/passkey.go:57,213`、`controller/access_token.go:188`、`controller/user.go:908–917` 均消费上游 proof。
- **场景**：新用户通过手机号创建无密码账号，进入上游安全设置页，尝试开启首次 TOTP、注册 Passkey、生成 PAT 或首次设密码。上游只能给出不可用的 OAuth 验证方式。自有 `stepup_grant` 无法交给这些 handler。安全设置页实际上无法完成首次安全升级。
- **修复**：可以保留两套票据命名空间，但必须共享明确的因子准入规则。P1 至少提供可运行的首次设密或首次强因子登记流程，再接回上游安全设置。单独增加 `/password/set-initial` 的路由、前端入口和绑定状态验证。纯手机用户进入上游不支持的操作时，应给出可完成的引导路径。

##### [P1-07] 自有凭证验证绕开上游因子优先级，MFA 规则与白名单互相冲突

- **文档位置**：A:337–348、477、548；R:117。总纲允许部分 MFA 用户回退短信，又宣称已开 MFA 禁止短信换绑。
- **证据**：
  - `service/security_verification.go:356–409`，已有 MFA 时优先强因子，不自动回退密码。
  - `service/security_verification.go:619–663`，`VerifySecurityInput` 会验证操作绑定、方法、密码加密配置，Passkey/OAuth 输入返回 `ErrVerificationFlowRequired`。
  - `service/security_verification.go:667–681`，`VerifyTwoFactorCode` 接受 TOTP 和备用码。
  - `common/crypto.go:30–35`，`ValidatePasswordAndHash` 只负责哈希比较。
- **场景**：同一个有 MFA 的用户，上游操作必须验证强因子，自有换绑接口却可能按白名单使用密码、短信或备用码，实现不同的安全门槛。复核报告建议直接使用 `VerifySecurityInput` 完成 Passkey，也无法按所述方式工作。
- **修复**：建立服务端唯一的 `action × 当前因子 × 风险 × 可接受证明` 策略表。已启用强因子的换绑、恢复、关联统一要求满足既有 MFA。Passkey 必须走完整 WebAuthn ceremony。密码校验兼容现有加密开关。备用码是否允许恢复、换绑、登记新因子必须逐项裁决并审计。

##### [P1-08] Grant 消费缺少事务内真实会话复核，首次设密与发 Grant 的事务边界也写错了

- **文档位置**：A:343–352；R:112–115，要求 grant 消费与业务修改处于同一事务。
- **证据**：
  - `model/auth_flow.go:83–88`，身份结构包含 `SessionVersion`，方案的 grant Payload 没有这一字段。
  - `model/auth_flow.go:103–124`，`ValidateAuthSessionWithTx` 持锁检查用户、账号版本、会话状态、过期时间和会话版本。
  - `model/auth_flow.go:148–152`，公开 `CreateAuthFlow` 使用全局 `DB`，事务版本是私有 `createAuthFlowWithTx`。
  - `model/account_security.go:21–27`，`ChangeUserPassword` 自己开启 `DB.Transaction`。
  - `service/security_verification.go:551–571`，上游明确采用 proof 先消费、业务后执行，失败也不恢复 proof 的语义。
- **场景**：敏感请求通过中间件后，会话被另一设备撤销，执行事务只比较请求中已经取得的身份快照，仍可能完成变更。若在 `ConsumeAuthFlowWithAction` 内直接调用拥有独立事务的 `ChangeUserPassword` 或 `CreateAuthFlow`，则产生跨事务提交或锁等待，外层回滚无法撤销内层已提交结果。
- **修复**：grant 保存完整 `AuthSessionIdentity`，执行事务调用 `ValidateAuthSessionWithTx`，并重新验证动作、因子资格和目标数据。发 grant 使用同包 `createAuthFlowWithTx`。首次设密优先沿用上游已定义的「先消费、失败重新授权」语义，再调公开 `ChangeUserPassword`，不要宣称二者同事务。

##### [P1-09] 改密后的会话版本升级保留旧 Refresh Secret，不能实现完整凭据轮换

- **文档位置**：A:350–352；R:115，认为旧 Refresh Cookie 保持不变即可安全无缝继续。
- **证据**：
  - `service/auth_session.go:200–231`，执行版本推进、吊销其他会话，最后 `issueAuthBundle(session, "", true)`。
  - `model/user_session.go:693–702`，只更新 `version`、`user_auth_version`、`last_active_at`，没有更新 `refresh_hash`。
  - `service/auth_session.go:249–266`，刷新使用数据库里当前版本和提交的旧 secret。
  - `middleware/auth.go:289–295`，非零版本绑定的 PAT 也会随 `AuthVersion` 变化失效。
  - ASVS `7.2.4`、`7.4.1` 要求重新认证后更新会话令牌并终止旧令牌。
- **场景**：同一设备的 Refresh Cookie 曾被复制。用户执行改密或手机号换绑后，其他 SID 被吊销，但被保留的当前 SID 所对应的旧 Refresh Secret 仍然有效。泄露的 Cookie 持有者仍可能获得新版本会话。同时，用户的自动化 PAT 可能突然失效。
- **修复**：高风险恢复和换绑优先撤销全部会话后重新登录。需要保留当前设备时，设计专用的安全事件旋转事务，同时替换 Refresh Secret、清空旧重放窗口、更新会话版本、签发新 Cookie。明确记录 PAT 失效范围与 API Key 是否另行吊销。原报告关于不能把空 `RefreshToken` 写入 Cookie 的判断正确，应保留。

##### [P1-10] 身份表只有外部身份唯一约束，没有用户侧唯一约束

- **文档位置**：A:133–151、238，要求一个账号默认只能绑定一个有效微信。
- **证据**：方案只给 `(provider, app_id, subject)` 建唯一索引，`UserId` 是普通索引。仓库已有 `model/external_identity_claim.go:17–26,33–56`，明确使用 provider-subject 和 provider-user 两个唯一约束保证双向单一归属。`model/user_oauth_binding.go:13–15` 也采用双唯一索引。
- **场景**：两个并发绑定请求分别提交不同微信 OpenID，或两个不同手机号，均不违反现有唯一索引。数据库允许同一个 user 拥有多个活动主身份，换绑、找回和最后登录方式判断随即出现歧义。
- **修复**：增加 `(user_id, provider, app_id)` 唯一约束。如果微信策略要求整个开放平台仅一个微信身份，再按对应业务维度调整。绑定、换绑、解绑统一锁用户并在事务内复核现有归属，唯一冲突按归属重新读取。优先评估已有 `ExternalIdentityClaim` 的双向约束逻辑。

##### [P1-11] 微信和 OIDC 单个固定名称 Cookie 无法可靠处理多标签页与域名别名

- **文档位置**：A:237、369–371、388–390、470–472、502；R:20–24。
- **证据**：
  - [RFC 6265 §4.1.2](https://www.rfc-editor.org/rfc/rfc6265.html#section-4.1.2)规定同名、同域、同路径的新 Cookie 会替换旧 Cookie。
  - [MDN SameSite=Lax 说明](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Set-Cookie#lax)允许符合条件的跨站顶级安全方法导航，不保证跨站 POST 或不同 Host 的 Cookie 可用。
  - `web/src/routes/(auth)/sign-in.tsx:24–50`，只声明 `redirect` 查询字段，已有登录态会在组件渲染前重定向。
  - `web/src/routes/__root.tsx:69–78`，其他标签完成登录后会触发当前标签重新加载。
- **场景**：标签 A 发起扫码，标签 B 再发起一次，B 覆盖 `wx_flow`，A 扫码完成后无法通过 Cookie 哈希检查。另一个确定场景是从 `www.tokenduo.cn` 发起并写 host-only Cookie，却回到配置的 `https://tokenduo.cn`，Cookie 不会发送。已登录用户绑定微信时也会被 `/sign-in` 的守卫提前跳走。
- **修复**：认证前统一规范化 Host，或者准确保存并校验发起浏览器实际 origin。使用稳定的短期浏览器关联 secret，配合服务端多个独立 transaction ID，或按事务创建有数量限制的 `__Host-` Cookie。登录与绑定使用不同回跳入口，绑定回跳进入已登录安全页。单纯切换浏览器标签不会使 Cookie 消失，真正要解决的是覆盖、会话变化和错误回跳域。

##### [P1-12] 微信首次关联缺少可在 MFA 完成后安全提交身份绑定的状态机

- **文档位置**：A:237–240、472，要求手机号已经归属 A 且开启 2FA 时先完成二验，再写微信绑定。
- **证据**：
  - `service/login_verification.go:28–35`，现有登录 Payload 只携带版本、登录方法和特定 GitHub 迁移字段。
  - `service/login_verification.go:145–175`，完成登录时只处理既有 GitHub 绑定迁移。
  - `model/login_verification.go:52–85`，二验消费与会话创建在同一事务中。
  - `controller/login_verification.go:149–169`，完成后直接调用 `writeLoginResponse`。
- **场景**：若在 `setupLogin` 前写入微信绑定，用户未完成 MFA 就已经添加新身份。若先调用 `setupLogin`，进入二验后原控制器调用已经结束，现有完成逻辑不会回来执行微信绑定。跨库首次认领同样存在这一断点。
- **修复**：P1 最简单的闭环是先正常完成手机号登录与 MFA，再由已认证的安全页消费绑定意图，通过一次独立强认证和目标确认提交微信绑定。绑定意图必须包含目标 UID、AuthVersion、OpenID、AppID、浏览器关联和有效期。后续确需单步完成，再增加受控的 pending binding 事务扩展点。

##### [P1-13] `code`、`state`、`wx_ticket` 将进入现有 Gin 请求日志

- **文档位置**：A:237、504、558–559，要求日志不记录可用认证票据。
- **证据**：
  - `main.go:280`，生产应用安装 `middleware.SetUpLogger(server)`。
  - `middleware/logger.go:37–49`，仅对 `/api/oauth/` 和 `/oauth/` 整段去除查询字符串，其他路径调用 `SanitizeURLForLog`。
  - `relay/common/relay_utils.go:70–99`，敏感参数集合中没有 `code`、`state`、`wx_ticket`、`ticket`、`nonce`。
  - `middleware/logger_test.go:42` 现有测试覆盖旧 OAuth 路径。
- **场景**：微信回调、OIDC 回调、前端 `/sign-in?wx_ticket=...` 在前端执行 `replaceState` 之前就经过了服务器日志。Cookie 绑定降低了票据单独泄露的可利用性，但不能满足不留明文票据的审计要求。
- **修复**：认证回调和票据中转路径使用请求日志路径白名单，整段去除 query。Nginx access log、APM、前端埋点和错误上报同步处理。现有 `middleware/logger.go` 有 2 个块，可通过新增一个受控扩展点或现有块内追加调用完成，并补日志回归测试。

##### [P1-14] Host-only Cookie 没有实现服务端会话与品牌站点绑定，热开站还会遇到 Origin 403

- **文档位置**：A:99–101、427–438、553–555、584，承诺会话与 Host 绑定、后台新增域名无需重启。
- **证据**：
  - `model/user_session.go:42–57`，会话没有 `site_id` 或 origin。
  - `service/auth_token.go:26–27,60–74`，使用全局 issuer 和 audience。
  - `service/auth_session.go:130–146`，验证用户、SID、版本、状态，没有 Host 参数。
  - `service/auth_session.go:333–344`，Refresh Cookie 使用全局 `SessionCookieDomain` 与 `SessionCookieSecure`。
  - `middleware/auth_origin.go:61–75`，同源判断依赖 Go 侧 `request.TLS`，其他来源要命中启动时的可信 URL。
  - `common/session_cookie.go:46–116`，可信列表从环境变量初始化。
  - `deploy/coding/b-dual-host/env.append.example:16–18`，现有双域示例明确配置共享父域 Cookie。
- **场景**：同一签名密钥和数据库下，当前 dashboard Bearer 令牌没有品牌受众约束。另一方面，nginx 终止 TLS 后使用 HTTP 回源，新域名只进入 BrandRegistry，没有进入 `SESSION_COOKIE_TRUSTED_URL`，登录成功后刷新或登出可能返回 403。继续沿用旧双域示例还会破坏 host-only 目标。
- **修复**：P1 明确要求 `SESSION_COOKIE_SECURE=true`、`SESSION_COOKIE_DOMAIN` 为空，并预登记所有 HTTPS origin。认证请求使用精确 Host 白名单，未知 Host 拒绝。若要求服务端站点隔离，还需增加受验证的 SID→site 关联，并在普通认证、刷新和敏感操作时执行。实现动态可信 origin 前，不承诺无重启开站。

##### [P1-15] 中心 SSO 独立建表没有补齐登出、吊销、认证强度与跨库传播

- **文档位置**：A:156–161、323、490–498、582；R:89–105。
- **证据**：
  - `controller/auth_session.go:47–90,110–145`，当前退出和设备吊销仅处理本地用户会话。
  - `model/user_session.go:726–746`，`RevokeAllUserSessions` 操作 `UserSession`，没有中心表联动。
  - `service/auth_session.go:130–146`，校验的是所在数据库的用户版本。
  - [OIDC Core §2](https://openid.net/specs/openid-connect-core-1_0.html#IDToken)要求 `auth_time` 表达实际认证发生时间，`amr` 表达真实认证方法。ASVS `7.1.3`、`7.3.1`、`7.3.2`、`7.4.1`、`6.8.4` 涉及联邦会话和认证新鲜度。
- **场景**：用户在品牌站点击退出，品牌站无法直接清除中心域 host-only Cookie。用户再次点击登录，中心仍可能免登。中心密码修改只改变中心库版本，香港独立库的已签发会话继续有效。SSO 表也没有保存 `auth_time`、`amr`，复用 7 天会话时无法准确表达最近一次强认证时间。
- **修复**：明确区分本站退出、中心退出、全矩阵吊销。中心表保存认证时间、实际方法、绝对期限、空闲期限、设备关联和签发版本。跨库使用可验证、幂等的登出通知或短周期中心状态校验，定义最大吊销延迟。禁止用单库 `AuthVersion+1` 承诺即时全网冻结。

##### [P1-16] OIDC 授权码重复兑换的吊销逻辑顺序错误，现有 AuthFlow API 也无法直接实现所述处理

- **文档位置**：A:497、556，先判断 code 已消费并吊销，再检查 `client_id`、`redirect_uri`、PKCE。
- **证据**：
  - ASVS `10.4.2` 规定的是第二次**有效**兑换请求触发拒绝与关联令牌吊销。
  - `model/auth_flow.go:217–234`，`GetAuthFlow` 遇已消费行返回 `nil, ErrAuthFlowConsumed`。
  - `model/auth_flow.go:254–285`，`ConsumeAuthFlowWithAction` 遇已消费行也返回错误，调用者拿不到原始 flow。
  - [RFC 6749 §4.1.2](https://www.rfc-editor.org/rfc/rfc6749.html#section-4.1.2)规定授权码单次使用及重复使用处理。
- **场景**：合法客户端已经兑换授权码。另一个请求提供了相同 code，但 verifier 或客户端不正确。按总纲顺序，错误请求仍可导致合法授权被吊销。若直接使用现有 helper，又无法获得已消费记录的 `grant_id`。
- **修复**：独立实现授权码兑换事务，持锁读取包括已消费状态在内的记录，先认证客户端并验证全部绑定参数，再处理有效重放。首次消费和授权记录持久化须同事务完成。有效重放吊销后必须提交，再向客户端返回业务错误，防止吊销更新随错误回滚。

##### [P1-17] OIDC 旧账号认领仍可能被回收手机号接管，且缺少强制 UserInfo 主体一致性校验

- **文档位置**：A:205–214、498、504。允许在旧账号认领时再次用本站短信确认，未明确校验 UserInfo 的 `sub` 与 ID Token 的 `sub` 一致。
- **证据**：
  - [OIDC Core §5.1](https://openid.net/specs/openid-connect-core-1_0.html#StandardClaims)中 `phone_number_verified` 表达验证发生时的控制权。
  - [OIDC Core §5.3.2](https://openid.net/specs/openid-connect-core-1_0.html#UserInfoResponse)要求客户端严格核对 UserInfo 与 ID Token 的 `sub`，不一致时不得使用 UserInfo 返回的值。
  - `model/user.go:1066–1092`，现有密码登录会验证存量密码和账号状态。
- **场景**：旧账号 A 具有密码和余额，但没有 MFA，手机号已经重新分配。新号主在中心验证手机号，再完成本站同一号码的短信验证，两个证明依赖同一个已转移的因子，仍能永久关联旧账号。若 UserInfo 与 ID Token 主体不一致，还可能把错误手机号用于认领。
- **修复**：手机号匹配只产生候选，不自动授予旧账号归属。旧账号关联必须通过原账号已有的独立可信因子，或者经过受控恢复和人工复核。要求精确校验 UserInfo.sub、ID Token.sub、issuer、nonce、audience 和所需认证强度。跨库不要仅凭一次中心 `phone_number_verified` 自动创建长期有效的本地短信登录身份。

##### [P1-18] 首购核销与邀请赠送没有接入实际账务关键路径

- **文档位置**：A:162–164、260–266、306、577、611–617。承诺手机号、支付账户和设备只能享受一次优惠。
- **证据**：
  - `controller/apiduo_coding_plan_purchase_guard.go:12–25`，下单前检查 `model.HasPriorPlanPurchase(userId, plan.Id)`。
  - `model/subscription.go:580–598`，订单回调、余额购买、管理员绑定的关键事务再次按 `userId + plan.Id` 检查。
  - `model/user.go:725–737`，`FinishInsert` 会触发邀请额度增加，而且部分错误被 `_ =` 忽略。
  - `model/user.go:689–690,753–754`，注册额度写入发生在用户创建阶段。
- **场景**：仅在认证模块建立 `user_promo_entitlements`，现有购买路径完全不读取它，同手机号关联不同账号、其他注册渠道的账号仍可分别通过原首购判断。若在注册时直接核销未来首购资格，则尚未购买的用户可能被提前标记为已享受。
- **修复**：分别设计注册赠送、邀请奖励、首购特惠三种核销事件。同一优惠需要多维度唯一时，使用独立的资格主体记录，不能只建手机号唯一键。下单时预占，支付和订阅创建事务中确认，失败时幂等释放。P1 没有接入账务关键路径之前，关闭新渠道相关优惠或限制其领取资格。

##### [P1-19] 自动调用 `BindInvite` 会绕过现有用户主动确认，且上一轮复核误读了接口和返回值

- **文档位置**：A:263–266；R:126–129，声称 `UserInviteSelf` 自动消费，重复绑定返回 `already_bound`，登录收尾应直接绑定。
- **证据**：
  - `router/apiduo_routes.go:327–338`，真实接口为 `POST /api/apiduo/coding-plan/invite/touch`、`GET /api/apiduo/coding-plan/invite/self`、`POST /api/apiduo/coding-plan/invite/bind`。
  - `controller/apiduo_invite.go:67–81,86–98`，touch 保留首次有效 Cookie，self 获取展示数据。
  - `model/apiduo_invite.go:502–511,558`，未绑定时返回 `candidate`。
  - `web/src/features/apiduo-coding-plan/console/coding-plan-invite-card.tsx:113–137`，明确要求用户确认，支持跳过，并告知绑定后不可更改。
  - `model/apiduo_invite.go:408–425,448–454`，`BindInvite` 返回 `(string, error)`，同码时返回邀请人名称，没有 `already_bound` 成功类型。
- **场景**：用户打开带邀请码的链接后选择登录，原系统允许跳过邀请。新流程在登录时直接绑定，导致用户在未确认的情况下永久归属邀请人。并且普通跨站跳转后回到原 Host，host-only Cookie 仍然可以读取，并不会必然丢失。
- **修复**：保留现有候选、确认、绑定三阶段。flow 只承载经过服务端校验的候选归因，回站后仍由用户确认。`aff` 与 Token Plan 邀请分别处理。创建用户时显式赋值 `InviterId`，参照 `controller/oauth.go:516–521`，单独传给 `FinishInsert(inviterId)` 不会补写该列。

##### [P1-20] 三库索引兼容性结论错误，master 判断也不等于分布式迁移互斥

- **文档位置**：A:138、151、205、527–530；R:43–44。以 864 字节小于 3072 字节推导三库兼容。
- **证据**：
  - `AGENTS.md:101–110` 要求支持 MySQL 5.7.8、PG 9.6 及 SQLite，并执行真实数据库迁移验证。
  - [MySQL InnoDB Limits](https://dev.mysql.com/doc/refman/8.0/en/innodb-limits.html)规定 4KB 页的索引键上限为 768 字节，且旧行格式存在 767 字节前缀限制。
  - `model/main.go:219–231,484–489`，迁移确实只在 master 初始化路径执行。
  - `common/init.go:91`，实际判断为 `IsMasterNode = os.Getenv("NODE_TYPE") != "slave"`，没有自动选主或分布式互斥。
- **场景**：在 4KB 页的 utf8mb4 MySQL 实例，864 字节联合索引已超过上限。跨库映射的 `issuer varchar(255)` 和 `subject varchar(64)` 还会形成更长的索引。蓝绿部署若两个实例均未显式配置 slave，也可能同时执行 AutoMigrate。
- **修复**：使用规范化外部身份摘要作为固定长度唯一键，保留原值用于精确核对。OIDC issuer 优先使用预登记的整数配置 ID，subject 严格区分大小写。迁移使用单迁移执行者或明确的互斥机制。三库均执行空库、上版升级、二次启动和并发唯一性验证。当前结论只能确认迁移挂载点可用，不能确认数据库兼容。

##### [P1-21] Passkey 中心统一 RP 与同库本地短信二验无法直接组合

- **文档位置**：A:58–61、235、237、317–323、634，计划统一注册在中心 RP，同时所有本地登录都复用 `setupLogin`。
- **证据**：
  - `model/passkey.go:24–25,211–216`，每用户唯一凭据，更新时物理删除原凭据后创建新凭据。
  - `model/login_verification.go:32–38`，登录策略检查是否存在任意 Passkey，不区分当前 Host。
  - `service/passkey/service.go:97–122,138–157`，按凭据 RP 和允许的 Origin 筛选。
  - `controller/login_verification.go:56–66,123–133`，校验凭据 RP 与实际 WebAuthn 会话。
  - `controller/passkey_test.go:261–285`，明确覆盖父域不能使用子域 RP 的情况。
- **场景**：用户唯一 Passkey 注册在 `passport.tokenduo.cn`。用户随后在 `tokenduo.cn` 或 `jieapi.cn` 使用短信登录。后端发现用户有 Passkey，发起强制二验，本地页面却不能完成中心 RP 的 WebAuthn。只有这一种 MFA 的用户被卡住。
- **修复**：P1 保留存量 RP，不推行中心迁移。登录时根据当前 Host 判断可用强因子，无法本地完成时跳对应可信认证域，携带浏览器绑定的继续认证事务。中心验证完成后必须安全完成原始本地 challenge，禁止直接忽略已登记 Passkey。

##### [P1-22] 密码恢复和弱口令策略未覆盖现有其他密码入口

- **文档位置**：A:240、547–548、626，宣称已开启 MFA 的账号不能单凭弱因子重置，并将泄露密码检查列为可选。
- **证据**：
  - `router/api-router.go:65`，现有 `/api/user/reset` 仍然注册。
  - `controller/misc.go:381–414`，邮箱验证码通过后直接生成并返回新密码。
  - `model/user.go:1212–1236`，邮箱重置修改密码并吊销会话，没有在该流程验证 MFA。
  - `common/account_password.go:34–63`，`HashAccountPassword` 实施长度、编码和哈希算法检查，没有常见密码或泄露密码检查。
  - ASVS `6.2.4`、`6.2.11`、`6.2.12`、`6.3.4`、`6.4.3`。
- **场景**：已启用 MFA 的用户无法仅通过短信重置密码，但另一条邮箱恢复链路仍可变更密码并强制现有会话失效。该路径不会自动绕过下一次登录的 MFA，因此这里不认定为已证实的完整账号接管。另一方面，关闭泄露密码检查后，方案无法满足宣称的 L2 密码策略。
- **修复**：所有密码设置、修改、恢复统一应用密码策略。邮箱和短信恢复共享 MFA 决策及恢复状态机。引入本地可用的常见口令和泄露密码检查，避免把线上第三方依赖变成唯一可用校验渠道。

##### [P1-23] 用户删除没有清理新身份、SSO 会话和 Passport 映射，手机号可能被永久占用

- **文档位置**：A:147–152、156–161、205、519，新增独立表，同时承诺极少修改上游。
- **证据**：
  - `model/user.go:969–1001`，用户软删除只处理版本、PAT、本地用户记录和本地会话。
  - `model/user.go:1046–1062`，硬删除显式列举现有认证数据表。
  - `model/external_identity_claim.go:111–116`，`releaseAllExternalIdentitiesWithTx` 只删除已有 `ExternalIdentityClaim`。
  - v2 提出的独立身份表没有外键级联或删除钩子。
- **场景**：用户注销账号后重新注册相同手机号，身份表仍指向旧用户，唯一约束阻止新绑定。硬删除后仍可能遗留可查询的身份和长期 SSO 记录。与主体 ID 复用结合时，问题会进一步扩大。
- **修复**：定义封禁、软删除、恢复、硬删除四种事件的身份保留与释放规则。软删除期间保留受控墓碑，硬删除必须在同一事务释放允许重新绑定的身份、吊销会话，永久主体标识及防重复优惠记录按独立生命周期保留。需要依靠现有删除事务时，应正面承认必要的上游挂载成本。

##### [P1-24] 跨库微信入口与同库票据链路互相矛盾

- **文档位置**：A:237 将 S3 定义为「所有站通用」，在发起站创建 `wechat_oauth`，由中心读取，随后发起站消费中心签发的 ticket；A:267–269 又明确禁止跨库消费。
- **证据**：
  - `model/auth_flow.go:144–150`，TokenHash 依赖本实例 `common.SessionSecret`，记录写入本实例 `DB`。
  - `model/auth_flow.go:217–224`，查询也使用当前实例 `DB`。
  - A:121–123 明确三套物理隔离数据库。
- **场景**：`apiduo.cn` 在香港本地建立微信 state，微信回调中心库，中心没有对应记录，因此无法换取身份。即便所有实例碰巧使用相同 SessionSecret，也无法让不同数据库自动共享记录。
- **修复**：明确 S3 只属于同库站和 Passport 中心域。跨库站统一先启动 OIDC 客户端事务，在中心域内发起并完成微信扫码，最终只把 OIDC 授权码返回跨库站。两种票据不跨越数据库边界。

---

#### P2（改进建议 / 体验与运维加固）

##### [P2-01] Discovery 两种标准的路径解释写反，OIDC 端点契约也不完整

- **文档位置**：A:181–194、488–498。
- **证据**：
  - [OIDC Discovery 1.0 §4](https://openid.net/specs/openid-connect-discovery-1_0.html#ProviderConfig)规定在带路径的 issuer 后追加 `/.well-known/openid-configuration`。
  - [RFC 8414 §3、§5](https://www.rfc-editor.org/rfc/rfc8414.html#section-3)规定 OAuth 元数据的 `.well-known` 位于 issuer 路径之前。
  - [OIDC Core §3.1.2、§5.3](https://openid.net/specs/openid-connect-core-1_0.html#AuthorizationEndpoint)要求 Authorization 和 UserInfo 端点同时支持 GET 和 POST，`prompt=none` 不得弹出登录界面。
- **故障场景**：开发者按照 A:184 实现错误路径，标准客户端无法自动发现。即使采用 A:192 的正确路径，部分客户端的 POST 授权、POST UserInfo 或静默登录仍不符合标准契约。
- **修复**：保留 A:192 的 discovery 路径。纠正 A:184 的解释，补 POST、`prompt=none`、`max_age`、scope 白名单、错误响应和客户端认证元数据。60 秒 code TTL 是合理的本项目安全策略，不能归为 RFC 9700 规定的唯一时长。

##### [P2-02] 合并预算与管理页方案不满足仓库现行约定，接口清单还有多处冲突

- **文档位置**：A:433–454、470、508–535、614；R:37–51。
- **证据**：
  - `docs/apiduo/CONVENTIONS.md:12–27,115–119`，新增管理页必须登记 admin 导航、路由守卫及七语言文件，历史超限文件禁止继续增加块。
  - `tools/markercheck/main.go:284–295,547–578,759–790`，新增块和新增行分别计数，删除成本还会判断上游行归属。
  - `web/src/routes/(auth)/sign-in.tsx:4–50` 已有 5 个 BEGIN。
  - `git ls-tree` 核查发现 `web/src/lib/status-query.ts` 和 `web/src/routes/(auth)/sign-in.tsx` 均已存在于 sync-base。
  - `web/src/features/apiduo-coding-plan/lib/surface.ts:86–116`，coding 门面允许 `/security`、`/otp`，不包含 `/auth-passport`。
- **故障场景**：选项 A 在已有 14 块的文件继续增加块，与仓库约定冲突。选项 B 通过 NavApps 绕开必需的 admin 导航登记，现有 guard 测试不会发现遗漏。微信 start 在 A:237 写 POST、A:470 写 GET，按不同章节实现和登记 PAT 规则会造成接口或测试不一致。A:614 还保留已被正文废弃的上游三块方案。
- **修复**：P1 暂不新增管理页面，站点配置采用受控静态部署。统一微信 start 为 POST。补齐 `password/set-initial`、`wechat/bind`、`phone/unbind`、OIDC 客户端和管理接口清单，统一 grant 名称与 purpose。任何真实上游新增行均计入预算，删除数按工具实际算法认账。

##### [P2-03] `CodingPublicOriginForRequest` 不能自动修复 full 门面支付回跳

- **文档位置**：A:426–432，声称修改自有函数即可让全部支付与网关回跳按当前 Host 生效。
- **证据**：
  - `controller/return_path.go:26–35`，仅 coding 门面调用 `CodingPublicOriginForRequest`，full 门面仍使用 `system_setting.ServerAddress`。
  - `controller/return_path.go:37–41`，full 门面的支付回调仍走 `service.GetCallbackAddress()`。
  - `oauth/generic.go:94–99`，后端自定义 OAuth 使用 `RedirectBaseForRequest`。
  - `web/src/lib/oauth.ts:99–107`，前端使用 `window.location.origin` 拼接回调地址。
- **故障场景**：新增第二个 full 品牌后，支付返回地址仍可能落入主实例全局地址。`www` 别名与 canonical origin 不同时，OAuth 授权请求与服务端换码使用的 redirect URI 也可能不一致。
- **修复**：把浏览器返回地址、支付服务商通知地址、OAuth 回调地址分别定义。P1 只支持确定的 canonical Host，并逐个验证已部署支付通道。不要为了认证工程顺带承诺所有支付链路已经完成按站点隔离。

---

### 3. 上一轮自我复核报告的复核

#### 3.1 对报告各项结论的独立裁定

报告实际列出 **4 个 P0、6 个 P1、5 个 P2 子项**，没有给出可逐一对照的 12 项编号。因此按报告原有编号复核，避免遗漏。

| 上轮项目 | 本轮裁定 | 依据与修正 |
|---|---|---|
| P0-1 OAuth Login CSRF | **认同核心判断** | `controller/oauth.go:77–84,121–130,280–288` 证实匿名 state 缺少浏览器绑定。应补存量入口治理及多标签页策略。 |
| P0-2 markercheck | **部分认同** | 4、26、14、6 等块数真实。删除成本并非简单累计所有 `-` 行，见 `tools/markercheck/main.go:759–790`。两种管理页选项均未完全满足约定。 |
| P0-3 PNVS | **部分认同** | 赠送签名、验证码覆盖、明确禁回显和核验结果判断正确。本地 flow 未形成云端验证码强绑定。`ReturnVerifyCode` 文档表中有示例 `true`，未找到明确默认值说明，不宜宣称已核实默认值。 |
| P0-4 验证码 2.0 | **部分认同** | `T002`、`T005`、场景校验及 RAM 权限正确。将 Fail-Closed 一概认定为 P0、宣称短时 PoW 能可靠挡住自动化，没有充分依据。 |
| P1-1 独立中心 SSO | **认同拆表，修正安全结论** | `service/auth_session.go:75–88` 有真实签发限制。独立表可以隔离配额，但必须补齐吊销、新鲜度、过期和清理。 |
| P1-2 自有 Step-up | **不认同已经闭环** | `controller/security_enrollment_test.go:663–669` 已明确证明无密码、无上游 OAuth 的用户不可获取有效上游验证方法。 |
| P1-3 自动建号与邀请 | **部分认同，邀请部分应撤回** | 4 位 AffCode 确实存在碰撞。`InviteSelf` 只返回候选，`BindInvite` 需要主动确认，详见 P1-19。 |
| P1-4 PAT 路由声明 | **认同可行性** | `middleware/apiduo_announcement_routes.go:11–24` 有先例。匿名路由无需因此引入 `UserAuth()`，具体行为见下节。 |
| P1-5 跨库 HMAC | **认同** | `model/auth_flow.go:144–150,217–224`。另外，即便密钥相同，也不能解决物理数据库不共享的问题。 |
| P1-6 微信回跳 | **认同最终采用前端 POST 消费** | `controller/user.go:159–224` 支持该形式。报告前面的 GET 签发替代方案不应保留，回跳页必须处理已登录守卫和并发。 |
| P2-1 ASVS | **不认同已完整对齐** | 缺少 `6.3.3`、`6.3.4`、`7.2.4`、`7.5.1` 等决定性要求，且 `6.2.12` 不能作为无影响的可选开关。 |
| P2-2 全量 PKCE | **认同策略，修正公式** | 全量 S256 是合理策略。A:497 的具体算法必须改正。 |
| P2-3 跨库 sub | **不认同永久安全结论** | 整数主键有生命周期问题。`model/user_oauth_binding.go:85–104` 还证明 `CreateUserOAuthBindingWithTx` 本身并不要求已有会话，A:205 对另建表理由的解释有误。 |
| P2-4 赠送签名提示 | **认同** | 赠送签名限制有官方依据，还应考虑自动重试更换签名。实际转化损失需要 A/B 数据。 |
| P2-5 Footer 来源 | **认同待核查** | `controller/misc.go:69` 使用全局 Footer。仅凭页面展示不能断言线上实际使用了 nginx `sub_filter` 或不同代码分支。 |

#### 3.2 对用户特别关心的函数与隐藏耦合逐项核验

**一、`setupLogin` 的真实契约**

| 核验事项 | 实际行为及证据 |
|---|---|
| 可否从自有 controller 调用 | 可以。`controller/user.go:159`，同包新增文件可以直接调用私有函数。 |
| 是否要求用户已经设置密码 | 不要求。`service/login_verification.go:45–63` 只要求有效用户、版本、方法和策略。空密码不会成为密码登录后门，`model/user.go:1087–1092` 明确拒绝空密码。 |
| 是否检查封禁和版本 | 会。`service/login_verification.go:46–54` 先检查权威状态和 AuthVersion，`controller/user.go:173–203` 再进行会话签发。 |
| `AuthVersion=0` 是否会自动补救 | 不会。`StartLoginVerification` 在入口即拒绝非正版本。`model/user.go:113` 的 GORM 默认值为 1，创建后应使用真实数据库生成的用户对象。 |
| TOTP、Passkey | 已启用任一因子就进入二验策略，两者均启用时可以作为替代方法。全部不可用时会拒绝。见 `service/security_verification.go:356–409`。 |
| 无需二验的结果 | `controller/user.go:207–224` 返回 `success/data`，data 包含 `access_token`、`token_type`、`access_expires_at`、`session`、`user`，并写 Refresh Cookie、登录时间、审计。 |
| 需要二验的结果 | `service/login_verification.go:80–88` 返回 `require_verification`、`flow_token`、`expires_at`、`methods`，不签发会话。`controller/auth_flow_test.go:391–403` 对此已有断言。 |
| 二验完成 | `controller/login_verification.go:149–169` 最终复用 `writeLoginResponse`。 |
| 前端是否能够直接消费 | 可以。`web/src/features/auth/hooks/use-auth-redirect.ts:83–109` 接受 bundle 或 challenge，后者进入 `/otp`。coding 门面明确放行 `/otp`。 |
| 现有 ApiduoSignIn 是否已实现短信 | 没有。`web/src/features/apiduo-login/index.tsx:359–364,836` 实际仍渲染上游 `UserAuthForm`。需要显式新增短信组件及结果消费。 |
| 登录方法审计 | `controller/user.go:112–134` 优先读取 `c.GetString("login_method")`，未设置的新路径会落为 `unknown`。短信、微信和 OIDC 都必须显式设置。 |

**结论**：同库 `sms/verify` 可以直接使用 `setupLogin`，v2 这一点成立。登录成功不需要额外调用 `authRotationData`，但前端必须实际经过 `handleLoginResult`，不能只根据 HTTP 200 或 `success=true` 直接跳转控制台。

`authRotationData` 用于已登录会话安全变更，与登录结果是两种不同契约。`web/src/lib/auth-session.ts:144–165` 还要求旋转响应的 SID 与当前 SID 相同。

**二、PAT map、匿名端点与路由测试**

这一项可以明确排除用户提出的一个担忧。

**匿名接口即使声明为 `accessTokenSessionRule`，也不会单纯因为该声明被自动拒绝。**

| 路由中间件 | 无凭据请求 | 有效普通或 legacy PAT |
|---|---|---|
| 不挂 `UserAuth` / `TryUserAuth` | 正常进入 handler | 规则表不会自动执行身份准入 |
| `TryUserAuth()` + SessionRule | 作为匿名请求进入 | 不授予 PAT 身份，按匿名继续 |
| `UserAuth()` + SessionRule | 401 | 满足其他前置条件时返回 403 `AUTH_SESSION_REQUIRED` |
| `UserAuth()` + AnyRule | 401 | 允许符合身份要求的 PAT |

证据链如下。

- `router/api-router.go:18–34`，`/api` 公共中间件为路由标签、压缩、访问令牌审计、请求体清理、全局限流，没有全局 `UserAuth()`。
- `middleware/audit.go:276–298`，全局 PAT 审计末尾执行 `c.Next()`。
- `middleware/auth.go:76–82`，只有识别为 PAT 后才调用 `enforceAccessTokenRoute`。
- `middleware/auth.go:105–131`，可选鉴权拒绝的 PAT 降为匿名。
- `middleware/auth.go:324–349`，SessionRule 确实先于 legacy 放行判断。
- `middleware/auth_test.go:297–306,482–495` 已覆盖匿名、无权限 PAT、失效 JWT、SessionRule、legacy PAT。
- `middleware/access_token_routes.go:55,61` 现有匿名 OAuth 发起与回调本身就使用 SessionRule，路由则挂 `TryUserAuth()`。

**测试断言也已核实。**

1. `router/access_token_scope_test.go:108–126` 确实调用 `SetApiRouter`，并注册其他 dashboard、relay、任务和 MCP 路由。
2. `router/access_token_scope_test.go:137–160` 枚举 `/api/` 和 `/pg/`，非 exempt 路由要求恰好一条声明，同时反向检查全部声明都已注册。
3. `router/access_token_scope_test.go:162–174` 对权限路由另有 `scope` 类型和权限映射断言。
4. `router/access_token_scope_test.go:232–267` 的 AST 测试扫描 `../service/*.go` 非测试文件中的包级 `VerificationScope*` 常量，要求 `AccessTokenVerificationScope` 已登记。
5. `middleware/access_token_routes.go:488–500`，同一路由如果同时使用静态 map 和权限路由注册会 panic。
6. `router/apiduo_routes.go:35–53,59–75` 支持新增模块函数。现有路由中未找到会与 `/api/apiduo/auth/*`、`/api/apiduo/oidc/*` 发生必然冲突的通配符。

因此自有 `init()` 写静态规则表**在当前仓库可行**。需要纠正的是把 `AnyRule` 理解为匿名规则的说法，以及假设登记规则后就自动具备会话鉴权。

建议将 `/sms/verify` 的匿名登录与已登录绑定操作拆开，不让同一路径因 `scene` 不同承担两套授权语义。以实际注册的 method 和 FullPath 同步声明规则，不能按运行时开关有时注册路由、有时不注册，却始终加载静态 map。

**三、AuthFlow 字段、清理周期与事务行为**

| 项目 | 当前源码事实 | 判定 |
|---|---|---|
| `TokenHash` | `model/auth_flow.go:48`，`char(64)` | 足够。43 字符是原始随机 token 的 Base64URL 长度，数据库保存的是 64 字符 HMAC 十六进制。 |
| `Purpose` | `model/auth_flow.go:49`，`varchar(32)` | 方案所列 `sms_stepup_grant`、`wechat_bind_phone`、`oidc_client_flow`、`oidc_code` 等均可容纳。 |
| `Provider` | `model/auth_flow.go:50`，`varchar(64)` | 当前场景名称可容纳。 |
| `Intent` | `model/auth_flow.go:51`，`varchar(16)` | 不要把未来任意长 action 字符串直接放入此列。 |
| `SessionId` | `model/auth_flow.go:53`，`varchar(64)` | 当前 UUID SID 可容纳。 |
| `Payload` | `model/auth_flow.go:54`，`text` | 明确列出的短字段没有必然超长问题。MySQL TEXT 上限为 65,535 字节，需给 URL、context 和序列化后总长度设限。 |
| 随机令牌 | `model/auth_flow.go:34,152–174` | 32 字节 CSPRNG，RawURLEncoding 后为 43 字符。 |
| 哈希 | `model/auth_flow.go:144–145`、`common/crypto.go:12–15` | HMAC-SHA256，使用 SessionSecret 派生的用途隔离密钥。 |
| 清理 | `main.go:508`、`service/auth_cleanup.go:10–25,48` | master 启动时执行一次，之后每小时一次。 |
| 清理条件 | `model/auth_flow.go:35,306–309` | 过期超过 24 小时，或消费超过 24 小时。不会提前删除未消费的正常有效 flow。 |
| 原子消费 | `model/auth_flow.go:245–286` | 条件 UPDATE 抢占，action 失败时整体回滚。 |
| 失败次数 | `model/email_binding.go:98–149` | 业务错误在闭包外返回的思路正确，必须独立处理失败计数的提交。 |

MySQL 字段大小依据 [MySQL String Data Type Syntax](https://dev.mysql.com/doc/refman/8.0/en/string-type-syntax.html)。

另一个应纠正的事实是 A:276 所说的 `common/verification.go`「容量上限 10」。实际 `common/verification.go:23–25,36–45,87–93` 是超过 10 后触发过期清理，并没有强制只保存 10 条。其进程内存储、不支持多实例共享的判断仍然成立。

**四、`ChangeUserPassword`、版本与缓存**

真实签名为 `model/account_security.go:21`：

```go
func ChangeUserPassword(identity AuthSessionIdentity, update *User, firstPassword bool) error
```

`service/auth_token.go:41` 声明 `type AuthIdentity = model.AuthSessionIdentity`，所以方案给出的三参数调用**类型和参数顺序正确**。

需要保留的具体行为如下。

- `model/account_security.go:22–57` 会哈希密码、验证当前会话、复核首次设密状态，非首次修改还要求 `OriginalPassword`。
- 该函数不自行消费 Step-up proof，必须在进入前完成授权。
- `model/user_auth_cache.go:189–214`，版本增量之前会设置 Redis 拒绝旧版本的 fence。数据库事务回滚时，Redis 副作用不会同步回滚。
- `model/user_auth_cache.go:235–262`，`PublishUserAuthCache` 是可能失败的操作，而且不会直接覆盖账户额度。
- `controller/user.go:917–939`，上游顺序确实是改密、通知、发布缓存、推进当前会话、返回 `authRotationData`，还附带 `has_password` 和 `notification_warning`。
- `controller/auth_session.go:184–194`，`authRotationData` 没有 `user` 字段，不能直接当作首次登录 bundle 使用。
- `service/account_security.go:47–56`，没有邮箱时 `NotifyAccountSecurityChange` 直接返回 `nil`，不会生成站内通知或手机号通知。

必须设计**数据库已经提交但缓存发布或会话推进失败**的返回语义。不能告诉用户操作未发生然后让用户重复提交。推荐返回“安全设置已生效，请重新登录”，并提供可靠的缓存修复路径。

**五、阿里云外部接入复核**

| 项目 | 官方核实结果 |
|---|---|
| PNVS 签名 | 当前发送 API 要求赠送签名配赠送模板，不支持直接使用自定义签名。 |
| `CodeLength` / `CodeType` | 6 位、1 代表纯数字，合理。默认长度是 4 位，必须显式指定。 |
| `ValidTime` / `Interval` | 300 秒、60 秒均符合官方参数。 |
| `DuplicatePolicy` | 1 覆盖同场景旧码，2 允许多个有效码。 |
| `ReturnVerifyCode` | 必须显式传 false。官方文档表格中的示例 true 不足以证明默认值。 |
| `AutoRetry` | 默认开启，允许运营商失败后更换签名等方式重试，v2 没有处理这一体验和审计差异。 |
| `CheckSmsVerifyCode` | 以 `Model.VerifyResult == "PASS"` 为有效核验依据。`OutId` 可以传入，但没有官方强绑定承诺。 |
| 自生成验证码 | 可以通过模板参数直接传入，官方核验接口不负责校验该类自定义验证码。 |
| 验证码 2.0 | 上海 endpoint、`SceneId`、原样传递 `CaptchaVerifyParam`、`T001/T002/T005` 判断方向正确。 |
| 验证码 RAM | `yundun-afs:VerifyCaptcha` 正确。 |
| 验证码去重字段 | 官方响应文档写作 `CertifyID`，传入自定义 `UserCertifyId` 时可能透传自定义值。不能假设任意来源的 ID 都具有服务端生成的单次验证唯一性。 |

依据 [PNVS 发送接口](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-sendsmsverifycode)、[核验接口](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-checksmsverifycode)、[短信认证计费与接入](https://help.aliyun.com/zh/pnvs/getting-started/sms-authentication-service-novice-guide)、[验证码服务端接入](https://help.aliyun.com/zh/captcha/captcha2-0/user-guide/server-access)、[验证码 RAM 最小权限](https://help.aliyun.com/zh/captcha/captcha2-0/user-guide/authorize-a-ram-user-to-access-alibaba-cloud-captcha)。

**六、Studio 映射核查**

A:218–225 对单运营主库的推荐方向正确。

`model/apiduo_user_domain_studio.go:31–34,162–174,266–321` 证实默认使用 `external_id`，默认 realm 为 `default`，并且当前代码已经会拒绝允许范围内同一个外部 ID 对应多条 Studio 用户的歧义。

Studio 外部设计文件 `multi-scene-studio-architecture-v4-hardened.md:188–196` 中提出的只读聚合、后台补偿交给 BFF 的设计可以保留。但是 `external_id` 是业务系统的关联标识，OIDC `sub` 是认证主体标识，二者可以映射，无需强制相等。

**七、合并预算与只读验证证据**

| 执行的只读命令 | 实际结果 |
|---|---|
| `git log -1 --format='%h %s'` | `e8655afb9 fix(security): 修复 E2E 发现的 SSRF 域名拨号 panic、Redis 配额滑窗不记账与脱敏漏网` |
| `wc -l docs/apiduo/auth-architecture-*.md` | `649`、`172`，合计 `821` |
| `rg -c 'APIDUO:[a-z0-9-]+:BEGIN'` | security_verification 4、model/main 26、scope_test 6、router/main 5、controller/user 3、misc 3、section-registry 14、sidebar 13 |
| `git ls-tree -r --name-only "$(cat .apiduo/sync-base)" -- ...` | `web/src/lib/status-query.ts` 和 `web/src/routes/(auth)/sign-in.tsx` 为上游已有文件。总纲列出的主要自有后端扩展文件不存在于基线。 |
| `git diff --numstat "$(cat .apiduo/sync-base)" -- ...` | `model/main.go` 原始差异 `192/20`，`security_verification.go` 为 `46/0`，scope 测试为 `29/0`，section-registry 为 `88/25`。 |
| `git diff --no-renames --diff-filter=M -U0 ...` 配合内存 AWK 按 markercheck 的格式过滤和 BEGIN 计数 | `files 489 blocks 2432 added 28306`，与预算文件前三项一致。 |
| `go run ./tools/markercheck -cost` | 退出码 1。`go: creating work dir: mkdir .../go-build...: operation not permitted`，只读沙箱禁止 Go 创建临时构建目录。 |
| `git --no-optional-locks status --short -- ...` | 两份评审对象仍为 `??` 未跟踪文件，与评审开始时一致。 |

`.apiduo/merge-budget.txt:1765–1768` 的当前预算确实是 `489 / 2432 / 28306 / 8915`。其中 `deleted=8915` 本次只确认了预算文件值，未重新完成全部上游 blame 计算。`model/main.go` 原始删除行 20 与上一报告成本删除行 19 的差异不能直接判定为报告错误，因为工具有上游归属过滤。

本次没有执行会创建测试数据库或构建产物的 Go、Bun 测试，也没有进行真实三库迁移。

---

### 4. 过度工程与 P1 最小可上线裁剪建议

**建议把 P1 定义为同库手机与微信身份接入、安全恢复基础能力、现有资产保护三个交付目标。**

当前 v2 的 P1 包含太多品牌运营、后台可视化、风控画像和未来联邦需求。5–7 人日不能作为可信的安全交付承诺。

#### 4.1 可以推迟的设计

| 设计 | 建议阶段 | 原因 |
|---|---|---|
| 完整 OIDC Provider、JWKS、Discovery | P2 | 同库站登录不依赖 OP。先解决本地身份状态机。 |
| `user_sso_sessions` 中心长期免登 | P2 | P1 微信回调只需要短期一次性事务，无需长期中心会话。 |
| 跨库 `user_passport_links` | P2 | 和 OIDC RP 一起实施，避免提前固化错误映射。 |
| Studio 跨库资产汇总、第三方 pairwise sub | P2/P3 | P1 不涉及跨库资产对账。 |
| 可后台编辑的完整 BrandRegistry | P2 | P1 使用固定受信 Host 配置，消除配置旁路。 |
| 统一中心 Passkey RP 与存量迁移 | P3 | 首版维持已注册的 RP 和登录路径。 |
| 公众号静默授权、小程序身份归集 | P2/P3 | 首版只做开放平台 `snsapi_login`。 |
| ASN、Tor、VPN 画像和复杂设备指纹 | P2 | 首版可采用可靠的手机号、IP、浏览器及总预算限制。 |
| 自研 PoW、自动切换多个短信供应商 | P2 | 需要额外的重放保护、移动端测试及降级成本验证。 |
| 独立风控大盘、可视化站点开通后台 | P2 | 首版保留指标、审计、告警和人工熔断即可。 |
| 全网冻结、跨站资产保护模式 | P3 | 需要跨库吊销协议。单站资产保护必须提前到 P1。 |

#### 4.2 最小但安全不缩水的 P1

**1. 固定部署边界**

- 同库站先支持 `tokenduo.cn`、`jieapi.cn` 和微信回调中心域。
- 使用受信的静态 Host→站点配置，包含 canonical origin、允许登录方式、是否允许自动注册。
- 明确设置 host-only Cookie，可信 HTTPS origin、nginx 真实 IP 传递、后端可信代理范围。
- 禁止在新品牌入口访问尚未补齐浏览器绑定的旧匿名登录方式。
- `passport.tokenduo.cn` 在 P1 只承担微信 OAuth 回调和受控交接。

**2. 最小数据结构**

| 数据结构 | P1 必要性 | 核心约束 |
|---|---|---|
| `user_auth_identities` | 必须 | 外部主体唯一、用户身份槽位唯一、规范化与审计、删除生命周期 |
| 现有 `auth_flows` | 必须 | 短时验证码、微信事务、继续认证、操作 grant |
| 短信当前发送代次 | 必须 | 同号同通道只有一个当前有效代次，支持原子占位与并发核验 |
| `user_promo_entitlements` | 开启优惠时必须 | 实际账务事务核销，不能只在注册时记录 |
| `user_sso_sessions` | 暂缓 | 同库第一阶段不提供长期跨域免登 |
| `user_passport_links` | 暂缓 | 由跨库 OIDC 阶段实施 |

推荐复用 `model/external_identity_claim.go` 的所有权约束设计。若身份元数据、AppID、验证时间和生命周期无法通过现有表表达，再新建完整身份表。

**3. 有明确授权语义的接口范围**

统一使用 `/api/apiduo/auth/*`，该前缀同时满足用户指定的约束和实际 `CONVENTIONS.md:43–53`。

| 接口 | 鉴权 | 核心用途 |
|---|---|---|
| `GET /site-config` | 匿名 | 只读公开品牌及登录能力 |
| `POST /sms/send` | 匿名、强限流 | 登录与注册发码 |
| `POST /sms/verify` | 匿名、浏览器绑定 | 验证手机号，判断注册、风险和二验 |
| `POST /wechat/start` | 匿名或明确绑定意图 | 创建独立扫码事务 |
| `GET /wechat/callback` | 仅中心 Host | 校验 state，微信换码，签发交接票据 |
| `POST /wechat/complete` | 浏览器事务绑定 | 消费票据，进入登录或手机号验证 |
| `POST /step-up/sms/send`、`verify` | 浏览器登录会话 | 受限动作验证 |
| `POST /phone/bind`、`rebind` | 浏览器会话和强授权 | 验证当前账户与目标号码 |
| `POST /wechat/bind`、`unbind` | 浏览器会话和强授权 | 绑定意图、归属复核和最后登录方式保护 |
| `POST /password/set-initial` | 浏览器会话和受控首次登记授权 | 解决纯手机用户首次安全升级 |

手机号找回密码如果属于首发硬需求，必须同时交付 MFA 恢复、已有邮箱恢复一致性和独立身份核验规则。无法完成时，首版不要开放仅凭短信重置存量高价值账号的能力。

**4. 登录与绑定的统一状态机**

```text
手机号 / 微信主认证
        ↓
服务端验证原始浏览器事务、用途、有效期和目标
        ↓
核实当前身份归属、账号状态、AuthVersion
        ↓
判断是否允许签发完整业务会话
        ├─ 风险过高 → 独立因子 / 受控恢复
        ├─ 未建立主身份 → 验证手机号并原子建号
        └─ 允许继续 → setupLogin
                         ├─ challenge → /otp → 完成二验
                         └─ bundle → applyAuthBundle
                                      ↓
                              已认证安全设置页
                                      ↓
                       独立确认并提交待处理身份绑定
```

这个流程保留现有登录出口，不需要复制 `writeLoginResponse`，也避免在微信确认后、MFA 完成前持久写入新身份。

**5. 短信风控最低要求**

- 服务端人机验证，国内优先阿里云验证码 2.0。
- 所有场景共享手机号发送冷却和日限额。
- IPv4、IPv6 `/64`、浏览器、账号、全局分层限流。
- 严格的当前有效发送代次与单次验证码消费。
- 短信、验证码两套独立费用预算，发送之前先占额度。
- Redis 不可用时进入受控拒绝或已验证的本地降级策略。
- 认证和绑定事件审计，失败事件同样记录，禁止验证码、票据、完整手机号进入日志。
- 首购、邀请和赠送能力按实际账务覆盖情况启用。

**6. 上线前必须通过的回归验收**

| 验收组 | 必测场景 |
|---|---|
| 身份唯一性 | 同手机号并发建号、同 OpenID 并发绑定、同一用户并发绑定不同微信、注销后重新注册 |
| 登录 | 空密码、封禁、AuthVersion 变化、锁定 TOTP、仅 Passkey、同时启用两者、会话配额耗尽 |
| 二验与授权 | 复制票据、重复提交、目标号码变化、会话被撤销、SessionVersion 变化、业务失败后凭证状态 |
| 浏览器 | 双标签并发扫码、跨域顶级导航、别名 Host、回跳前已登录、切换账号、刷新、退出 |
| PAT | 无凭据、正常会话、过期 JWT、scoped PAT、legacy PAT、通用 option 写入旁路 |
| 短信 | 跨场景重发、旧 flow 新验证码、重复核验、云端成功本地超时、锁号、预算耗尽 |
| 资产 | 新设备短信登录后读取 Key、创建套餐令牌、领取赠送、邀请确认、重复首购 |
| 数据库 | SQLite、MySQL、PostgreSQL 真实实例，空库、升级、二次启动、唯一索引和回滚并发 |
| 可观测性 | Gin、nginx、APM、审计日志中不出现真实认证票据 |
| 合并成本 | 实跑 markercheck 普通模式与 `-cost`，确保路由和 AST 测试全部通过 |

现有可扩展测试入口包括 `controller/auth_flow_test.go:70,118,225,266,334`、`controller/security_enrollment_test.go:656,709,738,860`、`middleware/auth_test.go:241,439`、`model/auth_flow_test.go:84`、`controller/passkey_test.go:261`。优先扩展已有测试，避免为每一层重复创建测试文件。

---

### 5. 待验证假设

以下项目**不计入上述 27 项确认缺陷**。

| 待验证事项 | 当前证据缺口 | 所需实验或配置核查 |
|---|---|---|
| 微信网站应用只能填写一个回调域、每月修改 5 次 | 本次官方微信文档访问失败，没有取得可独立核验的当前平台规则。 | 在已认证开放平台账号查看网站应用配置页和当前审核规范，保存带日期的规则截图。 |
| 微信应用名称 ≤10 个汉字、官网备案主体授权书、审核 1–7 日、认证每年 ¥300 | R 和 A 的叙述不能代替当前官方审核规则。 | 逐条核对开放平台申请表字段、费用页面、官网内容要求和授权主体要求。 |
| `passport.tokenduo.cn` 可直接使用 `tokenduo.cn` 的备案状态 | 页脚、DNS、HTTPS 200 均不能单独证明备案主体与接入状态。 | 核对工信部备案查询、接入商备案系统、主体证件、微信开放平台认证主体、实际回调域验证要求。 |
| 微信 `state` 对 `-`、`_` 和 43 字符 Base64URL 的兼容性 | 本地 token 长度已经确认，微信网站应用当前字符集限制未取得一手规则。 | 通过测试应用验证 URL 编码、拒绝授权、错误回调、超时和不同字符集 state。 |
| `snsapi_login` 换码必返 `unionid`，公众号 `snsapi_base` 可直接关联网站身份 | 尚未取得目标应用、公众号实际绑定关系和各接口返回样本。 | 以同一测试微信分别完成网站扫码和公众号授权，核对 AppID、OpenID、UnionID 及缺失字段处理。 |
| PNVS 赠送签名一定降低到达率或转化率 | 官方文档只证明签名限制，无法证明本站实际转化影响。 | 按运营商、地区、设备、签名分组统计回执成功率、首条到达时间、60 秒验证完成率、重发率和投诉率。 |
| PNVS `ReturnVerifyCode` 默认 true、云端 PASS 是否立即消费、`OutId` 是否影响实际匹配 | 公开参数说明不足以证明全部行为。 | 使用专用测试号码验证省略参数、不同发送代次、不同 SchemeName、重复核验和回执关联。任何测试日志均须脱敏。 |
| PNVS 正式环境可当天无等待开通 | 测试号码能力与面向公众正式发送能力可能存在账户级差异。 | 核对 RAM 授权、赠送模板、控制台正式发送额度、站点及业务审核状态。 |
| 现网 core-4 实际 Cookie、nginx、代理和两个品牌库的配置 | 本次没有连接生产主机，无法验证实际情况。 | 只读核对部署版本、容器数据库指向、Cookie 域、可信 origin、代理链、默认 vhost、TLS 证书 SAN 和真实 IP 头。 |
| `-2` 页脚来源为 nginx 替换或其他代码分支 | 当前 `controller/misc.go:69` 是全局 Footer，不能证明生产差异来源。 | 对照后端直连响应、反代响应、容器版本及配置中的响应体替换规则。 |
| `BrandRegistry.ForHost` 引入递归读锁或导入环 | 尚无实现，不能假定开发者一定通过 `model` 或二次 `RLock` 读取。 | `controller/misc.go:47–48,178,191–192` 已持有 `OptionMapRWMutex` 读锁。实现时使用独立不可变快照，增加并发更新设置与读取 `/api/status` 的测试。 |
| MySQL 默认排序规则影响 OpenID、OIDC subject 和随机邀请码的区分 | `model/main.go:903–919` 只要求字符集能够存中文，未强制身份字段区分大小写。生产排序规则未知。 | 查询各库实际字段排序规则，使用仅大小写不同的测试身份核对查询和唯一约束。身份标识应按协议要求精确比较。 |
| 4 位 AffCode 在生产的真实失败率 | 均匀 62 进制空间与实际数据库排序规则可能不同。 | 统计实际注册冲突错误和字段排序规则。独立计算在 62 进制均匀模型下，1 万次生成至少一次碰撞概率为 96.61%，但已有 1 万个不同码时，下一次撞码概率仅约 0.0677%。`controller/user.go:306–312` 与 `common/gin.go:288–299` 还证明上游注册失败通常返回 HTTP 200、`success=false`，并非必然 HTTP 500。 |
| 中心认证域与各部署实例是否存在共用 Redis 命名空间 | 当前仓库能证明部分用户缓存键按数字 UID 构造，无法证明不同物理库是否共享同一 Redis DB。 | 核对各数据库对应的 Redis 实例、DB 编号、键前缀及密钥隔离，验证不同库相同 UID 不会相互污染。 |
| 三库实际迁移耗时、锁等待及蓝绿并发迁移影响 | 新表尚未实现，当前只读环境无法执行真实迁移。 | 使用脱敏的代表性升级库，在真实 SQLite、MySQL、PG 上测量迁移耗时、锁持有、并发启动及事务回滚行为。该项完成前不能宣称三库兼容。 |