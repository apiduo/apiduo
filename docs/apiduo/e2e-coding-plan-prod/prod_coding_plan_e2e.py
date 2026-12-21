#!/usr/bin/env python3
"""Coding Plan / Token Plan production E2E (runs on jump host, calls https://apiduo.cn).

Creates an isolated fixture (draft Team plan, test user, subscriptions, seats, tokens),
exercises real gateway calls with a cheap production model, checks ledger/usage/export/
gate rebuild/unccertain APIs and infrastructure invariants (MySQL/ClickHouse/Redis via
ssh ai-prod). Prints a fixture JSON at the end for the separate cleanup script.
"""
import csv
import io
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = "https://apiduo.cn"
RUN = time.strftime("%H%M%S")
MODEL = os.environ.get("E2E_MODEL", "glm-5-3-flash")
PASS = 0
FAIL = 0
FAILURES = []


def load_pat():
    text = open("/root/.config/apiduo/pats.yml", encoding="utf-8").read()
    idx = text.find("  apiduo.cn:")
    if idx < 0:
        raise SystemExit("apiduo.cn section missing in pats.yml")
    m = re.search(r"^\s+pat:\s*(\S+)", text[idx:], re.M)
    if not m:
        raise SystemExit("pat missing in apiduo.cn section")
    return m.group(1)


PAT = load_pat()


def check(name, cond, detail=""):
    global PASS, FAIL
    if cond:
        PASS += 1
        print(f"  PASS {name}")
    else:
        FAIL += 1
        FAILURES.append((name, str(detail)[:500]))
        print(f"  FAIL {name} :: {str(detail)[:500]}")
    return bool(cond)


def call(method, path, body=None, token=None, timeout=45, raw=False, headers=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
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


def on_prod(cmd):
    out = subprocess.run(["ssh", "-o", "ConnectTimeout=8", "ai-prod", cmd], capture_output=True, text=True, timeout=60)
    if out.returncode != 0:
        raise RuntimeError(f"ai-prod cmd failed: {out.stderr[-400:]}")
    return out.stdout


def mysql(sql):
    import base64
    b64 = base64.b64encode(sql.encode()).decode()
    cmd = (
        f"echo {b64} | base64 -d > /tmp/e2e_q.sql && "
        "docker exec -i apiduo-cn-mysql sh -c 'exec mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\" apiduo_cn -N -B' < /tmp/e2e_q.sql; "
        "rm -f /tmp/e2e_q.sql"
    )
    out = on_prod(cmd)
    return [line.split("\t") for line in out.strip().splitlines() if line.strip()]


def clickhouse(sql):
    import base64
    b64 = base64.b64encode(sql.encode()).decode()
    cmd = (
        f"echo {b64} | base64 -d > /tmp/e2e_q.sql && "
        "docker exec -i apiduo-cn-clickhouse sh -c 'exec clickhouse-client --user=\"$CLICKHOUSE_USER\" --password=\"$CLICKHOUSE_PASSWORD\" --format TSV' < /tmp/e2e_q.sql; "
        "rm -f /tmp/e2e_q.sql"
    )
    out = on_prod(cmd)
    return [line.split("\t") for line in out.strip().splitlines() if line.strip()]


def redis_cli(*args):
    quoted = " ".join("'" + str(a).replace("'", "'\\''") + "'" for a in args)
    cmd = f"docker exec apiduo-cn-redis sh -c 'export REDISCLI_AUTH=\"$REDIS_PASSWORD\"; redis-cli --raw {quoted}'"
    return on_prod(cmd).strip()


def wait_until(fn, timeout=30, interval=1.0):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        try:
            last = fn()
        except Exception as exc:  # noqa: BLE001
            last = None
            print("    wait error:", exc)
        if last:
            return last
        time.sleep(interval)
    return last


print(f"== PROD Coding Plan E2E RUN={RUN} base={BASE} model={MODEL}")
fixture = {"run": RUN, "base": BASE, "model": MODEL, "plan_ids": [], "sub_ids": [], "user_ids": [], "tokens": [], "operation_ids": [], "audit_event_ids": []}

# ------------------------------------------------------------------ 0. baseline / upgrade checks
print("-- 0. 生产基线：版本、公开目录、升级后存量订阅对账、Gate/维护状态")
code, body = call("GET", "/api/status")
st = (body or {}).get("data") or {}
check("GET /api/status 200 success=true 且 version=0.0.369", code == 200 and body.get("success") is True and st.get("version") == "0.0.369", f"{code} version={st.get('version')}")
check("status setup=true coding_plan_enabled=true announcements_enabled=true",
      st.get("setup") is True and st.get("coding_plan_enabled") is True and st.get("announcements_enabled") is True, str(st)[:200])

code, body = call("GET", "/api/apiduo/coding-plans/public")
pub = data_of((code, body)) or {}
plans_pub = pub.get("plans") or []
titles = [p.get("title") for p in plans_pub]
check("公开目录可访问且按 sort_order 返回 Lite/Pro/Max/Ultra/Team（无 E2E 计划泄露）",
      code == 200 and body.get("success") is True and all(t in titles for t in ("Lite", "Pro", "Max", "Ultra", "Team"))
      and not any("E2E" in str(t) for t in titles), titles)
check("公开目录返回通用模型清单与展示名", pub.get("display_name") == "Token Plan" and len(pub.get("common_models") or []) >= 10, str(pub)[:200])

code, raw = call("GET", "/api/announcements/rss", raw=True)
check("RSS 200 XML", code == 200 and b"<rss" in raw, f"{code} {str(raw)[:120]}")
check("大屏无 k 404", call("GET", "/api/display/announcements")[0] == 404)
check("大屏错 k 404", call("GET", "/api/display/announcements?k=wrong-e2e-key")[0] == 404)

for sid in (7, 8, 9, 13):
    code, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sid}/ledger/reconcile", token=PAT)
    rep = data_of((code, body)) or {}
    check(f"存量订阅 {sid} 升级后账本对账 ok=true 且 issues 为空",
          code == 200 and body.get("success") and rep.get("ok") is True and (rep.get("issues") or []) == [],
          f"{code} ok={rep.get('ok')} issues={rep.get('issues')}")

