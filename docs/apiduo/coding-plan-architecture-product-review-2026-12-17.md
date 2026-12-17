---
- 评审时间:
  - 第一轮（sol/high）: 2026-12-17 10:09 – 10:19 (GMT+8)
  - 第二轮（deep, astra/xhigh）: 2026-12-17 10:23 – 10:43 (GMT+8)
- 评审工具: codex exec（codex-cli 0.177.3，同一份 168.5KB 单请求任务书、只读）
  - 第一轮: `-s read-only -m gpt-6.2-sol -c model_reasoning_effort=high`，exit 0，in 72311 / out 15973 tokens，9m58s
  - 第二轮: `-p deep -s read-only`（gpt-6.3-astra, xhigh），exit 0，in 77314 / out 16112 tokens，19m34s
- 基线: HEAD f14a417f9 + 工作区 Coding Plan P0 未提交改动（34 项 status）
- 材料: docs/apiduo/coding-plan-codex-claude-design.md 全文、docs/apiduo/tokenplan-package-distillation.md 全文、P0 关键代码全文（pkg/apiduo/codingplan、model/apiduo_coding_plan.go、controller/apiduo_coding_plan.go、model/subscription.go 摘录）
- 性质: 只读评审，未修改仓库任何文件（两轮前后 git status 逐行比对一致）
- 评审要求: 产品方案评审 + 架构评审 + 冲突清单 + 修复清单；对抗审查，每条须给「触发路径→影响→最小修复」
- 范围说明（2026-12-17 10:24 用户指示）: 合规不作为待办项 —— 境内/境外套餐模型由运营侧控制，均按合规运营处理；两份报告中涉及合规路线的条目仅保留为原文记录，不进待办。

> 说明：「一、调度方核对与补充」「四、两档对比与待办优先级」是主调度核对记录，不属于 Codex 原文；
> 「二」「三」为两轮 Codex 最终输出全文，未改动。
---

## 一、调度方核对与补充

### 1.1 抽查核实为真的 Codex 结论

| Codex 结论 | 核实证据 |
|---|---|
| Coding 购买仍会修改用户全局 `group` | `model/subscription.go:527` 的 `CreateUserSubscriptionFromPlanTx` 在写快照之前就会按 `plan.UpgradeGroup` 更新 `users.group`；设计稿 §5.2.4（`不要通过 UpgradeGroup 修改 users.group`）、§6.9.4（`Coding Plan 不通过 UpgradeGroup 做降级`）、§11.1（`不做通过 UpgradeGroup 改变用户全局分组`）明确禁止 |
| 关闭 Coding 后计划行残留 `allow_wallet_overflow=false` | `controller/apiduo_coding_plan.go` 的 `AdminUpdateCodingPlan` 仅在 `cfg.Enabled` 时写 `allow_wallet_overflow=false`，关闭时未恢复 |
| 状态接口的计划标题读实时计划表 | 同文件 `UserGetCodingPlanStatus` 用 `sub.PlanId` 反查 `subscription_plans.title`，未取快照 |
| 版本号同秒可重复 | `coding_version = "v" + Unix 秒` |
| 状态视图缺 5h/周窗口已用、并发占用、令牌摘要 | `CodingPlanCurrentView` 只有额度、快照配置、有效期、版本 |
| 收尾缓冲两列只进模型、接口不可读写 | `updateCodingPlanRequest` / 三个 View 均无 `CodingClosingBuffer*` 字段 |
| `MaxPurchasePerUser` 计入过期订阅 | `CountUserSubscriptionsByPlan`（`model/subscription.go:456`）与 `CreateUserSubscriptionFromPlanTx` 的计数均无 `status` / `end_time` 条件 |
| `PreConsumeUserSubscription` 忽略 `modelName`、会先跑 `maybeResetUserSubscriptionWithPlanTx` | `model/subscription.go:1366` 起，1418 行调用 reset，`modelName` 参数未使用 |
| `GetActiveCodingUserSubscription` 取 `end_time asc, id asc` 最早到期 | `model/apiduo_coding_plan.go:123` |
| 设计稿 §14.2 `plan_kind='coding'` 与实际布尔字段不符 | 实际用 `SubscriptionPlan.CodingEnabled`，无 `plan_kind` 列 |

### 1.2 调度方补充（Codex 未点名或定级偏低）

1. **quota 单位与展示口径是 P0 级坑，不是低风险**（Codex 定为「低」）。`controller/apiduo_coding_plan.go` 的 `AdminUpdateCodingPlan` 直接写 `total_amount = req.TotalAmount`（原始 quota 整数），配置页「Monthly quota」也是裸整数输入；
   而上游订阅管理抽屉（`web/src/features/subscriptions/lib/plan-form.ts:77,101`）是「按展示货币编辑、存库前 `parseQuotaFromDollars` 换算」。控制台页又用 `formatQuota()`（`quotaPerUnit = 500000` 折算展示货币）显示 `total_amount` 与 5h/周窗口。
   结果：运营照设计稿档位表（45 / 120 / 260，注「按 quota 换算配置折算」）直接填 120，控制台会显示约 `$0.0002`；5h 窗口填 4 几乎小于单次请求成本。**建议 P0 补丁**：配置页与上游一致按展示货币编辑（存库换算），或明示「quota 单位」并在设计稿给出三档的 quota 数值（含 5h / 周窗口的 quota 值）。

2. **Coding 计划在普通钱包购买页仍可被买到，不受全局开关约束**。上游 `GetSubscriptionPlans`（`controller/subscription.go:38`）只按 `enabled = true` 过滤；`PurchaseSubscriptionWithBalance` / 订单完成 / 后台绑定都走 `CreateUserSubscriptionFromPlanTx`，不检查 `IsCodingPlanEnabled()`。
   结果：开关关闭时，一个 `enabled=true && coding_enabled=true` 的计划仍出现在 `/wallet` 订阅列表里可下单，且快照出 `CodingEnabled=true`、`AllowWalletOverflow=false` 的订阅；开关打开时同一档位也同时在钱包页和 Coding 控制台露出。**建议 P1 必做**：明确口径（关闭态在普通列表隐藏、或两处都列但购买后同权益），并在 `GetSubscriptionPlans` 或 `CreateUserSubscriptionFromPlanTx` 加对应闸门。

3. **闸门顺序设计稿自相矛盾**（Codex 只给了推荐顺序，未列冲突）。§6.11 第 6–8 步与 §8.5 是「窗口预留 → 月额度预扣 → 并发租约」；§8.16 是「并发租约 → 窗口预留 → 月额度预扣」且明确倾向并发在前。P1 动 `PreConsumeUserSubscription` 前需在文档里改成唯一顺序。

4. **`UserListCodingPlans` / `UserGetCodingPlanStatus` 的关闭态口径已被 Codex 点出**，与设计稿 §14.2（「关闭态 coding 接口返回空态/明确错误」）和 §13.4 / §14.5（已购订阅快照继续可见）的冲突属实，需在 §14.2 收敛成「禁新购/禁新请求，但已购可查」。

### 1.3 Codex 报告内的引用准确性

- 抽查 §8.22.1 / §8.22.3 / §8.25 / §6.11 / §6.12 / §8.16 / §13.1 等章节号均存在；§5.2.4 / §6.9.4 / §11.1 三处均写明 Coding Plan 不使用 `UpgradeGroup` 改用户全局分组（Codex 在冲突表里引的是 §6.9.4，准确）。
- 「§14.2 设计稿提出 plan_kind / 实际只有布尔字段」属实；但需注意实际路由 `/api/apiduo/coding-plans`、`/api/apiduo/coding-plan` 与 §8.22 一致，是 **§14.2 与 §8.22 两节路由写法不一致**（§14.2 写 `/api/apiduo/coding-plan/plans|self|usage|tokens`）。
- Codex 修复清单中「§6.9.1、§8.22.2 与实际支付链路」一行属实：`CompleteSubscriptionOrder` 幂等性本次未在材料中验证。

---

## 二、Codex 评审报告（原文）

## 0. 总体判断

按现状不值得直接推进到 P1。

P0 已建立了计划字段、订阅快照、关闭开关和配置读取骨架，但购买、令牌鉴权、真实预扣、窗口、并发、结算、退款和三库迁移都未闭环。

最大的产品风险是境内 C 端销售场景下，境外模型白名单、厂商转售条款、备案和数据出境要求尚未拍板。

最大的架构风险是 Redis 窗口预留、数据库月额度预扣、并发租约和最终退款之间缺少已经落地的跨系统幂等状态机。

应先完成合规分叉、计量口径和跨系统账务设计，再进入 P1。

## 1. 产品方案评审

### 1.1 成立的判断

- 用固定月费、月额度、短窗口、周窗口、并发和模型范围组合权益，符合编码代理流量具有突发性、持续性和模型成本差异的事实。
- 把 `quota` 作为月度、窗口和结算的共同计量单位，能够覆盖工具调用、多轮请求、输入输出和缓存字段差异。
- 购买时冻结模型、协议、窗口和并发快照，可以避免后台修改计划后改变已购权益。
- Coding Plan 令牌与普通 API Key 分离，并强制进入 `group=coding` 渠道池，能够建立订阅权益与普通钱包流量的边界。
- 月额度不足返回 `403`，窗口和并发不足返回 `429`，Redis 闸门故障返回 `503`，有利于避免客户端把业务拒绝当成可无限重试的服务器故障。

### 1.2 数值自洽性核算

#### 月费与月等值额度

材料中的三档数值如下。

| 档位 | 月费 | 月等值额度 | 额度 / 月费 | 月费 / Lite | 额度 / Lite |
|---|---:|---:|---:|---:|---:|
| Lite | ¥39 | 45 | 1.1538 | 1.000 | 1.000 |
| Pro | ¥99 | 120 | 1.2121 | 2.5385 | 2.6667 |
| Max | ¥199 | 260 | 1.3065 | 5.1026 | 5.7778 |

结论如下。

