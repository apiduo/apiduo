# 第 40 轮 Codex 全文无截断整体复核归档（2027-01-02）

说明：此前第 32–39 轮仅审查增量片段，且原设计文档多行超过 2,000–4,000 字节，单次 `sed` 55 行超出 shell 约 30KB 输出上限导致部分原文被截断。本轮将 v40 原文无损切分为 4 个行号标签折行视图（每行 ≤560 字节，60 行窗口 <10KB 绝不截断），分 4 个独立 Codex 会话完整通读全文并核对仓库源码。以下为 4 个分区报告原文（保留原始行号对应 v40）。

---

## 分区 A（原 L1–L352：§0–§3.2）

### P1

1. **L158、L300–305 — 工作台免 MFA 签发缺少必填的会话过期时间。** L300 的 `UserSession` 模板未设置 `ExpiresAt`，L304 仅写「补齐时间字段」。[model/user_session.go:143](/tmp/apiduo-unify-arch/model/user_session.go:143) 在补齐 `CreatedAt` 和 `LastActiveAt` 之前就拒绝 `ExpiresAt <= now`。五参数签名也没有来源可填模板里的 `IP` 和 `UserAgent`。**修订**为由 service 构造完整模板，再调用 `CreateStudioPasswordSession(ctx context.Context, canonicalHost string, sessionTemplate *UserSession) (*UserSession, error)`。模板显式填入 `ExpiresAt = now.Add(LoginSessionTTL).Unix()`、截断后的请求 IP 和 UA，以及已有会话字段。事务内从模板读取用户、版本和登录方式。

2. **L157–159、L307–315、L347 — 工作台会发出自身无法完成的 Passkey 挑战。** `StartLoginVerification` 会按账户状态返回 Passkey，且允许它成为唯一可用因子。工作台白名单只给出一个 `verify-login`，模型完成函数只收 `reqCode` 并调用 `VerifyStudioTwoFactorTx`，原生 Passkey 完成路由又按 L132、L334 拒绝工作台 flow。**修订**首发合同为只签发工作台支持的 `two_fa` 挑战，并在完成时校验 `method == two_fa`。账户要求 MFA、但没有工作台支持的可用因子时，明确返回验证不可用，禁止转入免 MFA 签发。源码见 [service/login_verification.go:62](/tmp/apiduo-unify-arch/service/login_verification.go:62)、[service/security_verification.go:356](/tmp/apiduo-unify-arch/service/security_verification.go:356)。

3. **L180、L184 对 L305、L315 — 工作台签发成功出口丢弃会话发布错误。** 原生两个出口返回 `publishCreatedUserSession` 的错误，工作台两个出口则固定返回 `&sessCopy, nil`。该函数可在确认会话已撤销或失效后返回 `ErrUserSessionInactive`。按工作台合同，service 仍会下发 Cookie 和 JWT。**修订**两个工作台出口为提交后检查发布结果，若返回错误则 `return nil, err`，仅在返回 `nil` 时签发客户端凭据。源码见 [model/user_session.go:166](/tmp/apiduo-unify-arch/model/user_session.go:166)。

4. **L269、L275、L277–278 — 受管配置 HTTP 写入口的上下文合同无法按文档实现。** L269 要求 `router` 调用未导出的 `model.mutateManagedOptionsBatchCtx`，Go 跨包访问无法编译。按 L277 调用公开版则退回 `context.Background()`，丢失 HTTP 取消和期限。**修订**为公开 `model.MutateManagedOptionsBatchWithContext(ctx context.Context, values map[string]string, expectedValues map[string]*string) error`，两个 HTTP 分支均传 `c.Request.Context()`，已有无上下文入口可保留为包装。

5. **L235、L238–245、L274–275 — 混批会按旧配置通过 Epay 校验，并在新配置上提交无效组合。** L274 在进入事务前从 `OptionMap` 取签名配置，事务只锁本次提交的普通键。初始为 MD5 且 RSA 密钥齐全时，切换到 RSA 与清空其中一个密钥可以各自在旧视图通过校验，随后相继提交，最终 RSA 缺少密钥。即使两笔写在 `optionWriteMu` 下串行，锁外已完成的校验也不会重跑。**修订**为任何 Epay 签名键变更均经同一写入口，在事务中锁定同一锚点并读取全部三个签名键，再合并、校验和提交。原生单键、原生批量与受管混批共用该规则。源码见 [payment_setting.go:121](/tmp/apiduo-unify-arch/setting/operation_setting/payment_setting.go:121)。

