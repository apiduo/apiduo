# oxlint 1.72 → 1.93 自有文件 51 项治理排期（2026-12-25）

> 背景：2026-12-24 合并上游 rc.53 时 `oxlint` 由 `^1.72.0` 升到 `^1.93.0`（React Compiler 规则集随之上线），
> 自有文件出现 51 个「文件×规则」项（66 条诊断）；同时上游文件新增 143 项（358 条诊断）。
> `web/scripts/check-lint.mjs` 对自有文件零容忍，因此 `bun run lint` 变红。
> 范围：只治理自有文件的 51 项；上游 143 项在 WP6 收尾处理（见 §6）。

## 1. 口径

- `check-lint` 报的 **51** = 去重后的 `文件|规则` 键数；底层诊断 **66** 条；涉及 **44** 个文件。
- 全部 44 个文件都不在 `.apiduo/sync-base` 里（自有文件），修复不进合并面预算，`markercheck` 不受影响。
- 统计基线：`git HEAD 2b857eb3b`，工作区并行会话仅改了 `pricing/*` + i18n 文件，与本 44 个文件无重叠。

### 1.1 规则分布

| 规则 | 键数（check-lint 口径） | 诊断数 | 修复性质 | 风险 |
| --- | ---: | ---: | --- | --- |
| `react(set-state-in-effect)` | 19 | 21 | 状态模型重构 / 派生 / 惰性初始化 | 中 |
| `react(purity)` | 12 | 15 | `Date.now()` / `new Date()` 渲染期取值 | 低-中 |
| `react(refs)` | 7 | 15 | latest-ref 渲染期赋值、`ref.current` 读 | 高（playground） |
| `react(incompatible-library)` | 3 | 3 | `form.watch` → `useWatch`；测试 `useReactTable` 夹具 | 低 |
| `react(static-components)` | 3 | 4 | 渲染期「取组件再渲染」改为返回元素的 helper | 低 |
| `react(preserve-manual-memoization)` | 2 | 3 | `useCallback`/`useMemo` 依赖或 `t` 不稳定 | 低 |
| `unicorn(prefer-string-replace-all)` | 2 | 2 | 机械替换 | 极低 |
| `react(immutability)` | 2 | 2 | 渲染期改写 memo/累加变量 | 低 |
| `react(globals)` | 1 | 1 | 模块级 `let` 在 `useMemo` 内改写 | 低 |
| **合计** | **51** | **66** | | |

### 1.2 修复模式（已用探针文件在本仓 oxlint 1.93 实测）

| 模式 | 结论 |
| --- | --- |
| `const [now] = useState(() => Date.now())` | **通过**（purity） |
| 模块级常量 `const YEAR = new Date().getFullYear()` | **通过**（purity） |
| `useMemo(() => Date.now() + x, [x])` | **仍报 purity**，不可用 |
| `useSyncExternalStore(subscribe, () => Date.now())` 时钟 hook | **通过**（purity），新文件不进合并面 |
| `useEffect(() => { ref.current = value })` | **通过**（refs） |
| 渲染期 `ref.current = value` | **仍报 refs** |
| 渲染期依据上一份 props 调 `setState`（previous-value 模式） | **通过**（set-state-in-effect） |
| `useState` 惰性初始化读 `window.location` / `sessionStorage` | **通过**（set-state-in-effect） |

### 1.3 纪律

- 不改可见行为、不改文案/CSS、不动上游文件。
- 默认不加 `eslint-disable`/`oxlint-disable`；确属库不兼容的误报（预计只有 `useReactTable` 测试夹具、`field.ref` 透传）才允许，逐条写明理由并记入 §7 豁免清单（上限 3 处，需复核）。
- 每个 WP 独立 commit，互不混合；验证门禁见 §4。
- 新建共享工具放新文件（如 `web/src/lib/use-now.ts`），自有新文件不进合并面预算。

## 2. 排期总览

日期按 2026-12-25（周五）起排，可按并行发版顺延；每 WP 预计工作量含自测与复核。

