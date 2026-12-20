# 公告管理 API

面向外部 agent（codex、Claude Code 等）与脚本的公告 CRUD 接口。

**不要用 `PUT /api/option` 发公告。** 那是整包覆盖：调用方必须先读全量、
改数组、再写回，两个并发请求会互相覆盖，而且需要 `option:write` 权限。

---

## 实现现状

| 出口 | 触发条件 | 访问方式 |
|---|---|---|
| 仪表盘公告面板 | `dashboard` | 登录 |
| 首页重点公告 | `dashboard` 中最新一条未读的 `error` 或 `ongoing` | 登录 |
| 顶栏铃铛 | `popover`，未读数另加旧 Notice | 登录 |
| 顶部紧急横幅 | 显式勾选 `banner` 且 `type=error`，一次一条 | 登录 |
| 强制确认弹窗 | 所有未确认的 `type=error` 公告，与展示位无关 | 登录 |
| 功能更新横幅 | `category=changelog`，紧急横幅优先 | 登录 |
| TV 大屏 `/display?k=$SCREEN_KEY` | 显式勾选 `screen` 的普通公告 | 大屏链接 |
| `/announcements` 归档页 | 已发布的普通公告，包含已过期条目 | 登录 |
| RSS | 已发布的功能更新 | 匿名 |

控制台的面板、铃铛和功能更新分别取各自最新的 20 条。弹窗和紧急横幅从完整的有效公告里筛选。
功能更新不参与普通公告的展示和未读计数，单独通过功能更新横幅提示。

### 已读与确认

- 打开铃铛或切换标签页不置读。「全部标为已读」只清除铃铛列表中的公告和旧 Notice。
- 点击铃铛或面板条目会打开详情弹窗并确认该版本；「我已阅读」同理。多个出口共用已读状态，已读后仍可在面板和铃铛列表查阅。
- 弹窗的关闭按钮、Esc 和「查看详情」只跳过当前版本，不确认。每个标签页用 `sessionStorage`
  记录本次已弹过的版本，下一条未确认的紧急公告仍会弹出。
- 已读状态保存在浏览器 `localStorage`，没有服务端确认表，也没有 `require_ack` 字段。
  换设备或清除本地数据后可能再次提示。成功加载有效 feed 后，当前 id 只保留当前版本的已读键，
  另保留最近 100 个已离开 feed 的键。关闭功能或请求失败时不清理。

---

## 鉴权

沿用现有的 personal access token（PAT）体系，与浏览器会话互相独立。

1. 由 **root 用户**在「安全 → 访问令牌」（`/security`）里创建一个 PAT
2. scope 只勾 **Announcements** 的 `Read` / `Write`
3. 拿到 `nap_` 开头的明文，**只显示一次**

```bash
TOKEN="$ANNOUNCEMENT_TOKEN"
```

管理接口要求 root 身份，使用 PAT 时还要满足对应 scope。一个只勾了 Announcements 的 PAT
调 `PUT /api/option/` 会得到 `403 lacks the required permission: option:write`。

> 创建 PAT 会触发二次验证（`SECURITY_PROOF_REQUIRED`），必须在浏览器里由人完成。
> agent 无法自助获取权限，这是设计如此。

---

## 接口

| 方法 | 路径 | scope |
|---|---|---|
| `GET` | `/api/announcements` | `announcement:read` |
| `POST` | `/api/announcements` | `announcement:write` |
| `PATCH` | `/api/announcements/:id` | `announcement:write` |
| `DELETE` | `/api/announcements/:id` | `announcement:write` |
| `GET` | `/api/announcements/legacy-notice` | `announcement:read` |
| `POST` | `/api/announcements/import-notice` | `announcement:write` |

`GET` 返回**全部**公告，包括尚未到发布时间与已经过期的。
这是管理视角——读者侧会过滤，但管理员必须能看到过期公告，否则改不了也删不掉。

创建时服务端按当前最大 id 加一分配，删除最大 id 后可能复用。PATCH 只覆盖请求体里出现的字段。PATCH 和 DELETE 的路径 id 必须是正整数。
POST 和 PATCH 都只接受一个 JSON 对象。字段说明以外的字段（包括 `source`）及阶段对象内的未知字段
会使整个请求失败，返回 `success: false` 和 `Invalid parameters`。传入的 `id`、字符串 `updatedAt`
会被忽略，非字符串 `updatedAt` 会被拒绝。

### 导入旧系统公告

`GET /api/announcements/legacy-notice` 返回 `data.notice` 和 `data.imported`。
`POST /api/announcements/import-notice` 无需请求体。它复制旧 Notice，保留原文不变，
只向仪表盘发布，内部标记为 `source=legacy_notice`。多行文本通常取首行作标题、其余作正文。
单行、首行与正文相同或标题过长时，全文作正文，不设标题。内容超限会拒绝导入，不截断。
原文为空时不能导入。已导入时重复提交返回已有条目，删除该条目后可再次导入。

