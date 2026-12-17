---
- 评审时间: 2026-12-17 15:10 – 15:43 (GMT+8)
- 评审工具: codex exec（codex-cli 0.177.3，只读）
  - 首跑 `-p deep -s read-only`（gpt-6.3-astra / xhigh）：10 分钟时因 `Selected model is at capacity` 连续重连，手动终止，无产出
  - 补跑 `-m gpt-6.2-sol -c model_reasoning_effort=xhigh -s read-only`：exit 0，21m22s，input 148,865 / output 28,476 tokens（含 cached 74,913）
- 基线: HEAD f14a417f9 + 工作区 Coding Plan 未提交改动（51 项 status）
- 材料: docs/apiduo/coding-plan-codex-claude-design.md 全文、docs/apiduo/coding-plan-domain-surface-design.md 全文、现有订阅与 Coding Plan 关键代码摘录
- 性质: 只读方案设计，未修改仓库任何文件（前后 git status 逐行比对一致）
- 问题: 用户提出「apiduo 现有的订阅丢弃不要了，或者置换为 Coding 订阅。拉下 codex 出下解决方案」
- 输出要求: 方案对比与推荐、目标设计、存量数据处置、文件级改造清单、与现有设计稿冲突、风险反例、待拍板项

> 说明：下方「一、调度方核对与补充」为主调度对 Codex 结论的核对记录与自测补充，不属于 Codex 原文；
> 「二、Codex 方案（原文）」为 Codex 最终输出全文，未改动。
---

## 一、调度方核对与补充

### 1.1 已抽查属实的 Codex 结论

| Codex 结论 | 核实证据 |
|---|---|
| `/api/subscription/plans` 只按 `enabled` 过滤，未过滤 `coding_enabled`，普通计划仍可被售卖 | `controller/subscription.go:31-50` 仅 `Where("enabled = ?", true)` |
| 余额购买只校验 `Enabled` / 价格非负 / `AllowBalancePay`，不校验 `CodingEnabled`；价格为 0 时 `calcSubscriptionBalanceQuota(0)=0` 跳过扣款仍创建订阅 | `model/subscription.go:821-848`（`model/subscription.go:807-819` 换算） |
| `CreateUserSubscriptionFromPlanTx` 仍按 `plan.UpgradeGroup` 改 `users.group`；`MaxPurchasePerUser` 计数不含 status / end_time 条件 | `model/subscription.go:538-563`、`model/subscription.go:537-545`、`model/subscription.go:456-468` |
| `PreConsumeUserSubscription` 忽略 `modelName`，按 `end_time asc, id asc` 任取 active 订阅；Coding 令牌会扣到普通订阅额度 | `model/subscription.go:1366-1464`、`service/funding_source.go:97-113` |
| `CleanupSubscriptionPreConsumeRecords` 只按 `updated_at < cutoff` 删除，不区分是否终态 | `model/subscription.go:1539-1546` |
| 支付回跳恒拼 `server_address`；epay 回 `/wallet?pay=*`，stripe 成功/取消回 `/wallet` | `controller/return_path.go:9-12`、`controller/subscription_payment_epay.go:179-219`、`controller/subscription_payment_stripe.go:117-118` |
| `AdminUpdateCodingPlan` 仅在启用时写 `allow_wallet_overflow=false`，关闭时不恢复 | `controller/apiduo_coding_plan.go:438-444` |
| 普通订阅与 Coding 共表、Coding 状态接口读实时计划表、`coding_version` 同秒可重复等既有问题 | 见 `docs/apiduo/coding-plan-architecture-product-review-2026-12-17.md` |

### 1.2 调度方修正与补充（Codex 写错、漏掉或自相矛盾处）

1. **文件引用错误**：§5 表格里的 `middleware/apiduo_coding_plan_auth.go` 不存在；实际自有文件是 `model/apiduo_coding_plan_auth.go`，中间件侧是 `middleware/apiduo_coding_plan_gate.go`（及 `middleware/apiduo_coding_plan_auth_test.go`）。
2. **报告内部自相矛盾（必须先拍板）**：§0 与 §3.1.2/§3.1.4 说「普通 API Key 一律走钱包、旧 `BillingPreference` 读取归一为 `wallet_only`」，§4.2 又说「活跃普通订阅默认继续服务到原到期」。两者不能同时成立：普通请求一旦不再读普通订阅，旧订阅就不可用；要「服务到到期」，就必须在排空期保留普通订阅预扣路径（旧偏好/旧订阅仍生效），Coding 令牌单独走绑定订阅。两种自洽路线：
   - **立即切换并补偿**：普通 API Key 立刻只走钱包；存量活跃普通订阅按规则置换为 Coding 或折算/退款/人工补偿（需先审计是否存在存量）；
   - **排空期**：立即停售、停新增，但已有活跃普通订阅按旧语义继续被普通 API Key 消耗到到期，到期后自然退出；排空完成后再移除旧分支（Coding 令牌今天已强制订阅预扣且绑定指定订阅后不受影响）。
   若生产库审计确认「无普通计划 / 无活跃订阅 / 无在途订单」，则这两条路都不必走，直接纯 B（钱包 + Coding）。审计 SQL 必须先跑。
3. **quota 单位坑（Codex 的置换档位表照抄了展示值）**：§3.2.8 表的「月 quota 45 / 120 / 260、5h 4 / 12 / 30、周 16 / 45 / 100」来自设计稿 §6.2 的「月等值额度（展示货币）」，不是数据库里的原始 quota。现状：
   - 上游订阅管理抽屉 `web/src/features/subscriptions/lib/plan-form.ts:77,101` 按展示货币编辑，存库前 `parseQuotaFromDollars()`（`web/src/lib/format.ts:82-97`，乘 `quotaPerUnit`）换算；
   - Coding 配置页 `web/src/features/apiduo-coding-plan/admin/coding-plan-settings-section.tsx:330` 直接编辑并写入 `total_amount` 原始整数；
   - 控制台 `coding-plan-console.tsx:114-192` 又用 `formatQuota()` 按 `quotaPerUnit`（默认 500000 = 1 USD）折算显示。
   若照表把 120 写进 `total_amount`，控制台显示约 `$0.0002`；5h 窗口填 4 也小于单次请求成本。**置换规则与配置页必须写明换算公式**（建议配置页与上游一致按展示货币编辑、存库换算，或显式标注 quota 单位并给出三档的原始 quota 实数）。
4. **§3.2.7 / §7.7 的「Coding 组回退普通池」不是当前存在的绕过路径**：`authenticateCodingPlanToken`（`middleware/auth.go:744-830`）不调用 `SetupContextForToken`，从不写 `ContextKeyTokenCrossGroupRetry` / `ContextKeyTokenAutoGroups`，并显式把 `using_group` 设为 `coding`；`service/channel_select.go:128-136` 的 auto 组逻辑只对 auto 组生效。`coding` 组无渠道时 `SelectChannelForRequest` 直接报无可用渠道，不会回落默认组。该条应作为「后续禁止给 Coding 令牌加 auto/cross-group」的守则，而不是现存漏洞。
5. **`AdminListCodingPlans` 没有过滤非 Coding 计划**（`controller/apiduo_coding_plan.go:318-334` 返回全部 `subscription_plans`）：普通订阅转为只读保留后，Coding 配置页仍会列出普通计划，且 `AdminUpdateCodingPlan` 能改其标题/价格/`total_amount`。切片一需要过滤或把它们标成只读。
6. **多订阅并存的展示缺口未被点名**：`GetActiveCodingUserSubscription` 仍带 `Limit(1)`（最早到期一条）。若首期允许同用户并存多份 Coding 订阅，`GET /api/apiduo/coding-plan` 与 `/console` 只能看到其中一份；要么首期把 `MaxPurchasePerUser` 限制为 1，要么状态接口返回全部并标明当前令牌绑定哪一份。
7. **模型白名单与 key-model-mapping 的先后未定**：当前闸门在 `middleware/distributor.go:100-106`，位于 `APIDUO:key-model-mapping` 之后、按映射后的 `modelRequest.Model` 判断；设计稿 §7.5 要求「客户端模型名 → 规范化 → 白名单匹配 → 渠道池模型映射」，没有定义「按 key 的模型映射」应放在白名单前还是后。写代码前需定口径（建议：白名单匹配规范化后的客户端请求模型名，key-model-mapping 视为渠道池映射阶段的改名，不能绕过也不应误伤）。
8. Codex 的「方案 C 置换过渡」里「用户主动置换、按旧计划 ID 静态映射到档位、剩余有效期/剩余额度复算」是新增产品规则，设计稿没有定义；属于提案，不是既有规格，需要运营与财务确认后才能做成可复算的规则版本。

---

## 二、Codex 方案（原文）

## 0. 结论

推荐采用 **“产品上丢弃普通订阅，技术上置换为 Coding 专用订阅，存量采用过渡迁移”**。

- 新购入口、套餐展示、支付选择和后台配置只保留 Coding 订阅。
- `SubscriptionPlan`、`UserSubscription`、`SubscriptionOrder`、`SubscriptionPreConsumeRecord` 暂时保留，收窄为 Coding 业务底座。
- 普通 API Key 统一回到钱包按量计费。
- `sk-coding-*` 令牌强制绑定指定 Coding 订阅，不受用户 `BillingPreference` 影响。
- 活跃普通订阅不做静默强转。默认继续服务到原到期，同时提供一次性、可审计的 Coding 置换。
- 已过期普通订阅、零剩余额度订阅和历史订单只保留审计数据，不再参与请求准入。
- 最大产品风险是旧订阅权益与 Coding 权益无法一一等价，强制置换会造成用户争议。
- 最大技术风险是当前预扣仍按 `end_time asc` 任意选择活跃订阅，且窗口、并发、结算退款尚未接通，可能发生额度错扣或钱包穿透。
- 依据：材料 3 §八、材料 3 §二、材料 1 §1.3、材料 2 §11。

## 1. 先定义边界：六个层面

### 1.1 产品入口与导航

