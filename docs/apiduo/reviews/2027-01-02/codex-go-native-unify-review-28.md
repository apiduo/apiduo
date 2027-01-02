NO-GO

第 28 轮只读复核确认 HEAD 为 `6e910df65`。两项直接阻断签发：工作台写入的布尔凭据会被守卫拒绝，MySQL 的 `INNODB_TRX` 也无法作为逐次签发的实时隔离级别证明。

| 核查项 | 状态 | 依据 |
|---|---|---|
| 原生免 MFA 锁内复核 | 通过 | 文档 L170 先判 `nil`、`UserID`、`SID`，锁 `users` 后复核状态和 `auth_version`，并规定并发版本递增时拒签、零新增行。基础字段校验见 `model/user_session.go:143–146`。 |
| 原生 MFA 消费合同 | 部分通过 | 文档 L167、L169 的单次 `now`、UPDATE 错误透传、独立回读和哨兵顺序与 `model/auth_flow.go:245–276` 一致。预读与 UPDATE 之间的 scope 约束、重试状态仍有缺口。 |
| 模型层锁序证明 | 未通过 | 实际证明在文档 L194，仍写「无死锁的严格证明」「唯一共享锁」。L169、L284 的 CAS 均未约束预读后的 scope 变更，`model/auth_flow.go:293–299` 允许原地更新 payload，L57 的 `ConsumedAt` 还有二级索引。 |
| GORM 守卫与顶层 RC | 未通过 | L178 的类型化 nil 检查成立。GORM v1.25.12 `gorm.go:405–425` 保留事务 `ConnPool` 并新建 `Statement`，`callbacks/callbacks.go:77` 与 `callbacks/row.go:7–18` 表明 `Raw().Row()` 不会另开 GORM 事务。L168、L179、L182 的入口与凭据合同仍冲突。 |
| MySQL 隔离查询 | 语法通过，守卫未通过 | MySQL 5.7 和 8.0 均有 `TRX_ISOLATION_LEVEL`、`TRX_MYSQL_THREAD_ID`，查询均要求 `PROCESS`。驱动 v1.7.0 `connection.go:471–492` 确实在开始事务前发送单事务隔离设置。 [MySQL 5.7 列定义](https://dev.mysql.com/doc/mysql-infoschema-excerpt/5.7/en/information-schema-innodb-trx-table.html) · [MySQL 8.0 列定义](https://dev.mysql.com/doc/refman/8.0/en/information-schema-innodb-trx-table.html) |
| 探针与限额交错 | 部分通过 | L188 的 B 显式事务与 `(0 → 0 → 1)` 顺序成立，L190 的暂停点已移到 flow UPDATE 后、锁 `users` 前。L168 未把超时 context 传给 A 的事务入口，L190 仍以布尔值构造反例。 |
| CAS、路由、预算与旧文字 | 部分通过 | L244 的单键双参调用与显式空串 CAS 成立。L262、L292、L297、L1156 均指向 `router/api-router.go:18` 的既有标记块。L264 的 `5+5+2+14=26` 与 `28789→28815` 一致，基线见 `.apiduo/merge-budget.txt:1961–1964`。全文检索中，`tx_isolation` 和 `505/2476` 各仅在 L4 的历史回顾出现，未找到 `SetRouter` 加块、`2479`、单参调用、全局零改动声明或 DSN 注入指令。L265、L1156 仍有预算口径冲突。 |

### 剩余问题与替换文字

1. **P0 · L168–182、L268、L275、L1130、L1146｜签发入口与守卫合同冲突。** L182 写入 `true`，L179 要求严格等于私有指针，照 L182 实现会拒绝工作台两种签发。GORM `finisher_api.go:620–657` 按 `Statement.ConnPool` 判断嵌套，context 是否有标记无法识别无标记的外层事务。`INNODB_TRX` 又会复用缓存快照。同一连接可先后承载不同事务，按 `CONNECTION_ID()` 查到的可能是前一笔事务，也可能漏掉已经开始的合法 RC 事务。没有 `PROCESS` 的应用账号会在查询处失败。 [MySQL 5.7 缓存说明](https://docs.oracle.com/cd/E17952_01/mysql-5.7-en/innodb-information-schema-internal-data.html) · [MySQL 8.0 缓存实现](https://dev.mysql.com/doc/dev/mysql-server/8.0.45/trx0i__s_8cc.html)
   
   **替换为**「三条签发路径均由 `openSessionRCTx` 从主库根句柄调用 `DB.WithContext(ctx).Transaction(..., &sql.TxOptions{Isolation: sql.LevelReadCommitted})`。若入口可接收 DB 句柄，先按 `Statement.ConnPool` 拒绝已处于事务的句柄。事务开启成功后签发绑定该事务 `ConnPool` 的私有凭据，守卫核对凭据及事务身份。MySQL 以受控的显式 `BeginTx` 和真实签发路径的双连接行为探针验证隔离，`INNODB_TRX` 仅供诊断。PG 保留同事务 `current_setting('transaction_isolation')` 校验。」

2. **P1 · L166、L169、L193–194、L280–284、L1130｜普通预读无法证明写锁行集严格不相交。** 原生预读未命中仍进入 UPDATE。两侧预读命中后，CAS 也未约束已核验的 scope。`model/auth_flow.go:293–299` 的 payload 写入口没有 `login_method` 不可变约束，UPDATE 后的复核只能回滚，无法撤销已经发生的锁等待。
   
   **替换为**「预读未找到 flow 返回 `ErrAuthFlowInvalid`，其他查询错误原样返回。模型层保证登录 flow 的 scope 创建后不可变，所有 payload 写入口均须维持此约束，两侧仅按已确认 scope 的主键消费。在该前提下，证明仅排除两条签发路径争用同一业务 flow 行形成的反向等待。`consumed_at` 二级索引维护、唯一键检查和其他事务仍可能触发数据库死锁。对明确可重试且已回滚的错误，最多重试 3 次完整事务。」

3. **P1 · L167、L169–170｜重试状态尚未完整收口。** `service/login_verification.go:173–191` 的 `validate` 捕获并写入调用方的 `migration`，模型层新建局部 `localSession` 无法重置该捕获变量。`model/user_session.go:143–163` 也会就地修改传入会话。一次回滚后的重试可以带入上一轮状态。
   
   **替换为**「每次尝试从原始模板复制会话，并在本次尝试内构造 `validate` 及其迁移结果。提交成功后才回填会话、迁移结果并发布缓存。若保留现有 `validate` 签名且无法重建其捕获状态，进入回调后禁止自动重试，并向调用方返回数据库错误。」

4. **P1 · L165、L188–196、L275｜SQLite 即时事务与探针超时缺少可执行前提。** `common/database.go:69–78` 仅对裸路径补 `_txlock=immediate`，有自定义查询串的 `SQLITE_PATH` 原样返回。L190 的布尔反例也会在凭据类型检查处提前失败，无法验证正确类型凭据绑定错误事务时的拒绝行为。
   
   **替换为**「SQLite 受控签发入口须确保实际使用 `BEGIN IMMEDIATE`，覆盖带自定义查询串的 `SQLITE_PATH`。MySQL 行为探针每条路径独立初始化数据，将同一个超时 context 绑定到 A、B 的事务入口及 SQL，检查 Begin、UPDATE、Commit 错误并在两端退出后清表。守卫分别验收无凭据直插、有效凭据被带入另一笔 RR 事务，以及受控 RC 签发成功。」

5. **P2 · L209、L265、L1146、L1156｜启动与预算残留。** L209、L1146 仍写 `initPasswordPolicyStartupOnce()`，L176 规定统一入口 `initSessionAndPolicyStartupOnce()`。L265 同时要求按合并后实测校准和写死本轮参考数，L1156 标题仍写「合并预算只减不增」。
   
   **替换为**「`StartLogWriter()` 首行统一调用 `initSessionAndPolicyStartupOnce()`。合入最新基线并 `gofmt` 后，以 `markercheck -cost` 的实际输出更新 `.apiduo/merge-budget.txt` 四项并附理由，再运行 `markercheck`。`507 / 2486 / 28815 / 9003` 为本轮参考值。」L1156 标题改为「原生隔离、前置限流与合并预算实测记账」。

本轮通过 `git show`、`git diff`、`grep -n` 和定点 `sed -n` 完成静态核查。未修改文件，未运行数据库集成测试或重跑 `markercheck`。