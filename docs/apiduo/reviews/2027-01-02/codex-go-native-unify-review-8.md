# Codex 对抗审查第 8 轮原文（会话 01a2d2b7-6dd4-7a01-ae6e-69eb537de46d，模型 gpt-6.2-sol，2027-01-02）

**NO-GO。** v8 已统一受限 Key 的 Host 授权和支付回调重试判定，但退款取消仍有相反的接口合同，争议可在剩余金额未收回时关单，账本修复与 W1 恢复也各有无法按正文完成的路径。

## 8 项核查

| # | 状态 | 核查结果 |
|---|---|---|
| 1. 争议净额与归属 | **未闭环** | 现金退款抵扣、历史争议号查重、真实 V 移交与审计均已落文。部分覆盖可进入 `locked`，全量补锁成功反而缺少阶段转换。裁定未明确扣除历史已核销量，且定额幂等键不能区分后续裁定。正数净额还可能被向下取整成零件额度，进入 `closed_recovered`。 |
| 2. 退款方式与迟到发送 | **未闭环** | 事务 A 冻结方式、发送 CAS 和恢复只查单已写明。§7.4 仍授权凭无单证明取消未决单，直接冲突于 C-4 的 409。C-0 还留有把在途操作改方式的表述。线下模式排除了自动发送者，但人工转账与取消之间缺少持久互斥。 |
| 3. 普通 Key 与 Host | **通过** | §3.2、§6.2、§12–13 对已登记入口一致。工作台普通 Key 一律 403，无普通 Key 白名单残留。`site_api` 校验绑定 Host，主站与兼容入口按绑定站授权，签发四条件及存量回填或停用均已写明。§3.2 末句另有把工作台路由过滤扩到全 Host 的口径冲突。 |
| 4. 锁序与无 hold 修复 | **部分通过** | 单调锁序、独立事务、合并保留 `grant_ids`、双载体消费和同事务结案均已写明，所核对的分录类型均已入枚举。`repair_capture=(0,+c,0)` 代入公式，得到 `ΔU=+c、ΔV=0、ΔH=-c`，与实际一致。仍有锁序冲突及修复键碰撞。 |
| 5. 同 grant 其他 hold 的 H | **部分通过** | `H == Σ(全部 reserved hold 的剩余 allocation)`、`rem_i` 结算、累加更新、取消截止扫描与布尔绑定已写明。仍缺权威读语义、逐行非负与分摊完整性约束，历史部分结算也可能撞本次终结键。 |
| 6. B 类修复 | **部分通过** | 分流保留原始证据，常规扫描与未结修复分别验收。worker 可在确证部分 H 后把整条 allocation 标平，且修复路径未统一收口关联非终态 batch。争议遇孤儿 H 也缺登记修复的明确路径。 |
| 7. W1 回切与二次导入 | **未闭环** | 五条转换边、开闸锁序和有效批次对账一致。§9 映射表仍要求旧礼包键，批次 ID 只依赖源哈希，源未变时二次导入会撞已撤销行。中断回切恢复 W1 需要重新导入，导入器却只接受 `legacy_node`。 |
| 8. 支付、MFA 与 Origin | **部分通过** | 支付交易号、锁内外同参、已履约优先及同 client 冻结均闭环。§7.2 已移除原生 Origin 中间件。密码开关缺行时回落内存，首次写入与会话签发没有共享行锁。§3.2 的 Origin 豁免仍以 Bearer 前缀触发，范围大于 §7.2 的 Coding API 豁免。 |

## 剩余合同缺陷与替换文字

**1. P0 · §7.3-C-5/6：正数争议净额可以关成已收回，分轮裁定也无法稳定重放。** 例如原价 100 分、发放 3 个单位，比例退款确认 66 分，争议净额为 99 分，余 33 分按现有公式折为 `floor(3×33/100)=0`。空持有即可满足零目标。另一次裁定若重入同一 grant，`dispute_settle` 与 `dispute_unlock_extra` 的键均与上一轮相同。退款状态 `refunded` 也包含比例退款，不能作为整单实退的凭据。 [裁定与补锁](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:565)