| 项目 | 丢弃内容 | 保留内容 | 处理理由 | 依据 |
|---|---|---|---|---|
| 钱包订阅卡 | 普通订阅套餐卡、普通订阅购买对话框、订阅偏好选择 | 钱包余额充值和钱包消费 | 普通 API Key 统一回到钱包，避免同一请求存在两套产品语义 | 材料 3 §七、`service/billing_session.go:NewBillingSession` |
| `/subscriptions` 用户页 | 普通订阅管理入口和普通计划购买入口 | Coding 订阅状态、令牌和接入入口，或重定向到 Coding 控制台 | 订阅管理页面仍有用户认知价值，但展示对象应收窄 | 材料 3 §七 |
| 侧栏 Subscriptions | 普通订阅菜单项 | Coding Plan 菜单项 | 当前 Coding 控制台已经有独立路由和侧栏接入 | 材料 3 §八、`web/src/hooks/use-sidebar-data.ts` |
| 普通订阅偏好 | `subscription_first`、`wallet_first` 等用户可选项 | 只读展示 `wallet_only` | 普通 API Key 不再选择订阅资金来源 | 材料 3 §五、`common/str.go:NormalizeBillingPreference` |
| Coding 控制台 | 不丢弃 | 保留套餐状态、窗口余量、并发、令牌和接入说明 | Coding Plan 已有控制台切片 | 材料 3 §八 |
| 系统设置 | 普通订阅配置表单 | Coding 配置、支付合规、计划版本和灰度开关 | 运营仍需要配置新产品 | 材料 3 §八、材料 2 §11 |

- 普通订阅的“购买入口”应立即退出产品面。依据：`controller/subscription.go:GetSubscriptionPlans` 当前返回所有启用计划，必须增加 Coding-only 过滤。
- 普通订阅的“历史查看能力”不能立即删除。依据：`GetSubscriptionSelf` 当前同时返回 active 和 all subscriptions，历史订单与资金记录需要审计。
- Coding 控制台保留 `/coding-plan/console`。依据：材料 3 §八、材料 2 §11。
- 先按同实例、`coding` 令牌、`group=coding` 和 full 门面运行。依据：材料 2 §11。
- 独立 `surface=coding` 实例作为后续演进，不作为本次普通订阅退场的前置条件。依据：材料 2 §10.3、§11。

### 1.2 HTTP 接口与后台页

| 接口或页面 | 退场处理 | 保留处理 | 理由 | 依据 |
|---|---|---|---|---|
| `/api/subscription/plans` | 不再返回普通计划 | 继续返回 Coding 计划，或在兼容期返回已登录用户可购买的 Coding 计划 | 保持现有客户端和支付流程可用 | 材料 3 §三、材料 2 §14.2 |
| `/api/subscription/self` | 不再把普通订阅当作可消费资金来源 | 返回 Coding 订阅和历史订阅状态 | 旧客户端可能仍调用该接口 | 材料 3 §四 |
| `/api/subscription/self/preference` | 停止允许四种资金偏好写入 | 旧值读取时归一为 `wallet_only` | 普通订阅已经不再是默认资金来源 | 材料 3 §五 |
| `/api/subscription/balance/pay` | 拒绝普通计划 ID | 允许 Coding 计划余额购买 | 余额支付仍是现有支付底座 | 材料 3 §三、§四 |
| `/api/subscription/epay|stripe|creem|waffo-pancake/pay` | 拒绝普通计划下单 | 允许 Coding 计划下单 | 避免重做四套支付入口 | 材料 3 §三 |
| 四套支付回调 | 不删除 | 继续按订单和 provider 完成 Coding 订单 | 外部支付平台可能仍保存回调 URL | 材料 3 §三 |
| `/api/subscription/admin/*` | 普通计划创建、编辑、启用改为拒绝或只读 | Coding 计划配置、历史订阅和迁移操作保留 | 管理页需要处理迁移和退款 | 材料 3 §三、§四 |
| `/api/apiduo/coding-plan/*` | 不退场 | 作为用户侧 Coding 专用接口 | 已有 Coding 读接口和令牌 CRUD | 材料 3 §八 |
| `/api/apiduo/admin/coding/*` | 不退场 | 作为 Coding 配置和运营接口 | 已有管理端骨架 | 材料 3 §八 |
| 普通订阅 PAT scope | 不再扩张 | 兼容期保留读取 scope，写入操作按 Coding 规则过滤 | PAT 路由表已有订阅声明 | 材料 3 §一、§八 |
| 审计事件 | 不记录完整令牌和支付敏感数据 | 增加关闭、置换、退款、迁移、拒绝事件 | 需要支持追责和回滚 | 材料 3 §一、材料 1 §12.3 |

- 不建议立即删除 `/api/subscription/*`，因为支付回调、前端旧版本和第三方客户端可能仍依赖这些路径。依据：材料 3 §三、材料 2 §14.2。
- 这些接口的语义应从“普通订阅通用接口”收窄为“Coding 订阅兼容接口”。依据：材料 2 §14.2。
- 对外新文案可以使用 Coding 专用命名，但接口兼容层暂不改路径。依据：材料 2 §14.2、材料 2 §11。
- 管理后台不能通过隐藏页面阻断旧接口，必须在服务端执行计划类型检查。依据：材料 2 §1 三条不变量。

### 1.3 计费与资金链路

- 普通 API Key 一律走钱包按量扣费。依据：材料 1 §2.1、材料 3 §五。
- Coding 令牌一律走订阅预扣。依据：`service/billing_session.go:NewBillingSession` 已存在 Coding 令牌强制 `trySubscription` 的标记块。
- Coding 额度不足不能回退钱包。依据：材料 3 §八、`model/subscription.go:CreateUserSubscriptionFromPlanTx` 已将 Coding 实例的 `AllowWalletOverflow` 钉死为 false。
- Coding 令牌不能因用户有另一份普通活跃订阅而改变资金来源。依据：材料 3 §五、材料 1 §9.19。
- `BillingPreference` 只保留为旧数据兼容字段，不再作为普通产品开关。依据：`common/str.go:NormalizeBillingPreference` 和 `service/billing_session.go:NewBillingSession`。
- 订阅月额度、5 小时窗口、周窗口和并发租约必须分开记账。依据：材料 1 §5.3、材料 1 §8.7。
- `AmountUsed` 继续表示订阅周期内月额度消耗，不能承载窗口计数。依据：材料 1 §5.3、材料 1 §8.7。
- 预扣、结算、退款和窗口 reservation 必须以同一个 `request_id` 幂等。依据：材料 1 §8.6、§9.9。
- 当前 `PreConsumeUserSubscription` 虽然接收 `modelName`，但现状未使用该参数。依据：材料 3 §二。
- 当前选择订阅按 `end_time asc, id asc` 遍历任意活跃订阅，不能满足令牌指定订阅。依据：材料 3 §二、材料 1 §5.3。

### 1.4 数据模型与表

| 表或字段 | 退场动作 | 保留动作 | 依据 |
|---|---|---|---|
| `SubscriptionPlan` | 停止新增普通语义 | 所有可售计划必须为 Coding 计划，继续保存价格、周期、额度和 Coding 字段 | 材料 3 §二、§八 |
| `UserSubscription` | 不再创建普通新订阅 | 保留 Coding 快照和历史普通订阅记录 | 材料 3 §二 |
| `SubscriptionOrder` | 不删除历史订单 | 继续保存 Coding 订单和支付回调幂等状态 | 材料 3 §二、§三 |
| `SubscriptionPreConsumeRecord` | 不删除预扣记录 | 作为月额度账本，关联 Coding reservation | 材料 3 §二 |
| `CodingPlanToken` | 不退场 | 绑定一个用户和一个 Coding 订阅 | 材料 3 §八 |
| `CodingPlanReservation` | 不退场 | 承载窗口、并发和请求级结算状态 | 材料 3 §八、材料 1 §8.7 |
| `users.group` | 不再由 Coding 购买修改 | 继续服务其他既有分组逻辑 | 材料 3 §二、材料 2 §10.2 |
| `UpgradeGroup` | Coding 计划禁止写入 | 旧普通订阅历史值只读 | 材料 3 §八、材料 1 §5.3 |
| `PrevUserGroup`、`DowngradeGroup` | Coding 新实例置空 | 旧订阅历史数据保留 | 材料 3 §二 |
| `AllowWalletOverflow` | Coding 实例固定 false | 旧普通订阅按原值读取 | 材料 3 §二、材料 1 §9.18 |
| `QuotaResetPeriod` | Coding 统一到月周期语义 | 旧普通订阅历史值保留 | 材料 1 §5.3、材料 3 §二 |
| Coding 快照列 | 继续使用 | 购买或置换时完整复制 | 材料 3 §二、§八 |

- 不建议删除四张上游订阅表。依据：材料 3 §一明确存在支付、订单、预扣、重置和后台管理链路。
- 不建议把所有旧列物理改名为 Coding 列。依据：材料 3 §九的上游合并预算和 `AutoMigrate` 只加列、加表的约束。
- 物理删除会破坏历史订单、退款和审计查询。依据：材料 3 §二、材料 3 §四。
- 语义收窄比结构重建更适合当前上游定期 merge。依据：材料 2 §10.1、材料 3 §九。

### 1.5 存量数据

- 已过期普通订阅只保留查询和审计，不参与资金来源选择。依据：`GetAllUserSubscriptions` 与 `GetAllActiveUserSubscriptions` 的现有区分。
- 活跃普通订阅不能未经用户知情直接改成 Coding。依据：材料 1 §2.1 对钱包和 Coding 权益边界的区分。
- 活跃普通订阅可以进入“旧语义排空期”。依据：第一性原理中的已付权益不可静默减少，且材料 3 未证明既有退款能力。
- 置换必须由计划版本、剩余额度和有效期组成可复算映射。依据：材料 1 §5.3、材料 1 §8.3。
- 普通令牌不能自动变成 `sk-coding-*`。依据：材料 1 §7.2.3、材料 3 §八。
- 存量普通订阅迁移后的 Coding 令牌需要用户主动创建，明文只显示一次。依据：材料 1 §7.2.3。

### 1.6 上游合并面

- 已有 Coding 实现将自有模型、控制器、令牌、计划包和部分测试放在独立文件。依据：材料 3 §八。
- 已有上游挂接点集中在 `model/subscription.go`、`model/main.go`、`middleware/auth.go`、`middleware/distributor.go`、`service/billing_session.go`、`relay/helper/price.go` 和 PAT 路由表。依据：材料 3 §八。
- 普通订阅退场不应通过删除上游文件或大段重写实现。依据：材料 3 §九当前 merge budget。
- 当前基线为 `files 301 / blocks 1064 / added 15294 / deleted 4798`。依据：材料 3 §九。
- 新功能优先放入自有文件，只有计费、鉴权、路由和迁移挂接点使用 `APIDUO:` 标记块。依据：材料 3 §八、§九。
- 任何新增合并面都必须在实施后运行 markercheck 并重新记录四个预算数字。依据：材料 3 §九。

## 2. 方案对比与推荐

### 2.1 方案 A：彻底废弃上游普通订阅，Coding 使用独立模型和支付