6. **L70、L75、L325 — Host 注册表合并内置与发布数据，破坏发布快照的路由真源。** 已发布站点按 L70 只读发布快照，但 L325 仍把内置 `hosts` 与发布 Host 一起用于路由。发布删除一个内置 Host 后，该 Host 仍可被内置条目命中，回滚也无法靠重发快照恢复指定 Host 集合。**修订**为每个站点先选唯一有效 Manifest，已发布读当前 revision，未发布读内置基线，再仅以有效 Manifest 的 `hosts` 建索引。环境兼容 Host 的映射不得覆盖站点已声明 Host。现有类型的字段位于 `SiteProfileDoc.Hosts`。见 [model/apiduo_site_profile.go:138](/tmp/apiduo-unify-arch/model/apiduo_site_profile.go:138)。

7. **L96、L325、L330、L343、L347 — 同站多 Host 可打开工作台，但次要 Host 无法登录或刷新。** `hosts` 允许多个精确 Host，现有校验只要求唯一的 `PublicOrigin` 属于其一。按 L343，次要 Host 发出的同源 POST 会因 Origin 与该单值不等而被拒绝，影响密码登录、MFA、刷新和登出。**修订**为首发工作台只登记一个可执行 Host，发布校验强制 `hosts` 恰有一项且等于 `public_origin` 的规范化 hostname。持久字段统一使用 `SiteManifest.PublicOrigin`，JSON 使用顶层 `public_origin`，公开 DTO 直接投影同一值，并按 L343 的默认端口规则规范化。源码见 [model/apiduo_site_profile.go:395](/tmp/apiduo-unify-arch/model/apiduo_site_profile.go:395)。

8. **L325–329、L349 对 L712、L715 — 下单生成的支付通知地址可能被 Host 守卫拒绝。** L712 直接用 `ServerAddress` 生成 `NotifyUrl`，但未登记 Host 会先被 L325 拒绝，工作台 Host 会被 L333 拒绝，兼容 Host 的基线白名单也可能先于回调特例拒绝新路径。**修订**为下单与入口共用 `ResolveStudioPayNotifyURL`，在创建支付单前校验最终 URL 属于已登记主站回调 Host。回调精确 GET/POST 在识别 Host 后、通用 policy 分流前单独判定，其余 Host 或方法返回 404。

9. **L325 对 L682 — 未登记 Host 的 `site-context` 响应合同冲突。** L325 在 API handler 前统一 404，L682 却承诺未命中站点时返回 `site_key=null`，该分支不可达。**修订**为未登记 Host 返回 404，已登记 Host 的 `GET /api/apiduo/site-context` 返回对应 canonical `site_key`，同步删除 §7.2 的 `null` 合同。

### P2

10. **L248–251、L264 对 L272 — 受管键空格变体的识别和校验顺序冲突。** L249 的正则拒绝空格，L264 要求尾空格变体命中受管分支，L272 又纳入前导空格变体，而 L250 的识别只去尾空格。**修订**为 HTTP 边界先按 ASCII 大小写折叠和末尾 U+0020 识别三键，命中即改为规范名、检查重复，再过白名单。前导空格和非 ASCII 一律拒绝，模型层只接受规范受管键名。

**核对证据。** `sed -n` 按最长 60 个视图行的窗口读至第 677 行，覆盖原 L1–L352。`grep -n` 和 `sed -n` 抽查确认，按 L117 与 L322 挂载后，根 Host 守卫先于 API 组守卫，R1–R3 和两个配置写路由都在挂载点之后注册。`/api/user/*` 的硬拒绝与 `/api/apiduo/studio/*` 白名单没有路径重叠。GORM v1.25.12 源码确认，显式 `Transaction` 在独占 `*sql.Conn` 上取得 `*sql.Tx`，`SkipDefaultTransaction:true` 会跳过写回调的隐式 `Begin`，符合 L171–172 与 L189 的连接身份校验。未执行集成测试。 [router/api-router.go:18](/tmp/apiduo-unify-arch/router/api-router.go:18) · [router/apiduo_routes.go:63](/tmp/apiduo-unify-arch/router/apiduo_routes.go:63) · [router/main.go:18](/tmp/apiduo-unify-arch/router/main.go:18)


---

## 分区 B（原 L353–L663：§4–§6）

**P0**

