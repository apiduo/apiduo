# 第 41 轮 Codex 全文无截断复核归档（针对 v41）

说明：针对 v41（commit `47adb527c`）按 4 个无损视图分区复核。A、B、D 三区完成逐行通读并给出 FAIL 清单；C 区因 Codex 自行触发仓库 OWASP 阅读门未完成核验（0 工具调用），第 42 轮对 C 区明确合规阅读预算后补跑。

---

## 分区 A

FAIL

使用 `wc -l` 确认 partA 共 705 个视图行，按每次最多 60 行的 `sed -n` 窗口读完第 1–705 行，覆盖 v41 原 L1–L365。另用 `grep -n` 与 `sed -n` 核对了 Go 源码和相关跨节条款。本轮为设计复核，未执行编译或三库集成测试。以下行号均为 v41 原行号。

### P0

1. **L349–352、L362、L651–652 — Host 守卫校验的 Key 与 Relay 实际采用的 Key 仍可不同。** L362 在 `TokenAuth` 开头恢复已核验的 `Authorization`，但紧随其后的 `applyWebSocketSubprotocolAuthorization` 仍可覆盖它。覆盖后的凭据若走普通 Token 分支，也不会经过 §6.2 的 Coding Key 范围闸。 [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:589) · [WebSocket 凭据来源](/tmp/apiduo-unify-arch/middleware/auth.go:847)

   **替换 L362 的鉴权收口描述。**「若上下文已有 Host 守卫核验的 Key，`TokenAuth` 直接用该 Key 调用 Coding Key 鉴权并返回。WebSocket 子协议、Header、query 和兼容凭据来源只在上下文没有已核验 Key 时解析。该改动落入既有标记块，并将 `middleware/auth.go` 计入 L298–304、L331 和阶段门禁的预算实测。」

2. **L317、L326–328 — TOTP 防重放与锁定检查没有原子闭环。** `totp.Validate` 接受相邻时间步，L317 却只记录服务器当前步，同一个相邻步验证码可跨步再次通过。普通读 `LockedUntil` 后，CAS 只比较 `last_used_at`，并发失败事务刚建立的锁定也可能被成功路径越过。原生成功路径还会把 `last_used_at` 写为实际使用时间，直接复用该列作为匹配步会混用两种语义。 [model/twofa.go](/tmp/apiduo-unify-arch/model/twofa.go:14) · [失败锁定更新](/tmp/apiduo-unify-arch/model/twofa.go:84) · [原生成功更新](/tmp/apiduo-unify-arch/model/twofa.go:277)

   **替换 L317 的校验与更新规则。**「按既定顺序锁同一用户的 2FA 行，在锁内复核启用和锁定状态。逐个验证允许的时间步，取实际匹配步，由原生和工作台 TOTP 登录共用独立的单调消费步字段。工作台在签发事务内推进匹配步、更新使用时间并清除失败状态。错码在签发回滚后独立记录一次，锁定、重放和存储错误分别处理。」

3. **L777、L937、L948、L952–954 — 冲回分录正确，逐 grant 的冲回余额没有同步扣减。** `(+u,-u,0)` 按 L402 重放确实只减少 `U`。但 L952 只更新 `recoveredQtyAfter`，L954 未要求把冲回量扣出 `charged_grants`。若裁定后仍 open，下一轮撤销会按旧明细再次扣 `amount_used`，可能扣掉正常消费。L948 的候选净额归零分支只释放 `V`，也会在净额下调至零时遗留先前扣入的争议 `U`。

   **替换 L948、L952–954 的冲回规则。**「所有可执行净额下调共用冲回逻辑，候选未覆盖金额为零时逐量纲目标量取零。每笔 `rev_i` 在同一事务扣减 grant 的 `U`、追加 `refund_reverse`、同步扣减该 grant 的 `charged_qty` 并移除零项。最终累计核销量由更新后的 `charged_grants` 汇总，再计算结果与回执。保持 open 时在最终一次订单 UPDATE 写回完整明细，关闭时归档最终明细。现金退款自身的权益核销单独归属。」

### P1

