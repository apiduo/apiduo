NO-GO

| 核查项 | 状态 | 第 9 轮结论 |
|---|---|---|
| 1. 争议精算与分轮裁定 | 未闭环 | 比例实退累计、补锁完成进 `locked`、历史争议号查重和解冻三条件已写入。补锁与裁定仍用两套多量纲公式，裁定只能重放最后一轮，当前争议号重试还有重置归属的路径。 |
| 2. 退款方式与取消／领取互斥 | 未闭环 | 执行方式冻结、线下领取和 `refunding` 取消返回 409 已统一。终结函数的失败分支缺少凭据门槛，渠道成功校验漏掉原支付交易号，线下凭证唯一键允许同一流水因金额不同产生多个键。 |
| 3. H 归属权威读取与修复 | 未闭环 | 常规终结键含 `settle_seq`，修复键区分捕获与释放，修复原子收口及关联 batch 清发布资格已写入。锁后普通聚合仍可能读旧快照，争议孤儿 H 登记仍有逆序写订单的分支。 |
| 4. 二次接管与中断回切 | 未闭环 | 随机批次 ID、双导入前驱、五条 CAS 边、开闸锁序均已写入。物理表仍允许先插后清，运行时礼包仍依赖旧键，W1 恢复摘要仍允许沿用旧批次。 |
| 5. 密码策略同步与 Origin | 未闭环 | 全局密码开关先落库、缺行拒签、会话提交后发凭据、三级 MFA scope 和工作台 Host 路由边界均已写入。其他策略写路径与签发未统一争用同一行，Origin 豁免在 §7.2 仍宽于 §3.2。 |
| 6. 文案与交叉引用 | 未闭环 | §7.4 只有一个标题，草稿问句已删除，§4.2 发送与取消已引用 C-4，C-0 未见错误的成功校验引用。§5.3 仍允许在资产占位行锁拿齐前裁决，文档头部把第 8 轮写成已闭环。 |

