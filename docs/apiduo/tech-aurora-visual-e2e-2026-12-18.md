# 站点模板 Tech Aurora 浏览器视觉实测

2026-12-18 02:11–02:18 · 本地基座（MySQL 8.2 + ClickHouse + mock 上游）· bsk 真实 Chrome · 1440×900 Agent Window（视口 1440×723）

## 环境

- 前端：`cd web && bun run build`（产物含 `data-ap-template`、`--color-*` 重映射、光晕覆盖规则）
- 后端：用新 `web/dist` 重新编 linux/arm64 二进制（`Version=local-visual`），重建 `apiduo-local-app` 容器（`127.0.0.1:39047`）
- 账号：本地 root（`/api/user/login` 登录后进入 `/dashboard/overview`）
- 截图：`docs/apiduo/visual-tech-aurora-2026-12-18/`（20 张）；截图右侧边缘的小圆标是 Agent Window 里 Chrome 翻译扩展的悬浮按钮，不是页面内容

## 实测步骤与结果

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | classic 暗色基线：首页 / 模型广场 / 数据概览 / 界面模板设置页 | 4 张基线截图；`body[data-ap-template]` 为空 |
| 2 | 设置页（系统设置 → 扩展 → 界面模板）点击「科技风 · Tech Aurora」→「保存更改」 | toast「设置更新成功」；`body[data-ap-template=tech-aurora]`；`--background: #06070d`、`--primary: #6c4dff`、body 背景 `rgb(6, 7, 13)` |
| 3 | 暗色模板下：界面模板设置页 / 数据概览 / 模型广场 / 首页 | 全部换肤：顶部横幅紫青渐变、侧栏激活紫条、主按钮紫蓝渐变、被点名的空白/描边层次变深空底；无白块漏底 |
| 4 | 数据概览打开「主题设置」抽屉 | 顶部显示说明「当前站点已启用界面模板，配色、字体与圆角由模板统一决定，不再跟随个人偏好。」；`颜色预设` 项消失（DOM 校验 `hasPreset=false`）；密度 / 侧栏 / 布局 / 宽度 / 方向仍可用；截图 10 |
| 5 | 抽屉点「浅色」 | `html.light`；`--background` 变为 `#f5f6fc`（`rgb(245, 246, 252)`）；浅色下界面模板设置页 / 数据概览 / 模型广场 / 首页 / 登录页全部跟随（截图 11–15） |
| 6 | 登出 → `/sign-in` | 登录页 `data-login-skin` 被强制为 `aurora`（站点模板接管），`body[data-ap-template=tech-aurora]`；主标题紫青绿渐变、主按钮紫蓝渐变、背景极光替换原皮肤；暗色与浅色各一张（09 / 15） |
| 7 | 模板下图表页：数据看板 / 分流 | 柱状图主色 `#7c5cff`（模板色盘），分流图紫青节点；未出现 VChart 默认蓝（截图 17 / 18） |
| 8 | 设置页切回「经典界面」→ 保存 → 刷新 | `body[data-ap-template]` 被移除；body 背景回到 classic 暗色 `rgb(28, 28, 28)`，`--primary` 回到默认；`/api/appearance` 返回 `template: "classic"`；截图 16 |

## 附带发现：匿名首页被 401 跳走（已修复）

匿名访问 `/` 时，控制台公告 hook 请求 `/api/announcements/feed`（`middleware.UserAuth`）得到 401，
全局 axios 拦截器（`web/src/lib/http-client.ts` 的 `redirectToSignIn`）据此把整页跳到 `/sign-in`，
因此匿名状态下的首页无法直接截屏；登录后首页正常。该行为在 classic 与 tech-aurora 下一致，与本次模板改动无关。

**根因**：`PublicHeader` 无条件调用 `useNotifications()` → `useConsoleAnnouncements()`；后者只按
`status.announcements_enabled !== false` 开启查询，没看登录态。匿名访客 status 到了后就会打需要登录的
feed → 401 → 拦截器按「会话过期」续期失败（anonymous）→ `window.location.replace('/sign-in')`。

**修复**（`web/src/hooks/use-console-announcements.ts`，apiduo 自有文件）：`enabled` 增加
`useAuthStore(state => Boolean(state.auth.user))` 前置条件，未登录不发请求；登录后 `user` 入 store，
同一查询自动启用。新增 `web/src/hooks/__tests__/use-console-announcements.test.tsx`。

**复验**（重建前端与本地容器后，bsk 全新匿名窗口）：匿名 `GET /` 停在 `/`，标题/首页正常渲染，
全程无 `/api/announcements/feed` 请求、无 401；登录后 `/api/announcements/feed` 200，公开页与
控制台正常，无 console error。截图 `19-anon-home-after-fix.png`。

**公开页铃铛只对已登录用户显示**（`web/src/components/layout/components/public-header.tsx`）：
新增 `bellVisible = showNotifications && isAuthenticated`，顶栏分隔线与 `<NotificationPopover>` 都改用
`bellVisible`，匿名访客不再看到空的铃铛入口。复验：匿名 `/` 顶栏图标只剩语言 / 主题 / 登录
（截图 `21-anon-header-no-bell.png`）；登录后 `/` 顶栏出现铃铛与头像，`/api/announcements/feed` 200
（截图 `22-auth-header-with-bell.png`）。

## 结论

- 暗 / 浅两种模式、公开页 / 登录页 / 控制台 / 管理端全部换肤一致，无样式断层或漏底
- 模板对用户偏好（配色 / 字体 / 圆角）、登录皮肤、节假日配色的接管在真实页面上生效
- 切回 `classic` 后页面完整还原，option 落库为 `classic`
