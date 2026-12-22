#!/usr/bin/env bash
# apiduo-cn 生产备份（MySQL 主库 + /data 上传文件 + ClickHouse 结构与计费数据）。
#
# 为什么是这个顺序 —— 按「丢了能不能恢复业务」排：
#   1. MySQL  apiduo_cn：渠道、令牌、用户、额度、价格。丢了 = 站点回到空库，
#      重建要重新录几十个渠道的密钥，基本等于停服。必须独立验证恢复。
#   2. /data 上传文件：用户历史图片/附件。丢了业务能跑，但历史内容 404。
#   3. ClickHouse 消费和退款是未出账数据源，从上月和更早未关闭账期中取最早边界。
#
# 一致性要点：
#   - mysqldump --single-transaction 让 InnoDB 在 RR 隔离级别下取一致快照，
#     全程不锁表，生产可直接跑（不要用 --lock-all-tables）。
#   - 管道到 gzip 时 mysqldump 失败也会留下一个「看起来正常」的坏包，
#     所以 pipefail + 结尾 "Dump completed" 标记双重校验，缺一即判失败删包。
#   - 密码只在容器内从环境读取，不传入宿主机命令参数。
#
# 诚实边界：备份落在同机 /www/backup，只防「误删/误操作/逻辑损坏」，
# 不防磁盘或主机整体故障。异地副本需要对象存储，见 deploy/prod/README.md。
set -euo pipefail

BACKUP_ROOT="${BACKUP_ROOT:-/www/backup/apiduo-cn}"
KEEP_DAYS="${KEEP_DAYS:-14}"
MYSQL_CT="${MYSQL_CT:-apiduo-cn-mysql}"
CH_CT="${CH_CT:-apiduo-cn-clickhouse}"
DATA_DIR="${DATA_DIR:-/www/data/apiduo-cn/data}"
CH_DB="${CH_DB:-apiduo_cn_logs}"

STAMP="$(date +%Y%m%d-%H%M%S)"
DEST="$BACKUP_ROOT/$STAMP"
umask 077
mkdir -p "$BACKUP_ROOT"
mkdir "$DEST"
touch "$DEST/INCOMPLETE"

log() { printf '%s %s\n' "$(date '+%F %T')" "$*"; }

