NO-GO

| 核查项 | 状态 | 依据含行号 |
|---|---|---|
| 1. R1–R3 隔离预检 | **P1** | L120 已移除恒真的 `sub.IsAborted()`。但缓冲 writer 写正文时把已记录的 403 重置为 200，主请求最终返回 500。Gin v1.9.1 `context.go:203–206,917–929` 先设置状态，再渲染正文。 |
| 2. R3 撤销目标 | **P2** | L139–142 已封住 mismatch 直放和 Bearer 有效后过期时回退到异 SID Cookie 的路径。反向的验签状态变化仍可切换撤销目标。正常非 `st:` 会话在凭据持续有效时可正常登出。见 `controller/auth_session.go:47–95`、`service/auth_token.go:85–99,183–201`。 |
| 3. 事务结果与 SQLite 清理 | **P1** | L168、L186、L303、L310 已限制未知提交不重试、不回填、不发布。L169 的空闲池清扫无法隔离失败连接。Go 1.26.12 `database/sql/sql.go:1525–1564,2287–2319` 允许连接直接交给已排队请求。 |
| 4. 会话副本 | **P1** | L177、L183 的 MFA 共享副本和 L303–318 的工作台值拷贝已闭环。L186 声明了循环内副本，但 L187 仍在闭包内用 `:=` 遮蔽它，提交后会回填并发布另一份副本。 |
| 5. provider 与测试钩子 | **通过** | L171、L177、L186、L203–204 仅在两个无 `ctx` 的原生入口各取一次 provider，独立签发从该上下文派生 `attemptCtx`，两个钩子统一三参。 |
| 6. 普通键 CAS | **部分闭环，P2** | L241–249、L272、L277 已读取普通键实际行值，缺行时显式 `""` 返回 409。但步骤 4–5 在回调返回密码键 `patch` 之前就依赖该批密码键集合，现有签名没有提供这个集合。 |
| 未改动范围与标记预算 | **通过增量核对** | `git diff --unified=0 HEAD^ HEAD -- …` 的改动集中在本轮正文及摘要。L296–301、L321、L1185 仍为 4 个上游文件、净增 4 块、删除增量 0，预算参考值 `507 / 2486 / 28815 / 9003`。 |

### 剩余问题与替换文字

1. **P1 · L120 · Origin 拒绝的 403 被改成 500。** `middleware/auth_origin.go:26–30` 写 403 JSON。按 L120 实现，正文写入将状态改为 200，随后命中 `<400` 的 500 兜底。用以下完整一行替换 L120。

   > **隔离预检辅助函数**：每次以 `sub := c.Copy()` 和新的 `bufResponseWriter` 运行单个预检中间件，缓冲 writer 持有独立、可持续读写的 `http.Header` 和正文缓冲，状态初值为 200。`WriteHeader(code)` 记录状态，`WriteHeaderNow()` 与 `Flush()` 不触网，`Write` 和 `WriteString` 只追加正文并置 `written=true`，保留已记录的状态码。执行后以 `bw.written || bw.status >= 400` 判拒，不读取 `sub.IsAborted()`。拒绝时透传缓冲状态、响应头及正文，跳过 `Set-Cookie`，无错误状态的异常响应按 500 处理，再中止主请求；通过时仅回写真实存在且值为 `true` 的 `CT:charged` 与 `RF:charged`。验收断言 Origin 拒绝返回 403、限流拒绝返回 429、拒绝时业务 handler 执行 0 次、放行时恰执行 1 次且同一标记只计费一次。

2. **P1 · L168–169、L171、L207、L214、L236 · 失败连接可能先交给并发请求。** `Tx.Commit` 将非 `ErrBadConn` 错误交给连接释放路径时，池可直接把连接交给 waiter，此时 `Stats().Idle` 为 0。该请求可能在残留事务内读到未提交数据或执行写入。WAL 无法覆盖文档已列出的 I/O 失败。`Conn.Raw` 回调只返回 `driver.ErrBadConn` 本身是安全的，Go 1.26.12 `sql.go:2072–2093,2121–2144,1481–1520` 先释放 driver mutex，再关闭已持有的 `Conn`，丢弃分支在关闭物理连接前也释放池锁。锁定的 SQLite 实现确有 `cannot rollback - no transaction is active` 文本，见 `modernc.org/sqlite@v1.40.1/lib/sqlite_darwin_arm64.go:227301`。两项源码事实都无法让空闲池清扫取得已交给 waiter 的连接。

   **L168 替换**

   > **事务结果与重试**：记录事务闭包是否进入及最终返回的错误。事务返回 `nil` 才允许回填和发布。闭包未进入属于获取连接或开启事务失败，闭包返回非 `nil` 属于闭包失败；仅既定可重试入口在上下文仍有效、上次尝试已完成清理且错误码属于列明集合时最多尝试三次。闭包返回 `nil` 但事务返回错误时，以 `fmt.Errorf("%w: %w", errSessionCommitUncertain, txErr)` 保留原错误，任何入口均不重试、不回填、不发布。原生 MFA 与 `errAbortProbe` 永不重试。

   **L169 替换**

   > **三库事务参数与 SQLite 连接隔离**：三库均通过 GORM `Transaction` 传入 `&sql.TxOptions{Isolation: sql.LevelReadCommitted}`，SQLite 依赖 `_txlock=immediate` 并保留 WAL 启动约束。SQLite 在开启事务前借出并独占一个 `*sql.Conn`，将它设为本次 GORM 事务的 `Statement.ConnPool`，从该连接开启事务。在事务成功返回后才正常归还连接；任何失败或 panic 先在仍独占的同一个连接上用 `Conn.Raw` 返回 `driver.ErrBadConn` 将其淘汰，再完成外层 `Close`，保留原始错误或 panic。受管选项事务在 SQLite 使用同一连接生命周期，提交成功后才刷新选项缓存。MySQL 与 PostgreSQL 保持原事务入口。

   L171、L236 按这两行接入既有包装。L207、L214 及 L1127、L1158、L1175 同步替换清扫合同和验收，故障注入须在唯一连接被占用时先排队一个 waiter，再令 `COMMIT` 失败并保留模拟事务，断言 waiter 只能获得干净连接，同时保留未知结果零重试、零发布断言。

