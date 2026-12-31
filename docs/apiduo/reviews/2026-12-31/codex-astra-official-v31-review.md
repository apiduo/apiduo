### 1. 总体裁决

**REJECT_REWORK**

v3.1 的同库本地认证、跨库 OIDC、独立身份表和复用上游会话体系四项主干决策可以保留，但当前版本仍存在账号恢复策略、微信状态机、事务边界和前端会话契约方面的阻断性问题。**仅修订 P1 还不能开工，须先解决 P0，再修订全部 P1 并冻结接口契约，之后可以开工 P1。** 本次完整通读了 609 行总纲，独立核对仓库源码、现有测试及官方规范，未引用此前其他评审报告作为证据。评审严格只读，未编译、未执行测试、未修改文件，安全结论限于设计契约与防御控制核对，未实施认证绕过或会话滥用验证。

### 2. 确认缺陷清单

以下行号均对应当前工作区。总纲尚未实施，所列缺陷指设计本身的矛盾、遗漏或与现有代码不兼容之处，不代表线上已经发生相应故障。

#### P0 — 阻断架构定稿

**P0-01　密码恢复与休眠策略缺少统一的身份保证要求**

- **位置**　§4.2 第 145–149 行、§4.4 第 237 行、§11 第 517–518 行。
- **证据**　`controller/user.go:90-108` 的密码登录执行 `user.ValidateAndFill()` 后调用 `setupLogin(&user, nil, c)`。`service/login_verification.go:49-63` 读取现有认证状态，`model/login_verification.go:12-21` 的状态包含 `HasPassword`、`HasTwoFA`、`HasPasskey`，没有自有手机号休眠状态。[ASVS 5.0.0 V6.1.3、V6.3.4、V6.4.3](https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/en/0x15-V6-Authentication.md) 要求认证路径一致执行安全策略，恢复流程保留已启用的 MFA。
- **影响**　§4.2 将休眠判断定义在短信登录流程，§4.4 找回密码只明确了 24 小时冷静期和 MFA 条件。两者没有共同定义休眠资产账号恢复密码所需的既有身份证明。第 237 行明确规定重置后不自动登录，因此不能认定该接口本身会立即签发会话，也没有依据认定它会刷新 `last_verified_at`。但现有上游登录实现不会自动替新模块执行该策略。
- **修订**　建议将以下条款列为全局不变量。

  > 所有依赖手机号证明身份的登录、账号认领和凭据恢复操作，在签发授权或变更凭据前统一执行休眠策略。休眠资产账号必须完成预先登记的独立因子验证或等强度人工恢复。密码重置不更新 `last_verified_at`，不签发登录会话。恢复过程中刚建立的凭据不得作为本次恢复所要求的独立身份证明。

  同步补充 §12 的恢复策略验收矩阵，覆盖休眠与活跃、24 小时边界、MFA 状态及恢复后的凭据状态。

#### P1 — 开工前必须修订

**P1-01　`/sms/send` 的路由鉴权与场景前置条件直接冲突**

- **位置**　§4.1 第 119 行、§8.1 第 393 行、§8.2 第 407 行。
- **证据**　`middleware/auth.go:105-135` 的 `TryUserAuth` 与 `:55-87` 的 `authHelper` 才调用 `setDashboardAuthContext`。该函数在 `:394-405` 设置 `id`、`session_id` 和认证版本。`middleware/audit.go:274-297` 明确注明 `It does not grant authentication.`
- **影响**　按 §8.1 注册的匿名 handler 不能直接取得 §4.1 要求的有效登录身份。现有审计中间件不能承担会话鉴权。
- **修订**　建议明确拆分接口，保留统一发送服务与共享限额。

  | 发码入口 | 允许场景 | 前置条件 |
  |---|---|---|
  | `POST /sms/send` | `login`、`password_reset` | 匿名 |
  | `POST /phone/sms/send` | `bind`、`phone_rebind` | `UserAuth`、SessionRule |
  | `POST /wechat/pending/sms/send` | `wx_bind` | 指定 pending 及其 Cookie |
  | `POST /device/sms/send` | 设备确认 | 有效设备确认中间态 |
  | `POST /step-up/sms/send` | 独立 Purpose | 登录会话及当前绑定手机号 |

  路径均相对于 `/api/apiduo/auth`。

