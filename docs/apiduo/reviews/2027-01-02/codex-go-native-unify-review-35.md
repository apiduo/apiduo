NO-GO

| 核查项 | 裁决 | 依据 |
|---|---|---|
| 会话事务三态、上下文与 MFA 结构 | 正文通过，§12 有 P2 | L168、L171–174 将开启失败原样返回，MySQL/PG 显式绑定 `baseCtx`，原生 MFA 参数校验和单次调用恢复完整。L1155 的三态摘要漏掉未进入闭包的失败。 |
| R3 响应与撤销目标 | 正文通过，§13 有 P2 | L139–142 在预检通过后先设 `no-store`，再判 mismatch 和 scope。L1124、L1155 已同步。L1182 遗漏 `no-store` 和进入 Cookie 分支前删除 `Authorization` 的要求。 |
| SQLite `IMMEDIATE` 探针 | 通过 | L204 在 A 执行任何查询或写入之前要求 B 的 `BeginTx` 返回 `SQLITE_BUSY`，随后验证 A 提交后 B 在同一连接重试成功，可以区分 `IMMEDIATE` 与 `DEFERRED`。 |
| SQLite WAL 启动合同 | P2 | L170 只拒绝显式非 WAL 的配置。自带 query 且省略 `journal_mode` 的 DSN 仍可启动，无法保证 L1124、L1172 承诺的 WAL。L204 的夹具预先带 WAL，无法检出这条路径。 |

### 可直接替换的文字

1. **P2 · L1155 · 替换「三态分类」整段，直到下一句「SQLite 会话与选项事务」之前。**

   > **三态分类**：按顺序处理。① `txErr == nil` 才回填会话并发布缓存。② `txErr != nil && (!entered || closureErr != nil)` 时原样返回 `txErr`。仅独立签发与两个工作台入口可在基础上下文仍有效、上次清理已结束且错误码属于列明集合时最多尝试三次。原生 MFA 与 `errAbortProbe` 均不重试。③ `txErr != nil && entered && closureErr == nil` 时包装 `errSessionCommitUncertain` 与原错误，所有入口均禁止重试、回填与发布。

2. **P2 · L1182 · 替换「R3 撤销目标固定」整段，直到「存储故障」之前。** 这条是实施 PR 的必过清单，按现文可在保留 `Authorization` 的情况下通过 Cookie 分支检查，漏掉正文要求封住的原生二次验签路径。

   > **R3 撤销目标固定**：CT 与 Origin 预检通过后先设 `Cache-Control: no-store`。SID mismatch 由守卫调用 `service.AuthSessionErrorCode(service.ErrLoginSessionMismatch)` 直接返回带该响应头的 401，不进入原生。守卫接受有效非空 Bearer SID 后先核查该 SID 的 scope，通过后仅保留同 SID 的 `new_api_refresh`，否则调用 `stripRefreshCookie(c)` 剥离该名称的 Cookie，再放行。守卫未接受 Bearer 时先删除请求的 `Authorization` 头，再按 Cookie 分支处理。存在有效 Cookie SID 时先核查其 scope，通过后才放行，缺少有效 Cookie SID 时交原生幂等清理。

3. **P2 · L170 · 替换步骤④。** 例如自带 `?_pragma=busy_timeout(30000)` 的新文件 DSN 按现文只会补 `_txlock`，没有任何步骤设置 WAL。

   > ④ **强制 WAL 模式**：遍历 `q["_pragma"]`，识别 `journal_mode(...)` 与 `journal_mode=...` 两种设置形式。存在显式非 WAL 的设置时返回错误并拒绝启动。保留其余 pragma，将 WAL 设置规范为单条 `_pragma=journal_mode(WAL)`，缺省时追加该项。建池后、服务启动前查询 `PRAGMA journal_mode`，仅接受实际返回 `wal`，查询失败或模式不符均拒绝启动。启动验收使用带 query 但未指定 `journal_mode` 的新文件 DSN，断言补齐后实际模式为 `wal`，并验证显式非 WAL 配置拒绝启动。

`git log` 确认候选为 `322a80cb7`。本轮仅做只读设计终审，未执行三库运行验收。
