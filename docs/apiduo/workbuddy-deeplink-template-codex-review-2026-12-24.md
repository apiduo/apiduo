- 审查时间: 2026-12-24 12:49–13:06 (GMT+8)
- 工具: codex exec（codex-cli 0.178.0，`-p deep --approve-for-me`，gpt-6.3-astra + xhigh）
- 会话: `01a2a662-b035-7930-be48-c182ea40b390`，15m54s，exit 0；input 7,368,179（cached 7,198,624）/ output 30,402（reasoning 6,599）
- 仓库 HEAD: `7c2997040` + 未提交工作区（WorkBuddy 深链模板后台可配；方案 A 与模板改造均未提交）
- 范围: 后端 `model/apiduo_coding_plan.go`、`model/apiduo_coding_plan_settings.go`、`controller/apiduo_coding_plan.go`、`controller/misc.go` 及测试；前端 `workbuddy-deeplink.ts`、`coding-plan-tokens-card.tsx`、`coding-plan-settings-section.tsx`、`api.ts`、`types.ts`、`status-query.ts`、`system-config-store.ts`、7 语 `apiduo/*.json`、`.apiduo/merge-budget.txt`；未跟踪新文件 `workbuddy-deeplink.ts`、`workbuddy-deeplink.test.ts`、`workbuddy-status-sync.test.ts`
- 输入: 任务书 `/tmp/codex-deep-wbreview-20261224-124957/prompt.txt`；原文 `/tmp/codex-deep-wbreview-20261224-124957/review.md`
- 输出: 「一、调度方核实」为主调度独立复跑结果；「二、Codex 复核原文」为 `review.md` 逐字原文

---

## 一、调度方核实

### 1.1 总体结论

Codex deep 给出「可合入」结论，修复 1 项 P1、4 项 P2、2 项 P3，保留 1 项 P3（展开后 URL 无独立字节上限，需产品/客户端确认）。

- 修复前复现属实：Codex 日志 `vitest-red.log` 显示定向测试 `13 failed | 12 passed`；`go-model-red.log` 显示旧读逻辑把按生成格式拼出的假令牌原样读出、边缘带 BOM 的 2048 码点模板被判超长。
- 主调度独立复跑（不采信自报）：

| 检查 | 结果 |
|---|---|
| `go build ./...`、`go vet ./model ./controller` | exit 0 |
| `go test ./model -run 'TestCodingPlanWorkBuddyLink' -count=1` | ok 0.993s |
| `go test ./controller -run 'WorkBuddy\|GetStatusExposesCodingPlan\|TestAdminUpdateCodingPlanSettingsIsAtomic' -count=1` | ok 0.800s |
| `cd web && vitest run src/features/apiduo-coding-plan src/i18n` | 30 文件 / 452 passed（修复前 450） |
| `oxlint` 11 个 TS/TSX | 0 error，仅 `system-config-store.ts:105` 上游既有 warning |
| `oxfmt --check` 相关文件 | 通过 |
| `bun check -b` | 0 error（2,943 files） |
| `rsbuild build` | exit 0 |
| `go run ./tools/markercheck`、`-cost` | 通过；`456/2243/25612/8662` 与预算末条一致（复核未增上游挂接） |
| 七语 `apiduo/*.json` | 7 语均覆盖 en 全部键、en value=key；上游 `locales/` 未改 |
| `git status` 对比基线 | 文件集合未变（仅并行会话新增 `design/model-lifecycle-promo.html`、`docs/apiduo/model-lifecycle-promo-plan.md` 两个无关未跟踪文件） |

### 1.2 复核修复点抽查

