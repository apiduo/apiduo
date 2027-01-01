---
name: apiduo-invoke
description: "通过 apiduo 网关调用模型（文本对话、画图/改图、生成视频、语音合成、向量/重排、网页搜索与抓取）的调用型 Skill。基于 /api/apiduo/model-catalog 实时契约做本地预检，自动处理同步/202转异步/原生异步任务轮询，硬防重复扣费。当用户要用 apiduo.cn 模型生成图片/视频/音频、聊天或调用搜索抓取时使用。仅需推理 Key（APIDUO_SK_KEY，sk- 或 sk-coding- 开头），绝不使用管理 PAT。"
---

# Apiduo 模型调用 Skill（调用型 · 契约驱动）

本 Skill 自带可执行 CLI：`scripts/invoke.py`（**纯 Python 标准库**，无需安装第三方依赖，Python 3.10+ 可直接运行）。
所有参数校验、异步轮询、防重复扣费与密钥脱敏都在代码里强制执行。

> 路径约定：下文用 `$SKILL_DIR` 指代本 `SKILL.md` 所在目录（即 `.../skills/apiduo-invoke`）。执行时替换为实际绝对路径，例如本机 Codex 安装后为 `~/.codex/skills/apiduo-invoke`。

## 一、凭证与安全红线（代码硬强制）

1. **只读环境变量 `APIDUO_SK_KEY`**：
   - 接受普通钱包推理 Key（`sk-...`）或 Coding Plan 订阅 Key（`sk-coding-*`）；
   - **严禁** `nap_` 开头的管理 PAT（传了会被代码直接拒绝，退出码 3，错误码 `ADMIN_PAT_FORBIDDEN`）；
   - 严禁在命令行 `--key` 传参（不支持，防止泄漏进 shell 历史/进程列表）、严禁写进脚本文件或回复正文、严禁去服务器 `.env` 或数据库翻找 Key。未配置时提示用户执行 `export APIDUO_SK_KEY="sk-..."` 后重试。
2. **严禁调用管理接口**：本 Skill 只用 `/api/apiduo/model-catalog`（只读契约）与模型推理接口，绝不碰 `/api/apiduo/model-contracts`、`/api/models/*` 写接口、`/api/channel/*`、`/api/option*`。
3. **非交互 `codex exec` 环境变量**：若你是通过 `codex exec` 派生子进程运行，父 shell 的 `export` 不会自动进入子 shell，请在调用时确保子 shell 环境含 `APIDUO_SK_KEY`（如 `-c shell_environment_policy.set.APIDUO_SK_KEY="..."` 或提前写入环境配置）。
4. **禁止擅自重复提交计费任务**：
   - 代码层已内置：同步图片返回 **HTTP 202**（同步桥超时转异步）时自动拿返回的 `task_id` 轮询，**绝不重发 POST**；原生异步只轮询已提交的 `task_id`；
   - POST 遇到 **5xx 绝不自动重发**（防止上游已接单重复扣费）；只有 **429（限流，尚未接单）** 会按 `Retry-After` 指数退避重试（最多 3 次）。
   - 若收到退出码 **6（`TASK_POLL_TIMEOUT`）**，说明任务在服务器后台可能仍在跑：把 `task_id` 报告给用户并询问是否继续等，**禁止**自动重跑生成命令。

## 二、标准工作流（四步）

### 第 1 步：选模型（用户没点名模型时）
用 `list-models` 轻量筛选候选（本地过滤 summary 目录，不会把全量 329KB JSON 灌进上下文）：

```bash
python3 "$SKILL_DIR/scripts/invoke.py" list-models --operation images.generate --limit 8
# 常用 --operation：chat.completions / images.generate / video.ark.create / audio.speech / tools.search / tools.fetch
# 也可加 --tag video 或 --keyword seedream
```

> 若用户环境注入的是 `sk-coding-*` Key：代码会自动在拉目录时改用匿名请求（因为 `model-catalog` 不识别订阅 Key），但**推理时仍带 `sk-coding-*`**。若推理返回 403（套餐模型白名单 `model_not_allowed`），告知用户换套餐支持的模型。

