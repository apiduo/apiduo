#!/usr/bin/env python3
"""模型广场个人折扣端到端判据。

验证一条完整链路：折扣规则写入 -> /api/pricing 展开 -> 广场渲染划线价与
折扣标 -> 真实请求按折后价扣费 -> 恢复。

为什么需要它：
  * 折扣只在「登录用户 + 有规则 + 规则命中该组该模型」时出现，任何一环断
    都表现为「广场看不到折扣」，靠单测无法覆盖。2026-11-30 的现场就是
    web/dist 里缺 user_discount_ratios 透传：渲染代码在、数据字段不在，
    页面静默无折扣。
  * 展示必须等于实付。只断言 DOM 不够，末尾用假上游发一次真实请求，
    对 quota 差值做精确比对。

前置：
  1. deploy/local 基座已起（./up.sh --mock），默认走 http://127.0.0.1:39047
  2. 有可登录的 root 账号（E2E_ROOT_USER / E2E_ROOT_PASSWORD）
  3. 浏览器段需要 bsk；没有则跳过（不算失败）

用法：
  python3 discount_plaza_e2e.py [base_url]
  E2E_ROOT_PASSWORD=... python3 discount_plaza_e2e.py http://127.0.0.1:39047
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:39047").rstrip("/")
ROOT_USER = os.environ.get("E2E_ROOT_USER", "root")
ROOT_PASSWORD = os.environ.get("E2E_ROOT_PASSWORD", "E2eTest123!")

MYSQL_CONTAINER = os.environ.get("E2E_MYSQL_CONTAINER", "apiduo-local-mysql")
MYSQL_DB = os.environ.get("E2E_MYSQL_DB", "apiduo_local")
ENV_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".env")

# 默认组通配折扣。所有模型至少有一条可见折扣，广场首屏就能看到，
# 也避免「只有 mock-gpt 一个模型有折扣」造成的观察偏差。
DEFAULT_RATE = 0.8
VIP_MODEL_RATE = 0.35
DEFAULT_MODEL_RATE = 0.9
# 涨价场景：组倍率压到 0.4，0.6 的折扣率反而贵 50%
INCREASE_GROUP_RATIO = 0.4
INCREASE_EXPECTED = "+50%"

MAIN_MODEL = "mock-gpt"
PLAIN_MODEL = "acme-pro"

results: list[tuple[bool, str, str]] = []
skips: list[str] = []


def check(name: str, ok: bool, detail: str = "") -> bool:
    results.append((ok, name, detail))
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail and not ok else ""))
    return ok


def skip(name: str, why: str) -> None:
    skips.append(f"{name}（{why}）")
    print(f"SKIP {name}  [{why}]")


def request(method: str, path: str, body=None, token: str | None = None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Accept", "application/json")
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=25) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(raw)
            except json.JSONDecodeError:
                return resp.status, {"raw": raw}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", "replace")
        try:
            return exc.code, json.loads(raw)
        except json.JSONDecodeError:
            return exc.code, {"raw": raw}
    except Exception as exc:  # noqa: BLE001 - 网络故障要报出来而不是崩掉
        return 0, {"error": str(exc)}


# ---------------------------------------------------------------- 数据库
def mysql_password() -> str | None:
    try:
        with open(ENV_FILE, encoding="utf-8") as fh:
            for line in fh:
                if line.startswith("MYSQL_ROOT_PASSWORD="):
                    return line.split("=", 1)[1].strip()
    except OSError:
        return None
    return None


def db(sql: str) -> list[list[str]] | None:
    if not shutil.which("docker"):
        return None
    pwd = mysql_password()
    if not pwd:
        return None
    proc = subprocess.run(
        ["docker", "exec", "-i", MYSQL_CONTAINER, "mysql",
         "--default-character-set=utf8mb4", "-uroot", f"-p{pwd}", "-N", "-B",
         MYSQL_DB, "-e", sql],
        capture_output=True, text=True, timeout=60,
    )
    if proc.returncode != 0:
        return None
    return [line.split("\t") for line in proc.stdout.strip().splitlines() if line]


def db_available() -> bool:
    rows = db("SELECT 1;")
    return bool(rows and rows[0][0] == "1")


def user_quota(user_id: int = 1) -> int | None:
    rows = db(f"SELECT quota FROM users WHERE id={user_id};")
    if not rows:
        return None
    try:
        return int(rows[0][0])
    except (ValueError, IndexError):
        return None


def root_api_token() -> str | None:
    """发 /v1 请求用的 API key。优先环境变量，否则取本地库里的 root 无限额度令牌。

    凭证只在运行时从库里读，不写进脚本。
    """
    key = os.environ.get("E2E_TOKEN_KEY", "").strip()
    if key:
        return key
    rows = db(
        "SELECT `key` FROM tokens WHERE user_id=1 AND status=1 "
        "AND unlimited_quota=1 ORDER BY id DESC LIMIT 1;"
    )
    if not rows:
        return None
    return rows[0][0].strip() or None


# ---------------------------------------------------------------- 登录
def login() -> tuple[str | None, str]:
    status, payload = request(
        "POST", "/api/user/login",
        {"username": ROOT_USER, "password": ROOT_PASSWORD},
    )
    data = payload.get("data") or {}
    token = data.get("access_token")
    if token:
        return token, ""
    code = payload.get("code") or payload.get("message") or ""
    return None, f"status={status} code={code}"


def pricing(token: str | None = None) -> dict:
    status, payload = request("GET", "/api/pricing", token=token)
    if status != 200:
        return {}
    return payload


# ---------------------------------------------------------------- 折扣配置
def base_rules(now: int) -> list[dict]:
    past = now - 86400
    # 顺序即优先级：精确规则在前，通配在后，过期规则夹在中间用于证明被跳过。
    return [
        {"groups": "default", "models": MAIN_MODEL, "rate": DEFAULT_MODEL_RATE, "until": 0},
        {"groups": "vip", "models": MAIN_MODEL, "rate": VIP_MODEL_RATE, "until": 0},
        {"groups": "vip", "models": "*", "rate": 0.6, "until": 0},
        {"groups": "default", "models": PLAIN_MODEL, "rate": 0.5, "until": past},
        {"groups": "default", "models": "*", "rate": DEFAULT_RATE, "until": 0},
    ]


def put_rules(token: str, rules: list[dict]):
    return request("PUT", "/api/user/1/discounts", {"rules": rules}, token=token)


def get_rules(token: str):
    return request("GET", "/api/user/1/discounts", token=token)


def put_group_ratio(token: str, ratio: dict):
    return request(
        "PUT", "/api/option/",
        {"key": "GroupRatio", "value": json.dumps(ratio)}, token=token,
    )


def _canonical(value) -> str:
    """配置等值比较：排序键、整数/浮点归一，列表顺序保留（规则顺序有优先级含义）。"""
    if isinstance(value, bool) or value is None or isinstance(value, str):
        return json.dumps(value, ensure_ascii=False)
    if isinstance(value, (int, float)):
        return json.dumps(round(float(value), 10))
    if isinstance(value, list):
        return "[" + ",".join(_canonical(item) for item in value) + "]"
    if isinstance(value, dict):
        items = [f"{json.dumps(str(key), ensure_ascii=False)}:{_canonical(value[key])}"
                 for key in sorted(value)]
        return "{" + ",".join(items) + "}"
    return json.dumps(value, ensure_ascii=False, sort_keys=True)


def read_group_ratio(token: str) -> dict | None:
    """管理员视角读取完整 GroupRatio。失败返回 None，绝不回退到用户过滤后的 pricing。"""
    status, payload = request("GET", "/api/option/", token=token)
    if status != 200 or payload.get("success") is not True:
        return None
    for item in payload.get("data") or []:
        if isinstance(item, dict) and item.get("key") == "GroupRatio":
            try:
                parsed = json.loads(item.get("value") or "{}")
            except (TypeError, json.JSONDecodeError):
                return None
            return parsed if isinstance(parsed, dict) else None
    return None


def read_rules(token: str) -> list[dict] | None:
    status, payload = get_rules(token)
    if status != 200 or payload.get("success") is not True:
        return None
    data = payload.get("data") or {}
    rules = data.get("rules")
    return rules if isinstance(rules, list) else []


# ---------------------------------------------------------------- 浏览器（bsk）
class Browser:
    def __init__(self, base: str):
        self.base = base
        self.ok = shutil.which("bsk") is not None
        self.obs: str | None = None

    def run(self, args: list[str], timeout: int = 120) -> str:
        proc = subprocess.run(
            ["bsk"] + args, capture_output=True, text=True, timeout=timeout
        )
        return proc.stdout

    def open(self, path: str) -> str:
        self.run(["close"], timeout=30)
        for _ in range(3):
            raw = self.run([
                "open", self.base + path, "--width", "1440", "--height", "900",
                "--json", "--max-tokens", "12000",
            ])
            try:
                data = json.loads(raw)
            except json.JSONDecodeError:
                time.sleep(1)
                continue
            if data.get("observation_id"):
                self.obs = data["observation_id"]
                return data.get("vom", "")
            time.sleep(1)
        return ""

    def sync(self, max_tokens: int = 12000) -> str:
        raw = self.run(["sync", "--json", "--max-tokens", str(max_tokens)])
        try:
            data = json.loads(raw)
        except json.JSONDecodeError:
            return ""
        self.obs = data.get("observation_id") or self.obs
        return data.get("vom", "")

    def evaluate(self, expression: str):
        """evaluate 依赖当前 observation，页面重排后要重新 sync 再试。"""
        for _ in range(3):
            self.sync(2000)
            if not self.obs:
                time.sleep(1)
                continue
            raw = self.run([
                "evaluate", expression, "--observation", self.obs, "--json",
            ])
            try:
                data = json.loads(raw)
            except json.JSONDecodeError:
                time.sleep(1)
                continue
            if isinstance(data, dict) and "value" in data:
                return data["value"]
            time.sleep(1)
        return None

    def js(self, expression: str):
        return self.evaluate(f"JSON.stringify({expression})")

    def click_selector(self, selector: str) -> bool:
        for _ in range(3):
            self.sync(2000)
            if not self.obs:
                time.sleep(1)
                continue
            raw = self.run(["click", "--selector", selector, "--observation", self.obs])
            if "click ok" in raw or '"code"' not in raw:
                return True
            time.sleep(1)
        return False

    def login_if_needed(self) -> bool:
        """返回是否已登录。React 受控输入要 native setter + input 事件。"""
        path = str(self.evaluate("location.pathname") or "")
        if path.startswith("/pricing"):
            return True
        fill = (
            "(()=>{const set=(el,v)=>{const d=Object.getOwnPropertyDescriptor("
            "HTMLInputElement.prototype,'value');d.set.call(el,v);"
            "el.dispatchEvent(new Event('input',{bubbles:true}));"
            "el.dispatchEvent(new Event('change',{bubbles:true}))};"
            "const u=document.querySelector('input[name=username]');"
            "const p=document.querySelector('input[name=password]');"
            "if(!u||!p)return 'no-form';"
            f"set(u,{json.dumps(ROOT_USER)});set(p,{json.dumps(ROOT_PASSWORD)});"
            "return u.value?'filled':'empty'})()"
        )
        if self.js(fill) != '"filled"':
            return False
        if not self.click_selector("form button[type=submit]"):
            return False
        time.sleep(4)
        self.sync(4000)
        # 公告弹窗会挡住后续导航，能关就关
        self.click_selector('button:has-text("我已阅读")')
        time.sleep(1)
        self.sync(4000)
        return str(self.evaluate("location.pathname") or "").startswith("/pricing")

    def badges(self) -> list[dict]:
        raw = self.evaluate(
            "JSON.stringify(Array.from(document.querySelectorAll('span'))"
            ".filter(e=>/^(?:优惠[<>]?\\d+(?:\\.\\d+)?%|[+-][<>]?\\d+(?:\\.\\d+)?%|[<>]?\\d+(?:\\.\\d+)?% off)$/.test(e.textContent))"
            ".map(e=>({t:e.textContent,c:e.className.includes('destructive')?'destructive':'primary'})))"
        )
        try:
            return json.loads(raw) if raw else []
        except json.JSONDecodeError:
            return []

    def strikes(self) -> int:
        raw = self.evaluate("document.querySelectorAll('s').length")
        try:
            return int(raw)
        except (TypeError, ValueError):
            return 0


def goto(browser: Browser, path: str, wait: float = 3.0) -> None:
    browser.open(path)
    time.sleep(wait)
    browser.sync(12000)


# ---------------------------------------------------------------- 主流程
def main() -> int:
    print(f"base={BASE}  mysql={'yes' if db_available() else 'no'}\n")

    token, why = login()
    if not check("root 登录取得会话", token is not None, why):
        print("登录失败：若返回 AUTH_SESSION_LIMIT，先清理 user_sessions 里的活跃会话。")
        return 1

    # 备份必须以管理员视角读取完整配置；任何一步失败都在首次写入前终止，
    # 否则 finally 可能用不完整快照覆盖原有分组或个人折扣。
    original_rules = read_rules(token)
    original_ratio = read_group_ratio(token)
    backup_ready = original_rules is not None and original_ratio is not None
    check("读取原始折扣规则与 GroupRatio 成功", backup_ready,
          f"rules={'ok' if original_rules is not None else 'fail'} "
          f"ratio={'ok' if original_ratio is not None else 'fail'}")
    if not backup_ready:
        print("备份失败：未写入任何配置，请检查 root 会话与 /api/option/ 返回。")
        return 1
    browser: Browser | None = None
    wrote = False

    try:
        # ------------------------------------------------------------ 写入
        print("== 规则写入 ==")
        wrote = True
        now = int(time.time())
        rules = base_rules(now)
        status, payload = put_rules(token, rules)
        check("写入 5 条规则成功", status == 200 and payload.get("success") is not False,
              f"status={status} msg={payload.get('message')}")

        got = get_rules(token)[1].get("data") or {}
        stored = got.get("rules") or []
        check("回读条数与顺序一致", len(stored) == len(rules)
              and [r.get("rate") for r in stored] == [r.get("rate") for r in rules],
              f"stored={len(stored)}")
        usable = set(got.get("usable_groups") or [])
        check("usable_groups 含规则涉及的组", {"default", "vip"} <= usable,
              f"usable={sorted(usable)}")

        status, payload = put_rules(token, [{"groups": "default", "models": "*", "rate": 1.0}])
        check("rate=1 被拒", status >= 400 or payload.get("success") is False, f"status={status}")
        status, payload = put_rules(token, [{"groups": "default", "models": "*", "rate": 0}])
        check("rate=0 被拒", status >= 400 or payload.get("success") is False, f"status={status}")
        status, payload = put_rules(token, [{"groups": "", "models": "*", "rate": 0.8}])
        check("空分组被拒", status >= 400 or payload.get("success") is False, f"status={status}")
        status, payload = put_rules(token, [
            {"groups": "default", "models": "*", "rate": 0.8} for _ in range(21)
        ])
        check("超过 20 条被拒", status >= 400 or payload.get("success") is False, f"status={status}")

        status, _ = put_rules(token, rules)

        # ------------------------------------------------------------ API 展开
        print("\n== /api/pricing 展开 ==")
        signed = pricing(token)
        ratios = signed.get("user_discount_ratios") or {}
        default_map = ratios.get("default") or {}
        vip_map = ratios.get("vip") or {}
        check("登录返回 default 组通配折扣", default_map.get("*") == DEFAULT_RATE,
              json.dumps(default_map, ensure_ascii=False))
        check("精确规则优先于通配", default_map.get(MAIN_MODEL) == DEFAULT_MODEL_RATE,
              f"{MAIN_MODEL}={default_map.get(MAIN_MODEL)}")
        check("过期规则被跳过（不被 0.5 覆盖）",
              default_map.get(PLAIN_MODEL) is None,
              f"{PLAIN_MODEL}={default_map.get(PLAIN_MODEL)}")
        check("vip 组按规则展开", vip_map.get("*") == 0.6 and vip_map.get(MAIN_MODEL) == VIP_MODEL_RATE,
              json.dumps(vip_map, ensure_ascii=False))

        anon = pricing()
        check("匿名不返回折扣", anon.get("user_discount_ratios") is None,
              json.dumps(anon.get("user_discount_ratios"), ensure_ascii=False))

        status, payload = request("GET", "/api/models")
        catalog_raw = json.dumps(payload, ensure_ascii=False)
        check("公开目录不泄漏折扣字段", "user_discount_ratios" not in catalog_raw)

        status, _ = request("GET", "/api/user/1/discounts")
        check("未登录读折扣被拒", status in (401, 403), f"status={status}")

        # ------------------------------------------------------------ 真实扣费
        print("\n== 真实请求扣费 ==")
        model_row = next((m for m in signed.get("data") or []
                          if m.get("model_name") == MAIN_MODEL), None)
        if model_row is None:
            skip("折扣扣费一致", f"{MAIN_MODEL} 不在定价表")
        elif not db_available():
            skip("折扣扣费一致", "无数据库访问")
        else:
            api_key = root_api_token()
            if not api_key:
                skip("折扣扣费一致", "库里没有 root 令牌，可传 E2E_TOKEN_KEY")
            else:
                ratio = float(model_row.get("model_ratio") or 0)
                completion_ratio = float(model_row.get("completion_ratio") or 1)
                before = user_quota()
                req = urllib.request.Request(
                    BASE + "/v1/chat/completions",
                    data=json.dumps({
                        "model": MAIN_MODEL,
                        "messages": [{"role": "user", "content": "discount billing check"}],
                    }).encode(),
                    headers={
                        "Content-Type": "application/json",
                        "Authorization": f"Bearer {api_key}",
                    },
                    method="POST",
                )
                try:
                    with urllib.request.urlopen(req, timeout=30) as resp:
                        status = resp.status
                        body = json.loads(resp.read().decode("utf-8", "replace"))
                except urllib.error.HTTPError as exc:
                    status = exc.code
                    body = {"raw": exc.read().decode("utf-8", "replace")}
                usage = (body or {}).get("usage") or {}
                prompt_tokens = int(usage.get("prompt_tokens") or 0)
                completion_tokens = int(usage.get("completion_tokens") or 0)
                if status != 200 or prompt_tokens <= 0:
                    check("假上游请求成功", False, f"status={status} body={body}")
                else:
                    # 批量写库有 5s 窗口，轮询到变化为止
                    after = before
                    for _ in range(6):
                        time.sleep(2)
                        after = user_quota()
                        if after is not None and before is not None and after != before:
                            break
                    expected = round(
                        (prompt_tokens + completion_tokens * completion_ratio)
                        * ratio * DEFAULT_MODEL_RATE
                    )
                    actual = (before - after) if (before is not None and after is not None) else None
                    check(f"扣费按 {DEFAULT_MODEL_RATE} 折扣执行",
                          actual == expected,
                          f"tokens={prompt_tokens}/{completion_tokens} ratio={ratio} "
                          f"expected={expected} actual={actual}")

        # ------------------------------------------------------------ 浏览器
        print("\n== 广场渲染（bsk） ==")
        browser = Browser(BASE)
        if not browser.ok:
            skip("广场渲染", "未安装 bsk")
        else:
            goto(browser, "/pricing", 4)
            if not browser.login_if_needed():
                skip("广场渲染", "浏览器登录失败")
            else:
                goto(browser, "/pricing", 4)
                all_badges = browser.badges()
                all_counts: dict[str, int] = {}
                for badge in all_badges:
                    all_counts[badge["t"]] = all_counts.get(badge["t"], 0) + 1
                expected_badge = f"优惠{round((1 - DEFAULT_RATE) * 100)}%"
                check("全部视图显示通配折扣",
                      all_counts.get(expected_badge, 0) > 0,
                      json.dumps(all_counts, ensure_ascii=False))
                check("划线原价存在", browser.strikes() > 0, f"strikes={browser.strikes()}")

                goto(browser, "/pricing?group=vip", 4)
                vip_badges = browser.badges()
                vip_counts: dict[str, int] = {}
                for badge in vip_badges:
                    vip_counts[badge["t"]] = vip_counts.get(badge["t"], 0) + 1
                check("vip 组显示专属折扣 优惠65%",
                      vip_counts.get(f"优惠{round((1 - VIP_MODEL_RATE) * 100)}%", 0) > 0,
                      json.dumps(vip_counts, ensure_ascii=False))
                check("vip 组显示通配折扣 优惠40%", vip_counts.get("优惠40%", 0) > 0,
                      json.dumps(vip_counts, ensure_ascii=False))

                goto(browser, f"/pricing?group=default&search={MAIN_MODEL}", 4)
                one_badges = [b["t"] for b in browser.badges()]
                check("default 组模型专属折扣 优惠10%",
                      f"优惠{round((1 - DEFAULT_MODEL_RATE) * 100)}%" in one_badges,
                      json.dumps(one_badges))

                # 涨价：组倍率压到 0.4，0.6 的折扣率变成 +50%
                print("\n== 涨价提示（资金敏感） ==")
                put_group_ratio(token, {"default": 1, "vip": INCREASE_GROUP_RATIO, "svip": 1})
                status, _ = put_rules(token, rules)
                goto(browser, "/pricing?group=vip", 4)
                up = [b for b in browser.badges() if b["t"] == INCREASE_EXPECTED]
                check(f"折扣高于组倍率显示 {INCREASE_EXPECTED}",
                      len(up) > 0, json.dumps(browser.badges(), ensure_ascii=False))
                check("涨价用 destructive 样式而非静默",
                      bool(up) and all(b["c"] == "destructive" for b in up),
                      json.dumps(up, ensure_ascii=False))

    finally:
        # ------------------------------------------------------------ 还原
        print("\n== 还原 ==")
        restored_ok = False
        if not wrote:
            print("未写入配置，无需还原")
        else:
            try:
                # 原样写回管理员视角备份的完整 GroupRatio 与规则，随后回读做等值校验。
                ratio_status, ratio_payload = put_group_ratio(token, original_ratio)
                rules_payload_in = [
                    {"groups": r.get("groups", ""), "models": r.get("models", ""),
                     "rate": r.get("rate", 0), "until": r.get("until", 0)}
                    for r in original_rules
                ]
                rules_status, rules_payload = put_rules(token, rules_payload_in)
                ratio_saved = ratio_status == 200 and ratio_payload.get("success") is True
                rules_saved = rules_status == 200 and rules_payload.get("success") is True
                current_ratio = read_group_ratio(token)
                current_rules = read_rules(token)
                ratio_same = (current_ratio is not None
                              and _canonical(current_ratio) == _canonical(original_ratio))
                rules_same = (current_rules is not None
                              and _canonical(current_rules) == _canonical(original_rules))
                restored_ok = ratio_saved and rules_saved and ratio_same and rules_same
                check("规则与组倍率还原成功", restored_ok,
                      f"ratio_saved={ratio_saved} rules_saved={rules_saved} "
                      f"ratio_same={ratio_same} rules_same={rules_same} "
                      f"stored_ratio={current_ratio} stored_rules={current_rules}")
                if restored_ok:
                    print("规则与组倍率已还原")
            except Exception as exc:  # noqa: BLE001
                check("规则与组倍率还原成功", False, f"还原异常：{exc}")

        if browser is not None and browser.ok and restored_ok:
            goto(browser, "/pricing?group=vip", 4)
            restored = [b["t"] for b in browser.badges()]
            # 原环境可能没有任何折扣规则：还原后应回到原规则对应的展示，
            # 而不是固定期望测试期间写入的通配折扣。
            if original_rules:
                check("还原后 vip 组折扣恢复", bool(restored), json.dumps(restored))
            else:
                check("还原后不残留测试折扣", not restored, json.dumps(restored))

    # ---------------------------------------------------------------- 汇总
    failed = [r for r in results if not r[0]]
    print(f"\n== 汇总：{len(results) - len(failed)}/{len(results)} 通过，"
          f"{len(skips)} 跳过 ==")
    for ok, name, detail in failed:
        print(f"FAIL {name}  [{detail}]")
    for item in skips:
        print(f"SKIP {item}")
    return 0 if not failed else 1


if __name__ == "__main__":
    sys.exit(main())