1. **P1 明文令牌误粘贴进模板会经 `/api/status` 匿名公开**：Go `workBuddyLiteralToken` 按 `sk-coding-` + 40 位字母数字拦截，保存与读库均拒绝（错误不回显原文），前端 `LITERAL_TOKEN` 同口径拦截并提示用 `{key}`；仅匹配当前生成格式。抽查 `model/apiduo_coding_plan.go` 与 `lib/workbuddy-deeplink.ts` 确认已落地，测试含「错误信息不含令牌原文」断言。
2. **P2 保存后同 SPA 会话令牌页读到旧 store**：`workbuddyLinkMutation.onSuccess` 写回 `useSystemConfigStore.setConfig({codingPlanWorkBuddyLink})` 并调用 `invalidateCodingPlanReaderQueries(queryClient)`；设置页测试含「fresh status query 不活跃时保存仍即时发布」用例。属实。
3. **P2 旧 localStorage 脏模板可绕过协议检查 / 孤立代理码元触发 `URIError`**：`validateWorkBuddyLinkTemplate` 在构造链接时重校验，非法回落内置模板，`trimTemplate` 将孤立代理替换为 U+FFFD。属实。
4. **P2 空白/长度口径统一**：Go `unicode.IsSpace || U+FEFF` trim 与内部空白拒绝；JS `WORKBUDDY_SPACE = /[\s\u0085]/` 对齐；按码点限长。属实。
5. **P2 保存期间可编辑导致草稿丢失**：两 textarea 在 `mutation.isPending` 时 `disabled`，失败保留草稿。属实。
6. **P3 本地撤稿 / aria 关联 / 文案补键**：`usingWorkbuddyDefaults` 时恢复按钮只 `setWorkbuddyDraft(null)` 不发 PUT；`FieldErrors` + `aria-invalid`/`aria-describedby`；新增 2 个键（URL 原文变量说明、公开模板警示）七语已覆盖。
7. **P3 测试加强**：后端保存测试增加「只改显示名不动模板」「只提交 url_template」「只提交 prompt_template」「清空回默认」「非法含令牌不覆盖旧值」与 SQLite/MySQL/PG 三库子测试；令牌卡测试改为显式配置网关（非写死 localhost）并验证尾斜杠。
8. **保留未改 P3**：`2048` 码点 URL 模板含 253 个 `{prompt}` + 8000 emoji 时展开 URL 约 24MB 且 `overLimit=false`。属极端管理员配置，现有需求未规定最终 URL 上限；建议先实测客户端能力再定是否限制。

## 二、Codex 复核原文

# WorkBuddy 深链模板后台可配 · 对抗性复核

**结论可合入。** 以 `HEAD 7c2997040` 和执行时的未提交工作区为基线，已修复 1 项 P1、4 项 P2 和 2 项 P3，剩余 1 项 P3 需要产品或客户端确认。结论适用于下列三个未跟踪文件一并纳入的完整工作区。没有提交、推送或部署。

## 发现与处置

行号按修复后的工作区。以下前端相对路径以 `web/src/features/apiduo-coding-plan/` 为根。

| 编号 | 级别 | 文件与行号 | 问题、证据和处置 |
|---|---|---|---|
| 1 | P1 | `model/apiduo_coding_plan.go:779-828`、`controller/misc.go:174`、`admin/coding-plan-settings-section.tsx:1324` | 误粘贴完整令牌会公开给匿名访问者。旧读取逻辑对按生成格式拼出的假令牌原样返回，状态接口直接下发该对象，前端还会保存状态快照。已修复。保存和读库均检查 URL 与提示词中的 `sk-coding-` 加 40 位 ASCII 字母数字，拒绝保存且错误不回显原文，脏记录回落默认。前端同样拦截并提示使用 `{key}`。保留单纯的前缀说明。 |
| 2 | P2 | `admin/coding-plan-settings-section.tsx:741-758`、`lib/invalidate-readers.ts:81-100` | 保存或恢复默认只更新管理查询，令牌页直接读 store。预置旧值后，两个测试在修复前均仍收到旧模板。已将成功响应立即写回 store，并调用现有 `invalidateCodingPlanReaderQueries` 使全局状态失效。回归测试同时检查无活跃订阅时的 store 和实际 QueryClient 失效状态。 |
| 3 | P2 | `lib/workbuddy-deeplink.ts:63-115,157-201`、`console/coding-plan-tokens-card.tsx:319,657,1395` | 旧持久化状态可绕过后端协议检查。带 `{prompt}` 的 HTTPS 模板可以把含令牌的提示词带入外部地址，孤立 UTF-16 代理码元会触发 `URIError: URI malformed`，影响创建后的明文弹窗。已在构造链接时按同一套规则重新校验，非法地址回落内置模板，非字符串容错，孤立代理码元替换为 U+FFFD。没有把本地缓存损坏等同于远程可利用的 XSS。 |
| 4 | P2 | `model/apiduo_coding_plan.go:782-805`、`lib/workbuddy-deeplink.ts:58-100` | 旧 Go 只查四种内部空白，JS 的空白集合和 Go TrimSpace 在 U+0085、U+FEFF 上也不同。边缘带 BOM 的 2048 码点模板在旧 Go 下报超长。已统一按 Unicode White_Space 加 U+FEFF 去首尾、拒绝 URL 内部空白，严格区分小写协议，按码点限长。 |
| 5 | P2 | `admin/coding-plan-settings-section.tsx:753,1260,1297` | 保存期间原有文本框仍可编辑，成功回调无条件清空草稿，会丢失请求发出后输入的内容。已在保存和恢复请求期间禁用两框，失败后保留原稿并重新允许编辑。用可控 Promise 验证。 |
| 6 | P3 | `admin/coding-plan-settings-section.tsx:539-543,1261-1317,1349-1359` | 已存值为空时，脏草稿无法通过恢复按钮撤销。校验信息也未关联具体输入框。已支持本地撤稿且不发 PUT，已有覆盖时仍提交双空值。复用 FieldErrors 关联 aria-invalid、aria-describedby，验证纯空白、退出提醒和恢复后的状态。补充 URL 原文变量说明。 |
| 7 | P3 | `controller/apiduo_coding_plan_settings_atomic_test.go:84-172`、`admin/__tests__/coding-plan-settings-section.test.tsx:891-978`、`console/__tests__/coding-plan-tokens-card.test.tsx:248` | 原保存测试只检查 mock 收参，令牌页测试写死 localhost。已断言实际缓存、表单和 href，以显式配置的网关验证 host 和尾斜杠。后端在已存非空模板上检查非法混合更新不会覆盖旧值，并补单段提交、只改显示名、清空返回和三库用例。 |
| 8 | P3 | `lib/workbuddy-deeplink.ts:191-202` | 展开后 URL 无独立上限。用 Bun 调用真实构造器，2048 码点的 URL 模板含 253 个 `{prompt}`，配 8000 个 emoji，得到 `expanded URL chars 24288024 overLimit false`。这是合法但极端的管理员配置，可能超出浏览器或桌面端能力。暂未修改，现有要求允许重复替换，未指定最终 URL 字节上限。建议先实测目标客户端，再决定是否限制或提示。 |

