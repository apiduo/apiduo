# 第 43 轮 Codex 全文无截断复核归档（针对 v43）

说明：四分区完整读视图并对照源码，输出保留原行号（对应 v43 审阅时版本）。

---

## 分区 A

FAIL

**P0 · L319、L330、L332 · 原生 TOTP 仍可重复消费工作台已经接受的时步。** 原生 `VerifyLoginCode` 在进入会话事务、取得 `users` 锁之前校验因子。现有校验既不比较已消费时步，又会用当前时间覆盖 `LastUsedAt`。因此工作台接受未来一步后，原生仍可接受该步并覆盖原记录。工作台侧区分错码、锁定和重放的改动已到位，跨入口消费尚未闭环。 [原生登录](/tmp/apiduo-unify-arch/service/login_verification.go:137) · [原生 TOTP](/tmp/apiduo-unify-arch/model/twofa.go:277)

> **替换 L319、L330、L332 的因子合同。** 原生登录、工作台登录及复用同一认证器的 TOTP 验证入口共用持久化的单调 `last_accepted_step`。在 `two_fas` 行锁内检查启用及锁定状态，验证实际匹配步，仅在该步严格大于已消费步时原子推进。`last_used_at` 记录实际使用时间。登录的时步推进与 flow 消费、会话创建同事务提交。仅实际错码在原事务回滚后另记一次失败，重放、锁定和存储错误分别返回。保留原生备用码分支。

**P1 · L116–L118、L146、L1159、L1161、L1165 · R1–R3 常开仍有互斥的实施门禁。** L1159 要求全 Host 常开，L1161 又以存在启用工作台为自动生效条件，L1165 要求全关时原生 R1–R3 放行。按后两处实施，停发后仍有效的 `st:` refresh 可进入原生刷新。

> **替换 L1159、L1161、L1165 的相关条款。** 每个可达原生 Passport 的实例、Host 和 R1–R3 路由自部署起恒执行 §3.1 的凭据判定。Host 灰度全关、停发、删站及回切均保持此规则；首次签发前须逐入口验收。全关门禁同时验证合法原生凭据可用，以及存量 `st:` 凭据仍被拒绝且无副作用。允许回滚的 Go 镜像也必须通过同一门禁。

**P1 · L196–L198、L324–L331 · 工作台 MFA 仍有两套强制锁序。** L196 要求先锁 `users`，L324 明确禁止。L198 已说明原生和工作台写锁的业务 flow 行集不相交，原生顺序无需复制到工作台。L327 的 `time.Time` 绑定已修复。

> **替换 L324–L331 的事务顺序。** 依次锁密码锚点与 `users`，复核账户版本和密码策略，再普通读并核对本站不可变的 `st:` flow。取一次 `now := time.Now()`，按主键及 `consumed_at IS NULL AND expires_at > ?` 做 CAS，比较与写入均使用 `now`。随后锁 `two_fas` 并消费因子，检查会话限额，最后插入会话。原生 MFA 保留 flow → users 顺序，按 L197–L198 保证两侧写锁的业务 flow 行不相交。

**P1 · L248、L253–L254、L267、L277–L285 · Epay 六键分流和锁内合并仍有互斥步骤。** L267 已统一 HTTP 分流，但 L254、L277、L279 仍只为密码三键规定归一或精确拼写。L283 又从只含密码键的 `patch` 取 Epay 更新，可导致校验旧组合后写入新组合。

> **替换 L254、L277、L279、L282–L285 的相关条款。** HTTP 单键路径为 `PUT /api/option/`。对全部六个受管键统一归一并拒绝归一后的重复键，模型写入口仅接受六键的规范拼写。非受控入口统一拒绝六键及其等价变体。事务从待落库的 `normalKeys` 提取 `epayPatch`，以其覆盖锁读的三键当前值，并调用 `ValidateEpaySignOptionSet(mergedEpay, epayPatch)`；校验成功后写入同一份 `epayPatch`。

**P1 · L247、L276、L285 · CAS 脱敏遗漏普通敏感键的数据库等价名。** 受管混批允许携带普通键。MySQL 可把 `epaykey` 匹配到 `EpayKey`，而复用 `GetOptions` 的大小写敏感后缀判定时，前者不命中 `Key`。冲突路径可能把实际密钥放进 409 响应。 [现有敏感键过滤](/tmp/apiduo-unify-arch/controller/option.go:83)

> **替换三处 409 合同。** 以锁读返回的 `Option.Key` 判定现存键的敏感性，对规范键和请求键均做 ASCII 大小写折叠后匹配敏感后缀及显式敏感键表。敏感键仅返回 `success`、`code`、规范 `key`、`exists` 及独立于秘密值的当前修订号。`current_value` 只用于明确判定为非敏感的键，敏感值不进入错误对象或审计。

