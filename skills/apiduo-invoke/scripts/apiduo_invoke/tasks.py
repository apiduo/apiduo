"""Asynchronous task polling state machine (image & Ark video & sync-bridge 202)."""

from __future__ import annotations

import time
import urllib.parse
from typing import Any, Callable

from .errors import SkillError

DEFAULT_IMAGE_BUDGET = 300.0
DEFAULT_VIDEO_BUDGET = 900.0


def dig(obj: Any, dotted: str) -> Any:
    cur = obj
    if not dotted:
        return cur
    for part in dotted.split("."):
        if isinstance(cur, dict):
            cur = cur.get(part)
        else:
            return None
    return cur


def find_artifact(obj: Any, paths: list[str]) -> list[str]:
    """Extract artifact URL(s) following ContractSummary response.artifact_paths."""
    found: list[str] = []
    for p in paths or []:
        if not p:
            continue
        if "[]" in p:
            prefix, rest = p.split("[]", 1)
            arr = dig(obj, prefix.rstrip("."))
            if isinstance(arr, list):
                for el in arr:
                    v = dig(el, rest.lstrip(".")) if rest.lstrip(".") else el
                    if isinstance(v, str) and v and v not in found:
                        found.append(v)
        else:
            v = dig(obj, p)
            if isinstance(v, str) and v and v not in found:
                found.append(v)
    if found:
        return found
    # Structural fallbacks (standard Images response, Ark video response)
    for fallback in ("data[].url", "data[].b64_json", "content.video_url", "result_url", "url"):
        if "[]" in fallback:
            prefix = fallback.split("[]", 1)[0]
            arr = dig(obj, prefix)
            if isinstance(arr, list):
                for el in arr:
                    if isinstance(el, dict):
                        u = el.get("url")
                        if isinstance(u, str) and u and u not in found:
                            found.append(u)
        else:
            v = dig(obj, fallback)
            if isinstance(v, str) and v and v not in found:
                found.append(v)
    return found


def extract_task_id(resp: Any, task_id_paths: list[str]) -> str | None:
    if not isinstance(resp, dict):
        return None
    for p in task_id_paths or ["task_id", "id", "data.task_id"]:
        v = dig(resp, p)
        if isinstance(v, str) and v.strip():
            return v.strip()
        if isinstance(v, (int, float)) and not isinstance(v, bool):
            return str(int(v))
    return None


def make_status_normalizer(vocab: dict[str, list[str]] | None):
    vocab = vocab or {}

    def norm(s: Any) -> str:
        raw = str(s or "").strip()
        low = raw.lower()
        for canon, words in vocab.items():
            for w in words:
                if low == str(w).lower():
                    return canon
        if low in ("succeeded", "success", "completed", "complete", "finish", "finished"):
            return "succeeded"
        if low in ("failure", "failed", "fail", "error"):
            return "failure"
        if low in ("cancelled", "canceled"):
            return "cancelled"
        if low in ("expired", "timeout", "timed_out"):
            return "expired"
        if low in ("queued", "pending", "not_start", "submitted", "created"):
            return "queued"
        if low in ("in_progress", "running", "processing"):
            return "running"
        return "running" if not raw else raw.lower()

    return norm


