# 站点模板（10 套风格）浏览器视觉实测

2026-12-18 02:43–02:51 · 本地基座（MySQL 8.2 + ClickHouse + mock 上游）· bsk 真实 Chrome · 1440×900 Agent Window

## 配置入口

系统设置 → 扩展 → **界面模板**（`/system-settings/site/appearance`）：新增「经典界面」+ 10 套风格卡片，
三列网格展示色板缩略图、中文/英文名与特征说明。保存走既有批量 options + `/api/appearance` 刷新。

## 实测步骤与结果

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | 打开界面模板设置页 | 11 张卡片全部渲染（截图 `00-settings-all-templates.png`） |
| 2 | 暗色下逐一切换 10 套模板：点卡片 → 保存更改 → 进入数据概览 | `body[data-ap-template]` 依次变为 `neon / glass / swiss / tech-aurora / hud / terminal / bento / brutal / y2k / enterprise`；`--background`、`--primary`、`--radius`、`--font-body`（terminal 为等宽）按模板生效；截图 `{id}-dark-dashboard.png` 10 张 |
| 3 | 切到浅色模式，重复 10 套切换 | 全部浅色令牌生效（`--background` 各模板冷色/纸色，卡片/边框/主按钮/侧栏同步）；截图 `{id}-light-dashboard.png` 10 张 |
| 4 | 企业可信模板（浅色）登出 → 登录页 | 登录页 `data-login-skin` 固定 `aurora` 基底并被模板接管：浅蓝灰画布、蓝色主按钮、标题蓝青渐变（截图 `enterprise-light-login.png`）；登录页不再固定深色，跟随模板深浅模式 |
| 5 | 切回「经典界面」保存 | `data-ap-template` 移除，`/api/appearance` 返回 `template:"classic"` |

补充核对：`glass` 卡片为半透明磨砂（`backdrop-filter` + 白色细边），`swiss` 卡片无投影直角细线 +
栅格底纹，`brutal` 卡片粗描边 + 硬边偏移投影，`terminal` 全局等宽字体，`neon` 暗色带扫描线覆盖层，
`hud` 卡片四角有琥珀仪表角标；`tech-aurora` 重构为统一色板映射后视觉与回归前一致。

## 截图

`docs/apiduo/visual-templates-2026-12-18/`：
- `00-settings-all-templates.png`
- `{id}-dark-dashboard.png` / `{id}-light-dashboard.png`（id = neon, glass, swiss, tech-aurora, hud, terminal, bento, brutal, y2k, enterprise）
- `enterprise-light-login.png`

## 测试备注

- 浏览器测试期间快速整页 `bsk navigate` 多次触发 `/api/user/auth/refresh`，命中本地认证限流 429 后
  被路由守卫踢回 `/sign-in`；后续改用 SPA 导航（`history.pushState` + `popstate`）完成切换验证。
  这是本地/线上都存在的认证限流行为（同一 NAT 下多次重载登录页会受影响），与模板功能无关。
- 缩放/合并面未变：模板相关文件均为 apiduo 自有文件（CSS / apiduo-appearance / Go 配置与校验），
  markercheck 通过。