### 第 2 步：查精确参数契约（构造自定义参数前必做）
```bash
python3 "$SKILL_DIR/scripts/invoke.py" get-contract --model <模型名> --operation <操作名>
```
阅读返回的 `params`（`type`/`enum`/`enum_open`/`pattern`/`min`/`max`/`required`/`properties`）和 `required`：
- `enum` 非空且 `enum_open != true`：只能传枚举里的值；
- `enum_open == true`：可传 `enum` 预设档位，或符合 `pattern` 的自定义值（如 `"2048x2048"`）；
- `conditional` 中的参数（如 `temperature`、`top_p`）只在部分渠道生效，非必要不传；代码已内置一次「上游 400 自动剥离 `conditional` 可选参数重试」兜底。
- **区分契约 `source`**：`source == "contract"` 是运营显式为该模型保存收紧后的契约（上限就是该模型真实配置上限）；`source == "template"` 来自协议模板默认值——其中的通用数值上限（例如部分模型 `max_tokens` 显示为 `1073741823`）只是模板防非法值的上限，**不代表该模型真能输出这么多 token**，给用户设置 `max_tokens` 时应按模型常识设合理值（如几百到几千）。

### 第 3 步：执行调用（优先用专用子命令，未覆盖的能力用 `call`）

**画图 / 参考图改图（`image`）**
```bash
python3 "$SKILL_DIR/scripts/invoke.py" image \
  --model doubao-seedream-5-0-flash-260915 \
  --prompt "A serene koi pond at sunset, studio lighting" \
  --size 2048x2048 --n 1 --out-dir ./output
```
- `--n 3` 要 3 张图时：若模型契约限制单次 `n=1` 或模型走异步协议（网关对异步图片 `n>1` 有硬拒绝 `async_image_n_must_be_1`），CLI 会**自动并发提交 N 个独立的 `n=1` 请求/任务**（并发上限 4，最大 `n` 上限 8），部分失败时返回 `status: "partial_success"` 并保留成功图片；
- 参考图：`--image https://...` 或 `--image /本地图片路径.png`（本地文件代码自动转 Data URI）。

**视频生成（`video`，自动异步轮询到终态）**
```bash
python3 "$SKILL_DIR/scripts/invoke.py" video \
  --model HappyHorse \
  --prompt "A small boat drifting across a quiet lake at sunrise" \
  --duration 5 --ratio 16:9 --resolution 720p --budget 900 --out-dir ./output
# 首帧图生视频可加：--first-frame /path/to/frame.png
```

**文本对话（`chat`，非流式）**
```bash
python3 "$SKILL_DIR/scripts/invoke.py" chat \
  --model gpt-4o-mini --system "You are concise." --prompt "用一句话介绍杭州" \
  --extra '{"max_tokens": 300, "temperature": 0.5}'
# --extra 的值需在模型契约允许范围内，否则本地预检会拦截
```

**语音合成（`speech`，自动把二进制音频落盘为文件）**
```bash
python3 "$SKILL_DIR/scripts/invoke.py" speech \
  --model <语音模型> --voice alloy --text "Welcome to the garden" --format mp3 --out-dir ./output
```
返回 JSON 的 `files` 数组里每项含 `path`（本地音频文件绝对路径）、`bytes`、`format`。

**网页搜索 / 网页抓取（`search` / `fetch`）**
```bash
python3 "$SKILL_DIR/scripts/invoke.py" search --query "koi pond care" --count 5
python3 "$SKILL_DIR/scripts/invoke.py" fetch --url "https://example.com/article"
```
（`tools.search`/`tools.fetch` 的 `model_selector` 为 `none`，代码自动剥离 body 中的 `model` 字段。）

**任意其它模型能力 / 原生协议（`call`）**
支持 `responses.create`、`messages.create`、`gemini.generate`、`embeddings.create`、`rerank` 或任何自定义契约参数：
```bash
# 先零成本 dry-run 预检（只拉契约校验，不发推理请求、不扣费）：
python3 "$SKILL_DIR/scripts/invoke.py" call --model <模型名> --op gemini.generate \
  --param 'contents=[{"role":"user","parts":[{"text":"你好"}]}]' --dry-run

# 确认 ok=true 后正式执行（去掉 --dry-run）：
python3 "$SKILL_DIR/scripts/invoke.py" call --model <模型名> --op responses.create \
  --param 'input="写一首关于秋天的短诗"' --param max_output_tokens=200
```

