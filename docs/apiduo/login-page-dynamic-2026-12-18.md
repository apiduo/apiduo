# 登录页动态科技化改造（多供应商 / 多渠道 / 多模型聚合 · 2026-12-18）

用 Codex（`agent-cast` 调度，session `01a2858c-3c88-7373-b0d2-b70a106063e8`，2 轮：初稿 + 布局返工）把 apiduo 登录页 hero 改造成动态「聚合网络」可视化。仅改自有文件 `web/src/features/apiduo-login/{index.tsx,skins.css}`，未改 `styles/apiduo-tech.css`、未新增依赖、未新增 i18n 文案键、未改登录表单逻辑。

## 聚合网络设计

### 结构（桌面三列 stage，共 256px 高面板）

```
.al-flow (590×256, 正常文档流)
├── .al-flow__stage (grid 98px | 1fr | 98px, 175px)
│   ├── .al-flow__providers  — 左列 7 个供应商节点（OpenAI / Anthropic / Gemini / DeepSeek / Qwen / Grok / Mistral）
│   │     徽标(两字母) + 名称 + 呼吸在线点，7 行 × 25px，按 --al-i 错开 0.8s 依次高亮
│   ├── .al-hub              — 中列 360×175
│   │     ├── svg.al-flow__map (viewBox 0 0 360 175)
│   │     │     7 条入站虚线路径从各供应商行中心汇聚到网关中心 (180, 87.5)，
│   │     │     再扇出到 5 个模型行中心；每条路径带一个 SVG animateMotion 数据包光点
│   │     │     （dur 5.6s，begin 依次 -0.8s，沿路径真实运动）
│   │     └── .al-node--core — 54px 圆形网关核心（站点 logo + 双层旋转轨道 + 径向脉冲环 + 呼吸光晕）
│   └── .al-models           — 右列 5 个模型出站胶囊：GPT-5.2 / Claude / Gemini / DeepSeek / Qwen（5 行 × 35px）
├── .al-flow__row (26px)     — 保留模板钩子：你的应用 → 统一路由 → 40+ 模型（含 al-node i.a/i.c、al-rail、al-spark）
└── .al-flow__foot (26px)    — POST /v1/chat/completions · 200 · SSE · 右对齐多渠道遥测 CH·01 / CH·02 / CH·03
```

模型出站列复用 `.al-models` 类名并移入右列（原先 hero 底部独立一行模型胶囊，改由右列出站节点承担，不再重复占用纵向空间）。

### 动态元素清单

| 动画名 | 作用元素 | 周期 | 实现方式 |
|---|---|---|---|
| `al-dash` | SVG 入站/出站虚线路径 `stroke-dashoffset` | 3s linear | 沿路径流动的虚线 |
| `animateMotion` | 7 个 SVG `<circle>` 数据包光点 | 5.6s，错开 begin | 沿真实 SVG path 移动，带描边光晕 |
| `al-orbit` | 核心 `::before` 实线轨道 / `::after` 虚线轨道 | 8s / 24s 反向 | 旋转（transform） |
| `al-wave` | 核心 `i` 径向扩散环 | 4s ease-out | scale + opacity 扩散 |
| `al-pulse` | 7 个供应商在线点 | 5.6s，按 `--al-i` 错开 -0.8s | opacity + scale |
| `al-link` | 供应商徽标 / 核心 logo | 5.6s / 4s，按 `--al-i` 错开 | 轻微缩放 + 明暗（opacity/scale） |
| `al-shimmer` | `.al-grad` 标题渐变 | 8s ease-in-out | `background-size: 220%` + `background-position` 流光 |
| `al-grid` | `.al-bg__grid` 及其 `::before` 点阵 | 18s linear | 背景位置缓慢漂移（网格 + 32px 点阵） |
| `al-float` | `.al-bg__orb--a/b/c` 三个背景光球 | 14s / 18s / 21s，错开 | translate3d + scale + opacity 漂浮 |
| `al-drift` | 8 个 `.al-star` 漂浮星点 | 11s / 15s | translate + opacity |
| `al-scan` | `.al-card::after` 卡片顶部扫描光条 | 7s ease-in-out | translateX 扫过卡片顶边 |

全部使用 `transform` / `opacity` / `stroke-dashoffset` / `background-position` / SVG motion，无大范围 filter 动画、无高频强闪。装饰覆盖层 `pointer-events: none`；`prefers-reduced-motion: reduce` 下统一 `animation: none !important` 并隐藏 SVG 数据包与核心脉冲环（保留静态网络图）；`prefers-contrast: more` 下路径描边与遥测文字改用 `--al-ink`。

### 兼容性与约束

