#!/usr/bin/env python3
"""Apiduo 调用型 Skill CLI（统一入口，纯标准库）。

命令（全部输出单行 JSON，成功 ok=true，失败 ok=false 并给出稳定 code，不打印完整密钥）：

  list-models      从 model-catalog 列出可用候选模型（summary 轻量筛选）
  get-contract     查看某模型的完整参数契约（parameters/required/path/method/async 摘要）
  call             任意 operation 的契约驱动通用调用（支持 --param k=v / --json 文件或字符串 / --dry-run）
  image            图片生成/参考图改图（支持 --n 多张：按契约上限并发拆成多个独立任务）
  video            视频生成（异步任务提交+轮询到终态）
  chat             文本对话（非流式，稳定输出 choices 文本）
  speech           语音合成（保存为本地音频文件）
  search           网页搜索（tools.search，自动处理 model_selector=none 不传 model）
  fetch            网页抓取（tools.fetch）

凭证与环境变量：
  APIDUO_SK_KEY    推理 Key（必填于实际调用；sk-... 或 sk-coding-*；严禁 nap_ 管理 PAT）
  APIDUO_BASE      网关根地址（默认 https://apiduo.cn）

退出码：
  0 成功 | 1 参数/用法错误 | 2 网关 5xx 或网络错误 | 3 鉴权/权限/套餐限制 (401/403/nap_) | 4 本地契约预检或模型不可用 | 5 任务终态失败 | 6 轮询超时（任务仍在跑） | 7 并发冲突 409 | 8 限流重试耗尽 429
"""

from __future__ import annotations

import argparse
import json
import os
import sys
from typing import Any

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from apiduo_invoke.catalog import CatalogClient, pick_operation  # noqa: E402
from apiduo_invoke.errors import SkillError, redact  # noqa: E402
from apiduo_invoke.runner import InvocationRunner, file_to_data_uri  # noqa: E402
from apiduo_invoke.transport import Transport  # noqa: E402
from apiduo_invoke.validate import preflight_fixes, validate_request  # noqa: E402


def emit(obj: dict[str, Any]) -> None:
    print(json.dumps(obj, ensure_ascii=False, default=_json_default))


def _json_default(o: Any) -> Any:
    if isinstance(o, bytes):
        return f"<{len(o)} bytes>"
    return str(o)


def parse_kv(items: list[str] | None) -> dict[str, Any]:
    out: dict[str, Any] = {}
    for it in items or []:
        if "=" not in it:
            raise SkillError("INVALID_PARAM_SYNTAX", f"--param expects key=value, got '{it}'", exit_code=1)
        k, raw = it.split("=", 1)
        k = k.strip()
        if not k:
            raise SkillError("INVALID_PARAM_KEY", f"empty parameter name in '{it}'", exit_code=1)
        # Smart value parsing: JSON literals (numbers, booleans, arrays, objects) become typed JSON values.
        try:
            val = json.loads(raw)
        except json.JSONDecodeError:
            val = raw
        out[k] = val
    return out


