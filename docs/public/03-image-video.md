# 图片与视频

## 图片生成

```
POST /v1/images/generations
Authorization: Bearer $APIDUO_KEY
Content-Type: application/json
```

文生图：

```json
{
  "model": "gemini-3-pro-image",
  "prompt": "一只在窗台上晒太阳的橘猫，胶片质感"
}
```

图生图：**推荐同一个端点**，加 `image` 字段传参考图（URL 或 base64，按模型页）。`/v1/images/edits` 路由存在，但只用于模型页明确写了「编辑接口」的模型；没写就按 `image` 字段传。

`n` 是请求张数，缺省或写 `0` 会被归一为 1 张，**不要用 `0` 试算价格**。批量是否支持、最多几张，以模型页为准；实际返回几张按响应里的 `data` 长度读，金额看账单。

返回可能是 base64，也可能是 URL（取决于端点与产物配置）。两种都要能处理，不要写死 `b64_json`。部分任务会在 `usage` 里回计费 token（`generated_images` / `output_tokens`），以账单为准。

## 异步图片

长任务用异步端点，不要同步等：

```
POST /async/v1/images/generations
GET  /async/v1/images/generations/{task_id}
```

- 两个路径都从站点根拼，不要再套一层 `/v1`；路径不要加尾斜杠。
- 提交返回 202 + `task_id`。
- 轮询：202 表示进行中；**200 是终态，但可能是失败**，必须看 `status`——`succeeded` 取 `data[].url`，`failure` 读 `error.code` / `error.message`，不要拿到 200 就当成功。
- `task_not_found`（404）：任务号写错、不是本账号提交，或不是从同一入口提交。

## 视频

视频是异步任务：提交后拿 `task_id`，再轮询；请求/响应按模型页的「方舟 tasks」形状。不要用图片端点的同步方式等视频。

## 502 upstream returned no image

结论：**不是 Key 的问题**，是上游这次没有返回图片。

先分清两种：

- **400 + `finishReason`**（如 `IMAGE_RECITATION`、`IMAGE_PROHIBITED_CONTENT`）：内容级拒绝。去掉「重绘 / repaint」这类词，改成描述主体 + 风格 + 构图，不要用纯色底 + 一个点这类极简提示。
- **502 + 没有 `finishReason`**：更像上游空响应。同一请求最多重试 1 次；仍失败就带 `request_id` 找人工，不要反复改提示词试。

是否计费以账单为准，可按 `request_id` 核对。

按上面的分支处理仍复现，把 `request_id`、模型名、提示词（脱敏）发给人工。

## 相关

- 常见报错
- 模型与能力
