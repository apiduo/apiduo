# Token Plan 邀请制返利设计（三方方案融合）

> 状态：待拍板 ｜ 日期：2026-12-18 ｜ 本文只定方案，不含实现
> 参与：主调度（增长产品组 3 套）、架构对抗组（3 套）、Codex（4 套），共 10 套方案，取长补短融合为 1 套分阶段方案。

## 0. 结论

**做「账号级邀请中心 + Coding 订阅额度金为主资产 + 窗口重置为辅 + 优惠券/成团/现金返佣放后」，不做强制邀请准入。**

一句话规则（可以直接给用户看）：

> 邀请好友购买 Token Plan，双方各得一份「额度金」：好友首单实付后 14 天、期间有过有效调用，即可领取，直接并入你的 Coding 订阅额度（不可提现、不可充值、不可买余额）。

三条底线，也是三方共识：

1. **不把奖励发成钱包 quota / 余额 / 现金**：否则返利 → 余额 1:1 买订阅 → 再邀新号，形成可循环放大的补贴漏洞，且与充值/兑换码/签到混在一个 `users.quota` 里无法证明来源（`model/subscription.go:852-863`、`model/topup.go:103-131`）。
2. **不用现有 `aff` 体系承载付费邀请**：4 位码可枚举（`62^4`，`common/str.go:34-39`、`model/user.go:682,746`），注册即奖（`model/user.go:701-731`），而且给的是钱包额度与 `aff_quota`，与 Coding 订阅额度不通（`model/user.go:572-622`）。新体系独立码表、独立表，`aff` 保持原样且默认全 0（`common/constants.go:139-141`）。
3. **不用「直接加订阅天数 / 新建赠送订阅」做主奖励**：`max_purchase_per_user` 只数同 `plan_id` 生效未过期订阅（`model/subscription.go:477-490, 562-575`），新建必被限购拒或白占一个名额；改 `end_time` 又可能跨 `next_reset_time` 边界，触发**多送一整期月额度**（`model/subscription.go:408-446, 1428-1461`），且月额度已用完时加天数无价值。改为只加 `amount_total`（Agent2 主推的「Coding 额度金」）。

## 1. 三方言速览与融合裁决

### 1.1 增长产品组（3 套）

| 方案 | 核心 | 资产 | 亮点 | 代价 |
|---|---|---|---|---|
| A 双向加赠天数 | 老客邀新客首购，双方各得同档 N 天 | 订阅天数（原地延展 / 独立加赠订阅） | 无现金、无钱包，简单直觉 | 高客单面值/售价 4–7.5 倍（Max/Team/Ultra 返天即亏）；限购与 reset 边界坑多 |
| B 邀请通行证·阶梯 | 新人礼自选（天数/重置）+ 老客月度阶梯 | 天数、窗口重置、券（P2） | 新人重、老客阶梯反复分享 | 阶梯可刷、通行证供给要控，人日 22–28 |
| C 三人搭子团 | 3 人各自首购，48h 成团全团加赠 + 团长额外 | 天数、重置 | 病毒最强、同事小圈子 | 小号成团、退款回冲复杂，人日 26–33 |

### 1.2 架构对抗组（3 套）

| 方案 | 核心 | 资产 | 亮点 | 代价 |
|---|---|---|---|---|
| A 轻量返余额 | 复用 `inviter_id`，首购实付返一次性 `redemptions` 码 → 钱包 | 钱包 quota | 复用最多 | 返利可被普通 API 消耗、可 1:1 买订阅、码即现金、最易套利 |
| **B Coding 专属额度金** | 独立邀请码 + 登录确认绑定；首笔官方人民币实付返 `amount_total` 增量 | Coding 额度金 | 不可提现、不可买订阅、窗口+到期约束、限购零冲突；6–8 人日 | 需要 4 处事务钩子与冲销账本 |
| C 达标阶梯 + 续期天数 | 首单 + 30 天内消耗 ≥20% 月额度才计有效邀请，阶梯发续期天数 | 天数/券 | 刷单无利可图 | reset guard 复杂、高客单面值非线性，9–14 人日，建议 P1 |

### 1.3 Codex（4 套）

