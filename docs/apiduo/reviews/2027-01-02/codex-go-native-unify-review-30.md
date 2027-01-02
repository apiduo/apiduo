NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 审查基线与 Markdown | 通过 | `git show -s --format=%h HEAD` 返回 `b07719db1`。核对 42 个标题及 122 个表格行，未发现重复标题或同表列数不一致。 |
| 凭据类型与 PG 校验 | 通过 | L168、L173、L183–184 定义双参回调、事务连接绑定、typed nil 检查及 PG 同事务隔离校验。布尔凭据仅出现在 L4、L173、L187 的历史回顾或禁止示例。`INNODB_TRX` 仅在 L184 明确排除。 |
| 签发入口、重试与副本 | 阻断 | L167、L174–175、L187、L202–203、L275–295 仍包含冲突的重试、句柄和会话指针写法。L281 仍列出带 `factorCheck` 的旧声明，L297 的实际调用示例已是七参。 |
| SQLite 事务清理 | 阻断 | L169–172 的三字段 `Session` 配置正确。L168、L173 仅凭 `ExecContext` 返回 `nil` 判断事务状态，与锁定版本的驱动取消路径冲突。 |
| 方言探针与反例 | 需修订 | L194 额外借出未使用的连接，并允许用等价入口替代真实路径。L195 同时要求屏障在首次 SQL 前和普通 `SELECT` 后。L197 仍引用旧入口，且未把等待另一写者先提交的编排限定为 MySQL/PG。 |
| AST 门禁 | 阻断 | L201 覆盖两个 API，但现有包装器以动态 `match` 转发，短信 helper 和插件也有间接传参。按字面全扫会拒绝现有基线。 |
| 路由挂点与预算 | 部分通过 | L269、L299、L304 的 `router/main.go` 引用均为注册顺序或零改动说明。未找到 `505 / 2476`。L271–272、L299、L1106、L1163 已有实测口径，L1137 仍直接要求把参考数字写入预算。 |
| §10.3、§12、§13 一致性 | 需修订 | L1106 只写了 InnoDB 探针，并重复了未限定方言的限额交错。L1137 仍写入口各自开启 `DB.Transaction`、插入 helper 只有两个调用方。L1153 已列方言拆分和异常清理，但未覆盖 `BEGIN` 与控制语句取消边界。 |

### 剩余问题与替换文字

1. **P0 · L168–173、L1153：SQLite 可能误判 `BEGIN`、`COMMIT` 或 `ROLLBACK` 已执行。** `go.mod:125` 锁定 `glebarez/go-sqlite v1.21.2`。该驱动 `sqlite.go:500–507,549–557,746–773` 的取消协程可在循环首次检查前置位 `done`，使 SQL 跳过 `sqlite3_step`，仍从 `newResult` 返回。若漏执行的是 `BEGIN`，后续写入可能在自动提交模式下执行。若漏执行的是 `COMMIT` 或 `ROLLBACK`，`finished` 可能被错误置位，连接清理和缓存发布都会失去依据。L168 的 `BEGIN` 报错分支也直接归还连接，未处理状态不明的情况。  
   **替换**：“借出连接后、执行 `BEGIN IMMEDIATE` 前注册清理。先检查请求 `ctx.Err()`，事务控制语句使用不会触发当前驱动取消短路的执行路径，并以该连接上的 SQLite busy timeout 约束锁等待。`BEGIN` 后和 `COMMIT` 前再检查请求取消。`BEGIN`、`COMMIT` 或 `ROLLBACK` 后若事务状态未确认，先通过 `conn.Raw` 返回 `driver.ErrBadConn` 淘汰连接。仅在确认提交后返回成功并发布缓存。验收覆盖控制语句执行前取消、回调 panic、`COMMIT` 失败、连接复借及缓存零误发布。”

