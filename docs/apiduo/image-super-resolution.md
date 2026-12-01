# 图像超分：实现规格（MPS）

> 2026-12-01 修订：上游从数据万象 CI 改为腾讯云 **MPS（`mps.tencentcloudapi.com`）**。
> 读者是改这个仓库的 agent，不是终端用户。
> 一句话：**超分是一个模型，不是端点**；它把输入的图放大到目标长边，只放大、不改内容，做不到就明确报错。

## 0. 定位

| 问题 | 答案 | 理由 |
|---|---|---|
| 新端点？ | 否，走 `POST /v1/images/generations` | 客户端零学习成本，计费/日志/限流/广场/MCP 全部继承 |
| 新 endpoint 类型？ | 否 | `abilities` 主键是 `(group, model, channel_id)`，能力由渠道类型 + 模型名推导 |
| 新 MCP 工具？ | 否 | `image.generate` 的「传了 `reference_images` 即图生图」已覆盖超分语义 |
| 站内执行（本地 CPU）？ | 否 | 超分有多供应商与价差，按 `capability-endpoint-plan.md` §2 归渠道侧 |
| 新渠道类型？ | 否，复用 8001 高级异步 | 它的 `sync_bridge` 已提供「客户端同步等结果」，见 §3 |

对外只多一个模型名：`super-resolution`。它和其它图片模型并列，客户端不需要知道背后是媒体处理服务。

## 1. 不变量

| # | 必须成立 | 破坏后的症状 |
|---|---|---|
| I1 | 只放大，绝不本地插值放大 | 客户付超分的钱拿到双线性图 |
| I2 | 输出长边 ≈ 目标长边（精确倍数，无需后处理缩放） | 交付比客户要的还大，带宽与存储白烧 |
| I3 | 比例永远跟随输入图 | 客户端传 `16:9` 而输入是 `1:1` 时被拉伸变形 |
| I4 | 输入已达标时零上游调用 | 每次白付一次上游任务费用，毛利凭空蒸发 |
| I5 | 达不到目标时必须可见 | 客户以为拿到 4096，实际是 2048 |
| I6 | 一个上游任务只对应一次计费 | 重试即第二次任务、第二次收费，账目对不上 |

**I2 的实现方式变了**：MPS 的倍数是连续浮点（1.0–10.0），不是离散档位，所以
`percent = 目标长边 ÷ 输入长边` 可以精确命中，**不需要**下游缩小。这比 CI 的档位吸附更干净，
但也意味着「倍数算错」不会有任何后处理兜底——见 §5。

## 2. 对外契约

```json
POST /v1/images/generations
{ "model": "super-resolution", "image": "<引用>", "size": "4096x4096" }
```

| 字段 | 规则 | 违反时 |
|---|---|---|
| `image` | 必填，字符串或数组；**数组只取 `[0]`** | 缺 → 400 `image_required` |
| `size` | **只取长边**；接受像素或档位。缺省或折不出长边（如 `16:9`）不报错，按「直出原图」处理 | — |
| `prompt` | 忽略，不报错（工具非生成式） | — |
| `n` | 忽略，恒为 1 | — |
| `response_format` | 沿用图片协议既有口径（缺省归一到 `url`） | — |

`size` 三种写法：

| 写法 | 例子 | 取值 |
|---|---|---|
| 像素 | `4096x2730` | 长边 4096 |
| 档位 | `4k` | 长边 4096（1k=1024、2k=2048、4k=4096、8k=8192） |
| 比例 | `16:9` | **拒绝**：比例来自输入图，网关不该猜 |

响应由 8001 的 images 视图给出（`controller/apiduo_image_async.go`）：

```json
{ "task_id": "…", "created": 1733000000, "data": [{ "url": "…" }], "size_applied": "exact" }
```

## 3. 渠道配置

渠道类型 **8001（高级异步）**，`protocol: "images"`，`upstream: "mps"`。下面这份是 2026-12-01
端到端真跑用的原文，字段名与实现一一对应：