4. **L106–109、L301、L335–342、L1150–1151 — 默认关闭与 §3 的无条件行为冲突。** §3 直接清空 Cookie Domain、发送父域 Cookie 过期指令、关闭 Gin 尾斜杠重定向并拒绝未登记 Host。L1150 同时承诺默认关闭时保留旧行为，却把 R1–R3 与测试 Host 灰度绑定。只开测试工作台 Host 时，处理同一批工作台凭据的原生入口位于其他 Host，隔离条件没有闭合。

   **替换灰度合同。**「`off` 保留既有 Host 路由与尾斜杠行为，并关闭新工作台执行入口。任何工作台开始签发 `st:` 凭据前，须先在所有可达原生 Passport Host 启用 R1–R3；回切后继续执行，直至相关凭据失效。受管配置写入适配始终与模型写守卫同步启用。Passport 开关独立在启动时决定 Cookie Domain，关闭时保留既有 Domain 且跳过清理和吊销，开启时以 host-only 启动，父域清理仅在此时执行。」

5. **L158–160、L320、L1199 — 上轮 MFA 问题仍未闭环，有效 2FA 用户也收不到挑战。** 源码返回 `VerificationMethodTwoFA = "2fa"`，按 `"two_fa"` 筛选会把有效因子判为不可用。无验证时返回 `(nil, nil)`，所有已登记因子均不可用时返回 `(nil, ErrVerificationUnavailable)`。L158 的真假字段分流没有覆盖这两个实际返回形态，L160 又把启动调用写了一次。 [挑战返回值](/tmp/apiduo-unify-arch/service/login_verification.go:45) · [因子常量](/tmp/apiduo-unify-arch/service/security_verification.go:19)

   **替换 L158–160 的分流。**「只调用一次 `StartLoginVerification`。`ErrVerificationUnavailable` 映射为 409 `STUDIO_MFA_METHOD_UNAVAILABLE`，其他错误原样处理；仅 `(nil, nil)` 进入免 MFA 签发。非空挑战仅保留 `Method == VerificationMethodTwoFA && Available` 的项，无匹配返回同一 409。完成端从服务端 flow 取得 `UserId` 与 `auth_version`，构造模板后调用 8 参数入口；签发事务内再次核对。」

6. **L249–265、L275–283 — Epay 锁内校验只覆盖进入受管入口的写入。** L282 保留非受管原生单键写入，持久层守卫也只保护密码三键。若 Epay 键按精确拼写识别，大小写变体能经原生单键路径绕过识别，在 MySQL 大小写不敏感主键下更新同一行。L281 还与 L241、L283 的锁读合同冲突，并使用 L217 明确禁用的未引用 `key`。 [原生单键持久化](/tmp/apiduo-unify-arch/model/option.go:345) · [Epay 校验分流](/tmp/apiduo-unify-arch/setting/operation_setting/payment_setting.go:80)

   **替换 L265、L275、L281–283 的路由与读取规则。**「HTTP 在决定是否分流前识别密码与 Epay 两组三键的 ASCII 大小写及末尾 U+0020 等价形式。命中即归一、查重并进入受管入口。模型层仅接受规范拼写，非受控模型写入和 ORM 写守卫均拒绝两组受管键及其变体。Epay 在锚点锁后的 L241 以结构体谓词逐行锁读全部三键，CAS 与合并校验均复用 `valueOf`，删除第二套普通查询。」

7. **L278–284 — Epay 扩大拦截后，混批可绕过专用写入与原生批量校验。** L278 只禁止密码三键和专用键混批。仅含 Epay 键与 Passkey 域键的批次会被 L280 截获，再按普通键直接落库，绕开 Passkey 专用更新。L283 还把预检收窄为格式和单键校验，漏掉原生批量入口的官方支付校验和 `ValidateApiduoOptionSet`。 [原生 Passkey 批量分流](/tmp/apiduo-unify-arch/model/option.go:367) · [原生批量校验](/tmp/apiduo-unify-arch/controller/apiduo_option_batch.go:85)

   **替换 L278、L283 的预检合同。**「两组受管键任一命中时，如批次还含依赖专用写入语义的键，整批返回 400。允许同批的普通键复用原生批量入口的官方支付、整批配置与单键校验。Epay 组合校验仅在锚点锁内以数据库实值执行。」

