---
- 复核时间: 2026-12-09 23:45 – 23:51 (GMT+8)
- 复核工具: codex exec (ChatGPT.app codex-cli, model_reasoning_effort=high)
- HEAD: 21f3ad1a78ef243d90e8f2d4611cf82f0182fd45
- 相对 origin/main 的提交清单:
  - 21f3ad1a7 fix(task): 终态结算与转存不随同步桥查询预算取消
  - b0435ae4b test(model): 异步端点选路用例钉死本地执行开关
  - bc508f09a feat(channel): 图片增强按能力预过滤，同步桥预算传入上游查询
  - 2263e1e2e feat(image): 图片产物转存对象存储并按日期分区
  - e5d152ac8 fix(a11y): 抽屉关闭按钮的可访问名称跟随界面语言
- 退出码: 0
- 范围: git diff origin/main..HEAD (28 files, +1063 / -88)
- 性质: 只读复核，未修改任何仓库文件
---

**结论：有阻塞问题，建议暂缓合并。** 新增异步转存会主动抓取上游提供的 URL，但当前下载器没有把通过校验的 IP 绑定到实际连接。除此之外，私有桶的短期签名会被永久写进任务行，同步桥也仍可能在等待预算用完后占住请求和渠道槽位。

只读核对了 `origin/main..HEAD` 的 5 个提交。`git diff --stat origin/main..HEAD` 显示 `28 files changed, 1063 insertions(+), 88 deletions(-)`。未修改文件，未运行测试、构建、部署或数据库命令。以下给出的是源码结论，三库兼容性没有实机验证。

### 发现清单

