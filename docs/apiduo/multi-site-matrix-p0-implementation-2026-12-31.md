# 独立站矩阵 + WorkBuddy 积分站 P0 落地与验证报告（2026-12-31）

## 1. 范围与分支

- **代码位置**：worktree `/Users/macstudio/WorkBuddy/apiduo-sites`，分支 `feat/site-matrix-workbuddy-credits`（基于 `81d487a9a`，即 `apiduo-v0.0.436` 之后的 `main` HEAD）。
- **本次未 push main、未触发发版、未动线上服务器**。
- **方案文档**：`docs/apiduo/multi-site-credits-architecture-2026-12-31.md`（主仓）。
- **原型 v2（已按原型落地前端）**：`design/workbuddy-credits-site-matrix-prototype-v2.html`（主仓）。

## 2. 五项拍板约束的代码落点

| 拍板项 | 实现落点 |
| --- | --- |
| ① 对外只称「本站积分」，不扣官方积分 | 落地页 FAQ、导入卡片、模型单价表说明均明确「自定义模型推理只消耗本站积分，不扣 WorkBuddy 官方模型积分」。 |
| ② 标尺 `Q = 1 积分 = 500,000 quota` | `unit.quota_per_unit` 默认 500,000；结算表达式系数 = `单价积分 * (Q / QuotaPerUnit)`，`quota = exprOut / 1e6 * QuotaPerUnit = 单价积分 * Q`，`Q` 在有历史/生效订阅后禁止修改（预检 `quota_per_credit_locked` 阻断）。 |
| ③ 模型积分价目表真实计价 | 购买时把模型积分单价冻结进 `user_subscriptions.coding_model_rates`；请求预扣前 `ApplySiteCreditBillingForRequest` 写入 `relayInfo.TieredBillingSnapshot`（`BillingMode=tiered_expr`, `GroupRatio=1.0`），预扣与终态 `TryTieredSettle` 共用同一快照。 |
| ④ 同库共享账号、按站隔离订阅、关闭钱包购买与回退 | `subscription_plans.site_key` + `user_subscriptions.site_key` 归属隔离；`FilterPublicPlansForHost`/`FilterUserSubscriptionsForHost` 按 Host 过滤；站点套餐 `allow_balance_pay=false`，下单与支付守卫禁止余额抵扣；`sk-coding-` 严格绑定订阅 ID。 |
| ⑤ 先升级线上 `0.0.416` 再开站 | 代码未上线；部署前须先完成线上 core-4 版本升级评估（避开 `0.0.426–0.0.429`，包含已知安全修复）与 `workbuddy.tokenduo.cn` 的 DNS / nginx `server_name` / TLS 证书配置。 |

## 3. 配置中心与通用矩阵设计

- **生态模板（`EcosystemAdapter`）**：`site_key`（站点唯一标识）+ `ecosystem`（workbuddy / doubao / qwen …）+ `template_key`（当前积分站模板为 `credits-v1`），门面仍复用 `surface=coding`。
- **版本化配置**：`apiduo_site_profiles`（`draft_doc` + `lock_revision` 乐观锁）与 `apiduo_site_profile_revisions`（不可变历史版本）。支持「保存草稿 → 预检 → 发布 → 回滚（生成新版本）」，发布/回滚与 `bumpSyncTopic(tx, "site_profiles")` 同事务，跨实例通过 `RegisterSyncTopic` 3 秒内热生效，无需改 env 重启。
- **Host → 门面/品牌解析**：`model/apiduo_site_resolver.go` 向 `common` 注册解析器，发布的站点 Host 自动获得 `coding` 门面、站名/Logo/主色、登录方式开关，`/api/status` 返回 `site_context` 并带 `Vary: Host` + `Cache-Control: no-store, private`。
- **管理入口**：后台一级路由 `/sites`（仅 RootAdmin 浏览器会话可写；全部 `/api/apiduo/admin/sites*` 在 PAT 规则中声明 `accessTokenSessionRule`）。
- **公开接口**：`/api/apiduo/site-context`（匿名读 Host 站点上下文）；`/api/apiduo/client-config/workbuddy`（`TokenAuth` + 必须是 `sk-coding` 令牌，返回 `base_url` 及带 `credits: "0.11x"` 标签的模型数组，供生成 `wb-models` 深链）。

## 4. 本轮验证中实际发现并修复的缺陷

1. **客户端 manifest 接口鉴权错误（E2E 实测抓获）**：`GET /api/apiduo/client-config/workbuddy` 原挂 `middleware.UserAuth()`，只认后台会话导致 `sk-coding` 请求 401；已改为 `middleware.TokenAuth()`（handler 强制校验 `CodingPlanSubscriptionContextKey`，非订阅 Key 返回 403），实测 `sk-coding` 200 返回正确 `credits` 标签。
2. **别名（`public_id`）查价兜底缺失**：`BuildSiteCreditBillingSnapshot` 原先只按 `TargetID` 查冻结积分价；补齐对 `AliasIDs` / 别名匹配查价，确保别名请求即使以原名计价也命中冻结积分单价，绝不回落目录价。
3. **落地页 Hook 无限重渲染与匿名 401 跳转**：zustand selector 每次返回新对象导致 React #185，改为原始引用 + `useMemo` 派生；购买弹窗改为仅在 `purchasePlan` 非空时挂载，避免匿名访问触发 `/api/user/topup/info` 401 踢到登录页。
4. **中文/繁中文案补齐**：补齐 109 个新 i18n 键在 7 个语言包的一致性与 `en` 的 `value=key` 规范，`zh`/`zh-TW` 全部完成中文翻译。

