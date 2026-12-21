**任务 A、B 均已实现，首屏 JS 体积优化达到目标。** 首页减少 **41.32%**，模型广场减少 **31.10%**，Coding Plan 落地页减少 **20.91%**。

类型检查、生产构建、指定测试及扩展回归测试均通过。全量 lint 和版权检查仍有仓库既有问题，已与 `HEAD` 基线逐项比对，确认本次没有新增报错。

## 一、Coding Plan 订阅运维

管理端入口位于 **系统设置 → Coding Plan → 页面底部「订阅运维」**。

### 待核实预扣

- 输入订阅 ID，点击「加载预扣记录」或回车查询。
- 每次加载 50 条，支持游标分页、加载态、空态、错误重试。
- 展示请求 ID、用户、Token、Key 分组、模型、预扣额度、版本号、预扣时间和更新时间。
- 切换订阅 ID 时清除旧列表和操作目标，避免跨订阅误操作。
- 已进入结算流程的记录禁用人工核销。

### 人工核销

点击记录的「核销」按钮打开对话框，校验规则已与后端实现核对。

| 字段 | 默认值及校验 |
|---|---|
| `actual_quota` | 默认取预扣额度，允许 0～2147483647 的整数 |
| `expected_revision` | 取当前记录版本，非负整数，只读 |
| `reason` | 必填，去除首尾空白后 1～200 个字符 |
| `evidence` | 必填，去除首尾空白后 1～500 个字符 |

提交成功后显示 Toast、关闭对话框并刷新列表。遇到 HTTP 409 或 `coding_uncertain_conflict` 时明确提示冲突，刷新最新记录，禁止自动重复提交。

### 重建 Gate

- `operation_id` 可选，支持后端实际允许的 `[A-Za-z0-9._:-]` 字符集，最长 64 位。
- `reason` 可选，最长 200 个字符。
- 使用共享 `ConfirmDialog` 二次确认，确认文案包含目标订阅 ID。
- 成功后回显服务端返回的 `operation_id`，支持使用相同 ID 进行幂等重放。
- 普通服务端错误通过 `handleServerError` 统一处理。

复用了现有 `Dialog`、`ConfirmDialog`、`StaticDataTable`、`LoadingState`、`EmptyState`、`ErrorState` 和表单组件，使用 React Hook Form、Zod 与 TanStack Query 实现校验和请求管理。

## 二、首屏 JS 体积优化

### 构建产物实测

| 页面 | 优化前 raw bytes | 优化后 raw bytes | 减少字节 | 降幅 | JS 请求数 |
|---|---:|---:|---:|---:|---:|
| `/` | 3,033,148 | 1,779,844 | 1,253,304 | **41.32%** | 23 → 17 |
| `/pricing` | 3,115,582 | 2,146,674 | 968,908 | **31.10%** | 25 → 25 |
| `/coding-plan` | 2,118,058 | 1,675,261 | 442,797 | **20.91%** | 11 → 10 |

按每个 JS 文件独立 gzip 压缩后的估算结果如下。

| 页面 | 优化前 gzip | 优化后 gzip | 降幅 |
|---|---:|---:|---:|
| `/` | 963,039 B | 602,282 B | 37.46% |
| `/pricing` | 989,854 B | 711,898 B | 28.08% |
| `/coding-plan` | 676,980 B | 550,431 B | 18.69% |

**测量口径**

优化前后均执行 `bun run build`，使用本机 Chromium 和 Puppeteer 加载实际 `dist` 产物。每个页面使用独立浏览器上下文，简体中文、匿名访问、1440×900 视口，等待网络空闲后统计实际请求的去重 JS 文件原始字节数。

包含 HTML 直接引用的 JS、路由异步 chunk、中文语言包、动态图标等首屏加载资源。排除 CSS、图片、字体和 API 响应。

API 使用相同的本地模拟数据，首页采用默认内容，模型广场采用有模型数据的卡片视图。另用 10 个供应商图标复测模型广场，结果为 3,147,694 → 2,178,786 字节，**降低 30.78%**。

### 初始公共 JS 对比

`dist/index.html` 直接引用的 JS 从 5 个减少到 4 个。

| Chunk | 优化前 | 优化后 |
|---|---:|---:|
| React | 189,032 B | 189,032 B |
| TanStack | 171,253 B | 108,291 B |
| UI primitives 强制公共包 | 332,810 B | 取消强制合包 |
| 其他公共依赖 | 265,469 B | 282,468 B |
| index | 187,783 B | 196,456 B |
| **合计** | **1,146,347 B** | **776,247 B** |

公共入口减少 **32.29%**。

### 主要优化措施

| 发现 | 处理方式 |
|---|---|
| Base UI、Radix UI 被强制打入公共包 | 取消全量强制合包，按依赖关系拆分 |
| TanStack Table 等模块进入所有页面 | 公共包限定为 Router、Query 及对应核心模块 |
| 公共导航提前加载通知、个人菜单、系统更新 | 按登录状态和管理员身份动态加载 |
| 通知与富文本依赖带入 Markdown、KaTeX | 通知面板和首页 Markdown 按需加载，HTML 继续使用隔离渲染组件 |
| 首页同时引用两套站点门面 | 根据 `surface` 分别懒加载 |
| 模型广场卡片视图提前加载表格、对比弹窗 | 首次需要时加载，并保留对比弹窗筛选状态 |
| 图标目录携带大量无用元数据 | 构建时仅保留图标 ID 和有效变体标记 |
| 顶部导航间接引用侧栏图标库 | 拆出独立的顶部链接转换模块 |

