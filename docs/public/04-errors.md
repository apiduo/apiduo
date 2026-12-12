# 常见报错

先看 HTTP 状态码和错误体里的 `code` / `message`，不要只看「失败」两个字。

## 401 Unauthorized

- 错误码 `invalid_api_key`：Key 没带、带错或过期。
- Header 格式应为 `Authorization: Bearer <token>`，不要漏 `Bearer`。
- Key 若有效但仍报 401，先确认它没有被吊销。

## 403 Forbidden

- 错误码 `model_not_authorized`：Key 有效，但分组或令牌没有该模型的权限。
- 处理：换到有权限的令牌，或在控制台给该分组开放这个模型。
- 403 不是余额问题——余额不足返回的是 429 `insufficient_quota`。

## 404 Not Found

- `base_url` 少了 `/v1`（OpenAI 兼容接口都在 `/v1` 下；异步图片是 `/async/v1`，见下文）。
- 模型名写错，或用了上游原名。
- 公开名正确仍报 `model_not_found`：该模型可能还没配价格，找人工核价。
- 异步任务查不到（`task_not_found`）：任务号写错、不是这个账号提交的，或不是从同一入口提交的。

## 429 Too Many Requests

429 有两种，必须看错误体 `code`：

- `rate_limit_exceeded`：并发或 RPM 超限。降并发，按指数退避重试，不要原地连点。
- `insufficient_quota`：余额或令牌额度耗尽。重试无用，去控制台「我的账单」核对并充值。

## 500 / 502 / 504

**`upstream returned no image`**

上游这次没有返回图片。它不等于内容策略：内容级拒绝会返回 400 并在错误体里带 `finishReason`（如 `IMAGE_RECITATION`、`IMAGE_PROHIBITED_CONTENT`），按提示改提示词即可。不带 `finishReason` 的 `no image` 更像上游空响应，最多重试 1 次，仍失败就带 `request_id` 找人工。

**`invalid b64_json`**

网关把产物链接当成 base64 返回的典型症状。先确认用的是 `/v1/images/generations` 端点；仍复现就把 `request_id`、模型名、端点、时间发给人工，不要贴完整 Key。

**502 / 504 上游超时**

`upstream_timeout` 是 504，`upstream_unavailable` 是 502。重试 1 次；持续出现看公告，或带 `request_id` 联系人工。已有 `task_id` 的任务，先查原任务状态，不要重复提交。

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