code, body = call("GET", "/api/apiduo/admin/coding/readiness", token=PAT)
rd = data_of((code, body)) or {}
check("管理端 readiness ready=true redis_ready=true coding_channels>=1",
      code == 200 and body.get("success") is True and rd.get("ready") is True and (rd.get("checks") or {}).get("redis_ready") is True and (rd.get("checks") or {}).get("coding_channels", 0) >= 1, str(rd)[:300])

tables = [r[0] for r in mysql("SHOW TABLES")]
check("新表已迁移：coding_plan_gate_checks / coding_plan_gate_rebuild_ops / task_billing_log_outbox",
      all(t in tables for t in ("coding_plan_gate_checks", "coding_plan_gate_rebuild_ops", "task_billing_log_outbox")), tables)
epochs = mysql("SELECT id, epoch FROM coding_plan_gate_epoches")
ready_val = redis_cli("GET", "coding:v4:gate:ready")
check("Gate epoch 已发布：DB epoch 非空且等于 Redis coding:v4:gate:ready",
      len(epochs) == 1 and len(epochs[0][1]) >= 16 and ready_val == epochs[0][1], f"db={epochs} redis={ready_val}")
locks = mysql("SELECT locked_by, task_id, locked_until - UNIX_TIMESTAMP() FROM system_task_locks WHERE type='coding_plan_maintenance'")
check("维护 leader 租约存在且剩余 > 0s", len(locks) == 1 and int(locks[0][2]) > 0, locks)
comp = mysql("SELECT COUNT(*) FROM coding_plan_gate_compensations WHERE resolved_at=0")
check("补偿队列无未决残留", comp and int(comp[0][0]) == 0, comp)
rec = mysql("SELECT COUNT(*) FROM user_subscriptions WHERE coding_enabled=1 AND coding_gate_recovery=1")
check("存量订阅 gate recovery 标记已清零", rec and int(rec[0][0]) == 0, rec)

# ------------------------------------------------------------------ 1. fixture
print("-- 1. 创建隔离夹具：Team 测试计划、测试用户、订阅")
plan_body = {
    "title": f"E2E Team Prod {RUN} - ignore",
    "coding_enabled": True,
    "coding_model_prefixes": [MODEL],
    "coding_window_5h_quota": 500000,
    "coding_window_week_quota": 2000000,
    "coding_concurrency_limit": 4,
    "coding_token_limit": 8,
    "coding_team_seats": 5,
    "coding_seat_token_limit": 2,
    "coding_seat_concurrency_limit": 2,
    "coding_rpm_limit": 0,
    "coding_reset_limit": 0,
    "price_amount": 9999,
    "total_amount": 10000000,
    "duration_unit": "month",
    "duration_value": 1,
}
code, body = call("POST", "/api/apiduo/admin/coding/plans", plan_body, PAT)
plan = data_of((code, body)) or {}
plan_id = plan.get("id")
check("创建 Team 测试计划（草稿）成功且回显 Team 字段",
      code == 200 and body.get("success") and plan_id and plan.get("coding_team_seats") == 5
      and plan.get("coding_seat_token_limit") == 2 and plan.get("coding_seat_concurrency_limit") == 2,
      f"{code} {str(body)[:300]}")
if not plan_id:
    print("FATAL: plan creation failed; aborting")
    print("FIXTURE=" + json.dumps(fixture))
    sys.exit(1)
fixture["plan_ids"].append(plan_id)

code, body = call("PUT", f"/api/apiduo/admin/coding/plans/{plan_id}", {"coding_version": plan["coding_version"], "enabled": True}, PAT)
plan = data_of((code, body)) or plan
plan_version = plan.get("coding_version")
check("测试计划上架并出现在公开目录（含 Team 字段）", body.get("success") and plan.get("enabled") is True, str(body)[:300])
code, body = call("GET", "/api/apiduo/coding-plans/public")
pub_titles = [p.get("title") for p in ((data_of((code, body)) or {}).get("plans") or [])]
check("公开目录可见测试计划（随后立即下架）", plan_body["title"] in pub_titles, pub_titles)

username = f"e2eprod_{RUN}"
password = f"E2eProd!{RUN}#9"
code, body = call("POST", "/api/user/", {"username": username, "password": password, "display_name": f"E2E Prod {RUN}", "role": 1}, PAT)
check("管理端创建测试用户", code == 200 and body.get("success") is True, f"{code} {str(body)[:300]}")
code, body = call("GET", f"/api/user/search?keyword={username}", token=PAT)
items = ((data_of((code, body)) or {}).get("items")) or []
check("按关键字找到唯一测试用户", len(items) == 1 and items[0].get("username") == username, str(items)[:300])
user_id = items[0]["id"]
fixture["user_ids"].append(user_id)

