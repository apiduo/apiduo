# 登录页：文本 / 图片 / 视频三模态聚合网络 + 新 Slogan「万模归一，API 直达」/「一个 API，就是 AAPI」（2026-12-18）

在 tokenhublink 风格登录页基础上做一轮品牌与内容升级：右侧模型列从单一 5 个文本模型扩展为文本 / 图片 / 视频三模态分组（共 13 个，图片组含 Gemini Banana），出站连线按模态分色并对齐胶囊几何；主 Slogan 改为「万模归一，API 直达」，新增域名 Slogan 胶囊「一个 API，就是 AAPI · aapi.cn」。

## 一、Slogan 体系

| 层级 | 文案 | i18n key | 位置 |
|---|---|---|---|
| 主 Slogan（收认知） | 万模归一，API 直达 | `All models, one direct API`（zh：万模归一，API 直达） | `h1.al-title` 渐变标题 |
| 副标题 | 多供应商 · 多渠道 · 多模型聚合 | `Multi-provider, multi-channel, multi-model aggregation` | `p.al-lede` |
| 域名 Slogan（收记忆） | 一个 API，就是 AAPI | `One API, that's AAPI` | `p.al-aapi` 胶囊 + `aapi.cn` 外链 |

- 7 个 `web/src/i18n/apiduo/*.json`：旧键 `One key, use world models` 替换为 `All models, one direct API`；新增 `One API, that's AAPI`（zh / zh-TW / fr / ru / ja / vi 全翻译，en 为源串）。
  - zh-TW：萬模歸一，API 直達 / 一個 API，就是 AAPI
  - fr：Tous les modèles, une API directe / Une API, c'est AAPI
  - ru：Все модели — один прямой API / Один API — это AAPI
  - ja：万モデルを一つに、API ダイレクト / 一つの API、それが AAPI
  - vi：Vạn mô hình, một API trực tiếp / Một API, chính là AAPI
- 域名胶囊：左侧菱形渐变宝石（`--al-accent` → `--al-accent-2`），中间「一个 API，就是 AAPI」用主色混墨的强调字，右侧竖分隔 + 等宽 `aapi.cn`（`https://aapi.cn`，`target=_blank rel=noopener noreferrer`），玻璃胶囊底 + 10px 模糊。

## 二、三模态聚合网络（`features/apiduo-login/index.tsx` + `skins.css`）

右侧模型列由 `.al-models` 内 3 个 `.al-modality` 分组构成，头部 = 模态图标徽章（文本三横线 / 图片画框 / 视频播放框）+ 模态名（`t('Text' | 'Image' | 'Video')`）+ 等宽代码（TXT / IMG / VID），下方 4 个模型胶囊：

| 分组 | 模态色令牌 | classic 色值 | 模型 |
|---|---|---|---|
| 文本 `.al-modality--text` | `--al-accent` | `#2dd4bf` | GPT-5.2 / Claude / Gemini / DeepSeek |
| 图片 `.al-modality--image` | `--al-accent-2` | `#a78bfa` | GPT Image / Gemini Banana / Seedream / FLUX / Midjourney |
| 视频 `.al-modality--video` | `--al-accent-3` | `#38bdf8` | Sora 2 / Veo 3 / Seedance / Kling |

- SVG 出站连线由 5 条扩为 12 条（入站仍 7 条，共 19 条路径 + 19 个 `animateMotion` 数据包），每条 `<g>` 带 `al-route--in|text|image|video`，`--al-route` 决定虚线、数据包填充与外发光颜色。
- 落点按 CSS 几何定量计算并实测对齐（1440×723 视口，±0.5px）：组高 = 18 标题 + 6 间距 + 4×24.5 胶囊 + 3×6 间隙 = 140，组距 16，胶囊中心距 30.5；实测胶囊中心 y：文本 171.8 / 202.3 / 232.8 / 263.3，图片 327.8 / 358.3 / 388.8 / 419.3，视频 483.8 / 514.3 / 544.8 / 575.3。
- 底部遥测为 `POST /v1/chat/completions · /v1/images/generations` + `· 200 · SSE · CH·01 CH·02 CH·03`（最初曾带 `/v1/video/generations`，后按需求移除，只保留文本与图片两个端点）；05:2x 起该遥测并入底部能力滚动带 `.al-ticker`。
- 令牌：`skins.css` 的 `.apiduo-login` 新增默认 `--al-accent-2: #a78bfa` / `--al-accent-3: #38bdf8`；`styles/apiduo-tech.css` 的 `body .apiduo-login` 新增 `--al-accent-2: var(--ap-accent-2, var(--ap-primary))`、`--al-accent-3: var(--ap-accent-3, var(--ap-primary))`，classic 固定的 `body:not([data-ap-template])` 色板 `--ap-accent-2: #a78bfa`、`--ap-accent-3: #38bdf8`（原先 `#14b8a6` 的 accent-2 改由 `--al-btn` 的 `--ap-btn-grad` 独立提供，按钮渐变不变）。

