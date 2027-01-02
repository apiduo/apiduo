NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 争议关闭归档 | 通过 | C-1 定义唯一关闭 SQL，C-6 首次零额先初始化 `open/pending` 再关单，成立裁定先在内存计算再择一落盘，C-5 归零前只写退款字段、资金桶与分录。 |
| 2. H 主序列与登记复核 | 部分通过 | 常规结算的单次读钟与 `settled_at` 已对齐，登记也已改为先锁订单、再锁闭包 grants、最后复核分类，但解冻仍有较窄判据，补锁 worker 仍有分类前更新阶段和新增锁量漏验到期的执行文字。 |
| 3. 同批损坏停机与运维重启 | 部分通过 | 步骤 c 已明确保留同轮 JSON 与状态并在 `w1_stopped` 跳过导入器，但 §12 漏了完成凭据和活动指针，§9 的期初分录只能随现存 grant 查找，W2 开闸也仍使用较窄的核验范围。 |
| 4. 支付回调原始输入校验 | 通过 | §7.3-B 第 1、3、4 步按 64／64／128 字节校验原始商户订单号、`pid` 和平台交易号，平台交易号原值贯穿锁内外查重与落库，未发现要求修剪这三个回调键的相反条款。 |
| 5. 第 14 轮四项文案 | 通过 | `lease_owner` 只剩一个默认值，MFA 使用完整本站 scope，§13 已写明 184B／190B，三个上游文件路径均已补全。 |
| 6. 全文自洽与门禁 | 部分通过 | 标题未见重复，表格列数一致，比例退款纯二分、33＋67 分零尾差、MFA 先验 scope 再 CAS、登出验 secret 和预算口径均保留，但下列执行合同仍冲突。 |

### P1 · 解冻仍可绕过仅由 `hold_ids` 命中的未结修复

**§5.1 步骤 3、终结调用摘要第 381、387 行，§5.3 第 486 行，§7.3-C-1 第 636 行。** 第 381 行要求共用 `isGrantOrHoldUnderOpenRepairTx`，三种命中任一即分流。第 636 行却指定 `isGrantUnderOpenRepairTx`，只查台账 `grant_ids` 与物化标志，第 486 行又复述了这套窄条件。若未结台账只经关联 hold 命中，且修复 worker 尚未物化 `repair_pending`，解冻可先于修复提交，随后 §5.2 的预扣可再次使用该 grant。第 387 行还把命中已有修复与新发现守恒损坏一并交给登记入口，与第 381 行的分流相反。

**替换 C-1 解冻段及 §5.3 第 486 行的内联判据。**

> `maybeReleaseReserveBlockTx` 在持有目标 grants 锁时复核以下条件。有关联订单时，先持有订单锁并确认 `active_refund_op_id IS NULL` 且 `dispute_status != 'open'`。对目标 grants 与普通查询所得的相关 holds，调用 §5.1 步骤 3 的同一个 `isGrantOrHoldUnderOpenRepairTx`。未结台账的 `hold_ids` 命中相关 hold、`grant_ids` 与目标闭包 grant 相交、相关 hold 的 `repair_pending=true`，任一命中均保留 `reserve_blocked=true`。全部条件满足才绑定 `false` 解冻。修复 worker 在同一事务写入完成分录、清理对应物化标志后调用该函数，并重新检查其它未结修复。需要订单锁而当前只持有 grant 锁时，结束当前事务后按 `orders → grants` 重开事务复核。

**替换第 387 行中步骤 3 的分流句。**

> 步骤 3 返回 `ErrHoldInRepair` 时回滚并等待已有修复。返回 `ErrLedgerOwnershipCorrupt` 时，待当前事务完全结束后调用 `registerLedgerRepairTx`。闭包越界单独回滚并带新种子重发现。

### P1 · 补锁 worker 的阶段更新与新增 V 资格仍有两套执行文字

