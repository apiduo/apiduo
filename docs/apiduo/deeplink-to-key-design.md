# 密钥级深链（Deep Link to Key）方案

状态：设计稿 · 2026-11-24
涉及：`web/src/routes/_authenticated/keys/index.tsx`、`web/src/features/keys/**`、`router/api-router.go`、`controller/token.go`

---

## 1 结论

「深链做到 key 处」的正确解法是 **用引用寻址，不用密钥寻址**。

深链只携带三样东西：`token_id`、`动作意图`、可选的一次性票据 `dl_*`。
明文 `sk-...` 不进 URL、不进 Referer、不进浏览器历史、不进 IM 转发。

需要明文的场合（复制、写入客户端配置），在落地页的已登录会话里用票据**兑换一次**，兑换即审计、即失效。

一行话：**URL 负责"找到哪个 key"，会话负责"取出这个 key"。两者不能合并。**

---

## 2 现状：为什么今天做不到

三个已验证的硬事实（读码确认，非推断）：

| # | 事实 | 位置 | 后果 |
|---|---|---|---|
| 1 | `/keys` 的 search schema 只有 `page / pageSize / status / filter / token`，其中 `token` 是**模糊搜索词**，传给 `searchApiKeys({token})` | `routes/_authenticated/keys/index.tsx:25-34`、`components/api-keys-table.tsx:247,277` | 深链最多落到"过滤后的列表"，落不到唯一一行 |
| 2 | 所有密钥弹窗由本地 state 驱动（`useDialogState`），不读 URL | `components/api-keys-provider.tsx:50` | 深链无法打开抽屉/详情，只能到列表页 |
| 3 | 唯一存在的客户端深链把**明文 key 拼进 URL**：`ccswitch://v1/import?...&apiKey=sk-...` | `components/dialogs/cc-switch-dialog.tsx:71-91` | 一旦被复制扩散，密钥即失控；且无 TTL、无审计、无次数限制 |

第 3 条是本次方案必须同时收口的技术债：它是"做到 key 处"的既有实现，也是最大的泄漏面。

---

## 3 威胁模型（先说清代价）

把 `sk-...` 放进 URL 后，它会出现在至少六个你不会主动检查的地方：

1. 浏览器地址栏历史与自动补全
2. `document.referrer`（落地页若加载任何第三方资源，key 随 Referer 外发）
3. 反向代理 / CDN / WAF 的 access log（查询串默认全量记录）
4. 客户端崩溃报告与前端错误上报（`location.href` 常被一并上报）
5. 系统剪贴板历史（macOS `pbpaste` 历史、Windows Win+V）
6. IM / 工单 / 邮件转发（"帮我看看这个链接"）

一次性票据把这六处的暴露内容降级为**一个 60 秒后失效、用一次即废、且绑定用户**的随机串。
它不能消除"客户端本地必须存明文"这个事实（任何 bearer token 客户端都要落盘），但它把**传递过程**的暴露窗口从"永久"压到"一次"。

---

## 4 协议设计

### 4.1 寻址（L1）

```
GET /keys?key=<token_id>&act=<verb>
```

- `key` 新增，语义是**唯一寻址**，与既有的 `token`（模糊搜索）严格区分，不复用。
- `act` ∈ `connect | copy | rotate | usage | edit`，缺省为 `connect`（打开接入面板）。
- 保留 `page / filter / status`：用户从深链关闭抽屉后，回退到原来的列表上下文，不跳回第一页。

取舍：没有用路径式 `/keys/:id`。原因是现行实现是"一张表 + 一个抽屉"，路径式需要新增 `$keyId` 路由与平行布局，且丢失分页上下文；query 式改动面小、可渐进。若后续需要被大量外部系统引用（工单模板、邮件），再升级为路径式并保留 query 301。

### 4.2 意图（L2）

| act | 落地行为 | 是否需要明文 |
|---|---|---|
| `connect` | 打开「接入」面板，选客户端 | 按客户端能力决定 |
| `copy` | 直接复制明文并 toast | 是（走兑换） |
| `rotate` | 打开编辑抽屉，聚焦「重新生成」 | 否 |
| `usage` | 打开该 key 的用量明细 | 否 |
| `edit` | 打开编辑抽屉 | 否 |

