---
- 复审时间: 2026-12-17 19:16 – 19:44 (GMT+8)
- 工具: codex exec（codex-cli，只读，独立新会话；未 resume 实现会话）
- 模型/档位: `-m gpt-6.2-sol -c 'service_tier="ultrafast"' -c model_reasoning_effort=high`
- 最终成功会话: 19:38:54 启动，19:44:13 退出（exit 0，5m19s），input 91,149 / cached 22,784 / output 8,204（reasoning 5,051）
- 过程: 此前 5 次全新会话均因 `Selected model is at capacity` 中断（19:16、19:19、19:23、19:30、19:33），
  按 RETRY_NEW_SESSION=1（不 resume、每次新会话）+ TIER=ultrafast 重试，第 6 次成功。
- 只读保证: 本机 sandbox-exec 无法 apply，只读靠「只读任务书 + 前后 git status 逐行比对一致」保证；
  所有审查材料（已跟踪文件 diff + 自有 Go/TS 源码 + 关键测试）内嵌在提示词中（262KB），模型未调用工具。
- 审查范围: 切片一~四A 累计未提交改动（普通订阅退场：停售只读化、Coding 购买接线、令牌绑定订阅 + 窗口/并发闸门、控制台实时用量与接入指引）
- 输出：下方「一、Codex 审查原文」为 final.md 逐字原文，未改动；「二、调度方核实」为主调度按代码逐条核对的结果。

## 二、调度方核实

| # | Codex 结论 | 核实结果 | 证据 |
|---|---|---|---|
| P0-1 | Coding 全局开关关闭后，余额/Epay/Stripe/Creem/Waffo 购买入口与 `/api/subscription/plans` 未拦截，仍可买 Coding 计划 | **属实（高）** | `model.IsCodingPlanEnabled` 全仓只在 `controller/apiduo_coding_plan.go:174,262,415` 出现；`SubscriptionRequestBalancePay`、四个 provider handler、`GetSubscriptionPlans`、`model.PurchaseSubscriptionWithBalance` 均只校验 `Enabled`/`CodingEnabled`，不校验全局开关；`UserListCodingPlans` 在开关关闭时返回空列表，形成「入口关、旧接口仍售」的绕过 |
| P0-2 | `Settle` 的 `delta==0` 分支在 `finalizeCodingPlanAdmission` 失败后仍置 `fundingSettled=true` | **属实（高/中）** | `service/billing_session.go:54-65`：失败只 `SysLog`，随后无条件 `s.fundingSettled = true`、`s.settled = true`、`return nil`；reservation 留 `reserved`、并发租约靠 15 分钟 TTL 过期，重试被 `fundingSettled` 挡住 |
| P1-1 | `AdminUpdateSubscriptionPlanStatus` 启用计划只检查 `CodingEnabled`，未做 Coding 配置校验 | **属实（中）**，且**同类位置还有一处** | `controller/subscription.go:403-415` 仅检查 `CodingEnabled`；另外 `AdminUpdateSubscriptionPlan`（`controller/subscription.go:262-360`）同样未调用 `validateCodingPlanConfig`，只校验 `price<0`/`total<0`，可把 Coding 计划改成 `price=0`、`total=0` 或 `week>total`；`validateCodingPlanConfig` 仅在 `AdminCreateSubscriptionPlan:227` 与 `AdminUpdateCodingPlan` 中调用 |
| P1-2 | 预扣幂等只按 `request_id` 查询，不校验用户/订阅/令牌 | **属实（中，可利用性低）** | `model/apiduo_coding_plan_admission.go:387-398` 与事务内 duplicate 分支只按 `request_id` 查询并返回原结果，未比对 `req.UserId`/`req.SubscriptionId`/token；但 `middleware/request-id.go` 每次由 `common.NewRequestId()` 生成、不信任客户端输入，跨用户重放需要服务端 requestId 碰撞，属防御性缺陷。仍建议命中时校验归属并返回稳定错误 |
| P1-3 | `AdjustCodingPlanWindowUsage` 先改 DB 再改 Redis，失败只记日志继续；读改写无锁/无版本 | **属实（中）** | `model/apiduo_coding_plan_admission.go:618-646`：非事务读 reservation → 条件更新 DB（`Where id AND status`）→ 再调 Redis `adjustCodingPlanWindows`；Redis 失败时 DB 已加额度而窗口未加；`service/billing_session.go:318-325` 与 `:130-134` 调用方失败仅 `SysLog` 后继续成功。并发补扣/回滚存在丢失更新窗口 |
| P1-4 | 令牌协议范围可先收窄再加回，与注释「只可收窄」不一致 | **部分属实（低）** | `model/apiduo_coding_plan_token.go:101-116` 只校验新集合是订阅白名单子集，不校验相对旧令牌集合是否收窄；但设计稿 §8.22.7 写的是「允许缩小协议范围；不允许扩大到订阅白名单之外的协议」，`web` 文案也是「narrow ... of the subscription」——代码未突破订阅权益，属接口注释/语义表述问题，建议统一口径（如注释改为「不得超过订阅协议白名单」）而非安全漏洞 |
| P2-1 | `codingPlanWindowPruneBatchLimit` 声明未使用，Lua prune 无 LIMIT | **属实（低）** | 常量仅出现在 `model/apiduo_coding_plan_admission.go:28`；`codingPlanReserveWindowsScript` 的 `prune` 用无上限 `ZRANGEBYSCORE` 循环删除。高流量下脚本时长随过期成员数增长 |
| P2-2 | 前端 `formatPlanPrice` 自维护币种符号，未复用 `@/lib/currency` | **属实（低）** | `web/src/features/apiduo-coding-plan/lib/format.ts:19-26` 仅 USD/CNY 两档硬编码 |