- Pro 相对 Lite 的额度倍数为 `120 ÷ 45 = 2.6667`，可展示为 `2.7×`。
- Max 相对 Lite 的额度倍数为 `260 ÷ 45 = 5.7778`，可展示为 `5.8×`。
- Max 相对 Pro 的额度倍数为 `260 ÷ 120 = 2.1667`。
- Pro 的价格是 Lite 的 `99 ÷ 39 = 2.5385` 倍。
- Max 的价格是 Lite 的 `199 ÷ 39 = 5.1026` 倍。
- Max 的额度增长快于价格增长，额度 / 月费比 Lite 高约 13.2%。
- Pro 的额度 / 月费比 Lite 高约 5.1%。
- 如果 `45 / 120 / 260` 是人民币等值额度，三档都存在额度高于现金价格的表达。
- 如果这些数字只是站点内部 quota，页面必须明确 quota 与人民币、Token、请求次数之间的换算关系。
- 当前材料同时使用“月等值人民币口径”和“现有 quota 数值”，用户容易把 `45` 理解成 ¥45 或固定 Token 数。
- 代码中的 `TotalAmount` 是 `int64` quota，`PriceAmount` 是货币金额，材料没有证明两者存在稳定公开换算比例。

#### 5 小时、周、月三层比例

| 档位 | 5 小时 / 月 | 7 天 / 月 | 5 小时 / 周 |
|---|---:|---:|---:|
| Lite | `4 / 45 = 8.9%` | `16 / 45 = 35.6%` | `4 / 16 = 25.0%` |
| Pro | `12 / 120 = 10.0%` | `45 / 120 = 37.5%` | `12 / 45 = 26.7%` |
| Max | `30 / 260 = 11.5%` | `100 / 260 = 38.5%` | `30 / 100 = 30.0%` |

这些比例没有违反“短窗小于周窗、周窗小于月额度”的基本关系，但三档并没有完全统一的窗口比例。

#### 哪一层先触顶

不存在脱离使用节奏的唯一答案。

按一次突发使用判断。

- Lite 一次最多消耗 4 quota，5 小时窗口先触顶。
- Pro 一次最多消耗 12 quota，5 小时窗口先触顶。
- Max 一次最多消耗 30 quota，5 小时窗口先触顶。

按持续达到 5 小时窗口上限判断。

- Lite 消耗 `16 ÷ 4 = 4` 个窗口后触顶周额度，约 20 小时的满速使用。
- Pro 消耗 `45 ÷ 12 = 3.75` 个窗口后触顶周额度，约 18.75 小时的满速使用。
- Max 消耗 `100 ÷ 30 = 3.33` 个窗口后触顶周额度，约 16.67 小时的满速使用。

按每周都达到周上限判断。

- Lite 月额度在 `45 ÷ 16 = 2.8125` 个周周期后触顶，约 19.7 天。
- Pro 月额度在 `120 ÷ 45 = 2.6667` 个周周期后触顶，约 18.7 天。
- Max 月额度在 `260 ÷ 100 = 2.6` 个周周期后触顶，约 18.2 天。

按 30 天内平滑使用判断。

- Lite 的周额度折算约为 `16 × 30 ÷ 7 = 68.6`，月额度 45 更早触顶。
- Pro 的周额度折算约为 `45 × 30 ÷ 7 = 192.9`，月额度 120 更早触顶。
- Max 的周额度折算约为 `100 × 30 ÷ 7 = 428.6`，月额度 260 更早触顶。

因此当前数值对重度用户的实际效果是，突发时受 5 小时窗口控制，持续高频时受周窗口控制，持续数周时受月额度控制。页面需要直接解释这一层级关系，否则用户会把月额度误认为可在任意时间使用的完整额度。

#### 并发与令牌上限

当前并发和令牌上限均为同一组数值。

| 档位 | 并发槽位 | 令牌上限 | 令牌数 / 并发槽位 |
|---|---:|---:|---:|
| Lite | 2 | 2 | 1.0 |
| Pro | 4 | 4 | 1.0 |
| Max | 8 | 8 | 1.0 |

这组数值本身没有算术错误，但材料没有定义令牌上限与并发槽位的关系。

触发路径是用户创建多个令牌，并让多个终端同时使用同一订阅。

影响是多个令牌共享订阅级并发时，每个令牌无法获得与令牌数量对应的独立并发。用户如果把“4 个令牌”理解成“4 个终端各有 4 个并发”，实际会在订阅总并发 4 的位置收到 `429`。

最小修复是把“令牌数量上限”和“订阅总并发上限”分开展示，并明确并发是订阅总池。若产品希望每个终端都有独立并发，需要另增令牌级上限和总上限公式。

#### 重算后的建议数值

若产品决定把 quota 公开解释为人民币等值额度，建议先统一月额度与月费，再统一窗口比例。

| 档位 | 建议月费 | 建议月 quota | 建议 5 小时 quota | 建议周 quota | 并发槽位 | 令牌上限 |
|---|---:|---:|---:|---:|---:|---:|
| Lite | ¥39 | 39 | 4 | 15 | 2 | 2 |
| Pro | ¥99 | 99 | 10 | 37 | 4 | 4 |
| Max | ¥199 | 199 | 20 | 75 | 8 | 8 |

该建议约束为：

- 5 小时窗口约为月额度的 10%。
- 周窗口约为月额度的 37.5%。
- 5 小时窗口约为周额度的 26.7%。
- 三档窗口比例更容易解释和比较。
- 月 quota 与月费保持 1:1 的公开口径。

如果业务必须保留 `45 / 120 / 260`，则应把展示名称改为“站点 quota”，同时补充独立的 quota 换算说明。此时建议将现金价格至少按 `¥45 / ¥120 / ¥260` 重新核算，或者在成本测算中明确承认三档的单位经济学不同。

### 1.3 规则漏洞与边界

#### 购买限制包含过期订阅

触发路径是用户购买过 Coding Plan，订阅到期后再次购买同一计划。

影响是 `CountUserSubscriptionsByPlan` 和 `CreateUserSubscriptionFromPlanTx` 都只按 `user_id` 与 `plan_id` 计数。已过期记录仍会占用 `MaxPurchasePerUser`，正常续费可能被永久拒绝。

最小修复是普通购买只统计 `status=active` 且 `end_time > now` 的订阅。首月优惠另设历史购买次数限制。

#### Coding Plan 仍可能执行全局 `UpgradeGroup`

触发路径是管理员把一个带 `UpgradeGroup` 的普通计划启用为 Coding Plan，用户购买后进入 `CreateUserSubscriptionFromPlanTx`。

影响是函数在 Coding 分支之前仍读取 `UpgradeGroup`、修改 `users.group`，并记录 `PrevUserGroup`。这会改变普通钱包流量的渠道路由，违背设计稿要求的专用令牌和 `group=coding` 隔离。

最小修复是在 Coding Plan 分支中拒绝非空 `UpgradeGroup`，或完全跳过用户全局组更新。已存在的 Coding 计划需要迁移检查。

#### 关闭 Coding 后普通计划继承 `allow_wallet_overflow=false`

触发路径是管理员先把普通计划启用为 Coding，代码将计划行的 `allow_wallet_overflow` 写为 `false`，之后再把 `CodingEnabled` 关闭。

影响是该计划重新作为普通订阅使用时，仍可能保持钱包不回退，导致关闭态无法与改造前保持等价。

最小修复是把 Coding 的钱包策略独立成计划类型或版本字段。关闭 Coding 时恢复该普通计划原有策略，恢复过程必须保留管理员明确配置。

#### 计划标题没有快照

触发路径是用户购买后，管理员修改 `SubscriptionPlan.Title`，用户调用 `GET /api/apiduo/coding-plan`。

影响是 `CodingPlanCurrentView.PlanTitle` 通过 `PlanId` 重新读取计划表，已购订阅页面会显示新标题。用户无法确认购买时的产品名称，审计和退款说明也可能与订单当时的名称不一致。

最小修复是把购买时的标题或完整商品快照写入订单或订阅，并优先从快照返回。

#### 计划版本可能在同一秒重复

触发路径是管理员在同一秒内连续保存同一计划。

影响是 `CodingVersion` 使用 `"v"+Unix timestamp`，可能生成相同版本号，导致后续审计无法区分两次配置。

最小修复是使用数据库递增版本、事务内版本号或不可重复的版本标识。

#### 退款规则没有统一

触发路径是用户在已产生部分用量后申请退款，或者支付平台回调退款。

影响是设计稿一处提出“按未消耗比例退款”，另一处又定义订阅预扣、窗口释放和上游失败回冲。两者对应不同对象，可能产生重复返还或把 quota 回冲误当成现金退款。

最小修复是分别定义支付退款、月额度回冲、窗口释放和上游失败补偿的对象、顺序、上限和幂等键。

#### 跨窗口的长请求规则尚未落地

触发路径是请求在预扣时属于旧的 5 小时或周窗口，完成时已经进入新窗口。

影响是如果结算按完成时间重新写入窗口，可能出现旧窗口已释放、新窗口重复计入，或者长请求被拆成两个订阅请求。

最小修复是 reservation 固定记录预扣时间、窗口版本和预扣量。结算只更新该 reservation，不重新归窗。

#### 最终用量大于预扣量的处理未定义

触发路径是长输出、多轮工具调用、cache creation 或 Responses usage 使最终用量超过预估值。

影响是如果补扣只更新 `AmountUsed`，可以绕过 5 小时窗口、周窗口和月额度。若直接失败，又没有定义上游已产生成本时的用户和网关责任。

最小修复是为“补扣失败”单独定义结算状态、保守上限和人工补偿策略。补扣必须重新通过月额度、两个窗口和审计检查。

#### 异步任务是否进入 Coding Plan 未定义

触发路径是用户使用异步任务接口携带 Coding Plan 令牌。

影响是异步路径可能不占同步并发，却继续消耗订阅 quota，形成绕过并发和窗口的通道。

最小修复是在 P1 明确纳入统一闸门。未完成统一接入前，异步任务直接拒绝 Coding Plan 令牌。

#### 协议和客户端识别边界不够具体

触发路径是普通批处理程序使用 `/v1/chat/completions` 和 Coding 令牌。

影响是仅凭协议无法区分编码工具和通用 API，低价订阅可能被用于批量业务调用。

最小修复是先定义允许的请求形状和风控信号。拒绝依据应能审计，User-Agent 只能作为辅助信号。

### 1.4 合规与对外表述

当前处理已经识别了几个必须前置的问题。

- 设计稿明确指出境内 C 端可能只能接入已备案国产模型。
- 设计稿明确指出 OpenAI 和 Anthropic 的第三方转售或路由条款需要单独评估。
- 设计稿明确把证照号、持证经营和退款承诺标为占位。
- 设计稿明确建议对外另起品牌名，避免直接使用被厂商占用的品类名称。

处理仍然不足以支持上线。

未决事项如下。