**P1 · L249、L733、L735、L741–L742 · Epay 快照未覆盖实际读路径及在途订单生命周期。** L733 仍调用直接读配置字段的 `GetEpayClient`，写侧持锁无法让该读路径原子化。启动与节点同步仍逐键加载，内存保留最近若干版本也无法保证重启后旧单可验签。L249 同时漏掉了混批普通键的提交后发布。 [Epay 客户端](/tmp/apiduo-unify-arch/controller/topup.go:166) · [配置重载](/tmp/apiduo-unify-arch/model/option.go:203) · [节点同步入口](/tmp/apiduo-unify-arch/main.go:142)

> **替换 L249、L733、L735、L741–L742 的发布与取用合同。** 启动、提交后和节点重载均以同一已提交配置视图构造完整快照，包含 `PayAddress`、`EpayId`、`EpayKey` 及签名三键。支付读者每次只读一次快照。工作台新单冻结该快照版本，待支付订单的幂等重建与回调按冻结版本取用。配置环从受控配置源恢复，仍有可支付或可回调订单引用的版本不能淘汰。混批的其余变更键继续执行各自的提交后缓存刷新。

**P1 · L303–L306、L335、L339、L1155、L1158 · 尾斜杠方案仍把已证实无效的挂载方式写进实施门禁。** L339 要求包 `http.Server.Handler` 并保留 Gin 原设置，L303–L305 仍要求关闭重定向并以此记账，L1158 又要求由 Gin 中间件在匹配前拦截。现有服务实际在 `main.go` 把 engine 交给 HTTP server。 [HTTP server 挂载点](/tmp/apiduo-unify-arch/main.go:285)

> **替换各处挂载与预算条款。** `SetApiRouter` 首行只挂 `ApiduoSiteHostGuard`。全部路由注册后，在 `main.go` 的 `http.Server.Handler` 挂 `StudioOuterHostHTTPHandler`，保留 Gin 原重定向设置。对启用 Host，在进入 Gin 前拒绝受管路径未登记的尾斜杠变体，保留精确登记的 `PUT /api/option/` 等路由；未启用 Host 原样透传。按实际挂载范围及 `markercheck -cost` 更新文件清单和预算。

**P1 · L343–L346、L348–L365、L1160 · 非工作台 Host 可越过工作台专属路由矩阵。** `full` 分支直接放行，阶段条款只在 `ShouldEnforceStudioGuard=false` 时拒绝工作台执行入口。全量 `enforce` 时，主站请求能越过工作台的路由与 Origin 检查。L309 的站点键相等检查只验证 Host 归属，未要求该站点是工作台。

> **在 L343 的支付回调精确分流后、L344 前加入。** 除已单独判定的支付回调外，所有 `/api/apiduo/studio/*` 路由只允许注册表中 `policy='studio'` 的 Host 进入。其他 Host 返回 404。合法工作台 Host 未启用时返回 `503 STUDIO_SURFACE_NOT_ENABLED`，启用后执行完整工作台矩阵。此边界在工作台路由组强制执行，覆盖 Host 守卫灰度短路。

**P1 · L4 对应 L777–L778、L848、L856、L902–L915 · `charged_grants` 关单总则和执行步骤仍不一致。** L778 要求先锁齐并冲回，补锁 worker 的显式种子仍遗漏 `charged_grants`，归零分支还写成释放 V 后直接关单。C-5 的冲回幂等键也与统一合同不同。

> **替换 L777、L848、L856、L902–L903、L908、L915 的相关步骤。** 退款终结与补锁/修复恢复的闭包种子均包含本订单目标 grant、退款实持清单、争议实持清单及 `charged_grants` 的 grant ID。按订单 → 完整 grant 闭包加锁，锁后重求，发现越界即整笔回滚重试。所有 `closed_refunded` 分支在同一事务按 L778 的统一幂等键全额冲回 U、清空 `charged_grants`，再释放剩余 V，最后调用唯一关单函数归档。

**P2 · L156–L157 · 工作台密码校验仍保留不可编译的调用。** L156 已给出正确的可寻址变量写法，下一行仍要求在复合字面量上调用指针接收者方法。 [方法定义](/tmp/apiduo-unify-arch/model/user.go:1066)

> **替换 L157。** 调用 L156 中可寻址变量的 `user.ValidateAndFill()` 一次，验证密码与账户状态并使用统一错误响应。随后只读预检 `CheckPasswordLoginAllowed`，不产生写入副作用。