| WP | 日期 / 时段 | 范围 | 键数 | 诊断数 | 风险 | 工作量 | `check-lint` 后 owned 项 |
| --- | --- | --- | ---: | ---: | --- | --- | ---: |
| WP1 | 12-25 14:00–15:00 | 机械修复（8 文件） | 8 | 8 | 极低 | 1 h | 51 → 43 |
| WP2 | 12-25 15:00–18:00 | 系统设置 + 杂项（12 文件） | 12 | 13 | 中低 | 3 h | 43 → 31 |
| WP3 | 12-26 10:00–16:00 | Token Plan 控制台 + 登录（10 文件） | 11 | 13 | 中 | 5 h | 31 → 20 |
| WP4 | 12-27 10:00–15:00 | 运维 / 增长 / 仪表盘（6 文件） | 9 | 13 | 中 | 4 h | 20 → 11 |
| WP5 | 12-28 10:00–17:00 | Playground + 外观（8 文件） | 11 | 19 | 高 | 6 h | 11 → 0 |
| WP6 | 12-29 10:00–12:00 | 收尾：上游 143 项基线 + 全量门禁 + 发布文档 | — | — | 低 | 2 h | `lint: ok` |

**合并与发布节奏**：每个 WP 一个 commit；每天收尾（不晚于 17:30）把当天 WP 合入 main 触发一次自动发版并部署三站（纯前端、无 schema；部署前确认无并行会话正在滚动发版，参考 12-25 的协调方式）。若只想减少发版次数，可本地连续提交、次日一次 push，但跨天未验证的改动不要混在一个 commit 里。

## 3. 各 WP 明细

### WP1 — 机械修复（8 键 / 8 诊断，低风险）

| 文件:行 | 规则 | 修法 |
| --- | --- | --- |
| `apiduo-coding-plan/lib/workbuddy-deeplink.ts:270` | `unicorn(prefer-string-replace-all)` | `template.replaceAll(TEMPLATE_VARIABLE_PATTERN, fn)`（原正则带 `g`，语义不变；回调参数顺序保持 `(match, name)`） |
| `usage-logs/lib/conversation.ts:97` | `unicorn(prefer-string-replace-all)` | `value.replaceAll(BASE64_RUN, fn)`（`BASE64_RUN` 原带 `g`） |
| `apiduo-coding-plan/console/coding-plan-usage-chart.tsx:70` | `react(immutability)` | `let sum` + `map` 闭包累加改为纯函数 `reduce` 生成累计数组（`totals` 语义不变） |
| `apiduo-mcp/components/token-picker.tsx:58` | `react(globals)` | 模块级 `let nudgeShown` 在 `useMemo` 内改写 → 模块函数 `consumeNudge()` + `useState(() => consumeNudge())`（保持「首次挂载提示一次、切换客户端不重播」） |
| `mcp/profiles-panel.tsx:325` | `react(immutability)` | `useMemo` 返回的 `reportedRef` 在渲染期赋值 → 真正 `useRef` + `useEffect` 触发 `onActiveModelChange`（或渲染期 previous-value 模式） |
| `apiduo-coding-plan/console/coding-plan-seat-dialog.tsx:91` | `react(incompatible-library)` | `form.watch('budget_mode')` → `useWatch({ control: form.control, name: 'budget_mode' })` |
| `usage-logs/components/__tests__/ip-filter.test.tsx:44` | `react(incompatible-library)` | 测试夹具 `useReactTable`：优先去掉夹具直接渲染被测组件；确实必须保留则文件级豁免并记入 §7 |
| `usage-logs/components/__tests__/tiered-lazy-summary.test.tsx:85` | `react(incompatible-library)` | 同上 |

**验证**：`bun x vitest run src/features/apiduo-coding-plan src/features/usage-logs src/features/mcp src/features/apiduo-mcp/__tests__`（按实际存在的测试文件取交集）+ `node scripts/check-lint.mjs`（owned 51→43）+ `oxfmt --check` 改动文件。

### WP2 — 系统设置 + 杂项（12 键 / 13 诊断，中低风险）

