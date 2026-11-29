#!/usr/bin/env python3
"""
按模型名推断模型广场的选型字段，产出可直接导入的 SQL。

    python3 model_meta_infer.py --dsn-api http://127.0.0.1:3000 > seed.sql
    python3 model_meta_infer.py --names-file names.txt --format json

推断只负责给出一个可审的初稿：名字里能读出来的东西（出图/视频/工具/全模态）
直接填，读不出来的留空。运营在后台改过的字段不会被覆盖（ON DUPLICATE KEY 只补空）。
"""
import argparse
import json
import re
import sys
import urllib.request

TEXT_CAPS = ["streaming", "function_calling", "system_prompt", "json_mode"]

# 名字 → (输入模态, 输出模态, 能力, 上下文, 最大输出)
RULES = [
    # 工具类：不是对话模型，没有上下文概念
    (r"deepseek-(search|fetch)", ["text"], ["text"], ["web_search"], 0, 0),
    # 图像处理（TextIn）
    (r"^textin-", ["image"], ["image"], [], 0, 0),
    # 视频
    (r"seedance|hailuo-video|hailuo-3|\bt2v\b|i2v|wan\d|ltx|horse|minimax-?h3|kling",
     ["text", "image"], ["video"], [], 0, 0),
    # 图像生成
    (r"seedream|image|flux|nano.?banana|\bmj[-_]|midjourney|dall|gpt-image",
     ["text", "image"], ["image"], [], 0, 0),
    # 全模态
    (r"omni", ["text", "image", "audio", "video"], ["text", "audio"], TEXT_CAPS + ["vision"], 131072, 16384),
    # 向量
    (r"embed", ["text"], ["text"], ["embeddings"], 8192, 0),
]

# 已知系列的上下文与能力补充；按顺序匹配第一个
FAMILY = [
    (r"claude", 200000, 64000, TEXT_CAPS + ["reasoning", "vision", "caching"]),
    (r"gpt-5|gpt-6|^o\d", 400000, 128000, TEXT_CAPS + ["reasoning", "vision", "structured_output"]),
    (r"gpt-4o", 128000, 16384, TEXT_CAPS + ["vision"]),
    (r"deepseek", 256000, 65536, TEXT_CAPS + ["reasoning"]),
    (r"qwen3\.[5-9]|qwen4", 524288, 65536, TEXT_CAPS + ["reasoning", "vision"]),
    (r"gemini", 1000000, 65536, TEXT_CAPS + ["reasoning", "vision"]),
    (r"glm|kimi|moonshot|ernie|doubao", 256000, 32768, TEXT_CAPS + ["reasoning"]),
]


def infer(name: str) -> dict:
    lower = name.lower()
    for pattern, inputs, outputs, caps, ctx, max_out in RULES:
        if re.search(pattern, lower):
            return {
                "input_modalities": inputs,
                "output_modalities": outputs,
                "capabilities": caps,
                "context_length": ctx,
                "max_output_tokens": max_out,
                "tags": _tags(lower, outputs),
            }
    for pattern, ctx, max_out, caps in FAMILY:
        if re.search(pattern, lower):
            return {
                "input_modalities": ["text", "image"] if "vision" in caps else ["text"],
                "output_modalities": ["text"],
                "capabilities": caps,
                "context_length": ctx,
                "max_output_tokens": max_out,
                "tags": _tags(lower, ["text"]),
            }
    return {
        "input_modalities": ["text"],
        "output_modalities": ["text"],
        "capabilities": TEXT_CAPS,
        "context_length": 128000,
        "max_output_tokens": 16384,
        "tags": _tags(lower, ["text"]),
    }


def _tags(lower: str, outputs: list) -> list:
    tags = []
    if "video" in outputs:
        tags.append("视频")
    elif "image" in outputs:
        tags.append("图像")
    if re.search(r"qwen|glm|kimi|doubao|ernie|deepseek", lower):
        tags.append("国产")
    if "reasoning" in lower or re.search(r"r1|thinking", lower):
        tags.append("推理")
    return tags[:2]


def describe(name: str, kind: dict) -> str:
    outputs = kind["output_modalities"]
    if "video" in outputs:
        return f"{name} 视频生成模型，按实际时长与分辨率计费。"
    if "image" in outputs:
        return f"{name} 图像生成模型，按张计费，支持文生图与参考图。"
    if "embeddings" in kind["capabilities"]:
        return f"{name} 向量模型，用于检索与语义匹配。"
    if "web_search" in kind["capabilities"]:
        return f"{name} 检索工具，按调用次数计费，返回带来源的结果。"
    return f"{name} 文本模型，支持流式与函数调用，适合对话与抽取。"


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
        "  context_length INT, max_output_tokens INT",
        ") DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;",
        "",
        "INSERT INTO seed_model_meta VALUES",
        ",\n".join(rows) + ";",
        "",
        "UPDATE models m JOIN seed_model_meta s ON m.model_name = s.model_name",
        "SET m.description = IF(m.description IS NULL OR m.description = '', s.description, m.description),",
        "    m.tags = IF(m.tags IS NULL OR m.tags = '', s.tags, m.tags),",
        "    m.input_modalities = IF(m.input_modalities IS NULL OR m.input_modalities = '', s.input_modalities, m.input_modalities),",
        "    m.output_modalities = IF(m.output_modalities IS NULL OR m.output_modalities = '', s.output_modalities, m.output_modalities),",
        "    m.capabilities = IF(m.capabilities IS NULL OR m.capabilities = '', s.capabilities, m.capabilities),",
        "    m.context_length = IF(m.context_length IS NULL OR m.context_length = 0, s.context_length, m.context_length),",
        "    m.max_output_tokens = IF(m.max_output_tokens IS NULL OR m.max_output_tokens = 0, s.max_output_tokens, m.max_output_tokens),",
        "    m.updated_time = UNIX_TIMESTAMP()",
        "WHERE m.deleted_at IS NULL;",
        "",
        "INSERT INTO models (model_name, description, tags, input_modalities,",
        "  output_modalities, capabilities, context_length, max_output_tokens,",
        "  status, sync_official, created_time, updated_time)",
        "SELECT s.model_name, s.description, s.tags, s.input_modalities,",
        "  s.output_modalities, s.capabilities, s.context_length, s.max_output_tokens,",
        "  1, 1, UNIX_TIMESTAMP(), UNIX_TIMESTAMP()",
        "FROM seed_model_meta s",
        "WHERE NOT EXISTS (",
        "  SELECT 1 FROM models m WHERE m.model_name = s.model_name AND m.deleted_at IS NULL",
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
        print(json.dumps([{"model_name": n, **infer(n)} for n in names], ensure_ascii=False, indent=1))
    else:
        print(emit_sql(sorted(names)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