1. **L476–L484、L508、L517–L522：两套预扣顺序可形成死锁。** `CreateJob` 先插入 hold 再更新 grant，`ReserveTx` 则先更新 grant 再插入 hold。同一幂等键并发时，前者可以持有尚未提交的 hold 唯一键并等待 grant，后者的普通查询看不到未提交 hold，拿到 grant 后又在插入时等待该唯一键。统一为「先检查或插入全部目标 holds，再按 `grant_id ASC` 对每个 grant 执行一次汇总条件 UPDATE，最后写 allocations 与分录」。整单只执行一次这套顺序。
2. **L437–L444、L453：文件尚未持久化，数据库就可提交扣费。** `Rename` 成功后，断电仍可使文件内容或最终目录项丢失。数据库若已提交，回查只凭 batch、hold 和 asset 行就认定成功，用户已扣额度却取不到产物。统一为「暂存文件校验后 `Sync` → `Rename` → 同步受影响目录 → `CommitDelivery`」。文件持久化失败时禁止发布和捕获。

**P1**

3. **L438、L441–L443、L450–L455：当前 worker 可以把旧 worker 的占位资产一并发布。** 占位事务只检查 `settled_at IS NULL`，发布按 `batch_id + quarantined` 选全量，fence 只校验 batch。旧 worker 的占位可能尚未完成 `Rename`，也可能不在本次交付清单内。占位事务校验当前 fence 并保存 `owner_fence_token`。发布事务按显式 `asset_ids` 锁定并校验归属、fence 和文件就位，且仅将 `outputs_json` 引用的同一批 ID 改为 `private`。
4. **L376–L377、L600–L606、L614：修复只能保持已有的重放差额。** 若已证实孤儿冻结只存在于物化列，例如 `H=20`、分录重放 `H=0`、无未结 allocation，按 §5.3 释放 20 后，物化 `H=0`，重放却得 `H=-20`。普通 `repair_release` 和 `repair_capture` 应只处理重放账本已确认的冻结。对物化列漂移，锁内以已核实的重放值和归属证据校正物化列，追加零 delta 审计事件记录前后值，重放与归属均核平后才允许结案。
5. **L337–L342、L636–L640：Host 闸与 Relay 可校验不同的凭据。** Host 闸按 `Authorization` 中的 `site_api` Key 放行，但现有 `TokenAuth` 在 `/v1/models` 会用 `x-api-key`、`?key=` 或 `x-goog-api-key` 覆盖它，随后可进入普通网关令牌分支。工作台 `/v1/*` 应只解析一次 `Authorization`，将已验证的 Key 身份放入请求上下文，Relay 强制消费同一身份，并禁用该入口的旧凭据来源。 [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:589)
6. **L338、L638–L640：未登记路由的状态码和匹配维度冲突。** §3.2 对有效受限 Key 的未登记 `(method, path)` 返回 404，§6.2 只查 `URL.Path` 且规定返回 403。共用一张 `(method, path)` 精确表。工作台先识别普通 Key 并返回 403，再对受限 Key 的未登记入口返回 404，已登记入口才检查绑定站开关及 Host。
7. **L620、L633–L640：模型列表的提前返回漏掉现有账号禁用检查。** 按第①段直接放行时，现有鉴权链中的 `GetUserCache` 和 `UserStatusEnabled` 检查尚未执行。将 Key 状态、账号状态、站点能力、Host 和协议设为两类请求的共同前置校验。`GET /v1/models` 通过后只跳过选池、余额和计费，再进入受限模型列表 handler。 [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:798)
8. **L641–L642、L648–L650：选实际扣费池的时机早于其定价输入。** 第②段在模型与协议校验前要求按预估成本选池并冻结费率，而现有计费入口使用已解析的计费模型、估算 token 和 `preConsumedQuota`。鉴权层先完成路由、模型与协议校验，只把合格池 ID 集合传给计费链。由 `ApplySiteCreditBillingForRequest` 在预扣前从该集合选唯一实际扣费池，翻译冻结该池费率，搜索保留端点 `fixed()` 价。 [service/apiduo_site_pricing.go](/tmp/apiduo-unify-arch/service/apiduo_site_pricing.go:20)
9. **L489、L626–L631、L658–L659：关闭写闸时，模型层签发和吊销合同缺少统一检查。** 工作台签发 handler 检查 `write_gate`，模型层的签发条件却没有它，现有原生签发 handler 也直调同一模型方法。把本站写闸检查放进模型层的签发与吊销事务，先检查或锁 `studio_sites`，再写 Key。§6.4 的两个入口复用该合同。 [controller/apiduo_coding_plan.go](/tmp/apiduo-unify-arch/controller/apiduo_coding_plan.go:647)

