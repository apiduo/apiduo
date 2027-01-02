NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| Gin 预检响应 | 通过 | L120 首次写头后保留状态，写正文不会覆盖 403。429 及 `Retry-After` 走主响应透传。 |
| R3 登出撤销目标 | 目标固定通过，响应合同有 P2 | L139–142 在守卫拒绝 Bearer 后删除 `Authorization`，接受后只保留同 SID 的 refresh Cookie。L139 的提前返回缺少 L1123 承诺的 `Cache-Control: no-store`。 |
| SQLite 失败连接隔离 | 设计通过，探针有 P2 | L169、L171、L210、L234 在独占 `*sql.Conn` 上开启事务，失败时先淘汰再结束连接生命周期。`grep -nE` 对旧函数 `cleanupSQLitePoolAfterUncertainCommit` 和 `Stats().Idle` 均无命中。L203 的探针无法区分 `IMMEDIATE` 与 `DEFERRED`。 |
| 会话事务三态与上下文 | **P1** | L168 规定闭包未进入属于开启失败，L172 却会将其归为提交未知。L172 的 MySQL/PG 调用没有将 `baseCtx` 绑定到事务。 |
| 独立签发会话副本 | 通过 | L182–183 在循环内创建副本，闭包捕获并传入同一地址，提交成功后外层使用该副本回填和发布。 |
| 受管选项 CAS | 通过 | L234–245 先锁读，再调用一次 `mutate`，以 `patch ∪ normalKeys` 校验期望键。越界 nil 条目返回 400，普通键缺行且带非 nil 期望返回 409，全部通过后才写入。 |

本轮为只读增量终审。`git log` 确认 v35 提交为 `b47b1f94d`，`wc -l` 输出 `1182`。通过项为设计核查结果，三库运行验收未执行。

### 剩余问题与完整替换文字

1. **P1 · L168、L171–172 · 开启失败丢失重试资格，MySQL/PG 事务丢失调用方上下文。** 例如 SQLite 在 `BEGIN IMMEDIATE` 返回 `SQLITE_BUSY` 时，`entered` 仍为 `false`，`closureErr` 仍为 `nil`。按 L172 会被包装成提交未知，L182 因此直接退出。MySQL/PG 使用裸 `DB.Transaction` 时，事务开始和等待行锁也无法按 `baseCtx` 的期限取消。v34→v35 的 diff 还显示原生 MFA 的函数入口和参数检查被截断，残片留在 L171。以下三段分别完整替换 L168、L171、L172，最后一段中的第二行恢复 L173 前的 MFA 入口。

   > - **事务结果与重试合同**：按顺序判定。① `txErr == nil` 表示确认提交，允许回填与发布。② `txErr != nil && (!entered || closureErr != nil)` 时原样返回 `txErr`；仅独立签发与两个工作台入口可在基础上下文仍有效、上次清理结束且错误码在既定集合内时最多尝试三次，原生 MFA 与 `errAbortProbe` 永不重试。③ `txErr != nil && entered && closureErr == nil` 时返回 `fmt.Errorf("%w: %w", errSessionCommitUncertain, txErr)`；所有入口均禁止重试、回填与发布。

   > - **SQLite 独占事务实现**：`runSQLiteConnTx(rootDB *gorm.DB, baseCtx context.Context, txBody func(*gorm.DB) error) (txErr error)` 从 `rootDB.DB()` 取得连接池，通过 `sqlDB.Conn(baseCtx)` 借出 `c`，操作失败时原样返回。注册清理 defer，先取 `rec := recover()`；若 `rec != nil || txErr != nil`，先调用 `c.Raw(func(any) error { return driver.ErrBadConn })` 淘汰该物理连接，再调用 `c.Close()`；若 `rec != nil` 则原样 `panic(rec)`。提交成功时直接调用 `c.Close()`。用 `rootDB.Session(&gorm.Session{NewDB: true, Context: baseCtx, Initialized: true})` 构造独立句柄 `iso`，仅在副本设置 `iso.PrepareStmt = false` 和 `iso.Statement.ConnPool = c`，将 `iso.Transaction(txBody, &sql.TxOptions{Isolation: sql.LevelReadCommitted})` 的结果赋给 `txErr` 并返回。

   > - **统一事务入口实现**：`openSessionRCTxOn` 按 L166 校验根句柄，将 nil `ctx` 规范为 `context.Background()` 得 `baseCtx`，不读取测试 provider。公共闭包进入时置 `entered = true`，构造 `cred := &sessionTxCredential{pool: tx.Statement.ConnPool, magic: sessionTxMagic}`，由 `tx.Statement.Context` 派生携带该凭据的 `sessionCtx`。调用已设置的 `sessionTxTestHook("on_tx_start", tx, sessionCtx)`，钩子失败时将错误赋给 `closureErr` 并立即返回；否则将 `fn(tx, sessionCtx)` 的结果赋给 `closureErr`，若其为 nil 则赋 `baseCtx.Err()`，最终返回 `closureErr`。MySQL/PG 调 `rootDB.WithContext(baseCtx).Transaction(body, &sql.TxOptions{Isolation: sql.LevelReadCommitted})`，SQLite 调 `runSQLiteConnTx(rootDB, baseCtx, body)`，结果统一严格按 L168 的顺序处理。受控插入句柄使用 `NewDB: true` 与 `SkipDefaultTransaction: true`。
   > - **原生 MFA 分流** `createSessionFromLoginFlowRC(token string, session *UserSession, validate func(*gorm.DB, *AuthFlow, *UserVerificationState) error) error`：事务前执行 `if token == "" { return ErrAuthFlowInvalid }` 和 `if session == nil || validate == nil || session.UserID <= 0 || session.SID == "" { return ErrUserSessionInvalid }`，随后按下文执行单次事务。

