# Coding Plan 套餐解决方案设计稿

## 1. 结论先行 / 一页纸摘要

Coding Plan 定义为固定月费加受限用量承诺的订阅产品。

月度计价唯一真值沿用现有订阅的 `AmountTotal` 与 `AmountUsed` quota 口径。

模型白名单、5 小时窗口、周窗口和并发槽位都是准入闸门，不构成独立计费维度。

本方案只覆盖三类 coding agent 协议形状。

| 协议形状 | 典型客户端 | 入口 |
| --- | --- | --- |
| Claude Messages | Claude Code | `/v1/messages` |
| OpenAI Responses | Codex CLI | `/v1/responses` |
| Chat Completions | Cline、Cursor 等 | `/v1/chat/completions` |

Coding Plan 使用独立渠道池。

渠道池的 `group` 使用 `coding`。

Coding Plan 使用专用令牌，不使用 `UpgradeGroup` 做模型限制。

`UpgradeGroup` 会修改 `users.group` 全局分组，可能改变钱包流量的渠道路由。过期后的降级还依赖定时任务，因此不适合承担 Coding Plan 的模型隔离。

`AllowWalletOverflow=false` 是默认产品策略。

套餐额度用完后直接拒绝请求，不回退钱包。

Coding Plan 不叠加促销，沿用 `ExcludeSubscription` 方向。

现有订阅系统必须补齐三类能力。

| 差距 | 当前问题 | 目标 |
| --- | --- | --- |
| 适用范围 | 订阅预扣只判断是否存在活跃订阅，没有按模型、端点、令牌过滤 | 订阅计划支持前缀模型白名单，预扣前完成协议和模型闸门 |
| 窗口上限 | `AmountUsed` 只表达总量，现有 Reset 会清零整个用量 | 月总额、5 小时窗口、周窗口并行计数，支持原子预扣、退款和结算回冲 |
| 并发槽位 | 附带设计稿只覆盖令牌级并发，尚未落码 | 增加订阅级并发租约，令牌级和订阅级按明确关系共同准入 |

定价初期采用月等值额度约等于月费的起步策略。

成本数据尚未存在于 `channel` 字段，首期使用 `F≈P`，上线后用 20 至 30 名真实用户运行 2 至 4 周，再依据真实上游成本校准。

首期档位如下。

| 档位 | 月费 | 月等值额度 | 5h 窗口上限 | 周窗口上限 | 并发槽位 |
| --- | ---: | ---: | ---: | ---: | ---: |
| Lite | ¥39/月 | ¥45 | ¥4 | ¥16 | 2 |
| Pro | ¥99/月 | ¥120 | ¥12 | ¥45 | 4 |
| Max | ¥199/月 | ¥260 | ¥30 | ¥100 | 8 |

零额度和窗口超限必须返回 `403` 或 `429`。

不能返回 `5xx`，因为 SDK 可能自动重试，造成额外上游调用并继续放大计费压力。

P0 先完成关闭态兼容、计划字段、白名单闸门、资金来源错误语义和接口骨架。

P1 完成 Redis 窗口计数、订阅级并发和真实协议接入。

P2 完成成本校准、风控策略和运营后台补充。

## 2. 产品定义与适用范围

### 2.1 卖什么

Coding Plan 售卖一个月度订阅周期内的固定 quota 承诺。

用户购买后获得以下权益。

- 一个按 `AmountTotal` 记录的月度 quota 上限。
- 一个按 5 小时滚动窗口限制的短期 quota 上限。
- 一个按周滚动窗口限制的 quota 上限。
- 一个订阅级同步请求并发槽位上限。
- 一组明确的 coding 模型白名单。
- 一组专用于 coding 流量的渠道和令牌。

月费是现金价格。

月等值额度是站点已有 quota 与金额换算配置下的额度值。

具体 quota 换算沿用站点现有配置，本方案不写死新的换算常量。

### 2.2 不卖什么

Coding Plan 不承诺无限调用。

Coding Plan 不按请求次数计费。

Coding Plan 不按令牌次数、连接次数或会话次数单独计费。

请求次数只用于并发和风控统计。

模型白名单只用于准入，不改变 quota 单位。

5 小时窗口和周窗口只用于限制用量消耗速度。

并发槽位只用于限制同时在途的同步请求数量。

套餐用量耗尽后不自动从钱包扣款。

套餐不通过修改用户全局 `group` 来改变钱包流量路由。

套餐不覆盖未纳入的协议形状。

异步任务一期不占用附带令牌并发设计中的同步槽位，是否纳入 Coding Plan 的窗口计数需要单独确认。

### 2.3 协议范围

首期只接受三类协议形状。

- `/v1/messages`
- `/v1/responses`
- `/v1/chat/completions`

协议入口需要识别为 Coding Plan 专用令牌或 Coding Plan 绑定的用户订阅。

非上述路径的调用不自动享受 Coding Plan 订阅额度。

新建管理接口只能使用以下前缀之一。

- `/api/agent/*`
- `/api/apiduo/*`
- `/mcp`
- `/v1/apiduo/*`

用户侧 Coding Plan 管理接口统一使用 `/api/apiduo/*`。

产生上游请求的处理继续走回环 `/v1/*`。

只读派生信息优先通过进程内导出函数提供。

只增加常量时使用同包新的 `apiduo_*.go` 文件。

### 2.4 模型白名单

模型白名单支持前缀通配。

`claude-sonnet-*` 表示匹配以 `claude-sonnet-` 开头的模型。

白名单匹配必须使用规范化后的模型名。

模型名规范化规则、大小写规则、别名映射和供应商前缀处理目前材料未提供，列为待确认项。

Lite 不包含 `claude-opus-*`。

Pro 和 Max 使用同一组白名单。

白名单只决定订阅是否可以承担本次请求。

白名单外请求不能消耗订阅 quota。

白名单外请求是否可以继续走钱包，取决于 Coding Plan 产品入口策略。默认建议在 Coding Plan 专用令牌上直接拒绝，避免绕过模型限制。

## 3. 计价与定价

### 3.1 quota 唯一真值

现有订阅实例使用以下字段表达额度。

| 字段 | 作用 |
| --- | --- |
| `UserSubscription.AmountTotal` | 订阅总 quota |
| `UserSubscription.AmountUsed` | 已预扣或已结算使用 quota |
| `SubscriptionPreConsumeRecord.PreConsumed` | 单次请求预扣 quota |
| `SubscriptionPreConsumeRecord.Status` | 预扣记录状态，当前材料显示 `consumed` 或 `refunded` |

月度额度判定使用 `AmountTotal - AmountUsed`。

窗口额度使用新增的独立计数，不替代 `AmountUsed`。

月总额和窗口计数都应以同一个 quota 数值作为输入。

窗口计数不能换成请求次数。

并发槽位不进入 `AmountUsed`，也不进入价格公式。