`act` 只是**界面意图**，不是授权。每个动作仍走既有接口与权限校验；`act` 非法值一律回落 `connect`，不报错（深链要抗手改）。

### 4.3 兑换（L3）

```
POST /api/token/:id/deeplink      → { code, exp, url, exchange_url }
POST /api/deeplink/exchange       → { key }        // 单次，消费即废
```

票据规则：

- 格式 `dl_` + 32 hex（128 bit），**服务端只存 `sha256(code)`**，不存明文
- TTL 60 秒，`used_at` 非空即拒绝
- 绑定 `(user_id, token_id, act)`；兑换时必须会话登录且 `user_id` 一致
- 绑定 UA 指纹的弱校验（`sha256(UA)` 记录并在不匹配时降级为"仅告警"，不硬拒 —— 深链常在另一个浏览器打开，硬拒会造成大量正常失败）
- 失败统一返回 `DEEPLINK_INVALID`，不区分"不存在/过期/已用/不属于你"，避免枚举

为什么 60 秒：够用户从 IM 点开、够落地页加载；不够被爬虫或群聊沉淀后利用。

### 4.4 数据表

```sql
CREATE TABLE deeplink_tickets (
  id            BIGINT PRIMARY KEY AUTO_INCREMENT,
  code_hash     CHAR(64) NOT NULL,          -- sha256(code)，不存明文
  token_id      BIGINT NOT NULL,
  user_id       BIGINT NOT NULL,
  act           VARCHAR(16) NOT NULL,
  ua_hash       CHAR(64) NULL,
  created_ip    VARCHAR(64) NULL,
  expires_at    DATETIME NOT NULL,
  used_at       DATETIME NULL,
  created_at    DATETIME NOT NULL,
  UNIQUE KEY uk_code (code_hash),
  KEY idx_expires (expires_at)
);
```

清理：复用现有后台任务机制，每分钟删 `expires_at < now() - 1h` 的行。不保留历史 —— 只留审计日志，不留票据。

### 4.5 审计

复用 `TokenOperationAudit` 中间件，新增动作名：

- `deeplink.issue`：谁、为哪个 token、什么 act、来源 IP
- `deeplink.exchange`：成功/失败、UA 是否匹配、耗时
- `deeplink.denied`：越权尝试（token 不属于当前用户）

**审计内容不得包含 code 明文或 key 明文**（与 AGENTS.md 的鉴权审计要求一致）。

### 4.6 限流

- `POST /api/token/:id/deeplink`：`CriticalRateLimit` + 每用户 30 次/小时（防批量签发当"免登录取 key"用）
- `POST /api/deeplink/exchange`：`CriticalRateLimit` + 每用户 60 次/小时
- 失败计数与既有 `UserCriticalRateLimit` 复用同一套键空间

---

## 5 前端改造点

| 文件 | 改动 |
|---|---|
| `routes/_authenticated/keys/index.tsx` | schema 增加 `key: z.number().optional().catch(undefined)`、`act: z.string().optional().catch('connect')` |
| `features/keys/components/api-keys-provider.tsx` | 新增 effect：读 `search.key` → `GET /api/token/:id` 精确取该行（**不走分页搜索**，避免"该行不在当前页"）→ `setCurrentRow` + `setOpen(actToDialog(act))` |
| `features/keys/components/api-keys-table.tsx` | 命中 `search.key` 时：行加 `data-deeplink-target` 高亮 + `scrollIntoView({block:'center'})`；行内新增「接入」按钮 |
| `features/keys/components/dialogs/connect-dialog.tsx`（新增） | 应用矩阵 + 深链/落地链接/配置片段三形态；默认不复选明文 |
| `features/keys/components/dialogs/cc-switch-dialog.tsx` | 改为先 `POST /api/token/:id/deeplink`，把 `apiKey` 换成 `code`（若客户端不支持则保留明文并**强制**显示一次性警告条，见 §7） |
| `features/keys/lib/deeplink.ts`（新增） | URL 构造/解析、act 白名单、应用能力表，唯一事实源 |

关键实现约束：**精确取行必须用 `GET /api/token/:id`**。若用 `searchApiKeys({token: name})` 反查，重名令牌会命中多行，深链就"不唯一"了 —— 这会让整个方案的第一性前提失效。

---

## 6 客户端能力矩阵

实测与推断分开标注，不要把推断当承诺。

