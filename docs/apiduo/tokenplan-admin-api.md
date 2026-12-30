# Token Plan（Coding Plan）运营接口

管理前缀为 `/api/apiduo/admin/coding`，下表路径均相对该前缀。
使用管理员 PAT，按任务分配最小权限。只做巡检时仅授予 `billing:read`。
请求使用 JSON。业务失败可能返回 HTTP 200，务必检查 `success`。
仅在 `success=true` 时读取 `data`，失败时记录 `message`，不要打印凭据。

## 接口清单

| 方法   | 路径                        | PAT scope       | 用途                               |
| ------ | --------------------------- | --------------- | ---------------------------------- |
| GET    | `/plans`                    | `billing:read`  | 获取计划、全局开关、模型与协议选项 |
| POST   | `/plans`                    | `billing:write` | 创建未上架的草稿，至少传 title     |
| PUT    | `/plans/:id`                | `billing:write` | 部分更新计划，返回保存后的管理视图 |
| DELETE | `/plans/:id`                | `billing:write` | 删除无引用的计划，返回 id          |
| PUT    | `/settings`                 | `billing:write` | 修改全局开关、展示名称、币种、品牌、通用模型或模型展示顺序 |
| POST   | `/subscriptions/:id/resets` | `billing:write` | 给订阅增加重置次数（发卡），传正整数 count |
| POST   | `/subscriptions/:id/reset`  | `billing:write` | 代客刷一次重置卡立即清空短/长窗（单数 reset） |
| POST   | `/users/:id/subscriptions`  | `billing:write` | 代客手动开通 Token Plan（带目标角色权限校验） |
| POST   | `/subscriptions/:id/cancel` | `billing:write` | 作废指定 Token Plan 订阅（带目标角色权限校验） |
| GET    | `/readiness`                | `billing:read`  | 查询开售条件，未确认合规时也可读   |

计划路径的 id 是计划 ID。重置接口使用用户订阅 ID，超时后先核实结果再重试。
列表包含普通订阅计划，操作前核对 id、title 和 coding_enabled。

## 代客刷重置卡（清窗）

`POST /subscriptions/:id/reset`（单数）与发卡接口 `/resets`（复数）对称：直接以管理员身份代客消耗 1 次窗口重置卡，立即清空该订阅的短窗口与长窗口滚动占用（`window_5h_used` / `window_week_used` 归零）。

- **语义与用户侧清窗一致，补卡与扣卡原子化**：走 `model.AdminApplyCodingPlanReset`（gate hold、单次行锁事务内完成可选补 1 次卡与扣 1 次卡、窗口代际 `coding_window_generation` +1、清空 Redis 窗口键、pending 收尾）；**不动套餐周期总额度 `amount_used`、不恢复账单、不影响在途并发租约**。Team 订阅同样支持。清窗失败整笔事务回滚，不会残留白送的卡；已有 pending 清窗时明确返回 `coding_gate_unavailable`。
- **请求体（可空）**：
  - `grant_if_empty`（布尔，默认 `false`）：剩余重置次数为 0 时，为 `true` 则先自动赠送 1 次再立即消耗（终态卡数 `total +1, used +1`）；为 `false` 时无卡返回 `code: "coding_reset_unavailable"`。
  - `reason`（字符串，可选，≤200 字符）：记入审计 `other.op.params.reason`。
- **鉴权**：管理员 `AdminAuth` + PAT scope `billing:write`（浏览器管理员会话同样可用）。普通用户（含 role=1 携带 `wallet:write` 或 `billing:write` PAT）一律拒绝；`billing:read` 也被拒绝。非 Root 管理员只能操作 `role` 低于自身的用户（不能对同级 Admin 或 Root 清窗、发卡、调并发、开通或作废订阅）。
- **响应 `data`**：
  - `granted`：本次是否自动补发过卡；
  - `reset_total` / `reset_used` / `reset_remaining` / `window_generation`；
  - `subscription`：清窗后的订阅实时视图（与用户侧返回结构一致，含已归零的 `window_5h_used`、`window_week_used`）。
