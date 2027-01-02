NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. MySQL 等价键 | 设计可收口 | 文档 L194–198 的严格 ASCII 白名单先拒绝重音、组合字符和空格，再识别受管键的大小写变体。存量键扫描是必要的启动门禁。生产列排序规则与 88 个键的实测结果采用候选报告。 |
| 2. GORM 写守卫 | 未闭环 | `plaza_scene.go:127` 的谓词会原样成为 `clause.Expr.SQL`，MySQL 为 `` `key` = ? ``，PG 为 `"key" = ?`，此阶段没有表前缀或外括号（GORM `statement.go:285–295`，`model/main.go:50–55`）。`apiduo_contact.go:361` 则产生 `clause.Eq`，其 `Column` 实际是 `clause.Column`（GORM `statement.go:402–410`）。`Save` 回退的 `SkipHooks` 不跳过注册回调，但普通 `Save` 会被现有赋值规则误拒，见问题 3。 |
| 3. 会话限额与锁序 | 未闭环 | `lockForUpdate` 添加 `clause.Locking{Strength:"UPDATE"}`，SQLite 跳过。`Pluck` 走 Query 回调，构建顺序包含 `FOR`，因此独立查询可生成 MySQL、PG 合法的非聚合 `SELECT sid … FOR UPDATE`（`model/locking.go:20–24`，GORM `finisher_api.go:554–571`、`callbacks/callbacks.go:9`）。原生 MFA 从 `getUserVerificationState` 到 INSERT 持有同一事务的 `users` 锁。此前的普通 `COUNT` 不会释放该锁，也不阻止后续当前读，但可以提前拒绝请求（`model/login_verification.go:58–84`，`model/auth_flow.go:250–280`）。 |
| 3a. 第三方反向锁序 | 未发现 `user_sessions → users` | 刷新是单语句更新，单会话撤销、验 refresh secret 撤销、推进 auth version、批量撤销和清理均未在取得会话锁后申请 `users` 锁（`model/user_session.go:473–564`、`586–610`、`629–665`、`685–710`、`726–781`、`822–884`）。这不能排除不同用户之间的索引间隙锁死锁。 |
| 4. 混批校验 | 部分通过 | 同包访问私有校验函数可行，Epay 合并值及 `!hasEpaySignKeys` 分支与现有实现一致（`model/option.go:380–414`）。受管分支仍有官方支付校验和比较更新合同缺口，见问题 4。 |
| 5. 前置限流、Origin 与认证终态 | 主链通过，隔离合同待统一 | Gin 副本保留 `Request` 和 `engine`，清空 handlers，复制 Keys，适合预跑现有 `ClientIP` 限流和 Origin 检查（Gin `context.go:112–130`、`:171–177`、`:771–805`）。状态码捕获覆盖原生拒绝，包括 Redis 故障的 500 和请求取消的 499（`middleware/rate-limit.go:122–161`、`middleware/auth_origin.go:18–33`）。R1–R3 挂载与候选表一致（`router/api-router.go:95–104`），账户级撤销例外见问题 5。 |
| 6. Cookie 与 `ValidateLoginSession` | 静态通过 | 文档 L107 的两个名称与 `service/auth_session.go:16–20` 一致，路径与 `:378–384` 一致，仅追加父域过期指令。文档 L1103 保留原生 `ValidateLoginSession`，浏览器与 cookiejar 验收仍待执行。 |
| 7. 版本探针、路由与预算 | 静态通过 | 文档 L173 按 5.7.20 分支，L238 关闭 Gin 路由分派前的尾斜杠跳转（Gin `gin.go:192–193`、`:625–631`）。异名块在 `controller/plugin_read.go:101–118`，L109–110 紧邻。对 `.apiduo/sync-base` 的零上下文 diff 显示整段均为 `+`。删去中间两行并将 L118 改为 `coding-plan-scope:END` 后，外层同名配对合法。 |

### 剩余问题

1. **P1 · 文档 L158–163：查询会改写待执行的 INSERT statement。** 回调接收处理器正在执行的 `*gorm.DB`。直接链式调用 `lockForUpdate(tx).Where(…).First(…)` 或 `tx.Model(…).Pluck(…)` 会在 `clone == 0` 时复用该 statement，改写 `Dest`、`Model`、谓词和 SQL。随后 `gorm:create` 仍使用原 statement，SQL 构建还以 `SQL.Len() == 0` 为前提。依据 GORM `callbacks.go:75–131`、`gorm.go:405–430`、`chainable_api.go:18–21`、`callbacks/create.go:62–66`。  
   **替换文字**　“守卫先读取并保留原 INSERT 的目标数据。用户锁查询和两次计数查询各自从回调参数创建独立的 `tx.Session(&gorm.Session{NewDB:true})`，共享原 `Statement.ConnPool` 和事务上下文。守卫只通过 `tx.AddError` 向原 statement 返回错误。集成测试同时验证默认语句事务与显式事务中的最终 INSERT、回滚和名额限制。”

