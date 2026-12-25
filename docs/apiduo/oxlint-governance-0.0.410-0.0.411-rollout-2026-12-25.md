# oxlint 1.72→1.93 自有文件 51 项治理上线记录 0.0.410 / 0.0.411（三站）

> 2026-12-25 12:35–13:57 CST。发布 tag：`apiduo-v0.0.410`（commit `67b4f8fbe`，手动 dispatch）、`apiduo-v0.0.411`（commit `3543b3e17`，push 自动触发）。
> 镜像：0.0.410 `sha256:875b0a7a3e00ac5671ffbc1a4898ce733d1373309ba29d8ffa5175bc4b58e971`；0.0.411 `sha256:55e8ca57ed2b8ae7d1e1b0dca8b9b88683af6bd403851111d39b72d16ff9a5fc`（ai-prod / core-1 / core-4 各自一致）。无 schema 变更。
> 排期与明细：`docs/apiduo/oxlint-1.93-governance-plan-2026-12-25.md`。

## 上线内容

### 0.0.410 —— WP1–WP4（owned 51 → 11）

- **WP1**（`70aed6f91`，8 文件 / 8 键）：`replace`→`replaceAll` ×2；`coding-plan-usage-chart` 累计求和改纯函数 `cumulativeTotals`；`token-picker` 模块级 `nudgeShown` 改 `consumeNudge()` 惰性初始化；`profiles-panel` 渲染期上报改 `useEffect + ref`；`coding-plan-seat-dialog` `form.watch` → `useWatch`；两处测试夹具去掉 `useReactTable`。
- **WP2**（`cf85d2fba`，12 文件 / 12 键）：appearance / artifact-storage 设置区 props→draft 同步改渲染期 previous-value；observability `bodyModeLabel` 去 `useMemo` 直接计算；plaza-scenes-editor / iframe-view 图标改 `createElement`；use-plaza-scenes-draft latest-ref 移 effect；billing 视口键渲染期重置游标；advanced-async 弹窗 `dialogStateFromValue` + 渲染期归位；nav-apps-section 一次性种子改 state + 渲染期；apiduo-mcp 默认令牌渲染期选中；apiduo-trace-cell 打开时缓存判定移渲染期；min-active-keys `field.ref` 解构。
- **WP3**（`e9d4edbdd`，10 文件 / 11 键）：console `?pay=` 惰性初始化；invite-card 自动弹窗渲染期归位 + `now` 挂载快照；coding-plan-plans `planCtaIcon` 改为返回 `createElement` 元素；purchase-dialog 失败态/换套餐归位改渲染期（`requestSeqRef` 序号 effect 保留）；tokens-card / usage-page / usage-panel 时钟改挂载快照；invite-capture 初值按邀请码派生；coding-shell / apiduo-login 页脚年份提 `FOOTER_YEAR` 常量。
- **WP4**（`cb87498cd`，6 文件 / 9 键）：announcement-timeline 阶段时钟改挂载快照；balance-runway-card / capacity-planner 时间窗+时区改 `useState` 惰性初始化；retention-board 时区惰性 + 筛选翻页重置改渲染期；growth/index 防抖关键词渲染期归位、`stale` 用挂载 `nowSec`、RulePanel 查询副本渲染期同步；ops/index 时间窗右端点改在 `queryFn` 内 `windowOf()` 现算、下钻翻页渲染期归位、IncidentBoard `since` 快照。
- 同车并行会话提交：`192dbfc66`（卡片 P0 降噪）、`9b9566954`（折扣按分组展示）、`f616918cd`（分组筛选中文折数）。
- 验证：各 WP 见排期文档；合计 `bun check -b` 2,977 文件 0 错、WP 相关 vitest（496 + 1,614 + 477 + 116 用例）全过、oxfmt 通过、markercheck 通过。
- 发版说明：推送时 HEAD 为 `[skip release]` 文档提交 `67b4f8fbe`，自动发版被跳过，改用 `gh workflow run brand-release.yml -R apiduo/apiduo --ref main` 手动 dispatch 得到 0.0.410（13:23:54Z 起）。