8. **L616–620 — `repair_audit` 的零 delta 自洽，但真实冻结修复被等式挡住。** 例如重放 `H_rep=30`，其他正常 holds 需要 `10`，另有证据确认应释放 `20`。追加 `repair_release` 后重放恰为 `10`，但 L620 要求追加前 `H_rep == H_live_needs`，合法修复无法结案。反过来，两者已经相等时再追加正量释放分录，会侵蚀正常 hold 的冻结。

   **替换 L620 的平账门槛。**「先从重放值计算有证据支持的本轮冻结减少量，要求 `H_rep - Σrelease - Σcapture == H_live_needs`，并复核三桶非负及归属守恒，再追加相应非零分录。纯物化漂移按重放真值校正，只写零 delta 的 `repair_audit`。提交前再次重放核对全部物化桶。」

### P2

9. **L317–319 — 3 参和 8 参签名的核心类型已对齐，TOTP 实现伪码仍有 Go 类型冲突。** `VerifyStudioTwoFactorTx` 定义在 `model` 包内，应直接使用 `TwoFA`。`LockedUntil.After(now)` 要求 `now` 为 `time.Time`，同一 `now` 无法执行 `now/30`，`LastUsedAt` 则是 `*time.Time`。 [TwoFA 字段类型](/tmp/apiduo-unify-arch/model/twofa.go:14)

   **替换 L317 的类型约定。**「模型包内使用 `var twoFA TwoFA`，以 `now := time.Now()` 检查锁定，以 `now.Unix()/30` 计算服务器时间步，按实际匹配步更新独立消费字段。`LastUsedAt` 继续写 `time.Time` 类型的实际使用时间。调用端的 `expectedUserID` 使用 `int`，`expectedAuthVersion` 使用 `int64`。」

10. **L79、L337、L356 — 单 Host 校验仍可通过一个实际无法同源写入的 Origin。** L79 只比较 hostname，L337 路由忽略端口，L356 又要求精确匹配并保留非默认端口。因此公开 HTTPS 443 的工作台可发布同名的 `:8443` Origin，页面仍能打开，密码登录、验证和刷新会被拒绝。

    **替换 L79 的发布约束。**「首发工作台的 `public_origin` 必须是与唯一登记 Host 对应的 HTTPS 默认端口 origin，规范化省略 `:443`。preflight 和发布共同拒绝其他端口、用户信息、路径、查询与片段。公开 DTO 与 Origin 守卫均使用同一物化值。」

上轮已闭环的条目为 **#1** 会话模板、**#3** 发布错误上返、**#4** 导出写入口传递请求上下文、**#6** Host 注册表唯一生效快照、**#8** 下单回调与入口判定、**#9** 未登记 Host 返回 404。**#2、#5、#7、#10** 的残留问题分别见上文第 5、6、10、6 项。


---

## 分区 B

FAIL

1. **P0｜L389–L404、L616–L620：修复门槛把应在变动后成立的等式用在变动前。** 例如账本重放 `H_rep=20`，证据确认应释放全部 20，且其余合法 hold 需要 `H_live_needs=0`。L620 要求两者先相等，因此这笔已证实的真实冻结无法结案。`repair_audit` 的零 delta 设计正确，但只覆盖物化漂移。  
   **替换**　「锁内先验算 `H_rep - Σ(rel_i + cap_i) == H_live_needs`，并验证变动后四桶守恒。只有重放已确认的真实冻结才能写非零修复分录。对物化漂移，以核实的重放值校正物化列并写零 delta `repair_audit`。提交前再次重放，要求四桶与物化值一致且 `H == Σrem`。」

2. **P0｜L409、L773、L777、L937、L947–L954：`refund_reverse` 的 delta 正确，但逐 grant 的核销量台账没有随冲回完整落盘。** L952 降低 `U` 后只指定调整累计量，L954 的原子写入清单没有冲减后的 `charged_grants`。争议继续 open 后再撤销，可用旧 `charged_qty` 二次冲回。`amount_used >= charged_qty` 只检查总 U，不能阻止冲回同 grant 的正常消费。L952 还在冲回前计算缺口和回执，L773 的归档结构漏掉 L777 要求归档的逐 grant 明细。  
   **替换**　「统一使用 `dispute_meta_json.charged_grants` 数组，初始为 `[]`。每笔 `refund_settle` 与 `refund_reverse` 在同事务分别增减对应 grant 的 `charged_qty`，冲回上限为该争议在该 grant 的未冲回量。完成本轮全部桶变动后，由逐 grant 留存量求和生成累计量，再计算缺口、结果与回执。保持 open 时同一次 UPDATE 落盘整份清单，关闭时先归档清单再清空。净额归零路径也先核对并冲回本争议超出最终目标的 U，再关单。」

