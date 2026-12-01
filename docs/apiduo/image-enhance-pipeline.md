# 图像编排：渠道能力增强

> 状态：设计定稿（2026-12-01）。本文是可分派实现的规格，不是讨论稿。
> 涉及文件：`relaykit/dto/apiduo_image_protocol.go`、`relay/image_handler.go`、
> `relay/channel/advancedcustom/`、`service/image_billing.go`、`pkg/imageusage/`。

## 0. 一句话

客户端请求一个生图模型；网关在该渠道内按 `steps` 依次调用更多模型（如超分），
最后只返回一张图。**客户端零感知，计数一次，回包形状不变。**

## 1. 定位

编排是**渠道能力的增强**，不是新产品：

| | 模型级编排（已作废） | 本方案 |
|---|---|---|
| 客户端 | 换成新模型名 | 不变 |
| 灰度 | 新模型上线 | 渠道开关，一条条开 |
| 回滚 | 下掉模型，客户端报错 | 关开关，行为回到昨天 |
| 失败半径 | 整条链 | 这一条渠道 |

判据：**凡客户端不需要知道的东西，都不该出现在模型名里。**

## 2. 对外契约

请求与响应与今天完全一致，**不新增任何字段**：

```json
POST /v1/images/generations
{ "model": "seedream-4-5", "prompt": "…", "size": "4096x4096" }

→ 200
{ "created": 1762272000,
  "data": [ { "url": "https://…" } ],
  "usage": { "input_tokens": 0, "output_tokens": 16384, "total_tokens": 16384 } }
```

三条硬口径：

1. **不回显尺寸。** 没有 `size` / `width` / `height` / `size_applied`。产物真实宽高只用于网关内部校验。
2. **`usage` 只反映本请求的结算**，不含任何一步上游的原始值（除非最终交付那步给了）。
3. **`data[]` 只有 `url` 或 `b64_json`**，与 `response_format` 一致。

客户端能观察到编排的唯一现象：**要 4096 可能拿到 4096，也可能拿到更大的图**（见 §4.3）。

## 3. 配置

### 3.1 结构

挂在渠道的 `image_protocol` 下：

```json
"image_protocol": {
  "enabled": true,
  "upstream": "ark",
  "enhance": {
    "enabled": true,
    "max_output": 4096,
    "timeout_seconds": 90,
    "steps": [
      { "model": "super-resolution", "size": "target", "prompt": "none" }
    ]
  }
}
```

### 3.2 字段语义

| 字段 | 类型 | 含义 |
|---|---|---|
| `enabled` | bool | 关闭时整段不介入，行为与今天一字不差 |
| `max_output` | int | 输出上限（长边）。`> 0` 且请求超过时**截断**，不报错；`0` 或空 = 不限 |
| `timeout_seconds` | int | **整条链**的预算，默认 90。每步用剩余预算，不单独配置 |
| `steps[].model` | string | 要调用的模型名，必须在该渠道所属分组里有可用的 images 渠道 |
| `steps[].size` | enum | `target`（传客户端目标长边）/ `none`（不改尺寸，如去水印） |
| `steps[].prompt` | enum | `none` / `client` / `fixed`（配 `value`）。缺省 `none` |

**`max_output` 是政策截断，不是能力声明。** 它说的是「超过这个数我不接这么大的活」，
不是「我一定能出这么大」。后者不可知（见 §4.3），不要混。

### 3.3 保存期校验

| 校验 | 拒绝理由 |
|---|---|
| `max_output == 0` 或 `>= 256` | 负值/极小值等于锁死这条渠道 |
| `timeout_seconds` 在 10–600 | 越界会顶穿 nginx 或让失败挂太久 |
| `steps` 长度 ≤ 2 | 超过是工作流，不是增强 |
| 每步的 `model` 在本渠道分组有 images 渠道 | 配了跑不通 |
| `prompt = fixed` 时 `value` 非空 | 空指令等于不传，却是显式声明 |
| 主模型可被 `imageusage` 估算 | 见 §6.2，否则会落到 `{1,0,1}` |

## 4. 执行