## 其余契约与安全边界

- `controller/apiduo_coding_plan.go:674-695,741-771` 的 GET 列表和 PUT 成功响应都带 `workbuddy_link`。错误分支返回错误信封。顶层字段省略时不改已有模板。提交对象按整组替换，缺失的子字段回到对应默认值。`model/apiduo_coding_plan_settings.go:76-85` 在进入写事务前做校验。原拒绝测试对显示名确实有约束，本次增加了具体错误和非空旧数据的断言。
- `model/apiduo_coding_plan.go:814-830` 的 DB 为空分支直接返回默认值，该分支经静态核对。缺记录、坏 JSON、超长和含完整令牌的旧值已用测试验证。`lib/__tests__/workbuddy-status-sync.test.ts:52,71` 通过真实 ensureStatus 和 store 检查映射及缺字段清除旧值。
- 单段覆盖独立回落，双空用内置默认。占位符只扫描模板一遍，未知变量保留，网关去除末尾斜杠。模板长度和替换后提示词长度分别判断。直接传入 8001 码点提示词或合法模板展开后超过 8000，均禁止生成可打开的链接。2048 是 URL 模板上限。
- 严格小写前缀固定浏览器外层协议。令牌页用 React href 和 noreferrer，未使用 HTML 注入。实际令牌由 `model/apiduo_coding_plan_token.go:20-21,42-50` 生成，随机部分仅字母数字。按要求保留 URL 中 `{key}` 等变量原文替换，只有 `{prompt}` 百分号编码。编码不隐藏密钥。写模板的管理员必须可信，前缀不约束桌面端执行的提示词内容。
- `router/api-router.go:29` 和 `controller/misc.go:41,174` 没有因模板增加缓存响应头。只读请求 `curl -sS -D - -o /dev/null http://127.0.0.1:39047/api/status` 得到 `HTTP/1.1 200 OK`，未见 Cache-Control。该实例没有换成本次构建。全局查询的 5 分钟 staleTime 与 HTTP 响应缓存是两件事。此次修复针对保存所在的 SPA 会话。
- 已有 Textarea 带 `max-h-96 overflow-y-auto`，两个 Label 的 htmlFor 与 id 匹配，沿用页面的 beforeunload 机制。它不保证 SPA 站内切页时出现确认框。未增加自定义控件和路由拦截。
- 三个上游文件的新增行都在现有或新增 APIDUO 标记块中。映射、类型与空值分别在状态查询和 store 内，业务校验在自有文件。本次复核未增加上游挂接，无需调整预算。七语相对 HEAD 共 23 个新键，含上一轮 8 个、本轮原有 13 个和本次 2 个。单花括号是字面模板变量，七语变量集合一致，英文值等于键。沿用上游已有 Restore defaults，未写入上游语言包。

## 本次实际修改