核实结论：Codex 列出的 2 个高、3 个中（P1-1/P1-2/P1-3，其中 P1-4 由调度方下调为低）、2 个低均能在当前代码定位；无凭空虚构项。另补充 1 处 Codex 归并在 P1-1「统一校验路径」里的漏口：`AdminUpdateSubscriptionPlan` 缺 Coding 配置校验。所有高/中项均尚未修复；本次复审未修改任何仓库文件。

---

## 一、Codex 审查原文

# Markdown 审查报告

## 结论

当前改动存在多个会影响销售开关、额度结算和订阅准入一致性的缺陷，暂不建议合并。最高优先级问题是 Coding Plan 全局开关无法阻止直接购买，以及结算清理失败后会被错误标记为已完成。

## P0 — 全局关闭开关无法阻止新购买

**位置**

- `controller/subscription_payment_creem.go`，`SubscriptionRequestCreemPay`
- `controller/subscription_payment_epay.go`，`SubscriptionRequestEpay`
- `controller/subscription_payment_stripe.go`，`SubscriptionRequestStripePay`
- `controller/subscription_payment_waffo_pancake.go`，`SubscriptionRequestWaffoPancakePay`
- `model/subscription.go`，`PurchaseSubscriptionWithBalance`
- `controller/apiduo_coding_plan.go`，`UserListCodingPlans` 与 `AdminUpdateCodingPlanSettings` 的开关逻辑

**问题**

全局开关关闭时，用户侧 Coding Plan 列表会返回空，专用令牌认证也会返回 `coding_plan_disabled`。但是四种在线支付入口以及余额购买入口只检查：

- 计划已启用
- `CodingEnabled == true`
- 支付渠道是否配置

它们没有检查 `model.IsCodingPlanEnabled()`。因此，用户可以绕过 Coding Plan 控制台，直接调用旧的 `/api/subscription/*` 购买接口继续购买 Coding Plan。

普通订阅计划列表也只过滤 `enabled` 和 `coding_enabled`，没有过滤全局开关。关闭开关后，旧的 `/api/subscription/plans` 仍可能返回在售 Coding Plan。

这与代码中的产品语义冲突。`AdminUpdateCodingPlanSettings` 和用户侧目录都把该开关当作销售开关使用。

**影响**

关闭 Coding Plan 后，销售入口并未真正关闭。管理员无法通过开关阻止新订单，旧客户端或直接构造 API 请求仍可创建订阅。

**建议**

在所有新订单创建入口统一增加销售状态校验，至少覆盖：

- 余额购买
- Epay
- Stripe
- Creem
- Waffo Pancake
- 旧的订阅计划列表接口

订单完成回调需要区分“创建新订单”和“完成已经创建的在途订单”。如果业务允许关闭销售后完成已支付订单，应在订单创建时保存状态，回调只允许完成已存在且合法的订单，避免用当前开关阻断正常回调。

应增加“关闭开关后所有购买入口均拒绝新订单”的回归测试。

---

## P0 — Coding 结算清理失败后仍被标记为已结算

**位置**

`service/billing_session.go`，`BillingSession.Settle` 的 `delta == 0` 分支。

```go
if err := sub.finalizeCodingPlanAdmission(); err != nil {
    common.SysLog(...)
}
s.fundingSettled = true
```

**问题**

`finalizeCodingPlanAdmission()` 负责把 reservation 标记为 `settled` 并释放并发租约。如果数据库或 Redis 操作失败，代码只记录日志，随后仍然设置 `s.fundingSettled = true`。

后续重试会被 `fundingSettled` 阻止，因此失败的清理动作没有机会再次执行。reservation 可能保持 `reserved`，并发租约也可能持续占用，直到租约自然过期。

**影响**

当请求实际用量与预扣额度相等时，数据库结算失败会造成：