## 5. 真实扣费与边界 E2E 结果（进程 `:39921` + Redis `:36399` + Mock 上游 `:39999`）

环境配置：站点积分单价 `deepseek-v4.1-flash`（pin=2.2 / pout=8.8 / cr=0.04）、`kimi-k3`（pin=32.4 / pout=162 / cr=3.24）；Mock 上游每次返回 `prompt_tokens=10000`、`cached_tokens=2000`（未缓存输入 `p=8000`）、`completion_tokens=1000`。
抗干扰设置：故意把全局 `ModelRatio` 设为极高值（`deepseek-v4.1-flash=50`、`kimi-k3=99`），并把 `GroupRatio["coding"]` 设为 `9`。

| 测试项 | 预期 | 实测结果 |
| --- | --- | --- |
| `sk-coding-` 调 `deepseek-v4.1-flash` | `(2.2*0.008 + 8.8*0.001 + 0.04*0.002) * 500000 = 13,240` quota | **13,240**（订阅 `amount_used` 增量与日志 `quota` 均为 13,240，`billing_mode=tiered_expr`、`group_ratio=1`、`wallet_quota_deducted=0`） |
| `sk-coding-` 调 `kimi-k3` | `(32.4*0.008 + 162*0.001 + 3.24*0.002) * 500000 = 213,840` quota | **213,840**（一致） |
| 未授权模型 `claude-fable-5` | 上游到达前拒绝 | **HTTP 400**（strict model mapping 拦截），Mock 上游收到请求数增量 **0** |
| `GroupRatio(coding)=9` 下重试/重复请求 | 积分价不受分组倍率影响，仍为 13,240 | **13,240**（零泄漏） |
| 钱包余额不被扣减 | 用户钱包 `quota=0` 不扣款，无回退 | **`wallet_quota_deducted=0`，钱包 `quota=0`**（注：`users.used_quota` 是上游全口径生涯用量统计字段，会累加，不属于钱包扣款） |
| 修改换算常数 `Q`（500000 → 1000000）预检 | 因已有订阅而拒绝 | 预检失败，返回 `quota_per_credit_locked` |
| 发布新价目（`deepseek` pin 2.2 → 3.3）后，老订阅再调用 | 老订阅按购买时冻结价 2.2 计费（13,240） | **13,240**（快照冻结生效） |
| 老订阅调用别名 `ds-flash-alias` | 映射到 `deepseek-v4.1-flash` 并按冻结价计费 | HTTP 200，实扣 **13,240** |
| `GET /api/apiduo/client-config/workbuddy`（带 `sk-coding`） | 200 且返回倍率标签与站点 `base_url` | 200：`0.11x / 0.53x / 1.62x / 0.69x`，`base_url=https://workbuddy.localhost:39443/v1` |
| 主站 `localhost` vs `workbuddy.localhost` 套餐/订阅隔离 | 各自只见本站套餐与订阅 | 通过 |

## 6. 自动化回归与合并预算

- **后端**：`go test ./model/ ./service/ -run 'TestSiteProfile|TestSitePublish|TestSiteCredit|TestCodingPlanGate' -count=1` 通过（`TestCodingPlanGate*` 约 30s 全过）；`go test ./router/ -run TestAccessTokenRouteRules` 通过；`go test ./middleware/` 通过；MySQL 8.2 临时容器迁移幂等实测通过。
- **前端**：`bun -b check` 3,028 文件 0 类型错误；本次新增文件 `oxlint` 0 告警；`rsbuild build` 生产构建通过；`apiduo-locales.test.ts` 仅保留主仓基线已有的 3 个 `mcp.*` 失败（非本次引入）。
- **markercheck**：`files=495 / blocks=2451 / deleted=8960` 相对基线全部零增长，`unmarked=0`；`added=28509`（+35 行，全部在既有 APIDUO 块内），已逐文件写明理由记入 `.apiduo/merge-budget.txt` 并通过检查。

## 7. 上线前待办（需老板拍板后执行）

1. **合并与版本升级**：确认将 `feat/site-matrix-workbuddy-credits` 合入 `main`；线上 core-4 当前为 `0.0.416`，须先规划升级版本（避开 `0.0.426–0.0.429`），并注意 **0.0.382 起 ClickHouse `logs` 表需停写单实例迁移重建**（生产 37.3M 行估 6–10 分钟维护窗口，详见 `docs/apiduo/jieapi-upgrade-rehearsal-0.0.382-2026-12-22.md`）。
2. **生产基础设施**：在 core-4 配置 `workbuddy.tokenduo.cn` 的 DNS A 记录、独立 nginx `server_name workbuddy.tokenduo.cn`（建议申请 `*.tokenduo.cn` 通配符证书或单独 SAN 证书）与 `SESSION_COOKIE_SECURE=true`。
3. **后台建站与首发内容**：部署后在 `/sites` 新建 `site_key=workbuddy`、`host=workbuddy.tokenduo.cn`、模板 `credits-v1`，绑定正式积分套餐（人民币售价与积分额度梯度合理，预检会自动拦截单价倒挂），配置模型积分单价与 `public_id` 别名并发布。
4. **未覆盖项说明**：真实支付渠道回调购买全流程（支付宝/微信真实扣款）与多副本跨机同步在预发布/正式小额支付时做最终验收；本次未在线上做任何变更。