code, body = call("POST", "/api/user/login", {"username": username, "password": password})
user_data = data_of((code, body)) or {}
user_token = user_data.get("access_token")
check("测试用户登录成功（拿到会话 access_token）", code == 200 and body.get("success") and bool(user_token), f"{code} {str(body)[:200]}")

# bind then disable plan right away (no real users can buy)
code, body = call("POST", "/api/subscription/admin/bind", {"user_id": user_id, "plan_id": plan_id}, PAT)
check("管理员绑定 Team 订阅给测试用户", code == 200 and body.get("success") is True, f"{code} {str(body)[:300]}")
code, body = call("GET", f"/api/subscription/admin/users/{user_id}/subscriptions", token=PAT)
subs_list = data_of((code, body)) or []
mine = [s["subscription"] for s in subs_list if (s.get("subscription") or {}).get("plan_id") == plan_id]
check("订阅列表含新订阅且快照带 Team 字段",
      len(mine) == 1 and mine[0].get("coding_team_seats") == 5 and mine[0].get("coding_seat_token_limit") == 2
      and mine[0].get("coding_seat_concurrency_limit") == 2, str(subs_list)[:400])
sub_id = mine[0]["id"] if mine else None
fixture["sub_ids"].append(sub_id)

code, body = call("PUT", f"/api/apiduo/admin/coding/plans/{plan_id}", {"coding_version": plan_version, "enabled": False}, PAT)
check("测试计划立即下架", code == 200 and body.get("success") is True and (data_of((code, body)) or {}).get("enabled") is False, str(body)[:200])
code, body = call("GET", "/api/apiduo/coding-plans/public")
pub_titles = [p.get("title") for p in ((data_of((code, body)) or {}).get("plans") or [])]
check("公开目录不再含测试计划", plan_body["title"] not in pub_titles, pub_titles)

# user side overview
code, body = call("GET", "/api/apiduo/coding-plan", token=user_token)
check("用户端 /coding-plan 状态可见新订阅 active", code == 200 and body.get("success") and bool(data_of((code, body))), f"{code} {str(body)[:250]}")

# ------------------------------------------------------------------ 2. seats
print("-- 2. Key 分组（席位）生命周期与校验")
code, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", token=user_token)
lst = data_of((code, body)) or {}
check("新 Team 订阅无历史分组：team_enabled=true used=0 seats=[]",
      lst.get("team_enabled") is True and lst.get("used_seat_slots") == 0 and len(lst.get("seats") or []) == 0, str(lst)[:300])
check("订阅级默认并发 2 与闸门可用", lst.get("coding_seat_concurrency_limit") == 2 and lst.get("concurrency_available") is True, str(lst)[:200])

s_alice = data_of(call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                       {"name": "alice", "kind": "personal", "budget_mode": "soft", "budget_quota": 15000, "concurrency_limit": 0}, user_token))
check("建软预算分组 alice（继承并发帽=2，version=1）",
      bool(s_alice) and s_alice.get("effective_concurrency_limit") == 2 and s_alice.get("budget_mode") == "soft" and s_alice.get("version") == 1, str(s_alice)[:300])
s_alice_id = s_alice["id"]
s_ci = data_of(call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                    {"name": "ci-bot", "kind": "service", "budget_mode": "enforced", "budget_quota": 100000, "concurrency_limit": 1}, user_token))
check("建强制预算分组 ci-bot（覆盖并发=1）",
      bool(s_ci) and s_ci.get("effective_concurrency_limit") == 1 and s_ci.get("budget_mode") == "enforced", str(s_ci)[:300])
s_ci_id = s_ci["id"]
s_proj = data_of(call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats",
                      {"name": "project-x", "kind": "project", "budget_mode": "shared", "note": "shared project bucket"}, user_token))
check("建共享分组 project-x（effective=2）",
      bool(s_proj) and s_proj.get("budget_mode") == "shared" and s_proj.get("effective_concurrency_limit") == 2, str(s_proj)[:300])
s_proj_id = s_proj["id"]

_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "bad-conc", "kind": "project", "concurrency_limit": 5}, user_token)
check("分组并发 5 超过订阅并发 4 被拒", body.get("success") is False and "cannot exceed the subscription concurrency limit" in (body.get("message") or ""), str(body)[:300])
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "bad-soft", "kind": "project", "budget_mode": "soft", "budget_quota": 0}, user_token)
check("软预算目标 0 被拒", body.get("success") is False, str(body)[:300])
for nm in ("extra-a", "extra-b"):
    _, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": nm, "kind": "project"}, user_token)
    check(f"建满名额分组 {nm}", body.get("success") is True, str(body)[:200])
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "over-limit", "kind": "project"}, user_token)
check("超过团队分组名额被拒 coding_team_seat_limit_reached", body.get("success") is False and body.get("code") == "coding_team_seat_limit_reached", str(body)[:300])
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "alice", "kind": "project"}, user_token)
check("分组成员重名被拒 coding_team_seat_name_taken", body.get("success") is False and body.get("code") == "coding_team_seat_name_taken", str(body)[:300])
_, body = call("PATCH", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_proj_id}", {"note": "updated by e2e", "expected_version": 1}, user_token)
check("更新备注版本递增到 2", body.get("success") is True and (data_of((code := 0, body)) or body.get("data") or {}).get("version") == 2, str(body)[:300])
_, body = call("PATCH", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_proj_id}", {"note": "stale", "expected_version": 1}, user_token)
check("陈旧 expected_version 被拒 coding_team_version_conflict", body.get("success") is False and body.get("code") == "coding_team_version_conflict", str(body)[:300])

