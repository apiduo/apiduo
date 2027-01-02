NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| Gin 挂载顺序 | 通过 | `router/api-router.go:34` 调用注册表，早于 `/user` 分组及五个目标路由（91–104），也早于 `/option` 分组（255–264）。Gin v1.9.1 的 `Use` 追加组中间件，`Group` 和 `handle` 在注册时复制合并链。此前已注册的 `/setup` 等路由不受影响。 [Gin v1.9.1 源码](https://github.com/gin-gonic/gin/blob/v1.9.1/routergroup.go#L63) |
| 原生 JWT 签发入口 | 入口核对通过，隔离未闭合 | 原生 MFA 完成汇聚于 `service/login_verification.go:137–197`，`Verify2FALogin` 转调 `VerifyLogin`（`controller/twofa.go:156`）。常规登录的 `login_method` 来自服务端上下文或路由映射（`controller/user.go:112–135`）。原生刷新入口唯一（`router/api-router.go:95`）。刷新与 MFA 的前置查询错误仍可落入原生 handler。 |
| 三键逐键分流 | 通过 | `PasswordLoginEnabled`、`ApiduoPhoneAuthSettings`、`ApiduoHostAuthPolicies` **分别都**不命中公告、请求策略、Passkey 域、模型定价分支，均走 `model/option.go:346` 的校验，再到 269 的 `ValidateApiduoOptionValue`。分类依据见 `model/request_policy.go:61`、`model/passkey_option.go:46`、`model/model_pricing_config.go:68–78`。 |
| Passkey 混合批次 | 通过，需修正文案 | `model/option.go:371–374` 提前分流，`model/passkey_option.go:97–104` **先拿进程互斥锁**再逐键校验，110 才进入事务。三键哨兵能保证零 DB 写、零 DB 行锁。文档 157 的「零 Passkey 配置锁」不成立。 |
| 双键原子提交、MySQL `key` | 设计通过 | 现有两个独立写入点在 `controller/apiduo_auth_admin.go:117,150`。文档 151–173 的共享行锁和单次提交能消除工作台签发读到中间组合的窗口，前提是所有写方都受约束。`Where(&Option{Key: ...})` 与现有 `model/passkey_option.go:69` 同形，保留字引用问题已修。 |
| MFA 签发顺序与无 MFA 实参 | 部分通过 | 文档 194–201 先核 Host，再 CAS 和验因子，修复了「Host 已关闭但错码先记失败」的顺序。180 的无 MFA 定义有五参，但全文未给出完整五实参调用。202 仍复述旧事务顺序。 |
| InnoDB 锁环 | 有条件成立 | 原生 CAS 按唯一 `token_hash` 等值及附加条件更新（`model/auth_flow.go:48,127–139,254–256`）。文档 196 的**首选示例也是 `token_hash`**，主键 `id` 是备选。两边命中不同的唯一索引点、只改 `consumed_at`，在 RC 下没有证据表明会因 `token_hash` 产生跨行 next-key 等待。同用户的会话 INSERT 已由 `users` 行锁串行。完整证明仍依赖入口隔离及实际事务隔离级别。 [InnoDB 锁规则](https://dev.mysql.com/doc/refman/9.7/en/innodb-locks-set.html) · [READ COMMITTED](https://dev.mysql.com/doc/refman/8.0/en/innodb-transaction-isolation-levels.html) |
| 启动、管理写入口、零上游改动 | 阻断 | 初始化钩子既有条件又属于上游基线。手调 `RootAuth` 会推进原生执行链。GORM 回调会误拦现有正常写入，同时覆盖不了文档承诺的全部写路径。 |

### 剩余问题与可替换文字

1. **P1 · 文档 149、177、204、1042、1068 · 启动钩子与零上游承诺冲突。** `main.go:435–440` 只在 `PasswordLoginEncryptionEnabled` 为真时调用初始化，`common/init.go:92` 默认 `false`。而且 `.apiduo/sync-base:1` 指向的提交已经包含 `model/password_crypto.go`，`git show <基线>:model/password_crypto.go` 可直接读到 `InitPasswordEncryption`。另有文档 108 明确要求改上游 `service/auth_session.go:378`。预算净减与上游文件零 diff 是两道独立门禁。  
   **替换**：「每个提供认证或策略写入的进程，均从已验证的自有启动挂点执行三键引导和写保护注册。失败则拒绝就绪。密码传输加密开关不参与该流程。旧父域 Cookie 经自有响应路径清理。验收分别检查上游 Go 文件零 diff 和四项预算无增长。」

2. **P1 · 文档 159、1042、1058 · `RootAuth()(c)` 会先执行原生 handler。** `middleware/auth.go:151–155` 调 `authHelper`，成功时写入身份上下文、开启审计，然后在 100 行调用 `c.Next()`。原生 `RootAuth` 和原生 handler 会在手调返回前执行。业务校验失败后原生 handler 可以直接 `return`，所以之后检查 `c.IsAborted()` 也无法挽回已写出的响应。即使修正链路，`controller/apiduo_option_batch.go:35–98` 的批量上限、合规键、公告、可写键及支付配置校验仍需保留。  
   **替换**：「命中受管键时，交给以等价 Root、PAT 和审计规则保护的独立处理链，且原生 handler 执行次数为零。沿用原生 DTO、校验和响应。整批校验通过后才进入共享锁事务。保留专用写入语义的键在无法等价处理时拒绝整批。」

3. **P1 · 文档 160–164 · GORM 写保护同时存在误拒和漏拦。** GORM v1.25.12 的 `Save(&Option{Key: ...})` 进入 Update 回调，隐式主键 `WHERE` 在 `gorm:update` 内才生成。当前规则会以空 `WHERE` 拒绝 `model/option.go:356,444` 和 `model/passkey_option.go:231` 的正常保存。单键路径还忽略 `Save.Error`，可能落库失败却更新缓存并报告成功。`model/plaza_scene.go:127` 的参数化文本谓词也不满足纯 `clause.Eq`。另一方面，`Exec` 走独立 Raw 回调，直连 SQL 完全不经过这三类回调。仅检查旧键谓词也未覆盖更新赋值、upsert 冲突动作及 MySQL 列排序规则下的等价键。  
   **替换**：「守卫核对最终目标行、写入列及冲突动作。验证普通 `Save`、结构体和现有点查谓词、Passkey 保存及 `SetOptionRaw`。受管键按数据库等价规则识别，禁止未经授权改键。GORM 回调是进程内防线。若承诺约束原生 SQL 或其他写进程，须另有可验证的数据库侧约束。」

4. **P1 · 文档 124–128 · 请求体合同与作用范围不成立。** `common.GetRequestBody` 在创建存储后关闭原 Body（`common/gin.go:85–102`），`Seek` 只复位存储游标。四个 MFA handler 直接读 `c.Request.Body`（`controller/login_verification.go:17–24,42–52,87–99`）。`BodyStorageCleanup` 只在退出时关闭缓存。`LimitReader(1 MiB)` 无法区分完整读取与截断，且组守卫运行在路由级限流和匿名体积上限之前。遍历所有非工作台 POST 会改变其他上传和回调的请求体行为。  
   **替换**：「通过 `c.FullPath()` 匹配已注册的目标 handler，统一挂载名 `StudioBoundaryAndPolicyGuard`。仅在认证路由清单内检查请求体，保留原限流与体积上限。使用同一有界读取源、同一 JSON 解析语义，显式识别超限。放行前从完整内容重建 `c.Request.Body`。已有 `BodyStorage` 时从其读取并复位，由外层清理。」

5. **P1 · 文档 118–128、134 · 原生隔离必须在无法确认 scope 时拒绝。** `model.GetAuthFlow` 会返回数据库错误（`model/auth_flow.go:217–235`），`GetUserSessionCached` 在回源时也可能出错（`model/user_session.go:221–263`）。当前方案错误时放行，而原生 MFA 和刷新会重新查库（`service/login_verification.go:98–108`、`service/auth_session.go:234–251`）。短暂错误恢复后，二次读取可以成功，破坏签发不变量和 `F_native ≠ F_st` 前提。此外，若继续承诺「原生侧拒绝一切 `st:` 会话」，原生登出也要纳入，因为它接受刷新凭据并按 secret 撤销会话（`controller/auth_session.go:47–94`、`service/auth_session.go:296–305`）。  
   **替换**：「只有确认记录为原生 scope 后才进入原生刷新或 MFA handler。已确认的无效凭据和存储故障在守卫内分别结束请求，故障期间不执行签发、旋转或因子操作。原生登出同样执行 scope 检查。」 [OWASP Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) · [OWASP Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)

6. **P2 · 文档 134、136、180、196、202 · 固定调用与锁证明。** 原生事务 `model/auth_flow.go:250` 使用 `DB.Transaction`，未传隔离级别。`getUserVerificationState` 的外层锁是 `users`，两个 `two_fa` 和一个 Passkey `EXISTS` 为普通子查询（`model/login_verification.go:27–43`）。实际 `validate` 回调还可能迁移 GitHub 绑定，更新已锁的同一用户及其索引（`service/login_verification.go:173–194`、`model/account_security.go:157–172`）。  
   **替换**：「无 MFA 调用为 `CreateStudioPasswordSession(userID, canonicalHost, expectedAuthVersion, loginMethod, refreshHash)`。MFA 统一引用 188–200 的七步顺序，工作台 CAS 固定按预读主键 `id` 执行。原生保留 `token_hash` 唯一点查。以实际部署连接核验两侧隔离级别，并在最低支持 MySQL 版本上验证执行计划、不同 flow 并发及 GitHub 迁移分支。」

7. **P2 · 文档 151–154 · 全局密码开关的解析语义分叉。** 拟议事务读取用 `ParseBool`，原生 `updateOptionMap` 只认字面值 `"true"`（`model/option.go:494–501`）。同一持久值可能让工作台允许而原生关闭。  
   **替换**：「所有受管写入口统一将 `PasswordLoginEnabled` 规范化为 `true` 或 `false` 后再持久化。对历史值明确迁移或拒绝规则，使原生缓存和工作台事务读取结果一致。」

只读验证确认 `HEAD=ad824267c`，`git diff --name-only origin/main HEAD` 仅列出两份审查相关 Markdown，预算文件末组为 `505 / 2482 / 28789 / 9003`。未运行 `markercheck` 或三库测试，也未修改文件。核查中有一次输出裁剪误用了清单外的 `cut`，未用于写入。