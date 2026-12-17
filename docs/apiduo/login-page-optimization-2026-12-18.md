# 登录页优化（Codex · 2026-12-18）

用 Codex（`agent-cast` 调度，session `01a28581-2d07-75f2-8d47-54bad1c1030a`，2 轮：清理 + 视觉精修）优化 apiduo 登录页，改动仅涉及自有文件 `web/src/features/apiduo-login/{index.tsx,skins.css}`，未改动上游文件、`styles/apiduo-tech.css` 或登录逻辑。

## 第 1 轮：清理旧皮肤时代死代码 + 基础可访问性

- 删除 `index.tsx` 中旧六套皮肤遗留、现已永远 `display:none` 的隐藏 DOM：
  - `al-term`（命令行示例）、`al-notes`（编号说明）、`al-points`（口语要点）
  - 永远隐藏的 `al-bg__floor`
- 删除 `skins.css` 对应死样式（`.al-term*`、`.al-notes`、`.al-note*`、`.al-points`、`.al-dot`、`.al-caret`、`@keyframes al-blink`、`.al-bg__floor`）以及无 DOM 使用的 `.al-nav__status`、`.al-nav__skin`（含 920px 媒体查询内规则）
- 更新文件头与字段注释：删除「六套皮肤」「aurora 皮肤」等过时描述，改为「单一基底样式 + 站点模板 `--al-*` 令牌接管」
- 增加：卡片 1px 细描边（基于 `--al-line`）；链接/按钮/输入/checkbox 统一 `focus-visible`；主按钮 `:active` 反馈；`prefers-reduced-motion` 覆盖所有动画/过渡
- 文件行数：`index.tsx` 323 → 211；`skins.css` 963 → 808

## 第 2 轮：视觉精修（保持全部 `--al-*` 令牌契约，纯 CSS）

- **Hero 标题**：收紧字距与行距（`line-height: 1.08`、`letter-spacing: -0.035em`），hero 最大宽度 590px，导语限宽 520px
- **模型列表**（`al-models`）：由一行浅灰小字改为轻量胶囊标签（`--al-field` 半透明底 + `--al-line` 边框 + `--al-ink2` 文字），隐藏旧分隔点 `i`
- **请求链路**（`al-flow`）：表面改用 `--al-surface` 半透明混色 + 顶部内高光；`al-node` 增加内描边；保留 `al-node i.a/i.c`、`al-rail`、`al-spark`、`al-flow__foot` 等模板依赖钩子
- **登录卡片**：叠加基于 `--al-accent` 的柔和环境阴影、顶部细渐隐高光线（`::before`，基于 `--al-accent`）；标题 24px、元信息/副标题间距调整；保留模板对 `--al-card-shadow` 与 `.al-card` 边框的覆盖
- **表单控件**：输入框 hover 边框与底色反馈；focus-visible 合并为单层 ring（`outline: none` + 3px `color-mix(--al-accent 20%)` box-shadow）；`:-webkit-autofill` 使用 `--al-field`/`--al-ink`；主按钮 hover 阴影与过渡；次要按钮最小高度 44px + hover 表面反馈；链接 hover
- **移动端**（≤920）：masthead 增加描边/半透明表面/内高光；原有 ≤460px 内边距与 16px 输入字号保留
- **可访问性**：清理 `prefers-reduced-motion` 中已删除的 `.al-caret`；过渡均在 reduced-motion 下被 `!important` 规则禁用；未新增文案与翻译键，未改变标题层级

## 兼容性

- 未改 `web/src/styles/apiduo-tech.css`：`body .apiduo-login`（全部模板）与 `body:not([data-ap-template])`（classic）仍向登录页注入同一组 `--al-*` 变量
- 新增描边/阴影/高光全部来自 `--al-accent`、`--al-line`、`--al-field`、`--al-surface`、`--al-ink`、`--al-ink2` 与 `color-mix()`/透明叠加，无写死的浅色或深色值
- 保留 `al-card__foot` 注册入口 14px / `--al-ink2` / 强调色下划线的可见性

## 验收

| 命令 | 结果 |
|---|---|
| `cd web && bun run typecheck` | 0 错（1,843 文件 / 2 projects） |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 2 文件 23 例全过 |
| `oxfmt --check src/features/apiduo-login/index.tsx` | 通过 |
| `oxlint -c .oxlintrc.json src/features/apiduo-login/index.tsx` | 0 error 0 warning |
| `go run ./tools/markercheck` | 通过 |
| `git diff --check -- web/src/features/apiduo-login/ web/src/i18n/apiduo/` | 无输出 |
| 死代码自查 `grep -nE '\bal-term\b\|al-notes\|al-points\|al-nav__skin\|al-nav__status\|al-bg__floor\|al-caret'` | 无输出（合法 `.al-terms` 保留） |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |

## 浏览器视觉实测（bsk）

- classic 浅色 / 深色，1440×723 可视区：首屏完整无滚动（`scrollHeight == innerHeight == 723`）；模型胶囊标签、链路卡片内高光、卡片顶部渐隐高光线正常
- classic 浅色 / 深色，500×667 移动端布局：masthead 品牌区 + 卡片完整、无横向溢出（`scrollWidth == innerWidth == 500`）
- 玻璃拟态模板（`glass`）浅色 / 深色，1440：`data-ap-template=glass` 下登录页仍走模板令牌，浅色卡片与深色磨砂卡均正常
- 实测后已恢复 `classic` 模板并清除本地主题模式偏好（`/api/appearance` 返回 `template: "classic"`）

截图目录：`docs/apiduo/visual-login-opt-2026-12-18/`

- `opt2-classic-light-1440.png` / `opt2-classic-dark-1440.png`
- `opt2-classic-light-mobile.png` / `opt2-classic-dark-mobile.png`
- `opt2-glass-light-1440.png` / `opt2-glass-dark-1440.png`
- `classic-light-1440.png` / `classic-dark-1440.png`（第 1 轮清理后、视觉精修前基线）

## 未验证 / 残余风险

- 仅对 classic 与 glass 模板做了登录页截图；其余 11 套模板走同一 `--al-*` 映射，未逐套截图
- 未对 ≤460px（真实 375/390 宽）做专项截图：bsk 窗口最小宽度为 500px；≤460px 只沿用既有规则（输入字号 16px、卡片内边距缩小）
- `overflow: hidden` 用于卡片圆角裁切顶部高光线，若后续 `UserAuthForm` 在卡片内加入绝对定位浮层需复核
- `:-webkit-autofill` 使用半透明 `--al-field` 背景填充，个别浏览器下仍可能有轻微底色差异
