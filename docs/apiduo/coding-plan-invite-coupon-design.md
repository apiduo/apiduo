# Token Plan 邀请返利 · 双向复购券版（Codex 方案 A 融合版）

> 状态：待拍板 ｜ 日期：2026-12-19 ｜ 本文只定方案，不含实现
> 定位：与 `coding-plan-invite-referral-design.md`（额度金版）**共用同一套归因、资格、冻结、风控与 3 张表**，只把奖励资产从「Coding 额度金」换成「订单抵扣券」。两者是同一邀请中心的两种奖励模式（campaign `reward_asset` 切换），不是两套系统。

## 0. 结论

**做「双向复购券」：好友首购 Starter / Pro（P1 扩 Max / Team）→ 7 天有效调用 + 14 天冻结 → 邀请人与被邀请人各得一张下次购买 Pro 可用的抵扣券（Starter 首购 ¥3/边，Pro 首购 ¥8/边），75 天有效，每单限一张、不与其他优惠/余额/兑换码/分销同单，不能提现、不能转赠。**

为什么它是额度金版的替代候选，而不是替代品：

- 额度金是**成本型**奖励（发出去就按面值×消耗率算成本，成本上限 ≤3% 实收，但只能在同一订阅里消耗，拉动的是「多用」）；
- 复购券是**收入让利型**奖励（核销时才发生成本，且绑定「下一次购买」这个行为，直接拉动 **Starter→Pro 升级 / Pro 到期续购**）；
- 券的面值比额度金「贵」（Pro 双边 ¥16 面值 vs 额度金双边 ¥32 面值但期望成本更低），但换来的是一笔新的现金订单，边际毛利为正；
- **工程上比 Codex 原始方案更小**：共用额度金版的归因层，且不需要 Codex 提议的 8 张表——只新增 3 张表（见 §5）。

## 1. 与额度金版的差异

| 维度 | 额度金版（主推） | 复购券版（本稿） |
|---|---|---|
| 奖励资产 | `user_subscriptions.amount_total` 增量 | 用户绑定的订单抵扣券（`apiduo_invite_rewards.asset='coupon'`） |
| 何时入账 | 14 天冻结后用户领取/下次购买自动并入 | 14 天冻结后**自动发放到账**（无需领取） |
| 成本形态 | 履约成本（面值 × 采购成本率 × 消耗率） | 收入让利（面值 × 核销率），核销时确认 |
| 拉动 | 使用/留存（多用一点） | **复购/升档**（下一次现金购买） |
| 是否影响下单金额 | 否（不碰支付链路） | **是**（只改官方支付下单的 `order.Money`，回调校验逻辑不变） |
| 有效期 | 无订阅时挂起 180 天 | 发券后 75 天 |
| P0 人日 | 7–10 | 9–13（归因层复用后；见 §9） |

两者共用：独立 8 位邀请码、匿名 touch Cookie、登录显式确认、老客按全历史订单/订阅判定、首购槽 CAS、官方支付宝/微信实付门槛、7 天有效净消耗、14 天冻结、`invalidate/delete` 冲销钩子、3 张新表 + `options` + `audit_logs`。

## 2. 归因与绑定（与额度金版完全一致，摘要）

1. **码**：每用户一个独立 8 位邀请码（`apiduo_invite_codes`），与 4 位 `aff_code`、partner `ref` 互不写入。
2. **链接**：`https://tokenplan.apiduo.cn/?invite=CODE`（及 `/console?tab=plans&invite=CODE`）、主站 `/coding-plan?invite=CODE`；只认顶层、只识别 `invite`。
3. **touch**：匿名 `POST /api/apiduo/coding-plan/invite/touch`，校验码有效 → 设 HMAC 签名 Cookie（`code|exp`，30 天，HttpOnly/Secure/SameSite=Lax/Path=/，首触不覆盖），**无 touches 表**。
4. **bind**：登录后显式确认；事务内锁买家 `users` 行并校验：码 active、邀请人 `status=1`、`inviter != invitee`、买家无已有 binding、买家**无任何历史成功 Coding 订单**（`subscription_orders.status='success'`，含已退款/已作废）、**无任何历史订阅**（`user_subscriptions`，含过期与 `admin` 赠送）、无 partner 归因（预留）。同码重放幂等；已绑他人 409；**不可改绑**。
5. **不强制邀请**：无邀请码可直接按原价买；价格不因邀请变化；不做隐藏 SKU。
6. **允许跳过**：确认只是一次显式动作，拒绝后清票据；未绑先买则永不补绑。

## 3. 奖励规则（P0）

### 3.1 面额表（按首购 SKU 固定，存 `face_fen`，不随之后改价变化）

