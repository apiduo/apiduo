# 性能优化测试计划（2026-12-18）

> 来源：2026-12-17 晚 ~ 2026-12-18 凌晨三批性能优化的验收记录，以及 Codex 只读对抗复核
> （`gpt-6.3-astra` high，批次 `.workbuddy/evidence/review-20261218-0236/`，g1 后端 / f1 前端）
> 的「D. 测试缺口」与「B. 存疑点」。复核原文见 `g1/retry-1/result.json` 与 `f1/retry-1/result.json` 的 `summary`。
>
> 状态图例：**已有** = 仓库内已存在并已运行通过的测试；**复核后补** = 复核结束当天已顺手补上的用例；
> **待补** = 本计划新增的测试项；**待决策** = 先定产品/设计口径再写测试。

## 一、本轮改动与现有验证基线

| 改动 | 文件 | 现有测试 / 验证 |
|---|---|---|
| ① JSON 路由字段单遍解析 | `middleware/json_request_fields.go`、`middleware/distributor.go` | `json_request_fields_test.go`（25+ 组扫描器用例 × 7 种分块、内存/磁盘路径）、`distributor_test.go:TestJSONModelRoutingUsesReadersForDiskBodies`（18 子例）、`json_request_fields_bench_test.go`（同进程 A/B 基准） |
| ② 账单保留期清理分批化 | `service/billing_retention.go` | `billing_retention_test.go`：`TestPurgeBillingBeforeRemovesOlderPeriodsOnly`、`TestPurgeBillingBeforePagesThroughAllBatches`、`TestPurgeBillingRetentionDisabled` |
| ③ 通知阈值前置 | `service/quota.go` | 仅 `user_notify_test.go:TestQuotaReminderFiresOncePerDrop`（测纯函数，不覆盖 goroutine 时序） |
| ④ 计费输入共享 body | `relay/helper/billing_expr_request.go` | `billing_expr_request_test.go` 两个解析用例（未测别名/并发） |
| ⑤ 定价列 `useMemo` | `web/src/features/pricing/components/pricing-columns.tsx`、`pricing-table.tsx` | 无专门引用稳定性测试 |
| ⑥ 日志页 tiered 摘要延迟 | `web/src/features/usage-logs/components/columns/common-logs-columns.tsx` | `usage-facts.test.tsx`、`detail-preview.test.tsx` 有 tiered/task 展示用例（含 `is_task: true` 的详情用例，但未直接断言 tiered+task 分支不走 `getTieredBillingSummary`） |
| ⑦ `parseLogOther` LRU 缓存 | `web/src/features/usage-logs/lib/format.ts` | `log-other-lifting.test.ts`：同串引用复用、512 上限淘汰顺序 |
| ⑧ 全局 query retry 收紧 | `web/src/lib/query-client.ts` | `server-error-notifications.test.ts`（21 例，但均显式 `retry: 2/false`，未测默认 retry 次数） |
| 压测（非 CI） | 本地容器 + mock 上游 | `.workbuddy/evidence/perf-loadtest-20261218/`（1 MB/8 MB 场景 CPU -15.4%/-26.1%） |

## 二、待补测试项（复核建议）

### A. 后端 / Go

#### T-G1 路由字段解析：错误优先级组合
- **状态**：**已有**（`middleware/json_request_fields_contract_test.go` `TestGetModelFromJSONBodyErrorPriority`，9 组组合 × 内存/磁盘） · **优先级**：P1
- **背景**：现有 `TestJSONModelRoutingUsesReadersForDiskBodies` 每个用例只触发一种错误；旧实现先完成整份 JSON 校验与 `model` 重复计数，再检查字段类型，三者同时出现时的优先顺序没有端到端用例锁定。
- **用例表**（均为 `getModelFromJSONBody` 端到端，磁盘/内存两种存储各跑一遍）：
  1. `{"model":1,"model":2}` → `model must be provided once`（重复优先于类型错误）
  2. `{"model":false,"model":false} {}` → `invalid JSON request body`（非法 JSON 优先于重复/类型）
  3. `{"model":"a","model":"b","group":[]}` → `model must be provided once`
  4. `{"model":"a","group":[]}` → `field group must be a string`
  5. `{"group":{},"model":"m"}` → `field group must be a string`
  6. `{"model":null,"group":1}` → `field group must be a string`
  7. `{"\u006dodel":"a","model":"b"}` → `model must be provided once`
