# Token Plan 首月特价独立 SKU 设计（Standard 首月 ¥59）

> 日期：2026-12-18
> 状态：方案稿，未上架（生产配置未改动）
> 关联：`docs/apiduo/tokenplan-admin-api.md`（管理接口约定）、`web/src/features/apiduo-coding-plan/lib/plan-relation.ts`（套餐关系）

## 1. 目标

为 Standard 10x 增加一个「首月特价」独立 SKU：价格 ¥59、权益与 Standard 完全一致（月额度 ¥220），
限量 1 次，作为从 Lite（¥9.9）向标准档过渡的付费钩子，并让「首月 ¥59 → 次月 ¥100 / 升 Pro ¥160」
形成清晰的升级路径。

## 2. SKU 定义（新 plan 行，纯配置）

| 字段 | 值 | 说明 |
|---|---|---|
| `title` | `Standard 10x 首月特价` | 卡片标题带出促销属性 |
| `subtitle` | `新客专享 · 首月 ¥59 享 ¥220 额度，到期后按 Standard 原价续购` | 明确"仅一个月、不自动续费" |
| `price_amount` | `59` | 原价 ¥100，约 5.9 折（省 ¥41） |
| `total_amount` | `110000000` | = ¥220，与 Standard 权益一致 |
| `coding_window_5h_quota` | `11000000` | = ¥22（月额度 10%，与 Standard 同构） |
| `coding_window_week_quota` | `110000000` | = ¥220（周 = 月） |
| `coding_window_short_seconds` / `coding_window_long_seconds` | `18000` / `604800` | 5h / 7d |
| `coding_concurrency_limit` / `coding_token_limit` | `4` / `4` | 与 Standard 一致 |
| `coding_rpm_limit` | `0` | 不额外限频 |
| `coding_reset_limit` | `1` | 与 Standard 一致（含 1 次窗口重置） |
| 协议 / 模型前缀 | 三协议 + 现有 6 前缀 | 与 Standard 一致 |
| `duration_unit` / `duration_value` | `month` / `1` | 购买日起 1 个月 |
| `sort_order` | `25` | 排在 Standard(30) 与 Pro(20) 之间；若希望它顶掉「最受欢迎」位可设 35 |
| `max_purchase_per_user` | `1` | 每人同时最多持有一份（见 §4 限制） |
| `allow_balance_pay` | `true` | 可用余额购买 |

派生展示（前端自动计算，无需改代码）：

- 额度价值面板：`×3.7 额度价值`、`省 73%`、进度条 73%
- 折扣梯度（标准档）：Lite 51% → Standard 55% → Pro 60% → Max 75% → TeamPlus 80%；
  首月特价卡 73% 是限时钩子，不参与"档位越高折扣越大"的承诺
- 「最超值」角标仍归 TeamPlus（×5.0 最高）；「最受欢迎」仍归 Standard（sort 25 时不占用 index 1）

## 3. 经济性校验（一次性，限 1 份）

按当前额度口径（¥220 面值 = 50% 原价成本上限；实际成本取决于渠道进价）：

- 首月 ¥59 卖 ¥220 面值 ⇒ 面值折扣 26.8%（价值倍数 ×3.73、省 73%）
- 相对 Standard 原价 ¥100 让利 ¥41/单；若按额度面值的 50% 估算渠道成本（¥110），
  收入 ¥59 时单均净支出约 ¥51 —— **首月特价按获客成本（CAC）看待**，不按单月毛利考核
- 回本条件：到期后按 ¥100 续购 Standard 或升 ¥160 Pro。若把 ¥41 让利和
  首月额度消耗都算进去，需到期续购/升级率 ≥ 约 40–50% 才覆盖；
  上架后前两周先用 `purchased_count` 与到期转化率评估，再决定是否续期活动

## 4. 现有机制的能力边界（上架前必须知道）

系统没有「新用户」「首购」「终身限购」字段，能用的只有 `max_purchase_per_user`，其口径是：

- 仅统计 **同一 plan_id、状态 active、end_time > now** 的订阅（`model/subscription.go`
  `CountUserSubscriptionsByPlan` 与 `CreateUserSubscriptionFromPlanTx` 同口径，其余
  pay controller 复用同一函数）。
- 6 条支付链路（余额 / Epay / Stripe / Creem / Waffo / 官方直连）都只做这一个数量校验。

由此得出三个必须接受的现实：