| 被邀请人首购 SKU | 首购实付 P | 邀请人得 | 被邀请人得 | 双边面值 | 占首购实收（满核销） |
|---|---:|---:|---:|---:|---:|
| Lite ¥9.90 | 9.90 | — | — | ¥0 | 0% |
| Starter 首月特价 ¥59 | 59 | ¥3 | ¥3 | ¥6 | 10.2% |
| Starter 原价 ¥100（若上架） | 100 | ¥3 | ¥3 | ¥6 | 6.0% |
| Pro ¥160 | 160 | ¥8 | ¥8 | ¥16 | 10.0% |
| Max ¥500 | 500 | ¥8（P1 开放） | ¥8（P1 开放） | ¥16 | 3.2% |
| Team ¥1000 | 1000 | ¥8（P1 开放） | ¥8（P1 开放） | ¥16 | 1.6% |
| Ultra ¥2000 | 2000 | —（毛利验证前关闭） | — | ¥0 | 0% |

- 面额按 `plan_id` 配置（`coupon_face_fen_by_plan`），不按标题或价格阈值猜；**Ultra 关闭**：面值/售价 7.5 倍，k=15% 满额已 −¥250，不允许再叠加让利。
- 单边面额 ≤ ¥8；`face_fen` 与 `paid_fen`、规则版本一起固化在券行，后续调参只影响新首购。
- 被邀请人用余额/兑换码/管理员赠送买的首单：**不发券、但占首购槽**（`first_order_id` CAS），防止「先余额试用→再现金刷券」。
- Lite 不参与（双边 ¥1 以内的券没有感知，反而增加运营复杂度）；Ultra 不参与。

### 3.2 券的使用范围（P0 收紧，P1 可放开）

| 规则 | P0 默认 | 理由 |
|---|---|---|
| 适用于哪些套餐 | 仅 **Pro**（`eligible_plan_ids=[Pro]`，按 `plan_id` 配置） | 飞轮是 Starter→Pro 升级、Pro 续购；固定一个 SKU 才能让抵扣计算、展示与限额最简单 |
| 适用价格 | 正常价订单（`CodingPlanCNYCharge` 为原价时） | 不与 Starter 首月特价、任何未来促销叠加（促销另立 SKU，本身就是独立 plan） |
| 支付方式 | 仅官方支付宝 / 微信直连 | 与发券门槛同渠道；余额/易支付/Stripe/Creem/Waffo 不可用券（P1 再逐渠道验收） |
| 每单张数 | 1 张 | 不叠券 |
| 抵扣方式 | 固定面额直接减，`payable = 原价 − face_fen`；要求 `原价 > face_fen`（否则不可用） | 不做百分比；应付金额服务端计算 |
| 有效期 | 自发放起 **75 天** | Pro 月订 30 天 + 限购只数生效订阅（`model/subscription.go:562-575`）：Pro 首购者要等当前 Pro 到期（约 30 天）才能续购用券，75 天留出 45 天缓冲；Starter 首购者可立即升 Pro 用券 |
| 能否提现/转赠/兑钱包 | 否 | 只能抵订单 |
| 订单退款 | 券不退（该单的抵扣作废）；若首购单退款 → 关联未用券作废、已用券记负向追偿 | 与额度金版同一套冲销逻辑 |

### 3.3 何时发、发给谁

- **触发**：被邀请人第一笔成功的外部实付 Coding 订单（官方支付宝/微信），且该订阅在 7 天内存在**最终净消耗 > 0** 的有效调用（按 `coding_plan_reservations` 该 `user_subscription_id` 的 `settled_quota` 聚合 > 0；异步任务后续退款回冲后净额为准）。
- **冻结**：订单完成起 14 天；期间退款/作废/取消 → 取消发放。
- **发放**：冻结到期且未触发风控 → 自动生成两张 `available` 券（邀请人一张、被邀请人一张，各自绑定 `beneficiary_user_id`），不需要「领取」按钮；过期未用自动 `expired`。
- **邀请人资格**：邀请人自身须有至少一笔外部实付成功 Coding 订单（首次发券时校验一次，后续保持）。
- **上限**：邀请人滚动 30 天最多获得 **3 张**、面值合计 ≤ **¥24**；超过上限时被邀请人侧券照发，邀请人侧不再发（留 `void/reason=month_cap` 记录）；单笔每边 ≤ ¥8；全站日帽（发券面值，默认 ¥800）+ 全站月度发券面值 ≤ 当月外部订阅实收 **10%**（触线停发新券、已发照常可用）。
- **复购本身不重复产生邀请奖励**：只有被邀请人首购触发；被邀请人后续续费/升档不触发。

