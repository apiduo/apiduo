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

## 模型名

填控制台 / 模型广场里的**公开名**，例如 `deepseek-v4-flash`。不要填上游原名；填错会 404 或 400。

## 常见问题

- **401**：Key 缺失、错误、过期，或分组没有该模型权限。
- **404**：`base_url` 少了 `/v1`，或模型名不存在。
- **429**：并发或额度触发限流；降并发、退避重试，不要原地连点。

## 相关

- 模型与能力
- 常见报错