2. **P1 · 文档 L154、L161–173、L1103：按用户串行化不足以证明 InnoDB RR 下无死锁。** `model/user_session.go:42–59` 的计数索引以 `user_id` 开头，属于非唯一范围查询。两笔 RR 签发可先各自持有不同的 `users` 行锁，再在空会话表或同一空索引间隙取得兼容的 gap lock。随后两个 INSERT 均可能等待对方的间隙锁，形成死锁。现有单用户、单名额验收不会覆盖这个交错。L154 和 L170 又把同一计数写成普通读。原生早期 Read View 来自 `model/auth_flow.go:260` 的普通查询，前面的 UPDATE 是独立的写操作。  
   **替换文字**　“MySQL 三条签发路径均在启动事务时明确使用 RC。取得 `users` 行锁后，以同事务的新语句快照完成活跃与窗口计数并插入，取消 `user_sessions` 范围加锁读和原生 MFA 的 RR 早期计数否决。可重试死锁有界重跑完整事务。验收同时覆盖同用户只剩一个名额、不同用户向空会话表并发签发，以及撤销和清理交错。同步更新锁序、原生改动范围和合并预算。”

3. **P1 · 文档 L202–205：选项守卫会误拒正常 `Save`，结构体点查也缺少明确的类型规则。** `Save` 会自行追加 `Selects=["*"]`，但 `Save(&Option{…})` 的可寻址同模型主键进入隐式 WHERE，不进入 SET（GORM `finisher_api.go:73–108`、`callbacks/update.go:180–186`、`:250–272`）。按 L202 将 `*` 判为改键，会拦截 `model/passkey_option.go:231` 和 `model/option.go:356、444`。L356 还忽略 `Save.Error`，可能造成缓存已更新而数据库值未保存。  
   **替换文字**　“按 GORM 实际赋值语义区分同模型可寻址 `Save` 与独立 `Updates(struct)`。前者的非零主键用于隐式 WHERE，自动 `Select("*")` 不构成改键。对显式 WHERE 解析 `clause.Where.Exprs`，接受合法的字符串列名和非 Raw 的 `clause.Column{Name:"key"}`，并保留简单参数化 `clause.Expr` 的点写支持。三库验证 contact、plaza、Passkey Save、普通 FirstOrCreate+Save 与零受影响行回退 upsert 的实际持久值。”

4. **P2 · 文档 L214–224、L1103：受管混批的详细流程漏掉官方支付预校验，单键调用也未传递 `expected_value`。** 原生批量在写前逐键调用 `service.ValidateOfficialPaymentOption`（`controller/apiduo_option_batch.go:84–99`），单键亦调用该校验（`controller/option.go:227`）。L1103 承诺保留，详细流程却未指定执行点。L223 承诺锁内比较，但指定的 `MutateManagedOptionsBatch(map[string]string)` 调用只带新值。  
   **替换文字**　“混批 HTTP 适配器先按原生规则逐键执行 `service.ValidateOfficialPaymentOption`，全部通过后交给 model 层做 Epay 合并校验与整批写入。单键适配器将 `expected_value` 以独立 `*string` 参数传入受管事务，缺省不比较，显式空串参与比较，不匹配返回 409 和当前值。任一校验失败时整批零写入。”

5. **P2 · 文档 L115–116、L141–146：原生登出隔离与账户级撤销的边界未统一。** 文档承诺原生侧拒绝一切 `st:` 会话，但 `DELETE /api/user/self/sessions/:sid` 和 `POST /api/user/self/sessions/revoke-others` 仍会按同一用户撤销工作台会话。两条路由均不在 R1–R3。候选还将单会话管理端点误列成 POST（`router/api-router.go:122–124`，`controller/auth_session.go:110–145`，`model/user_session.go:734–745`）。  
   **替换文字**　“R1–R3 禁止原生认证入口消费工作台 flow、刷新工作台会话或以工作台凭据执行原生登出。经同一账户原生浏览器会话鉴权的会话管理，以及账户安全事件触发的全量撤销，明确允许覆盖工作台会话。验收分别断言登出隔离与账户级撤销权限。”

本轮只读确认 `git show -s --format=%h HEAD` 返回 `5d1050bfc`，并核对了 `git diff fdf2f8998..HEAD`。候选报告的 `markercheck rc=0` 和 `505 / 2476 / 28789 / 9003` 未独立重跑。本轮未执行三库、并发或浏览器验收。