| 文件:行 | 规则 | 修法要点 |
| --- | --- | --- |
| `system-settings/integrations/appearance-settings-section.tsx:327` | `set-state-in-effect` | 表单初值/同步：惰性初始化或渲染期 previous-value；不要用 `queueMicrotask` 规避 |
| `system-settings/integrations/artifact-storage-settings-section.tsx:165` | `set-state-in-effect` | 同上；注意刚做过 config 切片热更新修复（`fe501d9dd`），不改热更新语义 |
| `system-settings/site/observability-section.tsx:548` | `preserve-manual-memoization` | `bodyModeLabel` 的 `useMemo` 依赖含 i18next `t` 无法被编译器保留：降级为直接计算的纯函数 `formatBodyModeLabel(status, t)`（计算量可忽略） |
| `system-settings/site/plaza-scenes-editor.tsx:498` | `static-components` | `const Icon = resolveSceneIcon(value); <Icon/>` → helper 改为返回元素（或模块级映射取元素），IconPicker 两个调用点同步 |
| `system-settings/site/use-plaza-scenes-draft.ts:51,53` | `refs`（1 键 2 诊断） | 两处 latest-ref 渲染期赋值移到 effect/layout effect（放在读取它的同步 effect 之前或合并），或换为渲染期 previous-value 调整；保持「有未保存改动不覆盖」行为 |
| `billing/index.tsx:117` | `set-state-in-effect` | 先读代码归类：派生 / 惰性初始化 / 事件驱动 |
| `channels/components/dialogs/advanced-async-editor-dialog.tsx:95` | `set-state-in-effect` | 弹窗开合状态同步：拆内层 `key` 重置或 previous-value |
| `channels/components/min-active-keys-field.tsx:82` | `refs` | 诊断指向 `ref={field.ref}`（react-hook-form 透传）：先试 `const { ref } = field` 解构；仍报则局部豁免并说明是库 ref 透传，记入 §7 |
| `nav-apps/admin/nav-apps-section.tsx:294` | `set-state-in-effect` | 同 WP2 状态归类 |
| `nav-apps/iframe-view.tsx:160` | `static-components` | `const Icon = navAppIcon(...); <Icon/>` → helper 返回元素 |
| `apiduo-mcp/index.tsx:88` | `set-state-in-effect` | 同 WP2 状态归类 |
| `usage-logs/components/apiduo-trace-cell.tsx:259` | `set-state-in-effect` | 同 WP2 状态归类；有 `ip-filter`/`tiered-lazy-summary` 测试可回归 |

**验证**：`bun x vitest run src/features/system-settings src/features/usage-logs src/features/channels src/features/nav-apps src/features/billing src/features/apiduo-mcp`（取存在的测试）+ `check-lint`（43→31）+ `bun check -b` + `oxfmt --check`。涉及设置页的改动在本地预览抽查外观/产物存储/可观测性三个 section 的初值与保存按钮状态。

### WP3 — Token Plan 控制台 + 登录（11 键 / 13 诊断，中风险）

| 文件:行 | 规则 | 修法要点 |
| --- | --- | --- |
| `apiduo-coding-plan/console/coding-plan-console.tsx:142` | `set-state-in-effect` | 挂载时读 `?pay=`：`useState(() => params.get('pay'))` 惰性初始化；effect 只做 `history.replaceState` 清理（无同步 setState） |
| `apiduo-coding-plan/console/coding-plan-invite-card.tsx:66,155` | `set-state-in-effect` + `purity` | `sessionStorage` 判断移到 `useState(() => ...)` 惰性初始化；`Date.now()` 改 `useState(() => Date.now() / 1000)` 快照或共享 `useNow` |
| `apiduo-coding-plan/console/coding-plan-plans.tsx:279,406` | `static-components`（1 键 2 诊断） | `planCtaIcon(relation, limitReached)` 现在返回组件再 `<CtaIcon/>`：改为返回 JSX 元素的 `renderCtaIcon(...)`，两个套餐卡片同步；`TierIcon` 来自模块映射不报，勿动 |
| `apiduo-coding-plan/console/coding-plan-purchase-dialog.tsx:159,166` | `set-state-in-effect`（1 键 2 诊断） | `quote.isError` → `couponChoice='failed'` 改为渲染期派生 `effectiveChoice`；`[open, planId]` 重置一组 state 改为内层 `key={...}` 重挂载或 previous-value 模式（保留 `requestSeqRef` 防迟到响应的逻辑） |
| `apiduo-coding-plan/console/coding-plan-tokens-card.tsx:688` | `purity` | token 过期判断 `Date.now()`：用共享 `useNow(60_000)` 或挂载快照；新文件不进合并面 |
| `apiduo-coding-plan/console/coding-plan-usage-page.tsx:126` | `purity` | 同上，时间/日期派生改用快照或 hook |
| `apiduo-coding-plan/console/coding-plan-usage-panel.tsx:422` | `purity` | 同上 |
| `apiduo-coding-plan/lib/invite-capture.ts:39` | `set-state-in-effect` | `setCapturing(false)` 由 URL 判断改为初始值 `useState(() => has invite)`；effect 只处理 `captured` ref 清理 URL 与异步捕获 |
| `apiduo-coding-plan/standalone/coding-shell.tsx:184` | `purity` | 年份等常量提模块级（`new Date().getFullYear()` 只在 import 求值一次） |
| `apiduo-login/index.tsx:852` | `purity` | 页脚 `© {new Date().getFullYear()}` → 模块级常量 |