**P2**

10. **L400、L508、L557：`operation_id` 的必填时机冲突。** `pending` 批次插入时已受 `NOT NULL UNIQUE` 约束，状态机却把首次生成放在转 `submitting` 的步骤。固定在 `CreateJob` 插入每个批次前生成并持久化不同的非空 `operation_id`，后续领取、提交和对账均只读复用。
11. **L470、L525–L531：终结子例程缺少计算捕获量的参数。** `CaptureRequest` 决定 `capture_i`，但 `settleHoldRowsLocked(tx, holdRow, lockedGrantRows, nowDB, mode)` 无法接收该请求。统一签名为 `settleHoldRowsLocked(tx *gorm.DB, locked LockedSettlement, nowDB int64, req SettlementRequest) (*SettleReceipt, error)`，其中 `locked` 带已锁 hold、grants 和 allocations，`req` 带模式及捕获请求或释放原因。
12. **L371、L534、L608：`settle_seq` 在修复终结时既要求递增又要求保持不变。** 统一为所有 `reserved → settled/released` 转换在终态 CAS 中递增一次。修复分录继续用 `repair_id` 派生键，重复结案不得再次递增。
13. **L374、L579、L593–L594：未结修复的复用分支允许修改只追加分录。** 删除 L579 中修改已有 `extra_json` 的选项。复用时保留原 `ledger_repair_open` 分录原样，新证据写关联 `repair_id` 的审计日志。
14. **L70、L75、L368、L419：Manifest 存储职责重复。** §2 指定 `SiteProfileRevision.Doc/ContentHash` 为已发布声明快照，`studio_sites` 又定义 `manifest_json/manifest_hash`，却没有定义写入、回滚或一致性合同。删除这两个重复列，`studio_sites` 保留运行态与切流字段，已发布 Manifest 统一从当前 revision 读取。

L377 的公式逐项验算通过。按 `(ΔU, ΔV, ΔH)`，预扣为 `(0,0,+r)`，捕获为 `(+c,0,-c)`，释放为 `(0,0,-r)`，退款锁定、核销、解锁分别为 `(0,+v,0)`、`(+v,-v,0)`、`(0,-v,0)`。两类修复分录沿用对应捕获和释放的结果。全文检索确认，三张明确禁止新增的表名只出现于 L419，`studio_user` 无命中。


---

## 分区 C（原 L664–L1000：§7–§8）

## P0

1. **线下领取只能防止重复领取，无法防止重复出款｜L735、L807、L816、L825–826。** `claim-offline` 只对本地订单做 CAS，真正出款仍由人工在机构侧执行。若转账超时后重试，而机构允许同一商户单号或附言对应两笔转账，两笔都能扣款。事后验签和凭证去重最多确认其中一笔，另一笔现金已付出。**修改**：线下门禁必须验证机构按 `(issuer, payer_account, out_refund_no)` 强制出款幂等，并可按同一键查单。人工只能审批或提交该唯一机构指令。仅支持自由转账附言的机构保持关闭。

## P1

2. **渠道领取后、发请求前崩溃，会永久冻结退款｜L740、L808、L819。** 提交 `refunding` 后进程可能尚未发送就退出。重启只能查单，渠道无单不能失败退役，取消也被拒绝。**修改**：领取事务原子写入持久发送记录，冻结请求体和 `out_refund_no`。恢复时使用同一请求号和同一请求体幂等补送，直到查到受理或不可逆失败。无法保证该语义的渠道保持关闭。

3. **支付回调的允许 Host 与实际路由决策不一致｜L325–328、L349、L678、L705、L712、L715。** `ServerAddress` 若指向已登记的兼容 Host，符合 L349 的「已登记且非工作台」条件，但 L328 会把新增回调按基线外路径拒绝。若指向未登记 Host，下单仍会生成必定收到 404 的回调地址。**修改**：在 Host 注册表命中后、各 policy 常规分支前，对精确 GET/POST 回调做独立分流。只有已登记、非 `studio` 且命中回调白名单的 Host 放行并豁免 Origin，其余返回 404。下单前以同一谓词校验实际 `NotifyUrl`，从已验证 URL 的规范化 origin 构造回调地址。

