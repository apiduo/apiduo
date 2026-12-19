---
- 审查时间: 2026-12-20 01:35–01:47 (GMT+8)
- 工具: codex exec（codex-cli 0.178.0，`-p deep -s read-only`，gpt-6.3-astra + xhigh，`service_tier=default`）
- 会话: `01a28f5f-ba2d-7973-a569-198864a1eba5`，11m01s，exit 0；input 6,090,628（cached 5,843,562）/ output 27,723（reasoning 4,129）
- 只读保证: 任务书只读约束 + 前后 `git status --porcelain=v1` 对比；Codex 未改动任何文件（审查期间并行会话把在途 P0-C 改动提交为 `87496c47a`，`git diff f100c385a 87496c47a -- web/src/features/pricing web/src/components/layout web/src/styles` 为空，广场前端文件审查前后一致）
- 仓库 HEAD（审查对象）: `f100c385a`（父 `5d24f7f28`），diff 10 文件 +78/−43
- 范围: 提交 `f100c385a`（模型广场大屏适配）对抗复核 + 模型广场前端（`web/src/features/pricing/` 及影响广场的公共组件）优化清单
- 输入: 任务书 `/tmp/codex-run-plaza-wide-20261220-013532/prompt.txt`；原文 `/tmp/codex-run-plaza-wide-20261220-013532/final.md`
- 输出: 「一、调度方核实」为主调度逐条复核结果；「二、Codex 审查原文」为 final message 逐字原文（未改一字）
---

## 一、调度方核实

### 1.1 总体结论

Codex 共给出 A 部分 8 条（高 1 / 中 5 / 低 2）+ B 部分 22 条（高 7 / 中 10 / 低 5）+ 实施顺序建议。**抽查/复核未发现虚构项**：A01–A08、B01–B03 逐条读代码或实跑检查器确认属实；B04–B07 读代码确认；B08–B22 未逐条复现（标注在表内）。

| 编号 | Codex 结论 | 核实 | 证据 / 备注 |
|---|---|---|---|
| A01 | 高：`f100c385a` 提交快照 `added=19019` 超预算 `19010` 9 行 | ✅ 属实 | 在隔离 worktree 对 `f100c385a` 实跑 `go run ./tools/markercheck`：输出 `added 超预算 +9（19010 -> 19019）`、`deleted 超预算 +3（6720 -> 6723）`，check 模式 exit 1。增量全在既有 `APIDUO:plaza` 块内的上游文件：`index.tsx` +6、`model-card.tsx` +3；`plaza-wide.css` 是新文件不计。**当前已抵消**：本地 `87496c47a`（P0-C，未 push）把预算更新为 `382/1492/19272/6799` 并注明「含并行 pricing 改动 +0/+0/+9/+3」，HEAD 实跑 `markercheck` exit 0。但 `origin/main` 仍是 `f100c385a`，若此刻按 origin/main 打 `apiduo-v*` tag，`brand-release.yml:180` 的 Marker coverage 会拦截 |
| A02 | 中：加载态 `<main>` 无 `data-plaza-root`，顶栏宽度跳变 | ✅ 属实 | `index.tsx:280-282` 的 `isLoading` 分支无标记，`index.tsx:293` 才有；`plaza-wide.css` 规则挂在 `body:has([data-plaza-root])` 上。≥1700 冷启动时顶栏从 1280 过渡到 1800/2120/2480 |
| A03 | 中：5/6 列（及 1700–1783）三格价格换行 | ✅ 属实（源码复算） | 价格网格 `repeat(auto-fit,minmax(min(100%,5.5rem),1fr))`（`model-card.tsx:482`），三格需 `3×88+2×12=288px`；1700 档价格框 `mx-4 px-4` 后内容宽 = 卡宽 − 68：1700→335−68=267、2200+→342−68=274，均 <288 ⇒ 2+1 换行；1800–2199（360→292）不换。1700 档放大内边距把它从「1800 档刚好放得下」挤出：回退 `mx-3 px-3` 后 1700→283、2200+→290，1700 仍差 5px；再叠加 `gap-x-2`（需求 3×88+2×8=280）两档都成立，或 ≥1700 把最小列宽 5.5rem→5rem（需求 264）。未再跑浏览器实测 |
| A04 | 中：`data-theme-scale=xl` / `simple-large` 下宽屏字号反向变小 | ✅ 属实 | `theme-presets.css:295-353`（`[data-theme-preset='simple-large']`）与 `:722-730`（`[data-theme-scale='xl']`）设 `--text-base:1.125rem`(18px)、`--text-sm:1rem`(16px)、`--text-xs:0.9rem`(14.4px)；本次写死 17px/15px/13px，大字号用户跨过 1700 反而小 1px。应改为保留下限的 `max(var(--text-*), px)` 或只放大不缩小的相对写法 |
| A05 | 中：骨架未同步宽屏布局 | ✅ 属实 | `loading-skeleton.tsx:15,26` 固定 `lg:grid-cols-[minmax(0,1fr)_minmax(20rem,30rem)]`、`xl:grid-cols-[216px_…]`、卡片网格无 1700 档 gap；数据到达后布局跳动 |
| A06 | 中：没有回归测试 | ✅ 属实 | 提交无测试变更；`plaza-layout.test.tsx` 只保护既有行为 |
| A07 | 低：顶栏选择器依赖上游 DOM/工具类 | ✅ 属实 | `plaza-wide.css:14,20,26` 依赖 `header.fixed > div.max-w-7xl`；上游改结构即静默失效。短期保留 + 契约测试，长期走 `headerProps` 或 CSS 变量 |
| A08 | 低：顶栏 700ms `transition-all` 无 `motion-reduce` | ✅ 属实 | `public-header.tsx:207-219` 上游文件；广场页放大后影响更明显 |
| B01 | 高：表格切换计价单位可能保留旧报价 | ✅ 属实 | `pricing-table.tsx:128-134` 自定义 `renderRow` 传 `<DataTableRow row onClick />` **未传** `cellRenderColumns`，而 `data-table-row.tsx:92-108` 的比较器把它当渲染身份；`table-core` 的 `getCoreRowModel` memo 依赖只有 `[data]`（rows 在列变化时保持稳定），`getAllCells` 按 `getAllLeafColumns()` 重算 → 行被 memo 跳过、单元格保留旧列渲染。共享默认行 `data-table-view.tsx:325` 传了该 prop |
| B02 | 高：性能接口 500 会把整页导航到 `/500` | ✅ 属实 | `query-client.ts:57-67` 对 `status===500 && meta.errorPage!==false` 调 `onInternalServerError`（`main.tsx:32-34` → `router.navigate({to:'/500'})`）；`model-card-grid.tsx:70-77` 的 perf 查询与 `model-details.tsx:275-282` 的 `metricsQuery` 都没有 `meta:{errorPage:false}`（catalog/usage 两个增强查询在 `use-pricing-data.ts:58-77` 已加） |
| B03 | 高：`/api/pricing` 失败被显示为无模型/模型不存在 | ✅ 属实 | `use-pricing-data.ts:39-45,193-210` 返回 `error/refetch`，`index.tsx:51-62` 未解构；`isLoading=false` 后 `models=[]` → 走 `EmptyState`；详情页同构 |
| B04 | 高：分组条倍率与卡片有效价不一致 | ✅ 属实，**2026-12-19 评审已提未修** | `plaza-group-bar.tsx:15-33,67-70` 用 `groupRatios[group]`；卡片用 `getDisplayGroupRatio`（个人覆盖/最低可用） |
| B05 | 高：表格模型列可排序（无效）且可隐藏 | ✅ 属实 | `pricing-columns.tsx:52-73` 模型列未设 `enableSorting:false/enableHiding:false`；表格关闭 `withSortedRowModel`（`pricing-table.tsx:95-98`），点表头只变箭头 |
| B06 | 高：表格无法键盘打开详情 | ✅ 属实 | `pricing-table.tsx:128-134` 只有 `tr onClick`；模型名是 `span`（`pricing-columns.tsx:58-70`） |
| B07 | 高：移动菜单关闭后隐藏链接仍可 Tab 聚焦 | ✅ 属实（上游公共组件） | `public-header.tsx:320-332,359-432` 关闭态只有 `opacity-0 pointer-events-none`，未 `inert`；非本次引入 |
| B08 | 中：对比勾选/重置筛选清空页/对比 | ✅ 属实（页码部分 2026-12-19 已提未修） | `use-filters.ts:344-349,581-598`；`index.tsx:221-224` `handleClearAll` 含 `clearFilters` 清 compare |
| B09 | 中：表格每页行数不进分享链接 | ✅ 属实 | `pricing-table.tsx:46-69` 本地 state；分享/切视图丢失 |
| B10 | 中：目录/热度延迟到达重置表格页码 | ✅ 属实（源码/依赖核对） | `useDataTable` 默认 `autoResetPageIndex`，models 引用更新触发 |
| B11 | 中：无效/重复对比名占名额 | ✅ 属实（2026-12-19 已提未修） | `compareSelected` 来自 URL 未解析过滤，`comparedModels` 才过滤 |
| B12–B22 | 中/低 | ➖ 读代码方向一致，未逐条复现 | B15 场景日口径与 B20 hash 丢失均为 2026-12-19 已提未修；其余为本次新发现 |

