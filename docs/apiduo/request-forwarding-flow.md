# 请求转发流程（apiduo 分支）

> 生成于 2026-12-07。来源：本地 Codex 只读梳理 + 人工逐条核对。行号以 `main` 分支 HEAD `838876a` 为准，
> 上游合并后可能漂移，引用位置以函数名为锚。
>
> 只写实际读到并核对过的位置；未核实的判断在文中标注「待复核」。

## 一、总览

```
客户端
  │
  ├─ POST /v1/...            router/relay-router.go:96   /v1 分组
  │                          ├─ RouteTag("relay")        :97
  │                          ├─ SystemPerformanceCheck   :98
  │                          ├─ TokenAuth                :99
  │                          ├─ ModelRequestRateLimit    :104
  │                          └─ Distribute               :117
  │
  ├─ POST /v1/images/generations
  │                          由 SetTaskPluginProtocolRouter 注册
  │                          RouteTag → SystemPerformanceCheck → TokenAuth
  │                          → ModelRequestRateLimit → RouteTaskPluginEndpoint
  │                          → PrepareTaskPluginEndpoint → Distribute
  │                          → RelayTaskPluginEndpoint（未认领则回落 Relay）
  │
  └─ POST /async/v1/images/generations
                            NoRoute 下的 ApiduoAsyncIncomingDispatcher 识别
                            → 重入静态 /v1/images/generations/async
                            → 任务管线（RelayTask）

controller.Relay                     controller/relay.go:78
  ├─ requestplugin.Ingress           请求插件计划，可改写已存储的 body
  ├─ GetAndValidateRequest           按 RelayFormat 解析 DTO
  ├─ GenRelayInfo                    建立本次请求的上下文（渠道、定价、trace）
  ├─ PrepareRequestBilling           估算 → 定价 → 预扣      relay/request_billing.go:21
  ├─ for retry <= RetryTimes
  │    ├─ getChannel                 首次取 Distribute 结果，重试重新选路  controller/relay.go:405
  │    ├─ 协议 handler               relayHandler / ClaudeHelper / geminiRelayHandler / WssHelper
  │    ├─ 成功 → return（handler 内已做完后结算）
  │    └─ 失败 → DecideRelayRetry → processChannelError → 下一轮
  └─ defer RefundFailedRequestBilling  最终失败退款          relay/request_billing.go:58
```

## 二、同步请求逐环

### 1. HTTP 入口

- 引擎在 `main.go:239` 创建，公共栈是 `PanicRecover → RequestId → Version → I18n → 访问日志`
  （`middleware.SetUpLogger`，`main.go:250`）。
- `/api` 管理路由由 `SetApiRouter` 单独注册，用自己的 `RouteTag("api") → Gzip → AccessTokenAudit
  → BodyStorageCleanup → GlobalAPIRateLimit`，子组再按需加 `UserAuth` / `AdminAuth` / `RootAuth`。
- `/v1` 转发路由由 `SetRelayRouter`（`router/relay-router.go:15`）注册。它在引擎层追加
  `CORS → DecompressRequestMiddleware → BodyStorageCleanup → StatsMiddleware`，之后注册的路由继承。
  注意 `StatsMiddleware` 只维护活跃连接计数（`middleware/stats.go:17`），不是访问日志。
- 同一条 `/v1` 下不同协议共用同一套入口中间件，差异只在最后的 `RelayFormat` 常量。

### 2. 中间件

| 中间件 | 位置 | 职责 |
|---|---|---|
| `DecompressRequestMiddleware` | `middleware/gzip.go:26` | 解 gzip/br/zstd 并对解压后体积设上限 |
| `TokenAuth` | `middleware/auth.go:580` | 归一化凭证，校验令牌状态/有效期/限额、IP、用户状态、分组权限，写入身份与分组上下文 |
| `ModelRequestRateLimit` | `middleware/model-rate-limit.go:173` | 按用户（或用户+分组）计数，Redis 或内存，区分总请求数与成功请求数 |
| `Distribute` | `middleware/distributor.go:59` | 解析模型、应用约束、选渠道，把结果写进上下文 |
| `StatsMiddleware` | `middleware/stats.go:17` | 进出各 +1/-1 活跃连接 |

额度检查不在认证中间件里做：`TokenAuth` 只确认令牌可用，真正的金额预扣在 `PrepareRequestBilling`
（见第 5 节）。

### 3. 选路

`Distribute` → `service.SelectChannelForRequest`（`service/channel_select.go:303`）：

1. **约束收集**：`service.GetChannelConstraints`（`service/channel_select.go:19`）汇集路径过滤
   （`FilterRequestPath`）、插件身份、排除渠道等条件。
