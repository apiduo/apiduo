#!/usr/bin/env python3
"""
apiduo-sec-watch: 3-layer scheduled security watch for apiduo fleet.
Modes:
  audit  - every 5 min: key-view quotas/anomalies, privileged account baseline diff, CH external/backdoor indicators, SSRF probes in audit
  ports  - every 15 min: external TCP port reachability from non-whitelisted overseas fleet nodes (not from whitelisted jump alone)
  deep   - daily: fleet-wide (21 hosts) SSH keys, docker privileged/port bindings, nginx DB proxy_pass, CH objects/users, MySQL admins, Redis unauth, persistence, firewall rules
"""
import concurrent.futures
import fcntl
import hashlib
import ipaddress
import json
import os
import re
import subprocess
import sys
import time
import urllib.request
from datetime import datetime, timezone, timedelta

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
CFG_PATH = os.path.join(BASE_DIR, "config.json")
LOCK_BASE = "/tmp/apiduo-sec-watch"


def now_cst():
    return datetime.now(timezone(timedelta(hours=8))).strftime("%Y-%m-%d %H:%M:%S CST")


def run(cmd, timeout=25, inp=None):
    try:
        p = subprocess.run(cmd, input=inp, capture_output=True, timeout=timeout)
        out = (p.stdout or b"").decode("utf-8", "replace")
        err = (p.stderr or b"").decode("utf-8", "replace")
        return p.returncode, out, err
    except subprocess.TimeoutExpired:
        return 124, "", "timeout"
    except Exception as e:
        return 1, "", str(e)


def ssh(host, script_or_cmd, timeout=30):
    # Execute via bash -s over ssh stdin to avoid nested quote issues
    rc, out, err = run(["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
                        "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2",
                        host, "bash", "-s"], timeout=timeout, inp=script_or_cmd.encode())
    return rc, out, err


class State:
    def __init__(self, state_dir):
        self.dir = state_dir
        os.makedirs(self.dir, exist_ok=True)
        self.path = os.path.join(self.dir, "state.json")
        self.data = {}
        if os.path.exists(self.path):
            try:
                self.data = json.load(open(self.path))
            except Exception:
                self.data = {}
        self.data.setdefault("alerts", {})
        self.data.setdefault("baselines", {})

    def save(self):
        slock = open(self.path + ".lock", "w")
        fcntl.flock(slock, fcntl.LOCK_EX)
        try:
            latest = {}
            if os.path.exists(self.path):
                try:
                    latest = json.load(open(self.path))
                except Exception:
                    latest = {}
            merged_alerts = dict(latest.get("alerts", {}))
            merged_alerts.update(self.data.get("alerts", {}))
            merged_base = dict(latest.get("baselines", {}))
            merged_base.update(self.data.get("baselines", {}))
            self.data["alerts"] = merged_alerts
            self.data["baselines"] = merged_base
            tmp = self.path + ".tmp." + str(os.getpid())
            with open(tmp, "w") as f:
                json.dump(self.data, f, ensure_ascii=False, indent=1)
            os.replace(tmp, self.path)
        finally:
            fcntl.flock(slock, fcntl.LOCK_UN)
            slock.close()

    def baseline(self, key):
        return self.data["baselines"].get(key)

    def set_baseline(self, key, val):
        self.data["baselines"][key] = val

    def should_alert(self, fp, cooldown_sec):
        now = time.time()
        last = self.data["alerts"].get(fp, 0)
        if now - last < cooldown_sec:
            return False
        self.data["alerts"][fp] = now
        return True

    def clear_fp(self, fp):
        self.data["alerts"].pop(fp, None)


class Alerter:
    def __init__(self, cfg, dry_run=False):
        self.cfg = cfg
        self.dry_run = dry_run
        self.env = {}
        env_file = cfg.get("wecom_env_file", "/etc/apiduo-sec-watch.env")
        if os.path.exists(env_file):
            for l in open(env_file):
                if "=" in l and not l.lstrip().startswith("#"):
                    k, v = l.strip().split("=", 1)
                    self.env[k] = v.strip().strip('"').strip("'")

    def send(self, level, title, lines):
        msg = f"[{level}] {title}\n时间: {now_cst()}\n" + "\n".join(lines)
        if len(msg) > 3800:
            msg = msg[:3800] + "\n...(truncated)"
        print(f"--- ALERT ({level}) ---\n{msg}\n", flush=True)
        if self.dry_run:
            return True
        url = ""
        payload = None
        if self.env.get("APIDUO_ALERT_WECOM_KEY"):
            url = f"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key={self.env['APIDUO_ALERT_WECOM_KEY']}"
            payload = {"msgtype": "text", "text": {"content": msg}}
        elif self.env.get("APIDUO_ALERT_WEBHOOK"):
            url = self.env["APIDUO_ALERT_WEBHOOK"]
            payload = {"text": msg}
        if not url:
            print("ERROR: no wecom webhook configured!", flush=True)
            return False
        for attempt in range(3):
            try:
                req = urllib.request.Request(url, data=json.dumps(payload).encode("utf-8"),
                                             headers={"Content-Type": "application/json"})
                with urllib.request.urlopen(req, timeout=10) as r:
                    d = json.loads(r.read().decode("utf-8", "replace"))
                    if d.get("errcode", 0) == 0:
                        return True
                    print(f"wecom API error: {d.get('errcode')} {d.get('errmsg')}", flush=True)
            except Exception as e:
                print(f"wecom send attempt {attempt+1} failed: {e}", flush=True)
            time.sleep(2)
        return False


