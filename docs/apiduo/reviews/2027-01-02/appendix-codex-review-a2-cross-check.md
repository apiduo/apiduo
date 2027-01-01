## 1. 计价模型修正：复用 billingexpr，保留 PricingSpec 作为声明契约

**确认。最小且正确的扩展是 `SiteModelRate + 可选 billing_expr + 显式资产绑定 + 计费模式`，直接复用现有 billingexpr 引擎。无需另造一套 PricingSpec 计算引擎。**

我修正原报告第四节的实现建议。原报告关于计量、定价、资产分离的判断仍然成立，但新增源码证明，网关已有足够通用的表达式求值基础。PricingSpec 可以收缩为声明、校验、编译和快照契约。

### 1.1 新增源码核实结果

| 能力 | 核实结论 | 代码证据 |
|---|---|---|
| Token 费率 | 支持输入、输出、缓存等变量 | `gateway/pkg/billingexpr/run.go:72-77` |
| 任务用量 | 支持 `u(...)` 读取用量事实 | `gateway/pkg/billingexpr/run.go:126` |
| 图片计量 | 支持按请求数量预留、实际交付数量结算 | `gateway/pkg/billingexpr/expr.md:150-163` |
| 请求参数 | `param(path)` 支持读取请求体 JSON | `gateway/pkg/billingexpr/expr.md:172` |
| 分档规格价格 | 支持枚举条件、三元表达式、不同分档费率 | `gateway/pkg/billingexpr/expr.md:392-405` |
| 混合定价 | 支持常数项与多个用量项相加，以及任务 token 计量 | `gateway/pkg/billingexpr/expr.md:405-415` |
| 一口价 | `fixed()` 设置 BillingUnitRequest 并自动处理百万倍换算 | `gateway/pkg/billingexpr/run.go:89-93` |
| 终态结算 | 冻结快照、重新求值、模式换算、舍入 | `gateway/pkg/billingexpr/settle.go:12-40` |
| 配置入口 | 已有 `tiered_expr` 模式和模型表达式读取入口 | `gateway/setting/billing_setting/tiered_billing.go:22,80` |

**两项需要精确区分的引擎语义：**

- `tier()` 负责记录命中的价格档位，`fixed()` 才会设置 `BillingUnitRequest`。见 `run.go:85-93`。
- `TaskUsageBilling=true` 时明确禁止使用 `fixed()`。任务一口价可采用返回请求总价的常量表达式，不能直接照搬普通请求的 fixed 语法。见 `settle.go:28-31`。

另外，`u("resolution")` 能否用于某个具体模型，取决于该任务适配器是否提供对应的枚举事实。通用表达式支持与具体 provider 已接入应分别验收。

### 1.2 建议的最小数据结构增量

保留现有 `SiteModelRate` 所有字段，增加以下可选字段。以下为设计草案。

```go
BillingExpr      string `json:"billing_expr,omitempty"`
ExprMode         string `json:"expr_mode,omitempty"`       // token | task_usage
OutputAsset      string `json:"output_asset,omitempty"`    // credit | image_count | video_ms
MeterProfile     string `json:"meter_profile,omitempty"`
SpendPolicyRef   string `json:"spend_policy_ref,omitempty"`
```

其中 `OutputAsset` 和 `asset_code` 可以统一为一个权威字段，避免重复维护。

| 场景 | 表达式示意 | 输出资产 |
|---|---|---|
| 存量 WorkBuddy | 继续由五项费率生成原表达式 | credit |
| 每次调用 5 积分 | `tier("base", fixed(5))` | credit |
| 每张 25 积分 | `tier("base", u("image_count") * 25)` | credit |
| 分辨率秒价 | `u("resolution") == "1080P" ? tier("hd", u("seconds") * 45) : tier("sd", u("seconds") * 19)` | credit |
| 原生张数 | `tier("base", u("image_count"))` | image_count |
| 原生视频时长 | `tier("base", u("seconds") * 1000)` | video_ms |
| 固定费加任务 token 费 | `tier("base", 2 + u("tokens") * 20 / 1000000)` | credit |

以上为**站点资产口径的表达式示意**。不能直接把其中的积分数值送入当前美元换算路径，需要明确以下边界。

### 1.3 复用现有引擎仍必须补齐的六个边界

#### ① 表达式输出单位与 Gate 预扣换算

这是最重要的一项。

`gateway/pkg/billingexpr/settle.go:12-22` 和 `expr.md:380-390` 确认存在两套换算公式。

```text
Token 模式
quota = exprOutput / 1,000,000 × QuotaPerUnit × GroupRatio

TaskUsage 模式
quota = exprOutput × QuotaPerUnit × GroupRatio
```

当前 `gateway/model/apiduo_site_entitlement.go:270-281` 已通过 `Q / common.QuotaPerUnit` 对 token 系数缩放，`331-346` 在预扣阶段固定执行百万分之一换算。

