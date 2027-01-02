NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 完整闭包与修复分流 | 部分通过 | §5.1、§5.2、§5.3 的常规终结和清扫已统一完整集合与三路分流，C-1 也已定义解冻输入，但修复 worker 的结案事务仍只明确锁台账列出的 grants，且台账字段容量无法承载合同要求的完整 ID 集合。 |
| 2. C-6 `Repairing` 独立事务 | 通过 | §7.3-C-6 第 761 行锁订单后立即复核原争议号、open 状态和无在途退款，再锁 grants、重求闭包、独立查询全部未结台账并一次合并。仅余物化标志或覆盖消失时空提交，语义明确。 |
| 3. PG 排序规则与前缀区间 | 通过 | §4.1、§4.2 和 §9 的有效 DDL 与查询合同一致，PG 列和唯一索引使用 `C`，两类前缀共用正确的半开区间，§10.3 已覆盖非 `C` 默认库和孤儿期初分录。两处旧类型简称属于文案残留。 |
| 4. 本站撤旧与残留隔离 | 通过 | §9 共用撤旧及步骤 3、§10.2 步骤 f、W2、恢复 W1 ②/⑦均由本站导入行谓词或对它的明确引用限定范围，§10.3 已覆盖他站活跃导入与本站运行时 grant 共存。 |
| 5. `repair_wait` 恢复落库 | 部分通过 | 主要分支已收口到一次最终 UPDATE 或直接关闭，但 C-6 仍构造 `nextLockPhase='pending'`，且分摊不可确定时保留旧正式缺口并清 stale 的读取合同不完整。 |
| 5a. 第 16 轮三项文案 | 通过 | 分类器签名、步骤 c 的 `cutover_mode` 分流、步骤 f 的 `RowsAffected != 1` 处理均已修正。 |
| 6. 全文自洽 | 部分通过 | 未见重复标题。§2.2 策略矩阵被空行截断，§9 与 W2 对零 grant 批次的说明分录要求冲突。 |
| 已通过的资金门禁 | 通过 | `closeOpenDisputeTx` 仍是唯一关闭写入口，比例退款仍用纯二分和累计差值，支付回调三个原始键均经 `ValidateASCIIKeyInput` 校验并原样使用。 |
| 已通过的认证门禁 | 通过 | MFA 仍先普通读验 scope 再做含 `payload` 条件的 CAS，登出仍验 refresh secret，认证锁序及 `markercheck -cost` 实测口径保持一致。 |

### 阻断项与替换文字

**P1 · §5.3 第 479、487 行与 §7.3-C-1 第 637 行 · 修复结案未明确锁齐解冻所需闭包**

第 479 行把加锁范围写为「台账 `grant_ids` 按 `id ASC`」，第 487 行要求在「同组 `orders → grants` 已锁行」上结案并解冻。C-1 要求预发现并锁内复核完整闭包。台账允许只经 `hold_ids` 命中，因此台账 `grant_ids` 不能充当锁集。仅在步骤 ① 发现越界并重试也不能保证收敛，事务入口须明确把新种子带入下一轮锁集。另有「无关联订单的孤儿修复场景只检查修复项已全结」，应明确无订单条件须从 grant 的持久归属确认。

**替换 §5.3 修复收口事务的加锁段及第⑤步，并替换 C-1 的解冻前置条件。**

> 修复收口事务开始前，从台账全部 `hold_ids`、`grant_ids` 和拟解冻的目标 grant 预发现闭包。沿 `hold_reserve` 分录和 allocations 双侧关联展开至不动点，纳入拟收口 hold 的全部持久关联 grants，并发现拟解冻 grant 的归属订单。事务按 `orders → batches → holds → grants → allocations/assets` 单调加锁，各层按主键升序，grant 层锁齐预发现的完整闭包。锁齐后以普通查询重求闭包和待写集合。发现未锁的必要对象时回滚，将新增对象并入种子后重开事务。
>
> 第⑤步：写入本项 `ledger_repair_done` 并清理对应物化标志后，使用同一事务已锁行调用 `maybeReleaseReserveBlockTx`。输入为完整目标 grant 闭包，以及闭包内全部关联 `reserved` hold 与本次刚收口且能从持久归属关联到目标 grant 的 hold 的并集。对每个拟解冻 grant，先按其持久归属确认订单无活动退款且无 open 争议，再检查完整闭包内的台账 hold 命中、台账 grant 相交及物化标志三项。确认 grant 无关联订单时只执行修复覆盖检查。任何一项命中或归属无法确认均维持冻结。调用方若尚未锁齐必要订单或闭包 grants，按既定锁序重开事务复核。

**P1 · §4.2 第 253 行、§5.3 第 471 行、§7.3-C-6 第 761 行 · 修复证据列可能装不下闭包**

`studio_ledger_entries.extra_json` 是 `varchar(512)`，`ledger_repair_open` 却须记录 `hold_ids`、`grant_ids` 及归属证据，正文没有能证明该 JSON 恒在 512 字符以内的闭包上限。仅 26 个 19 位 ID 加分隔符就超出 512 字符。拒绝写入会让真实损坏无法登记，截断则会丢失分流证据。

**替换 §4.2 的 `extra_json` 列定义，并追加至 §5.3 台账登记步骤④。**

