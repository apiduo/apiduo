"""Structured error types and secret redaction."""

from __future__ import annotations

import re
from typing import Any


class SkillError(Exception):
    """Error with a stable machine-readable code and exit code."""

    def __init__(self, code: str, message: str, *, exit_code: int = 1, detail: Any = None, retry_after: float | None = None):
        super().__init__(message)
        self.code = code
        self.message = message
        self.exit_code = exit_code
        self.detail = detail
        self.retry_after = retry_after


# Matches sk-..., sk-coding-..., nap_... secrets so logs never leak full credentials.
_SECRET_RE = re.compile(r"\b(?:sk-[A-Za-z0-9_-]{6,}|nap_[A-Za-z0-9_-]{6,})\b")


def redact(text: str) -> str:
    if not text:
        return ""
    return _SECRET_RE.sub(lambda m: mask_secret(m.group(0)), text)


def mask_secret(secret: str | None) -> str:
    if not secret:
        return "none"
    s = secret.strip()
    if len(s) <= 10:
        return f"len={len(s)}"
    return f"{s[:8]}...{s[-4:]}(len={len(s)})"
