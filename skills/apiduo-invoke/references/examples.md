# 常见调用场景速查

以下 `$CLI` 指 `python3 <SKILL_DIR>/scripts/invoke.py`。

## 1. 选模型与查契约
```bash
$CLI list-models --operation images.generate --limit 10
$CLI list-models --operation chat.completions --keyword deepseek --limit 5
$CLI get-contract --model doubao-seedream-5-0-flash-260915 --operation images.generate
```

## 2. 图片生成 / 改图
```bash
# 文生图（指定尺寸与质量，字段必须在契约 enum/enum_open 允许范围内）
$CLI image --model doubao-seedream-5-0-flash-260915 --prompt "一只在樱花树下的柴犬，日系插画风格" --size 1K --quality low --out-dir ./output

# 一次要 3 张（模型限 n=1 或走异步协议时自动并发 3 个独立任务）
$CLI image --model doubao-seedream-5-0-flash-260915 --prompt "极简主义蓝色陶瓷杯产品图" --n 3 --download --out-dir ./output

# 参考图改图（本地图片自动转 Data URI）
$CLI image --model doubao-seedream-5-0-flash-260915 --prompt "把背景改成雪山" --image ./local_ref.png --out-dir ./output

# 强制走异步图片协议（针对声明了异步契约的模型）
$CLI image --model hailuo-image-01 --prompt "星空下的灯塔" --prefer-async true --budget 300 --out-dir ./output
```

## 3. 视频生成（提交后自动轮询至完成，支持 --budget 自定义超时）
```bash
# 文生视频
$CLI video --model HappyHorse --prompt "一艘小船在日出时分的湖面上缓缓漂流" --duration 5 --ratio 16:9 --out-dir ./output

# 首帧图生视频（本地首帧图自动转 Data URI）
$CLI video --model HappyHorse --prompt "镜头缓慢推进" --first-frame ./first.png --duration 5 --out-dir ./output
```

## 4. 对话 / 原生协议 / 向量 / 重排（通用 call）
```bash
# OpenAI Chat Completions
$CLI chat --model gpt-4o-mini --system "简洁回答" --prompt "解释什么是 ETag" --extra '{"max_tokens": 400}'

# Responses API
$CLI call --model gpt-5-mini --op responses.create --param 'input="用三句话总结量子计算"' --param max_output_tokens=300

# Gemini 原生 generateContent（model_selector=path，body 不带 model）
$CLI call --model gemini-3.1-flash-image-preview --op gemini.generate \
  --param 'contents=[{"role":"user","parts":[{"text":"画一只猫"}]}]' --dry-run

# 带非标准扩展参数（先确认后端上游支持；契约未声明参数不会触发本地拒绝，但上游可能报 400）
$CLI call --model <模型> --op images.generate --json '{"prompt":"测试图","seed":42}' --dry-run
```

## 5. 语音、搜索、抓取
```bash
$CLI speech --model <语音模型> --voice alloy --text "你好，欢迎使用。" --format wav --out-dir ./output
$CLI search --query "WorkBuddy 多模型配置" --count 5
$CLI fetch --url "https://example.com/docs"
```

## 6. 常见问题排查
- 报 `CONTRACT_VALIDATION_FAILED`：stdout JSON 里的 `detail.issues` 列出了具体参数和原因，`detail.params` 列出了该模型契约允许的类型/枚举/上下限，按它改值即可，零扣费。
- 报 `RATE_LIMITED_EXHAUSTED`：网关或上游 RPM/并发窗口限流，稍等再试。
- 报 `TASK_POLL_TIMEOUT` 但退出码为 6：`detail.task_id` 是已经在跑的任务 ID，可用下面命令零成本查当前状态（不会创建新任务）：
  ```bash
  curl -sS -H "Authorization: Bearer $APIDUO_SK_KEY" "$APIDUO_BASE/v1/images/generations/<task_id>"
  ```
