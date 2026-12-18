# 外观特效（appearance effects）

apiduo 新增的界面统一挂一层装饰性高光。它有两个作用：让这些界面看起来属于同一套，
也给「这个入口是 apiduo 加的」一个不依赖菜单位置的视觉证据。

实现在三处，互不交叉：

| 层 | 位置 | 职责 |
|---|---|---|
| 样式 | `web/src/styles/apiduo-appearance.css` | 画：五种效果，全部由 `--ap-*` 变量驱动 |
| 配置 | `setting/system_setting/apiduo_appearance.go` | 存：7 个扁平字段，写入 option 表 |
| 运行时 | `web/src/features/apiduo-appearance/` | 读：`GET /api/appearance` → 写 `:root` 变量 |

## 变量

Provider 把配置写在 `document.documentElement` 上，任何层直接读：

```
--ap-color   任意 CSS 颜色；不设置 = 跟随 --primary
--ap-speed   转一圈，如 3200ms
--ap-ring    光带粗细
--ap-tail    彗尾角度
```

`--ap-color` 在颜色为空时是**被删除**而不是置空：写成空串会让
`var(--ap-color, var(--primary))` 解析成空值、整条声明失效。这是 `var()` 的经典静默失败。

## 挂到一个新界面

容器加属性，里面放组件，两步：

```tsx
import { ApiduoGlow } from '@/features/apiduo-appearance'

<div data-ap-surface='' className='relative rounded-lg border p-3'>
  <ApiduoGlow />
  {/* 原有内容 */}
</div>
```

`data-ap-surface` 只保证 `position: relative`（供绝对定位的层用）和 spotlight 的指针坐标。
容器的 `border-radius` 会被层 `inherit`，所以圆角跟得上。

整体区块也可以直接用 `<ApiduoSurface>`，它把容器和层一起渲染。

**克制使用**：挂在卡片级容器上，不要逐行扫。整页都在扫等于整页都没在扫。

## 加一种风格

只改前端，后端不动 —— 服务端只存扁平参数，不认识风格 id。

1. `web/src/styles/apiduo-appearance.css` 加一条规则，例如：

```css
.ap-ripple {
  position: absolute; inset: 0; border-radius: inherit; pointer-events: none;
  animation: ap-ripple 2.4s ease-out infinite;
}
@keyframes ap-ripple { from { box-shadow: 0 0 0 0 …; } to { box-shadow: 0 0 0 12px transparent; } }
```

2. `web/src/features/apiduo-appearance/types.ts` 的 `APIDUO_EFFECT_STYLES` 加值
3. `components/apiduo-glow.tsx` 的 `switch` 加分支
4. `setting/system_setting/apiduo_appearance.go` 的 `ApiduoAppearanceStyles` 加同名常量

第 4 步是必须的：服务端有一份白名单，非法值会回落 `flow`。两份列表不一致时，
配置页能选但保存后不生效 —— 所以加风格时两边一起改。

## 加一个节假日预设

`presets.ts` 的 `APPEARANCE_PRESETS` 加一条即可，**不需要后端改动**：

```ts
{
  id: 'lantern',
  labelKey: 'Lantern Festival',   // 英文原文，页面用 t() 翻译
  hintKey: 'Warm gold',
  style: 'flow', color: '#f59e0b',
  speedMs: 2800, ringPx: 2, tailDeg: 140, glow: true,
}
```

预设只是「一键填表」，不是运行时绑定：选中后所有字段会被展开写进配置。
所以以后调整某个预设的参数，已经保存过的站点不会跟着变 —— 这是有意的，
管理员改过滑块之后，那些数字就是他自己的了。

## 约束

- **reduced-motion**：`prefers-reduced-motion: reduce` 下描边层和扫光层 `display: none`，
  呼吸环退化成静态 2px 边框。不是停动画，是不画。
- **颜色对比**：高光本质是「比边框更亮」。接近白或接近黑的颜色会在浅色或深色主题下消失，
  预设表里的颜色都是中间亮度，是有原因的。
