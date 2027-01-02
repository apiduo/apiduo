# 第 42 轮 Codex 全文无截断复核归档（针对 v42）

说明：v42 四分区完整阅读视图并核对源码；C 区本次完成全部 610 个视图行审读。以下保留原文（行号对应 v42 审阅时版本）。

---

## 分区 A

FAIL

`wc -l` 确认分区 A 视图为 **717 行**，已按每次最多 60 行读完。复核时发现当前 v42 原文件为 **1223 行**，且原文 L324–L331 的 MFA 事务步骤与视图不同。我用 `grep -n` 补读了该段并校准了引用。下文使用**当前原文件行号**。本轮为只读设计审查，未执行编译或三库集成测试。

### P0

1. **L146、L1158–L1160 — 停止工作台签发会同时撤掉存量凭据的 Passport 隔离。** L1160 只在仍有工作台入口启用时自动保护原生 Host，L1158 又让非 enforcement Host 直接放行 R1–R3。最后一个工作台关停或回切后，存量 `st:` 会话仍可处于有效期内，而原生刷新会按 SID 旋转并签发原生 access token。模型层的 MFA flow 拦截不覆盖刷新。[原生刷新](/tmp/apiduo-unify-arch/service/auth_session.go:233)

   **替换 L1158–L1160 的隔离开关规则。**「R1–R3 在所有可达原生 Passport 路由上按凭据 scope 拒绝 `st:`，与 Host 灰度和工作台签发开关独立。停发、回切或移除站点后继续执行。首次启用签发前须验证全部 Passport 入口已启用此规则。」