```jsonc
{
  "advanced_async": {
    "protocol": "images",
    "upstream": "mps",
    "upstream_config": {
      "bucket": "aigc-1436636638",
      "region": "ap-guangzhou",
      "output_bucket": "",          // 空 = 与输入桶相同
      "output_region": "",          // 空 = 与输入地域相同
      "object_prefix": "apiduo/sr/",
      "sr_type": "standard",        // standard | ultra
      "percent_max": 10,
      "max_input_edge": 0,          // 0 = 不检查
      "max_input_bytes": 0
    },
    "incoming_paths": ["/async/v1/images/generations"],
    "sync_bridge": { "enabled": true, "max_wait_seconds": 180, "poll_interval_ms": 1000 }
  }
}
```

`upstream: "mps"` 是**内置驱动**，不是新的协议形状：提交地址、动作、签名算法、字段路径、
状态词表全部由驱动提供，运营只填 `upstream_config`。新增第二个同类上游 = 新增一个驱动文件，
不改 8001 的主路径（与 `relay/channel/task/<vendor>` 同构）。

内置模式下 `submit` / `query` / `fields` 三段**不生效**，留空即可；渠道里若残留旧值也不会被读取
（`builtin` 优先，见 `advancedcustomasync/builtin_test.go`）。前端同样把这三段折叠起来，只留
驱动的只读摘要。

**密钥只走渠道 Key**，格式 `secretId|secretKey`（渠道 Key 在管理接口里是掩码的）。渠道 JSON 会被
`GET /api/channel/:id` 原样回显，密钥入库等于进管理 API 的响应体。实现里**没有**环境变量兜底：
`specific` 的凭据只有一个来源，排查时不必猜"是不是读了另一个变量"。

> 规格早期版本写过 `MPS_SECRET_ID` / `MPS_SECRET_KEY` 从进程环境读——那版没落地，已废弃。

### 3.1 三条保存期就会失败的配置

| 条件 | 现象 | 为什么在保存期拦 |
|---|---|---|
| `bucket` 或 `region` 为空 | `Invalid advanced async upstream: mps.bucket is required` | 上传必然失败，而错误会出现在第一次出图里，看起来像客户传了坏图 |
| `upstream` 写成不存在的驱动 | `unknown upstream "..."` | 运行时报 `upstream_prepare_failed`，指向的是客户请求而不是渠道配置 |
| `region` 与桶实际地域不一致 | 保存时不报错 | 未做网络校验：保存渠道不应发起外部调用（保存时 Key 可能是掩码） |

### 3.2 上线前必须做的两件事

1. **给模型配固定价。** 图片按次计费，未配置时请求会走完选渠道再回
   `400 model_price_error`（文案指向"系统设置 → 分组与模型定价"）。
2. **建渠道后等一个缓存周期。** `MEMORY_CACHE_ENABLED=true` 下渠道缓存 60 秒重建一次，
   新建渠道后立刻请求会拿到 `503 model_not_found ... (distributor)`；这是既有行为，不是超分链路的问题。

## 4. 执行流程

```
1. 取 image 引用（数组取 [0]）
2. 归一成字节：http(s) → 下载；base64 / data URI → 解码
   ⚠ MPS 只收 COS 路径，URL 输入会被上游抓取器拒绝（实测卡在 PROCESSING，见 §12），
     所以这一步省不掉，必须拿到字节
3. 读长边 L（image.DecodeConfig），校验字节 ≤ max_input_bytes 且 L ≤ max_input_edge
   超了 → 400 source_too_large，两个判定都在上传之前
4. target = size 的长边
5. if L >= target:
     转存输入 → 直接交付原图（不缩小），零上游调用，照常计费（§5.1）
6. percent = target / L
    > percent_max → 400 scale_unsupported，零上游调用
7. 上传字节到 COS（PUT，q-sign-algorithm=sha1）→ objectKey
8. ProcessImage（TC3 签名，独立 ctx，预算 = sync_bridge.max_wait_seconds）
9. 轮询 DescribeImageTaskDetail（2s 起退避）
    Status=FINISH 且 ErrMsg 为空 → Output.SignUrl
10. 产物换成本地 24h 预签名 → 交付；size_applied 按 R 与 target 的关系给
    （产物与输入同路径，所以输入对象不要提前删：删了产物也没了）
```

**第 10 步怎么换**：优先用 `Output.Path`（对象键，直接对输出桶签）；
只有 `SignUrl` 时从 URL 里取出 path 再签——不要转存，那会把一次读放大成一次下载加一次上传。
前提是输出桶属于本账号（`mps.bucket` / `output_bucket` 就是它），跨账号拿不到签名权限。