### 3.2 定价公式

定义如下。

- `F` 是月等值额度。
- `P` 是用户月费。
- `c` 是上游成本与公开标价折算后的成本比例。
- `g` 是目标毛利率。

安全约束为：

`F ≤ (1−g)·P/c`

满额成本为：

`满额成本 = F × c`

毛利率为：

`毛利率 = 1 − F×c/P`

当前 `channel` 没有成本字段。

因此 `c` 不能从现有渠道配置直接计算。

首期使用 `F≈P` 作为产品起点。

### 3.3 档位表

| 档位 | 月费 | 月等值额度 | 5h 窗口上限 | 周窗口上限 | 并发槽位 | 模型白名单 |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| Lite | ¥39/月 | ¥45 | ¥4 | ¥16 | 2 | `claude-sonnet-*`、`codex*`、`gpt-5-mini*`、`kimi-k2*`、`glm-4*`、`deepseek-*`、`minimax-*`，不含 `claude-opus-*` |
| Pro | ¥99/月 | ¥120 | ¥12 | ¥45 | 4 | `claude-opus-*`、`claude-sonnet-*`、`gpt-5*`、`gpt-6*`、`codex*`、`kimi-k2*`、`glm-4*`、`deepseek-*`、`minimax-*` |
| Max | ¥199/月 | ¥260 | ¥30 | ¥100 | 8 | 与 Pro 相同，全部列出的白名单 |

所有 quota 换算沿用站点现有换算配置。

方案不创建新的 quota 单位。

### 3.4 毛利示例

假设：

- `c≈0.45`
- `P=99`
- `g=40%`

则：

`F ≤ (1−0.4)×99/0.45 = 132`

Pro 采用 `F=120`，低于理论上限 132。

其安全垫为 12 个额度单位。

若用户满额使用，成本为：

`120×0.45=54`

毛利率为：

`1−120×0.45/99≈45.45%`

该示例只用于说明公式。

真实 `c` 需要从上游账单和模型实际用量中校准。

### 3.5 窗口经验值

首期经验值沿用以下比例。

- 5 小时上限约为月额度的 8% 至 10%。
- 周上限约为月额度的 35% 至 40%。

示例档位中 Lite 的 `¥4/¥45` 约为 8.9%，`¥16/¥45` 约为 35.6%。

Pro 的 `¥12/¥120` 为 10%，`¥45/¥120` 为 37.5%。

Max 的 `¥30/¥260` 约为 11.5%，`¥100/¥260` 约为 38.5%。

Max 的 5 小时比例略高于经验区间，需要上线后观察。

### 3.6 c 的校准流程

P2 建立真实成本采集。

至少记录以下维度。

- 用户订阅档位。
- 请求模型。
- 协议形状。
- 上游渠道。
- 请求预扣 quota。
- 最终结算 quota。
- 上游账单中的输入、输出、缓存读取和缓存创建用量。
- 上游实际金额或可复算成本。
- 是否发生退款或上游失败。

运行 20 至 30 名真实用户，持续 2 至 4 周。

按模型和渠道计算实际成本占比。

对高价模型单独计算 `c`，不能只使用全局平均值。

如果平均值满足毛利目标，但单个模型穿透风险较高，需要为模型增加成本闸门或下调该模型的白名单额度。

## 4. 现状证据

### 4.1 订阅计划和实例字段

`model/subscription.go` 的 `UserSubscription` 当前包含：

- `AmountTotal`
- `AmountUsed`
- `StartTime`
- `EndTime`
- `Status`
- `Source`
- `LastResetTime`
- `NextResetTime`
- `UpgradeGroup`
- `PrevUserGroup`
- `DowngradeGroup`
- `AllowWalletOverflow`

当前 `UserSubscription` 没有模型白名单、协议白名单、窗口计数或并发槽位字段。

`model/subscription.go` 的 `SubscriptionPreConsumeRecord` 当前保存：

- `RequestId`
- `UserId`
- `UserSubscriptionId`
- `PreConsumed`
- `Status`
- `CreatedAt`
- `UpdatedAt`

该记录通过 `request_id` 做幂等查询。

### 4.2 适用范围现状

`model/subscription.go` 的 `HasActiveUserSubscription` 只检查用户是否存在满足以下条件的订阅：

- `user_id`
- `status = active`
- `end_time > now`

该函数不接收模型名、协议路径或令牌 ID。

`service/billing_session.go` 的 `NewBillingSession` 在默认或 `subscription_first` 路径中先调用 `model.HasActiveUserSubscription`。

之后调用 `trySubscription`。

`trySubscription` 构造 `SubscriptionFunding` 时传入 `relayInfo.GetBillingModelName()`。

`service/funding_source.go` 的 `SubscriptionFunding` 保存 `modelName`。

但是 `model/subscription.go` 的 `PreConsumeUserSubscription` 接收 `modelName string` 参数后，函数体完全没有使用该参数。

这说明当前传入模型名不会影响订阅选择。

### 4.3 额度重置现状

`model/subscription.go` 的 `calcNextResetTime` 支持：

- daily
- weekly
- monthly
- custom

daily、weekly、monthly 都按日历边界计算。

计算使用 `base.Location()`。

weekly 对齐到下一个周一零点。

monthly 对齐到下一个月第一天零点。

`model/subscription.go` 的 `maybeResetUserSubscriptionWithPlanTx` 在窗口到期后把整个 `sub.AmountUsed` 设置为 `0`。

该行为无法同时表达月总额、5 小时窗口和周窗口。

`ResetDueSubscriptions` 只处理 `next_reset_time` 到期的订阅实例。

### 4.4 订阅选择和预扣现状

`model/subscription.go` 的 `PreConsumeUserSubscription` 查询活跃订阅时使用：

- `user_id = ?`
- `status = active`
- `end_time > now`

排序为 `end_time asc, id asc`。

函数逐个加载计划。

函数调用 `maybeResetUserSubscriptionWithPlanTx`。

若 `AmountTotal > 0`，使用 `AmountTotal - AmountUsed` 检查剩余额度。

只要某个订阅剩余额度足以覆盖本次 `amount`，就创建 `SubscriptionPreConsumeRecord` 并增加 `AmountUsed`。

该实现是按订阅实例选择额度。

模型白名单和窗口闸门尚未接入该循环。

### 4.5 资金来源现状

`service/billing_session.go` 的 `NewBillingSession` 支持：

- `subscription_only`
- `wallet_only`
- `wallet_first`
- `subscription_first`

`subscription_first` 在订阅预扣返回 `ErrorCodeInsufficientUserQuota` 时，调用 `model.UserActiveSubscriptionsAllowWalletOverflow`。

`model/subscription.go` 的 `UserActiveSubscriptionsAllowWalletOverflow` 只要发现任意活跃订阅的 `allow_wallet_overflow = false`，就返回不允许钱包回退。