- 境内公众销售还是境外、企业或非公众场景。
- 实际销售主体是否具备所需许可、备案和开票能力。
- 境外模型是否取得厂商授权。
- 数据存储、日志和模型调用是否满足数据出境要求。
- 模型白名单是否切换为已备案国产模型。
- “用完即停”“按未消耗比例退款”“一次性购买”是否与支付平台和用户协议一致。
- Coding Plan 对外品牌名称是否完成商标和平台名称核查。
- Claude Code、Codex CLI 的实际版本和厂商条款是否允许该接入方式。

这些事项必须由法务、支付负责人、业务负责人和实际运营主体共同拍板。仅靠配置开关和页面文案无法解决。

### 1.5 不同意的产品判断

我不同意设计稿把“Max 未来取消或大幅放宽 5 小时限制”作为自然的 P2 候选。

触发路径是 Max 已拥有最高月额度、最高周额度和最高并发，随后取消其短窗口限制。

影响是窗口这一层最直接的突发成本闸门消失。Max 用户可以在极短时间内集中消耗 30 quota 以上，8 个并发租约也会放大上游重试、缓存创建和高成本模型的瞬时成本。材料没有真实利用率、模型成本和渠道承载数据支持该变化。

最小替代方案是保留 Max 的 5 小时窗口，先按真实 p95 成本和命中率调整到一个更高但有限的值。只有在头部用户边际成本、渠道容量和失败重试数据都通过后，再通过新版本计划放宽窗口，已购订阅继续使用原快照。

## 2. 架构评审

### 2.1 成立的判断

- `pkg/apiduo/codingplan` 把协议、模型前缀和配置校验集中在纯规则层，减少配置页和准入逻辑各自实现的风险。
- `UserSubscription` 已复制 Coding 配置，计划修改不会直接改变已购订阅的窗口和白名单。
- 列表字段使用 `common.Marshal` 与 `common.Unmarshal`，符合根模块 JSON wrapper 约束。
- Coding 令牌和 reservation 已有独立模型，令牌 hash 唯一索引、reservation 的 `request_id` 唯一索引具备建立幂等链路的基础。
- `GetActiveCodingUserSubscription` 按 `end_time asc, id asc` 选择状态页订阅，与材料描述的候选订阅顺序一致。

### 2.2 P0 代码与设计稿对照

#### 数据模型

已落地内容包括：

- `SubscriptionPlan` 的 Coding 开关、协议列表、模型前缀、5 小时窗口、周窗口、并发、令牌上限和版本字段。
- `UserSubscription` 的对应快照字段。
- `CodingPlanToken` 令牌表。
- `CodingPlanReservation` 预留表。
- `CodingPlanToken.TokenHash` 唯一索引。
- `CodingPlanReservation.RequestId` 唯一索引。
- 令牌和 reservation 的用户、订阅、状态索引。
- SQLite 旧表补列逻辑。
- 根模块 JSON wrapper。

落漏或形状风险如下。

#### 计划类型只有布尔字段

设计稿 §14.2 提到 `SubscriptionPlan` 加 `plan_kind='coding'`，实际代码只使用 `CodingEnabled bool`。

触发路径是未来增加其他订阅类型，或一个普通计划同时承载多个业务能力。

影响是类型判断会扩散到 `CodingEnabled`、全局开关和字段非零值，后续需要把布尔判断改成枚举或迁移多个分支。

最小修复是 P1 前确定是否采用 `plan_kind`。如果继续使用布尔字段，必须明确一个计划只能属于普通或 Coding 其中一种，并在数据库约束与服务层校验。

#### `AllowWalletOverflow` 只在通用字段中钉死

创建订阅时，代码在 `plan.CodingEnabled` 为真时把 `allowWalletOverflow` 局部变量设为 `false`，随后写入现有 `UserSubscription.AllowWalletOverflow`。

这能够实现购买快照，但 Coding 计划表本身仍复用普通钱包字段。计划被关闭 Coding 后，原普通计划的回退策略可能无法恢复，形成前述关闭态问题。

最小修复是把 Coding 计划类型和钱包策略保存为版本化快照，避免通过启用和关闭 Coding 改写普通订阅语义。

#### 收尾缓冲字段只进入模型

`CodingAllowClosingBuffer` 和 `CodingClosingBufferQuota` 已进入计划和订阅模型，但管理接口、管理视图、公开计划视图和当前状态视图均没有读写这些字段。

材料把收尾余量列为 P2 预留，因此 P0 不算功能缺陷。P1 不应误把这两个零值字段接入结算，否则会形成页面不可配置、代码却可能读取的半成品状态。

#### 关闭态行为存在口径差异

`UserListCodingPlans` 在全局开关关闭时返回空计划列表。

`UserGetCodingPlanStatus` 在全局开关关闭时仍返回用户当前有效订阅。

设计稿一处要求关闭态返回空态或明确错误，另一处又要求已购用户继续查看状态。

最小修复是明确区分“禁止新购和新请求”与“允许已购用户查看历史状态”两种关闭态，并让接口、侧栏和页面使用同一口径。

#### 当前状态接口落漏窗口和并发数据

设计稿要求状态接口返回月额度、5 小时窗口、周窗口、并发占用和令牌摘要。

实际 `CodingPlanCurrentView` 只有月额度、快照配置、有效期和版本，没有 5 小时已用、周已用、窗口剩余、当前在途数或令牌摘要。

触发路径是用户在控制台查看已购订阅。

影响是用户无法判断为什么收到 `429`，也无法确认窗口和并发是否真的生效。

最小修复是 P1 统一状态接口返回结构，Redis 不可用时明确标记窗口数据不可用，禁止用零值冒充剩余量。

#### 计划标题读取实时计划表

`UserGetCodingPlanStatus` 根据 `sub.PlanId` 查询当前计划的 `title`。

触发路径是计划编辑后，旧订阅访问状态接口。

影响是用户看到的计划身份与购买时不一致，审计、客服和退款页面可能出现商品名称漂移。

最小修复是订单或订阅保存商品标题快照，并在状态接口优先返回快照。

#### 计划版本号不具备强唯一性

`AdminUpdateCodingPlan` 用当前 Unix 秒拼接版本号。

触发路径是同一秒内多次保存配置。

影响是配置变更无法可靠追踪，后续成本和故障分析无法按版本还原。

最小修复是使用数据库递增版本或事务内生成的不可重复版本标识。

#### 全局开关位置

开关写入 options 表，键为 `coding_plan_setting.enabled`，读取失败或不存在按关闭处理。

这个关闭默认值符合“默认关闭”的安全方向。材料没有证明 options 表在多节点缓存、配置刷新和事务一致性上的行为，P1 前必须确认所有节点能及时看到开关变化。

#### SQLite 补列与三库迁移

代码对 SQLite 使用 `PRAGMA table_info` 和 `ALTER TABLE ADD COLUMN`，MySQL 与 PostgreSQL 依赖前面的 `AutoMigrate`。

材料明确说明当前只在 SQLite 上验证过。

因此目前无法确认以下事实。

- MySQL 对布尔默认值和文本字段的实际迁移结果。
- PostgreSQL 对布尔默认值和大整数默认值的实际迁移结果。
- 三库重复启动时是否幂等。
- 旧版本数据库升级是否保留索引和唯一约束。
- reservation 与 token 表的实际表名和索引是否在三库一致。
- 独立日志数据库是否需要同步模型或迁移。

这不是已证明的故障，但在完成三库验证前不能宣称数据库兼容。

### 2.3 P1 实施前必须钉死的决策

按变更代价从高到低排列如下。

#### 1. 计划身份、快照和版本模型

确定是否引入 `plan_kind`，确定商品标题、价格、货币、quota、协议、模型、窗口、并发、令牌上限和钱包策略的快照边界，确定计划修改只影响新购还是新版本。

此处错误会扩散到购买、状态、鉴权、结算、迁移和运营报表。

#### 2. 预扣唯一挂接点与闸门顺序

确定 Coding 令牌进入 `service/funding_source.go` 后，所有协议、模型、并发、窗口和月额度检查是否只在 `PreConsumeUserSubscription` 附近完成。

建议顺序为令牌认证、订阅绑定、协议、模型规范化、并发租约、两个窗口原子预留、月额度数据库预扣、上游请求。

必须定义每一步失败时前一步如何回滚。

#### 3. quota 估算、窗口归属和超额结算

确定预扣估算来源、模型成本系数是否首期存在、最终 usage 缺失时的保守值、最终用量大于预扣时的处理、跨窗口请求按预扣时间归属的存储格式。

该决定直接影响月额度、5 小时窗口、周窗口和审计账目的同一性。

#### 4. Redis key、桶和故障策略

确定 5 小时和周窗口采用滚动成员、固定桶还是其他结构，确定 bucket 字段的含义，所有时间是否使用 Redis `TIME`，两个窗口是否一个 Lua 脚本完成。

Redis 不可用必须 fail closed，返回 `coding_gate_unavailable` 和 `503`，禁止默认跳过窗口或并发。

#### 5. 并发租约生命周期

确定订阅级与令牌级租约的 TTL、续租、流式结束、客户端断开、进程崩溃、上游超时和补偿扫描行为。

必须定义释放的幂等键和“结算失败但请求仍在途”时的处理。

#### 6. 订单、预扣、结算和退款状态机

确定支付回调幂等键、预扣 `request_id`、reservation 状态、重复结算、重复退款、人工补偿和支付退款之间的关系。

支付交易号、订单号和请求号不能混成同一个幂等概念。

#### 7. 身份边界与多订阅策略

确定普通 API Key 是否永远不能进入 Coding 分支，Coding 令牌是否必须绑定单一订阅，用户有多个有效订阅时是否按 `end_time asc, id asc` 逐个尝试，异步任务是否纳入同一套闸门。

一个请求必须绑定一个订阅，不能跨订阅拆分额度。

#### 8. 错误映射与三库迁移验收

确定每个业务错误码到 HTTP 状态、`Retry-After`、客户端重试提示和日志级别的映射。

同时在 P1 之前补齐 SQLite、MySQL、PostgreSQL 新库、旧库升级和重复迁移验证，避免业务代码上线后再发现字段默认值或索引不兼容。

### 2.4 安全评审

#### 令牌哈希、明文和掩码

当前模型只保留 `TokenHash` 和 `TokenPrefix`，设计稿要求明文只在创建成功时返回一次。

P1 必须补足以下约束。

- 令牌生成必须使用不可预测的高熵随机值。
- 数据库只存不可逆摘要。
- 认证查询必须使用统一的哈希计算路径。
- 列表、状态、管理端和日志只展示掩码或令牌 ID。
- 创建响应、错误、审计和调试日志不能写完整令牌。
- 撤销和过期必须立即影响鉴权。
- 材料没有给出具体哈希算法、密钥轮换和缓存失效方案，当前属于未核实。