### 1.2 对 Codex「未核实」项的补充

- Codex §2.3 写「2560px 实测 350px 与理论 342px 的差异未核实」：主调度用 bsk 在 2560（模拟视口）二次实测 `cardW=342`，与理论一致；「350px」是上一轮口头汇报里的近似值，不存在异常。
- Codex §2.5 对 `:has()` 兼容/性能、CSS 分包时机判断为未核实，合理；当前主流浏览器（Chrome 105+/Safari 15.4+/Firefox 121+）均支持 `:has()`。

### 1.3 建议落地顺序（调度方意见）

1. **立刻**：把本地 `87496c47a` push 或单独补一次预算提交，让 `origin/main` 不卡发版门禁（A01）。
2. **本次提交收尾**（A 批）：A02（加载态补 `data-plaza-root`，顺手把加载态和完成态共用同一 `<main>` 属性）、A03（1700 档价格框内边距回退或 `gap-x-2`，让三格价格在 335/342 卡宽下并排）、A04（宽屏字号改 `max(var(--text-base), 1.0625rem)` 等下限表达式）、A05（骨架同步 1700 档布局）、A06（补宽屏布局断言测试）。
3. **独立修复批次**（B 批，与大屏无关但高价值）：B01（传 `cellRenderColumns` + 回归测试）、B02（三个增强查询加 `meta:{errorPage:false}` 并组件内降级）、B03（列表/详情消费 `error/refetch`）、B05/B06（表格列能力与键盘入口）、B07（公共顶栏移动菜单 `inert`，动上游文件需预算）。
4. 其余按 Codex §3.4 第二/三批走。

---

## 一、总体判断

**建议暂缓将 `f100c385a` 原样合入发版分支。** 大屏适配的主要布局逻辑成立，未发现影响移动端的直接样式回归，但按该提交自身的同步基线和预算文件复算，`added` 超出 **9 行**，存在明确的发版门禁问题。视觉方面最值得修的是加载态顶栏跳变、五六列时价格区反而换行，以及大字号主题下部分文字反向缩小。

B 部分优先处理 **表格切换计价单位后可能保留旧报价、性能接口故障导致整个广场跳转错误页、分组条展示的倍率与实际报价口径不一致**。这些问题均独立于本次大屏提交。

以下路径使用两个缩写，`P/` 表示 `web/src/features/pricing/`，`W/` 表示 `web/src/`。行号均以 `f100c385a` 为准。

---

## 二、A 提交复核发现

### 2.1 发现清单

