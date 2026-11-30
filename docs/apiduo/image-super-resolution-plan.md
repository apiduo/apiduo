# 图像超分 · 落地方案（MPS）

> 2026-12-01，取代同日 CI 版。配套规格 `image-super-resolution.md`（下称「规格」）。
> **上游锁定腾讯云 MPS（`mps.tencentcloudapi.com`）**，不走数据万象 CI。
> 上游事实全部来自 `bfl/bfl2openai/upscale.py` 的实测记录，不是文档推断。

## 0. 结论

路线成立：**新 `upstream: "mps"` + 模型名 `super-resolution`**，不加端点、不加 endpoint 类型、不加 MCP 工具。
**对外同步、对内异步**：客户端一次 POST 拿图，网关内部跑 `ProcessImage → 轮询 → 转存`。

但规格不能照做。**3 处 blocker 来自本仓库代码**（与上游无关，换 MPS 也不会消失），
**4 处来自 MPS 与 CI 的形状差异**（规格 §4/§5/§7/§12 需整节替换）。

## 1. 上游事实：MPS 不是 CI

规格 §12 描述的是数据万象 CI（`GET ?ci-process=AISuperResolution&magnify=2`，同步返回 `image/png`）。
MPS 是另一条产品线：

| 维度 | 规格写的（CI） | MPS 实测 | 后果 |
|---|---|---|---|
| 倍率 | 离散档位 `{2,4}`，吸附 | **`Percent` 连续 1.0–10.0** | §5 全表作废；1024→8192（8x）**可行**，用例 5 期望值要改 |
| 输入 | `detect-url`，上游自己抓公网 URL | **必须 COS**：URL 输入实测 429（`download failed: status 429`） | §4「网关不搬字节」不成立，多一次上传 |
| 报文 | GET + query + 二进制 | POST + JSON + `TaskId`，轮询 `DescribeTaskDetail` | 同步语义要自己搭壳 |
| 产物 | 二进制直接返回 | `Output.SignUrl`，**1 小时失效** | 必须转存，否则客户端拿到过期链接 |
| 签名 | COS `q-sign-algorithm` HMAC-SHA1 | **TC3-HMAC-SHA256**，只签 `content-type;host;x-tc-action` | 完全不同的实现 |

其余实测值：`Type="standard"` 13.9s / `ultra` 27.3s（standard 纹理更忠实）；4k→8k 约 50s；
提交动作 `Action=ProcessImage`，`Version=2019-06-12`。

## 2. 三处 blocker（与上游无关，来自本仓库代码）

### B1 `size` 在 canonical 层已被改写，规格 §2/§9-9 无法实现

`apiduo_image_adaptor.go:118` 先调 `canonical.normalize()`，`:127` 才调 `planImageRequestWithModel`。
`normalizeSize()`（`apiduo_image_canonical.go:335-342`）把 `size:"16:9"` **接受**并折成像素（`1376x768`）。
超分分支看到的是像素，原始比例形态已经丢失 —— `size_required` 发不出来。
`4k` 也会被折成 gemini 表 1:1 的 `4096x4096`（长边碰巧对，但语义不对）。

**处理**：超分走独立窄路径，在 `normalize()` 之前按模型名分派，用自己的 `parseSuperResolutionRequest`。
生成模型的 `size` 是「目标画布」，超分的是「目标长边」，两者归一化语义天然冲突，不能共用。

### B4 `size_applied` 在仓库里不存在，且契约文档禁止回显

全仓 grep 只有两处：`apiduo_image_response.go:120` 注释、`image-endpoint-contract.md:91`
——「上游的 `size` / `model` / `size_applied` 一律不回显」。

规格 §6 说「现有口径是 `exact|ratio_only|native|ignored`，新增一个值」——这个枚举**不存在**。
是**新增字段**不是新增枚举值，且契约要补一句区分：**网关自己算的要回显，上游的仍不回显**，
否则下一个人照契约删掉。

### B5 `n`：规格说恒 1，计费按客户端 n

