---
- 复审时间: 2026-12-17 22:03 – 22:09 (GMT+8)
- 工具: codex exec（codex-cli，只读，全新会话；未 resume 实现会话）
- 模型/档位: `-m gpt-6.2-sol -c 'service_tier="ultrafast"' -c model_reasoning_effort=high`
- 会话: 22:03:18 启动，22:09:09 结束（exit 0，5m51s），input 63,132 / output 8,783（reasoning 7,250）
- 只读保证: 本机 sandbox-exec 无法 apply，只读靠「只读任务书 + 禁止调用工具的硬指令 + 前后 git status 逐行比对一致」保证；
  本轮改动源码与测试内嵌在提示词中（约 158KB），模型未调用工具。
- 审查范围: 本轮优化（6 项：legacy 在途订单履约、last_used_at 节流、孤儿 reservation 回收、
  Redis TTL、状态接口多订阅、管理端额度展示货币换算 + 控制台多订阅/令牌绑定）
- 输出：下方「一、Codex 审查原文」为 final.md 逐字原文；「二、调度方核实」为主调度按代码逐条核对的结果。

## 二、调度方核实

| # | 级别 | Codex 结论 | 核实结果 | 证据 |
|---|---|---|---|---|
| 1 | 中 | reaper 可能退款仍在执行的长请求，造成月额度少扣 | **属实** | `SweepStaleCodingPlanReservations` 仅按 `status='reserved' AND updated_at<=now-7200` 判定孤儿，无心跳/活跃租约判据；`reserve()`（`service/billing_session.go:183-216`）只在 `ReserveBeforeSubmit` 补扣时经 `AdjustCodingPlanWindowUsage` 刷新 `updated_at`，普通请求不会有第二次刷新。被提前退款后 `SettleCodingPlanReservation`（`model/apiduo_coding_plan_admission.go:600-650`）见到 `status != reserved` 直接返回，不再调窗口；但 `SubscriptionFunding.Settle` 仍会调 `PostConsumeUserSubscriptionDelta(delta)`（delta=actual-preConsumed），最终 `AmountUsed` 为 `actual - preConsumed`，少扣一轮预扣额，窗口占用也已释放不再回补。触发需单请求持续超过 2 小时（流式长响应/任务轮询），概率低但影响真实计费。 |
| 2 | 中 | 令牌协议选择在 A→手动取消→B→A 往返后恢复 A 的旧手工选择 | **属实（低/中）** | `coding-plan-tokens-card.tsx:101-104` 的 `protocolDraftFor` 只按 `protocolsKey = "{subId}:{protocols.join('|')}"` 匹配；从 A 手工勾选后切到 B 不再编辑、再切回 A 时 `protocolDraftFor` 仍等于 A 的 key，`effectiveSelected` 复用旧 `selectedProtocols` 而非 A 的默认全选。不越权（仍是订阅白名单子集），但与「随订阅切换重置」目标不符。 |
| 3 | 低 | `DUPLICATE_REQUEST` 分支提前返回，部署前无 TTL 的旧键不会补 TTL | **属实** | `codingPlanReserveWindowsScript` 在 `HEXISTS KEYS[2]` 命中时直接 `return 'DUPLICATE_REQUEST'`，四个 `PEXPIRE` 在其后；只有同 requestId 重放且没有新请求写入时旧键保持无 TTL。仅资源残留，窗口统计按 score 过滤不受影响。 |
| 4 | 低 | 系统时钟回拨时 `last_used_at` 长时间不刷新 | **属实（理论）** | 条件 `last_used_at <= now-60` 在 `now < last_used_at - 60` 时恒假；仅影响展示/审计字段，不影响鉴权。 |

Codex 其余核对项（legacy 订单、refund 幂等、TTL 正常路径、状态接口空数组、管理端额度换算）经抽查与代码一致，无虚构项。本轮复审未修改任何仓库文件；上述问题尚未修复。

---

## 一、Codex 审查原文

# 审查结论

**暂不建议合入。最高风险等级为中。**

