SHIP

| 核查项 | 状态 | 依据 |
|---|---|---|
| 人工挂起与 worker 门禁 | 已闭环 | L753 初筛允许 `repair_wait` 入选。L757 锁内确认修复全部完成后只记内存候选，L758 遇 `needs_manual_recovery=true` 只读退出。L749–750 允许修复结案后补权重，清标志并保留 `repair_wait` 和 `repair_ids`，下一轮即可推进。相关事务按 `orders → grants` 加锁，未发现锁序反转或互等。 |
| 成立裁定的挂起与恢复 | 已闭环 | L793 要求同一 open 争议、无在途退款、修复全部完成且阶段为 `locked`。L798 分摊不可确定时写人工挂起并保留正式资金状态。L811 可执行且保持 open 时，同次 UPDATE 显式清挂起标志，有可补余额写 `pending`、无可补余额写 `locked`，两种结果均满足 L753 初筛。 |
| worker 关单条件与交错回归 | 已闭环 | L490、L632、L760、L766–768、L1007 步骤⑦一致。经 `HStatusClean` 后，`uncoveredFen > 0` 时即使覆盖缺口归零仍保持 open。L767 明写 `uncoveredFen == 0` 时释放本争议全部剩余实持 V、写 `refund_unlock`，并按 C-1 唯一入口归档为 `closed_refunded`。 |
| 门禁摘要与重复文案 | 已闭环 | L1057 补齐分类前复核、人工挂起只读退出，以及 `dispute/weights` 的全阶段修复完成门禁和 `repair_wait` 附加条件，与 L749–750、L755–760 一致。L840 已改为将两个标志均置为 `false`。 |
| 修复收口闭包与唯一关单入口 | 抽查通过 | L479–487 从持久关联展开完整闭包，按全局锁序加锁，越界回滚并携新增键重试。L633 统一三种关闭状态的 SQL 写入口，要求 `RowsAffected == 1`，资金分录与归档原子提交。 |
| 比例退款与收款账户绑定 | 抽查通过 | L671–673 保留整数区间纯二分及累计差值计价。L641、L647 将 `payee_account_sha256` 绑定至 Proof，并冻结生成该哈希的同一规范账户。 |
| MFA 与登出 | 抽查通过 | L165 先普通读验证本站 `st:` scope，再以完整 `payload` 为条件执行消费 CAS。L118、L127 先验站点归属，再由 `RevokeUserSessionByRefreshHash` 原子校验当前或宽限期内的 refresh secret。 |

`wc -l` 确认候选文档为 1,059 行，第 19 轮原文为 35 行。本轮为只读文档复核，未修改文件，未发现新增 P0、P1 或 P2 问题。