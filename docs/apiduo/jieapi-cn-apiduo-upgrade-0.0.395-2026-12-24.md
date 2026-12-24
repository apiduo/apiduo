# 0.0.395 上线记录：Token Plan 落地页首开优惠高亮与套餐卡排版对齐

> 2026-12-24 16:40–16:48 CST。
> 0.0.395 = 0.0.394（生产代码线 `fix/first-purchase-per-plan`，`13a00f8f1`）+ 提交 `7ca7fac73`
> `feat(coding-plan): 落地页首开优惠高亮与套餐卡排版对齐`（cherry-pick 自 main 线 `8faf911f6`）。
> Release run `51546653383` 成功，tag `apiduo-v0.0.395`；
> 镜像 index digest `sha256:9a16520d67940361a29227745b59f00901b9e0a46d8838c963a811bddb5839c5`，
> 本地 image ID `sha256:9de6c61ace4d97eb6cb23f3e193d9c53b7e9e76528ec8139329a6d4c5e4863a6`（core-4 / ai-prod 一致）。

## 0. 背景与改动

用户反馈落地页套餐卡两处问题：① Lite 首开优惠不醒目；② 「最受欢迎」标签被推荐档的流光描边划过/遮挡；并要求四张套餐卡排版对齐。

### 改动内容（`7ca7fac73`，13 文件 +262/−16）

- **首开档高亮**（`controller/apiduo_coding_surface.go` 公开接口新增 `first_purchase_only` 字段；`web/.../coding-plan-landing.tsx` / `.css`）：
  - 卡片顶部新增暖金「首开特惠」标签（`Gift` 图标 + 呼吸光晕），`cpl-plan-tags` z-index 提到 5，盖过 `.cpl-plan--hot::before`（z-index 3）与卡片内容；Pro「最受欢迎」标签同样不再被描边压住。
  - 首开卡片加暖金描边/顶部暖光（`cpl-plan--first`）、副标题改为暖金渐变文字 + `Sparkles` 图标、CTA 改为暖金实心按钮（与 Pro 蓝色实心按钮并列作为两个主推）。
  - 7 语 apiduo i18n 新增 `First-purchase offer`（zh 首开特惠 / zh-TW 首開特惠 / ja 初回購入特典 / fr Offre première commande / ru Выгода первой покупки / vi Ưu đãi mua lần đầu）。
- **卡片排版对齐**：
  - 副标题区 `.cpl-plan-sub` 固定两行高度（`min-height: 3em; line-height: 1.5`），首开档渐变文字不加垂直 padding，不额外占高度。
  - 价值面板 `.cpl-value-top` 改为「倍率 + 额度价值」竖排成组（`.cpl-value-head`）、折扣徽章右侧固定不换行、不截断（修复「额度价值」被压缩省略与 Lite 徽章换行问题）。
  - 入门档缺少的「额度倍数」「包含上一档全部模型」两行用 `.cpl-feats-spacer` 占位补齐，保证四张卡的模型区、查看模型对比与底部按钮在同一水平线。

### 实测对齐（生产 1440 视口，tokenduo.cn）

`cpl-plans > cpl-plan` 四张卡（Lite/Pro/Max/Ultra）：副标题高度 39px、价格 top 1475、价值面板 1559、权益区 1656、模型区 1828、对比链接 1973、按钮 2002、卡高 720——**逐项一致**；Lite 权益 li 数 6（4 条真实 + 2 条占位），其余 6；Lite 卡片类 `cpl-plan--lite cpl-plan--first`，标签 `首开特惠`；Pro 标签 `最受欢迎`。

## 1. 测试与检查（release 分支 `release/apiduo-0.0.395`）

- Go：`TestUserListPublicCodingPlans`（新增断言 `first_purchase_only=true`）、`TestBalancePayFirstPurchaseOnlyScopedToThisPlan`、`TestFirstPurchase*` 通过。
- 前端：`vitest run src/features/apiduo-coding-plan` 28 文件 **429 通过**（含新增「首开标签+横幅」「非首开不渲染」「入门档占位行对齐」用例）；`bun check` 2942 文件 0 类型错误。
- 格式：`oxfmt --check` 通过；`oxlint` 仅 1 条既有错误（`coding-plan-landing.tsx` 页脚 `new Date().getFullYear()` 的 react purity，非本次引入）。
- `markercheck`：`added 26268 -> 26270（多出 2）` 为 `origin/main` 既有基线差异（已在干净 `origin/main` worktree 复现），本次改动文件均为 apiduo 自有文件，未新增合并面。
- 浏览器预览：先在 tokenduo.cn 线上页注入候选 CSS/DOM 验证对齐，再到本地分支落地并在生产复核；截图 `docs/apiduo/e2e-0.0.395/tokenduo-landing-0.0.395.png`、`...-lower.png`、`tokenplan-apiduo-landing-0.0.395.png`。

## 2. 上线：jieapi.cn / chatfire.cn / tokenduo.cn（core-4，0.0.394 → 0.0.395）