| 严重度 | 问题、证据与建议修法 |
|---|---|
| **阻塞** | **异步转存的 SSRF 防护没有覆盖实际拨号。** 新路径先校验域名解析结果，随后用普通 `net.Dialer` 按主机名重新建连。两次解析结果可以不同，实际读取的内容随后会被写入渠道存储并交付。开启转存的渠道受影响。建议复用仓库已有的受保护拨号逻辑，强制只连接本次校验通过的 IP，保留逐跳重定向检查，并保证代理路径同样执行目标地址限制。下载器是既有代码，本次引入的是对异步任务结果 URL 的自动抓取入口。[异步下载入口](/Users/macstudio/WorkBuddy/apiduo/service/apiduo_image_task_artifact.go:89) · [DNS 校验](/Users/macstudio/WorkBuddy/apiduo/service/artifact_response_rewrite.go:666) · [实际拨号](/Users/macstudio/WorkBuddy/apiduo/service/artifact_response_rewrite.go:621) · [仓库内的受保护拨号实现](/Users/macstudio/WorkBuddy/apiduo/service/protected_fetch_client.go:198) |
| **高** | **私有桶会把仍然可用的结果链接换成已经过期的链接。** 无 `PublicBaseURL` 时，存储层返回预签名 URL，默认有效期 15 分钟。转存把该字符串写进 `private_data.result_url`，之后每次 GET 都原样返回。仓库里的 MPS 驱动本来可交付 24 小时链接，因此这里有可确认的有效期回退。最小修法是持久化任务只用有永久公开地址的目标，没有合格目标就保留原链。若要支持私有桶，持久化目标和对象 key，在读取时重新签名。[签名回退](/Users/macstudio/WorkBuddy/apiduo/service/artifact_storage_resolver.go:456) · [默认 15 分钟](/Users/macstudio/WorkBuddy/apiduo/pkg/blobstore/blobstore.go:26) · [写回任务](/Users/macstudio/WorkBuddy/apiduo/service/apiduo_image_task_artifact.go:104) · [GET 直接读链接](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_image_async.go:88) · [MPS 的 24 小时签名](/Users/macstudio/WorkBuddy/apiduo/relay/channel/asyncdriver/mps/driver.go:248) |
| **高** | **终态转存仍会拖过同步桥的 `max_wait_seconds`。** 查询在截止前拿到成功后，`PollTaskOnce` 在同一调用栈上同步结算，再用 `WithoutCancel` 派生的上下文执行转存。即使只剩几毫秒，慢存储仍可再消耗一轮 10 秒预算，客户端断开也不会释放正在等待的槽位。建议保留终态结算的取消豁免，将可选转存移出桥的等待栈，用现有四槽限流、独立超时和任务快照执行。已知成功时桥可以交付原链，后续 GET 可以取得转存地址。回归用例应分别控制“终态已返回”和“存储仍阻塞”。[桥同步等待](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:181) · [槽位释放点](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:42) · [终态结算和转存](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:893) · [转存超时](/Users/macstudio/WorkBuddy/apiduo/service/apiduo_image_task_artifact.go:87) |
| **中** | **“非 8001 即可执行图片步骤”与实际 adaptor 能力有反例。** 两个判据彼此一致，但 Ali 渠道的 `ConvertImageRequest` 无条件返回错误，其图片能力经任务插件提供；内部步骤直接调用同步 adaptor。高优先级 Ali 与低优先级可用渠道同组同模型时，基座出图后仍会选中必败候选。建议让保存和运行共用一个能力判定，至少排除已知只能通过其他入口完成图片调用的渠道，并用该混池覆盖两种选路路径。[能力判据](/Users/macstudio/WorkBuddy/apiduo/model/channel_constraint.go:275) · [步骤实际调用](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:139) · [Ali 明确拒绝](/Users/macstudio/WorkBuddy/apiduo/relay/channel/ali/adaptor.go:155) |
| **中** | **编辑渠道时，保存校验可能选中该渠道即将删除的旧能力。** 例如渠道原来只在 `vip` 提供步骤模型，编辑时将渠道移至 `default`，步骤仍显式指定 `vip`。新配置会进入外部查询分支，但数据库和缓存此时仍有同一 ID 的旧 `vip` 候选，校验可以通过。保存并更新能力后，步骤就无渠道可选。建议编辑时在外部候选查询中加入现有的 `FilterExcludeChannels` 排除自身 ID，仅用待保存配置判断自身贡献。另一个边界是 `default, vip`：校验会裁掉空格，能力表和缓存按原始分段建键。应在保存前统一规范化，或拒绝这种输入。[保存校验](/Users/macstudio/WorkBuddy/apiduo/controller/channel_image_enhance.go:45) · [查询未排除自身](/Users/macstudio/WorkBuddy/apiduo/controller/channel_image_enhance.go:61) · [更新入口时序](/Users/macstudio/WorkBuddy/apiduo/controller/channel.go:1285) · [能力表建键](/Users/macstudio/WorkBuddy/apiduo/model/ability.go:299) · [缓存建键](/Users/macstudio/WorkBuddy/apiduo/model/channel_cache.go:65) |
| **中** | **数据库候选详情查询失败时，新能力过滤会被跳过。** `filterAbilitiesByConstraints` 只对带 key 的插件身份过滤关闭候选集；其他过滤遇到 `Find(&channels)` 错误都会返回原始 abilities。只要随后单行查询成功，不兼容的高优先级渠道仍可能胜出，然后在运行期被拒绝。建议在要求步骤能力时向上传递查询错误，至少不要返回未经校验的候选。[失败回退](/Users/macstudio/WorkBuddy/apiduo/model/ability.go:193) · [随后单行查询](/Users/macstudio/WorkBuddy/apiduo/model/ability.go:171) · [运行期拒绝点](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:79) |
| **中** | **同步桥可能一次也不查询，并用旧状态回 202。** `max_wait_seconds=1` 合法，默认轮询间隔为 2 秒。首个 timer 会吃完整个预算，随后直接 `break`，既没有上游查询，也跳过了本轮数据库重读。即使后台已经把任务推进终态，桥仍会把提交时的快照渲染为 `in_progress`。建议首查使用剩余预算立即执行，间隔用于后续两次查询之间；到期不再发上游请求，同时给最终状态读取设置明确的时间边界。[先睡眠再退出](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:159) · [被跳过的重读](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:191) · [合法配置范围](/Users/macstudio/WorkBuddy/apiduo/relaykit/dto/advanced_async.go:489) · [默认间隔](/Users/macstudio/WorkBuddy/apiduo/relaykit/dto/advanced_async.go:213) |
| **中** | **异步转存会把 HTTP 200 的错误页当 PNG 永久交付。** 下载侧接受任意非空 2xx 正文。图片任务遇到无法识别的字节和 `text/html` 等明确的非图片类型时，`ArtifactKindImage` 仍将其标成 `image/png`，随后 CAS 覆盖原链。一次临时 CDN 错误页就能变成持久的坏图。建议对明确的非图片响应放弃转存，保留原链；用 `200 text/html` 验证无上传、无 URL 替换，并保留“PNG 字节误标 JPEG”的既有正确行为。[下载接受条件](/Users/macstudio/WorkBuddy/apiduo/service/artifact_response_rewrite.go:338) · [强制标成 PNG](/Users/macstudio/WorkBuddy/apiduo/service/artifact_response_rewrite.go:712) · [上传与替换](/Users/macstudio/WorkBuddy/apiduo/service/apiduo_image_task_artifact.go:93) |
| **中** | **本地重放的 `response_format` 判定与同步渠道的真实报文不一致。** 配置为 `image_protocol.upstream=ark` 时，本地重放跳过归一；同步 ARK 路径会把缺省格式归一为 `url` 并序列化进报文。反过来，SiliconFlow 会被本地默认分支加上 `response_format`，其同步图片 DTO 没有该字段。建议按实际图片协议决定是否补字段，覆盖 ARK、OpenAI 和原生 DTO 各一例，并对旧快照使用同一规则。[本地判定](/Users/macstudio/WorkBuddy/apiduo/service/apiduo_local_image_async.go:804) · [同步归一](/Users/macstudio/WorkBuddy/apiduo/relay/channel/advancedcustom/apiduo_image_canonical.go:219) · [ARK 编码](/Users/macstudio/WorkBuddy/apiduo/relay/channel/advancedcustom/apiduo_image_script.go:104) · [SiliconFlow 图片 DTO](/Users/macstudio/WorkBuddy/apiduo/relay/channel/siliconflow/dto.go:19) |
| **中** | **异步转存不遵守已配置的单对象大小上限。** 下载只受固定 64 MiB 上限约束；目标携带的 `MaxObjectBytes` 在 `Put` 前没有比较。管理员若将上限设为 1 MiB，一张 2 MiB 的图仍会上传。建议在共享写入点执行配置上限，下载已知上限时也按较小值限读；超过上限保留原链，不应触发目标冷却。[配置语义](/Users/macstudio/WorkBuddy/apiduo/setting/system_setting/artifact_storage.go:84) · [固定下载上限](/Users/macstudio/WorkBuddy/apiduo/service/artifact_response_rewrite.go:341) · [目标写入](/Users/macstudio/WorkBuddy/apiduo/service/artifact_storage_resolver.go:418) |
| **低** | **同步桥的轮询错误日志永远不会打印。** `cancelPoll()` 执行后，`pollCtx.Err()` 必定非空。因此渠道加载失败、adaptor 未装配等真实错误也被静默。建议在 `cancelPoll()` 前保存 `pollCtx.Err()`，再决定是否记录 `pollErr`。[错误判断](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:180) |

