# 登录页聚合网络「流转」特效（2026-12-18 13:4x）

用户反馈：「要不让模型全部动起来 流转起来 有特效 高级感」。在上一轮品牌图标 +
量测几何的基础上，只改自有目录 `web/src/features/apiduo-login/{index.tsx,skins.css}`。

## 1. 特效清单

| 特效 | 作用对象 | 实现 |
|---|---|---|
| **错峰浮动波** | 7 供应商 + 13 模型胶囊 | `.al-provider` / `.al-modality__chips > span` 加 `al-chip-wave`（`translate3d(0,-2.5px,0)`，ease-in-out 往返）；`animation-delay: calc(var(--al-i) * -0.46s| -0.45s)` 让波峰沿列依次传递，整列像被数据流推着起伏 |
| **光点抵达 / 出发涟漪** | 同上所有胶囊 | 伪元素 `::after` 画一圈 1px 模态色描边 + 外发光，`al-chip-hit`：0% 不透明度 .95、scale 1 → 28% 淡出、scale 1.16。周期 `--al-dur`、相位 `--al-delay` 由 JS 与连线上的 SMIL 光点同源写入（同样的 `dur/begin`，CSS 负延迟与 `animateMotion begin` 同号同值）——动画周期边界正好是光点触达胶囊的瞬间 |
| **胶囊流光** | 13 模型胶囊 | 背景叠 `linear-gradient(105deg, transparent 36%, tone 5% 50%, transparent 64%)`、`background-size: 260% 100%`，`al-chip-sheen` 让窄光带自右向左划过；5% 是算过上限（见 §3） |
| **彗尾数据包** | 20 条连线（7 入 + 13 出） | 每条路径两个 `<circle>` + `<animateMotion>`：头部 `r=2.4`、拖尾 `r=1.4`（`begin = begin + 0.17s` 固定时差，`opacity .55`、`stroke-width 3`，形成彗尾）；共 40 个光点 |
| **hub 雷达扫掠** | 中心 hub | 新增 `.al-hub__sweep`：conic-gradient 最外 1.5px 环带（`mask: radial-gradient(farthest-side, transparent calc(100% - 1.5px), #000 calc(100% - 1px))`），`al-orbit 7s` 旋转 |
| **模态徽章呼吸** | 3 个分组徽章 | `.al-modality__badge` 加 `al-badge-glow`（box-shadow 明暗），三组错相 1.7s |
| （既有） | — | weave 光纤束流光、标题 `al-shimmer`、虚线 `al-dash`、脉冲圆点、滚动带、卡片聚光、指针视差 |

## 2. 节奏同源（关键设计）

```ts
function inboundTiming(index: number)         // { dur: 4.6 + i*0.32, begin: -i*0.62 }
function outboundTiming(groupIndex, index)    // { dur: 4.2 + g*0.42 + i*0.18, begin: -0.3 - (g*0.7 + i*0.34) }
```

同一组 `(dur, begin)` 同时喂给：
- SMIL：`<animateMotion dur={`${dur}s`} begin={`${begin}s`}>`；
- CSS：胶囊内联 `--al-dur` / `--al-delay`，`::after` 用 `animation: al-chip-hit var(--al-dur) linear infinite; animation-delay: var(--al-delay)`。

SMIL 进度 `((t - begin) mod dur)/dur` 在 `t ≡ begin (mod dur)` 归零（出发/抵达边界）；
CSS 动画 elapsed `= t - delay = t - begin` 在同一时刻走完一个周期（0%/100%）。
实测冻结时间轴：图片组第 2 个胶囊（dur 4.8、begin -1.34，抵达时刻 3.46s）在 t=3.455s
头部光点位于 x=1225.5（胶囊左缘 1235.6 − 10px 端点 = 1225.6）、y 偏差 0.25px；t=3.46s
时 `::after` opacity 跳到峰值 **0.95**，随后按 1.34s 衰减；t=3.40s 时尚为 0。

## 3. 对比度约束与量测修正

