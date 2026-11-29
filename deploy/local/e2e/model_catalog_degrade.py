#!/usr/bin/env python3
"""模型广场的降级路径端到端测试。

目录接口（GET /api/models）是增强项：它挂了，页面必须仍然能看价格。这条
路径在单测里只能验证「函数不抛异常」，真正的风险在渲染层 —— 一个 undefined
就会让整个路由错误边界接管，用户看到的是「糟糕！出错了」。

做法：故障注入代理（fault-proxy.ts）挂在 dev server 与后端之间，只拦
/api/models，其它请求照常转发。另起一个 dev server 指向代理：

    bun /tmp/apiduo-preview/fault-proxy.ts          # :3999
    VITE_REACT_APP_SERVER_URL=http://127.0.0.1:3999 \
      bun run dev -- --port 5176                     # :5176

用法：
    python3 model_catalog_degrade.py [ http://localhost:5176 ]
"""

from __future__ import annotations

import json
import re
import subprocess
import sys
import time
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://localhost:5176").rstrip("/")
FAULT_FILE = "/tmp/apiduo-preview/fault.json"

results: list[tuple[bool, str, str]] = []
vom = ""
obs = None

ERROR_BOUNDARY = ("糟糕！出错了", "Oops! Something went wrong", "出现错误！")


def check(name: str, ok: bool, detail: str = "") -> bool:
    results.append((ok, name, detail))
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail and not ok else ""))
    return ok


def run(args, timeout=180):
    return subprocess.run(["bsk"] + args, capture_output=True, text=True, timeout=timeout)


def sync(max_tokens=14000):
    global vom, obs
    out = run(["sync", "--json", "--max-tokens", str(max_tokens)])
    try:
        data = json.loads(out.stdout.strip())
    except Exception:
        vom = out.stdout
        return vom
    vom = data.get("vom", "")
    obs = data.get("observation_id")
    return vom


def reopen(url):
    global vom, obs
    run(["close"])
    out = run(["open", url, "--width", "1440", "--height", "900",
               "--json", "--max-tokens", "14000"])
    try:
        data = json.loads(out.stdout)
    except Exception:
        data = {}
    vom = data.get("vom", out.stdout)
    obs = data.get("observation_id")
    return vom


def set_fault(mode: str) -> None:
    with open(FAULT_FILE, "w", encoding="utf-8") as fh:
        json.dump({"mode": mode}, fh)


def model_count() -> int | None:
    m = re.search(r"找到\s*(\d+)\s*个模型", vom)
    return int(m.group(1)) if m else None


def has_error_boundary() -> bool:
    return any(text in vom for text in ERROR_BOUNDARY)


def degraded_case(mode: str, label: str) -> None:
    print(f"\n== {label}（fault={mode}）==")
    set_fault(mode)
    started = time.time()
    reopen(f"{BASE}/pricing?degrade={mode}")
    elapsed = time.time() - started

    check(f"{label}：不落到整站错误边界", not has_error_boundary())
    count = model_count()
    check(f"{label}：列表仍然渲染出模型", count is not None and count > 0,
          f"找到={count}")
    # 价格是 pricing 接口给的，目录挂了不该影响它
    check(f"{label}：卡片仍显示价格列",
          bool(re.search(r"(输入|输出|Input|Output)", vom)))
    check(f"{label}：目录为空时隐藏场景行", "写代码" not in vom)
    check(f"{label}：首屏耗时正常", elapsed < 30, f"{elapsed:.1f}s")


def main() -> int:
    # 先确认代理是通的，否则后面测的是「后端挂了」而不是「目录挂了」
    set_fault("ok")
    try:
        with urllib.request.urlopen(BASE + "/api/models", timeout=15) as resp:
            ok_shape = isinstance(json.loads(resp.read()).get("data"), list)
    except Exception as exc:  # noqa: BLE001
        print(f"无法访问 {BASE}/api/models: {exc}")
        return 1
    check("基座可用：目录返回数组", ok_shape)

    degraded_case("500", "目录 500")
    degraded_case("object", "目录返回错误形状")

    # 慢目录：价格先到，页面不该等目录
    print("\n== 目录 8s 延迟 ==")
    set_fault("delay")
    reopen(f"{BASE}/pricing?degrade=delay")
    deadline = time.time() + 6
    first_count = None
    while time.time() < deadline:
        sync(14000)
        first_count = model_count()
        if first_count:
            break
        time.sleep(0.5)
    check("慢目录：价格先渲染，不等目录", bool(first_count), f"6s 内未出列表")
    check("慢目录：未落到错误边界", not has_error_boundary())

    # 恢复后必须自动回到完整形态
    print("\n== 恢复 ==")
    set_fault("ok")
    reopen(f"{BASE}/pricing?degrade=recovered")
    check("恢复后场景行回来", "写代码" in vom)
    check("恢复后仍有模型列表", (model_count() or 0) > 0, f"找到={model_count()}")

    passed = sum(1 for ok, _, _ in results if ok)
    failed = len(results) - passed
    print(f"\n{'=' * 56}\n通过 {passed} / {len(results)}    失败 {failed}")
    if failed:
        for ok, name, detail in results:
            if not ok:
                print(f"  - {name}  [{detail}]")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
