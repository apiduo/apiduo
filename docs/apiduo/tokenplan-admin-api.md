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
| PUT    | `/settings`                 | `billing:write` | 修改全局开关、展示名称、币种或品牌 |
| POST   | `/subscriptions/:id/resets` | `billing:write` | 给订阅增加重置次数，传正整数 count |
| GET    | `/readiness`                | `billing:read`  | 查询开售条件，未确认合规时也可读   |

计划路径的 id 是计划 ID。追加重置次数使用用户订阅 ID，超时后先核实结果再重试。
列表包含普通订阅计划，操作前核对 id、title 和 coding_enabled。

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

短窗口内的用量已计入长窗口，因此等额时短窗口不会额外拦截请求。后端仍统计并先检查短窗口，两窗同时超额时可能返回短窗口错误。长窗口、套餐总额度、并发和 RPM 等限制仍生效。

公开套餐页、控制台套餐列表和购买弹窗按套餐配置展示，订阅概览按订阅快照展示。等额时，默认 5 小时窗口显示「无 5 小时限制」，自定义时长显示「无单独的短窗口限制」。修改套餐不会追溯更新已有订阅快照。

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