| 方案 | 核心 | 资产 | 亮点 | 代价 |
|---|---|---|---|---|
| **A 双向复购券**（Codex 首选） | 首购 + 7 天有效调用 + 14 天冻结 → 双方各得下次 Pro 可用券 | 订单抵扣券 | 拉复购/升档、成本确定性高 | 要改下单应收金额与 6 条回调金额校验（`CodingPlanCNYCharge`、`order.Money`、`CompleteOfficialSubscriptionOrder`），侵入高 |
| B 邀请送窗口重置 | 短窗触顶时邀同行，双方各得 1 次重置 | 重置次数 | 复用 `GrantCodingPlanResets` 最充分 | 当前 Pro/Max/Team/Ultra 月额=周额、无独立短窗，重置价值≈0；只对 Lite/Starter 有感 |
| C 三人成团赠体验包 | 3 人成团各得 3 天独立体验套餐 | 独立赠送订阅 | 有明确额度上限、社群强 | 体验包会占用「用户当前订阅」与替代购买损失，16–23 人日 |
| D 认证推广者现金返佣 | 累计邀请达标 → 申请认证 → 10–20% 现金佣金 | 现金 | 高传播、Partner 已有设计 | 21–30 人日 + 对账/提现/追偿，财务成熟后再做 |

### 1.4 裁决（融合时采纳 / 暂缓）

| 议题 | 裁决 | 依据 |
|---|---|---|
| 主资产 | **Coding 订阅额度金**（只加 `amount_total`） | 成本硬上限、不可提现/买订阅/普通 API 消费、限购与 reset 零冲突；比「天数」便宜（Pro 双边 10% 面值 ¥32，而 +7 天双边面值 ¥186） |
| 辅助资产 | **窗口重置次数**（P1；仅 Lite/Starter 或阶梯小奖） | Pro 及以上重置无价值（周=月），Codex 方案 B 的直接结论 |
| 归因 | **独立 8 位邀请码 + 匿名 touch + 登录后显式确认**，允许「已有主站账号且从未买过 Coding」的人被邀请 | 汲取 Codex/Agent2：覆盖存量主站用户，比只限注册更强；不写 `users.inviter_id/aff_code` |
| 激活条件 | 首购外部实付 + **7 天内至少一次有效净消耗** + **14 天冻结** | Codex：没有使用就发奖会补贴「买而不用/冲首购」 |
| 复购券（Codex A） | 放 **P2**（或 P1.5 仅做 Starter→Pro 升档券） | 需改 6 条支付链路与回调金额校验，P0 不引入；额度金已能提升复购侧价值 |
| 三人成团 / 认证推广者 | **P2** | 先验证 1:1 邀请的「增量贡献毛利」，再做多边与现金 |
| 老客判定 | 查**全部历史成功订单 + 全部历史订阅**（含余额、作废、过期、管理员赠送） | Codex 坑 2、Agent2 §8：仅看 `purchased_count`/当前生效订阅会把老客当新客 |

## 2. 融合方案总览：Token Plan 邀请返利（P0 范围）

增长飞轮：
**付费老客在控制台/落地页复制邀请链接 → 好友（新客或从未买过 Coding 的存量账号）打开 `?invite=CODE` → 登录确认归属 → 正常价格购买（无强制邀请、无隐藏价）→ 7 天内有真实调用 → 14 天冻结后双方各领一份额度金 → 额度金自动并入当前/下次 Coding 订阅 → 用完额度、续费/升档 → 继续邀请。**

四段状态：

```
未绑定 → bound（买家唯一，不可改绑）
       → first_order_claimed（首笔合格外部实付，CAS 唯一）
       → pending（14 天冻结 + 7 天有效调用校验期）
       → vested（可领取；无生效订阅可挂起等待）
       → applied（已并入某条 Coding 订阅 amount_total）
       → void / expired / clawback（作废/过期/追偿）
```

## 3. 归因与绑定

1. **邀请码**：每个有资格用户一个 `apiduo_invite_codes.code`（8 位 Crockford/base32 随机，唯一键 + 碰撞重试 3 次，与 4 位 `aff_code` 完全不同空间）。默认码 + 可选社群码（P1），码不可转让。
2. **链接**：coding 门面 `https://tokenplan.apiduo.cn/?invite=CODE`（或 `/console?tab=plans&invite=CODE`）；full 门面 `https://<主站>/coding-plan?invite=CODE`。只认顶层页面、只捕获 `invite` 参数；**与 `aff` / partner `ref` 互不写入**。
3. **touch（匿名）**：`POST /api/apiduo/coding-plan/invite/touch`，校验码有效 → 设 `__Host-tp_inv` Cookie（HMAC(code|exp)，HttpOnly/Secure/SameSite=Lax/Path=/，30 天；首触不覆盖）。前端把它从 URL 清掉（参考现有 `__root.tsx:48-53` 的 `aff` 清理方式）。
4. **bind（登录后显式确认）**：
   - 候选可见：脱敏邀请人名、规则、奖励面值；
   - 确认时事务内锁买家 `users` 行，校验：码 active、邀请人 `status=1`、`inviter != invitee`、买家无已有 binding、**买家不存在任何成功 `subscription_orders`**、**买家不存在任何 `user_subscriptions`**（覆盖管理员赠送）、无 partner 归因（预留检查点）；
   - 同码重放幂等 200；已绑他人 409；**不可改绑**，管理员只能 `void`，被 void 不能重绑。