1. **「限购 1 次」只在生效期内成立**：首月订阅到期（end_time 过期）后 count 归零，
   同一用户可再次购买该 SKU ⇒ 纯配置版实质是「每个用户同时最多持有 1 份首月价订阅」，不是终身一次。
2. **不限新客**：无历史订阅校验，已持有 Standard / Pro 的老用户也能买一份（方案 A 允许并存的独立订阅），
   等于叠加一份 ¥59/¥220 的便宜额度。
3. **「到期续购恢复原价」靠产品流程引导，不是系统锁死**：一次性购买、不自动续费；到期后用户重新买
   Standard ¥100 即恢复原价；但如果 SKU 持续在售且不追加限制，用户会选择反复买 ¥59。

## 5. 落地路径

### 路径 A：纯配置立即上（推荐先跑 2–4 周）

适合把「首月特价」当作可控的促销券：接受 §4 的 1/2/3 限制，靠运营观察 + 数据评估。
上架步骤（管理员 PAT，按 `tokenplan-admin-api.md`）：

```jsonc
// 1) POST /api/apiduo/admin/coding/plans   {"title":"Standard 10x 首月特价"}  → 记下新 id（假设 N）
// 2) PUT  /api/apiduo/admin/coding/plans/N  提交下面全量配置
{
  "subtitle": "新客专享 · 首月 ¥59 享 ¥220 额度，到期后按 Standard 原价续购",
  "price_amount": 59,
  "total_amount": 110000000,
  "coding_enabled": true,
  "coding_protocols": ["/v1/messages", "/v1/responses", "/v1/chat/completions"],
  "coding_model_prefixes": ["qwen3*", "qwen4*", "glm-5*", "deepseek-v4*", "kimi-k3*", "minimax-m*"],
  "coding_window_5h_quota": 11000000,
  "coding_window_week_quota": 110000000,
  "coding_concurrency_limit": 4,
  "coding_token_limit": 4,
  "coding_rpm_limit": 0,
  "coding_reset_limit": 1,
  "coding_window_short_seconds": 18000,
  "coding_window_long_seconds": 604800,
  "sort_order": 25,
  "max_purchase_per_user": 1,
  "allow_balance_pay": true
}
// 3) PUT /plans/N  {"enabled":true} 上架；回读 /coding-plans/public 核对 6 档
```

回滚：`PUT /plans/N {"enabled":false}`（已购订阅不受影响，按快照走完）。

### 路径 B：严格版（需后端小改，建议在路径 A 数据验证后决定）

若要「终身一次 + 仅限从未买过订阅的用户」，需要：

1. `subscription_plans` 加一列（如 `first_purchase_only bool`）：管理接口部分更新、校验、
   公开视图透出、管理端表单透出。
2. 限购判定从「同 plan 生效中计数」改为「该用户任意 user_subscription / subscription_order
   历史记录（含 expired/cancelled）计数」：`CreateUserSubscriptionFromPlanTx` +
   `CountUserSubscriptionsByPlan` + 6 条支付链路的前置校验（或抽公共函数）。
3. 订阅快照保持现状（购买时快照已含 `CodingEnabled` 等），无需改快照结构。
4. 测试：过期后重购被拒、老用户购买被拒、普通计划不受影响。
5. 前端：管理端配置页加开关 + 7 语言文案；落地页可对已购用户置灰 CTA。

> 若坚持"仅新用户"而暂不做后端，也可用运营手段：活动结束即下架 SKU（`enabled=false`），
> 这是真正防止无限复购的最简单办法——「限时上架 + 限时 2–4 周」而不是依赖系统限购。

## 6. 上架后的运营动作

1. **活动期**：上架 2–4 周（或限量 N 单后下架）；到期停售用 `enabled=false`，不在售则用户无法再买。
2. **文案**：落地页卡片已有 ×3.7/省 73% 价值面板；标题直接带「首月特价」，
   副标题说明「到期后按 Standard 原价续购」。
3. **看板**：`/api/apiduo/admin/coding/plans` 里该 SKU 的 `purchased_count` 反映持有量；
   订阅到期后转 Standard / Pro 的比例从 `user_subscriptions` 按 `plan_id` 与时间窗统计。
4. **护栏**：头部 5% 用户的额度消耗；若该 SKU 被当作长期 ¥59 方案反复续购（到期后 count 归零），
   立刻下架或转路径 B。