- **流光 5% 上限**：窄光带叠加在胶囊底色上，按 26 组模板色板计算 6% 时最差
  4.54:1（terminal 浅色）、7% 跌到 4.48；取 **5%**。浏览器 canvas 实测 26 组：
  静态最小值 4.90（terminal light），流光峰值最小值 **4.60**（terminal light；
  christmas light 4.60、hud 4.67），供应商胶囊文字 ≥ 5.28。全部 ≥ AA 4.5:1。
- **涟漪环只画在胶囊外**（`inset: -1px` 的 border + 外 box-shadow，无 inset 阴影），不覆盖文字底色。
- **几何量测改取布局中心**：胶囊有浮动动画会让 `getBoundingClientRect` 带 transform，
  `useEffect` 里 y 改用 `offsetTop + offsetHeight/2`（相对 `.al-flow__providers` /
  `.al-models`，均为定位祖先），x 仍用 rect。实测 1440×900、1200×800、1280×640、
  1280×561、2560×900：入站 dx=0 / dy=0；出站 dx ≤ 0.61px / dy ≤ 0.25px（整像素取整）；
  各视口无溢出、模型列不压卡片；1280×560 隐藏两侧、500×667 移动端正常。

## 4. 无障与降级

- `prefers-reduced-motion: reduce`：全局动画时长压到 0.01ms（wave 收在 translate 0、
  sheen 收在画外、涟漪收在 opacity 0），且显式 `display:none` 隐藏
  `.al-provider::after`、`.al-modality__chips > span::after`、`.al-hub__sweep` 与
  光点 `<circle>`（CSSOM 把该媒体规则临时改为 all 验证：三项 `display:none`、
  光点 none，12 条 reduced-motion 规则命中）。
- 动画只动 `transform` / `background-position` / `box-shadow` / `opacity`，不改布局；
  JS 指针处理（reduced-motion 跳过、仅卡片内写聚光）保持不变。

## 5. 验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,849 文件） |
| `oxlint`（apiduo-login） | 0 warnings / 0 errors |
| `oxfmt --check` | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 3 文件 57 例通过 |
| `git diff --check` | 通过 |
| 本地容器 | 重建成功（bun build + linux/arm64 二进制 + compose up --build app） |

浏览器实测（bsk，localhost:39047 匿名 `/sign-in`）：
- 动画注册：145 个动画、143 个运行中（`al-chip-wave` 20、`al-chip-hit` 20、
  `al-chip-sheen` 13、`al-badge-glow` 3、`al-dash` 20、`al-fiber-flow` 7、
  `al-orbit` 4（含 hub 扫掠）、`al-ticker-slide` 1 等）；DOM：20 条路径 / 40 个光点
  （20 拖尾）、20 个涟漪伪元素、hub sweep 旋转矩阵随时间变化；控制台 0 错误。
- 时间轴采样：浮动 transform y 在 -0.36 ~ -2.14px 间变化；流光 `background-position-x`
  从 -140% 扫到 240%；hub sweep `rotate` 随时间推进。
- 视觉：classic 运行态 / 涟漪峰值帧（GPT Image、Gemini Banana、Seedream、Sora 2、
  Veo 3、Qwen、Grok、Mistral 外圈亮起）、glass 浅色、brutal 浅色均正常；测后还原 classic。

## 6. 截图

`docs/apiduo/visual-login-flow-effects-2026-12-18/`：
`classic-1440.png`（运行态）、`classic-ripple-frame-1440.png`（冻结 t=3.62 涟漪帧）、
`crop-ripple-zoom.png`、`crop-models-ripple.png`、`crop-providers-ripple.png`、
`glass-light-1440.png`、`brutal-light-1440.png`。

## 7. 说明 / 未验证

- 未在 Safari / Firefox 实测：`conic-gradient` + `mask` 扫掠环、SMIL `animateMotion`
  双光点、`::after` 涟漪在 Chromium 之外的表现未验证；Safari 对 SVG SMIL 支持正常，
  但 `mask` 前缀在本文件里已同时写 `-webkit-mask`。
- 胶囊浮动 ±2.5px，连线端点锚定在布局中心（不随浮动实时追踪），端点距胶囊边缘
  10–12px，视觉上仍连在胶囊上。
- 高刷新率设备上的帧耗时未测；动画总量 142 个（多为小元素 transform / opacity）。
