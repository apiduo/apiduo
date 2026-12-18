# 登录页站点模板全量巡检：13 套 × 明暗两态（2026-12-18 05:45–06:20）

按用户「把 7 个站点模板都跑一遍，看会不会漏」执行。白名单现有 **13 套**（`classic` + 12 套风格），因此 13 套 × 浅/深两态 = **26 个组合**全部跑完，并顺带修复了巡检发现的对比度问题。

## 一、方法

- 环境：本地容器 `apiduo-local-app`（:39047），bsk 匿名访问 `http://localhost:39047/sign-in`（先登出清理了历史 cookie），可视区 1440×723。
- 模板切换：与 `ApiduoSiteTemplate` 相同语义 —— `body.setAttribute('data-ap-template', id)` / classic 移除属性；明暗切 `html.dark`。**不改库**，测后已还原（`/api/appearance` 始终 `template: classic`）。
- 测量要点（踩坑后修正）：
  1. **禁用过渡再量**：`.al-aapi__domain`、`.al-ticker__toggle`、`forgot`、`signup` 等带 `transition: color .18s`，bsk Agent Window 在后台（`document.hidden` 为 true、rAF 不跑、过渡不推进），切换模板后立刻读计算样式会读到上一个模板的过渡中间值（例如把 swiss 浅色的深色链接算到 tech-aurora 深色上得到 1.03）。审计期间注入 `* { transition: none !important }` 消除误差，测后移除。
  2. **真实颜色解析**：`--al-*` 自定义属性读出来是未求值的 `color-mix(...)` 文本，改为读元素 `getComputedStyle().color/backgroundColor`，用 1×1 canvas 把 `rgb()/oklab()/color(srgb ...)` 统一还原为 sRGB+alpha。
  3. **有效底色**：从根到元素逐层把 `backgroundColor` 按 alpha 合成（半透明卡片、胶囊、底栏都能算对）；`opacity`（页脚 0.75、占位符 0.72、胶囊 0.86）按元素生效透明度乘进前景 alpha。
  4. 对比度按 WCAG 相对亮度公式；正文/小字阈值 4.5:1，次要/控件 3:1。

## 二、巡检结果（修复前）

布局无泄漏：**26 个组合全部** `scrollWidth == innerWidth == 1440`、`scrollHeight == innerHeight == 723`，`.al-main` [496,28,448,601]、`.al-ticker` [0,685,1440,38]、暂停按钮宽 79 全部一致；weave、滚动带、聚光、视差全部走 `--al-*`，没有模板漏配颜色导致「看不见/错位」。

漏的是**文字对比度**，集中在一个映射缺陷和几处硬编码颜色：

| 元素 | 使用颜色 | 修复前问题（最低值） |
|---|---|---|
| `.al-lede` 副标题、`.al-aapi__domain` 域名、`.al-ticker` 能力词/按钮 | `--al-ink3` | `--al-ink3: color-mix(in oklab, var(--ap-dim) 80%, transparent)` 只有 0.8 alpha；`--ap-dim` 对底色的对比本就只有 5.0~5.8（浅色模板），×0.8 后 **lede 3.38~4.00（11 套浅色）、ticker_cap 3.42~4.06、aapi_domain 同值** |
| `.al-foot` 版权 | `--al-ink3` + `opacity: .75` | 2.37~4.26（多数模板 < 3） |
| 输入框 placeholder | `--al-ink3` + `opacity: .72` | 2.23~3.56（24 个组合不达标） |
| 滚动带 code / live 文本 | `--al-ink2` 78% / 86% transparent | 3.32~4.45（浅色模板 10.5px 等宽小字 < 4.5） |
| 忘记密码 / 注册链接 | `var(--al-accent)` | 直接强调色做文字：**brutal 浅色 1.53**（黄 #facc15 对白卡）、neon 浅 3.65、tech-aurora 暗 3.83、hud 浅 4.06、glass 浅 4.32 |
| `.al-modality__label` 文本/图片/视频组名 | `tone 72% + ink` | **brutal 浅色 2.64**（主色黄） |
| 模型胶囊文字 `.al-modality__chips > span` | `tone 18% + ink2` + `opacity: .86` | 浅色 10 套 3.72~4.43 |
| 供应商首字母徽标 `.al-provider i` | `accent 72% + ink` | brutal 浅色 ~3.2（8px 装饰字） |
| 模态徽章图标 `.al-modality__badge` | `var(--al-tone)` | brutal 浅色偏弱（装饰图标） |

