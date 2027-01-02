NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 争议分摊、补锁与回执 | 部分通过 | 真最大余数法、锁内重算、仅释放溢出 V、登记与裁定回执均已落文，但不可确定裁定的重复诊断会撞唯一键。 |
| 2. 退款执行权与凭证去重 | 部分通过 | 令牌生命周期、发送前覆盖门槛和成功凭证永久占用已落文，但退款 Proof 漏绑收款方，线下终态证据缺可信来源校验，未领取退役仍有相反指令。 |
| 3. H 权威核对与多批次锁序 | 部分通过 | 全局 grant 升序、双侧清单和锁后实时钟已明确，但锁前发现未覆盖锁内要求的 grant 闭包，合法任务也能反复回滚。 |
| 4. 礼包键与撤销、回切 | 部分通过 | 礼包键、U/H/V 三桶撤销检查、批次审计键及恢复 W1 的主流程已对齐，但导入完成记录晚于账本提交，同轮崩溃恢复会撞 `legacy_uid`。 |
| 5. 密码许可、认证锁序与 Host/Origin | 部分通过 | 共享选项锁、绑定写的用户行锁及工作台 Host/Origin 顺序已基本对齐，但登出存在两套互斥合同，原生 MFA 的 scope 拦截晚于因子副作用。 |
| 6. 跨节自洽与合并纪律 | 部分通过 | 自有文件与上游文件的归属说明已收敛，但认证改动和预算仍有不同口径，三库 DDL 也未覆盖仓库声明的最低 MySQL 版本。 |

