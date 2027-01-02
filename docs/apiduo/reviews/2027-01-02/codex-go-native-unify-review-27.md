NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 仅会话签发事务使用 RC，MySQL 5.7.8 与 `.env` 时序 | 通过设计核查 | 设计 L161–168、L194。GORM `finisher_api.go:620–683` 和 `prepare_stmt.go:139–154` 将事务选项传到底层，MySQL 驱动 `connection.go:471–492` 先执行 `SET TRANSACTION ISOLATION LEVEL READ COMMITTED` 再开启事务。邮箱仍走原事务，保留 `model/user.go:378–393`、`model/email_binding.go:101–142` 的加锁路径。 |
| 原生 MFA 的 `validate` 回调 | 通过 | `service/login_verification.go:173–195` 核对 flow ID、payload 和验证方式。唯一数据库写入来自 `model/account_security.go:157–172`，先普通 `COUNT(github_id)`，再条件更新 `github_id`。没有邮箱读写。该 `COUNT` 在原 RR 下也没有为不同用户串行化 GitHub 归属，局部 RC 无需保留旧快照。 |
| flow 消费等价性 | 部分通过 | `model/auth_flow.go:48,127–141,245–285`。唯一 token 哈希和条件 `UPDATE` 可维持并发一次性消费，签发失败可回滚消费。设计 L167 的示例和引用没有完整保留原错误分支与时间参数。 |
| 锁序与死锁 | 部分通过 | 设计 L191–192 对**互不重叠的目标 flow 行**分析成立。原生先锁 flow，工作台先锁用户，工作台 scope 检查见 L278–282。原生模型入口缺少对应的事务内 scope 约束，且 `consumed_at` 有二级索引（`model/auth_flow.go:57`），不能据此证明所有锁只相交于 `users`。 |
| 三步探针和回归测试 | 部分通过 | 设计 L184–188 正确移除生产探针。测试正文仍同时要求 B 自动提交和暂缓提交，且指定用锁后 `validate` 在锁前暂停。L1144 还保留了 `tx_isolation` 验收。 |
| 守卫的事务与输入形态 | 部分通过 | GORM `callbacks.go:116–124` 在执行回调前解引用 `Dest`，单条 `UserSession` 结构体白名单可行。设计 L176–180 的布尔凭据和默认写事务组合仍可让测试误走 RR。 |
| 路由挂点、块数和预算 | 挂点通过，全文不一致 | `router/api-router.go:1,18–19,30,532` 确认插点只在外层 `legacy-unmarked` 内。`router/main.go:19–21,50` 确认根 Engine 挂载先于路由和 `NoRoute`。`CONVENTIONS.md:84–119` 与 `tools/markercheck/main.go:31–33,793–822` 支持该放置及显式预算记账。设计 L290、L295、L1154 仍指示旧方案。 |

### 剩余问题与替换文字

1. **P1 · L168，免 MFA 事务缺少锁内版本校验。** `service/auth_session.go:63–93` 在事务外取 `auth_version` 并装入会话。账户安全事件可在预检后、签发拿锁前递增版本。拟议事务只看 `status`，仍会插入过期版本的会话并占用限额。`model/user_session.go:143–159` 也表明原入口对 `nil` 有明确错误语义，拟议入口先访问 `session.UserID` 会丢失它。  
   **替换：**「入口先检查 `session != nil` 与 `session.UserID > 0`，失败返回 `ErrUserSessionInvalid`。事务内锁定用户后，同时核对启用状态和 `u.AuthVersion == session.UserAuthVersion`，失败返回 `ErrUserSessionInactive`。通过后执行限额检查、插入和提交，提交成功后发布缓存。验收覆盖事务外预检后并发递增版本，断言拒签且没有新增会话行。」