**P1-02　新设备确认、休眠微信补验和 MFA 找回缺少完整状态转换**

- **位置**　§4.2 第 146–150 行、§4.3 第 192–208、218 行、§4.4 第 237 行、§8.2 第 409–425 行。
- **证据**　`model/auth_flow.go:64-80` 分别定义 flow 创建与消费条件。`service/login_verification.go:91-93` 的原生二验只查 `Purpose: model.AuthFlowPurposeLoginVerification`。`controller/login_verification.go:34-39` 的验证成功出口为 `completeVerifiedLoginResponse`。
- **影响**　接口表没有明确新设备短信发码、重发和设备 flow 创建规则。`dormant_wechat` 有发起说明，§4.3.2 没有对应 handoff 消费分支。MFA 找回只有原则，原生登录二验成功出口会完成登录，不能直接充当仅授权重置密码的出口。
- **修订**
  - 设备确认使用独立 Purpose，明确创建、发送、消费、失效四个动作，号码由服务端确定。
  - `wechat/start` 与 `handoff` 增加 `dormant_wechat` 分支，保存和核验父 `dormant_step` 引用。
  - 增加 `POST /password/reset/verify-factor` 与受限的重置提交契约，或明确 P1 对已开 MFA 的账号仅开放人工恢复。
  - 休眠密码补验无需再次发送短信，须单独定义其验证次数和失效状态。

**P1-03　`wechat_pending` 的延期操作与实际 API 不兼容**

- **位置**　§4.3.2 第 197–204 行。
- **证据**　`model/auth_flow.go:293-303` 实际执行

  ```go
  result := applyAuthFlowMatch(DB.Model(&AuthFlow{}), token, match).
      Where("consumed_at IS NULL AND expires_at > ? AND payload = ?", time.Now(), expected).
      Update("payload", payload)
  ```

  `service/login_verification.go:11` 定义 `LoginVerificationTTL = 5 * time.Minute`。
- **影响**　现有函数只修改 payload，既不修改 `expires_at`，也不接受调用者的事务。第 201 行所称顺延至 15 分钟无法由该调用实现。pending 延长也不会改变原生二验的五分钟期限。
- **修订**　新增接收 `tx` 的自有状态转换函数，一次条件更新 payload、状态及过期时间，并明确只允许延期一次。同步更新 pending Cookie 的期限，分别处理 pending 和原生 challenge 超时。

**P1-04　微信分支 B、休眠补验和主动绑定缺少统一的意图关联**

- **位置**　§4.2 第 146–148 行、§4.3.1 第 159–180 行、§4.3.2 第 201–208 行。
- **证据**　`service/login_verification.go:28-35` 的 `loginFlowPayload` 只存认证版本、登录方法及 GitHub 迁移字段。`web/src/stores/auth-store.ts:63-66` 的 `PendingLoginVerification` 只有 `challenge` 和 `redirectTo`。
- **影响**　上游二验不会自动携带自有 `pending_id`。休眠 flow 没有记录来源绑定意图，主动绑定也未明确何时将扫码结果写回最初的 pending。最终确认提交 `{}`，同一浏览器存在多个待确认意图时缺少唯一选择依据。
- **修订**　将 pending 明确定义为 `awaiting_phone → awaiting_dormant/awaiting_login → awaiting_confirmation → consumed`。每个关联 flow 保存父意图 ID，主动绑定扫码完成后原子更新原 pending，查询与确认均显式指定 `pending_id`，由服务端核对 Cookie、账号和版本。分支 A 在建号事务内直接终结 pending。

**P1-05　多标签页验收目标与当前会话模型冲突**