_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", token=user_token)
lst = data_of((200, body)) or {}
check("分组名额 5/5 且全为 personal/project/service",
      lst.get("used_seat_slots") == 5 and len(lst.get("seats") or []) == 5 and all(s["kind"] in ("personal", "project", "service") for s in lst.get("seats") or []), str(lst)[:200])

# ------------------------------------------------------------------ 3. tokens
print("-- 3. 按分组建 Coding Key")
_, body = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "name": "missing-seat"}, user_token)
check("Team 订阅建 Key 不选分组被拒 coding_team_seat_required", body.get("success") is False and body.get("code") == "coding_team_seat_required", str(body)[:300])
_, body = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "seat_id": 999999, "name": "ghost-key"}, user_token)
check("不存在的分组不可建 Key coding_team_seat_invalid", body.get("success") is False and body.get("code") == "coding_team_seat_invalid", str(body)[:300])


def new_token(seat_id, name):
    _, b = call("POST", "/api/apiduo/coding-plan/tokens", {"subscription_id": sub_id, "seat_id": seat_id, "name": name}, user_token)
    return b, (b.get("data") or {})


b, tok_alice_mac = new_token(s_alice_id, "alice-mac")
key_alice = tok_alice_mac.get("plaintext", "")
check("alice 分组建 Key alice-mac（sk-coding-* 明文只出一次）",
      b.get("success") and key_alice.startswith("sk-coding-") and tok_alice_mac.get("seat_id") == s_alice_id, str(b)[:200])
tok_alice_mac_id = tok_alice_mac.get("id")
b, tok_alice_ci = new_token(s_alice_id, "alice-ci")
check("alice 分组建第 2 把 Key alice-ci", b.get("success") and tok_alice_ci.get("seat_id") == s_alice_id, str(b)[:200])
tok_alice_ci_id = tok_alice_ci.get("id")
fixture["tokens"] += [tok_alice_mac_id, tok_alice_ci_id]
b, _ = new_token(s_alice_id, "alice-third")
check("超过单分组 Key 上限(2)被拒 coding_team_seat_token_limit_reached", b.get("success") is False and b.get("code") == "coding_team_seat_token_limit_reached", str(b)[:300])
b, tok_ci = new_token(s_ci_id, "ci-main")
key_ci = tok_ci.get("plaintext", "")
check("ci-bot 分组建 Key ci-main", b.get("success") and key_ci.startswith("sk-coding-"), str(b)[:200])
tok_ci_id = tok_ci.get("id")
b, tok_proj = new_token(s_proj_id, "proj-key")
key_proj = tok_proj.get("plaintext", "")
check("project-x 分组建 Key proj-key", b.get("success") and key_proj.startswith("sk-coding-"), str(b)[:200])
tok_proj_id = tok_proj.get("id")
fixture["tokens"] += [tok_ci_id, tok_proj_id]

_, body = call("GET", "/api/apiduo/coding-plan/tokens", token=user_token)
tokens = ((data_of((200, body)) or {}).get("tokens")) or []
by_id = {t["id"]: t for t in tokens}
check("Key 清单带 seat_id/seat_name 且共 4 把",
      len(tokens) == 4 and all(by_id[t]["seat_name"] == nm and by_id[t]["seat_id"] == sid for t, nm, sid in
      [(tok_alice_mac_id, "alice", s_alice_id), (tok_ci_id, "ci-bot", s_ci_id), (tok_proj_id, "project-x", s_proj_id)]),
      [(t["id"], t.get("name"), t.get("seat_name")) for t in tokens])

# ------------------------------------------------------------------ 4. real gateway calls + attribution
print(f"-- 4. 真实调用 {MODEL} → 归因 → 用量 / 明细 / 导出 / 对账")


def chat(key, max_tokens=1):
    for attempt in range(8):
        c, b = call("POST", "/v1/chat/completions", {"model": MODEL, "messages": [{"role": "user", "content": "ping"}], "max_tokens": max_tokens}, key, timeout=90)
        code_err = ((b.get("error") or {}).get("code") if isinstance(b, dict) else None)
        if c == 429 and code_err == "coding_seat_concurrency_exhausted" and attempt < 7:
            time.sleep(0.5)
            continue
        return c, b
    return c, b


c1, b1 = chat(key_alice)
check("alice Key 调真实模型成功（200 + usage）", c1 == 200 and isinstance(b1, dict) and (b1.get("usage") or {}).get("total_tokens", 0) > 0, f"{c1} {str(b1)[:300]}")
if c1 != 200:
    print("  WARN: first real model call failed; aborting remaining call assertions to avoid noise")
c_ci, b_ci = chat(key_ci)
check("ci-bot Key 第 1 次调用成功", c_ci == 200, f"{c_ci} {str(b_ci)[:250]}")
c2, b2 = chat(key_alice)
check("alice Key 第 2 次调用成功", c2 == 200, f"{c2} {str(b2)[:250]}")
c_proj, b_proj = chat(key_proj)
check("project-x Key 调用成功", c_proj == 200, f"{c_proj} {str(b_proj)[:250]}")
expected_calls = 4 if c1 == 200 else 0