### A–F 复核结果

- **A · 过滤顺序。** `FilterImageStepSupport` 与 `ImageStepChannelSupport` 对 nil、非 8001、8001 配置缺失或驱动名只有空白的判断一致。新项没有调整旧过滤器的相对顺序；同时指定多个过滤器时，最先清空候选集的原因可能变为步骤能力。缓存对原名和归一名均先过滤后选优先级，数据库成功路径同样如此。上表列出了实际 adaptor 能力与数据库错误回退两个例外。[过滤顺序](/Users/macstudio/WorkBuddy/apiduo/model/channel_constraint.go:17) · [缓存](/Users/macstudio/WorkBuddy/apiduo/model/channel_cache.go:138) · [数据库](/Users/macstudio/WorkBuddy/apiduo/model/ability.go:119) · [运行期判据](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:203)
- **B · 自身模型与分组。** 对规范化的组名，`slices.Contains` 按完整字符串精确匹配。自身同时属于 `default,vip` 时，步骤显式指向 `vip` 可以命中；自身是无驱动 8001 时仍会报错，没有放行漏洞。反方向有一处限制：自身不支持就立即拒绝，即使该组还存在可执行的同名渠道。按文档“目标组存在合格候选”的口径，建议自身不合格时继续查询其他渠道，与编辑时排除旧自身一起修。[自身分支](/Users/macstudio/WorkBuddy/apiduo/controller/channel_image_enhance.go:45) · [分组处理](/Users/macstudio/WorkBuddy/apiduo/controller/channel_image_enhance.go:84)
- **C · BodyStorage 清理。** 此项可以保留。创建内部 Gin 上下文后立即注册清理，后续转换、请求、读取、解析和错误返回均受覆盖。正常返回的顺序是先关闭响应体，再清理 BodyStorage，最后取消子上下文；响应体的限长读取及结果解析在清理前完成。8001 分支在创建 Gin 上下文之前返回，直接用驱动和字节负载，没有同类 BodyStorage 泄漏。[分支与 defer](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:88) · [响应读取](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:156) · [清理实现](/Users/macstudio/WorkBuddy/apiduo/common/gin.go:110) · [驱动分支](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_async.go:35)
- **D · 取消与结算。** 8001 自定义查询和内置驱动查询都实际携带 `ctx`。请求或读响应体被取消时，`recordPollFailure` 在增加计数前返回。**推荐保留旧状态，允许后台重复查询**：本次取消没有提供上游终态证据，重复的是查询，不会重提生成任务。普通单条终态的 10 秒转存继承 `WithoutCancel`；批量的 12 秒仍继承批量调用方，但同步桥的 `PollTaskOnce` 直接走单条路径。另核对了 404/410 等 `failTaskFromPoll` 分支，它仍传原 ctx，不过当前资金与令牌退款模型调用不使用该 ctx，不能据此断言已发生漏退。真正确认的问题是桥仍同步等待收尾。[两类 HTTP 查询](/Users/macstudio/WorkBuddy/apiduo/relay/channel/advancedcustomasync/adaptor.go:560) · [驱动查询](/Users/macstudio/WorkBuddy/apiduo/relay/channel/advancedcustomasync/builtin_upstream.go:148) · [取消检查](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:1071) · [单条入口](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:657) · [批量预算](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:508) · [失败收尾](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:1137) · [退款实现](/Users/macstudio/WorkBuddy/apiduo/service/task_billing.go:300)
- **E · 三库 SQL 与竞态。** 静态看，`private_data` 声明为 `json`；SQLite 用 JSON1，MySQL 对提取出的 URL 作二进制比较，PostgreSQL 经 `jsonb_set` 后转回 `json`。`UpdateColumn` 跳过更新钩子和自动 `updated_at`，符合仅替换交付字段的写法。函数排除了 `from == to`，所以匹配行确实会改变 URL，MySQL 的 changed-rows 差异不会把成功误判为失败。就桥与正常后台 poller 竞争同一非终态快照而言，终态 CAS 先决定赢家，输家跳过结算和转存；URL CAS 再校验旧 URL。**这条竞争路径没有发现整行回滚或重复结算缺陷。** 新增测试只连接 SQLite；合并前仍需真实 MySQL、PostgreSQL、SQLite 的命中、旧值不匹配和并发双写验证。[模型列](/Users/macstudio/WorkBuddy/apiduo/model/task.go:85) · [三种 SQL 与更新条件](/Users/macstudio/WorkBuddy/apiduo/model/apiduo_task_result_url.go:84) · [状态 CAS](/Users/macstudio/WorkBuddy/apiduo/model/task.go:692) · [赢家判断](/Users/macstudio/WorkBuddy/apiduo/service/task_polling.go:869) · [测试数据库](/Users/macstudio/WorkBuddy/apiduo/model/apiduo_task_result_url_test.go:82)
- **F · 既有契约。** `FetchTask` 保留原签名，通过 `Background()` 调用新方法，旧 adaptor 仍可使用。`ImageStepChannelSupport` 原错误文案保留；全部候选被提前过滤时，运行期进入“该组没有可用步骤渠道”分支，这是可观察的诊断变化。桥对非终态仍回 **202 + 原任务号 + `Retry-After`**，上表指出的是判断时机问题。`ImageHelper` 仍先检查上游状态，再运行通用改写，最后调用 `DoResponse`；图片协议渠道仍由 adaptor 自己处理最终载体。抽屉的默认 `Close`、定价页传入的翻译和七份语言资源均已核对，没有发现回归。[旧查询入口](/Users/macstudio/WorkBuddy/apiduo/relay/channel/advancedcustomasync/adaptor.go:521) · [步骤无候选分支](/Users/macstudio/WorkBuddy/apiduo/relay/image_step_runner.go:73) · [202 响应](/Users/macstudio/WorkBuddy/apiduo/controller/apiduo_sync_bridge.go:237) · [图片响应顺序](/Users/macstudio/WorkBuddy/apiduo/relay/image_handler.go:264) · [抽屉按钮](/Users/macstudio/WorkBuddy/apiduo/web/src/components/ui/sheet.tsx:113) · [定价页调用](/Users/macstudio/WorkBuddy/apiduo/web/src/features/pricing/components/model-details.tsx:1764)

