#!/usr/bin/env python3
"""MPS 超分端到端判据（8001 + 内置驱动 + 同步桥）。

验证一条完整链路：
  首次初始化 -> 登录 -> 配模型价 -> 建 8001 渠道 -> 建 key -> 建 MCP 档案
  -> POST /v1/images/generations 一次拿图 -> 读回产物并校验长边。

为什么需要它：
  * 驱动层单测（-tags apiduo_live）证明的是「腾讯云能跑」，证明不了「网关能
    把它接进去」。渠道保存期校验、`IsEnabled`、分发器的路径过滤、同步桥的
    等待语义、计费落账，全在驱动之外，只有从 HTTP 入口进才覆盖得到。
  * 2026-12-01 首次真跑就是靠它抓到两个必然失败级缺陷：`IsEnabled()` 只认
    submit/query（内置上游渠道根本存不进去）、前端白名单吞 `upstream_config`。

前置：
  1. 一个空的 SQLite 库与一个跑起来的网关二进制（见文件末尾的启动命令）
  2. MPS_SECRET_ID / MPS_SECRET_KEY：腾讯云 AK/SK，缺一不可
  3. MPS_BUCKET / MPS_REGION 指向同账号同地域的 COS 桶（默认 chaofen-1436636638 / ap-guangzhou）

用法：
  MPS_SECRET_ID=... MPS_SECRET_KEY=... python3 super_resolution_mps.py [base_url]

注意：会真实调用腾讯云并产生费用（默认 0.02 美元/张，脚本里配的是这个价）。

启动被测网关：
  go build -o /tmp/apiduo-e2e .
  cd /tmp/apiduo-e2e-run && PORT=3123 SQLITE_PATH=./e2e.db \
    MEMORY_CACHE_ENABLED=true SESSION_SECRET=e2e-secret /tmp/apiduo-e2e
"""

import base64
import http.cookiejar
import json
import os
import struct
import sys
import time
import urllib.error
import urllib.request
import zlib

BASE = sys.argv[1] if len(sys.argv) > 1 else os.environ.get(
    "E2E_BASE", "http://127.0.0.1:3123"
)
SECRET_ID = os.environ.get("MPS_SECRET_ID", "")
SECRET_KEY = os.environ.get("MPS_SECRET_KEY", "")
BUCKET = os.environ.get("MPS_BUCKET", "chaofen-1436636638")
REGION = os.environ.get("MPS_REGION", "ap-guangzhou")
MODEL = os.environ.get("E2E_MODEL", "super-resolution")

jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))


def call(method, path, body=None, token=None, timeout=300):
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with opener.open(req, timeout=timeout) as resp:
            raw = resp.read()
            status = resp.status
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        status = exc.code
    try:
        payload = json.loads(raw.decode())
    except (ValueError, UnicodeDecodeError):
        payload = {"_raw": raw[:400].decode("utf-8", "replace")}
    return status, payload


def expect(name, status, payload, ok=(200,)):
    print(f"[{name}] HTTP {status} {json.dumps(payload, ensure_ascii=False)[:400]}")
    if status not in ok:
        sys.exit(f"FAIL {name}: unexpected HTTP {status}")
    if isinstance(payload, dict) and payload.get("success") is False:
        sys.exit(f"FAIL {name}: {payload.get('message')}")
    return payload


def make_png(width, height):
    """生成一张有纹理的 RGB 图；纯色/全透明图在超分里没有可增强内容。"""
    rows = bytearray()
    for y in range(height):
        rows.append(0)
        for x in range(width):
            rows.append((x * 3 + y) % 256)
            rows.append((x ^ y) % 256)
            rows.append((x * y // 7) % 256)

    def chunk(tag, data):
        return (
            struct.pack(">I", len(data))
            + tag
            + data
            + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
        )

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"IDAT", zlib.compress(bytes(rows), 6))
        + chunk(b"IEND", b"")
    )


def png_size(raw):
    if raw[:8] != b"\x89PNG\r\n\x1a\n" or raw[12:16] != b"IHDR":
        return None
    width, height = struct.unpack(">II", raw[16:24])
    return width, height


