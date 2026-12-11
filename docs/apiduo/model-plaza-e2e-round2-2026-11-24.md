# 模型广场端到端测试 · 第二轮（2026-11-24）

第一轮（`model-plaza-e2e-2026-11-24.md`）覆盖的是「页面能不能用」。这一轮往两头扩：
一头是 **管理端写入**（UI 点不到、但决定广场数据对不对），一头是 **故障降级**
（目录挂了页面还能不能用）。共 6 套、124 项断言，全部通过；过程中修掉 5 个缺陷（1 个 P0、2 个 P1、1 个 P2、1 个 P3）。

## 方法与拓扑

```
浏览器 ── 5174 dev server ──┬── /api/* ──► :3000  后端（平时）
                            └── /api/* ──► :3000  故障代理 ──► :3002 后端（降级测试时）
```

- 后端是 `go build` 出来的真实二进制，连本地 MySQL/ClickHouse，不是 mock。
- 管理端用例用 root 会话（`POST /api/user/login` 拿 JWT），不用 PAT —— `AdminAuth`
  认的是会话 token，PAT 过不了。
- 降级用例用故障注入代理，只拦 `GET /api/models`，支持 `500` / `object` / `delay` 三种模式。

## 修掉的缺陷

### 1（P0）种子把内置厂商的负 ID 写进了 `models.vendor_id`

`model/pricing_default.go` 明确写着内置厂商 ID 是 *presentation data*，库里没有对应行。
上一轮生成的种子 SQL 直接把 `-1022`（阿里巴巴）这类 ID 写进 `models.vendor_id`，后果：

- `/api/models` 与 `/api/pricing` 都解析不到厂商名（45/64 个模型啊），厂商分面形同虚设；
- 控制台保存这些模型会报 **`select a saved vendor`** —— `validateModelVendor` 把负 ID
  一律当成「未保存的表单临时值」。等于 **45/64 个模型在后台完全无法编辑**。

修法：种子改成「先按名字建真实厂商行，再用名字 join 出 vendor_id」，并保留图标映射
（从 `defaultVendorIcons` 读）。同时把种子从 `ON DUPLICATE KEY` 换成
「临时表 → UPDATE 只补空 → INSERT WHERE NOT EXISTS」——两张表的唯一索引都含
`deleted_at`，NULL 互不相等，`ON DUPLICATE KEY` 根本不生效。

本地导入两次结果一致：`models 110 / with_vendor 64 / aliases 7`。

### 2（P1）价格快照漏记：`GetPricing()` 的一分钟缓存

`RecordModelPriceSnapshot()` 在价格类 option 保存后立刻读 `GetPricing()`。但
`GetPricing()` 有一分钟缓存，此时读到的是**旧价格** —— 新价与旧价指纹相同，
这一笔改价不会被记录；下一笔改价再和更早的基准比，百分比也就错了。

实测：改价后 2 秒查历史，行数不变；等 62 秒再存同一个值（DB 无变化），历史才补上。
修法：快照前先 `RefreshPricing()`（已有函数，同锁序）。补了单测
`TestPriceSnapshotSeesJustSavedRatio`，去掉修复立刻红。

### 3（P1）目录接口 500 会把整页换成错误页

`lib/query-client.ts` 的 query 缓存对**任何** 500 一律 `navigate('/500')`。模型目录
是增强查询，它挂了本该只降级，实际却让用户连价格都看不到（实测跳到 `/500`，
只剩「糟糕！出错了」）。

修法：给 query meta 加 `errorPage` 开关，**默认仍是接管整页**，只有模型目录设成
`false`。这不是全局放宽，核心查询（用户信息等）行为不变。

### 4（P2）深链绕过对比上限

`?compare=a,b,c,d,e` 能显示 5 列 —— 上限原来只在「点击添加」的路径上截断。
把 `slice(0, COMPARE_LIMIT)` 收到 URL 解析处。

### 5（P3）「最近更新」在只有两条时把自己重复了一遍

跑马灯把轨道复制一份做无缝循环。目录里只有 2 个模型带 `release_date`，两份复制
正好同屏，看着像内容重复。改成 **少于 6 条不循环**（静态排布，不复制轨道）。

## 补充：筛选可分享、详情可定位（同日 16:40 后）

模型广场的页面地址保持 `/pricing`。这一轮把「我看到的这一屏」变成可复制的东西：

| 项 | 之前 | 现在 |
|---|---|---|
| 场景标签（写代码/推理/看图…） | 组件 state，链接分享出去会丢 | `?scene=code` |
| 左栏分面（输出/输入模态、能力） | 组件 state，同上 | `?out=image&in=text&caps=reasoning,vision` |
| 详情页 | 只能靠排行榜的链接进 | 详情页头有「复制这个模型的链接」，带模型名与当前筛选 |
| 抽屉里的模型 | 只能留在原地看 | 「在新页面打开」直接开独立页（详情页自己不再显示这个按钮） |

实现要点：

- 分面的 `toggleModality` 改成写 URL（`out/in/caps` 三个逗号串），`clearFilters` 一并清掉；
  地址栏同步仍是原来那个 `replaceState`，所以工具栏的「分享」自动就带上了。
- 分享链接里的模型名必须 `encodeURIComponent`：生产有 `google/xx` 这类带斜杠的名字，
  不编码会变成两个路径段、路由匹配不上。TanStack 会用 `decodeURIComponent` 还原参数。
