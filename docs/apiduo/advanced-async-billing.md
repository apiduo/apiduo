# 高级异步渠道（type=8001）· 计费配置说明

**价格只写在模型定价里。** 渠道侧只声明两件事：上游报文长什么样、请求把计价要读的事实放在哪里。

## 一、分工

| 位置 | 配什么 |
|---|---|
| 模型定价（系统设置 → 模型定价 → Expression billing） | 单价与公式，即一条 `tier(...)` 表达式 |
| 渠道 `settings.advanced_async.billing` | 取数口径：从哪里读秒数、读不到怎么办、哪个字段是档位 |

渠道的 `billing` 只有四个字段：

| 字段 | 作用 |
|---|---|
| `duration_path` | 从请求体取时长的路径，默认 `["duration"]` |
| `default_seconds` | 取不到时长时 `seconds` 事实的兜底值 |
| `token_fallback_price` | 非表达式任务拿不到 token 用量时的结算价（见第五节） |
| `factors` | 档位倍率表：`key` / `path` / `values` / `default` |

表达式只能读四个事实，全部由适配器 `ExtractUsageFacts` 发布：

| 事实 | 含义 |
|---|---|
| `count` | 恒为 1 |
| `seconds` | 请求时长，走 `duration_path`，取不到用 `default_seconds` |
| `tokens` | 上游回包的 token 数，路径见第四节 |
| `factor` | 所有 `factors` 倍率连乘后的单值 |

`factor` 缺省时是 1；`seconds` 在既没有时长也没有兜底值时**不存在**——表达式若读 `u("seconds")` 会因缺字段拒绝请求，所以按秒计价必须配 `default_seconds`。

## 二、三种计价

```
按次        tier("request", u("count") * 0.10)
按秒        tier("base", u("seconds") * u("factor") * 0.02)
按 token    u("tokens") > 0
              ? tier("token", u("tokens") * 0.98 / 1000000)
              : tier("call", u("count") * 0.10)
```

- 按秒的单价是**每秒价**，不是每次价。
- 按 token 的表达式**必须**在不读 tokens 时也能算出正数，否则保存被拒（`TaskTokenPriceNeedsFallback`）：上游漏报用量时不能结算成 0。所以按 token 一律写成上面这种三元式。
- **不要把两个 `tier()` 相加**：`tier(...) + tier(...)` 会通过校验、金额也确实相加，但结算快照的 `EstimatedTier` 只记最后一个名字，账对得上而"按哪一档算的"查不出来。
- 同一模型只有一条表达式，也就是只有一个价。

## 三、保存即生效

`billing_setting.billing_expr` 存在且非空，`GetBillingMode` 就判定该模型为 `tiered_expr`，不需要再手工往 `billing_setting.billing_mode` 补一条同名记录。显式写 `ratio` 仍然优先，用于「保留公式、暂时按倍率计费」的场合。

定价面板的表达式编辑器直接写这里，保存后下一次请求就按新价预扣。

## 四、按 token 的上游要求

上游查询接口必须返回 token 数，并在渠道里配好路径：

```json
"fields": {
  "completion_tokens_path": ["usage", "completion_tokens"],
  "total_tokens_path": ["usage", "total_tokens"]
}
```

不配就完全不提取，`tokens` 事实恒为 0，表达式只会命中兜底档。

火山官方 Ark 的 Seedance 会返回 `usage.completion_tokens`；`aivideomaker` 兼容层**不返回**（任务视图恒为 `usage: null`），所以接 avm 只能用按次或按秒计价。

## 五、渠道 `token_fallback_price` 的适用范围

它只覆盖**没有表达式**的模型：这些任务按 `ModelRatio` 估算预扣，完成时如果上游没报 token 数，就按这个每次价结算。配了表达式的模型不走这条路径——表达式自己的兜底档承担同一职责。

回退金额 = `token_fallback_price × QuotaPerUnit × groupRatio`，groupRatio 用提交时冻结的那份（含个人折扣）。

## 六、怎么验证生效

查任务记录与消费日志：

- 按次 → 日志只有 `Action generate`
- 按秒 → 日志带 `Billing parameters: seconds: 5.00, resolution: 2.00`
- 按 token → 完成后再来一条 `Recalculated from tokens: ...` 或兜底档的结算记录，任务 `quota` 是重算后的值

## 七、常见坑

1. **按秒单价写成每次价** —— 实际扣费会被放大到「秒数倍」。
2. **按秒表达式没配 `default_seconds`** —— 客户端不传时长时请求直接 400（缺 `seconds` 事实），不是退回按次。
3. **`factors` 的倍率写在渠道，不是模型定价** —— 改倍率不动 `ModelRatio` / `ModelPrice`，广场的模型价格不会跟着变。档位差异大的模型建议把倍率写进表达式，只把「客户端拼写 → 档位」的映射留在渠道。
4. **`billing` 是渠道级配置** —— 一个渠道共用一套 `duration_path` / `default_seconds` / `factors`，按模型只能改价格，不能改取数路径。
5. **老的 `billing.mode` / `billing.models` 已删除** —— 保存时会明确报错，见第八节。

## 八、迁移旧配置（`mode` / `models`）

`billing.mode`（`per_call` / `per_second` / `per_token`）与按模型覆盖的 `billing.models` 已经删除。它们曾把同一个 `ModelPrice` 在不同渠道解释成不同单位，导致同一模型的单价随渠道变化。现在这两项出现在 settings 里会在保存时被拒绝：

```
advanced_async.billing.mode is retired: price the model with a billing expression instead
```

迁移对照（按次/按秒单价取自原来的 `ModelPrice`，按 token 取自 `ModelRatio`）：

| 旧配置 | 新写法 |
|---|---|
| `mode: per_call` | `tier("request", u("count") * ModelPrice)` |
| `mode: per_second` | `tier("base", u("seconds") * u("factor") * ModelPrice)`，并确认渠道有 `default_seconds` |
| `mode: per_token` | `u("tokens") > 0 ? tier("token", u("tokens") * ModelRatio / 1000) : tier("call", u("count") * token_fallback_price)` |
| `models: {A: per_second}` | 只给模型 A 写表达式，其余模型按各自原价写 |

迁移后渠道里只留 `duration_path` / `default_seconds` / `token_fallback_price` / `factors`。

**升级前务必逐条检查存量 8001 渠道**：`mode` 不再生效，未迁移的渠道会按模型的 `ModelPrice` 按次计费（没有 `ModelPrice` 则按 `ModelRatio` 估预扣），**不会报错**。检查方式是查看每条渠道的 `settings.advanced_async.billing` 是否还带 `mode` 或 `models`。
