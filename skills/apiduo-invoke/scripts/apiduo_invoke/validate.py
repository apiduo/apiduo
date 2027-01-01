"""Local contract parameter validator.

Mirrors pkg/modelregistry/validate.go (ValidateParams with
AllowSingleStringImage=true, RejectUnknown=false, ApplyDefaults=false) so an
Agent gets zero-cost, deterministic validation BEFORE any billable POST is sent.

Unlike the Go guard's default ValidateParams, we intentionally run this on ALL
requests in this client (not only when server APIDUO_CONTRACT_ENFORCE is on),
because sending a parameter that violates an explicit model contract almost
certainly wastes an upstream call. Validation runs pre-flight on every request
submitted through invoke.py.
"""

from __future__ import annotations

import math
import re
from typing import Any


def _is_number(v: Any) -> bool:
    # bool is a subclass of int in Python; JSON Schema integer must not accept bool.
    return isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(v)


def _in_enum(values: list[Any], v: Any) -> bool:
    for item in values:
        if _is_number(item) and _is_number(v):
            if float(item) == float(v):
                return True
        elif type(item) is type(v) and item == v:
            return True
    return False


def _has_pixel_constraints(p: dict[str, Any]) -> bool:
    return any(p.get(k) is not None for k in ("min_pixels", "max_pixels", "min_side_pixels", "max_side_pixels"))


def _accepts_pixels(s: str, p: dict[str, Any]) -> bool:
    parts = s.split("x")
    if len(parts) != 2 or not parts[0].isdigit() or not parts[1].isdigit():
        return False
    w, h = int(parts[0]), int(parts[1])
    if w < 1 or h < 1 or w > 1_000_000 or h > 1_000_000:
        return False
    area = w * h
    if p.get("min_pixels") is not None and area < p["min_pixels"]:
        return False
    if p.get("max_pixels") is not None and area > p["max_pixels"]:
        return False
    if p.get("min_side_pixels") is not None and (w < p["min_side_pixels"] or h < p["min_side_pixels"]):
        return False
    if p.get("max_side_pixels") is not None and (w > p["max_side_pixels"] or h > p["max_side_pixels"]):
        return False
    max_ratio = float(p.get("max_aspect_ratio") or 16.0)
    ratio = w / h
    return (1.0 / max_ratio) <= ratio <= max_ratio


def _match(pattern: str, s: str) -> bool:
    if not pattern:
        return True
    try:
        # Go regexp.MatchString is unanchored unless pattern anchors itself.
        return re.search(pattern, s) is not None
    except re.error:
        # Keep permissive on unsupported Go regexp syntax so we never false-block.
        return True


def validate_value(p: dict[str, Any], v: Any, field: str, issues: list[dict[str, str]], *, allow_single_image: bool = True) -> None:
    ptype = p.get("type")
    enum = p.get("enum") or []
    enum_open = bool(p.get("enum_open"))

    if enum and enum_open:
        if not _in_enum(enum, v):
            s = v if isinstance(v, str) else None
            allowed_outside = False
            if s is not None and p.get("pattern") and _match(p["pattern"], s) and not _has_pixel_constraints(p):
                allowed_outside = True
            elif s is not None and _has_pixel_constraints(p) and "x" in s and _match(p.get("pattern") or "", s):
                allowed_outside = True
            if not allowed_outside:
                issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field}={v!r} is not in allowed enum {enum} (or valid pattern)"})
                return
    elif enum:
        if not _in_enum(enum, v):
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field}={v!r} is not in allowed enum {enum}"})
            return

    if ptype == "string":
        if not isinstance(v, str):
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be string, got {type(v).__name__}"})
            return
        if p.get("min_chars") is not None and len(v) < p["min_chars"]:
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field} length {len(v)} < min_chars {p['min_chars']}"})
        if p.get("max_chars") is not None and len(v) > p["max_chars"]:
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field} length {len(v)} > max_chars {p['max_chars']}"})
        in_open_preset = bool(enum_open and enum and _in_enum(enum, v))
        if p.get("pattern") and not in_open_preset and not _match(p["pattern"], v):
            issues.append({"field": field, "code": "PARAM_PATTERN_MISMATCH", "message": f"{field}={v!r} does not match pattern {p['pattern']}"})
        if _has_pixel_constraints(p) and "x" in v and not _accepts_pixels(v, p):
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field}={v!r} is outside allowed pixel bounds"})
    elif ptype == "integer":
        if not _is_number(v) or math.trunc(v) != v or abs(v) > (2**53 - 1):
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be an integer number (got {v!r})"})
            return
        _check_bounds(v, p, field, issues)
    elif ptype == "number":
        if not _is_number(v):
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be a number (got {v!r})"})
            return
        _check_bounds(v, p, field, issues)
    elif ptype == "boolean":
        if not isinstance(v, bool):
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be boolean true/false (got {v!r})"})
    elif ptype == "object":
        if not isinstance(v, dict):
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be a JSON object"})
            return
        props = p.get("properties") or {}
        for name, child in props.items():
            cfield = f"{field}.{name}"
            if name not in v or v[name] is None:
                if child.get("required"):
                    issues.append({"field": cfield, "code": "PARAM_REQUIRED", "message": f"required property {cfield} is missing"})
            else:
                validate_value(child, v[name], cfield, issues, allow_single_image=allow_single_image)
    elif ptype == "array":
        arr = v
        if not isinstance(arr, list):
            if allow_single_image and (p.get("semantic") == "ref_images" or field.endswith("image") or field == "image") and isinstance(v, str):
                return
            issues.append({"field": field, "code": "PARAM_INVALID_TYPE", "message": f"{field} must be an array (got {type(v).__name__})"})
            return
        if p.get("min_items") is not None and len(arr) < p["min_items"]:
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field} needs at least {p['min_items']} item(s), got {len(arr)}"})
        if p.get("max_items") is not None and len(arr) > p["max_items"]:
            issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field} allows at most {p['max_items']} item(s), got {len(arr)}"})
        item_spec = {"type": p.get("item_type") or "string"}
        for idx, el in enumerate(arr):
            validate_value(item_spec, el, f"{field}[{idx}]", issues, allow_single_image=False)


