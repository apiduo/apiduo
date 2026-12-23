# 0.0.386 品牌/标题统一端到端验证（2026-12-23）

被测版本：`0.0.386`（tag `apiduo-v0.0.386`，提交 `be1939a90`），线上：
`https://apiduo.cn`（surface=full）与 `https://tokenplan.apiduo.cn`（surface=coding，同实例）。
验证目标：新加的「静态 `<title>` 改 Apiduo + 前端品牌兜底名改 Apiduo」在真实生产与
空 `system_name` 兜底路径下均生效，浏览器标题/品牌名不再出现 New API。

## 一、静态 HTML（无 JS，等价 WebView 加载条阶段）

`curl` 直接取 HTML（不执行 JS），六条路由全部 `HTTP 200`：

| 路由 | `<title>` | `<meta name="title">` |
|---|---|---|
| https://apiduo.cn/ | Apiduo | Apiduo |
| https://apiduo.cn/pricing | Apiduo | Apiduo |
| https://apiduo.cn/sign-in | Apiduo | Apiduo |
| https://apiduo.cn/coding-plan | Apiduo | Apiduo |
| https://tokenplan.apiduo.cn/ | Apiduo | Apiduo |
| https://tokenplan.apiduo.cn/sign-in | Apiduo | Apiduo |

`/api/status`：apiduo.cn `version=0.0.386, system_name=Apiduo, surface=full, logo=""`；
tokenplan.apiduo.cn `version=0.0.386, system_name=Apiduo, surface=coding, logo=""`。

## 二、生产浏览器 E2E（Headless Chrome，1440×900，隔离上下文，Puppeteer）

脚本：`/tmp/e2e-0.0.386-brand/e2e-final.mjs`（临时目录）；结果：`final/results.json`。
每个路由先关 JS 取静态标题（模拟 `document.title` 被运行时覆盖之前），再开 JS 等 SPA
渲染完成（编码门面先显示「加载中...」）后断言标题、`meta title`、头部品牌与页脚。

| 用例 | 静态 title/meta | JS 后 title/meta | 可见品牌 | pageErrors | 异常响应 |
|---|---|---|---|---|---|
| apiduo.cn/ | Apiduo / Apiduo | Apiduo / Apiduo | 头部 `span[title="Apiduo"]` 文本 `Apiduo` | 0 | 无 |
| apiduo.cn/pricing | Apiduo / Apiduo | Apiduo / Apiduo | 头部 Apiduo | 0 | 无 |
| apiduo.cn/sign-in | Apiduo / Apiduo | Apiduo / Apiduo | 页脚 `© 2026 Apiduo` | 0 | 无 |
| apiduo.cn/coding-plan | Apiduo / Apiduo | Apiduo / Apiduo | 页脚 `Apiduo Token Plan … © 2026 Apiduo` | 0 | 无 |
| tokenplan.apiduo.cn/ | Apiduo / Apiduo | Apiduo / Apiduo | 顶栏 `Apiduo Token Plan`，页脚 `© 2026 Apiduo` | 0 | 无 |
| tokenplan.apiduo.cn/sign-in | Apiduo / Apiduo | Apiduo / Apiduo | 页脚 `© 2026 Apiduo` | 0 | 无 |

- 控制台仅 `/sign-in` 有一条匿名会话刷新 `401`（`/api/user/auth/refresh`，预期噪音）。
- 全量可见文本中 `New API` 匹配：仅 apiduo.cn 首页页脚一行
  `© 2026 New API. 版权所有，由项目贡献者设计与开发。`，即 `footer.tsx:140`
  刻意保留的 GitHub 上游仓库署名链接（`https://github.com/QuantumNous/new-api`），
  不属于兜底值。
- 首页正文「支持一键配置并完美适配 NewAPI 多协议配置」为应用（CC Switch）介绍文案，
  非站点品牌。
- 截图：`apiduo-home.png`、`apiduo-pricing.png`、`apiduo-signin.png`、
  `apiduo-coding-plan.png`、`tokenplan-home.png`、`tokenplan-signin.png`。

## 三、兜底路径 E2E（`system_name` 为空）

本地 Node 反代：静态文件取真实构建产物 `web/dist`（14:05 本机构建，含本次品牌代码，
标题已确认 Apiduo），`/api/status` 转发生产响应但将 `data.system_name` 与 `data.logo`
置空，其余 `/api/*` 只读透传 apiduo.cn。Headless Chrome 断言：

| 路由 | `document.title` | `meta title` | 头部品牌 | 页脚 |
|---|---|---|---|---|
| `/` | Apiduo | Apiduo | `span` 文本 `Apiduo` | `Apiduo 强大的 API 管理平台 … © 2026 Apiduo. 版权所有。` |
| `/sign-in` | Apiduo | Apiduo | — | `© 2026 Apiduo` |

- 说明 `DEFAULT_SYSTEM_NAME`（`lib/constants.ts`）、`system-brand.tsx` 与
  `footer.tsx` 的 `'Apiduo'` 兜底生效，不再是 New API。
- 本地反代下 `/sign-in` 有一条 `403`（匿名刷新请求被生产按 Origin/来源拒绝，本地代理
  伪源导致，与品牌无关）；接口 200 之外的请求未参与断言。
- 构建产物 `web/dist/static/js/async/7924.*.js` 含 `SystemName:"Apiduo"`，确认站点设置
  默认值已入包（后台设置页需要登录态，未做真实登录点击）。
- `web/src/assets/logo.tsx` 的 `<title>` 已改 Apiduo，但 `Logo` 组件全仓无引用、
  `newapi-logo` 不存在于构建产物，浏览器无法观测；以源码与 `tsc --noEmit` 通过为准。
- 截图：`fallback-empty-system-name-home.png`、`fallback-empty-system-name-signin.png`。

## 四、未覆盖/说明

- jieapi.com / jieapi.cn 仍运行 `0.0.385`，未做本轮发布，不在本次验证范围。
- 微信内置浏览器实测需真机；已用「JS 关闭时静态 `<title>`」等价复现其加载条阶段取值。