def ip_in_cidrs(ip, cidrs):
    try:
        addr = ipaddress.ip_address(ip)
        for c in cidrs:
            if addr in ipaddress.ip_network(c):
                return True
    except Exception:
        pass
    return False


# ---------------------------------------------------------------------------
# Layer 1: audit (every 5 minutes)
# ---------------------------------------------------------------------------
CH_AUDIT_REMOTE = r'''#!/bin/bash
# Read-only CH queries via local clickhouse-client inside container. Never prints secrets.
C="__CH_CONTAINER__"
Q1="SELECT user_id, username, ip, count() AS c, uniqExact(positionCaseInsensitive(toString(other), '\\"id\\"') ) AS dummy FROM new_api_logs.audit_logs WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE) AND action = 'channel.key_view' AND success = 1 GROUP BY user_id, username, ip"
# Simpler exact aggregation using route (contains channel ID) for distinct channel count
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  'key_view_by_ip' AS sec,
  ip AS k1,
  toString(any(user_id)) AS k2,
  toString(count()) AS c1,
  toString(uniqExact(route)) AS c2,
  '' AS extra
FROM new_api_logs.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE) AND action = 'channel.key_view' AND success = 1
GROUP BY ip
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  'batch_token_key' AS sec,
  toString(user_id) AS k1,
  toString(username) AS k2,
  toString(sum(toUInt32OrZero(JSONExtractString(toString(other), 'op', 'params', 'count')))) AS cnt_sum,
  toString(count()) AS req_cnt,
  '' AS extra
FROM new_api_logs.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE) AND action = 'token.key_view_batch' AND success = 1
GROUP BY user_id, username
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  'verify_fail' AS sec,
  toString(user_id) AS k1,
  ip AS k2,
  toString(count()) AS c1,
  '' AS c2,
  '' AS extra
FROM new_api_logs.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE) AND action = 'user.security_verify' AND success = 0
GROUP BY user_id, ip
HAVING c1 >= 5
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  'priv_change' AS sec,
  toString(user_id) AS k1,
  toString(username) AS k2,
  action AS a1,
  toString(count()) AS c1,
  substring(toString(other), 1, 300) AS extra
FROM new_api_logs.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE)
  AND action IN ('user.create', 'user.update', 'user.role_update', 'user.promote', 'option.update', 'option.batch_update', 'authz.role_assign', 'authz.user_role_update')
  AND success = 1
  AND (positionCaseInsensitive(toString(other), 'role') > 0 OR positionCaseInsensitive(toString(other), 'ChannelSecret') > 0 OR positionCaseInsensitive(toString(other), 'Turnstile') > 0 OR positionCaseInsensitive(toString(other), 'PasswordLogin') > 0 OR positionCaseInsensitive(toString(other), 'RegisterEnabled') > 0 OR action LIKE 'authz.%')
GROUP BY user_id, username, action, other
ORDER BY max(created_at) DESC
LIMIT 20
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  'ch_suspicious' AS sec,
  toString(forwarded_for != '') AS has_xff,
  address AS addr,
  toString(count()) AS c1,
  substring(any(query), 1, 180) AS extra
FROM system.query_log
WHERE event_time > now() - INTERVAL 10 MINUTE
  AND query_kind = 'Select'
  AND interface = 2
  AND forwarded_for != ''
  AND (forwarded_for NOT IN ('127.0.0.1') AND position(query, 'system.query_log') = 0)
GROUP BY has_xff, address
ORDER BY c1 DESC
LIMIT 10
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT 'ch_backdoors' AS sec, toString(count()) AS c1, '' AS k2, '' AS c2, '' AS e3, '' AS extra
FROM system.dictionaries WHERE database != 'system' AND (name LIKE 'zz%' OR name LIKE 'ar3x%' OR name LIKE 'artex%' OR name LIKE 'px_%' OR engine_full LIKE '%EXECUTABLE(%') UNION ALL
SELECT 'ch_exec_dict_any' AS sec, toString(count()) AS c1, '' AS k2, '' AS c2, '' AS e3, '' AS extra
FROM system.dictionaries WHERE engine_full LIKE '%EXECUTABLE(%' UNION ALL
SELECT 'ch_ext_mysql_dbs' AS sec, toString(count()) AS c1, '' AS k2, '' AS c2, '' AS e3, '' AS extra
FROM system.databases WHERE engine = 'MySQL' OR name LIKE 'zz%' UNION ALL
SELECT 'ch_public_users' AS sec, toString(count()) AS c1, '' AS k2, '' AS c2, '' AS e3, '' AS extra
FROM system.users WHERE arrayExists(x -> toString(x) = '::/0' OR toString(x) = '0.0.0.0/0', host_ip)
FORMAT TSVRaw
"
echo "---SPLIT---"
docker exec "$C" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT 'ssrf_internal' AS sec, toString(user_id) AS k1, ip AS k2, count() AS c1, '' AS c2, substring(any(route),1,80) AS extra
FROM new_api_logs.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE)
  AND (route LIKE '%discovery%' OR route LIKE '%oauth%discovery%')
  AND (position(toString(other), '127.') > 0 OR position(toString(other), '169.254.') > 0 OR position(toString(other), '192.168.') > 0 OR position(toString(other), '10.0.') > 0 OR position(toString(other), '172.16.') > 0)
GROUP BY user_id, ip
LIMIT 10
FORMAT TSVRaw
"
'''