- reservation 长时间保持 `reserved`
- 并发槽位泄漏
- 后续请求错误收到并发额度耗尽
- 重试无法修复状态

**建议**

只有 `finalizeCodingPlanAdmission()` 成功时才设置 `fundingSettled`。

失败时应向调用方返回错误，或者保留未完成状态并允许后续结算重试。若业务必须吞掉清理错误，也应设计独立的可重试补偿机制，不能用 `fundingSettled` 把失败动作永久标记为完成。

应增加数据库失败、Redis 失败和重复重试场景的测试。

---

## P1 — 管理员可以通过状态接口启用无效 Coding Plan

**位置**

`controller/subscription.go`，`AdminUpdateSubscriptionPlanStatus`

```go
if *req.Enabled && !statusPlan.CodingEnabled {
    common.ApiErrorT(c, "Only Coding Plan plans can be enabled")
    return
}
```

**问题**

状态接口启用计划时只检查 `CodingEnabled`，没有调用 `validateCodingPlanConfig` 或 `codingplan.Validate`。

因此，以下配置可以被直接启用：

- 没有协议白名单
- 没有模型前缀
- 5 小时窗口为零
- 周窗口为零
- 并发上限为零
- Token 上限为零
- 周窗口大于月额度

这些计划会出现在公开计划列表中，也可能被购买。实际请求进入 `PreConsumeCodingPlanSubscription` 后才会因无效配置返回 `coding_gate_unavailable`，表现为销售成功但服务不可用。

**影响**

管理员可以发布一个无法使用的计划。用户能够完成购买，但请求全部失败，造成严重的购买与履约不一致。

**建议**

启用操作必须复用与创建、编辑相同的 Coding Plan 规则校验。建议抽取一个统一的“启用前校验”路径，覆盖：

- `AdminCreateSubscriptionPlan`
- `AdminUpdateSubscriptionPlan`
- `AdminUpdateCodingPlan`
- `AdminUpdateSubscriptionPlanStatus`

也应在购买入口再次检查必要配置，避免数据库中存在历史脏数据时继续售卖。

---

## P1 — 预扣幂等只按 `request_id` 判断，未验证用户、订阅和令牌归属

**位置**

`model/apiduo_coding_plan_admission.go`

- `PreConsumeCodingPlanSubscription` 的幂等前置查询
- `preConsumeCodingPlanSubscriptionTx` 的 duplicate 分支
- `codingPlanExistingPreConsumeResult`

**问题**

当发现相同 `request_id` 的 `SubscriptionPreConsumeRecord` 时，代码直接返回已有结果，没有比较：

- `record.UserId` 与 `req.UserId`
- `record.UserSubscriptionId` 与 `req.SubscriptionId`
- `record` 对应的 `TokenId` 与当前令牌

这意味着同一个 `request_id` 被重放到另一个用户、另一个订阅或另一个令牌时，可能直接得到原请求的订阅结果。

当前设计可能假设 `request_id` 由服务端生成且不可控，但代码没有建立这个不变量，也没有在数据库层或业务层校验绑定关系。

**影响**

如果请求 ID 能被客户端影响、通过请求头传入、在重试链路中被跨用户复用，可能出现：

- Coding 令牌使用不属于自己的订阅
- 额度被错误记入原请求的订阅
- 令牌绑定订阅隔离被绕过
- 结算和退款针对错误的订阅记录执行

**建议**

幂等命中时必须校验请求上下文与原记录一致。至少要求：

```text
record.UserId == req.UserId
record.UserSubscriptionId == req.SubscriptionId
```

reservation 也应校验 `UserId`、`UserSubscriptionId` 和令牌绑定关系。若不一致，应返回稳定的无效请求错误，而不是返回原结果。

如果 `request_id` 必须只由服务端生成，应在生成路径和认证边界明确保证这一点，并增加跨用户重放测试。

---

## P1 — 中途补扣的数据库与 Redis 更新不是原子操作，失败后仍继续结算

**位置**

- `model/apiduo_coding_plan_admission.go`，`AdjustCodingPlanWindowUsage`
- `service/billing_session.go`，`reserveFunding`

**问题**

`AdjustCodingPlanWindowUsage` 的顺序是：

1. 读取 reservation
2. 更新数据库中的 `ReservedQuota`
3. 调整 Redis 窗口占用

如果 Redis 调整失败，数据库已经增加了 reservation 的预留额度，但 Redis 仍然保持旧额度。调用方 `reserveFunding` 只记录日志并继续返回成功：

```go
if err := model.AdjustCodingPlanWindowUsage(...); err != nil {
    common.SysLog(...)
}
return nil
```

这会造成数据库和 Redis 的额度状态永久分叉。后续结算使用数据库记录和 Redis 记录的不同部分，可能出现窗口低估、窗口高估或退款后残留占用。