`model/subscription.go` 的 `CreateUserSubscriptionFromPlanTx` 中，计划的 `AllowWalletOverflow` 为 `nil` 时默认设置为 `true`。

因此未明确设置该字段的历史计划不会自动变为严格不回退。

`service/funding_source.go` 的 `SubscriptionFunding.PreConsume` 忽略接口传入的 `amount` 参数，使用构造时保存的 `s.amount`。

`SubscriptionFunding.Refund` 通过 `requestId` 调用带事务的幂等退款逻辑，并使用重试。

### 4.6 购买次数现状

`model/subscription.go` 的 `CountUserSubscriptionsByPlan` 按 `user_id` 和 `plan_id` 直接计数。

查询没有 `status` 条件。

查询没有 `end_time` 条件。

`model/subscription.go` 的 `CreateUserSubscriptionFromPlanTx` 在 `MaxPurchasePerUser > 0` 时再次按 `user_id` 和 `plan_id` 直接计数。

该查询同样没有排除已过期订阅。

因此 `MaxPurchasePerUser=1` 是否会永久挡住续费，取决于购买流程是否另有清理或计划逻辑。

仅根据附带代码，已过期记录仍会被计入。

### 4.7 订单和自动续费现状

附带材料确认 `CompleteSubscriptionOrder` 是一次性订单完成流程。

材料没有显示自动续费订阅、支付授权保存或周期扣款任务。

因此当前方案按一次性购买设计。

是否存在仓库其他位置的自动续费实现，材料无法确认。

### 4.8 并发设计现状

附带设计稿 `docs/apiduo/user-inflight-and-token-rate-limit-2026-11-21.md` 尚未落码。

现有设计约束对象是 `token_id`。

同步请求从准入到响应写完占用一个槽位。

异步任务一期不占槽。

令牌级 key 为：

`concurrency:token:{token_id}`

准入使用 Redis Lua。

脚本先执行 `ZREMRANGEBYSCORE key -inf now`。

脚本再读取 `ZCARD`。

当数量小于上限时使用 `ZADD key now+ttl request_id`。

释放使用 `ZREM`。

续租使用 `ZADD XX`。

时间源使用 Redis `TIME`。

该设计没有订阅级槽位。

### 4.9 账户和全局分组现状

`model/subscription.go` 的 `CreateUserSubscriptionFromPlanTx` 在计划配置 `UpgradeGroup` 时，会读取当前用户组并更新 `users.group`。

`UserSubscription` 保存 `PrevUserGroup` 和 `DowngradeGroup`。

因此 `UpgradeGroup` 会影响用户全局分组。

该行为不适合作为 Coding Plan 的模型白名单机制。

## 5. 核心改造设计

### 5.1 白名单

#### 5.1.1 数据模型

在 `SubscriptionPlan` 增加以下拟议字段。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `CodingEnabled` | `bool` | 是否为 Coding Plan 计划 |
| `CodingProtocols` | `[]string` 或序列化文本 | 允许的协议形状 |
| `CodingModelPrefixes` | `[]string` 或序列化文本 | 模型前缀白名单 |
| `CodingConcurrencyLimit` | `int` | 订阅级并发槽位 |
| `CodingWindow5hQuota` | `int64` | 5 小时窗口 quota |
| `CodingWindowWeekQuota` | `int64` | 周窗口 quota |

`SubscriptionPlan` 现有字段（`model/subscription.go`）：`PriceAmount`、`Currency`、`DurationUnit`、`DurationValue`、`CustomSeconds`、`Enabled`、`SortOrder`、`AllowBalancePay`、`AllowWalletOverflow`、`StripePriceId`、`CreemProductId`、`WaffoPancakeProductId`、`MaxPurchasePerUser`、`UpgradeGroup`、`DowngradeGroup`、`TotalAmount`、`QuotaResetPeriod`、`QuotaResetCustomSeconds`。拟议的 `Coding*` 字段以 `// APIDUO:coding-plan:BEGIN/END` 标记块追加在结构体字段末尾（不插进上游字段对齐组中间，见 `docs/apiduo/CONVENTIONS.md`「新增条目不能插在上游两组之间」）；列表序列化沿用仓库的 JSON 约定（`common.Marshal` / `common.Unmarshal`），数据库需兼容 SQLite、MySQL、PostgreSQL。

购买时把计划快照字段复制到 `UserSubscription`，避免计划后续编辑改变已购买订阅的语义。

拟议的实例字段如下。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `CodingEnabled` | `bool` | 实例是否启用 Coding Plan 规则 |
| `CodingProtocols` | `[]string` 或序列化文本 | 购买时的协议快照 |
| `CodingModelPrefixes` | `[]string` 或序列化文本 | 购买时的模型前缀快照 |
| `CodingConcurrencyLimit` | `int` | 购买时的并发快照 |
| `CodingWindow5hQuota` | `int64` | 购买时的 5 小时上限 |
| `CodingWindowWeekQuota` | `int64` | 购买时的周上限 |

如果采用 JSON 文本保存列表，必须遵守根模块 JSON wrapper 规则，使用 `common.Marshal` 和 `common.Unmarshal`。

数据库兼容性需要覆盖 SQLite、MySQL 和 PostgreSQL。

#### 5.1.2 白名单匹配

在 `model/subscription.go` 的预扣循环中增加以下判断顺序。

1. 查询当前订阅的计划快照。
2. 判断 Coding Plan 是否开启。
3. 判断协议路径是否在 `CodingProtocols`。
4. 判断规范化模型名是否匹配任意 `CodingModelPrefixes`。
5. 通过窗口闸门。
6. 通过订阅级并发闸门。
7. 通过月总额检查。
8. 创建预扣记录并增加 `AmountUsed`。

白名单外模型不能尝试消耗该 Coding Plan 订阅。

多个活跃订阅并存时，应继续按 `end_time asc, id asc` 遍历，但每个订阅都先单独执行白名单和窗口判断。

如果所有匹配订阅都额度不足，返回订阅额度不足。

如果存在活跃订阅但没有一个匹配当前模型和协议，应返回 Coding Plan 模型不支持错误。

错误码必须映射为 `403`，并设置跳过重试选项。

#### 5.1.3 白名单伪代码

```text
for subscription in activeSubscriptions ordered by end_time asc, id asc:
    plan = loadPlan(subscription.PlanId)

    if plan.CodingEnabled:
        if request.protocol not in subscription.CodingProtocols:
            continue
        if not prefixMatch(request.model, subscription.CodingModelPrefixes):
            continue

    if not reserveWindows(subscription, request.quota):
        continue

    if not hasMonthlyQuota(subscription, request.quota):
        rollbackWindowReservation()
        continue

    createPreConsumeRecord(requestId, subscription.Id, request.quota)
    incrementAmountUsed(subscription.Id, request.quota)
    reserveSubscriptionConcurrency()
    return subscription

return quota_or_model_scope_error
```