### 修复状态（实施记录）

2026-12-10，基线 `21f3ad1a7`。第 9 项在实施前核对时触发了任务约定的契约冲突停手条件。表中列出待修位置，本轮只追加这份记录。

| 项目 | 状态 | 原因 | 涉及文件 |
|---|---|---|---|
| 1. SSRF 拨号绑定 | 未修 | 契约核对后停止实施，阻塞缺陷仍在 | `service/artifact_response_rewrite.go` |
| 2. 私有桶链接 | 未修 | 同上 | `service/apiduo_image_task_artifact.go`、`service/artifact_storage_resolver.go` |
| 3. 终态异步转存 | 未修 | 同上 | `service/task_polling.go` |
| 4. 步骤能力判据 | 未修 | 同上 | `model/channel_constraint.go`、`controller/channel_image_enhance.go` |
| 5. 编辑渠道保存校验 | 未修 | 同上 | `controller/channel_image_enhance.go` |
| 6. 候选详情查询错误 | 未修 | 同上 | `model/ability.go` |
| 7. 同步桥首查、最终重读及错误日志 | 未修 | 同上 | `controller/apiduo_sync_bridge.go` |
| 8. 非图片错误页 | 未修 | 同上 | `service/artifact_response_rewrite.go` |
| 9. 本地重放格式 | 未修 | 同步图片协议 `upstream=ark` 在客户端省略格式时发送 `"response_format":"url"`。任务同时要求本地重放与同步报文一致、ARK 协议不补该字段，两项验收对同一输入要求不同输出 | `service/apiduo_local_image_async.go`，同步依据见 `relay/channel/advancedcustom/apiduo_image_{adaptor,canonical,script}.go` |
| 10. 单对象大小上限 | 未修 | 契约核对后停止实施 | `service/artifact_storage_resolver.go`、`service/apiduo_image_task_artifact.go` |