#### 目标语义

- 普通订阅表不再参与新业务。
- 钱包负责普通 API Key。
- Coding 使用独立计划、订阅、订单、令牌、reservation 和支付体系。
- 普通订阅入口和接口全部关闭。
- 依据：用户本次重新定向，材料 1 §2.1。

#### 数据模型

- 新建或扩展独立 Coding 计划、订阅、订单和预扣账本。
- 旧 `SubscriptionPlan`、`UserSubscription`、`SubscriptionOrder` 和 `SubscriptionPreConsumeRecord` 进入只读历史区。
- 现有 Coding 已经部分扩展了 `SubscriptionPlan` 和 `UserSubscription`，这些扩展需要重做为独立结构。
- 依据：材料 3 §二、§八。

#### 接口与页面

- 新建 Coding 专用购买、订单、支付和管理接口。
- 旧 `/api/subscription/*` 只保留查询或直接返回退场错误。
- 钱包订阅卡、`/subscriptions` 页面和普通侧栏入口全部删除或重定向。
- 依据：材料 3 §三、§七。

#### 支付与订单

- 四套 provider 支付下单和回调全部重新接入独立订单。
- 需要重新定义余额支付、provider 交易号、回调幂等和回跳。
- 现有 `CompleteSubscriptionOrder` 不再直接复用。
- 依据：材料 3 §三、§二。

#### 存量数据

- 活跃普通订阅必须退款、强制置换或建立旧服务兼容层。
- 任意一种处理都需要订单、余额、额度和用户通知的完整规则。
- 材料没有证明现有系统具备跨 provider 的统一退款能力。
- 依据：材料 3 §四、材料 1 §10.1。

#### 上游合并面估算

- 高。
- 需要改动所有支付控制器、路由、订单完成、迁移、前端支付组件和管理页。
- 旧上游文件大段删除会增加 merge 冲突。
- 具体增量未运行 markercheck，当前未核实。
- 依据：材料 3 §九。

#### 分期工作量

1. 先建独立模型和迁移。
2. 再复制支付流程。
3. 再接 Coding 预扣和结算。
4. 再迁移存量。
5. 最后删除或关闭普通路径。
6. 依据：材料 1 §10、材料 3 §八。

#### 致命风险与回退

- 支付回调重复创建独立订阅，影响是重复发放权益，最小回退是保留旧订单完成逻辑并双重校验交易号。
- 存量退款无法覆盖全部 provider，影响是无法完成普通订阅退场，最小回退是恢复旧语义排空。
- 独立账本与旧账本不一致，影响是财务无法对账，最小回退是保留旧表只读核算。
- 回退成本高，原因是两套资金链路同时存在。
- 依据：材料 3 §三、材料 1 §9.22。

#### 结论

- 不推荐作为当前实施路线。
- 只有独立支付主体、独立财务对账、独立故障边界或独立账号池成为硬要求时才切换。
- 依据：材料 2 §10.1、§10.3。

### 2.2 方案 B：保留上游订阅底座，产品语义收窄为 Coding

#### 目标语义

- 所有新售 `SubscriptionPlan` 都是 Coding 计划。
- 所有新建 `UserSubscription` 都保存 Coding 快照。
- 普通 API Key 走钱包。
- Coding 令牌走订阅。
- 依据：材料 1 §2.1、材料 3 §八。

#### 数据模型

- 继续使用 `SubscriptionPlan`、`UserSubscription`、`SubscriptionOrder` 和 `SubscriptionPreConsumeRecord`。
- `CodingEnabled` 成为可售计划的必选条件。
- `CodingProtocols`、`CodingModelPrefixes`、窗口、并发、令牌上限和版本成为购买快照。
- 依据：材料 3 §二、材料 3 §八。

#### 接口与页面

- `/api/subscription/*` 继续存在，但只接受 Coding 计划。
- `/api/apiduo/coding-plan/*` 负责状态、令牌和接入。
- 钱包订阅卡改成 Coding 计划卡，普通订阅页收敛为 Coding 管理页。
- 依据：材料 2 §14.2、材料 3 §八。

#### 支付与订单

- 复用四套支付下单和回调。
- 复用 `SubscriptionOrder` 和 `CompleteSubscriptionOrder`。
- 在订单和计划校验处拒绝普通计划。
- `TradeNo`、provider 交易号和订单状态继续承担幂等职责。
- 依据：材料 3 §二、§三。

#### 存量数据

- 普通历史计划和订单只读。
- 活跃普通订阅进入迁移期。
- 允许继续服务到原到期，或执行一次性 Coding 置换。
- 不自动修改用户全局组，不自动把普通令牌变成 Coding 令牌。
- 依据：材料 3 §二、§四、材料 2 §10.2。

#### 上游合并面估算

- 中低。
- 主要变化集中在已有标记块和当前 Coding 自有文件。
- 新增支付和订单独立模型较少。
- 当前预算基线仍为 `301 / 1064 / 15294 / 4798`，本次实际增量未核实。
- 依据：材料 3 §九。

#### 分期工作量

1. 关闭普通计划新购。
2. 计划列表过滤为 Coding。
3. 接通 Coding 下单和支付。
4. 完成令牌绑定订阅。
5. 完成窗口、并发和结算退款。
6. 完成存量排空和置换。
7. 依据：材料 1 §10、材料 3 §八。

#### 致命风险与回退

- 旧逻辑仍把普通活跃订阅纳入钱包回退，影响是 Coding 承诺被绕过，最小修复是按令牌上下文进入订阅专用分支。
- 计划编辑影响已购订阅，影响是用户权益变化，最小修复是使用 `UserSubscription` 快照。
- `UpgradeGroup` 仍修改 `users.group`，影响是普通钱包流量被错误路由，最小修复是 Coding 计划拒绝 `UpgradeGroup`。
- 回退方式明确，可将新购开关关闭并恢复旧计划读取。
- 依据：材料 1 §5.3、§9.16、材料 3 §五。

#### 结论

- 适合作为目标架构。
- 需要结合方案 C 处理存量。
- 依据：材料 2 §11、材料 3 §八。

### 2.3 方案 C：置换过渡，再收敛到 B

#### 目标语义

- 立即停止普通订阅新购。
- 普通订阅进入旧语义排空期。
- 活跃普通订阅可主动置换为 Coding。
- 到期后普通订阅彻底退出资金来源。
- 依据：用户本次方向、材料 1 §2.1。

#### 数据模型

- 复用 B 的四张上游表。
- 新增迁移来源、迁移批次、原订阅 ID 和置换规则版本的可审计记录。
- 现有 Coding 快照列承担新订阅权益。
- 迁移记录具体模型尚未在材料中核实，实施前需要先确认是否已有通用迁移审计结构。
- 依据：材料 3 §八、材料 3 §附未验证项。

#### 接口与页面

- 普通计划不再出现在购买列表。
- 活跃普通订阅详情增加“置换为 Coding”操作。
- 置换页必须展示旧权益、目标档位、剩余有效期、剩余额度和失去的能力。
- 用户确认后才能创建 Coding 订阅。
- 依据：材料 1 §12.1、材料 3 §七。

#### 支付与订单

- 新购继续复用现有支付。
- 置换不重复收款。
- 置换产生内部迁移事件，不能伪造一笔成功支付订单。
- 如果提供差额补款，必须创建新的支付订单并保留原订阅关联。
- 依据：材料 3 §三、材料 1 §9.22。

#### 存量数据

- 已过期订阅只归档。
- 活跃订阅默认继续到期。
- 用户主动置换时关闭旧订阅，创建 Coding 订阅。
- 剩余额度只能按照预先发布的计划映射折算。
- 无法确定等值关系的计划不自动转换。
- 依据：材料 1 §2.1、材料 1 §5.3。

#### 上游合并面估算

- 中等。
- 主要是 `model/subscription.go` 的迁移事务、控制器的置换入口、前端订阅详情和审计事件。
- 新窗口和并发逻辑仍需要 P1 改动。
- 实际块数和行数必须由 markercheck 核实。
- 依据：材料 3 §九。

#### 分期工作量

1. 计划和入口下线。
2. 存量审计和迁移预览。
3. 置换事务和幂等。
4. Coding 支付接线。
5. 令牌绑定和准入。
6. 旧语义排空后清理兼容路径。
7. 依据：材料 1 §10、材料 3 §八。

#### 致命风险与回退

- 置换映射不透明，影响是用户认为权益缩水，最小修复是用户确认和可复算的映射版本。
- 旧订阅关闭后新订阅创建失败，影响是用户权益丢失，最小修复是同一数据库事务加幂等补偿。
- 支付或迁移回调重复执行，影响是重复发放，最小修复是原订阅 ID、请求 ID 和订单状态三重幂等。
- 回退可恢复旧订阅状态，但外部退款不可自动回滚。
- 依据：材料 1 §9.22、材料 1 §9.9。

#### 结论

- 适合作为上线策略。
- 目标架构落到 B，存量治理采用 C。
- 依据：材料 2 §11、材料 3 §八。

### 2.4 唯一推荐：C → B

推荐顺序如下。

1. 先用 C 停止普通订阅新购并排空存量。
2. 同时把 B 作为新购和新请求的目标语义。
3. 旧普通订阅只保留临时兼容路径。
4. 迁移期结束后，普通计划、普通订阅资金来源和普通购买接口全部关闭。
5. 仍保留历史数据和支付回调兼容查询。
6. 依据：材料 1 §10、材料 2 §11、材料 3 §八。

第一性原理是三条。

- 已付款权益不能在没有等值规则时静默减少。
- 已有 Coding 实现已经建立在普通订阅底座上，重建资金链路会增加重复账本。
- 上游 merge 的最小成本是保留表和接口骨架，缩小产品语义，而不是大面积删除上游代码。
- 依据：材料 3 §八、材料 3 §九、材料 1 §2.1。

## 3. 推荐方案的目标设计

### 3.1 产品语义

#### 3.1.1 对外产品

- 钱包按量产品负责普通 API 使用。
- Coding 订阅负责受协议、模型、窗口、并发和令牌限制的编码调用。
- 普通 API Key 永远不获得 Coding 订阅额度。
- Coding 令牌永远不把余额当作隐式回退。
- 依据：材料 1 §2.1、材料 1 §7.2、材料 3 §五。

#### 3.1.2 普通 API Key

- 普通 API Key 使用钱包预扣和结算。
- 普通 API Key 不读取用户普通订阅的余额。
- 普通 API Key 不读取 Coding 订阅的月额度。
- 普通 API Key 的模型和渠道权限继续由现有普通路由决定。
- 依据：材料 3 §五、材料 2 §10.2。

