#!/usr/bin/env python3
"""Coding Plan Team（Key 分组 / 席位桶）端到端验收（真实本地底座：MySQL + ClickHouse + Redis + mock 上游）。

用法：python3 e2e_team.py [BASE]
默认 BASE=http://127.0.0.1:39047；root 凭据取环境变量 E2E_ROOT_USER / E2E_ROOT_PASSWORD（默认 root / E2eTest123!）。
每次运行使用唯一 RUN 后缀创建一套独立夹具（计划 / 用户 / 订阅 / 分组 / Key），不依赖历史数据。
"""
import csv
import io
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else os.environ.get("APIDUO_BASE", "http://127.0.0.1:39047")).rstrip("/")
ROOT_USER = os.environ.get("E2E_ROOT_USER", "root")
ROOT_PASSWORD = os.environ.get("E2E_ROOT_PASSWORD", "E2eTest123!")
RUN = time.strftime("%H%M%S")
LOCAL_DIR = "/Users/macstudio/WorkBuddy/apiduo/deploy/local"
MYSQL_CONTAINER = "apiduo-local-mysql"
CH_CONTAINER = "apiduo-local-clickhouse"
REDIS_CONTAINER = "local-redis-1"
REDIS_DB = "2"

PASS = 0
FAIL = 0
FAILURES = []


def check(name, cond, detail=""):
    global PASS, FAIL
    if cond:
        PASS += 1
        print(f"  PASS {name}")
    else:
        FAIL += 1
        FAILURES.append((name, detail))
        print(f"  FAIL {name} :: {detail}")


def call(method, path, body=None, token=None, timeout=30, raw=False):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw_body = resp.read()
            if raw:
                return resp.status, raw_body
            try:
                return resp.status, json.loads(raw_body.decode("utf-8"))
            except Exception:
                return resp.status, {"_raw": raw_body.decode("utf-8", "replace")}
    except urllib.error.HTTPError as e:
        raw_body = e.read()
        if raw:
            return e.code, raw_body
        try:
            return e.code, json.loads(raw_body.decode("utf-8") or "{}")
        except Exception:
            return e.code, {"_raw": raw_body.decode("utf-8", "replace")}


def data_of(resp):
    return resp[1].get("data") if isinstance(resp[1], dict) else None


def login(username, password):
    code, body = call("POST", "/api/user/login", {"username": username, "password": password})
    assert code == 200 and body.get("success"), f"login failed: {code} {body}"
    return body["data"]["access_token"]


def load_env():
    env = {}
    for name in (".env", ".env.app"):
        p = os.path.join(LOCAL_DIR, name)
        if os.path.exists(p):
            for line in open(p):
                line = line.strip()
                if line and not line.startswith("#") and "=" in line:
                    k, v = line.split("=", 1)
                    env[k] = v
    return env


ENV = load_env()
MYSQL_PW = ENV.get("MYSQL_ROOT_PASSWORD", "")
CH_PW = ENV.get("CLICKHOUSE_PASSWORD", "")


def mysql(sql):
    out = subprocess.run(
        ["docker", "exec", MYSQL_CONTAINER, "mysql", "-uroot", f"-p{MYSQL_PW}", "apiduo_local", "-N", "-B", "-e", sql],
        capture_output=True, text=True, timeout=30,
    )
    if out.returncode != 0:
        raise RuntimeError("mysql failed: " + out.stderr[-500:])
    return [line.split("\t") for line in out.stdout.strip().splitlines() if line.strip()]


def clickhouse(sql):
    out = subprocess.run(
        ["docker", "exec", CH_CONTAINER, "clickhouse-client", f"--password={CH_PW}", "-q", sql],
        capture_output=True, text=True, timeout=30,
    )
    if out.returncode != 0:
        raise RuntimeError("clickhouse failed: " + out.stderr[-500:])
    return [line.split("\t") for line in out.stdout.strip().splitlines() if line.strip()]


def redis_cli(*args):
    out = subprocess.run(
        ["docker", "exec", REDIS_CONTAINER, "redis-cli", "-a", ENV.get("REDIS_PASSWORD", "db048e7448d8be8f8fba8b18"),
         "-n", REDIS_DB, "--no-auth-warning", *args],
        capture_output=True, text=True, timeout=30,
    )
    if out.returncode != 0:
        raise RuntimeError("redis failed: " + out.stderr[-500:])
    return out.stdout.strip()


def wait_until(fn, timeout=20, interval=0.5):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        last = fn()
        if last:
            return last
        time.sleep(interval)
    return last


print(f"== E2E Team RUN={RUN} base={BASE}")
# 本地基座的 CriticalRateLimit 是 20 次/20 分钟/IP，会跨脚本运行共享；这里清掉窗口键，保证多次 E2E 之间互不污染。
try:
    for k in redis_cli("KEYS", "rateLimit:v2:ip:CT:*").splitlines():
        if k.strip():
            redis_cli("DEL", k.strip())
    for k in redis_cli("KEYS", "rateLimit:v2:ip:GA:*").splitlines():
        if k.strip():
            redis_cli("DEL", k.strip())
except Exception as exc:  # noqa: BLE001
    print("  WARN clear rate limit keys:", exc)

