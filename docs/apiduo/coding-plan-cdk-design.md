# Token Plan 兑换码（CDK）设计

> 状态：待拍板 ｜ 日期：2026-12-18 ｜ 本稿只定方案，不含实现

## 0 结论

两条诉求分别对应两种「码」，不合成一种：

| | 方式 1：余额码 → 余额支付 | 方式 2：套餐兑换码直兑订阅 |
|---|---|---|
| 码的本质 | 钱包储值（现有 `redemptions`） | 「某套餐 × 某时长」的交付承诺（新表） |
| 兑换动作 | 钱包余额 +quota | 新建 `UserSubscription`（按生成时冻结的快照）+ 一条已完成订单 |
| 是否经过钱包 | 是 | 否 |
| 后端新增 | 几乎为零（现有链路已能跑） | 新模型 / 接口 / 页面 |
| 适用 | 活动赠金、试用金、让用户自选档位 | 渠道分销、线下卖卡、定向档位、赠礼 |
| 不能被挪作他用的保证 | 无（进了余额就是通用资产） | 有（只能激活绑定的套餐） |

- 两条都守 `redemption-optimization.md` 的三条不变量：**生成即负债**、**核销一次性不可逆**、**码即现金**。
- 方式 2 **不做成**「先充余额、再自动扣款买套餐」：余额可自由消费，码会失去档位约束；跨钱包 / 订阅两个域还要补偿事务。直接开订阅是单事务、负债口径清晰（欠的是一份套餐，不是 N quota）。
- 如果诉求是「码有面额、用户在购买时自己选任意档位」，那本质就是方式 1，不需要新码型。

## 1 第一性原理：码在账上是什么

未兑换的码 = 一笔预付负债。由此得到五条不变量，后面的设计都由它们推出：

- **I1 生成即负债。** 一次生成 N 张码，要么全成要么全不成；返回的明文张数 = 库里的张数。
- **I2 核销是一次性状态迁移。** `enabled → used` 只能发生一次，不可逆；`used → enabled` 等于把已兑付负债重新变成负债（印钱），禁止。
- **I3 码即现金。** 明文只在生成响应与显式导出里出现；列表、审计、日志一律掩码；导出本身留痕。
- **I4 码承诺的是生成时刻的权益。** 套餐码绑定生成时的 `plan_snapshot`；之后改价、改额度、下架、删除计划都不改变已发出的码。
- **I5 核销与购买同口径。** 时长起算、限购、订阅快照字段、用户组变更全部复用现有购买路径，不为 CDK 另造一套订阅规则。

## 2 方式 1：余额码（复用现有）

### 2.1 现有链路（零改动）

`POST /api/user/topup`（`CriticalRateLimit` + per-user 锁 + 折叠错误）→ `model.Redeem`（行锁 + CAS + `creditTopUpQuota` + 日志）→ 余额增加。管理端生成走 `POST /api/redemption/`。

余额支付订阅：`model.PurchaseSubscriptionWithBalanceChecked` 扣 `ceil(price_amount × QuotaPerUnit)`（`QuotaPerUnit` 默认 500,000，前端 `balanceCost` 同公式），并按 `expected_price` 校验价格快照。

### 2.2 运营最易踩的口径

**余额码面额按「售价」换算，不是按「套餐内含月额度」**：

```
余额码 quota = ceil(price_amount × QuotaPerUnit)
例：Pro 售价 ¥160 → 160 × 500,000 = 80,000,000 quota
    （不是 total_amount 那个「月额度」）
```

### 2.3 建议补的体验（不动上游）

1. **管理端换算快捷**（P1，可放新管理页）：选套餐 → 自动给出 `quota = ceil(price × QuotaPerUnit)` 与「等值 ¥x」，提交仍走现有 `POST /api/redemption/`；避免把套餐月额度当成充值面额。
2. **购买弹窗内嵌「兑换码充值」**（P1，前端）：调用现有 `/api/user/topup`，成功后失效 `self` 查询刷新余额，余额够即可点「余额支付」。仍是两个事务：充值成功即到账，无资损；不把「兑换 + 购买」硬并成一个后端事务（`Redeem` 是上游独立事务 + 日志 + 缓存更新，硬并要改上游并做补偿，只省一次点击）。
3. **文案提示**：余额到账后也可被普通 API 消费用掉——这是余额码固有属性；要限定用途只能用方式 2。