| 时刻（CST） | 步骤 |
|---|---|
| 16:40:09 | nju 镜像拉取 0.0.395，digest 与官方一致，tag 为 `ghcr.io/apiduo/apiduo:0.0.395` |
| 16:40:49 | 备份 `/www/backup/jieapi-cn-upgrade/395-20261224-164049/`（mysql 768M + app.env/compose/4 份 vhost/inspect），停 `autoheal` |
| 16:41:58 | 旧版 0.0.394 备槽（3002）启动，4 份 vhost 切 3002 并 reload（16:42:00） |
| 16:42:10 | 排空旧 nginx worker：32 个旧 worker 中 2 个滞留，TERM 后清零，新世代 32 worker |
| 16:42:31–16:43:31 | `docker stop -t 120 jieapi-cn-apiduo`：**60 s** 优雅退出（命中 `SHUTDOWN_TIMEOUT_SECONDS=60`） |
| 16:43:31–16:43:32 | 重建主槽 0.0.395 就绪（无迁移；启动日志 2 条 `database migration started`、`Unresolved log gap` 5 条既有 pending，不阻塞启动） |
| 16:43:36 | 4 份 vhost 切回 3000 并 reload，公网双域名 0.0.395 |
| 16:43:43 | 排空回切旧 worker：1 个滞留 TERM 清零，32 worker 单世代（16:43:35） |
| 16:44:04–16:44:40 | 备槽升 0.0.395 验证后停回（`Exited (0)`），`autoheal` 恢复 healthy |

- 终态：主槽 `jieapi-cn-apiduo` 0.0.395 running，镜像 ID `sha256:9de6c61a…`；备槽 0.0.395 `Exited (0)`；32 worker 单世代；公网 jieapi.cn / tokenduo.cn 均 0.0.395。
- 窗口（16:40:30–16:46:30）访问日志：
  - jieapi.cn 360 请求，5xx 1 条（16:41:44 `504 POST /v1/chat/completions`，切流前的应用层超时）；
  - tokenduo.cn 5 请求全 200；chatfire.cn 1,733 请求 0×5xx（13×410 关停页）；test.jieapi.cn 0。
  - 三份 nginx error log upstream 失败 **0**；应用日志 panic/fatal **0**。
- 本次 60 s 强制停新增一条 `/data/log_spool/log-gap-73405ed4…pending`（既有未核销 gap 共 5 条，仍 `logReplayBlocked=true`，待人工核对，未处理）。

## 3. 上线：apiduo.cn（ai-prod，0.0.394 → 0.0.395）

| 时刻（CST） | 步骤 |
|---|---|
| 16:45:16 | 备份 `/www/backup/apiduo-cn/pre-0.0.395-20261224-164516/`（28M：mysql.sql.gz + compose/deploy 脚本 + 两份 env + inspect + status-before） |
| 16:45:22–16:46:18 | `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.395`：拉镜像（digest 一致）→ 重建 `apiduo-cn` → `version=0.0.395`，**56 s**（单实例重创断流约 2 秒） |
| 16:46:16 | 新容器启动（`started=2026-12-24T08:46:16Z`），restarts=0；16:47:04 healthy；preflight `OK=44 WARN=0 FAIL=0` |

- 验证：本地 39047、`https://apiduo.cn/api/status`（full）、`https://tokenplan.apiduo.cn/api/status`（coding，origin `https://tokenplan.apiduo.cn`）均 0.0.395；两站首页 200；两域名落地页均渲染 `首开特惠` 标签与对齐布局（截图见 e2e-0.0.395）。
- 公网目录 `/api/apiduo/coding-plans/public`：Lite `first_purchase_only=true`，其余 4 档 false，5 档价格/额度未变。
- 窗口（16:44–16:49）访问日志：`apiduo.cn.log` 2×200；`tokenplan.apiduo.cn.log` 23 请求（21×200、**2×502**：16:46:14–15 `POST /v1/messages?beta=true` 落在单实例重建的 2 秒空窗内，属预期短断流）；nginx error log 无 upstream 失败匹配；应用日志 panic/fatal 0。

## 4. 回滚

- core-4：按同流程用 0.0.394（`ghcr.io/apiduo/apiduo:0.0.394`，本机镜像仍在）滚动；备份见 `395-20261224-164049`。
- apiduo.cn：`/opt/apiduo-cn/.env` 写 `APIDUO_IMAGE_TAG=0.0.394` 后 `docker compose -f docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn`（或备份 `pre-0.0.395-20261224-164516` 还原 compose/env）。
- 无数据库 schema 变更；api 返回字段仅新增 `first_purchase_only`（旧前端忽略）。

## 5. 分支与待办

- 发布分支 `release/apiduo-0.0.395`（基于生产线 `d0420a755`，含 `7ca7fac73`）已推 origin + tag `apiduo-v0.0.395`；main 线对应提交 `8faf911f6` 已推分支 `fix/landing-first-purchase-prominence`。`origin/main` 仍缺 `13a00f8f1`（首开限购按本计划）与 `7ca7fac73`/`8faf911f6`；待 rc.53 合并线稳定后把 `fix/first-purchase-per-plan` 与 `fix/landing-first-purchase-prominence` 合入 main。
- core-4 `/data/log_spool` 未核销 log gap 5 条未处理；`SHUTDOWN_TIMEOUT_SECONDS=60` 保留。
