NO-GO

| 第 9 轮核查项 | 状态 | 依据 |
|---|---|---|
| 1. 争议折算与分轮回执 | 部分通过 | 补锁与裁定已共用折算函数，A→B 后重放 A、历史回执、Proof 和四态均已写明，但正文按权重分余数，补锁漏掉仅需解锁的分支，人工补齐和登记原回执仍缺可执行合同。 |
| 2. 退款终结与凭证身份 | 部分通过 | 执行方式和单号冻结、领取后取消 409、渠道核对原支付交易号及四桶列名已统一，但发送前与成功终结的金额门槛不同，令牌和凭证占用的跨操作生命周期不完整。 |
| 3. H 归属、锁序与截止 | 部分通过 | `READ COMMITTED`、SQLite 整事务重试、孤儿登记 `orders → grants`、`repair_ids` 和资产占位行锁后的截止裁决均已写明，但全量归属核验及多批次写入顺序仍有缺口。 |
| 4. 礼包唯一键与中断回切 | 部分通过 | 礼包键、先清后插、中断恢复的新快照、新批次、新证明及开闸锁序已对齐，但共用撤销分支仍漏查 `amount_revoked`，历史审计键也未明确如何跨批次重导。 |
| 5. 密码同步与 Origin | 部分通过 | 两条配置持久行、唯一共享锁、三级 MFA scope、提交后发凭据和精确 Origin 豁免已落文，但身份绑定写入的串行化及 Host 拒绝与 Origin 校验的判定顺序仍未闭合。 |
| 6. 跨节合同与门禁 | 未闭环 | 头部第 1、4–5 行的第 10 轮门禁状态正确，阻断来自正文中能够造成外部实退后无法入账、凭证复用、错误冻结或重导失败的执行合同。 |

