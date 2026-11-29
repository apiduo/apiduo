#!/usr/bin/env python3
"""用 bsk 驱动真实浏览器跑模型广场的端到端用例。

bsk 的 ref 在每次 sync 后重新编号，所以这里每次动作前都 sync 一次并从
最新快照里解析目标 ref，不做跨步骤的 ref 缓存。
"""
import json
import re
import subprocess
import sys
import time

BASE = "http://localhost:5174"
passed = []
failed = []
vom = ""
obs = None


def run(args, timeout=120):
    return subprocess.run(
        ["bsk"] + args, capture_output=True, text=True, timeout=timeout
    )


def sync(max_tokens=6000):
    global vom, obs
    out = run(["sync", "--json", "--max-tokens", str(max_tokens)])
    raw = out.stdout.strip()
    try:
        data = json.loads(raw)
    except Exception:
        # 非 JSON 时退回文本快照
        vom = raw
        return vom
    vom = data.get("vom", "")
    obs = data.get("observation_id")
    return vom


def reopen(url):
    """关会话再开：bsk 的 control context 在多次交互后会失效。"""
    global vom, obs
    run(["close"])
    out = run(["open", url, "--width", "1440", "--height", "900",
               "--json", "--max-tokens", "12000"])
    try:
        data = json.loads(out.stdout)
    except Exception:
        data = {}
    vom = data.get("vom", out.stdout)
    obs = data.get("observation_id")
    return vom


def dom(expression):
    """在页面里求值。VOM 拿不到 disabled 之类的状态时用它。"""
    global obs
    sync(12000)
    out = run(["evaluate", expression, "--observation", obs or "", "--json"])
    try:
        return json.loads(out.stdout).get("value")
    except Exception:
        return None


def find_ref(pattern):
    m = re.search(pattern, vom)
    return m.group(1) if m else None


def act(action, params, label):
    """每次都重新 sync：refs 在每次交互后重新编号，缓存必失效。"""
    global vom, obs
    sync(12000)
    out = run(
        ["step", "--action", action, "--params", json.dumps(params),
         "--observation", obs or ""]
    )
    body = out.stdout
    try:
        data = json.loads(body)
    except Exception:
        data = {}
    err = (data.get("action") or {}).get("error")
    if err:
        fail(label, f"{err.get('code')}: {err.get('reason')}")
        return False
    # step 只回动作结果（action/post/timing），不带 VOM；动作后必须重新同步。
    sync(12000)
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


def try_click(name, attempts=3):
    """点一次按钮，失败重试。

    页面会在首屏之后补一次热度数据（/api/models-usage），模型列表随之重渲染，
    bsk 的观察会失效并回 permission_denied。这不是产品缺陷，但固定 sleep 不可靠，
    所以每次重试都重新 sync 取新 ref。
    """
    global vom, obs
    for _ in range(attempts):
        sync(12000)
        pattern = r'(@e\d+) button "' + re.escape(name)
        ref = find_ref(pattern)
        if ref:
            out = run(
                ["step", "--action", "click", "--params",
                 json.dumps({"ref": ref}), "--observation", obs or ""]
            )
            try:
                data = json.loads(out.stdout)
            except Exception:
                data = {}
            if not (data.get("action") or {}).get("error"):
                sync(12000)
                return True
        time.sleep(0.8)
    return False


def click_button(name, label):
    """按可见文本点按钮；名字可以是完整 label（含计数）或前缀。"""
    if try_click(name):
        return True
    fail(label, f'按钮「{name}」点不到（重试 3 次）')
    return False


def read_tray_text() -> str:
    """直接读对比浮条的 DOM 文本。

    浮条用 portal 挂到 body 末尾，VOM 在卡片多的时候会在它之前被截断，
    所以这里绕开快照读真实 DOM。
    """
    out = run([
        "read", "--selector", '[aria-label="对比选择"]',
        "--fields-json", '[{"key":"text","read":"text"}]', "--json",
    ])
    try:
        data = json.loads(out.stdout)
    except Exception:
        return ""
    return " ".join(
        str(item.get("values", {}).get("text", "")) for item in data.get("items", [])
    )


