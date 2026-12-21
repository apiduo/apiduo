#!/usr/bin/env bash
# apiduo.cn 上线前自检 —— 在 ai-prod 上执行，只读不写。
#
# 每条判据都对应一次真实踩过的坑，不是泛泛的「检查一下服务」。
# 用法：bash preflight.sh        （期望输出全 OK；WARN 需人工判断，FAIL 必须处理）
set -uo pipefail

APP=apiduo-cn
MYSQL=apiduo-cn-mysql
CH=apiduo-cn-clickhouse
REDIS=apiduo-cn-redis
PORT=39047
BACKUP_ROOT=/www/backup/apiduo-cn
SPOOL_DIR=/www/data/apiduo-cn/data/log_spool/apiduo-cn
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
# 只认 backup-cn.sh 的时间戳目录（YYYYMMDD-HHMMSS）。手工建的 pre-* 备份目录
# 没有 mysql.sql.gz，若混进 sort，字符串序会排在时间戳目录之后，被当成「最新
# 备份」而误报 mysql.sql.gz 缺失（2026-12-18 连续两次）。
latest="$(ls -d "$BACKUP_ROOT"/*/ 2>/dev/null | grep -E '/[0-9]{8}-[0-9]{6}/$' | sort | tail -1)"
if [ -z "$latest" ]; then
    bad "从未备份过"
else
    age_h=$(( ( $(date +%s) - $(stat -c %Y "$latest") ) / 3600 ))
    if [ "$age_h" -le 26 ]; then pass "最近备份 ${age_h}h 前: $latest"
    else bad "最近备份 ${age_h}h 前，超过 26h —— 检查 cron 与 /var/log/apiduo-cn-backup.log"; fi
    [ -s "$latest/mysql.sql.gz" ] || bad "mysql.sql.gz 缺失或为空"
fi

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
recent="$(docker exec "$CH" clickhouse-client -q \
    "SELECT count() FROM apiduo_cn_logs.logs FINAL WHERE created_at > toUnixTimestamp(now()) - 3600" 2>/dev/null)"
# 近 1 小时 0 行不一定是故障：低峰没转发时本来就 0 行。区分「真低峰」与「链路断」
# 要看两件事 —— spool 是否有积压（writer 写不进去会落盘）、nginx 是否有计费 /v1
# 转发（有转发却没落库才说明日志链路坏了）。
spool_info="$(python3 - "$SPOOL_DIR" <<'PY' 2>/dev/null
import json, os, sys, time

directory = sys.argv[1]
marker = {}
try:
    with open(os.path.join(directory, "logspool.offset")) as handle:
        marker = json.load(handle)
except Exception:
    marker = {}
rows = 0
size = 0
oldest = 0
now = time.time()
for name in sorted(os.listdir(directory)):
    if not (name.startswith("logspool-") and name.endswith(".jsonl")):
        continue
    if marker.get("file") and name < marker["file"]:
        continue
    start = int(marker.get("offset") or 0) if name == marker.get("file") else 0
    with open(os.path.join(directory, name), "rb") as handle:
        stat = os.fstat(handle.fileno())
        if stat.st_size <= start:
            continue
        handle.seek(start)
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            rows += chunk.count(b"\n")
            size += len(chunk)
        oldest = max(oldest, now - stat.st_mtime)
print(f"{rows}:{size}:{int(oldest // 60)}")
PY
)" || spool_info=""
relay_info="$(python3 - <<'PY' 2>/dev/null
import datetime, re

