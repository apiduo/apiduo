NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 解冻与已有修复分流 | 部分通过 | 各入口都已引用 `isGrantOrHoldUnderOpenRepairTx`，旧窄函数名已消失，§5.1 的错误分流已修正，但部分调用说明仍只传当前 hold，§12 仍将已有修复与真实损坏合写为交台账处理。 |
| 2. 补锁恢复与新增 V | 部分通过 | C-6 步骤 2–4 已取消提前写阶段，新增 V 试算与实际 UPDATE 复用分类器时钟和到期谓词，既有 V 仍可释放，但 `Repairing` 独立写事务缺少争议身份复核，最终落库与恢复摘要也有差异。 |
| 3. 同批停机、W1 幂等与 W2 开闸 | 部分通过 | `mig_init:` 键、全状态 grant、双分录键集合、零行约束和五类停机证据已写入，三个入口已共用五要素核验，但 PostgreSQL 区间排序缺少保证，撤旧和残留检查也缺少明确的本站谓词。 |
| 4. 已通过的资金门禁 | 通过 | `closeOpenDisputeTx` 仍是唯一关闭写入口，比例退款仍用纯二分与累计差值，支付回调的三个原始键仍经 `ValidateASCIIKeyInput` 校验并原样使用。 |
| 5. 已通过的认证门禁 | 通过 | MFA 仍先普通读验 scope 再 CAS，工作台登出仍调用 `RevokeUserSessionByRefreshHash` 验 secret，认证锁序和 `markercheck` 预算口径保持一致。 |
| 6. 四项文案与全文自洽 | 部分通过 | 归档字段与两个 58 字符说明均已修正，步骤 f 自身幂等跳过的旧括号已删除，标题未见重复，表格列数目视一致，仍有调用顺序、返回签名和阶段摘要残留。 |

### P1 · 同一个修复函数仍存在两种 hold 输入范围

**§5.1 步骤 3、§5.2 常规 Capture/Release、§5.3 清扫初筛与步骤 3、C-1 解冻、§12 第 1033 行。** C-1 写的是“命中任一相关 hold”，Capture/Release 却写“`hold_ids` 含本 hold”，清扫也写“`hold_ids` 含该 hold”。本次处理 A、闭包内还有 B 时，只经 B 命中台账 `hold_ids`、未命中 `grant_ids` 且 B 的 `repair_pending` 尚未落盘，按窄传参实现的入口会继续结算或清扫。另有 §12 的“守恒损坏/未结修复立即返哨兵回滚交修复台账”，和 §5.1 已明确的 `ErrHoldInRepair` 等待已有修复有歧义。

**统一替换各调用处的输入范围及分流说明。**

> 常规 Capture/Release、Abort、发布和清扫在 §5.1 主序列步骤 3 调用 `isGrantOrHoldUnderOpenRepairTx(tx, G_closure_live, H_check_live)`。`H_check_live` 包含全部本次待写 hold 与闭包内所有关联未结 hold。清扫先完成无锁闭包预发现，再用同一函数检查预发现的完整 grant 与 hold 集合，锁内仍以重求结果复核。解冻和修复 worker 结案使用相同函数，传入目标 grant 的完整相关 hold 集合，并纳入本次刚收口且仍能从持久归属证据关联到目标 grant 的 hold。未结台账 `hold_ids` 命中相关 hold、`grant_ids` 与目标闭包相交、相关 hold 的 `repair_pending=true`，任一命中即阻断。业务终结返回 `ErrHoldInRepair` 时回滚并等待已有修复完成，解冻命中时保持 `reserve_blocked=true`。只有 `ErrLedgerOwnershipCorrupt` 才在原事务完全结束后调用 `registerLedgerRepairTx`。闭包越界单独回滚并带新种子重发现。需要订单锁而当前只持有 grant 锁时，结束当前事务，再按 `orders → grants` 重开并复核。

### P1 · `Repairing` 的独立写事务可以把旧一轮修复状态写进新争议

**§7.3-C-6 第 754、760 行。** 步骤 1 在原事务核对“当前 `dispute_external_id` 与候选一致”和“`active_refund_op_id IS NULL`”。步骤 4 的 `Repairing` 分支回滚后，只要求重新锁好订单与 grants 就合并 ID 并写 `repair_wait`。两个事务之间可以完成原争议关闭并开启新争议，也可以完成修复或改变闭包。旧分类结果不足以授权第二次写入。

**整块替换步骤 4 的 `HStatusRepairing` 分支。**

> `HStatusRepairing` → 回滚当前写事务。外层重新预发现闭包，在独立事务按 `orders → closureGrants` 加锁。锁住订单后重新确认 `dispute_status='open'`、`dispute_external_id` 仍等于本轮捕获的争议号、`active_refund_op_id IS NULL`。条件不符则只读退出。锁齐 grants 后重求闭包，越界则回滚并重发现。以同一修复覆盖判据复核当前覆盖该争议闭包的未结台账，包括经 `hold_ids` 或 `grant_ids` 命中的所有 `repair_id`。仍有未结台账时，将全部 ID 去重并入当前争议的 `repair_ids`，用一次订单 UPDATE 写 `lock_phase='repair_wait'`，保留其它 JSON 字段与正式覆盖指标。若本轮仅剩物化标志，结束事务并等待修复 worker 清理。若修复覆盖已消失，结束事务并由下一轮按正常分类流程重算。