| 编号 | 级别 | 标题 | 位置 | 触发路径与影响 | 最小修复 |
|---|---|---|---|---|---|
| A01 | **高** | 已提交快照超出合并预算 9 行 | `.apiduo/merge-budget.txt:743–746`、`tools/markercheck/main.go:206–213,339–346,419–433`、`.github/workflows/brand-release.yml:176–180` | 以该提交单独进入干净的发版环境，按检查器规则复算得到 `added=19019`，预算为 `19010`。即使标记完整，预算检查仍会拒绝超额。 | 在广场自有文件中承接宽屏样式和常量，减少上游文件新增行。优先收回 `index.tsx` 的 6 行和 `model-card.tsx` 的 3 行增量，保持现有标记，重新核对预算。 |
| A02 | **中** | 加载态与完成态顶栏宽度不一致 | `P/index.tsx:277–295`、`P/components/plaza-wide.css:13–29`、`W/components/layout/components/public-header.tsx:207–219` | ≥1700px 冷启动且价格数据尚未返回时，骨架的 `<main>` 没有 `data-plaza-root`，顶栏仍限制在 80rem。数据返回才扩展到宽屏上限。2560px 默认字体下，顶栏最大宽度从 1280 变到 2480，且参与 700ms 过渡。 | 加载分支也挂相同的 `data-plaza-root`。更稳妥的是让两个分支共享同一个 `PublicLayout` 和 `<main>`。 |
| A03 | **中** | 五六列时三项价格退化为两行 | `P/components/model-card.tsx:251–278,325,470–484`、`P/components/model-card-grid.tsx:111` | 默认密度、具有 `cache_ratio` 的 Token 模型。2199px 时能并排显示输入、输出、缓存，2200px 起价格内层宽度降到约 274px，低于三列所需的 288px，缓存价格单独落到第二行。1700–1783px 也有相同现象。 | 优先缩减价格框左右 margin、padding 或列间距。也可让价格区按自身容器宽度切换布局，保留窄屏长价格的换行能力。 |
| A04 | **中** | 大字号预设在宽屏反向缩小 | `P/components/model-card.tsx:186,262,293,340,441,490,544,554`、`P/components/pricing-toolbar.tsx:122`、`W/styles/theme-presets.css:346–353,712–730` | `data-theme-scale='xl'` 或 `simple-large` 默认密度时，`text-base` 为 18px、`text-sm` 为 16px、`text-xs` 为 14.4px。跨过 1700px 后卡片标题变为 17px、价格和描述变为 15px、部分辅助文字变为 13px。用户选择大字号后反而看到了更小的文字。 | 将宽屏字号改为保留下限的主题变量表达式，例如 `max(var(--text-base),1.0625rem)`，价格同理使用 `--text-sm`。 |
| A05 | **中** | 骨架没有同步宽屏布局 | `P/components/loading-skeleton.tsx:15,26,28–36,76`、`P/components/plaza-hero.tsx:138–139,190`、`P/index.tsx:311` | ≥1700px 骨架仍使用 30rem 搜索列、44px 搜索框、16px 卡片间距。≥2200px 仍使用 216px 侧栏和20px间距，实际内容已变成240px和24px。数据返回后搜索框、网格起点、卡片边缘重新定位。 | 将 hero 网格、侧栏网格、卡片网格的布局类集中到自有文件中的共享常量，骨架与完成态共同使用。 |
| A06 | **中** | 本次响应式变化没有新增回归测试 | `web/AGENTS.md:180`、`P/__tests__/plaza-layout.test.tsx:53–77,155–238`、`P/__tests__/model-cards.test.tsx:723–741` | 本次 10 个文件没有测试变更。已有测试保护搜索、场景、滚动区域、分页和19rem 最小轨道，没有保护三个新断点、加载态顶栏或大字号主题。后续删除关键 `!`，原有测试仍可能通过。 | 在既有测试中补充宽屏布局契约、加载态标记和主题回归。浏览器级检查覆盖断点两侧及实际计算样式。 |
| A07 | **低** | 顶栏选择器依赖上游 DOM 和工具类 | `P/components/plaza-wide.css:14,20,26`、`W/components/layout/components/public-header.tsx:48–63,207–219`、`public-layout.tsx:22–27,35–47` | 上游把直接子节点改为包装层、把 `div` 改为其他标签，或者把 `max-w-7xl` 换为同宽的其他工具类，广场顶栏适配会静默失效。当前同一文档内其他匹配该结构的顶栏也会被命中。 | 短期保留自有 CSS 并补选择器契约测试。长期通过 `headerProps` 扩展未滚动状态的宽度配置，或使用公共组件读取的 CSS 变量。 |
| A08 | **低** | 宽屏放大了未适配减少动效偏好的顶栏过渡 | `W/components/layout/components/public-header.tsx:130–135,207–219`、`P/components/plaza-wide.css:13–29` | ≥2560px 滚动跨过20px时，最大宽度由2480px切到52rem。外层 `transition-all duration-700` 覆盖最大宽度，内层同时过渡。开启 `prefers-reduced-motion` 仍没有针对这两层的关闭规则。 | 为顶栏外层和 nav 增加 `motion-reduce:transition-none`，或先在广场作用域内覆盖这两层的过渡。 |

### 2.2 A01 的独立核实证据

这项与提供的「markercheck exit 0」有差异，值得单独说明。

`tools/markercheck/main.go:557–566,574–597,688–715` 的实现决定了以下事实。

- 同步基线中不存在的自有文件不计入预算。
- 已存在的上游文件，即使修改全部落在标记块内，新增行仍计入 `added`。
- `added` 统计 diff 新增行，包括空行。
- `readBudget` 在 `main.go:349–373` 逐行覆盖同名键，因此最后一组预算生效。

按 `f100c385a:.apiduo/sync-base` 中的 `8542c9d6490b4330fe18160930f81ae7428bc777`，对父提交和 HEAD 分别进行只读统计。

| 指标 | 父提交 `5d24f7f28` | HEAD `f100c385a` | HEAD 预算 |
|---|---:|---:|---:|
| 上游改动文件数 | 377 | 377 | 377 |
| 新增行中的 BEGIN 标记数 | 1454 | 1454 | 1454 |
| added | 19010 | **19019** | **19010** |

本次相关上游文件的增量如下。

| 文件 | 父提交 added | HEAD added | 增量 |
|---|---:|---:|---:|
| `P/index.tsx` | 245 | 251 | **+6** |
| `P/components/model-card.tsx` | 298 | 301 | **+3** |
| `P/components/model-card-grid.tsx` | 48 | 48 | 0 |
| `P/components/pricing-sidebar.tsx` | 449 | 449 | 0 |
| `P/components/pricing-toolbar.tsx` | 131 | 131 | 0 |
| `P/components/search-bar.tsx` | 64 | 64 | 0 |

其中 `model-card.tsx` 的三个价格 `<span>` 能在同步基线的 `172、235、255` 行找到原文，修改它们确实新增了三处相对上游的差异。

**标记覆盖本身未发现违规。** `plaza-hero.tsx`、`plaza-group-bar.tsx`、`plaza-ticker.tsx` 和 `plaza-wide.css` 均为相对同步基线新增的自有文件。其他六个文件的本次改动均在已有 `APIDUO:plaza` 标记范围内。

实际检查器还会读取工作区，见 `tools/markercheck/main.go:580,660–665`。本次没有读取在途改动来解释此前的 exit 0，也没有执行检查器。上述结果仅针对已提交快照，`deleted` 的上游归属统计未核实。

### 2.3 断点边界复算

依据 `P/index.tsx:277–278,311`、`P/components/model-card-grid.tsx:108–111`，采用默认根字号16px、默认密度、不扣除浏览器滚动条的条件。

- 主容器左右 padding 共64px。
- 2200px 以下侧栏及间距占236px，之后占264px。
- 卡片最小轨道宽度19rem，即304px。
- 宽屏卡片间距20px，原桌面间距16px。