5. **老客可被邀请边界**：允许「有主站账号但从未买过 Coding」；只要历史成功订单/订阅存在（含余额、已退款、已作废、已过期、管理员赠送）即不符合。`bind` 锁买家行与 `CompleteSubscriptionOrder` / 余额购买事务串行：先完成则 bind 拒，先绑则订单计奖。
6. **不强制邀请**：无邀请码照常按原价购买；价格不因邀请变化，不做隐藏 SKU。

## 4. 奖励规则（P0）

### 4.1 奖励表（额度金，双边）

> 面值单位 = 当前 Coding Plan 展示币种 CNY 的「¥1 面值」= 500,000 quota（`total_amount` 同一量纲，见 `common/constants.go:26`、`model/apiduo_coding_plan_admission.go:1034-1038`）。仅当 `coding_plan_display_currency = CNY 且 rate=1` 时允许启用活动，否则配置校验直接拒绝（否则 ¥ 面额会与展示币种错位）。

| 被邀请人首购 SKU | 实付 P | 单边比例 | 单边面值（上限） | 双边总面值 | 成本率（满额 k=10% / 15%，双边÷售价） |
|---|---|---:|---:|---:|---:|
| Lite ¥9.9 | 9.90 | 5% | ¥0.50 | ¥1.00 | 0.10% / 0.15% |
| Starter 首月特价 ¥59 | 59 | 10% | ¥5.90 | ¥11.80 | 0.20% / 0.30% |
| Starter 原价 ¥100 | 100 | 10% | ¥10 | ¥20 | 0.20% / 0.30% |
| Pro ¥160 | 160 | 10% | ¥16 | ¥32 | 0.20% / 0.30% |
| Max ¥500 | 500 | 5% | ¥25（封顶） | ¥50 | 0.10% / 0.15% |
| Team ¥1000 | 1000 | 2% | ¥20（封顶） | ¥40 | 0.04% / 0.06% |
| Ultra ¥2000 | 2000 | **暂不参与** | — | — | Ultra 面值/售价 7.5 倍，毛利未复核前关闭 |

（成本率按「面值 × 采购成本率 k」计；若真实渠道成本率 15%，双边总成本仍 ≤ 实收 0.3%，因为额度金远小于「加赠天数」的面值。）
**单笔每边封顶 ¥30**；**月度（滚动 30 天）**：每个邀请人最多 5 个有效邀请、双边总面值 ≤ ¥150；**全站日帽**（默认 ¥1,000 面值，可配）+ **全站月度奖励 ≤ 当月外部实付 GmV 的 10%**（触线自动暂停新计提、只保留历史领取）。

### 4.2 什么订单算、什么时候发

- **只认**：`status=success` 且 `payment_provider ∈ {alipay, wxpay}`（P0 只开官方人民币直连；Epay/Stripe/Creem/Waffo 待补齐实收与退款核验后再逐个加入 `providers` 白名单）。
- **零奖励**：余额（`balance`）、管理员赠送（`admin`）、CDK/兑换码（`redemption`）、余额或赠额来源的订单；但**余额首单仍占用「首购槽」**（`first_order_id` CAS），防止「先余额试用 → 再刷邀请奖励」。
- **首购**：被邀请人**第一笔**成功的外部实付 Coding 订单，跨 SKU 永久认定（`(kind='grant', source_order_id)` 唯一 + `first_order_id` 只写一次）。
- **激活**：首购后 7 天内该订阅存在**最终净消耗 > 0** 的有效调用（按 `coding_plan_reservations` 该 `user_subscription_id` 已结算额度聚合 > 0，排除随后全额退款的订单）。
- **冻结**：自订单完成起 14 天；期间退款/作废/取消 → 取消 grant。
- **领取**：`POST /api/apiduo/coding-plan/invite/claim`（或用户下次下单时自动并入）：
  - 有生效中的 Coding 订阅 → 直接 `amount_total += face_quota`，记录 `applied_subscription_id`；
  - 无生效订阅 → 转 `vested`（**180 天有效**），下次任意支付方式首次购入 Coding 订阅时在 `CreateUserSubscriptionFromPlanTx` 尾部自动并入；
  - 过期 `expired`，不转钱包、不折现。
- **发奖对两边**：邀请人得一份、被邀请人得一份（各自独立 grant、独立状态、独立领取）；邀请人的 grant 要求其自身有外部实付历史（首次激活邀请资格时校验一次）。

### 4.3 不做的

- 不发现金、不提现、不转赠、不兑钱包、不抵扣余额购买；
- 不新建订阅、不改 `end_time`/`next_reset_time`、不动 `max_purchase_per_user` 计数；
- 不做「邀请专用价 / 隐藏 SKU」；不提供「预检码是否存在」接口；
- 不做多层返利（无上级邀请人的上级）。