#### 3.1.3 Coding 令牌

- 令牌格式继续使用 `sk-coding-*`。
- 令牌必须绑定一个用户和一个指定 `UserSubscription`。
- 认证成功后上下文必须包含 token ID、user ID、subscription ID 和 Coding 标识。
- Coding 令牌只能进入 `group=coding`。
- Coding 令牌禁止 `CrossGroupRetry`、`AutoGroups`、空组回落和普通组降级。
- 依据：材料 1 §7.2.3、材料 2 §10.2、材料 3 §八。

#### 3.1.4 `BillingPreference` 兼容口径

| 旧值 | 读取时处理 | 写入时处理 |
|---|---|---|
| `subscription_first` | 归一为 `wallet_only` | 拒绝继续写入 |
| `wallet_first` | 归一为 `wallet_only` | 拒绝继续写入 |
| `subscription_only` | 归一为 `wallet_only`，Coding 令牌例外走订阅 | 拒绝继续写入 |
| `wallet_only` | 保持 | 继续写入 |
| 空值或未知值 | 归一为 `wallet_only` | 写入 `wallet_only` |

- 当前默认值是 `subscription_first`，因此必须覆盖默认归一逻辑。依据：材料 3 §一、§五。
- Coding 令牌不能依赖用户 setting 中的 `BillingPreference`。依据：`service/billing_session.go:NewBillingSession` 的 Coding 分支。
- 旧字段暂时保留，避免升级时破坏用户设置读取。依据：材料 3 §一。

#### 3.1.5 关闭态和灰度

- `coding_plan_enabled=false` 时，停止新购、停止新令牌创建、计划公开列表返回空态或不可售状态。
- 已付费 Coding 订阅默认继续服务到期，除非触发明确的运行时紧急熔断。
- 普通订阅不再恢复为可售产品。
- 灰度只开放新 Coding 计划和新 Coding 令牌，不灰度普通订阅。
- 运行时紧急熔断必须 fail closed，返回 Coding 专用服务不可用错误，不能回退钱包。
- 现有开关已经存在，但销售关闭和运行时熔断是否拆成两个配置项尚未核实。依据：材料 3 §八、材料 3 §附未验证项。

### 3.2 数据模型

#### 3.2.1 `SubscriptionPlan`

| 字段或字段组 | 推荐处理 | 目标语义 | 依据 |
|---|---|---|---|
| `Title`、`Subtitle` | 保留 | Coding 套餐标题和说明 | 材料 3 §二 |
| `PriceAmount`、`Currency` | 保留 | Coding 购买价格快照来源 | 材料 3 §二 |
| `DurationUnit`、`DurationValue`、`CustomSeconds` | 保留 | 订阅有效期 | 材料 3 §二 |
| `Enabled`、`SortOrder` | 保留 | 售卖开关和排序 | 材料 3 §二 |
| `AllowBalancePay` | 保留 | 是否允许钱包余额购买 | 材料 3 §二 |
| `AllowWalletOverflow` | 保留但 Coding 强制 false | Coding 额度用尽即停 | 材料 3 §二、材料 1 §9.18 |
| Stripe、Creem、Waffo 商品 ID | 保留 | 继续复用 provider | 材料 3 §二、§三 |
| `MaxPurchasePerUser` | 保留并修正规则 | 按 active 和有效期限制并存数量，促销可按历史次数限制 | 材料 1 §6.12、材料 3 §二 |
| `UpgradeGroup` | Coding 禁止写入 | Coding 不改变 `users.group` | 材料 1 §5.3、材料 2 §10.2 |
| `DowngradeGroup` | Coding 禁止写入 | Coding 到期不做组降级 | 材料 3 §二 |
| `TotalAmount` | 保留 | 月度或订阅周期 quota 真值 | 材料 1 §5.3 |
| `QuotaResetPeriod` | Coding 归一为月周期 | 月额度重置和窗口重置分离 | 材料 1 §5.3 |
| `CodingEnabled` | 可售计划必须 true | 计划是否属于 Coding | 材料 3 §二 |
| `CodingProtocols` | 保留 | 协议白名单 | 材料 3 §二 |
| `CodingModelPrefixes` | 保留 | 模型前缀白名单 | 材料 3 §二 |
| `CodingWindow5hQuota` | 保留并校验 | 5 小时窗口上限 | 材料 1 §6.2 |
| `CodingWindowWeekQuota` | 保留并校验 | 7×24 小时窗口上限 | 材料 1 §6.2 |
| `CodingConcurrencyLimit` | 保留并校验 | 订阅级并发上限 | 材料 1 §6.2 |
| `CodingTokenLimit` | 保留并校验 | 订阅可创建令牌数上限 | 材料 1 §6.2 |
| `CodingAllowClosingBuffer`、`CodingClosingBufferQuota` | P2 保留，P0/P1 不参与准入 | 收尾余量预留 | 材料 3 §二 |
| `CodingVersion` | 必填且唯一 | 购买时的配置版本 | 材料 1 §5.3、材料 3 §八 |

- 计划校验必须保证价格大于零。依据：材料 3 §八的 P0 评审补丁清单。
- 计划校验必须保证 `5h ≤ week ≤ month`。依据：材料 3 §八的 P0 评审补丁清单。
- 同一启用计划不得重复使用相同 Coding 版本。依据：材料 3 §八的 P0 评审补丁清单。
- 标题、价格、协议、模型、窗口、并发和版本必须进入购买快照。依据：材料 1 §5.3、§9.16。

#### 3.2.2 `UserSubscription`

| 字段或字段组 | 推荐处理 | 目标语义 | 依据 |
|---|---|---|---|
| `UserId`、`PlanId` | 保留 | 用户和计划关联 | 材料 3 §二 |
| `AmountTotal`、`AmountUsed` | 保留 | 月额度总量和已用量 | 材料 1 §5.3 |
| `StartTime`、`EndTime`、`Status` | 保留 | active、expired、cancelled 生命周期 | 材料 3 §二 |
| `Source` | 保留并增加迁移来源值 | 区分 order、admin、migration | `model/subscription.go:CreateUserSubscriptionFromPlanTx` |
| `LastResetTime`、`NextResetTime` | 保留 | 月度 quota 周期 | 材料 3 §二 |
| `UpgradeGroup`、`PrevUserGroup`、`DowngradeGroup` | Coding 新记录置空 | 不改变用户全局分组 | 材料 3 §二 |
| `AllowWalletOverflow` | Coding 固定 false | 不回退钱包 | 材料 3 §二 |
| Coding 快照列 | 保留并完整填充 | 计划修改不影响已购权益 | 材料 3 §二、§八 |
| 迁移来源和规则版本 | 建议增加可审计字段或独立审计记录 | 复算置换结果 | 当前是否已有通用字段未核实 |

- Coding 置换生成的新订阅必须把旧订阅 ID、迁移规则版本和用户确认时间写入可审计记录。依据：材料 1 §9.16、§9.22。
- Coding 新订阅不能继承旧订阅的 `UpgradeGroup`。依据：材料 2 §10.2。
- 普通旧订阅的原字段保留只读，不能被迁移任务覆盖。依据：材料 3 §二。

#### 3.2.3 `SubscriptionOrder`

- `TradeNo`、`PaymentMethod`、`PaymentProvider`、`Status`、`CreateTime`、`CompleteTime` 和 `ProviderPayload` 保留。依据：材料 3 §二。
- 新订单统一对应 Coding 计划。依据：推荐的 B 语义。
- 若当前表没有 `plan_kind`，建议增加可空内部迁移标识，旧订单填 `legacy_subscription`，新订单填 `coding`。材料 3 未列出该字段，因此字段是否已存在未核实。
- `plan_kind='coding'` 不再作为对外产品分叉，只作为订单审计和迁移兼容标识。依据：材料 3 §八和本次方向调整。
- 支付完成必须通过订单状态、`TradeNo` 和 provider 交易号幂等。依据：材料 1 §9.22。
- provider 原始 payload 不能包含未经脱敏的认证凭据。依据：材料 1 §12.3。

#### 3.2.4 `SubscriptionPreConsumeRecord`

- 保留已核实字段 `RequestId`、`UserId`、`UserSubscriptionId`、`PreConsumed`、`Status`、`CreatedAt` 和 `UpdatedAt`。依据：材料 3 §二。
- `RequestId` 继续作为请求级唯一键。依据：材料 3 §二。
- Coding reservation 与该记录通过 `RequestId` 关联。依据：材料 1 §8.7。
- 若当前表没有 reservation 外键，不要假设已有字段，优先使用唯一 `RequestId` 关联。依据：材料 3 §附未验证项。
- `Status` 需要兼容 `consumed` 和 `refunded`，更细的 reservation 状态放在 `CodingPlanReservation`。依据：材料 3 §二、材料 1 §8.7。
- 清理任务不能删除仍处于 `reserved`、`in_flight` 或 `compensating` 的记录。依据：材料 1 §8.6、材料 1 §9.23。

#### 3.2.5 `BillingPreference`、`users.group` 和分组字段

- `BillingPreference` 旧值保留只读，业务读取统一归一为 `wallet_only`。依据：材料 3 §一、§五。
- `users.group` 不再是 Coding 权益来源。依据：材料 2 §10.2。
- `UpgradeGroup` 不允许用于 Coding 计划。依据：材料 1 §5.3。
- `PrevUserGroup`、`DowngradeGroup` 仅保留普通历史订阅的审计含义。依据：材料 3 §二。
- Coding 令牌的 `group=coding` 是请求路由和渠道池隔离，不等于修改用户全局 `group`。依据：材料 2 §10.1、§10.2。
- `coding` 组倍率必须固定为 1.0，现有 `relay/helper/price.go` 已有该方向的标记块。依据：材料 3 §八。

#### 3.2.6 `CodingPlanToken`

- 保留生成、哈希、创建、更新、撤销、列表和有效性校验。依据：材料 3 §八。
- 每个令牌绑定一个 `UserSubscription`，不能只绑定用户。依据：材料 1 §7.2.3。
- 令牌允许收窄协议范围，不能扩大超出订阅快照。依据：材料 1 §7.2.3。
- 令牌明文只在创建成功时返回一次。依据：材料 1 §7.2.3。
- 日志、审计、缓存和错误体只记录令牌 ID 或掩码。依据：材料 1 §7.2.3、材料 1 §12.3。
- 撤销必须让鉴权缓存立即失效或版本失效。依据：材料 1 §9.15。

#### 3.2.7 `CodingPlanReservation`