现有公开路由、TanStack Router 生产自动分包、语言包动态加载和语言切换逻辑均保留。没有新增依赖。

## 三、验证结果

以下命令均在 `web/` 下执行。

| 验证命令 | 实际结果 |
|---|---|
| `bun run typecheck` | ✅ `No type errors in 1,943 files across 2 projects` |
| `bunx vitest run src/features/apiduo-coding-plan/admin/__tests__ src/i18n/__tests__/apiduo-locales.test.ts` | ✅ 4 个测试文件，100 项通过 |
| 扩展 Vitest 回归测试 | ✅ 72 个测试文件，1,072 项通过 |
| `bun run build` | ✅ `ready built in 3.75s` |
| 对本次改动文件执行 `oxlint` | ✅ 退出码 0 |
| 对本次改动文件执行 `oxfmt --check` | ✅ 18 个 TS/TSX 文件全部通过 |
| `git diff --check -- .` | ✅ 无输出 |
| `bun run lint` | ⚠️ 223 个错误、89 个警告，与基线一致 |
| `bun run copyright:check` | ⚠️ 1,334 个缺头、27 个需更新，与基线一致 |

新增的 8 个订阅运维测试全部通过，覆盖列表加载与空态、游标分页与失败重试、订阅切换、Gate 确认与请求、服务端生成操作 ID、失败响应、核销校验、零额度核销及 409 冲突刷新等行为。

扩展回归覆盖 Coding Plan、模型广场、导航应用、图标加载、通知组件、系统更新及相关 Hooks。

### 国际化

7 个 `apiduo` 语言文件各新增 **29 个 key**，共 203 条翻译。逐项比对结果显示每种语言均为 `29 added, 0 changed`。

- 英文 value 与英文原文 key 一致。
- 简体中文、繁体中文、法语、日语、俄语、越南语均已覆盖。
- `web/src/i18n/locales/*.json` 无改动。
- `apiduo-locales.test.ts` 全部通过。

## 四、改动文件清单

共 **25 个文件**，其中新增 5 个，修改 20 个。以下均为相对 `web/` 的路径。

### 订阅运维

| 文件 | 变更 |
|---|---|
| `src/features/apiduo-coding-plan/admin/coding-plan-subscription-ops-section.tsx` | 新增运维区块、列表、Gate 表单 |
| `src/features/apiduo-coding-plan/admin/coding-plan-resolution-dialog.tsx` | 新增核销对话框 |
| `src/features/apiduo-coding-plan/lib/subscription-ops.ts` | 新增表单校验 schema |
| `src/features/apiduo-coding-plan/admin/__tests__/coding-plan-subscription-ops-section.test.tsx` | 新增交互测试 |
| `src/features/apiduo-coding-plan/admin/coding-plan-settings-section.tsx` | 挂载运维区块 |
| `src/features/apiduo-coding-plan/api.ts` | 新增三个管理端 API |
| `src/features/apiduo-coding-plan/types.ts` | 新增请求与响应类型 |

### 首屏性能

| 文件 | 变更 |
|---|---|
| `rsbuild.config.ts` | 调整公共分包及图标目录解析 |
| `src/components/layout/components/public-header.tsx` | 延迟加载登录后组件 |
| `src/features/home/index.tsx` | 首页富文本按需加载 |
| `src/features/apiduo-coding-plan/landing/surface-home.tsx` | 两套门面独立加载 |
| `src/features/apiduo-coding-plan/landing/__tests__/coding-plan-landing.test.tsx` | 补充门面回归测试 |
| `src/features/pricing/index.tsx` | 表格、对比弹窗懒加载 |
| `src/features/pricing/__tests__/plaza-wide.test.tsx` | 补充对比弹窗状态保持测试 |
| `src/features/nav-apps/lib/top-link.ts` | 新增轻量顶部导航模块 |
| `src/features/nav-apps/lib/render.ts` | 保留原导出并分离顶部导航依赖 |
| `src/hooks/use-top-nav-links.ts` | 使用轻量模块 |
| `src/lib/lobe-icon.tsx` | 使用精简的图标元数据 |

### 国际化

`src/i18n/apiduo/{en,zh,zh-TW,fr,ja,ru,vi}.json` 共 7 个文件。

## 五、遗留问题

1. **全量版权检查尚未通过。** 已将基线 `c4fb3144f` 的源码单独取出执行相同检查，确认 1,361 个待处理文件的名单完全一致。新增 5 个文件均已带 AGPL 版权头，独立检查结果为 `added 0, updated 0`。保留了原有检查规则，未批量改写无关文件。
2. **全量 lint 尚未通过。** 基线与当前工作区均为 223 个错误、89 个警告，排序后的诊断逐条一致。本次涉及文件通过独立检查。
3. 构建仍有两个既有 TanStack Router 测试文件未导出 `Route` 的警告，未影响构建。
4. 体积结果来自本地生产构建和浏览器冷加载。实际线上 transfer、DCL、不同登录身份及生产模型目录下的最终收益尚未实测。运维写接口通过模拟 API 验证，未对真实订阅执行核销或 Gate 重建。

本次操作仅修改 `web/`，未执行 Git commit、push 或生产部署，未修改 `.apiduo/merge-budget.txt`、Go 文件、`deploy/` 和 `docs/`。