以下行号均指 [v9 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。

### 1. 争议精算与分轮裁定

**P0 · §7.3-C-6 第 568、580、593–598 行。** 第 580 行把整个 `uncoveredFen` 代入每个量纲，第 568、593 行要求使用各自的 `shareFen[u]`。例如订单 100 分，两个量纲各发 100 单位，各分摊 50 分，补锁按每维 100，裁定按每维 50。第 597 行还用取整规则直接推断分值残差为零，且闭环条件引用的是核销前的 `remainingQty`。人工待核定的争议也缺少明确的裁定拒绝条件。

**替换第 580 行的 `pending` 分支首段、第 593 行的正净额计算段及第 597–598 行的关单条件，统一采用以下合同。**

> 补锁和成立裁定均在订单锁内计算 `uncoveredFen = max(0, dispute_channel_net_fen - 已确认现金退款累计额)`，累计额包含 `proportional` 的成功实退。`uncoveredFen=0` 时释放本争议实持 V 并以 `closed_refunded` 关闭。正净额统一按冻结快照生成 `shareFen[u]`，满足 `ΣshareFen[u] = uncoveredFen`，并按 `targetQty[u] = ceilDiv(grantedQtyTotal[u] × shareFen[u], order.AmountFen)` 计算目标，使用防溢出的精确整数运算。任何正分值份额缺少可核验权重或对应发放量时，保留争议 `open`，记录未覆盖分值并标记人工追偿，暂停该争议的自动补锁和成立裁定扣账，直至录入并复核完整分摊依据。
>
> 补锁按 `remainingQty[u] = max(0, targetQty[u] - recoveredQty[u])` 计算，再扣除该量纲实持 V 得到新增锁量。足额与部分覆盖都写 `lock_phase='locked'`，记录实际覆盖及缺口。成立裁定按本轮实核量累加 `recoveredQty[u]`，同事务释放多锁 V，再以更新后的累计量重算 `remainingQtyAfter[u]`。每个量纲已覆盖分值为 `min(shareFen[u], floor(order.AmountFen × recoveredQtyAfter[u] / grantedQtyTotal[u]))`，零份额计零。未覆盖分值为 `uncoveredFen` 减各量纲已覆盖分值之和。只有逐量纲剩余量和未覆盖分值均为零且分摊依据完整时，才原子写 `closed_recovered` 并归档。其余情况保持 `open`，可补锁则回 `pending`，无可锁余额或缺少折算依据则标记人工追偿。

**P1 · §7.3-C-6 第 573–576、586–589 行，§7.4 第 627 行，§12 第 808 行。** 只保存 `last_resolution_id` 会让 A、B 两轮提交后重试 A 落入新轮。同键异参校验也依赖争议仍为 open。当前 open 的同号登记未写幂等分支，按“其余情况”执行会清空实持 V 的 JSON 归属。接口表的 Proof Context 漏掉 `resolution_id`，与 C-6 和 §12 冲突。

**替换登记查重、裁定查重和 §7.4 裁定行的说明。**

> 登记在订单锁内先按 `external_dispute_id` 查当前争议及 `dispute_history_json`。同号同登记摘要返回原登记回执，同号异参返回 409 `IDEMPOTENCY_CONFLICT`。已有其他 open 争议返回 409 `DISPUTE_ALREADY_OPEN`。只有全新争议号可初始化实持 V、累计核销量和修复关联字段。
>
> 裁定在订单锁内先查当前争议及已关闭历史中的全部裁定回执，回执以 `(external_dispute_id, resolution_id)` 唯一标识。相同规范化请求摘要返回该轮已提交的原始结果，摘要不同返回 409 `IDEMPOTENCY_CONFLICT`。只有未使用的裁定 ID 才继续检查争议为 open、无活动退款、无关联未结修复且已完成当轮覆盖评估。回执与资金变动、分录、阶段更新同事务提交，关闭时随争议归档。`dispute_settle` 和 `dispute_unlock_extra` 键均含 `(external_dispute_id, resolution_id, grant_id)`。重试使用新签发的单次 Proof 和原 `resolution_id`。
>
> §7.4 裁定接口的 Proof Context 为 `{site_key, trade_no, external_dispute_id, resolution_id, resolution, channel_net_fen}`。同轮重试和同键异参按 C-6 处理。

### 2. 退款终结的证据边界

**P0 · §4.2 第 212 行，§7.3-C-4 第 546–552 行、C-5 第 554–564 行，§7.4 第 623 行。** C-4 对渠道失败设置了证据门槛，C-5 的统一失败分支却只核对活动操作号即可退役及解锁。渠道成功校验只列退款请求号，未列原支付交易号。线下唯一键把金额纳入身份，同一流水换一个申报金额即可得到不同键。§7.4 的确认行也没有区分 `offline` 必须先领取。

**替换 C-4 的终结证据段、C-5 各终结分支的共同前置，并同步 §4.2 凭证字段及 §7.4 确认行。**

> `terminateActiveRefundTx` 在订单锁内核对活动操作号、冻结执行方式、状态与执行权令牌，再按终结原因验证证据。`refund_freezing` 或未领取的 `refund_pending` 仅可按匹配操作号的合法取消或确定性发送前失败退役。成功终结及已领取后的失败终结必须处于 `refunding` 且执行权令牌非空。`refunding` 的取消一律返回 409。
>
> `channel` 成功或失败必须由服务端核验官方终态，匹配冻结商户、原支付渠道交易号、`out_refund_no`、币种和适用金额。成功还须匹配官方退款交易号和实际退款金额，失败须为官方不可逆失败。无单、处理中、超时或任一字段不符时保留活动操作和 V。`offline` 成功须核验可绑定本次操作、实退金额和币种的真实转账凭证，失败须核验该已领取操作不可再执行的证据。
>
> `refund_voucher_uid` 标识资金凭证本身。渠道使用渠道、商户和官方退款交易号，线下使用签发银行或平台、必要的流水命名空间及规范化流水号。金额与币种独立核验。成功终结在同一事务占用凭证唯一键并写退款终态、账本分录和历史，冲突时整笔回滚。`refund/confirm` 按本段校验，两个执行方式均须已领取并处于 `refunding`。

### 3. H 权威读取与修复锁序

**P1 · §5.2 第 313–319 行，§5.3 第 378 行，§7.3-C-6 第 582 行，§12 第 809–810 行。** 在已有一致性快照的 MySQL 事务中，拿到 grant 行锁后执行普通 `SUM` 仍可能读到锁前 allocation。只检查总和也会让别的 hold 的负剩余量抵消正剩余量。§5.3 允许无活动退款的争议只锁 grants 后更新订单，与 C-6 的 `orders → grants` 矛盾。

**替换 §5.2 的锁发现及归属核对段，并替换 §5.3 的退款／争议 H 异常入口。**

> 先无锁发现关联订单、batch、hold 和 grant 键，按 `orders → batches → holds → grants → allocations` 单调加锁，同层按主键升序。拿到 grant 锁后，以能看到该锁取得前最新已提交写入及本事务写入的读取语义复核归属。MySQL 和 PostgreSQL 在用于本流程的 `READ COMMITTED` 事务中，于取得 grant 锁后重新执行非锁定归属查询。SQLite 用可串行化写事务，遇 `SQLITE_BUSY` 或 `SQLITE_BUSY_SNAPSHOT` 回滚并重跑完整事务。任何路径均不得在持 grant 锁后再获取其他 hold 锁。
>
> 以预扣时同事务持久化的 `hold_reserve` 分录所记录的 grant 集合及各 grant 的原始预扣额核对 allocation 清单。逐行校验 `reserved`、`captured`、`released` 非负且 `captured + released <= reserved`，对参与汇总的全部 `reserved` hold 核验剩余量非负及 `H == Σrem_i`。核对失败回滚常规事务并保留证据。修复收口使用同一权威读取规则，并且只有在全部剩余冻结均可归属、扣减后仍足额保留其他 hold 的 H 时，才原子核平并收口关联非终态 batch。
>
> 退款和争议预检同时识别硬截止与取消截止，由独立清扫事务锁后裁决。遇孤儿 H 时回滚当前事务，新事务先锁订单，核对当前退款操作号或 open 争议号及阶段，再锁相关 grants 并复核异常。异常仍存在才登记或复用未结 `repair_id` 并保留原始证据，同时合并原 JSON。争议进入 `repair_wait` 并登记全部关联修复 ID，只有全部完成才回 `pending`。退款终结向处于 `repair_wait` 的争议移交实持 V 时保留该阶段及全部修复 ID，修复完成后再按移交结果重算。

### 4. 礼包唯一键与 W1 恢复

**P1 · §4.2 第 187 行，§5.2 第 332 行，§9 第 691、695、710–718 行。** §4.2 仍允许旧批次占用礼包键时先插新行，与 §9 的唯一索引和先清后插顺序直接冲突。§5.2 以运行时 `legacy_uid` 自身的唯一性担保礼包幂等，但导入礼包使用 `mig:` 键，两条路径必须共同占用 `signup_gift_key`。

**替换 §4.2 两个键的字段说明、§5.2 的礼包发放句及 §9 第 25 项的废弃理由。**

> `legacy_uid` 为非空唯一行标识。运行时发放使用 `'g:' + UUID`，导入行使用 `'mig:' + import_batch_id + ':quota_grants:' + 源行ID`。`signup_gift_key` 为可空唯一列，导入和运行时发放的所有 `source_type='signup_gift'` 行均写 `'gift:<site_key>:<user_id>:<unit_code>:<pool_tier>'`，其余行写 SQL `NULL`。正常用完或到期的礼包保留该键。运行时发放遇同礼包键冲突时核对已发放结果并幂等返回，禁止增加余额。回切只在核验待撤销导入批次无消耗且 Go 无业务增量后，在同一事务把旧行置为 `superseded`、清空礼包键并记审计，完成这些更新后才可插入新批次。`site_ops_gift_flags` 退役，礼包幂等由 `studio_grants.signup_gift_key` 承担。

**P1 · §10.1 第 732、735 行，§10.2 第 768 行。** §10.2 要求最新快照、新批次和新证明，§10.1 却仍许可“核对仍存在有效批次”。两处给出了不同的恢复前置，源 Node 已在中断期间恢复过写入时尤其关键。

**替换 §10.1 第 4 条边及其后“中断回切”说明。**

> `cutover_rollback_in_progress → w1_stopped` 按 §10.2 中断回切恢复流程执行。全程持站点排他锁，确认写闸关闭、从未开闸且 Go 零业务增量。确认源 Node 已停止并冻结源写入后重拍一致性快照，使用本次恢复独立持久化的 `import_batch_id` 导入并完整对账，撤销仍残留的上一轮批次。同一恢复尝试重试复用本次 ID。重新切流到 Go 并完成真实域名验证后，生成绑定新批次及完整 `source_sha256` 的接管证明。先锁 `apiduo_site_profiles` 再锁 `studio_sites`，核验本次批次是唯一有效批次，以 `cutover_mode='cutover_rollback_in_progress' AND write_gate='closed' AND write_opened_at=0` 为 CAS 前置写入新证明并回到 `w1_stopped`。

### 5. 密码同步边界与 Origin 豁免

**P1 · §3.1 第 126–129、143 行，§12 第 806 行、§13 第 820 行。** 签发明确只锁 `PasswordLoginEnabled`，其他策略写入却可以只锁各自的 `options` 行。两个事务因此可能不争用同一对象，§13 所称的共享边界也没有落实。

**替换 §3.1 的密码策略共享同步对象条款，并在 §12、§13 引用此条。**

> 启用工作台登录前，幂等持久化 `PasswordLoginEnabled` 及 `CheckPasswordLoginAllowedTx` 依赖的全部策略配置行。`PasswordLoginEnabled` 持久行是共享同步对象。所有会改变工作台密码登录许可的配置写事务先锁该行，再更新相应策略行。无 MFA 与 MFA 会话事务同样先锁该行并确认开关开启，再锁用户行核对 `auth_version` 和 `status`，以锁后当前值在同一事务执行 `CheckPasswordLoginAllowedTx`。任一必需配置行缺失或复核失败均回滚。MFA 在此事务内复核 `expectedLoginScope`，通过后才消费一次性因子和 flow 并创建会话。只有事务提交成功才下发本站凭据。

**P1 · §3.2 第 158 行，§7.2 第 460 行，§12 第 806 行。** §3.2 以请求 Host 拼接 Origin 并把支付回调写在工作台豁免里，§7.2 以 canonical `public_origin` 为准却泛称豁免 `sk-coding-*` API 请求。只有 §12 完整限定精确路由和主站回调。

**替换 §3.2 的 Origin 条款及 §7.2 的 Origin 说明。**

> 工作台 Host 的所有非 `GET`、`HEAD`、`OPTIONS` 请求由 `SiteAccessGuard` 校验。除登记的纯 Coding Key 入口外，请求须携带单一、非空且非 `null` 的 `Origin`，其值须精确匹配服务端已解析站点的 canonical `public_origin`。缺失、无效或不匹配返回 403 `SITE_ORIGIN_FORBIDDEN`，不回退 `Referer`。纯 Coding Key 豁免只对精确登记的 `(method, route)` 生效，且该入口只接受 Coding Key，鉴权及处理链均不读 Cookie。主站专用支付回调仅在已登记主站回调 Host 上按 §7.3-B 验签，工作台 Host 不开放该回调。工作台路由不挂 `SessionCookieOriginGuard`，原生 Passport 沿用自身可信 Origin 规则。

### 文案级残留

**P1 · §5.3 第 364 行，与 §4.3 步骤④第 245–246 行冲突。** 当前摘要只列 batch、hold 和 grants 行锁。占位行锁等待可能跨过截止，改变发布裁决。此处属于执行合同，需随正文一起修正。

> `CommitDelivery` 的发布截止只按 §4.3 步骤④裁决。依规定顺序拿齐 batch、hold、grants 和全部待发布资产占位行所需的锁后，才调用 `DBRealtimeClockUnix(tx)`。只有 `nowDB < hold.max_settle_at`，且已请求取消时 `nowDB < batch.cancel_deadline`，才允许继续。通过锁内裁决的事务可在截止后完成提交。锁内已到截止则回滚。

**P2 · 文档头部第 1、4–5 行。** 审查记录已经包含第 8 轮，也未声称第 9 轮通过。状态行的“迭代闭环”与本轮仍可复现的正文冲突不符，审查文件范围也可简化。

> `# Go 原生统一多站架构与彻底去 Node 实施设计（v9 审查稿）`
>
> 状态：v9 已纳入第 8 轮修订，第 9 轮发现的合同冲突待修订。
>
> 审查记录：`docs/apiduo/reviews/2027-01-02/` 下的 `codex-go-native-unify-review-1.md` 至 `codex-go-native-unify-review-8.md`。

`wc -l` 核实 v9 为 828 行，第 8 轮原文为 56 行。已用分段 `sed` 读完两份文件，并以 `grep -n` 复核残留。共 10 次工具调用，未修改文件。