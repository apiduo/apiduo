# 常见报错

先看 HTTP 状态码和错误体里的 `code` / `message`，不要只看「失败」两个字。

## 401 Unauthorized

- Key 没带、带错、过期。
- Header 格式应为 `Authorization: Bearer <token>`，不要漏 `Bearer`。
- Key 属于某个分组，确认该分组有目标模型权限。

## 403 Forbidden

- 分组/令牌没有该模型权限。
- 余额或额度不足（也可能表现为 402/429，以错误体为准）。
- 触发风控；附 `request_id` 联系人工。

## 404 Not Found

- `base_url` 少了 `/v1`。
- 模型名写错，或用了上游原名。
- 路径拼错；图片不要发 `/v1/images/edits`。

## 429 Too Many Requests

- 并发或 RPM 超限：降并发，按指数退避重试，不要原地连点。
- 检查是否有循环重试的客户端代码。

## 502 / 500

**`upstream returned no image`**
上游没出图，通常是内容策略或提示词触发拦截。先换提示词（去掉「重绘 / repaint」、避免纯色底 + 单点），最多重试 1 次；不是换 Key。

**`invalid b64_json`**
网关把产物链接当成 base64 返回的典型症状。先改用 `/v1/images/generations` 端点；仍复现就把 `request_id`、模型名、端点、时间发给人工，不要贴完整 Key。

**502 / 504 上游超时**
重试 1 次；持续出现看公告，或带 `request_id` 联系人工。

## 图片返回 URL 而不是 base64

产物可能落对象存储并返回 URL。客户端要同时支持 `b64_json` 和 URL，不要写死一种。

## 报障模板

```
request_id:
模型公开名:
端点:
时间（含时区）:
HTTP 状态 + 错误体（脱敏）:
```

发到 support@jieapi.com；**不要发完整 Key**。

## 相关

- 接入与鉴权
- 图片与视频