dump_end='^-- Dump completed( on +[0-9]{4}-[0-9]{2}-[0-9]{2} +[0-9]{1,2}:[0-9]{2}:[0-9]{2})? *$'
check_or_rotate_backups() {
    python3 - "$BACKUP_ROOT" "$KEEP_DAYS" "$DEST" "$1" "$dump_end" <<'PY'
import gzip, json, pathlib, re, shutil, sys, time, zlib
from datetime import datetime
dest, mode, dump_end = pathlib.Path(sys.argv[3]), sys.argv[4], sys.argv[5].encode()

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

def verified_dump(path):
    if not valid(path):
        return False
    # 找到表语句后仍跟踪引号和块注释，防止把其中的完成标记当作文件尾。
    tokens = re.compile(rb"""--|/\*|[\w$]+|\S""")
    delimiters = re.compile(rb"""--|/\*|['"`#]""")
    ends = {q: re.compile(rb"\\.|" + q*2 + b"|" + q) for q in (b"'", b'"', b"`")}
    ends[b"/*"] = re.compile(rb"\*/")
    state = previous = b""
    body = expect_table = complete = False
    try:
        with gzip.open(path,"rb") as stream:
            for line in stream:
                if line.isspace():
                    continue
                complete = not state and re.fullmatch(dump_end, line.rstrip(b"\r\n")) is not None
                if complete:
                    continue
                pos = 0
                while pos < len(line):
                    pattern = ends[state] if state else (delimiters if body else tokens)
                    match = pattern.search(line, pos)
                    if not match:
                        break
                    token, pos = match.group(), match.end()
                    if state:
                        if state == b"/*" or token == state:
                            state = b""
                        continue
                    if token in (b"--", b"#"):
                        break
                    if token in ends:
                        state = token
                    if body or state == b"/*":
                        continue
                    if expect_table and (re.match(rb"[\w$]", token) or token == b"`" and line[pos:pos+1] != b"`"):
                        body = True
                    expect_table = (previous, token) in ((b"CREATE", b"TABLE"), (b"INSERT", b"INTO"), (b"DROP", b"TABLE"))
                    previous = token
    except (gzip.BadGzipFile, EOFError, zlib.error):
        return False
    return body and complete

if mode == "verify-dump":
    sys.exit(0 if verified_dump(dest/"mysql.sql.gz.tmp") else 1)
if mode not in ("success","failed"):
    sys.exit("invalid rotation mode")
root = pathlib.Path(sys.argv[1])
try:
    days = int(sys.argv[2])
except ValueError:
    days = 0
if days < 1:
    sys.exit("invalid KEEP_DAYS")
success = mode == "success"

anomalies = []
folders = snapshots(root, anomalies)
if anomalies:
    print("WARN 备份目录时间异常，保留现场:", *anomalies, file=sys.stderr)
if success and (not any(p==dest for p,_ in folders) or not valid(dest/".format-v3") or snapshot_kind(dest)!="current"):
    sys.exit("当前快照未通过轮换前核验，拒绝清理")
kept_failed = kept_dump = False
complete = 0
for folder, age in folders:
    if (folder/"INCOMPLETE").exists():
        keep = not kept_failed or age < 7200
        if folder != dest and not kept_dump and verified_dump(folder/"mysql.sql.gz"):
            kept_dump = keep = True
        kept_failed = True
    elif not success:
        continue
    else:
        # 只有本次成功才允许淘汰冷备，至少保住两个恢复点。
        keep = age < days*86400 or (complete < 2 and any(folder.iterdir()))
        if complete < 2 and snapshot_kind(folder) and (folder == dest or verified_dump(folder/"mysql.sql.gz")):
            complete += 1
    if not keep:
        shutil.rmtree(folder)
PY
}

fail() {
    log "FAILED: $*"
    rm -f "$DEST/billing.jsonl.gz" "$DEST/mysql.sql.gz.tmp"
    check_or_rotate_backups failed
    exit 1
}

# ---------- 1. MySQL ----------
mysql_exec() {
    docker exec "$MYSQL_CT" sh -c '
        [ -n "$MYSQL_ROOT_PASSWORD" ] || exit 1
        export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"
        exec "$@"
    ' sh "$@"
}
oldest_building() {
    mysql_exec mysql --connect-timeout=5 -uroot -BN apiduo_cn \
        -e "SELECT COALESCE(MIN(period),'none') FROM billing_statements WHERE status = 'building'"
}
before_failed=0
before=$(oldest_building) || { before_failed=1; log "WARN dump 前读取未关闭账期失败，继续备份 MySQL"; }
if ! mysql_exec mysqldump -uroot \
        --single-transaction --quick --skip-lock-tables \
        --routines --triggers --events --set-gtid-purged=OFF \
        --default-character-set=utf8mb4 \
        apiduo_cn \
    | gzip -6 > "$DEST/mysql.sql.gz.tmp"; then
    fail "mysqldump 失败（管道任一段非 0）"
fi

# 初验和轮换都要求表结构或数据语句，以及最后一条非空行的完成注释。
mysql_size=$(wc -c < "$DEST/mysql.sql.gz.tmp") || fail "无法读取 MySQL 包长度"
if ! check_or_rotate_backups verify-dump; then
    fail "mysql.sql.gz 缺少 SQL 正文或完整的 Dump completed 注释"
fi

mv "$DEST/mysql.sql.gz.tmp" "$DEST/mysql.sql.gz"
if (( before_failed )); then fail "dump 前账期查询失败，已保留通过校验的 MySQL 包"; fi
after=$(oldest_building) || fail "dump 后读取未关闭账期失败"

