"""High-level invocation orchestrator used by the CLI.

Flow enforced in code (not just prompt guidance):
  1. Credential check (sk- inference keys only; nap_ admin PAT hard-rejected).
  2. Contract fetch from /api/apiduo/model-catalog?name=<model> (sk-coding auto-anonymous).
  3. Operation selection & pre-flight body assembly.
  4. Local contract validation (zero-cost rejection of out-of-contract params and async n>1).
  5. Submission (POST). Safe backoff ONLY on 429 (pre-acceptance). NEVER blind-retry a 5xx submit.
  6. Route by execution mode:
     - sync 200 -> extract result directly
     - sync 202 (sync-bridge timeout) -> poll existing task_id, NEVER re-POST
     - async=true -> poll task_id to terminal state
  7. Persist artifacts to output_dir and return a compact JSON report for the Agent.
"""

from __future__ import annotations

import base64
import json
import mimetypes
import os
import urllib.parse
from concurrent.futures import ThreadPoolExecutor, as_completed
from typing import Any

from .artifacts import ensure_dir, save_audio_bytes, save_image_payload
from .catalog import CatalogClient, pick_operation
from .errors import SkillError, redact
from .tasks import poll_task
from .transport import Transport, error_info
from .validate import preflight_fixes, validate_request

MAX_MULTI_N = 8  # Safety cap on concurrent image fanout


