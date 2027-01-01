"""Run from the repo with uv run --no-project deploy/prod/scripts_test.py."""
import datetime as dt
import gzip
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from tempfile import TemporaryDirectory
from threading import Thread

prod = Path(__file__).resolve().parent


class Webhook(BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(500 if self.path == "/500" else 200)
        self.end_headers()
        self.wfile.write(b'{"errcode":42}' if self.path == "/reject" else b'{"errcode":0}')


with TemporaryDirectory() as temp:
    root = Path(temp)
    main = root / "data/log_spool/node"
    fallback = root / "other"
    backups = root / "backups"
    state = root / "state"
    for folder in (main, fallback, backups):
        folder.mkdir(parents=True)
    (root / "python3").symlink_to(sys.executable)
    (root / "preflight.sh").symlink_to(prod / "preflight.sh")
    env = dict(PATH=f"{root}:/usr/bin:/bin:/usr/sbin:/sbin", DATA_DIR=str(root / "data"),
               BACKUP_ROOT=str(backups), LOG=str(root / "alerts"), STATE=str(state),
               ENV_FILE=str(root / "unused"), PREFLIGHT=str(root / "health"),
               APIDUO_CN_LOCK=str(root / "lock"), APIDUO_CN_DIR=temp,
               LOCAL_CURL=shutil.which("curl"), LOG_SYNC_FALLBACK_SPOOL_DIR=str(fallback))

    def stub(name, script):
        path = root / name
        path.write_text("#!/bin/bash\n" + script)
        path.chmod(0o700)

    def run(script, *args, rc=0, **options):
        result = subprocess.run(["bash", prod / script, *args], cwd=root, env=env | options,
                                capture_output=True, text=True, timeout=20)
        assert result.returncode == rc, (script, result.returncode, result.stdout, result.stderr)
        return result.stdout + result.stderr

    env['TRACE'] = str(root/'sql')
    stub("curl", r'''
case "$*" in
    *api/status*) echo '{"success":true,"version":"test"}' ;;
    *https://*|*http://*) echo unsafe >> "$TRACE.unsafe"; exit 41 ;;
    *)
        [[ "$*" == *"--config -"* ]] || exit 42
        IFS= read -r config || exit 43
        case "$config" in
            'url = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test"') config="url = \"$STUB_URL\"" ;;
            'url = "http://127.0.0.1:'*) ;;
            *) exit 44 ;;
        esac
        printf '%s\n' "$config" | "$LOCAL_CURL" "$@" ;;
esac''')
    stub("health", 'echo "  WARN 风险日志 billing"')
    http = HTTPServer(("127.0.0.1", 0), Webhook)
    Thread(target=http.serve_forever, daemon=True).start()
    url = "http://127.0.0.1:" + str(http.server_port)
    for endpoint in ("/500", "/reject"):
        run("alert-check.sh", rc=1, APIDUO_ALERT_WECOM_KEY="test", STUB_URL=url + endpoint)
        assert not state.exists()
    run("alert-check.sh", rc=1, APIDUO_ALERT_WECOM_KEY="test", STUB_URL=url + "/ok")
    before = state.read_text()
    assert "last_state=alert" in before
    stub("health", 'echo OK')
    run("alert-check.sh", rc=1, APIDUO_ALERT_WEBHOOK=url + "/500")
    assert state.read_text() == before
    run("alert-check.sh", rc=1, APIDUO_ALERT_WEBHOOK=url+'/ok\nurl = "other"')
    assert state.read_text() == before
    run("alert-check.sh", APIDUO_ALERT_WEBHOOK=url + "/ok?key=sk-change-me")
    assert not (root/"sql.unsafe").exists()
    assert "last_state=ok" in state.read_text()
    http.shutdown()
    http.server_close()
    stub("health", 'echo "  WARN 风险日志 billing"')
    run("alert-check.sh", rc=1, APIDUO_ALERT_WEBHOOK=url)
    assert "last_state=ok" in state.read_text()
    run("alert-check.sh", rc=1)
    assert "local-only" in (root / "alerts").read_text()
    print("PASS delivery, HTTP 500, errcode, recovery retry, connection failure, local-only")

    stub("flock", "exit 0")
    stub("mysql", r'''
[[ "$MYSQL_PWD" = sk-change-me && "$*" == *"WHERE status = 'building'"* ]] || exit 2
if [ -f "$TRACE.dump" ]; then
    rm "$TRACE.dump"
    echo "${AFTER:-none}"
else
    [ "$BEFORE_FAIL" != 1 ] || exit 1
    echo "${BEFORE:-none}"
fi''')
    stub("mysqldump", r'''
[[ "$MYSQL_PWD" = sk-change-me && "$*" == *"--single-transaction"* && "$DUMP_FAIL" != 1 ]] || exit 2
touch "$TRACE.dump"
if [ -n "$DUMP_BODY" ]; then
    printf '%s\n' "$DUMP_BODY"
elif [ "$COMMENT_ONLY" != 1 ]; then
    echo "CREATE TABLE t (id int);"
    echo "INSERT INTO t VALUES (1);"
fi
printf '%s\n' "${DUMP_END:--- Dump completed on 2026-12-22 04:20:00}"''')
    stub("clickhouse-client", r'''
[[ "$CLICKHOUSE_PASSWORD" = sk-change-me && "$*" == *"--database ${CH_DB:-apiduo_cn_logs}"* ]] || exit 2
case "$*" in
    *"SHOW CREATE"*) echo "CREATE TABLE" ;;
    *"additional_table_filters"*)
        printf '%s\t%s\t%s\t%s\t%s\n' "${SESSION_DB:-${CH_DB:-apiduo_cn_logs}}" "${FILTERS:-[]}" "${RESULT_FILTER:-0}" "${LIMIT:-0}" "${OFFSET:-0}" ;;
    *"FORMAT JSONEachRow"*)
        echo "$*" >> "$TRACE"
        printf '%s' "$ROWS_JSON"
        exit "$CH_EXIT" ;;
    *"sum(quota)"*)
        echo "$*" >> "$TRACE"
        if [ -n "$CHANGE_DUMP" ]; then
            set -- "$BACKUP_ROOT"/*/mysql.sql.gz
            [[ $# == 1 && -f "$1" ]] || exit 45
            if [ "$CHANGE_DUMP" = truncate ]; then
                python3 -c 'import pathlib,sys; p=pathlib.Path(sys.argv[1]); p.write_bytes(p.read_bytes()[:-4])' "$1" || exit 46
            else
                printf 'CREATE TABLE t (id int);\n-- Dump completed\n' | gzip -c > "$1" || exit 47
            fi
        fi
        printf '%b' "$SUMMARY" ;;
    *) exit 42 ;;
esac''')
    stub("docker", r'''
case "$*" in
    *sk-change-me*|*"exec -e "*|*"printenv MYSQL_ROOT_PASSWORD"*|*"printenv CLICKHOUSE_PASSWORD"*) echo unsafe >> "$TRACE.unsafe"; exit 41 ;;
    "exec apiduo-cn-mysql sh -c"*|"exec apiduo-cn-clickhouse sh -c"*)
        shift 2
        export MYSQL_ROOT_PASSWORD=sk-change-me CLICKHOUSE_PASSWORD=sk-change-me
        exec "$@" ;;
    *LOG_WRITER_SPOOL_DIR*) echo /data/log_spool/node ;;
    *LOG_WRITER_ASYNC*) echo "${ASYNC:-true}" ;;
    *LOG_SQL_CLICKHOUSE_TTL_DAYS*) echo 90 ;;
    *"ERROR_LOG_ENABLED"*) echo "${APP_ERROR_LOG_ENABLED:-false}" ;;
    *"printenv LOG_SQL_DSN"*) echo "${APP_DSN-clickhouse://apiduo-cn-clickhouse/apiduo_cn_logs}" ;;
    *engine_full*) printf 'logs\t%s\n%s\n' "${MAIN_TTL:-MergeTree() TTL toDateTime(created_at) + toIntervalDay(90)}" "$EXTRA_TTL" ;;
    *"FROM logs FINAL"*|*"FROM apiduo_cn_logs.logs FINAL"*|*".logs FINAL WHERE created_at"*) echo "${CH_RECENT:-1}" ;;
    *"mysql --connect"*)
        sql_input="$(cat)"
        case "$sql_input" in
            *LogConsumeEnabled*) [ -n "${LOG_CONSUME_OPT:-}" ] && printf '%s\n' "$LOG_CONSUME_OPT" || true ;;
            *audit_outbox*) echo "${COUNTS:-0 0 0 0 0 0 0 0}" ;;
        esac ;;
    *"NetworkSettings.Networks"*) echo '/ch-instance {"net":{"Aliases":["logs-alias"],"IPAddress":"172.20.0.5","GlobalIPv6Address":"2001:db8::5"}}' ;;
    *redis-cli*) echo PONG ;;
    inspect*) echo "${STARTED:-2025-01-01T00:00:00Z}" ;;
    *"logs --since 15m"*) echo "$BEAT" ;;
    logs*) printf '%s\n%s\n' "$STARTUP" "$BEAT" ;;
    ps*|pull*|compose*) exit 0 ;;
    *) exit 42 ;;
esac''')
    syslog = "[SYS] 2026/12/22 - 14:11:35 | "
    gin = "[GIN] 2026/12/22 - 14:11:36 | relay | req | 200 | 1ms | 127.0.0.1 | GET /"
    enabled = syslog + "log writer enabled: dir=/data interval=2s batch=10 queue=100 enqueue_wait=1s replayed=0 "
    verified = syslog + 'log database verified: writer and queries both use "apiduo_cn_logs" \n' + enabled
    trace = Path(env["TRACE"])
    now = dt.datetime.now()
    def stamp(hours):
        return (now - dt.timedelta(hours=hours)).strftime("%Y%m%d-%H%M%S")

    def log_row(kind, quota, request):
        row = dict.fromkeys("id user_id prompt_tokens completion_tokens use_time use_time_ms is_stream channel_id token_id coding_subscription_id coding_seat_id coding_token_id coding_event_kind".split(), 0)
        row.update(dict.fromkeys("content username token_name model_name group ip upstream_request_id other coding_origin_request_id".split(), ""))
        row.update(type=kind, quota=quota, created_at=int(now.timestamp())-60, request_id=request)
        return json.dumps(row)+"\n"

    consume = log_row(2,10,"a")
    refund = log_row(6,5,"b")
    rows = consume + refund
    totals = "2\t1\t10\n6\t1\t5\n"
    counters = "log writer alive: queued=0 pending=0 written=3 replayed=1 failed=0 fallback=0"
    healthy = syslog + counters + " blocked=false "
    blocked = syslog + counters + " blocked=true "
    spoof = gin + counters + " blocked=false"
    # 与 TestSetUpLoggerSinglePhysicalLine 中带 CR/LF 的请求对应的实际日志格式。
    multiline_access = gin + r"entry\r\n" + healthy
    # 真实 JSON 模型名和请求 ID 经业务拒绝出口后，原样交给周期巡检和发布探测。
    probe = subprocess.check_output(["go", "test", "-count=1", "-v", "-run",
                                     "^Test(BusinessLog|GormLogger)SinglePhysicalLine$", "./middleware", "./model"],
                                    cwd=prod.parents[1], text=True)
    business = json.loads(re.search(r"business_log=(.+)", probe).group(1))
    assert business.startswith("[ERR] ") and business.endswith(r"x\r\n" + healthy + "\n")
    assert business.count("\n") == 1 and "\r" not in business
    sql_log = json.loads(re.search(r"gorm_log=(.+)", probe).group(1))
    assert sql_log.startswith("\r\n") and sql_log[2:].count("\n")==1 and "\r" not in sql_log[2:]
    assert r"query\r\n" + healthy.rstrip() + r"\nend" in sql_log
    unresolved = syslog + "Task billing commit unresolved (event=task_delta:1:8 created_at=1797933610)"
    env.update(CH_EXIT="0", STARTUP=verified, BEAT=healthy, ROWS_JSON=rows, SUMMARY=totals)
    preflight = (prod / "preflight.sh").read_text()
    # 只跑周期检查中的目标函数，避免测试依赖宿主机 nginx、证书和 /www。
    prefix = preflight.split('echo "== 1. 容器 =="')[0]
    stub("periodic", prefix + '\ncheck_writer_heartbeat\n(( fail == 0 ))')
    periodic = dict(PREFLIGHT=str(root / "periodic"))
    run("alert-check.sh", rc=1, BEAT="", **periodic)
    assert "last_state=alert" in state.read_text() and "心跳" in (root / "alerts").read_text()
    run("alert-check.sh", rc=1, BEAT=healthy+"\n"+blocked, **periodic)
    assert "last_state=alert" in state.read_text()
    for beat in (syslog+counters, blocked+"\n"+spoof, blocked+"\n"+gin+healthy,
                 blocked+"\n"+multiline_access, blocked+"\n"+business, blocked+"\n"+sql_log, blocked+"\n"+healthy+"trailing", unresolved+"\n"+healthy):
        run("alert-check.sh", rc=1, BEAT=beat, **periodic)
        assert "last_state=alert" in state.read_text()
    run("alert-check.sh", BEAT=blocked+"\n"+healthy, **periodic)
    assert "last_state=ok" in state.read_text()
    for options in ({"ASYNC":"false"}, {"STARTED":dt.datetime.now(dt.timezone.utc).isoformat()}):
        run(root / "periodic", BEAT="", **options)
    for message in ("Cannot persist pending submission", "No writable log gap directory",
                    "Token audit could not be persisted", "audit outbox unavailable",
                    "log writer insert timed out", "log inserter close failed", "fallback connection close failed",
                    "Submission requires reconciliation", "Task submission checkpoint failed", "Task submission balances unconfirmed",
                    "Task billing commit unresolved"):
        assert re.search(preflight.split("writer_risk='")[1].split("'")[0],message.lower())
    print("PASS captured business and DEBUG SQL logs, heartbeat, grace period, alert recovery, persistence risks")
    for name in ("20010101-000000", "pre-old", "archive"):
        (backups / name).mkdir()
        os.utime(backups / name, (1, 1))
    for folder in (main, fallback):
        (folder / "logspool-a.jsonl").write_text("{}\n")
        (folder / "logspool.offset").write_text('{"file":"logspool-a.jsonl","offset":3}')
        (folder / "fallback-corrupt-x.bin.resolved").touch()
    section13 = preflight[preflight.index('echo "== 13.'):preflight.index('echo "== 14.')]
    stub("risk", prefix + section13 + '\n(( fail == 0 ))')
    fatal = syslog.replace("[SYS]", "[FATAL]")
    startup_failures = ("[InitChannelCache failed: unavailable]", "[InitChannelCache 失败: unavailable]",
                        "[failed to start HTTP server: bind]", "[HTTP 服务启动失败: bind]")
    for message in (*startup_failures, "[failed to initialize resources: logs: refusing ClickHouse log TTL change from 90 to 0 days]",
                    "[初始化资源失败: probe ClickHouse log readiness: invalid LOG_SQL_CLICKHOUSE_TTL_DAYS]",
                    "[failed to initialize database: unavailable]", "[初始化数据库失败: unavailable]",
                    "[dial tcp 127.0.0.1:9000: connect: connection refused]", "[failed to connect to database]",
                    "[Error 1045 (28000): Access denied]", "[failed to parse Redis connection string: invalid URL]",
                    "[解析 Redis 连接字符串失败: invalid URL]", "[Redis ping test failed: EOF]", "[Redis 连接测试失败: EOF]",
                    "[failed to parse CHANNEL_UPDATE_FREQUENCY: invalid syntax]", "[解析 CHANNEL_UPDATE_FREQUENCY 失败: invalid syntax]",
                    "[failed to configure trusted proxies: invalid CIDR]", "[设置可信代理失败: invalid CIDR]"):
        output = verified+"\n"+fatal+message
        assert "初始化失败=1" in run(root/"risk", STARTUP=output)
        assert "初始化失败" in run("preflight.sh", "--log-ready", rc=1, STARTUP=output)
        run("alert-check.sh", rc=1, PREFLIGHT=str(root/"risk"), STARTUP=output)
        assert "last_state=alert" in state.read_text()
    unrelated = verified+"\n"+gin+fatal+message+"\n"+syslog+"ordinary "+fatal+message+"\n"+fatal+"[unrelated]"
    for message in startup_failures:
        unrelated += "\n"+gin+fatal+message+"\n[ERR] request | "+fatal+message
    assert "LOG_READY_OK" in run("preflight.sh", "--log-ready", STARTUP=unrelated)
    run("alert-check.sh", PREFLIGHT=str(root/"risk"), STARTUP=unrelated)
    assert "last_state=ok" in state.read_text()
    print("PASS escaped multiline access log, FATAL initialization and TTL alerts, recovery")
    assert "READY:" in run("deploy-apiduo-cn.sh", "test")
    assert "DEGRADED:" in run("deploy-apiduo-cn.sh", "test", rc=2, STARTUP=verified+"\n"+syslog+"Log writer startup failed")
    for message in ("Cannot persist pending submission", "No writable log gap directory",
                    "Task submission checkpoint failed", "Token audit could not be persisted"):
        check = run("preflight.sh", "--log-ready", rc=1, BEAT="", STARTED=dt.datetime.now(dt.timezone.utc).isoformat(),
                    STARTUP=verified+"\n"+syslog+message)
        assert "持久化失败" in check and "LOG_READY_OK" not in check
    for beat in ("", healthy+"\n"+blocked,syslog+counters, blocked+"\n"+spoof, blocked+"\n"+gin+healthy, blocked+"\n"+multiline_access, blocked+"\n"+business, blocked+"\n"+sql_log, syslog+"log writer alive: blocked=false"):
        assert "心跳" in run("preflight.sh","--log-ready",rc=1,BEAT=beat)
    for beat in (healthy+"\n"+unresolved, unresolved+"\n"+healthy):
        assert "Task billing commit unresolved" in run("preflight.sh","--log-ready",rc=1,BEAT=beat)
    assert "DEGRADED:" in run("deploy-apiduo-cn.sh","test",rc=2,STARTUP=verified.replace(syslog,gin))
    assert "LOG_READY_OK" in run("preflight.sh","--log-ready",STARTUP=verified+"\n"+gin+"Log writer startup failed",
                                 BEAT=healthy+"\n"+gin+"Cannot persist pending submission")
    assert "READY:" in run("deploy-apiduo-cn.sh","test",BEAT=blocked+"\n"+healthy)
    for options in (dict(APP_DSN="clickhouse://apiduo-cn-clickhouse/old"), dict(APP_DSN="bad"),
                    dict(STARTUP=enabled), dict(STARTUP=verified.replace("logs","logs_old")),
                    dict(MAIN_TTL="MergeTree() TTL toDateTime(created_at) + INTERVAL 7 DAY"),
                    dict(MAIN_TTL="MergeTree() TTL other"), dict(COUNTS="101 130 0 0 0 0 0 0")):
        assert "DEGRADED:" in run("deploy-apiduo-cn.sh", "test", rc=2, **options)
    assert "READY:" in run("deploy-apiduo-cn.sh","test",CH_DB="new_logs",CH_ALLOWED_HOSTS="127.0.0.1",
                           APP_DSN="clickhouse://127.0.0.1/old?database=new_logs",
                           STARTUP=verified.replace("apiduo_cn_logs","new_logs"))
    notes = run("preflight.sh", "--log-ready", STARTUP=syslog+"log writer reconnect failed\n"+verified,
                EXTRA_TTL="logs_order_backup\tMergeTree() TTL toDateTime(created_at) + toIntervalDay(7)",
                MAIN_TTL="MergeTree()\nTTL   toDateTime(created_at) + INTERVAL 90 DAY DELETE\nSETTINGS foo=1",
                COUNTS="0 0 0 1 60 0 0 1")
    assert "实际 TTL=7" in notes and "mj_pending" in notes and notes.endswith("LOG_READY_OK\n"), notes
    (root / "preflight.sh").unlink()
    stub("preflight.sh","echo 'WARN old check'")
    assert "DEGRADED:" in run("deploy-apiduo-cn.sh","test",rc=2)
    (root / "preflight.sh").unlink()
    (root / "preflight.sh").symlink_to(prod / "preflight.sh")
    (main / "logspool-b.jsonl").write_text("{}\n")
    stub("sleep",r"""echo '{"file":"logspool-b.jsonl","offset":3}' > "$DATA_DIR/log_spool/node/logspool.offset" """)
    assert "READY:" in run("deploy-apiduo-cn.sh", "test")
    assert "logspool-b" in (main / "logspool.offset").read_text()
    (main / "logspool-c.jsonl").write_text("{}\n")
    assert "复查未推进" in run("preflight.sh","--log-ready",rc=1)
    (main / "logspool-c.jsonl").unlink()
    def backup_case(name, success=True, **options):
        dest = root / name
        output = run("backup.sh", rc=0 if success else 1, BACKUP_ROOT=str(dest), **options)
        directory, = dest.glob("20*")
        assert (directory / "mysql.sql.gz").stat().st_size
        assert not (directory / "mysql.sql.gz.tmp").exists()
        if not success:
            assert "FAILED" in output and (directory / "INCOMPLETE").exists()
            assert not (directory / "billing.jsonl.gz").exists()
        else:
            assert not (directory / "INCOMPLETE").exists()
        return output, directory

    for index,dsn in enumerate(("clickhouse://otel:9000/apiduo_cn_logs", "tcp://127.0.0.1/apiduo_cn_logs",
                                "http://logs-alias:8181/apiduo_cn_logs", "mysql://ch-instance/apiduo_cn_logs",
                                "clickhouse:///apiduo_cn_logs", "tcp://ch-instance/?database=x&database=y",
                                "tcp://ch-instance:9000,otel:9000/apiduo_cn_logs")):
        assert "CH_ALLOWED_HOSTS" in run("preflight.sh","--log-ready",rc=1,APP_DSN=dsn)
        output,_ = backup_case(f"bad-host-{index}",False,APP_DSN=dsn)
        assert "CH_ALLOWED_HOSTS" in output
    for index,dsn in enumerate(("clickhouse://ch-instance:9000/apiduo_cn_logs",
                                "http://logs-alias:8123/apiduo_cn_logs",
                                "tcp://172.20.0.5:9440/old?database=apiduo_cn_logs",
                                "https://[2001:0db8:0:0:0:0:0:5]:8443/apiduo%5Fcn_logs",
                                "tcp://extra.local/apiduo_cn_logs")):
        options = dict(APP_DSN=dsn,CH_ALLOWED_HOSTS="explicit.local, extra.local")
        assert "LOG_READY_OK" in run("preflight.sh","--log-ready",**options)
        backup_case(f"good-host-{index}", **options)
    base = "clickhouse://apiduo-cn-clickhouse:9000/apiduo_cn_logs?"
    for i,key in enumerate(("hosts","alt_hosts","%68osts","http_proxy","https_proxy","no_proxy","proxy","ALT_HOSTS")):
        dsn = base+"dial_timeout=5s&"+key+"=otel%3A9000"
        assert "CH_ALLOWED_HOSTS" in run("preflight.sh","--log-ready",rc=1,APP_DSN=dsn)
        output,_ = backup_case(f"redirect-{i}",False,APP_DSN=dsn)
        assert "CH_ALLOWED_HOSTS" in output
    normal = base+"compress=lz4&read_timeout=30s&dial_timeout=5s&secure=false&username=default&password=sk-change-me&database=apiduo_cn_logs"
    assert "LOG_READY_OK" in run("preflight.sh","--log-ready",APP_DSN=normal)
    output,_ = backup_case("options",APP_DSN=normal)
    assert "sk-change-me" not in output
    print("PASS container identity, aliases, IPv4/IPv6, port, database, DSN redirect and proxy guards")

    (main / "token-audit-pending").mkdir()
    (main / "token-audit-pending/check.json").touch()
    (main / "log-gap-submission-a.pending").touch()
    (fallback / "log-gap-task-receipt-b.pending").touch()
    (fallback / "fallback-corrupt-test.bin").touch()
    (fallback / "logspool-b.jsonl").write_text("{}\n")
    checks = run("preflight.sh", "--log-ready", rc=1, COUNTS="0 0 0 1 700 2 800 1")
    for key in ("任务日志 outbox 到期=0 pending=0", "mj_pending 业务", "审计 outbox pending=2",
                "长期 building", "fallback spool 积压 1 行", "记录隔离 1", "Token 审计待核对 1"):
        assert key in checks, checks
    assert checks.count("资金缺口 1") == 2
    print("PASS ready, degraded, backup TTL, both spools, outboxes, building")
    trace.write_text("")
    success = run("backup.sh", BEFORE="2021-01", AFTER="2023-10")
    assert "since_source=building_before" in success
    assert not (backups / "20010101-000000").exists()
    assert (backups / "pre-old").exists() and (backups / "archive").exists()
    snap, = backups.glob("20*")
    zone = dt.timezone(dt.timedelta(hours=8))
    since = int(dt.datetime(2021,1,1,tzinfo=zone).timestamp())
    summary = (snap / "billing-summary.txt").read_text()
    assert f"since={since}" in summary and "since_source=building_before" in summary and summary.endswith(totals)
    sql = trace.read_text()
    assert sql.count(f"FINAL WHERE created_at >= {since} AND type IN (2,6)")==2
    assert sql.count("limit=0, offset=0, use_query_cache=0")==2
    assert "FORMAT JSONEachRow" in sql and (snap / ".format-v3").exists()
    assert gzip.decompress((snap/"billing.jsonl.gz").read_bytes()).decode()==rows
    with tarfile.open(snap / "spool-evidence.tar.gz") as tar:
        for name in ("main/logspool.offset", "fallback/logspool.offset", "fallback/logspool-b.jsonl",
                     "main/log-gap-submission-a.pending", "fallback/log-gap-task-receipt-b.pending",
                     "main/token-audit-pending/check.json", "fallback/fallback-corrupt-x.bin.resolved"):
            assert name in tar.getnames(), tar.getnames()

    for i,options in enumerate((dict(APP_DSN="clickhouse://ch-instance/old"),dict(APP_DSN=""),
                                dict(SESSION_DB="other"),dict(FILTERS='["logs"]'),dict(RESULT_FILTER="1"),
                                dict(LIMIT="1"),dict(OFFSET="2"),dict(CH_EXIT="1"),dict(ROWS_JSON=""),
                                dict(SUMMARY=""), dict(SUMMARY="bad"),dict(ROWS_JSON="data\n"),
                                dict(ROWS_JSON=consume),dict(ROWS_JSON=rows.rstrip()),
                                dict(ROWS_JSON=consume+log_row(6,4,"b")),
                                dict(ROWS_JSON=log_row(2,"10","a")+refund),
                                dict(ROWS_JSON=rows.replace('"user_id": 0','"user_id": 2147483648')),
                                dict(ROWS_JSON=rows.replace('"id": 0','"id": 0, "id": 0')),
                                dict(ROWS_JSON=rows.replace('"id": 0','"id": 0, "extra": 7')),
                                dict(ROWS_JSON=rows.replace('"id": 0, ','')),
                                dict(ROWS_JSON=rows+log_row(5,0,"error")),
                                dict(SUMMARY="2\t2\t13\n6\t1\t5\n"))):
        backup_case(f"bad-data-{i}",False,**options)
    print("PASS filters, missing rows, wrong quota, types, truncation, invalid JSON, late summary")

    output, after_snap = backup_case("after", BEFORE="2022-10", AFTER="2020-03")
    earliest = int(dt.datetime(2020,3,1,tzinfo=zone).timestamp())
    assert f"since={earliest} since_source=building_after" in output
    assert f"since={earliest}" in (after_snap / "billing-summary.txt").read_text()
    backup_case("bad-period",False,AFTER="2024-13")
    previous = (dt.datetime.now(zone).replace(day=1)-dt.timedelta(days=1)).replace(day=1,hour=0,minute=0,second=0,microsecond=0)
    output,_ = backup_case("previous")
    assert f"since={int(previous.timestamp())} since_source=previous_month" in output
    assert f"created_at >= {int(previous.timestamp())}" in trace.read_text()
    for i,value in enumerate(("1234", "-1", "10.5", "abc", "1700000000000", str(int(now.timestamp())+86400))):
        output,_ = backup_case(f"bad-since-{i}",False,LOG_BACKUP_SINCE=value)
        assert "LOG_BACKUP_SINCE 非法" in output
    output,override = backup_case("override",LOG_BACKUP_SINCE="946684800")
    assert "since=946684800 since_source=LOG_BACKUP_SINCE" in output and "created_at >= 946684800 " in trace.read_text()
    assert "since_source=LOG_BACKUP_SINCE" in (override / "billing-summary.txt").read_text()
    output, earlier = backup_case("earlier", BEFORE="2009-01", LOG_BACKUP_SINCE="1577836800")
    for text in (output, (earlier/"billing-summary.txt").read_text()):
        assert "since_source=building_before configured_since=1577836800" in text
    output,partial = backup_case("before-unavailable",False,BEFORE_FAIL="1",TRACE=str(root/"before.sql"))
    assert "dump 前账期查询失败" in output
    dump = gzip.decompress((partial/"mysql.sql.gz").read_bytes())
    assert dump.startswith(b"CREATE TABLE ") and dump.splitlines()[-1].startswith(b"-- Dump completed")
    for days in ("0", "invalid"):
        directory = root/f"keep-{days}"
        old = directory/"20010101-000000"
        old.mkdir(parents=True)
        output = run("backup.sh", rc=1, BACKUP_ROOT=str(directory), KEEP_DAYS=days)
        assert "invalid KEEP_DAYS" in output and "缺少 SQL 正文" not in output
        saved, = directory.glob("*/mysql.sql.gz")
        assert gzip.decompress(saved.read_bytes()) == dump and old.is_dir()
    print("PASS invalid KEEP_DAYS stops rotation and preserves the verified MySQL dump")
    for mode,reason in (("truncate","MySQL 包复核解压失败"),("replace","MySQL dump size changed")):
        output,changed = backup_case("changed-"+mode,False,CHANGE_DUMP=mode)
        assert reason in output and not (changed/".format-v3").exists()
    # 模拟最终复读 MySQL 时改动已完成的文件，不能把新长度写成清单基准。
    env["REAL_GZIP"] = shutil.which("gzip")
    stub("gzip", r"""
if [[ -n "$CHANGE_FILE" && "$1" = -dc && "$2" = */mysql.sql.gz ]]; then
    printf x >> "${2%/*}/$CHANGE_FILE" || exit 48
fi
exec "$REAL_GZIP" "$@"
""")
    for name in ("spool-evidence.tar.gz","clickhouse-logs.sql","clickhouse-audit_logs.sql","billing.jsonl.gz","billing-summary.txt"):
        output,changed = backup_case("changed-"+name,False,CHANGE_FILE=name)
        assert "spool or ClickHouse backup size changed" in output and not (changed/".format-v3").exists()
    comment_root = root/"comment-only"
    run("backup.sh",rc=1,BACKUP_ROOT=str(comment_root),COMMENT_ONLY="1",TRACE=str(root/"comment.sql"))
    assert not list(comment_root.glob("*/mysql.sql.gz"))
    invalid_bodies = (
        "-- header\n/* only comments\nCREATE TABLE t (id int);\n*/", "/* a */ /* b\nINSERT INTO t VALUES (1);\n*/",
        "CREATE TABLE \t", "INSERT INTO  ;", "DROP TABLE  ", "# CREATE TABLE t (id int);",
        "SET @x='/* */ CREATE TABLE t (id int);';", 'SET @x="/* */ INSERT INTO t VALUES (1);";',
        "SET @x=1; -- /* */ INSERT INTO t VALUES (1);", "SET @x=1; # /* */ DROP TABLE t;",
        "SET @x='ab''cd\nCREATE TABLE t (id int);\n';", "SET @x='abc\\'\nINSERT INTO t VALUES (1);\n';",
        "SELECT `ab``cd\nDROP TABLE t;\n`;", 'SET @x="a""b\nDROP TABLE t;\n";',
        "CREATE TABLE t (id int);\n/* unfinished", "DROP TABLE t;\nSET @x='unfinished",
        'CREATE TABLE t (id int);\nSET @x="unfinished', "INSERT INTO t VALUES (1);\nSELECT `unfinished",
    )
    for i,body in enumerate(invalid_bodies):
        dest = root/f"no-sql-{i}"
        output = run("backup.sh",rc=1,BACKUP_ROOT=str(dest),DUMP_BODY=body,TRACE=str(root/f"no-sql-{i}.sql"))
        assert "缺少 SQL 正文" in output and not list(dest.glob("*/mysql.sql.gz"))
    valid_bodies = (
        "/* header */ CREATE TABLE `t` (id int);", "INSERT INTO t VALUES (1);\r", "DROP TABLE IF EXISTS `t`;",
        "SET @x='/*';\nCREATE TABLE t (id int);", 'SET @x="/*";\nDROP TABLE t;',
        "SET @x=1; # /*\nCREATE TABLE t (id int);", "SET @x=1; -- /*\nDROP TABLE t;",
        "INSERT INTO\n`t` VALUES ('a''b /*', 'escaped\\' */');", "INSERT INTO t\nVALUES (1);",
        "CREATE TABLE `a``b` (id int);\nINSERT INTO `a``b` VALUES ('/*'); -- /*",
    )
    for i,body in enumerate(valid_bodies):
        output,_ = backup_case(f"valid-sql-{i}",DUMP_BODY=body)
        inserts = sum(line.startswith("INSERT INTO ") for line in body.splitlines())
        assert f"mysql_insert_stmts={inserts}" in output
    print("PASS SQL body and footer outside quotes and comments, gzip recheck and all file lengths before publication")
    fake = "INSERT INTO t VALUES ('Dump completed');"
    failed = root/"fake-end"
    run("backup.sh",rc=1,BACKUP_ROOT=str(failed),DUMP_END=fake,TRACE=str(root/"fake.sql"))
    assert not list(failed.glob("*/mysql.sql.gz"))
    assert not (root/"sql.unsafe").exists()
    print("PASS building before/after dump, previous month, override, credentials inside containers")

    stub("freshness", prefix + '\ncheck_backup\n(( fail == 0 ))')
    def freshness(directory, rc=0):
        return run(root / "freshness", rc=rc, BACKUP_ROOT=str(directory))

    native_summary = re.sub(r" configured_since=\S+", "", summary)
    def copy_native(directory, with_summary):
        shutil.copytree(snap,directory)
        (directory / ".format-v3").unlink()
        (directory / "billing.jsonl.gz").rename(directory / "billing.native.gz")
        if with_summary:
            (directory / "billing-summary.txt").write_text(native_summary)
        else:
            (directory / "billing-summary.txt").unlink()

    transition = root / "transition"
    old = transition / stamp(6)
    old.mkdir(parents=True)
    (old / "mysql.sql.gz").write_bytes(b"mysql")
    for name in ("data.tar.gz", "clickhouse-schema.sql"):
        (old / name).write_bytes(b"old")
        assert "旧格式备份" in freshness(transition)
        (old / name).unlink()
    copy_native(transition / stamp(5), False)
    assert "旧格式备份" in freshness(transition)
    current = transition / stamp(4)
    copy_native(current, True)
    assert "最近完整备份" in freshness(transition)
    missing = transition / stamp(3)
    copy_native(missing, False)
    freshness(transition,1)
    shutil.rmtree(missing)
    (current / "billing-summary.txt").write_bytes(b"")
    freshness(transition,1)
    (current / "billing-summary.txt").write_text(native_summary)
    (current / "billing.native.gz").unlink()
    freshness(transition,1)

    sizes = json.loads((snap/".format-v3").read_bytes())
    assert sizes["data.tar.gz"] == (snap/"data.tar.gz").stat().st_size > 0
    freshness(backups)
    six = root/"six"/stamp(1)
    shutil.copytree(snap,six)
    sizes.pop("data.tar.gz")
    (six/".format-v3").write_text(json.dumps(sizes))
    (six/"data.tar.gz").unlink()
    assert "最近完整备份" in freshness(six.parent)
    _, no_data = backup_case("no-data",DATA_DIR=str(root/"absent"),SPOOL_DIR=str(main))
    assert "data.tar.gz" not in json.loads((no_data/".format-v3").read_bytes())
    freshness(no_data.parent)

    only = root/"only-current"
    sole = only/stamp(1)
    shutil.copytree(snap,sole)
    freshness(only)
    (sole/"billing-summary.txt").unlink()
    freshness(only,1)
    (sole/"billing.jsonl.gz").rename(sole/"billing.native.gz")
    # 即使余下文件看似上一代五文件，独立格式标识也不能降级。
    freshness(only,1)
    progress = root/"progress"
    active = progress/stamp(0)
    active.mkdir(parents=True)
    (active / "INCOMPLETE").touch()
    assert "无可用" in freshness(progress,1)
    prior = progress/stamp(6)
    shutil.copytree(snap,prior)
    assert "进行中" in freshness(progress)
    active.rename(progress/stamp(3))
    assert "2 小时" in freshness(progress,1)
    shutil.rmtree(progress/stamp(3))
    prior.rename(progress/stamp(27))
    assert "26h" in freshness(progress,1)
    print("PASS all backup formats, lost summary, active grace, no recovery point, stale backup")

    # 仅从目录名计算保留期，目录和标识 mtime 都是刚创建的时间。
    head_root = root/"old-head"
    head = head_root/stamp(24*60)
    head.mkdir(parents=True)
    for name in ("mysql.sql.gz","data.tar.gz"):
        (head/name).write_bytes(b"head")
    run("backup.sh",rc=1,BACKUP_ROOT=str(head_root),DUMP_FAIL="1")
    assert head.exists()

    empty_root = root/"empty-summary"
    good = empty_root/stamp(24*50)
    empty = empty_root/stamp(24*45)
    copy_native(good,False)
    copy_native(empty,True)
    (empty/"billing-summary.txt").write_bytes(b"")
    run("backup.sh",rc=1,BACKUP_ROOT=str(empty_root),DUMP_FAIL="1")
    # 本轮失败时不再清理任何冷备，损坏摘要也保留现场。
    assert good.exists() and empty.exists()
    empty_failure, = empty_root.glob("*/INCOMPLETE")
    empty_failure.parent.rename(empty_root/stamp(24))
    run("backup.sh",BACKUP_ROOT=str(empty_root))
    assert good.exists()

    _, yesterday = backup_case("failed",False,CH_EXIT="1")
    yesterday = yesterday.rename(yesterday.parent/stamp(24))
    invalid = yesterday.parent/stamp(12)
    invalid.mkdir()
    (invalid/"INCOMPLETE").touch()
    (invalid/"mysql.sql.gz").write_bytes(gzip.compress(b"partial\n"))
    forged = yesterday.parent/stamp(10)
    forged.mkdir()
    (forged/"INCOMPLETE").touch()
    (forged/"mysql.sql.gz").write_bytes(gzip.compress((fake+"\n").encode()))
    truncated = yesterday.parent/stamp(8)
    truncated.mkdir()
    (truncated/"INCOMPLETE").touch()
    (truncated/"mysql.sql.gz").write_bytes(gzip.compress(b"-- Dump completed\n")[:-4])
    comment = yesterday.parent/stamp(6)
    comment.mkdir()
    (comment/"INCOMPLETE").touch()
    (comment/"mysql.sql.gz").write_bytes(gzip.compress(b"-- header\n-- Dump completed\n"))
    for i,body in enumerate(invalid_bodies):
        bad_sql = yesterday.parent/stamp(5-i*0.1)
        bad_sql.mkdir()
        (bad_sql/"INCOMPLETE").touch()
        (bad_sql/"mysql.sql.gz").write_bytes(gzip.compress((body+"\n-- Dump completed\n").encode()))
    run("backup.sh",rc=1,BACKUP_ROOT=str(yesterday.parent),DUMP_FAIL="1")
    assert not comment.exists()
    assert (yesterday/"mysql.sql.gz").is_file() and not invalid.exists()
    assert not forged.exists() and not truncated.exists()
    assert len(list(yesterday.parent.glob("*/INCOMPLETE")))==2

    # 非空但已截断的快照不得在失败或成功轮换时挤掉最后一份完好的旧备份。
    damaged = root/"damaged"
    fallback_point = damaged/stamp(400)
    expired = damaged/stamp(500)
    for path in (fallback_point, expired):
        shutil.copytree(snap,path)
    for i,filename in enumerate(("mysql.sql.gz","spool-evidence.tar.gz","billing.jsonl.gz","billing-summary.txt")):
        folder = damaged/stamp(i+1)
        shutil.copytree(snap,folder)
        damaged_file = folder/filename
        damaged_file.write_bytes(b"# header only\n" if filename.endswith(".txt") else damaged_file.read_bytes()[:-4])
    freshness(damaged,1)
    # 每次新增的目录都是最新一份，逐个验证巡检拒绝，最后一起验证轮换保护。
    for i,(filename,damage,extra) in enumerate((
        ("data.tar.gz","remove",None), ("data.tar.gz","empty",None), ("data.tar.gz","short",None),
        (".format-v3","remove",None), (".format-v3","empty",None),
        (".format-v3","remove","billing.jsonl.gz"), (".format-v3","empty","billing.jsonl.gz"),
        (".format-v3","remove","spool-evidence.tar.gz"), (".format-v3","invalid","billing.jsonl.gz"),
        (".format-v3","remove","as-native"),
    )):
        folder = damaged/stamp(0.95-i*0.08)
        shutil.copytree(snap,folder)
        path = folder/filename
        if damage=="remove":
            path.unlink()
        elif damage=="short":
            path.write_bytes(path.read_bytes()[:-4])
        else:
            path.write_bytes(b"" if damage=="empty" else b"{bad")
        if extra=="as-native":
            (folder/"billing.jsonl.gz").rename(folder/"billing.native.gz")
        elif extra:
            (folder/extra).write_bytes((folder/extra).read_bytes()[:-4])
        freshness(damaged,1)
    for i,key in enumerate(("data.tar.gz",r"dat\u0061.tar.gz")):
        folder = damaged/stamp(0.15-i*0.05)
        shutil.copytree(snap,folder)
        data, marker = folder/"data.tar.gz", folder/".format-v3"
        data.write_bytes(data.read_bytes()[:-4])
        marker.write_text(marker.read_text()[:-1] + ', "' + key + '": ' + str(data.stat().st_size) + '}')
        assert json.loads(marker.read_bytes())["data.tar.gz"] == data.stat().st_size
        freshness(damaged,1)
    run("backup.sh",rc=1,BACKUP_ROOT=str(damaged),DUMP_FAIL="1")
    assert fallback_point.exists() and expired.exists()
    failure, = damaged.glob("*/INCOMPLETE")
    failure.parent.rename(damaged/stamp(8))
    run("backup.sh",BACKUP_ROOT=str(damaged))
    assert fallback_point.exists() and not expired.exists()
    assert "最近完整备份" in freshness(damaged)
    print("PASS data archive and manifest rejection, previous six-entry manifest, cold restore point retained")

    # 两份均过期时保留最近的两个有效恢复点，时间异常目录不参与排序、清理。
    clock = root/"clock"
    prior_good = clock/stamp(400)
    stale = clock/stamp(500)
    future = clock/stamp(-72)
    invalid_time = clock/"20010101-235960"
    for path in (stale,prior_good,future,invalid_time):
        shutil.copytree(snap,path)
    late = clock/stamp(28)
    late.mkdir()
    (late/"INCOMPLETE").touch()
    check = freshness(clock,1)
    assert future.name in check and invalid_time.name in check and "2 小时" in check and "26h" in check
    run("backup.sh",BACKUP_ROOT=str(clock))
    assert future.exists() and invalid_time.exists() and prior_good.exists() and not stale.exists()
    check = freshness(clock)
    assert "时间异常" in check and "最近完整备份" in check
    print("PASS failure leaves cold backups intact, two recovery points, corrupt files and abnormal timestamps")

    older = backups / stamp(24*60)
    snap.rename(older)
    legacy = backups / stamp(24*50)
    shutil.copytree(older,legacy)
    (legacy/".format-v3").unlink()
    (legacy/"billing.jsonl.gz").rename(legacy/"billing.native.gz")
    (legacy/"billing-summary.txt").unlink()
    prior = backups / stamp(24*40)
    prior.mkdir()
    (prior / "INCOMPLETE").touch()
    run("backup.sh",rc=1,CH_EXIT="1")
    assert older.is_dir() and legacy.is_dir() and not prior.exists()
    assert (backups / "pre-old").exists() and (backups / "archive").exists()
    print("PASS rotation protects HEAD, verified failed dump, latest failure and manual archives")

    # Section 7 low-peak WARN false-positive guards:
    # Only /v1 requests that MUST write ClickHouse logs count against "0 logs in last 1h".
    preflight_text = (prod / "preflight.sh").read_text()
    sec7 = preflight_text[preflight_text.index('echo "== 7. 点击日志链路 =="'):preflight_text.index('echo "== 8. 配置漂移提醒 =="')]
    # Stub check_writer_heartbeat to avoid coupling section 7 tests to startup/heartbeat checks.
    sec7_test = sec7.replace('[ -z "$actual_db" ] || check_writer_heartbeat', ':')
    sec7_script = root / "sec7.sh"
    sec7_script.write_text('''#!/bin/bash
ok=0; warn=0; fail=0
pass() { printf '  OK   %s\n' "$*"; ok=$((ok+1)); }
note() { printf '  WARN %s\n' "$*"; warn=$((warn+1)); }
bad()  { printf '  FAIL %s\n' "$*"; fail=$((fail+1)); }
CH=apiduo-cn-clickhouse
APP=apiduo-cn
CH_DB="${CH_DB:-apiduo_cn_logs}"
spool_empty=1
check_spools() { :; }
coding_plan_sql() {
    docker exec -i apiduo-cn-mysql sh -c 'mysql --connect-timeout=5 -uroot -BN db'
}
''' + sec7_test + '\n')
    sec7_script.chmod(0o700)

    logs_dir = root / "wwwlogs"
    logs_dir.mkdir(exist_ok=True)
    log1, log2, log3 = logs_dir / "apiduo.cn.log", logs_dir / "tokenplan.apiduo.cn.log", logs_dir / "workbuddy.apiduo.cn.log"
    for f in (log1, log2, log3):
        f.write_text("")

    now_dt = dt.datetime.now().astimezone()
    def nginx_line(path, status, minutes=5, method="POST", query=""):
        ts = (now_dt - dt.timedelta(minutes=minutes)).strftime("%d/%b/%Y:%H:%M:%S +0800")
        return f'1.2.3.4 - - [{ts}] "{method} {path}{query} HTTP/1.1" {status} 200 "-" "ua" rt=0.01\n'

    def run_sec7(body1="", body2="", body3="", ch_recent=0, consume_opt="", err_log="false", logs_override=None, rc=0):
        log1.write_text(body1)
        log2.write_text(body2)
        log3.write_text(body3)
        opts = dict(CH_RECENT=str(ch_recent), LOG_CONSUME_OPT=consume_opt, APP_ERROR_LOG_ENABLED=err_log,
                    RELAY_ACCESS_LOGS=f"{log1} {log2} {log3}")
        if logs_override is not None:
            opts["RELAY_ACCESS_LOGS"] = logs_override
        return run(sec7_script, rc=rc, **opts)

    # Case A: only 401/403/404/429 scanning traffic on /v1/* -> must be PASS low-peak, NOT WARN
    noise = (
        nginx_line("/v1/messages", 401)
        + nginx_line("/v1/chat/completions", 401)
        + nginx_line("/v1/chat/completions", 403)
        + nginx_line("/v1/chat/completions", 404)
        + nginx_line("/v1/chat/completions", 429)
        + nginx_line("/v1/.env", 200)  # non-billing path probe
        + nginx_line("/v1/images/variations", 200)  # 501 / unimplemented path
        + nginx_line("/v1/images/variations", 501)
        + nginx_line("/v1/files", 200)  # file upload 200 charges wallet only, no CH consume log
        + nginx_line("/v1/chat/completions", 200, minutes=90)  # older than 1h window
        + nginx_line("/v1/chat/completions", 200, method="GET")  # non-POST
    )
    out = run_sec7(body1=noise, body2=noise, ch_recent=0)
    assert "WARN" not in out and "FAIL" not in out and "低峰：无应落日志的 /v1 请求" in out, out

    # Case B: 503 model_not_found / Gate 503 (distribution/gate rejection, no CH error log) -> must not count
    out = run_sec7(body1=nginx_line("/v1/chat/completions", 503) + nginx_line("/v1/messages", 503), ch_recent=0)
    assert "WARN" not in out and "FAIL" not in out and "低峰" in out, out

    # Case C: genuine billing 200 on apiduo.cn.log with CH=0 -> MUST WARN (link broken)
    out = run_sec7(body1=nginx_line("/v1/chat/completions", 200) + noise, ch_recent=0)
    assert "WARN" in out and "日志写入链路可能断了" in out and "1 条应落日志" in out, out

    # Case C2: same genuine 200 but CH has recent logs -> PASS (link healthy)
    out = run_sec7(body1=nginx_line("/v1/chat/completions", 200), ch_recent=5)
    assert "OK" in out and "近 1 小时写入 5 条日志" in out and "WARN" not in out and "FAIL" not in out, out

    # Case D: workbuddy.apiduo.cn.log (previously ignored vhost!) with 200 and CH=0 -> MUST WARN
    out = run_sec7(body3=nginx_line("/v1/chat/completions", 200) + noise, ch_recent=0)
    assert "WARN" in out and "1 条应落日志" in out, out

    # Case E: Gemini POST /v1/models/<model>:generateContent (with & without query key) -> MUST count; GET /v1/models must NOT
    gemini = (
        nginx_line("/v1/models", 200, method="GET")
        + nginx_line("/v1/models/gemini-4-neon:generateContent", 200)
        + nginx_line("/v1/models", 200, query="?key=abc", method="POST")  # POST /v1/models (non-model route) is not Gemini model path
        + nginx_line("/v1/models/gemini-4-neon:streamGenerateContent", 200, query="?alt=sse")
    )
    out = run_sec7(body2=gemini, ch_recent=0)
    assert "WARN" in out and "2 条应落日志" in out, out

    # Case F: ERROR_LOG_ENABLED=false excludes 500/502/504 from counting, true includes them
    err_5xx = nginx_line("/v1/chat/completions", 502) + nginx_line("/v1/images/generations", 504) + nginx_line("/v1/embeddings", 500)
    out = run_sec7(body1=err_5xx, ch_recent=0, err_log="false")
    assert "WARN" not in out and "低峰" in out, out
    out = run_sec7(body1=err_5xx, ch_recent=0, err_log="true")
    assert "WARN" in out and "3 条应落日志" in out, out

    # Case G: LogConsumeEnabled=false excludes 200s from counting
    out = run_sec7(body1=nginx_line("/v1/chat/completions", 200), ch_recent=0, consume_opt="false")
    assert "WARN" not in out and "低峰" in out, out

    # Case H: RELAY_ACCESS_LOGS override & missing log files fallback behavior
    custom = logs_dir / "custom.log"
    custom.write_text(nginx_line("/v1/chat/completions", 200))
    out = run_sec7(ch_recent=0, logs_override=str(custom))
    assert "WARN" in out and "1 条应落日志" in out, out
    out = run_sec7(ch_recent=0, logs_override=str(logs_dir / "nonexistent.log"))
    assert "WARN" in out and "未找到/无法读取 nginx 访问日志" in out, out

    print("PASS section 7 low-peak relay filter (401/403/404/429/503/501 excluded, 200 & upstream 5xx & workbuddy & Gemini counted)")

    # alert-check.sh must page on section-7 broken-chain WARN, and stay quiet on low-peak PASS.
    stub("preflight", r"""echo '== 7. 点击日志链路 =='; printf '%s\n' "$PF_OUT"; echo '结果: OK=40 WARN=1 FAIL=0'; exit 0""")
    if not state.exists():
        state.write_text("last_state=ok\n")
    # Use isolated alert state for section 7 tests
    pf_state = root / "pf-alert-state"
    pf_log = root / "pf-alert.log"
    pf_webhook_srv = HTTPServer(("127.0.0.1", 0), Webhook)
    Thread(target=pf_webhook_srv.serve_forever, daemon=True).start()
    pf_url = f"http://127.0.0.1:{pf_webhook_srv.server_port}/ok"

    run("alert-check.sh", rc=1, PREFLIGHT=str(root / "preflight"), STATE=str(pf_state), LOG=str(pf_log),
        APIDUO_ALERT_WEBHOOK=pf_url, APIDUO_ALERT_WECOM_KEY="",
        PF_OUT="  WARN 近 1 小时 0 条日志，但 nginx 有 2 条应落日志的计费/上游错误请求（200 或上游 5xx）—— 日志写入链路可能断了")
    assert pf_state.exists() and "last_state=alert" in pf_state.read_text(), (pf_state.exists(), pf_log.read_text() if pf_log.exists() else "")

    pf_state.unlink()
    run("alert-check.sh", PREFLIGHT=str(root / "preflight"), STATE=str(pf_state), LOG=str(pf_log),
        APIDUO_ALERT_WEBHOOK=pf_url, APIDUO_ALERT_WECOM_KEY="",
        PF_OUT="  OK   近 1 小时 0 条日志（低峰：无应落日志的 /v1 请求、spool 无积压）")
    assert (not pf_state.exists()) or "last_state=alert" not in pf_state.read_text(), pf_log.read_text()

    pf_webhook_srv.shutdown()
    pf_webhook_srv.server_close()
    print("PASS alert-check.sh alerts on section-7 broken log chain and ignores low-peak PASS")
