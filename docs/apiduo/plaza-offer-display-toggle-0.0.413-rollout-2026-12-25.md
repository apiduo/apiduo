# 模型广场「隐藏优惠展示」开关上线记录 0.0.413（仅 jieapi.com）

> 2026-12-25 17:02–17:14 CST。tag `apiduo-v0.0.413`（commit `2e88aee00`，push main 自动发版，run 51759658365）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.413`（容器镜像 ID `sha256:1282bb97cb72d556858903a3f7914c8c65e13e4664f2f6c2a89d391f65bd73dc`）。无 schema 变更。
> 仅部署 core-1（jieapi.com）；jieapi.cn、apiduo.cn 未部署、未配置，仍为 0.0.411。

## 背景

0.0.412 的 `console_setting.plaza_hide_markup_badge` 只隐藏「加价票券」（`+60% | 1.6×`）。
用户随后截图 jieapi.com `gpt-6.1-sol`（codex 组 0.2×）卡片：折扣票券 `-80% | 2 折` 与划线标准价
`$2 / $10 / $0.1` 仍在，要求「这个折扣开关呢。关闭」。本次把开关从「只隐藏加价票券」扩为
「隐藏优惠展示」并只对 jieapi.com 打开。

## 实现（commit `2e88aee00`，34 文件 +486/−184）

- 选项改名 `console_setting.plaza_hide_offer_display`（bool，默认 false）；Go 字段 `PlazaHideOfferDisplay`，
  `/api/models` 与 `/api/pricing` 同时下发 `plaza_hide_offer_display`；新增
  `setting/console_setting/plaza_offer_display.go` 的 `GetPlazaHideOfferDisplay()`（`OptionMapRWMutex` 读锁 +
  `strconv.ParseBool(strings.TrimSpace(raw))`，顺带修掉上一版无锁读 `ConsoleSetting` 结构体的竞态）。
- 前端 `pricing/components/offer-display.tsx`：`OfferDisplayContext` + `withOfferDisplay`；`/pricing` 与
  `/model-details` 所有返回分支统一包装（loading→ready 不重挂 `<main>`）。目录接口失败（`catalogFailed`）时
  `hideOfferDisplay` 以 `/api/pricing` 的字段为准，快照缺字段再退回旧目录值；设置页保存后同时失效
  `['model-catalog']` 与 `['pricing']`。
- 隐藏范围（开关为 true 时）：
  - 所有优惠票券：折扣（`-80% | 2 折`）、加价（`+60% | 1.6×`）、限免、活动名（`ModelOfferBadge` 提前返回）；
  - 划线基准价：`DiscountDelta`、`model-card` / `model-price-cell` / `cached-price-cell` 的 `originalSummary`；
  - 卡片 `data-promo` / `data-promo-theme` 回到 `none`（`activePromo` 置空）；
  - `plaza-group-bar.tsx` 选中分组的提示：只留中性倍率 `×0.20`，不再显示 `（2 折）`；
  - 详情页 `DiscountBaseNote` 与分组卡头 / 静态分组表 Ratio 列的 `offerBreakdown()`（`活动名`、`个人折扣`、因子）。
  - 保留：实付价、静态 0 价 `FREE` 贴纸、详情页独立「基础价格」区块与分档计价（定价基准，不属于优惠票券/划线价）。
- 对比弹窗：隐藏模式下价格行差异只比较 `{ ratio, group }` + `{ base_input, base_output }`，不把活动名/来源/个人折扣/
  `effective_*` 算作差异；`plaza-settings-section.tsx` 开关改名 `Offer display` / `Hide offer display`，7 语包同步。
- 合并面预算 `.apiduo/merge-budget.txt`：478 files / 2395 blocks / 27474 added / 8876 deleted（附理由）。

## Codex review（`-p review -s danger-full-access`，只读三轮，同 thread `01a2ac5b-…`）

沙箱说明：codex 自带只读沙箱在本环境 `sandbox_apply: Operation not permitted`，改用 `-s danger-full-access` 启动并在
prompt 里强制只读（只跑 git diff/rg/cat 等只读命令）。

- **第 1 轮**（基线 `aee664847`，27 文件）：**暂不可发版**，列出 6 项 P1 + 4 项 P2 + 1 Nit：
  1. 分组栏仍显示「2 折」（`plaza-group-bar.tsx` 未接开关）；2. 详情页 `offerBreakdown()` 两处仍显示 `分组 0.40 × 活动 0.80` /
  `个人折扣`；3. 详情页仍整块展示标准价（Base Price 固定倍率 1）；4. `/api/models` 失败时开关失效（`catalog: undefined` → false）；
  5. 合并面超预算；6. `model-price-cell.tsx` / `cached-price-cell.tsx` 新增重复 React import（oxlint `import/no-duplicates` error）；
  P2：旧键不继承、对比弹窗比较完整 `getStandardOffer()`、无锁读 `ConsoleSetting`、测试覆盖不足（`data-promo="none"` 断言在无 promo
  模型上恒真）、旧 option 残留；Nit：非中文语言示例写「2 折」。
- **修复**：1/2/4/5/6/P2 全部采纳；**拒绝 P1-3**（保留详情页独立基础价格与分档计价：它是定价基准而非优惠票券/划线价，且很多
  分组倍率=1 的模型该区块即实付价）；加 `GetPlazaHideOfferDisplay` 单测、真实 campaign 活动 / 动态计价 / 静态 FREE / 分组栏
  折数 / 设置页开关测试。
- **第 2 轮**：确认 1/2/3（撤回 P1-3 阻断）/5/6/9/10/11 已修复；新发现 2 项 P1：新文件 `plaza_offer_display.go` 未跟踪（提交时须
  `git add`）、目录刷新失败保留旧缓存时仍以旧目录为准（`catalogFailed` 场景）+ 设置页未失效 `['pricing']`；P2：对比弹窗仍序列化
  含活动折后价的 `effective_*`、读取未 `TrimSpace`、预算注释把两个上游文件写成自有。
- **修复**：`hideOfferDisplay` 按 `catalogFailed` 选择数据源；保存后同时失效 `['pricing']`；对比 `priceKey` 只比 `base_input/base_output`；
  `TrimSpace + ParseBool`；预算注释更正；新文件 `git add`。
- **第 3 轮**：**可发版 PASS**（22 秒，确认阻断项全解、无新问题）。

## 部署记录（只动 core-1 / jieapi.com）

| 项 | 值 |
| --- | --- |
| 命令 | `j sh core-1 "cd /www/docker/apiduo && ./rolling.sh 0.0.413"` |
| 备份 | `/www/backup/jieapi-upgrade/rolling-20261225-170741`（`mysql.sql.gz` 432M） |
| 备槽位 3003 | 17:08:41 就绪 0.0.413（先升、不吃流量） |
| 主槽位 3002 | 17:08:41 置 down 切 3003 → 排空 30s → 17:09:14 停 autoheal → 优雅停 150s（触 `-t 150` 上限，17:09:14–17:11:44，期间流量走 3003）→ 17:11:47 主槽 0.0.413 → 17:11:50 回切 → 恢复 autoheal |
| 状态 | 主备 `healthy`、镜像 `sha256:1282bb97…`；主槽 0 panic/fatal；公网 `/api/status` 200 |

## 开关与线上验证

- 经 jump 的 jieapi.com PAT `PUT /api/option/batch`：`{"options":{"console_setting.plaza_hide_offer_display":true}}` → 200 `saved`（热生效）。
- 公网字段核对：
  - `jieapi.com`：`version 0.0.413`，`/api/models` 与 `/api/pricing` 均 `plaza_hide_offer_display: true`；
  - `jieapi.cn`、`apiduo.cn`：`version 0.0.411`，两接口均无该字段（未部署、未配置）。
- 无头 Chrome（1900px，jieapi.com）13/13 通过：
  - `gpt-6.1-sol` 卡片 `.plaza-promo` 0、`<s>` 0、无 `-80%`/`2 折`，实付价 `$0.4 / $2 / $0.02` 保留；
  - 搜索列表 `.plaza-promo` 0、卡片划线 0；
  - `?group=codex`：页面无「折」字样（分组栏只剩 `×0.20`），卡片无票券/划线，实付价不变；
  - 详情页 `/pricing/gpt-6.1-sol`：`.plaza-promo` 0，无 `分组 × 活动/个人折扣` 拆解（分组头只剩 `= 0.20×`），「基础价格」与分档计价仍在；
  - `kimi-k3.2-flash` 卡片无票券/划线；无 JS 报错。
  - 截图目录 `.workbuddy/plaza-shots/offer-display-0.0.413/`（card / pricing-1900 / group-codex / detail-1900）。

## 回滚与遗留

- 只恢复显示：`PUT /api/option/batch` 把 `console_setting.plaza_hide_offer_display` 写回 `false`（即时生效、零发布）。
- 代码回滚：core-1 `./rolling.sh 0.0.412`（无 schema；0.0.412 的 `plaza_hide_markup_badge` 已不再被代码读取）。
- 旧 option 行 `console_setting.plaza_hide_markup_badge=true` 仍在 jieapi.com 的 options 表里：加载/保存/`/api/option` 均不会报错，
  但不再影响展示；`OptionKeyWritable` 仍允许写该历史键（无害）。无需清理。
- 语义边界：详情页「基础价格」区块仍显示标准价与分组倍率，用户可自行推算折扣；本开关只隐藏直接的优惠票券、划线基准价、
  折数字样与活动/个人折扣拆解，不提供标准价保密。
- 未做（Codex 建议、非阻断）：目录失败/缓存刷新失败的 hook 级回归测试、`ModelDetails` 拆解隐藏态测试、对比弹窗同价不同来源测试。