## 4. 经济性（成本口径与示例）

**口径**：券是**收入让利**，不是履约成本。核销时 `成本 = face_fen`（直接减少该单实收）；未核销过期 = 0 成本。另设 `k` = 每 ¥1 额度面值的上游采购成本（满额口径，假设 10%/15%），`ρ` = 核销率（假设 60%/80%/100%）。单笔贡献毛利 = 售价 − 额度面值×k − 已核销券面值（暂不扣支付手续费）。

**首购单笔（k=10% / k=15%，含券全部核销的最坏口径）**

| 首购 SKU | 售价 | 双边券面值 | 基础毛利 k=10% | ρ=60% | ρ=100%（最坏） | 基础毛利 k=15% | ρ=60% | ρ=100%（最坏） |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Lite | ¥9.9 | — | ¥7.9 | — | — | ¥6.9 | — | — |
| Starter ¥59 | ¥59 | ¥6 | ¥37 | ¥33.4（56.6%） | ¥31（52.5%） | ¥26 | ¥22.4（38.0%） | ¥20（33.9%） |
| Pro ¥160 | ¥160 | ¥16 | ¥120 | ¥110.4（69.0%） | ¥104（65.0%） | ¥100 | ¥90.4（56.5%） | ¥84（52.5%） |
| Max ¥500（P1） | ¥500 | ¥16 | ¥300 | ¥290.4（58.1%） | ¥284（56.8%） | ¥200 | ¥190.4（38.1%） | ¥184（36.8%） |
| Team ¥1000（P1） | ¥1000 | ¥16 | ¥500 | ¥490.4（49.0%） | ¥484（48.4%） | ¥250 | ¥240.4（24.0%） | ¥234（23.4%） |

> 注：ρ=60% 意味着发出的双边券只有 60% 最终被用于下一笔 Pro 订单；剩余 40% 过期作废 → 成本为 0。上表「首购单」的剩余毛利未计入核销券带来的下一笔 Pro 订单收入，因此是最保守口径。

**Codex 原例复算（现有 Pro 用户甲邀请乙买 Starter ¥59、丙买 Pro ¥160）**

| 项目 | 乙（Starter ¥59） | 丙（Pro ¥160） | 合计 |
|---|---:|---:|---:|
| 首购实收 | 59 | 160 | 219 |
| 发给甲的券 | 3 | 8 | 11 |
| 发给乙/丙的券 | 3 | 8 | 11 |
| 双边券面值 | 6 | 16 | 22（占实收 10.05%） |
| k=10% 基础成本（220+400）×10% | 22 | 40 | 62 |
| ρ=100% 贡献毛利 | 31 | 104 | **135（61.6%）** |
| ρ=60% 预期成本 ¥13.2，贡献毛利 | — | — | **143.8（65.7%）** |
| k=15% ρ=100% 贡献毛利 | 20 | 84 | **104（47.5%）** |

**月帽示例**：邀请人 30 天内带来 3 个 Pro 首购 → 得 3 张 ¥8 券（面值 ¥24，正好触顶；第 4 个 Pro 首购只发被邀请人侧 ¥8，邀请人侧 `void`）。全站月度 10% 预算在 Pro 占主时对应「每 ¥160 实收最多发 ¥16 券」——即正常水平，触线通常只会由异常批量触发。

**敏感度/风险点**：`ρ` 越接近 100%，券越接近「给老客的续费折扣」；这正是本方案的目的（拉动续费/升级），但若 60 天增量贡献毛利不为正，说明只是把本来会复购的订单打折了 → 必须靠 holdout 对照判断（§10）。

## 5. 数据模型与「能不能复用已有表」

### 5.1 结论

**只新增 3 张表**（与额度金版同一套）：`apiduo_invite_codes`、`apiduo_invite_bindings`、`apiduo_invite_rewards`（券就是 `asset='coupon'` 的 rewards 行）。Codex 原提案的 8 张表中其余 5 张可省；不需要 `coupons`、`coupon_uses` 两张单独表；`options`、`audit_logs`、`subscription_orders`、`user_subscriptions`、`coding_plan_reservations` 直接复用。

### 5.2 逐项核对：现有表能不能用