2. **P2 · L139 · 提前返回的 mismatch 缺少原生登出响应的 `no-store`。** `controller/auth_session.go:48,178–179` 在进入任何分支之前设置该响应头。L139 指定的辅助函数绕过了它。完整替换 L139 如下。

   > - **R3 撤销目标固定**：前置 CT 与 Origin 检查通过后，读取 `X-Auth-Session`、原生 refresh Cookie 及其解析出的 SID。若非空预期 SID 与有效 Cookie SID 不同，或与守卫接受的 Bearer SID 不同，直接设置 `Cache-Control: no-store`，用 `service.AuthSessionErrorCode(service.ErrLoginSessionMismatch)` 取得状态码与错误码，再以 `c.AbortWithStatusJSON` 返回 `{"success":false,"code":code,"message":http.StatusText(status)}`。若按原生 `dashboardBearer` 规则解析并接受 Bearer 且 `identity.SessionID` 非空，按 L140–142 核查该 SID，通过后只保留同 SID 的原生 refresh Cookie，否则剥离该名称下的全部 Cookie，保留其余 Cookie，再放行。若守卫未接受 Bearer，先删除 `Authorization`；Cookie 缺失、为空或无法解析 SID 时直接交原生处理，存在有效 Cookie SID 时先按 L140–142 核查该 SID，通过后才放行。

3. **P2 · L203 · SQLite 探针在首次写入后才检查写锁，无法验出 DSN 注入失效。** `BEGIN DEFERRED` 的事务也会在首次写入后持有写锁，现有断言仍会通过。完整替换 L203 如下。

   > - **SQLite 事务锁与独占连接探针**：用带 WAL、`busy_timeout(0)` 且初始不含 `_txlock` 的 DSN，经启动注入后建池。A 通过 `runStudioAuthTx` 进入真实事务，闭包入口立即发信号并暂停，此前 A 不执行任何查询或写入；B 从同池独立借出另一条连接，调用 `BeginTx` 并断言返回 `SQLITE_BUSY`。释放 A 使其提交后，B 在同一连接重试 `BeginTx` 并成功写入和提交。另断言 `runSQLiteConnTx` 不改动全局 `DB.Statement.ConnPool` 与 `DB.PrepareStmt`，成功提交的数据对其他连接可见。