以下行号均指 [v11 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。裁决依据是下列正文合同。头部第 11 轮门禁措辞不计入裁决。

### 1. 争议诊断重试会撞唯一键

**P1 · §7.3-C-6 第 733–745 行，§10.3 第 942 行。** 第 743 行正常提交 `dispute_diag:<争议号>:<裁定号>` 后返回 409，并明确不写裁定回执。响应丢失或权重尚未补齐时，原 ID 再次提交会越过回执查重，插入同一个诊断键并撞唯一索引，无法按约定再次返回诊断 409。该分支还把候选差额写进正式 `unallocated_fen`，而已提交净额和桶仍对应旧评估。

**整块替换第 741–743 行。**

> 若候选未覆盖额大于零且分摊不可确定，在订单锁内保持已提交净额、正式覆盖指标、四桶、实持 V 清单和累计核销量原值。将候选净额、候选未覆盖额、请求摘要和权重版本写入诊断字段，置 `needs_manual_recovery=true`、`lock_phase='locked'`、`manual_collection_hint=false`。诊断分录键为 `dispute_diag:<external_dispute_id>:<resolution_id>:<request_sha256的64位hex>` 会超过列宽，因此统一用 `dispute_diag:<上述三字段规范化元组的SHA-256十六进制>`。在订单锁内查询分录，同键已存在且元组一致时复用，诊断字段也一致时只读退出。首次诊断写零 delta 分录。提交后返回 409 `DISPUTE_RATIO_UNDETERMINED`，不写 `resolution_receipts`。补权重并完成 worker 评估后，原 `resolution_id` 仍可执行业务裁定。§10.3 加验诊断已提交、HTTP 响应丢失、原请求重试仍返回同一 409，补权重后原 ID 可执行。

### 2. 退款授权、证据和退役合同仍有缺口

**P0 · §7.3-C-2 第 603 行、C-4 第 642–646 行，§7.4 第 777 行。** 第 603 行称绑定 `client_request_id` 可防止收款方被替换，但 Proof 没覆盖 `payee_account`。订单摘要是在执行时生成，无法证明首次提交的收款账户就是 Root 验证时确认的账户。第 646 行只验请求凭证字段、失败枚举及凭证号非空，无法证明机构已将本次操作置为不可再执行。按此合同退役后可另开操作，旧付款仍可能完成。

**替换第 603 行、§7.4 第 777 行的 Proof 说明及 C-4 线下成功、失败凭证条款。**

> 发起退款请求包含 `client_request_id`、`refund_mode`、`exec_mode`、`max_refund_amount_fen`，以及线下模式必填的 `payee_account`。签发和消费 Proof 使用同一套规范化逻辑，Context 固定为 `{site_key, trade_no, client_request_id, refund_mode, exec_mode, max_refund_amount_fen, payee_account_sha256}`。线下模式使用规范化账户的 SHA-256，渠道模式固定为空串并拒绝请求携带收款账户。事务 A 冻结的账户必须是生成该摘要的同一个规范值。
>
> 线下成功和失败均由服务端通过付款机构的可信查单结果或可验证的机构签名回执确认。请求体中的凭证号仅用于定位；字段非空、调用方申报状态和凭证文本哈希均不能证明机构终态。成功须验证冻结收款方、合法出款方、金额、币种、`out_refund_no`、机构流水号和 `paid_at >= claimed_at`，再原子占用成功资金流水。失败须验证同一机构、出款方、金额、币种和本次 `out_refund_no`，且机构确认该执行请求已不可逆失败、不得再执行。证据来源不可核验或状态未决时返回 409，保留 `refunding`、令牌及全部 V。无法提供该证据的机构不得开放相应线下执行入口。

**P1 · §7.3-C-2 第 607 行、C-3 第 619–626 行、C-4 第 635–638 行、C-5 第 649–665 行。** 第 638 行仍写「只解锁」，第 662–663 行要求有 open 争议时移交 V。第 625 行要求只锁订单，却要调用要求 `orders → grants` 均已锁定的 C-5。另有两处可直接导致状态卡死或历史合同不可执行：B 计算覆盖时可计入非 `active` 行，但写入只接受 `active`；每次部分实退均写 `status='refunded'`，而下一笔退款只接受 `success`，与 §4.2 承诺的同订单多次部分退款冲突。

**替换 C-2 新操作校验、C-3 拟锁资格与预检失败段，以及 C-4/C-5 对应退役条款。**

> 事务 A 在订单锁内汇总已确认现金实退，按 `remainingRefundableFen = order.AmountFen - 已确认现金实退累计` 限制本次授权金额，只允许 `0 < max_refund_amount_fen <= remainingRefundableFen`。部分实退后且仍有可退金额时，订单回到 `success`；累计实退达到订单金额时才写 `refunded`。历史回执始终记录本次操作的 `result='refunded'`、本次实退金额及提交后的订单状态。
>
> 事务 B 对拟锁 grant 使用与条件 UPDATE 一致的资格谓词。非 `active`、缺失或无可用余额的行不计入覆盖。静态资格导致覆盖不足或无法折算时回滚 B，按 `orders → grants` 新开退役事务，复核操作号、`refund_freezing`、空令牌和空 `locked_grants`，由 `terminateActiveRefundTx` 以 `PRECHECK_AMOUNT_INVALID` 退役。
>
> 未领取的 `CANCELLED` 和 `PRECHECK_AMOUNT_INVALID` 仅通过各自受控入口触发。统一从 `savedLockedGrants` 处理实持 V：有 open 争议时原样移交并保留 `repair_wait` 和全部 `repair_ids`，无 open 争议时解锁。两条路径均不增加 U，原子归档请求摘要和回执、清活动字段，并在同一组 grant 锁下复核 `reserve_blocked`。§12、§13 和验收用例引用此合同。

### 3. H 核对所需的闭包没有进入预发现

**P1 · §4.3 第 297–299 行，§5.1 第 353–355 行，§5.2 第 369–378 行，§5.3 第 420–433 行。** 前文按目标 hold 或同 job 的级联批次找 grants，后文要求 `H_check` 中其它 hold 的全部 grant 也必须已锁。合法场景中，本批 hold 只用 G1，另一 job 的未结 hold 同时用 G1 和 G2。每次照前文重新发现仍只得到 G1，随后按第 376 行因缺 G2 回滚。发布流程还把 assets 排在 grants 后，却未明确应在读取实时钟前拿齐 §5.2 要求的本次 allocation 锁。

**替换各入口的预发现、锁后复核和截止读取段。**

> `CommitDelivery`、`AbortBatch`、到期清扫和其它常规终结的事务所有者先确定本次要写的 batch 和 hold，含 `AbortBatch` 的全部级联目标。由目标 hold 的 `hold_reserve` 与 allocations 双边取 grant 种子。对每个种子 grant，双边发现其全部 `reserved` hold；再由这些 hold 的双边记录补全 grant。交替扩展直至集合稳定，得到 `H_check` 与完整 grant 闭包。仅用于归属核验的其它 hold 和 batch 不加行锁。
>
> 按全局层级锁齐本次写入的 batch、hold、全部闭包 grants、本次写入的 allocations 及待发布资产占位行。同层固定表序和主键升序。取得 grant 锁后，在 `READ COMMITTED` 下用新发的普通查询复核闭包、双侧金额、逐行约束和 `H=Σrem`；SQLite 使用 `BEGIN IMMEDIATE`。集合变化时整事务回滚，把新发现的键纳入下一次发现，禁止持锁补抓前序层。真实归属不一致则回滚后交独立修复事务。`CommitDelivery` 仅在全部必需行锁到手后读数据库实时钟，再在同一事务内结算和发布。用户取消若调用级联 `AbortBatch`，也从同一预发现入口进入。

### 4. 同批导入完成凭据必须与账本同提交

**P1 · §9 第 867、874–880 行，§10.2 第 905、930 行。** 第 875 行要求有 `active_import_batch_id` 才能只读重放，第 878 行却在账本提交后另开事务写该标记。若进程在两次提交之间退出，恢复会按第 876 行将本轮行置 `superseded` 后重插同一个 `legacy_uid`。撤销只清礼包键，原 `legacy_uid` 仍占用，重试无法收敛。第 930 行的恢复前置仍只列 U、H，遗漏 V。

**替换 §9 第 4 条的批次持久化及导入事务段，并替换第 930 行步骤②。**

> 在站点排他锁内，将本轮 `{import_batch_id, source_sha256, status:'in_progress'}` 持久写入 `studio_sites.cutover_proof_json`。数据库记录是恢复依据，离线文件为可重建副本。同一停源周期、同一快照的重试复用该 ID，下一独立接管周期分配新 ID。
>
> 导入事务先锁 `studio_sites` 并校验前驱与关闸条件。若同一 ID 和源哈希已有 `completed` 记录，完整复核导入行、期初分录、历史说明分录及逐行与分组摘要后只读返回。若发现同批已有业务行但无完整匹配的完成记录，停止并返回批次不一致，保留证据，不用同 ID 撤销重插。新批次按共用规则核验旧批 U/H/V 全零与 Go 零业务增量，先撤销清礼包键，再写本批所有导入行及分录。对账通过后，在**该导入事务内**写 `active_import_batch_id`、源哈希、`status:'completed'` 和对账摘要，再提交。零行导入也写同一完成记录和零行证明。提交后可重建离线副本；副本缺失不触发重新导入。
>
> §10.2 恢复 W1 的步骤②改为：确认关闸且从未开闸，按 §9 第 4 条核验 Go 零业务增量和待撤销旧批次的逐行 `amount_used=0 AND amount_held=0 AND amount_revoked=0`，之后才继续停源、取最新快照及接管。验收覆盖数据库已提交、离线状态尚未写入时进程退出，分别验证两行和零行导入可恢复。

### 5. 登出必须验证 refresh secret，原生 MFA 必须在因子操作前验 scope

**P1 · §3.1 第 118、127、129、134、182–188 行，§10.3 第 938 行，§12 第 968 行，§13 第 982 行。** 第 118 行按 `SID` 直接撤销，与第 127 行及 §12 要求的 `RevokeUserSessionByRefreshHash` 冲突。当前工作区的模型函数明确校验当前或宽限期内的上一份摘要。另据第 53 行和本地实现，原生 `VerifyLoginCode` 在 `CompleteLoginVerification` 之前已执行有副作用的因子校验。仅在 `CompleteLoginVerification` 拦截可以阻止建会话，却无法保护备用码或失败计数。第 129、182–184 行同时要求两处既有块各改一行、保留 `StartLoginVerification`，预算与行为也不能同时成立。原生建会话事务保留 `auth_flows → users`，第 134 行的「全系统唯一」锁序因此需要明确例外及隔离条件。 [登出模型](/tmp/apiduo-unify-arch/model/user_session.go:622) [原生因子校验](/tmp/apiduo-unify-arch/service/login_verification.go:98) [原生建会话](/tmp/apiduo-unify-arch/model/login_verification.go:52)

**替换工作台登出条款、原生 MFA 拦截及认证锁序范围条款，同步替换阶段门禁和预算摘要。**

> 工作台登出解析 `__Host-studio_refresh` 的完整 `SID.secret`，校验 `LoginMethod == "st:"+expectedSiteKey`，调用 `model.RevokeUserSessionByRefreshHash(sid, hashRefreshSecret(secret), "studio_logout")`。无效凭证只清本站 Cookie，不更新会话。测试覆盖错误 secret、跨站、当前 secret 和宽限期内上一 secret。
>
> 原生 `RequireLoginVerification` 解码 flow payload 后、任何因子操作前，以 APIDUO 标记块拒绝 `st:` flow。`CompleteLoginVerification` 在既有 `password-migration` 块内保留同一拒绝条件作为兜底。`StartLoginVerification` 保留既有策略，并继续允许工作台发起 `st:` flow；工作台只走自身的 scope 预检和事务消费。`service/login_verification.go` 的新增和修改块按 `markercheck -cost` 实测同步 `.apiduo/merge-budget.txt` 四项数字及理由，控制器和上游模型保持原样。
>
> 统一认证锁序适用于工作台签发、密码配置写入和自有身份绑定事务。原生 `CreateUserSessionFromLoginFlow` 保留既有 `auth_flows → users`，仅处理已在服务入口鉴别的原生登录 flow。自有绑定事务在取得 flow 写锁前按 purpose 校验绑定 flow，禁止写入原生登录 flow。新手机号注册先创建本事务独占的新用户行，再消费注册 flow、写绑定。验收断言原生入口接收工作台 flow 时，flow、备用码、TOTP 使用记录和失败计数全部保持原值。

### 6. 最低 MySQL 版本无法执行冻结 DDL

**P1 · §4.1 第 230–233 行、§4.2 第 237、264 行、§10.3 第 940 行。** 表合同对 `text` 和 `mediumtext` 指定字面量 `DEFAULT '{}'`、`DEFAULT '[]'`，例如 `cutover_proof_json` 和 `dispute_history_json`。这套 DDL 无法在仓库要求的 MySQL 5.7.8 上执行，第 940 行又只安排 MySQL 8.x，验收覆盖不到该阻断。

**替换 §4.1 的迁移规则，并替换 §4.2 相关列定义的默认值和 §10.3 数据库矩阵。**

> 所有 JSON 文本字段保留所需列宽及 `NOT NULL`，DDL 不为 `TEXT`、`MEDIUMTEXT` 或其方言等价类型生成 `DEFAULT`。所有插入入口显式写入合法 JSON 初值，按字段语义分别使用 `{}`、`[]` 或完整业务快照。§4.2 的 JSON 初值均按应用层写入解释。迁移门禁覆盖真实 SQLite、MySQL 5.7.8 和生产目标版本、PostgreSQL 9.6 和生产目标版本；全新建表和从最新发布版升级各连续执行两次，核验数据、索引、唯一性及关键事务行为。ClickHouse 日志验证另行保留。

### 文案级残留

| 位置 | 精确查找原文 | 替换原文 |
|---|---|---|
| §2.2 第 85–87 行 | `coding_window` 表格数据行与 `site_credit_pool` 数据行之间的空行 | 删除该空行，保持同一张表 |
| §3.2 第 201 行 | `当前线上已放行的路由固件集合` | `当前线上已放行的路由集合` |
| §7.3-C-6 第 668 行、§12 第 974 行、§13 第 988 行 | `233`（仅指最长争议分录键长度） | `234`，并将第 668 行 `dispute_unlock_extra:` 的 `20 字符` 改为 `21 字符` |
| §7.3-C-6 第 728–729 行 | `写 min(grantedQtyTotal, securedQtyAfter) 或 actualLockedAfter 快照，固定为 actualLockedAfter 并在注释说明语义` 所在括号 | `写 actualLockedAfter，表示各量纲当前实持、尚未核销的 V` |

第 10 轮的三项文案修订均已吸收。此次验证为本地只读审查，未修改文件，未运行实现测试，也未独立查询远端 `origin/main` 或 `sync-base`。