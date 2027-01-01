"""Unified model-catalog client with ETag caching and sk-coding special handling."""

from __future__ import annotations

import hashlib
import json
import os
import tempfile
import time
import urllib.parse
from typing import Any

from .errors import SkillError

SUMMARY_TTL_SECONDS = 30
FULL_ITEM_TTL_SECONDS = 60


def cache_dir() -> str:
    d = os.environ.get("APIDUO_CACHE_DIR") or os.path.join(tempfile.gettempdir(), "apiduo-invoke-cache")
    os.makedirs(d, exist_ok=True)
    try:
        os.chmod(d, 0o700)
    except OSError:
        pass
    return d


class CatalogClient:
    def __init__(self, transport: Any, api_key: str, *, use_coding_key: bool | None = None):
        self.transport = transport
        self.api_key = api_key or ""
        is_coding = self.api_key.startswith("sk-coding-")
        # sk-coding-* lives in coding tokens, NOT normal tokens; model-catalog's
        # Bearer sk- branch only checks normal tokens and returns 401 for it.
        self.use_coding_key = is_coding if use_coding_key is None else use_coding_key
        self.catalog_key = "" if (is_coding or self.use_coding_key) else self.api_key

    def _url(self, params: dict[str, str]) -> str:
        base = self.transport.base_url.rstrip("/") + "/api/apiduo/model-catalog"
        q = urllib.parse.urlencode({k: v for k, v in params.items() if v != ""})
        return base + ("?" + q if q else "")

    def _fetch_cached(self, cache_name: str, params: dict[str, str], ttl: float, force_refresh: bool) -> dict[str, Any]:
        path = os.path.join(cache_dir(), hashlib.sha256((self.catalog_key[:6] + cache_name).encode()).hexdigest()[:16] + "-" + cache_name + ".json")
        cached: dict[str, Any] = {}
        if os.path.exists(path) and not force_refresh:
            try:
                cached = json.load(open(path, encoding="utf-8"))
            except Exception:
                cached = {}
        age = time.time() - float(cached.get("stored_at") or 0)
        etag = cached.get("etag") or ""
        headers = {"If-None-Match": etag} if (etag and age < ttl * 4) else None
        st, obj, hdrs = self.transport.request("GET", self._url(params), api_key=self.catalog_key, extra_headers=headers, timeout=30)
        if st == 304 and cached.get("payload") is not None:
            cached["stored_at"] = time.time()
            self._write_cache(path, cached)
            return cached["payload"]
        if st == 401 and self.api_key.startswith("sk-") and self.catalog_key:
            # Defensive fallback: token invalid for catalog (expired/disabled/group) -> try anonymous
            # catalog so caller still gets contract facts, while clearly flagging it.
            st, obj, hdrs = self.transport.request("GET", self._url(params), api_key="", timeout=30)
            if st == 200 and isinstance(obj, dict):
                obj = dict(obj)
                obj["viewer_warning"] = "API key was rejected by model-catalog (401); fell back to anonymous default-group catalog. Inference calls with this key may still fail."
                payload = self._normalize_catalog(obj)
                self._write_cache(path, {"stored_at": time.time(), "etag": hdrs.get("ETag") or hdrs.get("etag"), "payload": payload})
                return payload
        if st != 200 or not isinstance(obj, dict) or obj.get("success") is not True:
            raise SkillError("CATALOG_FETCH_FAILED", f"model-catalog request failed (http={st}): {self._err_msg(obj)}", exit_code=2, detail=obj)
        payload = self._normalize_catalog(obj)
        self._write_cache(path, {"stored_at": time.time(), "etag": hdrs.get("ETag") or hdrs.get("etag"), "payload": payload})
        return payload

    @staticmethod
    def _write_cache(path: str, data: dict[str, Any]) -> None:
        tmp = path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False)
        try:
            os.chmod(tmp, 0o600)
        except OSError:
            pass
        os.replace(tmp, path)

    @staticmethod
    def _normalize_catalog(obj: dict[str, Any]) -> dict[str, Any]:
        return {
            "schema_version": obj.get("schema_version"),
            "catalog_revision": obj.get("catalog_revision"),
            "viewer": obj.get("viewer"),
            "viewer_warning": obj.get("viewer_warning"),
            "items": obj.get("items") or [],
        }

    @staticmethod
    def _err_msg(obj: Any) -> str:
        if isinstance(obj, dict):
            err = obj.get("error")
            if isinstance(err, dict) and err.get("message"):
                return str(err["message"])
            return str(obj.get("message") or obj)
        return str(obj)[:300]

    def get_item(self, model_name: str, *, force_refresh: bool = False) -> dict[str, Any]:
        if not model_name or not model_name.strip():
            raise SkillError("MODEL_REQUIRED", "model_name is required for contract lookup")
        name = model_name.strip()
        data = self._fetch_cached("item-" + name, {"name": name}, FULL_ITEM_TTL_SECONDS, force_refresh)
        items = data.get("items") or []
        for it in items:
            if it.get("model_name") == name:
                return it
        # Fallback: check summary or anonymous to explain why (group vs plaza-hidden)
        warn = data.get("viewer_warning")
        msg = f"model '{name}' not found in visible catalog (viewer groups: {((data.get('viewer') or {}).get('groups'))})."
        if warn:
            msg += " " + warn
        raise SkillError("MODEL_NOT_IN_CATALOG", msg, exit_code=4, detail={"model_name": name, "viewer": data.get("viewer")})

    def list_summary(self, *, operation: str = "", tag: str = "", keyword: str = "", limit: int = 20, force_refresh: bool = False) -> list[dict[str, Any]]:
        data = self._fetch_cached("summary", {"fields": "summary"}, SUMMARY_TTL_SECONDS, force_refresh)
        out: list[dict[str, Any]] = []
        kw = keyword.strip().lower()
        for it in data.get("items") or []:
            ops = [o.get("operation") for o in (it.get("operations") or []) if isinstance(o, dict)]
            tags = [str(t) for t in (it.get("tags") or [])]
            if operation and operation not in ops:
                continue
            if tag and tag.lower() not in [t.lower() for t in tags]:
                continue
            hay = (str(it.get("model_name", "")) + " " + str(it.get("description") or "") + " " + " ".join(tags)).lower()
            if kw and kw not in hay:
                continue
            out.append({
                "model_name": it.get("model_name"),
                "operations": ops,
                "tags": tags,
                "kind": it.get("kind"),
                "description": (it.get("description") or "")[:120],
                "pricing": it.get("pricing") or {},
                "lifecycle": it.get("lifecycle"),
            })
            if limit and len(out) >= limit:
                break
        return out


def pick_operation(item: dict[str, Any], operation: str, prefer_async: bool | None = None) -> dict[str, Any]:
    ops = [o for o in (item.get("operations") or []) if isinstance(o, dict) and o.get("operation") == operation]
    if not ops:
        available = [o.get("operation") for o in (item.get("operations") or []) if isinstance(o, dict)]
        raise SkillError(
            "OPERATION_NOT_SUPPORTED",
            f"model '{item.get('model_name')}' does not expose operation '{operation}'; available operations: {available}",
            exit_code=4,
        )
    if prefer_async is not None:
        exact = [o for o in ops if bool(o.get("async")) is prefer_async]
        if exact:
            ops = exact
    # Prefer explicit/verified contract over generic template when multiple exist.
    ops.sort(key=lambda o: (0 if o.get("source") == "contract" else 1, 0 if o.get("verified") else 1))
    return ops[0]