## 3 方式 2：套餐兑换码（新）

### 3.1 新表 `subscription_redemptions`

| 列 | 类型 | 说明 |
|---|---|---|
| `id` | int PK | |
| `key` | varchar(64) unique | 归一化后的明文码（规范形式，见 §3.2） |
| `name` | varchar(64) | 批次标签，运营自填，默认「套餐标题-日期」 |
| `status` | tinyint | 复用 `common.RedemptionCodeStatus*`：1 enabled / 2 disabled / 3 used |
| `plan_id` | int index | 生成时绑定的套餐 |
| `plan_snapshot` | text | 生成时冻结的 `SubscriptionPlan` JSON（`EncodeSubscriptionPlanSnapshot`） |
| `created_by` | int | 生成的管理员 id |
| `created_time` | bigint | |
| `expired_time` | bigint | 码的兑换截止时间，0 = 不过期 |
| `redeemed_time` | bigint | |
| `redeemed_user_id` | int index | 兑换人 |
| `user_subscription_id` | int | 激活出的订阅 id（对账 / 追溯） |
| `order_trade_no` | varchar(64) | 激活时写入的已完成订单号 |
| `deleted_at` | timestamp | 软删 |

索引：`key` 唯一；`status`、`plan_id`、`redeemed_user_id`、`created_time`。

> 不放进现有 `redemptions` 表：那张表与 quota 强绑定（`Insert` 必校验 quota>0、`Update` 的 Select、导出、管理页都是 quota 语义），多态化要动上游钱路径上的文件；新表 + 新页面更安全，也方便带 `plan_snapshot` 这类订阅域字段。

### 3.2 码格式

- 格式：`TP-XXXXX-XXXXX-XXXXX-XXXXX`，Crockford base32（去掉 I/L/O/U），20 位 ≈ 100 bit 随机。
- 存储归一化形式（大写、去分隔符或保留固定分隔，二选一，实现时只保留一种）；输入时 trim、去空格/连字符、大小写不敏感。
- 前缀 `TP-` 让用户端可路由（见 §4），也不与现有 32 位 hex 余额码混淆。

### 3.3 生成（管理端）

`POST /api/apiduo/admin/coding/redemptions`：`{plan_id, count(1..500), name?, expired_time?}`。

- 校验：套餐存在、`CodingEnabled=true`、`ValidateCodingPlanConfig(plan)` 通过；`IsPaymentComplianceConfirmed()` 为真；`expired_time` 为 0 或未来。
- **快照**：生成事务内读当前计划并 `EncodeSubscriptionPlanSnapshot(plan)` 写入每张码；之后计划怎么改都不影响这批码（I4）。
- 单事务批量插入；唯一键冲突整批重试一次，仍失败整体回滚（不像旧 `AddRedemption` 逐条插入）。
- 响应一次性返回整批明文 keys；同时可导出。
- 审计 `coding_plan_redemption.create`：`plan_id, count, name, expired_time`，**不落明文**。

### 3.4 核销（用户端）

`POST /api/apiduo/coding-plan/redeem`（`UserAuth` + `CriticalRateLimit` + per-user 锁 + `DisableCache`），body `{"key":"..."}`。

事务内顺序：

1. 归一化 key；按 `key` 读取（MySQL/PG `FOR UPDATE`，SQLite 依赖条件更新 CAS）。
2. 校验 `status == enabled`；`expired_time == 0 || expired_time >= now`。
3. 解析 `plan_snapshot`（`Id = plan_id`，`NormalizeDefaults()`）。**不查当前计划、不要求计划仍 enabled**。
4. `lockForUpdate` 用户行（与 `CompleteSubscriptionOrder` 同序），`CreateUserSubscriptionFromPlanTx(tx, userId, snapshotPlan, "redemption")`——限购（`MaxPurchasePerUser`）、时长、Coding 快照字段、reset 全部复用；**失败则整体回滚，码保持未用**。
5. 条件更新 `UPDATE ... SET status=used, redeemed_time=?, redeemed_user_id=?, user_subscription_id=? WHERE id=? AND status=enabled`；`RowsAffected==0` → 回滚（并发只一人成功）。
6. 写一条已完成 `SubscriptionOrder`：`trade_no` 前缀 `SUBRED`，`status=success`，`payment_provider=redemption`、`payment_method=redemption`、`money=快照 price_amount`、`plan_snapshot` 同码快照、`provider_payload` 含 `redemption_id`。便于报表区分渠道，且与余额购买「按购买价记营收」口径一致。
7. 提交后：刷新用户组缓存（如快照 `UpgradeGroup` 非空，复用现有刷新）、写 `TOPUP` 日志（含套餐标题、码 id，不含明文）。

