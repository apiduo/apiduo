# 孤儿数据级联治理 + 套餐购买/一键导入直达上线报告（0.0.484，2027-01-01）

## 1. 改动范围与提交
- 提交：`d28f5ae78`（合并了并行会话的 `f76d3d6aa` `apiduo-v0.0.483`，自动发版 **`apiduo-v0.0.484`**，GitHub Actions run `53119463042` 全绿）。
- 合并预算零增长：`markercheck` 通过（所有后端改动均落在 apiduo 自有新文件，前端改动也全在 apiduo 自有文件内）。

### 第 1 项：删除订阅 / 硬删除用户时级联清理附属表（消除孤儿数据）
- 新增自有模型文件 `model/apiduo_site_cascade.go`（通过 GORM `BeforeDelete` 模型钩子实现，不改 `model/user.go` / `model/subscription.go` 上游文件）：
  - **`UserSubscription.BeforeDelete`**：硬删除 `user_subscriptions` 行时，用与主 DELETE 语句完全一致的 WHERE 条件 + 主键约束生成 `SELECT id` 子查询，同事务删除 `apiduo_site_subscription_pool_meta` 对应行；带防全表误删保护（无 WHERE 且无 PK 时直接跳过）。
  - **`User.BeforeDelete`**：仅对硬删除（`Unscoped`）生效，同事务删除 `apiduo_site_user_remind_prefs`；软删除保留偏好，避免恢复账号丢失设置。
  - **安全性**：积分池合并（merge）场景下被合并的旧行删除时，只会删旧行自己的 meta，目标池的 meta 完全不动（已单测验证）。
- **上线前存量孤儿清理**：已清理 `apiduo_site_subscription_pool_meta` 4 行孤儿（其中 1 行为本次排查前遗留，其余为并行会话测试遗留）、`apiduo_site_user_remind_prefs` 5 行孤儿，当前两张表孤儿计数均为 **0**。
- **补充说明（排查确认的产品护栏）**：
  - 生产上 Coding Plan 订阅本身受上游 `guardCodingSubscription` 保护，硬删接口返回「Coding Plan subscriptions cannot be deleted. Cancel the subscription instead」（包体 `success:false`）；
  - 合并积分池另受 `SitePoolAdminWriteGuard` 保护（HTTP 409 `SITE_POOL_DELETE_PROTECTED`）；
  - 因此订阅硬删路径在当前线上已被双重护栏拦住，新增级联钩子作为底层数据兜底（覆盖池合并、内部调用等删除入口）；硬删用户的 `HardDeleteUserById` → `tx.Unscoped().Delete(user)` 会触发 `User.BeforeDelete` 级联清除提醒偏好。

### 第 2 项：Token Plan 落地页套餐卡直达购买弹窗
- `web/src/features/apiduo-coding-plan/lib/surface.ts` 新增 `planCheckoutHref(ctaHref, planId)`：
  - 已登录生成 `<consolePath>?plan=<id>`；
  - 未登录生成 `/sign-in?redirect=<urlencoded consolePath?plan=id>`（登录回跳不丢档位）。
- `coding-plan-landing.tsx`：个人套餐卡（含首月促销卡）与 Team 共享包卡片的「立即订阅」均使用 `planCheckoutHref`（Hero/底部通用按钮保持原逻辑不变）。
- `coding-plan-console.tsx`：支持 `?plan=<id>`，目录加载完成后自动定位对应 `CodingPlanPublicView` 并打开 `CodingPlanPurchaseDialog`，同时从 URL 中移除 `plan` 参数（防止刷新或重渲染重复弹窗）。

### 第 3 项：积分站「一键导入 WorkBuddy」直达导入卡片（安全不静默建 Key）
- `credits-site-landing.tsx`：Quick Start 区域的「一键导入 WorkBuddy」链接改为 `?import=workbuddy`（未登录同样拼到 `redirect` 回跳地址）。
- `coding-plan-console.tsx`：检测 `import=workbuddy` 时，平滑滚动到一键导入卡片并用品牌色边框高亮 3.2 秒，然后从 URL 清理 `import` 参数。
- **安全红线（已在代码注释和测试中锁死）**：URL 参数**绝不自动调用 `handleImport()`**。因为 `handleImport` 会创建新的 `sk-coding` 专属 Key 并写明文到深链，静默执行会导致刷新页面重复建 Key，或第三方恶意链接在用户未察觉时替其建 Key。必须由用户点击卡片上的「导入到 WorkBuddy」按钮显式确认。

## 2. 本地与线上验证
- 本地：
  - Go 级联单测 `model/apiduo_site_cascade_test.go`（覆盖主键删、Where 条件删、事务内删、池合并保留目标 meta、软删用户保留 pref、硬删用户级联清 pref、无 Where 保护）全部 PASS；`go test ./model/ -run "Subscription|Pool|User.*Delete"` 全 PASS，`go vet` 通过。
  - 前端 `bun check -b` 0 错误；`src/features/apiduo-coding-plan/` 全目录 34 个测试文件 456 用例全部通过（新增 `cta-deeplink.test.tsx` 5 用例）。
- 线上部署：`ai-prod` `/opt/apiduo-cn/.env` 更新 `APIDUO_IMAGE_TAG=0.0.484`，`deploy-apiduo-cn.sh 0.0.484`（内部 `up -d --no-deps apiduo-cn`），容器 healthy，`preflight.sh` `OK=43 WARN=1 FAIL=0`（WARN 已核实为外部未鉴权 403/429 请求不计费）。
- 线上真实 E2E：
  1. 存量孤儿 6 行清理后为 0（最终复核 meta=0、prefs=0）；
  2. 合并积分池硬删仍被 409 `SITE_POOL_DELETE_PROTECTED` 正确拦截（护栏未回归）；普通订阅硬删被上游 Coding Plan 护栏按预期拒绝；
  3. 落地页点击 Lite 套餐卡「立即订阅」→ URL `/sign-in?redirect=%2Fconsole%3Fplan%3D4` → 输入账号密码登录 → 回跳 `/console?plan=4` → **自动弹出 Lite 套餐购买弹窗**（含价格 ¥9.9、支付宝/微信支付选项）→ URL 清理 `plan` 参数 → 关闭后不再自动弹出；
  4. 积分站首页点「一键导入 WorkBuddy」→ 直达 `/console` 并高亮导入卡片、URL 清理参数，**数据库中 `auto_created_tokens=0`（未静默建 Key）**；手动点击卡片导入按钮后才创建恰好 1 个专属 Key（HTTP 200）；
  5. 管理员 API 发放月付池 → 用户创建 `sk-coding` Key → 调用健康模型 `glm-5.3-flash` 推理 **HTTP 200**、月付池实际扣减 `pool_used_delta=24`（注：`deepseek-v4.1-flash` 测试时上游渠道 `loomy` 瞬时 `no route to host` 且备选渠道 #68 报无权限导致 502，网关已自动退款预扣积分，退款链路正常）；
  6. 全程浏览器无未捕获 JS 异常；测试结束后测试用户、会话、订阅、Key、偏好及 ClickHouse 测试日志全部清零（残留 0）。
