# 模型广场徽标视觉升级 0.0.399 上线记录（三站）

> 2026-12-25 00:26–00:47 CST。发布 tag `apiduo-v0.0.399`（commit `798b3239f`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.399`，image ID `sha256:75b1fe01dc52e84ce3a78534af4d1df19263cccc2eff54bb9194945229a3266c`（ai-prod / core-1 / core-4 一致）。无 schema 变更。

## 发布内容（Codex deep 实现，主调度复核 + 独立测试）

- **NEW · 新模型** 徽标升级为全息镜面胶囊（`model-lifecycle-badge.tsx` + `plaza-badges.css`）：紫→粉→蓝→青全息金属渐变，顶部内高光 + 底部暗边 + 渐变描边 + 外发光；图标由 9px 星芒改为 18px 棱面星芒（白核/冰蓝/淡紫切面 + 金色副星 + 双层光晕，1.8s 呼吸旋转）；3.6s 镜面双光带斜扫（位于文字与图标下层，不挡字）；标题窄时经容器查询自动降到 16px 星芒并收紧字号，保持 22px 单行胶囊。
- **促销/折扣徽标**（`model-promo-badge.tsx`）：恢复 16px 票券 SVG 图标（跟随 `data-promo-theme` 主题色变量，填充 12% 底色 + 圆点），圆角 `rounded-xl` + 渐变描边 + 内高光；紧急下架仍 `saturate(0.4)`；不新增文案/i18n 键。
- `prefers-reduced-motion` 下新增动画全部停止，星芒与票券保持可见。
- 测试：`discount-price-cell.test.tsx` 增量断言票券图标可见、`aria-hidden/focusable`、`data-urgent` 透传与 NEW 图标可见；pricing 28 文件 455 测试通过、`bun check -b` 0 错、markercheck 通过。

## 升级过程

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 00:32:5x `/tmp/aiprod_upgrade.sh 0.0.399`（备份 + pull + 单实例重创），`version 0.0.399`，healthy |
| jieapi.com（core-1） | 备份 `schema-20261225-0032*`；旧版备槽 3003 接流 → 主槽优雅停 301 s（达 `-t 300` 上限）→ 00:39:31 主槽 0.0.399 → 00:40:00 healthy → 00:40:03 回切（公网 0.0.399）→ 00:42:11 备槽 0.0.399；autoheal 恢复 |
| jieapi.cn（core-4） | `docker pull ghcr.nju.edu.cn/apiduo/apiduo:0.0.399` 后 tag 为官方名；四份 vhost 切旧备槽 3002 → 主槽停 61 s → 00:45:05 主槽 0.0.399 → 00:45:12 回切（公网 0.0.399）→ 00:46:20 备槽 0.0.399 `Exited (0)`；autoheal 恢复 |

公网 `/api/status` 三站均为 `0.0.399`；主备容器 image ID 一致。

## 线上复核

- jieapi.cn `/pricing`：`hy4-flash`、`hy4.1-flash`、`kimi-k3.2-flash` 卡片显示全息 NEW 徽标；价格区「上新特惠 剩余 6 天」带票券图标。
- jieapi.com `/pricing` 搜索 `claude-opus-5-6`：NEW 徽标全息镜面效果生效。
- 截图存 `.workbuddy/plaza-shots/0.0.399/`（`jieapi-cn-plaza.png`、`jieapi-cn-new-promo-closeup.png`、`jieapi-com-new-badge-closeup.png`、`preview-dark.png`、`preview-light.png`）。
- 回滚：应用回 `0.0.398` 即可；纯前端静态资源变化。
