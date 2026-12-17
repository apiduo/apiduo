# 节日站点模板：圣诞雪夜 `christmas` 与元旦焰火 `new-year`（2026-12-18）

由 Codex（gpt-6.2-sol，`agent-cast` 调度）设计并落地两套站点级模板，主调度复核 diff、修正实现缺陷并完成构建与浏览器视觉实测。当前仓库模板总数：classic + 12 套（原有 10 套 + 两套节日模板）。

## 设计说明

| id | 名称 | 浅色 | 深色 | 专属表面材质 |
|---|---|---|---|---|
| `christmas` | 圣诞雪夜 / Christmas Festive | 雪白画布 `#f8faf7` + 松绿主色 `#166534` + 莓红 `#b4233c` / 暖金 `#c9983e` 强调；卡片纯白 + 金色顶边与内高光 | 松夜深绿画布 `#071811` + 卡片 `#0d2419`；暖金主色 `#d4a94f` + 莓红 `#ef5365` / 松绿 `#62a878` 强调 | 页面级双尺寸松绿/暖金雪花点阵（`::after` 固定覆盖层，浅色松绿+金点、暗色雪白+金点）；卡片 2px 暖金顶边 + 内高光/外发光（暗色叠加 `--ap-card-sheen` 向心暖金辉光） |
| `new-year` | 元旦焰火 / New Year Fireworks | 香槟象牙画布 `#fbfaf4` + 皇家蓝主色 `#1e3a8a` + 玫红 `#be185d` / 香槟金 `#c9983e` 强调；卡片象牙白 + 金色顶边 | 午夜藏蓝画布 `#070d24` + 卡片 `#0e1738`；香槟金主色 `#f1c86b` + 玫红 `#f472b6` / 星蓝紫 `#818cf8` 强调 | 页面级金色星点 + 蓝/玫红烟花光晕（`::after` 覆盖层，暗色为金/紫/粉三色星点与烟花辉光）；卡片 2px 香槟金顶边 + 金色星尘内高光/外发光（暗色叠加 `--ap-card-sheen`） |

两者与既有模板的区隔：Christmas 是温暖、洁净的松绿+暖金自然节庆感，与 neon / terminal 的科技冷光无关；New Year 是优雅的午夜藏蓝+香槟金跨年感，明确区别于 y2k 的粉青铬面与 neon 的青粉霓虹。两套模板的 `--ap-chart-1..10`、主按钮渐变、选区内色、登录页令牌、暗色语义色覆盖均完整定义，浅/深双态自动生效。

## 配置与渲染链路

- 白名单四处同步为 13 项：`setting/system_setting/apiduo_appearance.go` 的 `ApiduoTemplates`（新增 `ApiduoTemplateChristmas = "christmas"`、`ApiduoTemplateNewYear = "new-year"`）、`model/apiduo_option_validate.go` 的 `apiduoAppearanceTemplates`、前端 `web/src/features/apiduo-appearance/types.ts` 的 `APIDUO_SITE_TEMPLATES`、设置页 `SITE_TEMPLATE_PREVIEW`（含色板预览与 7 语言文案）。
- 样式：`web/src/styles/apiduo-tech.css` 的模板色板区新增两套浅/深色块与静态圆角块；模板专属表面材质区新增两段规则；两模板已加入 `.dark ... [data-slot='card']` 的 `--ap-card-sheen` 选择器列表；登录页沿用统一的 `body .apiduo-login` 令牌映射。
- 文案键：`Christmas Festive` / `Pine green, berry red, and warm gold with soft snowfall.` / `New Year Fireworks` / `Midnight navy, champagne gold, and sparkling fireworks.`，7 个 `web/src/i18n/apiduo/*.json` 均补齐本地化（zh / zh-TW / fr / ru / ja / vi；en 为源串）。
- 文档：`docs/apiduo/appearance-effects.md` 白名单改为 classic + 12 套，并补充两行模板说明。

## Codex 协作与复核记录