3. **P0｜L453、L456–L458：新建站点目录时，文件发布仍有断电扣费窗口。** v41 已补文件 `Sync` 和目标目录 `Sync`。若 `<site_key>/` 是首次交付时新建的，同步该目录只保障目录内的文件项，其在存储根中的目录项仍需持久化。数据库可先提交，断电恢复后整条路径仍可能丢失。  
   **替换**　「启用站点前预建最终目录，并同步每个新建目录的父目录直至已持久化的存储根。交付时依次同步文件、执行 `Rename` 并同步源和目标父目录。所有同步成功后才执行 `CommitDelivery`，失败保持隔离且不扣费。」

4. **P0｜L616、L621–L622、L467：修复允许捕获额度，却把同一批次写成不可读取的失败终态。** L616 允许 `cap_i > 0`，L621 对关联非终态 batch 只允许 `cancelled` 或 `error`。修复后即使 hold 已扣成 `settled`，读取仍因 batch 非 `done` 永久拒绝。  
   **替换**　「对非终态批次，仅在锁内核实有效交付清单、持久文件和资产归属后，才允许同事务捕获、写 batch `done` 并发布该清单。证据只支持失败或取消时释放并写对应终态。证据不足以证明交付、也不足以裁定释放时保持修复未结。已正式发布的终态批次只校正账本。」

5. **P1｜L362、L651–L660：工作台 Host 与 Relay 的凭据绑定仍可被覆盖。** L362 指定在 `TokenAuth` 开头重写 `Authorization`，仅清理两个备用头和 query。现有 `TokenAuth` 还会运行 `applyWebSocketSubprotocolAuthorization`，它可以再次改写 `Authorization`。这是上一轮凭据一致性问题的剩余路径。 [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:589)  
   **替换**　「若存在 Host 守卫已绑定的凭据，`TokenAuth` 直接以该凭据进入 Coding Key 鉴权并结束当前分支。该分支跳过全部原生凭据提取与覆盖逻辑。只有未绑定凭据的请求才能走原生提取链。」

6. **P1｜L351、L653–L655、L667：未登记入口的 404 优先级仍有两套。** 对绑定站已停用的 `site_api` Key 请求未登记的 `(method, path)`，L351 先判路径并返回 404，L653 和 L667 则规定优先返回 `SITE_KEY_SCOPE_CLOSED`。上一轮的精确二元组已修，判定顺序尚未统一。  
   **替换**　「Host 守卫与 Relay 共用同一静态判定函数。普通 Coding Key 在工作台返回 403。`site_api` Key 先检查精确 `(method, path)`，未登记返回 404。对已登记入口依次检查站点能力、Host 和协议。L667 的关闭站点 403 适用于已登记入口。」

7. **P1｜L106–L109、L335–L343、L651、L660、L1133、L1149–L1151：灰度关闭时的兼容行为和开闸前置条件未落到正文。** §3.1 直接要求把 Cookie Domain 清空，§3.2 无条件挂载 Host 裁决，§6 对工作台 Host 无条件拒绝普通 Key。L1150 却承诺两个开关默认关闭时沿用旧行为。开闸 CAS 也未验证目标 Host 已启用同一套保护。  
   **替换**　「`APIDUO_PASSPORT_HOST_ONLY_ENABLED=false` 时保留当前 Domain 和清理行为。开启后同时启用 host-only 发放与父域清理，轮换另受一次性开关控制。用单一 `ShouldEnforceStudioGuard(host)` 驱动 Studio Host 裁决、R1–R3 与 §6 工作台专属分支。关闭时旧入口按旧链处理，新受保护入口 fail-closed。W1 接管与开闸均须验证目标 Host 在所有服务实例上启用该保护，开闸后关闭开关不得使新入口退回旧鉴权链。」

8. **P1｜L159–L160、L306–L328：3 参和 8 参调用与声明相符，TOTP 的验码时步与核销时步却不相同。** L317 用允许相邻时间步的 `totp.Validate` 验码，再用当前 `now/30` 对应时间戳推进 `LastUsedAt`。同一有效时间步可能跨边界被登记为两个不同的当前时间步。现有 `LastUsedAt` 类型是 `*time.Time`，可用于 CAS，但必须保存实际命中的时步。 [model/twofa.go](/tmp/apiduo-unify-arch/model/twofa.go:14)  
   **替换**　「以一次锁内时间为基准，使用固定窗口校验并取得实际命中的 TOTP 时间步。把该步起始值转换为 `time.Time`，以它与 `last_used_at` 比较并 CAS 核销。写入时复核因子仍启用、未锁定且配置未变化，并在同一事务重置失败计数。」