2. **P1 · L191–192，缩小无环证明并补齐原生入口的 scope 前提。** `model/auth_flow.go:127–141` 的匹配项不含 `login_method`。原生如果直接进入模型层消费同一条 `st:` flow，会形成「原生持 flow 等用户，工作台持用户等 flow」的环。HTTP 守卫可拦截当前已列路由，模型入口仍应保证写锁前的流归属。  
   **替换：**「原生 MFA 在锁 flow 前，先用普通读确认目标是允许的原生登录 flow，消费后回读复核归属。工作台仍先锁用户，再核本站 scope，最后按主键 CAS。该分析排除这两条路径争用同一业务 flow 行所造成的反向等待。索引维护和其他事务仍按数据库错误处理。对可重试错误重跑完整事务，每次重试重新初始化回调结果，提交成功后才发布。」

3. **P2 · L167，补全 flow 消费的行为合同。** `model/auth_flow.go:245–285` 有空 token 拒绝、查询无记录映射和有序错误判定。示例用 `time.Now()` 作截止值、用 `now` 写入，偏离源码的同一时间值。  
   **替换：**「事务前拒绝空 token，返回 `ErrAuthFlowInvalid`。每次事务尝试取一次 `now`，同时用于 UPDATE 的过期谓词和 `consumed_at`。UPDATE 错误原样返回。用相同 match 从独立查询句柄回读，未找到映射为 `ErrAuthFlowInvalid`，其他查询错误原样返回。依次判定已消费、已过期、影响行数异常，保留上游 `auth_flow.go:262–274` 的顺序。通过后才锁用户并执行签发。」

4. **P2 · L176–180、L186–188、L1144，修正守卫与验收入口。** GORM `finisher_api.go:620–683` 的已有事务分支走 SAVEPOINT，不会重新应用隔离选项。仅给 `DB.WithContext` 填布尔值，也可能由默认 Create 回调启动 RR 事务。`model/login_verification.go:61–69` 则明确在 `validate` 前已经锁了用户。  
   **替换：**「私有凭据仅在成功开启顶层签发事务后签发，记录该事务与用户锁状态。判空先检查反射 Kind，再对可判 nil 的 Kind 调用 `IsNil`，校验真实事务与凭据，不匹配统一拒绝。三条实际签发路径分别做行为探针。B 使用显式事务更新，等 A 第二次读完才提交。原生 MFA 同步点放在 flow UPDATE 后、锁用户前，阻塞与超时均使用测试 context。移除 `tx_isolation` 读数验收。直接 `Create` 即使启用 GORM 默认写事务也必须拒绝，正向用例走受控签发入口。」

5. **P2 · L242、L264、L290、L295、L1154，清除可导致实施走错分支的旧文字。** L242 仍有单参调用和「非空才 CAS」。L264、L290 声称本轮涉及的上游文件零改动。L295、L1154 仍要求 `SetRouter` 加块或沿用旧预算 `505 / 2476 / 28789 / 9003`。  
   **替换：**「单键调用 `MutateManagedOptionsBatch(map[string]string{normKey: valStr}, expectedValues)`。字段省略时指针为 nil，显式空串参与 CAS。四处上游改动及预算以 §3.1 为准。`SetApiRouter` 在既有 `legacy-unmarked` 内、建立 `/api` 分组前设置 `RedirectTrailingSlash = false` 并挂根 Engine 守卫。实施 PR 按合并后 `gofmt` 的实测值附理由更新预算，并通过覆盖、配对和预算门禁。」同时统一 L258–263 的示例行数和实测口径，避免把含标记和格式化的 `added` 总数从简写片段推算出来。

只读复核确认 HEAD 为 `cb3cfa6bc`，已查阅指定 diff 和仓库、依赖源码。本轮未运行 `markercheck` 或数据库集成矩阵，`507 / 2486 / 28815 / 9003` 与零欠账仍是候选文档记录的实测值。全文的 `rcConnPool` 仅出现在 L4 回顾，未发现现行 DSN 注入或全库 RC 指令。