4. **PAT 声明在匿名工作台路由上没有执行点｜L678、L683–686、L702、L705、L715。** `accessTokenSessionRule` 是 PAT 拒绝规则。现有 `/api` 上的 `AccessTokenAudit()` 只审计并继续，路由规则由 dashboard 鉴权链显式执行。匿名 handler 和专用回调没有这条鉴权链，单加 `init()` 声明不会拒绝 PAT。**修改**：给登录、二次验证、刷新、退出、候补名单挂显式的 PAT 拒绝守卫，保留无凭据访问及各自的 Cookie 要求。受保护路由由 `StudioSessionAuth` 明确拒绝 PAT。GET/POST 回调单列「不接受 PAT 鉴权，只认渠道签名」，并写明对应的路由规则和执行点。源码见 [router/api-router.go](/tmp/apiduo-unify-arch/router/api-router.go:18)、[middleware/audit.go](/tmp/apiduo-unify-arch/middleware/audit.go:276)、[middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:324)。

5. **下单唯一索引缺少对应的幂等执行合同｜L395–396、L699、L710–712。** 订单要求 `idempotency_key NOT NULL`，但入口未定义键来源、同键异参或提交后响应丢失的行为。若用空串占位，同站同用户第二笔订单会撞唯一键。若每次生成新键，重试会创建第二笔可支付订单。**修改**：要求 `Idempotency-Key`，在 `(site_key,user_id,idempotency_key)` 下保存规范化请求摘要。同键同摘要返回原 `trade_no` 和可重建的原支付参数，异摘要返回 `409 IDEMPOTENCY_CONFLICT`。唯一键并发冲突后回滚重读，再走同一判定。重放在新单价格和开闸检查之前执行。

6. **争议首次登记违反全局锁序，并允许在未履约订单上登记｜L728、L759、L855、L865–867、L1158。** 登记先插入 ledger，再冻结 grants，形成 `orders → ledger → grants`。零净额分支也没有锁齐闭包 grants 就调用解冻检查。正净额分支未要求订单已履约，可能先提交 open 争议，随后支付履约又发出尚未冻结的 grants。**修改**：历史回执查重后，新登记在订单锁内要求 `paid_at IS NOT NULL` 且存在已履约的渠道交易号。接着按 `id ASC` 锁齐相关 grant 闭包并复核，再写登记分录、冻结或关闭。退款和争议的所有关闭调用方也应按 L759 传入完整闭包。

7. **多轮争议撤销只释放 V，已经核销进 U 的额度永久留在 U｜L755、L916–917、L928–933。** 首轮成立可以核销一部分并保持 open。后续撤销只释放剩余 V，用户被先前轮次扣掉的额度无法恢复。后续降低净额也只把 `targetQty - recoveredQty` 截到零，已多扣的部分仍留在 U。**修改**：按 `(dispute_id, grant_id)` 持久记录净核销量。撤销时全额冲回本争议累计核销，净额下调时冲回超出新逐量纲目标的部分。使用有唯一幂等键的反向分录更新 U、累计量与回执，同事务关闭或保留 open。

8. **多量纲争议的折算分母与分摊权重不一致｜L846–852、L904、L931–932。** 订单 100 分，两个等权量纲各发 100 单位。全额拒付时各分得 50 分，但现公式各核销 50 单位就判定足额，合计留下原套餐一半权益。**修改**：先将订单金额按冻结权重分配成各量纲的 `basisFen[u]`，满足总和等于 `order.AmountFen`。再用同一份面额分配争议净额，保证 `shareFen[u] <= basisFen[u]`。目标量统一用 `ceilDiv(grantedQtyTotal[u]*shareFen[u], basisFen[u])`，覆盖分用同一 `basisFen[u]` 反算。全额拒付测试须断言所有承担现金面额的量纲都达到原发放量，并明确零分面额的处理。

9. **退款与争议读取的发放集合没有可落地的唯一来源｜L369、L393–395、L728、L769、L773–775、L793、L796、L846、L876。** 工作流读取 `order.grant_ids`，订单 DDL 没有该字段。履约会发跨站赠送，但快照未冻结这些实际发放量如何进入 `sku_snapshot_json.grants`，也未定义 `refund_unit_fen[u]` 的来源。结果可能是退款锁了赠送 grant，计价分母却不含该数量。**修改**：统一用履约事务写入的 `studio_grants.order_id` 查全订单发放行，包含赠送站。冻结 `sku_snapshot_json.grants` 的逐量纲 `qty`、`unit_price_fen` 和 `refund_unit_fen`，明确赠送量是否具有退款价值。事务 A 的 `refund_shortfall_json.grant_ids` 只保存当次退款冻结的 ID 集合。