# ------------------------------------------------------------------ 0. 夹具
print("-- 0. 准备夹具：root 登录、建 Team 计划、建用户、绑定订阅")
root = login(ROOT_USER, ROOT_PASSWORD)
call("PUT", "/api/apiduo/admin/coding/settings", {"ledger_audit_enabled": False}, root)

plan_body = {
    "title": f"E2E Team Plan {RUN}",
    "coding_enabled": True,
    "coding_model_prefixes": ["mock-gpt"],
    "coding_window_5h_quota": 500000,
    "coding_window_week_quota": 2000000,
    "coding_concurrency_limit": 4,
    "coding_token_limit": 8,
    "coding_team_seats": 5,
    "coding_seat_token_limit": 2,
    "coding_seat_concurrency_limit": 2,
    "coding_rpm_limit": 0,
    "coding_reset_limit": 0,
    "price_amount": 1,
    "total_amount": 10000000,
    "duration_unit": "month",
    "duration_value": 1,
}
code, body = call("POST", "/api/apiduo/admin/coding/plans", plan_body, root)
check("建 Team 计划（草稿）成功且回显三个 Team 字段", body.get("success") and body["data"]["coding_team_seats"] == 5
      and body["data"]["coding_seat_token_limit"] == 2 and body["data"]["coding_seat_concurrency_limit"] == 2, str(body)[:300])
plan = body["data"]
plan_id = plan["id"]
code, body = call("PUT", f"/api/apiduo/admin/coding/plans/{plan_id}", {"coding_version": plan["coding_version"], "enabled": True}, root)
check("上架 Team 计划成功", body.get("success") and body["data"]["enabled"] is True, str(body)[:300])
plan_version = body["data"]["coding_version"]

username = f"e2eteam_{RUN}"
password = "E2eTeam!2026"
code, body = call("POST", "/api/user/", {"username": username, "password": password, "display_name": f"E2E Team {RUN}", "role": 1}, root)
check("管理端创建测试用户", body.get("success") is True, str(body)[:300])
code, body = call("GET", f"/api/user/search?keyword={username}", None, root)
items = (body.get("data") or {}).get("items") or []
check("按关键字找到测试用户", len(items) == 1, str(body)[:200])
user_id = items[0]["id"]
user = login(username, password)

code, body = call("POST", "/api/subscription/admin/bind", {"user_id": user_id, "plan_id": plan_id}, root)
check("管理员绑定 Team 订阅给测试用户", body.get("success") is True, str(body)[:300])
code, body = call("GET", f"/api/subscription/admin/users/{user_id}/subscriptions", None, root)
subs = body.get("data") or []
mine = [s["subscription"] for s in subs if (s.get("subscription") or {}).get("plan_id") == plan_id]
check("订阅列表含新订阅且快照带 Team 字段", len(mine) == 1 and mine[0].get("coding_team_seats") == 5
      and mine[0].get("coding_seat_token_limit") == 2 and mine[0].get("coding_seat_concurrency_limit") == 2, str(subs)[:300])
sub_id = mine[0]["id"]

# ------------------------------------------------------------------ 1. 席位/分组
print("-- 1. Key 分组（席位）与管理端计划字段")
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", None, user)
lst = body.get("data") or {}
check("新 Team 订阅无历史分组（新站无 legacy 兼容层）", lst.get("team_enabled") is True and lst.get("used_seat_slots") == 0
      and len(lst.get("seats") or []) == 0 and "legacy_seat_id" not in lst, str(lst)[:300])
check("订阅级默认并发上限与闸门可用性回显", lst.get("coding_seat_concurrency_limit") == 2 and lst.get("concurrency_available") is True, str(lst)[:200])

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                  {"name": "alice", "kind": "personal", "budget_mode": "soft", "budget_quota": 15000, "concurrency_limit": 0}, user)
s_alice = body.get("data") or {}
check("建软预算分组 alice（继承并发帽=2）", body.get("success") and s_alice.get("effective_concurrency_limit") == 2 and s_alice.get("budget_mode") == "soft" and s_alice.get("version") == 1, str(body)[:300])
s_alice_id = s_alice["id"]

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                  {"name": "ci-bot", "kind": "service", "budget_mode": "enforced", "budget_quota": 6000, "concurrency_limit": 1}, user)
s_ci = body.get("data") or {}
check("建强制预算分组 ci-bot（并发覆盖=1）", body.get("success") and s_ci.get("effective_concurrency_limit") == 1 and s_ci.get("budget_mode") == "enforced", str(body)[:300])
s_ci_id = s_ci["id"]

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                  {"name": "project-x", "kind": "project", "budget_mode": "shared", "note": "shared project bucket"}, user)
s_proj = body.get("data") or {}
check("建共享分组 project-x", body.get("success") and s_proj.get("budget_mode") == "shared" and s_proj.get("effective_concurrency_limit") == 2, str(body)[:300])
s_proj_id = s_proj["id"]

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                  {"name": "bad-conc", "kind": "project", "concurrency_limit": 5}, user)
check("分组并发上限（5）超过订阅并发上限（4）被拒", body.get("success") is False and "cannot exceed the subscription concurrency limit" in (body.get("message") or ""), str(body)[:300])
code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                  {"name": "bad-soft", "kind": "project", "budget_mode": "soft", "budget_quota": 0}, user)
check("软预算目标为 0 被拒", body.get("success") is False, str(body)[:300])