def load_json_arg(raw: str | None) -> dict[str, Any]:
    if not raw:
        return {}
    s = raw.strip()
    if s.startswith("@"):
        fp = s[1:]
        try:
            obj = json.load(open(fp, encoding="utf-8"))
        except Exception as e:
            raise SkillError("JSON_FILE_READ_ERROR", f"cannot read JSON file '{fp}': {e}", exit_code=1)
        if not isinstance(obj, dict):
            raise SkillError("JSON_NOT_OBJECT", f"JSON file '{fp}' must contain an object", exit_code=1)
        return obj
    if os.path.isfile(s) and not s.startswith("{"):
        obj = json.load(open(s, encoding="utf-8"))
        if not isinstance(obj, dict):
            raise SkillError("JSON_NOT_OBJECT", "JSON file must contain an object", exit_code=1)
        return obj
    try:
        obj = json.loads(s)
    except json.JSONDecodeError as e:
        raise SkillError("INVALID_JSON_ARG", f"--json value is not valid JSON: {e}", exit_code=1)
    if not isinstance(obj, dict):
        raise SkillError("JSON_NOT_OBJECT", "--json must decode to a JSON object", exit_code=1)
    return obj


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(prog="invoke.py", description="Apiduo contract-driven inference Skill CLI (sk- keys only)")
    p.add_argument("--base", default=os.environ.get("APIDUO_BASE", "https://apiduo.cn"), help="Gateway base URL (default: $APIDUO_BASE or https://apiduo.cn)")
    p.add_argument("--timeout", type=float, default=150.0, help="HTTP read timeout seconds for submit (default 150)")
    sub = p.add_subparsers(dest="cmd", required=True)

    # list-models
    lm = sub.add_parser("list-models", help="List candidate models from model-catalog (lightweight local filtering)")
    lm.add_argument("--operation", default="", help="Filter by contract operation, e.g. images.generate, chat.completions, video.ark.create")
    lm.add_argument("--tag", default="", help="Filter by tag, e.g. image, video, vision")
    lm.add_argument("--keyword", default="", help="Keyword in model name / description / tags")
    lm.add_argument("--limit", type=int, default=20)
    lm.add_argument("--refresh", action="store_true", help="Bypass local catalog cache")

    # get-contract
    gc = sub.add_parser("get-contract", help="Show exact parameter contract for a model (required before crafting custom calls)")
    gc.add_argument("--model", required=True)
    gc.add_argument("--operation", default="", help="Optional specific operation to inspect (otherwise all)")
    gc.add_argument("--full", action="store_true", help="Print complete raw catalog item")
    gc.add_argument("--refresh", action="store_true")

    # Common invocation flags helper
    def add_common(sp: argparse.ArgumentParser, with_out: bool = True) -> None:
        sp.add_argument("--model", required=True)
        sp.add_argument("--out-dir", default=os.environ.get("APIDUO_OUT_DIR", "./output/apiduo"))
        sp.add_argument("--budget", type=float, default=None, help="Max seconds to wait for async task (default image=300, video=900)")
        if with_out:
            sp.add_argument("--download", action="store_true", help="Download artifact URLs to local out-dir as well")

    # call (generic)
    c = sub.add_parser("call", help="Call any catalog operation with contract pre-validation")
    add_common(c)
    c.add_argument("--op", required=True, help="operation name, e.g. images.generate, chat.completions, responses.create, gemini.generate, tools.search")
    c.add_argument("--param", action="append", default=[], help="key=value (values auto-parsed as JSON numbers/bools/arrays when valid), repeatable")
    c.add_argument("--json", default="", help="JSON object string, path to JSON file, or @file.json merged into request params")
    c.add_argument("--prefer-async", choices=["true", "false"], default=None)
    c.add_argument("--dry-run", action="store_true", help="ONLY run contract validation and print the would-be request URL/body; never sends the inference request")
    c.add_argument("--no-cond-retry", action="store_true", help="Disable automatic single removal of conditional optional params on upstream HTTP 400")

    # image
    im = sub.add_parser("image", help="Generate images (sync or async contract-driven, concurrent fanout when n exceeds per-task limit)")
    add_common(im)
    im.add_argument("--prompt", required=True)
    im.add_argument("--n", type=int, default=1)
    im.add_argument("--size", default=None)
    im.add_argument("--quality", default=None)
    im.add_argument("--response-format", default=None, choices=["url", "b64_json"])
    im.add_argument("--image", action="append", default=[], help="Reference image URL, data URI, or local file path (converted to data URI); repeatable")
    im.add_argument("--prefer-async", choices=["true", "false"], default=None)
    im.add_argument("--extra", default="", help="Extra JSON object merged into each request")
    im.add_argument("--dry-run", action="store_true", help="Validate only, print planned request bodies, never send")

    # video
    vd = sub.add_parser("video", help="Generate video (async Ark protocol)")
    add_common(vd)
    vd.add_argument("--prompt", default="")
    vd.add_argument("--duration", type=int, default=None)
    vd.add_argument("--ratio", default=None, help="Aspect ratio, e.g. 16:9, 9:16")
    vd.add_argument("--resolution", default=None, help="Resolution preset supported by model, e.g. 720p, 1080p")
    vd.add_argument("--first-frame", default=None, help="First frame image URL / data URI / local file")
    vd.add_argument("--ref-image", action="append", default=[], help="Reference image URL(s), repeatable")
    vd.add_argument("--extra", default="")
    vd.add_argument("--dry-run", action="store_true")

    # chat
    ch = sub.add_parser("chat", help="Chat completion (non-streaming)")
    add_common(ch, with_out=False)
    ch.add_argument("--prompt", default="")
    ch.add_argument("--system", default=None)
    ch.add_argument("--messages-json", default="", help="Explicit OpenAI messages JSON array")
    ch.add_argument("--extra", default="", help="Extra params JSON (e.g. {\"temperature\":0.7,\"max_tokens\":512})")
    ch.add_argument("--dry-run", action="store_true")

    # speech
    sp = sub.add_parser("speech", help="Text-to-speech synthesis")
    add_common(sp, with_out=False)
    sp.add_argument("--text", required=True)
    sp.add_argument("--voice", required=True)
    sp.add_argument("--format", default="mp3", choices=["mp3", "opus", "aac", "flac", "wav", "pcm", "ogg"])
    sp.add_argument("--speed", type=float, default=None)
    sp.add_argument("--extra", default="")

    # search & fetch
    se = sub.add_parser("search", help="Web search via tools.search (no model field sent)")
    se.add_argument("--query", required=True)
    se.add_argument("--count", type=int, default=None)
    se.add_argument("--model", default="deepseek-search", help="Catalog entry to read contract from (routing model is fixed by endpoint)")
    se.add_argument("--out-dir", default=os.environ.get("APIDUO_OUT_DIR", "./output/apiduo"))

    fe = sub.add_parser("fetch", help="Web page fetch via tools.fetch (no model field sent)")
    fe.add_argument("--url", required=True)
    fe.add_argument("--model", default="deepseek-fetch", help="Catalog entry to read contract from")
    fe.add_argument("--out-dir", default=os.environ.get("APIDUO_OUT_DIR", "./output/apiduo"))

    return p