### 第 4 步：判读输出并交付给用户

所有命令 stdout 输出**单行 JSON**：
- 成功：`{"ok": true, "status": "succeeded", ...}`，退出码 `0`；
  - 图片：`urls`（图片 URL 或已解码保存的本地 PNG 路径列表）、`artifacts`（明细）、`out_dir`；加 `--download` 可把 URL 图片也下载到本地；
  - 视频：`urls`（`content.video_url` 等提取出的视频链接）与 `task_id`；
  - 文本对话：`text`（提取好的助手回复文本）以及 `raw`（已去掉超长 base64 的原始响应）；
  - 语音/文件产物：`files` 数组里每项含 `path`（已保存到本地的文件绝对路径）、`bytes`、`format`。
- 失败：`{"ok": false, "code": "<稳定错误码>", "error": "<已脱敏原因>", "detail": {...}}`（所有 `ok:false` 的输出都保证带 `code` 和 `error`）。
- `--dry-run` 预演：返回 `"dry_run": true`；通过时 `"ok": true` 退出码 `0`（含 `method`/`url`/`body`/`issues:[]`）；拦截时 `"ok": false` 退出码 `4`，同时给出 `code:"CONTRACT_VALIDATION_FAILED"`、`error`，非法明细同时位于顶层 `issues` 与 `detail.issues`（方便直接读取）。

| 退出码 / 常见 code | 含义 | 你（Agent）该怎么做 |
|---|---|---|
| `4` `CONTRACT_VALIDATION_FAILED` | 本地契约预检拦截（枚举越界、缺必填、类型错、异步 `n>1` 等），**零扣费** | 读 `detail.issues` 修正参数后重发；如果是用户指定的值超出契约，告诉用户可选范围并给替代方案 |
| `4` `MODEL_NOT_IN_CATALOG` / `OPERATION_NOT_SUPPORTED` | 模型不在可见目录或不支持该操作 | 换用 `list-models` 查到的合适模型（先征得用户同意） |
| `3` `AUTH_INVALID_TOKEN` (401) / `MISSING_API_KEY` | Key 缺失/无效/过期/欠费 | 提示用户检查 `APIDUO_SK_KEY`（绝不打印 Key） |
| `3` `FORBIDDEN_SCOPE_OR_PLAN` (403) | 分组无权或 Coding Plan 套餐模型白名单不允许 | 告知用户套餐/权限限制，建议换套餐内模型，换模型前先征得同意 |
| `8` `RATE_LIMITED_EXHAUSTED` (429) | 限流退避 3 次后仍 429 | 告知用户当前限流，建议稍等 30–60 秒再试，不要死循环 |
| `2` `GATEWAY_SERVER_ERROR` (5xx) | 网关/上游故障（POST 未自动重试） | 告知用户上游暂时异常；如用户要求重试再手动重发 |
| `5` `TASK_TERMINAL_FAILURE` | 异步任务终态失败（含图片 HTTP 200 + `status:"failure"`），结算已退款/结算已完成 | 报告 `detail.error.message`，**不自动重提**；用户确认重试才重新发新任务 |
| `6` `TASK_POLL_TIMEOUT` | 超过轮询预算仍在跑 | 把 `detail.task_id` 与 `detail.poll_url` 给用户，询问是否继续轮询，**绝不重发 POST** |

## 四、深入参考

需要核对网关侧返回包络、同步桥 202、状态词表、各协议响应结构等完整细节时，阅读本目录下：
- `references/rules.md`：完整的调用规则说明（源码与线上实测校准）
- `references/examples.md`：常见场景命令示例速查

## 五、自检与测试

开发者自检（零网络、零扣费单元测试，覆盖契约校验、防重发、异步轮询、扇出、凭证脱敏）：
```bash
python3 "$SKILL_DIR/tests/test_invoke.py"
```