now = datetime.datetime.now()
total = 0
seen = False
for path in ("/www/wwwlogs/apiduo.cn.log", "/www/wwwlogs/tokenplan.apiduo.cn.log"):
    try:
        handle = open(path, errors="ignore")
    except OSError:
        continue
    seen = True
    with handle:
        for line in handle:
            # nginx 请求行是 `"POST /v1/chat/completions HTTP/1.1"`：路径后面还有
            # HTTP 版本，正则原本要求路径后紧跟双引号导致所有真实转发行都匹配不上。
            m = re.search(r'\[(\d+/\w+/\d+:\d+:\d+:\d+) \+0800\] "POST (/v1/\S*)(?:\?\S*)? HTTP/[\d.]+"', line)
            if not m or m.group(2).startswith("/v1/models"):
                continue
            try:
                ts = datetime.datetime.strptime(m.group(1), "%d/%b/%Y:%H:%M:%S")
            except ValueError:
                continue
            if (now - ts).total_seconds() <= 3600:
                total += 1
print(f"found:{total}" if seen else "missing")
PY
)"
spool_empty=0
if [[ "$spool_info" =~ ^([0-9]+):([0-9]+):([0-9]+)$ ]]; then
    spool_rows="${BASH_REMATCH[1]}"
    spool_bytes="${BASH_REMATCH[2]}"
    spool_minutes="${BASH_REMATCH[3]}"
    if [ "$spool_bytes" -gt 0 ]; then
        note "spool 积压 ${spool_rows} 行（$(((spool_bytes + 1023) / 1024)) KB，最老约 ${spool_minutes} 分钟未确认），检查日志写入器和待重放文件"
    else
        spool_empty=1
    fi
else
    note "无法统计待重放 spool，核对目录和 marker"
fi
if ! [[ "$recent" =~ ^[0-9]+$ ]]; then
    bad "无法查询 apiduo_cn_logs.logs"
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
                    note "近 1 小时 0 条日志，但 nginx 有 ${relay} 条计费 /v1 转发 —— 日志写入链路可能断了"
                else
                    pass "近 1 小时 0 条日志（低峰：无计费 /v1 转发、spool 无积压）"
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
ttl="$(docker exec "$CH" clickhouse-client -q \
    "SELECT engine_full FROM system.tables WHERE database='apiduo_cn_logs' AND name='logs'" 2>/dev/null \
    | grep -oE 'toIntervalDay\([0-9]+\)' | head -1)"
ttl_days="$(printf '%s' "$ttl" | grep -oE '[0-9]+' || true)"
if [ -n "$ttl_days" ] && [ "$ttl_days" -ge 90 ]; then
    pass "日志保留 ${ttl_days} 天"
elif [ -n "$ttl_days" ]; then
    note "日志保留仅 ${ttl_days} 天（$ttl）—— 事后追溯窗口过短"
else
    note "读不到 logs 的按天 TTL（engine_full 里没有 toIntervalDay）"
fi

echo "== 10. Coding Plan 遗留补偿 =="
coding_plan_sql() {
    docker exec -i "$MYSQL" sh -c '
        [ -n "$MYSQL_ROOT_PASSWORD" ] && [ -n "$MYSQL_DATABASE" ] || exit 1
        export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"
        exec mysql --connect-timeout=5 -uroot -BN "$MYSQL_DATABASE"
    ' 2>/dev/null
}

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
if ! risk_lines="$(docker logs --since 24h "$APP" 2>&1 | awk '/task_submission_orphan_risk|CRITICAL Coding Plan|WARN Coding Plan maintenance has no leader|epay_subscription_notify_failed|log writer disabled|log writer replay failed|refusing automatic replay|log writer spool gap/')"; then
    note "读取应用日志失败（$APP 近 24h 风险日志无法判定）"
elif [ -z "$risk_lines" ]; then
    pass "近 24h 未发现任务提交、Coding Plan、易支付回调或日志写入器风险日志"