| 视口 | 主容器实际宽度 | 卡片区域宽度 | 列数 | 单卡理论宽度 | 三项价格 |
|---|---:|---:|---:|---:|---|
| 1440 | 1440 | 1140 | 3 | 369.3 | 同行 |
| 1441 | 1440 | 1140 | 3 | 369.3 | 同行 |
| 1699 | 1440 | 1140 | 3 | 369.3 | 同行 |
| **1700** | 1700 | 1400 | 4 | 335 | **2+1** |
| 1720 | 1720 | 1420 | 4 | 340 | **2+1** |
| 1784 | 1784 | 1484 | 4 | 356 | 同行临界 |
| 1800–2199 | 1800 | 1500 | 4 | 360 | 同行 |
| **2200** | 2120 | 1792 | 5 | 342.4 | **2+1** |
| 2559 | 2120 | 1792 | 5 | 342.4 | **2+1** |
| **2560及以上** | 2480 | 2152 | 6 | 342 | **2+1** |

这里的「三项价格」指普通 Token 模型同时包含输入、输出、缓存价格。该数据形态在 `P/__tests__/model-cards.test.tsx:380–406` 有现成用例。

价格区的计算依据是 `model-card.tsx:470,482`。三列要求 `3 × 88 + 2 × 12 = 288px`，宽屏时卡片边框、价格框边框、左右 margin 及 padding 共占约68px，所以单卡宽度至少需要356px。

**边界判断**

- ≤1440px 和1441–1699px 没有新增生效的宽屏规则。1441–1699px 仍存在1280px顶栏配1440px主体的历史差异。
- 1699→1700、2199→2200、2559→2560 的列数变化与提交目标一致。
- 2560px 单卡理论宽度为342px，与提供的350px实测值存在约8px差异。实际计算样式、测量对象和主题密度未核实。
- ≥2560px 后容器不再增长。3440px 时仍是2480px、6列，约占屏宽72%。这是当前上限的直接结果，没有证据表明存在断点失效。

### 2.4 Tailwind v4 覆盖关系

本地依赖文件可核对到 Tailwind CSS `4.3.3`。

`web/node_modules/tailwindcss/dist/lib.mjs:12,16` 包含任意断点与命名断点的排序逻辑及尾部 `!` 解析逻辑。`web/node_modules/tailwindcss/theme.css:325–331` 使用 rem 命名断点。`tailwind-merge/src/lib/parse-class-name.ts:67–82` 也识别尾部 `!`。

| 检查对象 | 判断 |
|---|---|
| 主容器三个 `max-w` | 正常。同为 px 任意断点，按数值递增，没有命名断点的同属性竞争。 |
| 2200档侧栏、gap | `P/index.tsx:311` 的两个 `!` 有必要，覆盖 `xl:grid-cols-*` 与 `xl:gap-5`。 |
| hero 网格、padding、标题、统计 | `plaza-hero.tsx:138–162` 的关键 `!` 有必要。 |
| 搜索输入字号 | `search-bar.tsx:77` 的 `!` 有必要。除本组件的 `sm:text-[15px]`，共享 `W/components/ui/input.tsx:30` 还有 `md:text-sm`。 |
| 卡片间距、ticker padding | `model-card-grid.tsx:111`、`plaza-ticker.tsx:25` 的 `!` 有必要。 |
| 场景行 | `plaza-hero.tsx:190` 的 `px-6!` 有必要。`gap-1.5!` 和 `py-2.5!` 没有同属性的命名断点竞争，本次可以去掉这两个 `!`。 |
| 卡片、侧栏、工具栏的普通宽屏类 | 未发现明确漏加 `!` 导致同名断点覆盖的情况。 |

**没有发现需要限定在1700–2199px却错误泄漏到后续档位的属性。**

尤其是 `plaza-hero.tsx:139,182`，搜索框虽然使用 `max-w-none`，其父网格第二轨仍被 `minmax(24rem,36rem)` 限制，默认最大576px。2560px 下不会无限拉长。副标题仍限制在42rem，宽屏扩容主要增加左侧剩余空间。

维护上建议将宽屏容器宽度、左右 padding、网格间距等跨组件数值集中在广场自有样式或常量中。若以后引入正式的 Tailwind 断点变量，应统一断点单位并重新验证临界宽度，避免直接把当前 px 边界换成 rem 后改变字体放大用户的触发条件。

### 2.5 顶栏 CSS、主题和路由

**当前选择器可以命中目标元素。**

`W/components/layout/components/public-header.tsx:207–219` 的结构与 `header.fixed > div.max-w-7xl` 一致。

- `scrollY > 20` 时切换到 `max-w-[52rem]`，不再匹配该选择器。
- `transition-all duration-700` 作用于外层 div，包含 `max-width`。
- 桌面及移动端操作区共用同一个 header，见 `public-header.tsx:245–246,319–357`。移动菜单遮罩是单独的 div。
- hero 的 `<header>` 为 `relative`，见 `plaza-hero.tsx:94`，不会误命中。
- 广场标记卸载之后，`body:has([data-plaza-root])` 条件不成立。未发现当前其他页面持续被覆盖的路径。

**加载时机。** `P/index.tsx:28` 静态导入 CSS，`W/routes/pricing/index.tsx:3,27` 引用广场组件，`web/rsbuild.config.ts:93–98` 只在生产模式启用路由自动拆包。源码足以确认路由依赖和加载态标记缺失，无法确认生产 CSS 与 JS 的实际网络完成顺序。独立的异步 CSS FOUC、CSS 分包失败后的表现均为未核实。

**兼容性。** 根据本地 `web/node_modules/caniuse-lite/data/features/css-has.js:1` 及版本映射文件，`:has()` 的支持起点包括 Chrome/Edge 105、Safari 15.4、Firefox 121。旧浏览器不支持该选择器时，顶栏宽度覆盖无法生效。仓库目标用户中这些浏览器的占比未核实。没有性能采样证据支持把当前 `body:has()` 判定为性能瓶颈。

**主题。** `W/context/theme-customization-provider.tsx:128–159` 在 body 应用主题和密度。`theme-presets.css:738–743` 的居中内容限制只针对 `sidebar-inset`，当前公共布局没有该结构。`apiduo-appearance.css:249–253` 和 `apiduo-tech.css:97–106,1716–1852` 主要调整颜色、卡片边框和材质，未发现直接覆盖广场容器宽度的规则。字号问题见 A04。

**公共组件改造取舍。** `PublicLayout` 已有 `headerProps` 透传入口。`PublicHeaderProps` 虽然声明了 `className`，当前实现没有把它应用到 DOM，直接传 `className` 不会解决问题。

在合并预算紧张的当前版本，优先保留自有 CSS、修复 A02 并补测试。后续公共顶栏确有多页宽度需求时，建议增加通用的未滚动容器宽度配置，让滚动胶囊继续由公共组件控制。这样可以去掉对标签名、直接子节点和上游工具类的依赖，同时避免把广场业务判断写进公共组件。

### 2.6 其他视图、可访问性与分页

