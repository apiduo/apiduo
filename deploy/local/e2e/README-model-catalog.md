# 模型广场端到端判据

七套判据，跑在 `deploy/local` 的本地基座上。除第 4 套（折扣，发一次假上游 chat
请求验证折后扣费）外，其余都不发模型请求 —— 测的是广场的读写、渲染与降级，不是上游。

## 前置

```bash
cd deploy/local && ./up.sh          # MySQL + ClickHouse + app
```

本地库的 `models` 表如果是空的，广场会走降级（无描述/模态/能力）。要测「有数据态」：

```bash
docker exec -i apiduo-local-mysql mysql --default-character-set=utf8mb4 \
  -uroot -p"$MYSQL_ROOT_PASSWORD" apiduo_local < seed.sql
```

**字符集参数不能省**：mysql 客户端默认 latin1，中文会变成 `æ–‡æœ¬` 这样的乱码。
**不要用 `ON DUPLICATE KEY UPDATE`**：`models` 的唯一索引是 `(model_name, deleted_at)`，
未删除行的 `deleted_at` 是 NULL，MySQL 里 NULL 互不相等，索引不生效，重复执行会插重复行
（实测 50 条变 150 条）。`deploy/seed/model_meta_infer.py` 生成的 SQL 已经用
「临时表 → UPDATE 只补空 → INSERT WHERE NOT EXISTS」规避。

## 0. 数据夹具（先跑这个）

```bash
python3 model_catalog_fixture.py http://127.0.0.1:3000
```

把「降价 -35% / 涨价 +25% / 别名折叠 / 厂商关联」调成可复现的状态。
**为什么必须有它**：价格历史来自真实改价，改价用例每跑一次就多几行，百分比会越滚
越离谱（实测 5669%），写死 35% 的 UI 用例第二次必红。夹具把两个模型的历史清掉，
再用固定倍率重放三次改价，最新两行恰好差 35% / 25%。

## 1. 后端契约（不需要浏览器）

```bash
python3 model_catalog_api.py http://127.0.0.1:3000
```

断言：`/api/models` 的字段集合（不多不少）、必填项、模态是数组、不含渠道身份、
`@` 前缀的内部能力名不出现、catalog ⊆ pricing、别名指向存在的主模型、
价格变动字段成对出现且区间合理、`/api/models/backfill` 未登录被拒。

## 2. 管理端写入（需要 root 会话）

```bash
E2E_ROOT_PASSWORD=... python3 model_catalog_admin.py http://127.0.0.1:3000
```

38 项，覆盖 UI 上点不到的另一半：斜杠差异（`/api/models` 公开目录 vs `/api/models/`
管理分页）、写入到可见的时延、非法枚举 / 别名自指 / 别名链式被拒、回填幂等、
价格快照的写入与保留策略。脚本会自己建 root 会话并按需还原被改的字段。

## 3. 前端主流程（bsk 驱动真实浏览器）

```bash
python3 model_catalog_ui.py        # 17 项
python3 model_catalog_ui_extra.py  # 14 项
python3 model_catalog_interact.py  # 33 项
```

覆盖：首屏统计、场景筛选（含空场景）、别名搜索与折叠、表格/矩阵视图、矩阵列头筛选、
对比浮条与弹窗、价格变动徽章（涨/降/无变动）、详情页接入示例、分组倍率切换、移动端布局、
`/` 聚焦搜索，以及 `model_catalog_interact.py` 里的排序口径（上下文/最新/最低价）、
多分面取交集、深链还原（供应商/矩阵/对比）、对比上限、空态与清除搜索，
以及**分享与定位**：场景/分面/页码进 URL、分享链接还原同一屏、详情页复制链接带模型名与筛选、
抽屉的「在新页面打开」、详情 tab 深链（`?tab=api`）、卡片「接入」直达 API 页。

## 4. 折扣（个人折扣展示与扣费）

```bash
E2E_ROOT_PASSWORD=... python3 discount_plaza_e2e.py http://127.0.0.1:39047
```

23 项。默认端口写成本地 compose 的 39047（其它脚本的 3000 是 dev server 形态），按需传参。

覆盖：规则写入与校验（rate 越界、空列、20 条上限）、`/api/pricing` 展开（精确优先于
通配、过期规则跳过、匿名不返回、公开目录不泄漏）、真实请求按折后价扣费（假上游返回
固定用量，比对 `users.quota` 差值）、广场渲染（全部视图通配折扣、vip 组专属 -65%、
default 组 -10%）、涨价提示（组倍率压到 0.4 时 0.6 的折扣率显示 +50% 且为 destructive
样式）、还原后恢复 -40%。

脚本自己记录并还原折扣规则与 GroupRatio。改 GroupRatio 会写价格快照，结束时按本次
运行的时间窗删除，不污染广场的涨跌标签。浏览器段需要 bsk，缺失则跳过；扣费段需要库内
有 root 的无限额度令牌（或传 `E2E_TOKEN_KEY`）。