- **overflow**：层用 `inset: 0` 而不是 `-1px`，因为卡片常常有 `overflow: hidden`，
  向外扩一圈会被裁成零。
- **性能**：柔光开关走 `filter: drop-shadow`，每个界面一次 filter pass。界面很多时可以关掉。
  扫光/描边都是合成层动画，不触发重排。

## 站点级整套模板（`apiduo_appearance_setting.template`）

与上面的高光特效共用「系统设置 → 扩展」的 `appearance` 入口，但是**整套站点风格**的
唯一来源。模板启用时覆盖用户个人配色 / 字体 / 圆角、节假日配色、登录页、Tailwind
蓝色系工具类、VChart 图表色盘与内联装饰光晕；公开页、登录页、控制台同时生效。

登录页不再有独立配置项：「登录页风格」页与 `LoginTheme` 选项已合并进模板，删除
`features/apiduo-login/{login-theme-section.tsx,skin.ts}`。`ApiduoSignIn` 只有一份
DOM，布局为参考 tokenhublink.cn 的居中单栏 + 深空藏蓝/青绿玻璃卡片（`skins.css`）：
- 主 Slogan「万模归一，API 直达」（i18n key `All models, one direct API`）收认知，
  副行「多供应商 · 多渠道 · 多模型聚合」；
- 域名 Slogan 胶囊「一个 API，就是 AAPI · aapi.cn」（key `One API, that's AAPI`，
  `aapi.cn` 外链 https://aapi.cn）收记忆；
- 背景是不占高度的聚合网络：7 供应商胶囊 → 中心轨道 hub → 文本（GPT-5.2 / Claude /
  Gemini / DeepSeek）、图片（GPT Image / Gemini Banana / Seedream / FLUX / Midjourney）、
  视频（Sora 2 / Veo 3 / Seedance / Kling）三组共 13 个模型胶囊，7 入 + 13 出虚线 +
  沿路径运动的数据包光点。每个供应商胶囊的圆形徽标与模型胶囊都带品牌 Mono 图标
  （`features/apiduo-login/brand-icons.ts`，来源 `@lobehub/icons`）；聚合网络几何按
  DOM 实测（舞台像素坐标系，viewBox = 实际尺寸），连线起点/终点精确对齐各胶囊矩形。
- 动态层（2026-12-18 05:2x 参照 tokenhublink.cn/home 补齐）：weave 光纤束（26 条
  渐变贝塞尔曲线 + 7 条流光）、底部能力滚动带 `.al-ticker`（两份列表无缝循环，
  含 `POST /v1/chat/completions` / `POST /v1/images/generations` / `200 OK · SSE` /
  `CH·01 CH·02 CH·03` 遥测与 12 个能力词；悬停暂停、右下暂停/继续按钮、移动端只留
  图标）、卡片指针聚光 `.al-card__glow`、聚合网络指针视差（`--al-px/--al-py`）。
  全部在 `prefers-reduced-motion: reduce` 下停用（滚动带停播但保留一份可手动滚动列表）。
  复核定稿：聚光中心 accent 8%，宽度 > 单份列表时按可视宽度补足循环份数，≤560px 高隐藏
  聚合网络两侧，焦点环用 `--al-ink` 内缩，暂停按钮可见文字与可访问名称一致。详见
  `docs/apiduo/login-page-codex-review-fixes-2026-12-18.md`。
- 聚合网络「流转」特效（2026-12-18 13:4x）：7 供应商 + 13 模型胶囊错峰上下浮动
  （`al-chip-wave`）、模型胶囊表面 5% 模态色窄光带扫过（`al-chip-sheen`）、光点触达
  胶囊瞬间外圈亮起涟漪（`al-chip-hit`，周期/相位 `--al-dur`/`--al-delay` 与 SMIL
  `animateMotion` 同源，出发/抵达边界即峰值）、每条连线头部 + 拖尾双光点、hub 新增
  旋转扫掠弧（`.al-hub__sweep`）、分组徽章呼吸（`al-badge-glow`）。缩放/浮动下几何
  量测改用 `offsetTop` 取布局中心；reduced-motion 下全部停用。详见
  `docs/apiduo/login-page-flow-effects-2026-12-18.md`。