| 对象 | 复核结论 |
|---|---|
| PricingTable | `pricing-table.tsx:115–138` 开启横向滚动和 `applyHeaderSize`。`pricing-columns.tsx:50–233` 实际为10列，默认列宽之和1384px。`W/components/data-table/core/table-sizing.ts:24–36` 设置内联 `minWidth: max(100%, 1384px)`，高于页面声明的1120px。1800/2120/2480容器下可用区域分别约1500/1792/2152px，默认列宽可容纳。长内容仍可能触发表内滚动。 |
| 表格每页行数 | `pricing-table.tsx:46–69` 已支持本地更新 pageSize，`plaza-layout.test.tsx:205–238` 有20切10的用例。此前选择器完全无效的问题已修。分享链接仍有缺陷，见 B09。 |
| 详情抽屉、独立详情页 | `model-details.tsx:1801–1803,1879,1955` 均保留最大64rem，默认1024px。2560px 下约占视口40%。独立详情页与列表宽度差异明显，但没有证据证明正文必须随列表扩展到2480px。 |
| CompareTray、CompareDialog | `compare-tray.tsx:33–52` 使用 portal、最大48rem及横向滚动。`compare-dialog.tsx:249,286–298` 最大1100px，表格最小720px。未发现本次宽屏修改破坏定位。 |
| EmptyState | `empty-state.tsx:19–38` 保留长文本换行。未发现新增的横向溢出路径。 |
| PricingSidebar | `index.tsx:343` 的 `top-20` 和 `max-h-[calc(100dvh-6rem)]` 在默认密度下为80px顶部偏移、16px底部余量。xl密度下顶部偏移96px，底部余量归零。内部仍可滚动，未证实筛选不可达。 |
| PlazaTicker、PlazaGroupBar | `plaza-ticker.tsx:36–42` 保留可聚焦滚动区域。`plaza-group-bar.tsx:44–63` 保留 `min-w-0`、横向滚动和截断。没有发现明确的宽屏溢出回归。 |
| hero 背景和动效 | `plaza-hero.tsx:49–72,94–138` 使用绝对定位、`object-cover`、渐变遮罩和裁切。`plaza-hero.css:24–32,183–194` 使用百分比定位并支持减少动效。超宽时会增加裁图幅度，未发现尺寸计算产生露边的直接路径。实际构图未核实。 |
| 七语言长文案 | `model-card.tsx:338–344,441` 支持标题及描述两行截断，场景片支持换行，筛选项和分组按钮有 `truncate` 与 `title`。法语和俄语搜索提示较长，见 `W/i18n/apiduo/fr.json:370`、`ru.json:370`。具体裁切程度未核实。 |
| 移动端和平板 | 本次新增的宽度、字号、间距均从1700px开始。未发现小于1700px的新样式覆盖或焦点顺序变化。既有移动端可达性问题见 B07、B13。 |
| 打印 | 未发现广场专用打印规则。固定顶栏、浮条和滚动容器的打印分页表现未核实。 |

**分页建议保持20张。**

`P/constants.ts:171`、`model-card-grid.tsx:39–50` 使用固定20张分页。

| 列数 | 满页排列 | 最后一行空位 |
|---:|---|---:|
| 3 | 6行 + 2张 | 1 |
| 4 | 5行 | 0 |
| 5 | 4行 | 0 |
| 6 | 3行 + 2张 | 4 |

六列的每个满页都有两张落单卡片，确实降低最后一行的信息密度。改为24张可以填满四列和六列，但五列又会剩四张，同时增加20%的卡片渲染量及每页性能查询的模型数量。按视口动态调整页大小还会改变分享链接的页码含义。

目前更值得先修 A03，减少每一行内部的额外换行。单独为最后两张卡片改变分页契约，收益有限。

---

## 三、B 广场前端优化与缺陷

下面只列出能够从当前代码追踪到触发路径的项目。代价 S 表示局部修改及针对性测试，M 表示涉及多组件、状态契约或接口协同。

### 3.1 高优先级

| 编号 | 级别 | 代价 | 标题 | 位置 | 触发路径与影响 | 最小修复 |
|---|---|---|---|---|---|---|
| B01 | **高** | S | 表格切换计价单位可能保留旧报价 | `P/components/pricing-table.tsx:75–85,128–134`、`pricing-columns.tsx:117–138`、`W/components/data-table/core/data-table-row.tsx:92–123`、`data-table-view.tsx:314–326` | 表格第一页、数据引用稳定时，从 `/1M` 切到 `/1K` 或切换充值折算。列定义已更新，但自定义 `DataTableRow` 没有传 `cellRenderColumns`。共享行的 memo 比较器可能跳过重渲染，导致工具栏已切换、价格和缓存价格仍显示旧值。 | 给自定义行传 `cellRenderColumns={table.options.columns}`，与共享默认行一致。使用同一个 models 数组 rerender，断言价格、缓存价格、单位和折算同步变化。 |
| B02 | **高** | S | 可选性能接口返回500会带走整个广场 | `P/components/model-card-grid.tsx:59–77`、`model-details.tsx:275–282`、`model-details-performance.tsx:80–87`、`W/lib/query-client.ts:57–67`、`W/main.tsx:32–34` | 价格正常返回后，卡片性能摘要或详情性能请求最终返回 HTTP 500。三个查询均未关闭 `errorPage`，全局 QueryCache 会执行导航至 `/500`。性能数据故障使正常的模型目录和价格也无法查看。 | 参考 `P/hooks/use-pricing-data.ts:52–69`，为这三个增强查询设置 `meta.errorPage=false`，根据需要关闭全局 Toast，并在组件内区分加载、无数据和失败。 |
| B03 | **高** | S | 主价格请求失败被展示为无模型或模型不存在 | `P/hooks/use-pricing-data.ts:39–45,82–84,193–210`、`P/index.tsx:51–64,229–237,280`、`model-details.tsx:1823–1832,1876,1901–1911` | 冷启动时 `/api/pricing` 网络失败、超时、502/503或业务失败，且没有缓存数据。hook 返回空数组、错误及重试函数，列表和详情只读取 `isLoading`。列表随后显示无结果，详情显示模型不存在。 | 两个页面接收 `error/refetch`，无可用数据时使用已有错误状态和重试入口。有缓存时保留旧数据并提示刷新失败。 |
| B04 | **高** | S | 分组条倍率与卡片有效价格不一致 | `P/components/plaza-group-bar.tsx:15–17,28–33,67–70`、`P/lib/model-helpers.ts:46–92`、`P/lib/price.ts:101–125` | 全部分组固定显示 `×1.00`，卡片实际取可用组的最低有效倍率。选择具体组时，分组条仍只显示组配置倍率，卡片可能使用个人覆盖倍率。例如组价1、个人倍率0.4时，用户看到的倍率不能解释卡片价格。 | 全部分组显示「各模型最低可用价」等准确提示。具体组明确标为基础倍率，有个人覆盖时补充有效价口径。复用现有折扣计算。**2026-12-19 评审已提，未修**，原评审第597行。 |
| B05 | **高** | S | 表格模型列提供无效排序，并允许隐藏唯一模型标识 | `P/components/pricing-columns.tsx:52–73`、`pricing-table.tsx:88–100`、`W/components/data-table/hooks/use-data-table.ts:374–378,396–421`、`core/column-header.tsx:50–92` | 模型列未禁用排序。点击升序或降序会更新排序状态和箭头，但广场关闭了 `withSortedRowModel`，也没有把表头排序接入外部排序。点击隐藏还会移除模型名称列，页面没有列恢复入口。 | 模型列设置 `enableSorting:false`、`enableHiding:false`，统一使用现有工具栏排序。若保留表头排序，则必须与 `sortBy` 同步。 |
| B06 | **高** | S | 表格无法通过键盘打开模型详情 | `P/components/pricing-table.tsx:102–107,128–134`、`pricing-columns.tsx:58–70`、`W/components/ui/table.tsx:87–97` | 切到表格后，详情只有 `<tr onClick>` 入口，模型名单元格只是 span。键盘用户无法像点击行一样打开该模型的抽屉。 | 在模型名单元格中使用已有 Button 或 Link，提供包含模型名的可访问名称及焦点样式。保留整行点击作为鼠标快捷方式。 |
| B07 | **高** | S | 移动菜单关闭后，隐藏链接仍进入键盘焦点顺序 | `W/components/layout/components/public-header.tsx:320–332,359–376,383–411,424–432` | 小于 `lg` 时，菜单关闭仅设置 `opacity-0` 和 `pointer-events-none`。内部导航链接和登录按钮仍在 DOM 并可获得键盘焦点。使用 Tab 从汉堡按钮进入广场时可能先经过一串不可见链接。 | 关闭状态对菜单容器设置 `inert`，同步维护触发按钮的 `aria-expanded` 和 `aria-controls`。打开后管理焦点，关闭时恢复到触发按钮。 |