## 5. 成本模型与示例

统一口径（与三份输入一致，明示为假设）：

- `P` 实付（¥）；`Q` 套餐月额度面值（¥）；`A` 单边奖励面值（¥）；`k` 每 ¥1 面值的上游采购成本（¥/¥，满额口径）；`u` 实际消耗率；`r` 奖励比例；`cap` 单笔封顶。
- `A = min(P × r, cap)`；**奖励期望成本 ≈ A × k × u_extra**（额度金边际消耗），满额上界 `A × k`。营销成本率 = 奖励成本 ÷ 实收 `P`。
- 运营口径另记「面值负债」`A`（发出去未用完的额度，随订阅到期自然消失）。

**单笔双边成本（按上表，满额 k=10%/15%）**

| 档位 | 实付 | 双边面值 | k=10% 成本 | k=15% 成本 | 成本率（k=15%，双边/实收） |
|---|---:|---:|---:|---:|---:|
| Lite | ¥9.9 | ¥1.00 | ¥0.10 | ¥0.15 | 1.5% |
| Starter 首月 | ¥59 | ¥11.80 | ¥1.18 | ¥1.77 | 3.0% |
| Pro | ¥160 | ¥32 | ¥3.20 | ¥4.80 | 3.0% |
| Max | ¥500 | ¥50 | ¥5.00 | ¥7.50 | 1.5% |
| Team | ¥1000 | ¥40 | ¥4.00 | ¥6.00 | 0.6% |

对比：Agent1 的「Pro 双边 +7/+7 天」面值约 ¥186、期望成本 ≈ ¥20.5（期望返利率 12.8%）；额度金方案双边面值 ¥32、期望成本约 ¥1.6–4.8（0.1%–3%）。**额度金把单笔获客补贴压到 1/5 以下，同时覆盖所有档位（含 Pro/Max/Team），这是融合后选它做主资产的财务根因。**

**月封顶示例（邀请人）**：5 个 Pro 首购 × 双边 ¥32 = ¥160 面值（其中邀请人自己拿 5×¥16=¥80），满额成本 ≤ ¥24（k=15%）。全站日帽 ¥1,000 面值 ≈ 31 个 Pro 首购的计提量，触顶自动停新计提。

**未消耗 / 过期**：额度金并入订阅后按订阅到期作废，无需单独折旧；未被领取/无订阅挂起 180 天到期 `expired`，不确认成本。

**成本敏感点**：
- `k`（真实渠道采购价）未知，必须上线前用 `model/channel_cost.go:10-61` / `model/apiduo_ops.go:602-643` 的真实单价按 SKU 重算；Ultra 在 `k=15%` 满额时结构性亏损（Codex 表：¥2000−¥2250=−¥250），所以 P0 关 Ultra。
- `u_extra`：额度金是在用户既有消耗基础上加量，边际消耗通常高于基础 `u`；用实验组对照（邀请用户 vs 非邀请）估算。

## 6. 防作弊与对抗审查