**幂等 / 重放**：查到码已 `used` 且 `redeemed_user_id == 当前用户` → 返回该码已激活的订阅（成功态），覆盖「已兑付但响应丢失后用户重试」；其他用户一律折叠失败。

**错误折叠**：用户端统一返回 `Redemption failed, please try again later`（同现有 `TopUp`），细分原因只进服务端日志；`RandomSleep` 保持与现有 `Redeem` 相近的时序特征。

### 3.5 交付语义

- **时长**：从核销时刻 `now` 起算，`calcPlanEndTime` 用快照时长（月/年/日/时/自定义）；码的 `expired_time` 只约束「最晚何时兑换」，不改变起算点。
- **限购**：完全复用 `CreateUserSubscriptionFromPlanTx`，与余额/在线购买同口径。生产 4 档 `max_purchase_per_user=1`，因此「已持有同套餐生效订阅」的用户兑换同套餐码会被拒且**不消耗码**；已有其他套餐的订阅时与购买一致（新订阅立即生效、旧订阅保留到期）。
- **计划改/下架/删**：码按快照照常兑换；同时给 `DeleteSubscriptionPlanIfUnreferenced` 加守卫——存在未核销（enabled/disabled 且未软删）的套餐码时禁止删除该计划（快照能交付只是兜底，运营上不该删）。
- **续期 / 叠加**：v1 不做特殊处理（见 §8 待拍板）。

### 3.6 不可逆与撤销

- `used` 是终态：禁止 `used → enabled`；`enabled ↔ disabled` 允许；过期是虚拟状态（可延期未兑码）。
- 误兑 / 用户退款：不复活码；走现有订阅取消动作，码表只读留痕；需要补偿就重发新码。
- 软删：未兑/禁用的码可软删；已兑码不提供删除入口（筛选隐藏即可），保留对账与审计。

### 3.7 安全与审计

- 列表只回掩码（前 4 + `****` + 后 4）；明文只出现在生成响应和导出响应。
- 导出必须审计（操作者、筛选条件、行数）；`billing:write` 权限。
- 防枚举爆破：100-bit 随机 + 必须登录 + `CriticalRateLimit` + per-user 锁 + 折叠错误 + `RandomSleep`；不提供「预检码是否存在」接口。
- 合规门槛：`IsPaymentComplianceConfirmed()` 未确认时生成、核销都拒绝（与现有兑换码一致）。
- 审计动作：`create / update / status_update / delete / export` 全部 `recordManageAudit`（只记掩码）；核销侧业务日志记 code id + 订阅 id，不记明文。

## 4 接口契约（拟）

| 用途 | 方法与路径 | 鉴权 / PAT scope |
|---|---|---|
| 用户核销（同时接受余额码，见下） | `POST /api/apiduo/coding-plan/redeem` | UserAuth，`wallet:write`；`CriticalRateLimit` |
| 余额码（沿用） | `POST /api/user/topup` | UserAuth，`wallet:write`；不改 |
| 管理端生成 | `POST /api/apiduo/admin/coding/redemptions` | AdminAuth，`billing:write` |
| 管理端列表 / 详情 | `GET /api/apiduo/admin/coding/redemptions`、`/:id` | AdminAuth，`billing:read` |
| 管理端改名称 / 延期 | `PUT /api/apiduo/admin/coding/redemptions/:id` | AdminAuth，`billing:write`（条件更新 `status <> used`，防与核销竞态） |
| 管理端停用 / 启用 | `PUT /api/apiduo/admin/coding/redemptions/:id/status` | AdminAuth，`billing:write` |
| 管理端软删 | `DELETE /api/apiduo/admin/coding/redemptions/:id` | AdminAuth，`billing:write`（仅未兑/停用） |
| 管理端导出明文 | `POST /api/apiduo/admin/coding/redemptions/export` | AdminAuth，`billing:write`（审计） |