- **错误码**（HTTP 200 + `success: false`，读取 `code`）：`invalid_subscription_id`（id 非正整数）、`invalid_reset_request`（JSON 非法、`grant_if_empty` 非布尔或 reason 超长）、`coding_subscription_missing`（订阅不存在或非 Coding 订阅）、`coding_subscription_expired`（已过期或取消）、`coding_reset_unavailable`（无剩余卡且未开 `grant_if_empty`）、`coding_gate_unavailable`（已有重置在处理中或 Redis/Gate 暂不可用）、`coding_reset_pending` 场景由 `coding_gate_unavailable` 表达。
- **幂等与重试**：与发卡不同，重复成功调用会**再消耗 1 张卡**；响应超时后先查询 `/api/user/admin-coding/:uid` 或重读订阅 `coding_last_reset_at` / `window_generation` 确认是否已执行，不要直接重试。
- **审计**：每次成功写入 `coding_plan.reset_apply`（category=`operation`，含 `target_user_id`、`user_subscription_id`、`granted`、`generation`、卡数与 `reason`）；`grant_if_empty` 实际补发 1 张卡时同时写入一条 `coding_plan.reset_grant` 审计。

## 用户详情抽屉专用开通与作废接口

用户管理详情抽屉中的「手动开通 / 作废订阅」不直接调用上游通用接口，而使用下面两个额外强制 `canManageTargetRole` 校验的接口：

- `POST /api/apiduo/admin/coding/users/:id/subscriptions`：请求体 `{"plan_id": <int>}`，为指定用户开通 Coding 套餐（`:id` 为 `users.id`）。仅接受 Coding 计划，需支付合规条款已确认。
- `POST /api/apiduo/admin/coding/subscriptions/:id/cancel`：请求体可选 `{"reason": "..."}`（≤200 字符），作废指定 Token Plan 订阅（`:id` 为 `user_subscriptions.id`），非 Coding 订阅拒绝在此作废。
- 两者 PAT scope 均为 `billing:write`，非 Root 操作者不能对同级或更高角色（含 Root）用户操作；审计分别记录 `coding_plan.subscription_grant` 与 `coding_plan.subscription_invalidate`。

```sh
base="${APIDUO_BASE_URL%/}/api/apiduo/admin/coding"
curl -sS -X POST -H "Authorization: Bearer $APIDUO_PAT" \
  -H 'Content-Type: application/json' \
  -d '{"grant_if_empty":true,"reason":"客户周限已满，代客放开"}' \
  "$base/subscriptions/$USER_SUBSCRIPTION_ID/reset"
```

## 部分更新

PUT plans/:id 是部分更新，省略即保持原值；清空字符串显式传 ""；整包回传也兼容。
JSON null 等同省略。显式 0、false、空数组均参与校验。
标题去除首尾空白后不能为空。副标题和三个支付产品号都可清空。
可传入最近读取的 `coding_version` 做乐观并发校验。版本冲突时返回 HTTP 200，响应包含 `success: false` 和 `code: "coding_plan_version_conflict"`。调用方应重新读取计划，核对修改后再保存。省略该字段或传 `null` 时不校验版本。显式传入字符串时，校验去除首尾空白后的版本，空字符串和纯空白均按空版本校验。

- `enabled=false` 只下架，保留 Coding 配置。
- `coding_enabled=false` 同时下架并恢复钱包回退，不要同时传 `enabled=true`。
- 启用 Coding 后禁止钱包回退，并清空升级和降级分组。
- 启用前补齐协议、模型前缀、窗口额度与限制。价格和总额度必须为正，长窗口额度不能超过总额度。
- 保存会刷新 coding_version。已购订阅沿用购买时的快照。

计划支持 `first_purchase_only`（布尔，默认 `false`）：仅限账号首次购买本计划（按 plan_id 判定，购买其它档位不影响）。为 `true` 时，账号在该计划下有过任意订阅（含过期、取消、管理员绑定）或已支付成功订单即视为限购已满（终身 1 次，不因订阅过期或取消恢复；未支付订单不算）；余额、易支付/官方直连、Stripe、Creem、Waffo Pancake 下单前以及订阅创建事务内都会校验。用户侧套餐视图对该计划返回的 `purchased_count` 为账号是否已购过本计划（0/1）。

## 通用模型与额外模型

`PUT /settings` 传 `{"common_model_prefixes": ["qwen4*","glm-5*"]}` 可配置对所有套餐生效的通用模型前缀；
传 `[]` 清空。前缀规则与计划白名单一致（`*` 结尾为前缀匹配、其余精确、大小写不敏感、最多 200 条、
禁止裸 `*`），非法值返回错误且不覆盖旧值。`GET /plans` 返回 `common_model_prefixes` 与按
`model_options` 解析出的 `common_models`。

