# 全站落地页重复按钮清理上线报告（2027-01-01）

## 1. 范围与结论
针对用户反馈「控制台 进入控制台 两个是不是重复了」扩展排查后的第 1、2 项整改（第 3 项全站首页 Hero 的 `控制台`/`前往仪表板` 文案并列项不在本次范围内，仅修复已确认的移动端抽屉重复按钮与文档链接回退）：

- **第 1 项：11 个 Studio BFF 工作台独立站**（`image`/`future`/`video`/`translate`/`search`/`write`/`marketing`/`canvas`/`audio`/`music`/`3d` 的 `.apiduo.cn`）
  - 源码仓库：`/Users/macstudio/Desktop/wb/apiduo-studio`，提交 `758189b`（本地 main 备份，无 git 远端）。
  - 改动文件：`src/components/SiteShell.tsx`、新增测试 `src/test/siteLandingCtas.test.tsx`。
  - 内容：
    1. 未登录顶栏余额胶囊 `site-balance-pill` 恢复显示 `0 <单位>`（不再伪装成「登录 / 注册」与 `site-auth-btn` 重复打开同一个登录弹窗）；
    2. 移除 `HeroPreviewCard` 底部与左侧 Hero 完全重复的 `ctaText` /「查看套餐」按钮行（聚合站 `future` 仅保留非重复的跨站入口「逛逛图片独立站」）；
    3. 内测预约站（`music`、`model3d`）Hero 副按钮由不售卖的「查看XX价格」改为「填写邮箱预约内测」跳工作台预约表单；
    4. 修复落地页「在线购买」按钮丢弃 `sku` 只跳 `/pricing` 的伪按钮问题：新增 `findPlanForSku`（覆盖 `pointPacks`/`passPlans`/`relaxPlans`/`codingPlans`）与统一 `openBuyPlan`，已登录直接打开对应 SKU 的 `OnlinePayModal`（当前生产 `onlinePay=false`，仍按原逻辑只显示卡密按钮，不影响现状；开启在线收银后直接生效）。
  - 部署方式（严格遵守 BFF 约束）：仅上传本地 `npm run build` 产出的 `dist/`（`index-CXnv2-Kx.js`），逐站 `docker compose build` 后 `up -d --no-deps <svc>`，**未覆盖 `server-dist`、`docker-compose.yml`、`.env`、数据卷，未触碰 `apiduo-cn` 网关**。
  - 远端备份目录：`ai-prod:/opt/studio-ops/backups/dist-before-cta-fix-20270101135810`（11 站原 `dist` 全量 tar 包）。
  - 验证：本地 vitest 28 文件 261 用例全过；线上 Playwright 11 站 × 匿名/登录两态共 22 项断言 + 交互点击（登录弹窗、价格页跳转、跨站入口）+ `/developers` 回归 **全部 PASS**。

- **第 2 项：apiduo-sites 落地页**（`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`、`apiduo.cn/coding-plan`）
  - 提交：`fbf26db46` → 自动发版 **`apiduo-v0.0.478`**（GitHub Actions `53099757389` 全绿），部署于 `ai-prod` 容器 `apiduo-cn`（`APIDUO_IMAGE_TAG=0.0.478`，`up -d --no-deps apiduo-cn`，`preflight.sh` 复跑 `OK=44 WARN=0 FAIL=0`）。
  - 内容：
    1. `CodingPlanLanding`：顶栏未登录「登录」补 `?redirect=<consolePath>`；Hero CTA 改为：未登录主按钮「立即订阅 →」（带 redirect 登录回跳控制台）+ 次按钮「快速开始」（`#quick-start`），已登录主按钮「查看套餐」（`#pricing`）+ 次按钮「快速开始」（`#quick-start`），消除与顶栏的重复「登录」和重复「控制台/打开控制台」；底部 CTA 文案与目标对齐（未登录 `Get started` 去登录回跳、已登录 `Open console` 去控制台）。
    2. `/coding-plan` 模板分发：`surface-home.tsx` 导出 `CodingSurfaceLanding`（按 `siteContext.template_key === 'credits-v1'` 分发），`web/src/routes/coding-plan/index.tsx` 在 `surface=coding` 时使用该分发。修复 `workbuddy.apiduo.cn/coding-plan` 之前错渲染成深色 Token Plan 页的问题；`surface=full` 的主站 `/coding-plan` 仍保持经典 Token Plan 皮肤。
    3. `apiduo.cn` 移动端抽屉去重：`public-header.tsx` 未改动（零上游合并预算增量），在自有 `web/src/styles/apiduo-appearance.css` 中仅当抽屉 `<nav>` 已包含 `/dashboard` 链接时隐藏底部同指向的大号按钮，保留顶部「控制台」与未登录「登录」。
    4. 顶栏「文档」回退：`use-top-nav-links.ts` 既有 `APIDUO:dynamic-nav` 块内映射，`docs_link` 为空时回退到与 Hero 一致的 `https://docs.newapi.pro`（不再指向空壳页 `/docs`）。
  - 合并预算：`merge-budget.txt` 更新为 `502/2462/28690/8967`（仅 `added +7`，全部位于既有标记块内；`files`/`blocks`/`deleted` 零增长），`go run ./tools/markercheck` 通过。
  - 验证：本地 `bun check -b` 0 错误、相关 41 个测试文件 509 用例全过；线上 Playwright 真实临时用户登录 E2E **11/11 PASS**（测试用户与 `user_sessions` 清理后残留为 0）。

## 2. 未纳入本次上线的部分（明确说明）
- `core-4`（`tokenduo.cn`、`jieapi.cn`）仍运行在 `0.0.416`，本次未升级该实例（跨 62 个版本的大版本升级含数据库迁移，超出按钮去重范围）。因此 `tokenduo.cn/` 的 `CodingPlanLanding` 顶栏改动与 `jieapi.cn/` 的文档链接回退需待 `core-4` 后续统一升级后生效。
- 全站首页 Hero 在桌面端登录后的「控制台」（顶栏）与「前往仪表板」（Hero 首屏 CTA）属于导航栏 + 首屏主行动按钮的常见布局，未删除。