| # | 攻击 / 场景 | 后果 | 对策 |
|---|---|---|---|
| 1 | 自邀（同人小号） | 补贴自买 | `inviter != invitee`；买家属校验同一邮箱/OAuth 身份；同设备/同支付聚类 ≥3 → 挂起 |
| 2 | 老客开新号刷首购 | 双重补贴 | 被邀请人须无任何历史成功 Coding 订单与订阅（含过期/退款/作废/admin 赠送） |
| 3 | 先余额买 Lite，再现金买 Pro 蹭邀请奖 | 把旧客洗成新客 | 历史成功订单/订阅即不合格；余额订单也占首购槽 |
| 4 | 余额 / 兑换码 / 赠送订单套返 | 免费额度 → 订阅 → 再拿额度金循环 | 只认 `alipay`/`wxpay` 外部实付；`balance/admin/redemption` 零奖励 |
| 5 | 买而不用、退款套额 | 只拿奖励不消费就退款 | 7 天有效调用（净消耗>0）+ 14 天冻结；退款/作废取消/追偿 |
| 6 | 退款后已并入额度金被用掉 | 已消耗成本收不回 | 记负向 `clawback` 负债行，先抵后续奖励；不直接扣用户订阅；月封顶限制累计敞口 |
| 7 | 限购冲突（`max_purchase_per_user=1`） | 奖励发不出去 | 额度金只加 `amount_total`，不新建订阅、不改 `end_time`，不触发 `CountUserSubscriptionsByPlan` |
| 8 | reset 边界多送整月 | 送 3 天变送 ¥400 | 不动 `end_time/next_reset_time`，天然规避（`model/subscription.go:408-446,1428-1461`） |
| 9 | Admin 作废/硬删订阅逃避追偿 | 奖励拿走订阅消失 | `AdminInvalidateUserSubscription`/`AdminDeleteUserSubscription` 钩子：pending/vested→void、applied→负行；硬删前落账（`model/subscription.go:1094-1177`） |
| 10 | 双邀请/双发/重放回调 | 重复计提 | `(kind,source_order_id)` 唯一；`first_order_id` CAS 0→id；`order.Status==success` 早退（`model/subscription.go:694-696`）；单用户锁串行 |
| 11 | 并发竞态（A 邀 B / B 邀 A 互买） | 死锁 | 支付事务内**不锁邀请人 `users` 行**；只锁邀请人 `apiduo_invite_codes` 行；锁序固定订单→买家 users→邀请人 code→rewards |
| 12 | 邀请人无生效订阅时领取 | 奖励丢失 | 转 `vested` 挂起 180 天，下次购买自动并入（`CreateUserSubscriptionFromPlanTx` 尾部） |
| 13 | 串码/老 partner 码 | 归因双吃 | invite/partner/aff 三套码互不写入；同 buyer 只一种归因；同订单只一种奖励（partner 优先）；`hasPartnerAttribution` 预留恒 false |
| 14 | 批量注册/设备农场 | 冲月帽 | 首购外部实付为门槛、单笔/月封顶、日帽、`allow_inviter_ids` 白名单灰度、影子账 2 周 |
| 15 | 改价/改配置套利 | 用旧价/旧比例多发 | 奖励规则快照（`rate_bp/cap_fen/quota/plan_id`）固化在 grant 行；改参数只影响新单 |
| 16 | 旧 `aff` 流水双算 | 同一邀请拿两份 | 不写 `users.aff_code/inviter_id/aff_quota`；`QuotaForInviter/QuotaForInvitee` 生产值核对为 0，非 0 给告警（`model/user.go:701-731`） |
| 17 | 内部人改 `amount_total` | 无声增发额度 | 审计日志 + 日对账 `Σ(applied.quota) == Σ(订阅 amount_total 的 applied 增量)` |

## 7. 数据模型（3 张新表；`apiduo_invite_events` 可选，P0 可不建；复用审计见 `coding-plan-invite-coupon-design.md` §5）

| 表 | 关键字段 | 不变量 |
|---|---|---|
| `apiduo_invite_codes` | `user_id` 唯一、`code` varchar(16) 唯一、`status`(active/disabled)、`campaign`、`created_at/updated_at` | 码全局唯一、规范化大写、永不转让 |
| `apiduo_invite_bindings` | `invitee_user_id` 唯一、`inviter_user_id`、`code`、`status`(active/void)、`bound_at`、`bound_source`、`first_order_id` default 0、`first_order_trade_no`、`first_subscription_id`、`first_paid_fen`、`first_provider`、`first_order_at` | 一人一行；`first_order_id` 只写一次 CAS；无改绑路径 |
| `apiduo_invite_rewards` | `inviter_user_id`/`invitee_user_id`/`beneficiary_user_id`、`binding_id`、`party`(inviter/invitee)、`kind`(grant/clawback)、`asset`(coding_quota；复购券为 coupon)、`unit`、`source_order_id`、`source_trade_no`、`source_subscription_id`、`plan_id`、`paid_fen`、`rate_bp`、`quota`(有符号)、`face_fen`(券面额，预留)、`status`(pending/vested/applied/void/expired)、`vest_at`、`expires_at`、`applied_subscription_id`、`applied_at`、`reason`、`created_at/updated_at` | `UNIQUE(kind, source_order_id, party)`；`Σgrant+Σclawback = pending+vested+applied`；只写 `amount_total`（或券字段），不写 `users.quota` |
| `apiduo_invite_events`（可选审计/事件去重） | `source`、`kind`(paid/refund/invalidate/delete)、`business_key`、`order_id`、`payload`、`processed_at` | `UNIQUE(source,kind,business_key)`，回调/查单/后台任务重放同键 |

配置放 options：`coding_plan_setting.invite_referral`（JSON）：
`{enabled:false, shadow:true, rate_bp_by_plan:{...}, cap_fen_per_order:3000, cap_fen_per_inviter_30d:15000, max_invites_per_inviter_30d:5, hold_days:14, activation_window_days:7, credit_valid_days:180, providers:["alipay","wxpay"], allow_inviter_ids:[], daily_global_cap_fen:100000, monthly_budget_bp:1000}`。
写入校验前先检查 `coding_plan_display_currency.mode=CNY && rate=1`，不满足拒绝启用。

## 8. 结算流程与接入点

