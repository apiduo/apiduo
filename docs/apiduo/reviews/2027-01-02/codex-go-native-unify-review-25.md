NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 审查版本 | 已核实 | `git show -s --format=%H HEAD` 返回 `c54780a4b80eea0f012c25eb6c670d4d8254d781`。只读审查，未重跑 `markercheck`，未执行三库集成测试。 |
| `BeginTx` 接口与钱包包装 | 通过 | GORM `interfaces.go:47–60` 定义 `TxBeginner` 返回 `*sql.Tx`，`ConnPoolBeginner` 返回 `gorm.ConnPool`。`rcConnPool` 实现后者即可。`finisher_api.go:662–680` 的两条分支都可赋值给 `Statement.ConnPool`。`trackedQuotaWrite` 在外层套 `quotaWriteReceipt`，其 `BeginTx` 命中内层 `rcConnPool` 的 `ConnPoolBeginner` 分支，返回对象保留 `gorm.TxCommitter` 即可通过断言。见 `model/apiduo_wallet_handoff.go:240–258,276–280`。 |
| `PrepareStmt`、嵌套事务与连接池访问 | 阻塞 | MySQL 和 SQLite **已启用** `PrepareStmt`。v25 的外包装会隐藏 `*PreparedStmtTX`，仅改 `Statement.ConnPool` 也留下 `Session(PrepareStmt:true)` 旁路，并使根句柄 `DB()` 失效。见下文。 |
| INSERT `Statement` 隔离 | 部分通过 | `NewDB:true` 保留事务连接与上下文，首个链式操作使用空 `Statement`。这保护了原 INSERT，也会丢掉文档示例预先设置的 `Model`。见 GORM `gorm.go:221–259,405–423`，文档 L171–177。 |
| RC 与会话名额 | 部分通过 | 同用户写方先持 `users` 行锁，再做普通 `COUNT`，可消除会话范围锁这一死锁来源。锁与计数仍须在同一已验证的写事务内执行。MySQL 启动自检及阶段 1 的旧 RR 用例需要修正。 |
| 普通 `Save`、结构体谓词与受管混批 | 通过核心修订 | `Save(&option)` 的主键进入隐式 `WHERE`，`Select("*")` 本身不会导致改键。`clause.Eq.Column` 需接受 `clause.Column`。官方支付预校验放在 HTTP 层，单键 `expected_value` 指针传到锁内，可区分省略与显式空串。见 GORM `callbacks/update.go:245–272`、`statement.go:402–410`，文档 L215–218、L227–233。 |
| 三组原生认证边界 | 正文通过，验收缺项 | 文档 L144–147 与 `router/api-router.go:122–124` 一致。§12 的表格行与写入合同需修正，§13 和阶段 1 需补齐同账户列表、撤销及安全事件的正向验收。 |

### 剩余问题

1. **P1 · L163–166 · 包装后主库 `DB()` 返回 `gorm.ErrInvalidDB`。** GORM `gorm.go:383–402` 优先读 `Statement.ConnPool`，只识别 `*sql.Tx`、`GetDBConnector` 和 `*sql.DB`。内嵌 `gorm.ConnPool` 不会继承 `GetDBConn`，`Unwrap()` 也不会被调用。`model/main.go:876–892,992–1009` 的关闭和健康探测都会受影响。`model/main.go:241–258` 表明未配置独立日志库时 `LOG_DB = DB`，因此共享句柄同样受影响。独立配置的日志库另行打开，自有连接池可保持现状。  
   **替换文字**：“`rcConnPool` 实现 `gorm.GetDBConnector`，从底层 `*sql.DB` 返回连接池，或委托底层 `GetDBConn()`。启动验收覆盖 `DB.DB()`、`PingDB()`、关闭流程与 `LOG_DB` 共库及独立配置两种场景。”