### 第三轮（续跑）

2026-12-10，基线 `21f3ad1a7`，第 9 项按约定未列入本轮。Codex 在实施到第 7 项后撞上 ChatGPT usage limit
（`exit=1`，`final.md` 为空，提示「try again at 10:10 AM」），未产出最终自述。以下状态为**根据工作区实际改动
逐条复核**的结论，不是 Codex 的自我报告。

| 项目 | 状态 | 实测依据 | 涉及文件 |
|---|---|---|---|
| 1. SSRF 拨号绑定 | 已修 | `artifactFetchClient` 改由 `newArtifactFetchClient` 构造，直连与代理两路都经 `protectedFetchDialer`（解析后按校验通过的 IP 拨号，`ApplyIPFilterForDomain=true`）；`CheckRedirect` 逐跳校验、超时与 `artifactFetchURLValidator` 接缝保留。测试钉死 dial 目标为 `8.8.8.8:80`，重定向进私网被拒，代理 CONNECT 目标同受校验 | `service/artifact_response_rewrite.go` |
| 2. 私有桶链接 | 已修 | `StoredArtifact.Expiring` 在 `PublicBaseURL==""` 时置位；`PersistImageTaskResultURL` 遇 `Expiring` 放弃替换、保留原链、只记一条不含 URL 的 LogWarn。测试断言无 `PublicBaseURL` 时 CAS 未被调用 | `service/apiduo_image_task_artifact.go`、`service/artifact_storage_resolver.go` |
| 3. 终态转存不占桥等待栈 | 已修 | `finalizeTerminalTask` 仍用 `context.WithoutCancel`；转存改为 `go PersistImageTaskResultURL(context.Background(), &snapshot)`，传值拷贝、不引用 gin ctx。测试分两段：存储阻塞时 `PollTaskOnce` 不超预算返回，放行后 GET 能看到转存地址 | `service/task_polling.go` |
| 4. 步骤能力判据 | 已修（有偏差） | `imageStepCapableChannel` 改为 switch，排除 Ali/61/50/52/36/54/55 这类经任务插件出图的渠道。偏差：未收敛成「保存与运行共用」的单一函数，运行期 `ImageStepChannelSupport` 未接入同一判据，只共享了 `channelMatchesFilter` 的类型排除 | `model/channel_constraint.go` |
| 5. 编辑渠道保存校验 | 已修 | 外部候选查询带 `FilterExcludeChannels{ExcludeChannelIDs:[channel.Id]}`，自身贡献只用待保存配置判定；`TrimSpace` 规范化分组并写回 `channel.Group`。测试覆盖移组与带空格分组 | `controller/channel_image_enhance.go` |
| 6. 候选详情查询错误 | 已修 | `filterAbilitiesByConstraints` 返回 error；`FilterImageStepSupport` 下 `Find(&channels)` 出错向上传播，其余过滤保持 fail open。测试断言返回 `ErrorIs` 而非候选 | `model/ability.go` |
| 7. 桥首查、最终重读及错误日志 | 已修 | 首次查询立即执行，`interval` 只用于后续两次之间；预算耗尽后不再发上游请求，但做一次 250ms 限界的数据库重读再渲染；`cancelPoll()` 前保存 `pollCtx.Err()`。测试断言 `max_wait_seconds=1` 至少查 1 次且后台终态时回 200 | `controller/apiduo_sync_bridge.go` |
| 8. 非图片错误页 | 已修 | 新增 `isImageTaskArtifact`：`text/html`、`application/json` 等明确非图片类型且 sniff 非图片时放弃转存；`image/*`、通用二进制与嗅探为图片的字节仍按图片处理，`PNG 字节标 JPEG` 行为不变。测试断言 `200 text/html` 无上传、无替换 | `service/artifact_response_rewrite.go`、`service/apiduo_image_task_artifact.go` |
| 9. 本地重放格式 | 本轮未做 | 按约定剔除，验收口径仍待先定 | — |
| 10. 单对象大小上限 | 部分修 | `persistToTargets` 在 `Put` 前比较 `MaxObjectBytes`，超限跳过且不打冷却，测试通过。遗留：未在下载侧按较小上限限读，`ContentLength` 仍受固定 64 MiB 限制 | `service/artifact_storage_resolver.go` |

