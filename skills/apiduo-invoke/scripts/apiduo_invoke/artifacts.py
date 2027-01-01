"""Artifact persistence (images, base64, audio binaries, video download) safely."""

from __future__ import annotations

import base64
import binascii
import os
import re
import time
import urllib.parse
import urllib.request
from typing import Any

_SAFE_NAME_RE = re.compile(r"[^A-Za-z0-9._-]+")


def sanitize_name(name: str, default: str = "artifact") -> str:
    base = _SAFE_NAME_RE.sub("_", os.path.basename(name or "")).strip("._")
    return base[:80] or default


def ensure_dir(path: str) -> str:
    p = os.path.abspath(os.path.expanduser(path))
    os.makedirs(p, exist_ok=True)
    return p


def save_image_payload(body: Any, out_dir: str, prefix: str = "image", download_urls: bool = False) -> dict[str, Any]:
    """Convert OpenAI Images response (or task result dict) into artifact records."""
    out = ensure_dir(out_dir)
    records: list[dict[str, Any]] = []

    urls: list[str] = []
    b64s: list[str] = []

    if isinstance(body, dict) and isinstance(body.get("artifacts"), list):
        for a in body["artifacts"]:
            if isinstance(a, str) and a.startswith("data:image"):
                b64s.append(a.split(",", 1)[1])
            elif isinstance(a, str) and a.startswith("http"):
                urls.append(a)
            elif isinstance(a, str) and len(a) > 128:
                b64s.append(a)
    raw = body.get("raw") if isinstance(body, dict) and isinstance(body.get("raw"), dict) else body
    if isinstance(raw, dict) and isinstance(raw.get("data"), list):
        for item in raw["data"]:
            if isinstance(item, dict):
                u = item.get("url")
                b = item.get("b64_json")
                if isinstance(u, str) and u:
                    urls.append(u)
                if isinstance(b, str) and b:
                    b64s.append(b)
            elif isinstance(item, str) and item.startswith("http"):
                urls.append(item)

    ts = time.strftime("%Y%m%d-%H%M%S")
    for i, b64 in enumerate(b64s):
        try:
            blob = base64.b64decode(b64, validate=False)
        except (binascii.Error, ValueError) as e:
            records.append({"kind": "b64_error", "error": str(e)})
            continue
        fp = os.path.join(out, f"{prefix}-{ts}-{i + 1}.png")
        with open(fp, "wb") as f:
            f.write(blob)
        records.append({"kind": "file", "path": fp, "bytes": len(blob), "origin": "b64_json"})

    for i, u in enumerate(urls):
        rec: dict[str, Any] = {"kind": "url", "url": u}
        if download_urls:
            ext = _ext_from_url(u) or ".png"
            fp = os.path.join(out, f"{prefix}-{ts}-dl{i + 1}{ext}")
            try:
                _download(u, fp, timeout=60)
                rec["path"] = fp
                rec["bytes"] = os.path.getsize(fp)
            except Exception as e:
                rec["download_error"] = str(e)[:200]
        records.append(rec)

    return {"count": len(records), "output_dir": out, "artifacts": records}


def save_audio_bytes(raw: bytes, out_dir: str, fmt: str = "mp3", prefix: str = "speech") -> dict[str, Any]:
    out = ensure_dir(out_dir)
    clean_fmt = sanitize_name(fmt, "mp3").lower() or "mp3"
    fp = os.path.join(out, f"{prefix}-{time.strftime('%Y%m%d-%H%M%S')}.{clean_fmt}")
    with open(fp, "wb") as f:
        f.write(raw)
    return {"path": fp, "bytes": len(raw), "format": clean_fmt}


def _ext_from_url(u: str) -> str:
    path = urllib.parse.urlparse(u).path
    ext = os.path.splitext(path)[1]
    if ext and len(ext) <= 6 and re.match(r"^\.[A-Za-z0-9]+$", ext):
        return ext
    return ""


def _download(url: str, dest: str, timeout: float = 120.0) -> None:
    req = urllib.request.Request(url, headers={"User-Agent": "apiduo-invoke-skill/1.0"})
    with urllib.request.urlopen(req, timeout=timeout) as r, open(dest, "wb") as f:
        while True:
            chunk = r.read(65536)
            if not chunk:
                break
            f.write(chunk)
