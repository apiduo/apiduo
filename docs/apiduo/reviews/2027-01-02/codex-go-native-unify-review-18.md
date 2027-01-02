CONDITIONAL SHIP

| 核查项 | 状态 | 依据 |
|---|---|---|
| P1 · 修复收口锁闭包与解冻 | 通过 | §5.3 第 479–487 行从台账全部 `hold_ids`、`grant_ids` 与拟解冻目标发现完整闭包及持久归属订单，按全局锁序加锁，越界回滚时把新增键带入下一轮并保留原台账种子。 |
| P1 · 解冻输入与已有修复分流 | 通过 | §5.1、§5.2、§5.3、C-1、§12、§13 对三路命中一致，解冻传入完整目标 grant 闭包和关联 `reserved` hold 与本次刚收口 hold 的并集，仅在持久证据确认无归属订单时跳过订单检查，已有修复等待、真实归属损坏才登记。 |
| P1 · `extra_json` 容量与证据完整性 | 通过 | §4.1、§4.2、§5.3 与 §10.3 统一为 `mediumtext not null`、应用层写 `{}`、DDL 无默认值，序列化失败或超限整笔回滚，并覆盖超过 512 字符的登记、仅 `hold_ids` 命中、结案及重读。 |
| P2 · `repair_wait` 恢复落库与空缺口读取 | 部分通过 | C-1、C-6 与各摘要的单次最终写入及空缺口语义一致，`nextLockPhase` 零命中，但修复登记与裁定诊断交错后，补锁 worker 和补权重接口可同时拒绝推进。 |
| P2 · 零 grant 批次说明分录 | 通过 | §9 第 937–938 行、§10.2、§12、§13 一致要求零 grant 凭据及空期初集合，说明分录按精确审计白名单排除 `rl_marker` 后独立走 `p2` 区间，§10.3 已覆盖四处核验。 |
| 文案 1 · §2.2 策略矩阵 | 通过 | 第 83–90 行表格连续，五条非钱包策略和一条 `wallet_quota` 主站策略均在同一张表内。 |
| 文案 2 · §4.1 类型和排序规则 | 通过 | 第 237、239 行使用 `asciiKeyCollate(190)` 和 PostgreSQL 内置 `"C"` 排序规则，两处旧简称零命中。 |
| 文案 3 · §4.2 `ref_type` | 通过 | 第 253 行的 117 字符核算明确对照 `asciiKeyCollate(190)` 的 190 字符上限。 |
| 文案 4 · §9 第 19 项 | 通过 | 第 903 行写明「在同一事务执行完这些 UPDATE 后」。 |
| 文案 5 · §10.3 四星号 | 通过 | `****` 零命中。 |
| 文案 6 · §12 会话行 | 通过 | 第 1032 行明确两侧 flow 写锁请求集严格不相交，并在共同的 `users` 行上串行化。 |
| 已通过门禁 · `Repairing` 独立事务 | 通过 | C-6 第 762 行锁订单后立即复核原争议号、open 状态及无活动退款，再锁闭包并合并当前全部覆盖台账。 |
| 已通过门禁 · PG 排序、前缀区间、本站隔离 | 通过 | PG 列和唯一索引绑定 `"C"`，两类分录均按 `[p, pNext)` 核验，撤旧与残留检查继续限定本站导入行并排除运行时 grant。 |
| 已通过门禁 · 争议关闭、比例退款、支付回调 | 通过 | `closeOpenDisputeTx` 仍是唯一关闭写入口，比例退款仍用精确二分和累计差值，回调三个键均校验原始值且全程保持原样。 |
| 已通过门禁 · MFA、登出、合并预算 | 通过 | MFA 仍先普通读验 scope 再按完整 `payload` CAS，登出仍用 `RevokeUserSessionByRefreshHash` 验 secret，`markercheck -cost` 仍以四项实测值为准。 |
| 全文结构与跨章节一致性 | 部分通过 | 未见重复标题或表格截断，另有一处 §10.3 摘要引用了扣减前的候选变量，应与正文关单判据对齐。 |