| 需求 | 候选现有表/列 | 能否复用 | 结论 |
|---|---|---|---|
| 邀请码 | `users.aff_code` | 不推荐 | ① 4 位 62 进制 ≈ 1.48e7 可枚举（`common/str.go:34-39`），且 `model/user.go:682,746` 生成无碰撞重试；② 是钱包 `aff` 系统的码：`/sign-up?aff=` 一填就自动写 `inviter_id` 并可能触发 `QuotaForInviter`（`model/user.go:720-730`），与「显式确认」冲突；③ 无启停/活动字段。复用会让新邀请被旧注册流程绕过资格校验 |
| 绑定关系 | `users.inviter_id` | 否 | ① 与 `aff` 同一列，只是「注册时填过 aff 码」，无法区分来源、无确认时间、无 `first_order_id` CAS；② 历史上任何用过 `?aff=` 注册的用户会被自动视为已绑定，直接污染归因；③ 无唯一约束（单列而已），不能防并发争绑与改绑 |
| 奖励/券实体 | `redemptions` | 否 | 它是**钱包 quota 兑换码**：`Redeem` 固定走 `creditTopUpQuota` 加钱包额度（`model/redemption.go:136-186`）、码是 bearer（认码不认人，`key` 明文出现在管理列表）、`Insert/Update` 强制 `quota>0`、上游文件零 APIDUO 标记。券是**用户绑定 + 只抵订单 + 可预占/释放/过期/冲销**的状态机，复用要在 `model/redemption.go`、`controller/redemption.go`、`controller/user.go`、`model/option.go` 等上游钱路径加 6 处以上 `kind` 守卫（与 CDK 设计 §11 同款风险），漏一处就是「用户把券当兑换码在钱包页兑掉/被清理任务删掉/被管理员改回 enabled」 |
| 券预占/核销/回冲明细 | `subscription_orders` | 部分复用 | 订单表已有 `trade_no/money/status/payment_provider/plan_snapshot`，足够做证据与关联；但**订单表是「已下单」语义，不能承载「券状态」**（available/reserved/expired），也不能防并发重复用券。→ 券状态放在 rewards 行，`applied_order_id` 指回订单即可 |
| Codex `coupon_uses` 表 | —— | 可省 | 一券一订单：`reserved_order_id/reserved_until/applied_order_id/applied_at` 直接放在券行上；状态迁移历史写 `audit_logs`（管理动作）与奖励行的 `reason`/时间戳即可；将来财务要复式账再加 entries 表 |
| Codex `coupons` 表 | —— | 可省 | 券即 `apiduo_invite_rewards` 里 `asset='coupon', kind='grant'` 的行；`clawback` 是 `kind='clawback'` 的负行（`face_fen` 为负），同一张表既有存量也有流水 |
| Codex `apiduo_invite_first_purchases` | —— | 可省 | 「是否曾成功购买」直接查 `subscription_orders`（success 订单永久保留，删订阅/作废不删订单）+ `user_subscriptions`（含 `admin` 赠送）；首购占位用 `bindings.first_order_id` 的 CAS 0→id，二者等价且无第二事实源 |
| Codex `apiduo_invite_orders` | —— | 可省 | 订单事实在 `subscription_orders`（有 `plan_snapshot` 原价、`money` 实付、`trade_no`）；奖励行存 `source_order_id/source_trade_no/plan_id/paid_fen/face_fen` 即可对账，不复制一份订单 |
| Codex `apiduo_invite_touches` | —— | 可省 | 候选票据用 HMAC 签名 Cookie（`code|exp`）无状态校验，不存库；30 天自动失效、首触不覆盖由前端 Cookie 存在性决定 |
| Codex `apiduo_invite_entries` / `events` | —— | P0 可省 | `rewards` 行状态 + `kind=clawback` 负行已满足守恒；`events` 只用于「回调/查单重放去重」，而订单表 `status` + `trade_no` 唯一 + 奖励行 `unique(kind, source_order_id, party)` 已去重。财务要做复式分录时再加 |
| 活动配置 | `options` | **复用** | `coding_plan_setting.invite_referral` JSON（与额度金版同一个键，`reward_asset: "coupon"` 切换） |
| 管理审计 | `audit_logs`（`recordManageAudit`） | **复用** | 建码/停用/发券/作废/导出 |
| 首购/激活/冲销事实 | `subscription_orders`、`user_subscriptions`、`coding_plan_reservations` | **复用** | 资格、7 天有效调用（`settled_quota` 聚合）、作废/删除钩子 |

### 5.3 三张新表（与额度金版共用）