窗口预扣和订阅数据库事务之间的回滚顺序需要通过实现确定。

必须避免窗口已经成功预扣、数据库事务失败后计数永久占用。

### 5.2 短时间窗口上限

#### 5.2.1 目标语义

每个 Coding Plan 订阅同时受三种 quota 限制。

- 月总额限制由 `AmountTotal - AmountUsed` 表达。
- 5 小时滚动窗口限制由 Redis 计数表达。
- 周滚动窗口限制由 Redis 计数表达。

三者都按 quota 数量计量。

同一请求必须同时满足三者。

窗口拒绝不改变 `AmountUsed`。

预扣成功后，请求进入在途状态。

请求成功后按最终结算差额回冲。

请求失败或取消后退回预扣量。

#### 5.2.2 数据模型

数据库中的 `UserSubscription` 增加窗口配置快照字段。

窗口使用记录建议采用独立模型，避免把滚动窗口状态塞入 `AmountUsed`。

拟议的 `SubscriptionWindowReservation` 字段如下。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `Id` | `int` | 主键 |
| `RequestId` | `string` | 幂等请求标识 |
| `UserSubscriptionId` | `int` | 订阅实例 |
| `WindowType` | `string` | `5h` 或 `week` |
| `ReservedQuota` | `int64` | 预扣 quota |
| `SettledQuota` | `int64` | 最终结算 quota |
| `ReservedAt` | `int64` | 预扣时间 |
| `Status` | `string` | reserved、settled、refunded |
| `CreatedAt` | `int64` | 创建时间 |
| `UpdatedAt` | `int64` | 更新时间 |

该模型主要用于恢复、审计和补偿。

Redis 是实时闸门真值。

数据库记录用于防止进程崩溃后无法判断如何回冲。

是否需要保留每个请求的窗口记录，取决于吞吐量和运营审计要求，当前列为待确认项。

#### 5.2.3 Redis key

订阅级 5 小时窗口建议使用：

`coding:window:5h:subscription:{user_subscription_id}`

订阅级周窗口建议使用：

`coding:window:week:subscription:{user_subscription_id}`

推荐使用 sorted set。

成员为 `request_id` 或 `request_id:reservation_id`。

score 保存该请求的归窗时间或过期边界。

额外使用 hash 保存预扣 quota。

例如：

- `coding:window:5h:subscription:{id}:quota`
- `coding:window:week:subscription:{id}:quota`

如果采用单 key 保存成员和 quota，需要保证 Lua 脚本可以原子读取和删除。

key 必须包含版本号或命名空间版本，便于未来迁移。

Redis key 中不能放入用户密钥原文。

#### 5.2.4 时间和归窗

窗口时间统一使用 Redis `TIME`。

应用节点不能使用本地 `time.Now()` 作为准入时间。

5 小时窗口使用滚动窗口。

周窗口需要先确定是自然周滚动窗口还是固定周边界。

基线中使用“周窗口”并提供经验值，但现有订阅 Reset 是周一零点日历边界。

本方案建议 Coding Plan 周窗口使用滚动 7×24 小时，避免多节点时区和周一零点竞争。

如果运营要求自然周，必须固定一个统一时区，建议 UTC，并在所有节点使用同一时区。

服务器本地时区不能作为业务窗口时区。

跨窗口在途请求按预扣时刻归窗。

请求在窗口边界之后完成，最终结算仍回冲到预扣时刻所属窗口。

窗口预扣记录必须保存归窗时间和窗口版本。

#### 5.2.5 Redis Lua 原子计数

准入脚本需要完成以下动作。

1. 通过 Redis `TIME` 获取当前时间。
2. 删除已过期的窗口成员。
3. 汇总当前窗口已占用 quota。
4. 检查当前 quota 加本次请求 quota 是否超过上限。
5. 在两个窗口都通过时，同时写入两个窗口的预扣成员。
6. 返回成功、当前使用量和剩余量。

两个窗口必须在一个 Lua 脚本中完成，避免只成功一个窗口。

伪代码如下。

```text
now = redis.call("TIME")
expireBefore5h = now - 5h
expireBeforeWeek = now - 7d

removeExpired(5hKey, expireBefore5h)
removeExpired(weekKey, expireBeforeWeek)

used5h = sumQuota(5hKey)
usedWeek = sumQuota(weekKey)

if used5h + amount > limit5h:
    return WINDOW_5H_EXCEEDED

if usedWeek + amount > limitWeek:
    return WINDOW_WEEK_EXCEEDED

addReservation(5hKey, requestId, now, amount)
addReservation(weekKey, requestId, now, amount)

return OK, used5h + amount, usedWeek + amount
```

生产脚本不能使用不可控的全量 `ZRANGE` 扫描。

可采用 Redis hash 加累计值，并在释放时扣减。

累计值方案必须配合幂等 reservation 状态，防止重复退款造成负数。

最终实现应在压测中验证 100 个并发请求不会超过窗口上限。

#### 5.2.6 预扣、结算和退款

预扣成功后，写入窗口 reservation。

之后调用现有订阅预扣流程。

如果数据库预扣失败，必须释放两个窗口的 reservation。

如果上游响应成功但最终用量低于预扣量，执行窗口回冲和订阅额度退款。

如果最终用量高于预扣量，先检查月总额和窗口剩余是否允许补扣。

补扣不能绕过窗口限制。

如果补扣失败，应按现有计费失败路径处理，不能静默增加欠费。

请求失败时执行全额退款。

退款必须按 `request_id` 幂等。

`model/subscription.go` 的 `RefundSubscriptionPreConsume` 已经提供订阅预扣退款入口。

`service/funding_source.go` 的 `SubscriptionFunding.Refund` 使用该入口并进行重试。

窗口退款需要有同样的幂等保护。

建议 reservation 状态转换为：

`reserved → settled`

或：

`reserved → refunded`

重复 settlement 或退款返回成功但不重复扣减。

#### 5.2.7 跨窗口在途请求

请求在 `t0` 预扣成功时记录：

- Redis 服务器时间 `t0`
- 5 小时窗口版本
- 周窗口版本
- 预扣 quota
- request ID

请求在 `t1` 完成时，结算仍关联 `t0` 的窗口 reservation。

不能把长请求的结算量直接写入 `t1` 新窗口，避免跨零点时出现额度凭空增加或重复占用。

如果 reservation 超过 TTL 仍未完成，后台补偿任务需要扫描状态。

补偿任务的扫描周期、最大保留时间和人工处理入口待确认。

### 5.3 订阅级并发槽位

#### 5.3.1 约束对象

新增订阅级并发 key：

`concurrency:subscription:{user_subscription_id}`

令牌级 key 继续使用：

`concurrency:token:{token_id}`

两级都存在时，Coding Plan 请求必须同时通过令牌级和订阅级准入。

