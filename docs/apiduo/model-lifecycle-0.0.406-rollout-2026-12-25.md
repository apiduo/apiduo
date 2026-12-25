# 模型卡片排版对齐美化 0.0.403–0.0.406 上线记录（三站）

> 2026-12-25 10:14–11:10 CST。最终上线版本 `apiduo-v0.0.406`（commit `f0aa6c80c`，含 `845dbce08` 详情页性能优化、`fe501d9dd` 配置切片热更新修复）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.406`，image ID `sha256:d335b70cf46b850dfceb14851dfd71af3c281373a7484df19294f00a3b4e9aa3`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 版本脉络（同一天并行会话连续发版）

| tag | commit | 内容 |
| --- | --- | --- |
| `apiduo-v0.0.403` | `2c326f48e` | 本次卡片改造：排版对齐美化 + 红色动态 New 标签 + 0 价 FREE 标识 |
| `apiduo-v0.0.404` | `6f18cd199` | 文档提交触发的补发（并行会话 0.0.402 上线记录，无代码变化）；三站实跑 0.0.404 |
| `apiduo-v0.0.405` | `845dbce08` | 并行会话：详情页首屏拆分重资源与接口预取（纯前端性能） |
| （未单独发版） | `fe501d9dd` | 并行会话：`setting/config/config.go` 切片热更新先解到新值再替换（`APIDUO:config-slice-fresh`），merge-budget `474/2369/27026/8724` |
| `apiduo-v0.0.406` | `f0aa6c80c` | 本次收尾修复：价格格预留两行高度（`min-height: 4.5rem`），长缓存价换行不再导致卡片错位 |

## 发布内容

### 卡片排版对齐美化（0.0.403）

- **分区定高**：全部卡片统一占位：标题单行 `truncate`；元信息两行 `min-h-[18px]`；描述 `line-clamp-2 min-h-[2lh]`；能力 chips `h-[22px]` 限 3 个且 `nowrap`；标签 `min-h-[18px]`（无标签时 `aria-hidden` 占位）；促销槽 `h-[22px]` 恒在；价格面板固定三列 `grid-cols-[repeat(3,minmax(0,1fr))]` + `[overflow-wrap:anywhere]`；计费方式（`ModelBillingModeBadge`）移到价格面板底部；`dl` 占位 `min-h-[38px]`；footer `mt-auto`。
- **红色动态 New 标签**：红底渐变 `#ff5b64→#e11d48→#be123c` 小标签，斜向光泽扫过 `plaza-new-gloss` 4.4s、呼吸光晕 `plaza-new-breathe` 3.2s、右上角四角星 `::before` 闪烁 `plaza-new-twinkle` 2.6s；文案 `t('New')`（zh「上新」/ en「New」），`data-lifecycle="new"`。
- **0 价 FREE 标识**：新增 `web/src/features/pricing/lib/free.ts` 的 `isFreePricingModel`（仅静态 0 价：按次 `model_price<=0`；按 token `price.base_input/base_output===0` 或 `model_ratio<=0`；排除 `price_missing`、`tiered_expr`/`billing_expr` 与促销模型），`ModelFreeBadge` 翡翠绿渐变 `FREE` + 扫光（卡片与表格价格区共用）；apiduo.cn 命中 4 个 textin-* 工具模型。
- **促销折扣可见**：`ModelPromoBadge` 票根 `-20%` 强标签；`offerBadge` 优先级 promo → FREE → `DiscountBadge`；卡片与表格复用。
- **Apple 流体质感**：按下 100ms `scale(0.985)` + 松手临界阻尼弹簧 `linear()` 400ms、指针主题色高光 `--plaza-spot`、reduced-motion / reduced-transparency 降级。

### 长价格错位修复（0.0.406）