# enforced budget: lower budget to 1 after first successful call -> next call must be rejected pre-flight (no upstream cost)
_, body = call("PATCH", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_ci_id}", {"budget_quota": 1, "expected_version": 1}, user_token)
if body.get("success"):
    c_budget, b_budget = chat(key_ci)
    check("强制预算用尽后调用 403 coding_seat_budget_exhausted（不走上游）",
          c_budget == 403 and (b_budget.get("error") or {}).get("code") == "coding_seat_budget_exhausted", f"{c_budget} {str(b_budget)[:300]}")
    c_cl, b_cl = call("POST", "/v1/messages", {"model": MODEL, "max_tokens": 1, "messages": [{"role": "user", "content": "ping"}]}, key_ci)
    cl_err = (b_cl.get("error") or {}) if isinstance(b_cl, dict) else {}
    check("Claude 信封（/v1/messages）预算拒绝映射 permission_error 且保留说明",
          c_cl == 403 and cl_err.get("type") == "permission_error" and "Coding Plan seat budget exhausted" in str(cl_err.get("message")), f"{c_cl} {str(b_cl)[:300]}")
else:
    print("  SKIP enforced-budget PATCH:", str(body)[:200])


def fetch_usage():
    _, b = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480", token=user_token)
    d = b.get("data") if b.get("success") else None
    return d if d and (d.get("summary") or {}).get("requests", 0) >= expected_calls and expected_calls > 0 else None


usage = wait_until(fetch_usage, timeout=30, interval=1.5) or {}
summary = usage.get("summary") or {}
budget = usage.get("budget") or {}
seats = {s["seat_id"]: s for s in usage.get("seats") or []}
toks = {t["token_id"]: t for t in usage.get("tokens") or []}
models_agg = {m["model"]: m for m in usage.get("models") or []}
consumed = summary.get("consumed", 0)
check(f"用量汇总在日志落库后出现 {expected_calls} 请求且 consumed>0",
      expected_calls > 0 and summary.get("requests") == expected_calls and consumed > 0, str(summary)[:300])
check("budget: amount_used=cycle_consumed=window_5h_used=window_week_used=consumed 且 gate_available=true",
      budget.get("amount_used") == consumed and budget.get("cycle_consumed") == consumed and budget.get("window_5h_used") == consumed
      and budget.get("window_week_used") == consumed and budget.get("gate_available") is True, str(budget)[:400])
seat_consumed = {sid: (v or {}).get("consumed", 0) for sid, v in seats.items()}
check("按分组聚合净消耗之和 == consumed，且 alice 有 2 次消耗、project-x 1 次、ci-bot 1 次",
      sum(seat_consumed.values()) == consumed and seat_consumed.get(s_alice_id, 0) > 0 and seat_consumed.get(s_ci_id, 0) > 0
      and seat_consumed.get(s_proj_id, 0) > 0 and (seats.get(s_alice_id) or {}).get("occupied_quota") == seat_consumed.get(s_alice_id),
      str(seats)[:500])
check("按 Key 聚合：alice-mac 消耗 == alice 总和、alice-ci=0、ci-main/proj-key > 0",
      (toks.get(tok_alice_mac_id) or {}).get("consumed") == seat_consumed.get(s_alice_id) and (toks.get(tok_alice_ci_id) or {}).get("consumed") == 0
      and (toks.get(tok_ci_id) or {}).get("consumed", 0) > 0 and (toks.get(tok_proj_id) or {}).get("consumed", 0) > 0, str(toks)[:400])
check(f"按模型聚合含 {MODEL} 且请求数 = {expected_calls}",
      (models_agg.get(MODEL) or {}).get("requests") == expected_calls and (models_agg.get(MODEL) or {}).get("consumed") == consumed, str(models_agg)[:300])
check("用量响应无已移除字段 coverage/recent/gate_sampled_at",
      "coverage" not in usage and "recent" not in usage and "gate_sampled_at" not in budget and "seat_budget_alerts_enabled" not in ((data_of(call("GET", "/api/apiduo/admin/coding/plans", token=PAT)[0:2]) or {}) or {}), str(list(usage.keys()))[:200])
opts = usage.get("options") or {}
check("options 返回全量 5 分组/4 Key/模型清单", len(opts.get("seats") or []) == 5 and len(opts.get("tokens") or []) == 4 and MODEL in (opts.get("models") or []), str(opts)[:300])

_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480&seat_id={s_alice_id}", token=user_token)
u1 = data_of((200, body)) or {}
check("按分组筛选 alice：summary consumed == alice，options 不收缩",
      (u1.get("summary") or {}).get("consumed") == seat_consumed.get(s_alice_id) and (u1.get("summary") or {}).get("requests") == 2
      and len((u1.get("options") or {}).get("tokens") or []) == 4, str(u1.get("summary")))

_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480&token_id={tok_ci_id}", token=user_token)
u2 = data_of((200, body)) or {}
u2_seats = {s["seat_id"]: s for s in u2.get("seats") or []}
check("按 Key 筛选 ci-main：汇总仅 ci-bot 消耗，alice 排行 0 但 occupied_quota 保持全量",
      (u2.get("summary") or {}).get("consumed") == seat_consumed.get(s_ci_id) and (u2.get("summary") or {}).get("requests") == 1
      and (u2_seats.get(s_alice_id) or {}).get("consumed") == 0 and (u2_seats.get(s_alice_id) or {}).get("occupied_quota") == seat_consumed.get(s_alice_id),
      str(u2.get("summary")) + str(u2_seats)[:200])

for rng in ("7d", "14d", "30d"):
    _, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range={rng}&tz_offset_minutes=480", token=user_token)
    d = data_of((200, body)) or {}
    check(f"range={rng} 汇总与 cycle 一致 ({expected_calls} 请求)", (d.get("summary") or {}).get("requests") == expected_calls and (d.get("summary") or {}).get("consumed") == consumed, str(d.get("summary")))