def check_audit_layer(cfg, state, alerter, rebaseline=False):
    trusted_cidrs = cfg["trusted_admin_cidrs"]
    findings = []  # (fp, level, title, lines)

    # A. CH audit_logs & CH runtime hygiene on audit hosts
    for target in cfg["audit_hosts"]:
        host, cont = target["host"], target["container"]
        script = CH_AUDIT_REMOTE.replace("__CH_CONTAINER__", cont)
        rc, out, err = ssh(host, script, timeout=55)
        if rc != 0 and not out.strip():
            findings.append((f"audit-ssh-fail:{host}", "WARN", f"审计巡检无法连接 {host}", [f"host={host} rc={rc} err={err[:200]}"]))
            continue
        blocks = out.split("---SPLIT---")
        if len(blocks) < 6:
            findings.append((f"audit-parse:{host}", "WARN", f"审计查询返回不完整 {host}", [f"blocks={len(blocks)}"]))
            continue

        # 0: key_view by IP (window 10m; threshold scaled to window)
        for line in blocks[0].splitlines():
            p = line.split("\t")
            if len(p) < 5 or p[0] != "key_view_by_ip":
                continue
            ip, uid, cnt, distinct_ch = p[1], p[2], int(p[3] or 0), int(p[4] or 0)
            is_trusted = ip_in_cidrs(ip, trusted_cidrs)
            if (distinct_ch >= cfg["key_view_distinct_channel_threshold"] or cnt >= cfg["key_view_total_threshold"]) or (not is_trusted and cnt >= 1):
                level = "CRITICAL" if not is_trusted else "HIGH"
                title = f"渠道 Key 被批量读取（{host} / uid={uid}）"
                lines = [
                    f"来源 IP: {ip} ({'可信网段内但超速率' if is_trusted else '非可信办公网段!'})",
                    f"近 10 分钟成功取 Key {cnt} 次，涉及 {distinct_ch} 个不同渠道",
                    f"触发阈值: 单IP非可信>=1 或 10分钟distinct渠道>={cfg['key_view_distinct_channel_threshold']}",
                ]
                findings.append((f"keyview:{host}:{uid}:{ip}", level, title, lines))

        # 1: token.key_view_batch
        for line in blocks[1].splitlines():
            p = line.split("\t")
            if len(p) < 4 or p[0] != "batch_token_key":
                continue
            uid, uname, cnt_sum, req_cnt = p[1], p[2], p[3], (p[4] if len(p) > 4 else "?")
            if int(cnt_sum or 0) >= cfg["token_batch_keys_threshold"]:
                findings.append((f"batchkey:{host}:{uid}", "HIGH", f"批量查看用户 Token Key（{host} / {uname} uid={uid}）",
                                 [f"近 10 分钟累计查看 {cnt_sum} 个 Token 完整 Key（请求 {req_cnt} 次）"]))

        # 2: verify_fail
        for line in blocks[2].splitlines():
            p = line.split("\t")
            if len(p) < 4 or p[0] != "verify_fail":
                continue
            uid, ip, cnt = p[1], p[2], int(p[3] or 0)
            if cnt >= cfg["verify_fail_threshold"]:
                findings.append((f"verifyfail:{host}:{uid}:{ip}", "HIGH", f"二次安全验证连续失败（{host}）",
                                 [f"user_id={uid}, 来源 IP={ip}, 10 分钟内失败 {cnt} 次（疑似爆破 TOTP/密码）"]))

        # 3: priv_change (account / option security sensitive mutations)
        for line in blocks[3].splitlines():
            p = line.split("\t")
            if len(p) < 6 or p[0] != "priv_change":
                continue
            uid, uname, act, cnt, extra = p[1], p[2], p[3], p[4], p[5]
            # Only alert on role elevation / permission policy changes, not every routine option save
            is_high = act.startswith("authz.") or '"role"' in extra and ("100" in extra or "10" in extra) or "Turnstile" in extra or "PasswordLogin" in extra
            if is_high:
                fp = "privchg:" + hashlib.sha1(f"{host}:{uid}:{act}:{extra[:160]}".encode()).hexdigest()[:16]
                findings.append((fp, "HIGH", f"敏感权限/安全配置变更（{host}）",
                                 [f"操作者: {uname} (uid={uid})  action={act}  次数={cnt}", f"详情片段(已截断): {extra[:220]}"]))

        # 4: ch_suspicious HTTP with forwarded_for
        for line in blocks[4].splitlines():
            p = line.split("\t")
            if len(p) < 5 or p[0] != "ch_suspicious":
                continue
            c1, extra = p[3], p[4]
            if int(c1 or 0) > 0:
                findings.append((f"chhttp:{host}:{p[2]}", "CRITICAL", f"ClickHouse HTTP 出现外部 X-Forwarded-For 查询（{host}）",
                                 [f"最近 10 分钟出现 {c1} 次来自网关转发的 SELECT，来源列={p[2]}", f"样例: {extra[:180]}"]))

        # 5: ch backdoors & open users
        metrics = {}
        for line in blocks[5].splitlines():
            p = line.split("\t")
            if len(p) >= 2 and p[1].isdigit():
                metrics[p[0]] = int(p[1])
        for mkey, label in [
            ("ch_suspicious", "可疑命名后门字典/表"),
            ("ch_exec_dict_any", "Executable 命令执行字典"),
            ("ch_ext_mysql_dbs", "MySQL 引擎外部映射库/zz 库"),
            ("ch_public_users", "开放给 ::/0 的 ClickHouse 用户"),
        ]:
            v = metrics.get(mkey, 0)
            if v > 0:
                findings.append((f"chbackdoor:{host}:{mkey}", "CRITICAL", f"{label} 出现（{host} / 容器 {cont}）",
                                 [f"检出数量: {v}（基线为 0！可能后门被重新植入或容器重建还原了默认开放配置）"]))

        # 6: ssrf_internal in audit
        for line in blocks[6].splitlines():
            p = line.split("\t")
            if len(p) >= 5 and p[0] == "ssrf_internal":
                findings.append((f"ssrf:{host}:{p[1]}:{p[2]}", "HIGH", f"管理端 OAuth discovery 探测内网地址（{host}）",
                                 [f"user_id={p[1]} ip={p[2]} 10分钟内 {p[3]} 次 route={p[5][:80]}"]))

    # A2. ratio_sync credential-exfil / PAT-abuse attempts on apiduo_cn CH audit_logs
    ratio_targets = cfg.get("ratio_sync_audit_targets", [])
    if ratio_targets:
        ratio_script = r'''#!/bin/bash
docker exec "__CH_CONTAINER__" clickhouse-client --max_execution_time=15 --max_memory_usage=500000000 --format=TSVRaw -q "
SELECT
  action AS act,
  toString(user_id) AS uid,
  toString(username) AS uname,
  ip AS src_ip,
  toString(count()) AS cnt,
  substring(any(toString(other)), 1, 220) AS extra
FROM __CH_DB__.audit_logs
WHERE created_at > toUnixTimestamp(now() - INTERVAL 10 MINUTE)
  AND action IN ('ratio_sync.credential_target_blocked', 'ratio_sync.fetch_blocked')
GROUP BY action, user_id, username, ip
ORDER BY count() DESC
LIMIT 20
FORMAT TSVRaw
"'''
        for target in ratio_targets:
            host, cont = target["host"], target["container"]
            db_name = target.get("database", "apiduo_cn_logs")
            script = ratio_script.replace("__CH_CONTAINER__", cont).replace("__CH_DB__", db_name)
            rc, out, err = ssh(host, script, timeout=30)
            if rc != 0:
                findings.append((f"ratiosync-check-fail:{host}", "WARN", f"ratio_sync 安全审计查询失败（{host}）", [err[:180]]))
                continue
            for line in out.splitlines():
                p = line.split("\t")
                if len(p) < 6 or not p[4].isdigit() or int(p[4]) <= 0:
                    continue
                act, uid, uname, src_ip, cnt, extra = p[0], p[1], p[2], p[3], int(p[4]), p[5]
                level = "CRITICAL" if act == "ratio_sync.credential_target_blocked" else "HIGH"
                title = "检测到 ratio_sync 凭据外带/非授权同步尝试" if level == "CRITICAL" else "检测到 PAT 或非会话凭据调用 ratio_sync 同步接口"
                findings.append((
                    f"ratiosync:{host}:{act}:{uid}:{src_ip}",
                    level,
                    f"{title}（{host}）",
                    [
                        f"触发动作: {act}  近 10 分钟次数: {cnt}",
                        f"操作者: {uname} (uid={uid})  来源 IP: {src_ip}",
                        f"详情: {extra[:200]}",
                    ],
                ))

    # B. MySQL privileged users baseline (role >= 10 in users tables)
    mysql_check_script = r'''#!/bin/bash
python3 - <<'PY'
import subprocess, json
dsn = subprocess.check_output(["docker", "inspect", "__APP_CONTAINER__", "--format", "{{range .Config.Env}}{{println .}}{{end}}"], text=True) if subprocess.run(["docker", "inspect", "__APP_CONTAINER__"], capture_output=True).returncode == 0 else ""
mpass = ""
for l in dsn.splitlines():
    if l.startswith("SQL_DSN="):
        v = l.split("=",1)[1]
        if "@" in v and ":" in v.split("@",1)[0]:
            mpass = v.split("@",1)[0].split(":",1)[1]
out_rows = []
if mpass:
    for db in __DB_LIST__:
        sql = f"SELECT id, username, role, status FROM `{db}`.users WHERE role >= 10 ORDER BY id"
        r = subprocess.run(["mysql", "-uroot", f"-p{mpass}", "-S", "/tmp/mysql.sock", "--batch", "--raw", "--connect-timeout=4", "-N", "-e", sql], capture_output=True, text=True, timeout=8)
        rows = sorted(r.stdout.strip().splitlines())
        out_rows.append({"db": db, "rows": rows})
print(json.dumps(out_rows))
PY
'''
    by_host_db = {}
    for item in cfg.get("root_dbs_to_check", []):
        by_host_db.setdefault(item["host"], []).append(item["db"])
    app_container_for_host = {"core-4": "jieapi-cn-apiduo", "core-1": "jieapi-apiduo", "ai-prod": "apiduo-cn"}
    for host, dbs in by_host_db.items():
        script = mysql_check_script.replace("__DB_LIST__", json.dumps(dbs)).replace("__APP_CONTAINER__", app_container_for_host.get(host, ""))
        rc, out, err = ssh(host, script, timeout=40)
        try:
            data = json.loads(out.strip().splitlines()[-1])
        except Exception:
            findings.append((f"mysql-admin-check-fail:{host}", "WARN", f"MySQL 超管基线检查执行失败（{host}）", [err[:160]]))
            continue
        for entry in data:
            db = entry["db"]
            bkey = f"mysql_admins:{host}:{db}"
            cur_rows = sorted(set(entry["rows"]))
            base_rows = state.baseline(bkey)
            if rebaseline or base_rows is None:
                state.set_baseline(bkey, cur_rows)
                print(f"[baseline] {bkey}: {len(cur_rows)} admins set")
            else:
                base_set = set(base_rows)
                cur_set = set(cur_rows)
                # Compare (id, username) sets; flag NEW admin IDs/usernames or role escalations
                new_rows = sorted(cur_set - base_set)
                if new_rows:
                    findings.append((f"mysqladmins-new:{host}:{db}", "CRITICAL", f"MySQL 数据库新增高权限(Role>=10)账号（{db}）",
                                     [f"库: {host} / {db}", f"新增/变更行 (id, username, role, status): {new_rows[:10]}", "若非你本人刚提权/建号，极可能是后门账号！"]))
                    # auto-refresh baseline only on explicit --rebaseline, keep alerting on cooldown
                # Flag removed admins only in info log
                gone = sorted(base_set - cur_set)
                if gone:
                    print(f"[info] {bkey} removed admin rows: {gone}")

    for fp, level, title, lines in findings:
        cd = cfg["alert_cooldown_critical_sec"] if level == "CRITICAL" else cfg["alert_cooldown_sec"]
        if state.should_alert(fp, cd):
            alerter.send(level, title, lines)
    if not findings:
        print(f"[audit] {now_cst()} clean ({len(cfg['audit_hosts'])} audit sources, {len(by_host_db)} mysql hosts checked)")