#### 令牌与订阅绑定

模型包含 `UserId` 和 `UserSubscriptionId`，但令牌 CRUD 和鉴权尚未实现。

触发路径是 P1 只按 token hash 找到令牌，却不再次校验用户、订阅状态、协议范围和过期时间。

影响是令牌可能脱离订阅继续使用，或者在订阅过期、撤销后仍被接受。

最小修复是认证结果固定生成 `token_id`、`user_id`、`subscription_id`、`coding_plan=true`，每次准入都检查令牌状态、订阅状态、绑定关系和协议范围。

#### 用户侧接口权限

用户侧读接口使用 `UserAuth()`，状态查询按上下文用户 ID 查询，材料没有显示跨用户读取路径。

当前风险在于 P1 新增 token、usage 和 reservation 查询时复用参数中的订阅 ID。必须以鉴权得到的用户 ID 加绑定关系作为查询条件，不能只按 URL 中的订阅 ID 查询。

#### 管理端权限与支付合规锁

管理端路由使用 `AdminAuth()`，PAT 路由规则使用 `billing:read` 和 `billing:write`，配置写接口还调用 `requirePaymentCompliance`。

材料没有证明其他未来的令牌、订阅、窗口和风险接口都会沿用这两层保护。P1 必须为每个新增管理接口分别验证角色、scope 和支付合规状态。

#### 日志脱敏

设计稿要求只记录令牌 ID、掩码和非秘密审计上下文。

当前 P0 没有令牌创建、鉴权、撤销和使用日志实现，因此不能确认 Gin 错误日志、请求日志、上游转发日志和审计日志不会打印 `Authorization` 或 `x-api-key`。

最小修复是统一在请求入口做敏感头脱敏，并对令牌创建、撤销、鉴权失败和风险冻结增加脱敏回归测试。

### 2.5 P1 最容易写出线上事故的三个实现点

#### 1. `PreConsumeUserSubscription` 的事务顺序

当前函数仍忽略 `modelName`，先锁定 active 订阅并执行 `maybeResetUserSubscriptionWithPlanTx`，随后才进行月额度扣减。

如果 P1 直接在候选循环中增加 Coding 闸门，却继续按计划行读取配置，可能出现计划修改影响旧订阅、窗口重置写入 `AmountUsed`、模型白名单绕过和普通订阅被错误消耗。

修复应让 Coding 分支读取 `UserSubscription` 快照，保留月额度重置语义，模型与协议判断在月额度写入前完成。

#### 2. Redis reservation 与数据库预扣的半成功

如果 Lua 先成功写入 5 小时和周窗口，随后数据库事务预扣失败，窗口会持续占用而月额度没有对应记录。

如果请求重试又重新生成 reservation，可能重复占用窗口。若退款任务不以 `request_id` 和 reservation 状态幂等，额度会被重复回冲。

修复应使用 reservation 状态机、唯一 `request_id`、补偿释放和对账任务，不能依赖单个数据库事务覆盖 Redis。

#### 3. 流式请求的结算与租约释放

流式 Responses、Messages 或 Chat Completions 可能没有最终 usage，客户端也可能在最后一个 chunk 前断开。

如果代码只在正常返回路径释放租约，订阅会永久处于并发满。若先退款再处理迟到的 usage，又可能把真实成本结算为零。

修复应把流式结束、客户端取消、上游错误、超时和进程恢复都接入同一套最终化流程，记录 `usage_missing`，采用明确的保守结算值，并让释放、退款和结算具备幂等性。

## 3. 冲突与未定义清单

| 位置 | 矛盾或空白 | 建议口径 |
|---|---|---|
| 设计稿 §13.1、材料 2 §4 与设计稿 §6.3–§6.5 | 境内 C 端要求已备案国产模型，当前默认白名单仍包含 `claude-*`、`gpt-*`、`codex*` | 上线前先选择境内合规线或境外/非公众线，未拍板前不开放购买 |
| 设计稿 §14.2 与实际路由 | 设计稿提出 `plan_kind='coding'`，代码只使用 `CodingEnabled` | P1 前确定枚举类型或明确布尔字段的唯一归属 |
| 设计稿 §14.5 与 `UserGetCodingPlanStatus` | 关闭态一处要求空态或错误，代码仍返回已购订阅状态 | 定义“禁止新购/请求”和“允许查询历史权益”的分层关闭语义 |
| 设计稿 §8.22.3 与 `CodingPlanCurrentView` | 设计要求窗口余量、并发占用和令牌摘要，代码只返回月额度和配置 | P1 统一状态接口字段与 Redis 不可用时的 `unavailable` 表达 |
| 设计稿 §6.9.1、§8.22.2 与实际支付链路 | 设计要求订单幂等和重复回调不重复创建，材料没有验证 `CompleteSubscriptionOrder` | 在接线前确定订单号、支付交易号和幂等键的双重约束 |
| 设计稿 §6.9.2 与材料附录 | 首期一次性购买，方案包又提出包季和包年切换 | P1 只支持已确认的一次性周期，包季和包年延后到独立决策 |
| 设计稿 §6.9.4 与通用订阅代码 | Coding 不应使用 `UpgradeGroup`，通用创建函数仍会修改 `users.group` | Coding 购买必须跳过全局组修改，并迁移已有异常配置 |
| 设计稿 §6.12 与 `CountUserSubscriptionsByPlan` | 设计要求排除过期记录，P0 代码仍统计全部历史记录 | 普通购买按 active 且未过期统计，优惠购买单独统计历史次数 |
| 设计稿 §8.18、§13.4 与退款文案 | reservation 回冲、上游失败退款、现金退款和“按未消耗比例退款”没有统一定义 | 分成支付退款、quota 回冲、窗口释放和补偿四类账务事件 |
| 设计稿 §8.4 与 P0 模型 | 设计列出 Token、RiskState、Version，代码已建字段，但令牌 CRUD、哈希和缓存失效尚未实现 | P1 先完成令牌状态机和撤销即时生效，再开放购买 |
| 设计稿 §8.22.3 与代码 | 当前状态接口读取计划实时标题，设计强调订阅快照 | 增加商品标题或订单快照 |
| 设计稿 §8.25、§10.1 与实际验证 | 设计要求三库新库、旧库和重复迁移，材料仅证明 SQLite 覆盖 | 三库验证完成前不宣称兼容 |
| 设计稿 §4.2 与 §4.3 | Claude 官方 5 小时会话块与 apiduo 按请求滚动窗口并不等价 | 对外只称 apiduo 5 小时滚动 quota 窗口 |
| 设计稿 §6.2、材料 2 §4 | Max 价格为 ¥199，方案包参考价为 ¥249 | 先保持 ¥199，若改价必须同步重算三层闸门 |
| 设计稿 §5.2 与当前数值 | 5 小时、周窗口比例随档位上升，用户可能在相同“满速”节奏下于三周内耗尽月额度 | 统一窗口比例或显式展示触顶路径 |

## 4. 修复清单

| 级别 | 问题 | 证据（材料 §/文件:函数） | 最小修复 | 落点 |
|---|---|---|---|---|
| 高 | 境内 C 端模型与合规路线未拍板 | 设计稿 §13.1、材料 2 §4 | 先确定销售主体、模型白名单、授权、备案和数据边界，未确定前关闭购买 | P0 补丁 |
| 高 | Coding 购买仍可能修改用户全局 `group` | `model/subscription.go:CreateUserSubscriptionFromPlanTx` | Coding 分支拒绝或跳过 `UpgradeGroup` 更新，迁移已有配置 | P0 补丁 |
| 高 | Redis 窗口、月额度和退款没有跨系统幂等状态机 | 设计稿 §8.6–§8.20；P1 尚未实现 | 以 `request_id` 和 reservation 状态统一预留、结算、释放、补偿 | P1 必做 |
| 高 | `MaxPurchasePerUser` 会被过期订阅永久占用 | `model/subscription.go:CountUserSubscriptionsByPlan`、`CreateUserSubscriptionFromPlanTx` | 普通购买增加 active 与 end_time 条件，优惠限制独立处理 | P1 必做 |
| 高 | 令牌鉴权、绑定和撤销尚未实现 | `model/apiduo_coding_plan.go:CodingPlanToken`；P1 未实现 | 一次性明文、不可逆摘要、用户与订阅绑定、状态即时校验 | P1 必做 |
| 高 | 三库迁移只有 SQLite 验证 | 设计稿 §8.25、§10.1；材料 3 未验证项 | 实跑 SQLite、MySQL、PostgreSQL 新库、旧库升级和重复迁移 | P1 必做 |
| 中 | 关闭 Coding 后普通计划可能保留钱包不回退 | `controller:AdminUpdateCodingPlan`、`CreateUserSubscriptionFromPlanTx` | 将 Coding 钱包策略与普通计划策略分离，关闭时不污染普通语义 | P0 补丁 |
| 中 | 当前状态接口缺少 5 小时、周窗口、并发和令牌摘要 | `controller:UserGetCodingPlanStatus`、`CodingPlanCurrentView` | P1 统一状态返回和 Redis 不可用标记 | P1 必做 |
| 中 | 旧订阅标题会随计划编辑变化 | `controller:UserGetCodingPlanStatus` | 保存商品标题快照，状态接口优先返回快照 | P0 补丁 |
| 中 | 计划版本可能同秒重复 | `controller:AdminUpdateCodingPlan` | 使用递增版本或唯一版本标识 | P0 补丁 |
| 中 | 最终 usage 大于预扣量的补扣规则未定义 | 设计稿 §8.17、§9.10 | 补扣重新通过月、5h、周三道检查，并定义失败补偿状态 | P1 必做 |
| 中 | 流式断开和 usage 缺失可能永久占用并发 | 设计稿 §8.14–§8.15、§9.12、§2.5 | TTL、续租、最终释放、保守结算和补偿扫描统一实现 | P1 必做 |
| 中 | `/v1/chat/completions` 可被批量业务滥用 | 设计稿 §7.4、§9.13 | 定义请求形状与风控规则，异常调用拒绝或转普通钱包 | P1 必做 |
| 低 | quota 与人民币等值口径容易混淆 | 设计稿 §6.2、§13.2；`SubscriptionPlan.TotalAmount` | 页面明确 quota 单位和换算，避免直接把 45/120/260 当金额 | P0 补丁 |
| 低 | 收尾缓冲字段已建但接口不可配置 | `model/subscription.go` Coding 字段；`controller/apiduo_coding_plan.go` | P1 不读取该字段，P2 开放前补齐配置、快照和结算语义 | P2 |

