NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 三条签发入口与事务凭据 | **未闭环** | L168、L179 规定事务绑定指针，L182 仍要求工作台写入 `true`，守卫会拒绝工作台签发。L268、L275、L1130 也须统一引用唯一入口。§12 已无 `INNODB_TRX` 查询条款。 |
| SQLite 手工事务与 GORM `Create` | **回调兼容，清理有缺口** | `model/user_session.go:143–163` 调用 `tx.Create`。GORM `finisher_api.go:662–685` 产生 `ErrInvalidTransaction`，但 `callbacks/transaction.go:7–30` 将它清除，不设置 `gorm:started_transaction`，也不会逐语句提交或替换连接。L168 缺少 panic 和 COMMIT 失败后的回滚。 |
| MySQL/PG 原生事务与 GORM `Create` | **源码核对通过** | GORM `finisher_api.go:620–654` 顶层用 `Begin(opts...)` 后直接调用 `fc(tx)`，不改 `SkipDefaultTransaction`。`*sql.Tx` 和 `*gorm.PreparedStmtTX` 不实现 `BeginTx`，因此默认写回调走同一条 `ErrInvalidTransaction` 清除分支。`prepare_stmt.go:205–218`、`interfaces.go:48–68`。 |
| 预读、scope 与锁序 | **主体通过，静态门禁待补** | L169 的未命中立即退出和回读复核成立。L194 已收窄证明范围，L166、L1130、L1099 仍需与之对齐。`controller/apiduo_auth_wechat.go:843` 还有经包装器写入的 `WechatPending` 路径。 |
| 重试与副本 | **未闭环** | L167 仍要求原生 MFA 最多重试三次，L194 明令禁止。L169、L288 仍传原始会话对象。`model/user_session.go:148–163` 会在 INSERT 前直接修改它。 |
| 双连接探针与验收 | **未闭环** | L188 将 `0 → 0 → 1` 编排用于 SQLite，B 无法在 A 持有 `BEGIN IMMEDIATE` 时先完成写入。L1099 仅列 InnoDB 探针，L1146 仍把提交归给 GORM 单语句回调。 |
| 启动名、反例与预算 | **部分通过** | 旧启动名仅在 L4 的历史回顾中出现。L190、L1146 已采用真实跨事务凭据反例，L1156 已移除旧预算标题。L265 仍写死四项上限，L1130 未明确以合并并格式化后的实测值为准。 |

### 剩余问题与替换文字

1. **P0 · L168、L179、L182、L268、L275、L1130：工作台签发合同互斥。** 按 L182 实现时，`true` 无法通过 L179 的 `*sessionTxCredential` 断言，两条工作台签发流程都会被拒。L179 也漏了 `cred != nil`。建议统一替换为：

   > 原生 MFA、原生免 MFA 和工作台 `runStudioAuthTx` 统一调用 `openSessionRCTxOn(DB, ctx, fn)`。入口只接受包级根 `DB`，并拒绝 `Statement.ConnPool` 实现 `gorm.TxCommitter` 的句柄。事务开启后，由入口唯一生成 `*sessionTxCredential` 并绑定当前 `Statement.ConnPool`。工作台锁定用户后从该事务 context 派生已锁用户集合。守卫要求 `ok && cred != nil && cred.magic == sessionTxMagic && cred.pool == cp`，PG 再在同一事务内验证隔离级别。

