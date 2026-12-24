# NEW 徽标图标重绘 0.0.401 上线记录（三站）

> 2026-12-25 02:14–02:29 CST。发布 tag `apiduo-v0.0.401`（commit `4f724f011`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.401`，image ID `sha256:d3c4481596d1ac5dc573860775fcfde90ad644e4ddd626989eb6443d1ed4db52`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 发布内容（Codex deep 重设计）

用户反馈「新模型那个 图标感觉不是很好看」——0.0.399 的 NEW 星芒由 5 条多色路径拼成（青/白/紫/金切面 + 金色副星），16–18px 下糊成彩色团、轮廓歪斜、重心偏左。

- **图标重绘**（`model-lifecycle-badge.tsx`）：改为单条闭合路径的四芒星（四段三次贝塞尔凹弧 + 四段二次贝塞尔圆润尖角），几何精确居中 `(10, 10)`，`viewBox 0 0 20 20`；径向渐变填充（`--new-core → --new-tip`）：暗色白芯 `#fff` → 冰蓝 `#6cdbff`，亮色天蓝 `#42a2ff` → 靛蓝 `#3f36cf`。去掉金色副星与双层 `drop-shadow`。
- **徽标本体**（`plaza-badges.css`）：暗色由浅粉紫全息底改为深蓝玻璃底（`#203964 → #172342`，边 `#5875ab`，字 `#e9f3ff`）并以胶囊内径向柔光衬托星芒；亮色改为珍珠蓝底（`#fafcff → #e2eaff`，边 `#afc4fd`，字 `#233789`）；扫光从双光带 95% 峰值收敛为单柔光带 16%，呼吸改为 1–1.04× / 0–3°；NEW 视觉退到 `-20%` 票根促销位之后，形成主次。
- **窄标题**：`@container (width < 176px)` 下 16px 图标 + `float: inline-start` + 单行省略号，七种语言 96–176px 宽度验证。
- **渐变 ID**：`useId()` 生成（React 19.2.8 输出 `_R_n_`，ASCII 安全），多卡片各自独立渐变。
- **测试**：`discount-price-cell.test.tsx` 增量断言双卡各自独立渐变 ID / 引用一致 / 22px 单行；pricing + locales 29 文件 495 测试通过、`bun check -b` 0 错、oxlint/oxfmt 通过、markercheck 通过（未触碰合并面预算）。

## 升级过程

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 02:19:19 备份 `/www/backup/apiduo-cn/pre-0.0.401-20261225-021919` → `/tmp/aiprod_upgrade.sh 0.0.401` 单实例重创，02:19:45 deploy done（version 0.0.401），healthy |
| jieapi.com（core-1） | 02:20:00 备份 `schema-20261225-022000`；旧版备槽 3003 接流 → 主槽优雅停 → 02:22:23 主槽 0.0.401 → 02:22:52 healthy → 02:22:55 回切（公网 0.0.401）→ 02:24:23 备槽 0.0.401；autoheal 恢复 |
| jieapi.cn（core-4） | `ghcr.nju.edu.cn/apiduo/apiduo:0.0.401` 拉取后 tag 官方名；02:24:28 备份 `0.0.401-20261225-022428` → 旧备槽 3002 接流 → 主槽停 → 02:27:06 主槽 0.0.401 → 02:27:14 回切（公网 0.0.401）→ 02:28:23 备槽 0.0.401 `Exited (0)`；autoheal 恢复 |

公网 `/api/status` 三站均为 `0.0.401`；五个应用容器 image ID 均为 `sha256:d3c44815…`。

## 线上复核

- jieapi.cn `/pricing` 实拍：`hy4.1-flash`、`hy4-flash`、`kimi-k3.2-flash` 卡片 NEW 徽标为深蓝玻璃胶囊 + 冰白/冰蓝四芒星；`-20% 票券 上新特惠 剩余 6 天` 促销位成为价格区第一焦点。
- 截图：`.workbuddy/plaza-shots/0.0.401/`（`jieapi-cn-live.png`、`jieapi-cn-live-closeup.png`、`design-compare/` 新旧对比 4× 特写 / 暗亮卡片 / 多尺寸图标 / 分帧 / 窄屏）。
- 回滚：应用回 `0.0.400` 即可（纯前端静态资源与 CSS）。