- 线上真实数据下（jieapi.cn `/pricing` 第一行 `hy4.1-flash` / `hy4-flash` / `kimi-k3.2-flash`），「缓存读取」列 `¥0.0064 / 1M` + 划线 `¥0.008` 在 1300px 视口会折成两行，原 `.plaza-card__cell { min-height: 3.75rem }` 只预留一行价格，导致该卡价格面板比同排其它卡高 18–20px、底部不齐。
- 修复：`.plaza-card__cell` 的 `min-height` 提高为 `4.5rem`（预留 标签行 + 两行价格 + 原价行），并同步注释；单文件 CSS 改动（`plaza-badges.css`，4 增 3 删），不触碰合并面预算。

### 测试与检查

- 前端：`bun x vitest run src/features/pricing/__tests__ src/i18n/__tests__/apiduo-locales.test.ts` → 29 文件 499 测试通过；`bun check -b` 2,976 文件 0 错；`oxfmt --check` 通过；`go run ./tools/markercheck -cost` 通过（`474/2369/27026/8724`）。
- 说明：`oxlint` 对 `model-details-apps.tsx` 报 4 处 `no-nested-ternary`，来自并行会话 0.0.405 新增文件，与本次卡片改动无关（`web/src/features/pricing/components` 下本次涉及文件 0 报错）。

## 升级过程（0.0.406）

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 10:58:31 备份 `/www/backup/apiduo-cn/pre-0.0.406-20261225-105831`（mysql dump + compose/env/inspect）→ `/tmp/aiprod_upgrade_0406.sh 0.0.406` → `deploy-apiduo-cn.sh 0.0.406` 单实例重创 20 s，10:58:58 done `version=0.0.406`；healthy；preflight `OK=44 WARN=0 FAIL=0` |
| jieapi.com（core-1） | 10:59:02 备份 `/www/backup/jieapi-upgrade/schema-20261225-105902`（431M）→ 主槽先 down 切旧版备槽 3003（公网 0.0.404）→ 11:00:35 暂停 autoheal → 主槽优雅停 149 s → 11:03:07 主槽 0.0.406 → 11:03:35 healthy → 回切 3002（公网 0.0.406 11:03:38）→ 11:05:46 备槽 0.0.406 → 11:05:47 恢复 autoheal；主备 healthy |
| jieapi.cn（core-4） | 11:06:12 备份 `/www/backup/jieapi-cn-upgrade/0.0.406-20261225-110612`（mysql 768M）；`ghcr.nju.edu.cn/apiduo/apiduo:0.0.406` 拉取后 tag 官方名（image ID 与 ai-prod 一致 `sha256:d335b70c…`）→ 旧版备槽 3002（0.0.405）接流 → 主槽优雅停 61 s → 11:08:54 主槽 0.0.406 → 回切 3000（11:08:59 公网 0.0.406）→ 备槽升 0.0.406 后停回 `Exited (0)` → 11:10:07 恢复 autoheal |

公网 `/api/status` 三站均为 `0.0.406`；五个应用容器镜像 image ID 均为 `sha256:d335b70c…`（ai-prod `apiduo-cn healthy`；core-1 `jieapi-apiduo` / `jieapi-apiduo-standby` healthy；core-4 `jieapi-cn-apiduo` 运行、备槽 `Exited (0)`、autoheal healthy）。

## 线上复核

- jieapi.cn `/pricing`（0.0.406）实拍：
  - 1900×1100：首屏 20 张卡片全部同高（card 533px、价格面板 158px、价格格均 72px）；红色「New」标签 12 个、`-20%` 票根促销 3 个均正常。
  - 1300×1000：首行三张长价格卡（`Cache Read ¥0.0064 / 1M` / `¥0.0128 / 1M` 折行）价格面板仍等高（158px），`Dynamic Pricing` 与 `Groups` 行对齐，同排卡片底部齐平。
- 截图：`.workbuddy/plaza-shots/0.0.406/jieapi-cn-406-wide.png`、`jieapi-cn-406-1300.png`、`jieapi-cn-406-row-closeup.png`。
- 回滚：应用回退到 `0.0.404` 即可（纯前端静态资源 + CSS，无 schema）；`fe501d9dd` 为配置热更新修复，回退不影响已持久化配置。
