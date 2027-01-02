NO-GO

| 核查项 | 状态 | 依据含行号 |
|---|---|---|
| R1–R3 前置限流与 Origin | **P1 阻断** | 文档 L120、L1110、L1141。锁定的 Gin v1.9.1 `context.go:112–130,180–190` 显示 `Copy()` 创建时就已中止，正常预检也会返回 500。 |
| R2/R3 凭据分流 | **R2 通过，R3 有 P1** | 文档 L135–142、L1168。`controller/auth_session.go:16–95` 与 `service/auth_session.go:234–242,296–310` 确认 R2 的双返回值及 mismatch 顺序。R3 交回原生 handler 后会重新解析 Bearer，最终撤销目标可能变化。 |
| 三库原生事务与 SQLite DSN | **开启合同通过，退出合同有 P1** | 文档 L167–170、L207、L1158。锁定驱动 `sqlite_go18.go:22–24`、`sqlite.go:698–740,798–805,902–908,1393–1395` 确认 SQLite 忽略 `Isolation`、读取 `_txlock` 并直调 C 层。Go 1.26 `database/sql/sql.go:2209–2222,2287–2358` 的提交与回滚状态机不支持文档承诺的同步清理和全错误零提交语义。 |
| 三条签发路径、凭据与测试注入 | **有 P1 编译问题及 P2 合同冲突** | 文档 L166、L171、L177、L183、L186–187、L203、L286–301。凭据绑定同池的设计可保留。会话副本的指针类型、作用域及 provider 调用点需要收敛。 |
| Bootstrap、策略写入口与 CAS | **入口定位通过，CAS 有 P2** | `model/log_writer.go:165–172` 确认导出委托及内层早退。`model/option_mutate.go:30–37` 与 `model/apiduo_option_validate.go:143–147` 确认两个入口位置。文档 L231、L255、L260–261 对普通键 CAS 的承诺与事务骨架不一致。 |
| 旧符号与合并预算 | **指定残留检查通过** | L170 的 `LastIndex`、L171 的 `_test.go` 和 L293 的 `factorCheck` 均为禁止性描述。未见两个旧函数名的正向引用、生产建探针表承诺或 `router/main.go` 加块。L278–284 与阶段门禁的预算口径一致。本轮执行 16 次只读 shell 调用，未修改文件，未重跑 `markercheck` 或三库测试。 |

### 剩余问题与替换文字

1. **P1 · L120、L1110、L1141、L1168 — 正常预检必被误拒。** `Copy()` 将 `index` 置为 `abortIndex`，而 `IsAborted()` 判断 `index >= abortIndex`。放行分支即便调用 `Next()`，也不会恢复为未中止态。现有拒绝分支均会写错误状态或响应体，可直接以缓冲响应判定。

   **L120 替换：**「**隔离预检**：用 `sub := c.Copy()` 隔离主 handler 链与上下文键，再以初始状态为 200 的 `bufResponseWriter` 替换 `sub.Writer`。缓冲 writer 实现 Header、状态、正文及 Flush 记录且不触网。执行预检中间件后，以 `bw.written || bw.status >= 400` 判拒并透传错误状态、响应头和正文，随后中止主请求。预检中间件的拒绝分支必须写入错误状态或正文。通过时只回写 `sub` 中真实存在且值为 `true` 的 `CT:charged`、`RF:charged`。验收覆盖限流启停、Origin 放行、429 与业务 handler 恰执行一次。」

2. **P1 · L139–142、L1110、L1141、L1168 — R3 的撤销目标没有固定到 handler 执行。** 原生 Bearer 在守卫解析时有效，可能在 scope 查询后、handler 重验时过期。原生随即回退到 refresh Cookie，可撤销守卫未核查的 `st:` 会话。Bearer SID mismatch 直放分支也有这个窗口。

   **L139 替换：**「**R3 撤销目标**：先按原生顺序处理有效 refresh Cookie 与 `X-Auth-Session` 的 SID mismatch。随后解析 Bearer。若 Bearer 有效且另带 SID 不同的 refresh Cookie，在交回原生 handler 前，从本次请求副本中仅移除 `new_api_refresh`，保留其它 Cookie，并对 Bearer 选中的 SID 执行下文 scope 检查。即使 Bearer 在原生重验时过期，原生也不能回退撤销该 Cookie 会话。Bearer 有效且 Cookie 同 SID 时，两条分支共享同一个已核查目标。守卫解析时无有效 Bearer，则按原生 Cookie 回退规则核查 Cookie SID。验收覆盖同 SID、无关 `st:` Cookie、SID mismatch 和两次解析之间 Bearer 过期。」