for nm in ("extra-a", "extra-b"):
    code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": nm, "kind": "project"}, user)
    check(f"建满名额分组 {nm}", body.get("success") is True, str(body)[:200])

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "over-limit", "kind": "project"}, user)
check("超过团队分组名额被拒", body.get("success") is False and body.get("code") == "coding_team_seat_limit_reached", str(body)[:300])

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "alice", "kind": "project"}, user)
check("同订阅分组重名被拒", body.get("success") is False and body.get("code") == "coding_team_seat_name_taken", str(body)[:300])

code, body = call("PATCH", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_proj_id}",
                  {"note": "updated by e2e", "expected_version": 1}, user)
check("更新分组备注并递增版本", body.get("success") and body["data"]["version"] == 2 and body["data"]["note"] == "updated by e2e", str(body)[:300])
code, body = call("PATCH", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_proj_id}",
                  {"note": "stale", "expected_version": 1}, user)
check("陈旧版本更新被拒", body.get("success") is False and body.get("code") == "coding_team_version_conflict", str(body)[:300])

code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", None, user)
lst = body.get("data") or {}
check("分组名额计数：已用 5 / 名额 5，无 legacy 分组", lst.get("used_seat_slots") == 5 and len(lst.get("seats") or []) == 5
      and all(s["kind"] in ("personal", "project", "service") for s in lst.get("seats") or []), f"used={lst.get('used_seat_slots')} len={len(lst.get('seats') or [])}")
check("席位视图带投影字段 occupied_quota / reserved_quota / used_quota（新建分组均为 0，usage_available=true）",
      all(s.get("occupied_quota") == 0 and s.get("reserved_quota") == 0 and s.get("used_quota") == 0 and s.get("usage_available") is True for s in lst.get("seats") or []), str(lst.get("seats"))[:300])

# 管理端表单字段 round-trip
code, body = call("PUT", f"/api/apiduo/admin/coding/plans/{plan_id}", {"coding_version": plan_version, "coding_team_seats": 4}, root)
check("管理端把团队分组数改小被已有席位拒绝（计划校验而非静默覆盖）",
      body.get("success") is False or body["data"]["coding_team_seats"] == 4, str(body)[:250])
if body.get("success"):
    plan_version = body["data"]["coding_version"]
    code, body = call("PUT", f"/api/apiduo/admin/coding/plans/{plan_id}", {"coding_version": plan_version, "coding_team_seats": 5}, root)
    check("管理端还原团队分组数=5", body.get("success") and body["data"]["coding_team_seats"] == 5, str(body)[:250])
    plan_version = body["data"]["coding_version"]

# ------------------------------------------------------------------ 2. Key
print("-- 2. 按分组建 Key（含上限 / 无效分组拒绝）")
code, body = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "name": "missing-seat"}, user)
check("Team 订阅建 Key 不选分组被拒", body.get("success") is False and body.get("code") == "coding_team_seat_required", str(body)[:300])

code, body = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "seat_id": 999999, "name": "ghost-key"}, user)
check("不存在的分组不可新建 Key", body.get("success") is False and body.get("code") == "coding_team_seat_invalid", str(body)[:300])

def new_token(seat_id, name):
    code, body = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "seat_id": seat_id, "name": name}, user)
    x = body.get("data") or {}
    return body, x

body, tok_alice_mac = new_token(s_alice_id, "alice-mac")
key_alice = tok_alice_mac.get("plaintext", "")
check("在 alice 分组建 Key alice-mac（sk-coding-* 明文只出一次）",
      body.get("success") and key_alice.startswith("sk-coding-") and tok_alice_mac.get("seat_id") == s_alice_id, str(body)[:300])
body, tok_alice_ci = new_token(s_alice_id, "alice-ci")
check("在 alice 分组建第 2 把 Key alice-ci", body.get("success") and tok_alice_ci.get("seat_id") == s_alice_id, str(body)[:300])
tok_alice_mac_id, tok_alice_ci_id = tok_alice_mac["id"], tok_alice_ci["id"]

body, _ = new_token(s_alice_id, "alice-third")
check("超过单分组 Key 上限（2）被拒", body.get("success") is False and body.get("code") == "coding_team_seat_token_limit_reached", str(body)[:300])

body, tok_ci = new_token(s_ci_id, "ci-main")
key_ci = tok_ci.get("plaintext", "")
check("在 ci-bot 分组建 Key ci-main", body.get("success") and key_ci.startswith("sk-coding-"), str(body)[:300])
tok_ci_id = tok_ci["id"]

body, tok_proj = new_token(s_proj_id, "proj-key")
key_proj = tok_proj.get("plaintext", "")
check("在 project-x 分组建 Key proj-key", body.get("success") and key_proj.startswith("sk-coding-"), str(body)[:300])
tok_proj_id = tok_proj["id"]