- **位置**　§4.3.1 第 175–181 行、§12 第 554、563 行。
- **证据**　`service/auth_session.go:16,333-345` 使用固定名称 `new_api_refresh` 和固定路径 `/api/user/auth`。`web/src/lib/auth-session.ts:136-141` 在 SID 变化时广播 `authenticated`。`web/src/routes/__root.tsx:69-78` 收到不同 SID 后执行 `clearAuthentication(false)` 和 `window.location.reload()`。[RFC 6265 §4.1.2](https://www.rfc-editor.org/rfc/rfc6265.html#section-4.1.2) 规定同名、同域、同路径 Cookie 会被替换。
- **影响**　独立的临时 Cookie 能隔离交接凭证，无法保证同一浏览器同站两个标签各自保持不同账号。遍历所有 hint 的 Hook 也无法判断哪个意图属于当前标签。
- **修订**　将验收目标改成“多笔扫码意图独立，最终同站共享一个浏览器登录会话”。发起标签保存非秘密关联 ID，仅处理自己的交接。已登录 `/console` 收到不同账号的登录意图时，先显示明确的切换确认，再完成新会话签发。取消时保留当前会话。

**P1-06　交接 Cookie 规范和前端落点仍不完整**

- **位置**　§3 第 103 行、§4.3.1 第 175–179 行、§4.3.2 第 197、207 行、§8.3 第 431–435 行。
- **证据**　`web/src/routes/_authenticated/route.tsx:15-27` 未登录时转到 `/sign-in`。`web/src/features/apiduo-coding-plan/standalone/authenticated-surface-layout.tsx:27-30` 只分发两种布局。[MDN Set-Cookie](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Set-Cookie) 规定 `__Host-` 必须搭配 Secure、显式 `Path=/`、无 Domain，未指定期限时通常为会话 Cookie。
- **影响**　`wx_pending` 只明确了 HttpOnly，未统一规定 Path 和 Max-Age。普通 `auth_handoff_hint_*` 没有 `__Host-` 的前缀约束。已登录布局挂 Hook 后，仍缺少展示绑手机、补验、切换确认的组件契约。先删除 hint 再请求也缺少失败恢复机制。
- **修订**　统一临时 Cookie 属性表，pending 为 600 秒、合法延期后 900 秒、交接为 120 秒、休眠为 600 秒。提示 Cookie 可使用 `__Host-auth_handoff_hint_*`，始终仅作提示。两种布局共用交接状态组件，区分处理中、可恢复失败和终态。

**P1-07　短信核销事务要求没有覆盖所有业务分支**

- **位置**　§2.2 第 82 行、§4.1 第 131–136 行、§4.3.2 第 199–201 行、§4.4 第 234–237 行。
- **证据**　`model/auth_flow.go:245-281` 的 `ConsumeAuthFlowWithAction` 自建 `DB.Transaction`，先条件更新 `consumed_at`，再执行 `action(tx, &consumed)`。`model/auth_flow_test.go:84-109` 明确断言 action 失败后 `assert.Nil(t, flow.ConsumedAt)`。
- **影响**　换绑第 235 行已经明确双 flow 同事务核销。首次绑定和密码重置表格没有同等明确的 SMS 核销要求。自动注册及微信分支 A 又同时出现先消费和建号事务内消费两种描述，无法据此确定唯一提交边界。
- **修订**

  > 云端核验通过后，手机号绑定、换绑、重置密码、自动建号和微信首次建号均在唯一业务事务中核销对应本地授权并完成业务写入。每笔条件核销必须检查 `RowsAffected == 1`。多 flow 统一使用接收当前 `tx` 的实现，不重复调用独立事务入口。

**P1-08　换绑 grant 的签发、消费和重试语义相互矛盾**

- **位置**　§4.4 第 235 行、§5.3 第 288–297 行、§8.2 第 422–425 行。
- **证据**　`model/auth_flow.go:148-152` 的 `CreateAuthFlow` 使用全局 DB。`service/security_verification.go:568-581` 在独立事务内消费上游 proof。`service/security_verification.go:667-690` 的 `VerifyTwoFactorCode` 会调用 `ValidateTOTPAndUpdateUsage` 或 `ValidateBackupCodeAndUpdateUsage`。
- **影响**　§4.4 写成一次提交时现场签 grant，§5.3 和接口表又要求预先签发。`phone_rebind` 与 `phone.rebind` 两种 action 并存。数据库事务回滚不能撤销先前独立完成的验证副作用。绑定 `sms_flow_id` 后重发产生新 ID，旧 grant 也不能继续匹配。
- **修订**　统一采用 `step-up/verify` 预签发、`phone/rebind` 双票据同事务核销。action 固定 `phone.rebind`，上下文固定目标 `sms_flow_id`。同一 flow 的可恢复错误保留未消费 grant，重发短信或更换目标后重新授权。删除“任何失败均无需重验”的承诺。

**P1-09　事务锁序没有统一，且与硬删除存在反向获取顺序**

- **位置**　§4.3.2 第 204 行、§4.4 第 235、238 行、§5.3 第 295–297 行。
- **证据**
  - `model/auth_flow.go:254-277` 先更新 flow，再执行回调。
  - `model/auth_flow.go:111-121` 的 `ValidateAuthSessionWithTx` 先锁 user，再锁 session。
  - `model/user.go:1013-1029,1046-1058` 的硬删除先推进用户版本，再依次删除 `UserSession`、`AuthFlow`。
  - `model/user_auth_cache.go:195` 再次调用 `lockForUpdate` 读取 user。
- **影响**　文档同时定义 `flow → user → session` 和 `user → session → flow`。同一事务重锁自身 user 行本身不足以构成死锁，但多事务涉及同一批记录时存在锁序冲突风险。当前未实测数据库死锁。
- **修订**　明确自有多表事务采用统一锁序，优先对齐用户生命周期操作，固定多笔 flow 的处理顺序。区分单独消费 proof 的兼容路径。将 MySQL、PostgreSQL 并发冲突与 SQLite 写冲突纳入验收，事务重试不得重复外部调用。

**P1-10　Redis fence 回滚后的暂时拒绝没有纳入失败契约**

- **位置**　§4.4 第 235、237–240 行。
- **证据**　`model/user_auth_cache.go:198-205` 先调用 `SetUserAuthVersionFence(userId, next)`，随后才更新数据库。`:42-45` 的 TTL 为 `cacheTTL + max(cacheTTL, 60)`。`model/user_cache.go:136-140` 在版本下界高于数据库版本时返回 `ErrUserAuthCachePending`。`model/user_cache_auth_version_test.go:73-96` 明确模拟回滚、时间推进和恢复。
- **影响**　数据库回滚后 Redis pending fence 可以继续存在，部分认证请求会暂时失败。它有自动过期机制，不能描述为永久脏数据，也不能承诺立即可重试。调用版本推进函数还意味着事务内确实存在 Redis 网络操作。
- **修订**　保留现有拒绝机制。将版本推进安排在业务校验结束后，明确暂时不可用的错误语义、重试提示和监控。提交后缓存发布失败与数据库回滚必须分别处理，禁止直接无条件删除 fence。

**P1-11　短信代次与 PNVS 的成功、超时和重发语义不完整**

- **位置**　§4.1 第 121–132 行、§5.1 第 257–260 行、§5.3 第 286 行。
- **证据**　`model/auth_flow.go:127-141,254-256` 的最终核销条件不包含短信代次。[阿里云发送接口](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-sendsmsverifycode) 规定 `DuplicatePolicy=1` 覆盖旧码。[核验接口](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-checksmsverifycode) 定义 `Model.VerifyResult` 和方案名匹配，未承诺本地业务事务失败后的幂等重验。
- **影响**　云端调用前的 Redis 预检不能证明业务提交瞬间代次仍然有效。全局单手机号最新代次与 step-up 独立方案保留登录码的目标也需要统一定义。第 132 行“码本身未变，重试安全”缺少依据。
- **修订**　共享冷却、预算与验证码有效代次分别建模。明确同方案发送与核验的串行化规则，最终核销需要有可验证的代次一致性条件。定义 `核验中、已确认、结果未知、已核销、已失效` 状态。已确认结果只允许完成原业务，无法确认时提供重新发码恢复路径。

**P1-12　step-up 策略遗漏 Passkey，新增认证方式也未统一要求重新认证**

- **位置**　§4.3.2 第 206–208 行、§4.4 第 234 行、§5.3 第 283–287 行、§11 第 530 行。
- **证据**　`model/login_verification.go:17-20` 单独记录 `HasPasskey`。`service/security_verification.go:358-363,389-395` 先收集 TOTP 和 Passkey，只有 `len(methods) == 0` 才回退密码或 OAuth。`controller/security_enrollment_test.go:209-215` 明确覆盖已有 Passkey 和禁用 Passkey 的行为。[ASVS V7.5.1](https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/en/0x16-V7-Session-Management.md) 要求敏感认证属性变更前完成充分重新认证。
- **影响**　自有策略无法完整表达仅 Passkey、Passkey 加密码、因子暂不可用等状态。主动绑定手机或微信也没有明确既有身份的近期重新认证要求。
- **修订**　按 `HasTwoFA / HasPasskey / HasPassword / HasMobile` 列出完整决策表。支持 Passkey 验证或明确拒绝并引导恢复，禁止将已登记但不可用的因子视为未登记。主动新增登录方式统一要求操作级重新认证，目标身份验证单独执行。

**P1-13　限流、Redis 不可用和枚举防护的验收条件不完整**

- **位置**　§4.1 第 119–132 行、§4.2 第 147 行、§5.2 第 277 行、§8.1 第 396–400 行、§11 第 516 行。
- **证据**　`middleware/rate-limit.go:125,145,164-175` 直接使用 `c.ClientIP()`，未做 IPv6 `/64` 归一化。`:251-277` 的用户限流依赖 `c.GetInt("id")`。`middleware/rate_limit_test.go:203-229` 断言 Redis 运行期故障时 IP 和用户限流均返回 500。
- **影响**　独立 mark 不自动提供 `/64` 聚合。Redis 启动时禁用与运行期异常的行为不同。休眠密码验证没有明确独立尝试次数。固定响应耗时下界仅在 §11 提及，未落实为所有相关场景的响应契约。
- **修订**　所有短信发送入口统一执行共享预算的故障拒绝策略，明确 Redis 未启用、超时、计数缺失的处理。增设休眠 flow 次数上限和账号维度退避。按场景规定验证前的响应体、状态码和响应时间一致性要求，覆盖注册、绑定、找回及不可用账号。[OWASP Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#login-throttling) 与 [Forgot Password](https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html) 均有对应要求。

**P1-14　自动建号路径遗漏上游初始化语义**

- **位置**　§2.2 第 79–84 行。
- **证据**　`model/user.go:632-642` 的 `prepareForInsert` 只处理邮箱和密码。`:753-762` 还执行 `user.Quota = common.QuotaForNewUser` 和 `user.SetSetting(defaultSetting)`。`:97` 的 Quota 默认值为 0。`:725-727` 的 `finishInsert` 根据全局配置记录注册赠送日志。
- **影响**　按文档直接 `tx.Create` 时，未明确赋值的注册额度可能为零，提交后仍记录赠送日志，造成账实不一致。
- **修订**　明确复制上游建号初始化规则，仅替换需要自定义的 AffCode、用户名和身份字段。若产品决定手机号注册不享受赠送额度，应同步调整对应日志和奖励流程，不得沿用相互矛盾的默认行为。

**P1-15　登录结果、业务中间态和首次设密轮换需要三个独立的前端契约**

- **位置**　§4.1 第 137–139 行、§4.4 第 238–240 行、§8.3 第 434 行。
- **证据**　`controller/auth_session.go:184-194` 的 `authRotationData` 只有四个字段，不含 `user`。`web/src/lib/auth-session.ts:113-119` 的 `isAuthBundle` 强制 `isAuthUser(value.user)`。`web/src/features/auth/hooks/use-auth-redirect.ts:91-108` 对非 bundle 且非 challenge 的值抛出 `AuthOperationError('Login failed')`。`web/src/lib/http-client.ts:75-76` 提供 `applyAuthRotation` 入口。
- **影响**　首次设密返回值与 `handleLoginResult` 不匹配。`dormant_verify`、`device_sms_required`、`verify_phone_for_wechat` 也不能直接传入该函数。现有安全中心设密 UI 仍调用上游 proof 流程，见 `web/src/features/security/components/dialogs/change-password-dialog.tsx:108-127`。
- **修订**　明确以下分派规则。

  | 响应 | 前端处理 |
  |---|---|
  | `AuthBundle / LoginChallenge` | `handleLoginResult` |
  | `next_step` | 自有状态机处理 |
  | `authRotationData` | `acceptAuthRotation: true`、`singleUseAuthorization: true`，刷新 profile |

  首次设密响应补齐上游 `controller/user.go:932-934` 的 `has_password` 和通知结果。明确纯手机账号进入自有首次设密组件的入口。

#### P2 — 文档准确性及验收修订

**P2-01　PAT 审计说明错误，覆盖测试范围描述不完整**

- **位置**　§8.1 第 386–395 行。
- **证据**　`router/api-router.go:22-34` 先挂 `AccessTokenAudit()`，再注册自有路由。`middleware/audit.go:278-305` 对可识别的 PAT 创建审计上下文和响应包装。`router/access_token_scope_test.go:129-175` 比较路由和规则键，并额外检查 permission scope。
- **影响**　不挂 `UserAuth` 无法取消全局审计包装。路由覆盖测试通过也不能证明 handler 已正确挂载会话鉴权。
- **修订**　将“避免触发 AccessTokenAudit”改为“匿名路由不建立认证身份，仍继承全局 PAT 审计”。增加真实路由的匿名、浏览器会话、scoped PAT、legacy PAT 行为断言。

**P2-02　合并预算基线已经过时**

- **位置**　§9.2 第 462–465 行。
- **证据**　`.apiduo/merge-budget.txt:1778-1781`，`tools/markercheck/main.go:358-373` 使用 `budget[fields[0]] = value`，最后一组覆盖历史记录。

  | 指标 | v3.1 | 当前文件有效值 |
  |---|---:|---:|
  | files | 489 | 494 |
  | blocks | 2432 | 2440 |
  | added | 28306 | 28378 |
  | deleted | 8915 | 8921 |

- **影响**　按旧基线更新预算会错误归因已有变动。文中的迁移调用示例实际为三行 Go 语句。
- **修订**　使用当前有效值作为估算基准。若只新增三行调用，估算 added 为 28381，最终仍以实施后的实际工具输出为准。本次没有运行 markercheck。

**P2-03　ASVS 对照表缩减了部分规范要求**

- **位置**　§11 第 514、521–522、530 行。
- **证据**　[ASVS 5.0.0 V6 官方原文](https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/en/0x15-V6-Authentication.md) 中，V6.3.3 对 L2 应用访问提出多因子或组合认证要求，放宽需要完整理由和补偿控制。V6.5.5 规定带外认证请求最长十分钟。V6.6.1 对 SMS 还要求号码事先验证、提供更强替代方式及向用户告知风险。
- **影响**　仅写敏感场景 MFA、明确有效期和认识 SMS 风险，不能完整表达原条款。十五分钟的 pending 是否属于带外认证请求，要根据其实际授权能力分类。
- **修订**　对照表增加“适用范围、已满足、部分满足、例外依据、待验证”列，将单短信登录和首次号码登记分别说明，避免把设计意图当作合规结果。

**P2-04　旧 OAuth 入口隔离示例与动态路由的覆盖范围不相符**

- **位置**　§4.3.3 第 220–228 行、§12 第 551 行。
- **证据**　`router/api-router.go:72-78` 同时注册固定路径及 `apiRouter.GET("/oauth/:provider", ...)`，而文档 nginx 示例只枚举有限的 provider 名称。
- **影响**　静态枚举无法证明与所有动态注册的提供商集合一致。
- **修订**　将品牌允许的 OAuth 入口定义为显式白名单，统一核对真实注册路由、前端展示和入口层配置。验收应检查配置一致性，不能只验证两个示例。

### 3. 已核实无误的关键点

1. **`Intent` 列及 SQL 条件真实存在。** `model/auth_flow.go:51,74-80,127-140` 为 `varchar(16)`，非空 Intent 会生成 `Where("intent = ?", match.Intent)`。现有五种常规短信 scene 均能容纳。设备确认和 step-up 需要另外明确 Purpose 契约。

2. **flow 的条件核销与回滚语义成立。** `model/auth_flow.go:250-281` 先执行条件 UPDATE，再检查受影响行数并调用 action。`model/auth_flow_test.go:13-70,84-109` 已有绑定、过期、重复消费和事务回滚测试。

3. **首次设密必须传旧 identity。** `service/auth_token.go:41` 确实为类型别名。`model/account_security.go:21-57` 使用 `identity.UserID` 更新密码，传入仅含 Password 的对象可行。`service/auth_session.go:200-231` 和 `model/user_session.go:686-708` 核对旧版本并推进当前会话，不轮换 RefreshHash。文档这部分后端调用顺序成立。

4. **`setupLogin` 确实分为 challenge 和完成登录两个出口。** `controller/user.go:159-170,207-223` 与 `service/login_verification.go:45-88` 相互吻合。显式设置 `login_method` 也有必要，`controller/user.go:112-134` 对未知路径默认返回 `unknown`。

5. **PAT 覆盖测试不会因为匿名路由没有鉴权中间件而直接报错。** 已全文核对 `router/access_token_scope_test.go:1-269`。`:137-160` 使用 `route.Method + " " + route.Path` 精确比较，参数名和尾斜杠必须一致。`:162-174` 检查指定 permission 路由，`:212-230` 检查权限目录，`:232-268` 检查 VerificationScope 常量。该文件无名为 `accessTokenRouteRuleTargetsExist` 的额外断言函数。

6. **`middleware.init()` 静态追加规则的方式成立。** `middleware/apiduo_announcement_routes.go:11-23` 存在先例。`middleware/access_token_routes.go:488-520` 区分静态 map 和带锁的动态 permission map。[Go 初始化规范](https://go.dev/ref/spec#Package_initialization) 确认包初始化顺序执行。在初始化期间没有额外并发读写、运行期不再修改静态 map 的前提下，无需新增锁。

7. **两个限流工厂的签名与独立 mark 方案成立。** `middleware/rate-limit.go:164,251` 均为 `(maxRequestNum int, duration int64, mark string) func(c *gin.Context)`。`:57-63` 的 Redis 键分别为 `rateLimit:v2:ip:<mark>:<ip>`、`rateLimit:v2:user:<mark>:<uid>`。`common/init.go:140-141` 确认 CT 默认 20 次/1200 秒。自有路由仍继承 GA 全局桶。

8. **迁移挂点行号正确。** `model/main.go:219-231` 非 master 跳过迁移，`:438-450` 位于参数列表，`:484-489` 为完整语句块，适合追加迁移调用。`common/init.go:91` 确认 `NODE_TYPE != "slave"`。

9. **Passkey 保留原 RP 的依据成立。** `model/passkey.go:24-25` 的 UserID 为单列唯一索引。`service/passkey/service.go:107-123` 同时筛选 credentialRPID 和 Origin，不匹配时返回 `ErrRPIDUnavailable`。P1 不能承诺已有 Passkey 自动跨根域可用。

10. **PNVS 的主要参数判断正确。** [官方发送文档](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-sendsmsverifycode) 支持 `CodeType=1`、`DuplicatePolicy=1` 和显式关闭返回验证码。[官方核验文档](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-checksmsverifycode) 明确业务核验结果以 `Model.VerifyResult` 为准。

### 4. 待验证假设

以下事项缺少实际实现、外部服务承诺或运行证据，不计入已确认的运行时故障。

| 待验证事项 | 当前证据边界与验证要求 |
|---|---|
| PNVS 成功核验后的再次核验语义 | 官方接口文档未明确保证同一码再次返回 PASS。需供应商确认或隔离环境联调，不能断言必然失效或必然可重试。 |
| 数据库实际死锁与重试成功率 | 已确认存在相反锁序，尚未验证真实事务是否形成等待环。须在三库实施测试中分别记录结果。 |
| 手机号枚举及响应时序 | 当前仅能确认缺少完整响应契约。没有实际实现和响应样本，无法确认存在可观测差异。 |
| 微信补验与设备确认是否充分执行 | 自有 handler 尚不存在，无法证明最终执行效果。应以状态转换表和服务端回归测试为准。 |
| 真实部署与预算 | 未访问生产服务，未核实 DNS、备案、微信审核额度、nginx 日志配置及实例密钥一致性。预算四数字来自仓库文件，未重新计算工作树成本。 |

本次验证使用了 `cat -n`、`sed -n`、`rg -n`、`awk` 等只读命令。实际读取总纲 **609 行**、PAT 测试 **269 行**，并核对了上述源码、测试断言及官方规范。未执行任何 Git 写操作、SSH、Go 编译或测试命令，未创建评审文件。