### P1 · 期初与说明分录的区间比较依赖没有冻结的 PostgreSQL 排序规则

**§4.1 `asciiKey`、§4.2 索引说明、§9 第 4 条第 933、938 行。** §9 用“ASCII 中 `;` 紧跟 `:`”证明 `[p, pNext)` 精确匹配前缀，PostgreSQL DDL 却只规定 `varchar(N)`，沿用库的默认 collation。ASCII 字符集限制和 `AbC`/`abc` 唯一性测试都无法保证范围比较按 ASCII 字节序执行。两处查询一旦漏掉孤儿分录，纯净 `in_progress` 的停机判定就可能错误放行。

**统一替换分录键 DDL 和前缀区间说明，并在停机守卫引用同一查询。**

> `studio_ledger_entries.idempotency_key` 的列与唯一索引统一使用 ASCII 字节顺序比较。MySQL 使用 `varchar(190) CHARACTER SET ascii COLLATE ascii_bin`，PostgreSQL 使用 `varchar(190) COLLATE "C"`，SQLite 使用 `varchar(190) COLLATE BINARY`。`verifyCompletedImportBatchTx` 和停机守卫均在该列上使用同一条索引范围谓词 `WHERE idempotency_key >= ? AND idempotency_key < ?`。下界 `p` 为以 `:` 结尾的完整批次前缀，上界 `pNext` 为移除尾冒号后追加 ASCII `;`。`mig_init:` 与 `ledger:migrate:` 分别查询，逐类核对实际键集合及内容。三库验证本批键命中、相邻批次键排除、仅剩孤儿期初分录时返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`，并在 PostgreSQL 非 `C` 默认 collation 的数据库中验证列与索引仍使用 `C`。

### P1 · 撤旧和残留检查缺少明确的本站范围

**§9 第 4 条第 939 行、§10.2 步骤 f 第 972 行、W2 第 985 行。** 撤旧明确写“所有其它 `import_batch_id != 本轮ID` 且 `status='active'` 的导入行”，但这些条件本身既不限定本站，也不排除 `import_batch_id=''` 的运行时行。步骤 f 和 W2 又要求不存在“任何其它”活跃导入批次。按字面实现，接管第二个站可能撤销第一个站的零消耗礼包，或因第一个站的有效批次而拒绝推进。本站 `flock` 和 `studio_sites` 行锁也无法为其它站的行提供对应的串行化。

**替换步骤 3 的撤旧范围，以及步骤 f、W2 和恢复 W1 的残留检查范围。**

> 撤其它旧批时，只查询 `site_key = 本次接管的 canonical site_key`、`import_batch_id <> ''`、`import_batch_id <> 本轮ID` 且 `status='active'` 的 grants。在本站站点行锁下按 `id ASC` 锁定这些行，复核三个资金桶 `U=H=V=0` 与本站 Go 零业务增量，全部通过后才置 `superseded`、清 `signup_gift_key` 并写撤销分录，然后插入本站新批次。步骤 f、恢复 W1 和 W2 按同一组谓词确认本站没有其它 `active` 导入残留。W2 仍在已锁 `apiduo_site_profiles → studio_sites` 的事务内使用接管证明绑定的批次和快照调用 `verifyCompletedImportBatchTx`，并在上述检查通过后方可执行开闸 CAS。

### P2 · 补锁恢复的最终写入合同仍有分歧

**§5.3 第 489 行、C-6 第 758、766、778–779 行、§12 第 1035 行、§13 第 1052 行。** §5.3 要求最终一次 UPDATE 清掉两个 stale 标志，C-6 的分摊不可确定分支没有明确落库这两个标志，零变化比较也未涵盖它们。§12、§13 仍写“全完成才回 `pending`”，而 C-6 的最终分支实际写 `locked` 或直接关闭。

**替换恢复落库说明与两处短摘要。**

> `repair_wait` 下全部 `repair_ids` 完成时只记录内存恢复候选。`needs_manual_recovery=true` 时只读退出。其余情况由锁后的分类器裁决，只有 `Clean` 才进入本轮评估。归零时直接调用 `closeOpenDisputeTx`。保持 open 时，按本轮最终评估写 `lock_phase='locked'` 及对应指标，包含分摊不可确定时的人工挂起结果。若本轮由 `repair_wait` 恢复，同一次订单 UPDATE 清除 `coverage_metrics_stale` 与 `transferred_pending_recompute`，并从实持清单刷新 `covered_qty_by_unit`。拟写入的全部字段均参与零变化比较。恢复路径无单独写入 `pending` 的步骤。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §7.3-C-6 第 757 行 | `签名`后括号内的 `(*HStatusResult, nowDB int64, err error)` | `(status HStatus, nowDB int64, err error)`，与 C-3 第 660 行一致 |
| §10.2 步骤 c 第 969 行 | `直接调用 §9 第 4 条的单一导入器——此时先看` | `随后先按 \`cutover_mode\` 分流，再决定是否调用 §9 第 4 条的单一导入器。先看` |
| §10.2 步骤 f 第 972 行 | `为 0 回滚报错并人工排查状态机` | `若 RowsAffected != 1，回滚报错并人工排查状态机` |

`wc -l` 确认 v16 为 1,056 行、第 15 轮原文为 63 行。本轮以分段 `sed` 和 `grep -nE` 做本地设计审查。全仓关闭 SQL 唯一性、三库行为与 `markercheck` 实测仍属于实施验收。