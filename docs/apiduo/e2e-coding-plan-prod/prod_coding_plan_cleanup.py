#!/usr/bin/env python3
"""Clean production E2E fixtures (test plans/users/subscriptions/tokens/logs).

Usage (on jump): python3 prod_coding_plan_cleanup.py '<fixture-json>'
fixture-json: {"plan_ids":[...],"sub_ids":[...],"user_ids":[...],"operation_ids":[...],"audit_event_ids":[...]}
"""
import base64
import json
import subprocess
import sys

fx = json.loads(sys.argv[1])
plans = [int(x) for x in fx.get("plan_ids", []) if x]
subs = [int(x) for x in fx.get("sub_ids", []) if x]
users = [int(x) for x in fx.get("user_ids", []) if x]
ops = [str(x) for x in fx.get("operation_ids", []) if x]
events = [str(x) for x in fx.get("audit_event_ids", []) if x]


def on_prod(cmd):
    out = subprocess.run(["ssh", "-o", "ConnectTimeout=8", "ai-prod", cmd], capture_output=True, text=True, timeout=90)
    if out.returncode != 0:
        raise RuntimeError(f"ai-prod cmd failed: {out.stderr[-500:]}")
    return out.stdout


def mysql(sql):
    b64 = base64.b64encode(sql.encode()).decode()
    cmd = (
        f"echo {b64} | base64 -d > /tmp/e2e_clean.sql && "
        "docker exec -i apiduo-cn-mysql sh -c 'exec mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\" apiduo_cn -N -B' < /tmp/e2e_clean.sql; "
        "rm -f /tmp/e2e_clean.sql"
    )
    return on_prod(cmd).strip()


def clickhouse(sql):
    b64 = base64.b64encode(sql.encode()).decode()
    cmd = (
        f"echo {b64} | base64 -d > /tmp/e2e_clean.sql && "
        "docker exec -i apiduo-cn-clickhouse sh -c 'exec clickhouse-client --user=\"$CLICKHOUSE_USER\" --password=\"$CLICKHOUSE_PASSWORD\" --format TSV --max_threads=1 --max_memory_usage=300000000' < /tmp/e2e_clean.sql; "
        "rm -f /tmp/e2e_clean.sql"
    )
    return on_prod(cmd).strip()


def redis_cli(*args):
    quoted = " ".join("'" + str(a).replace("'", "'\\''") + "'" for a in args)
    cmd = f"docker exec apiduo-cn-redis sh -c 'export REDISCLI_AUTH=\"$REDIS_PASSWORD\"; redis-cli --raw {quoted}'"
    return on_prod(cmd).strip()


subs_sql = ",".join(map(str, subs)) or "NULL"
users_sql = ",".join(map(str, users)) or "NULL"
plans_sql = ",".join(map(str, plans)) or "NULL"
evs = ",".join("'" + e.replace("'", "").replace("\\", "") + "'" for e in events) or "NULL"
ops_sql = ",".join("'" + o.replace("'", "").replace("\\", "") + "'" for o in ops) or "NULL"

statements = []
if events or subs or ops:
    statements.append(f"DELETE FROM audit_outbox WHERE event_id IN ({evs});")
    statements.append(
        f"DELETE FROM coding_plan_gate_rebuild_ops WHERE operation_id IN ({ops_sql}) OR user_subscription_id IN ({subs_sql}) OR JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_id')) IN ({evs});"
    )

statements += [
    f"DELETE FROM subscription_pre_consume_records WHERE user_id IN ({users_sql}) OR user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_seat_usage WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_seats WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_tokens WHERE user_id IN ({users_sql}) OR user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_reservations WHERE user_id IN ({users_sql}) OR user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_usage_events WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_gate_compensations WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_gate_checks WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM coding_plan_seat_budget_alerts WHERE user_subscription_id IN ({subs_sql});",
    f"DELETE FROM tasks WHERE user_id IN ({users_sql});",
    f"DELETE FROM user_subscriptions WHERE id IN ({subs_sql}) OR user_id IN ({users_sql});",
    f"DELETE FROM subscription_plans WHERE id IN ({plans_sql});",
    f"DELETE FROM user_access_tokens WHERE user_id IN ({users_sql});",
    f"DELETE FROM user_sessions WHERE user_id IN ({users_sql});",
    f"DELETE FROM users WHERE id IN ({users_sql});",
]
# optional tables if exist
for table in ("coding_plan_ledger_baselines",):
    statements.insert(9, f"DELETE FROM {table} WHERE user_subscription_id IN ({subs_sql});")

# run each delete, tolerate missing optional table errors
log = []
for st in statements:
    try:
        mysql(st)
        log.append("OK " + st[:110])
    except Exception as exc:  # noqa: BLE001
        log.append("WARN " + st[:80] + " :: " + str(exc)[-160:])
