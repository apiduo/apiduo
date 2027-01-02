NO-GO

| 核查项 | 状态 | 一句话依据 |
|---|---|---|
| 1. 争议诊断重放与裁定指标 | 部分通过 | 成立裁定的候选隔离、七项诊断重放、`newLockSeq` 和同事务回执已闭环，但其他关闭及 V 移交路径仍可留下与实持 V 不符的正式覆盖快照。 |
| 2. 退款执行合同 | 部分通过 | 账户冻结、机构证据、四项可锁资格、累计差值与金额封顶均已写入，但 C-3 给出的授权数量闭式公式与同段二分规则冲突，照公式执行会让文档自己的 33 分用例失败。 |
| 3. H 闭包与统一分类 | 部分通过 | §5.1 已给出锁后完整不动点，取消也已拆成两条路径，但 §5.2、§5.3 仍有旧顺序，事务 B 可在权威分类前无限跳过异常，修复登记还隐含逆序拿 hold 写锁。 |
| 4. 正常接管与五要素重放 | 部分通过 | 步骤 c/f 已收敛为单一导入器和一次 CAS，§10.3 的崩溃措辞也已修正，但 §9 的分录核验只检查存在，零行批次凭据损坏时仍缺明确的停机分支。 |
| 5. 工作台 flow 加锁与合并预算 | 部分通过 | 普通读验完整 scope 后再执行 CAS、自有绑定先验用途及原生因子前拦截均已落实，§3.1 标题仍与正文的上游改动清单冲突。 |
| 6. 物理键与派生键列宽 | 部分通过 | `trade_no`、`ref_id`、160B 渠道复合索引、TEXT 默认值及 73 字符派生键均已对齐，但 `studio_sites.site_key` 实际仍是 `asciiKey(64)`，部分机器列仍是普通 `varchar`，外部键比较还有跨库尾空格差异。 |

