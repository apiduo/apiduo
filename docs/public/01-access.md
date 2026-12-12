# 接入与鉴权

apiduo 提供 OpenAI 兼容接口。接入只需要改两处：`base_url` 和 `api_key`。

## Base URL

```
https://jieapi.com/v1
```

- 末尾必须带 `/v1`，少了会 404。
- 以控制台「接入」页显示的地址为准；换入口时先看那一页。

## 鉴权

```
Authorization: Bearer $APIDUO_KEY
```

- Key 在控制台 → 令牌 创建；按用途单独建，不要多人共用一个。
- 只放 Header，不要放 URL query，不要提交到 Git。
- Key 泄露时，先在控制台吊销，再联系人工。

## OpenAI SDK（Python）

```python
from openai import OpenAI
import os

client = OpenAI(
    base_url="https://jieapi.com/v1",
    api_key=os.environ["APIDUO_KEY"],
)

resp = client.chat.completions.create(
    model="deepseek-v4-flash",
    messages=[{"role": "user", "content": "你好"}],
)

print(resp.choices[0].message.content)
```

流式：给 `create()` 加 `stream=True`，按 SSE 逐块读取。

## curl

```bash
curl https://jieapi.com/v1/chat/completions \
  -H "Authorization: Bearer $APIDUO_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}]}'
```

## MCP

MCP 客户端的接入地址是 `https://jieapi.com/mcp`（**不在 `/v1` 下**），鉴权同样用 `Authorization: Bearer $APIDUO_KEY`。可用工具、参数与权限以控制台「MCP」页为准。

## 模型名

填控制台 / 模型广场里的**公开名**，例如 `deepseek-v4-flash`。不要填上游原名；填错会 404 或 400。

## 常见问题

先看 HTTP 状态码，再看错误体里的 `code`：

- **401 / `invalid_api_key`**：Key 没带、带错或过期。
- **403 / `model_not_authorized`**：Key 有效，但所在分组或令牌没有该模型的权限。
- **404 / `model_not_found`**：`base_url` 少了 `/v1`、模型名写错，或该模型尚未配置价格（需人工核价）。
- **429**：按 `code` 分流——`rate_limit_exceeded` 降并发、退避重试；`insufficient_quota` 是余额或令牌额度耗尽，重试无用，去控制台看账单。

## 相关

- 模型与能力
- 常见报错