原因是令牌级限制共享密钥的冲击，订阅级限制一个用户订阅消耗的总并发。

订阅级取代令牌级会让共享 key 风控变弱，因此不采用取代关系。

#### 5.3.2 租约集合

两个 key 都使用 sorted set 租约集合。

成员为 `request_id`。

score 为租约过期时间。

准入 Lua 逻辑：

```text
now = redis.TIME
ZREMRANGEBYSCORE key -inf now
count = ZCARD key

if count >= limit:
    return CONCURRENCY_FULL

ZADD key now + ttl requestId
return OK
```

请求必须先完成两级原子准入，再进入上游调用。

如果一级成功、二级失败，需要释放一级。

更稳妥的实现是一个 Lua 脚本同时操作两个 key。

令牌级和订阅级的时间都使用 Redis `TIME`。

释放使用 `ZREM`。

续租使用 `ZADD XX`。

#### 5.3.3 生命周期

同步请求从准入开始，到响应写完释放槽位。

流式响应需要在最后一个 chunk 写完或连接明确关闭后释放。

上游错误、客户端断开和超时都必须进入释放路径。

租约 TTL 必须大于预计请求时间，并通过续租避免长时间流式请求被误清理。

异步任务一期不占用该同步槽位。

异步任务是否单独计数，列为待确认项。

#### 5.3.4 公平性

并发控制是先到先得，无排队。

槽满返回 `429`。

一个 key 不等于一个人一槽。

共享令牌的多个用户会竞争同一个令牌级集合。

同一用户拥有多个令牌时，可能占用多个令牌级槽位，但会受到订阅级总槽位限制。

单个令牌可持续抢占所有可用槽位，无法表达真实人员身份。

多号、共享 key 和转卖需要由风控规则补充识别。

并发上限必须设置天花板，建议首期不超过 1000。

### 5.4 资金来源与错误语义

#### 5.4.1 Coding Plan 资金策略

Coding Plan 令牌默认使用 `subscription_only` 语义。

`AllowWalletOverflow=false` 时，订阅额度不足直接返回错误。

不调用 `tryWallet`。

用户钱包余额不改变。

如果 Coding Plan 令牌被用于非 Coding Plan 模型，直接返回模型范围错误。

如果用户同时拥有普通订阅和 Coding Plan，Coding Plan 专用令牌不能自动切换到普通订阅。

普通钱包令牌继续遵循现有 `BillingPreference`。

#### 5.4.2 余额不足

月总额不足返回 `403`。

窗口超限返回 `429`。

模型或协议不在白名单返回 `403`。

并发槽位已满返回 `429`。

Redis 不可用时的降级策略必须明确。

默认建议 Coding Plan 采用 fail closed，返回 `503` 并标记为不可重试或短重试。

如果返回 `5xx`，必须确保 SDK 不会无限自动重试。

该策略需要与现有错误类型和重试选项核对后落码。

#### 5.4.3 关闭态行为

当 Coding Plan 开关关闭时：

- 现有普通订阅选择逻辑保持不变。
- 现有钱包回退逻辑保持不变。
- 现有 `AmountTotal` 和 `AmountUsed` 口径保持不变。
- 新增字段为空或默认值时不改变旧计划行为。
- 令牌级并发未启用时不影响普通流量。

关闭态必须有回归测试。

#### 5.4.4 `AllowWalletOverflow` 风险处理

`CreateUserSubscriptionFromPlanTx` 中计划字段为 `nil` 时默认 `true`。

Coding Plan 计划创建和发布时必须显式写入 `false`。

后台保存计划时不能把 `false` 序列化成缺失字段。

已购买实例以 `UserSubscription.AllowWalletOverflow` 快照为准。

如果历史 Coding Plan 实例存在字段默认为 `true`，迁移策略待确认。

### 5.5 渠道池与令牌

Coding Plan 使用独立渠道池。

渠道记录的 `group` 设置为 `coding`。

具体渠道表字段和管理入口材料未提供，待确认。

Coding Plan 令牌需要绑定以下信息。

- 令牌 ID。
- 用户 ID。
- Coding Plan 订阅 ID。
- 允许协议。
- 是否启用。
- 创建时间和过期时间。
- 撤销时间。
- 可选的风控状态。

令牌不通过 `UpgradeGroup` 改变用户全局 `group`。

请求路由先识别 Coding Plan 令牌，再将请求限制在 `group=coding` 的渠道池。

如果请求没有 Coding Plan 令牌，不进入 Coding Plan 渠道池。

上游请求继续通过回环 `/v1/*`。

模型白名单和协议闸门应在进入上游前完成。

## 6. 改动文件与挂接点清单

### 6.1 新增 apiduo 文件

| 文件 | 动作 | 说明 |
| --- | --- | --- |
| `model/apiduo_coding_plan.go` | 新增 | Coding Plan 快照、白名单匹配和窗口 reservation 模型 |
| `model/apiduo_coding_plan_store.go` | 新增 | 订阅级配置读取、幂等 reservation 和补偿查询 |
| `service/apiduo_coding_plan.go` | 新增 | Coding Plan 准入编排、错误映射和关闭态判断 |
| `service/apiduo_coding_window.go` | 新增 | Redis Lua 脚本注册、预扣、结算和退款 |
| `service/apiduo_subscription_concurrency.go` | 新增 | 订阅级租约集合和两级并发准入 |
| `router/apiduo_coding_plan.go` | 新增 | `/api/apiduo/*` 路由 |
| `controller/apiduo_coding_plan.go` | 新增 | 计划查询、订阅状态和令牌管理接口 |
| `common/apiduo_coding_plan.go` | 新增 | 只增加常量、错误码和协议枚举 |
| `middleware/apiduo_coding_plan.go` | 新增 | 令牌识别和请求上下文标记，具体挂载点待确认 |

### 6.2 上游文件标记块

| 文件 | 动作 | 说明 |
| --- | --- | --- |
| `model/subscription.go` | 增加一个 `APIDUO:coding-plan` 块 | 计划和实例快照、预扣过滤、窗口挂接点 |
| `service/billing_session.go` | 增加一个 `APIDUO:coding-plan` 块 | Coding Plan 资金来源和错误语义 |
| `service/funding_source.go` | 增加一个 `APIDUO:coding-plan` 块 | 窗口 reservation 与订阅退款联动 |
| 令牌校验入口文件 | 待确认 | 识别 Coding Plan 令牌并绑定订阅 |
| 渠道路由入口文件 | 待确认 | `group=coding` 渠道池选择 |

每个上游文件的 apiduo 标记块不超过 3 个。

不修改上游既有语义。

已有逻辑通过显式 Coding Plan 分支扩展。

若需要给 `UserBase` 增加字段，必须考虑 MAC 签名缓存全量击穿。

本方案优先把 Coding Plan 绑定信息放在独立令牌或订阅模型，暂不增加 `UserBase` 字段。