> `studio_ledger_entries.extra_json` 使用 `mediumtext not null`，按 §4.1 映射为各方言等价类型。DDL 不设默认值，由构造器显式写入合法 JSON。修复登记与完成分录完整保存该修复项涉及的 `hold_ids`、`grant_ids` 和所需归属证据。序列化失败或超出存储上限时回滚并报告可诊断错误，禁止截断数组、遗漏 ID 或提交部分证据。三库验收使用序列化后超过 512 字符的修复记录，验证登记、仅经 `hold_ids` 的分流、结案和重读均完整。

**P2 · §7.3-C-6 第 759、768、781–782 行，及 §5.3、§10.3、§12、§13 摘要 · 恢复阶段和缺口可读性仍有歧义**

步骤 4 把恢复候选写成 `nextLockPhase='pending'`，后文的最终阶段则固定为 `locked`。步骤 5 在分摊不可确定时保留旧 `remaining_shortfall_by_unit` 并清两个 stale 标志。保留旧值可以自洽，前提是所有读取入口明确把该字段视为不可用。现文只说「不作精确折算展示」，未定义 API 与诊断读者如何区分历史值和当前值。以下替换统一采用清空当前逐量纲缺口、用 `unallocated_fen` 表达未分摊额的合同。C-5 的退款移交和人工补权重各自写 `pending` 是独立合法路径。

**替换步骤 4 的 `HStatusClean` 分支及步骤 5 的恢复写入说明，各摘要引用同一合同。**

> `repair_ids` 全部完成时只在内存记录 `needRestoreFromRepairWait=true`。`needs_manual_recovery=true` 时只读退出。锁后仅 `HStatusClean` 进入本轮评估，并复用分类器返回的 `nowDB`。归零时在完成既有 V 的释放后直接调用 `closeOpenDisputeTx`。
>
> 保持 open 时，以一次订单 UPDATE 写入 `lock_phase='locked'` 和本轮最终指标。分摊可确定时按本轮计算写实持清单、覆盖量、缺口和未分摊额。分摊不可确定时保留全部实持 V，从实持清单汇总 `covered_qty_by_unit`，写 `remaining_shortfall_by_unit={}`、`unallocated_fen=uncoveredFen`、`needs_manual_recovery=true` 与 `manual_collection_hint=false`。在人工补齐依据前，空缺口对象表示逐量纲缺口不可计算。恢复时同次清除 `coverage_metrics_stale` 与 `transferred_pending_recompute`。全部拟写字段均参与零变化比较，无桶变化且拟写字段全部相同时只读退出。恢复路径无单独的 `pending` 阶段写入。

**P2 · §9 第 936–937 行、§10.2 第 986 行、§12 第 1039 行、§13 第 1056 行 · 零 grant 批次的说明分录条件冲突**

§9 按精确审计白名单独立求说明分录集合，零行条件只必然要求期初分录为空。W2 和摘要却写「两类分录预期集合亦空」或「分录预期集合空」。符合白名单、有说明流水且无 grant 的快照会被同轮核验接受，随后按 W2 的文字被拒绝。当前盘点数据未显示这一组合。

**统一替换 W2 与两处摘要的零行条件。**

> 零 grant 条件为源快照白名单和目标批次的 grant 行数均为 0，`grant_count=0` 且 `zero_row_proof=true`。期初分录预期集合为空。历史说明分录按本批快照的精确审计白名单独立生成预期集合，并按同一键区间核对实际键集合及内容。导入器同轮重放、W1 重启核验、恢复 W1 和 W2 开闸共用 `verifyCompletedImportBatchTx`。验收覆盖零 grant 且含白名单说明分录的快照，核对同轮重放和开闸结论一致。

### 文案级残留

| 位置 | 精确查找原文 → 替换原文 |
|---|---|
| §2.2 第 84–86 行 | 删除 `coding_window` 数据行与紧接的 `site_credit_pool` 数据行之间的空行，使五条策略留在同一张表内。 |
| §4.1 第 237、239 行 | `idempotency_key varchar(190)` → `idempotency_key asciiKeyCollate(190)`。`ICU/POSIX C collation` → `PostgreSQL 内置 "C" 排序规则`。 |
| §4.2 第 253 行 | `117` 字符后的 `` ≤ `asciiKey(190)` `` → `` ≤ `asciiKeyCollate(190)` 的 190 字符上限 ``。 |
| §9 第 902 行 | `提交同事务内这些 UPDATE 后` → `在同一事务执行完这些 UPDATE 后`。 |
| §10.3 第 1003 行 | `` ****`idempotency_key` `` → `` **`idempotency_key` ``。 |
| §12 第 1031 行 | `两侧对 flow 行写锁的请求集严格不相交且无其它共同写锁` → `两侧对 flow 行写锁的请求集严格不相交，在共同的 users 行上串行化`。 |

§9 的区间公式成立。令完整前缀为 `p = b + ':'`，则 `pNext = b + ';'`。在字节序下，键等于 `p` 时由下界纳入，键以 `p` 开头时在分隔符位置以 `0x3A < 0x3B` 落在上界之下，两个相邻分隔符之间没有其它字节。`mig_init:site:ib_x:` 的上界因此是 `mig_init:site:ib_x;`，相邻 `ib_y` 批次在区间外。

`wc -l` 确认 v17 为 1,057 行、上一轮审查为 59 行。已用 `sed` 覆盖全文并用 `grep -nE` 定位残留，未修改文件。工具调用共 16 次，超过上限 1 次。三库迁移、关闭 SQL 的全仓唯一性和 `markercheck` 仍是实施验收项。