- 全模板对比度（2026-12-18 06:0x 13 套 × 明暗 26 组巡检）：`--al-ink3` 直接取
  `--ap-dim`（原 `color-mix(in oklab, dim 80%, transparent)` 只有 0.8 alpha，浅色模板
  次级文字跌到 3.4~4.0）；`--al-link = color-mix(in srgb, accent 50%, ink)` 作链接、
  忘记密码、域名 hover、供应商首字母的文字色（强调色直接做文字在 brutal 浅色仅 1.53）；
  模态组名 tone 50% 混 ink、模态徽章图标 55% 混 ink、模型胶囊文字 tone 10% 混 ink2 且
  去掉整体 opacity；滚动带 code/live 用不透明 ink2；页脚与 placeholder 去掉整体
  opacity。26 组全部达到 WCAG AA（装饰性首字母徽标 ≥3:1），报告
  `docs/apiduo/login-page-templates-audit-2026-12-18.md`。
`styles/apiduo-tech.css` 的 `.apiduo-login` 规则在所有模板下把 `--al-*` 接到 `--ap-*`：
非 classic 模板用模板原始色板；classic（body 无 `data-ap-template`）由
`body:not([data-ap-template])` 块固定为 tokenhublink 参考色板（`#020617` / `#0f172a`、
青绿 `#14b8a6` / `#2dd4bf`、glass `rgba(30,41,59,.7)`、16px 圆角），浅 / 深色开关下一致。
`--al-accent-2` / `--al-accent-3` 取模板第二 / 第三强调色（classic 为 `#a78bfa` /
`#38bdf8`），用于图片 / 视频模态的图标、胶囊、标签与出站连线分色。旧库里残留的
`LoginTheme` 行不再读取也不再可写。

### 登录页文案可配置（`apiduo_appearance_setting.login_*`）

不同域名 / 实例可个性化登录页三段文案；与站点模板同一入口（系统设置 → 站点 → 界面模板 →
「登录页文案」），同一份批量保存。字段全部是可空字符串，空 = 用内置多语言默认（i18n key
`All models, one direct API` / `Multi-provider, multi-channel, multi-model aggregation` /
`One API, that's AAPI`，域名默认 `aapi.cn`），所以未配置的站点保持原样：

| 选项键 | JSON 字段 | 含义 | 校验 / 归一化 |
|---|---|---|---|
| `login_slogan` | `login_slogan` | 主 Slogan（渐变大标题） | ≤ 60 runes；空白折叠为单空格；不允许换行/制表符 |
| `login_subtitle` | `login_subtitle` | 副标题 | ≤ 120 runes；同上 |
| `login_domain_slogan` | `login_domain_slogan` | 域名胶囊短句 | ≤ 60 runes；同上 |
| `login_domain` | `login_domain` | 胶囊右侧域名标签 | ≤ 64 runes；同上 |
| `login_domain_url` | `login_domain_url` | 胶囊跳转链接（可选） | 必须 http(s) 或留空（非法清空） |
| `login_domain_enabled` | `login_domain_enabled` | 显示域名胶囊开关（默认 true） | 布尔；false 隐藏整行胶囊 |
| `login_domain_rules` | `login_domain_rules` | 按访问域名覆盖文案的规则数组（JSON 字符串存储，接口返回已归一化的数组） | ≤ 50 条；主机名合法且唯一；文案上限同上；URL 仅 http(s)；未知字段拒绝 |