9. **P1｜L238–L246、L251–L261、L265–L283：Epay 校验移入 RC 事务后，仍有受管路径之外的写入。** 锚点可以串行化经过 `runManagedOptionsTx` 的写入，但持久层兜底只拒绝密码三键，L282 又允许 Epay 非受管单键写。现有 `UpdateOption` 可直接保存该行，不参与锚点或组合校验。此外，L281 的 `Where("key IN ?", ...)` 使用未引用的 MySQL 保留列名，与 L241 的锁读口径重复。 [model/option.go](/tmp/apiduo-unify-arch/model/option.go:345)  
   **替换**　「将 Epay 签名三键纳入 HTTP 键名归一、模型写入口及 GORM 写守卫的同一受管集合。原生入口的单键写也委托受管事务。锁锚点后复用步骤 4 生成的 `valueOf` 和 `exists`，以 CAS 通过后的 patch 合并并校验，删除步骤 6 的额外 `key IN` 查询。」

10. **P1｜L455–L457、L497、L515：交付事务会更新显式清单之外的资产行。** L455 只锁 `deliveryAssetIDs`，L457 又要求把旧 fence 的其它隔离行显式写成原值。这个 UPDATE 仍会获取额外行锁，违反同一事务已锁齐全部待写资产的合同。  
    **替换**　「最终事务只更新 `deliveryAssetIDs`。其它隔离占位行保持原值，由清理器持该 batch 行锁按清理协议回收。」

11. **P1｜L518、L542–L551：合法的零剩余 allocation 可使 MySQL 终结回滚。** 核验允许 `captured + released == reserved`。该行的本轮捕获和释放均为零，L548 仍要求对 grant 执行原值 UPDATE 并得到 `RowsAffected == 1`。按实际变更行计数时返回 0。  
    **替换**　「`rem_i == 0` 时只核对 allocation 已平，跳过该行的桶更新、allocation 更新与分录。仅对正变动执行条件 UPDATE 并要求 `RowsAffected == 1`。」

12. **P1｜L522、L566–L570：链式任务可以在上一步仍运行时被提前取消。** `CreateJob` 一次插入全部 `pending` 批次，调度扫描未排除等待前序的批次，L570 又把所有“前序未成功”都送入 `AbortBatch`。  
    **替换**　「前序尚未终结时，本步保持 `pending` 并延后调度。前序已 `error` 或 `cancelled` 时才级联终止。仅在无前序或前序已 `done` 且产物可读时 CAS 进入 `submitting`。」

13. **P2｜L384、L547、L622：上一轮的修复 `settle_seq` 冲突仍在。** DDL 已规定修复把 `reserved` 推入终态时递增一次，worker 仍写 `settle_seq` 不变。  
    **替换**　「修复用 `WHERE status='reserved'` 做终态 CAS，并在同一次 UPDATE 中执行 `settle_seq=settle_seq+1`。已终态的 hold 不改状态或序号。修复分录继续以 `repair_id` 做幂等。」

上一轮其余已闭环项包括统一预扣锁序、显式交付清单与 fence、模型列表提前查账号状态、延后选择实际扣费池、模型层签发与吊销写闸、创建批次时持久化 `operation_id`、终结子例程请求参数、修复分录只追加，以及删除重复的 Manifest 存储列。本轮完整读取了 partB 的 535 行，并交叉核对相关章节和现有 Go 源码。新方案的函数签名经文本和源码接口核对，未执行编译或三库运行验证。


---

## 分区 C（未完成）

本轮复核未完成，不能给出 `PASS` 或 `FAIL`。partC 涉及登录会话、TOTP 和支付安全，仓库要求先查阅适用的 OWASP 指南，本轮未能完成该前置核验，也未逐段读完 `.review-views/partC.txt` 或逐条核对上一轮报告。


---

## 分区 D

FAIL