- 详情路由的 search schema 补齐了列表页的全部参数，否则「从详情返回」时 zod 会把筛选丢掉。

判据：`model_catalog_interact.py` 新增 10 项（28 项），用「点分享 → `pbpaste` 读剪贴板 →
重新打开该链接 → 计数一致」做闭环，不依赖猜测 URL 字符串。

## 补充二：按建议落地的 6 项（同日 21:00 后）

| # | 问题 | 做法 |
|---|---|---|
| 1 | 改筛选后停在第 N 页 | `page` 进 URL；`updateFilters` 除翻页外一律清掉 page，回到第 1 页 |
| 3 | 详情 tab 不能分享 | `?tab=overview|performance|api`；Tabs 受控，切换写回地址栏（`replace`） |
| 4 | 卡片没有接入入口 | 页脚加「接入」，直接导航到详情页 API tab，筛选原样带过去 |
| 5 | 对比结果带不走 | 弹窗头部加「复制链接」「复制表格」：表格按渲染结果序列化为 Markdown，不再写第二套价格格式化 |
| 6 | 页码不能分享 | 与 #1 同一处 |
| 2 | 价格百分比无上限 | 超过 100% 显示 `>100%`，精确值留在 tooltip |
| 9 | 场景与能力同名「推理」 | 场景改名「推理任务」（`Reasoning tasks`） |

顺带修掉一个真缺陷：**对比浮条被推到视口外**。页面外层是 motion 容器（带 `transform`），
把 `fixed` 变成了相对它的绝对定位；浮条改用 portal 挂到 `body`，内层由 `flex-wrap` 改单行
（`清空/对比` 之前会被挤到看不见的第二行）。

**#8（release_date 回退 created_time）没做**：`created_time` 是元数据行创建时间，种子批量导入后
64 行全是同一天，顶部「上新」会变成「今天上新了 64 个模型」，比留空更误导。要么运营补
`release_date`，要么另找真实发布时间源。

判据：`model_catalog_interact.py` 28 → 33 项（页码深链、改筛选回第 1 页、`?tab=api`、
卡片接入直达）；`compare-dialog.test.tsx` 2 项锁住复制表格/链接；卡片多两条单测（接入、封顶）。
期间还修了三处测试自身的坑：对比勾选点了同一个 checkbox（假绿）、浮条断言依赖会被截断的
VOM、`reopen` 每项重建会话导致后半段抖动（改用 `bsk navigate`）。

## 没改、但记下来的

- **空态没有「清空筛选」**：搜索导致的空态有搜索框的「清除搜索」，但分面筛选导致的
  空态只能回左栏点「重置」。`找到 0 个模型 / 49` 下面只有一句提示。属体验债。
- **百分比可以很离谱**：历史基准与现价不可比时（换计费口径、测试数据），
  会出现 `5669%` 这种徽章。生产从干净历史开始不会这样，但建议后续加
  「只和 30 天内历史比较」或封顶，避免口径切换后出现天文数字。
- **`/api/models` 与 `/api/models/` 语义完全不同**：不带斜杠是公开目录，带斜杠是
  管理分页（需会话，形状是 `{items,total}`）。客户端多打一个斜杠会拿到 401。
  现在靠 gin 的严格路由区分，属可用但易踩的契约，建议后续显式拆名（如 `/api/model-metas`）。

## 验证矩阵

| 套件 | 项数 | 结果 | 说明 |
|---|---|---|---|
| `model_catalog_api.py` | 22 | 全过 | 字段集合、集合关系、鉴权 |
| `model_catalog_admin.py` | 38 | 全过 | 写入可见、枚举与别名校验、回填幂等、价格快照 |
| `model_catalog_ui.py` | 17 | 全过 | 首屏、场景、别名、表格/矩阵、对比 |
| `model_catalog_ui_extra.py` | 14 | 全过 | 徽章、详情、分组、移动端、快捷键 |
| `model_catalog_interact.py` | 18 | 全过 | 排序口径、多分面交集、深链、对比上限、空态 |
| `model_catalog_degrade.py` | 15 | 全过 | 目录 500 / 形状错误 / 延迟 |

另：`go test ./model/` 全绿（含新增的快照回归测试）；`bun run test src/features/pricing src/i18n`
348 用例全过；`typecheck` 1751 文件 0 错；本轮改动文件 `oxlint` 0 错；
`markercheck -cost` 通过（files 226 / blocks 724 / added 8464 / deleted 905）。

## 复跑

```bash
cd deploy/local/e2e
python3 model_catalog_fixture.py http://127.0.0.1:3000   # 先固定演示数据
python3 model_catalog_api.py    http://127.0.0.1:3000
python3 model_catalog_admin.py  http://127.0.0.1:3000     # 需要 E2E_ROOT_PASSWORD
python3 model_catalog_ui.py
E2E_API=http://127.0.0.1:3000 python3 model_catalog_ui_extra.py
python3 model_catalog_interact.py http://localhost:5174
# 降级：后端退到 3002，代理占 3000，见 README
```

夹具是必须的：价格历史来自真实改价，不固定就会越跑越歪，写死百分比的用例第二次必红。
（2026-12-11 更新：价格历史已下线，夹具现在只固定倍率与别名，上述百分比断言不再适用。）
