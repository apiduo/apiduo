# Codex 对抗审查第 7 轮原文（会话 01a2d2b1-8be9-7f61-835c-b919f6162fba，模型 gpt-6.2-sol，2027-01-02）

**NO-GO。** v7 已修正导入期初、资产占位和多处退款合同，但争议仍可在差额未收回时终结，退款取消未排除迟到发送，受限 Key 的 Host 授权和账本修复也仍有互相冲突的执行规则。

## 10 项逐项核查

| # | 状态 | v7 核查结果 |
|---|---|---|
| 1 | 未闭环 | 单订单最多一个 open 争议、不同争议号 409、独立 V 归属和 AND 解冻条件均已写明。`repair_wait` 未进入物理字段说明和完整状态机。已退款订单仍可直接关闭后到争议，部分覆盖分支还把未实际锁定的余量记进冻结归属。见 §4.2、§7.3-C。 |
| 2 | 部分通过 | 唯一发送 CAS、恢复只查或转人工、取消需 Proof 均已落文。渠道当前无单无法证明 CAS 赢者以后不会发送。见 §7.3-C 第 5–6 步、§7.4。 |
| 3 | 通过 | 成功只接受 `refund_pending` / `refunding`，要求正数实退与授权上限、非空冻结明细、实退不超上限及有效凭证。人工确认走同一终结合同。凭证须匹配操作和金额，见下文。 |
| 4 | 未闭环 | 无锁预检、独立清扫、异常 H 回滚后分流、修后自动重试均已写入。§5.1 禁止持订单锁再锁 hold，事务 B 却明确要求这样做。无 hold 的修复挂账也缺消费合同。 |
| 5 | 未闭环 | 三段鉴权、`/v1/models` 免余额、通用签发打标和更新白名单均已写入。§3.2 仍允许普通 Key 调本站白名单，§6.2 明确一律拒绝。通用签发对能力关闭及阶段 1 存量 Key 的处置也未闭环。 |
| 6 | 部分通过 | `rem_i`、累加更新、布尔绑定和截止前获准可在截止后提交，均与 §8.3 第 4 项一致。`H >= rem_i` 无法证明 H 属于当前 hold，常规扫描也未纳入仅达到 `cancel_deadline` 的批次。 |
| 7 | 未闭环 | 分流保留证据、修复原子收口，以及常规扫描与 `repair_open` 分开验收，均已写入。worker 只扫描 hold，无法消费无 hold 的修复项。B 类“可核对”的条件也不足以保护同 grant 上其他 hold。 |
| 8 | 通过 | 三值枚举、移动前持久占位、发布更新同一行一致。§5.1 直接引用 §4.3 步骤 ④。未知提交回查具备四项条件，清理正文要求持 batch 锁、仍隔离、文件超 24 小时且批次无发布资格，隔离保留 7 天。 |
| 9 | 通过 | §9 第 4 条、§4.2 第 5 项与 §10.2(c) 一致。每条 grant 有唯一 `initial_grant` / `grant_issue` 四元组期初分录，历史 `migrate_snapshot` / `migrate_audit` 三列 delta 全 0，`studio_grants` 无 `ref_type`。 |
| 10 | 部分通过 | 支付锁内外共用判定，两个配置字段取自同一签名 client。无 MFA / MFA 两个本站签发出口已写明，Cookie 全文统一，§3.1 末尾无旧窄 Path。MFA 最后一段只复核 flow 作用域，未落实总表承诺的密码策略末次复核。§7.2 的 Origin 中间件合同也与 §3.1 的可信源配置冲突。 |

## 剩余设计合同缺陷及替换文字

