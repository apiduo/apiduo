NO-GO

| 核查项 | 状态 | 一句话依据 |
|---|---|---|
| 1. 实持 V 与正式覆盖指标 | 部分通过 | C-5 移交和补锁 worker 已同步写实持清单与覆盖量，但 C-6 首次登记净额归零仍直接追加关闭历史，成立裁定也仍可在判定关单前先清实持清单。 |
| 2. 比例退款纯二分 | 通过 | 未发现 `qMaxByAuth` 残留，C-3 的二分、实际锁量重算、金额门槛和 33＋67 分用例与 C-5 的历史数量、禁混模式和部分退款状态一致。 |
| 3. H 核验与修复锁序 | 部分通过 | 五分类优先级及登记写集合已修正，但常规结算仍可跳过统一读钟，登记正文仍要求在锁 grants 前复核分类，两处还保留与统一修复分流冲突的执行指令。 |
| 4. 同批重放与损坏停机 | 部分通过 | §9 已要求全量 grant 与两类分录精确比对，但 §10.2 步骤 c 的重启入口没有明确禁止把同轮 `completed` 重置为 `in_progress`，§12 的停机摘要也漏掉无账本行的凭据损坏。 |
| 5. MFA 合并预算与锁序 | 通过 | §1.2 和 §3.1 第 4 点已区分同名 service、model、controller 文件，工作台 flow 仍先普通读核完整本站 scope 再 CAS，登出仍通过 `RevokeUserSessionByRefreshHash` 验证 secret。 |
| 6. 机器键与跨库尾空格 | 部分通过 | 指定物理列、160B／184B／190B 核算和外部 `idem_key` 正则均已对齐，但支付回调仍明确修剪外部交易号后入库，违反 §4.1 和 §10.3 的入口拒绝合同。 |

### 1. P1 · 关闭归档仍有旁路

**§7.3-C-1 第 627 行，C-6 第 737 行及第 795–804 行。** C-1 规定“所有关闭路径只调它”，并要求 `WHERE id=? AND dispute_status='open'`、`RowsAffected == 1`。首次登记的零净额分支却写“不开 open 争议”并“直接追加一条完整关闭归档项”。成立裁定也先指示“把 `dispute_locked_grants_json` 清空为 `[]`”，随后才判断是否关闭。按字面实现，前者绕过统一归档，后者允许另发一次清单 UPDATE。C-5 现金退款归零、撤销裁定和 worker 归零已经引用 C-1。

**替换 C-1 的统一归档条款：**

> **关闭 open 争议的唯一入口。** 调用方持有订单行及本次资金动作涉及的 grants 锁，先在同一事务完成实持 V 的核销或释放及对应分录。在内存中构造 `dispute_history_json` 归档项，保存争议号、登记摘要及原始回执、最终净额、关闭结果及明细、本轮核销后最终 `recovered_amount_by_unit`、关闭时间和全部 `resolution_receipts`，其中包含本轮新回执。执行一次订单 `UPDATE ... WHERE id=? AND dispute_status='open'`，要求 `RowsAffected == 1`。该 UPDATE 同时写入归档、最终净额、关闭状态、`lock_phase='closed'`、`dispute_external_id=NULL`、`dispute_locked_grants_json=[]`、`covered_qty_by_unit={}`、`remaining_shortfall_by_unit={}`、`unallocated_fen=0` 和当前 `resolution_receipts={}`。资金动作、分录和订单 UPDATE 一起提交，任一步失败则整笔回滚。

**替换 C-6 首次登记的 `uncoveredFen == 0` 分支：**

> `uncoveredFen == 0` 时，在当前订单锁和同一登记事务内初始化本次争议为 `open`，写入争议号、最终净额、首次登记原始回执、空实持清单及初始指标。该中间状态不单独提交。随后直接调用 C-1 统一归档入口关闭为 `closed_refunded`，以空累计核销量和空裁定回执完成归档。本分支不改任何 V 桶。复核 `maybeReleaseReserveBlockTx` 后提交并返回原始 `regReceipt`。

**替换 C-6 成立裁定可执行分支中从写正式净额到关闭／保持 open 的持久化指令，保留原逐 grant 核销与解锁公式：**