**第 5 步是毛利来源**：输入已达标还发任务，是每次白烧一次费用。
**第 7 步是新增的**：CI 版不存在这一步，因为 CI 能自己抓 URL。

## 5. 倍数

`percent = 目标长边 ÷ 输入长边`，保留三位小数，区间 `[1.0, percent_max]`。

| L | target | percent | 上游产出 | 最终 |
|---|---|---|---|---|
| 2048 | 4096 | 2.000 | 4096 | 4096 `exact` |
| 2048 | 3000 | 1.465 | 3000 | 3000 `exact` |
| 2048 | 2048 | — | 不调 | 2048 `exact` |
| 3000 | 2048 | — | 不调 | 缩到 2048 `downscaled` |
| 1024 | 8192 | 8.000 | 8192 | 8192 `exact` |
| 1024 | 16384 | 16.0 ✗ | 不调 | 400 `scale_unsupported` |

**分母必须是输入长边，不能是上游声明的能力上限**：1500×1100 这种非标准尺寸，
用「目标 ÷ 上限」会算成 2.13，实际需要 2.731，客户拿到 3200 而不是 4096。

**不做多轮超分。** 8x 不够就拒绝，不做 8x 两次：第二次的输入已是插值结果，收益递减，成本与延迟翻倍。

### 5.1 为什么走 percent，而不是按目标宽高下发

MPS 的 `AdvancedSuperResolutionConfig` 有三种模式，目标尺寸走另两种：

| Mode | 语义 | 目标尺寸字段上限 |
|---|---|---|
| `percent` | 按倍率（1.0–10.0，可为小数） | **无** |
| `aspect` | 超分到指定宽高的较大矩形，保比例 | `Width`/`Height`/`LongSide`/`ShortSide` **≤ 4096** |
| `fixed` | 超分到固定宽高，强制缩放（会拉伸） | 同上 **≤ 4096** |

所以 **8k 只有 percent 走得通**：按 `LongSide: 8192` 下发会被上游直接拒。这条如果不写下来，
将来"优化"成按目标像素下发，8k 会立刻失效。

代价是精度：percent 只有三位小数，长边误差上限 = `输入长边 × 0.0005 + 1px`（取整）。
实测 1920×1080 → 2k（percent 1.067，理论 2048.64×1152.36）上游给 **2048×1152**，
长边精确命中、比例仍是 16:9；1024² → 2k / 8k 都是精确命中。比例误差上限 `1/短边`
（1152 上约 0.09%），不随倍数累积，肉眼不可见。

## 6. size_applied

| 值 | 含义 |
|---|---|
| `exact` | 长边等于 target（**容差 ±1px**：`round(L × percent)` 的浮点与上游取整会差 1） |
| `downscaled` | 输入超过 target，本地缩到 target |
| `capped` | 上游没按请求倍数出图，交付的是它实际给出的尺寸 |

±1px 必须算 `exact`：2048 × 1.465 = 2999.87，上游回 2999 或 3000 都正常，
把它们判成 `capped` 会让每条非整数比例的请求都报"上游没达标"，而实际完全正确。

`capped` 只用于「上游不听话」。**不允许**用它掩盖网关自己的拒绝——算不出合法倍数时必须 400。

契约上要区分两个来源，否则会被误删：**网关自己算的 `size_applied` 要回显；上游返回的
`size` / `model` / `size_applied` 仍不回显**（见 `image-endpoint-contract.md`）。

### 4.5 桶与生命周期

**当前是单桶**：`aigc-1436636638`（ap-guangzhou），输入与交付都写它，两个字段都显式配置
（不依赖 `output_bucket` 留空回落——回落意味着改输入桶会静默改掉交付位置）。一条规则统一覆盖：

```xml
<Rule>
  <Filter><Prefix>apiduo/sr/</Prefix></Filter>
  <Status>Enabled</Status>
  <Expiration><Days>1</Days></Expiration>
</Rule>
```

**规则必须限定 `apiduo/sr/` 前缀**。这个桶不是本功能专用的——实测根下还有 `mps-superres/`、
`output/` 两个前缀和其他对象，整桶过期会误删别人的数据。

1 天是够的：交付链接有效期就是 24 小时，对象活过链接寿命即无价值。这也意味着
**输入件与交付物同寿**——搬运件本该更早清掉，但为这点差异多维护一个桶不值。

