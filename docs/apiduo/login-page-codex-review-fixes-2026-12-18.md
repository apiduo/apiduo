# 登录页 Codex 复核修复记录（2026-12-18）

针对提交 `cb10715c4` 的独立 Codex 只读复核（5 中 3 低，无高）逐条修复，只改
`web/src/features/apiduo-login/{index.tsx,skins.css}`。

## 修复清单

| # | 级别 | 问题 | 修复 |
|---|---|---|---|
| 1 | 中 | 卡片聚光 accent 20% 把浅色模板次级文字压到 AA 以下（terminal 4.13、swiss 4.08，christmas 3.91） | `.al-card__glow` 中心混合比例 20% → **8%**；按全模板色板计算 8% 为中心（最差）时次级文字 ≥ 4.73:1（christmas 浅色），26 组全部 ≥ 4.5 |
| 2 | 中 | reduced-motion 下滚动带停播 + 按钮隐藏 + overflow hidden，大部分能力词不可见；`aria-hidden` 放在整个 belt 上，读屏也拿不到列表 | belt 去掉 `aria-hidden`；仅克隆列表 `ul[aria-hidden='true']` 隐藏并可被 reduced-motion 规则隐藏；第一个列表保留在无障碍树内。CSSOM 实测：reduced-motion 下 belt `overflow-x:auto`、可滚动（1650 vs 500）、克隆 `display:none`、遮罩去掉、`animation:none`；新增 `prefers-reduced-motion` 监听，状态为真时 belt `tabIndex=0` 可键盘聚焦滚动，焦点环内缩 |
| 3 | 中 | 暂停按钮 `aria-label`（继续滚动）与可见文字（继续）不一致，且 `aria-pressed` 与语义矛盾 | 移除 `aria-label` 与 `aria-pressed`；可见文字直接使用 `Pause scrolling` / `Resume scrolling`（中文「暂停滚动 / 继续滚动」），可见文字 = 可访问名称；≤500px 用视觉隐藏（sr-only）保留名称，只显示图标 |
| 4 | 中 | `--al-link` 让协议同意行里的行内链接与正文对比降到约 2:1，且仅 hover 有下划线 | `.al-card form label a` 加常驻下划线（`text-underline-offset: 2px`、`1px`），不改上游 `legal-consent.tsx`；实测计算样式 `text-decoration-line: underline` |
| 5 | 中 | 宽屏（≥1920）单份列表宽 1773px 小于可视区，双份循环每 48s 露空白（2560 下约 708px） | 新增 `ResizeObserver` 测量 belt 与列表宽度，按 `ceil(beltWidth / singleWidth)` 动态设置每半重复份数（窄屏 1 份，1920/2560 为 2 份），每半宽度始终 ≥ 可视宽度；动画时长 `48 * copies` 秒保持原速度。实测 2560×900：belt 2457 / 半宽 3546 / copies 2 / 96s；1920：belt 1817 / 半宽 3546；均无溢出 |
| 6 | 低 | 矮屏 1280×480 下三组模型（452px 高）底边 y=466 被底栏（自 y=446）遮挡约 20px | 新增 `@media (max-height: 560px)` 隐藏 `.al-flow__providers` / `.al-models` / `.al-flow__map`（532px 以下必然重叠）；实测 1280×480 三者 `display:none` |
| 7 | 低 | 暂停按钮焦点环用 `--al-accent`，brutal 浅色对底栏仅 1.45:1，且外偏 2px 被视口裁掉 | 分享焦点环统一改用 `--al-ink`（26 组对底栏 13.4~19.0:1）；`.al-ticker__toggle:focus-visible` 与 `.al-ticker__belt:focus-visible` 改为内缩（-3px / -2px）。键盘 Tab 实测 outline `rgb(243,244,246)` 2px solid offset -3px |
| 8 | 低 | reduced-motion 下 `pointermove` 仍执行 DOM 读写；正常模式指针在卡片外也持续写聚光坐标 | 监听 `prefers-reduced-motion` 状态，为真时 `handlePointerMove` 直接返回；聚光坐标仅在指针位于卡片矩形内时写入（视差仍正常）。实测：reduced-motion 重挂载后派发 pointermove 无 `--al-px/--al-mx` 写入；正常模式卡片外只写视差、卡片内写聚光 224,196 |

## 验证

| 项目 | 结果 |
|---|---|
| `bun run typecheck` | 0 错（1,847 文件） |
| `oxlint` / `oxfmt` | 0 warnings / 0 errors，格式通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts` | 3 文件 57 例通过 |
| 全模板对比度复测（13×2） | 聚光中心最差 4.73（christmas light），焦点环对底栏最差 13.4，全部 ≥ AA |
| 布局复测 | 1440×723 全部 `sw==iw==sh==ih`，main/ticker 几何一致；2560/1920 循环份数与半宽覆盖正确；1280×480 模型隐藏；500×667 无溢出 |
| 本地容器 | 重建并加载新产物验证；测后还原 classic，`/api/appearance` 未改库 |

未验证：Safari/Firefox/触屏真机、高刷新率性能数据；`prefers-reduced-motion` 的 CSS 行为通过 CSSOM 临时把媒体规则改为 `all` 验证，JS 行为通过 `matchMedia` 桩 + SPA 重挂载验证，未在系统级开关下复测。
