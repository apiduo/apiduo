#!/usr/bin/env python3
"""
按模型名推断模型广场的选型字段，产出可直接导入的 SQL。

    python3 model_meta_infer.py --dsn-api http://127.0.0.1:3000 > seed.sql
    python3 model_meta_infer.py --names-file names.txt --format json

推断只负责给出一个可审的初稿：名字里能读出来的东西（出图/视频/工具/全模态）直接填，
读不出来的留空（context_length / max_output_tokens 为 0），运营在后台改过的字段不会被覆盖
（先 UPDATE 只补空，再 INSERT 不存在的）。
"""
import argparse
import json
import re
import sys
import urllib.request

TEXT_CAPS = ["streaming", "function_calling", "system_prompt", "json_mode"]

# 名字 → 类型；按顺序匹配第一个。每项是 (pattern, 字段)。
# 媒体/音频/工具按名字分得清，先于对话系列匹配；上下文长度只对能确认的系列给出，
# 给不出就是 0（广场不显示 Context，也不编数字）。
RULES = [
    # 语音合成（TTS）
    (r"tts|speech-|cosyvoice|seed[-_]audio", {
        "input_modalities": ["text"], "output_modalities": ["audio"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["语音合成"],
    }),
    # 语音识别（ASR）
    (r"whisper|transcribe|^asr", {
        "input_modalities": ["audio"], "output_modalities": ["text"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["语音识别"],
    }),
    # 实时语音 / 音频对话
    (r"realtime|^gpt-audio|audio-preview", {
        "input_modalities": ["text", "audio"], "output_modalities": ["text", "audio"],
        "capabilities": ["streaming", "function_calling"],
        "context_length": 128000, "max_output_tokens": 16384,
        "tags": ["语音"],
    }),
    # 3D 生成（混元 3D）
    (r"hy-3d", {
        "input_modalities": ["text", "image"], "output_modalities": ["file"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["3D"],
    }),
    # 音乐生成
    (r"suno_music", {
        "input_modalities": ["text"], "output_modalities": ["audio"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["音乐"],
    }),
    (r"suno_lyrics", {
        "input_modalities": ["text"], "output_modalities": ["text"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["音乐"],
    }),
    # 图像编辑 / 抠图：输入图 → 输出图
    (r"cutout|flux-precise-edit", {
        "input_modalities": ["text", "image"], "output_modalities": ["image"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["图像编辑"],
    }),
    # 图像生成
    (r"seedream|flux|nano.?banana|midjourney|\bmj[-_]|^mj-v|dall|gpt-image|image|grok-imagine|hy-image|normal_hd|pro_hd", {
        "input_modalities": ["text", "image"], "output_modalities": ["image"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["图像"],
    }),
    # 带视频输入理解的对话模型（混元 vision-video），要在视频生成规则之前
    (r"vision-video", {
        "input_modalities": ["text", "image", "video"], "output_modalities": ["text"],
        "capabilities": ["streaming", "function_calling", "vision"],
        "context_length": 256000, "max_output_tokens": 32768,
        "tags": ["视频理解"],
    }),
    # 视频生成
    (r"seedance|happyhorse|happywan|kling|sora|minimax-h3|wan\d|hy-video|yt-video|video|t2v|i2v|r2v|horse|ltx", {
        "input_modalities": ["text", "image"], "output_modalities": ["video"],
        "capabilities": [], "context_length": 0, "max_output_tokens": 0,
        "tags": ["视频"],
    }),
    # 向量
    (r"embed", {
        "input_modalities": ["text"], "output_modalities": ["text"],
        "capabilities": ["embeddings"], "context_length": 8192, "max_output_tokens": 0,
        "tags": ["向量"],
    }),
    # 全模态
    (r"omni", {
        "input_modalities": ["text", "image", "audio", "video"],
        "output_modalities": ["text", "audio"],
        "capabilities": TEXT_CAPS + ["vision"],
        "context_length": 131072, "max_output_tokens": 16384,
        "tags": ["全模态"],
    }),
]

# 对话系列：pattern → (上下文, 最大输出, 能力, 输入模态)
FAMILY = [
    (r"^claude", 200000, 64000, TEXT_CAPS + ["reasoning", "vision", "caching"], ["text", "image"]),
    (r"^gpt-6", 1000000, 200000, TEXT_CAPS + ["reasoning", "vision", "structured_output"], ["text", "image"]),
    (r"^gpt-5", 400000, 128000, TEXT_CAPS + ["reasoning", "vision", "structured_output"], ["text", "image"]),
    (r"^gpt-4\.1", 1047576, 32768, TEXT_CAPS + ["vision"], ["text", "image"]),
    (r"^gpt-4\.5", 128000, 16384, TEXT_CAPS + ["vision"], ["text", "image"]),
    (r"^gpt-4-32k", 32768, 4096, TEXT_CAPS, ["text"]),
    (r"^gpt-4-turbo|^gpt-4-0125|^gpt-4-1106|^gpt-4-vision", 128000, 4096, TEXT_CAPS + ["vision"], ["text", "image"]),
    (r"^gpt-4o|^gpt-chat-latest", 128000, 16384, TEXT_CAPS + ["vision"], ["text", "image"]),
    (r"^gpt-4($|-)", 8192, 4096, TEXT_CAPS, ["text"]),
    (r"^gpt-3\.5", 16385, 4096, TEXT_CAPS, ["text"]),
    (r"^o\d", 200000, 100000, ["streaming", "function_calling", "system_prompt", "reasoning", "vision"], ["text", "image"]),
    (r"^codex-mini", 200000, 100000, TEXT_CAPS + ["reasoning"], ["text"]),
    (r"^deepseek", 256000, 65536, TEXT_CAPS + ["reasoning"], ["text"]),
    (r"^gemini|/gemini", 1000000, 65536, TEXT_CAPS + ["reasoning", "vision"], ["text", "image"]),
    (r"^qwen3\.[5-9]|^qwen4", 524288, 65536, TEXT_CAPS + ["reasoning", "vision"], ["text", "image"]),
    (r"^doubao", 256000, 32768, TEXT_CAPS + ["reasoning", "vision"], ["text", "image"]),
    (r"^glm|^kimi|^moonshot|^ernie|^hunyuan|^hy[34]", 256000, 32768, TEXT_CAPS + ["reasoning"], ["text"]),
    (r"^grok", 256000, 32768, TEXT_CAPS + ["reasoning", "vision"], ["text", "image"]),
    (r"^minimax-m", 204800, 65536, TEXT_CAPS + ["reasoning"], ["text"]),
    (r"gpt-oss", 131072, 32768, TEXT_CAPS + ["reasoning"], ["text"]),
]


def infer(name: str) -> dict:
    lower = name.lower()

    # 检索工具：联网搜索 / 网页抓取
    if re.search(r"deepseek-(search|fetch)|yuanbao-(search|fetch)", lower):
        fetch = "fetch" in lower
        return {
            "input_modalities": ["text", "file"] if fetch else ["text"],
            "output_modalities": ["text"],
            "capabilities": ["web_search"],
            "context_length": 0,
            "max_output_tokens": 0,
            "tags": ["网页抓取"] if fetch else ["联网搜索"],
            "kind": "tool",
        }

    # 视觉理解分支：混元 vision / youtu-vita / computer-use（vision-video 留给 RULES）
    if re.search(r"hunyuan.*vision|hy-vision|youtu-vita", lower) and "vision-video" not in lower:
        return {
            "input_modalities": ["text", "image"],
            "output_modalities": ["text"],
            "capabilities": TEXT_CAPS + ["reasoning", "vision"],
            "context_length": 256000 if "hunyuan" in lower or "hy-" in lower else 0,
            "max_output_tokens": 32768 if "hunyuan" in lower or "hy-" in lower else 0,
            "tags": ["视觉"],
            "kind": "model",
        }
    if re.search(r"computer-use", lower):
        return {
            "input_modalities": ["text", "image"],
            "output_modalities": ["text"],
            "capabilities": ["streaming", "function_calling"],
            "context_length": 0,
            "max_output_tokens": 0,
            "tags": ["Agent"],
            "kind": "model",
        }
    if re.search(r"^hy-mt", lower):
        return {
            "input_modalities": ["text"],
            "output_modalities": ["text"],
            "capabilities": TEXT_CAPS,
            "context_length": 0,
            "max_output_tokens": 0,
            "tags": ["翻译"],
            "kind": "model",
        }

    # 重排模型：输入文本返回相关性分数，没有生成模态
    if "rerank" in lower:
        return {
            "input_modalities": ["text"],
            "output_modalities": ["text"],
            "capabilities": [],
            "context_length": 0,
            "max_output_tokens": 0,
            "tags": ["重排"],
            "kind": "model",
        }
    # 秘塔 AI 搜索：带联网搜索能力的问答模型
    if lower.startswith("metaso"):
        thinking = "thinking" in lower
        return {
            "input_modalities": ["text"],
            "output_modalities": ["text"],
            "capabilities": ["streaming", "web_search"] + (["reasoning"] if thinking else []),
            "context_length": 0,
            "max_output_tokens": 0,
            "tags": ["联网搜索", "推理"] if thinking else ["联网搜索"],
            "kind": "model",
        }
    # 讯飞星火 X 系列：1M 上下文、文本进文本出
    if re.search(r"^spark-x", lower):
        return {
            "input_modalities": ["text"],
            "output_modalities": ["text"],
            "capabilities": TEXT_CAPS + ["reasoning"],
            "context_length": 1000000,
            "max_output_tokens": 0,
            "tags": ["推理"],
            "kind": "model",
        }
    # 智谱 GLM-V 视觉档（glm-5v-turbo）
    if re.search(r"^glm-\d+(?:\.\d+)?v", lower):
        return {
            "input_modalities": ["text", "image"],
            "output_modalities": ["text"],
            "capabilities": TEXT_CAPS + ["reasoning", "vision"],
            "context_length": 256000,
            "max_output_tokens": 32768,
            "tags": ["视觉"],
            "kind": "model",
        }

    for pattern, cfg in RULES:
        if re.search(pattern, lower):
            return {**cfg, "kind": "model"}

    for pattern, ctx, max_out, caps, inputs in FAMILY:
        if re.search(pattern, lower):
            return {
                "input_modalities": inputs,
                "output_modalities": ["text"],
                "capabilities": caps,
                "context_length": ctx,
                "max_output_tokens": max_out,
                "tags": _tags(lower, ["text"], caps),
                "kind": "model",
            }

    # 认不出系列的对话模型：模态与协议能力是确定的，上下文与标签留空。
    return {
        "input_modalities": ["text"],
        "output_modalities": ["text"],
        "capabilities": TEXT_CAPS,
        "context_length": 0,
        "max_output_tokens": 0,
        "tags": [],
        "kind": "model",
    }


def _tags(lower: str, outputs: list, caps: list) -> list:
    tags = []
    if "video" in outputs:
        tags.append("视频")
    elif "image" in outputs:
        tags.append("图像")
    if re.search(r"qwen|glm|kimi|doubao|ernie|deepseek|hunyuan|hy[34]|minimax|mimo", lower):
        tags.append("国产")
    if "reasoning" in caps:
        tags.append("推理")
    return tags[:2]


def describe(name: str, kind: dict) -> str:
    outputs = kind["output_modalities"]
    caps = kind["capabilities"]
    tags = kind.get("tags") or []
    if kind.get("kind") == "tool":
        if "fetch" in name.lower():
            return f"{name} 网页抓取工具，给定 URL 返回正文与元数据，按调用次数计费。"
        return f"{name} 联网搜索工具，输入查询返回带来源的实时结果，按调用次数计费。"
    if "3D" in tags:
        return f"{name} 3D 生成模型，输入文本或图片输出 3D 模型文件。"
    if outputs == ["audio"]:
        if "音乐" in tags:
            return f"{name} 音乐生成模型，按生成片段计费。"
        return f"{name} 语音合成模型，输入文本输出音频，按合成时长计费。"
    if outputs == ["video"]:
        return f"{name} 视频生成模型，支持文生视频与图生视频，按实际时长与分辨率计费。"
    if outputs == ["image"]:
        if "图像编辑" in tags:
            return f"{name} 图像编辑模型，按张计费，支持参考图与局部处理。"
        return f"{name} 图像生成模型，按张计费，支持文生图与参考图。"
    if "重排" in tags:
        return f"{name} 重排模型，输入查询与候选文档输出相关性分数。"
    if "embeddings" in caps:
        return f"{name} 向量模型，用于检索与语义匹配。"
    if kind["input_modalities"] == ["audio"]:
        return f"{name} 语音识别模型，输入音频输出文本。"
    if "全模态" in tags:
        return f"{name} 全模态模型，支持文本、图像、音频与视频输入并输出文本与音频。"
    if "audio" in kind["input_modalities"]:
        return f"{name} 实时语音对话模型，支持文本与音频输入并输出文本与音频。"
    if "联网搜索" in tags:
        return f"{name} 联网搜索问答模型，直接返回带来源的答案，按调用次数计费。"
    if "web_search" in caps:
        return f"{name} 检索工具，按调用次数计费，返回带来源的结果。"
    if "vision" in caps:
        return f"{name} 多模态对话模型，支持图文输入与流式输出。"
    return f"{name} 文本对话模型，支持流式与函数调用，适合对话与抽取。"


# Vendor names must match the `vendors.name` rows of the deployment.
# A missing vendor row simply leaves vendor_id empty (LEFT JOIN + IF).
VENDOR_RULES = [
    (r"^claude", "Anthropic"),
    (r"^(gpt|o\d+($|-)|codex-mini|computer-use-preview|dall-e|whisper|tts-|text-embedding-(3|ada)|sora|ad/gpt-image)", "OpenAI"),
    (r"^(gemini|nano-banana|google/|ad/gemini)", "Google"),
    (r"^deepseek", "DeepSeek"),
    (r"^(qwen|qwq|text-embedding-v|gte-rerank|wan\d)|cosyvoice", "阿里巴巴"),
    (r"^(doubao|seedream|seedance|seed[-_]audio|jimeng)", "字节跳动"),
    (r"^glm", "智谱"),
    (r"^(kimi|moonshot)", "Moonshot"),
    (r"^(minimax|speech-)", "MiniMax"),
    (r"^grok", "xAI"),
    (r"^kling", "快手"),
    (r"^(hunyuan|hy\d|hy-|youtu|yt-|yuanbao)", "腾讯"),
    (r"^spark", "讯飞"),
    (r"^step", "StepFun"),
]


def infer_vendor(name: str):
    lower = name.lower()
    for pattern, vendor in VENDOR_RULES:
        if re.search(pattern, lower):
            return vendor
    return None


def esc(value):
    if value is None:
        return "NULL"
    if isinstance(value, (int, float)):
        return str(value)
    return "'" + str(value).replace("\\", "\\\\").replace("'", "''") + "'"


def emit_sql(names: list) -> str:
    """生成幂等 SQL。

    不能用 ON DUPLICATE KEY：models 的唯一索引是 (model_name, deleted_at)，
    未删除行的 deleted_at 是 NULL，MySQL 里 NULL 互不相等，索引不生效，
    重复执行会插入重复行（实测 50 条变成 150 条）。因此拆成
    「临时表 → UPDATE 只补空 → INSERT WHERE NOT EXISTS」。
    """
    rows = []
    for name in names:
        kind = infer(name)
        rows.append(
            "(" + ", ".join([
                esc(name),
                esc(describe(name, kind)),
                esc(",".join(kind["tags"])),
                esc(",".join(kind["input_modalities"])),
                esc(",".join(kind["output_modalities"])),
                esc(",".join(kind["capabilities"])),
                str(kind["context_length"]),
                str(kind["max_output_tokens"]),
                esc(kind["kind"]),
                esc(infer_vendor(name)),
            ]) + ")"
        )

    lines = [
        "-- 模型广场元数据初稿（按模型名推断，供运营审核）",
        "-- 幂等：先 UPDATE 只补空，再 INSERT 不存在的。不要改成 ON DUPLICATE KEY",
        "-- —— models 的唯一索引含 deleted_at，NULL 互不相等，会插重复行。",
        "-- 导入时必须带字符集参数，否则中文变乱码：",
        "--   mysql --default-character-set=utf8mb4 <db> < seed.sql",
        "",
        "CREATE TEMPORARY TABLE seed_model_meta (",
        "  model_name VARCHAR(128) PRIMARY KEY,",
        "  description TEXT, tags VARCHAR(255), input_modalities VARCHAR(64),",
        "  output_modalities VARCHAR(64), capabilities VARCHAR(255),",
        "  context_length INT, max_output_tokens INT, kind VARCHAR(16),",
        "  vendor_name VARCHAR(128)",
        ") DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;",
        "",
        "INSERT INTO seed_model_meta VALUES",
        ",\n".join(rows) + ";",
        "",
        "-- 临时表与业务表的默认排序规则因库而异（general_ci / unicode_ci），用 BINARY 比较避开 1267。",
        "UPDATE models m JOIN seed_model_meta s ON BINARY m.model_name = BINARY s.model_name",
        "LEFT JOIN vendors v ON BINARY v.name = BINARY s.vendor_name",
        "SET m.description = IF(m.description IS NULL OR m.description = '', s.description, m.description),",
        "    m.tags = IF(m.tags IS NULL OR m.tags = '', s.tags, m.tags),",
        "    m.input_modalities = IF(m.input_modalities IS NULL OR m.input_modalities = '', s.input_modalities, m.input_modalities),",
        "    m.output_modalities = IF(m.output_modalities IS NULL OR m.output_modalities = '', s.output_modalities, m.output_modalities),",
        "    m.capabilities = IF(m.capabilities IS NULL OR m.capabilities = '', s.capabilities, m.capabilities),",
        "    m.context_length = IF(m.context_length IS NULL OR m.context_length = 0, s.context_length, m.context_length),",
        "    m.max_output_tokens = IF(m.max_output_tokens IS NULL OR m.max_output_tokens = 0, s.max_output_tokens, m.max_output_tokens),",
        "    m.kind = IF(m.kind IS NULL OR m.kind = '', s.kind, m.kind),",
        "    m.vendor_id = IF((m.vendor_id IS NULL OR m.vendor_id <= 0) AND v.id IS NOT NULL, v.id, m.vendor_id),",
        "    m.updated_time = UNIX_TIMESTAMP()",
        "WHERE m.deleted_at IS NULL;",
        "",
        "INSERT INTO models (model_name, description, tags, input_modalities,",
        "  output_modalities, capabilities, context_length, max_output_tokens,",
        "  kind, vendor_id, status, sync_official, created_time, updated_time)",
        "SELECT s.model_name, s.description, s.tags, s.input_modalities,",
        "  s.output_modalities, s.capabilities, s.context_length, s.max_output_tokens,",
        "  s.kind, v.id, 1, 1, UNIX_TIMESTAMP(), UNIX_TIMESTAMP()",
        "FROM seed_model_meta s",
        "LEFT JOIN vendors v ON BINARY v.name = BINARY s.vendor_name",
        "WHERE NOT EXISTS (",
        "  SELECT 1 FROM models m WHERE BINARY m.model_name = BINARY s.model_name AND m.deleted_at IS NULL",
        ");",
        "",
        "DROP TEMPORARY TABLE seed_model_meta;",
    ]
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--dsn-api", help="从 /api/models 读取可售模型名")
    parser.add_argument("--names-file", help="每行一个模型名")
    parser.add_argument("--format", choices=["sql", "json"], default="sql")
    args = parser.parse_args()

    if args.dsn_api:
        with urllib.request.urlopen(args.dsn_api.rstrip("/") + "/api/models", timeout=15) as r:
            names = [row["model_name"] for row in json.loads(r.read())["data"]]
    elif args.names_file:
        names = [line.strip() for line in open(args.names_file) if line.strip()]
    else:
        names = [line.strip() for line in sys.stdin if line.strip()]

    if args.format == "json":
        print(json.dumps([{"model_name": n, "vendor_name": infer_vendor(n), **infer(n)} for n in names], ensure_ascii=False, indent=1))
    else:
        print(emit_sql(sorted(names)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