class InvocationRunner:
    def __init__(self, transport: Transport, catalog: CatalogClient | None = None):
        self.transport = transport
        self.catalog = catalog or CatalogClient(transport, transport.api_key)

    # ------------------------------------------------------------------
    # Generic contract-driven invocation (works for ANY operation in catalog)
    # ------------------------------------------------------------------
    def call_operation(
        self,
        model_name: str,
        operation: str,
        params: dict[str, Any],
        *,
        prefer_async: bool | None = None,
        extra_body: dict[str, Any] | None = None,
        out_dir: str = "./output/apiduo",
        download: bool = False,
        budget: float | None = None,
        allow_param_error_retry: bool = True,
        on_progress=None,
        extra_headers: dict[str, str] | None = None,
    ) -> dict[str, Any]:
        self.transport.validate_credential(required=True)
        item = self.catalog.get_item(model_name)
        op = pick_operation(item, operation, prefer_async=prefer_async)

        body: dict[str, Any] = {}
        # Seed model from example only as fallback; prefer explicit user/caller fields.
        ex = op.get("example")
        selector = op.get("model_selector") or "body"
        if selector == "body" and isinstance(ex, dict) and isinstance(ex.get("model"), str):
            body["model"] = model_name
        elif selector == "body":
            body["model"] = model_name

        body.update(params or {})
        if extra_body:
            body.update(extra_body)
        if selector == "body":
            # Model name in body always follows requested catalog item (never hallucinated alias)
            body["model"] = model_name

        body, notes = preflight_fixes(op, body)
        issues = validate_request(op, body)
        if issues:
            raise SkillError(
                "CONTRACT_VALIDATION_FAILED",
                f"request violates model contract for '{model_name}' ({operation}) — rejected locally before any billing",
                exit_code=4,
                detail={"model_name": model_name, "operation": operation, "issues": issues, "contract_source": op.get("source"), "params": op.get("params")},
            )

        url = self._build_url(op, model_name, body)
        method = str(op.get("method") or "POST").upper()
        # Remove path-substituted model from JSON body (preflight_fixes already did, double-safe)
        send_body = body

        st, resp, hdrs = self.transport.request(method, url, body=send_body, extra_headers=extra_headers, timeout=self.transport.timeout, allow_retry=False)

        # Safe parameter-compatibility retry ONLY for definite 400 contract/conditional rejections where
        # upstream rejected the request and did NOT create a task. Removes non-required `conditional` params.
        if st == 400 and allow_param_error_retry and isinstance(resp, dict):
            removed, retry_body = self._drop_conditional_params(op, body)
            if removed:
                st2, resp2, hdrs2 = self.transport.request(method, url, body=retry_body, extra_headers=extra_headers, timeout=self.transport.timeout, allow_retry=False)
                if st2 != 400:
                    notes.append(f"removed conditional params {removed} after upstream 400 and retried once")
                    st, resp, hdrs = st2, resp2, hdrs2

        # Non-2xx handling (note: image ASYNC poll failure is handled in poll_task; submit failure comes here)
        is_pending_submit = st in (202,) or (st == 200 and isinstance(resp, dict) and str(resp.get("status", "")).lower() in ("queued", "running", "in_progress") and self._has_task_id(resp, op))
        if not (200 <= st < 300) and not is_pending_submit:
            self._raise_for_status(st, resp, hdrs, op, model_name, operation)

        # Binary response (e.g. audio.speech)
        if isinstance(resp, dict) and isinstance(resp.get("_binary"), bytes):
            fmt = str((params or {}).get("response_format") or "mp3")
            info = save_audio_bytes(resp["_binary"], out_dir, fmt=fmt)
            return self._report(model_name, op, out_dir, notes, status="succeeded", files=[info])

        # SSE raw fallback (if caller forced stream:true)
        if isinstance(resp, dict) and "_sse_raw" in resp:
            return self._report(model_name, op, out_dir, notes, status="succeeded", raw_sse=resp["_sse_raw"][:8000])

        if not isinstance(resp, dict):
            return self._report(model_name, op, out_dir, notes, status="succeeded", raw=resp)

        # Async execution path:
        # - native async operation (op["async"] == True), OR
        # - sync request received HTTP 202 (sync-bridge handoff) / running status with task_id
        is_async_op = bool(op.get("async"))
        has_202 = (st == 202)
        if is_async_op or has_202 or self._looks_running(resp, op):
            task_id = self._extract_task_id_strict(resp, op, st)
            # Immediate result present? (rare synchronous task completion inside submit)
            if str(resp.get("status", "")).lower() in ("succeeded", "success", "completed") and (resp.get("data") or resp.get("content")):
                return self._package_success(model_name, op, resp, out_dir, download, notes)

            polled = poll_task(self.transport, op, task_id, budget=budget, on_progress=on_progress)
            # Merge raw response into standard shape expected by save_image_payload
            raw_body = polled.get("raw") if isinstance(polled.get("raw"), dict) else {"data": []}
            if is_image_op(op) and isinstance(raw_body, dict) and not raw_body.get("data") and polled.get("artifacts"):
                raw_body = dict(raw_body)
                raw_body["data"] = [{"url": u} for u in polled["artifacts"]]
            return self._package_success(model_name, op, raw_body, out_dir, download, notes, task_id=task_id, raw_task=polled)

        return self._package_success(model_name, op, resp, out_dir, download, notes)

    # ------------------------------------------------------------------
    # Multi-image fanout: client-side concurrent independent requests
    # ------------------------------------------------------------------
    def image_generate(
        self,
        model_name: str,
        prompt: str,
        *,
        n: int = 1,
        size: str | None = None,
        quality: str | None = None,
        image_refs: list[str] | None = None,
        response_format: str | None = None,
        prefer_async: bool | None = None,
        extra: dict[str, Any] | None = None,
        out_dir: str = "./output/apiduo",
        download: bool = False,
        budget: float | None = None,
        on_progress=None,
    ) -> dict[str, Any]:
        self.transport.validate_credential(required=True)
        if n < 1 or n > MAX_MULTI_N:
            raise SkillError("INVALID_FANOUT_N", f"n must be between 1 and {MAX_MULTI_N} (got {n})", exit_code=4)
        item = self.catalog.get_item(model_name)
        op = pick_operation(item, "images.generate", prefer_async=prefer_async)
        pdefs = op.get("params") or {}

        base_params: dict[str, Any] = {"prompt": prompt}
        if size is not None:
            base_params["size"] = size
        if quality is not None:
            base_params["quality"] = quality
        if response_format is not None:
            base_params["response_format"] = response_format
        if image_refs:
            base_params["image"] = list(image_refs)
        if extra:
            base_params.update(extra)

        # Never mutate server contract: choose per-task n from contract's n range.
        n_def = pdefs.get("n") or {}
        n_min = n_def.get("min") if n_def.get("min") is not None else 1
        n_max = n_def.get("max") if n_def.get("max") is not None else n

        # Decide batch sizes so total produced images == requested n (clamped per request to contract [n_min, n_max],
        # and forced to 1 per task for async image protocol). Client-side fanout is explicit and concurrent.
        cap = 1 if op.get("async") else max(int(n_min), int(n_max))
        eff_cap = min(int(cap), n) if cap > 0 else 1
        per_task_counts: list[int] = []
        remaining = n
        while remaining > 0:
            take = min(eff_cap, remaining)
            per_task_counts.append(take)
            remaining -= take
        per_task_n = per_task_counts[0]
        num_tasks = len(per_task_counts)

        def _one(idx: int) -> dict[str, Any]:
            p = dict(base_params)
            target = per_task_counts[idx]
            if n_def or "n" in p:
                p["n"] = target
            res = self.call_operation(
                model_name,
                "images.generate",
                p,
                prefer_async=prefer_async,
                out_dir=out_dir,
                download=download,
                budget=budget,
                on_progress=(lambda ev, i=idx: on_progress(i, ev)) if on_progress else None,
            )
            res["n_sent"] = target
            res["batch_index"] = idx + 1
            return res

        if num_tasks == 1:
            r = _one(0)
            r["batch"] = {"requested_n": n, "submitted_tasks": 1, "per_task_n": per_task_counts[0], "batch_sizes": per_task_counts}
            return r

        # Parallel submission of independent n=1 requests (matches protocol rule: client issues N requests)
        results: list[dict[str, Any] | None] = [None] * num_tasks
        errors: list[dict[str, Any]] = []
        workers = min(4, num_tasks)
        with ThreadPoolExecutor(max_workers=workers) as pool:
            futs = {pool.submit(_one, i): i for i in range(num_tasks)}
            for fut in as_completed(futs):
                i = futs[fut]
                try:
                    results[i] = fut.result()
                except SkillError as e:
                    errors.append({"batch_index": i + 1, "code": e.code, "message": e.message, "detail": e.detail})
                except Exception as e:
                    errors.append({"batch_index": i + 1, "code": "UNEXPECTED_ERROR", "message": redact(str(e))})

        ok_results = [r for r in results if r is not None]
        all_artifacts: list[dict[str, Any]] = []
        all_urls: list[str] = []
        for r in ok_results:
            all_artifacts.extend(r.get("artifacts") or [])
            all_urls.extend(r.get("urls") or [])
        status = "succeeded" if not errors else ("partial_success" if ok_results else "failed")
        report: dict[str, Any] = {
            "status": status,
            "model_name": model_name,
            "operation": "images.generate",
            "mode": "async-fanout" if op.get("async") else "sync-fanout",
            "batch": {"requested_n": n, "submitted_tasks": num_tasks, "succeeded_tasks": len(ok_results), "failed_tasks": len(errors), "per_task_n": per_task_n, "batch_sizes": per_task_counts},
            "artifact_count": len(all_artifacts),
            "urls": all_urls,
            "artifacts": all_artifacts,
            "output_dir": os.path.abspath(os.path.expanduser(out_dir)),
        }
        if errors:
            report["errors"] = errors
        if status == "failed":
            raise SkillError("ALL_FANOUT_TASKS_FAILED", f"all {num_tasks} image tasks failed", exit_code=5, detail=report)
        return report

    # ------------------------------------------------------------------
    # Video helper (video.ark.create async protocol)
    # ------------------------------------------------------------------
    def video_generate(
        self,
        model_name: str,
        prompt: str,
        *,
        duration: int | None = None,
        ratio: str | None = None,
        resolution: str | None = None,
        first_frame: str | None = None,
        extra_images: list[str] | None = None,
        prefer_async: bool | None = True,
        extra: dict[str, Any] | None = None,
        out_dir: str = "./output/apiduo",
        download: bool = False,
        budget: float | None = None,
        on_progress=None,
    ) -> dict[str, Any]:
        self.transport.validate_credential(required=True)
        content: list[dict[str, Any]] = []
        if extra_images:
            for u in extra_images:
                content.append({"type": "image_url", "image_url": {"url": u}})
        if first_frame:
            content.append({"type": "image_url", "image_url": {"url": first_frame}, "role": "first_frame"})
        if prompt:
            content.append({"type": "text", "text": prompt})
        params: dict[str, Any] = {"content": content}
        if duration is not None:
            params["duration"] = int(duration)
        if ratio is not None:
            params["ratio"] = ratio
        if resolution is not None:
            params["resolution"] = resolution
        if extra:
            params.update(extra)
        return self.call_operation(
            model_name, "video.ark.create", params, prefer_async=prefer_async,
            out_dir=out_dir, download=download, budget=budget, on_progress=on_progress,
        )

    # ------------------------------------------------------------------
    # Text chat helper (chat.completions non-streaming)
    # ------------------------------------------------------------------
    def chat(
        self,
        model_name: str,
        prompt: str,
        *,
        system: str | None = None,
        messages: list[dict[str, Any]] | None = None,
        extra: dict[str, Any] | None = None,
        out_dir: str = "./output/apiduo",
        budget: float | None = None,
    ) -> dict[str, Any]:
        if messages is None:
            msgs: list[dict[str, Any]] = []
            if system:
                msgs.append({"role": "system", "content": system})
            msgs.append({"role": "user", "content": prompt})
        else:
            msgs = list(messages)
        params: dict[str, Any] = {"messages": msgs}
        if extra:
            params.update(extra)
        # Chat defaults to sync; never blindly retry a POST after upstream accepted
        return self.call_operation(model_name, "chat.completions", params, prefer_async=False, out_dir=out_dir, budget=budget)

    # ------------------------------------------------------------------
    # Speech helper
    # ------------------------------------------------------------------
    def speech(
        self,
        model_name: str,
        text: str,
        *,
        voice: str,
        response_format: str = "mp3",
        speed: float | None = None,
        extra: dict[str, Any] | None = None,
        out_dir: str = "./output/apiduo",
    ) -> dict[str, Any]:
        params: dict[str, Any] = {"input": text, "voice": voice, "response_format": response_format}
        if speed is not None:
            params["speed"] = speed
        if extra:
            params.update(extra)
        return self.call_operation(model_name, "audio.speech", params, prefer_async=False, out_dir=out_dir)

    # ------------------------------------------------------------------
    # Tools search/fetch (model_selector == none)
    # ------------------------------------------------------------------
    def search_or_fetch(self, kind: str, query_or_url: str, *, count: int | None = None, extra: dict[str, Any] | None = None, out_dir: str = "./output/apiduo") -> dict[str, Any]:
        op_name = "tools.search" if kind == "search" else "tools.fetch"
        params: dict[str, Any] = {"query": query_or_url} if kind == "search" else {"url": query_or_url}
        if kind == "search" and count is not None:
            params["count"] = count
        if extra:
            params.update(extra)
        # If model_name omitted for search/fetch, allow explicit name or default routing names from catalog
        model_name = params.pop("model", None) or ("deepseek-search" if kind == "search" else "deepseek-fetch")
        return self.call_operation(model_name, op_name, params, prefer_async=False, out_dir=out_dir)

    # ------------------------------------------------------------------
    # Internal helpers
    # ------------------------------------------------------------------
    def _build_url(self, op: dict[str, Any], model_name: str, body: dict[str, Any]) -> str:
        path = str(op.get("path") or "")
        if "{model}" in path:
            path = path.replace("{model}", urllib.parse.quote(model_name, safe=""))
        if not path.startswith("/"):
            path = "/" + path
        return self.transport.base_url.rstrip("/") + path

    @staticmethod
    def _drop_conditional_params(op: dict[str, Any], body: dict[str, Any]) -> tuple[list[str], dict[str, Any]]:
        removed: list[str] = []
        out = dict(body)
        req = set(op.get("required") or [])
        for name in op.get("conditional") or []:
            if name in out and name not in req:
                out.pop(name, None)
                removed.append(name)
        return removed, out

    @staticmethod
    def _extract_task_id_strict(resp: dict[str, Any], op: dict[str, Any], st: int) -> str:
        from .tasks import extract_task_id
        paths = (op.get("response") or {}).get("task_id_paths") or ["task_id", "id", "data.task_id"]
        tid = extract_task_id(resp, paths)
        if not tid:
            raise SkillError("TASK_ID_MISSING", f"async/http-{st} response contained no task_id; refusing to resubmit automatically to avoid double billing", exit_code=5, detail=resp)
        return tid

    @staticmethod
    def _has_task_id(resp: dict[str, Any], op: dict[str, Any]) -> bool:
        from .tasks import extract_task_id
        paths = (op.get("response") or {}).get("task_id_paths") or ["task_id", "id", "data.task_id"]
        return bool(extract_task_id(resp, paths))

    def _looks_running(self, resp: dict[str, Any], op: dict[str, Any]) -> bool:
        if not is_image_op(op):
            # For non-image async contracts, look at response_kind == task or execution kind
            if str(op.get("response_kind") or "") == "task":
                return self._has_task_id(resp, op) and not (resp.get("content") and isinstance(resp.get("content"), dict) and resp.get("content", {}).get("video_url"))
            return False
        return False

    @staticmethod
    def _extract_sync_image_urls(resp: Any) -> list[str]:
        urls: list[str] = []
        if isinstance(resp, dict) and isinstance(resp.get("data"), list):
            for it in resp["data"]:
                if isinstance(it, dict) and isinstance(it.get("url"), str) and it["url"]:
                    urls.append(it["url"])
        return urls

    def _package_success(self, model_name: str, op: dict[str, Any], resp: dict[str, Any], out_dir: str, download: bool, notes: list[str], task_id: str | None = None, raw_task: dict[str, Any] | None = None) -> dict[str, Any]:
        op_name = op.get("operation") or ""
        if op_name == "images.generate":
            saved = save_image_payload(resp, out_dir, prefix="image", download_urls=download)
            # Also collect b64 items inside artifacts for direct visibility
            raw_items = resp.get("data") or [] if isinstance(resp, dict) else []
            b64_files = [r for r in saved["artifacts"] if r.get("kind") == "file"]
            if not saved["artifacts"] and isinstance(raw_items, list):
                pass
            n_sent = resp.get("n") if isinstance(resp, dict) else None
            out: dict[str, Any] = {
                "status": "succeeded",
                "model_name": model_name,
                "operation": op_name,
                "mode": ("async-task" if task_id else "sync"),
                "urls": [r.get("url") for r in saved["artifacts"] if r.get("url")] + [f["path"] for f in b64_files],
                "artifacts": saved["artifacts"],
                "artifact_count": saved["count"],
                "output_dir": saved["output_dir"],
            }
            if task_id:
                out["task_id"] = task_id
            if n_sent is not None:
                out["n_sent"] = n_sent
            if notes:
                out["notes"] = notes
            if download:
                out["downloaded"] = [r["path"] for r in saved["artifacts"] if r.get("path")]
            return out

        # Non-image operations (chat / video / audio / tools / embeddings)
        urls: list[str] = []
        if op_name == "video.ark.create" or str(op.get("response_kind")) == "task":
            from .tasks import find_artifact
            urls = find_artifact(resp, (op.get("response") or {}).get("artifact_paths") or [])
        out = {
            "status": "succeeded",
            "model_name": model_name,
            "operation": op_name,
            "mode": ("async-task" if task_id else "sync"),
        }
        if task_id:
            out["task_id"] = task_id
        if urls:
            out["urls"] = urls
        if op_name == "chat.completions" and isinstance(resp, dict):
            text = self._extract_chat_text(resp)
            if text is not None:
                out["text"] = text
        if notes:
            out["notes"] = notes
        # Keep raw response compact (drop huge base64 strings in chat/tool outputs unless needed)
        out["raw"] = self._compact_raw(resp)
        if task_id and raw_task:
            out["poll_summary"] = {k: raw_task.get(k) for k in ("task_id", "status") if k in raw_task}
        return out

    @staticmethod
    def _extract_chat_text(resp: dict[str, Any]) -> str | None:
        try:
            ch = resp.get("choices") or []
            if ch and isinstance(ch[0], dict):
                msg = ch[0].get("message") or {}
                c = msg.get("content")
                if isinstance(c, str):
                    return c
                if isinstance(c, list):
                    return "".join(x.get("text", "") for x in c if isinstance(x, dict))
        except Exception:
            pass
        if isinstance(resp.get("output_text"), str):
            return resp["output_text"]
        return None

    @staticmethod
    def _compact_raw(resp: dict[str, Any]) -> Any:
        def strip_b64(obj: Any, depth: int = 0) -> Any:
            if depth > 8:
                return "..."
            if isinstance(obj, dict):
                out = {}
                for k, v in obj.items():
                    if k == "b64_json" and isinstance(v, str) and len(v) > 64:
                        out[k] = f"<base64 omitted, {len(v)} chars>"
                    else:
                        out[k] = strip_b64(v, depth + 1)
                return out
            if isinstance(obj, list):
                return [strip_b64(x, depth + 1) for x in obj[:20]]
            if isinstance(obj, str) and len(obj) > 4000:
                return obj[:4000] + f"...<truncated {len(obj)} chars>"
            return obj
        return strip_b64(resp)

    def _report(self, model_name: str, op: dict[str, Any], out_dir: str, notes: list[str], **extra: Any) -> dict[str, Any]:
        out = {"status": "succeeded", "model_name": model_name, "operation": op.get("operation"), "mode": "sync", "output_dir": os.path.abspath(os.path.expanduser(out_dir))}
        out.update(extra)
        if notes:
            out["notes"] = notes
        return out

    def _raise_for_status(self, st: int, resp: Any, hdrs: dict[str, str], op: dict[str, Any], model_name: str, operation: str) -> None:
        code, msg = error_info(resp)
        # Surface contract guard codes and specific gateway codes clearly.
        if st == 400 and (code == "async_image_n_must_be_1" or "async_image_n_must_be_1" in msg):
            raise SkillError("ASYNC_N_MUST_BE_1", f"gateway rejected n>1 for async image task: {msg}", exit_code=4, detail=resp)
        category_map = {
            400: ("UPSTREAM_BAD_REQUEST", 4),
            401: ("AUTH_INVALID_TOKEN", 3),
            403: ("FORBIDDEN_SCOPE_OR_PLAN", 3),
            404: ("NOT_FOUND", 4),
            409: ("CONFLICT", 7),
            429: ("RATE_LIMITED_EXHAUSTED", 8),
        }
        err_code, exit_code = category_map.get(st, ("GATEWAY_SERVER_ERROR" if st >= 500 else "HTTP_ERROR", 2))
        hint = ""
        if st == 401:
            hint = "Check APIDUO_SK_KEY validity, quota balance, and IP allowlist."
        elif st == 403 and ("model" in msg.lower() or "coding" in msg.lower()):
            hint = "Key/plan does not allow this model. Try a model allowed by your plan or another key (with user's approval)."
        elif st == 429:
            hint = "Rate limit retries exhausted. Wait for the window to reset before trying again; do not loop aggressively."
        elif st >= 500:
            hint = "Upstream/gateway transient failure. POST was NOT retried automatically (to avoid duplicate billing). Re-check task/logs before manual retry."
        detail = {"http_status": st, "gateway_code": code, "error_message": msg, "model_name": model_name, "operation": operation}
        if hint:
            detail["hint"] = hint
        raise SkillError(err_code, f"{method_hint(op)} {self._display_path(op, model_name)} failed (http={st}): {msg}", exit_code=exit_code, detail=detail)

    @staticmethod
    def _display_path(op: dict[str, Any], model_name: str) -> str:
        return str(op.get("path") or "").replace("{model}", model_name)


def is_image_op(op: dict[str, Any]) -> bool:
    return (op.get("operation") == "images.generate") or ("images/generations" in str(op.get("path") or "") and op.get("response_kind") == "images")


def method_hint(op: dict[str, Any]) -> str:
    return str(op.get("method") or "POST")


def file_to_data_uri(path: str) -> str:
    """Convert a local image path into a data URI if not already URL/data URI."""
    s = path.strip()
    if s.startswith(("http://", "https://", "data:")):
        return s
    full = os.path.abspath(os.path.expanduser(s))
    if not os.path.isfile(full):
        raise SkillError("IMAGE_FILE_NOT_FOUND", f"reference image file does not exist: {full}", exit_code=1)
    mime = mimetypes.guess_type(full)[0] or "image/png"
    with open(full, "rb") as f:
        b64 = base64.b64encode(f.read()).decode("ascii")
    return f"data:{mime};base64,{b64}"