**共享件**：WP3 新建 `web/src/lib/use-now.ts`（`useSyncExternalStore` 或 `useState` 定时快照，含 `useNow(intervalMs?)`；纯客户端）供 WP3/WP4 复用；先写最小单测（若引入 hook）。若不想新增 hook，就统一用 `useState(() => Date.now())` 挂载快照（对过期/相对时间展示足够）。

**验证**：`bun x vitest run src/features/apiduo-coding-plan src/features/apiduo-login`（含 console / admin 既有测试）+ `check-lint`（31→20）+ `bun check -b`。本地预览 `coding-plan` 控制台（控制台、邀请返利、购买弹窗切换套餐/优惠券、令牌卡、用量页）与登录页。

### WP4 — 运维 / 增长 / 仪表盘（9 键 / 13 诊断，中风险）

| 文件:行 | 规则 | 修法要点 |
| --- | --- | --- |
| `dashboard/components/overview/announcement-timeline.tsx:52` | `purity` | `Date.now()` 改 `useNow()` 或挂载快照；阶段到达判断逻辑不变 |
| `dashboard/components/overview/balance-runway-card.tsx:69,72` | `purity`（1 键 2 诊断） | 两处 `Date.now()` 合成一个快照变量（`useNow`），不改变余额跑道公式 |
| `growth/components/retention/retention-board.tsx:91,154` | `purity` + `set-state-in-effect` | 时间快照 + 状态归类（若为 props → filter 同步，改派生或 previous-value） |
| `growth/index.tsx:498,1154,527` | `set-state-in-effect`（2 诊断）+ `purity` | 三处逐个归类；`stale` 的 `Date.now()` 用快照/`useNow`，注意与 `data_fresh_at` 比较语义 |
| `ops/components/capacity/capacity-planner.tsx:109,114` | `purity`（1 键 2 诊断） | `useMemo(() => { end = Date.now()... }, [])` 改为 `useState(() => ({...}))` 惰性初始化（已验证可过），`tzOffset` 同理；不改变时间窗算法 |
| `ops/index.tsx:110,165,958` | `purity`（2 诊断）+ `set-state-in-effect` | `to = Date.now()/1000` 与 958 处时间同样改快照/`useState` 惰性；165 处状态同步归类 |

**验证**：`bun x vitest run src/features/ops src/features/growth src/features/dashboard`（取存在的测试）+ `check-lint`（20→11）+ `bun check -b`。本地预览 `/ops`、`/growth`、控制台总览：时间窗默认值、刷新后数据不变、无无限渲染。

### WP5 — Playground + 外观（11 键 / 19 诊断，高风险，放在最后）

