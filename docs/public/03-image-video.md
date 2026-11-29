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

图生图：**同一个端点**，加 `image` 字段传参考图（URL 或 base64，按模型页）。不要调用 `/v1/images/edits`。

返回可能是 base64，也可能是 URL（取决于端点与产物配置）。两种都要能处理，不要写死 `b64_json`。

## 异步图片

长任务用异步端点，不要同步等：

```
POST /async/v1/images/generations
```

返回 202 + `task_id`；再用 GET 同一路径并带 `task_id` 轮询（202 进行中，200 终态，具体参数以模型页/接口文档为准）。路径不要加尾斜杠。

## 视频

视频是异步任务：提交后拿 `task_id`，再轮询；请求/响应按模型页的「方舟 tasks」形状。不要用图片端点的同步方式等视频。

## 502 upstream returned no image

结论：**不是 Key 的问题**，是上游没有出图（内容策略或提示词触发拦截）。

1. 去掉「重绘 / repaint」这类词，改成描述主体 + 风格 + 构图。
2. 不要用纯色底 + 一个点这类极简提示。
3. 同一请求最多重试 1 次；是否计费以账单为准，可按 `request_id` 核对。

如果换提示词后仍稳定复现，把 `request_id`、模型名、提示词（脱敏）发给人工。

## 相关

- 常见报错
- 模型与能力