- 后端 3 个文件，`model/apiduo_coding_plan.go`、`model/apiduo_coding_plan_test.go`、`controller/apiduo_coding_plan_settings_atomic_test.go`。
- 前端 5 个文件，`lib/workbuddy-deeplink.ts`、`lib/__tests__/workbuddy-deeplink.test.ts`、`admin/coding-plan-settings-section.tsx`、`admin/__tests__/coding-plan-settings-section.test.tsx`、`console/__tests__/coding-plan-tokens-card.test.tsx`。
- 七语覆盖文件 `web/src/i18n/apiduo/{en,zh,zh-TW,fr,ja,ru,vi}.json`，仅追加公开性警示和 URL 原文变量说明。上游 i18n 同步脚本在临时副本运行，工作区上游 locales 保持原状。
- 本次未修改 `design/`、`docs/apiduo/ops-hosts.md`、预算或其他无关文件。

## 独立验证

下表为实际执行命令和最终输出摘要。前端均在 `web/` 执行。修复前定向 Vitest 有 `13 failed | 12 passed | 56 skipped`，Go 模型测试复现了旧记录中完整假令牌被读出和 BOM 边界超长。

| 命令 | 最终输出摘要 |
|---|---|
| `go build ./...`、`go vet ./model ./controller` | 均 exit 0 |
| `go test ./model -run 'TestCodingPlanWorkBuddyLink' -count=1` | `ok github.com/QuantumNous/new-api/model 0.674s` |
| `go test ./controller -run 'WorkBuddy\|GetStatusExposesCodingPlan' -count=1` | `ok github.com/QuantumNous/new-api/controller 0.791s` |
| 同上过滤器追加 `TestAdminUpdateCodingPlanSettingsIsAtomic` | `ok github.com/QuantumNous/new-api/controller 0.809s` |
| 设置临时 TEST_MYSQL_DSN 与 TEST_POSTGRES_DSN 后运行 `go test ./controller -run '^TestAdminUpdateCodingPlanWorkBuddyLink$' -v -count=1` | SQLite 3.50.4、MySQL 8.2.0、PostgreSQL 17.12 三个子测试均 PASS，`ok github.com/QuantumNous/new-api/controller 1.429s`。仅用隔离测试库，两个临时容器已回收。未改 schema。 |
| `./node_modules/.bin/vitest run src/features/apiduo-coding-plan src/i18n` | `Test Files 30 passed (30)`，`Tests 452 passed (452)` |
| `./node_modules/.bin/oxlint -c .oxlintrc.json <11 个相关 TS/TSX>` | exit 0，仅 `system-config-store.ts:105` 的 `no-useless-fallback-in-spread`，HEAD 第 97 行已有相同表达式 |
| `./node_modules/.bin/oxfmt -c .oxfmtrc.json --check <上述文件及七语 JSON>` | `All matched files use the correct format.`，18 files |
| `bun check -b` | `No type errors in 2,943 files across 2 projects` |
| `./node_modules/.bin/rsbuild build` | `ready built in 4.83s`，exit 0。路由扫描提示 surface-guard.test.ts 和 admin-guard.test.ts 未导出 Route，均在本轮范围外。 |
| `go run ./tools/markercheck`、`go run ./tools/markercheck -cost` | `标记块覆盖检查通过（遗留欠账 0 个文件 / 0 行）`，`合计：上游文件 456 个，标记块 2243 个，新增 25612 行，删除上游 8662 行`，与预算末条一致 |
| 七语增量键及占位符比对、`git diff --check -- web model controller .apiduo` | 七语各 `new vs HEAD 23 invalid []`，`validator keys 6 missing []`，diff 检查无输出 |

## 合入与人工确认

1. 实际未跟踪的是 `web/src/features/apiduo-coding-plan/lib/workbuddy-deeplink.ts`、`lib/__tests__/workbuddy-deeplink.test.ts`、`lib/__tests__/workbuddy-status-sync.test.ts` 三个文件。仅导出 git diff 会丢失构造器，导致导入失败。此次按要求未暂存或提交。
2. 未实际调起桌面客户端、使用真实 API 令牌或重启本地服务。自动化验证覆盖后台交互、状态、href、复制和后端接口。客户端最终 URL 容量待确认。完整令牌识别只覆盖当前生成格式，不会识别任意密钥或编码变体，也不会清理曾经写入的历史快照。若既往曾公开真实令牌，应撤销并轮换。
3. 凭据边界参考 [OWASP ASVS 5.0.0 V14.2.1、V14.2.3、V14.3.3](https://github.com/OWASP/ASVS/blob/master/5.0/en/0x23-V14-Data-Protection.md)、[Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) 和 [Secrets Management](https://cheatsheetseries.owasp.org/cheatsheets/Secrets_Management_Cheat_Sheet.html)。本次检查覆盖公开配置、浏览器存储与传递边界。用户主动打开或复制的自定义协议链接仍可能携带明文令牌，应按密钥保管。未对桌面端或整套认证系统作合规结论。
