CONDITIONAL SHIP

| 核查项 | 状态 | 依据 |
|---|---|---|
| 第 18 轮 P2：修复与人工挂起互等 | 已闭环 | §7.3 C-6 第 749–750 行与第 18 轮替换稿逐字一致。第 757–758 行规定，修复全部结案后，`repair_wait + needs_manual_recovery=true` 可由补权重清标志并保留阶段及 `repair_ids`。下一轮 worker 在锁内复核后，仅经 `HStatusClean` 一次写入最终状态。 |
| 普通 `locked + needs_manual_recovery=true` | 补权重路径通过，裁定路径有冲突 | 第 749–750 行允许无未结修复时直接补权重并转 `pending`。第 793、803–811 行还允许同一状态下执行可确定的新成立裁定，但保持 open 时的标志写法与第 758 行冲突。 |
| `repair_wait + needs_manual_recovery=false` 与非 `Clean` 分流 | 正文通过，§13 待同步 | 第 757–769、784–785 行只在内存记恢复候选。`Corrupt` 回滚后独立复核登记，`Repairing` 回滚后重验争议身份和当前台账，`ExpiredDue` 转独立清扫，`ActiveHold` 等下轮。各分流均不提前写 V 或恢复阶段。第 1057 行漏写人工挂起前置门禁。 |
| 跨节摘要与回归 | 部分通过 | 第 840、1040 行的补权重门禁、阶段与返回值和正文一致。第 1006 行已改成与第 810 行一致的三项 `closed_recovered` 判据。第 1007 行新增交错回归，但其中 worker 的关单条件写宽了。 |
| 第 18 轮已通过项抽查 | 通过 | §5.3 第 479–487 行仍从台账及拟解冻目标展开完整闭包，按全局锁序加锁，越界时携带新增键重试。C-1 第 633 行仍指定 `closeOpenDisputeTx` 为唯一关闭写入口。C-2/C-3 第 641、647、673 行仍保留规范收款账户的 Proof 绑定与冻结、纯二分及累计差值。§3.1 第 118、127、165 行仍先普通读验 `st:` scope，再绑定完整 `payload` 做 CAS，登出仍经 `RevokeUserSessionByRefreshHash` 验 secret。 |
| 旧口径检索 | 通过 | `grep -nE -o` 对 `nextLockPhase`、`****`、旧 `candidateUncoveredFen` 双零句均零命中。`lock_phase != 'repair_wait'` 唯一命中第 793 行的裁定门禁。`wc -l` 实测候选文档 1,059 行，第 18 轮审查原文 42 行，已完整读取。 |

### 仍需处理

1. **P2 · 可执行成立裁定保持 open 时，人工挂起标志没有一致的落库规则（第 758、793、811 行）。** 第 793 行允许 `locked + needs_manual_recovery=true` 进入统一折算检查。新候选可确定但尚未足额时，第 811 行的 `pending` 分支没有写 `needs_manual_recovery`，无余额分支却要求它“保持 `false`”。若按保留原值实现，裁定可提交成 `pending + needs_manual_recovery=true`，随后被第 753 行排除出自动补锁。

   第 811 行阶段字段替换为：

   > 可执行成立裁定保持 open 时，在同一次订单 UPDATE 显式写 `needs_manual_recovery=false`。若锁内 grants 尚有可补锁余额，写 `lock_phase='pending'`、`manual_collection_hint=false`。否则写 `lock_phase='locked'`、`manual_collection_hint=true`。

   第 758 行第 ① 项括号替换为：

   > 本事务不写任何字段。人工补权重可通过 `dispute/weights` 清除该标志。可执行成立裁定保持 open 时按裁定分支显式写入该标志。

2. **P2 · 回归用例把覆盖缺口归零写成补锁 worker 的关单条件（第 1007 行，冲突见第 767–768、782–785 行）。** `uncoveredFen > 0` 时，新增 V 可以使 `shortfallQty` 和 `unallocatedFenAfter` 同时归零，此时争议仍须保持 `open + locked`。worker 仅在退款抵扣使 `uncoveredFen == 0` 时关闭为 `closed_refunded`。

   第 1007 行步骤 ⑦ 的结果断言替换为：

   > `HStatusClean` 后，若锁内重算的 `uncoveredFen > 0`，一次订单 UPDATE 保持 `dispute_status='open'`，写入 `lock_phase='locked'` 与全部覆盖指标，即使补锁后覆盖缺口为零也保持 open。仅在 `uncoveredFen == 0` 时释放本争议剩余实持 V，并直接调用 `closeOpenDisputeTx` 写 `closed_refunded`。

3. **§13 门禁摘要缺项（第 1057 行，正文见第 749、757–759 行）。** 清单写成锁齐后先跑分类器，省略了人工挂起只读退出，也没有明写 `repair_wait` 下补权重只受理人工挂起单。对应两处替换为：

   > 补锁在锁齐订单与闭包 grants 后，先复核争议身份、在途退款、`repair_ids` 和人工挂起标志。`repair_wait` 下全部修复完成只记录内存恢复候选。`needs_manual_recovery=true` 时只读退出。通过这些门禁后才运行分类器，且仅经 `HStatusClean` 评估并落库。

   > `dispute/weights` 对所有阶段均要求 `repair_ids` 全部完成。当前为 `repair_wait` 时还要求 `needs_manual_recovery=true`，受理后保留 `repair_wait` 与 `repair_ids` 并返回实际阶段。其它阶段受理后写 `pending`。

另有一处纯文案重复。第 840 行的 `清 needs_manual_recovery 清 needs_manual_recovery=false 与 manual_collection_hint=false` 可替换为 `将 needs_manual_recovery 与 manual_collection_hint 均置为 false`。本轮为只读设计复核，未修改文件。