| 文件:行 | 规则 | 修法要点 |
| --- | --- | --- |
| `apiduo-playground/v2/composer.tsx:349,360` | `preserve-manual-memoization`（1 键 2 诊断） | `fillFrames`/`attachFiles` 的 `useCallback` 依赖里读 `refs.length` 等，React Compiler 无法保留：改为函数式/稳定引用（如 `refsRef` 或 `setRefs` 函数式更新里裁剪），不改变附件上限与首尾帧槽位规则 |
| `apiduo-playground/v2/composer.tsx:913,1031,1104,1147,1188,1217,1249` | `refs`（1 键 7 诊断） | 7 处 `boundary={surfaceRef.current}`：把边界元素改为 `useState<HTMLDivElement \| null>(null)` + callback ref 存 state，popover 传 `boundary={surface}`；确认 `FluidPopover` 接受 `null` 时布局一致 |
| `apiduo-playground/v2/composer.tsx:366` | `set-state-in-effect` | `freshId` 跟随 `refs` 末项：改为渲染期派生或用 previous-value 模式（保持入场动画只对最新一片播放） |
| `apiduo-playground/chat/chat-workspace.tsx:160,162` | `refs`（1 键 2 诊断） | `imagesByKeyRef.current`/`liveRefs.current` 渲染期赋值移到 effect；确认异步发送/气泡渲染读到的始终是最新值 |
| `apiduo-playground/components/stream-progress.tsx:64` | `set-state-in-effect` | 先归类：若为 prop → 显示值同步，改派生 |
| `apiduo-playground/v2/image-stage.tsx:213,410` | `refs` + `set-state-in-effect` | `liveRefs.current = refs` 移 effect（清理 effect 读取顺序要保证在赋值之后）；410 状态同步归类 |
| `apiduo-playground/v2/popover.tsx:128` | `set-state-in-effect` | 归类（弹窗定位/焦点初始值 → 惰性初始化或派生） |
| `apiduo-playground/video/video-workspace.tsx:265` | `refs` | `framesRef.current = frames` 渲染期赋值 → effect；`setFrame` 仍在事件回调内读 ref |
| `apiduo-appearance/components/apiduo-particles.tsx:57` | `refs` | `particlesRef.current = particles` → effect（画布动画在 effect 内读，安全） |
| `apiduo-appearance/provider.tsx:157` | `set-state-in-effect` | `setActiveHoliday(publish(appearance))`：若 `publish` 无外部副作用改 `useMemo` 派生；有 DOM/标题副作用则保留 effect，但把派生值合成渲染期（需读实现确认） |

**验证**：`bun x vitest run src/features/apiduo-playground src/features/apiduo-appearance src/features/pricing/__tests__` + `check-lint`（11→0）+ `bun check -b` + `bun run build`。浏览器冒烟（本地预览或 0.0.x 预览环境）：`/playground` 图像/视频/对话三态——上传参考图、首尾帧槽位、模型/比例 popover 开关与定位、消息发送与流式进度、切模型换容量裁剪、卸载 object URL 回收；外观特效（节日/入场动画）开关。**该 WP 不合入前不做其他 frontend 发布**。

## 4. 每 WP 验证门禁（全部通过才 commit）

```bash
cd web
export PATH="$HOME/.bun/bin:$HOME/.local/bin:$PATH"
node scripts/check-lint.mjs                 # owned 项按排期递减；不新增其他键
bun x oxfmt -c .oxfmtrc.json --check <改动文件>
bun check -b                                # 2,976 文件 0 错
bun x vitest run <本 WP 相关测试目录>          # 既有测试全绿
git diff --check && git status --short
```

- 如触及 `bun run build` 产物（WP5 必跑，其余可抽）：`bun run build` 0 错。
- 不在 51 项里的新诊断（例如重构引入的新规则命中）必须当场修掉，不允许「以新换旧」。
- 复核方式：每 WP 提交后由主调度（或第二轮独立审查）用 `git diff` 逐文件核对「不改行为」，重点看 `set-state-in-effect` 与 `refs` 两类。

## 5. WP6 — 收尾（12-29，2 h）

1. `node scripts/check-lint.mjs` 确认 `owned 0`。
2. 处理上游 143 项：它们全部在 `.apiduo/sync-base` 存在的上游文件里（358 条诊断，主要来自 rc.53 合并 + oxlint 1.93 新规则：`set-state-in-effect` 75、`no-import-type-side-effects` 50、`incompatible-library` 40 等）。**不属于本次自有治理范围**；`check-lint --update` 当前因 owned 非 0 会拒绝，清零后执行：
   ```bash
   node scripts/check-lint.mjs --update   # 将上游现状写入 lint-baseline.json（legacy upstream 基线）
   bun run lint                           # 期望：lint: ok (owned 0, legacy upstream ...)
   ```
   提交信息注明「oxlint 1.72→1.93 基线收敛：上游 rc.53 新增 143 项纳入 legacy 基线（非我方改动）」；如评审认为部分上游项应修，另开任务，不在本次混做。
3. 全量：`bun check -b`、`bun x vitest run`（前端全量，若时间允许）、`bun run build`、`markercheck`（应仍为 `475/2374/27138/8761`，本次只动自有文件）。
4. 更新本文件状态列，写上线/变更记录（预计随 12-29 当日 release 发出；纯前端，无 schema，三站滚动照常）。