### 6.3 数据库变更

数据库变更必须同时支持 SQLite、MySQL 和 PostgreSQL。

需要覆盖：

- 新字段默认值。
- 列表序列化。
- 索引。
- 唯一约束。
- 旧数据升级。
- 重复启动迁移。
- 过期订阅已有数据。
- 预扣记录已有数据。

真实三数据库验证命令和版本在实现阶段记录。

当前材料没有提供数据库容器或版本信息。

## 7. 接口设计

### 7.1 获取 Coding Plan 计划

`GET /api/apiduo/coding-plans`

响应要点：

- 计划 ID。
- 计划标题。
- 月费。
- 月等值额度。
- 5 小时窗口上限。
- 周窗口上限。
- 并发槽位。
- 模型白名单。
- 支持协议。
- 是否可购买。
- 购买限制说明。

该接口只返回前端展示所需的派生信息。

不返回支付提供商私密字段。

### 7.2 创建购买订单

`POST /api/apiduo/coding-plans/{plan_id}/orders`

请求要点：

- `plan_id`
- 支付方式
- 幂等请求 ID

响应要点：

- 订单 ID。
- 交易号。
- 支付状态。
- 需要跳转的支付信息。

重复请求必须根据交易号或幂等 ID 返回同一订单结果。

自动续费字段是否需要存在，待确认。

### 7.3 获取用户 Coding Plan 状态

`GET /api/apiduo/coding-plan`

响应要点：

- 当前有效订阅 ID。
- 计划标题。
- `AmountTotal`。
- `AmountUsed`。
- 月总额剩余。
- 5 小时窗口已用和剩余。
- 周窗口已用和剩余。
- 并发上限。
- 当前在途请求数。
- 允许协议。
- 模型白名单。
- 订阅开始和结束时间。
- 钱包回退是否允许。
- 令牌列表摘要。

窗口实时值从 Redis 派生。

Redis 不可用时返回明确状态，不伪造剩余值。

### 7.4 创建专用令牌

`POST /api/apiduo/coding-plan/tokens`

请求要点：

- 订阅 ID。
- 可选令牌名称。
- 可选过期时间。
- 允许协议范围，若为空则继承计划。

响应要点：

- 令牌 ID。
- 令牌明文只返回一次。
- 令牌掩码。
- 绑定订阅 ID。
- 状态。
- 过期时间。

令牌明文不能写入日志或审计事件。

令牌是否支持多个订阅绑定，待确认。

### 7.5 撤销专用令牌

`POST /api/apiduo/coding-plan/tokens/{token_id}/revoke`

响应要点：

- 令牌 ID。
- 撤销状态。
- 撤销时间。

撤销后新请求必须立即拒绝。

在途请求是否继续完成，沿用通用令牌撤销语义，待确认。

### 7.6 管理窗口和并发状态

`GET /api/apiduo/coding-plan/usage`

响应要点：

- 订阅 ID。
- 查询时间。
- 月额度。
- 5 小时窗口值。
- 周窗口值。
- 并发槽位使用数。
- 活跃 reservation 数。
- 最近错误原因统计。

该接口属于只读派生接口。

读取优先使用进程内导出函数和 Redis 状态，不产生回环上游请求。

### 7.7 错误响应

错误响应沿用现有 API 错误结构。

建议错误语义如下。

| 场景 | HTTP | 是否重试 |
| --- | ---: | --- |
| 模型不在白名单 | 403 | 否 |
| 协议不支持 | 403 | 否 |
| 月额度不足 | 403 | 否 |
| 5 小时窗口超限 | 429 | 是，等待窗口释放 |
| 周窗口超限 | 429 | 是，等待窗口释放 |
| 并发槽满 | 429 | 是，退避后重试 |
| Redis 计数不可用 | 503 或明确服务不可用码 | 按客户端策略 |
| 订阅不存在 | 403 | 否 |
| 令牌已撤销 | 401 或 403 | 否 |

具体错误码常量名称待确认。

## 8. 风控与防滥用

### 8.1 多号

同一支付主体、设备特征、网络段和使用行为需要建立关联信号。

不能仅依赖用户 ID。

关联信号应只用于风控评分，不直接改变 quota 真值。

高风险账户可以限制购买、暂停令牌或要求人工审核。

风控事件不能记录密钥明文、密码、验证代码或可用认证令牌。

### 8.2 共享 key

按令牌级并发限制共享 key 的瞬时冲击。

按订阅级并发限制单一订阅的总在途量。

同一个令牌被多个 IP 或多个用户代理同时使用时，增加风险分。

不能把一个令牌简单等同于一个自然人。

共享 key 的行为检测需要结合请求时间、模型、协议、IP、UA 和并发占用。

### 8.3 转卖

转卖特征包括：

- 多个不相关网络段长期共享一个令牌。
- 多个用户代理同时使用相同令牌。
- 5 小时窗口持续接近上限。
- 并发长期保持满载。
- 多个账户购买相同档位并具有一致行为模式。
- 请求模型集中在高成本模型。

触发风控后可执行：

- 限制新令牌创建。
- 缩短令牌有效期。
- 暂停账户。
- 保留已购买订阅但阻断高风险令牌。
- 要求人工核验。

运营规则和处罚层级待确认。

### 8.4 预约并发公平性

并发准入先到先得，无排队。

Redis `TIME` 是排序依据。

不根据客户端声明的优先级插队。

槽满返回 `429`。

租约超时自动释放，避免客户端崩溃永久占槽。

一个 key 不等于一人一槽，因此风控仍需识别共享和转卖。

## 9. 已知坑与代码证据

### 9.1 `MaxPurchasePerUser` 会把过期订阅计入

`model/subscription.go` 的 `CountUserSubscriptionsByPlan` 没有过滤 `status` 和 `end_time`。

`model/subscription.go` 的 `CreateUserSubscriptionFromPlanTx` 内部计数也没有过滤 `status` 和 `end_time`。

如果 `MaxPurchasePerUser=1`，历史过期记录仍可能使后续购买失败。

验收必须覆盖：

- 一次有效订阅后购买失败。
- 订阅过期后是否允许续费。
- 取消后是否允许重新购买。
- 同一事务并发购买是否仍只创建允许数量。

修复方案待产品确认是按历史购买次数限制，还是按当前有效订阅限制。

### 9.2 自动续费未被材料证明存在

附带材料确认 `CompleteSubscriptionOrder` 是一次性订单。

材料没有提供自动续费实现证据。

不能在方案中假设存在自动续费。

如果需要自动续费，需要新增支付授权、扣款失败、重试和取消语义。

### 9.3 零额度和窗口超限不能返回 5xx

零额度返回 `403`。

窗口超限返回 `429`。

并发槽满返回 `429`。

错误必须带跳过自动重试的选项，或使用客户端不会将其当作可重试服务故障的错误类型。

