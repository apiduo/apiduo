# Codex 对抗审查第 3 轮原文（会话 01a2d297-29c2-7d10-900e-a96e63403af3，模型 gpt-6.2-sol，2027-01-02）

## 1. 总体裁决

**NO-GO。** 去 Node 和统一 `SiteManifest` 的方向成立，但 v3 仍允许工作台刷新凭据跨入原生 Passport、未知采购结果错绑用户，以及 W1 回切与 W2 开闸同时成功，现稿不能作为资金和认证路径的实施合同。

## 2. 第 2 轮 P0-A 至 P0-G 复核

| 项目 | 状态 | 证据 |
|---|---|---|
| **P0-A · Coding 站点池** | **未闭环** | §6.2 已补齐 `coding_enabled=true`、`entitlement_version>=1`、个人非席位、`window_mode='exempt'` 和禁止钱包溢出。§6.1 第 480 行描述的同站候选集合只筛 `coding_enabled`、活跃和到期，§6.2 只约束新 SKU。若同站已有旧池，回退仍可能选入不满足豁免或版本条件的行。 [v3 §6.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:480) |
| **P0-B · 端点、模型与搜索计费** | **未闭环** | `TargetID` 精确名和搜索 `deepseek-search` 的模型 Gate 方向正确，搜索也已选定网关生效的 `fixed()` 价格。第 505–507 行却把守卫限定到 `/v1` relay 和当前 Manifest 声明了限制的站点。撤掉声明、关闭能力或改走其他接受 Coding Key 的入口，合同没有要求拒绝这个存量 Key。 [v3 §6.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:503) |
| **P0-C · 跨站会话** | **未闭环** | 工作台的 host-only Cookie、站点 access token 和刷新前 `LoginMethod` 校验封住了工作台入口的一侧。反向仍开放：工作台直接下发原生 `bundle.RefreshToken`，原生 Passport 保持原样。旧父域 Cookie 也仍会投递给路径匹配的子域，Go 返回 404 发生在请求抵达之后。§7.1 还要求工作台登录调用 §3.2 明确封禁的 `/api/user/login`。 [v3 §3.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:199) · [v3 §7.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:552) |
| **P0-D · 预扣、事务与幂等** | **未闭环** | 显式 `tx`、按 grant ID 加锁、资格谓词、请求摘要和 hold 唯一键已落定。第 404 行只要求重跑 Reserve 步骤，第 359 行的事务还创建 job 和全部 batch。第 396、420 行也未定义流水的统一记账口径，无法从流水正确重建部分交付时的实扣与退回。 [v3 §5.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:358) · [v3 §5.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:396) |
| **P0-E · 未知态、取消与交付** | **未闭环** | `submitting` 接管、禁止重发和独立取消标志已闭环。退款和发布若都执行规定的同库 CAS，正常路径只有一个胜者。仍有三个缺口：日志时间窗可能认领别人的产物，发布 CAS 缺少硬截止且不接受同步完成时的 `submitting`，超期清扫发现终态或缺失 batch 时没有 hold 收口分支。 [v3 §4.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:323) · [v3 §5.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:439) |
| **P0-F · 支付与退款** | **未闭环** | 专用已验签回调、精确分值、渠道交易号唯一及同事务履约已成立，退款核销公式正确。缺口在退款进行中的 grant：活跃 hold 释放后可重新变成可用余额，启动时登记的欠额又可能继续包含这部分。拒付和已发出的退款也缺少共同的外部资金状态。 [v3 §7.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:629) |
| **P0-G · W1/W2** | **未闭环** | 最终快照、源哈希、持久开闸 CAS 和隔离测试站均已补齐。第 799 行的回切脚本有锁，第 803–804 行的开闸 HTTP 路径没有加入同一排他协议。回切读到 `closed` 后，开闸仍可提交，随后脚本继续恢复 Node。§6 的原生订阅与 Key 路径也未明确纳入数据层开闸约束。 [v3 §10.1](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:794) |