- 保留 `apiduo-tech.css` 直接覆盖的全部钩子：`.apiduo-login`、`.al-bg__orb--a/b/c`、`.al-bg__grid`、`.al-bg__vig`、`.al-grad`、`.al-eyebrow i`、`.al-card`、`.al-flow`、`.al-node i.a/i.c`、`.al-node--core`、`.al-rail`、`.al-spark`、`.al-models`。
- 新增颜色全部来自 `--al-accent`、`--al-ink`/`--al-ink2`/`--al-ink3`、`--al-line`、`--al-field`、`--al-surface` 与 `color-mix()`/透明叠加，无写死深浅色值。
- 移动端 ≤920px 保留隐藏 hero + 显示 masthead，`al-flow` 隐藏网络图；500×667 实测无横向溢出。
- 保留注册入口可见性（14px、`--al-ink2`、强调下划线）与全部表单字段/逻辑。

## Codex 协作与复核

- 第 1 轮：Codex 初稿把供应商列、SVG、旧 `al-flow__row` 全部用绝对定位叠在 133px 高的 `al-flow` 上；主调度构建后实测几何发现 7 个 21px 节点挤在 79px 容器、SVG 150px 被裁切、遥测文字被压住（截图 `dyn1-classic-light-1440.png`）。
- 第 2 轮（同 thread resume）：Codex 重构为 `al-flow__stage` 三列 grid（98px | 360px | 98px，175px）+ 正常文档流的 `al-flow__row` 26px + `al-flow__foot` 26px，面板总高 256px；SVG 采用 `viewBox 0 0 360 175` 并让路径端点对齐三列行中心；主调度实测矩形几何无重叠、`scrollHeight == innerHeight == 723`。

## 验收

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,845 文件 / 2 projects） |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 2 文件 23 例全过 |
| `oxfmt --check src/features/apiduo-login/index.tsx` | 通过 |
| `oxlint -c .oxlintrc.json src/features/apiduo-login/index.tsx` | 0 error 0 warning |
| `go run ./tools/markercheck` | 通过 |
| `git diff --check -- web/src/features/apiduo-login/ web/src/i18n/apiduo/` | 无输出 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |

## 浏览器视觉实测（bsk，1440×723 可视区）

- **几何（classic 浅色）**：`.al-flow` 590×256；stage、providers、hub、models 都在各自网格列内（top 9 / 宽 98 / 360 / 98 / 高 175），`al-flow__row` top 190、`al-flow__foot` top 221，无重叠；核心圆 54px 居中（top 70）。
- **动效运行确认**：`.al-grad`→`al-shimmer`(8s)、`.al-bg__grid`→`al-grid`(18s)、`.al-bg__orb--a`→`al-float`(14s)、`.al-star`→`al-drift`、`.al-provider em`→`al-pulse`(5.6s)、`.al-flow__map path`→`al-dash`(3s)、核心 `::before`→`al-orbit`、卡片 `::after`→`al-scan`；SVG 数据包坐标 1.2s 内从 `[491,439]` 移动到 `[564,391]`。
- **classic 浅色 / 深色 1440×723**：首屏完整无纵向滚动（`scrollHeight == innerHeight == 723`），无横向溢出；聚合面板三列对齐、底部链路与 CH·01–03 遥测清晰。
- **classic 浅色 / 深色 500×667 移动端**：`scrollWidth == innerWidth == 500`、`scrollHeight == 667`；登录卡与 masthead 完整。
- **模板兼容**：玻璃拟态（glass）浅/深、科技风（tech-aurora）浅/深桌面登录页均正常（`scrollHeight == 723`），聚合面板配色随模板令牌变化且无冲突。
- 实测后已恢复 `classic` 模板并清除本地主题模式偏好（`/api/appearance` 返回 `template: "classic"`）。

截图目录：`docs/apiduo/visual-login-dynamic-2026-12-18/`

- `dyn2-classic-light-1440.png` / `dyn2-classic-dark-1440.png`
- `dyn2-classic-light-mobile.png` / `dyn2-classic-dark-mobile.png`
- `dyn2-glass-light-1440.png` / `dyn2-glass-dark-1440.png`
- `dyn2-tech-aurora-light-1440.png` / `dyn2-tech-aurora-dark-1440.png`
- `dyn1-classic-light-1440.png`（第 1 轮布局损坏的返工前证据）

## 未验证 / 残余风险

- 仅截图 classic / glass / tech-aurora 三套模板；其余 10 套模板走同一 `--al-*` 映射，未逐套截图。
- bsk 窗口最小宽度 500px，≤460px 的真实窄屏（375/390）未专项截图；该断点沿用既有响应式规则。
- `prefers-reduced-motion` 的清理由 CSS 规则保证（`animation: none !important`），未在浏览器中实际切换系统动效偏好验证。
- 7 个 SVG 数据包 + 轨道/扫描/网格等纯 CSS 动效在低端设备上的帧率未实测；均为合成层友好属性，无大面积 filter 动画。