`output_bucket` / `output_region` 仍然可用（按桶更划算或要分开管生命周期时再拆）。
拆桶时注意：直出的交付物由我们 `Stage` 上去，判定排在写之前就是为了让它跟着
`output_bucket` 走，不要留在输入桶里被"输入件当天清"的规则带走。

### 4.6 桶的地域：必须跟着 MPS 资源

**结论：输入输出桶都放 MPS 资源所在地域（ap-guangzhou）。** 网关在海外不是换桶的理由。

2026-12-01 实测（2048² / 12.6 MB 输入，2 倍放大，交替三轮）：

| 组合 | 网关上传 | MPS 处理 | 综合 |
|---|---|---|---|
| **输入广州 / 输出广州** | 0.6–1.3 s | **8.4–10.1 s** | **9.5–10.9 s** |
| 输入新加坡 / 输出新加坡 | 1.0–2.3 s | 14.5–27.1 s | 16.8–28.2 s |
| 输入广州 / 输出新加坡 | 0.6–0.9 s | 17.2–20.1 s | 17.8–20.9 s |

判据是**数跨地域的次数**：全广州 = 网关跨 1 次、MPS 跨 0 次；全新加坡 = 网关 0 次、MPS 2 次。
而 MPS 搬的数据永远更多（读输入 + 写输出，输出还是放大后的面积），所以只要让 MPS 跨一次，
代价就盖过网关那一跳。

跨地域**是可用的**（实测广州资源读写新加坡桶 FINISH），只是慢。别用"同地域限制"当理由，
用耗时数据当理由。

### 4.7 实测延迟（广州桶，standard）

输入 1024² / 3.1 MB：

| 倍数 | 产物 | MPS 处理 | 端到端 |
|---|---|---|---|
| 2× | 2048² / 9.5 MB | 4.0–6.2 s | 4.2–6.4 s |
| 4× | 4096² / 37.6 MB | 8.8–10.3 s | 9.3–10.7 s |
| 8× | 8192² | ~30–35 s | ~35 s |

**输入体积比倍数更影响耗时**：同为 2×，输入 3.1 MB 是 4–6 s，输入 12.6 MB 是 8–10 s——
MPS 要先从 COS 拉完整张输入。

产物体积是另一个隐患：4× 的 PNG 有 37.6 MB，海外客户按 2.5 MB/s 下载要 15 秒。
要压体积只能加 `EncodeConfig`（有损），当前未开。

### 5.0 输入上限与 8k

两个上限**由驱动给默认值**，渠道字段只是覆盖——它们是上游与产品的事实，不是运营的决策，
漏配就该按默认生效，而不是变成"不设防"。三态语义：

| 配置 | 行为 |
|---|---|
| 留空 | 用驱动默认：`max_input_bytes = 10 MB`、`max_input_edge = 8192` |
| 填值 | 覆盖默认 |
| 填 `0` | 关闭检查（唯一的逃生口） |

默认值的依据：10 MB 来自官方「使用限制」（图片处理单图 ≤ 10 MB）；8192 取我们能卖的最大档，
再大的输入只会走直出、整份写进桶换一个没人要的文件。两个判定都在**上传之前**。

**8k 档实测可用**：1024² → `size:"8k"`，产出 **8192×8192**，HTTP 200，35.3 s（2026-12-01，渠道 61）。
同页文档写的「最大分辨率 7680×4320」属于图片处理/CI 的口径，对 `ProcessImage` + `SuperResolution`
不成立——**以实测为准，8k 保留**。

### 5.1 直出（不调上游）

两种情形不调上游，直接交付**转存后的原图**，并照常计费：

| 情形 | 判据 | 交付 |
|---|---|---|
| 已经够大 | `目标长边 <= 输入长边`（含相等） | 原图，**不缩小** |
| 目标说不清 | `size` 缺省，或折不出长边（`16:9`） | 原图 |

三个约束：

1. **必须转存**。转存发生在判定之前：走这条渠道的每个请求都会在桶里留一个对象，
   交付链接是我们按 24h 现签的，不是客户端传进来的地址——否则客户换图或链接过期，
   交付物就成了死链。
2. **照常计费**。直出是一次成功响应，价格与超分相同（按次）。任务行记 SUCCESS、
   `progress=100%`，`upstream_task_id` 为空。