```
Completion 事务（model/subscription.go，既有锁序）：
  锁订单 → 校验 provider → 早退 if success → 取冻结快照 → 锁买家 users
  → CreateUserSubscriptionFromPlanTx（尾部：自动并入该用户 vested 额度金）
  → upsertSubscriptionTopUpTx
  → 【新】inviteOnOrderSuccessTx(tx, &order, plan, subscription)：
        仅 providers 白名单 && method != balance
        取 active binding → CAS first_order_id（0→order.Id；失败即非首购，退出）
        → lockForUpdate 邀请人 invite_codes → 算滚动 30 天月帽剩余
        → 插两条 grant（inviter / invitee，pending，vest_at=now+14d）
  保存订单成功 → commit
余额路径（purchaseSubscriptionWithBalance）：
  tx.Create(order) 后【新】inviteOnBalanceOrderTx：CAS 占首购槽，不发 grant
```

- **不改支付金额、不改回调校验**：`CodingPlanCNYCharge`（`model/apiduo_coding_plan.go:142-174`）与 `CompleteOfficialSubscriptionOrder` 金额核对（`model/subscription_payment_official.go:16-44`）完全保持；`order.Money` 仍是原价——这是额度金方案优于复购券的关键：**不碰 6 条支付链路**。
- **领取**：`claim` 事务锁该用户 rewards 行 → 取 `pending AND vest_at<=now`（或 `vested` 未过期）→ 复核源订单 success、源订阅未被作废/删除、7 天有效调用是否达标 → 有生效 Coding 订阅（`GetActiveCodingUserSubscriptions` 第一条，`model/apiduo_coding_plan.go:385-398`）则 `UPDATE user_subscriptions SET amount_total = amount_total + ? WHERE id=?` 并标 `applied`；无订阅 → `vested`。**幂等**：重复 claim 已 applied 的返回已并入结果。
- **无 cron**：解冻/过期用读路径与 claim/购买时的惰性判定；P1 再加 master-only ticker（仿 `service/subscription_reset_task.go:28-47`）。
- **冲销**：`AdminInvalidateUserSubscription` / `AdminDeleteUserSubscription` 事务内按 `source_subscription_id`（或首购订单）查 rewards：`pending/vested` → `void`；`applied` → 插 `clawback`（负 `quota`，`status='vested'`）抵后续；`cashback` 不直接扣用户订阅。
- **失败边界**：钩子失败随主事务回滚，支付回调/主动查单重试恢复（与现有 `CompleteOfficialSubscriptionOrder` 同一错误恢复模型）；不因发奖失败阻断订阅履约——若钩子内异常仅记日志并跳过发奖（保守：漏奖可人工补，不可阻断已付订单）。
- **并发**：支付完成先锁买家 `users` 行（`:713`），bind 同样锁买家行 → 串行；邀请人维度锁 `invite_codes` 行防月帽超发；SQLite 无 `FOR UPDATE` 靠写事务冲突重跑（`model/locking.go:20-27`），测试覆盖。

## 9. 接口与前端落点

| 方法 / 路径 | 鉴权 / PAT | 说明 |
|---|---|---|
| `POST /api/apiduo/coding-plan/invite/touch` | 匿名 + 限流 | 校验码、设 Cookie 候选；无效码不返回账号信息 |
| `GET /api/apiduo/coding-plan/invite/self` | UserAuth，`wallet:read` | 我的码/链接、绑定候选、统计（待解冻/可领/已并入）、规则 |
| `POST /api/apiduo/coding-plan/invite/preview` | UserAuth，`wallet:read` | 可选：确认前展示邀请人脱敏名 |
| `POST /api/apiduo/coding-plan/invite/bind` | `accessTokenSessionRule`（仅会话） | 显式确认绑定；拒绝改绑 |
| `POST /api/apiduo/coding-plan/invite/claim` | `accessTokenSessionRule` 或 `wallet:write` | 领取并入当前订阅（无订阅转 vested） |
| `GET/PUT /api/apiduo/admin/coding/invite/settings` | AdminAuth（PUT 要求 RootUser），`billing:read/write` | 活动参数 |
| `GET /api/apiduo/admin/coding/invite/rewards`、`/overview` | AdminAuth，`billing:read` | 对账/风控视图（脱敏） |
| `POST /api/apiduo/admin/coding/invite/rewards/:id/review` | AdminAuth，`billing:write` | 人工放行/作废/补发 |