print("\n".join(log))

# Redis: remove v4 window/hold/concurrency keys for fixture subscriptions and auth version keys for users.
for sid in subs:
    for pattern in (
        f"coding:v4:window:*:{sid}",
        f"coding:v4:window:inflight:*:{sid}",
        f"coding:v4:hold:{sid}",
        f"coding:v4:hold:{sid}:*",
        f"coding:v1:gate:hold:{sid}",
        f"coding:v1:gate:hold:{sid}:*",
        f"concurrency:v2:subscription:{sid}",
        f"concurrency:v2:subscription:{sid}:*",
    ):
        keys = [k.strip() for k in redis_cli("KEYS", pattern).splitlines() if k.strip()]
        if keys:
            redis_cli("DEL", *keys)
            print(f"redis del {pattern} -> {len(keys)} keys")
for uid in users:
    for pattern in (f"auth:user:version:{uid}", f"user:{uid}:*"):
        keys = [k.strip() for k in redis_cli("KEYS", pattern).splitlines() if k.strip()]
        if keys:
            redis_cli("DEL", *keys)
            print(f"redis del {pattern} -> {len(keys)} keys")

# ClickHouse: remove fixture logs/audit rows (lightweight DELETE). Never build a
# predicate from an empty list: coding_subscription_id=0 is the default for every
# ordinary (non-coding) log row, so an empty sentinel would wipe real logs.
try:
    conditions = []
    if subs:
        conditions.append(f"coding_subscription_id IN ({subs_sql})")
    if users:
        conditions.append(f"user_id IN ({users_sql})")
    if conditions:
        clickhouse("DELETE FROM apiduo_cn_logs.logs WHERE " + " OR ".join(conditions))
    audit_cond = []
    if users:
        audit_cond.append(f"user_id IN ({users_sql})")
    if events:
        audit_cond.append(f"event_id IN ({evs})")
    if audit_cond:
        clickhouse("DELETE FROM apiduo_cn_logs.audit_logs WHERE " + " OR ".join(audit_cond))
    if conditions or audit_cond:
        print("clickhouse delete issued")
    else:
        print("clickhouse cleanup skipped: empty fixture")
except Exception as exc:  # noqa: BLE001
    print("WARN clickhouse cleanup:", exc)

# Verify remaining rows
checks = [
    ("users", f"SELECT COUNT(*) FROM users WHERE id IN ({users_sql})"),
    ("user_sessions", f"SELECT COUNT(*) FROM user_sessions WHERE user_id IN ({users_sql})"),
    ("user_subscriptions", f"SELECT COUNT(*) FROM user_subscriptions WHERE id IN ({subs_sql}) OR user_id IN ({users_sql})"),
    ("plans", f"SELECT COUNT(*) FROM subscription_plans WHERE id IN ({plans_sql})"),
    ("seats", f"SELECT COUNT(*) FROM coding_plan_seats WHERE user_subscription_id IN ({subs_sql})"),
    ("tokens", f"SELECT COUNT(*) FROM coding_plan_tokens WHERE user_subscription_id IN ({subs_sql})"),
    ("reservations", f"SELECT COUNT(*) FROM coding_plan_reservations WHERE user_subscription_id IN ({subs_sql})"),
    ("usage_events", f"SELECT COUNT(*) FROM coding_plan_usage_events WHERE user_subscription_id IN ({subs_sql})"),
    ("rebuild_ops", f"SELECT COUNT(*) FROM coding_plan_gate_rebuild_ops WHERE user_subscription_id IN ({subs_sql})"),
    ("gate_checks", f"SELECT COUNT(*) FROM coding_plan_gate_checks WHERE user_subscription_id IN ({subs_sql})"),
    ("pre_consume", f"SELECT COUNT(*) FROM subscription_pre_consume_records WHERE user_subscription_id IN ({subs_sql})"),
]
for name, q in checks:
    try:
        v = mysql(q)
        print(f"verify {name}: {v}")
    except Exception as exc:  # noqa: BLE001
        print(f"verify {name}: ERROR {exc}")
try:
    if subs or users:
        conds = []
        if subs:
            conds.append(f"coding_subscription_id IN ({subs_sql})")
        if users:
            conds.append(f"user_id IN ({users_sql})")
        print("verify ch_logs:", clickhouse("SELECT count() FROM apiduo_cn_logs.logs WHERE " + " OR ".join(conds)))
    if users or events:
        conds = []
        if users:
            conds.append(f"user_id IN ({users_sql})")
        if events:
            conds.append(f"event_id IN ({evs})")
        print("verify ch_audit:", clickhouse("SELECT count() FROM apiduo_cn_logs.audit_logs WHERE " + " OR ".join(conds)))
except Exception as exc:  # noqa: BLE001
    print("verify ch: ERROR", exc)