1. **P0 · 争议终态可以吞掉未覆盖净额。** §7.3-C 中，先退款 30 分、后登记争议净额 100 分，会直接写 `closed_refunded`。反过来，先登记再退款，成功分支又允许把尚未扣进 V 的差额写进冻结归属。裁定用 `min(应核销, 已锁)` 后无条件关单，同样会把不足部分标成已收回。替换登记、成功终结和裁定中的金额分支为：

   > 登记与退款终结均在订单锁内按 `max(0, 渠道确认争议净额 - 历史及本次已确认现金退款总额)` 计算未抵扣净额。未抵扣净额为 0 时，释放该争议实际持有的剩余 V，再置 `closed_refunded`。未抵扣净额为正时保持 `open`。`dispute_locked_grants_json` 仅记录同事务实际增加的 V 或同事务移交且未核销的 V。裁定成立时按冻结订单快照逐量纲计算应核销量，核销实际持有的额度并释放多锁差额，持久记录已核销量及剩余缺口。缺口归零才置 `closed_recovered`。存在缺口则保持 `open` 并进入补锁或人工对账。裁定与关闭均在订单锁内校验当前争议号、状态及阶段。

   §4.2 和 §7.3-C 的阶段说明同时替换为「`lock_phase` 唯一允许 `pending`、`locked`、`repair_wait`、`closed`。挂起修复时记入 `repair_wait`，修复完成后回 `pending` 重算，所有关闭分支原子写 `closed` 并清空归属」。既然允许前一争议关闭后登记新争议，登记还须按稳定的渠道争议身份查历史审计记录，避免旧争议号在被新号覆盖后重放成新争议。[§4.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:173) · [§7.3-C](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:461)

2. **P0 · 渠道无单与旧发送者仍可发起可以同时成立。** CAS 赢者提交后暂停，Root 查到渠道无单并取消，新退款开始后旧赢者仍可恢复发送。人工确认线下退款也要与自动发送互斥。替换 §7.3-C 第 5–6 步的发送、取消与确认边界为：

   > 退款操作在事务 A 冻结执行方式 `channel` 或 `offline`。自动发送只领取 `channel` 操作。人工线下确认只处理 `offline` 操作。渠道成功凭证必须匹配该订单的商户、渠道交易号、退款操作号、实退金额和币种。已获得发送资格的渠道操作，仅在持有渠道明确的不可成功终态凭证，或同时证明原发送资格已永久失效且渠道无已受理或在途请求时，才允许取消并创建新操作。无法证明时保持 `refunding`，保留 V 并继续对账。发送资格永久失效必须能阻止原执行者恢复后发送。

   Proof 继续绑定操作号、动作和凭证。它证明操作授权，渠道证据证明资金结果。[§7.3-C 发送与终结](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:486) · [§7.4](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:548)

3. **P0 · 普通 Key 的工作台授权存在两套相反的合同。** 替换 §3.2 工作台 `/v1/*` 的 Coding Key 段，并同步 §6.2 第 4 项：

   > 已登记的 Coding API 路由收到 `sk-coding-` 后进入统一鉴权。工作台 Host 上 `scope_class=''` 一律返回 403。`site_api` 先检查绑定站点的生效配置，再要求工作台 Host 的 canonical 站点等于 `scope_site_key`。主站及兼容 Host 上已登记的入口，继续按绑定站点的静态规则授权。`GET /v1/models` 校验持久绑定归属及 `Protocols`，返回声明模型与网关上架模型的交集，免选池和余额校验。

   §6.2 的通用签发再补一句「API 站池只有在站点 active、`developer_api=true` 且本人池和协议均合格时才签发 `site_api`」。存量绑 API 站池的 Key 必须在启用授权前完成盘点，合格者回填作用域，不合格者停用。否则默认空 scope 的存量 Key 仍可能从主站进入普通分支。[§3.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:164) · [§6.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:375)

4. **P0 · 事务 B 的锁规则和无 hold 修复合同无法同时执行。** §5.1 禁止 `orders → holds`，C-2 却要求该顺序。C-2 还允许用仅含 `repair_waiting` 的 JSON 覆盖后续预检需要的 `grant_ids`。替换相关条款为：

   > 同一业务事务可按 `orders → batches（需要时）→ holds → grants` 单向加锁。清扫和修复由退出事务 B 后启动的独立事务执行。事务 B 回滚后，以订单和活动操作号复核仍处于冻结阶段，只合并写入 `repair_waiting`，保留 `grant_ids` 与既有冻结明细。修复 worker 同时消费带 `repair_pending` 的 hold，以及带稳定修复 ID、受影响 grant IDs 的未结修复台账。无 hold 项按 grant 查持久修复归属并核实可归属冻结量，无证据则保持冻结。核平与唯一完成事件同事务提交。修复挂账、结案和解冻都在同一组 grant 锁下检查。只有 `maybeReleaseReserveBlockTx` 可在三项条件均满足时复位冻结。

   §4.2 的分录枚举须同步列出正文实际写入的 `ledger_repair_done`、`repair_capture`、`dispute_event`。[§5.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:242) · [§5.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:301) · [§7.3-C 事务 B](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:486)