**该预扣路径必须改造。** 若直接注入任务表达式，仍然沿用当前除以百万的逻辑，会出现百万倍预扣偏差。

建议新增站点计费快照构造器，明确冻结：

- `TaskUsageBilling`
- `ExprString / ExprHash / ExprVersion`
- `QuotaPerUnit` 与站点 Q 的转换约定
- `GroupRatio`
- `OutputAsset`
- 预计用量和规范化规格

积分表达式可以选择在快照层设置站点 Q，或者在编译层转换为原引擎所需的价格系数。两种方式只能选择一种，防止重复换算。

#### ② 原生资产与积分必须分开

billingexpr 目前解决的是数值求值和 quota 转换，尚未表达资产路由。

`gateway/pkg/billingexpr/settle.go:12-40` 的结算最终仍进入 quota 换算。

建议将求值结果包装成：

```text
RatedAmount {
  asset_code
  amount_atoms
  pricing_snapshot_id
}
```

原生资产直接进入对应量纲账本。积分资产进入站点积分换算和 Gate。原生张数、毫秒不能先经过美元 quota 换算再还原。

#### ③ 单一 output_asset 不足以表达混合抵扣

图片任务可能同时扣除张数与积分。

例如生成 10 张，原生池仅剩 6 张，剩余每张 25 积分。

```text
原生冻结  6 image_count
积分冻结  100 credit
```

这需要 `SpendPolicy` 负责优先级、可替代档位、分摊和缺口补差。

现成参考为 `bff/server/ledgerDb.mjs:423-470`。

**billingexpr 负责计算价格，PoolAllocator 负责决定从哪些资产扣款。**

#### ④ 预扣、实际交付与规格规范化

`param(...)` 表示请求参数，`u(...)` 表示计量事实，两者不可混用。

图片、视频任务应分别冻结规范化请求规格和实际交付用量，预扣与上游发送使用同一份规范化参数。

依据为 `gateway/pkg/billingexpr/expr.md:150-163`、`bff/server/jobEngine.mjs:272-281,896-905,1014-1016`。

#### ⑤ 费率快照必须贯穿购买和结算

同步扩展以下位置：

- `gateway/model/apiduo_site_profile.go:103-113,569-586`，增加表达式校验，允许非 token 模型不填写 pin/pout。
- `gateway/model/apiduo_site_entitlement.go:15-42,103-128`，冻结表达式、模式及资产绑定。
- `gateway/model/apiduo_site_entitlement.go:285-348`，构造兼容的预扣快照。
- `gateway/model/apiduo_site_pool.go:795-804`，避免相同 TargetID 的新表达式覆盖历史合同。

存量无 `billing_expr` 的订阅保持原有生成路径。新表达式应经过发布期编译、变量白名单、单位合法性和成本预检。

#### ⑥ TaskUsageBilling 不替代多资产结算状态机

`gateway/pkg/billingexpr/settle.go:28-40` 提供冻结表达式的终态重新求值和 quota 计算。

BFF 的 `ledgerDb.mjs:489-571` 仍承担多 grant 捕获、释放、幂等、到期处理等职责。Go 需要吸收这些能力，同时保留 Coding Gate 的准入与恢复机制。

本次新增源码仍不足以证明完整 Coding Reservation CAS 与异步任务结算已经贯通，正式切账本前需要单独验证。

**修正后的目标职责划分**

```text
SiteModelRate / PricingSpec  配置声明与版本
              ↓
billingexpr                  唯一表达式求值引擎
              ↓
Asset Conversion             积分与原生最小单位换算
              ↓
PoolAllocator                资格、优先级、分摊、补差
              ↓
Gate + Reservation           准入与冻结
              ↓
Settlement + Ledger          终态捕获、释放、冲正
```

## 2. 四项缺陷最终定级

- **a）P0 必修**　`siteConfigStore.mjs:693-695` 视频秒数误除千，成本低估千倍，修正单位。
- **b）P0 必修**　`siteConfigStore.mjs:539` 整体替换跳过亏本阻断，统一执行护栏。
- **c）P0 必修**　`jobEngine.mjs:272-275,764,897-899` 时长口径分裂，预扣前统一规范化。
- **d）P0 必修**　`studioServer.mjs:1173-1181` 模态校验旁路属 P1，网页漏计 API 窗口属 P0。

d 项资金路径证据为 `ledgerDb.mjs:450-456` 与 `apiPlanEngine.mjs:501-545`。应明确网页消费 API 订阅池的合同规则，禁止未经声明的跨渠道扣池。

## 3. 路线 A 与渐进路线的顺序裁决

**先 P0 统一声明、修资金缺陷、完成 BFF 多租户改造，再 P1 复用 billingexpr 影子对账，最后 P2 逐站迁入 Go。支持路线 A 终局，反对立即切账本。**