3. **不缩小**。上游没有降采样能力，本地重编码不在本实现范围；输入比目标大时原样交付。

判定与转存的顺序在 `relay/channel/asyncdriver/prepare.go`：`ParseTargetEdge` →
`ResolveInput` → `Stage` → 直出判定。任何一步失败都停在上游调用之前。

---

## 7. 错误码

| 场景 | HTTP | code | 上游调用 |
|---|---|---|---|
| 缺 `image` | 400 | `image_required` | 0 |
| 输入超尺寸/超体积 | 400 | `source_too_large` | 0 |
| 需要倍数超过 `percent_max` | 400 | `scale_unsupported` | 0 |
| 输入图不可访问 | 400 | `source_unreachable` | 0 |
| COS 不可用（上传/签名失败） | 503 | `storage_unavailable` | 0 |
| 上游 4xx | 502 | `upstream_rejected` | 1 |
| 上游 5xx / 超时 | 502 / 504 | `upstream_failed` | 1 |
| 上游成功但无产物 | 502 | `empty_result` | 1 |
| 同步等待超时、任务仍在跑 | 202 | —（回 `task_id`） | 1 |

前六条全部 `ErrOptionWithSkipRetry()`：超分是确定性变换，但**上游按任务计费**，
重试等于第二次收费。最后一条不是错误：返回 task_id 让客户端续轮询，账在任务终态结算。

## 8. 计费

内置超分上游不回报用量，**像素就是它的用量**：`tokens = 输出像素 / 256`，作为
`u("tokens")` 事实发布（`ExtractUsageFacts`）。计价点在 `ValidateRequestAndSetAction`
之后，此时尺寸与"是否直出"都已知，所以给的是这张图真实的长边，不是按档位猜的。

| size | 长边 | tokens |
|---|---|---|
| 1k | 1024 | 4 096 |
| 2k | 2048 | 16 384 |
| 4k | 4096 | 65 536 |
| 8k | 8192 | 262 144 |

像素按**输入的真实宽高**折算：准备阶段（`prepareBuiltin`）已经下载并量过尺寸，输出保持
输入宽高比、长边顶到目标，所以放大是 `w × h × (target/长边)²`，直出就是 `w × h`。
例：1920×1080 放大到 2k → 2048×1152 = 2 359 296 像素 = 9 216 token，不是按长边平方
估出来的 16 384。

直出（输入 ≥ 目标）按交付那张图的输入长边折算；`size` 折不出长边时按 1k 记，避免
计价点因缺字段拒绝请求。

**响应体带 `usage`**（image-adapter §0.2）：同步与异步终态都回
`{"generated_images":1,"output_tokens":N,"total_tokens":N}`，N 取自任务行里持久化的
计费快照（`BillingContext.TieredSnapshot.UsageFacts.tokens`），与实收同源。拿不到快照时
**不带这个键**，不补零——0 会让人以为这次没计费。

表达式（单价按 5 美元 / 1M token，即 1k ≈ 0.0205）：

```
u("tokens") > 0
  ? tier("token", u("tokens") * 5.0 / 1000000)
  : tier("request", 0.0205)
```

- 旧口径：按模型名（`ModelPrice` 或按次 `tier("request", …)`），不分档。
- 理由：成本只与倍数档相关，而档位由 `percent_max` 与输入尺寸决定，不需要按像素浮点计费。
- 若将来要按面积计价，正确的事实是 `(输入长边 × percent)²`，两者在预扣阶段都已知（§4 已读过输入尺寸）。
- 短路路径（`L >= target`）不产生上游成本，但客户照常付费——这部分是毛利，不要因此调整售价。
- `n` 必须归一成 1：客户端传 `n:4` 而只产 1 张时按 4 计费，是账务错误。

## 9. 验收用例