2. **P1 · L163–169 · 现有 prepared statement 路径与嵌套 SAVEPOINT 未保全。** `model/main.go:143–187` 中 MySQL、SQLite 调用 `openDatabase(..., true)`，`model/database_error.go:57–59` 将其写入 `PrepareStmt`。GORM `gorm.go:260–284` 的显式 `Session(PrepareStmt:true)` 会从 `db.Config.ConnPool` 重新构建连接池，可绕开只装在 `Statement` 上的 RC 包装。外套事务虽能通过 `TxCommitter` 断言并进入嵌套分支，`finisher_api.go:712–750` 却只对具体的 `*PreparedStmtTX` 做 SAVEPOINT 解包。内嵌 `ConnPool` 和 `TxCommitter` 还会丢掉 `gorm.Tx` 所需的 `StmtContext`。此外，L163 把 GORM 的 `Begin(opts...)` 写成包装器的适配入口，源码实际只分派两类 `BeginTx`。  
   **替换文字**：“池包装器只实现 `gorm.ConnPoolBeginner`。调用底层 `BeginTx` 前归一隔离选项，成功后原样返回底层 `*sql.Tx` 或 `*gorm.PreparedStmtTX`，并验证支持 `gorm.TxCommitter`。在主库初始化阶段统一配置 `Config.ConnPool` 与根 `Statement.ConnPool`，防止重新建立 prepared-statement Session 时绕过 RC。验收覆盖默认事务、`Session(PrepareStmt:true)`、嵌套 SAVEPOINT 成功和回滚，以及钱包提交回执。”

3. **P1 · L163–169、L200–201、L1085、L1132 · `SetRouter` 阶段无并发 SQL 的前提不成立。** `main.go:128,163–172` 已启动渠道、节点同步、配置、授权和用量后台任务，`SetRouter` 到 L285 才执行。`sync.Once` 只能防止重复安装，无法同步已有 goroutine 对根 `Statement.ConnPool` 或回调链的访问。  
   **替换文字**：“在主库初始化期间完成连接池配置、策略 bootstrap 和回调注册，并在启动任何访问主库的后台任务前完成。路由注册仅读取初始化结果。启动失败时终止进程。”

4. **P1 · L169、L186、L1085⑧、L1132② · MySQL 隔离自检读错层级，验收仍要求原生事务使用 RR。** `go-sql-driver/mysql@v1.7.0/connection.go:471–490` 发送 `SET TRANSACTION ISOLATION LEVEL ...`，设置的是下一笔事务。`@@session.tx_isolation` 和 `@@session.transaction_isolation` 表示会话默认值。会话默认 RR 时，当前事务即使正确运行于 RC，按文档仍会拒启动。L1085⑧ 还要求 `UPDATE flow` 建立旧 Read View，但 InnoDB 的 `UPDATE` 是当前读。  
   **替换文字**：“在会话默认 RR 和 RC 下分别执行两连接行为探针。连接 A 通过待验入口开启事务，对预置探针行做第一次普通读。连接 B 更新并提交。A 的第二次普通读必须看到新值。阶段 1 的原生 MFA 用例保持服务器默认 RR，通过包装后的原生入口开启事务，在等待 `users` 锁前显式执行普通读，并在工作台提交后验证限额拒绝和 flow 回滚。”

5. **P1 · L174–175 · 示例 `COUNT` 丢失 `UserSession` 模型，且守卫缺少事务存在性检查。** `q := ...Model(&UserSession{})` 后调用 `q.Session(NewDB:true).Where(...)` 会创建空 `Statement`。GORM `finisher_api.go:442–449` 的 `Count` 无法还原被丢弃的模型。另据 `callbacks/callbacks.go:22–41` 与 `callbacks/transaction.go:7–16`，默认事务可以跳过，`ErrInvalidTransaction` 也不一定中止 CREATE。若守卫继续执行，行锁可能只维持一个语句。  
   **替换文字**：“回调先验证当前连接为受支持的写事务，确认失败则 `tx.AddError` 并拒绝 INSERT。每条计数从 `tx.Session(&gorm.Session{NewDB:true, Context:tx.Statement.Context}).Model(&UserSession{}).Where(...).Count(&n)` 完整起链，检查 `.Error`。增加无外层事务且 `SkipDefaultTransaction:true` 时拒写的验收。”

6. **P2 · L4、L144–147、L1085、§12 密码策略决策行、L1132 · 摘要与验收仍有漂移。** L4 把 `values` 也写成 `map[string]*string`。§12 仍把 HTTP 受管混批交给 `MutatePasswordPolicyOptions`，且三组边界附在表格闭合符之后。阶段 1 只验 R1–R3 拒绝，§13 也未明确验 `GET /api/user/sessions`。  
   **替换文字**：“HTTP 层逐键完成官方支付预校验，再调用 `MutateManagedOptionsBatch(values map[string]string, expectedValues map[string]*string)`。原生边界按三组验收：R1–R3 拒绝使用 `st:` 凭据消费 flow、旋转 refresh 或执行登出撤销；合法原生浏览器会话可列出和撤销本人名下的 `st:` 会话，匿名与跨账户访问被拒；账户级安全事件可使旧工作台会话和 JWT 失效。”