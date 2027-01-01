#!/usr/bin/env bash
# apiduo.cn 上线前自检 —— 在 ai-prod 上执行，只读不写。
#
# 每条判据都对应一次真实踩过的坑，不是泛泛的「检查一下服务」。
# 用法：bash preflight.sh        （期望输出全 OK；WARN 需人工判断，FAIL 必须处理）
set -uo pipefail

APP=apiduo-cn
MYSQL=apiduo-cn-mysql
CH="${CH_CT:-apiduo-cn-clickhouse}"
REDIS=apiduo-cn-redis
PORT=39047
BACKUP_ROOT="${BACKUP_ROOT:-/www/backup/apiduo-cn}"
CH_DB="${CH_DB:-apiduo_cn_logs}"
ready=0
[ "${1:-}" != "--log-ready" ] || ready=1
ok=0; warn=0; fail=0
pass() { printf '  \033[32mOK\033[0m   %s\n' "$*"; ok=$((ok+1)); }
note() { printf '  \033[33mWARN\033[0m %s\n' "$*"; warn=$((warn+1)); }
bad()  { printf '  \033[31mFAIL\033[0m %s\n' "$*"; fail=$((fail+1)); }

# --proxy-peer：采出「容器视角下，连到 3000 的对端地址」。
# 这是 TRUSTED_PROXIES 该不该钉、钉成什么的唯一可靠依据：iptables DNAT 下
# 对端是 127.0.0.1，docker-proxy 用户态转发下是网桥网关。钉错的那一个会让
# ClientIP 恒定成网关 —— 日志和令牌 allow_ips 一起失效，比不钉更糟。
if [ "${1:-}" = "--proxy-peer" ]; then
    pid="$(docker inspect -f '{{.State.Pid}}' "$APP" 2>/dev/null)"
    if [ -z "$pid" ] || [ "$pid" = "0" ]; then
        echo "容器 $APP 未运行，无法采样" >&2
        exit 1
    fi
    echo "采样 10s（每 0.2s 读一次 /proc/$pid/net/tcp{,,6}），只读……"
    python3 - "$pid" <<'PY'
import collections, ipaddress, sys, time

pid = sys.argv[1]
peers = collections.Counter()
loopback = False


def decode(value):
    raw, port = value.split(":")
    port = int(port, 16)
    if len(raw) == 8:
        ip = ipaddress.IPv4Address(bytes.fromhex(raw)[::-1])
    else:
        words = (raw[i : i + 8] for i in range(0, 32, 8))
        ip = ipaddress.IPv6Address(b"".join(bytes.fromhex(w)[::-1] for w in words))
        if ip.ipv4_mapped is not None:
            ip = ip.ipv4_mapped
    shown = f"[{ip}]:{port}" if ip.version == 6 else f"{ip}:{port}"
    return shown, ip.is_loopback


deadline = time.time() + 10
while time.time() < deadline:
    for table in ("tcp", "tcp6"):
        try:
            with open(f"/proc/{pid}/net/{table}") as handle:
                rows = handle.read().splitlines()[1:]
        except OSError:
            continue
        for row in rows:
            fields = row.split()
            if len(fields) < 4 or fields[3] != "01":
                continue
            if int(fields[1].split(":")[1], 16) != 3000:
                continue
            peer, is_loop = decode(fields[2])
            peers[peer] += 1
            loopback = loopback or is_loop
    time.sleep(0.2)

if not peers:
    print("没采到活动连接：站点空闲，或 nginx 到上游的连接已经关掉。")
    print("在有流量的时段重跑一次。")
    sys.exit(0)

for peer, count in peers.most_common():
    print(f"  {peer:<44} {count} 次")
print()
if loopback:
    print("对端是回环：可以钉 TRUSTED_PROXIES=127.0.0.1/32，比默认更窄且不影响 ClientIP。")
    print("写进 /www/data/apiduo-cn/.env 后需要 --force-recreate 才生效。")
else:
    print("对端不是回环，是上面那个网关地址。不要写 127.0.0.1/32 —— 那会让 ClientIP")
    print("恒定成网关，日志与 allow_ips 一起失效。正确值就是上面那个网关地址的 /32")
    print("（TRUSTED_PROXIES=<网关>/32），比默认信任整个私网更窄且不影响 ClientIP；")
    print("写进 /www/data/apiduo-cn/.env 后需要 --force-recreate 才生效。")
PY
    exit 0
fi