## 三、验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,845 文件 / 2 projects） |
| `oxlint` login index | 0 warnings / 0 errors |
| `oxfmt --check`（index.tsx / skins.css / apiduo-tech.css） | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 2 文件 23 例全过 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功（`/api/status` success） |

### 浏览器实测（bsk，`localhost:39047/sign-in` 匿名）

- **classic 1440×723**：H1 `万模归一，API 直达`；`.al-aapi` 文本 `一个 API，就是 AAPI | aapi.cn`（223×28，y 205）；`scrollWidth == innerWidth == 1440`、`scrollHeight == innerHeight == 723`，无纵向滚动；`.al-main` 448×601 居中（top 46），页脚 660–679，底部遥测不与页脚重叠；三组模态 140 高、间距 16，19 条 SVG 路径在 DOM 中。
- **移动 500×667（emulate）**：`scrollWidth == 500`、`scrollHeight == 667`；`.al-flow` display none；胶囊 202×26 单行不换行；卡片与页脚完整。
- **模板联动**（临时切 `body[data-ap-template]` + `html.dark` 后还原，DB 配置始终 classic）：
  - glass 浅色：`--al-accent-2 #0ea5e9`、`--al-accent-3 #ec4899`、`--al-bg #eef1ff`，图片组 / 视频组标签、胶囊、连线分别取青 / 粉，截图正常。
  - tech-aurora 暗色：`--al-accent-2 #4ed3fb`、`--al-accent-3 #47e27c`、`--al-bg #06070d`，图片组青、视频组绿，截图正常。
- 已还原 `body[data-ap-template]`（无属性）、`html.className = 'font-inter dark'`，`/api/appearance` 仍为 `template: "classic"`。

截图目录：`docs/apiduo/visual-login-multimodal-2026-12-18/`

- `mm-classic-1440.png`
- `mm-classic-mobile-500.png`
- `mm-glass-light-1440.png`
- `mm-tech-aurora-dark-1440.png`

## 四、未验证 / 说明

- 其余 10 套模板未逐套截图（均走同一 `--al-accent-2/3` 映射）。
- `aapi.cn` 仅作为外链展示，未改动站点名称 / logo / 域名配置。
- ≤460px 真实窄屏与 `prefers-reduced-motion` 未实际切换验证。

## 后续（2026-12-18 13:2x，品牌图标 + Gemini Banana + 量测几何）

- 供应商胶囊把首字母圆徽（OP/AN/GE…）替换为品牌标：OpenAI / Anthropic / Gemini / DeepSeek / Qwen / Grok / Mistral，统一用 `@lobehub/icons` 的 Mono 变体（继承 `--al-link` 的 `currentColor`，13 套模板下自动跟随）。
- 模型胶囊在脉冲圆点后加 11px 品牌标：GPT-5.2/ GPT Image → OpenAI；Claude → Claude；Gemini → Gemini；DeepSeek → DeepSeek；Gemini Banana → NanoBanana；Seedream / Seedance → Jimeng；FLUX → Flux；Midjourney → Midjourney；Sora 2 → Sora；Veo 3 → Google；Kling → Kling。品牌标颜色 `color-mix(in srgb, var(--al-tone) 55%, var(--al-ink))`。
- 图片组增至 5 个（新增 **Gemini Banana**），三组 4/5/4 共 13 个模型；聚合网络连线 7 入 + 13 出 = 20 条。
- 几何不再写死 1440×900 设计稿常量：`index.tsx` 在 `useEffect` 里量测 `.al-flow__stage` 与每个供应商/模型胶囊的矩形，按舞台像素坐标生成 viewBox（= 实际尺寸）与路径，监听 `resize` + `ResizeObserver` 重算；各视口下入站起点在供应商胶囊右缘外 12px、出站终点在模型胶囊左缘外 10px、y 为胶囊垂直中心（实测各视口误差 ≤ 0.5px）。
- 报告 `docs/apiduo/login-page-brand-icons-2026-12-18.md`，截图 `docs/apiduo/visual-login-brand-icons-2026-12-18/`。
