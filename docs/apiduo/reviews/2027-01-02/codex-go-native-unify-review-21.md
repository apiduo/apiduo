NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 三键写入口与锁序 | 阻断 | 文档 L148–153 漏掉 Passkey 混合批次。`model/option.go:371–375` 在拟修改的标记块之前提前返回，`model/passkey_option.go:106–107,229–233` 会先锁 Passkey 配置，再按字典序写入混合批次的所有键。 |
| `optionWriteMu` 与 `bumpSyncTopic` | 单键路径通过，批量合同待补 | `model/option_mutate.go:30–74` 的顺序是进程互斥锁 → DB 事务 → 目标行 → 同步任务 → 提交后更新缓存。`model/system_sync_task.go:58–65` 只锁最新同步任务行并插入任务，没有回头拿策略行或 `users` 锁。文档 L149–153 尚未约束新批量入口先拿进程互斥锁。 |
| 三库普通 `SELECT` 与双键提交 | 阻断 | L154–156 的证明依赖全部写方遵守共享锁。MySQL 和 PostgreSQL 的 `READ COMMITTED` 允许两次普通读之间看到另一个事务的提交。SQLite `BEGIN IMMEDIATE` 能排除签发期间的并发写入，但三库都能在管理端两个独立提交之间读到中间状态。[MySQL 一致性读](https://dev.mysql.com/doc/refman/8.0/en/innodb-consistent-read.html) · [PostgreSQL 9.6 事务隔离](https://www.postgresql.org/docs/9.6/transaction-iso.html) · [SQLite 隔离](https://www.sqlite.org/isolation.html) |
| 入口预检与跨请求 MFA | 部分通过 | L183–185 的缓存预检只负责提前拒绝。已发出的 challenge 在 L169–175 仍需事务内复核，策略拒绝会回滚 flow 和成功因子的消费。L186 的无 MFA 调用仍缺 Host 参数，L173–174 的检查顺序也影响关闭后的失败行为。 |
| v20 合同与摘要 | 通过 | L172 保留普通读校验本站 `st:` scope 后按完整 `payload` CAS。L118、L1040 保留登出校验 refresh secret。L128、L195、L1009、L1040、L1056 均以 `markercheck -cost` 实测四数字为准。对 `afe35286b` 的 diff 未发现账本、退款、争议或切流合同改动。 |
| 两行表述与旧函数 | 通过 | `grep -nE '两行\|CheckPasswordLoginAllowedTx'` 未命中旧函数。L154、L1040 的「另外两行」指共享锁行之外的两条策略记录。L990 的「两行」指 `apiduo_site_profiles` 和 `studio_sites`，与 L145、L1056 的三行落库合同一致。 |

### 剩余问题

1. **P1 · L148–153、L1056：Passkey 混合批次绕过共享锁，且可形成锁环。** `UpdateOptionsBulk` 先分流 Passkey 键，Passkey 路径可以在持有 `ServerAddress` 等配置行锁时写 Host 策略。批次只带 Host 策略时，它根本不请求 `PasswordLoginEnabled`，可在签发读完 Host 策略后提交关闭。批次也写全局开关时，它可能持有 Host 策略行等待全局开关，与持全局开关等待 Host 策略行的写方形成 AB-BA。证据见 `model/option.go:371–375`、`model/passkey_option.go:53–75,106–107,227–233`。  
   **替换文字：**「批量入口在任何提前分流之前检测密码策略键。所有接收任意配置键的写入口均须遵守 `optionWriteMu → 其它所需进程互斥锁 → DB 事务 → PasswordLoginEnabled → 目标行 → 同步任务`。Passkey 混合批次保留原校验、移除确认和整批原子性，并在锁定 Passkey 配置之前取得共享策略锁。普通混合批次保留 Epay 合并校验与请求策略快照更新。相交的普通配置行统一按同一顺序加锁。」

2. **P1 · L150、L154、L1056：共享锁无法让两个独立提交成为一次策略切换。** `controller/apiduo_auth_admin.go:117–150` 先提交手机设置，再校验并提交 Host 设置。例如旧策略允许 Host 密码登录、但拒绝已绑定用户，新策略关闭 Host 密码登录、同时取消已绑定限制。该用户在切换前后都应被拒，两个提交之间却可以签发。Host 校验失败时，中间状态还会持久保留。  
   **替换文字：**「同一管理请求同时修改手机与 Host 策略时，先校验两个输入，在同一事务内先锁 `PasswordLoginEnabled`，按锁内当前配置合并 patch 并写入两键，一次提交后发布缓存。任一校验或写入失败，整批回滚。验收覆盖旧、新策略均拒绝但中间组合会放行的切换。」

3. **P1 · L148、L154–156、L162：共享锁查询示例在 MySQL 使用了未引用的保留字。** `Where("key = ?", ...)` 绑定值，但原样传入列名。现有 `model/option_mutate.go:37` 使用结构体谓词，`model/main.go:50–55` 也为原始 SQL 提供了方言引用。  
   **替换文字：**「共享锁查询使用 `lockForUpdate(tx).Where(&Option{Key: "PasswordLoginEnabled"}).First(&row)`。策略行普通读使用同样的结构体主键谓词。三行任一缺失或查询失败均拒签发，只有实际读到的 Host 策略行值为空白时适用空白值规则。」[MySQL 保留字](https://dev.mysql.com/doc/refman/8.0/en/keywords.html)

4. **P2 · L161、L186：无 MFA 出口仍写着旧参数列表。** L161 新签名第二个参数是 `canonicalHost`，L186 调用仍只有四个参数。  
   **替换文字：**「调用 `model.CreateStudioPasswordSession(user.Id, canonicalHost, user.AuthVersion, "st:"+siteKey, refreshHash)` 完成同一事务内的策略末次复核与建会话。」

5. **P2 · L172–174、L200、L1056：MFA 的 Host 关闭裁决晚于因子校验。** 已有 challenge 在 Host 关闭后提交错误因子，会先返回 `ErrStudioTwoFactorInvalid`，并由 L178 的独立事务记录失败次数，达不到 L1056 的关闭先提交则拒绝 `403` 的合同。  
   **替换文字：**「在事务内持有共享策略锁和 `users` 锁后，先普通读校验本站 `st:` scope，再执行 `CheckStudioPasswordPolicyTx`。策略通过后才按完整 `payload` CAS 消费 flow 并验证因子。Host 已关闭时返回 403，flow、备用码、TOTP 使用记录和失败计数保持原值。」

本轮使用 16 次只读 shell 调用。`wc -l` 确认为 1,066 行。未修改文件，未运行三库或并发验收。