# 容器 WORKDIR=/data。仅读取目录配置，支持宿主机覆盖。
DATA_DIR="${DATA_DIR:-/www/data/apiduo-cn/data}"
spool_path() {
    case "$1" in
        /data/*) printf '%s/%s' "$DATA_DIR" "${1#/data/}" ;;
        /*) return 1 ;;
        *) printf '%s/%s' "$DATA_DIR" "${1#./}" ;;
    esac
}
paths="$(docker exec "$APP" sh -c 'printf "%s\n%s" "${LOG_WRITER_SPOOL_DIR:-data/log_spool}" "${LOG_SYNC_FALLBACK_SPOOL_DIR:-}"' 2>/dev/null)" || paths=""
writer_path="${paths%%$'\n'*}"
fallback_path="${paths#*$'\n'}"
[ "$paths" != "$writer_path" ] || fallback_path=""
if [ -z "${SPOOL_DIR:-}" ]; then
    SPOOL_DIR=$(spool_path "$writer_path") || SPOOL_DIR=""
    [ -n "$writer_path" ] || SPOOL_DIR=""
fi
if [ -n "${LOG_SYNC_FALLBACK_SPOOL_DIR:-}" ]; then
    FALLBACK_DIR="$LOG_SYNC_FALLBACK_SPOOL_DIR"
elif [ -n "$fallback_path" ]; then
    FALLBACK_DIR=$(spool_path "$fallback_path") || FALLBACK_DIR=""
else
    FALLBACK_DIR="$SPOOL_DIR/fallback"
fi

coding_plan_sql() {
    docker exec -i "$MYSQL" sh -c '
        [ -n "$MYSQL_ROOT_PASSWORD" ] && [ -n "$MYSQL_DATABASE" ] || exit 1
        export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"
        exec mysql --connect-timeout=5 -uroot -BN "$MYSQL_DATABASE"
    ' 2>/dev/null
}

# inspect 只取名称和网络。DSN 只经管道传递，不打印凭据。
app_log_database() {
    local identity
    identity=$(docker inspect -f '{{.Name}} {{json .NetworkSettings.Networks}}' "$1" 2>/dev/null) || return 1
    docker exec "$APP" printenv LOG_SQL_DSN 2>/dev/null | python3 -c '
import ipaddress, json, re, sys, urllib.parse as url

def normalize(host):
    host = host.strip().strip("[]").lower()
    try:
        return str(ipaddress.ip_address(host))
    except ValueError:
        return host.rstrip(".")

name, networks = sys.argv[1].split(" ",1)
allowed = [name.lstrip("/"), sys.argv[2], *sys.argv[3].split(",")]
for net in json.loads(networks).values():
    allowed.extend(net.get("Aliases") or [])
    allowed.extend([net.get("IPAddress"), net.get("GlobalIPv6Address")])
dsn = url.urlsplit(sys.stdin.read().strip())
if dsn.scheme not in ("clickhouse","tcp","http","https") or not dsn.hostname:
    sys.exit(1)
if "," in dsn.netloc.rsplit("@",1)[-1] or dsn.port not in (None,9000,8123,9440,8443):
    sys.exit(1)
if normalize(dsn.hostname) not in {normalize(h) for h in allowed if h and h.strip()}:
    sys.exit(1)
params = url.parse_qs(dsn.query, keep_blank_values=True)
if {key.lower() for key in params} & {"hosts","alt_hosts","http_proxy","https_proxy","no_proxy","proxy"}:
    sys.exit(1)
names = params.get("database", [url.unquote(dsn.path[1:]) or "default"])
if len(names)!=1 or not re.fullmatch(r"[a-zA-Z_][a-zA-Z_0-9]*",names[0]):
    sys.exit(1)
print(names[0])' "$identity" "$1" "${CH_ALLOWED_HOSTS:-}" 2>/dev/null
}

log_health_sql() {
    docker exec "$CH" clickhouse-client --database "$CH_DB" --format TSVRaw -q "$1" 2>/dev/null
}

check_spool() {
    local label=$1 dir=$2 info rows bytes minutes gaps oldest corrupt audits position
    if ! info=$(python3 - "$dir" <<'PY'
import json, os, re, sys, time
directory = sys.argv[1]
now = time.time()
rows = size = gaps = oldest = gap_age = corrupt = audits = 0
filename, offset = "", 0
marker = os.path.join(directory, "logspool.offset")
if os.path.exists(marker):
    with open(marker) as handle:
        m = json.load(handle)
    filename, offset = m["file"], m["offset"]
    if not re.fullmatch(r"logspool-[a-zA-Z0-9_.~-]+\.jsonl", filename) or type(offset) is not int or offset < 0:
        raise ValueError("invalid marker")
    with open(os.path.join(directory, filename), "rb") as f:
        if offset:
            f.seek(offset-1)
            if f.read(1) != b"\n":
                raise ValueError("invalid marker boundary")
for entry in os.scandir(directory):
    name = entry.name
    if name.startswith("log-gap-") and name.endswith(".pending"):
        gaps += 1
        gap_age = max(gap_age, now-entry.stat().st_mtime)
    if name.startswith("fallback-corrupt-") and name.endswith(".bin"):
        corrupt += 1
    if name == "token-audit-pending":
        audits += sum(a.name.endswith(".json") for a in os.scandir(entry.path))
    if not (name.startswith("logspool-") and name.endswith(".jsonl")) or name < filename:
        continue
    start = offset if name == filename else 0
    stat = entry.stat()
    if stat.st_size <= start:
        continue
    oldest = max(oldest, now-stat.st_mtime)
    size += stat.st_size-start
    # 大积压只统计字节，避免监控反复全扫磁盘。
    if size <= 64 << 20:
        with open(entry.path,"rb") as f:
            f.seek(start)
            for chunk in iter(lambda: f.read(1 << 20), b""):
                rows += chunk.count(b"\n")
    else:
        rows = "未全扫"
print(rows, size, int(oldest//60), gaps, int(gap_age), corrupt, audits, f"{filename}:{offset}")
PY
    ); then
        spool_empty=0
        bad "$label spool 不可读或 marker 非法，核对 $dir"
        return
    fi
    read -r rows bytes minutes gaps oldest corrupt audits position <<< "$info"
    if (( bytes > 0 && ready && gaps+corrupt+audits==0 )) && [ -z "${3:-}" ]; then
        sleep 2
        check_spool "$label" "$dir" "$position"
        return
    fi
    if (( bytes > 0 )); then
        spool_empty=0
        if (( ready )) && [[ "${3:-}" = "$position" || "$minutes" -ge 2 ]]; then
            bad "$label spool 积压复查未推进或超过两分钟"
        fi
        note "$label spool 积压 $rows 行（$bytes 字节，最老约 $minutes 分钟未确认）"
    else
        pass "$label spool 无积压"
    fi
    (( gaps == 0 )) || bad "$label 资金缺口 $gaps 个，最老约 $oldest 秒未确认"
    (( corrupt == 0 )) || bad "$label 损坏记录隔离 $corrupt 个未核销"
    (( audits == 0 )) || bad "$label Token 审计待核对 $audits 个"
}

check_spools() {
    spool_empty=1
    if [[ -z "$SPOOL_DIR" || -z "$FALLBACK_DIR" || "$SPOOL_DIR" -ef "$FALLBACK_DIR" ]]; then
        bad "日志写入器持久目录不可确认或重合，检查挂载和路径覆盖"
        spool_empty=0
        return
    fi
    check_spool main "$SPOOL_DIR"
    check_spool fallback "$FALLBACK_DIR"
}

check_outboxes() {
    local stats count age holds hold_age due audit audit_age building
    stats=$(coding_plan_sql <<'SQL'
SELECT /*+ MAX_EXECUTION_TIME(5000) */
  (SELECT COUNT(*) FROM (SELECT 1 FROM task_billing_log_outbox WHERE delivered_at=0 AND NOT (LEFT(event_key,11)='mj_pending:' AND next_retry_at=9223372036854775807) LIMIT 1000) p),
  COALESCE(UNIX_TIMESTAMP()-(SELECT created_at FROM task_billing_log_outbox FORCE INDEX (idx_tbl_retention) WHERE delivered_at=0 AND NOT (LEFT(event_key,11)='mj_pending:' AND next_retry_at=9223372036854775807) ORDER BY id LIMIT 1),0),
  (SELECT COUNT(*) FROM (SELECT 1 FROM task_billing_log_outbox FORCE INDEX (idx_tbl_due) WHERE delivered_at=0 AND next_retry_at<=UNIX_TIMESTAMP() LIMIT 1000) d),
  (SELECT COUNT(*) FROM (SELECT 1 FROM task_billing_log_outbox WHERE delivered_at=0 AND LEFT(event_key,11)='mj_pending:' AND next_retry_at=9223372036854775807 LIMIT 1000) h),
  COALESCE(UNIX_TIMESTAMP()-(SELECT MIN(created_at) FROM task_billing_log_outbox WHERE delivered_at=0 AND LEFT(event_key,11)='mj_pending:' AND next_retry_at=9223372036854775807),0),
  (SELECT COUNT(*) FROM (SELECT 1 FROM audit_outbox WHERE delivered_at=0 LIMIT 1000) a),
  COALESCE(UNIX_TIMESTAMP()-(SELECT MIN(created_at) FROM audit_outbox WHERE delivered_at=0),0),
  (SELECT COUNT(*) FROM billing_statements WHERE status='building' AND GREATEST(created_at,updated_at)<UNIX_TIMESTAMP()-3600);
SQL
    ) || stats=""
    if ! [[ "$stats" =~ ^[0-9]+([[:space:]]+[0-9]+){7}$ ]]; then
        bad "无法查询任务和审计 outbox / billing，核对迁移与 MySQL"
        return
    fi
    read -r count age due holds hold_age audit audit_age building <<< "$stats"
    if (( ready && (count>=100 || age>=120 || audit>=100 || audit_age>=120) )) && [ -z "${1:-}" ]; then
        sleep 1
        check_outboxes retry
        return
    fi
    check_backlog "任务日志 outbox 到期=$due" "$count" "$age"
    check_backlog "审计 outbox" "$audit" "$audit_age"
    if (( holds > 0 )); then
        note "mj_pending 业务待扣占位 $holds 条，最老约 $hold_age 秒未确认，单独核对应收"
    else
        pass "mj_pending 无业务占位"
    fi
    (( building == 0 )) || note "billing 长期 building 超过一小时 $building 条"
}
check_backlog() {
    local summary="$1 pending=$2 最老约 $3 秒未确认"
    if (( $2 >= 1000 || $3 >= 600 )); then bad "$summary，检查投递停滞"
    elif (( $2 >= 100 || $3 >= 120 )); then
        if (( ready )); then bad "$summary"; else note "$summary"; fi
    else pass "$summary"
    fi
}