else
    risk_total="$(printf '%s\n' "$risk_lines" | wc -l | tr -d ' ')"
    orphan_lines="$(printf '%s\n' "$risk_lines" | grep -c 'task_submission_orphan_risk' || true)"
    critical_lines="$(printf '%s\n' "$risk_lines" | grep -c 'CRITICAL Coding Plan' || true)"
    leader_lines="$(printf '%s\n' "$risk_lines" | grep -c 'no leader' || true)"
    epay_lines="$(printf '%s\n' "$risk_lines" | grep -c 'epay_subscription_notify_failed' || true)"
    writer_lines="$(printf '%s\n' "$risk_lines" | grep -Ec 'log writer disabled|log writer replay failed|refusing automatic replay|log writer spool gap' || true)"
    note "近 24h 风险日志 $risk_total 条（task_submission_orphan_risk=$orphan_lines / CRITICAL Coding Plan=$critical_lines / 维护无 leader=$leader_lines / 易支付回调失败=$epay_lines / 日志写入器=${writer_lines}），按日志上下文人工核账"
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

# 14.2 任务日志 outbox（MySQL task_billing_log_outbox）：写入饱和/投递停滞的先兆。
# pending = 未投递行数（delivered_at=0，封顶 1000，超阈值即可判定），
# oldest = 最老未投递行的秒龄（FORCE INDEX idx_tbl_retention(delivered_at,id) 取最小 id，
#          避免优化器选 idx_tbl_due 后对全部 pending 行 filesort），
# due = 到期未投递行数（next_retry_at<=now，封顶 1000，走 idx_tbl_due 覆盖索引）。
# 三条子查询都只扫 pending 前缀，不对全表（含 30d 已投递历史）做 COUNT(*)/SUM。
outbox_stats="$(coding_plan_sql <<'SQL'
SELECT
  (SELECT COUNT(*) FROM (SELECT 1 FROM task_billing_log_outbox WHERE delivered_at=0 LIMIT 1000) p),
  COALESCE(UNIX_TIMESTAMP() - (SELECT created_at FROM task_billing_log_outbox FORCE INDEX (idx_tbl_retention) WHERE delivered_at=0 ORDER BY id ASC LIMIT 1), 0),
  (SELECT COUNT(*) FROM (SELECT 1 FROM task_billing_log_outbox FORCE INDEX (idx_tbl_due) WHERE delivered_at=0 AND next_retry_at<=UNIX_TIMESTAMP() LIMIT 1000) d);
SQL
)" || outbox_stats=""
if ! [[ "$outbox_stats" =~ ^[0-9]+[[:space:]]+[0-9]+[[:space:]]+[0-9]+$ ]]; then
    note "无法查询任务日志 outbox（task_billing_log_outbox 不可读，核对迁移与 MySQL）"
else
    read -r ob_pending ob_oldest ob_due <<< "$outbox_stats"
    if [ "$ob_pending" -eq 0 ]; then
        pass "任务日志 outbox 无积压（pending=0）"
    elif [ "$ob_pending" -ge 1000 ] || [ "$ob_oldest" -ge 600 ]; then
        bad "任务日志 outbox 积压 pending=${ob_pending} 最老 ${ob_oldest}s 到期未投递 ${ob_due} —— ClickHouse 写入或投递停滞"
    elif [ "$ob_pending" -ge 100 ] || [ "$ob_oldest" -ge 120 ]; then
        note "任务日志 outbox 积压 pending=${ob_pending} 最老 ${ob_oldest}s 到期未投递 ${ob_due}"
    else
        pass "任务日志 outbox 积压 pending=${ob_pending} 最老 ${ob_oldest}s"
    fi
fi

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
log_health_sql() {
    docker exec "$CH" clickhouse-client --database apiduo_cn_logs --format TSVRaw -q "$1" 2>/dev/null
}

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
            note "logs plain=$plain_rows FINAL=${final_rows}，有未合并副本，计费读取走 FINAL，低峰可执行 OPTIMIZE TABLE apiduo_cn_logs.logs FINAL"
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
        pass "$backup_table 存在，物理行数 ${backup_rows}（继承旧表 TTL）"
    else
        note "$backup_table 存在，无法读取物理行数"
    fi
done

echo
printf '结果: OK=%d WARN=%d FAIL=%d\n' "$ok" "$warn" "$fail"
[ "$fail" -eq 0 ] || exit 1