| 表 | 字段（新增/变动） | 不变量 |
|---|---|---|
| `apiduo_invite_codes` | `user_id` 唯一、`code` 唯一、`status`、`campaign`、时间戳 | 码全局唯一、规范化大写、永不转让 |
| `apiduo_invite_bindings` | `invitee_user_id` 唯一、`inviter_user_id`、`code`、`status`、`bound_at`、`bound_source`、`first_order_id`（CAS）、`first_order_trade_no`、`first_subscription_id`、`first_paid_fen`、`first_provider`、`first_order_at` | 一人一行；`first_order_id` 只写一次；无改绑 |
| `apiduo_invite_rewards` | 通用：`inviter_user_id`、`invitee_user_id`、`beneficiary_user_id`（券的主人）、`binding_id`、`party`(inviter/invitee)、`kind`(grant/clawback)、`asset`(coupon / coding_quota)、`source_order_id`、`source_trade_no`、`source_subscription_id`、`plan_id`、`paid_fen`、`rate_bp`、`quota`（额度金用，有符号）、`face_fen`（券面额，分，有符号）、`eligible_plan_ids`（券适用套餐 JSON）、`status`(pending/available/reserved/applied/void/expired/clawed)、`vest_at`、`expires_at`、`reserved_order_id`、`reserved_until`、`applied_order_id`、`applied_at`、`reason`、时间戳 | `UNIQUE(kind, source_order_id, party)`；券 `face_fen` 正数、追偿负数；`reserved_order_id` 唯一（一张订单不占两张券）；`Σgrant + Σclawback` 守恒 |

**券状态机**：`pending`（冻结期）→ `available`（到账，`expires_at`）→ `reserved`（下单锁券，`reserved_order_id`）→ `applied`（支付成功）；旁路：`void`（退款/作废/月帽/风控）、`expired`（过期）；`applied` 后作废 → 追加 `kind='clawback'` 负行（不扣已有订阅）。

## 6. 下单与核销流程

```
1) 报价（服务端算钱，前端只展示）
   GET  /api/apiduo/coding-plan/invite/coupons?plan_id=7
        → 当前可用券（face_fen、expires_at、eligible），以及
   POST /api/apiduo/coding-plan/invite/quote {plan_id}
        → { list_fen, discount_fen, payable_fen, coupon_id? }

2) 下单（官方支付宝/微信分支）
   请求体在原 SubscriptionEpayPayRequest 上加可选 coupon_id
   ─ 校验（与现有下单同一事务外）：plan enabled/合规/开售/限购/CodingPlanCNYCharge 原价
   ─ 事务内：
       lockForUpdate 计划行（沿用 InsertWithPlanSnapshot 的删除竞态保护）
       lockForUpdate 券行 → 校验 beneficiary==userId、status=='available'、
            expires_at>now、plan∈eligible_plan_ids、原价>face_fen
       discount = face_fen；payable = 原价 − discount（分整数）
       order.Money = payable（元，两位小数）；order.PlanSnapshot = 原计划（price_amount 仍是原价）
       写 order + 券行 status='reserved', reserved_order_id=tradeNo,
            reserved_until = now + reservation_ttl（默认 30 分钟，惰性复查用）
   ─ 调 gateway：金额传 payable；支付成功回调与现有相同——
     CompleteOfficialSubscriptionOrder 只比 paidMoney 与 order.Money（已是应付额），逻辑不变

3) 支付成功：CompleteSubscriptionOrder 尾钩子 markCouponAppliedTx(tx, order)
     → 若存在 reserved_order_id==order.trade_no 的券：status='applied', applied_order_id=order.Id, applied_at=now
     → 本单仍是「被邀请人首购」判定来源：source_order_id 写的是原始实付额 paid_fen，
        券抵扣不影响首购奖励面额（面额按 SKU 固定，不按折后价重算）

4) 失败/放弃：
   - 支付初始化失败 → ExpireSubscriptionOrder 钩子 releaseCouponTx：
       reserved 且订单已过期 → 回到 available（未过期）或 expired（已过期），清 reserved 字段
   - 用户放弃不支付 → 对应订单 pending：券保持 reserved；
       由对账/惰性复查（quote 或下单时发现 reserved 且 reserved_until<now）：
       用现有官方查单 QueryAndSettleOfficialSubscriptionOrder 判定：
         paid → applied；closed → 释放；仍未关闭 → 延长 reserved_until（不释放，防双重抵扣）
   - 任何情况下都不「先释放再让旧单可支付」：释放只在网关确认关闭/过期后发生

5) 退款/作废/删除：
   首购单被 AdminInvalidate/DeleteUserSubscription 或退款：
     - 关联的 pending/available 券 → void
     - reserved 券 → 若其预占订单未支付：作废旧单释放；已支付则按已用走追偿
     - applied 券 → 追加 clawback 负行（先抵未来发券，不扣订阅）
   用券订单被作废：该单抵扣不退回；若该单本身是某人的首购（不可能，首购不发券）不适用
```