def poll_task(
    transport: Any,
    op: dict[str, Any],
    task_id: str,
    *,
    on_progress: Callable[[dict[str, Any]], None] | None = None,
    budget: float | None = None,
) -> dict[str, Any]:
    """Poll an async task until terminal or budget exhaustion. NEVER submits new jobs."""
    tid = urllib.parse.quote(str(task_id), safe="")
    poll_tmpl = ((op.get("async_operation") or {}).get("poll") or {}).get("path")
    is_image = _is_image_task(op)
    ep = op.get("execution_policy") or {}
    interval = max(3.0, float(ep.get("poll_interval_ms") or 2000) / 1000.0)
    resp_spec = op.get("response") or {}
    art_paths = resp_spec.get("artifact_paths") or []
    norm_status = make_status_normalizer(ep.get("status_vocabulary"))

    candidates: list[str] = []
    if poll_tmpl:
        # Gateway contract sometimes emits {id}, sometimes {task_id}.
        p = poll_tmpl.replace("{id}", tid).replace("{task_id}", tid)
        candidates.append(transport.base_url + p)
    if is_image:
        static_url = f"{transport.base_url}/v1/images/generations/{tid}"
        if static_url not in candidates:
            candidates.append(static_url)
    else:
        base_submit = str(op.get("path") or "").rstrip("/")
        derived = f"{transport.base_url}{base_submit}/{tid}"
        if derived not in candidates:
            candidates.append(derived)

    poll_url = candidates[0]
    deadline = time.time() + float(budget or (DEFAULT_IMAGE_BUDGET if is_image else DEFAULT_VIDEO_BUDGET))
    tried_fallback = False
    last_view: dict[str, Any] = {}
    consecutive_5xx = 0

    while time.time() < deadline:
        transport.sleep(interval)
        st, body, hdrs = transport.request("GET", poll_url, timeout=30)
        if st == 404 and not tried_fallback and len(candidates) > 1:
            # Only fall back between equivalent image poll paths (never for unknown tasks on the primary static route)
            poll_url = candidates[1]
            tried_fallback = True
            st, body, hdrs = transport.request("GET", poll_url, timeout=30)
        if st in (401, 403):
            raise SkillError("TASK_POLL_AUTH_DENIED", f"poll rejected (http={st}); ensure same inference key and account that submitted task '{task_id}'", exit_code=3, detail=_safe_err(body))
        if st == 404 and tried_fallback:
            raise SkillError("TASK_NOT_FOUND", f"task '{task_id}' not found at {poll_url} (check task id / key ownership)", exit_code=4, detail=_safe_err(body))
        if st >= 500 or st == 0 or not isinstance(body, dict):
            consecutive_5xx += 1
            if consecutive_5xx >= 20:
                raise SkillError(
                    "TASK_POLL_UPSTREAM_UNHEALTHY",
                    f"polling task {task_id} failed 20 times in a row (last http={st}); task may still be running on server — DO NOT resubmit",
                    exit_code=2,
                    detail={"task_id": task_id, "poll_url": poll_url, "last_http": st, "last_view": last_view},
                )
            continue
        consecutive_5xx = 0

        last_view = body
        st_name = norm_status(body.get("status"))
        has_artifact = bool(find_artifact(body, art_paths))

        # Image async poll convention: failure ALSO returns HTTP 200 with status="failure".
        if st_name in ("failure", "cancelled", "expired") or (body.get("error") and st_name != "succeeded"):
            err_obj = body.get("error") or {}
            reason = err_obj.get("message") if isinstance(err_obj, dict) else str(err_obj)
            raise SkillError(
                "TASK_TERMINAL_FAILURE",
                f"task {task_id} ended in terminal status '{st_name}': {reason or body.get('status')}",
                exit_code=5,
                detail={"task_id": task_id, "status": st_name, "error": err_obj, "http_status": st},
            )

        # Terminal success detection: explicit succeeded status OR (sync Images shape without status + data URLs).
        is_success_status = st_name == "succeeded" and st == 200
        implicit_image_ok = is_image and st == 200 and not body.get("status") and has_artifact and (body.get("data") is not None)
        # Guard against misclassifying upstream "success but empty_result" (handled above via error/status=failure)
        if is_success_status or implicit_image_ok:
            urls = find_artifact(body, art_paths)
            if not urls and is_image:
                raise SkillError("TASK_EMPTY_RESULT", f"task {task_id} reported success but contained no image URL", exit_code=5, detail=body)
            return {"task_id": task_id, "status": "succeeded", "artifacts": urls, "raw": body}

        if on_progress:
            try:
                on_progress({"task_id": task_id, "status": body.get("status"), "progress": body.get("progress"), "http": st})
            except Exception:
                pass

    raise SkillError(
        "TASK_POLL_TIMEOUT",
        f"task {task_id} still running after {int(budget or (DEFAULT_IMAGE_BUDGET if is_image else DEFAULT_VIDEO_BUDGET))}s budget; DO NOT resubmit automatically",
        exit_code=6,
        detail={"task_id": task_id, "poll_url": poll_url, "last_view": last_view},
    )


def _is_image_task(op: dict[str, Any]) -> bool:
    if op.get("operation") == "images.generate":
        return True
    path = str(op.get("path") or "")
    return "images/generations" in path and bool(op.get("async"))


def _safe_err(body: Any) -> Any:
    if isinstance(body, dict):
        return body.get("error") or body.get("message") or body
    return str(body)[:200]