- 现有模型已存在，但完整字段和状态机未在材料中逐项核实。依据：材料 3 §八。
- 至少需要表达请求 ID、订阅 ID、令牌 ID、预扣 quota、最终 quota、5 小时窗口、周窗口、并发租约、状态、创建时间、结算时间和退款时间。依据：材料 1 §8.7。
- reservation 状态建议使用 `reserved`、`in_flight`、`settled`、`refunded`、`partial_refunded`、`compensating` 和 `failed`。依据：材料 1 §8.6。
- `RequestId` 必须唯一或具备等价幂等约束。依据：材料 1 §8.9。
- 窗口 key 和并发 key 使用版本前缀，避免规则升级时重解释旧状态。依据：材料 1 §8.8。

#### 3.2.8 普通订阅到 Coding 的置换映射

| 旧普通订阅情况 | Coding 目标 | 默认建议 | 来源或依据 |
|---|---|---|---|
| 已过期或已取消 | 无 | 只归档，不置换 | 材料 3 §二、§四 |
| 剩余额度为零 | 无 | 只归档，不置换 | `PreConsumeUserSubscription` 的额度语义 |
| 活跃且计划有明确映射 | Lite、Pro 或 Max | 按计划 ID 和规则版本映射，不按名称猜 | 材料 1 §6.2 |
| 活跃但计划无映射 | 无 | 继续旧语义到期，或人工退款 | 材料 1 §2.1 |
| 普通计划允许钱包回退 | 任一 Coding 档 | 转换后固定 false | 材料 1 §9.18 |
| 普通计划有 `UpgradeGroup` | 任一 Coding 档 | 清空 Coding 新记录的组字段 | 材料 2 §10.2 |
| 普通计划协议未知 | 无 | 不自动转换 | 材料 1 §7.5 |
| 普通计划模型范围未知 | 无 | 不自动转换 | 材料 1 §5.3 |

| Coding 档位 | 月 quota 默认值 | 5 小时窗口 | 周窗口 | 并发 | 令牌上限 | 协议默认值 | 模型前缀默认值 |
|---|---:|---:|---:|---:|---:|---|---|
| Lite | 45 | 4 | 16 | 2 | 2 | `/v1/messages`、`/v1/responses`、`/v1/chat/completions` | `claude-sonnet-*`、`codex*`、`gpt-5-mini*`、`kimi-k2*`、`glm-4*`、`deepseek-*`、`minimax-*` |
| Pro | 120 | 12 | 45 | 4 | 4 | 同上 | Lite 前缀加 `claude-opus-*`、`gpt-5*`、`gpt-6*` |
| Max | 260 | 30 | 100 | 8 | 8 | 同上 | Pro 初始范围 |

- 上表数值属于材料中的方案默认值，不是仓库当前运行时事实。依据：材料 1 §6.2–§6.5。
- 境内公众模型白名单是否必须替换为国产模型，材料明确要求运营和合规分叉拍板，不能在本方案中静默决定。依据：材料 1 §13.1。
- 置换时必须使用规则版本快照，不能以后修改计划而改变历史置换结果。依据：材料 1 §5.3。
- 5 小时、周窗口、并发和令牌上限的默认值必须在真实成本验证后再公开承诺。依据：材料 1 §6.6、§10.3。

### 3.3 计费与资金链路

#### 3.3.1 普通请求

```text
普通 API Key
→ 现有钱包预扣
→ 上游调用
→ 钱包结算
```

- 不读取普通订阅。
- 不读取 Coding 订阅。
- 不创建 Coding reservation。
- 依据：材料 1 §2.1、材料 3 §五。

#### 3.3.2 Coding 请求

```text
Coding 令牌认证
→ 令牌绑定订阅检查
→ 协议检查
→ 模型规范化和白名单检查
→ coding 渠道组检查
→ 订阅级并发租约
→ 令牌级并发租约
→ 5 小时和周窗口预留
→ 月额度预扣
→ 上游请求
→ 最终 usage 结算
→ 回冲或补扣
→ 释放租约
```

- 具体顺序可以在并发和窗口之间调整，但必须具备跨系统补偿。依据：材料 1 §8.16。
- 订阅选择不能再次使用“任意活跃订阅”。依据：材料 1 §6.11、材料 3 §二。
- `PreConsumeUserSubscription` 需要读取令牌指定的订阅 ID，或者新增只服务 Coding 的预扣入口。依据：材料 1 §8.5、材料 3 §二。
- 模型白名单必须在上游模型映射之前执行。依据：材料 1 §7.5、材料 1 §9.1。
- `group=coding` 渠道池没有可用渠道时必须 fail closed。依据：材料 2 §10.2。

#### 3.3.3 预扣、结算和退款

- `SubscriptionPreConsumeRecord` 记录月额度预扣。
- `CodingPlanReservation` 记录窗口和请求生命周期。
- 最终 usage 小于预扣时，回冲差额。
- 最终 usage 等于预扣时，标记 settled。
- 最终 usage 大于预扣时，补扣必须重新检查月额度和两个窗口。
- 上游失败时释放并发、释放窗口 reservation、回冲订阅 quota。
- 重复退款按 `request_id` 返回已完成或补偿中状态。
- 依据：材料 1 §8.6、§8.17、§8.18。

#### 3.3.4 在途请求和跨窗口

- 预扣成功时间由 Redis `TIME` 提供。
- 5 小时窗口和周窗口版本写入 reservation。
- 请求跨过窗口边界时，仍按预扣时刻的窗口结算。
- 结算时间不能将同一次请求重新归入新窗口。
- 客户端断开、上游超时和进程退出都必须最终释放租约。
- 依据：材料 1 §8.9、§8.19、§8.15。

#### 3.3.5 定时任务

- `service/subscription_reset_task.go` 继续负责过期和月额度周期维护。
- 不能让旧的 `ResetDueSubscriptions` 把 5 小时和周窗口清零。
- reservation 孤儿扫描、并发租约补偿和退款补偿必须加入同一维护体系或独立任务。
- `CleanupSubscriptionPreConsumeRecords` 只能清理已终态记录。
- Coding 订阅过期后，新请求拒绝，已建立 reservation 按结算规则完成。
- 依据：材料 3 §六、材料 1 §5.3、材料 1 §9.23。

### 3.4 购买与支付

#### 3.4.1 接口位置

推荐采用兼容复用。

- 用户购买入口继续调用 `/api/subscription/balance/pay`、`/api/subscription/epay/pay`、`/api/subscription/stripe/pay`、`/api/subscription/creem/pay` 和 `/api/subscription/waffo-pancake/pay`。
- 这些接口只接受 `CodingEnabled=true` 的计划。
- Coding 控制台可以继续通过已有前端 API 调用这些路径。
- `/api/apiduo/coding-plan/*` 负责计划状态、令牌和使用量，不重复实现 provider 支付。
- 依据：材料 2 §14.2、材料 3 §三、§七。

#### 3.4.2 回调隔离

- 回调路径继续保留。
- 回调通过 `TradeNo` 找订单。
- 订单必须保存 provider 和计划语义。
- 普通历史订单允许完成状态查询，但不得产生新的普通订阅。
- 重复回调只允许第一次状态转换产生权益。
- provider 不匹配时拒绝完成。
- 依据：材料 3 §三、材料 1 §9.22。

#### 3.4.3 余额支付

- 余额支付仍走 `PurchaseSubscriptionWithBalance`。
- 函数内部必须先验证计划是 Coding 计划。
- 余额扣减和 `CreateUserSubscriptionFromPlanTx` 必须在同一事务语义下完成。
- Coding 订阅创建后显式写入 `AllowWalletOverflow=false`。
- 依据：材料 3 §二、材料 3 §四。

#### 3.4.4 支付合规锁

- 继续使用 `requirePaymentCompliance` 和 `operation_setting.IsPaymentComplianceConfirmed()`。
- 合规未确认时，公开计划接口返回空态或不可售状态。
- 旧普通接口不能绕过合规锁创建 Coding 订阅。
- 依据：材料 3 §四、材料 2 §3.2。

#### 3.4.5 订单幂等

- 现有 `TradeNo` 唯一约束继续使用。
- provider 交易号和订单状态必须双重校验。
- 如果当前订单没有客户端幂等键字段，是否新增需要先核对现有结构，材料未核实。
- 不允许重复支付回调重复创建 `UserSubscription` 或 Coding 令牌。
- 依据：材料 3 §二、材料 1 §9.22。

#### 3.4.6 支付回跳

- 当前 `controller/return_path.go` 统一回 `/wallet`，这是现状。依据：材料 2 §3.3。
- full 门面下，Coding 订单完成后建议回 `/coding-plan/console?pay=success`。
- 旧普通订单仍回旧路径，避免旧前端无法处理。
- 具体实现需要按订单产品类型选择回跳，不能只改全局默认。
- 依据：材料 2 §3.3、材料 2 §11。

### 3.5 管理后台与前端

#### 3.5.1 `/subscriptions` 管理页

- 保留路由，页面语义改为 Coding 计划和历史订阅管理。
- 普通计划只读展示，并提供停用和迁移状态。
- 新建和编辑计划默认写入 Coding 字段。
- `UpgradeGroup` 对 Coding 表单隐藏或拒绝。
- 计划保存生成新版本，不修改已购订阅快照。
- 依据：材料 3 §七、材料 3 §八。

#### 3.5.2 钱包页

- 移除普通订阅卡。
- 如果 full 门面仍需要购买入口，显示 Coding 计划卡并跳转 Coding 控制台。
- 订阅偏好选择移除。
- 钱包余额充值和普通钱包使用继续保留。
- 依据：材料 3 §七、材料 2 §11。

#### 3.5.3 Coding 控制台

- 展示当前档位、月额度、5 小时窗口、周窗口、并发和过期时间。
- 展示令牌掩码、绑定订阅、协议范围、创建时间、最后使用和撤销操作。
- 展示 Claude Code、Codex CLI 和 Chat Completions 的接入说明。
- 购买入口必须在后台确认 Coding 计划可售后启用。
- 依据：材料 1 §12.1、材料 3 §八。

#### 3.5.4 侧栏和路由

- full 门面保留 `/coding-plan/console`。
- 普通 `/subscriptions` 入口隐藏或重定向。
- 暂不引入独立 `surface=coding` 门面。
- 未来独立实例再增加 `/`、`/console` 和极简壳。
- 依据：材料 2 §11。

#### 3.5.5 i18n 和测试

