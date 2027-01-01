# Codex 对抗审查第 5 轮原文（会话 01a2d2a5-93ca-7151-8dac-e78e36f8d288，模型 gpt-6.2-sol，2027-01-02）

**NO-GO。** v5 已修正 MFA 跨端消费和退款锁定公式，但退款与拒付交接会丢失冻结明细，开闸 Proof 有两套互斥字段，受限 Key 的全入口拒绝也与前置 Host 守卫冲突。

### 第 4 轮七项修订闭环表

| 项 | 状态 | 核查结果 |
|---|---|---|
| 1. MFA 与会话隔离 | 部分闭环 | §3.1 已写入 `RequireLoginVerification` 消费前 scope 校验、`CompleteLoginVerification` 事务内复核、原生 `native` 与工作台 `studio:<siteKey>` 分流。原生 VerifyLogin、Passkey 和完成响应拒绝 `st:`，AuthLogout 两分支按各自 SID 校验。按这套合同，未见 `st:` flow 换取原生 Passport 的路径。工作台密码首步的全局开关、成功响应和 §7.2 路由表仍不完整。 |
| 2. Key 持久身份与统一闸 | 部分闭环 | §6.2 已持久化 `scope_class`、`scope_site_key`，更新字段白名单封住换绑，三处 Coding 分支汇聚到 `authenticateCodingPlanToken`。静态规则、执行端点精确匹配和模型列表独立动作均已写入。前置 Host 守卫、池解析失败及通用签发入口仍可破坏全入口合同。 |
| 3. 账本与流水 | 部分闭环 | §5.2 的候选 SELECT 和正文 UPDATE 确有 `reserve_blocked=0`，§7.3-C 的退款 UPDATE 复查冻结、`H=0` 及 `T-U-V >= v`，`studio_jobs.request_sha256` 已入表。RefundLock 验算通过。§4.2、§9、§10.2 对期初流水仍无法按同一规则重放，布尔谓词也需落实三库语义。 |
| 4. 发布、清扫与文件 | 部分闭环 | §4.3、§5.1、§5.3 的单批次锁序一致。同步发布要求已落精确回执，未知提交查主库 batch、hold、asset ID，B 类隔离并释放剩余 allocation，文件隔离保留 7 天。截止裁决点、B 类异常收口和无 DB 引用时的文件归属仍有缺口。 |
| 5. SSRF | 部分闭环 | §4.3 已要求 `Unmap`、整批拒绝、固定 IP 拨号、TLS `ServerName`、逐跳白名单和凭据隔离。网关前置转存纳入相同边界，未验证源不得启用。正文仍允许内部 CIDR，公网特殊用途段及代理策略需写成可执行规则。 |
| 6. 退款、争议与换钥 | 未闭环 | 单次成功退款、活动号与历史分离、旧回执隔离、事务 B 的订单锁和条件推进均已落实。拒付并入在途退款保留 `status`。失败后丢锁定明细、拒付复用退款发送流程、超授权缺少退出分支，以及回调仍取当前验签配置，均是合同缺陷。 |
| 7. 权限、写栅栏与切流 | 部分闭环 | §7.1、§7.2、§7.4、§12 未见管理目标取 Host、Referer 回退或退款允许 PAT 的残留。`w1_stopped` 在 nginx 接管与真实域名探测后写入，回切与开闸同一行 CAS 互斥，测试 Host 公网拒绝已落实。开闸 Proof 不一致，原生履约钩子仍需明确校验冻结快照里的全部目标站。 |

**RefundLock 验算。** 令 `A=T-U-H-V`。`v=min(授权,A)`，且 UPDATE 在 `reserve_blocked=true`、`H=0`、`T-U-V>=v` 时只做 `V+=v`。分录 `(-v,0,+v)` 给出 `ΔU=0`、`ΔV=+v`、`ΔH=-(-v+0+v)=0`，与实际更新完全一致。`A'=A-v≥0`，所以账面可用量下降恰好 `v`。例如 `T=100,U=30,H=0,V=20`，授权至少 50 时只锁 50，账面可用从 50 降为 0。冻结期间可预扣量由 `reserve_blocked` 控制。