# logs pagination
_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/logs?range=cycle&tz_offset_minutes=480&limit=2", token=user_token)
page = data_of((200, body)) or {}
rows_all = list(page.get("rows") or [])
cursor = page.get("next_cursor") or ""
guard = 0
while cursor and guard < 5:
    guard += 1
    _, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/logs?range=cycle&tz_offset_minutes=480&limit=2&cursor={urllib.parse.quote(cursor)}", token=user_token)
    pg = data_of((200, body)) or {}
    rows_all += list(pg.get("rows") or [])
    cursor = pg.get("next_cursor") or ""
check("明细分页 limit=2 跨页无漏无重（共 N 行）且净额合计=汇总",
      len(rows_all) == expected_calls and sum(r.get("consumed", 0) for r in rows_all) == consumed
      and sum(1 for r in rows_all if r.get("token_name") == "alice-mac") == 2
      and all(r.get("model") == MODEL for r in rows_all), f"rows={len(rows_all)} sum={sum(r.get('consumed', 0) for r in rows_all)}")

_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage/export?range=cycle&tz_offset_minutes=480", token=user_token)
ex = data_of((200, body)) or {}
content = ex.get("content") or ""
parsed_rows = list(csv.reader(io.StringIO(content.lstrip("\ufeff"))))
check("导出 CSV：BOM + 12 列新表头 + N 行明细 + 文件名规范",
      content.startswith("\ufeff") and len(parsed_rows) == expected_calls + 1
      and parsed_rows[0] == ["时间", "分组ID", "分组", "KeyID", "Key", "模型", "输入Token", "输出Token", "累计正向扣费", "净消耗额度", "耗时ms", "原始请求ID"]
      and all(r[8] == r[9] and r[5] == MODEL and r[11] != "" for r in parsed_rows[1:])
      and (ex.get("filename") or "").startswith(f"tokenplan-usage-{sub_id}-cycle-"), str(parsed_rows[:2])[:300])

# ClickHouse attribution
def ch_logs():
    rows = clickhouse(f"SELECT coding_subscription_id, coding_seat_id, coding_token_id, coding_origin_request_id, coding_event_kind FROM apiduo_cn_logs.logs WHERE coding_subscription_id = {sub_id} ORDER BY id")
    return rows if len(rows) >= expected_calls else None


ch_rows = wait_until(ch_logs, timeout=20, interval=1.5)
check("ClickHouse logs 写入 N 条归因记录且订阅/分组/Key/原始请求号非空",
      ch_rows is not None and len(ch_rows) >= expected_calls and all(r[0] == str(sub_id) and r[1] in {str(s_alice_id), str(s_ci_id), str(s_proj_id)} and r[2] != "" and r[3] != "" for r in ch_rows),
      f"rows={ch_rows}")
if ch_rows:
    pairs = {(r[1], r[2]) for r in ch_rows}
    check("归因组合正确：alice→alice-mac、ci-bot→ci-main、project-x→proj-key",
          pairs == {(str(s_alice_id), str(tok_alice_mac_id)), (str(s_ci_id), str(tok_ci_id)), (str(s_proj_id), str(tok_proj_id))}, str(pairs))

# ledger reconcile
_, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/ledger/reconcile", token=PAT)
rep = data_of((200, body)) or {}
seat_rep = {s["seat_id"]: s for s in rep.get("seats") or []}
check("账本对账 ok=true：event_balance==amount_used==consumed，0 在途，已结算=N",
      body.get("success") and rep.get("ok") is True and rep.get("event_balance") == consumed and rep.get("amount_used") == consumed
      and rep.get("reserved_reservations") == 0 and rep.get("settled_reservations") == expected_calls and (rep.get("issues") or []) == [], str(rep)[:400])
check("席位投影与事件一致（alice/ci-bot/project-x 投影 == 各自消耗）",
      all((seat_rep.get(sid) or {}).get("ok") and (seat_rep.get(sid) or {}).get("projection_settled") == seat_consumed.get(sid) for sid in (s_alice_id, s_ci_id, s_proj_id)),
      str({k: ((v or {}).get("projection_settled"), (v or {}).get("ok")) for k, v in seat_rep.items()}))

# ------------------------------------------------------------------ 5. delegated scope isolation
print("-- 5. 委派 Coding Key 资源隔离")
for path, label in [("/v1/files", "GET /v1/files"), ("/api/usage/token/", "GET /api/usage/token/"),
                    ("/api/log/token", "GET /api/log/token"), ("/v1/dashboard/billing/subscription", "GET /v1/dashboard/billing/subscription"),
                    ("/v1/realtime", "GET /v1/realtime")]:
    c, b = call("GET", path, token=key_alice)
    err_code = (b.get("error") or {}).get("code") if isinstance(b, dict) else None
    check(f"Key 访问 {label} → 403 coding_scope_not_allowed", c == 403 and err_code == "coding_scope_not_allowed", f"{c} {str(b)[:200]}")
c, b = call("GET", "/v1/models", token=key_alice)
check("Key 访问 /v1/models 200", c == 200 and b.get("success") is True, f"{c} {str(b)[:150]}")