`apiduo_image_adaptor.go:156` `a.imageRequestCount = requestedImageCount(canonical)` 读客户端原值；
`relay/image_handler.go:303-308` 用 `PriceData.OtherRatios()["n"]` 定 `imageN`。
客户端传 `n:4`，超分只产 1 张，但按 4 次计费 —— **多收 3 张的钱**。

**处理**：超分分支把 canonical 的 `n` 本身改写成 1，只改上游视图（`planImageRequestWithModel` 的做法）不够。

## 3. 落点：为什么是 `advancedcustom` 的第四个 upstream

先看两条更省事的路。

**① `advanced_async` 配置（8001 渠道）—— 能接，但接完它就不再是 advanced_async。**

它有三样能力，逐条核对（2026-12-01 复核，修正了本文早先的错误论断）：

| 能力 | 现状 | 距 MPS 差多少 |
|---|---|---|
| 多 header 常量 | `Submit.Auth *AdvancedCustomRouteAuth` 只能设一个 header（`advanced_async.go:49`） | 需扩 DTO 加 `Headers map[string]string`，成本小 |
| 签名钩子 | **有**：`DoTaskApiRequest` 调 `signUpstreamRequest`（`api_request.go:638`），实现 `RequestSigner` 即可 | 但钩子签名 `(c, info, method, target, header)` **不含 body**；TC3 要 `sha256(body)`，得像 `providerplugin` 那样在 `BuildRequestBody` 里存一份 |
| 请求体映射 | `BuildRequestBody` 只回 `a.submitBody`（`advancedcustomasync/adaptor.go:331`），而 `submitBody` 是**客户端请求体原样**（`:93-140`，只重写了 `model` 一个字段） | **决定性差异**：见下 |

MPS 的 body 必须是 `{InputInfo:{CosInputInfo:{Object}}, OutputStorage:{...}, ImageTask:{EnhanceConfig:{...Percent}}}`。其中：

- `Object` 是网关上传后才有的运行时值，客户端不知道；
- `Percent` 由 `target ÷ L` 算出来，客户端传的是 `{image, size}`。

`{image, size}` → `{InputInfo, OutputStorage, ImageTask}` 是一次**协议翻译**，不是字段改名。要让数据驱动的 `advanced_async` 表达它，只有两条路：给客户端换成 MPS 形状（产品语义变了），或给它加一个模板引擎（那就违背了它 `advanced_async.go:16` 自己声明的 "data-only, no adaptor" 定位）。

补充一个具体不匹配：`ValidateRequestAndSetAction` 对非 images 协议会跑 `advancedAsyncAction(body)`（`:145`），按 `content[]` 判 image_to_video / text_to_video。MPS 的 body 没有 `content`，会被判成 `text_to_video` —— 任务行与按动作的统计全错。

**② 写成 task 插件（`plugins/tasks/tencent-mps/`）—— 可行，但产品语义变了。**
`pkg/jsplugin` 有 `CallSignRequest`，TC3 全是 SHA256，JS 能做。代价是客户端从「一次 POST 拿图」
变成「POST 拿 task_id → 轮询」，与规格 §0 的产品前提冲突，还要动 MCP 的 `mcp_model_profiles.async` 判定。

**选 ① 的位置 + ② 的内部时序**：`advancedcustom` 加 `upstream:"mps"`，对外同步、对内异步。

> 什么时候该选 `advanced_async`：客户端**自己就懂 MPS 形状**（`{InputInfo, Percent}`），且接受两段式。
> 那时几乎零代码。超分不是这个场景 —— 它的对外契约是 OpenAI Images。

## 4. 关键设计：伪造上游 JSON 回包，让下游链路零改动

MPS 的产物最终变成「自己存储里的一个 URL」。把流程结果包成现有 OpenAI Images 形状：

```json
{"created": 1733000000, "data": [{"url": "<artifact-url>"}]}
```

伪造成 `http.Response{StatusCode:200, Body:上述JSON, Content-Type:application/json}` 交回
`doImageProtocolResponse`。收益：

- `decodeImageForUpstream`（`apiduo_image_response.go:335`）**不用加分支** —— CI 版必须加，MPS 版不用。
- `alignImageCarriers`（`:415`）对 URL 的既有处理直接复用。
- chat / responses / Gemini / images 四个入口的回包逻辑全部不变。

