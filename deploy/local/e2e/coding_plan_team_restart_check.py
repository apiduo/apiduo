#!/usr/bin/env python3
"""重启后「启动全量校验」重建 Redis 窗口的端到端验证（针对 settled-only、无在途请求的订阅）。"""
import json, subprocess, sys, time, urllib.request, urllib.error, os

BASE = "http://127.0.0.1:39047"
SUB = 7
USER = "e2eteam_103942"
PASS = "E2eTeam!2026"
LOCAL = "/Users/macstudio/WorkBuddy/apiduo/deploy/local"
ENV = {}
for name in (".env", ".env.app"):
    for line in open(os.path.join(LOCAL, name)):
        line = line.strip()
        if line and not line.startswith("#") and "=" in line:
            k, v = line.split("=", 1); ENV[k] = v
REDIS_PW = "db048e7448d8be8f8fba8b18"

def call(method, path, body=None, token=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token: req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode() or "{}")

def rc(*args):
    return subprocess.run(["docker","exec","local-redis-1","redis-cli","-a",REDIS_PW,"-n","2","--no-auth-warning",*args],capture_output=True,text=True).stdout.strip()

ok = True
def check(name, cond, detail=""):
    global ok
    print(("  PASS " if cond else "  FAIL ") + name + ("" if cond else " :: " + str(detail)))
    if not cond: ok = False

code, body = call("POST", "/api/user/login", {"username": USER, "password": PASS})
tok = body["data"]["access_token"]
def window():
    c, b = call("GET", f"/api/apiduo/coding-plan/subscriptions/{SUB}/usage?range=cycle&tz_offset_minutes=480", None, tok)
    return (b.get("data") or {}).get("budget") or {}

before = window()
check("重启前窗口占用=30000（settled-only 订阅）", before.get("window_5h_used") == 30000 and before.get("window_week_used") == 30000, before)
for k in rc("KEYS", f"coding:v1:window:*:{SUB}").splitlines():
    if k.strip(): rc("DEL", k.strip())
rc("DEL", f"coding:v1:concurrency:subscription:{SUB}")
after_del = window()
check("清掉窗口键后读数归零（模拟 Redis 丢数据）", after_del.get("window_5h_used") == 0 and after_del.get("window_week_used") == 0, after_del)

t0 = time.time()
r = subprocess.run(["docker","restart","apiduo-local-app"], capture_output=True, text=True, timeout=60)
check("容器重启命令成功", r.returncode == 0, r.stderr[-300:])

# wait healthy
healthy_at = None
for _ in range(60):
    try:
        c, b = call("GET", "/api/status")
        if c == 200 and b.get("success") is True:
            healthy_at = time.time(); break
    except Exception:
        pass
    time.sleep(0.5)
check("应用重启后健康（/api/status 返回 success=true）", healthy_at is not None, "timeout")
elapsed = round((healthy_at or time.time()) - t0, 1)

# startup full scan should rebuild immediately; don't wait for the 30s ticker
restored = None
for _ in range(16):
    w = window()
    if w.get("window_5h_used") == 30000 and w.get("window_week_used") == 30000:
        restored = (time.time() - t0, w); break
    time.sleep(0.5)
check(f"重启后启动全量校验自动重建窗口（远早于 30s 周期 ticker，耗时 {None if not restored else round(restored[0],1)}s；健康耗时 {elapsed}s）",
      restored is not None and restored[0] < 25, restored[1] if restored else "not restored in 8s")

logs = subprocess.run(["docker","logs","apiduo-local-app"], capture_output=True, text=True).stdout
check("启动日志无 gate 重建 / ledger / migration 错误", "Initial Coding Plan gate reconciliation failed" not in logs and "migration failed" not in logs.lower(), "log error lines present")
code, body = call("POST", "/api/user/login", {"username": "root", "password": "E2eTest123!"})
if not body.get("success"):
    check("root 登录", False, str(body)[:200])
else:
    root = body["data"]["access_token"]
    c, b = call("GET", f"/api/apiduo/admin/coding/subscriptions/{SUB}/ledger/reconcile", None, root)
    d = b.get("data") or {}
    check("重启后账本对账仍 ok=true 且 amount_used=30000", d.get("ok") is True and d.get("amount_used") == 30000, str(d)[:200])
sys.exit(0 if ok else 1)