3. **P1 · L186–187 · 闭包写入与提交后发布使用不同对象。** L187 的 `sessCopy := origTemplate` 遮蔽 L186 的副本。`createUserSessionWithTx` 原地补齐的字段留在闭包副本中，事务成功后调用方及缓存收到的是模板值。用以下完整一行替换 L187。

   > **保持上游 `CreateUserSession` 版本契约**：闭包直接使用 L186 在本轮循环中声明的 `sessCopy`，首行仅设 `localCtx := sessionCtx`。通过带 `NewDB`、`SkipDefaultTransaction` 和 `localCtx` 的克隆句柄，用 `lockForUpdate` 按 `sessCopy.UserID` 读取 `users` 行，查库失败原样返回，用户停用返回 `ErrUserSessionInactive`。保持上游允许写入不同 `UserAuthVersion` 的契约，由 `ValidateLoginSession` 在使用时核对版本。设置已锁用户标记，执行一次 `enforceUserSessionLimitTx`，设置限额已检标记，然后以带更新后 `localCtx` 的事务句柄调用 `createUserSessionWithTx(txWithLocalCtx, &sessCopy)`，将结果直接返回外层。

4. **P2 · L139 分支④ · 首次验签失败的 Bearer 仍可在 handler 中抢占 Cookie 分支。** `service/auth_token.go:194` 启用 `iat` 校验与 5 秒宽限。`jwt/v5@v5.3.1/validator.go:196–233` 显示，跨过 `iat` 或 `nbf` 边界可使同一签名有效的 Bearer 从拒绝转为接受，例如签发节点时钟领先且两次校验之间跨过宽限边界。原生会在 `controller/auth_session.go:57–64` 优先撤销 Bearer SID，守卫此前只核过 Cookie SID，或根本未查。替换 L139 的完整分支定义如下。

   > **R3 撤销目标**：通过 CT 与 Origin 预检后，读取去空格的 `X-Auth-Session`、refresh Cookie 及 `RefreshTokenSID`。有效 Cookie SID 与非空预期 SID 不符时直接返回原生同构 401；守卫成功验签的 Bearer SID 与非空预期 SID 不符时同样直接返回 401。Bearer 验签成功时仅核查 Bearer SID 的 scope，通过后仅当 refresh Cookie SID 与其相同才保留 Cookie，否则从本次请求移除 `new_api_refresh` 并保留其它 Cookie，再交原生 handler。守卫未接受 Bearer 时，从本次请求移除 `Authorization` 后再交原生 handler：有可解析的 refresh Cookie 时先核查该 Cookie SID 的 scope，无可解析的 refresh Cookie 时只允许原生幂等清理。守卫直接返回的 mismatch 401 调用 `service.AuthSessionErrorCode(service.ErrLoginSessionMismatch)` 并设置 `Cache-Control: no-store`。验收覆盖 Bearer 在两次校验间过期和从尚未生效转为生效，断言两种情况下均不会撤销未核查的 SID。

5. **P2 · L241–249、L277 · 密码目标集的来源晚于 CAS。** `runManagedOptionsTx` 收到的只有 `normalKeys`、`expectedValues` 和回调，密码目标键只存在于回调返回的 `patch`。例如批次改 `ApiduoHostAuthPolicies`，却为 `PasswordLoginEnabled` 提供期望值，骨架在回调前无法区分该期望值是否越出批次。保留现有函数签名，替换以下步骤行。

   - **L242**「密码键：锚点锁定后，以固定字典序锁读其余两个密码键，缺行返回错误；将三个实际值写入 `current` 与 `valueOf`，并标记三个密码行均存在。」
   - **L244**「锁内 CAS：先调用一次无数据库写入的 `mutate(current)` 得到密码键 `patch`，校验其键均为规范密码键，再以 `patch` 与 `normalKeys` 的键并集作为本批目标集合。」
   - **L245**「拒绝 `expectedValues` 中不属于本批目标集合的任何键，包括期望指针为 `nil` 的条目。」
   - **L248**「校验与写入：复用已取得的 `patch`，校验合并后的密码三键及普通键变更。按键排序，逐键更新现有行或以原有创建路径写入缺失普通行，记录实际变更；全部 CAS 通过后才允许首次写入。」

本轮使用 16 次只读 shell 调用。`wc -l` 返回候选文档 1,186 个换行，结论基于当前 worktree 的 v34。未修改文件，未运行三库测试或 `markercheck`。
