# 第 3 项：全站首页（Home）登录态按钮去重上线报告（2027-01-01）

## 1. 背景
上一轮《全站落地页重复按钮清理上线报告》完成第 1、2 项后，用户确认继续修复第 3 项（`apiduo.cn` 等全站首页 Home 的重复按钮）。

## 2. 改动内容
- 提交：`fec0185d1`（推 `origin/main` 触发自动发版 `apiduo-v0.0.480`，GitHub Actions run `53111265280` 全绿）。
- `web/src/features/home/components/sections/hero.tsx`（新增 1 个 `APIDUO:hero-cta` 块，符合单文件 ≤3 块约束）：
  - 登录态 Hero 首屏主按钮由「前往仪表板」`→ /dashboard`（与顶栏固定「控制台」`→ /dashboard` 同指向）改为 **「API 密钥」`→ /keys`**（复用已有 7 语词条 `API Keys`，零新增 i18n 键）。
  - 顶栏保留「控制台」→ `/dashboard`；未登录 Hero 保持「开始使用」`/sign-up`、「查看定价」`/pricing`、文档不变。
  - 桌面端与移动端首屏行为一致：顶部「控制台」负责进后台首页，首屏主按钮直达最高频业务操作「API 密钥」。
- `web/src/components/layout/components/public-header.tsx`（复用既有 `plaza-header` 块，未增加文件数/块数）：
  - 移动端抽屉底部大号按钮改为 React 条件渲染：仅当顶部 `<nav>` 已包含非禁用 `/dashboard` 导航项时，不再渲染底部同指向的「前往仪表板」；若后台关闭顶部「控制台」导航项，底部按钮自动保留兜底；未登录抽屉「登录」不受影响。
  - 同时移除 `web/src/styles/apiduo-appearance.css` 中第 2 项临时加的 `display:none` CSS 规则，改为 DOM 层面彻底不渲染（线上验证 DOM 中只存在 1 个 `/dashboard` 链接）。
- 顺手修复并行会话 `0.0.479`（P0-f）引入的 `web/src/lib/__tests__/trust-stepup.test.ts` 中 3 个未使用变量导致的 `bun check -b`（`tsc -b`）失败（仅删除未使用的 import/参数，测试逻辑不变，vitest 4/4 通过）。

## 3. 合并预算与门禁
- 本地 `markercheck` 校验前已将 `upstream/main` fetch 到 GitHub 最新值（与 CI 一致）。
- `.apiduo/merge-budget.txt` 更新为 `503/2468/28720/9000`（相对 `0.0.479` 基线 `502/2466/28702/8971` 增量 `+1/+2/+18/+29`），已在文件内附完整理由；`go run ./tools/markercheck` 通过（0 遗留欠账）。
- 本地 `bun check -b` 0 错误；新增 vitest `hero-cta.test.tsx`、`public-header-mobile-cta.test.tsx` 等 5 个测试文件 14 用例全部通过。

## 4. 部署与线上验证
- 部署：`ai-prod` `/opt/apiduo-cn/.env` 同步 `APIDUO_IMAGE_TAG=0.0.480`（原文件备份 `.env.bak-before-0.0.480`），执行 `./deploy-apiduo-cn.sh 0.0.480`（内部 `up -d --no-deps apiduo-cn`，容器 healthy，`preflight.sh` 复检 `OK=43 WARN=1 FAIL=0`；唯一 WARN 已核实为近 1 小时唯一一条 `POST /v1` 是 15:49:28 的 HTTP 403 未鉴权通过请求，不计费所以无日志，ClickHouse spool/outbox 均为 0 无积压）。
- 线上 Playwright E2E（真实临时用户表单登录后验证，用后删除用户与 `user_sessions`，残留 0）**11/11 PASS**：
  - 未登录 `apiduo.cn` 首屏保留「开始使用」「查看定价」；
  - 登录后桌面端首屏无 `/dashboard` 链接，主按钮为「API 密钥」指向 `/keys`，点击后实际进入 `https://apiduo.cn/keys` 正常渲染；顶栏保留唯一「控制台」`/dashboard`；
  - 移动端抽屉打开后 DOM 中仅 1 个 `/dashboard` 链接（顶部「控制台」），非 CSS 假隐藏；
  - 第 2 项回归：`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn` 顶栏仍仅 1 个「控制台」；全程无未捕获 JS 异常。

## 5. 边界说明
- `core-4`（`tokenduo.cn`、`jieapi.cn`）仍为 `0.0.416`，不在本次升级范围内，需待其统一升级后生效。