以下行号均指 [v13 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。本轮通读 v13 全部 1043 行及第 12 轮审查原文，结论基于设计合同。未执行数据库矩阵或 `markercheck`。

### 1. 实持 V 与正式覆盖指标还有两条旁路

**P1 · §7.3-C-1/C-5/C-6，第 627、699、704、756、794、798 行。** 第 798 行已让成立裁定清单与 `covered_qty_by_unit={}` 同写。第 627 行的通用关闭合同只清 `dispute_locked_grants_json`，所以撤销、现金退款抵扣归零或 worker 归零仍可保留旧覆盖量。第 704 行移交退款 V 只合并实持清单，若争议处于 `repair_wait`，旧覆盖量会持续到所有关联修复结束。

**用下段替换 C-1 的统一原子归档条款，并用第二段替换 C-5 的 open 争议移交条款。**

> 所有关闭分支在处理完实持 V 后，同事务追加完整争议历史（含争议号、原登记摘要及回执、最终净额、关闭结果及明细、关闭时间和全部裁定回执）。同一次订单更新写关闭状态、`lock_phase='closed'`、`dispute_external_id=NULL`、`dispute_locked_grants_json=[]`、`covered_qty_by_unit={}`、`remaining_shortfall_by_unit={}` 与 `unallocated_fen=0`。归档保留关闭前累计核销量及本轮回执，归档完成后清空当前 `resolution_receipts`。更新须匹配原 open 争议，分录、资金动作与更新一起提交。
>
> 失败退款遇 open 争议时，按 `grant_id` 合并 `savedLockedGrants` 与现有争议实持清单，保留各行 `unit_code`，并从合并结果按量纲重新汇总 `covered_qty_by_unit`，与实持清单在同一次订单更新写入。V 桶原值保留且不增加 U，同事务写 `refund_to_dispute:<opID>` 零 delta 分录。原阶段为 `repair_wait` 时保留阶段和全部 `repair_ids`，记录 `transferred_pending_recompute=true`。其余情况置 `pending`。目标缺口由补锁 worker 按最新净额和累计核销量重新评估。

### 2. 比例退款的数量上限公式算错边界

**P1 · §7.3-C-3，第 661–667 行，及 §10.3 第 993 行。** 第 663 行称 `floor((授权额+F(qConfirmed))*S_total/AmountFen)-qConfirmed` 能取最大合法数量。用正文的 100 分、3 单位，首笔授权 33 分时该式给出 0，但 `F(1)=33`，合法上限为 1。照闭式公式实现会进入 `PRECHECK_AMOUNT_INVALID`，而照同段二分规则实现会成功。

**整段替换第 663 行。**

> 比例退款先计算 `Qremain = S_total - qConfirmed` 与 `cashCap = min(refund_authorized_max_fen, order.AmountFen - priorRefundedFen)`。使用整数精确运算，在 `[0, Qremain]` 上二分求满足 `F(qConfirmed+q)-F(qConfirmed) <= cashCap` 的最大 `qCap`。按 `grant_id ASC` 从冻结且合格的 grants 中，最多分配 `qCap` 单位，实际分配量为 `Qlock = Σv_i`。重算 `actual_refund_fen = F(qConfirmed+Qlock)-F(qConfirmed)`，令 `coverage_fen = actual_refund_fen`，并验证 `qConfirmed+Qlock <= S_total`、`Qlock > 0` 和 `0 < actual_refund_fen <= cashCap`。成功进入 `refund_pending` 时持久化 `locked_total_qty=Qlock`。验收固定使用 100 分、3 单位订单，先授权 33 分再授权 67 分，依次核销 1、2 单位并累计实退 100 分。

### 3. H 核验和修复登记仍有可执行的冲突路径

**P1 · §4.3 第 318–319 行，§5.1 第 379–384 行，§5.2 第 403–407 行，§5.3 第 450、453–454、461–464 行。** §5.1 要求完整不动点和守恒校验通过后读钟。§5.2 第 404 行仍用「在本 grant 有剩余或应有 allocation」重建 `H_check`。§5.3 第 462 行复核集合后立即读钟，第 463 行才核验双侧及守恒，第 450 行还把「归属不一致」和闭包越界一并送去重发现。照这些分支实现，真实损坏可反复重试，部分截止路径也可提前读钟。

**以以下两段替换上述位置各自的简化核验与读钟顺序，保留各业务原有的终态 CAS 和结果处理。**

> `CommitDelivery`、`CaptureTx`、`ReleaseTx`、`AbortHoldOrBatchWithClosure` 及到期清扫共用 §5.1 的锁齐、权威核验与读钟入口。先按 `writeBatchIDs → writeHoldIDs → closureGrantIDs → 本次 allocations → 本次 assets` 锁齐，其中只写 hold 加行锁，全部闭包 grants 按主键升序加锁。锁齐后从当前目标 hold 与 grant 种子用普通查询重求完整 `H_check_live`、`G_closure_live` 不动点，并核对待写集合和 fence。新增越界键导致回滚，带新增种子重新预发现。集合合法后，逐对核验双侧键、预扣面值、逐行非负及每个闭包 grant 的 `H==Σrem`。归属或守恒异常返回独立修复信号。全部通过才读一次 `DBRealtimeClockUnix(tx)`，随后在同一事务按业务截止条件裁决和写入。
>
> 只设取消标志的路径独立执行，按序锁目标 batch 和关联 hold，复核仍为运行态后读实时钟。CAS 四占位依次绑定 `true, cancelDeadline, batchID, false`。若锁内状态要求立即释放，回滚并从 `AbortHoldOrBatchWithClosure` 进入完整核验流程。发布需在全部适用截止前通过，清扫需达到硬截止，或在取消标志为真且取消截止有效时达到取消截止。

**P1 · §5.3 第 465–468 行、§7.3-C-3 第 644–658 行、C-6 第 741–754 行。** C-3 无锁预检可因任意未到期 reserved hold 直接跳过，绕过第 652 行的守恒分类。若某个未到期 hold 的 allocation 已损坏，该异常可长期进不了修复。五类定义也允许 `Corrupt` 与 `Repairing` 同时命中。另一个直接冲突在第 658 行及第 468 行：规定新事务先锁 `orders → grants`，又要求在同一事务写 `hold.repair_pending`，该 UPDATE 会实际申请更早层级的 hold 写锁。

**以以下合同替换 C-3 的无锁预检和五分类分流、C-6 的对应分流，以及 §5.3 的退款/争议登记入口。§12/§13 对登记入口使用相同表述。**

> 退款事务 B 与争议补锁的锁外扫描只发现候选和闭包种子。两条路径均在订单锁及按升序获取的闭包 grants 锁内，以普通查询重求当前关联集合并核验双侧清单及 H 守恒。闭包越界先回滚重发现。`classifyGrantsHStatusTx` 按以下优先级只返回一类：命中关联未结修复为 `Repairing`，否则清单或守恒异常为 `Corrupt`，否则存在已到有效截止的合法 reserved hold 为 `ExpiredDue`，否则存在合法 reserved hold 为 `ActiveHold`，其余为 `Clean`。固定本轮数据库时钟，取消截止仅在 `cancel_requested=true` 且 `cancel_deadline>0` 时有效。
>
> 仅 `Clean` 进入任何 V 写入分支。其余先退出原事务，`Repairing` 等修复，`ExpiredDue` 交独立清扫，`ActiveHold` 等下一轮，`Corrupt` 直接交独立登记。登记事务先锁订单复核操作归属，再锁闭包 grants，重跑同一个分类器。复核仍为 `Corrupt` 时才登记或复用 `ledger_repair_open`，记录受影响 grants 和可识别的异常 `hold_ids`，冻结受影响 grants 并更新订单修复等待字段。该事务的写集合为订单、grants 和修复台账。常规终结、发布及清扫在 grant 锁内遇到指向目标 hold 的未结台账时交修复 worker。修复 worker 如需标记或收口既有 hold，须另开事务按 `orders → batches → holds → grants → allocations/assets` 顺序拿齐所需锁后执行。无 hold 的孤儿 H 由同一台账入口处理。

### 4. 同批重放仍可能把损坏的完成凭据当作新批次

**P1 · §9 第 4 条，第 926–930 行。** 第 926 行对期初及说明分录只要求「完整存在且无缺失」，未要求核对内容与排除多余分录。第 927 行的停机条件又依赖实际存在同批行或分录。一个合法零行批次可以两者都没有。如果其 `completed` 记录仍在，但 `zero_row_proof` 或活动指针损坏，第 1 步失败，第 2 步可穿透，随后用同一 ID 重写完成证据。§10.2 的步骤 c/f 本身已对齐。

**整块替换第 926–927 行。**

> 1. 对任一声称已提交的本轮批次，在持有 `studio_sites` 行锁时核验五要素：`current_batch.status='completed'`，批次 ID 与源哈希匹配，`active_import_batch_id` 指向本批，DB 本批全量行集合与源白名单在行数、逐行值及分组汇总上相同，且期初与说明分录的键集合和内容均与按源快照算出的预期相同。期初分录逐条校验 grant 归属、基线四元组及零 delta，说明分录逐条校验批次、源行归属、审计内容及零 delta。DB 或源任一侧为零行时，另要求双方均为零、`grant_count=0` 且 `zero_row_proof=true`。全部通过才提交只读事务并返回 0 新增。
> 2. 核验未通过时，只要存在本轮 `completed` 状态、本轮活动批次指针、任意同批 grant（含 `superseded`）、期初分录或说明分录，就回滚并返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`，保留证据。只有本轮持久凭据仍为匹配的 `in_progress` 且无任何本轮账本副作用时，才继续撤旧和插新。

### 5. MFA 合并预算有一处标题冲突

**P2 · §3.1 第 133、182–188 行，§10.3 第 989 行。** 第 133 行写「上游 `login_verification.go` 与 `auth_flow.go` 零改动」，省略目录后会把同名 service 文件也纳入零改动。正文的前置拦截、兜底及预算执行口径本身一致。

**整行替换第 133 行。**

> 4. **工作台密码登录与 MFA 签发出口**：工作台签发由自有 service/model 文件实现。原生 MFA 的改动集中于 `service/login_verification.go`，在 `RequireLoginVerification` 新增 1 个 `studio-flow-guard` 块，在 `CompleteLoginVerification` 既有块加 1 行兜底，保留 `StartLoginVerification`。`controller/login_verification.go`、`model/login_verification.go` 和 `model/auth_flow.go` 零改动。原生会话隔离的 2 个块及预算实测按本节第 2 点执行。

### 6. 机器键的物理定义仍未统一

**P1 · §4.1 第 236–237 行、§4.2 第 245、276–277、283–294 行、§5.2 第 390 行及 §12 第 1023 行。** 物理定义写 `studio_sites.site_key asciiKey(64)`，总表写 48B。`model_key`、`lease_owner` 仍是普通 `varchar`。另外，现有入口接受以空格结尾的幂等键，MySQL `ascii_bin` 的 `VARCHAR` 比较会忽略尾部空格，PG/SQLite 则可保留区别。因此即使索引全部低于 767B，同一对输入在三库仍可能得到不同的唯一性结果。

**以以下条款替换机器键类型与入口规则，并同步物理表、索引总表和 §10.3 的验收。**

> `studio_sites.site_key` 定义为 `asciiKey(48) PK`，单列主键宽 48B。`studio_orders.trade_no` 保持 `asciiKey(64)` 唯一键，`studio_ledger_entries.ref_id` 保持 `asciiKey(128)`。规范化内部 `studio_jobs.model_key` 使用 `asciiKey(128)`，调度器生成的 `studio_job_batches.lease_owner` 使用 `asciiKey(64)`。面向供应商透传的原始 `model` 字符串仍按原协议存储，不承担内部机器键的唯一性。索引总表按实际 DDL 核算，`uq_so_channel_trade = 32+128=160B`，最大单列 190B，最大复合索引 184B。所有 TEXT/MEDIUMTEXT 列省略 DDL 默认值。
>
> `asciiKey` 的非空业务输入统一校验字段长度、可打印 ASCII 及无首尾 ASCII 空格，拒绝非法形式，不修剪后接受。只有字段合同明确声明的空串占位可以写空串。外部 `idem_key` 长度为 1–128，批次 hold 键保持 `'job_hold:' + hex(sha256(canonicalJSON({job_id,batch_index})))`，固定 73 字符。三库验收覆盖大小写不同的键可独立存储、尾空格输入在入口被拒绝，以及 128 字符外部键在多批次重放时复用原 job 和 holds。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §9 第 930 行 | `进程在 COMMIT 前崩溃则 DB 全无本轮痕迹，重试干净插入` | `进程在 COMMIT 前崩溃则 DB 保留先前提交的本轮 in_progress 凭据，无本轮账本与 completed 记录，重试干净插入` |
| §7.3-C-4 第 671 行 | `全部 8 个机构核验字段` | `全部 9 个凭证核验字段` |
| §12 第 1023 行 | `索引实测最大复合字节 184B、最大单列 190B` | `按列宽核算最大复合索引 184B、最大单列索引 190B` |