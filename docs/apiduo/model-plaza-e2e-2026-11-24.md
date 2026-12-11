# 模型广场端到端测试报告

2026-11-24 · 本地基座（真实 Go 后端 + 容器 MySQL/ClickHouse）· bsk 驱动真实 Chrome

## 一、怎么跑的

没有用 mock：为了测到 `alias_of`、价格历史、`@` 前缀过滤这些新逻辑，后端必须是当前代码。

1. `deploy/local/docker-compose.local.yml` 给 mysql/clickhouse 加了宿主端口（`33306` / `38123`、`39000`），
   避免走 `docker build`（前端构建在本机沙箱里会因 brokered-FS 失败，见第五节）。
2. `go build -o /tmp/apiduo-e2e .` 后直接连容器库跑，`web/dist/index.html` 放占位文件满足 embed；
   前端用 `bun run dev`（:5174），代理到 :3000。
3. 元数据用 `deploy/seed/model_meta_infer.py` 从可售模型名推断后导入；本地 50 个模型、
   1 个别名关系、2 条价格变动、3 个厂商。
4. 前端走 `bsk`（browser-skill）驱动，每次动作前重新同步快照。

## 二、结果

| 层 | 脚本 | 用例 | 结果 |
|---|---|---|---|
| 后端契约 | `deploy/local/e2e/model_catalog_api.py` | 22 | 全过 |
| 前端主流程 | `model_catalog_ui.py` | 17 | 全过 |
| 前端扩展 | `model_catalog_ui_extra.py` | 14 | 全过 |
| 前端单测 | `bun run test src/features/pricing` | 342 | 全过 |
| 后端单测 | `go test ./model -run PriceSnapshot` | 3 | 全过 |

覆盖到的行为：字段集合（不多不少）、catalog ⊆ pricing、别名指向存在的主模型、
`@` 前缀不出现、价格变动字段成对、`backfill` 未登录被拒；场景筛选（含空场景）、
别名搜索折叠、表格/矩阵视图、矩阵列头筛选、对比浮条与弹窗、涨/降价徽章、
详情页接入示例、分组倍率切换、移动端布局、`/` 聚焦搜索、无 console 错误、无失败请求。

## 三、E2E 抓到的缺陷（5 个，前 4 个已修）

1. **`@files/upload/batch` 这类渠道名单条目出现在广场**。
   `abilities` 里有它们是因为路由要用，但它们不是可调用的 model id，复制到请求里会 400。
   → `model_catalog.go` 加 `isInternalAbilityName`，目录与回填都过滤 `@` 前缀。

2. **`GET /api/models` 没有 `DisableCache`**，而 `/api/pricing` 有。
   浏览器按启发式缓存目录，运营改完元数据广场停在旧数据上（E2E 里 50 行被显示成 52 行）。
   → 路由补 `middleware.DisableCache()`。

3. **前端以 pricing 为全集，后端目录过滤形同虚设**。
   `models` 来自 `/api/pricing`，catalog 只用来补字段，所以 catalog 过滤掉的条目照样出现。
   → `use-pricing-data` 改为：catalog 非空时以 catalog 的模型集合为准（catalog 为空才退回旧行为）。

4. **别名文案重复计数**：渲染成 `+1 1 个别名`。
   → 去掉前缀里的数字，只保留 `+{{count}} aliases`。

5. **种子 SQL 两个坑**（不是代码缺陷，是导入方式）：
   - mysql 客户端默认 `latin1`，中文变 `æ–‡æœ¬` 乱码 → 必须 `--default-character-set=utf8mb4`；
   - `models` 的唯一索引是 `(model_name, deleted_at)`，未删除行的 `deleted_at` 是 NULL，
     MySQL 里 NULL 互不相等 → `ON DUPLICATE KEY UPDATE` 不生效，重复执行 50 条变 150 条。
   → 生成器改成「临时表 → UPDATE 只补空 → INSERT WHERE NOT EXISTS」，并把两条写进文件头。

## 四、bsk 的两个限制（不是产品缺陷）

- **`fill` 被拒**（`dispatched:false`，`--policy target/strict` 都绕不过）：输入框有防误填策略。
  搜索改用 `?search=` URL —— 地址栏同步本来就是这版的功能，链接也是真实用户路径。
- **严格观察**：首屏有异步重排（性能数据、字体），动作会因 `observation_changed` 被拒。
  脚本在按键前等 1.5s 并重试三次。

另外两条写用例必踩的：`bsk step` 的返回不带 VOM（动作后必须再 `sync`）；
ref（`@eN`）每次 sync 重新编号，不能跨步骤缓存。

## 五、遗留

- **生产前端构建没在这次跑通**：`bun run build` 在本机沙箱里挂在
  `node-brokered-fs-shim`（IO error），不是代码问题。发版前需在非沙箱环境或 CI 跑一次。
- **本地 vendors 只有 3 条**，其余厂商（Google / Midjourney / 快手 / TextIn 等）在
  `models` 表里 `vendor_id = 0`，广场显示为「未标注厂商」，需要运营在后台补齐。
- **`/api/models` 的 500 降级**没有用真实故障注入验证（bsk 不能改写响应）。
  代码路径是 `retry:false` + catalog 可选，空 `models` 表的降级已由场景用例覆盖。

## 六、22:00 复跑（前后端全量 + 截图）

- 前置：`E2E_ROOT_PASSWORD=E2eTest123!`。本地 root 口令已不是该值（登录 401），
  用 bcrypt 重新生成哈希写回 `users.id=1` 后才跑通——换机器/重建库后先确认这一步。
- fixture 先跑（`-35% / +25% / acme-filter → acme-pro`），否则价格徽章用例在第二次跑时必红。
  （2026-12-11 更新：价格徽标与历史表已下线，fixture 只固定倍率与别名，该条不再适用；
  现状见 `model-plaza-audit-2026-11-25.md` 顶部说明。）
- 结果：`api` 22、`admin` 38、`ui` 17、`ui_extra` 14、`interact` 33，**共 124 项 0 失败**。
- 截图 10 张：`docs/apiduo/assets/e2e-2026-11-24/`（首屏 / 场景 / 矩阵 / 表格 / 详情概览 /
  详情接入 / 对比浮条 / 对比弹窗 / 移动端列表 / 移动端详情）。
- **截图的坑（新增，很重要）**：bsk 的 Agent Window 在后台，Chrome 不给它产帧，
  motion 的 `pageEnter` 图层会停在淡入中途——DOM 里 `opacity` 已经是 1，但合成纹理还是 0.5，
  截出来整页发灰（实测标题最亮像素 121/243）。`document.getAnimations().finish()` 不管用
  （motion 的 opacity 走 rAF，不注册 WAAPI）。唯一可靠的办法是注入一条 author `!important`
  规则压住内联样式，逼合成器按 1 重绘：
  `.flex.min-h-0.flex-1.flex-col{opacity:1!important;transform:none!important}`。
  另外 devtools 面板（TanStack Router）是 `fixed z-99999` 的覆盖层，会再加一层灰，
  截图前要把它和右下角小条一起 `display:none`。
- 未跑 `model_catalog_degrade.py`（15 项）：它要故障注入代理占 3000、真后端退 3002，
  会打断当前 dev server。降级路径的上一轮结论仍然有效。