**这一套的由来**：2026-11-30 现场是 `web/dist` 里缺 `user_discount_ratios` 透传 ——
渲染代码在、数据字段不在，页面静默无折扣。判断构建产物是否含折扣：`grep -rl
user_discount_ratios web/dist` 必须非空。

## 5. 降级路径（需要故障注入代理）

```bash
bun /tmp/apiduo-preview/fault-proxy.ts     # :3000 → 真实后端 :3002
# 真实后端要退到 3002（PORT=3002），dev server 不用改
python3 model_catalog_degrade.py http://localhost:5174
```

15 项：目录 500 / 返回对象而非数组 / 延迟 8 秒时，页面都不得落到整站错误边界，
价格照常显示，场景行隐藏；恢复后回到完整形态。

**代理踩过的两个坑**：
1. 直接把 `VITE_REACT_APP_SERVER_URL` 指到代理会让前端 API 基址变成绝对地址，
   `localhost` 与 `127.0.0.1` 跨源，状态接口失败后路由守卫把 `/pricing` 退回首页。
   所以代理要占 **3000**、后端退到 3002，前端保持默认配置。
2. Bun 的 `fetch` 会自动解压响应体但保留 `content-encoding: gzip`，浏览器照着再解一次
   就失败（表现同样是退回首页）。代理必须删掉 `content-encoding` / `content-length`。

### bsk 的两个限制（不是产品缺陷）

1. **`fill` 被拒**：输入框有防误填策略，`dispatched:false`，`--policy` 也绕不过。
   搜索改用带 `?search=` 的 URL —— 地址栏同步本来就是这版的功能，链接也是真实用户路径。
2. **严格观察**：页面首屏有异步重排（性能数据、字体），动作会因为 `observation_changed`
   被拒。脚本在按键前等 1.5s 并重试三次。

### 写用例时的坑

- `bsk step` 的返回**不带 VOM**（只有 `action/post/timing`），动作后必须再 `sync`。
- ref（`@eN`）每次 sync 后重新编号，不能跨步骤缓存。
- VOM 会把 `35%` 拆成 `35` `%` 两个节点，断言要写成 `35\s*%`。
- **场景标签和左侧分面会重名**（都叫「推理 2」）。全局正则会先命中场景标签，点出一个
  看似通过的假结果。分面必须限定在分区内找（见 `click_in_section`）。
- 卡片标题带徽章（`gpt-6-astra NEW`），按名字精确匹配会漏掉第一张卡，排序断言就会
  指向第二张。用「最长的目录名前缀」匹配。
- 分面计数要轮询等它变，固定 sleep 400ms 会在慢渲染时读到旧值。
- bsk 读不到当前地址栏（`sync --json` 的 `url` 为空，`debug pages` 要先开抓包）。
  但浏览器与本机共用剪贴板：点「分享」/「复制这个模型的链接」后 `pbpaste` 就能拿到
  用户真正复制到的 URL，这是验证「状态 → 地址栏」最直接的办法。
- 主流程用例必须自己 `reopen()`：以前它靠上一次会话残留的标签页，单独跑会假红。
- `reopen` 用 `bsk navigate` 而不是 `close` + `open`：每项都重建会话的话，跑到三十几项时
  浏览器明显变慢，快照开始缺元素（表现为「按钮找不到」「剪贴板为空」）。一个会话走到底稳得多。
- 对比浮条用 portal 挂在 `body` 末尾，卡片多时 VOM 会在它之前被截断 —— 断言浮条用
  `bsk read --selector '[aria-label="对比选择"]'` 直读 DOM，别在快照里找。
- 选两个模型做对比时必须按名字取两个不同 checkbox：按「第一个 checkbox」取两次，第二次
  是把同一个取消掉，浮条只会剩 1 个（这条以前假绿过）。
- 分页/视图断言要轮询等目标 DOM 出现：点完立刻 `sync` 经常拿到重排中的中间态。

### 截图（`bsk screenshot`）的两个坑

1. **整页发灰**：Agent Window 在后台，Chrome 不产帧，motion 的 `pageEnter` 图层停在淡入中途。
   DOM 里 `opacity` 已是 1，但合成纹理仍是 0.5（实测标题最亮像素 121，正常 243）。
   `document.getAnimations().finish()` 无效（motion 走 rAF，不注册 WAAPI）。截图前注入
   `.flex.min-h-0.flex-1.flex-col{opacity:1!important;transform:none!important}`，
   用 author `!important` 压住内联样式才会重绘。
2. **右下角 TanStack Router 调试条 / 面板**：`fixed; z-index:99999`，带半透明遮罩，
   会把内容再压暗一层。按文本 `TanStack Router` 找到它的 fixed 容器后 `display:none`。