check_ttl() {
    local target tables table engine actual saw=0
    target=$(docker exec "$APP" sh -c 'echo "${LOG_SQL_CLICKHOUSE_TTL_DAYS-0}"' 2>/dev/null) || target=""
    [[ "$target" =~ ^[0-9]+$ ]] || { bad "LOG_SQL_CLICKHOUSE_TTL_DAYS 配置非法或无法读取"; return; }
    # TSVRaw 的 engine_full 可能跨行，先折叠空白，再按 Go 的天数表达式判断。
    tables=$(log_health_sql "SELECT name,engine_full FROM system.tables WHERE database=currentDatabase() AND name IN ('logs','logs_order_backup','logs_mergetree_backup','logs_replacing_staging')" |
        awk '/^(logs|logs_order_backup|logs_mergetree_backup|logs_replacing_staging)\t/ {if (NR>1) printf "\n"; printf "%s\t",$1; $1=""}
             {for (i=1;i<=NF;i++) if ($i!="") printf "%s ",$i}') || tables=""
    local pattern=' TTL toDateTime\(created_at\) \+ (toIntervalDay\(([0-9]+)\)|INTERVAL ([0-9]+) DAY)( DELETE)?( SETTINGS .*)?$'
    while IFS=$'\t' read -r table engine; do
        [ -n "$table" ] || continue
        [ "$table" != logs ] || saw=1
        engine=${engine% }
        actual=0
        if [[ "$engine" == *" TTL "* ]]; then
            if [[ "$engine" =~ $pattern ]]; then
                actual="${BASH_REMATCH[2]:-}${BASH_REMATCH[3]:-}"
                [[ "$actual" =~ ^0+$ ]] && actual=unknown
            else
                actual=unknown
            fi
        fi
        if [ "$actual" = unknown ] || [ "$actual" -ne "$target" ]; then
            local msg="ClickHouse $table 实际 TTL=${actual} 天，配置目标=${target} 天（0 表示无 TTL）"
            if [ "$table" = logs ]; then bad "$msg"; else note "$msg"; fi
        elif [ "$actual" -gt 0 ] && [ "$actual" -lt 90 ]; then
            note "ClickHouse $table 日志保留仅 $actual 天"
        else
            pass "ClickHouse $table 实际 TTL=${actual} 天（0 表示无 TTL）"
        fi
    done <<< "$tables"
    (( saw == 1 )) || bad "无法确认 ClickHouse logs 实际 TTL"
}

# common.SysLog / SysError 的行首，不能从业务日志或请求路径中提取状态。
sys_prefix='^[[]SYS[]] [0-9][0-9][0-9][0-9]/[0-9][0-9]/[0-9][0-9] - [0-9][0-9]:[0-9][0-9]:[0-9][0-9] [|] '
# FatalLog 的正文由可变参数切片格式化，通常带外层方括号。
# 新版本统一标注数据库初始化错误，兼容升级前直接输出的驱动连接错误。
fatal_db='dial (tcp[46]?|unix) |failed to connect to |Error (1044|1045|1049|2002|2003) [(]|unable to open database file|code: (210|516),'
fatal_config='InitChannelCache (failed|失败):|failed to start HTTP server:|HTTP 服务启动失败:|failed to parse (Redis connection string|CHANNEL_UPDATE_FREQUENCY):|Redis ping test failed:|failed to configure trusted proxies:|解析 Redis 连接字符串失败:|解析 CHANNEL_UPDATE_FREQUENCY 失败:|Redis 连接测试失败:|设置可信代理失败:'
fatal_init="${sys_prefix/SYS/FATAL}"'[[]?(failed to initialize (resources|database|authorization|password encryption):|初始化(资源|数据库|权限控制|密码加密)失败:|refusing ClickHouse log TTL change |invalid LOG_SQL_CLICKHOUSE_TTL_DAYS |unrecognized ClickHouse logs TTL |'"$fatal_db|$fatal_config)"
writer_risk='task billing commit unresolved|log writer insert timed out|log inserter close failed|fallback connection close failed|submission requires reconciliation|task submission checkpoint failed|task submission balances unconfirmed|cannot persist pending submission|cannot persist log gap|no writable log gap directory|token audit could not be persisted|audit outbox unavailable|log writer degraded to synchronous|cannot resolve log writer shutdown gap|log writer disabled|log writer replay failed|refusing automatic replay|log writer spool gap|log writer startup failed|billing and log cleanup blocked|cannot verify clickhouse log visibility|log (spool|fallback) (append|confirm|persistence|replay|close) failed|log writer (encode failed|shutdown|insert stalled|reconnect failed)|log database split|audit log write failed|审计日志写入失败|audit event may be lost|audit outbox delivery pending|audit fallback acknowledgement pending|unresolved log gap|audit shutdown flush pending|token audit (directory unavailable|awaiting commit)|invalid pending token audit|corrupt fallback spool record isolated|unresolved log quarantine|log spool record skipped|log exceeds int32 range|invalid log spool marker|refusing clickhouse log ttl|invalid log_sql_clickhouse_ttl_days|unrecognized clickhouse logs ttl'
billing_risk='billing (issue|job|build|export|report) ([(]manual[)] )?failed|billing (issued|issue [(]manual[)] done):.*failed=[1-9]'
check_writer_heartbeat() {
    local enabled started age heartbeat since=15m
    enabled=$(docker exec "$APP" sh -c 'echo "${LOG_WRITER_ASYNC:-false}"' 2>/dev/null) || { bad "无法读取日志写入器开关"; return; }
    case "$enabled" in 1|t|T|TRUE|True|true) ;; *) return ;; esac
    started=$(docker inspect -f '{{.State.StartedAt}}' "$APP" 2>/dev/null) || started=""
    age=$(python3 -c 'import calendar,sys,time
print(int(time.time())-calendar.timegm(time.strptime(sys.argv[1][:19],"%Y-%m-%dT%H:%M:%S")))' "$started" 2>/dev/null) || age=-1
    if (( age >= 0 && age < 900 )); then since=$started; fi
    # 宽限期内不能用缺少心跳掩盖明确的持久化失败。
    if ! heartbeat=$(docker logs --since "$since" "$APP" 2>&1 | awk -v age="$age" -v prefix="$sys_prefix" '
        !sub(prefix,"") {next}
        /^log writer alive: queued=[0-9]+ pending=[0-9]+ written=[0-9]+ replayed=[0-9]+ failed=[0-9]+ fallback=[0-9]+ blocked=(true|false)[[:space:]]*$/ {
            last=$0
        }
        /^Task billing commit unresolved([[:space:]]|$)/ {unresolved=1}
        tolower($0) ~ /^(cannot persist pending submission|no writable log gap directory|token audit could not be persisted|task submission checkpoint failed|audit event may be lost)/ {
            if (age>=0 && age<600) failed=1
            last="persist-failed"
        }
        END { print failed ? "persist-failed" : (unresolved ? "unresolved" : last) }'); then
        bad "无法读取日志写入器心跳"
    elif [ "$heartbeat" = persist-failed ]; then
        bad "日志写入器凭证持久化失败，核对出账阻断"
    elif [ "$heartbeat" = unresolved ]; then
        bad "Task billing commit unresolved，核对未决任务回执"
    elif [ -z "$heartbeat" ] && (( age >= 0 && age < 600 )); then
        pass "日志写入器启动宽限期内"
    elif [[ "$heartbeat" =~ [[:space:]]blocked=false([[:space:]]|$) ]]; then
        pass "日志写入器最近心跳 blocked=false"
    else
        bad "日志写入器心跳缺失、blocked=true 或未确认阻断状态"
    fi
}

check_backup() {
    local result age pending legacy anomalies
    if ! result=$(python3 - "$BACKUP_ROOT" <<'PY'
import json, pathlib, re, sys, time
from datetime import datetime
def valid(path):
    return path.is_file() and path.stat().st_size > 0

def unique_lengths(pairs):
    sizes = dict(pairs)
    if len(sizes) != len(pairs):
        raise ValueError("duplicate backup file")
    return sizes

def snapshot_kind(folder):
    if (folder/"INCOMPLETE").exists() or not valid(folder/"mysql.sql.gz"):
        return ""
    evidence = [folder/name for name in ("spool-evidence.tar.gz","clickhouse-logs.sql","clickhouse-audit_logs.sql")]
    native, rows, summary = (folder/name for name in ("billing.native.gz","billing.jsonl.gz","billing-summary.txt"))
    marker = folder/".format-v3"
    if marker.exists() or rows.exists() or summary.exists():
        detail = rows if marker.exists() or rows.exists() else native
        files = evidence + [folder/"mysql.sql.gz",detail,summary]
        if not all(map(valid, files)) or summary.stat().st_size > 4096:
            return ""
        lines = summary.read_bytes().splitlines()
        if (not 2 <= len(lines) <= 3 or not lines[0].startswith(b"# ")
                or not all(re.fullmatch(rb"[26]\t[1-9][0-9]*\t-?[0-9]+",line) for line in lines[1:])
                or len({line[:1] for line in lines[1:]}) != len(lines)-1):
            return ""
        # JSONEachRow 快照必须核对清单。旧 Native 摘要不含 configured_since。
        if marker.exists() or rows.exists() or b"configured_since=" in lines[0]:
            if not valid(marker) or marker.stat().st_size > 4096:
                return ""
            try:
                declared = json.loads(marker.read_bytes(), object_pairs_hook=unique_lengths)
            except ValueError:
                return ""
            if not isinstance(declared, dict) or any(type(n) is not int for n in declared.values()):
                return ""
            if "data.tar.gz" in declared:
                data = folder/"data.tar.gz"
                if not valid(data):
                    return ""
                files.append(data)
            if declared != {f.name:f.stat().st_size for f in files}:
                return ""
        return "current"
    if any(p.exists() for p in evidence+[native]):
        return "legacy" if all(map(valid, evidence+[native])) else ""
    return "legacy" if valid(folder/"data.tar.gz") or valid(folder/"clickhouse-schema.sql") else ""

def snapshots(root, anomalies):
    fmt = "%Y%m%d-%H%M%S"
    now = time.time()
    entries = []
    for folder in root.iterdir():
        if not re.fullmatch(r"[0-9]{8}-[0-9]{6}",folder.name) or folder.is_symlink() or not folder.is_dir():
            continue
        try:
            stamp = datetime.strptime(folder.name, fmt).timestamp()
            if datetime.fromtimestamp(stamp).strftime(fmt) != folder.name or stamp > now + 300:
                raise ValueError
        except (ValueError, OverflowError, OSError):
            anomalies.append(folder.name)
            continue
        entries.append((stamp,folder))
    return [(folder,max(0,int(now-stamp))) for stamp,folder in sorted(entries,reverse=True)]

root = pathlib.Path(sys.argv[1])
anomalies = []
folders = snapshots(root, anomalies)
# 新版备份有独立的格式标识。损坏或空摘要不能把目录降格为旧版。
strict = any(not (p/"INCOMPLETE").exists() and
             ((p/".format-v3").exists() or (p/"billing-summary.txt").exists()) for p,_ in folders)
age = pending = -1
legacy = 0
for i,(folder,seconds) in enumerate(folders):
    if (folder/"INCOMPLETE").exists():
        if i==0:
            pending = seconds
        continue
    kind = snapshot_kind(folder)
    if kind=="current" or (kind=="legacy" and not strict):
        legacy = int(kind=="legacy")
        age = seconds
        break
    if i==0:
        pending = 7200
print(age,pending,legacy,",".join(anomalies))
PY
    ); then bad "备份目录无法核验"; return; fi
    read -r age pending legacy anomalies <<< "$result"
    [ -z "$anomalies" ] || note "备份目录时间异常，未参与新鲜度判断和轮换：$anomalies"
    if (( pending >= 7200 )); then bad "最新备份未完成超过 2 小时或缺文件"
    elif (( pending >= 0 && age >= 0 )); then note "最新备份进行中，按上次完整快照核对新鲜度"
    fi
    if (( age < 0 )); then
        bad "无可用的完整备份"
    elif (( age > 26*3600 )); then bad "最近完整备份超过 26h，检查备份任务"
    elif (( legacy )); then note "旧格式备份 $((age/3600))h 前，待首次新格式备份后按摘要核对"
    else pass "最近完整备份 $((age/3600))h 前"
    fi
}

actual_db=$(app_log_database "$CH") || actual_db=""
if ! [[ "$CH_DB" =~ ^[a-zA-Z_][a-zA-Z_0-9]*$ ]]; then
    bad "CH_DB 名称非法"
    exit 1
elif [ "$actual_db" != "$CH_DB" ]; then
    bad "应用 LOG_SQL_DSN 目标不可确认，请核对 CH 容器、端口、CH_ALLOWED_HOSTS 和 CH_DB"
    if (( ready )); then exit 1; fi
fi
if (( ready )); then
    if log_health_sql "SELECT count() FROM (SELECT 1 FROM logs FINAL LIMIT 1) SETTINGS max_execution_time=5, max_threads=2" | grep -Eq '^[01]$'; then
        pass "ClickHouse logs 可读"
    else
        bad "ClickHouse logs 不可读"
    fi
    started=$(docker inspect -f '{{.State.StartedAt}}' "$APP" 2>/dev/null) || started=""
    if [ -z "$started" ] || ! startup=$(docker logs --since "$started" "$APP" 2>&1 |
        awk -v prefix="$sys_prefix" -v fatal="$fatal_init" '
        $0 ~ fatal {print "fatal initialization failed"; next}
        sub(prefix,"") && tolower($0) ~ /^(log database verified:|log writer enabled:|log writer startup failed|log writer degraded to synchronous|log database split)/'); then
        bad "未确认日志写入器接管，检查同步降级和容器日志"
    elif grep -Eiq '^(fatal initialization failed|log writer startup failed|log writer degraded to synchronous|log database split)' <<< "$startup"; then
        bad "应用初始化失败或日志写入器异常，核对出账阻断"
    elif ! grep -Eq '^log writer enabled:' <<< "$startup" ||
         ! grep -Eq "^log database verified: writer and queries both use [\"']?$CH_DB[\"']?([[:space:]]|$)" <<< "$startup"; then
        bad "缺少日志写入器接管或精确的 $CH_DB 读写目标验证"
    else
        pass "日志写入器已接管 $CH_DB"
    fi
    check_writer_heartbeat
    check_spools
    check_outboxes
    check_ttl
    (( fail == 0 )) || exit 1
    echo LOG_READY_OK
    exit 0
fi

echo "== 1. 容器 =="
for c in $APP $MYSQL $CH $REDIS; do
    st="$(docker inspect -f '{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$c" 2>/dev/null)"
    [ -z "$st" ] && { bad "$c 不存在"; continue; }
    case "$st" in
        running\|healthy) pass "$c running/healthy" ;;
        running\|)        note "$c 运行中但无 healthcheck" ;;
        *)                bad "$c 状态=$st" ;;
    esac