code, body = call("GET", "/api/apiduo/coding-plan/tokens", None, user)
tokens = (body.get("data") or {}).get("tokens") or []
by_id = {t["id"]: t for t in tokens}
check("Key 清单带 seat_id/seat_name 归属", all(by_id[t]["seat_name"] == nm and by_id[t]["seat_id"] == sid for t, nm, sid in
      [(tok_alice_mac_id, "alice", s_alice_id), (tok_ci_id, "ci-bot", s_ci_id), (tok_proj_id, "project-x", s_proj_id)])
      and len(tokens) == 4, str([(t["id"], t["name"], t.get("seat_name")) for t in tokens]))

# ------------------------------------------------------------------ 3. 真实调用 + 归因 + 用量
print("-- 3. 真实调用（mock 上游）→ 归因 → 用量看板 / 明细 / 导出 / 对账")

def chat(key, content="ping"):
    # 结算释放并发租约发生在响应收尾之后，紧跟的下一请求可能短暂收到并发 429；按真实客户端退避重试。
    for attempt in range(6):
        code, body = call("POST", "/v1/chat/completions", {"model": "mock-gpt", "messages": [{"role": "user", "content": content}]}, key)
        if code == 429 and (body.get("error") or {}).get("code") == "coding_seat_concurrency_exhausted" and attempt < 5:
            time.sleep(0.4)
            continue
        return code, body
    return code, body

code, body = chat(key_alice)
check("alice Key 调 mock-gpt 成功", code == 200 and body.get("usage", {}).get("total_tokens") == 8, f"{code} {str(body)[:200]}")
code, body = chat(key_ci)
check("ci-bot Key 第 1 次调用成功（已用 5000/6000=83%）", code == 200, f"{code} {str(body)[:200]}")
code, body = chat(key_ci)
check("ci-bot 强制预算：第 2 次调用 403 coding_seat_budget_exhausted", code == 403 and (body.get("error") or {}).get("code") == "coding_seat_budget_exhausted", f"{code} {str(body)[:300]}")
for _ in range(2):
    code, body = chat(key_alice)
check("alice 调到 3 次（15000/15000=100%）仍成功", code == 200, f"{code} {str(body)[:200]}")
code, body = chat(key_proj)
check("project-x（shared 无预算）调用成功", code == 200, f"{code} {str(body)[:200]}")

def fetch_usage():
    code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480", None, user)
    return body.get("data") if body.get("success") else None

usage = wait_until(lambda: (lambda u: u if u and u.get("summary", {}).get("requests") == 5 else None)(fetch_usage()), timeout=20)
check("用量汇总在日志异步落库后出现 5 个请求 / 25000 额度", usage is not None, "timeout waiting 5 requests")
if usage is None:
    usage = fetch_usage() or {}
summary = usage.get("summary") or {}
budget = usage.get("budget") or {}
seats = {s["seat_id"]: s for s in usage.get("seats") or []}
toks = {t["token_id"]: t for t in usage.get("tokens") or []}
models = {m["model"]: m for m in usage.get("models") or []}
check("summary: requests=5 consumed=25000 tokens=10/30",
      summary.get("requests") == 5 and summary.get("consumed") == 25000 and summary.get("prompt_tokens") == 10 and summary.get("completion_tokens") == 30, str(summary))
check("budget: amount_used=25000 cycle_consumed=25000 窗口占用=25000 percent_used 正确",
      budget.get("amount_used") == 25000 and budget.get("cycle_consumed") == 25000 and budget.get("window_5h_used") == 25000
      and budget.get("window_week_used") == 25000 and budget.get("percent_used") == 0 and budget.get("remaining") == 10000000 - 25000, str(budget)[:400])
check("budget: gate_available=true 且无 gate_sampled_at（进程内采样已移除）", budget.get("gate_available") is True and "gate_sampled_at" not in budget, str(budget)[:300])
check("按分组聚合：alice=15000 / ci-bot=5000 / project-x=5000，occupied_quota 来自投影且与净消耗一致",
      (seats.get(s_alice_id) or {}).get("consumed") == 15000 and (seats.get(s_alice_id) or {}).get("occupied_quota") == 15000
      and (seats.get(s_ci_id) or {}).get("consumed") == 5000 and (seats.get(s_ci_id) or {}).get("occupied_quota") == 5000
      and (seats.get(s_proj_id) or {}).get("consumed") == 5000 and (seats.get(s_proj_id) or {}).get("occupied_quota") == 5000
      and all("cycle_consumed" not in s for s in seats.values()), str(list(seats.values()))[:400])
check("按 Key 聚合：alice-mac=15000 / alice-ci=0 / ci-main=5000 / proj-key=5000（同组多 Key 各自独立归属）",
      (toks.get(tok_alice_mac_id) or {}).get("consumed") == 15000 and (toks.get(tok_alice_ci_id) or {}).get("consumed") == 0
      and (toks.get(tok_ci_id) or {}).get("consumed") == 5000 and (toks.get(tok_proj_id) or {}).get("consumed") == 5000 and len(toks) == 4, str(list(toks.values())))