- 所有用户可见文案使用 `useTranslation()`。
- Coding 专用 key 同步到七个前端 locale。
- 普通订阅退场、置换确认、退款状态和钱包不回退必须有翻译。
- 依据：项目 AGENTS.md 的 i18n 规则、材料 3 §八。

## 4. 存量数据：审计、处置与迁移

### 4.1 无存量分支

“无存量”必须以数据库审计结果为准，不能以后台页面为空判断。

- 活跃普通订阅数量为零。
- 普通计划未完成订单数量为零。
- 未终态预扣记录数量为零。
- 未完成支付回调数量为零。
- Coding 迁移 reservation 数量为零。
- 依据：材料 3 §二、§三、§六。

#### 上线顺序

1. 审计普通计划、活跃订阅、订单和预扣记录。
2. 关闭普通计划 `Enabled`。
3. 创建或启用 Coding 计划。
4. 开启 Coding 销售开关。
5. 验证普通计划 ID 无法下单。
6. 验证 Coding 订单可以完成。
7. 验证普通 API Key 只走钱包。
8. 依据：材料 3 §八。

### 4.2 有存量分支

#### 审计 SQL 示例

以下示例只表达查询思路，应用传入 `:now` 参数，避免依赖 SQLite、MySQL 或 PostgreSQL 的时间函数。

```sql
SELECT status, COUNT(*)
FROM user_subscriptions
GROUP BY status;
```

```sql
SELECT plan_id, status, COUNT(*), SUM(amount_total), SUM(amount_used)
FROM user_subscriptions
GROUP BY plan_id, status;
```

```sql
SELECT user_id, COUNT(*)
FROM user_subscriptions
WHERE status = 'active'
  AND end_time > :now
GROUP BY user_id;
```

```sql
SELECT request_id, user_subscription_id, pre_consumed, status
FROM subscription_pre_consume_records
WHERE status NOT IN ('refunded', 'consumed')
   OR updated_at >= :audit_start;
```

```sql
SELECT trade_no, status, payment_provider, plan_id
FROM subscription_orders
WHERE status NOT IN ('completed', 'expired', 'cancelled');
```

```sql
SELECT user_id, plan_id, COUNT(*)
FROM user_subscriptions
WHERE status = 'active'
  AND end_time > :now
GROUP BY user_id, plan_id;
```

- 三库都使用参数绑定，不使用数据库特有布尔值和时间函数。
- 实际表名、字段名和状态值以当前模型定义为准，材料之外的迁移表未核实。
- 审计必须同时检查主库和可能存在的日志数据库路径，材料未证明日志库是否复用订阅模型。
- 依据：项目 AGENTS.md 数据库规则、材料 1 §8.28、材料 3 §附未验证项。

#### 推荐处置

| 存量类型 | 推荐处置 | 理由 |
|---|---|---|
| 已过期普通订阅 | 归档并只读 | 没有继续服务义务，仍需保留订单和审计 |
| 已取消普通订阅 | 归档并只读 | 避免重复激活和重复退款 |
| 活跃普通订阅 | 默认服务到原到期，不再续购 | 保护已付权益，降低立即退款风险 |
| 活跃且有明确映射的普通订阅 | 提供一次性 Coding 置换 | 让用户主动选择新产品 |
| 活跃但无明确映射 | 继续到期或人工退款 | 避免虚构等值关系 |
| 普通计划未完成订单 | 停止完成普通权益，按支付状态处理 | 防止退场后仍产生普通订阅 |
| 未终态预扣 | 先完成结算或退款，再迁移 | 防止额度账本缺口 |
| 零剩余额度订阅 | 不置换 | 置换没有可兑现权益 |

- 不推荐强制把所有普通活跃订阅转换为同一档 Coding。
- 不推荐把剩余 quota 直接转钱包余额，除非财务和退款规则明确。
- 不推荐直接删除普通订阅行。
- 依据：材料 1 §2.1、材料 1 §5.3、材料 3 §四。

#### 置换事务

```text
读取旧订阅并加行锁
→ 校验 active、未过期、未被置换
→ 读取固定的迁移规则版本
→ 计算剩余有效期和可置换额度
→ 创建 Coding UserSubscription
→ 写入完整 Coding 快照
→ 固定 AllowWalletOverflow=false
→ 清空 UpgradeGroup 相关新字段
→ 将旧订阅标记为 migrated 或 cancelled
→ 写审计事件
→ 提交事务
```

- 如果任一步失败，旧订阅保持原状态。
- 置换结果必须由旧订阅 ID、目标计划 ID、规则版本和时间戳复算。
- 新 Coding 令牌由用户主动创建。
- 依据：材料 1 §6.11、材料 1 §9.16、材料 1 §9.22。

#### 退款处置

- 退款能力按 provider 分开核实。
- 已完成外部支付的退款不能假设可以自动回滚。
- 未消耗比例退款需要明确 quota 单位、有效期、手续费和支付 provider 规则。
- 在退款能力未核实前，默认采用旧语义排空加一次性置换。
- 依据：材料 3 §附未验证项、材料 1 §13.1。

### 4.3 不可逆步骤和回滚

#### 不可逆步骤

- 向外部支付 provider 发起退款。
- 向用户展示并确认置换结果。
- 将旧订阅标记为 migrated 并开始新订阅。
- 删除或覆盖旧订单、预扣和审计数据。
- 依据：第一性原理和材料 3 §二。

#### 回滚方案

- 普通计划停售开关可以回退，但只适用于迁移尚未开始。
- Coding 新购开关可以关闭。
- 已置换订阅不能自动回到普通订阅，必须通过人工补偿或反向迁移事务处理。
- 外部退款完成后不能依靠应用回滚，需要财务补偿流程。
- 依据：材料 1 §9.22、材料 2 §11。

#### 灰度和停机

- 不需要全站停机。
- 计划停售、置换和订单完成需要对用户订阅行和订单行加锁。
- 支付回调与置换操作必须按相同的订单状态机检查。
- 不建议双写两套订阅账本。
- 依据：材料 3 §三、材料 1 §8.6。

### 4.4 验收断言

- 普通计划不出现在可购买计划列表。
- 普通计划 ID 下单返回明确退场错误。
- 活跃旧订阅仍能按旧语义服务到期。
- Coding 置换只能成功一次。
- 置换失败时旧订阅不变。
- 置换后的 `AllowWalletOverflow=false`。
- 置换后的 `UpgradeGroup` 为空。
- 普通令牌不能调用 Coding 额度。
- Coding 令牌不能绑定普通订阅。
- 重复支付回调不重复创建订阅。
- 重复退款不重复增加额度。
- 未终态预扣不会被清理任务删除。
- 计划修改不会影响已经置换的订阅快照。
- 依据：材料 1 §9、材料 3 §八。

## 5. 代码改造清单

