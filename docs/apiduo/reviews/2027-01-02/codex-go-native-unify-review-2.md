# Codex 对抗审查第 2 轮原文（会话 01a2d28c-f97e-7731-ae38-d1d4e168b10f，模型 gpt-6.2-sol，2027-01-02）

注：Codex 沙箱为只读未落盘 `-o` 文件，以下正文取自其 stdout 最终输出全文。

## 1. 总体裁决

**NO-GO。** Go 单进程与统一 `SiteManifest` 的方向成立，但 v2 仍缺少可执行的跨站会话隔离、开发者 API 授权扣费合同、任务终态恢复和切流写入栅栏，现稿不能作为生产切流依据。

## 2. 首轮问题复核

| 首轮问题 | 状态 | 已落实的设计与剩余缺口 |
|---|---|---|
| P0-1 Host 服务端矩阵 | **部分闭环** | 主站 `full`、工作台独立 `studio` 策略、请求内固定站点快照均成立。`coding_compat` 仍以“现网全部放行”为合同，工作台业务与管理仍按组描述，未知 Host 拒绝还允许回落。缺少网关全路由默认拒绝及 `/panel`、`/stats` 入口门禁。 |
| P0-2 会话与 SSO | **部分闭环** | 删除自造 SSO 票据，复用 Passport，加入精确同源。父域 refresh Cookie 继续跨站分发，会话与 access token 仍无站点绑定规则，旧会话迁移和 OAuth 回调绑定也未定稿。 |
| P0-3 翻译与搜索授权扣费 | **部分闭环** | 标准端点、翻译按 token、无 5h/7d 窗口、关闭字符包和跨池抵扣已明确。普通订阅不能直接接 `sk-coding-*`。协议字段未形成请求门禁，前缀不能表达本站精确授权，搜索计费仍有两个未裁定分支。 |
| P0-4 未知态、fence、退款与原子性 | **部分闭环** | 资金写入同事务、取消超时后隔离产物的方向成立。过期 `submitting` 仍无人接管，账本事务缺少明确的事务传递接口，资产发布顺序互相冲突，人工挂账没有释放上限。 |
| P0-5 支付路由与履约 | **部分闭环** | `studio_orders`、主域专用回调、冻结 SKU、唯一渠道交易号和默认关闭在线支付已确定。回调传输合同、商户换钥、退款与拒付状态机仍缺，SQLite 写锁前提写错。 |
| P0-6 最后回切点 | **部分闭环** | W2 后仅允许兼容 Go 回滚或向前修复，原则已定。W1 尚无覆盖跨站赠送、回调和后台写入的硬栅栏，W2 记录与开闸也未定义为一次持久状态转换。 |
| P0-7 scope 与采购密钥 | **部分闭环** | 密钥仅由部署 `.env` 供给、无上传 API、开发者 Key 禁止 PAT 派生。仍允许回显实际 Key 前缀，财务操作复用 `wallet:write`，同一文档对管理角色和开发者日志 PAT 规则有冲突。 |
| P1-1 唯一写源及版本 | **部分闭环** | 订阅、工作台 SKU、WorkBuddy 费率已指定唯一写源。完整物化快照与运行时投影的哈希覆盖范围仍有歧义，公开报价变更时缺少下单前重确认。 |
| P1-2 迁移和对象权限 | **部分闭环** | 目标 13 表可数清，旧图离线归档，影子用户按 `external_id` 映射。旧 32 表映射无法逐名核验，导入例外规则互斥，历史新手礼与运行时发礼键未接通，公开素材读缺少站点过滤。 |
| P1-3 采购计价和资源隔离 | **部分闭环** | 用户实扣、采购 quota、供应商 COGS 已分开，明确跨库异步对账。关联头名称不一致，成本缺少可验证的归属路径，用户公平调度、站点队列上限及并发准入未冻结。 |
| P1-4 可执行验收 | **部分闭环** | 增加真实三库、并发、故障注入、旧库升级和重复迁移门禁。仍缺实际版本矩阵、独立日志库、提交结果未知、金额及计费用量边界的明确用例。 |
| P2-1 前端共享产物与缓存 | **部分闭环** | 已删除跨域缓存收益，加入懒加载与主站入口 JS 增幅 `<2%`。还需对工作台冷启动、重复访问设门禁，并验证同一 Host 切换账号时私有查询缓存被清除或按用户隔离。 |

