# 模型卡片面板等高 0.0.408 / 0.0.409 上线记录（三站）

> 2026-12-25 11:24–12:30 CST。`apiduo-v0.0.408`（commit `e5520f37a`）与 `apiduo-v0.0.409`（commit `3917d9574`，父提交 `438160123` 并行会话卡片元信息行移除）。
> 镜像：0.0.408 `sha256:572826ab…`，0.0.409 `sha256:d6f97996…`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 背景：0.0.407 全量审计

0.0.407 为详情页二轮性能优化（`51ad19260`，并行会话发 ai-prod / core-4，core-1 于 11:25–11:31 补升）。在 0.0.407 上对三站全部模型卡片翻页审计（jieapi.cn 84、apiduo.cn 111、jieapi.com 340），发现除 `-20%` 票根、红色 New、FREE 徽标正常外，价格面板仍有三类高度不一致（同排其它卡 158px / 1300px 下 154px）：

| 卡片类型 | 面板高度 | 出现位置 | 原因 |
| --- | --- | --- | --- |
| 未配置价格卡（`price_missing`） | 106 / 102 | jieapi.cn 5 张、apiduo.cn 11 张 | 只有一行「Price not configured」，价格网格仅 20px |
| 任务计费卡（按秒/积分，带说明行） | 182 / 178 | apiduo.cn 17 张（视频模型）、jieapi.com 12 张（happyhorse / jev / kling / minimax / seed-audio） | 单格 72px + 说明行（× resolution factor、示例价等）16px + 8px 间距 |
| 时段计费卡（3 列价格 + 说明行） | 182 / 178 | apiduo.cn 2 张（deepseek-flash、deepseek-v4-pro） | 3 个价格格 72px + 「当前时段价格」说明行 |
| 长标签任务计费卡 | 179 / 174 | jieapi.com 1 张（seed-audio-1.0） | 任务标签按上游描述换行 2–3 行，单格 69px + 说明行 |

## 0.0.408（`e5520f37a`）

- `plaza-badges.css`：新增 `.plaza-card__grid { min-height: 4.5rem }`（价格网格恒占一格高度，未配置价格/仅说明文本的卡片由 20px 撑到 72px）；`.plaza-card__cell--task { min-height: 3rem }`（任务计费单格，48 + 8 + 16 = 72）。
- `model-card.tsx`：价格网格加 `plaza-card__grid`；任务计费格加 `plaza-card__cell--task`（`dynamicSummary.isTaskUsage`）。
- `model-details-apps.tsx`：`RankBadge` / `GrowthChip` 4 处嵌套三元（oxlint `no-nested-ternary`，lint 基线记录的遗留欠账）改 `if/else` 链，包在 `APIDUO:pricing-lint` 标记块内；`web/scripts/lint-baseline.json` 移除该文件条目（收紧 4 条）。
- `model-cards.test.tsx`：补两处回归断言（`.plaza-card__grid` 含未配置价格文本；`× resolution factor` 前一兄弟节点为 `plaza-card__cell--task`）。
- 合并面预算：`475 / 2374 / 27138 / 8761`。
- 测试：pricing + locales 29 文件 499 测试、`bun check -b` 2,976 文件 0 错、`oxfmt`、`markercheck` 通过。
- 部署：ai-prod 11:50:30（备份 `pre-0.0.408-20261225-115006`，18 s）；core-1 11:50:32 备份 `schema-20261225-115032` → 主槽停 302 s（触 `-t 300` 上限）→ 11:57:08 主槽 0.0.408 → 11:57:39 回切 → 11:59:49 备槽 0.0.408 + autoheal；core-4 12:00:08 备份 `0.0.408-20261225-120008` → 主槽停 61 s → 12:02:47 主槽 → 12:02:51 回切 → 12:03:59 备槽 `Exited (0)` + autoheal。
- 0.0.408 审计：jieapi.cn 84/84 全 158；apiduo.cn 109/111 为 158、2 张时段计费卡 182（deepseek-flash/v4-pro）；jieapi.com 339/340 为 158、1 张 seed-audio-1.0 179。

## 0.0.409（`3917d9574`）

- `plaza-badges.css`：`.plaza-card__panel { min-height: 11.125rem }`（178px），`@media (min-width: 1700px)` 下 `11.375rem`（182px）——即标准面板 154/158 + 一行 16px 说明 + 8px 间距；`.plaza-card__mode { margin-top: auto }` 把计费方式贴到面板底部，余量落在价格与计费方式之间。时段计费、任务计费、长标签三类卡片由 `min-height` 兜底，不再依赖内容高度。CSS 在自有文件，不改合并面预算。
- 父提交 `438160123`（并行会话）：卡片移除「上下文 / 流量占比 / 别名」元信息行（按用户反馈）；本次一并随 0.0.409 上线。
- 验证（`/tmp/wt409` 干净工作树 438160123 + 本次 CSS）：pricing + locales 29 文件 499 测试、`bun check -b` 2,976 文件 0 错、`oxfmt`、`markercheck` 通过；本地预览 1900/1300/390 三宽度全部卡片同高。
- 部署：ai-prod 12:16:39 备份 `pre-0.0.409-20261225-121639` → 12:17:06 done（20 s），healthy / preflight 44 OK / restarts=0；core-1 12:17:09 备份 `schema-20261225-121709` → 主槽停 34 s → 12:19:15 主槽 0.0.409 → 12:19:47 回切（公网 0.0.409）→ 12:21:55 备槽 0.0.409 + autoheal；core-4 12:22:09 备份 `0.0.409-20261225-122209`（mysql 768M）→ `ghcr.nju.edu.cn` 镜像 ID 与官方一致 → 主槽停 60 s → 12:24:48 主槽 → 12:24:52 回切 → 12:26:00 备槽 `Exited (0)` + autoheal。

## 0.0.409 线上全量审计（最终）

| 站点 | 宽度 | 卡片数 | 面板高度（px） | 行对齐异常 | 横向溢出 | FREE / New / 促销 |
| --- | --- | --- | --- | --- | --- | --- |
| apiduo.cn | 1900 | 111 | 全部 182 | 0 | 0 | 4 / 3 / 0 |
| apiduo.cn | 1300 | 111 | 全部 178 | 0 | 0 | 4 / 3 / 0 |
| apiduo.cn | 390 | 111 | 全部 178 | 0 | 0 | 4 / 3 / 0 |
| jieapi.cn | 1900 | 84 | 全部 182 | 0 | 0 | 0 / 7 / 3 |
| jieapi.com | 1900 | 340 | 全部 182 | 0 | 0 | 0 / 7 / 2 |
| jieapi.com | 390 | 340 | 全部 178 | 0 | 0 | 0 / 7 / 2 |

（行对齐异常 = 同排卡片 card 高度 / 面板高度 / `dl` 顶部 / footer 顶部任一不一致。）

公网 `/api/status` 三站均为 `0.0.409`；五容器镜像 `sha256:d6f97996…`。截图：`.workbuddy/plaza-shots/0.0.409/`（jieapi-cn / apiduo-cn 的 1900、1300、390 亮/暗、EN、首行特写）。

## 回滚

纯前端 CSS/TSX 改动，无 schema；回退镜像到上一版本即可（0.0.408 回 0.0.407，0.0.409 回 0.0.408）。`438160123` 仅移除卡片元信息行，回退不影响数据。