| 模块/文件 | 现状 | 动作 | 目标行为 | 合并面影响 | 优先级 |
|---|---|---|---|---|---|
| `model/subscription.go` | 四类订阅表、购买、预扣、结算、重置和分组逻辑集中在上游文件 | 保留并增加小块标记 | 新售计划只允许 Coding，Coding 预扣绑定指定订阅，禁止 UpgradeGroup | 上游标记块，最高风险文件 | P0 |
| `model/subscription.go:NormalizeDefaults` | 默认处理 `AllowBalancePay` 和 `AllowWalletOverflow` | 加 Coding 校验 | Coding 计划价格、窗口关系、版本和钱包回退规则显式校验 | 上游标记块 | P0 |
| `model/subscription.go:CreateUserSubscriptionFromPlanTx` | 创建订阅并可能修改 `users.group` | 保留购买事务，Coding 分支禁止分组变化 | Coding 快照完整复制，`AllowWalletOverflow=false` | 已有标记块扩展 | P0 |
| `model/subscription.go:CountUserSubscriptionsByPlan` | 当前按用户和计划统计全部历史记录 | 修改计数语义 | 正常购买统计 active 且未过期，促销另行使用历史计数 | 上游标记块 | P0 |
| `model/subscription.go:PreConsumeUserSubscription` | 接收 `modelName`，当前未使用，按结束时间任意选订阅 | 增加 Coding 指定订阅分支 | 令牌绑定订阅，模型和协议闸门在预扣前完成 | 上游核心合并面 | P1 |
| `model/subscription.go:RefundSubscriptionPreConsume` | 已有按 request ID 退款 | 保留并扩展 Coding reservation 联动 | 退款、窗口释放和月额度回冲幂等 | 上游标记块 | P1 |
| `model/subscription.go:PostConsumeUserSubscriptionDelta` | 已有订阅结算差额入口 | 保留并接入 Coding 最终 usage | 补扣和回冲重新检查窗口与月额度 | 上游标记块 | P1 |
| `model/main.go` | AutoMigrate 普通表和 Coding 新表 | 保留只加列、加表 | 迁移支持三库，禁止删除旧历史列 | 上游标记块 | P0 |
| `model/apiduo_coding_plan.go` | 已有 Coding 计划、reservation、开关和 schema helper | 扩展 | 计划版本、迁移状态、窗口和 reservation 状态完整 | 自有文件，低 merge 面 | P0/P1 |
| `model/apiduo_coding_plan_auth.go` | 已有令牌到订阅校验和 context key | 扩展 | context 携带 token ID、subscription ID 和 group | 自有文件 | P1 |
| `model/apiduo_coding_plan_token.go` | 已有生成、哈希、CRUD、撤销 | 保留并补缓存失效 | 吊销即时生效，令牌不可跨订阅 | 自有文件 | P0 |
| `controller/subscription.go` | 用户和管理普通订阅接口 | 加计划类型闸门 | 计划列表只返回 Coding，普通计划下单拒绝 | 上游标记块 | P0 |
| `controller/apiduo_coding_plan.go` | 已有 Coding 管理和用户读接口、令牌接口 | 扩展购买状态和置换状态 | 控制台能展示可售、迁移和订单状态 | 自有文件 | P0/P1 |
| `controller/subscription_payment_epay.go` | Epay 下单、通知和回跳 | 保留并校验 Coding 计划 | 旧回调不发普通新权益，重复回调幂等 | 上游标记块 | P1 |
| `controller/subscription_payment_stripe.go` | Stripe 下单 | 保留并校验计划类型 | Stripe 订单只创建 Coding 订阅 | 上游标记块 | P1 |
| `controller/subscription_payment_creem.go` | Creem 下单 | 保留并校验计划类型 | Creem 订单只创建 Coding 订阅 | 上游标记块 | P1 |
| `controller/subscription_payment_waffo_pancake.go` | Waffo-Pancake 下单 | 保留并校验计划类型 | Waffo 订单只创建 Coding 订阅 | 上游标记块 | P1 |
| `controller/return_path.go` | 当前支付回 `/wallet` | 按订单产品类型选择回跳 | Coding 回 `/coding-plan/console`，旧订单保持旧回跳 | 上游标记块 | P1 |
| `router/api-router.go` | `/api/subscription/*` 和四套回调 | 保留路径，增加 Coding 语义过滤 | 不新增重复 provider 回调路径 | 上游标记块 | P0/P1 |
| `router/apiduo_routes.go` | 已有 Coding 模块路由 | 保留并补订单或迁移读接口 | Coding 控制台、令牌和迁移使用自有域路由 | 自有路由登记 | P0/P1 |
| `service/billing_session.go` | BillingPreference 决定订阅和钱包回退 | 保留 Coding 强制订阅分支，普通统一钱包 | 两类资金来源彻底分离 | 已有标记块 | P0 |
| `service/funding_source.go` | 传入 modelName 进行订阅资金来源 | 扩展 token/subscription 上下文 | 预扣绑定令牌指定订阅 | 上游标记块 | P1 |
| `service/subscription_reset_task.go` | 每分钟过期、重置和清理预扣 | 保留并增加 reservation 补偿 | 不清理在途状态，不重置窗口计数 | 上游标记块 | P1 |
| `middleware/auth.go` | 已识别 `sk-coding-*` | 保留并补撤销缓存失效 | 普通 Token 与 Coding Token 不交叉 | 已有标记块 | P0 |
| `middleware/apiduo_coding_plan_auth.go` | 已有 Coding 认证自有文件 | 扩展 token 绑定订阅校验 | 指定订阅失效即拒绝请求 | 自有文件 | P0 |
| `middleware/distributor.go` | 已有模型白名单闸门调用 | 保留并保证早于渠道选择 | 白名单判断在上游映射前完成 | 已有标记块 | P1 |
| `relay/helper/price.go` | 已有 Coding `GroupRatio=1.0` 方向 | 保留并审计所有旁路 | Coding 额度不随用户折扣或组倍率漂移 | 已有标记块 | P1 |
| `middleware/access_token_routes.go` | 已有订阅和 Coding PAT scope | 收窄普通写权限，保留 Coding 令牌 scope | 隐藏页面不能绕过服务端权限 | 已有标记块 | P0 |
| `middleware/audit.go` | 已有订阅管理写操作审计 | 增加退场、置换、退款和熔断事件 | 不记录完整令牌、密码和支付凭据 | 上游标记块 | P0 |
| `web/src/features/wallet/components/subscription-plans-card.tsx` | 订阅卡、偏好、普通购买对话框 | 改为 Coding 卡或移除 | 钱包页不再出售普通订阅 | 前端上游文件，需最小标记 | P0 |
| `web/src/features/subscriptions/*` | 普通订阅管理 API、表格和购买逻辑 | 收窄为 Coding 和历史迁移 | 管理端不创建普通计划 | 前端现有目录 | P0 |
| `web/src/routes/_authenticated/subscriptions/index.tsx` | 普通订阅管理页 | 保留路由，改为 Coding 管理或重定向 | 旧链接可用且不暴露普通购买 | 前端路由 | P0 |
| `web/src/hooks/use-sidebar-data.ts` | 有 Subscriptions 入口和 Coding 入口 | 隐藏普通入口，保留 Coding 入口 | 用户导航只出现 Coding | 已有标记块 | P0 |
| `web/src/features/system-settings/site/coding-plan-settings-section.tsx` | 已有 Coding 配置页 | 扩展迁移、版本、关闭和支付状态 | 运营可控制新购和版本 | 自有文件 | P0 |
| `web/src/features/apiduo-coding-plan/*` | 已有控制台、管理、API、types、lib | 扩展购买、置换和支付结果 | Coding 控制台形成闭环 | 自有文件 | P1 |
| `web/src/i18n/apiduo/*.json` | 已有 Coding 相关多语言文件 | 增加退场、置换、退款和错误文案 | 七语言 key 完整 | 自有文件，需 locale 同步 | P0 |
| `model/subscription_auth_test.go` | 已有订阅鉴权测试 | 增加普通令牌、Coding 令牌和绑定订阅断言 | 防止令牌串用 | 现有测试文件扩展 | P0 |
| `model/subscription_reset_test.go` | 已有订阅重置测试 | 增加 Coding 月周期与窗口不互相重置 | 防止定时任务清空窗口 | 现有测试文件扩展 | P1 |
| `controller/apiduo_coding_plan_test.go` | 已有 Coding 控制器测试 | 增加停售、置换、支付状态测试 | 保护用户可见行为 | 现有测试文件扩展 | P0 |
| `service/apiduo_coding_plan_funding_test.go` | 已有 Coding 资金来源测试 | 增加 BillingPreference 和钱包回退断言 | 防止资金链路绕过 | 现有测试文件扩展 | P0 |
| `middleware/apiduo_coding_plan_auth_test.go` | 已有 Coding 鉴权测试 | 增加撤销缓存、跨订阅和过期 | 防止令牌继续放行 | 现有测试文件扩展 | P0 |
| 前端路由、sidebar、locale 测试 | 已有部分 APIDUO 测试 | 增加普通入口消失、Coding 入口存在和七语言断言 | 防止只隐藏 UI 未收紧 API | 现有测试扩展 | P0 |
| `.apiduo/merge-budget.txt` | 当前四数为 301、1064、15294、4798 | 完成后记录实际增量 | merge budget 可审计 | 不进入业务逻辑 | P0 |

- 表中的“新增字段”只在材料明确现有模型缺失时作为建议，实际字段名和迁移方式必须先核对仓库。
- 不建议为同一个小功能新建多个分散测试文件。依据：项目 AGENTS.md 后端测试规则。
- 代码变更完成后必须运行三库迁移验证，但本次只做方案，不宣称已验证。依据：项目 AGENTS.md 数据库规则。

## 6. 与现有设计稿和评审的冲突与修订

| 原口径 | 冲突 | 统一修订 |
|---|---|---|
| §14.2 复用 `/api/subscription/*` | 容易被理解为普通订阅继续存在 | 保留路径作为支付和客户端兼容层，产品语义只允许 Coding |
| 关闭态“普通订阅不变” | 与本次普通订阅退场目标冲突 | 关闭 Coding 只停止新购和新令牌，普通订阅进入旧语义排空期，不再恢复普通销售 |
| `plan_kind='coding'` | 容易变成对外双产品分叉 | 只作为订单和迁移审计标识，所有新售订阅统一 Coding |
| §6.9 购买和续费 | 原稿默认普通订阅和 Coding 可并存售卖 | 迁移期只允许旧订阅排空和 Coding 新购，不再新增普通订阅 |
| §6.11 多订阅 | 任意活跃订阅按 `end_time asc` 选择会错配 | Coding 令牌必须绑定指定订阅，单请求只使用一个订阅 |
| `BillingPreference` 四种偏好 | 普通订阅退出后继续暴露会制造错误选择 | 旧值读取归一 `wallet_only`，Coding 令牌固定订阅预扣 |
| `UpgradeGroup` | Coding 继承会修改用户全局分组 | Coding 禁止 `UpgradeGroup`，只用令牌 `group=coding` |
| `AllowWalletOverflow` | 旧默认值可能为 true | Coding 计划和实例显式 false |
| §14.7 `surface=coding` | 与当前先按 B 起步决策不一致 | 本期继续 full 门面，独立实例作为长期演进 |
| 普通订阅卡继续展示 | 用户仍会认为普通订阅可购买 | 钱包卡改为 Coding 卡，普通订阅只在历史记录中展示 |
| 计划编辑原地覆盖 | 已购权益可能被后台修改 | 计划版本化，完整快照落到 `UserSubscription` |
| 余额支付作为通用订阅支付 | 普通订阅退出后可能被旧客户端绕过 | `PurchaseSubscriptionWithBalance` 只接受 Coding 计划 |
| P0 仅做关闭态 | 新方向需要先处理存量 | P0 增加普通计划停售和存量审计，P1 再完成置换和窗口 |

- 依据：材料 1 §6.9、§6.11、材料 2 §10.3、§11、材料 3 §八。

## 7. 风险与反例

### 7.1 旧计划继续售卖

- 触发路径 → `SubscriptionPlan.Enabled=true` 且 `/api/subscription/plans` 未过滤 `CodingEnabled`。
- 影响 → 用户仍能购买普通订阅，产品退场只发生在前端。
- 最小修复 → 服务端只返回 Coding 计划，所有下单函数再次校验计划类型。
- 依据：材料 3 §四、§八。

### 7.2 旧接口绕过停售

- 触发路径 → 旧客户端直接调用 `/api/subscription/balance/pay`。
- 影响 → 隐藏页面失效但普通订阅仍产生。
- 最小修复 → 在 `PurchaseSubscriptionWithBalance` 和四套 provider 下单入口统一拒绝普通计划。
- 依据：材料 3 §三、§四。

### 7.3 Coding 令牌选错订阅

- 触发路径 → `PreConsumeUserSubscription` 继续按 `end_time asc` 选择任意 active 订阅。
- 影响 → 令牌消耗错误用户订阅，窗口和月额度归属错误。
- 最小修复 → 令牌上下文传递指定 `UserSubscriptionId`，候选集合只允许该订阅。
- 依据：材料 3 §二、材料 1 §6.11。

### 7.4 普通订阅影响 Coding 钱包回退

- 触发路径 → `UserActiveSubscriptionsAllowWalletOverflow` 按用户扫描所有活跃订阅。
- 影响 → Coding 额度不足时可能扣钱包，破坏用尽即停承诺。
- 最小修复 → Coding 令牌直接走订阅专用分支，不执行用户级钱包回退检查。
- 依据：材料 3 §五、材料 1 §9.19。

### 7.5 `AllowWalletOverflow` 默认值泄漏

- 触发路径 → Coding 计划没有显式写 false，`NormalizeDefaults` 把空值视为 true。
- 影响 → 订阅额度耗尽后扣钱包。
- 最小修复 → 计划校验和创建事务都强制写 false，并增加额度耗尽验收。
- 依据：材料 3 §二、材料 1 §9.18。

### 7.6 `UpgradeGroup` 改变用户全局路由

- 触发路径 → Coding 购买沿用普通计划的 `UpgradeGroup`。
- 影响 → 普通钱包请求被切换到 Coding 或其他渠道组。
- 最小修复 → Coding 计划保存和购买时拒绝 `UpgradeGroup`。
- 依据：材料 2 §10.2、材料 1 §5.3。