- 路由挂 `router/apiduo_routes.go` 的 `/apiduo` 用户组（`:274-286`）与 `/apiduo/admin/coding` 组（`:287-298`）；所有新路由必须在 `middleware/access_token_routes.go` 的 `APIDUO:coding-plan` 块（`:295-317`）登记，否则 scoped PAT 403（`middleware/auth.go:323-350`）。写类接口原则上一律 `accessTokenSessionRule` 或最小 scope。
- 合规门槛：绑定、计提、领取都检查 `IsPaymentComplianceConfirmed()`；关闭时保留历史查询与在途订单履约，不再新增绑定/发奖。
- **前端不新增顶级路由**（不改 `CODING_SURFACE_ALLOWED_EXACT`，`web/src/features/apiduo-coding-plan/lib/surface.ts:80-124`）：
  - 落地页 `coding-plan-landing.tsx:958`：挂载时捕获 `?invite=` → touch → 清 URL；合法候选时 Hero 下方一行「XX 邀请你，首购后双方各得额度金」；
  - 控制台 `coding-plan-console.tsx:103, 197-202`：「概览」Tab 加 `CodingPlanInviteCard`（我的链接、复制、统计、待领按钮、绑定确认弹窗、规则）；另在 `guide` 或购买弹窗下方放「已有邀请码？」；
  - 购买弹窗 `coding-plan-purchase-dialog.tsx:74, 132-173`：只读展示「邀请奖励：现金支付成功后 14 天到账；余额/兑换码支付不参与」；不默认勾选、不阻断支付；
  - 管理端放 `features/system-settings/site/coding-plan-settings-section.tsx`（P1 若要独立 page 则按硬约束登记 `APIDUO_SETTINGS_SECTIONS`/图标）；
  - 文案进 `web/src/i18n/apiduo/*.json` 7 语种。

## 10. 与现有 aff / Partner / CDK 的边界

| 体系 | 现状 | 与新邀请的关系 |
|---|---|---|
| `aff`（`users.aff_code/inviter_id/aff_quota/aff_history`） | 注册奖励，给钱包/邀请额度，默认值 0（`common/constants.go:139-141`），`aff_history` 是列名、JSON 叫 `aff_history_quota`（`model/user.go:104`） | **完全不动**；不写不读；上线前核对生产 `QuotaForInviter/QuotaForInvitee=0`，非 0 告警；新体系独立码表，不复用 4 位码 |
| Partner 现金分销（`tokenplan-partner-design.md`） | 设计稿，未实现 | 独立码表/绑定/账本；同 buyer 只一种归因，同订单只一种奖励（partner 优先）；invite 预留 `hasPartnerAttribution` 检查点（P0 恒 false） |
| CDK 兑换码（`coding-plan-cdk-design.md`） | 设计稿，未实现 | `provider=redemption` 零奖励；不把额度金发成 CDK（避免可转卖）；CDK 本身的首购是否培养邀请资格：否（非外部实付） |

## 11. 开关、灰度与分期

**开关**：`enabled=false` 默认关；`shadow=true` 只记 pending 不发放；`providers` 白名单；`allow_inviter_ids` 白名单；`surface_coding=true / surface_full=false`（先只开独立门面，验证后开主站 `/coding-plan`）；`monthly_budget_bp` 与 `daily_global_cap_fen` 硬闸；`reward_release_enabled=false` 可单停发放。

**分期**

| 阶段 | 内容 | 估算 |
|---|---|---|
| **P0** | 独立码 + touch/bind/self/claim；额度金 bilateral（Lite/Starter/Pro/Max/Team，Ultra 关）；官方支付宝/微信；7 天有效调用 + 14 天冻结；控制台邀请卡 + 落地捕获 + 弹窗说明；影子账 2 周 → 5% → 20% | **7–10 人日**（后端 5–6：3+1 表 1、touch/bind/self/claim 1.5、两个支付钩子+claim 1.5、冲销/配置 1、测试 1；前端 2–3；灰度对账 1） |
| **P1** | 邀请人月度阶梯（3 人 +1 次窗口重置、5 人 +5 天等价额度金，仅 Lite/Starter 有重置意义）；复购回馈（首购后 60 天内第二笔外部实付，双方各 5%）；主站 surface 打开；ticker 到期/对账；管理员风控页 | +8–12 人日 |
| **P1.5** | Codex 复购/升档券（Starter→Pro）：给 `SubscriptionOrder` 加 `discount_fen`，统一官方/Epay 下单与回调金额校验（含 `CompleteOfficialSubscriptionOrder` 比价） | +6–9 人日 |
| **P2** | 三人成团（独立 3 天体验 SKU，专用 plan_id 禁公开购买）；认证推广者 → Partner 现金账本（21–30 人日原估） | 按数据决定 |

## 12. 指标、实验与停投线