**B01 是本轮最值得先补回归测试的一项。**

共享表格已经专门处理了外部状态改变、行对象仍稳定的情况。`data-table-row.tsx:99–108` 的注释和比较器明确将列定义纳入渲染身份，而广场自定义行绕过了这个参数。现有 `pricing-controls.test.tsx:318–332` 验证了工具栏状态，`model-cards.test.tsx:380–406` 验证了卡片单位切换，两者都没有覆盖完整的 `PricingTable` 切换路径。

### 3.2 中优先级

| 编号 | 级别 | 代价 | 标题 | 位置 | 触发路径与影响 | 最小修复 |
|---|---|---|---|---|---|---|
| B08 | 中 | S | 添加对比模型会跳回第一页，重置筛选还会清空对比 | `P/hooks/use-filters.ts:344–349,532–552,581–598`、`P/index.tsx:221–224` | 第3页勾选或移除对比模型，通用 `updateFilters` 清除 page。之后点击侧栏重置或清除所有筛选，又因 `clearFilters` 显式清除 compare 而丢失跨页选择。 | 区分影响结果集合的筛选与展示状态。对比操作保留页码，重置筛选保留 compare，仅浮条清空按钮清空选择。页码问题 **2026-12-19 评审已提，未修**，原评审第466行。 |
| B09 | 中 | S | 表格每页行数没有进入分享链接 | `P/components/pricing-table.tsx:46–69`、`pricing-toolbar.tsx:183–193`、`P/lib/search-params.ts:22–50`、`P/hooks/use-filters.ts:137–162` | 选择每页10条，再到第3页复制链接。接收方恢复默认20条，第3页从第41条开始，原分享者看到的是第21条开始。切换视图再回来也会丢失行数。 | 将表格 pageSize 纳入 URL，限制为共享分页组件允许的取值，缺省20。或者明确固定20并隐藏行数选择器。 |
| B10 | 中 | S | 目录或热度延迟返回会重置表格页码 | `P/hooks/use-pricing-data.ts:52–69,82–83,182–190`、`P/components/pricing-table.tsx:59–68,88–100`、`W/components/data-table/hooks/use-data-table.ts:400` | 打开 `?view=table&page=3`，价格先返回，表格已挂载，随后目录或热度到达导致 models 引用更新。表格开启客户端分页且未关闭自动重置，TanStack 会调用 `resetPageIndex()`，再经受控回调写回第一页。 | 设置 `autoResetPageIndex:false`，由广场自己的筛选变化、行数变化和有效页码范围控制重置。 |
| B11 | 中 | S | 无效或重复对比名称占用名额，浮条与弹窗数量不一致 | `P/hooks/use-filters.ts:290–299`、`P/index.tsx:142–145,409–420`、`compare-tray.tsx:26–29,50–55` | 打开 `?compare=A,A,不存在的模型,B`。浮条按4项显示并限制继续添加，弹窗通过 Set 和可见模型列表过滤后只有两列。只剩一个有效模型时，对比按钮仍可能启用。 | 等目录可用后统一解析、去重、过滤不可见项，再限制最多4个。浮条、弹窗、卡片勾选共用同一结果，并保留用户选择顺序。**2026-12-19 评审已提，未修**，原评审第433行。 |
| B12 | 中 | M | 别名与前缀深链在目录返回前过早解析 | `P/hooks/use-pricing-data.ts:39–59,98–133,208`、`P/lib/model-route.ts:30–62`、`model-details.tsx:1840–1858,1876–1912` | 价格先到、目录较慢，详情页已开始解析未折叠的模型集合。若同名前缀下有主模型和别名，初始集合可能歧义并展示不存在，目录返回后才折叠成唯一候选。精确别名也可能先展示别名行再重写。 | hook 暴露目录加载完成状态。独立详情页对依赖别名或歧义判断的解析等待首次目录请求结束，目录失败时仍维持已有降级策略。 |
| B13 | 中 | S | 对比弹窗移动端复制按钮缺少可访问名称，剪贴板缺失时静默失败 | `P/components/compare-dialog.tsx:64–93,260–281`、`W/hooks/use-copy-to-clipboard.ts:40–77`、`W/lib/copy-to-clipboard.ts:70–83` | <640px 时复制表格的文字被隐藏，图标 `aria-hidden`，按钮没有 `aria-label` 或 `title`。浏览器没有 `navigator.clipboard` 时，两个可选链直接结束，用户没有失败反馈。 | 两个按钮设置明确的 `aria-label`，复用项目 `CopyButton` 或 `useCopyToClipboard` 的降级与反馈。 |
| B14 | 中 | S | 详情页点击相似模型丢失计价和筛选上下文 | `P/components/similar-models.tsx:76–82`、`model-details.tsx:1761–1764,1834–1835,1860–1862,1978–1979` | 从 `?tokenUnit=K&rechargePrice=true&group=vip` 的详情点击相似模型。该 Link 只传 modelId，没有 search，目标页恢复默认 M 和标准价，返回列表时此前筛选也失去传递来源。 | 显式保留 `pricingSearchSchema` 定义的列表参数，跨模型时清除旧模型专属的 operation，按产品要求保留或重置 tab。 |
| B15 | 中 | M | 新模型场景仍不符合服务器日历日口径 | `P/lib/plaza.ts:70–76,130–134,255–262`、`model-card.tsx:43–48`、`P/index.tsx:197–219`、`model/plaza_scene.go:614–640` | 自定义场景 `release_days lte 0` 时，服务器按本地日历日将当天发布模型计为0天。前端用 UTC 日期的毫秒差，除恰好零点外，当天也很难满足0天。45天边界也存在同类差异。 | 由目录响应提供服务器业务日期或已计算的发布日期天数，场景、NEW 徽章和 ticker 共用同一判定。**2026-12-19 评审已提，未修**，原评审第351–371行。 |
| B16 | 中 | S | 默认浅色主题下部分有效筛选文字对比度不足 | `P/components/pricing-sidebar.tsx:164–172,241–251,606–615`、`W/styles/theme.css:106–117`、`web/AGENTS.md:168` | 默认浅色白底下，普通数量使用 `text-muted-foreground/60`，可用的重置按钮使用 `/70`。根据 `oklch(0.49 0 0)` 和白底静态折算，分别约为2.62:1、3.20:1，低于正文4.5:1目标。 | 正常可用状态移除透明度衰减，采用完整的 `text-muted-foreground`。禁用状态单独处理，并复核深色及各模板。 |
| B17 | 中 | M | 列表首屏静态依赖详情图表组件 | `P/index.tsx:12–25,430–447`、`P/components/index.ts:8–12`、`model-details.tsx:112–114`、`model-details-performance.tsx:28`、`model-details-charts.tsx:1` | 用户只浏览模型卡片时，列表入口已通过 `ModelDetailsDrawer` 静态依赖详情、性能组件及 `@visactor/react-vchart`。抽屉按条件渲染，模块依赖仍在列表加载链上。实际增加的传输字节未核实。 | 优先把 `ModelDetailsPerformance` 和图表入口改为组件级懒加载，提供局部加载占位。再根据构建产物决定是否继续拆分整个详情抽屉。 |

