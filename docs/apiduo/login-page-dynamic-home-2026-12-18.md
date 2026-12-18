# 登录页动态层再优化：参照 tokenhublink.cn/home（2026-12-18 05:22–05:38）

用户指出 `https://tokenhublink.cn/home` 有动态效果，要求再参照优化登录页。用 bsk 打开参考站实测其 hero 的动态构成，再在登录页（`features/apiduo-login/{index.tsx,skins.css}`）补齐对应动态层，全部消费 `--al-*` 令牌，兼容 13 套站点模板。

## 一、参考站实测（bsk，1440×723）

/home 主体在 same-origin iframe（`/landing/tokenhublink/index.html`）内：57 个 SVG、2 个运行中的动画、0 个 canvas。逐项拆出：

| 动态元素 | 参考实现 |
|---|---|
| hero 背景 weave | SVG `viewBox 0 0 1050 580`、`#filaments` 26 条贝塞尔曲线（`M -20 {410+i*5} C 215 {505-i*6} 205 {65+i*18} 484 {128+i*11} S 838 {380+i*6} 1100 {-35+i*14}`），横向渐变描边 `stroke: url(#fade)`、`stroke-width .85`、绝对定位 `left:32% / width:68% / height:96%`、`opacity .46` |
| 底部能力滚动带 | `.ticker` 全宽条（`height 49`、`border-block`、`--paper2` 底），`.track` 两份列表，`animation: slide 72s linear infinite reverse`，`translateX(-50%)` 无缝；左右 2% 渐变遮罩；`li::before` 圆点；`:hover` 暂停；右侧 `#motion` 按钮切 `body.paused` 暂停/继续 |
| 品牌跑马灯 | 第二条 `.track`，`slide 55s linear infinite`（正向） |
| 卡片 3D 倾斜 | `.panel-tilt { perspective: 1100px }`，`pointermove`（rAF 节流）写 `--mx/--my` 百分比，`transform: translateY(-4px) rotateX(-5*y) rotateY(6*x)`，`transition .13s ease-out`；`prefers-reduced-motion` / 触屏（`pointerType==='touch'`）禁用 |
| 卡片指针聚光 | `.panel-tilt.moving .panel::after` 径向渐变 `radial-gradient(260px at var(--mx) var(--my), soft, transparent 68%)`，`opacity .22s ease-out` |
| live 状态点 | `.kicker:before/.live:before` 9px 圆点 + 5px 同色柔环 |
| 其余 | 按钮 hover `translateY(-2px)` + 阴影；`prefers-reduced-motion` 下 `* { transition: none }` 且跑马灯降速到 100s |

参考站没有 canvas/JS 粒子，连续的「动」主要来自两条跑马灯 + 指针驱动的倾斜/聚光 + 大量低透明度纤维曲线。

## 二、登录页落地

### 1. weave 光纤束（`.al-flow__weave`）

- `index.tsx` 新增 `WEAVE_FIBERS`（26 条，复用参考站曲线公式），SVG `viewBox='0 0 1050 580' preserveAspectRatio='none'`，放在 `.al-flow__stage` 最底层（z-index 0，DOM 在 providers / hub / 连线 map 之前）。
- 基点路径 `stroke='url(#al-weave-fade)'`（SVG 属性，避免 CSS 相对 URL 解析问题），渐变用 `currentColor` 四段（0 → .72 → 1 → .7），`.al-flow__weave { color: var(--al-accent); opacity: .4; left: 28%; width: 74%; height: 100% }`。
- 每 4 条挑一条（`index % 4 === 1`，共 7 条）叠加流光路径 `.al-fiber--flow`：`pathLength={100}` 归一化 + `stroke-dasharray: 11 89` + `@keyframes al-fiber-flow { to { stroke-dashoffset: -100 } }`，按 `index % 3` 取 `--al-accent / --al-accent-2 / --al-accent-3` 三色，时长 7.5s / 9.5s / 11.5s、错峰 `-index*0.55s`；`vector-effect: non-scaling-stroke` 保证拉伸后线宽不变。
- ≤1180px 与 `.al-flow__map` 一同隐藏；`prefers-reduced-motion` 隐藏流光路径。

### 2. 底部能力滚动带（`.al-ticker` 替换原 `.al-flow__foot`）