本轮未发现会立即造成越权或所有请求普遍失败的高风险问题，但孤儿回收任务可能提前退款仍在执行中的长请求，造成 Coding Plan 月额度与最终用量不一致。另有令牌协议选择状态未按订阅切换完全重置的问题，以及 Redis 旧键可能长期没有 TTL 的低风险缺口。

## 问题清单

### 中风险：reaper 可能退款仍在执行的长请求，造成月额度少扣

- **触发路径**
  请求在 `PreConsumeCodingPlanSubscription` 中创建 `CodingPlanReservation`，之后超过 2 小时没有调用 `AdjustCodingPlanWindowUsage`，导致 `updated_at` 仍停留在预扣时间。主节点每 10 分钟执行 `runCodingPlanReservationReaperOnce`，最终由 `SweepStaleCodingPlanReservations` 将其视为孤儿并调用 `refundCodingPlanSubscription`。如果请求此时仍在流式处理、任务轮询或等待上游结果，结算流程随后才执行。

- **影响**
  reaper 会先把 `SubscriptionPreConsumeRecord` 标记为 `refunded` 并回冲 `UserSubscription.AmountUsed`。后续请求完成时，`PostConsumeUserSubscriptionDelta` / `SettleCodingPlanReservation` 可能面对已退款记录，最终月额度可能少扣，或者结算被视为已处理。窗口和并发状态也会被提前释放，导致账务、窗口占用和真实请求生命周期不一致。

- **最小修复**
  在 `model/apiduo_coding_plan_admission.go` 增加 reservation 心跳或有效请求租约，并在实际请求执行/任务轮询路径定期刷新 `updated_at`。reaper 只回收确认没有活动租约的记录。若系统确实保证请求最长不超过两小时，应在 `SweepStaleCodingPlanReservations` 附近明确并强制该上限，否则当前 2 小时阈值不足以证明 reservation 已成为孤儿。

### 中风险：令牌协议选择在切换订阅后可能恢复旧订阅的手工选择

- **触发路径**
  在 `web/src/features/apiduo-coding-plan/console/coding-plan-tokens-card.tsx` 中，用户先选择订阅 A，取消部分协议，随后切换到订阅 B，再切回订阅 A。`protocolDraftFor` 仍等于订阅 A 的 `protocolsKey`，`effectiveSelected` 因此继续使用之前保存在 `selectedProtocols` 中的手工选择，而不是按订阅切换后的默认协议重新初始化。

- **影响**
  创建令牌时会沿用用户较早的协议子集。该子集通常仍在订阅白名单内，因此不会直接越权，但与“协议默认值随订阅切换重置”的目标不符，用户可能在未重新选择的情况下创建协议范围过窄的令牌。若订阅协议发生刷新，用户界面和实际提交值也可能出现认知偏差。

- **最小修复**
  在 `CodingPlanTokensCard` 监听 `selectedSubscriptionId` 或 `protocolsKey` 变化时清空 `protocolDraftFor`，并将 `selectedProtocols` 重置为当前订阅的全部 `coding_protocols`。同时补充 A → 手工取消协议 → B → A 的回归测试，断言最终提交的是 A 的默认协议集合。

### 低风险：Redis 旧窗口键在重复请求分支不会获得新 TTL

- **触发路径**
  部署前创建的窗口 hash/zset 没有 TTL。部署后同一 `requestId` 重放时，`codingPlanReserveWindowsScript` 在 `HEXISTS KEYS[2]` 后直接返回 `DUPLICATE_REQUEST`，不会执行后面的四个 `PEXPIRE`。只要没有新的不同请求写入该订阅，旧键可以一直保留。

- **影响**
  旧 reservation 相关 Redis 键可能长期占用内存，TTL 迁移不完整。窗口统计仍按 score 过滤过期成员，因此主要是资源泄漏和清理不一致，通常不会直接改变额度计算。

- **最小修复**
  在 `DUPLICATE_REQUEST` 分支为已有四个窗口键补设对应 TTL，或增加一次性 Redis 键迁移/清理逻辑。补测“无 TTL 的已有键 + 重放 requestId”场景。

### 低风险：系统时间回拨时令牌 `last_used_at` 可能长时间不再刷新