- **断言**：`require.EqualError` 精确错误文本；成功用例同时断言回放的 `c.Request.Body` 与原文一致。

#### T-G2 路由字段解析：64 KiB 窗口精确边界（磁盘路径）
- **状态**：**已有**（`middleware/json_request_fields_contract_test.go` `TestGetModelFromJSONBodyDiskWindowBoundary`） · **优先级**：P1
- **背景**：磁盘 body 走 `ojson.ValidReader(io.TeeReader(reader, &scanner))`，`ojson.readerWindow = 64 KiB`；现有分块测试按固定 1/2/3/5/17/64/字节切，未保证切点正好落在窗口边界。
- **用例**：构造约 130 KB 的合法 JSON，使目标字符分别落在偏移 65535/65536/65537：
  - `model` key 的起始引号、`model` key 中间的 `\u006d` 转义序列；
  - `model` 字符串值中的 `\"` 转义与结尾引号；
  - 嵌套数组/对象值中的 `}` / `"`；
  - 顶层 `group` 与 `model` 两个字段跨越边界的先后顺序。
- **断言**：内存与磁盘存储解析结果一致（model、group、modelCount）；非法截断在边界处仍返回 `invalid JSON request body`。

#### T-G3 Unicode 解码：旧新实现逐字节对照
- **状态**：**已有**（`middleware/json_request_fields_contract_test.go` `TestJSONRoutingFieldValueMatchesOjsonDecoding`，20 个字面量 × model/group 对照旧 `ojson.GetManyBytes`；另 `json_request_fields_test.go` 3 例） · **优先级**：P1
- **背景**：`StringValue` 现已改用 `ojson.ParseBytes(v.raw).String()` 以与旧 `ojson.Result.String()` 同语义。复核时已发现的差异：逆序代理对 `"\ude00\ud83d"`（旧=单个 U+FFFD）、非法 UTF-8 原始字节 `"\xff"`（旧=原样保留）、孤立高分代理 `"\ud800"`；已补这三个用例。
- **待补**：
  - 固定一份「oracle 表」：`{"model":<literal>}` 的 literal 覆盖合法代理对、孤立高/低代理（`\ud800` / `\udc00`）、逆序代理对、双高代理、混合多对、`\u0000` 与 `a\u0000b`、非法 UTF-8 单/多字节（`\xff`、`\xc3`、`\xe4\xb8` 截断序列）、原始中文；
  - 其中一组断言以 `ojson.GetManyBytes([]byte(body), "model")[0].String()` 为基准（在测试里注明 oracle 就是旧实现）；
  - 覆盖 `StringValue` 以外的字段：`group` 同解码路径共享同一函数，选 1–2 例即可。

#### T-G4 配额通知：RelayInfo 快照与并发时序
- **状态**：**已有**（决策已定：`service/quota.go` 已在提交前快照 `UserId`/`UserEmail`/`UserSetting`，闭包不再读 `relayInfo`；测试 `service/quota_notify_gate_test.go` 覆盖快照、门控不触发、订阅护栏；验证过旧写法会让快照测试失败） · **优先级**：P2
- **背景**：复核存疑点——`checkAndSendQuotaNotify` / `checkAndSendSubscriptionQuotaNotify` 把阈值判断提前后，异步闭包仍通过 `relayInfo` 指针读 `UserId`、`UserEmail`、`UserSetting`。静态查调用点无池化/复用，但缺测试锁定。
- **用例**：
  1. 用 `go test -race` 写一个提交后立刻改写 `relayInfo.UserSetting` / `UserEmail` 的回归用例：要么复现 race 后改为「调用时把闭包需要的字段拷成局部快照」，要么断言当前实现不触发（若决定先做快照改造，本用例即锁定快照语义）；
  2. 阈值**未达到**时不提交 goroutine：通过可注入的 `gopool.Go` hook 或计数器断言提交次数 0；达到阈值时恰好 1 次；
  3. 订阅版本：`relayInfo == nil`、`SubscriptionId == 0`、`SubscriptionAmountTotal <= 0` 提前返回不 panic、不提交。