`classic` 为固定深色青绿皮肤（暗/亮一致），修复前后所有项均 ≥ 5.1，无问题。

## 三、修复（2 个文件）

**`web/src/styles/apiduo-tech.css`**（登录映射块）
- `--al-ink3: var(--ap-dim)`：不再对 dim 乘 0.8 alpha，直接使用模板的次级文字色（13 套 dim 对底色均 ≥ 5.0:1）；层级交给字号/字重区分。注释写明原因。

**`web/src/features/apiduo-login/skins.css`**
- 新增 `--al-link: color-mix(in srgb, var(--al-accent) 50%, var(--al-ink))`：强调色与主文字色各半，作为**卡片内链接/忘记密码/域名 hover/供应商首字母**的文字色；原先强调色直接当文字在 brutal 浅色只有 1.53，混合后最低 5.17；hover 从「混白」改为 `--al-link 72% + ink`（两种模式对比度都只升不降）。
- `.al-modality__label` 混合比例 72% → 50%（最低 4.81）。
- `.al-modality__badge` 图标色 `tone 55% + ink`（最低 4.53）；`.al-provider i` 改用 `--al-link`（最低 3.66，8px 装饰字，≥3:1；名称文字 5.28+）。
- 模型胶囊文字 `tone 18% + ink2` + `opacity: .86` → `tone 10% + ink2` 且去掉 opacity（最低 4.90；模态色仍由圆点、描边、底色承载）。
- 滚动带 code / live 文本改用不透明 `var(--al-ink2)`（最低 5.10）。
- `.al-card form input::placeholder` 去掉 `opacity: .72`（最低 4.79）；`.al-foot` 去掉 `opacity: .75`（最低 5.01）。

## 四、修复后复测（26/26 全部通过）

每个元素在 26 个组合里的**最低**对比度（变体）：

| 元素 | 最低 | 元素 | 最低 |
|---|---|---|---|
| card_title | 13.89 (christmas-light) | aapi_domain | 5.23 (christmas-light) |
| input_text | 12.46 (christmas-light) | forgot / signup | 5.17 (brutal-light) |
| aapi_line | 8.13 (brutal-light) | ticker_btn / cap / code / live | 5.10 (terminal-light) |
| foot | 5.01 (terminal-light) | lede | 5.01 (terminal-light) |
| label / card_sub | 5.34 (christmas-light) | model_chip | 4.90 (terminal-light) |
| model_label_t / _v / _i | 4.81 / 5.56 / 5.77 | input_ph | 4.79 (christmas-light) |
| badge_icon（装饰图标） | 4.53 (glass-light) | provider / provider_init | 5.28 / 3.66 (brutal-light) |

- 26 个组合 `low = []`（全部元素达到各自阈值），布局几何与溢出检查全部通过。
- 各组合最低项：glass-light 4.53、neon-light 4.10（首字母装饰字）、brutal-light 3.66（同上），其余组合最低项 ≥ 4.57。
- 截图 26 张 + 2 张总览拼图 + `audit-results.json` 原始数据归档在 `docs/apiduo/visual-login-templates-audit-2026-12-18/`。

## 五、验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,847 文件） |
| `oxlint` / `oxfmt --check`（skins.css / apiduo-tech.css） | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 3 文件 57 例通过 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |
| 巡检 | 26/26 组合：无溢出、无低对比度项 |

## 六、残余 / 说明

- `provider_init`（OpenAI 等 20px 徽标里的 8px 两字母）在 brutal 浅色为 3.66:1，属装饰性缩写且同排有完整的供应商名称（5.28+），未再压；若要求字母也 ≥4.5 需把 `--al-link` 里 ink 比例再提高（会牺牲部分强调色辨识）。
- weave 光纤束在浅色模板里偏淡（accent 0.4 透明度叠在浅底），属视觉风格取舍，不影响可读性。
- 本轮未改模板自身色板（`--ap-*`），只调登录页消费令牌与文字取色方式；正文视觉与上一版相比主要变化是次级文字和链接更清晰，不再发灰发暗。
- 巡检用 `body[data-ap-template]` 注入而非写库切换，未产生数据库残留；结束已还原 classic + 深色，`/api/appearance` 为 `classic`。