| 客户端 | URL Scheme | 能否带 key | 依据 |
|---|---|---|---|
| WorkBuddy | `workbuddy://` 已注册（`CFBundleURLName = WorkBuddy Deep Links`），现有 13 个 host：`home / chat / connectors / experts / skills / channels / automation / teams / my-files / genie / agentmail` | **否**。无任何 models / provider / key 入口 | 实测 `Info.plist` + `app.asar` 字符串扫描 |
| CC Switch | `ccswitch://v1/import?resource=provider&apiKey=...` | 是（明文） | 现有实现，已上线 |
| Claude Code / Codex CLI | 无 scheme | 否，只能写配置文件 | 推断（CLI 类工具无深链注册） |
| Cherry Studio | `cherrystudio://providers/api-keys?v=1&data=<base64>` | 是（base64，非加密） | 待验证，需以官方文档为准 |

**由此得出的产品结论（重要）**：现阶段不可能做到"点一下 WorkBuddy 就自动配好 key"。
能做到的是把 WorkBuddy 从"手填 base_url + 手填 key + 手填模型名"降为"点链接 → 落地页 → 复制一段已填好的配置 → 粘贴"。
任何宣称"一键写入 WorkBuddy"的方案都是画饼，除非客户端侧新增 models 导入深链。

---

## 7 明知的取舍与不解决项

1. **CC Switch 仍是明文。** 它只接受 `apiKey` 字段，不接受 code。方案里只能压缩窗口（一次性 + TTL + 审计 + 警告条），不能消除。若坚持零明文，只能放弃 CC Switch 接入。
2. **客户端落盘仍是明文。** 这是 bearer token 的固有属性，不是本方案能修的。
3. **票据不防"用户自己转发给同一个人"。** 绑定 `user_id` 只能防跨账号，防不了"我把深链发给同事，同事用我的账号登录"。这类风险的边界是账号本身。
4. **`?key=` 可枚举，但不可利用。** 落地页先做归属校验，非本人一律"令牌不存在或无权访问"，且不区分 404/403。
5. **不做 key 前缀寻址。** `?key=sk-abcd` 听起来更"到 key 处"，但 `sk-` 只有 3 位前缀，碰撞率高，且会把明文片段送进 URL —— 与方案前提冲突。

---

## 8 分期与验收

### P0：可寻址（约 1 天）
`?key=` + 精确取行 + 高亮 + 抽屉自动打开。不含票据。

验收：`/keys?key=42&act=edit` 在已登录态下打开编辑抽屉；把 `42` 改成他人的 id 时提示"不存在或无权访问"；关闭抽屉后回退到原分页。

### P1：可安全兑换（约 3 天）
票据表 + 两个接口 + 审计 + 限流 + `connect-dialog` 接入面板。

验收：
- 同一 code 兑换两次，第二次 `DEEPLINK_INVALID`
- 61 秒后兑换失败
- 用户 B 用用户 A 的 code 兑换失败，且记为 `deeplink.denied`
- 审计日志中搜不到 `sk-` 与 `dl_` 明文

### P2：客户端适配（取决于客户端配合）
WorkBuddy 侧需新增 `workbuddy://models/import?...`（需跨团队）。在此之前，只交付"配置片段 + 落地页"，不承诺自动写入。

---

## 9 被否掉的方案

| 方案 | 否决理由 |
|---|---|
| `?key=sk-xxxx` 直接寻址 | 前缀碰撞 + 明文入 URL，前提self-defeating |
| 深链里放 base64(key) | base64 是编码不是加密，等价明文；且更容易被误认为"已脱敏" |
| 用 `token` 参数复用为寻址 | 它现在是模糊搜索词，改语义会破坏既有搜索行为，且重名不可唯一 |
| 落地页自动复制明文到剪贴板 | 剪贴板历史是泄漏面之一；改为"点一下复制"并给 30 秒后自动清空的提示 |
| 为每个客户端写本地 helper 直接改配置文件 | 越权写用户应用配置，跨平台成本高，且违反"不做隐式外部写入"的边界；只在 P2 作为可选 CLI 提供 |

---

## 10 原型

`design/deeplink-to-key-prototype.html` —— 四屏可交互：令牌页（行级接入入口）、接入面板（应用矩阵）、key 聚焦落地页（抽屉 + 过期态）、协议与审计。
