# BFF 第 1 批 P0 资金与准入护栏修复报告（已合本地 main，未部署生产）

> 日期：2027-01-02
> BFF 仓库：`/Users/macstudio/Desktop/wb/apiduo-studio`（本地 `main`，无远端 remote）
> 基线：`2fcb457` → 本地 `main` 合并提交 `06165e9`（分支 `fix/p0-billing-and-capability-guards` 4 个提交，已合入并回收 worktree）
> **上线状态：已于 2027-01-02 02:05–02:09 随合并提交 `5b7944a` 滚动上线全部 11 个 BFF 站，线上验收全部通过。**

---

## 一、本次修复的原始 4 项 P0（13 站架构联合复核发现）

| 项 | 原缺陷 | 修复方案 | 回归测试 |
|---|---|---|---|
| 1. 视频成本护栏千倍低估 | `siteConfigStore.mjs` `videoQuotas`（单位秒）被误 `/1000`，59 元月卡真实最坏成本 ¥23.21 被算成 ¥0.023 | 去掉 `/1000`，直接 `秒数 × VIDEO_POOL_COGS_CAP_USD × USD_CNY`；汇率与积分面值统一引用 `pricing.mjs`（消除 7.2/7.3 漂移） | `P0-G1`（验证 `vid_s59` 预估成本 20–26 元、亏本价与 90% 折扣均被拦） |
| 2. `replace=true` 绕过亏本拦截 | `if (blockers.length && !forceOverride && !replace)` 放行整份导入亏本配置 | 去掉 `!replace` 豁免；新增 `overrideReason` 必填非空字符串（仅在有 blockers 或显式 `forceOverride` 时要求），`reset`（`patch:{}` 恢复默认）不误伤 | `P0-G2`、`P0-R3` |
| 3. 视频时长预扣/上游/结算三套口径 | 传 `duration=3`：预扣冻 3s、`buildBodyForModel` 回退生成 5s、结算按 `params_json` 3s 捕获 → 花 3s 钱拿 5s 片 | `pricing.mjs` 新增唯一真源 `normalizeVideoDuration` / `normalizeVideoResolution`；预扣、落库 `params_json`、每步 `effectiveParams`、发上游、结算 `declaredSec`、热配 `pointPerSecond` 换算、短交付积分补差比例全部统一 | `P0-G4`（HTTP 实测传 3s 归一为 5s，三处一致） |
| 4a. 模态白名单被 `prepareJob` 旁路 | `if (prepareJob) ... else if (allowedModalities)` 使有钩子的模块不查 `allowedModalities` | 在调用 `prepareJob` **之前**对入口 `modelInfo.modality` 独立强制检查 `allowedModalities` | `P0-G5`（注入带 `prepareJob` 的探针模块 HTTP 实证：白名单内正常 200、白名单外 403） |
| 4b. 网页扣订阅池绕过窗口 | 网页积分预扣按 FEFO 抽 `sub:` 订阅池积分而不记 5h/7d 窗口（违反 API 订阅池窗口契约；同时契约允许网页与 API 共享积分余额，不能粗暴禁止共享） | 新增 `server/subscriptionWindow.mjs`：`apiPlanEngine` 与网页共用同一份纯函数窗口计算；网页预扣对订阅池扣减**同步写入窗口占用与分钟桶**（走 `recordApiWindowRow`，遵守 short 行累加桶约定），选池顺序对齐 API（窗口有剩的订阅池 → 加量包 → 通用/赠送）；终态 `settleBatch` 按 `captured - amount` 纯内存差额一次性冲正窗口（命名空间 `jwh:`/`jwc:` 与 API `req_` 完全隔离）；非 API 站（无 `api_subscriptions`）行为 **100% 不变** | `P0-G6`（窗口记账、结算纠偏、超额拒绝、失败退款退窗、P2 门禁全绿）、`P0-G7`（非 API 站零副作用） |

## 二、Codex 对抗审查额外挖出并已修复的问题（3 轮闭环）

Codex 三轮独立对抗审查（原文见 `reviews/2027-01-02/p0-guards-codex-review-r*.md`）共提出 20 项问题，主调度逐条源码核实后全部闭环（未采纳的仅纯风格项，本批未报风格项）：

1. **跨版本回滚漏退窗口（Codex R1#1 / R2#1）**：若上线 N 版产生网页订阅池预扣后回滚到旧版（旧版 `settleBatch` 不会写 `jwc:`），窗口占用会永久滞留。修复：启动时以稳定 `rowid` 游标分页扫描全部已结算且 `alloc_json` 含 `winSubId` 的批次（无 `LIMIT` 饥饿），按 `sub_id` 部分索引核对窗口净额差值并幂等补齐（`backfillCrossVersionWindowCorrections`）。
   - 验证：`P0-R2-5` 用 `git archive 2fcb457`（固定未修复基线，非可移动 `main` 引用）真实导出旧版 `ledgerDb.mjs` 执行退款，前置断言窗口确滞留 300，再用新版打开自动归零且 P2 门禁全绿；并通过**变异测试**（临时禁用 backfill 验证测试失败）证明测试不假绿。