> 可执行分支在内存中准备新净额、本轮结果和回执。候选净额经抵扣归零时，释放全部实持 V 并写解锁分录，随后由 C-1 单次 UPDATE 写入最终净额和归档并关闭为 `closed_refunded`。候选净额仍为正时，执行本轮逐 grant 核销与多锁释放，在内存中计算 `recoveredQtyAfter`、`remainingQtyAfter`、`candidateUncoveredFenAfter` 和本轮回执。逐量纲剩余量全为零且剩余分值为零时，只调用 C-1 单次 UPDATE 关闭为 `closed_recovered`。仍有缺口时，保持 `open`，在同一次订单 UPDATE 写入新净额、累计核销量、`dispute_locked_grants_json=[]`、`covered_qty_by_unit={}`、实际剩余缺口、阶段及本轮回执。有可补锁余额置 `pending`，否则置 `locked` 并设 `manual_collection_hint=true`，保持后续自动补锁资格。未关闭分支追加本轮缺口审计分录。各分支均在同一事务复核 `maybeReleaseReserveBlockTx` 后提交。

### 2. P1 · H 主序列与登记复核仍有执行冲突

**§5.1 统一序列步骤 3–4、§5.2 第 399–405 行、§5.3 第 457–465 行、§7.3-C-3 第 645、655 行。** §5.2 先处理修复标志，随后才重求闭包，还称常规结算“无需到期判定故不读实时钟”，与 §5.1、§10.3、§12 和 §13 的单一序列冲突。清扫初筛只列台账 `hold_ids`，锁内也只明写核对未结台账，漏掉物化标志及仅从 `grant_ids` 覆盖的情形。登记步骤①要求重跑分类器并“固定本轮新读时钟”，步骤②才锁 grants。C-3 第 655 行仍允许“调用方在事务开始时”读钟，第 645 行还允许在锁外快速跳过。

**替换 §5.1 步骤 3–4，并用同一条引用替换 §5.2 锁后核验段和 §5.3 清扫锁后复核段：**

> **步骤 3。** 锁齐后，先由步骤 1–2 重求 `H_check_live`、`G_closure_live`，核对待写集合与 fence。越界或待写集合、fence 变化时回滚，带新增种子重发现。闭包合法后，用统一修复判据检查相关 hold 或闭包 grant 是否被未结 `ledger_repair_open` 的 `hold_ids` 或 `grant_ids` 覆盖，或关联 hold 的 `repair_pending=true`。命中返回 `ErrHoldInRepair`，回滚后等待已有修复。其余逐对核对双侧清单、原始 `reserved`、逐行非负和每个闭包 grant 的 `H==Σrem`。异常返回 `ErrLedgerOwnershipCorrupt`，回滚后走独立登记事务。
>
> **步骤 4。** 步骤 1–3 全部通过后，由事务所有者调用一次 `DBRealtimeClockUnix(tx)`。发布和清扫用同一个 `nowDB` 判断各自适用截止，常规 Capture/Release 用它写终态时间，且无需满足到期条件。`CommitDelivery`、`AbortHoldOrBatchWithClosure`、立即释放取消和清扫均调用该入口。已完成主序列的调用方把已锁行、已核验结果和 `nowDB` 交给 `settleHoldRowsLocked`，后者仅计算并写已锁行。清扫候选初筛与 `maybeReleaseReserveBlockTx` 复用上述修复覆盖判据，锁内仍重新核验。

**替换 §5.3 登记步骤①–③：**

> ① 在独立事务中，涉及订单时先按 ID 升序锁订单，复核退款活动操作号或当前 open 争议号。业务已变化则退出。② 按 ID 升序锁齐受影响的完整闭包 grants。用普通查询重求闭包，越界时回滚并带新增种子重新发现。③ 闭包合法后，在全部 grants 锁保护下运行同一 `classifyGrantsHStatusTx`。仅 `HStatusCorrupt` 继续登记步骤④。`HStatusRepairing` 复用已有修复，争议须在同一组已锁行上将全部覆盖该争议的未结 `repair_id` 去重并入 `repair_wait`。无订单清扫使用相同的锁后复核和分流。登记写集合只含 `orders → grants → ledger`。修复 worker 在完整单调锁序中负责物化 hold 标志及结案。

**将 C-3 第 645、655 行中关于锁外裁决和读钟的规定替换为：**

> 锁外仅发现订单目标 grant、关联 hold 及闭包种子。事务 B 和争议补锁在锁齐 `orders → closureGrants` 并确认闭包合法后调用 `classifyGrantsHStatusTx`。分类器按 `Repairing → Corrupt → ExpiredDue → ActiveHold → Clean` 返回唯一类别。前两类返回 `nowDB=0`，全程不读钟。静态归属核验通过后，由分类器独自读取一次 `DBRealtimeClockUnix(tx)`，并把该值随结果返回。只有 `Clean` 可以继续写 V，后续所有资格查询和 UPDATE 的 `expires_at` 条件复用该值。其余类别先回滚原事务，再执行对应的修复等待、独立清扫、等待下一轮或直接登记。