2. **L319、L330、L332 — TOTP 单次消费只对工作台路径成立。** 工作台虽然在行锁内记录实际匹配步，原生登录仍先走 `VerifyTwoFactorCode`，其 TOTP 成功路径既不查消费步，又把 `last_used_at` 写成当前时间，可能覆盖工作台写入的未来匹配步。L332 还会把重放、锁定和错码统一送入失败计数。[原生登录验证](/tmp/apiduo-unify-arch/service/login_verification.go:137) · [原生消费时间更新](/tmp/apiduo-unify-arch/model/twofa.go:277) · [NIST OTP 单次使用要求](https://pages.nist.gov/800-63-4/sp800-63b.html#multi-factor-otp-verifiers)

   **替换 L319、L330、L332 的因子合同。**「登录使用的 TOTP 校验入口共用按认证器记录的单调消费步。在同一行锁下核对启用及锁定状态、验证实际匹配步，并原子推进消费步。`last_used_at` 保留实际使用时间。工作台的推进与会话签发同事务提交。仅错码在原事务回滚后记一次失败，锁定、重放及存储错误各自返回。」

3. **L247、L282、L286 — 新增 CAS 冲突响应会返回 Epay 私钥。** Epay 私钥加入受管集合后，单键写允许调用者提交 `expected_value`，而 L247 要求 409 附当前值。允许混批的普通敏感键也落入该合同。现有配置读取接口明确过滤 `private_key` 等敏感键。[原生配置读取过滤](/tmp/apiduo-unify-arch/controller/option.go:83)

   **替换 L247 的冲突响应。**「409 返回 `code`、规范 `key` 与 `exists`。复用配置读取的敏感键判定，敏感键仅附不含秘密的当前修订号。敏感当前值不得进入响应、错误文本或审计。其余键可附当前值。」

### P1

4. **L196–L198、L324–L331 — 原文件的 MFA 锁序与统一合同相反，CAS 还用整数比较时间列。** L196 规定先锁 `users` 再更新工作台 flow，L324–L328 却明确禁止这一次序。L327 对 `expires_at` 绑定 `nowTime.Unix()`，而 `AuthFlow.ExpiresAt` 是 `time.Time`，PostgreSQL 无法按这份合同执行时间列与整数的比较。[AuthFlow 字段定义](/tmp/apiduo-unify-arch/model/auth_flow.go:46)

   **替换 L324–L331。**「依次锁密码锚点和 `users`，复核账户版本和密码策略，再普通读并核对属于本站的 `st:` flow。取一次 `now := time.Now()`，按主键及 `consumed_at IS NULL AND expires_at > ?` 做 CAS，两个时间参数均使用 `now`。随后锁 2FA 行、核销因子、检查会话限额并插入会话。采用 L197–L198 的 scope 不可变约束。」

5. **L303–L306、L339、L1154–L1157 — 尾斜杠守卫无法在 Gin 重定向前执行。** L303 要求全局关闭自动跳转，L339 和阶段门禁要求保留并由 Gin 中间件拦截。Gin v1.9.1 在查路由时直接发出重定向并返回，随后才轮到匹配路由或 `NoRoute` 的中间件。L339 的一律 404 还会拒绝启用 Host 上精确注册的 `PUT /api/option/`。[Gin 路由调度](/Users/macstudio/go/pkg/mod/github.com/gin-gonic/gin@v1.9.1/gin.go:592) · [受管写入路径](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:267)

   **替换上述挂载与灰度条款。**「保留 Gin 的尾斜杠设置。在进入 `Engine.ServeHTTP` 前，由外层 HTTP handler 对启用 Host 应用精确路由表，拒绝未登记的尾斜杠变体，保留按原路径登记的路由。未启用 Host 交 Gin 原样处理。更新挂载位置、实施门禁及实测预算。」

6. **L248、L254、L267、L277–L285 — Epay 受管写入口仍有两套相互排斥的规则。** L267 和 L277 先按密码三键分流，Epay 请求可在到达 L282 前就交给原生 handler。L284 又允许模型单键校验放行，和 L253、L256 的拒绝合同相反。L245 限定 `patch` 只含密码键，L283 却从 `patch` 取 Epay 更新值，照此执行会校验旧配置后写入新值。[原生单键校验](/tmp/apiduo-unify-arch/model/option.go:249) · [Epay 合并校验实参语义](/tmp/apiduo-unify-arch/setting/operation_setting/payment_setting.go:115)

   **替换分流和合并条款。**「HTTP 在任何原生放行分支前，按六个受管键的等价规则统一归一、去重和分流。模型层要求六键使用规范拼写，非受控写一律拒绝。事务从待落库的 `normalKeys` 提取 `epayPatch`，与锁读 `valueOf` 合并后执行 `ValidateEpaySignOptionSet`，通过才写入。」

7. **L249、L732、L741 — Epay 配置在数据库原子提交后仍会逐键对支付读者可见。** `updateOptionMap` 每次只更新一个键并释放锁。`GetEpayClient` 直接读取签名类型和两把密钥。一次合法的 RSA 切换或换钥因此可能被下单读取为中间组合，并将该组合的配置版本冻结到订单，回调再按冻结版本查找时可能找不到配置。[逐键缓存更新](/tmp/apiduo-unify-arch/model/option.go:465) · [Epay 客户端配置读取](/tmp/apiduo-unify-arch/controller/topup.go:166)

   **替换 L249 的 Epay 发布规则。**「提交后一次性发布完整、不可变的 Epay 配置快照及版本。下单、回调和换钥配置环每次读取同一快照，保留上一完整版本供在途订单使用。」

8. **L108 — 父域清理在主域可能删除同名新 Cookie，规定的 cookiejar 验收无法通过。** Go 1.26 的 `cookiejar` 以 `domain + path + name` 为存储键。在 `apiduo.cn` 上，旧 Domain Cookie 和同名同路径的 host-only Cookie 都归到 `apiduo.cn`，过期指令会删除该键。登录响应里的重发也无法保护后续只返回清理指令的请求。[Go cookiejar 的键定义](/Users/macstudio/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/src/net/http/cookiejar/jar.go:115) · [过期删除逻辑](/Users/macstudio/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/src/net/http/cookiejar/jar.go:291)

   **替换 L108 的清理规则。**「启用 host-only 时，新会话使用版本化的新 Cookie 名。原生签发、读取和退出统一使用新名，清理仅针对旧名及其原 Domain/Path。验收覆盖主域和两个兼容子域。」

9. **L156–L157、L352、L363–L366 — 工作台密码入口的 Go 调用和加密登录路由不完整。** `ValidateAndFill` 是指针接收者，不能直接在 L157 的复合字面量上调用。开启 `PasswordLoginEncryptionEnabled` 后，原生公钥入口位于工作台硬拒绝的 `/api/user/*`，工作台白名单也没有对应入口。[密码校验方法](/tmp/apiduo-unify-arch/model/user.go:1065) · [原生公钥路由](/tmp/apiduo-unify-arch/router/api-router.go:99)

   **替换入口合同。**「先构造可寻址的 `user := model.User{Username: reqUsername, Password: reqPassword}`，再调用 `user.ValidateAndFill()`。工作台精确放行 `GET /api/apiduo/studio/auth/encryption-key`，复用当前公钥响应和 `no-store`。开启加密时，密码入口要求 `password_encrypted` 与 `encryption_key_id`，验证码 `code` 只用于 MFA 完成。」

### P2

10. **L79、L342、L361 — Host 与 `public_origin` 仍只对齐 hostname。** L79 允许同 hostname 的非默认端口，Host 路由会去端口，写请求却按保留端口的 Origin 精确比较。发布后可出现页面可打开、同站密码登录和刷新均返回 403。

    **替换 L79 的发布约束。**「首发工作台仅允许唯一登记 Host 的 HTTPS 默认端口 Origin，规范值省略 `:443`。preflight 与发布共同拒绝其他端口、用户信息、路径、查询和片段。公开 DTO 与写守卫使用同一物化值。」

上一轮已闭环的部分包括 **Coding Key 凭据短路**（L367）、**MFA `2fa` 挑战分流**（L158–L162）、**专用键混批拒绝**（L280）、**争议冲回与逐 grant 明细同步**（L952、L956–L958）及**修复后的冻结平账等式**（L625）。TOTP 的工作台行内锁定检查和 Go 时间类型也已修正，剩余问题在原生与工作台共用因子的消费合同。


---

## 分区 B

FAIL

1. **P0｜L412、L629、L775、L779、L853、L905、L950–L956｜争议仍可在保留本争议已扣额度的情况下关闭。** L952–L956 已修正保持 open 时的逐 grant 冲回、指标重算和原子落盘。L629、L905 的修复恢复路径在现金抵扣归零时仍只释放 V，随后调用关闭函数。若该争议先前已核销 20 单位，关闭后这 20 单位仍留在 U，且活动明细已被清除。L412、L775 的归档结构也仍缺逐 grant 明细，L779 对字段名和初值各给了两种口径。  
   **替换文字** 「`dispute_meta_json.charged_grants` 是本争议逐 grant 留存核销量的唯一字段，初值为 `[]`。所有 `uncoveredFen == 0` 且拟以 `closed_refunded` 关闭的路径，均先锁齐实持 V 与 `charged_grants` 涉及的 grants，以稳定业务键逐 grant 写 `refund_reverse` 冲回本争议留存 U，再释放实持 V。关闭函数在同事务归档最终 `charged_grants`、本轮冲回明细和全部回执，然后清空活动清单。」

2. **P0｜L453、L458–L460、L589–L590、L617–L625｜修复分支可以在硬截止后首次发布并扣费。** 常规交付在持锁状态下超过硬截止或取消截止即拒绝发布。修复分支新增了从非终态写 `done` 并把隔离资产改为 `private` 的路径，但只要求文件与 fence 证据，未执行发布截止裁决。文件已经落盘也可能从未向用户发布。  
   **替换文字** 「修复若需把非终态 batch 首次写成 `done`，须预发现并锁齐显式交付清单中的全部资产行，在锁内复核当前 fence、资产归属、文件持久化和交付清单。完成归属与重放核验后读一次 `DBRealtimeClockUnix(tx)`，按 §4.3 同时裁决硬截止和取消截止。通过才在同事务捕获、写 `done` 并发布清单。截止已过时按到期释放收口，已有正式发布凭证的终态批次仅校正账本。」

3. **P1｜L303、L337、L354、L656、L1155｜Gin 的尾斜杠重定向先于 Host 守卫，精确入口的 404 合同无法兑现。** 根引擎 `Use` 注册的中间件随匹配到的 handler 链执行。Gin v1.9.1 会在重定向分支直接返回，因此受管 Host 的 `POST /v1/chat/completions/` 仍可收到 307。L303 要求全局关闭重定向，L337 又要求保留默认值。 [Gin v1.9.1 路由执行顺序](https://github.com/gin-gonic/gin/blob/v1.9.1/gin.go#L616-L633)  
   **替换文字** 「在调用 Gin `ServeHTTP` 前，由外层 `http.Handler` 对受管 Host 执行尾斜杠检查。除根路径 `/` 外，尾斜杠变体直接返回 404。Gin 保留既有 `RedirectTrailingSlash` 设置，未启用守卫的 Host 继续走原生行为。删去 L303 的全局赋值及 L337、L1155 关于 Gin 中间件先于匹配运行的描述。」

4. **P1｜L339、L650–L658、L662、L1153–L1161｜灰度关闭时，Relay 仍按工作台 Host 拒绝普通 Coding Key。** Cookie 开关与 W1/W2 的切流前检查已写入正文，但 L654、L658、L662 的工作台专属判断只依赖 Host 类型。关闭 Host 守卫后，既有 `/v1/*` 仍会进入 `TokenAuth`，普通 Key 会被新规则拒绝。  
   **替换文字** 「§6 中工作台专属的普通 Key 拒绝与 `ScopeSiteKey` 对当前 Host 的匹配，统一以 `isStudioSurfaceHost(c) && ShouldEnforceStudioGuard(canonicalHost)` 为条件。未启用守卫的 Host 上，既有入口中的普通 Key 走原生鉴权。持久 `site_api` Key 始终执行精确入口、绑定站能力、模型及协议约束，新工作台执行入口按 L1157 关闭。」

5. **P1｜L253、L282、L284｜Epay 非 HTTP 写入仍有互斥规定。** L253 要求模型和 GORM 拒绝全部六个受管键的非受控写，L284 又明确放行 Epay 三键的非受管单键写。现有 `UpdateOption` 会在校验后直接保存行，本身没有受管锚点和组合校验。 [model/option.go](/tmp/apiduo-unify-arch/model/option.go:319)  
   **替换文字** 「Epay 签名三键的 HTTP、模型单键和批量修改均进入同一受管事务。模型入口识别规范键及其大小写变体后委托该事务。事务锁锚点后复用 `valueOf`/`exists` 合并校验，GORM 写守卫拒绝任何未携带受管事务授权的持久化。」

6. **P1｜L447–L450｜公网 IP 策略的闭式表遗漏已登记的非全球 IPv6 地址。** L448 声称表完整，但将 `2001:db8::/32` 写成 `2001::/23` 的子段，并漏掉 `100:0:0:1::/64` 与 `3fff::/20`。`IsGlobalUnicast` 判定单播地址类别，无法补齐 IANA 的可达性限制。 [IANA IPv6 特殊用途地址注册表](https://www.iana.org/assignments/iana-ipv6-special-registry)  
   **替换文字** 「将经版本固定的 IANA IPv4/IPv6 注册表转换为完整静态分类表，逐条显式处理 `Globally Reachable` 为 `False`、空值或 `N/A` 的条目，子段按最长前缀裁决。将 `2001:db8::/32`、`100:0:0:1::/64` 与 `3fff::/20` 独立列入拒绝表，并在解析和拨号验证中使用同一分类器。」

7. **P1｜L354、L656–L657、L669｜搜索站发布门禁仍给未登记入口规定了两个状态码。** L354、L656 已对齐为先查精确入口，未登记返回 404。L669 仍规定门禁未过时任何 Host 下的 `site_search` Key 统一返回 `403 SITE_KEY_SCOPE_CLOSED`。  
   **替换文字** 「发布门禁未通过前，`site_search` 保持 `developer_api=false`、SKU 停售并关闭 Key 签发。`site_search` Key 访问已登记的精确入口时返回 `403 SITE_KEY_SCOPE_CLOSED`，访问未登记入口时按 §6.2 返回 404。」

8. **P2｜L387、L550、L625｜同一修复步骤仍同时要求 `settle_seq` 不变和递增。** L625 末尾新增的 CAS 已和 DDL 对齐，但同一段前半仍命令保持序号不变。  
   **替换文字** 「修复关闭仍为 `reserved` 的 hold 时，以 `WHERE id=? AND status='reserved'` 执行一次条件更新，同时设置终态、`settled_at`、`repair_pending` 和 `repair_reason`，并令 `settle_seq=settle_seq+1`。已终态的 hold 仅清理修复标志及更新审计说明，保留原状态和序号。修复分录仍使用 `repair_id` 做幂等。」

已完整读取分区 B 的 **544 个视图行**（v42 原文 L369–L684），逐条核对上一轮 13 项，并抽查关联章节、Go 鉴权与路由源码。上轮的修复后重放等式、目录持久化、绑定凭据消费、实际 TOTP 步核销、清单外资产写入、零剩余 allocation 和前序未完成时的调度问题已闭环。本轮为只读审查，未修改文件，未执行编译或三库运行验证。


---

## 分区 C

FAIL

分区 C 已读完 `.review-views/partC.txt` 第 1–610 行，覆盖 v42 原文 L685–L1025。已逐项复核第 40 轮 16 项，并抽查现有 Go 路由、PAT、Proof 和易支付实现。下列报告只保留未闭环或本轮新发现的缺陷。

### P0

1. **已结案拒付未占用主动退款的现金上限｜L790、L817–L819、L849、L955。** 订单实收 100 分、发放 100 单位、冻结退款单价 2 分时，50 分拒付可核销 50 单位并结案。订单仍为 `success`，剩余 50 单位又足以覆盖一笔 100 分 `full_compensated` 线下退款。若渠道已实际划走拒付款且两笔资金流水独立，现金流出合计 150 分，两次本地校验均能通过。  
   **替换：**「事务 A、事务 B 和领取执行权时，在订单锁内按渠道资金流水核对已确认退款、已确认拒付扣款及已确认冲正，按真实现金流去重。主动退款上限为原实收减累计净流出，并计入未完成的出款承诺。已结案拒付仍占用该上限。无法证明渠道退款与拒付款是否为同一资金动作时，暂停出款并进入对账。」

### P1

2. **下单能生成可支付订单，当前易支付总闸却能拒绝其合法回调｜L729–L731、L738–L739、L749。** 下单检查站点能力和 `GetEpayClient()`，回调先检查 `isEpayWebhookEnabled()`。源码中后者还依赖当前支付合规开关和 `PayMethods` 非空。即使订单所需旧验签配置完整，清空支付方式也会在读取订单前拒绝通知。 [下单客户端](/tmp/apiduo-unify-arch/controller/topup.go:166) · [回调开关](/tmp/apiduo-unify-arch/controller/payment_webhook_availability.go:97)  
   **替换：**「新订单同时校验工作台接单门禁、易支付接单资格和实际支付方式。已落库订单的回调按订单冻结的商户和配置版本验签。关闭新单或移除现行支付方式时，须保留旧单的通知受理和核验资格至退役。」

3. **下单重放未冻结可重建的原收银台请求｜L718、L729–L732。** 幂等摘要不含支付方式，提交前只明确冻结商户和配置版本。首次提交后响应丢失，再遇回调地址或支付方式变化时，`pending` 分支没有保证可用的原请求，也没有定义「参数不可重放」的回执。 [现有 `PurchaseArgs` 调用](/tmp/apiduo-unify-arch/controller/topup.go:393)  
   **替换：**「提交订单前冻结完整规范化 `PurchaseArgs`、签名配置版本和 `trade_no`。摘要纳入客户端可选且影响支付的字段，包含支付方式。回跳 URL 统一从本站配置生成。`pending` 同参重放按冻结请求与配置重建原参数；暂时无法重建时返回原 `trade_no` 和可重试错误码。」

4. **已领取退款仍存在无法恢复的崩溃点｜L786、L829–L830、L841–L842。** 渠道发送器在窗口截止后停止补送，官方无单又不能退役。线下领取虽持久化指令，但提交前崩溃后，再调用领取会被 `refund_pending` 前置条件挡住，确认也只能等待机构终态。两条路径均可永久占住 V。  
   **替换：**「`refunding` 恢复器按冻结配置、原 `out_refund_no` 和原指令恢复渠道与线下操作。查单无记录时，在机构幂等保障内补送同一指令。若设重试截止，启用前须验证机构可按原键永久封禁该指令并出具不可逆未出款证据。只有取得该证据才允许失败退役；缺乏恢复保障的机构保持关闭。」

5. **争议入口拒绝在途退款状态，下游却依赖两者并存｜L877、L890、L852–L858。** 已履约订单进入 `refund_freezing`、`refund_pending` 或 `refunding` 后，L877 的状态白名单拒绝登记。L890 的在途登记分支以及 C-5 随后的现金抵扣、V 移交因此不可达。  
   **替换：**「历史查重后，以 `paid_at > 0` 和已履约渠道交易号判定已履约。允许 `success`、`refunded` 及三个退款活动状态。活动状态须与 `active_refund_op_id` 一致。登记争议保留现有退款状态和执行权，后续由 C-5 处理抵扣或移交。」

6. **争议关闭调用方未锁全解冻所需闭包｜L775、L780、L828、L832、L845、L933、L938–L939、L955。** C-1 要求 `maybeReleaseReserveBlockTx` 在持有闭包锁后复核，裁定和退款终结却只要求锁本订单发放行或本次涉及的 grants。关联 hold 可以把闭包扩展到其它 grant，按现文执行会陷入持锁后补锁，或关闭后无法完成解冻。  
   **替换：**「所有调用 `closeOpenDisputeTx` 或 `maybeReleaseReserveBlockTx` 的资金事务，先发现相关 grant/hold 闭包，再按订单锁、闭包 grant ID 升序加锁并复核。锁后发现闭包扩展则整笔回滚重试。逐 grant 校验归属，关联其它订单的行不得用当前订单状态解除冻结。」

7. **赠送额度仍可能被当作付费数量退现｜L790、L795、L797、L813–L817、L868。** 快照按量纲只有一份 `qty` 和 `has_refund_value`，无法表达同一 `unit_code` 同时包含付费量和不可退赠送量。比例退款又能在订单全部冻结 grant 上分配 V。付费 grant 用尽后，可锁赠送 grant 并按付费比例退现。L797 还把已被 L795 排除的 `order.grant_ids` 写回执行步骤。  
   **替换：**「履约归属统一以 `studio_grants.order_id` 查询。冻结到发放批次的 `grant_id`、量纲、数量和退款资格，允许同量纲分开记录付费与赠送批次。事务 A 的 `grant_ids` 只作本次保全集合。比例退款的分母和可锁候选都只含有退款资格的同一量纲批次；无退款价值的赠送批次可保全，现金计价为零。」

8. **争议补锁与裁定仍使用两套金额分母｜L868–L874、L878、L927–L929、L940、L954。** 补锁按整单 `AmountFen` 反算每个量纲的覆盖分，裁定使用 `basisFen[u]`。例如 100 分订单两个量纲各承担 50 分、各发 100 单位，某量纲已保障 25 单位时，两处分别算 25 分和 12 分。另有只验净额非负、却要求 `ΣshareFen == uncoveredFen` 且 `shareFen[u] <= basisFen[u]` 的不可满足输入。  
   **替换：**「登记、补锁和裁定共用一个折算函数。先剔除无现金面额的赠送量纲，再按冻结权重生成 `basisFen`，以 `basisFen` 为逐量纲上限确定性分配净额。权益折算只接收 `0 <= uncoveredFen <= order.AmountFen`，超出部分单列对账。补锁与裁定均用 `min(shareFen[u], floorDiv(basisFen[u]*min(grantedQtyTotal[u], securedQty[u]), grantedQtyTotal[u]))` 算覆盖分，零面额返回零。」

9. **启停与核验版本的修订未贯穿退款状态机｜L785、L811、L821、L826、L829、L838、L842。** L785 仍规定事务 A 前置硬检查，L826 却要求先回放历史。L829、L838、L842 又采用 `enabled` 或「已启用」，而事务 B 重写 JSON 的清单未保留 `verifier_version`。按这些分支实现，停用机构可截断原回执或阻断已出款退款入账。  
   **替换：**「鉴权和 Proof 后，先在订单锁内查历史及活动回执。只有全新创建和首次领取检查 `accept_new`。事务 A 冻结 `verifier_version`，修复、预检及领取均合并更新 JSON 并保留该版本。已领取操作只按冻结版本的 `verify_enabled` 核验，保留该能力直至退役。」

10. **异步图片入口会触发启动自检误失败｜L997–L999。** `/async/v1/images/generations` 由 `NoRoute` 分发器通过 endpoint 注册表解析，实际静态注册的提交路由是 `/v1/images/generations/async`。逐字比对 Gin 静态路由清单会把合法入口判为缺失。 [入口与落点](/tmp/apiduo-unify-arch/pkg/endpoint/async.go:43) · [静态注册](/tmp/apiduo-unify-arch/router/apiduo_image_async_alias.go:54) · [分发器挂接](/tmp/apiduo-unify-arch/router/main.go:36)  
    **替换：**「启动时分别验证静态入口和 dispatcher 别名。异步图片入口以 `endpoint.LookupAsync` 验证别名，再核对其 `Submit` 落点已注册对应的 Gin POST 路由及 `NoRoute` 分发链已挂接。」

### P2

11. **凭证身份存在三种互斥编码｜L412、L762–L767、L838–L839、L848。** 规范四元组的 64 位 hex、原始冒号拼串、对 UID 再哈希同时被规定为落库或去重格式。不同写入路径可能为同一凭证生成不同唯一键，原始拼串也无法保证写入 `asciiKey(64)`。  
    **替换：**「适配器只返回经核验的机构、出款账户和官方退款流水字段。账本统一规范化并编码字段元组，生成 `voucherUID = hex(SHA256(canonicalJSON(tuple)))`。订单存 `voucherUID`，分录键统一为 `refund_voucher_claim:` 加 `voucherUID`。完整核验字段留审计 JSON；已有旧格式分录须纳入兼容查重。」

12. **二分上中位数仍会溢出，跨量纲分支仍引用未定义总量｜L817–L821、L850。** 当 `lo=0`、`hi=math.MaxInt64` 时，`hi-lo+1` 溢出。L817 明确 `full_compensated` 不定义 `Qlock`，L818–L821 和 L850 却要求跨量纲求和或写入该值。  
    **替换：**「取 `mid := hi - (hi-lo)/2`。公共门槛要求 `locked_grants` 非空且每行 `locked > 0`，`coverage_fen = actual_refund_fen`。仅 `proportional` 校验 `Qlock > 0` 并持久化 `locked_total_qty`。`full_compensated` 只按 `locked_qty_by_unit` 记录和归档锁量。」

13. **跨站赠送写入了 DDL 未定义的字段｜L385、L868。** L868 要求履约写 `studio_grants.cross_site=true`，固定表定义没有该列。  
    **替换：**「跨站赠送行写入原订单 `order_id` 和受赠站 `site_key`。以 `grant.site_key != order.site_key` 判定跨站归属。」


---

## 分区 D

FAIL

已按每批最多 60 行无截断读完分区 D 的 454 个视图行，覆盖 v42 原 L1026–L1222。以下行号均为 v42 原行号。核对为文档和 Go 源码静态审查。

### P0

1. **L1162、L1193、L1210 ↔ L319：原生 Passport 写入会倒退工作台 TOTP 消费水位。** v42 已改为记录实际匹配步，但仍复用 `TwoFA.LastUsedAt`。`model/twofa.go:275–301` 的原生校验成功后直接写服务器当前时间。若工作台在第 `k` 步接受 `k+1` 步验证码，随后原生路径接受同一验证码，便会把 `LastUsedAt` 从 `k+1` 步起点回写到更早的当前时间。此后另一条工作台 flow 可再次消费该验证码。`model/twofa.go:21`、`common/totp.go:38–46`。  
   **替换文字**：原生与工作台 TOTP 使用同一持久化消费水位。两端在同一 `TwoFA` 行锁下匹配实际时间步，只接受严格晚于已消费步的验证码，并在事务中推进水位。备用码及一般使用时间统计不得修改该水位。验收覆盖 `工作台接受未来一步 → 原生提交同码 → 新工作台 flow 提交同码`，后两次均拒绝。

### P1

2. **L1152–L1155、L1162 ↔ L337、L126：Gin 守卫无法抢在自动重定向前执行，尾斜杠规则还会封死正式管理路由。** Gin v1.9.1 的 `handleHTTPRequest` 在匹配失败时直接执行 `redirectTrailingSlash`，发生在 `NoRoute` handler 链之前。反过来，`router/api-router.go:257,261` 确实注册了 `GET /api/option/` 和 `PUT /api/option/`。对受管 Host 无条件拒绝所有尾斜杠路径，会在 Root 鉴权及受管写入口前拦下这两个正式路由。  
   **替换文字**：在传给 `http.Server.Handler` 的 Gin 外层执行逐 Host 路径判定。对启用隔离的 Host，按实际注册的 method/path 区分正式路径和重定向变体，仅拦截受保护路径的非规范变体。主站正式注册的 `GET/PUT /api/option/` 继续进入 Gin 鉴权和受管处理。未启用 Host 保留既有 Gin 重定向行为。

3. **L1070、L1090、L1118、L1139–L1142：批次身份在完成提交时可丢失，直接回切仍漏检指针之外的批次。** L1118 要求 `kind`、`cycle_id` 和 `recovery_attempt_id` 决定能否复用 ID，L1070、L1090 却用缺这些字段的对象初始化及替换 `current_batch`。按 L1090 落库后若进程退出，恢复脚本无法证明已完成批次属于同一尝试。L1140 仍只在两个指针中择一，遗漏本站其他导入批次；首次直接回切又已把 `current_batch` 置空，L1141 从它归档的做法无法为原零 grant 批次补写最终撤销凭据。  
   **替换文字**：分配时一次持久化周期、批次类型及恢复尝试 ID，完成提交在原记录上合并对账字段。直接回切与恢复均在本站行锁下核验 `active/pending/current` 指针、批次档案与本站全部非空导入批次 ID 的并集，纳入所有 grant 状态和零 grant 批次。逐批确认撤销后同事务写最终凭据并清理相应指针；出现无法归属的证据则中止。

4. **L1116–L1118、L1141–L1142、L1161：中断恢复仍有可绕过的停源、守卫和幂等验证步骤。** 正常接管 a 可在只验 `site-context` 和证明哈希后成功返回，跳过 c 的批次五要素核验。回切会把 Node 的 `--restart` 恢复为 `yes`，但恢复 W1 只写 `docker stop`；它还绕过正常路径的步骤 d 与 L1161 前置门禁。  
   **替换文字**：`w1_stopped` 的重跑只读分支在无副作用下统一核验当前 Go ingress、守卫、证明和批次五要素，通过后才成功返回。正常接管与恢复 W1 共用停源和切换步骤：设 `--restart=no`、停 Node 并确认退出及源写冻结；用 Go 回环入口携带目标 Host 验证守卫；切 Go 时移除本轮维护拦截并 reload，再做公网验证。

5. **L1121、L1133–L1134、L1142：证明刷新仍缺少文件与数据库之间的崩溃一致性，W2 也未验证所记录的实际构建。** 刷新若先覆盖约定的单一证明文件，再在 CAS 前退出或遇到修订竞争，DB 仍指向旧哈希，磁盘却只剩新证明。W2 只比 `common.Version`，同版本不同提交的 Go 实例可通过；磁盘配置哈希也无法证明 nginx 已加载该配置。  
   **替换文字**：正常接管、恢复 W1 和原地刷新共用完整证明结构。持站点排他锁完成公网验证后，按证明哈希写入不可变文件并持久化，再以 DB CAS 切换引用，旧引用文件保留到提交确认。W2 在同一排他范围内按 DB 哈希读取文件，复核站点、修订、批次、实际服务构建标识及已成功加载并经入口验证的 nginx 配置和 upstream。

### P2

6. **L1200 ↔ L1198、L780：`reserve_blocked` 总表仍把唯一解冻入口写成唯一写入口。** L1198 明确要求修复登记写 `true`，L1200 的“只由……写”与之冲突。  
   **替换文字**：`maybeReleaseReserveBlockTx` 是唯一将 `reserve_blocked` 写为 `false` 的入口。修复登记及正文规定的冻结路径写 `true`，解冻前按 L780 核验关联订单与全部修复覆盖。

7. **L1216 ↔ L387、L625：修复收口对同一个 `settle_seq` 同时要求保持和递增。** L625 的步骤说明写“不变”，同段 SQL 和 L387 都要求关掉 `reserved` hold 时加一。  
   **替换文字**：修复将 `reserved` hold 推到终态时，同一条 CAS 将 `settle_seq` 加一。已终态 hold 保持原序号。修复分录幂等键独立使用 `repair_id`。

上轮已闭环的项包括成立裁定净额下调及归零时的 `charged_grants` 同步冲回（L950–L956）、修复后重放平账等式（L623）、Epay 六键受管集合与锚点锁读（L253–L283），以及两个会话入口分别校验模板、入口收指针并逐次复制值（L308–L323、L1210）。正常接管先查状态、关闸时可原地刷新证明、回切开闩时移走旧批次也已补入，剩余执行路径冲突见上。


---