done

echo "== 2. 应用可用性与版本 =="
body="$(curl -s --noproxy '*' --max-time 5 "http://127.0.0.1:$PORT/api/status" || true)"
if printf '%s' "$body" | grep -q '"success":true'; then
    pass "/api/status success=true"
else
    bad "/api/status 未返回 success=true（进程活着≠DB 就绪）"
fi
ver="$(printf '%s' "$body" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("data",{}).get("version",""))' 2>/dev/null)"
[ -n "$ver" ] && pass "运行版本 $ver" || note "未能解析版本号"
echo "       容器镜像: $(docker inspect -f '{{.Config.Image}}' $APP 2>/dev/null)"
echo "       容器启动: $(docker inspect -f '{{.State.StartedAt}}' $APP 2>/dev/null)"

echo "== 3. 备份新鲜度（每日 04:20）=="
check_backup

echo "== 4. 磁盘 =="
used="$(df -P /www | awk 'NR==2{gsub("%","",$5); print $5}')"
if [ "$used" -lt 80 ]; then pass "/www 使用 ${used}%"
else bad "/www 使用 ${used}%（≥80% 会拖慢 MySQL/CH 合并）"; fi

echo "== 5. nginx =="
if nginx -t >/dev/null 2>&1; then pass "nginx -t 通过"; else bad "nginx -t 失败"; fi
cert=/www/server/panel/vhost/cert/apiduo.cn/fullchain.pem
if [ -f "$cert" ]; then
    days=$(( ( $(date -d "$(openssl x509 -in "$cert" -noout -enddate | cut -d= -f2)" +%s) - $(date +%s) ) / 86400 ))
    if [ "$days" -gt 21 ]; then pass "证书剩余 ${days} 天"
    else bad "证书剩余 ${days} 天 —— acme 续期可能已失效"; fi
else
    note "未找到证书 $cert"
fi

echo "== 6. 限流参数（人工判断，不是对错）=="
zone="$(grep -ho 'rate=[0-9]*r/m' /opt/apiduo-cn/nginx/*.conf 2>/dev/null | head -1)"
burst="$(grep -ho 'burst=[0-9]*' /opt/apiduo-cn/nginx/*.conf 2>/dev/null | head -1)"
echo "       nginx: ${zone:-未设置} ${burst:-未设置}"
echo "       应用:  GLOBAL=$(grep -h '^GLOBAL_API_RATE_LIMIT' /www/data/apiduo-cn/.env 2>/dev/null | cut -d= -f2) / CRITICAL=$(grep -h '^CRITICAL_RATE_LIMIT' /www/data/apiduo-cn/.env 2>/dev/null | cut -d= -f2)"

echo "== 7. 点击日志链路 =="
[ -z "$actual_db" ] || check_writer_heartbeat
recent="$(docker exec "$CH" clickhouse-client -q \
    "SELECT count() FROM $CH_DB.logs FINAL WHERE created_at > toUnixTimestamp(now()) - 3600" 2>/dev/null)"