- **决策项**：是否顺手把 `UserId`/`UserEmail` 在提交前拷为局部变量（行为不变，消除未来复用风险）。

#### T-G5 `cloneRequestInput` 共享 body：别名与并发只读
- **状态**：**已有**（`relay/helper/billing_expr_request_share_test.go`：`TestCloneRequestInputSharesReadOnlyBody`、`TestCloneRequestInputSharedBodyConcurrentReads`；新建自有文件避免动上游测试文件） · **优先级**：P2
- **用例**：
  1. 别名断言：`cloneRequestInput` 返回的 `Body` 与传入 `src.Body` 共享底层数组（`&out.Body[0] == &src.Body[0]`），`Headers` 为独立 map（改 clone 的 header 不影响 src）；
  2. 并发只读：N 个 goroutine 同时 `cloneRequestInput` 后调用 `ojson.GetBytes(clone.Body, "model")` 与 `json.Marshal(clone.Headers)`，`go test -race` 通过；
  3. 文档化陷阱：注释中已写明共享契约，测试名带 `SharedReadOnly` 以便搜索。

#### T-G6 账单清理分批：失败续删、整批边界、计数分离
- **状态**：**已有**（`service/billing_retention_resilience_test.go`：`TestPurgeBillingBeforeExactBatchMultiples`、`TestPurgeBillingBeforeResumesAfterDeleteFailure`、`TestPurgeBillingBeforeCountsRowsWhenFilesAreMissingOrUnremovable`、`TestPurgeBillingBeforeDefaultBatchSizeIsUsable`） · **优先级**：P1
- **用例**：
  1. **整批边界**：过期账单数恰为 `batchSize` 的整数倍（用 `batchSize=2` 种 4 份 + 另一例种 1 份 + 另一例种 3 份），断言计数正确且循环终止（覆盖「恰好整批会再查一次空批」路径，现有用例是 5 份 / 批 2 → 2+2+1）；
  2. **删除失败续删**：用 GORM callback（或 `sqlmock`）让第二批次对 `billing_statement_exports` 的 `IN` 删除返回错误 → 断言 `PurgeBillingBefore` 返回错误、此前批次的计数保留、后续重跑可把剩余过期账单清干净且 total 计数不重不漏（保留账单头可续删）；
  3. **文件缺失 / 删文件失败与行计数分离**：导出记录存在但磁盘文件不存在（或只读目录使 `os.Remove` 失败）→ `result.Files` 不增、`result.Exports` 仍按 `RowsAffected` 计数、`result.Lines`/`Statements` 正常；
  4. **默认批大小**：用 `billingPurgeBatchSize` 常量与 `purgeBillingBefore(..., billingPurgeBatchSize)` 至少在 1 份过期账单时结果一致（防止默认值被改成 0 造成死循环）。
- **可选**：并发写入（另一个事务同时插新账单）行为——SQLite 单连接下意义有限，标注为 MySQL 专属、可不进 CI。

### B. 前端 / TypeScript

#### T-F1 默认 query retry 行为
- **状态**：**已有**（`web/src/lib/__tests__/query-client-retry.test.ts`：6 例，生产 500/网络错误各 2 次尝试、DEV 1 次、401/403 1 次、显式 retry 覆盖、mutation 1 次） · **优先级**：P1
- **背景**：现有 `server-error-notifications.test.ts` 的用例都显式写 `retry: 2/false`，测不到 `defaultOptions.queries.retry` 本身。
- **用例**（axios adapter mock，记录请求次数，`retryDelay` 走默认时用 fake timers 或 spy 立即执行）：
  1. 生产模式（`import.meta.env.DEV` 伪为 false）普通 500/网络错误：恰好 **2 次**尝试（首次 fail → retry 一次 → 第二次 fail 结束），不再有旧行为 5 次；
  2. `import.meta.env.DEV` 为 true：**1 次**尝试，不重试；
  3. 401 / 403：**1 次**尝试（不因默认 retry 而重试）；
  4. 调用方显式 `retry: false` / `retry: 3` / 自定义函数：覆盖默认行为；
  5. mutation 默认不重试（`defaultOptions.queries` 不影响 mutation）：mutation 失败只触发一次。