# ---------------------------------------------------------------------------
# Layer 2: external port probe from non-whitelisted overseas nodes (every 15m)
# ---------------------------------------------------------------------------
def check_ports_layer(cfg, state, alerter, rebaseline=False):
    targets = dict(cfg["fleet_hosts"])
    for k, ip in cfg.get("extra_public_ips", {}).items():
        targets[k] = ip

    all_ports = set(cfg["sensitive_ports_watchlist"])
    for plist in cfg["baseline_public_ports"].values():
        all_ports.update(plist)
    all_ports.update([80, 443])
    ports = sorted(all_ports)

    probe_py = r'''import socket, json, concurrent.futures
TARGETS = __TARGETS__
PORTS = __PORTS__
def probe(item):
    k, ip, p = item
    s = socket.socket()
    s.settimeout(2.2)
    try:
        s.connect((ip, p))
        return (k, p)
    except Exception:
        return None
    finally:
        s.close()
items = [(k, ip, p) for k, ip in TARGETS.items() for p in PORTS]
out = {}
with concurrent.futures.ThreadPoolExecutor(max_workers=150) as ex:
    for r in ex.map(probe, items):
        if r:
            out.setdefault(r[0], set()).add(r[1])
print(json.dumps({k: sorted(out.get(k, [])) for k in TARGETS}))
'''
    probe_py = probe_py.replace("__TARGETS__", json.dumps(targets)).replace("__PORTS__", json.dumps(ports))

    vantage_nodes = cfg.get("port_probe_external_hosts", ["node-1"])
    pending_file = os.path.join(state.dir, "ports_pending.json")
    pending = json.load(open(pending_file)) if os.path.exists(pending_file) else {}

    # Also merge any newly discovered ports into union of all_ports for next round detection? Keep ports list fixed by config plus detected extras stored in baseline
    baselines_v = state.baseline("ports_by_vantage") or {}

    new_pending = {}
    results_ok = 0
    for vn in vantage_nodes:
        rc, out, err = ssh(vn, f"python3 - <<'PYEOF'\n{probe_py}\nPYEOF", timeout=75)
        if rc != 0:
            alerter.send("WARN", f"外部端口探测节点失联（{vn}）", [f"rc={rc} err={err[:200]}", "15分钟后重试"])
            continue
        try:
            opens = json.loads(out.strip().splitlines()[-1])
        except Exception as e:
            print(f"[ports] parse failed from {vn}: {e}")
            continue
        results_ok += 1
        b_ports_v = baselines_v.get(vn, cfg["baseline_public_ports"])
        if rebaseline or not baselines_v.get(vn):
            baselines_v[vn] = {k: sorted(set(opens.get(k, [])) | set(b_ports_v.get(k, []))) for k in targets}
            print(f"[baseline] ports for vantage {vn} initialized")
            continue

        for k, cur_ports in opens.items():
            base_ports = set(b_ports_v.get(k, []))
            cur_set = set(cur_ports)
            # If host appears completely offline (no 80/443 and 0 ports open) skip to avoid mass false positives on network blip
            if len(cur_set) == 0:
                continue
            new_open = sorted(cur_set - base_ports)
            if new_open:
                pk = f"{vn}|{k}|{','.join(map(str, new_open))}"
                new_pending[pk] = new_pending.get(pk, 0) + 1
                # Require seen in at least 1 prior consecutive cycle (2 consecutive rounds total)
                prior = pending.get(pk, 0)
                if prior < 1:
                    continue
                critical_ports = {3306, 5432, 6379, 8123, 9000, 2375, 2376, 39111, 27017, 9200}
                sev = "CRITICAL" if any(p in critical_ports for p in new_open) else "HIGH"
                fp = f"newopen:{pk}"
                if state.should_alert(fp, cfg["alert_cooldown_sec"]):
                    alerter.send(sev, f"公网持续新开放端口暴露（{k}，从外部节点 {vn} 连续 2 轮确认）",
                                 [f"连续两轮确认新开放的公网 TCP 端口: {new_open}",
                                  f"该资产当前公网可达端口: {sorted(cur_set)}",
                                  "若非刚上线的业务端口，请立即排查是否为绕过 nginx 的容器直连口或数据库端口暴露！"])

    state.set_baseline("ports_by_vantage", baselines_v)
    json.dump(new_pending, open(pending_file + ".tmp", "w"))
    os.replace(pending_file + ".tmp", pending_file)
    print(f"[ports] {now_cst()} external port probe finished via {results_ok}/{len(vantage_nodes)} vantage nodes OK ({len(new_pending)} pending candidates)")


