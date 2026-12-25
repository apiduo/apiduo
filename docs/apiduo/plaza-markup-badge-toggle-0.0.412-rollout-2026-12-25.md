# 模型广场加价票券开关上线记录 0.0.412（仅 jieapi.com）

> 2026-12-25 16:08–16:18 CST。tag `apiduo-v0.0.412`（commit `eccc3c3f4`，push main 自动发版）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.412`（repo digest `sha256:cfc720a0…`，容器镜像 ID `sha256:68a7a42a…`）。无 schema 变更。
> 仅部署 core-1（jieapi.com）；jieapi.cn、apiduo.cn 未部署、未配置，仍为 0.0.411。

## 背景与开关

用户反馈 jieapi.com 的 `claude-fable-5-2` 卡片上红色加价票券 `+60% | 1.6×`（后面还跟着分组名 `ccmax`）
与分组描述「比官方便宜77%」互相矛盾，要求**先只关 jieapi.com，另外两站别动，做成开关**。

实现（commit `eccc3c3f4`）：

- 后端新增 bool 设置 `console_setting.plaza_hide_markup_badge`（默认 `false` = 显示）：`setting/console_setting/config.go`
  的 `APIDUO:plaza-pricing` 块、`model/apiduo_option_validate.go` 白名单与 true/false 校验；`controller/model_catalog.go`
  的 `/api/models` 目录响应新增同名字段 `plaza_hide_markup_badge`。
- 前端：`web/src/features/pricing/components/offer-display.tsx`（`OfferBadgeDisplayContext` +
  `withOfferBadgeDisplay`）；`use-pricing-data` 读取目录字段；`pricing/index.tsx`（卡片 / 表格 / 对比弹窗）与
  `model-details.tsx` 的所有返回分支统一过包装，加载态到就绪态不重挂公共布局（`plaza-wide` 测试守 DOM 恒等）。
- `ModelOfferBadge` 的 `offer.isIncrease && quotable` 分支：开关为 true 时不出 `+N% | N×` 票券，也不落到活动名分支；
  折扣票券（`-50% 低至 5 折`）、划线价、限免、活动名等其它分支不受影响。
- 后台「站点设置 → 模型广场」（`plaza-settings-section.tsx`）新增「隐藏加价徽标 / Markup badges」开关，
  保存走 `/api/option/batch`；7 语 apiduo 语言包补 3 个文案键。
- 同车一起发的 0.0.411 之后本地未推提交：`2dbb4f256`（StepFun 图标映射）+ `a2b356c7a`（为其补
  `APIDUO:vendor-icons` 标记，model-provider.ts / pricing_default.go 整表包裹）、`d40301ab2`（Your discount +
  role=note + aria-label）、`48e89cd65`（辅助胶囊边框）、`e395c317d`（票券恢复到 0.0.410 版式）。
- 合并面预算 `.apiduo/merge-budget.txt`：478 files / 2393 blocks / 27424 added / 8874 deleted（markercheck 过）。

## 验证（发版前）

- Go：`go test ./model/ -run 'TestValidateApiduoOptionValue|TestOptionKeyWritable|TestValidateApiduoOptionSet'`、
  `go test ./setting/console_setting/`、`go build ./controller/ ./model/ ./setting/...` 通过。
- 前端：`bun check -b`（2978 文件 0 错）、`bun run lint`（owned 0）、`oxfmt`、`markercheck` 通过；
  vitest 相关目录 64 文件 991 用例全过（含新增：隐藏加价票券开关单测、设置页开关保存两个用例、`plaza-wide` DOM 恒等）。
- 全量 vitest 4837 例 4835 过：2 个失败均与本次改动无关 —— `models/__tests__/model-listing.test.tsx`
  的 free-request 期望值（0.0.403 FREE 徽标改动后未同步，已在干净 HEAD 对照工作树复现为既有失败）；
  `coding-plan-landing` 一条 20s 超时属全量并发下偶发（单独运行通过、干净 HEAD 亦通过）。
- 发版流水线 `Release (apiduo)` run 51752767030 成功（changelog 含 7 个提交，生成 tag `apiduo-v0.0.412`）。

## 部署记录（只动 core-1 / jieapi.com）

| 项 | 值 |
| --- | --- |
| 命令 | `cd /www/docker/apiduo && ./rolling.sh 0.0.412`（经 jump `j sh core-1`） |
| 备份 | `/www/backup/jieapi-upgrade/rolling-20261225-161318`（`mysql.sql.gz` 432M） |
| 备槽位 3003 | 16:14:18 就绪 0.0.412（先升、不吃流量） |
| 主槽位 3002 | 16:14:18 置 down 切 3003 → 排空 30s → 停 autoheal → 优雅停 37s（16:14:51–16:15:28）→ 0.0.412 就绪 16:15:31 → 回切 16:15:34 → 恢复 autoheal |
| 状态 | 主备容器均 `healthy`、镜像 `sha256:68a7a42a…`；主槽启动后 0 panic/fatal；公网 `/api/status` 200、版本 `0.0.412` |

## 开关配置与效果验证

- 经 jump 的 jieapi.com PAT 调 `PUT /api/option/batch`：
  `{"options":{"console_setting.plaza_hide_markup_badge":true}}` → 200 `saved` 该键（热生效）。
- 公网核对：`jieapi.com /api/models` → `plaza_hide_markup_badge: true`（340 模型）；
  `jieapi.cn` / `apiduo.cn` 仍 `0.0.411`，目录无该字段（默认 false，未动）。
- 无头 Chrome（1900px，jieapi.com）7/7 通过：
  - `claude-fable-5-2` 卡片无 `1.6×` / `+60%` / 加价票券（`.plaza-promo` 为 null），价格仍 `$12.8 / $64 / $0.32`（截图
    `.workbuddy/plaza-shots/markup-badge-0.0.412/jieapi-com-fable-card.png`）；
  - 列表页 `.plaza-promo[data-offer="increase"]` 计数 0；
  - `kimi-k3.2-flash` 仍出折扣票券 `-50% 低至 5 折`（discount 分支不受影响）；
  - 详情页 `/pricing/claude-fable-5-2` 无 increase 票券、无 JS 报错。

## 回滚

- 只想恢复显示加价票券：`PUT /api/option/batch` 把 `console_setting.plaza_hide_markup_badge` 写回 `false`（即时生效、零发布）。
- 代码回滚：core-1 `./rolling.sh 0.0.411`（无 schema；注意 0.0.411 不含 0.0.412 的票券版式与 StepFun 修复）。
- 另两站：jieapi.cn / apiduo.cn 仍 0.0.411；未来升级到 ≥0.0.412 时，只要不写该 option 就保持「显示加价票券」的原行为。