#### T-F2 `usePricingColumns` 引用稳定性与选项同步
- **状态**：**已有**（`web/src/features/pricing/__tests__/pricing-columns-stability.test.tsx`：同参同引用、5 个字段变化重建、语言切换重建、cell 闭包与 options 绑定） · **优先级**：P1
- **用例**（`renderHook`）：
  1. 同 `t`、同 options 对象 rerender → 返回的数组引用不变（`toBe` 上一次）；
  2. options 对象重建但 5 个字段值未变 → 仍为新引用（依赖对象引用，符合设计），由调用方 memo 保证；因此测试改为断言 `PricingTable` 重渲染时列不变（可对 `PricingTable` 做 render 计数或直接测 memo 后的 `columnsOptions` 引用）；
  3. 5 个字段（`tokenUnit`、`priceRate`、`usdExchangeRate`、`showRechargePrice`、`selectedGroup`）任一变化 → 数组引用变化，且价格单元格闭包输出随之变化（各取其 1 列断言渲染值）；
  4. i18n 语言切换（`i18n.changeLanguage`）→ 列引用变化且表头文本更新。

#### T-F3 日志详情：tiered task / 非 task 两条展示路径回归
- **状态**：**已有**（`web/src/features/usage-logs/components/__tests__/tiered-lazy-summary.test.tsx`：task 分支不调用 `getTieredBillingSummary` 且展示任务档位、非 task 调 1 次、普通行不调用） · **优先级**：P2
- **背景**：`buildTypeDetailSegments` 的 `getTieredBillingSummary` 移入非 task 分支；`detail-preview.test.tsx` 已有 `is_task: true` 用例但未直接锁定 tiered+task 展示段内容。
- **用例**：
  1. `billing_mode: 'tiered_expr'` + `is_task: true` + `expr_b64`：断言任务档位表仍由 `parseTaskTiersFromExpr` 渲染（名称/价格/命中档），并 `vi.spyOn`（或模块 mock）`getTieredBillingSummary` 断言该路径**不调用**它；
  2. `billing_mode: 'tiered_expr'` + `is_task: false`：断言 `getTieredBillingSummary` 被调用 1 次且展示段与旧快照一致；
  3. 非 tiered 或 `billing_mode` 缺失：不调用 `getTieredBillingSummary`、不报错。

#### T-F4 `parseLogOther` 缓存边界与隔离
- **状态**：**已有**（缓存两例移入新文件 `web/src/features/usage-logs/lib/__tests__/log-other-cache.test.ts`，每例 `vi.resetModules()` + 动态 import 隔离状态；新增非对象 JSON、异常不缓存、null 计入上限、空串早返回；**「登出/切换账号是否清空缓存」仍待产品决策**） · **优先级**：P2
- **用例**：
  1. `'null'` / `'[]'` / `'123'` 等合法但非对象/空值输入：返回与现有实现一致的 `null` 或对象，不抛异常（缓存命中 `null` 分支正确）；
  2. malformed 输入：重复调用各自抛错/返回 null，`JSON.parse` 被再次调用（异常不缓存）；用 `vi.spyOn(JSON, 'parse')` 计数；
  3. 缓存容量：插入 512 条后旧条目被淘汰（已有），再补「`null` 也可被缓存且计入 512 上限」的边界；
  4. 测试隔离：现有 LRU 测试会污染模块级 `logOtherCache`（后续同文件用例或将来顺序变化可能受影响），改为 `vi.resetModules()` + 动态 import 或在文件末尾执行。
- **待决策**：模块级缓存是否需要登出/切换账号时清空（`logout` 流程调用一个 `clearLogOtherCache()`）。若产品要求隔离，加「登出后再次 `parseLogOther` 同串重新解析（或缓存清空）」测试；当前缓存键为整串原始 JSON、不同投影不会串，但 `admin_info` 保留在内存里。**先定口径再写测试**。