- **不改 `CodingPlanCNYCharge`**：它继续返回页面展示的原价；券折扣只在下单时从 `payable` 减，避免影响余额购买/价格快照/其他渠道。
- **不改 6 条支付链路的回调校验**：`CompleteOfficialSubscriptionOrder` 校验 `paidMoney == order.Money` 天然适配折后应付额；`order.PlanSnapshot` 留原价，报表可还原折扣。
- **余额/易支付/Stripe/Creem/Waffo 不参与 P0**：`coupon_id` 非空且走非官方渠道时直接报错「优惠券仅支持支付宝或微信支付」，不静默按原价扣款。
- **幂等/并发**：券行行锁 + `reserved_order_id` 唯一 + `applied_order_id` 唯一；同一张券并发两次下单只有一次能锁到 `available`；回调重放 `markCouponAppliedTx` 幂等；SQLite 无 `FOR UPDATE` 靠写事务冲突重跑。
- **锁序**：计划行 → 券行 → 订单（新建）与既有「订单 → 用户」不交叉；`CompleteSubscriptionOrder` 的钩子按订单行锁后只更新券行（`reserved_order_id == trade_no`），不在回调事务里锁别的用户行。

## 7. 防作弊与对抗审查

| # | 场景 | 后果 | 对策 |
|---|---|---|---|
| 1 | 自邀/小号刷券 | 每单薅 ¥6–16 券自用 | `inviter != invitee`；被邀请人无任何历史成功订单/订阅；同设备/同支付聚类复核；月帽 3 张/¥24 |
| 2 | 券→现金？ | 无 | 券只能抵 Pro 订单，不可提现/转赠/兑钱包；不能与余额支付同单 |
| 3 | 用券买 Pro 后立刻退款 | 拿走折扣 | `applied` 后作废订阅 → clawback 负行；退款后该券不退回；订单退款不回退券 |
| 4 | 首购单退款/管理员作废 | 券已发还在 | 冻结 14 天内 void；到期后已发券：未用 void、已用 clawback |
| 5 | 先用余额买 Lite/Starter 再用小号 | 洗新客 | 余额首单不发券但占首购槽；历史成功订单/订阅即永久不合格（含 `admin` 赠送、过期、作废） |
| 6 | 两张单同时用同一张券 | 双重抵扣 | 下单事务内行锁 + `status='available'` CAS + `reserved_order_id` 唯一 |
| 7 | 释放预占后旧单还能支付 | 同一券抵两次 | 只在网关确认 closed/超时且主动查单确认未支付后释放；不释放则旧单可支付仍只抵一次；释放后旧单状态已是 expired，回调会被 `CompleteOfficialSubscriptionOrder` 的 pending 校验拒绝（已付款走支付差错人工处理） |
| 8 | 券被复制/猜测 | 无 | 券是登录态下服务端行（`coupon_id`），不暴露 bearer 码；不可枚举 |
| 9 | 用户放券不用、等 Pro 涨价 | 正常套利 | 面额固定 ¥8；Pro 涨价后仍只减 ¥8；75 天过期 |
| 10 | Starter 首月特价 + 券叠加 | 折上折 | Starter 特价券仅在 Pro 可用；若未来想给「Starter 首月可用」需要新规则，P0 不做 |
| 11 | 限购冲突 | 券用不了 | Pro 首购者需等 Pro 到期（30 天）后新购，75 天有效期覆盖；券不新建订阅、不改 `end_time` |
| 12 | 老客抢绑 | 归因错 | 仅确认时绑定 + 全历史订单/订阅校验；绑定前历史订单已完成则 bind 拒 |
| 13 | 余额/兑换码/管理员赠送订单发券 | 免费循环 | 仅 `provider ∈ {alipay, wxpay}` 且 `method != balance`；其余只占首购槽 |
| 14 | 反复注册刷月帽外 | 预算击穿 | 首购必须外部实付；全站月度发券面额 ≤ 当月外部实收 10% + 日帽；`allow_inviter_ids` 灰度、影子账 2 周 |
| 15 | 内部人改 `face_fen`/`status` | 无声发券 | 管理动作全审计；`face_fen` 固化在券行；对账 `Σ applied face_fen ≤ 月度上限` 与订单 `Money = 原价 − face` 可逐单还原 |
| 16 | 与额度金/Partner 同单双奖 | 成本叠加 | 归因层只按 `campaign.reward_asset` 发一种资产；同订单唯一 `(kind, source_order_id, party)`；partner 优先预留 |
| 17 | 旧 `aff` 钱包奖励同时生效 | 双计 | 不写 `aff_*`；上线前核对 `QuotaForInviter/QuotaForInvitee=0`，非 0 告警 |

## 8. 接口与前端