以下行号均指 [v10 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。

### 1. 争议分摊与补锁

**P1 · §7.3-C-6 第 587–593、606–619 行，§12 第 858 行。** §12 要求「最大余数法」，第 591 行却按「`weight[u]` 降序」分配余数。例如权重为 7、3，净额为 2 分，按正文得 2、0，按最大余数法得 1、1，第二个量纲的锁定目标随之改变。第 614 行只处理增锁和溢出均为零，第 615–616 行只明确由 `toLockQty > 0` 进入写入流程。已有 V 因实退降低目标、且所有量纲均无需增锁时，溢出 V 没有明确执行分支。第 615–616 行还跨事务使用目标量，复核项未包括期间可能更新的累计核销量、实持 V 或分摊依据。

**整块替换 §7.3-C-6 的分摊算法和补锁 worker。**

> `computeDisputeTargetsTx` 在持订单锁时，以冻结 `sku_snapshot_json.grants[u].qty` 为该量纲唯一原始发放量，以冻结单价或已审计的争议权重覆盖值计算 `weight[u]`。冻结发放量缺失或权重依据不完整时返回 `shareDeterminable=false`。对完整依据，用 `big.Int` 对 `uncoveredFen * weight[u]` 除以 `W=Σweight[u]`，同时取得整数商与余数。按余数降序、同余数按 `unit_code` 升序，各给前 `uncoveredFen-Σbase[u]` 个量纲 1 分。断言 `ΣshareFen[u]=uncoveredFen`，以精确整数求 `targetQty[u]=ceilDiv(grantedQtyTotal[u]*shareFen[u], order.AmountFen)`，并校验正份额至少对应 1 个最小单位及结果可存入 `int64`。
>
> worker 在事务外发现候选及需清扫的 hold，独立执行清扫。资金写入事务按 `orders → grants` 加锁，复核争议号、活动退款、阶段和修复状态，并在锁内重算累计实退、权重、`targetQty`、累计核销量和实持 V。锁前计算只用于发现候选。遇合法活跃 H 则退出等待，遇归属异常则回滚后按 §5.3 独立登记。`repair_wait` 只有在全部关联修复完成后才恢复计算。净额为零则释放实持 V 并按 C-1 关单。分摊不可确定则保留 open 和实持 V，写 `locked`、`needs_manual_recovery=true` 及 `unallocated_fen`，暂停自动扣账。
>
> 正净额且分摊完整时，按 `remainingQty=max(0,targetQty-recoveredQty)` 计算各量纲目标。先释放实持 V 超出 `remainingQty` 的部分，即使所有量纲均无需新增锁定也执行该分支，再从合法可用余额补锁。所有 V 变动写 `amount_revoked` 和同事务分录，使用本轮 `lock_seq` 区分重复评估。评估完成写 `locked`，按累计已核销量加实际持有 V 计算覆盖量，以逐量纲分值上限计算未覆盖分值，零份额计零。仅余额不足时写 `manual_collection_hint=true` 并保留自动补锁资格。资金及计算结果均无变化时只读退出。

### 2. 争议登记重放与人工补齐

**P1 · §4.2 第 214 行，§7.3-C-1 第 531–533 行、C-6 第 588、597–602、607、628–633 行，§7.4 第 672–673 行。** 正文承诺返回「原登记回执」，持久结构只有登记摘要和关闭结果，关闭后甚至允许返回「原登记/关闭回执」。人工路径引用了 §7.4 未登记的补齐接口，且第 588、607 行分别把回 `pending` 的责任给 worker 和 Root；第 633 行同时要求「事务回滚」和持久记录本轮差额。`resolution_id` 的 64 字符本身可装下，最长前缀加 128 字符争议号、64 字符裁定号、19 位正 `bigint` 及分隔符约 234 字符，但外部争议号缺少统一入口长度和字符集校验。当前唯一索引只覆盖 open，历史查重只读目标订单，按现有全局争议号语义，同一已关闭争议号还能登记到另一订单。

**整块替换登记查重、人工分摊恢复与裁定前置。**

> 登记入口校验 `external_dispute_id` 匹配 `[A-Za-z0-9_-]{1,128}`，裁定入口另外校验 `resolution_id` 匹配 `[A-Za-z0-9_-]{1,64}`。所有入口和分录键使用相同规范值。首次登记在同一事务以全局唯一分录键 `dispute_register:<external_dispute_id>` 写零 delta 的 `dispute_event`，记录所属订单。订单行内另存不可变 `registration_receipt={request_sha256,result}`，关闭时随全部 `resolution_receipts` 归档。重试首先核对争议号归属，跨订单或同订单异摘要返回 409，同订单同摘要只读返回原登记结果。首次登记占用冲突时回滚，并从主库重查已提交归属和回执。
>
> 新增 `POST /api/apiduo/admin/sites/:site_key/orders/:trade_no/dispute/weights`。使用 `RootAuth()`、`accessTokenSessionRule`、精确主站 Origin 和 `VerificationScopeStudioDispute`，Proof Context 绑定 `{site_key,trade_no,external_dispute_id,expected_weights_revision,weights_sha256}`。在订单锁内核对站点、当前 open 争议、无活动退款、无未结修复及权重版本，验证全部冻结发放量和提交的完整正权重依据。通过后同事务写审计、保存权重覆盖、递增版本、清 `needs_manual_recovery` 并置 `pending`。该入口只补齐分摊依据，金额和桶由 worker 重新计算。
>
> 裁定先在订单锁内查询当前与历史的全部裁定回执，同摘要原样返回，异摘要 409。仅新轮次执行现有 open、活动退款、修复和 `locked` 门槛，随后按升序锁 grants。成立裁定先以请求净额作为候选值计算。若分摊不可确定，保持已提交净额及资金归属不变，同事务持久化按已提交净额计算的诊断和 `needs_manual_recovery=true`，提交诊断后返回 409；本次不产生已执行裁定回执。执行成功时才更新净额，并把结果回执与资金、阶段和归档同事务提交。

### 3. 退款执行权、证据和入账

**P0 · §7.3-C-0 第 524–525 行、C-3 第 547–551 行、C-4 第 562–568 行。** B 允许 `full_compensated` 按授权上限进入 `refund_pending`，只拒绝金额越界；C-4 到成功终结才要求「`locked_grants` 非空、实退分值不超过该锁定可用面值覆盖范围」。原额度已耗尽或覆盖额不足时，执行者可以领取并实退，C-4 随后按同一个已知事实拒绝入账。线下成功凭证还只明确核对字段、金额和币种，缺少收款方及本次操作绑定。

**整块替换 C-3 金额验算、C-4 领取及成功终结的共用前置。**

> 事务 B 用冻结 SKU 及实际 `locked_grants` 计算可覆盖分值，在进入 `refund_pending` 前验证申请金额为正、未超授权上限、实持 V 清单非空且覆盖足额。`proportional` 按冻结单量纲原始总量作精确整数折算。`full_compensated` 必须先按冻结快照的可核验面额完成覆盖计算，无法折算或覆盖不足时整笔回滚 B，并按 `PRECHECK_AMOUNT_INVALID` 终结未领取操作。通过后冻结申请金额、实持 V 清单及覆盖计算结果。渠道发送与线下领取在订单锁内复核这组不可变字段，任何静态前置失败都在取得执行权之前处理。
>
> 领取之后，成功终结只接受与冻结金额、币种和当前执行尝试相符的资金证据。渠道由服务端查单，核对冻结商户、原支付 `channel_trade_no`、`out_refund_no`、币种、实退金额及官方退款交易号。线下凭证须核验付款账户、收款方、金额、币种及转账时间，把机构回执与该订单、操作号及当前领取令牌绑定。通过后按冻结的 V 清单原子核销并记录真实实退。

**P1 · §4.2 第 212–215 行，§7.3-C-2 第 535–538 行、C-4 第 557–569 行、C-5 第 573–583 行，§7.4 第 669 行。** C-5 退役不清 `refund_send_token`，新操作的 A 也不清。第一次已领取后合法失败，下一次 `refund_pending` 可残留旧令牌，违反 C-4 的未领取取消条件。C-4 要求带资金凭证标识的失败也占用唯一键，但唯一键位于可重复退款的订单单列，C-5 失败分支也没有占用动作。下一次写入会覆盖原键，从而失去数据库级跨订单去重。C-4 未领取分支写「只解锁」，而 C-5 对同时存在 open 争议的相同操作要求移交 V。历史项缺少 `client_request_id` 和摘要，C-2 承诺的多轮历史查重不可执行。

**整块替换 C-2 操作初始化、C-4 退役证据分流和 C-5 公共退役字段。**

> 新操作在 A 中先查询已退役的请求回执，再检查当前活动操作。每项历史回执保存 `client_request_id`、`request_sha256`、`op_id`、`out_refund_no`、冻结执行方式、结果及证据摘要。同键同摘要返回该操作原结果，异摘要返回 409。仅全新操作初始化 `refund_send_token=''`，领取时写新令牌，退役时把令牌审计标识归档并清空活动令牌。
>
> 在订单锁内，未领取阶段只允许在令牌为空时按 `CANCELLED` 或闭式发送前失败原因退役。`PRECHECK_AMOUNT_INVALID` 只适用于 B 已回滚且仍为 `refund_freezing`、实持 V 清单为空的操作。进入 `refunding` 后取消返回 409。渠道失败须核实匹配冻结订单和退款请求的官方不可逆终态，线下失败须核实绑定当前令牌且付款不可再执行的机构证据。`refund/confirm` 明确接收成功或失败结果，并把结果类型、当前令牌标识及证据摘要纳入 Proof，按 C-4 分流。
>
> 凭证身份按规范化机构元组生成，金额和币种独立验证。每个须占用的资金凭证在终结事务内写入 `studio_ledger_entries` 的零 delta `refund_voucher_claim` 分录，以固定前缀加规范化身份元组的 SHA-256 十六进制值作全局唯一键，并保存可核验身份摘要。§4.2 将该类型加入闭式枚举，订单 `refund_voucher_uid` 只作当前结果投影。唯一冲突使终结事务整体回滚。失败或取消从活动清单读取原 V，有 open 争议则按 grant 原样移交并保留 `repair_wait` 与全部 `repair_ids`，否则解锁。两种情况均不增加 U，最后原子归档并清活动字段。

### 4. H 权威清单与多批次锁序

**P1 · §5.1 第 283–302 行，§5.2 第 310–323 行，§5.3 第 377–378 行，§7.3-C-3 第 544–547 行。** §5.2 只把「本 hold」的预扣分录和 allocation 对齐，对其他 hold 只查逐行约束及合计。其他两个 hold 的同 grant allocation 一少一多，可以保持总和及逐行合法，却改变各自的冻结归属。清扫还规定先锁当前 batch、hold、grants、allocations，再执行会「级联取消后续 pending 步」的 `AbortBatch`。逐 batch `ReserveTx` 同样只保证每次调用内部按 grant 升序，不能保证整个 `CreateJob` 的 grant 获取顺序。

**整块替换 §5.1 多批次事务、§5.2 归属核对和 §5.3 清扫执行顺序。**

> 事务所有者先发现整笔操作涉及的 batch、hold 和 grant 集合，包括 `AbortBatch` 可能级联的全部后续 pending 批次。按全局层级逐层取得全量锁，同层去重后按主键排序，再复核集合、阶段及 fence。发现遗漏时回滚并重新发现，不在高层级加锁完成后补锁前序层级。`CreateJob` 对全部批次统一规划 reserve 分配并按全局 `grant_id` 升序锁定或条件更新，各笔预扣、hold、allocation 和分录随整单事务提交。`AbortBatch` 和清扫只处理已锁齐的集合。
>
> 终结、清扫、退款 B、争议补锁及修复在取得 grant 锁后新发普通查询。MySQL 和 PostgreSQL 使用 `READ COMMITTED`，SQLite 使用 `BEGIN IMMEDIATE`，遇 BUSY 整事务重跑。以本 hold 和涉及 grant 上全部未结 hold 的 `hold_reserve` 与 allocations 两侧键并集核对，每对 `(hold_id,grant_id)` 的原始金额必须相等，缺行和多行均属异常。逐行检查非负及 `captured+released<=reserved`，最后验证 `H=Σrem_i`。读取其他 hold 或其分录不再获取行锁。异常回滚，按 §5.3 新事务登记。锁后若发现合法未到期 H，正常等待；到期则结束事务后交独立清扫，只有归属核对失败才进入修复。`CommitDelivery` 按 §4.3 在全部待发布资产占位行锁也拿齐后读取实时钟。

### 5. 回切撤销与导入审计重放

**P1 · §9 第 731、761–764 行，§10.2 第 790、812、814 行。** 只有中断恢复的前驱检查明确要求 `amount_revoked=0`，两模式共用撤销和直接 W1 回切仍只检查 U、H。按后者执行可撤销带实持 V 的批次。第 731 行的历史分录键没有 `import_batch_id`，共用导入事务仍要求写 `migrate_snapshot`。同一源流水二次接管会命中全局唯一键，正文未定义它是跨批次复用，还是每批独立记账。

**整块替换 §9 第 4 条和 §10.2 的导入、撤销引用。**

> 正常接管、中断回切恢复及直接 W1 回切共用撤销规则。持站点排他锁，在同一事务先锁 `studio_sites`，确认合法前驱、写闸关闭且从未开启，再按主键锁旧批次全部待撤销 grant。逐行要求 `amount_used=0 AND amount_held=0 AND amount_revoked=0`，并核验 Go 零业务增量。任一条件失败则回滚，禁止切回 Node。通过后先将旧行置 `superseded`、清 `signup_gift_key`、写撤销审计；本事务需要导入新批次时，完成上述更新后才插入新行。
>
> 写库前先按本轮持久 `import_batch_id` 与 `source_sha256` 查询提交结果。同轮已有完整匹配结果时只读返回，本轮行不进入撤销集合。新批次的历史说明分录使用 `ledger:migrate:<site_key>:<import_batch_id>:ledger_entries:<源id>`，同轮重跑复用键，新轮的说明分录保持独立，所有 delta 为零。中断回切恢复须重新停止 Node 并冻结源写、生成最新快照、用本轮独立批次完整对账、切 Go 完成公网验证，再生成绑定该批次和源哈希的新证明。最终按 §10.1 先锁 profile 再锁 site，以第 4 条边 CAS 回 `w1_stopped`。对没有 grant 的站点，以已提交的批次记录及零行对账证明该批有效。

### 6. 密码许可与 Host 判定顺序

**P1 · §3.1 第 126–131、142–143 行，§12 第 852 行，§13 第 865–866 行。** 配置写与签发的共享锁已经闭环。密码迁移许可还取决于 `user_identities`，但文档没有要求改变相关绑定的事务先争用 `users` 行。若写方可在签发读取 identities 后独立提交绑定，签发仍能按过期许可创建会话。SQLite 的签发描述也只有 `READ COMMITTED` 和 `FOR UPDATE`，未给出相应写事务入口。

**整块替换 §3.1 密码策略末次事务合同。**

> 部署先幂等持久化 `PasswordLoginEnabled` 与 `ApiduoPhoneAuthSettings`。所有修改这两个键的事务，包括 `MutateOption`、`UpdateOption` 和 `UpdateOptionsBulk`，先锁 `PasswordLoginEnabled`，再写目标配置；该行是配置策略写入与签发唯一共享的选项行锁。无 MFA 和 MFA 签发在 MySQL、PostgreSQL 的 `READ COMMITTED` 事务中先锁该行确认开启，再锁 `users` 核对 `auth_version` 和 `status`，随后在同一事务调用 `CheckPasswordLoginAllowedTx` 读取持久配置与当前身份绑定。所有改变该用户 `mobile` 或 `wechat_open` 绑定的写路径先锁相同 `users` 行，需同时改配置时遵守 `options → users`。SQLite 的对应写事务用 `BEGIN IMMEDIATE`，BUSY 时回滚重试整个事务。缺配置或许可复核失败即回滚。MFA 保留现有三级 scope，末次复核通过后才在同事务消费因子和 flow、创建会话，提交后才发工作台凭据。

**P2 · §3.2 第 159、166–173 行，§7.2 第 462、489 行，§7.3-B 第 502 行，§12 第 852–853 行。** §3.2 先要求所有工作台写请求过 Origin，否则 403，随后又承诺工作台 `pay/notify` 一律 404。无 Origin 的工作台回调 POST 同时命中两条。普通 Coding Key 在工作台 `/v1/*` 的「一律 403」也需要说明未登记路径如何拒绝，避免误把校验扩到主站或误进入模型路由。

**整块替换 §3.2 工作台请求判定顺序，并由 §7.2、§7.3-B、§12、§13 引用。**

> 先规范化并解析 Host，再执行 Host 路由判定。工作台 Host 上 `/api/apiduo/studio/pay/notify` 对所有方法直接返回 404，白名单外的其他工作台管理和业务 API 同样直接 404。回调只有在已登记且非工作台的主站回调 Host 上，精确命中 `GET` 或 `POST /api/apiduo/studio/pay/notify` 才进入专用验签处理链。
>
> 工作台 `/v1/*` 缺 Coding Key 时返回 404；携带 Coding Key 时由只读 Key 入口识别 scope，普通 `scope_class=''` 返回 403 `SITE_KEY_SCOPE_FORBIDDEN`，未登记路径始终不交给业务 handler。工作台候选执行路由的非 GET、HEAD、OPTIONS 请求必须携带单一、非空、非 `null` 且精确匹配 canonical `public_origin` 的 Origin，失败返回 403，不回退 Referer。仅无 Cookie 且走纯 Coding Key 鉴权的三个精确入口享有该豁免，即 `POST /v1/chat/completions`、`POST /v1/tools/search`、`GET /v1/models`。工作台不挂 `SessionCookieOriginGuard`，主站及兼容 Host 的原生路由继续使用各自策略。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §7.3-C 第 647 行 | `### 7.4 管理接口与权限唯一冻结表` 后连续三个空行 | 标题后保留一个空行 |
| §7.3-C-6 第 625 行 | `存贮的` | `存储的` |
| §10.3 第 824 行 | `**三库版本**` | `**主库与日志库测试版本**` |

`wc -l` 核对 v10 为 874 行、第 9 轮原文为 99 行。已用分段 `sed` 覆盖两份文件，并用 `grep -nE` 复核关键条款，共 12 次工具调用。审查为文档静态复核，未修改文件。