### 0.0.411 —— WP5（owned 11 → 0） + WP6 基线收敛

- **WP5**（`3543b3e17`，8 文件 / 11 键 / 19 诊断）：
  - `composer.tsx`：`surfaceRef` → state 回调 ref（7 处 `boundary={surface}`）；`capability` 用 `useMemo(() => capabilityFor(model), [model])` 记住（纯查表），使 `attachFiles` 依赖的 `maxRefs` 被 React Compiler 接受（`preserve-manual-memoization` 2 条清零，`attachFiles` 本身未改）；`freshId` 跟随 `refs` 的判定改渲染期归位。
  - `chat-workspace` / `image-stage` / `video-workspace` / `apiduo-particles`：latest-ref 渲染期赋值移入无依赖 `useEffect`。
  - `stream-progress`：相位由 `phaseForStatus(status)` 直接映射并渲染期归位，effect 只保留 COMPLETE 660 ms / ERROR 560 ms 延迟收尾。
  - `image-stage`：model 切换后的比例/分辨率归一化改渲染期（仅取值变化时 `setState`，无循环）。
  - `popover`：关闭时 `setPos(null)` 从 `useLayoutEffect` 移到渲染期归位。
  - `provider`：节日皮肤抽纯函数 `activeHolidayOf` + `useMemo` 派生，`publish` 不再回传 setState（只保留 DOM 发布）。
- 同车并行会话提交：`3fac64f74`（票券容器挪出 `.plaza-offer` 修复截断）。
- 验证：`apiduo-playground` + `apiduo-appearance` + `playground` 16 测试文件 105 用例通过；`bun check -b` 2,977 文件 0 错；oxfmt / markercheck 通过；`node scripts/check-lint.mjs` → owned 0。
- **WP6**（`43ab3851d`）：`check-lint --update` 把上游文件遗留诊断写入 `web/scripts/lint-baseline.json`（234 文件 / 278 键；上游 rc.53 合并 + oxlint 1.93 新规则，移除 2 个上游已修文件条目）；`bun run lint` → `lint: ok (owned 0, legacy upstream 278 entries across 234 files)`。`[skip release]`，不需要发版。

## 部署记录

| 站点 | 0.0.410（13:29–13:38） | 0.0.411（13:44–13:55） |
| --- | --- | --- |
| apiduo.cn（ai-prod） | 13:29:01 done（18 s）；备份 `pre-0.0.410-20261225-132837` | 13:45:02 done（21 s）；备份 `pre-0.0.411-20261225-134434`；healthy、preflight `OK=44 WARN=0 FAIL=0` |
| jieapi.com（core-1） | 备份 `schema-20261225-132904`；主槽停 40 s；13:31:17 主槽 0.0.410；13:31:49 回切；13:33:57 备槽 0.0.410 + autoheal | 备份 `schema-20261225-134505`；主槽停 116 s；13:48:34 主槽 0.0.411；13:49:05 回切；13:50:58 备槽 0.0.411 + autoheal |
| jieapi.cn（core-4） | 备份 `0.0.410-20261225-133419`；主槽停 61 s；13:36:55 主槽 0.0.410；13:36:59 回切；13:38:07 备槽 `Exited (0)` + autoheal | `ghcr.nju.edu.cn` 镜像 ID 与官方一致；备份 `0.0.411-20261225-135119`；主槽停 61 s；13:53:54 主槽 0.0.411；13:53:59 回切；13:55:07 备槽 `Exited (0)` + autoheal |

复核：三站公网 `/api/status` 均为 `0.0.411`；五个应用容器镜像 `sha256:55e8ca57…`（0.0.410 时为 `sha256:875b0a7a…`）。

## 遗留 / 说明

- 本地在 0.0.411 之后还有并行会话提交（`3164abf01` pricing 票券折扣表达等），未随 0.0.411 发布，由其自行发版。
- 回滚：应用回退到上一版本 tag 即可（纯前端 + lint 基线文件，无 schema）。`43ab3851d` 仅改 `web/scripts/lint-baseline.json`（不参与构建产物）。