| 方法/路径 | 鉴权 / PAT | 说明 |
|---|---|---|
| `POST /api/apiduo/coding-plan/invite/touch` | 匿名 + 限流 | 同额度金版 |
| `GET /api/apiduo/coding-plan/invite/self` | UserAuth `wallet:read` | 我的码/绑定/统计/券列表 |
| `POST /api/apiduo/coding-plan/invite/bind` | session only | 显式确认绑定 |
| `GET /api/apiduo/coding-plan/invite/coupons?plan_id=` | UserAuth `wallet:read` | 可用券与面额 |
| `POST /api/apiduo/coding-plan/invite/quote` | UserAuth `wallet:read` | 服务端算 `{list_fen, discount_fen, payable_fen}` |
| `POST /api/subscription/epay/pay`（既有） | UserAuth `wallet:write` | 请求体加可选 `coupon_id`；仅官方支付宝/微信分支接受 |
| 管理 `GET/PUT /api/apiduo/admin/coding/invite/settings` | AdminAuth（PUT root）`billing:read/write` | 面额表、适用 Pro、有效期、帽值、开关 |
| 管理 `GET /api/apiduo/admin/coding/invite/rewards`、`POST .../:id/void` | `billing:read/write` | 对账、作废、人工补发 |

前端（不新增顶级路由，不改 `CODING_SURFACE_ALLOWED_EXACT`）：
- 落地页 `coding-plan-landing.tsx`：捕获 `?invite=` → touch → 清 URL，Hero 下一行「好友邀请你：首购后双方各得复购券」；
- 控制台概览新增 `CodingPlanInviteCard`：邀请链接/复制、绑定确认弹窗、进度、我的复购券（面额、可用于 Pro、到期日、状态）；券列表在点击「复购/升级」时自动带入；
- 购买弹窗 `coding-plan-purchase-dialog.tsx`：仅当目标 SKU ∈ eligible 且选择支付宝/微信时展示「使用复购券 −¥8」，实时显示折后应付与「券后实付 ¥152」；余额支付/易支付时隐藏并提示不可用；服务端仍二次校验；
- 管理端：`coding-plan-settings-section.tsx` 加「邀请返利·复购券」块；
- 文案 7 语种进 `web/src/i18n/apiduo/*.json`（含「优惠券仅支持支付宝或微信支付」「该券不适用于当前套餐」）。

## 9. 开关、分期与工作量

**开关**（`coding_plan_setting.invite_referral` 的 `reward_asset` 切到 `coupon` 时生效）：`enabled=false`、`shadow=true`（只记 pending 不发券）、`coupon_face_fen_by_plan`、`eligible_plan_ids`、`coupon_valid_days=75`、`inviter_30d_max_coupons=3`、`inviter_30d_max_face_fen=2400`、`monthly_budget_bp=1000`、`daily_global_face_cap_fen=80000`、`providers=["alipay","wxpay"]`、`allow_inviter_ids=[]`。

| 阶段 | 内容 | 估算 |
|---|---|---|
| **P0** | 归因层（与额度金版同一套 3 表）+ 券发放（复用冻结/激活/冲销）+ 官方下单折后金额 + quote/coupons/selector + 管理块 | **9–13 人日**（归因层 4–5 + 券逻辑 2 + 官方下单改造与释放 1.5 + 前端 1.5–2 + 测试 1–1.5） |
| **P1** | Max/Team 面额开放、Epay/Stripe 等逐渠道验收（先补实收/退款核验）、Pro 之外可配 SKU、邀请人月阶梯加发、复购命中统计 | +4–6 |
| **P2** | 券包/组合（比如「升档券」面额随档位变化）、与 Partner 现金佣金的同单互斥落地、复购券+额度金双资产 campaign 分流实验 | 按数据 |

**与额度金版互斥**：`reward_asset` 是单选（`coding_quota` 或 `coupon`），同一 campaign 只发一种；两版共用 `apiduo_invite_*` 三表与全部钩子，实现时先做哪一版都能低成本切到另一版。

## 10. 指标与停投线