## 6. 风险与回滚

- **最大风险点**：WP5 `composer.tsx`（10 条诊断 / 1 文件，refs + memo + 状态三类交织）、`chat-workspace.tsx` 的 latest-ref、`apiduo-particles.tsx` 画布引用。缓解：单独 WP、逐文件提交、浏览器冒烟、必要时拆成 3 个 commit（composer / chat+media / appearance）。
- **次风险**：WP3 `purchase-dialog` 的迟到响应保护（`requestSeqRef`）与优惠券状态派生，改错会出现「切套餐后旧二维码/旧错误状态」；改后按既有 console 测试 + 手工切套餐/关弹窗回归。
- 回滚：每 WP 独立 commit，出问题 `git revert <sha>` 即可（纯前端）。已部署版本回退到上一 tag。
- 若某条属于库误报且不值得改：只允许局部 `// oxlint-disable-next-line <rule>` + 同行/上行理由，并经复核；登记在此：
  - （待填）`min-active-keys-field.tsx` `field.ref` 若确认误报
  - （待填）`ip-filter.test.tsx` / `tiered-lazy-summary.test.tsx` 若保留 `useReactTable` 夹具

## 7. 文件清单（44 文件，按 WP）

<details>
<summary>展开：44 个文件 × 规则 × WP</summary>

| WP | 文件 | 规则（诊断数） |
| --- | --- | --- |
| WP1 | `src/features/apiduo-coding-plan/lib/workbuddy-deeplink.ts` | `unicorn(prefer-string-replace-all)` 1 |
| WP1 | `src/features/apiduo-coding-plan/console/coding-plan-usage-chart.tsx` | `react(immutability)` 1 |
| WP1 | `src/features/apiduo-coding-plan/console/coding-plan-seat-dialog.tsx` | `react(incompatible-library)` 1 |
| WP1 | `src/features/apiduo-mcp/components/token-picker.tsx` | `react(globals)` 1 |
| WP1 | `src/features/mcp/profiles-panel.tsx` | `react(immutability)` 1 |
| WP1 | `src/features/usage-logs/lib/conversation.ts` | `unicorn(prefer-string-replace-all)` 1 |
| WP1 | `src/features/usage-logs/components/__tests__/ip-filter.test.tsx` | `react(incompatible-library)` 1 |
| WP1 | `src/features/usage-logs/components/__tests__/tiered-lazy-summary.test.tsx` | `react(incompatible-library)` 1 |
| WP2 | `src/features/system-settings/integrations/appearance-settings-section.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/system-settings/integrations/artifact-storage-settings-section.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/system-settings/site/observability-section.tsx` | `react(preserve-manual-memoization)` 1 |
| WP2 | `src/features/system-settings/site/plaza-scenes-editor.tsx` | `react(static-components)` 1 |
| WP2 | `src/features/system-settings/site/use-plaza-scenes-draft.ts` | `react(refs)` 2 |
| WP2 | `src/features/billing/index.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/channels/components/dialogs/advanced-async-editor-dialog.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/channels/components/min-active-keys-field.tsx` | `react(refs)` 1 |
| WP2 | `src/features/nav-apps/admin/nav-apps-section.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/nav-apps/iframe-view.tsx` | `react(static-components)` 1 |
| WP2 | `src/features/apiduo-mcp/index.tsx` | `react(set-state-in-effect)` 1 |
| WP2 | `src/features/usage-logs/components/apiduo-trace-cell.tsx` | `react(set-state-in-effect)` 1 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-console.tsx` | `react(set-state-in-effect)` 1 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-invite-card.tsx` | `react(set-state-in-effect)` 1、`react(purity)` 1 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-plans.tsx` | `react(static-components)` 2 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-purchase-dialog.tsx` | `react(set-state-in-effect)` 2 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-tokens-card.tsx` | `react(purity)` 1 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-usage-page.tsx` | `react(purity)` 1 |
| WP3 | `src/features/apiduo-coding-plan/console/coding-plan-usage-panel.tsx` | `react(purity)` 1 |
| WP3 | `src/features/apiduo-coding-plan/lib/invite-capture.ts` | `react(set-state-in-effect)` 1 |
| WP3 | `src/features/apiduo-coding-plan/standalone/coding-shell.tsx` | `react(purity)` 1 |
| WP3 | `src/features/apiduo-login/index.tsx` | `react(purity)` 1 |
| WP4 | `src/features/dashboard/components/overview/announcement-timeline.tsx` | `react(purity)` 1 |
| WP4 | `src/features/dashboard/components/overview/balance-runway-card.tsx` | `react(purity)` 2 |
| WP4 | `src/features/growth/components/retention/retention-board.tsx` | `react(purity)` 1、`react(set-state-in-effect)` 1 |
| WP4 | `src/features/growth/index.tsx` | `react(set-state-in-effect)` 2、`react(purity)` 1 |
| WP4 | `src/features/ops/components/capacity/capacity-planner.tsx` | `react(purity)` 2 |
| WP4 | `src/features/ops/index.tsx` | `react(purity)` 2、`react(set-state-in-effect)` 1 |
| WP5 | `src/features/apiduo-playground/v2/composer.tsx` | `react(refs)` 7、`react(preserve-manual-memoization)` 2、`react(set-state-in-effect)` 1 |
| WP5 | `src/features/apiduo-playground/chat/chat-workspace.tsx` | `react(refs)` 2 |
| WP5 | `src/features/apiduo-playground/components/stream-progress.tsx` | `react(set-state-in-effect)` 1 |
| WP5 | `src/features/apiduo-playground/v2/image-stage.tsx` | `react(refs)` 1、`react(set-state-in-effect)` 1 |
| WP5 | `src/features/apiduo-playground/v2/popover.tsx` | `react(set-state-in-effect)` 1 |
| WP5 | `src/features/apiduo-playground/video/video-workspace.tsx` | `react(refs)` 1 |
| WP5 | `src/features/apiduo-appearance/components/apiduo-particles.tsx` | `react(refs)` 1 |
| WP5 | `src/features/apiduo-appearance/provider.tsx` | `react(set-state-in-effect)` 1 |