2. **模型名归一**：令牌配置了模型映射时，先把客户名换成目录名；未命中且不允许透传直接 400。
   这一步必须在白名单、选路、计价之前完成 —— 后面每一环都只认目录名。
3. **首选与亲和**：有 pin 直接落 pin；首次选择可复用符合约束的亲和渠道；其余走
   `CacheGetRandomSatisfiedChannel`（`service/channel_select.go:119`）。
4. **候选集**：DB 路径查 `abilities`（组 + 模型 + 启用），内存路径用渠道缓存的组/模型索引；
   两条路径都先过 `model.ChannelSatisfiesFilters`（`model/channel_constraint.go`）。
5. **档位与权重**：按优先级降序取当前重试档，同档内按权重抽。
6. **落地**：`SetupContextForSelectedChannel` 装载渠道配置、可用 key、渠道 `ModelMapping`；
   协议 handler 再用 `ModelMappedHelper`（`relay/helper/model_mapped.go:12`）把目录名解析成
   上游模型名。

### 4. 尝试循环与 adaptor 分发

`controller/relay.go:273` 的循环每轮做四件事：

```go
relayInfo.RetryIndex = retryParam.GetRetry()
channel, channelErr := getChannel(c, relayInfo, retryParam)
// ... 恢复 body storage，重新装配请求体
newAPIError = relayHandler(c, relayInfo)   // 或 ClaudeHelper / geminiRelayHandler
```

- `getChannel`（`controller/relay.go:405`）：首轮直接取 `Distribute` 写下的 `channel_id`；
  后续轮调用 `CacheGetRandomSatisfiedChannel` 重新选路，并重设分组倍率。
- `relayHandler`（`controller/relay.go:41`）按 `RelayMode` 分派到
  `ImageHelper` / `TextHelper` / `ClaudeHelper` 等；`RelayFormat` 决定协议信封。
- handler 内 `InitChannelMeta → ChannelType2APIType → GetAdaptor`（`relay/relay_adaptor.go:54`）
  决定厂商实现：`1` → `openai.Adaptor`，`14` → `claude.Adaptor`，`8001` →
  `advancedcustomasync.Adaptor`（任务侧，见 `relay/relay_adaptor.go:194`）。
- 重试判定 `service.DecideRelayRetry`（`service/relay_error.go:20`）看严格亲和、pin、错误类型、
  状态码和剩余预算；`use_channel` 只是尝试记录，**不是**排除表。真正按 ID 排除的
  `FilterExcludeChannels` 在当前生产代码里只用于本地异步图片 worker 换渠道
  （`service/apiduo_local_image_async.go:646`）。

### 5. 上游构造与预扣

- `relaykit/` 是独立模块，只放 DTO、协议类型与转换（如 Claude/OpenAI 请求与 usage 互转）。
- `relay/channel/<厂商>/` 负责按渠道配置拼 URL、鉴权头、协议字段；
  `DoApiRequest`（`relay/channel/api_request.go:383`）依次设置 URL、请求头、渠道头覆盖、签名，
  再由 `doRequest`（`:544`）选 HTTP 客户端发出。
- 预扣在进入尝试循环**之前**完成：`PrepareRequestBilling` → `EstimateRequestToken` →
  `ModelPriceHelper` → `PreConsumeBilling`；免费模型跳过（`relay/request_billing.go:21`）。
  预扣结果保存在 `BillingSession`（`service/billing_session.go:389`），渠道重试沿用同一份会话与
  定价快照，不会重复扣。
- 图片类 handler 拿到实际出站张数后，会在发送前调整预留（`service.PrepareImageBillingForRequest`，
  `relay/image_handler.go:237`）。

### 6. 响应与结算

- handler 先按请求流标记与上游 `Content-Type` 判定 `IsStream`（`relay/compatible_handler.go:178`），
  再调 adaptor 的 `DoResponse`。
- 流式：`StreamScannerHandler` 读 SSE、逐事件解析并写回；非流式：读完整响应、解析 usage。
  OpenAI 文本缺 usage 时可按输出文本补估；Claude 有自己的 usage 归一化。
- 结算：`PostTextConsumeQuota`（`service/text_quota.go:400`）→ `SettleBilling`
  （`service/billing.go:65`）→ `BillingSession.Settle`（`service/billing_session.go:47`），
  按实际额度与预扣做差额补扣/退还，然后写消费日志。
- 无 `BillingSession` 的历史路径回退到 `PostConsumeQuota`（`service/billing.go:106`）。

### 7. 失败与错误信封