这是 MPS 相比 CI 唯一的结构性优势：**CI 是二进制必须改解码器，MPS 是 URL 走现有路径。**

## 5. 执行流程（替换规格 §4）

```
1. 取 image 引用（数组取 [0]）
2. 归一成字节：http(s) → 下载；base64/data URI → 解码
   （MPS 不收 URL，这一步省不掉）
3. 读长边 L（image.DecodeConfig）
4. 校验：L ≤ max_input_edge 且字节 ≤ max_input_bytes → 否则 400 source_too_large
5. target = size 的长边
6. if L >= target: 直接交付（exact / downscaled），零上游调用
7. required = target / L
   required > percent_max(10) → 400 scale_unsupported
   percent = clamp(required, 1.0, percent_max)
8. 上传字节到 COS（HMAC-SHA1 PUT 签名）→ objectKey
9. ProcessImage（TC3 签名，独立 ctx，预算 180s）
10. 轮询 DescribeTaskDetail：2s 起退避，总预算 180s
    Status=="FINISH" 且 Output.Status=="SUCCESS" → SignUrl
11. 下载 SignUrl 字节 → PersistArtifactBytes → 自己的 URL
12. 按 response_format 交付；size_applied 按 R 与 target 的关系给
```

第 6 步仍是毛利来源（输入达标不发任务）。**第 8 步是新增的**：规格说「网关不搬字节」，MPS 下不成立。

## 6. 四条 MPS 独有硬约束

| # | 约束 | 为什么 |
|---|---|---|
| M1 | 提交阶段用**独立 ctx**，不用 `c.Request.Context()` | `prepareImageProtocol:124` 用的是客户端 ctx。客户端 5 秒后断开，任务已在上游跑并计费，取消等于白付 |
| M2 | 轮询超时**不回滚计费** | 任务可能仍在跑或已完成。回 504 但账已扣，错误文案要写明「任务可能已完成」 |
| M3 | 转存失败仍计费 | 上游任务已成功，成本已发生；失败的是网关搬运，不能转嫁 |
| M4 | COS 上传与 MPS 调用是**两套签名** | COS 是 HMAC-SHA1（`q-sign-algorithm`），MPS 是 TC3-HMAC-SHA256，不要试图统一 |

## 7. 接线面

| # | 文件 | 改动 | 规模 |
|---|---|---|---|
| 1 | `relaykit/dto/apiduo_image_protocol.go` | `ImageUpstreamMPS`；`MPSConfig{region, sr_type, bucket, output_bucket, percent_max, max_input_edge, max_input_bytes, poll_interval, poll_budget}`；`Validate` 分支 | ~70 行 |
| 2 | 同上 | 密钥**不进 JSON**：`MPS_SECRET_ID/KEY` 从环境读（沿用 bfl 的 `TENCENT_API_KEY=ID\|KEY` 也行，二选一，别两种都支持） | — |
| 3 | `apiduo_image_script.go` | `case dto.ImageUpstreamMPS` 分派 `planMPS`，只产出「待执行的 MPS 动作」，不发起网络请求 | ~40 行 |
| 4 | 新 `apiduo_image_mps.go` | TC3 签名（四步 HMAC-SHA256）、`ProcessImage` 体构造、`DescribeTaskDetail` 轮询、状态判定 | ~180 行 |
| 5 | 新 `apiduo_image_cos.go` | COS PUT（上传输入）与 GET（下载产物）的 `q-sign-algorithm=sha1` 签名 | ~120 行 |
| 6 | `apiduo_image_adaptor.go` | `doImageProtocolRequest` 里 mps 分支走 `executeMPS`，返回伪造的 `*http.Response`；独立 ctx | ~60 行 |
| 7 | 新 `apiduo_image_super_resolution.go` | 流程编排：归一 → 校验 → 短路 → percent → 提交 → 转存 → 组装回包 | ~150 行 |
| 8 | `apiduo_image_response.go` | `encodeImageResponse` 顶层加 `size_applied` | ~20 行 |
| 9 | `web/src/features/channels/lib/image-protocol-settings.ts` | 枚举加 `mps`，**并把 mps 字段加进 `writeImageProtocol` 白名单** | ~30 行 |
| 10 | `image-endpoint-contract.md` | 补一句：网关自算的 `size_applied` 要回显，上游的不回显 | 1 行 |