</details>

## 8. 状态跟踪

| WP | 状态 | commit | 日期 | 结果 |
| --- | --- | --- | --- | --- |
| WP1 | 完成 | `70aed6f91` | 2026-12-25 12:47 | owned 51 → 43（8 键 / 8 诊断清零，无新增）；34 测试文件 496 用例通过；`bun check -b` 0 错；oxfmt / markercheck 通过；未豁免任何条目 |
| WP2 | 完成 | `cf85d2fba` | 2026-12-25 13:06 | owned 43 → 31（12 键 / 13 诊断清零，无新增）；相关 6 个目录 135 测试文件 1,614 用例通过；`bun check -b` 0 错；oxfmt / markercheck 通过；0 豁免（`billing/index.tsx` 顺带 oxfmt 既有未格式化代码） |
| WP3 | 完成 | `e9d4edbdd` | 2026-12-25 13:22 | owned 31 → 20（11 键 / 13 诊断清零，无新增）；`apiduo-coding-plan` + `apiduo-login` 31 测试文件 477 用例通过；`bun check -b` 0 错；oxfmt 通过；0 豁免 |
| WP4 | 完成 | `cb87498cd` | 2026-12-25 13:26 | owned 20 → 11（9 键 / 13 诊断清零，无新增）；dashboard + growth + ops 13 测试文件 116 用例通过；`bun check -b` 0 错；oxfmt / markercheck 通过；0 豁免 |
| WP5 | 完成 | `3543b3e17` | 2026-12-25 13:39 | owned 11 → 0（11 键 / 19 诊断清零，无新增）；`apiduo-playground` + `apiduo-appearance` + `playground` 16 测试文件 105 用例通过；`bun check -b` 0 错；oxfmt / markercheck 通过；0 豁免。`composer` 的 `preserve-manual-memoization` 根因是 `capabilityFor(model)` 未 memo，`useMemo` 包住后原有 `attachFiles` 依赖即被编译器接受（其余 10 文件照修） |
| WP6 | 完成 | `43ab3851d` | 2026-12-25 13:57 | `node scripts/check-lint.mjs --update`：基线重写为 234 文件 / 278 键（上游遗留，含 rc.53 合并 + oxlint 1.93 新规则；移除 2 个上游已修文件条目）；`bun run lint` → `lint: ok (owned 0, legacy upstream 278 entries across 234 files)` |