- 上游非 2xx 由 `service.RelayErrorHandler`（`service/error.go:87`）解析成 `NewAPIError`。
- 循环结束后仍有错误 → `RefundFailedRequestBilling`（`relay/request_billing.go:58`）：
  有会话走 `Refund`（`service/billing_session.go:88`，已结算的会话不会再退一次），
  另按需收违规费。
- 信封：默认 `{"error": {...}}`；Claude 写 `{"type":"error","error":{...}}`；
  已写出 SSE 的错误走 `writeRelayStreamError`；认证/分发阶段的前置拒绝走
  `abortWithOpenAiMessage`（`middleware/utils.go`）。

## 三、三条典型入口

三条都从 `main.go:239` 的引擎栈和 `router/relay-router.go:15` 的公共栈进入。

**POST /v1/chat/completions**（`router/relay-router.go:130`）

```
TokenAuth → ModelRequestRateLimit → Distribute → Relay(OpenAI)
→ GetAndValidateRequest → GenRelayInfo → PrepareRequestBilling
→ getChannel → relayHandler → TextHelper (relay/compatible_handler.go:26)
→ ModelMappedHelper → GetAdaptor → openai.Adaptor.ConvertOpenAIRequest (adaptor.go:253)
→ DoRequest (adaptor.go:750) → DoApiRequest (api_request.go:383) → doRequest (:544)
→ DoResponse (adaptor.go:762) → OaiStreamHandler (relay-openai.go:105) / OpenaiHandler (:253)
→ PostTextConsumeQuota → SettleBilling
```

**POST /v1/messages**（`router/relay-router.go:122`）

```
TokenAuth → ModelRequestRateLimit → Distribute → Relay(Claude)
→ PrepareRequestBilling → getChannel → ClaudeHelper (relay/claude_handler.go:23)
→ ModelMappedHelper → GetAdaptor
→ claude.Adaptor.ConvertClaudeRequest / GetRequestURL
→ DoApiRequest → DoResponse → ClaudeStreamHandler / ClaudeHandler
→ PostTextConsumeQuota → SettleBilling
```

**POST /v1/images/generations**

入口不是普通 `/v1` 分组，而是 `SetTaskPluginProtocolRouter` 的 `openai_image.generate`
（`router/task-plugin-protocol-router.go:37`）：

```
RouteTag → SystemPerformanceCheck → TokenAuth → ModelRequestRateLimit
→ RouteTaskPluginEndpoint (middleware/task_plugin.go:520)
→ PrepareTaskPluginEndpoint (:757) → Distribute
→ RelayTaskPluginEndpoint (controller/relay.go:568)
```

之后有三个分支：

1. **普通同步渠道**：未认领 → 回落 `Relay(OpenAIImage)` → `ImageHelper`
   （`relay/image_handler.go:49`）→ `openai.Adaptor.ConvertImageRequest`（`adaptor.go:520`）
   → `DoApiRequest` → `DoResponse` → 图片 handler → 结算。
2. **插件渠道**：`serveTaskPluginImageProtocol` → 提交任务 → 仍在运行则在本请求内
   `pollTaskPluginImageTask` → 成功后调插件 `render` 回图片。
3. **`sync_bridge` 渠道**：`ApiduoSyncBridgeServe`（`controller/apiduo_sync_bridge.go:33`）接管 →
   走 `RelayTask` 提交 → `apiduoSyncBridgeWait`（`:143`）用共享轮询状态机等待 →
   `ApiduoSyncBridgeRender` 回标准 Images 体。

## 四、任务型端点

- **视频提交/查询**：`POST /v1/video/generations` 走 `video-router.go` 的专用栈，最终
  `RelayTaskPluginEndpoint → RelayTask`。查询 `GET /v1/video/generations/:task_id` 走
  `RelayTaskFetch`，按用户和任务号读库。
- **异步图片**：`POST /async/v1/images/generations`（常量 `pkg/endpoint/async.go:43`）由 NoRoute 的
  `ApiduoAsyncIncomingDispatcher`（`router/apiduo_image_async_alias.go:88`）识别，经
  `apiduoArkReenter` 重入静态 `/v1/images/generations/async`。提交返回 `202 {task_id}`；
  带 id 的 GET 由 `ApiduoImageAsyncTaskFetch`（`controller/apiduo_image_async.go:29`）读图片任务行，
  进行中 202、终态 200。
- **提交阶段**：`RelayTask` 定价预扣 → `BuildRequestBody → DoRequest → ParseResponse` →
  `InitTask → InsertWithContext → SettleBilling → LogTaskConsumption`
  （`controller/relay.go:1026` 附近）。任务行保留网关任务号、上游任务号、渠道与计费快照。