## 5. 给推进到 P1 的一句话建议

先锁定合规模型范围、订阅身份与快照边界、三层 quota 计量和跨 Redis/数据库的幂等账务状态机，再推进 P1。

---

## 三、Codex deep 档评审报告（gpt-6.3-astra / xhigh，原文）

## 0. 总体判断

不建议按现状直接进入 P1，建议先完成一轮 P0 补丁和产品决策封口。
最大的产品风险是月额度、quota、人民币等值额度和请求次数没有形成单一对外口径，且境内 C 端与境外模型路线尚未拍板。
最大的架构风险是 `PreConsumeUserSubscription` 尚未接入协议、模型、窗口和并发闸门，Redis 预留与数据库月额度之间也没有可验证的原子补偿链路。
P1 可以继续做设计、测试和隔离式实现，不能直接打开购买或放行真实请求。

## 1. 产品方案评审

### 1.1 成立的判断

- 用订阅实例承载月额度、窗口、并发和模型协议范围，符合 Coding Agent 的使用特征。
- 购买时快照协议、模型前缀、窗口和并发配置，能够避免后台改计划影响已购用户。
- `AllowWalletOverflow=false` 是订阅封顶承诺成立的前提。
- 订阅级窗口配合令牌级和订阅级并发，比单纯令牌级限流更难通过拆 Key 绕过。
- 首期不引入自动续费、credits、速度倍率和团队席位，减少支付与结算状态数量。

### 1.2 数值自洽性核算

#### 当前档位的直接计算

| 档位 | 月费 | 月 quota | quota/¥ | 5h/月 | 周/月 | 5h/周 | 月费相对 Lite | quota 相对 Lite |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Lite | ¥39 | 45 | 1.154 | 8.9% | 35.6% | 25.0% | 1.00× | 1.00× |
| Pro | ¥99 | 120 | 1.212 | 10.0% | 37.5% | 26.7% | 2.54× | 2.67× |
| Max | ¥199 | 260 | 1.307 | 11.5% | 38.5% | 30.0% | 5.10× | 5.78× |

- `120 / 45 = 2.6667`，对外写 `2.7× Lite 用量`，算术正确。
- `260 / 45 = 5.7778`，对外写 `5.8× Lite 用量`，算术正确。
- 这两个倍数只代表月 quota 倍数，不代表月费倍数、请求次数倍数或实际成本倍数。
- Pro 相对 Lite 的价格是 `2.54×`，额度是 `2.67×`。
- Max 相对 Lite 的价格是 `5.10×`，额度是 `5.78×`。
- 当前档位对高档用户提供了更高的 quota/¥，是否可盈利取决于真实成本、支付手续费、税费、退款准备金和利用率，材料没有提供这些已核实数据。
- `¥45 / ¥120 / ¥260` 在设计稿中又被称为月等值额度，又被转换为 `45 / 120 / 260 quota`，实际 quota 到人民币的换算因子未提供，月费与额度的毛利关系未核实。

#### 哪一层先触顶

| 档位 | 单次短时冲击 | 持续按 5h 上限使用 | 每周打满后的月额度触顶 |
|---|---|---|---|
| Lite | 先遇到 4 quota 的 5h 上限 | 约 4 个 5h 周期后遇到 16 quota 周上限 | 约 2.81 周达到 45 quota |
| Pro | 先遇到 12 quota 的 5h 上限 | 约 3.75 个 5h 周期后遇到 45 quota 周上限 | 约 2.67 周达到 120 quota |
| Max | 先遇到 30 quota 的 5h 上限 | 约 3.33 个 5h 周期后遇到 100 quota 周上限 | 约 2.60 周达到 260 quota |

- 一个请求序列在短时间内首先受 5h 闸门约束。
- 持续高频使用时，周窗口先于月窗口限制重复使用。
- 7 天窗口按每 5 小时持续补充的理论上限约有 `33.6` 个周期。
- 对应理论周消耗为 Lite `134.4`、Pro `403.2`、Max `1008`，实际会先被周额度截断。
- 30 天约包含 `4.2857` 个 7 天窗口。
- 当前周额度允许一个持续满载用户在理论上消耗 Lite `68.6`、Pro `192.9`、Max `428.6` quota。
- 因此月额度会在第三周左右先耗尽，用户无法把“月额度”均匀使用到完整订阅月。
- 这不一定是实现错误，但会让“月额度”与“每月可用量”的用户理解发生偏差。
- 触发路径 → 用户连续数周达到周上限 → 影响 → 月 quota 在自然月结束前耗尽，出现“买了月额度但第三周就不能继续”的预期落差 → 最小修复 → 页面明确写“周窗口可能先消耗月额度”，或重新压低周额度。

#### 建议重算的一组数值

在保持月 quota `45 / 120 / 260` 不变，并希望周闸门与约 30 天周期大致相容的前提下，可先采用：

| 档位 | 月 quota | 建议 5h | 建议周 | 5h/月 | 周/月 | 5h/周 |
|---|---:|---:|---:|---:|---:|---:|
| Lite | 45 | 3 | 11 | 6.7% | 24.4% | 27.3% |
| Pro | 120 | 8 | 28 | 6.7% | 23.3% | 28.6% |
| Max | 260 | 18 | 61 | 6.9% | 23.5% | 29.5% |

- `11 × 30 / 7 ≈ 47.1`，`28 × 30 / 7 = 120`，`61 × 30 / 7 ≈ 261.4`，三档与月 quota 基本同量级。
- 这组数值仍需真实成本和利用率验证，不能直接视为最终定价。
- 如果产品坚持当前 `4 / 12 / 30` 和 `16 / 45 / 100`，必须在购买页明确月额度可能在约第三周耗尽。
- 触发路径 → 页面只写“月 quota 45 / 120 / 260”而不说明周窗口的累计效果 → 影响 → 用户把月额度理解为整月可稳定使用的额度 → 最小修复 → 展示“短窗、周窗、月窗哪个会先限制”，并提供恢复条件。

#### 比例和口径问题

**中｜倍数标签没有量纲**

触发路径 → 页面只展示“Pro 2.7×”“Max 5.8×” → 影响 → 用户可能理解为请求数、性能或综合权益倍数，而实际只是月 quota 倍数 → 最小修复 → 改为“月 quota 为 Lite 的 2.7×”和“月 quota 为 Lite 的 5.8×”。

**中｜人民币等值与 quota 口径混用**

触发路径 → 设计稿把 `¥45 / ¥120 / ¥260` 转写成 `45 / 120 / 260 quota`，但没有提供统一换算因子 → 影响 → 用户无法知道 quota 的实际购买力，运营无法据此核算毛利 → 最小修复 → 固定 quota 的定义和换算单位。未确认换算因子前，不要把 quota 写成人民币等值。

**高｜配置可以制造月额度小于窗口额度**

触发路径 → `AdminUpdateCodingPlan` 只验证 Coding Plan 的 `TotalAmount > 0`，没有验证 `5h ≤ 周 ≤ 月 quota` → 影响 → 管理员可保存 5h 或周额度高于月额度的计划，用户买到后会在月额度闸门前立即失败 → 最小修复 → 保存时强制校验 `CodingWindow5hQuota ≤ CodingWindowWeekQuota ≤ TotalAmount`，并覆盖边界测试。

**高｜价格可以被配置为零**

触发路径 → `AdminUpdateCodingPlan` 只拒绝负价格，没有拒绝 `PriceAmount = 0`，同时 Coding Plan 只要求 `TotalAmount > 0` → 影响 → 如果支付链路把零元订单视为可完成，可能产生无收入的真实额度 → 最小修复 → P1 前强制正价格，或显式建模免费计划并隔离支付、额度和购买限制。零元支付行为目前未核实。

### 1.3 规则漏洞与边界

**高｜购买链路尚未形成可用权益**

触发路径 → P0 购买按钮置灰，P1 计划复用 `/api/subscription/*`，但材料未证明 `plan_kind='coding'`、令牌创建和 Coding 路由已接入同一订单事务 → 影响 → 用户可能完成普通订阅购买，却没有专用令牌或可用的 Coding 准入路径 → 最小修复 → 订单完成时把计划类型、订阅快照、令牌创建状态和支付状态纳入同一幂等流程。任意一步未完成都不能把订单标记为可用。

**中｜过期订阅可能永久阻止续费**

触发路径 → `CountUserSubscriptionsByPlan` 只按 `user_id` 和 `plan_id` 计数，`CreateUserSubscriptionFromPlanTx` 也没有排除过期记录 → 影响 → `MaxPurchasePerUser=1` 时，用户的历史过期记录可能永久阻止重新购买 → 最小修复 → 普通购买只统计 `active AND end_time > now`，首月优惠另行使用历史购买次数限制。

**中｜多订阅并存的产品语义不完整**

触发路径 → 设计允许同一用户存在多个 Coding Plan，状态接口和 `GetActiveCodingUserSubscription` 只返回最早到期的一条 → 影响 → 用户可能持有多份额度，却只能看到一份状态，令牌绑定和实际扣减关系不透明 → 最小修复 → P1 明确是否允许并存。允许并存时，状态接口返回全部有效订阅和每个订阅的令牌，单请求仍只绑定一条订阅。

**中｜升级降级没有可执行规则**

触发路径 → 活跃 Lite 用户再次购买 Pro，或后台把计划从 Pro 改成 Lite → 影响 → 可能出现双订阅、重复月费、没有按比例退款、没有立即升级或下周期升级定义 → 最小修复 → P1 首期明确“禁止升级降级，只允许新购独立订阅”，并在接口和页面写明。若要升级，必须定义差额、剩余 quota、窗口和退款。

**高｜退款口径无法落地**

触发路径 → 用户支付后使用部分月 quota、窗口 quota 或已有在途请求，再请求退款 → 影响 → 设计稿只描述预扣和 reservation 回冲，没有确定现金退款、未用 quota、支付手续费、窗口使用和已完成请求的计算公式 → 最小修复 → 上线前由产品、财务和法务确定退款资格、公式、时限和异常状态，并将退款结果写入订单与订阅状态机。

**中｜订阅过期与在途请求的用户规则不完整**

触发路径 → 请求在订阅到期前获得 reservation，流式响应在到期后结束，或令牌在请求期间被撤销 → 影响 → 新请求拒绝、在途请求结算和令牌撤销之间可能出现不一致 → 最小修复 → 明确“撤销和过期只阻止新请求，已获得租约的请求按原 reservation 结算”，并为异常断开设补偿状态。