# ------------------------------------------------------------------ 6. pause/resume/archive
print("-- 6. 分组暂停 / 恢复 / 归档")
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_alice_id}/suspend", {}, user_token)
check("暂停 alice 分组成功", body.get("success") and (data_of((200, body)) or {}).get("status") == "suspended", str(body)[:250])
c, b = chat(key_alice)
check("暂停后调用 403 coding_seat_disabled", c == 403 and (b.get("error") or {}).get("code") == "coding_seat_disabled", f"{c} {str(b)[:250]}")
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_alice_id}/resume", {}, user_token)
check("恢复 alice 分组成功", body.get("success") and (data_of((200, body)) or {}).get("status") == "active", str(body)[:250])
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats/{s_ci_id}/archive", {}, user_token)
check("归档 ci-bot 成功", body.get("success") and (data_of((200, body)) or {}).get("status") == "archived", str(body)[:250])
_, body = call("GET", "/api/apiduo/coding-plan/tokens", token=user_token)
tok_ci_after = [t for t in ((data_of((200, body)) or {}).get("tokens") or []) if t["id"] == tok_ci_id]
check("归档后组内 Key 状态 revoked", len(tok_ci_after) == 1 and tok_ci_after[0]["status"] == "revoked", str(tok_ci_after))
c, b = chat(key_ci)
check("归档组 Key 调用被拒（coding_token_revoked / coding_seat_disabled）",
      c == 403 and (b.get("error") or {}).get("code") in ("coding_token_revoked", "coding_seat_disabled"), f"{c} {str(b)[:250]}")
_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", token=user_token)
lst = data_of((200, body)) or {}
check("归档释放名额 used=4 且列表保留 archived 分组",
      lst.get("used_seat_slots") == 4 and any(s["id"] == s_ci_id and s["status"] == "archived" for s in lst.get("seats") or []), str(lst)[:250])
_, body = call("POST", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", {"name": "replacement", "kind": "project"}, user_token)
check("释放名额后可新建 replacement 分组", body.get("success") is True, str(body)[:250])

# archived seat history still queryable
_, body = call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/usage?range=cycle&tz_offset_minutes=480&seat_id={s_ci_id}", token=user_token)
u_arch = data_of((200, body)) or {}
check("归档分组历史用量仍可筛选且 options.seats 含 archived 状态",
      (u_arch.get("summary") or {}).get("consumed") == seat_consumed.get(s_ci_id) and (u_arch.get("summary") or {}).get("requests") == 1
      and any(s["seat_id"] == s_ci_id and s["status"] == "archived" for s in (u_arch.get("options") or {}).get("seats") or []), str(u_arch.get("summary")))

# ------------------------------------------------------------------ 7. team guards
print("-- 7. Team 订阅硬删 / 清零守卫")
_, body = call("DELETE", f"/api/subscription/admin/user_subscriptions/{sub_id}", token=PAT)
check("硬删 Coding 订阅被拒且 message_key 稳定",
      body.get("success") is False and body.get("message_key") == "Coding Plan subscriptions cannot be deleted. Cancel the subscription instead", str(body)[:300])
_, body = call("POST", f"/api/subscription/admin/users/{user_id}/subscriptions/reset", {"plan_id": plan_id}, PAT)
check("清零 Coding 订阅用量被拒且 message_key 稳定",
      body.get("success") is False and body.get("message_key") == "Coding Plan subscription usage cannot be reset", str(body)[:300])
_, body = call("GET", f"/api/subscription/admin/users/{user_id}/subscriptions", token=PAT)
still = [s["subscription"] for s in (data_of((200, body)) or []) if (s.get("subscription") or {}).get("id") == sub_id]
check("被拒后订阅仍 active 且 amount_used 不变",
      len(still) == 1 and still[0]["status"] == "active" and still[0]["amount_used"] == consumed, str(still)[:300])

# ------------------------------------------------------------------ 8. gate rebuild audit ops
print("-- 8. 管理员 Gate 重建审计意图与幂等")
# second subscription for cross-subscription reuse rejection
_, body = call("POST", "/api/subscription/admin/bind", {"user_id": user_id, "plan_id": plan_id}, PAT)
_, body = call("GET", f"/api/subscription/admin/users/{user_id}/subscriptions", token=PAT)
subs_list = data_of((200, body)) or []
sub_ids = [s["subscription"]["id"] for s in subs_list if (s.get("subscription") or {}).get("plan_id") == plan_id]
check("同一用户绑定第二个测试订阅成功", len(sub_ids) == 2, str(sub_ids))
sub2_id = [s for s in sub_ids if s != sub_id][0] if len(sub_ids) == 2 else None
if sub2_id:
    fixture["sub_ids"].append(sub2_id)

op_id = f"e2e-{RUN}-rebuild"
fixture["operation_ids"].append(op_id)
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/gate/rebuild", {"operation_id": op_id, "reason": "production e2e audit parity"}, PAT)
check("重建 Gate 成功且响应回带 operation_id",
      code == 200 and body.get("success") is True and (data_of((code, body)) or {}).get("subscription_id") == sub_id
      and (data_of((code, body)) or {}).get("rebuilt") is True and (data_of((code, body)) or {}).get("operation_id") == op_id, f"{code} {str(body)[:300]}")
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/gate/rebuild", {"operation_id": op_id, "reason": "production e2e audit parity"}, PAT)
check("同 operation_id 重放幂等返回原成功结果", code == 200 and body.get("success") is True and (data_of((code, body)) or {}).get("operation_id") == op_id, f"{code} {str(body)[:300]}")
if sub2_id:
    code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub2_id}/gate/rebuild", {"operation_id": op_id}, PAT)
    check("跨订阅复用同 operation_id 被拒", code != 200 or body.get("success") is False, f"{code} {str(body)[:300]}")
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/gate/rebuild", {"operation_id": "bad id with space"}, PAT)
check("非法 operation_id（空格）被拒 Invalid parameters", body.get("success") is False, str(body)[:250])
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/gate/rebuild", {"operation_id": "x" * 65}, PAT)
check("operation_id 超 64 字符被拒", body.get("success") is False, str(body)[:250])