此外，该函数读取 reservation 后再以普通 `Updates` 写回，没有数据库行锁或条件版本校验。多个并发补扣或回滚可能基于同一个旧值计算，导致 `ReservedQuota`、`Window5hReserved` 和 `WindowWeekReserved` 的更新丢失。

**影响**

在网络抖动、Redis 故障或并发结算时，窗口闸门和月额度会出现不一致，最终可能导致：

- 超额放行
- 合法请求被错误拒绝
- 退款无法完全释放窗口
- reservation 账面值与实际 Redis 占用不一致

**建议**

补扣路径需要明确失败策略。Redis 调整失败时不能继续把请求视为成功，应执行数据库回滚或进入可重试状态。

数据库更新至少应使用事务和行锁，或者使用带旧值条件的原子更新。Redis 成功与数据库提交无法天然组成跨系统事务时，应设计可恢复的状态机或补偿任务，而不是只记录日志。

---

## P1 — 令牌协议范围可以重新扩大，与“只可收窄”的契约不一致

**位置**

`model/apiduo_coding_plan_token.go`

- `normalizeCodingPlanTokenProtocols`
- `UpdateCodingPlanToken`

**问题**

代码注释明确写明令牌协议范围“只可收窄”，但更新时只检查新协议是否属于订阅协议：

```go
if !slices.Contains(allowed, protocol) {
    return nil, ...
}
```

它没有检查新协议是否仍然是当前令牌原有协议的子集。因此，用户可以先把令牌从 `messages + responses` 收窄成 `messages`，随后再通过 PATCH 把 `responses` 加回来。

**影响**

令牌权限修改的语义与接口注释不一致。任何依赖“令牌只能收窄”的审计、审批或安全假设都会失效。

**建议**

如果产品规则确实是只允许收窄，应在更新时将新集合与旧集合比较，拒绝新增协议。若产品实际上允许恢复订阅范围，应修改注释、接口说明和前端文案，避免形成错误的安全契约。

应增加“先收窄，再尝试扩大”的回归测试。

---

## P2 — Redis 窗口清理没有使用声明的批量上限

**位置**

`model/apiduo_coding_plan_admission.go`

- `codingPlanWindowPruneBatchLimit`
- `codingPlanReserveWindowsScript` 内的 `prune`

**问题**

代码声明了：

```go
const codingPlanWindowPruneBatchLimit = 500
```

但 Lua 脚本使用无上限的：

```lua
local expired = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff)
for _, member in ipairs(expired) do
    ...
end
```

一次预扣会读取并删除全部过期成员。高流量订阅或 Redis 长时间积累过期成员时，脚本执行时间会随历史过期请求数增长，可能阻塞 Redis 事件循环。

**影响**

闸门脚本执行延迟升高，其他请求被阻塞，最终可能触发 `coding_gate_unavailable` 或放大请求重试。

**建议**

使用 `ZRANGEBYSCORE ... LIMIT` 分批清理，或者采用可控的过期清理策略。需要同时保证窗口统计不会把已经过期但尚未清理的成员计入额度。

---

## P2 — 前端金额格式化绕过项目统一货币格式化器

**位置**

`web/src/features/apiduo-coding-plan/lib/format.ts`

```ts
export function formatPlanPrice(currency: string, amount: number): string {
  const symbol = CURRENCY_SYMBOLS[currency] ?? `${currency} `
  return `${symbol}${Number(amount || 0).toFixed(2)}`
}
```

**问题**

项目约定货币金额应复用 `@/lib/currency`。当前实现自行维护币种符号和精度，无法保证与钱包、充值和其他订阅页面一致。

未知币种会直接拼接原始代码，金额精度也固定为两位，可能与系统货币配置不一致。

**影响**

同一金额在不同页面显示不一致，新增币种或系统货币精度变化时 Coding Plan 页面不会同步。

**建议**

复用现有货币格式化工具，并按项目的 Intl locale 规则处理语言和币种。

---

## 测试缺口

现有测试覆盖了较多基础路径，但以下关键回归场景仍缺失：

- 全局开关关闭后，余额、Epay、Stripe、Creem、Waffo Pancake 和旧订阅接口全部拒绝新购买
- 关闭开关后已创建的在途订单是否允许完成
- `AdminUpdateSubscriptionPlanStatus` 启用无效 Coding Plan 时被拒绝
- `finalizeCodingPlanAdmission` 失败后不会设置 `fundingSettled`
- 同一 `request_id` 跨用户、跨订阅和跨令牌重放
- Redis 补扣失败时数据库 reservation 不会单方面增加
- 并发补扣与回滚不会丢失更新
- 令牌协议收窄后尝试重新扩大
- 大量过期窗口成员下 Redis 清理脚本的执行边界

以上问题涉及销售控制、额度记账和鉴权隔离，建议修复并补齐回归测试后再合并。