**高｜最终用量大于预扣时没有确定封顶行为**

触发路径 → 长输出、工具调用、cache creation 或 Responses 多阶段 usage 使最终用量超过预扣 quota → 影响 → 如果窗口和月额度不足，既可能超扣造成亏损，也可能结算失败后留下半成品 reservation → 最小修复 → 预扣采用保守估算并设置单请求硬上限。最终补扣必须再次同时检查月额度、5h 和周窗口，失败时执行明确的拒绝、截断或人工补偿策略，不能使用“按既定计费失败策略”这种未定义行为。

**中｜共享令牌的公平性没有产品承诺**

触发路径 → 一个令牌持续占用订阅级并发槽位，其他令牌同时请求 → 影响 → 同一订阅下的其他设备可能长期收到 429，用户无法判断并发是按令牌还是按订阅分配 → 最小修复 → 页面明确“订阅级总并发”和“令牌级并发”的关系，并决定是否设置单令牌上限、公平配额或风险冻结。

**高｜Chat Completions 全档位开放扩大了低价 API 出口**

触发路径 → 用户创建 Coding 令牌后，用 `/v1/chat/completions` 批量调用，不使用 Claude Code 或 Codex CLI → 影响 → Coding Plan 变成低价通用 API，窗口和月 quota 被脚本消耗，且模型、客户端和厂商合规边界被扩大 → 最小修复 → P1 默认只开放已验证的编码客户端协议，Chat Completions 采用显式令牌权限或风控灰度，批量形状不进入 Coding Plan。

### 1.4 合规与对外表述

设计稿已经识别了几个关键红线，这部分方向成立。

- 已指出境内公众场景与境外模型需要分叉。
- 已指出 OpenAI、Anthropic 的第三方授权和转售条款需要单独评估。
- 已指出证照、持证经营和退款承诺不能直接使用占位文字。
- 已指出对外品牌不宜直接使用 `Coding Plan`、`Token Plan`、`Agent Plan`。
- 已指出市场与政策材料未独立复核。

处理仍然不够，原因如下。

**高｜支付合规开关不等于模型与数据合规**

触发路径 → `UserListCodingPlans` 和管理配置只依赖 `operation_setting.IsPaymentComplianceConfirmed()`，管理员确认支付合规后仍可能保留 `claude-*`、`gpt-*`、`codex*` 等境外模型 → 影响 → 境内 C 端可能在支付合规已打开的情况下继续销售未完成备案、授权或数据出境评估的模型 → 最小修复 → 增加独立的模型范围、供应商授权、数据驻留和公众服务资质硬门槛，全部默认关闭。不能用一个支付合规布尔值代替法务结论。

上线前必须由人拍板的事项包括：

1. 走境内公众服务路线，还是境外或非公众 B2B 路线。
2. 境内路线是否只接已备案国产模型，以及每个模型和渠道的备案事实。
3. 境外模型是否取得供应商允许的第三方聚合、转售或路由授权。
4. 请求数据、日志、缓存和审计数据的存储位置及跨境处理方式。
5. 对外名称、商标、产品页面和竞品对比文案。
6. 退款承诺、未消耗比例退款、支付手续费和消费者争议处理。
7. 是否允许以 Claude Code、Codex CLI 的名称展示兼容性。
8. 公开页面中的证照号、持证声明和“官方直采”等表述。

### 1.5 不同意设计稿的一条产品判断

我不同意“首期三个档位全部开放 `/v1/chat/completions`”这一判断。

- 触发路径 → 用户用 Coding Plan 专用令牌执行批量、后台或非编码业务请求。
- 影响 → 令牌仍能通过协议白名单，产品承诺从编码工具订阅扩大成通用 API 折扣，风控、成本和合规边界同时失效。
- 替代方案 → P1 默认开放 `/v1/messages` 和 `/v1/responses`，Chat Completions 通过单独令牌权限、客户端形状校验和灰度名单开放。需要兼容 Cline、Cursor 时，再根据真实调用样本扩大范围。

## 2. 架构评审

### 2.1 成立的判断

- `pkg/apiduo/codingplan/codingplan.go` 把模型规范化、协议校验、前缀匹配和错误语义集中在纯规则层，减少配置页与准入逻辑漂移。
- `UserSubscription` 已保存 Coding 配置快照，购买后的计划修改不会直接改写窗口和白名单。
- `CreateUserSubscriptionFromPlanTx` 在 Coding 计划上强制把 `AllowWalletOverflow` 设为 false，避免依赖普通订阅默认值。
- `CodingPlanToken.TokenHash` 不序列化到 JSON，令牌明文与数据库展示已经有隔离方向。
- `CodingPlanReservation.RequestId` 有唯一约束，令牌哈希、订阅状态和 reservation 也已有基础索引。
- 总开关默认关闭，且通过独立模块路由和管理权限暴露，普通订阅路径没有在 P0 被主动改写。

### 2.2 P0 代码与设计稿对照

#### 已按设计落地的部分

- `SubscriptionPlan` 和 `UserSubscription` 都增加了 Coding 开关、协议、模型前缀、5h、周、并发、令牌数量和版本字段。
- 列表字段使用 JSON 文本保存，并通过 `common.Marshal` 和 `common.Unmarshal` 编解码。
- `CodingPlanToken`、`CodingPlanReservation` 已作为独立表建模。
- `TokenHash` 有唯一索引，`CodingPlanReservation.RequestId` 有唯一索引。
- `GetActiveCodingUserSubscription` 按 `end_time asc, id asc` 选择订阅，与现有预扣候选顺序一致。
- `coding_plan_setting.enabled` 缺失或读取失败时按关闭处理。
- SQLite 旧库补列使用 `PRAGMA table_info` 和 `ALTER TABLE ADD COLUMN`，符合 SQLite 不能直接使用通用改列语法的约束。
- 根模块 JSON 操作使用了 `common.Marshal` 和 `common.Unmarshal`。

#### 需要补丁或重新钉死的部分

**高｜Coding 计划修改污染普通订阅钱包语义**

触发路径 → `AdminUpdateCodingPlan` 启用 Coding 时把计划行 `allow_wallet_overflow` 写成 false，之后再关闭 `CodingEnabled` 时没有恢复原值 → 影响 → 同一个计划作为普通订阅再次售卖时，可能继承 false，普通订阅的钱包回退行为被改变，违反关闭态与改造前等价 → 最小修复 → 不要用现有普通订阅字段承载 Coding 专属配置。优先只在购买快照和 Coding 准入分支强制 false，或新增独立的 Coding 钱包策略字段并保留普通计划原值。

**中｜计划版本没有覆盖全部用户可见快照**

触发路径 → `UserGetCodingPlanStatus` 从 `SubscriptionPlan` 重新读取 `title`，而协议、模型、窗口从 `UserSubscription` 快照读取 → 影响 → 管理员修改计划名称后，已购订阅的标题与其 `CodingVersion` 和其他快照字段不一致 → 最小修复 → 购买时保存计划标题或版本展示值，状态接口只读订阅快照。

**中｜多订阅状态接口只返回一条**

触发路径 → `GetActiveCodingUserSubscription` 使用 `Limit(1)`，而设计允许多条 Coding 订阅并存 → 影响 → 用户无法看到未选中的有效订阅、剩余额度和绑定令牌，客服也难以解释实际扣减来源 → 最小修复 → 首期禁止并存，或者改为返回全部有效订阅并标注当前候选顺序。

**中｜收尾缓冲字段已进入数据模型，却没有配置闭环**

触发路径 → `SubscriptionPlan` 和 `UserSubscription` 有 `CodingAllowClosingBuffer`、`CodingClosingBufferQuota`，但 `CodingPlanAdminView` 和更新请求没有这些字段，`codingplan.Config` 也没有它们 → 影响 → P2 若直接启用，计划行、快照、配置页和准入逻辑会出现不同步 → 最小修复 → P2 前删除未使用字段，或同时补齐配置、快照、校验和准入。未完成前保持明确关闭。

**中｜reservation 状态模型不足以承载设计状态机**

触发路径 → 设计稿列出 `reserved`、`in_flight`、`settled`、`refunded`、`partial_refunded`、`compensating`、`failed`，P0 常量只有 `reserved`、`settled`、`refunded` → 影响 → 结算失败、部分退款、补偿中和进程恢复无法被准确表示，重试可能重复释放 → 最小修复 → P1 前确定状态机和允许迁移，至少区分 in-flight、部分回退和补偿中。

**高｜三数据库兼容尚未得到证据**

触发路径 → `EnsureCodingPlanSchema` 只实际覆盖 SQLite，MySQL 和 PostgreSQL 依赖 AutoMigrate，材料明确说明目前只在 SQLite 验证 → 影响 → 新列、默认值、唯一索引、布尔字段和表创建可能在生产数据库启动时失败或重复迁移 → 最小修复 → P1 开始前完成 SQLite、MySQL、PostgreSQL 新库、旧库升级和重复启动验证，并记录实际版本、命令和输出。当前三库兼容性必须标记为未核实。

**高｜合规开关覆盖面不足**

触发路径 → 用户计划列表和管理保存只检查支付合规确认，Coding 计划仍可保存境外模型前缀 → 影响 → 可能在未完成人工法务决策时公开展示或售卖高风险模型 → 最小修复 → 把模型、供应商、数据和地区合规作为独立上线门槛，并在订单创建和支付完成处再次检查。

**中｜购买幂等约束不在 P0 数据模型中可见**

触发路径 → 设计要求订单 `idempotency_key` 唯一、支付交易号幂等，P0 只接入计划字段和读接口，材料未提供订单表改造或 `CompleteSubscriptionOrder` 实现 → 影响 → 重复点击、支付回调重放或并发回调可能产生重复订阅与重复额度 → 最小修复 → P1 复用支付链路前，明确订单唯一键、交易号唯一键、回调锁和订阅创建事务。当前幂等语义未核实。

**中｜令牌模型没有固定摘要算法版本**

触发路径 → P1 实现令牌 CRUD 时只依赖 `TokenHash` 字符串，没有材料证明摘要算法、密钥、版本和轮换策略 → 影响 → 数据库泄露后可能出现离线猜测，算法升级时也无法区分旧摘要 → 最小修复 → 使用高熵随机令牌、版本化摘要格式和固定掩码字段，创建时只返回一次明文。

### 2.3 P1 实施前必须钉死的决策

按修改代价从高到低排列。