- 后端：`setting/system_setting/apiduo_appearance.go` 新增字段、上限常量
  `ApiduoLogin*MaxRunes`、`Normalize`（折叠空白 + 截断 + URL 归一）与 Snapshot 字段；
  文案与 `template` 一样属于站点内容，`enabled=false` 关闭特效时仍随快照下发。
  `model/apiduo_option_validate.go`：6 个键加入 `apiduoOptionKeys` 白名单与
  `ValidateApiduoOptionValue`（长度 / 换行 / http(s) 校验，文案报错照中文可读）。
- 前端：`features/apiduo-login/slogan.ts` 的 `resolveLoginSlogan()` 合并「服务端覆盖 → 本地
  `t()` 默认值」，`ApiduoSignIn` 通过共享的 `apiduoAppearanceQueryOptions`（与
  `ApiduoSiteTemplate` 同一个 `['apiduo-appearance']` 缓存项，不新增请求）读取。域名标签
  形如 `aapi.cn` 且未填链接时自动生成 `https://<域名>`，否则渲染为纯文本 `<span>`（不产生
  空锚点）；显式 `https://` 链接优先。旧服务端缺字段时所有字段按默认处理。
- 设置页：`appearance-settings-section.tsx` 模板卡片下新增「登录页文案」区块（4 个输入框 +
  域名胶囊开关，占位符显示内置默认值；关闭胶囊时禁用域名相关输入；保存只提交改动字段）。
- 文案生效范围为**全站统一文本**：填写后所有语言都显示该文案；清空后各语言恢复各自的内置
  翻译。前端测试：`features/apiduo-login/__tests__/slogan.test.ts`（默认回落、覆盖、开关、
  显式链接、自动派生链接、非法链接回落）；后端测试：`apiduo_appearance_test.go` 的
  `TestApiduoAppearanceLoginCopy*` 与 `apiduo_option_validate_test.go` 新增 ok/bad 用例。

### 按域名映射文案（`apiduo_appearance_setting.login_domain_rules`）

同一实例被多个域名访问时，可按访问主机名（`window.location.hostname`）显示不同登录页文案：
在「登录页文案」下方「域名映射」区块添加规则，每条规则字段 `host` + 可选的 `slogan` /
`subtitle` / `domain_slogan` / `domain_label` / `domain_url` / `domain_enabled`：

- **匹配优先级**：精确主机名 > `*.example.com` 子域通配；多条通配命中时取最长后缀。
  `*.example.com` 只匹配子域（`api.example.com`），不匹配裸域 `example.com`。
  访问主机与规则主机均做小写、去端口/路径/协议/尾点归一化。
- **字段继承**：规则空字段 → 站点级 `login_*` → 内置多语言默认；规则 `domain_enabled`
  缺省继承站点开关，显式 true / false 仅对该主机生效。规则只覆盖域名标签而未配链接时，
  不继承站点级 `login_domain_url`，改按新标签自动派生或纯文本。
- **存储与校验**：存储为 JSON 数组字符串（选项行仍是标量），`Normalize` 归一化成规范
  JSON（去重、折叠空白、截断、丢弃非法主机、≤ 50 条）；校验（`apiduoValidateLoginDomainRules`）
  用 `DisallowUnknownFields` 拒绝拼错的字段名、非数组、重复主机、非法主机、超长文案、
  非 http(s) 链接、`domain_enabled` 非布尔、超过 50 条。规则与 `template` / 文案一样在
  `enabled=false` 时仍随快照下发。
- **前端**：`slogan.ts` 的 `matchDomainRule` / `resolveLoginSlogan(appearance, defaults,
  hostname)`；`ApiduoSignIn` 传入 `window.location.hostname`；设置页规则编辑器（为每条
  规则维护浏览器内 key，新增/移除/三态胶囊按钮；保存时只提交改动的字段并剔除空键）。
- 测试：`slogan.test.ts` 的 `per-hostname rules` 组（精确/通配/最长后缀/大小写端口/三态
  开关/不借用站点链接/非法规则容错/主机归一化）；后端 `TestApiduoLoginDomainRules*`、
  `TestApiduoLoginRuleHostNormalization` 与 option validate 用例。