### 4.1 调用栈（递归的边界）

```
ImageHelper(c, info)                       ← 唯一入口，唯一能展开编排的地方
  ├─ 解析请求 → canonical
  ├─ 读 enhance 配置，截断 target          (§4.2 步骤 2)
  ├─ 计价 / 预扣                             (§6.1)
  ├─ executeImageOnce(c, info, req)          ← 发一次上游，不读 enhance
  └─ 有 steps 时：
       for step in steps:
           executeImageOnce(c, capInfo, stepReq)   ← 同样不读 enhance
```

**递归不是靠 flag 挡的，是靠函数职责挡的**：`executeImageOnce` 里没有展开编排的代码，
内部调用无论多少次都不会再触发。flag 的弱点在于下一个入口忘了检查。

兜底：`ctx` 里放 `chainDepth`，`ImageHelper` 只在 `0` 时展开。这是防止未来新增检查点的保险。

### 4.2 主流程

```
1. 解析请求，取 size 的长边 target
2. 截断：if max_output>0 && target>max_output → target = max_output
   ★ 必须发生在计价快照构建之前（§6.1），否则按未截断的尺寸收费
3. 生图：executeImageOnce(model=客户端模型, size=原始 size)
4. productEdge = 读产物头(生图产物)
5. for step in steps:
     若 step.size == "none"：原样传入，不校验尺寸
     否则：派发 size = target
          edge = 读产物头(该步产物)
6. 校验：finalEdge >= target ?
     否 → 返回「本渠道不足」错误（走现有重试/封禁，§7）
7. 按 response_format 交付（b64 时不再落存储）
```

**读头只做一次**：成功路径只读最终产物；中间步骤的尺寸不参与任何决策。
失败时逐步骤补读，用于定位断点。

### 4.3 尺寸规则

| 情形 | 网关动作 |
|---|---|
| `finalEdge >= target` | 交付，不缩 |
| `finalEdge < target` | 失败，换渠道 |

**网关全程不做本地缩放。** 交付可能大于请求（能力按整数像素放大时最多溢出 1 像素；
离散档能力最多溢出近一倍）。`size` 的语义是**最小长边**，不是精确值，必须写进模型描述。

放大由能力自己完成，网关不参与：

```
ratio = target / productEdge
ratio <= 1  →  能力自己判定不放大（返回原图）
ratio >  1  →  能力内部决定倍数（1–10x 连续，向上取整）
```

网关不知道倍数、档位、上游是谁。

## 5. 能力侧要求

能力就是一个普通模型，网关对它的要求只有两条：

1. **接受 `image` + `size`，返回 `data[]`。** 与任何生图模型相同。
2. **产物长边 ≥ 请求的 `size` 长边**，做不到就返回错误——不要返回小图冒充成功。

内部实现需要满足（写在能力自己里，网关不校验）：

```
scale = ceil(target / source × 10000) / 10000     # 向上取整，至少 4 位小数
```

向下取整会让 3000/1024 = 2.9296875 变成 2.92 → 2990 < 3000，网关校验随机失败。
宁可多 0.01%，不可少一个像素。

## 6. 计费与 usage

### 6.1 计费顺序

```
读渠道配置 → 截断 target → 写进计费快照 → 预扣 → 执行 → 结算
```

截断必须在 `ResolveImageBillingRequestInput` 之前完成。重试换渠道时 `max_output` 可能不同，
所以要**每次尝试重算**——与 `PrepareImageBillingForRequest` 现有的「每尝试刷新量」一致。

**内部调用不进计费段**：不预扣、不写消费日志；但**照常写错误日志**。

### 6.2 usage

| 情形 | 取值 |
|---|---|
| 最终交付那步的上游报了 usage | 用上游的 |
| 没报 | 按最终产物像素：`tokens = W × H / 256` |

规则：**上游有值优先，没有才估算覆盖。** 估算在预扣阶段用请求（截断后）的 size，
结算阶段用产物真实像素——读头时尺寸已在手上，除法是零成本。