5. **P0 · 单条 allocation 的 H 下界不足以保护其他 hold。** 若当前 hold 剩余 30、另一活跃 hold 剩余 70，而 grant 的 H 已异常降至 70，当前谓词仍会放行并再扣 30。替换 §5.2 与 §5.3 的可核对判据为：

   > 持 grant 锁读取权威 H、有效未结 allocations 和具名修复归属，核对 H 等于所有可归属剩余冻结总额，并确认本 hold 的 allocation 齐全。任何缺失、超额或无法归属均退出常规结算，按修复流程保留原值。核对通过后只扣本 hold 的 `rem_i`。允许历史部分结算时，分录幂等键须区分已提交的历史动作与本次终结，并在本次终结重试中保持稳定。

   另将到期扫描候选改为「未分流且 `reserved`，并满足硬截止已到，或已请求取消且 `cancel_deadline > 0`、取消截止已到」。发布按 §4.3 拿齐含占位资产在内的全部锁后读实时钟，清扫在拿齐自身所需锁后裁决。[§5.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:263) · [§5.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:301) · [§8.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:601)

6. **P1 · 工作台 Origin 与登录末次复核须各有一条可执行规则。** §7.2 要求经过 `SessionCookieOriginGuard`，但 §3.1 将全局可信源限定为三个非工作台域名。§3.1 的 MFA 消费事务只复核 scope，§12 和 §13 则承诺两项密码策略均在前后执行。替换为：

   > 工作台会话路由统一以服务端解析的本站 canonical Origin 进行严格匹配，原生 Passport 继续使用其可信 Origin 列表。支付通知按专用回调 Host 与验签规则处理。无 MFA 和 MFA 均先查全局密码开关和用户密码策略，并在会话创建前重新校验两项策略及用户认证版本。MFA 在消费 flow 并创建会话的同一事务中完成末次校验。仅在事务成功后下发本站凭据。策略变更与签发使用可校验的版本或共享同步边界。

   [§3.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:93) · [§7.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:405) · [§12](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:752)

7. **P0 · W1 回切后的二次导入可能沿用旧余额。** W1 回切重启 Node，源库可继续变化。下次接管虽然校验新快照哈希，但 §9 对稳定 `legacy_uid` 按重复行处理，旧期初仍可能留在 Go 库。逐行核对可以阻断开闸，当前合同没有恢复到可再次导入的路径。替换 §10.2 的回切收尾并同步 §9：

   > 回切开闩成功且确认 Go 侧零业务增量后，在仍持有切流排他权时，将本轮导入批次的快照及对账结果归档，并撤销该批次的在线可用资格。再接管时只允许开闸至与最新 `source_sha256` 完整对账的导入批次。导入重试只有在源哈希及已存在的 grant 期初完全一致时才按幂等处理。旧批次的账本分录保持只追加，重新导入必须具备明确的批次隔离或等价的原子校正合同。

   §10.2 W2 第 1 步还须删去开头的反向锁序，统一为「发布、回滚、开闸均先锁 `apiduo_site_profiles`，再锁 `studio_sites`」。§10.1、§10.2 和 §12 的转换图须统一，明确中断回切是只允许完成回切，还是允许在重新取得接管证明后恢复 W1。[§9](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:647) · [§10.1–10.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:658)

8. **P1 · 支付交易号和重试判定有两个边界缺口。** §7.3-B 对新履约未明确拒绝空 `trade_no`，幂等函数将“非空”解释为“非 NULL”。锁内方案又允许在判定已履约前因写闸失败而退出。替换为「验签后的交易号必须为非空字符串。同一已履约判定锁内外均使用已验签交易号和精确分值。履约事务先按序锁站点并记录闸状态，再锁订单判定已履约。命中即返回 `success`，仅对仍需履约的 `pending` 订单执行写闸拒绝」。[§7.3-B](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:451)

本轮为只读文本审查，已完整读取 v7 和第 6 轮原文。以上裁决针对设计合同，未运行实现、迁移或三库验证。