def main():
    if not SECRET_ID or not SECRET_KEY:
        sys.exit("MPS_SECRET_ID / MPS_SECRET_KEY required")

    # 1) 首次初始化：真实代码路径创建 root
    call("POST", "/api/setup", {
        "username": "e2eroot",
        "password": "E2e!Passw0rd-2026",
        "confirmPassword": "E2e!Passw0rd-2026",
    })

    # 2) 登录拿会话 cookie（AdminAuth 只认会话）
    session = expect("login", *call("POST", "/api/user/login", {
        "username": "e2eroot",
        "password": "E2e!Passw0rd-2026",
    }))
    # 这个版本的管理面认 JWT access token，不认密码会话 cookie。
    session = ((session.get("data") or {}).get("access_token")) or ""
    if not session:
        sys.exit("FAIL login: no access token in response")
    print(f"[login] access token {session[:12]}…")

    # 3) 模型固定价：图片计费按次，没有价格会在选渠道之后回 400
    expect("price", *call("PUT", "/api/option/", {
        "key": "ModelPrice",
        "value": json.dumps({MODEL: 0.02}),
    }, token=session))

    # 4) 建渠道：8001 + 内置 mps 驱动 + 同步桥
    settings = {
        "advanced_async": {
            "enabled": True,
            "protocol": "images",
            "upstream": "mps",
            "upstream_config": {
                "bucket": BUCKET,
                "region": REGION,
                "object_prefix": "apiduo/e2e/",
                "sr_type": "standard",
                "percent_max": 10,
            },
            "incoming_paths": ["/async/v1/images/generations"],
            "sync_bridge": {"enabled": True, "max_wait_seconds": 180, "poll_interval_ms": 1000},
            "submit": {"upstream_path": "", "method": "POST", "content_type": "json"},
            "query": {"upstream_path": "", "method": "POST", "task_id_param": "task_id", "task_id_location": "query"},
            "fields": {"task_id_path": [], "status_path": []},
        }
    }
    created = expect("channel", *call("POST", "/api/channel/", token=session, body={
        "mode": "single",
        "channel": {
            "type": 8001,
            "name": "mps-super-resolution-e2e",
            "key": SECRET_ID + "|" + SECRET_KEY,
            "base_url": "",
            "models": MODEL,
            "group": "default",
            "settings": json.dumps(settings),
        },
    }))

    # 5) 建令牌
    token = expect("token", *call("POST", "/api/token/", token=session, body={
        "name": "e2e-super-resolution",
        "remain_quota": 0,
        "unlimited_quota": True,
        "expired_time": -1,
        "model_limits_enabled": False,
    }))
    # 列表里的 key 是掩码，明文只能在建完之后单独取一次。
    listing = expect("token-list", *call("GET", "/api/token/?p=1&size=20", token=session))
    items = (listing.get("data") or {}).get("items") or []
    if not items:
        sys.exit("FAIL token: no token in the list")
    token_id = items[0]["id"]
    revealed = expect("token-key", *call(
        "POST", f"/api/token/{token_id}/key", body={}, token=session))
    key = (revealed.get("data") or {}).get("key") or ""
    if not key:
        sys.exit("FAIL token: key was not revealed")
    # 客户端习惯带 sk- 前缀；校验侧也兼容裸 key。
    if not key.startswith("sk-"):
        key = "sk-" + key

    # 6) MCP 模型档案
    expect("mcp-profile", *call(
        "PUT",
        "/api/mcp/profiles/by-model?model_id=" + MODEL,
        token=session,
        body={
            "kind": "image",
            "display_name": "Super resolution",
            "async": False,
            "max_ref_images": 1,
            "parameters": json.dumps({
                "size": {"enum": ["1k", "2k", "4k", "8k"], "default": "2k"},
            }),
            "summary": "Upscale one image to 1k/2k/4k/8k by its long edge.",
            "tags": "image,upscale,super-resolution",
            "cost": "Per image, by target size",
            "priority": 20,
        },
    ))

    # 7) 同步入口：一次 POST 直接拿图（sync_bridge 代客等待）
    source = make_png(1024, 1024)
    print(f"input png {len(source)} bytes 1024x1024")
    started = time.time()
    payload = {
        "model": MODEL,
        "image": "data:image/png;base64," + base64.b64encode(source).decode(),
        "size": "2k",
    }
    # 渠道缓存每 60 秒重建一次（MEMORY_CACHE_ENABLED 下的既有行为）：
    # 新建渠道后立刻请求会拿到 503 model_not_found，等同步周期过去即可。
    deadline = time.time() + 120
    while True:
        status, result = call("POST", "/v1/images/generations", payload, token=key, timeout=300)
        if status == 200 or "model_not_found" not in json.dumps(result):
            break
        if time.time() > deadline:
            sys.exit("FAIL images: the channel never became visible to the distributor")
        time.sleep(5)
    result = expect("images", status, result)
    elapsed = time.time() - started

    data = result.get("data") or []
    if not data or not data[0].get("url"):
        sys.exit("FAIL images: no url in the synchronous Images response")
    url = data[0]["url"]
    print(f"delivered url {url[:110]}…  ({elapsed:.1f}s)")
    if "task_id" in result:
        sys.exit("FAIL images: the synchronous shape must not carry a task id")

    with urllib.request.urlopen(url, timeout=120) as resp:
        delivered = resp.read()
    size = png_size(delivered)
    if size is None:
        sys.exit("FAIL images: deliverable is not a PNG")
    print(f"delivered {size[0]}x{size[1]} png ({len(delivered)} bytes) in {elapsed:.1f}s")
    if abs(max(size) - 2048) > 1:
        sys.exit(f"FAIL images: long edge {max(size)}, want 2048 ±1")

    print("E2E OK")


if __name__ == "__main__":
    main()