计划的 `coding_model_prefixes` 现在只表示本套餐的**额外模型**前缀，实际生效白名单 = 通用模型 ∪ 额外模型：
计划视图 `coding_models` 是生效模型名，`coding_extra_models` 是其中超出通用模型的那部分。
配置了通用模型时，计划可以保留空的额外前缀；未配置通用模型时计划仍至少需要一个前缀。
购买时生效白名单会合并进订阅快照 `coding_model_prefixes`。准入、`/v1/models` 与订阅视图按「当前后台通用前缀 ∪ 订阅快照」计算生效白名单：后台新增通用前缀对存量订阅立即生效（无需重刷快照）；后台移除通用前缀不会回收存量订阅快照中的历史前缀，计划额外前缀的修改仍不追溯已购订阅。
公开套餐接口 `/api/apiduo/coding-plans/public` 另返回 `common_model_prefixes`、`common_models`、
`model_details`（模型名 → `description` / `vendor_name` / `icon` / 模态与能力）以及每个计划的 `coding_extra_models`。
未配置通用模型前缀时，页面把所有在售套餐模型列表的交集视为通用模型。

## 模型展示顺序

`GET /plans` 返回 `model_order`（自定义展示顺序，模型名数组，靠前优先；空数组表示未自定义），
`PUT /settings` 传 `{"model_order": ["kimi-k3.2-flash","qwen4-max"]}` 可保存自定义顺序，传 `[]` 清空。
每项为精确模型名（去空白、转小写、去重、最多 200 条、单个不超过 128 字符，禁止 `*` 与空白），
非法值整单拒绝且不覆盖旧值。

未自定义（或不在自定义列表内）的模型按默认顺序展示：发布时间（模型元数据 `release_date`，新的在前）；
未填发布时间的模型退回平台上架时间（`listed_at`，即元数据 `created_time`）；再按上架时间、版本号比较与名称兜底。
`model_options`、`common_models`、计划的 `coding_models` 以及公开套餐接口都按该顺序输出，后台模型网格、套餐卡、落地页与控制台保持一致。

## 价格与额度单位

`price_amount` 按 USD 语义存库，`currency` 列固定为 USD，价格四舍五入到小数点后 6 位。
独立页面按 `coding_plan_setting.display_currency` 换算展示，`inherit` 跟随站点设置。
当前站点为 CNY、rate=1，页面显示数值等于 price_amount，例如 39 显示为 ¥39。

- 余额支付扣除 `price_amount × QuotaPerUnit` 的 quota。
- Epay 下单直接将 price_amount 的数值作为支付金额（元），不再乘展示汇率。修改展示币种或汇率不会改变实收金额。
- Stripe、Creem、Waffo 依赖各自的产品号。修改本地价格不会自动同步上游价格，运营需同步维护。

以下三个字段均使用 raw quota，不能直接填美元金额。

| 字段                       | 含义       |
| -------------------------- | ---------- |
| `total_amount`             | 计划总额度 |
| `coding_window_5h_quota`   | 短窗口额度 |
| `coding_window_week_quota` | 长窗口额度 |

站点 QuotaPerUnit=500000 时，500000 quota = 1 USD，10 USD 对应 5000000 quota。
窗口时长使用 coding_window_short_seconds 和 coding_window_long_seconds，单位为秒。

### 取消独立的短窗口额度限制

任意套餐都可将 `coding_window_5h_quota` 和 `coding_window_week_quota` 设为同一正整数，例如都填 `5000000`。不能填 0。短窗口时长仍须小于长窗口时长。要恢复独立限制，将短窗口额度调低至长窗口额度以下。

短窗口内的用量已计入长窗口，因此等额时后端准入完全豁免独立短窗限额（仅继续统计短窗实时占用供展示），请求只受长窗口约束。两窗同时超额时统一返回长窗限额错误码 `coding_week_window_exhausted`，不再误报 `coding_5h_window_exhausted`。短窗配额调回小于长窗配额时立即恢复独立短窗限制，无需重启或重建窗口。长窗口、套餐总额度、并发和 RPM 等限制始终生效。