B10 的依赖行为还可在本地安装的 `web/node_modules/@tanstack/table-core/src/utils/getCoreRowModel.ts:9–10,78–79` 和 `features/RowPagination.ts:218–235,273–277` 核对。数据引用变化会触发行模型重新计算，默认客户端分页开启页码自动重置。

### 3.3 低优先级

| 编号 | 级别 | 代价 | 标题 | 位置 | 触发路径与影响 | 最小修复 |
|---|---|---|---|---|---|---|
| B18 | 低 | S | 独立详情页请求没有消费的热度数据 | `P/components/model-details.tsx:1823–1832`、`P/hooks/use-pricing-data.ts:62–69,87–92,182–190`、`P/api.ts:28–36` | 直接打开详情深链且无热度缓存时，仍请求 `/api/models-usage`。当前热度字段只被列表排序、工具栏和卡片消费。热度返回还会重新生成整个 models 数组。 | 为详情调用提供关闭 usage 查询的选项，或者把热度增强拆到列表层。 |
| B19 | 低 | S | 当前分组下价格档「全部」数量与各档口径不同 | `P/components/pricing-sidebar.tsx:317–325,441–458`、`P/lib/filters.ts:82–87,443–460` | 选择仅部分模型支持的分组后，各价格档只统计支持该组的模型，而「全部」仍显示全目录数量。例如目录100个、当前组可用30个，价格档全部仍显示100。 | 在现有 counts 计算中同步累计当前组可用模型总数，价格档的「全部」使用该值。 |
| B20 | 低 | S | 修改筛选时 URL hash 被清除 | `P/hooks/use-filters.ts:305–325` | 打开带 `#fragment` 的广场链接，第一次修改搜索或筛选时，`replaceState` 构造的新地址只有 pathname 和 query，原 hash 丢失。 | 在重建地址时保留 `window.location.hash`，或基于当前 URL 对象只修改 search。**2026-12-19 评审已提，未修**，原评审第457行。 |
| B21 | 低 | S | 对比差异模式将集合顺序当作能力差异 | `P/components/compare-dialog.tsx:156–160,176–178,195–206,238–244` | 两个模型的端点或支持分组完全相同，但接口返回顺序不同。代码直接 `join(',')` 比较，导致「只看差异」保留本应隐藏的行。能力字段已有排序处理。 | 对无顺序语义的端点、组和模态值使用排序后的副本比较，展示顺序保持原样。 |
| B22 | 低 | S | 搜索词首尾空格导致误判无结果 | `P/lib/filters.ts:35–53`、`P/hooks/use-filters.ts:327–328,420–425`、`P/components/empty-state.tsx:14–34` | 粘贴带前后空格的完整模型名时，搜索直接匹配空格。仅输入空格时，搜索逻辑仍执行，而空状态通过 `trim()` 判断为没有搜索，提示与实际筛选状态不一致。 | 在匹配入口统一使用去除首尾空格的搜索词，输入框保留原始输入，避免影响中文输入法。 |

### 3.4 建议实施顺序

| 批次 | 建议处理 | 验收重点 |
|---|---|---|
| 第一批 | A01、A02、A04、A06、B01、B02、B03 | 发版预算恢复，冷启动宽度一致，计价方式切换同步，增强接口故障不影响主目录。 |
| 第二批 | A03、A05、B04–B11、B16 | 五六列卡片价格密度、表格真实交互、键盘操作、对比选择及分页契约。 |
| 第三批 | B12–B15、B17–B22 | 深链恢复、场景日期一致性、详情按需加载、次要交互及文案。 |

所有涉及上游文件的修复均应保留现有 `APIDUO` 标记边界，并单独检查合并预算。尤其是公共顶栏和公共表格，优先利用已经存在的扩展能力，避免给每个公共组件增加广场专属逻辑。

---

## 四、未核实与限制

### 4.1 本次实际执行的只读核实

完整读取了提交 diff，并核对了提交关系。

```text
git log -1 --format='%h %p' HEAD
f100c385a 5d24f7f28

git diff --stat 5d24f7f28 f100c385a
10 files changed, 78 insertions(+), 43 deletions(-)
```

通过 `git show` 读取提交对象、`git diff --numstat` 和 `git diff -U0` 配合 `awk`，按检查器的文件过滤规则统计同步基线差异，得到以下实际输出。

