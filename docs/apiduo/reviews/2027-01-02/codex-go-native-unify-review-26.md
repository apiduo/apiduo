NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 物理连接注入、`DB()`、预编译、SAVEPOINT | 机制通过，方案阻断 | 驱动 `connector.go:133`、`connection.go:49–80` 在物理连接建立时应用参数。取消连接池包装后，GORM `gorm.go:383`、`finisher_api.go:712–751` 保留原生路径。§3.1 L164–166 的全库 RC 会破坏现有邮箱归属锁，且最低支持版本无法识别指定变量。 |
| `StartLogWriter` 首行挂点 | 进程内通过 | `main.go:420–472` 中的启动调用是同步的。`service/node_sync.go:98` 同步读取，`service/authz/enforcer.go:33–60` 与 `adapter.go:22` 同步装载，`model/system_sync_task.go:47–51` 同步写同步任务，`model/option.go:36,204–229` 同步加载选项。日志写协程在 `model/log_writer.go:271` 启动，选项同步和权限同步在 `main.go:165,169` 启动，均晚于 `InitResources` 返回。未发现此前有后台任务并发写 `options` 或触发相关回调，无需更早挂点。 |
| 两连接探针与 MFA 交错 | 部分通过 | L181 在首次普通读与抢用户锁之间安排工作台提交，符合 `model/login_verification.go:52–81` 的调用顺序。L169–170 的生产探针存在跨节点冲突，且只凭第二次读到 `1` 无法唯一判定 RC。 |
| 会话限额守卫 | 部分通过 | GORM `callbacks/callbacks.go:40–42` 先注册默认事务，再注册 `before_create`。`gorm.go:221–251,405–423` 支持同事务上的 `NewDB` 独立起链。L172–173 的非空和输入形态检查仍需修正。 |
| 三组边界与文档一致性 | 部分通过 | L1084、L1115、L1131 都有三组正反向验收。全文表格分隔符计数一致，§12 表头与会话行各 3 个竖线，42 个标题无重名。L117、L167、L1115 的路由挂点与 bootstrap 职责一致。L235 仍是单参调用，L1131 仍有两处 `rcConnPool`。 |

### 剩余问题与替换文字

1. **P1 · L164–166、L187 · 全库 RC 破坏邮箱唯一归属。** `model/user.go:88` 的 `Email` 只有普通索引。`model/user.go:359–393,648–655` 依赖 RR 下对不存在邮箱的间隙锁保护“检查后写入”，`model/email_binding.go:101–142` 也依赖同一锁。全库切到 RC 后，两个账户可同时通过同一未占用邮箱的检查，并各自提交。替换为：“主库默认隔离保持既有行为。原生 MFA、原生免 MFA 与工作台会话签发都在其最外层事务显式使用 RC，同一事务完成用户锁、限额检查和插入，MFA flow 消费随事务提交或回滚。守卫拒绝未满足隔离合同的插入。验收同时覆盖不同账户并发绑定同一未占用邮箱只成功一次，并重新核算所需上游改动预算。” [MySQL InnoDB 隔离级别](https://dev.mysql.com/doc/refman/8.4/en/innodb-transaction-isolation-levels.html) · [OWASP 邮箱变更指南](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#changing-a-users-registered-email-address)

2. **P1 · L164、L317、L1086 · DSN 方案无法覆盖 MySQL 5.7.8，也会错过应用读取 `.env` 的路径。** `transaction_isolation` 从 5.7.20 才提供，驱动在 `connector.go:133` 应用参数失败时拒绝建立该连接。`main.go:395` 在包 `init()` 之后执行 `godotenv.Load`，随后 `model/main.go:143–145,190–191` 才读取 DSN。此外，驱动 `dsn.go:301–355` 在数据库名后找 `?`，直接 `strings.Cut(dsn, "?")` 会误切含 `?` 的合法密码。替换 L164 为：“会话签发入口通过 `sql.TxOptions{Isolation: sql.LevelReadCommitted}` 设置 MySQL 事务隔离。驱动 `connection.go:471–489` 发送 `SET TRANSACTION ISOLATION LEVEL READ COMMITTED`。由现有 `InitResources` 加载 `.env`，沿用 `chooseDB` 的 DSN 解析路径，并在 5.7.8 和 8.2 验证。” [MySQL 5.7.20 发布说明](https://dev.mysql.com/doc/relnotes/mysql/5.7/en/news-5-7-20.html)

3. **P1 · L169–170 · 固定探针表会在共享主库上互相干扰。** `main.go:472` 主节点和非主节点均执行。两个进程可同时重置同一行或争用 `DROP TABLE` 的元数据锁。仅在 B 提交后由 A 再读一次，也无法区分 RU 与 RC。两条连接还与 `model/main.go:216` 允许的单连接池配置冲突。整段替换为：“两连接探针放入数据库集成验收，使用本次运行独占的 InnoDB 表和至少两条连接。A 通过实际签发入口开启事务并读到 `0`，B 更新为 `1` 后暂缓提交，A 再读必须为 `0`，B 提交后 A 再读必须为 `1`。所有操作设超时，失败时先回滚和归还连接，再清理本次探针表。生产启动校验签发入口的隔离配置。”

4. **P2 · L172–173 · 守卫的类型检查和取值形态不完整。** `ConnPool != nil` 无法排除接口里装有类型化 nil，GORM 自身在 `finisher_api.go:692` 另做反射判空。`callbacks.go:112–123` 会解引用 `ReflectValue`，它可以是结构体、切片或 map。替换为：“守卫显式排在 `gorm:begin_transaction` 之后、`gorm:before_create` 之前。校验底层事务对象非空，仅接受单条 `UserSession` 结构体并要求 `UserID > 0`。批量、map 和未识别形态统一 `AddError` 拒绝，锁用户使用 `Where("id = ?", userID)`。限额计数继续使用独立完整 `Model` 链。”

5. **P2 · L235、L1131 · 摘要仍会误导实施。** L235 改为 `MutateManagedOptionsBatch(map[string]string{normKey: valStr}, expectedValues)`，未提供 CAS 时传 `nil`，显式空串保留非空指针。L1131 两处 `rcConnPool` 及 `tx_isolation = READ-COMMITTED` 旧断言替换为：“签发事务显式使用 RC。守卫验证事务并用独立完整 `Model` 链计数。MySQL 服务器默认保持 RR，以两连接探针验证签发入口的事务行为。” 同步更新 L4、L1084 和 L1115 的隔离摘要。

`git show` 核实 HEAD 为 `fd282b301`。本轮为静态复核，未修改文件，未运行数据库矩阵，也未复测文档中的生产 `SET` 结果。Shell 调用共 18 次，检索中用了白名单之外的只读 `git grep`。