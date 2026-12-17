# 登录页改版：参考 tokenhublink.cn · 新 Slogan「一key用世界模型」（2026-12-18）

按 tokenhublink.cn 登录页实测规格重做 apiduo 登录页：居中单栏、深空藏蓝 + 青绿玻璃卡片、渐变标题；采用新 Slogan「一key用世界模型」，并把「多供应商 / 多渠道 / 多模型聚合」动态网络改为不占布局高度的全屏背景层。

实施方式：`agent-cast` 调度 Codex（session `01a2859d-8a9e-7263-8e74-1e40e5483ce9`）完成首轮结构改写；因上游容量中断导致产物残缺（CSS 被压成单行、旧样式残留、i18n 键写到 `translation` 之外、`apiduo-tech.css` 只改了一半、SVG 缺出站线路），主调度补齐并重写了 `skins.css`、`index.tsx`、`apiduo-tech.css` 登录段，修复 7 个 i18n overlay 结构并完成构建与浏览器实测。

## 一、参考站（tokenhublink.cn 登录页）实测要点

| 项 | 参考实测值 |
|---|---|
| 页面背景 | `#020617` + 渐变 `linear-gradient(to bottom right, #020617, #0f172a, #020617)` |
| 光球 | 右上 `rgba(45,212,191,0.2)`、左下 `rgba(20,184,166,0.15)`、居中 `rgba(94,234,212,0.1)` |
| 网格 | 64px 间距 1px 细线 `rgba(20,184,166,0.03)` + 稀疏星点 |
| 内容列 | 居中单列 `max-width: 448px` |
| Logo | 64×64、圆角 16px、白底 tile、青色发光阴影 |
| H1 | 30px / 700、居中、渐变色文字 `#0d9488 → #14b8a6` |
| 副标题 | 14px `#94a3b8` |
| 卡片 | `rgba(30,41,59,0.7)`、`backdrop-filter: blur(24px)`、1px `rgba(51,65,85,0.5)` 边框、16px 圆角、32px 内边距 |
| 输入框 | 44px 高、`#1e293b` 底、`#475569` 边、12px 圆角、14px 字、左侧图标 |
| 主按钮 | 44px 高、`linear-gradient(to right, #14b8a6, #0d9488)`、12px 圆角、白字 + 柔光 |
| 链接 | 「忘记密码?」`#2dd4bf` 14px / 500 |

## 二、落地结果

### 布局（`features/apiduo-login/index.tsx` + `skins.css`）

- 整页 flex 垂直居中：`.al-logo` 64×64 白色圆角 tile → `h1.al-title` 单行渐变 Slogan → `.al-lede` 副标题 → `.al-card` 玻璃卡片 → `.al-foot` 版权。
- 卡片标题「欢迎回来」/「登录您的账户以继续」居中；删除旧的 SECURE CHANNEL / ONLINE 元信息行与旧左右分栏 hero。
- 表单保留上游 `UserAuthForm` 不动，仅样式化：44px 输入框（左侧用户 / 锁图标、青色单层焦点环、hover、autofill）、青色「忘记密码?」、青绿渐变提交按钮（hover / active / disabled）、OAuth 次要按钮、分隔线文本贴底、checkbox、LegalConsent、TermsFooter、注册入口（保持 14px / `--al-ink2` / 下划线强调）。
- 顶栏 `.al-top` 只保留右上角文档链接（绝对定位，不占纵向空间）。
- 卡片顶边渐隐高光线 + 7s 缓慢扫描光条；`.al-grad` 标题渐变 8s 流光。

### 新 Slogan 与文案（7 个 `i18n/apiduo/*.json`）

- H1：`One key, use world models` → zh `一key用世界模型`（zh-TW 同文；fr/ru/ja/vi 分别翻译）
- 副标题：`Multi-provider, multi-channel, multi-model aggregation` → zh `多供应商 · 多渠道 · 多模型聚合`
- 卡片：`Welcome back` / `Sign in to your account to continue` → zh `欢迎回来` / `登录您的账户以继续`
- 删除旧键 `One key,` 与 `access to every model`（仅登录页使用）。

### 背景聚合网络（不占布局高度）

- `.al-flow` 固定全屏背景层（`pointer-events:none`，`z-index:0`）：
  - 左列 7 个供应商胶囊（OpenAI / Anthropic / Gemini / DeepSeek / Qwen / Grok / Mistral），带两字母徽标 + 呼吸状态点，按 `--al-i` 错开 0.8s 高亮；
  - 右列 5 个模型胶囊（GPT-5.2 / Claude / Gemini / DeepSeek / Qwen）；
  - 内联 SVG `viewBox 0 0 1440 900` (`preserveAspectRatio='xMidYMid slice'`)：7 条入站 + 5 条出站虚线曲线汇聚/扇出于中心 `(720,450)`，每条路径配 `<animateMotion>` 数据包光点（不同 dur / begin）；
  - 中央 `.al-hub` 640px 同心轨道环（外层虚线 70s、中间实线 46s 反向、内层虚线 30s 反向 + 26px 模糊光晕呼吸）；`@media (max-width:1180px)` 隐藏侧列与 SVG，`≤920px` 隐藏整个 `.al-flow`；
  - 底部 `.al-flow__foot` 细遥测行 `POST /v1/chat/completions · 200 · SSE · CH·01 CH·02 CH·03`（`max-height:640px` 隐藏）。