> 登记、退款终结、补锁和裁定均在订单锁内以已确认现金退款累计额计算 `uncoveredFen`，包括 `proportional` 成功单。`uncoveredFen=0` 时释放本争议实持 V 并关闭为 `closed_refunded`。正数净额按冻结快照逐量纲生成目标量，明确取整余差的归属。取整后仍有未覆盖分值或折算无法确定时，持久记录差额并保持 open。
>
> 补锁与裁定统一按 `remainingQty[unit] = max(0, targetQty[unit] - recoveredQty[unit])` 执行。补锁再扣除该量纲实持 V。真实移交后一律回 `pending` 重算。完成当轮补锁评估后，足额和部分覆盖均写 `locked`，并记录实际覆盖和缺口。裁定以绑定请求摘要的唯一 `resolution_id` 区分提交轮次，同轮重试返回已提交结果。核销键与 `unlock_extra` 键均包含 `external_dispute_id、resolution_id、grant_id`。同事务累计实际核销、释放多锁 V、更新归属。逐量纲剩余量与未覆盖分值均归零才写 `closed_recovered`，否则保持 open，回 `pending` 或进入人工追偿。

**2. P0 · §4.2、§7.3-C、§7.4：取消接口和终结函数须共用同一资金边界。** CAS 赢者提交后可以暂停。HTTP 超时只约束已经开始的调用，§7.4 的无单取消仍能放行新操作。线下转账也有类似的人工窗口。 [取消接口冻结表](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:615)

> `exec_mode` 在事务 A 冻结至该操作退役。取消与领取发送权使用同一订单锁及活动操作号。`channel` 仅在未领取发送权的 `refund_freezing/refund_pending` 可取消，进入 `refunding` 后取消一律返回 409。统一终结函数只接受匹配冻结商户、原渠道交易、退款操作号和币种的官方不可逆失败终态来结束该阶段。渠道无单、处理中及超时均保留原操作和 V。自动与人工成功终结均校验匹配该操作的官方成功结果及实退金额。
>
> `offline` 保持独立人工执行。Root 转账前须在订单锁内将该操作登记为已领取线下执行权，登记后进入 `refunding`，取消返回 409。凭该操作的实转凭证确认成功，或凭可核验的不可再执行结果结束失败。凭证占用与退款终结同事务执行，采用可跨订单串行化的唯一约束。删除字段说明和接口表中允许在途改方式、凭无单取消及依赖执行者不暂停的条款。

**3. P1 · §4.2、§5.2–5.3、C-3/C-6：补齐 H 归属的权威读取、修复完成条件和操作身份。** 例如一个 hold 的 `rem=100`，只证实其中 30 属于该 hold，不能用这 30 的桶变动把 100 的 allocation 标平。同一次修复若对同一 grant 既捕获又释放，正文示例会复用 `repair_move:<repair_id>:<grantID>`。同组 grant 的第二轮异常也会复用上一轮已经完成的 `repair_id`。 [常规归属核对](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:310) · [修复收口](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:369)