| # | 输入 | 期望 | 关键断言 |
|---|---|---|---|
| 1 | L=2048, target=4096 | percent=2.0, `exact` | 上游 1 次，产出长边 4096 |
| 2 | L=2048, target=2048 | 直出原图 | **上游 0 次**，计费照常 |
| 3 | L=2048, target=3000 | percent=1.465, `exact` | 输出长边 3000 |
| 4 | L=3000, target=2048 | 直出原图（不缩小） | **上游 0 次**，输出仍是 3000 |
| 5 | L=1024, target=8192 | percent=8.0, `exact` | 上游 1 次，产出 8192 |
| 6 | L=4000, target=4096 | 400 `source_too_large` | **上游 0 次** |
| 7 | 上游回 2048 而 target=4096 | `capped` | 不伪造 `exact` |
| 8 | 上游 500 | 502 `upstream_failed` | 全额退款 |
| 9 | `size: "16:9"` 或缺省 | 直出原图 | 不猜像素，**上游 0 次** |
| 10 | `image` 为 2 张数组 | 取第 1 张 | 第 2 张零调用 |
| 11 | L=1024, target=16384 | 400 `scale_unsupported` | percent=16 > 10，**上游 0 次** |
| 12 | 客户端 3s 后断开 | 任务仍完成并计费 | 提交已发出，ctx 未被取消 |
| 13 | 交付 URL | 24h 有效 | 不是上游那个 1h 的 `SignUrl` |
| 14 | 同步等待超 180s | 202 + `task_id` | 不回 5xx（会被 SDK 重试成多份计费） |

第 2、4、6、9、10、11 条的「上游 0 次」必须用假上游计数器断言，不能只看返回值。

## 10. 禁止清单

| 不要做 | 为什么 |
|---|---|
| 本地插值放大（输入不足且上游失败时） | 交付的是插值图，客户付的是超分的钱 |
| 用「目标 ÷ 上游能力上限」算倍数 | 分母是能力上限不是输入尺寸，非标准尺寸必错 |
| 降档后用 `capped` 掩盖 | `capped` 只描述上游行为，不描述网关的妥协 |
| 自动重试上游 5xx | 上游按任务计费，重试是第二次收费 |
| 接受 `aspect_ratio` / `image_size` | 比例来自输入图，收下无法兑现 |
| 多轮超分 | 第二次输入已是插值结果，收益递减 |
| 让 `prompt` 影响输出 | 它会变成生成式工具，语义与计费全部改变 |
| 在代码里写死 10x 或 1920/5MB | 换上游即失效，必须是渠道配置 |
| 用 `DetectUrl` 让上游抓 URL | 实测抓取器会挂死（§12），必须走 COS |
| 把 `SignUrl` 直接交给客户端 | 1 小时失效，客户第二天看到 401 |

## 11. 与编排的关系（未决）

超分可以单独调用，也可以被编排串起来。但**「文生图 → 超分」这种链天然跨渠道**：

- 文生图走生成渠道（`ark` / `openai` 形状）
- 超分走 8001 的 MPS 驱动

一条渠道只有一个 `upstream`，不可能同时承担两步。所以「pipeline 配在渠道上、一期只做同渠道」
这个前提在这里不成立。编排定义需要一个**模型级的载体**（而不是渠道级），或者一个能跨渠道
选路的执行器。这个载体尚未定，属于编排议题，不阻塞超分本身。

超分在编排里只需要遵守一条：**它的 `size` 由编排层派发，值为 `min(客户端 target, 本步能力上限)`**。

## 12. 上游接口事实（腾讯云 MPS，2026-12-01 实测）

```
POST https://mps.tencentcloudapi.com
X-TC-Action: ProcessImage        X-TC-Version: 2019-06-12    TC3-HMAC-SHA256
→ {"Response":{"TaskId":"2600028131-WorkflowTask-…"}}

POST https://mps.tencentcloudapi.com
X-TC-Action: DescribeImageTaskDetail
→ {"Status":"FINISH","ErrMsg":"","Output":{"SignUrl":"…"}}
```