复核实测（本地 SQLite）：`gofmt -l` 无输出；`go build ./...` 通过；`go vet ./controller/... ./model/... ./service/...`
通过；`go test ./service/ ./controller/` 全绿；`go test ./model/` 仅 `TestPlazaSceneConditionMatches/released_recently`
失败，为既有缺陷（用例用本地日期、`time.Parse` 按 UTC 解析，GMT+8 凌晨必然差一天），与本次改动无关，已用同源快照
worktree 复现。`go.mod` / `go.sum` 与 `web/` 零变化。

遗留判断：第 4 项的 6 个渠道类型列入排除表属于对上游能力的硬编码假设，与仓库「不按厂商写分支」的口径存在张力，
但该假设目前有实测依据（这些渠道的图片能力经任务插件提供），且不改动公共 API，保留。

### 第三轮补充（人工收尾，2026-12-10 09:3x）

Codex 额度耗尽后由人工接手，只补前一轮的两处遗留，不重做已修条目。

| 项目 | 变化 | 实测依据 | 涉及文件 |
|---|---|---|---|
| 4. 步骤能力判据 | 已修（偏差消除） | `relay.ImageStepChannelSupport` 改为直接调用 `model.ChannelSatisfiesFilters(FilterImageStepSupport)`，保存期、选路、运行期三处同一判据；8001 的缺驱动说明保留在前面，避免覆盖更具体的原因。新增 `TestImageStepChannelSupportMatchesRouteFilter` 断言 7 个受排除类型上「选路判据」与「运行期判据」结论一致 | `relay/image_step_runner.go`、`relay/image_step_runner_test.go` |
| 10. 单对象大小上限 | 已修（遗留消除） | 转存下载前按链上目标最小的 `MaxObjectBytes` 取限读上限；`Content-Length` 已超限则直接放弃，否则以 `MaxBytesReader` 限读。新增 `TestPersistImageTaskResultURLStopsReadingPastMaxObjectBytes`，并在撤销限读的变异下确认该用例失败（3.01s 超时），正式实现通过 | `service/apiduo_image_task_artifact.go`、`service/artifact_response_rewrite.go`、`service/apiduo_image_task_artifact_test.go` |

