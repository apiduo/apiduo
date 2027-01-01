"""HTTP transport with conservative, billing-safe retry policy."""

from __future__ import annotations

import json
import random
import ssl
import time
import urllib.error
import urllib.request
from typing import Any, Callable

from .errors import SkillError, redact


class Transport:
    def __init__(
        self,
        base_url: str,
        api_key: str,
        *,
        timeout: float = 150.0,
        sleep: Callable[[float], None] = time.sleep,
        max_429_retries: int = 3,
        max_5xx_retries: int = 2,
    ):
        self.base_url = (base_url or "https://apiduo.cn").rstrip("/")
        self.api_key = (api_key or "").strip()
        self.timeout = timeout
        self.sleep = sleep
        self.max_429_retries = max_429_retries
        self.max_5xx_retries = max_5xx_retries
        self.last_warnings: list[str] = []

    def validate_credential(self, *, required: bool = True) -> None:
        k = self.api_key
        if not k:
            if required:
                raise SkillError("MISSING_API_KEY", "environment variable APIDUO_SK_KEY is not set; export your inference key (sk-...) first", exit_code=3)
            return
        if k.startswith("nap_"):
            raise SkillError("ADMIN_PAT_FORBIDDEN", "APIDUO_SK_KEY is an admin PAT (nap_...). Invocation Skill only accepts inference keys (sk-... / sk-coding-...), never management PATs.", exit_code=3)
        if not (k.startswith("sk-") or k.startswith("sk-tr-") or k.startswith("sk-sr-")):
            # Allow custom key shapes only if explicitly starting with sk-like form; otherwise warn-block to prevent accidental secret mixup.
            raise SkillError("INVALID_KEY_FORMAT", "APIDUO_SK_KEY must be an inference API key starting with 'sk-' (admin 'nap_' tokens are forbidden)", exit_code=3)

    def request(
        self,
        method: str,
        url: str,
        *,
        body: dict[str, Any] | None = None,
        raw_body: bytes | None = None,
        content_type: str = "application/json",
        api_key: str | None = None,
        extra_headers: dict[str, str] | None = None,
        timeout: float | None = None,
        allow_retry: bool = False,
    ) -> tuple[int, Any, dict[str, str]]:
        """Perform an HTTP request.

        allow_retry defaults to False for POST submissions (billable, non-idempotent):
        a 5xx after upstream acceptance must NEVER blindly re-POST. Only GET polls
        or callers that explicitly pass allow_retry=True (e.g. idempotent chat with
        caller's explicit consent) retry on 429/5xx.
        """
        key = self.api_key if api_key is None else api_key
        headers: dict[str, str] = {"User-Agent": "apiduo-invoke-skill/1.0"}
        if body is not None or raw_body is not None:
            headers["Content-Type"] = content_type
        if key:
            headers["Authorization"] = "Bearer " + key
        if extra_headers:
            headers.update(extra_headers)

        data: bytes | None = None
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
        elif raw_body is not None:
            data = raw_body

        attempt_429 = 0
        attempt_5xx = 0
        transient_429_delays = [5.0, 15.0, 30.0]
        transient_5xx_delays = [5.0, 15.0]

        while True:
            st, obj, hdrs = self._once(method, url, data, headers, timeout or self.timeout)
            if st == 429 and attempt_429 < self.max_429_retries:
                ra = _parse_retry_after(hdrs)
                delay = ra if ra is not None else transient_429_delays[min(attempt_429, len(transient_429_delays) - 1)]
                attempt_429 += 1
                # 429 happens BEFORE upstream acceptance, so backoff on submit is safe and billing-safe.
                self.sleep(min(delay, 60.0) + random.uniform(0, 0.5))
                continue
            if allow_retry and st >= 500 and attempt_5xx < self.max_5xx_retries:
                ra = _parse_retry_after(hdrs)
                delay = ra if ra is not None else transient_5xx_delays[min(attempt_5xx, len(transient_5xx_delays) - 1)]
                attempt_5xx += 1
                self.sleep(min(delay, 30.0))
                continue
            return st, obj, hdrs

    def _once(self, method: str, url: str, data: bytes | None, headers: dict[str, str], timeout: float) -> tuple[int, Any, dict[str, str]]:
        req = urllib.request.Request(url, data=data, headers=headers, method=method.upper())
        try:
            with urllib.request.urlopen(req, timeout=timeout, context=_ssl_context()) as resp:
                raw = resp.read()
                hdrs = {k: v for k, v in resp.headers.items()}
                return resp.status, _decode_payload(raw, hdrs.get("Content-Type", "")), hdrs
        except urllib.error.HTTPError as e:
            raw = e.read()
            hdrs = {k: v for k, v in (e.headers.items() if e.headers else [])}
            return e.code, _decode_payload(raw, hdrs.get("Content-Type", "")), hdrs
        except urllib.error.URLError as e:
            reason = redact(str(getattr(e, "reason", e)))
            return 0, {"error": {"message": f"network error contacting gateway: {reason}", "type": "network_error", "code": "network_error"}}, {}
        except TimeoutError:
            return 0, {"error": {"message": f"request timed out after {timeout}s", "type": "network_error", "code": "timeout"}}, {}


def _ssl_context() -> ssl.SSLContext:
    return ssl.create_default_context()


def _parse_retry_after(hdrs: dict[str, str]) -> float | None:
    for k, v in hdrs.items():
        if k.lower() == "retry-after":
            try:
                val = float(v)
                if val >= 0:
                    return val
            except (TypeError, ValueError):
                return None
    return None


def _decode_payload(raw: bytes, content_type: str) -> Any:
    ct = (content_type or "").lower()
    if "text/event-stream" in ct:
        return {"_sse_raw": raw.decode("utf-8", errors="replace")}
    text = raw.decode("utf-8", errors="replace") if raw else ""
    stripped = text.lstrip()
    if "json" in ct or stripped.startswith("{") or stripped.startswith("["):
        try:
            return json.loads(text) if text else {}
        except json.JSONDecodeError:
            pass
    # Non-JSON (e.g. audio/mpeg binary) -> return a wrapper carrying raw bytes so callers can save to file
    if raw and not ("text" in ct or stripped.startswith("<")):
        return {"_binary": raw, "_content_type": content_type}
    return text


def error_info(obj: Any) -> tuple[str, str]:
    """Extract (code, message) from either OpenAI error envelope or gateway ApiError envelope."""
    if not isinstance(obj, dict):
        return ("UNKNOWN", str(obj)[:300])
    err = obj.get("error")
    if isinstance(err, dict):
        return (str(err.get("code") or ""), redact(str(err.get("message") or "")))
    if isinstance(err, str):
        return ("", redact(err))
    return (str(obj.get("code") or ""), redact(str(obj.get("message") or obj.get("msg") or "")))
