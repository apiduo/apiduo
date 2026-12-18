# 登录页品牌图标 + Gemini Banana + 聚合网络量测几何（2026-12-18 13:2x）

用户反馈：「供应商或者渠道商的icon咋都没有 丰富下，图片生成还有 Gemini banana」。
改动只在自有目录 `features/apiduo-login/`：`index.tsx`、`skins.css`、新增 `brand-icons.ts`。

## 1. 品牌图标（`@lobehub/icons` Mono，静态导入）

`brand-icons.ts` 导出 `BRAND_MARKS`（15 个品牌键），图标全部来自仓库已有依赖
`@lobehub/icons` 的 `es/<Brand>/components/Mono.js`：单色、继承 `currentColor`，
跟随 13 套站点模板色板；静态 import 让登录 chunk 自包含，首屏不闪。

| 位置 | 品牌键 → 图标 |
|---|---|
| 左侧供应商胶囊（圆徽 20px，`--al-link` 着色） | OpenAI / Anthropic / Gemini / DeepSeek / Qwen / Grok / Mistral |
| 文本模型胶囊（11px，脉冲圆点之后） | GPT-5.2 → OpenAI；Claude → Claude；Gemini → Gemini；DeepSeek → DeepSeek |
| 图片模型胶囊 | GPT Image → OpenAI；**Gemini Banana → NanoBanana**；Seedream → Jimeng；FLUX → Flux；Midjourney → Midjourney |
| 视频模型胶囊 | Sora 2 → Sora；Veo 3 → Google；Seedance → Jimeng；Kling → Kling |

- 供应商圆徽不再渲染首字母文本（此前巡检里的 `provider_init` 对比度项随之消失），
  只放 `aria-hidden` 的 SVG；`.al-provider i svg { width/height: 12px }`。
- 模型胶囊保留模态色脉冲圆点（`::before`），图标颜色取
  `color-mix(in srgb, var(--al-tone) 55%, var(--al-ink))`，文字对比度不变。
- 胶囊高度不变（24.5px，图标 11px < 文字行高 16.5px），供应商胶囊仍 28px。

## 2. 新增 Gemini Banana（图片组 4 → 5）

`MODALITY_GROUPS` 图片组：`GPT Image / Gemini Banana / Seedream / FLUX / Midjourney`，
三组 4/5/4 共 13 个模型；出站连线 13 条，入站 7 条，合计 20 条路径/数据包。

## 3. 聚合网络几何从写死常量改为 DOM 实测

原先路径按 1440×900 设计稿常量计算，`.al-flow__map` 用 `preserveAspectRatio="xMidYMid slice"`
缩放而胶囊按 CSS 像素排布：只有当 y 方向缩放恰为 1 时才对得上（1440×723 / 1440×900），
在 1200×800、1280×640、1920×1080 等视口下连线与胶囊错位（最大 27–86px）。本次一并修正：

- `useEffect` 量测 `.al-flow__stage` 与所有 `.al-provider` / `.al-modality__chips > span`
  的 `getBoundingClientRect()`：`hub = 舞台中心`；入站起点 = 供应商胶囊右缘 + 12px；
  出站终点 = 模型胶囊左缘 − 10px；y = 各胶囊垂直中心。
- `<svg viewBox="0 0 w h">` 使用实际像素尺寸（不再缩放），`buildFlowRoutes(flow)` 生成
  三次贝塞尔：入站 `M 起点 C (起点 + 0.4×跨度) (hub − 0.4×跨度) hub`，出站
  `M hub C (hub + 0.42×跨度) (终点 − 0.4×跨度) 终点`。
- `window.resize` + `ResizeObserver`（舞台 / 供应商列 / 模型列）重算，几何未变时跳过 setState；
  ≤1180px 两侧列 `display:none` 时跳过量测，恢复显示后自动重建。
- 移除 `FLOW_CENTER_Y / HEAD_H / CHIP_H / MODALITY_STRIDE` 等常量；CSS 改尺寸无需同步 TS 常量。

## 4. 验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,849 文件） |
| `oxlint`（apiduo-login） | 0 warnings / 0 errors |
| `oxfmt --check` | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 3 文件 57 例通过 |
| `git diff --check` | 通过 |
| 本地容器 | `bun run build` + linux/arm64 二进制 + `compose up -d --build app` 重建成功 |

浏览器实测（bsk，localhost:39047，匿名 `/sign-in`）：

- DOM：13 个模型胶囊（文本 4 / 图片 5 / 视频 4）、20 条路径（7 入 + 13 出）；7 个供应商
  胶囊内 SVG 图标 12px、13 个模型胶囊 SVG 11px；`Gemini Banana` 位于图片组第 2 个；
  胶囊高度全部 24.5px（供应商 28px）。
- 几何（每次切换视口后 reload 重新量测）：1440×900、1200×800、1280×640、1280×561 下
  出站路径末端与目标胶囊中心的偏差 **maxY ≤ 0.5px / maxX ≤ 0.41px**，`viewBox` 分别等于
  1440×900、1200×800、1269×640、1269×561；无 `scrollWidth > innerWidth`、模型列不压卡片。
- 1280×560 触发 `max-height: 560px` 隐藏两侧列与连线的既有规则；500×667 移动端
  `scrollWidth == innerWidth == 500`、`scrollHeight == innerHeight == 667`、`.al-flow` 隐藏。
- 模板观感：classic（深空青绿）、glass 浅色（紫蓝）、brutal 浅色（黄底硬阴影）下
  品牌图标均清晰可见、颜色随模板令牌走；测后已还原 classic、未写库。

## 5. 截图

`docs/apiduo/visual-login-brand-icons-2026-12-18/`：
`classic-1440.png`、`glass-light-1440.png`、`brutal-light-1440.png`、
`crop-providers.png`、`crop-models.png`。

## 6. 说明 / 未验证

- 图标来源为 `@lobehub/icons` 5.22.0（MIT，仓库已有依赖），未新增依赖；
  Veo 3 无独立 Veo 图标，使用 Google 标；Seedream / Seedance 使用 ByteDance 的即梦标；
  Gemini Banana 使用 NanoBanana 标。
- resize 后的重算通过 `window.resize` 监听；真实浏览器里 ResizeObserver 还会兜住字体
  加载 / 缩放，但 bsk 隐藏窗口下 RO 不回调，本次以「切换视口 + reload」验证各尺寸的
  量测结果，并验证了 `window.resize` 监听在仿真切视口时可触发重算。
- 未在 Safari / Firefox 实测 SVG 与图标渲染。