---

## 字段

```jsonc
{
  "id": 6,                                    // 服务端分配，只读
  "category": "announcement",                 // 可选，announcement 或 changelog
  "title": "11/20 维护",                       // 可选，≤60 字
  "content": "02:00–04:00 计划维护。",          // 必填，≤500 字，支持 Markdown/HTML
  "publishDate": "2026-11-20T02:00:00+08:00", // 必填，RFC3339
  "expiresAt": "2026-11-25T00:00:00+08:00",   // 可选，RFC3339，必须晚于 publishDate
  "type": "warning",                          // 可选：default|ongoing|success|warning|error
  "extra": "补偿方案见工单",                    // 可选，≤100 字
  "placements": ["dashboard", "popover"],     // 可选，展示位，见下
  "updatedAt": "2026-11-20T09:12:00+08:00",   // 只读，服务端写入
  "phases": [                                 // 可选，最多 8 个
    {
      "at": "2026-11-20T02:00:00+08:00",      // 必填，RFC3339
      "title": "开始维护",                     // 必填，≤60 字
      "desc": "边缘节点滚动重启"                // 可选，≤200 字
    }
  ]
}
```

最多保存 100 条，长度按 UTF-16 代码单元计算。`content` 不得为空或全是空白。
文本、类型及时间字段必须是字符串。新增和修改时，`title`、`expiresAt`、`extra`、`category`、
`kind` 的空白字符串会被清除。清空标题后列表回落显示正文摘要。时间线用 `phases: []` 清除。
功能更新还可传 `kind`，可选值见下文。整包保存时，旧版已存且未改动的空白正文或非字符串可选字段
不会阻止其他条目保存。读者接口忽略类型错误的可选文本。

### updatedAt（版本键）

POST 创建、PATCH 实质变更时由服务端打戳，时间可包含小数秒。空 PATCH、只传 id、
同值更新或清除本来就为空的字段会保留原版本，包括存量条目缺少版本的情况。
比较时忽略 id 和版本，按默认类别、级别、展示位补齐缺省值，展示位按集合比较，阶段按时间稳定排序。
标题、正文、补充信息、类别、级别、更新标签、发布和失效时间、阶段、展示位的实质变化都会换版本。

它是已读状态的版本：前端把「已读」记成 `id + updatedAt`，公告被改过之后
这个 key 变了，读者会重新看到它一次。没有这个字段的存量公告按 `id` 记，
所以升级当天不会出现「所有公告集体重新变未读」。

控制台编辑器按差异调用单条接口（新增 POST、修改 PATCH、删除 DELETE），
版本同样由服务端按上述规则打戳；只有涉及缺少 id 的旧记录被修改或删除时才回退
`/api/option` 整包保存（带读取时的原始值作为 `expected_value` 基线）。打开看一眼
再点保存不会打扰任何人，未保存的草稿也不会被外部刷新覆盖。

存量旧记录可能缺少 id 或重复使用同一个 id。管理列表读取与每一次写入都会在行锁内
把缺 id / 非正整数 / 重复的条目分配为 `max(id)+1` 并随数据落库，单条接口按 id 定位
时不会出现「改一条同时改两条」。

RSS 的 `guid` 也使用版本键，缺少版本时回落到发布时间，详见读者接口。

### placements（展示位）

一条公告可以同时出现在多个出口，所以这里是**数组**不是枚举：

| 值 | 出口 | 约束 |
|---|---|---|
| `dashboard` | 仪表盘公告面板与首页重点公告 | 首页只突出未读的 error / ongoing |
| `popover` | 顶栏铃铛 | — |
| `banner` | 页面顶部横幅（仅 critical） | 全局同时只占 1 条；`/dashboard` 下若同一条也投了 `dashboard`（首页重点公告会展示它）则让位 |
| `login` | **已停用**：未登录不显示公告 | 存量数据仍可通过校验，但没有消费端 |
| `screen` | TV 大屏 | 需另行生成大屏链接 |

不填时按 `["dashboard", "popover"]` 处理 —— 这是加这个字段**之前**的行为，
存量公告升级后不会从面板上消失。公告编辑器至少选择一个有效展示位。
单条 API 拒绝显式空数组。旧数据中的空数组不会回落到默认展示位。
只投放 `screen` 的紧急公告仍会触发登录后的强制确认弹窗。

`login` **已停用**：公告只给已登录读者看，未登录的人不该先收到维护窗口和
计费变更。编辑器不再提供这个选项，`GET /api/announcements/public` 也已下线。