公开套餐页、控制台套餐列表和购买弹窗按套餐配置展示，订阅概览按订阅快照展示。等额时，默认 5 小时窗口显示「无 5 小时限制」，自定义时长显示「无单独的短窗口限制」。修改套餐不会追溯更新已有订阅快照。

## 页面展示约定

- 标题以 `Team` 开头（或含「共享包」）的套餐，在公开套餐页渲染为横跨整行的共享包横幅，排在个人档卡片之后；横幅副标题、价格、额度与模型取套餐配置，四项权益为固定文案。公开页桌面端按每行 4 张卡片排布。
- 主力套餐（标题不以 ` 首月特价` 结尾）按 `sort_order` 排在前面，第一排固定为 4 个主力档（如 Lite / Pro / Max / Ultra）；独立的首月特价 SKU 排在其后并带「首月特价」角标。
- 标题以 ` 首月特价` 结尾且权益与同名基础档完全一致的促销 SKU，会合并到基础档卡片上展示（划线原价 + 首月特价角标），购买时下单促销 SKU；基础档不存在时促销 SKU 独立成卡。
- 模型展示区按模型元数据分为语言 / 向量化 / 视觉 / 语音页签（只显示非空分类），两列模型卡片展示图标、名称与描述；默认显示 6 张，其余折叠为「展开全部模型」；额外模型带「高阶额外」角标。
- 套餐卡默认展示 6 个模型（每个白名单前缀取最新版本一个代表），其余折叠为「+N more」；超出通用模型的额外模型高亮显示。额度倍率按 `月额度 ÷ 20` 展示（¥20 = 1x），折扣百分比按价格对比月额度面值计算。

## 删除限制

仅允许删除从未被用户订阅或订单引用的计划。过期订阅、失败或过期订单也会阻止删除。
遇到以下错误时保留历史记录，改用 `{"enabled":false}` 下架。

`Subscription plan has subscriptions or orders and cannot be deleted`

## 开售前四件套

1. 管理员通过浏览器会话确认支付合规条款，PAT 不能代为确认。
2. 给至少一个启用渠道配置 coding 分组，核对支持的模型和实际可用性。
3. 保留 GroupRatio 原有分组，加入 `"coding":1`。
4. 通过 PUT settings 提交 `{"enabled":true}` 打开全局开关。

还需配置 Redis，并至少上架一个已启用 Coding 的计划。完成后重新读取 readiness。

## 解读 readiness

`data.checks` 返回四个布尔值和两个计数。失败项按下表顺序进入 `data.issues`。
仅当 `issues=[]` 时 `ready=true`。请求成功与开售就绪分别判断。

| checks 字段                  | 失败 code                      | 判定条件                                         |
| ---------------------------- | ------------------------------ | ------------------------------------------------ |
| payment_compliance_confirmed | payment_compliance_unconfirmed | 未确认当前支付条款                               |
| coding_plan_enabled          | coding_plan_disabled           | 全局开关关闭                                     |
| redis_ready                  | redis_disabled                 | Redis 未启用或客户端为空                         |
| group_ratio_coding           | group_ratio_missing            | GroupRatio 缺少 coding                           |
| on_sale_plans                | no_on_sale_plans               | enabled 和 coding_enabled 同为 true 的计划数为零 |
| coding_channels              | no_coding_channels             | 启用且含 coding 分组的渠道数为零                 |

`default,coding` 计入，`coding2` 不计入。每个渠道最多计一次。分组项不去除空格，`default, coding` 不计入。
自检只检查配置，不会探测 Redis 连通性、上游模型响应或支付通道。

## 最小 curl 示例

预先注入站点根地址 APIDUO_BASE_URL、管理员 APIDUO_PAT 和目标 PLAN_ID。
以下命令依次巡检、只改价格、回读确认。写入前核对目标计划。

```sh
base="${APIDUO_BASE_URL%/}/api/apiduo/admin/coding"
curl -sS -H "Authorization: Bearer $APIDUO_PAT" "$base/readiness"
curl -sS -X PUT -H "Authorization: Bearer $APIDUO_PAT" \
  -H 'Content-Type: application/json' -d '{"price_amount":129}' \
  "$base/plans/$PLAN_ID"
curl -sS -H "Authorization: Bearer $APIDUO_PAT" "$base/plans"
```