## 3. 新发现及可直接写入 v3 的修改

### P0-A · `CodingPlanToken` 支持 Coding-enabled 站点池，普通订阅行会被拒绝

- **【证据】** `authenticateCodingPlanToken` 首先检查全局 `IsCodingPlanEnabled()`，再调用 `GetCodingPlanSubscriptionForToken`。后者在进入站点池分支**之前**检查归属与 `subscription.CodingEnabled`，失败返回 `ErrCodingPlanSubscriptionMissing`，鉴权层映射为 403。站点池分支确实存在，条件是非空 `SiteKey`、`EntitlementVersion >= 1`、个人非席位 Key、非团队订阅。该分支允许同站池回退并聚合模型前缀及费率。`exempt` 是窗口模式，既不代替 `CodingEnabled`，也不证明端到端扣费成功。 [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:732) · [model/apiduo_coding_plan_auth.go](/tmp/apiduo-unify-arch/model/apiduo_coding_plan_auth.go:28)
- **【修改】** §6.1 写死：“首发 API SKU 必须生成 `coding_enabled=true`、`entitlement_version>=1`、`site_key=本站`、`window_mode=exempt` 的个人站点池订阅。全局 Coding Plan 开关关闭时 API 禁用。预扣、补扣、释放与结算只允许作用于已选定的同站池，禁止回退到钱包、普通订阅和其他站点；池内候选须满足本站准入规则。” §10 加发行门禁，验证普通订阅 403、正确池实扣、同站替代池费率、余额不足时其他池和钱包零变动、无滚动窗口扣记。合同未通过时保持 API SKU 和 Key 签发关闭。

### P0-B · `deepseek-search` 会进入现有 Gate，匹配才放行

- **【证据】** `endpoint.Match` 将 `tools.search` 的模型填为 `spec.Model`，即 `deepseek-search`。`Distribute` 随后把 `modelRequest.Model` 交给 `enforceCodingPlanModelGate`。该 Gate 对 `sk-coding-*` 检查订阅生效的前缀集合并调用 `codingplan.MatchModel`。因此，**path-implied 搜索不会跳过 Gate**。有效前缀匹配时放行，否则以 `model_not_allowed` 拒绝。限制单个 SKU 的额外前缀不足以约束同站池合并后的权限。`authenticateCodingPlanToken` 也未按 `token.Protocols` 拒绝请求。 [pkg/endpoint/registry.go](/tmp/apiduo-unify-arch/pkg/endpoint/registry.go:66) · [middleware/distributor.go](/tmp/apiduo-unify-arch/middleware/distributor.go:530) · [middleware/distributor.go](/tmp/apiduo-unify-arch/middleware/distributor.go:116) · [middleware/apiduo_coding_plan_gate.go](/tmp/apiduo-unify-arch/middleware/apiduo_coding_plan_gate.go:37) · [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:793)
- **【修改】** §6 写死：“认证和端点解析后、选渠及预扣前，按 `Host + 绑定池站点 + method/route + 协议 + 规范公开模型` 做精确匹配。搜索只接受注册表解析的 `deepseek-search`，翻译只接受声明的公开 alias，再做受控 TargetID 映射。已有 Coding Gate 继续执行，两道门均须通过。端点限制对携带本站 Key 的任何入站 Host 生效，包括主域和 `coding_compat`。`/v1/models` 仅列出同一规则允许的模型。” 搜索付费能力默认关闭，直到文档选定唯一按次价格来源、冻结时点和整数换算规则，并验证预扣、实扣、失败退款与前台报价。转换应明确 `QuotaPerCredit` 是每积分对应的 quota，表述为 `credits = quota / QuotaPerCredit`，同时写明舍入规则。