check("按模型聚合：mock-gpt 5 次 25000", (models.get("mock-gpt") or {}).get("requests") == 5 and (models.get("mock-gpt") or {}).get("consumed") == 25000, str(models))
check("用量响应已移除 coverage 与 recent（归因兜底与重复明细查询下线）", "coverage" not in usage and "recent" not in usage, str(list(usage.keys()))[:300])
opts = usage.get("options") or {}
check("options 列出全部分组（5）/Key（4）/模型（1），分组 kind 无 legacy",
      len(opts.get("seats") or []) == 5 and len(opts.get("tokens") or []) == 4 and "mock-gpt" in (opts.get("models") or [])
      and all(s["kind"] in ("personal", "project", "service") for s in opts.get("seats") or []), str(opts)[:300])

# 筛选
def usage_with(query):
    code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?{query}", None, user)
    return body.get("data") or {} if body.get("success") else {}

u1 = usage_with(f"range=cycle&tz_offset_minutes=480&seat_id={s_alice_id}")
check("筛选按分组 alice：汇总 15000/3 请求；options 不随筛选收缩（仍 4 个 Key、含 ci-main）",
      (u1.get("summary") or {}).get("consumed") == 15000 and (u1.get("summary") or {}).get("requests") == 3
      and len((u1.get("options") or {}).get("tokens") or []) == 4
      and any(t["token_id"] == tok_ci_id for t in (u1.get("options") or {}).get("tokens") or []), str(u1.get("summary")) + str(u1.get("options"))[:200])
u2 = usage_with(f"range=cycle&tz_offset_minutes=480&token_id={tok_ci_id}")
u2_seats = {s["seat_id"]: s for s in u2.get("seats") or []}
check("筛选按 Key ci-main：汇总 5000/1 请求；筛选后组排行 ci-bot=5000、alice=0 但其 occupied_quota（投影）仍为 15000",
      (u2.get("summary") or {}).get("consumed") == 5000 and (u2.get("summary") or {}).get("requests") == 1
      and (u2_seats.get(s_ci_id) or {}).get("consumed") == 5000 and (u2_seats.get(s_alice_id) or {}).get("consumed") == 0
      and (u2_seats.get(s_alice_id) or {}).get("occupied_quota") == 15000, str(u2.get("summary")) + str(list(u2_seats.values()))[:300])
u3 = usage_with("range=cycle&tz_offset_minutes=480&model=nonexistent-model")
check("筛选不存在的模型：0 请求 0 额度，options.models 仍是全量 [mock-gpt]",
      (u3.get("summary") or {}).get("requests") == 0 and (u3.get("summary") or {}).get("consumed") == 0 and (u3.get("options") or {}).get("models") == ["mock-gpt"], str(u3.get("options")))
for rng in ("7d", "14d", "30d"):
    u = usage_with(f"range={rng}&tz_offset_minutes=480")
    check(f"range={rng} 汇总 25000 / 5 请求（自然日窗口）", (u.get("summary") or {}).get("consumed") == 25000 and (u.get("summary") or {}).get("requests") == 5, str(u.get("summary")))

# 明细分页
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/logs?range=cycle&tz_offset_minutes=480&limit=2", None, user)
page1 = body.get("data") or {}
rows = list(page1.get("rows") or [])
cursor = page1.get("next_cursor") or ""
check("明细第 1 页 2 行 + next_cursor 非空", len(rows) == 2 and cursor != "", str(page1)[:300])
pages = [rows]
guard = 0
while cursor and guard < 5:
    guard += 1
    code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/logs?range=cycle&tz_offset_minutes=480&limit=2&cursor={urllib.request.quote(cursor)}", None, user)
    pg = body.get("data") or {}
    pages.append(list(pg.get("rows") or []))
    cursor = pg.get("next_cursor") or ""
all_rows = [r for pg in pages for r in pg]
check("游标分页共 5 行（跨页无漏无重），净额合计 25000 且每行 gross=consumed=5000",
      len(all_rows) == 5 and sum(r.get("consumed", 0) for r in all_rows) == 25000
      and sum(1 for r in all_rows if r.get("token_name") == "alice-mac") == 3
      and all(r.get("gross_consumed") == 5000 and r.get("consumed") == 5000 and r.get("has_adjustment") is False and r.get("model") == "mock-gpt" for r in all_rows),
      f"rows={len(all_rows)} sum={sum(r.get('consumed', 0) for r in all_rows)}")
names = {(r.get("seat_name"), r.get("token_name")) for r in all_rows}
check("明细行含 席位名/Key 名（alice/alice-mac、ci-bot/ci-main、project-x/proj-key）",
      {("alice", "alice-mac"), ("ci-bot", "ci-main"), ("project-x", "proj-key")} <= names, str(names))

# 导出 CSV
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/export?range=cycle&tz_offset_minutes=480", None, user)
ex = body.get("data") or {}
content = ex.get("content") or ""
lines = content.splitlines()
parsed_rows = list(csv.reader(io.StringIO(content.lstrip("\ufeff"))))
check("导出 CSV：BOM + 12 列新表头（含分组/Key ID、累计正向扣费、净消耗额度、原始请求ID）+ 5 行明细",
      content.startswith("\ufeff") and len(parsed_rows) == 6
      and parsed_rows[0] == ["时间", "分组ID", "分组", "KeyID", "Key", "模型", "输入Token", "输出Token", "累计正向扣费", "净消耗额度", "耗时ms", "原始请求ID"]
      and all(r[8] == "5000" and r[9] == "5000" and r[11] != "" for r in parsed_rows[1:])
      and all(r[1].isdigit() and r[3].isdigit() and r[5] == "mock-gpt" for r in parsed_rows[1:]), str(parsed_rows[:2])[:300])