# ---------- 2. /data（只保业务文件，不保日志） ----------
# 实测 /data 592M 里 99.9% 是 data/logs/ 的容器 stdout 旧日志（--log-dir 落的盘），
# 与 docker json-file 重复且无恢复价值；log_spool 在下面单独提取恢复证据，
# 备份从 45M 降到百 KB 级，cron 里跑得起、留得住。
data_size=""
if [ -d "$DATA_DIR" ]; then
    if ! tar -C "$(dirname "$DATA_DIR")" -czf "$DEST/data.tar.gz" \
            --exclude='logs' --exclude='log_spool' --exclude='logspool-*.jsonl' \
            "$(basename "$DATA_DIR")" 2>"$DEST/data.tar.err"; then
        fail "打包 $DATA_DIR 失败：$(cat "$DEST/data.tar.err")"
    fi
    data_size=$(wc -c < "$DEST/data.tar.gz") || fail "无法读取业务归档长度"
    rm -f "$DEST/data.tar.err"
fi

# ---------- 3. 两份 spool 的凭证和未确认段 ----------
APP="${APP:-apiduo-cn}"
# 容器 WORKDIR=/data。仅读取目录配置，支持宿主机覆盖。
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

[ -n "$SPOOL_DIR" ] && [ -n "$FALLBACK_DIR" ] && ! [ "$SPOOL_DIR" -ef "$FALLBACK_DIR" ] || fail "无法确认独立 spool 路径"
python3 - "$DEST/spool-evidence.tar.gz" "$SPOOL_DIR" "$FALLBACK_DIR" <<'PY' || fail "spool 证据归档失败"
import json, pathlib, sys, tarfile

with tarfile.open(sys.argv[1], "w:gz", compresslevel=1) as archive:
    for label, root in zip(("main", "fallback"), map(pathlib.Path, sys.argv[2:])):
        marker = root / "logspool.offset"
        confirmed, offset = "", 0
        if marker.exists():
            # 从同一打开的文件读出位置并归档，避免并发 rename 混入后一次确认。
            with marker.open("rb") as f:
                archive.addfile(archive.gettarinfo(fileobj=f, arcname=label+"/"+marker.name), f)
                f.seek(0)
                try:
                    m = json.load(f)
                    name, pos = m["file"], m["offset"]
                    if isinstance(name,str) and name.startswith("logspool-") and name.endswith(".jsonl") and pathlib.Path(name).name==name and type(pos) is int and pos>=0:
                        with (root/name).open("rb") as data:
                            data.seek(max(0,pos-1))
                            if not pos or data.read(1)==b"\n":
                                confirmed,offset = name,pos
                except (ValueError, TypeError, KeyError, FileNotFoundError):
                    pass  # 不可信 marker 时带上所有仍在的段。
        for path in root.iterdir():
            name = path.name
            evidence = name.startswith(("log-gap-", "fallback-corrupt-")) or name=="token-audit-pending"
            segment = name.startswith("logspool-") and name.endswith(".jsonl")
            if evidence or segment and (name>confirmed or name==confirmed and path.stat().st_size>offset):
                archive.add(path, arcname=label+"/"+name)
PY
spool_size=$(wc -c < "$DEST/spool-evidence.tar.gz") || fail "无法读取 spool 归档长度"

# ---------- 4. 校验实际读库、备份会话及未关闭账期 ----------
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

