#!/usr/bin/env python3
"""受控 Redis 恢复端到端验证（方案 M）：
- 新站已移除「启动全量重建」；重启后窗口保持被清空状态（不自动重建）。
- 管理员调用 POST /api/apiduo/admin/coding/subscriptions/:id/gate/rebuild 后，窗口与并发从 reservation 重建恢复。
用法：python3 coding_plan_team_restart_check.py [SUB_ID] [USERNAME]
默认 SUB_ID=7 / USERNAME=e2eteam_103942（可在跑完 coding_plan_team_e2e.py 后从 FIXTURE 行拿到新值传入）。
"""
import json, os, subprocess, sys, time, urllib.request, urllib.error

BASE = os.environ.get("APIDUO_BASE", "http://127.0.0.1:39047")
SUB = int(sys.argv[1]) if len(sys.argv) > 1 else 7
USER = sys.argv[2] if len(sys.argv) > 2 else "e2eteam_103942"
PASS = "E2eTeam!2026"
LOCAL = "/Users/macstudio/WorkBuddy/apiduo/deploy/local"
ENV = {}
for name in (".env", ".env.app"):
    for line in open(os.path.join(LOCAL, name)):
        line = line.strip()
        if line and not line.startswith("#") and "=" in line:
            k, v = line.split("=", 1)
            ENV[k] = v
REDIS_PW = ENV.get("REDIS_PASSWORD", "db048e7448d8be8f8fba8b18")
MYSQL_PW = ENV.get("MYSQL_ROOT_PASSWORD", "")


def call(method, path, body=None, token=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode() or "{}")


def rc(*args):
    return subprocess.run(["docker", "exec", "local-redis-1", "redis-cli", "-a", REDIS_PW, "-n", "2", "--no-auth-warning", *args], capture_output=True, text=True).stdout.strip()


def mysql(sql):
    out = subprocess.run(["docker", "exec", "apiduo-local-mysql", "mysql", "-uroot", f"-p{MYSQL_PW}", "apiduo_local", "-N", "-B", "-e", sql], capture_output=True, text=True)
    return [line.split("\t") for line in out.stdout.strip().splitlines() if line.strip()]


ok = True


def check(name, cond, detail=""):
    global ok
    print(("  PASS " if cond else "  FAIL ") + name + ("" if cond else " :: " + str(detail)))
    if not cond:
        ok = False


code, body = call("POST", "/api/user/login", {"username": USER, "password": PASS})
if not body.get("success"):
    print("FATAL user login failed:", body)
    sys.exit(2)
utok = body["data"]["access_token"]
code, body = call("POST", "/api/user/login", {"username": "root", "password": "E2eTest123!"})
root = (body.get("data") or {}).get("access_token", "")
if not root:
    print("FATAL root login failed:", body)
    sys.exit(2)


def window():
    c, b = call("GET", f"/api/apiduo/coding-plan/subscriptions/{SUB}/usage?range=cycle&tz_offset_minutes=480", None, utok)
    return (b.get("data") or {}).get("budget") or {}


before = window()
total = before.get("amount_used", 0)
check(f"前置：订阅 {SUB} 窗口占用=amount_used={total}", total > 0 and before.get("window_5h_used") == total and before.get("window_week_used") == total, before)
# settled-only 夹具不应有在途租约，拒绝破坏仍在消费的订阅。
lease = f"concurrency:v2:subscription:{SUB}"
windows = [f"coding:v3:window:{window}:{kind}:{SUB}"
           for window in ("short", "long") for kind in ("subscription", "quota", "used", "rev")]
if not ok or before.get("gate_available") is not True or rc("KEYS", f"{lease}:seat:*"):
    sys.exit("窗口前置校验失败或仍有席位租约，停止清键")
windows += [f"coding:v3:window:{kind}:{SUB}" for kind in ("inflight:quota", "inflight:expire", "zero")]
removed = rc("EVAL", """
if redis.call('EXISTS', KEYS[1]) ~= 0 then return 0 end
if redis.call('EXISTS', unpack(KEYS, 2, 9)) ~= 8 then return 0 end
if redis.call('EXISTS', KEYS[10], KEYS[11]) ~= 0 then return 0 end
return redis.call('DEL', unpack(KEYS, 2))
""", str(len(windows) + 1), lease, *windows)
if removed not in ("8", "9"):
    sys.exit(f"订阅仍有租约或窗口不完整，停止重启: {removed}")
after_del = window()
check("清掉窗口键后读数归零（模拟 Redis 丢数据）", after_del.get("gate_available") is True and after_del.get("window_5h_used") == 0 and after_del.get("window_week_used") == 0, after_del)

t0 = time.time()
r = subprocess.run(["docker", "restart", "apiduo-local-app"], capture_output=True, text=True, timeout=60)
check("容器重启命令成功", r.returncode == 0, r.stderr[-300:])
healthy_at = None
for _ in range(60):
    try:
        c, b = call("GET", "/api/status")
        if c == 200 and b.get("success") is True:
            healthy_at = time.time()
            break
    except Exception:
        pass
    time.sleep(0.5)
check("应用重启后健康（/api/status success=true）", healthy_at is not None, "timeout")
time.sleep(2)
w = window()
check("重启后不自动重建（启动全量重建已移除，窗口保持 0）", w.get("gate_available") is True and w.get("window_5h_used") == 0 and w.get("window_week_used") == 0, w)

code, body = call("POST", f"/api/apiduo/admin/coding/subscriptions/{SUB}/gate/rebuild", {"reason": "e2e controlled rebuild"}, root)
d = body.get("data") or {}
check("管理员受控重建接口成功（subscription_id + rebuilt=true）", body.get("success") is True and d.get("subscription_id") == SUB and d.get("rebuilt") is True, str(body)[:300])

restored = None
for _ in range(20):
    w = window()
    if w.get("window_5h_used") == total and w.get("window_week_used") == total:
        restored = w
        break
    time.sleep(0.5)
check(f"受控重建后窗口恢复 {total}（早于 30s 周期轮转）", restored is not None, window())
check("受控重建后并发占用=0（无在途请求）", (restored or {}).get("concurrency_active") == 0, restored)
c, b = call("GET", f"/api/apiduo/admin/coding/subscriptions/{SUB}/ledger/reconcile", None, root)
d = b.get("data") or {}
check("重建后账本对账 ok=true 且 amount_used 不变", d.get("ok") is True and d.get("amount_used") == total and d.get("check_scope") == "ledger_and_projection", str(d)[:250])

# 审计 outbox：记录 coding_plan.gate_rebuild
rows = mysql("SELECT payload FROM audit_outbox WHERE payload LIKE '%coding_plan.gate_rebuild%' ORDER BY id DESC LIMIT 1")
check("受控重建写入审计 outbox（coding_plan.gate_rebuild）", len(rows) == 1 and str(SUB) in rows[0][0], str(rows)[:200])
logs = subprocess.run(["docker", "logs", "apiduo-local-app"], capture_output=True, text=True).stdout
check("重启日志无启动重建/迁移报错", "Initial Coding Plan gate reconciliation failed" not in logs, "unexpected log line")
sys.exit(0 if ok else 1)