2. **负配额冲抵成本估算（R1#2）**：SKU 写 `videoQuotas: { basic: 250, adv: -100 }` 可把成本算成负数通过 ¥1 售价检查，而发放时跳过负数照样发 250 秒。修复：`validatePlanShape` 与 `patch.plans` 合并前双重校验非负有限数字、合法档位（`basic/adv/flag/*`）、合法单位键（拒绝把 `point`/`image_count`/`video_ms` 混进 `unitQuotas` 重复发放）。测试 `P0-R2-1`。
3. **新增 SKU、加赠、未来时间窗促销漏检（R1#3 / R2#3 / R2#4）**：`newPlans` 数组、`extraPoints`、`pointBonusPct`、`extraBonusPct` 及未来生效的折扣原先未纳入或探测不全（零长 `startsAt===endsAt` 漏检）。修复：`affectedCodes` 按真实前后值 diff 与重新可售状态 diff 收集，`worstCaseEffectivePlanForCode` 探测 `now` 及活动 `startsAt/sMs+1/eMs-1/eMs` 端点。同时**保持 `deepMerge` 未提及的促销键不误判为删除**（只改首购不会误触既有已批准补贴活动）。测试 `P0-R2-2`、`P0-R3`。
4. **同订阅多 grant 窗口重复加总导致少冻多报（R1#4）**：同一订阅池多笔 grant 各自按窗口剩余估算后相加，会「预检通过但实际少冻」。修复：新增纯内存 `simulateCreditAllocation`（共享 `simPlanned` 跟踪窗口占用），先模拟完整分配，总量不够直接整笔 402 回滚，够则严格按模拟结果冻结。测试 `P0-R2-3`。
5. **模型每秒积分价按默认分辨率过审后切高清亏损（R1#5）**：未锁定 `resolution` 的模型 `pointPerSecond` 护栏改为按 `videoSpec.resolutions` 中**最高每秒成本**校验；已锁定具体分辨率条目按自身分辨率校验（不误伤 768P 专属规格改价）。测试 `P0-R2-4`。
6. **结算写事务内 `SELECT` 扫 `request_id` 无索引全表（R1#6）**：改为直接基于 `alloc` 内存字段 `a.captured - a.amount` 算差额，结算路径零额外 `SELECT`。
7. **`overrideReason` 强转绕过与空白审计（R1#7 / R2#5 / R3#5）**：统一所有 `forceOverride=true` 路径（套餐/模型/配置回滚）必须传非空字符串理由，`trim()` 后同时用于校验和审计落库，杜绝数组强转、300 空格挤掉正文。
8. **补充发现 `call_deep` 成本未计入套餐估算**：补 `call_deep` 保守单次成本估算。

## 三、测试结果

| 测试集 | 结果 | 说明 |
|---|---|---|
| `npm run test:server` | **92/92 PASS**（基线 79 + 新增 13） | 含迁移 checksum 不变、`user_version=7` 不变、N-1 回滚兼容测试全过 |
| `npx vitest run` | **261/261 PASS**（28 个测试文件） | 前端零回归 |
| `npx tsc --noEmit` | **0 错误** | 类型检查全绿 |
| Codex 第 3 轮审查遗留测试假绿隐患 | 已修复并通过变异测试 | 固定基线 SHA + 前置自证旧版窗口滞留 300 |

## 四、对生产上线的影响评估与建议顺序

1. **数据库迁移**：本批零 DDL、零新迁移版本（`user_version=7` 与 `MIGRATIONS` 校验和完全未变），N-1 回滚测试通过。
2. **P2 7 天浸泡时钟**：窗口双写严格走 `recordApiWindowRow`（只在 `windowType='short'` 累加桶），实测 `evaluateP2Readiness` 全部 `allConsistent=true`。正常部署不重置 `cleanSince`（仍保持 2027-01-01 20:22–20:48 起算）。
3. **存量业务影响面**：
   - 正常合规套餐运营不受影响；运营若修改视频月卡价格/配额为亏本值、或走 `replace` 导入亏本配置，会被正常拦截（这是本次要恢复的安全保护）。
   - 视频站用户若输入非枚举时长（如手动构造请求传 `duration=3`），现在按归一后 5 秒扣费并生成 5 秒视频（前端下拉本就只给合法枚举，正常网页用户无感知）。
   - `search`/`translate` 网页用户若同时买了 API 订阅且用尽 5h 窗口，网页积分生成若走订阅池会受窗口限制，可自动接力加量包/通用积分；普通只用新手赠送/普通网页积分包的用户完全不受影响。
   - `forceOverride=true` 现在必须同时填写非空 `overrideReason`（规则本就要求，部分老脚本若只传 `forceOverride:true` 空理由会收到 `OVERRIDE_REASON_REQUIRED`，上线前提示运营）。

4. **建议上线方式（待用户批准后再执行）**：
   - 部署前备份 11 站 SQLite（VACUUM INTO）；
   - 统一替换 11 站 `dist/`（本批前端未改但保持产物一致）与 `server-dist/`，逐站 `build && up -d --no-deps`（当前尚未执行单容器合并，11 个独立容器仍在线）；
   - 部署后观察 5 分钟各站 `p2_soak_state_v1.cleanSince` 未重置、健康检查正常。