def wait_for(pattern: str, timeout: float = 10.0) -> bool:
    """等首屏渲染出来。以前这里直接 sync()，靠上一次会话残留的页面，不可靠。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        sync(20000)
        if re.search(pattern, vom):
            return True
        time.sleep(0.4)
    return False


def main() -> int:
    print("== 首屏 ==")
    reopen(f"{BASE}/pricing")
    if not wait_for(r'button "写代码 \d+"'):
        print("首屏未渲染出场景行，后续用例无法执行")
        return 1
    check("页面标题", "模型广场" in vom)
    check("统计数字齐全", bool(re.search(r"\d+ 模型", vom)))
    check("场景标签行存在", bool(re.search(r'button "写代码 \d+"', vom)))
    check("细筛分组存在", "细筛" in vom)
    check("无 @ 前缀伪模型", "@files" not in vom)
    check("卡片有描述", "暂无描述" not in vom or "文本模型" in vom)

    print("== 场景筛选 ==")
    sync(12000)
    # 0 个模型的场景不再可点（点进去必然空态，等于给用户指死路）；
    # 但带 scene 的深链仍然要给出空态，不能白屏。
    empty_chip = re.search(r'(@e\d+) button "生视频(?: 0)?"', vom)
    if empty_chip:
        state = dom(
            """(()=>{const b=[...document.querySelectorAll('button')]
                 .find(x=>x.textContent.trim().startsWith('生视频'));
               return b ? {disabled: b.disabled, opacity: getComputedStyle(b).opacity} : null})()"""
        )
        check("0 结果的场景不可点",
              bool(state and state.get("disabled")), f"{state}")
    reopen(f"{BASE}/pricing?scene=video")
    check("空场景深链显示 0 个模型",
          "找到 0 个模型" in vom or "未找到模型" in vom)
    m_all = re.search(r'(@e\d+) button "全部(?: \d+)?"', vom)
    if m_all:
        act("click", {"ref": m_all.group(1)}, "回到全部")
    sync(12000)
    code_scene = re.search(r'button "(写代码 (\d+))"', vom)
    if code_scene and click_button(code_scene.group(1), "点写代码"):
        expected = int(code_scene.group(2))
        after = re.search(r"找到 (\d+) 个模型", vom)
        check(
            "场景筛选生效",
            after is not None and int(after.group(1)) == expected,
            f"期望 {expected} 实得 {after.group(1) if after else '?'}",
        )

    print("== 搜索与别名 ==")
    # bsk 对输入框有防误填策略（fill 返回 dispatched:false），改走 URL ——
    # 地址栏同步是这一版的功能，链接本身就是用户路径。
    reopen(f"{BASE}/pricing?search=acme-filter")
    found = re.search(r"找到 (\d+) 个模型", vom)
    check(
        "搜别名只命中主模型",
        found is not None and int(found.group(1)) == 1,
        f"实得 {found.group(1) if found else '?'} 个",
    )
    check("卡片显示别名数量", "个别名" in vom)

    print("== 视图切换 ==")
    if click_button("表格视图", "切表格"):
        sync()
        check("表格含输入→输出列", "输入" in vom and "输出" in vom)
        check("表格含上下文列", "上下文" in vom)
    if click_button("能力矩阵", "切矩阵"):
        sync()
        check("矩阵列头可点", bool(re.search(r'button "函数调用"', vom)))

    print("== 矩阵列头筛选 ==")
    head = find_ref(r'(@e\d+) button "函数调用"')
    if head:
        act("click", {"ref": head}, "点能力列头")
        sync()
        found = re.search(r"找到 (\d+) 个模型", vom)
        check("列头筛选后计数变化", found is not None and int(found.group(1)) > 0)

    print("== 对比 ==")
    # 前面的视图切换可能停在矩阵/表格，直接回列表页最省事，也避免依赖按钮态。
    reopen(f"{BASE}/pricing")
    wait_for(r'checkbox "对比 ', 10)
    # 必须选两个不同的模型：第二次如果又抓到同一个 checkbox，就是把它取消掉，
    # 浮条只会显示 1 个（以前这里就是这么假绿的）。
    names = re.findall(r'checkbox "对比 ([^"]+)"', vom)
    picked = names[:2]
    for index, name in enumerate(picked, start=1):
        sync(12000)
        ref = find_ref(r'(@e\d+) checkbox "对比 ' + re.escape(name) + r'"')
        if ref:
            act("click", {"ref": ref}, f"勾选第{index}个 {name}")
        time.sleep(0.3)
    time.sleep(0.6)
    tray = read_tray_text()
    check("出现对比浮条", "已选 2 个" in tray or "2 selected" in tray, tray[:80])
    cmp_btn = find_ref(r'(@e\d+) button "对比"')
    if cmp_btn:
        act("click", {"ref": cmp_btn}, "打开对比")
        sync()
        check("对比弹窗打开", "模型对比" in vom or "属性" in vom)

    print("== 控制台与网络 ==")
    out = run(["console", "--level", "error"])
    check("无 console 错误", "error" not in out.stdout.lower() or "0 error" in out.stdout.lower(), out.stdout[:120])
    out = run(["network", "--failed"])
    check("无失败请求", out.stdout.strip() == "" or "no " in out.stdout.lower(), out.stdout[:120])

    print()
    print(f"通过 {len(passed)}，失败 {len(failed)}")
    for item in failed:
        print("  - " + item)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