### 9.4 Claude Code 的 prompt cache 口径

Claude Code 依赖 prompt cache。

`cache_read` 和 `cache_creation` 的计费口径必须逐项对照上游账单。

如果预扣只按普通输入输出 token 估算，可能低估成本。

如果结算只读取一个总 token 字段，可能无法正确反映缓存创建和缓存读取成本。

该事项属于运营前置项和高风险项。

### 9.5 `AllowWalletOverflow` 默认值

`model/subscription.go` 的 `CreateUserSubscriptionFromPlanTx` 在计划 `AllowWalletOverflow == nil` 时设置为 `true`。

Coding Plan 创建计划时必须显式设置 `false`。

`service/billing_session.go` 的 `NewBillingSession` 在订阅预扣不足后调用 `model.UserActiveSubscriptionsAllowWalletOverflow`。

只要存在一个活跃严格订阅，该函数就阻断钱包回退。

需要确认 Coding Plan 与普通订阅并存时，该全局用户级判断是否符合产品要求。

### 9.6 预扣函数忽略模型名

`model/subscription.go` 的 `PreConsumeUserSubscription` 参数包含 `modelName`。

函数体没有使用 `modelName`。

`service/funding_source.go` 的 `SubscriptionFunding` 也会把模型名传入该函数。

因此现状并不能实现模型白名单。

### 9.7 Reset 清零整个 `AmountUsed`

`model/subscription.go` 的 `maybeResetUserSubscriptionWithPlanTx` 在到期后把 `AmountUsed` 设置为零。

该行为只能表达单一周期额度。

直接复用会把月总额和短窗口混为一体。

Coding Plan 必须使用独立窗口计数。

### 9.8 本地时区

`model/subscription.go` 的 `calcNextResetTime` 使用 `base.Location()`。

多节点使用不同本地时区时，现有日历边界可能不一致。

Coding Plan 窗口必须使用 Redis `TIME`。

自然周模式必须明确统一时区。

### 9.9 多订阅并存

`PreConsumeUserSubscription` 按 `end_time asc, id asc` 遍历多个活跃订阅。

窗口和并发准入需要与订阅选择顺序协同。

一种订阅窗口不足时，可以继续尝试下一个匹配订阅。

如果先占用一个订阅的窗口，后续月总额失败，必须释放窗口。

如果一个请求跨多个订阅拆分扣费，当前 `SubscriptionPreConsumeRecord` 只有一个 `UserSubscriptionId`，材料未证明支持拆分。

首期建议单请求只选择一个订阅实例。

### 9.10 超高价模型穿透

Lite 排除 `claude-opus-*`，但其他允许模型仍可能成本很高。

`claude-sonnet-*` 也可能因长上下文和缓存创建产生高成本。

模型前缀白名单不能单独替代成本控制。

需要按模型和渠道采集成本。

必要时增加模型成本系数或按档位拆分白名单。

是否引入成本系数待确认。

### 9.11 Redis 故障

窗口和并发都依赖 Redis 原子操作。

Redis 故障时如果放行请求，会失去窗口和并发上限。

如果拒绝请求，会影响可用性。

首期建议 Coding Plan fail closed，并提供明确服务不可用响应。

Redis 恢复后需要确认 reservation 是否存在孤儿数据。

### 9.12 退款回冲

`SubscriptionFunding.Refund` 通过 request ID 幂等。

钱包退款 `IncreaseUserQuota` 是非幂等操作，不能无条件重试。

新增窗口退款必须具备 request ID 幂等状态。

上游响应、客户端断开、进程崩溃和数据库提交成功但响应丢失都要覆盖补偿。

### 9.13 缓存签名

用户和订阅缓存有 MAC 签名。

如果把 Coding Plan 字段加到 `UserBase`，会导致全量缓存击穿。

本方案优先使用独立订阅和令牌模型。

如最终必须扩展 `UserBase`，需要记录升级、回滚和缓存重建成本。

## 10. 分期落地与验收判据

### 10.1 P0

P0 目标是建立产品数据和关闭态兼容。

| 工作项 | 验收判据 |
| --- | --- |
| Coding Plan 计划字段 | 新计划可以保存模型前缀、协议、窗口上限和并发上限 |
| 购买快照 | 创建订阅后，计划修改不改变已有订阅快照 |
| 关闭开关 | 关闭态行为与改造前等价 |
| `AllowWalletOverflow` | Coding Plan 创建实例明确保存 `false` |
| 白名单函数 | 前缀匹配有表格测试，显式模型名和不匹配模型结果正确 |
| 错误语义 | 零额度为 `403`，不得返回 `5xx` |
| 订单流程 | 一次性订单完成后只创建一个订阅实例 |
| 购买次数 | 明确过期订阅是否计入，并有回归测试 |
| 接口骨架 | `/api/apiduo/coding-plans` 和状态接口可返回计划数据 |
| 三数据库迁移 | SQLite、MySQL、PostgreSQL 新库和旧库迁移可重复执行 |

### 10.2 P1

P1 目标是完成真实准入和核心限制。

| 工作项 | 验收判据 |
| --- | --- |
| 模型白名单接入预扣 | 白名单外模型不扣订阅 quota |
| 协议白名单 | `/v1/messages`、`/v1/responses`、`/v1/chat/completions` 按计划配置准入 |
| 月总额 | `AmountTotal` 不被窗口 Reset 清零 |
| 5 小时窗口 | 窗口内累计 quota 不超过计划上限 |
| 周窗口 | 周窗口累计 quota 不超过计划上限 |
| 原子窗口 | 并发 100 请求时，成功预扣总量不超过两个窗口上限 |
| 退款 | 请求失败后月总额和两个窗口都回冲 |
| 结算 | 最终用量低于预扣时回退差额，高于预扣时不绕过上限 |
| 跨边界 | 跨窗口完成的在途请求按预扣时刻归窗 |
| 订阅级并发 | 单订阅同时在途数不超过档位槽位 |
| 两级并发 | 令牌级和订阅级都启用时，必须同时通过 |
| 槽位释放 | 成功、失败、超时、客户端断开均释放租约 |
| 并发错误 | 槽满稳定返回 `429` |
| Redis 时间 | 多节点使用 Redis `TIME`，不使用应用本地时钟 |
| 回环路径 | 产生上游请求的处理使用 `/v1/*` |

### 10.3 P2

P2 目标是运营化和成本校准。

| 工作项 | 验收判据 |
| --- | --- |
| 成本采集 | 按模型、渠道和协议得到可复算成本 |
| 20 至 30 人试运行 | 连续运行 2 至 4 周并形成实际使用样本 |
| 定价校准 | 根据 `c` 和目标毛利重新评估档位 |
| 缓存口径 | Claude prompt cache 的读取和创建账单逐项对齐 |
| 风控规则 | 多号、共享 key、转卖具备可观测事件 |
| 运营查询 | 可查询月额度、窗口、并发、reservation 和退款状态 |
| Redis 故障 | 故障时行为符合 fail closed 策略，恢复后无永久占用 |
| 补偿任务 | 超时 reservation 能被发现、回冲或人工处理 |
| 审计 | 认证和风控日志不包含密钥、密码或可用令牌 |