**退款公式验算通过。** 设总额 `T=100`、已核销 `U=30`、活跃 hold `H=20`、待回收 `R=0`，可用为 `50`。冻结 `r=40` 后可用为 `10`，确认时 `U+=40, R-=40` 后仍为 `10`。随后 hold 若实扣 `12`、释放 `8`，可用变为 `18`，守恒式仍成立。待修的是**退款期间释放的 8 应进入可用余额还是退款回收，以及欠额何时计算**。 [v3 §7.3-C](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:636)

## 3. P0 合同修订文字

1. **§3.1、§3.1.1、§7.1、§10.1／10.2｜双向隔离凭据。** 源码确认会话创建生成原生 `SID.secret` 并交给 `issueAuthBundle`，`ValidateLoginSession` 本身也不筛 `LoginMethod`。自有 access token 无法约束原生 refresh 入口。仅在 Go 忽略父域 Cookie，也保护不了仍在线的 Node。替换为：
   > 正式开放工作台前，将原生 Passport refresh 的浏览器投递范围收敛到主站、tokenplan、WorkBuddy 各自 Host，停收并撤销可在兄弟域重放的旧父域凭据。工作台对外仅下发工作台凭据。原生 Passport 的鉴权、刷新和退出入口一律拒绝 `LoginMethod` 以 `st:` 开头的会话。工作台鉴权、刷新和退出均校验 `LoginMethod == "st:"+siteKey`，刷新和退出在修改会话前完成校验。工作台密码登录必须执行账号当前的登录方式限制和 MFA 要求，无法满足时拒绝签发。工作台 SPA 认证只调用 `/api/apiduo/studio/auth/*`。工作台 Origin 不加入原生 Passport 信任列表。工作台浏览器写请求拒绝兄弟域、缺失及 `null` Origin，禁止凭据型跨源 CORS。
   
   这项迁移可能需要存量用户重新登录，须删除无条件的“零踢下线”承诺。同步将 §3.2 第 235 行改为“显式兼容 Host 逐一登记，未登记 Host 在 API 和 SPA 回退前拒绝”。[会话创建源码](/tmp/apiduo-unify-arch/service/auth_session.go:89) · [会话校验源码](/tmp/apiduo-unify-arch/service/auth_session.go:130) · [OWASP 会话管理](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html#domain-and-path-attributes)

2. **§6.2 第 3 项、§6.3 搜索发布门禁｜存量 Key 和实际扣费都按绑定站点执行。** 替换为：
   > 受限身份由 Key 的持久站点归属决定。凡接受该类 Key 的入口，认证后、选渠和预扣前一律按绑定站点校验能力开关及规范化后的 method、route、model、protocol。站点缺失、关闭或未声明规则时拒绝，`/v1/models` 执行同样的能力判断后过滤。认证和后续调账只可使用满足本站、本人、活跃、未到期、Coding-enabled、当前权益版本、个人非席位且 `exempt` 的池。预扣、实扣、补扣和释放共享冻结的计费快照与资金来源。搜索能力关闭时，在任何 Host 都拒绝使用该站 Key，并禁止发售 SKU 和签发 Key。

3. **§5.1–5.2｜业务事务重试及流水。** 替换第 397、404、420 行的相关合同：
   > 重试由业务事务所有者从头重放整个事务。任务请求在 job 层保存规范化摘要，每个 batch 从原请求键派生稳定且互异的 hold 键。同键竞争或提交未知时，按业务主键重读并核对摘要，返回已提交的完整 job 及其 batches，或在确认无结果后重跑。流水区分可用余额变化与实扣：Reserve 从可用转入冻结，Capture 从冻结转入已核销，Release 将未捕获部分转回可用。部分交付必须记录捕获与释放两项，每项有独立唯一键，汇总后与 grant 的各余额桶变化一致。

4. **§3.3、§5.3 第 445–450 行、§8.3 第 2 项｜采购回执归属。** 单账号最多一笔待确认提交仍允许上一笔已知任务迟到记账，也允许失联提交释放锁后出现下一笔。`logs` 与 `tasks` 两边匹配同一个网关请求，只能证明它们互相对应。替换为：
   > 只有持久绑定到当前 `operation_id` 的可信网关回执或任务记录可以恢复交付。无精确关联的时间窗、模型、采购账号及日志候选只供平台对账，禁止补写用户批次的任务 ID。若首发未实现失联后的精确关联，保持未知态，到期释放用户 hold 并终止交付，平台成本继续对账。提前判定未受理须有网关明确拒绝或确认全额冲回的证据。

5. **§4.3 第 2 步、§5.3 取消与清扫｜发布与到期收口采用同一合同。** 替换现有发布 CAS 及清扫说明：
   > 发布事务以数据库时间，在批次和 hold 的串行化写入点校验当前 fence、预期阶段、`settled_at IS NULL`、hold 仍为 `reserved` 且当前时间早于其 `max_settle_at`。已请求取消的，还必须早于 `cancel_deadline`。同步结果可从持有确切回执的 `submitting` 发布，异步结果从 `polling` 发布。任何产物均须先写入不可直出的最终路径，再由同一事务提交批次、hold、资产行和输出。提交结果未知时重读数据库，清理器不得删除仍可提交或已经提交的文件。到期收口只释放尚为 `reserved` 的 hold。关联批次缺失或已终态时，按异常分支核对交付证据并告警，隔离未结算产物后收口，禁止持续空转。截止时刻起禁止交付，释放由清扫周期和事务重试完成。
   
   这也消除了 §4.3 残留的“提交后再重命名”分支。按原子发布与读取合同，**已释放 hold 的批次没有合法产物读取路径**。现稿缺的是对截止、错误归属和异常清扫的统一约束。

6. **§4.3 第 321 行｜下载信任边界。** “网关返回的 `result_url` **或**已登记域”把初始 URL 放在白名单之外。替换为：
   > 初始 URL 与每次跳转均须匹配受信来源的 scheme、host、port 白名单，实际连接地址必须通过同一网络边界校验。仅允许明示登记的内部资产端点。下载不转发用户或采购凭据。源文件只由资产鉴权路径读取，静态服务不得挂载资产根目录。
   
   DNS 解析与拨号如何绑定、路径约束如何实现，属于实施验证。 [OWASP SSRF 防护](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html#domain-name)

7. **§4.2 第 280、293 行与 §7.3-C｜先结清 hold，再固定退款差额。** 将“仅冻结空闲量、按发起时差额登记欠额”和拒付分支替换为：
   > 退款或拒付意图以订单及外部操作号持久化。原发放 grant 与全部跨站赠送 grant 在同一事务内禁止新 Reserve，已有 hold 只可按原合同结算或释放。待这些 hold 终态后，逐 grant 冻结最终可回收额并记录其明细，再发起主动渠道退款。全额退款须覆盖跨站赠送的追回，已消费缺口按原 grant 的站点、用户、单位和池归属持久记录。渠道确认成功时仅将本操作冻结的数量由 `amount_revoking` 转入 `amount_used`，确认失败时撤销本操作的冻结与欠额。结果未知时只对账同一外部操作。拒付以外部争议号幂等入账，与在途或已完成退款合并核对净退款额，同一笔资金只回收一次。渠道无法可靠查询或证明结果时，在线退款保持关闭。
   
   §7.3-B 的换钥条件也应改为“渠道确认旧配置下全部订单和未决退款已收口，旧通知仍可按订单验签或已结束接收义务”。本地订单 TTL 本身不能证明未收款。第 292 行支付交易号 DDL 只保留可空列与组合唯一索引。

8. **§7.4 第 656 行、权限表及 §7.1 第 551 行｜角色、scope、目标站统一。** 抽查确认 `RootAuth()` 先查角色，再对 PAT 查路由规则。因此第 656 行允许退款、拒付使用 `billing:write` 与第 675–677 行拒绝 PAT 是实质矛盾。替换为：
   > 卡密和客服补偿要求 `RootAuth()`，PAT 另须 `billing:write`。退款、退款确认、拒付登记和开闸要求主站 Root 浏览器会话、精确主站 Origin 和近期重新认证，拒绝 PAT。管理目标以路径中的 canonical `site_key` 为准，核对对象实际归属，禁止从 Host 站点或客户端正文推断目标。所有新管理路由仅在显式主站入口开放。
   
   明确这张权限表为唯一合同，并删除 §7.1 的管理目标必须等于 Host 站点。 [RootAuth 源码](/tmp/apiduo-unify-arch/middleware/auth.go:55) · [OWASP 敏感操作重新认证](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#require-re-authentication-for-sensitive-features)

9. **§9、§10.1｜切流排他、资金入口及既有订单。** 替换 W1/W2 栅栏和回切条款：
   > 开闸与回切必须取得同一站点的排他控制权，覆盖数据库裁决、nginx 指向和源进程状态。回切期间开闸入口必须拒绝，开闸必须验证 Go 已接管且源 Node 已停。所有正式站业务写入按实际受影响站点在数据层检查 `write_gate`，包括主域回调、赠送、开发者 SKU／订阅／Key、后台文件或数据库写入。W1 导入使用仅接受白名单与源哈希的离线授权。创建可付款订单前，必须确认订单站及冻结 SKU 中所有赠送目标站均已开闸。隔离测试站通过独立受信入口访问，使用独立测试采购身份和支付配置。
   
   §9 的 **32 个表名和单列 `user_version` 已满足逐名要求**。统一非零规则为“待支付订单、在途 job 或 reserved hold 先在源端收口，复核最终快照。新增终态历史默认阻断，只有经确认的精确白名单可离线归档，不进入可履约、可退款的新订单集合”。这样解决了第 738–744 行“非零停止”与“排空后继续”的冲突。

## 4. 实施门禁

- **三库与故障注入。** 按 §10.2 在真实三库验证全新安装、旧版升级和连续两次迁移，覆盖独立 ClickHouse 日志库。验证整事务重试、部分结算对账、同键多 batch、提交结果未知、退款与发布并发、截止恰好到点、孤儿清理以及跨站赠送退款。
- **认证与权限。** 按 ASVS 5.0.0 的会话 Cookie、会话终止及认证控制验收。覆盖双向错站、旧父域凭据、刷新重放、兄弟域 Origin、MFA、PAT 角色与 scope 组合。`RootAuth` 和会话签发是本轮两处源码抽查，未执行运行时回归。 [OWASP ASVS 5.0.0](https://asvs.owasp.org/)
- **扣费与支付。** `fixed()` 的现网生效价解析、RPM 和并发参数是否贯穿实际路由、商户 GET/POST 编码及渠道退款查询能力，用集成实测裁定。分别核对展示报价、预扣、实扣、退款以及其他池和钱包零变动。专项验收前保持对应能力关闭。
- **定稿一致性。** §2.1 的“完整自包含”统一为 §10.2 的“物化声明与固定引用，动态投影单列来源版本”。首次加载的 `/api/status` 采用 §3.2 已写明的本站投影合同，并删去备用分支。将 §10.2 的 `jobs pending/running`、管理页面跳转等表述与最终状态枚举及主站入口同步。此类编辑本身不构成新的架构 P0。

本轮按行分段读完 v3 全部 891 行及前两轮审查。裁决基于静态合同和两处源码抽查，未执行部署、真实扣费或三库测试。 [第 1 轮审查](/tmp/apiduo-unify-arch/docs/apiduo/reviews/2027-01-02/codex-go-native-unify-review-1.md) · [第 2 轮审查](/tmp/apiduo-unify-arch/docs/apiduo/reviews/2027-01-02/codex-go-native-unify-review-2.md)