- 北极星：每 100 名有资格用户 60 天内**增量贡献毛利**（实验组 − 对照组，扣券核销成本、退款回冲）。
- 漏斗：`?invite=` 曝光 → touch → 确认绑定 → 首购外部实付 → 7 天激活 → 发券 → **券核销（Pro 订单）**；重点看 **Starter 首购→75 天内升 Pro 比例**、**Pro 首购→75 天内续购比例**（vs 无券 holdout）。
- 经济：发券面值 / 核销面值 / 过期未用（breakage）/ 单笔成本 / 月帽与日帽触达 / 退款率 / 聚类占比。
- **骗人的指标**：券核销率（本来就会复购的人用了券也会很好看）、分享数、邀请注册数（不发券也要看只是绑定）、首购 GMV 的「归因占比」（自然流量被重归因）→ 必须有 5–10% holdout 才能说增量。
- 停/调线（连续 2 个检查点或触发即停 `enabled=false` 新发券，已发可正常用）：
  1. 月度发券面值 > 当月外部订阅实收 10%，或触发日帽；
  2. 60 天增量贡献毛利 ≤ 0（连续两批成熟用户）；
  3. 用券订单退款率 > 自然 2 倍；或首购单退款率 > 3%；
  4. 券核销率 < 10%（发出去没人用）或 > 90% 且复购率无改善（纯折扣替代）；
  5. 同设备/同支付聚类 > 3%、Top1 邀请人占发券 > 25%，或对账差 ≠ 0。

## 11. 待拍板（复购券特有；归因/资格沿用额度金版 §13 的 1、3、7）

| # | 参数 | 推荐默认 | 理由 |
|---|---|---|---|
| 1 | 券面额表 | Starter 首购双边 ¥3、Pro 首购双边 ¥8；Max/Team P1 才开 ¥8；Lite 不参与；Ultra 关闭 | 占首购实收 10.2%/10.0%；与 Codex 一致；Ultra 毛利本身紧 |
| 2 | 券可用范围 | 仅 Pro、原价、官方支付宝/微信、一单一张、不叠任何优惠/余额/CDK/Partner | 把抵扣面控制在一个 SKU，影响最小；Starter 用户升级路径最顺 |
| 3 | 有效期 | 发券起 75 天 | Pro 首购者需等现订阅到期；Starter 可立即升 Pro |
| 4 | 发券节奏 | 7 天有效调用 + 14 天冻结后自动到账；不发「领取」按钮 | 防买而不用；自动到账体验更好 |
| 5 | 上限 | 单边 ≤¥8；邀请人滚动 30 天 ≤3 张且面值 ≤¥24；全站月度面值 ≤ 当月外部实收 10%、日帽 ¥800 面值 | 与 Codex 月帽一致，补全站帽防批量 |
| 6 | 与额度金版的取舍 | 先上额度金版（P0），复购券版作为第二 campaign 灰度对照；两版共用归因层与 3 张表，`reward_asset` 单选 | 额度金不碰支付金额、成本更低；券更拉复购，需要 holdout 才知道谁更优；也可先上券（决策见下） |
| 7 | 折后退款/作废 | 券不退；首购单退款 → 未用券 void、已用券 clawback 负行；不扣已有订阅 | 与额度金版一致 |

## 12. 验收矩阵

- 下单：Pro 原价 ¥160、券 ¥8 → `quote` 返回 `payable_fen=15200`；订单 `Money=152.00`，`PlanSnapshot.price_amount=160`；官方支付请求金额 152.00；回调 `CompleteOfficialSubscriptionOrder` 以 152.00 成功；同单重放不重复更新券。
- 并发/幂等：同券并发两次下单只一单成功并占券；`reserved` 期间再次 quote 不含该券；支付成功重放 `applied` 不变更；支付初始化失败/订单过期 → 券回 `available`（未过期时）。
- 资格：余额首购（`provider=balance`）不发券且占首购槽；管理员赠送/未来 CDK 首购不发券；已有成功订单/订阅的用户 bind 被拒；未绑定购买无券且不补绑；Ultra 首购不发券；Lite 首购不发券。
- 激活/冻结：7 天 0 消耗不发券；冻结期内 invalidate/delete → pending 券 void；到期后发券；邀请人滚动 30 天第 4 张 `void(month_cap)`，被邀请人侧照发。
- 券使用边界：Starter 特价不可用券；余额支付/易支付带 `coupon_id` 返回明确错误；非 eligible 套餐不可用；过期券不可用；`payable < 0.01` 拒绝；券不可跨用户（beneficiary 校验）。
- 冲销：用券订单作废 → 追加 clawback 负行且不扣已有订阅；首购单用券、首购单作废 → 关联未用券 void、已用券 clawback。
- 复用边界：`redemptions` 表不出现券行（钱包兑换码行为零变化，既有 `model/redemption_test.go`、`controller/redemption_batch_test.go` 全绿）；`users.aff_*`/`inviter_id` 零写入；`model/subscription.go` 的官方回调金额校验测试全绿；`QuotaForInviter/QuotaForInvitee` 保持 0 告警。
- 三库：SQLite/MySQL/PostgreSQL 各跑并发下单/锁券/过期释放；前端 typecheck、vitest、i18n 七语种断言。