- 背景装饰：3 个模糊青绿光球 18/22/26s 漂浮、64px 网格 24s 漂移、16 颗星点闪烁（4.6–6.4s，错开延迟）。

### 令牌与模板

- `styles/apiduo-tech.css`：`body:not([data-ap-template])` 改为固定 tokenhublink 参考色板（`#020617` / `#f3f4f6` / `#cbd5e1` / `#2dd4bf` / `#14b8a6` / `#1e293b` / glass 表面 / 16px 圆角 / 青绿渐变标题与按钮 / 青绿 orbs / 3% 级网格），classic 登录页在浅 / 深色开关下均为深空藏蓝 + 青绿。
- `body .apiduo-login` 通用映射：`--al-field: var(--ap-field, color-mix(...))`、`--al-radius: 12px`；清理旧登录钩子（`.al-flow` 背景边框、`.al-eyebrow i`、`.al-node*`、`.al-rail`、`.al-spark`），保留 `--al-*` 映射与 `.al-bg__orb--a/b/c`、`.al-bg__grid`、`.al-bg__vig`、`.al-grad`、`.al-card` 边框。
- 非 classic 模板（glass / tech-aurora / christmas 等）仍由各自 `--ap-*` 色板覆盖 `--al-*`，新布局与控件自动跟随模板配色；浅色模板下边框、文字、图标对比度实测正常。
- `docs/apiduo/appearance-effects.md` 同步更新。

## 三、验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,845 文件 / 2 projects） |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 2 文件 23 例全过（含 7 语言 overlay 覆盖校验） |
| `oxfmt --check` / `oxlint` login index | 通过 / 0 error 0 warning |
| `go run ./tools/markercheck` | 通过 |
| `git diff --check` | 无输出 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |

### 浏览器实测（bsk，可视区 1440×723）

- **classic 浅色 / 深色模式**：均渲染为 tokenhublink 参考风格（`bg rgb(2,6,23)`、`card rgba(30,41,59,0.7)`）；`scrollHeight == innerHeight == 723` 无纵向滚动、无横向溢出。
- 几何：`.al-main` 448×561 居中（top 66 / bottom 626），logo 66–130、标题 144–182、副标题 190–211、卡片 235–626、页脚 640–659；全部在首屏内。
- 动效确认：`al-shimmer 8s`（标题）、`al-grid 24s`（网格）、`al-float 18s`（光球）、`al-twinkle`（星点）、`al-dash 6s`（SVG 虚线）、`al-orbit 70s`（hub 外环）、`al-scan`（卡片光条）、`al-pulse 4.8s`（供应商状态点）；SVG 数据包 1s 内从 `[592,347]` 移到 `[190,251]`。
- **移动端（500×667）**：`scrollWidth == innerWidth == 500`、`scrollHeight == 667`，卡片与 logo 完整，无溢出。
- **模板兼容**：glass 浅色（`--al-accent: #6366f1`，card 白色磨砂）与暗色、tech-aurora 暗色（`#6c4dff`）、christmas 暗色（`#d4a94f`）登录页均正常，`scrollHeight == 723`。
- 实测后已恢复 `classic` 模板并清除本地主题模式偏好（`/api/appearance` 返回 `template: "classic"`）。

截图目录：`docs/apiduo/visual-login-tokenhublink-2026-12-18/`

- `thl2-classic-dark-1440.png` / `thl2-classic-light-mode-1440.png`
- `thl2-classic-mobile.png`
- `thl2-glass-light-1440.png` / `thl2-glass-dark-1440.png`
- `thl2-tech-aurora-dark-1440.png`
- `thl2-christmas-dark-1440.png`

## 四、未验证 / 残余风险

- classic 登录页现在固定为深空藏蓝 + 青绿（与参考站一致），不再跟随经典主题的浅 / 深色与个人配色预设；非 classic 模板仍随模板换色。若希望 classic 在浅色模式下也变浅，需要另行设计浅色版参考皮肤。
- 仅截图 classic / glass / tech-aurora / christmas 四套模板，其余模板走同一 `--al-*` 映射未逐套截图。
- OAuth 多按钮形态（GitHub / Google 并排）在本地环境未启用，未做视觉截图；相关样式已按参考站规格预置。
- bsk 窗口最小宽度 500px，≤460px 真实窄屏未专项截图；该断点保留 16px 输入字号。
- `prefers-reduced-motion` 的停用规则与 `prefers-contrast` 增强规则由 CSS 保证，未在浏览器中切换系统偏好验证。
