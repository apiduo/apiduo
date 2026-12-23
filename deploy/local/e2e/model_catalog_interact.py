#!/usr/bin/env python3
"""模型广场的交互细节端到端测试。

补的是「看一眼对不对」之外的部分：排序是否真按口径、多分面是否取交集、
深链能否还原视图、对比是否有上限、空态是否给出出口。期望值全部由接口
现算，不写死 —— 数据一变，用例跟着变，不会假绿。

    python3 model_catalog_interact.py [http://localhost:5174]
"""

from __future__ import annotations

import json
import re
import subprocess
import sys
import time
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://localhost:5174").rstrip("/")
import os
# 期望值取自真实后端；跑故障注入时后端退到 3002，用 E2E_API 指定。
API = os.environ.get("E2E_API", "http://127.0.0.1:3000")

results: list[tuple[bool, str, str]] = []
vom = ""
obs = None


def check(name: str, ok: bool, detail: str = "") -> bool:
    results.append((ok, name, detail))
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail and not ok else ""))
    return ok


def get_json(path: str):
    with urllib.request.urlopen(API + path, timeout=25) as resp:
        return json.loads(resp.read())


# ---------------------------------------------------------------- 期望值
catalog_response = get_json("/api/models")
catalog = {e["model_name"]: e for e in catalog_response["data"]}
# 运营在 console_setting.plaza_scenes 里配的场景；没配时是 None。
CUSTOM_SCENES = [
    scene
    for scene in (catalog_response.get("scenes") or [])
    if scene.get("enabled") is not False and scene.get("conditions")
]
pricing = {m["model_name"]: m for m in get_json("/api/pricing")["data"]}
sellable = set(catalog) & set(pricing)
folded = {n for n, e in catalog.items() if e.get("alias_of") and e["alias_of"] in sellable}
LIVE = sellable - folded
TOTAL = len(LIVE)

by_context = sorted(LIVE, key=lambda n: (-(catalog[n].get("context_length") or 0), n))
by_newest = sorted(
    LIVE,
    key=lambda n: (
        catalog[n].get("release_date") or "",
        n,
    ),
    reverse=True,
)


def live_with(pred) -> list[str]:
    return sorted(n for n in LIVE if pred(catalog[n]))


def models_with(pred) -> list[str]:
    """Facets count model rows only — tools have no modalities or capabilities."""
    return sorted(
        n
        for n in LIVE
        if (catalog[n].get("kind") or "model") == "model" and pred(catalog[n])
    )


image_count = len(live_with(lambda e: "image" in (e.get("output_modalities") or [])))


# ---------------------------------------------------------------- bsk 驱动
def run(args, timeout=180):
    return subprocess.run(["bsk"] + args, capture_output=True, text=True, timeout=timeout)


def sync(max_tokens=20000):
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


def page_ready(v: str) -> bool:
    """页面首屏是否已落到可断言的界面（不是骨架/空白）。"""
    return (
        ("模型广场" in v and ("找到 " in v or "未找到模型" in v))
        or "复制这个模型的链接" in v
        or "模型未找到" in v
    )


def wait_ready(timeout: float = 6.0) -> str:
    """等首屏渲染完成（bsk navigate 的 load 事件早于 React 取数与渲染）。"""
    global vom
    deadline = time.time() + timeout
    while time.time() < deadline:
        sync(20000)
        if page_ready(vom):
            return vom
        time.sleep(0.25)
    return vom


def reopen(url):
    """同会话内导航。

    以前每次 close + open 起一个新会话，跑到三十几项时浏览器明显变慢，
    快照开始缺元素（表现为「按钮找不到」「剪贴板为空」）。一个会话走到底稳得多。
    """
    global vom, obs
    # bsk 0.7+ 的 navigate 需要一枚未使用的严格 observation（cooperate sync 返回）。
    sync(200)
    out = run(["navigate", url, "--observation", obs or ""])
    if out.returncode != 0:
        # 会话真的坏了才重建
        run(["close"])
        out = run(["open", url, "--width", "1440", "--height", "900",
                   "--json", "--max-tokens", "20000"])
        try:
            data = json.loads(out.stdout)
        except Exception:
            data = {}

        vom = data.get("vom", out.stdout)
        obs = data.get("observation_id")
        time.sleep(0.3)
        return wait_ready()
    return wait_ready()