```text
5d24f7f28
files 377 added 19010 BEGIN in added 1454

f100c385a
files 377 added 19019 BEGIN in added 1454
```

通过读取列定义并累加默认尺寸，得到以下实际输出。

```text
column count 10 width sum 1384
```

同时核对了此前三份审计及场景文档。此前评审中已经修复的登录身份查询键、表格行数选择器完全无效、详情分组零倍率回退、能力筛选选中态等问题，未作为新缺陷重复列入。

### 4.2 仍需运行环境确认的事项

| 项目 | 状态 |
|---|---|
| 真实浏览器在1699/1700、2199/2200、2559/2560两侧的计算样式 | **未核实**。本次使用源码尺寸复算。 |
| 2560px 实测350px与理论342px的差异来源 | **未核实**。 |
| 生产 CSS 分包是否引发额外首屏闪动，资源加载失败时的恢复行为 | **未核实**。 |
| `:has()` 实际样式重算成本、动画帧率、CLS、首屏传输体积和性能查询耗时 | **未核实**。 |
| 七语言全部字体组合下的实际裁切、缩放、系统滚动条、打印分页 | **未核实**。 |
| 深色及全部外观模板下的实际对比度 | **未核实**。B16 仅为默认浅色静态计算。 |
| B01、B10 的浏览器交互复现 | **未核实**。已核对组件调用链、memo 比较条件和本地依赖实现。 |
| 实际 markercheck 退出码与 deleted 归属统计 | **未核实**。只完成提交快照的独立只读复算。 |

本次没有修改、创建或删除文件，没有执行测试、构建、部署、`go run`、Bun 或 Node。首次调用系统 Git 时，macOS 的 `xcrun` 报告临时缓存创建被拒绝，后续改用 Command Line Tools 内的 Git 只读命令。未审查在途工作区改动，也未用它们解释或抵消本次提交的预算差异。
---

## 三、修复轮复核（Codex deep 全修 + 调度方独立复核，2026-12-20 01:51–02:25）

- 修复会话：Codex `-p deep --approve-for-me`（astra xhigh），thread `01a28f6e-9d1a-7773-8b46-4487287d7add`，24m01s，exit 0；input 23,099,074（cached 22,787,421）/ output 49,210（reasoning 8,156）。
- 产出：33 个跟踪修改 + 5 个新增文件（`plaza-wide.test.tsx`、`lazy-details.tsx`、`plaza-layout.ts`、`pricing-error.tsx`、`pricing-pagination.tsx`）；5 个新 i18n 键 × 7 语与 `.apiduo/merge-budget.txt` 在并行提交 `89f288c3d` 中一并入库。
- 调度方独立复核（不采信 Codex 自报，逐文件读 diff + 自跑全部验收）：
  - **逐项**：A01–A08、B01–B22 均有落实；A02/A05 抽出共享 `plaza-layout.ts`，A01 预算 382/1508/19449/6821 与实测一致；A04 宽屏字号改 `max(var(--text-*), px)` 下限；B01 `cellRenderColumns` 已传；B02 三个 perf 查询 `meta.errorPage=false` + 局部失败占位；B03 `PricingError`（冷失败重试 / 缓存刷新失败提示）；B04 分组条基础倍率 + 个人有效倍率（范围）；B05 模型列禁用排序/隐藏；B06 模型名 Button（stopPropagation）；B07 公共顶栏 `inert` + `aria-expanded/controls`（两个 `APIDUO:plaza-header` 块）；B08/B10/B11/B20 在 `use-filters.ts`；B09 `pageSize`（10/20/50/100，20 省略）进 URL；B12 详情等 `catalogSettled`；B13/B21 对比弹窗；B14 相似模型带列表参数、去 operation/tab；B15 后端 `/api/models` 加 `today`（本地日期）+ 前端 `releasedWithinDays` 共用；B16 对比度；B17 抽屉/性能/图表懒加载；B18 详情 `includeUsage:false`；B19 价格档「全部」按当前组计数；B22 搜索 trim。
  - **独立复跑**（全部通过）：`bun run typecheck`（1,920 files，0）；`vitest run src/features/pricing src/i18n src/components/layout`（34 files / 535 tests）；`oxlint` 35 文件 0 错 0 警；`oxfmt --check` 35 文件；`bun run build`；`go build ./...`；`go test ./model ./controller -run 'Catalog|PlazaScene|Scene|Plaza' -count=1`；`go run ./tools/markercheck` exit 0（382 / 1508 / 19449 / 6821，未超预算，`public-header.tsx` 18/18 已标记）；`git diff --check`。
  - **产物 CSS**：`font-size:max(var(--text-base), 1.0625rem)` 等 9 条下限规则、`minmax(min(100%,5rem),1fr)`、`body:has([data-plaza-root])` 与 reduced-motion 规则均在 dist；`--text-4xl/--text-base/--text-sm/--text-xs` 均有定义；七语 JSON 均含 5 个新键且合法。
  - **真浏览器实测**（`web/dist` + `/api/*` 代理线上公开接口，bsk Chrome）：
    | 视口 | 列数 | 卡宽 | 三格价格 | 价格网格 | 顶栏 | main | h1 |
    |---:|---:|---:|---|---:|---:|---:|---:|
    | 1440 | 3 | 366 | 1 行 | 314 | 1429 | 1429 | 36px |
    | 1700 | 4 | 332 | 1 行 | 280 | 1689 | 1689 | 44px |
    | 1920 | 4 | 360 | — | — | 1800 | 1800 | 44px |
    | 2200 | 5 | 342 | 1 行 | 290 | 规则 2120 | 2120 | 44px |
    | 2560 | 6 | 342 | 1 行 | 290 | 规则 2480 | 2480 | 44px |
    （bsk 后台标签冻结 CSS transition，宽度实时值停留上一档；关 transition 后 computed max-width 为 2120 / 2480，规则正确。）
    xl 字号档：卡片标题 18px、价格 16px（= --text-sm 1rem），跨 1700 不反向缩小；分组条显示「各模型按可用分组最低价展示」；表格视图：20 行、行数选择 10/20/50/100、模型名为 button、页码 nav；切 10 行后 URL `?view=table&pageSize=10`、行数 10、「101 模型 / 第 1 页，共 11 页」。
- 复核意见（非阻塞）：① 详情页在目录请求返回前显示骨架，目录接口很慢时首屏变慢（换取别名折叠正确性）；② `plaza-group-bar.tsx` 用 `React.ReactNode` 未显式 import React（typecheck 通过）；③ `model-details.tsx` 遗留未标记行 74→65，markercheck 提示可收紧基线，本轮未改。
- 结论：可合入。