# ---------------------------------------------------------------------------
# Layer 3: daily deep baseline (21 hosts)
# ---------------------------------------------------------------------------
DEEP_HOST_PROBE_SH = r'''#!/bin/bash
# Read-only fast host probe (<10s per host). Outputs JSON via python.
python3 - <<'PYEOF'
import subprocess, os, json, re, hashlib, base64

def run(args, timeout=10):
    try:
        p = subprocess.run(args, input=None, capture_output=True, timeout=timeout)
        return (p.stdout or b"").decode("utf-8", "replace")
    except Exception:
        return ""

def sh(cmd, timeout=10):
    try:
        p = subprocess.run(["bash", "-c", cmd], capture_output=True, timeout=timeout)
        return (p.stdout or b"").decode("utf-8", "replace")
    except Exception:
        return ""

res = {}

# 1. SSH authorized_keys fingerprints
fps = []
for ak in ["/root/.ssh/authorized_keys", "/home/ubuntu/.ssh/authorized_keys"]:
    if os.path.exists(ak):
        for l in open(ak, errors="replace").read().splitlines():
            parts = l.strip().split()
            if len(parts) >= 2 and ("ssh-" in parts[0] or "ecdsa-" in parts[0]):
                try:
                    fp = hashlib.sha256(base64.b64decode(parts[1])).hexdigest()[:16]
                    fps.append(parts[0] + ":" + fp)
                except Exception:
                    pass
res["ssh_keys"] = sorted(set(fps))

# 2. Listening non-loopback ports
listen_ports = set()
for l in sh("ss -lntH 2>/dev/null").splitlines():
    p = l.split()
    if len(p) >= 4:
        ap = p[3]
        ip, port = ap.rsplit(":", 1) if ":" in ap else ("", "")
        if ip not in ("127.0.0.1", "[::1]", "::1") and port.isdigit() and int(port) not in (22, 25):
            listen_ports.add(int(port))
res["listen_ports"] = sorted(listen_ports)

# 3. Docker containers: non-loopback port bindings, privileged, docker.sock mount
docker_risk = []
if sh("command -v docker").strip():
    for line in sh("docker ps --format '{{.Names}}|{{.Ports}}' 2>/dev/null").splitlines():
        if "|" not in line: continue
        name, ports = line.split("|", 1)
        for m in re.finditer(r'(?:0\.0\.0\.0|\[::\]):(\d+)->(\d+)', ports):
            docker_risk.append(f"port:{name}:{m.group(1)}->{m.group(2)}")
    for c in sh("docker ps --format '{{.Names}}' 2>/dev/null").split()[:80]:
        insp = run(["docker", "inspect", c, "--format", "{{.HostConfig.Privileged}}|{{range .Mounts}}{{.Source}}:{{.Destination}};{{end}}|{{.HostConfig.Binds}}"])
        if insp.startswith("true|") or "docker.sock" in insp:
            docker_risk.append(f"priv:{c}:{insp[:120]}")
res["docker_exposed_or_priv"] = sorted(set(docker_risk))

# 4. nginx proxy_pass to database ports
nginx_db_proxy = []
ng_lines = sh("grep -rhnE 'proxy_pass\\s+[^;]+' /www/server/panel/vhost/nginx/ /www/server/nginx/conf/ /etc/nginx/ 2>/dev/null | grep -E ':(8123|9000|3306|6379|5432|27017)\\b' || true")
for l in ng_lines.splitlines()[:20]:
    if ".bak" not in l:
        nginx_db_proxy.append(l.strip()[:160])
res["nginx_db_proxy"] = sorted(set(nginx_db_proxy))

# 5. CH checks (all clickhouse containers)
ch_info = {}
for c in sh("docker ps --format '{{.Names}}' 2>/dev/null | grep -i clickhouse").split():
    q = "SELECT 'u', name, toString(host_ip) FROM system.users UNION ALL SELECT 'd', concat(database,'.',name), '' FROM system.dictionaries WHERE database != 'system' UNION ALL SELECT 't', concat(database,'.',name,'(',engine,')'), '' FROM system.tables WHERE database NOT IN ('system','INFORMATION_SCHEMA','information_schema') AND (engine IN ('Executable','ExecutablePool','URL','MySQL','S3') OR name LIKE 'zz%' OR name LIKE 'ar3x%') FORMAT TSVRaw"
    out = run(["docker", "exec", c, "clickhouse-client", "--max_execution_time=8", "--format", "TSVRaw", "-q", q], 12)
    rows = sorted(l for l in out.splitlines() if l and not l.startswith("Code:"))
    ch_info[c] = rows
res["clickhouse"] = ch_info

# 6. Persistence / suspicious procs / cron / preload
res["preload"] = open("/etc/ld.so.preload").read().strip() if os.path.exists("/etc/ld.so.preload") else ""
sus_procs = []
for l in sh("ps -eo args --no-headers 2>/dev/null").splitlines():
    ll = l.lower()
    if any(k in ll for k in ("xmrig", "stratum", "kinsing", "scan.sh", "bash -i", "chisel", "frpc")) and "grep" not in ll:
        sus_procs.append(l[:140])
res["suspicious_procs"] = sorted(sus_procs)[:20]
cron_bad = []
for l in sh("crontab -l 2>/dev/null").splitlines():
    if ("/tmp/" in l or "/dev/shm" in l or "base64" in l) and "acme" not in l:
        cron_bad.append(l[:160])
res["suspicious_cron"] = sorted(cron_bad)

# 7. Iptables INPUT policy & non-private 9000/8123 ACCEPTs
fw_bad = []
pol = sh("iptables -S INPUT 2>/dev/null | head -1").strip()
if "-P INPUT ACCEPT" in pol:
    # only note, many hosts use ufw which sets chain drops
    pass
for l in sh("iptables -S 2>/dev/null").splitlines():
    if ("--dport 9000" in l or "--dport 8123" in l) and "-j ACCEPT" in l and "apiduo-sec" not in l:
        fw_bad.append(l[:160])
res["fw_ch_accept_rules"] = sorted(fw_bad)[:20]

print("===JSON_START===")
print(json.dumps(res, ensure_ascii=False))
PYEOF
'''


