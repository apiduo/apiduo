#!/usr/bin/env python3
"""把本地模型广场的数据调成「可复现的演示态」。

做的事（幂等）：
  1. 把 acme-pro / acme-large 的倍率固定成 0.65 / 2.5，让价格稳定可断言；
  2. 确认 acme-filter 是 acme-pro 的别名、acme-* 挂在 OpenAI 名下。

    python3 model_catalog_fixture.py [http://127.0.0.1:3000]
"""

from __future__ import annotations

import json
import os
import sys
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3000").rstrip("/")
ROOT_USER = os.environ.get("E2E_ROOT_USER", "root")
ROOT_PASSWORD = os.environ.get("E2E_ROOT_PASSWORD", "E2eTest123!")

PRO = "acme-pro"          # 演示降价口径的模型
LARGE = "acme-large"      # 演示涨价口径的模型
ALIAS = "acme-filter"     # 演示别名折叠


def request(method: str, path: str, body=None, token: str | None = None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Accept", "application/json")
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(req, timeout=30) as resp:
        return json.loads(resp.read())


def login() -> str:
    payload = request("POST", "/api/user/login",
                      {"username": ROOT_USER, "password": ROOT_PASSWORD})
    token = (payload.get("data") or {}).get("access_token")
    if not token:
        raise SystemExit("root 登录失败，先设置 E2E_ROOT_PASSWORD")
    return token


def main() -> int:
    token = login()

    options = request("GET", "/api/option/", token=token)["data"]
    ratio_option = next(o for o in options if o["key"] == "ModelRatio")
    ratios = json.loads(ratio_option["value"])
    ratios[PRO] = 0.65
    ratios[LARGE] = 2.5
    saved = request("PUT", "/api/option/",
                    {"key": "ModelRatio", "value": json.dumps(ratios)}, token=token)
    # 业务错误是 HTTP 200 + success:false，urlopen 不会抛，必须显式判定。
    if saved.get("success") is not True:
        raise SystemExit(f"写入 ModelRatio 失败：{saved.get('message') or saved}")

    # 别名与厂商
    rows = request("GET", "/api/models/search?page_size=100&keyword=acme-", token=token)
    items = (rows.get("data") or {}).get("items") or []
    vendors = request("GET", "/api/vendors/?page_size=100", token=token)
    vendor_items = (vendors.get("data") or {}).get("items") or []
    openai = next((v for v in vendor_items if v.get("name") == "OpenAI"), None)
    if openai is None:
        print("警告：vendors 里没有 OpenAI，跳过厂商关联")
    for item in items:
        body = dict(item)
        if openai and (body.get("vendor_id") or 0) <= 0:
            body["vendor_id"] = openai["id"]
        if body.get("model_name") == ALIAS and body.get("alias_of") != PRO:
            body["alias_of"] = PRO
        if body != item:
            request("PUT", "/api/models/", body, token=token)

    catalog = request("GET", "/api/models")["data"]
    present = {entry["model_name"] for entry in catalog}
    missing = [name for name in (PRO, LARGE, ALIAS) if name not in present]
    if missing:
        raise SystemExit(f"目录缺少模型：{missing}")
    alias = next((e for e in catalog if e["model_name"] == ALIAS), None)
    if not alias or alias.get("alias_of") != PRO:
        raise SystemExit(f"别名未生效：{ALIAS} -> {alias.get('alias_of') if alias else '缺失'}")

    # 倍率回读：写成功不等于落库值就是目标值（同一批里可能有并发写入）。
    stored = json.loads(
        next(o for o in request("GET", "/api/option/", token=token)["data"]
             if o["key"] == "ModelRatio")["value"]
    )
    for name, expected in ((PRO, 0.65), (LARGE, 2.5)):
        actual = stored.get(name)
        if actual is None or abs(float(actual) - expected) > 1e-9:
            raise SystemExit(f"{name} 倍率未生效：{actual} != {expected}")

    for name in (PRO, LARGE):
        print(f"{name}: 倍率 {stored[name]}")
    print("别名:", f"{ALIAS} -> {alias['alias_of']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
