NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 争议诊断与候选差额隔离 | 部分通过 | 候选隔离、诊断重试、键长、`newLockSeq` 和 `actualLockedAfter` 已落文，但诊断短路遗漏状态标志，成功裁定清空 V 后也未同步覆盖快照。 |
| 2. 退款授权、机构证据与部分退款 | 部分通过 | Proof 已绑定收款方，未领取退役已统一走 C-5，但出款账户冻结缺失、`v_avail` 仍漏谓词，逐笔取整可使全额退款无法完成。 |
| 3. H 闭包与锁序 | 部分通过 | 常规终结已有不动点预发现和单调锁序，但锁后复核未明确重算完整连通分量，取消和补锁分流仍存在不同执行口径。 |
| 4. 导入完成凭据与撤销 | 部分通过 | §9 已将完成凭据与账本同事务提交，开闸与 W1 恢复也补了核验，但正常接管步骤 c 仍允许文件先行，步骤 f 罗列了两个同前驱 CAS。 |
| 5. 登出、MFA 与认证锁序 | 部分通过 | 登出及原生 MFA 前置拦截基本对齐，但工作台先更新 flow 再验 scope，破坏无环证明依赖的行集隔离，合并预算仍有两套口径。 |
| 6. 三库 DDL 与全篇自洽 | 部分通过 | TEXT 默认值和数据库测试矩阵已修正，但 `asciiKey` 的物理列定义与总规则不一致，且存在未纳入列宽核算的派生键。 |