### 剩余设计合同缺陷及替换文字

以下行号均指 [v5 设计文档](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md)。

**P0 · 退款失败交接丢失冻结归属，拒付还会进入现金退款发送流程**  
§7.3-C-3/C-4，第 657–679 行。失败且争议仍 open 时，C-3 保留 V 却清空 `refund_shortfall_json` 和活动号，C-4 仍需旧操作的 `locked_grants` 完成核销或解锁。此时 `success + active_refund_op_id=NULL` 又满足新主动退款的准入条件。独立拒付复用 C-1 至 C-3，还会落入自动渠道退款分支。成功分支的解冻条件使用了 `OR`，与同段「open 继续冻结」矛盾。

> 外部争议登记与主动退款共享订单行锁。争议并入活动退款时保留退款状态、操作号及冻结明细，持久化争议号与渠道净额。主动退款失败或取消且争议仍 open 时，在同一事务退役退款操作，并将本操作锁定明细、冻结 grant 集合及渠道净额移交给持久化争议记录，订单回到 `success`。争议收口任务扫描 `dispute_status='open'` 且无活动退款的订单，按争议号和状态 CAS 处理。拒付成立时只核销渠道确认净额对应的额度，扣除已退款金额，释放多锁差额。争议撤销时解锁该争议持有的 V。只有退款和争议均无活动冻结归属时才复位 `reserve_blocked`。争议收口不发送现金退款请求，open 期间拒绝新主动退款。主动退款成功后收到新的拒付只记财务事件。

**P0 · 退款发送、人工收口和超授权分支缺少可恢复转换**  
§7.3-C-1 至 C-3，第 634–670 行，及 §7.4 第 702–703 行。B 提交后才触发发送，崩溃可留下无人推进的 `refund_pending`。非幂等渠道在发送后、本地记状态前崩溃，重启无法区分已发与未发。比例金额超过 Proof 上限只写了「要求重新取证」，冻结扫描会反复命中。C-3 允许 Root 取消，权限表却没有对应操作。

> `refund_pending` 由后台扫描。发送者必须先按订单状态和活动操作号 CAS `refund_pending→refunding`，持久化固定渠道请求号及提交意图，再执行渠道调用。恢复时，渠道已证明按该号幂等的可同号提交，其余仅查询或人工对账。成功、明确失败、未提交取消按活动操作号完成 CAS。多量纲比例退款、零金额比例退款、实退超授权上限均回滚事务 B，并持久化可恢复的取消原因，按 C-3 终结该活动操作或移交 open 争议。需重取证时使用新 `client_request_id`。人工确认与取消使用主站 Root 会话、精确 Origin、拒 PAT 和一次性 Proof，Context 绑定订单、活动操作号、明确动作及对应凭证。冻结检查若发现 `H>0` 且无对应活跃 allocation，转持久化账本修复状态并告警，修复核验后恢复推进。

**P0 · 开闸授权无法同时满足正文与唯一权限表**  
§7.4 第 701 行、§10.2 第 837–840 行。权限表绑定 `{site_key,source_sha256,expected_lock_revision}`，执行段改用 `{site_key,cutover_proof_hash,expected_manifest_hash}`。正文也未规定 Manifest 发布与开闸修订检查的串行化方式。

> 开闸 Proof Context 统一为 `{site_key,cutover_proof_hash,expected_lock_revision}`。开闸事务按固定锁序锁定站点行及持久 Manifest 修订权威行，复核当前 revision、`cutover_mode='w1_stopped'`、`write_gate='closed'`、`write_opened_at=0`、证明文件哈希及其与导入报告的源哈希一致。发布和回滚使用同一修订行串行化。任一不符返回 409。开闸 CAS 继续匹配本次 `cutover_proof_hash`，并与开闸审计同事务提交。

**P0 · 受限 Key 能否抵达授权点取决于 Host 和池解析顺序**  
§3.3 第 248–266 行、§6.2 第 498–516 行、§6.4 第 535 行。工作台 Host 在能力关闭时先回 404，统一闸承诺已识别的受限 Key 在该情况下回指定 403。闸又安排在池解析完成后，订阅失效或选池失败可提前返回。只读动作仍受实际扣费池条件约束。通用 Key 创建入口若能选择 API 站订阅，也可生成默认 `scope_class=''` 的 Key。