ops = mysql(f"SELECT operation_id, user_subscription_id, state FROM coding_plan_gate_rebuild_ops WHERE operation_id = '{op_id}'")
check("主库 coding_plan_gate_rebuild_ops 记录 succeeded 且归属正确", len(ops) == 1 and ops[0][0] == op_id and ops[0][1] == str(sub_id) and ops[0][2] == "succeeded", ops)
ev = mysql(f"SELECT JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_id')) FROM coding_plan_gate_rebuild_ops WHERE operation_id = '{op_id}'")
event_id = ev[0][0] if ev else ""
if event_id:
    fixture["audit_event_ids"].append(event_id)


def audit_delivered():
    rows = clickhouse(f"SELECT event_id, action, success FROM apiduo_cn_logs.audit_logs WHERE event_id = '{event_id}' AND action = 'coding_plan.gate_rebuild'")
    return rows if rows else None


audit_rows = wait_until(audit_delivered, timeout=20, interval=1.5) if event_id else None
check("重建审计投递到 ClickHouse audit_logs 且 event_id 与意图快照一致（单条）",
      audit_rows is not None and len(audit_rows) == 1 and audit_rows[0][0] == event_id and audit_rows[0][1] == "coding_plan.gate_rebuild", f"event_id={event_id} rows={audit_rows}")
outbox = mysql(f"SELECT delivered_at FROM audit_outbox WHERE event_id = '{event_id}'") if event_id else []
check("审计 outbox 记录已投递（delivered_at>0）或已清理",
      event_id != "" and (len(outbox) == 0 or int(outbox[0][0]) > 0), outbox)

# ------------------------------------------------------------------ 9. uncertain reservations API
print("-- 9. Uncertain 预扣列表/核销契约")
code, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/uncertain-reservations?cursor=0&limit=50", token=PAT)
page_u = data_of((code, body)) or {}
check("不确定预扣列表可访问且当前无残留（items=[] next_cursor=0）",
      code == 200 and body.get("success") is True and (page_u.get("items") or []) == [] and page_u.get("next_cursor") == 0, f"{code} {str(body)[:300]}")
for qs, label in [("limit=0", "limit=0"), ("limit=101", "limit=101"), ("cursor=-1", "cursor=-1")]:
    c, b = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/uncertain-reservations?{qs}", token=PAT)
    check(f"列表非法参数 {label} 被拒", b.get("success") is False, f"{c} {str(b)[:200]}")
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/uncertain-reservations/nonexistent-req/resolve",
                  {"actual_quota": 0, "expected_revision": 0, "reason": "e2e probe", "evidence": "e2e probe"}, PAT)
check("核销不存在的请求返回 409 coding_uncertain_conflict",
      code == 409 and ((body.get("error") or {}).get("code") == "coding_uncertain_conflict" or body.get("code") == "coding_uncertain_conflict") or (code == 200 and body.get("success") is False),
      f"{code} {str(body)[:300]}")
code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/uncertain-reservations/nonexistent-req/resolve",
                  {"actual_quota": 0, "expected_revision": 0, "reason": "", "evidence": ""}, PAT)
check("核销缺少 reason/evidence 被拒", body.get("success") is False, f"{code} {str(body)[:200]}")

# ------------------------------------------------------------------ 10. Redis/gate invariants post operations
print("-- 10. Redis Gate 窗口与并发键一致性")
red_keys = redis_cli("KEYS", f"coding:v4:window:*:{sub_id}")
hold_exists = redis_cli("EXISTS", f"coding:v1:gate:hold:{sub_id}")
hold_state = redis_cli("KEYS", f"coding:v1:gate:hold:{sub_id}:*")
check("重建后 hold 已释放（coding:v1:gate:hold:<sid> 不存在，applied/generation/snapshot 保留）",
      hold_exists == "0" and "applied" in hold_state and "generation" in hold_state and "snapshot" in hold_state, f"hold={hold_exists} state={hold_state}")
check("v4 窗口键存在（short/long 订阅与 quota/used）", len([k for k in red_keys.splitlines() if k.strip()]) >= 4, red_keys[:300])
concur = redis_cli("KEYS", f"concurrency:v2:subscription:{sub_id}*")
check("无残留并发租约键", concur.strip() == "", concur[:200])

# final ledger reconcile again
_, body = call("GET", f"/api/apiduo/admin/coding/subscriptions/{sub_id}/ledger/reconcile", token=PAT)
rep2 = data_of((200, body)) or {}
check("重建后账本仍 ok=true 且金额未变", rep2.get("ok") is True and rep2.get("amount_used") == consumed and (rep2.get("issues") or []) == [], str(rep2)[:300])
seat_list_final = data_of(call("GET", f"/api/apiduo/coding-plan/subscriptions/{sub_id}/seats", token=user_token)) or {}
check("最终席位列表：usage_available=true 且 occupied_quota 与投影一致",
      all(s.get("usage_available") is True for s in seat_list_final.get("seats") or [])
      and any(s["id"] == s_alice_id and s.get("occupied_quota") == seat_consumed.get(s_alice_id) for s in seat_list_final.get("seats") or []), str(seat_list_final)[:300])

# ------------------------------------------------------------------ summary
print(f"\n== 汇总：PASS={PASS} FAIL={FAIL}")
for name, detail in FAILURES:
    print(f"  FAILED: {name} :: {detail}")
print("FIXTURE=" + json.dumps(fixture))
sys.exit(0 if FAIL == 0 else 1)