- **轮询与终态**：系统任务 `asyncTaskPollHandler`（`controller/system_task_handlers.go:187`）每 15 秒
  跑一次，`Enabled()` 同时看 `UpdateTask` 与是否还有未完成任务。`RunTaskPollingOnce`
  （`service/task_polling.go:167`）按平台分派查询，终态用 CAS 抢状态，
  `finalizeTerminalTask`（`:835`）/ `settleTaskBillingOnComplete`（`:901`）做差额结算或退款。
- **本地图片任务**：允许本地异步时，任务行标记 `local`，提交时已记账，由 worker
  （`service/apiduo_local_image_async.go:65` 的 `RunLocalImageAsyncPass`，插入后
  `KickLocalImageAsyncWorker`）执行同步图片上游；厂商轮询会跳过这些行。
- **图像编排步骤**：`runImageStep`（`relay/image_step_runner.go:39`）在父请求内选步骤渠道，
  同步渠道直接请求，`8001` 走 `runTaskChannelImageStep`（`relay/image_step_async.go:35`）+
  `imageStepWaitForTask`（`:195`）。这条路径**没有**独立任务行、预扣和消费日志。

## 五、apiduo 定制点落位

| 定制点 | 在链路的哪一环 |
|---|---|
| `pkg/endpoint` | 选路前。`Match`（`registry.go:101`）给无 model 的工具端点提供选路名；`FileUploadModel`（`:173`）生成按用途的路由名；`LookupAsync`（`async.go`）供异步图片入口与渠道过滤使用 |
| `advanced_async` / `sync_bridge` | 入口 + 任务 adaptor + 回传。`8001` 在两处 adaptor 解析点直接映射到 `advancedcustomasync.Adaptor`（`relay/relay_adaptor.go:194`、`getTaskAdaptorForRequest`）；`sync_bridge` 在 `RelayTaskPluginEndpoint` 入口处接管同步图片请求（`controller/relay.go:574`） |
| `mcp/` | 独立入口。`mcp/router.go:24` 用 `TokenAuthReadOnly` 挂 `/mcp`，工具层按能力配置选同步图片/异步图片/视频路径，带调用方凭证再发 HTTP 请求回网关，额度由最终落到的 relay 路径结算 |
| `tokenkit/` | 预扣估算与用量补算。`EstimateRequestToken` 调 `tokenkit.Count` / `ImageTokens`；上游缺文本用量时回传侧再调一次 |
| `plugins/tasks` | 启动注册 + 选路 + 提交/查询。`plugins/embed.go` 把各目录 `plugin.js` 注册进 jsplugin 工厂；任务 adaptor 对接 `BuildRequestBody` / `ParseResponse` / `FetchTask`，宿主只管持久化与结算 |

## 六、易错点

1. **按 URL 前缀推断中间件**。`/api` 早注册，`/api/mcp` 晚注册；`/v1` 的文本、共享图片端点、
   视频各有自己的栈。确认顺序要从注册点一路读到 handler，别按前缀猜。
2. **把 `use_channel` 当重试排除表**。它只是尝试记录；同组候选按档位重选，档位用尽时仍可能选回
   同一渠道。按 ID 排除的 `FilterExcludeChannels` 只用于本地异步图片 worker。
3. **把三种图片「任务」混为一谈**。`/async` 给任务号、由客户端轮询；同步入口的插件分支与
   `sync_bridge` 在请求内提交并等待，最后回图片；编排步骤在父请求内部查询厂商但没有任务行与计费。
   三者在响应形态、持久化和结算时机上都不同。

## 七、核验记录（2026-12-07）

- 环境：本机 `sandbox-exec` 被系统禁用（`sandbox_apply: Operation not permitted`，脱离工具沙箱
  仍复现），Codex 的只读沙箱无法启动。改用 `--dangerously-bypass-approvals-and-sandbox` +
  任务书强制只读约束执行；运行前后 `git status --porcelain` 逐行一致，工作区无新增改动。
- 人工复核：`router/relay-router.go`、`middleware/distributor.go`、`controller/relay.go`、
  `relay/request_billing.go`、`service/billing.go`、`service/billing_session.go`、
  `relay/relay_adaptor.go`、`pkg/endpoint/*`、`controller/apiduo_sync_bridge.go`、
  `controller/apiduo_image_async.go`、`service/task_polling.go` 的关键函数与行号。
- 未逐行复核：`relaykit/` 内部转换细节、各厂商 adaptor 的 `DoResponse` 分支、
  `service/usage_helpr.go` 的补估算法。