同时把下载与读体抽成 `artifactFetchResponse` / `readArtifactResponse`，`FetchArtifactBytesWith` 与任务转存共用同一份
校验与限读逻辑，避免两套口径。

复核实测（本地 SQLite）：`gofmt -l` 对改动文件无输出；`go build ./...` 通过；`go vet ./service/ ./relay/ ./controller/ ./model/`
通过；`go test ./service/ ./relay/ ./controller/ ./model/` 全绿（`model` 的 `released_recently` 用例在 UTC 跨日后自然通过，
进一步印证其失败源于本地日期与 UTC 解析的时差，而非代码）。`go.mod` / `go.sum` 与 `web/` 仍为零变化。

### 第四轮（对抗审查后的修正，2026-12-10 10:1x）

Codex 额度在 10:10 短暂恢复（探活成功），随后在约 2 分钟内再次耗尽（`exit=1`，`final.md` 为空，提示
「try again at 3:51 PM」），审查报告未产出。以下由人工完成对抗审查，并对两处真实隐患做了修正。

| 修正项 | 结论 | 理由与实测 |
|---|---|---|
| 步骤选路后的复检 | 已移除，改由选路内降级 | 选路与复检用的是同一判据（`FilterImageStepSupport`），缓存与数据库两条路径都是先过滤再按优先级抽样。复检只会把「同一判据判为不可执行」变成一次硬失败，而正确行为是继续用组内其余合格渠道 —— 选路本身已经如此。移除后 `relay` 包测试全绿 |
| 转存协程的 task 快照 | 改为显式字段快照 | `snapshot := *task` 对 `PrivateData` 里的 `Execution` / `BillingContext`（含 `OtherRatios map`）/ `RequestPlugins` 是浅拷贝，而主函数在派发协程后仍会写 `task` 字段，构成对共享结构的并发访问。JSON 往返不可用：`PrivateData` 带 `json:"-"`，会把 `ResultURL` 丢掉（实测该路径导致 `TestPollTaskOnceReturnsWhileImageStorageIsBlocked` 失败）。现只抄转存真正读的 5 个标量字段 + 2 个私有字段 |

对抗审查中**判定不成立**的两条：`artifactFetchTransport.RoundTrip` 的 SOCKS 分支不是自引用
（`transport.DialContext` 先被设成 SOCKS 拨号器，再被包进 `protectedFetchDialer`，顺序正确）；
`snapshot` 的浅拷贝在现有用例下 `-race` 亦不报，说明是潜伏问题而非线上已发生。

同时记录一条**既有**竞态（非本次引入）：`TestUpdateVideoTasks*DoesNotBlockOtherChannels` 在 `-race` 下报
`logger.logHelper` 全局状态竞争，已在同源快照 worktree 上复现于 `21f3ad1a7` 原始代码，与本次改动无关。

复核实测：`gofmt -l` 对改动文件无输出；`go build ./...` 通过；`go vet`（四包）通过；
`go test ./service/ ./relay/ ./controller/ ./model/` 全绿；`go test ./service/ -race -run 'TestPersistImageTaskResultURL|TestPollTaskOnce'`
无竞态报告。

### 第五轮（Codex 复核失败、修复一个 TOCTOU，2026-12-10 16:1x）

额度恢复后（探活成功），把审查范围收窄到两处人工改动，Codex 在 1 分 33 秒内跑完（`exit=0`，5.9 KB 报告）。
结论：A1/A2/B1/B2 四项**无缺陷**，B3 为「有条件成立」且现有条件 CAS 已覆盖，A3 **成立**。

| 项目 | 结论 | 依据与修法 |
|---|---|---|
| A3（新）步骤选路的 TOCTOU | 成立，已修 | `filterAbilitiesByConstraints` 用一批渠道做判据，返回后 `GetChannel` 又按 ID `DB.First` 复读整行；两次读之间若有人清空 `advanced_async.upstream`，交付的就是未通过判据的新配置。后果不是 panic（`runTaskChannelImageStep` 首行即拒绝），而是本可降级的步骤变成硬失败。改为 `filterAbilitiesByConstraints` 一并返回过滤时的渠道快照，`FilterImageStepSupport` 下直接用快照收尾、不再复读 |