1. **身份边界与购买对象**
   - Coding 只能由 `sk-coding-*` 专用令牌进入。
   - 普通 API Key 永远不自动获得 Coding quota。
   - 令牌必须绑定用户和一个 `UserSubscription`。
   - 需要决定普通令牌、Coding 令牌和同时携带多个认证头时的拒绝规则。

2. **订单、续费、升级和退款模型**
   - 需要确定是否复用普通订阅的 `plan_kind`。
   - 需要确定重复支付回调如何保证只创建一个订阅。
   - P1 首期是否禁止升级、降级、自动续费和多订阅并存。
   - 需要先确定现金退款与 quota 回冲的关系。

3. **预扣挂接点和闸门顺序**
   - 设计稿同时出现“窗口→月额度→并发”和“并发→窗口→月额度”两套顺序。
   - 必须只在 `service/funding_source.go` 到 `PreConsumeUserSubscription` 的一处入口决定 Coding 分支。
   - 必须定义每一步失败时的释放顺序，避免重复实现。

4. **窗口 key、桶和在途归属**
   - 窗口必须按订阅级共享，不能按令牌级拆分。
   - 5h 和 7×24 小时周窗口要固定为滚动还是会话块。
   - 统一使用 Redis `TIME`。
   - reservation 必须保存预扣时刻、窗口版本和 request ID。
   - 跨窗口完成的在途请求必须归入预扣时刻，不能重新写入新窗口。

5. **Redis 故障和恢复**
   - Redis 无法执行窗口或并发脚本时必须 fail closed，返回 `503`。
   - 不能把故障伪装成 `429`，也不能跳过闸门。
   - 需要定义 Redis 恢复后的 reservation 对账、孤儿清理和受影响订阅冻结规则。

6. **并发租约生命周期**
   - 令牌级和订阅级租约必须在同一 Lua 脚本内申请或有可验证补偿。
   - 需要定义 TTL、续租、客户端断开、流式结束、进程退出和结算失败的释放顺序。
   - 续租必须防止重新创建已不存在的租约，释放必须幂等。

7. **结算、退款和 usage 缺失**
   - `SubscriptionPreConsumeRecord` 与 `CodingPlanReservation` 通过 request ID 关联。
   - 需要定义预扣小于实际用量、实际用量缺失、上游失败和客户端断开的状态迁移。
   - 退款只能执行一次，部分退款和补偿中的请求不能再次增加额度。
   - Claude cache 和 Responses 流式 usage 缺失必须有保守回退。

8. **多订阅、错误映射和迁移合同**
   - 要决定有效订阅候选顺序、是否允许并存、过期订阅如何计数。
   - 要固定每个业务错误码到 HTTP 状态和重试语义。
   - 要完成三数据库新库、旧库升级、重复启动和唯一约束验证。
   - 要确定 `request_id` 是否在普通订阅与 Coding 订阅之间共用全局命名空间。

### 2.4 安全

**高｜令牌哈希和明文生命周期未完成**

触发路径 → P1 创建令牌时生成明文、存储摘要、返回响应和写日志的路径尚未实现 → 影响 → 明文可能进入数据库、日志、审计或错误追踪系统，或摘要不可抗离线猜测 → 最小修复 → 使用密码学安全随机源生成高熵令牌，数据库只保存版本化摘要和掩码前缀，明文只返回一次，日志只记录令牌 ID。

**高｜令牌与订阅绑定尚未有鉴权实现**

触发路径 → P1 若仅按 `TokenHash` 找到令牌，再接受客户端提交的 `subscription_id` → 影响 → 用户可能把自己的令牌指向其他订阅，或读取其他订阅的额度和白名单 → 最小修复 → 服务端以令牌记录中的 `UserId` 和 `UserSubscriptionId` 为唯一来源，并在同一事务内校验用户、订阅状态和令牌状态。

**中｜撤销缓存即时生效未核实**

触发路径 → 撤销写入数据库，但多节点鉴权仍命中旧的令牌缓存 → 影响 → 已撤销令牌继续发起新请求，无法满足“立即停止新请求” → 最小修复 → 撤销时删除或版本化缓存，鉴权携带 token version，并做跨节点立即撤销测试。

**高｜管理权限和支付合规锁未覆盖完整订单路径**

触发路径 → 管理配置使用 `AdminAuth` 和 `billing:write`，但订单创建与支付回调是否重新检查 Coding 合规状态未核实 → 影响 → 管理员关闭销售或撤销合规确认后，旧订单回调仍可能创建 Coding 订阅 → 最小修复 → 在订单创建、支付完成和订阅创建事务内重复检查计划类型、全局开关和合规状态。

**中｜日志脱敏要求尚未被实现路径验证**

触发路径 → 认证失败、上游错误、风控事件或调试日志记录 Authorization、`x-api-key` 或请求头 → 影响 → 可用认证凭据进入日志，造成长期越权风险 → 最小修复 → 全局日志只允许记录 token ID、掩码前缀和非敏感请求上下文，禁止记录完整令牌、密码、验证码和可用会话信息。

### 2.5 P1 最容易写出线上事故的三个实现点

1. **`model/subscription.go:PreConsumeUserSubscription` 的候选订阅事务**
   - 当前函数已经锁定 active 订阅、按到期时间排序，并且仍然忽略 `modelName`。
   - 如果在事务内先增加 `AmountUsed`，再调用 Redis，Redis 失败会留下月额度已扣但窗口未记账的状态。
   - 如果先调用 Redis，再进入数据库事务，数据库失败又会留下窗口 reservation。
   - 最小实现必须把 request ID、数据库预扣记录和 Redis reservation 绑定成同一状态机，并为两种失败方向提供幂等补偿。

2. **Redis 窗口与并发 Lua 的调用顺序**
   - 设计稿存在窗口先行和并发先行两种顺序。
   - 如果 5h 成功、周窗口失败，或令牌租约成功、订阅租约失败，任何分步实现都会产生半成功。
   - 最小实现应在单 Lua 脚本内同时操作同一资源层的两个 key，并在跨 Redis 与数据库时记录 reservation 后再提交可重放的补偿任务。

3. **`CompleteSubscriptionOrder` 与结算退款的重复回调**
   - 支付回调、上游失败重试和补偿任务都可能重复进入创建或退款路径。
   - 如果只按订单状态判断，存在并发回调同时创建订阅或重复增加额度的风险。
   - 最小实现应以支付交易号、订单幂等键、request ID 和 reservation 状态做唯一约束及状态迁移，重复调用返回已完成状态而不重复记账。
   - `CompleteSubscriptionOrder` 的完整实现和当前幂等能力未核实。

## 3. 冲突与未定义清单

| 位置 | 矛盾或空白 | 建议口径 |
|---|---|---|
| 设计稿 §6.11、§8.16、§12.2 | 一处写窗口→月额度→并发，一处推荐并发→窗口→月额度，另一处又列并发→窗口→月额度 | 固定一个入口和顺序，建议先身份、协议模型，再并发、窗口、月额度 |
| 设计稿 §1.2、§6.2 与材料 2 §4 | Max 价格一处为 ¥199，方案包参考为 ¥249 | P1 前冻结价格版本，改价必须同步重算窗口和毛利 |
| 设计稿 §6.2 与材料 3 `SubscriptionPlan.TotalAmount` | 月等值人民币与 quota 直接复用数值，换算因子没有字段或配置 | 对外只写 quota，人民币等值需要独立且可审计的换算配置 |
| 设计稿 §10.1 与 §14.5，材料 3 文件清单 | P0 工作项列出令牌创建、查询、撤销，实际说明令牌 CRUD 放到 P1 | 统一按 P1 处理，P0 不对外展示令牌可用承诺 |
| 设计稿 §8.3 与 `model/subscription.go:CreateUserSubscriptionFromPlanTx` | 设计要求快照钱包回退策略，代码复用普通 `AllowWalletOverflow` 并在计划更新时改写计划行 | Coding 钱包策略独立建模，普通订阅字段不被 Coding 配置污染 |
| 设计稿 §10.1、§8.25 与材料 3 | 设计要求三库迁移验证，当前只做过 SQLite | 未完成三库矩阵前不得声明数据库兼容 |
| 设计稿 §6.11 与 `model/apiduo_coding_plan.go:GetActiveCodingUserSubscription` | 设计允许多订阅并存，状态接口只返回最早到期的一条 | 首期禁止并存，或返回所有有效订阅 |
| 设计稿 §14.5 与 `controller/apiduo_coding_plan.go:UserGetCodingPlanStatus` | 关闭态描述为接口空态或明确错误，代码仍返回已购用户 `current` | 明确关闭只停止新购，已购状态是否可读需统一文案和接口契约 |
| 设计稿 §8.7 与材料 3 reservation 常量 | 设计包含 in-flight、partial_refunded、compensating、failed，代码只定义三种状态 | P1 前固定状态机和迁移表 |
| 设计稿 §8.21 与 `pkg/apiduo/codingplan/codingplan.go` | 令牌撤销在设计中允许 401 或 403，代码固定为 403 | 固定一个状态码，并在 SDK 重试语义中保持一致 |
| 设计稿 §8.2 与材料 3 管理接口 | 收尾缓冲列已建模，但配置接口不读写，业务配置也不携带 | P2 前保持零值关闭，不能出现存储值与页面值不一致 |
| 设计稿 §13.1 与当前默认白名单 | 合规分叉要求境内公众场景只接已备案国产模型，当前设计默认仍含境外前缀 | 上线境内 C 端前必须完成路线拍板和白名单替换 |
| 设计稿 §13.4 与 §6.9 | 信任区出现按未消耗比例退款，购买规则没有完整退款公式 | 未完成法务和财务规则前，不得对外承诺比例退款 |
| 设计稿 §6.3、§6.4 与 P0 校验 | 模型前缀校验只阻止裸 `*`，没有供应商别名、默认模型和高成本后缀的运营审核 | P1 先定义规范化、别名映射和空模型拒绝规则 |

## 4. 修复清单