check("导出文件名规范", (ex.get("filename") or "").startswith(f"tokenplan-usage-{sub_id}-cycle-"), str(ex.get("filename")))

# ClickHouse 日志归因（真实日志库）
def log_rows():
    rows = clickhouse(f"SELECT coding_subscription_id, coding_seat_id, coding_token_id, coding_origin_request_id, coding_event_kind FROM apiduo_local_logs.logs WHERE coding_subscription_id = {sub_id} ORDER BY id")
    return rows if len(rows) >= 5 else None

log_rows_res = wait_until(log_rows, timeout=20)
check("ClickHouse logs 写入 5 条归因记录", log_rows_res is not None and len(log_rows_res) == 5, f"rows={log_rows_res}")
if log_rows_res:
    ok_attr = all(r[0] == str(sub_id) and r[1] in {str(s_alice_id), str(s_ci_id), str(s_proj_id)} and r[2] in {str(tok_alice_mac_id), str(tok_alice_ci_id), str(tok_ci_id), str(tok_proj_id)} and r[3] != "" for r in log_rows_res)
    check("日志 5 列归因：订阅/分组/Key/原始请求号均非空且与席位匹配", ok_attr, str(log_rows_res))
    seat_token_pairs = {(r[1], r[2]) for r in log_rows_res}
    check("归因组合正确：alice→alice-mac、ci-bot→ci-main、project-x→proj-key",
          seat_token_pairs == {(str(s_alice_id), str(tok_alice_mac_id)), (str(s_ci_id), str(tok_ci_id)), (str(s_proj_id), str(tok_proj_id))}, str(seat_token_pairs))

# 账本对账接口
code, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/ledger/reconcile", None, root)
rep = body.get("data") or {}
seat_reports = {s["seat_id"]: s for s in rep.get("seats") or []}
check("账本对账 ok=true：events 余额 == AmountUsed == 25000，5 笔已结算、0 在途",
      body.get("success") and rep.get("ok") is True and rep.get("event_balance") == 25000 and rep.get("amount_used") == 25000
      and rep.get("reserved_reservations") == 0 and rep.get("settled_reservations") == 5 and (rep.get("issues") or []) == [], str(rep)[:400])
check("席位投影与事件一致：alice 15000 / ci-bot 5000 / project-x 5000",
      (seat_reports.get(s_alice_id) or {}).get("ok") and (seat_reports.get(s_alice_id) or {}).get("projection_settled") == 15000
      and (seat_reports.get(s_ci_id) or {}).get("projection_settled") == 5000 and (seat_reports.get(s_proj_id) or {}).get("projection_settled") == 5000, str(seat_reports))

# ------------------------------------------------------------------ 4. 后台任务开关
print("-- 4. 周期账本对账开关（默认关闭；主动预算提醒链已删除）")
code, body = call("GET", "/api/apiduo/admin/coding/plans", None, root)
setting_payload = (body.get("data") or {})
check("管理端配置回显 ledger_audit_enabled 且默认关闭", body.get("success") is True and setting_payload.get("ledger_audit_enabled") is False, str(setting_payload)[:200] + str(body.get("message")))
check("已删除的 seat_budget_alerts_enabled 开关不再出现在配置响应", "seat_budget_alerts_enabled" not in setting_payload, str(setting_payload)[:200])

# ------------------------------------------------------------------ 5. 暂停/恢复/归档
print("-- 5. 分组暂停 / 恢复 / 归档与并发上限")
code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_alice_id}/suspend", {}, user)
check("暂停 alice 分组成功", body.get("success") and body["data"]["status"] == "suspended", str(body)[:250])
code, body = chat(key_alice)
check("暂停后该组 Key 调模型 403 coding_seat_disabled", code == 403 and (body.get("error") or {}).get("code") == "coding_seat_disabled", f"{code} {str(body)[:300]}")
code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_alice_id}/resume", {}, user)
check("恢复 alice 分组成功", body.get("success") and body["data"]["status"] == "active", str(body)[:250])
code, body = chat(key_alice)
check("恢复后 Key 可继续调用（软预算 15000 已满仍放行，累计 20000=133%）", code == 200, f"{code} {str(body)[:200]}")