白名单仍然接受 `login`，只为让存量数据（已经勾了它的公告）还能保存 ——
**不做数据迁移**：把存量 `login` 改写成 `dashboard`，等于让一条本来只给公网的
公告突然出现在所有人的控制台里，宁可让它静默失效。

存量里带 `login` 的公告可以通过 PATCH 手动清掉：

```bash
curl -X PATCH https://your-host/api/announcements/6 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"placements":["dashboard","popover"]}'
```

### category 与 kind

`category` 决定这条消息出现在哪里：

| 值 | 展示位 | 用得到的字段 |
|---|---|---|
| `announcement`（缺省） | 按展示位分发，紧急弹窗独立 | `type`、`expiresAt`、`phases` |
| `changelog` | 页面顶部功能更新横幅，看过即消失 | `kind` |

`kind` 是变更性质（新增 / 优化 / 修复），与公告的 `type`（严重程度）是**两个维度**，
所以没有复用同一个字段 —— 否则会出现「带警告级别的功能更新」这种语义错乱。

两者都可以不填。`kind` 不填就不显示标签，不会默认成 `feature`。

### 时区

所有时间字段均为带偏移的 RFC3339。北京时间和 UTC 可以表示同一时刻。

```jsonc
"publishDate": "2026-11-16T10:00:00+08:00"   // 好：读库时一眼就是本地时间
"publishDate": "2026-11-16T02:00:00Z"        // 也是同一时刻，但读的时候要心算八小时
```

编辑器按浏览器本地偏移保存发布时间和阶段时间，版本时间使用 UTC。

---

## 读者侧怎么看到它

| 接口 | 鉴权 | 返回 |
|---|---|---|
| `GET /api/announcements/feed` | 登录 | 控制台三个展示位的并集，另含所有紧急公告和功能更新 |
| `GET /api/announcements/archive` | 登录 | 已发布的公告和功能更新，含已过期条目，网页只展示普通公告 |
| `GET /api/announcements/rss` | 匿名 | RSS 2.0，最近 50 条已发布的功能更新，包含已过期条目 |
| `GET /api/display/announcements?k=$SCREEN_KEY` | 大屏密钥 | 站点名、服务器时间、有效的大屏公告及建议轮询间隔 |

`/api/status` 只返回公告开关 `announcements_enabled`。开关关闭或访客未登录时，前端不请求控制台 feed。

**生效时间**　控制台 feed 和 TV 大屏按 `[publishDate, expiresAt)` 过滤。缺失或无效的时间字段
不施加对应限制。每次请求按当前时间计算，已打开页面在下次获取数据时更新。

**归档翻页**　归档页入口：一级侧栏 General 组「公告」（`/announcements`），以及上下文入口——顶栏铃铛底部「查看全部公告」与仪表盘公告面板标题「全部」。按 `publishDate` 倒序排列，缺少有效发布时间或尚未发布的记录不进入归档或 RSS。
`limit` 取 1 到 200，缺省或越界取 50。`has_more` 为真时，把最后一条的原始 `publishDate`
经 URL 编码作为 `before`，只取严格早于该时刻的记录。无效游标按首页处理。
相同发布时间跨页时，仅靠时间游标可能漏项。要获取全部记录可用 `limit=200`。

**RSS**　仅发布 `category=changelog`，`category` 标签来自 `kind`，未填则省略。
`guid` 为 `announcement-<id>-<updatedAt>`，无版本时使用按 RFC3339 格式化到秒的 `publishDate`。
订阅源可公开缓存 5 分钟。

**TV 大屏**　在「系统设置 → 内容 → 公告」生成链接，在设备上打开 `/display?k=$SCREEN_KEY`。
接口对密钥未配置、缺失或错误统一返回 404，不区分三者；页面按自身状态区分提示：链接未带
`k` 时提示「链接缺少大屏密钥」（不发请求），接口 404 时提示「大屏不可用」，首次加载失败
提示自动重试。正常时按响应的 `poll_seconds` 轮询（限幅 15–300 秒，缺省或无效时取 60 秒），
失败时每 10 秒重试。轮询失败保留上次成功的数据，页脚显示最后同步时间和重连提示，空列表也一样。
浏览器支持并授权时，页面可见期间持有屏幕唤醒锁以防息屏。成功响应仅允许私有缓存 30 秒，
多条公告每 10 秒轮播。`k` 对数字、布尔等标量容错（路由默认解析器会先 JSON.parse）。
链接包含访问凭据，请勿公开分享。

---

## 示例

### 发一条带时间线的维护公告