用户核销响应（成功）：

```json
{ "success": true, "data": {
    "kind": "plan",
    "subscription": { "id": 123, "plan_id": 7, "plan_title": "Pro", "...": "..." }
} }
```

`kind=balance`（用户把余额码粘到了这个输入框）：走现有 `model.Redeem`，返回 `{ "kind": "balance", "quota": 19500000 }`。

路由规则：归一化后以 `TP-` 前缀走套餐码分支（即使失败也不回落，避免把「已用/过期」掩盖成无效码）；否则走余额码分支。钱包页现有输入框保持只认余额码（上游文件零改动）。

## 5 前端落点

- **用户侧**：`features/apiduo-coding-plan/console/` 增加「兑换码激活」入口与弹窗（输入 → 成功 toast + 展示套餐/到期时间 → `invalidateCodingPlanReaderQueries(queryClient)` + `getSelf`）；若用户还没有专用令牌，提示去控制台建 `sk-coding-*`。购买弹窗底部可放一行「已有兑换码？」链接。
- **管理侧**：新页面 `features/system-settings/site/coding-plan-redemptions-section.tsx`，按硬约束登记：
  - `site/section-registry.tsx` 注册；
  - `apiduo-marks/marks.ts` 的 `APIDUO_SETTINGS_SECTIONS` 加 id（如 `coding-plan-redemptions`）、`APIDUO_SETTINGS_SECTION_ICONS` 配图标；
  - 路由 `/system-settings/site/coding-plan-redemptions`，归「扩展」组。
  - 页面：列表（掩码码、名称、套餐、状态含过期虚拟态、生成人/时间、过期时间、兑换人/时间、关联订阅；按套餐/状态/关键字筛选）；生成弹窗（选套餐并预览快照摘要：价格/总额度/5h 与周窗/时长/并发/模型前缀，数量、名称、过期时间；生成后明示「仅展示这一次」+ 复制/下载 TXT）；操作（停用/启用、改名/延期、软删、导出确认框）。
- 文案进 `web/src/i18n/apiduo/*.json` 7 语种（含后端错误文案的 key）。

## 6 落点与合并面（实现时遵守）

| 内容 | 落点 | 备注 |
|---|---|---|
| 模型 + 生成/核销/查询 | 新文件 `model/apiduo_coding_plan_redemption.go` | 零上游改动 |
| 迁移 | `model/main.go` 已有 `// APIDUO:coding-plan:BEGIN/END` 块内加 `&SubscriptionRedemption{}` 一行 | |
| 删除计划守卫 | `model/apiduo_subscription_order.go`（自有） | 加未核销码计数 |
| 控制器（用户核销 + 管理端） | 新文件 `controller/apiduo_coding_plan_redemption.go` | 复用同包 `getTopUpLock`、`recordManageAudit` |
| 路由 | `router/apiduo_routes.go`（自有） | 用户路由走 `userRoute` 组，管理端走 `/apiduo/admin/coding` 组 |
| PAT scope | `middleware/access_token_routes.go` 的 `APIDUO:coding-plan` 块内加行 | 路由覆盖测试会强制 |
| 前端 | console 组件 + `system-settings/site/` 新页面 + registry/marks + `api.ts/types.ts` | |
| 上游文件 | `model/redemption.go`、`controller/redemption.go`、`controller/user.go`、钱包前端 | **不改** |

## 7 对抗审查