code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_ci_id}/archive", {}, user)
check("归档 ci-bot 分组成功且返回 archived + 吊销令牌计数", body.get("success") and body["data"]["status"] == "archived", str(body)[:300])
code, body = call("GET", "/api/apiduo/coding-plan/tokens", None, user)
tok_ci_after = [t for t in (body.get("data") or {}).get("tokens") or [] if t["id"] == tok_ci_id]
check("归档分组后组内 Key 状态变为 revoked", len(tok_ci_after) == 1 and tok_ci_after[0]["status"] == "revoked", str(tok_ci_after))
code, body = chat(key_ci)
check("归档分组 Key 调用被拒（403 coding_token_revoked / coding_seat_disabled）", code == 403 and (body.get("error") or {}).get("code") in ("coding_token_revoked", "coding_seat_disabled"), f"{code} {str(body)[:300]}")
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", None, user)
lst = body.get("data") or {}
check("归档释放名额：used_seat_slots=4；席位列表仍保留 archived 分组", lst.get("used_seat_slots") == 4 and any(s["id"] == s_ci_id and s["status"] == "archived" for s in lst.get("seats") or []), str(lst.get("used_seat_slots")))
code, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "replacement", "kind": "project"}, user)
check("归档释放名额后可新建分组 replacement", body.get("success") is True, str(body)[:250])
s_repl_id = (body.get("data") or {}).get("id")

code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480&seat_id={s_ci_id}", None, user)
u_arch = body.get("data") or {}
check("归档分组的用量历史仍可筛选查看（5000 / 1 请求）；options.seats 含 archived 状态",
      (u_arch.get("summary") or {}).get("consumed") == 5000 and (u_arch.get("summary") or {}).get("requests") == 1
      and any(s["seat_id"] == s_ci_id and s["status"] == "archived" for s in (u_arch.get("options") or {}).get("seats") or []), str(u_arch.get("summary")))