### 3. P1 · 同批损坏停机须覆盖运维重启入口

**§9 第 4 条导入事务步骤 1–2，§10.2 第 1 步 c/f，§12 第 1025 行。** §9 已把 `completed` 和活动指针本身列为停机信号。步骤 c 却先指示“提交 `current_batch = {... status:'in_progress'}`”，然后才进入导入器，仅明确重试复用 ID。若脚本原样重写同轮状态，合法的 `completed` 重放也会被活动指针拦成事故，原完成凭据已在进入守卫前被覆盖。§12 又将停机条件缩成“已有同批行或说明分录”，漏掉了零行案例。步骤 f 的一次 CAS 与保留现有 JSON 合同已对齐。

**整块替换 §10.2 步骤 c，并以同一合同替换 §12 第 1025 行的导入事务顺序摘要：**

> c. 持站点排他 `flock`，先锁 `studio_sites` 并读取数据库中的 `current_batch` 与 `active_import_batch_id`。同一停源周期重启时，复用数据库中的批次 ID，保留原 JSON 和状态，直接交给 §9 第 4 条的单一导入器核验。只有确认开启新的独立接管周期，并通过合法前驱及上一轮处置核验后，才在独立短事务中分配新 ID 并首次提交 `in_progress`。导入器先做五要素只读重放核验，包括全量 grants 和两类分录的键集合及逐条内容。未通过时，只要存在本轮 `completed`、指向本轮的活动指针、任意同 ID grant 或本轮期初／说明分录，即回滚并返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`，保留证据。只有匹配的纯净 `in_progress` 才可撤旧插新。账本、分录、`active_import_batch_id` 与 `completed` 在导入事务中一起提交。COMMIT 前崩溃保留已提交的 `in_progress`，无本轮账本或 `completed`。COMMIT 后重启按五要素核验返回 0 新增。离线副本由 DB 重建。步骤 f 继续使用唯一一次接管 CAS，并保留导入凭据。

### 4. P1 · 支付回调仍修剪 `asciiKey` 外部输入

**§4.1 第 236 行，§7.3-B 第 591、594 行，§4.2 第 269–272 行。** §4.1 明确“拒绝而非修剪后写入”，回调却用 `strings.TrimSpace(params["trade_no"])` 生成 `verifiedChannelTxn`，再写入 `channel_trade_no` 并参与全局唯一性判定。原始非空 `out_trade_no` 也只要求按值查询，带尾空格的查询值在 MySQL 与 PG/SQLite 可命中不同结果。

**分别替换 §7.3-B 验签与核对顺序第 1、4 步：**

> 1. 要求 `isEpayWebhookEnabled()`。用 `ValidateASCIIKeyInput` 对原始 `params["out_trade_no"]` 校验非空、可打印 ASCII、长度不超过 64 且无首尾 ASCII 空格。校验失败返回纯文本 `"fail"`。通过后用原始值只读查询 `studio_orders.trade_no`，无匹配返回 `"fail"`。
>
> 4. 验签及金额核对通过后，用 `ValidateASCIIKeyInput` 对原始 `params["trade_no"]` 校验非空、可打印 ASCII、长度不超过 128 且无首尾 ASCII 空格。校验失败返回 `"fail"`。通过后以原始值作为 `verifiedChannelTxn`，供锁外查重、锁内查重和 `channel_trade_no` 持久化统一使用。`paidFen` 为验签后核定的精确分值。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §4.2 第 277 行 | <code>空串占位仅在未领取时合法） default &#96;''&#96;、&#96;lease_until&#96;</code> | <code>空串占位仅在未领取时合法）、&#96;lease_until&#96;</code> |
| §10.3 第 989 行 | `核对` <code>&#96;payload.login_method&#96;</code> `为` <code>&#96;"st:"&#96;</code> | `核对` <code>&#96;payload.login_method == "st:"+siteKey&#96;</code> |
| §13 第 1032 行 | `按列宽核算最大复合索引 184B < 767B` | `按列宽核算最大复合索引 184B、最大单列索引 190B，均 < 767B` |
| §13 第 1033 行 | <code>&#96;model/login_verification.go&#96;/&#96;auth_flow.go&#96;/&#96;controller/login_verification.go&#96;</code> | <code>&#96;model/login_verification.go&#96;、&#96;model/auth_flow.go&#96; 与 &#96;controller/login_verification.go&#96;</code> |

`wc -l` 确认 v14 为 1042 行、第 13 轮原文为 82 行。已用分段 `sed` 覆盖全文并用 `grep -nE` 复核关键残留。本轮为设计文档审查，未执行数据库矩阵或 `markercheck`。