### P2 · 修复完成后，人工挂起的争议可能无法恢复

**位置**　§5.3 第 464–471 行，§7.3 C-6 第 749–750、757–758、761–762、793–798 行。

**冲突证据**　补锁事务发现 `HStatusCorrupt` 后先回滚，再开独立事务登记。两个事务之间，同一笔仍为 `locked` 的争议可以提交一次不可确定的成立裁定。该裁定设置 `needs_manual_recovery=true`，保留 H 和正式资金指标。独立登记事务随后仍可复核出 `Corrupt`，并将同一争议写入 `repair_wait`。例如，初始目标量可表示，后续裁定候选净额使 `targetQty` 超出 `int64`，即可触发该诊断分支。

全部修复结案后，第 758 行仍要求 worker 因 `needs_manual_recovery=true` 只读退出，第 749 行又要求补权重时 `lock_phase != 'repair_wait'`。新裁定也因第 793 行的阶段门禁返回 409。这笔争议即使具备合法补权重所需的全部数据，仍无法通过现有入口恢复。

**整块替换 §7.3 C-6 `dispute/weights` 的执行及提交两段（第 749–750 行）**

> - 执行时开启 `READ COMMITTED` 事务，SQLite 使用 `BEGIN IMMEDIATE`。按 `orders → grants` 顺序先锁订单，再按 `id ASC` 锁本订单 grants。锁内核对 `site_key`、`dispute_status='open'`、`dispute_external_id`、`active_refund_op_id IS NULL`、`weights_revision == expected_weights_revision`，并确认 `repair_ids` 中每项均已有 `ledger_repair_done` 分录。当前阶段为 `repair_wait` 时，另要求 `needs_manual_recovery=true`。任一前置条件不符返回 409 并回滚。校验 `request.weights` 的键集合精确等于冻结 `snapshotGrants` 中全部 `qty > 0` 的量纲集合，每个权重须为正 `int64`。若任一待折算量纲的基准数量缺失或为 0，返回 400 `DISPUTE_BASE_QTY_MISSING`。
> - 校验通过后，在同一事务写 `dispute_event` 零 delta 审计分录，幂等键为 `'dispute_weights:' + external_dispute_id + ':' + 新revision`，记录旧、新修订号、权重摘要和权重快照。一次订单 UPDATE 写 `manual_weights_override`、`weights_request_sha256`、`weights_revision=expected_weights_revision+1`、`needs_manual_recovery=false` 与 `manual_collection_hint=false`。当前为 `repair_wait` 时保留该阶段及 `repair_ids`，由下轮补锁在锁内复核修复完成、仅经 `HStatusClean` 评估后一次写入最终 `locked` 状态及指标，或在释放 V 后直接调用 `closeOpenDisputeTx`。其它阶段按原合同写 `lock_phase='pending'`。接口保持现有净额、覆盖指标及 U/V/H 原值，提交后返回新 `weights_revision` 和实际落库的 `lock_phase`。

在 §10.3 增加回归用例，覆盖「补锁发现损坏并回滚 → 裁定提交人工挂起诊断 → 独立登记写 `repair_wait` → 修复全部结案 → 补权重成功且仍为 `repair_wait` → 下一轮仅经 `Clean` 完成恢复」。同步更新 §12、§13 的补权重摘要。

### 文案级残留

| 位置 | 精确查找原文 → 替换原文 |
|---|---|
| §10.3 第 1006 行 | `同步清空 covered_qty_by_unit={} 与 candidateUncoveredFen 双零闭环同前`（两个字段名在原文中带反引号）→ `同步清空` `covered_qty_by_unit={}`，`closed_recovered` 须满足 `shareDeterminable == true`、`remainingQtyAfter` 各量纲全为 0 且 `candidateUncoveredFenAfter == 0`。 |

`wc -l` 实测 v18 为 1,058 行，第 17 轮原文为 65 行。复核仅使用本地 `wc`、`sed`、`grep`，文件未修改。三库迁移、故障注入与 `markercheck` 属实施验收，本轮核对的是设计合同。