| # | 场景 | 后果 | 对策 |
|---|---|---|---|
| 1 | 两个请求同时兑同一码 | 双花（两份订阅） | 事务内行锁 + `status=enabled` 条件更新 CAS；并发只有一个成功，另一个回滚 |
| 2 | 扣码成功但响应丢失，用户重试 | 看到「已用」以为失败，重复买 | 同用户幂等返回已激活订阅；他人一律折叠失败 |
| 3 | 发码后管理员改价/改额度/下架/删计划 | 在途码交付错权益或不能兑 | 生成时冻结快照（I4）；删计划加未核销码守卫 |
| 4 | 限购（`max_purchase_per_user=1`）挡住兑换 | 码被白烧 | 先建订阅、后标 code used，同一事务；失败回滚码不消耗；错误文案明确「码未被使用」 |
| 5 | 爆破猜码 | 盗兑 | 100-bit 随机 + 登录 + 限流 + per-user 锁 + 折叠错误 + RandomSleep；无预检接口 |
| 6 | 运营把「套餐内含月额度」当余额码面额 | 发多/发少钱 | 管理端换算快捷 + 明示「余额码 = 售价 × 500,000」；文档口径 |
| 7 | 余额码被用户拿去消费 API 而非买套餐 | 运营目的落空 | 余额码固有属性；要锁定档位用套餐码 |
| 8 | 明文码泄露 / 审计外泄 | 直接资损 | 掩码、只两处出明文、导出审计、权限 `billing:write` |
| 9 | 改码（名称/延期）与核销并发 | 已用码被写回 enabled 或覆盖 redeemed 字段 | 更新带 `WHERE status <> used`；状态迁移单独 CAS 接口 |
| 10 | 过期码 / 畸形码 / 空码 | 误处理 | 归一化后校验长度字符集；过期虚拟状态；拒绝且不泄露原因 |
| 11 | 核销后用户组缓存未刷 | 用户组权益延迟 | 复用购买后的 `RefreshUserGroupCache` 路径；控制台查询失效 |
| 12 | 兼容旧余额码 | 用户粘贴 32 位 hex 到新入口 | `kind=balance` 回落 `model.Redeem`；`TP-` 前缀不回落 |

## 8 待拍板（推荐默认）

1. **快照时点**：生成时冻结（默认）。想升级旧码权益就作废旧码发新码。
2. **同用户重放**：幂等返回成功（默认）；他人一律折叠失败。
3. **已有同套餐活跃订阅时兑换**：拒绝且不消耗码（默认，与现行购买/限购一致）。若要支持「兑换即续期顺延」，属于订阅时长叠加语义，另立需求，不在本方案。
4. **过期码**：未兑码管理员可延期；过期后不可兑（默认）。
5. **已兑码**：不可停用/复活/删除；只读留痕（默认）。
6. **码格式**：`TP-` + 20 位 Crockford base32（默认）。
7. **顺序执行**：套餐码 v1 不做「先充余额再自动买」的一步合并；方式 1 保持两步，只在弹窗里给充值入口（P1）。
8. **管理页位置**：系统设置「扩展」组（硬约束默认）。

## 9 分期

- **P0**：方式 2 全套（表、迁移、模型、用户核销、管理端生成/列表/停用/延期/软删/导出、审计、删除守卫、前端控制台入口 + 管理页、测试）；方式 1 完全复用现有，无需改动。
- **P1**：购买弹窗内嵌兑换码充值入口；管理端「按套餐售价生成等值余额码」快捷；列表批量停用。
- **P2**（若拍板要做）：一键兑换+余额购买；续期/叠加时长型套餐码；批次维度统计。

## 10 验收清单

- `model`：批量生成单事务（失败整批回滚）；快照冻结（改计划后按旧权益交付）；并发核销只成功一次；同用户幂等、异用户折叠失败；限购拒绝且码不消耗；过期拒绝；used 不可复活；删计划被未兑码守卫拦截；计划已删仍可按快照兑换。
- `controller`：用户核销（plan / balance 回落 / 折叠错误 / compliance 门槛）；管理端鉴权与 PAT scope 覆盖；导出审计只记掩码；审计动作齐全。
- 前端：生成弹窗校验、列表状态、核销后查询失效与提示；i18n 断言。
- 端到端（本地全栈）：生成 → 用户兑换 → 订阅生效 → 建 `sk-coding-*` 令牌 → 请求成功；失败任务/窗口统计与余额购买一致。

## 11 附：能否复用现有 `redemptions` 表

结论：**技术上可以，但不是零成本；本方案仍推荐独立新表**。两条路的实测依据如下。

### 11.1 旧表的现状（代码事实）

