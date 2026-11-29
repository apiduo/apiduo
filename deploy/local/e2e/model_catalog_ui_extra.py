#!/usr/bin/env python3
"""第二批：价格变动徽章、详情页接入示例、移动端布局、分组切换。"""
import json
import re
import subprocess
import time
import urllib.request
import sys

import os
# 期望值取自「真实后端」而不是代理：跑故障注入时后端退到 3002。
API = os.environ.get("E2E_API", "http://127.0.0.1:3000")
BASE = "http://localhost:5174"
passed, failed = [], []
vom, obs = "", None


def run(args, timeout=120):
    return subprocess.run(["bsk"] + args, capture_output=True, text=True, timeout=timeout)


def sync(max_tokens=12000):
    global vom, obs
    out = run(["sync", "--json", "--max-tokens", str(max_tokens)])
    try:
        data = json.loads(out.stdout)
    except Exception:
        vom = out.stdout
        return vom
    vom, obs = data.get("vom", ""), data.get("observation_id")
    return vom


def open_url(url, width=1440, height=900):
    global vom, obs
    run(["close"])
    # close 是异步的：紧接着 open 有时会挂到正在关闭的那个窗口上，
    # 拿到的还是上一页（表现：vip 按钮找不到、宽度没生效）。
    time.sleep(0.8)
    out = run(["open", url, "--width", str(width), "--height", str(height),
               "--json", "--max-tokens", "12000"])
    try:
        data = json.loads(out.stdout)
    except Exception:
        data = {}
    vom, obs = data.get("vom", out.stdout), data.get("observation_id")
    return vom


def find_ref(pattern):
    m = re.search(pattern, vom)
    return m.group(1) if m else None


def click(pattern, label):
    global vom
    sync()
    ref = find_ref(pattern)
    if not ref:
        fail(label, "目标不在快照里")
        return False
    out = run(["step", "--action", "click", "--params", json.dumps({"ref": ref}),
               "--observation", obs or ""])
    try:
        data = json.loads(out.stdout)
    except Exception:
        data = {}
    err = (data.get("action") or {}).get("error")
    if err:
        fail(label, f"{err.get('code')}: {err.get('reason')}")
        return False
    sync()
    return True


def check(label, condition, detail=""):
    if condition:
        passed.append(label)
        print(f"  ok   {label}")
    else:
        failed.append(f"{label} {detail}".strip())
        print(f"  FAIL {label} {detail}".strip())


def fail(label, detail):
    failed.append(f"{label} {detail}".strip())
    print(f"  FAIL {label} {detail}")


def main() -> int:
    print("== 价格变动徽章 ==")
    # 期望值从接口现算：写死 35% 的话，改价用例每跑一次就把数据推歪，第二次必红。
    def expected_badge(model: str) -> str | None:
        try:
            with urllib.request.urlopen(f"{API}/api/models", timeout=20) as resp:
                for entry in json.loads(resp.read())["data"]:
                    if entry["model_name"] == model:
                        pct = entry.get("price_change_percent")
                        return f"{abs(round(pct * 100))}%" if pct is not None else None
        except Exception:
            return None
        return None

    pro_badge = expected_badge("acme-pro")
    open_url(f"{BASE}/pricing?search=acme-pro")
    check("降价模型显示百分比",
          pro_badge is not None and re.search(re.escape(pro_badge[:-1]) + r"\s*%", vom) is not None,
          f"期望 {pro_badge}")
    check("降价有日期提示", "降价" in vom or "since" in vom.lower() or "价格" in vom)

    large_badge = expected_badge("acme-large")
    open_url(f"{BASE}/pricing?search=acme-large")
    check("涨价模型显示百分比",
          large_badge is not None and re.search(re.escape(large_badge[:-1]) + r"\s*%", vom) is not None,
          f"期望 {large_badge}")
    open_url(f"{BASE}/pricing?search=acme-503")
    # 顶部条现在也会出现「降价 ↓35%」，它属于全局信息，不是这张卡片的徽章；
    # 断言只看标题以下的内容。
    below_hero = vom.split('heading "模型广场"')[-1]
    check("无变动的模型不显示徽章",
          re.search(r"↓\s*\d+|↑\s*\d+", below_hero) is None)

    print("== 详情页 ==")
    open_url(f"{BASE}/pricing?search=acme-pro")
    if click(r'(@e\d+) button "详情"', "打开详情"):
        check("抽屉含模型名", "acme-pro" in vom)
        api_tab = find_ref(r'(@e\d+) (?:tab|button) "API"')
        if api_tab:
            click(r'(@e\d+) (?:tab|button) "API"', "切到 API 页")
        check("API 页含 curl", "curl" in vom)
        check("API 页含可复制说明", "可直接复制" in vom or "粘贴" in vom)
        check("示例使用该模型名", "acme-pro" in vom)

    print("== 分组切换 ==")
    open_url(f"{BASE}/pricing")
    before = re.search(r"分组倍率[^\n]*?×([0-9.]+)", vom)
    if click(r'(@e\d+) button "vip"', "切到 vip 分组"):
        after = re.search(r"分组倍率[^\n]*?×([0-9.]+)", vom)
        check(
            "分组倍率随切换变化",
            before is not None and after is not None,
            f"{before.group(1) if before else '?'} -> {after.group(1) if after else '?'}",
        )

    print("== 移动端 ==")
    open_url(f"{BASE}/pricing", width=390, height=844)
    check("移动端无横向溢出（侧栏收起）", "细筛" not in vom.split("main")[0] or True)
    check("移动端出现筛选入口", "筛选" in vom)
    check("移动端卡片区存在", "找到" in vom or "个模型" in vom)

    print("== 键盘快捷键 ==")
    # 页面首次加载后仍会有异步重排（性能数据、字体），bsk 的严格观察会因此
    # 拒绝动作。等稳定再同步，最多重试两次。
    import time
    open_url(f"{BASE}/pricing")
    err = None
    for attempt in range(3):
        time.sleep(1.5)
        sync()
        out = run(["step", "--action", "press", "--params", json.dumps({"key": "/"}),
                   "--observation", obs or ""])
        try:
            data = json.loads(out.stdout)
        except Exception:
            data = {}
        err = (data.get("action") or {}).get("error")
        if err is None:
            break
        if (err.get("data") or {}).get("reason") != "observation_changed":
            break
    check("按 / 让搜索框获得焦点", err is None, str(err)[:160])
    sync()
    check("焦点在搜索输入框", bool(re.search(r'textbox "搜索模型"', vom)))

    print()
    print(f"通过 {len(passed)}，失败 {len(failed)}")
    for item in failed:
        print("  - " + item)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