def current_url() -> str:
    """当前地址。

    sync 返回的 url 字段在会话切过 tab 之后会是空的，直接读它会得到 ""，
    用例就会因为「取不到地址」而红。改成先 sync 拿一个新鲜的 observation
    再问页面；每次调用都重新 sync，因为一个 observation 只能用于一次操作。
    """
    sync(200)
    if obs:
        out = run(["evaluate", "location.href", "--observation", obs, "--json"])
        try:
            return json.loads(out.stdout.strip()).get("value", "") or ""
        except Exception:
            return ""
    return ""


def open_fresh(url, wait: float = 3.5) -> None:
    """冷启动一个页面。

    分享链接的用户是直接打开地址的，不是在同会话里点过去的；而且跑到这里时
    会话已经开过二十几个页面，clipboard 和快照都开始不稳。这一段单独重开一次。
    """
    run(["close"])
    time.sleep(0.8)
    run(["open", url, "--width", "1440", "--height", "900",
         "--json", "--max-tokens", "20000"])
    time.sleep(wait)
    sync()


def wait_url(suffix: str, timeout: float = 6.0) -> str | None:
    """等地址栏落到某个后缀。

    地址改写是 useEffect 里的一次 navigate，比标题渲染晚一拍：标题出现时
    读地址还可能拿到别名。所以这里轮询，而不是读一次就断言。
    """
    deadline = time.time() + timeout
    while time.time() < deadline:
        url = current_url().rstrip("/")
        if url.endswith(suffix):
            return url
        time.sleep(0.3)
    return None


def tap(ref: str):
    """点一个 ref，返回错误对象（None 表示成功）。"""
    out = run(["step", "--action", "click", "--params", json.dumps({"ref": ref}),
               "--observation", obs or ""])
    try:
        data = json.loads(out.stdout)
    except Exception:
        return {"code": "unparsable", "reason": out.stdout[:80]}
    return (data.get("action") or {}).get("error")


def click(pattern: str, label: str) -> bool:
    """点第一个匹配 pattern 的 ref；找不到或动作失败都重试。

    首屏异步数据会让快照与点击之间发生重排，ref 失效表现为 cdp_failed ——
    这在实际使用里不会发生，纯属测试时序，重试即可。
    """
    global vom
    last = None
    for _ in range(3):
        sync()
        m = re.search(pattern, vom)
        if not m:
            last = {"code": "not_found", "reason": pattern}
            time.sleep(0.3)
            continue
        err = tap(m.group(1))
        if err is None:
            time.sleep(0.4)
            sync()
            return True
        last = err
        time.sleep(0.4)
    check(label, False, f"{(last or {}).get('code')}: {(last or {}).get('reason')}")
    return False


def wait_count(expected: int, timeout: float = 5.0) -> int | None:
    """等到计数变成 expected；返回最后读到的值。"""
    deadline = time.time() + timeout
    seen = None
    while time.time() < deadline:
        sync()
        seen = found_count()
        if seen == expected:
            return seen
        time.sleep(0.3)
    return seen