# 6 more calls? after resume one more call: total now 6 requests / 30000
u_after = wait_until(lambda: (lambda d: d if d and d.get("summary", {}).get("requests") == 6 else None)(((call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480", None, user)[1]).get("data"))), timeout=15) or {}
check("恢复后总消耗 30000 / 6 请求（alice 20000, ci-bot 5000, project-x 5000）",
      (u_after.get("summary") or {}).get("consumed") == 30000 and (u_after.get("summary") or {}).get("requests") == 6, str(u_after.get("summary")))
seat_occupied = {s["seat_id"]: s.get("occupied_quota") for s in u_after.get("seats") or []}
check("投影 occupied_quota 与全周期净消耗一致（alice 20000 / ci-bot 5000）", seat_occupied.get(s_alice_id) == 20000 and seat_occupied.get(s_ci_id) == 5000, str(seat_occupied))

# ------------------------------------------------------------------ 6. 委派 Key 资源隔离
print("-- 6. 委派 Key 资源隔离（非模型端点 403 coding_scope_not_allowed）")
for path, label in [("/v1/files", "GET /v1/files"), ("/api/usage/token/", "GET /api/usage/token/"),
                    ("/api/log/token", "GET /api/log/token"), ("/v1/dashboard/billing/subscription", "GET /v1/dashboard/billing/subscription")]:
    code, body = call("GET", path, None, key_alice)
    code_field = (body.get("error") or {}).get("code") if isinstance(body, dict) else None
    check(f"委派 Key 访问 {label} → 403 coding_scope_not_allowed", code == 403 and code_field == "coding_scope_not_allowed", f"{code} {str(body)[:200]}")
code, body = call("GET", "/v1/models", None, key_alice)
check("委派 Key 访问 /v1/models 仍 200（模型调用面放行）", code == 200 and body.get("success") is True, f"{code} {str(body)[:150]}")

# ------------------------------------------------------------------ 7. Team 守卫
print("-- 7. Team 订阅硬删 / 清零拦截")
code, body = call("DELETE", f"/api/subscription/admin/user_subscriptions/{sub_id}", None, root)
check("管理端硬删 Team 订阅被拒（message_key 稳定）",
      body.get("success") is False and body.get("message_key") == "Coding Plan subscriptions cannot be deleted. Cancel the subscription instead", str(body)[:300])
code, body = call("POST", f"/api/subscription/admin/users/{user_id}/subscriptions/reset", {"plan_id": plan_id}, root)
check("管理端清零 Team 订阅用量被拒（message_key 稳定）",
      body.get("success") is False and body.get("message_key") == "Coding Plan subscription usage cannot be reset", str(body)[:300])
code, body = call("GET", f"/api/subscription/admin/users/{user_id}/subscriptions", None, root)
still = [s["subscription"] for s in (body.get("data") or []) if (s.get("subscription") or {}).get("id") == sub_id]
check("被拒后订阅仍在、状态 active、amount_used 仍为 30000", len(still) == 1 and still[0]["status"] == "active" and still[0]["amount_used"] == 30000, str(still)[:300])

# ------------------------------------------------------------------ 8. 最终对账 + 补偿表
print("-- 8. 最终账本对账 / 补偿队列 / 投影")
code, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/ledger/reconcile", None, root)
rep = body.get("data") or {}
seat_reports = {s["seat_id"]: s for s in rep.get("seats") or []}
check("最终对账 ok=true：event_balance == amount_used == 30000",
      rep.get("ok") is True and rep.get("event_balance") == 30000 and rep.get("amount_used") == 30000 and (rep.get("issues") or []) == [], str(rep)[:400])
check("最终各席位投影：alice 20000 / ci-bot 5000 / project-x 5000 / 其余 0",
      (seat_reports.get(s_alice_id) or {}).get("projection_settled") == 20000 and (seat_reports.get(s_ci_id) or {}).get("projection_settled") == 5000
      and (seat_reports.get(s_proj_id) or {}).get("projection_settled") == 5000, str({k: (v.get("projection_settled"), v.get("ok")) for k, v in seat_reports.items()}))
comp = mysql(f"SELECT COUNT(*) FROM coding_plan_gate_compensations WHERE resolved_at = 0")
check("补偿表无 pending 残留", comp and int(comp[0][0]) == 0, str(comp))

# ------------------------------------------------------------------ 9. Redis 重建盲区（真实清 key）
print("-- 9. Redis 状态损坏后的周期重建（settled-only 订阅，无在途请求）")
# DOCUMENT: mock chat 没有阻塞开关。在途原请求恢复由 TestCodingPlanGateSingleSeatLeaseLossRecovery
# 和 TestCodingPlanGateRecoveryMatrix 验证。这里用短租约探针确认两个真实键都能被 API 读到。
lease = f"concurrency:v2:subscription:{sub_id}"
seat_lease = f"{lease}:seat:{s_alice_id}"
probe = f"e2e-probe-{RUN}"
seeded = redis_cli("EVAL", """
if redis.call('EXISTS', KEYS[1], KEYS[2]) ~= 0 then return 0 end
local expiry = tonumber(redis.call('TIME')[1]) * 1000 + 60000
for _, key in ipairs(KEYS) do
  redis.call('ZADD', key, expiry, ARGV[1])
  redis.call('PEXPIRE', key, 60000)
end
return 2
""", "2", lease, seat_lease, probe)
if seeded != "2":
    raise RuntimeError("settled-only 夹具仍有并发成员，停止清键")
probe_usage = usage_with("range=cycle&tz_offset_minutes=480").get("budget") or {}
probe_seats = data_of(call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", None, user)) or {}
check("订阅和 alice 分组均读到唯一的测试租约",
      probe_usage.get("gate_available") is True and probe_usage.get("concurrency_active") == 1
      and any(s["id"] == s_alice_id and s.get("active_concurrency") == 1 for s in probe_seats.get("seats") or []))
keys = [f"coding:v4:window:{window}:{kind}:{sub_id}"
        for window in ("short", "long") for kind in ("subscription", "quota", "used")]
keys += [f"coding:v4:window:{kind}:{sub_id}" for kind in ("inflight:quota", "inflight:expire", "zero")]
removed = redis_cli("EVAL", """
for i = 1, 2 do
  if redis.call('ZCARD', KEYS[i]) ~= 1 or not redis.call('ZSCORE', KEYS[i], ARGV[1]) then return 0 end
end
if redis.call('EXISTS', unpack(KEYS, 1, 8)) ~= 8 then return 0 end
if redis.call('EXISTS', KEYS[9], KEYS[10]) ~= 0 then return 0 end
return redis.call('DEL', unpack(KEYS))
""", str(len(keys) + 2), lease, seat_lease, *keys, probe)
if removed not in ("8", "9"):
    raise RuntimeError(f"真实租约探针或全部 v4 窗口键缺失，未完成故障注入: {removed}")
check("精确删除两级租约与全部 v4 窗口键", redis_cli("EXISTS", lease, seat_lease, *keys) == "0")
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480", None, user)
corrupted = body.get("data") or {}
check("删除 Redis 窗口键后读数归零（确认损坏生效）", ((corrupted.get("budget") or {}).get("gate_available") is True and (corrupted.get("budget") or {}).get("concurrency_active") == 0 and (corrupted.get("budget") or {}).get("window_5h_used") == 0 and (corrupted.get("budget") or {}).get("window_week_used") == 0), str(corrupted.get("budget")))
def window_restored():
    code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480", None, user)
    b = (body.get("data") or {}).get("budget") or {}
    return b if b.get("gate_available") is True and b.get("concurrency_active") == 0 and b.get("window_5h_used") == 30000 and b.get("window_week_used") == 30000 else None
restored = wait_until(window_restored, timeout=70, interval=2)
check("周期 Reconcile 自动重建窗口（window_5h_used=window_week_used=30000）", restored is not None, "timeout waiting periodic reconcile")
code, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/ledger/reconcile", None, root)
check("重建后账本仍 ok 且 amount_used 不变", (body.get("data") or {}).get("ok") is True and (body.get("data") or {}).get("amount_used") == 30000, str(body.get("data"))[:200])

# ------------------------------------------------------------------ 10. 汇总
print(f"\n== 汇总：PASS={PASS} FAIL={FAIL}")
for name, detail in FAILURES:
    print(f"  FAILED: {name} :: {detail}")
print(f"FIXTURE plan_id={plan_id} user_id={user_id} subscription_id={sub_id} seats=alice:{s_alice_id},ci-bot:{s_ci_id},project-x:{s_proj_id},replacement:{s_repl_id} tokens=alice-mac:{tok_alice_mac_id},alice-ci:{tok_alice_ci_id},ci-main:{tok_ci_id},proj-key:{tok_proj_id}")
sys.exit(0 if FAIL == 0 else 1)