已无截断读完 `.review-views/partD.txt` 的 432 个视图行，覆盖 v41 原 L1021–L1211，并对照了上轮 13 项及相关正文和 Go 源码。

### P0

1. **L1155、L1189、L1207 对照 L777、L937、L948–L954：争议冲回会留下错误的归属余额。** `refund_reverse=(+u,-u,0)` 与 §4.2 重放公式一致，但净额下调只明确扣减 `U` 和修正量纲累计，保持 open 的 UPDATE 未要求按 grant 扣减并写回 `charged_grants`。后续撤销仍按该清单冲回，可重复返还同一笔额度。候选净额直接归零时则只释放 V，已有争议 U 会留存，即使从未发生现金退款。
   - **替换**：每笔冲回在同一事务扣减 `amount_used` 和对应 `charged_grants[grant_id].charged_qty`，删除零项，从冲回后的清单重算量纲累计和缺口，随唯一订单 UPDATE 持久化。候选目标归零时走同一冲回逻辑，再释放 V 和关单。关闭归档保留最终留存明细和冲回回执。覆盖多量纲下调后仍 open、随后撤销，以及净额直接归零两条用例。

2. **L1154、L1205 对照 L613、L616–L620：真实冻结修复的平账前置条件与执行顺序冲突。** §4.2 的零 delta `repair_audit` 可以记录纯物化漂移，但 L620 要求 `H_rep == H_live_needs` 才允许写非零修复分录。若重放 H 为 30，其中 20 是待释放的真实冻结，其他合法 hold 需要 10，按前置条件无法释放；若先按 L616 扣桶再用 L620 校验，又没有明确区分扣减前和扣减后的重放值。
   - **替换**：写入前校验 `H_rep_before == H_keep + releaseQty + captureQty`，其中三项均有独立归属证据。只有账本证明存在的冻结才写非零修复分录；纯物化差异校正到重放真值并写零 delta `repair_audit`。提交前验证 `H_rep_after == H_mat_after == H_keep`，并复核 U、V 与剩余 allocations。

3. **L1151、L1182、L1199 对照 L317：TOTP 重放栅栏记录的是服务器当前时间步，校验接受的却可能是相邻时间步。** `totp.Validate` 只返回布尔值，无法告诉调用方匹配的是哪个步。跨步后，同一已接受验证码仍可能通过，而 `last_used_at` 的 CAS 会看到更晚的当前步。
   - **替换**：在事务内锁定并复核 `TwoFA` 行，显式校验允许的时间步，持久化实际匹配且尚未消费的因子时间步。若要求 Passport 与工作台共用一次性语义，两端共用同一消费记录。数据库错误原样返回，仅验证码确认为无效时才在原事务回滚后登记一次失败。覆盖相邻时间步和并发验证。

### P1

4. **L1149–L1151、L1182、L1200 对照 L107–L109、L335：默认 off 无法兑现旧行为，阶段 3 也没有启用守卫的前置门禁。** 正文无条件清空 `SESSION_COOKIE_DOMAIN`、清理父域 Cookie，并在注册路由时关闭 Gin 的斜杠重定向。若 Host guard 随 off 跳过，L156 所需的 canonical Host 上下文也没有保证。阶段 3 只要求按 §10.2 切流，未要求待切站已启用边界。
   - **替换**：Host 解析与上下文注入独立于 enforcement，明确 `off + Host 名单` 的逐站语义；保持未启用 Host 的既有路由行为，对已启用 Host 在 Gin 自动重定向前执行边界。Passport 开关为 false 时保留已配置域和既有清理行为，为 true 时才启用 host-only 与父域清理。步骤 d 前必须确认待切 Host 的守卫已生效，原生签发入口始终拒绝工作台 flow，W2 再复核一次。

5. **L1151、L1182、L1198 对照 L236–L246、L281–L283：Epay 锚点只串行遵守它的写者。** `READ COMMITTED` 和锚点能保护受管 HTTP 写入，但 L282 仍允许原生非 HTTP 单键入口。`model/option.go:319` 和 `model/option_mutate.go:30` 的入口能够绕过该锚点，导致受管事务依据过期组合完成校验；只约束 HTTP 无法封闭竞态。
   - **替换**：Epay 三键的所有持久写入统一进入 `runManagedOptionsTx`，或由受管写守卫拒绝；单键和批量使用同一规范键映射。取齐锚点后复用步骤 4 的锁读结果做合并校验，取消 L281 重复且未引用 MySQL 保留列名 `key` 的裸谓词。