验证范围为只读。`wc -l` 返回 `734`，以每段最多 60 行的 `sed -n` 覆盖分区 A 的全部视图行。另对照上一轮报告、C/D 相关条款及现有 Go 源码。未修改文件，未运行编译或集成测试。


---

## 分区 B

FAIL

1. **P0｜L631、L777–L778、L856、L898、L908｜现金抵扣归零的关单路径仍有两套资金步骤。** L778 新增了全额冲回的总规则，但 L631 等恢复分支仍指示只释放 V 后直接关单，L856 又给同一资金动作指定了另一套幂等键。按恢复分支实现时，已扣入 U 的 `charged_grants` 可能随活动争议关闭而丢失。
   **替换文字**「所有 `uncoveredFen == 0` 的路径统一调用 `closeCashCoveredDisputeTx`。在订单锁内重核现金净额，并按 `grant_id ASC` 锁齐实持 V、`charged_grants` 及其关联闭包。按 `dispute_reverse:<external_dispute_id>:<closureContextID>:<grant_id>` 逐 grant 全额冲回本争议留存 U，再释放实持 V。归档 `reversed_used_grants`、最终 `charged_grants: []` 和完整回执，由 `closeOpenDisputeTx` 一次更新关闭为 `closed_refunded`。首次零净额登记也初始化 `charged_grants: []`。所有资金变更与关单同事务提交。」

2. **P1｜L319、L324、L330｜工作台与原生路径未共享 TOTP 防重放裁决。** 工作台的 `flow → users → two_fas` 锁序已对齐。原生 `VerifyLoginCode` 却在消费 flow、锁用户之前验码并写使用状态，原生 TOTP 校验也不比较 `LastUsedAt`，备用码成功还能用当前时间覆盖已接受的未来步。因此 L319 的双向防重放验收无法成立。 [原生登录入口](/tmp/apiduo-unify-arch/service/login_verification.go:137) · [原生 TOTP 更新](/tmp/apiduo-unify-arch/model/twofa.go:277) · [备用码更新](/tmp/apiduo-unify-arch/model/twofa.go:306)
   **替换文字**「工作台与原生 TOTP 登录均在 `flow CAS → users 行锁 → two_fas 行锁` 后调用同一事务内验码函数，按实际匹配步比较并条件推进共享高水位。原生安全验证也在签发 Proof 的事务中用同一高水位核销。备用码、错码计数和重置失败次数的更新均不得覆盖 TOTP 高水位。验收覆盖双向重放、不同 flow 并发、未来步及备用码交错。」

3. **P1｜L412–L415｜`studio_orders` 的 DDL 缺少索引和状态机实际使用的列。** 列清单在 `refund_send_token` 处结束。随后索引引用未声明的 `idempotency_key`、`active_refund_op_id`、`dispute_external_id` 和 `dispute_status`，§7 还会读写未声明的退款历史、争议历史与原始回执。按 §4.2 建表会先在索引迁移失败。
   **替换文字**「在 L412 后补齐列合同。下单列为 `idempotency_key asciiKey(128) NOT NULL`、`request_sha256 asciiKey(64) NOT NULL`、`created_at/updated_at bigint NOT NULL`、`paid_at bigint NULL`。退款列为 `active_refund_op_id asciiKey(32) NULL`、`refund_client_request_id/refund_request_sha256 asciiKey(64) NOT NULL DEFAULT ''`、`refund_mode/refund_reason_code asciiKey(32) NOT NULL DEFAULT ''`、`refund_authorized_max_fen/refund_amount_fen bigint NOT NULL DEFAULT 0`、`submit_attempt_count int NOT NULL DEFAULT 0`、`refund_voucher_uid asciiKey(64) NULL`、`refund_voucher varchar(255) NOT NULL DEFAULT ''`。争议列为 `dispute_external_id asciiKey(64) NULL`、`dispute_status asciiKey(32) NOT NULL DEFAULT ''`、`dispute_channel_net_fen bigint NOT NULL DEFAULT 0`。`refund_shortfall_json`、`refund_history_json`、`dispute_meta_json`、`dispute_locked_grants_json`、`dispute_registration_receipt_json`、`dispute_history_json` 均为 `mediumtext NOT NULL`，依 §4.1 在应用层初始化对象或数组。」

4. **P1｜L414–L415、L765、L851｜同一退款凭证被定义为两个全局唯一键。** §4.2 和 C-4 使用 `voucherUID`，C-5 实际插入时再次哈希。按两处合同生成的键无法互斥，唯一索引无法跨实现拦截同一凭证。
   **替换文字**「C-5 使用 C-4 生成的 `voucherUID` 直接插入 `refund_voucher_claim` 分录，唯一键固定为 `'refund_voucher_claim:' + voucherUID`。订单投影保存同一 `voucherUID`，分录保留原始验签字段。」