10. **退款历史回执会被现行机构门禁截断，且停用机构会封死在途确认｜L729、L764–768、L804、L816–820。** 门禁在历史查重之前执行，换配置或停用后，已退役操作的同参重放会从原回执变成 503。已实际出款的在途操作也可能因同一个 `enabled` 被关闭而无法入账。**修改**：通过鉴权和 Proof 后，先在订单锁下查历史及活动回执，只对全新操作执行接单门禁。分开管理 `accept_new` 与历史证据核验资格。按操作冻结核验配置版本，保留旧版本的确认能力直至在途退款退役。

11. **队列硬上限在并发下可被突破｜L508、L984。** `READ COMMITTED` 下在事务开头做普通计数，多个请求能同时看到最后一个空位，并各自继续 `ReserveTx`。**修改**：用现有 `studio_sites` 行锁串行化同站准入，在持锁后完成幂等查重、站点与用户计数、建单和预扣。计数达到上限即返回 429，整笔事务保持零冻结。

## P2

12. **支付与 Proof 的 Go 调用签名需要修正｜L722、L939。** `isAlreadyFulfilledCallback(order, verifiedChannelTxn string, paidFen int64)` 把 `order` 声明为 `string`，函数体却读取订单字段。`Context: common.Marshal(...)` 也无法放入结构体字段，因为 `Marshal` 返回两个值。**修改**：统一为 `isAlreadyFulfilledCallback(order *StudioOrder, verifiedChannelTxn string, paidFen int64) bool`。先执行 `contextJSON, err := common.Marshal(proofContext)` 并处理错误，再构造 `VerificationOperation{Scope: scope, Context: contextJSON}`。源码见 [common/json.go](/tmp/apiduo-unify-arch/common/json.go:94)。

13. **退款凭证身份的编码规则与列约束冲突｜L395、L742–749、L816–817、L826–829。** 原始机构字段无 ASCII 或总长上限，却要写 `asciiKey(191)`。直接用冒号拼接也无法区分字段内部的冒号。适配器与终结代码各自拼接时，规范化差异还会改变去重键。**修改**：由账本层用同一个函数规范化并编码固定字段元组，对规范编码做 SHA-256。`refund_voucher_claim:<hash>` 用于全局去重，订单 `refund_voucher_uid` 固定存 64 位小写 hex，完整字段留在审计 JSON。

14. **争议关闭后的登记回执形状与 open 时不一致｜L755、L757、L860–861、L864–866、L961。** 关闭归档从登记列复制 `{external_dispute_id, request_sha256, result}`，open 重放返回 `.result`，关闭后却直接返回归档的 `registration_receipt`。**修改**：归档 `registration_receipt` 统一只保存原始 `regReceipt`，摘要单独存 `registration_request_sha256`。两条重放路径都返回同一 `regReceipt`。

15. **退款二分和覆盖验算有整数边界及变量定义缺口｜L795–799、L828。** `mid = (lo + hi + 1) / 2` 在合法 `int64` 数量接近上界时会溢出。`full_compensated` 也未给公共门槛引用的 `Qlock` 定义，跨量纲数量之和没有计价语义。**修改**：用 `mid := hi - (hi-lo)/2` 取上中位数。公共门槛只要求 `locked_grants` 非空且每行 `locked > 0`。`locked_total_qty` 只供单量纲 `proportional` 累计，`full_compensated` 按 `locked_qty_by_unit` 归档，`coverage_fen` 统一为本次实际应付分值。

16. **Canvas 路由表没有列出可直接作为白名单的五个键｜L335、L341–348、L678、L701。** **修改**：逐行声明 `GET /canvas/projects`、`POST /canvas/projects`、`GET /canvas/projects/:id`、`PUT /canvas/projects/:id`、`DELETE /canvas/projects/:id`，均加完整 `/api/apiduo/studio` 前缀并使用 `accessTokenSessionRule`。三个写方法要求本站 canonical Origin 和开闸，两个 GET 不要求 Origin。注册、Host 白名单与 PAT 测试使用相同的方法和模板。


---

## 分区 D（原 L1001–L1183：§9–§13）

### P0