**§5.3 第 489 行，§7.3-C-1 第 631 行，C-3 第 653、663 行附近，C-6 第 755、757、768、770 行。** 第 755 行先指示把 `lock_phase` 更新为 `pending`，第 757 行又要求在任何订单争议状态写入前完成分类，并在调用分类器前写“先固定本轮 `nowDB`”。登记函数的锁序已经修正，冲突发生在普通补锁 worker。另一个可直接影响资金桶的差异是，第 770 行给出的新增锁量 SQL 只有 `status='active'` 和余额谓词，缺少分类器返回的 `nowDB` 到期条件。若 `expires_at <= nowDB` 而 `status` 尚为 `active`，这条 SQL 仍可把过期额度计入争议覆盖。

**替换 C-6 补锁步骤 2–4，并用同一条款替换 C-1、§5.3 的恢复摘要。**

> 在已锁订单和全部闭包 grants、且已确认闭包无越界的前提下，若当前为 `repair_wait`，先检查全部 `repair_ids` 是否已有 `ledger_repair_done`，有任一未完成则回滚等待。全部完成时只在内存记录本轮可恢复，暂不更新订单。若 `needs_manual_recovery=true`，只读退出。随后调用 `classifyGrantsHStatusTx`。阶段 A 返回 `Repairing` 或 `Corrupt` 时返回 `nowDB=0`，阶段 B 由分类器读取一次 `DBRealtimeClockUnix(tx)` 并随分类结果返回。`Corrupt` 回滚后独立登记，`Repairing` 回滚后按 `orders → grants` 复核并合入全部覆盖该争议的未结 `repair_id`，`ExpiredDue` 回滚后走独立清扫，`ActiveHold` 回滚等待。仅 `Clean` 继续计算与写入，复用分类器返回的 `nowDB`。恢复阶段和指标随本轮最终订单 UPDATE 一起写入。若本轮归零，则直接由 `closeOpenDisputeTx` 完成唯一一次争议 UPDATE。

**替换第 768 行的 `planAdd` 试算口径及第 770 行的新增锁量条款。**

> `planAdd` 与实际新增 V 分配使用同一资格谓词。候选 grant 必须属于该订单可补锁集合，且 `status='active'`、`expires_at IS NULL OR expires_at > nowDB`、`T-U-H-V > 0`，其中 `nowDB` 复用分类器返回值。按 `id ASC` 分配 `added_i > 0`，条件 UPDATE 复核相同状态与到期谓词，并要求 `T-U-H-V >= added_i`。每行 `RowsAffected == 1` 才写对应 `refund_lock` 分录，否则整笔回滚。已有实持 V 的释放仍按原持有归属和释放条件执行。

### P1 · 同批停机缺少可独立定位的期初证据，W2 开闸使用较窄核验

**§9 第 4 条第 925–928 行，§10.2 第 973 行，§12 第 1026 行。** §9 已写出完整的停机信号列表，但期初分录的实际键是 `initial_grant:<新grantID>`，停机检查只找“归属这些 grant”的分录。如果本批 grant 行已缺失，且只残留一条期初分录，现有合同无法按批次找到它。五要素的逐行字段也未明确要求本轮 grant 的 `status` 与预期 `'active'` 相等。与此同时，W2 条款只核对 `active` 导入行，不核两类分录的完整键集合与内容。对零行站，额外的同批非 active 行可被开闸查询过滤掉。§12 的“已有同批行或说明分录”也确实漏了只有 `completed` 凭据或只有活动指针的损坏场景。

**替换 §9 第 4 条步骤 1–2，并在步骤 4 使用同一套导入期初键。**