# 近 1 小时 0 行不一定是故障：低峰没转发时本来就 0 行。区分「真低峰」与「链路断」
# 要看两件事 —— spool 是否有积压（writer 写不进去会落盘）、nginx 是否有「本应落
# CH 日志」的 /v1 请求却没落库。
# 注意：401/403/404/429 以及选渠道阶段失败的 503（model_not_found / Gate 503）、
# 只扣钱包不写消费日志的 /v1/files 上传、未实现的 501 等，设计上本来就不写 CH logs；
# 把它们算作「计费转发」会在流量低谷因外部扫描或客户端异常产生误报（实测踩坑：
# 近 1 小时仅 2 条外部扫描 POST /v1/messages 401 就报 WARN，preflight WARN=1）。
# 因此只统计「对应日志开关开启时必定写 CH」的请求：
#   - status=200 且 LogConsumeEnabled != false 的计费模型/任务端点（含 POST /v1/models/* Gemini 推理）；
#   - status=500/502/504 且容器 ERROR_LOG_ENABLED=true（上游/重试链路已尝试并写 type=5 错误日志）。
# 可通过 RELAY_ACCESS_LOGS（空格分隔路径）覆盖默认的 3 个本实例 vhost 日志。
consume_log_enabled=1
consume_opt="$(printf '%s\n' "SELECT value FROM options WHERE \`key\` = 'LogConsumeEnabled' LIMIT 1;" | coding_plan_sql | tr -d '[:space:]' || true)"
if [ "$consume_opt" = "false" ]; then
    consume_log_enabled=0
fi
error_log_enabled=0
if docker exec "$APP" sh -c 'printf "%s" "${ERROR_LOG_ENABLED:-}"' 2>/dev/null | grep -q '^true$'; then
    error_log_enabled=1
fi
check_spools
relay_info="$(RELAY_ACCESS_LOGS="${RELAY_ACCESS_LOGS:-}" CONSUME_LOG_ENABLED="$consume_log_enabled" ERROR_LOG_ENABLED="$error_log_enabled" python3 - <<'PY' 2>/dev/null
import datetime, os, re

now = datetime.datetime.now(datetime.timezone.utc)
window = 3600
consume_on = os.environ.get("CONSUME_LOG_ENABLED") == "1"
error_on = os.environ.get("ERROR_LOG_ENABLED") == "1"

default_logs = (
    "/www/wwwlogs/apiduo.cn.log",
    "/www/wwwlogs/tokenplan.apiduo.cn.log",
    "/www/wwwlogs/workbuddy.apiduo.cn.log",
)
custom_logs = os.environ.get("RELAY_ACCESS_LOGS", "").split()
paths = tuple(custom_logs) if custom_logs else default_logs

# 只匹配在 HTTP 200 时会写 CH 消费/任务日志的计费推理与生成端点；
# 刻意排除 /v1/files（上传只扣钱包不写消费日志）、/v1/fine-tunes 与 /v1/images/variations（501 不写）。
exact_paths = {
    "/v1/chat/completions",
    "/v1/completions",
    "/v1/messages",
    "/v1/responses",
    "/v1/responses/compact",
    "/v1/alpha/search",
    "/v1/tools/search",
    "/v1/tools/fetch",
    "/v1/images/generations",
    "/v1/images/edits",
    "/v1/edits",
    "/v1/embeddings",
    "/v1/audio/transcriptions",
    "/v1/audio/translations",
    "/v1/audio/speech",
    "/v1/rerank",
    "/v1/moderations",
    "/v1/video/generations",
    "/v1/videos",
    "/v1/contents/generations/tasks",
}
engines_re = re.compile(r"^/v1/engines/[^/]+/embeddings$")
models_re = re.compile(r"^/v1/models/[^/]+$")  # Gemini :generateContent / :streamGenerateContent 拼接在 path 里
models_action_re = re.compile(r"^/v1/models/.+:(generateContent|streamGenerateContent)$")
videos_remix_re = re.compile(r"^/v1/videos/[^/]+/remix$")
line_re = re.compile(
    r"\[(\d+/\w+/\d+:\d+:\d+:\d+) ([+-]\d{4})\] \"(POST) (/v1/[^?\s]*)(?:\?[^\s]*)? HTTP/[\d.]+\" (\d{3}) "
)

def is_billing_endpoint(path):
    if path in exact_paths:
        return True
    return bool(engines_re.match(path) or models_re.match(path) or models_action_re.match(path) or videos_remix_re.match(path))

total = 0
seen = False
for path in paths:
    try:
        handle = open(path, errors="ignore")
    except OSError:
        continue
    seen = True
    with handle:
        for line in handle:
            m = line_re.search(line)
            if not m or not is_billing_endpoint(m.group(4)):
                continue
            status = int(m.group(5))
            if status == 200:
                if not consume_on:
                    continue
            elif status in (500, 502, 504):
                if not error_on:
                    continue
            else:
                # 401/403/404/409/413/422/429/499/501/503 等本来就不写 CH logs
                continue
            try:
                ts = datetime.datetime.strptime(m.group(1) + m.group(2), "%d/%b/%Y:%H:%M:%S%z")
            except ValueError:
                continue
            age = (now - ts).total_seconds()
            if -60 <= age <= window:
                total += 1
print(f"found:{total}" if seen else "missing")
PY
)"
if ! [[ "$recent" =~ ^[0-9]+$ ]]; then
    bad "无法查询 $CH_DB.logs"
elif [ "$recent" -gt 0 ]; then
    pass "近 1 小时写入 ${recent} 条日志"
else
    if [ "$spool_empty" -ne 1 ]; then
        note "近 1 小时 0 条日志，spool 未确认排空，日志写入器可能停滞"
    else
        case "$relay_info" in
            found:*)
                relay="${relay_info#found:}"
                if [ "$relay" -gt 0 ]; then
                    note "近 1 小时 0 条日志，但 nginx 有 ${relay} 条应落日志的计费/上游错误请求（200 或上游 5xx）—— 日志写入链路可能断了"
                else
                    pass "近 1 小时 0 条日志（低峰：无应落日志的 /v1 请求、spool 无积压）"
                fi
                ;;
            missing)
                note "近 1 小时 0 条日志（spool 无积压，但未找到/无法读取 nginx 访问日志，无法核对是否有转发）"
                ;;
            *)
                note "近 1 小时 0 条日志（spool 无积压，nginx 日志核对结果: ${relay_info}）"
                ;;
        esac
    fi
fi

echo "== 8. 配置漂移提醒 =="
if docker ps --format '{{.Names}}' | grep -qx "${APP}-mock"; then
    note "${APP}-mock 仍在运行（手工 docker run，不在 compose 里）"
    echo "       ⚠️ compose down 时会报 network has active endpoints，先 stop 它"
fi
extra="$(docker ps --filter "label=com.docker.compose.project=apiduo-cn" --format '{{.Names}}' | wc -l)"
echo "       compose 项目内容器数: $extra（期望 4：app / mysql / redis / clickhouse）"

echo "== 9. 安全基线（IP 追溯链路）=="

# 9.1 端口只绑回环。绑到 0.0.0.0 时，同网段任何主机都能直连并伪造
#     X-Forwarded-For，日志里的 IP 与 PAT 的 allow_ips 同时失效。
binds="$(docker port $APP 2>/dev/null | awk -F' -> ' '{print $2}' | paste -sd, -)"
if [ -z "$binds" ]; then
    note "读不到端口映射（容器未运行？）"
else
    nonloop="$(printf '%s\n' "$binds" | tr ',' '\n' | grep -vE '^(127\.0\.0\.1|\[::1\]):' || true)"
    if [ -n "$nonloop" ]; then
        bad "端口映射含非回环地址 $nonloop —— 必须 127.0.0.1:$PORT:3000"
    else
        pass "端口只绑回环（$binds）"
    fi
fi

# 9.2 nginx 必须把真实客户端地址传进来。少了这一行，所有请求的 ClientIP
#     都会是代理地址，日志里查不到人。
ngdir=/www/server/panel/vhost/nginx
[ -d "$ngdir" ] || ngdir=/opt/apiduo-cn/nginx
if grep -qs 'X-Forwarded-For' "$ngdir"/apiduo* 2>/dev/null; then
    pass "nginx 转发 X-Forwarded-For"
else
    bad "nginx 未转发 X-Forwarded-For（$ngdir）—— 所有请求都会记成代理地址"
fi

envs="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' $APP 2>/dev/null)"

# 9.3 TRUSTED_PROXIES 不能写成全放行；未设置时默认只信回环 + 私网。
#     注意私网信任是有代价的：容器接在多个网络时，同网络的其他容器能绕过
#     nginx 直连 3000 并伪造 X-Forwarded-For（绕过 allow_ips 与按 IP 限流）。
tp="$(printf '%s\n' "$envs" | sed -n 's/^TRUSTED_PROXIES=//p' | head -1)"
nets="$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$APP" 2>/dev/null | wc -w)"
if printf '%s' "$tp" | grep -qE '(^|,)(0\.0\.0\.0/0|::/0|\*)(,|$)'; then
    bad "TRUSTED_PROXIES=$tp 等于信任所有来源，X-Forwarded-For 可被任意伪造"
elif [ -z "$tp" ]; then
    if [ "$nets" -gt 1 ]; then
        note "TRUSTED_PROXIES 未设置，而容器接了 $nets 个网络：同网络容器可绕过 nginx 伪造 XFF —— 用 --proxy-peer 测出 nginx 源地址后钉死"
    else
        pass "TRUSTED_PROXIES 未设置（默认只信回环 + 私网，配合 9.1 已足够）"
    fi
else
    # 显式钉死时必须是可解析且足够窄的地址（单个 /32，或 ≥/24 的 IPv4 网段；
    # 这是 --proxy-peer 采到的 nginx 入口网关，比默认信任整个私网更窄）。
    tp_narrow="$(printf '%s' "$tp" | python3 -c '
import ipaddress, sys

raw = sys.stdin.read().strip()
items = [part.strip() for part in raw.split(",") if part.strip()]
ok = bool(items)
for item in items:
    try:
        net = ipaddress.ip_network(item, strict=False)
    except ValueError:
        ok = False
        break
    if (net.version == 4 and net.prefixlen < 24) or (net.version == 6 and net.prefixlen < 64):
        ok = False
        break
print("ok" if ok else "wide")
' 2>/dev/null)"
    if [ "$tp_narrow" = "ok" ]; then
        pass "TRUSTED_PROXIES=$tp 已显式钉死（只信任该入口地址，其余私网不再默认可信）"
    else
        note "TRUSTED_PROXIES=$tp 过宽或无法解析 —— 只认 --proxy-peer 采到的单个对端 /32（或 ≥/24 网段）"
    fi
fi

# 9.4 会话密钥必须固定。为空时每次启动随机生成：重启掉所有会话，
#     依赖它的 HMAC（产物直链、缓存完整性）也会一起失效。
ss="$(printf '%s\n' "$envs" | sed -n 's/^SESSION_SECRET=//p' | head -1)"
if [ -z "$ss" ]; then
    note "SESSION_SECRET 未注入：每次启动随机生成，重启掉所有会话"
elif [ "$ss" = "random_string" ]; then
    bad "SESSION_SECRET=random_string：程序会拒绝启动"
else
    pass "SESSION_SECRET 已固定（${#ss} 字符）"
fi

# 9.5 空库重建后最容易漏的一步：status=false 表示没有 setup 记录且没有 root，
#     /api/setup 对所有人开放，可被直接创建 root 接管站点。
#     注意不能只看 root_init：空库和已初始化都是 false。
setup_body="$(curl -s --noproxy '*' --max-time 5 "http://127.0.0.1:$PORT/api/setup" || true)"
initialized="$(printf '%s' "$setup_body" | python3 -c 'import sys,json;print(str(json.load(sys.stdin).get("data",{}).get("status")).lower())' 2>/dev/null)"
case "$initialized" in
    true)  pass "已初始化（/api/setup 不再开放创建 root）" ;;
    false) bad "/api/setup status=false —— 未初始化，任何人都能创建 root 接管站点" ;;
    *)     note "读不到 /api/setup 的 status（$setup_body）" ;;
esac

# 9.6 内存缓存是选路代码的开关，不是性能选项。
mc="$(printf '%s\n' "$envs" | sed -n 's/^MEMORY_CACHE_ENABLED=//p' | head -1)"
if [ "$mc" = "true" ]; then
    pass "MEMORY_CACHE_ENABLED=true"
else
    bad "MEMORY_CACHE_ENABLED=${mc:-未设置} —— 会退到每请求查库的另一套选路"
fi

# 9.7 应用必须真正接入 Redis：部署脚本只验证 Redis 容器 PONG，应用 env 漏配
#     REDIS_CONN_STRING 时会正常关闭 Redis（/api/status 仍然 success），直到
#     Coding Plan 闸门请求才 503 coding_gate_unavailable。
redis_conn="$(printf '%s\n' "$envs" | sed -n 's/^REDIS_CONN_STRING=//p' | head -1)"
if [ -n "$redis_conn" ]; then
    pass "应用已注入 REDIS_CONN_STRING"
else
    bad "应用未注入 REDIS_CONN_STRING —— Redis 缓存/限流/Coding Plan 闸门会静默失效或 fail closed"
fi

# 9.8 追溯窗口由日志 TTL 决定。只记 7 天等于「一周前的盗刷查不到」。
#     system.tables 没有 ttl 列，TTL 只出现在 engine_full 里。
check_ttl

echo "== 10. Coding Plan 遗留补偿 =="

if ! present="$(coding_plan_sql <<'SQL'
SELECT COUNT(*) FROM information_schema.tables
WHERE table_schema = DATABASE() AND table_name = 'coding_plan_gate_compensations';
SQL
)"; then
    bad "无法检查主库补偿表，核对 MySQL 容器、库名与凭据"
elif [ "$present" = 0 ]; then
    pass "尚无补偿表，跳过遗留检查"
elif [ "$present" != 1 ]; then
    bad "无法确认补偿表状态"
elif ! legacy="$(coding_plan_sql <<'SQL'
-- Same predicate as legacyCodingGateEvents. Before migration even release_all
-- with a known name is untrusted because its window snapshot is absent.
SET @snapshot = (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema = DATABASE() AND table_name = 'coding_plan_gate_compensations'
    AND column_name IN ('window_rev','window_bucket','short_millis','long_millis','window_generation','window_sum'));
SET @valid = IF(@snapshot = 6,
  '(COALESCE(window_rev,0)>0 AND COALESCE(window_bucket,0)>0 AND COALESCE(short_millis,0)>0 AND COALESCE(long_millis,0)>short_millis AND COALESCE(window_generation,-1)>=0 AND COALESCE(window_sum,-1)>=0)', 'FALSE');
SET @inspect = CONCAT('SELECT COUNT(*) FROM coding_plan_gate_compensations WHERE resolved_at=0 AND
  (kind IS NULL OR CAST(kind AS BINARY) NOT IN (''sync_window'',''release_all'',''release_concurrency'',''advance_revision'',''release_inflight'',''failed_admission'')
  OR (CAST(kind AS BINARY) IN (''sync_window'',''release_all'') AND NOT ', @valid, '))');
PREPARE inspect_gate FROM @inspect;
EXECUTE inspect_gate;
DEALLOCATE PREPARE inspect_gate;
SQL
)" || ! [[ "$legacy" =~ ^[0-9]+$ ]]; then
    bad "无法统计遗留补偿，检查表结构和查询权限"
elif [ "$legacy" = 0 ]; then
    pass "无未决的未知类型或缺少窗口快照的补偿"
else
    note "未决遗留补偿 $legacy 条。旧消费者可能循环报错，禁止带存量混跑。先用能识别该类型的版本排空，或排空所有旧进程后由新版阻断相关订阅（503）、按主库权威重建并验证结清"
fi

echo "== 11. Coding Plan Redis 容量 =="
if ! memory="$(docker exec "$REDIS" sh -c '
    [ -n "$REDIS_PASSWORD" ] || exit 1
    export REDISCLI_AUTH="$REDIS_PASSWORD"
    exec redis-cli --raw INFO memory
' 2>/dev/null)"; then
    note "Redis 容器未运行或未配置密码，无法验收容量"
elif ! metrics="$(printf '%s\n' "$memory" | awk -F: '
    {sub(/\r$/, "", $2)}
    $1=="used_memory" {used=$2}
    $1=="maxmemory" {cap=$2}
    $1=="maxmemory_policy" {policy=$2}
    END {
        if (used !~ /^[0-9]+$/ || cap !~ /^[0-9]+$/ || policy !~ /^[a-z0-9-]+$/) exit 1
        rate = cap+0 > 0 ? used*100/cap : 0
        print used, cap, policy, int(rate), (cap+0>0 && cap+0<419430400)
    }')"; then
    note "Redis INFO memory 不完整，请核对认证和 INFO 权限"
else
    read -r redis_used redis_max policy rate undersized <<< "$metrics"
    if [ "$policy" != noeviction ]; then
        bad "Redis 策略 $policy 可能淘汰闸门键，改为 noeviction"
    fi
    if [ "$undersized" = 1 ]; then
        bad "Redis maxmemory=$redis_max B 低于 400 MiB（366 天峰值 193.47 MiB）。限制销售，按手册扩至 512mb / 容器 768m 后复验"
    fi
    summary="Redis used_memory=$redis_used maxmemory=$redis_max policy=$policy 使用率 $rate%"
    if [ "$redis_max" = 0 ]; then
        note "Redis maxmemory=0，未设上限，跳过使用率判断，另核容器 OOM 风险"
    elif [ "$rate" -ge 80 ]; then
        bad "${summary}，noeviction 可能拒写，停止扩售并扩容"
    elif [ "$rate" -ge 60 ]; then
        note "${summary}，复核其他业务与重建余量"
    elif [ "$undersized" = 0 ] && [ "$policy" = noeviction ]; then
        pass "$summary"
    fi
fi

echo "== 12. ClickHouse 内存与系统表 =="
ch_server_limit="$(docker exec "$CH" clickhouse-client -q "SELECT value FROM system.server_settings WHERE name = 'max_server_memory_usage'" 2>/dev/null | tr -d '[:space:]')"
ch_mem_limit="$(docker inspect -f '{{.HostConfig.Memory}}' "$CH" 2>/dev/null | tr -d '[:space:]')"
case "$ch_server_limit" in
    ''|*[!0-9]*) note "读不到 ClickHouse max_server_memory_usage" ;;
    *)
        if [ "$ch_server_limit" -ge 8589934592 ]; then
            pass "ClickHouse max_server_memory_usage=$ch_server_limit B（≥8 GiB）"
        else
            bad "ClickHouse max_server_memory_usage=$ch_server_limit B 低于 8 GiB，RSS 空闲已约 3.3G，账单聚合等查询会触发 Code: 241"
        fi
        ;;
esac
case "$ch_mem_limit" in
    ''|*[!0-9]*) note "读不到 ClickHouse 容器 mem_limit" ;;
    0) note "ClickHouse 容器未设 mem_limit，OOM 风险由宿主机承担" ;;
    *)
        if [ "$ch_server_limit" != "" ] && [ -n "${ch_server_limit//[!0-9]/}" ] && [ "$ch_server_limit" -ge "$ch_mem_limit" ] 2>/dev/null; then
            bad "ClickHouse 容器 mem_limit=$ch_mem_limit B 不大于服务端上限 $ch_server_limit B —— 会先被 cgroup OOM 杀而非 Code: 241"
        else
            pass "ClickHouse 容器 mem_limit=$ch_mem_limit B（大于服务端上限）"
        fi
        ;;
esac
ch_rss="$(docker exec "$CH" clickhouse-client -q "SELECT value FROM system.asynchronous_metrics WHERE metric = 'MemoryResident'" 2>/dev/null | tr -d '[:space:]')"
case "$ch_rss" in
    ''|*[!0-9]*) note "读不到 ClickHouse RSS（MemoryResident）" ;;
    *)
        if [ "$ch_mem_limit" != "" ] && [ -n "${ch_mem_limit//[!0-9]/}" ] && [ "$ch_mem_limit" -gt 0 ] 2>/dev/null; then
            rss_pct=$((ch_rss * 100 / ch_mem_limit))
            if [ "$rss_pct" -ge 85 ]; then
                bad "ClickHouse RSS=$((ch_rss / 1048576)) MiB / 容器 $((ch_mem_limit / 1048576)) MiB（${rss_pct}%），接近 OOM 或 Code: 241"
            elif [ "$rss_pct" -ge 70 ]; then
                note "ClickHouse RSS=$((ch_rss / 1048576)) MiB / 容器 $((ch_mem_limit / 1048576)) MiB（${rss_pct}%），复核查询余量"
            else
                pass "ClickHouse RSS=$((ch_rss / 1048576)) MiB / 容器 $((ch_mem_limit / 1048576)) MiB（${rss_pct}%）"
            fi
        fi
        ;;
esac
ch_sys_bytes="$(docker exec "$CH" clickhouse-client -q "SELECT sum(bytes_on_disk) FROM system.parts WHERE active AND database = 'system'" 2>/dev/null | tr -d '[:space:]')"
ch_sys_top="$(docker exec "$CH" clickhouse-client -q "SELECT concat(table, ' ', formatReadableSize(sum(bytes_on_disk))) FROM system.parts WHERE active AND database = 'system' GROUP BY table ORDER BY sum(bytes_on_disk) DESC LIMIT 1" 2>/dev/null)"
case "$ch_sys_bytes" in
    ''|*[!0-9]*) note "读不到 ClickHouse 系统表占用" ;;
    *)
        if [ "$ch_sys_bytes" -ge 4294967296 ]; then
            bad "ClickHouse 系统表占用 $((ch_sys_bytes / 1048576)) MiB（最大：${ch_sys_top:-未知}）—— 清理并检查 config.d 的 TTL/采集周期"
        elif [ "$ch_sys_bytes" -ge 1073741824 ]; then
            note "ClickHouse 系统表占用 $((ch_sys_bytes / 1048576)) MiB（最大：${ch_sys_top:-未知}），建议清理 text_log/metric_log"
        else
            pass "ClickHouse 系统表占用 $((ch_sys_bytes / 1048576)) MiB（最大：${ch_sys_top:-无}）"
        fi
        ;;
esac
ch_241="$(docker exec "$CH" clickhouse-client -q "SELECT count() FROM system.text_log WHERE event_time > now() - INTERVAL 24 HOUR AND message LIKE '%Code: 241%'" 2>/dev/null | tr -d '[:space:]')"
case "$ch_241" in
    ''|*[!0-9]*) note "读不到 ClickHouse 近 24h Code: 241 计数" ;;
    0) pass "近 24h 无 ClickHouse Code: 241（内存超限）" ;;
    *) note "近 24h ClickHouse 日志出现 $ch_241 条 Code: 241（内存超限），检查 RSS 与 merge 负载" ;;
esac

echo "== 13. 风险日志（近 24h：任务提交、Coding Plan、易支付回调、日志写入器）=="
# awk 无匹配也返回 0，pipefail 仍能捕获 docker logs 失败。
if ! risk_lines="$(docker logs --since 24h "$APP" 2>&1 | awk -v prefix="$sys_prefix" -v writer="$writer_risk" -v billing="$billing_risk" -v fatal="$fatal_init" '
    /^\[GIN\]/ {next}
    $0 ~ fatal {print "fatal initialization failed"; next}
    /task_submission_orphan_risk|CRITICAL Coding Plan|WARN Coding Plan maintenance has no leader|epay_subscription_notify_failed|audit log write failed|审计日志写入失败/ {print; next}
    sub(prefix,"") && (tolower($0) ~ ("^(" writer ")") || tolower($0) ~ billing)')"; then
    note "读取应用日志失败（$APP 近 24h 风险日志无法判定）"
elif [ -z "$risk_lines" ]; then
    pass "近 24h 未发现任务提交、Coding Plan、易支付回调或日志写入器风险日志"
else
    risk_total="$(printf '%s\n' "$risk_lines" | wc -l | tr -d ' ')"
    orphan_lines="$(printf '%s\n' "$risk_lines" | grep -c 'task_submission_orphan_risk' || true)"
    critical_lines="$(printf '%s\n' "$risk_lines" | grep -c 'CRITICAL Coding Plan' || true)"
    leader_lines="$(printf '%s\n' "$risk_lines" | grep -c 'no leader' || true)"
    epay_lines="$(printf '%s\n' "$risk_lines" | grep -c 'epay_subscription_notify_failed' || true)"
    writer_lines="$(printf '%s\n' "$risk_lines" | grep -Eic "$writer_risk" || true)"
    billing_lines="$(printf '%s\n' "$risk_lines" | grep -Eic "$billing_risk" || true)"
    fatal_lines="$(printf '%s\n' "$risk_lines" | grep -Fxc 'fatal initialization failed' || true)"
    note "近 24h 风险日志 $risk_total 条（task_submission_orphan_risk=$orphan_lines / CRITICAL Coding Plan=$critical_lines / 维护无 leader=$leader_lines / 易支付回调失败=$epay_lines / 日志写入器及审计=${writer_lines} / billing 失败=${billing_lines} / 初始化失败=${fatal_lines}），按日志上下文人工核账"
fi

echo "== 14. 业务指标（近 10 分钟）=="

# 14.1 入口 5xx 与 P95 延迟：读 nginx 访问日志（apiduo.cn + tokenplan.apiduo.cn）。
# rt= 由 vhost 的 apiduo_cn_perf / apiduo_tp_perf 日志格式写在 combined 末尾。
# 5xx 统计所有入口。P95 排除 /v1/、/v1beta/、/pg/ 的上游耗时，
# 以及 /static/ 和超过 50000 字节的响应，避免把下载耗时算进控制台延迟。
http_metrics="$(python3 - <<'PY' 2>/dev/null
import datetime, math, re

tz = datetime.timezone(datetime.timedelta(hours=8))
now = datetime.datetime.now(tz)
window = 600
total = s5 = 0
lat = []
unreadable = []
for path in ("/www/wwwlogs/apiduo.cn.log", "/www/wwwlogs/tokenplan.apiduo.cn.log"):
    try:
        handle = open(path, errors="ignore")
    except OSError:
        unreadable.append(path)
        continue
    with handle:
        for line in handle:
            m = re.match(r'\S+ \S+ \S+ \[(\d+/[A-Za-z]+/\d+:\d+:\d+:\d+) \+0800\] "(\S+) (\S+) [^"]*" (\d{3}) (\d+) ', line)
            if not m:
                continue
            try:
                ts = datetime.datetime.strptime(m.group(1), "%d/%b/%Y:%H:%M:%S").replace(tzinfo=tz)
            except ValueError:
                continue
            if (now - ts).total_seconds() > window:
                continue
            status = int(m.group(4))
            size = int(m.group(5))
            total += 1
            if status >= 500:
                s5 += 1
                continue
            target = m.group(3).split("?", 1)[0]
            if target.startswith(("/v1/", "/v1beta/", "/pg/", "/static/")) or size > 50000:
                continue
            rt = re.search(r' rt=([0-9.]+)\s*$', line)
            if rt:
                lat.append(float(rt.group(1)) * 1000)
if not total:
    print("ERR unreadable" if len(unreadable) == 2 else "ERR no_samples")
    raise SystemExit
lat.sort()
p95 = f"{lat[max(0, math.ceil(0.95 * len(lat)) - 1)]:.0f}" if lat else "-"
print(total, s5, p95, len(lat), *unreadable)
PY
)" || http_metrics=""
if [ "$http_metrics" = "ERR unreadable" ]; then
    note "无法统计入口 HTTP 指标（两份 nginx 访问日志均不可读）"
elif [ "$http_metrics" = "ERR no_samples" ]; then
    note "无法统计入口 HTTP 指标（近 10 分钟无匹配的 nginx 访问日志）"
elif ! [[ "$http_metrics" =~ ^[1-9][0-9]*[[:space:]][0-9]+[[:space:]]([0-9]+|-)[[:space:]][0-9]+([[:space:]]/[^[:space:]]+)?$ ]]; then
    note "无法统计入口 HTTP 指标（nginx 访问日志采集失败或格式不符）"
else
    read -r req_total req_5xx p95_ms rt_samples missing_log <<< "$http_metrics"
    if [ -n "$missing_log" ]; then
        note "无法统计入口 HTTP 指标的全部样本（$missing_log 不可读，以下仅统计可读日志）"
    fi
    rate=0
    [ "$req_total" -gt 0 ] && rate=$((req_5xx * 1000 / req_total))
    http_summary="近 10 分钟请求 ${req_total}，5xx ${req_5xx}（$((rate / 10)).$((rate % 10))%）"
    if [ "$req_5xx" -ge 15 ] || { [ "$req_5xx" -ge 5 ] && [ "$rate" -ge 100 ]; }; then
        bad "入口 5xx $http_summary —— 查 nginx error log 与上游状态"
    elif [ "$req_5xx" -ge 5 ]; then
        note "入口 5xx $http_summary —— 查 nginx error log 与上游状态"
    else
        pass "入口 5xx $http_summary"
    fi
    p95_label="${p95_ms}ms"
    [ "$p95_ms" = "-" ] && p95_label="无（无符合条件的 rt= 样本）"
    if [ "$rt_samples" -lt 20 ]; then
        pass "控制台/API P95 延迟 ${p95_label}（样本 ${rt_samples}<20，暂不判定）"
    elif [ "${p95_ms%%.*}" -ge 3000 ]; then
        bad "控制台/API P95 延迟 ${p95_label}（样本 ${rt_samples}，阈值 3000ms）"
    elif [ "${p95_ms%%.*}" -ge 1500 ]; then
        note "控制台/API P95 延迟 ${p95_label}（样本 ${rt_samples}，阈值 1500ms）"
    else
        pass "控制台/API P95 延迟 ${p95_label}（样本 ${rt_samples}）"
    fi
fi

# 14.2 未投递数量封顶 1000，待扣占位不参与投递时长判断。
check_outboxes

# 14.3 Coding Plan 维护 leader：system_task_locks 的 coding_plan_maintenance
# 租约 TTL 90s、每 20s 续期。租约过期表示没有实例在跑维护/补偿/清理/outbox 投递。
if ! lease_row="$(coding_plan_sql <<'SQL'
SELECT COALESCE(locked_by,''), COALESCE(locked_until,0), UNIX_TIMESTAMP()
FROM system_task_locks WHERE type = 'coding_plan_maintenance' LIMIT 1;
SQL
)"; then
    note "无法查询 system_task_locks（Coding Plan 维护 leader）"
elif [ -z "$lease_row" ]; then
    bad "Coding Plan 维护无 leader：system_task_locks 无 coding_plan_maintenance 记录"
else
    read -r leader_name leader_until db_now <<< "$lease_row"
    if [[ "$leader_until" =~ ^[0-9]+$ ]] && [[ "$db_now" =~ ^[0-9]+$ ]] && [ "$leader_until" -gt "$db_now" ]; then
        pass "Coding Plan 维护 leader=$leader_name 租约剩余 $((leader_until - db_now))s"
    else
        expired=$(( db_now - leader_until ))
        [ "$expired" -lt 0 ] && expired=0
        bad "Coding Plan 维护无 leader：租约已过期 ${expired}s（${leader_name:-未知}）—— 维护/补偿/清理已停"
    fi
fi

echo "== 15. ClickHouse 日志表健康 =="

expected_key='created_at,request_id,cityHash64(type,user_id,token_name,model_name,quota,prompt_tokens,completion_tokens,use_time,use_time_ms,is_stream,channel_id,token_id,ip,content,upstream_request_id,other,coding_subscription_id,coding_seat_id,coding_token_id,coding_origin_request_id,coding_event_kind)'
key_ok=0
staging_ok=0
log_meta="$(log_health_sql "SELECT engine, sorting_key
    FROM system.tables WHERE database = currentDatabase() AND name = 'logs'")" || log_meta=""
log_engine="${log_meta%%$'\t'*}"
log_key="$(printf '%s' "${log_meta#*$'\t'}" | tr -d '[:space:]')" || log_key=""
if [ "$log_engine" = ReplacingMergeTree ] && [ "$log_key" = "$expected_key" ]; then
    key_ok=1
    pass "logs 使用 ReplacingMergeTree，完整事件排序键一致"
elif [ -z "$log_meta" ]; then
    bad "读不到 logs 引擎或排序键，检查表、权限和 ClickHouse 版本"
else
    bad "logs 引擎或排序键不匹配（engine=${log_engine} sorting_key=${log_key}），需在维护窗口核查"
fi

staging="$(log_health_sql 'EXISTS TABLE logs_replacing_staging')" || staging=""
case "$staging" in
    0) staging_ok=1; pass "无 logs_replacing_staging" ;;
    1) bad "存在 logs_replacing_staging，迁移或恢复未完成，保留现场并停写核查" ;;
    *) bad "无法确认 logs_replacing_staging 状态" ;;
esac

log_counts="$(log_health_sql 'SELECT (SELECT count() FROM logs), (SELECT count() FROM logs FINAL) SETTINGS final = 0')" || log_counts=""
if [[ "$log_counts" =~ ^([0-9]+)[[:space:]]([0-9]+)$ ]]; then
    plain_rows="${BASH_REMATCH[1]}"
    final_rows="${BASH_REMATCH[2]}"
    if [ "$plain_rows" -gt "$final_rows" ]; then
        if [ "$key_ok" = 1 ] && [ "$staging_ok" = 1 ]; then
            note "logs plain=$plain_rows FINAL=${final_rows}，有未合并副本，计费读取走 FINAL，低峰可执行 OPTIMIZE TABLE $CH_DB.logs FINAL"
        else
            note "logs plain=$plain_rows FINAL=${final_rows}，迁移状态或排序键未通过检查，保留现场并只读核查"
        fi
    elif [ "$plain_rows" -eq "$final_rows" ]; then
        pass "logs plain=FINAL=$final_rows"
    else
        bad "logs plain=$plain_rows 小于 FINAL=${final_rows}，停写复查行数与表状态"
    fi
else
    bad "无法比较 logs 物理行数和 FINAL 行数"
fi

# 与 logWriter.replay 一致，分隔相邻列以免残缺的字节在边界拼成有效字符。
invalid_utf8="$(log_health_sql "SELECT count() FROM logs FINAL WHERE NOT isValidUTF8(concat(
    ifNull(username, ''), '|', ifNull(token_name, ''), '|', ifNull(model_name, ''), '|', ifNull(\`group\`, ''), '|',
    ifNull(ip, ''), '|', ifNull(request_id, ''), '|', ifNull(upstream_request_id, ''), '|', ifNull(other, ''), '|',
    ifNull(content, ''), '|', ifNull(coding_origin_request_id, '')))")" || invalid_utf8=""
if [ "$invalid_utf8" = 0 ]; then
    pass "logs 无非法 UTF-8 行"
elif [[ "$invalid_utf8" =~ ^[0-9]+$ ]]; then
    note "logs 有 $invalid_utf8 行旧版非法 UTF-8，将阻塞 spool 自动重放，保留文件并人工核对"
else
    note "无法检查 logs 非法 UTF-8，核对列、权限与 ClickHouse 版本"
fi

for backup_table in logs_order_backup logs_mergetree_backup; do
    if ! backup_rows="$(log_health_sql "SELECT ifNull(toString(total_rows), 'unknown') FROM system.tables
        WHERE database = currentDatabase() AND name = '$backup_table'")"; then
        note "无法检查 $backup_table"
    elif [ -z "$backup_rows" ]; then
        pass "$backup_table 不存在"
    elif [[ "$backup_rows" =~ ^[0-9]+$ ]]; then
        pass "$backup_table 存在，物理行数 ${backup_rows}（自身 TTL 见第 9.8 节）"
    else
        note "$backup_table 存在，无法读取物理行数"
    fi
done

echo
printf '结果: OK=%d WARN=%d FAIL=%d\n' "$ok" "$warn" "$fail"
[ "$fail" -eq 0 ] || exit 1