def check_deep_layer(cfg, state, alerter, rebaseline=False):
    hosts = list(cfg["fleet_hosts"].keys()) + ["jump"]
    results = {}

    def probe_one(h):
        if h == "jump":
            p = subprocess.run(["bash"], input=DEEP_HOST_PROBE_SH.encode(), capture_output=True, timeout=50)
            out = p.stdout.decode("utf-8", "replace")
        else:
            rc, out, err = ssh(h, DEEP_HOST_PROBE_SH, timeout=55)
        if "===JSON_START===" in out:
            jtxt = out.split("===JSON_START===")[-1].strip()
            try:
                return h, json.loads(jtxt), None
            except Exception as e:
                return h, None, f"json parse: {e}"
        return h, None, "no json output"

    with concurrent.futures.ThreadPoolExecutor(max_workers=10) as ex:
        for h, data, err in ex.map(probe_one, hosts):
            results[h] = (data, err)

    # Compare with baseline (persistent file per host in state dir/baselines_deep.json)
    baseline_file = os.path.join(state.dir, "deep_baselines.json")
    deep_base = {}
    if os.path.exists(baseline_file):
        try:
            deep_base = json.load(open(baseline_file))
        except Exception:
            deep_base = {}

    diff_alerts = []
    new_base = dict(deep_base)
    ok_cnt = 0
    for h, (data, err) in results.items():
        if data is None:
            diff_alerts.append((f"deep-unreachable:{h}", "HIGH", f"深度巡检无法采集主机数据（{h}）", [f"原因: {err}"]))
            continue
        ok_cnt += 1
        b = deep_base.get(h)
        if rebaseline or b is None:
            new_base[h] = data
            continue

        # Diff SSH keys
        cur_keys = set(data.get("ssh_keys", []))
        base_keys = set(b.get("ssh_keys", []))
        if cur_keys != base_keys:
            added = sorted(cur_keys - base_keys)
            removed = sorted(base_keys - cur_keys)
            diff_alerts.append((f"deep-sshkey:{h}:{hashlib.sha1(str(sorted(cur_keys)).encode()).hexdigest()[:10]}", "CRITICAL",
                                f"SSH root 授权公钥发生变化（{h}）",
                                [f"新增指纹: {added}", f"移除指纹: {removed}", "若非本人换密钥，极可能是入侵后门公钥！"]))

        # Diff non-loopback listen ports vs baseline
        cur_lp = set(data.get("listen_ports", []))
        base_lp = set(b.get("listen_ports", []))
        new_lp = sorted(cur_lp - base_lp)
        if new_lp:
            diff_alerts.append((f"deep-lp:{h}:{','.join(map(str, new_lp))}", "HIGH", f"主机新增非回环监听端口（{h}）",
                                [f"新增监听端口: {new_lp}", f"当前全部非回环端口: {sorted(cur_lp)}"]))

        # New docker privileged or non-loopback published port
        cur_dp = set(data.get("docker_exposed_or_priv", []))
        base_dp = set(b.get("docker_exposed_or_priv", []))
        new_dp = sorted(cur_dp - base_dp)
        new_dp_filtered = [x for x in new_dp if x.startswith("priv:") or x.split(":")[2].split("->")[0] not in ("80", "443")]
        if new_dp_filtered:
            diff_alerts.append((f"deep-docker:{h}:" + hashlib.sha1(str(new_dp_filtered).encode()).hexdigest()[:8], "HIGH",
                                f"Docker 新增公网端口映射或特权容器（{h}）",
                                [f"新增项: {new_dp_filtered[:15]}"]))

        # nginx DB proxy
        cur_ng = set(data.get("nginx_db_proxy", []))
        base_ng = set(b.get("nginx_db_proxy", []))
        new_ng = sorted(cur_ng - base_ng)
        if new_ng:
            diff_alerts.append((f"deep-ngdb:{h}:" + hashlib.sha1(str(new_ng).encode()).hexdigest()[:8], "CRITICAL",
                                f"nginx 新增数据库端口反向代理（{h}）",
                                [f"新增配置: {new_ng[:10]}", "与 39111 事件同类的错误配置，请立即下线！"]))

        # CH changes
        ch_cur = data.get("clickhouse", {})
        ch_base = b.get("clickhouse", {})
        for cont, rows in ch_cur.items():
            cur_s = set(rows)
            base_s = set(ch_base.get(cont, []))
            # Ignore ::/0 user differences? NO, flag both new objects and any ::/0 user
            bad_rows = []
            for r in rows:
                parts = r.split("\t")
                if parts and parts[0] == "u" and "::/0" in r:
                    bad_rows.append("PUBLIC_USER " + r)
            added_rows = sorted(r for r in (cur_s - base_s) if not r.startswith("u\t"))
            # flag any non-merge tree suspicious engine or new dicts or new users
            suspicious_add = [r for r in added_rows if r.startswith(("d\t",)) or any(x in r for x in ("(Executable", "(URL", "(MySQL", "(S3", "zz", "ar3x"))]
            if bad_rows or suspicious_add:
                diff_alerts.append((f"deep-ch:{h}:{cont}:" + hashlib.sha1(str(bad_rows + suspicious_add).encode()).hexdigest()[:8], "CRITICAL",
                                    f"ClickHouse 检出后门/映射/开放账号（{h}/{cont}）",
                                    [f"公网开放用户: {bad_rows[:8]}", f"新增外部对象: {suspicious_add[:10]}"]))

        # Preload & suspicious procs & cron
        if data.get("preload"):
            diff_alerts.append((f"deep-preload:{h}", "CRITICAL", f"/etc/ld.so.preload 非空（{h}）", [f"内容: {data['preload'][:200]}"]))
        if data.get("suspicious_procs"):
            diff_alerts.append((f"deep-proc:{h}:" + hashlib.sha1(str(data['suspicious_procs']).encode()).hexdigest()[:8], "CRITICAL",
                                f"检出可疑入侵/代理/挖矿进程（{h}）", [str(data["suspicious_procs"][:8])]))
        new_cron = sorted(set(data.get("suspicious_cron", [])) - set(b.get("suspicious_cron", [])))
        if new_cron:
            diff_alerts.append((f"deep-cron:{h}:" + hashlib.sha1(str(new_cron).encode()).hexdigest()[:8], "HIGH",
                                f"crontab 新增可疑命令（{h}）", new_cron[:10]))

    json.dump(new_base, open(baseline_file + ".tmp", "w"), ensure_ascii=False, indent=1)
    os.replace(baseline_file + ".tmp", baseline_file)

    sent = 0
    for fp, level, title, lines in diff_alerts:
        if state.should_alert(fp, cfg["alert_cooldown_critical_sec"]):
            alerter.send(level, title, lines)
            sent += 1
    print(f"[deep] {now_cst()} deep audit finished: {ok_cnt}/{len(hosts)} hosts OK, {len(diff_alerts)} diffs ({sent} alerts sent)")


def main():
    args = sys.argv[1:]
    mode = "audit"
    dry_run = "--dry-run" in args
    rebaseline = "--rebaseline" in args
    for a in args:
        if a in ("audit", "ports", "deep"):
            mode = a
    lockf = open(f"{LOCK_BASE}-{mode}.lock", "w")
    try:
        fcntl.flock(lockf, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        print("another apiduo-sec-watch instance is running, skip")
        return

    cfg = json.load(open(CFG_PATH))
    state = State(cfg["state_dir"])
    alerter = Alerter(cfg, dry_run=dry_run)
    t0 = time.time()
    if mode == "audit":
        check_audit_layer(cfg, state, alerter, rebaseline=rebaseline)
    elif mode == "ports":
        check_ports_layer(cfg, state, alerter, rebaseline=rebaseline)
    elif mode == "deep":
        check_deep_layer(cfg, state, alerter, rebaseline=rebaseline)
    state.save()
    print(f"done mode={mode} elapsed={time.time()-t0:.1f}s dry_run={dry_run}")


if __name__ == "__main__":
    main()