3. **P1 · L167–168、L186、L207、L301、L1110、L1141、L1158 — 事务失败、清理和重试合同不可兑现。** 闭包末尾检查与 `Commit()` 之间仍有取消窗口。若 `awaitDone` 先置 `done`，GORM 的 defer 可以在驱动实际回滚完成前收到 `ErrTxDone`。提交响应丢失也可能表现为服务端已提交、客户端返回错误。此外，SQLite 自定义 DSN 允许非 WAL 模式。在回滚日志模式下，读者可使写者 `COMMIT` 返回 `SQLITE_BUSY` 并保留底层事务。锁定驱动直接返回该错误，`database/sql` 已结束逻辑事务，GORM 的 defer 无法再次驱动回滚。L207 只测了 `BEGIN` 竞争，覆盖不到这个出口。

   **L167–168 替换：**「**原生事务与失败分类**：三库保留 GORM `DB.Transaction`。以可取消 `baseCtx` 开启事务，闭包成功返回前检查 `baseCtx.Err()`。检查时已取消则返回取消错误，由回滚路径处理。取消自发回滚可能先于外层 defer 取得事务结束权，`ErrTxDone` 不作为底层清理完成的证明。仅在确认事务未提交且该次尝试已清理后，才允许符合列明错误码的路径重试。提交结果未知时保留原始错误，不自动重试、不回填调用方、不发布缓存。SQLite 的签发连接在提交失败后必须完成驱动层回滚或隔离并淘汰该物理连接，再允许后续尝试。验收增加回滚日志模式下由独立读者阻塞 SQLite `COMMIT` 的用例，确认无未提交写入泄漏，且后续同池事务可正常开始。」

4. **P1 · L183、L187、L286–301 — 会话副本的类型和作用域不成立。** L286 的 `origTemplate := &UserSession{...}` 使 `sessCopy := origTemplate` 仍为指针，`&sessCopy` 成为 `**UserSession`，无法传给要求 `*UserSession` 的 `createUserSessionWithTx`。四个具体签发函数还把副本声明在闭包内，却要求在闭包外发布。

   **L285 替换为以下总则，并以它替换 L183、L187、L286、L293 中各自的副本声明：**「**签发副本与发布**：每个具体签发函数以 `UserSession` 值保存不可变模板。每次尝试在 GORM 回调的外层、该次尝试的作用域内执行 `sessCopy := origTemplate`，由回调捕获并传 `&sessCopy` 给 `createUserSessionWithTx`。失败丢弃该副本。事务确认提交成功后，原生入口才将 `sessCopy` 回填给调用方并发布，工作台入口才发布并返回 `&sessCopy`。」

5. **P2 · L171、L177、L186、L203 — provider 有两个入口，且独立签发实际传入超时子上下文。** 原生 MFA 和独立签发先查 provider，统一入口又在收到 `Background()` 时查一次。provider 返回 `nil` 或 `Background()` 时，MFA 可重复调用。独立签发即使在生产也传 `attemptCtx`，与 L203 的入口描述不符。

   **L203 替换：**「**测试钩子与上下文注入**：生产自有文件持有两个私有 nil 变量。仅原生两个无 `ctx` 形参的入口各调用 `sessionTxTestContextProvider` 一次，返回 `nil` 时采用 `context.Background()`。原生 MFA 直接传该上下文，独立签发由它派生各次 `attemptCtx`。`openSessionRCTxOn` 只接收调用方传入的上下文，并在入口将 `nil` 规范为 `context.Background()`。每笔事务由包装器调用一次三参钩子 `on_tx_start`，原生 MFA 在 flow 更新成功且锁定用户前调用 `after_flow_update_before_user_lock`。测试互斥注入并在清理时恢复，禁止并行注入。」

6. **P2 · L231、L255、L260–261 — 普通键 CAS 没有锁内当前值。** 导出批量接口允许 `expectedValues` 指向本批普通键，但事务只用密码三键快照 `current` 做 CAS。普通键实际值非空时可能被误判，显式期望空串也可能错误通过。

   **L261 替换：**「**受管混批原子提交**：预校验并规范化所有键名，拒绝 `expectedValues` 中不属于本批的键。事务先锁 `PasswordLoginEnabled`，随后以固定顺序锁读本批所涉及的其它密码键和普通键，按实际行值执行 CAS。`nil` 期望值跳过比较，非 `nil` 期望值要求目标行存在且值严格相等，显式空串只匹配已存在的空值。冲突返回实际当前值或明确的缺行状态及 HTTP 409，整批回滚。全部通过后才执行密码键点写和普通键创建或更新，一次提交后刷新缓存。」

同步修订 §10.3 L1110、§12 L1141 和 §13 L1158、L1168，引用修正后的正文合同。阶段 1 门禁应保留 MySQL/PG 三步隔离探针与 SQLite 写者串行用例，并加入正常预检放行、Bearer 在两次验证之间过期、SQLite 提交失败清理和普通键 CAS 的回归用例。