#### T-F5 测试代码清理（非功能，复核附带建议）
- **状态**：**暂缓**（修改上游测试文件会让合并面 files/blocks 上涨，收益仅为测试内 memo 失效，不改；若将来重排该测试再顺手提为模块级常量） · **优先级**：P3
- **内容**：`CatalogPrice` 组件内联 `usePricingColumns({ tokenUnit: 'M' })` 导致测试内列数组每次重建、memo 失效；把 options 提为模块级常量对象，使测试与生产用法一致（也避免将来对渲染次数/引用稳定性的断言被测试自身写法干扰）。

## 三、执行方式

- 后端：`go test ./middleware ./service ./relay/helper -count=1`；涉及 T-G4/T-G5 的用例加 `-race`。
- 前端：`cd web && bun run test src/lib/__tests__/query-client-retry.test.ts src/features/pricing src/features/usage-logs src/features/models/__tests__/model-listing.test.tsx`，随后 `bun run typecheck`、`oxlint`/`oxfmt`。
- 变更文件若触及上游文件，改完跑 `go run ./tools/markercheck`（与 `-cost`）；新增测试文件不在合并面，不影响预算。
- 基准回归（可选）：`go test ./middleware -run '^$' -bench 'BenchmarkJSONRoutingFields' -benchmem -benchtime=1s -count=3` 确认单遍扫描收益未回退（内存 1 MB ≈ 331 µs / 8 MB ≈ 2.7 ms 量级）。

## 四、优先级与建议实施顺序

| 顺序 | 项 | 说明 |
|---|---|---|
| 1 | T-G1、T-G2、T-G3 | 路由解析是每请求热路径，契约细节最多、最容易被后续重构悄悄改坏；纯表驱动单测，成本低 |
| 2 | T-G6 | 清理逻辑涉及数据删除，边界与失败续删值得锁死 |
| 3 | T-F1、T-F2 | 前端两处行为型改动缺直接断言；测试可行、只加新文件 |
| 4 | T-G5、T-F3、T-F4、T-F5 | 语义/回归/数据清理类，风险低但价值明确 |
| 5 | T-G4 | 需先定「是否快照字段」；定了以后一次性写 race 用例 |

> 注：本计划只列本轮优化引入或暴露的测试缺口，不替代全仓测试；已有 `TestPurgeBillingBefore*`、`TestJSONModelRoutingUsesReadersForDiskBodies`、`log-other-lifting.test.ts` 等继续作为回归基线在 CI 跑。


## 五、实施记录（2026-12-18 03:2x–03:4x）

- 11 项中 10 项已落地：T-G1…T-G6、T-F1…T-F4；T-F5 暂缓（避免抬高合并面）。
- 新增自有测试文件（不进合并面）：`middleware/json_request_fields_contract_test.go`、`service/billing_retention_resilience_test.go`、`service/quota_notify_gate_test.go`、`relay/helper/billing_expr_request_share_test.go`、`web/src/lib/__tests__/query-client-retry.test.ts`、`web/src/features/pricing/__tests__/pricing-columns-stability.test.tsx`、`web/src/features/usage-logs/components/__tests__/tiered-lazy-summary.test.tsx`、`web/src/features/usage-logs/lib/__tests__/log-other-cache.test.ts`。
- 唯一的生产代码改动：`service/quota.go` 两个通知函数在 `APIDUO:quota-notify-gate` 块内快照 `userId`/`userEmail`/`userSetting`（复核 g1 存疑点）；`.apiduo/merge-budget.txt` 记录 deleted 5500→5504 的原因并收紧到实测 346/1232/17255/5504。
- 验证：`go vet` + `go test ./middleware ./relay/helper ./service -count=1` 全绿（含 `-race` 跑 T-G4/T-G5）；`go build ./...` 通过；`bun run typecheck` 0 错误；oxlint/oxfmt 干净；受影响前端测试 67 文件 1041 例通过；`go run ./tools/markercheck` 与 `-cost` 均通过。