当前白名单（`classic` 默认上游观感 + 12 套风格，每套都有浅色与深色两版）：

| id | 风格 | 关键特征 |
|---|---|---|
| `neon` | 深色霓虹 / 赛博科技 | 深色底、青粉霓虹、扫描线、透视网格、发光描边 |
| `glass` | 玻璃拟态 Glassmorphism | 半透明磨砂卡片、背景模糊、细边框、侧栏磨砂 |
| `swiss` | 未来极简 / 瑞士网格 | 大留白、栅格底纹、墨黑主色 + 红色单强调、锐利圆角 |
| `tech-aurora` | Aurora / 流体渐变 | 深空底/冷白纸面 + 紫青绿极光、玻璃登录卡 |
| `hud` | 3D 空间 / 全息 HUD | 深空青琥珀、卡片四角仪表标记、网格底 |
| `terminal` | 终端 / 代码美学 | 绿屏等宽字体、命令行提示符、扫描线 |
| `bento` | Bento / 参数化卡片 | 明亮多色、大圆角拼贴卡片、多彩强调 |
| `brutal` | 科技粗野主义 Tech Brutalism | 粗黑/白描边、硬边偏移投影、高对比 |
| `y2k` | Retro-Futurism / Y2K | 粉青紫铬光、霓虹卡片描边 |
| `enterprise` | 企业可信 AI 风 | 浅色蓝灰、克制动效、清晰表单（暗色为深蓝） |
| `christmas` | 圣诞雪夜 | 松绿、莓红、暖金，柔和雪点与节日边线 |
| `new-year` | 元旦焰火 | 午夜藏蓝、香槟金、星点与烟花光晕 |

| 层 | 位置 |
|---|---|
| 配置 | `setting/system_setting/apiduo_appearance.go`（`ApiduoTemplates` 白名单、`Template` 字段、Snapshot 在关闭特效时仍带 template） |
| 读取 | `web/src/features/apiduo-appearance/{hooks.ts,template.ts,components/site-template.tsx}`，根路由挂载，写 `body[data-ap-template]` |
| 样式 | `web/src/styles/apiduo-tech.css`：每模板两块原始色板 `--ap-bg/card/fg/primary/.../chart-1..10`（浅/深），统一映射成 shadcn 语义令牌，再追加模板专属表面（玻璃模糊、粗野描边、HUD 角标、终端 `>`、霓虹扫描线…） |
| 图表 | `web/src/lib/apiduo-chart-theme.ts`：从 body 计算样式读 `--ap-chart-1..10` 与卡片/文字/网格变量，按 `apiduo-<template>-<mode>` 懒注册 VChart 主题（不缓存负结果） |
| 设置页 | `web/src/features/system-settings/integrations/appearance-settings-section.tsx` 的 `SITE_TEMPLATE_PREVIEW`（色板缩略图 + 标题/说明 key），`Record<ApiduoSiteTemplateId,...>` 保证漏配即编译错 |

注意：`theme-presets.css` 的 semantic surface bridge 特异性最高到 (0,5,0)，语义令牌映射块用
四个 `:not([data-ap-template='classic'])` 把特异性抬到 (0,5,1) 才能压过；不要用 `!important`
或改上游 `theme-presets.css`。新增模板 id 时必须同步三处白名单（后端 `ApiduoTemplates`、
前端 `APIDUO_SITE_TEMPLATES`、`model/apiduo_option_validate.go` 的 `apiduoAppearanceTemplates`），
再加 `apiduo-tech.css` 的两块色板、`SITE_TEMPLATE_PREVIEW` 一项与 7 个 `i18n/apiduo/*.json`
的标题/说明键。登录页在所有模板（含 classic）下都走同一套 `--al-*` 映射：classic 固定为
tokenhublink 参考色板，其余模板取各自色板，不再有单独的登录页皮肤配置。