**第 9 项不能漏**：`writeImageProtocol` 是白名单重建（`image-protocol-settings.ts:95-103`），
只写 `enabled/upstream/edit_path`。不改它，运营在编辑页点一次保存，`mps` 整块配置消失
——与 MEMORY 里 `billing.factors` 被 `normalizeAdvancedAsyncConfig` 吞掉是同一类事故。

## 8. 规格需同步修订

| 规格位置 | 现状 | 改成 |
|---|---|---|
| §3 渠道配置 | `ci` 块、`magnify_levels` | `mps` 块、`percent_max`、`sr_type`、`poll_budget` |
| §4 步骤 2–3 | Range GET 只读头部 | 必须下载/解码全部（MPS 要字节） |
| §4 第 6 步 | `magnify` 档位吸附 | `percent = target/L`，clamp 到 `[1.0, percent_max]` |
| §5 倍数表 | 吸附表 | 删表，改连续倍率；**用例 5（1024→8192）不再报错，变成 8x 成功** |
| §7 错误码 | 8 条 | `scale_unsupported` 改为 `required > percent_max`；新增 `upstream_pending`、`storage_unavailable` |
| §12 上游事实 | CI 的 GET + HMAC-SHA1 | 整节替换为 MPS 的 POST + TC3，见本文 §1 |

## 9. 验收

规格 §9 保留六条，改动四条、新增三条：

| # | 输入 | 期望 | 断言 |
|---|---|---|---|
| 1 | L=2048, target=4096 | percent=2.0，`exact` | 上游 1 次，产出长边 4096 |
| 2 | L=2048, target=2048 | `exact` | **上游 0 次** |
| 3 | L=2048, target=3000 | percent=1.465，`downscaled` | 输出长边 3000 |
| 4 | L=3000, target=2048 | `downscaled` | **上游 0 次** |
| 5' | L=1024, target=8192 | **成功**，percent=8.0 | 上游 1 次，产出 8192 |
| 6 | L=4000, target=4096 | 400 `source_too_large` | **上游 0 次** |
| 7 | 上游回 2048 而 target=4096 | `capped` | 不伪造 `exact` |
| 8 | 上游 500 | 502 `upstream_failed` | 全额退款 |
| 9' | `size:"16:9"` | 400 `size_required` | 不猜像素（B1） |
| 10 | `image` 为 2 张数组 | 取第 1 张 | 第 2 张零调用 |
| 11 | L=1024, target=16384 | 400 `scale_unsupported` | required=16 > 10，**上游 0 次** |
| 12 | 客户端 3s 后断开 | 任务仍完成并计费 | 假上游断言：提交已发出，ctx 未取消（M1） |
| 13 | 交付 URL 不是 `myqcloud.com` | 已转存 | `SignUrl` 1h 失效 |
| 14 | 轮询超 180s | 504 `upstream_pending` | 不回滚已扣费用（M2） |

用例 2/4/6/9'/10/11 的「上游 0 次」必须用假上游计数器断言。

## 10. 风险

- **COS 与 MPS 必须同账号同 region**：bfl 实测 `OutputStorage.Type="TOS"` 直接报不支持，
  只能用自己的 COS 桶。跨账号要给 MPS 服务角色授权。
- **两条签名都要验**：TC3 有官方签名向量可离线对；COS 的 SHA1 签名建议对着 bfl 已验证的实现逐字节比对。
- **`Type` 用 `standard` 还是 `ultra` 是产品选择**：standard 快一倍且纹理更忠实，ultra 更平滑。
  做成配置项，默认 `standard`。
- **并发**：单请求最长 50s（4k→8k）。超分模型需要独立并发上限，否则长任务堆积。
  CI 是同步短请求，没有这个问题。
- **`RELAY_TIMEOUT` 默认 0**（`common/init.go:114`）——目前不会砍掉 50s 请求。
  若线上改过该值，会表现为「网关超时但上游已完成」，与 M3 同类。