> 在所有接受 Coding Key 的已登记入口，先加载 Key 行并按持久身份分流。`site_api` 的静态规则、站点存在性、生命周期及能力开关检查先于选池和已登记 Host 的工作台能力拒绝，统一返回 `403 SITE_KEY_SCOPE_CLOSED`。未知 Host 仍在入口返回 404。`GET /v1/models` 独立校验 Key、绑定归属及协议，返回协议允许的静态模型与上架模型交集。执行请求再精确校验方法、路由、模型和协议，并冻结合格同站扣费池。所有签发入口在绑定事务内统一强制 API 站订阅签发 `site_api` 和 canonical `scope_site_key`，或拒绝该绑定。更新不得修改这两列或 `user_subscription_id`。未知非空 `scope_class` 一律拒绝。

**P0 · 发布截止与异常清扫没有共同的可执行裁决**  
§4.3 第 351–368 行、§5.2 第 434–441 行、§5.3 第 465–481 行。PG 的 epoch `::bigint` 会舍入，可能在截止前拒绝发布。§5.3 一处以「尚未提交」判截止，另一处以锁后时钟判定。常规 `ReleaseTx` 释放原始 `reserved`，B 类要求释放 `rem`。若 allocation 缺失只关 hold 头，grant 的 H 仍可残留，退款随后无法达到 `H=0`。最终文件路径只有资产 UUID，事务未提交时清理器缺少持久的 asset→batch 映射。

> 发布、取消与清扫按统一顺序取得所有所需 batch、hold、grant 行的写入权。发布在终态 CAS 前读取实时钟，以 `nowDB < deadline` 裁决。秒级转换统一向下取整，PG 用 `floor(EXTRACT(EPOCH FROM clock_timestamp()))::bigint`，MySQL 用 `FLOOR(UNIX_TIMESTAMP(SYSDATE(3)))`，SQLite 用 `strftime('%s','now')`。截止前获准的发布在提交后可见，截止清扫拿锁后复核终态；明确失败可凭同一批次的确定性证据提前收口。B 类专用释放按 `reserved-captured-released` 更新 H 并追加流水。无法核对 allocation 或 H 时保留异常证据、隔离资产、冻结受影响 grant 并进入可恢复的账本修复，核平后关闭 hold。`quarantined` 纳入资产枚举，GET、Range 和链式引用只接受 `private` 或 `public`。文件进入最终路径前持久记录其 batch ID 和 asset ID，清理器按该归属锁 batch，复查 24 小时、主库无提交引用及无发布资格后再 Rename 隔离 7 天。

**P0 · 期初分录与三库预扣 SQL 尚未落到物理合同**  
§4.2 第 295–310 行、§5.2 第 417–424 行、§9 第 765、783–795 行、§10.2 第 825 行、§12 第 895 行。`ref_type` 属于流水表，导入段却把它附到 grant，并把 `migrate_snapshot` 又当作期初记录。当前 §12 的重放等式还遗漏非零期初桶。`reserve_blocked` 声明为布尔列，PostgreSQL 不能直接用 `boolean = 0` 或 `= 1`。

> `GrantTx` 与导入器均在创建 grant 的同一事务追加唯一 `studio_ledger_entries.ref_type='initial_grant'` 分录，持久保存 `{T,U0,H0,V0}`。新发放按面额初始化 T，其他桶为零；导入使用校验通过的源快照。旧 `migrate_snapshot` 是三列 delta 均为零的历史审计，不参与余额变动。重放先读期初，再应用固定 T 的分录，`U=U0+Σdelta_used`、`V=V0+Σdelta_revoked`、`H=H0-Σ(delta_available+delta_used+delta_revoked)`。Reserve 的 SELECT 与 UPDATE 均绑定布尔 `false`，退款锁定 UPDATE 绑定布尔 `true`。