```bash
curl -X POST https://your-host/api/announcements \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "11/20 维护",
    "content": "02:00–04:00 计划维护，期间请求可能重试。",
    "publishDate": "2026-11-17T10:00:00+08:00",
    "expiresAt": "2026-11-21T00:00:00+08:00",
    "type": "warning",
    "phases": [
      {"at": "2026-11-20T02:00:00+08:00", "title": "开始维护", "desc": "边缘节点滚动重启"},
      {"at": "2026-11-20T03:00:00+08:00", "title": "核心切换", "desc": "主库切换"},
      {"at": "2026-11-20T04:00:00+08:00", "title": "恢复服务", "desc": "全量回归通过"}
    ]
  }'
```

### 发一条功能更新

功能更新不进公告面板，只在页面顶部横幅提示一次，看过即消失。

```bash
curl -X POST https://your-host/api/announcements \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "category": "changelog",
    "kind": "feature",
    "title": "公告支持阶段时间线",
    "content": "公告可以挂一条垂直时间线，标出当前进行到哪一步。",
    "publishDate": "2026-11-17T04:59:53+08:00"
  }'
```

`kind` 三种取值：`feature`（新增）、`improvement`（优化）、`fix`（修复）。
可省略，省略后横幅里不显示类型标签 —— 不会默认成「新增」。

`category=changelog` 的条目没有级别、时效窗口、阶段与展示位：编辑器和单条 API
（POST/PATCH）都会剥掉 `type`、`expiresAt`、`phases`、`placements`，这些字段不参与
版本比较。整包保存的旧数据如果残留这些字段，读者接口仍按原有规则忽略。
发布 7 天内的更新在横幅里带 `NEW` 标记。

### 改一条（只传要改的）

```bash
curl -X PATCH https://your-host/api/announcements/6 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title": "11/20 维护（时间调整）"}'
```

### 删除

```bash
curl -X DELETE https://your-host/api/announcements/6 \
  -H "Authorization: Bearer $TOKEN"
```

---

## 错误

业务错误返回 **HTTP 200 + `success: false`**，不是 4xx —— 这是网关的既有约定。

```json
{"success": false, "message": "Announcement #6 expiry must be later than its publish date"}
```

例外是「资源不存在」，返回 HTTP 404：

```json
{"success": false, "message": "Announcement not found"}
```

常见拒绝：

| 消息 | 原因 |
|---|---|
| `expiry must be later than its publish date` | 一发布就过期，是配置错误 |
| `title cannot exceed 60 characters` | 标题超长 |
| `An announcement cannot have more than 8 phases` | 阶段超过 8 个 |
| `phase #N is missing the at field` | 阶段缺时间 |
| `The access token lacks the required permission: announcement:write` | scope 没勾 |

---

## 前端与它是同一份数据

管理后台「系统设置 → 内容 → 公告」读写的是同一个 `console_setting.announcements`
JSON 数组。agent 建的公告在后台可以直接编辑，反之亦然。

后台编辑器正常保存走单条接口（按 id 写），与 agent 使用同一套校验与版本规则，
并把未保存草稿与外部刷新隔离开；只有修改或删除缺少 id 的旧记录时才回退
`/api/option` 整包覆盖。

### 并发写入

公告在 `options` 表里是单个 JSON 文档，所有写入都是读-改-写，因此统一由
`model.MutateOption` 在**一个事务**里串行：

1. 事务内用 `SELECT ... FOR UPDATE` 锁住 `console_setting.announcements` 这一行；
   其它实例的写者在这里排队（SQLite 没有 `FOR UPDATE`，由进程内互斥兜底）。
2. 锁内读取数据库当前原始值作为基线；不使用本机 `OptionMap`/`console_setting`
   缓存拼装新值 —— 该缓存要等同步任务或周期重载才追上其它节点。
3. 校验、`UPDATE` 与 `options` 同步任务同事务提交；提交成功后才刷新本机缓存。

单条 `POST`/`PATCH`/`DELETE`、旧 Notice 导入与编辑器整包回退都走这同一条串行链。

`PUT /api/option/` 对 `console_setting.announcements` 额外要求请求带
`expected_value`（读取时服务端返回的原始串，按字符串精确比较）：

```json
{"key": "console_setting.announcements", "expected_value": "[...]", "value": "[...]"}
```

- 缺少 `expected_value`：HTTP 409，`code=ANNOUNCEMENT_BASELINE_REQUIRED`，不写入。
- 锁内比对与数据库当前值不一致（期间被单条接口或另一实例改过）：HTTP 409，
  `code=ANNOUNCEMENT_CONFLICT`，不覆盖，由客户端重新读取后再试。
- 一致才校验并覆盖；校验失败仍是业务错误（HTTP 200 + `success:false`）。

非公告 option 不受该字段影响。