2. **P0 · L167、L174–175、L187、L202–203、L275–295：详细执行步骤仍可落成错误实现。** L167 允许原生 MFA 重跑，L174 直接传 `session`。L175 仍调 `openSessionRCTx`。L275 使用旧的单参回调，L280、L295 直接传原对象或模板，L187 示例传 `sessCopy` 值。`model/user_session.go:143–161` 接受 `*UserSession`，并在 `Create` 前就地补齐字段。`service/login_verification.go:173–193` 的 `validate` 确实写入外部 `migration`。此外，L281 仍声明旧 `factorCheck`，L285 使用外层 `ctx`，L293 示例引用的 `userID` 与形参 `expectedUserID` 未对齐。  
   **替换**：“原生 MFA 单次调用 `openSessionRCTxOn(DB, ctx, fn)`，任何事务错误原样返回。独立签发及工作台自有闭包仅对 `1213`、`1205`、`40P01`、`40001`、`SQLITE_BUSY` 最多尝试三次，上一尝试完整清理并返回后才开始下一次。`runStudioAuthTx(ctx, fn)` 直接委托统一入口，`fn` 的类型为 `func(tx *gorm.DB, sessionCtx context.Context) error`。每次闭包内复制会话，取得用户锁后从 `sessionCtx` 派生锁集合，用该上下文创建独立 `NewDB` 句柄并传 `&sessCopy`。提交成功后回填或返回副本并发布缓存。工作台 MFA 仅声明 `CompleteStudioLoginFlowTx(flowToken, expectedLoginMethod, canonicalHost, reqCode string, expectedUserID int, expectedAuthVersion int64, sessionTemplate *UserSession) (*UserSession, error)`，第⑥步执行 `VerifyStudioTwoFactorTx(txC, expectedUserID, reqCode)`。”

3. **P1 · L192–197、L1106、L1153：验收编排必须能证伪回归，并从真实签发路径进入。** L194 的 `sqlDB.Conn(pctx)` 与后续 `sqlDB.BeginTx(pctx, nil)` 是两次借用。等价闭包即使通过，也无法证明真实路径没有绕过入口。L195 的两个屏障位置互斥，预期 `BEGIN IMMEDIATE` 返回 `SQLITE_BUSY` 后也没有已开启的 B 事务需要回滚。L197、L1106 要求 C 持写事务时 B 先提交，会卡住 SQLite。  
   **替换**：“MySQL/PG 通过三条真实签发路径各自注入事务内测试钩子，使用同一 `pctx`，B 直接调用 `sqlDB.BeginTx(pctx, nil)`。两端结束并归还连接后 DROP。SQLite 使用不含 `_txlock` 且 `busy_timeout(0)` 的自定义 DSN，A 在真实签发事务内完成一次普通 `SELECT` 并关闭结果后停在写入前；B 的字面 `BEGIN IMMEDIATE` 应返回 `SQLITE_BUSY`，随后关闭 B，放行 A，待 A 结束后在新借用连接上验证 B 可以提交。SQLite 限额验收先让工作台提交首个会话，再让原生 MFA 更新 flow 后因限额失败，断言 flow 恢复未消费且活跃会话为 1。错事务反例统一从 `openSessionRCTxOn` 截获合法 `sessionCtx`。”

4. **P1 · L201：AST 门禁的全扫规则与现有调用链冲突。** `model/apiduo_auth_flow_helpers.go:174–175` 直接转发形参 `match`，`controller/apiduo_auth_common.go:49–61` 同样转发，`service/provider_plugin_login.go:466,560` 传入 `f.match()`。`controller/apiduo_auth_wechat.go:843` 的 `WechatPending` 是可以直接静态判定的调用。  
   **替换**：“按函数符号扫描 `UpdateAuthFlowPayload`、`UpdateAuthFlowPayloadSimple` 及经核准的转发 helper。对纯转发形参追踪其全部调用方，对 `f.match()` 等构造追踪其全部返回值。只有最终可导出有限、固定且全在显式非登录用途白名单内的 `Purpose` 集合才放行。存在未知来源、部分路径无法解析或任一路径为 `login_verification` 时 CI 失败。”

5. **P2 · L1106、L1137、L1153、L1163：摘要与清单应使用同一实施合同。** L1137 的“两条调用方”与 L187、L280、L295 的工作台插入冲突。预算的四项数字在 L1106、L1163 已标成参考值，L1137 缺少合并后重新测量的条件。  
   **替换**：“原生 MFA、原生独立签发与工作台签发统一进入 `openSessionRCTxOn`，回调类型、工作台七参签名、重试范围及方言验收按 §3.1 执行。合入最新基线并 `gofmt` 后，将 `go run ./tools/markercheck -cost` 的实际四项输出附理由写入 `.apiduo/merge-budget.txt`，再运行 `go run ./tools/markercheck` 并确认退出码为 0。`507 / 2486 / 28815 / 9003` 为本轮参考值。”

本轮只读，未修改文件或运行集成测试。实际发出了 21 次 shell 调用，超出指定上限 3 次。