[[ "$CH_DB" =~ ^[a-zA-Z_][a-zA-Z_0-9]*$ ]] || fail "CH_DB 名称非法"
actual=$(app_log_database "$CH_CT") || fail "无法确认 LOG_SQL_DSN 目标实例，请核对 CH 容器、端口及 CH_ALLOWED_HOSTS"
[ "$actual" = "$CH_DB" ] || fail "应用日志库 $actual 与备份目标 $CH_DB 不一致"
ch_query() {
    timeout 1860 docker exec "$CH_CT" sh -c '
        [ -n "$CLICKHOUSE_PASSWORD" ] || exit 1
        exec clickhouse-client "$@"
    ' sh --database "$CH_DB" --receive_timeout=1800 -q "$1"
}
session=$(ch_query "SELECT currentDatabase(), toJSONString(mapKeys(getSetting('additional_table_filters'))),
    notEmpty(getSetting('additional_result_filter')), toUInt64(getSetting('limit')), toUInt64(getSetting('offset'))
    SETTINGS use_query_cache=0 FORMAT TSVRaw") || fail "核对 CH 备份会话失败"
[ "$session" = "$CH_DB"$'\t[]\t0\t0\t0' ] || fail "CH 备份库或会话过滤设置异常"
ddl_sizes=()
for table in logs audit_logs; do
    schema="$DEST/clickhouse-$table.sql"
    ch_query "SHOW CREATE TABLE $CH_DB.$table FORMAT TSVRaw" > "$schema" && [ -s "$schema" ] || fail "导出 CH $table DDL 失败"
    ddl_sizes+=("$(wc -c < "$schema")") || fail "无法读取 CH $table DDL 长度"
done

boundary=$(python3 - "$before" "$after" "${LOG_BACKUP_SINCE:-}" <<'PY'
import datetime as dt, re, sys, time
zone = dt.timezone(dt.timedelta(hours=8))  # 与 BillingPeriodBounds 一致
first = dt.datetime.now(zone).replace(day=1,hour=0,minute=0,second=0,microsecond=0)
previous = (first-dt.timedelta(days=1)).replace(day=1)
bounds = {"previous_month": int(previous.timestamp())}
for name, period in zip(("building_before","building_after"),sys.argv[1:3]):
    if period != "none":
        if not re.fullmatch(r"[0-9]{4}-(0[1-9]|1[0-2])",period):
            sys.exit(1)
        bounds[name] = int(dt.datetime.strptime(period,"%Y-%m").replace(tzinfo=zone).timestamp())
if sys.argv[3]:
    if not re.fullmatch(r"[0-9]+",sys.argv[3]) or not 946684800 <= int(sys.argv[3]) <= time.time()+300:
        sys.exit(1)
    bounds["LOG_BACKUP_SINCE"] = int(sys.argv[3])
source = min(bounds,key=bounds.get)
if bounds[source] < 0:
    sys.exit(1)
print(bounds[source], source)
PY
) || fail "未关闭账期或 LOG_BACKUP_SINCE 非法"
read -r since since_source <<< "$boundary"
log "billing since=$since since_source=$since_source configured_since=${LOG_BACKUP_SINCE:-unset} building_before=$before building_after=$after"
if [ -z "${LOG_BACKUP_SINCE:-}" ]; then
    log "WARN 未配置 LOG_BACKUP_SINCE，未核实无账单头的历史账期"
fi
until=$(date +%s)
source="FROM $CH_DB.logs FINAL WHERE created_at >= $since AND type IN (2,6) AND created_at < $until"
settings="SETTINGS max_execution_time=1800, max_threads=2, max_memory_usage=800000000,
    read_overflow_mode='throw', read_overflow_mode_leaf='throw', result_overflow_mode='throw',
    timeout_overflow_mode='throw', timeout_overflow_mode_leaf='throw', group_by_overflow_mode='throw',
    sort_overflow_mode='throw', limit=0, offset=0, use_query_cache=0"
ch_query "SELECT * $source $settings, output_format_json_quote_64bit_integers=0 FORMAT JSONEachRow" |
    gzip -1 > "$DEST/billing.jsonl.gz" || fail "导出 CH 消费和退款失败"
billing_size=$(wc -c < "$DEST/billing.jsonl.gz") || fail "无法读取计费明细长度"
summary="$DEST/billing-summary.txt"
echo "# database=$CH_DB since=$since until=$until since_source=$since_source configured_since=${LOG_BACKUP_SINCE:-unset} building_before=$before building_after=$after" > "$summary"
ch_query "SELECT type, count(), sum(quota) $source GROUP BY type ORDER BY type $settings FORMAT TSVRaw" >> "$summary" || fail "计费摘要查询失败"
summary_size=$(wc -c < "$summary") || fail "无法读取计费摘要长度"
python3 - "$DEST/billing.jsonl.gz" "$summary" "$since" "$until" <<'PY' || fail "计费明细损坏、为空或与源端摘要不一致"
import gzip, json, re, sys

expected, actual = {}, {}
with open(sys.argv[2]) as f:
    next(f)
    for line in f:
        if not re.fullmatch(r"[26]\t[1-9][0-9]*\t-?[0-9]+\n",line):
            sys.exit("invalid billing summary")
        kind, count, quota = map(int,line.split())
        if kind in expected:
            sys.exit("duplicate billing summary type")
        expected[kind] = [count,quota]
if not expected:
    sys.exit("empty billing summary")

since, until = map(int,sys.argv[3:])
int32 = "user_id type quota prompt_tokens completion_tokens use_time use_time_ms channel_id token_id coding_event_kind"
int64 = "id created_at coding_subscription_id coding_seat_id coding_token_id"
bounds = {key: (-(1<<31), 1<<31) for key in int32.split()}
bounds.update({key: (-(1<<63), 1<<63) for key in int64.split()})
bounds["is_stream"] = (0,256)
strings = "content username token_name model_name group ip request_id upstream_request_id other coding_origin_request_id".split()
columns = set(bounds).union(strings)
def unique_row(pairs):
    row = dict(pairs)
    if len(row) != len(pairs):
        sys.exit("duplicate billing key")
    return row

with gzip.open(sys.argv[1],"rb") as f:
    for n, line in enumerate(f,1):
        row = json.loads(line.decode("utf-8"),object_pairs_hook=unique_row)
        if (not line.endswith(b"\n") or not isinstance(row,dict) or row.keys()!=columns
                or any(type(row.get(k)) is not int or not low <= row[k] < high for k,(low,high) in bounds.items())
                or any(not isinstance(row.get(k),str) for k in strings)
                or row["type"] not in (2,6) or not since <= row["created_at"] < until):
            sys.exit(f"invalid billing row {n}")
        totals = actual.setdefault(row["type"],[0,0])
        totals[0] += 1
        totals[1] += row["quota"]
if actual != expected:
    sys.exit(f"billing totals mismatch: file={actual} source={expected}")
PY
# 在发布前读完整个 gzip，零条 INSERT 也允许，解压错误则保留未完成标记。
ROWS=$(gzip -dc "$DEST/mysql.sql.gz" | LC_ALL=C awk '/^INSERT INTO / {n++} END {print n+0}') || fail "MySQL 包复核解压失败"
python3 - "$DEST" "$mysql_size" "$data_size" "$spool_size" "${ddl_sizes[@]}" "$billing_size" "$summary_size" <<'PY' || fail "无法标记备份格式"
import json, pathlib, sys
folder = pathlib.Path(sys.argv[1])
names = ("mysql.sql.gz","spool-evidence.tar.gz","clickhouse-logs.sql","clickhouse-audit_logs.sql","billing.jsonl.gz","billing-summary.txt")
sizes = {name:(folder/name).stat().st_size for name in names}
if sizes["mysql.sql.gz"] != int(sys.argv[2]):
    sys.exit("MySQL dump size changed")
if [sizes[name] for name in names[1:]] != list(map(int,sys.argv[4:])):
    sys.exit("spool or ClickHouse backup size changed")
if sys.argv[3]:
    sizes["data.tar.gz"] = (folder/"data.tar.gz").stat().st_size
    if sizes["data.tar.gz"] != int(sys.argv[3]):
        sys.exit("data archive size changed")
if not all(sizes.values()):
    sys.exit("empty backup file")
(folder/".format-v3").write_text(json.dumps(sizes))
PY
rm -f "$DEST/INCOMPLETE"
check_or_rotate_backups success

# ---------- 5. 摘要（cron 日志只留一行，便于一眼看是否真跑过） ----------
BYTES=$(( $(du -sk "$DEST" | cut -f1) * 1024 ))
log "backup ok: ${STAMP} $(numfmt --to=iec "$BYTES" 2>/dev/null || echo "${BYTES}B") mysql_insert_stmts=${ROWS}"