def _dry_run_plan(runner: InvocationRunner, model: str, op_name: str, params: dict[str, Any], prefer_async: bool | None) -> dict[str, Any]:
    item = runner.catalog.get_item(model)
    op = pick_operation(item, op_name, prefer_async=prefer_async)
    body = dict(params)
    selector = op.get("model_selector") or "body"
    if selector == "body":
        body["model"] = model
    body, notes = preflight_fixes(op, body)
    issues = validate_request(op, body)
    url = runner._build_url(op, model, body)
    ok = not issues
    plan = {
        "ok": ok,
        "dry_run": True,
        "method": op.get("method") or "POST",
        "url": url,
        "operation": op.get("operation"),
        "async": bool(op.get("async")),
        "model_selector": selector,
        "source": op.get("source"),
        "body": body,
        "issues": issues,
    }
    if not ok:
        plan["code"] = "CONTRACT_VALIDATION_FAILED"
        plan["error"] = f"request violates model contract ({len(issues)} issue(s)) — rejected locally before any billing"
        plan["detail"] = {"issues": issues, "params": op.get("params"), "source": op.get("source")}
    if notes:
        plan["preflight_notes"] = notes
    return plan


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    key = (os.environ.get("APIDUO_SK_KEY") or "").strip()
    transport = Transport(args.base, key, timeout=args.timeout)
    catalog = CatalogClient(transport, key)
    runner = InvocationRunner(transport, catalog)

    # For read-only catalog commands, key is optional (anonymous allowed).
    # Still forbid nap_ anywhere (even if someone accidentally exported APIDUO_PAT into APIDUO_SK_KEY).
    if key.startswith("nap_"):
        emit({"ok": False, "code": "ADMIN_PAT_FORBIDDEN", "error": "APIDUO_SK_KEY is an admin PAT (nap_...); inference Skill only accepts sk- inference keys."})
        return 3

    try:
        if args.cmd == "list-models":
            items = catalog.list_summary(operation=args.operation, tag=args.tag, keyword=args.keyword, limit=args.limit, force_refresh=args.refresh)
            emit({"ok": True, "count": len(items), "items": items, "base": transport.base_url})
            return 0

        if args.cmd == "get-contract":
            item = catalog.get_item(args.model, force_refresh=args.refresh)
            if args.full:
                emit({"ok": True, "model_name": item.get("model_name"), "item": item})
                return 0
            ops = item.get("operations") or []
            if args.operation:
                ops = [o for o in ops if o.get("operation") == args.operation]
                if not ops:
                    raise SkillError("OPERATION_NOT_SUPPORTED", f"model '{args.model}' has no operation '{args.operation}'", exit_code=4)
            summary_ops = []
            for o in ops:
                params_out: dict[str, Any] = {}
                for k, p in (o.get("params") or {}).items():
                    params_out[k] = {kk: vv for kk, vv in p.items() if kk in ("type", "item_type", "enum", "enum_open", "pattern", "min", "max", "min_chars", "max_chars", "min_items", "max_items", "default", "required", "value_format", "properties", "note")}
                summary_ops.append({
                    "operation": o.get("operation"),
                    "template_id": o.get("template_id"),
                    "method": o.get("method"),
                    "path": o.get("path"),
                    "async": o.get("async"),
                    "async_operation": o.get("async_operation"),
                    "model_selector": o.get("model_selector"),
                    "source": o.get("source"),
                    "verified": o.get("verified"),
                    "channel_variance": o.get("channel_variance"),
                    "required": o.get("required"),
                    "conditional": o.get("conditional"),
                    "response_kind": o.get("response_kind"),
                    "response": o.get("response"),
                    "execution_policy": {k: v for k, v in (o.get("execution_policy") or {}).items() if k in ("poll_interval_ms", "pending_http", "result_cardinality")},
                    "params": params_out,
                    "example": o.get("example"),
                })
            emit({"ok": True, "model_name": item.get("model_name"), "tags": item.get("tags"), "output_modalities": item.get("output_modalities"), "operations": summary_ops})
            return 0

        pa = None
        if getattr(args, "prefer_async", None) is not None:
            pa = args.prefer_async == "true"

        if args.cmd == "call":
            params = load_json_arg(args.json)
            params.update(parse_kv(args.param))
            if args.dry_run:
                plan = _dry_run_plan(runner, args.model, args.op, params, pa)
                emit(plan)
                return 0 if plan["ok"] else 4
            res = runner.call_operation(
                args.model, args.op, params,
                prefer_async=pa, out_dir=args.out_dir, download=args.download,
                budget=args.budget, allow_param_error_retry=not args.no_cond_retry,
            )
            emit({"ok": True, **res})
            return 0

        if args.cmd == "image":
            refs = [file_to_data_uri(r) for r in args.image]
            extra = load_json_arg(args.extra)
            if args.dry_run:
                pdefs = (pick_operation(catalog.get_item(args.model), "images.generate", prefer_async=pa).get("params") or {})
                n_def = pdefs.get("n") or {}
                n_max = n_def.get("max") if n_def.get("max") is not None else args.n
                per = 1 if (pa is True or n_max == 1) else min(args.n, int(n_max))
                params = dict(extra, prompt=args.prompt, n=per)
                if args.size is not None:
                    params["size"] = args.size
                if args.quality is not None:
                    params["quality"] = args.quality
                if args.response_format is not None:
                    params["response_format"] = args.response_format
                if refs:
                    params["image"] = refs
                plan = _dry_run_plan(runner, args.model, "images.generate", params, pa)
                plan["requested_n"] = args.n
                plan["per_task_n"] = per
                emit(plan)
                return 0 if plan["ok"] else 4
            res = runner.image_generate(
                args.model, args.prompt, n=args.n, size=args.size, quality=args.quality,
                image_refs=refs or None, response_format=args.response_format, prefer_async=pa,
                extra=extra, out_dir=args.out_dir, download=args.download, budget=args.budget,
            )
            emit({"ok": True, **res})
            return 0

        if args.cmd == "video":
            extra = load_json_arg(args.extra)
            first = file_to_data_uri(args.first_frame) if args.first_frame else None
            if args.dry_run:
                content: list[dict[str, Any]] = [{"type": "image_url", "image_url": {"url": u}} for u in args.ref_image]
                if first:
                    content.append({"type": "image_url", "image_url": {"url": first}, "role": "first_frame"})
                if args.prompt:
                    content.append({"type": "text", "text": args.prompt})
                params: dict[str, Any] = dict(extra, content=content)
                if args.duration is not None:
                    params["duration"] = args.duration
                if args.ratio:
                    params["ratio"] = args.ratio
                if args.resolution:
                    params["resolution"] = args.resolution
                plan = _dry_run_plan(runner, args.model, "video.ark.create", params, True if pa is None else pa)
                emit(plan)
                return 0 if plan["ok"] else 4
            res = runner.video_generate(
                args.model, args.prompt, duration=args.duration, ratio=args.ratio,
                resolution=args.resolution, first_frame=first, extra_images=args.ref_image or None,
                prefer_async=True if pa is None else pa, extra=extra, out_dir=args.out_dir,
                download=args.download, budget=args.budget,
            )
            emit({"ok": True, **res})
            return 0

        if args.cmd == "chat":
            extra = load_json_arg(args.extra)
            msgs = None
            if args.messages_json:
                raw_m = args.messages_json.strip()
                if os.path.isfile(raw_m):
                    msgs = json.load(open(raw_m, encoding="utf-8"))
                else:
                    msgs = json.loads(raw_m)
                if not isinstance(msgs, list):
                    raise SkillError("MESSAGES_NOT_ARRAY", "--messages-json must be a JSON array of message objects", exit_code=1)
            elif not args.prompt:
                raise SkillError("PROMPT_REQUIRED", "provide --prompt or --messages-json", exit_code=1)
            params: dict[str, Any] = dict(extra)
            if msgs is not None:
                params["messages"] = msgs
            else:
                mlist = ([{"role": "system", "content": args.system}] if args.system else []) + [{"role": "user", "content": args.prompt}]
                params["messages"] = mlist
            if args.dry_run:
                plan = _dry_run_plan(runner, args.model, "chat.completions", params, False)
                emit(plan)
                return 0 if plan["ok"] else 4
            res = runner.chat(
                args.model, args.prompt, system=args.system, messages=msgs,
                extra=extra, out_dir=args.out_dir,
            )
            emit({"ok": True, **res})
            return 0

        if args.cmd == "speech":
            extra = load_json_arg(args.extra)
            res = runner.speech(
                args.model, args.text, voice=args.voice, response_format=args.format,
                speed=args.speed, extra=extra, out_dir=args.out_dir,
            )
            emit({"ok": True, **res})
            return 0

        if args.cmd == "search":
            extra: dict[str, Any] = {}
            if args.count is not None:
                extra["count"] = args.count
            params: dict[str, Any] = {"query": args.query, **extra}
            res = runner.call_operation(args.model, "tools.search", params, prefer_async=False, out_dir=args.out_dir)
            emit({"ok": True, **res})
            return 0

        if args.cmd == "fetch":
            res = runner.call_operation(args.model, "tools.fetch", {"url": args.url}, prefer_async=False, out_dir=args.out_dir)
            emit({"ok": True, **res})
            return 0

        emit({"ok": False, "code": "UNKNOWN_COMMAND", "error": f"unsupported command {args.cmd}"})
        return 1

    except SkillError as e:
        emit({"ok": False, "code": e.code, "error": redact(e.message), "detail": e.detail})
        return e.exit_code
    except KeyboardInterrupt:
        emit({"ok": False, "code": "INTERRUPTED", "error": "interrupted by user (any in-flight task on server may still be running; do not auto-resubmit)"})
        return 130
    except Exception as e:
        emit({"ok": False, "code": "UNEXPECTED_ERROR", "error": redact(f"{type(e).__name__}: {e}")})
        return 1


if __name__ == "__main__":
    sys.exit(main())