6. **L1113–L1117、L1139：正常接管重跑可能重新启用维护后直接退出。** 步骤 a 先为非 GET/HEAD 配置 503，步骤 c 才识别已经提交的 `w1_stopped`，随后只验批次和证明文件便退出，跳过 d/e。恢复 W1 也只要求 `docker stop`，而上一次回切可能已恢复容器自动重启策略。
   - **替换**：取得 `flock` 后，在任何 nginx 或容器副作用前按持久状态分流。`w1_stopped` 复验已生效的 Go ingress 后返回。需要重新停源时统一关闭自动重启并验证 Node 停止；切到 Go 后显式清除本轮维护拦截并从公网重验。

7. **L1119、L1130–L1133、L1139：证明校验已绑定配置修订，但证明过期后缺少原地更新入口，且 W2 未复验现行 ingress。** W1 后发布新配置会触发 409，步骤 f 只接受 `legacy_node`，步骤 c 又会在 `w1_stopped` 直接退出。另有 `nginx_config_sha256` 仅写入、未与现行配置比较，`upstream_target` 则是 W2 必查字段，步骤 f 未要求生成。
   - **替换**：正常接管、恢复和 W1 重新验证共用同一证明结构，含 `site_key`、已验证修订、运行网关构建标识、实际 upstream、已生效 nginx 配置哈希及批次证据。允许持 `flock` 在关闸的 `w1_stopped` 中重跑公网验证，再按旧证明哈希、当前修订及批次做 CAS 更新证明，状态原地保持。开闸时复核当前 ingress 与证明一致，并与 ingress 变更互斥。

8. **L1068、L1107、L1136–L1139：中断回切恢复仍无法持久地区分旧批次和同一恢复尝试。** 刚提交回切开闩时，`current_batch` 仍是旧 W1 的 `completed`。若源库哈希相同，此时的状态、哈希和完成标记与恢复导入已提交后的重试相同，单靠现有复用条件可能沿用旧批次。直接回切也只检查活动指针对应的行，漏掉指针之外的异常旧批次。
   - **替换**：开闩同事务记录回切周期和原批次。启动恢复时另存本次恢复尝试 ID 及其新批次 ID，只有同一恢复尝试、同一快照才复用。恢复和直接回切都按本站锁定并核验全部待处理导入批次及其凭据，包括无 grant 批次；收尾原子归档并清除活动指针。

### P2

9. **L1182、L1199 对照 L159、L306、L318：模板类型和校验职责仍写成两套。** 调用方构造 `*model.UserSession`，两个模型入口也都接收 `*UserSession`。L1199 却说“模板统一 `UserSession` 值”，L1182 还将 `expectedLoginMethod` 与模板一致的要求同时套到没有该参数的免 MFA 入口。
   - **替换**：两个公开入口均接收 `*UserSession`，入口验证非 nil 后取值复制，每次尝试使用独立值副本。免 MFA 校验 `sessionTemplate.LoginMethod == "st:"+siteKey`；MFA 另外核对 `expectedLoginMethod` 与模板、持久 flow 完全一致。L317 的时间比较使用 `time.Time` 同类型比较，`LastUsedAt` 在 `model/twofa.go:21` 为 `*time.Time`。

10. **L1189 对照 L1187、L1204 和 L778：`reserve_blocked` 摘要仍把唯一解冻入口写成唯一写入口。** 修复登记同一事务必须写 `true`，否则登记后不能冻结受影响 grant。
    - **替换**：`maybeReleaseReserveBlockTx` 是唯一将 `reserve_blocked` 写为 `false` 的入口；有关联订单时先确认无活动退款和 open 争议，再确认三类修复覆盖均未命中。修复登记等明确规定的冻结路径写 `true`。

**上轮核对结果**：第 1、6–9、11–13 项的原缺陷已闭环，分别由单事务发布与配置回滚、只读核验函数的事务所有权、阶段与 WP 映射、SQLite 独占连接、DSN 门禁、说明分录键前缀、NULL 到期资格及 R3 顺序解决。第 2–5 项的主路径已修订，剩余切流问题见本报告第 6–8 项；第 10 项仍见本报告第 10 项。此次验证为文档与源码静态核对，未执行编译、三库测试或切流。


---