| 项 | 值 | 影响 |
|---|---|---|
| 轮询动作 | **`DescribeImageTaskDetail`** | `DescribeTaskDetail` 对图片任务只回 "Unknown Error!"，不要用 |
| `Percent` | 连续 1.0–10.0 | 不是离散档位，可精确命中目标；上限 10 由 `percent_max` 表达 |
| 输入 | **只收 COS** | `Type:"URL"` 实测 4992px 与 640px 两张图各挂 5 分钟以上 `PROCESSING`，无终态 |
| 输出 | `Output.SignUrl`，**1 小时失效** | 必须换成 24h 预签名或转存 |
| 响应信封 | **整个任务体包在 `{"Response": {…}}` 里** | 按顶层平铺解析会让 `Status` 读成空串 → 落进 in-flight → 3 秒完成的任务被看成永不结束 |
| 响应形状 | `ImageProcessTaskResultSet[]` 承载行，`Output.Path` / `SignUrl` 在行内 | 实测拼写是 `Result` 不是 `Info` |
| 输出位置 | **产物写回输入对象的同一路径**（`Output.Path == InputInfo.Object`） | 对象键必须每次请求唯一：否则 2k 再 4k 会把已放大的图当输入，并发请求互相覆盖产物 |
| 签名 | TC3-HMAC-SHA256，只签 `content-type;host;x-tc-action` | 与 COS 的 `q-sign-algorithm=sha1` 是两套，不可合并 |
| 耗时 | standard 约 14s / ultra 约 27s；4k→8k 约 50s | `max_wait_seconds` 默认 180 |

## 13. 落地拆分

| 模块 | 内容 | 状态 |
|---|---|---|
| A | TC3 签名（`pkg/cloud/tencent`） | 已落地，6 条测试 |
| B | COS 签名 + 预签名 URL（`pkg/cloud/cos`） | 已落地，7 条测试；**PUT 上传未真机验证** |
| C | 倍数计算 + 响应解析（`relay/channel/asyncdriver/mps`） | 已落地，13 条测试 |
| D | 输入落地（下载/解码/读长边/上传） | 待做 |
| E | 驱动接口与注册表（`asyncdriver`） | 待做 |
| F | 接进 8001 三处挂点 + DTO `upstream` 字段 | 待做 |

签名层已有交叉验证基准：`pkg/cloud/tencent` 的黄金值来自 bfl 已在生产跑通的 Python 实现，
`pkg/cloud/cos` 同源。**不要**用"记忆里的官方向量"替换它们。

## 14. 自检

- [ ] 输入达标时上游调用次数为 0（用例 2、4）
- [ ] 拒绝路径的上游调用次数为 0（用例 6、9、10、11）
- [ ] `percent` 的分母是输入长边（用例：1500→4096 得 2.731，不是 2.13）
- [ ] `capped` 只在「上游产出小于目标」时出现（用例 7）
- [ ] `size: "16:9"` 是 400，不是猜测
- [ ] 交付 URL 超过 1 小时仍可访问（用例 13）
- [ ] 同步等待超时回 202 而不是 5xx（用例 14）
- [ ] 配置项可在不重新编译的情况下改变
- [ ] 单测里没有真实上游调用；真实探针走 `-tags apiduo_live`

## 15. 端到端验收记录（2026-12-01）

不是驱动层单测，是**真实网关二进制 + 真实 SQLite + 真实腾讯云**，全部从 HTTP 入口进：

```
POST /api/setup                       建 root
POST /api/user/login                  拿管理面 access token
PUT  /api/option/ ModelPrice          给 super-resolution 配 0.02/张
POST /api/channel/                    建 8001 渠道（保存期校验通过）
POST /api/token/  + /api/token/1/key  建 key 并取明文
PUT  /api/mcp/profiles/by-model       建 MCP 能力声明
POST /v1/images/generations           同步入口，一次拿图
```

结果：

| 项 | 实测 |
|---|---|
| 同步入口 | 1024×1024 → 2048×2048，4.7 秒，`{created, data:[{url}]}`，**无 task_id** |
| 异步入口 | `202 {task_id}` → 4 次 `202 queued` → `200 {data:[{url}]}`，12 秒 |
| 交付链接 | COS 预签名，`q-sign-time` 跨度 86400 秒（24h），非上游那 1 小时 |
| 计费 | 两张任务各扣 10000 配额（0.02 × 500000），渠道 `used_quota` 同步累加 |
| 任务行 | `platform=8001`、`action=image_generation`、`status=SUCCESS`、`progress=100%` |
| MCP | `models.list(kind=image)` 列出 `super-resolution` 与 `size=1k/2k/4k/8k` |

真跑抓到两个单测抓不到的缺陷，都已修：

1. **`IsEnabled()` 只认 submit/query**，内置上游渠道保存时报
   `advanced_async is required for this channel type`——配置明明写全了。
2. **前端白名单重建吞 `upstream` / `upstream_config`**：打开对话框再保存，驱动参数整段消失。
   与当初 `billing.factors` 是同一类事故，已加回归测试。