**编排模型必须可估算。** 模型不在 `pkg/imageusage` 的表里时，`ForRequest` 返回 `false`，
调用方落到 `{1,0,1}` 的占位值。实测过同一模型两个入口差 4475 倍（38 vs 170063 quota）。
两个兜底都要做：保存期校验 + 运行时回落到被编排的模型名。

## 7. 失败与重试

**全部沿用现有机制**（`DecideRelayRetry` / `ShouldDisableChannel`），不新增错误类。

| 失败点 | 表现 |
|---|---|
| 生图失败 | 普通渠道错误，换渠道重试 |
| 中间步骤失败 | 整链失败，按渠道错误处理 |
| `finalEdge < target` | 整链失败（产物已产出，但不符合契约） |

一条必须知道的连带影响：**超分失败可能把整条渠道禁掉**，包括它没开 enhance 的模型。
因为从渠道角度它确实服务不了这个请求。要避免这个连带，才需要「不封禁」的特殊处理；
默认继承。

## 8. 日志

一条消费记录，`other` 里带链明细：

```json
"chain": {
  "requested": 8192,
  "effective": 4096,
  "gate": "request" | "product" | null,
  "steps": [
    { "model": "seedream-4-5",     "dispatched": 4096, "actual": null, "ms": 3120 },
    { "model": "super-resolution", "dispatched": 4096, "actual": 4096, "ms": 5410 }
  ],
  "upstream_calls": 2,
  "final": { "target": 4096, "actual": 4096 }
}
```

| 字段 | 为什么必须有 |
|---|---|
| `requested` / `effective` | 截断率 = `requested > effective` 的占比。截断静默，这是唯一能发现 `max_output` 设低了的手段 |
| `gate` | 区分「截断」（零成本）与「能力不足」（已付一次生图），运营据此决定改配置还是查上游 |
| `actual: null` | 表示这步没读头（成功路径只读最终产物），不是没产出 |

## 9. 验收用例

| # | 输入 | 期望 | 特别断言 |
|---|---|---|---|
| 1 | target < 产物 | 不调后续模型 | **上游调用 1 次** |
| 2 | target == 产物 | 不调后续模型 | 上游调用 1 次 |
| 3 | ratio 2.93 | 能力内部处理，产物 ≈ 3000 | 不出现网关侧倍数计算 |
| 4 | target > 10 × 产物 | 失败 | 换渠道；不封禁之外的副作用符合 §7 |
| 5 | 请求 8192，`max_output` 4096 | 交付 4096 | 日志 `effective=4096`、`gate=request` |
| 6 | 最终产物 4096 | usage = 4096×4096/256 | 上游没报 usage 时 |
| 7 | 内部调用上挂了下游模型 | **不展开** | 递归用例，最关键 |
| 8 | 客户端请求 | 响应无 `size` 键 | 与 §2 一致 |
| 9 | `steps` 为空或 `enabled=false` | 行为与今天逐字相同 | 回归 |
| 10 | 产物 URL 不可读 | 失败 | 不猜尺寸 |

第 1、2、4、10 条的「不调上游」用假上游计数器断言，不能只看返回值。

## 10. 明确不做

- 不做本地缩放、不做像素处理（网关不碰图，只读头）
- 不新增端点、不新增渠道类型、不新增能力表（能力 = 模型名）
- 不按尺寸分档计价（一期按次；分档时截断后的 `effective` 才是计费依据）
- 不做幂等键；超时重试会重复计费，写进对外文档
- 不拆 `n`（`n` 是计费张数，中间步骤恒 1）
- 不在插件层做（`outbound` 在图片协议渠道不运行，`reply` 不覆盖 images）

## 11. 未决项

| 项 | 影响 | 建议 |
|---|---|---|
| `prompt` 三值 | 决定去水印/扩图能否作为第二步 | 按 §3.2 落地 |
| `size: "cap"` 是否保留 | 无本地缩放后没有使用场景 | 删 |
| 截断率看板 | 发现配置错误 | 上 |
| 异步入口是否跑链 | 长任务 | 执行器是同步函数，worker 直接调；源图必须 URL（既有约束） |