5. **P1｜L339、L1155、L1158｜阶段 1 仍允许使用 Gin 中间件实现匹配前的尾斜杠拦截。** 正文已指定外层 `http.Handler`，阶段合同却仍允许修改全局重定向配置，并依赖 Gin 路由中间件拦截自动跳转。两处合同会导向不同的 404、307 和灰度行为。 [Gin 路由分支](https://github.com/gin-gonic/gin/blob/v1.9.1/gin.go#L616-L633)
   **替换文字**「阶段 1 在 Gin `ServeHTTP` 前挂载 L339 的 `StudioOuterHostHTTPHandler`。守卫启用时，按正式注册的 method/path 表保留合法尾斜杠入口，其余尾斜杠变体返回 404。守卫关闭时原样透传，Gin 保持原有重定向配置。」

6. **P1｜L450｜公网地址分类表仍漏掉 IPv6 非全球地址。** `2001:db8::/32` 不属于 `2001::/23`，`100:0:0:1::/64` 与 `3fff::/20` 也未列入。`IsGlobalUnicast` 无法补齐这些可达性分类。 [IANA IPv6 特殊用途地址注册表](https://www.iana.org/assignments/iana-ipv6-special-registry)
   **替换文字**「以版本固定的 IANA IPv4/IPv6 注册表生成完整静态分类表，按最长前缀判定，拒绝全局可达性为 `False`、空值或 `N/A` 的项。独立纳入 `2001:db8::/32`、`100:0:0:1::/64`、`3fff::/20` 的拒绝分类。解析结果与实际拨号地址共用同一分类器。」

7. **P1｜L656、L658–L660、L664、L671｜两处总则仍覆盖了授权分支的灰度和状态码合同。** L664 无条件拒绝普通 Coding Key，抵消 L656 的开关判断。L671 无条件返回 403，覆盖 L658 对未登记入口的 404。
   **替换文字**「普通 Coding Key 仅在 `isStudioSurfaceHost(c) && ShouldEnforceStudioGuard(canonicalHost)` 成立时按工作台规则拒绝。其余 Host 上的普通 Key 走原生鉴权。搜索发布门禁未通过时保持 `developer_api=false`、SKU 停售并关闭签发。`site_search` Key 访问未登记入口返回 404，通过精确入口检查后才返回 `403 SITE_KEY_SCOPE_CLOSED`。」

8. **P2｜L456–L458、L464–L468｜暂存文件可在占位行提交前永久失去清理入口。** 下载落盘后、`tx0` 提交前发生崩溃，或者 `tx0` 因 fence 变化回滚，都会留下文件。现有清理器只能从 `studio_assets` 行取得批次关联，覆盖不到这种文件。
   **替换文字**「开始写暂存文件前先提交绑定当前 batch 和 fence 的 `quarantined` 占位行。暂存与最终路径均由该行的 UUID 派生。清理器在同一 batch 行锁下，按现有年龄、可见性和发布资格条件检查并回收暂存与最终路径，缺文件按幂等成功处理。」

9. **P2｜L382、L389、L626–L627｜修复收口仍给 `settle_seq` 两个结果，释放分支也缺少 `nowDB` 的取值步骤。** L627 先规定序号不变，随后又要求递增，并在 SQL 中写死布尔值。L626 只明确首次发布时读钟，但释放同样使用 `nowDB`。
   **替换文字**「归属、证据及重放核验通过后，由修复事务所有者统一读取一次数据库实时钟，供发布裁决及全部终态时间使用。仍为 `reserved` 的 hold 通过一次 CAS 写入终态、`settled_at`、`repair_reason`、`repair_pending = ?`（绑定 `false`）及 `settle_seq = settle_seq + 1`。已终态 hold 只清理修复标志并记录审计说明，保留原状态、终态时间和序号。修复分录以 `repair_id` 幂等。」

`wc -l .review-views/partB.txt` 返回 **536**，已逐段读完，对照了上一轮报告、关联章节和 Go 源码。首次发布的硬截止裁决、Epay 非受控写入收口、R1–R3 全 Host 常开规则，以及工作台 `flow → users → two_fas` 锁序已核对。未修改文件，未运行测试或三库迁移。


---

## 分区 C

FAIL

已用 `sed -n` 分段读完 `.review-views/partC.txt` 全部 627 个视图行（v43 原文 L687–L1028），逐项对照上一轮报告，并用 `grep -n` 和 `sed -n` 核查相关 Go 调用链。以下仅列未闭环或新发现的缺陷。

### P0

1. **现金上限只在创建时扣除部分拒付流水｜L793、L820–L822、L832–L833、L852、L855–L856、L869。** 100 分订单可以先锁定 100 分退款，再登记一笔已实际独立划扣 50 分的拒付。领取仍可通过，成功终结只检查主动退款合计，现金实际流出 150 分。`closed_refunded` 也只说明权益处理结果，无法证明拒付扣款与退款是同一笔流水。  
   **替换文字**：「按渠道资金流水 ID 维护订单现金净流出，纳入已确认退款、拒付扣款、冲正及尚可能出款的承诺。只有官方证据证明同一资金动作时才去重。事务 A、事务 B、首次领取和首次提交前共用同一上限检查，复核时排除本操作自身的承诺，再校验本次应付额。存在未对清的流水或 open 争议时暂停尚未提交的指令。仅对能在机构侧原子校验退款与拒付合计上限的出款组合开放自动提交。已提交操作继续核验并按实际流水入账，差异进入对账。争议抵扣只使用官方证据确认已冲抵该争议的退款金额，关闭状态不决定现金流水归属。」

### P1

2. **原生 TOTP 校验发生在取得用户锁之前，且不检查已消费时步｜L706，关联 L319、L324–L330。** v43 的工作台 `flow → users → two_fas` 锁序已经写清。原生 `VerifyLoginCode` 却先调用 `VerifyTwoFactorCode` 写入使用记录，随后才消费 flow 并锁用户。原生方法还会用当前墙钟覆盖记录，无法维持时步单调性。见 [原生登录校验](/tmp/apiduo-unify-arch/service/login_verification.go:137)、[会话事务](/tmp/apiduo-unify-arch/model/login_verification.go:52)、[TOTP 使用记录](/tmp/apiduo-unify-arch/model/twofa.go:277)。  
   **替换文字**：「原生与工作台登录共用事务内 TOTP 校验与消费。锁序为适用的策略锚点、flow CAS、用户行、双因子行。锁内按实际匹配时步 CAS 更新单调递增的已消费时步，验证失败回滚 flow。所有允许同一 TOTP 凭据的安全验证入口共用消费水位，备用码及审计时间更新不得覆盖该水位。同步调整合并预算，验收双向跨入口重放及相邻时步边界。」

3. **新单接单资格与收银台重放仍不完整｜L721、L732–L735、L741。** 旧单回调已脱离实时总闸。新单只明确检查 `PayMethods` 非空，仍缺实际所选方式及支付合规检查。`pending` 重放缺完整冻结参数，且「参数不可重放」没有确定回执。现有购买调用明确携带 `Type`。见 [接单资格](/tmp/apiduo-unify-arch/controller/payment_webhook_availability.go:97)、[支付方式与签名参数](/tmp/apiduo-unify-arch/controller/topup.go:369)。  
   **替换文字**：「先按幂等键查原订单。仅新单校验支付合规、站点接单资格及所选方式确属可用的易支付方式。幂等摘要包含 `payment_method` 等影响支付的客户端字段。提交前冻结完整规范化 `PurchaseArgs`、商户及配置版本，回跳地址由服务端生成。`pending` 同参重放使用原请求与冻结版本重建。暂时不能重建时返回原 `trade_no` 和可重试错误码。旧单回调继续按冻结配置核验。」

4. **已领取退款还有两条永久占用 V 的恢复路径｜L789、L832–L833、L844–L845。** 线下领取提交后、机构收到指令前崩溃，文档没有恢复发送的入口。渠道超过重试窗口后查无单，现有分支既停止补送，也无法取得允许退役的终态。  
   **替换文字**：「`refunding` 恢复器覆盖 `offline` 和 `channel`。按冻结配置、原 `out_refund_no` 与原指令先查单，无单时在机构强制幂等保障内补送同一指令。若设补送截止，机构必须支持按原键永久封禁并返回不可逆未出款证据。取得证据后走统一失败终结。缺乏上述恢复保证的机构不允许领取。」

5. **冻结的核验版本没有贯穿事务 A、B 和终结｜L788、L791–L794、L814、L824、L829、L832、L841、L845。** L788 仍要求查历史之前检查启用状态。L794 初始化和 L824 更新清单没有保留 `verifier_version`，领取及终结又引用 `enabled` 或「已启用」。停用或轮换可截断历史回执，也可卡住已出款操作。  
   **替换文字**：「鉴权及 Proof 后，先在订单锁内查历史和活动回执。全新创建及首次领取检查 `accept_new`。事务 A 持久化 `verifier_version`，修复、预检和领取均合并更新并保留冻结字段。已领取操作的恢复、成功及失败确认只加载冻结版本并检查 `verify_enabled`，保留该能力至操作退役。」

6. **退款终结、裁定仍允许按缩小的集合加锁｜L778、L783、L823、L831、L835、L848、L936、L941。** C-1 已要求闭包，具体调用步骤仍只锁本订单发放行或本次相关行。关联 hold 跨订单时，退款失败、取消及裁定终结的调用步骤无法满足解冻所需的闭包锁。  
   **替换文字**：「所有调用 `terminateActiveRefundTx`、`closeOpenDisputeTx` 或 `maybeReleaseReserveBlockTx` 的资金事务，以本订单发放行、本次退款实持 V、争议实持 V 及 `charged_grants` 并集预发现闭包。先锁订单，再按 grant ID 升序锁全闭包并重求。发现新 grant 则整笔回滚重试。涉及其它订单的 grant 按自身归属复核解冻条件。」

7. **付费与赠送批次的隔离未贯穿资格、计价与核销｜L793、L800、L818–L821、L871–L872、L897、L902–L903、L924–L927。** L818 已规定分批次，但仍以 `snapshotGrants[0].qty` 定义比例分母，入口用全部批次判断量纲，争议新增 V 则从该量纲全部订单 grant 中分配。同量纲付费 grant 已用尽时，赠送 grant 仍可被算入有现金面额的争议覆盖。  
   **替换文字**：「以 `studio_grants.order_id` 查询订单发放归属。按 `grant_id` 冻结每批的量纲、数量、退款资格及单价，事务 A 的 `grant_ids` 只作保全集合。比例退款以有退款价值的批次判断单量纲，`S_total` 为该量纲全部合格批次数量之和。全额补偿逐批取冻结退款单价。争议面额、人工权重键、覆盖量与新增 V 候选都使用有面额批次集合。无面额赠送只参与保全，现金覆盖计零。」

8. **超面额争议仍可能永久挂起并冻结余额｜L873–L877、L930–L932、L957–L959。** 分摊已改用统一 `basisFen`，但 100 分订单争议净额 110 分时，权益最多覆盖 100 分。下游按原净额计算缺口会使 `closed_recovered` 永远无法达成，且保持 open 分支没有定义剩余 10 分的收口。  
   **替换文字**：「统一折算返回 `entitlementFen=min(rawUncoveredFen, order.AmountFen)` 与 `excessFen=rawUncoveredFen-entitlementFen`。按 `basisFen` 上限确定性重分配至 `ΣshareFen=entitlementFen`。补锁、裁定和权益关闭均用 `entitlementFen` 计算剩余覆盖缺口。`excessFen` 同事务写入独立对账项及争议归档，保留渠道净额原值。权益足额后允许关闭争议并按规则解冻，超额对账项单独收口。」

9. **`closed_refunded` 冲回仍有两套执行约定｜L778、L782、L856、L915、L953。** C-5 要求自行冲回并使用 `dispute_reverse_cash:`，C-1 又要求按 `charged_grants` 用 `dispute_reverse:` 冲回。L856 只要求归档空清单，没有规定向关闭入口传递已冲回后的权威状态。关闭若重读原订单快照，同笔 U 可被重复冲回，或因余额不足反复回滚。  
   **替换文字**：「所有 `closed_refunded` 路径仅由 `closeOpenDisputeTx` 冲回 `charged_grants` 并释放争议实持 V。调用方锁齐闭包后传入稳定关闭 ID，不自行变更桶。关闭函数使用统一分录键，按实扣明细条件更新，清空 `charged_grants` 及其汇总，归档反向分录明细，并以一次争议 UPDATE 完成关闭。」

10. **执行器启动核对遗漏动态注册入口｜L1000–L1003。** 异步图片外部路径由 dispatcher 解析，Gin 静态路由只有提交落点。`/v1/tools/search` 也需要核对插件运行时路由。只查宿主静态路由会让正确配置启动失败。见 [异步别名注册](/tmp/apiduo-unify-arch/pkg/endpoint/async.go:43)、[图片提交路由](/tmp/apiduo-unify-arch/router/apiduo_image_async_alias.go:54)、[插件分发](/tmp/apiduo-unify-arch/router/plugin-router.go:449)。  
    **替换文字**：「按实际入口类型验证白名单。静态端点查宿主 Gin 路由。异步图片以 `endpoint.LookupAsync` 查别名并核对静态 POST 落点及 `NoRoute` 分发链。搜索按当前插件路由代验证 POST 路径，仅在启用搜索执行能力时要求存在，并在路由代切换后复核。」

### P2

11. **退款凭证仍有互斥的落库与去重编码｜L765–L770、L828、L841–L842、L851。** 原始冒号串、64 位 hex 和二次哈希并存。同一流水按不同路径生成不同唯一键，原始串也可能超出列宽。  
    **替换文字**：「适配器只返回经核验的机构、出款账户和官方流水字段。账本统一调用 `encodeRefundVoucherUID` 生成固定 64 位小写 hex，订单存 `voucherUID`，唯一分录键统一为 `'refund_voucher_claim:' + voucherUID`。有旧格式数据时将其纳入兼容查重，核验字段写入审计 JSON。」

12. **全额补偿分支仍要求计算未定义的跨量纲总量｜L820–L824、L853。** 二分上中位数已修正。公共门槛仍引用 `Qlock`，全额补偿的预检和归档仍要求把不同量纲相加。  
    **替换文字**：「公共门槛要求 `locked_grants` 非空、每行 `locked > 0`，且 `coverage_fen = actual_refund_fen`。仅 `proportional` 计算及校验 `Qlock`，并在活动快照与成功历史写 `locked_total_qty`。`full_compensated` 的活动快照和成功历史只保存 `locked_qty_by_unit`。」

核查记录：`wc -l` 返回分区视图 627 行、上一轮报告 48 行。已交叉核对 R1–R3 的全局常开条款（L1159–L1161）和工作台锁序（L324–L330）。本轮未修改文件，也未运行实现测试。


---

## 分区 D

FAIL

已无截断读完 `.review-views/partD.txt` 的 456 行，覆盖 v43 原 L1029–L1225，并对照上一轮 7 项及相关 Go 源码。工作台 MFA 已明确采用 `options → auth_flows → users → two_fas` 锁序，成立裁定下调净额时也已明确同步更新 `charged_grants`。以下为仍需修改的条款。

### P0

1. **L1165、L1196、L1213 ↔ L319、L335｜原生 Passport 仍可重放工作台已消费的 TOTP，并倒退水位。** 原生 `VerifyLoginCode` 在进入 flow 消费和 `users` 行锁之前调用因子校验。原生 TOTP 成功后直接把 `LastUsedAt` 写成当前时间，备用码成功也写该列。因此工作台接受未来 `k+1` 步后，原生可接受同码并回写至第 `k` 步，新工作台 flow 随后又可接受 `k+1` 步。[原生登录调用点](/tmp/apiduo-unify-arch/service/login_verification.go:137) [原生 TOTP 写入](/tmp/apiduo-unify-arch/model/twofa.go:277) [备用码写入](/tmp/apiduo-unify-arch/model/twofa.go:306)
   
   **替换文字**：原生 Passport 与工作台统一使用独立、持久的 TOTP 已消费时步。各认证入口在同一 `two_fas` 行锁下重新读取因子状态，匹配实际时步，仅接受严格大于水位的时步，并以条件更新原子推进。需要在 flow 事务中验证的路径按 `auth_flows → users → two_fas` 加锁。备用码、失败计数和 `LastUsedAt` 统计不写消费水位。同步更新迁移与上游变更预算。三库验收覆盖工作台接受未来一步后原生及另一工作台 flow 重放均失败，以及原生先消费后工作台重放失败。

### P1

2. **L1155、L1158、L1165 ↔ L339｜阶段 1 仍要求使用无法抢在 Gin 重定向前执行的中间件。** 按 L1158 实现，未命中路由时 Gin 先发出重定向，已注册的 `GET/PUT /api/option/` 却会被无条件拦截。L339 的外层实现也只检查请求路径带尾斜杠的一侧，遗漏 `/api/option` 重定向至 `/api/option/` 的方向。[管理路由](/tmp/apiduo-unify-arch/router/api-router.go:255) [Gin 路由匹配与重定向](/Users/macstudio/go/pkg/mod/github.com/gin-gonic/gin@v1.9.1/gin.go:592)
   
   **替换文字**：由 `http.Server.Handler` 的 Gin 外层包装器按受管 Host、method 和实际路由匹配语义判定路径。正式注册路径继续进入原鉴权与处理链，受保护路由增删尾斜杠形成的未注册变体在外层返回 404。保留未受管 Host 的 Gin 默认行为。阶段 1 同时验证主站正式 `GET/PUT /api/option/`、双向斜杠变体和工作台受保护路由。

3. **L1073、L1093、L1121、L1142–L1145｜完成提交会丢失批次身份，回切仍会漏撤批次。** 初始化和完成对象均遗漏后文规定的周期及尝试身份。恢复导入提交后崩溃，重跑无法据此证明属于同一次尝试。直接回切又只在 `active` 和 `pending` 指针中二选一，最后从已清空的 `current_batch` 归档，无法给旧零 grant 批次补写最终撤销凭据。
   
   **替换文字**：分配批次时一次持久化 `import_batch_id`、`source_sha256`、`cycle_id`、`kind` 和恢复模式下的 `recovery_attempt_id`。完成时在原记录上合并对账字段，同轮重试以完整身份匹配。直接回切与恢复导入均在本站行锁下取 `active/pending/current` 指针、批次档案与本站所有非空导入批次 ID 的并集，覆盖所有 grant 状态和零 grant 批次。逐批核验并在同一事务写最终撤销凭据、清理对应指针。无法归属的证据中止处理。

4. **L1119–L1123、L1145、L1164｜正常重跑可提前返回成功，恢复 W1 可绕过停源和守卫门禁。** 步骤 a 的成功出口跳过步骤 c 的五要素核验。恢复分支只执行 `docker stop`，而直接回切已将重启策略设为 `yes`。恢复分支也未复用切流前守卫校验和维护拦截移除步骤。
   
   **替换文字**：`w1_stopped` 重跑只走一个无写入验证入口，依次验证当前公网 Go 入口、目标 Host 守卫、接管证明与批次五要素，通过后才返回成功。正常接管与恢复 W1 共用停源和切流步骤：设置 `--restart=no`，停止 Node 并确认退出和源写冻结。切流前从 Go 回环入口携带目标 Host 验证守卫。切换 upstream 时移除本轮维护拦截，reload 成功后完成公网验证。

5. **L1124、L1135–L1138、L1145｜证明刷新可破坏当前有效引用，W2 也可能接受未验证的运行构建。** 覆盖定名文件后若在 CAS 前退出或遇到修订竞争，DB 仍指旧哈希，旧文件已丢失。W2 只比较 `common.Version`，同版本不同提交可通过，仅核对磁盘配置也无法确认 nginx 已加载该配置。
   
   **替换文字**：正常接管、恢复 W1 与证明刷新共用完整证明结构。在站点排他范围内完成入口验证后，按内容哈希持久化不可变证明文件，再用 DB CAS 切换引用，旧文件保留至旧引用解除。W2 在同一排他范围内按 DB 哈希读取证明，核对站点、配置修订、批次、实际服务构建标识，以及通过公网入口验证的 nginx 已加载配置代次和实际 upstream。任一不符返回 409。

6. **L1147、L1159–L1161、L1223｜R1–R3 常开已写入运行合同，W2 镜像回滚仍可绕过。** L1147 只要求旧镜像兼容 `studio_*` schema。该条件无法保证旧镜像仍拒绝共享库中尚未过期的 `st:` 凭据。
   
   **替换文字**：首次签发 `st:` 凭据前，确认所有可达原生 Passport 的网关实例均启用 R1–R3 隔离。此门禁也适用于滚动替换、故障切换与镜像回滚，即使工作台已停发。W2 回滚仅允许 schema 兼容且通过存量 `st:` flow、refresh 和登出隔离回归的 Go 构建。

7. **L1169–L1170、L1203、L1221 ↔ L778、L856、L902–L915｜`charged_grants` 归零关单的锁集和分录键尚未统一。** L778 要求冲回 U，但 C-6 补锁和修复恢复的详细锁集及写入权限仍只描述订单 grants、实持 V 和 V 调整。C-5 现金抵扣归零又为同一类冲回规定另一套唯一键。照执行清单实现可遗漏冲回，或使同一资金动作无法用唯一键对账。
   
   **替换文字**：所有 `closed_refunded` 调用方在预发现时将 `charged_grants` 涉及的 grant 纳入闭包种子，锁后按最新清单复核，发现越界即回滚重发现。归零时先在同一事务按统一冲回过程逐 grant 扣减 U 并写 `refund_reverse`，再释放剩余 V。分录键统一为 `dispute_reverse:<dispute_id>:<action_kind>:<stable_action_id>:<grant_id>`。用冲回后的清单重算留存核销量，归档冲回明细后调用 `closeOpenDisputeTx`。验收覆盖现金退款归零、裁定归零、补锁和修复恢复归零，逐条核对 U、V、分录、回执及重跑结果。

### P2

8. **L1203 ↔ L1201、L783｜总表把唯一解冻入口写成唯一写入入口。**
   
   **替换文字**：`maybeReleaseReserveBlockTx` 是唯一将 `reserve_blocked` 写为 `false` 的入口。修复登记及正文规定的冻结路径可以写 `true`。解冻前核验持久关联订单与全部修复覆盖。

9. **L1219 ↔ L389、L627｜修复关 hold 的同一次更新仍同时要求保持与递增 `settle_seq`。**
   
   **替换文字**：修复将 `reserved` hold 推进为终态时，在同一条 CAS 中将 `settle_seq` 加一并清除 `repair_pending`。已经终态的 hold 保留原序号。修复分录的幂等键独立使用 `repair_id`。


---

