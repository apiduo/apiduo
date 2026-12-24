# 模型广场折扣可见性与卡片流体质感 0.0.400 上线记录（三站）

> 2026-12-25 01:17–01:34 CST。发布 tag `apiduo-v0.0.400`（commit `2e427c1c3`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.400`，image ID `sha256:85e46dcbe29c2586193e392b6e4d0bd4e46429b5cfa4eb0437d6904e2a13c7fe`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 发布内容（Codex deep 实现 + Apple 流体设计原则）

- **特惠折扣可见**（`model-promo-badge.tsx`）：促销徽标改为票根样式，首位展示折扣力度 `-20%`（由 `promo.factor` 换算：`100 - factor×100`，0.995→`-0.5%`，>0.9999 显示 `Save <0.01%`，<0.0001 显示 `Save >99.99%`，不出现 `-0%`/`-100%`）；免费促销显示 `FREE`/`免费` 强标签。label（`上新特惠` 等）、倒计时与票券图标保留；窄列用 `@container` 切换短倒计时（`6d`/`2h`），完整文案留在 `title` 与 sr-only。
- **价格区增强**（`model-card.tsx` + `plaza-badges.css`）：促销现价使用 16px/700 与活动主题色（`--offer-ink`/`--offer-light`），划线原价比此前更清晰；固定计费与动态计费（`tiered_expr`）分支一致生效。
- **Apple 流体质感**（`plaza-badges.css` + `model-card.tsx`）：
  - 按下即时反馈：`pointerdown` 置 `data-pressed` → 100ms 缩放 `0.985` + 阴影收紧；松手按临界阻尼弹簧回弹（`linear()` 17 点采样近似，响应 400ms，回退 `cubic-bezier(0.22,0.68,0.28,1)`），pointerup/cancel/leave 清理。
  - 悬停：抬升 2px，分层阴影（内高光 + 接触阴影 + 环境阴影 + 主题辉光），过渡可中途打断。
  - 镜面高光：`onPointerMove` 写 `--plaza-spot` CSS 变量，200px 半径 8% 主题色 radial 高光跟随指针；仅 `(hover: hover)`、非触屏、未开启 reduced-motion 时启用，不触发 React 重渲染。
  - 无障碍：`prefers-reduced-motion` 关闭所有动画/按压缩放/高光；`prefers-reduced-transparency` 去掉高光与 glass backdrop；focus-visible 保留。
- **i18n**：apiduo 7 语新增 `-{{percent}}%`、`FREE`、`{{hours}}h`、`{{days}}d`（en value=key 保持）。
- **测试**：`discount-price-cell.test.tsx` 增量断言折扣文本（`-50%`、中英文小数格式、`0.995→-0.5%`、极小/极近 1 折扣不出现 `-0%`/`-100%`、free 不显示负百分比、tab 切换更新）。
- **合并面预算**：`.apiduo/merge-budget.txt` 追加理由并更新 `added 26821→26856`、`deleted 8672→8673`（`model-card.tsx` 既有 APIDUO:plaza 块内的事件处理与价格类名挂接）。

## 验证

| 项目 | 结果 |
| --- | --- |
| `bun x vitest run src/features/pricing/__tests__ src/i18n/__tests__/apiduo-locales.test.ts` | 29 文件 / 494 测试通过 |
| `bun check -b` | 2,968 文件 / 0 类型错误 |
| `oxlint` / `oxfmt --check`（涉及文件） | 0 错 / 全部通过 |
| `git diff --check` / `markercheck` | 通过（预算更新后遗留欠账 0） |

Codex 本地 Chromium 合成数据实测：340 卡片挂载后指针移动触发 0 次重渲染、CLS=0；亮/暗、320px 窄屏、180px 表格列、七种语言正常；reduced-motion 动画数量 0。

## 升级过程

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 01:25:44 备份 `/www/backup/apiduo-cn/pre-0.0.400-20261225-012544`（mysql dump 28M）→ `/tmp/aiprod_upgrade.sh 0.0.400` 单实例重创，01:26:11 deploy done（version 0.0.400），healthy |
| jieapi.com（core-1） | 01:26:02 备份 `schema-20261225-012602`；旧版备槽 3003 接流 → 主槽优雅停（达 `-t 300` 上限）→ 01:29:54 主槽 0.0.400 → 01:30:25 回切（公网 0.0.400）→ 01:32:33 备槽 0.0.400；autoheal 恢复 |
| jieapi.cn（core-4） | `ghcr.nju.edu.cn/apiduo/apiduo:0.0.400` 拉取后 tag 官方名；01:26:09 备份 `0.0.400-20261225-012609` → 旧备槽 3002 接流 → 主槽停 61 s → 01:28:51 回切（公网 0.0.400）→ 01:30:00 备槽 0.0.400 `Exited (0)`；autoheal 恢复 |

公网 `/api/status` 三站均为 `0.0.400`；五个应用容器 image ID 均为 `sha256:85e46dcb…`。

## 线上复核

- jieapi.cn `/pricing` 实测：`hy4.1-flash`、`hy4-flash`、`kimi-k3.2-flash` 卡片促销徽标显示 **`-20%` 票根 + 票券图标 + 上新特惠 剩余 6 天**；现价 `¥0.16` 主题色加粗，划线原价 `¥0.2` 清晰可见。
- 截图：`.workbuddy/plaza-shots/0.0.400/`（`jieapi-cn-live.png`、`jieapi-cn-live-closeup.png`、`desktop-dark.png`、`desktop-light.png`、`mobile-dark.png`、`mobile-light.png`、`table.png`）。
- 回滚：应用回 `0.0.399` 即可（纯前端静态资源与 i18n 键；无 schema、无数据变更）。