- 第 1 轮：Codex 完成两套色板、设置预览、测试计数与文档，但缺少 `model/apiduo_option_validate.go` 两条白名单、`site-template.test.tsx` 替换出错导致语法错误、5 个语种仅抄英文源串、CSS 写成单行且两模板共用同一条点阵材质。
- 第 2 轮（同 thread resume）：修好白名单、测试语法、Go 断言文案、7 语言翻译（vi 句末标点遗留）；但 CSS 仅把旧规则挪位，未按要求重做。
- 第 3 轮（同 thread resume）：重写为多行色板块 + banner 注释 + 两套各自独立的雪花/星尘覆盖层与卡片材质；主调度复核时修正了两个实现缺陷：
  1. 暗色卡片规则 `box-shadow: var(--ap-card-sheen), ...` 把渐变变量用于 `box-shadow`（非法，整条阴影会被浏览器丢弃）——改为只保留合法阴影层，渐变继续由 `background-image` 规则生效；
  2. 去掉浅色块中重复的 `--ap-radius` 声明并统一新规则的缩进/换行格式；此前已修复 `vi` 译文末尾中文句号。

## 验收结果

| 命令 | 结果 |
|---|---|
| `gofmt -l setting/system_setting/apiduo_appearance.go setting/system_setting/apiduo_appearance_test.go model/apiduo_option_validate.go model/apiduo_option_validate_test.go` | 无输出（rc 0） |
| `go test ./setting/system_setting ./model -run 'TestApiduo\|TestOptionKeyWritable\|TestValidateApiduoOptionValue' -count=1` | `setting/system_setting` ok、`model` ok |
| `cd web && bun run typecheck` | 0 错（1,839 文件 / 2 projects） |
| `vitest run src/features/apiduo-appearance/__tests__/site-template.test.tsx src/i18n/__tests__/apiduo-locales.test.ts` | 2 文件 21 例全过 |
| `oxfmt --check` + `oxlint`（3 个被改 TS 文件） | 通过 / 0 error 0 warning |
| `go run ./tools/markercheck` | 通过（遗留欠账 88 文件 / 1320 行不变） |
| `git diff --check`（本次改动文件） | 无输出 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功，产物 CSS 含 `data-ap-template=christmas` |

## 浏览器视觉实测（bsk，1440×900）

- 设置页：「界面模板」显示 13 张卡片（含「圣诞雪夜」「元旦焰火」）。
- `christmas`：暗色 `body[data-ap-template=christmas]`，`--primary: #d4a94f`、`--card: #0d2419`、`body` 背景 `rgb(7,24,17)`；浅色 `--primary: #166534`、`--card: #fff`、`body` 背景 `rgb(248,250,247)`；概览页松绿/金配色、雪花点阵与卡片金色顶边正常，登录页深/浅色均按模板令牌渲染。
- `new-year`：暗色 `--primary: #f1c86b`、`--card: #0e1738`、`body` 背景 `rgb(7,13,36)`；浅色 `--primary: #1e3a8a`、`--card: #fffef9`、`body` 背景 `rgb(251,250,244)`；概览页午夜蓝/金/星点烟花正常，登录页浅色（金/粉光晕 + 藏蓝→金按钮）与暗色（金/紫粉星点 + 金紫按钮）正常。
- 证明样式已生效且与原有模板明显不同；测试完成后已恢复 `classic` 并清除本地主题模式偏好（`/api/appearance` 返回 `template: "classic"`）。

截图目录：`docs/apiduo/visual-holiday-templates-2026-12-18/`

- `00-settings-13-templates.png`（13 张模板卡片）
- `christmas-dark-dashboard.png` / `christmas-light-dashboard.png`
- `christmas-dark-settings.png` / `christmas-light-settings.png`
- `new-year-dark-dashboard.png` / `new-year-light-dashboard.png`
- `new-year-dark-settings.png` / `new-year-light-settings.png`
- `login-christmas-dark.png` / `login-new-year-dark.png` / `login-new-year-light.png`

## 未验证 / 残余风险

- 未对移动端视口、低性能设备、减少动效模式做专项截图（本次材质均为静态 CSS，不含动画）。
- `body::after` 覆盖层为固定定位点阵，指针事件已禁用；后续若引入新的全屏遮罩层需留意层叠关系。
- 其余页面（模型广场、用量日志、定价页等）只验证了概览/设置/登录，未逐页截图；令牌映射与既有模板共用同一套通用规则。