### P0-C · 共享父域 Cookie 使 `coding_compat` 和仍在运行的 Node 处于同一凭据边界

- **【证据】** §3.2 已承认父域 refresh Cookie 会到达兄弟子域的匹配路径。Origin 校验约束浏览器发起的写请求，无法约束 Cookie 投递、子域服务端接触 Cookie 或父域 Cookie 覆盖。即便 Go 矩阵完全正确，切流前仍运行的 Node 服务也在 Cookie 投递范围内。`coding_compat` 保留全部旧路由，还没有排除继承新发布路由的行为。这是设计暴露面，当前没有证据表明线上已发生凭据泄露。 [v2 §3.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:183) · [OWASP Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) · [OWASP Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) · [OWASP ASVS 5.0.0](https://asvs.owasp.org/)
- **【修改】** §3 写死：“首发本站 Passport 登录，refresh 使用 `__Host-`、`Secure`、`HttpOnly`、`Path=/`、无 `Domain` 的 Cookie。会话和 access token 绑定站点，普通鉴权、刷新和退出统一校验。切流前停收并撤销旧共享凭据，按原 Domain/Path 清理 Cookie，备好重新登录。OAuth 启用时绑定 `state`、发起浏览器及回调站点。所有已知 Host 均执行明确的浏览器认证路由矩阵。” 对 `coding_compat` 固化当前兼容路由基线，新增路由默认拒绝。Go 在 API 和 SPA 回退前拒绝未知 Host。精确矩阵覆盖所有 API 前缀、无匹配路由、方法和回调例外。鉴权回归覆盖 ASVS 5.0.0 的会话安全与终止相关控制，含错站、旧凭据、撤销、重放和兄弟域 Origin。

### P0-D · 条件 UPDATE 防止单行 lost update，当前事务合同仍可错扣或假报余额不足

- **【证据】** `amount_held = amount_held + ?` 与余额谓词同一 SQL，成功提交的并发写不会把旧值覆盖回去。候选 SELECT 却按到期和池优先级过滤，实际 UPDATE 只复查 `id`、状态和余额，可冻结 SELECT 后已过期的额度。`id ASC` 能降低多行锁冲突，文档无法据此保证无死锁。SQLite 读事务升级为写事务可能返回 `SQLITE_BUSY`，GORM `Transaction` 本身也不保证 `BEGIN IMMEDIATE`。此外，§5.2 要比对请求摘要，§4.2 的 hold 无摘要字段，§5.1 的写接口未接收外层事务。 [v2 §4.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:256) · [v2 §5](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:286) · [SQLite 事务文档](https://www.sqlite.org/lang_transaction.html)
- **【修改】** §4–5 写死：“每次 Reserve 冻结同一个准入时间。先按 FEFO 和池优先级计算分摊额，再按 grant ID 顺序执行条件更新。每个 UPDATE 复查站点、用户、单位、池、状态、到期及余额，且恰有一行更新。Capture 与 Release 按 allocation 验证非负分摊和 `captured+released=reserved`，资金更新受余额谓词保护。死锁、序列化失败、SQLite busy 及并发资格变化均整事务重试，重试耗尽返回可重试错误，重新计算确认不足才报余额不足。” 补持久化请求摘要及 `(site_key,user_id,idempotency_key)` 唯一约束，规定同键竞争失败或提交结果未知后按原键重读结果。所有资金方法显式接收调用者 `tx`，结算、批次、资产元数据、订单和发放事务各自只有一个所有者。

### P0-E · `submitting` 仍可失联，取消栅栏和资产可见性尚不能证明资金与交付互斥

- **【证据】** §5.3 在 HTTP 前写入 `submitting`，扫描集合却仍排除此状态。进程在状态提交后退出，45 分钟清扫也排除未终态批次。取消只保存 `cancel_requested`，没有写死如何保留提交阶段和区分在途请求。§5.3 用日志未查到作为退款依据，§8.1 又使用不同关联头。§4.3 写终态后下载并入资产表，§8.3 写先落盘再结算，缺少资产读路径对批次已结算的检查。当前设计不能证明退款与可见产物互斥。 [v2 §5.3](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:337) · [v2 §8](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:514)
- **【修改】** §5.3 写死：“扫描并接管过期 `submitting`，接管后转未知态，禁止重发。`operation_id` 及其唯一关联头贯穿网关接收、任务和采购账；时间窗和日志缺失只用于排查。取消保留原执行阶段；`pending` 直接原子取消，`submitting`、未知态及轮询态按持久化截止时间收口。截止仍未确认且用户未获得可见产物，则释放用户 hold、终止交付，采购对账独立继续，迟到成本由平台承担。” 明确一个可执行的最长冻结时限及到期写入者，人工裁决须有精确 CAS 合同。已知拒绝按网关可证明的未受理或退款结果判定，不能把所有 4xx 视为零采购成本。
- **【修改】** §4.3、§5.3、§8.3 合并成同一发布顺序：“产物先写入不可服务的暂存文件。最终事务首先对当前 fence 和预期批次状态做 CAS，再提交 hold、分摊、流水、资产元数据和用户可见输出。资产 GET、预览、Range 和链式下游输入只读取已提交交付的对象。CAS 失败的暂存文件进入清理，迟到事件只写采购审计。” 测试故障点包括提交意图后立即退出、响应丢失、旧 worker 迟到、退款与发布争抢及提交结果未知。验收断言须同时覆盖用户可见性和账本行数。

### P0-F · 支付主回调已定，退款仍缺可恢复的资金合同

- **【证据】** §7.3 提议“扣减 `amount_used`/作废未用部分”。按 §5.2 的可用额公式，单独扣减 `amount_used` 会**增加**可用额度。外部退款、同库补偿、跨站赠送和活跃 hold 之间没有明确顺序。回调处理依赖 `GetEpayClient()`，订单只冻结商户号，未定义换钥后的待支付单验签。§7.2 把通知定为 POST，本轮没有抽查部署渠道的实际回调方法和字段。
- **【修改】** §7.3 写死：“验签、已验签字段解析和成功应答按已部署商户的实际 method、编码及字段规则固定，签名必须覆盖订单号、商户、支付状态、渠道交易号及金额。币种来自已签名字段或明确的单币种渠道配置。订单保存验签配置版本引用，保留旧验签配置至相关订单及争议期结束。成功应答仅在数据库确认提交后返回。” 用带 `pending` 谓词的写入 CAS 决定唯一履约者，余额发放同事务。
- **【修改】** 退款与拒付改为：“退款意图和可回收额度先持久化，按原订单、原 grant 及赠送项冻结待回收部分，不降低 `amount_used`。以同一退款操作号请求渠道，超时进入对账，渠道确认后幂等冲销；冻结中的 hold 与已消费缺口有明确优先级及欠额处理。线下退款凭真实付款凭证确认，拒付按渠道争议事件去重。” §4.2 明确状态、操作号、金额、凭证与去重约束落在哪些现有表，重新确认物理表总数。线上收款门禁增加退款超时、重放、拒付和关联赠送回收。

### P0-G · W1 的“无真实写入”会被非本站请求路径打破

- **【证据】** §10.1 允许只关购买、在线支付、兑换，或只拦 `/studio` 写。§7.3 的跨站赠送、主域回调、管理补偿、后台 worker 均可绕过这一站的公开入口。停 Node 前热备并在停后校验文件哈希，也不能证明备份包含停服前最后一次提交。§9 对历史订单既写“非零停止”，又写仅排空待支付单。
- **【修改】** §9–10 写死：“先冻结源端新写，明确回调归属并排空在途作业和订单，再停止源端，之后生成并校验最终一致性快照，dry-run/apply 绑定相同源哈希。W1 在数据层按受影响的目标 `site_key` 拦截所有真实写入，包括主域回调、跨站赠送、补偿及后台任务；受控测试只写隔离测试数据。W2 权威切换和真实写入开闸使用可审计、不可逆的持久状态转换。第一次开放任一真实写入路径即失去旧库回切资格。” 禁止以当前 nginx 状态或手工时间戳单独证明可回切。

### P1 · 表清单、导入、新手礼与日志身份

- **【证据】** §4.2 的 **13 张新表计数成立**，但 `legacy_source/legacy_id` 与 `legacy_uid` 同列为定义，`channel_trade_no` 同时写成空串默认及可空。§9 用 `ledger_mirror / 镜像辅助表` 和“如”合并对象，把 `user_version` 与物理表同列，无法重建 `sqlite_master` 的 32 个表名。映射失败一处写“跳过”，一处写“拒绝 apply”。历史新手礼使用 `migrate:*`，运行时使用 `signup_gift:*`。此外，§6 的普通 `token_id` 日志过滤假设不成立，Coding Key 鉴权明确将通用 `token_id` 设为 `0`。 [v2 §4.2](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:251) · [v2 §9](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:535) · [middleware/auth.go](/tmp/apiduo-unify-arch/middleware/auth.go:814)
- **【修改】** 把 §4.2 改成唯一 DDL 定义，`legacy_uid NOT NULL UNIQUE` 且无空串默认，`channel_trade_no` 未支付为 `NULL`。§9 按 `sqlite_master` 逐名列 32 个对象及每个非零处置规则，`user_version` 单列为 PRAGMA。首发采用“只导入白名单数据，未授权的新增记录或身份不匹配即失败”；账本、分摊和源哈希逐项对账，避免只比较合计。导入原余额时同事务登记运行时认可的新手礼幂等事件，重跑与首次登录均不能重发。将 §13 的探针网关 uid 改为 `262886`，BFF 本地 id 为 `4`。开发者日志用明确的 `coding_plan_token_id + user_id + site_key` 查询合同，无可靠关联字段时保持接口关闭。

### P1 · Manifest、财务 scopes 和素材权限

- **【证据】** §2.1 将快照称为完整自包含，同时 §2.2 要求读取运行时投影。§7.4 的财务权限、`RootAuth`/`AdminAuth` 由实现者选择，§3.3 允许回显密钥前缀。§4.3 将 Host 归属检查只写在私有素材分支，公开素材缺少站点约束。
- **【修改】** 哈希只覆盖发布时物化的声明及固定引用，动态投影单列来源版本。下单提交报价或 SKU revision，变化时返回 409 和当前报价。冻结逐方法 PAT 表及唯一角色规则，财务写操作使用独立资金 scope 或明确 Root 会话专属并审计，健康接口仅返账号标识、配额和状态。素材公开与私有读取均校验当前站点，私有读取再验证用户与必要的结算归属。素材存储使用受控目录句柄，拒绝越界和符号链接。上游产物下载明确允许的来源、重定向规则、体积和时限。

### P2 · 把上线和性能验收写成可判定结果

- **【证据】** §10.2 有测试场景和阈值，但没有记录三库版本、独立日志库、多池价格的输入输出样本，也没有定义零 Node 检查的取证范围。
- **【修改】** 为每个 W2 发布记录数据库版本、迁移命令与结果、按池对账、容器及宿主进程清单、每站反代返回码、错误日志和退款/未知态积压。工作台性能记录冷启动与重复访问请求量及加载耗时，测试退出和切换账号后旧账号的私有 Query 数据不可见。

**审查范围。** 分五段读完 v2 的 668 行，全文读取首轮 112 行审查，并用三次代码抽查验证了鉴权、站点池分支及搜索模型 Gate。本次为静态审查，实际扣费、商户回调及三库并发尚无运行证据。