`model/redemption.go` 是上游文件、零 APIDUO 标记，语义完全围绕 quota：

- 列：`key char(32) unique`、`status`、`name`、`quota int default 100`、`expired_time`、`redeemed_time`、`used_user_id`、`deleted_at`。
- `Redeem()` 只做三件事：CAS `enabled → used`、`creditTopUpQuota(quota)`、写 TOPUP 日志。没有「按类型分派」的概念。
- `Insert()` / `Update()` 都强制 `quota > 0`；更新映射 `Select` 含 `status`。
- `DeleteInvalidRedemptions()` 会软删所有「used / disabled / 过期」行；`UpdateRedemption(status_only)` 不校验方向，`used → enabled` 目前可行（对余额码是可以复活重兑的历史缺陷）。

### 11.2 如果复用，必须同时做的改动

加列（`AutoMigrate` 可加）：`kind varchar(16) default 'quota'`、`plan_id int default 0`、`plan_snapshot text`、`user_subscription_id int default 0`、`order_trade_no varchar(64) default ''`。套餐码的 `quota` 要写 0，但 `gorm:"default:100"` 在零值时会被 GORM 省略写成 100（需显式落 0，这也是复用旧表的一个坑）。

| # | 位置（均上游文件） | 不做的后果 |
|---|---|---|
| 1 | `model.Redeem` 或 `controller.TopUp` | 用户把套餐码粘到钱包输入框 → 旧路径把它标 `used` 并 +0 quota，**码被白烧且未激活** |
| 2 | `GetAllRedemptions` / `SearchRedemptions` 默认过滤 `kind='quota'` | 旧管理页把套餐码当余额码列出（quota 0），可编辑、可启停 |
| 3 | `DeleteInvalidRedemptions` 加 `kind='quota'` | 「清理无效码」软删已兑套餐码，审计行丢失 |
| 4 | `controller.UpdateRedemption` 拒改套餐码；并修 `used→enabled` | 按 id 直接调用可复活已用套餐码（= 再送一份订阅）；`used→enabled` 目前无方向校验 |
| 5 | `DeleteRedemption` / `BatchDeleteRedemptions` / `Update` 对套餐码收口 | 直接 API 删除/篡改套餐码 |
| 6 | 生成路径绕开 `Insert()`（套餐码 quota=0 过不了校验） | 无法写库 |

以上都在上游钱路径文件 `model/redemption.go` 与 `controller/redemption.go` 上，至少 6~8 个 APIDUO 标记块；每次合并上游都可能冲突并需重新审查。

### 11.3 复用省不下什么

- **管理页仍要新写**：套餐码生成要选套餐、预览冻结快照、编辑语义不同（只能改名/延期/启停），旧 drawer 是 quota 专用。旧页即使过滤后继续用，最终也是「一张表两个管理页」。
- **前端列表/类型仍要新写**：旧表返回结构与 `quota_dollars` 表单绑定，套餐字段（plan_id、订阅 id、到期）要另开。
- 真正能共用的只有：`common.RedemptionCodeStatus*` 常量、码格式/归一化规则、审计命名与前端导出代码风格——这些**不依赖同一张表**。

### 11.4 取舍

| | 复用旧表（+kind 判别列） | 独立新表 `subscription_redemptions` |
|---|---|---|
| 上游改动 | 2 个钱路径文件、6~8 标记块 | 0（仅 `model/main.go` 既有块加一行） |
| 旧配额逻辑误伤套餐码 | 需要 6 处守卫，漏一处即事故 | 结构上不可能 |
| schema 表达力 | 带无意义 `quota`（且有 default 100 坑） | `plan_id` / `plan_snapshot` / 订阅 id 干净表达 |
| 管理入口 | 一张表两个页面（旧页需过滤） | 两个页面（旧页不动） |
| 未来合并上游成本 | 每次都要重审这几处标记 | 零 |
| 心理负担 | 两类负债共用状态机，编码需始终记得分支 | 各自状态机独立 |

**推荐**：仍按本方案独立新表。若确实想要「一个页面看全部兑换码」，可在新表方案上做统一查询页（合并两张表返回）或后续把余额码迁入新表，而不是让旧 quota 路径去碰套餐码。