- **北极星**：每 100 名有资格付费用户，60 天内带来的**增量贡献毛利**（实验组 − 对照组，扣退款、未兑现奖励负债）。
- 漏斗：落地 `?invite=` 曝光 → touch 成功率 → 登录确认率（目标 ≥20%）→ 首购外部实付率（≥15%）→ 7 天激活率（≥70%）→ 领取率；邀请参与率（分享/有资格，≥10%）。
- 经济：奖励成本率（成本/邀请实收，目标 ≤3% 满额、≤1% 期望）、月帽触达率、退款率（受邀 vs 自然）、同设备/同支付聚类占比（>3% 暂停扩量）、Top1 邀请人占比（>25% 人工复核）。
- **别被骗的指标**：分享数、点击、签到的「邀请注册数」、券核销率（Codex：本来会复购的人核销也漂亮）、GMV（可能是把自然订单重新归因）；必须留 5–10% holdout。
- **停/调线**（连续 2 个检查点或触发即停 `enabled=false` 新计提）：
  1. 日计提面值 > 当日官方订阅实付 12%，或触发 `daily_global_cap`；
  2. 7 日滚动冲销/作废率 > 3%；
  3. 对账差 ≠ 0（`Σapplied` vs `amount_total` 增量）；
  4. 邀请退款率 > 自然 2 倍，或 7 天激活率 < 30%；
  5. 邀请订单 60 天复购率不高于对照组（连续 2 个月）。

## 13. 待拍板（推荐默认值）

| # | 参数 | 推荐默认 | 理由 |
|---|---|---|---|
| 1 | 主资产形态 | Coding 额度金（只加 `amount_total`） | 不可套现、限购/reset 零冲突、只改订阅域 |
| 2 | 首期参与 SKU 与比例 | Starter/Pro 10% 双边；Lite 5%；Max 5% 封顶 ¥25；Team 2% 封顶 ¥20；Ultra 暂不参与 | 与毛利敏感度一致；Ultra 面值 7.5 倍、k=15% 满额已亏 |
| 3 | 归因与资格 | 独立 8 位码 + 登录显式确认（30 天）；允许已有主站账号但无任何历史 Coding 成功订单/订阅；绑定后不可改绑 | 覆盖存量主站转化；杜绝老客/余额客洗新 |
| 4 | 发放节奏与上限 | 首购外部实付（官方支付宝/微信）+ 7 天有效调用 + 14 天冻结；邀请人滚动 30 天 5 单/面值 ≤¥150；全站月度 ≤实收 10%、日帽 ¥1,000 面值 | 防「买而不用」与批量刷；额度金成本 ≤3% 实收，预算尚有加固空间 |
| 5 | 奖励资产有效期与领取 | 冻结后 180 天内可领；有生效订阅并入当前订阅，无则挂起等下次购买自动并入；过期作废不折现 | 不给提现/钱包留口子；无 cron 靠惰性判定 |
| 6 | 与 partner / 券 / 成团的优先级 | partner 优先；同一订单仅一种奖励；复购券放到 P1.5/P2；成团与现金推广 P2 | 先验证 1:1 邀请的增量毛利 |
| 7 | 开售范围 | 默认关；先 coding 独立门面、官方支付宝/微信；影子账 2 周 → 5% → 20% | 与既有灰度与合规门槛一致 |

## 14. P0 验收矩阵（实现时逐条可 SQL 断言）

- 模型/并发：并发 bind 同一买家不同码 → 一成一败；`bind` 与首单完成并发 → 二选一、不双计；两笔订单并发完成 → 只有第一笔占 `first_order_id`；同一订单回调/查单重放 3 次 → 1 条 inviter grant + 1 条 invitee grant；邀请人并发 6 单各 Pro → 第 6 单不新增 grant（月帽）；SQLite/MySQL/PostgreSQL 各跑。
- 资格：余额首单/管理员赠送/未来 CDK 首购 → 被邀请人无 grant、仍占首购槽；老客（有过期/作废/退款订单或 admin 订阅）bind 被拒；未绑定直接买 → 无奖且日后不补绑。
- 激活/冻结：14 天内 claim → 未到解冻；7 天内 0 消耗 → 不放行；先 settled 后全额退款的异步任务 → 不视为有效调用；冻结期内 invalidate/delete → grant `void`；已 applied 后 invalidate → 插负向 clawback 且不扣订阅。
- 领取/并账：claim 双击/重试仅并入一次且 `amount_total` 增量 = Σapplied；无生效订阅 → `vested`，下次购买自动并入且负行先抵；180 天过期 `expired`、不写 `users.quota`。
- 边界：开关关闭/合规未确认 → 不新增绑定/计提，历史可领取；`QuotaForInviter/QuotaForInvitee>0` 告警；`coding_plan_display_currency ≠ CNY rate 1` 时无法启用；`CodingPlanCNYCharge` 与官方回调金额校验行为不变（既有官方支付测试全绿）。
- 回归：`go test ./...`；`model/apiduo_coding_plan_integration_test.go` 三库矩阵；前端 typecheck/vitest/i18n；改动若落在上游文件必须在既有 APIDUO 标记块内。