| 级别 | 问题 | 证据 | 最小修复 | 落点 |
|---|---|---|---|---|
| 高 | Coding 计划会污染普通订阅的 `allow_wallet_overflow` | `controller/apiduo_coding_plan.go:AdminUpdateCodingPlan`、`model/subscription.go:CreateUserSubscriptionFromPlanTx` | 不再改写普通计划字段，Coding 购买和准入单独强制 false | P0 补丁 |
| 高 | 月额度与 5h、周额度没有交叉校验 | `pkg/apiduo/codingplan/codingplan.go:Validate`、`controller/apiduo_coding_plan.go:AdminUpdateCodingPlan` | 校验 `5h ≤ 周 ≤ 月 quota`，拒绝零价格或显式建模免费计划 | P0 补丁 |
| 高 | 购买、令牌、订阅和支付没有接通 | 材料 3 文件清单，`router/apiduo_routes.go:registerApiduoCodingPlan` | 订单完成、快照、令牌创建和失败回滚组成幂等事务 | P1 必做 |
| 高 | `PreConsumeUserSubscription` 仍忽略模型和协议 | `model/subscription.go:PreConsumeUserSubscription` | 在唯一入口接入专用令牌、协议、规范化模型和 Coding 分支 | P1 必做 |
| 高 | Redis reservation 与月额度预扣可能半成功 | 设计稿 §8.9、§8.18、§10.2 | Lua 原子处理同层资源，跨数据库失败使用 request ID 补偿 | P1 必做 |
| 高 | 最终 usage 超过预扣的处理未定义 | 设计稿 §8.17、材料 3 未实现结算 | 定义保守预扣、单请求上限和补扣失败策略 | P1 必做 |
| 高 | 境内模型和供应商合规路线未拍板 | 设计稿 §13.1、材料 2 §4 | 增加模型、授权、数据和地区硬门槛，默认关闭 | P0 补丁 |
| 高 | 三数据库迁移只验证 SQLite | 设计稿 §8.25、材料 3 文件清单 | 完成三库新库、旧库、重复启动和唯一约束矩阵 | P1 必做 |
| 中 | 过期订阅仍计入 `MaxPurchasePerUser` | `model/subscription.go:CountUserSubscriptionsByPlan`、`CreateUserSubscriptionFromPlanTx` | 普通购买增加 active 和 end_time 条件，优惠单独计数 | P0 补丁 |
| 中 | 多订阅状态只返回一条且标题不取快照 | `model/apiduo_coding_plan.go:GetActiveCodingUserSubscription`、`controller/apiduo_coding_plan.go:UserGetCodingPlanStatus` | 首期禁止并存，或返回全部快照并保存标题 | P0 补丁 |
| 中 | reservation 状态无法表达补偿和部分退款 | `model/apiduo_coding_plan.go:CodingReservationStatus*` | 固定完整状态机和幂等迁移 | P1 必做 |
| 中 | Chat Completions 全档位造成通用 API 旁路 | 设计稿 §6.2、§7.4、§9.13 | 默认收窄协议，批量请求不进入 Coding Plan | P1 必做 |
| 中 | 支付合规锁没有覆盖支付完成回调 | `controller/apiduo_coding_plan.go:UserListCodingPlans`、材料 3 未核实 `CompleteSubscriptionOrder` | 下单和回调再次检查合规与开关 | P1 必做 |
| 低 | 2.7×和5.8×没有明确是月 quota 倍数 | 设计稿 §13.2、§6.2 | 修改页面标签，补充 quota 单位和恢复规则 | P0 补丁 |
| 低 | 收尾缓冲字段存储与配置接口脱节 | `model/subscription.go`、`controller/apiduo_coding_plan.go` | P2 前保持零值关闭或补齐整条配置链 | P0 补丁 |

## 5. 给推进到 P1 的一句话建议

先冻结合规路线、quota 与价格口径、购买幂等和预扣状态机，再以专用令牌隔离、Redis fail-closed、三库迁移验证为准入条件推进 P1。

---

## 四、两档对比与待办优先级（不含合规）

### 4.1 deep 档新增、sol 档未提的发现（调度方逐条核实）

| deep 结论 | 级别（deep 定） | 核实结果 | 建议落点 |
|---|---|---|---|
| 保存配置可造出「周窗口 > 月额度」，`5h ≤ 周` 校验通过但月额度先耗尽 | 高 | 属实：`codingplan.Config` 不含月额度，`Validate` 无法比较；`AdminUpdateCodingPlan` 只查 `TotalAmount > 0`。例：月 10 / 周 45 / 5h 12 可保存 | P0 补丁：校验 `5h ≤ 周 ≤ 月额度`（Config 增加 MonthQuota 或 controller 层校验），补边界测试 |
| 价格可配 0，零元单可买到真实额度 | 高 | 属实：controller 只拒 `< 0`；`PurchaseSubscriptionWithBalance` 仅拒 `PriceAmount < 0`，`calcSubscriptionBalanceQuota(0) = 0` 直接跳过扣款并创建订阅（`model/subscription.go:807,836`） | P0 补丁：Coding 启用时要求 `PriceAmount > 0`；若要做免费档需显式建模 |
| 闸门顺序设计稿三处矛盾：§6.11/§8.5（窗口→月额度→并发）vs §8.16/§12.2（并发→窗口→月额度） | （列在冲突表） | 属实：§12.2 第 11–14 步确实是并发→5h→周→月；§8.5 与 §6.11 是窗口→月额度→并发 | 设计稿定稿唯一顺序（建议：身份→协议模型→并发→两窗口→月额度） |
| `in_flight` / `partial_refunded` / `compensating` / `failed` 状态未进模型常量 | 中 | 属实（引用位置应为 §8.6 统一请求状态表，非 §8.7 reservation 表，§8.7 本身只有三种状态）；`model/apiduo_coding_plan.go` 常量只有 `reserved/settled/refunded` 三个 | P1 前定状态机；P0 补常量备注 |
| 首期三档全开 `/v1/chat/completions` 会把 Coding Plan 变成低价通用 API | 中（列入「不同意」） | 这是产品判断，非事实错误：与 design §7.4、§13.6（保留三协议全档位 + 令牌可收窄）冲突，需产品拍板 | 产品决策：三协议默认开 + 令牌可收窄 vs 默认仅 messages/responses |
| 多订阅并存时状态接口只返回一条（`Limit(1)`） | 中 | 属实：`GetActiveCodingUserSubscription` 带 `Limit(1)`，而 §6.11 允许并存多实例 | 产品拍板：首期禁止并存（购买限制），或状态接口列全部 |
| 升级（Lite→Pro）无规则 | 中 | 属实：设计稿 §6.9 只定义续费/过期/降级，未定义在途升级 | 首期明确「只允许新购独立订阅/禁止升级」 |
| 收尾缓冲字段无配置闭环 | 低/中 | 与 sol 档一致（已核实） | P2 前保持零值或删除 |
| 「2.7×/5.8×」无量纲 | 低 | 设计稿 §13.2 写「2.7 倍 Lite 用量」，量纲是「用量」，建议改「月额度为 Lite 的 2.7 倍」 | P0/P1 文案 |
| 支付合规锁未覆盖回调 | 中 | 与合规无关的部分成立：`CompleteSubscriptionOrder` → `CreateUserSubscriptionFromPlanTx` 不检查 `IsCodingPlanEnabled()`，开关关闭后旧订单回调仍可创建订阅 | P1 必做：下单/回调/创建事务内重复检查开关与计划类型 |

### 4.2 两档一致的核心结论（合并去重）

1. **Coding 计划会污染普通订阅语义**：`AdminUpdateCodingPlan` 把 `allow_wallet_overflow=false` 写进计划行且关闭时不恢复；`CreateUserSubscriptionFromPlanTx` 对 Coding 仍按 `UpgradeGroup` 改 `users.group`（违反 §5.2.4 / §6.9.4 / §11.1）。→ P0 补丁。
2. **quota 单位与金额口径未统一**（调度方补充，两档均未定到 P0 级）：配置页直接编辑原始 quota 整数，上游订阅抽屉按展示货币换算，控制台再按 `quotaPerUnit=500000` 折回展示货币。→ P0 补丁。
3. **购买入口未受全局开关约束**：普通 `/wallet` 计划列表只过滤 `enabled=true`，`PurchaseSubscriptionWithBalance` / 订单完成 / 后台绑定都不查 `IsCodingPlanEnabled()`。→ P0/P1 补丁。
4. **状态/快照不完整**：状态接口读实时标题；状态视图缺 5h/周窗口已用、并发占用、令牌摘要；`coding_version` 同秒可重复；关闭态两接口口径不一（`UserListCodingPlans` 空 vs `UserGetCodingPlanStatus` 仍返回 current）。→ P0 补丁。
5. **`MaxPurchasePerUser` 计入过期订阅**（§6.12 已点名，P0 未修）。→ P0 补丁。
6. **P1 的硬骨头是跨系统状态机**：`PreConsumeUserSubscription` 事务顺序（当前先锁订阅、跑 `maybeResetUserSubscriptionWithPlanTx`、`modelName` 未用）、Redis 窗口/并发 Lua 的半成功、流式断开与 usage 缺失时的释放与保守结算、`CompleteSubscriptionOrder` 幂等（两档都标未核实）。→ P1 设计先行。
7. **三库迁移仅 SQLite 验证**（两档均标高）。→ P1 准入条件。

### 4.3 建议的修复顺序（已剔除合规项）

- **第一批（P0 补丁，全在自有文件与少量上游标记块内）**：
  1. `AdminUpdateCodingPlan`：校验 `5h ≤ 周 ≤ 月额度`、`PriceAmount > 0`；`coding_version` 改唯一递增值；关闭 Coding 时不保留 `allow_wallet_overflow=false`、恢复原值；启用 Coding 的计划禁止 `UpgradeGroup`（或 `CreateUserSubscriptionFromPlanTx` 对 `plan.CodingEnabled` 跳过用户组修改）。
  2. 配置页 quota 字段与上游订阅抽屉统一为「按展示货币编辑 + 存库换算」，或显式标注 quota 单位并补三档真实 quota 数值。
  3. `UserGetCodingPlanStatus` 返回全部生效 Coding 订阅（或首期购买限制为 1 条并存）、标题不读实时计划表（或明确标注为计划当前名）。
  4. 普通购买路径加 `IsCodingPlanEnabled()` / `coding_enabled` 闸门（`GetSubscriptionPlans` 或 `CreateUserSubscriptionFromPlanTx`）。
- **第二批（P1 设计定稿，动代码前）**：闸门顺序二选一写死（建议并发→5h→周→月额度，与 §8.16/§12.2 一致并回写 §6.11/§8.5）；reservation 状态机与补偿；reconcile；`CompleteSubscriptionOrder` 幂等核对；三库迁移矩阵。
- **产品待拍板**：`/v1/chat/completions` 是否全档位默认开放；是否允许并存多订阅与在途升级；档位数值（窗口比例统一 vs 保留现状并在页面说明第三周触顶）。