1. **发布事务会等待自身持有的行锁（L1104、L478）。** L1104 要求先在外层事务锁 `apiduo_site_profiles`，再调用现有 `PublishSiteProfile`。源码在 `model/apiduo_site_profile.go:1205、1211–1213` 通过根 `DB` 另开事务，再锁同一行。外层等待函数返回，内层等待外层释放行锁，发布只能等超时或取消。`RollbackSiteProfile` 也自行开事务（同文件 1375、1380–1382）。**修改**：发布和配置回滚各自只开一次事务，在该事务内按 `apiduo_site_profiles → studio_sites` 加锁并完成写入。已有事务的调用方使用接收 `tx` 的内部实现，所有读写沿用该 `tx`。

### P1

2. **回切开闩提交后，原脚本无法续跑（L1086、L1093、L1113–L1116）。** L1086 允许中断后继续回切到 Node 或恢复 W1。原回切脚本每次都先执行 `w1_stopped → cutover_rollback_in_progress`，崩溃后重跑会因 `RowsAffected=0` 退出。普通接管步骤 c 只处理 `legacy_node` 和 `w1_stopped`。此外，L1115 的收尾 CAS 没完整写出 L1080 的前驱。**修改**：取得 `flock` 后先读状态，`w1_stopped` 执行开闩，`cutover_rollback_in_progress` 按显式恢复操作继续回切或进入 L1116，`go_live` 直接拒绝。开闩与两个收尾 CAS 均绑定各自的前驱、`write_gate='closed'` 和 `write_opened_at=0`。继续回切时，按持久撤销凭据跳过已提交的撤销，并重验 nginx、Node 和源库状态后再收尾。

3. **相同源哈希下，同轮重试与新接管无法按现有字段可靠区分（L1047、L1065、L1093、L1114–L1116）。** 直接回切只明确归档撤销的 grant，收尾只改 `cutover_mode`。尤其是零 grant 批次，回到 `legacy_node` 后可能仍保留旧 `completed` 和旧活动批次指针。再次停源若数据无变化，步骤 c 可复用旧批次，与 L1047 要求新周期分配新 ID 冲突。**修改**：将本轮终止持久化为批次级状态，零 grant 同样记录；完成回切的事务应归档旧 `current_batch`、清除活动指针，再 CAS 到 `legacy_node`。只有仍处于同一持久接管或恢复周期、且哈希匹配的运行才复用 ID。重新快照允许算出相同哈希。

4. **撤销检查先过滤 `active`，可漏过带消耗或冻结的旧批次行（L1053、L1057、L1063、L1114、L1116）。** 三条撤销路径只锁 `active`，其余状态在检查 `U/H/V` 前已被排除。旧批次若存在 `exhausted` 且 `U>0` 的行，即使没有新增 orders/jobs/holds，仍可通过零消耗检查。此时 W2 的残留检查也只看 `active`。**修改**：对待撤销批次按本站、批次 ID 锁定全部状态的行。已撤销行须与本批撤销凭据相符；其余行先校验状态和 `U=H=V=0`，遇 `exhausted`、`expired` 或任何非零桶即中止；只有核验通过的 `active` 行可转为 `superseded`。

5. **W2 可以拿旧验证证明打开新配置（L1095–L1096、L1103–L1110）。** W1 公网验证后生成的证明绑定源批次和 nginx 配置哈希，但未绑定被验证的配置修订。W2 只比较请求中的 `expected_lock_revision` 与当前修订。W1 完成后若发布了新配置，Root 可以拿当前修订和旧证明来开闸，行锁只防止开闸事务期间插入新发布。**修改**：证明固定包含 `site_key`、`verified_lock_revision`、`nginx_config_sha256`、`upstream_target`、`gateway_version` 及源批次信息。正常接管及恢复 W1 的 CAS 在持锁时复核已验证修订；W2 要求证明修订、请求修订与锁内当前修订三者相等。配置变化后重新验证并更新证明。

6. **共享核验函数的事务所有权矛盾（L1055–L1062、L1093、L1109–L1110、L1116）。** L1061 把“提交只读事务”写在 `verifyCompletedImportBatchTx` 的成功路径，而开闸和恢复 W1 需要函数返回后继续在原事务持锁执行 CAS。函数若提交，锁已释放。**修改**：`verifyCompletedImportBatchTx(tx, siteKey, expectedBatchID, expectedSourceSHA, snapshot) (bool, error)` 只读且从不提交或回滚。`true,nil` 表示一致，`false,nil` 表示业务证据不一致，非空 `error` 原样中止。只有导入重放收到 `false,nil` 才继续做 L1062 的凭据探测，提交和回滚均由调用者负责。