**P0 · 旧配置验签与订阅履约仍有正文分支冲突**  
§7.3-B 第 607–618 行与 C-5 第 682 行。B 要求用当前 `GetEpayClient()` 验签，C-5 要求按订单冻结版本验签。B 还将已退款订单的重复支付通知当作失败。§5.1 第 394–403 行的原生履约专段只显式检查 `plan.SiteKey`。

> B 的回调以未受信的 `out_trade_no` 查找订单候选，再按冻结 `merchant_id`、`epay_config_version` 选择验签配置；验签及商户、金额、渠道单号核对全部通过后才进入履约。已履约订单在活动退款或退款终态收到同一支付通知时幂等应答，不重复发放。换钥前停止新单，并向渠道核实旧配置的全部订单（含待付款）、退款与争议终态；仍可能收到旧通知时保留对应验签配置。原生订阅创建可付款单与履约均在数据层读取相同的冻结套餐快照，检查受影响的订单站及全部赠送目标站。履约事务在锁订单前按站点键顺序完成写闸检查。

**P1 · 工作台密码入口与路由登记不完整**  
§3.1 第 219–233 行、§7.2 第 563–574 行。全局 `requirePasswordLogin` 只在 MFA 复核步骤明确调用，无 MFA 成功分支没有同等条件。§3.3 明列 `verify-login`，§7.2 逐方法表漏列。

> `password-login` 进入密码认证前执行原生 `requirePasswordLogin`，身份校验后执行 `CheckPasswordLoginAllowed`。无 MFA 时仅创建 `st:<siteKey>` 会话。MFA 时，在任何因子消费前重新执行这两项策略及 scope 校验，通过完整因子验证后调用 `CompleteLoginVerification(..., "studio:"+siteKey)`。两条成功路径仅下发本站 Cookie 与绑站 access token。§7.2 增列 `POST /api/apiduo/studio/auth/verify-login`，要求精确本站 Origin、`CriticalRateLimit`、`accessTokenSessionRule`。

**P1 · 下载网络例外仍宽于固定端点合同**  
§4.3 第 342–347 行与 §12 第 894 行。正文允许内部 CIDR，汇总只允许固定 IP。公网分类仍用开放式「等」描述特殊用途段，下载 client 也没明确禁用代理。

> 工作台下载与网关前置转存共用同一传输策略，禁用环境代理。初始 URL 和每跳验证精确 origin。公网解析结果逐个 `Unmap`，任一地址不满足全球可达单播策略则整批拒绝。特殊用途段采用版本化的完整分类表，按全球可达属性处理，覆盖保留地址及 IPv4 嵌入或转换地址。TCP 只拨已校验的 IP，HTTPS 以原 URL 主机名校验证书。`internal:` 仅登记精确 IP 与端口，禁止 CIDR。所有跳均不附加凭据，未验证前置转存的来源保持禁用。

### 文案与汇总残留

- **Cookie（§3.1 第 233 行、§3.2 第 237–240 行）**。删除旧 Path 和二选一描述，统一为「工作台 refresh Cookie 固定使用 `__Host-studio_refresh`、`Path=/`、`Secure`、`HttpOnly`、`SameSite=Strict`，省略 `Domain`。服务端只在工作台认证路由读取，清除使用同名及同一 Path。」
- **存量会话（§3.1 第 203 行、§10.3 第 852–853 行）**。阶段 1 已落实第 4 轮第二项文字修订。§3.1 同步改为「旧签发路径停止后，吊销切换时全部存量活跃会话，179 为盘点值。尚未收到清理响应的浏览器可能继续携带旧父域 Cookie，旧凭据已由服务端吊销。」
- **退款索引与验收表（§4.2 第 314 行、§12 第 895 行）**。将物理索引改为 `idx_so_active_refund_op (active_refund_op_id)`，汇总区分 Reserve 候选条件 `T-U-H-V>0` 与 UPDATE 条件 `T-U-H-V>=take`。历史操作号在 `refund_history_json` 中按订单回查。

本轮只读核查设计文本与第 4 轮原文。`wc -l` 确认为 918 行和 80 行，未执行实现测试。