> 1. 在已锁 `studio_sites` 行上执行五要素只读核验。① `current_batch.status='completed'`。② 当前批次 ID 与源哈希均匹配。③ `active_import_batch_id` 指向本批。④ 按批次 ID 读取所有状态的 grants，与源白名单逐个源行核对 `legacy_uid`、站点、用户、量纲、池、四桶、新手礼键及预期 `status='active'`，并核对行数和分组汇总。独立按批次读取 `initial_grant` 和 `migrate_snapshot` 两类分录，两类键集合各自与预期完全相等，并逐条核对归属、基线或审计内容及零 delta。导入期初分录使用可从 `site_key`、`import_batch_id`、源 grant ID 直接推导的批次键 `initial_grant:<site_key>:<import_batch_id>:<源grantID>`，业务归属继续记录在 `grant_id` 和 `ref_id`。⑤ 任一侧零行，要求双方均为零、`grant_count=0` 且 `zero_row_proof=true`，并仍核对两类分录。五项全部通过才只读返回 0 新增。
> 2. 第 1 步未通过时，只要存在本轮 `completed` 凭据、指向本轮的活动指针、任意状态的同 ID grant、任一本轮期初分录或历史说明分录，立即回滚并返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`，保留全部证据。两类分录均独立按批次键查询，即使 grant 已缺失也须命中。只有批次 ID、源哈希匹配的 `in_progress` 且上述证据均不存在，才允许继续撤旧插新。

**替换 §10.2 W2 第 973 行。**

> 在已锁 `apiduo_site_profiles → studio_sites` 的开闸事务内，调用 §9 第 4 条步骤 1 的同一只读核验函数，以接管证明绑定的批次 ID、源哈希和快照预期数据复核五要素，包含全部状态的 grants、两类分录及零行条件。另确认不存在其它 `active` 导入批次。任一检查失败返回 409 并保留现场。步骤 c 的 `w1_stopped` 幂等核验也复用该只读函数。

**替换 §12 第 1026 行中从“五要素全核”到“撤其它零消耗旧批”之间的停机摘要。**

> 五要素未全通过时，只要存在本轮 `completed` 凭据、指向本轮的 `active_import_batch_id`、任意状态的同 ID grant、本轮期初分录或本轮说明分录，即回滚并返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT` 停机。零行完成凭据损坏同样停机。只有批次 ID 与源哈希匹配、且无上述任何证据的 `in_progress` 才继续撤其它零消耗旧批。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §10.2 步骤 c，第 957 行 | `（幂等切 nginx 与验证后步骤 f CAS 若已是` `w1_stopped` `则由步骤 f 自身幂等判定跳过——步骤 f CAS 要求` `cutover_mode='legacy_node'` `，若已是` `w1_stopped` `则核验` `cutover_proof_hash` `匹配后幂等通过，不报错）` | `（幂等切 nginx 并完成公网验证后进入步骤 f。若已是` `w1_stopped` `，步骤 c 核验证明与账本后直接退出，不再进入步骤 f。步骤 f 的前置状态必须为` `legacy_node` `，只执行一次 CAS，` `RowsAffected != 1` `一律回滚报错。）` |
| §4.2 第 272 行 | `{external_dispute_id, registration_request_sha256, registration_receipt, channel_net_fen, result, result_payload, closed_at, resolution_receipts}` | `{external_dispute_id, registration_request_sha256, registration_receipt, channel_net_fen, result, result_payload, recovered_amount_by_unit, closed_at, resolution_receipts}` |
| §5.3 第 470 行 | 从 `（` `18 + 39 = 57` `字符 ≤190——` 到 `精确值 59 ≤190）` 的整段长度说明 | `（前缀` `ledger_repair_open:` `长 19 字符，` `repair_id` `长 39 字符，合计 58 字符 ≤190）` |
| §5.3 修复完成分录，第 485 行 | `前缀` `'ledger_repair_done:'` `长 19 + 39 =` `58 字符 ≤190` | `前缀` `'ledger_repair_done:'` `长 19 字符，` `repair_id` `长 39 字符，合计 58 字符 ≤190` |

步骤 c 与 f 的重复幂等描述单独属于文案歧义。步骤 c 已负责识别 `w1_stopped` 并退出，步骤 f 的一次 CAS 与失败回滚规则可以保留。

`wc -l` 确认 v15 为 1044 行、第 14 轮原文为 72 行。本轮以本地 `sed` 和 `grep -nE` 核查设计合同，未执行实现层全仓 SQL 断言、数据库矩阵或 `markercheck`。