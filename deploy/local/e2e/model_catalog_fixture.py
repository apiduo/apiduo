#!/usr/bin/env python3
"""把本地模型广场的数据调成「可复现的演示态」。

为什么需要它：价格历史是从真实改价写出来的，而改价用例每跑一次就多几行，
百分比会越滚越离谱（实测出现过 5669%）。UI 用例如果写死「35%」，第二次跑
就红。这里用一组固定倍率重建两条历史，让「-35% / +25%」每次都可复现。

做的事（幂等）：
  1. 删掉 acme-pro / acme-large 的价格历史；
  2. 把两者倍率先推到 1.5 倍、再回 1.0 倍、最后到 0.65 / 1.25 倍；
  3. 于是最新两行的可比价差恰好是 -35% 与 +25%；
  4. 确认 acme-filter 是 acme-pro 的别名、acme-* 挂在 OpenAI 名下。

    python3 model_catalog_fixture.py [http://127.0.0.1:3000]
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3000").rstrip("/")
ROOT_USER = os.environ.get("E2E_ROOT_USER", "root")
ROOT_PASSWORD = os.environ.get("E2E_ROOT_PASSWORD", "E2eTest123!")
ENV_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".env")

PRO = "acme-pro"          # 演示「降价」的模型
LARGE = "acme-large"      # 演示「涨价」的模型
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


def sql(statement: str) -> str | None:
    if not shutil.which("docker"):
        return None
    try:
        with open(ENV_FILE, encoding="utf-8") as fh:
            pwd = next(
                (line.split("=", 1)[1].strip() for line in fh
                 if line.startswith("MYSQL_ROOT_PASSWORD=")), None,
            )
    except OSError:
        return None
    if not pwd:
        return None
    proc = subprocess.run(
        ["docker", "exec", "-i", "apiduo-local-mysql", "mysql",
         "--default-character-set=utf8mb4", "-uroot", f"-p{pwd}", apiduo_db_name(), "-e", statement],
        capture_output=True, text=True, timeout=60,
    )
    if proc.returncode != 0:
        raise RuntimeError(proc.stderr.strip()[:300])
    return proc.stdout


def apiduo_db_name() -> str:
    return os.environ.get("E2E_MYSQL_DB", "apiduo_local")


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
    for name in (PRO, LARGE):
        if name not in ratios:
            ratios[name] = 1.0

    def save(values: dict[str, float]) -> None:
        merged = dict(ratios)
        merged.update(values)
        request("PUT", "/api/option/",
                {"key": "ModelRatio", "value": json.dumps(merged)}, token=token)

    # 1) 清掉这两个模型的旧历史，避免历史值把百分比拉成天文数字
    removed = sql(
        "DELETE FROM model_price_histories WHERE model_name IN "
        f"('{PRO}','{LARGE}');"
    )
    print("清理旧历史:", "ok" if removed is not None else "跳过（无 docker）")

    # 2) 推到 1.5 倍：建立一条与最终值不同的基线
    save({PRO: 1.5, LARGE: 3.0})
    # 3) 回到 1.0 / 2.0：这一行成为「变动前」
    save({PRO: 1.0, LARGE: 2.0})
    # 4) 最终价：-35% / +25%
    save({PRO: 0.65, LARGE: 2.5})

    # 5) 别名与厂商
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

    # 6) 回读，打印实际下发值
    catalog = request("GET", "/api/models")["data"]
    for entry in catalog:
        if entry["model_name"] in (PRO, LARGE):
            pct = entry.get("price_change_percent")
            print(f"{entry['model_name']}: {pct * 100:+.1f}%" if pct is not None
                  else f"{entry['model_name']}: 无变动")
    alias = next((e for e in catalog if e["model_name"] == ALIAS), None)
    print("别名:", f"{ALIAS} -> {alias.get('alias_of')}" if alias else "缺失")
    return 0


if __name__ == "__main__":
    sys.exit(main())