## 11. 对抗审查

### 11.1 会在哪里坏：白名单遗漏和模型改名

模型供应商可能新增后缀或改变命名。

前缀规则可能误放行高价变体。

供应商也可能把旧模型名映射到新的高成本模型。

需要建立模型别名和成本观察机制。

模型不匹配时必须拒绝或进入明确的非 Coding Plan 路径，不能静默扣错订阅。

### 11.2 会在哪里坏：窗口跨时区和跨零点

多节点本地时钟不同会产生窗口边界差异。

周一零点自然周在不同地区也会不同。

长请求跨越窗口边界后，如果按完成时间入窗，会造成统计漂移。

必须使用 Redis `TIME`，并把 reservation 归档到预扣时刻。

### 11.3 会在哪里坏：退款回冲失败

上游失败后，窗口释放可能成功，数据库退款可能失败。

数据库退款成功后，进程可能在更新 reservation 前崩溃。

重复重试可能造成重复回退。

所有路径都要使用 request ID 幂等状态，并提供补偿扫描。

### 11.4 会在哪里坏：Redis 故障降级

放行会绕过窗口和并发约束。

拒绝会造成 Coding Plan 整体不可用。

恢复时如果没有 reservation 对账，可能产生永久占用或重复释放。

故障模式必须在上线前确定并演练。

### 11.5 会在哪里坏：高价模型穿透

Lite 排除 Opus 不代表其他模型成本安全。

Sonnet 的长上下文、缓存创建和输出长度都可能产生高成本。

仅按模型前缀和月额度控制可能无法保证毛利。

必须按模型采集真实 `c`，必要时增加成本分层。

### 11.6 会在哪里坏：购买和过期边界

`MaxPurchasePerUser` 当前把过期记录也计入。

支付完成和订阅创建之间可能发生重复回调。

订单一次性完成语义不能直接推导自动续费。

购买、续费、过期、取消和重复回调需要单独测试。

### 11.7 会在哪里坏：多订阅并存

现有预扣按 `end_time asc` 遍历。

窗口和并发按订阅维度后，先选哪个订阅会改变额度消耗。

如果不同订阅拥有不同白名单，遍历顺序必须稳定。

不能把一个请求拆到多个订阅，除非扩展预扣记录和退款模型。

### 11.8 会在哪里坏：共享 key 和公平性

一个令牌可能被多人共享。

先到先得只保证 Redis 事件顺序，不保证自然人公平。

某个共享 key 可能长期占满令牌级槽位。

订阅级槽位只能限制总量，不能识别真实人员。

需要结合风控信号和令牌分发策略。

### 11.9 会在哪里坏：缓存和快照不一致

计划被修改后，缓存中的旧计划可能继续被读取。

用户或订阅缓存签名失败时，若错误回退到默认放行，会造成模型和额度绕过。

应优先失败并重新读取数据库。

新增 `UserBase` 字段会带来全量缓存击穿和回滚成本。

### 11.10 会在哪里坏：错误被 SDK 重试

额度不足返回 `5xx` 会触发客户端自动重试。

窗口超限返回错误结构不明确时，客户端可能持续重试。

错误响应必须包含稳定错误码、HTTP 状态和跳过重试语义。

### 11.11 会在哪里坏：异步任务遗漏

令牌级设计稿一期不占异步槽。

如果异步任务仍消耗订阅 quota，却不受并发和窗口约束，可能成为绕过路径。

异步任务是否纳入 Coding Plan 必须在上线前定案。

### 11.12 会在哪里坏：上游账单字段变化

上游可能调整缓存字段、输入输出字段或模型价格。

如果只依赖固定字段解析，结算量可能错误。

运营必须保留原始上游用量快照和可重算信息。

## 12. 待确认项

### 12.1 代码结构

- `SubscriptionPlan` 的完整定义和数据库标签位置。
- 令牌模型、令牌鉴权入口和令牌撤销入口。
- 渠道模型中 `group` 字段和渠道池选择函数。
- `/v1/messages`、`/v1/responses`、`/v1/chat/completions` 的统一路由挂接点。
- `CompleteSubscriptionOrder` 的完整调用链。
- 现有错误码常量和 `types.NewAPIError` 的状态映射。
- Redis 客户端封装、Lua 脚本加载方式和连接故障语义。
- 现有任务调度器和订阅过期、重置任务的执行时区。

### 12.2 产品规则

- 周窗口采用滚动 7×24 小时，还是统一时区下的自然周。
- Coding Plan 令牌是否允许绑定多个订阅。
- 同一用户是否允许同时持有多个 Coding Plan。
- 多个 Coding Plan 的窗口和并发是否分别计算。
- Coding Plan 令牌调用白名单外模型时，是否直接拒绝还是允许钱包路径。
- 普通订阅与 Coding Plan 并存时，钱包回退是否仍按用户级 `UserActiveSubscriptionsAllowWalletOverflow` 判断。
- 过期订阅是否计入 `MaxPurchasePerUser`。
- 取消订阅是否释放购买次数。
- 是否需要自动续费。
- 异步任务是否计入窗口和并发。
- 流式请求断开后的最终用量如何获取。
- reservation 补偿任务的最大保留时间和人工处理流程。
- Redis 故障时是否统一 fail closed。
- Redis 故障返回 `503` 时客户端是否会自动重试。
- 是否需要按模型成本设置额外系数。
- 是否允许运营临时调整窗口和并发快照。

### 12.3 成本和账单

- `channel` 是否计划新增成本字段。
- 上游公开标价和真实账单的可用数据源。
- `cache_read` 和 `cache_creation` 在各协议中的统一字段。
- Claude Code prompt cache 的真实计价规则。
- Codex、Cline、Cursor 请求的最终用量字段。
- 上游失败、超时和部分响应的计费口径。
- 月费、quota 与人民币金额的现有换算配置位置。
- 毛利计算是否包含支付手续费、Redis 成本和风控成本。

### 12.4 数据库和运维

- SQLite、MySQL、PostgreSQL 的目标版本。
- 生产 Redis 版本、拓扑和故障转移方式。
- 现有迁移工具和回滚方式。
- 订阅缓存的 MAC 签名实现和缓存击穿监控。
- 运营是否需要查询原始窗口 reservation。
- 风控事件存储位置和保留周期。
- 是否已有 20 至 30 人试运行群体。
- 上线期间是否允许逐档位灰度。
- 价格或窗口调整是否影响已购买实例。
- 计划字段修改是否必须创建新版本而不能原地更新。