新增 `TestImageStepSelectionUsesFilteredSnapshot`：在过滤与收尾之间清空 `upstream`，断言交付的是通过判据的那一份。
已做变异验证 —— 去掉快照分支后该用例失败。

Codex 同时确认的事实（不改动）：B1 快照覆盖了 `PersistImageTaskResultURL` 读取的全部七个字段，`GetUpstreamTaskID()`
只在上游轮询阶段调用；B2 存储链只依赖 `ChannelId`，不读 `Group`/`UserId`/`Platform`。

复核实测：`gofmt -l` 对改动文件无输出；`go build ./...` 通过；`go vet`（四包）通过；
`go test ./model/ ./service/ ./relay/ ./controller/` 全绿。

### 附：既有竞态清理（2026-12-10 16:2x）

第四轮记录的那条 `-race` 报告由两个独立缺陷叠加而成，均已修复，不属本轮 10 条清单：

| 位置 | 问题 | 修法 |
|---|---|---|
| `logger/logger.go:114` | `logCount++` 与 `setupLogWorking` 是跨 goroutine 的普通变量，多个轮询 worker 并发写日志即触发数据竞争；触发轮转时还可能重复进入 `SetupLogger` | 改为 `atomic.Int64` / `atomic.Bool`，轮转门用 `CompareAndSwap(false, true)` 保证只进一次 |
| `service/task_polling_test.go` | 测试把 `*model.Task` 指针交给 `UpdateVideoTasks`，worker 会回写这些对象的字段，测试又在 `Eventually` 里现调 `GetUpstreamTaskID()` 并发读同一块内存 | 断言前先取出 ID，轮询期间不再触碰被测指针 |

实测：`go test ./service/ ./relay/ ./model/ ./controller/ -race` 与不带 `-race` 的常规回归均全绿。

明确**不做**的一项：第 4 项那 7 个渠道类型的排除表暂不改为 adaptor 能力接口。理由是该改动要新增一条跨 adaptor 的能力声明，
触及 `relay/channel/*` 全部适配器，风险与收益不成比例；当前判据有实测依据且三处一致，等真的有同步图片渠道被误伤再动。

### 第六轮（重构必要性审查，2026-12-10 16:3x）

Codex 探活成功后，以「只问紧急且必要的重构、最多 3 条、≤3 个文件」为约束审查了这 18 个文件，
1 分 21 秒跑完（`exit=0`）。结论：**只有 1 处达到门槛**，其余两处明确不建议改。

| 项目 | 紧急度 | 结论 |
|---|---|---|
| 转存失败后的第二次 GET | P2，已修 | 删除 `artifactFetchResponse` 失败后回退到 `FetchArtifactBytes` 的分支。回退虽用同一客户端，但只按固定 64 MiB 限读，绕过了按目标 `MaxObjectBytes` 算出的 ceiling；同一 URL 还会被请求两次，白白占掉转存槽位。现在一次请求定结果，失败即保留原链 |
| 转存协程用 `context.Background()` | 不建议改 | 正常轮询只取未终态任务，终态 CAS 保证只有赢家派发一次。关机确实可能打断 URL 回写，但此时成功状态、结算与原链都已落定；`gopool.Go` 挂在批内 WaitGroup 上，换用它也不会让进程退出时等待转存 |
| `filterAbilitiesByConstraints` 返回 `map` | 不建议改 | 包内函数，两处调用都在 `GetChannel`，返回快照是为保证「选中的就是通过过滤的那份配置」。错误分支的重复判据目前与主判据一致，未达门槛 |

新增 `TestPersistImageTaskResultURLDoesNotRetryAfterFetchFailure`：上游返回 503 时断言只请求一次、不写存储、保留原链。
已做变异验证 —— 恢复回退分支后该用例失败。

实测：`go build ./...` 通过；`go vet` 通过；`go test ./service/ ./relay/ ./model/ ./controller/` 全绿；
`go test ./service/ -race` 全绿。