### 7.7 Coding 渠道池回退普通池

- 触发路径 → Coding 组无渠道时重试逻辑执行 `CrossGroupRetry` 或默认组。
- 影响 → 订阅成本与普通钱包渠道混用，成本无法核算。
- 最小修复 → Coding 请求固定 `group=coding`，组为空直接返回明确错误。
- 依据：材料 2 §10.2、材料 1 §9.14。

### 7.8 模型别名绕过

- 触发路径 → 大小写、别名、供应商前缀或空模型在映射前未规范化。
- 影响 → Lite 订阅调用高成本模型。
- 最小修复 → 先规范化，再白名单匹配，空模型直接拒绝。
- 依据：材料 1 §7.5、§9.2。

### 7.9 组倍率改变订阅消耗

- 触发路径 → `GroupRatio` 或个人折扣继续参与 Coding quota 计算。
- 影响 → 同一档位不同用户消耗速度不同，计划成本不可预测。
- 最小修复 → Coding 组倍率固定 1.0，或在订阅计费分支显式忽略倍率。
- 依据：材料 2 §10.2、材料 3 §八。

### 7.10 窗口预扣半成功

- 触发路径 → 5 小时 Redis 写入成功，周窗口或数据库月额度写入失败。
- 影响 → 窗口被占用但账本没有对应记录。
- 最小修复 → Lua 原子处理同类 Redis 状态，跨 Redis 和数据库使用 reservation 补偿。
- 依据：材料 1 §8.9、§9.8。

### 7.11 定时任务误清理在途请求

- 触发路径 → `subscription_reset_task.go` 按时间清理所有旧预扣记录。
- 影响 → 长请求结算失败，租约和额度永久不一致。
- 最小修复 → 只清理终态记录，孤儿 reservation 进入补偿扫描。
- 依据：材料 3 §六、材料 1 §9.23。

### 7.12 重复退款

- 触发路径 → 客户端重试、补偿任务和上游失败处理同时执行退款。
- 影响 → `AmountUsed` 多次回冲，用户凭空增加额度。
- 最小修复 → `request_id` 加 reservation 状态机幂等。
- 依据：材料 1 §9.9。

### 7.13 最终 usage 超过预扣

- 触发路径 → 长输出、工具调用或 cache creation 使最终 usage 大于估算。
- 影响 → 补扣绕过月额度或窗口上限。
- 最小修复 → 补扣重新执行月、5 小时和周窗口校验。
- 依据：材料 1 §8.17、§9.10。

### 7.14 Redis 故障放行

- 触发路径 → Redis 不可用时默认跳过窗口和并发检查。
- 影响 → Coding 订阅限额完全失效。
- 最小修复 → fail closed，返回 503 和稳定错误码，不创建上游请求。
- 依据：材料 1 §8.20、§9.24。

### 7.15 令牌撤销缓存延迟

- 触发路径 → 数据库已撤销，鉴权缓存仍命中 active。
- 影响 → 撤销令牌继续调用。
- 最小修复 → 撤销时删除或版本化缓存，鉴权带 token version。
- 依据：材料 1 §9.15。

### 7.16 计划快照被覆盖

- 触发路径 → 请求实时读取 `SubscriptionPlan` 而不是 `UserSubscription` 快照。
- 影响 → 管理员改计划后旧用户权益变化。
- 最小修复 → 协议、模型、窗口、并发、令牌上限、价格和版本全部读取订阅快照。
- 依据：材料 1 §5.3、§9.16。

### 7.17 支付回调串单

- 触发路径 → provider 回调只按支付金额或用户 ID 匹配，没有校验 `TradeNo` 和 provider。
- 影响 → 错误用户获得 Coding 订阅，或旧订单被重复完成。
- 最小修复 → `TradeNo`、provider、状态和交易号四项联合校验。
- 依据：材料 1 §9.22、材料 3 §二。

### 7.18 置换事务部分成功

- 触发路径 → 旧订阅已关闭，新 Coding 订阅创建失败。
- 影响 → 用户权益丢失且无法自动恢复。
- 最小修复 → 旧订阅关闭和新订阅创建使用同一数据库事务，外部支付不参与置换事务。
- 依据：材料 1 §9.22、材料 3 §二。

### 7.19 置换等值计算错误

- 触发路径 → 用价格、quota、剩余天数和窗口上限混合计算，没有固定规则版本。
- 影响 → 用户争议，财务无法复算。
- 最小修复 → 运营先发布计划 ID 到 Coding 档位的静态映射，未知计划不自动转换。
- 依据：材料 1 §6.2、§5.3。

### 7.20 普通令牌误获 Coding 权益

- 触发路径 → 仅凭 `/v1/responses` 或模型名判断 Coding。
- 影响 → 普通钱包用户消耗订阅额度。
- 最小修复 → 必须同时满足 `sk-coding-*`、令牌绑定订阅和协议模型白名单。
- 依据：材料 1 §7.2、材料 1 §3.8。

### 7.21 前端隐藏但后端未收紧

- 触发路径 → 钱包页删除普通卡，但旧 API 仍接受普通计划。
- 影响 → 退场策略可被脚本绕过。
- 最小修复 → 以 controller、service 和 model 三层同时做计划类型校验。
- 依据：材料 2 §1 三条不变量。

### 7.22 PAT scope 过宽

- 触发路径 → 普通订阅写 scope 继续允许创建、绑定或重置。
- 影响 → 旧 PAT 可以绕过新的普通订阅停售。
- 最小修复 → 普通写操作改为 Coding 计划校验，管理接口继续由 `AdminAuth` 保护。
- 依据：材料 3 §一、§八。

### 7.23 数据库迁移在单一数据库通过

- 触发路径 → 只在 SQLite 或单一开发数据库验证新增列和索引。
- 影响 → MySQL 或 PostgreSQL 启动失败、重复迁移或约束不一致。
- 最小修复 → 新库、旧库、重复启动分别验证 SQLite、MySQL、PostgreSQL。
- 依据：项目 AGENTS.md 数据库规则、材料 1 §8.28。

### 7.24 上游 merge 删除冲突

- 触发路径 → 为退场直接删除上游订阅文件或大段重写。
- 影响 → 后续上游合并冲突扩大，Coding 和普通钱包逻辑一起回归。
- 最小修复 → 保留上游文件，只增加小型 `APIDUO:` 标记块，自有逻辑放独立文件。
- 依据：材料 3 §九、材料 2 §10.1。

### 7.25 审计日志泄露凭据

- 触发路径 → 记录 `sk-coding-*` 明文、provider payload 或完整认证头。
- 影响 → 日志读取者可直接调用用户账户或支付系统。
- 最小修复 → 只记录 token ID、掩码、订单号和非敏感上下文。
- 依据：材料 1 §7.2.3、材料 1 §12.3。

## 8. 待拍板与实施顺序

### 8.1 待拍板

1. **存量活跃普通订阅默认策略**
   默认建议是继续服务到原到期，同时提供一次性自愿 Coding 置换，不强制转换。依据：材料 1 §2.1、材料 3 §附未验证项。

2. **置换档位映射**
   默认建议是按旧计划 ID 和规则版本配置静态映射，未知计划不自动转换。依据：材料 1 §6.2、§5.3。

3. **支付接口策略**
   默认建议是保留 `/api/subscription/*` 作为兼容支付路径，只允许 Coding 计划，不新建四套 provider 回调。依据：材料 2 §14.2、材料 3 §三。

4. **`BillingPreference` 退场时间**
   默认建议是立即停止新写入，读取旧值统一归一为 `wallet_only`，保留字段直到旧客户端自然退出。依据：材料 3 §一、§五。

5. **关闭态粒度**
   默认建议拆成销售关闭和运行时紧急熔断。销售关闭不影响已付 Coding 订阅，运行时熔断 fail closed。现有是否已有两个独立开关未核实。依据：材料 3 §八、材料 3 §附未验证项。

6. **独立门面时间点**
   默认建议继续方案 B 的 full 门面。只有独立支付主体、独立财务、独立账号池、独立故障边界或主站明显影响转化时切 `surface=coding` 独立实例。依据：材料 2 §10.3、§11。

### 8.2 可立即开工的切片

#### 切片一：普通订阅停售和只读化

依赖最少，优先执行。

- 计划列表只返回 Coding 计划。
- 四套支付下单拒绝普通计划。
- 管理端禁止创建和编辑普通计划。
- 钱包订阅卡改为 Coding 卡。
- `BillingPreference` 新写入统一 `wallet_only`。
- 增加普通订阅存量审计查询。
- 依据：材料 3 §三、§四、§七。

#### 切片二：Coding 购买接线和订单幂等

依赖切片一。

- 接通余额、Epay、Stripe、Creem、Waffo-Pancake 的 Coding 下单。
- 复用 `SubscriptionOrder` 和 `CompleteSubscriptionOrder`。
- 校验支付合规锁、provider、`TradeNo` 和重复回调。
- 支付完成后创建完整 Coding 快照。
- Coding 购买禁止 `UpgradeGroup`。
- 依据：材料 3 §二、§三、§八。

#### 切片三：令牌指定订阅、窗口、并发和结算

依赖切片二。

- Coding 令牌绑定指定 `UserSubscription`。
- `PreConsumeUserSubscription` 不再任意选择活跃订阅。
- 完成 5 小时窗口、周窗口和订阅级并发租约。
- 完成 `SubscriptionPreConsumeRecord` 与 reservation 的幂等关系。
- 完成最终 usage、回冲、补扣和退款。
- Redis 故障 fail closed。
- 依据：材料 1 §8、材料 3 §八。

#### 切片四：存量置换和前端收口

依赖切片一、二、三。

- 展示普通订阅到 Coding 的固定映射。
- 提供用户确认、一次性置换和迁移结果。
- 旧订阅到期后停止普通资金来源。
- 删除普通订阅侧栏入口。
- 保留 Coding 控制台、令牌和接入页。
- 完成七语言、路由、支付结果和回归测试。
- 依据：材料 1 §12、材料 3 §七、材料 3 §八。

### 8.3 验证边界

- 本次未修改、创建或删除仓库文件。
- 本次未运行构建、测试、迁移或部署命令。
- 实时仓库读取命令受当前沙箱 `sandbox_apply: Operation not permitted` 阻断。
- 因此当前实现事实以用户提供的材料 3 为准，未额外声称材料之外的文件、字段、行号或数据库版本。
- 三数据库兼容性、支付 provider 退款能力、鉴权缓存实现、实际 Claude Code/Codex CLI 配置项、日志数据库路径和真实成本均仍未核实。