- **触发路径**
  `model.CodingPlanTokenLastUsed` 使用 `last_used_at <= now-60` 作为唯一写入条件。令牌刚在时间 `T` 更新后，系统时钟回拨到早于 `T-60` 的时间，条件在时钟追上之前持续为假。

- **影响**
  认证请求仍可继续处理，但令牌的最近使用时间会停留在回拨前的值，后台审计或控制台展示可能暂时不准确。

- **最小修复**
  在 `CodingPlanTokenLastUsed` 中对回拨场景采用单调时间来源，或在检测到 `now < last_used_at` 时允许一次纠正性更新。至少补充时钟回拨的回归测试，明确该字段的时间语义。

## 其他核对结果

- legacy pending 订单完成路径仍保留 `Enabled=false` 订单可完成的行为，Coding 与普通计划在 `UpgradeGroup`、`DowngradeGroup`、用户行锁和有效订阅限购上的现有分支未发现本轮新增的越权路径。
- `refundCodingPlanSubscription` 对预扣记录、reservation 缺失、重复退款和与结算竞争的基本状态转换保持幂等，事务内复查 stale 条件的方向正确。
- Redis reserve 脚本的正常成功路径会为四个窗口键设置 2 倍窗口 TTL，并发租约设置 4 倍 lease TTL。失败返回点位于新增写入之前，未发现正常控制流中“部分写入后提前返回而漏设 TTL”的路径。
- 状态接口通过 `make(..., 0, len(subs))` 保证无订阅时返回 `subscriptions: []`，`current` 返回 `null`，过期但 status 仍为 active 的订阅也会被 `end_time > now` 排除。
- 管理端额度字段的展示值与提交值已经统一经过 `quotaUnitsToDollars` / `parseQuotaFromDollars`，但现有材料未覆盖非整数展示金额、TOKENS 显示模式及不同兑换精度下的往返测试。

---

## 三、修复落地与复核（2026-12-17 22:10 – 23:05）

由 Codex（sol ultrafast，会话 `01a2846b-a833-71a3-bea5-99552b977382`，中途容量中断后续跑）落地，调度方复核：

| # | 复审问题 | 修复 | 复核结论 |
|---|---|---|---|
| 1 | reaper 提前退款长请求 | `model.TouchCodingPlanReservation` + `SubscriptionFunding` 30 分钟心跳（`service/apiduo_coding_plan_funding.go`，最长 24 小时后自停）；`SettleCodingPlanReservation` 对已 refunded 返回 sentinel `ErrCodingPlanReservationRefunded`，结算按 `preConsumed + delta` 单次补记最终用量 | Codex 实现后调度方发现负差额被余额下限吞掉（先记 delta 再补 preConsumed）与已补偿重试被 `SettledAt` 标记挡住两处边界问题，已改为「先结算后按 preConsumed+delta 合并一次入账」并补负差额测试 |
| 2 | 令牌协议切换订阅未重置 | `coding-plan-tokens-card.tsx` 监听 `protocolsKey` 清空 `protocolDraftFor`/`selectedProtocols`，补 A→取消→B→A 回归测试 | 通过 |
| 3 | `DUPLICATE_REQUEST` 分支无 TTL | 预留脚本抽 `refreshWindowTTL()`，重复请求命中与成功路径都刷新 4 个窗口 key 的 2×窗口 TTL | 通过（含 miniredis 与真实 Redis 7） |
| 4 | 时钟回拨 last_used_at 不刷新 | 条件改为 `last_used_at <= now-60 OR last_used_at > now+60`，补回拨回归测试 | 通过 |

验收（调度方复核）：`gofmt`/`go build ./...`/`go vet ./model ./service ./controller` 通过；`go test ./model ./service ./controller -count=1` 全绿；MySQL 8.2.0 / PostgreSQL 17.12 / Redis 7.4 集成矩阵（准入、sweep、TTL、funding 全链路）全绿；前端 `oxfmt --check`、`oxlint` 0 error、`typecheck` 0 error、相关 Vitest 6 文件 50 用例通过；`markercheck` 通过（预算收紧为 files 310 / blocks 1107 / added 15743 / deleted 4872）；`git diff --check` 干净。