以下行号均指 [v12 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。裁决基于正文合同。数据库矩阵是设计规定的实施门禁，本轮仅做文档审查。

### 1. 争议诊断重放与裁定指标

**P1 · §7.3-C-6，第 708、757–777 行。** 第 762 行以「四个诊断字段」相同作为只读条件，遗漏第 760 行规定的三项状态标志。第 771 行清空正式 V 清单，第 775 行只更新缺口，导致 `covered_qty_by_unit` 仍可能保留核销前的实持 V。第 767–775 行还切回使用 `uncoveredFen`，而第 757 行只定义了 `candidateUncoveredFen`。新争议初始化也未显式初始化三个正式覆盖指标。

**替换第 708 行初始化 JSON 及第 757–777 行对应执行段的状态与指标条款。**

> 新开争议显式初始化 `covered_qty_by_unit={}`、`remaining_shortfall_by_unit={}`、`unallocated_fen=0`，其余初始化字段依登记合同写入。
>
> 成立裁定在订单锁内计算 `candidateUncoveredFen = max(0, 本次请求净额 - 已确认现金实退累计)`。候选未覆盖额大于零且分摊不可确定时，保留已提交净额、全部正式覆盖指标、T/U/H/V、实持 V 清单和已核销量。诊断状态包含四个 `candidate_diag_*` 字段以及 `needs_manual_recovery=true`、`lock_phase='locked'`、`manual_collection_hint=false`。在订单锁内以 `dispute_diag:` 加规范化 `{external_dispute_id,resolution_id,request_sha256}` 元组的 SHA-256 小写十六进制查分录。无分录时插入零 delta 分录并写诊断状态。有分录时先核对元组一致，全部诊断字段和状态标志均一致才只读返回，有差异则只更新这七项。元组不一致返回账本不一致错误并回滚。诊断提交后返回 `409 DISPUTE_RATIO_UNDETERMINED`，不写裁定回执。重试重新签发单次 Proof，沿用原 `resolution_id` 和业务参数。补权重且 worker 完成评估后，原 ID 可执行业务裁定。
>
> 候选可执行时才提交新净额。该分支的零额判定、目标量和最终缺口计算统一使用 `candidateUncoveredFen`。零额则释放全部实持 V 并归档为 `closed_refunded`。正额则按当前目标与累计核销量计算本轮核销，释放剩余实持 V，累加 `recovered_amount_by_unit`。与清空 `dispute_locked_grants_json` 同步写 `covered_qty_by_unit={}`，空映射代表各量纲实持 V 为零。用核销后累计量计算正式剩余缺口，数量与金额缺口均为零才归档为 `closed_recovered`，否则保持 open 并按可补锁状态设置阶段。所有成功资金动作与本轮回执同事务提交。

第 685、901 行指定的五组键长均正确，分别为 170、126、77、81、最多 77 字符。第 738–740 行已规定先定 `newLockSeq`，公式中的变量名仍应同步，见文案项。

### 2. 退款执行合同仍有空缺

**P1 · §7.3-C-0、C-2、C-4，第 595、620–626、645、658、662 行。** 第 595 行要求渠道账户落库为 `'channel:origin'`，第 620、626 行要求冻结 Proof 对应的规范账户，渠道值为空。C-4 要把机构返回的 `payerAccount` 与冻结值核对，事务 A 只冻结 `issuer` 和 `payee_account`，未冻结 `payerAccount`。第 645 行的成功回执结构缺少第 658 行必查的 `outRefundNo`。这些字段决定接口能否安全终结，不能交由实现自行补义。

**替换 C-0、C-2 的账户冻结条款及 C-4 第 645–646 行。**

> 发起退款 Proof 由服务端从经校验的业务参数构造固定结构。`offline` 冻结与 `payee_account_sha256` 对应的规范账户。`channel` 的请求账户、冻结账户和账户哈希均为空串，原路退回由 `refund_exec_mode='channel'` 表达。事务 A 从服务端可信机构配置解析并冻结 `issuer` 与规范化 `payer_account`，线下模式缺任一项即拒绝创建活动操作。领取、成功确认和失败确认均按活动操作的冻结机构及出款账户核对，配置变更不替换在途值。
>
> `OfflineRefundEvidenceVerifier` 只接受请求提供的凭证定位符或机构签名回执。成功适配器结果必须包含由机构核验的 `issuer`、`payerAccount`、`payeeAccount`、`outRefundNo`、`serialNo`、`amountFen`、`currency` 和 `paidAt`。失败结果须证明冻结 `out_refund_no` 对应的退款请求本身已不可逆失败，并核对机构、出款账户、金额和币种。适配器未注册或未启用时，事务 A、`claim-offline` 和 `refund/confirm` 均返回 `503 OFFLINE_REFUND_VERIFIER_NOT_CONFIGURED`。证据未决或不匹配时返回 409，保留 `refunding`、执行令牌与全部 V。只证明某笔转账失败、无法证明同一退款请求已不可再执行的机构不得开放领取。

**P1 · §7.3-C-3 与 §10.3，第 637–641、967 行。** 第 637 行的 UPDATE 要求 `reserve_blocked=true`，候选计算未明确要求，因而「WHERE 完全一致」不成立。第 641 行无条件写 `coverage_fen=coverFen`，比例分支未定义该值。第 638 行逐笔向下取整还会永久丢失尾差。例如订单 100 分、发放 3 单位，先授权 34 分退 1 单位，实退 33 分，再授权 67 分退剩余 2 单位，实退 66 分。全部额度已经核销，订单仍剩 1 分可退，下一次必因没有可锁 V 被退役。

**整块替换第 637–641 行。**

> 在已锁订单和 grants 的事务 B 内固定 `nowDB`。可锁行须属于本次冻结的 grant 集合，且同时满足 `status='active'`、`reserve_blocked=true`、`expires_at IS NULL OR expires_at > nowDB`。仅这些行的 `max(0,T-U-H-V)` 计入 `v_avail`。条件 UPDATE 使用同一 grant 标识、资格谓词和 `nowDB`，并要求 `T-U-H-V >= v_i`。
>
> 比例退款按同一冻结计价基准上的累计差值计价。定义 `F(q)=floor(order.AmountFen*q/S_total)`，`qConfirmed` 为历史已确认比例退款核销数量，取实际可锁且不超过授权上限的最大新增数量 `qNew`，本次金额为 `F(qConfirmed+qNew)-F(qConfirmed)`，且不得超过现金剩余可退额。历史成功项须持久化本轮核销量。比例与补偿模式只有在冻结计价合同定义了可验证的共享累计基准时才允许在同一订单混用，否则在事务 A 拒绝切换。比例模式的 `coverage_fen` 等于本次实退金额。补偿模式按冻结的单位分值覆盖整个授权额，持久化实际覆盖量与本次应付分值。
>
> 金额为零、无可锁 V、无法折算或覆盖门槛未通过时，回滚 B。新事务按 `orders → grants` 锁齐，复核同一 `opID`、`refund_freezing`、空令牌和空 `locked_grants` 后，以 `PRECHECK_AMOUNT_INVALID` 调 `terminateActiveRefundTx`，统一使用 C-5 失败执行体。门槛通过才写 V、`refund_lock` 分录、`locked_grants` 及 `coverage_fen`，并原子推进到 `refund_pending`。加入 100 分、3 单位分两笔退清且无 1 分尾差的验收用例。

### 3. H 闭包的锁后权威检查和分流仍可能失配

**P1 · §5.1–5.3、§7.3-C-3/C-6，第 366、391–394、435–440、454、635–636、719–732 行。** 第 391 行按「本 grant」重新定义 `H_check`，而第 366 行以预发现集合为参照，未明确锁后沿双侧关联重新求不动点。若预发现完成后新增跨 grant hold，只检查旧 `H_check` 会漏掉新边。第 435 行取消入口在列出的锁序末尾直接读时钟，遗漏本次 allocation 锁和锁后闭包复核。第 635 行把 `H != 0` 当作普通退出条件，第 636 行才要求异常登记。争议对应路径第 732 行把锁内发现重新交给第 719–722 行的较窄分类，可能再次走进同一事务。按这些条款实现，异常可以反复回滚而没有修复项。

**替换上述段落的锁后复核、取消时钟与 H 异常分流条款。**

> 常规终结和待写桶的取消路径按 `writeBatchIDs → writeHoldIDs → closureGrantIDs → 本次 allocations → 本次 assets` 锁齐。取得全部锁后，以普通查询从当前目标 hold 及其双侧 grant 种子重新求 `H_check` 和 `G_closure` 的不动点，扩展时覆盖新发现的 reserved hold。发现待写对象超出已锁集合，或任何闭包外 grant，立即回滚并把新增键并入下一轮预发现。只读核验 hold 不加行锁。集合验证通过后，对当前 `H_check` 的双侧 `(hold_id,grant_id)` 键并集逐对校验存在性、`reserved` 面值和逐行非负，且对每个闭包 grant 核验 `H==Σrem`。之后才读 `DBRealtimeClockUnix`。只设置取消标志的路径在锁定目标 batch 和关联 hold 并复核状态后读钟，若状态变化导致本次需要终结则回滚并重新走完整终结入口。
>
> 事务 B 和争议补锁锁内使用相同的 H 分类，且仅在完成分类后才允许写 V。事务先锁订单、再按升序锁预发现闭包 grants，之后仅用普通查询读取 hold 与双侧清单。发现闭包越界则回滚带新种子重发现。发现守恒或清单异常时，返回含受影响键的专用修复信号，由外层直接进入独立修复登记事务并按相同谓词复核，异常仍在则登记或复用修复项。存在异常 hold 实体走 hold 分流，无 hold 实体走孤儿台账。仅对归属一致的合法 reserved hold 按到期或未到期分别交独立清扫或等待。没有 reserved hold 且 H 为零时才执行补锁。任何外层分流均在原事务结束后开始，grant 锁后不回锁 hold 或 batch。

### 4. 正常接管脚本还有第二套导入顺序

**P1 · §9 第 4 条、§10.2 步骤 c/f，第 891、898–904、931、934–935 行。** 第 931 行仍说批次号「持久化到接管状态文件」并在对账后「把 `active_import_batch_id` 写入」DB，可读成导入后另写。第 934、935 行分别要求同一前驱 CAS 且都要求 `RowsAffected==1`，照顺序执行时第二条必失败。第 899 行的零行只读分支也缺少对 `zero_row_proof` 的显式核对。

**整块替换步骤 c 和 f（含第 935 行），并以第二段替换 §9 第 899 行。**

> c. 持站点排他锁，按 §9 第 4 条在独立短事务锁 `studio_sites`，提交 `cutover_proof_json.current_batch={import_batch_id,source_sha256,status:'in_progress'}`，同周期重试复用 DB 已持久化的 ID。离线 `current-import.json` 从 DB 生成。导入器锁站点校验前驱与关闸状态，先尝试同批只读重放，再拒绝同 ID 的不完整记录。新批次先按 U/H/V 三零与 Go 零业务增量规则撤销其它批次并清礼包键，再插入新行、期初及说明分录。逐行与分组对账通过后，在该导入事务 COMMIT 前写 `active_import_batch_id` 及 `current_batch.status='completed'`，含 `grant_count`、`group_totals` 和 `zero_row_proof`，一次提交。
>
> 同批只读重放须在锁内验证 `current_batch` 为 `completed`、批次 ID 和源哈希匹配、`active_import_batch_id` 指向本批，且已提交记录的行数、分组、逐行数据、期初及说明分录全部一致。零行批次还须验证 `grant_count=0`、`zero_row_proof=true`、DB 与源白名单行数均为零。全部通过才只读返回 0 新增。已有同批行或说明分录而凭据缺失或不完整时，返回 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`，保留证据并停止。
>
> f. 公网验证通过后生成绑定本站、源哈希、有效批次、网关版本及 nginx 配置的 `takeover-proof` 文件并计算 `cutover_proof_hash`。在同一事务按 `apiduo_site_profiles → studio_sites` 锁行，复核 DB 已完成的 `current_batch` 与 `active_import_batch_id` 均匹配证明，并确认无其它 active 导入批次。将证明字段合并到现有 `cutover_proof_json`，保留 `current_batch`、`active_import_batch_id` 和撤销历史。只执行一次 `legacy_node → w1_stopped` CAS，前置 `write_gate='closed' AND write_opened_at=0`，要求 `RowsAffected==1`。

### 5. 工作台 flow 的实际加锁范围破坏无环论证

**P1 · §3.1、§10.3，第 128、133–137、165、182–188、963 行。** 第 137 行的无环证明要求工作台「消费前核对」`st:` scope，第 165 行却先按 `token_hash` 与通用登录 `purpose` 执行 UPDATE，后读 `payload.login_method`。拒绝前已可能持有原生 flow 行锁，回滚只能撤销写入，不能消除等待环。第 128、182 行的「两个既有块各改一行」与第 185–188 行的「新增一个块、`StartLoginVerification` 不动」也无法同时落实。

**替换第 165 行及第 128、133、182、188、963 行相关 MFA 归属和预算描述。**

> 工作台 MFA 事务持有 `users` 行锁后，先用普通 SELECT 按 `token_hash` 读取 flow，校验登录用途、用户、认证版本，以及不可变 `payload.login_method == "st:"+expectedSiteKey`。任何不符均在获取 flow 写锁之前退出。只有已确定归属本站的 flow 才能执行消费 CAS，WHERE 绑定 `token_hash`、登录用途、用户、刚核验的不可变 payload，并要求 `consumed_at IS NULL AND expires_at > nowDB`。成功后才做因子验证及会话写入。自有绑定也在取得 flow 写锁前按 `purpose` 验证同一行。验收覆盖原生 token 送入工作台完成入口时不会请求该原生 flow 的写锁，以及反向投递时原生各入口在因子副作用前拒绝。
>
> 工作台 MFA 逻辑放在自有 `service/apiduo_studio_auth.go` 和 `model/apiduo_studio_session.go`。上游 `service/login_verification.go` 在 `RequireLoginVerification` 新增 1 个 `studio-flow-guard`，在 `CompleteLoginVerification` 既有 `password-migration` 块补兜底，`StartLoginVerification` 保留。上游 `controller/login_verification.go`、`model/login_verification.go` 和 `model/auth_flow.go` 保持零改动。`service/auth_session.go` 新增 2 个会话隔离块，旧父域 Cookie 清理由既有块承载。合并前运行 `go run ./tools/markercheck -cost`，按实测同步预算文件的四项数字。阶段 1 门禁同时验证原生密码和 Passkey 入口拒绝 `st:` flow 时，flow、备用码、TOTP 使用记录和失败计数均保持原值。

### 6. 物理键合同与派生键列宽不一致

**P1 · §4.1–4.2、§5.2、§10.3，第 237–238、245、248、270、276、377、965 行。** 总规则要求站点键统一 `asciiKey(48)`、交易号比较大小写敏感，`studio_sites.site_key` 仍是普通 `varchar(64)`，`studio_orders.trade_no` 仍是普通 `varchar(64)` 唯一键。普通列受默认排序规则影响，和 §10.3 的精确区分门禁口径不同。另外，第 377 行明确以 `K + ":b:" + b` 派生 hold 键，但 job 与 hold 的幂等列均为 128 字符。合法的满宽 job 键派生后必超宽。按本文允许的两种合同实施，会得到不同的唯一性与错误行为。

**替换物理列定义及第 377 行派生规则，并补入第 965 行验收。**

> `studio_sites.site_key` 使用 `asciiKey(48)` 主键，`studio_orders.trade_no` 使用 `asciiKey(64)` 唯一键。§4.2 所有承载要求按字节区分的机器键、结构代码及哈希的列均显式列为 `asciiKey(N)`，逐项列明索引实际列类型与最大字节数。MySQL 使用 `ascii`/`ascii_bin`，PG 和 SQLite 同样验证机器键区分大小写。所有 TEXT/MEDIUMTEXT 列不声明 DDL 默认值，JSON 初值由构造器或 `BeforeCreate` 写入。
>
> 外部 job 幂等键按 `asciiKey(128)` 约束在入口拒绝越长输入。批次 hold 键使用 `'job_hold:' + hex(sha256(canonicalJSON({job_id,batch_index})))`，固定 73 个 ASCII 字符。job 重放先按 `(site_key,user_id,idem_key)` 和请求摘要查询持久结果，已提交时复用原 job 与 holds。验收覆盖 128 字符外部键、多批次派生及重放，并在 MySQL 5.7.8 的 COMPACT 行格式上检查真实 DDL、索引长度和大小写唯一性。保留 MySQL 8.2、PostgreSQL 9.6/16、SQLite 的新建和升级各连跑两次及 ClickHouse 日志读写验证。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §4.1 第 236 行 | `——§4.2 下文列定义中出现的` 起至该行末尾 | `。` |
| §5.3 第 442 行 | `三个布尔/数值占位全部参数绑定` | `四个占位依次绑定 true、cancelDeadline、batchID、false` |
| §7.3-C-3 第 634 行 | `锁序 orders(2) → holds(4) → grants(5) 单调递增`，以原文中的反引号包围锁序 | `锁序 orders(2) → grants(5) 单调递增`，保留反引号 |
| §7.3-C-6 第 738、739 行 | 两条分录键公式中的 `+ lock_seq +` | `+ newLockSeq +` |
| §7.3-C-6 第 762 行 | `同时检查上方四个诊断字段与本次值是否也已一致` | `同时检查四个候选诊断字段和三个诊断状态标志是否均与本次值一致` |
| §12 第 995 行 | `与 §7.4 表逐字一致：退款含` `exec_mode` `/` `max_refund_amount_fen` | `完整 Proof Context 见 §7.4，发起退款包括` `exec_mode` `、` `max_refund_amount_fen` `及` `payee_account_sha256` |
| §10.3 第 969 行 | `DB 无本轮账本也无 completed 记录`，以原文中的反引号包围 `completed` | `DB 保留本轮已提交的 in_progress 凭据，无本轮账本与 completed 记录`，给两个状态加反引号 |