2. **P1 · L168、L1146：明确 SQLite 事务归属和失败清理。** `database/sql/sql.go:2118–2153` 中 `(*sql.Conn).Close()` 归还连接，本身没有事务回滚。按 L168 的分支，`fn` panic 或 `COMMIT` 返回错误后可能把仍带事务的连接送回池。建议替换为：

   > `BEGIN IMMEDIATE` 成功后立即注册延迟清理。遇回调错误、panic 或 COMMIT 失败，使用独立且有界的 context 执行 ROLLBACK。无法确认事务已结束时，通过 `conn.Raw` 返回 `driver.ErrBadConn` 淘汰连接，再关闭句柄。只有 COMMIT 成功才回填并发布会话。§13 验收覆盖 panic、取消及 COMMIT 失败后的连接复用，验证下一借用者没有继承事务或写锁。

   SQLite **可以沿用默认写回调**。若希望显式关闭这次多余的 `Begin` 尝试，准确写法如下。`SkipDefaultTransaction` 只改副本的 `Config`，非空 `Context` 才在此处触发 `Statement` 克隆。只传 `NewDB` 和 `SkipDefaultTransaction` 后直接赋值会改到共享的 `Statement`。见 GORM `gorm.go:221–257,405–418`。

   ```go
   txGorm := rootDB.Session(&gorm.Session{
       NewDB:                  true,
       Context:                ctx,
       SkipDefaultTransaction: true,
   })
   txGorm.Statement.ConnPool = txWrapper
   ```

   MySQL/PG 保留原生 `Transaction` 闭包继承的配置。§13 的提交时点统一写为「由顶层签发入口提交，提交前守卫只检查并写入该事务」。

3. **P1 · L4、L187–190、L1099、L1146：按数据库拆分探针。** `BEGIN IMMEDIATE` 取得 SQLite 写者资格后，B 的 `BEGIN` 或 `UPDATE` 必须等待或返回 `SQLITE_BUSY`。L190 若在 SQLite 也要求 C 先写 flow、B 再提交、C 才退出，同样无法推进。仓库实际使用的驱动是 `glebarez/go-sqlite`，其 `sqlite.go:698–707` 用 `context.Background()` 执行驱动式 `BEGIN`，给 `BeginTx` 传 `pctx` 也不能单独保证有界退出。见 `glebarez/sqlite/sqlite.go:10,37–49`。

   > MySQL/PG 在三条真实签发入口内分别运行 `0 → 0 → 1` 探针，保留 A/B 共用超时和先退出再 DROP 的清理顺序。SQLite 在含查询串且无 `_txlock` 的路径下，让 A 在首次业务 SQL 前停住，令独立连接 B 设置零忙等待并执行字面 `BEGIN IMMEDIATE`，断言返回 `SQLITE_BUSY`。A 结束后，B 重试必须成功并可提交。SQLite 的限额与 flow 回滚用写者串行顺序验证。

4. **P1 · L167、L169–170、L194–196、L275、L288–289：统一重试和副本契约。** L288 直接传 `sessionTemplate`，工作台 MFA 还接收一个函数参数 `factorCheck`。只有文档描述的当前调用者恰好只捕获请求码，签名本身没有约束其他调用方。建议替换为：

   > 原生 MFA 仅调用一次 `openSessionRCTxOn`，包括 `SQLITE_BUSY` 在内的失败原样返回。独立签发与工作台仅对列明的可重试错误，且上一尝试已结束时，最多尝试三次。每次从原始模板创建局部 `sessCopy`，INSERT 仅接收 `&sessCopy`，顶层提交后才回填和发布。工作台重试路径的因子校验由事务内自有代码直接调用，所有可变效果限于本次事务。`ErrStudioTwoFactorInvalid` 在原事务回滚后由工作台外层处理，独立记录一次失败。

5. **P2 · L166、L194、L265、L1099、L1130：收窄证明并对齐预算。** L194 的 AST 条款只查是否直接传 `AuthFlowPurposeLoginVerification`，无法约束动态 `match` 或包装器。当前额外包装调用写的是 `WechatPending`，因此源码现状支持不可变前提，但描述的测试锁不住它。建议替换为：

   > 不可变性门禁覆盖直接 payload 更新及其包装器，要求所有调用点的 purpose 可解析且属于非登录用途白名单。回归仅验证两条签发路径不存在争用同一业务 flow 行造成的反向等待。预算在合入最新基线并 `gofmt` 后按 `go run ./tools/markercheck -cost` 的实际输出附理由更新，`507 / 2486 / 28815 / 9003` 为本轮参考值。

本轮用 `git show` 核对了 HEAD `cdc0a1a51`，用 `git diff 6e910df65..HEAD -- <设计文档>` 和本机源码做了只读复核。未运行三库集成测试。