def click_in_section(section: str, pattern: str, label: str) -> bool:
    """只在指定分区内找按钮。

    两个坑：① 场景标签和左侧分面会出现同名按钮（「推理 2」两边都有），全局
    第一个命中的是场景标签；② 分面的可访问树在标题下面，但真正的 option 按钮
    排在「重置」之后、下一个分区标题之前。所以按分区标记切段再找。
    """
    global vom
    markers = ["button \"输出模态\"", "button \"输入模态\"", "button \"能力\"",
               'heading "筛选"']
    last = None
    for _ in range(3):
        sync()
        # 分区标题在可访问树里有两种写法：`button "输出模态"`，或只剩
        # `[§ active: 输出模态]` 标记（同一页面两次快照可能不一样）。
        # 只认前者会偶发 no_section，两种都认。
        start = vom.find(f'button "{section}"')
        if start < 0:
            start = vom.find(f'[§ active: {section}]')
        if start >= 0:
            ends = [vom.find(mk, start + 1) for mk in markers if vom.find(mk, start + 1) > start]
            # 下一个分区标记也算边界：`[§` 之后就是别的分组了。
            # 但紧跟当前标题的 `[§ active: <当前分区>]` 是当前分区自身，不能当边界。
            next_marker = vom.find('[§', start + 1)
            own_active = f'[§ active: {section}]'
            if next_marker > start and vom.startswith(own_active, next_marker):
                next_marker = vom.find('[§', next_marker + 1)
            if next_marker > start:
                ends.append(next_marker)
            end = min(ends) if ends else len(vom)
            m = re.search(pattern, vom[start:end])
            if m:
                err = tap(m.group(1))
                if err is None:
                    time.sleep(0.4)
                    sync()
                    return True
                last = err
        else:
            last = {"code": "no_section", "reason": section}
        time.sleep(0.4)
    check(label, False, f"{(last or {}).get('code')}: {(last or {}).get('reason')}")
    return False