> 先无锁发现关联键，再依次锁所需订单、batch、hold、grant，最后锁需修改的 allocation。持 grant 锁后以当前已提交状态加本事务写入复核归属，避免使用锁前旧快照，并禁止核对查询逆序取得其他 hold 锁。核对预扣归属清单完整、每条剩余量非负及 H 总量守恒。常规最终结算使用独立于历史部分动作的稳定终结键。提交结果未知时回查持久终态及回执，统一核对桶、allocation 与分录。
>
> Hold 修复只有在全部剩余 allocation 均已找到可验证归属和处理依据、扣减后仍足额保留其他 hold 的 H 时，才原子更新 H、U、allocation、平衡分录与完成事件。有关联非终态 batch 的修复还须在同一事务按证据收口 batch 并清除旧发布资格。任何部分仍无法核对时保持分流和原始证据。捕获与释放分录键分别包含 `repair_id、grant_id、entry_type`。同一未结异常在 grant 锁下复用修复项，同一组 grant 再次异常分配新的修复 ID。
>
> 退款和争议预检均把硬截止与取消截止纳入到期判定。遇到期 hold，结束当前事务后调用独立清扫。遇孤儿 H，回滚业务事务，在新事务先锁订单复核当前操作，再锁 grants 登记修复，保留既有 JSON 字段。争议对关联未结修复全部完成后才从 `repair_wait` 回 `pending`。结案与解冻在 grant 锁下复核；需要订单锁的解冻另开按 `orders → grants` 排序的事务。

**4. P1 · §4.2、§9、§10.1–10.2：当前二次接管合同无法处理源快照未变或回切中断。** 回切已将批次 A 永久标记 `superseded`，源快照没变化时仍派生 A，插入会撞旧键。若卡在 `cutover_rollback_in_progress`，恢复 W1 要求重导，导入器却拒绝该前驱。 [导入与回切合同](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:700) · [恢复 W1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:758)

> 在站点排他锁下为每次接管创建并持久化独立 `import_batch_id`，绑定 `site_key` 和完整 `source_sha256`。同轮重试复用该 ID，已撤销批次后的新接管分配新 ID，即使源哈希相同。导入行统一使用 `mig:<import_batch_id>:quota_grants:<源id>`，新手礼另写可空唯一列 `signup_gift_key`。回切事务先核验零消耗和零业务增量，再撤销旧批次、清礼包键并写审计。新批次插入后按分录的 `grant_id` 重放各自唯一的期初。同步替换 §9 映射表及 §4.2 中的旧键和先插后清规则。
>
> 导入器允许正常接管的 `legacy_node`，以及恢复 W1 的 `cutover_rollback_in_progress`。后者须持站点排他锁，核验零业务增量与关闸状态，确认源 Node 已停且源写入已冻结，生成最新快照后导入有效新批次。重新对账、切 Go、生成并绑定新接管证明后，才 CAS 回 `w1_stopped`。开闸继续先锁 profile 再锁 site，验证有效批次及最新快照。

**5. P1 · §3.1–3.2、§7.2：把密码策略与 Origin 的同步边界写成可执行规则。** 查不到配置行时没有可供 PostgreSQL 行锁串行化的对象，配置首次写入可以与签发交错。仅识别请求头前缀也不足以证明请求走无 Cookie 的 Coding API。 [末次复核](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:126) · [Origin 规则](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:154)

> 启用工作台登录前先持久化密码开关行。所有开关变更与无 MFA/MFA 签发使用同一持久同步对象，缺行时拒绝签发。会话事务锁读开关及用户的认证版本和状态，在同一事务复核用户密码策略；改变该策略的写路径也经过共享同步边界。MFA 在同一事务消费 flow 并创建会话，提交后签发本站凭据。
>
> `SiteAccessGuard` 对工作台会话写路由按已解析站点的 canonical `public_origin` 严格校验。Origin 豁免仅适用于主站专用验签回调，以及已登记且只接受 Coding Key、完全不读 Cookie 的 `(method, route)`。主站及兼容 Host 的路由可达性分别沿用各自政策，受限 Key 在已登记入口走统一鉴权。

## 文案级残留

- 删除重复的 §7.4 标题和 §5.3「是否写 `manifest_json`」的草稿问句。
- 将 C-0 的成功前置校验引用改为 C-5，将 §4.2 的发送与取消引用改为 C-4。§5.3 的发布截止描述直接引用 §4.3 步骤④，明确拿齐资产占位行锁后再读实时钟。

已用 `wc -l` 确认文档 819 行，以分段 `sed` 完整读取第 7 轮原文和 v8，并用 `rg -n` 复核冲突条款。本轮结论基于只读设计审查。