7. **阶段 2 的强制门禁依赖未纳入该阶段的 WP6（L1125、L1131–L1133、L1140–L1146）。** L1131 要求通过导入、回切崩溃、步骤 c 重跑和 W2 开闸测试，这些能力归属 WP6，但阶段 2 范围没有列 WP6。`user_domain_studio` 又同时列入 WP5 和阶段 4。**修改**：明确阶段 1 交付 WP1 及供 WP2 联调的 `/api/apiduo/studio/auth/*` 合同；阶段 2 允许 WP2 按合同并行，WP3 先交付账本合同供 WP4/WP5，集成退款门禁在 WP5 就绪后执行，并纳入 WP6 的导入、回切与开闸演练；阶段 3 执行 WP6 的逐站生产切流；`user_domain_studio` 明确在阶段 4 切换读源。L1125 保持 Node 承载，L1132 才逐站切流，两者没有上线顺序冲突。

8. **会话事务摘要给出了会绕过 SQLite 独占连接的入口（L1155 对 L169–L172、L1172）。** L1155 的“三库 `DB.Transaction`”与同段后半和正文的 SQLite 分流相冲突。`runSQLiteConnTx` 内部确实调用 GORM `Transaction`，但接收者是绑定显式 `*sql.Conn` 的 `iso`。SQLite 若直接走根 `DB.Transaction`，提交失败后的连接淘汰保证会失效。**修改**：统一为 MySQL/PG 调 `rootDB.WithContext(baseCtx).Transaction(body, &sql.TxOptions{Isolation: sql.LevelReadCommitted})`，SQLite 调 `runSQLiteConnTx(rootDB, baseCtx, body)`。

9. **阶段 1 的 DSN 门禁漏掉会跳过 `_txlock` 的参数（L1124 对 L170、L1172）。** 按 L1124 验收，`_txlock=immediate` 与 WAL 都存在就可能放行；正文明确当前驱动解析合法且非空的 `_time_format` 时会提前返回，跳过 `_txlock`。**修改**：在 L1124 写明建池前拒绝非空 `_time_format`、拒绝显式非 `immediate` 和非 WAL，并保留建池后实际 WAL 检查。验收覆盖三参数同时出现时拒启。

10. **退款和争议摘要误写了 `reserve_blocked` 的唯一写入口（L1162 对 L593、L759、L1177）。** L1162 写整个字段只由 `maybeReleaseReserveBlockTx` 写，修复登记却必须写 `true`，否则不能在登记提交时冻结相应 grant。**修改**：限定 `maybeReleaseReserveBlockTx` 是唯一将字段写为 `false` 的入口；有关联订单时先确认无活动退款、无 open 争议，再确认三类修复覆盖全部未命中。修复登记等正文规定的冻结路径可以写 `true`。

### P2

11. **说明分录存在性探测混用了分录类型和键前缀（L1181 对 L1022、L1059、L1062、L1064、L1163）。** L1181 前半正确写 `ledger:migrate:`，停机守卫却写成“`migrate_snapshot` 区间分录”。按后者构造键区间会漏掉只剩说明分录的半完成批次。**修改**：存在性与集合核验共用 `p2 = "ledger:migrate:" + siteKey + ":" + batchID + ":ledger_entries:"`，区间为 `[p2, prefixUpper(p2))`。`migrate_snapshot` 只作 `entry_type`，在逐条核验时和 `ref_type='migrate_audit'` 一起检查。

12. **争议新增锁量门禁漏掉永不过期的 grant（L1127 对 L898、L901、L1180）。** 门禁只写 `expires_at > nowDB`，按此实现会排除 `expires_at IS NULL` 的合法 grant，低估试算覆盖并漏锁 V。**修改**：试算与条件 UPDATE 均使用 `status='active' AND (expires_at IS NULL OR expires_at > ?)`，绑定同一个分类器返回的 `nowDB`，同时保留其余资格谓词；门禁覆盖 NULL、已过期和未来到期三类。

13. **R3 摘要把响应头与 Cookie 剥离移到了错误的时点（L1155 对 L139–L140、L1182）。** 摘要写进入守卫即设 `no-store`，并写剥离异 SID Cookie 后再查 Bearer scope。正文要求 CT 与 Origin 预检通过后设置响应头，Bearer scope 通过后才剥离 Cookie。**修改**：统一为 CT → Origin → 设置 `Cache-Control: no-store` → 校验 SID mismatch 与目标 scope → 按 SID 保留或剥离 Cookie → 放行。未接受 Bearer 时先删 `Authorization`，再进入 Cookie 分支。


---