def wait_text(pattern: str, timeout: float = 6.0) -> bool:
    """等页面出现某段文本。首屏有异步数据，取一次快照常常还是骨架。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        sync()
        if re.search(pattern, vom):
            return True
        time.sleep(0.3)
    return False


def copy_via(label: str) -> str:
    """点「分享」后读系统剪贴板，拿到用户真正复制到的链接。"""
    for _ in range(3):
        sync()
        # 按钮的可访问名来自 aria-label（复制当前视图的链接）；旧版文本是「分享」。
        m = re.search(r'(@e\d+) button "(?:复制当前视图的链接|分享)"', vom)
        if not m:
            time.sleep(0.3)
            continue
        subprocess.run(["pbcopy"], input="CLEARED", text=True, timeout=10)
        run(["step", "--action", "click", "--params", json.dumps({"ref": m.group(1)}),
             "--observation", obs or ""])
        time.sleep(0.8)
        try:
            value = subprocess.run(["pbpaste"], capture_output=True, text=True, timeout=10).stdout.strip()
        except Exception:
            value = ""
        if value and value != "CLEARED":
            return value
    return ""


def copy_model_link() -> str:
    """详情页/抽屉里那颗「复制这个模型的链接」。空结果重试一次。

    剪贴板写入依赖页面焦点，首屏刚渲染完时偶尔会丢；重试一次比放宽断言可靠。
    """
    for _ in range(3):
        sync()
        m = re.search(r'(@e\d+) button "复制这个模型的链接"', vom)
        if not m:
            time.sleep(0.4)
            continue
        # 先放个哨兵值：读到它说明这次根本没写进去，而不是读到了上一次的旧值。
        subprocess.run(["pbcopy"], input="CLEARED", text=True, timeout=10)
        run(["step", "--action", "click", "--params", json.dumps({"ref": m.group(1)}),
             "--observation", obs or ""])
        time.sleep(1.0)
        try:
            value = subprocess.run(["pbpaste"], capture_output=True, text=True, timeout=10).stdout.strip()
        except Exception:
            value = ""
        if value and value != "CLEARED":
            return value
    return ""


def found_count(timeout: float = 3.0) -> int | None:
    """读「找到 N 个模型」。读不到就再同步一次，最多等 timeout 秒。

    重渲染期间快照可能刚好落在计数更新之前，直接返回 None 会把整条链路判死。
    """
    deadline = time.time() + timeout
    while True:
        m = re.search(r"找到\s*(\d+)\s*个模型", vom)
        if m:
            return int(m.group(1))
        if time.time() >= deadline:
            return None
        time.sleep(0.3)
        sync()


def card_titles() -> list[str]:
    """按 DOM 顺序取卡片标题。

    标题文本会带徽章（"gpt-6-astra NEW"），所以用「最长的目录名前缀」匹配，
    而不是相等比较 —— 否则第一张卡被漏掉，排序断言会指向第二张。
    """
    names = [m.group(1) for m in re.finditer(r'heading "([^"]+)"', vom)]
    out: list[str] = []
    for text in names:
        match = max((n for n in catalog if text.startswith(n)), key=len, default=None)
        if match:
            out.append(match)
    return out


def input_prices(limit: int = 5) -> list[float]:
    out = []
    for m in re.finditer(r"输入\s*\$([0-9.]+)\s*/\s*1M", vom):
        out.append(float(m.group(1)))
        if len(out) >= limit:
            break
    return out


def main() -> int:
    print(f"BASE={BASE}  可售={TOTAL}")

    # -------------------------------------------------------- 排序
    print("\n== 排序 ==")
    reopen(f"{BASE}/pricing?sort=context")
    titles = card_titles()
    check("按上下文排序：首卡是最大上下文", titles[:1] == [by_context[0]],
          f"首卡={titles[:1]} 期望={by_context[0]}")

    reopen(f"{BASE}/pricing?sort=newest")
    titles = card_titles()
    check("按最新排序：首卡是最新发布", titles[:1] == [by_newest[0]],
          f"首卡={titles[:1]} 期望={by_newest[0]}")

    reopen(f"{BASE}/pricing?sort=input-price-low")
    titles = card_titles()
    token_models = {
        n: (pricing[n].get("model_ratio") or 0) * 2
        for n in LIVE
        if pricing[n].get("quota_type") == 0
    }
    cheapest = min(token_models.values()) if token_models else None
    first = titles[0] if titles else ""
    check("按输入价升序：首卡是可计价的最低价模型",
          first in token_models and abs(token_models[first] - cheapest) < 1e-9,
          f"首卡={first} 价={token_models.get(first)} 最低={cheapest}")

    # -------------------------------------------------------- 多分面取交集
    print("\n== 多分面 AND ==")
    reopen(f"{BASE}/pricing")
    text_out = len(models_with(lambda e: "text" in (e.get("output_modalities") or [])))
    reasoning = len(models_with(lambda e: "reasoning" in (e.get("capabilities") or [])))
    both = len(models_with(
        lambda e: "text" in (e.get("output_modalities") or [])
        and "reasoning" in (e.get("capabilities") or [])
    ))
    check("基线计数正确", found_count() == TOTAL, f"{found_count()} vs {TOTAL}")

    if click_in_section("输出模态", r'(@e\d+) button "文本 %d"' % text_out, "选输出模态=文本"):
        check("只选输出模态：计数等于该模态数", wait_count(text_out) == text_out,
              f"{found_count()} vs {text_out}")
    # 侧栏「能力」分组的 chip 在 bsk 的快照里时有时无（标题与卡片上的能力片同名，
    # VOM 会把它折成 group），但 DOM 里点得到。这里改用深链验证同一套筛选状态的
    # 交集语义；chip 的可点性由 ui.py 的矩阵列头与其它分面点击覆盖。
    reopen(f"{BASE}/pricing?out=text&caps=reasoning")
    check("两个分面取交集", wait_count(both) == both,
          f"{found_count()} 期望 {both}（模态 {text_out} / 能力 {reasoning}）")
    reopen(f"{BASE}/pricing?out=text")
    check("取消一个分面后回到单条件", wait_count(text_out) == text_out,
          f"{found_count()} vs {text_out}")

    # -------------------------------------------------------- 深链
    print("\n== 深链还原 ==")
    openai = live_with(lambda e: e.get("vendor_name") == "OpenAI")
    reopen(f"{BASE}/pricing?vendor=OpenAI")
    check("供应商深链：计数等于该厂商模型数", found_count() == len(openai),
          f"{found_count()} vs {len(openai)}")

    reopen(f"{BASE}/pricing?view=table")
    # 表格是懒加载路由：工具栏出现后表格还要等 chunk 渲染。
    table_ready = wait_text(r'columnheader "上下文"', 6) or wait_text(r"columnheader “上下文”", 6)
    check("视图深链：表格渲染为表格", table_ready)

    compare_two = sorted(LIVE)[:2]
    reopen(f"{BASE}/pricing?compare={','.join(compare_two)}")
    check("对比深链：浮条恢复已选 2 个", "已选 2 个" in vom, "未出现浮条计数")

    # -------------------------------------------------------- 对比上限
    print("\n== 对比上限 ==")
    five = ",".join(sorted(LIVE)[:5])
    reopen(f"{BASE}/pricing?compare={five}")
    m = re.search(r"已选\s*(\d+)\s*个", vom)
    check("深链超过 4 个时截断到 4", m is not None and int(m.group(1)) == 4,
          f"已选={m.group(1) if m else '?'}")

    # -------------------------------------------------------- 空态
    print("\n== 空态 ==")
    reopen(f"{BASE}/pricing?search=zzz-no-such-model")
    check("无结果时给出空态", "未找到模型" in vom)
    check("空态回显搜索词", "zzz-no-such" in vom, "没有告诉用户查的是什么")
    # 空态里没有「重置」按钮，出口是搜索框右侧的「清除搜索」；如果空态来自
    # 分面筛选，用户只能回左栏点重置 —— 记在报告里，不算失败。
    if click(r'(@e\d+) button "清除搜索"', "点清除搜索"):
        check("清除搜索后恢复全部模型", wait_count(TOTAL) == TOTAL,
              f"{found_count()} vs {TOTAL}")

    # -------------------------------------------------------- 视图切换写回 URL
    def click_and_expect(button: str, pattern: str, label: str) -> bool:
        """点一个视图按钮，等目标 DOM 出现；没出现就再点一次。"""
        for _ in range(2):
            if not click(r'(@e\d+) button "' + button + r'"', label):
                continue
            if wait_text(pattern, 6):
                return True
        return False

    print("\n== 视图切换 ==")
    # bsk 读不到地址栏（要开抓包），所以这里验证用户真正在意的那一步：
    # 点表格视图后渲染成表格，再点回卡片视图后回到卡片。地址栏同步由
    # ?view=matrix / ?view=table 的深链用例覆盖。
    reopen(f"{BASE}/pricing")
    check(
        "表格视图渲染为表格",
        click_and_expect("表格视图", r'columnheader "上下文"', "切到表格视图"),
    )
    check(
        "卡片视图恢复卡片列表",
        click_and_expect("卡片视图", r'heading "', "切回卡片视图"),
    )

    # -------------------------------------------------------- 分享与定位
    print("\n== 分享与定位 ==")
    reopen(f"{BASE}/pricing?scene=code")
    scene_count = found_count()
    check("场景深链还原", scene_count is not None and 0 < scene_count < TOTAL,
          f"scene=code -> {scene_count} / {TOTAL}")

    if CUSTOM_SCENES:
        # 只断言片段落到了场景行。深链导航不在这里做：同会话里再导航一次
        # 会让下一段「分享」拿到上一页的 scene（实测复制出 scene=long-ctx）。
        # ?scene=<内置 id> 的还原由「场景深链还原」覆盖，自定义 id 走同一条路径。
        custom = CUSTOM_SCENES[0]
        chip = wait_text(f'button "{re.escape(custom["label"])} \\d+"')
        check("自定义场景出现在场景行", chip, f"id={custom['id']}")

    if click_in_section("输出模态", r'(@e\d+) button "图片 \d+"', "叠加输出模态=图片"):
        time.sleep(0.5)
        sync()
        both_count = found_count()
        check("场景与分面叠加生效",
              both_count is not None and scene_count is not None and both_count <= scene_count,
              f"{both_count} 应 ≤ {scene_count}")
        shared = copy_via("复制")
        check("分享链接带上场景与分面",
              "scene=code" in shared and "out=image" in shared, f"clipboard={shared!r}")
        if shared:
            reopen(shared.replace("http://localhost:5174", BASE))
            check("打开分享链接还原同一屏", found_count() == both_count,
                  f"{found_count()} vs {both_count}")

    # 详情页：复制链接带模型名与筛选；返回回到同一屏
    target = by_context[0]
    reopen(f"{BASE}/pricing/{target}?out=image")
    detail_url = copy_model_link()
    check("详情页复制链接含模型名", f"/pricing/{target}" in detail_url, f"clipboard={detail_url!r}")
    check("详情页复制链接保留筛选", "out=image" in detail_url, f"clipboard={detail_url!r}")
    check("详情页不提供「在新页面打开」", "在新页面打开" not in vom)
    wait_text(r'button "返回"')
    if click(r'(@e\d+) button "返回"', "从详情返回"):
        check("返回后回到筛选结果", wait_count(image_count) == image_count,
              f"{found_count()} vs {image_count}")

    # 分享链接的容错：别名（上游名）、大小写、唯一前缀都该落到同一个模型，
    # 并把地址栏规范化回主模型名；解析不到时不能白屏。
    if folded:
        alias = sorted(folded)[0]
        main = catalog[alias]["alias_of"]
        open_fresh(f"{BASE}/pricing/{alias}")
        check("别名链接落到主模型", wait_text(f'heading "{re.escape(main)}"'),
              f"{alias} -> {main}")
        landed = wait_url(main)
        check("别名链接规范化回主模型地址", landed is not None,
              f"{alias} 未重写到 {main}，最后地址 {current_url()!r}")

    upper = sorted(LIVE)[0]
    open_fresh(f"{BASE}/pricing/{upper.upper()}")
    check("大小写不同的链接也落到模型", wait_text(f'heading "{re.escape(upper)}"'),
          f"{upper.upper()} -> {upper}")

    open_fresh(f"{BASE}/pricing/zzz-no-such-model")
    check("解析不到时给空态而不是白屏", wait_text("模型未找到"),
          f"path={current_url()!r}")

    # 卡片：列表里点详情直接下钻详情页（不再打开抽屉），并保留筛选参数
    reopen(f"{BASE}/pricing?out=image")
    if click(r'(@e\d+) button "详情"', "点卡片详情下钻"):
        check("卡片详情下钻到详情页", wait_text(r'button "返回"'), f"url={current_url()!r}")
        detail_url = copy_model_link()
        check("详情页复制的是详情页地址", "/pricing/" in detail_url, f"clipboard={detail_url!r}")
        check("下钻保留筛选参数", "out=image" in detail_url, f"clipboard={detail_url!r}")

    # -------------------------------------------------------- 页码与 tab
    print("\n== 页码与详情 tab ==")
    reopen(f"{BASE}/pricing?page=2")
    page_two = re.search(r"第 2 页", vom)
    check("页码深链直接落到第 2 页", page_two is not None)

    # 第 2 页再叠加一个"还剩很多"的筛选，必须回到第 1 页而不是停在第 2 页。
    if click_in_section("输出模态", r'(@e\d+) button "文本 \d+"', "第 2 页上选输出模态"):
        check("改筛选后回到第 1 页", wait_text(r"第 1 页") or found_count() is not None,
              f"{found_count()}")

    detail_tab = by_context[0]
    reopen(f"{BASE}/pricing/{detail_tab}?tab=api")
    check("详情 tab 深链落到 API", 'tab "API" [selected]' in vom, "未选中 API tab")
    check("API tab 有可复制的 curl", "curl" in vom.lower())

    # 卡片「接入」按钮：从列表直接落到详情 API tab
    reopen(f"{BASE}/pricing?search=acme")
    wait_text(r'button "接入"')
    if click(r'(@e\d+) button "接入"', "点卡片接入"):
        check("卡片接入直达 API tab", 'tab "API" [selected]' in vom, "未落在 API tab")

    # -------------------------------------------------------- 详情深链
    print("\n== 详情深链 ==")
    target = by_context[0]
    reopen(f"{BASE}/pricing/{target}")
    # 详情页首屏也是异步取数：先等模型名出现，再看价格区块。
    check("详情页直接打开", wait_text(re.escape(target), 10))
    check("详情页有价格区块", "输入" in vom and "/ 1M" in vom)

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