- 固定底栏 `height: var(--al-ticker-h)`（38px，`max-height: 640px` 降为 34px），顶边 1px 混色描边 + 顶部中央 12% 渐隐高光线，玻璃底 `color-mix(--al-bg 80%, --al-surface)` + `backdrop-filter: blur(14px)`。
- 结构：`.al-ticker__belt`（`aria-hidden`，左右 3% 渐变 mask）→ `.al-ticker__track`（`width:max-content`，`animation: al-ticker-slide 48s linear infinite reverse`）→ 两份相同的 `<ul>`（`TICKER_LOOPS = ['primary','clone']`，`translate3d(-50%,0,0)` 无缝；`gap: 26px` + `ul padding-left: 26px` 保证首尾间距一致）。
- 条目 16 个（`TICKER_ITEMS`）：
  - 协议遥测（`kind: 'code'`，等宽字体）：`POST /v1/chat/completions`、`POST /v1/images/generations`（不含已按需求移除的 `/v1/video/generations`）；
  - 能力词（`kind: 'cap'`，圆点 + 文案，`data-tone` 取模态色）：文本生成 / 图片生成 / 视频生成 / 多模态理解 / 函数调用 / 流式输出 / 结构化输出 / 长上下文 / 向量化 / 重排序 / 图像理解 / 批量推理 / 图片编辑；
  - 状态遥测（`kind: 'live'`）：`200 OK · SSE · CH·01 CH·02 CH·03`，圆点带 `al-live-ring` 扩散环。
- 交互：`:hover` 暂停（`.al-ticker__belt:hover .al-ticker__track`）；右下 `.al-ticker__toggle` 按钮切 `data-ticker-paused` 并切换暂停/继续图标与文案（`aria-pressed` + `aria-label` 「暂停滚动 / 继续滚动」）。≤500px 只保留图标（`span` 隐藏，aria-label 保留）。
- 布局：`.apiduo-login` 底部 padding 改为 `calc(var(--al-ticker-h) + 12px)`，为 fixed 底栏留安全区；1440×723 实测 main top 28 → bottom 629、foot 642–661、ticker top 685（间距 24px），无滚动、无溢出。
- i18n：7 个 `i18n/apiduo/*.json` 各补 11 个键（Text generation / Image generation / Video generation / Multimodal understanding / Reranking / Long context window / Batch inference / Image editing / Pause / Pause scrolling / Resume scrolling）；复用的能力键（Function calling / Streaming / Structured output / Embeddings / Vision / Continue）走上游语言包。

### 3. 卡片指针聚光（`.al-card__glow`）

- `.al-card` 加 `isolation: isolate`；首个子元素 `<span class='al-card__glow'>`：`position:absolute; inset:0; z-index:-1`（在卡片自身玻璃底之上、表单内容之下，不拦截交互），`radial-gradient(280px circle at var(--al-mx) var(--al-my), accent 20%, transparent 68%)`，默认 `opacity:0`，`@media (hover:hover)` 下 `.al-card:hover` 淡入（.28s）。
- 坐标由 `pointermove` 写入卡片 `--al-mx/--al-my`（px）。登录卡片本身**不做 3D 倾斜**：参考站倾斜的是只读统计面板，登录表单含输入框/下拉/焦点环，倾斜会让点击目标与文字轻微漂移；改为「卡片聚光 + 背景视差」保留同样的指针跟随感。

### 4. 指针视差（`.al-flow__stage`）

- `pointermove`（非触屏）同步写根元素 `--al-px/--al-py`（-0.5..0.5）；`.al-flow__stage { translate: calc(var(--al-px)*14px) calc(var(--al-py)*9px); transition: translate .55s cubic-bezier(.22,1,.36,1) }`，指针离开清零。直接写变量而不用 rAF：每次只写 4 个样式变量并读 2 个静态矩形，且在后台/隐藏标签页也能同步生效（rAF 在 hidden tab 不触发）。
- 全部动效在 `prefers-reduced-motion: reduce` 下停用：隐藏光纤流光、隐藏暂停按钮与卡片聚光、`translate: none`、`animation: none` 关掉跑马灯；`prefers-contrast: more` 加深底栏顶边。

## 三、验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,847 文件 / 2 projects） |
| `oxlint` login index | 0 warnings / 0 errors |
| `oxfmt --check`（index.tsx / skins.css / 7 个 i18n overlay） | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 3 文件 57 例全过（含 7 语言 overlay 覆盖校验） |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |

### 浏览器实测（bsk，`localhost:39047/sign-in`，匿名）

- **classic 1440×723**：`scrollWidth == 1440`、`scrollHeight == 723`；`.al-main` [496,28,448,601]、`.al-foot` 642–661、`.al-ticker` 685–723（高 38）、`.al-ticker__toggle` 1361–1440 宽 79；`.al-ticker` `scrollWidth - clientWidth == 0`；`document.body.innerText` 不含 `/v1/video/generations`。
- **动画运行**：`document.getAnimations()` 83 个；`al-ticker-slide` 48s / running，`.al-ticker__track` 宽 3546px（半程 1773px → 约 37px/s，与参考站 37.5px/s 相当）；`al-fiber-flow` 7 条（dur 9500ms 等）running；光纤 33 条路径（26 基点 + 7 流光）。
- **暂停按钮**：点击 `.al-ticker__toggle` 前 `aria-pressed=false` / 文案「暂停」/ `animation-play-state: running`；点击后 `data-ticker-paused="true"`、`aria-pressed=true`、文案「继续」、`aria-label` 变「继续滚动」、`playState` paused；再次点击恢复 running；悬停 `.al-ticker__belt` 时 `playState` paused。
- **指针视差**：向根元素派发 `pointermove(clientX 300, clientY 200, pointerType mouse)` 后 `--al-px=-0.292`、`--al-py=-0.223`，`.al-flow__stage` 计算样式 `translate: -4.088px -2.007px`（= 14×-0.292 / 9×-0.223）。
- **卡片聚光**：`hover` 卡片中心后 `:hover` 命中、`.al-card__glow` `opacity: 1`、`background-image` 为 `radial-gradient(280px at 224px 196px, accent 20%, transparent 68%)`，`--al-mx/--al-my` 与指针位置一致；截图可见柔和聚光。
- **移动 500×667（emulate）**：`scrollWidth == 500`、`scrollHeight == 667`；`.al-flow` hidden；`.al-ticker` 629–667（高 38）、按钮 37×37 仅图标（`span` display none，aria-label 保留）；无横向溢出。
- **模板联动**：临时切 `body[data-ap-template='glass']` + 去掉 `dark`：`--al-accent #6366f1` / `--al-accent-2 #0ea5e9` / `--al-accent-3 #ec4899` / `--al-bg #eef1ff`，weave 紫青粉三色流光、底栏白玻璃底与能力圆点均正常（截图 `glass-light-1440.png`）；测试后还原 `body` 无属性、`html.font-inter.dark`，`/api/appearance` 始终为 classic。

截图目录：`docs/apiduo/visual-login-dynamic-home-2026-12-18/`

- `classic-1440.png`（默认整页）
- `classic-card-spotlight-hover-1440.png`（鼠标悬停卡片聚光）
- `classic-mobile-500.png`
- `glass-light-1440.png`
- `crop-ticker.png` / `crop-weave-right.png`（局部放大）

## 四、残余 / 未验证

- `prefers-reduced-motion: reduce` 与 `prefers-contrast: more` 由 CSS 声明保证，未在浏览器中切换系统偏好实测（暂停按钮/流光/聚光/跑马灯/视差均有显式规则）。
- 仅在 classic 暗色、classic 移动端、glass 浅色下截图；其余 11 套模板走同一 `--al-*` 映射未逐套截图。
- 参考站卡片 3D 倾斜未移植到登录卡片（原因见 §二.3）；如需倾斜可后续在 `prefers-reduced-motion: no-preference` 且非输入聚焦时再加。

## 后续修正（2026-12-18，Codex 复核后）

上文记录的实现已按独立复核调整：暂停按钮移除 `aria-pressed`/`aria-label`，可见文字改用「暂停滚动 / 继续滚动」（≤500px 改 sr-only 保留可访问名称）；卡片聚光中心 20% → 8%（保 AA）；滚动带按可视宽度动态重复份数（≥1920 补 2 份）；reduced-motion 停播后保留一份可横向滚动列表；≤560px 高隐藏聚合网络两侧；焦点环改 `--al-ink` 并内缩。详见 `docs/apiduo/login-page-codex-review-fixes-2026-12-18.md`。