def _check_bounds(n: float, p: dict[str, Any], field: str, issues: list[dict[str, str]]) -> None:
    if p.get("min") is not None and n < p["min"]:
        issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field}={n} is below min={p['min']}"})
    if p.get("max") is not None and n > p["max"]:
        issues.append({"field": field, "code": "PARAM_OUT_OF_RANGE", "message": f"{field}={n} exceeds max={p['max']}"})


def validate_request(op: dict[str, Any], body: dict[str, Any]) -> list[dict[str, str]]:
    """Validate body against an operation ContractSummary from model-catalog."""
    issues: list[dict[str, str]] = []
    selector = op.get("model_selector") or "body"
    params: dict[str, Any] = op.get("params") or {}

    if selector == "none":
        if "model" in body:
            issues.append({"field": "model", "code": "MODEL_FORBIDDEN", "message": "This operation has model_selector='none' (e.g. /v1/tools/search); remove 'model' from body."})
    elif selector == "body":
        m = body.get("model")
        if m is None or m == "":
            issues.append({"field": "model", "code": "PARAM_REQUIRED", "message": "model is required in request body"})
        elif not isinstance(m, str):
            issues.append({"field": "model", "code": "PARAM_INVALID_TYPE", "message": "model must be a string"})

    for req_name in op.get("required") or []:
        if req_name not in body or body[req_name] is None or body[req_name] == "":
            issues.append({"field": req_name, "code": "PARAM_REQUIRED", "message": f"required parameter '{req_name}' is missing or null"})

    for name, p in params.items():
        if name == "model":
            continue
        if name not in body or body[name] is None:
            continue
        validate_value(p, body[name], f"params.{name}", issues)

    # Gateway hard guard independent of APIDUO_CONTRACT_ENFORCE:
    # Asynchronous image tasks deliver one image per task; n > 1 -> 400 async_image_n_must_be_1.
    if _is_async_image_op(op):
        n = body.get("n")
        if _is_number(n) and n > 1:
            issues.append({
                "field": "params.n",
                "code": "async_image_n_must_be_1",
                "message": f"Asynchronous image tasks deliver 1 image per task (got n={n}). Submit multiple n=1 requests concurrently instead of n={n} in one task.",
            })
    return issues


def _is_async_image_op(op: dict[str, Any]) -> bool:
    path = str(op.get("path") or "")
    if op.get("operation") != "images.generate":
        return False
    return bool(op.get("async")) or "/async/" in path or path.endswith("/images/generations/async")


def preflight_fixes(op: dict[str, Any], body: dict[str, Any]) -> tuple[dict[str, Any], list[str]]:
    """Safe, non-lossy preflight adjustments (reported explicitly to caller).

    Only adjusts things the client itself controls or that are pure duplicates:
    - model_selector == 'path' or 'none': strip body['model'] if equal to nothing / model name,
      because path/none operations must not carry model in body.
    """
    notes: list[str] = []
    out = dict(body)
    selector = op.get("model_selector") or "body"
    if selector in ("path", "none") and "model" in out:
        out.pop("model", None)
        notes.append(f"removed body.model because model_selector={selector}")
    return out, notes
